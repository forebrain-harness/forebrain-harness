import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'

import ProcessesView from './ProcessesView.vue'
import tip from '@/directives/tip'
import { forebrainApi } from '@/lib/api'
import { setLocale } from '@/locales'
import { InlineTeleport } from '@/test-utils/portal'

/**
 * The /processes page (plan 520) is only the route shell: the page draws the
 * shared ProcessesPanel — the same component the VS Code webview mounts — and
 * nothing of its own above it.
 */
const mounted: VueWrapper[] = []

describe('ProcessesView', () => {
  beforeAll(() => setLocale('zh'))

  afterEach(() => {
    while (mounted.length) mounted.pop()?.unmount()
    vi.restoreAllMocks()
    document.body.innerHTML = ''
  })

  it('renders the shared processes panel and nothing that replaces it', async () => {
    const list = vi.spyOn(forebrainApi, 'processesList').mockResolvedValue([
      {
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
      },
    ])
    const wrapper = mount(ProcessesView, {
      attachTo: document.body,
      global: { directives: { tip }, stubs: { teleport: InlineTeleport } },
    })
    mounted.push(wrapper)
    await flushPromises()

    expect(list).toHaveBeenCalledTimes(1)
    expect(wrapper.find('[data-testid="processes-panel"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="process-row-1"]').text()).toContain('npm run dev')
    expect(wrapper.find('h2').exists()).toBe(false)
  })
})
