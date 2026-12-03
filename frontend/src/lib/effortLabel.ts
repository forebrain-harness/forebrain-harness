import { t } from '@/locales'

/**
 * A reasoning effort's label: the English UI writes the wire id itself,
 * lower-cased (none / minimal / low / medium / high / xhigh / max — the value
 * the request carries, owner 2026-12-02); the Chinese UI keeps its own names
 * (关闭思考 / 极低 / 低 / 中 / 高 / 最高 / 极致); '' reads 'default' and a level a
 * source adds later is shown as it is named.
 *
 * This is the one place the wording lives: the conversation's chip, the
 * subagent drawer, a subagent's run pill and the settings page's model form all
 * call it, so no surface can invent 「最低」 or 「超高」.
 */
const LEVEL_KEYS = {
  none: 'chat.effortNone',
  minimal: 'chat.effortMinimal',
  low: 'chat.effortLow',
  medium: 'chat.effortMedium',
  high: 'chat.effortHigh',
  xhigh: 'chat.effortXhigh',
  max: 'chat.effortMax',
} as const

export function effortLevelLabel(id: string): string {
  if (id === '') return t('chat.effortDefault')
  const key = LEVEL_KEYS[id as keyof typeof LEVEL_KEYS]
  return key ? t(key) : id
}

/** Every level in the order a picker offers them: `none` first, because it is
 *  the absence of thinking rather than a level of it. */
export const EFFORT_LEVELS = ['none', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max'] as const

/** The levels a user may pick by hand: the seven without `none`, which is not a
 *  level to choose but a capability of its own («允许关闭思考»). */
export const EFFORT_CHOICES: string[] = EFFORT_LEVELS.filter((level) => level !== 'none')

/**
 * The level a picker opens on when nothing pins one — the one rule for every
 * surface (owner 2026-12-03: 「默认选中默认值即可」): the level the model row
 * configures when the row offers it; else the level nearest `medium` in
 * EFFORT_LEVELS order (medium, then the next higher, then the nearest lower);
 * `none` only when it is the sole level; '' when the row has none, and a model
 * with no level shows no effort field at all. Nine cases shared with the Go
 * table in turn.PreselectedEffort; Go additionally folds case and takes an
 * `off` flag.
 */
export function preselectedEffort(defaultEffort: string | undefined, efforts: readonly string[]): string {
  const configured = String(defaultEffort ?? '')
  if (configured && efforts.includes(configured)) return configured
  const order = EFFORT_LEVELS as readonly string[]
  const known = order.filter((level) => level !== 'none' && efforts.includes(level))
  if (!known.length) return efforts.includes('none') ? 'none' : (efforts[0] ?? '')
  const at = order.indexOf('medium')
  const higher = known.find((level) => order.indexOf(level) >= at)
  if (higher) return higher
  return [...known].reverse().find((level) => order.indexOf(level) < at) ?? known[0]
}
