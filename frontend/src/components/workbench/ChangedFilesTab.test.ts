import { describe, expect, it, vi, afterEach } from 'vitest'
import { mount } from '@vue/test-utils'

import ChangedFilesTab from './ChangedFilesTab.vue'
import { forebrainApi } from '@/lib/api'
import { setLocale } from '@/locales'

setLocale('zh')

async function flush() {
  await Promise.resolve()
  await Promise.resolve()
  await new Promise((resolve) => setTimeout(resolve, 0))
}

describe('ChangedFilesTab', () => {
  afterEach(() => vi.restoreAllMocks())

  it('offers compare/edit/revert on a changed file and no compare on a new one', async () => {
    vi.spyOn(forebrainApi, 'sessionFileChanges').mockResolvedValue({
      files: [
        { path: 'pkg/a.go', added: 4, removed: 2, created: false },
        { path: 'pkg/b.go', added: 9, removed: 0, created: true },
      ],
      gaps: [],
      savepointSupported: true,
    })
    const wrapper = mount(ChangedFilesTab, {
      props: { scope: { sessionId: 's1' } },
      global: { stubs: { teleport: true } },
    })
    await flush()

    const changed = wrapper.find('[data-path="pkg/a.go"]')
    expect(changed.find('[data-testid="chg-diff-pkg/a.go"]').exists()).toBe(true)
    expect(changed.find('[data-testid="chg-edit-pkg/a.go"]').exists()).toBe(true)
    expect(changed.find('[data-testid="chg-revert-pkg/a.go"]').exists()).toBe(true)
    expect(changed.text()).toContain('+4')

    const created = wrapper.find('[data-path="pkg/b.go"]')
    expect(created.find('[data-testid="chg-diff-pkg/b.go"]').exists()).toBe(false)
    expect(created.find('[data-testid="chg-edit-pkg/b.go"]').exists()).toBe(true)
    expect(created.find('[data-testid="chg-revert-pkg/b.go"]').exists()).toBe(true)
    expect(created.text()).toContain('新增')
    expect(wrapper.text()).toContain('本会话改动的文件（含 shell 命令，不含 git 忽略文件）。')
  })

  it('reloads the list when streaming ends', async () => {
    const spy = vi.spyOn(forebrainApi, 'sessionFileChanges').mockResolvedValue({ files: [], gaps: [], savepointSupported: true })
    const wrapper = mount(ChangedFilesTab, {
      props: { scope: { sessionId: 's1' }, streaming: false },
      global: { stubs: { teleport: true } },
    })
    await flush()
    expect(spy).toHaveBeenCalledTimes(1)
    await wrapper.setProps({ streaming: true })
    await flush()
    expect(spy).toHaveBeenCalledTimes(1)
    await wrapper.setProps({ streaming: false })
    await flush()
    expect(spy).toHaveBeenCalledTimes(2)
  })

  it('keeps the revert dialog open with the error when the revert fails', async () => {
    vi.spyOn(forebrainApi, 'sessionFileChanges').mockResolvedValue({
      files: [{ path: 'pkg/a.go', added: 4, removed: 2, created: false }],
      gaps: [],
      savepointSupported: true,
    })
    vi.spyOn(forebrainApi, 'sessionFileChangeRevert').mockRejectedValue(new Error('revert exploded'))
    const wrapper = mount(ChangedFilesTab, {
      props: { scope: { sessionId: 's1' } },
      global: { stubs: { teleport: true } },
    })
    await flush()
    await wrapper.find('[data-testid="chg-revert-pkg/a.go"]').trigger('click')
    await flush()
    const dialog = wrapper.findComponent({ name: 'ConfirmDialog' })
    expect(dialog.props('open')).toBe(true)
    await dialog.vm.$emit('confirm')
    await flush()
    expect(wrapper.findComponent({ name: 'ConfirmDialog' }).props('open')).toBe(true)
    expect(wrapper.findComponent({ name: 'ConfirmDialog' }).props('message')).toContain('revert exploded')
  })

  it('shows the project-relative path with the full path as title', async () => {
    vi.spyOn(forebrainApi, 'sessionFileChanges').mockResolvedValue({
      files: [{ path: '/repo/pkg/a.go', added: 1, removed: 0, created: false }],
      gaps: [],
      savepointSupported: true,
    })
    const wrapper = mount(ChangedFilesTab, {
      props: { scope: { sessionId: 's1' }, rootPath: '/repo' },
      global: { stubs: { teleport: true } },
    })
    await flush()
    const row = wrapper.find('[data-path="/repo/pkg/a.go"]')
    expect(row.exists()).toBe(true)
    expect(row.text()).toContain('pkg/a.go')
  })

  it('lists the paths a restore cannot cover', async () => {
    vi.spyOn(forebrainApi, 'sessionFileChanges').mockResolvedValue({
      files: [{ path: 'pkg/a.go', added: 1, removed: 0, created: false }],
      gaps: [{ path: '/repo/big.bin', reason: 'large_or_unreadable' }],
      savepointSupported: true,
    })
    const wrapper = mount(ChangedFilesTab, {
      props: { scope: { sessionId: 's1' } },
      global: { stubs: { teleport: true } },
    })
    await flush()
    const gaps = wrapper.find('[data-testid="changes-gaps"]')
    expect(gaps.exists()).toBe(true)
    expect(gaps.text()).toContain('/repo/big.bin')
    expect(gaps.text()).toContain('不在自动恢复范围内的文件（1）')
  })
})
