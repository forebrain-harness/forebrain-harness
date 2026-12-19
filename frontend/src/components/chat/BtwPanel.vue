<script setup lang="ts">
/**
 * The /btw panel (plan 542): a side question asked beside the conversation and
 * the answer the engine gave, above the composer — the same place the terminal
 * draws it, for the same reason: it belongs to the conversation without being
 * part of it, so it never enters the thread. The web page and the VS Code
 * panel mount the same component on the same store (useSideQuestions).
 *
 * The panel only draws; asking, clearing and moving between questions are the
 * store's, so a test drives the one and reads the other.
 */
import { computed } from 'vue'
import { Copy, Lightbulb, Trash2, X } from 'lucide-vue-next'
import { Button } from '@repo/shadcn-vue/components/ui/button'
import { MessageResponse } from '@repo/elements/message'
import { useI18n } from '@/locales'
import type { SideQuestions } from '@/composables/useSideQuestions'

/** How many earlier questions are listed above the one on screen. */
const BTW_EARLIER = 5

const props = defineProps<{ store: SideQuestions }>()
const { t } = useI18n()

const state = computed(() => props.store.state)
const entries = computed(() => props.store.entries.value)
const current = computed(() => props.store.current.value)
/** The earlier questions above the one on screen, newest first, then how
 *  many more are not listed. */
const earlier = computed(() => entries.value.slice(state.value.view + 1, state.value.view + 1 + BTW_EARLIER))
const earlierCount = computed(() => Math.max(0, entries.value.length - (state.value.view + 1) - BTW_EARLIER))
const canCopy = computed(() => !!current.value && !!current.value.answer && !current.value.pending && !current.value.notice)
</script>

<template>
  <section
    v-if="state.open"
    class="btw-panel mb-2 rounded-lg border px-3 py-2 text-[13px]"
    role="region"
    :aria-label="t('chat.btw.title')"
    data-testid="btw-panel"
  >
    <header class="flex items-center gap-2">
      <Lightbulb class="size-4 shrink-0" aria-hidden="true" />
      <b class="shrink-0">{{ t('chat.btw.title') }}</b>
      <span v-if="state.view > 0" class="btw-panel-dim" data-testid="btw-newer">(+{{ state.view }} {{ t('chat.btw.newer') }})</span>
      <span class="min-w-0 flex-1" />
      <Button
        v-if="entries.length > 1"
        type="button"
        class="forebrain-btn forebrain-btn-ghost h-7 shrink-0 px-2 text-[12px]"
        :title="t('chat.btw.earlier')"
        :aria-label="t('chat.btw.earlier')"
        data-testid="btw-earlier"
        @click="store.show(1)"
      >
        ←
      </Button>
      <Button
        v-if="state.view > 0"
        type="button"
        class="forebrain-btn forebrain-btn-ghost h-7 shrink-0 px-2 text-[12px]"
        :title="t('chat.btw.later')"
        :aria-label="t('chat.btw.later')"
        data-testid="btw-later"
        @click="store.show(-1)"
      >
        →
      </Button>
      <Button
        v-if="canCopy"
        type="button"
        class="forebrain-btn forebrain-btn-ghost h-7 shrink-0 px-2 text-[12px]"
        v-tip:top="t('chat.btw.copy')"
        :aria-label="t('chat.btw.copy')"
        data-testid="btw-copy"
        @click="store.copy()"
      >
        <Copy class="size-3.5" aria-hidden="true" />
      </Button>
      <Button
        v-if="store.hasHistory.value"
        type="button"
        class="forebrain-btn forebrain-btn-ghost h-7 shrink-0 px-2 text-[12px]"
        v-tip:top="t('chat.btw.clear')"
        :aria-label="t('chat.btw.clear')"
        data-testid="btw-clear"
        @click="store.clear()"
      >
        <Trash2 class="size-3.5" aria-hidden="true" />
      </Button>
      <Button
        type="button"
        class="forebrain-btn forebrain-btn-ghost h-7 shrink-0 px-2 text-[12px]"
        v-tip:top="t('common.close')"
        :aria-label="t('common.close')"
        data-testid="btw-close"
        @click="store.close()"
      >
        <X class="size-3.5" aria-hidden="true" />
      </Button>
    </header>
    <ul v-if="earlier.length" class="btw-panel-dim mt-1 space-y-0.5" data-testid="btw-earlier-list">
      <li v-for="(entry, i) in earlier" :key="state.view + 1 + i">/btw {{ entry.question }}</li>
      <li v-if="earlierCount > 0" data-testid="btw-earlier-more">(+{{ earlierCount }} {{ t('chat.btw.earlierMore') }})</li>
    </ul>
    <div v-if="current" class="btw-panel-question mt-1 font-medium" data-testid="btw-question">/btw {{ current.question }}</div>
    <div class="btw-panel-body mt-1">
      <div v-if="!current" class="btw-panel-dim" data-testid="btw-empty">{{ state.notice || t('chat.btw.empty') }}</div>
      <div v-else-if="current.pending" class="flex items-center gap-2" role="status" data-testid="btw-pending">
        <span class="btw-spinner" aria-hidden="true" />
        <span>{{ t('chat.btw.answering') }}</span>
      </div>
      <div v-else-if="current.notice" class="whitespace-pre-wrap" data-testid="btw-notice">{{ current.answer }}</div>
      <MessageResponse v-else :content="current.answer" />
    </div>
    <div v-if="current && state.notice" class="btw-panel-dim mt-1" data-testid="btw-notice-line">{{ state.notice }}</div>
  </section>
</template>

<style scoped>
.btw-panel {
  border-color: var(--forebrain-divider);
  background: var(--forebrain-surface);
  color: var(--forebrain-text-2);
}

.btw-panel-dim {
  color: var(--forebrain-muted-text);
  font-size: 12px;
}

.btw-panel-body {
  max-height: 40vh;
  overflow-y: auto;
}

.btw-spinner {
  width: 12px;
  height: 12px;
  border-radius: 9999px;
  border: 2px solid var(--forebrain-divider-strong);
  border-top-color: var(--forebrain-brand-1);
  animation: btw-spin 0.8s linear infinite;
}

@keyframes btw-spin {
  to { transform: rotate(360deg); }
}

@media (prefers-reduced-motion: reduce) {
  .btw-spinner { animation: none; }
}
</style>
