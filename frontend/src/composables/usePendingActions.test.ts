import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from 'vitest'
import { ref } from 'vue'

import { setLocale } from '@/locales'
import { forebrainApi } from '@/lib/api'
import type { ApprovalDecisionName } from '@/lib/approvalSuggestions'
import type { ApprovalFacts } from '@/lib/approvalGates'
import type { ActionRow } from './usePendingActions'
import { usePendingActions } from './usePendingActions'

/**
 * Every decision button says its family's verb and, when it is a scope, how
 * far the yes reaches — the copy table the approval cards were designed
 * against, asserted per decision id and family, in both languages the table
 * ships. The engine words the retired generic card printed (assembled below,
 * piece by piece, so the retirement grep over the tree stays clean) must not
 * survive anywhere in it.
 */
describe('usePendingActions approvalDecisionLabel', () => {
  beforeAll(() => setLocale('zh'))
  afterAll(() => setLocale('en'))

  const { approvalDecisionLabel } = usePendingActions({
    sessionId: ref(null),
    version: ref(0),
    contextUsedPercent: ref(null),
  })

  function facts(family: ApprovalFacts['family'], extra: Partial<ApprovalFacts> = {}): ApprovalFacts {
    return { family, facts: [], ...extra }
  }

  function label(decision: ApprovalDecisionName, family: ApprovalFacts['family'], extra: Partial<ApprovalFacts> = {}): string {
    return approvalDecisionLabel({ decision }, undefined, facts(family, extra))
  }

  it('labels every decision id by family, exactly as the copy table says', () => {
    const table: [ApprovalFacts['family'], ApprovalDecisionName, string, Partial<ApprovalFacts>?][] = [
      // The file family: write (new), write (overwrite), edit, patch.
      ['file_write', 'accept', '写入'],
      ['file_write', 'accept', '覆盖', { removed: 41 }],
      ['file_write', 'accept_for_session', '本会话不再问'],
      ['file_write', 'cancel', '不要写'],
      ['file_edit', 'accept', '修改'],
      ['file_edit', 'accept_for_session', '本会话不再问'],
      ['file_edit', 'cancel', '不要改'],
      ['apply_patch', 'accept', '应用'],
      ['apply_patch', 'accept_for_session', '本会话不再问'],
      ['apply_patch', 'cancel', '不要应用'],
      // Commands: run this time, remember by scope, with full access wording.
      ['shell', 'accept', '运行'],
      ['shell', 'accept_for_session', '允许，这类问题不再问'],
      ['shell', 'accept_and_remember', '以后都不再问'],
      ['shell', 'accept_with_execpolicy_amendment', '允许，这类问题不再问'],
      ['shell', 'cancel', '不要运行'],
      ['shell_outside_sandbox', 'accept', '本次允许'],
      ['shell_outside_sandbox', 'accept_for_session', '允许，这类问题不再问'],
      ['shell_outside_sandbox', 'accept_with_execpolicy_amendment', '允许，这类问题不再问'],
      ['shell_outside_sandbox', 'cancel', '不要运行'],
      // A permission request.
      ['request_permissions', 'grant_for_turn', '本轮允许'],
      ['request_permissions', 'grant_for_session', '本会话允许'],
      ['request_permissions', 'decline', '不授予'],
      // An MCP call.
      ['mcp_tool', 'accept', '调用'],
      ['mcp_tool', 'accept_for_session', '本会话不再问'],
      ['mcp_tool', 'accept_and_remember', '以后都不再问'],
      ['mcp_tool', 'cancel', '不要调用'],
      // Forebrain's own configuration, and plan mode.
      ['protected_read', 'accept', '读取'],
      ['protected_read', 'accept_for_session', '本会话不再问'],
      ['protected_read', 'cancel', '不要读'],
      ['enter_plan_mode', 'accept', '进入'],
      ['enter_plan_mode', 'cancel', '不要进入'],
      // Search and memory only ask do / don't.
      ['web_search', 'accept', '搜索'],
      ['web_search', 'cancel', '不要搜'],
      ['memory_note', 'accept', '记住这条'],
      ['memory_note', 'decline', '不要记'],
      // A publish says publish, not allow (plan 425 D6).
      ['skill_publish', 'accept', '发布'],
      ['skill_publish', 'cancel', '不发布'],
      // Everything else.
      ['fallback', 'accept', '允许'],
      ['fallback', 'cancel', '不允许'],
    ]
    for (const [family, decision, expected, extra] of table) {
      expect(label(decision, family, extra), `${family}/${decision}`).toBe(expected)
    }
  })

  it('words a Bash accept_and_remember carrying commandScope with the command-memory copy, not the persistent one', () => {
    expect(approvalDecisionLabel(
      { decision: 'accept_and_remember', commandScope: { kind: 'command' } },
      undefined,
      facts('shell'),
    )).toBe('允许，这类问题不再问')
    // Non-command remember rules (a fetch domain, an MCP tool) still persist.
    expect(approvalDecisionLabel({ decision: 'accept_and_remember' }, undefined, facts('web_fetch'))).toBe('以后都不再问')
  })

  it('keeps the fetch gate\'s shipped copy', () => {
    const action = {
      id: 'act-fetch',
      kind: 'web_fetch',
      status: 'pending',
      payloadJson: JSON.stringify({ url: 'https://example.com/pricing' }),
      createdAt: 1,
      updatedAt: 1,
      permissionSuggestion: {
        permissionToolName: 'WebFetch',
        permissionInput: 'https://example.com/pricing',
        prefixRuleContent: 'domain:example.com',
        availableDecisions: ['accept', 'accept_and_remember', 'cancel'],
      },
    } as ActionRow
    expect(approvalDecisionLabel({ decision: 'accept' }, action)).toBe('取这个页面')
    expect(approvalDecisionLabel({ decision: 'accept_and_remember' }, action)).toBe('不再询问 example.com')
    expect(approvalDecisionLabel({ decision: 'cancel' }, action)).toBe('不要取')
  })

  it('remembers a browser action by its site, like a fetch', () => {
    const action = {
      id: 'act-browser',
      kind: 'browser_act',
      status: 'pending',
      payloadJson: JSON.stringify({ action: 'click', url: 'https://github.com/login', summary: 'click e12' }),
      createdAt: 1,
      updatedAt: 1,
      permissionSuggestion: {
        permissionToolName: 'BrowserAct',
        permissionInput: 'https://github.com/login',
        prefixRuleContent: 'domain:github.com',
        availableDecisions: ['accept', 'accept_and_remember', 'cancel'],
      },
    } as ActionRow
    expect(approvalDecisionLabel({ decision: 'accept_and_remember' }, action)).toBe('不再询问 github.com')
    // Without a domain rule the generic "always" wording stands.
    const noRule = { ...action, permissionSuggestion: { ...action.permissionSuggestion, prefixRuleContent: '' } } as ActionRow
    expect(approvalDecisionLabel({ decision: 'accept_and_remember' }, noRule)).toBe('以后都不再问')
  })

  it('says no engine word anywhere in the eight decision ids', () => {
    // The two engine-word buttons the retired generic card printed, spliced
    // so this file keeps the retirement grep over the tree at zero hits.
    const retiredWords = ['批' + '准一次', '拒绝并中' + '断本轮']
    const families: ApprovalFacts['family'][] = [
      'file_write', 'file_edit', 'apply_patch', 'shell', 'shell_outside_sandbox',
      'request_permissions', 'enter_plan_mode', 'mcp_tool', 'protected_read', 'web_search', 'memory_note', 'skill_publish', 'fallback',
    ]
    const decisions = [
      'accept', 'accept_for_session', 'accept_and_remember', 'accept_with_execpolicy_amendment',
      'grant_for_turn',
      'grant_for_session', 'decline', 'cancel',
    ] as const
    for (const family of families) {
      for (const decision of decisions) {
        const text = label(decision, family)
        for (const retired of retiredWords) {
          expect(text, `${family}/${decision}`).not.toBe(retired)
        }
      }
    }
  })

  it('labels the same table in english', () => {
    setLocale('en')
    expect(label('accept', 'file_write')).toBe('Write')
    expect(label('accept', 'file_write', { removed: 3 })).toBe('Overwrite')
    expect(label('accept', 'shell_outside_sandbox')).toBe('Allow this time')
    expect(label('accept_with_execpolicy_amendment', 'shell_outside_sandbox')).toBe("Don't ask again for commands like this")
    expect(label('cancel', 'protected_read')).toBe("Don't read")
    expect(label('decline', 'memory_note')).toBe("Don't keep it")
    expect(label('accept', 'skill_publish')).toBe('Publish')
    expect(label('cancel', 'skill_publish')).toBe("Don't publish")
    expect(label('cancel', 'fallback')).toBe("Don't allow")
  })
})

describe('usePendingActions pendingForStep', () => {
  beforeAll(() => setLocale('zh'))

  function storeWith(actions: ActionRow[]) {
    const { pendingApprovals, pendingForStep } = usePendingActions({
      sessionId: ref(null),
      version: ref(0),
      contextUsedPercent: ref(null),
    })
    pendingApprovals.value = actions
    return { pendingForStep }
  }

  function row(id: string): ActionRow {
    return { id, kind: 'shell', status: 'pending', payloadJson: '{}', createdAt: 1, updatedAt: 1 }
  }

  it('matches the request the timeline block names for this step', () => {
    const { pendingForStep } = storeWith([row('act-1'), row('act-2')])
    expect(pendingForStep('call-write', [{ actionId: 'act-2', toolStepId: 'call-write' }])?.id).toBe('act-2')
  })

  it('finds nothing when no block names this step', () => {
    const { pendingForStep } = storeWith([row('act-1')])
    expect(pendingForStep('call-write', [{ actionId: 'act-1', toolStepId: 'call-read' }])).toBeNull()
    expect(pendingForStep('call-write', [{ actionId: 'act-1' }])).toBeNull()
    expect(pendingForStep('', [{ actionId: 'act-1', toolStepId: '' }])).toBeNull()
  })

  it('finds nothing when the named request is no longer pending', () => {
    const { pendingForStep } = storeWith([row('act-other')])
    expect(pendingForStep('call-write', [{ actionId: 'act-settled', toolStepId: 'call-write' }])).toBeNull()
  })
})

/**
 * 「和它聊聊」clarifies rather than cancelling: the ask is refused with the
 * engine's own instruction so the turn carries on. The card posts that decision
 * and nothing else — one request per click.
 */
describe('usePendingActions clarifyAsk', () => {
  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('sends the clarify decision once', async () => {
    const approve = vi.spyOn(forebrainApi, 'actionsApprove').mockResolvedValue({} as never)
    const { clarifyAsk } = usePendingActions({
      sessionId: ref(null),
      version: ref(0),
      contextUsedPercent: ref(null),
    })

    await clarifyAsk('act-ask')

    expect(approve).toHaveBeenCalledTimes(1)
    expect(approve).toHaveBeenCalledWith('act-ask', { decision: 'clarify' })
  })
})
