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
      return l10n.t('Forebrain wants to run this command outside the sandbox: the sandbox blocked it');
    case 'outside_requested':
      return l10n.t('Forebrain wants to run this command outside the sandbox');
    case 'write_once':
      return l10n.t('Forebrain wants to let this command write {0} and retry inside the sandbox', writePath(payload));
    case 'network_once':
      return l10n.t('Forebrain wants to let this command reach the network and retry inside the sandbox');
    default:
  }
  const tool = pending.toolName.trim().toLowerCase();
  if (tool.startsWith('mcp__')) {
    const parts = tool.split('__');
    return l10n.t('Forebrain wants to call {0} on {1}', parts.slice(2).join('__'), parts[1] ?? '');
  }
  switch (tool) {
    case 'bash':
      return l10n.t('Forebrain wants to run this command');
    case 'write':
      return Number(payload.existing_lines ?? 0) > 0
        ? l10n.t('Forebrain wants to overwrite this file')
        : l10n.t('Forebrain wants to write this file');
    case 'edit':
    case 'multiedit':
      return l10n.t('Forebrain wants to change this file');
    case 'read':
      return l10n.t('Forebrain wants to read this file');
    case 'apply_patch':
      return l10n.t('Forebrain wants to apply a patch');
    case 'webfetch':
      return l10n.t('Forebrain wants to fetch this page from the public web');
    case 'websearch':
      return l10n.t('Forebrain wants to search the public web');
    case 'memories_add_ad_hoc_note':
      return l10n.t('Forebrain wants to keep a note in long-term memory');
    case 'memories_read':
    case 'memories_list':
    case 'memories_search':
      return l10n.t('Forebrain wants to look through your memories');
    case 'enter_plan_mode':
      return l10n.t('Forebrain wants to enter plan mode');
    case 'exit_plan_mode':
      return l10n.t('Forebrain has finished the plan and wants to start carrying it out');
    case 'skill_publish':
      return l10n.t('Forebrain wants to publish {0} as its next version', String(payload.name ?? '').trim());
    case 'retrieve_output':
      return l10n.t('Forebrain wants to read saved output');
    default:
      return l10n.t('Forebrain needs your approval');
  }
}

/** The second line: the command, the path or the page, when the engine's
 *  permission input is one of those. For a tool with neither it is the call's
 *  own JSON — the engine's wire format, not a description of the call — and
 *  nothing is shown. */
export function approvalDetail(permissionInput: unknown): string {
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
