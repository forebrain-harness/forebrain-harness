<template>
  <component
    :is="as"
    v-if="line.label"
    class="flex items-center gap-1.5 text-[11.5px] text-[var(--forebrain-muted-text)]"
    :aria-label="ariaLabel ?? t('chat.workedAria')"
    :data-testid="testId"
  >
    <!-- The fold's handle puts the turn's seal where the closing line puts its
         short rule: one lead mark, then the same segments. -->
    <slot name="lead" />
    <span v-if="!$slots.lead" class="h-px w-3 flex-none bg-[var(--forebrain-divider-strong)]" />
    <span class="worked-label whitespace-nowrap font-mono">{{ line.label }}</span>
    <template v-if="line.firstToken">
      <span class="whitespace-nowrap font-mono">{{ line.firstToken }}</span>
    </template>
    <template v-if="line.plan">
      <PlanProgressSegments class="font-mono" :plan="line.plan" />
    </template>
    <template v-if="line.time">
      <span class="whitespace-nowrap font-mono">{{ line.time }}</span>
    </template>
    <!-- What the fold adds after the run's own segments: the step tally, the
         failures, the disclosure mark. The rule still closes the row. -->
    <slot name="tail" />
    <span class="h-px flex-1 bg-[var(--forebrain-divider-strong)]" />
  </component>
</template>

<script setup lang="ts">
/**
 * The line that closes a run, as in the terminal: how long it worked, the
 * checklist progress when the run had one, then when it finished — every
 * segment separated the way the running line separates its own. Every page
 * that shows a conversation closes its runs with this — the conversation with
 * the line its own message derives, a subagent view with the line its
 * execution's worked block carries.
 *
 * The checklist's task in flight is the running line's business, not this
 * one's: the prototype prints the tally alone here, because the task that is
 * in flight is already named above the composer.
 *
 * It is also the activity fold's handle (owner 2026-11-28): the same line,
 * rendered as a button at the head of the turn, with the turn's seal in the
 * lead slot and the fold's own tally and disclosure mark in the tail slot.
 * One line, one implementation — the turn no longer draws it twice.
 */
import { computed } from 'vue'
import PlanProgressSegments from './PlanProgressSegments.vue'
import { workedLineOf, type ChatMessage, type WorkedLine } from '@/composables/useChatStream'
import { useI18n } from '@/locales'

const props = withDefaults(defineProps<{
  message?: ChatMessage
  line?: WorkedLine
  /** The element the line is drawn as. The fold's handle is a button. */
  as?: string
  /** The row's accessible name; the closing line uses the run summary. */
  ariaLabel?: string
  testId?: string
}>(), { as: 'div', testId: 'run-worked-line' })

const { t } = useI18n()
const line = computed<WorkedLine>(() => {
  const source = props.line ?? (props.message ? workedLineOf(props.message, t) : { label: '' })
  if (!source.plan) return source
  return { ...source, plan: { done: source.plan.done, total: source.plan.total } }
})
</script>
