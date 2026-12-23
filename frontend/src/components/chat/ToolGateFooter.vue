<template>
  <!-- The question and its answers closing a waiting card: one calm surface,
       one left axis for the question and its choices, and the refusal set
       apart at the end of the row. Plain semantic markup — a grid or alert
       wrapper's columns/line-clamp must never squeeze the choices. -->
  <div
    class="gate-ask"
    role="group"
    :aria-label="gate.question"
    :data-testid="`approval-gate-${gate.facts.family}`"
  >
    <div v-if="!hideQuestion" class="gate-head">
      <span class="gate-dot" aria-hidden="true" />
      <p class="q">{{ gate.question }}</p>
    </div>
    <div class="gate-acts">
      <template v-for="(option, index) in options" :key="`${action.id}-${option.decision}-${index}`">
        <!-- The allowing answers: the first is the primary one. -->
        <button
          v-if="isAllow(option)"
          type="button"
          class="gate-btn"
          :class="isPrimary(option, index) ? 'gate-btn-pri' : 'gate-btn-secondary'"
          :disabled="submitting"
          :data-testid="`pending-decision-${option.decision}`"
          @click="allow(option)"
        >{{ decisionLabel(option) }}</button>
        <!-- decline: the turn goes on without the grant, so it acts at once. -->
        <button
          v-else-if="option.decision === 'decline'"
          type="button"
          class="gate-btn gate-btn-refuse"
          :disabled="submitting"
          :data-testid="`pending-decision-${option.decision}`"
          @click="submit(option)"
        >{{ decisionLabel(option) }}</button>
        <!-- cancel: a toggle that opens the refusal's words field — written,
             it refuses this one call and the turn carries on; empty, or Esc,
             it refuses and stops. -->
        <button
          v-else-if="option.decision === 'cancel'"
          type="button"
          class="gate-btn gate-btn-refuse"
          :class="refusalOpen ? 'gate-btn-on' : ''"
          :disabled="submitting"
          :aria-expanded="refusalOpen"
          :data-testid="`pending-decision-${option.decision}`"
          @click="toggleRefusal"
        >{{ decisionLabel(option) }}</button>
      </template>
    </div>
    <div v-if="refusalOpen" class="gate-fb" data-testid="gate-feedback">
      <input
        :ref="bindField"
        v-model="words"
        class="gate-fb-input"
        type="text"
        autocomplete="off"
        :disabled="submitting"
        :aria-label="t('chat.refuseWordsPlaceholder')"
        :placeholder="t('chat.refuseWordsPlaceholder')"
        data-testid="gate-feedback-input"
        @keydown.enter.prevent="sendRefusal"
        @keydown.esc.stop.prevent="refuseAndStop(action)"
      />
      <button
        type="button"
        class="gate-btn gate-btn-pri gate-fb-send"
        :disabled="submitting"
        v-tip:top="sendTip"
        data-testid="gate-feedback-send"
        @click="sendRefusal"
      >{{ sendLabel }}</button>
    </div>
    <div v-if="error" class="gate-error" role="alert">{{ error }}</div>
  </div>
</template>

<script setup lang="ts">
/**
 * The one component that answers a waiting call: the facts sit in the card's
 * panel above (ToolGateFacts), and this panel holds the question and the
 * decision. The refusal follows the engine's decision for the family —
 * `cancel` opens the words field (written, refuse this one call and the turn
 * carries on; empty, or Esc, refuse and stop the turn), `decline` is a plain
 * button that acts at once — so a new family only has to offer one of the two
 * and the panel picks the right interaction by itself.
 */
import { computed, nextTick, ref } from 'vue'
import { approvalGateOf } from '@/lib/approvalGates'
import type { ApprovalDecisionOption } from '@/lib/approvalSuggestions'
import type { ActionRow } from '@/composables/usePendingActions'
import { t } from '@/locales'

const props = withDefaults(defineProps<{
  /** The pending action this footer decides. */
  action: ActionRow
  /** The engine's decision options, in its order. */
  options: ApprovalDecisionOption[]
  /** Button copy per option, localized to the family by the shared composable. */
  decisionLabel: (option: ApprovalDecisionOption) => string
  /** Submits one decision through the shared composable. */
  submit: (option: ApprovalDecisionOption) => void
  /** A refusal with the user's words: this one call, the turn carries on. */
  refuseWithWords: (action: ActionRow, words: string) => void | Promise<unknown>
  /** A refusal without words: the call is refused and the turn stops. */
  refuseAndStop: (action: ActionRow) => void | Promise<unknown>
  /** Whether a decision for this action is in flight. */
  submitting?: boolean
  /** The last failed decision's error, when one landed. */
  error?: string
  /** A surrounding frame already printed the question in its head. */
  hideQuestion?: boolean
}>(), { submitting: false, error: '', hideQuestion: false })

const gate = computed(() => approvalGateOf(props.action))

// The allowing answers, in the order the engine offered them.
function isAllow(option: ApprovalDecisionOption): boolean {
  return option.decision !== 'cancel' && option.decision !== 'decline'
}

// One primary: the family's own yes — the first allowing answer.
function isPrimary(option: ApprovalDecisionOption, index: number): boolean {
  return isAllow(option) && !props.options.slice(0, index).some(isAllow)
}

/** The words field opens on the refusal's verdict and closes on any other
 *  decision, taking the unfinished draft with it. */
const refusalOpen = ref(false)
const words = ref('')
const field = ref<HTMLInputElement | null>(null)

function bindField(el: unknown) {
  field.value = (el as HTMLInputElement | null) ?? null
}

function toggleRefusal() {
  refusalOpen.value = !refusalOpen.value
  if (refusalOpen.value) void nextTick(() => field.value?.focus())
}

/** Any allowing answer folds the words field away: the verdict came first. */
function allow(option: ApprovalDecisionOption) {
  refusalOpen.value = false
  words.value = ''
  props.submit(option)
}

/** The send names what it will do — written, send the words; empty, refuse and
 *  stop the turn — so no sentence explains it. */
const sendLabel = computed(() => (words.value.trim() ? t('chat.refuseSend') : t('chat.refuseAndStop')))
const sendTip = computed(() => (words.value.trim() ? t('chat.refuseSendTipWords') : t('chat.refuseSendTipStop')))

function sendRefusal() {
  const typed = words.value.trim()
  if (!typed) {
    void props.refuseAndStop(props.action)
    return
  }
  void props.refuseWithWords(props.action, typed)
}
</script>

<style scoped>
/* Neutral stepped surface between the facts above and the page below: the
   brand border stays on the outer waiting card's frame, so nothing paints a
   second blue slab inside it. --gate-pri-ink gives the accent fill readable
   ink in both themes (dark schemes pair pastel fills with dark ink). */
.gate-ask {
  display: flex;
  flex-direction: column;
  gap: 12px;
  box-sizing: border-box;
  padding: 12px 14px 13px;
  background: var(--forebrain-bg-alt);
  border-top: 1px solid var(--forebrain-divider);
  border-radius: 0;
}

/* Low-specificity defaults so the dark override below always wins, whatever
   order Vite emits the two rules in. */
:where(.gate-ask) {
  --gate-pri-ink: #FFFFFF;
}

:global(html.dark .gate-ask) {
  --gate-pri-ink: #10151F;
}

.gate-head {
  display: flex;
  align-items: flex-start;
  gap: 8px;
  min-width: 0;
}

.gate-dot {
  flex: none;
  width: 6px;
  height: 6px;
  margin-top: 7px;
  border-radius: 50%;
  background: var(--forebrain-warning);
}

.q {
  flex: 1;
  min-width: 0;
  margin: 0;
  font-family: var(--forebrain-ui-font);
  font-size: 13px;
  font-weight: 600;
  line-height: 1.5;
  color: var(--forebrain-text);
  overflow-wrap: anywhere;
}

/* Left-aligned, wrapping choice row: allows lead on the left, the refusal
   stands apart at the right so a stray click never lands on No. */
.gate-acts {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  width: 100%;
}

.gate-btn {
  appearance: none;
  flex: none;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  box-sizing: border-box;
  height: 28px;
  margin: 0;
  padding: 0 11px;
  border-radius: 6px;
  border: 1px solid var(--forebrain-divider-strong);
  background: var(--forebrain-surface);
  color: var(--forebrain-text);
  font-family: var(--forebrain-ui-font);
  font-size: 12px;
  font-weight: 500;
  line-height: 1;
  white-space: nowrap;
  box-shadow: none;
  cursor: pointer;
  transition: background-color 120ms ease, border-color 120ms ease, color 120ms ease;
}

.gate-btn:hover:not(:disabled) {
  background: var(--forebrain-button-alt-hover-bg);
  border-color: var(--forebrain-muted-text);
  color: var(--forebrain-text);
}

.gate-btn:focus-visible {
  outline: 2px solid var(--forebrain-brand-1);
  outline-offset: 2px;
}

.gate-btn:disabled {
  opacity: 0.55;
  cursor: default;
}

/* The once-only yes (prototype .btn.pri), in the scheme's own accent. */
.gate-btn-pri {
  border-color: var(--forebrain-brand-1);
  background: var(--forebrain-brand-1);
  color: var(--gate-pri-ink);
}

.gate-btn-pri:hover:not(:disabled) {
  background: var(--forebrain-brand-hover);
  border-color: var(--forebrain-brand-hover);
  color: var(--gate-pri-ink);
}

.gate-btn-refuse {
  margin-left: auto;
  background: transparent;
  border-color: transparent;
  color: var(--forebrain-muted-text);
}

.gate-btn-refuse:hover:not(:disabled) {
  background: var(--forebrain-danger-soft);
  border-color: var(--forebrain-danger-border);
  color: var(--forebrain-danger);
}

.gate-btn-refuse.gate-btn-on,
.gate-btn-refuse.gate-btn-on:hover:not(:disabled) {
  background: var(--forebrain-danger-soft);
  border-color: var(--forebrain-danger-border);
  color: var(--forebrain-danger);
}

/* Refusal words: the field gets a full row to itself so a sentence fits, and
   its send sits on the right edge below it. */
.gate-fb {
  display: grid;
  gap: 8px;
  padding-top: 2px;
}

.gate-fb-input {
  width: 100%;
  min-width: 0;
  box-sizing: border-box;
  height: 32px;
  border: 1px solid var(--forebrain-divider-strong);
  border-radius: 6px;
  padding: 0 10px;
  background: var(--forebrain-input-bg);
  font-family: var(--forebrain-ui-font);
  font-size: 12.5px;
  line-height: 1.4;
  color: var(--forebrain-text);
}

.gate-fb-input::placeholder {
  color: var(--forebrain-muted-text);
}

.gate-fb-input:focus-visible {
  outline: none;
  border-color: var(--forebrain-brand-1);
  box-shadow: 0 0 0 3px var(--forebrain-ring-soft);
}

.gate-fb-send {
  justify-self: end;
  height: 30px;
  padding: 0 13px;
}

.gate-error {
  padding: 6px 9px;
  border-radius: 6px;
  background: var(--forebrain-danger-soft);
  font-size: 12px;
  line-height: 1.5;
  color: var(--forebrain-danger);
}

@media (prefers-reduced-motion: reduce) {
  .gate-btn {
    transition: none;
  }
}
</style>
