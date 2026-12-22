<template>
  <!-- The positioning context is the "+" itself: the sheet opens right above the
       button that opened it, its left edge on the button's, never hovering over
       the whole composer. -->
  <div ref="rootRef" class="relative">
    <button
      ref="plusRef"
      type="button"
      class="forebrain-chip-btn forebrain-plus-btn h-7! w-7! justify-center! px-0!"
      :class="{ 'forebrain-plus-btn--plan': planOn }"
      :disabled="disabled"
      v-tip:top="open ? '' : plusLabel"
      :aria-label="plusLabel"
      aria-haspopup="menu"
      :aria-expanded="open"
      data-testid="composer-plus"
      @click="toggle"
    >
      <Plus class="size-4!" aria-hidden="true" />
      <span v-if="fullAccessOn" class="forebrain-plus-dot" data-testid="plus-full-access-dot" aria-hidden="true" />
    </button>
    <div v-if="open" class="forebrain-plus-pop" role="menu" :aria-label="t('chat.plusAdd')" :style="{ width: `${sheetWidth}px` }">
      <!-- Plan mode and Full Access: the two switches lead the sheet. The bar's
           only left control is the "+" itself; a switch toggles in place and
           leaves the sheet open. -->
      <template v-if="!subagentView">
        <div
          class="forebrain-plus-switch"
          :class="{ 'forebrain-plus-switch--disabled': modeDisabled }"
          data-testid="plus-plan-row"
          @click="onPlanRowClick"
        >
          <b>{{ t('chat.plusPlanMode') }}</b>
          <SwitchComponent
            :model-value="planOn"
            :disabled="modeDisabled"
            :aria-label="t('chat.plusPlanMode')"
            data-testid="plus-plan-switch"
            @update:model-value="togglePlan"
          />
        </div>
        <div
          class="forebrain-plus-switch"
          :class="{ 'forebrain-plus-switch--disabled': fullAccessDisabled }"
          data-testid="plus-full-row"
          @click="onFullRowClick"
        >
          <b>{{ t('approval.fullAccess') }}</b>
          <SwitchComponent
            :model-value="fullAccessOn"
            :disabled="fullAccessDisabled"
            :aria-label="t('approval.fullAccess')"
            data-testid="plus-full-switch"
            @update:model-value="toggleFullAccess"
          />
        </div>
        <p v-if="error" class="forebrain-plus-error" role="alert" data-testid="approval-picker-error">{{ error }}</p>
      </template>
      <div class="forebrain-plus-cap">{{ t('chat.plusAdd') }}</div>
      <button type="button" class="forebrain-plus-opt" role="menuitem" data-testid="plus-attach" @click="attach">
        <Paperclip class="size-3.5 shrink-0" aria-hidden="true" />
        <b>{{ t('chat.plusAttach') }}</b>
      </button>
      <button v-if="!subagentView" type="button" class="forebrain-plus-opt" role="menuitem" data-testid="plus-goal" @click="insert('/goal ')">
        <Target class="size-3.5 shrink-0" aria-hidden="true" />
        <b>{{ t('chat.plusGoal') }}</b>
      </button>
      <!-- A side question (/btw, plan 542): asked beside the conversation
           without interrupting it. The composer's "/" lists skills only
           (owner, 2026-11-26), so this is where the command is offered. -->
      <button v-if="sideQuestions && !subagentView" type="button" class="forebrain-plus-opt" role="menuitem" data-testid="plus-btw" @click="insert('/btw ')">
        <Lightbulb class="size-3.5 shrink-0" aria-hidden="true" />
        <b>{{ t('chat.plusBtw') }}</b>
      </button>
      <div class="forebrain-plus-cap">{{ t('chat.plusSkills') }}</div>
      <div class="forebrain-plus-skills">
        <button
          v-for="skill in skills"
          :key="skill.name"
          type="button"
          class="forebrain-plus-opt"
          role="menuitem"
          :data-testid="`plus-skill-${skill.name}`"
          @click="insert(`/${skill.name} `)"
        >
          <Sparkles class="size-3.5 shrink-0" aria-hidden="true" />
          <b class="font-mono">{{ skill.name }}</b>
          <span class="truncate">{{ skill.description }}</span>
        </button>
      </div>
      <div class="forebrain-plus-foot">
        <span><kbd><AtSign aria-hidden="true" /></kbd>{{ t('chat.plusFootAt') }}</span>
        <span><kbd><Slash aria-hidden="true" /></kbd>{{ t('chat.plusFootSlash') }}</span>
        <span class="items-center gap-1.5"><Info class="size-3.5" aria-hidden="true" />{{ t('chat.plusFootType') }}</span>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
/**
 * The composer's "+" menu: the two switches that used to sit beside it (Plan
 * mode and Full Access), the attachments, the /goal command, and this
 * session's skills. Picking a skill inserts its command; attachments go
 * through the composer's own file picker so they upload exactly as a
 * dragged-in file would.
 *
 * The switches toggle in place and keep the sheet open. The "+" itself carries
 * the collapsed state: a soft brand tint while plan mode is on and a danger
 * dot in Full Access, with the state named in its tip and aria-label.
 */
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { AtSign, Info, Lightbulb, Paperclip, Plus, Slash, Sparkles, Target } from 'lucide-vue-next'
import { usePromptInput } from '@repo/elements/prompt-input'
import SwitchComponent from '@/components/common/SwitchComponent.vue'
import { forebrainApi, getErrorMessage } from '@/lib/api'
import { useI18n } from '@/locales'

const props = defineProps<{
  disabled?: boolean
  /**
   * This is a subagent tab's "+": the goal belongs to the whole conversation,
   * so it is not offered here, and the skills are the ones that view may run.
   * A subagent has no conversation-level mode or approval switch either.
   */
  subagentView?: boolean
  /** Only surfaces with a mounted /btw panel offer its command (ChatView and
   * the VS Code composer); Workshop and other consumers keep the default off. */
  sideQuestions?: boolean
  /** The conversation's mode: the plan switch shows it (off is Agent) and
   * flipping it asks the page to switch. */
  mode?: string
  /** A run is going: a mode change can only ride the next turn, so the plan
   * switch is disabled while the approval switch keeps working. */
  modeDisabled?: boolean
  /** The conversation whose approval preset the Full Access switch reads and
   * writes; null while a new chat has no conversation yet. */
  sessionId?: string | null
}>()

const emit = defineEmits<{
  (e: 'insert', text: string): void
  (e: 'select-mode', mode: string): void
}>()

const { t, locale } = useI18n()
const { openFileDialog } = usePromptInput()

const open = ref(false)
const rootRef = ref<HTMLElement | null>(null)
const plusRef = ref<HTMLButtonElement | null>(null)

/** The sheet's widest: a menu, not the width of the composer it opens over. */
const SHEET_MAX = 440
const sheetWidth = ref(SHEET_MAX)

/**
 * Opens or closes the sheet. It is as wide as it can be up to SHEET_MAX but
 * stays inside the composer that holds the "+" (a narrow one — the subagent
 * drawer's — would otherwise let it run past the column's edge and be cut).
 */
function toggle() {
  if (!open.value) {
    const host = rootRef.value?.closest('[data-slot="input-group"]')
    sheetWidth.value = host ? Math.max(260, Math.min(SHEET_MAX, host.clientWidth - 16)) : SHEET_MAX
  }
  open.value = !open.value
}

// ---- Mode switch: plan vs agent ---------------------------------------
/** Plan mode is on; off is Agent. */
const planOn = computed(() => !props.subagentView && props.mode === 'plan')

function togglePlan() {
  if (props.subagentView || props.modeDisabled) return
  emit('select-mode', planOn.value ? 'agent' : 'plan')
}

function onPlanRowClick(event: MouseEvent) {
  if ((event.target as HTMLElement | null)?.closest('[role="switch"]')) return
  togglePlan()
}

// ---- Approval switch: workspace write vs full access -------------------
/**
 * The session-scoped approval preset the composer's switch shows. A choice
 * here applies to this conversation only and never writes forebrain.yaml —
 * the same rule the terminal's /permissions follows. What the switch shows is
 * the conversation's own state, read back from the server for each session
 * the page opens, so a choice made in one conversation never appears to carry
 * over to another. The two presets are Workspace write and Full Access; there
 * is no read-only tier (plan 203).
 *
 * A new chat has no conversation yet, and the switch still works: it shows the
 * agent's default, and a pick is held as a draft that the page hands to the
 * conversation its first message opens (`takeDraft`) — the same
 * session-scoped write, made the moment there is a session to make it on.
 *
 * A gateway with no usable sandbox has exactly one posture, full access, and a
 * --yolo gateway pins every conversation to it too: the switch says so and
 * stops being a switch (on, disabled, no pick) rather than claiming a choice
 * the server never applies (owner 2026-10-31, plan 215 §3.4; owner 2026-11-04).
 */
/** Whether this machine has a sandbox, so a preset is a choice at all. */
const presetsVisible = ref(true)
/** Whether --yolo fixes every conversation of this gateway at full access. */
const presetFixed = ref(false)
/** Full access pinned — no sandbox, or --yolo: no pick. */
const frozen = computed(() => !presetsVisible.value || presetFixed.value)

const current = ref<string | null>(null)
const switching = ref(false)
const error = ref('')
/** The preset picked before any conversation existed, until it is handed over. */
const draft = ref<string | null>(null)

const fullAccessOn = computed(() => !props.subagentView && (frozen.value || current.value === 'full_access'))
const fullAccessDisabled = computed(() => switching.value || frozen.value)

function sessionKey(): string | null {
  return props.sessionId ?? null
}

// The read is per conversation: an answer that arrives after the page has
// moved to another session is that other session's no longer.
async function load(sessionId: string | null) {
  current.value = null
  draft.value = null
  error.value = ''
  try {
    // No conversation yet: what a new one would start under is the agent's own
    // default.
    const res = sessionId
      ? await forebrainApi.sessionPresetCurrent(sessionId)
      : await forebrainApi.approvalDefault()
    if (sessionKey() === sessionId) current.value = res.current
  } catch (cause) {
    if (sessionKey() === sessionId) error.value = getErrorMessage(cause)
  }
}

// The machine's own answer is read once per mount: it cannot change while a
// gateway runs, and every composer on the page shows the same one.
async function loadVisibility() {
  try {
    const state = await forebrainApi.approvalPresetSwitch()
    presetsVisible.value = state.visible
    presetFixed.value = state.fixed
  } catch {
    // A read that failed leaves the switch as it always was: the presets are
    // the default, and the server refuses a write it will not take anyway.
    presetsVisible.value = true
    presetFixed.value = false
  }
}

async function choose(id: string) {
  const sessionId = sessionKey()
  if (switching.value || frozen.value) return
  error.value = ''
  if (!sessionId) {
    // Held for the conversation the first message opens.
    current.value = id
    draft.value = id
    return
  }
  switching.value = true
  try {
    await forebrainApi.sessionPreset(sessionId, id)
    if (sessionKey() === sessionId) current.value = id
  } catch (cause) {
    // Nothing changed on the server; the switch keeps the state it had, and
    // the server's own words say why.
    if (sessionKey() === sessionId) error.value = getErrorMessage(cause)
  } finally {
    switching.value = false
  }
}

function toggleFullAccess() {
  if (fullAccessDisabled.value) return
  void choose(fullAccessOn.value ? 'workspace_write' : 'full_access')
}

function onFullRowClick(event: MouseEvent) {
  if ((event.target as HTMLElement | null)?.closest('[role="switch"]')) return
  toggleFullAccess()
}

/**
 * The preset picked on a new chat, once: the page applies it to the
 * conversation it just opened. Null when nothing was picked there.
 */
function takeDraft(): string | null {
  const picked = draft.value
  draft.value = null
  return picked
}

defineExpose({ takeDraft })

// ---- The "+" button's own state ----------------------------------------
/** The tip and accessible name name the active states after "Add". */
const plusLabel = computed(() => {
  const parts = [t('chat.plusAdd')]
  if (planOn.value) parts.push(t('chat.plusPlanMode'))
  if (fullAccessOn.value) parts.push(t('approval.fullAccess'))
  return parts.join(locale.value === 'zh' ? '，' : ', ')
})

const skills = ref<{ name: string; description: string }[]>([])

async function loadSkills() {
  try {
    const res = await forebrainApi.slashCommands('webchat', '', props.subagentView ? { subagentView: true } : {})
    skills.value = (Array.isArray(res.records) ? res.records : [])
      .filter((row) => row.category === 'skill' && row.name)
      .map((row) => ({ name: row.name, description: row.description ?? '' }))
  } catch {
    skills.value = []
  }
}

function attach() {
  open.value = false
  openFileDialog()
}

function insert(text: string) {
  open.value = false
  emit('insert', text)
}

function onDocPointerDown(event: PointerEvent) {
  if (open.value && rootRef.value && !rootRef.value.contains(event.target as Node)) open.value = false
}

/**
 * Escape closes the sheet and hands focus back to the "+" that opened it. A
 * failure stays visible while the sheet stays open (the person can read it);
 * closing the sheet clears it, and the next open starts clean.
 */
function onDocKeydown(event: KeyboardEvent) {
  if (!open.value || event.key !== 'Escape' || event.isComposing) return
  event.preventDefault()
  open.value = false
  plusRef.value?.focus()
}

watch(() => props.sessionId, (sessionId) => {
  if (props.subagentView) return
  void load(sessionId ?? null)
}, { immediate: true })

watch(open, (value) => {
  if (!value) error.value = ''
})

onMounted(() => {
  document.addEventListener('pointerdown', onDocPointerDown)
  document.addEventListener('keydown', onDocKeydown)
  void loadSkills()
  if (!props.subagentView) void loadVisibility()
})
onUnmounted(() => {
  document.removeEventListener('pointerdown', onDocPointerDown)
  document.removeEventListener('keydown', onDocKeydown)
})
</script>

<style scoped>
/* The "+" is the bar's only left control: a bare mark by default, a soft
   brand square while plan mode is on, and a danger dot at the corner in Full
   Access. These scoped rules replace the chip's hairline and surface (the
   button carries no important Tailwind background/border utilities). */
.forebrain-plus-btn {
  border: 0;
  background: transparent;
  color: var(--forebrain-text-2);
}
.forebrain-plus-btn:hover:not(:disabled) {
  background: var(--forebrain-button-alt-bg);
  color: var(--forebrain-text);
}
.forebrain-plus-btn[aria-expanded='true'] {
  background: var(--forebrain-bg-alt);
  color: var(--forebrain-text);
}
.forebrain-plus-btn--plan,
.forebrain-plus-btn--plan:hover:not(:disabled),
.forebrain-plus-btn--plan[aria-expanded='true'] {
  background: var(--forebrain-brand-soft);
  color: var(--forebrain-brand-1);
}
.forebrain-plus-dot {
  position: absolute;
  top: 2px;
  right: 2px;
  width: 6px;
  height: 6px;
  border-radius: 999px;
  background: var(--forebrain-danger);
  box-shadow: 0 0 0 2px var(--forebrain-surface);
}

/* One switch row: its label on the left, the switch on the right. The whole
   row is a pointer target for the switch (the switch itself carries the
   keyboard focus and the role). */
.forebrain-plus-switch {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  min-height: 28px;
  padding: 5px 10px;
  border-radius: 8px;
  font-size: 13px;
  color: var(--forebrain-text);
  cursor: pointer;
}
.forebrain-plus-switch:hover {
  background: var(--forebrain-button-alt-bg);
}
.forebrain-plus-switch b {
  font-weight: 500;
}
.forebrain-plus-switch--disabled {
  color: var(--forebrain-muted-text);
  cursor: default;
}
.forebrain-plus-switch--disabled:hover {
  background: transparent;
}
.forebrain-plus-error {
  margin: 0;
  padding: 0 10px 6px;
  font-size: 12px;
  line-height: 1.4;
  color: var(--forebrain-danger);
}

/* The prototype's .plus-pop: a sheet with the add entries, the session's
   skills, and the @// hints. It opens above the "+" that opened it (its
   containing block), left edges aligned, 8px clear — and its width is set by
   the script, never by the composer's. */
.forebrain-plus-pop {
  position: absolute;
  left: 0;
  bottom: calc(100% + 8px);
  background: var(--forebrain-surface);
  border: 1px solid var(--forebrain-divider);
  border-radius: 12px;
  box-shadow: var(--forebrain-shadow-pop);
  z-index: 20;
  padding: 6px;
  display: grid;
  gap: 1px;
  text-align: left;
}

.forebrain-plus-cap {
  font-size: 11.5px;
  color: var(--forebrain-muted-text);
  padding: 6px 10px 2px;
}

.forebrain-plus-opt {
  display: flex;
  align-items: center;
  gap: 10px;
  border: 0;
  background: transparent;
  border-radius: 8px;
  padding: 7px 10px;
  cursor: pointer;
  text-align: left;
  width: 100%;
  color: var(--forebrain-text);
  font-size: 13px;
}

.forebrain-plus-opt:hover,
.forebrain-plus-opt:focus-visible {
  background: var(--forebrain-button-alt-bg);
}

.forebrain-plus-opt b {
  font-weight: 500;
  flex: none;
}

.forebrain-plus-opt span {
  font-size: 12px;
  color: var(--forebrain-muted-text);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
  min-width: 0;
}

.forebrain-plus-opt svg.lucide {
  color: var(--forebrain-text-2);
}

/* One column that is allowed to be narrower than its widest description
   (minmax(0, 1fr)): an auto track grew to the longest nowrap line, so the
   description's ellipsis never fired and the list scrolled sideways instead. */
.forebrain-plus-skills {
  max-height: 176px;
  overflow-x: hidden;
  overflow-y: auto;
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  gap: 1px;
}

.forebrain-plus-foot {
  display: flex;
  flex-wrap: wrap;
  gap: 6px 16px;
  border-top: 1px solid var(--forebrain-divider);
  margin-top: 4px;
  padding: 8px 10px 4px;
  font-size: 12px;
  color: var(--forebrain-text-2);
}

.forebrain-plus-foot span {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}

.forebrain-plus-foot kbd {
  display: inline-grid;
  place-items: center;
  min-width: 18px;
  height: 18px;
  border: 1px solid var(--forebrain-divider);
  border-radius: 4px;
  background: var(--forebrain-button-alt-bg);
}

/* The keycap's glyph is an icon, not a character: a character is placed by its
   font's baseline, which left the @ about 2px below the middle of an 18px chip
   (the ascent/descent split decides it, and neither line-height nor the box's
   own centring can move it). A drawn glyph is centred by the chip itself. */
.forebrain-plus-foot kbd svg.lucide {
  width: 10px;
  height: 10px;
  color: var(--forebrain-text-2);
}

.forebrain-plus-foot svg.lucide {
  width: 13px;
  height: 13px;
  color: var(--forebrain-muted-text);
}
</style>
