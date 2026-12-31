import { afterAll, beforeAll, describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'

import { setLocale } from '@/locales'
import type { ProcessRecord } from '@/lib/api'
import BackgroundProcessesBanner from './BackgroundProcessesBanner.vue'

function processRow(overrides: Partial<ProcessRecord> = {}): ProcessRecord {
  return {
    id: 7,
    pid: 4242,
    command: 'npm run dev',
    workDir: '/work/app',
    session: 's1',
    log: '/state/process/7.log',
    running: true,
    startedMs: 1_700_000_000_000,
    exitCode: 0,
    exitSignal: 0,
    logBytes: 2048,
    ...overrides,
  }
}

describe('BackgroundProcessesBanner', () => {
  beforeAll(() => setLocale('en'))
  afterAll(() => setLocale('en'))

  it('says how many processes are still running and offers to view them', async () => {
    const wrapper = mount(BackgroundProcessesBanner, {
      props: { processes: [processRow(), processRow({ id: 8, command: 'sleep 30' })] },
    })
    const banner = wrapper.find('[data-testid="background-processes-banner"]')
    expect(banner.exists()).toBe(true)
    expect(banner.attributes('role')).toBe('status')
    expect(banner.attributes('aria-live')).toBe('polite')
    expect(banner.text()).toContain('2 background processes still running')

    await wrapper.find('[data-testid="background-processes-view"]').trigger('click')
    expect(wrapper.emitted('view')).toHaveLength(1)
    wrapper.unmount()
  })

  it('draws nothing when no process is running', () => {
    const wrapper = mount(BackgroundProcessesBanner, { props: { processes: [] } })
    expect(wrapper.find('[data-testid="background-processes-banner"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('says the same in Chinese', () => {
    setLocale('zh')
    try {
      const wrapper = mount(BackgroundProcessesBanner, { props: { processes: [processRow()] } })
      const banner = wrapper.find('[data-testid="background-processes-banner"]')
      expect(banner.text()).toContain('1 个后台进程仍在运行')
      expect(wrapper.find('[data-testid="background-processes-view"]').text()).toBe('查看')
      wrapper.unmount()
    } finally {
      setLocale('en')
    }
  })
})