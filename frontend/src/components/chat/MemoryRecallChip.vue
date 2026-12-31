<template>
  <!-- The composer footer's read-only memories chip (plan 586): it draws only
       when this conversation actually recalled memory, and it opens the recall
       view directly above itself. Nothing here edits a memory. -->
  <div v-if="recall && recall.counts.recalled > 0" ref="rootRef" class="relative" @keydown.esc="close(true)">
    <button
      ref="chipRef"
      type="button"
      class="forebrain-chip-btn memory-recall-chip"
      v-tip:top="t('chat.memoryRecallChipTitle')"
      :aria-label="t('chat.memoryRecallChipAria', { cited: recall.counts.cited, recalled: recall.counts.recalled })"
      aria-haspopup="dialog"
      :aria-expanded="open"
      :aria-controls="popoverId"
      data-testid="memory-recall-chip"
      @click="toggle"
    >
      <BookOpen class="size-3.5" aria-hidden="true" />
      <span>{{ t('chat.memoryRecallChipLabel') }}</span>
      <span class="memory-recall-count" data-testid="memory-recall-count">{{
        `${recall.counts.cited}/${recall.counts.recalled}`
      }}</span>
    </button>

    <MemoryRecallPopover
      v-if="open"
      :id="popoverId"
      :recall="recall"
      :surface="surface"
      :project-link="hasProjectLink"
      @close="close(true)"
      @project-memory="emit('project-memory')"
      @global-memory="emit('global-memory')"
      @manage-memory="emit('manage-memory')"
    />
  </div>
</template>

<script setup lang="ts">
/**
 * The memories chip and its popover, shared by the Web composer and the VS
 * Code webview (plan 586). The reading is the gateway's own — GET
 * /api/chat/sessions/{id}/memories, computed by the one collector (plan 584) —
 * so the chip, the meter and the rows can never disagree with the terminal.
 *
 * It reads: when the conversation opens, when the run's first output lands
 * while the chip has nothing to show, when a run finishes, and whenever the
 * popover is opened. A read that fails leaves the chip undrawn rather than
 * putting an error on a surface that only ever shows — the entry has nothing
 * to offer a conversation whose recall could not be read.
 */
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import { BookOpen } from 'lucide-vue-next'

import MemoryRecallPopover from './MemoryRecallPopover.vue'
import { forebrainApi, type MemoryRecall } from '@/lib/api'
import { useI18n } from '@/locales'

const props = withDefaults(defineProps<{
  /** The conversation on screen; no session is no recall to read. */
  sessionId: string | null
  /** A run in flight: its finish is the next moment the recall can change. */
  running?: boolean
  /**
   * The run in flight has produced its first model output. The engine freezes
   * a conversation's memory instruction — and the manifest the collector reads
   * — inside that model call, before its first output, so this is the earliest
   * the memory it brought in automatically can be on disk: a new conversation's
   * chip reads here and shows from its first turn, not from the turn's end.
   */
  outputStarted?: boolean
  /** Which surface's management links the popover's footer carries. */
  surface?: 'web' | 'vscode'
  /** Web only: the conversation's project, whose memory page the footer links
   *  to. Absent (a conversation in no project) leaves the global link alone. */
  projectId?: string
}>(), {
  running: false,
  outputStarted: false,
  surface: 'web',
  projectId: '',
})

const emit = defineEmits<{
  (e: 'project-memory'): void
  (e: 'global-memory'): void
  (e: 'manage-memory'): void
}>()

const { t } = useI18n()

/** The popover's id, so the chip's aria-controls names the element it opens. */
const popoverId = 'memory-recall-dialog'

const recall = ref<MemoryRecall | null>(null)
const open = ref(false)
const rootRef = ref<HTMLElement | null>(null)
const chipRef = ref<HTMLButtonElement | null>(null)

const hasProjectLink = computed(() => !!String(props.projectId ?? '').trim())

let generation = 0

async function load(): Promise<void> {
  const sid = String(props.sessionId ?? '').trim()
  if (!sid) {
    generation += 1
    recall.value = null
    return
  }
  const current = ++generation
  try {
    const next = await forebrainApi.chatSessionMemories(sid)
    if (current === generation) recall.value = next
  } catch {
    // A read-only entry has no error surface: without an answer there is no
    // chip to open, and the next load asks again.
    if (current === generation) recall.value = null
  }
}

async function toggle(): Promise<void> {
  if (open.value) {
    close(false)
    return
  }
  open.value = true
  // The dialog takes the focus it just opened, as the confirmed design does:
  // the close button is its first stop and Esc works from anywhere inside.
  await nextTick()
  rootRef.value?.querySelector<HTMLElement>('[data-testid="memory-recall-close"]')?.focus()
  void load()
}

/** close shuts the popover; a reader who pressed Esc gets the chip back. */
function close(refocus: boolean): void {
  if (!open.value) return
  open.value = false
  if (refocus) chipRef.value?.focus()
}

function onDocPointerDown(event: PointerEvent): void {
  if (open.value && rootRef.value && !rootRef.value.contains(event.target as Node)) close(false)
}

watch(() => props.sessionId, (sid, oldSid) => {
  // Another conversation is another reading: the open popover closes and the
  // last one's answer goes, so none of it can show under the new session id.
  if (sid !== oldSid) {
    close(false)
    recall.value = null
  }
  void load()
}, { immediate: true })

watch(() => props.running, (running, wasRunning) => {
  if (wasRunning && !running) void load()
})

// The run's first output, while the chip has nothing to show — nothing was
// read, or nothing was recalled yet: the engine froze this conversation's
// memory instruction before that model call, so what it brought in
// automatically is on disk now, and a new conversation shows its chip from its
// first turn. Once the chip shows, the injected set is frozen for the
// conversation and the run's finish reads what the model looked up; a failed
// read leaves nothing shown, so the next first output asks again.
watch(() => props.outputStarted, (started) => {
  if (started && (recall.value?.counts.recalled ?? 0) === 0) void load()
})

// The chip and the popover are one reading: when nothing is recalled, both go.
watch(() => recall.value?.counts.recalled ?? 0, (recalled) => {
  if (recalled === 0) close(false)
})

onMounted(() => document.addEventListener('pointerdown', onDocPointerDown))
onUnmounted(() => document.removeEventListener('pointerdown', onDocPointerDown))
</script>

<style scoped>
/* The reading sits beside the chip's label as plain tabular figures — a count,
   not a badge — and takes the brand ink while its popover is open. */
.memory-recall-chip {
  font-variant-numeric: tabular-nums;
}
.memory-recall-count {
  margin-left: 1px;
  font-size: 11px;
  font-variant-numeric: tabular-nums;
  color: var(--forebrain-muted-text);
}
.memory-recall-chip[aria-expanded="true"] .memory-recall-count {
  color: var(--forebrain-brand-1);
}
</style>
