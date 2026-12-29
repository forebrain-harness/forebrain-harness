import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { defineComponent } from 'vue'

import tip from '@/directives/tip'
import { forebrainApi, type MemoryFileContent, type MemoryFileRecord } from '@/lib/api'
import { setLocale } from '@/locales'
import { InlineTeleport } from '@/test-utils/portal'
import MemoryFilesPanel from './MemoryFilesPanel.vue'

/**
 * The memory file table (plan 073): one page of rows, its boxes, the two time
 * columns that sort through their headers, and the row's two icon actions. The
 * search box, the bulk buttons and the pager are the page's, never the
 * table's.
 */
const mounted: VueWrapper[] = []

const at = 1760000000

function file(overrides: Partial<MemoryFileRecord> = {}): MemoryFileRecord {
  return {
    path: 'notes/habit.md',
    sizeBytes: 24,
    createdAt: at,
    updatedAt: at + 3600,
    core: false,
    preview: 'prefers short answers',
    ...overrides,
  }
}

// The editor is stubbed with a component that owns the two props this file
// hands over (the text and the dirty flag), so the panel's own open/save
// bookkeeping is what the editor tests see; typing a new value reports it
// dirty exactly as FileEditor's v-model and dirty emit do.
const EditorStub = defineComponent({
  name: 'FileEditor',
  props: ['path', 'modelValue', 'height'],
  emits: ['update:modelValue', 'dirty'],
  template: `<textarea data-testid="editor-text" :value="modelValue" @input="$emit('update:modelValue', $event.target.value); $emit('dirty', true)" />`,
})

function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (cause: unknown) => void
  const promise = new Promise<T>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

async function mountPanel(overrides: Record<string, unknown> = {}): Promise<VueWrapper> {
  const wrapper = mount(MemoryFilesPanel, {
    props: {
      scope: 'global',
      rows: [file({ path: 'MEMORY.md', core: true }), file()],
      loading: false,
      sort: 'updated',
      order: 'desc',
      selected: new Set<string>(),
      ...overrides,
    },
    global: { directives: { tip }, stubs: { teleport: InlineTeleport, FileEditor: EditorStub } },
  })
  mounted.push(wrapper)
  await flushPromises()
  return wrapper
}

describe('MemoryFilesPanel', () => {
  beforeAll(() => setLocale('zh'))

  beforeEach(() => {
    vi.spyOn(forebrainApi, 'memoryFileRead').mockResolvedValue({ path: 'notes/habit.md', content: 'prefers short answers\n', core: false })
  })

  afterEach(() => {
    while (mounted.length) mounted.pop()?.unmount()
    vi.restoreAllMocks()
  })

  it('draws a fixed table of the columns the design gives it, and nothing above it', async () => {
    const wrapper = await mountPanel()

    expect(wrapper.find('table.forebrain-table--fixed').exists()).toBe(true)
    expect(wrapper.findAll('thead th').map((th) => th.text())).toEqual(['', '记忆文件', '内容', '创建时间', '更新时间', '操作'])
    // The design's declared widths; the content column takes what they leave, so
    // its number is the layout's to set (150px is the table's own default when
    // there is no layout to measure, as in this DOM).
    const widths = wrapper.findAll('colgroup col').map((col) => col.attributes('style') ?? '')
    expect(widths.filter((_, index) => index !== 2)).toEqual([
      'width: 40px;',
      'width: 300px;',
      'width: 150px;',
      'width: 150px;',
      'width: 88px;',
    ])
    expect(widths[2]).toMatch(/^width: \d+px;$/)
    expect(wrapper.findAll('[data-memory-file]')).toHaveLength(2)

    // No toolbar of its own: no search box, no sort dropdown, no text button.
    expect(wrapper.find('input[type="search"]').exists()).toBe(false)
    expect(wrapper.findAll('select')).toHaveLength(0)
    expect(wrapper.findAll('button.forebrain-btn')).toHaveLength(0)
  })

  it('marks the core file and keeps its delete hole empty', async () => {
    const wrapper = await mountPanel()

    const core = wrapper.find('[data-memory-file="MEMORY.md"]')
    expect(core.find('.forebrain-badge').text()).toBe('核心')
    expect(core.findAll('.forebrain-row-action').map((button) => button.attributes('aria-label'))).toEqual(['编辑 MEMORY.md'])
    expect(core.find('.forebrain-icon-slot').exists()).toBe(true)

    const note = wrapper.find('[data-memory-file="notes/habit.md"]')
    expect(note.find('.forebrain-badge').exists()).toBe(false)
    expect(note.findAll('.forebrain-row-action').map((button) => button.attributes('aria-label'))).toEqual([
      '编辑 notes/habit.md',
      '删除 notes/habit.md',
    ])
  })

  it('formats both time columns to the minute and shows the file’s opening line', async () => {
    const wrapper = await mountPanel()

    const note = wrapper.find('[data-memory-file="notes/habit.md"]')
    const cells = note.findAll('td')
    expect(cells[2].text()).toBe('prefers short answers')
    expect(cells[3].text()).toMatch(/^\d{4}-\d{2}-\d{2} \d{2}:\d{2}$/)
    expect(cells[4].text()).toMatch(/^\d{4}-\d{2}-\d{2} \d{2}:\d{2}$/)
    expect(cells[3].classes()).toContain('forebrain-num')
    // The line is the listing's own: the table asks for no body (plan 073
    // moved the preview to the server's read-only field).
    expect(vi.mocked(forebrainApi.memoryFileRead)).not.toHaveBeenCalled()
  })

  it('shows a dash for a file the server gave no preview for', async () => {
    const wrapper = await mountPanel({ rows: [file({ path: 'empty.md', preview: '' })] })

    expect(wrapper.find('[data-memory-file="empty.md"]').findAll('td')[2].text()).toBe('—')
  })

  it('sends the clicked time column and the order it starts with, newest first', async () => {
    const wrapper = await mountPanel()

    const sortable = wrapper.findAll('th.forebrain-sortable button')
    expect(sortable.map((button) => button.text())).toEqual(['创建时间', '更新时间'])

    await sortable[0].trigger('click')
    expect(wrapper.emitted('sort')).toEqual([['created', 'desc']])

    // 更新时间 is the column in force; clicking it turns the order around.
    await sortable[1].trigger('click')
    expect(wrapper.emitted('sort')).toEqual([
      ['created', 'desc'],
      ['updated', 'asc'],
    ])
  })

  it('reports the selection the page keeps, one box or all of them', async () => {
    const wrapper = await mountPanel()

    await wrapper.find('[data-memory-file="notes/habit.md"] [role="checkbox"]').trigger('click')
    expect(wrapper.emitted('update:selected')?.[0]).toEqual([new Set(['notes/habit.md'])])

    await wrapper.find('[data-testid="memories-select-all"]').trigger('click')
    expect(wrapper.emitted('update:selected')?.[1]).toEqual([new Set(['MEMORY.md', 'notes/habit.md'])])
  })

  it('asks the page to reload after a delete, and says what it did', async () => {
    vi.spyOn(forebrainApi, 'memoryFilesDelete').mockResolvedValue({
      ok: true,
      deleted: 1,
      results: [{ path: 'notes/habit.md', ok: true }],
    })

    const wrapper = await mountPanel()
    await wrapper.find('[data-memory-file="notes/habit.md"] button[aria-label="删除 notes/habit.md"]').trigger('click')
    await flushPromises()

    expect(forebrainApi.memoryFilesDelete).toHaveBeenCalledWith('global', ['notes/habit.md'], undefined)
    expect(wrapper.emitted('notice')).toEqual([['已删除 notes/habit.md']])
    expect(wrapper.emitted('reload')).toHaveLength(1)
  })

  it('keeps the file opened last on screen when an earlier read answers late', async () => {
    const readA = deferred<MemoryFileContent>()
    const readB = deferred<MemoryFileContent>()
    vi.mocked(forebrainApi.memoryFileRead).mockImplementation((_scope, path) =>
      path === 'a.md' ? readA.promise : readB.promise,
    )
    const write = vi.spyOn(forebrainApi, 'memoryFileWrite').mockResolvedValue({ ok: true, path: '' })

    const wrapper = await mountPanel({ rows: [file({ path: 'a.md' }), file({ path: 'b.md' })] })
    await wrapper.find('[data-testid="memories-edit-a.md"]').trigger('click')
    await flushPromises()
    await wrapper.find('.forebrain-modal-close').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="memories-editor"]').exists()).toBe(false)

    await wrapper.find('[data-testid="memories-edit-b.md"]').trigger('click')
    await flushPromises()
    readB.resolve({ path: 'b.md', content: 'B body\n', core: false })
    await flushPromises()
    // The first read lands after b.md is open: it must not replace B's bytes.
    readA.resolve({ path: 'a.md', content: 'A body\n', core: false })
    await flushPromises()

    expect(wrapper.find('.forebrain-modal-title').text()).toBe('b.md')
    expect((wrapper.find('[data-testid="editor-text"]').element as HTMLTextAreaElement).value).toBe('B body\n')

    // What is saved is b.md and B's text, never the late answer's.
    await wrapper.find('[data-testid="editor-text"]').setValue('B body edited')
    await wrapper.find('[data-testid="memories-editor-save"]').trigger('click')
    await flushPromises()
    expect(write).toHaveBeenCalledWith('global', 'b.md', 'B body edited', undefined)
  })

  it('drops a late failed read instead of showing its error over the file opened after it', async () => {
    const readA = deferred<MemoryFileContent>()
    vi.mocked(forebrainApi.memoryFileRead).mockImplementation((_scope, path) =>
      path === 'a.md' ? readA.promise : Promise.resolve({ path: 'b.md', content: 'B body\n', core: false }),
    )

    const wrapper = await mountPanel({ rows: [file({ path: 'a.md' }), file({ path: 'b.md' })] })
    await wrapper.find('[data-testid="memories-edit-a.md"]').trigger('click')
    await flushPromises()
    await wrapper.find('.forebrain-modal-close').trigger('click')
    await flushPromises()
    await wrapper.find('[data-testid="memories-edit-b.md"]').trigger('click')
    await flushPromises()

    readA.reject(new Error('read timed out'))
    await flushPromises()

    expect(wrapper.find('.forebrain-modal-title').text()).toBe('b.md')
    expect((wrapper.find('[data-testid="editor-text"]').element as HTMLTextAreaElement).value).toBe('B body\n')
    expect(wrapper.find('[data-testid="memories-editor"]').text()).not.toContain('read timed out')
  })

  it('holds the editor open while a save is in flight and closes it once the save lands', async () => {
    const write = deferred<{ ok: boolean; path: string }>()
    vi.spyOn(forebrainApi, 'memoryFileWrite').mockReturnValue(write.promise)

    const wrapper = await mountPanel({ rows: [file({ path: 'a.md' }), file({ path: 'b.md' })] })
    await wrapper.find('[data-testid="memories-edit-a.md"]').trigger('click')
    await flushPromises()
    await wrapper.find('[data-testid="editor-text"]').setValue('A body edited')
    await wrapper.find('[data-testid="memories-editor-save"]').trigger('click')
    await flushPromises()

    // The save is in flight: neither the modal's close nor another row's edit moves the editor.
    await wrapper.find('.forebrain-modal-close').trigger('click')
    await flushPromises()
    await wrapper.find('[data-testid="memories-edit-b.md"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="memories-editor"]').exists()).toBe(true)
    expect(wrapper.find('.forebrain-modal-title').text()).toBe('a.md')
    expect((wrapper.find('[data-testid="editor-text"]').element as HTMLTextAreaElement).value).toBe('A body edited')
    expect(vi.mocked(forebrainApi.memoryFileRead)).toHaveBeenCalledTimes(1)
    const cancel = wrapper.findAll('[data-testid="memories-editor"] button').find((button) => button.text() === '取消')
    expect(cancel?.attributes('disabled')).toBeDefined()

    write.resolve({ ok: true, path: 'a.md' })
    await flushPromises()

    expect(wrapper.find('[data-testid="memories-editor"]').exists()).toBe(false)
    expect(wrapper.emitted('notice')).toEqual([['已保存 a.md']])
    expect(wrapper.emitted('reload')).toHaveLength(1)
  })

  it('keeps the editor open with the draft when a save fails', async () => {
    vi.spyOn(forebrainApi, 'memoryFileWrite').mockRejectedValue(new Error('disk full'))

    const wrapper = await mountPanel({ rows: [file({ path: 'a.md' })] })
    await wrapper.find('[data-testid="memories-edit-a.md"]').trigger('click')
    await flushPromises()
    await wrapper.find('[data-testid="editor-text"]').setValue('A body edited')
    await wrapper.find('[data-testid="memories-editor-save"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('.forebrain-modal-title').text()).toBe('a.md')
    expect((wrapper.find('[data-testid="editor-text"]').element as HTMLTextAreaElement).value).toBe('A body edited')
    expect(wrapper.find('[data-testid="memories-editor"]').text()).toContain('disk full')
    expect(wrapper.emitted('reload')).toBeUndefined()
  })

  it('holds the editor open while a delete is in flight and closes it once the delete lands', async () => {
    const removal = deferred<{ ok: boolean; deleted: number; results: Array<{ path: string; ok: boolean }> }>()
    vi.spyOn(forebrainApi, 'memoryFilesDelete').mockReturnValue(removal.promise)

    const wrapper = await mountPanel({ rows: [file({ path: 'a.md' }), file({ path: 'b.md' })] })
    await wrapper.find('[data-testid="memories-edit-a.md"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('.forebrain-modal-title').text()).toBe('a.md')
    await wrapper.find('[data-testid="memories-editor-delete"]').trigger('click')
    await flushPromises()

    // The delete is in flight: neither the modal's close nor another row's edit moves the editor.
    await wrapper.find('.forebrain-modal-close').trigger('click')
    await flushPromises()
    await wrapper.find('[data-testid="memories-edit-b.md"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="memories-editor"]').exists()).toBe(true)
    expect(wrapper.find('.forebrain-modal-title').text()).toBe('a.md')
    expect(vi.mocked(forebrainApi.memoryFileRead)).toHaveBeenCalledTimes(1)

    removal.resolve({ ok: true, deleted: 1, results: [{ path: 'a.md', ok: true }] })
    await flushPromises()

    expect(wrapper.find('[data-testid="memories-editor"]').exists()).toBe(false)
    expect(wrapper.emitted('notice')).toEqual([['已删除 a.md']])
    expect(wrapper.emitted('reload')).toHaveLength(1)
  })

  it('keeps the editor open with its error when a delete fails', async () => {
    vi.spyOn(forebrainApi, 'memoryFilesDelete').mockRejectedValue(new Error('delete failed'))

    const wrapper = await mountPanel({ rows: [file({ path: 'a.md' })] })
    await wrapper.find('[data-testid="memories-edit-a.md"]').trigger('click')
    await flushPromises()
    await wrapper.find('[data-testid="memories-editor-delete"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('.forebrain-modal-title').text()).toBe('a.md')
    expect(wrapper.find('[data-testid="memories-editor"]').text()).toContain('delete failed')
    expect(wrapper.emitted('reload')).toBeUndefined()
  })

  it('closes the editor and drops its pending read when the scope or project changes', async () => {
    const readA = deferred<MemoryFileContent>()
    vi.mocked(forebrainApi.memoryFileRead).mockImplementation(() => readA.promise)

    const wrapper = await mountPanel({ scope: 'project', projectId: 'prj_A', rows: [file({ path: 'a.md' })] })
    await wrapper.find('[data-testid="memories-edit-a.md"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="memories-editor"]').exists()).toBe(true)

    await wrapper.setProps({ projectId: 'prj_B' })
    await flushPromises()
    expect(wrapper.find('[data-testid="memories-editor"]').exists()).toBe(false)

    // The read for the old project lands late: it must not fill a draft for the new one.
    readA.resolve({ path: 'a.md', content: 'A body\n', core: false })
    await flushPromises()
    expect(wrapper.find('[data-testid="memories-editor"]').exists()).toBe(false)

    const readB = deferred<MemoryFileContent>()
    vi.mocked(forebrainApi.memoryFileRead).mockImplementation(() => readB.promise)
    await wrapper.find('[data-testid="memories-edit-a.md"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="memories-editor"]').exists()).toBe(true)

    await wrapper.setProps({ scope: 'global', projectId: undefined })
    await flushPromises()
    expect(wrapper.find('[data-testid="memories-editor"]').exists()).toBe(false)
    readB.resolve({ path: 'a.md', content: 'B body\n', core: false })
    await flushPromises()
    expect(wrapper.find('[data-testid="memories-editor"]').exists()).toBe(false)
  })
})
