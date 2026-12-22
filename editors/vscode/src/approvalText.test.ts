import test from 'node:test';
import assert from 'node:assert/strict';
import { approvalDetail, approvalHeadline, type ApprovalPayload } from './approvalText';
import type { PendingApproval } from './sessionState';

/** The source string with vscode.l10n's `{n}` placeholders filled in. */
const l10n = {
  t: (source: string, ...args: unknown[]) => source.replace(/\{(\d+)\}/g, (_, index: string) => String(args[Number(index)])),
};

function pending(fields: Partial<PendingApproval> = {}): PendingApproval {
  return { actionId: 'a1', runId: 'r1', kind: 'shell', toolName: 'shell', agent: '', permissionInput: undefined, ...fields };
}

test('the headline says what the call does, never the tool the engine ran it through', () => {
  // The tool's name is the engine's own label for the call (owner 2026-12-05):
  // the reader is approving a command, not "Bash".
  const headline = approvalHeadline(pending({ toolName: 'Bash' }), {}, l10n);
  assert.equal(headline, 'Forebrain wants to run this command');
  assert.doesNotMatch(headline, /Bash/);
});

test('with no tool to name, the headline asks for approval without exposing the kind', () => {
  assert.equal(approvalHeadline(pending({ toolName: '', kind: 'user_input' }), {}, l10n), 'Forebrain needs your approval');
});

test('the headline says whether an approved command leaves the sandbox, read from the pending row', () => {
  // The markers are the engine's (pkg/tool/shell_tool.go): a denied command's
  // retry runs on the host, the model's own request too, and a scoped retry
  // stays inside the sandbox with one more allowance. A headline that got
  // these apart wrong would have the reader approve host execution unseen.
  const command = pending({ toolName: 'Bash', kind: 'shell' });
  const blocked: ApprovalPayload = { command: 'go test ./...', sandbox_permissions: 'require_escalated', approval_reason: 'sandbox_denied', sandbox_denial_reason: 'bind: operation not permitted' };
  const requested: ApprovalPayload = { command: 'npm install', sandbox_permissions: 'require_escalated', approval_reason: 'require_escalated' };
  const scopedWrite: ApprovalPayload = { command: 'cp bin/forebrain /tmp/out', sandbox_permissions: 'with_additional_permissions', scoped_sandbox_retry: true, additional_permissions: { file_system: { entries: [{ path: { type: 'path', path: '/tmp/out' }, access: 'write' }] } } };
  const scopedNetwork: ApprovalPayload = { command: 'curl example.com', sandbox_permissions: 'with_additional_permissions', scoped_sandbox_retry: true, additional_permissions: { network: { enabled: true } } };

  assert.match(approvalHeadline(command, blocked, l10n), /^Forebrain wants to run this command with full access/);
  assert.match(approvalHeadline(command, requested, l10n), /^Forebrain wants to run this command with full access/);
  assert.equal(approvalHeadline(command, scopedWrite, l10n), 'Forebrain wants to let this command write /tmp/out and try again');
  assert.match(approvalHeadline(command, scopedNetwork, l10n), /try again$/);
  // Without the row, nothing on the frame says where the command would run.
  assert.equal(approvalHeadline(command, {}, l10n), 'Forebrain wants to run this command');
});

test('every built-in tool is announced by what it does; only a name that is neither built-in nor MCP gets the generic line', () => {
  // The closed set of tools the source registers (pkg/tool registry.go and
  // registerSessionAndMemoryTools; pkg/run capture.go, skills.go,
  // subagent.go, peer_tools.go). pkg/tui's
  // TestEveryBuiltInToolHasAnApprovalTitle reads the registry itself and
  // checks this file names each one.
  const builtIn = [
    'context_budget', 'edit_file', 'enter_plan_mode', 'exit_plan_mode', 'intermediate_tool',
    'memories_add_ad_hoc_note', 'memories_list', 'memories_read', 'memories_search', 'present_files',
    'process', 'read_file', 'request_permissions', 'retrieve_output', 'session_todo', 'shell',
    'browser', 'browser_act', 'browser_evaluate',
    'web_fetch', 'web_search', 'write_file', 'lsp', 'capture', 'skill', 'skill_publish',
    'list_usable_models', 'peer_list', 'peer_send', 'subagent_run', 'subagent_fanout', 'subagent_send',
    'subagent_continue', 'subagent_close', 'subagent_wait', 'subagent_status', 'subagent_list', 'apply_patch',
  ];
  for (const tool of builtIn) {
    const headline = approvalHeadline({ ...pending(), toolName: tool, kind: tool }, {}, l10n);
    assert.notEqual(headline, 'Forebrain needs your approval', tool);
    assert.match(headline, /^Forebrain (wants|is asking|has)/, tool);
  }
  assert.equal(approvalHeadline(pending({ toolName: 'third_party_tool', kind: 'third_party_tool' }), {}, l10n), 'Forebrain needs your approval');
  assert.equal(approvalHeadline(pending({ toolName: 'mcp__github__create_issue', kind: 'mcp__github__create_issue' }), {}, l10n), 'Forebrain wants to call create_issue on github');
});

test('a browser action is announced by what it does and where, and its detail is the page', () => {
  // browser_act: the action and the site, because the site is what a remembered
  // approval covers (plans 547/550).
  const act = { action: 'click', url: 'https://github.com/login', summary: 'click e12', rule_content: 'domain:github.com' };
  assert.equal(
    approvalHeadline(pending({ toolName: 'browser_act', kind: 'browser_act' }), act, l10n),
    'Forebrain wants to click in your browser on https://github.com/login',
  );
  assert.equal(
    approvalHeadline(pending({ toolName: 'browser_act', kind: 'browser_act' }), { action: 'tab_close' }, l10n),
    'Forebrain wants to tab_close in your browser',
  );
  assert.equal(
    approvalHeadline(pending({ toolName: 'browser_act', kind: 'browser_act' }), {}, l10n),
    'Forebrain wants to act in your browser',
  );
  // The page is the detail line the engine put in permission_input.
  assert.equal(approvalDetail('https://github.com/login', act), 'https://github.com/login');
  // browser_evaluate asks about the JavaScript, and its detail is the expression.
  assert.equal(
    approvalHeadline(pending({ toolName: 'browser_evaluate', kind: 'browser_evaluate' }), { expression: 'document.title' }, l10n),
    'Forebrain wants to run JavaScript in the page',
  );
  assert.equal(approvalDetail('document.title', { expression: 'document.title' }), 'document.title');
  // Reading the browser never changes the page, and says so.
  assert.equal(
    approvalHeadline(pending({ toolName: 'browser', kind: 'browser' }), { action: 'snapshot' }, l10n),
    'Forebrain wants to read the browser',
  );
});

test('the detail is the command, the path or the page — never the call\'s own JSON', () => {
  assert.equal(approvalDetail('ls -la'), 'ls -la');
  assert.equal(approvalDetail('x'.repeat(500)).length, 200, 'a long input is cut to one line of it');
  assert.equal(approvalDetail({ command: 'npm test', other: 1 }), 'npm test');
  assert.equal(approvalDetail({ path: '/etc/passwd' }), '', 'an input with no command shows nothing');
  // A tool with no command, path or page has the call's arguments as its
  // permission input: that is the engine's wire format, not a description.
  assert.equal(approvalDetail('{"session_id":"s1","action":"exit","force_tool_approval":true}'), '');
  assert.equal(approvalDetail(undefined), '');
  assert.equal(approvalDetail(42), '');
});
