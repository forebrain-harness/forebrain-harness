import { t, type I18nKey } from '@/locales'
import { parseUnifiedDiff, type DiffRow } from '@/lib/unifiedDiff'
import type { ShellCardFile } from '@/composables/useChatStream'

/**
 * The families of question an approval can ask, in the engine's own order of
 * evaluation (pkg/safety/engine.go): which family a pending action belongs to
 * decides the question, the fact lines, and the verb of each decision button.
 * The set of tools that ask lives in the engine; this file only names the
 * question each one asks, so the card and the workbench panel can share one
 * rendering.
 */
export type ApprovalFamily =
  | 'exit_plan_mode'        // already has its own card; forwarded, not redrawn
  | 'web_fetch'             // already shipped; copy untouched
  | 'browser_act'           // one page-changing action on one site (plans 547/550)
  | 'web_search'
  | 'memory_note'
  | 'file_write'
  | 'file_edit'
  | 'apply_patch'
  | 'shell'
  | 'shell_outside_sandbox'
  | 'request_permissions'
  | 'enter_plan_mode'
  | 'mcp_tool'
  | 'protected_read'
  | 'skill_publish'
  | 'builtin_tool'          // every other built-in tool: process, capture, peer_send, … — a question of its own
  | 'fallback'              // nothing but the engine's name is known: neither a built-in tool nor an MCP call

export interface ApprovalFacts {
  family: ApprovalFamily
  /** The diff rows an edit-shaped family shows; absent = no diff. The rows
   *  are the same shape every card's diff draws (DiffBlock), line numbers
   *  only where the source carried them — a patch's bare `@@` carries none,
   *  and numbers invented there would be numbers nobody counted. */
  diff?: DiffRow[]
  /** The files an apply_patch touches, one row each (the changed-files list
   *  every card shares); present only for a multi-file patch. */
  patchFiles?: ShellCardFile[]
  /** The one or two facts this decision turns on, as plain lines in order. */
  facts: string[]
  /** Lines added / removed, when the engine can count them. */
  added?: number
  removed?: number
  /** The entries a permission request is asking for. */
  permissions?: { access: 'read' | 'write'; path: string }[]
  /** Whether a permission request would open the network. The engine's profile
   * carries no host list, so this is the only thing the wire can say. */
  network?: boolean
  /** The engine's own sentence for this decision, already first in `facts`. */
  rationale?: string
  /** The memory note's own body, shown scrollable and never truncated. */
  bodyMarkdown?: string
  /** What a sandbox-family approval changes about where the command runs.
   *  Present only for `shell_outside_sandbox`: the family's question and
   *  yes-button are worded per ask, because they are different decisions. */
  ask?: SandboxAsk
}

/**
 * The four things a sandbox-family approval can be, read from the payload the
 * engine wrote (pkg/tool/shell_tool.go). An approved retry on the host and a
 * retry kept inside the sandbox are not the same decision, so the card asks
 * each in its own words.
 */
export type SandboxAsk =
  | 'outside'             // the sandbox denied it; an approved retry runs on the host
  | 'outside_requested'   // the model asked to run outside the sandbox; nothing was denied
  | 'write_once'          // the retry stays in the sandbox and may write one path
  | 'network_once'        // the retry stays in the sandbox and may reach the network

export function sandboxAskOf(payload: Record<string, unknown>): SandboxAsk {
  if (payload.scoped_sandbox_retry === true) {
    // The engine offers one allowance or the other, never both.
    return permissionEntries(payload.additional_permissions).some((entry) => entry.access === 'write')
      ? 'write_once'
      : 'network_once'
  }
  return payload.approval_reason === 'sandbox_denied' ? 'outside' : 'outside_requested'
}

/** A pending action's payload as the engine wrote it: snake_case keys, raw. */
export function parseApprovalPayload(payloadJson: string): Record<string, unknown> {
  try {
    const parsed = JSON.parse(payloadJson) as unknown
    if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
      return parsed as Record<string, unknown>
    }
  } catch {
    // An unparseable payload still has a family (the kind) and a question.
  }
  return {}
}

/**
 * Which family a pending approval belongs to. The order is the engine's
 * evaluation order and must not be reshuffled: a sandbox-denied retry can also
 * be a shell action, so that check comes before the kind's own branch. A
 * read-only worker's elevation (`profile_elevation`) is not a sandbox
 * question: the command stays in the sandbox and gains write access for this
 * one call, which is a fact of the plain command card.
 */
export function approvalFamily(kind: string, payload: Record<string, unknown>): ApprovalFamily {
  const k = String(kind ?? '').trim().toLowerCase()
  if (k === 'exit_plan_mode') return 'exit_plan_mode'
  // user_interaction is a question, not an approval; a caller that reaches
  // this function with one has miscalled it, and fallback is the two-choice
  // card that says only what it truly knows.
  if (k === 'user_interaction') return 'fallback'
  if (payload.approval_reason === 'sandbox_denied' || payload.sandbox_permissions === 'require_escalated') {
    return 'shell_outside_sandbox'
  }
  if (k === 'request_permissions') return 'request_permissions'
  if (k === 'apply_patch') return 'apply_patch'
  if (k === 'write_file') return 'file_write'
  if (k === 'edit_file') return 'file_edit'
  // A read that asks is the protected-path read, and the engine says so in the
  // payload: markProtectedApproval (pkg/tool/permissions.go) tags every
  // authorizeRead caller — read_file, lsp, and whatever reads through them —
  // with the protected_path reason. Reading the tag rather than the tool name is
  // what keeps an lsp read from falling through to the two-choice card. A forced
  // approval that names a resolved file is the same shape without the tag.
  if (payload.approval_reason === 'protected_path' ||
    (payload.force_tool_approval === true && String(payload.resolved_file_path ?? '').trim() !== '')) {
    return 'protected_read'
  }
  if (k === 'web_search') return 'web_search'
  if (k === 'memories_add_ad_hoc_note') return 'memory_note'
  if (k.startsWith('mcp__')) return 'mcp_tool'
  if (k === 'shell') return 'shell'
  if (k === 'enter_plan_mode') return 'enter_plan_mode'
  if (k === 'web_fetch') return 'web_fetch'
  // The browser's page-changing action asks about one action on one site, and
  // the site is what the remember choice covers (pkg/safety/runtime.go's
  // BrowserAct suggestion).
  if (k === 'browser_act') return 'browser_act'
  // A publish asks one question about one skill (plan 425): its own family, so
  // the card says "publish" instead of the generic two-choice fallback.
  if (k === 'skill_publish') return 'skill_publish'
  // Every tool the source registers has a question of its own; only a name
  // that is neither a built-in tool nor an MCP call is left with the
  // two-choice card.
  if (builtinQuestionKinds.has(k)) return 'builtin_tool'
  return 'fallback'
}

/** Lines the way every surface counts them: a trailing newline is not a line. */
function textLines(text: string): number {
  if (text === '') return 0
  return text.split('\n').length - (text.endsWith('\n') ? 1 : 0)
}

/** A line count the engine wrote into the payload, or null when it wrote none.
 * The distinction matters: an absent field means "this payload predates the
 * field" and the caller must fall back, while a written 0 is the engine saying
 * nothing changed — 0 and 0 is a fact, not a missing value. */
function engineLineCount(value: unknown): number | null {
  return typeof value === 'number' && Number.isFinite(value) ? value : null
}

/** The diff rows of a full-content write: every line is an added line, and
 *  the new file's numbers are the only ones there are. Only an overwrite
 *  shows them — a new file's size is the fact line's own sentence (prototype
 *  ① draws no panel), an overwrite's body is what would replace what is there
 *  (②). */
function writeDiff(content: string, overwrite: boolean): DiffRow[] {
  if (!overwrite || content === '') return []
  const lines = content.split('\n')
  if (lines[lines.length - 1] === '') lines.pop()
  return lines.map((line, index) => ({ mark: '+' as const, line: index + 1, text: line }))
}

/** The diff rows of a replacement with no unified diff to hand: all the old
 * lines, then all the new ones — the shape the terminal's overlay falls back to
 * when its own diff build fails. No line numbers exist for this shape. Only a
 * historical action reaches this: one recorded before the engine put its hunk
 * in the payload. */
function editDiff(oldText: string, newText: string): DiffRow[] {
  const rows: DiffRow[] = []
  for (const text of [oldText, newText]) {
    if (text === '') continue
    const lines = text.split('\n')
    if (lines[lines.length - 1] === '') lines.pop()
    for (const line of lines) rows.push({ mark: text === oldText ? '-' : '+', line: null, text: line })
  }
  return rows
}

/** The body rows an edit card draws: the payload carries exactly what can be
 * shown. */
const editHunkBodyRows = 40

/** The body rows a patch card draws: one representative place in the patch,
 * not the whole patch. */
const patchHunkBodyRows = 8

/** The first hunk of a real unified diff, as at most maxBodyRows rows. The
 *  engine's file_edit hunk carries its counters, so the rows carry the line
 *  numbers the diff itself counted — the same rows every card's diff draws. */
function unifiedHunk(text: string, maxBodyRows: number): DiffRow[] {
  const rows = parseUnifiedDiff(text)
  const fold = rows.findIndex((row) => row.mark === '…')
  return (fold >= 0 ? rows.slice(0, fold) : rows).slice(0, maxBodyRows)
}

/** The first hunk of an apply_patch body: its bare `@@` carries no counters,
 *  so the rows carry no line numbers rather than numbers invented here.
 *  Section headers (`***`) end the hunk; so does the caller's bound. */
function bareHunk(text: string, maxBodyRows: number): DiffRow[] {
  const lines = String(text ?? '').split('\n')
  const start = lines.findIndex((line) => line.startsWith('@@'))
  if (start < 0) return []
  const rows: DiffRow[] = []
  for (const line of lines.slice(start + 1)) {
    if (line.startsWith('***') || line.startsWith('@@')) break
    if (rows.length >= maxBodyRows) break
    if (line.startsWith('+')) rows.push({ mark: '+', line: null, text: line.slice(1) })
    else if (line.startsWith('-')) rows.push({ mark: '-', line: null, text: line.slice(1) })
    else rows.push({ mark: ' ', line: null, text: line })
  }
  return rows
}

/** The files an apply_patch touches, one row each with its own verb and its
 *  own +/− counts, read from the patch body the engine wrote. A `*** Move to:`
 *  retargets the section in force, the way the engine reads it. */
function patchFileRows(patch: string): ShellCardFile[] {
  const files: ShellCardFile[] = []
  let index = -1
  for (const raw of String(patch ?? '').split('\n')) {
    const section = /^\*\*\* (Update|Add|Delete) File: (.*)$/.exec(raw)
    if (section) {
      files.push({
        verb: section[1] === 'Add' ? 'created' : section[1] === 'Delete' ? 'deleted' : 'updated',
        path: section[2].trim(),
        added: 0,
        deleted: 0,
      })
      index = files.length - 1
      continue
    }
    const move = /^\*\*\* Move to: (.*)$/.exec(raw)
    if (move && index >= 0) {
      files[index] = { ...files[index], path: move[1].trim() }
      continue
    }
    if (index < 0) continue
    if (raw.startsWith('+')) files[index].added++
    else if (raw.startsWith('-')) files[index].deleted++
  }
  return files
}

/** Added / removed line counts across a whole patch body. The section headers
 * start with `***`, so a body line is told by its + or - alone. */
function patchDelta(patch: string): { added: number; removed: number } {
  let added = 0
  let removed = 0
  for (const line of patch.split('\n')) {
    if (line.startsWith('+')) added++
    else if (line.startsWith('-')) removed++
  }
  return { added, removed }
}

// The engine names the dangerous rule it matched (pkg/safety/shell.go,
// `forced_rm` for an rm carrying a force flag) and pkg/tool/shell_tool.go puts
// that name in the payload. This table is the sentence each name reads as — the
// engine's conclusion, said once. A rule this table has no sentence for shows
// no fact line: a tokenizer of our own could decide an `rm -f *.log` was
// dangerous when the engine's own parser had given up on the command, and then
// the card would assert something the engine never concluded.
const dangerousRuleFacts: Record<string, I18nKey> = {
  forced_rm: 'chat.approvalFactsForcedRm',
}

function dangerousRuleFact(rule: string): string {
  const key = dangerousRuleFacts[rule]
  return key ? t(key) : ''
}

/** What each built-in tool's call does, as the question its card asks — by
 *  the name the engine parks it under. A built-in tool reaches an approval
 *  by design or because a rule, or the default ask (pkg/safety/engine.go),
 *  makes its calls ask, and a reader should never meet one as an unnamed
 *  call (owner 2026-12-05). The table is the closed set of tools the source
 *  registers: pkg/tui's TestEveryBuiltInToolHasAnApprovalTitle reads the
 *  registry and fails on a tool missing here, so a new built-in tool cannot
 *  fall to the generic card unawares. The terminal and the VS Code
 *  notification word the same tools in their own tables. */
type BuiltinQuestion = (payload: Record<string, unknown>) => string

const processQuestions: Record<string, I18nKey> = {
  start: 'chat.approvalProcessStartQuestion',
  kill: 'chat.approvalProcessKillQuestion',
  wait: 'chat.approvalProcessWaitQuestion',
  log: 'chat.approvalProcessLogQuestion',
  list: 'chat.approvalProcessListQuestion',
}

const captureQuestions: Record<string, I18nKey> = {
  screen: 'chat.approvalCaptureScreenQuestion',
  region: 'chat.approvalCaptureRegionQuestion',
  browser: 'chat.approvalCaptureBrowserQuestion',
}

function argText(payload: Record<string, unknown>, key: string): string {
  return String(payload[key] ?? '').trim()
}

const builtinQuestions: Record<string, BuiltinQuestion> = {
  // The tools whose cards have a family of their own are named here too, for
  // a call that reaches an approval by a rule instead (a plain read that a
  // rule makes ask).
  'read_file': () => t('chat.approvalReadFileQuestion'),
  'write_file': () => t('chat.approvalWriteNewQuestion'),
  'edit_file': () => t('chat.approvalEditQuestion'),
  'apply_patch': () => t('chat.approvalPatchQuestion'),
  'shell': () => t('chat.approvalShellQuestion'),
  'request_permissions': () => t('chat.approvalPermissionsQuestion'),
  'web_fetch': () => t('chat.webFetchQuestion'),
  'browser': () => t('chat.browserQuestion'),
  'browser_act': () => t('chat.browserActQuestion'),
  'browser_evaluate': () => t('chat.browserEvaluateQuestion'),
  'web_search': () => t('chat.approvalSearchQuestion'),
  'enter_plan_mode': () => t('chat.approvalEnterPlanQuestion'),
  'exit_plan_mode': () => t('chat.exitPlanQuestion'),
  'memories_add_ad_hoc_note': () => t('chat.approvalMemoryQuestion'),
  'skill_publish': (payload) => t('chat.approvalSkillPublishQuestion', { name: argText(payload, 'name') }),
  'retrieve_output': () => t('chat.approvalSavedOutputQuestion'),
  'memories_list': () => t('chat.approvalMemoriesListQuestion'),
  'memories_read': () => t('chat.approvalMemoriesReadQuestion'),
  'memories_search': () => t('chat.approvalMemoriesSearchQuestion'),
  'report_memory_citations': () => t('chat.approvalMemoriesCitationQuestion'),
  'lsp': () => t('chat.approvalLspQuestion'),
  'process': (payload) => {
    const key = processQuestions[argText(payload, 'action').toLowerCase()]
    return t(key ?? 'chat.approvalProcessQuestion')
  },
  'capture': (payload) => {
    const key = captureQuestions[argText(payload, 'mode').toLowerCase()]
    return t(key ?? 'chat.approvalCaptureQuestion')
  },
  'peer_list': () => t('chat.approvalPeerListQuestion'),
  'peer_send': (payload) => t('chat.approvalPeerSendQuestion', { agent: argText(payload, 'to') }),
  'list_usable_models': () => t('chat.approvalModelsQuestion'),
  'skill': (payload) => t('chat.approvalSkillQuestion', { name: argText(payload, 'name') }),
  'session_todo': () => t('chat.approvalTodoQuestion'),
  'intermediate_tool': () => t('chat.approvalNoteQuestion'),
  'context_budget': () => t('chat.approvalContextBudgetQuestion'),
  'present_files': () => t('chat.approvalPresentFilesQuestion'),
  'subagent_run': (payload) => subagentQuestion(payload, 'chat.approvalSubagentRunQuestion', 'chat.approvalSubagentRunNoTypeQuestion'),
  'subagent_send': (payload) => subagentQuestion(payload, 'chat.approvalSubagentSendQuestion', 'chat.approvalSubagentSendNoTypeQuestion'),
  'subagent_fanout': (payload) => t('chat.approvalSubagentFanoutQuestion', { n: Array.isArray(payload.tasks) ? payload.tasks.length : 0 }),
  'subagent_continue': () => t('chat.approvalSubagentContinueQuestion'),
  'subagent_close': () => t('chat.approvalSubagentCloseQuestion'),
  'subagent_wait': () => t('chat.approvalSubagentWaitQuestion'),
  'subagent_status': () => t('chat.approvalSubagentStatusQuestion'),
  'subagent_list': () => t('chat.approvalSubagentListQuestion'),
}

// A dispatch names the kind of worker it starts when it says which (the
// argument is optional: omitted is a fork-style run).
function subagentQuestion(payload: Record<string, unknown>, typed: I18nKey, fork: I18nKey): string {
  const type = argText(payload, 'subagent_type')
  return type ? t(typed, { type }) : t(fork)
}

const builtinQuestionKinds = new Set(Object.keys(builtinQuestions))

/** The first few scalar arguments under the labels their own keys read as,
 *  in key order so the same call always shows the same lines: what a call
 *  with no shape of its own sends (an MCP tool, a built-in tool asked by a
 *  rule). A key is not a sentence: `repo` is "Repo", and a body collapsed
 *  into a 500-line wall is not a fact. The two keys the permission layer
 *  stamps on every parked call (pkg/run/permissions.go: its category and an
 *  MCP server's approval policy) are the engine's bookkeeping, not the
 *  call's arguments, and the engine's reason sentence (`justification`)
 *  already leads the card as its rationale. The requester's id and kind,
 *  which the run's hook stamps on a subagent's call (pkg/run/runner.go),
 *  are the card's own requester line, so they are skipped for a subagent's
 *  call — the two dispatch tools that take a kind as an argument answer to
 *  the primary agent alone and are never stamped. The terminal's block
 *  labels the same way (pkg/tui/overlays.go approvalArgLines). */
function argumentFacts(payload: Record<string, unknown>, requesterAgentId = ''): string[] {
  const facts: string[] = []
  const stamped = requesterAgentId.trim() !== ''
  for (const key of Object.keys(payload).sort()) {
    if (facts.length >= 3) break
    if (key === 'category' || key === 'mcp_approval_mode' || key === 'justification') continue
    if (stamped && (key === 'agent_id' || key === 'subagent_type')) continue
    const value = payload[key]
    if (typeof value !== 'string' && typeof value !== 'number' && typeof value !== 'boolean') continue
    facts.push(`${mcpFieldLabel(key)}: ${mcpFieldValue(value)}`)
  }
  return facts
}

/** A payload key as a label: snake_case and camelCase read as lowercase
 * words, the first letter capitalised ("resumedAgentId" reads "Resumed agent
 * id") — the rule every terminal value applies (pkg/tool readableFieldLabel). */
export function mcpFieldLabel(key: string): string {
  const words = String(key ?? '')
    .trim()
    .replace(/_/g, ' ')
    .replace(/([a-z0-9])([A-Z])/g, (_, prev: string, upper: string) => `${prev} ${upper.toLowerCase()}`)
    .replace(/([A-Z])([A-Z])(?=[a-z])/g, (_, prev: string, upper: string) => `${prev} ${upper.toLowerCase()}`)
  const label = words.split(/\s+/).filter(Boolean).join(' ')
  if (!label) return 'Value'
  return label.charAt(0).toUpperCase() + label.slice(1)
}

/** A payload value on one line, cut at 160 characters. A multi-line value is
 * its first line only: a diff or a document body belongs to the tool card that
 * runs it, not to the line naming what this call sends. */
function mcpFieldValue(value: string | number | boolean): string {
  const text = String(value)
  const firstLine = text.includes('\n') ? text.slice(0, text.indexOf('\n')) : text
  const single = firstLine.replace(/\s+/g, ' ').trim()
  return single.length > 160 ? `${single.slice(0, 160)}…` : single
}

function stringList(value: unknown): string[] {
  return Array.isArray(value) ? value.filter((item): item is string => typeof item === 'string') : []
}

/**
 * One permission entry's location as a sentence, in the shapes
 * pkg/safety/permission_types.go marshals: `path` carries the filesystem path,
 * `pattern` carries a glob, and `value` carries a named location (kind plus an
 * optional subpath). A bare string is the legacy shape the same profile still
 * writes when every entry is a plain path, and it stays readable here so an
 * older row keeps its line.
 *
 * This is the only place the three shapes are told apart: reading the entry's
 * path object as a string is what printed a stringified object where a path
 * belongs.
 */
function entryLocation(raw: unknown): string {
  if (typeof raw === 'string') return raw.trim()
  if (!raw || typeof raw !== 'object') return ''
  const entry = raw as Record<string, unknown>
  const type = String(entry.type ?? '').trim()
  if (type === 'glob_pattern') return String(entry.pattern ?? '').trim()
  if (type === 'special') {
    const value = entry.value && typeof entry.value === 'object' ? entry.value as Record<string, unknown> : {}
    const kind = String(value.kind ?? '').trim()
    const subpath = String(value.subpath ?? '').trim()
    if (!kind) return ''
    return subpath ? `${kind}/${subpath}` : kind
  }
  // An untyped entry with a path is the normalised `path` shape.
  return String(entry.path ?? '').trim()
}

/** One permissions profile's entries, in the wire's two shapes: the entries
 * list, or the legacy read/write path arrays the same profile still marshals
 * to. Only read and writes are asked about; a deny entry grants nothing, so it
 * has no line, and an entry whose location cannot be read drops out rather
 * than printing an empty line. */
function permissionEntries(permissions: unknown): { access: 'read' | 'write'; path: string }[] {
  const profile = permissions && typeof permissions === 'object' ? permissions as Record<string, unknown> : null
  const fileSystem = profile?.file_system && typeof profile.file_system === 'object' ? profile.file_system as Record<string, unknown> : null
  const entries: { access: 'read' | 'write'; path: string }[] = []
  if (Array.isArray(fileSystem?.entries)) {
    for (const raw of fileSystem.entries) {
      if (!raw || typeof raw !== 'object') continue
      const entry = raw as Record<string, unknown>
      const path = entryLocation(entry.path)
      const access = String(entry.access ?? '').trim().toLowerCase()
      if (!path || (access !== 'read' && access !== 'write')) continue
      entries.push({ access, path })
    }
  }
  if (!entries.length && fileSystem) {
    for (const path of stringList(fileSystem.read)) entries.push({ access: 'read', path })
    for (const path of stringList(fileSystem.write)) entries.push({ access: 'write', path })
  }
  return entries
}

/** Whether a permissions profile asks for network access at all. The engine's
 * profile has no host list (pkg/safety/permission_types.go
 * NetworkPermissionProfile is `enabled` alone), so a "reach <host>" line could
 * only ever be invented here; the fact is that the grant opens the network. */
function permissionNetworkEnabled(permissions: unknown): boolean {  const profile = permissions && typeof permissions === 'object' ? permissions as Record<string, unknown> : null
  const network = profile?.network && typeof profile.network === 'object' ? profile.network as Record<string, unknown> : null
  return network?.enabled === true
}

/**
 * The facts one decision turns on, extracted for a family `approvalFamily`
 * already settled. Nothing here invents a sentence the engine did not ground:
 * a family with no rule to quote (an unknown command, a fallback, an
 * enter-plan with no reason) shows no fact line at all.
 *
 * The engine's own sentence for the decision leads every family. The payload's
 * `justification` is written by the runtime — a protected path's reason, a
 * plan-mode command that could not be proven read-only, the model's own words
 * for an escalation — and it is the one line on the card the reader can act on.
 * The test is whether the payload carries one, not which reason tag accompanies
 * it, for the reason pkg/tui/overlays.go:1842-1848 records: enumerating tags
 * means every new reason silently renders as a bare question.
 */
export function approvalFacts(family: ApprovalFamily, payload: Record<string, unknown>, agentId = ''): ApprovalFacts {
  return withRationale(familyFacts(family, payload, String(agentId ?? '').trim()), payload)
}

/** The engine's sentence, once. The sandbox branch already renders the denial
 * reason the engine gave, so the sentence wrapping that same reason is skipped
 * there — the reader gets it once, not twice. A shell escalation the engine
 * never refused has no denial reason, and its sentence is the only thing saying
 * what is being asked, so it stays. */
function withRationale(facts: ApprovalFacts, payload: Record<string, unknown>): ApprovalFacts {
  const rationale = String(payload.justification ?? '').trim()
  if (!rationale) return facts
  if (facts.facts.includes(rationale)) return facts
  if (facts.family === 'shell_outside_sandbox' && String(payload.sandbox_denial_reason ?? '').trim() !== '') return facts
  return { ...facts, rationale, facts: [rationale, ...facts.facts] }
}

function familyFacts(family: ApprovalFamily, payload: Record<string, unknown>, agentId = ''): ApprovalFacts {
  switch (family) {
    case 'file_write': {
      const content = String(payload.content ?? '')
      const added = textLines(content)
      const removed = Number(payload.existing_lines ?? 0) || 0
      return {
        family,
        added,
        removed,
        facts: [removed > 0 ? t('chat.approvalFactsLines', { added, removed }) : t('chat.approvalFactsNewLines', { added })],
        // The panel is the overwrite's; a new file's size is the fact line.
        diff: writeDiff(content, removed > 0),
      }
    }
    case 'file_edit': {
      const oldText = String(payload.old_string ?? '')
      const newText = String(payload.new_string ?? '')
      // The engine (pkg/event.Build) counted the lines it changes and shipped
      // the first hunk of its own unified diff, so this card draws the same
      // summary the terminal does. Only an action recorded before those fields
      // existed falls back to reading the two texts, which is what produced
      // "all the old lines, then all the new ones" — a card that called a
      // thousand-row wall a diff.
      const added = engineLineCount(payload.added_lines)
      const removed = engineLineCount(payload.removed_lines)
      const hunk = unifiedHunk(String(payload.unified_diff ?? ''), editHunkBodyRows)
      return {
        family,
        added: added ?? textLines(newText),
        removed: removed ?? textLines(oldText),
        facts: [t('chat.approvalFactsLines', {
          added: added ?? textLines(newText),
          removed: removed ?? textLines(oldText),
        })],
        diff: hunk.length ? hunk : editDiff(oldText, newText),
      }
    }
    case 'apply_patch': {
      const patch = String(payload.patch ?? '')
      const paths = stringList(payload.resolved_paths)
      const delta = patchDelta(patch)
      const fileRows = patchFileRows(patch)
      return {
        family,
        added: delta.added,
        removed: delta.removed,
        // One line of facts, as the prototype prints it (:3503): how many
        // files and how much the patch moves, separated by the same dot every
        // other fact row uses.
        facts: [[
          paths.length ? t('chat.approvalFactsFiles', { count: paths.length }) : '',
          `+${delta.added} −${delta.removed}`,
        ].filter(Boolean).join(' ')],
        // Several files: one row each (the changed-files list every card
        // shares), then one representative hunk.
        ...(fileRows.length > 1 ? { patchFiles: fileRows } : {}),
        diff: bareHunk(patch, patchHunkBodyRows),
      }
    }
    case 'shell': {
      // The engine's own conclusion, by the name it wrote into the payload; a
      // command it found nothing dangerous in has no line here.
      const sentence = dangerousRuleFact(String(payload.dangerous_rule ?? '').trim().toLowerCase())
      // A read-only worker's command: a yes widens this one call to the
      // workspace, inside the sandbox — the engine stamps the payload, and
      // without the line the card reads like any other command.
      const elevated = payload.profile_elevation === true
      return {
        family,
        facts: [
          ...(sentence ? [sentence] : []),
          ...(elevated ? [t('chat.approvalFactsElevatedCommand')] : []),
        ],
      }
    }
    case 'shell_outside_sandbox': {
      const ask = sandboxAskOf(payload)
      // A scoped retry is about the scope it would gain, not the sandbox it
      // left; everything else is the sandbox's own boundary, plus the reason it
      // gave, verbatim: the denial can be about the network as readily as about
      // the filesystem, so a sentence naming files would be a claim the engine
      // never made. The engine writes it in English and the terminal shows it
      // the same way; translating it here would be inventing a second wording.
      if (ask === 'write_once' || ask === 'network_once') {
        const facts = [
          ...permissionEntries(payload.additional_permissions)
            .filter((entry) => entry.access === 'write')
            .map((entry) => t('chat.approvalFactsWrite', { path: entry.path })),
          // The network the sandbox removed is asked for alone, the same way.
          ...(ask === 'network_once' ? [t('chat.approvalFactsNetwork')] : []),
        ]
        return { family, ask, facts }
      }
      if (ask === 'outside_requested') {
        // Nothing was denied: the model asked, and its own sentence (the
        // rationale) is what says why. A "blocked" line here would be a
        // refusal the sandbox never gave.
        return { family, ask, facts: [] }
      }
      const denial = String(payload.sandbox_denial_reason ?? '').trim()
      return {
        family,
        ask,
        facts: denial
          ? [t('chat.approvalFactsSandboxBlocked'), denial]
          : [t('chat.approvalFactsSandboxBlocked')],
      }
    }
    case 'request_permissions': {
      const permissions = permissionEntries(payload.permissions)
      const network = permissionNetworkEnabled(payload.permissions)
      return {
        family,
        permissions,
        ...(network ? { network } : {}),
        facts: [
          ...permissions.map((entry) => entry.access === 'read'
            ? t('chat.approvalFactsRead', { path: entry.path })
            : t('chat.approvalFactsWrite', { path: entry.path })),
          ...(network ? [t('chat.approvalFactsNetwork')] : []),
        ],
      }
    }
    case 'enter_plan_mode': {
      // The reason is the model's own sentence; an empty one stays empty.
      const reason = String(payload.reason ?? '').trim()
      return { family, facts: reason ? [reason] : [] }
    }
    case 'mcp_tool':
      return { family, facts: argumentFacts(payload, agentId) }
    case 'builtin_tool':
      return { family, facts: argumentFacts(payload, agentId) }
    case 'web_search': {
      const query = String(payload.query ?? '').trim()
      const rawLimit = Number(payload.results_limit)
      // The tool's own ceiling, so the card never promises more results than
      // one call can ask for (prototype :3418, Math.min(limit, 10)).
      const limit = Math.min(Number.isFinite(rawLimit) && rawLimit > 0 ? rawLimit : 5, 10)
      return { family, facts: [t('chat.approvalSearchFacts', { query, n: limit })] }
    }
    case 'memory_note': {
      const scope = String(payload.scope ?? '').trim().toLowerCase() === 'global' ? 'global' : 'project'
      return {
        family,
        facts: [t('chat.approvalMemoryFacts', {
          file: String(payload.filename ?? ''),
          scope: scope === 'global' ? t('chat.approvalMemoryScopeGlobal') : t('chat.approvalMemoryScopeProject'),
        })],
        bodyMarkdown: String(payload.note ?? ''),
      }
    }
    case 'skill_publish': {
      // The note is the one thing the reader is accepting besides the version
      // itself: it is why this release exists, and the head already names the
      // skill. A publish with no note (an older engine) draws no fact row.
      const note = String(payload.note ?? '').trim()
      return { family, facts: note ? [note] : [] }
    }
    case 'protected_read': {
      return { family, facts: [String(payload.resolved_file_path ?? payload.file_path ?? '')] }
    }
    case 'browser_act': {
      // The same two lines the terminal's block writes (pkg/tui/overlays.go
      // approvalBrowserActFacts): what the agent is about to do, and on which
      // site — the site is what "don't ask again for <host>" would cover.
      const facts: string[] = []
      const action = String(payload.action ?? '').trim()
      const site = String(payload.url ?? '').trim()
      if (action) facts.push(t('chat.browserActionFact', { action }))
      if (site) facts.push(t('chat.browserSiteFact', { site }))
      return { family, facts }
    }
    case 'web_fetch': {
      // The card's own question is drawn by the fetch gate; these are the two
      // facts the engine's payload adds on top, and each appears only when the
      // payload says it: a routed provider fetches server-side, and an opened
      // private space changes what "private URLs fail" means.
      const provider = String(payload.routed_provider ?? '').trim()
      const facts: string[] = []
      if (provider) facts.push(t('chat.webFetchRoutedFact', { provider }))
      if (payload.allow_private_ip === true) facts.push(t('chat.webFetchPrivateFact'))
      return { family, facts }
    }
    default:
      // exit_plan_mode draws its own card; fallback carries no fact, because
      // the only thing it truly knows is the question.
      return { family: family === 'exit_plan_mode' ? family : 'fallback', facts: [] }
  }
}

/** The one-line question a family asks, in the card's own header. */
export function approvalQuestion(family: ApprovalFamily, kind: string, payload: Record<string, unknown>): string {  switch (family) {
    case 'file_write':
      return (Number(payload.existing_lines ?? 0) || 0) > 0
        ? t('chat.approvalWriteOverQuestion')
        : t('chat.approvalWriteNewQuestion')
    case 'file_edit':
      return t('chat.approvalEditQuestion')
    case 'apply_patch':
      return t('chat.approvalPatchQuestion')
    case 'shell':
      return t('chat.approvalShellQuestion')
    case 'shell_outside_sandbox': {
      // The same family, four decisions: the question says which one it is,
      // because "outside the sandbox" is false of a retry that stays inside.
      const ask = sandboxAskOf(payload)
      if (ask === 'outside_requested') return t('chat.approvalShellOutsideAskedQuestion')
      if (ask === 'write_once') {
        const path = permissionEntries(payload.additional_permissions).find((entry) => entry.access === 'write')?.path ?? ''
        return t('chat.approvalSandboxWriteQuestion', { path })
      }
      if (ask === 'network_once') return t('chat.approvalSandboxNetworkQuestion')
      return t('chat.approvalShellOutsideQuestion')
    }
    case 'request_permissions':
      return t('chat.approvalPermissionsQuestion')
    case 'enter_plan_mode':
      return t('chat.approvalEnterPlanQuestion')
    case 'builtin_tool': {
      const question = builtinQuestions[String(kind ?? '').trim().toLowerCase()]
      return question ? question(payload) : t('chat.approvalFallbackQuestion')
    }
    case 'mcp_tool': {
      const parts = String(kind ?? '').trim().toLowerCase().split('__')
      const server = parts[1] ?? ''
      const tool = parts.slice(2).join('__')
      return t('chat.approvalMCPQuestion', { server, tool })
    }
    case 'web_search':
      return t('chat.approvalSearchQuestion')
    case 'memory_note':
      return t('chat.approvalMemoryQuestion')
    case 'skill_publish':
      return t('chat.approvalSkillPublishQuestion', { name: String(payload.name ?? '').trim() })
    case 'protected_read':
      return t('chat.approvalProtectedReadQuestion')
    case 'web_fetch':
      return t('chat.webFetchQuestion')
    case 'browser_act':
      return t('chat.browserActQuestion')
    case 'exit_plan_mode':
      // The plan approval asks the one question it always asked, wherever it
      // is drawn — the dock where the input is, a subagent's fallback frame.
      return t('chat.exitPlanQuestion')
    default:
      return t('chat.approvalFallbackQuestion')
  }
}

/**
 * One pending action's family, facts, and question, read from the action row
 * alone — the payload is the engine's own record of what it wants. The pure
 * reader behind the store's `approvalGate`, so the card that hangs on the gated
 * call reads the same gate wherever it is drawn, provider or none.
 */
export function approvalGateOf(action: { kind: string; payloadJson: string; agentId?: string }): { facts: ApprovalFacts; question: string } {
  const payload = parseApprovalPayload(action.payloadJson)
  const family = approvalFamily(action.kind, payload)
  return {
    facts: approvalFacts(family, payload, action.agentId),
    question: approvalQuestion(family, action.kind, payload),
  }
}
