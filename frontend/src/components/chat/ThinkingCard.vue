<template>
  <!-- The prototype's .think, drawn with the library's own reasoning card: a
       caption that folds the prose away, closed until asked. -->
  <Reasoning :default-open="false" class="think" data-testid="thinking-card">
    <ReasoningTrigger class="think-l">
      <ChevronRight class="think-chev" aria-hidden="true" />
      <span>{{ thinkingBlockLabel(props.block, t) }}</span>
    </ReasoningTrigger>
    <ReasoningContent :content="props.block.text.trim()" class="think-body" />
  </Reasoning>
</template>

<script setup lang="ts">
/**
 * The thinking block, as the prototype's .think draws it: one caption line that
 * names the block and how long the model thought, and the reasoning itself only
 * once the reader asks for it.
 *
 * It is the library's Reasoning card (`@repo/elements/reasoning`) with this
 * surface's words and this design's metrics — the fold, the state and the
 * content are the component's, not a second implementation of them.
 */
import { ChevronRight } from 'lucide-vue-next'
import { Reasoning, ReasoningContent, ReasoningTrigger } from '@repo/elements/reasoning'
import { useI18n } from '@/locales'
import { thinkingBlockLabel, type TimelineBlock } from '@/composables/useChatStream'

const props = defineProps<{ block: Extract<TimelineBlock, { kind: 'thinking' }> }>()

const { t } = useI18n()
</script>

<style scoped>
/* The compact activity line's thinking row (owner 2026-12-22): a quiet 22px
   caption line — no box of its own (the line's node is the mark), and the
   reasoning itself the panel once the reader opens it. */
.think {
  margin-bottom: 0;
  border: 0;
  border-radius: 0;
  padding: 0;
}

.think-l {
  width: 100%;
  min-height: 22px;
  gap: 6px;
  padding: 2px 0;
  font-size: 11.5px;
  color: var(--forebrain-muted-text);
  text-align: left;
}

.think-l:hover {
  color: var(--forebrain-text-2);
}

/* The fold marker: a 12px chevron, turned down when open — the trigger carries
   the state, so the marker needs no JavaScript. */
.think-chev {
  width: 12px;
  height: 12px;
  flex: none;
  opacity: 0.65;
  transition: transform 0.15s ease, opacity 0.15s ease;
}

.think-l:hover .think-chev {
  opacity: 1;
}

/* On a touch screen the compact row grows back to a tappable 32px. */
@media (pointer: coarse) {
  .think-l {
    min-height: 32px;
  }
}

.think-l[data-state="open"] .think-chev {
  transform: rotate(90deg);
}

/* The body is the reasoning verbatim, drawn as the row's one panel
   (prototype .al-run > .think > p): reversed to the page surface so it reads
   as a panel on the fold's block. */
.think-body {
  margin: 2px 0 4px;
  padding: 8px 10px;
  border: 1px solid var(--forebrain-divider);
  border-radius: 8px;
  background: var(--forebrain-page-bg);
  font-size: 11.5px;
  line-height: 1.65;
  color: var(--forebrain-message-text-2, var(--forebrain-muted-text));
}

/* The markdown renderer paints its own root with its theme's foreground, so
   the body's ink must be named there too. */
.think-body :deep(.stream-markdown) {
  color: var(--forebrain-message-text-2, var(--forebrain-muted-text));
}

.think-body :deep([data-stream-markdown="paragraph"]) {
  margin-bottom: 6px;
}

.think-body :deep([data-stream-markdown="paragraph"]:last-child) {
  margin-bottom: 0;
}
</style>
