<template>
  <!-- What the decision turns on, inside one padded panel: the model's reason
       leads in the primary text ink, the remaining fact lines follow in the
       secondary ink, and a patch/note keeps the diff and scroll panels every
       card shares. Renders nothing when the family has no facts to show. -->
  <div v-if="hasContent" class="gate-facts-panel">
    <button
      v-if="requester && canOpenAgent"
      type="button"
      class="gate-requester block max-w-full truncate text-left text-xs text-[var(--forebrain-text-2)] hover:text-[var(--forebrain-brand-1)] disabled:pointer-events-none"
      :disabled="!action.agentId"
      @click="action.agentId && emit('open-agent', action.agentId)"
    >{{ requester }}</button>
    <div v-else-if="requester" class="gate-requester truncate text-xs text-[var(--forebrain-text-2)]">{{ requester }}</div>
    <div v-if="gate.facts.facts.length" class="facts">
      <div
        v-for="(fact, index) in gate.facts.facts"
        :key="`${action.id}-fact-${index}`"
        class="fact"
        :class="{ 'fact-rationale': gate.facts.rationale !== undefined && index === 0 && fact === gate.facts.rationale }"
        data-testid="approval-gate-fact"
      >{{ fact }}</div>
    </div>
    <!-- A note bound for memory is a document: prose size, its own scroll. -->
    <div v-if="gate.facts.bodyMarkdown" class="memo" data-testid="approval-gate-body">
      <MessageResponse :content="gate.facts.bodyMarkdown" />
    </div>
    <FileChangeList v-if="gate.facts.patchFiles?.length" :files="gate.facts.patchFiles" />
    <DiffBlock v-if="diffRows.length" :rows="diffRows" :max-height="240" data-testid="approval-gate-diff" />
  </div>
</template>

<script setup lang="ts">
/**
 * The facts panel of a waiting call's card: what the decision turns on, kept
 * inside one padded container so no line ever touches the card's border. The
 * facts and their shapes come from approvalGates; the diff is the one row
 * component every card shares (DiffBlock), so an approval's preview reads
 * exactly like the settled call's diff would.
 */
import { computed } from 'vue'
import { MessageResponse } from '@repo/elements/message'
import type { ApprovalFacts } from '@/lib/approvalGates'
import type { ActionRow } from '@/composables/usePendingActions'
import DiffBlock from './DiffBlock.vue'
import FileChangeList from './FileChangeList.vue'

const props = withDefaults(defineProps<{
  /** The pending action this panel describes. */
  action: ActionRow
  /** The action's family, facts, and question (`approvalGate`). */
  gate: { facts: ApprovalFacts; question: string }
  /** Who is blocked on this approval, when a subagent raised it. */
  requester?: string
  /** Whether the requester line can open that subagent's own view. */
  canOpenAgent?: boolean
}>(), { requester: '', canOpenAgent: false })

const emit = defineEmits<{ (e: 'open-agent', agentId: string): void }>()

// Forty rows is the most one approval asks anyone to read; past that the diff
// scrolls inside its panel instead of growing the card.
const diffRows = computed(() => (props.gate.facts.diff ?? []).slice(0, 40))

const hasContent = computed(() => Boolean(
  props.requester ||
  props.gate.facts.facts.length ||
  props.gate.facts.bodyMarkdown ||
  props.gate.facts.patchFiles?.length ||
  diffRows.value.length,
))
</script>

<style scoped>
.gate-facts-panel {
  display: grid;
  gap: 8px;
  min-width: 0;
  padding: 12px 14px;
  background: var(--forebrain-page-bg);
}

/* The prototype's fact voice (12.5px, secondary ink, anywhere-wrapping so a
   long identifier breaks instead of being cut); the model's own reason leads. */
.facts {
  display: grid;
  gap: 4px;
  font-size: 12.5px;
  line-height: 1.6;
  color: var(--forebrain-text-2);
  overflow-wrap: anywhere;
}

.fact-rationale {
  color: var(--forebrain-text);
}

/* A note bound for memory: prose size, its own scroll, a fading bottom edge. */
.memo {
  border-left: 2px solid var(--forebrain-divider-strong);
  padding: 1px 0 1px 12px;
  max-height: 160px;
  overflow: auto;
  font-size: 13px;
  line-height: 1.6;
  -webkit-mask-image: linear-gradient(#000 calc(100% - 20px), transparent);
  mask-image: linear-gradient(#000 calc(100% - 20px), transparent);
}

.gate-requester {
  margin: 0;
}
</style>
