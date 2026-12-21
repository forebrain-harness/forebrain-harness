import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { ref } from 'vue'

import { setLocale } from '@/locales'
import type { SubagentTranscript, PeerDirectoryView } from '@/composables/useChatStream'
import { PeerDirectoryKey } from '@/composables/providePeerDirectory'
import RunWorkedLine from './RunWorkedLine.vue'
import ActivityLine from './ActivityLine.vue'
import ActivityStep from './ActivityStep.vue'
import PeerMessageCard from './PeerMessageCard.vue'
import SubagentConversation from './SubagentConversation.vue'
import SubagentCallCard from './SubagentCallCard.vue'

/**
 * A subagent's tab draws the transcript and closes an ended run with the
 * conversation's own worked line. Everything about the execution itself — its
 * clock, its checklist, its model and its context budget — belongs to the
 * composer bar of the tab, never to this content.
 */
describe('SubagentConversation', () => {
  beforeAll(() => setLocale('en'))
  afterEach(() => {
    setLocale('en')
    vi.restoreAllMocks()
  })

  function record(overrides: Partial<SubagentTranscript> = {}): SubagentTranscript {
    return {
      agentId: 'task-r',
      agentType: 'plan-reviewer',
      task: 'review the plan',
      status: 'running',
      blocks: [{ kind: 'prompt', text: 'review the plan' }],
      inputTokens: 0,
      outputTokens: 0,
      startedAt: new Date().toISOString(),
      updatedSeq: 1,
      ...overrides,
    }
  }

  it('closes an ended run with the conversation’s worked line', () => {
    const wrapper = mount(SubagentConversation, {
      props: {
        record: record({
          status: 'done',
          plan: { done: 2, total: 5 },
          blocks: [
            { kind: 'prompt', text: 'review the plan' },
            { kind: 'worked', id: 'worked:exec-1', durationMs: 60_000, finishedAt: new Date().toISOString(), plan: { done: 2, total: 5 } },
          ],
        }),
      },
    })
    const worked = wrapper.getComponent(RunWorkedLine)
    expect(worked.text()).toContain('2/5')
    // The task in flight is the running line's business: the closing line
    // prints the tally alone, the way the prototype's .worked does.
    expect(worked.text()).not.toContain('Fix the reducer')
    expect(worked.text()).toContain('Worked for 1m 00s')
  })

  // How an execution ended is said once, in its place — never again at the
  // foot of the tab. A stop is not a failure: it is the quiet line the card row
  // and the drawer's tab already use for it, not the red account a failure gets.
  it('says a stopped run once, quietly, and a failed one once, in red', () => {
    const stopped = mount(SubagentConversation, {
      props: {
        record: record({
          status: 'cancelled',
          blocks: [
            { kind: 'prompt', text: 'review the plan' },
            { kind: 'stopped', id: 'stopped:exec-1', status: 'cancelled' },
            { kind: 'worked', id: 'worked:exec-1', durationMs: 4000, finishedAt: new Date().toISOString() },
          ],
        }),
      },
    })
    const line = stopped.get('[data-testid="run-stopped-line"]')
    expect(line.text()).toBe('Run stopped')
    // The red account is not drawn a second time, nowhere at all.
    expect(stopped.find('[data-testid="run-error"]').exists()).toBe(false)
    expect(stopped.find('[data-slot="alert-title"]').exists()).toBe(false)
    expect(stopped.text().match(/Run stopped/g)).toHaveLength(1)

    const failed = mount(SubagentConversation, {
      props: {
        record: record({
          status: 'failed',
          blocks: [
            { kind: 'prompt', text: 'review the plan' },
            { kind: 'error', id: 'error:exec-1', text: 'provider refused' },
          ],
        }),
      },
    })
    expect(failed.find('[data-testid="run-stopped-line"]').exists()).toBe(false)
    expect(failed.find('[data-slot="alert-title"]').exists()).toBe(false)
    expect(failed.text()).toContain('provider refused')
  })

  // An execution whose approval wait could not be resumed says so in its own
  // words, in the same quiet line: its own ending and the engine's reason,
  // never the stop's sentence borrowed for a different ending.
  it('says an interrupted run in its own word, with the reason it carries', () => {
    const reason = 'approval continuation was interrupted after execution began; tool outcome is uncertain and was not retried'
    const wrapper = mount(SubagentConversation, {
      props: {
        record: record({
          status: 'interrupted',
          blocks: [
            { kind: 'prompt', text: 'review the plan' },
            { kind: 'stopped', id: 'stopped:exec-1', status: 'interrupted', reason },
            { kind: 'worked', id: 'worked:exec-1', durationMs: 4000, finishedAt: new Date().toISOString() },
          ],
        }),
      },
    })
    const line = wrapper.get('[data-testid="run-stopped-line"]')
    expect(line.text()).toContain('Run interrupted')
    expect(line.text()).not.toContain('Run stopped')
    expect(line.text()).toContain(reason)
    expect(line.get(`[title="${reason}"]`).text()).toBe(reason)
    // Still a stop: no red account anywhere.
    expect(wrapper.find('[data-testid="run-error"]').exists()).toBe(false)
    expect(wrapper.find('[data-slot="alert-title"]').exists()).toBe(false)
  })

  it('opens the task it was handed as a collapsed card and reports the fold', async () => {
    const long = 'review the plan '.repeat(40)
    const wrapper = mount(SubagentConversation, {
      props: { record: record({ blocks: [{ kind: 'prompt', text: long }] }) },
    })
    const card = wrapper.get('[data-testid="subagent-task-card"]')
    expect(card.text()).toContain('Its task')
    expect(card.classes()).not.toContain('is-open')
    const toggle = wrapper.get('[data-testid="subagent-task-toggle"]')
    expect(toggle.attributes('aria-label')).toBe('Show the whole task')
    expect(toggle.attributes('aria-expanded')).toBe('false')

    await toggle.trigger('click')
    expect(wrapper.emitted('fold-change')).toEqual([[{ id: 'prompt:0', open: true }]])

    // The saved fold state is what reopens it, so the reading survives a reload.
    await wrapper.setProps({ foldState: { 'prompt:0': true } })
    expect(wrapper.get('[data-testid="subagent-task-card"]').classes()).toContain('is-open')
    expect(wrapper.get('[data-testid="subagent-task-toggle"]').attributes('aria-label')).toBe('Collapse the task')

    await wrapper.get('[data-testid="subagent-task-toggle"]').trigger('click')
    expect(wrapper.emitted('fold-change')?.slice(-1)).toEqual([[{ id: 'prompt:0', open: false }]])
  })

  it('leaves the working line, the budget and the header to the tab that holds it', () => {
    const wrapper = mount(SubagentConversation, {
      props: {
        record: record({
          agentType: 'plan-reviewer',
          modelProvider: 'zhipuai',
          model: 'glm-5.3-flash',
          tokenBudget: { percentLeft: 35, contextWindow: 1_000_000 },
          plan: { done: 1, total: 3 },
        }),
      },
    })
    expect(wrapper.text()).not.toContain('Working (')
    expect(wrapper.find('[data-testid="subagent-budget"]').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('zhipuai/glm-5.3-flash')
    // No header and no way back out: the drawer owns both.
    expect(wrapper.find('header').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('Back')
  })

  it('says it has no answer yet once an ended run produced none', () => {
    const running = mount(SubagentConversation, { props: { record: record() } })
    expect(running.text()).not.toContain('No answer yet')

    const ended = mount(SubagentConversation, { props: { record: record({ status: 'cancelled' }) } })
    expect(ended.text()).toContain('No answer yet')
  })

  it("draws a message the user sent it as the user's own message", () => {
    const wrapper = mount(SubagentConversation, {
      props: {
        record: record({
          blocks: [
            { kind: 'prompt', text: 'answer briefly' },
            { kind: 'user', id: 'u1', text: 'continue' },
          ],
        }),
      },
    })
    const user = wrapper.get('[data-testid="subagent-user-message"]')
    expect(user.text()).toContain('continue')
  })

  // A letter another agent wrote is a step on the activity line, never a
  // bubble of the reader's own words: the sender's identity block is the
  // node, and the card is the conversation's own PeerMessageCard, with the
  // directory's labels when the conversation has provided one.
  it('draws a peer letter on the activity line with the sender as its node', () => {
    const directory = ref<PeerDirectoryView>({
      files: [],
      sameTree: [{ name: 'forebrain-harness-28', kind: 'terminal', mark: '28', tone: 1, self: false }],
      other: [],
      otherTotal: 0,
    })
    const wrapper = mount(SubagentConversation, {
      props: {
        record: record({
          blocks: [
            { kind: 'prompt', text: 'probe the network' },
            { kind: 'tool', step: { stepId: 'c1', toolName: 'shell',   status: 'completed' } },
            {
              kind: 'letter', id: 'l1', fromName: 'forebrain-harness-28', mark: '28', tone: 1,
              body: 'do not touch liveness.go',
              content: '<cross-session-message from="uds:/tmp/a.sock" from-name="forebrain-harness-28">do not touch liveness.go</cross-session-message>',
              createdAt: Date.parse('2026-09-06T00:00:02Z'),
            },
            { kind: 'assistant', text: 'understood', open: false },
          ],
        }),
      },
      global: { provide: { [PeerDirectoryKey as symbol]: directory } },
    })
    // The call, the letter and the answer hang on one line together.
    expect(wrapper.findAllComponents(ActivityLine)).toHaveLength(1)
    const card = wrapper.getComponent(PeerMessageCard)
    expect(card.props('fromName')).toBe('forebrain-harness-28')
    expect(card.props('kind')).toBe('terminal')
    expect(card.props('sameTree')).toBe(true)
    // The body the engine read, with the envelope kept only as the fallback:
    // the card's own rendering is its own test's contract.
    expect(card.props('body')).toBe('do not touch liveness.go')
    expect(card.props('content')).toBe('<cross-session-message from="uds:/tmp/a.sock" from-name="forebrain-harness-28">do not touch liveness.go</cross-session-message>')
    expect(card.text()).toContain('forebrain-harness-28')
    expect(card.text()).toContain('Terminal')
    expect(card.text()).toContain('Same directory')
    // The sender's block is the step's node, in the icon column.
    const step = wrapper.find('.letter-step')
    expect(step.exists()).toBe(true)
    const node = step.find('.relative > [data-testid="peer-mark"]')
    expect(node.exists()).toBe(true)
    expect(node.text()).toBe('28')
    // Another agent's words never take the reader's bubble.
    expect(wrapper.find('[data-testid="subagent-user-message"]').exists()).toBe(false)
  })

  // A letter the engine read no sender for — and a tab outside a directory
  // provider — still draws the card: the text is the body, the name falls
  // back to the unknown agent, and no label is invented.
  it('draws a nameless letter with the fallback name and no directory labels', () => {
    const wrapper = mount(SubagentConversation, {
      props: {
        record: record({
          blocks: [
            { kind: 'prompt', text: 'probe the network' },
            { kind: 'letter', id: 'l1', content: 'a plain interjection', createdAt: Date.parse('2026-09-06T00:00:02Z') },
          ],
        }),
      },
    })
    const card = wrapper.getComponent(PeerMessageCard)
    expect(card.props('kind')).toBe('')
    expect(card.props('sameTree')).toBe(false)
    expect(card.props('content')).toBe('a plain interjection')
    expect(card.text()).toContain('Unknown agent')
    expect(wrapper.find('[data-testid="subagent-user-message"]').exists()).toBe(false)
  })

  // A background process's exit note a subagent was handed is a step on the
  // activity line, like a letter: the conversation's own ProcessExitCard,
  // never a bubble of the reader's words and never the model-facing reminder.
  it('draws a process exit note on the activity line and never as the user’s bubble', () => {
    const wrapper = mount(SubagentConversation, {
      props: {
        record: record({
          blocks: [
            { kind: 'prompt', text: 'probe the network' },
            { kind: 'tool', step: { stepId: 'c1', toolName: 'shell',   status: 'completed' } },
            {
              kind: 'process-exit', id: 'p1',
              body: '`job`\nterminated by signal 9\n\nboom\n\nlog: /tmp/job.log',
              failed: true, exitCode: 137, exitSignal: 9,
            },
            { kind: 'assistant', text: 'saw it exit', open: false },
          ],
        }),
      },
    })
    // The call, the exit note and the answer hang on one line together.
    expect(wrapper.findAllComponents(ActivityLine)).toHaveLength(1)
    const card = wrapper.get('[data-testid="process-exit-card"]')
    expect(card.attributes('data-state')).toBe('danger')
    expect(card.text()).toContain('Background process exited')
    expect(card.text()).toContain('`job`')
    expect(card.text()).toContain('Exit code 137')
    expect(card.text()).toContain('Signal 9')
    const step = wrapper.find('.process-exit-step')
    expect(step.exists()).toBe(true)
    expect(step.find('[data-testid="process-exit-card"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="subagent-user-message"]').exists()).toBe(false)
  })

  it('draws a clean process exit note in its quiet state, reading no words in the body', () => {
    const wrapper = mount(SubagentConversation, {
      props: {
        record: record({
          blocks: [
            { kind: 'prompt', text: 'probe the network' },
            { kind: 'process-exit', id: 'p2', body: '`build`\nok', failed: false, exitCode: 0, exitSignal: 0 },
          ],
        }),
      },
    })
    const card = wrapper.get('[data-testid="process-exit-card"]')
    expect(card.attributes('data-state')).toBe('ok')
    expect(card.text()).toContain('Exited')
    expect(card.text()).toContain('Exit code 0')
  })

  it('marks the nested dispatch the drawer has open', () => {
    const wrapper = mount(SubagentConversation, {
      props: {
        record: record({
          blocks: [
            { kind: 'prompt', text: 'split the work' },
            {
              kind: 'subagent',
              id: 'call-1',
              stepId: 'call-1',
              step: {
                stepId: 'call-1',
                toolName: 'subagent_run',
                status: 'running',
                subagentCall: { verb: 'run', tasks: [{ index: 0, key: 'subagent-9a1f', title: 'look at the middleware', agentType: 'explore', status: 'running' }] },
              },
            },
          ],
        }),
        activeAgentId: 'subagent-9a1f',
      },
    })
    const rows = wrapper.findAllComponents(SubagentCallCard).flatMap((card) => card.findAll('[data-testid="subagent-task-row"]'))
    expect(rows).toHaveLength(1)
    expect(rows[0].attributes('aria-current')).toBe('true')
  })

  /**
   * The subagent's own run hangs on the same activity line the conversation
   * draws (owner 2026-10-25) — with the robot as the speaker's node and a
   * call's state as the call's node. The task it was handed stays off the
   * line: it is the frame, not a step.
   */
  it('hangs its blocks on one activity line, the robot speaking', async () => {
    const wrapper = mount(SubagentConversation, {
      props: {
        record: record({
          status: 'done',
          blocks: [
            { kind: 'prompt', text: 'answer briefly' },
            { kind: 'thinking', text: 'weighing it', open: false, startedAt: 0, durationMs: 1000 },
            { kind: 'assistant', text: 'here is the answer', open: false },
            { kind: 'tool', step: { stepId: 'c1', toolName: 'shell',   status: 'completed' } },
            { kind: 'worked', id: 'worked:exec-1', durationMs: 60_000, finishedAt: new Date().toISOString() },
          ],
        }),
      },
    })
    expect(wrapper.findAllComponents(ActivityLine)).toHaveLength(1)
    // The execution's last words are its answer, drawn in the reader's own
    // column (owner 2026-11-28): a thought and a call remain on the line.
    const steps = wrapper.findAllComponents(ActivityStep)
    expect(steps).toHaveLength(2)
    expect(wrapper.find('.activity-node--say').exists()).toBe(false)
    expect(wrapper.find('.activity-node--think').exists()).toBe(true)
    // The call's node is its state.
    const statusNode = wrapper.find('.tool-status.tool-status--node')
    expect(statusNode.exists()).toBe(true)
    expect(statusNode.classes()).toContain('tool-status--done')
    // The task card stays off the line; the worked line is the fold's handle.
    expect(wrapper.find('[data-testid="subagent-task-card"]').exists()).toBe(true)
    const handle = wrapper.get('[data-testid="activity-fold-handle"]')
    expect(handle.text()).toContain('Worked for 1m 00s')
    await flushPromises()
    await flushPromises()
    expect(wrapper.get('.turn-answer').text()).toContain('here is the answer')
  })

  it('leaves the first-token wait and step tally out of the worked line', () => {
    const wrapper = mount(SubagentConversation, {
      props: {
        record: record({
          status: 'done',
          blocks: [
            { kind: 'prompt', text: 'answer briefly' },
            { kind: 'thinking', text: 'weighing it', open: false, startedAt: 0, durationMs: 1000 },
            { kind: 'tool', step: { stepId: 'c1', toolName: 'shell', status: 'completed' } },
            { kind: 'assistant', text: 'here is the answer', open: false },
            { kind: 'worked', id: 'worked:exec-1', durationMs: 60_000, finishedAt: new Date().toISOString(), firstTokenMs: 700 },
          ],
        }),
      },
    })
    const handle = wrapper.get('[data-testid="activity-fold-handle"]')
    expect(handle.text()).toContain('Worked for 1m 00s')
    expect(handle.text()).not.toContain('first token')
    expect(handle.text()).not.toContain('step')

    const empty = mount(SubagentConversation, {
      props: {
        record: record({
          status: 'done',
          blocks: [
            { kind: 'prompt', text: 'answer briefly' },
            { kind: 'worked', id: 'worked:exec-1', durationMs: 60_000, finishedAt: new Date().toISOString(), firstTokenMs: 700 },
          ],
        }),
      },
    })
    const line = empty.getComponent(RunWorkedLine)
    expect(line.text()).toContain('Worked for 1m 00s')
    expect(line.text()).not.toContain('first token')
  })
})
