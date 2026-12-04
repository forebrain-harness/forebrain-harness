<template>
  <div ref="rootRef" class="mname">
    <input
      :id="id"
      :value="modelValue"
      class="forebrain-field mname__input h-[32px] font-mono text-[12px]"
      :class="{ 'mname__input--open': open, 'mname__input--arrow': selectable }"
      :placeholder="placeholder"
      role="combobox"
      aria-autocomplete="none"
      :aria-expanded="open"
      aria-controls="model-names"
      :aria-label="page ? undefined : t('models.modelName')"
      :aria-invalid="invalid ? 'true' : undefined"
      :aria-describedby="describedBy"
      autocomplete="off"
      spellcheck="false"
      data-testid="models-model-name"
      @input="onInput"
      @keydown.down.prevent="openList"
      @keydown.escape="closeList(true)"
      @keydown.tab="closeList(false)"
      @keydown.enter="onEnter"
    />
    <button
      v-if="selectable"
      type="button"
      class="mname__toggle"
      :aria-label="page ? t('models.pageModelPick') : t('models.modelName')"
      :title="page ? t('models.pageModelPick') : undefined"
      aria-haspopup="listbox"
      :aria-expanded="open"
      aria-controls="model-names"
      data-testid="models-model-toggle"
      @click="open ? closeList(true) : openList()"
    >
      <ChevronDown class="size-3.5" aria-hidden="true" />
    </button>

    <!-- The list is whatever the provider answered: it is never filtered by the
         typed value, because the person is typing *towards* one of these ids. -->
    <div v-if="open && (options.length || loading)" id="model-names" class="mname__pop" role="listbox" :aria-label="t('models.modelName')">
      <div v-if="loading" class="mname__busy">
        <Loader2 class="size-3.5 mname__spin" aria-hidden="true" />
      </div>
      <div
        v-for="option in options"
        :key="option"
        class="mname__opt"
        :class="{ 'mname__opt--on': option === modelValue }"
        role="option"
        :aria-selected="option === modelValue"
        :data-model="option"
        tabindex="0"
        @click="pick(option)"
        @keydown.enter.prevent="pick(option)"
        @keydown.space.prevent="pick(option)"
        @keydown.escape="closeList(true)"
        @keydown.tab="closeList(false)"
      >
        <span class="mname__id">{{ option }}</span>
        <Check v-if="option === modelValue" class="size-3.5" aria-hidden="true" />
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
/**
 * 「模型名称」: the id the person types, with the provider's own live list one
 * arrow away (plan 434). The component neither fetches nor knows about a
 * request — the caller asks the provider and hands the answer in, so the same
 * list feeds three surfaces from one place. With no list there is no arrow and
 * this is the plain input it has always been (owner 2026-12-03: the component's
 * shape follows the result, not the conditions).
 */
import { onMounted, onUnmounted, ref, watch } from 'vue'
import { Check, ChevronDown, Loader2 } from 'lucide-vue-next'

import { useI18n } from '@/locales'

const props = defineProps<{
  modelValue: string
  /** The ids the provider answered; empty means nothing to offer. */
  options: string[]
  /** Whether to offer the arrow at all: true only once a non-empty list arrived. */
  selectable: boolean
  /** A request is in flight; the list shows it and says nothing. */
  loading: boolean
  placeholder: string
  /** Drawn as the panel's settings page (plan 438): the arrow names the action
   *  it performs, the input's accessible name comes from its own `<label>`, a
   *  list that is no longer there closes itself, and Enter inside the open list
   *  no longer submits the form the page wraps this field in. */
  page?: boolean
  /** The field failed validation: the page writes the red border and the
   *  message id onto the input itself, which a fall-through attribute on the
   *  root `div` could never reach. */
  invalid?: boolean
  describedBy?: string
  id?: string
}>()

const emit = defineEmits<{
  'update:modelValue': [value: string]
}>()

const { t } = useI18n()
const open = ref(false)
const rootRef = ref<HTMLElement | null>(null)

function openList(): void {
  if (props.selectable) open.value = true
}

function closeList(restoreFocus: boolean): void {
  open.value = false
  if (restoreFocus) rootRef.value?.querySelector<HTMLInputElement>('.mname__input')?.focus()
}

function onInput(event: Event): void {
  emit('update:modelValue', (event.target as HTMLInputElement).value)
}

/** The page wraps this field in a real `<form>`, so Enter in the open list must
 *  not also submit it: the key belongs to the list. */
function onEnter(event: KeyboardEvent): void {
  if (props.page && open.value) event.preventDefault()
}

/** A list that is no longer in hand must not stay open over an empty box: the
 *  arrow disappears with it, so an open list would promise what is gone. */
watch(
  () => props.options.length,
  (count) => {
    if (props.page && count === 0) open.value = false
  },
)

function pick(option: string): void {
  emit('update:modelValue', option)
  closeList(true)
}

function onDocPointerDown(event: PointerEvent): void {
  if (open.value && rootRef.value && !rootRef.value.contains(event.target as Node)) open.value = false
}

onMounted(() => document.addEventListener('pointerdown', onDocPointerDown))
onUnmounted(() => document.removeEventListener('pointerdown', onDocPointerDown))
</script>

<style scoped>
.mname {
  position: relative;
}
.mname__input {
  width: 100%;
  min-width: 0;
}
.mname__input--arrow {
  padding-right: 34px;
}
.mname__input--open {
  border-color: var(--forebrain-brand-1);
  box-shadow: 0 0 0 3px var(--forebrain-brand-soft);
}
.mname__toggle {
  position: absolute;
  top: 1px;
  right: 1px;
  width: 30px;
  height: 30px;
  display: grid;
  place-items: center;
  border: 0;
  border-radius: 5px;
  background: transparent;
  color: var(--forebrain-muted-text);
}
.mname__toggle:hover,
.mname__toggle[aria-expanded='true'] {
  background: var(--forebrain-button-alt-bg);
  color: var(--forebrain-text);
}
.mname__pop {
  position: absolute;
  left: 0;
  right: 0;
  top: calc(100% + 6px);
  z-index: 20;
  max-height: 260px;
  overflow-y: auto;
  padding: 4px;
  border: 1px solid var(--forebrain-divider);
  border-radius: 10px;
  background: var(--forebrain-surface);
  box-shadow: 0 12px 32px rgba(16, 24, 40, 0.14);
}
.mname__busy {
  display: grid;
  place-items: center;
  padding: 6px;
  color: var(--forebrain-muted-text);
}
.mname__spin {
  animation: mname-spin 0.9s linear infinite;
}
@keyframes mname-spin {
  to {
    transform: rotate(360deg);
  }
}
.mname__opt {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 6px 8px;
  border-radius: 6px;
  cursor: pointer;
}
.mname__opt:hover,
.mname__opt:focus-visible,
.mname__opt--on {
  background: var(--forebrain-brand-soft);
  outline: none;
}
.mname__id {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-family: var(--forebrain-mono-font);
  font-size: 12px;
  color: var(--forebrain-text);
}
</style>