import axios, { type AxiosError, type AxiosResponse, type InternalAxiosRequestConfig } from 'axios'

import { toCamelCase, toSnakeCase } from './case'
import { reportGatewayUnauthorized } from './gatewaySession'
import { buildBrowserForebrainGatewayChatWsUrl, type ForebrainTokenBudget } from './forebrainGatewayRuntime'
import type { LogBlobText, LogExchange, LogPage, LogQuery } from './logs'
import type { LspRecommendationChoice } from './lspRecommendation'

/** The log page's wire types (plan 288): one record, one page, one model call.
 * They live in `@/lib/logs` beside the functions that read them, and are
 * re-exported here so a page imports its data through the API module it calls. */
export type {
  LogBlobRef,
  LogBlobText,
  LogBucket,
  LogExchange,
  LogExchangeCall,
  LogExchangePart,
  LogExchangeReply,
  LogExchangeScope,
  LogPage,
  LogQuery,
  LogRecord,
  LogResponseSummary,
  LogSummaryToolCall,
  LogSummaryUsage,
} from './logs'

export function getErrorMessage(error: unknown): string {
  const err = error as AxiosError
  if (err?.response?.data != null) {
    const data = err.response.data
    if (typeof data === 'string') return data
    if (typeof data === 'object' && data !== null) {
      // The gateway answers with {"error": "..."}; other backends use
      // {"message": "..."}.
      for (const key of ['error', 'message'] as const) {
        if (key in data) {
          const text = String((data as Record<string, unknown>)[key])
          if (text) return text
        }
      }
    }
  }
  return err?.message ? String(err.message) : 'Request failed'
}

const API_BASE = '/api'

/**
 * One page of a server-paged list (plan 071): every list endpoint the web
 * pages page through applies the search, the filters and the order on the
 * server and answers its own list key plus these three fields. `page` is the
 * page actually served, which is the last one when the request asked past it.
 */
export interface ListPageMeta {
  total: number
  page: number
  pageSize: number
}

/** One list request: the search, the order and the page a table is on. */
export interface ListQuery {
  q?: string
  sort?: string
  order?: 'asc' | 'desc'
  page: number
  pageSize: number
  /** The endpoint's own filters, camelCased here and snake_cased on the wire. */
  [filter: string]: unknown
}

/**
 * The query string every list endpoint reads: `q`, `sort`, `order`, `page`,
 * `page_size` and the endpoint's own filters (snake_cased). Unset values are
 * left out, so an untouched filter never reaches the server as "undefined".
 */
export function listParams(query: ListQuery): URLSearchParams {
  const { q, sort, order, page, pageSize, ...rest } = query
  const params = new URLSearchParams()
  if (q) params.set('q', q)
  if (sort) params.set('sort', sort)
  if (order) params.set('order', order)
  if (page) params.set('page', String(page))
  if (pageSize) params.set('page_size', String(pageSize))
  for (const [key, value] of Object.entries(toSnakeCase(rest) as Record<string, unknown>)) {
    if (value === undefined || value === null || value === '') continue
    params.set(key, String(value))
  }
  return params
}

/**
 * The sentence a refused request answered with: the gateway's `{"error": …}`
 * reply (with the names a batch could not find, when it lists them), or the
 * plain text `http.Error` writes. Never the raw JSON, which a reader cannot use.
 */
function refusalMessage(body: string): string {
  try {
    const data: unknown = JSON.parse(body)
    if (data !== null && typeof data === 'object' && 'error' in data) {
      const { error, missing } = data as { error?: unknown; missing?: unknown }
      const names = Array.isArray(missing) ? missing.map(String).filter(Boolean) : []
      const message = String(error ?? '').trim()
      if (message) return names.length ? `${message}: ${names.join(', ')}` : message
    }
  } catch {
    // Not JSON: the plain-text reply is already the message.
  }
  return body.trim()
}

/** A request the gateway answered with an error status. */
export class GatewayHttpError extends Error {
  /**
   * The response body, parsed and camelCased when it was a JSON object, and
   * `null` when it was text. A refusal carries fields a page reads structurally
   * — the row a duplicate names, the agents a default belongs to, the key
   * choices a plan holds — and they must survive the trip as data rather than
   * as a sentence to be picked apart. Existing callers only read `status` and
   * the message, which is unchanged.
   */
  readonly payload: Record<string, unknown> | null

  constructor(readonly status: number, body: string) {
    // The message is the gateway's own sentence whether the caller handed in the
    // raw body or a text already reduced to it: the refusal's data and the
    // reader's sentence come from the same reply.
    super(refusalMessage(body) || `HTTP ${status}`)
    this.name = 'GatewayHttpError'
    let parsed: unknown = null
    try {
      parsed = JSON.parse(body)
    } catch {
      parsed = null
    }
    this.payload =
      parsed !== null && typeof parsed === 'object' && !Array.isArray(parsed)
        ? (toCamelCase(parsed) as Record<string, unknown>)
        : null
  }
}

/**
 * One thing a user message attached: an upload, by the file id the page opens
 * it with, or a workspace image, by the path it was picked at.
 */
export interface ChatAttachmentRecord {
  fileId?: string
  path?: string
  name: string
  mediaType?: string
}

export interface ChatMessageRecord {
  id?: string
  rowId?: number
  role: string
  content: string
  partsJson?: string | null
  toolStepId?: string | null
  toolMetaJson?: string | null
  createdAt?: number
	 runId?: string
  planJson?: string | null
  /** What a user message attached, in the order it was attached. */
  attachments?: ChatAttachmentRecord[] | null
  /** Who wrote a user message on the person's behalf ('heartbeat'). */
  origin?: string
  /** A peer message's sender, body and identity block (plan 200 §3), derived
   *  by the gateway; a delivery note carries `peerReceipts` instead. */
  peerFromName?: string
  peerBody?: string
  peerMark?: string
  peerTone?: number
  peerReceipts?: import('@/composables/useChatStream').PeerReceipt[]
  /** A background process's exit note (plan 518): the card body and the exit
   *  facts the gateway read out of the note, so the page never parses the
   *  reminder. Absent for every other origin. */
  processExitBody?: string
  processExitFailed?: boolean
  processExitCode?: number
  processExitSignal?: number
  /**
   * A tool row's or a `!cmd` row's own execution window; on a "worked" row —
   * the line that closes a run, after the last row it wrote — the run's clock.
   */
  runStartedAt?: string
  runFinishedAt?: string
  workedDurationMs?: number
  /**
   * How long the run waited for the model's first output, on its "worked" row
   * (plan 015). Absent for a run that never measured it.
   */
  firstTokenMs?: number
  /** The run's final checklist state, on its "worked" row. */
  planDone?: number
  planTotal?: number
  /** A finished compaction the server placed in the history; its row role is "compaction". */
  compaction?: Record<string, unknown> | null
  /** A line of a /goal the server placed in the history; its row role is "goal". */
  goal?: Record<string, unknown> | null
  /**
   * A tool row's subagent_* card facts, as the gateway derived them from the
   * transcript — the reloaded card says what the live one said.
   */
  subagentCall?: import('@/composables/useChatStream').SubagentCall | null
  /**
   * A tool row's versioned card facts (tool.CardFacts): the gateway reads
   * them off the row's own display part and sends the document as one JSON
   * object. It is the only card data the page reads (plan 521E).
   */
  cardFacts?: import('@/composables/useChatStream').CardFacts | null
  /**
   * A failed tool row's reason, read back by the engine out of the stored body
   * (plan 425 D2): the same sentence the live card's error line showed, so a
   * reload does not render the failure envelope as Markdown.
   */
  error?: string
  memoryCitation?: MemoryCitation | null
}

export interface MemoryCitationEntry {
  path: string
  lineStart: number
  lineEnd: number
  note: string
}

export interface MemoryCitation {
  entries: MemoryCitationEntry[]
  rolloutIds: string[]
}

/**
 * One conversation's memory-recall view (pkg/memory/recall.go, plan 584): what
 * entered its model context, what the model cited from that set, the counts
 * between them, and the sessions the view was aggregated over. These are the
 * collector's own fields — the wire names are its `json:` tags, camel-cased by
 * the response pass every read here takes. Nothing on a surface recounts them.
 *
 * Deliberately not MemoryCitation above: that is one message's own citation
 * part, a different thing from a citation record matched against the recall.
 */
export interface MemoryRecall {
  recalled: RecalledEntry[]
  cited: CitationRecord[]
  counts: RecallCounts
  sessions: SessionRef[]
}

export interface RecallCounts {
  recalled: number
  cited: number
  /** Whole percent, round(100·cited/recalled); 0 when nothing was recalled. */
  citedPercent: number
}

export interface RecalledEntry {
  id: string
  scope: 'project' | 'global'
  path: string
  kind: 'summary' | 'note' | 'file'
  source: 'injected' | 'read' | 'search'
  firstSeen: { at: string; sessionId: string; agent: 'main' | 'subagent' }
  tokens: number
  excerpt?: string
  snapshot?: RecallSnapshot
}

export interface RecallSnapshotLine {
  number: number
  text: string
}

export interface RecallSnapshot {
  startLine: number
  lines: RecallSnapshotLine[]
}

export interface CitationWindow {
  startLine: number
  endLine: number
  lines: RecallSnapshotLine[]
}

export interface CitationRecord {
  recalledId: string
  path: string
  lineStart: number
  lineEnd: number
  note: string
  at: string
  sessionId: string
  agent: 'main' | 'subagent'
  /** The lines the cited range covers, intersected with the recalled
   *  snapshot; absent — with `available` false — when the position cannot be
   *  vouched for from what the session was shown. */
  window?: CitationWindow
  available: boolean
  unavailableReason?: string
}

export interface SessionRef {
  id: string
  role: 'main' | 'subagent'
  name?: string
}

export interface PendingInputPreview {
  pendingSteers: string[]
  rejectedSteers: string[]
  queuedMessages: string[]
}

/** A shell call's full spooled output, as the tool-output endpoints serve it. */
export interface ChatToolOutput {
  command: string
  text: string
  spoolOmittedBytes: number
}

/**
 * One file a conversation delivered (plans 146/153). The engine's own
 * classification (`kind`, `preview`, `mime`) plus the two facts a reader
 * needs about the bytes on disk and the three URLs to reach them.
 * `download_url` → `downloadUrl` by the interceptor, as everywhere here.
 */
export interface ArtifactRecord {
  id: string
  sessionId: string
  runId?: string
  toolCallId?: string
  name: string
  title?: string
  description?: string
  /** Absolute path on the gateway's machine — audit, never shown as a name. */
  path: string
  /** The same file, relative to the project directory. */
  relPath?: string
  mime: string
  kind: string
  preview?: string
  size: number
  sha256?: string
  /** Who put it there: the model's `present_files`, a kept plan, or a batch
   *  run's output folder. */
  origin: string
  createdAt?: number
  /** The bytes are no longer on disk; the row outlives them. */
  missing?: boolean
  /** The bytes are no longer the version that was presented. */
  changed?: boolean
  downloadUrl: string
  contentUrl: string
  /** The LibreOffice conversion, for an office document (503 when the
   *  machine has no LibreOffice). */
  previewUrl?: string
  /** An archive's directory listing. */
  entriesUrl?: string
}

/** One page of a conversation's delivered files, with the count a pager needs. */
export interface ArtifactPage {
  items: ArtifactRecord[]
  total: number
}

/** One line of an archive's directory listing. */
export interface ArtifactEntry {
  name: string
  size: number
  dir: boolean
}

/** An archive's directory: names only, nothing extracted. */
export interface ArtifactEntries {
  entries: ArtifactEntry[]
  total: number
  /** The archive held more than the gateway's listing cap. */
  truncated: boolean
}

export interface RunInputResponse {
  accepted: boolean
  message?: string
  attachments?: string[]
  mentionImages?: string[]
  preview: PendingInputPreview
}

/** Where a message the user sent a subagent went (plan 005's delivery). */
export type SubagentDelivery = 'started' | 'steered' | 'queued'

export interface SubagentInputResponse {
  delivery: SubagentDelivery
  preview: PendingInputPreview
}

export interface ModelRecord {
  modelId: string
  provider?: string
  apiModel?: string
  contextWindow?: number
  defaultMaxTokens?: number
  costPer1mIn?: number
  costPer1mOut?: number
  canReason?: boolean
  /** The kinds of input this listing characterized, each with its answer. A
   *  kind the listing said nothing about is absent from the list — "no" is an
   *  answer only a listing can give. */
  modalities?: { kind: string; supported: boolean }[]
  supportedReasoningEfforts?: string[]
  defaultReasoningEffort?: string
  isDefault?: boolean
  source?: string
  fetchedAt?: string
}

// Per-provider listing status: a provider block can be fresh (source +
// fetchedAt) or missing with a reason (error), and the two must not collapse
// into "no models".
export interface ModelProviderStatus {
  provider: string
  source?: string
  fetchedAt?: string
  error?: string
}

export interface ModelCatalogListing {
  records: ModelRecord[]
  status?: ModelProviderStatus[]
  /** The endpoint each provider defaults to, keyed by provider id. */
  providerBaseUrls?: Record<string, string>
}

export interface TaskBoardCard {
  id: string
  column: string
  status: string
  kind?: string
  title: string
  sessionId?: string
  channelId?: string
  ownerAgent?: string
  progress: number
  updatedAt: number
  createdAt: number
  blockedReason?: string
  workspacePath?: string
  repositoryPath?: string
  runId?: string
}

export interface TaskBoard {
  columns: Record<string, TaskBoardCard[]>
  records: TaskBoardCard[]
}

// One switch covers reading stored memories, generating new ones, and the
// memories_* tools (plan 205 §3.1).
export interface MemorySettings {
  enabled: boolean
}

export interface SessionContextBudget {
  limitTokens?: number
  usedTokens?: number
  totalItems?: number
  usedItems?: number
}

export interface SessionContextItem {
  sourceId?: string
  layer?: string
  title?: string
  content?: string
  priority?: number
  estimatedTokens?: number
  pinned?: boolean
  ttlSeconds?: number
  lastUsedAt?: string
  debugReason?: string
}

export interface SessionContextProvenance {
  sourceId?: string
  included?: boolean
  reason?: string
  estimatedTokens?: number
}

export interface SessionToolResultSpill {
  sessionId?: string
  runId?: string
  toolName?: string
  callId?: string
  path?: string
  originalBytes?: number
  omittedBytes?: number
  totalLines?: number
  createdAtUtc?: string
}

export interface SessionContextTimelineEntry {
  kind?: string
  sessionId?: string
  runId?: string
  createdAtUtc?: string
  trigger?: string
  strategy?: string
  reason?: string
  summarySource?: string
  boundaryId?: string
  replacedItems?: number
  windowNumber?: number
  summary?: string
  tokensBefore?: number
  tokensAfter?: number
  reactive?: boolean
  toolName?: string
  callId?: string
  path?: string
  originalBytes?: number
  omittedBytes?: number
  totalLines?: number
}

export interface SessionContextDebug {
  sessionId?: string
  mode?: string
  budget?: SessionContextBudget
  contextPressure?: string
  generatedAt?: string
  itemCount?: number
  topItems?: SessionContextItem[]
  provenanceCount?: number
  evictionCount?: number
  topEvictions?: SessionContextProvenance[]
  toolResultSpillCount?: number
  toolResultSpills?: SessionToolResultSpill[]
  contextTimeline?: SessionContextTimelineEntry[]
  runId?: string
  items?: SessionContextItem[]
  provenance?: SessionContextProvenance[]
  evictionDetails?: SessionContextProvenance[]
  modelContextTokens?: number
  effectiveContextTokens?: number
  availableWindowTokens?: number
  reserveTokens?: number
  warningThresholdTokens?: number
  remainingContextTokens?: number
  conversationTokens?: number
  projectedContextTokens?: number
  /** The live gauge's percent left before auto-compaction, the same number
   *  the composer ring (100 − percentLeft) draws from. */
  percentLeft?: number
  tokenAttribution?: Record<string, unknown>
  windowNumber?: number
  activeBoundaryId?: string
  compactAudit?: Record<string, unknown>
  compactDiff?: Record<string, unknown>[]
  compactExport?: Record<string, unknown>
}

export interface SubagentHistoryRecord {
  taskId?: string
  agentId?: string
  runId?: string
  parentRunId?: string
  parentToolCallId?: string
  taskIndex?: number
  executionId?: string
  workerSessionId?: string
  sessionId?: string
  task?: string
  status?: string
  output?: string
  error?: string
  startedAt?: number
  updatedAt?: number
  finishedAt?: number
}

export interface SessionEventPage {
  sessionId: string
  events: import('./forebrainGatewayRuntime').ForebrainRunEvent[]
  nextCursor: number
  highWater: number
  hasMore: boolean
  schemaVersion: number
}

export interface SlashCommandRecord {
  canonicalName: string
  name: string
  description: string
  category: string
  argumentHint: string
  actionKind: string
  allowedModes: string[]
  supportsInlineArgs: boolean
  availableDuringRun: boolean
  availableInSideConversation: boolean
  visibility: string
}

export interface PermissionRuleValue {
  toolName: string
  ruleContent?: string
  commandPrefix?: string[]
  command?: string
  bypassSandbox?: boolean
}

export interface PermissionRuleRecord {
  source: string
  behavior: string
  toolName: string
  ruleContent?: string
  /** The rule exactly as stored; removing a listed rule sends this back. */
  rule: PermissionRuleValue
}

export interface PermissionRulesResponse {
  mode: string
  rules: PermissionRuleRecord[]
}

export interface PermissionDecision {
  behavior: string
  mode?: string
  reason?: string
  matchedRule?: {
    behavior?: string
    source?: string
    value?: { toolName?: string; ruleContent?: string }
  }
}

/** One tool the active primary agent's runtime exposes to the model. */
export interface ToolMetaRecord {
  name: string
  description?: string
  category?: string
  readOnly?: boolean
  destructive?: boolean
  concurrencySafe?: boolean
  interruptBehavior?: string
  alwaysLoad?: boolean
  inputSchema?: unknown
  mcpServer?: string
}

/**
 * One server's startup state, as the gateway reports it.
 *
 * These are the four states the runtime distinguishes. They are not a nuance of
 * the configured record above: "connecting", "error" with a reason, and
 * "cancelled" because the operator skipped the server are three different
 * answers to "why are its tools missing", and a UI that collapses them into
 * "not connected" leaves the reader with no way to tell.
 */
export type McpConnStatus = 'unknown' | 'connecting' | 'connected' | 'error' | 'cancelled' | 'disconnected'

export interface McpServerRecord {
  name: string
  transport?: string
  urlSet?: boolean
  oauthConfigured?: boolean
  oauthOverlay?: boolean
  officialUrl?: boolean
  scope?: string
  /**
   * Present only when the gateway had a runtime view to report.
   *
   * A state this client does not know is still a state: the vocabulary belongs
   * to the runtime, and a closed union here would make a server-side addition a
   * compile error instead of a row the UI renders as itself.
   */
  connStatus?: McpConnStatus | (string & {})
  /** The server's own failure text, kept verbatim. */
  error?: string
  toolCount?: number
  /** The run cannot do without this server's tools. */
  required?: boolean
  authStatus?: string
  generation?: string
  pending?: boolean
  /** The config file the entry came from. */
  source?: string
  /** False for a server the agent's disable store kept out of this session:
   * it was never started and has no tools. */
  running?: boolean
  /** True when a new session will leave the server out. */
  disabledNextSession?: boolean
  /** The tools this session's frozen table actually exposes, one entry per
   * mcp__<server>__<tool> attribution, each with its parameter table. */
  tools?: McpToolSummary[]
}

/** One row of a tool's parameter table; nested object properties are children. */
export interface McpToolParam {
  name: string
  type?: string
  description?: string
  required?: boolean
  enum?: string[]
  default?: string
  children?: McpToolParam[]
}

export interface McpToolSummary {
  name: string
  description?: string
  params?: McpToolParam[]
}

/**
 * The three layers an MCP entry can live in — the shared list every primary
 * agent inherits, one primary agent's own list, and a project's file. A higher
 * layer replaces a same-named entry whole.
 */
export type McpLayer = 'global' | 'agent' | 'project'

/** One entry's OAuth block as the read side answers it: a credential the
 * surface may not read comes back as `[REDACTED]`, and sending that placeholder
 * back means "leave it alone". */
export interface McpServerOAuthRecord {
  mode: string
  accessToken: string
  tokenType: string
  clientId: string
  clientSecret: string
  tokenUrl: string
  authorizationUrl: string
  redirectUrl: string
  refreshToken: string
  scopes: string[]
}

/**
 * One MCP entry as a list or a drawer shows it: the whole entry as a client
 * edits it (`readMCPServerWrite`'s fields, so a row can be sent straight back),
 * plus the layer it came from and, when the answering view knows them, what the
 * runtime is doing with it.
 *
 * The runtime half is absent rather than false when a view has no runtime to
 * ask: "we could not ask" and "nothing is running" are different facts.
 */
/** One entry of a project's MCP file that could not be applied, and why. */
export interface McpNotAppliedRow {
  name: string
  reason: string
}

export interface McpServerRow {
  name: string
  /** `stdio` or `streamable_http` — the configured spelling, not the short one
   * a table shows. */
  transport: string
  /** The command line for a stdio entry, the URL for an http one. */
  target: string
  required: boolean
  enabled: boolean
  startupTimeout: number
  requestTimeout: number
  /** Key names travel, values are `[REDACTED]` unless they are a single
   * `${ENV_NAME}` reference. */
  headers: Record<string, string>
  env: Record<string, string>
  inheritParentEnv: boolean
  disableStandaloneSse: boolean
  expectedCommandSha256: string
  defaultToolsApprovalMode: string
  oauth: McpServerOAuthRecord
  scope: McpLayer
  /** What a surface may know about each stored credential (plan 191 §3.3):
   * keyed by its field path (`oauth.client_secret`,
   * `headers.Authorization`), carrying only whether one is set and its last
   * four characters. */
  secrets?: Record<string, SettingsSecretFact>
  /** The config file the entry came from. */
  source?: string
  urlSet?: boolean
  /** An OAuth block this entry has; the exact rule is the runtime's
   * `oauthConfigured`, and this is its answer. */
  oauthConfigured?: boolean
  /** A stored credential overlay exists for this entry. */
  oauthOverlay?: boolean
  /** False for an entry that is configured but not in this session's list: a
   * higher layer shadows it, or the disable store kept it out. */
  running?: boolean
  /** `enabled: false` in the configuration: no session loads it until the file
   * changes, which no local switch can do. */
  disabledByConfig?: boolean
  /** The agent's disable store keeps it out of a new session. */
  disabledNextSession?: boolean
  authStatus?: string
  tools?: McpToolSummary[]
  officialUrl?: boolean
  connStatus?: McpConnStatus | (string & {})
  toolCount?: number
  generation?: string
  pending?: boolean
  error?: string
  /** Project view: the entry's confirmation was recorded. */
  allowed?: boolean
  /** Project view: this project declined the entry. It does not load, and the
   * row keeps a way back — allowing it records a new decision. */
  declined?: boolean
  /** Shared layer: the layer whose same-named entry overrides this one, so this
   * entry does not run. Only `agent` is reported today. */
  shadowedBy?: string
  /** The primary agent that overrides this entry, when `shadowedBy` is
   * `agent`. */
  shadowedByName?: string
  /** Project view: the one-line summary of an entry awaiting confirmation. */
  summary?: string
  /** Project view: the fingerprint of the entry as this row was rendered
   * from it. The per-row 允许 / 拒绝 sends it back so the server records the
   * decision against exactly the entry the operator was shown. */
  fingerprint?: string
}

/** What a create or an update answers: the entry as it now reads on disk. */
export interface McpServerWriteResult {
  ok: boolean
  /** The file that was written. */
  path: string
  scope: McpLayer
  applied: boolean
  removed: boolean
  server: McpServerRow
}

/** What one connection test found. A server that would not connect is a
 * result, not an error: `error` is its own text, verbatim. */
export interface McpTestResult {
  ok: boolean
  toolCount: number
  tools?: Array<{ name: string; description?: string }>
  error?: string
  elapsedMs: number
}

/** Disable (or enable) a server for the next session; the YAML is untouched. */
export async function mcpSetServerDisabled(name: string, disabled: boolean, sessionId?: string) {
  const payload = toSnakeCase({ name, sessionId: sessionId ?? '' })
  const path = disabled ? '/v1/mcp/servers/disable' : '/v1/mcp/servers/enable'
  return postJson<{ ok: boolean; reply: string }, Record<string, string>>(path, payload)
}

/**
 * One language server as the runtime reports it. `state` stays an open
 * vocabulary for the same reason MCP's connection status does: a state this
 * client does not know renders as itself, not as whichever state happens to
 * be the fallback.
 */
export interface LspServerStatus {
  id: string
  displayName?: string
  languages?: string[]
  role: string
  scope: string
  enabled: boolean
  state: string
  command?: string
  binaryPath?: string
  version?: string
  installCommand?: string
  roots?: string[]
  pids?: number[]
  openDocuments?: number
  errors?: number
  warnings?: number
  indexingPercent?: number
  lastError?: string
  logPath?: string
  note?: string
  projectWrites?: string[]
  installing?: boolean
  installLog?: string[]
  installError?: string
}

/** Everything /lsp shows for one runner: the project, the servers, the switches. */
export interface LspSnapshot {
  projectRoot?: string
  trusted: boolean
  featureEnabled: boolean
  toolRegistered: boolean
  recommendationsDisabled: boolean
  recommendationsDisabledReason?: string
  projectNotes?: string[]
  servers: LspServerStatus[]
}

/**
 * One page of the language-server table plus the snapshot's own fields: the
 * same answer the snapshot carries, with the servers cut to the page.
 */
export interface LspSnapshotPage extends ListPageMeta, Omit<LspSnapshot, 'servers'> {
  rows: LspServerStatus[]
}

/** The language-server snapshot the /lsp surfaces render. */
export async function lspSnapshot(sessionId?: string): Promise<LspSnapshot> {
  const params = sessionId ? { sessionId } : undefined
  const data = await api.get<Record<string, unknown>>('/v1/lsp', { params: toSnakeCase(params ?? {}) })
  const snap = toCamelCase(data.data) as unknown as LspSnapshot
  if (!Array.isArray(snap.servers)) snap.servers = []
  return snap
}

/**
 * One page of the settings page's language-server table: searched over the id
 * and the languages the table lists, counted on the server. The snapshot's own
 * fields — the project, the switches, the project-file notes — answer on top of
 * the page, so a caller that showed them still can.
 */
export async function lspPage(query: ListQuery): Promise<LspSnapshotPage> {
  const res = await api.get<Record<string, unknown>>('/v1/lsp', { params: listParams(query) })
  const snap = toCamelCase(res.data) as unknown as Omit<LspSnapshot, 'servers'> & ListPageMeta & {
    servers?: LspServerStatus[]
  }
  return {
    rows: Array.isArray(snap.servers) ? snap.servers : [],
    total: Number(snap.total ?? 0),
    page: Number(snap.page ?? 1),
    pageSize: Number(snap.pageSize ?? query.pageSize),
    projectRoot: snap.projectRoot,
    trusted: Boolean(snap.trusted),
    featureEnabled: Boolean(snap.featureEnabled),
    toolRegistered: Boolean(snap.toolRegistered),
    recommendationsDisabled: Boolean(snap.recommendationsDisabled),
    recommendationsDisabledReason: snap.recommendationsDisabledReason,
    projectNotes: Array.isArray(snap.projectNotes) ? snap.projectNotes : [],
  }
}

/** Enable or disable one server; its instances in this project follow. */
export async function lspSetEnabled(id: string, enabled: boolean, sessionId?: string) {
  const payload = toSnakeCase({ id, sessionId: sessionId ?? '' })
  const path = enabled ? '/v1/lsp/servers/enable' : '/v1/lsp/servers/disable'
  return postJson<{ ok: boolean }, Record<string, string>>(path, payload)
}

/** Restart one server's instances in this project. */
export async function lspRestart(id: string, sessionId?: string) {
  return postJson<{ ok: boolean }, Record<string, string>>('/v1/lsp/servers/restart', toSnakeCase({ id, sessionId: sessionId ?? '' }))
}

/**
 * Start the server's install recipe. The gateway answers 202 at once; the
 * command only runs after the user saw it whole and confirmed.
 */
export async function lspInstall(id: string, sessionId?: string) {
  return postJson<{ ok: boolean; started: boolean }, Record<string, string>>('/v1/lsp/servers/install', toSnakeCase({ id, sessionId: sessionId ?? '' }))
}

/** Turn language-server recommendations back on for this agent. */
export async function lspResetRecommendations(sessionId?: string) {
  return postJson<{ ok: boolean }, Record<string, string>>('/v1/lsp/recommendations/reset', toSnakeCase({ sessionId: sessionId ?? '' }))
}

/**
 * Apply the user's answer to one recommendation. The card's buttons and the
 * terminal modal's actions run the same decision.
 */
export async function decideLspRecommendation(id: string, choice: LspRecommendationChoice, sessionId?: string) {
  return postJson<{ ok: boolean }, Record<string, string>>(
    `/v1/lsp/recommendations/${encodeURIComponent(id)}/decision`,
    toSnakeCase({ choice, sessionId: sessionId ?? '' }),
  )
}

/** McpServersResponse is the envelope, including which Runner answered. */
export interface McpServersResponse {
  servers: McpServerRecord[]
  project: McpProjectStatus
  /** 'session' when the caller named a session, 'primary' otherwise. */
  runtimeScope?: string
  runtimeAvailable?: boolean
  generation?: string
  pending?: boolean
}

/** One outbound mcp_status_event: the current generation's servers. */
export interface McpStatusEvent {
  generation?: string
  pending?: boolean
  servers: Array<{
    name: string
    connStatus: McpConnStatus | (string & {})
    transport?: string
    error?: string
    toolCount?: number
    required?: boolean
    generation?: string
  }>
}

export interface McpProjectStatus {
  projectRoot?: string
  pendingReload?: boolean
  overriddenGlobal?: string[]
  notApplied?: Array<{ name: string; reason: string }>
}

/**
 * The three kinds of project (plan 145): 办公创作, 创意编程 and 后台跑批. A
 * project's type decides how its conversations run, and a conversation freezes
 * the type it was born with — so changing a project's type only reaches the
 * sessions opened afterwards.
 */
export type ProjectType = 'office' | 'coding' | 'batch'

/**
 * Why a folder would get the type it would get: inside a Git worktree the
 * default is 创意编程, anywhere else 办公创作. The gateway decides it — the web
 * never repeats the `.git` check.
 */
export type ProjectTypeDefaultSource = 'git_worktree' | 'non_git'

/** One end-of-run notification target of a batch project (plan 151): a channel
 *  kind and the recipient on it. */
export interface TaskNotifyTarget {
  channel: string
  target: string
}

/**
 * How one execution of a batch task stands (plan 149). `pending` is an
 * execution whose first turn has not started yet; `stopped` one a person
 * stopped, which is the only finished state that may be continued.
 */
export type TaskStatus = 'pending' | 'running' | 'stopped' | 'completed' | 'failed'

/** The door a task came in by: a business system, this page, a schedule, or a
 *  channel's conversation. */
export type TaskOrigin = 'api' | 'web' | 'cron' | 'channel'

/** The execution that speaks for a task — its newest one. */
export interface TaskLatestExecution {
  seq: number
  sessionId: string
  status: TaskStatus | (string & {})
  startedAt?: number
  finishedAt?: number
  errorCode?: string
}

/** One row of a batch project's task table (plan 149's list endpoint). */
export interface ProjectTaskRow {
  id: string
  projectId: string
  title: string
  externalRef: string
  origin: TaskOrigin | (string & {})
  originRef: string
  /** Whether the task's own input is already recorded. */
  inputSet: boolean
  createdAt: number
  updatedAt: number
  latest: TaskLatestExecution
  /** How many executions the task has had. */
  executions: number
  /** How many deliverables its newest execution produced. */
  artifacts: number
}

/** The task itself, as one task's detail read names it. */
export interface TaskRecord {
  id: string
  projectId: string
  title: string
  externalRef: string
  origin: TaskOrigin | (string & {})
  originRef: string
  inputSet: boolean
  createdAt: number
  updatedAt: number
}

/** One execution in a task's history list: its number, its session and how it
 *  ended. The workspace is relative to the project root. */
export interface TaskExecutionRow {
  seq: number
  sessionId: string
  status: TaskStatus | (string & {})
  workspaceRel: string
  startedAt?: number
  finishedAt?: number
  errorCode?: string
  errorText?: string
  artifacts: number
}

/** A recipient a project's channels have already spoken to — what the task
 *  notification dialog offers instead of asking for an id nobody knows. */
export interface ChannelTargetRow {
  channel: string
  target: string
  label: string
  lastSeen?: number
}

export interface ProjectRecord {
  id: string
  name: string
  icon: string
  description: string
  instructions: string
  root: string
  projectKey: string
  memoryScope: string
  resourceAccess: boolean
  pinned: boolean
  /** The project's current kind — what a conversation born now would get. */
  projectType?: ProjectType
  /** Whether this batch project's tasks run inside their task boundary
   *  (plans/216). Copied from the install's batch.sandbox_default when the
   *  project is created, and the project's own from then on. Meaningless for
   *  another kind, and meaningless where no sandbox exists. */
  batchSandbox?: boolean
  /** Where a batch project's finished runs are announced. */
  taskNotify?: TaskNotifyTarget[]
  /** The directory the "save to" dialog last uploaded into, relative to the
   * root ('' is the root). */
  lastAttachDir?: string
  createdAt: number
  updatedAt: number
  trustRecorded?: boolean
  /** The persisted trust decision for this project's root (the detail read carries it). */
  trusted?: boolean
  /** The directory's trust decision: 'trusted' | 'untrusted' | 'unknown'. */
  trustLevel?: TrustLevel
  /** True when the project root is no longer an existing directory. */
  missing?: boolean
  /** How many conversations this project holds; the project table's 对话 column. */
  sessionCount?: number
}

/** One directory's persisted trust decision, shared by the terminal and the web. */
export type TrustLevel = 'trusted' | 'untrusted' | 'unknown'

/** One subdirectory in a host-directory listing. */
export interface HostDirEntry {
  name: string
  mtime: number
  /** The primary agent's project when this directory is exactly a project root. */
  project?: { id: string; name: string } | null
  /** True for the forebrain home and anything inside it: not selectable. */
  blocked: boolean
}

/** A directory listing for the folder picker, plus its shortcuts and ancestry. */
export interface HostDirListing {
  path: string
  /** The parent directory; empty at the filesystem root. */
  parent: string
  /** The directory and each of its ancestors up to the filesystem root. */
  ancestors: string[]
  /** The picker's fixed sidebar: home, Desktop, Documents and Downloads. */
  places: Array<{ name: string; path: string }>
  entries: HostDirEntry[]
}

/** One subdirectory of a project directory, for the "save to" dialog. */
export interface ProjectDirEntry {
  name: string
  /** Whether drawing this directory would find anything: a chevron, or none. */
  hasChildren: boolean
}

/** A project directory listing: the relative directory and its subdirectories. */
export interface ProjectDirListing {
  /** The listed directory relative to the project root ('' is the root). */
  path: string
  entries: ProjectDirEntry[]
}

export interface ProjectSessionRecord {
  id: string
  title: string
  updatedAt: number
}

/**
 * One row of a project's conversation table (plan 075): the conversation plus
 * the two facts the table derives — the model it last ran with and how many
 * messages it holds.
 */
export interface ProjectSessionRow {
  id: string
  title: string
  createdAt: number
  updatedAt: number
  /** Empty when the session never pinned a model; the table draws "—". */
  model: string
  /** The visible user and assistant messages, counted on the server. */
  messageCount: number
  /** The conversation's heartbeat, absent when it has none. */
  heartbeat?: { intervalSeconds: number; paused: boolean }
}

/** One row of a project's rule-file table: the directory layer, whose
 * `FOREBRAIN.md` is the file ('' is the project root). */
export interface ProjectRuleFileRow {
  dir: string
  exists: boolean
  sizeBytes?: number
  updatedAt?: number
}

/** One row of a project's permission table: the rule the project's own
 * settings hold, in the shape the agent's permission page shows. */
export type ProjectPermissionRuleRow = PermissionRuleRecord

/** One row of a project's language-server table: pending, allowed and denied
 * entries in one list, since they are one table on the page. */
export interface ProjectLspRow {
  id: string
  /** What the entry would do; empty for an allowed or denied one, which the
   * server only knows by id. */
  summary: string
  status: 'pending' | 'allowed' | 'denied'
  /** The fingerprint of the entry as this row was rendered from it. The
   * per-row 允许 / 拒绝 sends it back so the server records the decision
   * against exactly the entry the operator was shown. */
  fingerprint: string
}

/** One row of a project's channel table. */
export interface ProjectChannelRow {
  kind: string
  labelZh: string
  labelEn: string
  enabled: boolean
  /** A configuration is saved for this kind — the form was filled in once. */
  configured: boolean
  /** The saved fields, keys in the channel's own snake_case spelling and
   * secrets masked with the placeholder. */
  fields: Record<string, unknown>
  /** Which of those keys carry a secret. */
  secretKeys: string[]
  /** `••••` plus the last four characters, per secret key that has a value. */
  secretHints: Record<string, string>
}

/** One row of a project's scheduled-task table: the job as the engine stores
 * it, with what became of its last fire. */
export type CronJobRow = CronJobRecord

/** One row of a scheduled task's run history. */
export type CronRunRow = CronRunRecord

export interface ProjectMcpRecord {
  servers: Array<{ name: string; transport: string; urlSet: boolean; scope: string }>
  overriddenGlobal: string[]
  notApplied: Array<{ name: string; reason: string }>
  pendingConsent: Array<{ name: string; summary: string }>
  /** The project's "always allow" switch, as the toolbar toggle reads it. */
  autoAllow?: boolean
}

/** The project-level language-server view: what <root>/.forebrain/lsp_servers.yaml declares and its per-entry decisions. */
export interface ProjectLspRecord {
  trusted: boolean
  pending: Array<{ id: string; summary: string }>
  allowed: string[]
  denied: string[]
  notes: string[]
  /** The project's "always allow" switch, as the toolbar toggle reads it. */
  autoAllow?: boolean
}

/** One entry of the project servers confirmation's pending answer: the name
 * the answer sends back (an MCP server name or a language-server id), the
 * command or address the dialog shows, and the fingerprint the answer is
 * bound to. */
export interface ProjectServerPendingRow {
  name: string
  detail: string
  fingerprint: string
}

/** The session dialog's one read: both groups of undecided entries and the
 * project's "always allow" switch. */
export interface ProjectServersPending {
  mcp: ProjectServerPendingRow[]
  lsp: ProjectServerPendingRow[]
  autoAllow: boolean
}

/** One checked-or-unchecked row of the dialog's answer. */
export interface ProjectServerChoice {
  name: string
  fingerprint: string
  allow: boolean
}

/** The session dialog's whole answer: every listed entry decided — checked
 * means allowed, unchecked means declined — and the switch with it. */
export interface ProjectServersConsent {
  mcp: ProjectServerChoice[]
  lsp: ProjectServerChoice[]
  alwaysAllow: boolean
}



export interface PermissionExplainRule {
  source?: string
  behavior?: string
  toolName?: string
  ruleContent?: string
  matched?: boolean
  reason?: string
}

export interface PermissionExplainResponse {
  decision: PermissionDecision
  rules?: PermissionExplainRule[]
}

export interface CronJobRecord {
  id: string
  name?: string
  schedule: string
  prompt: string
  deliver?: string
  enabled: boolean
  repeatLimit?: number
  projectId?: string
  runCount?: number
  nextRunAt?: number
  lastRunAt?: number
  lastStatus?: string
  lastError?: string
  /** Stable classifier of the last error, for wording in the viewer's language. */
  lastErrorCode?: string
  lastOutput?: string
  failureStreak?: number
  createdAt?: number
  updatedAt?: number
}

export interface CronRunRecord {
  id: number
  jobId: string
  sessionId?: string
  /** The fire's session holds a transcript; fires recorded before fires became conversations have none. */
  hasConversation?: boolean
  trigger?: string
  status: string
  output?: string
  error?: string
  /** Stable classifier of the error, for wording in the viewer's language. */
  errorCode?: string
  deliveredTo?: string
  startedAt: number
  finishedAt?: number
}

export interface CronJobBody {
  name?: string
  schedule?: string
  prompt?: string
  deliver?: string
  enabled?: boolean
  repeat_limit?: number
  projectId?: string
}

export interface CronPreviewResponse {
  raw: string
  valid: boolean
  kind?: string
  next?: string[]
  error?: string
}

/**
 * The install's scheduled-task settings. RetentionDays is the value in force
 * (the default when the file carries no key), and minDays/maxDays bound what
 * a save may carry — the form checks them before any request.
 */
export interface CronSettings {
  retentionDays: number
  configured: boolean
  defaultDays: number
  minDays: number
  maxDays: number
}

export interface HeartbeatRecord {
  sessionId: string
  agentId?: string
  intervalSeconds: number
  prompt: string
  paused: boolean
  lastFiredAt?: number
  nextRunAt?: number
  /** The conversation's title, on a listed heartbeat; empty when unnamed. */
  sessionTitle?: string
}

export interface HookCommandRecord {
  type?: string
  command?: string
  prompt?: string
  url?: string
  if?: string
  timeout?: number
  shell?: string
}

export interface HookMatcherRecord {
  matcher?: string
  hooks?: HookCommandRecord[]
}

export type HooksSettingsRecord = Record<string, HookMatcherRecord[]>

/**
 * One row of the hooks table (plan 076): one command under one matcher of one
 * event. The two indices locate it inside HooksSettings, which is what an edit
 * or a delete addresses — both write the whole table back.
 */
export interface HookRowRecord {
  event: string
  matcher: string
  /** The hook's command, or its prompt or URL, whichever its kind carries. */
  command: string
  matcherIdx: number
  commandIdx: number
}

/** What the gateway knows about itself for the settings page's runtime tab. */
export interface RuntimeInfo {
  status: string
  /** How many primary agents are configured. */
  agents: number
  home: string
  logsDir: string
  stateDir: string
}

/** What the settings page may know about one credential: whether one is stored
 * and its last four characters — never the value (plan 191 §0.20). */
export interface SettingsSecretFact {
  set: boolean
  last4: string
}

/** GET /api/settings: every drawn setting's value, the credentials' facts, and
 * the two environment facts the page lays itself out from. */
export interface SettingsSnapshot {
  values: Record<string, unknown>
  secrets: Record<string, SettingsSecretFact>
  meta: {
    /** False on a machine with no usable sandbox: one posture, nothing to pick. */
    approvalPresetsVisible: boolean
    /** Whether Claude Code is installed: the interop switch is shown only then. */
    claudeCodeAvailable: boolean
    /** The handoff prompt's 恢复默认 button restores this text. */
    builtinHandoffPrompt: string
  }
}

/**
 * One model's capability data, as the add/edit form's advanced section edits
 * it. Every field is optional: an absent one is the catalog's own value, which
 * is what makes "the same as the default" storable without copying it.
 */
export interface LlmModelCaps {
  images?: boolean
  pdf?: boolean
  video?: boolean
  audio?: boolean
  reasoning?: boolean
  reasoningOff?: boolean
  /** The thinking levels this model accepts, when its source does not list
   *  them itself. */
  efforts?: string[]
  /** The level a request gets when none is pinned. */
  defaultEffort?: string
  contextWindow?: number
  maxOutput?: number
}

/** What the gateway's capability lookup answers for a form whose values may not
 *  be stored yet: the catalog's values plus the levels a source listed. */
export interface LlmModelCatalogCaps extends LlmModelCaps {
  /** False when no source lists this model's levels: the form offers the
   *  checkboxes instead. */
  effortsKnown: boolean
  /** Which source answered ('chatgpt', 'volcengine', 'modelsdev'). */
  effortsSource?: string
  /** The catalog entry the values came from ('' when nothing describes this
   *  name — a model only the built-in model table knows included), so the
   *  form can show what it matched. */
  catalogId?: string
  /** Every level the client that sends this row's requests can put on the wire
   *  (turn.SendableEfforts): what the boxes may offer for a model no source
   *  describes. Null when the protocol carries no effort parameter; absent
   *  only from an answer that predates it, which the form reads as "every level". */
  sendableEfforts?: string[] | null
}

/** One pin the API sends: a machine kind, and the name it applies to. */
export interface LlmModelPinRef {
  kind: string
  name?: string
}

/** One row of the install-wide models table (plan 265). */
export interface LlmModelRow {
  id: string
  provider: string
  providerName: string
  custom: boolean
  model: string
  /** The vendor listing's readable name for the model (`model_name`), the
   *  wire id when the listing named none. Display only: edits keep `model`. */
  modelName?: string
  baseUrl: string
  apiPath: string
  /** 「自定义协议」: requests go to the base URL as stored, no path appended. */
  urlVerbatim: boolean
  /**
   * May the agent pick this row for a subagent on its own (plan 283)? Closed by
   * default; a model the user picks themselves never needs it.
   */
  subagentAllowed: boolean
  protocol: string
  endpoint: string
  /** The provider this row says its model's official data lives under (owner
   *  2026-11-16); absent means "match the model name alone". Never sent with a
   *  request. */
  catalogProvider?: string
  /** The catalog entry this row's `catalogCaps` came from ('' for a model
   *  nothing describes, a model only the built-in model table knows
   *  included). */
  catalogId?: string
  apiKeySet: boolean
  apiKeyLast4?: string
  /** The stored key in plaintext: the edit drawer reveals it. Never logged. */
  apiKey?: string
  loginBacked: boolean
  /** The subscription that wrote the row ('' when added by hand). */
  source?: string
  sourcePlan?: string
  sourceName?: string
  /** How that sign-in stands right now: usable / missing / dead / unreachable. */
  sourceState?: string
  /** Who that sign-in is signed in as; absent when there is no login or no
   *  name to show. The drawer's source card draws it. */
  sourceAccount?: SubscriptionAccount
  /** The source card may offer a sign-out of the row's sign-in. */
  sourceCanLogout?: boolean
  /** The row's request-parameter JSON text, keys verbatim. */
  params?: string
  caps: LlmModelCaps
  /** A source listed this model's thinking levels. */
  effortsKnown: boolean
  catalogCaps: LlmModelCaps
  isDefault: boolean
  /** The agents that name this row as their default model. */
  defaultFor?: string[]
  /** The settings that pin this row by id — a kind plus a name. */
  pinnedBy?: LlmModelPinRef[]
  createdAt: number
}

/** One write: a field left out keeps the stored value on an update. */
export interface LlmModelWrite {
  provider?: string
  model?: string
  baseUrl?: string
  apiPath?: string
  apiKey?: string
  params?: string
  caps?: LlmModelCaps
  urlVerbatim?: boolean
  subagentAllowed?: boolean
  /** The provider a custom model's official data lives under; '' clears it,
   *  omitted keeps it. */
  catalogProvider?: string
}

/** One entry of the list every model picker reads (`/api/llm-models/choices`). */
export interface LlmModelChoice {
  id: string
  provider: string
  providerName: string
  model: string
  /** The vendor listing's readable name, the wire id when it named none. */
  modelName?: string
  baseUrl: string
  apiPath: string
  endpoint: string
  label: string
  efforts: string[]
  /** The level this row itself is configured with (`default_effort`, plan 300).
   *  A picker that overrides one type's level shows it as what the row gets
   *  when it names none (plan 299); absent or empty means the row has no
   *  configured default. */
  defaultEffort?: string
  supportsImages: boolean
}

/** One endpoint a built-in provider serves, as the form offers it. */
export interface LlmProviderEndpoint {
  name: string
  baseUrl: string
  apiPath: string
}

/** One entry of the form's provider picker. */
export interface LlmProviderOption {
  id: string
  name: string
  loginBacked: boolean
  endpoints: LlmProviderEndpoint[]
}

/** `GET /api/llm-providers`: the built-in registry in display order, the
 *  protocols any model can speak, and the id the custom entry carries. */
export interface LlmProvidersListing {
  providers: LlmProviderOption[]
  protocols: { apiPath: string; name: string }[]
  customId: string
}

/** Who a stored sign-in belongs to, read locally from the credential: the
 *  identity the person recognizes, the plan or organization beside it, and two
 *  honesty flags — `envKey` (the environment provides this sign-in, so it
 *  cannot be removed here) and `sharedPath` (the login file belongs to another
 *  program, which the same sign-in also logs in). */
export interface SubscriptionAccount {
  name: string
  detail?: string
  envKey?: boolean
  sharedPath?: string
  /** When the plan the account holds ends, when the vendor published one
   *  (Start Plan's plan end); absent when it published none. */
  planExpiresAt?: string
}

/** One subscription the page can sign in to. */
export interface SubscriptionRow {
  id: string
  name: string
  /** The flows it can drive on a gateway: 'device_code', 'paste_callback'. */
  flows: string[]
  /** usable / missing / dead / unreachable. */
  state: string
  /** Who this machine's stored sign-in is; absent when there is no login, no
   *  name to show, or no capability to read one. */
  account?: SubscriptionAccount
  /** The page may offer a sign-out: the subscription can remove its login, one
   *  is stored, and the environment is not the one holding it. */
  canLogout?: boolean
  /** Why this sign-in's offers list is empty when it is an answer of its own
   *  (no plan on the account, every model's quota spent): the sentence the
   *  flow shows in place of the empty picker. Absent when there is nothing to
   *  explain. */
  offersNote?: string
}

/** One allowance a plan meters: the share left, whether the window is unlimited
 *  on this plan, and when it refills (an RFC 3339 moment, absent when the vendor
 *  published none). */
export interface SubscriptionUsageWindow {
  /** 'interval' (the rolling window) or 'weekly'. */
  kind: string
  remaining_percent?: number
  unlimited: boolean
  resets_at?: string
}

/** One model's balance in a plan that meters each model on its own (the
 *  Start Plan's daily token buckets). The share is the remaining one. */
export interface SubscriptionUsageModel {
  /** The wire id the vendor meters the model under. */
  model: string
  /** The vendor's own display name for it; absent when it published none. */
  name?: string
  /** The share of the allowance the model still has; absent when the vendor
   *  published no total to take the share of. */
  remaining_percent?: number
  remaining_units?: number
  total_units?: number
  /** When the model's allowance refills (an RFC 3339 moment, absent when the
   *  vendor published none). */
  resets_at?: string
}

/** A plan's remaining allowance. supported=false for a sign-in that meters
 *  nothing — the page then shows the account alone. */
export interface SubscriptionUsage {
  supported: boolean
  /** A login is stored: without one there is no meter to paint. */
  signedIn?: boolean
  /** The model family the numbers belong to, when the vendor names one. */
  model?: string
  windows: SubscriptionUsageWindow[]
  /** The per-model balances of a plan that meters each model on its own; empty
   *  for a plan that meters windows instead. */
  models?: SubscriptionUsageModel[]
}

/** One model a finished sign-in unlocked. */
export interface SubscriptionOffer {
  plan: string
  planName: string
  provider: string
  model: string
  /** The vendor's own name for `model`; absent when its listing named none, in
   *  which case the page shows the wire id. */
  name?: string
  baseUrl: string
  apiPath: string
  endpoint: string
  contextWindow?: number
  /** The listing's own answers about the kinds of input the model takes: every
   *  kind it characterized, each with its answer. A kind it said nothing about
   *  is absent — "no" is an answer only a listing can give. */
  modalities?: { kind: string; supported: boolean }[]
  /** The output budget the listing declares: how many tokens the model answers
   *  with at most. Absent when the listing named no budget. */
  maxOutputTokens?: number
  /** The thinking levels the listing offers, in wire order and without "none":
   *  turning thinking off is `reasoningOff`, not a level. Absent when the
   *  listing named none. */
  efforts?: string[]
  /** The level the listing marks as its default; absent when it names none. */
  defaultEffort?: string
  /** Whether the listing offers a mode that turns thinking off entirely.
   *  Absent when the listing said nothing either way — "no" is an answer only a
   *  listing can give. */
  reasoningOff?: boolean
  /** Whether the model calls tools. Absent when the listing said nothing about
   *  it, which is not the same answer as a false one. */
  supportsToolCall?: boolean
  /** Whether the model searches the web itself. */
  supportsNativeWebSearch?: boolean
  /** Whether the model takes a system message in the middle of a
   *  conversation. */
  supportsMidConversationSystem?: boolean
  /** Whether the model answers in a JSON schema. */
  supportsJsonSchemaOutput?: boolean
  default: boolean
  /** This install already holds a row for this model: the picker opens on it,
   *  the way the terminal's models page does, instead of on the vendor's own
   *  first row. */
  held: boolean
  /** The vendor's list is a shipped table rather than its own endpoint. */
  fromStaticList: boolean
  /** This plan's row carries an API key the user pastes from the vendor's
   *  console: the sign-in proves the plan, and no API hands the key over. */
  needsKey: boolean
}

/** One row of the variables table. The value never comes back: only whether one
 *  is set and its last four characters (plan 265). */
export interface EnvVarRow {
  name: string
  valueSet: boolean
  valueLast4?: string
  updatedAt: number
}

/** One provider a browser can sign in to: a subscription id, as the registry
 *  names it (`chatgpt`, `opencode-go`, and the ones a later plan adds). The
 *  gateway runs the flow — the terminal's /connect cannot, because the browser
 *  is not on the machine the flow would print to or open a window on. */
export type ProviderLoginProvider = string

/** One poll of a running login. `status` only ever moves from pending to one of
 * the two endings; url and userCode appear a beat after the start, and baseUrl
 * arrives with the completion — it is the endpoint the signed-in catalog is
 * served from, ready to write into the provider row. */
export interface ProviderLoginStatus {
  status: 'pending' | 'complete' | 'failed'
  url: string
  userCode: string
  error: string
  baseUrl: string
  /** The flow this login drives: 'device_code' (a code to type on the
   *  authorization page, advanced by polling) or 'paste_callback' (an address
   *  pasted back). The page renders one branch per kind; a gateway that names
   *  none leaves the page on the subscription's own declared flow. */
  flow?: string
  /** Who the just-completed sign-in belongs to, and whether the page may offer
   *  its sign-out — carried by the completing poll (and the start's own
   *  completion answer) so the account bar needs no extra round trip. */
  account?: SubscriptionAccount
  canLogout?: boolean
}

export interface PermissionUpdateBody {
  type: 'addRules' | 'replaceRules' | 'removeRules' | 'setMode'
  destination: string
  behavior?: string
  rules?: PermissionRuleValue[]
  mode?: string
}

export interface ActionRecord {
  id: string
  kind: string
  status: string
  payloadJson: string
  answerJson?: string
  createdAt: number
  updatedAt: number
  permissionSuggestion?: import('./approvalSuggestions').PermissionSuggestionRecord | null
  // Set when a subagent raised the approval rather than the primary agent.
  // Several fanout children can be waiting at once, so the card says which one.
  agentId?: string
  subagentType?: string
  sessionId?: string
}

export interface RequestPermissionsResponse {
  permissions: Record<string, unknown>
  scope: 'turn' | 'session'
}

export interface ActionApprovalBody {
  reason?: string
  update?: PermissionUpdateBody
  clearContext?: boolean
  /** The reply choice the endpoint resolves: an option the engine offered
   *  (ApprovalDecisionName), `deny` — a refusal in the user's own words,
   *  a choice no option list carries (plan 129's refuse-with-words) — or
   *  `clarify`: an asked form's「和它聊聊」, refused with the engine's clarify
   *  instruction so the turn carries on. */
  decision?: import('./approvalSuggestions').ApprovalDecisionName | 'deny' | 'clarify'
  execpolicyAmendment?: string[]
  requestPermissionsResponse?: RequestPermissionsResponse
  /**
   * Approve an office plan as "keep the plan only" (plan 148/153): the plan
   * file stays as the deliverable and nothing is executed. Sent as
   * `plan_only`; the engine refuses it on any other kind of gate.
   */
  planOnly?: boolean
  /**
   * Approve a coding or office plan by handing it to another model (plan 283):
   * the primary agent dispatches one executor subagent on this configured row,
   * which implements the plan in its own git worktree, or in place when the project has no repository. The engine refuses it on
   * any other kind of gate, and never together with `clearContext` or
   * `planOnly`.
   */
  handOffModel?: { id: string; provider: string; model: string; effort?: string }
}

/** One model a pending exit-plan approval may be handed to for a review. */
export interface PlanReviewModelOption {
  /** The configured row this offer is; two rows of one provider/model differ
   * by it alone, and it is what the request names back. */
  id?: string
  provider: string
  model: string
  /** The vendor listing's readable name for the model (`model_name`); display
   *  only, the wire id when the listing named none. Identity keeps `model`. */
  modelName?: string
  current?: boolean
  /** Where this row's requests go — shown under the name so two rows of one
   * provider/model are telling apart; never compared. */
  endpoint?: string
  /** The thinking levels this row offers, in the one order every effort picker
   * draws; absent (or empty) means nothing to ask. Picking this model opens the
   * card's second screen on them. */
  efforts?: string[]
  /** The level this row is configured with: the one that screen opens on and
   * marks with the setting gear; absent when the row configures none. */
  defaultEffort?: string
  /** True for the reviewer the install configured (`agents.plan_reviewer`):
   *  the picker opens on it, so the user who configured one does not pick it
   *  by hand at every approval (plan 320). Absent for every other row, and for
   *  all of them when the setting names no configured model. */
  preferred?: boolean
  /** The reviewer as one line; see planReviewLabel. */
  label?: string
}

/** One completed review a pending exit-plan approval already collected. */
/** How a reviewer is named on a card: the one-line label the engine formats
 *  (`<provider>/<model>`, and for a custom row `<data provider>/<model>`, so
 *  two custom rows of one model read apart — owner 2026-12-14), and — for an
 *  event recorded before the label was carried — `provider/modelName` joined
 *  here, as the card always did. */
export function planReviewLabel(reviewer: { label?: string; provider?: string; model?: string; modelName?: string } | null | undefined): string {
  const own = String(reviewer?.label ?? '').trim()
  if (own) return own
  return [reviewer?.provider, reviewer?.modelName || reviewer?.model].filter(Boolean).join('/')
}

/** The provider a person reads a model's row by, from the three facts an
 *  event carries: a custom row that names the provider whose data describes
 *  its model (`catalog_provider`) is named by that provider, so two custom
 *  rows of one model read apart (owner 2026-12-14); every other row — and an
 *  event recorded before the field was carried — keeps its own provider. */
export function modelDisplayProvider(provider: string | undefined, catalogProvider: string | undefined): string {
  const own = String(provider ?? '').trim()
  const data = String(catalogProvider ?? '').trim().replace(/^\/+|\/+$/g, '')
  if (own.toLowerCase() === 'custom' && data) return data
  return own
}

/** A model's row as one line, `<provider>/<model>`, for an event's payload:
 *  the model's readable name when the listing gave one, the wire id
 *  otherwise, and the data provider in the custom row's place. */
export function modelEventLabel(row: { provider?: string; model?: string; modelName?: string; catalogProvider?: string } | null | undefined): string {
  const shown = String(row?.modelName ?? '').trim() || String(row?.model ?? '')
  return [modelDisplayProvider(row?.provider, row?.catalogProvider), shown].filter(Boolean).join('/')
}

export interface PlanReviewNote {
  provider: string
  model: string
  modelName?: string
  /** The reviewer as one line; see planReviewLabel. */
  label?: string
  text: string
  durationMs?: number
}

/** The latest completed review's conclusion line, shown on a re-submitted
 *  exit-plan approval (plan 382). Absent when there is none. */
export interface PlanReviewVerdict {
  provider?: string
  model: string
  modelName?: string
  /** The reviewer as one line; see planReviewLabel. */
  label?: string
  line: string
}

/** The review a pending exit-plan approval is waiting on, from its events. */
export interface PlanReviewInFlight {
  reviewId: string
  provider?: string
  model: string
  modelName?: string
  /** The reviewer as one line; see planReviewLabel. */
  label?: string
  /** The reviewer subagent's roster key; cancelling it stops the review. */
  agentId?: string
}

/**
 * The typed approval request a session is parked on, as the terminal's
 * overlay sees it. For a parked exit-plan approval it carries the plan
 * itself, the models a review may be handed to, the reviews already
 * collected, and the review currently running.
 */
export interface SessionApprovalRequest {
  actionId: string
  kind: string
  toolName?: string
  planText?: string
  planReviewModels?: PlanReviewModelOption[]
  planReviews?: PlanReviewNote[]
  planReviewActive?: PlanReviewInFlight | null
  /**
   * The conclusion line of the review this re-submitted plan answers: the
   * planner already absorbed that review and resubmitted, so this approval
   * collected none of its own and shows the verdict in their place (plan 382).
   */
  latestReviewVerdict?: PlanReviewVerdict | null
  /**
   * The review "review it again" would continue (plan 283): the review the user
   * asked last and the model that ran it. Absent when there is nothing to
   * continue — the review failed before its subagent existed, or the model is
   * no longer configured.
   */
  previousPlanReview?: {
    reviewId: string
    agentId?: string
    model: PlanReviewModelOption
  } | null
  /**
   * True when this approval may be handed to another model: at least one other model is configured (plan 439: where the project lives no longer decides it).
   */
  handOffAvailable?: boolean
}

export interface ChatSessionRecord {
  id: string
  title: string | null
  createTime: string
  updateTime: string
  source?: string
  /** The project the conversation belongs to; '' on a project-less
   *  workshop task. The drawer's rows carry it. */
  projectName?: string
}

export interface ChatSessionsResponse {
  records: ChatSessionRecord[]
  /** The pager fields a paged drawer request answers with; the workshop
   *  list's legacy answer carries none of them. */
  total?: number
  page?: number
  pageSize?: number
}

/** One conversation's own facts: its title, the project it belongs to when it
 *  belongs to one, and — through that project — whether the directory the
 *  conversation runs in still exists. */
export interface ChatSessionInfo {
  id: string
  title: string
  /** The kind the conversation was born with (plan 145): it is frozen at birth,
   *  so a project edited afterwards keeps this session as it was. */
  projectType?: ProjectType
  project: { id: string; name: string; root?: string; missing?: boolean; lastAttachDir?: string; projectType?: ProjectType } | null
  /** False when this conversation cannot rewind files at all (no project
   *  root, a batch project, or a root directory that is gone): only the
   *  conversation itself can be rewound. */
  savepointSupported?: boolean
}

export interface SessionTodosResponse {
  items: { id: string; content: string; status: string; updatedAt: number }[]
}

export interface SessionModeResponse {
  mode: string
  phase?: string
  updatedAt?: number
}

/** One model the conversation may be switched to, with the reasoning levels
 *  the shared catalog reports for it (empty when the model cannot reason). */
export interface SessionModelOption {
  /** The configured row this option is. The same provider/model may be
   *  configured more than once (another base url, api path or key), so this is
   *  what a pick names and what a selection is matched against. */
  id?: string
  provider: string
  /** The provider's display name, when the list carries one: a picker shows
   *  「火山方舟」 where the id says `volcengine`. For a custom row that names
   *  the provider whose data describes its model (`catalog_provider`) this is
   *  that provider, not 「自定义」, so two custom rows of one model read apart;
   *  `provider` and `label` keep the same split. A pick still stores
   *  `model`/`id`. */
  providerName?: string
  model: string
  /** The vendor listing's readable name for the model (`model_name`), the
   *  wire id when the listing named none. A picker shows this in place of
   *  `model`; a pick still stores `model`/`id`. */
  modelName?: string
  /** The row as one line, `<provider>/<model>`; for a custom row the provider
   *  half is the one whose data describes the model. */
  label: string
  /** The endpoint this row's requests go to: a picker shows the two to tell
   *  twin rows apart. Absent for a login-backed provider. */
  baseUrl?: string
  apiPath?: string
  /** The gateway encodes a model with no reasoning levels as null; older
   *  gateways may omit the field. Both mean there is no effort picker. */
  efforts?: string[] | null
  /** The effort a switch to this row pins when the request names none: the
   *  row's configured effort (the model page's 「思考强度」), '' when it
   *  configures none. Absent from a list that predates the field. */
  defaultEffort?: string
  /** True when the catalog knows this model takes image input; an unknown
   *  model reports false, so a picker marks only what it knows. */
  supportsImages?: boolean
  /** The same answer for the three file kinds beside images, read from the
   *  same catalog entry with the row's own 「支持的输入」 switches laid over it.
   *  A picker that marks modalities marks every one it is told about. */
  supportsPdf?: boolean
  supportsVideo?: boolean
  supportsAudio?: boolean
}

/** The conversation's effective model choice. An empty effort is the explicit
 *  "model default" pin. modelId names the configured row and is absent for a
 *  choice recorded before ids existed, which reads by provider+model. */
export interface SessionModelSelection {
  modelId?: string
  provider: string
  model: string
  effort: string
}

export interface SessionModelResponse extends SessionModelSelection {
  options: SessionModelOption[]
  /** Present when the answer was inherited from the conversation a new chat
   *  was opened from (`from`): the page holds it as the new conversation's
   *  draft, so its first message pins it as that conversation's own row. */
  inheritedFrom?: string
}

export interface SlashCommandsResponse {
  surface: string
  query: string
  options: { duringRun: boolean; sideConversation: boolean }
  records: SlashCommandRecord[]
}

/** One side question a conversation kept (/btw, plan 540), and its answer as
 *  the person read it — a kept answer that wrote tool calls as text carries the
 *  notice that nothing in it ran. `omitted` says the engine reads that answer
 *  back to the next side question as omitted. */
export interface SideExchangeRecord {
  question: string
  answer: string
  omitted?: boolean
}

/** How the engine settled one side question. `answered` with `kept` carries the
 *  text in `response` and joins the conversation's record; every other status
 *  shows `response` as a sentence standing in for an answer (or nothing, for a
 *  withdrawn question) and keeps nothing. */
export interface SideQuestionOutcome {
  id: string
  status: 'answered' | 'synthetic' | 'failed' | 'cancelled' | 'busy'
  question: string
  response: string
  kept: boolean
  toolText?: boolean
}

/** The conversation's side questions as the engine holds them: the kept
 *  exchanges oldest first, and the question still being answered, if any. */
export interface SideQuestionSnapshot {
  exchanges: SideExchangeRecord[]
  inFlight?: { id: string; question: string }
}

/** One peer message waiting for the person's decision (plan 200 §3). The mark
 *  and tone are the identity block's, derived by the gateway. The keys are the
 *  camelCase ones every API response arrives in. */
export interface PeerHeldRow {
  msgId: string
  from?: string
  fromName?: string
  preview?: string
  /** The message itself, the envelope's markup taken off it. */
  peerBody?: string
  cause: string
  heldAtMs: number
  mark: string
  tone: number
}

/** One agent another process hosts, as the drawer lists it. */
export interface PeerAgentRow {
  name: string
  kind?: string
  status?: string
  task?: string
  cwd?: string
  mark: string
  tone: number
  self: boolean
}

/** One agent writing one of the directory's files. */
export interface PeerFileAgent {
  name: string
  mark: string
  tone: number
  self: boolean
}

/** One file being edited under the conversation's directory. */
export interface PeerFileRow {
  dir: string
  name: string
  agents: PeerFileAgent[]
  lastMs: number
  clash: boolean
}

/** The peer drawer's payload. Only `other` is paged; `sameTree` is short. */
export interface PeerDirectoryResponse {
  held: PeerHeldRow[]
  files: PeerFileRow[]
  sameTree: PeerAgentRow[]
  other: PeerAgentRow[]
  otherTotal: number
}

export interface MentionCandidate {
  path: string
  isDir: boolean
}

export interface MentionSearchResponse {
  query: string
  records: MentionCandidate[]
}

/**
 * Result of accepting an @ mention. The server owns these semantics so the web
 * composer and the terminal composer behave identically: a picked file becomes
 * a bare path, a picked image is attached instead of named, and a picked
 * directory keeps the token open for drill-down.
 */
export interface MentionAcceptResponse {
  draft: string
  /** Cursor position after the replacement, as a rune offset. */
  cursor: number
  /** Workspace-relative path to attach, set only for image selections. */
  imagePath?: string
  keepOpen: boolean
}

export interface ToolAuditRow {
  /** The id of the tool-call event this row is projected from. */
  id: string
  runId: string
  sessionId: string
  toolName: string
  detailJson: string
  createdAt: number
}


/** What a session spent, in the figures /status reports. */
export interface SessionCostSummary {
  sessionId: string
  /** Everything the requests sent: uncached input plus cache reads and writes. */
  inputTokens: number
  outputTokens: number
  cacheRead: number
  cacheWritten: number
  uncached: number
  requests: number
  cacheHitPercent: number
  /** Completion tokens per second of model-call time; 0 when no run recorded a time. */
  outputTokensPerSecond: number
  /** The model-call time the rate's denominator came from, in milliseconds. */
  generationMs: number
  toolCalls: number
  byTool: Record<string, number>
}

export interface SessionSubagentHistoryResponse {
  sessionId: string
  records: SubagentHistoryRecord[]
}

export interface RunSubagentsResponse {
  runId: string
  runs: Record<string, unknown>[]
  records: SubagentHistoryRecord[]
}

export interface RewindFile {
  path: string
  added: number
  removed: number
  changedAfter: boolean
  created: boolean
}

/** One changed path a rewind's file restore cannot cover (too large to
 *  snapshot, under a symlinked directory, over the per-command cap). */
export interface SavepointGap {
  path: string
  reason: string
}

export interface RewindPreview {
  anchorMessageId: number
  anchorText: string
  files: RewindFile[]
  savepointSupported?: boolean
  gaps?: SavepointGap[]
}

export interface RewindResult {
  anchorText: string
  mode: 'both' | 'chat' | 'code'
  restored: string[]
}

/** One file the conversation changed with a file tool (workbench 017 reads it). */
export interface RewindChangedFile {
  path: string
  added: number
  removed: number
  created: boolean
}

export interface SessionMessageSearchRecord {
  sessionId: string
  role: string
  content: string
  createdAt: number
}

export interface ActionAnswerBody {
  answers: { questionId: string; optionIds?: string[]; otherText?: string }[]
}

export interface WorkspaceTreeNode {
  name: string
  path: string
  isDir: boolean
}

export interface WorkspaceTreeResponse {
  path: string
  records: WorkspaceTreeNode[]
}

/**
 * The conversation a file-view request belongs to: a session the workbench has
 * open, or — for a conversation not started yet — the project its composer's
 * pill has chosen. The tree, snippet and @ picker all resolve their root from
 * it, so one of the two is always named.
 */
export interface WorkspaceScope {
  sessionId?: string
  projectId?: string
}

/** A scope as the wire's query params; a file view names at most one of them. */
function workspaceScopeParams(scope?: WorkspaceScope): Record<string, string> {
  const params: Record<string, string> = {}
  if (scope?.sessionId) params.session_id = scope.sessionId
  if (scope?.projectId) params.project_id = scope.projectId
  return params
}

export interface FileUploadResult {
  fileId: string
  /** The name the file was actually saved under (a collision gains " (n)"). */
  name?: string
}

/** What the gateway recorded about an uploaded file. */
export interface FileInfo {
  id: string
  originalName: string
  mediaType: string
}

export type SkillOrigin = 'project' | 'agent' | 'shared' | 'builtin' | 'cross-tool'

export interface SkillRecord {
  name: string
  description: string
  allowedTools?: string
  rootPath?: string
  enabled: boolean
  /** Which layer owns this row: project, agent, shared, builtin, cross-tool. */
  origin?: SkillOrigin
  /** True when the row belongs to the layer the listing page manages. */
  editable?: boolean
  downloadUrl?: string
  /** Directories offering the same name that this row takes precedence over. */
  shadows?: string[]
  /** The current published version, 0 when the row carries no version history. */
  version?: number
  /** draft | published | pending, or '' for an unversioned skill. */
  state?: string
  /** Upstream has moved since the current version was recorded. */
  update?: SkillUpdateInfo
  /** A row that exists only as a draft: nothing loads until it is published. */
  draftOnly?: boolean
}

/** One published version's metadata, as the manifest records it. */
export interface SkillVersionRecord {
  v: number
  at: string
  kind: string
  source?: string
  upstreamRev?: string
  note?: string
  stat?: { files: number; added: number; removed: number }
}

/** The upstream marker on a shared skill that has an update to pull. */
export interface SkillUpdateInfo {
  rev: string
  date?: string
  files?: number
}

/** One skill's draft/version state. */
export interface SkillVersionState {
  name: string
  current: number
  versions: SkillVersionRecord[]
  hasDraft: boolean
  draftBase?: number
  draftDir?: string
  update?: SkillUpdateInfo
}

/** The version state a skill's lifecycle route answers with. */
export interface SkillVersionResponse {
  name: string
  origin?: SkillOrigin
  rootPath?: string
  state: SkillVersionState
}

/** One file's place in a comparison of two snapshots; the one-file answer
 *  (skillDiffFile) also carries the file's unified diff. */
export interface SkillFileDiff {
  path: string
  status: 'added' | 'removed' | 'modified' | 'unchanged'
  added: number
  removed: number
  unifiedDiff?: string
  /** Why a one-file answer has no unifiedDiff. */
  binary?: boolean
  tooLarge?: boolean
}

export interface SkillDiffResponse {
  name: string
  from: string
  to: string
  files: SkillFileDiff[]
}

/** One evaluation configuration's grading for one case. */
export interface WorkshopEvalConfig {
  present: boolean
  passed: number
  total: number
  passRate: number
  output: string
  timeSeconds: number
}

export interface WorkshopEvalCase {
  id: string
  name: string
  prompt: string
  expected: string
  runId: string
  feedback: string
  configs: Record<string, WorkshopEvalConfig>
}

export interface WorkshopEvalIteration {
  name: string
  order: number
  modified: number
  cases: WorkshopEvalCase[]
}

export interface WorkshopEvalsResponse {
  name: string
  workspace: string
  iterations: WorkshopEvalIteration[]
}

export interface WorkshopTriggerQuery {
  query: string
  shouldTrigger: boolean
}

export interface WorkshopTriggerResultRow {
  query: string
  shouldTrigger: boolean
  pass: boolean
  triggerRate?: number
}

export interface WorkshopTriggerResults {
  currentDescription?: string
  currentScore: number
  bestDescription?: string
  bestScore: number
  queries: WorkshopTriggerResultRow[]
}

export interface WorkshopTriggerResponse {
  name: string
  queries: WorkshopTriggerQuery[]
  results: WorkshopTriggerResults | null
}

/** One candidate card the discovery flow renders from the model's reply. */
export interface SkillCandidate {
  name: string
  description: string
  source: string
  installed: boolean
}

export interface SkillInspectResponse {
  skill: {
    name: string
    description: string
    origin: SkillOrigin
    path: string
    allowedTools?: string
  }
  content: string
}

export interface SkillsOverviewResponse {
  installed: SkillRecord[]
  actions: string[]
}

export interface SkillsToggleResponse {
  status: string
  skills: SkillRecord[]
}

export interface SkillInstallResult {
  name: string
  destScope: string
  source: string
  sourceRef: string
  skill?: string
  skillPath: string
  metadata?: SkillRecord
  installed?: Array<{
    name: string
    skillPath: string
    metadata?: SkillRecord
  }>
  count?: number
}

export interface SkillInstallResponse {
  status: string
  taskId: string
  sessionId: string
  installed: SkillInstallResult
}

/** One instruction file as the rules editor reads it. */
export interface RuleFileContent {
  name?: string
  dir?: string
  exists: boolean
  content: string
}

export interface RuleFileSaveResponse {
  bytes: number
  /** Per-file instruction budget in runes the assembler applies on this install. */
  budget: number
  warning?: string
}

/** One row of the rule-file table: the file's name and what is on disk. */
export interface RuleFileSummary {
  name: string
  exists: boolean
  sizeBytes?: number
  updatedAt?: number
}

export interface SkillUploadResponse {
  status: string
  installed: string[]
  skills: SkillRecord[]
}

/** A downloaded archive: the bytes plus the file name the server attached. */
export interface SkillDownloadBlob {
  blob: Blob
  filename: string
}

/** One row of the memory file listing. */
export interface MemoryFileRecord {
  path: string
  sizeBytes: number
  createdAt: number
  updatedAt: number
  core: boolean
  /** The first non-empty line, cut by the server to one table cell. */
  preview?: string
}

export interface MemoryFilesResponse {
  total: number
  page: number
  pageSize: number
  files: MemoryFileRecord[]
}

export interface MemoryFileContent {
  path: string
  content: string
  core: boolean
}

export interface SkillFileRecord {
  path: string
  sizeBytes: number
  modTime: number
  isDir: boolean
}

export interface SkillFilesResponse {
  name: string
  readOnly?: boolean
  files: SkillFileRecord[]
}

export interface SkillFileContent {
  name: string
  path: string
  content: string
  readOnly?: boolean
}

export interface MemoryFilesDeleteResponse {
  ok: boolean
  deleted: number
  results: Array<{ path: string; ok: boolean; error?: string }>
}

export interface SkillMutationResponse {
  status: string
  skill: {
    name: string
    description: string
    source: string
    trust: string
    path: string
    allowedTools?: string
  }
}

export type PrimaryAgentRecord = {
  id: string
  name?: string
  description?: string
  agentDefinition?: string
  workspaceRoot: string
  privateSkillsRoot: string
  sharedSkillsRoots: string[]
  active: boolean
  status?: string
}

export type PrimaryAgentsResponse = {
  activeId: string
  records: PrimaryAgentRecord[]
}

export type AgentRosterRow = {
  id: string
  kind: 'primary' | 'subagent'
  parentId?: string
  label: string
  status: string
  /** Short name of what the agent was dispatched to do; shown on the row. */
  title?: string
  /** The full dispatch prompt, kept for the agent's own view. */
  task?: string
  sessionId?: string
  /** The conversation a subagent ran in — its parent. A primary agent row has
   * none: its own session is the conversation. The client's camel-case
   * interceptor turns the wire's `parent_session_id` into this. */
  parentSessionId?: string
  runId?: string
  /** The title of the conversation this row ran in — a subagent's parent, a
   * primary agent's own session; '' when there is none. */
  sessionTitle?: string
  elapsedSeconds?: number
  tokenCount?: number
  toolCount?: number
  fileCount?: number
}

export type AgentRosterResponse = {
  records: AgentRosterRow[]
}

/** What kind of subagent a row is: a built-in the model may dispatch, one this
 *  primary agent defines itself, or a built-in the system dispatches at its own
 *  occasions and nobody configures. */
export type SubagentKind = 'builtin' | 'custom' | 'shared' | 'system'

/** A subagent's tool tier: reading only, everything an edit may do, the tools
 *  it picks one by one, or none at all. */
export type SubagentTools = 'read_only' | 'edit' | 'pick' | 'none'

/** One row of the subagent page: a subagent as this primary agent configures
 *  it, which is a configuration fact and not a runtime one. */
export interface SubagentConfigRow {
  name: string
  kind: SubagentKind
  description: string
  /** The model the subagent runs on; both empty when it follows the
   *  conversation's model. */
  modelProvider: string
  model: string
  reasoningEffort: string
  /** Where the model above came from: this agent's own subagent configuration,
   *  the install-wide per-type row (`agents.subagent_models.<type>`), or —
   *  empty — the conversation's model. */
  modelSource: 'agent' | 'global' | ''
  tools: SubagentTools
  allowedTools: string[]
  /** This row's own switch; null for a system subagent, which has none. */
  enabled: boolean | null
  /** A built-in whose system prompt this primary agent rewrote. */
  promptOverridden: boolean
  /** The install-wide row a system subagent is dispatched on, when the type has
   *  one — today only the plan reviewer, whose row lives in
   *  `agents.plan_reviewer` (plan 313). Display only: dispatch for a system
   *  subagent is unchanged, and both stay absent when no row is configured or
   *  the stored reference names no row. */
  globalModelLabel?: string
  globalReasoningEffort?: string
}

/** One row as the drawer opens it: the row plus the prompt that will actually
 *  be injected, and — for a built-in or a system subagent — the harness's own
 *  text it restores to. */
export interface SubagentConfigDetail extends SubagentConfigRow {
  systemPrompt: string
  defaultPrompt?: string
}

/** One page of the subagent page's table, with the two switches the toolbar
 *  shows beside it: this agent's own, and the global default it follows until
 *  the agent sets one. */
export interface SubagentConfigPage {
  rows: SubagentConfigRow[]
  total: number
  page: number
  pageSize: number
  switch: boolean
  global: boolean
}

/**
 * What a subagent write carries, in the page's own spelling. A custom subagent
 * is written whole; a built-in takes only the model, the effort, the prompt and
 * the switch, and `resetPrompt` is its "restore the default" — it clears the
 * rewrite and leaves the pinned model alone.
 */
export interface SubagentConfigBody {
  name?: string
  description?: string
  model?: string
  reasoningEffort?: string
  systemPrompt?: string
  tools?: SubagentTools
  allowedTools?: string[]
  enabled?: boolean
  resetPrompt?: boolean
}

/** The route one primary agent's subagents live on; `tail` names the one entry
 *  a write addresses, empty for the list itself. */
function subagentScopedPath(agentId: string, tail: string): string {
  const base = `/agents/primary/${encodeURIComponent(agentId)}/subagents`
  return tail ? `${base}/${encodeURIComponent(tail)}` : base
}

/** The install-wide shared subagent registry's own prefix (plan 314): nobody's
 *  agent, so no path under it carries an agent id. */
const SHARED_SUBAGENTS_PATH = '/agents/subagents/shared'

function sharedSubagentPath(name: string): string {
  return `${SHARED_SUBAGENTS_PATH}/${encodeURIComponent(name)}`
}

/**
 * One public built-in type's install-wide default model row
 * (`agents.subagent_models.<type>`, plan 315), as the settings page edits it. An
 * empty model is "no global default": the type follows the conversation's model
 * until an agent's own entry pins one.
 */
export interface SubagentTypeDefault {
  type: string
  /** The model row id it names; empty when the type has no global row. */
  model: string
  /** The level that overrides the row's own; empty follows the row. */
  reasoningEffort: string
}

/**
 * One install-wide definition as the settings page edits it (plan 314): the row
 * plus the prompt the drawer must show, because saving the form writes every
 * visible field and a form that opened without the prompt would blank it. A
 * shared subagent is a custom one, so it has no original to restore to.
 */
export interface SharedSubagentDetail extends SubagentConfigRow {
  systemPrompt: string
  defaultPrompt?: string
}

/**
 * The shared subagent registry as the settings page reads it (plan 314): the
 * install-wide custom definitions in configuration order, and the per-type
 * default rows beside them. A registry row carries no switch — enablement is per
 * agent, on that agent's own page.
 */
export interface SharedSubagentListing {
  rows: SharedSubagentDetail[]
  types: SubagentTypeDefault[]
}

const api = axios.create({
  baseURL: API_BASE,
  timeout: 600000,
  headers: { 'Content-Type': 'application/json' },
})

export const __apiClient = api

/**
 * The transport seam an embedded surface (the VS Code native webview) swaps at
 * startup. The browser implementations stay the default, and installing one
 * redirects every request and chat socket without touching a call site: the
 * axios pipeline above (read merge, camel-casing, 401 reporting) and the fetch
 * helpers keep running on top of whatever is installed. Only who carries the
 * bytes changes — the reducing, parsing and error shapes are shared.
 */
type ForebrainHttpAdapter = (config: InternalAxiosRequestConfig) => Promise<AxiosResponse>

const browserHttpAdapter: ForebrainHttpAdapter = axios.getAdapter(axios.defaults.adapter)

/** Installs the adapter every axios request rides on; `null` restores the browser's own. */
export function setForebrainHttpAdapter(adapter: ForebrainHttpAdapter | null): void {
  axios.defaults.adapter = adapter ?? browserHttpAdapter
}

const browserFetch: typeof fetch = (...args) => fetch(...args)
let transportFetch = browserFetch

/** Installs the fetch the gateway HTTP helpers ride on; `null` restores the browser's own. */
export function setForebrainFetchTransport(fetchImpl: typeof fetch | null): void {
  transportFetch = fetchImpl ?? browserFetch
}

let chatSocketOpener: ((url: string) => WebSocket) | null = null

/** Installs the chat WebSocket opener; `null` restores the browser's own dial. */
export function setForebrainChatSocketTransport(opener: ((url: string) => WebSocket) | null): void {
  chatSocketOpener = opener
}

/** One chat WebSocket: a browser tab dials the same-origin gateway itself, an
 * embedded surface gets whatever its transport opened. */
export function openForebrainChatSocket(): WebSocket {
  const url = buildBrowserForebrainGatewayChatWsUrl()
  return chatSocketOpener ? chatSocketOpener(url) : new WebSocket(url)
}

/**
 * Reads that are in flight, keyed by the exact request they make. Two pages
 * (or two mounts of one page) asking the same question at the same moment
 * share one answer instead of racing two identical GETs at the gateway.
 *
 * An entry lives exactly as long as its request: it is dropped the moment the
 * answer — or the failure — arrives. This is not a cache. A cache would keep
 * the answer past the request that produced it, and every read on this surface
 * is expected to read.
 */
const inFlightReads = new Map<string, Promise<AxiosResponse>>()

/** One request's identity: the same method over the same path and query. */
function readKey(config: InternalAxiosRequestConfig): string {
  return `${String(config.method ?? 'get').toLowerCase()} ${api.getUri(config)}`
}

/**
 * The transport under this layer. It is resolved from the library's own
 * adapter rather than from the request's: a request's `adapter` is this
 * instance's default merged into it, which is this function — reading it back
 * would send the request to itself.
 */
function sendRequest(config: InternalAxiosRequestConfig) {
  return axios.getAdapter(axios.defaults.adapter)(config)
}

// Reads are merged below the interceptors and above the transport, so every
// caller still runs its own response chain: the camel-case pass writes a
// caller's own copy of the data, and one caller cannot see another's response.
api.defaults.adapter = (config) => {
  const method = String(config.method ?? 'get').toLowerCase()
  // A read that can be aborted is the caller's own: merging would hand its
  // cancellation to everyone who asked the same question.
  if (method !== 'get' || config.signal) return sendRequest(config)
  const key = readKey(config)
  const shared = inFlightReads.get(key)
  if (shared) return shared.then((response) => ({ ...response }))
  const pending = sendRequest(config)
  inFlightReads.set(key, pending)
  const settled = () => {
    if (inFlightReads.get(key) === pending) inFlightReads.delete(key)
  }
  pending.then(settled, settled)
  return pending.then((response) => ({ ...response }))
}

// The browser's gateway session is a cookie, so axios requests carry their
// credentials without any per-request work. A 401 means the session is gone:
// report it so the router can offer the sign-in page again.
api.interceptors.response.use(
  (response) => {
    response.data = toCamelCase(response.data)
    return response
  },
  (error) => {
    if ((error as AxiosError)?.response?.status === 401) reportGatewayUnauthorized()
    return Promise.reject(error)
  },
)

/**
 * Native fetch with the session handling axios has: same-origin requests
 * carry the session cookie automatically, and a 401 is reported to the
 * router. Used where axios does not fit (streams, uploads).
 */
async function gatewayFetch(input: string, init?: RequestInit): Promise<Response> {
  const res = await transportFetch(input, init)
  if (res.status === 401) reportGatewayUnauthorized()
  return res
}

/**
 * The words a failed fetch answered with: the gateway's {"error": …} reply
 * (with the names a batch could not find, when it lists them), or the plain
 * text http.Error writes. Never the raw JSON body.
 */
async function gatewayErrorText(res: Response): Promise<string> {
  return refusalMessage(await res.text()) || `HTTP ${res.status}`
}

/**
 * One write over native fetch, answered as the gateway's camelCased JSON. This
 * exists for the writes whose refusals a page reads as data — a duplicate names
 * its row, a delete names the agents that still default to a model and the
 * settings that pin it, a plan asks which key — because axios unwraps a refusal
 * into an AxiosError whose body the page cannot smell: here the body is parsed
 * into `GatewayHttpError.payload`.
 * A 204 answer (a delete) is `undefined`.
 */
async function sendJSON<T>(method: 'POST' | 'PUT' | 'DELETE', url: string, body?: unknown): Promise<T> {
  const res = await gatewayFetch(`${API_BASE}${url}`, {
    method,
    ...(body === undefined
      ? {}
      : { headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(toSnakeCase(body)) }),
  })
  if (!res.ok) {
    // The raw body, not just its sentence: a refusal names fields the page reads
    // structurally (the row a duplicate names, the keys a plan holds).
    throw new GatewayHttpError(res.status, await res.text())
  }
  const text = (await res.text()).trim()
  if (!text) return undefined as T
  return toCamelCase(JSON.parse(text)) as T
}

/** The file name an attachment header carried, unquoted; empty when absent. */function filenameFromContentDisposition(header: string | null): string {
  if (!header) return ''
  const match = header.match(/filename\*?=(?:UTF-8'')?"?([^";]+)"?/i)
  return match ? decodeURIComponent(match[1]) : ''
}

/** Hand a downloaded archive to the browser's own save flow. */
export function saveSkillDownload(download: SkillDownloadBlob) {
  const url = URL.createObjectURL(download.blob)
  const anchor = document.createElement('a')
  anchor.href = url
  anchor.download = download.filename
  document.body.append(anchor)
  anchor.click()
  anchor.remove()
  URL.revokeObjectURL(url)
}

function postJson<TResponse, TBody>(url: string, body: TBody) {
  return api.post<TResponse>(url, toSnakeCase(body)).then((res) => res.data)
}

// The body is already in the shape the server expects, so it is sent as-is.
function putRaw<TResponse>(url: string, body: unknown) {
  return api.put<TResponse>(url, body).then((res) => res.data)
}

// Sent as-is for the same reason putRaw is: an MCP entry's env and header maps
// carry the operator's own key spellings, and a key rewrite (X-Api-Key →
// x_api_key) would rename a request header.
function postRaw<TResponse>(url: string, body: unknown) {
  return api.post<TResponse>(url, body).then((res) => res.data)
}

/**
 * A GET whose JSON keeps the gateway's own spelling all the way down. The
 * shared interceptor camelCases every key, which is right for a field name and
 * wrong for user data: an MCP entry's `env` and `headers` maps are keyed by the
 * user's own variable names, and renaming `CODEGRAPH_HOME` to `codegraphHome`
 * would send a bogus key back on the next save.
 */
async function getRawJSON<T>(url: string, params: URLSearchParams): Promise<T> {
  const query = params.toString()
  const res = await gatewayFetch(`${API_BASE}${url}${query ? `?${query}` : ''}`)
  if (!res.ok) throw new GatewayHttpError(res.status, await gatewayErrorText(res))
  return (await res.json()) as T
}

/** One tool read through `getRawJSON`. The tool table reads raw because its
 * `input_schema` is not a field name but a document: a parameter called
 * `file_path` has to stay `file_path`, or the required list stops matching the
 * properties and every underscore-named parameter reads as optional. */
function toolMetaFromWire(wire: Record<string, unknown>): ToolMetaRecord {
  const row: ToolMetaRecord = {
    name: String(wire.name ?? ''),
    description: String(wire.description ?? ''),
    category: String(wire.category ?? ''),
    readOnly: wire.read_only === true,
    destructive: wire.destructive === true,
    concurrencySafe: wire.concurrency_safe === true,
    interruptBehavior: String(wire.interrupt_behavior ?? ''),
    alwaysLoad: wire.always_load === true,
  }
  if (wire.input_schema !== undefined) row.inputSchema = wire.input_schema
  if (wire.mcp_server !== undefined) row.mcpServer = String(wire.mcp_server)
  return row
}

/** One MCP row read through `getRawJSON`: the wire's snake_case field names,
 * translated here and only here, with the user-keyed maps (`env`, `headers`)
 * passed through untouched. */
function mcpRowFromWire(wire: Record<string, unknown>): McpServerRow {
  const text = (key: string): string => String(wire[key] ?? '')
  const flag = (key: string): boolean => wire[key] === true
  const record = (key: string): Record<string, string> => {
    const value = wire[key]
    if (!value || typeof value !== 'object') return {}
    return Object.fromEntries(Object.entries(value as Record<string, unknown>).map(([name, entry]) => [name, String(entry ?? '')]))
  }
  const oauth = (wire.oauth ?? {}) as Record<string, unknown>
  const row: McpServerRow = {
    name: text('name'),
    transport: text('transport'),
    target: text('target'),
    required: flag('required'),
    enabled: flag('enabled'),
    startupTimeout: Number(wire.startup_timeout ?? 0),
    requestTimeout: Number(wire.request_timeout ?? 0),
    headers: record('headers'),
    env: record('env'),
    inheritParentEnv: flag('inherit_parent_env'),
    disableStandaloneSse: flag('disable_standalone_sse'),
    expectedCommandSha256: text('expected_command_sha256'),
    defaultToolsApprovalMode: text('default_tools_approval_mode'),
    oauth: {
      mode: String(oauth.mode ?? ''),
      accessToken: String(oauth.access_token ?? ''),
      tokenType: String(oauth.token_type ?? ''),
      clientId: String(oauth.client_id ?? ''),
      clientSecret: String(oauth.client_secret ?? ''),
      tokenUrl: String(oauth.token_url ?? ''),
      authorizationUrl: String(oauth.authorization_url ?? ''),
      redirectUrl: String(oauth.redirect_url ?? ''),
      refreshToken: String(oauth.refresh_token ?? ''),
      scopes: Array.isArray(oauth.scopes) ? oauth.scopes.map(String) : [],
    },
    scope: text('scope') as McpLayer,
  }
  // The credential facts a surface may know: set + last four, keyed by field
  // path, never the value itself.
  if (wire.secrets && typeof wire.secrets === 'object') {
    row.secrets = Object.fromEntries(
      Object.entries(wire.secrets as Record<string, unknown>)
        .filter(([, entry]) => entry && typeof entry === 'object')
        .map(([path, entry]) => {
          const fact = entry as { set?: unknown; last4?: unknown }
          return [path, { set: fact.set === true, last4: String(fact.last4 ?? '') }]
        }),
    )
  }
  // The runtime half exists only on a view that could ask a runner; a field
  // the answer never carried stays absent rather than false.
  if ('source' in wire) row.source = text('source')
  if ('url_set' in wire) row.urlSet = flag('url_set')
  if ('oauth_configured' in wire) row.oauthConfigured = flag('oauth_configured')
  if ('oauth_overlay' in wire) row.oauthOverlay = flag('oauth_overlay')
  if ('running' in wire) row.running = flag('running')
  if ('disabled_by_config' in wire) row.disabledByConfig = flag('disabled_by_config')
  if ('disabled_next_session' in wire) row.disabledNextSession = flag('disabled_next_session')
  if ('auth_status' in wire) row.authStatus = text('auth_status')
  if (Array.isArray(wire.tools)) row.tools = wire.tools as McpToolSummary[]
  if ('official_url' in wire) row.officialUrl = flag('official_url')
  if ('conn_status' in wire) row.connStatus = text('conn_status')
  if ('tool_count' in wire) row.toolCount = Number(wire.tool_count ?? 0)
  if ('generation' in wire) row.generation = text('generation')
  if ('pending' in wire) row.pending = flag('pending')
  if ('error' in wire) row.error = text('error')
  if ('allowed' in wire) row.allowed = flag('allowed')
  if ('declined' in wire) row.declined = flag('declined')
  if ('shadowed_by' in wire) row.shadowedBy = text('shadowed_by')
  if ('shadowed_by_name' in wire) row.shadowedByName = text('shadowed_by_name')
  if ('summary' in wire) row.summary = text('summary')
  if ('fingerprint' in wire) row.fingerprint = text('fingerprint')
  return row
}

/** One channel row read through `getRawJSON`: the wire's snake_case field
 * names, translated here and only here, with the `fields` map passed through
 * untouched because its keys are the channel's own (`app_id`, `app_secret`). */
function projectChannelRowFromWire(wire: Record<string, unknown>): ProjectChannelRow {
  const fields = (value: unknown): Record<string, unknown> =>
    value && typeof value === 'object' && !Array.isArray(value) ? { ...(value as Record<string, unknown>) } : {}
  const hints: Record<string, string> = {}
  for (const [key, value] of Object.entries(fields(wire.secret_hints))) {
    hints[key] = String(value ?? '')
  }
  return {
    kind: String(wire.kind ?? ''),
    labelZh: String(wire.label_zh ?? ''),
    labelEn: String(wire.label_en ?? ''),
    enabled: wire.enabled === true,
    configured: wire.configured === true,
    fields: fields(wire.fields),
    secretKeys: Array.isArray(wire.secret_keys) ? wire.secret_keys.map(String) : [],
    secretHints: hints,
  }
}

/**
 * The route set one MCP layer's writes land on: the shared layer's routes carry
 * no id, a primary agent's carry its id, a project's carry the project's.
 */
function mcpScopedPath(scope: McpLayer, id: string, tail: string): string {
  if (scope === 'agent') return `/agents/primary/${encodeURIComponent(id)}/mcp/${tail}`
  if (scope === 'project') return `/v1/projects/${encodeURIComponent(id)}/mcp/${tail}`
  return `/v1/mcp/${tail}`
}

/** One running background process as the processes panel lists it (plan 520).
 *  Only running processes are listed; a stop's reason, when one was given,
 *  arrives as `killReason`. */
export interface ProcessRecord {
  id: number
  pid: number
  command: string
  workDir: string
  session: string
  log: string
  running: boolean
  startedMs: number
  exitCode: number
  exitSignal: number
  logBytes: number
  killReason?: string
}

/** The bounded log tail of one process (GET /api/v1/processes/:id/log): at
 *  most 2000 lines and 64 KiB read from the end of the file. */
export interface ProcessLogRecord {
  id: number
  command: string
  session: string
  log: string
  running: boolean
  bytes: number
  tail: string
  lines: number
  truncated: boolean
  note?: string
}

export const forebrainApi = {
  primaryAgents() {
    return api.get<PrimaryAgentsResponse>('/agents/primary').then((res) => res.data)
  },

  primaryAgentSwitch(agentId: string) {
    return postJson<PrimaryAgentsResponse, { agentId: string }>('/agents/primary/switch', { agentId })
  },

  /** The unified definition create (P3): primary absent or true is a primary
   *  agent; primary false is an install-wide subagent definition, which
   *  carries the prompt it runs on. */
  createPrimaryAgent(body: {
    id: string
    name?: string
    description?: string
    workspaceRoot?: string
    primary?: boolean
    systemPrompt?: string
  }) {
    return postJson<PrimaryAgentsResponse, typeof body>('/agents/primary', body)
  },

  /**
   * Changes a primary agent's presentation (plan 191 §4.4): the id is the
   * tenant key and never moves; only the display name and the description are
   * editable, from the dropdown's pencil dialog. The answer is the listing,
   * the way every primary-agent write answers.
   */
  primaryAgentUpdate(id: string, body: { name?: string; description?: string }) {
    return putRaw<PrimaryAgentsResponse>(`/agents/primary/${encodeURIComponent(id)}`, body)
  },

  deletePrimaryAgent(id: string) {
    return api.delete<PrimaryAgentsResponse>(`/agents/primary/${encodeURIComponent(id)}`).then((res) => res.data)
  },

  /** The live roster. With a `sessionId` the primary agent's row answers that
   *  conversation's own newest run — its id and whether it is working — which
   *  is how a read-only task page finds the run it may stop (plan 153). */
  agentRoster(sessionId?: string) {
    const sid = String(sessionId ?? '').trim()
    return api
      .get<AgentRosterResponse>('/agents/roster', ...(sid ? [{ params: { session_id: sid } }] : []))
      .then((res) => res.data)
  },

  /** One page of the subagent table: filtered (`running`), searched and
   * ordered longest-running first on the server. Each row names the session it
   * runs in. */
  agentRosterPage(query: ListQuery) {
    return api
      .get<{ records?: AgentRosterRow[] } & ListPageMeta>('/agents/roster', { params: listParams(query) })
      .then((res) => ({
        rows: Array.isArray(res.data?.records) ? res.data.records : [],
        total: Number(res.data?.total ?? 0),
        page: Number(res.data?.page ?? 1),
        pageSize: Number(res.data?.pageSize ?? query.pageSize),
      }))
  },

  primaryAgentCancel(agentId: string) {
    return postJson<{ ok: boolean; cancelled: boolean }, Record<string, never>>(
      `/agents/${encodeURIComponent(agentId)}/cancel`,
      {},
    )
  },

  subagentCancel(id: string) {
    return postJson<{ ok: boolean; cancelled: boolean }, Record<string, never>>(
      `/subagents/${encodeURIComponent(id)}/cancel`,
      {},
    )
  },

  agentsCancelAll() {
    return postJson<{ ok: boolean; main: number; subagents: number }, Record<string, never>>(
      '/agents/cancel-all',
      {},
    )
  },

  /** One page of one primary agent's subagents: its custom ones first, then the
   * built-ins the model may dispatch, then the ones the system dispatches. The
   * search, the `kind` filter, the order and the slice are the server's, and the
   * answer carries the agent's own subagent switch beside the global one. */
  subagentConfigPage(
    agentId: string,
    query: ListQuery & { kind?: SubagentKind | '' },
  ): Promise<SubagentConfigPage> {
    return api
      .get<{ rows?: SubagentConfigRow[]; switch?: boolean; global?: boolean } & ListPageMeta>(
        subagentScopedPath(agentId, ''),
        { params: listParams(query) },
      )
      .then((res) => ({
        rows: Array.isArray(res.data?.rows) ? res.data.rows : [],
        total: Number(res.data?.total ?? 0),
        page: Number(res.data?.page ?? 1),
        pageSize: Number(res.data?.pageSize ?? query.pageSize),
        switch: res.data?.switch === true,
        global: res.data?.global === true,
      }))
  },

  /** One subagent with the prompt it will actually run on. */
  subagentConfig(agentId: string, name: string) {
    return api
      .get<SubagentConfigDetail>(subagentScopedPath(agentId, name))
      .then((res) => res.data)
  },

  /** Create a subagent of this primary agent's own; it goes to the front of the
   * list. The answer names what was written — the page reloads to show it. */
  createSubagentConfig(agentId: string, body: SubagentConfigBody) {
    return postRaw<{ name: string }>(subagentScopedPath(agentId, ''), toSnakeCase(body))
  },

  /** Write one subagent: a custom one whole, or the settings a built-in takes.
   * The name is the entry's identity and comes from the route, so an update
   * never renames. The body is in the file's own spelling — `system_prompt`,
   * `reasoning_effort`, `reset_prompt` — and its values, a prompt or a tool
   * name among them, are never rewritten. */
  updateSubagentConfig(agentId: string, name: string, body: SubagentConfigBody) {
    return putRaw<{ name: string }>(subagentScopedPath(agentId, name), toSnakeCase(body))
  },

  deleteSubagentConfig(agentId: string, name: string) {
    return api
      .delete<{ name: string }>(subagentScopedPath(agentId, name))
      .then((res) => res.data)
  },

  /** One row's switch. The answer is the agent's switch after the write: a row
   * switched on turns the feature on here, and the last row switched off turns
   * it off, so the toolbar reads the server's answer rather than predicting it. */
  setSubagentEnabled(agentId: string, name: string, enabled: boolean) {
    return putRaw<{ switch: boolean }>(`${subagentScopedPath(agentId, name)}/enabled`, { enabled })
  },

  /** This primary agent's own subagent switch, and every row with it. */
  setAgentSubagentSwitch(agentId: string, enabled: boolean) {
    return putRaw<{ switch: boolean }>(`/agents/primary/${encodeURIComponent(agentId)}/subagent-switch`, { enabled })
  },

  /** The install-wide shared subagent registry and the per-type default rows
   *  (plan 314). One definition every primary agent may enable; none of it is
   *  an agent's own, which is why this read takes no agent id. */
  fetchSharedSubagents() {
    return api.get<SharedSubagentListing>(SHARED_SUBAGENTS_PATH).then((res) => ({
      rows: Array.isArray(res.data?.rows) ? res.data.rows : [],
      types: Array.isArray(res.data?.types) ? res.data.types : [],
    }))
  },

  /** Create one shared subagent. The answer is the whole registry, so the page
   *  renders what the server now holds rather than predicting it. */
  createSharedSubagent(body: SubagentConfigBody) {
    return postRaw<SharedSubagentListing>(SHARED_SUBAGENTS_PATH, toSnakeCase(body))
  },

  /** Replace one shared definition whole. The name is the entry's identity and
   *  comes from the route, so an update never renames. */
  updateSharedSubagent(name: string, body: SubagentConfigBody) {
    return putRaw<SharedSubagentListing>(sharedSubagentPath(name), toSnakeCase(body))
  },

  deleteSharedSubagent(name: string) {
    return api.delete<SharedSubagentListing>(sharedSubagentPath(name)).then((res) => res.data)
  },

  /** One public type's install-wide default model row (plans 314, 315): a
   *  configured row id plus the level that overrides the row's own, or both
   *  empty for "no global default". */
  updateSubagentTypeDefault(type: string, body: { model: string; reasoningEffort: string }) {
    return putRaw<SharedSubagentListing>(`${SHARED_SUBAGENTS_PATH}/types/${encodeURIComponent(type)}`, toSnakeCase(body))
  },

  /** The global subagent switch (agents.defaults.enable_subagent), which every
   * primary agent follows until it sets its own. */
  subagentDefaults() {
    return api
      .get<{ enabled?: boolean }>('/agents/defaults/subagents')
      .then((res) => ({ enabled: res.data?.enabled === true }))
  },

  setSubagentDefaults(enabled: boolean) {
    return putRaw<{ enabled: boolean }>('/agents/defaults/subagents', { enabled })
  },

  /** The models this agent may pin a subagent to: the same list the
   * conversation's own model menu offers. */
  subagentModelOptions(agentId: string) {
    return api
      .get<{ options?: SessionModelOption[] }>(`/agents/primary/${encodeURIComponent(agentId)}/model-options`)
      .then((res) => (Array.isArray(res.data?.options) ? res.data.options : []))
  },

  /** The agent's conversations of one purpose: '' the drawer lists — every
   *  conversation across every project, searched and paged on the server —
   * 'workshop' the skill workshop lists whole, the way it always has. The
   * filter is the server's. Omit page for the unpaged window. */
  chatSessions(source: '' | 'workshop' = '', opts?: { page?: number; pageSize?: number; q?: string; projectId?: string }) {
    const params = listParams({
      page: opts?.page ?? 0,
      pageSize: opts?.pageSize ?? 0,
      q: opts?.q,
      source,
      projectId: opts?.projectId,
    })
    return api.get<ChatSessionsResponse>('/chat/sessions', { params }).then((res) => res.data)
  },

  /**
   * One conversation's transcript. No limit is the whole conversation (the
   * subagent worker view and any external consumer); a limit returns the
   * newest page, and `before` — a row id — the page directly above it
   * (plan 173's keyset contract; the response stays a plain array).
   */
  chatMessages(sessionId: string, limit = 0, before?: number) {
    return api
      .get<ChatMessageRecord[]>(`/chat/sessions/${sessionId}/messages`, {
        params: before && before > 0 ? { limit, before } : { limit },
      })
      .then((res) => res.data)
  },

  /**
   * A shell call's full spooled output — the whole text a truncated card's
   * "open the output" drawer page reads (plan 137). `command` is the command
   * as it ran, `text` the uncut output, `spoolOmittedBytes` what was never
   * kept past the spool's cap.
   */
  chatToolOutput(sessionId: string, retrieveId: number): Promise<ChatToolOutput> {
    return api
      .get<ChatToolOutput>(`/chat/sessions/${encodeURIComponent(sessionId)}/tool-output/${encodeURIComponent(String(retrieveId))}`)
      .then((res) => res.data)
  },

  /** The same spooled output, from a subagent's own view of its worker's run. */
  subagentToolOutput(sessionId: string, agentId: string, retrieveId: number): Promise<ChatToolOutput> {
    return api
      .get<ChatToolOutput>(`/chat/sessions/${encodeURIComponent(sessionId)}/subagents/${encodeURIComponent(agentId)}/tool-output/${encodeURIComponent(String(retrieveId))}`)
      .then((res) => res.data)
  },

  /**
   * One page of the files this conversation delivered, in delivery order
   * (plans 146/153). Server-side paged with a total, as every list here is;
   * the card and the run-end frames carry the same rows, so this is the
   * account a reload falls back on.
   */
  /**
   * Opens a delivered file on the gateway host with TUI's native semantics
   * (HTML in the desktop's default browser, images in the OS viewer). Only the
   * registered artifact id travels; the server looks up its own path.
   */
  openSessionArtifactOnHost(sessionId: string, artifactId: string): Promise<void> {
    return api
      .post(`/chat/sessions/${encodeURIComponent(sessionId)}/artifacts/${encodeURIComponent(artifactId)}/open`)
      .then(() => undefined)
  },

  getSessionArtifacts(sessionId: string, opts?: { page?: number; limit?: number }): Promise<ArtifactPage> {
    const params = new URLSearchParams()
    if (opts?.page && opts.page > 0) params.set('page', String(opts.page))
    if (opts?.limit && opts.limit > 0) params.set('limit', String(opts.limit))
    const query = params.toString()
    return api
      .get<ArtifactPage>(`/chat/sessions/${encodeURIComponent(sessionId)}/artifacts${query ? `?${query}` : ''}`)
      .then((res) => res.data)
  },

  /** An archive's directory listing — names and sizes, never an extraction. */
  getArtifactEntries(sessionId: string, artifactId: string): Promise<ArtifactEntries> {
    return api
      .get<ArtifactEntries>(`/chat/sessions/${encodeURIComponent(sessionId)}/artifacts/${encodeURIComponent(artifactId)}/entries`)
      .then((res) => res.data)
  },

  /**
   * A delivered file's bytes, as the renderers that need the whole file read
   * them (docx-preview, SheetJS, the Markdown and text pages). Inline
   * disposition: the gateway serves the bytes, and for an HTML or SVG file it
   * also stamps the sandbox CSP that keeps them an opaque origin.
   */
  async getArtifactContent(sessionId: string, artifactId: string): Promise<ArrayBuffer> {
    const res = await gatewayFetch(
      `/api/chat/sessions/${encodeURIComponent(sessionId)}/artifacts/${encodeURIComponent(artifactId)}/content?disposition=inline`,
    )
    if (!res.ok) throw new GatewayHttpError(res.status, await gatewayErrorText(res))
    return await res.arrayBuffer()
  },

  /**
   * Whether an office document can be drawn as a PDF right now. The gateway
   * converts through LibreOffice and answers 503 `libreoffice_unavailable`
   * when the machine has none — a fact to show, not an error to throw.
   */
  async getArtifactPreviewState(sessionId: string, artifactId: string): Promise<'ready' | 'libreoffice_unavailable'> {
    const res = await gatewayFetch(
      `/api/chat/sessions/${encodeURIComponent(sessionId)}/artifacts/${encodeURIComponent(artifactId)}/preview.pdf`,
      { method: 'HEAD' },
    )
    if (res.status === 503) return 'libreoffice_unavailable'
    if (!res.ok) throw new GatewayHttpError(res.status, await gatewayErrorText(res))
    return 'ready'
  },

  sessionEvents(sessionId: string, params?: { cursor?: number; highWater?: number; limit?: number }) {
    return api
      .get<SessionEventPage>(`/chat/sessions/${encodeURIComponent(sessionId)}/events`, {
        params: {
          cursor: params?.cursor ?? 0,
          ...(params?.highWater != null ? { high_water: params.highWater } : {}),
          limit: params?.limit ?? 1000,
        },
      })
      .then((res) => res.data)
  },

  /**
   * Open a conversation. Since plan 029 every ordinary conversation belongs to
   * a project: name one by `projectId`, or pass a `folder` and the gateway
   * creates (or reuses) the project bound to it. A primary-agent-level
   * skill-workshop task (`source: 'workshop'`) is the one shape that may carry
   * neither.
   */
  chatSessionCreate(
    opts: { title?: string; source?: '' | 'workshop'; projectId?: string; folder?: string } = {},
  ) {
    return postJson<
      { id: string; title: string; project?: ProjectRecord; created?: boolean },
      { title: string; source?: string; project_id?: string; folder?: string }
    >('/chat/sessions', {
      title: opts.title ?? '',
      ...(opts.source ? { source: opts.source } : {}),
      ...(opts.projectId ? { project_id: opts.projectId } : {}),
      ...(opts.folder ? { folder: opts.folder } : {}),
    })
  },

  /** One conversation by id, named for the page that has it open: the
   * drawer's list never carries a project's session, so the page reads its
   * title and project straight from the session. */
  chatSession(sessionId: string) {
    return api
      .get<ChatSessionInfo>(`/chat/sessions/${encodeURIComponent(sessionId)}`)
      .then((res) => res.data)
  },

  chatSessionTitle(sessionId: string, title: string) {
    return postJson<{ ok: boolean; id: string; title: string }, { title: string }>(
      `/chat/sessions/${sessionId}/title`,
      { title },
    )
  },

  sessionTodos(sessionId: string) {
    return api
      .get<SessionTodosResponse>(`/chat/sessions/${sessionId}/todos`)
      .then((res) => res.data)
  },

  sessionPlans(sessionId: string) {
    return api.get<{ plans: { name: string; path: string; updatedAt: number; markdown: string }[] }>(
      `/chat/sessions/${sessionId}/plans`,
    ).then((res) => res.data.plans ?? [])
  },

  /** The conversation's memory-recall view (plan 584/586): what memory
   *  entered its context, what the model cited from that set, and the counts
   *  between. Read-only: nothing here writes a memory or a citation. */
  chatSessionMemories(sessionId: string) {
    return api.get<MemoryRecall>(`/chat/sessions/${encodeURIComponent(sessionId)}/memories`).then((res) => res.data)
  },

  sessionContext(sessionId: string, opts?: { scope?: 'summary' | 'full'; runId?: string }) {
    return api.get<SessionContextDebug>(`/chat/sessions/${sessionId}/context`, {
      params: {
        ...(opts?.scope ? { scope: opts.scope } : {}),
        ...(opts?.runId ? { run_id: opts.runId } : {}),
      },
    }).then((res) => res.data)
  },

  sessionMode(sessionId: string) {
    return api.get<SessionModeResponse>(`/chat/sessions/${sessionId}/mode`).then((res) => res.data)
  },

  /** The model a conversation that does not exist yet would start on, with
   *  the same options a session's own read lists — the new-chat page's model
   *  and effort chips read it. Nothing is written. Naming the conversation
   *  the new chat was opened from (`from`) answers that conversation's live
   *  model instead, marked `inheritedFrom` — the web and VS Code surfaces
   *  share this one reading, as /new does in the terminal. */
  chatModelDefault(from?: string) {
    return api.get<SessionModelResponse>('/chat/model', from ? { params: { from } } : undefined).then((res) => res.data)
  },

  /** The conversation's own model choice, and the models it may be switched
   *  to — the same options /model offers, each with the reasoning levels the
   *  shared catalog reports for it. */
  sessionModel(sessionId: string) {
    return api.get<SessionModelResponse>(`/chat/sessions/${encodeURIComponent(sessionId)}/model`).then((res) => res.data)
  },

  /** Records the conversation's own model choice. Omitting the effort is a
   *  model switch: the server takes that row's configured effort and pins it
   *  into the session row. Naming one — `''` included — pins that value. The
   *  change rides the next turn. modelId names the configured row a pick
   *  chose — the same pair may be configured more than once, and the server
   *  refuses a pair it cannot tell apart. */
  saveSessionModel(sessionId: string, choice: { modelId?: string; provider: string; model: string; effort?: string }) {
    return putRaw<SessionModelSelection>(`/chat/sessions/${encodeURIComponent(sessionId)}/model`, toSnakeCase(choice))
  },

  slashCommands(surface = 'webchat', q = '', opts?: { duringRun?: boolean; sideConversation?: boolean; subagentView?: boolean }) {
    return api.get<SlashCommandsResponse>('/slash/commands', {
      params: {
        surface,
        q,
        ...(opts?.duringRun ? { during_run: 1 } : {}),
        ...(opts?.sideConversation ? { side: 1 } : {}),
        ...(opts?.subagentView ? { view: 'subagent' } : {}),
      },
    }).then((res) => res.data)
  },

  mentionSearch(q = '', scope?: WorkspaceScope) {
    return api
      .get<MentionSearchResponse>('/workspace/mentions', { params: { q, ...workspaceScopeParams(scope) } })
      .then((res) => res.data)
  },

  mentionAccept(payload: {
    draft: string
    token_start: number
    token_end: number
    path: string
    is_dir: boolean
  }, scope?: WorkspaceScope) {
    return api
      .post<MentionAcceptResponse>('/workspace/mentions/accept', { ...payload, ...workspaceScopeParams(scope) })
      .then((res) => res.data)
  },

  sessionToolAudit(sessionId: string, limit = 80) {
    return api
      .get<ToolAuditRow[]>(`/chat/sessions/${sessionId}/tool-audit`, { params: { limit } })
      .then((res) => (Array.isArray(res.data) ? res.data : []))
  },

  sessionCostSummary(sessionId: string) {
    return api.get<SessionCostSummary>(
      `/chat/sessions/${sessionId}/cost-summary`,
    ).then((res) => res.data)
  },

  sessionSubagentHistory(sessionId: string) {
    return api.get<SessionSubagentHistoryResponse>(
      `/chat/sessions/${sessionId}/subagent-history`,
    ).then((res) => res.data)
  },

  /**
   * A subagent's own view, talked to through the conversation it belongs to.
   * The engine owns every decision (plan 005); these calls are its transport.
   * A subagent takes a message only while it runs: an idle one is refused with
   * 409 `subagent_not_running` (plan 142), so there is no mode to pick here.
   */
  subagentInput(sessionId: string, agentId: string, body: {
    message: string
    attachments?: string[]
    mentionImages?: string[]
  }) {
    return postJson<SubagentInputResponse, typeof body>(
      `/chat/sessions/${encodeURIComponent(sessionId)}/subagents/${encodeURIComponent(agentId)}/input`,
      body,
    )
  },

  subagentQueuedInput(sessionId: string, agentId: string, body: { action: 'edit_last' }) {
    return postJson<RunInputResponse, typeof body>(
      `/chat/sessions/${encodeURIComponent(sessionId)}/subagents/${encodeURIComponent(agentId)}/queued-input`,
      body,
    )
  },

  /** Ctrl+C in a subagent's view: stop the step it is on and hold it for the
   *  user's next message. `paused` is false when nothing is running or it
   *  already waits — the next press then stops it instead. */
  subagentPause(sessionId: string, agentId: string) {
    return postJson<{ paused: boolean }, Record<string, never>>(
      `/chat/sessions/${encodeURIComponent(sessionId)}/subagents/${encodeURIComponent(agentId)}/pause`,
      {},
    )
  },

  subagentInterruptSend(sessionId: string, agentId: string) {
    return postJson<{ interrupted: boolean }, Record<string, never>>(
      `/chat/sessions/${encodeURIComponent(sessionId)}/subagents/${encodeURIComponent(agentId)}/interrupt-send`,
      {},
    )
  },

  /** Esc in the conversation: stop the model call in flight so the steers
   *  queued behind it go now, inside the same turn. */
  sessionInterruptSend(sessionId: string) {
    return postJson<{ interrupted: boolean }, Record<string, never>>(
      `/chat/sessions/${encodeURIComponent(sessionId)}/interrupt-send`,
      {},
    )
  },

  /** /context for a subagent, in the same shape as the conversation's. */
  subagentContext(sessionId: string, agentId: string) {
    return api.get<SessionContextDebug>(
      `/chat/sessions/${encodeURIComponent(sessionId)}/subagents/${encodeURIComponent(agentId)}/context`,
    ).then((res) => res.data)
  },

  /** The gauge a subagent's view opens with: its own context window. */
  subagentBudget(sessionId: string, agentId: string) {
    return api.get<ForebrainTokenBudget>(
      `/chat/sessions/${encodeURIComponent(sessionId)}/subagents/${encodeURIComponent(agentId)}/budget`,
    ).then((res) => res.data)
  },

  runInput(runId: string, body: { message: string; attachments?: string[]; mentionImages?: string[] }) {
    return postJson<RunInputResponse, typeof body>(
      `/runs/${encodeURIComponent(runId)}/input`,
      body,
    )
  },

  runQueuedInput(runId: string, body: { message?: string; attachments?: string[]; mentionImages?: string[]; action?: 'edit_last' }) {
    return postJson<RunInputResponse, typeof body>(
      `/runs/${encodeURIComponent(runId)}/queued-input`,
      body,
    )
  },

  runCancel(runId: string) {
    return postJson<{ ok: boolean; cancelled: boolean; preview?: PendingInputPreview }, Record<string, never>>(
      `/runs/${encodeURIComponent(runId)}/cancel`,
      {},
    )
  },

  runSubagents(runId: string, params?: { limit?: number; status?: string }) {
    return api.get<RunSubagentsResponse>(
      `/runs/${runId}/subagents`,
      { params },
    ).then((res) => res.data)
  },

  permissionsRules(params?: { source?: string; behavior?: string }) {
    return api.get<PermissionRulesResponse>('/permissions/rules', { params }).then((res) => ({
      mode: String(res.data?.mode ?? 'on-request'),
      rules: Array.isArray(res.data?.rules) ? res.data.rules : [],
    }))
  },

  /** One page of the permission table: searched by tool and rule text, counted
   * on the server. The approval mode stays on every answer. */
  permissionsRulesPage(query: ListQuery) {
    return api
      .get<{ rules?: PermissionRuleRecord[]; mode?: string } & ListPageMeta>('/permissions/rules', {
        params: listParams(query),
      })
      .then((res) => ({
        rows: Array.isArray(res.data?.rules) ? res.data.rules : [],
        mode: String(res.data?.mode ?? 'on-request'),
        total: Number(res.data?.total ?? 0),
        page: Number(res.data?.page ?? 1),
        pageSize: Number(res.data?.pageSize ?? query.pageSize),
      }))
  },

  permissionsEvaluate(body: { toolName: string; input?: string }) {
    return postJson<PermissionDecision, { toolName: string; input?: string }>('/permissions/evaluate', body)
  },

  permissionsUpdate(body: PermissionUpdateBody) {
    return postJson<{ ok: boolean }, PermissionUpdateBody>('/permissions/updates', body)
  },

  skillsOverview() {
    return api.get<SkillsOverviewResponse>('/skills').then((res) => ({
      installed: Array.isArray(res.data?.installed) ? res.data.installed : [],
      actions: Array.isArray(res.data?.actions) ? res.data.actions : [],
    }))
  },

  /** One page of the agent's skill table: searched by name and description,
   * filtered by layer (`origin`), counted on the server. The actions the page
   * offers come along on every answer. */
  skillsPage(query: ListQuery) {
    return api
      .get<{ installed?: SkillRecord[]; actions?: string[] } & ListPageMeta>('/skills', { params: listParams(query) })
      .then((res) => ({
        rows: Array.isArray(res.data?.installed) ? res.data.installed : [],
        actions: Array.isArray(res.data?.actions) ? res.data.actions : [],
        total: Number(res.data?.total ?? 0),
        page: Number(res.data?.page ?? 1),
        pageSize: Number(res.data?.pageSize ?? query.pageSize),
      }))
  },

  skillInspect(name: string) {
    return api.get<SkillInspectResponse>(`/skills/${encodeURIComponent(name)}`).then((res) => res.data)
  },

  skillCreate(body: { name: string; content: string }) {
    return postJson<SkillMutationResponse, { name: string; content: string }>('/skills', body)
  },

  skillUpdate(name: string, body: { content: string }) {
    return api
      .put<SkillMutationResponse>(`/skills/${encodeURIComponent(name)}`, toSnakeCase(body))
      .then((res) => res.data)
  },

  skillsToggle(enabledPaths: string[]) {
    return postJson<SkillsToggleResponse, { enabledPaths: string[] }>('/skills/toggle', { enabledPaths })
  },

  // Project-scoped skill lifecycle. The global methods above act on the
  // project the gateway process was launched in; these act on one specific
  // project, which is what a gateway serving several projects needs. The
  // routes mirror the global ones operation for operation.
  projectSkillsOverview(projectId: string) {
    return api.get<SkillsOverviewResponse>(`/v1/projects/${encodeURIComponent(projectId)}/skills`).then((res) => ({
      installed: Array.isArray(res.data?.installed) ? res.data.installed : [],
      actions: Array.isArray(res.data?.actions) ? res.data.actions : [],
    }))
  },

  /** One page of a project space's skill table, paged the same way the
   * agent's own table is. */
  projectSkillsPage(projectId: string, query: ListQuery) {
    return api
      .get<{ installed?: SkillRecord[]; actions?: string[] } & ListPageMeta>(
        `/v1/projects/${encodeURIComponent(projectId)}/skills`,
        { params: listParams(query) },
      )
      .then((res) => ({
        rows: Array.isArray(res.data?.installed) ? res.data.installed : [],
        actions: Array.isArray(res.data?.actions) ? res.data.actions : [],
        total: Number(res.data?.total ?? 0),
        page: Number(res.data?.page ?? 1),
        pageSize: Number(res.data?.pageSize ?? query.pageSize),
      }))
  },

  projectSkillInspect(projectId: string, name: string) {
    return api
      .get<SkillInspectResponse>(`/v1/projects/${encodeURIComponent(projectId)}/skills/${encodeURIComponent(name)}`)
      .then((res) => res.data)
  },

  projectSkillCreate(projectId: string, body: { name: string; content: string }) {
    return postJson<SkillMutationResponse, { name: string; content: string }>(
      `/v1/projects/${encodeURIComponent(projectId)}/skills`,
      body,
    )
  },

  projectSkillUpdate(projectId: string, name: string, body: { content: string }) {
    return api
      .put<SkillMutationResponse>(
        `/v1/projects/${encodeURIComponent(projectId)}/skills/${encodeURIComponent(name)}`,
        toSnakeCase(body),
      )
      .then((res) => res.data)
  },

  projectSkillsToggle(projectId: string, enabledPaths: string[]) {
    return postJson<SkillsToggleResponse, { enabledPaths: string[] }>(
      `/v1/projects/${encodeURIComponent(projectId)}/skills/toggle`,
      { enabledPaths },
    )
  },

  projectSkillInstall(projectId: string, body: {
    sourceRef: string
    dest: 'project' | 'workspace' | 'global'
    skill?: string
    name?: string
    ref?: string
    sessionId?: string
  }) {
    return postJson<SkillInstallResponse, {
      sourceRef: string
      dest: 'project' | 'workspace' | 'global'
      skill?: string
      name?: string
      ref?: string
      sessionId?: string
    }>(`/v1/projects/${encodeURIComponent(projectId)}/skills/install`, body)
  },

  skillInstall(body: {
    sourceRef: string
    dest: 'project' | 'workspace' | 'global'
    skill?: string
    name?: string
    ref?: string
    sessionId?: string
  }) {
    return postJson<SkillInstallResponse, {
      sourceRef: string
      dest: 'project' | 'workspace' | 'global'
      skill?: string
      name?: string
      ref?: string
      sessionId?: string
    }>('/skills/install', body)
  },

  // Offline install: an uploaded .zip/.tar.gz/.tgz/.tar package. dest must be
  // explicit — the three skill pages each own one destination.
  skillInstallUpload(file: File, dest: 'project' | 'workspace' | 'global', projectId?: string) {
    const form = new FormData()
    form.append('file', file)
    form.append('dest_scope', dest)
    const base = projectId ? `/v1/projects/${encodeURIComponent(projectId)}/skills` : '/skills'
    return api.post<SkillUploadResponse>(`${base}/install/upload`, form, {
      headers: { 'Content-Type': 'multipart/form-data' },
    }).then((res) => res.data)
  },

  // Downloads stream as archives, so they go through fetch (same cookie
  // handling as axios) and come back as a blob plus the server's file name.
  skillDownload(url: string): Promise<SkillDownloadBlob> {
    return gatewayFetch(url).then(async (res) => {
      if (!res.ok) throw new Error(await gatewayErrorText(res))
      return {
        blob: await res.blob(),
        filename: filenameFromContentDisposition(res.headers.get('Content-Disposition')) || 'skill.zip',
      }
    })
  },

  skillDownloadBatch(names: string[], projectId?: string): Promise<SkillDownloadBlob> {
    const base = projectId ? `/api/v1/projects/${encodeURIComponent(projectId)}/skills` : '/api/skills'
    return gatewayFetch(`${base}/download`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ names }),
    }).then(async (res) => {
      if (!res.ok) throw new Error(await gatewayErrorText(res))
      return {
        blob: await res.blob(),
        filename: filenameFromContentDisposition(res.headers.get('Content-Disposition')) || 'skills.zip',
      }
    })
  },

  skillFilesList(name: string) {
    return api.get<SkillFilesResponse>(`/skills/${encodeURIComponent(name)}/files`).then((res) => res.data)
  },

  skillFileRead(name: string, path: string) {
    const query = new URLSearchParams({ path })
    return api
      .get<SkillFileContent>(`/skills/${encodeURIComponent(name)}/file?${query.toString()}`)
      .then((res) => res.data)
  },

  skillFileWrite(name: string, path: string, content: string) {
    const query = new URLSearchParams({ path })
    return api
      .put<{ ok: boolean; path: string }>(`/skills/${encodeURIComponent(name)}/file?${query.toString()}`, { content })
      .then((res) => res.data)
  },

  skillDelete(name: string, scope: 'agent' | 'shared' | 'project', projectId?: string) {
    const base = projectId ? `/v1/projects/${encodeURIComponent(projectId)}/skills` : '/skills'
    return api
      .delete<SkillsToggleResponse>(`${base}/${encodeURIComponent(name)}?scope=${scope}`)
      .then((res) => res.data)
  },

  // Drafts and versions. The agent-level methods act on the agent's own layers;
  // the project ones take a project id and act on that project's route set.
  // The two families mirror each other operation for operation.
  skillVersions(name: string, projectId?: string) {
    const base = projectId ? `/v1/projects/${encodeURIComponent(projectId)}/skills` : '/skills'
    return api.get<SkillVersionResponse>(`${base}/${encodeURIComponent(name)}/versions`).then((res) => res.data)
  },

  skillPublish(name: string, note = '', projectId?: string) {
    const base = projectId ? `/v1/projects/${encodeURIComponent(projectId)}/skills` : '/skills'
    return postJson<{ status: string; version: number }, { note: string }>(
      `${base}/${encodeURIComponent(name)}/publish`,
      { note },
    )
  },

  skillDiscardDraft(name: string, projectId?: string) {
    const base = projectId ? `/v1/projects/${encodeURIComponent(projectId)}/skills` : '/skills'
    return postJson<{ status: string }, Record<string, never>>(
      `${base}/${encodeURIComponent(name)}/draft/discard`,
      {},
    )
  },

  skillRestoreVersion(name: string, version: number, replaceDraft = false, projectId?: string) {
    const base = projectId ? `/v1/projects/${encodeURIComponent(projectId)}/skills` : '/skills'
    return postJson<{ status: string; version: number }, { replaceDraft: boolean }>(
      `${base}/${encodeURIComponent(name)}/versions/${version}/restore`,
      { replaceDraft },
    )
  },

  skillPull(name: string, replaceDraft = false, projectId?: string) {
    const base = projectId ? `/v1/projects/${encodeURIComponent(projectId)}/skills` : '/skills'
    return postJson<{ status: string }, { replaceDraft: boolean }>(
      `${base}/${encodeURIComponent(name)}/pull`,
      { replaceDraft },
    )
  },

  skillDiff(name: string, from: string, to: string, projectId?: string) {
    const base = projectId ? `/v1/projects/${encodeURIComponent(projectId)}/skills` : '/skills'
    const query = new URLSearchParams({ from, to })
    return api.get<SkillDiffResponse>(`${base}/${encodeURIComponent(name)}/diff?${query.toString()}`).then((res) => res.data)
  },

  /** One file of a comparison, with its unified diff (the compare dialog's right pane). */
  skillDiffFile(name: string, from: string, to: string, path: string, projectId?: string) {
    const base = projectId ? `/v1/projects/${encodeURIComponent(projectId)}/skills` : '/skills'
    const query = new URLSearchParams({ from, to, path })
    return api
      .get<{ name: string; from: string; to: string; file: SkillFileDiff }>(`${base}/${encodeURIComponent(name)}/diff?${query.toString()}`)
      .then((res) => res.data.file)
  },

  // The URL a version's zip streams from, for a plain anchor/fetch download.
  skillVersionDownloadUrl(name: string, version: number, projectId?: string) {
    const base = projectId
      ? `/api/v1/projects/${encodeURIComponent(projectId)}/skills`
      : '/api/skills'
    return `${base}/${encodeURIComponent(name)}/versions/${version}/download`
  },

  // Workshop artifacts: what an evaluation or trigger run left behind.
  skillWorkshopEvals(name: string, projectId?: string) {
    const base = projectId ? `/v1/projects/${encodeURIComponent(projectId)}/skills` : '/skills'
    return api.get<WorkshopEvalsResponse>(`${base}/${encodeURIComponent(name)}/workshop/evals`).then((res) => res.data)
  },

  skillWorkshopFeedback(name: string, iteration: string, runId: string, feedback: string, projectId?: string) {
    const base = projectId ? `/v1/projects/${encodeURIComponent(projectId)}/skills` : '/skills'
    return api
      .put<{ status: string }>(
        `${base}/${encodeURIComponent(name)}/workshop/evals/${encodeURIComponent(iteration)}/feedback`,
        { run_id: runId, feedback },
      )
      .then((res) => res.data)
  },

  skillWorkshopTrigger(name: string, projectId?: string) {
    const base = projectId ? `/v1/projects/${encodeURIComponent(projectId)}/skills` : '/skills'
    return api.get<WorkshopTriggerResponse>(`${base}/${encodeURIComponent(name)}/workshop/trigger`).then((res) => res.data)
  },

  rewindPreview(sessionId: string, messageId: number) {
    const query = new URLSearchParams({ message_id: String(messageId) })
    return gatewayFetch(
      `/api/chat/sessions/${encodeURIComponent(sessionId)}/rewind-preview?${query.toString()}`,
    ).then(async (r) => {
      if (!r.ok) throw new Error(await r.text())
      return toCamelCase(await r.json()) as RewindPreview
    })
  },

  rewind(sessionId: string, body: { messageId: number; mode: 'both' | 'chat' | 'code'; keepPaths?: string[] }) {
    return gatewayFetch(`/api/chat/sessions/${encodeURIComponent(sessionId)}/rewind`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        message_id: body.messageId,
        mode: body.mode,
        keep_paths: body.keepPaths ?? [],
      }),
    }).then(async (r) => {
      if (r.status === 409) {
        const body = (await r.text()).trim()
        throw new Error(body.includes('savepoint_unsupported') ? 'savepoint_unsupported' : 'session_busy')
      }
      if (!r.ok) throw new Error(await r.text())
      return toCamelCase(await r.json()) as RewindResult
    })
  },

  rewindUndo(sessionId: string) {
    return gatewayFetch(`/api/chat/sessions/${encodeURIComponent(sessionId)}/rewind/undo`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
    }).then(async (r) => {
      if (!r.ok) throw new Error(await r.text())
      return toCamelCase(await r.json()) as { status: string }
    })
  },

  sessionFileChanges(sessionId: string): Promise<{ files: RewindChangedFile[]; gaps: SavepointGap[]; savepointSupported: boolean }> {
    return gatewayFetch(`/api/chat/sessions/${encodeURIComponent(sessionId)}/file-changes`).then(async (r) => {
      if (!r.ok) throw new Error(await r.text())
      const data = (await r.json()) as { files?: RewindChangedFile[]; gaps?: SavepointGap[]; savepoint_supported?: boolean }
      return { files: data.files ?? [], gaps: data.gaps ?? [], savepointSupported: data.savepoint_supported !== false }
    })
  },

  sessionFileChangeDiff(sessionId: string, path: string) {
    const query = new URLSearchParams({ path })
    return gatewayFetch(
      `/api/chat/sessions/${encodeURIComponent(sessionId)}/file-changes/diff?${query.toString()}`,
    ).then(async (r) => {
      if (!r.ok) throw new Error(await r.text())
      return (await r.json()) as { path: string; diff: string }
    })
  },

  sessionFileChangeRevert(sessionId: string, path: string) {
    return gatewayFetch(`/api/chat/sessions/${encodeURIComponent(sessionId)}/file-changes/revert`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ path }),
    }).then(async (r) => {
      if (!r.ok) throw new Error(await r.text())
      return (await r.json()) as { status: string }
    })
  },

  sessionMessageSearchApi(sessionId: string, q: string, limit = 30) {
    return api
      .get(`/chat/sessions/${sessionId}/search`, { params: { q, limit } })
      .then((res) => res.data as SessionMessageSearchRecord[])
  },

  async getModels(params?: { q?: string; provider?: string; limit?: number }): Promise<ModelCatalogListing> {
    const res = await api.get<{
      records?: ModelRecord[]
      status?: ModelProviderStatus[]
      providerBaseUrls?: Array<{ provider?: string; baseUrl?: string }>
    }>('/models', { params })
    // The listing carries one row per provider; the pages read it as a lookup.
    const providerBaseUrls: Record<string, string> = {}
    for (const row of res.data?.providerBaseUrls ?? []) {
      const provider = String(row?.provider ?? '').trim()
      const baseUrl = String(row?.baseUrl ?? '').trim()
      if (provider && baseUrl) providerBaseUrls[provider] = baseUrl
    }
    return {
      records: Array.isArray(res.data?.records) ? res.data.records : [],
      status: Array.isArray(res.data?.status) ? res.data.status : [],
      providerBaseUrls,
    }
  },

  memorySettings() {
    return api.get<{ settings: MemorySettings }>('/memories/settings').then((res) => res.data.settings)
  },

  updateMemorySettings(body: { featureEnabled?: boolean; threadId?: string }) {
    return postJson<{ settings: MemorySettings }, typeof body>('/memories/settings', body).then((res) => res.settings)
  },

  resetMemories(
    body?:
      | { scope: 'project'; projectId: string }
      | { scope: 'global' | 'all' }
      | { scope: 'session'; sessionId: string },
  ) {
    // Every reset names its scope; a session reset names its session too, and
    // the gateway refuses an ask that names no session, so a caller that
    // passes nothing is refused here rather than on a round trip.
    if (!body) return Promise.reject(new Error('memory reset requires an explicit scope'))
    const payload =
      body.scope === 'project'
        ? { scope: body.scope, project_id: body.projectId }
        : body.scope === 'session'
          ? { scope: body.scope, session_id: body.sessionId }
          : { scope: body.scope }
    return postJson<{ ok: boolean; scope?: string }, { scope: string; project_id?: string; session_id?: string }>(
      '/memories/reset',
      payload,
    )
  },

  memoryFilesList(query: {
    scope: 'global' | 'project'
    projectId?: string
    page?: number
    pageSize?: number
    sort?: 'created' | 'updated'
    order?: 'asc' | 'desc'
    q?: string
  }) {
    const params = new URLSearchParams()
    params.set('scope', query.scope)
    if (query.projectId) params.set('project_id', query.projectId)
    if (query.page) params.set('page', String(query.page))
    if (query.pageSize) params.set('page_size', String(query.pageSize))
    if (query.sort) params.set('sort', query.sort)
    if (query.order) params.set('order', query.order)
    if (query.q) params.set('q', query.q)
    return api.get<MemoryFilesResponse>(`/memories/files?${params.toString()}`).then((res) => res.data)
  },

  /** One page of the memory file table, in the shape every table's list takes
   * (plan 071/073): the search, the time column ordered by and the page are the
   * server's. `scope` — and `projectId` for a project scope — ride the query. */
  memoryFilesPage(query: ListQuery) {
    return api.get<MemoryFilesResponse>('/memories/files', { params: listParams(query) }).then((res) => ({
      rows: Array.isArray(res.data?.files) ? res.data.files : [],
      total: Number(res.data?.total ?? 0),
      page: Number(res.data?.page ?? 1),
      pageSize: Number(res.data?.pageSize ?? query.pageSize),
    }))
  },

  memoryFileRead(scope: 'global' | 'project', path: string, projectId?: string) {
    const params = new URLSearchParams({ scope, path })
    if (projectId) params.set('project_id', projectId)
    return api.get<MemoryFileContent>(`/memories/file?${params.toString()}`).then((res) => res.data)
  },

  memoryFileWrite(scope: 'global' | 'project', path: string, content: string, projectId?: string) {
    const params = new URLSearchParams({ scope, path })
    if (projectId) params.set('project_id', projectId)
    return api.put<{ ok: boolean; path: string }>(`/memories/file?${params.toString()}`, { content }).then((res) => res.data)
  },

  memoryFilesDelete(scope: 'global' | 'project', paths: string[], projectId?: string) {
    const params = new URLSearchParams({ scope })
    if (projectId) params.set('project_id', projectId)
    return postJson<MemoryFilesDeleteResponse, { paths: string[] }>(`/memories/files/delete?${params.toString()}`, { paths })
  },

  actionsList(status?: string, sessionId?: string, agentId?: string) {
    const params = new URLSearchParams()
    if (status) params.set('status', status)
    if (sessionId) params.set('session_id', sessionId)
    if (agentId) params.set('agent_id', agentId)
    const query = params.toString()
    return gatewayFetch(`/api/actions${query ? `?${query}` : ''}`, {
      method: 'GET',
    }).then(async (r) => {
      if (!r.ok) throw new GatewayHttpError(r.status, (await r.text()).trim())
      return toCamelCase(await r.json()) as ActionRecord[]
    })
  },

  actionsAnswer(id: string, body: ActionAnswerBody) {
    return gatewayFetch(`/api/actions/${encodeURIComponent(id)}/answer`, {
      method: 'POST',
      headers: {
        'Content-Type': 'application/json',
      },
      body: JSON.stringify(toSnakeCase(body)),
    }).then(async (r) => {
      if (!r.ok) throw new Error(await r.text())
      return toCamelCase(await r.json()) as ActionRecord
    })
  },

  actionsApprove(id: string, body?: ActionApprovalBody) {
    return gatewayFetch(`/api/actions/${encodeURIComponent(id)}/approve`, {
      method: 'POST',
      headers: {
        'Content-Type': 'application/json',
      },
      body: JSON.stringify(toSnakeCase({
        reason: body?.reason ?? '',
        ...(body?.update ? { update: body.update } : {}),
        ...(body?.clearContext ? { clearContext: true } : {}),
        ...(body?.decision ? { decision: body.decision } : {}),
        ...(body?.execpolicyAmendment ? { execpolicyAmendment: body.execpolicyAmendment } : {}),
        ...(body?.requestPermissionsResponse ? { requestPermissionsResponse: body.requestPermissionsResponse } : {}),
        ...(body?.planOnly ? { planOnly: true } : {}),
        ...(body?.handOffModel ? { handOffModel: body.handOffModel } : {}),
      })),
    }).then(async (r) => {
      if (!r.ok) throw new Error(await r.text())
      return toCamelCase(await r.json()) as ActionRecord
    })
  },

  actionsDeny(id: string, body?: { reason?: string }) {
    return gatewayFetch(`/api/actions/${encodeURIComponent(id)}/deny`, {
      method: 'POST',
      headers: {
        'Content-Type': 'application/json',
      },
      body: JSON.stringify(toSnakeCase({ reason: body?.reason ?? '' })),
    }).then(async (r) => {
      if (!r.ok) throw new Error(await r.text())
      return toCamelCase(await r.json()) as ActionRecord
    })
  },

  /** The approval a session is parked on, with everything its card needs.
   * Null when nothing is parked (the gateway answers 204). */
  sessionApprovalRequest(sessionId: string) {
    return gatewayFetch(`/api/chat/sessions/${encodeURIComponent(sessionId)}/approval-request`, {
      method: 'GET',
    }).then(async (r) => {
      if (r.status === 204) return null
      if (!r.ok) throw new GatewayHttpError(r.status, (await r.text()).trim())
      return toCamelCase(await r.json()) as SessionApprovalRequest
    })
  },

  /** Ask one configured model to review a pending exit-plan approval. The
   * review runs in the background; its events are its progress. `effort` is the
   * thinking level picked after the model; omitted leaves the row's own. */
  actionPlanReview(id: string, body: { provider?: string; model?: string; modelId?: string; effort?: string; again?: boolean }) {
    return gatewayFetch(`/api/actions/${encodeURIComponent(id)}/plan-review`, {
      method: 'POST',
      headers: {
        'Content-Type': 'application/json',
      },
      body: JSON.stringify(toSnakeCase(body)),
    }).then(async (r) => {
      if (!r.ok) throw new Error(await r.text())
      return r.status === 202
    })
  },

  workspaceTree(path = '', scope?: WorkspaceScope) {
    return api
      .get<WorkspaceTreeResponse>('/workspace/tree', {
        params: { ...(path ? { path } : {}), ...workspaceScopeParams(scope) },
      })
      .then((res) => res.data)
  },

  /** Read one text file of a conversation's file view (workbench 017). */
  workspaceFile(scope: WorkspaceScope, path: string) {
    const params = new URLSearchParams({ path, ...workspaceScopeParams(scope) })
    return gatewayFetch(`/api/workspace/file?${params.toString()}`).then(async (r) => {
      if (!r.ok) throw new GatewayHttpError(r.status, await r.text())
      return (await r.json()) as { path: string; content: string }
    })
  },

  /**
   * The URL an image's bytes are fetched from: the same file view, served as
   * pixels. A surface puts it straight in an <img src>, so the image never
   * travels through an event or a JSON response as base64. The endpoint serves
   * only images; a non-image path is refused (415).
   */
  /**
   * Where one thing a user message attached is read: an upload by its file id,
   * a path the terminal recorded by the message that holds it. A download by
   * default; `inline` asks for the bytes to be drawn in place (an image or a
   * PDF — anything else is still served as a download). Empty when the page
   * has nothing to name it by.
   */
  attachmentUrl(
    attachment: ChatAttachmentRecord,
    where: { sessionId?: string; rowId?: number; index: number },
    inline = false,
  ): string {
    const query = inline ? '?disposition=inline' : ''
    if (attachment.fileId) return `/api/files/${encodeURIComponent(attachment.fileId)}/download${query}`
    if (where.sessionId && where.rowId) {
      return `/api/chat/sessions/${encodeURIComponent(where.sessionId)}/messages/${where.rowId}/attachments/${where.index}${query}`
    }
    return ''
  },

  /**
   * One uploaded image's bytes as an object URL a composer chip can draw and
   * preview. It goes through the app's own fetch seam rather than an <img>
   * URL, so the VS Code panel — which reaches the gateway only over its host
   * bridge — gets the same picture the browser tab does.
   */
  async filePreviewUrl(fileId: string): Promise<string> {
    if (!fileId) return ''
    const res = await gatewayFetch(`/api/files/${encodeURIComponent(fileId)}/download?disposition=inline`)
    if (!res.ok) throw new GatewayHttpError(res.status, await res.text())
    return URL.createObjectURL(await res.blob())
  },

  workspaceFileRawUrl(scope: WorkspaceScope, path: string): string {
    const params = new URLSearchParams({ path, ...workspaceScopeParams(scope) })
    return `/api/workspace/file/raw?${params.toString()}`
  },

  /** Write or create a file; with create, an existing path is refused (409). */
  workspaceWrite(scope: WorkspaceScope, body: { path: string; content: string; create?: boolean }) {
    const params = new URLSearchParams(workspaceScopeParams(scope))
    return gatewayFetch(`/api/workspace/file?${params.toString()}`, {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    }).then(async (r) => {
      if (!r.ok) throw new Error(await r.text())
      return (await r.json()) as { ok: boolean; path: string }
    })
  },

  /** Rename a file or directory within a file view. */
  workspaceRename(scope: WorkspaceScope, body: { from: string; to: string }) {
    const params = new URLSearchParams(workspaceScopeParams(scope))
    return gatewayFetch(`/api/workspace/rename?${params.toString()}`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    }).then(async (r) => {
      if (!r.ok) throw new Error(await r.text())
      return (await r.json()) as { ok: boolean; path: string }
    })
  },

  /** Delete one file, or one directory and everything under it. */
  workspaceDelete(scope: WorkspaceScope, path: string) {
    const params = new URLSearchParams({ path, ...workspaceScopeParams(scope) })
    return gatewayFetch(`/api/workspace/entry?${params.toString()}`, { method: 'DELETE' }).then(async (r) => {
      if (!r.ok) throw new Error(await r.text())
      return (await r.json()) as { ok: boolean }
    })
  },

  /** The tool table the active primary agent's runtime actually exposes. */
  toolsList() {
    return api.get<ToolMetaRecord[]>('/tools').then((res) => (Array.isArray(res.data) ? res.data : []))
  },

  /** One page of the tool table: searched by name and description, filtered by
   * category and type, ordered A→Z on the server. `categories` lists every
   * category the runtime exposes whatever the filters leave, so the dropdown
   * can always offer the way back. */
  toolsPage(query: ListQuery) {
    return getRawJSON<{ tools?: Record<string, unknown>[]; categories?: string[]; total?: number; page?: number; page_size?: number }>(
      '/tools',
      listParams(query),
    ).then((answer) => ({
      rows: Array.isArray(answer.tools) ? answer.tools.map(toolMetaFromWire) : [],
      categories: Array.isArray(answer.categories) ? answer.categories.map(String) : [],
      total: Number(answer.total ?? 0),
      page: Number(answer.page ?? 1),
      pageSize: Number(answer.page_size ?? query.pageSize),
    }))
  },

  /** The MCP servers configured for the active primary agent. */
  mcpServers(params?: { sessionId?: string }) {
    return api
      .get<McpServersResponse>('/v1/mcp/servers', { params: toSnakeCase(params ?? {}) })
      .then((res) => (Array.isArray(res.data?.servers) ? res.data.servers : []))
  },

  mcpServersWithStatus(params?: { sessionId?: string }) {
    return api
      .get<McpServersResponse>('/v1/mcp/servers', { params: toSnakeCase(params ?? {}) })
      .then((res) => ({
        servers: Array.isArray(res.data?.servers) ? res.data.servers : [],
        project: res.data?.project ?? {},
        runtimeScope: res.data?.runtimeScope,
        runtimeAvailable: res.data?.runtimeAvailable ?? false,
        generation: res.data?.generation,
        pending: res.data?.pending ?? false,
      }))
  },

  /**
   * One page of an MCP table. `view` names which layers the page shows and is
   * what the server answers with — one layer for 设置, the agent's on top of the
   * shared one for the menu bar's page, all three for a project space — so the
   * search, the `source` layer filter, the order and the slice are all the
   * server's, and each row says which layer it came from.
   */
  mcpPage(view: McpLayer, query: ListQuery & { projectId?: string; source?: string }) {
    const { projectId, ...rest } = query
    const params = listParams(rest)
    if (view === 'global') params.set('scope', 'global')
    if (view === 'agent') params.set('view', 'agent')
    const path = view === 'project' ? `/v1/projects/${encodeURIComponent(projectId ?? '')}/mcp` : '/v1/mcp/servers'
    return getRawJSON<{ servers?: Record<string, unknown>[]; not_applied?: McpNotAppliedRow[]; auto_allow?: boolean; total?: number; page?: number; page_size?: number }>(path, params).then((answer) => ({
      rows: Array.isArray(answer.servers) ? answer.servers.map(mcpRowFromWire) : [],
      total: Number(answer.total ?? 0),
      page: Number(answer.page ?? 1),
      pageSize: Number(answer.page_size ?? query.pageSize),
      // A project file's entries that did not apply: the preview reported them
      // beside the list, and the table says so under it (the old tab did).
      notApplied: Array.isArray(answer.not_applied) ? answer.not_applied : [],
      // The project's "always allow" switch, which only the project view's
      // answer carries.
      autoAllow: answer.auto_allow === true,
    }))
  },

  /**
   * Create one MCP server in one layer. `id` is the primary agent's id for the
   * agent layer and the project's id for a project; the global layer has none.
   * `body` is `mcpWritePayload`'s answer, already in the wire's own spelling.
   */
  mcpCreate(scope: McpLayer, id: string, body: Record<string, unknown>) {
    return postRaw<McpServerWriteResult>(mcpScopedPath(scope, id, 'servers'), body)
  },

  /** Update one entry. The name is the entry's identity and comes from the
   * route; an update never renames. Fields the body omits are left alone. */
  mcpUpdate(scope: McpLayer, id: string, name: string, body: Record<string, unknown>) {
    return putRaw<McpServerWriteResult>(`${mcpScopedPath(scope, id, 'servers')}/${encodeURIComponent(name)}`, body)
  },

  mcpDelete(scope: McpLayer, id: string, name: string) {
    return api
      .delete<McpServerWriteResult>(`${mcpScopedPath(scope, id, 'servers')}/${encodeURIComponent(name)}`)
      .then((res) => res.data)
  },

  /** Try one entry without saving it: the same start a new session would make,
   * so "the test passed" and "a session can connect" are the same statement. */
  mcpTest(scope: McpLayer, id: string, body: Record<string, unknown>) {
    return postRaw<McpTestResult>(`${mcpScopedPath(scope, id, 'servers')}/test`, body)
  },

  /** The subdirectories of a host directory (or the user's home when path is
   * empty), for the new-chat page's folder picker. */
  hostDirs(path?: string) {
    return api
      .get<HostDirListing>('/host/dirs', { params: path ? { path } : undefined })
      .then((res) => res.data)
  },

  /** Create one subdirectory under parent. A name already taken answers 409 {
   * error: 'exists' }. */
  hostDirCreate(parent: string, name: string) {
    return postJson<{ path: string }, { parent: string; name: string }>('/host/dirs', { parent, name })
  },

  /** The subdirectories of one directory inside a project, for the "save to"
   * dialog. `path` is relative to the project root; empty is the root. */
  projectDirs(id: string, path = '') {
    return api
      .get<ProjectDirListing>(`/v1/projects/${encodeURIComponent(id)}/dirs`, { params: path ? { path } : undefined })
      .then((res) => res.data)
  },

  /** Create one subdirectory inside a project (`parent` is relative to the
   * root; empty is the root). A name already taken answers 409 {
   * error: 'exists' }. */
  projectDirCreate(id: string, parent: string, name: string) {
    return postJson<{ path: string }, { parent: string; name: string }>(
      `/v1/projects/${encodeURIComponent(id)}/dirs`,
      { parent, name },
    )
  },

  /** One directory's trust decision. */
  hostTrust(path: string) {
    return api.get<{ level: TrustLevel }>('/host/trust', { params: { path } }).then((res) => res.data)
  },

  /** Record a directory's trust decision — the same record the terminal writes. */
  hostTrustSet(path: string, trusted: boolean) {
    return postJson<{ ok: boolean; level: TrustLevel }, { path: string; trusted: boolean }>('/host/trust', { path, trusted })
  },

  /** The agent's projects. `requireDir` asks for only those whose root is
   *  still a directory: the composer's project picker passes it, because a
   *  project it cannot open is nothing to offer there. Every other reader —
   *  the project table, the chat drawer's filter — reads them all: a project
   *  whose directory is gone still owns its conversations (owner 2026-11-28). */
  projectsList(params?: { search?: string; sort?: string; limit?: number; offset?: number; requireDir?: boolean }) {
    return api
      .get<{ projects?: ProjectRecord[] }>('/v1/projects', { params: toSnakeCase(params ?? {}) })
      .then((res) => (Array.isArray(res.data?.projects) ? res.data.projects : []))
  },

  /** One page of the project table: searched, ordered (the pinned ones first,
   * then the sort key) and counted on the server. */
  projectsPage(query: ListQuery) {
    return api
      .get<{ projects?: ProjectRecord[] } & ListPageMeta>('/v1/projects', { params: listParams(query) })
      .then((res) => ({
        rows: Array.isArray(res.data?.projects) ? res.data.projects : [],
        total: Number(res.data?.total ?? 0),
        page: Number(res.data?.page ?? 1),
        pageSize: Number(res.data?.pageSize ?? query.pageSize),
      }))
  },

  projectCreate(body: {
    name: string
    root: string
    icon?: string
    description?: string
    instructions?: string
    trust?: boolean
    memoryScope?: string
    resourceAccess?: boolean
    projectType?: ProjectType
  }) {
    return postJson<ProjectRecord, Record<string, unknown>>('/v1/projects', toSnakeCase(body))
  },

  /**
   * The type a folder would get if it were registered right now, and why
   * (plan 145). It reads filesystem markers and writes nothing: no project row
   * and no trust decision. The new-project dialog preselects this and shows the
   * source as its reason; an explicit pick always wins over it.
   */
  getProjectDefaultType(root: string) {
    return api
      .get<{ projectType: ProjectType; source: ProjectTypeDefaultSource }>('/v1/projects/default-type', { params: { root } })
      .then((res) => res.data)
  },

  projectGet(id: string) {
    return api.get<ProjectRecord>(`/v1/projects/${encodeURIComponent(id)}`).then((res) => res.data)
  },

  projectUpdate(id: string, body: Partial<{ name: string; icon: string; description: string; instructions: string; memoryScope: string; resourceAccess: boolean; trust: boolean; projectType: ProjectType; taskNotify: TaskNotifyTarget[]; batchSandbox: boolean }>) {
    return api
      // axios reads the second type argument as the whole response, not the
      // request body, so naming the body there left res.data as unknown.
      .patch<ProjectRecord>(`/v1/projects/${encodeURIComponent(id)}`, toSnakeCase(body))
      .then((res) => res.data)
  },

  projectPin(id: string, pinned: boolean) {
    return postJson<{ ok: boolean }, { pinned: boolean }>(`/v1/projects/${encodeURIComponent(id)}/pin`, { pinned })
  },

  /** What deleting this project would take with it: its conversations and cron jobs, and whether a run is in flight. */
  projectDeletePreview(id: string) {
    return api
      .get<{ sessions: number; cron_jobs: number; running: boolean }>(`/v1/projects/${encodeURIComponent(id)}/delete-preview`)
      .then((res) => res.data)
  },

  projectDelete(id: string) {
    return api.delete<{ ok: boolean }>(`/v1/projects/${encodeURIComponent(id)}`).then((res) => res.data)
  },

  projectSessions(id: string) {
    return api
      .get<{ sessions?: ProjectSessionRecord[] }>(`/v1/projects/${encodeURIComponent(id)}/sessions`)
      .then((res) => (Array.isArray(res.data?.sessions) ? res.data.sessions : []))
  },

  /** One page of the project's conversation table: searched by title, ordered
   * by creation or update time on the server, with each row's model, message
   * count and heartbeat. */
  projectSessionsPage(id: string, query: ListQuery) {
    return api
      .get<{ sessions?: ProjectSessionRow[] } & ListPageMeta>(`/v1/projects/${encodeURIComponent(id)}/sessions`, {
        params: listParams(query),
      })
      .then((res) => ({
        rows: Array.isArray(res.data?.sessions) ? res.data.sessions : [],
        total: Number(res.data?.total ?? 0),
        page: Number(res.data?.page ?? 1),
        pageSize: Number(res.data?.pageSize ?? query.pageSize),
      }))
  },

  projectSessionCreate(id: string, title: string) {
    return postJson<{ id: string; title: string }, { title: string }>(`/v1/projects/${encodeURIComponent(id)}/sessions`, { title })
  },

  /**
   * Opens a task of a batch project — or one more execution of one (plan 149).
   * `taskId` names an existing task, whose new execution starts from the
   * inputs the previous one was given; leaving it out makes a new task whose
   * first message is its content. `origin: 'web'` records the door it came in
   * by, so a business system's tasks and a person's are told apart.
   */
  createTaskSession(projectId: string, body: { title?: string; taskId?: string; externalRef?: string }) {
    const payload = { ...body, origin: 'web' }
    return postJson<{
      id: string
      title: string
      project: ProjectRecord
      task: { id: string; title: string; externalRef: string; origin: string }
      execution: { seq: number; status: string; workspace: string; workspaceRel: string }
    }, typeof payload>(`/v1/projects/${encodeURIComponent(projectId)}/sessions`, payload)
  },

  /**
   * One page of a batch project's tasks (plan 153): the search reads the title,
   * the external reference and the id, and the status filter keeps the tasks
   * whose newest execution holds it. This endpoint pages by `limit` rather than
   * the list convention's `page_size`, and answers no page of its own, so the
   * page here is the one asked for, clamped to what the total allows — exactly
   * what the store does with an offset past the end.
   */
  listProjectTasks(projectId: string, query: ListQuery) {
    const pageSize = query.pageSize || 10
    const params = new URLSearchParams({ page: String(query.page || 1), limit: String(pageSize) })
    if (query.q) params.set('q', query.q)
    const status = String(query.status ?? '').trim()
    if (status) params.set('status', status)
    return api
      .get<{ items?: ProjectTaskRow[]; total?: number }>(`/v1/projects/${encodeURIComponent(projectId)}/tasks`, { params })
      .then((res) => {
        const rows = Array.isArray(res.data?.items) ? res.data.items : []
        const total = Number(res.data?.total ?? 0)
        const lastPage = Math.max(1, Math.ceil(total / pageSize))
        return { rows, total, page: Math.min(query.page || 1, lastPage), pageSize }
      })
  },

  /** One task with the page of its execution history the table draws. */
  getTask(taskId: string, query: ListQuery) {
    const pageSize = query.pageSize || 10
    const params = new URLSearchParams({ page: String(query.page || 1), limit: String(pageSize) })
    return api
      .get<{ task?: TaskRecord; executions?: { items?: TaskExecutionRow[]; total?: number } }>(
        `/v1/tasks/${encodeURIComponent(taskId)}`,
        { params },
      )
      .then((res) => {
        const rows = Array.isArray(res.data?.executions?.items) ? res.data.executions.items : []
        const total = Number(res.data?.executions?.total ?? 0)
        const lastPage = Math.max(1, Math.ceil(total / pageSize))
        return {
          task: res.data?.task ?? null,
          rows,
          total,
          page: Math.min(query.page || 1, lastPage),
          pageSize,
        }
      })
  },

  /**
   * The recipients this project's channels have already spoken to (plan 151):
   * the notification dialog picks one instead of asking for an id nobody
   * remembers. It only reads — opening a conversation is what records one.
   */
  getChannelTargets(projectId: string) {
    return api
      .get<{ items?: ChannelTargetRow[] }>(`/v1/projects/${encodeURIComponent(projectId)}/channel-targets`)
      .then((res) => (Array.isArray(res.data?.items) ? res.data.items : []))
  },

  projectMcp(id: string) {
    return api.get<ProjectMcpRecord>(`/v1/projects/${encodeURIComponent(id)}/mcp`).then((res) => res.data)
  },

  /** Record the decision for the project entries named in `decide` — allow when
   * the name is also in `allow`, decline otherwise — and leave every other
   * entry as it was; this is also how a declined entry is allowed again. Without
   * `decide` the endpoint decides the whole undecided set, which is what the
   * terminal's startup prompt does.
   *
   * `fingerprints` carries each decided entry's fingerprint as the page showed
   * it; the server records nothing and answers 409 when any entry no longer
   * matches. It travels as an array — postJson snake-cases object keys, which
   * would corrupt an object keyed by entry name (`my-server` → `my_server`). */
  projectMcpConsent(id: string, allow: string[], decide?: string[], fingerprints?: Array<{ name: string; fingerprint: string }>) {
    const body: { allow: string[]; decide?: string[]; fingerprints?: Array<{ name: string; fingerprint: string }> } =
      decide ? { allow, decide, fingerprints } : { allow }
    return postJson<{ ok: boolean }, typeof body>(`/v1/projects/${encodeURIComponent(id)}/mcp/consent`, body)
  },

  projectLsp(id: string) {
    return api.get<ProjectLspRecord>(`/v1/projects/${encodeURIComponent(id)}/lsp`).then((res) => res.data)
  },

  /** One page of the project's language-server table: pending, allowed and
   * denied entries as one list (a pending entry first), searched by id and
   * summary on the server. A pending entry is the only one the server has a
   * summary for. */
  projectLspPage(id: string, query: ListQuery) {
    return api
      .get<{ rows?: ProjectLspRow[]; trusted?: boolean; notes?: string[]; autoAllow?: boolean } & ListPageMeta>(
        `/v1/projects/${encodeURIComponent(id)}/lsp`,
        { params: listParams(query) },
      )
      .then((res) => ({
        rows: Array.isArray(res.data?.rows) ? res.data.rows : [],
        trusted: Boolean(res.data?.trusted),
        notes: Array.isArray(res.data?.notes) ? res.data.notes : [],
        autoAllow: res.data?.autoAllow === true,
        total: Number(res.data?.total ?? 0),
        page: Number(res.data?.page ?? 1),
        pageSize: Number(res.data?.pageSize ?? query.pageSize),
      }))
  },

  /** Same two shapes as the MCP consent above: `decide` names the one entry
   * this click decides, and a declined entry has no other way back.
   * `fingerprints` (id in `name`) binds the decision to the entry the page
   * showed; array for the same key-rewrite reason as above. */
  projectLspConsent(id: string, allow: string[], decide?: string[], fingerprints?: Array<{ name: string; fingerprint: string }>) {
    const body: { allow: string[]; decide?: string[]; fingerprints?: Array<{ name: string; fingerprint: string }> } =
      decide ? { allow, decide, fingerprints } : { allow }
    return postJson<{ ok: boolean; allowed: string[] }, typeof body>(`/v1/projects/${encodeURIComponent(id)}/lsp/consent`, body)
  },

  /** The project's undecided MCP and language-server entries in one read,
   * with the "always allow" switch — the session confirmation dialog's whole
   * question. Two empty groups mean there is nothing to ask. */
  projectServersPending(id: string) {
    return api
      .get<ProjectServersPending>(`/v1/projects/${encodeURIComponent(id)}/servers/pending`)
      .then((res) => ({
        mcp: Array.isArray(res.data?.mcp) ? res.data.mcp : [],
        lsp: Array.isArray(res.data?.lsp) ? res.data.lsp : [],
        autoAllow: res.data?.autoAllow === true,
      }))
  },

  /** Record the session dialog's whole answer at once: every listed entry
   * decided — checked means allowed, unchecked means declined — and
   * `alwaysAllow` turning the switch on with it. Each choice carries the
   * fingerprint the dialog showed, so a project file that moved under the
   * operator is refused whole (409) and the dialog asks again. The choices
   * travel as arrays for the same key-rewrite reason as `projectMcpConsent`:
   * postJson snake-cases object keys, which would corrupt an object keyed by
   * entry name. */
  projectServersConsent(id: string, body: ProjectServersConsent) {
    return postJson<
      { ok: boolean },
      { mcp: ProjectServerChoice[]; lsp: ProjectServerChoice[]; alwaysAllow: boolean }
    >(`/v1/projects/${encodeURIComponent(id)}/servers/consent`, body)
  },

  /** Turn the project's "always allow" switch: on, undecided entries load
   * without asking; off, new and changed entries ask again. */
  projectServersAutoAllow(id: string, on: boolean) {
    return putRaw<{ ok: boolean; on: boolean }>(`/v1/projects/${encodeURIComponent(id)}/servers/auto-allow`, { on })
  },

  agentRuleFiles() {
    return api.get<{ files: Array<{ name: string; exists: boolean; sizeBytes?: number; updatedAt?: number }> }>('/rules/agent').then((res) => res.data)
  },

  /** One page of the rule-file table: searched by file name and counted on
   * the server. */
  agentRuleFilesPage(query: ListQuery) {
    return api
      .get<{ files?: RuleFileSummary[] } & ListPageMeta>('/rules/agent', { params: listParams(query) })
      .then((res) => ({
        rows: Array.isArray(res.data?.files) ? res.data.files : [],
        total: Number(res.data?.total ?? 0),
        page: Number(res.data?.page ?? 1),
        pageSize: Number(res.data?.pageSize ?? query.pageSize),
      }))
  },

  // Rule files travel as their raw text on save; a read always answers one
  // JSON shape, so a file that does not exist yet is never mistaken for one
  // whose text happens to look like a status reply.
  agentRuleFile(name: string) {
    return api.get<RuleFileContent>(`/rules/agent/${encodeURIComponent(name)}`).then((res) => res.data)
  },

  saveAgentRuleFile(name: string, content: string) {
    return api
      .put<RuleFileSaveResponse>(`/rules/agent/${encodeURIComponent(name)}`, content, { headers: { 'Content-Type': 'text/plain' } })
      .then((res) => res.data)
  },

  projectRuleFiles(projectId: string) {
    return api.get<{ files: Array<{ dir: string; exists: boolean; sizeBytes?: number; updatedAt?: number }>; create: string[] }>(`/rules/project/${encodeURIComponent(projectId)}`).then((res) => res.data)
  },

  /** One page of the project's rule-file table: searched by file path and
   * counted on the server. `create` still names the directory layers that hold
   * no file yet, so the create dialog can offer them whatever the search
   * leaves. */
  projectRuleFilesPage(projectId: string, query: ListQuery) {
    return api
      .get<{ files?: ProjectRuleFileRow[]; create?: string[] } & ListPageMeta>(
        `/rules/project/${encodeURIComponent(projectId)}`,
        { params: listParams(query) },
      )
      .then((res) => ({
        rows: Array.isArray(res.data?.files) ? res.data.files : [],
        create: Array.isArray(res.data?.create) ? res.data.create : [],
        total: Number(res.data?.total ?? 0),
        page: Number(res.data?.page ?? 1),
        pageSize: Number(res.data?.pageSize ?? query.pageSize),
      }))
  },

  projectRuleFile(projectId: string, dir: string) {
    return api
      .get<RuleFileContent>(`/rules/project/${encodeURIComponent(projectId)}/file`, { params: dir ? { dir } : undefined })
      .then((res) => res.data)
  },

  saveProjectRuleFile(projectId: string, dir: string, content: string) {
    return api
      .put<RuleFileSaveResponse>(`/rules/project/${encodeURIComponent(projectId)}/file`, content, {
        params: dir ? { dir } : undefined,
        headers: { 'Content-Type': 'text/plain' },
      })
      .then((res) => res.data)
  },

  // A project space's own permission rules: read, changed and probed against
  // that project's settings, whichever project the gateway was launched in.
  projectPermissionRules(projectId: string) {
    return api
      .get<{ applies: boolean; rules: PermissionRuleRecord[] }>(`/v1/projects/${encodeURIComponent(projectId)}/permissions/rules`)
      .then((res) => ({ applies: Boolean(res.data?.applies), rules: Array.isArray(res.data?.rules) ? res.data.rules : [] }))
  },

  /** One page of the project's permission table: searched over the tool a rule
   * names and the rule's own text, counted on the server. */
  projectPermissionRulesPage(projectId: string, query: ListQuery) {
    return api
      .get<{ rules?: ProjectPermissionRuleRow[]; applies?: boolean } & ListPageMeta>(
        `/v1/projects/${encodeURIComponent(projectId)}/permissions/rules`,
        { params: listParams(query) },
      )
      .then((res) => ({
        rows: Array.isArray(res.data?.rules) ? res.data.rules : [],
        applies: Boolean(res.data?.applies),
        total: Number(res.data?.total ?? 0),
        page: Number(res.data?.page ?? 1),
        pageSize: Number(res.data?.pageSize ?? query.pageSize),
      }))
  },

  projectPermissionUpdate(projectId: string, body: Omit<PermissionUpdateBody, 'destination'>) {
    return postJson<{ ok: boolean; rules: PermissionRuleRecord[] }, Omit<PermissionUpdateBody, 'destination'>>(
      `/v1/projects/${encodeURIComponent(projectId)}/permissions/updates`,
      body,
    )
  },

  projectPermissionExplain(projectId: string, params: { toolName: string; input?: string }) {
    return api
      .get<PermissionExplainResponse>(`/v1/projects/${encodeURIComponent(projectId)}/permissions/explain`, {
        params: { tool_name: params.toolName, input: params.input ?? '' },
      })
      .then((res) => res.data)
  },

  sessionPresetCurrent(sessionId: string) {
    return api
      .get<{ current: string | null; description?: string }>('/permissions/session-preset', { params: { session_id: sessionId } })
      .then((res) => res.data)
  },

  approvalDefault() {
    return api.get<{ current: string | null; description?: string }>('/permissions/approval-default').then((res) => res.data)
  },

  saveApprovalDefault(preset: string) {
    return putRaw<{ current: string; description?: string }>('/permissions/approval-default', { preset })
  },

  /** The install's batch.sandbox_default: what a new batch project's sandbox
   *  switch starts at (plans/216). */
  batchSandboxDefault() {
    return api.get<{ sandbox_default: boolean }>('/permissions/batch-sandbox-default').then((res) => res.data)
  },

  saveBatchSandboxDefault(sandboxDefault: boolean) {
    return putRaw<{ sandbox_default: boolean }>('/permissions/batch-sandbox-default', { sandbox_default: sandboxDefault })
  },

  sessionPreset(sessionId: string, preset: string) {
    return postJson<{ ok: boolean; description?: string }, { sessionId: string; preset: string }>('/permissions/session-preset', { sessionId, preset })
  },

  configFile() {
    return api.get<{ path: string; agentId?: string; yaml: string }>('/config').then((res) => res.data)
  },

  /**
   * The keys forebrain.yaml supports, from the loader's own list (plan 207
   * §3.6): the configuration editor's「不存在」lines read it rather than a copy,
   * so the file's whitelist has one source.
   */
  configFileSchema() {
    return api.get<{ keys: string[] }>('/config/file-schema').then((res) => res.data)
  },

  /**
   * Every setting the settings page draws, by configuration path (plan 191
   * §3.1): the value each one holds, and — for a credential — only whether it
   * is set and its last four characters. `meta` carries the two facts the page
   * lays itself out from: whether this machine has a sandbox to configure at
   * all, and the built-in handoff prompt the field's 恢复默认 button restores.
   */
  settings() {
    // Read raw, not through the axios interceptor: the snapshot's values and
    // secrets are keyed by configuration path (`cron.retention_days`,
    // `approval_preset`), and a deep key rewrite would rename every one of
    // them — the page would then read its own defaults as if they were the
    // stored values. Only meta is the gateway's snake_case, translated here
    // and only here (the same rule getRawJSON's readers follow).
    return gatewayFetch(`${API_BASE}/settings`).then(async (res) => {
      if (!res.ok) throw new GatewayHttpError(res.status, await gatewayErrorText(res))
      const raw = (await res.json()) as {
        values?: Record<string, unknown>
        secrets?: Record<string, { set?: boolean; last4?: unknown }>
        meta?: {
          approval_presets_visible?: boolean
          builtin_handoff_prompt?: string
          claude_code_available?: boolean
        }
      }
      const snapshot: SettingsSnapshot = {
        values: raw.values ?? {},
        secrets: Object.fromEntries(
          Object.entries(raw.secrets ?? {}).map(([path, fact]) => [
            path,
            { set: fact?.set === true, last4: String(fact?.last4 ?? '') },
          ]),
        ),
        meta: {
          approvalPresetsVisible: raw.meta?.approval_presets_visible !== false,
          builtinHandoffPrompt: raw.meta?.builtin_handoff_prompt ?? '',
          claudeCodeAvailable: raw.meta?.claude_code_available === true,
        },
      }
      return snapshot
    })
  },

  /**
   * Saves one group: the paths whose value changed, and the credentials the user
   * replaced. A credential left out — or sent empty — keeps what is stored, and
   * one request's paths are written together or not at all.
   */
  saveSettings(values: Record<string, unknown>, secrets: Record<string, string> = {}) {
    return api
      .patch<{ saved: boolean; applies: string }>('/settings', { values, secrets })
      .then((res) => res.data)
  },

  /**
   * Whether this machine may offer the approval presets at all. A gateway with
   * no usable sandbox has one posture — full access — so the settings tab is
   * gone and the composer's switch is fixed; the answer is the same field the
   * settings page reads for the sandbox's own switches (plan 215 §3.4).
   */
  approvalPresetsVisible() {
    return forebrainApi.approvalPresetSwitch().then((state) => state.visible)
  },

  /**
   * The composer's preset switch in one read: whether this machine has a
   * sandbox to choose about (`visible`), and whether a --yolo gateway fixes
   * every conversation at full access anyway (`fixed`).
   */
  approvalPresetSwitch() {
    // Raw for the same reason settings() is: the fields' own names are the
    // gateway's snake_case, and the interceptor would rename them into ones
    // this read never finds — making every machine look like it has a sandbox.
    return gatewayFetch(`${API_BASE}/config`).then(async (res) => {
      if (!res.ok) throw new GatewayHttpError(res.status, await gatewayErrorText(res))
      const raw = (await res.json()) as { approval_presets_visible?: boolean; approval_preset_fixed?: boolean }
      return { visible: raw.approval_presets_visible !== false, fixed: raw.approval_preset_fixed === true }
    })
  },

  saveConfigFile(yaml: string) {
    // PUT, the method the file's endpoint answers; a POST here would be a 405
    // the page would only show as the transport's own words.
    return putRaw<{ saved: boolean }>('/config', { yaml })
  },

  // Channels belong to a project, so they are read and written through the
  // project's own route.
  projectChannels(projectId: string) {
    return api.get<{ projectId?: string; kinds?: string[]; channels: Record<string, unknown> }>(
      `/v1/projects/${encodeURIComponent(projectId)}/channels`,
    ).then((res) => res.data)
  },

  /**
   * Every channel kind of the project as the server stores it, read through
   * `getRawJSON`: the keys of a channel's field map are the channel's own
   * (`app_id`, `app_secret`) and the camelCase interceptor would rename them
   * into keys the channel driver never reads. Writing one channel back means
   * sending the whole map, so this is the read a save starts from.
   */
  async projectChannelsRaw(projectId: string) {
    const answer = await getRawJSON<{ kinds?: string[]; channels?: Record<string, Record<string, unknown>> }>(
      `/v1/projects/${encodeURIComponent(projectId)}/channels`,
      new URLSearchParams(),
    )
    return {
      kinds: Array.isArray(answer.kinds) ? answer.kinds.map(String) : [],
      channels: answer.channels && typeof answer.channels === 'object' ? answer.channels : {},
    }
  },

  /**
   * One page of the project's channel table. Raw for the same reason
   * `projectChannelsRaw` is: each row's `fields` map is keyed by the channel's
   * own spelling, so the camelCase interceptor would rename the values a user
   * typed.
   */
  async projectChannelsPage(projectId: string, query: ListQuery) {
    const answer = await getRawJSON<{ rows?: Record<string, unknown>[]; total?: number; page?: number; page_size?: number }>(
      `/v1/projects/${encodeURIComponent(projectId)}/channels`,
      listParams(query),
    )
    return {
      rows: Array.isArray(answer.rows) ? answer.rows.map(projectChannelRowFromWire) : [],
      total: Number(answer.total ?? 0),
      page: Number(answer.page ?? 1),
      pageSize: Number(answer.page_size ?? query.pageSize),
    }
  },

  saveProjectChannels(projectId: string, channels: Record<string, unknown>) {
    return api.put<{ applied: boolean }>(
      `/v1/projects/${encodeURIComponent(projectId)}/channels`,
      toSnakeCase(channels),
    ).then((res) => res.data)
  },

  /** One page of the install-wide models table (plan 265): searched over
   * service, model and endpoint on the server, in storage order, and answered
   * with the agent's current default row. */
  llmModelsPage(query: ListQuery) {
    return api
      .get<{ models?: LlmModelRow[]; defaultModelId?: string; agentId?: string } & ListPageMeta>('/llm-models', {
        params: listParams(query),
      })
      .then((res) => ({
        rows: Array.isArray(res.data?.models) ? res.data.models : [],
        total: Number(res.data?.total ?? 0),
        page: Number(res.data?.page ?? 1),
        pageSize: Number(res.data?.pageSize ?? query.pageSize),
        defaultModelId: String(res.data?.defaultModelId ?? ''),
      }))
  },

  /** The one list every model picker reads: the install's rows in configured
   * order, each with the endpoint its requests go to and its thinking levels.
   * It carries nothing about a key. */
  llmModelChoices() {
    return api
      .get<LlmModelChoice[] | { choices?: LlmModelChoice[] }>('/llm-models/choices')
      .then((res) => (Array.isArray(res.data) ? res.data : (res.data?.choices ?? [])))
  },

  /** Adds one row. A duplicate of four fields is refused with the row that
   * already has them (the refusal's `existingId`). */
  createLlmModel(body: LlmModelWrite) {
    return sendJSON<LlmModelRow>('POST', '/llm-models', body)
  },

  /** Rewrites one row. A field left out keeps the stored value — the drawer
   * that edits only the advanced settings sends no identity. */
  updateLlmModel(id: string, body: LlmModelWrite) {
    return sendJSON<LlmModelRow>('PUT', `/llm-models/${encodeURIComponent(id)}`, body)
  },

  /** Removes one row. A model an agent defaults to, or one a subagent, the
   * plan review or the goal evaluator pins by id, is refused with every owner it
   * has (the refusal's `defaultFor` and `pinnedBy`). */
  deleteLlmModel(id: string) {
    return sendJSON<void>('DELETE', `/llm-models/${encodeURIComponent(id)}`)
  },

  /** Makes one row the current agent's default model. */
  setDefaultLlmModel(id: string) {
    return sendJSON<{ agentId: string; defaultModelId: string }>(
      'PUT',
      `/llm-models/${encodeURIComponent(id)}/default`,
    )
  },

  /** Fetches a plan's key again for one subscription row — the user rotated it
   *  in the provider's console. A row whose sign-in stores no key answers that
   *  the sign-in is the credential. */
  refreshLlmModelKey(id: string) {
    return sendJSON<{ ok: boolean }>('POST', `/llm-models/${encodeURIComponent(id)}/refresh-key`)
  },

  /** Sends the smallest real request a configured model accepts. A failed probe
   * is an answer, not an HTTP error: the page shows the sentence beside the
   * button. */
  testLlmModel(body: LlmModelWrite & { id?: string }) {
    return sendJSON<{ ok: boolean; error?: string }>('POST', '/llm-models/test', body)
  },

  /** Which models the provider a not-yet-saved row points at lets the key use,
   *  asked live. An empty list is also what a refused key or an unreachable
   *  endpoint answers: the form then falls back to typing the name. */
  listLlmProviderModels(body: { provider: string; baseUrl: string; apiPath: string; apiKey: string; urlVerbatim?: boolean }) {
    return sendJSON<{ models: string[] }>('POST', '/llm-models/provider-models', toSnakeCase(body))
  },

  /** What a model can do by default, for a form whose values may not be stored
   * yet. `effortsKnown` false means no source lists its levels. */
  llmModelCatalogCaps(query: {
    provider: string
    model: string
    baseUrl?: string
    id?: string
    /** The row's own answer about where its data lives; '' asks the model name
     *  alone. */
    catalogProvider?: string
    /** The protocol the form is on: it decides which levels can actually be
     *  sent, so the dropdown never offers one the client drops. Omitted when
     *  nobody has named one yet. */
    apiPath?: string
  }) {
    return api.get<LlmModelCatalogCaps>('/llm-models/catalog-caps', { params: toSnakeCase(query) }).then((res) => res.data)
  },

  /** The built-in providers the form is built from, the protocols a model can
   * speak, and the id the custom entry carries. */
  llmProviders() {
    return api.get<LlmProvidersListing>('/llm-providers').then((res) => ({
      providers: Array.isArray(res.data?.providers) ? res.data.providers : [],
      protocols: Array.isArray(res.data?.protocols) ? res.data.protocols : [],
      customId: String(res.data?.customId ?? 'custom'),
    }))
  },

  /** The subscriptions a surface can sign in to, in display order, each with
   * how its sign-in stands today. */
  subscriptions() {
    return api
      .get<SubscriptionRow[] | { subscriptions?: SubscriptionRow[] }>('/subscriptions')
      .then((res) => (Array.isArray(res.data) ? res.data : (res.data?.subscriptions ?? [])))
  },

  /** What a finished sign-in unlocked: one entry per model per plan. */
  subscriptionOffers(id: string) {
    return api
      .get<SubscriptionOffer[] | { offers?: SubscriptionOffer[] }>(`/subscriptions/${encodeURIComponent(id)}/offers`)
      .then((res) => (Array.isArray(res.data) ? res.data : (res.data?.offers ?? [])))
  },

  /** A plan's remaining allowance for one subscription. A sign-in without a
   *  meter answers supported=false; a vendor refusal is an error the page
   *  swallows, because the meter is optional. */
  async subscriptionUsage(id: string): Promise<SubscriptionUsage> {
    // The gateway answers in its own snake_case wire shape, and this read
    // keeps it: the shared interceptor camelCases every response, which would
    // rename `signed_in` to `signedIn` and every window's `remaining_percent`
    // to `remainingPercent` — and the page reads the wire's own spelling.
    const wire = await getRawJSON<{
      supported?: boolean
      signed_in?: boolean
      model?: string
      windows?: SubscriptionUsageWindow[]
      models?: SubscriptionUsageModel[]
    }>(`/subscriptions/${encodeURIComponent(id)}/usage`, new URLSearchParams())
    return {
      supported: wire.supported === true,
      signedIn: wire.signed_in === true,
      model: String(wire.model ?? ''),
      windows: Array.isArray(wire.windows) ? wire.windows : [],
      models: Array.isArray(wire.models) ? wire.models : [],
    }
  },

  /** Writes the chosen offers as model rows. A plan holding several keys asks
   * which one (409 `keyChoice`), an empty pool asks for consent to create one
   * (409 `needsKeyConsent`). */
  provisionSubscription(
    id: string,
    body: {
      offers: {
        provider: string
        model: string
        baseUrl: string
        apiPath: string
        /** May the agent pick this row for a subagent on its own (283)? */
        subagentAllowed?: boolean
      }[]
      keyId?: string
      createKey?: boolean
      /** The API key a plan asks the user to paste (plan 281). */
      key?: string
    },
  ) {
    return sendJSON<{ ids: string[] }>('POST', `/subscriptions/${encodeURIComponent(id)}/provision`, body)
  },

  /** One page of the operator's variables table. The value never comes back:
   * only whether one is set and its last four characters. */
  envVarsPage(query: ListQuery) {
    return api
      .get<{ vars?: EnvVarRow[] } & ListPageMeta>('/env-vars', { params: listParams(query) })
      .then((res) => ({
        rows: Array.isArray(res.data?.vars) ? res.data.vars : [],
        total: Number(res.data?.total ?? 0),
        page: Number(res.data?.page ?? 1),
        pageSize: Number(res.data?.pageSize ?? query.pageSize),
      }))
  },

  /** Sets one variable. An empty value is refused: "nothing" is the delete. */
  setEnvVar(name: string, value: string) {
    return sendJSON<{ name: string }>('PUT', `/env-vars/${encodeURIComponent(name)}`, { value })
  },

  deleteEnvVar(name: string) {
    return sendJSON<void>('DELETE', `/env-vars/${encodeURIComponent(name)}`)
  },

  /** Begins a browser sign-in for one provider and answers the id to poll. The
   *  flow runs in the gateway — a page cannot print a status line or open a
   *  window on the machine the gateway sits on — and it saves the credential the
   *  same way the terminal's /connect does, so one login serves both surfaces.
   *  When the machine already holds a reusable login (or a login that stands
   *  while only the model listing is unreachable), the gateway answers the
   *  request itself with `status: 'complete'` and the base URL — there is no
   *  login to poll. `force` skips that shortcut: replacing the account is the
   *  point, so the flow runs even when the stored login works. */
  async startProviderLogin(provider: ProviderLoginProvider, opts?: { force?: boolean }) {
    const query = opts?.force ? '?force=1' : ''
    const res = await gatewayFetch(`${API_BASE}/auth/login/${provider}${query}`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
    })
    if (!res.ok) throw new GatewayHttpError(res.status, await gatewayErrorText(res))
    return toCamelCase(await res.json()) as {
      provider: string
      loginId?: string
      status?: 'pending' | 'complete'
      baseUrl?: string
      account?: SubscriptionAccount
      canLogout?: boolean
    }
  },

  /** One poll of a running sign-in. `null` is the gateway no longer knowing
   * the id: it restarted, or the finished login was pruned after its retention
   * ran out. Either way polling it again can only ever answer the same. */
  async providerLoginStatus(provider: ProviderLoginProvider, loginId: string) {
    const res = await gatewayFetch(`${API_BASE}/auth/login/${provider}/${encodeURIComponent(loginId)}`)
    if (res.status === 404) return null
    if (!res.ok) throw new GatewayHttpError(res.status, await gatewayErrorText(res))
    return toCamelCase(await res.json()) as ProviderLoginStatus
  },

  /** Hands the gateway the address a user pasted from their browser after
   * approving a ChatGPT sign-in whose redirect could not reach the gateway's
   * machine. 202 means the flow took it (the poll reports the ending); a
   * refusal is a short reason code. */
  async submitProviderLoginCallback(provider: ProviderLoginProvider, loginId: string, url: string) {
    const res = await gatewayFetch(`${API_BASE}/auth/login/${provider}/${encodeURIComponent(loginId)}/callback`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ url }),
    })
    if (!res.ok) throw new GatewayHttpError(res.status, await gatewayErrorText(res))
  },

  /** Ends a sign-in the page walked away from. An id the gateway already
   *  forgot is over either way, so its 404 is not a failure here. */
  async cancelProviderLogin(provider: ProviderLoginProvider, loginId: string) {
    const res = await gatewayFetch(`${API_BASE}/auth/login/${provider}/${encodeURIComponent(loginId)}/cancel`, {
      method: 'POST',
    })
    if (!res.ok && res.status !== 404) throw new GatewayHttpError(res.status, await gatewayErrorText(res))
  },

  /** Removes one subscription's stored sign-in. The model rows it wrote stay;
   *  their calls fail until the user signs in again. 204 is the plain success;
   *  a 409 with `externalLogin` says an environment variable or the official
   *  client will sign this machine back in (the stored login was still
   *  removed); anything else is a failure worth retrying. */
  async logoutSubscription(id: string) {
    const res = await gatewayFetch(`${API_BASE}/subscriptions/${encodeURIComponent(id)}/logout`, {
      method: 'POST',
    })
    if (!res.ok) throw new GatewayHttpError(res.status, await gatewayErrorText(res))
  },

  hooks() {
    return api.get<{ hooks: HooksSettingsRecord; knownTypes: string[]; events: string[] }>('/hooks')
      .then((res) => res.data)
  },

  /** One page of the hooks table: the stored map flattened to one row per
   * command, searched over event, matcher and command. An edit or a delete
   * writes the whole map back, so it reads `hooks()` first and locates its row
   * by the two indices this page carries. */
  hooksPage(query: ListQuery) {
    return api
      .get<{ rows?: HookRowRecord[]; knownTypes?: string[]; events?: string[] } & ListPageMeta>('/hooks', {
        params: listParams(query),
      })
      .then((res) => ({
        rows: Array.isArray(res.data?.rows) ? res.data.rows : [],
        knownTypes: Array.isArray(res.data?.knownTypes) ? res.data.knownTypes : [],
        events: Array.isArray(res.data?.events) ? res.data.events : [],
        total: Number(res.data?.total ?? 0),
        page: Number(res.data?.page ?? 1),
        pageSize: Number(res.data?.pageSize ?? query.pageSize),
      }))
  },

  saveHooks(hooks: HooksSettingsRecord) {
    return api.put<{ applied: boolean }>('/hooks', toSnakeCase({ hooks })).then((res) => res.data)
  },

  /** What the gateway knows about itself for the settings page's runtime tab:
   * its state, the auth mode it reads requests under, how many primary agents
   * are configured and where its data lives. The version and the address the
   * browser reached are the browser's own. */
  runtimeInfo() {
    return api.get<RuntimeInfo>('/runtime').then((res) => res.data)
  },

  /** One page of the event log (plan 287): the records of the range and the
   * dimensions asked for, newest first, with the counts the level buttons and
   * the histogram draw. Filtering, ordering and slicing happen in the gateway;
   * `@/lib/logs` builds the query. */
  logs(query: LogQuery) {
    return api.get<LogPage>('/logs', { params: query }).then((res) => res.data)
  },

  /** One model call as the log page opens it: the request it sent, the
   * response it read, a summary of what came back, and the calls that were in
   * flight with it. */
  logExchange(day: string, id: string) {
    return api.get<LogExchange>('/logs/exchange', { params: { day, id } }).then((res) => res.data)
  },

  /** One payload file, decompressed, as a byte window (offset/limit). `total`
   * is the whole file's size from `X-Log-Blob-Bytes` — what "load the rest" and
   * the download are measured against. The body is plain text, never JSON. */
  logBlob(day: string, name: string, offset?: number, limit?: number): Promise<LogBlobText> {
    const params: Record<string, string | number> = { day, name }
    if (offset) params.offset = offset
    if (limit) params.limit = limit
    return api
      .get<string>('/logs/blob', {
        params,
        responseType: 'text',
        transformResponse: [(data: unknown) => data],
      })
      .then((res) => ({
        text: typeof res.data === 'string' ? res.data : String(res.data ?? ''),
        total: Number(res.headers['x-log-blob-bytes'] ?? 0),
      }))
  },

  /** Where one payload is downloaded whole. The browser's own save requests it,
   * cookie and all, so a whole 1MB request body never rides through JS. */
  logBlobDownloadUrl(day: string, name: string): string {
    const params = new URLSearchParams({ day, name, download: '1' })
    return `${API_BASE}/logs/blob?${params.toString()}`
  },

  // Retention is the install's configuration, so it lives apart from the
  // per-project cron routes. null removes the key: the default applies.
  cronSettings() {
    return api.get<CronSettings>('/cron-settings').then((res) => res.data)
  },

  saveCronSettings(retentionDays: number | null) {
    return api
      .put<{ applied: boolean; path: string }>('/cron-settings', { retention_days: retentionDays })
      .then((res) => res.data)
  },

  cronJobs(projectId: string) {
    return api.get<{ agentId?: string; records: CronJobRecord[] }>(
      `/v1/projects/${encodeURIComponent(projectId)}/cron/jobs`,
    ).then((res) => (Array.isArray(res.data?.records) ? res.data.records : []))
  },

  /** One page of the project's scheduled-task table: searched over the name
   * and the prompt, in the order the server keeps them. */
  cronJobsPage(projectId: string, query: ListQuery) {
    return api
      .get<{ records?: CronJobRow[] } & ListPageMeta>(`/v1/projects/${encodeURIComponent(projectId)}/cron/jobs`, {
        params: listParams(query),
      })
      .then((res) => ({
        rows: Array.isArray(res.data?.records) ? res.data.records : [],
        total: Number(res.data?.total ?? 0),
        page: Number(res.data?.page ?? 1),
        pageSize: Number(res.data?.pageSize ?? query.pageSize),
      }))
  },

  // The schedule preview is the engine's own parse, so what the builder shows
  // is exactly what the scheduler will later fire.
  cronPreview(projectId: string, schedule: string) {
    return postJson<CronPreviewResponse, { schedule: string }>(
      `/v1/projects/${encodeURIComponent(projectId)}/cron/preview`,
      { schedule },
    )
  },

  cronCreate(projectId: string, body: CronJobBody) {
    return postJson<CronJobRecord, CronJobBody>(
      `/v1/projects/${encodeURIComponent(projectId)}/cron/jobs`,
      body,
    )
  },

  cronUpdate(projectId: string, id: string, body: CronJobBody) {
    return api.put<CronJobRecord>(
      `/v1/projects/${encodeURIComponent(projectId)}/cron/jobs/${encodeURIComponent(id)}`,
      toSnakeCase(body),
    ).then((res) => res.data)
  },

  cronDelete(projectId: string, id: string) {
    return api.delete<{ deleted: string }>(
      `/v1/projects/${encodeURIComponent(projectId)}/cron/jobs/${encodeURIComponent(id)}`,
    ).then((res) => res.data)
  },

  cronRunNow(projectId: string, id: string) {
    return postJson<{ started: string }, Record<string, never>>(
      `/v1/projects/${encodeURIComponent(projectId)}/cron/jobs/${encodeURIComponent(id)}/run`,
      {},
    )
  },

  cronRuns(projectId: string, id: string, limit = 20) {
    return api.get<{ records: CronRunRecord[] }>(
      `/v1/projects/${encodeURIComponent(projectId)}/cron/jobs/${encodeURIComponent(id)}/runs`,
      { params: { limit } },
    ).then((res) => (Array.isArray(res.data?.records) ? res.data.records : []))
  },

  /** One page of a scheduled task's run history, newest fire first, counted on
   * the server. */
  cronRunsPage(projectId: string, id: string, query: ListQuery) {
    return api
      .get<{ runs?: CronRunRow[] } & ListPageMeta>(
        `/v1/projects/${encodeURIComponent(projectId)}/cron/jobs/${encodeURIComponent(id)}/runs`,
        { params: listParams(query) },
      )
      .then((res) => ({
        rows: Array.isArray(res.data?.runs) ? res.data.runs : [],
        total: Number(res.data?.total ?? 0),
        page: Number(res.data?.page ?? 1),
        pageSize: Number(res.data?.pageSize ?? query.pageSize),
      }))
  },

  /** Every heartbeat on the active agent's conversations, newest set up first. */
  heartbeats() {
    return api.get<{ records: HeartbeatRecord[] }>('/heartbeats')
      .then((res) => (Array.isArray(res.data?.records) ? res.data.records : []))
  },

  heartbeat(sessionId: string) {
    return api.get<{ heartbeat: HeartbeatRecord | null }>('/heartbeat', { params: { session_id: sessionId } })
      .then((res) => res.data?.heartbeat ?? null)
  },

  saveHeartbeat(body: { sessionId: string; intervalSeconds: number; prompt: string; paused?: boolean }) {
    return putRaw<HeartbeatRecord>('/heartbeat', {
      session_id: body.sessionId,
      interval_seconds: body.intervalSeconds,
      prompt: body.prompt,
      paused: Boolean(body.paused),
    })
  },

  clearHeartbeat(sessionId: string) {
    return api.delete<{ cleared: string }>('/heartbeat', { params: { session_id: sessionId } }).then((res) => res.data)
  },

  /**
   * Stops the continuation a session is waiting to run once a usage limit
   * resets. With agentId, it stops that subagent's own continuation instead of
   * the conversation's.
   */
  cancelAutoContinue(sessionId: string, agentId?: string) {
    const id = String(agentId ?? '').trim()
    const params: Record<string, string> = { session_id: sessionId }
    if (id) params.agent_id = id
    return api.delete<{ cancelled: boolean }>('/auto-continue', { params }).then((res) => res.data)
  },

  /**
   * Answers a spent free tier's paid-tier offer: `use` records the choice and
   * resends the refused turn, `dismiss` drops the offer without spending the
   * paid rate. The offer is the runtime's, so this is the same answer the
   * terminal's key press gives.
   */
  paidTierOffer(sessionId: string, action: 'use' | 'dismiss') {
    return api
      .post<{ session_id: string; used?: boolean; dismissed?: boolean; error?: string }>(
        '/paid-tier-offer',
        undefined,
        { params: { session_id: sessionId, action } },
      )
      .then((res) => res.data)
  },

  /**
   * Answers the idle composer's next-step ghost (plan 344): `accept` records the
   * reader taking it into the draft (Tab / Right / End), clearing the unused-offer
   * backoff at once; `dismiss` records the reader typing their own message. The
   * ghost is the runtime's, so this is the same answer the terminal's key press
   * gives. Push-only live state — there is no pending offer to fetch on bind.
   */
  promptSuggestion(sessionId: string, action: 'accept' | 'dismiss') {
    return api
      .post<{ session_id: string; accepted?: boolean; dismissed?: boolean }>(
        '/prompt-suggestion',
        undefined,
        { params: { session_id: sessionId, action } },
      )
      .then((res) => res.data)
  },

  /** The offer a freshly loaded page should already be showing, if any. */
  pendingPaidTierOffer(sessionId: string) {
    return api
      .get<{ session_id: string; pending: boolean; offer?: unknown }>('/paid-tier-offer', {
        params: { session_id: sessionId },
      })
      .then((res) => res.data)
  },

  /** The peer drawer's payload (plan 200 §3): the messages waiting for this
   *  conversation's person, the files being edited under its directory, and
   *  the agents other processes host — this directory tree first, then the
   *  rest, paged. */
  peersDirectory(sessionId: string, page = 1, pageSize = 20) {
    return api
      .get<PeerDirectoryResponse>('/peers', { params: { session_id: sessionId, page, page_size: pageSize } })
      .then((res) => res.data)
  },

  /** The held messages a freshly bound page should already be showing, the
   *  same read the binding's snapshot carries. */
  sessionPeersHeld(sessionId: string) {
    return api
      .get<{ session_id: string; held: PeerHeldRow[] }>(
        `/chat/sessions/${encodeURIComponent(sessionId)}/peers/held`,
      )
      .then((res) => res.data)
  },

  /** The person's answer to one held peer message. The engine delivers the
   *  message or sends the refusal, and publishes the outcome to every page. */
  releasePeerMessage(msgId: string) {
    return api
      .post<{ msg_id: string; released: boolean }>(`/peers/held/${encodeURIComponent(msgId)}/release`)
      .then((res) => res.data)
  },

  denyPeerMessage(msgId: string) {
    return api
      .post<{ msg_id: string; released: boolean }>(`/peers/held/${encodeURIComponent(msgId)}/deny`)
      .then((res) => res.data)
  },

  permissionsExplain(params: { toolName: string; input?: string; sessionId?: string }) {
    return api
      .get<PermissionExplainResponse>('/permissions/explain', {
        params: {
          tool_name: params.toolName,
          input: params.input ?? '',
          session_id: params.sessionId ?? '',
        },
      })
      .then((res) => res.data)
  },

  fileInfo(fileId: string) {
    return api.get<FileInfo>(`/files/${encodeURIComponent(fileId)}`).then((res) => res.data)
  },

  filesUpload(
    file: File,
    sessionId?: string,
    dir?: string,
    options?: { createDir?: boolean; rememberDir?: boolean },
  ): Promise<FileUploadResult> {
    const form = new FormData()
    form.append('file', file)
    if (sessionId) form.append('session_id', sessionId)
    if (dir) form.append('dir', dir)
    if (options?.createDir) form.append('create_dir', '1')
    if (options?.rememberDir === false) form.append('remember_dir', '0')
    return gatewayFetch(`${API_BASE}/files`, {
      method: 'POST',
      body: form,
    }).then(async (r) => {
      if (!r.ok) throw new Error(await r.text())
      return toCamelCase(await r.json()) as FileUploadResult
    })
  },

  /**
   * The processes panel (plan 520): every background process running in this
   * harness process right now — the base runner and the pooled project runners,
   * across conversations. Another harness process or gateway replica is not
   * reached; the panel says so on screen.
   */
  processesList() {
    return api.get<Record<string, unknown>>('/v1/processes').then((res) => {
      const data = res.data as { processes?: unknown }
      return Array.isArray(data.processes) ? (data.processes as ProcessRecord[]) : []
    })
  },

  /**
   * Stop one background process. The answer is the engine's final snapshot:
   * `running: false` means it ended and the row may leave the list. A 409
   * (process still running after the bounded stop) rejects — the row stays.
   */
  processStop(id: number, reason?: string) {
    const body = reason ? { reason } : {}
    return postJson<ProcessRecord, typeof body>(`/v1/processes/${encodeURIComponent(String(id))}/stop`, body)
  },

  /** The bounded tail of one process's log; the process may be running or
   *  already exited. */
  processLog(id: number, tail = 200) {
    return api
      .get<ProcessLogRecord>(`/v1/processes/${encodeURIComponent(String(id))}/log`, { params: { tail } })
      .then((res) => res.data)
  },

  /**
   * Ask one side question beside the conversation (/btw, plans 540 and 542).
   * The answer is the engine's outcome — the text, a refusal while another
   * question of the conversation is being answered, or a sentence standing in
   * for an answer. It rides REST rather than the chat socket: a question is
   * asked while a turn may still be running, when that socket's inbox is busy.
   * Aborting `signal` withdraws the question. The 665s client cap leaves the
   * engine time to return its own 660s deadline instead of cancelling early.
   */
  sideQuestionAsk(sessionId: string, question: string, signal?: AbortSignal) {
    return api
      .post<SideQuestionOutcome>(`/chat/sessions/${encodeURIComponent(sessionId)}/side-questions`, { question }, { signal, timeout: 665_000 })
      .then((res) => res.data)
  },

  /** The conversation's side questions: the kept exchanges, oldest first, and
   *  the one still being answered — what a page that opens, or reopens, starts
   *  its panel from. */
  sideQuestions(sessionId: string) {
    return api
      .get<SideQuestionSnapshot>(`/chat/sessions/${encodeURIComponent(sessionId)}/side-questions`)
      .then((res) => res.data)
  },

  /** Drop the conversation's kept side questions. A question still being
   *  answered is the engine's to finish and is left alone. */
  sideQuestionsClear(sessionId: string) {
    return api
      .delete<{ ok: boolean }>(`/chat/sessions/${encodeURIComponent(sessionId)}/side-questions`)
      .then((res) => res.data)
  },
}

export default forebrainApi
