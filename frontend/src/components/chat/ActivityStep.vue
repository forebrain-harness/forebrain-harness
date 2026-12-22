<template>
  <!-- One step on the compact activity line (owner 2026-12-22): the node at
       x=7px says what this card is, and the card hangs 22px in from the line
       (14px node + 8px gap), lining up with the fold handle's label. The
       library's ChainOfThoughtStep draws the line itself; only the step's own
       metrics are set here. -->
  <ChainOfThoughtStep class="activity-step" :class="`activity-step--${stepKind}`">
    <template #icon>
      <!-- say: the brand mark — the assistant is speaking (.al-say > .al-me).
           sub-say: the robot — a subagent is speaking (.al-say > .al-sub).
           think: the brain, in the quiet grey.
           todo: the checklist, in the brand tint.
           subagent: the robot, in the brand tint.
           A call's state is its node (statusOf the card); an approval's
           settled line carries no node at all (node: null). -->
      <BrandMark v-if="node === 'say'" class="activity-node activity-node--say" :size="14" aria-hidden="true" />
      <span v-else-if="node === 'sub-say' || node === 'subagent'" class="activity-node activity-node--sub" role="img" :aria-label="nodeLabel">
        <Bot aria-hidden="true" />
      </span>
      <span v-else-if="node === 'think'" class="activity-node activity-node--think" role="img" :aria-label="nodeLabel">
        <Brain aria-hidden="true" />
      </span>
      <span v-else-if="node === 'todo'" class="activity-node activity-node--todo" role="img" :aria-label="nodeLabel">
        <ListChecks aria-hidden="true" />
      </span>
      <ToolStatusBadge v-else-if="statusNode" variant="node" :status="statusNode.status" :label="nodeLabel" />
    </template>
    <slot />
  </ChainOfThoughtStep>
</template>

<script setup lang="ts">
/**
 * One step of the activity line: its node (what the card is) and the card
 * itself. It is the library's ChainOfThoughtStep with the prototype's node
 * set — the states and their colours are the library's own
 * ToolStatusBadge drawn as the node (variant "node"), the speaking marks are
 * this app's.
 */
import { computed } from 'vue'
import { Bot, Brain, ListChecks } from 'lucide-vue-next'
import { ChainOfThoughtStep } from '@repo/elements/chain-of-thought'
import { ToolStatusBadge } from '@repo/elements/tool'
import BrandMark from '@/components/BrandMark.vue'
import { useI18n } from '@/locales'

/** The state vocabulary a call's node carries (ToolCallCard's statusOf). */
export type ToolCardStatus = 'running' | 'awaiting' | 'done' | 'denied' | 'canceled' | 'error'

/** What the step's node is: a mark, a call's state, or nothing at all. */
export type ActivityNode = 'say' | 'sub-say' | 'think' | 'todo' | 'subagent' | { status: ToolCardStatus } | null

const props = defineProps<{
  node: ActivityNode
}>()

const { t } = useI18n()

const statusNode = computed(() => (props.node && typeof props.node === 'object' ? props.node : null))

const stepKind = computed(() => (typeof props.node === 'string' ? props.node : statusNode.value ? 'status' : 'none'))

/**
 * The node's name for a reader who cannot see it: the state's own word for a
 * call (the clock says it is waiting on the reader, not what it will do — the
 * head carries that), what the mark stands for otherwise.
 */
const nodeLabel = computed(() => {
  if (statusNode.value) {
    const words: Record<ToolCardStatus, string> = {
      running: t('chat.toolStatusRunning'),
      awaiting: t('chat.toolStatusAwaiting'),
      done: t('chat.toolStatusDone'),
      denied: t('chat.toolStatusDenied'),
      canceled: t('chat.toolStatusCanceled'),
      error: t('chat.toolStatusError'),
    }
    return words[statusNode.value.status]
  }
  if (props.node === 'think') return t('chat.thinkingBlock')
  if (props.node === 'todo') return t('chat.updatedPlan')
  if (props.node === 'say') return t('brand.name')
  return t('chat.subagentDrawer')
})
</script>

<style scoped>
/* The card hangs 22px in from the line: the 14px node column plus 8px,
   the same inset the fold handle's label starts at. The step is a grid item
   with a flex column inside — both default to min-width:auto, which lets a
   long head widen the whole line instead of cutting; the column may shrink to
   the room it actually has. */
.activity-step {
  gap: 8px;
  animation: none;
  min-width: 0;
}

.activity-step :deep(.flex-1) {
  min-width: 0;
}

/* The node column is the compact line's fixed 14px: a status node is 14px
   like the marks, and a node-less step keeps the column so every card hangs
   22px in from the line. */
.activity-step :deep([data-slot='chain-of-thought-icon']) {
  width: 14px;
  flex: none;
}

/* A node is a bare 14px glyph on a patch of the surface it sits on (the patch
   hides the line behind it). It sits 2px into the icon column so its centre
   lines up with the first line of the row (owner 2026-12-22). */
.activity-node {
  position: relative;
  z-index: 1;
  width: 14px;
  height: 14px;
  margin-top: 2px;
  box-sizing: border-box;
  border-radius: 50%;
  display: grid;
  place-items: center;
  background: var(--activity-surface, var(--forebrain-bg));
}

.activity-node :deep(svg.lucide) {
  width: 11px;
  height: 11px;
  stroke-width: 2;
}

/* A call's status node (ToolStatusBadge, variant "node") sits in the same
   column and takes the same 2px offset as the marks above it. */
.activity-step :deep(.tool-status--node) {
  margin-top: 2px;
}

/* A subagent's mark: the robot in the brand colour, no disc. */
.activity-node--sub {
  color: var(--forebrain-brand-1);
}

/* A thought is the quiet grey mark. */
.activity-node--think {
  color: var(--forebrain-muted-text);
}

/* The todo list is the brand's own mark. */
.activity-node--todo {
  color: var(--forebrain-brand-1);
}

/* The brand mark speaks for the assistant itself; its fill is the brand's. */
.activity-node--say :deep(.mk-fill) {
  fill: var(--brand-mark-fill);
}

.activity-node--say :deep(.mk-glyph) {
  fill: #ffffff;
}
</style>
