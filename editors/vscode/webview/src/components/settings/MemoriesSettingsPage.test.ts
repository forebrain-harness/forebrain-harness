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

/**
 * The same page with the real Teleport in place: a dialog's body is portalled
 * into the document, away from the page's own `.fhs`, which is the only way to
 * see whether the dialog's markup carries the scope itself.
 */
function mountPortalled(overrides: Record<string, unknown> = {}): VueWrapper {
  const wrapper = mount(MemoriesSettingsPage, {
    props: { projectId: 'p1', hasProjectScope: true, ...overrides },
    attachTo: document.body,
    global: { directives: { tip } },
  })
  mounted.push(wrapper)
  return wrapper
}

/** An element a dialog painted into the document, wherever it landed. */
function portalled(testid: string): Element {
  const found = document.body.querySelector(`[data-testid="${testid}"]`)
  expect(found, `no [data-testid="${testid}"] in the document`).not.toBeNull()
  return found as Element
}

/** The footer row one of a dialog's buttons sits in. */
function footerOf(testid: string): Element {
  const row = portalled(testid).closest('.fh-dialog-acts')
  expect(row, `no footer row around [data-testid="${testid}"]`).not.toBeNull()
  return row as Element
}

/** The settings sheet's rules all hang off `.fhs`, and a dialog's own frame is
 *  the inline one: the page's height and background belong to the page. */
function expectScoped(node: Element, what: string): void {
  expect(node.classList.contains('fhs'), `${what} carries .fhs`).toBe(true)
  expect(node.classList.contains('inline'), `${what} carries the inline frame`).toBe(true)
}

/** Press a button that lives in the document, outside the mounted wrapper. */
async function pressPortalled(testid: string): Promise<void> {
  const button = document.body.querySelector(`[data-testid="${testid}"]`) as HTMLElement | null
  expect(button, `no [data-testid="${testid}"] to press`).not.toBeNull()
  button!.click()
  await flushPromises()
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

  it('follows the workspace target that arrives after the page mounted', async () => {
    const page = pageMock()
    const wrapper = await mountPage({ projectId: '', hasProjectScope: false })
    expect(page.mock.calls[0][0]).toMatchObject({ scope: 'global' })

    await wrapper.setProps({ projectId: 'prj_A', hasProjectScope: true })
    await flushPromises()

    expect(wrapper.get('[data-testid="memories-scope-project"]').attributes('aria-selected')).toBe('true')
    expect(wrapper.get('[data-testid="memories-scope-global"]').attributes('aria-selected')).toBe('false')
    expect(page.mock.calls.at(-1)![0]).toMatchObject({ scope: 'project', projectId: 'prj_A' })
    // One read per change: the mount's global page, then the one project page.
    expect(page).toHaveBeenCalledTimes(2)
  })

  it('moves the list, the open file and the reset to the new project when the target changes', async () => {
    const row = file({ path: 'extensions/ad_hoc/notes/2026-01-01T00-00-00-habit.md' })
    const page = pageMock({ rows: [row], total: 1 })
    vi.spyOn(forebrainApi, 'memoryFileRead').mockResolvedValue({ path: row.path, content: 'prefers short answers\n', core: false })
    const write = vi.spyOn(forebrainApi, 'memoryFileWrite').mockResolvedValue({ ok: true, path: row.path })
    const wrapper = await mountPage({ projectId: 'prj_A', hasProjectScope: true })

    await wrapper.get(`[data-testid="memories-open-${row.path}"]`).trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="memories-editor-text"]').setValue('edited in A\n')
    await wrapper.get('[data-testid="memories-editor-save"]').trigger('click')
    await flushPromises()
    expect(write).toHaveBeenCalledWith('project', row.path, 'edited in A\n', 'prj_A')
    expect(wrapper.get('[data-testid="memories-notice"]').text()).toContain(`已保存 ${row.path}`)

    // The window's project switches: an editor opened under A must not stay
    // open to be saved into B, and A's notice leaves with it.
    await wrapper.get(`[data-testid="memories-open-${row.path}"]`).trigger('click')
    await flushPromises()
    await wrapper.setProps({ projectId: 'prj_B' })
    await flushPromises()

    expect(wrapper.find('[data-testid="memories-editor"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="memories-notice"]').exists()).toBe(false)
    expect(page.mock.calls.at(-1)![0]).toMatchObject({ scope: 'project', projectId: 'prj_B' })

    // Reopened under B, the same path saves into B.
    await wrapper.get(`[data-testid="memories-open-${row.path}"]`).trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="memories-editor-text"]').setValue('edited in B\n')
    await wrapper.get('[data-testid="memories-editor-save"]').trigger('click')
    await flushPromises()
    expect(write).toHaveBeenLastCalledWith('project', row.path, 'edited in B\n', 'prj_B')

    const reset = vi.spyOn(forebrainApi, 'resetMemories').mockResolvedValue({ ok: true, scope: 'project' })
    await wrapper.get('[data-testid="memories-reset-all"]').trigger('click')
    await nextTick()
    await wrapper.get('[data-testid="memories-reset-confirm"]').trigger('click')
    await flushPromises()
    expect(reset).toHaveBeenCalledWith({ scope: 'project', projectId: 'prj_B' })
  })

  it('lets a scope picked before the target arrives outrank the arriving project tab', async () => {
    const page = pageMock()
    const wrapper = await mountPage({ projectId: '', hasProjectScope: false })
    await wrapper.get('[data-testid="memories-scope-global"]').trigger('click')
    expect(wrapper.get('[data-testid="memories-scope-global"]').attributes('aria-selected')).toBe('true')

    await wrapper.setProps({ projectId: 'prj_A', hasProjectScope: true })
    await flushPromises()

    expect(wrapper.get('[data-testid="memories-scope-global"]').attributes('aria-selected')).toBe('true')
    expect(wrapper.get('[data-testid="memories-scope-project"]').attributes('aria-selected')).toBe('false')
    const last = page.mock.calls.at(-1)![0]
    expect(last).toMatchObject({ scope: 'global' })
    expect(last).not.toHaveProperty('projectId')
    // The hand's choice left the list where it was: still the one read.
    expect(page).toHaveBeenCalledTimes(1)
  })

  it('keeps the newer file when a slower read of the last one answers late', async () => {
    type ReadAnswer = Awaited<ReturnType<typeof forebrainApi.memoryFileRead>>
    const a = file({ path: 'extensions/ad_hoc/notes/2026-01-01T00-00-01-a.md' })
    const b = file({ path: 'extensions/ad_hoc/notes/2026-01-01T00-00-02-b.md' })
    pageMock({ rows: [a, b], total: 2 })
    const answers: Record<string, (value: ReadAnswer) => void> = {}
    vi.spyOn(forebrainApi, 'memoryFileRead').mockImplementation(
      (_scope, path) => new Promise<ReadAnswer>((resolve) => { answers[path] = resolve }),
    )
    const write = vi.spyOn(forebrainApi, 'memoryFileWrite').mockResolvedValue({ ok: true, path: b.path })
    const wrapper = await mountPage()

    await wrapper.get(`[data-testid="memories-open-${a.path}"]`).trigger('click')
    await wrapper.get(`[data-testid="memories-open-${b.path}"]`).trigger('click')
    answers[b.path]!({ path: b.path, content: 'b body\n', core: false })
    await flushPromises()
    const textarea = () => wrapper.get('[data-testid="memories-editor-text"]').element as HTMLTextAreaElement
    expect(textarea().value).toBe('b body\n')

    answers[a.path]!({ path: a.path, content: 'a body\n', core: false })
    await flushPromises()
    // The late answer is dropped: B's body stays, still clean, still B's path.
    expect(textarea().value).toBe('b body\n')
    expect(wrapper.get('[data-testid="memories-editor-save"]').attributes('disabled')).toBeDefined()

    await wrapper.get('[data-testid="memories-editor-text"]').setValue('b edited\n')
    await wrapper.get('[data-testid="memories-editor-save"]').trigger('click')
    await flushPromises()
    expect(write).toHaveBeenCalledWith('project', b.path, 'b edited\n', 'p1')
  })

  it('never lets a read from a closed editor land in the next file', async () => {
    type ReadAnswer = Awaited<ReturnType<typeof forebrainApi.memoryFileRead>>
    const a = file({ path: 'extensions/ad_hoc/notes/2026-01-01T00-00-01-a.md' })
    const b = file({ path: 'extensions/ad_hoc/notes/2026-01-01T00-00-02-b.md' })
    pageMock({ rows: [a, b], total: 2 })
    const answers: Record<string, (value: ReadAnswer) => void> = {}
    vi.spyOn(forebrainApi, 'memoryFileRead').mockImplementation(
      (_scope, path) => new Promise<ReadAnswer>((resolve) => { answers[path] = resolve }),
    )
    const wrapper = await mountPage()

    await wrapper.get(`[data-testid="memories-open-${a.path}"]`).trigger('click')
    await wrapper.get('[data-testid="memories-editor-cancel"]').trigger('click')
    expect(wrapper.find('[data-testid="memories-editor"]').exists()).toBe(false)

    await wrapper.get(`[data-testid="memories-open-${b.path}"]`).trigger('click')
    answers[a.path]!({ path: a.path, content: 'a body\n', core: false })
    await flushPromises()
    // The closed file's answer must not show up under B.
    expect((wrapper.get('[data-testid="memories-editor-text"]').element as HTMLTextAreaElement).value).toBe('')

    answers[b.path]!({ path: b.path, content: 'b body\n', core: false })
    await flushPromises()
    expect((wrapper.get('[data-testid="memories-editor-text"]').element as HTMLTextAreaElement).value).toBe('b body\n')
  })

  it('closes the open file when the scope changes so nothing is saved into the other library', async () => {
    const row = file({ path: 'extensions/ad_hoc/notes/2026-01-01T00-00-00-habit.md' })
    pageMock({ rows: [row], total: 1 })
    vi.spyOn(forebrainApi, 'memoryFileRead').mockResolvedValue({ path: row.path, content: 'prefers short answers\n', core: false })
    const write = vi.spyOn(forebrainApi, 'memoryFileWrite').mockResolvedValue({ ok: true, path: row.path })
    const wrapper = await mountPage()

    await wrapper.get(`[data-testid="memories-open-${row.path}"]`).trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="memories-editor-text"]').setValue('edited in the project\n')
    await wrapper.get('[data-testid="memories-scope-global"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-testid="memories-editor"]').exists()).toBe(false)
    expect(write).not.toHaveBeenCalled()
  })

  it('keeps writing the file to the library it was opened from when the target moves mid-save', async () => {
    const row = file({ path: 'extensions/ad_hoc/notes/2026-01-01T00-00-00-habit.md' })
    pageMock({ rows: [row], total: 1 })
    vi.spyOn(forebrainApi, 'memoryFileRead').mockResolvedValue({ path: row.path, content: 'prefers short answers\n', core: false })
    let failSave: (cause: Error) => void = () => {}
    const write = vi.spyOn(forebrainApi, 'memoryFileWrite')
      .mockImplementationOnce(() => new Promise<{ ok: boolean; path: string }>((_resolve, reject) => { failSave = reject }))
      .mockResolvedValueOnce({ ok: true, path: row.path })
    const wrapper = await mountPage({ projectId: 'prj_A', hasProjectScope: true })

    await wrapper.get(`[data-testid="memories-open-${row.path}"]`).trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="memories-editor-text"]').setValue('edited in A\n')
    await wrapper.get('[data-testid="memories-editor-save"]').trigger('click')
    expect(write).toHaveBeenCalledWith('project', row.path, 'edited in A\n', 'prj_A')

    // The window's target moves while the save is in flight, and the save
    // fails: the file on screen is still A's, so its retry stays in A.
    await wrapper.setProps({ projectId: 'prj_B' })
    await flushPromises()
    expect(wrapper.find('[data-testid="memories-editor"]').exists()).toBe(true)
    failSave(new Error('HTTP 503'))
    await flushPromises()
    expect(wrapper.get('[data-testid="memories-editor-error"]').text()).toContain('HTTP 503')

    await wrapper.get('[data-testid="memories-editor-save"]').trigger('click')
    await flushPromises()
    expect(write).toHaveBeenCalledTimes(2)
    expect(write).toHaveBeenLastCalledWith('project', row.path, 'edited in A\n', 'prj_A')
  })

  it('shows a failed reset inside the dialog and keeps it open until a retry succeeds', async () => {
    pageMock({ rows: [file()], total: 1 })
    const reset = vi.spyOn(forebrainApi, 'resetMemories')
      .mockRejectedValueOnce(new Error('HTTP 503'))
      .mockResolvedValueOnce({ ok: true, scope: 'project' })
    const wrapper = await mountPage()

    await wrapper.get('[data-testid="memories-reset-all"]').trigger('click')
    await nextTick()
    await wrapper.get('[data-testid="memories-reset-confirm"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-testid="memories-reset-dialog"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="memories-reset-dialog"] [data-testid="memories-reset-error"]').text()).toContain('HTTP 503')
    // The page's own error line stays out of it: this failure belongs to the dialog.
    expect(wrapper.find('[data-testid="memories-page-error"]').exists()).toBe(false)

    // Closing and reopening starts clean.
    await wrapper.get('[data-testid="memories-reset-cancel"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="memories-reset-dialog"]').exists()).toBe(false)
    await wrapper.get('[data-testid="memories-reset-all"]').trigger('click')
    await nextTick()
    expect(wrapper.find('[data-testid="memories-reset-error"]').exists()).toBe(false)

    await wrapper.get('[data-testid="memories-reset-confirm"]').trigger('click')
    await flushPromises()
    expect(reset).toHaveBeenCalledTimes(2)
    expect(wrapper.find('[data-testid="memories-reset-dialog"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="memories-notice"]').text()).toContain('记忆已重置。')
  })

  it('deletes a note in the library it was opened from when the target moves before the retry', async () => {
    const row = file({ path: 'extensions/ad_hoc/notes/2026-01-01T00-00-00-habit.md' })
    pageMock({ rows: [row], total: 1 })
    vi.spyOn(forebrainApi, 'memoryFileRead').mockResolvedValue({ path: row.path, content: 'prefers short answers\n', core: false })
    let failSave: (cause: Error) => void = () => {}
    vi.spyOn(forebrainApi, 'memoryFileWrite').mockImplementationOnce(
      () => new Promise<{ ok: boolean; path: string }>((_resolve, reject) => { failSave = reject }),
    )
    const del = vi.spyOn(forebrainApi, 'memoryFilesDelete').mockResolvedValue({ ok: true, deleted: 1, results: [{ path: row.path, ok: true }] })
    const wrapper = await mountPage({ projectId: 'prj_A', hasProjectScope: true })

    await wrapper.get(`[data-testid="memories-open-${row.path}"]`).trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="memories-editor-text"]').setValue('edited in A\n')
    await wrapper.get('[data-testid="memories-editor-save"]').trigger('click')

    // The window's target moves while the save is in flight and the save
    // fails: the note on screen is still A's, so its delete stays in A.
    await wrapper.setProps({ projectId: 'prj_B' })
    await flushPromises()
    failSave(new Error('HTTP 503'))
    await flushPromises()
    expect(wrapper.get('[data-testid="memories-editor-error"]').text()).toContain('HTTP 503')

    await wrapper.get('[data-testid="memories-editor-delete"]').trigger('click')
    await flushPromises()
    expect(del).toHaveBeenCalledWith('project', [row.path], 'prj_A')
  })

  it('empties a core file in the library it was opened from when the target moves before the retry', async () => {
    const core = file({ path: 'MEMORY.md', core: true, preview: '' })
    pageMock({ rows: [core], total: 1 })
    vi.spyOn(forebrainApi, 'memoryFileRead').mockResolvedValue({ path: 'MEMORY.md', content: '# MEMORY\n', core: true })
    let failSave: (cause: Error) => void = () => {}
    const write = vi.spyOn(forebrainApi, 'memoryFileWrite')
      .mockImplementationOnce(() => new Promise<{ ok: boolean; path: string }>((_resolve, reject) => { failSave = reject }))
      .mockResolvedValueOnce({ ok: true, path: 'MEMORY.md' })
    const wrapper = await mountPage({ projectId: 'prj_A', hasProjectScope: true })

    await wrapper.get('[data-testid="memories-open-MEMORY.md"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="memories-editor-text"]').setValue('# MEMORY\nchanged\n')
    await wrapper.get('[data-testid="memories-editor-save"]').trigger('click')

    // Same target move and failed save: the core file is still A's, so
    // emptying it stays in A.
    await wrapper.setProps({ projectId: 'prj_B' })
    await flushPromises()
    failSave(new Error('HTTP 503'))
    await flushPromises()
    expect(wrapper.get('[data-testid="memories-editor-error"]').text()).toContain('HTTP 503')

    await wrapper.get('[data-testid="memories-editor-clear"]').trigger('click')
    await flushPromises()
    expect(write).toHaveBeenCalledTimes(2)
    expect(write).toHaveBeenLastCalledWith('project', 'MEMORY.md', '', 'prj_A')
  })

  it('scopes what a portalled dialog paints, inline, because the page scope never reaches it', async () => {
    const core = file({ path: 'MEMORY.md', core: true, preview: '' })
    pageMock({ rows: [core], total: 1 })
    vi.spyOn(forebrainApi, 'memoryFileRead').mockResolvedValue({ path: 'MEMORY.md', content: '# MEMORY\n', core: true })
    const wrapper = mountPortalled()
    await flushPromises()

    // The editor: the title that names the path, the body that draws the
    // textarea and the footer row that draws the buttons are all portalled out
    // of the page, so each one carries the scope itself. Without it the
    // textarea is a bare box, the title loses its monospace, the buttons are
    // the browser's own and the footer row loses its flex right alignment.
    await wrapper.get('[data-testid="memories-open-MEMORY.md"]').trigger('click')
    await flushPromises()
    // This is what makes the rest of the case mean anything: the dialog really
    // is in the document, away from the page's own `.fhs`. Put the Teleport
    // stub back and the page root would answer the scopes below for a dialog
    // that paints unstyled in the app.
    expect(portalled('memories-editor').parentElement?.closest('.fhs'), 'the dialog leaves the page scope').toBeNull()
    expectScoped(portalled('memories-editor'), 'the editor body')
    expectScoped(footerOf('memories-editor-clear'), 'the editor footer')
    // The title slot's path is painted by the same sheet, and the sheet's
    // monospace rule hangs off a `.fhs` ancestor: the span has to sit inside
    // the scope, not merely be named `mono`.
    const titlePath = document.querySelector('.forebrain-modal-title .mono')
    expect(titlePath, 'the editor title names the path').not.toBeNull()
    expect(titlePath?.closest('.fhs'), 'the dialog title sits inside the page scope').not.toBeNull()
    expect(titlePath?.matches('.fhs .mono'), 'the title path keeps the sheet monospace').toBe(true)
    await pressPortalled('memories-editor-cancel')

    // The New note dialog is the same shell.
    await wrapper.get('[data-testid="memories-new-note"]').trigger('click')
    await flushPromises()
    expectScoped(portalled('memories-new-note-dialog'), 'the new note body')
    expectScoped(footerOf('new-note-cancel'), 'the new note footer')
    await pressPortalled('new-note-cancel')

    // And so is the reset dialog.
    await wrapper.get('[data-testid="memories-reset-all"]').trigger('click')
    await flushPromises()
    expectScoped(portalled('memories-reset-dialog'), 'the reset body')
    expectScoped(footerOf('memories-reset-cancel'), 'the reset footer')
    await pressPortalled('memories-reset-cancel')
  })

  it("draws a row's time and size as two parts, with no punctuation of its own, in either language", async () => {
    pageMock({ rows: [file()], total: 1 })
    const wrapper = await mountPage()
    const meta = () => wrapper.get('[data-testid="memories-row"] .mrow-meta')
    const parts = () => meta().findAll('.mrow-sub').map((part) => part.text())

    setLocale('zh')
    await nextTick()
    expect(wrapper.find('[data-testid="memories-row"] .mrow-meta').exists(), 'one meta line per row').toBe(true)
    expect(parts()).toHaveLength(2)
    expect(parts()[0]).toMatch(/^更新于 \d{4}-\d{2}-\d{2} \d{2}:\d{2}$/)
    expect(parts()[1]).toBe('24 B')
    // The gap between the two is the layout's: no language's punctuation is
    // written into the template, so the English page never reads a 「，」.
    expect(meta().text()).not.toMatch(/[，,、；;]/)

    try {
      setLocale('en')
      await nextTick()
      expect(parts()).toHaveLength(2)
      expect(parts()[0]).toMatch(/^Updated \d{4}-\d{2}-\d{2} \d{2}:\d{2}$/)
      expect(parts()[1]).toBe('24 B')
      expect(meta().text()).not.toMatch(/[，,、；;]/)
    } finally {
      setLocale('zh')
    }
  })
})
