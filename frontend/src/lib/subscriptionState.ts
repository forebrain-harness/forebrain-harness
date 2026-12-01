/**
 * How one subscription's sign-in reads (plan 422): its badge colour, its one
 * word, whether this surface may offer a sign-out, and who the machine is
 * signed in as.
 *
 * The web's models page, its form and the plugin's own settings page all draw
 * the same rows, and the API sends the same `state` to each of them — so the
 * judgement lives here once instead of in three copies that could drift.
 */
import type { I18nKey } from '@/locales'
import type { SubscriptionAccount, SubscriptionRow } from './api'

/** The app's own translator (src/locales/index.ts), so `t` from useI18n passes. */
type Translate = (key: I18nKey, params?: Record<string, string | number>) => string

/** The badge's colour: signed in, needs attention, or nothing to say yet. */
export function stateVariant(state: string): 'success' | 'gray' | 'warning' {
  if (state === 'usable') return 'success'
  if (state === 'dead' || state === 'unreachable') return 'warning'
  return 'gray'
}

/** The sign-in list's two words: a subscription either holds a login here or
 *  it does not. Anything short of usable reads as 「未登录」 — the list is
 *  choosing an account, not reporting why the last one ended. */
export function stateText(t: Translate, subscription: SubscriptionRow): string {
  return subscription.state === 'usable' ? t('models.stateUsable') : t('models.subscribeNotLoggedIn')
}

/** The four states by their own names, for the pages that report rather than
 *  offer: a dead login says so, and an unreachable one says it cannot tell. */
export function stateLabel(t: Translate, state: string): string {
  switch (state) {
    case 'usable':
      return t('models.stateUsable')
    case 'dead':
      return t('models.stateDead')
    case 'unreachable':
      return t('models.stateUnreachable')
    default:
      return t('models.stateMissing')
  }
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
 *  in parentheses beside it (no dot separator, owner 2026-12-01). */
export function accountLine(t: Translate, account: SubscriptionAccount): string {
  const detail = accountDetail(t, account)
  return detail ? `${account.name}（${detail}）` : account.name
}