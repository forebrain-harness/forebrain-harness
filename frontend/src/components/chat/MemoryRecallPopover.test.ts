import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { enableAutoUnmount, mount } from '@vue/test-utils'
import { nextTick } from 'vue'
// @ts-expect-error this package has no @types/node; Vitest runs the file in Node.
import { readFileSync } from 'node:fs'
// @ts-expect-error this package has no @types/node; Vitest runs the file in Node.
import { fileURLToPath } from 'node:url'

import type { CitationRecord, MemoryRecall, RecalledEntry } from '@/lib/api'
import { excerptOf } from '@/lib/memoryRecall'
import { setLocale, tIn, type I18nKey } from '@/locales'
import MemoryRecallPopover from './MemoryRecallPopover.vue'

const read = (name: string) => readFileSync(fileURLToPath(new URL(name, import.meta.url)), 'utf8')

/**
 * The read-only memory-recall popover (plan 586): the recalled set grouped by
 * how it arrived, the entries the model cited, and — for a cited entry — the
 * exact lines the citation highlighted inside what the session was shown. A
 * citation the collector could not place says so instead of inventing a
 * highlight, and the panel carries no management action of its own.
 */
describe('MemoryRecallPopover', () => {
  beforeEach(() => setLocale('en'))
  afterEach(() => setLocale('en'))
  enableAutoUnmount(afterEach)

  const summary = (): RecalledEntry => ({
    id: 'r1',
    scope: 'project',
    path: 'memory_summary.md',
    kind: 'summary',
    source: 'injected',
    firstSeen: { at: '2026-12-27T09:41:00Z', sessionId: 's1', agent: 'main' },
    tokens: 742,
    excerpt: '- Every inbound webhook handler checks the tenant-scoped dedupe table.',
    snapshot: {
      startLine: 1,
      lines: [
        { number: 1, text: '## atlas-billing' },
        { number: 2, text: '- Every inbound webhook handler checks the dedupe table.' },
        { number: 3, text: '- Retry policy: 3 attempts with exponential backoff.' },
        { number: 4, text: '- Signature failures are terminal.' },
        { number: 5, text: '- Prefer small, root-cause patches.' },
      ],
    },
  })

  const note = (): RecalledEntry => ({
    id: 'r2',
    scope: 'project',
    path: 'notes/2026-11-04T08-12-09-replay-safe-webhooks.md',
    kind: 'note',
    source: 'read',
    firstSeen: { at: '2026-12-27T09:49:00Z', sessionId: 'sub-1', agent: 'subagent' },
    tokens: 184,
    excerpt: 'Write the dedupe row in the same transaction as the ledger entry.',
  })

  const summaryCitation = (): CitationRecord => ({
    recalledId: 'r1',
    path: 'memory_summary.md',
    lineStart: 2,
    lineEnd: 3,
    note: 'Used the dedupe rule to shape the handler.',
    at: '2026-12-27T09:58:00Z',
    sessionId: 's1',
    agent: 'main',
    window: {
      startLine: 2,
      endLine: 3,
      lines: [
        { number: 2, text: '- Every inbound webhook handler checks the dedupe table.' },
        { number: 3, text: '- Retry policy: 3 attempts with exponential backoff.' },
      ],
    },
    available: true,
  })

  /** The same entry cited a second time by a subagent, at a range the
   *  collector could not place in the snapshot. */
  const lostCitation = (): CitationRecord => ({
    recalledId: 'r1',
    path: 'memory_summary.md',
    lineStart: 40,
    lineEnd: 42,
    note: 'Checked the retry budget in a later turn.',
    at: '2026-12-27T10:04:00Z',
    sessionId: 'sub-1',
    agent: 'subagent',
    available: false,
    unavailableReason: 'cited range falls outside the lines this session was shown',
  })

  const recall = (citations: CitationRecord[] = [summaryCitation()]): MemoryRecall => ({
    recalled: [summary(), note()],
    cited: citations,
    counts: { recalled: 2, cited: citations.length ? 1 : 0, citedPercent: citations.length ? 50 : 0 },
    sessions: [
      { id: 's1', role: 'main' },
      { id: 'sub-1', role: 'subagent', name: 'verification' },
    ],
  })

  function panel(data: MemoryRecall = recall(), props: Record<string, unknown> = {}) {
    return mount(MemoryRecallPopover, { props: { recall: data, ...props } })
  }

  it('groups the recalled set by how it arrived and marks what was cited', () => {
    const wrapper = panel()

    expect(wrapper.get('[data-testid="memory-recall-group-injected"]').text()).toBe('Brought in automatically')
    expect(wrapper.get('[data-testid="memory-recall-group-looked-up"]').text()).toBe('Looked up by the model')

    const rows = wrapper.findAll('[data-testid="memory-recall-entry"]')
    expect(rows).toHaveLength(2)
    // A row carries the scope tag, the short path, the kind an automatically
    // brought-in summary shows, and the cited mark — never "auto" or "looked up".
    expect(rows[0]!.text()).toContain('project')
    expect(rows[0]!.text()).toContain('memory_summary.md')
    expect(rows[0]!.text()).toContain('summary')
    expect(rows[0]!.find('[data-testid="memory-recall-entry-cited"]').text()).toBe('cited')
    // The row carries the full model-visible path, timestamp included, never elided.
    expect(rows[1]!.get('[data-testid="memory-recall-entry-path"]').text()).toBe('notes/2026-11-04T08-12-09-replay-safe-webhooks.md')
    expect(rows[1]!.text()).toContain('project')
    expect(rows[1]!.find('[data-testid="memory-recall-entry-cited"]').exists()).toBe(false)

    // The meter is the collector's own reading.
    expect(wrapper.get('[data-testid="memory-recall-meter"]').text()).toContain('1')
    expect(wrapper.get('[data-testid="memory-recall-meter"]').text()).toContain('/ 2 recalled')
    expect(wrapper.get('[data-testid="memory-recall-percent"]').text()).toBe('50% cited')
  })

  it('keeps the quiet words out: no partial, no read-only label, no subtitle, no middle dot', () => {
    const wrapper = panel()
    const text = wrapper.text()
    expect(text).not.toContain('This session')
    expect(text).not.toContain('Read only')
    expect(text).not.toMatch(/partial/i)
    expect(text).not.toContain('·')
    // The header is the title and the close icon alone.
    expect(wrapper.get('[data-testid="memory-recall-head"]').text().trim()).toBe('Memory recall')
    expect(wrapper.get('[data-testid="memory-recall-close"]').text()).toBe('')
  })

  it('opens a cited entry on its exact source window, with the lines that were shown', async () => {
    const wrapper = panel()
    await wrapper.findAll('[data-testid="memory-recall-entry"]')[0]!.trigger('click')

    const detail = wrapper.get('[data-testid="memory-recall-detail"]')
    expect(detail.get('[data-testid="memory-recall-path"]').text()).toBe('memory_summary.md')
    const meta = detail.get('[data-testid="memory-recall-meta"]').text()
    expect(meta).toContain('project')
    expect(meta).toContain('brought in')
    expect(meta).toContain('742 tokens')
    expect(meta).toContain('main')

    expect(wrapper.get('[data-testid="memory-recall-source"]').text()).toContain('Source')
    expect(wrapper.get('[data-testid="memory-recall-source-range"]').text()).toBe('lines 2-3')

    // Context comes from the snapshot the session was shown — lines 1 to 5 —
    // and only the cited range is highlighted.
    const lines = wrapper.findAll('[data-testid="memory-recall-source-line"]')
    expect(lines.map((line) => line.attributes('data-line'))).toEqual(['1', '2', '3', '4', '5'])
    expect(lines.map((line) => line.attributes('data-hit'))).toEqual(['false', 'true', 'true', 'false', 'false'])
    expect(lines[1]!.text()).toContain('- Every inbound webhook handler checks the dedupe table.')

    // One citation is headed without a count.
    expect(wrapper.get('[data-testid="memory-recall-citation"]').text()).toContain('lines 2-3')
    expect(wrapper.get('[data-testid="memory-recall-citation"]').text()).toContain('Used the dedupe rule')
  })

  it('switches between several citations by click and by arrow keys, keeping the highlight in step', async () => {
    const wrapper = panel(recall([summaryCitation(), lostCitation()]))
    await wrapper.findAll('[data-testid="memory-recall-entry"]')[0]!.trigger('click')

    expect(wrapper.text()).toContain('Cited 2×')
    const cites = wrapper.findAll('[data-testid="memory-recall-citation"]')
    expect(cites).toHaveLength(2)
    expect(cites[0]!.classes()).toContain('on')

    // The second record cannot be placed in the snapshot: no highlight, said so.
    await cites[1]!.trigger('click')
    expect(wrapper.findAll('[data-testid="memory-recall-source-line"]')).toHaveLength(0)
    expect(wrapper.get('[data-testid="memory-recall-no-location"]').text()).toBe('Location not recorded. No highlight available.')
    expect(wrapper.find('[data-testid="memory-recall-source-range"]').exists()).toBe(false)
    // The record's own range was still recorded, so the row still names it.
    expect(wrapper.get('[data-testid="memory-recall-source"]').text()).toContain('Source')
    expect(wrapper.findAll('[data-testid="memory-recall-citation"]')[1]!.text()).toContain('lines 40-42')
    expect(wrapper.findAll('[data-testid="memory-recall-citation"]')[1]!.text()).toContain('subagent (verification)')

    // The arrow keys walk the records and the highlight follows.
    await wrapper.get('[data-testid="memory-recall-popover"]').trigger('keydown', { key: 'ArrowLeft' })
    expect(wrapper.findAll('[data-testid="memory-recall-citation"]')[0]!.classes()).toContain('on')
    expect(wrapper.findAll('[data-testid="memory-recall-source-line"]')).toHaveLength(5)
    await wrapper.get('[data-testid="memory-recall-popover"]').trigger('keydown', { key: 'ArrowRight' })
    expect(wrapper.findAll('[data-testid="memory-recall-citation"]')[1]!.classes()).toContain('on')
    expect(wrapper.find('[data-testid="memory-recall-no-location"]').exists()).toBe(true)
  })

  it('shows an uncited entry as what it held, and leaves the absence of a citation as it is', async () => {
    const wrapper = panel(recall([]))
    await wrapper.findAll('[data-testid="memory-recall-entry"]')[1]!.trigger('click')

    expect(wrapper.get('[data-testid="memory-recall-excerpt"]').text()).toContain('Result')
    expect(wrapper.get('[data-testid="memory-recall-excerpt"]').text()).toContain('Write the dedupe row in the same transaction')
    expect(wrapper.get('[data-testid="memory-recall-not-cited"]').text()).toBe(
      'Not cited in this session. It may be unused — or simply not reported.',
    )
    expect(wrapper.find('[data-testid="memory-recall-source"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="memory-recall-meta"]').text()).toContain('subagent (verification)')
  })

  it('quotes every line of a multi-line Result passage and caps snapshot fallback at ten lines', async () => {
    const passage = [
      '## 规则（owner 2026-11-20 拍板）',
      '模型返回的规则正文第一行',
      '',
      'owner 原话：保留兜底续聊',
    ].join('\n')
    const data = recall([])
    data.recalled[1] = { ...data.recalled[1]!, source: 'search', excerpt: passage }
    const wrapper = panel(data)
    await wrapper.findAll('[data-testid="memory-recall-entry"]')[1]!.trigger('click')
    const block = wrapper.get('[data-testid="memory-recall-excerpt"]')
    expect(block.text()).toContain('Result')
    expect(block.text()).toContain('模型返回的规则正文第一行')
    expect(block.text()).toContain('owner 原话：保留兜底续聊')

    const fallback = excerptOf({
      ...data.recalled[1]!,
      excerpt: '',
      snapshot: {
        startLine: 1,
        lines: Array.from({ length: 15 }, (_, i) => ({ number: i + 1, text: `line ${i + 1}` })),
      },
    })
    expect(fallback).toBe(Array.from({ length: 10 }, (_, i) => `line ${i + 1}`).join('\n'))
  })

  it('goes back from an entry to the list, and carries no management action of its own', async () => {
    const wrapper = panel()
    await wrapper.findAll('[data-testid="memory-recall-entry"]')[0]!.trigger('click')
    await wrapper.get('[data-testid="memory-recall-back"]').trigger('click')
    expect(wrapper.findAll('[data-testid="memory-recall-entry"]')).toHaveLength(2)

    // Every control in the panel is a way of looking: the rows, the back and
    // citation buttons, the close icon, and the footer's links out.
    const actions = wrapper.findAll('button').map((button) => button.attributes('data-testid') ?? '')
    expect(actions.every((id) => [
      'memory-recall-entry',
      'memory-recall-close',
      'memory-recall-citation',
      'memory-recall-back',
      'memory-recall-project',
      'memory-recall-global',
      'memory-recall-manage',
    ].includes(id))).toBe(true)
    expect(wrapper.text()).not.toMatch(/edit|delete|remove|clear|toggle/i)
  })

  it('links to the memory pages on the web, and to the settings page in VS Code', async () => {
    const web = panel(recall(), { surface: 'web', projectLink: true })
    expect(web.find('[data-testid="memory-recall-project"]').text()).toBe('Project memory')
    expect(web.find('[data-testid="memory-recall-global"]').text()).toBe('Global memory')
    expect(web.find('[data-testid="memory-recall-manage"]').exists()).toBe(false)
    await web.get('[data-testid="memory-recall-project"]').trigger('click')
    await web.get('[data-testid="memory-recall-global"]').trigger('click')
    expect(web.emitted('project-memory')).toHaveLength(1)
    expect(web.emitted('global-memory')).toHaveLength(1)
    web.unmount()

    // A conversation in no project has nothing for the project link to open.
    const orphan = panel(recall(), { surface: 'web', projectLink: false })
    expect(orphan.find('[data-testid="memory-recall-project"]').exists()).toBe(false)
    expect(orphan.find('[data-testid="memory-recall-global"]').exists()).toBe(true)
    orphan.unmount()

    const code = panel(recall(), { surface: 'vscode' })
    expect(code.find('[data-testid="memory-recall-project"]').exists()).toBe(false)
    expect(code.find('[data-testid="memory-recall-global"]').exists()).toBe(false)
    const manage = code.get('[data-testid="memory-recall-manage"]')
    expect(manage.text()).toBe('Manage memory')
    await manage.trigger('click')
    expect(code.emitted('manage-memory')).toHaveLength(1)
  })

  it('closes from its own X icon', async () => {
    const wrapper = panel()
    await wrapper.get('[data-testid="memory-recall-close"]').trigger('click')
    expect(wrapper.emitted('close')).toHaveLength(1)
  })

  it('shows full paths and merged-snapshot highlights identically on web and vscode', async () => {
    const longNotePath = 'extensions/ad_hoc/notes/2026-12-26T17-59-49-cross-platform-behavior-parity-windows-macos-linux.md'
    const summaryLines = [75, 76, ...Array.from({ length: 7 }, (_, i) => 79 + i), 121].map((number) => ({
      number,
      text: `line ${number} text`,
    }))
    const windowLines = Array.from({ length: 5 }, (_, i) => ({ number: 80 + i, text: `line ${80 + i} text` }))
    const data: MemoryRecall = {
      recalled: [
        {
          ...summary(),
          snapshot: { startLine: 75, lines: summaryLines },
        },
        { ...note(), path: longNotePath },
      ],
      cited: [{
        ...summaryCitation(),
        lineStart: 80,
        lineEnd: 84,
        window: { startLine: 80, endLine: 84, lines: windowLines },
      }],
      counts: { recalled: 2, cited: 1, citedPercent: 50 },
      sessions: [{ id: 's1', role: 'main' }],
    }

    for (const surface of ['web', 'vscode'] as const) {
      const wrapper = panel(data, { surface })
      const paths = wrapper.findAll('[data-testid="memory-recall-entry-path"]')
      expect(paths[0]!.text()).toBe('memory_summary.md')
      expect(paths[1]!.text()).toBe(longNotePath)

      // The cited 80-84 lines come from the later shown window merged into the
      // snapshot; they highlight without falling back to "no location".
      await wrapper.findAll('[data-testid="memory-recall-entry"]')[0]!.trigger('click')
      expect(wrapper.find('[data-testid="memory-recall-no-location"]').exists()).toBe(false)
      const srcLines = wrapper.findAll('[data-testid="memory-recall-source-line"]')
      expect(srcLines.map((line) => Number(line.attributes('data-line')))).toEqual([79, 80, 81, 82, 83, 84, 85])
      expect(srcLines.map((line) => line.attributes('data-hit'))).toEqual(['false', 'true', 'true', 'true', 'true', 'true', 'false'])

      await wrapper.get('[data-testid="memory-recall-back"]').trigger('click')
      await wrapper.findAll('[data-testid="memory-recall-entry"]')[1]!.trigger('click')
      expect(wrapper.get('[data-testid="memory-recall-path"]').text()).toBe(longNotePath)
      wrapper.unmount()
    }

    const popover = read('./MemoryRecallPopover.vue')
    const nmRule = popover.match(/\.memrec-nm\s*\{[^}]*\}/)?.[0] ?? ''
    expect(nmRule).not.toBe('')
    expect(nmRule).not.toContain('text-overflow: ellipsis')
    expect(nmRule).not.toContain('white-space: nowrap')
    expect(nmRule).toMatch(/overflow-wrap:\s*anywhere/)
  })

  it('puts cited entries first inside each group, identically on web and vscode', async () => {
    const mk = (id: string, path: string, source: RecalledEntry['source']): RecalledEntry => ({
      id,
      scope: 'project',
      path,
      kind: 'note',
      source,
      firstSeen: { at: '2026-12-28T12:00:00Z', sessionId: 's1', agent: 'main' },
      tokens: 10,
      excerpt: `excerpt ${id}`,
    })
    // Collector order puts uncited rows ahead of cited ones inside each group,
    // with paths ordered so alphabetical sorting cannot pass for stability.
    const data: MemoryRecall = {
      recalled: [
        mk('u-b2', 'b-uncited-two.md', 'injected'),
        mk('c-b2', 'z-cited-two.md', 'injected'),
        mk('u-b1', 'a-uncited-one.md', 'injected'),
        mk('c-b1', 'm-cited-one.md', 'injected'),
        mk('u-l1', 'q-uncited-looked.md', 'read'),
        mk('c-l1', 'y-cited-looked.md', 'search'),
        mk('c-l2', 'b-cited-looked.md', 'read'),
      ],
      cited: ['c-b2', 'c-b1', 'c-l1', 'c-l2'].map((id) => ({
        recalledId: id,
        path: `${id}.md`,
        lineStart: 1,
        lineEnd: 1,
        note: `used ${id}`,
        at: '2026-12-28T12:01:00Z',
        sessionId: 's1',
        agent: 'main',
        available: false,
      })),
      counts: { recalled: 7, cited: 4, citedPercent: 57 },
      sessions: [{ id: 's1', role: 'main' }],
    }
    const originalOrder = data.recalled.map((e) => e.id)
    const wantIds = ['c-b2', 'c-b1', 'u-b2', 'u-b1', 'c-l1', 'c-l2', 'u-l1']
    const wantKinds = [
      'memory-recall-group-injected',
      'memory-recall-entry', 'memory-recall-entry', 'memory-recall-entry', 'memory-recall-entry',
      'memory-recall-group-looked-up',
      'memory-recall-entry', 'memory-recall-entry', 'memory-recall-entry',
    ]

    for (const surface of ['web', 'vscode'] as const) {
      const wrapper = panel(data, { surface })
      const blocks = wrapper.findAll('.memrec-group, .memrec-ent')
      expect(blocks.map((el) => el.attributes('data-testid'))).toEqual(wantKinds)

      const rows = wrapper.findAll('[data-testid="memory-recall-entry"]')
      expect(rows.map((r) => r.attributes('data-entry-id'))).toEqual(wantIds)

      // Opening a row by click still opens the entry that row draws.
      await rows[0]!.trigger('click')
      expect(wrapper.get('[data-testid="memory-recall-path"]').text()).toBe('z-cited-two.md')
      await wrapper.get('[data-testid="memory-recall-back"]').trigger('click')
      await wrapper.findAll('[data-testid="memory-recall-entry"]')[2]!.trigger('click')
      expect(wrapper.get('[data-testid="memory-recall-path"]').text()).toBe('b-uncited-two.md')
      wrapper.unmount()
    }
    // The caller's array order is never mutated in place.
    expect(data.recalled.map((e) => e.id)).toEqual(originalOrder)
  })

  it('is anchored above the chip: a relative wrapper and a 4px gap in the component styles', () => {
    const popover = read('./MemoryRecallPopover.vue')
    expect(popover).toMatch(/\.memrec\s*\{[^}]*position:\s*absolute/)
    expect(popover).toMatch(/\.memrec\s*\{[^}]*right:\s*0/)
    expect(popover).toMatch(/\.memrec\s*\{[^}]*bottom:\s*calc\(100%\s*\+\s*4px\)/)
    expect(popover).toMatch(/\.memrec\s*\{[^}]*width:\s*min\(420px,\s*calc\(100vw - 3rem\)\)/)
    expect(popover).toMatch(/\.memrec\s*\{[^}]*max-height:\s*min\(64vh,\s*460px\)/)
    // The header's title and close button share one centered line.
    expect(popover).toMatch(/\.memrec-head\s*\{[^}]*display:\s*flex/)
    expect(popover).toMatch(/\.memrec-head\s*\{[^}]*align-items:\s*center/)
    // The list scrolls inside the panel, not the page.
    expect(popover).toMatch(/\.memrec-body\s*\{[^}]*overflow:\s*auto/)
    // The chip's wrapper is what the panel anchors to.
    expect(read('./MemoryRecallChip.vue')).toMatch(/v-if="recall && recall\.counts\.recalled > 0"[^>]*class="relative"/)
  })

  it('speaks Chinese with the same structure', () => {
    setLocale('zh')
    const wrapper = panel()
    expect(wrapper.get('.memrec-title').text()).toBe('记忆召回')
    expect(wrapper.get('[data-testid="memory-recall-close"]').attributes('aria-label')).toBe('关闭记忆召回')
    expect(wrapper.get('[data-testid="memory-recall-group-injected"]').text()).toBe('自动带入')
    expect(wrapper.get('[data-testid="memory-recall-group-looked-up"]').text()).toBe('模型查找')
    expect(wrapper.get('[data-testid="memory-recall-entry-cited"]').text()).toBe('已引用')
    expect(wrapper.get('[data-testid="memory-recall-project"]').text()).toBe('项目记忆')
    expect(wrapper.get('[data-testid="memory-recall-global"]').text()).toBe('全局记忆')
  })

  it('carries every new key in both languages', () => {
    const keys: I18nKey[] = [
      'chat.memoryRecallChipLabel',
      'chat.memoryRecallChipTitle',
      'chat.memoryRecallChipAria',
      'chat.memoryRecallTitle',
      'chat.memoryRecallClose',
      'chat.memoryRecallCited',
      'chat.memoryRecallMeterRecalled',
      'chat.memoryRecallMeterPercent',
      'chat.memoryRecallGroupInjected',
      'chat.memoryRecallGroupLookedUp',
      'chat.memoryRecallScopeProject',
      'chat.memoryRecallScopeGlobal',
      'chat.memoryRecallBack',
      'chat.memoryRecallSource',
      'chat.memoryRecallSourceInjected',
      'chat.memoryRecallSourceLookedUp',
      'chat.memoryRecallTokens',
      'chat.memoryRecallAgentMain',
      'chat.memoryRecallAgentSubagent',
      'chat.memoryRecallAgentSubagentNamed',
      'chat.memoryRecallLine',
      'chat.memoryRecallLines',
      'chat.memoryRecallNoLocation',
      'chat.memoryRecallCitedOnce',
      'chat.memoryRecallCitedTimes',
      'chat.memoryRecallSnapshot',
      'chat.memoryRecallResult',
      'chat.memoryRecallNotCited',
      'chat.memoryRecallManage',
      'memories.scopeProject',
      'memories.scopeGlobal',
    ]
    for (const key of keys) {
      for (const locale of ['zh', 'en'] as const) {
        expect(tIn(locale, key), `${locale} ${key}`).not.toBe('')
        expect(tIn(locale, key), `${locale} ${key}`).not.toBe(key)
      }
    }
  })

  it('keeps the open entry and the chosen citation when a refresh renumbers the set', async () => {
    const wrapper = panel(recall([summaryCitation(), lostCitation()]))
    await wrapper.findAll('[data-testid="memory-recall-entry"]')[0]!.trigger('click')
    expect(wrapper.get('[data-testid="memory-recall-path"]').text()).toBe('memory_summary.md')
    await wrapper.findAll('[data-testid="memory-recall-citation"]')[1]!.trigger('click')
    expect(wrapper.findAll('[data-testid="memory-recall-citation"]')[1]!.classes()).toContain('on')

    // A refresh brings a global entry in ahead of it: every positional id
    // shifts by one and memory_summary.md's id becomes r3.
    const shifted: MemoryRecall = {
      recalled: [
        { ...note(), id: 'r1', scope: 'global', path: 'global-first.md' },
        { ...summary(), id: 'r3' },
      ],
      cited: [summaryCitation(), lostCitation()].map((record) => ({ ...record, recalledId: 'r3' })),
      counts: { recalled: 2, cited: 1, citedPercent: 50 },
      sessions: recall().sessions,
    }
    await wrapper.setProps({ recall: shifted })
    // Still memory_summary.md — not the entry the old position points at now
    // — and the second citation is still the one on show.
    expect(wrapper.get('[data-testid="memory-recall-path"]').text()).toBe('memory_summary.md')
    const cites = wrapper.findAll('[data-testid="memory-recall-citation"]')
    expect(cites).toHaveLength(2)
    expect(cites[1]!.classes()).toContain('on')
    expect(wrapper.find('[data-testid="memory-recall-no-location"]').exists()).toBe(true)

    // A reading with fewer citations keeps the selection inside the list.
    await wrapper.setProps({
      recall: { ...shifted, cited: [{ ...summaryCitation(), recalledId: 'r3' }] },
    })
    expect(wrapper.findAll('[data-testid="memory-recall-citation"]')[0]!.classes()).toContain('on')
    expect(wrapper.find('[data-testid="memory-recall-no-location"]').exists()).toBe(false)
  })

  it('falls back to the list when a refresh drops the entry on show', async () => {
    const wrapper = panel()
    await wrapper.findAll('[data-testid="memory-recall-entry"]')[0]!.trigger('click')
    expect(wrapper.find('[data-testid="memory-recall-detail"]').exists()).toBe(true)

    const dropped: MemoryRecall = {
      recalled: [note()],
      cited: [],
      counts: { recalled: 1, cited: 0, citedPercent: 0 },
      sessions: [],
    }
    await wrapper.setProps({ recall: dropped })
    expect(wrapper.find('[data-testid="memory-recall-detail"]').exists()).toBe(false)
    expect(wrapper.findAll('[data-testid="memory-recall-entry"]')).toHaveLength(1)

    // A later reading that recalls the same path does not reopen it by surprise.
    await wrapper.setProps({ recall: recall() })
    expect(wrapper.find('[data-testid="memory-recall-detail"]').exists()).toBe(false)
  })

  it('resets the list scroll on opening a file, restores it on Back, and puts the source at its head per citation', async () => {
    const second: CitationRecord = {
      ...summaryCitation(),
      lineStart: 4,
      lineEnd: 4,
      note: 'Signature failures are terminal.',
      at: '2026-12-27T10:10:00Z',
      sessionId: 'sub-1',
      agent: 'subagent',
      window: { startLine: 4, endLine: 4, lines: [{ number: 4, text: '- Signature failures are terminal.' }] },
    }
    const wrapper = panel(recall([summaryCitation(), second]))
    const body = () => wrapper.get('.memrec-body').element as HTMLElement
    const source = () => wrapper.get('.memrec-src-lines').element as HTMLElement

    // Scrolled down the list, opening a file starts at its top.
    body().scrollTop = 600
    await wrapper.findAll('[data-testid="memory-recall-entry"]')[0]!.trigger('click')
    await nextTick()
    expect(body().scrollTop).toBe(0)

    // Scrolled down the source box, the next citation starts at the head of
    // its window — by click and by arrow key alike.
    source().scrollTop = 120
    await wrapper.findAll('[data-testid="memory-recall-citation"]')[1]!.trigger('click')
    await nextTick()
    expect(source().scrollTop).toBe(0)
    source().scrollTop = 120
    await wrapper.get('[data-testid="memory-recall-popover"]').trigger('keydown', { key: 'ArrowLeft' })
    await nextTick()
    expect(source().scrollTop).toBe(0)

    // Going back returns the list to where it was left.
    body().scrollTop = 40
    await wrapper.get('[data-testid="memory-recall-back"]').trigger('click')
    await nextTick()
    expect(body().scrollTop).toBe(600)
  })

  it('names the range the citation declared in the Source head, not the part the session was shown', async () => {
    const snapshot = Array.from({ length: 15 }, (_, i) => ({ number: i + 4, text: `line ${i + 4} body` }))
    const data: MemoryRecall = {
      recalled: [{ ...summary(), snapshot: { startLine: 4, lines: snapshot } }],
      cited: [{
        ...summaryCitation(),
        lineStart: 10,
        lineEnd: 14,
        note: 'Used the dedupe rule from the wider range.',
        window: {
          startLine: 12,
          endLine: 14,
          lines: [12, 13, 14].map((number) => ({ number, text: `line ${number} body` })),
        },
      }],
      counts: { recalled: 1, cited: 1, citedPercent: 100 },
      sessions: [{ id: 's1', role: 'main' }],
    }
    const wrapper = panel(data)
    await wrapper.findAll('[data-testid="memory-recall-entry"]')[0]!.trigger('click')

    // The head and the citation card name the one range the citation declared
    // — 10 to 14 — never the 12 to 14 the snapshot intersection narrowed it to.
    expect(wrapper.get('[data-testid="memory-recall-source-range"]').text()).toBe('lines 10-14')
    expect(wrapper.get('[data-testid="memory-recall-citation"]').text()).toContain('lines 10-14')

    // The intersection still decides what draws and what highlights: the
    // window's 12 to 14 inside the snapshot rows around them.
    const lines = wrapper.findAll('[data-testid="memory-recall-source-line"]')
    expect(lines.map((line) => line.attributes('data-line'))).toEqual(['10', '11', '12', '13', '14', '15', '16'])
    expect(lines.map((line) => line.attributes('data-hit'))).toEqual(['false', 'false', 'true', 'true', 'true', 'false', 'false'])
  })
})
