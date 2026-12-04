<template>
  <!-- The panel's settings page draws this as the editor's own popover (plan
       438): a trigger, a search box and a list of plain buttons, so the list
       can sit inside the form instead of being portalled to the body. The web
       drawer keeps the reka popover below. -->
  <div v-if="page" ref="pageRootRef" class="mf-provider">
    <button
      :id="triggerId"
      type="button"
      class="mf-control mf-trigger"
      role="combobox"
      aria-haspopup="listbox"
      :aria-expanded="open"
      :aria-labelledby="`${labelId} ${triggerId}`"
      :aria-invalid="invalid ? 'true' : undefined"
      :aria-describedby="describedBy"
      data-testid="models-provider-trigger"
      @click="togglePage"
      @keydown="onTriggerKeydown"
    >
      <span class="mf-trigger-name" :class="{ 'mf-trigger-name--empty': !selected }">
        {{ selected ? selected.name : t('models.providerPlaceholder') }}
      </span>
      <svg viewBox="0 0 16 16" aria-hidden="true"><path d="m4 6 4 4 4-4" /></svg>
    </button>

    <div v-if="open" class="mf-pop">
      <div class="mf-search-wrap">
        <svg viewBox="0 0 16 16" aria-hidden="true"><circle cx="6.5" cy="6.5" r="4" /><path d="m9.5 9.5 3 3" /></svg>
        <input
          ref="searchRef"
          v-model="query"
          type="search"
          class="mf-control mf-search"
          :placeholder="t('models.providerSearch')"
          :aria-label="t('models.providerSearch')"
          autocomplete="off"
          data-testid="models-provider-search"
          @keydown="onSearchKeydown"
        />
      </div>
      <ul v-if="pageList.length" class="mf-list" role="listbox" :aria-labelledby="labelId">
        <li v-for="(provider, index) in pageList" :key="provider.id">
          <button
            type="button"
            class="mf-opt"
            :class="{ 'mf-opt--active': index === active }"
            role="option"
            :aria-selected="provider.id === modelValue"
            :data-provider="provider.id"
            @click="pickPage(provider.id)"
          >
            <span>{{ provider.name }}</span>
            <svg class="mf-opt-check" viewBox="0 0 16 16" aria-hidden="true"><path d="m3 8 3 3 7-7" /></svg>
          </button>
        </li>
      </ul>
      <div v-else class="mf-empty">{{ t('models.pageProviderEmpty') }}</div>
    </div>
  </div>

  <Popover v-else :open="open" @update:open="(next) => emit('update:open', next)">
    <PopoverTrigger as-child>
      <button
        type="button"
        class="prov__head"
        :class="{ 'prov__head--open': open }"
        aria-haspopup="listbox"
        :aria-expanded="open"
        data-testid="models-provider-trigger"
      >
        <span class="prov__name" :class="{ 'prov__name--empty': !selected }">
          {{ selected ? selected.name : t('models.providerPlaceholder') }}
        </span>
        <ChevronDown class="size-3.5" aria-hidden="true" />
      </button>
    </PopoverTrigger>
    <PopoverContent class="prov__pop" align="start" :side-offset="6">
      <Command>
        <CommandInput :placeholder="t('models.providerSearch')" data-testid="models-provider-search" />
        <CommandList>
          <CommandEmpty>{{ t('models.providerEmpty') }}</CommandEmpty>
          <CommandGroup :heading="t('models.providerGroupBuiltin')">
            <CommandItem
              v-for="provider in builtin"
              :key="provider.id"
              :value="`${provider.name} ${provider.id}`"
              :data-provider="provider.id"
              @select="pick(provider.id)"
            >
              {{ provider.name }}
              <Check v-if="provider.id === modelValue" class="ml-auto size-3.5" aria-hidden="true" />
            </CommandItem>
          </CommandGroup>
          <CommandGroup :heading="t('models.providerGroupOther')">
            <CommandItem :value="t('models.providerCustom')" :data-provider="customId" @select="pick(customId)">
              {{ t('models.providerCustom') }}
              <Check v-if="modelValue === customId" class="ml-auto size-3.5" aria-hidden="true" />
            </CommandItem>
          </CommandGroup>
        </CommandList>
      </Command>
    </PopoverContent>
  </Popover>
</template>

<script setup lang="ts">
/**
 * The form's provider picker (plan 266): a searchable list of the built-in
 * services in the registry's own order, then 「自定义」 — a service not on the
 * list, which is the one entry that may carry no provider name at all.
 *
 * A sign-in-backed provider is not offered here: its rows are written by the
 * subscription's own flow, with an endpoint and a key the person cannot type,
 * so listing it would offer a form that cannot be saved.
 */
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import { Check, ChevronDown } from 'lucide-vue-next'
import {
  Command,
  CommandEmpty,
  CommandGroup,
  CommandInput,
  CommandItem,
  CommandList,
} from '@repo/shadcn-vue/components/ui/command'
import { Popover, PopoverContent, PopoverTrigger } from '@repo/shadcn-vue/components/ui/popover'

import type { LlmProviderOption } from '@/lib/api'
import { useI18n } from '@/locales'

const props = withDefaults(
  defineProps<{
    modelValue: string
    providers: LlmProviderOption[]
    customId?: string
    open: boolean
    /** Drawn as the panel's settings page (plan 438): the editor's own
     *  popover, inside the form, with the prototype's keyboard model. */
    page?: boolean
    invalid?: boolean
    describedBy?: string
  }>(),
  { customId: 'custom', page: false, invalid: false, describedBy: undefined },
)

const emit = defineEmits<{ 'update:modelValue': [id: string]; 'update:open': [open: boolean] }>()

const { t } = useI18n()

const builtin = computed(() => props.providers.filter((provider) => !provider.loginBacked && provider.id !== props.customId))
const selected = computed(
  () =>
    props.providers.find((provider) => provider.id === props.modelValue) ??
    (props.modelValue === props.customId ? { id: props.customId, name: t('models.providerCustom') } : null),
)

function pick(id: string): void {
  emit('update:open', false)
  if (id === props.modelValue) return
  emit('update:modelValue', id)
}

/* ---- the page's own popover ------------------------------------------- */

/** The ids the page's own pieces carry: the label names the trigger, and the
 *  trigger names itself in the same `aria-labelledby` (the prototype's own
 *  wiring, `:246`), so the button's accessible name is 「服务商」 plus the
 *  service it currently holds. */
const labelId = 'mf-provider-label'
const triggerId = 'mf-provider-trigger'

const pageRootRef = ref<HTMLElement | null>(null)
const searchRef = ref<HTMLInputElement | null>(null)
const query = ref('')
const active = ref(0)

/** The list the page offers: the built-in services in the registry's order,
 *  with 「自定义」 last, narrowed by the search box. */
const pageList = computed(() => {
  const custom = { id: props.customId, name: t('models.providerCustom') }
  const all = [...builtin.value, custom]
  const needle = query.value.trim().toLowerCase()
  if (!needle) return all
  return all.filter((item) => `${item.name} ${item.id}`.toLowerCase().includes(needle))
})

function togglePage(): void {
  emit('update:open', !props.open)
}

/** Closing hands the keyboard back to the trigger, so the reader is never left
 *  on a search box that is no longer there. */
function closePage(restoreFocus: boolean): void {
  emit('update:open', false)
  if (restoreFocus) pageRootRef.value?.querySelector<HTMLButtonElement>('.mf-trigger')?.focus()
}

function pickPage(id: string): void {
  emit('update:open', false)
  if (id !== props.modelValue) emit('update:modelValue', id)
  pageRootRef.value?.querySelector<HTMLButtonElement>('.mf-trigger')?.focus()
}

/** Opening starts from what is already chosen, and hands the keyboard to the
 *  search box. */
watch(
  () => props.open,
  async (open) => {
    if (!props.page || !open) return
    query.value = ''
    active.value = Math.max(0, pageList.value.findIndex((item) => item.id === props.modelValue))
    await nextTick()
    searchRef.value?.focus()
  },
)

/** The search box's keys, one by one as the prototype handles them (`:804-825`).
 *  Tab only closes the list: its default is the only way out of the popover. */
function onSearchKeydown(event: KeyboardEvent): void {
  const list = pageList.value
  if ((event.key === 'ArrowDown' || event.key === 'ArrowUp') && list.length) {
    event.preventDefault()
    const step = event.key === 'ArrowDown' ? 1 : -1
    active.value = (active.value + step + list.length) % list.length
  } else if (event.key === 'Enter' && list.length) {
    // The page is a real `<form>`: Enter here picks a service, it does not save.
    event.preventDefault()
    pickPage(list[Math.min(active.value, list.length - 1)].id)
  } else if (event.key === 'Escape') {
    event.preventDefault()
    closePage(true)
  } else if (event.key === 'Tab') {
    closePage(false)
  }
}

/** The trigger's keys: the three that open a listbox, and Escape to close. */
function onTriggerKeydown(event: KeyboardEvent): void {
  if (event.key === 'ArrowDown' || event.key === 'Enter' || event.key === ' ') {
    event.preventDefault()
    if (!props.open) emit('update:open', true)
  } else if (event.key === 'Escape') {
    closePage(false)
  }
}

function onPagePointerDown(event: PointerEvent): void {
  if (!props.page || !props.open) return
  if (pageRootRef.value && !pageRootRef.value.contains(event.target as Node)) emit('update:open', false)
}

onMounted(() => document.addEventListener('pointerdown', onPagePointerDown))
onUnmounted(() => document.removeEventListener('pointerdown', onPagePointerDown))
</script>

<style scoped>
.prov__head {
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
.prov__head--open,
.prov__head:focus-visible {
  border-color: var(--forebrain-brand-1);
  box-shadow: 0 0 0 3px var(--forebrain-brand-soft);
  outline: none;
}
.prov__head > :last-child {
  margin-left: auto;
  color: var(--forebrain-muted-text);
}
.prov__name {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.prov__name--empty {
  color: var(--forebrain-muted-text);
}
.prov__hint {
  margin-left: auto;
  font-size: 11.5px;
  color: var(--forebrain-muted-text);
}
</style>

<style>
/* The popover is portalled, so its width has to be set where it lands. */
.prov__pop {
  width: min(360px, calc(100vw - 2rem));
  padding: 0;
}
</style>
