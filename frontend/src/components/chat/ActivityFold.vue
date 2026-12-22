<template>
  <!-- The turn's process behind one handle (owner 2026-11-28, design sheet
       plans/WEB_REDESIGN_AND_GATEWAY_ACCESS/activity-fold-preview.html;
       plan 563 quieted the closed row). The handle is the run's own worked
       line, moved from the tail of the turn to its head: the seal where the
       closing rule used to be, the same segments, then the disclosure mark.
       Closed it is one transparent row on the page; open it lets the activity
       line down on its own quiet surface. -->
  <Collapsible
    class="activity-fold"
    :class="[`activity-fold--${state}`, { 'is-open': open }]"
    :open="open"
    :data-state="state"
    data-testid="activity-fold"
    @update:open="onUpdate"
  >
    <CollapsibleTrigger as-child>
      <RunWorkedLine
        as="button"
        type="button"
        class="fold-h"
        :class="{ 'is-open': open }"
        :line="headerLine"
        :aria-label="ariaName"
        test-id="activity-fold-handle"
      >
        <template #lead>
          <span class="fold-seal" aria-hidden="true"><BrandMark :size="16" /></span>
        </template>
        <template #tail>
          <ChevronRight class="fold-chev" aria-hidden="true" />
        </template>
      </RunWorkedLine>
    </CollapsibleTrigger>
    <!-- The cards stay mounted while the fold is closed, as the design sheet
         draws it: closing retracts the line, it does not throw the turn's work
         away. Find-in-page and a reload see the same transcript either way; the
         closed content is inert so no control inside it takes focus. -->
    <CollapsibleContent class="fold-b" force-mount :inert="!open ? '' : undefined" :aria-hidden="!open ? 'true' : undefined">
      <div class="fold-clip"><slot /></div>
    </CollapsibleContent>
  </Collapsible>
</template>

<script setup lang="ts">
/**
 * The fold a turn's work hangs behind. It owns only the handle and the open
 * state: the line inside is the surface's own ActivityLine, unchanged, so a
 * card reads the same wherever it is drawn.
 *
 * Open while the turn runs, waits on the reader, or ended in failure, closed
 * once it settles — unless the reader opened it by hand, in which case
 * settling leaves it alone. Nothing a reader chose to look at is taken away by
 * a state change, and a gate asking for a decision is never behind a closed
 * fold.
 */
import { computed, ref, watch } from 'vue'
import { ChevronRight } from 'lucide-vue-next'
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '@repo/shadcn-vue/components/ui/collapsible'
import BrandMark from '@/components/BrandMark.vue'
import RunWorkedLine from './RunWorkedLine.vue'
import { workedLineText, type WorkedLine } from '@/composables/useChatStream'
import { useI18n } from '@/locales'

/** What the turn is doing, in the words the call cards already use. */
export type FoldState = 'done' | 'running' | 'awaiting' | 'error' | 'canceled'

const props = withDefaults(defineProps<{
  /** The run's own worked line: duration, checklist, finish time. */
  line?: WorkedLine
  state?: FoldState
}>(), { state: 'done' })

const { t } = useI18n()

/** The states a turn opens on by itself: it runs, waits on the reader, or
 *  shows the failure that ended it. A settled turn folds away. */
const opensByState = (state: FoldState) => state === 'running' || state === 'awaiting' || state === 'error'

const open = ref(opensByState(props.state))
/** The reader opened it during this run: the finish must not close it again. */
const readerOpened = ref(false)

function onUpdate(next: boolean) {
  open.value = next
  if (next && opensByState(props.state)) readerOpened.value = true
}

watch(() => props.state, (next, prev) => {
  if (opensByState(next)) {
    // A gate the reader must answer, or a failure, opens the turn: the
    // decision and the error are never behind a closed fold.
    open.value = true
    if (!opensByState(prev)) readerOpened.value = false
    return
  }
  if (opensByState(prev) && !readerOpened.value) open.value = false
})

/**
 * The header always says something: the run's own worked line once it has one,
 * the state's own word while it is still running or waiting, so the handle is
 * never an empty button.
 */
const headerLine = computed<WorkedLine>(() => {
  if (props.line?.label) return props.line
  const words: Record<FoldState, string> = {
    done: t('chat.toolStatusDone'),
    running: t('chat.toolStatusRunning'),
    awaiting: t('chat.toolStatusAwaiting'),
    error: t('chat.toolStatusError'),
    canceled: t('chat.toolStatusCanceled'),
  }
  return { label: words[props.state] }
})

const ariaName = computed(() => workedLineText(headerLine.value))
</script>

<style scoped>
/* Closed (plan 563): one transparent row on the page — no surface, no bleed,
   no padding. Open: the restrained alt surface with the 12px bleed the compact
   block gave it (owner 2026-12-22). --activity-surface is what the line's
   nodes paint with to hide the rail behind them. */
.activity-fold {
  --activity-surface: transparent;
  min-width: 0;
  background: transparent;
  border-radius: 10px;
  margin: 0;
  padding: 0;
}

.activity-fold.is-open {
  --activity-surface: var(--forebrain-bg-alt);
  background: var(--forebrain-bg-alt);
  margin: 0 -12px;
  padding: 2px 12px 6px;
}

/* The handle: the worked line's own metrics, on a row the reader can click. */
.fold-h {
  width: 100%;
  min-height: 30px;
  padding-right: 2px;
  border: 0;
  border-radius: 8px;
  background: transparent;
  cursor: pointer;
  text-align: left;
  transition: background 0.15s ease;
}

.fold-h:hover {
  background: var(--forebrain-bg-alt);
}

/* On the block, pointing at the handle inverts to the page surface. */
.activity-fold.is-open .fold-h:hover {
  background: var(--forebrain-bg);
}

.fold-h:focus-visible {
  outline: 2px solid var(--forebrain-focus-border);
  outline-offset: -2px;
}

/* The handle reads as one quiet status line: UI type, not monospace, and no
   trailing rule stretching to the chevron. */
.fold-h :deep(.worked-rule) {
  display: none;
}

.fold-h :deep(.worked-label),
.fold-h :deep(.worked-time),
.fold-h :deep(.font-mono) {
  font-family: var(--forebrain-ui-font);
}

/* The label is the one segment the reader reads first; the rest stay quiet. */
.fold-h :deep(.worked-label) {
  color: var(--forebrain-text-2);
}

.activity-fold--running .fold-h :deep(.worked-label) {
  color: var(--forebrain-brand-1);
}

.activity-fold--awaiting .fold-h :deep(.worked-label) {
  color: var(--forebrain-warning);
}

.activity-fold--error .fold-h :deep(.worked-label) {
  color: var(--forebrain-danger);
}

.fold-seal {
  position: relative;
  display: block;
  width: 16px;
  height: 16px;
  flex: none;
}

.fold-seal :deep(.brand-mark) {
  display: block;
}

/* While the turn runs the seal carries a breathing ring: the state is drawn,
   not written a second time. */
.activity-fold--running .fold-seal::after {
  content: '';
  position: absolute;
  inset: -3px;
  border-radius: 9px;
  border: 1.5px solid var(--forebrain-brand-border);
  animation: fold-breathe 1.6s ease-in-out infinite;
}

@keyframes fold-breathe {
  0%, 100% { opacity: 0.35; }
  50% { opacity: 1; }
}

.fold-chev {
  width: 14px;
  height: 14px;
  flex: none;
  margin-left: auto;
  transition: transform 0.18s cubic-bezier(0.2, 0.7, 0.2, 1);
}

.fold-h.is-open .fold-chev {
  transform: rotate(90deg);
}

.fold-b {
  display: grid;
  grid-template-rows: 0fr;
  transition: grid-template-rows 0.18s cubic-bezier(0.2, 0.7, 0.2, 1);
}

.fold-b[hidden] {
  display: grid;
}

.activity-fold.is-open .fold-b {
  grid-template-rows: 1fr;
}

.fold-clip {
  overflow: hidden;
  min-height: 0;
}

@media (prefers-reduced-motion: reduce) {
  .fold-chev,
  .fold-b,
  .fold-h {
    transition: none;
  }

  .activity-fold--running .fold-seal::after {
    animation: none;
  }
}
</style>
