<template>
  <!-- A background process's exit note (plans 518/519): one card for the web
       thread, the editor panel and a subagent's tab. The engine read the
       note's body and exit facts once; the header and the state read only
       those structured fields, never the words in the body. -->
  <article
    class="process-exit"
    :class="`process-exit--${tone}`"
    :data-state="tone"
    data-testid="process-exit-card"
  >
    <div class="head">
      <span class="node" aria-hidden="true"><Terminal /></span>
      <span class="txt">{{ t('chat.processExitTitle') }}</span>
      <span v-if="facts" class="facts" data-testid="process-exit-facts">{{ facts }}</span>
      <span class="state" :class="`state--${tone}`" data-testid="process-exit-state">{{ stateLabel }}</span>
    </div>
    <div v-if="body" class="panel">
      <div class="body" data-testid="process-exit-body">{{ body }}</div>
    </div>
  </article>
</template>

<script setup lang="ts">
/**
 * A background process's exit note as the conversation draws it (plans
 * 518/519). The body and the four exit facts were derived by the engine
 * (ProcessExitNoteDisplay) and arrive on the message row or the event; the
 * surface only lays them out, so a live card, a reloaded one and a subagent's
 * read the same. Nothing here parses the note or guesses the outcome from its
 * words: the state is the failed flag and the exit code/signal alone.
 */
import { computed } from 'vue'
import { Terminal } from 'lucide-vue-next'
import { useI18n } from '@/locales'

const props = withDefaults(defineProps<{
  /** The note's human reading, read once by the engine. */
  body: string
  /** Whether the engine judged the exit a failure. */
  failed?: boolean
  /** The exit code the process ended with, when the engine named one. */
  exitCode?: number
  /** The signal that ended the process, when the engine named one. */
  exitSignal?: number
}>(), { failed: false, exitCode: undefined, exitSignal: undefined })

const { t } = useI18n()

/**
 * The card's state, read off the structured facts alone: the failure flag, a
 * non-zero exit code or a signal is danger; a clean exit is the quiet success.
 */
const tone = computed(() => (
  props.failed || Number(props.exitCode ?? 0) !== 0 || Number(props.exitSignal ?? 0) !== 0
    ? 'danger'
    : 'ok'
))

const stateLabel = computed(() => (props.failed ? t('chat.processExitFailed') : t('chat.processExitFinished')))

/** The exit facts the head names, from the fields — never from the body. */
const facts = computed(() => {
  const parts: string[] = []
  if (props.exitCode !== undefined) parts.push(t('chat.processExitCode', { code: props.exitCode }))
  if (props.exitSignal !== undefined && Number(props.exitSignal) !== 0) {
    parts.push(t('chat.processExitSignal', { signal: props.exitSignal }))
  }
  return parts.join(' · ')
})
</script>

<style scoped>
/* The card shell and rhythm follow the peer cards (PeerMessageCard,
   PeerDeliveryCard): never a bubble of the reader's own, the tone only on the
   state tag and the panel's left rule. */
.process-exit {
  margin: 4px 0 16px;
  min-width: 0;
  --process-exit-tone: #067647;
}

.process-exit--danger {
  --process-exit-tone: #b42318;
}

.process-exit .head {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 4px 0;
  min-width: 0;
}

.process-exit .node {
  flex-shrink: 0;
  width: 20px;
  height: 20px;
  display: grid;
  place-items: center;
  color: var(--forebrain-muted-text);
  background: var(--forebrain-surface);
  box-shadow: inset 0 0 0 1.5px var(--forebrain-divider);
  border-radius: 50%;
}

.process-exit .node :deep(svg) {
  width: 12px;
  height: 12px;
  stroke-width: 2.2;
}

.process-exit .txt {
  font-size: 13.5px;
  font-weight: 600;
  color: var(--forebrain-text);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.process-exit .facts {
  font-size: 12.5px;
  color: var(--forebrain-text-2);
  white-space: nowrap;
  font-variant-numeric: tabular-nums;
}

/* The state tag: the one coloured thing in the head. */
.process-exit .state {
  margin-left: auto;
  display: inline-flex;
  align-items: center;
  height: 22px;
  padding: 0 8px;
  border-radius: 6px;
  font-size: 12px;
  font-weight: 500;
  white-space: nowrap;
}

.state--ok {
  background: #ecfdf3;
  color: #067647;
  box-shadow: inset 0 0 0 1px #abefc6;
}

.state--danger {
  background: #fef3f2;
  color: #b42318;
  box-shadow: inset 0 0 0 1px #fecdca;
}

.process-exit .panel {
  margin-top: 2px;
  border: 1px solid var(--forebrain-divider);
  border-left: 2px solid var(--process-exit-tone);
  border-radius: 10px;
  background: var(--forebrain-surface);
  padding: 9px 12px;
}

.process-exit .body {
  font-size: 13px;
  line-height: 1.6;
  color: var(--forebrain-message-text-2, var(--forebrain-text));
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  min-width: 0;
}
</style>
