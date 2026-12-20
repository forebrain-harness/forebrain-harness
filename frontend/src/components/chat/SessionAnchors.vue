<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import { useStickToBottomContext } from '@repo/elements/conversation/Conversation.vue'
import { useI18n } from '@/locales'
import type { ChatMessage } from '@/composables/useChatStream'
import { activeAnchorIndex, sessionAnchorsOf, type SessionAnchor } from './sessionAnchors'

/**
 * The conversation's anchors (plan 548): a tick rail on the left edge of the
 * thread, a preview card on hover/focus, a prompt list in the corner and
 * `Alt+↑/↓` stepping — all of them jumping the real scroll box the
 * Conversation owns.
 *
 * The reading line is the vertical middle of the scroll box: the active anchor
 * is the last one whose top sits at or above it. Jumping sets a navigation
 * cursor so the anchor the reader chose stays lit even when the scroll is
 * clamped at an edge or the content is shorter than one pane; user gestures
 * (wheel/touchmove, navigation keys, the back-to-latest button, a real
 * resize, a message list where the chosen anchor moved) clear it again and
 * the highlight goes back to the reading line.
 */
const props = withDefaults(defineProps<{
  messages: ChatMessage[]
  listOpen?: boolean
  canLoadOlder?: boolean
  loadingOlder?: boolean
}>(), { listOpen: false, canLoadOlder: false, loadingOlder: false })

const emit = defineEmits<{
  (e: 'update:listOpen', value: boolean): void
  (e: 'load-older'): void
}>()

const { scrollRef, stopScroll } = useStickToBottomContext()
const { t } = useI18n()

// The rail's own geometry, mirrored in <style> below: each tick is an 11px hit
// row and the rows sit 9px apart (a 20px pitch), centred vertically.
const TICK_HEIGHT = 11
const TICK_PITCH = 20
// The preview hangs this far above the tick's middle and never leaves the pane.
const PREVIEW_LIFT = 28
const PREVIEW_GAP = 8
const PREVIEW_MAX_HEIGHT = 168

const anchors = computed(() => sessionAnchorsOf(props.messages))

const activeIndex = ref(-1)
const cursorIndex = ref<number | null>(null)
const cursorKey = ref<string | null>(null)
/** The lit anchor: the cursor the reader chose, else the reading-line anchor. */
const highlightedIndex = computed(() => cursorIndex.value ?? activeIndex.value)

const paneHeight = ref(0)
const pointerTick = ref(-1)
const focusTick = ref(-1)
/** The tick whose preview shows: keyboard focus wins over the pointer. */
const hoverIndex = computed(() => (focusTick.value >= 0 ? focusTick.value : pointerTick.value))

const selectedIndex = ref(0)
const listEl = ref<HTMLElement | null>(null)

const maxTicks = computed(() => Math.max(5, Math.floor((paneHeight.value - 64) / 11)))

/** First anchor index the rail shows; a window of `maxTicks` centred on the lit one. */
const tickStart = computed(() => {
  const total = anchors.value.length
  const most = maxTicks.value
  if (total <= most) return 0
  const centre = Math.max(0, highlightedIndex.value)
  const start = centre - Math.floor((most - 1) / 2)
  return Math.min(Math.max(0, start), total - most)
})

const visibleTicks = computed(() => {
  const total = anchors.value.length
  const start = tickStart.value
  const end = Math.min(total, start + maxTicks.value)
  const out: Array<{ anchor: SessionAnchor; index: number }> = []
  for (let i = start; i < end; i += 1) out.push({ anchor: anchors.value[i], index: i })
  return out
})

const previewAnchor = computed(() => (hoverIndex.value >= 0 ? anchors.value[hoverIndex.value] ?? null : null))

const previewTop = computed(() => {
  const count = visibleTicks.value.length
  const slot = hoverIndex.value - tickStart.value
  const min = PREVIEW_GAP
  const max = Math.max(min, paneHeight.value - PREVIEW_MAX_HEIGHT - PREVIEW_GAP)
  if (slot < 0 || slot >= count) return min
  const railHeight = count * TICK_HEIGHT + (count - 1) * (TICK_PITCH - TICK_HEIGHT)
  const tickMid = paneHeight.value / 2 - railHeight / 2 + slot * TICK_PITCH + TICK_HEIGHT / 2
  return Math.min(Math.max(min, tickMid - PREVIEW_LIFT), max)
})

function anchorTitle(anchor: SessionAnchor): string {
  return anchor.title || t('chat.anchorsAttachments', { count: anchor.attachmentCount })
}

function tickAriaLabel(anchor: SessionAnchor): string {
  return t('chat.anchorsTickAria', { n: anchor.ordinal, total: anchors.value.length, title: anchorTitle(anchor) })
}

function tickBarWidth(anchor: SessionAnchor): string {
  return `${6 + Math.min(12, Math.ceil(anchor.title.length / 4))}px`
}

function rowOpacity(index: number): number {
  return Math.max(0.35, 1 - 0.16 * Math.abs(index - selectedIndex.value))
}

function onTickLeave(index: number) {
  if (pointerTick.value === index) pointerTick.value = -1
}

function onTickBlur(index: number) {
  if (focusTick.value === index) focusTick.value = -1
}

function prefersReducedMotion(): boolean {
  return typeof window !== 'undefined'
    && window.matchMedia?.('(prefers-reduced-motion: reduce)')?.matches === true
}

// ---- jumping and the navigation cursor -----------------------------------

function clearCursor() {
  cursorIndex.value = null
  cursorKey.value = null
}

/** The scroll box's anchor elements, in the same order as `anchors`. */
function anchorNodes(): HTMLElement[] {
  const scrollEl = scrollRef.value
  if (!scrollEl) return []
  return Array.from(scrollEl.querySelectorAll<HTMLElement>('[data-session-anchor]'))
}

function jumpTo(index: number) {
  const anchor = anchors.value[index]
  if (!anchor) return
  cursorIndex.value = index
  cursorKey.value = anchor.key
  stopScroll()
  const scrollEl = scrollRef.value
  if (!scrollEl) return
  const target = anchorNodes()[index]
  if (!target) return
  const scrollRect = scrollEl.getBoundingClientRect()
  const targetRect = target.getBoundingClientRect()
  const top = targetRect.top - scrollRect.top + scrollEl.scrollTop
    - (scrollEl.clientHeight - targetRect.height) / 2
  const maxTop = Math.max(0, scrollEl.scrollHeight - scrollEl.clientHeight)
  const clamped = Math.min(Math.max(0, top), maxTop)
  const behavior: ScrollBehavior = prefersReducedMotion() ? 'auto' : 'smooth'
  if (typeof scrollEl.scrollTo === 'function') scrollEl.scrollTo({ top: clamped, behavior })
  else scrollEl.scrollTop = clamped
}

function choose(index: number) {
  jumpTo(index)
  emit('update:listOpen', false)
}

function stepAnchor(delta: number) {
  const next = highlightedIndex.value + delta
  if (next < 0 || next >= anchors.value.length) return
  jumpTo(next)
}

// ---- measuring the reading line ------------------------------------------

function measureReading(): void {
  const list = anchors.value
  if (!list.length) {
    activeIndex.value = -1
    return
  }
  const scrollEl = scrollRef.value
  if (!scrollEl) {
    activeIndex.value = 0
    return
  }
  const height = scrollEl.clientHeight
  if (height > 0) paneHeight.value = height
  const nodes = anchorNodes()
  if (!nodes.length) {
    activeIndex.value = 0
    return
  }
  const rects = nodes.map((node) => node.getBoundingClientRect())
  // A jsdom mount lays nothing out (all rects zero, no height): keep the
  // first anchor lit without pretending the reading line found the last one.
  const unlaidOut = height === 0
    && rects.every((rect) => rect.top === 0 && rect.height === 0 && rect.bottom === 0)
  if (unlaidOut) {
    activeIndex.value = 0
    return
  }
  const readingLine = scrollEl.getBoundingClientRect().top + height / 2
  const tops = rects.map((rect) => rect.top)
  // An anchor with no element in the DOM yet never wins the reading line.
  for (let i = nodes.length; i < list.length; i += 1) tops.push(Number.POSITIVE_INFINITY)
  activeIndex.value = activeAnchorIndex(tops, readingLine)
}

const hasRaf = typeof requestAnimationFrame === 'function'
let measureFrame = 0

/** One measurement per animation frame, however many scroll events arrive. */
function scheduleMeasure() {
  if (measureFrame) return
  if (hasRaf) {
    measureFrame = requestAnimationFrame(() => {
      measureFrame = 0
      measureReading()
    })
  } else {
    measureFrame = window.setTimeout(() => {
      measureFrame = 0
      measureReading()
    }, 16) as unknown as number
  }
}

function cancelScheduledMeasure() {
  if (!measureFrame) return
  if (hasRaf) cancelAnimationFrame(measureFrame)
  else window.clearTimeout(measureFrame)
  measureFrame = 0
}

// ---- listeners on the scroll box -----------------------------------------

let attachedEl: HTMLElement | null = null
let rootEl: HTMLElement | null = null
let resizeObserver: ResizeObserver | null = null
let observedHeight = 0
let observedWidth = 0
let disposed = false

function onScroll() {
  scheduleMeasure()
}

/** Wheel and touchmove are the reader's own hand: the reading line is back in charge. */
function onUserGesture() {
  clearCursor()
}

function onRootClick(event: MouseEvent) {
  const target = event.target as Element | null
  if (target?.closest?.('.conversation-scroll-button')) clearCursor()
}

function onResize() {
  const el = attachedEl
  if (!el) return
  const height = el.clientHeight
  const width = el.clientWidth
  if (height === observedHeight && width === observedWidth) return
  observedHeight = height
  observedWidth = width
  if (height > 0) paneHeight.value = height
  clearCursor()
  scheduleMeasure()
}

function attachScroll() {
  const el = scrollRef.value ?? null
  if (el === attachedEl) return
  detachScroll()
  if (!el) return
  attachedEl = el
  observedHeight = el.clientHeight
  observedWidth = el.clientWidth
  el.addEventListener('scroll', onScroll, { passive: true })
  el.addEventListener('wheel', onUserGesture, { passive: true })
  el.addEventListener('touchmove', onUserGesture, { passive: true })
  rootEl = (el.closest('[role="log"]') as HTMLElement | null) ?? el.parentElement
  rootEl?.addEventListener('click', onRootClick, true)
  if (typeof ResizeObserver !== 'undefined') {
    resizeObserver = new ResizeObserver(() => onResize())
    resizeObserver.observe(el)
  }
  scheduleMeasure()
}

function detachScroll() {
  const el = attachedEl
  if (el) {
    el.removeEventListener('scroll', onScroll)
    el.removeEventListener('wheel', onUserGesture)
    el.removeEventListener('touchmove', onUserGesture)
  }
  if (rootEl) rootEl.removeEventListener('click', onRootClick, true)
  resizeObserver?.disconnect()
  resizeObserver = null
  rootEl = null
  attachedEl = null
}

// ---- keyboard ------------------------------------------------------------

const SCROLL_KEYS = new Set(['PageUp', 'PageDown', 'Home', 'End', 'ArrowUp', 'ArrowDown', ' '])

function isEditableTarget(target: EventTarget | null): boolean {
  if (!(target instanceof HTMLElement)) return false
  const tag = target.tagName
  return tag === 'INPUT' || tag === 'TEXTAREA' || target.isContentEditable
}

function onKeydown(event: KeyboardEvent) {
  if (isEditableTarget(event.target)) return
  if (listEl.value && event.target instanceof Node && listEl.value.contains(event.target)) return
  if (event.altKey && (event.key === 'ArrowUp' || event.key === 'ArrowDown')) {
    if (props.listOpen) return
    event.preventDefault()
    stepAnchor(event.key === 'ArrowDown' ? 1 : -1)
    return
  }
  if (SCROLL_KEYS.has(event.key) && !event.altKey && !event.ctrlKey && !event.metaKey) clearCursor()
}

function scrollSelectedIntoRow() {
  const row = listEl.value?.querySelectorAll<HTMLElement>('[data-testid="sa-row"]')[selectedIndex.value]
  row?.scrollIntoView?.({ block: 'nearest' })
}

function onListKeydown(event: KeyboardEvent) {
  const total = anchors.value.length
  const key = event.key
  if (key === 'ArrowUp' || key === 'ArrowDown' || key === 'Home' || key === 'End') {
    event.preventDefault()
    event.stopPropagation()
    if (!total) return
    if (key === 'ArrowUp') selectedIndex.value = Math.max(0, Math.min(total - 1, selectedIndex.value) - 1)
    else if (key === 'ArrowDown') selectedIndex.value = Math.min(total - 1, Math.max(0, selectedIndex.value) + 1)
    else if (key === 'Home') selectedIndex.value = 0
    else selectedIndex.value = total - 1
    scrollSelectedIntoRow()
    return
  }
  if (key === 'Enter' || key === ' ' || key === 'Spacebar') {
    event.preventDefault()
    event.stopPropagation()
    if (total) choose(Math.max(0, Math.min(total - 1, selectedIndex.value)))
    return
  }
  if (key === 'Escape' || key === 'Esc') {
    event.preventDefault()
    event.stopPropagation()
    emit('update:listOpen', false)
  }
}

// ---- reactivity ----------------------------------------------------------

watch(() => props.listOpen, (open) => {
  if (!open) return
  selectedIndex.value = Math.max(0, highlightedIndex.value)
  void nextTick(() => {
    if (disposed) return
    listEl.value?.focus()
    scrollSelectedIntoRow()
  })
})

watch(() => props.messages, async () => {
  await nextTick()
  if (disposed) return
  measureReading()
  // Only a chosen anchor whose identity or slot moved gives the cursor up: a
  // newer turn appended at the tail keeps the same key in the same slot and
  // keeps its highlight, an earlier page or a replaced transcript clears it.
  if (cursorIndex.value != null && (anchors.value[cursorIndex.value]?.key ?? null) !== cursorKey.value) {
    clearCursor()
  }
})

watch(scrollRef, () => attachScroll(), { flush: 'post' })

onMounted(() => {
  attachScroll()
  window.addEventListener('keydown', onKeydown)
  scheduleMeasure()
})

onUnmounted(() => {
  disposed = true
  cancelScheduledMeasure()
  detachScroll()
  window.removeEventListener('keydown', onKeydown)
})

defineExpose({ jumpTo })
</script>

<template>
  <div class="sa-layer">
    <!-- The tick rail: one tick per prompt, a window of them when the list is
         longer than the pane has room for. -->
    <div
      v-if="anchors.length >= 2 && paneHeight >= 120"
      class="sa-rail"
      data-testid="sa-rail"
    >
      <button
        v-for="tick in visibleTicks"
        :key="tick.anchor.key"
        type="button"
        class="sa-tick"
        data-testid="sa-tick"
        :class="{ 'sa-tick--active': tick.index === highlightedIndex, 'sa-tick--hover': tick.index === hoverIndex }"
        :style="{ '--sa-tick-width': tickBarWidth(tick.anchor) }"
        :aria-label="tickAriaLabel(tick.anchor)"
        @click="jumpTo(tick.index)"
        @mouseenter="pointerTick = tick.index"
        @mouseleave="onTickLeave(tick.index)"
        @focus="focusTick = tick.index"
        @blur="onTickBlur(tick.index)"
      >
        <span class="sa-tick-bar" aria-hidden="true" />
      </button>
    </div>

    <!-- The preview card of the tick under the pointer or the keyboard's focus. -->
    <div
      v-if="previewAnchor"
      class="sa-preview"
      data-testid="sa-preview"
      :style="{ top: `${previewTop}px` }"
    >
      <div class="sa-preview-title">{{ anchorTitle(previewAnchor) }}</div>
      <div v-if="previewAnchor.reply || previewAnchor.prompt" class="sa-preview-body">
        {{ previewAnchor.reply || previewAnchor.prompt }}
      </div>
      <div class="sa-preview-meta">
        <span>{{ t('chat.anchorsMeta', { n: previewAnchor.ordinal, total: anchors.length }) }}</span>
        <span v-if="previewAnchor.attachmentCount">{{ t('chat.anchorsAttachments', { count: previewAnchor.attachmentCount }) }}</span>
      </div>
    </div>

    <!-- The prompt list: a corner panel over the thread, closed by a click
         anywhere outside or by Escape. -->
    <div
      v-if="listOpen"
      class="sa-backdrop"
      data-testid="sa-backdrop"
      @pointerdown="emit('update:listOpen', false)"
    />
    <div
      v-if="listOpen"
      ref="listEl"
      class="sa-list"
      data-testid="sa-list"
      role="listbox"
      :aria-label="t('chat.anchorsListAria')"
      tabindex="-1"
      @keydown="onListKeydown"
    >
      <div class="sa-list-head">
        <span class="sa-list-heading">{{ t('chat.anchors') }}</span>
        <span class="sa-list-counter">{{ highlightedIndex + 1 }}/{{ anchors.length }}</span>
      </div>
      <button
        v-if="canLoadOlder"
        type="button"
        class="sa-load-older"
        data-testid="anchors-load-older"
        :disabled="loadingOlder"
        @click="emit('load-older')"
      >
        {{ loadingOlder ? t('chat.anchorsOlderLoading') : t('chat.anchorsLoadOlder') }}
      </button>
      <div class="sa-rows">
        <button
          v-for="(anchor, i) in anchors"
          :key="anchor.key"
          type="button"
          class="sa-row"
          :class="{ 'sa-row--selected': i === selectedIndex }"
          data-testid="sa-row"
          role="option"
          :aria-selected="i === selectedIndex"
          @mouseenter="selectedIndex = i"
          @click="choose(i)"
        >
          <span class="sa-row-title" :style="{ opacity: rowOpacity(i) }">{{ anchorTitle(anchor) }}</span>
          <span
            class="sa-row-tick"
            :class="{ 'sa-row-tick--on': i === highlightedIndex || i === selectedIndex }"
            aria-hidden="true"
          />
        </button>
      </div>
    </div>
  </div>
</template>

<style scoped>
/* The layer covers the Conversation without ever taking a click from the
   thread beneath it: only its own controls sit in the pointer's way. */
.sa-layer {
  position: absolute;
  inset: 0;
  z-index: 20;
  pointer-events: none;
  color: var(--forebrain-text);
  font-size: 12px;
  line-height: 1.5;
}

.sa-rail {
  position: absolute;
  left: 2px;
  top: 50%;
  transform: translateY(-50%);
  display: flex;
  flex-direction: column;
  gap: 9px;
  width: 22px;
  pointer-events: none;
}

.sa-tick {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  width: 22px;
  height: 11px;
  padding: 0;
  border: 0;
  background: transparent;
  cursor: pointer;
  pointer-events: auto;
}

.sa-tick-bar {
  display: block;
  width: var(--sa-tick-width, 6px);
  height: 1px;
  border-radius: 1px;
  background: var(--forebrain-muted-text);
  opacity: 0.55;
  transition: width 0.12s ease, height 0.12s ease, opacity 0.12s ease, background-color 0.12s ease;
}

.sa-tick--hover .sa-tick-bar,
.sa-tick--active .sa-tick-bar {
  width: 20px;
  height: 2px;
  opacity: 1;
  background: var(--forebrain-text);
}

.sa-tick:focus-visible {
  outline: 1px solid var(--forebrain-brand-1);
  outline-offset: 1px;
  border-radius: 3px;
}

.sa-preview {
  position: absolute;
  left: 30px;
  width: 280px;
  padding: 12px 14px;
  border: 1px solid var(--forebrain-divider);
  border-radius: 12px;
  background: var(--forebrain-surface);
  box-shadow: var(--forebrain-shadow-pop);
  pointer-events: auto;
  transition: opacity 0.12s ease;
}

.sa-preview-title {
  display: -webkit-box;
  overflow: hidden;
  font-size: 13px;
  font-weight: 600;
  color: var(--forebrain-text);
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
}

.sa-preview-body {
  display: -webkit-box;
  overflow: hidden;
  margin-top: 4px;
  color: var(--forebrain-text-2);
  -webkit-line-clamp: 4;
  -webkit-box-orient: vertical;
}

.sa-preview-meta {
  display: flex;
  gap: 8px;
  margin-top: 8px;
  color: var(--forebrain-muted-text);
  font-size: 11px;
}

.sa-backdrop {
  position: absolute;
  inset: 0;
  pointer-events: auto;
}

.sa-list {
  position: absolute;
  top: 8px;
  right: 8px;
  display: flex;
  flex-direction: column;
  width: min(380px, calc(100% - 16px));
  max-height: min(60vh, 520px);
  overflow-y: auto;
  padding: 8px;
  border: 1px solid var(--forebrain-divider);
  border-radius: 12px;
  background: var(--forebrain-surface);
  box-shadow: var(--forebrain-shadow-pop);
  outline: none;
  pointer-events: auto;
}

.sa-list-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 2px 6px 8px;
}

.sa-list-heading {
  font-weight: 600;
}

.sa-list-counter {
  color: var(--forebrain-muted-text);
  font-variant-numeric: tabular-nums;
}

.sa-load-older {
  margin: 0 0 6px;
  padding: 6px 8px;
  border: 1px solid var(--forebrain-divider);
  border-radius: 8px;
  background: transparent;
  color: var(--forebrain-brand-1);
  font-size: 12px;
  text-align: left;
  cursor: pointer;
}

.sa-load-older:hover:not(:disabled) {
  background: var(--forebrain-brand-soft);
}

.sa-load-older:disabled {
  color: var(--forebrain-muted-text);
  cursor: default;
}

.sa-rows {
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.sa-row {
  display: flex;
  align-items: center;
  gap: 10px;
  width: 100%;
  padding: 6px;
  border: 0;
  border-radius: 8px;
  background: transparent;
  color: var(--forebrain-text);
  text-align: left;
  cursor: pointer;
}

.sa-row:hover,
.sa-row--selected {
  background: var(--forebrain-brand-soft);
}

.sa-row-title {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.sa-row--selected .sa-row-title {
  font-weight: 600;
}

.sa-row-tick {
  flex: none;
  display: block;
  width: 8px;
  height: 1.5px;
  border-radius: 1px;
  background: var(--forebrain-muted-text);
}

.sa-row-tick--on {
  width: 20px;
  height: 2px;
  background: var(--forebrain-text);
}

/* A narrow pane (the web's narrowest window, the VS Code side bar) hides the
   rail; the top bar's button and Alt+↑/↓ still reach every anchor. */
@media (max-width: 899px) {
  .sa-rail {
    display: none;
  }
}

@media (prefers-reduced-motion: reduce) {
  .sa-tick-bar,
  .sa-preview {
    transition: none;
  }
}
</style>
