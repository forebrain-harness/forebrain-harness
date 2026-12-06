<template>
  <!-- 设置 · 子代理 · 「下一步推荐」(plan 453). The plan reviewer's block one row
       up (plan 313), hand-written for the same reason: a model signature, a
       caret that becomes a clear x, and a thinking level that belongs to the
       chosen row and is disabled without one are exactly what SETTINGS_FORMS
       cannot express. Keeping it out of the schema is also what keeps
       settingsSchema.test.ts comparing the prototype's own FORMS.

       It reads and writes the same form the tab does:
       `agents.prompt_suggestion.model` holds a configured row's id and
       `agents.prompt_suggestion.reasoning_effort` holds the level in force —
       the row's own one is preselected when the block opens and written like
       any other (owner 2026-12-03). An empty model row leaves the suggestion
       on the conversation's own model, which is what it has always done.

       It is drawn bare, under the built-in subagents section, so its row
       labels carry the subject itself: the page already has two rows called
       「使用的模型」. -->
  <div :class="bare ? 'ps ps--bare' : 'ps'" data-group="prompt-suggestion-model">
    <header v-if="!bare" class="ps__head">
      <h3>{{ t('subagents.promptSuggestion.title') }}</h3>
    </header>

    <div class="ps__rows">
      <div class="ps__row" :class="{ 'ps__row--dirty': dirty }">
        <div class="ps__lab">
          <b>{{ t('subagents.promptSuggestion.modelLabel') }}</b>
        </div>
        <div class="ps__ctl">
          <GoalEvaluatorModelSelect
            :model-value="modelId"
            :choices="choices"
            @update:model-value="onModel"
          />
        </div>
      </div>

      <div v-if="!selected || showEffort" class="ps__row" :class="{ 'ps__row--dirty': dirty }">
        <div class="ps__lab">
          <b>{{ t('subagents.promptSuggestion.effortLabel') }}</b>
          <span v-if="hint" class="ps__hint" data-prompt-suggestion-hint>{{ hint }}</span>
          <span
            v-if="showReset"
            class="ps__link"
            role="button"
            tabindex="0"
            data-prompt-suggestion-reset
            @click="resetEffort"
            @keydown.enter.prevent="resetEffort"
            @keydown.space.prevent="resetEffort"
          >{{ t('subagents.promptSuggestion.effortReset') }}</span>
        </div>
        <div class="ps__ctl">
          <select
            v-if="showEffort"
            class="ps__select"
            data-prompt-suggestion-effort
            :value="draftEffort"
            @change="onEffortChange"
          >
            <option v-for="option in effortOptions" :key="option.value" :value="option.value">
              {{ option.label }}
            </option>
          </select>
        </div>
      </div>
    </div>

    <div class="ps__tray" :class="{ 'ps__tray--open': trayOpen }">
      <div class="ps__tray-in">
        <div class="ps__tray-bar">
          <span v-if="savedNotice" class="ps__ok" data-prompt-suggestion-saved>✓ {{ t('subagents.promptSuggestion.saved') }}</span>
          <span v-if="refusal?.message" class="ps__err" role="alert">{{ refusal.message }}</span>
          <button type="button" class="ps__btn" data-prompt-suggestion-discard @click="discard">
            {{ t('subagents.promptSuggestion.discard') }}
          </button>
          <button
            type="button"
            class="ps__btn ps__btn--pri"
            data-prompt-suggestion-save
            :disabled="saving"
            @click="save"
          >
            {{ t('subagents.promptSuggestion.save') }}
          </button>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
/**
 * The idle composer's next-step suggestion block (plan 453): one global row for
 * the whole install, because the suggestion is dispatched by the system rather
 * than by a primary agent. Only two things are configurable — the model and the
 * thinking level — and both live in the page's own form, one group save each.
 *
 * An empty row follows the conversation's own model and its own level, which
 * is what the suggestion has always done.
 */
import { computed, onBeforeUnmount, ref, watch } from 'vue'

// The goal evaluator's clearable model picker, unchanged: it answers a configured
// row's id and knows nothing about the callers it serves.
import GoalEvaluatorModelSelect from '@/components/settings/GoalEvaluatorModelSelect.vue'
import type { SettingsGroup } from '@/lib/settingsSchema'
import { effortLevelLabel, preselectedEffort } from '@/lib/effortLabel'
import { useModelChoices } from '@/composables/useModelChoices'
import { useI18n } from '@/locales'

import type { SettingsRefusal, useSettingsForm } from '@/components/settings/form/useSettingsForm'

const props = withDefaults(defineProps<{ form: ReturnType<typeof useSettingsForm>; bare?: boolean }>(), { bare: false })

const MODEL_PATH = 'agents.prompt_suggestion.model'
const EFFORT_PATH = 'agents.prompt_suggestion.reasoning_effort'

const { t } = useI18n()
const { choices, ensureChoices } = useModelChoices()
ensureChoices()

/** The group the page's own save/dirty machinery reads: two fields, one save. */
const group: SettingsGroup = {
  id: 'prompt-suggestion-model',
  titleKey: 'subagents.promptSuggestion.title',
  fields: [
    { path: MODEL_PATH, kind: 'model' },
    { path: EFFORT_PATH, kind: 'effort' },
  ],
}

const modelId = computed(() => String(props.form.draft.value[MODEL_PATH] ?? ''))
/** The level in force, always a concrete one once a model with levels is chosen. */
const draftEffort = computed(() => String(props.form.draft.value[EFFORT_PATH] ?? ''))
const selected = computed(() => choices.value.find((choice) => choice.id === modelId.value) ?? null)
/** The level a picker opens on: the row's own, else the one nearest medium. */
const preselected = computed(() => preselectedEffort(selected.value?.defaultEffort, selected.value?.efforts ?? []))
/** A model with no levels has no level to show: the field is hidden. */
const showEffort = computed(() => (selected.value?.efforts ?? []).length > 0)

const effortOptions = computed(() => {
  if (!selected.value) return []
  const options: { value: string; label: string }[] = []
  for (const level of selected.value.efforts ?? []) {
    options.push({ value: level, label: effortLevelLabel(level) })
  }
  // A stored level the row no longer offers still has to be readable — and
  // selectable, so the reader can see what is actually configured.
  if (draftEffort.value && !(selected.value.efforts ?? []).includes(draftEffort.value)) {
    options.push({ value: draftEffort.value, label: effortLevelLabel(draftEffort.value) })
  }
  return options
})

const hint = computed(() => {
  // A level is the model row's, so without one there is nothing to pick and the
  // block says which setting to choose first (the subagent drawer's own words).
  if (!selected.value) return t('subagents.effortNeedsModel')
  return t('subagents.promptSuggestion.hintScope')
})

/** The link is on while the level in force is not the one the row would open on. */
const showReset = computed(() => Boolean(selected.value) && draftEffort.value !== preselected.value)

const dirty = computed(() => props.form.groupDirty(group))
const saving = ref(false)
const refusal = ref<SettingsRefusal | null>(null)
const savedNotice = ref(false)
const trayOpen = computed(() => dirty.value || savedNotice.value || Boolean(refusal.value?.message))
let noticeTimer: ReturnType<typeof setTimeout> | undefined

/** Choosing a row (or clearing the choice) starts the level over: the watcher
 *  below preselects one whenever the row offers levels. */
function onModel(next: string): void {
  props.form.setValue(MODEL_PATH, next)
  props.form.setValue(EFFORT_PATH, '')
  refusal.value = null
}

/** The level the reader picked. */
function onEffortChange(event: Event): void {
  const next = (event.target as HTMLSelectElement).value
  props.form.setValue(EFFORT_PATH, next)
  refusal.value = null
}

/** 「恢复为模型默认」: back to the level the row opens on. */
function resetEffort(): void {
  props.form.setValue(EFFORT_PATH, preselected.value)
  refusal.value = null
}

/**
 * A row with levels pins one, so nothing is ever stored as "whatever the model
 * runs on": the level the picker opens on is written into the form (owner
 * 2026-12-03). Watching the id rather than the object: `choices` is re-assigned
 * as a whole, and a fresh object for the same row must not re-preselect.
 */
watch(
  () => selected.value?.id,
  () => {
    const efforts = selected.value?.efforts ?? []
    if (!efforts.length) return
    if (!efforts.includes(draftEffort.value)) {
      props.form.setValue(EFFORT_PATH, preselected.value)
    }
  },
  { immediate: true },
)

async function save(): Promise<void> {
  saving.value = true
  refusal.value = null
  const result = await props.form.saveGroup(group)
  saving.value = false
  if (result) {
    refusal.value = result
    return
  }
  savedNotice.value = true
  if (noticeTimer) clearTimeout(noticeTimer)
  noticeTimer = setTimeout(() => {
    savedNotice.value = false
  }, 2500)
}

function discard(): void {
  props.form.cancelGroup(group)
  refusal.value = null
}

onBeforeUnmount(() => {
  if (noticeTimer) clearTimeout(noticeTimer)
})
</script>

<style scoped>
/* The plan reviewer's block, one row up: same rhythm, same tray. */
.ps {
  margin-top: 36px;
}
.ps__head {
  display: flex;
  align-items: baseline;
  gap: 10px;
  padding-bottom: 10px;
  border-bottom: 1px solid var(--forebrain-divider);
}
.ps__head h3 {
  margin: 0;
  font-size: 14px;
  font-weight: 600;
  color: var(--forebrain-text);
  white-space: nowrap;
}
.ps__row {
  position: relative;
  display: grid;
  grid-template-columns: minmax(0, 1fr) 360px;
  column-gap: 24px;
  align-items: center;
  padding: 12px 0 12px 16px;
}
.ps__row + .ps__row {
  border-top: 1px solid var(--forebrain-divider);
}
/* The unsaved marker: a line down the row's left edge while the draft differs. */
.ps__row--dirty::before {
  content: '';
  position: absolute;
  left: 0;
  top: 8px;
  bottom: 8px;
  width: 2px;
  border-radius: 2px;
  background: var(--forebrain-brand-1);
}
.ps__lab {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}
.ps__lab > b {
  font-size: 13px;
  font-weight: 500;
  color: var(--forebrain-text);
}
.ps__hint {
  font-size: 12px;
  line-height: 1.5;
  color: var(--forebrain-muted-text);
}
.ps__link {
  align-self: flex-start;
  font-size: 12px;
  color: var(--forebrain-brand-1);
  cursor: pointer;
}
.ps__ctl {
  min-width: 0;
}
.ps__select {
  width: 100%;
  height: 32px;
  padding: 0 8px;
  border: 1px solid var(--forebrain-divider);
  border-radius: 6px;
  background: var(--forebrain-input-bg);
  font-size: 13px;
  color: var(--forebrain-text);
}
/* 未选模型时置灰并禁用：一个下拉，两个 placeholder 同一种灰。 */
.ps__select--unset,
.ps__select:disabled {
  background: var(--forebrain-bg-alt);
  color: var(--forebrain-muted-text);
  cursor: not-allowed;
}
/* The save bar, collapsed to nothing until a row differs or a save landed. */
.ps__tray {
  display: grid;
  grid-template-rows: 0fr;
  transition: grid-template-rows 0.24s ease;
}
.ps__tray--open {
  grid-template-rows: 1fr;
}
.ps__tray-in {
  min-height: 0;
  overflow: hidden;
}
.ps__tray-bar {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: 8px;
  padding: 12px 0 2px 16px;
  border-top: 1px solid var(--forebrain-divider);
  margin-top: 2px;
}
.ps__ok {
  margin-right: auto;
  font-size: 12px;
  color: var(--forebrain-brand-1);
}
.ps__err {
  margin-right: auto;
  font-size: 12px;
  color: var(--forebrain-danger);
}
.ps__btn {
  border-radius: 8px;
  padding: 5px 14px;
  font-size: 13px;
  color: var(--forebrain-text-2);
  cursor: pointer;
}
.ps__btn--pri {
  background: var(--forebrain-brand-1);
  color: #fff;
}
.ps__btn:disabled {
  opacity: 0.6;
  cursor: not-allowed;
}
</style>
