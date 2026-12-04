<template>
  <div ref="rootRef" class="endpoint">
    <input
      :id="id"
      :value="modelValue"
      class="forebrain-field endpoint__input h-[32px] font-mono text-[12px]"
      :class="{ 'endpoint__input--open': open }"
      @input="onInput"
      :placeholder="placeholder"
      role="combobox"
      aria-autocomplete="none"
      :aria-expanded="open"
      aria-controls="model-endpoints"
      :aria-label="page ? undefined : t('models.baseUrl')"
      :aria-invalid="invalid ? 'true' : undefined"
      :aria-describedby="describedBy"
      autocomplete="off"
      spellcheck="false"
      data-testid="models-base-url"
      @keydown.down.prevent="openList"
      @keydown.escape="closeList(true)"
      @keydown.tab="closeList(false)"
    />
    <button
      v-if="endpoints.length"
      type="button"
      class="endpoint__toggle"
      :aria-label="page ? t('models.pageEndpointPick') : t('models.baseUrl')"
      :title="page ? t('models.pageEndpointPick') : t('models.baseUrl')"
      aria-haspopup="listbox"
      :aria-expanded="open"
      aria-controls="model-endpoints"
      data-testid="models-endpoint-toggle"
      @click="open ? closeList(true) : openList()"
    >
      <ChevronDown class="size-3.5" aria-hidden="true" />
    </button>

    <!-- The list is never filtered by what the input holds: a provider's lines
         share a long host prefix, and narrowing to the typed value would hide
         the other line right after one was picked. -->
    <div v-if="open" id="model-endpoints" class="endpoint__pop" role="listbox" :aria-label="t('models.baseUrl')">
      <div
        v-for="endpoint in endpoints"
        :key="endpoint.baseUrl"
        class="endpoint__opt"
        :class="{ 'endpoint__opt--on': endpoint.baseUrl === modelValue }"
        role="option"
        :aria-selected="endpoint.baseUrl === modelValue"
        :data-endpoint="endpoint.name"
        tabindex="0"
        @click="pick(endpoint)"
        @keydown.enter.prevent="pick(endpoint)"
        @keydown.space.prevent="pick(endpoint)"
        @keydown.escape="closeList(true)"
        @keydown.down.prevent="moveFocus(1)"
        @keydown.up.prevent="moveFocus(-1)"
        @keydown.tab="closeList(false)"
      >
        <span class="endpoint__opt-body">
          <span class="endpoint__name">{{ endpoint.name }}</span>
          <span class="endpoint__url">{{ endpoint.baseUrl }}</span>
        </span>
        <Check v-if="endpoint.baseUrl === modelValue" class="size-3.5" aria-hidden="true" />
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
/**
 * 「接口地址」: an address the person may type, with a provider's own lines
 * one arrow away (plan 266's 「接入点」 chips, folded into the field they fill).
 * Picking a line writes the address and the protocol it serves; typing keeps
 * whatever was typed. A provider with one line, or 「自定义」, has no arrow.
 */
import { onMounted, onUnmounted, ref } from 'vue'
import { Check, ChevronDown } from 'lucide-vue-next'

import type { LlmProviderEndpoint } from '@/lib/api'
import { useI18n } from '@/locales'

const props = defineProps<{
  modelValue: string
  /** The chosen provider's lines; more than one is what earns the arrow. */
  endpoints: LlmProviderEndpoint[]
  placeholder: string
  /** Drawn as the panel's settings page (plan 438): the arrow names the action
   *  it performs, and the input's accessible name comes from its own `<label>`
   *  rather than from a second copy of the field's name. */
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
  /** A line was picked: the caller writes its protocol beside the address. */
  pick: [endpoint: LlmProviderEndpoint]
}>()

const { t } = useI18n()
const open = ref(false)
const rootRef = ref<HTMLElement | null>(null)

function openList(): void {
  if (props.endpoints.length) open.value = true
}

function closeList(restoreFocus: boolean): void {
  open.value = false
  if (restoreFocus) rootRef.value?.querySelector<HTMLInputElement>('.endpoint__input')?.focus()
}

function onInput(event: Event): void {
  emit('update:modelValue', (event.target as HTMLInputElement).value)
}

function pick(endpoint: LlmProviderEndpoint): void {
  emit('update:modelValue', endpoint.baseUrl)
  emit('pick', endpoint)
  closeList(true)
}

function moveFocus(step: number): void {
  const options = [...(rootRef.value?.querySelectorAll<HTMLElement>('.endpoint__opt') ?? [])]
  const current = options.indexOf(document.activeElement as HTMLElement)
  options[(current + step + options.length) % options.length]?.focus()
}

function onDocPointerDown(event: PointerEvent): void {
  if (open.value && rootRef.value && !rootRef.value.contains(event.target as Node)) open.value = false
}

onMounted(() => document.addEventListener('pointerdown', onDocPointerDown))
onUnmounted(() => document.removeEventListener('pointerdown', onDocPointerDown))
</script>

<style scoped>
.endpoint {
  position: relative;
}
.endpoint__input {
  width: 100%;
  min-width: 0;
}
.endpoint__input--open {
  border-color: var(--forebrain-brand-1);
  box-shadow: 0 0 0 3px var(--forebrain-brand-soft);
}
.endpoint__toggle {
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
.endpoint__toggle:hover,
.endpoint__toggle[aria-expanded='true'] {
  background: var(--forebrain-button-alt-bg);
  color: var(--forebrain-text);
}
.endpoint__pop {
  position: absolute;
  left: 0;
  right: 0;
  top: calc(100% + 6px);
  z-index: 20;
  padding: 4px;
  border: 1px solid var(--forebrain-divider);
  border-radius: 10px;
  background: var(--forebrain-surface);
  box-shadow: 0 12px 32px rgba(16, 24, 40, 0.14);
}
.endpoint__opt {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 6px 8px;
  border-radius: 6px;
  cursor: pointer;
}
.endpoint__opt:hover,
.endpoint__opt:focus-visible,
.endpoint__opt--on {
  background: var(--forebrain-brand-soft);
  outline: none;
}
.endpoint__opt-body {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 1px;
}
.endpoint__name {
  font-size: 12.5px;
  color: var(--forebrain-text);
}
.endpoint__url {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-family: var(--forebrain-mono-font);
  font-size: 11px;
  color: var(--forebrain-muted-text);
}
.endpoint__opt > :last-child {
  color: var(--forebrain-brand-1);
}
</style>
