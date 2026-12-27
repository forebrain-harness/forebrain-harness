import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest'
import { config, flushPromises, mount } from '@vue/test-utils'
import { ref } from 'vue'
import tip from '@/directives/tip'

import { setLocale } from '@/locales'
import ToolCallCard from './ToolCallCard.vue'
import { usePendingActions } from '@/composables/usePendingActions'
import { PendingActionsKey } from '@/composables/providePendingActions'
import { SurfaceNavigationKey, type SurfaceNavigation } from '@/composables/provideSurfaceNavigation'
import type { ActionRow } from '@/composables/usePendingActions'
import type { CardFacts, SubagentToolStep } from '@/composables/useChatStream'

// The app registers `tip` once (main.ts); mounting here does the same, so an
// element that names itself with it resolves instead of warning.
config.global.directives = { tip }

function stepOf(overrides: Partial<SubagentToolStep> = {}): SubagentToolStep {
  return {
    stepId: 'call-1',
    toolName: 'read_file',
    status: 'completed',
    ...overrides,
  }
}

/** A facts document for a test step, with the safe defaults the card reads. */
function facts(tool: string, extra: Partial<CardFacts> = {}): CardFacts {
  return { v: 1, tool, status: 'completed', ...extra }
}

/**
 * An image step draws its pixels as a thumbnail fetched from the workspace raw
 * endpoint — never base64 in the step payload — and every other step draws no
 * <img> at all.
 */
describe('ToolCallCard', () => {
  beforeAll(() => setLocale('en'))
  afterEach(() => setLocale('en'))

  it('renders a thumbnail pointing at the raw endpoint for an image step', () => {
    const wrapper = mount(ToolCallCard, {
      props: {
        // Content renders only while the card is open.
        open: true,
        scope: { sessionId: 's1' },
        step: stepOf({
          previewKind: 'image',
          previewPath: '/proj/shot.png',
          previewWidth: 1200,
          previewHeight: 600,
          previewBytes: 1450000,
        }),
      },
    })

    const img = wrapper.find('img')
    expect(img.exists()).toBe(true)
    expect(img.attributes('src')).toBe('/api/workspace/file/raw?path=%2Fproj%2Fshot.png&session_id=s1')
    expect(img.attributes('loading')).toBe('lazy')
    expect(img.attributes('alt')).toContain('shot.png')
    expect(img.attributes('alt')).toContain('1200×600')
    // A click opens the full image in a new tab.
    expect(wrapper.find('a').attributes('href')).toBe(img.attributes('src'))
    expect(wrapper.find('a').attributes('target')).toBe('_blank')
  })

  // The memory citation card's head names the first file it used and how many
  // more, and nothing folds under it — no rows, no "(no output)" placeholder,
  // no error body, even with `open` forced.
  it('draws a memory citation as its head alone, with no body or fold', () => {
    const wrapper = mount(ToolCallCard, {
      props: {
        open: true,
        step: stepOf({
          toolName: 'report_memory_citations',
          cardFacts: facts('report_memory_citations', {
            action: 'Used memory',
            target: 'MEMORY.md +1',
            result: {
              memoryCitations: {
                recorded: 2,
                citations: [
                  { path: 'MEMORY.md', lineStart: 10, lineEnd: 12, note: 'root cause' },
                  { path: 'memory_summary.md', lineStart: 14, lineEnd: 14, note: '' },
                ],
              },
            },
          }),
        }),
      },
    })

    expect(wrapper.get('.tool-head').text()).toContain('Used memory')
    expect(wrapper.get('.tool-head').text()).toContain('MEMORY.md +1')
    expect(wrapper.find('[data-slot="collapsible-trigger"]').exists()).toBe(false)
    expect(wrapper.find('.tool-head-chev').exists()).toBe(false)
    expect(wrapper.find('.tool-card-body').exists()).toBe(false)
    const text = wrapper.text()
    expect(text).not.toContain('lines 10-12')
    expect(text).not.toContain('memory_summary.md')
    for (const banned of ['report_memory_citations', 'entries', 'line_start', 'line_end', 'rollout_ids', 'recorded']) {
      expect(text).not.toContain(banned)
    }
  })

  it('draws a failed memory citation as its head alone with no error body', () => {
    const wrapper = mount(ToolCallCard, {
      props: {
        open: true,
        step: stepOf({
          toolName: 'report_memory_citations',
          status: 'failed',
          error: 'failed to write',
          cardFacts: facts('report_memory_citations', { status: 'failed', action: 'Used memory' }),
        }),
      },
    })
    expect(wrapper.find('.tool-card-body').exists()).toBe(false)
    expect(wrapper.text()).toContain('Used memory')
    expect(wrapper.text()).not.toContain('failed to write')
  })

  it('lists an answer the engine read instead of printing the JSON it arrived in', () => {    const wrapper = mount(ToolCallCard, {
      props: {
        open: true,
        step: stepOf({
          toolName: 'SendMessage',
          cardFacts: facts('SendMessage', {
            result: {
              generic: {
                rows: [
                  { depth: 0, label: 'Success', value: 'true' },
                  { depth: 0, label: 'Message', value: 'Resuming agent aacb0c9' },
                  { depth: 0, label: 'Pin' },
                  { depth: 1, label: 'Id', value: 'aacb' },
                  { depth: 1, label: 'Ref', value: '13d70d' },
                ],
              },
            },
          }),
        }),
      },
    })

    const rows = wrapper.findAll('[data-testid="tool-answer-row"]')
    expect(rows.map((row) => [row.find('dt').text(), row.find('dd').exists() ? row.find('dd').text() : ''])).toEqual([
      ['Success', 'true'],
      ['Message', 'Resuming agent aacb0c9'],
      ['Pin', ''],
      ['Id', 'aacb'],
      ['Ref', '13d70d'],
    ])
    expect(rows[0].find('dt').text()).toBe('Success')
    expect(rows[0].find('dd').text()).toBe('true')
    expect(rows[2].find('dd').exists()).toBe(false)
    expect(rows[3].attributes('style')).toContain('--depth: 1')
    expect(wrapper.text()).not.toContain('{')
    expect(wrapper.text()).not.toContain('"success"')
  })

  it('draws the peer tools as their own cards, never as field rows', () => {
    const roster = mount(ToolCallCard, {
      props: {
        open: true,
        step: stepOf({
          toolName: 'peer_list',
          cardFacts: facts('peer_list', {
            result: { peers: { rows: [], peers: [{ name: 'proj-99', kind: 'terminal', status: 'idle', display: 'proj-99', mark: '99', tone: 1 }] } },
          }),
        }),
      },
    })
    expect(roster.find('[data-testid="peer-roster"]').exists()).toBe(true)
    expect(roster.find('[data-testid="tool-answer"]').exists()).toBe(false)
    expect(roster.text()).toContain('proj-99')

    const sent = mount(ToolCallCard, {
      props: {
        open: true,
        step: stepOf({
          toolName: 'peer_send',
          cardFacts: facts('peer_send', {
            result: { peers: { rows: [], send: { message: 'hello', status: 'delivered', to: 'proj-ff', peerStatus: 'busy' } } },
          }),
        }),
      },
    })
    expect(sent.find('[data-testid="peer-send"]').exists()).toBe(true)
    expect(sent.find('.message').text()).toBe('hello')
    expect(sent.find('[data-testid="tool-answer"]').exists()).toBe(false)

    // A failed call keeps its error, whatever facts it carried.
    const failed = mount(ToolCallCard, {
      props: {
        open: true,
        step: stepOf({
          toolName: 'peer_send',
          status: 'failed',
          error: 'no agent named "x"',
          cardFacts: facts('peer_send', { status: 'failed', result: { peers: { rows: [], send: { message: 'hello' } } } }),
        }),
      },
    })
    expect(failed.find('[data-testid="peer-send"]').exists()).toBe(false)
    expect(failed.text()).toContain('no agent named')
    // The reason verbatim: the header names the call, so the body carries no
    // tool-name prefix and no error heading of its own (owner 2026-12-02).
    expect(failed.find('.tool-body-error').text()).toBe('no agent named "x"')
    expect(failed.text()).not.toContain('tool peer_send:')
    expect(failed.text()).not.toContain('error (peer_send)')
  })

  it('draws a usable-models roster as its own card, and replays an older text-only answer as fields', () => {
    const roster = mount(ToolCallCard, {
      props: {
        open: true,
        step: stepOf({
          toolName: 'list_usable_models',
          cardFacts: facts('list_usable_models', {
            result: { peers: { rows: [], models: [{ provider: 'zhipuai', model: 'glm-5.3', efforts: ['low', 'medium'], defaultEffort: 'medium' }] } },
          }),
        }),
      },
    })
    expect(roster.find('[data-testid="usable-models"]').exists()).toBe(true)
    expect(roster.find('[data-testid="tool-answer"]').exists()).toBe(false)
    expect(roster.text()).toContain('glm-5.3')

    // A stored row from before the roster field still reads as its own facts.
    const replayed = mount(ToolCallCard, {
      props: {
        open: true,
        step: stepOf({
          toolName: 'list_usable_models',
          cardFacts: facts('list_usable_models', {
            result: { peers: { rows: [], text: 'glm-5.3 (zhipuai) — thinking: low, medium' } },
          }),
        }),
      },
    })
    expect(replayed.find('[data-testid="usable-models"]').exists()).toBe(false)
    expect(replayed.find('[data-testid="tool-answer"]').exists()).toBe(true)
  })

  it('draws an empty model roster as its own empty state, not the peer roster', () => {
    // The engine notes only an empty roster, and that note is the model
    // card's own localized state (plan 337 Q4) — it must not route the
    // answer to the peer roster, whose empty words are a different fact.
    const empty = mount(ToolCallCard, {
      props: {
        open: true,
        step: stepOf({
          toolName: 'list_usable_models',
          cardFacts: facts('list_usable_models', {
            result: { peers: { rows: [], note: "No model is allowed for subagents you pick. Omit model to run on the conversation's model." } },
          }),
        }),
      },
    })
    expect(empty.find('[data-testid="usable-models-empty"]').exists()).toBe(true)
    expect(empty.find('[data-testid="peer-roster-empty"]').exists()).toBe(false)
    expect(empty.text()).toContain('No model can be dispatched to a subagent.')
    expect(empty.text()).not.toContain('No model is allowed for subagents you pick.')

    // The peer roster keeps its own empty state: the guard excludes the
    // model tool only, never a peer_list answer.
    const peers = mount(ToolCallCard, {
      props: {
        open: true,
        step: stepOf({
          toolName: 'peer_list',
          cardFacts: facts('peer_list', {
            result: { peers: { rows: [], peers: [], note: 'No agents can be messaged.' } },
          }),
        }),
      },
    })
    expect(peers.find('[data-testid="peer-roster-empty"]').exists()).toBe(true)
    expect(peers.find('[data-testid="usable-models"]').exists()).toBe(false)
  })

  it('reads an answer that is text as Markdown, and a failed call keeps its error', async () => {
    const text = mount(ToolCallCard, {
      props: {
        open: true,
        step: stepOf({
          toolName: 'TaskCreate',
          cardFacts: facts('TaskCreate', { result: { generic: { rows: [], text: 'Task **#6** created' } } }),
        }),
      },
    })
    await vi.waitFor(() => expect(text.find('[data-testid="tool-answer"] strong').exists()).toBe(true), { timeout: 2000 })
    expect(text.find('[data-testid="tool-answer"] strong').text()).toBe('#6')
    expect(text.text()).not.toContain('output:')

    const failed = mount(ToolCallCard, {
      props: {
        open: true,
        step: stepOf({
          toolName: 'TaskStop',
          status: 'failed',
          error: 'no such task',
          cardFacts: facts('TaskStop', { status: 'failed' }),
        }),
      },
    })
    expect(failed.find('[data-testid="tool-answer"]').exists()).toBe(false)
    expect(failed.text()).toContain('no such task')
  })

  it('renders no thumbnail for a text step', () => {
    const wrapper = mount(ToolCallCard, {
      props: { open: true, scope: { sessionId: 's1' }, step: stepOf() },
    })
    expect(wrapper.find('img').exists()).toBe(false)
  })

  it('renders no thumbnail when the caller supplied no scope', () => {
    const wrapper = mount(ToolCallCard, {
      props: {
        open: true,
        step: stepOf({ previewKind: 'image', previewPath: '/proj/shot.png', previewWidth: 1, previewHeight: 1 }),
      },
    })
    expect(wrapper.find('img').exists()).toBe(false)
  })

  it('captions the thumbnail with dimensions, bytes and scaled, omitting unknowns', () => {
    const wrapper = mount(ToolCallCard, {
      props: {
        open: true,
        scope: { sessionId: 's1' },
        step: stepOf({
          previewKind: 'image',
          previewPath: '/proj/shot.png',
          previewWidth: 1200,
          previewHeight: 600,
          previewBytes: 1_450_000,
          previewScaled: true,
        }),
      },
    })
    // Aligned with the TUI's ▤ line: WxH bytes scaled.
    expect(wrapper.text()).toContain('1200×600')
    expect(wrapper.text()).toContain('1.4 MB')
    expect(wrapper.text()).toContain('scaled')

    const partial = mount(ToolCallCard, {
      props: {
        open: true,
        scope: { sessionId: 's1' },
        // A refused or degraded block: dimensions parsed, no bytes, no scale.
        // The summary says no size either, so a stray byte count can only come
        // from the caption.
        step: stepOf({
          previewKind: 'image',
          previewPath: '/proj/shot.png',
          previewWidth: 1200,
          previewHeight: 600,
        }),
      },
    })
    expect(partial.text()).toContain('1200×600')
    expect(partial.text()).not.toContain('scaled')
    expect(partial.text()).not.toMatch(/\d+(\.\d+)? (KB|MB)/)
  })

  it('never announces 0×0 for an image whose dimensions are unknown', () => {
    const wrapper = mount(ToolCallCard, {
      props: {
        open: true,
        scope: { sessionId: 's1' },
        step: stepOf({ previewKind: 'image', previewPath: '/proj/shot.webp' }),
      },
    })
    const alt = wrapper.find('img').attributes('alt')
    expect(alt).toContain('shot.webp')
    expect(alt).not.toContain('0×0')
  })

  it('draws an answered question as its question and its answers, opened', () => {
    const wrapper = mount(ToolCallCard, {
      props: {
        step: stepOf({
          toolName: 'user_interaction',
          status: 'completed',
          cardFacts: facts('user_interaction', {
            action: 'Asked user',
            result: {
              ask: {
                questions: [
                  { header: 'Mode', question: '这次改动怎么交付？' },
                  { header: 'Scope', question: '要动哪些范围？' },
                ],
                answers: [
                  { header: 'Mode', selections: ['设计方案并开发实施'] },
                  { header: 'Scope', selections: ['TUI', '网关'] },
                ],
              },
            },
          }),
        }),
      },
    })
    const done = wrapper.get('[data-testid="ask-done"]')
    expect(done.findAll('.q').map((q) => q.text())).toEqual(['这次改动怎么交付？', '要动哪些范围？'])
    expect(done.findAll('.ans').map((a) => a.text())).toEqual([
      '→ 设计方案并开发实施',
      '→ TUI',
      '→ 网关',
    ])
    // A settled ask is drawn open: the answer is the point of the card.
    expect(wrapper.get('[data-slot="collapsible-trigger"]').attributes('aria-expanded')).toBe('true')
  })

  it('keeps a question that is still waiting as an ordinary call', () => {
    const wrapper = mount(ToolCallCard, {
      props: {
        step: stepOf({ toolName: 'user_interaction', status: 'awaiting approval' }),
      },
    })
    expect(wrapper.find('[data-testid="ask-done"]').exists()).toBe(false)
  })

  it('keeps a short summary out of the body: no command block in the card', () => {
    const wrapper = mount(ToolCallCard, {
      props: { open: true, scope: { sessionId: 's1' }, step: stepOf() },
    })
    expect(wrapper.find('.cmd-full').exists()).toBe(false)
  })

  it('holds a long command to one head line: the body is the result only', () => {
    const summary = `ran echo ${'x'.repeat(200)}`
    const wrapper = mount(ToolCallCard, {
      props: {
        open: true,
        scope: { sessionId: 's1' },
        step: stepOf({
          toolName: 'shell',
          cardFacts: facts('shell', { action: 'Ran', target: summary }),
        }),
      },
    })
    // The command is the head; the body holds the result, not the command.
    expect(wrapper.find('.cmd-full').exists()).toBe(false)
    expect(wrapper.find('.tool-card-body').exists()).toBe(true)
    expect(wrapper.find('.tool-card-body').text()).not.toContain(summary)
    const head = wrapper.get('[data-slot="collapsible-trigger"]')
    const title = head.get('.ttl')
    // One line, whatever it holds — and no native tooltip: the eye button is
    // the way to see the whole of it.
    expect(title.attributes('title')).toBeUndefined()
  })

  it('offers the eye on a multi-line command and opens it as a command document', async () => {
    const command = 'cat <<\'EOF\' > /tmp/x\nbody\nEOF'
    const wrapper = mount(ToolCallCard, {
      props: {
        open: true,
        scope: { sessionId: 's1' },
        step: stepOf({
          toolName: 'shell',
          cardFacts: facts('shell', { action: 'Ran', target: command.replace(/\n/g, ' ') }),
          input: { command },
        }),
      },
    })
    const eye = wrapper.find('[data-testid="tool-show-all"]')
    expect(eye.exists()).toBe(true)
    await eye.trigger('click')
    const emitted = wrapper.emitted('open-doc')
    expect(emitted).toHaveLength(1)
    expect(emitted![0]![0]).toMatchObject({ kind: 'command', command })
  })

  it('offers the eye only when the head line actually had to cut its text', async () => {
    const wrapper = mount(ToolCallCard, {
      props: {
        open: true,
        scope: { sessionId: 's1' },
        step: stepOf({ toolName: 'shell', cardFacts: facts('shell', { action: 'Ran', target: 'ls' }) }),
      },
    })
    // jsdom lays nothing out, so nothing is cut: no eye for a line that fits.
    expect(wrapper.find('[data-testid="tool-show-all"]').exists()).toBe(false)

    // A head whose object overflows its room says so: the measured widths are
    // pinned the way a ResizeObserver would report them, and the card
    // re-measures when its head's words change.
    const long = `ran echo ${'x'.repeat(200)}`
    await wrapper.setProps({ step: stepOf({ toolName: 'shell', cardFacts: facts('shell', { action: 'Ran', target: long }) }) })
    const ttl = wrapper.element.querySelector('.ttl') as HTMLElement
    Object.defineProperty(ttl, 'scrollWidth', { configurable: true, value: 800 })
    Object.defineProperty(ttl, 'clientWidth', { configurable: true, value: 120 })
    await wrapper.setProps({ step: stepOf({ toolName: 'shell', cardFacts: facts('shell', { action: 'Ran', target: `${long} more` }) }) })
    expect(wrapper.find('[data-testid="tool-show-all"]').exists()).toBe(true)
  })

  // A call that never ran is canceled, not refused: in a conversation that
  // asks for no approvals nothing was denied, so the state word must never say so.
  // (Drawn off the line, where the state sits in the head as a badge.)
  it('says a call that never ran was canceled, and a refused one was denied', () => {
    const state = (status: string) => mount(ToolCallCard, {
      props: { onLine: false, step: stepOf({ status,  toolName: 'shell' }) },
    }).get('.tool-status')

    const canceled = state('canceled')
    expect(canceled.text()).toBe('Canceled')
    expect(canceled.classes()).toContain('tool-status--canceled')

    const denied = state('denied')
    expect(denied.text()).toBe('Denied')
    expect(denied.classes()).toContain('tool-status--denied')
  })

  // The head is the engine's header — the terminal's words — so only a shell
  // call says "Ran"; every other tool names what it did.
  it('heads the card with the engine header and draws the state as an icon', () => {
    const wrapper = mount(ToolCallCard, {
      props: {
        onLine: false,
        step: stepOf({
          toolName: 'read_file',
          cardFacts: facts('read_file', { action: 'Read', target: 'plans/100.md', suffix: 'lines 1-96' }),
        }),
      },
    })
    expect(wrapper.get('.ttl .verb').text()).toBe('Read')
    expect(wrapper.get('.ttl .tgt').text()).toBe('plans/100.md')
    expect(wrapper.get('.ttl .sfx').text()).toBe('lines 1-96')
    expect(wrapper.text()).not.toContain('ran read')
    // The state is an icon with its word as the label, not a word in the header.
    const state = wrapper.get('.tool-status')
    expect(state.attributes('role')).toBe('img')
    expect(state.attributes('aria-label')).toBe('Done')
    expect(state.find('svg').exists()).toBe(true)
  })

  // The notes tool says which operation ran (pkg/tool/header_parts.go), so the
  // head is never the bare noun — and the facts word it in the reader's
  // language, not just the engine's English.
  it('heads a notes card with the operation it ran, in the reader’s language', () => {
    const read = mount(ToolCallCard, {
      props: {
        open: true,
        step: stepOf({
          toolName: 'intermediate_tool',
          cardFacts: facts('intermediate_tool', { action: 'Read notes' }),
        }),
      },
    })
    expect(read.get('.ttl .solo').text()).toBe('Read notes')
    read.unmount()

    setLocale('zh')
    const readZh = mount(ToolCallCard, {
      props: {
        open: true,
        step: stepOf({
          toolName: 'intermediate_tool',
          cardFacts: facts('intermediate_tool', { action: 'Read notes' }),
        }),
      },
    })
    expect(readZh.get('.ttl .solo').text()).toBe('已读取笔记')
    readZh.unmount()
    setLocale('en')

    const saved = mount(ToolCallCard, {
      props: {
        open: true,
        step: stepOf({
          toolName: 'intermediate_tool',
          cardFacts: facts('intermediate_tool', { action: 'Saved notes' }),
        }),
      },
    })
    expect(saved.get('.ttl .solo').text()).toBe('Saved notes')
    saved.unmount()
  })

  // The capture card (pkg/tool/header_parts.go): the head says what was
  // captured and names a page's URL — never the tool's own name — and the
  // same facts word it in Chinese.
  it('heads a capture card by what it captured, in the reader’s language', () => {
    const captureFacts = facts('capture', { action: 'Captured page', target: 'http://localhost:3000', durationMs: 600 })
    const wrapper = mount(ToolCallCard, {
      props: {
        open: true,
        step: stepOf({ toolName: 'capture', cardFacts: captureFacts }),
      },
    })
    expect(wrapper.get('.ttl').text()).toContain('Captured page')
    expect(wrapper.get('.ttl').text()).toContain('http://localhost:3000')
    expect(wrapper.text()).not.toContain('Called capture')
    wrapper.unmount()

    setLocale('zh')
    const zh = mount(ToolCallCard, {
      props: {
        open: true,
        step: stepOf({ toolName: 'capture', cardFacts: captureFacts }),
      },
    })
    expect(zh.get('.ttl').text()).toContain('已截取页面')
    expect(zh.get('.ttl').text()).toContain('http://localhost:3000')
    expect(zh.text()).not.toContain('Called capture')
    zh.unmount()
    setLocale('en')
  })

  it('draws a shell call’s body from its card facts — no Markdown body anywhere', () => {
    const wrapper = mount(ToolCallCard, {
      props: {
        open: true,
        scope: { sessionId: 's1' },
        step: stepOf({
          toolName: 'shell',
          input: { command: 'go vet ./pkg/gateway/...' },
          cardFacts: facts('shell', {
            action: 'Ran',
            target: 'go vet ./pkg/gateway/...',
            result: {
              shell: {
                stdout: 'no issues', stderr: 'pkg/gateway/ws.go:81: too many arguments', exitCode: 1,
                stdoutOmittedBytes: 0, stderrOmittedBytes: 0, omittedBytes: 0,
                retrieveId: 0, spoolOmittedBytes: 0,
                files: [], notes: [],
              },
            },
          }),
        }),
      },
    })
    const body = wrapper.get('.tool-card-body')
    expect(body.text()).toContain('no issues')
    expect(body.text()).toContain('too many arguments')
    // The very things the old Markdown body put on screen are gone.
    expect(body.text()).not.toContain('**shell**')
    expect(body.text()).not.toContain('input:')
    expect(body.text()).not.toContain('output:')
    expect(body.text()).not.toContain('stdout:')
    expect(body.text()).not.toContain('stderr:')
    expect(body.text()).not.toContain('sandbox_backend')
    // A non-zero exit rides the head, left of the duration.
    expect(wrapper.get('[data-slot="collapsible-trigger"]').text()).toContain('Exit 1')
  })

  it('opens a file tool’s card with the unified diff block and line numbers', async () => {
    const wrapper = mount(ToolCallCard, {
      props: {
        open: true,
        scope: { sessionId: 's1' },
        step: stepOf({
          toolName: 'edit_file',
          cardFacts: facts('edit_file', {
            action: 'Edited', target: 'a.go',
            result: {
              file: { path: 'a.go', diff: { path: 'a.go', added: 1, deleted: 1, unifiedDiff: '@@ -1 +1 @@\n-old\n+new' } },
              diagnostics: { new: 1, files: 1, items: [{ path: 'a.go', severity: 'error', line: 1, column: 1, message: 'broken' }] },
            },
          }),
        }),
      },
    })
    const diffBlock = wrapper.get('[data-testid="diff-block"]')
    expect(diffBlock.findAll('.dr .g').map((n) => n.text())).toEqual(['1', '1'])
    expect(diffBlock.findAll('.dr.add')).toHaveLength(1)
    expect(diffBlock.findAll('.dr.del')).toHaveLength(1)
    expect(wrapper.text()).not.toContain('output:')
    expect(wrapper.text()).toContain('lsp diagnostics: 1 new in 1 file')

    // A write_file that replaces an existing file is the same coloured diff
    // block with line numbers, never a trailing output: JSON block.
    const overwritten = mount(ToolCallCard, {
      props: {
        open: true,
        scope: { sessionId: 's1' },
        step: stepOf({
          toolName: 'write_file',
          cardFacts: facts('write_file', {
            action: 'Wrote', target: 'a.go',
            result: { file: { path: 'a.go', diff: { path: 'a.go', added: 1, deleted: 1, unifiedDiff: '@@ -1 +1 @@\n-old\n+new' } } },
          }),
        }),
      },
    })
    const writtenBlock = overwritten.get('[data-testid="diff-block"]')
    expect(writtenBlock.findAll('.dr .g').map((n) => n.text())).toEqual(['1', '1'])
    expect(writtenBlock.findAll('.dr.add')).toHaveLength(1)
    expect(writtenBlock.findAll('.dr.del')).toHaveLength(1)
    expect(overwritten.text()).not.toContain('output:')

    const created = mount(ToolCallCard, {
      props: {
        open: true,
        scope: { sessionId: 's1' },
        step: stepOf({
          toolName: 'write_file',
          cardFacts: facts('write_file', {
            action: 'Created', target: 'new.go',
            result: { file: { path: 'new.go', diff: { path: 'new.go', added: 2, deleted: 0, unifiedDiff: '@@ -0,0 +1,2 @@\n+one\n+two' } } },
          }),
        }),
      },
    })
    expect(created.get('[data-testid="diff-block"]').findAll('.dr .g').map((n) => n.text())).toEqual(['1', '2'])
    expect(created.findAll('.dr.add')).toHaveLength(2)
    expect(created.findAll('.dr.del')).toHaveLength(0)
    expect(created.text()).toContain('one')
    expect(created.text()).not.toContain('output:')
  })
})

/**
 * A call parked on the reader (plan 138): the panel becomes the gate's facts,
 * the footer below holds the question and its answers, the frame takes the
 * brand's border and the fold cannot hide it. A settled refusal draws one
 * sentence plus the user's own words under the arrow.
 */
describe('ToolCallCard gates', () => {
  beforeAll(() => setLocale('zh'))
  afterEach(() => setLocale('en'))

  function gateAction(): ActionRow {
    return {
      id: 'act-rm',
      kind: 'shell',
      status: 'pending',
      payloadJson: JSON.stringify({ command: 'rm -rf build/', dangerous_rule: 'forced_rm' }),
      createdAt: 1,
      updatedAt: 1,
      permissionSuggestion: {
        permissionToolName: 'Bash',
        permissionInput: 'rm -rf build/',
        availableDecisions: ['accept', 'cancel'],
      },
    } as ActionRow
  }

  function mountGated(step: Partial<SubagentToolStep> = {}) {
    const store = usePendingActions({ sessionId: ref('s1'), version: ref(0), contextUsedPercent: ref(null) })
    store.pendingApprovals.value = [gateAction()]
    const wrapper = mount(ToolCallCard, {
      props: {
        open: false,
        step: stepOf({ toolName: 'shell',  status: 'awaiting approval', ...step }),
        pendingAction: gateAction(),
      },
      global: { provide: { [PendingActionsKey]: store } },
    })
    return wrapper
  }

  it('hangs the gate on the waiting call: facts panel, decision footer, brand frame', async () => {
    const wrapper = mountGated()
    await flushPromises()

    // The panel is the gate's facts, not a result the call never produced.
    expect(wrapper.find('[data-testid="approval-gate-fact"]').text()).toContain('强制删除文件')
    // The footer below holds the question and the engine's decisions.
    const footer = wrapper.get('[data-testid="approval-gate-shell"]')
    expect(footer.text()).toContain('要运行这条命令吗？')
    expect(footer.get('[data-testid="pending-decision-cancel"]').text()).toBe('不要运行')
    // The waiting frame is the brand's border, and the card stays open however
    // the caller left the fold.
    expect(wrapper.get('.tool-card').classes()).toContain('tool-card--waiting')
    expect(wrapper.get('[data-slot="collapsible-trigger"]').attributes('aria-expanded')).toBe('true')
    wrapper.unmount()
  })

  it('keeps the ordinary card for a call with no request parked on it', async () => {
    const wrapper = mount(ToolCallCard, {
      props: { open: true, scope: { sessionId: 's1' }, step: stepOf() },
    })
    expect(wrapper.get('.tool-card').classes()).not.toContain('tool-card--waiting')
    expect(wrapper.find('.tool-card-gate').exists()).toBe(false)
    wrapper.unmount()
  })

  it('settles a refusal as one sentence plus the user\'s words', () => {
    setLocale('zh')
    const command = mount(ToolCallCard, {
      props: {
        open: true,
        step: stepOf({ toolName: 'shell',  status: 'denied', denyFeedback: '改成移到 trash/' }),
      },
    })
    const refused = command.get('[data-testid="tool-refused"]')
    expect(refused.find('.say').text()).toBe('你拒绝了这条命令，它没有运行。')
    expect(refused.find('.said').text()).toContain('改成移到 trash/')

    const file = mount(ToolCallCard, {
      props: {
        open: true,
        step: stepOf({ toolName: 'write_file',  status: 'denied', denyFeedback: '先别新建' }),
      },
    })
    expect(file.get('[data-testid="tool-refused"] .say').text()).toBe('你拒绝了，文件没有写入。')

    const other = mount(ToolCallCard, {
      props: {
        open: true,
        step: stepOf({ toolName: 'web_search',  status: 'denied' }),
      },
    })
    expect(other.get('[data-testid="tool-refused"] .say').text()).toBe('你拒绝了这次调用，它没有执行。')
    expect(other.find('[data-testid="tool-refused"] .said').exists()).toBe(false)
  })

  it('draws a declined question as what was asked, not as a refusal', () => {
    setLocale('zh')
    const wrapper = mount(ToolCallCard, {
      props: {
        step: stepOf({
          toolName: 'user_interaction',
          status: 'denied',
          cardFacts: facts('user_interaction', {
            status: 'denied',
            action: 'User declined to answer questions',
            result: { ask: { questions: [{ header: 'Wait', question: '最多等待多久？', options: ['60 秒', '15 秒'] }] } },
          }),
          // The engine's clarify instruction for the model: never on the card.
          denyFeedback: 'The user wants to clarify these questions.',
        }),
      },
    })
    expect(wrapper.text()).toContain('用户拒绝回答提问')
    expect(wrapper.text()).toContain('最多等待多久？ (60 秒 / 15 秒)')
    expect(wrapper.text()).not.toContain('The user wants to clarify')
    expect(wrapper.find('[data-testid="tool-refused"]').exists()).toBe(false)
    // The question replay is the card's whole body, so it is drawn open.
    expect(wrapper.get('[data-slot="collapsible-trigger"]').attributes('aria-expanded')).toBe('true')
    wrapper.unmount()
  })
})

/**
 * The turn's deliveries are listed once, in the group under its last words
 * (plan 153 A7, owner 2026-10-27). A present_files call draws its card as its
 * head alone (owner 2026-12-02): the head says the delivery happened and names
 * the first file, and nothing folds under it — the group is the one account of
 * the files. What this card still owns is the kept-plan exit: the plan is the
 * deliverable, nothing ran.
 */
describe('ToolCallCard deliverables', () => {
  beforeAll(() => setLocale('zh'))
  afterEach(() => setLocale('zh'))

  it('draws a delivery as its head alone: no fold, no chevron, no body', () => {
    for (const tc of [
      { status: 'completed', action: 'Delivered', expected: '已交付' },
      { status: 'failed', action: 'Failed to deliver', error: 'out/charts.xlsx is a directory', expected: '未能交付' },
    ]) {
      const step = stepOf({
        toolName: 'present_files',
        status: tc.status,
        ...(tc.error ? { error: tc.error } : {}),
        cardFacts: facts('present_files', { status: tc.status, action: tc.action, target: 'report.pdf +1' }),
      })
      // Even with `open: true` forced, there is nothing to open.
      const wrapper = mount(ToolCallCard, { props: { step, open: true } })
      expect(wrapper.get('.tool-head').text()).toContain(tc.expected)
      expect(wrapper.get('.tool-head').text()).toContain('report.pdf +1')
      expect(wrapper.find('[data-slot="collapsible-trigger"]').exists()).toBe(false)
      expect(wrapper.find('.tool-head-chev').exists()).toBe(false)
      expect(wrapper.find('.tool-card-body').exists()).toBe(false)
      expect(wrapper.text()).not.toContain('out/report.pdf')
      expect(wrapper.text()).not.toContain('is a directory')
      wrapper.unmount()
    }
  })

  it('opens the kept-plan exit by default, and only that exit', () => {
    // No `open` prop: the card decides, as the conversation's own call site
    // hands every card `default-open="false"`.
    const kept = mount(ToolCallCard, {
      props: {
        step: stepOf({
          toolName: 'exit_plan_mode',
          status: 'completed',
          cardFacts: facts('exit_plan_mode', { action: 'Kept the plan', result: { plan: { mode: 'agent', planOnly: true } } }),
        }),
      },
    })

    // The prototype draws this card open (:4842): the facts line is the
    // answer, and a folded card leaves it outside the DOM in the browser.
    const sentence = kept.get('[data-testid="tool-kept-plan"]')
    expect(sentence.text()).toBe('已保留计划，还没有开始执行。')
    expect(kept.get('.tool-card').attributes('data-state')).toBe('open')
    kept.unmount()

    // An ordinary exit answers nothing: its card stays folded like any call's.
    const exited = mount(ToolCallCard, {
      props: {
        step: stepOf({
          toolName: 'exit_plan_mode',
          status: 'completed',
          cardFacts: facts('exit_plan_mode', { action: 'Exited plan mode' }),
        }),
      },
    })
    expect(exited.get('.tool-card').attributes('data-state')).toBe('closed')
    exited.unmount()
  })
})

/**
 * An image card on a surface that cannot reach the workspace by URL — the
 * VS Code panel. Its host loads the bytes and answers two addresses, and the
 * card draws the picture from one and hands the other to the OS opener. The
 * web's own attributes stay exactly as they were, and a click there still
 * belongs to the browser.
 */
describe('ToolCallCard images on a surface with its own portal', () => {
  beforeAll(() => setLocale('en'))
  afterEach(() => setLocale('en'))

  const imageStep = () => stepOf({
    previewKind: 'image',
    previewPath: '/proj/shot.png',
    previewWidth: 1200,
    previewHeight: 600,
  })

  function navigationWith(overrides: Partial<SurfaceNavigation> = {}): SurfaceNavigation {
    return {
      openConversation: () => {},
      openSettingsPage: () => {},
      supportsSettingsPage: () => true,
      openExternal: vi.fn(async () => ({ opened: true })),
      ...overrides,
    }
  }

  function mountWith(navigation: SurfaceNavigation, props: Record<string, unknown> = {}) {
    return mount(ToolCallCard, {
      props: { scope: { sessionId: 's1' }, step: imageStep(), ...props },
      global: { provide: { [SurfaceNavigationKey as symbol]: navigation } },
    })
  }

  /** The card folds its body away: the media block is not in the DOM until it opens. */
  async function expand(card: ReturnType<typeof mountWith>) {
    await card.get('[data-slot="collapsible-trigger"]').trigger('click')
    await flushPromises()
  }

  it('draws the picture from the address the host made and opens the file it wrote', async () => {
    const openExternal = vi.fn(async () => ({ opened: true }))
    const loadWorkspaceImage = vi.fn(async () => ({
      src: 'https://file+.vscode-resource.vscode-cdn.net/images/ab12.png',
      fileUri: 'file:///storage/images/ab12.png',
    }))
    const card = mountWith(navigationWith({ openExternal, loadWorkspaceImage }))

    // Folded, nothing is read: a long transcript costs nothing to scroll.
    expect(loadWorkspaceImage).not.toHaveBeenCalled()
    await expand(card)

    expect(loadWorkspaceImage).toHaveBeenCalledWith('/proj/shot.png', { sessionId: 's1' })
    expect(card.get('img').attributes('src')).toBe('https://file+.vscode-resource.vscode-cdn.net/images/ab12.png')
    // The link keeps the address it always had; what it does on click changed.
    expect(card.get('a').attributes('href')).toBe('/api/workspace/file/raw?path=%2Fproj%2Fshot.png&session_id=s1')
    expect(card.get('a').attributes('target')).toBe('_blank')

    const click = new MouseEvent('click', { bubbles: true, cancelable: true })
    card.get('a').element.dispatchEvent(click)
    await flushPromises()

    // The webview URL is not something an OS opens: the click is taken over and
    // the file's own address goes out instead.
    expect(click.defaultPrevented).toBe(true)
    expect(openExternal).toHaveBeenCalledWith('file:///storage/images/ab12.png')
    expect(card.find('[data-testid="tool-image-notice"]').exists()).toBe(false)
  })

  it('says the image is loading while the host has not answered, and never draws a broken picture', async () => {
    let answer: (value: { src: string; fileUri: string }) => void = () => {}
    const loadWorkspaceImage = vi.fn(() => new Promise<{ src: string; fileUri: string }>((resolve) => {
      answer = resolve
    }))
    const card = mountWith(navigationWith({ loadWorkspaceImage }))
    await expand(card)

    // The relative raw URL means nothing in a webview: drawing it would be a
    // broken picture, so the card waits and says so instead.
    expect(card.find('img').exists()).toBe(false)
    expect(card.get('[data-testid="tool-image-notice"]').text()).toBe('Loading the image…')

    answer({ src: 'https://file+.vscode-resource.vscode-cdn.net/images/ab12.png', fileUri: 'file:///storage/images/ab12.png' })
    await flushPromises()

    expect(card.get('img').attributes('src')).toBe('https://file+.vscode-resource.vscode-cdn.net/images/ab12.png')
    expect(card.find('[data-testid="tool-image-notice"]').exists()).toBe(false)
  })

  it('says an image is unavailable when the host could not produce one, and the click does nothing', async () => {
    const openExternal = vi.fn(async () => ({ opened: true }))
    // What the host answers for a picture past its ceiling or refused by the route.
    const loadWorkspaceImage = vi.fn(async () => ({ src: '', fileUri: '' }))
    const card = mountWith(navigationWith({ openExternal, loadWorkspaceImage }))
    await expand(card)

    expect(card.find('img').exists()).toBe(false)
    expect(card.get('[data-testid="tool-image-notice"]').text()).toBe('This image is unavailable')

    card.get('a').trigger('click')
    await flushPromises()
    expect(openExternal).not.toHaveBeenCalled()
  })

  it('says so when the system could not open the image', async () => {
    const openExternal = vi.fn(async () => ({ opened: false, reason: 'scheme' as const }))
    const loadWorkspaceImage = vi.fn(async () => ({
      src: 'https://file+.vscode-resource.vscode-cdn.net/images/ab12.png',
      fileUri: 'file:///storage/images/ab12.png',
    }))
    const card = mountWith(navigationWith({ openExternal, loadWorkspaceImage }))
    await expand(card)

    card.get('a').trigger('click')
    await flushPromises()

    expect(openExternal).toHaveBeenCalledWith('file:///storage/images/ab12.png')
    expect(card.get('[data-testid="tool-image-notice"]').text()).toBe('Could not open the image with a system app')
    // The picture is still there: only the opening failed.
    expect(card.find('img').exists()).toBe(true)
  })

  it('leaves the web alone: no portal, the browser opens the picture in a new tab', async () => {
    // The web page publishes no loader — its raw URL is the image.
    const openExternal = vi.fn(async () => ({ opened: true }))
    const card = mountWith(navigationWith({ openExternal }))
    await expand(card)

    const img = card.get('img')
    expect(img.attributes('src')).toBe('/api/workspace/file/raw?path=%2Fproj%2Fshot.png&session_id=s1')
    expect(card.get('a').attributes('href')).toBe(img.attributes('src'))
    expect(card.get('a').attributes('target')).toBe('_blank')

    const click = new MouseEvent('click', { bubbles: true, cancelable: true })
    card.get('a').element.dispatchEvent(click)
    await flushPromises()

    expect(click.defaultPrevented).toBe(false)
    expect(openExternal).not.toHaveBeenCalled()
    expect(card.find('[data-testid="tool-image-notice"]').exists()).toBe(false)
  })
})

/**
 * The card renders from the versioned card facts alone (plan 521E): every
 * branch draws from `cardFacts`, and a payload without a usable document
 * draws its head and no body.
 */
describe('ToolCallCard card facts', () => {
  beforeAll(() => setLocale('en'))
  afterEach(() => setLocale('en'))

  it('heads the card and names its state from the facts, in the reader’s language', () => {
    const running = mount(ToolCallCard, {
      props: {
        onLine: false,
        step: stepOf({
          toolName: 'shell',  status: 'running',
          cardFacts: { v: 1, tool: 'shell', status: 'running', action: 'Running', target: 'make' },
        }),
      },
    })
    expect(running.get('.ttl .verb').text()).toBe('Running')
    expect(running.get('.ttl .tgt').text()).toBe('make')
    expect(running.get('.tool-status').attributes('aria-label')).toBe('Running')
    running.unmount()

    const done = mount(ToolCallCard, {
      props: {
        onLine: false,
        step: stepOf({
          toolName: 'shell',  status: 'completed',
          cardFacts: { v: 1, tool: 'shell', status: 'completed', action: 'Ran', target: 'make', suffix: 'line 1', durationMs: 1500 },
        }),
      },
    })
    expect(done.get('.ttl .verb').text()).toBe('Ran')
    expect(done.get('.ttl .tgt').text()).toBe('make')
    expect(done.get('.ttl .sfx').text()).toBe('line 1')
    expect(done.get('.dur').text()).toBe('1.5s')
    expect(done.get('.tool-status').attributes('aria-label')).toBe('Done')
    done.unmount()

    setLocale('zh')
    const zh = mount(ToolCallCard, {
      props: {
        onLine: false,
        step: stepOf({
          toolName: 'shell',  status: 'completed',
          cardFacts: { v: 1, tool: 'shell', status: 'completed', action: 'Ran', target: 'make' },
        }),
      },
    })
    expect(zh.get('.ttl .verb').text()).toBe('已运行')
    expect(zh.get('.ttl .tgt').text()).toBe('make')
    zh.unmount()
  })

  it('draws a shell call’s body from the facts without the legacy shell card', () => {
    const wrapper = mount(ToolCallCard, {
      props: {
        open: true,
        scope: { sessionId: 's1' },
        step: stepOf({
          toolName: 'shell',
          output: '**shell**\n\nstdout:\n```\nlegacy body\n```',
          cardFacts: {
            v: 1, tool: 'shell', status: 'completed', action: 'Ran', target: 'go vet',
            result: {
              shell: {
                stdout: 'no issues', stderr: 'pkg/gateway/ws.go:81: too many arguments', exitCode: 1,
                stdoutOmittedBytes: 0, stderrOmittedBytes: 0, omittedBytes: 0,
                retrieveId: 0, spoolOmittedBytes: 0, files: [], notes: [],
              },
            },
          },
        }),
      },
    })
    const body = wrapper.get('.tool-card-body')
    expect(body.text()).toContain('no issues')
    expect(body.text()).toContain('too many arguments')
    expect(body.text()).not.toContain('legacy body')
    expect(body.text()).not.toContain('**shell**')
    expect(body.text()).not.toContain('output:')
    expect(wrapper.get('[data-slot="collapsible-trigger"]').text()).toContain('Exit 1')
  })

  it('draws a running shell call’s tail while its facts say it runs', () => {
    const wrapper = mount(ToolCallCard, {
      props: {
        onLine: false,
        open: true,
        step: stepOf({
          toolName: 'shell',  status: 'completed', output: '=== RUN TestA\n',
          cardFacts: { v: 1, tool: 'shell', status: 'running', action: 'Running', target: 'go test' },
        }),
      },
    })
    expect(wrapper.get('[data-testid="shell-output"]').text()).toContain('=== RUN TestA')
    expect(wrapper.get('.tool-status').attributes('aria-label')).toBe('Running')
  })

  it('draws a write or edit call’s turn diff from the facts, with line numbers and added/removed rows', () => {
    const cases = [
      { toolName: 'edit_file', action: 'Edited', diff: '@@ -1 +1 @@\n-old\n+new', lines: ['1', '1'], added: 1, deleted: 1 },
      { toolName: 'write_file', action: 'Wrote', diff: '@@ -1 +1 @@\n-old\n+new', lines: ['1', '1'], added: 1, deleted: 1 },
      { toolName: 'write_file', action: 'Created', diff: '@@ -0,0 +1,2 @@\n+one\n+two', lines: ['1', '2'], added: 2, deleted: 0 },
    ] as const
    for (const c of cases) {
      const card = mount(ToolCallCard, {
        props: {
          open: true,
          scope: { sessionId: 's1' },
          step: stepOf({
            toolName: c.toolName,
            // No legacy file_diff: the diff rows are the facts' alone.
            cardFacts: {
              v: 1, tool: c.toolName, status: 'completed', action: c.action, target: '/repo/a.go', durationMs: 1500,
              result: { file: { path: '/repo/a.go', diff: { path: 'a.go', added: c.added, deleted: c.deleted, unifiedDiff: c.diff } } },
            },
          }),
        },
      })
      const block = card.get('[data-testid="diff-block"]')
      expect(block.findAll('.dr .g').map((n) => n.text()), c.action).toEqual(c.lines)
      expect(block.findAll('.dr.add'), c.action).toHaveLength(c.added)
      expect(block.findAll('.dr.del'), c.action).toHaveLength(c.deleted)
      expect(card.text(), c.action).not.toContain('output:')
      card.unmount()
    }

    // Diagnostics facts print under the diff, with no legacy body anywhere.
    const withDiag = mount(ToolCallCard, {
      props: {
        open: true,
        scope: { sessionId: 's1' },
        step: stepOf({
          toolName: 'edit_file',
          cardFacts: facts('edit_file', {
            action: 'Edited', target: '/repo/a.go',
            result: {
              file: { path: '/repo/a.go', diff: { path: 'a.go', added: 1, deleted: 1, unifiedDiff: '@@ -1 +1 @@\n-old\n+facts' } },
              diagnostics: { new: 1, files: 1, items: [{ path: 'a.go', severity: 'error', line: 2, column: 1, message: 'wrong' }] },
            },
          }),
        }),
      },
    })
    expect(withDiag.get('[data-testid="diff-block"]').findAll('.dr .t')[1]?.text()).toContain('facts')
    expect(withDiag.text()).toContain('lsp diagnostics: 1 new in 1 file')
    expect(withDiag.text()).not.toContain('legacy')
  })

  it('settles a refusal, a failure and a canceled call from their facts', () => {
    const refused = mount(ToolCallCard, {
      props: {
        onLine: false,
        open: true,
        step: stepOf({
          toolName: 'shell',  status: 'completed',
          cardFacts: { v: 1, tool: 'shell', status: 'denied', action: 'Denied', target: 'rm -rf vendor', denyFeedback: 'use git clean instead' },
        }),
      },
    })
    expect(refused.get('[data-testid="tool-refused"]').text()).toContain('use git clean instead')
    expect(refused.get('.tool-status').attributes('aria-label')).toBe('Denied')
    refused.unmount()

    const failed = mount(ToolCallCard, {
      props: {
        onLine: false,
        open: true,
        step: stepOf({
          toolName: 'read_file',  status: 'completed', error: 'no such file',
          cardFacts: { v: 1, tool: 'read_file', status: 'failed', action: 'Failed to read', target: '/repo/gone.go', errorReason: 'execution' },
        }),
      },
    })
    expect(failed.get('.tool-status').attributes('aria-label')).toBe('Failed')
    expect(failed.text()).toContain('no such file')
    failed.unmount()

    const canceled = mount(ToolCallCard, {
      props: {
        onLine: false,
        step: stepOf({
          toolName: 'shell',  status: 'running',
          cardFacts: { v: 1, tool: 'shell', status: 'canceled', action: 'Canceled', target: 'sleep 30' },
        }),
      },
    })
    expect(canceled.get('.tool-status').attributes('aria-label')).toBe('Canceled')
    expect(canceled.get('.ttl .verb').text()).toBe('Canceled')
    expect(canceled.get('.ttl .tgt').text()).toBe('sleep 30')
  })

  it('draws the peer cards and a readable answer from the facts', () => {
    const roster = mount(ToolCallCard, {
      props: {
        open: true,
        step: stepOf({
          toolName: 'peer_list', 
          cardFacts: {
            v: 1, tool: 'peer_list', status: 'completed', action: 'Listed agents',
            result: { peers: { rows: [], peers: [{ name: 'proj-99', kind: 'terminal', status: 'idle', display: 'proj-99', mark: '99', tone: 1 }] } },
          },
        }),
      },
    })
    expect(roster.find('[data-testid="peer-roster"]').exists()).toBe(true)
    expect(roster.text()).toContain('proj-99')
    roster.unmount()

    const sent = mount(ToolCallCard, {
      props: {
        open: true,
        step: stepOf({
          toolName: 'peer_send', 
          cardFacts: {
            v: 1, tool: 'peer_send', status: 'completed',
            result: { peers: { rows: [], send: { message: 'hello', status: 'delivered', to: 'proj-ff', peerStatus: 'busy' } } },
          },
        }),
      },
    })
    expect(sent.find('[data-testid="peer-send"]').exists()).toBe(true)
    expect(sent.find('.message').text()).toBe('hello')
    sent.unmount()

    const models = mount(ToolCallCard, {
      props: {
        open: true,
        step: stepOf({
          toolName: 'list_usable_models', 
          cardFacts: {
            v: 1, tool: 'list_usable_models', status: 'completed',
            result: { peers: { rows: [], models: [{ provider: 'zhipuai', model: 'glm-5.3', efforts: ['low', 'high'], defaultEffort: 'low' }] } },
          },
        }),
      },
    })
    expect(models.find('[data-testid="usable-models"]').exists()).toBe(true)
    expect(models.text()).toContain('glm-5.3')
    models.unmount()

    const answer = mount(ToolCallCard, {
      props: {
        open: true,
        step: stepOf({
          toolName: 'process', 
          cardFacts: {
            v: 1, tool: 'process', status: 'completed', action: 'Waited for', target: 'sleep 30',
            result: { process: { rows: [{ depth: 0, label: 'Exit code', value: '0 — exited cleanly' }] } },
          },
        }),
      },
    })
    expect(answer.get('[data-testid="tool-answer-row"]').text()).toContain('Exit code')
    answer.unmount()
  })

  it('draws a settled question and a kept plan from the facts', () => {
    const ask = mount(ToolCallCard, {
      props: {
        step: stepOf({
          toolName: 'user_interaction',  status: 'completed',
          cardFacts: {
            v: 1, tool: 'user_interaction', status: 'completed', action: 'Asked user',
            result: { ask: {
              questions: [{ header: 'Mode', question: 'Which mode?' }, { header: 'Scope', question: 'Which part?' }],
              answers: [{ header: 'Mode', selections: ['Thorough'] }, { header: 'Scope', selections: ['TUI', 'gateway'] }],
            } },
          },
        }),
      },
    })
    const done = ask.get('[data-testid="ask-done"]')
    expect(done.findAll('.q').map((q) => q.text())).toEqual(['Which mode?', 'Which part?'])
    expect(done.findAll('.ans').map((a) => a.text())).toEqual(['→ Thorough', '→ TUI', '→ gateway'])
    ask.unmount()

    const plan = mount(ToolCallCard, {
      props: {
        step: stepOf({
          toolName: 'exit_plan_mode',  status: 'completed',
          cardFacts: {
            v: 1, tool: 'exit_plan_mode', status: 'completed', action: 'Kept the plan',
            result: { plan: { mode: 'agent', planOnly: true } },
          },
        }),
      },
    })
    expect(plan.find('[data-testid="tool-kept-plan"]').exists()).toBe(true)
    expect(plan.get('[data-slot="collapsible-trigger"]').attributes('aria-expanded')).toBe('true')
    plan.unmount()
  })

  it('draws a web search’s results from its facts, and its failure sentences', async () => {
    const found = mount(ToolCallCard, {
      props: {
        open: true,
        step: stepOf({
          toolName: 'web_search',
          cardFacts: facts('web_search', {
            action: 'Searched', target: 'go test flags',
            result: {
              web: {
                query: 'go test flags',
                parsed: true,
                truncated: true,
                results: [
                  { title: 'A *x*', url: 'https://a.example/q', snippet: 'first hit' },
                  { title: 'B', url: 'https://b.example', snippet: 'second', published: '2026-01-02' },
                ],
              },
            },
          }),
        }),
      },
    })
    await vi.waitFor(() => expect(found.find('[data-testid="tool-answer"]').findAll('a')).toHaveLength(2), { timeout: 2000 })
    const answer = found.get('[data-testid="tool-answer"]')
    expect(answer.find('strong').text()).toBe('2 search results')
    const links = answer.findAll('a')
    expect(links[0].attributes('href')).toBe('https://a.example/q')
    expect(links[0].text()).toBe('A *x*')
    expect(links[0].find('em').exists()).toBe(false)
    expect(answer.text()).toContain('first hit')
    expect(answer.text()).toContain('Published: 2026-01-02')
    expect(answer.text()).toContain('Some provider response data was omitted because it was too large.')
    found.unmount()

    const caseOf = async (web: Record<string, unknown>, want: string) => {
      const card = mount(ToolCallCard, {
        props: {
          open: true,
          step: stepOf({
            toolName: 'web_search',
            cardFacts: facts('web_search', { action: 'Searched', target: 'q', result: { web: web as never } }),
          }),
        },
      })
      await vi.waitFor(() => expect(card.text()).toContain(want), { timeout: 2000 })
      card.unmount()
    }
    await caseOf({ query: 'q' }, 'Web search completed, but its results could not be displayed.')
    await caseOf({ query: 'q', parsed: true, status: 429, error: 'slow down' }, 'Web search failed (HTTP 429). slow down')
    await caseOf({ query: 'q', parsed: true, error: 'upstream timeout' }, 'Web search could not be completed: upstream timeout')
    await caseOf({ query: 'q', parsed: true }, 'No search results found.')

    // A running search carries its query alone: no settled sentence under a live card.
    const running = mount(ToolCallCard, {
      props: {
        open: true,
        step: stepOf({
          toolName: 'web_search',
          status: 'running',
          cardFacts: facts('web_search', { status: 'running', action: 'Searching', result: { web: { query: 'q' } } }),
        }),
      },
    })
    expect(running.find('[data-testid="tool-answer"]').exists()).toBe(false)
    expect(running.text()).not.toContain('could not be displayed')

    // Without facts the card draws no body, whatever the payload still carries.
    const bare = mount(ToolCallCard, {
      props: { open: true, step: stepOf({ toolName: 'web_search', output: 'legacy body' }) },
    })
    expect(bare.find('[data-testid="tool-answer"]').exists()).toBe(false)
    expect(bare.find('.tool-body').exists()).toBe(false)
    expect(bare.text()).not.toContain('legacy body')
  })

  it('draws a web fetch’s page from its facts, and says when its content could not be displayed', () => {
    const page = mount(ToolCallCard, {
      props: {
        open: true,
        step: stepOf({
          toolName: 'web_fetch',
          cardFacts: facts('web_fetch', {
            action: 'Fetched', target: 'https://example.com/a',
            result: { web: { url: 'https://example.com/a', finalUrl: 'https://example.com/a', status: 200, parsed: true, text: 'hello page' } },
          }),
        }),
      },
    })
    expect(page.get('.tool-card-body').text()).toContain('hello page')
    expect(page.text()).not.toContain('could not be displayed')
    page.unmount()

    const unread = mount(ToolCallCard, {
      props: {
        open: true,
        step: stepOf({
          toolName: 'web_fetch',
          cardFacts: facts('web_fetch', { action: 'Fetched', target: 'https://example.com/a', result: { web: { url: 'https://example.com/a' } } }),
        }),
      },
    })
    expect(unread.get('.tool-card-body').text()).toContain('Web fetch completed, but its content could not be displayed.')
    unread.unmount()
  })
})
