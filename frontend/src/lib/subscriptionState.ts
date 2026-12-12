/**
 * How one subscription's sign-in reads (plan 422): whether this machine holds
 * it, its one word when something is wrong, its badge colour, whether this
 * surface may offer a sign-out, and who the machine is signed in as.
 *
 * The web's models page, its form, the plugin's settings page and the terminal's
 * /connect all draw the same sign-in, and the API sends the same `state` to
 * each of them — so the judgement lives here once instead of in copies that
 * could drift (owner 2026-12-01: the three surfaces must read alike).
 */
import type { I18nKey } from '@/locales'
import { currentLocale } from '@/locales'
import type { SubscriptionAccount } from './api'

/** The app's own translator (src/locales/index.ts), so `t` from useI18n passes. */
type Translate = (key: I18nKey, params?: Record<string, string | number>) => string

/**
 * Does this machine hold this sign-in? `unreachable` is one of these: the stored
 * credential was never refused, only the vendor's catalogue could not be read,
 * and the terminal's /connect has always carried on with the login in that case.
 * Reading it as a failure is what put 「无法确认登录状态」 on a login the
 * terminal signed straight into (owner 2026-12-01).
 */
export function holdsLogin(state: string): boolean {
  return state === 'usable' || state === 'unreachable'
}

/** The sign-in's one word, and '' when there is nothing to say: a login that
 *  stands is named by its account line alone, never by 「已登录」. An empty
 *  state is a surface that did not ask — the models list answers from the
 *  stored rows and never asks a vendor whether a sign-in still works (owner
 *  2026-12-02) — so it says nothing rather than calling the login missing. */
export function stateWord(t: Translate, state: string): string {
  if (holdsLogin(state) || state === '') return ''
  return state === 'dead' ? t('models.stateDead') : t('models.stateMissing')
}

/** The badge's colour: a login that stands is green, one that no longer works
 *  warns, and one that was never made says nothing in colour. */
export function stateVariant(state: string): 'success' | 'gray' | 'warning' {
  if (holdsLogin(state)) return 'success'
  return state === 'dead' ? 'warning' : 'gray'
}

/** The environment holds this login: nothing here may end it. */
export function isEnvKey(account?: SubscriptionAccount): boolean {
  return account?.envKey === true
}

/** May this surface offer the sign-out? The gateway's own answer, unless the
 *  login is the environment's — that one has no sign-out anywhere. */
export function canLogout(can: boolean | undefined, account?: SubscriptionAccount): boolean {
  return can === true && !isEnvKey(account)
}

/** The detail beside a name, in one place: the environment's key reads as
 *  "provided by the environment", everything else as the vendor's own word. */
export function accountDetail(t: Translate, account: SubscriptionAccount): string {
  return isEnvKey(account) ? t('models.accountEnvKey') : (account.detail ?? '')
}

/** What the account's own line says: the name, with the plan or organization
 *  in parentheses beside it (no dot separator, owner 2026-12-01), and the
 *  moment the plan ends beside the plan when the vendor published one. */
export function accountLine(t: Translate, account: SubscriptionAccount): string {
  const parts = [accountDetail(t, account), planEndSuffix(account)].filter(Boolean)
  const detail = parts.join(' · ')
  return detail ? `${account.name}（${detail}）` : account.name
}

/**
 * The moment the plan the account holds ends, in the reader's own calendar —
 * 「12月14日 09:00」.
 *
 * The end is the vendor's own fact, so it is formatted here rather than
 * carried as text: every surface reads it in the viewer's language. A vendor
 * that published no end, or published one this build cannot read, shows
 * nothing at all.
 */
function planEndSuffix(account: SubscriptionAccount): string {
  const raw = typeof account.planExpiresAt === 'string' ? account.planExpiresAt.trim() : ''
  if (!raw) return ''
  const at = new Date(raw)
  if (!Number.isFinite(at.getTime())) return ''
  // The epoch is what a zero timestamp parses to, and no plan ends in 1970.
  if (at.getFullYear() < 2000) return ''
  const tag = currentLocale.value === 'zh' ? 'zh-CN' : 'en-US'
  return new Intl.DateTimeFormat(tag, {
    month: 'long',
    day: 'numeric',
    hour: '2-digit',
    minute: '2-digit',
  }).format(at)
}