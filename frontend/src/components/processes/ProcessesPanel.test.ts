import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'

import ProcessesPanel from './ProcessesPanel.vue'
import tip from '@/directives/tip'
import { forebrainApi, type ProcessLogRecord, type ProcessRecord } from '@/lib/api'
import { setLocale } from '@/locales'
import { InlineTeleport } from '@/test-utils/portal'

/**
 * The shared processes panel (plan 520): only running processes, searched by
 * command or session and stably ordered; a stop asks first and removes the row
 * only when the engine answers running:false; a 409 marks the row stopping; a
 * failed stop or refresh keeps the rows on screen; polling stops while the page
 * is hidden and refreshes at once when it returns; requests never overlap and
 * nothing runs after unmount.
 */

const mounted: VueWrapper[] = []

function proc(overrides: Partial<ProcessRecord> = {}): ProcessRecord {
  return {
    id: 1,
    pid: 4242,
    command: 'npm run dev',
    workDir: '/work/app',
    session: 'sess-a',
    log: '/state/process/1.log',
    running: true,
    startedMs: 1_700_000_000_000,
    exitCode: 0,
    exitSignal: 0,
    logBytes: 2048,
    ...overrides,
  }
}

function logView(overrides: Partial<ProcessLogRecord> = {}): ProcessLogRecord {
  return {
    id: 1,
    command: 'npm run dev',
    session: 'sess-a',
    log: '/state/process/1.log',
    running: true,
    bytes: 4096,
    tail: 'ready on http://localhost:5173',
    lines: 1,
    truncated: false,
    ...overrides,
  }
}

async function mountPanel(): Promise<VueWrapper> {
  const wrapper = mount(ProcessesPanel, {
    attachTo: document.body,
    global: { directives: { tip }, stubs: { teleport: InlineTeleport } },
  })
  mounted.push(wrapper)
  await flushPromises()
  return wrapper
}

function rowIds(wrapper: VueWrapper): string[] {
  return wrapper.findAll('[data-testid^="process-row-"]').map((row) => row.attributes('data-testid') ?? '')
}

function setHidden(hidden: boolean): void {
  Object.defineProperty(document, 'hidden', { configurable: true, get: () => hidden })
  document.dispatchEvent(new Event('visibilitychange'))
}

describe('ProcessesPanel', () => {
  beforeAll(() => setLocale('zh'))

  beforeEach(() => {
    Object.defineProperty(document, 'hidden', { configurable: true, get: () => false })
  })

  afterEach(() => {
    while (mounted.length) mounted.pop()?.unmount()
    vi.useRealTimers()
    vi.restoreAllMocks()
    document.body.innerHTML = ''
  })

  it('lists only running processes, ordered by start time, searchable by command and session', async () => {
    vi.spyOn(forebrainApi, 'processesList').mockResolvedValue([
      proc({ id: 2, command: 'go run ./cmd/api', session: 'sess-b', startedMs: 2000 }),
      proc({ id: 1, command: 'npm run dev', session: 'sess-a', startedMs: 1000 }),
      proc({ id: 3, command: 'sleep 30', session: 'sess-c', startedMs: 1500, running: false }),
    ])

    const wrapper = await mountPanel()
    expect(rowIds(wrapper)).toEqual(['process-row-1', 'process-row-2'])
    expect(wrapper.find('[data-testid="processes-count"]').text()).toContain('2')
    expect(wrapper.find('[data-testid="processes-empty"]').exists()).toBe(false)

    await wrapper.find('[data-testid="processes-search"]').setValue('api')
    expect(rowIds(wrapper)).toEqual(['process-row-2'])

    await wrapper.find('[data-testid="processes-search"]').setValue('SESS-A')
    expect(rowIds(wrapper)).toEqual(['process-row-1'])

    await wrapper.find('[data-testid="processes-search"]').setValue('nothing-matches')
    expect(rowIds(wrapper)).toEqual([])
    expect(wrapper.find('[data-testid="processes-empty"]').text()).toContain('没有匹配的进程')
  })

  it('shows the empty state when nothing is running', async () => {
    vi.spyOn(forebrainApi, 'processesList').mockResolvedValue([])
    const wrapper = await mountPanel()
    expect(wrapper.find('[data-testid="processes-empty"]').text()).toContain('没有正在运行的后台进程')
    setLocale('en')
    await flushPromises()
    expect(wrapper.find('[data-testid="processes-empty"]').text()).toContain('No background processes running')
    setLocale('zh')
  })

  it('names the scope limit: this harness process only', async () => {
    vi.spyOn(forebrainApi, 'processesList').mockResolvedValue([])
    const wrapper = await mountPanel()
    const note = wrapper.find('[data-testid="processes-scope-note"]').text()
    expect(note).toContain('Forebrain Harness 进程')
    expect(note).toContain('gateway 副本')
  })

  it('asks before stopping and removes the row only after the engine answers running:false', async () => {
    vi.spyOn(forebrainApi, 'processesList').mockResolvedValue([proc()])
    const stop = vi.spyOn(forebrainApi, 'processStop').mockResolvedValue(proc({ running: false }))
    const wrapper = await mountPanel()

    await wrapper.find('[data-testid="process-stop-1"]').trigger('click')
    expect(stop).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="confirm-ok"]').exists()).toBe(true)
    expect(wrapper.text()).toContain('npm run dev')

    // Cancelling leaves the row and stops nothing.
    const cancel = wrapper.findAll('button').find((button) => button.text() === '取消')
    expect(cancel).toBeTruthy()
    await cancel!.trigger('click')
    expect(stop).not.toHaveBeenCalled()
    expect(rowIds(wrapper)).toEqual(['process-row-1'])

    await wrapper.find('[data-testid="process-stop-1"]').trigger('click')
    await wrapper.find('[data-testid="confirm-ok"]').trigger('click')
    await flushPromises()
    expect(stop).toHaveBeenCalledWith(1)
    expect(rowIds(wrapper)).toEqual([])
    expect(wrapper.find('[data-testid="processes-empty"]').exists()).toBe(true)
  })

  it('keeps the row marked stopping when the engine answers it is still running (409)', async () => {
    vi.spyOn(forebrainApi, 'processesList').mockResolvedValue([proc()])
    vi.spyOn(forebrainApi, 'processStop').mockRejectedValue(
      Object.assign(new Error('Request failed with status code 409'), {
        response: { status: 409, data: { error: 'process_still_running', message: 'process 1 is still running after the stop' } },
      }),
    )
    const wrapper = await mountPanel()
    await wrapper.find('[data-testid="process-stop-1"]').trigger('click')
    await wrapper.find('[data-testid="confirm-ok"]').trigger('click')
    await flushPromises()

    expect(rowIds(wrapper)).toEqual(['process-row-1'])
    const stoppingBadge = wrapper.find('[data-testid="process-stopping-1"]')
    expect(stoppingBadge.exists()).toBe(true)
    expect(stoppingBadge.text()).toContain('停止中')
    expect(wrapper.find('[data-testid="processes-action-error"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="process-stop-1"]').attributes('disabled')).toBeDefined()
  })

  it('keeps the row marked stopping when a stop answers running:true', async () => {
    vi.spyOn(forebrainApi, 'processesList').mockResolvedValue([proc()])
    vi.spyOn(forebrainApi, 'processStop').mockResolvedValue(proc({ running: true, killReason: 'stopped by the user from the processes panel' }))
    const wrapper = await mountPanel()
    await wrapper.find('[data-testid="process-stop-1"]').trigger('click')
    await wrapper.find('[data-testid="confirm-ok"]').trigger('click')
    await flushPromises()

    expect(rowIds(wrapper)).toEqual(['process-row-1'])
    expect(wrapper.find('[data-testid="process-stopping-1"]').exists()).toBe(true)
  })

  it('keeps the row and reports the error when a stop fails another way', async () => {
    vi.spyOn(forebrainApi, 'processesList').mockResolvedValue([proc()])
    vi.spyOn(forebrainApi, 'processStop').mockRejectedValue(
      Object.assign(new Error('Request failed with status code 500'), {
        response: { status: 500, data: { error: 'kill refused' } },
      }),
    )
    const wrapper = await mountPanel()
    await wrapper.find('[data-testid="process-stop-1"]').trigger('click')
    await wrapper.find('[data-testid="confirm-ok"]').trigger('click')
    await flushPromises()

    expect(rowIds(wrapper)).toEqual(['process-row-1'])
    expect(wrapper.find('[data-testid="process-stopping-1"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="processes-action-error"]').text()).toContain('kill refused')
  })

  it('keeps the current rows when a refresh fails and reports it', async () => {
    vi.useFakeTimers()
    vi.spyOn(forebrainApi, 'processesList')
      .mockResolvedValueOnce([proc()])
      .mockRejectedValueOnce(Object.assign(new Error('Request failed with status code 500'), { response: { status: 500, data: { error: 'gateway down' } } }))
    const wrapper = await mountPanel()
    expect(rowIds(wrapper)).toEqual(['process-row-1'])

    await vi.advanceTimersByTimeAsync(3000)
    await flushPromises()
    expect(rowIds(wrapper)).toEqual(['process-row-1'])
    expect(wrapper.find('[data-testid="processes-error"]').text()).toContain('gateway down')
  })

  it('stops polling while hidden, refreshes at once when visible again, and never overlaps requests', async () => {
    vi.useFakeTimers()
    let release: (rows: ProcessRecord[]) => void = () => {}
    const list = vi.spyOn(forebrainApi, 'processesList')
      .mockResolvedValueOnce([])
      .mockImplementationOnce(() => new Promise<ProcessRecord[]>((resolve) => { release = resolve }))
      .mockResolvedValue([])
    const wrapper = await mountPanel()
    expect(list).toHaveBeenCalledTimes(1)

    // The next tick's request is still in flight: ticks must not pile up.
    await vi.advanceTimersByTimeAsync(3000)
    expect(list).toHaveBeenCalledTimes(2)
    await vi.advanceTimersByTimeAsync(3000)
    await vi.advanceTimersByTimeAsync(3000)
    expect(list).toHaveBeenCalledTimes(2)
    release([])
    await flushPromises()
    await vi.advanceTimersByTimeAsync(3000)
    expect(list).toHaveBeenCalledTimes(3)

    // Hidden: the interval stops firing.
    setHidden(true)
    await vi.advanceTimersByTimeAsync(9000)
    await flushPromises()
    expect(list).toHaveBeenCalledTimes(3)

    // Visible again: one immediate refresh, then the interval resumes.
    setHidden(false)
    await flushPromises()
    expect(list).toHaveBeenCalledTimes(4)
    await vi.advanceTimersByTimeAsync(3000)
    await flushPromises()
    expect(list).toHaveBeenCalledTimes(5)
    expect(wrapper.exists()).toBe(true)
  })

  it('clears its interval and its visibility listener on unmount', async () => {
    vi.useFakeTimers()
    const list = vi.spyOn(forebrainApi, 'processesList').mockResolvedValue([])
    const wrapper = await mountPanel()
    expect(list).toHaveBeenCalledTimes(1)

    wrapper.unmount()
    mounted.pop()
    await vi.advanceTimersByTimeAsync(12000)
    setHidden(false)
    await flushPromises()
    expect(list).toHaveBeenCalledTimes(1)
  })

  it('opens the log detail with the bounded tail and its facts', async () => {
    vi.spyOn(forebrainApi, 'processesList').mockResolvedValue([proc()])
    const log = vi.spyOn(forebrainApi, 'processLog').mockResolvedValue(
      logView({ tail: 'line-1\nline-2\nready', lines: 3, bytes: 9000, truncated: true, note: 'tail only' }),
    )
    const wrapper = await mountPanel()
    await wrapper.find('[data-testid="process-log-1"]').trigger('click')
    await flushPromises()

    expect(log).toHaveBeenCalledWith(1, 200)
    expect(wrapper.find('[data-testid="process-log-tail"]').text()).toContain('ready')
    expect(wrapper.find('[data-testid="process-log-truncated"]').exists()).toBe(true)
    expect(wrapper.text()).toContain('/state/process/1.log')
    expect(wrapper.text()).toContain('sess-a')
  })

  it('reports a failed log read inside the drawer without closing the list', async () => {
    vi.spyOn(forebrainApi, 'processesList').mockResolvedValue([proc()])
    vi.spyOn(forebrainApi, 'processLog').mockRejectedValue(
      Object.assign(new Error('Request failed with status code 404'), {
        response: { status: 404, data: { error: 'process_not_found' } },
      }),
    )
    const wrapper = await mountPanel()
    await wrapper.find('[data-testid="process-log-1"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="process-log-error"]').text()).toContain('process_not_found')
    expect(rowIds(wrapper)).toEqual(['process-row-1'])
  })
})
