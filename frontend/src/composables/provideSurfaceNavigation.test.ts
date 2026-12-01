import { flushPromises, mount } from '@vue/test-utils'
import { beforeAll, describe, expect, it, vi } from 'vitest'
import { defineComponent, h } from 'vue'
import { createMemoryHistory, createRouter } from 'vue-router'

import tip from '@/directives/tip'
import { setLocale } from '@/locales'
import RunErrorBlock from '@/components/chat/RunErrorBlock.vue'
import {
  SurfaceNavigationKey,
  useSurfaceNavigation,
  type SurfaceNavigation,
} from './provideSurfaceNavigation'

/**
 * The seam a card's "open the page that owns this" goes through. The web page
 * keeps its router pushes verbatim; a surface with no router instance (the VS
 * Code panel) publishes its own answers, and the same cards call those instead
 * — without a router ever being asked for.
 */

beforeAll(() => setLocale('zh'))

function recorder(): { calls: string[]; navigation: SurfaceNavigation } {
  const calls: string[] = []
  return {
    calls,
    navigation: {
      openConversation: (sessionId) => calls.push(`conversation:${sessionId}`),
      openSettingsPage: (tab, query) => calls.push(`settings:${tab}:${JSON.stringify(query ?? {})}`),
      // The recorded surface has every page, like the web: which tabs it can
      // show is a separate test below.
      supportsSettingsPage: () => true,
      openExternal: async (url) => {
        calls.push(`external:${url}`)
        return { opened: true }
      },
    },
  }
}

const Probe = defineComponent({
  setup() {
    const navigation = useSurfaceNavigation()
    return () => h('div', [
      h('button', { id: 'conv', onClick: () => navigation.openConversation('s-2') }, 'conversation'),
      h('button', { id: 'logs', onClick: () => navigation.openSettingsPage('logs', { session: 's-1' }) }, 'logs'),
    ])
  },
})

describe('useSurfaceNavigation', () => {
  it('takes the surface’s answers where one published them, with no router at all', async () => {
    const { calls, navigation } = recorder()
    const wrapper = mount(Probe, {
      global: { provide: { [SurfaceNavigationKey as symbol]: navigation } },
    })

    await wrapper.get('#conv').trigger('click')
    await wrapper.get('#logs').trigger('click')

    expect(calls).toEqual(['conversation:s-2', 'settings:logs:{"session":"s-1"}'])
  })

  it('falls back to the router’s own two pushes where nothing was published', async () => {
    const router = createRouter({
      history: createMemoryHistory(),
      routes: [
        { path: '/', component: { template: '<div />' } },
        { path: '/settings', component: { template: '<div />' } },
      ],
    })
    await router.push('/?keep=1')
    await router.isReady()
    const wrapper = mount(Probe, { global: { plugins: [router] } })

    await wrapper.get('#conv').trigger('click')
    await flushPromises()
    // The conversation push keeps the query the page already had.
    expect(router.currentRoute.value.path).toBe('/')
    expect(router.currentRoute.value.query).toMatchObject({ keep: '1', session: 's-2' })

    await wrapper.get('#logs').trigger('click')
    await flushPromises()
    expect(router.currentRoute.value.path).toBe('/settings')
    expect(router.currentRoute.value.query).toMatchObject({ tab: 'logs', session: 's-1' })
  })

  it('carries a real card’s log button to the surface, not to a router that is not there', async () => {
    const { calls, navigation } = recorder()
    const wrapper = mount(RunErrorBlock, {
      props: { text: '[400] Request contains an invalid argument.', session: 's-1' },
      global: { provide: { [SurfaceNavigationKey as symbol]: navigation }, directives: { tip } },
    })

    await wrapper.get('[data-testid="run-error-logs"]').trigger('click')
    await flushPromises()

    expect(calls).toHaveLength(1)
    expect(calls[0]).toMatch(/^settings:logs:/)
    expect(JSON.parse(calls[0].slice('settings:logs:'.length))).toMatchObject({ session: 's-1' })
  })

  // The log page is a settings page, and a surface without one says so before
  // the card offers the way there: the panel has no tab to land on.
  it('leaves the log button out where the surface cannot show that page', async () => {
    const { navigation } = recorder()
    const wrapper = mount(RunErrorBlock, {
      props: { text: '[400] Request contains an invalid argument.', session: 's-1' },
      global: {
        provide: { [SurfaceNavigationKey as symbol]: { ...navigation, supportsSettingsPage: () => false } },
        directives: { tip },
      },
    })

    expect(wrapper.find('[data-testid="run-error-logs"]').exists()).toBe(false)
  })

  // The web's own answers: every settings page exists, and an outside address
  // opens a browser tab, exactly as the cards did before the seam had them.
  it('keeps the browser’s own answers where nothing was published', async () => {
    const router = createRouter({
      history: createMemoryHistory(),
      routes: [{ path: '/settings', component: { template: '<div />' } }],
    })
    await router.push('/settings')
    await router.isReady()
    let surface: SurfaceNavigation | null = null
    const Capture = defineComponent({
      setup() {
        surface = useSurfaceNavigation()
        return () => h('div')
      },
    })
    mount(Capture, { global: { plugins: [router] } })

    const open = vi.spyOn(window, 'open').mockReturnValue(null)
    expect(surface!.supportsSettingsPage('logs')).toBe(true)
    await expect(surface!.openExternal('https://a.b/c')).resolves.toEqual({ opened: true })
    expect(open).toHaveBeenCalledWith('https://a.b/c', '_blank', 'noopener')
    open.mockRestore()
  })
})
/**
 * The image portal is a surface's own ability, never a promise the seam makes:
 * a surface that can reach the workspace (the web page, whose raw URL is the
 * image) leaves it out, and the card keeps drawing that URL.
 */
describe('the image portal', () => {
  it('is absent where the surface never published one', () => {
    const { navigation } = recorder()
    let surface: SurfaceNavigation | null = null
    const Capture = defineComponent({
      setup() {
        surface = useSurfaceNavigation()
        return () => h('div')
      },
    })
    mount(Capture, { global: { provide: { [SurfaceNavigationKey as symbol]: navigation } } })
    expect(surface!.loadWorkspaceImage).toBeUndefined()

    // And the bare mount, which has no provider at all, has none either.
    mount(Capture)
    expect(surface!.loadWorkspaceImage).toBeUndefined()
  })

  it('answers with the surface’s own read where one published it', async () => {
    const { navigation } = recorder()
    const loadWorkspaceImage = vi.fn(async () => ({ src: 'https://file+.vscode-resource/x.png', fileUri: 'file:///x.png' }))
    let surface: SurfaceNavigation | null = null
    const Capture = defineComponent({
      setup() {
        surface = useSurfaceNavigation()
        return () => h('div')
      },
    })
    mount(Capture, {
      global: { provide: { [SurfaceNavigationKey as symbol]: { ...navigation, loadWorkspaceImage } } },
    })

    await expect(surface!.loadWorkspaceImage!('/proj/shot.png', { sessionId: 's1' })).resolves.toEqual({
      src: 'https://file+.vscode-resource/x.png',
      fileUri: 'file:///x.png',
    })
    expect(loadWorkspaceImage).toHaveBeenCalledWith('/proj/shot.png', { sessionId: 's1' })
  })
})
