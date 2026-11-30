// The one-question subset of an ask form that the native notification may
// answer in place.
//
// The stored payload is the engine's AskForm (pkg/state/action_service.go),
// snake_case, and the web card reads the same payload through parseAskForm
// (frontend/src/composables/usePendingActions.ts). This reader is deliberately
// narrower: exactly one question, no free text, at least one usable option.
// Anything else is null, so the notification falls back to Open panel instead
// of answering a question it did not understand.

export interface AskChoice {
  readonly questionId: string;
  readonly prompt: string;
  readonly options: readonly { readonly id: string; readonly label: string }[];
}

function asObject(value: unknown): Record<string, unknown> | null {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
    ? (value as Record<string, unknown>)
    : null;
}

/** The original string when it carries text, otherwise ''. */
function asNonEmptyString(value: unknown): string {
  return typeof value === 'string' && value.trim() !== '' ? value : '';
}

/**
 * The one-question subset this surface may answer in place. Mirrors the web's
 * parseAskForm (frontend/src/composables/usePendingActions.ts): the stored
 * payload is snake_case, every shape it cannot fully trust returns null.
 */
export function parseAskChoice(payload: unknown): AskChoice | null {
  let raw = payload;
  if (typeof raw === 'string') {
    try {
      raw = JSON.parse(raw);
    } catch {
      return null;
    }
  }
  const form = asObject(raw);
  if (!form) return null;
  const questions = form.questions;
  if (!Array.isArray(questions) || questions.length !== 1) return null;
  const question = asObject(questions[0]);
  if (!question) return null;
  const questionId = asNonEmptyString(question.id);
  const prompt = asNonEmptyString(question.prompt);
  if (!questionId || !prompt) return null;
  // Free text has no native control here; the panel's card is the safe side.
  if (question.allow_other === true || question.allowOther === true) return null;
  if (!Array.isArray(question.options)) return null;
  const options: { readonly id: string; readonly label: string }[] = [];
  for (const entry of question.options) {
    const option = asObject(entry);
    if (!option) continue;
    const id = asNonEmptyString(option.id);
    const label = asNonEmptyString(option.label);
    if (!id || !label) continue;
    options.push({ id, label });
  }
  if (options.length === 0) return null;
  return { questionId, prompt, options };
}
