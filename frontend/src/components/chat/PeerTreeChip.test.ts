import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { enableAutoUnmount, mount } from '@vue/test-utils'
import { nextTick, ref, type Ref } from 'vue'

import tip from '@/directives/tip'
import { setLocale } from '@/locales'
import { PeerDirectoryKey } from '@/composables/providePeerDirectory'
import type { PeerDirectoryView } from '@/composables/useChatStream'
import type { PeerAgentRow } from '@/lib/api'
import PeerTreeChip from './PeerTreeChip.vue'

/**
 * The footer's ⇄ N and the same-tree agents behind it: the count is the
 * directory's own roster, the panel is the peer_list card's rows, and the two
 * live and die together — an empty roster takes the chip with it. The words
 * are the ones the footer and the roster already say; this adds none.
 */
describe('PeerTreeChip', () => {
  beforeEach(() => setLocale('zh'))

  // The Esc case reads the focus the panel hands back, and jsdom only keeps a
  // focus on an element the document holds — so these mounts attach, and every
  // wrapper goes down with its test.
  enableAutoUnmount(afterEach)

  const agent = (overrides: Partial<PeerAgentRow> = {}): PeerAgentRow => ({
    name: 'forebrain-harness-ab',
    kind: 'terminal',
    status: 'busy',
    task: '修 4 个红，必须把硬编码的35和34删掉',
    mark: 'ab',
    tone: 1,
    self: false,
    ...overrides,
  })

  const directoryOf = (sameTree: PeerAgentRow[]): PeerDirectoryView => ({
    files: [], sameTree, other: [], otherTotal: 0,
  })

  function chipWith(directory: Ref<PeerDirectoryView>) {
    return mount(PeerTreeChip, {
      attachTo: document.body,
      global: {
        provide: { [PeerDirectoryKey as symbol]: directory },
        directives: { tip },
      },
    })
  }

  it('counts the same-tree roster and names itself with the crowd sentence', () => {
    const wrapper = chipWith(ref(directoryOf([
      agent(),
      agent({ name: 'forebrain-harness-5f', mark: '5f', tone: 0 }),
      agent({ name: 'forebrain-harness-dd', mark: 'dd', tone: 3 }),
    ])))

    const chip = wrapper.get('[data-testid="peer-tree-chip"]')
    expect(chip.text()).toBe('⇄ 3')
    expect(chip.attributes('aria-label')).toBe('这个目录还有 3 个代理，查看')
    expect(chip.attributes('aria-haspopup')).toBe('dialog')
    expect(chip.attributes('aria-expanded')).toBe('false')
    expect(wrapper.find('[data-testid="peer-tree-panel"]').exists()).toBe(false)
  })

  it('opens the peer_list roster: the card head, the engine rows, the same place', async () => {
    const wrapper = chipWith(ref(directoryOf([
      agent(),
      agent({ name: 'forebrain-harness-dd', status: 'waiting', task: '同时开启的三个forebrain tui端进程', mark: 'dd', tone: 3 }),
      agent({ name: 'forebrain-harness-42', status: 'idle', task: '如截图所示，composer里为什么没有显示下一步推荐？', mark: '42', tone: 2 }),
    ])))
    await wrapper.get('[data-testid="peer-tree-chip"]').trigger('click')

    const panel = wrapper.get('[data-testid="peer-tree-panel"]')
    expect(panel.attributes('role')).toBe('dialog')
    expect(panel.get('.peer-tree-head').text()).toBe('已列出代理')

    const rows = panel.findAll('[data-testid="peer-roster-row"]')
    expect(rows).toHaveLength(3)
    // The identity block, the name, the status, and where it works are the
    // card's own, unchanged: this panel only decides to draw them.
    expect(rows[0].get('.nm').text()).toBe('forebrain-harness-ab')
    expect(rows[0].find('.st').text()).toBe('工作中')
    expect(rows[0].get('.l3').text()).toBe('终端 同目录')
    expect(rows[0].find('[data-testid="peer-mark"]').text()).toBe('ab')
    expect(rows[1].find('.st').classes()).toContain('st--wait')
    expect(rows[2].find('.st').text()).toBe('空闲')
    expect(wrapper.get('[data-testid="peer-tree-chip"]').attributes('aria-expanded')).toBe('true')
  })

  it('speaks English with the same two tables the card uses', async () => {
    setLocale('en')
    const wrapper = chipWith(ref(directoryOf([
      agent(),
      agent({ name: 'forebrain-harness-5f', mark: '5f' }),
      agent({ name: 'forebrain-harness-dd', mark: 'dd' }),
    ])))
    const chip = wrapper.get('[data-testid="peer-tree-chip"]')
    expect(chip.attributes('aria-label')).toBe('3 more agents in this directory, view')

    await chip.trigger('click')
    expect(wrapper.get('[data-testid="peer-tree-panel"]').get('.peer-tree-head').text()).toBe('Listed agents')
    expect(wrapper.get('[data-testid="peer-roster-row"]').get('.st').text()).toBe('Working')
  })

  it('takes the panel with the chip when the roster empties, and comes back closed', async () => {
    const directory = ref(directoryOf([agent(), agent({ name: 'b' }), agent({ name: 'c' })]))
    const wrapper = chipWith(directory)
    await wrapper.get('[data-testid="peer-tree-chip"]').trigger('click')
    expect(wrapper.find('[data-testid="peer-tree-panel"]').exists()).toBe(true)

    directory.value = directoryOf([])
    await nextTick()
    expect(wrapper.find('[data-testid="peer-tree-chip"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="peer-tree-panel"]').exists()).toBe(false)

    directory.value = directoryOf([agent()])
    await nextTick()
    const chip = wrapper.get('[data-testid="peer-tree-chip"]')
    expect(chip.text()).toBe('⇄ 1')
    expect(chip.attributes('aria-expanded')).toBe('false')
    expect(wrapper.find('[data-testid="peer-tree-panel"]').exists()).toBe(false)
  })

  it('closes on Esc with the focus back on the chip, on a click outside, and on a second click', async () => {
    const wrapper = chipWith(ref(directoryOf([agent()])))
    const chip = wrapper.get('[data-testid="peer-tree-chip"]')

    await chip.trigger('click')
    expect(wrapper.find('[data-testid="peer-tree-panel"]').exists()).toBe(true)
    await chip.trigger('keydown', { key: 'Escape' })
    expect(wrapper.find('[data-testid="peer-tree-panel"]').exists()).toBe(false)
    expect(document.activeElement).toBe(chip.element)

    await chip.trigger('click')
    expect(wrapper.find('[data-testid="peer-tree-panel"]').exists()).toBe(true)
    document.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true }))
    await nextTick()
    expect(wrapper.find('[data-testid="peer-tree-panel"]').exists()).toBe(false)

    await chip.trigger('click')
    expect(wrapper.find('[data-testid="peer-tree-panel"]').exists()).toBe(true)
    await chip.trigger('click')
    expect(wrapper.find('[data-testid="peer-tree-panel"]').exists()).toBe(false)
  })

  it('draws nothing without a roster, and nothing outside a page directory', () => {
    const empty = chipWith(ref(directoryOf([])))
    expect(empty.find('[data-testid="peer-tree-chip"]').exists()).toBe(false)
    expect(empty.find('[data-testid="peer-tree-panel"]').exists()).toBe(false)

    const orphan = mount(PeerTreeChip, { global: { directives: { tip } } })
    expect(orphan.find('[data-testid="peer-tree-chip"]').exists()).toBe(false)
  })
})