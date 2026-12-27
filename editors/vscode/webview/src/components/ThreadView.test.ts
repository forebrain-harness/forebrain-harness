import { describe, expect, it, vi } from 'vitest'
import { computed } from 'vue'
import { mount } from '@vue/test-utils'
import ThreadView from './ThreadView.vue'
import ApprovalCard from '@/components/chat/ApprovalCard.vue'
import PeerDeliveryCard from '@/components/chat/PeerDeliveryCard.vue'
import PeerMessageCard from '@/components/chat/PeerMessageCard.vue'
import ProcessExitCard from '@/components/chat/ProcessExitCard.vue'
import SlashPickerCard from '@/components/chat/SlashPickerCard.vue'
import SubagentCallCard from '@/components/chat/SubagentCallCard.vue'
import ThinkingCard from '@/components/chat/ThinkingCard.vue'
import ToolCallCard from '@/components/chat/ToolCallCard.vue'
import RunErrorBlock from '@/components/chat/RunErrorBlock.vue'
import { PendingActionsKey } from '@/composables/providePendingActions'
import { usePendingActions } from '@/composables/usePendingActions'
import { setForebrainFetchTransport } from '@/lib/api'
import { flush } from '../test-helpers'
import type { ChatMessage, TimelineBlock } from '@/composables/useChatStream'
import type { ArtifactView } from '@/lib/artifacts'

const base = {
  sessionId: 's-1' as string | null,
  isStreaming: false,
  error: null as string | null,
  historyLoading: false,
  historyError: null as string | null,
  scope: {},
  sessionArtifacts: [] as import('@/lib/artifacts').ArtifactView[],
  subagentCallTasks: new Map<string, Map<number, import('@/composables/useChatStream').SubagentCallTaskLive>>(),
  now: 0,
}

function threadOf(...messages: ChatMessage[]) {
  return mount(ThreadView, { props: { ...base, messages } })

/**
 * Plan 563: one real user prompt owns one conversation turn on the panel too.
 * These mount the real ThreadView through the shared turn projection, so the
 * same inclusion/exclusion matrix the web page passes is proven here.
 */
describe('the webview turn structure (plan 563)', () => {
  const prompt = (extra: Partial<ChatMessage> = {}): ChatMessage => ({ id: 'u1', rowId: 1, role: 'user', content: '请重新设计消息卡', ...extra })
  const final = (extra: Partial<ChatMessage> = {}): ChatMessage => ({
    id: 'a2', rowId: 4, role: 'assistant', runId: 'r1', content: '最终答复', completedNormally: true,
    workedDurationMs: 12000, runFinishedAt: '2026-12-22T08:00:00Z',
    blocks: [{ kind: 'assistant', id: 'as2', text: '最终答复', open: false }],
    ...extra,
  })

  function mountWith(messages: ChatMessage[], props: Record<string, unknown> = {}) {
    return mount(ThreadView, { props: { ...base, messages, ...props } })
  }

  it('folds one prompt’s peer letter and two assistant fragments into one fold', async () => {
    const wrapper = mountWith([
      prompt(),
      { id: 'a1', rowId: 2, role: 'assistant', runId: 'r1', content: '中间汇报', blocks: [
        { kind: 'thinking', id: 't1', text: '先检查', open: false, startedAt: 0, durationMs: 100 },
        { kind: 'assistant', id: 'as1', text: '中间汇报', open: false },
      ] },
      { id: 'p1', rowId: 3, role: 'user', origin: 'peer', runId: 'r1', beginsConversationTurn: false, content: '',
        peerFromName: 'reviewer', peerMark: 'rv', peerTone: 1, peerBody: '评审意见' },
      final(),
    ])
    const folds = wrapper.findAll('[data-testid="activity-fold"]')
    expect(folds).toHaveLength(1)
    // Every non-final card is a descendant of the fold's activity line.
    expect(folds[0]!.find('[data-testid^="peer-message-"]').exists()).toBe(true)
    // Only the settled final answer is outside it.
    const answers = wrapper.findAll('.turn-answer')
    expect(answers).toHaveLength(1)
    await expectSoon(answers[0]!, '最终答复')
    expect(answers[0]!.element.closest('.activity-fold')).toBeNull()
    expect(folds[0]!.attributes('data-state')).toBe('done')
    wrapper.unmount()
  })

  it('starts a new turn for a process wake and never retracts the settled answer', async () => {
    const wrapper = mountWith([
      prompt(),
      { id: 'a1', rowId: 2, role: 'assistant', runId: 'r1', content: 'job started', completedNormally: true,
        runFinishedAt: '2026-12-22T07:00:00Z', workedDurationMs: 900,
        blocks: [{ kind: 'assistant', id: 'as1', text: 'job started', open: false }] },
      { id: 'x1', rowId: 3, role: 'user', origin: 'process', runId: 'r2', beginsConversationTurn: true, content: 'note',
        processExitBody: '`job` exited', processExitFailed: false },
      { id: 'a2', rowId: 4, role: 'assistant', runId: 'r2', content: '', blocks: [
        { kind: 'thinking', id: 't2', text: 'checking', open: false, startedAt: 0, durationMs: 10 },
        { kind: 'assistant', id: 'as2', text: 'checking the log', open: false },
      ] },
    ], { activeRunId: 'r2' })
    expect(wrapper.findAll('.conversation-turn')).toHaveLength(2)
    const answers = wrapper.findAll('.turn-answer')
    expect(answers).toHaveLength(1)
    await expectSoon(answers[0]!, 'job started')
    const folds = wrapper.findAll('[data-testid="activity-fold"]')
    expect(folds).toHaveLength(1)
    expect(folds[0]!.attributes('data-state')).toBe('running')
    expect(folds[0]!.classes()).toContain('is-open')
    expect(folds[0]!.find('[data-testid="process-exit-card"]').exists()).toBe(true)
    wrapper.unmount()
  })

  it('leaves a plain prompt→answer with no fold and no worked line', async () => {
    const wrapper = mountWith([prompt(), final()])
    expect(wrapper.findAll('[data-testid="activity-fold"]')).toHaveLength(0)
    expect(wrapper.findAll('[data-testid="run-worked-line"]')).toHaveLength(0)
    await expectSoon(wrapper.get('.turn-answer'), '最终答复')
    wrapper.unmount()
  })

  it('keeps a cancelled placeholder and failed prose on the activity line, never as an answer', () => {
    const cancelled = mountWith([
      prompt(),
      { id: 'a1', rowId: 2, role: 'assistant', runId: 'r1', completedNormally: false, content: '已取消' },
    ])
    expect(cancelled.findAll('.turn-answer')).toHaveLength(0)
    expect(cancelled.get('[data-testid="turn-lifecycle-notice"]').text()).toBe('已取消')
    expect(cancelled.get('[data-testid="activity-fold"]').attributes('data-state')).toBe('error')
    expect(cancelled.get('[data-testid="activity-fold"]').classes()).toContain('is-open')
    cancelled.unmount()

    const failed = mountWith([
      prompt(),
      { id: 'a1', rowId: 2, role: 'assistant', runId: 'r1', completedNormally: false, content: '',
        blocks: [{ kind: 'assistant', id: 'as1', text: '中间汇报', open: false }, { kind: 'error', id: 'e1', text: 'boom' }] },
    ])
    expect(failed.findAll('.turn-answer')).toHaveLength(0)
    expect(failed.get('[data-testid="activity-fold"]').find('[data-testid="run-error"]').exists()).toBe(true)
    expect(failed.get('[data-testid="activity-fold"]').find('.al-say').exists()).toBe(true)
    failed.unmount()
  })

  it('keeps the tail pending-action surface for an unanchored gate, drawn once', async () => {
    const requests: string[] = []
    setForebrainFetchTransport(async (input) => {
      const url = String(input)
      requests.push(url)
      if (url.includes('/api/actions')) {
        return new Response(JSON.stringify([
          { id: 'act-tail', kind: 'approve_action', status: 'pending', tool_step_id: 'not-a-call', payload_json: JSON.stringify({ command: 'ls' }) },
        ]), { status: 200, headers: { 'content-type': 'application/json' } })
      }
      return new Response(JSON.stringify({ ok: true }), { status: 200 })
    })
    const store = usePendingActions({
      sessionId: computed(() => 's-1'),
      version: computed(() => 1),
      contextUsedPercent: computed(() => 40),
    })
    void store.load()
    const wrapper = mount(ThreadView, {
      props: {
        ...base,
        messages: [prompt(), final()],
      },
      global: { provide: { [PendingActionsKey as symbol]: store } },
    })
    await flush()
    await flush()
    const tails = wrapper.findAll('[data-testid="pending-approval"]')
    expect(tails).toHaveLength(1)
    expect(tails[0]!.element.closest('.conversation-turn')).toBeNull()
    wrapper.unmount()
    setForebrainFetchTransport(null)
  })
})

}

function messageWith(blocks: TimelineBlock[], extra: Partial<ChatMessage> = {}): ChatMessage {
  return { id: 'a1', role: 'assistant', content: '最终回答', ...extra, blocks }
}

/** The prose renderer types its content out; assertions wait for the words. */
async function expectSoon(wrapper: { text: () => string }, contains: string) {
  await vi.waitFor(() => expect(wrapper.text()).toContain(contains), { timeout: 2000 })
}

describe('the webview thread', () => {
  it('reads the user message verbatim — never as Markdown', () => {
    const wrapper = threadOf({ id: 'u1', role: 'user', content: '**不是粗体** hello' })
    const bubble = wrapper.get('[data-testid="webview-thread"] .wv-user-bubble')
    expect(bubble.text()).toContain('**不是粗体** hello')
    expect(bubble.find('strong').exists()).toBe(false)
  })

  it('draws compact deliverable rows with no download link and an eye for any file on disk', () => {
    const mapRow: ArtifactView = {
      sessionId: 's-1', id: 'art-map', origin: 'model', name: 'extension.js.map', title: 'extension.js.map',
      kind: 'other', preview: '', size: 258700, missing: false, changed: false,
      downloadUrl: '/api/chat/sessions/s-1/artifacts/art-map/content?disposition=attachment',
      contentUrl: '/api/chat/sessions/s-1/artifacts/art-map/content?disposition=inline',
      path: '/repo/dist/extension.js.map', relPath: 'dist/extension.js.map',
    }
    const wrapper = threadOf({
      ...messageWith([{ kind: 'assistant', id: 'as1', text: '已完成', open: false }]),
      artifacts: [mapRow],
    })

    expect(wrapper.get('[data-testid="artifact-list"]').text()).not.toContain('KB')
    expect(wrapper.find('[data-testid="artifact-card"] .m > span').exists()).toBe(false)
    expect(wrapper.find('[data-testid="artifact-download"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="artifact-preview"]').exists()).toBe(true)
  })

  it('hides the eye for a deliverable whose bytes are gone', () => {
    const goneRow: ArtifactView = {
      sessionId: 's-1', id: 'art-gone', origin: 'model', name: 'gone.ts', title: 'gone.ts',
      kind: 'text', preview: 'text', size: 10, missing: true, changed: false,
      downloadUrl: '', contentUrl: '', path: '/repo/gone.ts',
    }
    const wrapper = threadOf({
      ...messageWith([{ kind: 'assistant', id: 'as1', text: '已完成', open: false }]),
      artifacts: [goneRow],
    })
    expect(wrapper.find('[data-testid="artifact-preview"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="artifact-download"]').exists()).toBe(false)
  })

  it('draws a turn’s answer once, not again as the row’s own content', async () => {
    const wrapper = threadOf(messageWith([
      { kind: 'assistant', id: 'as1', text: '最终回答', open: false },
    ]))
    await expectSoon(wrapper, '最终回答')
    // The answer rendered from the blocks is the only copy: the row's own
    // `content` is the same text and must not draw it a second time.
    expect(wrapper.text().match(/最终回答/g)).toHaveLength(1)
  })

  it('draws the turn as the activity line: thinking, the call, the answer', async () => {
    const wrapper = threadOf(messageWith([
      { kind: 'thinking', id: 't1', text: '想一想', open: false, startedAt: 1 },
      { kind: 'tool', id: 'to1', step: {
        stepId: 's1', toolName: 'shell', status: 'success',
        cardFacts: {
          v: 1, tool: 'shell', status: 'success', action: 'Ran', target: 'ls',
          result: { shell: {
            stdout: 'ok', stderr: '', exitCode: 0,
            stdoutOmittedBytes: 0, stderrOmittedBytes: 0, omittedBytes: 0,
            retrieveId: 0, spoolOmittedBytes: 0, files: [], notes: [],
          } },
        },
      } },
      { kind: 'assistant', id: 'as1', text: '中间回答', open: false },
    ]))
    expect(wrapper.findComponent(ThinkingCard).exists()).toBe(true)
    const card = wrapper.findComponent(ToolCallCard)
    expect(card.exists()).toBe(true)
    expect(card.props('step').status).toBe('success')
    await expectSoon(wrapper, '中间回答')
    // The row's own content is not drawn a second time beside the blocks.
    expect(wrapper.text()).not.toContain('最终回答')
  })

  it('draws a failed call through the same card, whose danger colouring is the card\'s own', () => {
    const wrapper = threadOf(messageWith([
      { kind: 'tool', id: 'to2', step: {
        stepId: 's2', toolName: 'shell', status: 'failed', error: 'boom',
        cardFacts: { v: 1, tool: 'shell', status: 'failed', action: 'Failed to run', target: 'ls', errorText: 'boom' },
      } },
    ]))
    const card = wrapper.findComponent(ToolCallCard)
    expect(card.exists()).toBe(true)
    expect(card.props('step').status).toBe('failed')
  })

  // The memory citation card reaches the panel through the shared component:
  // the same head-only card the terminal and the page draw, no body rows under
  // it, and none of the internal vocabulary anywhere in the panel.
  it('draws the memory citation card as its head alone, never the raw arguments', async () => {
    const wrapper = threadOf(messageWith([
      { kind: 'tool', id: 'to3', step: {
        stepId: 's3', toolName: 'report_memory_citations', status: 'success',
        cardFacts: {
          v: 1, tool: 'report_memory_citations', status: 'success', action: 'Used memory', target: 'MEMORY.md',
          result: {
            memoryCitations: {
              recorded: 1,
              citations: [{ path: 'MEMORY.md', lineStart: 10, lineEnd: 12, note: 'root cause' }],
            },
          },
        },
      } },
    ]))
    const card = wrapper.findComponent(ToolCallCard)
    expect(card.exists()).toBe(true)
    await vi.waitFor(() => expect(wrapper.text()).toContain('MEMORY.md'))
    expect(card.find('.tool-card-body').exists()).toBe(false)
    const text = wrapper.text()
    // This suite runs zh: the fixed action words as 已使用记忆 (the English
    // word is the toolHeader vocabulary test's).
    expect(text).toContain('已使用记忆')
    expect(text).not.toContain('lines 10-12 — root cause')
    for (const banned of ['report_memory_citations', 'entries', 'line_start', 'line_end', 'rollout_ids', 'recorded']) {
      expect(text).not.toContain(banned)
    }
  })

  it('shows a failed call\'s reason verbatim — no tool-name prefix, no error heading', () => {
    const card = mount(ToolCallCard, {
      props: {
        open: true,
        step: {
          stepId: 's3', toolName: 'peer_send', status: 'failed', error: 'no agent named "x"',
          cardFacts: { v: 1, tool: 'peer_send', status: 'failed', action: 'Failed to send' },
        },
      },
    })
    expect(card.find('.tool-body-error').text()).toBe('no agent named "x"')
    expect(card.text()).not.toContain('tool peer_send:')
    expect(card.text()).not.toContain('error (peer_send)')
  })

  it('draws a capture call with the engine’s semantic head, not the tool name', () => {
    const wrapper = threadOf(messageWith([
      {
        kind: 'tool',
        id: 'cap1',
        step: {
          stepId: 'cap-1',
          toolName: 'capture',
          status: 'completed',
          cardFacts: { v: 1, tool: 'capture', status: 'completed', action: 'Captured screen', durationMs: 600 },
        },
      },
    ]))
    const card = wrapper.findComponent(ToolCallCard)
    expect(card.exists()).toBe(true)
    expect(card.text()).toContain('已截取屏幕')
    expect(card.text()).not.toContain('Called capture')
  })

  it('draws write_file and edit_file bodies as line-numbered coloured diff blocks', () => {
    const cases = [
      { toolName: 'edit_file', action: 'Edited', diff: '@@ -1 +1 @@\n-old\n+new', lineNumbers: ['1', '1'], added: 1, deleted: 1 },
      { toolName: 'write_file', action: 'Wrote', diff: '@@ -1 +1 @@\n-old\n+new', lineNumbers: ['1', '1'], added: 1, deleted: 1 },
      { toolName: 'write_file', action: 'Created', diff: '@@ -0,0 +1,2 @@\n+one\n+two', lineNumbers: ['1', '2'], added: 2, deleted: 0 },
    ] as const
    for (const c of cases) {
      const card = mount(ToolCallCard, {
        props: {
          open: true,
          scope: { sessionId: 's-1' },
          step: {
            stepId: `${c.toolName}-${c.action}`,
            toolName: c.toolName,
            status: 'completed',
            cardFacts: {
              v: 1, tool: c.toolName, status: 'completed', action: c.action, target: 'a.go',
              result: {
                file: { path: 'a.go', diff: { path: 'a.go', added: c.added, deleted: c.deleted, unifiedDiff: c.diff } },
              },
            },
          },
        },
      })
      const block = card.get('[data-testid="diff-block"]')
      expect(block.findAll('.dr .g').map((n) => n.text()), `${c.toolName}/${c.action}`).toEqual(c.lineNumbers)
      expect(block.findAll('.dr.add'), `${c.toolName}/${c.action}`).toHaveLength(c.added)
      expect(block.findAll('.dr.del'), `${c.toolName}/${c.action}`).toHaveLength(c.deleted)
      expect(card.text(), `${c.toolName}/${c.action}`).not.toContain('output:')
      card.unmount()
    }
  })

  // The card reads the versioned card facts first (plan 521B): the webview
  // mounts the same shared ToolCallCard, so a payload that carries facts and
  // no legacy file_diff/shell_card still draws the line-numbered diff and the
  // shell body.
  it('draws a facts-only write and edit payload as the same diff block and shell body', () => {
    const edit = mount(ToolCallCard, {
      props: {
        open: true,
        scope: { sessionId: 's-1' },
        step: {
          stepId: 'edit-facts', toolName: 'edit_file', status: 'completed',
          cardFacts: {
            v: 1, tool: 'edit_file', status: 'completed', action: 'Edited', target: '/repo/a.go', durationMs: 1500,
            result: { file: { path: '/repo/a.go', diff: { path: 'a.go', added: 1, deleted: 1, unifiedDiff: '@@ -1 +1 @@\n-old\n+new' } } },
          },
        },
      },
    })
    const block = edit.get('[data-testid="diff-block"]')
    expect(block.findAll('.dr .g').map((n) => n.text())).toEqual(['1', '1'])
    expect(block.findAll('.dr.add')).toHaveLength(1)
    expect(block.findAll('.dr.del')).toHaveLength(1)
    expect(edit.text()).not.toContain('output:')
    edit.unmount()

    const shell = mount(ToolCallCard, {
      props: {
        open: true,
        scope: { sessionId: 's-1' },
        step: {
          stepId: 'shell-facts', toolName: 'shell', status: 'completed',
          cardFacts: {
            v: 1, tool: 'shell', status: 'completed', action: 'Ran', target: 'go vet',
            result: {
              shell: {
                stdout: 'no issues', stderr: '', exitCode: 0,
                stdoutOmittedBytes: 0, stderrOmittedBytes: 0, omittedBytes: 0,
                retrieveId: 0, spoolOmittedBytes: 0, files: [], notes: [],
              },
            },
          },
        },
      },
    })
    expect(shell.get('.tool-card-body').text()).toContain('no issues')
    // The webview reads Chinese, so the facts' action is worded in it.
    expect(shell.get('.ttl .verb').text()).toBe('已运行')
    expect(shell.get('.ttl .tgt').text()).toBe('go vet')
    shell.unmount()
  })

  it('renders a subagent dispatch as its own card', () => {
    const wrapper = threadOf(messageWith([
      { kind: 'subagent', id: 'sb1', stepId: 'sb-step', step: {
        stepId: 'sb-step', toolName: 'subagent', status: 'running',
        cardFacts: { v: 1, tool: 'subagent', status: 'running' },
      } },
    ]))
    const card = wrapper.findComponent(SubagentCallCard)
    expect(card.exists()).toBe(true)
    expect(card.props('step').stepId).toBe('sb-step')
  })

  it('renders a settled approval as one line off the call', () => {
    const wrapper = threadOf(messageWith([
      { kind: 'approval', id: 'ap1', actionId: 'act-1', actionKind: 'approve_action', status: 'approved', confirmation: '已允许' },
    ]))
    expect(wrapper.findComponent(ApprovalCard).exists()).toBe(true)
  })

  it('renders peer letters and delivery notes as the cards the web thread uses', async () => {
    const wrapper = threadOf(
      { id: 'p1', role: 'user', content: '', origin: 'peer', peerFromName: 'reviewer', peerMark: 'rv', peerTone: 1, peerBody: '评审意见' },
      { id: 'p2', role: 'user', content: '', origin: 'peer_status', peerReceipts: [{ name: 'reviewer', status: 'read', mark: 'rv', tone: 1 }] },
    )
    expect(wrapper.findComponent(PeerMessageCard).exists()).toBe(true)
    expect(wrapper.findComponent(PeerDeliveryCard).exists()).toBe(true)
    await expectSoon(wrapper, '评审意见')
  })

  // A background process's exit note (plans 518/519): the web thread's own
  // card, reading the structured facts the engine derived — never a bubble of
  // the reader's words and never the model-facing reminder.
  it('renders a background process exit note as the shared card, not the reminder', () => {
    const wrapper = threadOf(
      {
        id: 'px1',
        role: 'user',
        origin: 'process',
        content: '<system-reminder>\nBackground process 1 exited: job\nexit_code: 137\nexit_signal: 9\nlog: /tmp/job.log\nrecent_output:\nboom\n</system-reminder>',
        processExitBody: '`job`\nterminated by signal 9\n\nboom\n\nlog: /tmp/job.log',
        processExitFailed: true,
        processExitCode: 137,
        processExitSignal: 9,
      },
      {
        id: 'px2',
        role: 'user',
        origin: 'process',
        content: '<system-reminder>\nBackground process 2 exited: build\n</system-reminder>',
        processExitBody: '`build`\n0 — exited cleanly',
        processExitFailed: false,
        processExitCode: 0,
        processExitSignal: 0,
      },
    )
    const cards = wrapper.findAllComponents(ProcessExitCard)
    expect(cards).toHaveLength(2)
    expect(cards[0].props()).toMatchObject({
      body: '`job`\nterminated by signal 9\n\nboom\n\nlog: /tmp/job.log',
      failed: true, exitCode: 137, exitSignal: 9,
    })
    expect(cards[1].props()).toMatchObject({
      body: '`build`\n0 — exited cleanly',
      failed: false, exitCode: 0, exitSignal: 0,
    })
    const elements = wrapper.findAll('[data-testid="process-exit-card"]')
    expect(elements).toHaveLength(2)
    expect(elements[0].attributes('data-state')).toBe('danger')
    expect(elements[0].text()).toContain('`job`')
    expect(elements[1].attributes('data-state')).toBe('ok')
    expect(elements[1].text()).toContain('`build`')
    // Never the reader's bubble, and never the raw reminder.
    expect(wrapper.find('.wv-user-bubble').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('<system-reminder>')
  })

  it('renders a slash notice with its picker and chooses through the parent', async () => {
    const wrapper = threadOf({
      id: 'n1', role: 'notice', content: '选择一个命令',
      picker: { command: 'agent', title: '选择代理', items: [{ value: 'a', label: 'A' }] },
    })
    expect(wrapper.findComponent(SlashPickerCard).exists()).toBe(true)
    await wrapper.findComponent(SlashPickerCard).vm.$emit('choose', 'a')
    const chosen = wrapper.emitted('choose')
    expect(chosen?.[0]?.[1]).toBe('a')
  })

  it('shows the run error the web thread shows, in its own card', () => {
    const wrapper = threadOf(messageWith([
      { kind: 'error', id: 'e1', text: '网关断了' },
    ]))
    expect(wrapper.findComponent(RunErrorBlock).exists()).toBe(true)
    expect(wrapper.text()).toContain('网关断了')
  })

  it('says the request failed when the surface itself errors', () => {
    const wrapper = mount(ThreadView, { props: { ...base, messages: [], error: 'HTTP 500' } })
    expect(wrapper.text()).toContain('请求失败')
    expect(wrapper.text()).toContain('HTTP 500')
  })

  it('offers the retry the history refusal owes, and asks again on click', async () => {
    const wrapper = mount(ThreadView, { props: { ...base, messages: [], historyError: '连接已断开' } })
    expect(wrapper.text()).toContain('历史记录加载失败')
    await wrapper.get('[data-testid="thread-history-retry"]').trigger('click')
    expect(wrapper.emitted('retry-history')).toHaveLength(1)
  })

  it('says why nothing went when the conversation runs somewhere else', () => {
    const wrapper = mount(ThreadView, { props: { ...base, messages: [], busyNotice: 'session_running_elsewhere' } })
    expect(wrapper.get('[data-testid="busy-notice"]').text()).toContain('另一端运行')
  })

  // A plain prompt→answer carries no work to fold, so it draws no fold and no
  // worked line at its tail either (plan 563): the answer is all the turn drew.
  it('settles a plain answer without a fold or a standalone worked line', async () => {
    const wrapper = mount(ThreadView, {
      props: {
        ...base,
        messages: [{
          ...messageWith([]),
          role: 'assistant',
          workedDurationMs: 72_000,
          firstTokenMs: 700,
          runFinishedAt: Date.now(),
        } as never],
      },
    })
    expect(wrapper.find('[data-testid="activity-fold"]').exists()).toBe(false)
    expect(wrapper.findAll('[data-testid="run-worked-line"]')).toHaveLength(0)
    // The panel leaves out the first-token wait (owner 2026-12-21).
    expect(wrapper.text()).not.toContain('首 token')
    await expectSoon(wrapper.get('.turn-answer'), '最终回答')
  })

  it('folds the turn\u2019s work behind one handle and ends on its answer', async () => {
    const wrapper = mount(ThreadView, {
      props: {
        ...base,
        messages: [messageWith([
          { kind: 'thinking', text: '\u60f3\u4e00\u60f3', open: false, startedAt: 0, durationMs: 4000 },
          { kind: 'tool', step: {
            stepId: 'c1', toolName: 'shell', status: 'completed',
            cardFacts: { v: 1, tool: 'shell', status: 'completed', action: 'Ran', target: 'ls' },
          } },
          { kind: 'assistant', text: '\u5df2\u7ecf\u5220\u5b8c\u4e86', open: false },
        ] as TimelineBlock[], { workedDurationMs: 12_000, firstTokenMs: 700 })],
      },
    })
    const fold = wrapper.get('[data-testid="activity-fold"]')
    // A settled turn is folded; the handle carries the run's own worked line.
    expect(fold.classes()).not.toContain('is-open')
    const handle = wrapper.get('[data-testid="activity-fold-handle"]')
    expect(handle.text()).toContain('12s')
    // Nor its step tally or first-token wait (owner 2026-12-21).
    expect(handle.text()).not.toContain('\u6b65')
    expect(handle.text()).not.toContain('\u9996 token')
    // The answer is outside the fold, in the reader's own column.
    expect(wrapper.find('[data-testid="activity-fold"] .turn-answer').exists()).toBe(false)
    await expectSoon(wrapper.get('.turn-answer'), '\u5df2\u7ecf\u5220\u5b8c\u4e86')
    // The turn draws no second worked line at its tail.
    expect(wrapper.findAll('[data-testid="run-worked-line"]')).toHaveLength(0)
    await handle.trigger('click')
    expect(wrapper.get('[data-testid="activity-fold"]').classes()).toContain('is-open')
  })

  it('draws the gate on the call it parks, from the same pending store the tail reads', async () => {
    // The pending-actions store reads /api/actions through the host transport, so the
    // stub sits on the fetch seam and answers the array the app server sends.
    const requests: string[] = []
    setForebrainFetchTransport(async (input) => {
      const url = String(input)
      requests.push(url)
      if (url.includes('/api/actions')) {
        return new Response(JSON.stringify([
          {
            id: 'act-1',
            kind: 'approve_action',
            status: 'pending',
            tool_step_id: 's1',
            payload_json: JSON.stringify({ command: 'rm -rf /tmp/x' }),
          },
        ]), { status: 200, headers: { 'content-type': 'application/json' } })
      }
      return new Response(JSON.stringify({ ok: true }), { status: 200 })
    })
    const store = usePendingActions({
      sessionId: computed(() => 's-1'),
      version: computed(() => 1),
      contextUsedPercent: computed(() => 40),
    })
    void store.load()

    const wrapper = mount(ThreadView, {
      props: { ...base, messages: [messageWith([
        { kind: 'approval', id: 'ap0', actionId: 'act-1', toolStepId: 's1', actionKind: 'approve_action', status: 'pending' },
        { kind: 'tool', id: 'to1', step: {
          stepId: 's1', toolName: 'shell', status: 'awaiting_approval',
          cardFacts: { v: 1, tool: 'shell', status: 'awaiting approval', action: 'Running', target: 'rm -rf /tmp/x' },
        } },
      ])] },
      global: { provide: { [PendingActionsKey as symbol]: store } },
    })
    await flush()
    await flush()

    // The parked call's card carries the gate: the question and the answers.
    const card = wrapper.findComponent(ToolCallCard)
    expect(card.exists()).toBe(true)
    expect(card.props('pendingAction')).not.toBeNull()
    expect(card.props('pendingAction')?.id).toBe('act-1')
    expect(requests.some((line) => line.includes('/api/actions'))).toBe(true)
    setForebrainFetchTransport(null)
  })

  // The session anchors (plan 548): the thread marks the prompts the person
  // sent for the rail, and hands the shared anchor component its props.
  it('marks only the prompts the person sent with data-session-anchor', () => {
    const wrapper = threadOf(
      { id: 'u1', role: 'user', content: '我自己的提问' },
      { id: 'h1', role: 'user', content: '心跳发来的话', origin: 'heartbeat' },
      { id: 'p1', role: 'user', content: '另一个代理的信', origin: 'peer' },
      { id: 'p2', role: 'user', content: '', origin: 'peer_status', peerReceipts: [] },
    )
    const users = wrapper.findAll('.wv-user')
    expect(users).toHaveLength(2)
    const mine = users.find((node) => node.text().includes('我自己的提问'))
    expect(mine?.attributes('data-session-anchor')).toBeDefined()
    const heartbeat = users.find((node) => node.text().includes('心跳发来的话'))
    expect(heartbeat?.attributes('data-session-anchor')).toBeUndefined()
    expect(wrapper.findAll('[data-session-anchor]')).toHaveLength(1)
  })

  it('hands the anchors component its messages and forwards the list events', async () => {
    const messages: ChatMessage[] = [
      { id: 'u1', role: 'user', content: '第一条提问' },
      { id: 'u2', role: 'user', content: '第二条提问' },
    ]
    const wrapper = mount(ThreadView, {
      props: { ...base, messages, listOpen: true, canLoadOlder: true, loadingOlder: false },
      global: {
        stubs: {
          SessionAnchors: {
            name: 'SessionAnchors',
            props: ['messages', 'listOpen', 'canLoadOlder', 'loadingOlder'],
            emits: ['update:listOpen', 'load-older'],
            template: '<div data-testid="sa-stub" />',
          },
        },
      },
    })
    const stub = wrapper.findComponent({ name: 'SessionAnchors' })
    expect(stub.exists()).toBe(true)
    expect(stub.props('messages')).toHaveLength(2)
    expect(stub.props('listOpen')).toBe(true)
    expect(stub.props('canLoadOlder')).toBe(true)
    expect(stub.props('loadingOlder')).toBe(false)

    stub.vm.$emit('update:listOpen', false)
    stub.vm.$emit('load-older')
    expect(wrapper.emitted('update:listOpen')?.[0]).toEqual([false])
    expect(wrapper.emitted('load-older')).toHaveLength(1)
  })
})
