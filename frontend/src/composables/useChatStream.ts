import { computed, getCurrentScope, onScopeDispose, reactive, ref, shallowRef } from 'vue'
import { toCamelCase } from '@/lib/case'
import { formatElapsedMs, formatElapsedSeconds, formatToolDurationMs } from '@/lib/duration'
import { cleanReasoningText } from '@/lib/reasoningText'
import type { ArtifactView } from '@/lib/artifacts'
import { runFrameArtifacts, artifactView } from '@/lib/artifacts'
import {
  formatProviderError,
  parseProviderErrorDetail,
  type ProviderErrorDetail,
} from '@/lib/providerError'

export interface PlanStep {
  stepId: string
  stepType?: string
  description: string
  dependencies?: string[]
  parameters?: { query?: string[] }
  estimatedTime?: number
}

export interface ExecutionPlan {
  planId: string
  question: string
  steps: PlanStep[]
  estimatedTotalTime?: number
}

export interface TurnDiffData {
  path?: string
  old_path?: string
  status?: string
  added?: number
  deleted?: number
  binary?: boolean
  hunks?: import('@/lib/forebrainGatewayRuntime').DiffHunk[]
  summary?: string
}

export interface TokenBudgetData {
  model?: string
  tokenUsage?: number
  percentLeft?: number
  contextWindow?: number
  effectiveWindow?: number
  autoCompactThreshold?: number
}

export interface PlanUpdateItem {
  id?: string
  content: string
  status: string
}

export interface PlanUpdateData {
  title: string
  completed?: number
  total?: number
  items: PlanUpdateItem[]
  /** Roster key of the subagent whose list this is; absent for the conversation's own plan. */
  agentId?: string
}

export interface PendingInputPreview {
  pendingSteers: string[]
  rejectedSteers: string[]
  queuedMessages: string[]
}

// A plan block is the plan itself. It once also carried the tool calls made
// while it ran, but nothing ever appended a block to the accumulator those
// fields were filled through, so they were always empty: a call is shown as a
// tool block on the message, the same way whether a plan is running or not.
export interface PlanBlock {
  plan: ExecutionPlan
}

export interface ChatMessage {
  id?: string
  role: 'user' | 'assistant' | 'notice'
  content: string
  /** The fb_messages row id this turn starts at, when the server gave one:
   * "rewind to before this message" targets it (plan 033). */
  rowId?: number
	 runId?: string
  /**
   * What this turn said and did, in the order it happened: its prose, its
   * thinking, the calls it made and the gates it was stopped at. A turn is one
   * message however many rows the runtime wrote for it, and this is the shape
   * both a live turn and a reloaded one produce.
   *
   * `content` keeps the prose on its own for the things that want the answer as
   * text - copying it, the last-answer ref - and the timeline is what renders.
   */
  blocks?: TimelineBlock[]
  runStartedAt?: string
  runFinishedAt?: string
  workedDurationMs?: number
  /** How long this turn waited for the model's first output, when it was
   * measured. Live it arrives on its own `first_token` op; a reload reads it
   * off the run's "worked" row. Absent means the run never measured one. */
  firstTokenMs?: number
  plan?: ExecutionPlan | null
  planBlocks?: PlanBlock[]
  /** What a user message attached, in the order it was attached. */
  attachments?: ChatAttachmentRecord[]
  /** Who wrote a user message on the person's behalf: 'heartbeat'. */
  origin?: string
  /**
   * Whether this (activity) row opens a new conversation turn rather than
   * continuing the one already being built (plan 563). Only a peer letter, a
   * peer delivery note and a process exit note carry it: a real user prompt
   * (and its heartbeat/cron twin) is a prompt boundary by its role, never by
   * this field. It is a UI projection fact — never persisted, never inferred
   * from prose.
   */
  beginsConversationTurn?: boolean
  /**
   * A peer message's own facts (plan 200 §3), derived by the engine so the page
   * never parses an envelope or hashes a name: who wrote it, the body the
   * envelope carried, and the identity block's two characters and tone. A
   * delivery note carries `peerReceipts` instead — one row per recipient.
   */
  peerFromName?: string
  peerBody?: string
  peerMark?: string
  peerTone?: number
  peerReceipts?: PeerReceipt[]
  /**
   * A background process's exit note (plan 518), read once by the engine: the
   * card body and its exit facts. The surface never parses the notice or
   * guesses the outcome from the body; absent for every other origin.
   */
  processExitBody?: string
  processExitFailed?: boolean
  processExitCode?: number
  processExitSignal?: number
  /** The row's own creation time, in milliseconds, for a letter's header. */
  createdAt?: number
  turnDiffs?: TurnDiffData[]
  memoryCitation?: import('@/lib/api').MemoryCitation
  tokenBudget?: TokenBudgetData
  planUpdates?: PlanUpdateData[]
  workedPlanDone?: number
  workedPlanTotal?: number
  /**
   * What this turn delivered (plan 153), as the run's end frame listed it:
   * every file the engine registered for the run, whether the model presented
   * it or a kept plan became the deliverable. The delivery group reads it and
   * drops what a `present_files` call already named.
   */
  artifacts?: ArtifactView[]
  /**
   * Whether the run that closed this turn finished its work. The delivery
   * group is what a finished turn hands over: a turn that failed or was
   * stopped draws none (owner 2026-11-23). Absent means the turn recorded no
   * run-end at all — a transcript older than the event log — and its files
   * are drawn as they always were.
   */
  completedNormally?: boolean
  /** A choice a slash command asked for, on its notice. */
  picker?: SlashPicker
  /** The value picked from it; a picked notice offers nothing more. */
  picked?: string
  /** A turn whose request carried an image the model would not take, and what
   * happened to it. Three kinds, three sentences, one block: the model's
   * catalog entry says it takes no images (`unsupported`), the provider refused
   * one this turn and the request went on without it (`rejected`), or this
   * conversation already paid for that refusal on this model and the turn was
   * withheld (`remembered`). All three end at /model. */
  imageRefusal?: { provider: string; model: string; modelName?: string; catalogProvider?: string; kind?: 'unsupported' | 'rejected' | 'remembered' }
}

/**
 * One recipient's answer to a message this conversation sent (plan 200 §3), as
 * the engine read it back out of its own receipt summary.
 */
export interface PeerReceipt {
  name: string
  /** held, delivered, denied, expired, refused or dropped. */
  status: string
  reason?: string
  mark: string
  tone: number
}

/**
 * A choice a slash command asks for — the engine's picker, the same one the
 * terminal shows: what to choose among, which one is in force, and the
 * command a pick goes back to.
 */
export interface SlashPicker {
  command: string
  title: string
  hint?: string
  items: { value: string; label: string; description?: string; current?: boolean }[]
}

/** A pick made in a SlashPicker, sent back with the command that offered it. */
export interface SlashChoice {
  command: string
  value: string
}

function slashPickerOf(raw: unknown): SlashPicker | undefined {
  if (!raw || typeof raw !== 'object') return undefined
  const p = raw as Record<string, unknown>
  const items = Array.isArray(p.items) ? p.items : []
  const command = String(p.command ?? '').trim()
  if (!command || items.length === 0) return undefined
  return {
    command,
    title: String(p.title ?? '').trim(),
    hint: String(p.hint ?? '').trim() || undefined,
    items: items.map((item) => {
      const i = (item ?? {}) as Record<string, unknown>
      return {
        value: String(i.value ?? ''),
        label: String(i.label ?? ''),
        description: String(i.description ?? '').trim() || undefined,
        current: i.current === true,
      }
    }),
  }
}

/**
 * The card header in the engine's own four parts (plan 135): the action word
 * ("Read", "Ran"), the object it names (a path, a command, a query), a suffix
 * such as "lines 15-20", and the duration apart. A surface lays these out
 * itself and words the action in the reader's language; the target is never
 * translated.
 */
export interface HeaderParts {
  action: string
  target?: string
  suffix?: string
  duration?: string
}

/**
 * A shell call's card facts (plan 135), as the gateway sends them — read back
 * by the engine from the very body the card rendered, so a reloaded card and
 * a live one agree by construction. Absent facts are zero.
 */
export interface ShellCardFile {
  verb: string
  path: string
  added: number
  deleted: number
  unifiedDiff?: string
}

export interface ShellCard {
  stdout: string
  stderr: string
  /** A non-zero exit, when the streams carried one; 0 and absent are the same. */
  exitCode?: number
  stdoutOmittedBytes: number
  stderrOmittedBytes: number
  omittedBytes: number
  retrieveId: number
  spoolOmittedBytes: number
  files: ShellCardFile[]
  notes: string[]
}

/** A file tool's diff (plan 135): edit_file / write_file. */
export interface FileDiffFacts {
  path: string
  added: number
  deleted: number
  unifiedDiff?: string
  rest?: string
}

/**
 * A tool call's versioned card facts (pkg/tool CardFacts, plan 521A): the
 * structured record of what the call is about — its tool, state and header
 * parts, and one branch of per-family result facts. It is the only card data
 * the page renders (plan 521E): a payload or row without a facts document
 * whose version this build reads draws no card body.
 *
 * Every key is the wire's camel-cased spelling: the gateway sends the
 * engine's document as one JSON object (never a string) and the page
 * camel-cases payloads deeply — live event and stored row alike.
 */
export interface CardFacts {
  /** CardFactsVersion the document was built with; 1 is the only one read. */
  v: number
  tool?: string
  status?: string
  /** Why a call never ran or was dropped: the runtime's CardReason* keys. */
  reason?: string
  /** The card head's three parts in the shared header vocabulary. */
  action?: string
  target?: string
  suffix?: string
  durationMs?: number
  startedAtMs?: number
  errorReason?: string
  /** The raw failure text bounded to the content budget (the failure card's fence). */
  errorText?: string
  denyFeedback?: string
  truncated?: boolean
  omittedBytes?: number
  retrieveId?: number
  result?: CardFactsResult
}

/** One tool family's facts; at most one branch is set. */
export interface CardFactsResult {
  /** The shared tool meta the call already carried. */
  meta?: Record<string, unknown>
  file?: CardFactsFile
  shell?: ShellCard
  process?: ReadableAnswer
  web?: CardFactsWeb
  lsp?: CardFactsLSP
  retrieve?: CardFactsRetrieve
  memory?: ReadableAnswer
  /** A report_memory_citations call's facts: the entries it recorded. */
  memoryCitations?: CardFactsMemoryCitations
  todo?: CardFactsTodo
  plan?: CardFactsPlan
  ask?: CardFactsAsk
  permissions?: CardFactsPermissions
  notes?: CardFactsNotes
  skill?: CardFactsSkill
  capture?: CardFactsCapture
  budget?: CardFactsBudget
  peers?: ReadableAnswer
  generic?: ReadableAnswer
  /** The lsp_diagnostics summary an edit, shell or generic result reported. */
  diagnostics?: CardFactsDiagnostics
  /** The generic card layout's structured input. */
  genericCard?: CardFactsGeneric
  /** A memories_* call's structured result. */
  memoryDetail?: CardFactsMemory
}

export interface CardFactsDiagnostics {
  new?: number
  files?: number
  items?: CardFactsDiagnostic[]
  pendingFiles?: string[]
}

export interface CardFactsDiagnostic {
  path?: string
  severity?: string
  line?: number
  column?: number
  message?: string
  source?: string
  code?: string
}

export interface CardFactsTurnDiff {
  path?: string
  added?: number
  deleted?: number
  unifiedDiff?: string
}

export interface CardFactsGeneric {
  stdoutPreview?: string
  previewText?: string
  omittedBytes?: number
  stdoutOmittedBytes?: number
  stderrOmittedBytes?: number
  fullPath?: string
  turnDiff?: CardFactsTurnDiff
  output?: Record<string, unknown>
}

export interface CardFactsMemoryDetailItem {
  path?: string
  entryType?: string
}

export interface CardFactsMemoryMatch {
  path?: string
  line?: number
  content?: string
  matchedQueries?: string[]
  matchedTerms?: string[]
}

export interface CardFactsMemory {
  unreadable?: boolean
  missingNote?: boolean
  path?: string
  nextCursor?: string
  truncated?: boolean
  entries?: CardFactsMemoryDetailItem[]
  startLine?: number
  content?: string
  queries?: string[]
  matches?: CardFactsMemoryMatch[]
}

/** A report_memory_citations call's recorded entries, as the card rows read them. */
export interface CardFactsMemoryCitations {
  recorded?: number
  citations?: CardFactsCitationEntry[]
}

/** One recorded memory citation: the model-visible path, the inclusive 1-indexed original line range, and the short note. */
export interface CardFactsCitationEntry {
  path?: string
  lineStart?: number
  lineEnd?: number
  note?: string
}

/** A read/write/edit call's file facts: previewed content, or the turn diff. */
export interface CardFactsFile {  path?: string
  content?: string
  diff?: FileDiffFacts
  pdfPageCount?: number
  pdfRendered?: number
  pdfPages?: number[]
  truncated?: boolean
  omittedBytes?: number
  retrieveId?: number
}

/** A web_fetch or web_search call's facts. */
export interface CardFactsWeb {
  url?: string
  finalUrl?: string
  query?: string
  status?: number
  contentType?: string
  error?: string
  results?: CardFactsWebResult[]
  text?: string
  parsed?: boolean
  truncated?: boolean
  omittedBytes?: number
}

export interface CardFactsWebResult {
  title?: string
  url?: string
  snippet?: string
  published?: string
}

/** An lsp lookup's facts. */
export interface CardFactsLSP {
  operation?: string
  resultCount?: number
  text?: string
  truncated?: boolean
}

/** A retrieve_output call's facts. */
export interface CardFactsRetrieve {
  id?: number
  query?: string
  text?: string
  truncated?: boolean
}

/** A session_todo call's list. */
export interface CardFactsTodo {
  title?: string
  items?: CardFactsTodoItem[]
}

export interface CardFactsTodoItem {
  id?: string
  content?: string
  status?: string
}

/** An enter/exit plan-mode call's facts. */
export interface CardFactsPlan {
  mode?: string
  planFile?: string
  planOnly?: boolean
  message?: string
  handOffProvider?: string
  handOffModel?: string
}

/** A user_interaction call's questions and answers. */
export interface CardFactsAsk {
  questions?: CardFactsAskQuestion[]
  answers?: CardFactsAskAnswer[]
}

export interface CardFactsAskQuestion {
  header?: string
  question?: string
  options?: string[]
}

export interface CardFactsAskAnswer {
  header?: string
  selections?: string[]
  other?: string
}

/** A request_permissions call's facts. */
export interface CardFactsPermissions {
  status?: string
  reason?: string
  scope?: string
  permissions?: Record<string, unknown>
}

/** An intermediate_tool call's notes. */
export interface CardFactsNotes {
  action?: string
  text?: string
  truncated?: boolean
}

/** A skill load or publish's identity. */
export interface CardFactsSkill {
  name?: string
  path?: string
  version?: number
}

/** A screenshot call's target. */
export interface CardFactsCapture {
  mode?: string
  url?: string
}

/** A context_budget call's reading. */
export interface CardFactsBudget {
  percentLeft?: number
  autoCompactAtTokens?: number
}

/**
 * One tool call a subagent made, including the provider-executed web search
 * that has no client-side call of its own. A skill step (`category: 'skill'`)
 * carries the same shape plus the structured skill identity, so the card can
 * label itself without ever inspecting arguments or output bodies.
 */
export interface SubagentToolStep {
  stepId: string
  toolName: string
  /**
   * The call's input as the engine recorded it (the full shell command is
   * input.command); read from the started step or the stored tool meta.
   */
  input?: Record<string, unknown>
  /** The user's words when they refused this call (tool_meta.deny_feedback). */
  denyFeedback?: string
  status: string
  /**
   * The streamed tail a still-running call reported through tool_output_delta.
   * Never persisted: a settled card renders its body from cardFacts.
   */
  output?: string
  error?: string
  retainAsHistory?: boolean
  category?: string
  skillName?: string
  skillPath?: string
  /**
   * Image preview facts. When previewKind is 'image' the call's result is a
   * picture the card draws as a thumbnail, fetched by absolute path from the
   * workspace raw endpoint — never base64, which never leaves the engine.
   */
  previewKind?: string
  previewPath?: string
  previewMIME?: string
  previewWidth?: number
  previewHeight?: number
  previewBytes?: number
  /**
   * True when the engine downscaled the image before sending it — the same
   * fact the TUI's ▤ marker shows as a trailing "scaled".
   */
  previewScaled?: boolean
  /**
   * A subagent_* call's card facts, as the engine derived them once. A call
   * that carries them draws the subagent card — its prompt, its result and
   * its stored display body stay out of the conversation.
   */
  subagentCall?: SubagentCall
  /**
   * The call's versioned card facts (plan 521B): what the call is about, from
   * the gateway's card_facts. Every card branch renders from them (plan
   * 521E): without usable facts the card draws its head alone.
   */
  cardFacts?: CardFacts
  /**
   * The call's structured result, when the socket carried one (plan 153): a
   * `present_files` completion's `presented[]`, the `exit_plan_mode` envelope
   * with its `artifact`.
   */
  result?: Record<string, unknown>
  /**
   * A kept-plan exit (plans 148/153): the plan is the deliverable and nothing
   * was executed. It rides tool_meta, so a live card and a replayed one say
   * the same thing.
   */
  planOnly?: boolean
  /** The call's own execution time in seconds, when it settled. */
  durationSeconds?: number
}


/**
 * One tool_calls part of a persisted assistant row. It is the only place a
 * call's name and arguments are recoverable on reload: a tool row stores just
 * the call id it answers.
 */
export interface StoredToolCall {
  id: string
  name: string
  arguments: string
}

/**
 * parseStoredToolCalls reads every tool call an assistant row issued.
 *
 * The stored parts are the canonical record: an assistant row that issued a call
 * the run never executed has no tool row, and this is what shows it was issued
 * at all.
 */
export function parseStoredToolCalls(partsJson?: string | null): StoredToolCall[] {
  const raw = String(partsJson ?? '').trim()
  if (!raw) return []
  let parts: unknown
  try {
    parts = JSON.parse(raw)
  } catch {
    return []
  }
  if (!Array.isArray(parts)) return []
  const out: StoredToolCall[] = []
  for (const part of parts) {
    if (!part || typeof part !== 'object') continue
    const record = part as Record<string, unknown>
    if (String(record.type ?? '') !== 'tool_calls') continue
    const calls = Array.isArray(record.tool_calls) ? record.tool_calls : []
    for (const call of calls) {
      if (!call || typeof call !== 'object') continue
      const entry = call as Record<string, unknown>
      const id = String(entry.id ?? '').trim()
      if (!id) continue
      const fn = (entry.function && typeof entry.function === 'object' ? entry.function : {}) as Record<string, unknown>
      out.push({ id, name: String(fn.name ?? '').trim(), arguments: String(fn.arguments ?? '').trim() })
    }
  }
  return out
}

/**
 * isPlanReviewDeliveredRow reports whether a stored tool row is the delivery
 * drop key: such a row is internal handoff plumbing, so the timeline draws
 * nothing for it. The row's card facts name the verdict by its reason key.
 */
function isPlanReviewDeliveredRow(row: { cardFacts?: CardFacts | null }): boolean {
  return String(cardFactsFrom(row.cardFacts)?.reason ?? '').trim() === 'plan_review_delivered'
}

/**
 * isHiddenRunRow reports whether a stored tool row is the drop key of a call
 * the run never started — a queued user message took the turn from it, a
 * refusal without words stopped the turn before it, or the turn was cancelled
 * first. The call never ran, so the timeline draws nothing for it. The row's
 * card facts carry the verdict as a reason key.
 */
export function isHiddenRunRow(row: { cardFacts?: CardFacts | null }): boolean {
  const reason = String(cardFactsFrom(row.cardFacts)?.reason ?? '').trim()
  return reason === 'steer_preempted' || reason === 'rejection_stopped' || reason === 'cancelled_before_start'
}

/**
 * isCardlessExitRow reports whether a stored tool row is a settled answer a
 * cardless exit-plan gate left behind. The gate's wait holds no card on any
 * surface, and neither does an answer the surface already stated in its own
 * line: a walk-away's only record is the approval confirmation line, and a
 * refusal without words has none either — so like a delivered review's row,
 * these draw nothing whole. The row's card facts state the same call.
 */
function isCardlessExitRow(row: { cardFacts?: CardFacts | null }): boolean {
  const facts = cardFactsFrom(row.cardFacts)
  if (!facts) return false
  return stepHoldsNoCard({
    toolName: String(facts.tool ?? '').trim(),
    status: String(facts.status ?? '').trim(),
    denyFeedback: String(facts.denyFeedback ?? '').trim(),
  })
}

/**
 * parseToolDisplayPart reads the tool meta a stored display part carries.
 * New rows store facts beside it; the model-facing JSON in the row's own
 * content is never rendered as prose.
 */
export function parseToolDisplayPart(partsJson?: string | null): { toolMetaJson?: string } {
  const raw = String(partsJson ?? '').trim()
  if (!raw) return {}
  let parts: unknown
  try {
    parts = JSON.parse(raw)
  } catch {
    return {}
  }
  if (!Array.isArray(parts)) return {}
  for (const part of parts) {
    if (!part || typeof part !== 'object') continue
    const record = part as Record<string, unknown>
    if (String(record.type ?? '') !== 'tool_display') continue
    return {
      toolMetaJson: String(record.tool_meta_json ?? '').trim() || undefined,
    }
  }
  return {}
}

/**
 * parseReasoningTimingMs reads a reasoning row's own thinking duration from the
 * `reasoning_timing` part the engine stores on it. A reasoning row is a whole
 * block, so a reload draws it with the same "Thought for Ns" the live view
 * showed. Returns undefined for a row without the part (an older row).
 */
export function parseReasoningTimingMs(partsJson?: string | null): number | undefined {
  const raw = String(partsJson ?? '').trim()
  if (!raw) return undefined
  let parts: unknown
  try {
    parts = JSON.parse(raw)
  } catch {
    return undefined
  }
  if (!Array.isArray(parts)) return undefined
  for (const part of parts) {
    if (!part || typeof part !== 'object') continue
    const record = part as Record<string, unknown>
    if (String(record.type ?? '') !== 'reasoning_timing') continue
    const ms = Number(record.duration_ms)
    if (Number.isFinite(ms) && ms >= 0) return ms
    return undefined
  }
  return undefined
}

/**
 * toolMetaRecord reads a persisted tool meta document. Its keys are snake_case
 * inside the stored JSON (the API's camel-casing stops at the string boundary),
 * so both spellings are read rather than assuming the transport's.
 */
export function toolMetaRecord(raw?: string | null, fallback?: string | null): Record<string, unknown> {
  const source = String(raw ?? '').trim() || String(fallback ?? '').trim()
  if (!source) return {}
  try {
    const parsed = JSON.parse(source)
    return parsed && typeof parsed === 'object' ? (parsed as Record<string, unknown>) : {}
  } catch {
    return {}
  }
}

function metaString(meta: Record<string, unknown>, key: string): string {
  const camel = key.replace(/_([a-z])/g, (_, c: string) => c.toUpperCase())
  return String(meta[key] ?? meta[camel] ?? '').trim()
}

function metaNumber(meta: Record<string, unknown>, key: string): number | undefined {
  const camel = key.replace(/_([a-z])/g, (_, c: string) => c.toUpperCase())
  const value = Number(meta[key] ?? meta[camel])
  return Number.isFinite(value) && value > 0 ? value : undefined
}

function metaBool(meta: Record<string, unknown>, key: string): boolean {
  const camel = key.replace(/_([a-z])/g, (_, c: string) => c.toUpperCase())
  return meta[key] === true || meta[camel] === true
}

/**
 * previewFieldsFromMeta reads the image-preview facts a step's tool meta
 * carries (preview_kind plus the path, MIME, pixel/byte sizes and whether the
 * engine downscaled the image). They are the same facts for a live step and a
 * replayed row, so the card draws the identical thumbnail either way. Absent
 * for every non-image call.
 */
export function previewFieldsFromMeta(meta: Record<string, unknown>): Pick<
  SubagentToolStep,
  'previewKind' | 'previewPath' | 'previewMIME' | 'previewWidth' | 'previewHeight' | 'previewBytes' | 'previewScaled'
> {
  if (metaString(meta, 'preview_kind') !== 'image') return {}
  return {
    previewKind: 'image',
    previewPath: metaString(meta, 'preview_path') || undefined,
    previewMIME: metaString(meta, 'preview_mime') || undefined,
    previewWidth: metaNumber(meta, 'preview_width'),
    previewHeight: metaNumber(meta, 'preview_height'),
    previewBytes: metaNumber(meta, 'preview_bytes'),
    previewScaled: metaBool(meta, 'preview_scaled'),
  }
}

/**
 * imageBytesLabel formats a byte count the way the TUI's ▤ image marker does:
 * plain bytes under one KiB, then KB and MB with one decimal — so the web
 * card's metadata line and the TUI's line say the same thing about the same
 * image.
 */
export function imageBytesLabel(bytes: number): string {
  if (bytes < 1024) return `${bytes} bytes`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`
}

/**
 * toolCallTarget names what a call was aimed at, from the arguments the model
 * supplied. It is one value, never the argument document: a plan-mode call
 * carries a whole plan under `plan`, which is not something to print at the user.
 */
export function toolCallTarget(toolName: string, argsJSON: string): string {
  const name = toolName.trim().toLowerCase()
  if (name === 'exit_plan_mode' || name === 'enter_plan_mode' || name === 'user_interaction' || name === 'request_permissions') {
    return ''
  }
  let args: Record<string, unknown> = {}
  try {
    const parsed = JSON.parse(String(argsJSON ?? '').trim() || '{}')
    if (parsed && typeof parsed === 'object') args = parsed as Record<string, unknown>
  } catch {
    return ''
  }
  const fieldsByTool: Record<string, string[]> = {
    shell: ['command'],
    read: ['file_path'],
    read_file: ['file_path'],
    write_file: ['file_path'],
    edit_file: ['file_path'],
    apply_patch: ['file_path'],
    web_fetch: ['url'],
    websearch: ['query'],
    web_search: ['query'],
    retrieve_output: ['query'],
  }
  for (const field of fieldsByTool[name] ?? []) {
    const value = String(args[field] ?? '').trim()
    if (value) return value
  }
  return ''
}

/**
 * One question the agent asked and the answers it got, as the settled card in
 * the thread reads: the question in its own words, then each answer.
 */
export type AnsweredAskEntry = { question: string; answers: string[] }

/**
 * answeredAskEntriesFromFacts reads a settled question's entries out of the
 * card facts (plan 521B): each question in its own words — the header when a
 * question names none — then the answer's selections and, last, whatever the
 * person typed as other. An answer with nothing in it reads as the card's
 * no-answer line when the caller supplies one. Empty when the facts carry no
 * ask branch.
 */
export function answeredAskEntriesFromFacts(facts: CardFacts | undefined, noAnswer = ''): AnsweredAskEntry[] {
  const ask = facts?.result?.ask
  if (!ask) return []
  const answers = new Map<string, CardFactsAskAnswer>()
  for (const answer of ask.answers ?? []) {
    const key = String(answer?.header ?? '').trim().toLowerCase()
    if (key && !answers.has(key)) answers.set(key, answer)
  }
  const entries: AnsweredAskEntry[] = []
  for (const q of ask.questions ?? []) {
    const question = String(q?.question ?? '').trim() || String(q?.header ?? '').trim()
    const answer = answers.get(String(q?.header ?? '').trim().toLowerCase())
    const replies = [
      ...(answer?.selections ?? []).map((selection) => String(selection ?? '').trim()),
      String(answer?.other ?? '').trim(),
    ].filter(Boolean)
    if (!question && replies.length === 0) continue
    entries.push({
      question,
      answers: replies.length ? replies : (noAnswer ? [noAnswer] : []),
    })
  }
  return entries
}

/**
 * skillCardTitle names a skill step's card from its structured identity alone:
 * what is loading while in flight, what loaded once it settled. It never reads
 * arguments or output bodies — an explicit invocation carries no arguments worth
 * printing, and "review-agent {"explicit":true}" is exactly the noise this card
 * exists to prevent. Undefined for a step that is not a skill load.
 */
export function skillCardTitle(step: SubagentToolStep): string | undefined {
  if (String(step.category ?? '').trim().toLowerCase() !== 'skill') return undefined
  const name = String(step.skillName ?? '').trim() || String(step.toolName ?? '').trim()
  const status = String(step.status ?? '').trim().toLowerCase()
  if (!status || status === 'running' || status === 'pending' || status === 'awaiting approval') {
    return `Loading skill ${name}`
  }
  return `Skill ${name}`
}

/**
 * isSubagentDispatchTool names the verbs whose card is the subagent's own: the
 * agents they start outlive the call, so the card is built from the
 * execution's events, not from the call's row — and a dispatch whose row never
 * came (the run stopped under it) has no outcomes of its own to invent. The
 * terminal draws no card for such a call either (pkg/tui/commands.go
 * isSubagentDispatchTool); the set is the same four verbs.
 */
export function isSubagentDispatchTool(name: string): boolean {
  switch (String(name ?? '').trim()) {
    case 'subagent_fanout':
    case 'subagent_run':
    case 'subagent_send':
    case 'subagent_continue':
      return true
    default:
      return false
  }
}

/**
 * canceledToolStep is the card for a call the transcript shows as issued but
 * never as run: a gate the user canceled, or a call an interruption stopped.
 * Its status is the same "canceled" the terminal stamps on a pending card when a
 * run aborts, so both surfaces agree the call never ran, and its card is
 * synthesized as canceled facts.
 */
export function canceledToolStep(call: StoredToolCall): SubagentToolStep {
  const target = toolCallTarget(call.name, call.arguments)
  const cardFacts: CardFacts = {
    v: 1,
    tool: String(call.name ?? '').trim(),
    status: 'canceled',
    action: 'Canceled',
    ...(target ? { target } : {}),
  }
  return {
    stepId: call.id,
    toolName: call.name,
    status: 'canceled',
    cardFacts,
  }
}

/**
 * subagentCallFromMeta reads a tool meta document's card facts. The live
 * payload arrives camelized; a stored meta string is snake_case — both
 * spellings are read, the way metaString reads a scalar.
 */
function subagentCallFromMeta(meta: Record<string, unknown>): SubagentCall | undefined {
  const raw = meta.subagentCall ?? meta.subagent_call
  if (!raw || typeof raw !== 'object') return undefined
  const call = raw as Record<string, unknown>
  const tasks = Array.isArray(call.tasks) ? call.tasks : []
  const facts = tasks.map((task, index) => {
    const t = (task && typeof task === 'object' ? task : {}) as Record<string, unknown>
    return {
      index: Number(t.index ?? index) || index,
      key: stringOrUndefined(t.key),
      title: stringOrUndefined(t.title),
      agentType: stringOrUndefined(t.agentType ?? t.agent_type),
      status: stringOrUndefined(t.status),
      error: stringOrUndefined(t.error),
      timedOut: t.timedOut === true || t.timed_out === true,
      stopRequested: t.stopRequested === true || t.stop_requested === true,
      executionId: stringOrUndefined(t.executionId ?? t.execution_id),
      startedAt: positiveNumberOrUndefined(t.startedAt ?? t.started_at),
      finishedAt: positiveNumberOrUndefined(t.finishedAt ?? t.finished_at),
    }
  })
  return { verb: String(call.verb ?? '').trim() || 'run', tasks: facts }
}

function stringOrUndefined(raw: unknown): string | undefined {
  const text = String(raw ?? '').trim()
  return text || undefined
}

function positiveNumberOrUndefined(raw: unknown): number | undefined {
  const value = Number(raw)
  return Number.isFinite(value) && value > 0 ? value : undefined
}

/**
 * optionalNumber keeps a finite number as it arrived, zero included: an exit
 * code of 0 is a fact, not an absence. Empty or unreadable is absent.
 */
function optionalNumber(raw: unknown): number | undefined {
  if (raw === undefined || raw === null || raw === '') return undefined
  const value = Number(raw)
  return Number.isFinite(value) ? value : undefined
}

/** The first line of a prompt, as a ledger record's task name. */
function firstLine(text: string): string {
  return String(text ?? '').split('\n').map((line) => line.trim()).find(Boolean) ?? ''
}

/**
 * factsHeaderParts is the card head a facts document describes, in the
 * localisable parts ToolHeader lays out: the engine's action, target and
 * suffix, plus the duration word the facts' durationMs derives the way the
 * engine words it (pkg/tool DisplayHeaderParts).
 */
export function factsHeaderParts(facts: CardFacts | undefined): HeaderParts | undefined {
  if (!facts) return undefined
  const action = String(facts.action ?? '').trim()
  if (!action) return undefined
  const target = String(facts.target ?? '').trim()
  const suffix = String(facts.suffix ?? '').trim()
  const ms = Number(facts.durationMs ?? 0) || 0
  const status = String(facts.status ?? '').trim().toLowerCase()
  let duration = ''
  if (status === 'running') duration = ms >= 1000 ? formatElapsedMs(ms) : ''
  else if (status === 'completed' || status === 'failed') duration = formatToolDurationMs(ms)
  return {
    action,
    ...(target ? { target } : {}),
    ...(suffix ? { suffix } : {}),
    ...(duration ? { duration } : {}),
  }
}

/**
 * shellCardFromRaw shapes a shell card's facts as the engine sends them —
 * a CardFacts result's shell branch, camel-cased. An object that is not the
 * engine's shape is not a shell card.
 */
export function shellCardFromRaw(raw: unknown): ShellCard | undefined {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return undefined
  const card = raw as Record<string, unknown>
  const exitCode = Number(card.exitCode)
  const files = Array.isArray(card.files)
    ? card.files.map((file) => {
      const f = (file && typeof file === 'object' ? file : {}) as Record<string, unknown>
      return {
        verb: String(f.verb ?? ''),
        path: String(f.path ?? ''),
        added: Number(f.added) || 0,
        deleted: Number(f.deleted) || 0,
        ...(stringOrUndefined(f.unifiedDiff) ? { unifiedDiff: String(f.unifiedDiff) } : {}),
      }
    })
    : []
  return {
    stdout: String(card.stdout ?? ''),
    stderr: String(card.stderr ?? ''),
    ...(Number.isFinite(exitCode) && exitCode !== 0 ? { exitCode } : {}),
    stdoutOmittedBytes: Number(card.stdoutOmittedBytes) || 0,
    stderrOmittedBytes: Number(card.stderrOmittedBytes) || 0,
    omittedBytes: Number(card.omittedBytes) || 0,
    retrieveId: Number(card.retrieveId) || 0,
    spoolOmittedBytes: Number(card.spoolOmittedBytes) || 0,
    files,
    notes: Array.isArray(card.notes) ? card.notes.map((note) => String(note)) : [],
  }
}

/**
 * A tool's answer as the engine reads it for a reader (pkg/tool
 * ReadableAnswer): fields as rows, in the answer's order, and its text.
 */
export interface ReadableAnswer {
  rows: ReadableRow[]
  text?: string
  /** A peer_list answer's roster, in the answer's own order. */
  peers?: ReadablePeer[]
  /** The one line a roster with nobody in it carries. */
  note?: string
  /** A peer_send answer: the message that went out, and where it went. */
  send?: ReadablePeerSend
  /** A list_usable_models answer's roster, in the answer's own order. */
  models?: ReadableModel[]
}

/**
 * One row of a list_usable_models roster (pkg/tool ReadableModel). The wire id
 * is absent on purpose — a surface never shows it (owner 2026-11-20).
 */
export interface ReadableModel {
  provider: string
  model: string
  efforts?: string[]
  defaultEffort?: string
  current?: boolean
  handedOff?: boolean
}

/**
 * One agent of a peer_list roster (pkg/tool ReadablePeer). display, short and
 * own are the engine's naming rules — a subagent of this conversation by its
 * type with the short key that tells it from its siblings, every other agent
 * by the name peer_send takes; mark and tone are the identity block the
 * gateway derives, which a surface only maps to a colour.
 */
export interface ReadablePeer {
  name: string
  ref?: string
  kind?: string
  status?: string
  task?: string
  cwd?: string
  sameTree?: boolean
  activeAgo?: string
  display?: string
  short?: string
  own?: boolean
  mark?: string
  tone?: number
}

/** A peer_send answer's card facts (pkg/tool ReadablePeerSend). */
export interface ReadablePeerSend {
  message?: string
  status?: string
  to?: string
  peerStatus?: string
  hint?: string
  mark?: string
  tone?: number
}

/**
 * One row of a ReadableAnswer: a field (label and value), a field heading the
 * rows nested under it (label alone), or a list item's value or a further line
 * of a multi-line value (value alone). depth is how far it sits in; bullet
 * marks the first row of a list item.
 */
export interface ReadableRow {
  depth: number
  bullet?: boolean
  label?: string
  value?: string
}

/**
 * readableAnswerFrom shapes a facts branch (process, memory, peers or
 * generic) as the page's answer record. An object that is not the engine's
 * shape, or one with nothing in it, is no answer.
 */
export function readableAnswerFrom(raw: unknown): ReadableAnswer | undefined {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return undefined
  const answer = raw as Record<string, unknown>
  const rows = Array.isArray(answer.rows)
    ? answer.rows.flatMap((item): ReadableRow[] => {
      if (!item || typeof item !== 'object') return []
      const row = item as Record<string, unknown>
      const label = String(row.label ?? '')
      const value = String(row.value ?? '')
      if (!label && !value) return []
      return [{
        depth: Math.max(0, Number(row.depth) || 0),
        ...(row.bullet === true ? { bullet: true } : {}),
        ...(label ? { label } : {}),
        ...(value ? { value } : {}),
      }]
    })
    : []
  const peers = Array.isArray(answer.peers)
    ? answer.peers.flatMap((item): ReadablePeer[] => {
      if (!item || typeof item !== 'object') return []
      const peer = item as Record<string, unknown>
      const name = String(peer.name ?? '').trim()
      if (!name) return []
      const own = peer.own === true
      return [{
        name,
        ...(stringOrUndefined(peer.ref) ? { ref: String(peer.ref) } : {}),
        ...(stringOrUndefined(peer.kind) ? { kind: String(peer.kind) } : {}),
        ...(stringOrUndefined(peer.status) ? { status: String(peer.status) } : {}),
        ...(stringOrUndefined(peer.task) ? { task: String(peer.task) } : {}),
        ...(stringOrUndefined(peer.cwd) ? { cwd: String(peer.cwd) } : {}),
        ...(peer.sameTree === true ? { sameTree: true } : {}),
        ...(stringOrUndefined(peer.activeAgo) ? { activeAgo: String(peer.activeAgo) } : {}),
        ...(stringOrUndefined(peer.display) ? { display: String(peer.display) } : {}),
        ...(stringOrUndefined(peer.short) ? { short: String(peer.short) } : {}),
        ...(own ? { own: true } : {}),
        ...(stringOrUndefined(peer.mark) ? { mark: String(peer.mark) } : {}),
        ...(Number.isFinite(Number(peer.tone)) ? { tone: Number(peer.tone) } : {}),
      }]
    })
    : []
  const models = Array.isArray(answer.models)
    ? answer.models.flatMap((item): ReadableModel[] => {
      if (!item || typeof item !== 'object') return []
      const row = item as Record<string, unknown>
      const provider = String(row.provider ?? '').trim()
      const model = String(row.model ?? '').trim()
      if (!provider && !model) return []
      return [{
        provider,
        model,
        ...(Array.isArray(row.efforts) ? { efforts: row.efforts.filter((e): e is string => typeof e === 'string') } : {}),
        ...(stringOrUndefined(row.defaultEffort) ? { defaultEffort: String(row.defaultEffort) } : {}),
        ...(row.current === true ? { current: true } : {}),
        ...(row.handedOff === true ? { handedOff: true } : {}),
      }]
    })
    : []
  const note = String(answer.note ?? '').trim()
  const rawSend = answer.send && typeof answer.send === 'object' && !Array.isArray(answer.send)
    ? answer.send as Record<string, unknown>
    : null
  const sendFields: ReadablePeerSend | undefined = rawSend
    ? {
      ...(stringOrUndefined(rawSend.message) ? { message: String(rawSend.message) } : {}),
      ...(stringOrUndefined(rawSend.status) ? { status: String(rawSend.status) } : {}),
      ...(stringOrUndefined(rawSend.to) ? { to: String(rawSend.to) } : {}),
      ...(stringOrUndefined(rawSend.peerStatus) ? { peerStatus: String(rawSend.peerStatus) } : {}),
      ...(stringOrUndefined(rawSend.hint) ? { hint: String(rawSend.hint) } : {}),
      ...(stringOrUndefined(rawSend.mark) ? { mark: String(rawSend.mark) } : {}),
      ...(Number.isFinite(Number(rawSend.tone)) ? { tone: Number(rawSend.tone) } : {}),
    }
    : undefined
  const send = sendFields && Object.keys(sendFields).length > 0 ? sendFields : undefined
  const text = String(answer.text ?? '').trim()
  if (rows.length === 0 && !text && peers.length === 0 && models.length === 0 && !note && !send) return undefined
  return {
    rows,
    ...(text ? { text } : {}),
    ...(peers.length ? { peers } : {}),
    ...(models.length ? { models } : {}),
    ...(note ? { note } : {}),
    ...(send ? { send } : {}),
  }
}

/**
 * cardFactsFrom reads a card facts document off a payload or a stored row
 * (plan 521B): the one JSON object the gateway sends under card_facts, whose
 * version this build reads and whose tool it names. Anything else — missing,
 * a stringified document, a malformed object, an unknown version — is no
 * facts at all.
 */
export function cardFactsFrom(raw: unknown): CardFacts | undefined {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return undefined
  const record = raw as Record<string, unknown>
  if (Number(record.v) !== 1) return undefined
  if (!String(record.tool ?? '').trim()) return undefined
  return record as unknown as CardFacts
}

/**
 * fileDiffFromRaw reads a CardFacts result's file.diff as the page's file
 * diff facts: the diff the card opens with, and the rest of the body after it
 * when the facts carried one.
 */
export function fileDiffFromRaw(raw: unknown): FileDiffFacts | undefined {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return undefined
  const diff = raw as Record<string, unknown>
  const path = String(diff.path ?? '').trim()
  if (!path) return undefined
  return {
    path,
    added: Number(diff.added) || 0,
    deleted: Number(diff.deleted) || 0,
    ...(stringOrUndefined(diff.unifiedDiff) ? { unifiedDiff: String(diff.unifiedDiff) } : {}),
    ...(stringOrUndefined(diff.rest) ? { rest: String(diff.rest) } : {}),
  }
}

/**
 * toolResultFromPayload reads the structured result a settled call reports.
 *
 * The engine hands a tool's own JSON back wrapped under `output` as a string
 * (pkg/tool/format.go reads exactly that key to build the card's facts), so
 * the envelope a card draws its files from is that string decoded. A payload
 * of any other shape — a gate's `requires_action` map, an older completion, an
 * answer that is not JSON — is handed over as it is, because the wrapper is
 * then all there is.
 */
function toolResultFromPayload(raw: unknown): Record<string, unknown> | undefined {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return undefined
  const wrapper = raw as Record<string, unknown>
  const text = typeof wrapper.output === 'string' ? wrapper.output.trim() : ''
  if (!text.startsWith('{')) return wrapper
  try {
    const parsed: unknown = JSON.parse(text)
    if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) return parsed as Record<string, unknown>
  } catch {
    // Not JSON: the wrapper is all there is.
  }
  return wrapper
}

/**
 * toolStepFromPayload builds one card from a live tool step event. Both the
 * conversation and a subagent read the same runtime payload, so they label the
 * same call the same way.
 *
 * A completed step carries no input of its own, so the key is omitted rather
 * than set to undefined: the completion merges over the started card
 * (`{ ...block.step, ...step }`), and a present-but-undefined key would wipe
 * the input the started step did carry.
 */
export function toolStepFromPayload(
  payload: Record<string, unknown>,
  completed: boolean,
  fallbackStepId: string,
): SubagentToolStep {
  const meta = subagentStepMeta(payload)
  const durationSeconds = Number(payload.durationSeconds)
  const denyFeedback = metaString(meta, 'deny_feedback')
  const input = payload.input && typeof payload.input === 'object' && !Array.isArray(payload.input)
    ? payload.input as Record<string, unknown>
    : undefined
  // The facts ride the live payload the gateway builds for a call (plan
  // 521B): the running identity while it runs, the whole document once it
  // settles. Every card branch renders from them (plan 521E).
  const cardFacts = cardFactsFrom(payload.cardFacts)
  // The structured result rides the completion only, and only when the engine
  // sent a map (plan 153): the card draws its files from it.
  const result = completed ? toolResultFromPayload(payload.output) : undefined
  return {
    stepId: String(payload.stepId ?? '').trim() || fallbackStepId,
    toolName: String(payload.toolName ?? '').trim(),
    ...(input ? { input } : {}),
    ...(denyFeedback ? { denyFeedback } : {}),
    status: subagentStepStatus(payload, completed),
    // A completion clears the streamed tail the running card collected.
    output: undefined,
    error: String(payload.error ?? '').trim() || undefined,
    retainAsHistory: payload.retainAsHistory === true,
    category: metaString(meta, 'category') || undefined,
    skillName: metaString(meta, 'skill_name') || undefined,
    skillPath: metaString(meta, 'skill_path') || undefined,
    ...previewFieldsFromMeta(meta),
    subagentCall: subagentCallFromMeta(meta),
    ...(cardFacts ? { cardFacts } : {}),
    ...(result ? { result } : {}),
    ...(metaBool(meta, 'plan_only') || result?.plan_only === true || result?.planOnly === true ? { planOnly: true } : {}),
    durationSeconds: Number.isFinite(durationSeconds) && durationSeconds > 0 ? durationSeconds : undefined,
  }
}

/**
 * isExitPlanGate reports whether a call is the exit-plan gate, whose wait
 * paints no card on any surface: its approval prompt is the whole wait.
 * Bound to the runtime's tool.ToolStepHoldsNoCard.
 */
function isExitPlanGate(toolName: string): boolean {
  return String(toolName ?? '').trim().toLowerCase() === 'exit_plan_mode'
}

/**
 * stepHoldsNoCard reports whether a tool step's card is withheld, bound to the
 * runtime's tool.ToolStepHoldsNoCard. The exit-plan gate's wait is withheld
 * while the call runs, awaits the decision, or was abandoned to it - and of
 * its settled answers only the ones with something to say draw: a refusal in
 * the user's own words (denyFeedback), a failure, the exit itself. A wordless
 * refusal is the answer the page already stated in its own line, so it holds
 * no card either. A present_files call is never withheld: its card is drawn
 * as its head alone (stepShowsHeadOnly).
 */
export function stepHoldsNoCard(step: { toolName: string; status: string; denyFeedback?: string }): boolean {
  const name = String(step.toolName ?? '').trim().toLowerCase()
  if (!isExitPlanGate(name)) return false
  const status = String(step.status ?? '').trim().toLowerCase()
  if (status === 'denied') return !String(step.denyFeedback ?? '').trim()
  return ['running', 'awaiting approval', 'canceled'].includes(status)
}

/**
 * planEmittingTool reports whether a tool is rendered by the plan card its call
 * emitted rather than by an ordinary tool card, bound to the runtime's
 * event.PlanEmittingTool. Its raw result is the same list the plan card shows
 * readably, so drawing both puts the same information on screen twice.
 */
export function planEmittingTool(toolName: string): boolean {
  return String(toolName ?? '').trim().toLowerCase() === 'session_todo'
}

/**
 * stepShowsHeadOnly reports whether a tool step's card is its head alone: the
 * verb and its subject, and no output area under them, in every state and
 * whatever body the step recorded. Bound to the runtime's
 * tool.ToolStepHeadOnly. A present_files call hands its files to the turn's
 * delivery group, which lists them once under the turn's last words (owner
 * 2026-12-02); the card only says that the delivery happened. A
 * report_memory_citations card's head already names the memory it used.
 */
export function stepShowsHeadOnly(step: { toolName: string }): boolean {
  const name = String(step.toolName ?? '').trim().toLowerCase()
  return name === 'present_files' || name === 'report_memory_citations'
}

/**
 * stoppedCardSaysNothing reports whether a call a stop settled as canceled
 * would draw a card with nothing in it: a head that names no subject. The
 * page already says the run was stopped - the conversation's own stop line, a
 * subagent's own one — so such a card only repeats it (owner 2026-11-23).
 * Bound to the runtime's tool.StoppedCardSaysNothingFacts: the facts carry
 * the canceled head's target and suffix.
 */
export function stoppedCardSaysNothing(step: SubagentToolStep): boolean {
  const facts = cardFactsFrom(step.cardFacts)
  if (!facts) return false
  if (String(facts.status ?? '').trim().toLowerCase() !== 'canceled') return false
  return !String(facts.target ?? '').trim() && !String(facts.suffix ?? '').trim()
}

/**
 * toolStepFromRow rebuilds one card from a persisted tool row. The row's card
 * facts are its display data (plan 521E); the stored tool meta names the tool
 * and status the facts carry as well.
 */
export function toolStepFromRow(row: { toolStepId?: string | null; toolMetaJson?: string | null; partsJson?: string | null; subagentCall?: SubagentCall | null; cardFacts?: CardFacts | null; error?: string }, call?: StoredToolCall): SubagentToolStep {
  const display = parseToolDisplayPart(row.partsJson)
  const meta = { ...toolMetaRecord(row.toolMetaJson), ...toolMetaRecord(display.toolMetaJson) }
  const toolName = metaString(meta, 'tool_name') || String(call?.name ?? '').trim()
  const status = metaString(meta, 'status') || 'completed'
  const input = meta.input && typeof meta.input === 'object' && !Array.isArray(meta.input)
    ? meta.input as Record<string, unknown>
    : undefined
  const denyFeedback = metaString(meta, 'deny_feedback')
  const cardFacts = cardFactsFrom(row.cardFacts)
  return {
    stepId: String(row.toolStepId ?? '').trim() || String(call?.id ?? '').trim(),
    toolName,
    ...(input ? { input } : {}),
    ...(denyFeedback ? { denyFeedback } : {}),
    status,
    // A failed row's reason, read back by the gateway out of the stored body
    // (plan 425 D2): the reloaded card shows the sentence the live one showed
    // instead of re-rendering the failure envelope as Markdown.
    ...(row.error ? { error: row.error } : {}),
    category: metaString(meta, 'category') || undefined,
    skillName: metaString(meta, 'skill_name') || undefined,
    skillPath: metaString(meta, 'skill_path') || undefined,
    ...previewFieldsFromMeta(meta),
    subagentCall: row.subagentCall ?? undefined,
    ...(cardFacts ? { cardFacts } : {}),
    // A kept-plan exit says so on the row's own meta (plans 148/153), so a
    // reloaded card keeps the fact the live one showed.
    ...(metaBool(meta, 'plan_only') ? { planOnly: true } : {}),
  }
}

/**
 * isActivityUserOrigin reports whether a user-role row is a turn's own
 * activity rather than a prompt the reader (or the scheduler) sent: a peer
 * letter, a peer delivery note, a background process's exit note (plan 563).
 */
export function isActivityUserOrigin(origin: string | undefined): boolean {
  return origin === 'peer' || origin === 'peer_status' || origin === 'process'
}

/**
 * continuesOpenTurn decides whether an activity row belongs to the turn the
 * previous rows were building, or opens a new implicit one (plan 563).
 *
 * The row's run is the turn boundary: the same run continues, a different run
 * opens a new turn. A legacy row carrying no run id continues an open
 * accumulator (the run it belongs to is the one being built), while a runless
 * peer receipt always stays with the context it reports on — and a runless
 * process note after a closed turn opens the turn its exit started.
 */
export function continuesOpenTurn(origin: string, rowRunId: string, openRunId: string, hasOpenTurn: boolean): boolean {
  if (rowRunId) return openRunId ? rowRunId === openRunId : hasOpenTurn
  if (origin === 'peer_status') return true
  return hasOpenTurn
}

/**
 * continuesLiveActivityTurn is the live counterpart of continuesOpenTurn.
 * activeRunId alone cannot decide it: turn_started names an idle peer's new run
 * before input_delivered arrives. A send-owned run, a real prompt in that run,
 * visible assistant work, or the implicit turn's first activity all make the
 * delivery a continuation; an empty observer host alone does not.
 */
export function continuesLiveActivityTurn(messages: readonly ChatMessage[], runId: string, sendOwned = false): boolean {
  if (!runId || sendOwned) return true
  return messages.some((message) => {
    if (String(message.runId ?? '').trim() !== runId) return false
    if (message.beginsConversationTurn === true) return true
    if (message.role === 'user') return !isActivityUserOrigin(String(message.origin ?? '').trim())
    if (message.role !== 'assistant') return false
    if (String(message.content ?? '').trim()) return true
    if ((message.blocks ?? []).length || (message.planUpdates ?? []).length || (message.planBlocks ?? []).length) return true
    return Boolean(message.plan || message.turnDiffs?.length)
  })
}

/**
 * conversationFromTranscript rebuilds the conversation from stored rows.
 *
 * A turn is one message, whatever number of rows the runtime wrote for it: the
 * agent's prose, its thinking, and the calls it made are blocks on one
 * timeline, in the order they happened. That is the shape a live turn builds as
 * it streams, and a reload that produced any other shape would show the user a
 * different conversation from the one they had just watched - the whole answer
 * in one bubble with the calls stacked above it, or a bubble per row with the
 * cards scattered between them.
 *
 * Two rows never become messages of their own. A tool row is the answer to a
 * call, so it is drawn as that call's card - as a bubble it printed the
 * model-facing JSON on screen as though the agent had said it. An assistant row
 * that only issued calls has no prose, so it contributes cards and no text.
 */
export function conversationFromTranscript(
  rows: ChatMessageRecord[],
  renderPlan: (plan: ExecutionPlan) => boolean = () => true,
  planCardsByRun?: ReadonlyMap<string, number>,
): ChatMessage[] {
  const roleOf = (row: ChatMessageRecord) => String(row.role ?? '').trim().toLowerCase()
  // A successful session_todo row is represented by the plan card its run's
  // plan_updated event draws, never by a tool card: that is the one answer
  // event.ToolStepRendersAsPlan gives the live hook. Each run's rows consume
  // only its own cards, so a migrated row with no run of its own keeps its
  // card instead of stealing another run's update.
  const remainingPlanCards = planCardsByRun ? new Map(planCardsByRun) : undefined
  const planToolRowYieldsCard = (row: ChatMessageRecord | undefined, step: SubagentToolStep): boolean => {
    if (!remainingPlanCards || !row || !planEmittingTool(step.toolName)) return false
    const status = String(step.status ?? '').trim().toLowerCase()
    if (status && status !== 'completed') return false
    const runId = String(row.runId ?? '').trim()
    if (!runId) return false
    const left = remainingPlanCards.get(runId) ?? 0
    if (left <= 0) return false
    remainingPlanCards.set(runId, left - 1)
    return true
  }
  const calls = new Map<string, StoredToolCall>()
  const toolRowByCall = new Map<string, ChatMessageRecord>()
  for (const row of rows) {
    if (roleOf(row) === 'assistant') {
      for (const call of parseStoredToolCalls(row.partsJson)) calls.set(call.id, call)
      continue
    }
    if (roleOf(row) !== 'tool') continue
    const stepId = String(row.toolStepId ?? '').trim()
    // The first row wins: a call id can be persisted twice by a replayed turn,
    // and the second copy is the same card, not another one.
    if (stepId && !toolRowByCall.has(stepId)) toolRowByCall.set(stepId, row)
  }

  const out: ChatMessage[] = []
  let turn: ChatMessage | null = null
  // The run the conversation turn being rebuilt belongs to (plan 563): a
  // peer, delivery or process row compares its own run with this one. It
  // outlives the assistant accumulator, because a peer row closes that
  // accumulator while the turn it sits in goes on.
  let turnRunId = ''
  const drawn = new Set<string>()
  // Where the blocks of the last assistant row that issued calls begin: the
  // reasoning of that response is written after the row (the calls are flushed
  // as they are dispatched, the thinking as its block closes), yet it came
  // first, and live drew it first.
  let callResponse: { row: number; at: number; turn: ChatMessage } | null = null
  const openTurn = (row: ChatMessageRecord, index: number) => {
    if (turn) return turn
    turn = {
      id: row.id || (row.rowId ? `message-${row.rowId}` : `assistant-${index}`),
      role: 'assistant',
      content: '',
      blocks: [],
      rowId: Number(row.rowId) || undefined,
    }
    out.push(turn)
    return turn
  }
  const spoken: string[] = []
  const closeTurn = () => {
    if (!turn) return
    turn.content = spoken.join('\n\n')
    if (!turn.blocks?.length) delete turn.blocks
    spoken.length = 0
    turn = null
  }

  rows.forEach((row, index) => {
    const role = roleOf(row)
    if (role === 'user') {
      // A peer letter, a delivery note and a process exit note are activity
      // rows of a turn, not prompts (plan 563): the reload has to keep which of
      // them continues the run's turn and which opens a new implicit turn.
      const origin = String(row.origin ?? '').trim()
      const rowRunId = String(row.runId ?? '').trim()
      const activityRow = isActivityUserOrigin(origin)
      const begins = activityRow
        ? !continuesOpenTurn(origin, rowRunId, turnRunId, Boolean(turn))
        : undefined
      if (!activityRow) turnRunId = ''
      else if (begins) turnRunId = rowRunId
      closeTurn()
      const attachments = row.attachments ?? []
      out.push({
        id: row.id || (row.rowId ? `message-${row.rowId}` : `user-${index}`),
        role: 'user',
        content: row.content ?? '',
        rowId: Number(row.rowId) || undefined,
        runId: String(row.runId ?? '').trim() || undefined,
        ...(begins !== undefined ? { beginsConversationTurn: begins } : {}),
        ...(attachments.length ? { attachments } : {}),
        ...(row.memoryCitation ? { memoryCitation: row.memoryCitation } : {}),
        ...(row.origin ? { origin: row.origin } : {}),
        ...(row.createdAt ? { createdAt: row.createdAt } : {}),
        ...(row.peerFromName ? { peerFromName: row.peerFromName } : {}),
        ...(row.peerBody ? { peerBody: row.peerBody } : {}),
        ...(row.peerMark ? { peerMark: row.peerMark } : {}),
        ...(row.peerTone !== undefined ? { peerTone: row.peerTone } : {}),
        ...(row.peerReceipts?.length ? { peerReceipts: row.peerReceipts } : {}),
        // A background process's exit note (plan 518): the card reads these
        // four facts the gateway read out of the reminder, never the reminder.
        ...(row.processExitBody !== undefined ? { processExitBody: row.processExitBody } : {}),
        ...(row.processExitFailed !== undefined ? { processExitFailed: row.processExitFailed } : {}),
        ...(row.processExitCode !== undefined ? { processExitCode: row.processExitCode } : {}),
        ...(row.processExitSignal !== undefined ? { processExitSignal: row.processExitSignal } : {}),
      })
      return
    }
    // Every other row of a run keeps the turn's run in hand (plan 563): a peer
    // or process row that follows compares its run with it.
    const rowRun = String(row.runId ?? '').trim()
    if (rowRun) turnRunId = rowRun
    if (role === 'goal') {
      // The server places each of a goal's lines where the live conversation
      // drew it; all of them belong to the turn working toward the goal.
      const goal = goalFromHistoryRow(row.goal ?? undefined)
      if (!goal) return
      const current = openTurn(row, index)
      current.blocks = [...(current.blocks ?? []), { kind: 'goal', id: goalBlockId(goal, current.blocks?.length ?? 0), goal }]
      return
    }
    if (role === 'compaction') {
      // The server places each finished compaction where the live
      // conversation drew it, so it joins the turn it sits in: first in the
      // answer to the message it made room for, between the steps of a turn it
      // ran in the middle of, or on its own when the user asked for it.
      const compaction = compactionFromHistoryRow(row.compaction ?? undefined)
      if (!compaction) return
      // The one the user asked for is a turn of its own, as it was live.
      const ownTurn = compaction.trigger === 'manual'
      if (ownTurn) closeTurn()
      const current = openTurn(row, index)
      current.blocks = [...(current.blocks ?? []), { kind: 'compaction', id: compactionBlockId(compaction.compactionId), compaction }]
      if (ownTurn) closeTurn()
      return
    }
    if (role === 'worked') {
      // The line that closed a run, after the last row it wrote, whatever
      // ended it. A run that said nothing - one that failed at once - has no
      // turn of its own yet, and its line is that turn.
      const current = openTurn(row, index)
      applyRunWorkedLine(current, row)
      closeTurn()
      return
    }
    if (role === 'tool') {
      // Answered in call order beside the row that issued it. One that no
      // assistant row claims - a misattributed or repaired row - keeps its own
      // place rather than disappearing.
      const stepId = String(row.toolStepId ?? '').trim()
      if (!stepId || drawn.has(stepId)) return
      // A delivered review closed this gate, not the user: the row's body is
      // the delivery drop key, so the row draws nothing. A canceled gate's
      // settled row draws nothing either — the wait's only record is the
      // approval confirmation line.
      if (isPlanReviewDeliveredRow(row)) return
      if (isCardlessExitRow(row)) return
      // A call a queued user message took the turn from never ran: the row's
      // body is the drop key, so the row draws nothing.
      if (isHiddenRunRow(row)) return
      const current = openTurn(row, index)
      drawn.add(stepId)
      const step = toolStepFromRow(row, calls.get(stepId))
      if (planToolRowYieldsCard(row, step)) return
      current.blocks = [...(current.blocks ?? []), { kind: 'tool', step }]
      return
    }
    const current = openTurn(row, index)
    const text = String(row.content ?? '')
    if (role === 'reasoning') {
      // A row written before the provider's zero-width characters were
      // cleaned holds a thinking block with nothing a reader can see: the
      // card it draws would be empty. It is not a thought, so the row draws
      // nothing.
      const thought = cleanReasoningText(text)
      if (thought.trim()) {
        // The row carries how long the model spent on the block, so a reload
        // draws the same "Thought for Ns" the live view showed.
        const durationMs = parseReasoningTimingMs(row.partsJson)
        const thinking: TimelineBlock = { kind: 'thinking', text: thought, open: false, startedAt: 0, durationMs }
        const blocks = [...(current.blocks ?? [])]
        if (callResponse && callResponse.row === index - 1 && callResponse.turn === current) {
          // The thinking of the response whose row came just before: ahead of
          // that response's text and cards, where live drew it.
          blocks.splice(callResponse.at, 0, thinking)
          callResponse = { ...callResponse, row: index, at: callResponse.at + 1 }
        } else {
          blocks.push(thinking)
        }
        current.blocks = blocks
      }
      return
    }
    callResponse = parseStoredToolCalls(row.partsJson).length
      ? { row: index, at: current.blocks?.length ?? 0, turn: current }
      : null
    if (text.trim()) {
      spoken.push(text)
      current.blocks = [...(current.blocks ?? []), { kind: 'assistant', text, open: false }]
    }
    for (const call of parseStoredToolCalls(row.partsJson)) {
      if (drawn.has(call.id)) continue
      const answer = toolRowByCall.get(call.id)
      // A call a queued user message took the turn from never ran: its row is
      // the drop key, so it draws nothing - no card, and no gate anchor
      // either, because the gate never opened. The row still belongs to this
      // call, so it is claimed here.
      if (answer && isHiddenRunRow(answer)) {
        drawn.add(call.id)
        continue
      }
      // The exit-plan gate holds no card while it waits, and none once a run
      // stopped on it or a delivered review closed it: only its settled answers
      // draw. Its anchor always marks where the call sits, because the records
      // about it — the lines its decisions printed, the review it asked for —
      // belong right there, in the order they happened.
      if (isExitPlanGate(String(call.name ?? ''))) {
        drawn.add(call.id)
        current.blocks = [...(current.blocks ?? []), { kind: 'gate', id: gateAnchorId(call.id), stepId: call.id }]
        if (answer && !isPlanReviewDeliveredRow(answer) && !isCardlessExitRow(answer)) {
          current.blocks = [...current.blocks, { kind: 'tool', step: toolStepFromRow(answer, call) }]
        }
        continue
      }
      drawn.add(call.id)
      // A dispatch call with no row of its own is the subagent card's to draw
      // (from its execution's events): a second, canceled card for the same
      // call would be a card the terminal does not show.
      if (!answer && isSubagentDispatchTool(String(call.name ?? ''))) continue
      // A call with no tool row never ran: the gate the user canceled, or a
      // call an interruption stopped. It is a card all the same, and a
      // canceled one - the same thing the terminal shows for it.
      const step = answer ? toolStepFromRow(answer, call) : canceledToolStep(call)
      if (answer && planToolRowYieldsCard(answer, step)) continue
      current.blocks = [...(current.blocks ?? []), { kind: 'tool', step }]
    }
    applyTranscriptRowMetadata(current, row, renderPlan)
  })
  closeTurn()
  return out
}

/**
 * subagentBlocksFromTranscript rebuilds one subagent execution's words from the
 * rows of its own worker session. A subagent's answer, thinking and tool cards
 * are written into that worker session exactly as the conversation's are, so
 * the reload runs them through the same conversion - one turn's rows becoming
 * one timeline - and keeps only the blocks a subagent view draws from them.
 *
 * Only the text-bearing blocks are taken: the run's worked line, a delivered
 * steer's user row and the goal/compaction cards stay with the lifecycle events
 * that own them, and the dispatching prompt stays the spawn event's own block.
 * One worker session holds every execution of that subagent, so the caller
 * filters to the rows of the execution it is replaying.
 */
export function subagentBlocksFromTranscript(
  rows: ChatMessageRecord[],
  planCardsByRun?: ReadonlyMap<string, number>,
): TimelineBlock[] {
  const out: TimelineBlock[] = []
  for (const message of conversationFromTranscript(rows, undefined, planCardsByRun)) {
    for (const block of message.blocks ?? []) {
      if (block.kind === 'assistant' || block.kind === 'thinking' || block.kind === 'tool') out.push(block)
    }
  }
  return out
}

/**
 * WorkerBody walks one execution's rebuilt blocks as its events replay. The
 * durable log keeps no text deltas (they are pushed, never stored), so a tool
 * event says how far to walk: every block up to and including that call's card
 * — the thinking and answers before it with it — and the execution's end draws
 * whatever is left. A log that still holds deltas spends one block at each
 * group boundary, as before. `cursor` is the next block; `group` names the
 * group the last delta belonged to; `drawn` the calls whose card is already on
 * screen, so their other event is swallowed instead of drawing a second card.
 */
interface WorkerBody {
  agentId: string
  blocks: TimelineBlock[]
  cursor: number
  group: 'thinking' | 'assistant' | ''
  drawn: Set<string>
}

/** replayEventKey names one event of a replayed log: its id, else its place in the log. */
function replayEventKey(evt: ForebrainRunEvent): string {
  return String(evt.id ?? '').trim() || `seq:${Number(evt.sequence ?? 0)}`
}

/**
 * applyTranscriptRowMetadata folds one assistant row's per-turn metadata onto
 * the turn it belongs to. The runtime writes these on whichever row it finished
 * on, and the turn is one message, so the last row carrying a value owns it -
 * the same way a live turn ends up with the last values its run reported.
 */
function applyTranscriptRowMetadata(
  message: ChatMessage,
  row: ChatMessageRecord,
  renderPlan: (plan: ExecutionPlan) => boolean,
) {
  if (String(row.runId ?? '').trim()) message.runId = String(row.runId).trim()
  if (row.memoryCitation) message.memoryCitation = row.memoryCitation
  if (!row.planJson) return
  try {
    const planVal = toCamelCase(JSON.parse(row.planJson) as Record<string, unknown>) as unknown as ExecutionPlan
    if (!renderPlan(planVal)) return
    message.plan = planVal
    message.planBlocks = [{ plan: planVal }]
  } catch {
    //
  }
}

/**
 * applyRunWorkedLine closes a turn with the run's worked line from its history
 * row: the run's clock, and its checklist facts the same way the live run end
 * carried them.
 */
function applyRunWorkedLine(message: ChatMessage, row: ChatMessageRecord) {
  if (String(row.runId ?? '').trim()) message.runId = String(row.runId).trim()
  if (row.runStartedAt) message.runStartedAt = String(row.runStartedAt)
  if (row.runFinishedAt) message.runFinishedAt = String(row.runFinishedAt)
  if (row.workedDurationMs != null) message.workedDurationMs = Number(row.workedDurationMs)
  if (row.firstTokenMs != null) message.firstTokenMs = Number(row.firstTokenMs)
  const planTotal = Number(row.planTotal)
  if (Number.isFinite(planTotal) && planTotal > 0) {
    const planDone = Number(row.planDone)
    message.workedPlanTotal = planTotal
    message.workedPlanDone = Number.isFinite(planDone) ? planDone : 0
  }
}

/**
 * spokenText is a turn's prose on its own: its assistant blocks joined the way
 * separate responses read as one answer. It is what `content` carries for the
 * things that want the answer as text - copying it, the last-answer ref - while
 * the timeline is what renders.
 */
export function spokenText(blocks: TimelineBlock[]): string {
  return blocks.filter((block) => block.kind === 'assistant').map((block) => block.text).join('\n\n')
}

/**
 * withSpokenDelta puts streamed text on the turn's timeline and re-derives its
 * prose. Text after thinking closes the thinking block, the way the terminal
 * finalises reasoning before it prints the answer.
 */
export function withSpokenDelta(message: ChatMessage, text: string, eventId?: string, occurredAt?: unknown): ChatMessage {
  const blocks = appendStreamedText(
    closeStreamedBlocks(message.blocks ?? [], ['thinking'], occurredAt),
    'assistant',
    text,
    eventId,
    occurredAt,
  )
  return { ...message, blocks, content: spokenText(blocks) || NOTHING_SAID_YET }
}

/**
 * withSettledTurnText closes a turn's streamed blocks and reconciles them with
 * the answer the run reported, then re-derives its prose from what is left.
 */
export function withSettledTurnText(message: ChatMessage, finalText: string, occurredAt?: unknown): ChatMessage {
  const blocks = settleFinalAnswerBlock(
    closeStreamedBlocks(message.blocks ?? [], ['assistant', 'thinking'], occurredAt),
    finalText,
  )
  return { ...message, blocks, content: spokenText(blocks) || finalText || message.content }
}

/**
 * toolStepPending reports a card the runtime has not finished with: dispatched,
 * running, or held at a gate.
 */
function toolStepPending(step: SubagentToolStep): boolean {
  const status = String(step.status ?? '').trim().toLowerCase()
  return status === '' || status === 'running' || status === 'pending' || status === 'awaiting approval'
}

/**
 * cancelPendingToolBlocks marks every card the run never finished as canceled,
 * which is what the terminal stamps on them when a run aborts
 * (Renderer.FinalizePendingTools). Without it a stopped turn kept showing its
 * last call as still waiting, and a reload - where the same call has no result
 * row and is rebuilt as canceled - disagreed with what was on screen.
 */
export function cancelPendingToolBlocks(blocks: TimelineBlock[]): TimelineBlock[] {
  return blocks
    .map((block) => {
      if (block.kind !== 'tool' || !toolStepPending(block.step)) return block
      const facts = block.step.cardFacts
      return {
        ...block,
        step: {
          ...block.step,
          status: 'canceled',
          ...(facts ? { cardFacts: { ...facts, status: 'canceled', action: 'Canceled', suffix: '' } } : {}),
        },
      }
    })
    // A card the stop left with nothing to say is dropped rather than re-badged
    // as "Canceled / (no output)": the turn's own stop line is the one account
    // of it (tool.StoppedCardSaysNothingFacts).
    .filter((block) => !(block.kind === 'tool' && stoppedCardSaysNothing(block.step)))
}

/**
 * withCancelledTurn closes what a stopped turn had streamed. A turn that said
 * nothing before it was stopped still needs a bubble saying so, which is the one
 * sentence the surface has for it.
 */
/**
 * NOTHING_SAID_YET is what a turn shows while its run has produced no text.
 * It is a placeholder, never the turn's text: a run that ends without saying
 * anything has no content, not three dots.
 */
const NOTHING_SAID_YET = '...'

/**
 * How long a dropped observation socket waits before it is opened again: half
 * a second at first, doubling up to a quarter minute. Short waits are what a
 * blip needs — a reconnect replays the durable tail from its cursor, so the
 * conversation is whole again as soon as the line is — while a gateway that
 * stays down is not helped by a page knocking five times a second.
 */
const OBSERVER_RECONNECT_MIN_MS = 500
const OBSERVER_RECONNECT_MAX_MS = 15_000
/** Failed re-opens in a row before the page stops calling the line "reconnecting". */
const OBSERVER_OFFLINE_AFTER_FAILURES = 3

/**
 * withRunError ends a turn on its failure: what streamed is closed, and the
 * error is the turn's last block — drawn in the conversation, above the worked
 * line, the way the terminal draws it. A run reports its failure once on the
 * page however many channels carry it, so the block is keyed by the run.
 */
export function withRunError(message: ChatMessage, runId: string | null | undefined, text: string, detail: ProviderErrorDetail | null, occurredAt?: unknown): ChatMessage {
  const id = String(runId ?? '').trim() ? `error:${String(runId).trim()}` : undefined
  const closed = closeStreamedBlocks(message.blocks ?? [], ['assistant', 'thinking'], occurredAt)
  if (id && closed.some((block) => block.kind === 'error' && block.id === id)) {
    return { ...message, blocks: closed }
  }
  const block: TimelineBlock = { kind: 'error', ...(id ? { id } : {}), text, ...(detail ? { detail } : {}) }
  return { ...message, blocks: [...closed, block] }
}

export function withCancelledTurn(message: ChatMessage, occurredAt?: unknown): ChatMessage {
  const blocks = cancelPendingToolBlocks(
    closeStreamedBlocks(message.blocks ?? [], ['assistant', 'thinking'], occurredAt),
  )
  const said = spokenText(blocks)
  return { ...message, blocks, content: said.trim() ? said : translate('chat.cancelled') }
}

/**
 * settleFinalAnswerBlock reconciles a turn's last words with the answer the run
 * reported.
 *
 * A run that streamed its answer already has it on the timeline, split around
 * whatever it called in between, so the reported answer adds nothing. A run that
 * streamed nothing - a provider that only returns a finished message - has no
 * block at all, and this is where its answer becomes one. The one case in
 * between is a single uninterrupted response the stream under-delivered: there
 * the reported answer is the longer, complete text and replaces what arrived.
 */
export function settleFinalAnswerBlock(blocks: TimelineBlock[], finalText: string): TimelineBlock[] {
  const text = finalText.trim()
  if (!text) return blocks
  const spoken = blocks.filter((block) => block.kind === 'assistant')
  if (spoken.length === 0) {
    return [...blocks, { kind: 'assistant', text: finalText, open: false }]
  }
  if (blocks.length !== 1 || spoken[0].kind !== 'assistant' || spoken[0].text.length >= finalText.length) {
    return blocks
  }
  return [{ ...spoken[0], text: finalText }]
}

/**
 * upsertToolBlock replaces the card for a call in place, or opens a new one.
 * A completion must not add a second card for a call already on screen.
 */
export function upsertToolBlock(blocks: TimelineBlock[], step: SubagentToolStep, eventId?: string): TimelineBlock[] {
  const index = blocks.findIndex((block) => block.kind === 'tool' && block.step.stepId === step.stepId)
  if (index >= 0) {
    return blocks.map((block, i) => (
      i === index && block.kind === 'tool'
        ? { kind: 'tool' as const, id: block.id ?? eventId, step: { ...block.step, ...step } }
        : block
    ))
  }
  return [...blocks, { kind: 'tool', id: eventId, step }]
}

/**
 * upsertApprovalBlock records a gate, or updates the one already holding that
 * action. The action id is the identity: a decision must land on the card the
 * question opened, never beside it.
 *
 * A new gate is placed directly above the call it held, which is where the
 * terminal puts it - "✔ You approved …" reads before "● shell ran". Live that
 * call is the block just opened, so above it is also the end of the timeline;
 * on a reload the whole transcript is already there and the position has to be
 * found. Both arrive at the same place, which is what makes a reloaded
 * conversation identical to the one the user watched.
 */
export function upsertApprovalBlock(
  blocks: TimelineBlock[],
  next: Extract<TimelineBlock, { kind: 'approval' }>,
): TimelineBlock[] {
  const index = blocks.findIndex((block) => block.kind === 'approval' && block.actionId === next.actionId)
  if (index >= 0) {
    return blocks.map((block, i) => (
      i === index && block.kind === 'approval' ? { ...block, ...next, id: block.id || next.id } : block
    ))
  }
  const gated = next.toolStepId
    ? blocks.findIndex((block) => block.kind === 'tool' && block.step.stepId === next.toolStepId)
    : -1
  if (gated >= 0) return [...blocks.slice(0, gated), next, ...blocks.slice(gated)]
  // This fallback only serves a record whose gated card these blocks do not
  // hold - a call an event named that no transcript row drew. A card-less
  // gate's records never come here: they anchor to the gate's own mark.
  const lastTool = blocks.map((block) => block.kind === 'tool').lastIndexOf(true)
  if (lastTool >= 0) return [...blocks.slice(0, lastTool), next, ...blocks.slice(lastTool)]
  return [...blocks, next]
}

/** gateAnchorId is the identity of a card-less call's anchor. */
export function gateAnchorId(stepId: string, actionId = ''): string {
  return stepId ? `gate:${stepId}` : `gate-action:${actionId}`
}

/**
 * placeBeforeGateAnchor puts one of a card-less gate's records directly above
 * its anchor, after the records already there, so they read in the order they
 * arrived. A record already on the timeline is updated where it stands. It
 * returns null when these blocks hold no anchor for the gate. The anchor is
 * matched by the call it names or, failing that, the action that asked.
 */
export function placeBeforeGateAnchor(
  blocks: TimelineBlock[],
  stepId: string,
  actionId: string,
  next: Extract<TimelineBlock, { id: string }>,
): TimelineBlock[] | null {
  const existing = blocks.findIndex((block) => block.kind === next.kind && block.id === next.id)
  if (existing >= 0) return blocks.map((block, i) => (i === existing ? { ...block, ...next } as TimelineBlock : block))
  const anchor = blocks.findIndex((block) => block.kind === 'gate' && (
    (stepId !== '' && block.stepId === stepId) || (actionId !== '' && block.actionId === actionId)
  ))
  if (anchor < 0) return null
  return [...blocks.slice(0, anchor), next, ...blocks.slice(anchor)]
}

/**
 * hasVisibleBlocks reports whether a timeline draws anything. A gate anchor
 * only marks where a card-less call sits, and an approval record draws only
 * the line the surface printed for it (ApprovalCard) - one with no line draws
 * nothing. A turn whose blocks draw nothing shows its text instead.
 */
export function hasVisibleBlocks(blocks?: TimelineBlock[]): boolean {
  return (blocks ?? []).some((block) => {
    if (block.kind === 'gate') return false
    if (block.kind === 'approval') return Boolean(String(block.confirmation ?? '').trim())
    return true
  })
}

/**
 * timelineBlockKey is the v-for key of one block on the activity line. It must
 * come from the block itself: a record inserted in the middle (an approval
 * landing before the card it gates, upsertApprovalBlock) shifts every later
 * block's index, and a positional key would then hand a card's component
 * instance — its open state, the refusal draft in its footer — to a different
 * card. A tool block is identified by its step id and every other kind by its
 * own id; only a block that carries neither falls back to the position.
 */
export function timelineBlockKey(block: TimelineBlock, index: number): string {
  if (block.kind === 'tool') return `tool:${block.step.stepId}`
  if ('id' in block && block.id) return `${block.kind}:${block.id}`
  return `${block.kind}-at-${index}`
}

/**
 * One block of a transcript, in the order it happened. One model serves the
 * conversation and every subagent, because they are the same thing: the
 * terminal retains frames in arrival order — thinking, text, and tool calls
 * interleaved exactly as they occurred — and the web shows the same record.
 * Flattening the text into one paragraph and the tools into a list beside it
 * would lose which text came before which call, which is most of what makes a
 * transcript readable.
 *
 * The conversation never produces a `prompt` block (nobody dispatched it) and a
 * subagent never produces the plan blocks the conversation renders outside this
 * timeline; every other kind is common to both.
 */
export type TimelineBlock =
  | { kind: 'prompt'; id?: string; text: string }
  /**
   * A message the user sent this subagent from its own view: the same
   * transcript position a dispatching prompt takes, drawn as the user's own
   * message rather than the agent's instruction.
   */
  | { kind: 'user'; id?: string; text: string }
  /**
   * A letter another agent wrote to this subagent, handed to it at a tool
   * boundary: the same card the conversation draws for its own letters, on
   * the activity line with the sender's identity block as its node. The
   * engine derived fromName/mark/tone and read the body out of the envelope;
   * content keeps the text as delivered, which the card shows when the engine
   * read no envelope. A surface never parses an envelope itself.
   */
  | { kind: 'letter'; id?: string; fromName?: string; mark?: string; tone?: number; body?: string; content: string; createdAt?: number }
  /**
   * A background process's exit note a subagent was handed (plan 518): the
   * same card the conversation draws, on the activity line the way a letter
   * is. The engine read the body and the exit facts from the note; a surface
   * never parses it.
   */
  | { kind: 'process-exit'; id?: string; body: string; failed: boolean; exitCode?: number; exitSignal?: number }
  | { kind: 'assistant'; id?: string; text: string; open: boolean }
  | { kind: 'thinking'; id?: string; text: string; open: boolean; startedAt: number; durationMs?: number }
  | { kind: 'tool'; id?: string; step: SubagentToolStep }
  | { kind: 'plan'; id?: string; plan: PlanUpdateData }
  /**
   * One execution's closing line: how long it ran, when it finished, and the
   * checklist state it ended with — the same line the conversation closes its
   * own runs with, drawn by the same component. firstTokenMs is how long that
   * execution's model took to start answering, measured once by the engine.
   */
  | { kind: 'worked'; id: string; durationMs: number; finishedAt: string; plan?: WorkedPlanProgress; firstTokenMs?: number }
  /**
   * Where the user interrupted a subagent from its own tab: the step it was
   * on stopped, and the execution waits for the user's next message — the
   * terminal's "Interrupted waiting for your message" line.
   */
  | { kind: 'paused'; id: string }
  /**
   * How one execution the user stopped ended: cancelled or interrupted, in
   * the place it stopped. A stop is not a failure, so it is drawn as the quiet
   * line the card row and the drawer's own icon already use — never the red
   * account a failure gets, and never a second time anywhere else.
   */
  | { kind: 'stopped'; id: string; status: 'cancelled' | 'interrupted'; reason?: string }
  | {
      kind: 'approval'
      id: string
      actionId: string
      actionKind: string
      status: string
      /** The one line the surface printed for the decision, when it printed one. */
      confirmation?: string
      message?: string
      /** The call this gate held, when the record names one. */
      toolStepId?: string
    }
  /**
   * What ended a run in failure, as the last thing its turn says before the
   * worked line. detail carries the classified provider facts, rendered in the
   * viewer's language; text is the runtime's sentence for the rest.
   */
  | { kind: 'error'; id?: string; text: string; detail?: ProviderErrorDetail }
  /** A compaction of this history, drawn as one card from start to end. */
  | { kind: 'compaction'; id: string; compaction: ForebrainCompaction }
  /** A line of a /goal: how it opened, a continuation round, or how it ended. */
  | { kind: 'goal'; id: string; goal: ForebrainGoalLine }
  /**
   * One subagent execution dispatched with no call of its own — a plan
   * review, a runtime dispatch, a legacy ledger record. It is the same card
   * a dispatching call draws, keyed by its execution, and the id makes it
   * idempotent across the event deliveries that name it twice.
   */
  | { kind: 'subagent'; id: string; stepId: string; step: SubagentToolStep }
  /**
   * Where a call that holds no card sits on the timeline — the exit-plan gate,
   * whose wait draws nothing. It draws nothing either: it is the position the
   * gate's records (each line the terminal printed for a decision on it, the
   * plan review it asked for) are placed at, in the order they arrived, so a
   * live turn, a reloaded one and the terminal all read the same.
   */
  | { kind: 'gate'; id: string; stepId: string; actionId?: string }

/**
 * A subagent's own transcript.
 *
 * A subagent talks to the agent that dispatched it, not to the user, so none of
 * this belongs in the conversation the user is having: the terminal keeps it on
 * a separate screen the user opens from the subagent's card, and this is the
 * web surface's equivalent. `task` is the dispatching agent's prompt, which is
 * the first message of that transcript; `text` is what the subagent answered.
 */
export interface SubagentTranscript {
  agentId: string
  agentType: string
  /** What its dispatch called it, e.g. "Goal Evaluator". */
  title?: string
  task: string
  status: 'running' | 'waiting_approval' | 'waiting_input' | 'done' | 'failed' | 'cancelled' | 'interrupted'
  /** The transcript itself, in the order the subagent produced it. */
  blocks: TimelineBlock[]
  inputTokens: number
  outputTokens: number
  /**
   * This subagent's own context budget — how much of its window is left,
   * computed on the model it runs on (plan 006). Read when its view opens and
   * kept current by the token_budget_updated events that carry its roster key.
   */
  tokenBudget?: TokenBudgetData
  startedAt?: string
  finishedAt?: string
  /**
   * This execution's first-token wait — how long its model took to start
   * answering, measured once by the engine. Live it arrives on its own
   * `first_token` op; a reload reads it from the execution's worked row.
   */
  firstTokenMs?: number
  /**
   * The model this execution's spawn announced — the one the run actually
   * uses, as the engine resolved it once. Absent when the spawn predates
   * executions carrying models, and then the view names none rather than
   * borrowing the conversation's.
   */
  modelProvider?: string
  model?: string
  /** The vendor listing's readable name for `model` (`model_name`); display
   *  only, absent when the listing named none. Identity keeps `model`. */
  modelName?: string
  /** The provider whose data describes the model's row, for a custom row:
   *  the row is named by it instead of `custom` (owner 2026-12-14). */
  catalogProvider?: string
  reasoningEffort?: string
  /**
   * The agent's own checklist state, the facts its working line shows and its
   * next worked line closes with. A list spans the agent's executions.
   */
  plan?: WorkedPlanProgress
  /**
   * The network retry this subagent's own stream is waiting on. Its tab's
   * status line becomes it while set, exactly as the conversation's does.
   */
  retry?: TransportRetryStatus
  /** When each execution started, by its id — the clock a worked line counts. */
  executionStarts?: Record<string, string>
  /**
   * Bumped on every change. A view the user is not looking at uses it to show
   * that the subagent has produced something since they last opened it, the
   * way the terminal counts unseen messages on a background screen.
   */
  updatedSeq: number
}

function emptySubagentTranscript(agentId: string): SubagentTranscript {
  return {
    agentId,
    agentType: '',
    task: '',
    status: 'running',
    blocks: [],
    inputTokens: 0,
    outputTokens: 0,
    updatedSeq: 0,
  }
}

/**
 * appendStreamedText grows the open block of this kind, or opens a new one.
 *
 * The terminal buffers streamed text and flushes it as one block when something
 * else interrupts — a tool call, or the end of the run. Closing the block on
 * those same boundaries is what reproduces its transcript: text, then the call
 * it led to, then the next text, rather than one paragraph with the calls
 * hanging off the side.
 */
function eventTimestamp(raw: unknown): number {
  const parsed = Date.parse(String(raw ?? ''))
  return Number.isFinite(parsed) ? parsed : Date.now()
}

function responseStatus(error: unknown): number | undefined {
  const status = Number((error as { response?: { status?: unknown } } | null)?.response?.status)
  return Number.isFinite(status) && status > 0 ? status : undefined
}

/**
 * The gateway's answer when the subagent has already ended: a 409 on its input
 * route is that refusal and only that one (an idle subagent takes no messages,
 * plan 142), so the message it writes needs no reading here.
 */
function subagentEndedRefusal(error: unknown): boolean {
  return error instanceof GatewayHttpError && error.status === 409
}

function appendStreamedText(
  blocks: TimelineBlock[],
  kind: 'assistant' | 'thinking',
  text: string,
  eventId?: string,
  occurredAt?: unknown,
): TimelineBlock[] {
  const last = blocks[blocks.length - 1]
  if (last && last.kind === kind && last.open) {
    const grown = { ...last, text: last.text + text }
    return [...blocks.slice(0, -1), grown]
  }
  if (kind === 'thinking') {
    return [...blocks, { kind, id: eventId, text, open: true, startedAt: eventTimestamp(occurredAt) }]
  }
  return [...blocks, { kind, id: eventId, text, open: true }]
}

/**
 * transportRetryStatusOf reads the status line's retry facts off one
 * transport_retry payload: the n/total progress straight from the event, the
 * countdown deadline from its wait and the HTTP status behind it (0 for
 * transport failures).
 */
function transportRetryStatusOf(payload: Record<string, unknown>): TransportRetryStatus {
  return {
    attempt: Number(payload.retry ?? 0),
    total: Number(payload.total ?? 0),
    deadline: Date.now() + Math.max(0, Number(payload.waitMs ?? 0)),
    status: Number(payload.status ?? 0),
  }
}

function closeStreamedBlocks(
  blocks: TimelineBlock[],
  kinds: ('assistant' | 'thinking')[],
  occurredAt?: unknown,
): TimelineBlock[] {
  const closedAt = eventTimestamp(occurredAt)
  return blocks.map((block) => {
    if (block.kind === 'assistant' && block.open && kinds.includes('assistant')) {
      return { ...block, open: false }
    }
    if (block.kind === 'thinking' && block.open && kinds.includes('thinking')) {
      return { ...block, open: false, durationMs: Math.max(0, closedAt - block.startedAt) }
    }
    return block
  })
}

/** Removes the assistant/thinking blocks still being streamed: the attempt that streamed them died. */
function dropOpenStreamedBlocks(blocks: TimelineBlock[]): TimelineBlock[] {
  return blocks.filter((block) => !((block.kind === 'assistant' || block.kind === 'thinking') && block.open))
}

/**
 * Takes back what the dead attempt showed: the blocks still being streamed
 * always go; a finished-thinking resend also drops trailing finished thinking
 * blocks; a whole-attempt resend (attemptOutput, before any tool call is ready)
 * also drops trailing finished answer-text blocks. Every walk from the tail
 * stops at the first block that is not one of the kinds being withdrawn, so
 * earlier rounds stay. A finish never calls this with the withdrawal flags.
 */
function dropDeadAttemptBlocks(blocks: TimelineBlock[], finishedThinking: boolean, attemptOutput = false): TimelineBlock[] {
  const kept = dropOpenStreamedBlocks(blocks)
  if (!finishedThinking && !attemptOutput) return kept
  const out = [...kept]
  while (out.length > 0) {
    const tail = out[out.length - 1]!
    const isThinking = tail.kind === 'thinking'
    const isAssistant = attemptOutput && tail.kind === 'assistant'
    if (!isThinking && !isAssistant) break
    out.pop()
  }
  return out
}

/**
 * subagentIdFromPayload reports which agent an event belongs to, empty for the
 * primary agent. Text-shaped events carry the roster key at the top level;
 * tool steps carry it on the meta, which is where the runtime tags every step a
 * subagent runs.
 */
export function subagentIdFromPayload(payload: Record<string, unknown>): string {
  const direct = String(payload.agentId ?? '').trim()
  if (direct) return direct
  const meta = payload.toolMeta
  if (meta && typeof meta === 'object') {
    return String((meta as Record<string, unknown>).agentId ?? '').trim()
  }
  return ''
}

function subagentStepMeta(payload: Record<string, unknown>): Record<string, unknown> {
  return (payload.toolMeta && typeof payload.toolMeta === 'object')
    ? payload.toolMeta as Record<string, unknown>
    : {}
}

function subagentStepStatus(payload: Record<string, unknown>, completed: boolean): string {
  const status = String(subagentStepMeta(payload).status ?? '').trim()
  if (status) return status
  return completed ? 'completed' : 'running'
}

/**
 * normalizeApprovalDecision is the one spelling both surfaces store for an
 * approval's outcome. The event carries the action's own status, which is already
 * the lowercase form the terminal shows; this keeps a payload that spells it
 * differently from rendering as a third, unknown state.
 */
export function normalizeApprovalDecision(raw: string): string {
  return String(raw ?? '').trim().toLowerCase() || 'resolved'
}

export type SessionMode = 'agent' | 'plan'
export type RuntimeStatusKind = 'idle' | 'working' | 'reconnecting'

/** The network retry a run is waiting on: what the status line shows instead of "Working". */
export interface TransportRetryStatus {
  attempt: number
  total: number
  /** When the next attempt fires, epoch ms. */
  deadline: number
  /** The failure's HTTP status, 0 for transport errors; picks the generic reason. */
  status: number
}

export interface RuntimeStatus {
  kind: RuntimeStatusKind
  startedAt?: number
  elapsedMs: number
  attempt?: number
  maxAttempts?: number
  message?: string
  toolName?: string
  planCompleted?: number
  planTotal?: number
  /** The round a running /goal is in. */
  goalRound?: number
  /** Set while the goal's check reads the workspace. */
  goalEvaluating?: boolean
  /** How long this run waited for the model's first output, once it arrived. */
  firstTokenMs?: number
  /**
   * The network retry this run is waiting on. While set, it owns the whole
   * status line above the composer — reason, countdown, attempt — and no
   * duration, checklist or first-token wait is drawn beside it.
   */
  retry?: TransportRetryStatus
}

export interface ContextRuntimeSignals {
  compactVersion: number
  budgetVersion: number
  activeRunId?: string
}

type SessionResetOptions = {
  sid: string | null
  loadMessages?: boolean
  loadMode?: boolean
  /** Leave the remembered last conversation alone: the reset only takes a
   *  conversation off the screen (opening a new chat), it does not claim none
   *  was ever open — the new-chat page still preselects its project. */
  keepLastSession?: boolean
}

export function emptyPendingInputPreview(): PendingInputPreview {
  return { pendingSteers: [], rejectedSteers: [], queuedMessages: [] }
}

export function emptyContextRuntimeSignals(): ContextRuntimeSignals {
  return { compactVersion: 0, budgetVersion: 0, activeRunId: undefined }
}

import { getErrorMessage, forebrainApi, GatewayHttpError, openForebrainChatSocket, type ChatAttachmentRecord, type ChatMessageRecord, type ModelCatalogListing, type RunInputResponse, type SessionContextDebug, type PeerAgentRow, type PeerFileRow, type PeerHeldRow, type ProcessRecord } from '@/lib/api'

/**
 * The drawer's own view of the machine (plan 200 §3): the files being edited
 * under this conversation's directory, and the agents other processes host.
 * `held` is kept beside it because the same payload carries both, and the
 * banner and the drawer must never disagree about what is waiting.
 */
export interface PeerDirectoryView {
  files: PeerFileRow[]
  sameTree: PeerAgentRow[]
  other: PeerAgentRow[]
  otherTotal: number
}
import { persistLastSessionId } from '@/composables/useLastSession'
import { parseSideQuestionLine, useSideQuestions } from '@/composables/useSideQuestions'
import { mergeSubmissions, type ComposerSubmission, type SubmittedAttachment } from '@/lib/composerSubmission'
import { currentLocale, t as translate, type I18nKey } from '@/locales'
import { headerLine } from '@/locales/toolHeader'
import { AUTO_CONTINUE_EVENT_TYPES, parseAutoContinue, type AutoContinueEntry, type AutoContinueState } from '@/lib/autoContinue'
import { PAID_TIER_EVENT_TYPE, parsePaidTierOffer, type PaidTierOffer } from '@/lib/paidTier'
import { LSP_RECOMMENDATION_EVENT_TYPE, parseLspRecommendation, type LspRecommendation } from '@/lib/lspRecommendation'
import { noteSessionBound, recordBatchExecution } from '@/lib/batchExecution'
import { liveStateFor, setLiveState } from '@/lib/liveConnection'
import {
  isSupportedForebrainRunEventSchema,
  isTerminalRunEventType,
  parseForebrainGatewayServerHello,
  parseForebrainMcpStatusMessage,
  parseForebrainPeerTreeMessage,
  parseForebrainProcessesMessage,
  parseForebrainRunEventMessage,
  parseForebrainSessionBoundMessage,
  compactionFromHistoryRow,
  goalFromHistoryRow,
  parseCompactionEvent,
  parseGoalEvent,
  FOREBRAIN_GOAL_EVALUATOR_AGENT_TYPE,
  FOREBRAIN_GOAL_EVENT_TYPES,
  parseTokenBudgetPayload,
  FOREBRAIN_COMPACTION_EVENT_TYPES,
  parseTurnDiffPayload,
  FOREBRAIN_GATEWAY_WS_PROTOCOL_VERSION,
  FOREBRAIN_RUN_EVENT_SCHEMA_VERSION,
  type ForebrainCompaction,
  type ForebrainCompactionUpdate,
  type ForebrainGoalLine,
  type ForebrainRunEvent,
  type ForebrainMcpStatus,
  type ForebrainPeerHeldEntry,
} from '@/lib/forebrainGatewayRuntime'

type TranslateFn = (key: I18nKey, params?: Record<string, string | number>) => string

export interface SendOptions {
  sessionId?: string
  modelId?: string
  createBy?: string
  /**
   * What the message attached: uploaded files, and the workspace images the
   * composer's @ picker resolved. The images are sent alongside the text
   * rather than named in it, so the server never has to parse mentions back
   * out of the prompt.
   */
  attached?: Pick<ComposerSubmission, 'attachments' | 'mentionImages'>
  activeInputDisposition?: 'steer' | 'queue'
  /**
   * A pick made in the picker a slash command offered; the message is then
   * that command, and no user bubble is drawn for it — the picked card says
   * what was chosen.
   */
  choice?: SlashChoice
  /**
   * The skill this turn activates — the workshop's equivalent of the
   * terminal's slash handoff. Sent on the first message of a task and
   * validated by the server against the live skill set.
   */
  skillName?: string
  skillPath?: string
}

/** A message a run handed back as it ended, as the gateway reports it. */
interface ReleasedInput {
  text: string
  attachments: string[]
  mentionImages: string[]
}

/** What the conversation knows about one run while projecting its events. */
interface RunProjectionState {
  fullAnswer: string
  runStartedAt?: string
  completedNormally?: boolean
  completedRunId?: string | null
  /** Set for a run this page started: its hand-back is this page's to act on. */
  sentHere?: boolean
  /** The send that started the run has yet to act on what its run hands back. */
  awaitingRelease?: boolean
  released?: ReleasedInput[]
  /**
   * The answer the run's output is drawn into once a steer has been handed to
   * its model: each delivered steer closes the answer so far and opens a new
   * one after it. Unset until the first, when the output goes to the answer
   * the run started with.
   */
  answerMessageId?: string
}

/** The message a run's output is drawn into now (see RunProjectionState.answerMessageId). */
function answerTarget(state: RunProjectionState, startedWith: string): string {
  return state.answerMessageId || startedWith
}

/**
 * A message waiting on the send in flight: sent before that send's run
 * existed — while the conversation was compacted for it, or a command ran —
 * or handed back by its run as it ended. It follows that send: into its run's
 * queue once the run starts, on as the next send when it ends normally, or
 * back to the composer with it when it is withdrawn or fails. settle tells
 * whoever sent it that it has been dealt with.
 */
interface HeldSend {
  text: string
  options: SendOptions
  settle: () => void
}

/** What a sent message attached, the way its history row names it. */
function messageAttachments(attached?: SendOptions['attached']): ChatAttachmentRecord[] {
  return [
    ...(attached?.attachments ?? []).map((attachment) => ({ fileId: attachment.fileId, name: attachment.filename, mediaType: attachment.mediaType })),
    ...(attached?.mentionImages ?? []).map((path) => ({ path, name: path.split('/').filter(Boolean).pop() ?? path })),
  ]
}

/**
 * What a message that says nothing but what it attached shows, as the
 * gateway stores it: a marker for each upload, then one for each image.
 */
function attachedOnlyText(attachments: ChatAttachmentRecord[]): string {
  let images = 0
  return attachments
    .map((attachment) => (attachment.fileId ? `[Attachment ${attachment.name}]` : `[Image #${++images}]`))
    .join('\n')
}

function submissionOf(text: string, options?: SendOptions): ComposerSubmission {
  return {
    text,
    attachments: options?.attached?.attachments ?? [],
    mentionImages: options?.attached?.mentionImages ?? [],
  }
}

/** How a held message reads in the queue, as the gateway previews queued input. */
function heldPreviewText(held: HeldSend): string {
  const text = held.text.trim()
  if (text) return text
  const attached = (held.options.attached?.attachments.length ?? 0) + (held.options.attached?.mentionImages.length ?? 0)
  return attached === 1 ? '1 attachment' : `${attached} attachments`
}

export function applyAssistantRunEventMetadata(
  message: ChatMessage,
  evt: Pick<ForebrainRunEvent, 'type' | 'payload'>,
): ChatMessage {
  const payload = normalizeRunEventPayload(evt.payload)
  switch (evt.type) {
    case 'token_budget_updated': {
      const tokenBudget = parseTokenBudgetPayload(payload)
      return tokenBudget ? { ...message, tokenBudget } : message
    }
    case 'plan_updated': {
      const planUpdate = parsePlanUpdatePayload(payload)
      return planUpdate ? applyPlanUpdateToMessage(message, planUpdate) : message
    }
    default:
      return message
  }
}

function normalizeRunEventPayload(raw: unknown): Record<string, unknown> | undefined {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return undefined
  return toCamelCase(raw as Record<string, unknown>) as Record<string, unknown>
}

function stringList(v: unknown): string[] {
  if (!Array.isArray(v)) return []
  return v.map((item) => String(item ?? '').trim()).filter(Boolean)
}

/** One delivery note's receipt rows, as the engine read them out of its own
 *  summary (plan 420). The payload is an untyped record, so every field is
 *  coerced here rather than spread onto the message: what arrives is drawn. */
function peerReceiptList(v: unknown): PeerReceipt[] {
  if (!Array.isArray(v)) return []
  return v.map((raw) => {
    const row = (raw ?? {}) as Record<string, unknown>
    const reason = String(row.reason ?? '').trim()
    return {
      name: String(row.name ?? '').trim(),
      status: String(row.status ?? '').trim(),
      ...(reason ? { reason } : {}),
      mark: String(row.mark ?? '').trim(),
      tone: Number(row.tone ?? 0) || 0,
    }
  })
}

function parsePendingInputPreview(raw: unknown): PendingInputPreview {
  const payload = raw && typeof raw === 'object' && !Array.isArray(raw) ? raw as Record<string, unknown> : {}
  const data = payload.data && typeof payload.data === 'object' && !Array.isArray(payload.data)
    ? payload.data as Record<string, unknown>
    : payload
  return {
    pendingSteers: stringList(data.pendingSteers ?? data.pending_steers),
    rejectedSteers: stringList(data.rejectedSteers ?? data.rejected_steers),
    queuedMessages: stringList(data.queuedMessages ?? data.queued_messages),
  }
}

/** The messages a run's end sends as the next turn, as the gateway reports them. */
function releasedNextInputs(payload: Record<string, unknown>): ReleasedInput[] {
  const inputs = Array.isArray(payload.next) ? payload.next : []
  return inputs.flatMap((raw) => {
    if (!raw || typeof raw !== 'object') return []
    const input = raw as Record<string, unknown>
    return [{
      text: String(input.text ?? ''),
      attachments: stringList(input.attachments),
      mentionImages: stringList(input.mentionImages),
    }]
  })
}

function releasedInputs(payload: Record<string, unknown>): ReleasedInput[] {
  const inputs = Array.isArray(payload.inputs) ? payload.inputs : []
  return inputs.flatMap((raw) => {
    if (!raw || typeof raw !== 'object') return []
    const input = raw as Record<string, unknown>
    return [{
      text: String(input.text ?? ''),
      attachments: stringList(input.attachments),
      mentionImages: stringList(input.mentionImages),
    }]
  })
}

/**
 * Canonical titles the engine sends with a plan update, mapped to the localized
 * name the card shows. The engine speaks English ("Updated Plan"); a Chinese
 * interface says 更新待办. A title not in the map renders as itself, so an
 * engine that invents a new one never shows a blank.
 */
const ENGINE_TITLES: Record<string, I18nKey> = {
  'Updated Plan': 'chat.updatedPlan',
}

function parsePlanUpdatePayload(raw: unknown): PlanUpdateData | null {
  const payload = raw && typeof raw === 'object' && !Array.isArray(raw) ? raw as Record<string, unknown> : null
  if (!payload) return null
  const data = payload.data && typeof payload.data === 'object' && !Array.isArray(payload.data)
    ? payload.data as Record<string, unknown>
    : payload
  const rawItems = Array.isArray(data.items) ? data.items : []
  const items = rawItems
    .map((item) => item && typeof item === 'object' && !Array.isArray(item) ? item as Record<string, unknown> : null)
    .filter((item): item is Record<string, unknown> => Boolean(item))
    .map((item) => ({
      id: typeof item.id === 'string' ? item.id : undefined,
      content: String(item.content ?? '').trim(),
      status: String(item.status ?? 'pending').trim() || 'pending',
    }))
    .filter((item) => item.content)
  const completed = typeof data.completed === 'number'
    ? data.completed
    : typeof data.completed === 'string'
      ? Number.parseInt(data.completed, 10)
      : undefined
  const total = typeof data.total === 'number'
    ? data.total
    : typeof data.total === 'string'
      ? Number.parseInt(data.total, 10)
      : undefined
  const rawTitle = String(data.title ?? '').trim()
  const engineTitle = ENGINE_TITLES[rawTitle]
  return {
    title: (engineTitle ? translate(engineTitle) : rawTitle) || translate('chat.updatedPlan'),
    completed: Number.isFinite(completed) ? completed : undefined,
    total: Number.isFinite(total) ? total : undefined,
    items,
    agentId: String(data.agentId ?? '').trim() || undefined,
  }
}

/**
 * planCardCountsByRun counts the plan cards a replayed event log holds for each
 * run. A transcript's successful session_todo rows yield to these cards only
 * within their own run; a migrated row without a run keeps its own card.
 */
function planCardCountsByRun(events: ForebrainRunEvent[]): Map<string, number> {
  const out = new Map<string, number>()
  for (const evt of events) {
    if (String(evt.type ?? '').trim() !== 'plan_updated') continue
    const runId = String(evt.runId ?? '').trim()
    if (!runId) continue
    const payload = parsePlanUpdatePayload(normalizeRunEventPayload(evt.payload) ?? evt.payload)
    if (!payload) continue
    out.set(runId, (out.get(runId) ?? 0) + 1)
  }
  return out
}

/**
 * attachPlanUpdatesToHistoryPage folds a session's plan updates onto the
 * messages of an older transcript page, in event order. Those messages were not
 * on screen during the first event replay, so their plan cards were not
 * attached then; attaching them here is what lets the older page draw the same
 * checklist card live did, and keeps its session_todo rows yielding to it.
 */
function attachPlanUpdatesToHistoryPage(page: ChatMessage[], events: ForebrainRunEvent[]): void {
  if (!page.length || !events.length) return
  const byRun = new Map<string, ChatMessage>()
  for (const message of page) {
    const runId = String(message.runId ?? '').trim()
    if (message.role !== 'assistant' || !runId) continue
    // The last assistant message of a run is the one the live projection
    // folds the run's updates onto.
    byRun.set(runId, message)
  }
  if (!byRun.size) return
  for (const evt of events) {
    if (String(evt.type ?? '').trim() !== 'plan_updated') continue
    const message = byRun.get(String(evt.runId ?? '').trim())
    if (!message) continue
    const payload = parsePlanUpdatePayload(normalizeRunEventPayload(evt.payload) ?? evt.payload)
    if (!payload) continue
    const updated = applyPlanUpdateToMessage(message, payload)
    message.planUpdates = updated.planUpdates
  }
}

function compactionBlockId(compactionId: string): string {
  return `compaction:${compactionId}`
}

function goalBlockId(goal: ForebrainGoalLine, position: number): string {
  return goal.phase === 'round' ? `goal:round:${goal.round ?? position}` : `goal:${goal.phase}:${position}`
}

/**
 * appendGoalLine adds one of a goal's lines where the timeline stands. What
 * was streamed before it is closed first, so a round's answer never runs into
 * the next one.
 */
export function appendGoalLine(blocks: TimelineBlock[], goal: ForebrainGoalLine, occurredAt?: unknown): TimelineBlock[] {
  return [
    ...closeStreamedBlocks(blocks, ['assistant', 'thinking'], occurredAt),
    { kind: 'goal', id: goalBlockId(goal, blocks.length), goal },
  ]
}

/**
 * applyCompactionUpdate moves a compaction's card: the first event of a
 * compaction adds it where the timeline stands, and every later one updates it
 * in place. Its percentage only rises, and a finished compaction reads 100.
 * Text streamed before the card is closed first, as it is before a tool call.
 */
export function applyCompactionUpdate(blocks: TimelineBlock[], update: ForebrainCompactionUpdate, occurredAt?: unknown): TimelineBlock[] {
  const index = blocks.findIndex((block) => block.kind === 'compaction' && block.compaction.compactionId === update.compactionId)
  const defined = Object.fromEntries(Object.entries(update.patch).filter(([, value]) => value !== undefined)) as Partial<ForebrainCompaction>
  if (index < 0) {
    const compaction: ForebrainCompaction = { compactionId: update.compactionId, status: 'running', percent: 0, ...defined }
    return [
      ...closeStreamedBlocks(blocks, ['assistant', 'thinking'], occurredAt),
      { kind: 'compaction', id: compactionBlockId(update.compactionId), compaction },
    ]
  }
  return blocks.map((block, i) => {
    if (i !== index || block.kind !== 'compaction') return block
    const next: ForebrainCompaction = { ...block.compaction, ...defined }
    next.percent = next.status === 'done' ? 100 : Math.max(block.compaction.percent, defined.percent ?? 0)
    return { ...block, compaction: next }
  })
}

export function applyPlanUpdateToMessage(message: ChatMessage, planUpdate: PlanUpdateData): ChatMessage {
  return {
    ...message,
    planUpdates: [...(message.planUpdates ?? []), planUpdate],
  }
}

export function computeWorkedDurationMs(startedAt?: string, finishedAt?: string): number | undefined {
  if (!startedAt || !finishedAt) return undefined
  const start = Date.parse(startedAt)
  const end = Date.parse(finishedAt)
  if (!Number.isFinite(start) || !Number.isFinite(end) || end < start) return undefined
  return end - start
}

/** The checklist facts of a run's worked line, as the engine reported them. */
export interface WorkedPlanProgress {
  done: number
  total: number
}

/**
 * The line that closes every run, however long and however it ended — the
 * terminal's "Worked for" line, as segments the template joins with " ":
 * the duration (a sub-second run counts as 1s), the checklist progress when
 * the turn had one, then the minute it finished when that is known.
 */
export interface WorkedLine {
  label: string
  plan?: WorkedPlanProgress
  time?: string
}

export function formatWorkedDurationLabel(durationMs?: number, tr: TranslateFn = translate, finishedAt?: string, plan?: WorkedPlanProgress): WorkedLine {
  if (durationMs == null || !Number.isFinite(durationMs) || durationMs < 0) return { label: '' }
  let totalSeconds = Math.floor(durationMs / 1000)
  if (totalSeconds === 0 && durationMs > 0) totalSeconds = 1
  const duration = formatElapsedSeconds(totalSeconds)
  const finished = finishedAt ? new Date(finishedAt) : null
  const time = finished && !Number.isNaN(finished.getTime()) ? workedStamp(finished) : undefined
  return {
    label: tr('chat.workedFor', { duration }),
    plan: plan && plan.total > 0 ? plan : undefined,
    time,
  }
}

/**
 * workedStamp is a finished run's moment: the clock alone while the run ended
 * today, and the day in front of it once it did not — the prototype writes
 * "9月18日 23:12" (English "Sep 18 23:12") rather than a bare clock a reader
 * would take for today's.
 */
function workedStamp(date: Date, now: Date = new Date()): string {
  const pad = (value: number) => String(value).padStart(2, '0')
  const clock = `${pad(date.getHours())}:${pad(date.getMinutes())}`
  const sameDay = date.getFullYear() === now.getFullYear()
    && date.getMonth() === now.getMonth()
    && date.getDate() === now.getDate()
  if (sameDay) return clock
  const day = currentLocale.value === 'zh'
    ? `${date.getMonth() + 1}月${date.getDate()}日`
    : `${date.toLocaleDateString('en-US', { month: 'short' })} ${date.getDate()}`
  return `${day} ${clock}`
}

/**
 * thinkingBlockLabel is the header a thinking block shows on every surface: how
 * long the model thought, when that is known, else the neutral label. Live and
 * reload draw the same string, and the web main view and the subagent view
 * share it, so a block reads the same wherever it is shown.
 */
export function thinkingBlockLabel(
  block: Extract<TimelineBlock, { kind: 'thinking' }>,
  tr: TranslateFn = translate,
): string {
  const ms = Number(block.durationMs)
  if (Number.isFinite(ms) && ms > 0) {
    // A positive sub-second thought counts as one second, as the terminal's
    // header does (pkg/tui formatElapsedDuration), so every finished block
    // names its thinking time instead of falling back to the bare label.
    return tr('chat.thoughtFor', { duration: formatElapsedMs(Math.max(ms, 1000)) })
  }
  return tr('chat.thinkingBlock')
}

/**
 * The worked line that closes an assistant turn: duration, checklist progress
 * when the run had one, then the finish time. Every surface that shows a
 * conversation draws it from this, so a run reads the same wherever it ran.
 */
export function workedLineOf(  msg: Pick<ChatMessage, 'role' | 'workedDurationMs' | 'runFinishedAt' | 'workedPlanDone' | 'workedPlanTotal'>,
  tr: TranslateFn = translate,
): WorkedLine {
  if (msg.role !== 'assistant') return { label: '' }
  const plan = msg.workedPlanTotal && msg.workedPlanTotal > 0
    ? { done: msg.workedPlanDone ?? 0, total: msg.workedPlanTotal }
    : undefined
  return formatWorkedDurationLabel(msg.workedDurationMs, tr, msg.runFinishedAt, plan)
}

/** Join a WorkedLine's segments with the worked line's separator. */
export function workedLineText(line: WorkedLine): string {
  return [
    line.label,
    line.plan ? `${line.plan.done}/${line.plan.total}` : '',
    line.time ?? '',
  ]
    .filter(Boolean)
    .join(' ')
}

/**
 * What a run's end records on its answer, whatever ended it — finished, failed
 * or stopped: when it finished, how long it worked, and whether it finished
 * its work at all (the delivery group is drawn only then).
 */
function runEndPatch(finishedAt: string | undefined, elapsedMs: unknown, runStartedAt: string | undefined, plan: WorkedPlanProgress | undefined, artifacts: ArtifactView[] | undefined, completedNormally: boolean): Partial<ChatMessage> {
  const elapsed = Number(elapsedMs)
  const workedDurationMs = elapsedMs != null && Number.isFinite(elapsed) && elapsed >= 0
    ? elapsed
    : computeWorkedDurationMs(runStartedAt, finishedAt)
  return {
    ...(finishedAt ? { runFinishedAt: finishedAt } : {}),
    ...(workedDurationMs != null ? { workedDurationMs } : {}),
    ...(plan && plan.total > 0 ? { workedPlanDone: plan.done, workedPlanTotal: plan.total } : {}),
    ...(artifacts?.length ? { artifacts } : {}),
    completedNormally,
  }
}

/**
 * artifactsOfRunEnd reads the delivered files off any way a run ends (plan
 * 153): `turn_completed` / `turn_error` / `turn_cancelled` carry them at the
 * payload's top level, the socket's own `run_completed` family under `data`.
 * Two spellings, one list; a frame that listed none yields none.
 */
function artifactsOfRunEnd(payload: Record<string, unknown>): ArtifactView[] {
  const top = runFrameArtifacts(payload)
  if (top.length) return top
  const data = payload.data && typeof payload.data === 'object' && !Array.isArray(payload.data)
    ? payload.data as Record<string, unknown>
    : undefined
  return data ? runFrameArtifacts(data) : []
}

/** The engine's checklist facts off a run-end payload, unverified shapes dropped. */
function planProgressOfPayload(payload: Record<string, unknown>): WorkedPlanProgress | undefined {
  const done = Number(payload.planDone)
  const total = Number(payload.planTotal)
  if (!Number.isFinite(total) || total <= 0) return undefined
  return { done: Number.isFinite(done) ? done : 0, total }
}

/** One task of a subagent_* call's facts, mirroring the engine's event.SubagentCallTask. */
export interface SubagentCallTaskFacts {
  index: number
  /** The roster key of the agent the task runs as, when known. */
  key?: string
  title?: string
  agentType?: string
  /** waiting | running | done | failed | cancelled | skipped, or '' while unsaid. */
  status?: string
  error?: string
  timedOut?: boolean
  stopRequested?: boolean
  executionId?: string
  /** The execution's clock as the result reported it, unix seconds. */
  startedAt?: number
  finishedAt?: number
}

/** What one subagent_* tool call is about — the card facts the engine derived once. */
export interface SubagentCall {
  /** run | send | continue | status | wait | close | list | review */
  verb: string
  tasks: SubagentCallTaskFacts[]
}

/**
 * The lifecycle state of one card task as the live event stream bound it: a
 * dispatched execution's own clock and tool progress, settled by its end.
 * What the stream never bound comes from the step's facts instead.
 */
export interface SubagentCallTaskLive {
  agentId: string
  executionId?: string
  title?: string
  agentType?: string
  status?: string
  error?: string
  /** The bound execution's spawn, epoch ms — the row clock starts here. */
  startedAtMs?: number
  /** The bound execution's stop, epoch ms — from the end's finishedAtMs. */
  finishedAtMs?: number
  toolCount?: number
  latestTool?: string
  /** Step ids already counted, so a completion never counts twice. */
  toolStepIds?: string[]
  /** The user interrupted the bound execution, and it waits for their message. */
  paused?: boolean
}

/** One row of a subagent card, ready for the locale and the icons. */
export interface SubagentCallRowView {
  status: 'waiting' | 'running' | 'done' | 'failed' | 'cancelled' | 'interrupted' | 'skipped'
  title: string
  agentId?: string
  clock?: { kind: 'running'; startedAtMs: number; label: string } | { kind: 'final'; label: string }
  latestTool?: string
  moreToolUses?: number
  listType?: string
  timedOut?: boolean
  stopRequested?: boolean
  error?: string
  /** A running task the user interrupted: it waits for their next message. */
  paused?: boolean
}

/** One subagent_* card's view model: header, rows, and the clock it still owes. */
export interface SubagentCallView {
  /** The locale key the header sentence comes from, e.g. subagentCard.send.done. */
  headerKey: string
  /** The task count the header names; null where the phrase takes none. */
  headerCount: { count: number; type: string; one: boolean } | null
  /** The call's own elapsed, when the header is the place that carries it. */
  headerDuration?: string
  /** The label a canceled call says it was doing; set when headerKey is …canceled. */
  canceledLabel?: string
  /** The call's own failure, shown once under the header. */
  callError?: string
  breakdown?: { done: number; failed: number; cancelled: number; interrupted: number; skipped: number }
  rows: SubagentCallRowView[]
  /** True when the card has no rows at all — the shared empty line. */
  empty: boolean
  hasLiveClock: boolean
}

const SUBAGENT_QUERY_VERBS = new Set(['status', 'wait', 'close', 'list'])

/** Five endings settle a task: done, failed, cancelled, interrupted, skipped. */
function subagentTaskTerminal(status: string): boolean {
  return status === 'done' || status === 'failed' || status === 'cancelled' || status === 'interrupted' || status === 'skipped'
}

/** The status a subagent's end settles its task with, mirroring the terminal's reducer. */
function subagentEndStatus(status: string, error: string): 'done' | 'failed' | 'cancelled' | 'interrupted' {
  if (status === 'cancelled') return 'cancelled'
  if (status === 'interrupted') return 'interrupted'
  if (status === 'failed' || error) return 'failed'
  return 'done'
}

/**
 * subagentCallView is the one derivation of a subagent card's shape: which
 * header sentence, which rows, and each row's clock. It is pure — the live
 * bindings and `now` come in as arguments — so every surface of the web draws
 * the same card from the same facts, the way the terminal's reducer does for
 * its own card. The semantics are the terminal's (plan 013): a bound task's
 * lifecycle outranks the call's facts, a query card is the snapshot its call
 * took, and a header carries a duration only where its rows do not.
 */
export function subagentCallView(
  step: SubagentToolStep,
  live?: ReadonlyMap<number, SubagentCallTaskLive>,
  now: number = Date.now(),
): SubagentCallView {
  const call = step.subagentCall ?? { verb: 'run', tasks: [] }
  const verb = String(call.verb || 'run')
  const query = SUBAGENT_QUERY_VERBS.has(verb)
  const rows: SubagentCallRowView[] = []
  for (const facts of call.tasks ?? []) {
    const bound = live?.get(Number(facts.index))
    const status = String(bound?.status ?? facts.status ?? '').trim() || 'waiting'
    const title = String(bound?.title ?? facts.title ?? '').trim()
    if (query && !title) {
      // A query row the call could not name yet says nothing; the result
      // will name it.
      continue
    }
    const startedAtMs = bound?.startedAtMs ?? (Number(facts.startedAt) > 0 ? Number(facts.startedAt) * 1000 : undefined)
    const finishedAtMs = bound?.finishedAtMs ?? (Number(facts.finishedAt) > 0 ? Number(facts.finishedAt) * 1000 : undefined)
    let clock: SubagentCallRowView['clock']
    if (startedAtMs != null && finishedAtMs == null && status === 'running') {
      // The walking clock every surface reads at `now`, in the terminal's
      // working-elapsed form.
      clock = { kind: 'running', startedAtMs, label: formatElapsedMs(Math.max(0, now - startedAtMs)) }
    } else if (startedAtMs != null && finishedAtMs != null && finishedAtMs > startedAtMs && subagentTaskTerminal(status)) {
      clock = { kind: 'final', label: formatToolDurationMs(finishedAtMs - startedAtMs) }
    }
    rows.push({
      status: status as SubagentCallRowView['status'],
      title,
      agentId: String(bound?.agentId ?? facts.key ?? '').trim() || undefined,
      clock,
      ...(query
        ? {
          listType: verb === 'list' ? String(bound?.agentType ?? facts.agentType ?? '').trim() || undefined : undefined,
          timedOut: Boolean(facts.timedOut),
          stopRequested: Boolean(facts.stopRequested),
        }
        : {
          latestTool: String(bound?.latestTool ?? '').trim() || undefined,
          moreToolUses: (bound?.toolCount ?? 0) > 1 ? (bound?.toolCount ?? 0) - 1 : undefined,
          ...(status === 'running' && bound?.paused ? { paused: true } : {}),
        }),
      ...(status !== 'waiting' && subagentTaskTerminal(status) && status !== 'cancelled' && status !== 'interrupted'
        && String(bound?.error ?? facts.error ?? '').trim()
        ? { error: String(bound?.error ?? facts.error ?? '').trim() }
        : {}),
    })
  }
  const status = String(step.status ?? '').trim().toLowerCase()
  const canceled = status.startsWith('cancel')
  const callError = !canceled && (status === 'failed' || status === 'error') && String(step.error ?? '').trim()
    ? String(step.error).trim()
    : undefined
  const running = status === '' || status === 'running' || status === 'pending' || status === 'awaiting approval'
  const anyTaskLive = rows.some((row) => row.status === 'running' || row.status === 'waiting')
  const anyTaskRunning = rows.some((row) => row.status === 'running')
  const anyTaskTerminal = rows.some((row) => subagentTaskTerminal(row.status))
  let phase: 'starting' | 'running' | 'done' | 'failed' | 'canceled'
  if (canceled) phase = 'canceled'
  else if (callError) phase = 'failed'
  else if (query) phase = running ? 'running' : 'done'
  else if (running || anyTaskLive) {
    phase = (verb === 'send' || verb === 'review') && !anyTaskRunning && !anyTaskTerminal ? 'starting' : 'running'
  } else phase = 'done'

  let headerCount: SubagentCallView['headerCount'] = null
  if (verb !== 'list' || phase === 'done') {
    const count = call.tasks?.length ?? 0
    let type = ''
    for (const facts of call.tasks ?? []) {
      const each = String(live?.get(Number(facts.index))?.agentType ?? facts.agentType ?? '').trim()
      if (!each) {
        type = ''
        break
      }
      if (!type) type = each
      else if (type !== each) {
        type = ''
        break
      }
    }
    // The terminal's count label rule: the query phrases that never name a
    // type say only the count.
    const withType = verb === 'run' || verb === 'send' || verb === 'continue' || verb === 'review' ||
      ((verb === 'status' || verb === 'wait' || verb === 'close') && phase === 'done')
    headerCount = { count, type: withType ? type : '', one: count === 1 }
  }

  let headerDuration: string | undefined
  if (phase !== 'running' && phase !== 'starting') {
    const durationMs = Number(step.durationSeconds) * 1000
    // The header names a duration only where its rows do not already: a
    // query's own call, and a multi-task batch's wall clock.
    if (Number.isFinite(durationMs) && durationMs > 0 && (query || (call.tasks?.length ?? 0) > 1)) {
      headerDuration = formatToolDurationMs(durationMs)
    }
  }

  let breakdown: SubagentCallView['breakdown']
  if (phase === 'done' && !query) {
    const tally = { done: 0, failed: 0, cancelled: 0, interrupted: 0, skipped: 0 }
    for (const row of rows) {
      if (row.status === 'done' || row.status === 'failed' || row.status === 'cancelled' || row.status === 'interrupted' || row.status === 'skipped') {
        tally[row.status] += 1
      }
    }
    if (tally.failed + tally.cancelled + tally.interrupted + tally.skipped > 0) breakdown = tally
  }

  // A dispatch card whose row already says why its task failed draws no call
  // error: the call failed because that task did, and the row carries the
  // described reason — the call's text is the same failure again, raw. The
  // phase still reads callError, so the header keeps saying it failed. A
  // query card's rows are a snapshot of other executions, so it keeps its
  // call error. Mirrors the terminal's fanoutDrawnCallError.
  const drawnCallError = callError && !query && rows.some((row) => row.status === 'failed' && row.error)
    ? undefined
    : callError

  return {
    headerKey: phase === 'canceled' ? 'subagentCard.canceled' : `subagentCard.${verb}.${phase}`,
    headerCount,
    headerDuration,
    ...(phase === 'canceled' ? { canceledLabel: String(step.cardFacts?.target ?? '').trim() || step.toolName } : {}),
    ...(drawnCallError ? { callError: drawnCallError } : {}),
    ...(breakdown ? { breakdown } : {}),
    rows,
    empty: rows.length === 0 && (call.tasks?.length ?? 0) === 0,
    hasLiveClock: rows.some((row) => row.clock?.kind === 'running'),
  }
}

/**
 * The label of a run's live status line, plus the checklist facts that belong
 * beside it as segments (checkbox and done/total). The label says how long and
 * what kind of run; the plan is structure the caller draws, never English
 * baked into the sentence.
 */
export interface RuntimeStatusLabel {
  label: string
  plan?: WorkedPlanProgress
}

export function formatRuntimeStatusLabel(status: RuntimeStatus, tr: TranslateFn = translate): RuntimeStatusLabel {
  const duration = formatElapsedMs(status.elapsedMs)
  const plan = (status.planTotal ?? 0) > 0
    ? { done: status.planCompleted ?? 0, total: status.planTotal ?? 0 }
    : undefined
  if (status.kind === 'working' && status.goalEvaluating) {
    return { label: tr('chat.goal.runtimeChecking', { round: status.goalRound ?? 1, duration }), plan }
  }
  if (status.kind === 'working' && status.toolName === 'shell') {
    return { label: tr('chat.runtimeShell', { duration }), plan }
  }
  if (status.kind === 'working' && (status.goalRound ?? 0) > 0) {
    return { label: tr('chat.goal.runtimeWorking', { round: status.goalRound ?? 1, duration }), plan }
  }
  if (status.kind === 'working') return { label: tr('chat.runtimeWorking', { duration }), plan }
  if (status.kind === 'reconnecting') {
    const attempt = status.attempt ?? 1
    const max = status.maxAttempts ?? 5
    return { label: tr('chat.runtimeReconnecting', { attempt, max, duration }), plan }
  }
  return { label: '', plan }
}

/**
 * The status line while a network retry is pending: the reason (the only
 * part that may be cut) and the countdown with the attempt. The reason is
 * generic on every attempt — "API error" when the provider answered with an
 * HTTP status, "network error" when the transport itself died — and never the
 * transport's own sentence (method, URL, socket address): the terminal's same
 * rule.
 */
export interface TransportRetryLine {
  reason: string
  label: string
}

export function formatTransportRetryLine(
  retry: TransportRetryStatus,
  tr: TranslateFn = translate,
  now = Date.now(),
): TransportRetryLine {
  const reason = tr(retry.status > 0 ? 'chat.transportRetry.apiError' : 'chat.transportRetry.networkError')
  return {
    reason,
    label: tr('chat.transportRetry.retryIn', {
      countdown: formatRetryCountdown(retry.deadline - now, tr),
      n: retry.attempt,
      total: retry.total,
    }),
  }
}

/**
 * The countdown a retry line waits by: ceiled to whole seconds so it never
 * reads shorter than the true wait, one second at a time under a minute,
 * minutes-with-seconds up to five, and beyond that only the highest unit.
 */
export function formatRetryCountdown(ms: number, tr: TranslateFn = translate): string {
  const secs = Math.max(0, Math.ceil(ms / 1000))
  if (secs < 60) return tr('chat.transportRetry.seconds', { n: secs })
  if (secs < 300) {
    // The minute band spells its seconds the way every other duration does
    // ("1m 05s"); the Chinese form keeps its own words and its own digits.
    return tr('chat.transportRetry.minutesSeconds', {
      m: Math.floor(secs / 60),
      s: secs % 60,
      ss: String(secs % 60).padStart(2, '0'),
    })
  }
  if (secs >= 86_400) return tr('chat.transportRetry.days', { n: Math.floor(secs / 86_400) })
  if (secs >= 3_600) return tr('chat.transportRetry.hours', { n: Math.floor(secs / 3_600) })
  return tr('chat.transportRetry.minutes', { n: Math.floor(secs / 60) })
}

export function useChatStream(capabilities: { sideQuestions?: boolean } = {}) {
  const sessionId = ref<string | null>(null)
  // Created for every consumer, but only ChatView and the VS Code panel opt
  // into interception. Workshop keeps its skill-send semantics by default.
  const sideQuestions = useSideQuestions({ sessionId, enabled: capabilities.sideQuestions === true })
  const mode = ref<SessionMode>('agent')
  const modePhase = ref('')
  const plan = ref<ExecutionPlan | null>(null)
  const answer = ref('')
  const isStreaming = ref(false)
  const errorText = ref<string | null>(null)
  // The MCP startup state the gateway pushed for this socket's bound session.
  // It is live state, not conversation: it arrives on its own outbound op and
  // never enters the event log, so a reconnect re-asks for it rather than
  // replaying it.
  const mcpStatus = ref<ForebrainMcpStatus | null>(null)
  // What this conversation's observation socket is doing, for the page that
  // draws its frames: a run's state and an answer still being written arrive
  // on that socket, and a page cannot tell a run that stopped moving from a
  // line that stopped carrying it.
  const liveState = computed(() => liveStateFor(String(sessionId.value ?? '')))
  // The continuation the runtime is waiting to run once a usage limit resets.
  // Live state like mcpStatus: the observer's binding says what is pending
  // now, and only events after that binding change it. subagentAutoContinue
  // holds each subagent's own, keyed by its roster key, so a continuation
  // shows in the subagent's view rather than the conversation's.
  const autoContinue = ref<AutoContinueState | null>(null)
  // paidTierOffer is the choice a spent free tier put in front of the reader: a
  // model row the product also sells as a paid twin. The runtime holds it (the
  // terminal answers the same one), so the page only shows and answers it.
  const paidTierOffer = ref<PaidTierOffer | null>(null)
  // suggestion is the idle composer's next-step ghost (plan 344): the runtime's
  // prediction of the reader's next message, push-only live state. It is never
  // replayed on bind and never persisted — a page opened after a turn ended sees
  // no stale offer. The conversation's own composer shows it; subagent runs are
  // suppressed engine-side, so there is no per-agent map.
  const suggestion = ref<string | null>(null)
  const subagentAutoContinue = ref<Record<string, AutoContinueState>>({})
  // The peer facts (plan 200 §3): the messages waiting for this conversation's
  // person, and the drawer's view of the machine — the files being edited under
  // this directory and the agents other processes host. Both are live state,
  // not history, so a page that binds after they changed is told them the same
  // way it is told a pending continuation.
  const heldPeers = ref<PeerHeldRow[]>([])
  // The conversation's running background processes (plan 654): live state
  // the bind snapshot restores and every processes_event updates, so the chat
  // page keeps saying work is still running after the turn itself ended.
  const backgroundProcesses = ref<ProcessRecord[]>([])
  const peerDirectory = ref<PeerDirectoryView>({ files: [], sameTree: [], other: [], otherTotal: 0 })
  const peerDirectoryPage = ref(1)
  const peerDirectoryLoading = ref(false)
  const PEER_DIRECTORY_PAGE_SIZE = 20
  // The language-server recommendation waiting for the user's answer. Like
  // autoContinue it belongs to the conversation, not to any run's timeline,
  // and only a live event sets it: history replays the answer's transcript
  // line, never a second offer.
  const lspRecommendation = ref<LspRecommendation | null>(null)
  const errorDetail = ref<ProviderErrorDetail | null>(null)
  // A failed turn arrives as both a rendered English sentence and the
  // classified facts behind it. Rendering from the facts here is what makes the
  // message follow the viewer's language -- including a switch made while the
  // error is already on screen -- and the sentence is the fallback for failures
  // the runtime could not classify.
  const error = computed<string | null>({
    get() {
      const detail = errorDetail.value
      if (detail) {
        const localized = formatProviderError(detail)
        if (localized) return localized
      }
      return errorText.value
    },
    // Writable so the composable still exposes a plain settable message: a
    // caller assigning literal text is replacing the failure, not annotating
    // the classified one, so the detail goes with it.
    set(value) {
      setError(value)
    },
  })
  function setError(text: string | null, detail: ProviderErrorDetail | null = null) {
    errorText.value = text
    errorDetail.value = detail
  }
  // The conversation and the subagents' views are replaced whole on every
  // change and never mutated in place, so they are held shallow: a deep ref
  // would wrap every message, block and card in a proxy, and a reload that
  // folds hundreds of subagent events into a long conversation would pay for
  // that proxy on each of them.
  const messages = shallowRef<ChatMessage[]>([])
  /**
   * Every file this conversation delivered, as the list endpoint knows them
   * (plan 153). The delivery group reads it when a run's end frame is no
   * longer there to read — a session older than its event log, or one whose
   * frames this client never saw. A run's own frames win over it.
   */
  const sessionArtifacts = ref<ArtifactView[]>([])
	const historyLoading = ref(false)
	const historyError = ref<string | null>(null)
  const pendingActionsVersion = ref(0)
  // What the gateway reports queued for the active run, and what this client
  // holds for a run that has not started yet; the queue shows both.
  const serverPendingInput = ref<PendingInputPreview>(emptyPendingInputPreview())
  // A subagent's own queued input, keyed by its roster id: what its view shows
  // where the conversation's queue preview sits (plan 007's per-agent queue).
  const subagentPendingInput = ref<Record<string, PendingInputPreview>>({})
  // Messages the boundary decided go back to one subagent's composer, keyed by
  // its roster id, until that view takes them.
  const subagentReturnedDraft = ref<Record<string, ComposerSubmission>>({})
  const heldBeforeRun = ref<HeldSend[]>([])
  // Messages on their way back to the composer, which takes them as one draft.
  const returnedDraft = ref<ComposerSubmission | null>(null)
  const returnedNotice = ref<string | null>(null)
  const returnedNoticeCode = ref<string | null>(null)
  const pendingInputPreview = computed<PendingInputPreview>(() => (heldBeforeRun.value.length
    ? { ...serverPendingInput.value, queuedMessages: [...serverPendingInput.value.queuedMessages, ...heldBeforeRun.value.map(heldPreviewText)] }
    : serverPendingInput.value))
  const runtimeStatus = ref<RuntimeStatus>({ kind: 'idle', elapsedMs: 0 })
  const contextSignals = ref<ContextRuntimeSignals>({ compactVersion: 0, budgetVersion: 0 })
  // The current session's output rate in tok/s as the engine rounded it.
  // null until a session_rate_updated event arrives; reset on session reset.
  const sessionOutputRate = ref<number | null>(null)
  // Kept for the whole session, not per turn: a finished subagent stays
  // readable after the turn that dispatched it ends, which is the only way to
  // go back and read what it concluded.
  const subagents = shallowRef<SubagentTranscript[]>([])
  let streamAbortController: AbortController | null = null
  let activeSocket: WebSocket | null = null
  let activeRunId: string | null = null
  let sessionObserver: WebSocket | null = null
  let observerSessionId = ''
  // The last sequence the observer's binding replayed: an auto-continue event
  // at or below it is history the binding's own snapshot already accounts for.
  let observerHighWater = 0
  // The sequence of the auto-continue event autoContinue was last set from. A
  // send's own socket can deliver an event before the observer's binding
  // arrives; a snapshot older than that event must not undo it.
  let autoContinueSequence = 0
  let historyGeneration = 0
  let sessionEventCursor = 0
  let historyLoadingSession = ''
  // Backwards paging over the same transcript (plan 173): the main view loads
  // one page at a time and pages older rows in as the reader reaches the top
  // of the thread. The cursor is the oldest row id already on screen — a
  // keyset, so a session still being written cannot shift what the next page
  // returns — and an empty page means the transcript's start is reached.
  const HISTORY_PAGE_SIZE = 200
  let oldestLoadedRowId = 0
  // The loaded session's plan updates, kept for the backwards-paging path:
  // each older page is converted to blocks on its own, so its plan cards are
  // attached and its session_todo rows yield to them here rather than being
  // lost or drawn twice.
  let historyPlanEvents: ForebrainRunEvent[] = []
  let historyPlanCardsByRun: ReadonlyMap<string, number> = new Map()
  const olderLoading = ref(false)
  const olderExhausted = ref(false)
  const bufferedSessionEvents: ForebrainRunEvent[] = []
  // In-flight text and tool output the gateway pushed while the history was
  // still loading: its target message does not exist yet, so it is applied once
  // the snapshot has been projected, in the order it arrived.
  const bufferedStreamPartials: Record<string, unknown>[] = []
  const appliedEventIDs = new Set<string>()
  const legacyMirroredRunIDs = new Set<string>()
  // Runs whose live fragments this page's request socket is already
  // projecting. Push-only fragments (below) have no event id, so the
  // observer's copy of one cannot be deduped — it must not be applied at all.
  const sendOwnedRunIds = new Set<string>()
  const eventProjectionByRun = new Map<string, {
    assistantMessageId: string
    planBlocks: PlanBlock[]
    state: RunProjectionState
  }>()
  let observerReady: Promise<void> | null = null
  // Re-opening a dropped observation socket waits, and waits longer each time:
  // a gateway that is down (restarting, wedged, unreachable) is not helped by
  // a page that knocks every half second, and the wait is capped so a page that
  // stayed up still notices when it comes back.
  let observerReconnectTimer: ReturnType<typeof setTimeout> | null = null
  let observerReconnectDelay = OBSERVER_RECONNECT_MIN_MS
  let observerReconnectFailures = 0
  // The sockets this page closed itself: replacing one, leaving the
  // conversation, or dropping a protocol this client cannot read. A close the
  // page asked for is not a connection that dropped, so it is not retried and
  // it says nothing about the line.
  const closedOnPurpose = new WeakSet<WebSocket>()
  let runtimeTimer: ReturnType<typeof setInterval> | null = null

  // ---- subagent_* call cards -------------------------------------------
  // The live half of the cards: which card task an agent's current execution
  // belongs to, what it last did, and when each execution started and
  // stopped. The facts themselves ride on the steps; these bindings are what
  // only the event stream knows (plan 014 §2).
  const subagentCallTasks = reactive(new Map<string, Map<number, SubagentCallTaskLive>>())
  const currentCallTaskOfAgent = new Map<string, { stepId: string; index: number }>()
  // Step ids that belong to a subagent_* call — a lifecycle event binds to
  // its dispatching card only through them, never by guessing.
  const subagentCallStepIds = new Set<string>()
  // How an execution ended, so a query row whose result arrives after the
  // end still settles the way the terminal's live order settles it.
  const endedSubagentExecutions = new Map<string, { status: 'done' | 'failed' | 'cancelled' | 'interrupted'; finishedAtMs: number }>()
  // The query-card rows that reported a still-running execution, settled
  // when that execution ends.
  const queryRowsByExecution = new Map<string, { stepId: string; index: number }[]>()
  const subagentNow = ref(Date.now())
  let subagentClockTimer: ReturnType<typeof setInterval> | null = null
  // One subagent execution's words, rebuilt from its own worker session's
  // transcript (plan 017): the assistant/thinking/tool blocks the runtime wrote
  // there, in the order it wrote them. A reload feeds them into that subagent's
  // view as its own events replay - the lifecycle, approvals and plan cards
  // still come from the events - so the text has one home. Keyed by the event
  // that draws from it (replayEventKey): every execution of a subagent shares
  // its run id, so the run alone does not say which execution an event is of.
  const replayWorkerBodies = new Map<string, WorkerBody>()

  function syncSubagentClock() {
    let anyRunning = false
    for (const tasks of subagentCallTasks.values()) {
      for (const task of tasks.values()) {
        if (task.status === 'running') {
          anyRunning = true
          break
        }
      }
      if (anyRunning) break
    }
    if (anyRunning && subagentClockTimer == null) {
      subagentClockTimer = setInterval(() => {
        subagentNow.value = Date.now()
      }, 1_000)
    } else if (!anyRunning && subagentClockTimer != null) {
      clearInterval(subagentClockTimer)
      subagentClockTimer = null
    }
  }

  function clearSubagentCardState() {
    subagentCallTasks.clear()
    currentCallTaskOfAgent.clear()
    subagentCallStepIds.clear()
    endedSubagentExecutions.clear()
    queryRowsByExecution.clear()
    replayWorkerBodies.clear()
    syncSubagentClock()
  }

  function liveTasksOf(stepId: string): Map<number, SubagentCallTaskLive> {
    let tasks = subagentCallTasks.get(stepId)
    if (!tasks) {
      tasks = new Map()
      subagentCallTasks.set(stepId, tasks)
    }
    return tasks
  }

  /** rememberSubagentCallStep indexes a step that draws one of these cards. */
  function rememberSubagentCallStep(step: SubagentToolStep) {
    if (!step.subagentCall) return
    subagentCallStepIds.add(step.stepId)
    if (!SUBAGENT_QUERY_VERBS.has(step.subagentCall.verb)) return
    // A query card is the snapshot its call took. Its live half only follows
    // the executions the rows reported as running: when one ends in this
    // session, the row ends with it (TUI §9). A row the call could not name
    // yet takes the title the agent's current binding already knows.
    const settled = Boolean(step.status) && !['', 'running', 'pending', 'awaiting approval'].includes(step.status.toLowerCase())
    for (const task of step.subagentCall.tasks ?? []) {
      const key = String(task.key ?? '').trim()
      if (!key || task.status !== 'running') continue
      const executionId = String(task.executionId ?? '').trim()
      const index = Number(task.index)
      const bound = currentCallTaskOfAgent.get(key)
      const boundTask = bound ? subagentCallTasks.get(bound.stepId)?.get(bound.index) : undefined
      const tasks = liveTasksOf(step.stepId)
      if (!tasks.has(index)) {
        tasks.set(index, {
          agentId: key,
          executionId: executionId || undefined,
          title: String(task.title ?? '').trim() || boundTask?.title,
          agentType: String(task.agentType ?? '').trim() || boundTask?.agentType,
          status: 'running',
          startedAtMs: Number(task.startedAt) > 0 ? Number(task.startedAt) * 1000 : boundTask?.startedAtMs,
          toolCount: 0,
        })
        subagentCallTasks.set(step.stepId, tasks)
      }
      if (!settled || !executionId) continue
      // A replayed transcript can deliver a run's rows after its subagent
      // events; the row settles from that record now, exactly as the live
      // order settles from the event.
      const ended = endedSubagentExecutions.get(executionId)
      if (ended) {
        settleLiveTask(step.stepId, index, ended.status, ended.finishedAtMs, undefined)
        continue
      }
      const rows = queryRowsByExecution.get(executionId) ?? []
      if (!rows.some((row) => row.stepId === step.stepId && row.index === index)) {
        rows.push({ stepId: step.stepId, index })
      }
      queryRowsByExecution.set(executionId, rows)
    }
  }

  function settleLiveTask(stepId: string, index: number, status: 'done' | 'failed' | 'cancelled' | 'interrupted', finishedAtMs: number, error?: string) {
    const tasks = subagentCallTasks.get(stepId)
    const task = tasks?.get(index)
    if (!tasks || !task) return
    tasks.set(index, { ...task, status, finishedAtMs, error: error || task.error })
    subagentCallTasks.set(stepId, tasks)
  }

  /**
   * bindSubagentSpawn writes a spawn into the card task it belongs to: the
   * call its parent_tool_call_id names, else a card of its own keyed by the
   * execution. The task's clock starts at the spawn itself.
   */
  function bindSubagentSpawn(evt: ForebrainRunEvent, payload: Record<string, unknown>, assistantMessageId: string): void {
    const agentId = String(payload.agentId ?? '').trim()
    const agentType = String(payload.agentType ?? '').trim()
    // A goal's check belongs to the goal: it draws no card of its own.
    if (agentType === FOREBRAIN_GOAL_EVALUATOR_AGENT_TYPE) return
    const title = String(payload.title ?? '').trim()
    const task = String(payload.task ?? '').trim()
    const executionId = String(payload.executionId ?? evt.runId ?? evt.id ?? '').trim()
    const startedAtMs = eventTimestamp(evt.createdAt)
    const parentToolCallId = String(payload.parentToolCallId ?? '').trim()
    const taskIndexRaw = Number(payload.taskIndex)
    const taskIndex = Number.isFinite(taskIndexRaw) && taskIndexRaw >= 0 ? taskIndexRaw : 0

    let stepId = parentToolCallId
    let index = taskIndex
    if (!stepId || !subagentCallStepIds.has(stepId)) {
      // No dispatching call is known: an execution dispatched with no call
      // opens a card of its own, keyed by the execution so the spawn's
      // re-delivery finds it.
      stepId = `subagent-exec:${executionId || agentId}`
      index = 0
      upsertSubagentExecutionBlock(evt, stepId, {
        stepId,
        toolName: '',
        status: 'running',
        subagentCall: {
          verb: 'run',
          tasks: [{ index: 0, title: title || firstLine(task) || agentType, agentType, status: 'waiting' }],
        },
      }, assistantMessageId)
    }
    const tasks = liveTasksOf(stepId)
    const existing = tasks.get(index)
    // A task already settled by its own end keeps its outcome; the identity
    // is still the fact this message carries.
    tasks.set(index, {
      agentId,
      executionId: executionId || undefined,
      title: title || existing?.title,
      agentType: agentType || existing?.agentType,
      status: existing && subagentTaskTerminal(String(existing.status ?? '')) ? existing.status : 'running',
      startedAtMs: existing?.startedAtMs ?? startedAtMs,
      toolCount: existing?.toolCount ?? 0,
      latestTool: existing?.latestTool,
      toolStepIds: existing?.toolStepIds,
    })
    subagentCallTasks.set(stepId, tasks)
    subagentCallStepIds.add(stepId)
    if (agentId) currentCallTaskOfAgent.set(agentId, { stepId, index })
    syncSubagentClock()
  }

  /**
   * settleSubagentEnd writes an execution's outcome into the card task it was
   * bound to — the one its dispatching call names, else the one this agent's
   * execution was bound to — and closes the query rows that reported it.
   */
  function settleSubagentEnd(evt: ForebrainRunEvent, payload: Record<string, unknown>, assistantMessageId: string): void {
    const agentId = String(payload.agentId ?? '').trim()
    const errText = String(payload.error ?? '').trim()
    // A goal's check never opened a card; its end closes none.
    if (String(payload.agentType ?? '').trim() === FOREBRAIN_GOAL_EVALUATOR_AGENT_TYPE) return
    const status = subagentEndStatus(String(payload.status ?? '').trim().toLowerCase(), errText)
    const finishedAtRaw = Number(payload.finishedAtMs)
    const finishedAtMs = Number.isFinite(finishedAtRaw) && finishedAtRaw > 0 ? finishedAtRaw : eventTimestamp(evt.createdAt)
    const parentToolCallId = String(payload.parentToolCallId ?? '').trim()
    const taskIndexRaw = Number(payload.taskIndex)
    const taskIndex = Number.isFinite(taskIndexRaw) && taskIndexRaw >= 0 ? taskIndexRaw : 0
    const executionId = String(payload.executionId ?? evt.runId ?? '').trim()

    let stepId = parentToolCallId && subagentCallStepIds.has(parentToolCallId) ? parentToolCallId : ''
    let index = taskIndex
    if (!stepId && agentId) {
      const bound = currentCallTaskOfAgent.get(agentId)
      if (bound) {
        stepId = bound.stepId
        index = bound.index
      }
    }
    if (stepId) {
      settleLiveTask(stepId, index, status, finishedAtMs, errText || undefined)
    } else {
      // An end whose start was never seen closes a card of its own, already
      // ended — the terminal's rule for a replay window that begins
      // mid-execution.
      stepId = `subagent-exec:${executionId || agentId}`
      upsertSubagentExecutionBlock(evt, stepId, {
        stepId,
        toolName: '',
        status: 'completed',
        subagentCall: {
          verb: 'run',
          tasks: [{ index: 0, key: agentId, agentType: String(payload.agentType ?? '').trim(), status, error: errText || undefined, executionId }],
        },
      }, assistantMessageId)
      const tasks = liveTasksOf(stepId)
      tasks.set(0, { agentId, executionId: executionId || undefined, status, error: errText || undefined, finishedAtMs })
      subagentCallTasks.set(stepId, tasks)
      subagentCallStepIds.add(stepId)
    }
    currentCallTaskOfAgent.delete(agentId)
    const executionKey = executionId || agentId
    if (executionKey) {
      endedSubagentExecutions.set(executionKey, { status, finishedAtMs })
      const rows = queryRowsByExecution.get(executionKey)
      if (rows) {
        for (const row of rows) settleLiveTask(row.stepId, row.index, status, finishedAtMs, errText || undefined)
        queryRowsByExecution.delete(executionKey)
      }
    }
    syncSubagentClock()
  }

  /** countSubagentToolEvent folds one of a subagent's tool events into its card task. */
  function countSubagentToolEvent(agentId: string, evt: ForebrainRunEvent, payload: Record<string, unknown>) {
    const completed = evt.type === 'tool_call_completed'
    const step = toolStepFromPayload(payload, completed, `${payload.toolName ?? 'tool'}-${evt.id ?? ''}`)
    // The row names the call with the very words its own card head draws
    // (headerLine over the facts' parts) — the terminal's fanoutToolLabel
    // rule. The invocation label stands in only for a payload that carries
    // no facts head, the way the card's own title falls back.
    const parts = factsHeaderParts(step.cardFacts)
    const label = (parts ? headerLine(parts, currentLocale.value === 'zh' ? 'zh' : 'en') : '')
      || String(subagentStepMeta(payload).invocation ?? '').trim()
      || step.toolName
    countSubagentTool(agentId, step.stepId, label)
  }

  /**
   * countSubagentTool folds one tool event of a subagent into its card task:
   * a call counts once, on whichever of its events comes first — live, its
   * start — and a later event only refines the label: the terminal's
   * appendFanoutTaskTool rule, where a reload sees only a call's completion.
   */
  function countSubagentTool(agentId: string, stepId: string, label: string) {
    const bound = currentCallTaskOfAgent.get(agentId)
    if (!bound) return
    const tasks = subagentCallTasks.get(bound.stepId)
    const task = tasks?.get(bound.index)
    if (!tasks || !task) return
    const seen = task.toolStepIds ?? []
    const known = seen.includes(stepId)
    let toolCount = task.toolCount ?? 0
    if (!known) {
      seen.push(stepId)
      toolCount += 1
    }
    tasks.set(bound.index, { ...task, toolCount, latestTool: label || task.latestTool, toolStepIds: seen })
    subagentCallTasks.set(bound.stepId, tasks)
  }

  /**
   * setSubagentCallTaskPaused marks the card task this agent's execution is
   * bound to as waiting for the user (paused) or running again, so its row
   * says so in place of the call the pause stopped.
   */
  function setSubagentCallTaskPaused(agentId: string, paused: boolean) {
    const bound = currentCallTaskOfAgent.get(agentId)
    if (!bound) return
    const tasks = subagentCallTasks.get(bound.stepId)
    const task = tasks?.get(bound.index)
    if (!tasks || !task || Boolean(task.paused) === paused) return
    tasks.set(bound.index, { ...task, paused })
    subagentCallTasks.set(bound.stepId, tasks)
  }

  /**
   * upsertSubagentExecutionBlock places one "no dispatching call" card: in
   * the transcript of the subagent whose execution is the event's parent
   * run, else in the timeline the event was already projected onto — never
   * a new, empty message in the main conversation (W7). The block id and
   * the card key (the step's stepId) are separate: a plan review's card is
   * keyed by its review id, which is also what its reviewer's spawned event
   * names.
   */
  function upsertSubagentExecutionBlock(evt: ForebrainRunEvent, blockId: string, step: SubagentToolStep, fallbackAssistantMessageId?: string) {
    const block: Extract<TimelineBlock, { kind: 'subagent' }> = { kind: 'subagent', id: blockId, stepId: step.stepId, step }
    const payload = evt.payload ?? {}
    const parentRunId = String((payload as Record<string, unknown>).parentRunId ?? '').trim()
    const subagentHost = parentRunId
      ? subagents.value.find((entry) => Boolean(entry.executionStarts && parentRunId in entry.executionStarts))
      : undefined
    if (subagentHost) {
      updateSubagent(subagentHost.agentId, (entry) => (
        entry.blocks.some((existing) => existing.kind === 'subagent' && existing.id === blockId)
          ? entry
          : { ...entry, blocks: [...entry.blocks, block] }
      ))
      return
    }
    const hostId = fallbackAssistantMessageId || eventProjection(evt).assistantMessageId
    if (!hostId) return
    updateMessageById(hostId, (message) => (
      (message.blocks ?? []).some((existing) => existing.kind === 'subagent' && existing.id === blockId)
        ? message
        : { ...message, blocks: [...(message.blocks ?? []), block] }
    ))
  }

  function stopRuntimeTimer() {
    if (runtimeTimer) {
      clearInterval(runtimeTimer)
      runtimeTimer = null
    }
  }

  // dispose releases everything this instance holds: the send in flight, the
  // two sockets and both clocks. A view that unmounts keeps no keep-alive
  // route, so without this every visit would leave a bound WebSocket behind —
  // the gateway fans every session event out to every subscriber — and a send
  // that was streaming would keep appending to a view nobody looks at.
  // Idempotent: a release may come from the scope and from a test.
  function dispose() {
    if (streamAbortController) {
      streamAbortController.abort()
      streamAbortController = null
    }
    if (activeSocket) {
      try {
        activeSocket.close()
      } catch {
        // already closing
      }
      activeSocket = null
    }
    if (sessionObserver) {
      try {
        sessionObserver.close()
      } catch {
        // already closing
      }
      sessionObserver = null
    }
    observerSessionId = ''
    observerReady = null
    stopObserverReconnect()
    // Nothing is watching this conversation once its stream is gone, and the
    // page that opens it next binds a socket of its own: what this one said
    // about the line does not survive it.
    setLiveState(String(sessionId.value ?? ''), 'live')
    activeRunId = null
    stopRuntimeTimer()
    if (subagentClockTimer != null) {
      clearInterval(subagentClockTimer)
      subagentClockTimer = null
    }
  }
  // A test that calls useChatStream() outside a component has no scope; the
  // guard keeps Vue from warning there. dispose is exported for exactly that.
  if (getCurrentScope()) onScopeDispose(dispose)

  function startRuntimeStatus(kind: RuntimeStatusKind, startedAt = Date.now(), attempt?: number) {
    stopRuntimeTimer()
    runtimeStatus.value = { kind, startedAt, elapsedMs: Date.now() - startedAt, attempt, maxAttempts: 5 }
    runtimeTimer = setInterval(() => {
      runtimeStatus.value = {
        ...runtimeStatus.value,
        elapsedMs: Date.now() - startedAt,
      }
    }, 1000)
  }

  function updateRuntimeKind(kind: RuntimeStatusKind, attempt?: number) {
    const startedAt = runtimeStatus.value.startedAt ?? Date.now()
    runtimeStatus.value = {
      ...runtimeStatus.value,
      kind,
      startedAt,
      elapsedMs: Date.now() - startedAt,
      ...(attempt != null ? { attempt, maxAttempts: 5 } : {}),
    }
  }

  /** The working line says when a goal's check is reading the workspace. */
  function setGoalEvaluating(checking: boolean) {
    if (runtimeStatus.value.kind === 'idle') return
    runtimeStatus.value = { ...runtimeStatus.value, goalEvaluating: checking }
  }

  function clearRuntimeStatus() {
    stopRuntimeTimer()
    runtimeStatus.value = { kind: 'idle', elapsedMs: 0 }
  }

  function eventProjection(evt: ForebrainRunEvent) {
	const payload = evt.payload ?? {}
	// A session-level rate reading projects no timeline row of its own: give it
	// a scratch projection (never cached by runId) so handleRunEvent applies it
	// after the normal buffering/dedup flow without drawing an empty host.
	if (evt.type === 'session_rate_updated') {
	  return {
	    assistantMessageId: '',
	    planBlocks: [] as PlanBlock[],
	    state: { fullAnswer: '' } as RunProjectionState,
	  }
	}
	const childOnly = evt.type !== 'subagent_spawned' && evt.type !== 'subagent_ended' && isSubagentHistoryEvent(evt)
	if (childOnly) {
	  // Child transcript events return from handleRunEvent before touching a
	  // primary message. Giving them a scratch projection avoids inventing an
	  // empty primary answer when a partial/legacy child history has no spawn.
	  return {
		assistantMessageId: '',
		planBlocks: [] as PlanBlock[],
		state: { fullAnswer: '' } as RunProjectionState,
	  }
	}
	const parentRunId = (evt.type === 'subagent_spawned' || evt.type === 'subagent_ended')
	  ? String(payload.parentRunId ?? '').trim()
	  : ''
	// A compaction outside any run — the one the user asked for, or the one
	// before a turn — is a card of its own where it happened, not part of
	// whatever other runless event came first.
	const compactionId = FOREBRAIN_COMPACTION_EVENT_TYPES.has(String(evt.type)) ? String(payload.compactionId ?? '').trim() : ''
	// A compaction whose card is already drawn keeps it: the socket that
	// delivers its next event is not a reason to draw a second one.
	const existingHost = compactionId ? compactionHostId(compactionId) : undefined
	if (existingHost) {
	  return {
		assistantMessageId: existingHost,
		planBlocks: [] as PlanBlock[],
		state: { fullAnswer: '' } as RunProjectionState,
	  }
	}
	const runId = parentRunId || String(evt.runId ?? '').trim() || (compactionId ? compactionBlockId(compactionId) : 'session')
    const known = eventProjectionByRun.get(runId)
    if (known) return known
	let host = [...messages.value].reverse().find((message) => message.role === 'assistant' && String(message.runId ?? '').trim() === runId)
	// The legacy ledger has no durable parent-run association, so its best
	// effort fallback remains the latest assistant. Canonical events must never
	// use that guess: a turn with no parent answer still owns its subagent cards
	// and needs a distinct, empty assistant host after resume.
	if (!host && evt.type === 'legacy_subagent') {
	  host = [...messages.value].reverse().find((message) => message.role === 'assistant')
	}
    if (!host) {
      host = {
		id: `assistant-run-events-${runId}`,
		role: 'assistant',
		content: '',
		runId,
	  }
      messages.value = [...messages.value, host]
    }
    const projection = {
      assistantMessageId: String(host.id),
      planBlocks: [] as PlanBlock[],
      state: { fullAnswer: '' } as RunProjectionState,
    }
    eventProjectionByRun.set(runId, projection)
    return projection
  }

  /**
   * The canonical event types the request socket's legacy operations already
   * project, one per operation: run_started, run_completed, run_cancelled,
   * run_error, mode_changed, pending_input_updated. The answer itself has no
   * legacy operation: it streams only as assistant_delta events. While a turn
   * streams on that socket these arrive twice - once as the legacy operation and
   * once as the canonical event - and only one of them may be applied.
   *
   * Every other type has no legacy operation behind it. Suppressing the whole
   * run, as this once did, therefore dropped the conversation's tool cards, its
   * approvals and its plan updates for the entire turn: they existed only in the
   * canonical stream, and nothing was listening to it. They reappeared on the
   * next reload, which is exactly the drift between a live turn and a reloaded
   * one this set exists to prevent.
   */
  const legacyMirroredEventTypes = new Set([
    'turn_started',
    'turn_completed',
    'turn_cancelled',
    'turn_error',
    'mode_changed',
    'pending_input_updated',
  ])

  /**
   * Conversation events the transcript already carries. A reload rebuilds the
   * turn from its own rows - what it said, what it thought, the calls it made -
   * so replaying these on top of that says everything twice. What the rows
   * cannot express keeps coming from the log: the line an approval printed, a
   * plan update, a turn's diff, the run's timing.
   *
   * A subagent has no rows of its own and is rebuilt from these events alone,
   * which is why the rule is scoped to the conversation.
   */
  const transcriptBackedEventTypes = new Set([
    'assistant_delta',
    'reasoning_delta',
    'reasoning_done',
    // A delivered steer is a user row of the transcript once its run is persisted.
    'input_delivered',
    'tool_call_started',
    'tool_call_completed',
    'tool_output_delta',
  ])

  // The stream fragments the gateway pushes and never stores: they carry no
  // event id and no sequence (pkg/event/run_events.go IsPushOnlyStreamEvent),
  // so a second copy of one cannot be deduped — it can only be dropped.
  const pushOnlyFragmentTypes = new Set([
    'assistant_delta',
    'assistant_done',
    'reasoning_delta',
    'reasoning_done',
    'tool_output_delta',
    'transport_retry',
  ])

  // The two run-less peer facts (plan 200 §3): a message is being held for the
  // person, and the person's answer — or an expiry — settled it.
  const PEER_EVENT_TYPES = new Set(['peer_message_held', 'peer_message_settled'])

  function legacyAlreadyProjected(evt: ForebrainRunEvent): boolean {
    if (isSubagentHistoryEvent(evt)) return false
    if (!legacyMirroredRunIDs.has(String(evt.runId ?? ''))) return false
    return legacyMirroredEventTypes.has(String(evt.type))
  }

  function isSubagentHistoryEvent(evt: ForebrainRunEvent): boolean {
    if (evt.type === 'subagent_spawned' || evt.type === 'subagent_ended') return true
    return Boolean(subagentIdFromPayload(evt.payload ?? {}))
  }

  function rememberObservedEvent(evt: ForebrainRunEvent): boolean {
    const eventId = String(evt.id ?? '').trim()
    if (eventId && appliedEventIDs.has(eventId)) return false
    if (eventId) appliedEventIDs.add(eventId)
    sessionEventCursor = Math.max(sessionEventCursor, Number(evt.sequence ?? 0))
    return true
  }

  /**
   * applyAutoContinueEvent applies the auto-continue lifecycle, which belongs
   * to the conversation rather than to any run's timeline: its events are filed
   * under the run the limit stopped, and projecting them there would reopen a
   * finished turn.
   *
   * Only events after the observer bound say anything: the binding's snapshot
   * already states what is pending, and a scheduled event replayed from before
   * a gateway restart describes a wait that no longer exists. The replay also
   * overlaps the history rows, which already hold the continuation's message
   * as the user row the runtime wrote, so it is drawn only when it is new.
   */
  function applyAutoContinueEvent(evt: ForebrainRunEvent, historical: boolean) {
    const sequence = Number(evt.sequence ?? 0)
    if (historical || (sequence > 0 && sequence <= observerHighWater)) return
    const payload = (evt.payload ?? {}) as Record<string, unknown>
    autoContinueSequence = Math.max(autoContinueSequence, sequence)
    const agentId = String(payload.agentId ?? '').trim()
    switch (evt.type) {
      case 'auto_continue_scheduled':
        setAutoContinueFor(agentId, parseAutoContinue(payload))
        return
      case 'auto_continue_cancelled':
        setAutoContinueFor(agentId, null)
        return
      case 'auto_continue_started': {
        setAutoContinueFor(agentId, null)
        const prompt = String(payload.prompt ?? '').trim()
        // The conversation's own continuation draws its message here; a
        // subagent's reaches that subagent's view from the run's own rows.
        if (prompt && !agentId) {
          messages.value = [...messages.value, {
            id: `auto-continue-${String(evt.id ?? '').trim() || Date.now()}`,
            role: 'user',
            content: prompt,
          }]
        }
        return
      }
    }
  }

  /**
   * setAutoContinueFor stores one view's wait: the conversation's own on its
   * ref, a subagent's in the per-agent map (null removes it).
   */
  function setAutoContinueFor(agentId: string, state: AutoContinueState | null) {
    const key = String(agentId ?? '').trim()
    if (!key) {
      autoContinue.value = state
      return
    }
    const next = { ...subagentAutoContinue.value }
    if (state) next[key] = state
    else delete next[key]
    subagentAutoContinue.value = next
  }

  /**
   * applyPromptSuggestedEvent shows the idle composer's next-step ghost (plan
   * 344). The event is push-only: it carries no sequence and is never replayed,
   * so a historical copy (a reconnect's overlap) says nothing — only a live
   * prediction sets the ghost. An empty suggestion clears it.
   */
  function applyPromptSuggestedEvent(evt: ForebrainRunEvent, historical: boolean) {
    if (historical) return
    const payload = (evt.payload ?? {}) as Record<string, unknown>
    const text = String(payload.suggestion ?? '').trim()
    suggestion.value = text || null
  }

  /**
   * applyBoundAutoContinues restores what a freshly bound page should show:
   * the conversation's own wait and each subagent's, from the binding's list
   * (falling back to the single auto_continue an older server sends).
   */
  function applyBoundAutoContinues(bound: { autoContinue?: AutoContinueState; autoContinues?: AutoContinueEntry[] }) {
    const next: Record<string, AutoContinueState> = {}
    let primary: AutoContinueState | null = null
    for (const entry of bound.autoContinues ?? []) {
      const { agentId, ...state } = entry
      const key = String(agentId ?? '').trim()
      if (!key) primary = state
      else next[key] = state
    }
    if (!primary && bound.autoContinue) primary = bound.autoContinue
    autoContinue.value = primary
    subagentAutoContinue.value = next
  }

  /**
   * applyHeartbeatFiredEvent draws the message a heartbeat sent as the first
   * row of the turn it started, the way a reload will show it once the history
   * rows hold it. The event is filed under the run the heartbeat began, so
   * projecting it there would draw a user turn inside the timeline of a run
   * that has not answered yet.
   *
   * Only events after the observer bound say anything: the replay overlaps the
   * history rows, which already carry the prompt as the user row the runtime
   * wrote, so it is drawn only when it is new.
   */
  function applyHeartbeatFiredEvent(evt: ForebrainRunEvent, historical: boolean) {
    const sequence = Number(evt.sequence ?? 0)
    if (historical || (sequence > 0 && sequence <= observerHighWater)) return
    const payload = (evt.payload ?? {}) as Record<string, unknown>
    const prompt = String(payload.prompt ?? '').trim()
    if (!prompt) return
    messages.value = [...messages.value, {
      id: `heartbeat-${String(evt.id ?? '').trim() || Date.now()}`,
      role: 'user',
      content: prompt,
      origin: 'heartbeat',
    }]
  }

  /**
   * applyProcessExitFiredEvent draws the card a background process's exit
   * note opens its conversation with as the first row of the turn it started,
   * the way a reload shows it once the history rows hold it (plans 518/519).
   * The event is filed under the run the exit began, so projecting it there
   * would draw a user turn inside the timeline of a run that has not answered
   * yet.
   *
   * Only events after the observer bound say anything: the replay overlaps
   * the history rows, which already carry the note as the user row the
   * runtime wrote, so it is drawn only when it is new.
   */
  function applyProcessExitFiredEvent(evt: ForebrainRunEvent, historical: boolean) {
    const sequence = Number(evt.sequence ?? 0)
    if (historical || (sequence > 0 && sequence <= observerHighWater)) return
    const payload = (evt.payload ?? {}) as Record<string, unknown>
    const body = String(payload.processExitBody ?? payload.process_exit_body ?? '').trim()
    if (!body) return
    const rawFailed = payload.processExitFailed ?? payload.process_exit_failed
    const failed = rawFailed === true
    const exitCode = optionalNumber(payload.processExitCode ?? payload.process_exit_code)
    const exitSignal = optionalNumber(payload.processExitSignal ?? payload.process_exit_signal)
    // The note opens the turn its exit started: it names that turn's run, and
    // the projection reads it as the first activity of a new turn even before
    // the assistant host for that run has arrived (plan 563).
    const runId = String(evt.runId ?? '').trim()
    const card: ChatMessage = {
      id: `process-exit-${String(evt.id ?? '').trim() || Date.now()}`,
      role: 'user',
      content: body,
      origin: 'process',
      ...(runId ? { runId } : {}),
      beginsConversationTurn: true,
      processExitBody: body,
      processExitFailed: failed,
      ...(exitCode !== undefined ? { processExitCode: exitCode } : {}),
      ...(exitSignal !== undefined ? { processExitSignal: exitSignal } : {}),
    }
    // The turn it started may already have its answer row (the announcement
    // arriving after turn_started, an out-of-order replay): the note is the
    // turn's first line either way, so it goes ahead of that row.
    const hostIndex = runId
      ? messages.value.findIndex((message) => message.role === 'assistant' && String(message.runId ?? '').trim() === runId)
      : -1
    messages.value = hostIndex >= 0
      ? [...messages.value.slice(0, hostIndex), card, ...messages.value.slice(hostIndex)]
      : [...messages.value, card]
  }

  /**
   * applyBoundPeerHeld restores what a freshly bound page should be showing
   * above its composer: the peer messages waiting for the person. They are not
   * in the transcript — a held message only becomes a row once the person
   * releases it — so the binding's snapshot is the only place a reload can
   * learn them, exactly as it is for a pending continuation.
   */
  function applyBoundPeerHeld(bound: { peerHeld?: ForebrainPeerHeldEntry[] }) {
    const held = Array.isArray(bound.peerHeld) ? bound.peerHeld : []
    heldPeers.value = held.map((row) => ({
      msgId: row.msgId,
      from: row.from,
      fromName: row.fromName,
      preview: row.preview,
      peerBody: row.peerBody || undefined,
      cause: row.cause,
      heldAtMs: row.heldAtMs,
      mark: row.mark,
      tone: row.tone,
    }))
    if (held.length) void refreshPeerDirectory()
  }

  /**
   * applyBoundProcesses restores the chat page's background-process banner on
   * a fresh bind (plan 654): the snapshot is the only place a reload learns
   * processes that started before it bound. No processes in the snapshot means
   * none running — the banner hides.
   */
  function applyBoundProcesses(bound: { processes?: ProcessRecord[] }) {
    backgroundProcesses.value = Array.isArray(bound.processes) ? bound.processes : []
  }

  /**
   * applyPeerHeldEvent tracks one held message's life: the engine announces it
   * when it is held and tells every page when the person's answer — or an
   * expiry — settled it. A held message is live state, so the same high-water
   * rule as the other run-less facts applies: the binding's snapshot already
   * accounts for everything up to it.
   */
  function applyPeerHeldEvent(evt: ForebrainRunEvent, historical: boolean) {
    const sequence = Number(evt.sequence ?? 0)
    if (historical || (sequence > 0 && sequence <= observerHighWater)) return
    const payload = (evt.payload ?? {}) as Record<string, unknown>
    const msgID = String(payload.msgId ?? payload.msg_id ?? '').trim()
    if (!msgID) return
    switch (evt.type) {
      case 'peer_message_held': {
       	const fromName = String(payload.fromName ?? payload.from_name ?? '').trim()
       	const body = String(payload.peerBody ?? payload.peer_body ?? '').trim()
       	const row: PeerHeldRow = {
          msgId: msgID,
          from: String(payload.from ?? '').trim() || undefined,
          fromName: fromName || undefined,
          preview: String(payload.preview ?? ''),
          peerBody: body || undefined,
          cause: String(payload.cause ?? ''),
          heldAtMs: Number(payload.heldAtMs ?? payload.held_at_ms ?? 0) || 0,
          // The identity block is the engine's derivation; a page that did not
          // get one (an older server) still draws the block, in the default tone.
          mark: String(payload.peerMark ?? payload.peer_mark ?? ''),
          tone: Number(payload.peerTone ?? payload.peer_tone ?? 0) || 0,
        }
        heldPeers.value = [...heldPeers.value.filter((held) => held.msgId !== msgID), row]
        void refreshPeerDirectory()
        return
      }
      case 'peer_message_settled':
        heldPeers.value = heldPeers.value.filter((held) => held.msgId !== msgID)
        return
    }
  }

  /**
   * peerTreeLive makes the same-tree roster a live read: while it is on, every
   * bind reads it once and every peer_tree_event reads it again (plan 466). The
   * web chat leaves it off, so its requests are unchanged; the app-server's
   * webview turns it on for the footer's ⇄ count (plan 465). There is no timer
   * behind it: the roster is read when the server says the directory changed.
   */
  let peerTreeLive = false

  function setPeerTreeLive(on: boolean) {
    peerTreeLive = on === true
  }

  /** readPeerTreeIfLive re-reads the drawer's payload on a bind or a directory
   *  change, and does nothing at all while the live read is off. */
  function readPeerTreeIfLive(sid?: string) {
    if (!peerTreeLive) return
    const target = String(sid ?? sessionId.value ?? '').trim()
    if (!target) return
    void refreshPeerDirectory()
  }

  /**
   * refreshPeerDirectory reads the drawer's payload: the files this directory is
   * having edited and the agents other processes host. It is read when the
   * drawer opens, when a held message arrives, when the reader pages the
   * "other directories" list, and — on the app-server's webview — when the
   * server says the directory changed (plan 466). The same payload carries all
   * of it.
   */
  async function refreshPeerDirectory(page = peerDirectoryPage.value) {
    const sid = String(sessionId.value ?? '').trim()
    if (!sid) {
      peerDirectory.value = { files: [], sameTree: [], other: [], otherTotal: 0 }
      return
    }
    peerDirectoryLoading.value = true
    try {
      const data = await forebrainApi.peersDirectory(sid, page, PEER_DIRECTORY_PAGE_SIZE)
      peerDirectoryPage.value = page
      peerDirectory.value = {
        files: Array.isArray(data.files) ? data.files : [],
        sameTree: Array.isArray(data.sameTree) ? data.sameTree : [],
        other: Array.isArray(data.other) ? data.other : [],
        otherTotal: Number(data.otherTotal ?? 0) || 0,
      }
      // The payload's held list is the same fact the events carry; taking it
      // here keeps the banner and the drawer from disagreeing on a cold read.
      if (Array.isArray(data.held)) {
        heldPeers.value = data.held
      }
    } catch {
      // A drawer that cannot be read opens empty rather than not at all: the
      // page's own conversation is unaffected.
    } finally {
      peerDirectoryLoading.value = false
    }
  }

  /** The reader's answer to one held message (plan 200 §3). The engine owns the
   *  delivery and the receipt; this only reports the choice, and the settled
   *  event that follows is what removes the banner everywhere. */
  async function answerPeerHeld(msgID: string, release: boolean): Promise<boolean> {
    const sid = String(sessionId.value ?? '').trim()
    if (!sid) return false
    try {
      if (release) await forebrainApi.releasePeerMessage(msgID)
      else await forebrainApi.denyPeerMessage(msgID)
      return true
    } catch {
      return false
    }
  }

  // While a send owns a run, its request socket is the sole deliverer that
  // applies that run's fragments: the gateway fans every event out to every
  // subscriber, and the observer's copy of a fragment has no id to dedup by —
  // applied at flush it would append the same words a second time. A page not
  // sending (a second tab, another surface's run) has no owned runs and still
  // draws live from the observer.
  function fragmentSuppressedBySend(evt: ForebrainRunEvent): boolean {
    return pushOnlyFragmentTypes.has(String(evt.type))
      && sendOwnedRunIds.has(String(evt.runId ?? '').trim())
  }

  function applyObservedEvent(evt: ForebrainRunEvent, historical = false) {
    const sid = String(evt.sessionId ?? '').trim()
    if (sid && sid !== String(sessionId.value ?? '').trim()) return
    if (AUTO_CONTINUE_EVENT_TYPES.has(String(evt.type))) {
      if (rememberObservedEvent(evt)) applyAutoContinueEvent(evt, historical)
      return
    }
    // The next-step ghost is the conversation's own live fact, filed under the
    // run that ended (plan 344). Push-only: read here, never from the timeline.
    if (String(evt.type) === 'prompt_suggested') {
      if (rememberObservedEvent(evt)) applyPromptSuggestedEvent(evt, historical)
      return
    }
    // A refused turn whose row has a paid twin: live state of the conversation,
    // filed under the run the refusal stopped, so it is read here rather than in
    // that run's timeline.
    if (String(evt.type) === PAID_TIER_EVENT_TYPE) {
      if (rememberObservedEvent(evt)) paidTierOffer.value = parsePaidTierOffer(evt.payload)
      return
    }
    if (String(evt.type) === 'heartbeat_fired') {
      if (rememberObservedEvent(evt)) applyHeartbeatFiredEvent(evt, historical)
      return
    }
    // A background process's exit note that woke the conversation is the
    // conversation's own live fact, filed under the run it started (plans
    // 518/519): read here, the way the heartbeat's prompt is.
    if (String(evt.type) === 'process_exit_fired') {
      if (rememberObservedEvent(evt)) applyProcessExitFiredEvent(evt, historical)
      return
    }
    // A peer message's hold and settlement are the conversation's own facts,
    // not a run's: they are filed with no run id and read here, the same way
    // the terminal's idle loop reads them (plan 200 §3).
    if (PEER_EVENT_TYPES.has(String(evt.type))) {
      if (rememberObservedEvent(evt)) applyPeerHeldEvent(evt, historical)
      return
    }
    // A task execution's state is the engine's own fact, published as it
    // moves and durable with the conversation. It is filed where the page
    // showing the execution reads it — live, and again from the snapshot a
    // page is handed when it binds, which is how a page opened mid-run draws
    // the state the run is in without asking the task.
    if (String(evt.type) === 'batch_execution') {
      recordBatchExecution(evt)
      rememberObservedEvent(evt)
      return
    }
    // A language-server recommendation is asked once, live: history replays
    // the answer's transcript line, and an event the observer already
    // accounted for is a reconnect, not a second offer.
    if (String(evt.type) === LSP_RECOMMENDATION_EVENT_TYPE) {
      const sequence = Number(evt.sequence ?? 0)
      if (rememberObservedEvent(evt) && !historical && !(sequence > 0 && sequence <= observerHighWater)) {
        lspRecommendation.value = parseLspRecommendation(evt.payload)
      }
      return
    }
    // The request websocket still carries legacy primary-turn operations for
    // compatibility, and their canonical mirror is observed here too. Record
    // that mirror's cursor/id rather than projecting it twice - but only for the
    // types those operations actually cover; everything else reaches the
    // conversation through this path alone.
    if (!historical && legacyAlreadyProjected(evt)) {
      rememberObservedEvent(evt)
      return
    }
    if (historical && !isSubagentHistoryEvent(evt) && transcriptBackedEventTypes.has(String(evt.type))) {
      rememberObservedEvent(evt)
      return
    }
    // A reload draws each finished compaction from its end alone: the history
    // rows carry the conversation's own, and a subagent's is rebuilt from the
    // event that ended it. What only drove the running card replays nothing,
    // so a compaction interrupted before it ended never reloads as running.
    if (historical && FOREBRAIN_COMPACTION_EVENT_TYPES.has(String(evt.type)) &&
      (!isSubagentHistoryEvent(evt) || evt.type === 'context_compacting' || evt.type === 'context_compact_progress')) {
      rememberObservedEvent(evt)
      return
    }
    // A goal's lines come with the history rows, where they were drawn live.
    if (historical && FOREBRAIN_GOAL_EVENT_TYPES.has(String(evt.type))) {
      rememberObservedEvent(evt)
      return
    }
    if (!historical && fragmentSuppressedBySend(evt)) return
    if (!historical && (historyLoadingSession || isStreaming.value)) {
      bufferedSessionEvents.push(evt)
      return
    }
    const projection = eventProjection(evt)
    handleRunEvent(evt, projection.assistantMessageId, projection.planBlocks, projection.state)
  }

  function flushBufferedSessionEvents() {
    if (historyLoadingSession || isStreaming.value || bufferedSessionEvents.length === 0) return
    const queued = bufferedSessionEvents.splice(0, bufferedSessionEvents.length)
      .sort((a, b) => Number(a.sequence ?? 0) - Number(b.sequence ?? 0))
    for (const evt of queued) applyObservedEvent(evt)
  }

  // flushStreamPartials applies the in-flight pieces that arrived while the
  // history was still loading, once their target messages exist.
  function flushStreamPartials() {
    if (historyLoadingSession || bufferedStreamPartials.length === 0) return
    const queued = bufferedStreamPartials.splice(0, bufferedStreamPartials.length)
    for (const partial of queued) applyStreamPartial(partial)
  }

  /**
   * Says what a conversation's observation socket is doing, for the pages that
   * draw its frames: a page showing the last frame it received cannot tell a
   * run that stopped moving from a line that stopped carrying it
   * (lib/liveConnection keeps the answer per conversation).
   */
  function markObserverLive(target: string) {
    observerReconnectFailures = 0
    observerReconnectDelay = OBSERVER_RECONNECT_MIN_MS
    setLiveState(target, 'live')
  }

  /**
   * One dropped socket, one wait, one re-open: a reconnect replays the durable
   * tail from the bind's cursor, so the conversation heals itself and all the
   * wait decides is how soon. The wait doubles per failed attempt up to the
   * cap, and the count is what turns "reconnecting" into "offline" for the
   * pages that draw it.
   */
  function scheduleObserverReconnect(target: string) {
    observerReconnectFailures += 1
    setLiveState(
      target,
      observerReconnectFailures >= OBSERVER_OFFLINE_AFTER_FAILURES ? 'offline' : 'reconnecting',
    )
    if (observerReconnectTimer) clearTimeout(observerReconnectTimer)
    const wait = observerReconnectDelay
    observerReconnectDelay = Math.min(wait * 2, OBSERVER_RECONNECT_MAX_MS)
    observerReconnectTimer = setTimeout(() => {
      observerReconnectTimer = null
      if (sessionObserver || observerSessionId !== target || sessionId.value !== target) return
      observerReady = null
      void startSessionObserver(target)
    }, wait)
  }

  /** Drops a pending re-open: the conversation it belonged to is gone. */
  function stopObserverReconnect() {
    if (observerReconnectTimer) clearTimeout(observerReconnectTimer)
    observerReconnectTimer = null
  }

  /**
   * Closes the observation socket without it reading as a dropped line. The
   * page closes its own socket whenever it replaces it (another conversation,
   * a rebind after an answer): that is not a connection that failed, and it is
   * neither retried nor reported.
   */
  function closeSessionObserver() {
    const socket = sessionObserver
    sessionObserver = null
    if (!socket) return
    closedOnPurpose.add(socket)
    try { socket.close() } catch { /* noop */ }
  }

  function startSessionObserver(sid: string): Promise<void> {
    const target = sid.trim()
    if (!target) return Promise.resolve()
	if (typeof WebSocket === 'undefined') return Promise.resolve()
    if (sessionObserver && observerSessionId === target && observerReady) return observerReady
    stopObserverReconnect()
    closeSessionObserver()
    observerSessionId = target
    const ws = openForebrainChatSocket()
    sessionObserver = ws
    observerReady = new Promise<void>((resolve) => {
      let settled = false
      const ready = () => {
        if (!settled) {
          settled = true
          resolve()
        }
      }
      ws.onopen = () => {
        ws.send(JSON.stringify({
          op: 'bind_session',
		  protocol_version: FOREBRAIN_GATEWAY_WS_PROTOCOL_VERSION,
          request_id: `observe-${Date.now()}`,
          session_id: target,
          cursor: sessionEventCursor,
        }))
      }
      ws.onmessage = (message) => {
        try {
          const raw = JSON.parse(String(message.data)) as Record<string, unknown>
          // A frame arrived: the line is carrying this conversation again.
          // The two fatal branches below take it back — nothing more is coming.
          markObserverLive(target)
		  const hello = parseForebrainGatewayServerHello(raw)
		  if (hello?.protocolVersion && hello.protocolVersion !== FOREBRAIN_GATEWAY_WS_PROTOCOL_VERSION) {
			observerSessionId = ''
			setError(`Gateway protocol mismatch (client ${FOREBRAIN_GATEWAY_WS_PROTOCOL_VERSION}, server ${hello.protocolVersion})`)
			setLiveState(target, 'offline')
			try { ws.close() } catch { /* noop */ }
			ready()
			return
		  }
          const bound = parseForebrainSessionBoundMessage(raw)
          if (bound) {
            observerHighWater = bound.highWater ?? 0
            if (autoContinueSequence <= observerHighWater) applyBoundAutoContinues(bound)
            // The held peer messages are live state too, and a page that binds
            // after one arrived has no other way to learn it (plan 200 §3).
            applyBoundPeerHeld(bound)
            // The running background processes are live state of the same kind:
            // a page that binds while they run is told them here (plan 654).
            applyBoundProcesses(bound)
            // One bind of this conversation's observation socket: the first
            // attach, or a reconnect. A page driving itself from the frames
            // this socket carries counts them to tell the two apart — the
            // first attach is already preceded by that page's own read.
            noteSessionBound(target)
            // A bind is the one moment a page knows it has missed nothing since
            // subscribing: the events that follow only say "changed", so the
            // roster is read here (plan 466).
            readPeerTreeIfLive(target)
            ready()
            return
          }
          const mcpStatusMsg = parseForebrainMcpStatusMessage(raw)
          if (mcpStatusMsg) {
            mcpStatus.value = mcpStatusMsg
            return
          }
          const peerTreeMsg = parseForebrainPeerTreeMessage(raw)
          if (peerTreeMsg) {
            // The server says this conversation's same-tree roster may have
            // changed; the authoritative rows are the directory read, so a page
            // that shows them reads again (plan 466).
            if (peerTreeLive && peerTreeMsg.sessionId === String(sessionId.value ?? '').trim()) {
              void refreshPeerDirectory()
            }
            return
          }
          const processesMsg = parseForebrainProcessesMessage(raw)
          if (processesMsg) {
            // The rows are this conversation's running processes; a socket that
            // has since moved on does not apply them (plan 654).
            if (processesMsg.sessionId === String(sessionId.value ?? '').trim()) {
              backgroundProcesses.value = processesMsg.processes
            }
            return
          }
          if (String(raw.op ?? '').trim() === 'stream_partial') {
            // The in-flight text and tool output this process holds for the
            // conversation; the durable snapshot cannot carry them because the
            // deltas are push-only. Until the history has been projected its
            // target message does not exist, so it waits in order to be applied
            // after. A local send owns the live tail: its own socket handles
            // the partials, so the observer drops them rather than fighting it.
            if (historyLoadingSession) {
              bufferedStreamPartials.push(toCamelCase(raw) as Record<string, unknown>)
            } else if (!isStreaming.value) {
              applyStreamPartial(toCamelCase(raw) as Record<string, unknown>)
            }
            return
          }
          const evt = parseForebrainRunEventMessage(raw)
		  if (evt && !isSupportedForebrainRunEventSchema(evt.schemaVersion)) {
			observerSessionId = ''
			setError(`Unsupported session event schema ${evt.schemaVersion}; this client supports ${FOREBRAIN_RUN_EVENT_SCHEMA_VERSION}`)
			setLiveState(target, 'offline')
			try { ws.close() } catch { /* noop */ }
			ready()
			return
		  }
          if (evt) applyObservedEvent(evt)
        } catch {
          // A malformed optional notification must not tear down observation.
        }
      }
      ws.onerror = ready
      ws.onclose = () => {
        ready()
        if (sessionObserver === ws) sessionObserver = null
        // A socket this page closed itself says nothing about the line.
        if (closedOnPurpose.delete(ws)) return
        if (observerSessionId !== target || sessionId.value !== target) return
        scheduleObserverReconnect(target)
      }
    })
    return observerReady
  }

  // rebindSessionObserver re-opens the observation socket for the open
  // conversation. A bind is what makes the gateway reconcile the session's
  // MCP half, so an answer given just now takes effect without waiting for a
  // reload: the servers the user allowed are up in the session being entered.
  //
  // The old socket is closed first and the cursor travels with the new bind,
  // so the conversation continues where it was: the events it already applied
  // are not replayed, and the ones that arrive meanwhile are the same ones
  // the closed socket would have carried.
  function rebindSessionObserver(): void {
    const sid = String(sessionId.value ?? '').trim()
    stopObserverReconnect()
    closeSessionObserver()
    observerSessionId = ''
    if (!sid) return
    void startSessionObserver(sid)
  }

  function applySessionReset(options: SessionResetOptions) {
    const sid = String(options.sid ?? '').trim()
    sessionId.value = sid || null
	  historyGeneration += 1
	  sessionEventCursor = 0
	  appliedEventIDs.clear()
	  historyPlanEvents = []
	  historyPlanCardsByRun = new Map()
	  legacyMirroredRunIDs.clear()
	  sendOwnedRunIds.clear()
	  eventProjectionByRun.clear()
	  clearSubagentCardState()
	  bufferedSessionEvents.splice(0, bufferedSessionEvents.length)
	  bufferedStreamPartials.splice(0, bufferedStreamPartials.length)
	  historyLoadingSession = sid
	  stopObserverReconnect()
	  closeSessionObserver()
	  // The conversation being entered has not dropped anything: it is about to
	  // bind for the first time, and what it says about the line starts over.
	  observerReconnectDelay = OBSERVER_RECONNECT_MIN_MS
	  observerReconnectFailures = 0
	  setLiveState(sid, 'live')
	  observerSessionId = ''
	  observerHighWater = 0
	  autoContinueSequence = 0
	  autoContinue.value = null
	  suggestion.value = null
	  paidTierOffer.value = null
	  subagentAutoContinue.value = {}
	  heldPeers.value = []
	  backgroundProcesses.value = []
	  peerDirectory.value = { files: [], sameTree: [], other: [], otherTotal: 0 }
	  peerDirectoryPage.value = 1
	  lspRecommendation.value = null
    const generation = historyGeneration
    if (!options.keepLastSession) persistLastSessionId(sid || null)
    messages.value = []
    sessionArtifacts.value = []
	historyLoading.value = Boolean(sid && options.loadMessages)
	historyError.value = null
    plan.value = null
    subagents.value = []
    answer.value = ''
    setError(null)
    serverPendingInput.value = emptyPendingInputPreview()
    // Messages held for a run in the conversation being left belong to no
    // conversation now; they go back to the composer rather than follow it.
    const held = heldBeforeRun.value
    heldBeforeRun.value = []
    giveBackHeld(held)
    isStreaming.value = false
    clearRuntimeStatus()
    streamAbortController = null
    activeRunId = null
    contextSignals.value = emptyContextRuntimeSignals()
    sessionOutputRate.value = null

    if (!sid) {
      mode.value = 'agent'
      modePhase.value = ''
      return
    }
    if (options.loadMessages) {
      loadMessages(sid).catch(() => {})
	} else {
	  historyLoadingSession = ''
    }
	void startSessionObserver(sid)
    if (options.loadMode) {
      forebrainApi.sessionMode(sid).then((m) => {
        if (generation !== historyGeneration || sessionId.value !== sid) return
        mode.value = normalizeMode(m.mode)
        modePhase.value = String(m.phase ?? '').trim()
      }).catch(() => {
        if (generation !== historyGeneration || sessionId.value !== sid) return
        mode.value = 'agent'
        modePhase.value = ''
      })
    }
  }

  function updateSubagent(agentId: string, apply: (entry: SubagentTranscript) => SubagentTranscript) {
    const id = agentId.trim()
    if (!id) return
    const index = subagents.value.findIndex((entry) => entry.agentId === id)
    const current = index >= 0 ? subagents.value[index] : emptySubagentTranscript(id)
    const next = { ...apply({ ...current }), updatedSeq: current.updatedSeq + 1 }
    subagents.value = index >= 0
      ? subagents.value.map((entry, i) => (i === index ? next : entry))
      : [...subagents.value, next]
  }

  /**
   * appendWorkerBlock draws one rebuilt worker block on the subagent's view.
   * The block was finalised at write time, so it is appended whole - the live
   * blocks a block delta would have streamed are not the source here.
   */
  function appendWorkerBlock(agentId: string, block: TimelineBlock) {
    updateSubagent(agentId, (entry) => ({ ...entry, blocks: [...entry.blocks, block] }))
  }

  /**
   * applyWorkerBackedDelta consumes one event of an execution whose words live
   * in its worker transcript. A tool event draws every block up to and
   * including that call's card — the durable log keeps no text deltas, so the
   * thinking and answers before the call ride with it — and swallows the call's
   * other event; a call the rows hold no card for (stopped before its row was
   * written) stays on the event path. A text delta, in a log that still holds
   * them, starts its group's block. Events that are not part of a block - an
   * approval, a plan card, the lifecycle - fall through to the ordinary
   * routing, so they keep the place among the blocks that live drew them at.
   *
   * It reports whether the event was consumed.
   */
  function applyWorkerBackedDelta(agentId: string, evt: ForebrainRunEvent, payload: Record<string, unknown>, body: WorkerBody): boolean {
    const startGroup = (group: WorkerBody['group']) => {
      body.group = group
      const block = body.blocks[body.cursor++]
      if (block) appendWorkerBlock(agentId, block)
    }
    switch (evt.type) {
      case 'reasoning_delta':
        if (body.group !== 'thinking') startGroup('thinking')
        return true
      case 'reasoning_done':
        body.group = ''
        return true
      case 'assistant_delta':
        if (body.group !== 'assistant') startGroup('assistant')
        return true
      case 'tool_call_started':
      case 'tool_call_completed': {
        const stepId = String(payload.stepId ?? '').trim()
        if (!stepId) return false
        body.group = ''
        if (body.drawn.has(stepId)) return true
        const at = body.blocks.findIndex((block, i) => i >= body.cursor && block.kind === 'tool' && block.step.stepId === stepId)
        if (at < 0) return false
        for (const block of body.blocks.slice(body.cursor, at + 1)) appendWorkerBlock(agentId, block)
        body.cursor = at + 1
        body.drawn.add(stepId)
        return true
      }
      case 'tool_output_delta':
        return true
      default:
        return false
    }
  }

  /**
   * drawWorkerRest draws what an execution's rows still hold — a text-only
   * execution, or the thinking and answer after its last call — when the
   * execution ends, ahead of the end's own blocks.
   */
  function drawWorkerRest(agentId: string, body: WorkerBody) {
    for (const block of body.blocks.slice(body.cursor)) appendWorkerBlock(agentId, block)
    body.cursor = body.blocks.length
    body.group = ''
  }

  /**
   * loadReplayWorkerBodies reads, once, the worker sessions a reloaded
   * conversation's subagent spawns name, and rebuilds each execution's words
   * from its rows. Every execution of a subagent — its dispatch, each
   * subagent_continue, an automatic continuation — shares its run id and its
   * worker session, so the run's rows are cut at each later execution's prompt:
   * the user row its spawn's task names (a prompt the rows do not hold cuts
   * nothing, and its rows stay with the execution before it). An event draws
   * from the execution it belongs to: a spawn or an end from its own, anything
   * else from the run's latest spawn. Kept as one body per run, a continuation's
   * words were drawn into the execution before it.
   *
   * A spawn with no worker session id, a worker session the reader can no
   * longer see, and an execution with no rows in its worker session all leave
   * that execution on the event path - the fallback until the rows recorded
   * before the transcript contract are migrated.
   */
  async function loadReplayWorkerBodies(events: ForebrainRunEvent[]): Promise<void> {
    const executionKey = (evt: ForebrainRunEvent, executionId: unknown) =>
      String(executionId ?? '').trim() || `spawn#${replayEventKey(evt)}`
    const runs = new Map<string, { agentId: string; workerSessionId: string; executions: { key: string; task: string }[] }>()
    for (const evt of events) {
      if (evt.type !== 'subagent_spawned') continue
      const payload = evt.payload ?? {}
      const workerSessionId = String(payload.workerSessionId ?? '').trim()
      const runId = String(evt.runId ?? '').trim()
      if (!workerSessionId || !runId) continue
      let run = runs.get(runId)
      if (!run) {
        run = { agentId: String(payload.agentId ?? '').trim(), workerSessionId, executions: [] }
        runs.set(runId, run)
      }
      run.executions.push({ key: executionKey(evt, payload.executionId), task: String(payload.task ?? '').trim() })
    }
    if (!runs.size) return
    const planCardsByRun = planCardCountsByRun(events)
    const rowsBySession = new Map<string, ChatMessageRecord[]>()
    await Promise.all([...new Set([...runs.values()].map((run) => run.workerSessionId))].map(async (workerSessionId) => {
      try {
        const rows = await forebrainApi.chatMessages(workerSessionId, 0)
        if (Array.isArray(rows)) rowsBySession.set(workerSessionId, rows)
      } catch {
        // A worker session the reader cannot see stays on the event path.
      }
    }))
    const bodies = new Map<string, WorkerBody>()
    for (const [runId, run] of runs) {
      const segments: ChatMessageRecord[][] = run.executions.map(() => [])
      let current = 0
      for (const row of rowsBySession.get(run.workerSessionId) ?? []) {
        if (String(row.runId ?? '').trim() !== runId) continue
        const next = run.executions[current + 1]?.task
        if (next && row.role === 'user' && String(row.content ?? '').trim() === next) current++
        segments[current].push(row)
      }
      segments.forEach((rows, i) => {
        const blocks = rows.length ? subagentBlocksFromTranscript(rows, planCardsByRun) : []
        if (blocks.length) {
          bodies.set(`${runId}\u0000${run.executions[i].key}`, { agentId: run.agentId, blocks, cursor: 0, group: '', drawn: new Set() })
        }
      })
    }
    const latest = new Map<string, string>()
    for (const evt of events) {
      const runId = String(evt.runId ?? '').trim()
      if (!runId) continue
      let key = latest.get(runId) ?? ''
      if (evt.type === 'subagent_spawned') {
        key = executionKey(evt, evt.payload?.executionId)
        latest.set(runId, key)
      } else if (evt.type === 'subagent_ended' && String(evt.payload?.executionId ?? '').trim()) {
        key = String(evt.payload?.executionId).trim()
      }
      const body = bodies.get(`${runId}\u0000${key}`)
      if (body) replayWorkerBodies.set(replayEventKey(evt), body)
    }
  }

  /**
   * routeSubagentEvent keeps everything a subagent produces on the subagent's
   * own transcript. Without it the child's answer would be appended to the
   * primary assistant message and its tool calls mixed into the main step list,
   * so the conversation would read as if the agent had said things it never
   * said.
   */
  function routeSubagentEvent(agentId: string, evt: ForebrainRunEvent, payload: Record<string, unknown>): boolean {
    const workerBody = replayWorkerBodies.get(replayEventKey(evt))
    if (workerBody && applyWorkerBackedDelta(agentId, evt, payload, workerBody)) {
      // The rows draw the call's card, but the call still lands on the card
      // task its execution is bound to: a reloaded card names the subagent's
      // last call the way the live one did.
      if (evt.type === 'tool_call_started' || evt.type === 'tool_call_completed') countSubagentToolEvent(agentId, evt, payload)
      return true
    }
    switch (evt.type) {
      case 'context_compacting':
      case 'context_compact_progress':
      case 'context_compacted':
      case 'context_compact_failed': {
        // A subagent's compaction rewrote that subagent's history; its card is
        // part of the subagent's own transcript.
        const update = parseCompactionEvent(evt.type, payload)
        if (update) {
          updateSubagent(agentId, (entry) => ({ ...entry, blocks: applyCompactionUpdate(entry.blocks, update, evt.createdAt) }))
        }
        return true
      }
      case 'assistant_delta': {
        const text = String(payload.text ?? '')
        if (!text) return true
        updateSubagent(agentId, (entry) => ({
          ...entry,
          // Text after thinking closes the thinking block, the way the terminal
          // finalises reasoning before it prints the answer.
          blocks: appendStreamedText(
            closeStreamedBlocks(entry.blocks, ['thinking'], evt.createdAt),
            'assistant',
            text,
            evt.id,
            evt.createdAt,
          ),
        }))
        return true
      }
      case 'reasoning_delta': {
        const text = cleanReasoningText(String(payload.text ?? ''))
        if (!text) return true
        updateSubagent(agentId, (entry) => ({
          ...entry,
          // Thinking after text closes the text block, the way text closes
          // the thinking block: a block of one kind ends when a block of the
          // other starts, in either direction.
          blocks: appendStreamedText(
            closeStreamedBlocks(entry.blocks, ['assistant'], evt.createdAt),
            'thinking',
            text,
            evt.id,
            evt.createdAt,
          ),
        }))
        return true
      }
      case 'assistant_done':
        updateSubagent(agentId, (entry) => ({
          ...entry,
          blocks: closeStreamedBlocks(entry.blocks, ['assistant'], evt.createdAt),
        }))
        return true
      case 'reasoning_done':
        updateSubagent(agentId, (entry) => ({
          ...entry,
          blocks: closeStreamedBlocks(entry.blocks, ['thinking'], evt.createdAt),
        }))
        return true
      case 'transport_retry':
        // Same semantics as the conversation's own stream, scoped to this
        // subagent's transcript: the dead attempt's in-flight text goes — a
        // cleared notice carries the final dead attempt's withdraw when the
        // cap ran out — and the retry itself lives on the tab's status line,
        // never in the transcript. A resend that withdraws finished thinking
        // drops those blocks too.
        updateSubagent(agentId, (entry) => ({
          ...entry,
          blocks: dropDeadAttemptBlocks(entry.blocks, payload.dropFinishedThinking === true, payload.dropAttemptOutput === true),
          retry: payload.cleared ? undefined : transportRetryStatusOf(payload),
        }))
        return true
      case 'response_notice':
        // A subagent's answer finished from what completed is a fact of its
        // own transcript; a stream retried without streaming is a main-
        // conversation-only warning.
        if (String(payload.kind ?? '') === 'incomplete') {
          updateSubagent(agentId, (entry) => ({
            ...entry,
            blocks: [...entry.blocks, { kind: 'error', id: evt.id ?? '', text: String(payload.text ?? '') }],
          }))
          return true
        }
        return false
      case 'usage_delta':
        updateSubagent(agentId, (entry) => ({
          ...entry,
          inputTokens: entry.inputTokens + Number(payload.inputTokens ?? 0),
          outputTokens: entry.outputTokens + Number(payload.outputTokens ?? 0),
        }))
        return true
      case 'tool_call_started':
      case 'tool_call_completed': {
        const completed = evt.type === 'tool_call_completed'
        const step = toolStepFromPayload(payload, completed, `${payload.toolName ?? 'tool'}-${evt.id ?? ''}`)
        // A subagent's own call is one of these cards when it says so, and
        // every tool event it runs lands on the card task it was bound to.
        rememberSubagentCallStep(step)
        countSubagentToolEvent(agentId, evt, payload)
        updateSubagent(agentId, (entry) => {
          entry = { ...entry, blocks: closeStreamedBlocks(entry.blocks, ['assistant', 'thinking'], evt.createdAt) }
          const index = entry.blocks.findIndex((b) => b.kind === 'tool' && b.step.stepId === step.stepId)
          if (index >= 0) {
            // The completion replaces the running card in place rather than
            // adding a second one for the same call.
            const blocks = entry.blocks.map((block, i) => (
              i === index && block.kind === 'tool'
                ? { kind: 'tool' as const, step: { ...block.step, ...step } }
                : block
            ))
            return { ...entry, blocks }
          }
          // A call interrupts whatever the subagent was saying, so the text so
          // far becomes its own block above the call.
          const closed = closeStreamedBlocks(entry.blocks, ['assistant', 'thinking'], evt.createdAt)
          return { ...entry, blocks: [...closed, { kind: 'tool', step }] }
        })
        return true
      }
      case 'plan_updated': {
        // A subagent keeps its own todo list. Leaving this to the main handler
        // put a worker's checklist in the conversation and overwrote the
        // conversation's own plan progress with it.
        const plan = parsePlanUpdatePayload(payload)
        if (!plan) return true
        updateSubagent(agentId, (entry) => ({
          ...entry,
          // The facts its working line shows and its next worked line closes
          // with.
          plan: (plan.total ?? 0) > 0
            ? { done: plan.completed ?? 0, total: plan.total ?? 0 }
            : undefined,
          blocks: [
            ...closeStreamedBlocks(entry.blocks, ['assistant', 'thinking'], evt.createdAt),
            { kind: 'plan' as const, id: evt.id, plan },
          ],
        }))
        return true
      }
      case 'tool_output_delta': {
        const stepId = String(payload.stepId ?? '').trim()
        const text = String(payload.text ?? '')
        if (!stepId || !text) return true
        updateSubagent(agentId, (entry) => ({
          ...entry,
          blocks: entry.blocks.map((block) => (
            block.kind === 'tool' && block.step.stepId === stepId
              ? { ...block, step: { ...block.step, output: `${block.step.output ?? ''}${text}` } }
              : block
          )),
        }))
        return true
      }
      case 'approval_requested': {
        const actionId = String(payload.actionId ?? '').trim()
        updateSubagent(agentId, (entry) => ({
          ...entry,
          status: 'waiting_approval',
          blocks: actionId && !entry.blocks.some((block) => block.kind === 'approval' && block.actionId === actionId)
            ? [...closeStreamedBlocks(entry.blocks, ['assistant', 'thinking'], evt.createdAt), {
                kind: 'approval' as const,
                id: evt.id ?? `approval-${actionId}`,
                actionId,
                actionKind: String(payload.actionKind ?? '').trim(),
                status: 'pending',
                message: String(payload.message ?? '').trim() || undefined,
                // The call this gate holds, named the way the conversation's
                // own blocks name it, so a subagent's waiting card hangs its
                // gate on itself (plan 138).
                toolStepId: String(payload.toolStepId ?? '').trim() || undefined,
              }]
            : entry.blocks,
        }))
        return true
      }
      case 'approval_resolved': {
        const actionId = String(payload.actionId ?? '').trim()
	const decision = normalizeApprovalDecision(String(payload.decision ?? payload.status ?? 'resolved'))
        // A delivered review printed no line for the user: the decision still
        // lands, and a record that carried no line draws none.
        const confirmation = (() => {
          const raw = String(payload.confirmation ?? '').trim()
          return raw || undefined
        })()
        updateSubagent(agentId, (entry) => ({
          ...entry,
		  status: decision === 'cancelled'
			? 'cancelled'
			: decision === 'expired' || decision === 'error'
			  ? 'failed'
			: entry.status === 'waiting_approval' ? 'running' : entry.status,
		  blocks: entry.blocks.some((block) => block.kind === 'approval' && block.actionId === actionId)
			? entry.blocks.map((block) => (
				block.kind === 'approval' && block.actionId === actionId
				  ? {
					  ...block,
					  status: decision,
					  confirmation: confirmation ?? block.confirmation,
					  message: String(payload.reason ?? block.message ?? '').trim() || undefined,
					}
				  : block
			  ))
			: actionId ? [...closeStreamedBlocks(entry.blocks, ['assistant', 'thinking'], evt.createdAt), {
				kind: 'approval' as const,
				id: evt.id ?? `approval-${actionId}`,
				actionId,
				actionKind: String(payload.actionKind ?? '').trim(),
				status: decision,
				confirmation,
				message: String(payload.reason ?? '').trim() || undefined,
			  }] : entry.blocks,
        }))
        return true
      }
      case 'pending_input_updated':
        // The subagent's own queue, as its own view shows it — never the
        // conversation's.
        applyPendingInputPreview(payload, agentId)
        return true
      case 'token_budget_updated': {
        const budget = parseTokenBudgetPayload(payload)
        if (budget) updateSubagent(agentId, (entry) => ({ ...entry, tokenBudget: budget }))
        return true
      }
      case 'subagent_input_delivered': {
        // A steer the runtime handed this subagent: the person's own message
        // is their words in its transcript, the way the terminal draws it; a
        // peer's letter is another agent's letter, drawn as the same card the
        // conversation draws, with the sender identity the engine derived. It
        // is also what resumes an execution the user paused. An old event with
        // no origin stays the user's block — nothing here sniffs an envelope.
        const text = String(payload.text ?? '').trim()
        if (text) {
          const origin = String(payload.origin ?? '').trim()
          const peerFromName = String(payload.fromName ?? payload.from_name ?? '').trim()
          const peerMark = String(payload.peerMark ?? payload.peer_mark ?? '').trim()
          const peerTone = Number(payload.peerTone ?? payload.peer_tone ?? 0) || 0
          const peerBody = String(payload.peerBody ?? payload.peer_body ?? '').trim()
          // A background process's exit note handed to this subagent (plan
          // 518): the process card the conversation draws, never the user's
          // block and never the model-facing reminder.
          const processExitBody = String(payload.processExitBody ?? payload.process_exit_body ?? '').trim()
          const rawProcessFailed = payload.processExitFailed ?? payload.process_exit_failed
          const processExitFailed = rawProcessFailed === true
          const processExitCode = optionalNumber(payload.processExitCode ?? payload.process_exit_code)
          const processExitSignal = optionalNumber(payload.processExitSignal ?? payload.process_exit_signal)
          const delivered: TimelineBlock = origin === 'peer'
            ? {
                kind: 'letter' as const,
                id: evt.id,
                content: text,
                createdAt: eventTimestamp(evt.createdAt),
                ...(peerFromName ? { fromName: peerFromName } : {}),
                ...(peerMark ? { mark: peerMark } : {}),
                ...(peerFromName ? { tone: peerTone } : {}),
                ...(peerBody ? { body: peerBody } : {}),
              }
            : origin === 'process'
              ? {
                  kind: 'process-exit' as const,
                  id: evt.id,
                  body: processExitBody,
                  failed: processExitFailed,
                  ...(processExitCode !== undefined ? { exitCode: processExitCode } : {}),
                  ...(processExitSignal !== undefined ? { exitSignal: processExitSignal } : {}),
                }
              : { kind: 'user' as const, id: evt.id, text }
          updateSubagent(agentId, (entry) => ({
            ...entry,
            status: entry.status === 'waiting_input' ? 'running' : entry.status,
            blocks: [...closeStreamedBlocks(entry.blocks, ['assistant', 'thinking'], evt.createdAt), delivered],
          }))
          setSubagentCallTaskPaused(agentId, false)
        }
        return true
      }
      case 'subagent_paused': {
        // The user interrupted this subagent from its tab: the step it was on
        // stopped and the execution waits for their next message, which
        // continues the same dispatch. Its tab keeps its composer, and its
        // working line gives way to the line that says so.
        const id = `paused:${evt.id ?? payload.executionId ?? ''}`
        updateSubagent(agentId, (entry) => ({
          ...entry,
          // An execution that already ended keeps its outcome: a pause that
          // arrives after the end (a replay out of order) changes nothing.
          status: entry.status === 'running' || entry.status === 'waiting_approval' ? 'waiting_input' : entry.status,
          retry: undefined,
          blocks: entry.blocks.some((block) => block.kind === 'paused' && block.id === id)
            ? entry.blocks
            : [...closeStreamedBlocks(entry.blocks, ['assistant', 'thinking'], evt.createdAt), { kind: 'paused' as const, id }],
        }))
        setSubagentCallTaskPaused(agentId, true)
        return true
      }
      case 'queued_input_released': {
        // The subagent's execution ended with messages the user had sent it but
        // it never took. It is idle now and accepts nothing (plan 142, owner
        // 2026-10-26), so every one of them — the rest of its queue and what
        // the engine had planned to send next — goes back to the conversation's
        // composer, in the order it was written, with the code that says why.
        const released = [...releasedInputs(payload), ...releasedNextInputs(payload)]
        if (released.length) {
          void Promise.all(released.map(releasedSubmission)).then((subs) => {
            for (const sub of subs) giveBack(sub, '', 'subagent_ended')
          })
        }
        return true
      }
      default:
        return false
    }
  }

  /**
   * replaceInFlightThinking replaces the words of a view's last still-open
   * thinking block with `text`, or opens one when there is none. It is a
   * replace, not an append: the gateway sends the whole block it holds, and a
   * page that already drew part of the same block before a gap would otherwise
   * show the text twice.
   */
  function replaceInFlightThinking(blocks: TimelineBlock[], text: string, occurredAt?: unknown): TimelineBlock[] {
    const next = String(text ?? '')
    if (!next) return blocks
    const index = blocks.map((block) => block.kind === 'thinking' && block.open).lastIndexOf(true)
    if (index >= 0) {
      return blocks.map((block, i) => (i === index ? { ...block, text: next } : block))
    }
    return [...blocks, { kind: 'thinking', text: next, open: true, startedAt: eventTimestamp(occurredAt) }]
  }

  /**
   * replaceToolOutputs replaces the output of the running card for each named
   * step with the text the gateway holds, so a page that missed a call's output
   * mid-stream shows the same output the live deltas would have.
   */
  function replaceToolOutputs(blocks: TimelineBlock[], outputs: Record<string, unknown>[]): TimelineBlock[] {
    if (!outputs.length) return blocks
    const byStep = new Map<string, string>()
    for (const entry of outputs) {
      const stepId = String(entry.stepId ?? '').trim()
      if (stepId) byStep.set(stepId, String(entry.text ?? ''))
    }
    if (!byStep.size) return blocks
    return blocks.map((block) => (
      block.kind === 'tool' && byStep.has(block.step.stepId)
        ? { ...block, step: { ...block.step, output: byStep.get(block.step.stepId) } }
        : block
    ))
  }

  /**
   * applyStreamPartial applies the in-flight text and tool output the gateway
   * sends a page that arrives mid-turn — a reconnect, a fresh binding. The
   * deltas that built them are push-only and stored nowhere, so this is what a
   * page that missed them draws; the pieces are replaced, never appended, so
   * what it already had of the same block is not said twice.
   */
  function applyStreamPartial(payload: Record<string, unknown>, hostId = '') {
    const data = (payload.data && typeof payload.data === 'object') ? payload.data as Record<string, unknown> : payload
    const runId = String(payload.runId ?? '').trim()
    const agentId = String(data.agentId ?? payload.agentId ?? '').trim()
    const content = String(data.content ?? '')
    const reasoning = cleanReasoningText(String(data.reasoning ?? ''))
    const toolOutputs = Array.isArray(data.toolOutputs) ? data.toolOutputs as Record<string, unknown>[] : []
    if (!content && !reasoning && !toolOutputs.length) return
    const paint = (blocks: TimelineBlock[]): TimelineBlock[] => {
      let next = blocks
      if (content) {
        // Text after thinking closes the thinking block, the way the terminal
        // finalises reasoning before it prints the answer, and the answer is
        // the tail so a following delta continues it rather than opening a
        // second block.
        next = closeStreamedBlocks(next, ['thinking'])
        const index = next.map((block) => block.kind === 'assistant' && block.open).lastIndexOf(true)
        if (index >= 0) {
          const updated = { ...(next[index] as Extract<TimelineBlock, { kind: 'assistant' }>), text: content }
          next = [...next.slice(0, index), ...next.slice(index + 1), updated]
        } else {
          next = [...next, { kind: 'assistant', text: content, open: true }]
        }
        if (reasoning) {
          const tail = next.length - 1
          next = [...next.slice(0, tail), { kind: 'thinking', text: reasoning, open: false, startedAt: eventTimestamp(undefined) }, next[tail]]
        }
      } else if (reasoning) {
        next = replaceInFlightThinking(next, reasoning)
      }
      return replaceToolOutputs(next, toolOutputs)
    }
    if (agentId) {
      updateSubagent(agentId, (entry) => ({ ...entry, blocks: paint(entry.blocks) }))
      return
    }
    const target = hostId
      || String(eventProjectionByRun.get(runId)?.assistantMessageId ?? '').trim()
      || streamPartialHost(runId)
    if (!target) return
    updateMessageById(target, (message) => {
      const blocks = paint(message.blocks ?? [])
      return { ...message, blocks, content: spokenText(blocks) || message.content }
    })
  }

  /** streamPartialHost finds the running turn's message for a run by its id. */
  function streamPartialHost(runId: string): string {
    if (!runId) return ''
    const host = [...messages.value].reverse().find(
      (message) => message.role === 'assistant' && String(message.runId ?? '').trim() === runId,
    )
    return host?.id ?? ''
  }

  function applyPlanRuntimeStatus(planUpdate: PlanUpdateData) {
    runtimeStatus.value = {
      ...runtimeStatus.value,
      planCompleted: planUpdate.completed,
      planTotal: planUpdate.total,
    }
  }

  function applyPendingInputPreview(raw: unknown, agentId = '') {
    const parsed = parsePendingInputPreview(raw)
    const id = String(agentId ?? '').trim()
    if (id) {
      // A subagent's queue belongs to its own view: an empty preview retires
      // the entry rather than keeping an empty one around under its key.
      if (parsed.pendingSteers.length || parsed.rejectedSteers.length || parsed.queuedMessages.length) {
        subagentPendingInput.value = { ...subagentPendingInput.value, [id]: parsed }
      } else if (subagentPendingInput.value[id]) {
        const next = { ...subagentPendingInput.value }
        delete next[id]
        subagentPendingInput.value = next
      }
      return
    }
    serverPendingInput.value = parsed
  }

  /**
   * Hands a message to a run that is still going: as a steer, or queued for
   * the turn after it. Any message steers whatever it attached (plan 004's
   * D7, the terminal's rule): what it carries travels in the queue's record
   * of it, so it can still be handed back whole. Reports whether the run
   * took the message; one that has just ended takes nothing, and the caller
   * gives the message back rather than lose it.
   */
  async function queueActiveRunInput(runId: string, userMessage: string, disposition: 'steer' | 'queue', attached?: SendOptions['attached']): Promise<boolean> {
    const text = String(userMessage ?? '').trim()
    const attachmentIds = (attached?.attachments ?? []).map((attachment) => attachment.fileId)
    const imagePaths = attached?.mentionImages ?? []
    if (disposition === 'steer') {
      try {
        const steered = await forebrainApi.runInput(runId, {
          message: text,
          attachments: attachmentIds.length ? attachmentIds : undefined,
          mentionImages: imagePaths.length ? imagePaths : undefined,
        })
        applyPendingInputPreview(steered.preview)
        if (steered.accepted) return true
      } catch {
        // A steer the run cannot take waits for the next turn instead.
      }
    }
    try {
      const queued = await forebrainApi.runQueuedInput(runId, {
        message: text,
        attachments: attachmentIds.length ? attachmentIds : undefined,
        mentionImages: imagePaths.length ? imagePaths : undefined,
      })
      applyPendingInputPreview(queued.preview)
      return queued.accepted
    } catch {
      return false
    }
  }

  /**
   * Moves the messages held while a run was being prepared into that run, in
   * the order they were sent. Any the run no longer takes come back to the
   * composer together, on the first of them.
   */
  async function flushHeldIntoRun(runId: string) {
    const held = heldBeforeRun.value
    if (!held.length) return
    heldBeforeRun.value = []
    for (const item of held) {
      const disposition = item.options.activeInputDisposition === 'queue' ? 'queue' : 'steer'
      if (!await queueActiveRunInput(runId, item.text, disposition, item.options.attached)) {
        giveBack(submissionOf(item.text, item.options))
      }
      item.settle()
    }
  }

  /** Gives messages that waited on a send back to the composer, in order. */
  function giveBackHeld(held: HeldSend[]) {
    for (const item of held) {
      giveBack(submissionOf(item.text, item.options))
      item.settle()
    }
  }

  /**
   * Gives a message back to the composer. Everything given back before the
   * composer takes it is one draft, in the order it was written. A refusal
   * travels as the runtime's sentence plus, when it sent one, the stable code
   * behind it — the code is what lets the notice say the sentence in the
   * viewer's language when it is drawn, the way a run's error block does. The
   * code can also stand on its own, when this surface is the one that knows
   * what happened and the page writes the sentence itself.
   */
  function giveBack(submission: ComposerSubmission, notSentBecause = '', notSentBecauseCode = '') {
    const code = notSentBecauseCode.trim()
    if (notSentBecause || code) {
      returnedNotice.value = notSentBecause
      returnedNoticeCode.value = code || null
    }
    returnedDraft.value = returnedDraft.value ? mergeSubmissions(returnedDraft.value, submission) : submission
  }

  /** The composer takes what was given back to it. */
  function takeReturnedDraft(): ComposerSubmission | null {
    const draft = returnedDraft.value
    returnedDraft.value = null
    return draft
  }

  /** Why the message given back was not sent, when something stopped it. */
  function takeReturnedNotice(): string | null {
    const notice = returnedNotice.value
    returnedNotice.value = null
    return notice
  }

  /** The stable code behind that reason, when the runtime sent one. */
  function takeReturnedNoticeCode(): string | null {
    const code = returnedNoticeCode.value
    returnedNoticeCode.value = null
    return code
  }

  /** A handed-back message whole, its attachments described by upload name. */
  async function releasedSubmission(input: ReleasedInput): Promise<ComposerSubmission> {
    return {
      text: input.text,
      attachments: await Promise.all(input.attachments.map(submittedAttachment)),
      mentionImages: input.mentionImages,
    }
  }

  /**
   * A queued message as the gateway hands it back. Its attachments come back
   * by id, and each is described by the name it was uploaded under.
   */
  async function queuedSubmission(resp: RunInputResponse): Promise<ComposerSubmission | null> {
    const attachmentIds = Array.isArray(resp.attachments) ? resp.attachments.filter(Boolean) : []
    const submission: ComposerSubmission = {
      text: String(resp.message ?? '').trim(),
      attachments: await Promise.all(attachmentIds.map(submittedAttachment)),
      mentionImages: Array.isArray(resp.mentionImages) ? resp.mentionImages.filter(Boolean) : [],
    }
    if (!submission.text && submission.attachments.length === 0 && submission.mentionImages.length === 0) return null
    return submission
  }

  /**
   * Takes the newest queued message back to edit, whole. A message still held
   * for a run that has not started is the newest there is.
   */
  async function editLastQueuedMessage(): Promise<ComposerSubmission | null> {
    const held = heldBeforeRun.value
    const newest = held[held.length - 1]
    if (newest) {
      heldBeforeRun.value = held.slice(0, -1)
      newest.settle()
      return submissionOf(newest.text, newest.options)
    }
    const runId = activeRunId?.trim()
    if (!runId) return null
    try {
      const resp = await forebrainApi.runQueuedInput(runId, { action: 'edit_last' })
      applyPendingInputPreview(resp.preview)
      if (!resp.accepted) return null
      return queuedSubmission(resp)
    } catch {
      // The run ended between the preview and the key: its queue is being
      // handed back as it ends, so there is nothing left to recall here.
      return null
    }
  }

  /**
   * An attachment known only by id, with the name and type it was uploaded
   * under. The id is what the message carries; if the gateway cannot describe
   * the file, the attachment still comes back and is shown by a generic label.
   */
  async function submittedAttachment(fileId: string): Promise<SubmittedAttachment> {
    try {
      const info = await forebrainApi.fileInfo(fileId)
      return { fileId, filename: String(info.originalName ?? '').trim(), mediaType: String(info.mediaType ?? '').trim() }
    } catch {
      return { fileId, filename: '', mediaType: '' }
    }
  }

  // --- A subagent's own view (plan 005's engine, plan 007's semantics) -------

  /**
   * Queues a message back to a subagent's composer for that view to take. A
   * returned message and whatever that view already holds are one draft, the
   * returned one leading — the same rule the conversation's own returned draft
   * follows.
   */
  function returnSubagentDraft(agentId: string, submission: ComposerSubmission) {
    const id = String(agentId ?? '').trim()
    if (!id) return
    const current = subagentReturnedDraft.value[id]
    subagentReturnedDraft.value = {
      ...subagentReturnedDraft.value,
      [id]: current ? mergeSubmissions(current, submission) : submission,
    }
  }

  /** The composer of that subagent's view takes what was given back to it. */
  function takeSubagentReturnedDraft(agentId: string): ComposerSubmission | null {
    const id = String(agentId ?? '').trim()
    const draft = subagentReturnedDraft.value[id]
    if (!draft) return null
    const next = { ...subagentReturnedDraft.value }
    delete next[id]
    subagentReturnedDraft.value = next
    return draft
  }

  /**
   * Sends a message the user typed in a subagent's own view to that subagent.
   * It never touches the primary conversation's send path: the whole exchange
   * belongs to the subagent (rule 9). A refusal never loses the message: a
   * subagent that ended before it took the message (409 `subagent_not_running`)
   * gives it back to the conversation's composer with the code that says why —
   * an idle subagent takes no messages (plan 142) — and every other refusal
   * waits in that view's composer.
   */
  async function sendToSubagent(agentId: string, submission: ComposerSubmission): Promise<void> {
    const id = String(agentId ?? '').trim()
    if (!id) return
    const sid = String(sessionId.value ?? '').trim()
    if (!sid) {
      returnSubagentDraft(id, submission)
      return
    }
    const text = String(submission.text ?? '').trim()
    const attachmentIds = (submission.attachments ?? []).map((attachment) => attachment.fileId).filter(Boolean)
    const imagePaths = submission.mentionImages ?? []
    if (!text && attachmentIds.length === 0 && imagePaths.length === 0) return
    try {
      const resp = await forebrainApi.subagentInput(sid, id, {
        message: text,
        attachments: attachmentIds.length ? attachmentIds : undefined,
        mentionImages: imagePaths.length ? imagePaths : undefined,
      })
      applyPendingInputPreview(resp.preview, id)
    } catch (err) {
      if (subagentEndedRefusal(err)) {
        giveBack(submission, '', 'subagent_ended')
        return
      }
      returnSubagentDraft(id, submission)
    }
  }

  /** Pulls the newest message a subagent has queued back out for editing. */
  async function recallSubagentInput(agentId: string): Promise<ComposerSubmission | null> {
    const id = String(agentId ?? '').trim()
    const sid = String(sessionId.value ?? '').trim()
    if (!id || !sid) return null
    try {
      const resp = await forebrainApi.subagentQueuedInput(sid, id, { action: 'edit_last' })
      applyPendingInputPreview(resp.preview, id)
      if (!resp.accepted) return null
      return queuedSubmission(resp)
    } catch {
      return null
    }
  }

  /**
   * The stop button's first meaning in a subagent's tab — the terminal's
   * Ctrl+C: stop the step it is on and hold it for the user's next message.
   * The agent that dispatched it keeps waiting; the tab draws the pause when
   * the engine's subagent_paused event arrives.
   */
  async function pauseSubagent(agentId: string): Promise<boolean> {
    const id = String(agentId ?? '').trim()
    const sid = String(sessionId.value ?? '').trim()
    if (!id || !sid) return false
    try {
      const resp = await forebrainApi.subagentPause(sid, id)
      return Boolean(resp.paused)
    } catch {
      return false
    }
  }

  /** Esc's second meaning in a subagent's view: interrupt it to send now. */
  async function interruptSubagentToSend(agentId: string): Promise<boolean> {
    const id = String(agentId ?? '').trim()
    const sid = String(sessionId.value ?? '').trim()
    if (!id || !sid) return false
    try {
      const resp = await forebrainApi.subagentInterruptSend(sid, id)
      return Boolean(resp.interrupted)
    } catch {
      return false
    }
  }

  /** /context in a subagent's view, in the conversation's own report shape. */
  async function loadSubagentContext(agentId: string): Promise<SessionContextDebug | null> {
    const id = String(agentId ?? '').trim()
    const sid = String(sessionId.value ?? '').trim()
    if (!id || !sid) return null
    try {
      const data = await forebrainApi.subagentContext(sid, id)
      return data && Object.keys(data as object).length ? data : null
    } catch {
      return null
    }
  }

  /**
   * The gauge a subagent's view opens with: its own context window, measured on
   * the model it runs on. Its token_budget_updated events keep it current.
   */
  async function loadSubagentBudget(agentId: string): Promise<void> {
    const id = String(agentId ?? '').trim()
    const sid = String(sessionId.value ?? '').trim()
    if (!id || !sid) return
    try {
      const budget = await forebrainApi.subagentBudget(sid, id)
      if (budget) updateSubagent(id, (entry) => ({ ...entry, tokenBudget: budget }))
    } catch {
      // The view shows no gauge for a subagent whose budget cannot be read.
    }
  }

  function normalizeMode(v: unknown): SessionMode {
    const raw = String(v ?? '').trim().toLowerCase()
    if (raw === 'plan') return 'plan'
    return 'agent'
  }

  function isPlaceholderPlan(v: ExecutionPlan | null | undefined): boolean {
    if (!v || !Array.isArray(v.steps) || v.steps.length !== 1) return false
    const st = v.steps[0]
    const stepType = String(st.stepType ?? '').trim().toLowerCase()
    const desc = String(st.description ?? '').trim()
    return stepType === 'execute' && desc === 'Process user request and tool actions'
  }

  function shouldRenderPlan(v: ExecutionPlan | null | undefined): boolean {
    if (!v) return false
    if (mode.value === 'plan') return true
    return !isPlaceholderPlan(v)
  }

  function updateMessageById(id: string, updater: (message: ChatMessage) => ChatMessage) {
    messages.value = messages.value.map((message) => {
      if (message.id !== id) return message
      return updater(message)
    })
  }

  /**
   * insertImageRejectedNotice puts the "the provider refused your picture"
   * notice immediately before the answer the run is streaming, so the reader
   * meets it before the answer that cannot see the picture. The id is derived
   * from the event's own, which is fixed per run: a repeated report — the same
   * refusal met twice in one tool loop — is the same notice, not a second one.
   */
  function insertImageRejectedNotice(evt: ForebrainRunEvent, assistantMessageId: string, payload: Record<string, unknown>) {
    const id = `image-rejected:${String(evt.id ?? '').trim() || String(evt.runId ?? '').trim()}`
    if (messages.value.some((message) => message.id === id)) return
    const notice: ChatMessage = {
      id,
      role: 'notice',
      content: '',
      imageRefusal: {
        provider: String(payload.provider ?? '').trim(),
        model: String(payload.model ?? '').trim(),
        modelName: String(payload.modelName ?? '').trim() || undefined,
        catalogProvider: String(payload.catalogProvider ?? '').trim() || undefined,
        kind: 'rejected',
      },
    }
    const list = messages.value
    const at = list.findIndex((message) => message.id === assistantMessageId)
    messages.value = at < 0
      ? [...list, notice]
      : [...list.slice(0, at), notice, ...list.slice(at)]
  }

  /**
   * insertResponseNotice puts a plain one-line notice about the response
   * itself — the streaming-fallback warning — immediately before the answer
   * the run is streaming, the position insertImageRejectedNotice uses: the
   * reader meets it before the answer it explains. The id is derived from the
   * event's own, so a replayed or repeated report is the same notice, not a
   * second one.
   */
  function insertResponseNoticeMessage(id: string, text: string, assistantMessageId: string) {
    if (messages.value.some((message) => message.id === id)) return
    const notice: ChatMessage = { id, role: 'notice', content: text }
    const list = messages.value
    const at = list.findIndex((message) => message.id === assistantMessageId)
    messages.value = at < 0
      ? [...list, notice]
      : [...list.slice(0, at), notice, ...list.slice(at)]
  }

  /**
   * findGateAnchor names the message holding a card-less gate's anchor.
   */
  function findGateAnchor(stepId: string, actionId: string): string | null {
    for (const message of messages.value) {
      const holds = (message.blocks ?? []).some((block) => block.kind === 'gate' && (
        (stepId !== '' && block.stepId === stepId) || (actionId !== '' && block.actionId === actionId)
      ))
      if (holds && message.id) return message.id
    }
    return null
  }

  /**
   * ensureGateAnchor makes sure a card-less gate has its anchor and knows the
   * action asking about it. A gate first seen here — its call's own step
   * never arrived — is anchored at the end of the answer it belongs to,
   * which is where the call was made: the run is parked on it.
   */
  function ensureGateAnchor(hostId: string, stepId: string, actionId: string) {
    const owner = findGateAnchor(stepId, actionId)
    if (owner) {
      if (actionId) {
        updateMessageById(owner, (message) => ({
          ...message,
          blocks: (message.blocks ?? []).map((block) => (
            block.kind === 'gate' && ((stepId !== '' && block.stepId === stepId) || block.actionId === actionId)
              ? { ...block, actionId }
              : block
          )),
        }))
      }
      return
    }
    if (!hostId) return
    updateMessageById(hostId, (message) => ({
      ...message,
      blocks: [
        ...closeStreamedBlocks(message.blocks ?? [], ['assistant', 'thinking']),
        { kind: 'gate', id: gateAnchorId(stepId, actionId), stepId, ...(actionId ? { actionId } : {}) },
      ],
    }))
  }

  /**
   * placeBeforeGate puts a record of a card-less gate above its anchor,
   * wherever that anchor is. False when no anchor names the gate.
   */
  function placeBeforeGate(stepId: string, actionId: string, block: Extract<TimelineBlock, { id: string }>): boolean {
    const owner = findGateAnchor(stepId, actionId)
    if (!owner) return false
    updateMessageById(owner, (message) => ({
      ...message,
      blocks: placeBeforeGateAnchor(message.blocks ?? [], stepId, actionId, block) ?? message.blocks,
    }))
    return true
  }

  /**
   * upsertConversationApproval records a gate on the timeline, beside the call it
   * gated.
   *
   * The record names the call it holds, so when that call is already on screen
   * the line belongs next to it - directly above the card it answers, which is
   * where the terminal puts it. Only a gate whose call this client cannot place
   * (an event from a run with no transcript row of its own, or one that names no
   * call at all) falls back to the run's own projection.
   */
  function upsertConversationApproval(
    assistantMessageId: string,
    toolStepId: string,
    block: Extract<TimelineBlock, { kind: 'approval' }>,
  ) {
    const owner = toolStepId
      ? messages.value.find((message) => (message.blocks ?? []).some(
        (existing) => existing.kind === 'tool' && existing.step.stepId === toolStepId,
      ))
      : undefined
    if (!owner?.id) {
      updateMessageById(assistantMessageId, (message) => ({
        ...message,
        blocks: upsertApprovalBlock(message.blocks ?? [], block),
      }))
      return
    }
    updateMessageById(owner.id, (message) => ({
      ...message,
      blocks: upsertApprovalBlock(message.blocks ?? [], block),
    }))
  }

  function handleStepEvent(
    evt: {
      kind?: string
      stepId?: string
      description?: string
      data?: string | Record<string, unknown> | null
      durationSeconds?: number
      currentQuery?: string | null
      id?: string
    },
    assistantMessageId: string,
  ) {
    if (evt.kind !== 'tool_call_started' && evt.kind !== 'tool_call_completed') {
      return
    }
    const completed = evt.kind === 'tool_call_completed'
    const step = toolStepFromPayload(
      evt as unknown as Record<string, unknown>,
      completed,
      `${String(evt.description ?? 'tool')}-${evt.id ?? ''}`,
    )
    // The exit-plan gate's wait paints no card: its approval prompt is the
    // whole wait (stepHoldsNoCard). Its anchor still marks where the call was
    // made, so the gate's records land there. Every other call — a
    // present_files included, whose card is its head alone — keeps the block
    // path: the block is data, and the timeline decides what is drawn.
    if (isExitPlanGate(step.toolName) && stepHoldsNoCard(step)) {
      ensureGateAnchor(assistantMessageId, step.stepId, '')
      return
    }
    rememberSubagentCallStep(step)
    updateMessageById(assistantMessageId, (message) => ({
      ...message,
      // A call ends the response that preceded it - the runtime writes that
      // response as its own row - so the text before it stays its own block
      // instead of running into whatever is said afterwards.
      blocks: upsertToolBlock(
        closeStreamedBlocks(message.blocks ?? [], ['assistant', 'thinking']),
        step,
        evt.id,
      ),
    }))
  }

  function handleRunEvent(
    evt: ForebrainRunEvent,
    assistantMessageId: string,
    planBlocksAccumulator: PlanBlock[],
    state: RunProjectionState,
    // The send that opened this turn hears its run on its own request socket;
    // a page that only watches hears the same events on the session observer.
    // Only the former may claim the run as its own (see the turn_started case).
    sendOwned = false,
  ) {
	const eventID = String(evt.id ?? '').trim()
	if (eventID && appliedEventIDs.has(eventID)) return
	if (eventID) appliedEventIDs.add(eventID)
	if (Number.isFinite(evt.sequence) && Number(evt.sequence) > sessionEventCursor) {
	  sessionEventCursor = Number(evt.sequence)
	}
    const payload = evt.payload ?? {}
    if (evt.type === 'session_rate_updated') {
      // The engine's rounded output rate for the main agent (the session's own
      // runs, leaving out the subagent runs it dispatched). A payload
      // without a positive finite number is ignored: the last reading stands.
      const rate = Number(payload.outputTokensPerSecond)
      if (Number.isFinite(rate) && rate > 0) sessionOutputRate.value = rate
      return
    }
    // A run's output lands in its latest answer: the one opened after the
    // newest steer the run handed its model (see input_delivered), or the
    // answer the run started with.
    assistantMessageId = answerTarget(state, assistantMessageId)
    if (evt.type === 'approval_requested' || evt.type === 'approval_resolved') {
      // The global pending-action controls and the per-agent history card read
      // one durable action. Refresh on both edges so a decision made in another
      // tab removes stale buttons immediately in this one.
      pendingActionsVersion.value += 1
    }
    // A plan review changes what the parked exit-plan approval's card shows:
    // while it runs the card says so, and once it closes the card offers the
    // review with its choices again. Both facts live in these events.
    if (evt.type === 'plan_review_started' || evt.type === 'plan_reviewed') {
      pendingActionsVersion.value += 1
    }
    if (evt.type === 'image_rejected') {
      // The provider refused an image this turn carried and the request went on
      // with a text note in its place: the answer below cannot see the picture,
      // so the notice says so before it, where the reader meets it first. It is
      // not a transcript row — the conversation keeps its images, and /model
      // sends them again — so the event is its only record.
      insertImageRejectedNotice(evt, assistantMessageId, payload)
      return
    }
    // A subagent's spawn opens its transcript with the prompt it was given, and
    // its end closes it. Everything in between that carries its roster key is
    // routed there too, and never into the conversation.
    if (evt.type === 'subagent_spawned') {
      const agentId = String(payload.agentId ?? '').trim()
      const agentType = String(payload.agentType ?? '').trim()
      if (agentType === FOREBRAIN_GOAL_EVALUATOR_AGENT_TYPE) setGoalEvaluating(true)
      const task = String(payload.task ?? '').trim()
      const title = String(payload.title ?? '').trim()
	  const executionId = String(payload.executionId ?? evt.runId ?? evt.id ?? '').trim()
	  const promptId = executionId ? `prompt:${executionId}` : undefined
      // A user-driven execution's prompt is the user's own message, drawn as
      // such rather than as the dispatching agent's instruction.
      const fromUser = String(payload.origin ?? '').trim() === 'user'
      updateSubagent(agentId, (entry) => ({
        ...entry,
        agentType: agentType || entry.agentType,
        title: title || entry.title,
        task: entry.task || task,
        status: 'running',
        startedAt: evt.createdAt ?? entry.startedAt,
        // A new execution has not waited for its model yet; the wait that
        // closed the previous one belongs to that one's worked row.
        firstTokenMs: undefined,
        // The model is the engine's own resolution, read — not derived here.
        modelProvider: String(payload.modelProvider ?? '').trim() || undefined,
        model: String(payload.model ?? '').trim() || undefined,
        modelName: String(payload.modelName ?? '').trim() || undefined,
        catalogProvider: String(payload.catalogProvider ?? '').trim() || undefined,
        reasoningEffort: String(payload.reasoningEffort ?? '').trim() || undefined,
        executionStarts: executionId
          ? { ...(entry.executionStarts ?? {}), [executionId]: evt.createdAt ?? entry.startedAt ?? '' }
          : entry.executionStarts,
        // Every execution has its own prompt. The first dispatch opens the
        // transcript; continue appends after closing the previous stream.
        blocks: !task || entry.blocks.some((b) => (b.kind === 'prompt' || b.kind === 'user') && b.id === promptId)
          ? entry.blocks
          : [...closeStreamedBlocks(entry.blocks, ['assistant', 'thinking'], evt.createdAt), fromUser
              ? { kind: 'user' as const, id: promptId, text: task }
              : { kind: 'prompt' as const, id: promptId, text: task }],
      }))
      // The conversation's account of the subagent is its task row on the
      // dispatching call's card — bound here, settled by its end.
      bindSubagentSpawn(evt, payload as Record<string, unknown>, assistantMessageId)
      // A send owns its run's children too: a spawned child's fragments come
      // under its own run id, and the observer's copy of them would append the
      // child's words a second time at flush exactly as the parent's did.
      if (sendOwnedRunIds.has(String(payload.parentRunId ?? '').trim())) {
        sendOwnedRunIds.add(String(evt.runId ?? '').trim())
      }
      return
    }
    if (evt.type === 'subagent_ended') {
      const agentId = String(payload.agentId ?? '').trim()
      const agentType = String(payload.agentType ?? '').trim()
      if (agentType === FOREBRAIN_GOAL_EVALUATOR_AGENT_TYPE) setGoalEvaluating(false)
      const status = String(payload.status ?? '').trim()
      const errText = String(payload.error ?? '').trim()
	  const normalizedStatus = status.toLowerCase()
	  const transcriptStatus: SubagentTranscript['status'] = normalizedStatus === 'cancelled'
	    ? 'cancelled'
	    : normalizedStatus === 'interrupted'
	      ? 'interrupted'
	      : Boolean(errText) || normalizedStatus === 'failed'
	        ? 'failed'
	        : 'done'
	  const output = String(payload.output ?? '').trim()
	  const executionId = String(payload.executionId ?? evt.runId ?? evt.id ?? '').trim()
	  const promptId = executionId ? `prompt:${executionId}` : undefined
	  // This execution's end: the reaper stamps it, and an ordinary end is the
	  // event's own arrival.
	  const finishedAtMsRaw = Number(payload.finishedAtMs)
	  const finishedAtMs = Number.isFinite(finishedAtMsRaw) && finishedAtMsRaw > 0
		? finishedAtMsRaw
		: eventTimestamp(evt.createdAt)
      // On a reload, what this execution's rows still hold is drawn here,
      // ahead of the end's own blocks.
      const restBody = replayWorkerBodies.get(replayEventKey(evt))
      if (restBody) drawWorkerRest(agentId, restBody)
      updateSubagent(agentId, (entry) => ({
        ...entry,
        agentType: agentType || entry.agentType,
	    status: transcriptStatus,
        finishedAt: evt.createdAt ?? entry.finishedAt,
        // The run is over, so its status line's retry — if the network was
        // still down when it ended — leaves with it.
        retry: undefined,
        // The run is over, so nothing more will be appended to the text it was
        // streaming.
	    blocks: (() => {
		  // Nothing the execution started is still running or waiting on an
		  // approval: a card that never got its completion — a call stopped
		  // while it waited for one — settles the way a stopped turn's do
		  // (cancelPendingToolBlocks), not left pending for good.
		  let blocks = cancelPendingToolBlocks(closeStreamedBlocks(entry.blocks, ['assistant', 'thinking'], evt.createdAt))
		  let promptIndex = -1
		  if (promptId) {
			for (let i = blocks.length - 1; i >= 0; i--) {
			  const block = blocks[i]
			  if (block?.kind === 'prompt' && block.id === promptId) {
				promptIndex = i
				break
			  }
			}
		  }
		  const currentBlocks = promptIndex >= 0 ? blocks.slice(promptIndex + 1) : blocks
		  if (output && !currentBlocks.some((block) => block.kind === 'assistant')) {
			blocks = [...blocks, { kind: 'assistant' as const, id: executionId ? `final:${executionId}` : undefined, text: output, open: false }]
		  }
		  // How this execution ended is said here, where it ended, and only
		  // here: the stop's own quiet line, or the failure's red account. A
		  // second copy at the end of the tab said the same thing twice — and
		  // outlived the message that resumed the subagent, because nothing
		  // cleared it on a continuation.
		  const stopped = transcriptStatus === 'cancelled' || transcriptStatus === 'interrupted'
		  if (stopped && !blocks.some((block) => block.kind === 'stopped' && block.id === `stopped:${executionId}`)) {
			blocks = [...blocks, {
			  kind: 'stopped' as const,
			  id: `stopped:${executionId}`,
			  status: transcriptStatus,
			  ...(transcriptStatus === 'interrupted' && errText ? { reason: errText } : {}),
			}]
		  }
		  if (!stopped && errText && !blocks.some((block) => block.kind === 'error' && block.id === `error:${executionId}`)) {
			blocks = [...blocks, { kind: 'error' as const, id: executionId ? `error:${executionId}` : undefined, text: errText }]
		  }
		  // Every execution closes with its own worked line — how long this
		  // one ran, from its own spawn to this end, and the checklist state
		  // it ended with. A redelivered end is one delivery too many, not a
		  // second execution. The engine's first-token wait for this execution
		  // rides the payload, the durable copy a reload reads.
		  const startRaw = executionId ? entry.executionStarts?.[executionId] : undefined
		  const startedAtMs = startRaw ? Date.parse(startRaw) : NaN
		  const firstTokenMsRaw = Number(payload.firstTokenMs)
		  const executionFirstTokenMs = Number.isFinite(firstTokenMsRaw) && firstTokenMsRaw > 0 ? firstTokenMsRaw : undefined
		  if (executionId && Number.isFinite(startedAtMs) &&
		      !blocks.some((block) => block.kind === 'worked' && block.id === `worked:${executionId}`)) {
			blocks = [...blocks, {
			  kind: 'worked' as const,
			  id: `worked:${executionId}`,
			  durationMs: Math.max(0, finishedAtMs - startedAtMs),
			  finishedAt: new Date(finishedAtMs).toISOString(),
			  ...(executionFirstTokenMs != null ? { firstTokenMs: executionFirstTokenMs } : {}),
			  ...(entry.plan && entry.plan.total > 0 ? { plan: entry.plan } : {}),
			}]
		  }
		  return blocks
	    })(),
      }))
      // The card task this execution was bound to takes its outcome and its
      // stop time; the query rows that reported it end with it.
      settleSubagentEnd(evt, payload as Record<string, unknown>, assistantMessageId)
      return
    }
    const subagentID = subagentIdFromPayload(payload as Record<string, unknown>)
    if (subagentID && routeSubagentEvent(subagentID, evt, payload as Record<string, unknown>)) {
      return
    }
    // A plan review requested from the exit-plan approval is itself the
    // dispatch: one card, one reviewer task, no subject in its header (D13).
    if (evt.type === 'plan_review_started') {
      const reviewId = String(payload.reviewId ?? '').trim()
      if (!reviewId) return
      const step = {
        stepId: reviewId,
        toolName: '',
        status: 'running',
        subagentCall: {
          verb: 'review',
          tasks: [{ index: 0, title: 'Plan review', agentType: 'plan-reviewer', status: 'waiting' }],
        },
      }
      const blockId = `plan-review:${reviewId}`
      const actionId = String(payload.actionId ?? '').trim()
      const drawn = messages.value.some((message) => (message.blocks ?? []).some((b) => b.kind === 'subagent' && b.id === blockId))
      // A review asked from the exit-plan gate belongs to that gate's
      // exchange: right after the line that asked for it, where the
      // terminal draws it. A review whose gate this client never saw keeps
      // its place at the end of the answer.
      if (drawn || !actionId || !placeBeforeGate('', actionId, { kind: 'subagent', id: blockId, stepId: reviewId, step })) {
        upsertSubagentExecutionBlock(evt, blockId, step, assistantMessageId)
      }
      // The reviewer's spawned event names the review as its parent tool
      // call, which is how it finds this card.
      subagentCallStepIds.add(reviewId)
      return
    }
    if (evt.type === 'plan_reviewed') {
      const reviewId = String(payload.reviewId ?? '').trim()
      const outcome = String(payload.outcome ?? '').trim().toLowerCase()
      // A failed review's card carries the engine's own sentence.
      const errText = String(payload.error ?? '').trim()
      const finishedAtMs = eventTimestamp(evt.createdAt)
      const durationMs = Number(payload.durationMs)
      // The review's call-level outcome, written back onto the card's own
      // step so its header phase follows it.
      const patchReviewStep = (patch: Partial<SubagentToolStep>) => {
        for (const message of messages.value) {
          const holds = (message.blocks ?? []).some((b) => b.kind === 'subagent' && b.stepId === reviewId)
          if (!holds || !message.id) continue
          updateMessageById(message.id, (m) => ({
            ...m,
            blocks: (m.blocks ?? []).map((b) => (
              b.kind === 'subagent' && b.stepId === reviewId
                ? { ...b, step: { ...b.step, ...patch } }
                : b
            )),
          }))
          return
        }
      }
      const tasks = subagentCallTasks.get(reviewId)
      const task = tasks?.get(0)
      const taskTerminal = Boolean(task && subagentTaskTerminal(String(task.status ?? '')))
      if (outcome === 'stopped') {
        // A review stopped before its reviewer started was canceled as a
        // call; once one ran, its own ended event settles the task.
        if (!taskTerminal) {
          const next = new Map(tasks ?? [])
          next.set(0, { ...(task ?? { agentId: '' }), status: 'cancelled', finishedAtMs: task?.finishedAtMs ?? finishedAtMs })
          subagentCallTasks.set(reviewId, next)
          patchReviewStep({ status: 'canceled' })
          syncSubagentClock()
        }
        return
      }
      if (outcome === 'failed' || outcome === 'timed_out') {
        if (!taskTerminal) {
          // The reviewer never started: the request itself failed.
          const next = new Map(tasks ?? [])
          next.set(0, {
            ...(task ?? { agentId: '' }),
            agentId: task?.agentId ?? '',
            status: 'failed',
            error: errText || task?.error,
            startedAtMs: task?.startedAtMs,
            finishedAtMs: task?.finishedAtMs ?? (
              Number.isFinite(durationMs) && durationMs > 0 ? finishedAtMs - durationMs : finishedAtMs
            ),
          })
          subagentCallTasks.set(reviewId, next)
          patchReviewStep({ status: 'failed', error: errText || undefined })
          syncSubagentClock()
          return
        }
        // The reviewer ran and ended; this only adds why no review came.
        if (errText && tasks && task) {
          tasks.set(0, { ...task, error: errText })
          subagentCallTasks.set(reviewId, tasks)
        }
        return
      }
      // done: the reviewer's own ended event settles the task; this closes
      // the card's call.
      patchReviewStep({ status: 'completed' })
      return
    }
    switch (evt.type) {
      case 'turn_started':
        setError(null)
        // A new turn supersedes the idle ghost (plan 344): clear it so a throttled
        // engine that generates nothing this turn cannot leave a stale prediction
        // showing once the run ends.
        suggestion.value = null
        activeRunId = String(evt.runId ?? '').trim() || null
        if (activeRunId) void flushHeldIntoRun(activeRunId)
		if (activeRunId) {
		  eventProjectionByRun.set(activeRunId, { assistantMessageId, planBlocks: planBlocksAccumulator, state })
		  // A resumed request socket never hears the legacy run_started op, so
		  // on that socket this event is the only place its run's ownership is
		  // claimed. Everywhere else the same event is a page watching someone
		  // else's turn — the task run page, a second tab, a conversation the
		  // terminal is driving — and claiming it there would drop every fragment
		  // the observer brings (fragmentSuppressedBySend), freezing the answer at
		  // whatever snapshot the binding pushed.
		  if (sendOwned) sendOwnedRunIds.add(activeRunId)
		}
        contextSignals.value = { ...contextSignals.value, activeRunId: activeRunId ?? undefined }
        state.runStartedAt = evt.createdAt
        updateMessageById(assistantMessageId, (message) => ({
          ...message,
		  runId: activeRunId ?? message.runId,
          ...(evt.createdAt ? { runStartedAt: evt.createdAt } : {}),
        }))
        return
      case 'mode_changed': {
        const data = payload.mode && typeof payload.mode === 'object' ? payload.mode as Record<string, unknown> : payload
        mode.value = normalizeMode(data.mode)
        modePhase.value = String(data.phase ?? '').trim()
        return
      }
      case 'tool_call_started':
        handleStepEvent({
          ...(payload as Record<string, unknown>),
          kind: String(payload.kind ?? 'tool_call_started'),
          id: evt.id,
        }, assistantMessageId)
        if (String(payload.toolName ?? '').trim().toLowerCase() === 'shell') {
          updateRuntimeKind('working')
          runtimeStatus.value = { ...runtimeStatus.value, toolName: 'shell' }
        }
        return
      case 'tool_call_completed':
        handleStepEvent({
          ...(payload as Record<string, unknown>),
          kind: String(payload.kind ?? 'tool_call_completed'),
          id: evt.id,
        }, assistantMessageId)
        if (String(payload.toolName ?? '').trim().toLowerCase() === 'shell') {
          updateRuntimeKind('working')
          runtimeStatus.value = { ...runtimeStatus.value, toolName: undefined }
        }
        return
      case 'turn_diff_updated': {
        const turnDiffs = parseTurnDiffPayload(payload)
        if (turnDiffs.length === 0) return
        updateMessageById(assistantMessageId, (message) => ({
          ...message,
          turnDiffs: [...(message.turnDiffs ?? []), ...turnDiffs],
        }))
        return
      }
      case 'tool_output_delta': {
        // A running call streams its output as it happens (owner 2026-10-25):
        // the fragment is never stored — the completed step carries the whole
        // body — so it only ever appends to the live card, whose shell body
        // reads the tail of it until the completion's own facts arrive. The
        // call's card may sit on an earlier answer than the one now streaming
        // (a steer opened a new one), so the message that holds the step is
        // the one updated.
        const stepId = String(payload.stepId ?? '').trim()
        const text = String(payload.text ?? '')
        if (!stepId || !text) return
        const owner = messages.value.find((message) => (message.blocks ?? []).some(
          (block) => block.kind === 'tool' && block.step.stepId === stepId,
        ))
        if (!owner?.id) return
        updateMessageById(owner.id, (message) => ({
          ...message,
          blocks: (message.blocks ?? []).map((block) => (
            block.kind === 'tool' && block.step.stepId === stepId
              ? { ...block, step: { ...block.step, output: `${block.step.output ?? ''}${text}` } }
              : block
          )),
        }))
        return
      }
      case 'input_delivered': {
        // A steer the run handed its model is the user's own message, drawn
        // where the model received it: the answer so far closes, the message
        // follows it, and what the run says next opens a new answer after it —
        // the shape a reload draws from the transcript, and the place the
        // terminal draws it live.
        const delivered: ReleasedInput = {
          text: String(payload.text ?? ''),
          attachments: stringList(payload.attachments),
          mentionImages: stringList(payload.mentionImages),
        }
        if (!delivered.text.trim() && delivered.attachments.length === 0 && delivered.mentionImages.length === 0) return
        const seed = eventID || `${Date.now()}`
        const userId = `user-delivered-${seed}`
        const nextAnswerId = `assistant-delivered-${seed}`
        const runId = String(evt.runId ?? '').trim() || undefined
        // A peer message handed to the running turn is that session's letter,
        // not the person's own words: the delivery carries the sender and the
        // identity block so the card reads the same as a reloaded one
        // (plan 200 §3).
        const origin = String(payload.origin ?? '').trim()
        const peerFromName = String(payload.fromName ?? payload.from_name ?? '').trim()
        const peerMark = String(payload.peerMark ?? payload.peer_mark ?? '').trim()
        const peerTone = Number(payload.peerTone ?? payload.peer_tone ?? 0) || 0
        // The words inside a peer envelope: text stays the envelope the model
        // read, and the card draws this instead of it (plan 246 §3.4). The page
        // never parses an envelope — the engine reads it once, for both surfaces.
        const peerBody = String(payload.peerBody ?? payload.peer_body ?? '').trim()
        // A delivery note's rows travel with the delivery, so a running page
        // draws the card a reloaded page reads from the transcript instead of
        // an empty one (plan 420).
        const peerReceipts = peerReceiptList(payload.peerReceipts ?? payload.peer_receipts)
        // A background process's exit note handed to the running turn (plans
        // 518/519): the engine read the body and exit facts out of the note,
        // so the card the page inserts reads like a reloaded one and never
        // shows the model-facing reminder.
        const processExitBody = String(payload.processExitBody ?? payload.process_exit_body ?? '').trim()
        const rawProcessFailed = payload.processExitFailed ?? payload.process_exit_failed
        const processExitFailed = rawProcessFailed === undefined ? undefined : rawProcessFailed === true
        const processExitCode = optionalNumber(payload.processExitCode ?? payload.process_exit_code)
        const processExitSignal = optionalNumber(payload.processExitSignal ?? payload.process_exit_signal)
        // A peer letter, delivery note or process exit note delivered into a
        // running turn continues that turn; one delivered to an idle
        // conversation opens a new implicit turn of its own (plan 563). The
        // run's ownership is read off the answer the page is already holding
        // for it — before its first token, too — or off the run this page's
        // own send claimed.
        const activityRow = isActivityUserOrigin(origin)
        const continuesTurn = activityRow && continuesLiveActivityTurn(
          messages.value,
          runId ?? '',
          sendOwnedRunIds.has(runId ?? ''),
        )
        const inserted: ChatMessage[] = [
          {
            id: userId,
            role: 'user',
            content: delivered.text,
            runId,
            ...(activityRow ? { beginsConversationTurn: !continuesTurn } : {}),
            ...(origin ? { origin } : {}),
            ...(peerFromName ? { peerFromName } : {}),
            ...(peerBody ? { peerBody } : {}),
            ...(peerMark ? { peerMark } : {}),
            ...(peerFromName ? { peerTone } : {}),
            ...(peerReceipts.length ? { peerReceipts } : {}),
            ...(processExitBody ? { processExitBody } : {}),
            ...(processExitFailed !== undefined ? { processExitFailed } : {}),
            ...(processExitCode !== undefined ? { processExitCode } : {}),
            ...(processExitSignal !== undefined ? { processExitSignal } : {}),
          },
          { id: nextAnswerId, role: 'assistant', content: NOTHING_SAID_YET, runId },
        ]
        const index = messages.value.findIndex((message) => message.id === assistantMessageId)
        if (index >= 0) {
          const closing = messages.value[index]!
          const blocks = closeStreamedBlocks(closing.blocks ?? [], ['assistant', 'thinking'], evt.createdAt)
          messages.value = [
            ...messages.value.slice(0, index),
            { ...closing, blocks, content: spokenText(blocks) },
            ...inserted,
            ...messages.value.slice(index + 1),
          ]
        } else {
          messages.value = [...messages.value, ...inserted]
        }
        state.answerMessageId = nextAnswerId
        // The answer text the run accumulates is the new answer's alone now.
        state.fullAnswer = ''
        answer.value = ''
        if (delivered.attachments.length || delivered.mentionImages.length) {
          // What it attached is described by name once the gateway answers.
          void releasedSubmission(delivered).then((submission) => {
            const attachments = messageAttachments(submission)
            updateMessageById(userId, (message) => ({
              ...message,
              content: message.content.trim() ? message.content : attachedOnlyText(attachments),
              attachments,
            }))
          })
        }
        return
      }
      case 'pending_input_updated':
        applyPendingInputPreview(payload)
        return
      case 'goal_started':
      case 'goal_round_started':
      case 'goal_completed': {
        const goal = parseGoalEvent(evt.type, payload as Record<string, unknown>)
        if (!goal) return
        updateMessageById(assistantMessageId, (message) => ({
          ...message,
          blocks: appendGoalLine(message.blocks ?? [], goal, evt.createdAt),
        }))
        if (runtimeStatus.value.kind !== 'idle') {
          runtimeStatus.value = {
            ...runtimeStatus.value,
            goalRound: goal.phase === 'completed' ? undefined : goal.round ?? 1,
            goalEvaluating: false,
          }
        }
        return
      }
      case 'queued_input_released': {
        // The run has ended and handed back every message it never took; the
        // queue it previewed went with it. The engine already decided what
        // follows the run: the messages in next run as the following turn,
        // the ones in inputs return to the composer — this page only obeys.
        serverPendingInput.value = emptyPendingInputPreview()
        const giveBackReleased = (inputs: ReleasedInput[]) => {
          if (!inputs.length) return
          void Promise.all(inputs.map(releasedSubmission)).then((submissions) => submissions.forEach((submission) => giveBack(submission)))
        }
        if (state.awaitingRelease) {
          state.released = [...(state.released ?? []), ...releasedNextInputs(payload)]
          giveBackReleased(releasedInputs(payload))
        } else if (state.sentHere) {
          // The send that started the run has already ended, so there is no
          // next turn of its own to put anything in: all of it goes back to
          // the composer.
          giveBackReleased(releasedInputs(payload))
          giveBackReleased(releasedNextInputs(payload))
        }
        return
      }
      case 'context_compacting':
      case 'context_compact_progress':
      case 'context_compacted':
      case 'context_compact_failed': {
        const update = parseCompactionEvent(evt.type, payload as Record<string, unknown>)
        if (!update) return
        updateMessageById(compactionHostId(update.compactionId) ?? assistantMessageId, (message) => ({
          ...message,
          blocks: applyCompactionUpdate(message.blocks ?? [], update, evt.createdAt),
        }))
        if (evt.type === 'context_compacted') {
          contextSignals.value = {
            ...contextSignals.value,
            compactVersion: contextSignals.value.compactVersion + 1,
          }
        }
        return
      }
      case 'token_budget_updated':
        updateMessageById(assistantMessageId, (message) => applyAssistantRunEventMetadata(message, evt))
        contextSignals.value = {
          ...contextSignals.value,
          budgetVersion: contextSignals.value.budgetVersion + 1,
        }
        return
      case 'plan_updated':
        {
          const planUpdate = parsePlanUpdatePayload(payload)
          if (planUpdate) {
            applyPlanRuntimeStatus(planUpdate)
            updateMessageById(assistantMessageId, (message) => applyPlanUpdateToMessage(message, planUpdate))
          } else {
            updateMessageById(assistantMessageId, (message) => applyAssistantRunEventMetadata(message, evt))
          }
        }
        return
      case 'assistant_delta': {
        const txt = String(payload.text ?? '')
        state.fullAnswer += txt
        answer.value = state.fullAnswer
        updateMessageById(assistantMessageId, (message) => withSpokenDelta(message, txt, evt.id, evt.createdAt))
        return
      }
      case 'reasoning_delta': {
        const txt = cleanReasoningText(String(payload.text ?? ''))
        if (!txt) return
        updateMessageById(assistantMessageId, (message) => ({
          ...message,
          // Thinking after text closes the text block, the way text closes
          // the thinking block: a block of one kind ends when a block of the
          // other starts, in either direction.
          blocks: appendStreamedText(
            closeStreamedBlocks(message.blocks ?? [], ['assistant'], evt.createdAt),
            'thinking',
            txt,
            evt.id,
            evt.createdAt,
          ),
        }))
        return
      }
      case 'assistant_done':
        updateMessageById(assistantMessageId, (message) => ({
          ...message,
          blocks: closeStreamedBlocks(message.blocks ?? [], ['assistant'], evt.createdAt),
        }))
        return
      case 'reasoning_done':
        updateMessageById(assistantMessageId, (message) => ({
          ...message,
          blocks: closeStreamedBlocks(message.blocks ?? [], ['thinking'], evt.createdAt),
        }))
        return
      case 'transport_retry': {
        // The attempt that was streaming died on the network: its buffered
        // text goes — the retry re-streams from the first token, and a
        // cleared notice (the retry's end) carries the final dead attempt's
        // withdraw when the cap ran out. A resend that withdraws finished
        // thinking drops those blocks too. The retry itself never enters the
        // conversation: the status line above the composer becomes it, and
        // the cleared notice hands that line back. Only the dead tail leaves
        // the composer's answer — words from earlier rounds of this same
        // turn stay.
        const current = messages.value.find((message) => message.id === assistantMessageId)
        const before = current?.blocks ?? []
        const attemptOutput = payload.dropAttemptOutput === true
        const after = dropDeadAttemptBlocks(before, payload.dropFinishedThinking === true, attemptOutput)
        if (attemptOutput) {
          // The whole dead attempt leaves, finished text blocks included:
          // strip their deltas from fullAnswer from the tail inward.
          const kept = new Set(after)
          for (let i = before.length - 1; i >= 0; i--) {
            const block = before[i]!
            if (kept.has(block)) continue
            if (block.kind === 'assistant' && block.text && state.fullAnswer.endsWith(block.text)) {
              state.fullAnswer = state.fullAnswer.slice(0, -block.text.length)
            }
          }
        } else {
          const dead = before.find((block) => block.kind === 'assistant' && block.open)
          if (dead && dead.kind === 'assistant' && dead.text && state.fullAnswer.endsWith(dead.text)) {
            state.fullAnswer = state.fullAnswer.slice(0, -dead.text.length)
          }
        }
        answer.value = state.fullAnswer
        updateMessageById(assistantMessageId, (message) => ({
          ...message,
          blocks: after,
        }))
        runtimeStatus.value = payload.cleared
          ? { ...runtimeStatus.value, retry: undefined }
          : { ...runtimeStatus.value, retry: transportRetryStatusOf(payload) }
        return
      }
      case 'response_notice': {
        const kind = String(payload.kind ?? '')
        const text = String(payload.text ?? '')
        if (!text) return
        if (kind === 'incomplete') {
          // The answer this message holds stops where the stream did: the
          // sentence naming that is part of the message, appended to it.
          updateMessageById(assistantMessageId, (message) => ({
            ...message,
            blocks: [...(message.blocks ?? []), { kind: 'error' as const, id: evt.id ?? '', text }],
          }))
          return
        }
        if (kind === 'streaming_fallback' || kind === 'reasoning_unreadable') {
          // A line about the response that stands on its own: a stream
          // retried without streaming, or a conversation whose earlier
          // reasoning cannot be handed to the model just switched to.
          insertResponseNoticeMessage('response-notice:' + (evt.id ?? ''), text, assistantMessageId)
        }
        return
      }
      case 'turn_completed': {
        state.completedNormally = true
        state.completedRunId = String(evt.runId ?? activeRunId ?? '').trim() || state.completedRunId || null
        const finalText = String(payload.text ?? '')
        if (finalText && finalText.length >= state.fullAnswer.length) {
          state.fullAnswer = finalText
        }
        if (payload.pendingInput) {
          applyPendingInputPreview(payload.pendingInput)
        }
        updateMessageById(assistantMessageId, (message) => ({
          ...withSettledTurnText(message, finalText, evt.createdAt),
          ...runEndPatch(evt.createdAt, payload.elapsedMs, state.runStartedAt, planProgressOfPayload(payload), artifactsOfRunEnd(payload), true),
        }))
        runtimeStatus.value = { ...runtimeStatus.value, toolName: undefined, retry: undefined }
        isStreaming.value = false
        return
      }
      case 'turn_error': {
        state.completedNormally = false
        const msg = String(payload.error ?? payload.message ?? 'Request failed')
        updateMessageById(assistantMessageId, (message) => ({
          ...withRunError(message, evt.runId, msg, parseProviderErrorDetail(payload.detail), evt.createdAt),
          ...runEndPatch(evt.createdAt, payload.elapsedMs, state.runStartedAt, planProgressOfPayload(payload), artifactsOfRunEnd(payload), false),
        }))
        runtimeStatus.value = { ...runtimeStatus.value, toolName: undefined, retry: undefined }
        isStreaming.value = false
        return
      }
      case 'approval_requested': {
        // A gate on one of the conversation's own calls. The card is the call,
        // so this registers that the call is waiting - and it is the record that
        // survives a reload, which is what makes a canceled gate visible here at
        // all.
        const actionId = String(payload.actionId ?? '').trim()
        if (!actionId) return
        // The exit-plan gate holds no card and its pending record draws
        // nothing: the wait is its anchor, which learns the action asking.
        if (isExitPlanGate(String(payload.actionKind ?? ''))) {
          ensureGateAnchor(assistantMessageId, String(payload.toolStepId ?? '').trim(), actionId)
          return
        }
        upsertConversationApproval(assistantMessageId, String(payload.toolStepId ?? '').trim(), {
          kind: 'approval',
          id: `approval-${actionId}`,
          actionId,
          actionKind: String(payload.actionKind ?? '').trim(),
          status: 'pending',
          message: String(payload.message ?? '').trim() || undefined,
          toolStepId: String(payload.toolStepId ?? '').trim() || undefined,
        })
        return
      }
      case 'approval_resolved': {
        // The decision, with the one line the surface printed for it. Rendering
        // that line rather than rebuilding it keeps the web and the terminal
        // word-for-word identical, including wording only the surface knows.
        // A delivered review printed nothing for the user, so its record
        // carries no line and the card closes silently - the delivery was
        // never something to read.
        const actionId = String(payload.actionId ?? '').trim()
        if (!actionId) return
        const confirmationRaw = String(payload.confirmation ?? '').trim()
        // Each decision on the exit-plan gate is its own line, exactly as the
        // terminal printed it — a review asked for and the approval that came
        // after are two lines, and a later decision never takes an earlier
        // line away. A decision that printed nothing draws nothing.
        if (isExitPlanGate(String(payload.actionKind ?? ''))) {
          const toolStepId = String(payload.toolStepId ?? '').trim()
          ensureGateAnchor(assistantMessageId, toolStepId, actionId)
          const decision = normalizeApprovalDecision(String(payload.decision ?? payload.status ?? 'resolved').trim())
          if (confirmationRaw) {
            placeBeforeGate(toolStepId, actionId, {
              kind: 'approval',
              id: String(evt.id ?? '').trim() || `approval-${actionId}-${decision}`,
              actionId,
              actionKind: String(payload.actionKind ?? '').trim(),
              status: decision,
              confirmation: confirmationRaw,
              message: String(payload.reason ?? '').trim() || undefined,
              toolStepId: toolStepId || undefined,
            })
          }
          return
        }
        upsertConversationApproval(assistantMessageId, String(payload.toolStepId ?? '').trim(), {
          kind: 'approval',
          id: `approval-${actionId}`,
          actionId,
          actionKind: String(payload.actionKind ?? '').trim(),
          status: normalizeApprovalDecision(String(payload.decision ?? payload.status ?? 'resolved').trim()),
          confirmation: confirmationRaw || undefined,
          message: String(payload.reason ?? '').trim() || undefined,
          toolStepId: String(payload.toolStepId ?? '').trim() || undefined,
        })
        return
      }
      case 'turn_cancelled': {
        state.completedNormally = false
        state.completedRunId = String(evt.runId ?? activeRunId ?? '').trim() || state.completedRunId || null
        updateMessageById(assistantMessageId, (message) => ({
          ...withCancelledTurn(message, evt.createdAt),
          ...runEndPatch(evt.createdAt, payload.elapsedMs, state.runStartedAt, planProgressOfPayload(payload), artifactsOfRunEnd(payload), false),
        }))
        runtimeStatus.value = { ...runtimeStatus.value, toolName: undefined, retry: undefined }
        isStreaming.value = false
        return
      }
    }
  }

  /**
   * Sends a message. A message that never becomes a turn — withdrawn before
   * it began, or not taken by a run that had just ended — goes back to the
   * composer through the returned draft, never lost.
   */
  /**
   * Answers the picker on a notice: the notice keeps what was picked, and the
   * pick goes back to the command that offered it.
   */
  async function choose(noticeId: string, choice: SlashChoice): Promise<void> {
    updateMessageById(noticeId, (message) => ({ ...message, picked: choice.value }))
    if (choice.command === 'skills') {
      // A skill picked from the list runs as its own command does, and the
      // conversation shows it was asked for.
      await send(`/${choice.value}`)
      return
    }
    await send(`/${choice.command}`, { choice })
  }

  /**
   * cancelAutoContinue stops the continuation the view is waiting to run — the
   * conversation's own with no agentId, a subagent's with its roster key. The
   * notice goes at once; the runtime's own cancellation event follows on every
   * page watching the session.
   */
  function cancelAutoContinue(agentId = ''): boolean {
    const key = String(agentId ?? '').trim()
    if (key) {
      if (!subagentAutoContinue.value[key]) return false
      setAutoContinueFor(key, null)
      const sid = String(sessionId.value ?? '').trim()
      if (sid) void forebrainApi.cancelAutoContinue(sid, key).catch(() => { /* the wait may already have ended */ })
      return true
    }
    if (!autoContinue.value) return false
    autoContinue.value = null
    const sid = String(sessionId.value ?? '').trim()
    if (sid) void forebrainApi.cancelAutoContinue(sid).catch(() => { /* the wait may already have ended */ })
    return true
  }

  /**
   * usePaidTier answers the offer with the paid rate: the runtime records the
   * choice and resends the refused turn. The offer clears at once; the resend is
   * the runtime's own turn and arrives through the stream like any other.
   */
  function usePaidTier(): boolean {
    if (!paidTierOffer.value) return false
    paidTierOffer.value = null
    const sid = String(sessionId.value ?? '').trim()
    if (sid) void forebrainApi.paidTierOffer(sid, 'use').catch(() => { /* the offer may have expired */ })
    return true
  }

  /** dismissPaidTierOffer drops the offer without spending the paid rate. */
  function dismissPaidTierOffer(): boolean {
    if (!paidTierOffer.value) return false
    paidTierOffer.value = null
    const sid = String(sessionId.value ?? '').trim()
    if (sid) void forebrainApi.paidTierOffer(sid, 'dismiss').catch(() => { /* the offer may have expired */ })
    return true
  }

  /**
   * acceptSuggestion records the reader taking the ghost into the draft (Tab /
   * Right / End): the ghost clears at once and the engine drops the unused-offer
   * backoff, so every-turn generation resumes — the terminal's accept path (plan
   * 344). The draft itself is filled by the composer before this is called.
   */
  function acceptSuggestion(): boolean {
    if (!suggestion.value) return false
    suggestion.value = null
    const sid = String(sessionId.value ?? '').trim()
    if (sid) void forebrainApi.promptSuggestion(sid, 'accept').catch(() => { /* the offer may already have ended */ })
    return true
  }

  /** dismissSuggestion drops the ghost because the reader started typing their
   *  own message; generation stays off until the next turn boundary. */
  function dismissSuggestion(): boolean {
    if (!suggestion.value) return false
    suggestion.value = null
    const sid = String(sessionId.value ?? '').trim()
    if (sid) void forebrainApi.promptSuggestion(sid, 'dismiss').catch(() => { /* the offer may already have ended */ })
    return true
  }

  /** autoContinueForView is the wait to show in one view: "" the conversation's. */
  function autoContinueForView(view: string): AutoContinueState | null {
    const key = String(view ?? '').trim()
    if (!key) return autoContinue.value
    return subagentAutoContinue.value[key] ?? null
  }

  // A history snapshot that began before a local send into the same session
  // must not apply after it, or its pre-send (empty) view erases the turn.
  // Each session remembers the epoch of its latest send; a snapshot taken at
  // epoch N is stale for that session only when a send came after it (> N) —
  // a send before the snapshot is already in what the snapshot reads.
  const lastSendEpochBySession = new Map<string, number>()
  let sendEpoch = 0

  // Mode switching is its own gateway op, not a slash command: the web chat
  // reaches plan/agent mode through the "+" sheet's plan switch, which sends
  // switch_mode and reads the mode_changed reply. A short-lived socket carries
  // the one op so a mode change never starts a run or disturbs the observer's
  // event stream.
  async function switchMode(next: SessionMode, options?: { sessionId?: string }): Promise<void> {
    const sid = String(options?.sessionId ?? sessionId.value ?? '').trim()
    if (!sid || typeof WebSocket === 'undefined') return
    const requestId = `mode-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`
    await new Promise<void>((resolve, reject) => {
      const ws = openForebrainChatSocket()
      let settled = false
      const finish = (err?: Error) => {
        if (settled) return
        settled = true
        clearTimeout(timer)
        try { ws.close() } catch { /* noop */ }
        if (err) reject(err)
        else resolve()
      }
      const timer = setTimeout(() => finish(new Error('Mode switch timed out')), 10000)
      ws.onopen = () => {
        ws.send(JSON.stringify({
          op: 'switch_mode',
          protocol_version: FOREBRAIN_GATEWAY_WS_PROTOCOL_VERSION,
          request_id: requestId,
          session_id: sid,
          mode: next,
        }))
      }
      ws.onerror = () => finish(new Error('WebSocket error'))
      ws.onclose = () => finish()
      ws.onmessage = (event) => {
        try {
          const raw = JSON.parse(String(event.data)) as Record<string, unknown>
          const hello = parseForebrainGatewayServerHello(raw)
          if (hello?.protocolVersion && hello.protocolVersion !== FOREBRAIN_GATEWAY_WS_PROTOCOL_VERSION) {
            finish(new Error(`Gateway protocol mismatch (client ${FOREBRAIN_GATEWAY_WS_PROTOCOL_VERSION}, server ${hello.protocolVersion})`))
            return
          }
          const op = String(raw.op ?? '').trim()
          if (op === 'mode_changed') {
            const data = (raw.data && typeof raw.data === 'object') ? raw.data as Record<string, unknown> : raw
            mode.value = normalizeMode(data.mode)
            modePhase.value = String(data.phase ?? '').trim()
            finish()
          } else if (op === 'run_error') {
            finish(new Error(String(raw.error ?? 'Mode switch refused')))
          }
        } catch {
          // A malformed optional frame must not tear down the switch.
        }
      }
    })
  }

  async function send(userMessage: string, options?: SendOptions): Promise<void> {
    setError(null)
    const sendSession = String(options?.sessionId ?? sessionId.value ?? '').trim()
    if (capabilities.sideQuestions) {
      // The explicit send target is authoritative: ChatView's route can be one
      // tick ahead of sessionId. A side question returns here even with no
      // session (the store shows why); it must never fall through to a turn.
      const sideQuestion = parseSideQuestionLine(userMessage)
      if (sideQuestion) {
        await sideQuestions.ask(sideQuestion.question, sendSession)
        return
      }
    }
    // Ordinary sends keep the existing continuation/epoch order.
    cancelAutoContinue()
    sendEpoch++
    if (sendSession) lastSendEpochBySession.set(sendSession, sendEpoch)
    if (isStreaming.value && activeRunId) {
      const disposition = options?.activeInputDisposition === 'queue' ? 'queue' : 'steer'
      if (!await queueActiveRunInput(activeRunId, userMessage, disposition, options?.attached)) {
        giveBack(submissionOf(userMessage, options))
      }
      return
    }
    if (isStreaming.value) {
      // Another send is in flight and its run does not exist yet: this one
      // follows it rather than starting a second, concurrent send.
      return new Promise<void>((settle) => {
        heldBeforeRun.value = [...heldBeforeRun.value, { text: userMessage, options: options ?? {}, settle }]
      })
    }
    let withdrawn = false
    let withdrawnError = ''
    let withdrawnCode = ''
    // The conversation this send belongs to: the one it entered with, or the
    // one its socket bound when it started a new conversation. What waits on
    // this send follows that conversation, never the one on screen when it
    // ends.
    let runSession = sendSession
    plan.value = null
    answer.value = ''
    serverPendingInput.value = emptyPendingInputPreview()
    const runtimeStartedAt = Date.now()
    startRuntimeStatus('working', runtimeStartedAt)
    const planBlocksAccumulator: PlanBlock[] = []
    isStreaming.value = true
    const messageSeed = `${Date.now()}-${Math.random().toString(36).slice(2, 8)}`
    const userMessageId = `user-${messageSeed}`
    const assistantMessageId = `assistant-${messageSeed}`
    const userAttachments = messageAttachments(options?.attached)
    messages.value = [
      ...messages.value,
      ...(options?.choice ? [] : [{
        id: userMessageId,
        role: 'user' as const,
        content: userMessage.trim() ? userMessage : attachedOnlyText(userAttachments),
        attachments: userAttachments.length ? userAttachments : undefined,
      }]),
      { id: assistantMessageId, role: 'assistant', content: NOTHING_SAID_YET },
    ]

    // This send's view of its run. It hears the messages its run hands back
    // until it acts on them at its end; later, they go back to the composer.
    const eventState: RunProjectionState = { fullAnswer: '', sentHere: true, awaitingRelease: true, released: [] }
    // The answer this send's run is drawing into now (see answerTarget).
    const answerId = () => answerTarget(eventState, assistantMessageId)
    // The controller this send owns. A later send, or a session reset,
    // replaces the global one before this send ends; the cleanup at the end
    // answers to whoever owns the slot then, not to every send that passed
    // through it.
    const myController = streamAbortController = new AbortController()
    try {
      const currentSessionId = options?.sessionId ?? sessionId.value ?? undefined
      const attachmentIds = (options?.attached?.attachments ?? []).map((attachment) => attachment.fileId)
      const mentionImagePaths = options?.attached?.mentionImages ?? []
      const requestId = `req-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`
      const handleOp = (op: string, payload: Record<string, unknown>) => {
        if (!op) return
        if (op === 'session_bound') {
          const sid = String(payload.sessionId ?? '').trim()
          if (sid) runSession = sid
          const sessionSwitched = payload.sessionSwitched === true
          if (sessionSwitched) {
            applySessionReset({ sid, loadMessages: true, loadMode: true })
          } else {
            sessionId.value = sid || null
            if (sid) persistLastSessionId(sid)
			if (sid) void startSessionObserver(sid)
          }
          // Every bind — the first attach and a reconnect's rebind — is where
          // the live same-tree roster is read: the events that follow only say
          // "changed" (plan 466).
          readPeerTreeIfLive(sid)
          return { terminal: sessionSwitched }
        }
        if (op === 'stream_partial') {
          // The in-flight text and tool output the gateway re-pushes after a
          // reconnect: the durable replay cannot carry the push-only deltas the
          // page missed. The pieces are replaced on the running turn's message.
          applyStreamPartial(payload, answerId())
          return
        }
        if (op === 'slash_reply') {
          // Slash replies are UI-only output: never persisted in the
          // transcript, never sent to the model, and no run lifecycle rides
          // along. The placeholder turn bubble becomes a system notice; a
          // page refresh drops it, which is the point.
          const text = String(payload.text ?? '')
          const data = payload.data && typeof payload.data === 'object' ? payload.data as Record<string, unknown> : {}
          const picker = slashPickerOf(data.picker)
          if (text.trim() || picker) {
            // fullAnswer marks the turn as having data, so the send-path
            // cleanup keeps the message instead of dropping the placeholder.
            eventState.fullAnswer = text
            updateMessageById(assistantMessageId, () => ({
              id: assistantMessageId,
              role: 'notice' as const,
              content: text,
              ...(picker ? { picker } : {}),
            }))
          }
          // An empty reply means the command drew its own result — /compact's
          // card, built from its events on this same turn — and there is no
          // notice to add: the turn keeps what it drew, and one that drew
          // nothing is dropped by the send-path cleanup.
          eventState.completedNormally = true
          if (streamAbortController === myController) {
            isStreaming.value = false
          }
          return { terminal: true }
        }
        if (op === 'run_started') {
          const rid = String(payload.runId ?? '').trim()
          activeRunId = rid || null
          if (activeRunId) void flushHeldIntoRun(activeRunId)
		  if (activeRunId) {
			legacyMirroredRunIDs.add(activeRunId)
			sendOwnedRunIds.add(activeRunId)
			eventProjectionByRun.set(activeRunId, { assistantMessageId, planBlocks: planBlocksAccumulator, state: eventState })
		  }
          contextSignals.value = { ...contextSignals.value, activeRunId: activeRunId ?? undefined }
          // The op carries no time of its own; the run began when it was
          // heard, on the same clock its end is heard on.
          eventState.runStartedAt = String(payload.createdAt ?? payload.startedAt ?? '').trim() || new Date().toISOString()
          updateMessageById(assistantMessageId, (message) => ({
            ...message,
			runId: rid || message.runId,
            ...(eventState.runStartedAt ? { runStartedAt: eventState.runStartedAt } : {}),
          }))
          return
        }
        if (op === 'mode_changed') {
          const data = (payload.data && typeof payload.data === 'object') ? payload.data as Record<string, unknown> : payload
          mode.value = normalizeMode(data.mode)
          modePhase.value = String(data.phase ?? '').trim()
          return
        }
        if (op === 'first_token') {
          // The model just began answering: how long it waited. Live state,
          // never persisted — the durable copy is on the run's "worked" row
          // (a subagent's, on its subagent_ended payload), which the reload
          // reads. It rides the running status line and the answer's own
          // worked line; a wait naming an agent is that subagent's
          // execution's, never the conversation's.
          const data = (payload.data && typeof payload.data === 'object')
            ? toCamelCase(payload.data as Record<string, unknown>)
            : payload
          const waitMs = Number(data.firstTokenMs)
          if (Number.isFinite(waitMs) && waitMs > 0) {
            const agentId = String(data.agentId ?? '').trim()
            if (agentId) {
              updateSubagent(agentId, (entry) => ({ ...entry, firstTokenMs: waitMs }))
            } else {
              runtimeStatus.value = { ...runtimeStatus.value, firstTokenMs: waitMs }
              updateMessageById(answerId(), (message) => ({ ...message, firstTokenMs: waitMs }))
            }
          }
          return
        }
        if (op === 'run_completed') {
          eventState.completedNormally = true
          eventState.completedRunId = String(payload.runId ?? activeRunId ?? '').trim() || eventState.completedRunId || null
          const finalText = String(payload.text ?? '')
          if (finalText && finalText.length >= eventState.fullAnswer.length) {
            eventState.fullAnswer = finalText
          }
          if (payload.pendingInput) {
            applyPendingInputPreview(payload.pendingInput)
          }
          const finishedAt = String(payload.createdAt ?? payload.finishedAt ?? new Date().toISOString()).trim()
          const data = (payload.data && typeof payload.data === 'object')
            ? toCamelCase(payload.data as Record<string, unknown>)
            : payload
          updateMessageById(answerId(), (message) => ({
            ...withSettledTurnText(message, finalText, finishedAt),
            ...runEndPatch(finishedAt, data.elapsedMs, eventState.runStartedAt, planProgressOfPayload(payload), artifactsOfRunEnd(payload), true),
          }))
          if (streamAbortController === myController) {
            isStreaming.value = false
          }
          return
        }
        if (op === 'pending_input_updated') {
          applyPendingInputPreview(payload.data ?? payload)
          return
        }
        if (op === 'run_error') {
          eventState.completedNormally = false
          const msg = String(payload.error ?? payload.message ?? 'Request failed')
          const finishedAt = String(payload.createdAt ?? payload.finishedAt ?? new Date().toISOString()).trim()
          updateMessageById(answerId(), (message) => ({
            ...withRunError(message, String(payload.runId ?? activeRunId ?? '').trim(), msg, parseProviderErrorDetail(payload.data), finishedAt),
            ...runEndPatch(finishedAt, undefined, eventState.runStartedAt, planProgressOfPayload(payload), artifactsOfRunEnd(payload), false),
          }))
          if (streamAbortController === myController) {
            isStreaming.value = false
          }
          return
        }
        if (op === 'requires_action') {
          pendingActionsVersion.value += 1
          // The run is parked on a decision; after it, the gateway drives
          // the run without this socket's legacy operations, so its events
          // are the only account of it and must not be set aside as mirrors.
          // The gateway sent every mirror it owed before this.
          if (activeRunId) legacyMirroredRunIDs.delete(activeRunId)
          return
        }
        if (op === 'turn_refused') {
          // The session model cannot take an image this turn would carry, so
          // only the request was withheld: the message stays in the
          // conversation (it is stored) and the placeholder becomes the notice
          // saying which model refused it. Nothing goes back to the composer.
          // Two reasons reach here, and the page says which: the model's own
          // entry in the catalog, or a refusal this conversation already paid
          // for on this model.
          const data = payload.data && typeof payload.data === 'object' ? payload.data as Record<string, unknown> : {}
          const code = String(data.code ?? '').trim()
          updateMessageById(assistantMessageId, () => ({
            id: assistantMessageId,
            role: 'notice' as const,
            content: '',
            imageRefusal: {
              provider: String(data.provider ?? '').trim(),
              model: String(data.model ?? '').trim(),
              modelName: String(data.modelName ?? '').trim() || undefined,
              ...(code === 'image_rejected_by_provider' ? { kind: 'remembered' as const } : {}),
            },
          }))
          eventState.completedNormally = true
          if (streamAbortController === myController) {
            isStreaming.value = false
          }
          return { terminal: true }
        }
        if (op === 'turn_withdrawn') {
          // The message never became a turn: the user stopped the compaction
          // it was waiting on (whose card stays to say it was cancelled), or
          // something it attached could not be made available, which the
          // error says. It leaves the conversation and goes back to the
          // composer whole.
          withdrawn = true
          withdrawnError = String(payload.error ?? '').trim()
          // A refusal the runtime could classify carries its code alongside
          // the sentence it rendered, so the notice can say it in the
          // viewer's language instead; an unclassified one keeps only the
          // sentence.
          withdrawnCode = parseProviderErrorDetail(payload.data)?.code ?? ''
          messages.value = messages.value.filter((message) => message.id !== userMessageId)
          if (streamAbortController === myController) {
            isStreaming.value = false
          }
          return { terminal: true }
        }
        if (op === 'run_cancelled') {
          eventState.completedNormally = false
          eventState.completedRunId = String(payload.runId ?? activeRunId ?? '').trim() || eventState.completedRunId || null
          const finishedAt = String(payload.createdAt ?? payload.finishedAt ?? new Date().toISOString()).trim()
          updateMessageById(answerId(), (message) => ({
            ...withCancelledTurn(message, finishedAt),
            ...runEndPatch(finishedAt, undefined, eventState.runStartedAt, planProgressOfPayload(payload), artifactsOfRunEnd(payload), false),
          }))
          if (streamAbortController === myController) {
            isStreaming.value = false
          }
          return
        }
      }
      const connectOnce = (resume: boolean, attempt = 0) => new Promise<void>((resolve, reject) => {
        const ws = openForebrainChatSocket()
        activeSocket = ws
        let terminal = false
        let opened = false
        const clearSocket = () => {
          if (activeSocket === ws) {
            activeSocket = null
          }
        }
        const onAbort = () => {
          // A send that has not started its run yet has nothing to cancel by
          // id; closing the socket is how it stops.
          if (activeRunId) {
            try {
              ws.send(JSON.stringify({
                op: 'cancel_run',
                protocol_version: FOREBRAIN_GATEWAY_WS_PROTOCOL_VERSION,
                request_id: requestId,
                run_id: activeRunId,
              }))
            } catch {
              //
            }
          }
          try {
            ws.close()
          } catch {
            //
          }
        }
        streamAbortController?.signal.addEventListener('abort', onAbort, { once: true })
        ws.onopen = () => {
          opened = true
          if (resume && activeRunId) {
            // Keep the already projected prefix. The durable replay starts
            // after this cursor; clearing text/tool state here would make
            // deduplication discard the only copy of the partial response.
            ws.send(JSON.stringify({
              op: 'resume_connection',
			  protocol_version: FOREBRAIN_GATEWAY_WS_PROTOCOL_VERSION,
              request_id: `${requestId}-resume-${attempt}`,
              run_id: activeRunId,
              session_id: sessionId.value ?? currentSessionId,
			  cursor: sessionEventCursor,
            }))
            return
          }
          ws.send(JSON.stringify({
            op: 'start_run',
			protocol_version: FOREBRAIN_GATEWAY_WS_PROTOCOL_VERSION,
            request_id: requestId,
            session_id: currentSessionId,
            create_by: options?.createBy ?? undefined,
            model_id: options?.modelId ?? undefined,
            message: {
              content: userMessage,
              role: 'user',
              attachments: attachmentIds,
              mention_images: mentionImagePaths,
              ...(options?.choice ? { choice: options.choice } : {}),
              ...(options?.skillName ? { skill_name: options.skillName } : {}),
              ...(options?.skillPath ? { skill_path: options.skillPath } : {}),
            },
          }))
        }
        ws.onerror = () => {
          clearSocket()
          if (terminal) resolve()
          else reject(new Error('WebSocket error'))
        }
        ws.onclose = () => {
          clearSocket()
          streamAbortController?.signal.removeEventListener('abort', onAbort)
          if (terminal) resolve()
          else reject(new Error(opened ? 'Stream disconnected before completion' : 'WebSocket connection failed'))
        }
        ws.onmessage = (event) => {
          try {
            const rawMsg = JSON.parse(String(event.data)) as Record<string, unknown>
            const op = String(rawMsg.op ?? '').trim()
			const hello = parseForebrainGatewayServerHello(rawMsg)
			if (hello?.protocolVersion && hello.protocolVersion !== FOREBRAIN_GATEWAY_WS_PROTOCOL_VERSION) {
			  try { ws.close() } catch { /* noop */ }
			  reject(new Error(`Gateway protocol mismatch (client ${FOREBRAIN_GATEWAY_WS_PROTOCOL_VERSION}, server ${hello.protocolVersion})`))
			  return
			}
            const msg = toCamelCase(rawMsg) as Record<string, unknown>
            const sessionBound = parseForebrainSessionBoundMessage(rawMsg)
            if (sessionBound) {
              const result = handleOp('session_bound', {
                sessionId: sessionBound.sessionId,
                requestId: sessionBound.requestId,
                message: sessionBound.message,
                sessionSwitched: sessionBound.sessionSwitched,
              })
              if (result?.terminal) {
                terminal = true
                try {
                  ws.close()
                } catch {
                  //
                }
              }
              return
            }
            const mcpStatusMsg = parseForebrainMcpStatusMessage(rawMsg)
            if (mcpStatusMsg) {
              mcpStatus.value = mcpStatusMsg
              return
            }
            const peerTreeMsg = parseForebrainPeerTreeMessage(rawMsg)
            if (peerTreeMsg) {
              // This socket's conversation heard that its same-tree roster may
              // have changed; the rows are the directory read (plan 466).
              if (peerTreeLive && peerTreeMsg.sessionId === String(sessionId.value ?? '').trim()) {
                void refreshPeerDirectory()
              }
              return
            }
            const processesMsg = parseForebrainProcessesMessage(rawMsg)
            if (processesMsg) {
              // A start or exit while this socket's turn runs: the banner
              // follows the rows for the conversation it shows (plan 654).
              if (processesMsg.sessionId === String(sessionId.value ?? '').trim()) {
                backgroundProcesses.value = processesMsg.processes
              }
              return
            }
            const runEvent = parseForebrainRunEventMessage(rawMsg)
            if (runEvent) {
			  if (!isSupportedForebrainRunEventSchema(runEvent.schemaVersion)) {
				activeRunId = null
				try { ws.close() } catch { /* noop */ }
				reject(new Error(`Unsupported session event schema ${runEvent.schemaVersion}; this client supports ${FOREBRAIN_RUN_EVENT_SCHEMA_VERSION}`))
				return
			  }
              if (AUTO_CONTINUE_EVENT_TYPES.has(String(runEvent.type))) {
                if (rememberObservedEvent(runEvent)) applyAutoContinueEvent(runEvent, false)
                return
              }
              if (String(runEvent.type) === 'prompt_suggested') {
                if (rememberObservedEvent(runEvent)) applyPromptSuggestedEvent(runEvent, false)
                return
              }
              if (String(runEvent.type) === 'heartbeat_fired') {
                if (rememberObservedEvent(runEvent)) applyHeartbeatFiredEvent(runEvent, false)
                return
              }
              if (String(runEvent.type) === 'process_exit_fired') {
                if (rememberObservedEvent(runEvent)) applyProcessExitFiredEvent(runEvent, false)
                return
              }
              if (PEER_EVENT_TYPES.has(String(runEvent.type))) {
                if (rememberObservedEvent(runEvent)) applyPeerHeldEvent(runEvent, false)
                return
              }
              if (String(runEvent.type) === LSP_RECOMMENDATION_EVENT_TYPE) {
                if (rememberObservedEvent(runEvent)) {
                  const sequence = Number(runEvent.sequence ?? 0)
                  if (!(sequence > 0 && sequence <= observerHighWater)) {
                    lspRecommendation.value = parseLspRecommendation(runEvent.payload)
                  }
                }
                return
              }
              // Primary canonical events mirror the legacy operations on this
              // same request socket. Project only child events here; retaining
              // the canonical id/cursor prevents the observer from replaying
              // the primary event after streaming finishes.
              if (resume) {
				const eventRunId = String(runEvent.runId ?? '').trim()
				if (eventRunId && eventRunId !== String(activeRunId ?? '').trim() && !isSubagentHistoryEvent(runEvent)) {
				  // resume_connection observes a conversation-level durable tail.
				  // Keep an unrelated primary run out of this request's assistant
				  // projection; the ordinary observer reducer applies it once the
				  // active send is no longer mutating shared runtime state.
				  applyObservedEvent(runEvent)
				} else {
				  const projection = eventProjection(runEvent)
				  handleRunEvent(runEvent, projection.assistantMessageId, projection.planBlocks, projection.state, true)
				}
			  } else if (!legacyAlreadyProjected(runEvent)) {
				handleRunEvent(runEvent, assistantMessageId, planBlocksAccumulator, eventState, true)
              } else {
                rememberObservedEvent(runEvent)
              }
              // A run the gateway still drives on this socket ends with its
              // legacy frame, which follows the event's mirror. One it no
              // longer drives here — resumed after an approval, or rejoined
              // after a disconnect — reports its end only as this event.
              const runOfThisSend = String(runEvent.runId ?? '').trim() === String(activeRunId ?? '').trim()
              if (
				runOfThisSend &&
				isTerminalRunEventType(String(runEvent.type)) &&
				(resume || !legacyMirroredRunIDs.has(String(runEvent.runId ?? '').trim()))
			  ) {
                terminal = true
                try {
                  ws.close()
                } catch {
                  //
                }
              }
              return
            }
            const result = handleOp(op, msg)
			if (result?.terminal || op === 'run_completed' || op === 'run_error' || op === 'run_cancelled') {
              terminal = true
              try {
                ws.close()
              } catch {
                //
              }
            }
          } catch (ex) {
            reject(ex)
          }
        }
      })
      const maxReconnectAttempts = 5
      for (let attempt = 0; ; attempt++) {
        try {
          await connectOnce(attempt > 0, attempt)
          break
        } catch (e) {
          if (!activeRunId || attempt >= maxReconnectAttempts) {
            throw e
          }
          updateRuntimeKind('reconnecting', attempt + 1)
          await new Promise((resolve) => setTimeout(resolve, Math.min(1000 * (attempt + 1), 5000)))
          updateRuntimeKind('working')
        }
      }
      const currentAssistant = messages.value.find((message) => message.id === answerId())
      const hasAssistantData = Boolean(eventState.fullAnswer) ||
		Boolean(currentAssistant?.picker) ||
		Boolean(currentAssistant?.imageRefusal) ||
		Boolean(currentAssistant?.blocks?.length) ||
        planBlocksAccumulator.length > 0 ||
		Boolean(currentAssistant?.planUpdates?.length)
      // A run that ended — finished, failed or stopped — closes with its
      // worked line even when it said nothing, the way the terminal closes
      // every run; the turn stays to carry that line.
      const runEnded = currentAssistant?.workedDurationMs != null
      if (!hasAssistantData && !runEnded) {
        messages.value = messages.value.filter((message) => message.id !== answerId())
      } else {
        updateMessageById(answerId(), (message) => ({
          ...message,
          // The timeline is what the turn said, in the order it said it; the raw
          // delta stream is only a fallback for a turn that produced no blocks
          // at all. A turn that said nothing has no text, not a placeholder.
          content: spokenText(message.blocks ?? []) || eventState.fullAnswer || (message.planUpdates?.length || message.content === NOTHING_SAID_YET ? '' : message.content),
          plan: planBlocksAccumulator.length > 0 ? planBlocksAccumulator[planBlocksAccumulator.length - 1].plan : plan.value ?? null,
          planBlocks: planBlocksAccumulator.length > 0 ? planBlocksAccumulator.map((b) => ({ plan: b.plan })) : undefined,
        }))
      }
      answer.value = ''
      plan.value = null
    } catch (e) {
      const isAbort = (e as { name?: string })?.name === 'AbortError'
      if (isAbort) {
        const finalContent = answer.value?.trim() ? answer.value : translate('chat.cancelled')
        updateMessageById(answerId(), (message) => ({
          ...message,
          content: finalContent,
        }))
      } else {
        setError(getErrorMessage(e))
	const partial = messages.value.find((message) => message.id === answerId())
	if (!partial?.blocks?.length && !partial?.content?.trim()) {
		  messages.value = messages.value.filter((message) => message.id !== answerId())
		}
      }
    } finally {
      // Only the send that still owns the global stream state clears it. A
      // later send, or a session reset, has replaced the controller, and
      // clearing the state here would end that run's status line, unlock the
      // composer early, and leave cancel() nothing to act on.
      const stillMine = streamAbortController === myController
      if (stillMine) {
        isStreaming.value = false
        clearRuntimeStatus()
        streamAbortController = null
        activeRunId = null
        contextSignals.value = { ...contextSignals.value, activeRunId: undefined }
      }
	  flushBufferedSessionEvents()
      // Only the send that still owns the stream may retire these: a session
      // switch mid-stream nulls the controller without stopping this send, so
      // its end can arrive while a later send's run is streaming — clearing
      // here would hand that run back to the observer and draw it twice.
      if (stillMine) sendOwnedRunIds.clear()
    }
    // This send's end runs what its run handed back as its next turn — the
    // engine already decided that, listing the messages in next — merged into
    // one message, followed by anything still held for a run that never
    // started. A withdrawn send takes them back to the composer after itself.
    eventState.awaitingRelease = false
    const released = await Promise.all((eventState.released ?? []).map(releasedSubmission))
    const releasedAsOne = released.length
      ? {
          text: released.map((submission) => submission.text).join('\n\n'),
          attached: released.reduce((merged, submission) => mergeSubmissions(merged, submission)),
        }
      : null
    const following: HeldSend[] = [
      ...(releasedAsOne ? [{
        text: releasedAsOne.text,
        options: { sessionId: runSession || undefined, modelId: options?.modelId, createBy: options?.createBy, attached: releasedAsOne.attached },
        settle: () => {},
      }] : []),
      ...heldBeforeRun.value,
    ]
    heldBeforeRun.value = []
    if (withdrawn) giveBack(submissionOf(userMessage, options), withdrawnError, withdrawnCode)
    // What waited on this send belongs to the conversation it ran in. A
    // composer now viewing another one takes the messages back — the same
    // rule a session reset applies to what it holds — instead of running
    // them as a turn of the conversation on screen.
    if (withdrawn || sessionId.value !== runSession) {
      giveBackHeld(following)
      return
    }
    const [next, ...rest] = following
    if (!next) return
    heldBeforeRun.value = rest
    await send(next.text, next.options)
    next.settle()
  }

  /**
   * The message holding a compaction's card. A compaction has one card for its
   * whole life, whichever socket delivers its next event.
   */
  function compactionHostId(compactionId: string): string | undefined {
    const host = messages.value.find((message) => message.blocks?.some(
      (block) => block.kind === 'compaction' && block.compaction.compactionId === compactionId,
    ))
    return host?.id ? String(host.id) : undefined
  }

  function runningCompaction(): boolean {
    return messages.value.some((message) => message.blocks?.some(
      (block) => block.kind === 'compaction' && block.compaction.status === 'running',
    ))
  }

  function cancel() {
    // A compaction running before any run exists — a /compact the user asked
    // for, or the one a message waits on before its turn begins — has no run
    // to cancel: the stop goes to the send on the same socket, which reports
    // the compaction cancelled and, for a waiting message, withdraws it.
    if (!activeRunId && activeSocket && activeSocket.readyState === WebSocket.OPEN && runningCompaction()) {
      activeSocket.send(JSON.stringify({ op: 'cancel_command', protocol_version: FOREBRAIN_GATEWAY_WS_PROTOCOL_VERSION }))
      return
    }
    const runId = activeRunId?.trim()
    if (runId) {
      forebrainApi.runCancel(runId)
        .then((resp) => {
          if (resp.preview) applyPendingInputPreview(resp.preview)
        })
        .catch(() => {
          if (streamAbortController) streamAbortController.abort()
        })
      return
    }
    if (streamAbortController) streamAbortController.abort()
    if (activeSocket) {
      try {
        activeSocket.close()
      } catch {
        //
      }
    }
  }

  /**
   * Esc while messages wait on the run: the engine stops the model call in
   * flight so the steers queued behind it go now, inside the same turn — one
   * run, one clock, no "Worked for". Only when the engine has nothing to
   * interrupt does this fall back to stopping the run, which is the meaning Esc
   * keeps on an empty queue.
   */
  async function sendPendingSteersAfterInterrupt() {
    const sid = String(sessionId.value ?? '').trim()
    if (sid) {
      try {
        if ((await forebrainApi.sessionInterruptSend(sid)).interrupted) return
      } catch {
        // An unreachable interrupt falls through to the stop it replaces.
      }
    }
    cancel()
  }

  /**
   * The conversation's delivered files, read once per load (plan 153): this is
   * the interface's own account of what a turn handed back, and the delivery
   * group falls back on it when no end frame of that run is left to read. The
   * list is oldest first, so a long conversation is read from its last page —
   * the recent turns are the ones a reload still draws.
   */
  async function loadSessionArtifacts(target: string): Promise<void> {
    const PAGE = 200
    try {
      const first = await forebrainApi.getSessionArtifacts(target, { page: 1, limit: PAGE })
      let rows = Array.isArray(first.items) ? first.items : []
      const total = Number(first.total) || rows.length
      if (total > rows.length) {
        const lastPage = Math.max(1, Math.ceil(total / PAGE))
        const last = await forebrainApi.getSessionArtifacts(target, { page: lastPage, limit: PAGE })
        rows = Array.isArray(last.items) ? last.items : rows
      }
      if (sessionId.value != null && sessionId.value !== target) return
      sessionArtifacts.value = rows.flatMap((row) => {
        const view = artifactView(target, row)
        return view ? [view] : []
      })
    } catch {
      // A conversation whose list cannot be read keeps its cards' own account
      // of what was delivered.
      if (sessionId.value == null || sessionId.value === target) sessionArtifacts.value = []
    }
  }

  async function loadMessages(sid: string): Promise<void> {
	const target = sid.trim()
	if (!target) return
    const generation = historyGeneration
    const snapshotEpoch = sendEpoch
    historyLoadingSession = target
	// A fresh snapshot restarts backwards paging from the newest page.
	oldestLoadedRowId = 0
	olderExhausted.value = false
	if (generation === historyGeneration && sessionId.value === target) {
	  historyLoading.value = true
	  historyError.value = null
	}
    try {
	  // Observation starts before the snapshot requests. Incoming events stay in
	  // bufferedSessionEvents until every snapshot has been projected, closing
	  // the history/tail race without delaying the ordinary transcript request.
	  void startSessionObserver(target)
	  const eventHistory = (async () => {
		const events: ForebrainRunEvent[] = []
		let cursor = 0
		let highWater: number | undefined
		let error: unknown = null
		try {
		  for (;;) {
			const page = await forebrainApi.sessionEvents(target, { cursor, highWater, limit: 1000 })
			if (!isSupportedForebrainRunEventSchema(Number(page.schemaVersion))) {
			  throw new Error(`Unsupported session event schema ${page.schemaVersion}; this client supports ${FOREBRAIN_RUN_EVENT_SCHEMA_VERSION}`)
			}
			if (highWater == null) highWater = Number(page.highWater ?? 0)
			const pageEvents = Array.isArray(page.events) ? page.events : []
			const unsupported = pageEvents.find((evt) => !isSupportedForebrainRunEventSchema(evt.schemaVersion))
			if (unsupported) {
			  throw new Error(`Unsupported session event schema ${unsupported.schemaVersion}; this client supports ${FOREBRAIN_RUN_EVENT_SCHEMA_VERSION}`)
			}
			events.push(...pageEvents)
			const next = Number(page.nextCursor ?? cursor)
			if (!page.hasMore || next <= cursor) break
			cursor = next
		  }
		} catch (loadError) {
		  error = loadError
		}
		return { events, highWater, error }
	  })()
	  const legacyHistory = forebrainApi.sessionSubagentHistory(target)
		.then((value) => ({ value, error: null as unknown }))
		.catch((error: unknown) => ({ value: { sessionId: target, records: [] }, error }))
	  const [{ events, highWater, error: eventHistoryError }, list, legacySubagents] = await Promise.all([
		eventHistory,
		// The main conversation reads one newest page (plan 173); a subagent
		// worker's session keeps its full read below.
		forebrainApi.chatMessages(target, HISTORY_PAGE_SIZE),
		legacyHistory,
	  ])
	  // A 404 is the explicit compatibility signal for a pre-event-log server.
	  // Treating every transport/500 failure as legacy produces an apparently
	  // successful replay with every canonical subagent/tool/approval block
	  // silently missing.
	  if (eventHistoryError && responseStatus(eventHistoryError) !== 404) throw eventHistoryError
	  if (events.length === 0 && legacySubagents.error && responseStatus(legacySubagents.error) !== 404) {
		throw legacySubagents.error
	  }
	  if (generation !== historyGeneration || (sessionId.value != null && sessionId.value !== target)) return
      // The backwards-paging cursor: the oldest row this page put on screen.
      // Rows without a row id (compaction, goal and worked lines) read as
      // Infinity and never win the minimum.
      const oldestRowId = Math.min(...(Array.isArray(list) ? list : []).map((row) => Number(row.rowId) || Infinity))
      if (Number.isFinite(oldestRowId)) oldestLoadedRowId = oldestRowId
      const planCardsByRun = planCardCountsByRun(events)
      const transcript = conversationFromTranscript(Array.isArray(list) ? list : [], shouldRenderPlan, planCardsByRun)
      const streamedIntoTarget = (lastSendEpochBySession.get(target) ?? 0) > snapshotEpoch
      if (streamedIntoTarget) {
        // A send into this same session started after the snapshot was
        // requested: the local view is newer than the snapshot, which
        // predates the turn's persistence. Drop it; the observer's durable
        // events already painted the same facts, and the next snapshot (with
        // the persisted rows) reconciles.
        return
      }
      if (isStreaming.value) {
        // A send that started before this snapshot resolved owns the live
        // tail; replacing the list under it would erase the turn the user is
        // watching. The observer's durable events already carry the same
        // facts, so the local turn bubbles ride below the transcript until
        // the stream closes and the next snapshot reconciles.
        messages.value = [...transcript, ...messages.value.filter((m) => m.role === 'user' || m.role === 'assistant')]
      } else {
        messages.value = transcript
      }
	  // A letter's own row carries who wrote it and what it said; what the card
	  // says *about* the sender — its kind and whether it works in this tree —
	  // is the peer directory's, so a transcript holding a letter reads it once
	  // here. Without this a surface with no peer drawer (the editor panel)
	  // drew the letter stripped of those two facts.
	  if (transcript.some((message) => String(message.origin ?? '') === 'peer')) void refreshPeerDirectory()
	  subagents.value = []
	  eventProjectionByRun.clear()
	  appliedEventIDs.clear()
	  clearSubagentCardState()
	  // The transcript's own rows carry the calls' facts; a replayed spawn
	  // binds to its dispatching card through them, so they are indexed
	  // before the events are applied.
	  for (const message of messages.value) {
		for (const block of message.blocks ?? []) {
		  if (block.kind === 'tool') rememberSubagentCallStep(block.step)
		}
	  }
	  // A subagent's words are rebuilt from its own worker session's transcript
	  // (plan 017), so the workers are read before their events replay. An
	  // execution whose worker session is gone keeps the event path below.
	  const ordered = events.sort((a, b) => Number(a.sequence ?? 0) - Number(b.sequence ?? 0))
	  historyPlanEvents = ordered
	  historyPlanCardsByRun = planCardsByRun
	  await loadReplayWorkerBodies(ordered)
	  for (const evt of ordered) {
		applyObservedEvent(evt, true)
	  }
	  // An execution with no end in the log — still running when the page
	  // loaded — has the tail of its rows drawn after its last event.
	  for (const body of new Set(replayWorkerBodies.values())) {
		if (body.cursor < body.blocks.length) drawWorkerRest(body.agentId, body)
	  }
	  sessionEventCursor = Math.max(sessionEventCursor, Number(highWater ?? 0))
	  // Read after the replay, and never awaited by it: a turn whose end frame
	  // survived the replay needs nothing from this list, and one whose frame
	  // is gone gets its delivery group from it.
	  void loadSessionArtifacts(target)
	  // Sessions created before the canonical event log retain their ledger
	  // summary as an explicitly best-effort transcript. New sessions always
	  // take the lossless event path above.
	  if (subagents.value.length === 0) {
		for (const record of legacySubagents.value.records ?? []) {
		  const agentId = String(record.agentId ?? record.taskId ?? record.runId ?? '').trim()
		  if (!agentId) continue
		  const status = String(record.status ?? '').toLowerCase()
		  const startedAt = Number(record.startedAt)
		  const finishedAt = Number(record.finishedAt)
		  const executionId = String(record.executionId ?? record.runId ?? '').trim() || agentId
		  const stepId = `subagent-exec:${executionId}`
		  updateSubagent(agentId, (entry) => ({
			...entry,
			agentType: 'subagent',
			task: String(record.task ?? ''),
			status: status === 'cancelled' ? 'cancelled' : status === 'interrupted' ? 'interrupted' : status === 'failed' ? 'failed' : status === 'running' ? 'running' : 'done',
			blocks: [
			  ...(record.task ? [{ kind: 'prompt' as const, text: String(record.task) }] : []),
			  ...(record.output ? [{ kind: 'assistant' as const, text: String(record.output), open: false }] : []),
			  // The record's own ending, drawn where the terminal draws it — a
			  // stop as its quiet line, a failure as its reason.
			  ...(status === 'cancelled' || status === 'interrupted'
				? [{ kind: 'stopped' as const, id: `stopped:${executionId}`, status: status as 'cancelled' | 'interrupted',
				     ...(status === 'interrupted' && String(record.error ?? '').trim() ? { reason: String(record.error).trim() } : {}) }]
				: String(record.error ?? '').trim()
				  ? [{ kind: 'error' as const, id: `error:${executionId}`, text: String(record.error).trim() }]
				  : []),
			],
		  }))
		  // The ledger record is an execution with no dispatching call: one
		  // card of its own in the conversation, the same card a live
		  // execution draws, with the record's own clock.
		  const projection = eventProjection({ runId: record.runId, type: 'legacy_subagent' })
		  if (projection.assistantMessageId) {
			updateMessageById(projection.assistantMessageId, (message) => (
			  (message.blocks ?? []).some((b) => b.kind === 'subagent' && b.id === stepId)
				? message
				: {
				  ...message,
				  blocks: [...(message.blocks ?? []), {
					kind: 'subagent' as const,
					id: stepId,
					stepId,
					step: {
					  stepId,
					  toolName: '',
					  status: status === 'running' ? 'running' : 'completed',
					  subagentCall: {
						verb: 'run',
						tasks: [{
						  index: 0,
						  key: agentId,
						  title: firstLine(String(record.task ?? '')),
						  agentType: 'subagent',
						  status: status === 'cancelled' ? 'cancelled' : status === 'failed' ? 'failed' : status === 'running' ? 'running' : 'done',
						  error: String(record.error ?? '').trim() || undefined,
						  executionId,
						  startedAt: Number.isFinite(startedAt) && startedAt > 0 ? startedAt : undefined,
						  finishedAt: Number.isFinite(finishedAt) && finishedAt > 0 ? finishedAt : undefined,
						}],
					  },
					} as SubagentToolStep,
				  }],
				}
			))
			subagentCallStepIds.add(stepId)
		  }
		}
	  }
    } catch (loadError) {
	  // Keep already rendered history. A reconnect or manual retry can fill the
	  // missing page without blanking the session the user was reading.
	  if (generation === historyGeneration && sessionId.value === target) {
		historyError.value = getErrorMessage(loadError)
	  }
	} finally {
	  if (generation === historyGeneration && historyLoadingSession === target) {
		historyLoadingSession = ''
		historyLoading.value = false
		flushBufferedSessionEvents()
		flushStreamPartials()
	  }
    }
  }

  // One page of earlier rows, prepended to the loaded history when the reader
  // reaches the top of the thread (plan 173). Returns how many message rows
  // landed, so the view can anchor its viewport on the content it was already
  // showing; an empty page marks the transcript's start and stops the paging.
  async function loadOlderMessages(): Promise<number> {
    const target = sessionId.value?.trim() ?? ''
    if (!target || olderLoading.value || olderExhausted.value || oldestLoadedRowId <= 0) return 0
    const generation = historyGeneration
    const before = oldestLoadedRowId
    olderLoading.value = true
    try {
      const rows = await forebrainApi.chatMessages(target, HISTORY_PAGE_SIZE, before)
      if (generation !== historyGeneration || (sessionId.value != null && sessionId.value !== target)) return 0
      const list = Array.isArray(rows) ? rows : []
      if (list.length === 0) {
        olderExhausted.value = true
        return 0
      }
      const oldestRowId = Math.min(...list.map((row) => Number(row.rowId) || Infinity))
      if (Number.isFinite(oldestRowId)) oldestLoadedRowId = Math.min(oldestLoadedRowId, oldestRowId)
      const page = conversationFromTranscript(list, shouldRenderPlan, historyPlanCardsByRun)
      attachPlanUpdatesToHistoryPage(page, historyPlanEvents)
      messages.value = [...page, ...messages.value]
      return page.length
    } catch {
      // The page stays unloadable; the next scroll to the top retries it.
      return 0
    } finally {
      olderLoading.value = false
    }
  }

  function switchToSession(sid: string) {
    applySessionReset({ sid, loadMessages: true, loadMode: true })
  }

  function resetForNewChat() {
    // The conversation leaves the screen; it stays the one the browser
    // remembers, so the new-chat page still opens on its project (plan 029).
    applySessionReset({ sid: null, loadMessages: false, loadMode: false, keepLastSession: true })
  }

  // Returns the full listing, provider status included: a ChatGPT discovery
  // failure (logged out, rate limited) must reach callers as status, not as a
  // silently empty model list.
  async function fetchModels(): Promise<ModelCatalogListing> {
    try {
      return await forebrainApi.getModels()
    } catch {
      return { records: [], status: [] }
    }
  }

  return {
    sessionId,
    mode,
    modePhase,
    plan,
    answer,
    sideQuestions,
    isStreaming,
    error,
    messages,
    sessionArtifacts,
    choose,
	historyLoading,
	historyError,
    subagents,
    subagentCallTasks,
    subagentNow,
    subagentPendingInput,
    subagentReturnedDraft,
    takeSubagentReturnedDraft,
    sendToSubagent,
    recallSubagentInput,
    pauseSubagent,
    interruptSubagentToSend,
    loadSubagentContext,
    loadSubagentBudget,
    pendingInputPreview,
    returnedDraft,
    takeReturnedDraft,
    takeReturnedNotice,
    takeReturnedNoticeCode,
    runtimeStatus,
    mcpStatus,
    liveState,
    autoContinue,
    subagentAutoContinue,
    autoContinueForView,
    cancelAutoContinue,
    paidTierOffer,
    usePaidTier,
    dismissPaidTierOffer,
    suggestion,
    acceptSuggestion,
    dismissSuggestion,
    heldPeers,
    backgroundProcesses,
    peerDirectory,
    peerDirectoryPage,
    peerDirectoryLoading,
    refreshPeerDirectory,
    setPeerTreeLive,
    answerPeerHeld,
    lspRecommendation,
    contextSignals,
    sessionOutputRate,
    pendingActionsVersion,
    send,
    switchMode,
    editLastQueuedMessage,
    sendPendingSteersAfterInterrupt,
    cancel,
    dispose,
    fetchModels,
    loadMessages,
    loadOlderMessages,
    olderLoading,
    olderExhausted,
    switchToSession,
    resetForNewChat,
    rebindSessionObserver,
    computeWorkedDurationMs,
    formatWorkedDurationLabel,
    formatRuntimeStatusLabel,
  }
}
