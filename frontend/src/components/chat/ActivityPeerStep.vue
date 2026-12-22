<template>
  <!-- A letter another agent wrote to this conversation (plan 563): a step on
       the turn's activity line whose node is the sender's identity block. The
       geometry is the one the subagent view already drew — extracted here so
       both surfaces own one node, never a second mark in the card's header. -->
  <ChainOfThoughtStep class="activity-step letter-step">
    <template #icon>
      <PeerMark
        :mark="mark ?? ''"
        :tone="tone ?? 0"
        :name="fromName"
        :kind="markKind"
      />
    </template>
    <PeerMessageCard
      :data-peer-landing="landingId"
      :from-name="fromName"
      :mark="mark"
      :tone="tone"
      :body="body"
      :content="content"
      :kind="kind"
      :same-tree="sameTree"
      :created-at="createdAt"
    />
  </ChainOfThoughtStep>
</template>

<script setup lang="ts">
/** One peer letter as a step on an activity line: the sender's identity block
 *  is the node, and the card's own header mark steps out so the letter is
 *  drawn once. Used by the conversation turn and by the subagent view. */
import { computed } from 'vue'
import { ChainOfThoughtStep } from '@repo/elements/chain-of-thought'
import PeerMark from '@/components/chat/PeerMark.vue'
import PeerMessageCard from '@/components/chat/PeerMessageCard.vue'

const props = withDefaults(defineProps<{
  fromName?: string
  mark?: string
  tone?: number
  body?: string
  content?: string
  kind?: string
  sameTree?: boolean
  createdAt?: number
  /** The web page's landing hook for a just-released held letter. */
  landingId?: string
}>(), { fromName: '', mark: '', tone: 0, body: '', content: '', kind: '', sameTree: false, createdAt: undefined, landingId: undefined })

/** A subagent's name carries its parent's prefix (the drawer's rule). */
const markKind = computed(() => (props.fromName ?? '').includes('.') ? 'sub' : 'agent')
</script>

<style scoped>
/* The prototype's .step>.pm + .step .letter: the sender's identity block is
   the node, so the card's own header block steps out and the body's rule
   starts at the column. The step metrics are the activity step's own
   (ActivityStep.vue). */
.letter-step {
  gap: 12px;
  animation: none;
  min-width: 0;
}

.letter-step :deep(.flex-1) {
  min-width: 0;
}

.letter-step :deep(.peer-letter) {
  margin: 0;
}

/* The peer mark is a node, not part of the card: it paints above the line. */
.letter-step :deep(.peer-mark) {
  position: relative;
  z-index: 1;
}

.letter-step :deep(.peer-letter .who .peer-mark) {
  display: none;
}

.letter-step :deep(.peer-letter .text) {
  margin-left: 0;
  padding-left: 14px;
  font-size: 14px;
}
</style>
