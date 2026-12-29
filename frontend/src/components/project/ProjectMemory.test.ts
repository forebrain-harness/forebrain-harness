import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'

import tip from '@/directives/tip'
import { forebrainApi, type ListQuery, type MemoryFileRecord, type ProjectRecord } from '@/lib/api'
import { setLocale } from '@/locales'
import { InlineTeleport } from '@/test-utils/portal'
import ProjectMemory from './ProjectMemory.vue'

/**
 * The project space's memory tab (plan 075): the shared file table under the
 * tab's toolbar, the pager, and the tab's note — no title row, and no memory
 * scope control, which is a project setting.
 */
const mounted: VueWrapper[] = []

const at = 1760000000

function project(overrides: Partial<ProjectRecord> = {}): ProjectRecord {
  return {
    id: 'p1',
    name: 'proj',
    icon: '',
    description: '',
    instructions: '',
    root: '/tmp/proj',
    projectKey: 'proj-key',
    memoryScope: 'shared',
    resourceAccess: false,
    pinned: false,
    createdAt: 0,
    updatedAt: 0,
    trusted: true,
    ...overrides,
  }
}

function file(overrides: Partial<MemoryFileRecord> = {}): MemoryFileRecord {
  return { path: 'notes/habit.md', sizeBytes: 24, createdAt: at, updatedAt: at + 3600, core: false, ...overrides }
}

async function mountTab(overrides: Partial<ProjectRecord> = {}, projectId = 'p1'): Promise<VueWrapper> {
  const wrapper = mount(ProjectMemory, {
    props: { project: project(overrides), projectId },
    global: { directives: { tip }, stubs: { teleport: InlineTeleport } },
  })
  mounted.push(wrapper)
  await flushPromises()
  return wrapper
}

describe('ProjectMemory', () => {
  beforeAll(() => setLocale('zh'))

  beforeEach(() => {
    vi.spyOn(forebrainApi, 'memoryFilesPage').mockImplementation(async (query: ListQuery) => ({
      rows: [file({ path: 'MEMORY.md', core: true }), file()],
      total: 2,
      page: query.page,
      pageSize: query.pageSize,
    }))
    vi.spyOn(forebrainApi, 'memoryFileRead').mockResolvedValue({ path: 'notes/habit.md', content: 'prefers short answers\n', core: false })
  })

  afterEach(() => {
    while (mounted.length) mounted.pop()?.unmount()
    vi.restoreAllMocks()
  })

  it('draws the tab toolbar, the table, the pager and the note', async () => {
    const wrapper = await mountTab()

    expect(wrapper.find('h2').exists()).toBe(false)
    expect(wrapper.find('.forebrain-list-toolbar input[type="search"]').exists()).toBe(true)
    expect(wrapper.find('.forebrain-table-wrap table.forebrain-table--fixed').exists()).toBe(true)
    expect(wrapper.findAll('[data-memory-file]')).toHaveLength(2)
    expect(wrapper.find('[data-testid="table-pager"]').text()).toContain('共 2 条')
    expect(wrapper.find('p.forebrain-list-note').text()).toBe(
      '可以查看、编辑、删除过时或错误的记忆。核心文件（MEMORY.md、memory_summary.md）只能编辑或清空，不能删除。',
    )
    // The listing is the project's own scope, whatever the project's setting is.
    expect(vi.mocked(forebrainApi.memoryFilesPage).mock.calls[0][0]).toMatchObject({ scope: 'project', projectId: 'p1' })
  })

  it('picks the memory scope nowhere: it is a project setting', async () => {
    const wrapper = await mountTab()

    expect(wrapper.findAll('input[type="radio"]')).toHaveLength(0)
    expect(wrapper.text()).not.toContain('记忆作用域')
    expect(wrapper.text()).not.toContain('仅本项目')
  })

  it('says so when the project has no memory scope of its own', async () => {
    const wrapper = await mountTab({ projectKey: '' })

    expect(wrapper.text()).toContain('该项目未启用独立记忆作用域')
    expect(wrapper.find('.forebrain-table-wrap').exists()).toBe(false)
    // Nothing to create a note in: the New note entry is the scoped table's.
    expect(wrapper.find('[data-testid="project-memories-new-note"]').exists()).toBe(false)
  })

  it("creates a note at the library's stamped path in the project's scope", async () => {
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(new Date('2026-01-02T03:04:05Z'))
    try {
      vi.spyOn(forebrainApi, 'memoryFileRead').mockRejectedValue({ response: { status: 404 } })
      const write = vi.spyOn(forebrainApi, 'memoryFileWrite').mockResolvedValue({ ok: true, path: '' })

      const wrapper = await mountTab()
      await wrapper.find('[data-testid="project-memories-new-note"]').trigger('click')

      expect(wrapper.find('[data-testid="memories-new-note-dialog"]').exists()).toBe(true)
      await wrapper.get('input[type="text"]').setValue('Deploy freeze')
      await wrapper.get('textarea').setValue('Deploys stay frozen')
      await wrapper.get('[data-testid="new-note-create"]').trigger('click')
      await flushPromises()

      expect(write).toHaveBeenCalledWith('project', 'extensions/ad_hoc/notes/2026-01-02T03-04-05-deploy-freeze.md', 'Deploys stay frozen', 'p1')
      expect(wrapper.text()).toContain('已创建 extensions/ad_hoc/notes/2026-01-02T03-04-05-deploy-freeze.md')
      expect(wrapper.find('[data-testid="memories-new-note-dialog"]').exists()).toBe(false)
    } finally {
      vi.useRealTimers()
    }
  })

  it('cancels the New note dialog without writing anything', async () => {
    const write = vi.spyOn(forebrainApi, 'memoryFileWrite')
    vi.spyOn(forebrainApi, 'memoryFileRead').mockRejectedValue({ response: { status: 404 } })

    const wrapper = await mountTab()
    await wrapper.find('[data-testid="project-memories-new-note"]').trigger('click')
    await wrapper.get('input[type="text"]').setValue('Deploy freeze')
    await wrapper.get('[data-testid="new-note-cancel"]').trigger('click')
    await flushPromises()

    expect(write).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="memories-new-note-dialog"]').exists()).toBe(false)
  })

  it('keeps the draft and says why inside the dialog when the note cannot be written', async () => {
    vi.spyOn(forebrainApi, 'memoryFileRead').mockRejectedValue({ response: { status: 404 } })
    const write = vi.spyOn(forebrainApi, 'memoryFileWrite').mockRejectedValue({
      response: { data: { error: 'memory directory is not writable' } },
    })

    const wrapper = await mountTab()
    await wrapper.find('[data-testid="project-memories-new-note"]').trigger('click')
    await wrapper.get('input[type="text"]').setValue('Deploy freeze')
    await wrapper.get('textarea').setValue('Deploys stay frozen')
    await wrapper.get('[data-testid="new-note-create"]').trigger('click')
    await flushPromises()

    expect(write).toHaveBeenCalledTimes(1)
    expect(wrapper.find('[data-testid="memories-new-note-dialog"]').exists()).toBe(true)
    expect((wrapper.get('input[type="text"]').element as HTMLInputElement).value).toBe('Deploy freeze')
    expect((wrapper.get('textarea').element as HTMLTextAreaElement).value).toBe('Deploys stay frozen')
    expect(wrapper.get('[data-testid="new-note-error"]').text()).toBe('memory directory is not writable')

    // Closing the failed dialog drops its message: the next New note starts clean.
    await wrapper.get('[data-testid="new-note-cancel"]').trigger('click')
    await flushPromises()
    await wrapper.find('[data-testid="project-memories-new-note"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="new-note-error"]').exists()).toBe(false)
    expect((wrapper.get('input[type="text"]').element as HTMLInputElement).value).toBe('')
  })

  it('writes the kept draft on the retry, closes, and opens clean next time', async () => {
    vi.spyOn(forebrainApi, 'memoryFileRead').mockRejectedValue({ response: { status: 404 } })
    const write = vi
      .spyOn(forebrainApi, 'memoryFileWrite')
      .mockRejectedValueOnce({ response: { data: { error: 'memory directory is not writable' } } })
      .mockResolvedValue({ ok: true, path: '' })

    const wrapper = await mountTab()
    await wrapper.find('[data-testid="project-memories-new-note"]').trigger('click')
    await wrapper.get('input[type="text"]').setValue('Deploy freeze')
    await wrapper.get('textarea').setValue('Deploys stay frozen')
    await wrapper.get('[data-testid="new-note-create"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="new-note-error"]').exists()).toBe(true)

    await wrapper.get('[data-testid="new-note-create"]').trigger('click')
    await flushPromises()

    expect(write).toHaveBeenCalledTimes(2)
    expect(write.mock.calls[1][0]).toBe('project')
    expect(write.mock.calls[1][2]).toBe('Deploys stay frozen')
    expect(write.mock.calls[1][3]).toBe('p1')
    expect(wrapper.find('[data-testid="memories-new-note-dialog"]').exists()).toBe(false)
    expect(wrapper.text()).toContain('已创建 extensions/ad_hoc/notes/')

    await wrapper.find('[data-testid="project-memories-new-note"]').trigger('click')
    expect((wrapper.get('input[type="text"]').element as HTMLInputElement).value).toBe('')
    expect((wrapper.get('textarea').element as HTMLTextAreaElement).value).toBe('')
    expect(wrapper.find('[data-testid="new-note-error"]').exists()).toBe(false)
  })

  it('follows the route to another project instead of listing the first one under the new one', async () => {
    const page = vi.mocked(forebrainApi.memoryFilesPage).mockImplementation(async (query: ListQuery) => {
      const pid = String(query.projectId ?? '')
      if (pid === 'prj_B') {
        return { rows: [file({ path: 'notes/B-note.md', preview: 'B row' })], total: 1, page: query.page, pageSize: query.pageSize }
      }
      return { rows: [file({ path: 'notes/A-note.md', preview: 'A row' })], total: 25, page: query.page, pageSize: query.pageSize }
    })

    const wrapper = await mountTab({ id: 'prj_A', projectKey: 'proj-key-a' }, 'prj_A')
    await wrapper.find('[data-memory-file="notes/A-note.md"] [role="checkbox"]').trigger('click')
    await wrapper.find('[data-testid="pager-page-2"]').trigger('click')
    await flushPromises()
    await wrapper.find('[data-testid="project-memories-reset-all"]').trigger('click')
    await wrapper.find('[data-testid="project-memories-new-note"]').trigger('click')
    expect(wrapper.find('[data-testid="memories-new-note-dialog"]').exists()).toBe(true)
    expect(page).toHaveBeenCalledTimes(2)

    // The route moves first; the shell's row for B lands after it. The tab
    // instance is reused and both projects have a memory scope of their own.
    await wrapper.setProps({ projectId: 'prj_B' })
    await flushPromises()
    await wrapper.setProps({ project: project({ id: 'prj_B', projectKey: 'proj-key-b' }) })
    await flushPromises()

    expect(wrapper.findAll('[data-memory-file]').map((row) => row.attributes('data-memory-file'))).toEqual(['notes/B-note.md'])
    expect(page).toHaveBeenCalledTimes(3)
    expect(page.mock.calls[2][0]).toMatchObject({ scope: 'project', projectId: 'prj_B', page: 1 })
    // The old project's selection and its open dialogs do not follow the route.
    expect(wrapper.find('.forebrain-list-toolbar').text()).not.toContain('已选')
    expect(wrapper.find('[data-testid="project-memories-delete-selected"]').attributes('disabled')).toBeDefined()
    expect(wrapper.find('[data-testid="memories-new-note-dialog"]').exists()).toBe(false)
    expect(wrapper.find('.forebrain-confirm-message').exists()).toBe(false)
  })

  it('acts the bulk delete and the reset on the project the route moved to', async () => {
    vi.mocked(forebrainApi.memoryFilesPage).mockImplementation(async (query: ListQuery) => {
      const pid = String(query.projectId ?? '')
      return {
        rows: pid === 'prj_B' ? [file({ path: 'notes/B-note.md' })] : [file({ path: 'notes/A-note.md' })],
        total: 1,
        page: query.page,
        pageSize: query.pageSize,
      }
    })
    const del = vi.spyOn(forebrainApi, 'memoryFilesDelete').mockResolvedValue({
      ok: true,
      deleted: 1,
      results: [{ path: 'notes/B-note.md', ok: true }],
    })
    const reset = vi.spyOn(forebrainApi, 'resetMemories').mockResolvedValue({ ok: true, scope: 'project' })

    const wrapper = await mountTab({ id: 'prj_A', projectKey: 'proj-key-a' }, 'prj_A')
    await wrapper.find('[data-memory-file="notes/A-note.md"] [role="checkbox"]').trigger('click')
    await wrapper.setProps({ projectId: 'prj_B' })
    await flushPromises()
    await wrapper.setProps({ project: project({ id: 'prj_B', projectKey: 'proj-key-b' }) })
    await flushPromises()

    // Nothing is ticked on B yet: the tick left on A does not count here.
    expect(wrapper.find('[data-testid="project-memories-delete-selected"]').attributes('disabled')).toBeDefined()
    await wrapper.find('[data-memory-file="notes/B-note.md"] [role="checkbox"]').trigger('click')
    await wrapper.find('[data-testid="project-memories-delete-selected"]').trigger('click')
    await flushPromises()
    expect(del).toHaveBeenCalledWith('project', ['notes/B-note.md'], 'prj_B')

    await wrapper.find('[data-testid="project-memories-reset-all"]').trigger('click')
    await wrapper.find('[data-testid="confirm-ok"]').trigger('click')
    await flushPromises()
    expect(reset).toHaveBeenCalledWith({ scope: 'project', projectId: 'prj_B' })
  })

  it('asks the server once on mount and not again for a same-project prop refresh', async () => {
    const page = vi.mocked(forebrainApi.memoryFilesPage)

    const wrapper = await mountTab()
    expect(page).toHaveBeenCalledTimes(1)

    await wrapper.setProps({ projectId: 'p1' })
    await flushPromises()
    await wrapper.setProps({ project: project(), projectId: 'p1' })
    await flushPromises()

    expect(page).toHaveBeenCalledTimes(1)
  })

  it('closes the editor of the old project when the route moves to another project', async () => {
    vi.mocked(forebrainApi.memoryFilesPage).mockImplementation(async (query: ListQuery) => {
      const pid = String(query.projectId ?? '')
      return {
        rows: pid === 'prj_B' ? [file({ path: 'notes/B-note.md' })] : [file({ path: 'notes/A-note.md' })],
        total: 1,
        page: query.page,
        pageSize: query.pageSize,
      }
    })
    const read = vi.mocked(forebrainApi.memoryFileRead)

    const wrapper = await mountTab({ id: 'prj_A', projectKey: 'proj-key-a' }, 'prj_A')
    await wrapper.find('[data-testid="memories-edit-notes/A-note.md"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="memories-editor"]').exists()).toBe(true)
    expect(read).toHaveBeenCalledWith('project', 'notes/A-note.md', 'prj_A')

    await wrapper.setProps({ projectId: 'prj_B' })
    await flushPromises()
    await wrapper.setProps({ project: project({ id: 'prj_B', projectKey: 'proj-key-b' }) })
    await flushPromises()

    // The old project's editor goes away with the panel that belonged to it;
    // left open it would delete or save the old path on the new project.
    expect(wrapper.find('[data-testid="memories-editor"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="memories-editor-delete"]').exists()).toBe(false)
  })
})
