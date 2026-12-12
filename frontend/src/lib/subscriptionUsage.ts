/**
 * How a plan's remaining allowance reads on one line (plan 493).
 *
 * The web's models page, its sign-in flow and the VS Code webview all show the
 * same meter, so the wording lives here once instead of in copies that could
 * drift (owner 2026-12-01: the three surfaces must read alike).
 *
 * The line is data, not a sentence: the window label, the share left, and when
 * the window refills — 「5h 58% 15:04 · 周 12% 2026-12-12」. The account line
 * above already says who this is, so the meter adds nothing else.
 */
import type { Locale } from '@/locales'
import { tIn } from '@/locales'
import type { SubscriptionUsage, SubscriptionUsageModel, SubscriptionUsageWindow } from './api'

/**
 * The plan meter as one line of figures, or '' when there is nothing to show:
 * the sign-in meters nothing, the read failed, or no window published a share.
 *
 * `now` is the moment the line is drawn against: a rolling window that refills
 * today is shown as the time of day, and one that refills later as its date and
 * time.
 */
export function formatSubscriptionUsage(
  usage: SubscriptionUsage | null | undefined,
  locale: Locale,
  now: Date = new Date(),
): string {
  const models = usage?.models ?? []
  if (models.length) {
    return formatModelUsage(models, now)
  }
  const windows = usage?.windows ?? []
  const parts: string[] = []
  for (const window of windows) {
    const part = formatWindow(window, locale, now)
    if (part) parts.push(part)
  }
  return parts.join(' · ')
}

/**
 * A plan that meters each model on its own reads as one share per model,
 * followed by the shared reset date — 「GLM-5.4 100% · GLM-5.2 100% · 2026-12-14」.
 *
 * The model names are the data: the window labels (5h, week) belong to the
 * window meter and would be a wrong answer here.
 *
 * The reset is the earliest moment any of the buckets refills, shown as the
 * time of day when that is today and as its date when it is later.
 */
function formatModelUsage(models: SubscriptionUsageModel[], now: Date): string {
  const parts: string[] = []
  let earliest: Date | null = null
  for (const model of models) {
    const reset = readMoment(model.resets_at)
    if (reset && (!earliest || reset.getTime() < earliest.getTime())) earliest = reset
    const label = (model.name ?? '').trim() || (model.model ?? '').trim()
    if (!label) continue
    if (typeof model.remaining_percent !== 'number') continue
    parts.push(`${label} ${model.remaining_percent}%`)
  }
  if (!parts.length) return ''
  if (earliest) parts.push(modelResetSuffix(earliest, now))
  return parts.join(' · ')
}

/**
 * When the per-model buckets refill, in the reader's own calendar: the time of
 * day when they refill today, their date when they refill later.
 */
function modelResetSuffix(at: Date, now: Date): string {
  if (sameLocalDay(at, now)) return localClock(at)
  return localDate(at)
}

/**
 * A moment the vendor published, or null when it published none this build can
 * read: never an invalid date, never a year nobody lived in.
 */
function readMoment(raw: string | undefined): Date | null {
  const text = typeof raw === 'string' ? raw.trim() : ''
  if (!text) return null
  const at = new Date(text)
  if (!Number.isFinite(at.getTime())) return null
  if (at.getFullYear() < 2000) return null
  return at
}

/**
 * One window's own figures: its label, its share, and when it refills.
 *
 * A window this build cannot word is left out rather than labelled as the
 * rolling one — 「5h」 next to a weekly share would be a wrong answer, and an
 * empty part is better than one.
 */
function formatWindow(window: SubscriptionUsageWindow, locale: Locale, now: Date): string {
  const label = windowLabel(window.kind, locale)
  if (!label) return ''
  let figures: string
  if (window.unlimited) {
    figures = `${label} ∞`
  } else if (typeof window.remaining_percent === 'number') {
    figures = `${label} ${window.remaining_percent}%`
  } else {
    return ''
  }
  const reset = resetSuffix(window, now)
  return reset ? `${figures} ${reset}` : figures
}

/** The label a window kind reads as, or '' for a kind this build does not know. */
function windowLabel(kind: string, locale: Locale): string {
  if (kind === 'weekly') return tIn(locale, 'models.usageWeek')
  if (kind === 'interval') return tIn(locale, 'models.usageInterval')
  return ''
}

/**
 * When the window refills, in the reader's own calendar: the rolling window
 * shows the time of day when it refills today and its date and time when it
 * refills later; the weekly window shows its date.
 *
 * A vendor that published no moment, or published one this build cannot read,
 * shows nothing at all — never 「Invalid Date」, never a year nobody lived in.
 */
function resetSuffix(window: SubscriptionUsageWindow, now: Date): string {
  const raw = typeof window.resets_at === 'string' ? window.resets_at.trim() : ''
  if (!raw) return ''
  const at = new Date(raw)
  if (!Number.isFinite(at.getTime())) return ''
  // The epoch is what a zero timestamp parses to, and no plan refills in 1970.
  if (at.getFullYear() < 2000) return ''
  if (window.kind === 'weekly') return localDate(at)
  const clock = localClock(at)
  return sameLocalDay(at, now) ? clock : `${localDate(at)} ${clock}`
}

/** The local date, zero-padded: `2026-12-12`. */
function localDate(at: Date): string {
  return `${at.getFullYear()}-${pad(at.getMonth() + 1)}-${pad(at.getDate())}`
}

/** The local time of day, zero-padded: `15:04`. */
function localClock(at: Date): string {
  return `${pad(at.getHours())}:${pad(at.getMinutes())}`
}

/** Whether two moments fall on the same local calendar day. */
function sameLocalDay(a: Date, b: Date): boolean {
  return (
    a.getFullYear() === b.getFullYear() &&
    a.getMonth() === b.getMonth() &&
    a.getDate() === b.getDate()
  )
}

function pad(value: number): string {
  return String(value).padStart(2, '0')
}
