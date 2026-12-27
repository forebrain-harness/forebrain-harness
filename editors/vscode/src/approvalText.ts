// The words of the native approval notification.
//
// The notification is a doorway, not a replica: the headline says what the
// app wants to do in the reader's words — never the engine's name for the
// tool, which is a label the reader never gave it and a decision they are
// not making — and the detail is the one thing the decision turns on: the
// command, the file, the page. The fine choices (rules, prefixes) stay in the
// panel's card.
import type { PendingApproval } from './sessionState';

const DETAIL_LIMIT = 200;

/** The approval's payload as the engine stored it on the pending row
 *  (`payload_json` of `GET /api/actions?status=pending`). */
export type ApprovalPayload = Record<string, unknown>;

/** The host's localizer (`vscode.l10n`), behind a seam the tests can fake. */
export interface ApprovalLocalizer {
  t(source: string, ...args: unknown[]): string;
}

/** Where an approved command runs, read from the markers the engine writes
 *  into the payload (pkg/tool/shell_tool.go): a denied command's retry on the
 *  host, the model's own request to leave the sandbox, or a retry that stays
 *  inside it with one more allowance. It is the web card's own reading of the
 *  same payload (sandboxAskOf in frontend/src/lib/approvalGates.ts); the
 *  extension host has no import path into the web app, so the two are kept
 *  alike by their comments rather than by a shared module. */
type SandboxAsk = 'outside' | 'outside_requested' | 'write_once' | 'network_once';

/** The shape of `additional_permissions` this file reads: the write entries,
 *  each naming a path object or a bare path, and the network switch. */
interface AdditionalPermissions {
  readonly network?: { readonly enabled?: unknown };
  readonly file_system?: {
    readonly entries?: readonly { readonly access?: unknown; readonly path?: { readonly path?: unknown } | string }[];
  };
}

function additionalPermissions(payload: ApprovalPayload): AdditionalPermissions | undefined {
  const value = payload.additional_permissions;
  return value && typeof value === 'object' ? (value as AdditionalPermissions) : undefined;
}

export function sandboxAskOf(payload: ApprovalPayload): SandboxAsk | null {
  const additional = additionalPermissions(payload);
  if (payload.scoped_sandbox_retry === true) {
    // The engine offers one allowance or the other, never both.
    return additional?.file_system?.entries?.some((entry) => entry.access === 'write') ? 'write_once' : 'network_once';
  }
  if (payload.sandbox_permissions === 'require_escalated') {
    return payload.approval_reason === 'sandbox_denied' ? 'outside' : 'outside_requested';
  }
  return null;
}

/** The one directory a write-scoped retry would gain, as the engine wrote it. */
function writePath(payload: ApprovalPayload): string {
  for (const entry of additionalPermissions(payload)?.file_system?.entries ?? []) {
    if (entry.access !== 'write') continue;
    const path = typeof entry.path === 'string' ? entry.path : entry.path?.path;
    if (typeof path === 'string' && path.trim()) return path.trim();
  }
  return '';
}

/** A permission request (`request_permissions`): a grant, not a call — its
 *  two answers are how long it lasts, over a list the reader has to see. */
export function isPermissionRequest(pending: PendingApproval): boolean {
  return pending.kind.trim().toLowerCase() === 'request_permissions';
}

/** One line for the notification: what the approval asks, in plain words. */
export function approvalHeadline(pending: PendingApproval, payload: ApprovalPayload, l10n: ApprovalLocalizer): string {
  if (isPermissionRequest(pending)) {
    return l10n.t('Forebrain is asking for permissions');
  }
  if (pending.kind.trim().toLowerCase() === 'user_interaction') {
    // The ask path's fallback, for a question this doorway cannot put into
    // a notification; the panel holds the form.
    return l10n.t('Forebrain has a question for you');
  }
  switch (sandboxAskOf(payload)) {
    case 'outside':
      return l10n.t('Forebrain wants to run this command with full access: it was blocked');
    case 'outside_requested':
      return l10n.t('Forebrain wants to run this command with full access');
    case 'write_once':
      return l10n.t('Forebrain wants to let this command write {0} and try again', writePath(payload));
    case 'network_once':
      return l10n.t('Forebrain wants to let this command reach the network and try again');
    default:
  }
  const tool = pending.toolName.trim().toLowerCase();
  if (tool.startsWith('mcp__')) {
    const parts = tool.split('__');
    return l10n.t('Forebrain wants to call {0} on {1}', parts.slice(2).join('__'), parts[1] ?? '');
  }
  const headline = builtinHeadlines[tool];
  return headline ? headline(payload, l10n) : l10n.t('Forebrain needs your approval');
}

type Headline = (payload: ApprovalPayload, l10n: ApprovalLocalizer) => string;

function argText(payload: ApprovalPayload, key: string): string {
  return String(payload[key] ?? '').trim();
}

/** What every built-in tool's call does, by the engine's name for it — the
 *  closed set the source registers, worded alike in the web card and the
 *  terminal (pkg/tui's TestEveryBuiltInToolHasAnApprovalTitle reads the
 *  registry and checks this table names each tool). A name that is neither
 *  a built-in tool nor an MCP call is the one case left with the generic
 *  line. */
const builtinHeadlines: Record<string, Headline> = {
  shell: (_payload, l10n) => l10n.t('Forebrain wants to run this command'),
  bash: (_payload, l10n) => l10n.t('Forebrain wants to run this command'),
  write_file: (_payload, l10n) => l10n.t('Forebrain wants to write this file'),
  write: (payload, l10n) => (Number(payload.existing_lines ?? 0) > 0
    ? l10n.t('Forebrain wants to overwrite this file')
    : l10n.t('Forebrain wants to write this file')),
  edit_file: (_payload, l10n) => l10n.t('Forebrain wants to change this file'),
  edit: (_payload, l10n) => l10n.t('Forebrain wants to change this file'),
  multiedit: (_payload, l10n) => l10n.t('Forebrain wants to change this file'),
  read_file: (_payload, l10n) => l10n.t('Forebrain wants to read this file'),
  read: (_payload, l10n) => l10n.t('Forebrain wants to read this file'),
  apply_patch: (_payload, l10n) => l10n.t('Forebrain wants to apply a patch'),
  browser: (_payload, l10n) => l10n.t('Forebrain wants to read the browser'),
  // The page-changing browser tool says what it would do and where: the action
  // is the call's own word (click, type, navigate) and the site is what a
  // remembered approval would cover (plans 547/550).
  browser_act: (payload, l10n) => {
    const action = argText(payload, 'action');
    const site = argText(payload, 'url');
    if (action && site) return l10n.t('Forebrain wants to {0} in your browser on {1}', action, site);
    if (action) return l10n.t('Forebrain wants to {0} in your browser', action);
    return l10n.t('Forebrain wants to act in your browser');
  },
  browser_evaluate: (_payload, l10n) => l10n.t('Forebrain wants to run JavaScript in the page'),
  web_fetch: (_payload, l10n) => l10n.t('Forebrain wants to fetch this page from the public web'),
  webfetch: (_payload, l10n) => l10n.t('Forebrain wants to fetch this page from the public web'),
  web_search: (_payload, l10n) => l10n.t('Forebrain wants to search the public web'),
  websearch: (_payload, l10n) => l10n.t('Forebrain wants to search the public web'),
  request_permissions: (_payload, l10n) => l10n.t('Forebrain is asking for permissions'),
  enter_plan_mode: (_payload, l10n) => l10n.t('Forebrain wants to enter plan mode'),
  exit_plan_mode: (_payload, l10n) => l10n.t('Forebrain has finished the plan and wants to start carrying it out'),
  memories_add_ad_hoc_note: (_payload, l10n) => l10n.t('Forebrain wants to keep a note in long-term memory'),
  memories_read: (_payload, l10n) => l10n.t('Forebrain wants to look through your memories'),
  memories_list: (_payload, l10n) => l10n.t('Forebrain wants to look through your memories'),
  memories_search: (_payload, l10n) => l10n.t('Forebrain wants to look through your memories'),
  report_memory_citations: (_payload, l10n) => l10n.t('Forebrain wants to record the memories this answer used'),
  skill_publish: (payload, l10n) => l10n.t('Forebrain wants to publish {0} as its next version', argText(payload, 'name')),
  skill: (payload, l10n) => l10n.t('Forebrain wants to load the skill {0}', argText(payload, 'name')),
  retrieve_output: (_payload, l10n) => l10n.t('Forebrain wants to read saved output'),
  lsp: (_payload, l10n) => l10n.t('Forebrain wants to look up code symbols'),
  process: (payload, l10n) => {
    switch (argText(payload, 'action').toLowerCase()) {
      case 'start':
        return l10n.t('Forebrain wants to start this command in the background');
      case 'kill':
        return l10n.t('Forebrain wants to stop this background process');
      case 'wait':
        return l10n.t('Forebrain wants to wait for this background process to be ready');
      case 'log':
        return l10n.t("Forebrain wants to read this background process's log");
      case 'list':
        return l10n.t('Forebrain wants to list the background processes');
      default:
        return l10n.t('Forebrain wants to manage a background process');
    }
  },
  capture: (payload, l10n) => {
    switch (argText(payload, 'mode').toLowerCase()) {
      case 'screen':
        return l10n.t('Forebrain wants to capture the screen');
      case 'region':
        return l10n.t('Forebrain wants to capture part of the screen');
      case 'browser':
        return l10n.t('Forebrain wants to capture this page in a headless browser');
      default:
        return l10n.t('Forebrain wants to take a screenshot');
    }
  },
  peer_list: (_payload, l10n) => l10n.t('Forebrain wants to list the agents in this conversation'),
  peer_send: (payload, l10n) => l10n.t('Forebrain wants to send this message to {0}', argText(payload, 'to')),
  list_usable_models: (_payload, l10n) => l10n.t('Forebrain wants to list the configured models'),
  session_todo: (_payload, l10n) => l10n.t('Forebrain wants to update the checklist'),
  intermediate_tool: (_payload, l10n) => l10n.t('Forebrain wants to take a working note'),
  context_budget: (_payload, l10n) => l10n.t('Forebrain wants to read how full the context is'),
  present_files: (_payload, l10n) => l10n.t('Forebrain wants to deliver these files'),
  // A dispatch names the kind of worker it starts when it says which (the
  // argument is optional: omitted is a fork-style run).
  subagent_run: (payload, l10n) => (argText(payload, 'subagent_type')
    ? l10n.t('Forebrain wants to start the {0} subagent on this task', argText(payload, 'subagent_type'))
    : l10n.t('Forebrain wants to start a subagent on this task')),
  subagent_send: (payload, l10n) => (argText(payload, 'subagent_type')
    ? l10n.t('Forebrain wants to start the {0} subagent in the background', argText(payload, 'subagent_type'))
    : l10n.t('Forebrain wants to start a subagent in the background')),
  subagent_fanout: (payload, l10n) => l10n.t('Forebrain wants to start {0} subagents on these tasks', Array.isArray(payload.tasks) ? payload.tasks.length : 0),
  subagent_continue: (_payload, l10n) => l10n.t('Forebrain wants to continue that subagent with this message'),
  subagent_close: (_payload, l10n) => l10n.t('Forebrain wants to close that subagent'),
  subagent_wait: (_payload, l10n) => l10n.t('Forebrain wants to wait for that subagent'),
  subagent_status: (_payload, l10n) => l10n.t('Forebrain wants to check on that subagent'),
  subagent_list: (_payload, l10n) => l10n.t('Forebrain wants to list the subagents'),
};

/** The second line: the command, the path or the page, when the engine's
 *  permission input is one of those — or the command the stored payload
 *  names, for a tool whose input is its arguments (a process start). For a
 *  tool with neither the input is the call's own JSON — the engine's wire
 *  format, not a description of the call — and nothing is shown. */
export function approvalDetail(permissionInput: unknown, payload: ApprovalPayload = {}): string {
  if (typeof payload.command === 'string' && payload.command.trim()) return payload.command;
  if (typeof permissionInput === 'object' && permissionInput !== null) {
    const command = (permissionInput as { readonly command?: unknown }).command;
    if (typeof command === 'string') return command;
    return '';
  }
  if (typeof permissionInput !== 'string') return '';
  const text = permissionInput.trim();
  if (text.startsWith('{') || text.startsWith('[')) return '';
  return text.slice(0, DETAIL_LIMIT);
}
