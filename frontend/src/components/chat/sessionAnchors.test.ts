import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest'
import { mount, type VueWrapper } from '@vue/test-utils'
import { defineComponent, nextTick, ref, type Ref } from 'vue'

import { Conversation } from '@repo/elements/conversation'
import { useStickToBottomContext } from '@repo/elements/conversation/Conversation.vue'
import { setLocale } from '@/locales'
import type { ChatMessage, TimelineBlock } from '@/composables/useChatStream'
import SessionAnchors from './SessionAnchors.vue'
import {
  activeAnchorIndex,
  anchorKey,
  collapseWhitespace,
  isAnchorMessage,
  plainReplySnippet,
  sessionAnchorsOf,
} from './sessionAnchors'

/**
 * The session anchors (plan 548): first the pure contract of
 * `sessionAnchors.ts`, then the component against the real `Conversation`.
 *
 * The StickToBottom scroll box is the one the component reads and jumps, so
 * the component tests mount the same tree the pages do and pin the heights
 * and rects jsdom does not lay out — the pattern
 * ConversationScrollButton.test.ts set.
 *
 * The plan names two suites, `sessionAnchors.test.ts` (logic) and
 * `SessionAnchors.test.ts` (component). macOS's default case-insensitive
 * filesystem treats those as the same path, so both suites live here; on a
 * case-sensitive filesystem the path is the plan's first name, and either
 * plan command (`vitest run …/sessionAnchors.test.ts` or
 * `…/SessionAnchors.test.ts`) runs the whole file.
 */

function rectOf(top: number, height: number, width: number): DOMRect {
  return {
    x: 0,
    y: top,
    top,
    left: 0,
    width,
    height,
    bottom: top + height,
    right: width,
    toJSON: () => ({}),
  } as DOMRect
}

/** A ResizeObserver a test can fire by hand, per observed element. */
class FakeResizeObserver {
  static instances: FakeResizeObserver[] = []
  targets = new Set<Element>()
  private cb: ResizeObserverCallback

  constructor(cb: ResizeObserverCallback) {
    this.cb = cb
    FakeResizeObserver.instances.push(this)
  }

  observe(target: Element) {
    this.targets.add(target)
  }

  unobserve(target: Element) {
    this.targets.delete(target)
  }

  disconnect() {
    this.targets.clear()
  }

  static reset() {
    FakeResizeObserver.instances = []
  }

  /** Fire every observer that watches `target` (or every observer at all). */
  static fire(target?: Element) {
    for (const ro of FakeResizeObserver.instances) {
      if (!ro.targets.size) continue
      if (target && !ro.targets.has(target)) continue
      const entries = Array.from(ro.targets).map((el) => {
        const node = el as HTMLElement
        return {
          target: el,
          contentRect: rectOf(0, node.clientHeight ?? 0, node.clientWidth ?? 0),
        }
      })
      ro.cb(entries as unknown as ResizeObserverEntry[], ro as unknown as ResizeObserver)
    }
  }
}

let reducedMotion = false

beforeAll(() => {
  setLocale('zh')
  ;(globalThis as unknown as { ResizeObserver: unknown }).ResizeObserver = FakeResizeObserver
  ;(window as unknown as { matchMedia: unknown }).matchMedia = (query: string) => ({
    matches: query.includes('prefers-reduced-motion') ? reducedMotion : false,
    media: query,
    onchange: null,
    addEventListener: () => {},
    removeEventListener: () => {},
    addListener: () => {},
    removeListener: () => {},
    dispatchEvent: () => false,
  })
  ;(Element.prototype as unknown as { scrollIntoView: () => void }).scrollIntoView = () => {}
})

function user(content: string, extra: Partial<ChatMessage> = {}): ChatMessage {
  return { role: 'user', content, ...extra }
}

function assistant(content: string, extra: Partial<ChatMessage> = {}): ChatMessage {
  return { role: 'assistant', content, ...extra }
}

// ---- the pure contract (sessionAnchors.ts) -------------------------------

describe('sessionAnchors message rule', () => {
  it('counts the person’s own prompts — plain, queued and mid-run steered alike', () => {
    // A queued send and a mid-run steer both arrive as ordinary user rows with
    // no origin, so they are anchors like any other prompt.
    for (const msg of [
      user('first question'),
      user('queued question'),
      user('steer right here'),
      user('  ', { attachments: [{ id: 'a1' } as never] }),
    ]) {
      expect(isAnchorMessage(msg), JSON.stringify(msg)).toBe(true)
    }
  })

  it('leaves out messages nobody asked and messages with nothing in them', () => {
    const excluded: ChatMessage[] = [
      user('', { origin: 'peer' }),
      user('', { origin: 'peer_status' }),
      user('', { origin: 'process' }),
      user('', { origin: 'heartbeat' }),
      user('', { origin: 'cron' }),
      user('', { origin: ' heartbeat ' }),
      user('   ', {}),
      user('', {}),
      assistant('the answer'),
      { role: 'notice', content: 'a notice' },
    ]
    for (const msg of excluded) {
      expect(isAnchorMessage(msg), JSON.stringify(msg)).toBe(false)
    }
  })
})

describe('sessionAnchors derived fields', () => {
  it('titles a prompt by its first non-empty line, collapsed and truncated', () => {
    const anchors = sessionAnchorsOf([
      user('\n  \n  first   line\t here  \nsecond line'),
      user('y'.repeat(200)),
      user('z'.repeat(500)),
    ])
    expect(anchors[0].title).toBe('first line here')
    expect(anchors[0].prompt).toBe('first line here second line')
    expect(anchors[1].title).toBe(`${'y'.repeat(160)}…`)
    expect(anchors[1].prompt).toBe('y'.repeat(200))
    expect(anchors[2].title).toBe(`${'z'.repeat(160)}…`)
    expect(anchors[2].prompt).toBe(`${'z'.repeat(400)}…`)
  })

  it('leaves the title empty for an attachment-only prompt and counts the attachments', () => {
    const anchors = sessionAnchorsOf([
      user('', { attachments: [{ id: 'a1' } as never, { id: 'a2' } as never] }),
      user('plain', {}),
    ])
    expect(anchors[0].title).toBe('')
    expect(anchors[0].prompt).toBe('')
    expect(anchors[0].attachmentCount).toBe(2)
    expect(anchors[1].attachmentCount).toBe(0)
  })

  it('replies with the turn’s last answer and never crosses into the next prompt', () => {
    const anchors = sessionAnchorsOf([
      user('one'),
      assistant('first answer'),
      assistant('last answer of turn one'),
      user('two'),
      assistant('answer of turn two'),
    ])
    expect(anchors).toHaveLength(2)
    expect(anchors[0].reply).toBe('last answer of turn one')
    expect(anchors[1].reply).toBe('answer of turn two')
  })

  it('has no reply while the answer has not arrived yet', () => {
    const anchors = sessionAnchorsOf([
      user('one'),
      assistant('   '),
      user('two'),
    ])
    expect(anchors[0].reply).toBe('')
    expect(anchors[1].reply).toBe('')
  })

  it('falls back to the assistant blocks when the message carried no content', () => {
    const blocks: TimelineBlock[] = [
      { kind: 'thinking', text: 'hmm', open: false, startedAt: 0 },
      { kind: 'assistant', text: 'spoken through the timeline', open: false },
      { kind: 'tool', id: 't1', step: { stepId: 's1', toolName: 'shell', status: 'success' } },
    ]
    const anchors = sessionAnchorsOf([user('one'), assistant('', { blocks })])
    expect(anchors[0].reply).toBe('spoken through the timeline')
  })

  it('cleans markdown out of the reply excerpt', () => {
    const reply = [
      '## Heading',
      '> quoted line',
      '- list item with **bold** and *italic*',
      '1. numbered item with `inline code`',
      'see [the doc](https://example.com/page)',
      '```ts',
      'const answer = 1',
      '```',
    ].join('\n')
    const anchors = sessionAnchorsOf([user('q'), assistant(reply)])
    const got = anchors[0].reply
    expect(got).not.toContain('#')
    expect(got).not.toContain('>')
    expect(got).not.toContain('**')
    expect(got).not.toContain('*')
    expect(got).not.toContain('`')
    expect(got).not.toContain('https://example.com')
    expect(got).not.toContain('ts\n')
    expect(got).toContain('Heading')
    expect(got).toContain('quoted line')
    expect(got).toContain('list item with bold and italic')
    expect(got).toContain('numbered item with inline code')
    expect(got).toContain('see the doc')
    expect(got).toContain('const answer = 1')
    expect(got).not.toMatch(/\s{2,}/)
    expect(got.startsWith('Heading')).toBe(true)
  })

  it('truncates the reply excerpt at 300 characters with an ellipsis', () => {
    const anchors = sessionAnchorsOf([user('q'), assistant('a'.repeat(420))])
    expect(anchors[0].reply).toBe(`${'a'.repeat(300)}…`)
    expect(anchors[0].reply).toHaveLength(301)
  })

  it('plainReplySnippet is pure and idempotent', () => {
    const once = plainReplySnippet('**one**   `two`\n\n[three](http://x)')
    expect(once).toBe('one two three')
    expect(plainReplySnippet(once)).toBe(once)
    expect(collapseWhitespace('  a \n\t b  ')).toBe('a b')
    const long = plainReplySnippet('b'.repeat(400))
    expect(plainReplySnippet(long)).toBe(long)
  })
})

describe('sessionAnchors active choice', () => {
  it('reads the last anchor at or above the line', () => {
    expect(activeAnchorIndex([0, 200, 400], 250)).toBe(1)
    expect(activeAnchorIndex([0, 200, 400], 400)).toBe(2)
    expect(activeAnchorIndex([0, 200, 400], 999)).toBe(2)
  })

  it('reads the first anchor when the line sits above them all', () => {
    expect(activeAnchorIndex([100, 300], 10)).toBe(0)
  })

  it('has no active anchor for an empty conversation', () => {
    expect(activeAnchorIndex([], 120)).toBe(-1)
  })
})

describe('sessionAnchors identity and paging', () => {
  it('recomputes ordinals and keys when an earlier page is prepended', () => {
    const first = sessionAnchorsOf([user('second prompt', { id: 'u2' })])
    expect(first[0]).toMatchObject({ ordinal: 1, key: 'u2', messageIndex: 0 })

    const afterPrepend = sessionAnchorsOf([
      user('earlier prompt', { id: 'u0' }),
      user('second prompt', { id: 'u2' }),
    ])
    expect(afterPrepend.map((a) => [a.ordinal, a.key, a.messageIndex])).toEqual([
      [1, 'u0', 0],
      [2, 'u2', 1],
    ])
    expect(afterPrepend.map((a) => a.title)).toEqual(['earlier prompt', 'second prompt'])
  })

  it('derives a stable key from the id, the row, or the ordinal', () => {
    expect(anchorKey(user('x', { id: 'u1', rowId: 9 }), 1)).toBe('u1')
    // rowId 0 is a real row id, not a missing one.
    expect(anchorKey(user('x', { rowId: 0 }), 1)).toBe('row-0')
    expect(anchorKey(user('x', { rowId: 12 }), 1)).toBe('row-12')
    // Two messages with neither id nor row must not collide.
    const anchors = sessionAnchorsOf([user('one'), assistant('a'), user('two')])
    expect(anchors.map((a) => a.key)).toEqual(['anchor-1', 'anchor-2'])
  })
})

describe('sessionAnchors streaming', () => {
  it('keeps the same answer for the same message object and follows a replaced one', () => {
    const prompt = user('question', { id: 'u1' })
    const firstAnswer = assistant('first', { id: 'a1' })
    const before = sessionAnchorsOf([prompt, firstAnswer])[0].reply
    expect(before).toBe('first')
    // Recomputing over the same object (a new array, as every stream delta
    // makes) keeps the cached excerpt and the same answer.
    expect(sessionAnchorsOf([prompt, firstAnswer])[0].reply).toBe('first')

    // The stream replaces the assistant message with a new object: the
    // excerpt follows its new words.
    const streamed = { ...firstAnswer, content: 'second answer' }
    expect(sessionAnchorsOf([prompt, streamed])[0].reply).toBe('second answer')
    expect(sessionAnchorsOf([prompt, firstAnswer])[0].reply).toBe('first')
  })
})

// ---- the component against the real Conversation -------------------------

interface Geometry {
  clientHeight: number
  clientWidth: number
  scrollHeight: number
  scrollRectTop: number
  anchorHeight: number
  /** Content-space top of each anchor element, in DOM order. */
  tops: number[]
}

interface Harness {
  wrapper: VueWrapper
  scroll: HTMLElement
  textarea: HTMLTextAreaElement
  geo: Geometry
  messages: Ref<ChatMessage[]>
  listOpen: Ref<boolean>
  listOpenEmits: boolean[]
  loadOlderCalls: () => number
  scrollTo: ReturnType<typeof vi.fn>
  stopScroll: ReturnType<typeof vi.fn>
  ticks: () => ReturnType<VueWrapper['findAll']>
  paint: () => void
  settle: () => Promise<void>
  fireScroll: (top?: number) => Promise<void>
  fireResize: (height: number, width?: number) => Promise<void>
  press: (key: string, init?: KeyboardEventInit, target?: EventTarget) => boolean
}

async function flushMeasure() {
  await nextTick()
  await new Promise<void>((resolve) => requestAnimationFrame(() => resolve()))
  await nextTick()
}

function mountAnchors(options: {
  messages: ChatMessage[]
  listOpen?: boolean
  canLoadOlder?: boolean
  loadingOlder?: boolean
  geo?: Partial<Geometry>
}): Harness {
  FakeResizeObserver.reset()
  const messages = ref<ChatMessage[]>(options.messages)
  const listOpen = ref(options.listOpen ?? false)
  const canLoadOlder = ref(options.canLoadOlder ?? false)
  const loadingOlder = ref(options.loadingOlder ?? false)
  const listOpenEmits: boolean[] = []
  const loadOlder = vi.fn()
  const stopScroll = vi.fn()
  const scrollTo = vi.fn()

  const geo: Geometry = {
    clientHeight: 300,
    clientWidth: 500,
    scrollHeight: 2000,
    scrollRectTop: 0,
    anchorHeight: 40,
    tops: [],
    ...options.geo,
  }

  const Probe = defineComponent({
    setup() {
      const ctx = useStickToBottomContext()
      const original = ctx.stopScroll
      ctx.stopScroll = () => {
        stopScroll()
        original()
      }
      return () => null
    },
  })

  const Host = defineComponent({
    components: { Conversation, SessionAnchors, Probe },
    setup() {
      return {
        messages,
        listOpen,
        canLoadOlder,
        loadingOlder,
        isAnchorMessage,
        loadOlder,
        onListOpen: (value: boolean) => {
          listOpenEmits.push(value)
          listOpen.value = value
        },
      }
    },
    template: `
      <Conversation class="thread">
        <div class="t-msgs">
          <div
            v-for="(m, i) in messages"
            :key="m.id ?? i"
            class="t-msg"
            :data-session-anchor="isAnchorMessage(m) ? '' : undefined"
          >{{ m.content }}</div>
          <button type="button" class="conversation-scroll-button">latest</button>
          <textarea class="t-input" />
        </div>
        <template #overlay>
          <Probe />
          <SessionAnchors
            :messages="messages"
            :list-open="listOpen"
            :can-load-older="canLoadOlder"
            :loading-older="loadingOlder"
            @update:list-open="onListOpen"
            @load-older="loadOlder"
          />
        </template>
      </Conversation>
    `,
  })

  const wrapper = mount(Host, { attachTo: document.body })
  // The library's own scroll box (see ConversationScrollButton.test.ts): the
  // inner div it calls scrollRef.
  const scroll = wrapper.element.querySelector('.thread > div > div') as HTMLElement
  const textarea = wrapper.element.querySelector('textarea.t-input') as HTMLTextAreaElement

  Object.defineProperty(scroll, 'clientHeight', { configurable: true, get: () => geo.clientHeight })
  Object.defineProperty(scroll, 'clientWidth', { configurable: true, get: () => geo.clientWidth })
  Object.defineProperty(scroll, 'scrollHeight', { configurable: true, get: () => geo.scrollHeight })
  scroll.getBoundingClientRect = () => rectOf(geo.scrollRectTop, geo.clientHeight, geo.clientWidth)
  scroll.scrollTo = scrollTo as unknown as typeof scroll.scrollTo

  const anchorEls = () => Array.from(scroll.querySelectorAll<HTMLElement>('[data-session-anchor]'))

  const paint = () => {
    anchorEls().forEach((node, i) => {
      node.getBoundingClientRect = () =>
        rectOf((geo.tops[i] ?? (i + 1) * 200) - scroll.scrollTop, geo.anchorHeight, 400)
    })
  }

  const fireScroll = async (top?: number) => {
    if (top != null) scroll.scrollTop = top
    paint()
    scroll.dispatchEvent(new Event('scroll'))
    await flushMeasure()
  }

  const fireResize = async (height: number, width = geo.clientWidth) => {
    geo.clientHeight = height
    geo.clientWidth = width
    paint()
    FakeResizeObserver.fire(scroll)
    await flushMeasure()
  }

  const press = (key: string, init: KeyboardEventInit = {}, target: EventTarget = window) => {
    const event = new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true, ...init })
    return target.dispatchEvent(event)
  }

  return {
    wrapper,
    scroll,
    textarea,
    geo,
    messages,
    listOpen,
    listOpenEmits,
    loadOlderCalls: () => loadOlder.mock.calls.length,
    scrollTo,
    stopScroll,
    ticks: () => wrapper.findAll('[data-testid="sa-tick"]'),
    paint,
    settle: flushMeasure,
    fireScroll,
    fireResize,
    press,
  }
}

const mounted: Harness[] = []
function harness(options: Parameters<typeof mountAnchors>[0]): Harness {
  const h = mountAnchors(options)
  mounted.push(h)
  return h
}

afterEach(() => {
  reducedMotion = false
  while (mounted.length) mounted.pop()!.wrapper.unmount()
})

describe('SessionAnchors rail', () => {
  it('draws the rail only once there are at least two anchors', async () => {
    const h = harness({ messages: [user('第一条提问')] })
    await h.fireScroll(0)
    expect(h.wrapper.find('[data-testid="sa-rail"]').exists()).toBe(false)

    h.messages.value = [user('第一条提问', { id: 'u1' }), user('第二条提问', { id: 'u2' })]
    await nextTick()
    await h.fireScroll(0)
    expect(h.wrapper.find('[data-testid="sa-rail"]').exists()).toBe(true)
    expect(h.ticks()).toHaveLength(2)
  })

  it('caps the rail at maxTicks and centres the window on the lit anchor', async () => {
    const messages = Array.from({ length: 40 }, (_, i) => user(`第${i + 1}条`, { id: `u${i + 1}` }))
    const h = harness({
      messages,
      geo: { clientHeight: 300, scrollHeight: 5000, tops: Array.from({ length: 40 }, (_, i) => i * 100) },
    })
    // Reading line at 150 with scrollTop 2900: anchor 30 (top 100) is the last
    // at or above it, anchor 31 (top 200) is below.
    await h.fireScroll(2900)
    // maxTicks = max(5, floor((300 - 64) / 11)) = 21, window centred on 30 →
    // [19, 39] (clamped to the tail).
    const ticks = h.ticks()
    expect(ticks).toHaveLength(21)
    expect(ticks[0].attributes('aria-label')).toBe('第 20 条提问，共 40 条：第20条')
    expect(ticks[11].classes()).toContain('sa-tick--active')
    expect(ticks[11].attributes('aria-label')).toBe('第 31 条提问，共 40 条：第31条')
  })
})

describe('SessionAnchors reading line', () => {
  it('lights the last anchor at or above the middle of the scroll box', async () => {
    const h = harness({
      messages: [user('一', { id: 'u1' }), user('二', { id: 'u2' }), user('三', { id: 'u3' }), user('四', { id: 'u4' })],
      geo: { clientHeight: 300, scrollHeight: 1200, tops: [0, 200, 400, 600] },
    })
    await h.fireScroll(0)
    expect(h.ticks()[0].classes()).toContain('sa-tick--active')
    expect(h.ticks()[1].classes()).not.toContain('sa-tick--active')

    // Scrolled 300px: the line at 150 sits between anchors 2 (top 100) and 3
    // (top 300) — the earlier one is active.
    await h.fireScroll(300)
    expect(h.ticks()[2].classes()).toContain('sa-tick--active')
    expect(h.ticks()[1].classes()).not.toContain('sa-tick--active')
    expect(h.ticks()[3].classes()).not.toContain('sa-tick--active')
  })
})

describe('SessionAnchors preview', () => {
  it('shows the title, the reply excerpt and the meta line on hover and on focus', async () => {
    const h = harness({
      messages: [
        user('第一条提问\n细节', { id: 'u1' }),
        assistant('这是第一条答复', { id: 'a1' }),
        user('第二条', { id: 'u2' }),
        assistant('这是第二条答复', { id: 'a2' }),
      ],
      geo: { tops: [0, 400] },
    })
    await h.fireScroll(0)
    expect(h.wrapper.find('[data-testid="sa-preview"]').exists()).toBe(false)

    const ticks = h.ticks()
    await ticks[0].trigger('mouseenter')
    const preview = h.wrapper.get('[data-testid="sa-preview"]')
    expect(preview.text()).toContain('第一条提问')
    expect(preview.text()).toContain('这是第一条答复')
    expect(preview.text()).toContain('第 1 条，共 2 条')

    await ticks[0].trigger('mouseleave')
    expect(h.wrapper.find('[data-testid="sa-preview"]').exists()).toBe(false)

    await ticks[1].trigger('focus')
    expect(h.wrapper.get('[data-testid="sa-preview"]').text()).toContain('第二条')
    await ticks[1].trigger('blur')
    expect(h.wrapper.find('[data-testid="sa-preview"]').exists()).toBe(false)
  })

  it('falls back to the prompt while the turn has no reply yet', async () => {
    const h = harness({
      messages: [user('第一条', { id: 'u1' }), assistant('已答复', { id: 'a1' }), user('还没回答的问题', { id: 'u2' })],
      geo: { tops: [0, 400] },
    })
    await h.fireScroll(0)
    await h.ticks()[1].trigger('mouseenter')
    const preview = h.wrapper.get('[data-testid="sa-preview"]')
    expect(preview.text()).toContain('还没回答的问题')
    expect(preview.text()).toContain('第 2 条，共 2 条')
  })
})

describe('SessionAnchors jumping', () => {
  it('stops the library scroll and scrolls the target anchor to the middle', async () => {
    const h = harness({
      messages: [user('一', { id: 'u1' }), user('二', { id: 'u2' }), user('三', { id: 'u3' })],
      geo: { clientHeight: 300, scrollHeight: 1200, anchorHeight: 40, tops: [0, 400, 800], scrollRectTop: 0 },
    })
    await h.fireScroll(0)

    await h.ticks()[1].trigger('click')
    expect(h.stopScroll).toHaveBeenCalled()
    // top = 400 - 0 + 0 - (300 - 40) / 2 = 270
    expect(h.scrollTo).toHaveBeenLastCalledWith({ top: 270, behavior: 'smooth' })

    // The first anchor asks for a negative top; the clamp lands it at 0.
    await h.ticks()[0].trigger('click')
    expect(h.scrollTo).toHaveBeenLastCalledWith({ top: 0, behavior: 'smooth' })

    reducedMotion = true
    await h.ticks()[2].trigger('click')
    // top = 800 - 130 = 670 (within [0, 900])
    expect(h.scrollTo).toHaveBeenLastCalledWith({ top: 670, behavior: 'auto' })
  })
})

describe('SessionAnchors keyboard', () => {
  it('steps anchors with Alt+ArrowDown/Up outside text fields', async () => {
    const h = harness({
      messages: [user('一', { id: 'u1' }), user('二', { id: 'u2' }), user('三', { id: 'u3' })],
      geo: { clientHeight: 300, scrollHeight: 1200, tops: [0, 400, 800] },
    })
    await h.fireScroll(0)
    expect(h.ticks()[0].classes()).toContain('sa-tick--active')

    const down = h.press('ArrowDown', { altKey: true })
    expect(down, 'a handled Alt+ArrowDown is prevented').toBe(false)
    await nextTick()
    expect(h.scrollTo).toHaveBeenCalledTimes(1)
    expect(h.ticks()[1].classes()).toContain('sa-tick--active')

    h.press('ArrowUp', { altKey: true })
    await nextTick()
    expect(h.ticks()[0].classes()).toContain('sa-tick--active')
    expect(h.scrollTo).toHaveBeenCalledTimes(2)

    // Typing in the composer keeps its arrow keys.
    const typed = h.press('ArrowDown', { altKey: true }, h.textarea)
    expect(typed, 'the textarea keeps its key').toBe(true)
    await nextTick()
    expect(h.scrollTo).toHaveBeenCalledTimes(2)
    expect(h.ticks()[0].classes()).toContain('sa-tick--active')
  })
})

describe('SessionAnchors list', () => {
  const rows = (h: Harness) => h.wrapper.findAll('[data-testid="sa-row"]')

  it('selects the lit anchor, moves with arrows, jumps on Enter and closes on Escape', async () => {
    const h = harness({
      messages: [user('第一条提问', { id: 'u1' }), user('第二条提问', { id: 'u2' }), user('第三条提问', { id: 'u3' })],
      geo: { clientHeight: 300, scrollHeight: 1200, tops: [0, 400, 800] },
    })
    await h.fireScroll(0)
    h.listOpen.value = true
    await nextTick()
    await nextTick()

    const list = h.wrapper.get('[data-testid="sa-list"]')
    expect(rows(h)).toHaveLength(3)
    expect(rows(h)[0].attributes('aria-selected')).toBe('true')
    expect(rows(h)[0].classes()).toContain('sa-row--selected')
    expect(rows(h)[0].find('.sa-row-tick').classes()).toContain('sa-row-tick--on')
    expect(rows(h)[1].find('.sa-row-tick').classes()).not.toContain('sa-row-tick--on')
    // Fade by distance from the selection: max(0.35, 1 - 0.16 * |i - selected|).
    const opacityOf = (index: number) => Number.parseFloat(
      rows(h)[index].get('.sa-row-title').attributes('style')?.match(/opacity:\s*([0-9.]+)/)?.[1] ?? 'NaN',
    )
    expect(opacityOf(0)).toBeCloseTo(1)
    expect(opacityOf(1)).toBeCloseTo(0.84)
    expect(opacityOf(2)).toBeCloseTo(0.68)
    expect(list.text()).toContain('1/3')

    await list.trigger('keydown', { key: 'ArrowDown' })
    await nextTick()
    expect(rows(h)[1].attributes('aria-selected')).toBe('true')
    expect(rows(h)[1].classes()).toContain('sa-row--selected')
    expect(rows(h)[1].find('.sa-row-tick').classes()).toContain('sa-row-tick--on')

    await rows(h)[2].trigger('mouseenter')
    await nextTick()
    expect(rows(h)[2].attributes('aria-selected')).toBe('true')

    await list.trigger('keydown', { key: 'Home' })
    await nextTick()
    expect(rows(h)[0].attributes('aria-selected')).toBe('true')

    await list.trigger('keydown', { key: 'Enter' })
    await nextTick()
    expect(h.scrollTo).toHaveBeenCalled()
    expect(h.listOpenEmits).toEqual([false])
    expect(h.wrapper.find('[data-testid="sa-list"]').exists()).toBe(false)

    // Re-open: Escape closes without jumping.
    h.listOpen.value = true
    await nextTick()
    await nextTick()
    const before = h.scrollTo.mock.calls.length
    await h.wrapper.get('[data-testid="sa-list"]').trigger('keydown', { key: 'Escape' })
    await nextTick()
    expect(h.listOpenEmits).toEqual([false, false])
    expect(h.scrollTo.mock.calls.length).toBe(before)
  })

  it('jumps on a row click and closes on a backdrop press', async () => {
    const h = harness({
      messages: [user('第一条提问', { id: 'u1' }), user('第二条提问', { id: 'u2' })],
      geo: { clientHeight: 300, scrollHeight: 1200, tops: [0, 400] },
      listOpen: true,
    })
    await h.fireScroll(0)
    await nextTick()
    await rows(h)[1].trigger('click')
    await nextTick()
    expect(h.scrollTo).toHaveBeenCalled()
    expect(h.listOpenEmits).toEqual([false])
    expect(h.wrapper.find('[data-testid="sa-list"]').exists()).toBe(false)

    h.listOpen.value = true
    await nextTick()
    await h.wrapper.get('[data-testid="sa-backdrop"]').trigger('pointerdown')
    await nextTick()
    expect(h.listOpenEmits).toEqual([false, false])
    expect(h.wrapper.find('[data-testid="sa-list"]').exists()).toBe(false)
  })

  it('asks for an earlier page from the list without closing it', async () => {
    const h = harness({
      messages: [user('第一条提问', { id: 'u1' }), user('第二条提问', { id: 'u2' })],
      geo: { tops: [0, 400] },
      listOpen: true,
      canLoadOlder: true,
    })
    await h.fireScroll(0)
    const load = h.wrapper.get('[data-testid="anchors-load-older"]')
    expect(load.text()).toBe('加载更早的提问')
    await load.trigger('click')
    await nextTick()
    expect(h.loadOlderCalls()).toBe(1)
    expect(h.listOpenEmits).toEqual([])
    expect(h.wrapper.find('[data-testid="sa-list"]').exists()).toBe(true)
  })

  it('disables the earlier-page button while the page is in flight', async () => {
    const h = harness({
      messages: [user('第一条提问', { id: 'u1' }), user('第二条提问', { id: 'u2' })],
      geo: { tops: [0, 400] },
      listOpen: true,
      canLoadOlder: true,
      loadingOlder: true,
    })
    await h.fireScroll(0)
    const load = h.wrapper.get('[data-testid="anchors-load-older"]')
    expect(load.text()).toBe('正在加载更早的提问…')
    expect((load.element as HTMLButtonElement).disabled).toBe(true)
  })
})

describe('SessionAnchors when messages change', () => {
  it('adds a tick for an appended prompt and keeps DOM order after an earlier page is prepended', async () => {
    const h = harness({
      messages: [user('第一条', { id: 'u1' }), user('第二条', { id: 'u2' })],
      geo: { clientHeight: 300, scrollHeight: 2000, tops: [0, 400, 800, 1200] },
    })
    await h.fireScroll(0)
    expect(h.ticks()).toHaveLength(2)

    h.messages.value = [
      { id: 'u1', role: 'user', content: '第一条' },
      { id: 'a1', role: 'assistant', content: '答复' },
      { id: 'u2', role: 'user', content: '第二条' },
      { id: 'u3', role: 'user', content: '第三条' },
    ]
    await nextTick()
    await h.fireScroll(0)
    expect(h.ticks()).toHaveLength(3)

    // An earlier page lands in front: the first tick is the earlier prompt and
    // jumping uses the DOM order, not any id lookup.
    h.messages.value = [
      user('更早的提问', { id: 'u0' }),
      ...h.messages.value,
    ]
    await nextTick()
    await h.fireScroll(0)
    expect(h.ticks()).toHaveLength(4)
    expect(h.ticks()[0].attributes('aria-label')).toContain('更早的提问')
    expect(h.wrapper.findAll('[data-session-anchor]')).toHaveLength(4)

    await h.ticks()[0].trigger('click')
    expect(h.scrollTo).toHaveBeenLastCalledWith({ top: 0, behavior: 'smooth' })
  })
})

describe('SessionAnchors navigation cursor', () => {
  it('keeps the clicked anchor lit when the page cannot scroll and steps from the cursor', async () => {
    // Everything on one screen: the scroll box cannot move, so the reading
    // line stays at the last anchor (index 3) no matter what.
    const h = harness({
      messages: [user('一', { id: 'u1' }), user('二', { id: 'u2' }), user('三', { id: 'u3' }), user('四', { id: 'u4' })],
      geo: { clientHeight: 300, scrollHeight: 300, anchorHeight: 30, tops: [0, 40, 80, 120] },
    })
    await h.fireScroll(0)
    expect(h.ticks()[3].classes()).toContain('sa-tick--active')

    // Click the third tick: it stays lit even though the reading line still
    // finds the fourth anchor.
    await h.ticks()[2].trigger('click')
    await nextTick()
    expect(h.ticks()[2].classes()).toContain('sa-tick--active')
    expect(h.ticks()[3].classes()).not.toContain('sa-tick--active')
    expect(h.scrollTo).toHaveBeenCalledTimes(1)

    h.press('ArrowUp', { altKey: true })
    await nextTick()
    expect(h.ticks()[1].classes()).toContain('sa-tick--active')
    expect(h.scrollTo).toHaveBeenCalledTimes(2)

    h.press('ArrowUp', { altKey: true })
    await nextTick()
    expect(h.ticks()[0].classes()).toContain('sa-tick--active')
    expect(h.scrollTo).toHaveBeenCalledTimes(3)

    // No anchor above the first: the key does nothing.
    h.press('ArrowUp', { altKey: true })
    await nextTick()
    expect(h.scrollTo).toHaveBeenCalledTimes(3)
    expect(h.ticks()[0].classes()).toContain('sa-tick--active')
  })

  it('leaves the cursor alone on a programmatic scroll', async () => {
    const h = harness({
      messages: [user('一', { id: 'u1' }), user('二', { id: 'u2' }), user('三', { id: 'u3' })],
      geo: { clientHeight: 300, scrollHeight: 1200, tops: [0, 400, 800] },
    })
    await h.fireScroll(0)
    await h.ticks()[1].trigger('click')
    await nextTick()
    expect(h.ticks()[1].classes()).toContain('sa-tick--active')

    // A scroll event with no hand behind it (the jump's own smooth scroll)
    // does not clear the cursor — the reading line would light anchor 0 here.
    await h.fireScroll(0)
    expect(h.ticks()[1].classes()).toContain('sa-tick--active')
    expect(h.ticks()[0].classes()).not.toContain('sa-tick--active')
  })

  it('clears the cursor on wheel, touchmove, a navigation key, a resize and the back-to-latest button', async () => {
    const h = harness({
      messages: [user('一', { id: 'u1' }), user('二', { id: 'u2' }), user('三', { id: 'u3' })],
      geo: { clientHeight: 300, scrollHeight: 1200, tops: [0, 400, 800] },
    })
    await h.fireScroll(0)

    const setCursor = async () => {
      await h.ticks()[1].trigger('click')
      await nextTick()
      expect(h.ticks()[1].classes()).toContain('sa-tick--active')
    }
    const expectReadingLine = async () => {
      await nextTick()
      expect(h.ticks()[0].classes()).toContain('sa-tick--active')
      expect(h.ticks()[1].classes()).not.toContain('sa-tick--active')
    }

    await setCursor()
    h.scroll.dispatchEvent(new Event('wheel'))
    await expectReadingLine()

    await setCursor()
    h.scroll.dispatchEvent(new Event('touchmove'))
    await expectReadingLine()

    await setCursor()
    h.press('PageDown')
    await expectReadingLine()

    await setCursor()
    await h.fireResize(320)
    await expectReadingLine()

    await setCursor()
    await h.wrapper.get('.conversation-scroll-button').trigger('click')
    await expectReadingLine()
  })

  it('keeps the cursor when a message is appended, and clears it when the chosen anchor moves', async () => {
    const h = harness({
      messages: [user('一', { id: 'u1' }), user('二', { id: 'u2' }), user('三', { id: 'u3' })],
      geo: { clientHeight: 300, scrollHeight: 2000, tops: [0, 400, 800, 1200, 1600] },
    })
    await h.fireScroll(0)
    await h.ticks()[1].trigger('click')
    await nextTick()
    expect(h.ticks()[1].classes()).toContain('sa-tick--active')

    // Appended at the tail: anchor 2 keeps its key and its slot, so the cursor
    // stays on it.
    h.messages.value = [...h.messages.value, assistant('答复', { id: 'a1' }), user('四', { id: 'u4' })]
    await nextTick()
    await h.fireScroll(0)
    expect(h.ticks()[1].classes()).toContain('sa-tick--active')

    // An earlier page shifts the chosen anchor: the cursor gives way to the
    // reading line again.
    h.messages.value = [user('更早的提问', { id: 'u0' }), ...h.messages.value]
    await nextTick()
    await h.fireScroll(0)
    expect(h.ticks()[0].classes()).toContain('sa-tick--active')
    expect(h.ticks()[1].classes()).not.toContain('sa-tick--active')
  })

  it('opens the list on the cursor’s anchor rather than the reading line’s', async () => {
    const h = harness({
      messages: [user('一', { id: 'u1' }), user('二', { id: 'u2' }), user('三', { id: 'u3' })],
      geo: { clientHeight: 300, scrollHeight: 1200, tops: [0, 400, 800] },
    })
    await h.fireScroll(0)
    await h.ticks()[2].trigger('click')
    await nextTick()
    h.listOpen.value = true
    await nextTick()
    await nextTick()

    const rows = h.wrapper.findAll('[data-testid="sa-row"]')
    expect(rows[2].attributes('aria-selected')).toBe('true')
    expect(rows[0].attributes('aria-selected')).toBe('false')
    expect(h.wrapper.get('[data-testid="sa-list"]').text()).toContain('3/3')
  })
})
