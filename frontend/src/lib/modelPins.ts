/**
 * One pin as a person reads it (plan 347). The API sends the structure, not a
 * label, because the page's language lives in localStorage and never reaches
 * the request's Accept-Language: each surface writes its own words.
 */
import type { I18nKey } from '@/locales'
import type { LlmModelPinRef } from './api'

/** The app's own translator (src/locales/index.ts:5197), so `t` from useI18n passes. */
type Translate = (key: I18nKey, params?: Record<string, string | number>) => string

export function modelPinLabel(t: Translate, pin: LlmModelPinRef): string {
  switch (pin.kind) {
    case 'plan_review':
      return t('models.pinPlanReview')
    case 'goal_evaluator':
      return t('models.pinGoalEvaluator')
    case 'prompt_suggestion':
      return t('models.pinPromptSuggestion')
    default:
      return t('models.pinSubagent', { name: pin.name ?? '' }).trim()
  }
}

export function modelPinLabels(t: Translate, pins?: LlmModelPinRef[]): string[] {
  return (pins ?? []).map((pin) => modelPinLabel(t, pin))
}

/**
 * Who owns a row, as the refusal names them (plan 422): the agents that default
 * to it, then the settings that pin it. The models row already carries both, so
 * a click on 删除 can answer without a round trip; the server's own 409 answer
 * feeds the same function when it knows an owner the row did not.
 */
export function refusedOwners(
  t: Translate,
  defaults?: string[],
  pins?: LlmModelPinRef[],
): string[] {
  return [...(defaults ?? []).map(String), ...modelPinLabels(t, pins)]
}
