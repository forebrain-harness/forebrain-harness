<template>
  <div class="relative" ref="rootRef">
    <button
      type="button"
      class="forebrain-chip-btn"
      :disabled="disabled"
      v-tip:top="t('chat.effortChipTitle')"
      aria-haspopup="listbox"
      :aria-expanded="open"
      data-testid="effort-chip"
      @click="open = !open"
    >
      <Brain class="size-3.5" aria-hidden="true" />
      <span>{{ currentLabel }}</span>
      <ChevronDown class="forebrain-chip-caret" aria-hidden="true" />
    </button>
    <div v-if="open" class="forebrain-chip-menu right-0 w-[220px] max-w-[calc(100vw-2rem)]" role="listbox" :aria-label="t('chat.effortChipTitle')">
      <button
        v-for="option in optionsList"
        :key="option.id"
        type="button"
        class="forebrain-chip-menu-opt forebrain-chip-menu-opt--line"
        :class="{ 'forebrain-chip-menu-opt--on': option.id === currentId }"
        role="option"
        :aria-selected="option.id === currentId"
        :data-testid="`effort-option-${option.id}`"
        @click="choose(option.id)"
      >
        <i class="forebrain-chip-menu-lead" aria-hidden="true"><Check v-if="option.id === currentId" class="size-3.5" /></i>
        <b>{{ option.label }}</b>
      </button>
    </div>
  </div>
</template>

<script setup lang="ts">
/**
 * How hard this conversation's model thinks, as one chip: the level the
 * conversation's row stores, out of the levels the model in force offers. Every
 * level is a row of its own — there is no 「默认」 entry and nothing marks the
 * level the model page configured (owner 2026-12-03: the picker shows the wire
 * value and leaves the model's own settings to the model page). A conversation
 * that pins nothing shows, and marks, the level it would run on. A choice is
 * written to the session's own row and rides the next turn, exactly as /model's
 * effort pick does.
 */
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { Brain, Check, ChevronDown } from 'lucide-vue-next'
import { EFFORT_LEVELS, effortLevelLabel, preselectedEffort } from '@/lib/effortLabel'
import { useI18n } from '@/locales'

const props = defineProps<{
  /** The pinned effort: '' is a conversation that pins nothing (legacy). */
  effort: string
  /** The levels the catalog offers for the model in force. */
  efforts: string[]
  /** The effort the model in force is configured with; '' or absent when it
   *  configures none. */
  defaultEffort?: string
  disabled?: boolean
}>()

const emit = defineEmits<{ (e: 'select', effort: string): void }>()

const { t } = useI18n()
const open = ref(false)
const rootRef = ref<HTMLElement | null>(null)

const optionsList = computed(() => {
  // The order a picker offers levels in is the project's own (EFFORT_LEVELS,
  // `none` first); a level a source adds later keeps the server's place after them.
  const known: string[] = EFFORT_LEVELS.filter((level) => props.efforts.includes(level))
  const extra = props.efforts.filter((level) => !(EFFORT_LEVELS as readonly string[]).includes(level))
  return [...known, ...extra].map((id) => ({ id, label: effortLevelLabel(id) }))
})

// The level the chip shows as current: the one the conversation pins, else —
// a conversation that pins nothing (a legacy empty pin) — the one rule every
// surface shares. The empty level is no longer a row, and nothing marks which
// level the row configures (owner 2026-12-03).
const currentId = computed(() => props.effort || preselectedEffort(props.defaultEffort, optionsList.value.map((o) => o.id)))
const currentLabel = computed(() => (currentId.value ? effortLevelLabel(currentId.value) : t('chat.effortDefault')))

async function choose(next: string) {
  open.value = false
  if (next === props.effort) return
  emit('select', next)
}

function onDocPointerDown(event: PointerEvent) {
  if (open.value && rootRef.value && !rootRef.value.contains(event.target as Node)) open.value = false
}

onMounted(() => document.addEventListener('pointerdown', onDocPointerDown))
onUnmounted(() => document.removeEventListener('pointerdown', onDocPointerDown))
</script>
