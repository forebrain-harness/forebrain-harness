<template>
  <!-- The panel's settings page (plan 438) draws these as the prototype's own
       rows: a label over its control, native checkboxes, and a plain textarea
       for the request parameters. The web drawer keeps the rows below. -->
  <div v-if="page" class="caps">
    <div class="mf-field">
      <span class="mf-label">{{ t('models.capsInputs') }}</span>
      <div class="mf-caps">
        <label v-for="box in inputBoxes" :key="box.key" class="mf-check">
          <input
            type="checkbox"
            :checked="Boolean(draft[box.key])"
            :data-cap="box.key"
            @change="setFlag(box.key, ($event.target as HTMLInputElement).checked)"
          />
          <span>{{ t(box.label) }}</span>
        </label>
      </div>
    </div>

    <div class="mf-field">
      <label class="mf-switch-row">
        <span>{{ t('models.subagentAllowed') }}</span>
        <input class="mf-switch" type="checkbox" role="switch" :checked="subagentAllowed" data-testid="models-subagent-allowed"
          @change="emit('update:subagentAllowed', ($event.target as HTMLInputElement).checked)" />
      </label>
    </div>

    <div class="mf-field">
      <label class="mf-switch-row">
        <span>{{ t('models.capsReasoning') }}</span>
        <input class="mf-switch" type="checkbox" role="switch" :checked="draft.reasoning !== false" data-switch="reasoning"
          @change="setFlag('reasoning', ($event.target as HTMLInputElement).checked)" />
      </label>
    </div>

    <!-- A source that listed the levels answered the question: the levels are
         the dropdown's own options, so they are not offered again as boxes.
         Both hide while thinking is off: a model that does not think has no
         levels to give (owner 2026-12-05), and a protocol that carries no
         effort parameter has nothing to offer either. -->
    <div v-if="!effortsKnown && !catalogHit && reasoningOn && pickableLevels.length" class="mf-field">
      <span class="mf-label">{{ t('models.capsEfforts') }}</span>
      <div class="mf-caps">
        <label v-for="level in pickableLevels" :key="level" class="mf-check">
          <input
            type="checkbox"
            :checked="draftEfforts.includes(level)"
            :data-effort="level"
            @change="toggleEffort(level, ($event.target as HTMLInputElement).checked)"
          />
          <span>{{ effortLevelLabel(level) }}</span>
        </label>
      </div>
    </div>

    <!-- The level is a required field where the model has levels (owner
         2026-12-03): the dropdown is the only control and it always holds a
         value, so there is no 「默认」 entry to go back to. Its arrow is the
         page's own chevron inside the control, never the browser's. -->
    <div v-if="options.length && reasoningOn" class="mf-field">
      <label class="mf-label" :for="effortId">{{ t('models.pageDefaultEffort') }}</label>
      <div class="mf-select">
        <select
          :id="effortId"
          class="mf-control"
          :value="defaultEffort"
          data-field="defaultEffort"
          @change="emit('update:defaultEffort', ($event.target as HTMLSelectElement).value)"
        >
          <option v-for="level in options" :key="level" :value="level">{{ effortLevelLabel(level) }}</option>
        </select>
        <svg class="mf-chevron" viewBox="0 0 16 16" aria-hidden="true"><path d="m4 6 4 4 4-4" /></svg>
      </div>
    </div>
    <div v-else-if="effortsLoading && reasoningOn && !catalogHit" class="mf-field">
      <span class="mf-label">{{ t('models.pageDefaultEffort') }}</span>
      <span class="mf-note">{{ t('models.capsEffortLoading') }}</span>
    </div>

    <!-- 「上下文窗口」 and 「最大输出」 are sliders (owner 2026-12-05): a thick
         rounded rail, an upright bar for the thumb, and one tick with its K/M
         label per stop. No unit, no note, no box: what a token is needs no
         explaining here. The whole rail is the hit area, so nobody has to aim
         at a six-pixel bar; the hidden range input keeps the keyboard. -->
    <div class="mf-field">
      <label class="mf-label" :for="contextId">{{ t('models.capsContext') }}</label>
      <div
        class="mf-range"
        :style="{ '--p': String(progress('contextWindow')) }"
        @pointerdown="onPress('contextWindow', $event)"
        @pointermove="onMove('contextWindow', $event)"
        @pointerup="onRelease"
        @pointercancel="onRelease"
      >
        <div class="mf-rail"><div class="mf-fill" /></div>
        <div class="mf-thumb" />
        <input
          :id="contextId"
          ref="contextInput"
          type="range"
          min="0"
          :max="stopsFor('contextWindow').length - 1"
          step="1"
          :value="stopIndex('contextWindow')"
          :aria-valuetext="currentLabel('contextWindow')"
          data-field="contextWindow"
          @input="onInput('contextWindow', $event)"
        />
      </div>
      <div class="mf-scale">
        <template v-for="(stop, index) in stopsFor('contextWindow')" :key="index">
          <span class="mf-tick" :style="{ left: at(index, 'contextWindow') }" />
          <span
            v-if="drawsLabel('contextWindow', index)"
            class="mf-tick-label"
            :class="labelClass('contextWindow', index)"
            :data-index="index"
            :style="{ left: at(index, 'contextWindow') }"
          >{{ tokenLabel(stop) }}</span>
        </template>
      </div>
    </div>

    <div class="mf-field">
      <label class="mf-label" :for="maxOutputId">{{ t('models.capsMaxOutput') }}</label>
      <div
        class="mf-range"
        :style="{ '--p': String(progress('maxOutput')) }"
        @pointerdown="onPress('maxOutput', $event)"
        @pointermove="onMove('maxOutput', $event)"
        @pointerup="onRelease"
        @pointercancel="onRelease"
      >
        <div class="mf-rail"><div class="mf-fill" /></div>
        <div class="mf-thumb" />
        <input
          :id="maxOutputId"
          ref="outputInput"
          type="range"
          min="0"
          :max="stopsFor('maxOutput').length - 1"
          step="1"
          :value="stopIndex('maxOutput')"
          :aria-valuetext="currentLabel('maxOutput')"
          data-field="maxOutput"
          @input="onInput('maxOutput', $event)"
        />
      </div>
      <div class="mf-scale">
        <template v-for="(stop, index) in stopsFor('maxOutput')" :key="index">
          <span class="mf-tick" :style="{ left: at(index, 'maxOutput') }" />
          <span
            v-if="drawsLabel('maxOutput', index)"
            class="mf-tick-label"
            :class="labelClass('maxOutput', index)"
            :data-index="index"
            :style="{ left: at(index, 'maxOutput') }"
          >{{ tokenLabel(stop) }}</span>
        </template>
      </div>
    </div>

    <div class="mf-field">
      <label class="mf-label" :for="paramsId">{{ t('models.params') }}</label>
      <textarea
        :id="paramsId"
        class="mf-control mf-mono mf-params"
        :value="params"
        :placeholder='`{"temperature":0.2}`'
        :aria-invalid="paramsError ? 'true' : undefined"
        :aria-describedby="paramsError ? `${paramsId}-error` : undefined"
        spellcheck="false"
        data-testid="models-params"
        @input="emit('update:params', ($event.target as HTMLTextAreaElement).value)"
      ></textarea>
      <p v-if="paramsError" :id="`${paramsId}-error`" class="mf-error" role="alert">{{ paramsError }}</p>
    </div>
  </div>

  <div v-else class="caps">
    <div class="caps__rows">
      <!-- 「支持的输入」: the name and its four boxes share one line (§Step 4). -->
      <div class="caps__row caps__row--inline">
        <div class="caps__label"><b>{{ t('models.capsInputs') }}</b></div>
        <div class="caps__ctl caps__checks">
          <label v-for="box in inputBoxes" :key="box.key" class="caps__check">
            <input
              type="checkbox"
              :checked="Boolean(draft[box.key])"
              :data-cap="box.key"
              @change="setFlag(box.key, ($event.target as HTMLInputElement).checked)"
            />
            {{ t(box.label) }}
          </label>
        </div>
      </div>

      <div class="caps__row">
        <div class="caps__label"><b>{{ t('models.capsReasoning') }}</b></div>
        <div class="caps__ctl">
          <SwitchComponent
            :model-value="draft.reasoning !== false"
            :aria-label="t('models.capsReasoning')"
            data-switch="reasoning"
            @update:model-value="setFlag('reasoning', $event)"
          />
        </div>
      </div>

      <!-- A source that listed the levels answered the question: the levels are
           the dropdown's own options, so they are not offered again as boxes. -->
      <div v-if="!effortsKnown && !catalogHit && reasoningOn && pickableLevels.length" class="caps__row caps__row--stack">
        <div class="caps__label"><b>{{ t('models.capsEfforts') }}</b></div>
        <div class="caps__ctl caps__checks">
          <label v-for="level in pickableLevels" :key="level" class="caps__check">
            <input
              type="checkbox"
              :checked="draftEfforts.includes(level)"
              :data-effort="level"
              @change="toggleEffort(level, ($event.target as HTMLInputElement).checked)"
            />
            {{ effortLevelLabel(level) }}
          </label>
        </div>
      </div>

      <!-- The level is a required field where the model has levels (owner
           2026-12-03): the dropdown is the only control and it always holds a
           value, so there is no 「默认」 entry to go back to. A model that has
           none shows no field at all; from the moment the lookup starts —
           provider and name both set, its debounce included — the row says so
           instead, which is part of why Save is not available yet. -->
      <div v-if="options.length && reasoningOn" class="caps__row">
        <div class="caps__label"><b>{{ t('models.capsEffort') }}</b></div>
        <div class="caps__ctl">
          <Select
            :model-value="defaultEffort"
            @update:model-value="(next) => emit('update:defaultEffort', String(next))"
          >
            <SelectTrigger class="caps__input" :aria-label="t('models.capsEffort')" data-field="defaultEffort">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem v-for="level in options" :key="level" :value="level">
                {{ effortLevelLabel(level) }}
              </SelectItem>
            </SelectContent>
          </Select>
        </div>
      </div>
      <div v-else-if="effortsLoading && reasoningOn && !catalogHit" class="caps__row">
        <div class="caps__label"><b>{{ t('models.capsEffort') }}</b></div>
        <div class="caps__ctl"><span class="caps__hint">{{ t('models.capsEffortLoading') }}</span></div>
      </div>

      <div class="caps__row">
        <div class="caps__label"><b>{{ t('models.capsContext') }}</b></div>
        <div class="caps__ctl">
          <span class="caps__num">
            <input
              type="text"
              inputmode="numeric"
              :value="draft.contextWindow ?? ''"
              :placeholder="placeholder(catalog.contextWindow)"
              :aria-label="t('models.capsContext')"
              data-field="contextWindow"
              @input="setNumber('contextWindow', ($event.target as HTMLInputElement).value)"
            />
            <em>{{ t('models.capsTokens') }}</em>
          </span>
        </div>
      </div>

      <div class="caps__row">
        <div class="caps__label"><b>{{ t('models.capsMaxOutput') }}</b></div>
        <div class="caps__ctl">
          <span class="caps__num">
            <input
              type="text"
              inputmode="numeric"
              :value="draft.maxOutput ?? ''"
              :placeholder="placeholder(catalog.maxOutput)"
              :aria-label="t('models.capsMaxOutput')"
              data-field="maxOutput"
              @input="setNumber('maxOutput', ($event.target as HTMLInputElement).value)"
            />
            <em>{{ t('models.capsTokens') }}</em>
          </span>
        </div>
      </div>

      <!-- 请求参数 is a block of its own, not one row among the others. -->
      <div class="caps__json">
        <div class="caps__json-head">
          <b>{{ t('models.params') }}</b>
          <span v-if="prettyNote === 'ok'" class="caps__ok">{{ t('models.paramsPrettyOk') }}</span>
          <span v-else-if="prettyNote === 'bad'" class="caps__bad">{{ t('models.paramsPrettyBad') }}</span>
          <Button
            type="button"
            variant="ghost"
            class="forebrain-btn forebrain-btn--ghost h-[26px] px-2.5 text-xs"
            data-testid="models-params-pretty"
            @click="pretty"
          >
            {{ t('models.paramsPretty') }}
          </Button>
        </div>
        <ParamsJsonField
          :model-value="params"
          :invalid="prettyNote === 'bad'"
          :aria-label="t('models.params')"
          @update:model-value="(next) => emit('update:params', next)"
        />
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
/**
 * The model form's capability rows (plan 266; flattened, no group, owner
 * 2026-12-03): what the model accepts, how it thinks, how much it holds, and
 * the request parameters merged into every call.
 *
 * Every control starts at the value the catalog reports — that is why the
 * switches and boxes are two-state rather than three: an untouched control *is*
 * 「follow the catalog」, and the caller stores an override only for the ones the
 * person changed. The thinking levels are read from `effortsKnown`: a source that
 * listed them (the vendor's own model list, or models.dev) answers the question,
 * so the boxes would be a second, weaker way to say the same thing.
 */
import { computed, ref } from 'vue'
import { Button } from '@repo/shadcn-vue/components/ui/button'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@repo/shadcn-vue/components/ui/select'

import SwitchComponent from '@/components/common/SwitchComponent.vue'
import ParamsJsonField from '@/components/models/ParamsJsonField.vue'
import { EFFORT_CHOICES, effortLevelLabel } from '@/lib/effortLabel'
import { MODEL_CAPABILITIES } from '@/lib/modelCaps'
import type { LlmModelCaps } from '@/lib/api'
import { useI18n } from '@/locales'

const props = withDefaults(
  defineProps<{
    /** The values as they stand: the catalog's, with the row's overrides on top. */
    draft: LlmModelCaps
    /** The catalog's own values, which a control's placeholder shows. */
    catalog: LlmModelCaps
    /** The thinking levels this model's levels were checked with. */
    draftEfforts: string[]
    /** Levels a source listed; empty when none did. */
    sourceEfforts: string[]
    /** Every level the protocol can send (the caller's last capability answer):
     *  the boxes offer these alone, 「关闭」 among them. */
    sendableLevels: string[]
    effortsKnown: boolean
    /** The catalog names this model (a matched entry): its levels are the
     *  catalog's business, so the level group stays hidden whatever the row
     *  stored — a hit that names no levels offers none. */
    catalogHit?: boolean
    /** The default-effort dropdown's levels, in picker order: the levels as the
     *  catalog lists them (「关闭」 only where the catalog declares it), or —
     *  for a model the catalog does not know — the levels ticked by hand,
     *  「关闭」 among them once it is ticked. The caller computes them, because
     *  it is also the one that has to reset a stored default those levels no
     *  longer offer. */
    options: string[]
    effortsLoading?: boolean
    params: string
    /** Drawn as the panel's settings page (plan 438): the prototype's own rows,
     *  with the page's own validation message under the parameters. */
    page?: boolean
    /** Whether the agent may pick this row for a subagent on its own; the page
     *  draws it as one of the prototype's switch rows. */
    subagentAllowed?: boolean
    paramsError?: string
  }>(),
  { effortsLoading: false, page: false, subagentAllowed: false, paramsError: '', catalogHit: false },
)

const emit = defineEmits<{
  'update:draft': [draft: LlmModelCaps]
  'update:draftEfforts': [levels: string[]]
  'update:params': [text: string]
  'update:defaultEffort': [level: string]
  'update:subagentAllowed': [allowed: boolean]
}>()

const { t } = useI18n()

/** Thinking is on unless the row says it is off: the levels and their dropdown
 *  belong to a model that thinks, so they hide while this is false. */
const reasoningOn = computed(() => props.draft.reasoning !== false)

/** The ids the page's labels point at: a label's `for` has to name the control
 *  itself, and these rows are drawn twice in one document only when the drawer
 *  and the page are both mounted, which never happens. */
const effortId = 'mf-default-effort'
const contextId = 'mf-context-window'
const maxOutputId = 'mf-max-output'
const paramsId = 'mf-params'

/** The fixed stops between a row's floor and its ceiling, four times apart, so
 *  every label has room and the thumb lands on round numbers. */
const LADDER = [1000, 4000, 16000, 64000, 256000, 1000000, 4000000, 16000000]
/** The round values a floor may land on. */
const NICE = [
  1000, 2000, 4000, 8000, 16000, 32000, 64000, 128000, 256000, 512000, 1000000, 2000000, 4000000, 8000000, 16000000,
]
/** The ceiling both rows use when models.json carries no context for this model. */
const DEFAULT_MAX = 1000000

type SliderKey = 'contextWindow' | 'maxOutput'

/** The output limit the row answers with: the catalog's own when it states
 *  one, else 1M and never past the context window. The gateway sends no 0. */
function effectiveOutput(): number {
  const stated = props.catalog.maxOutput
  if (stated !== undefined) return stated
  return Math.min(DEFAULT_MAX, props.catalog.contextWindow ?? DEFAULT_MAX)
}

/** The row's own value from the catalog. */
function officialFor(key: SliderKey): number | undefined {
  return key === 'contextWindow' ? props.catalog.contextWindow : effectiveOutput()
}

/** A token count in K or M: 1M and 128K, never a raw number. */
function tokenLabel(value: number): string {
  if (value >= 1000000) {
    const millions = Math.round((value / 1000000) * 10) / 10
    return `${Number.isInteger(millions) ? millions : millions.toFixed(1)}M`
  }
  return `${Math.round(value / 1000)}K`
}

/** The largest round value not above the one asked for. */
function niceFloor(value: number): number {
  let best = NICE[0]
  for (const step of NICE) if (step <= value) best = step
  return best
}

/** The stops one row offers. The context window is the ceiling of its own row
 *  (1M when models.json has none); an output the catalog states above it keeps
 *  what it declared, and one it does not state answers with 1M capped by the
 *  window. The floor is a fraction of that ceiling, an eighth for the window
 *  and a thirty-second for the output, so no row offers a value too small to
 *  mean anything. The row's own official value joins the stops when it is not
 *  one of them, so the thumb can rest exactly on what the catalog says. */
function stopsFor(key: SliderKey): number[] {
  const context = props.catalog.contextWindow ?? DEFAULT_MAX
  // The context window is the ceiling of its own row; an output the catalog
  // states above it keeps what it declared.
  const max = key === 'contextWindow' ? context : Math.max(context, effectiveOutput())
  const official = officialFor(key)
  const min = niceFloor(max / (key === 'contextWindow' ? 8 : 32))
  if (min >= max) return [max]
  let stops = [min, ...LADDER.filter((value) => value > min && value < max), max]
  if (official !== undefined && official > min && official < max && !stops.includes(official)) {
    stops = [...stops, official].sort((a, b) => a - b)
  }
  return stops
}

/** Where an untouched row sits: on its own official value when that is a stop,
 *  on the floor when the official value is below it, else on the ceiling. */
function restIndex(key: SliderKey): number {
  const stops = stopsFor(key)
  const official = officialFor(key)
  const officialIndex = official === undefined ? -1 : stops.indexOf(official)
  if (officialIndex >= 0) return officialIndex
  if (official !== undefined && official < stops[0]) return 0
  return stops.length - 1
}

/** The stop the thumb is on: the stored value's own stop, the nearest one when
 *  an older row stores a value no stop names, and the resting stop while the
 *  row is untouched. */
function stopIndex(key: SliderKey): number {
  const stops = stopsFor(key)
  const stored = props.draft[key]
  if (stored === undefined) return restIndex(key)
  const exact = stops.indexOf(stored)
  if (exact >= 0) return exact
  let best = 0
  let distance = Math.abs(stops[0] - stored)
  for (let index = 1; index < stops.length; index += 1) {
    const next = Math.abs(stops[index] - stored)
    if (next < distance) {
      best = index
      distance = next
    }
  }
  return best
}

/** How far along the rail the thumb sits, 0 to 1. */
function progress(key: SliderKey): number {
  const stops = stopsFor(key)
  return stops.length > 1 ? stopIndex(key) / (stops.length - 1) : 0
}

/** A stop's place on the rail: the thumb's travel is inset 4px at each end, so
 *  the first and last stops sit inside the rounded corners. */
function at(index: number, key: SliderKey): string {
  const stops = stopsFor(key)
  return `calc(4px + (100% - 8px) * ${stops.length > 1 ? index / (stops.length - 1) : 0})`
}

/** Two neighbours that round to the same K would read as one label twice: the
 *  row's own value keeps its label, the fixed one steps aside. */
function drawsLabel(key: SliderKey, index: number): boolean {
  const stops = stopsFor(key)
  const texts = stops.map(tokenLabel)
  const official = officialFor(key)
  const officialIndex = official === undefined ? -1 : stops.indexOf(official)
  const twin = texts[index - 1] === texts[index] || texts[index + 1] === texts[index]
  return !twin || index === officialIndex
}

function labelClass(key: SliderKey, index: number): Record<string, boolean> {
  const stops = stopsFor(key)
  return {
    'mf-tick-label--current': index === stopIndex(key),
    'mf-tick-label--start': index === 0,
    'mf-tick-label--end': index === stops.length - 1,
  }
}

/** What the current stop reads, and what a screen reader hears in place of the
 *  raw index the control carries. */
function currentLabel(key: SliderKey): string {
  return tokenLabel(stopsFor(key)[stopIndex(key)])
}

/** Moving the thumb stores that stop's value — the same shape `setNumber`
 *  writes for the drawer. An untouched row stores nothing, so the drawer
 *  writes no override for it. */
function setStop(key: SliderKey, index: number): void {
  if (!Number.isFinite(index)) return
  const stops = stopsFor(key)
  const bounded = Math.min(stops.length - 1, Math.max(0, Math.trunc(index)))
  if (stops[bounded] === props.draft[key]) return
  emit('update:draft', { ...props.draft, [key]: stops[bounded] })
}

function onInput(key: SliderKey, event: Event): void {
  setStop(key, Number((event.target as HTMLInputElement).value))
}

const contextInput = ref<HTMLInputElement | null>(null)
const outputInput = ref<HTMLInputElement | null>(null)
let dragging: SliderKey | null = null

function inputFor(key: SliderKey): HTMLInputElement | null {
  return key === 'contextWindow' ? contextInput.value : outputInput.value
}

/** The stop nearest to where the pointer is, measured along the rail's own
 *  travel. */
function nearestStop(key: SliderKey, clientX: number): number {
  const box = inputFor(key)?.closest('.mf-range')?.getBoundingClientRect()
  const stops = stopsFor(key)
  if (!box) return stopIndex(key)
  const p = Math.min(1, Math.max(0, (clientX - box.left - 4) / (box.width - 8)))
  return Math.round(p * (stops.length - 1))
}

/** The whole rail is the hit area: a press jumps to the nearest stop and a
 *  drag follows, so nobody has to aim at a six-pixel bar. The hidden input
 *  takes the focus, which is what keeps the arrow keys working. */
function onPress(key: SliderKey, event: PointerEvent): void {
  dragging = key
  try {
    ;(event.currentTarget as HTMLElement).setPointerCapture(event.pointerId)
  } catch {
    // A synthetic pointer has nothing to capture; the drag still works while
    // the pointer stays over the rail.
  }
  inputFor(key)?.focus()
  setStop(key, nearestStop(key, event.clientX))
}

function onMove(key: SliderKey, event: PointerEvent): void {
  if (dragging === key) setStop(key, nearestStop(key, event.clientX))
}

function onRelease(): void {
  dragging = null
}

/** The levels a person may tick: what the protocol can send, in the picker's
 *  order, 「关闭」 first when it is among them (owner 2026-12-06). */
const pickableLevels = computed(() => EFFORT_CHOICES.filter((level) => props.sendableLevels.includes(level)))

const inputBoxes = MODEL_CAPABILITIES

const defaultEffort = computed(() => String(props.draft.defaultEffort ?? ''))

/** The catalog's own number, as the box's placeholder — the number, nothing more. */
function placeholder(value: number | undefined): string {
  return value === undefined || value === null ? '' : String(value)
}

function setFlag(key: keyof LlmModelCaps, value: boolean): void {
  emit('update:draft', { ...props.draft, [key]: value })
}

function toggleEffort(level: string, checked: boolean): void {
  const kept = props.draftEfforts.filter((entry) => entry !== level)
  const next = checked ? [...kept, level] : kept
  // The order is the levels' own, so a stored list reads the same however the
  // person ticked it.
  emit(
    'update:draftEfforts',
    EFFORT_CHOICES.filter((entry) => next.includes(entry)),
  )
}

function setNumber(key: 'contextWindow' | 'maxOutput', raw: string): void {
  const digits = raw.replace(/[^0-9]/g, '')
  const next = { ...props.draft }
  if (digits === '') delete next[key]
  else next[key] = Number(digits)
  emit('update:draft', next)
}

/** 「格式化」 rewrites the text only when it parses: a broken document is left
 *  exactly as typed, with the reason on the toolbar. */
const prettyNote = ref<'' | 'ok' | 'bad'>('')
function pretty(): void {
  const raw = props.params.trim()
  if (!raw) {
    prettyNote.value = ''
    return
  }
  try {
    emit('update:params', JSON.stringify(JSON.parse(raw), null, 2))
    prettyNote.value = 'ok'
  } catch {
    prettyNote.value = 'bad'
  }
}
</script>

<style scoped>
.caps__hint {
  font-size: 12px;
  color: var(--forebrain-muted-text);
}
.caps__row {
  display: grid;
  grid-template-columns: minmax(0, 1fr) 230px;
  column-gap: 16px;
  align-items: center;
  padding: 11px 0;
  border-bottom: 1px solid var(--forebrain-divider);
}
.caps__row:last-child {
  border-bottom: 0;
}
.caps__row--inline {
  grid-template-columns: auto minmax(0, 1fr);
}
.caps__row--stack {
  grid-template-columns: minmax(0, 1fr);
  row-gap: 8px;
}
.caps__label b {
  font-size: 13px;
  font-weight: 500;
  color: var(--forebrain-text);
}
.caps__ctl {
  display: flex;
  justify-content: flex-end;
}
.caps__row--inline .caps__ctl,
.caps__row--stack .caps__ctl {
  justify-content: flex-start;
}
.caps__checks {
  display: flex;
  flex-wrap: wrap;
  gap: 8px 16px;
}
.caps__row--inline .caps__checks {
  flex-wrap: nowrap;
}
.caps__check {
  display: inline-flex;
  align-items: center;
  gap: 7px;
  font-size: 12.5px;
  color: var(--forebrain-text);
  white-space: nowrap;
  cursor: pointer;
}
.caps__check input {
  width: 15px;
  height: 15px;
  accent-color: var(--forebrain-brand-1);
}
.caps__input {
  height: 32px;
  width: 100%;
  font-size: 12.5px;
}
.caps__num {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  width: 100%;
  height: 32px;
  padding: 0 10px;
  border: 1px solid var(--forebrain-divider-strong);
  border-radius: 6px;
  background: var(--forebrain-input-bg);
}
.caps__num:focus-within {
  border-color: var(--forebrain-brand-1);
  box-shadow: 0 0 0 3px var(--forebrain-brand-soft);
}
.caps__num input {
  flex: 1;
  min-width: 0;
  border: 0;
  outline: none;
  background: transparent;
  font-size: 13px;
  font-variant-numeric: tabular-nums;
  color: var(--forebrain-text);
}
.caps__num input::placeholder {
  color: var(--forebrain-muted-text);
}
.caps__num em {
  font-style: normal;
  font-size: 12px;
  color: var(--forebrain-muted-text);
  white-space: nowrap;
}
.caps__json {
  margin-top: 14px;
  padding-top: 12px;
  border-top: 1px solid var(--forebrain-divider);
}
.caps__json-head {
  display: flex;
  align-items: baseline;
  gap: 10px;
  margin-bottom: 8px;
}
.caps__json-head b {
  font-size: 13px;
  font-weight: 500;
  color: var(--forebrain-text);
  white-space: nowrap;
}
.caps__json-head span {
  font-size: 12px;
  color: var(--forebrain-muted-text);
  flex: 1;
  min-width: 0;
}
.caps__json-head span.caps__ok {
  flex: none;
  color: var(--forebrain-success);
}
.caps__json-head span.caps__bad {
  flex: none;
  color: var(--forebrain-danger);
}
.caps__json-head :deep(.forebrain-btn) {
  flex: none;
}
</style>
