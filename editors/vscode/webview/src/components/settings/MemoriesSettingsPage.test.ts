import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { nextTick } from 'vue'

import tip from '@/directives/tip'
import { forebrainApi, type ListQuery, type MemoryFileRecord } from '@/lib/api'
import { setLocale } from '@/locales'
import { InlineTeleport } from '@/test-utils/portal'
import MemoriesSettingsPage from './MemoriesSettingsPage.vue'

/**
 * The memory library as a settings page (plan 588): scopes that never mix, a
 * library that manages only files, core files that clear but never delete, a
 * reset whose first stop is Cancel, fifty rows a page behind a Load more, and
 * a search the server answers.
 */
const mounted: VueWrapper[] = []

const at = 1760000000

function file(overrides: Partial<MemoryFileRecord> = {}): MemoryFileRecord {
  return {
    path: 'extensions/ad_hoc/notes/2026-01-01T00-00-00-habit.md',
    sizeBytes: 24,
    createdAt: at,
    updatedAt: at + 3600,
    core: false,
    preview: 'prefers short answers',
    ...overrides,
  }
}

/** 120 rows so the fifty-a-page cap has to page. */
function library(): MemoryFileRecord[] {
  return Array.from({ length: 120 }, (_, index) => file({ path: `extensions/ad_hoc/notes/2026-01-01T00-00-${String(index).padStart(2, '0')}-n.md` }))
}

function pageMock(overrides: { rows?: MemoryFileRecord[]; total?: number } = {}) {
  return vi.spyOn(forebrainApi, 'memoryFilesPage').mockImplementation(async (query: ListQuery) => {
    const all = overrides.rows ?? library()
    const start = ((query.page ?? 1) - 1) * (query.pageSize ?? 50)
    return {
      rows: all.slice(start, start + (query.pageSize ?? 50)),
      total: overrides.total ?? all.length,
      page: query.page ?? 1,
      pageSize: query.pageSize ?? 50,
    }
  })
}

async function mountPage(overrides: Record<string, unknown> = {}): Promise<VueWrapper> {
  const wrapper = mount(MemoriesSettingsPage, {
    props: { projectId: 'p1', hasProjectScope: true, ...overrides },
    attachTo: document.body,
    global: { directives: { tip }, stubs: { teleport: InlineTeleport } },
  })
  mounted.push(wrapper)
  await flushPromises()
  return wrapper
}

const wait = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms))

describe('MemoriesSettingsPage', () => {
  beforeAll(() => setLocale('zh'))

  beforeEach(() => {
    vi.spyOn(forebrainApi, 'memoryFileRead').mockRejectedValue({ response: { status: 404 } })
  })

  afterEach(() => {
    while (mounted.length) mounted.pop()?.unmount()
    document.body.innerHTML = ''
    vi.restoreAllMocks()
    vi.useRealTimers()
  })

  it('opens on the project scope: its tab selected, its rows asked for', async () => {
    const page = pageMock()
    const wrapper = await mountPage()

    expect(wrapper.get('[data-testid="memories-scope-project"]').attributes('aria-selected')).toBe('true')
    expect(wrapper.get('[data-testid="memories-scope-global"]').attributes('aria-selected')).toBe('false')
    expect(page.mock.calls[0][0]).toMatchObject({ scope: 'project', projectId: 'p1', pageSize: 50 })
    expect(wrapper.get('.group').text()).toContain('记忆文件')
    expect(wrapper.get('.group').text()).toContain('（120）')
  })

  it('switches scopes without mixing them', async () => {
    const page = pageMock({ rows: [file()], total: 1 })
    const wrapper = await mountPage()
    await wrapper.get('[data-testid="memories-scope-global"]').trigger('click')
    await flushPromises()

    expect(wrapper.get('[data-testid="memories-scope-global"]').attributes('aria-selected')).toBe('true')
    const last = page.mock.calls.at(-1)![0]
    expect(last).toMatchObject({ scope: 'global' })
    expect(last).not.toHaveProperty('projectId')
  })

  it('hides the project tab and says so when the project has no memory scope', async () => {
    const page = pageMock()
    const wrapper = await mountPage({ hasProjectScope: false })

    expect(wrapper.find('[data-testid="memories-scope-project"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="memories-no-project-scope"]').text()).toContain('该项目未启用独立记忆作用域')
    expect(page.mock.calls[0][0]).toMatchObject({ scope: 'global' })
    // And no project id ever rides along: the data stays global only.
    expect(page.mock.calls[0][0]).not.toHaveProperty('projectId')
  })

  it('pages a hundred-and-twenty-row library fifty at a time behind Load more', async () => {
    const page = pageMock()
    const wrapper = await mountPage()

    expect(wrapper.findAll('[data-testid="memories-row"]')).toHaveLength(50)
    expect(wrapper.get('.group').text()).toContain('（120）')

    await wrapper.get('[data-testid="memories-load-more"]').trigger('click')
    await flushPromises()
    expect(wrapper.findAll('[data-testid="memories-row"]')).toHaveLength(100)
    expect(page.mock.calls.at(-1)![0]).toMatchObject({ page: 2, pageSize: 50 })

    await wrapper.get('[data-testid="memories-load-more"]').trigger('click')
    await flushPromises()
    expect(wrapper.findAll('[data-testid="memories-row"]')).toHaveLength(120)
    // The end is the end: no third Load more after the total is reached.
    expect(wrapper.find('[data-testid="memories-load-more"]').exists()).toBe(false)
  })

  it('sends the search to the server instead of filtering the loaded page', async () => {
    const page = pageMock({ rows: [file({ path: 'extensions/ad_hoc/notes/2026-01-01T00-00-00-freeze.md', preview: 'deploy freeze' })], total: 1 })
    const wrapper = await mountPage()
    await wrapper.get('[data-testid="memories-search"]').setValue('freeze')
    await wait(350)
    await flushPromises()

    expect(page.mock.calls.at(-1)![0]).toMatchObject({ q: 'freeze', page: 1 })
  })

  it('opens a note in the editor, saves only once it differs, and deletes it', async () => {
    const row = file({ path: 'extensions/ad_hoc/notes/2026-01-01T00-00-00-habit.md' })
    pageMock({ rows: [row], total: 1 })
    vi.spyOn(forebrainApi, 'memoryFileRead').mockResolvedValue({ path: row.path, content: 'prefers short answers\n', core: false })
    const write = vi.spyOn(forebrainApi, 'memoryFileWrite').mockResolvedValue({ ok: true, path: row.path })
    const del = vi.spyOn(forebrainApi, 'memoryFilesDelete').mockResolvedValue({ ok: true, deleted: 1, results: [{ path: row.path, ok: true }] })
    const wrapper = await mountPage()

    await wrapper.get(`[data-testid="memories-open-${row.path}"]`).trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-testid="memories-editor"]').exists()).toBe(true)
    // Nothing modified, nothing saved.
    expect(wrapper.get('[data-testid="memories-editor-save"]').attributes('disabled')).toBeDefined()
    expect(wrapper.find('[data-testid="memories-editor-clear"]').exists()).toBe(false)
    // A note offers its own delete; the save unlocks after a real change.
    await wrapper.get('[data-testid="memories-editor-text"]').setValue('prefers shorter answers\n')
    expect(wrapper.get('[data-testid="memories-editor-save"]').attributes('disabled')).toBeUndefined()
    await wrapper.get('[data-testid="memories-editor-save"]').trigger('click')
    await flushPromises()
    expect(write).toHaveBeenCalledWith('project', row.path, 'prefers shorter answers\n', 'p1')
    expect(wrapper.get('[data-testid="memories-notice"]').text()).toContain(`已保存 ${row.path}`)

    await wrapper.get(`[data-testid="memories-open-${row.path}"]`).trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="memories-editor-delete"]').trigger('click')
    await flushPromises()
    expect(del).toHaveBeenCalledWith('project', [row.path], 'p1')
    expect(wrapper.get('[data-testid="memories-notice"]').text()).toContain(`已删除 ${row.path}`)
  })

  it('offers a core file clear content, and never a delete', async () => {
    const core = file({ path: 'MEMORY.md', core: true, preview: '' })
    pageMock({ rows: [core, file()], total: 2 })
    vi.spyOn(forebrainApi, 'memoryFileRead').mockResolvedValue({ path: 'MEMORY.md', content: '# MEMORY\n', core: true })
    const write = vi.spyOn(forebrainApi, 'memoryFileWrite').mockResolvedValue({ ok: true, path: 'MEMORY.md' })
    const del = vi.spyOn(forebrainApi, 'memoryFilesDelete')
    const wrapper = await mountPage()

    expect(wrapper.get('[data-memory-file="MEMORY.md"] [data-testid="memories-core-tag"]').text()).toBe('核心')

    await wrapper.get('[data-testid="memories-open-MEMORY.md"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-testid="memories-editor-clear"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="memories-editor-delete"]').exists()).toBe(false)
    await wrapper.get('[data-testid="memories-editor-clear"]').trigger('click')
    await flushPromises()

    expect(write).toHaveBeenCalledWith('project', 'MEMORY.md', '', 'p1')
    expect(del).not.toHaveBeenCalled()
    expect(wrapper.get('[data-testid="memories-notice"]').text()).toContain('已清空 MEMORY.md')
  })

  it("creates a note at the library's path in the scope on screen", async () => {
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(new Date('2026-01-02T03:04:05Z'))
    pageMock({ rows: [], total: 0 })
    const write = vi.spyOn(forebrainApi, 'memoryFileWrite').mockResolvedValue({ ok: true, path: '' })
    const wrapper = await mountPage()

    await wrapper.get('[data-testid="memories-new-note"]').trigger('click')
    await wrapper.get('[data-testid="new-note-title"]').setValue('Deploy freeze')
    await wrapper.get('[data-testid="new-note-content"]').setValue('Deploys stay frozen')
    await wrapper.get('[data-testid="new-note-create"]').trigger('click')
    await flushPromises()

    expect(write).toHaveBeenCalledWith(
      'project',
      'extensions/ad_hoc/notes/2026-01-02T03-04-05-deploy-freeze.md',
      'Deploys stay frozen',
      'p1',
    )
    expect(wrapper.get('[data-testid="memories-notice"]').text()).toContain(
      '已创建 extensions/ad_hoc/notes/2026-01-02T03-04-05-deploy-freeze.md',
    )
    expect(wrapper.find('[data-testid="memories-new-note-dialog"]').exists()).toBe(false)
  })

  it('resets the scope it names, and hands the focus to Cancel first', async () => {
    pageMock({ rows: [file()], total: 1 })
    const reset = vi.spyOn(forebrainApi, 'resetMemories').mockResolvedValue({ ok: true, scope: 'project' })
    const wrapper = await mountPage()

    await wrapper.get('[data-testid="memories-reset-all"]').trigger('click')
    await nextTick()
    await flushPromises()

    const dialog = wrapper.get('[data-testid="memories-reset-dialog"]')
    expect(dialog.text()).toContain('将删除本项目的全部记忆文件')
    // The hands' first Enter is the safe one.
    expect(document.activeElement).toBe(wrapper.get('[data-testid="memories-reset-cancel"]').element)

    await wrapper.get('[data-testid="memories-reset-confirm"]').trigger('click')
    await flushPromises()

    expect(reset).toHaveBeenCalledTimes(1)
    expect(reset).toHaveBeenCalledWith({ scope: 'project', projectId: 'p1' })
    expect(wrapper.get('[data-testid="memories-notice"]').text()).toContain('记忆已重置。')
  })

  it('resets the global scope only when the global tab is the one on screen', async () => {
    pageMock({ rows: [file()], total: 1 })
    const reset = vi.spyOn(forebrainApi, 'resetMemories').mockResolvedValue({ ok: true, scope: 'global' })
    const wrapper = await mountPage()

    await wrapper.get('[data-testid="memories-scope-global"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="memories-reset-all"]').trigger('click')
    await flushPromises()

    expect(wrapper.get('[data-testid="memories-reset-dialog"]').text()).toContain('将删除本主代理全部记忆文件')
    await wrapper.get('[data-testid="memories-reset-confirm"]').trigger('click')
    await flushPromises()

    expect(reset).toHaveBeenCalledWith({ scope: 'global' })
  })

  it('colors through VS Code tokens only: a bare hex never appears outside a var fallback', () => {
    const source = readFileSync(join(process.cwd(), 'src/components/settings/MemoriesSettingsPage.vue'), 'utf8')
    const withoutTokens = source.replace(/var\(--vscode-[^)]*\)/g, '')
    expect(withoutTokens).not.toMatch(/#[0-9a-fA-F]{3,8}\b/)
    // …and the settings.css classes it uses are the file's own, never the web's.
    expect(source).not.toMatch(/class="[^"]*\bfb-/)
  })
})
