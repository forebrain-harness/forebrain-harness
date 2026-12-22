<template>
  <!-- A background process's exit note as a step on the activity line (plan
       563): the quiet terminal mark is its node, the same card the conversation
       and the subagent view both draw is its body. -->
  <ChainOfThoughtStep class="activity-step process-exit-step">
    <template #icon>
      <span class="process-exit-node" aria-hidden="true"><Terminal /></span>
    </template>
    <ProcessExitCard
      :body="body"
      :failed="failed"
      :exit-code="exitCode"
      :exit-signal="exitSignal"
    />
  </ChainOfThoughtStep>
</template>

<script setup lang="ts">
/** One process exit note as an activity-line step: shared by the conversation
 *  turn and the subagent view so the node and the card are one implementation. */
import { Terminal } from 'lucide-vue-next'
import { ChainOfThoughtStep } from '@repo/elements/chain-of-thought'
import ProcessExitCard from '@/components/chat/ProcessExitCard.vue'

defineProps<{
  body: string
  failed: boolean
  exitCode?: number
  exitSignal?: number
}>()
</script>

<style scoped>
/* The same library step under the activity-step class: the compact 14px node
   column and 8px gap, with the card's own margins given back to the line. */
.process-exit-step {
  gap: 8px;
  animation: none;
  min-width: 0;
}

.process-exit-step :deep(.flex-1) {
  min-width: 0;
}

.process-exit-node {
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
  color: var(--forebrain-muted-text);
}

.process-exit-node :deep(svg) {
  width: 11px;
  height: 11px;
  stroke-width: 2;
}

.process-exit-step :deep(.process-exit) {
  margin: 0;
}
</style>
