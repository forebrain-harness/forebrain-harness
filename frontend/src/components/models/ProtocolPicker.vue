<template>
  <!-- A custom provider's protocol is the prototype's own combobox (plan 444):
       the three protocols and 「自定义协议」 are the choices, and a path of the
       reader's own may be typed instead. Both looks go through it — the page's
       restated by `modelFormPage.css`, the drawer's by the scoped rules below. -->
  <div v-if="allowVerbatim" ref="rootRef" class="proto__combo" :class="{ 'proto__combo--page': page }">
    <input
      :id="id"
      class="proto__combo-input"
      :class="{ 'proto__combo-input--page': page, 'proto__combo-input--verbatim': verbatim }"
      type="text"
      role="combobox"
      aria-autocomplete="none"
      :aria-expanded="open"
      aria-controls="model-protocols"
      :aria-activedescendant="open ? `model-protocol-${active}` : undefined"
      :aria-invalid="invalid ? 'true' : undefined"
      :aria-describedby="describedBy"
      :placeholder="'/chat/completions'"
      autocomplete="off"
      spellcheck="false"
      data-testid="models-protocol-input"
      :value="verbatim ? t('models.customProtocol') : modelValue"
      @input="onType"
      @focus="verbatim && ($event.target as HTMLInputElement).select()"
      @keydown.down.prevent="onArrow(1)"
      @keydown.up.prevent="onArrow(-1)"
      @keydown.enter.prevent="open && choose(active)"
      @keydown.escape.prevent="close(true)"
      @keydown.tab="close(false)"
    />
    <button type="button" class="proto__combo-toggle" aria-haspopup="listbox" :aria-expanded="open" aria-controls="model-protocols"
      :aria-label="t('models.protocol')" data-testid="models-protocol-trigger" @click="open ? close(true) : openList()">
      <ChevronDown class="size-3.5" aria-hidden="true" />
    </button>
    <div v-if="open" id="model-protocols" class="proto__combo-pop" :class="{ 'proto__combo-pop--page': page }" role="listbox">
      <template v-for="(option, index) in choices" :key="option.key">
        <div v-if="option.divide" class="proto__divider" />
        <div class="proto__opt" :class="{ 'proto__opt--on': index === active }" :id="`model-protocol-${index}`" role="option"
          :aria-selected="index === active" @click="choose(index)" @mousedown.prevent>
          <span class="proto__opt-body">
            <span class="proto__name">{{ option.name }}</span>
            <span class="proto__path" :class="{ 'proto__path--ui': option.verbatim }">{{ option.detail }}</span>
          </span>
        </div>
      </template>
    </div>
  </div>

  <!-- The panel's settings page draws this as the editor's own `<select>`
       (plan 438): a native control with the page's own arrow, which is also
       what the 1:1 prototype shows. The web drawer keeps the listbox below. -->
  <div v-else-if="page" class="mf-select">
    <select
      :id="id"
      class="mf-control"
      :value="selectValue"
      :disabled="disabled"
      :aria-invalid="invalid ? 'true' : undefined"
      :aria-describedby="describedBy"
      data-testid="models-protocol-select"
      @change="onSelect"
    >
      <option v-for="option in pageOptions" :key="option.value" :value="option.value">{{ option.name }}</option>
    </select>
    <svg class="mf-chevron" :class="{ 'mf-chevron--off': disabled }" viewBox="0 0 16 16" aria-hidden="true"><path d="m4 6 4 4 4-4" /></svg>
  </div>

  <div v-else ref="rootRef" class="proto">
    <button
      type="button"
      class="proto__head"
      :class="{ 'proto__head--open': open }"
      aria-haspopup="listbox"
      :aria-expanded="open"
      :disabled="disabled"
      data-testid="models-protocol-trigger"
      @click="open = !open"
    >
      <!-- The trigger repeats the protocol's name only: the path belongs to the
           option, and a path here would read as part of the stored value. -->
      <span class="proto__name" :class="{ 'proto__name--empty': !current }">
        {{ current ? current.name : t('models.protocolPlaceholder') }}
      </span>
      <ChevronDown class="size-3.5" aria-hidden="true" />
    </button>

    <div v-if="open" class="proto__pop" role="listbox">
      <template v-for="option in options" :key="option.value">
        <div v-if="option.divide" class="proto__divider" />
        <div
          class="proto__opt"
          :class="{ 'proto__opt--on': option.verbatim === Boolean(verbatim) && option.value === (verbatim ? VERBATIM : modelValue) }"
          role="option"
          :aria-selected="option.verbatim === Boolean(verbatim) && option.value === (verbatim ? VERBATIM : modelValue)"
          :data-protocol="option.value"
          @click="pick(option.value)"
        >
          <span class="proto__lead">
            <Check
              v-if="option.verbatim === Boolean(verbatim) && option.value === (verbatim ? VERBATIM : modelValue)"
              class="size-3.5"
              aria-hidden="true"
            />
          </span>
          <span class="proto__opt-body">
            <span class="proto__name">{{ option.name }}</span>
            <span class="proto__path" :class="{ 'proto__path--ui': option.verbatim }">{{ option.detail }}</span>
          </span>
        </div>
      </template>
    </div>
  </div>
</template>

<script setup lang="ts">
/**
 * 「接口协议」 (plan 266): a dropdown of the protocols a model can speak, each
 * option naming itself on one line and its path on the next — the path in the
 * UI font only for 「自定义协议」, which has no path to append.
 *
 * The custom protocol is the fourth option and appears only for a custom
 * provider: a built-in one serves its own paths, so offering "send the address
 * verbatim" there would invite a row that cannot work. A custom provider's
 * field is a combobox (plan 444): the three protocols and 「自定义协议」 are
 * the choices, and a path of the reader's own may be typed instead. A row
 * already storing a path none of the three names keeps it as the input's own
 * value, so editing the other fields cannot silently drop it.
 */
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { Check, ChevronDown } from 'lucide-vue-next'

import { useI18n } from '@/locales'

const props = defineProps<{
  /** The chosen path; '*' stands for 「自定义协议」 (the address is the request). */
  modelValue: string
  /** The row stores 「自定义协议」: the address is sent as it is. */
  verbatim?: boolean
  /** Whether 「自定义协议」 is offered (a custom provider). */
  allowVerbatim?: boolean
  /** A path the row stores that the three protocols do not name. */
  storedPath?: string
  /** The three protocol entries the gateway lists, in its order. */
  protocols: { apiPath: string; name: string }[]
  /** Drawn as the panel's settings page (plan 438): a native `<select>` in the
   *  page's own order, greyed out while the address is one of the provider's
   *  registered lines — the control then shows that line's protocol. */
  page?: boolean
  disabled?: boolean
  invalid?: boolean
  describedBy?: string
  id?: string
}>()

const emit = defineEmits<{ 'update:modelValue': [value: string]; 'update:verbatim': [value: boolean] }>()

const { t } = useI18n()
const open = ref(false)
const rootRef = ref<HTMLElement | null>(null)
/** The choice the keyboard sits on while the list is open. */
const active = ref(0)

/** What 「自定义协议」 is named in the value: no stored path can collide. */
const VERBATIM = '@verbatim'

interface ProtoOption {
  value: string
  name: string
  detail: string
  verbatim?: boolean
  divide?: boolean
}

/**
 * The three known protocols in the order the form offers them — Anthropic
 * Messages, OpenAI Chat Completions, OpenAI Responses — then the custom one.
 * The gateway's listing names the same three; its order is the wire's, not the
 * form's.
 */
const ORDER = ['/v1/messages', '/chat/completions', '/responses']

/** The page's own order, which is the prototype's: Chat Completions first. The
 *  gateway lists them chat / responses / messages (`pkg/gateway/models_api.go`),
 *  and the page does not take the wire's order for the one the reader sees. */
const PAGE_ORDER = ['/chat/completions', '/v1/messages', '/responses']

const options = computed<ProtoOption[]>(() => {
  const known = [...props.protocols].sort(
    (a, b) => ORDER.indexOf(a.apiPath) - ORDER.indexOf(b.apiPath),
  )
  const list: ProtoOption[] = known.map((protocol) => ({
    value: protocol.apiPath,
    name: protocol.name,
    detail: protocol.apiPath,
  }))
  const stored = String(props.storedPath ?? '')
  if (stored && !known.some((protocol) => protocol.apiPath === stored)) {
    list.push({ value: stored, name: t('models.protocolCurrent'), detail: stored })
  }
  if (props.allowVerbatim) {
    list.push({
      value: VERBATIM,
      name: t('models.customProtocol'),
      detail: t('models.customProtocolDesc'),
      verbatim: true,
      divide: true,
    })
  }
  return list
})

/** The page's `<select>` entries: the three in the prototype's order, then the
 *  path the row already stores when none of the three names it, then
 *  「自定义协议」 for a custom provider. */
const pageOptions = computed<{ value: string; name: string }[]>(() => {
  const known = [...props.protocols].sort(
    (a, b) => PAGE_ORDER.indexOf(a.apiPath) - PAGE_ORDER.indexOf(b.apiPath),
  )
  const list = known.map((protocol) => ({ value: protocol.apiPath, name: protocol.name }))
  const stored = String(props.storedPath ?? '')
  if (stored && !known.some((protocol) => protocol.apiPath === stored)) {
    list.push({ value: stored, name: t('models.protocolCurrent') })
  }
  if (props.allowVerbatim) list.push({ value: VERBATIM, name: t('models.customProtocol') })
  return list
})

/** What the `<select>` shows. A native control can only show one value, so the
 *  verbatim choice has to be a value of its own: binding `modelValue` here
 *  would snap 「自定义协议」 back to whatever path the draft still holds. */
const selectValue = computed(() => (props.verbatim ? VERBATIM : props.modelValue))

const current = computed(() => {
  if (props.verbatim) return options.value.find((option) => option.verbatim) ?? null
  return options.value.find((option) => option.value === props.modelValue && !option.verbatim) ?? null
})

function pick(value: string): void {
  open.value = false
  const verbatim = value === VERBATIM
  emit('update:verbatim', verbatim)
  if (!verbatim) emit('update:modelValue', value)
}

function onSelect(event: Event): void {
  pick((event.target as HTMLSelectElement).value)
}

/** The combobox's own choices (plan 444): the three protocols in the page's
 *  order, then 「自定义协议」 behind a divider — nothing else, since a stored
 *  path none of the three names stays visible in the input itself. */
interface ComboChoice {
  key: string
  name: string
  detail: string
  verbatim?: boolean
  divide?: boolean
}
const choices = computed<ComboChoice[]>(() => {
  const known = [...props.protocols].sort(
    (a, b) => PAGE_ORDER.indexOf(a.apiPath) - PAGE_ORDER.indexOf(b.apiPath),
  )
  const list: ComboChoice[] = known.map((protocol) => ({
    key: protocol.apiPath,
    name: protocol.name,
    detail: protocol.apiPath,
  }))
  list.push({
    key: 'verbatim',
    name: t('models.customProtocol'),
    detail: t('models.customProtocolDesc'),
    verbatim: true,
    divide: true,
  })
  return list
})

/** The list opens on where the value already is: 「自定义协议」's own entry
 *  while the row is verbatim, else the chosen path's entry, else the first. */
function openList(): void {
  active.value = props.verbatim
    ? choices.value.length - 1
    : Math.max(
        0,
        choices.value.findIndex((choice) => !choice.verbatim && choice.key === props.modelValue),
      )
  open.value = true
}

function onArrow(step: number): void {
  if (!open.value) {
    openList()
    return
  }
  active.value = (active.value + step + choices.value.length) % choices.value.length
}

/** Choosing 「自定义协议」 raises the flag and stores no path; choosing a
 *  protocol stores its path and clears the flag. */
function choose(index: number): void {
  const choice = choices.value[index]
  if (!choice) return
  if (choice.verbatim) {
    emit('update:verbatim', true)
  } else {
    emit('update:verbatim', false)
    emit('update:modelValue', choice.key)
  }
  close(true)
}

/** Typing is the value: 「自定义协议」's name gives way to what is being
 *  typed, and the flag goes with it. */
function onType(event: Event): void {
  if (props.verbatim) emit('update:verbatim', false)
  emit('update:modelValue', (event.target as HTMLInputElement).value)
}

/** Escape or a choice closes the list and puts the focus back; Tab only
 *  closes it, so the reader keeps moving forward. */
function close(restoreFocus: boolean): void {
  open.value = false
  if (restoreFocus) rootRef.value?.querySelector<HTMLInputElement>('input')?.focus()
}

function onDocPointerDown(event: PointerEvent): void {
  if (open.value && rootRef.value && !rootRef.value.contains(event.target as Node)) open.value = false
}

onMounted(() => document.addEventListener('pointerdown', onDocPointerDown))
onUnmounted(() => document.removeEventListener('pointerdown', onDocPointerDown))
</script>

<style scoped>
.proto {
  position: relative;
}
/* The custom provider's combobox (plan 444). The input wears the head's own
   size and colours, and the toggle sits inside it on the right. */
.proto__combo {
  position: relative;
}
.proto__combo-input {
  width: 100%;
  height: 32px;
  padding: 0 34px 0 10px;
  border: 1px solid var(--forebrain-divider-strong);
  border-radius: 6px;
  background: var(--forebrain-input-bg);
  font-size: 13px;
  font-family: var(--forebrain-mono-font);
  text-align: left;
  color: var(--forebrain-text);
  outline: none;
}
.proto__combo-input:focus {
  border-color: var(--forebrain-brand-1);
  box-shadow: 0 0 0 3px var(--forebrain-brand-soft);
}
.proto__combo-input--verbatim {
  font-family: var(--forebrain-ui-font);
}
.proto__combo-toggle {
  position: absolute;
  top: 50%;
  right: 4px;
  transform: translateY(-50%);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 24px;
  height: 24px;
  border: 0;
  border-radius: 5px;
  background: transparent;
  color: var(--forebrain-muted-text);
  cursor: pointer;
}
.proto__combo-toggle:hover {
  background: var(--forebrain-bg-alt);
  color: var(--forebrain-text);
}
.proto__combo-pop {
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
.proto__head {
  display: flex;
  align-items: center;
  gap: 8px;
  width: 100%;
  height: 32px;
  padding: 0 10px;
  border: 1px solid var(--forebrain-divider-strong);
  border-radius: 6px;
  background: var(--forebrain-input-bg);
  font-size: 13px;
  text-align: left;
  color: var(--forebrain-text);
}
.proto__head--open,
.proto__head:focus-visible {
  border-color: var(--forebrain-brand-1);
  box-shadow: 0 0 0 3px var(--forebrain-brand-soft);
  outline: none;
}
.proto__head > :last-child {
  margin-left: auto;
  color: var(--forebrain-muted-text);
}
.proto__name {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-weight: 500;
}
.proto__name--empty {
  font-weight: 400;
  color: var(--forebrain-muted-text);
}
.proto__pop {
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
.proto__opt {
  display: flex;
  align-items: flex-start;
  gap: 8px;
  padding: 7px 9px;
  border-radius: 7px;
  cursor: pointer;
}
.proto__opt:hover {
  background: var(--forebrain-bg-alt);
}
.proto__lead {
  width: 14px;
  flex: none;
  padding-top: 3px;
  color: var(--forebrain-brand-1);
}
.proto__opt-body {
  display: grid;
  min-width: 0;
}
.proto__opt--on .proto__name {
  color: var(--forebrain-brand-1);
}
.proto__path {
  font-family: var(--forebrain-mono-font);
  font-size: 11.5px;
  line-height: 1.4;
  color: var(--forebrain-muted-text);
  text-align: left;
}
.proto__path--ui {
  font-family: var(--forebrain-ui-font);
  font-size: 12px;
}
.proto__divider {
  height: 1px;
  margin: 4px 8px;
  background: var(--forebrain-divider);
}
</style>
