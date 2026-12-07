<template>
  <!-- One service, one row (plan 422): its name and state, who the machine is
       signed in as, and — where there is something to do — an icon at the end.
       A working login shows both of its actions only under the pointer; a row
       that needs work shows them always, because a reader must not have to
       hover to find out what is wrong. -->
  <div class="acct" :class="{ 'acct-quiet': quiet }" :data-testid="`acct-row-${subscription.id}`">
    <!-- A login that works is the way on to the models it unlocked: the row
         itself is the 「继续用这个账号」 action (the terminal's /connect has the
         same one), and the two icons stay its own. -->
    <div
      class="acct-main"
      :class="{ 'acct-main--link': canContinue }"
      :role="canContinue ? 'button' : undefined"
      :tabindex="canContinue ? 0 : undefined"
      :aria-label="canContinue ? t('models.continueAccount') : undefined"
      :data-testid="`acct-continue-${subscription.id}`"
      @click="continueToModels"
      @keydown.enter.prevent="continueToModels"
      @keydown.space.prevent="continueToModels"
    >
      <div class="acct-t">
        <span class="mrow-name">{{ subscription.name }}</span>
        <!-- One word, and only when the login needs work: a sign-in that stands
             is named by its account line alone (the same rule the terminal and
             the web draw, owner 2026-12-01). -->
        <span v-if="stateTag" class="tag" :class="tagClass" :data-testid="`acct-state-${subscription.id}`">{{ stateTag }}</span>
      </div>
      <span class="mrow-sub">{{ accountText }}</span>
      <!-- The plan's remaining allowance, when it meters one (the same line the
           web's account bar and the terminal's account page draw). -->
      <span v-if="usageText" class="acct-usage" :data-testid="`acct-usage-${subscription.id}`">{{ usageText }}</span>
      <span v-if="hint" class="acct-hint" :data-testid="`acct-hint-${subscription.id}`">{{ hint }}</span>
      <p v-if="notice" class="acct-notice" role="status" :data-testid="`acct-notice-${subscription.id}`">{{ notice }}</p>
    </div>

    <div v-if="!isEnv" class="acct-acts">
      <button
        v-if="shown === 'missing'"
        type="button"
        class="iconbtn"
        :aria-label="t('models.loginTitle', { name: subscription.name })"
        :title="t('models.loginAction')"
        :data-testid="`acct-login-${subscription.id}`"
        @click="emit('login', subscription.id)"
      >
        <LogIn class="ic" aria-hidden="true" />
      </button>
      <template v-else-if="needsWork">
        <button
          type="button"
          class="iconbtn"
          :aria-label="t('models.reloginAria', { name: subscription.name })"
          :title="t('models.relogin')"
          :data-testid="`acct-relogin-${subscription.id}`"
          @click="emit('login', subscription.id)"
        >
          <RefreshCw class="ic" aria-hidden="true" />
        </button>
        <button
          type="button"
          class="iconbtn danger"
          :aria-label="t('models.logoutAria', { name: subscription.name })"
          :title="t('models.logout')"
          :data-testid="`acct-logout-${subscription.id}`"
          @click="emit('logout', subscription)"
        >
          <LogOut class="ic" aria-hidden="true" />
        </button>
      </template>
      <template v-else>
        <button
          type="button"
          class="iconbtn"
          :aria-label="t('models.switchAccountAria', { name: subscription.name })"
          :title="t('models.switchAccount')"
          :data-testid="`acct-switch-${subscription.id}`"
          @click="emit('login', subscription.id)"
        >
          <ArrowLeftRight class="ic" aria-hidden="true" />
        </button>
        <button
          type="button"
          class="iconbtn danger"
          :aria-label="t('models.logoutAria', { name: subscription.name })"
          :title="t('models.logout')"
          :data-testid="`acct-logout-${subscription.id}`"
          @click="emit('logout', subscription)"
        >
          <LogOut class="ic" aria-hidden="true" />
        </button>
      </template>
    </div>
  </div>
</template>

<script setup lang="ts">
/**
 * One subscription on the accounts page. The state word says what is wrong; the
 * colour is left to the icons that have something to do (owner 2026-12-01).
 */
import { computed } from 'vue'
import { ArrowLeftRight, LogIn, LogOut, RefreshCw } from 'lucide-vue-next'

import type { SubscriptionRow, SubscriptionUsage } from '@/lib/api'
import { accountLine, holdsLogin, isEnvKey, stateVariant, stateWord } from '@/lib/subscriptionState'
import { t } from '@/locales'

const props = defineProps<{
  subscription: SubscriptionRow
  /** What this row's last sign-out ended in (a 409 external source), or none. */
  notice?: string
  /** The plan's remaining allowance, when this service meters one. */
  usage?: SubscriptionUsage
}>()

const emit = defineEmits<{
  login: [id: string]
  logout: [subscription: SubscriptionRow]
  /** 「继续用这个账号」: that service's models, for the login it already holds. */
  pickModels: [id: string]
}>()

const state = computed(() => props.subscription.state)
const isEnv = computed(() => isEnvKey(props.subscription.account))
/** What the row reports: the environment's own login stands by definition. */
const shown = computed(() => (isEnv.value ? 'usable' : state.value))

/** A working login — the environment's own counts — is a way on; anything that
 *  needs work leads with its icon instead. */
const canContinue = computed(() => holdsLogin(shown.value))

function continueToModels(): void {
  if (canContinue.value) emit('pickModels', props.subscription.id)
}

/** The one word a login that needs work says: 「登录已失效」 or 「未登录」. A
 *  login that stands says nothing — 「已登录」 would repeat the account line. */
const stateTag = computed(() => stateWord(t, shown.value))

/** A login that ended: the row offers signing in again beside the sign-out. */
const needsWork = computed(() => shown.value === 'dead')
const tagClass = computed(() => {
  const variant = stateVariant(shown.value)
  return variant === 'success' ? 'tag-ok' : variant === 'warning' ? 'tag-warn' : 'tag-plain'
})

/** Who this row is signed in as: the name with the plan in parentheses, the
 *  variable's own name for a login the environment provides, or nothing at
 *  all when there is nothing stored. */
const accountText = computed(() => {
  const account = props.subscription.account
  if (!account) return t('models.accountMissing')
  return accountLine(t, account)
})

/** The plan meter as one line of figures — 「5h 58% · 周 12%」 — or '' when the
 *  service meters nothing, the read failed, or no window published a share. */
const usageText = computed(() => {
  const windows = props.usage?.windows ?? []
  const parts = windows
    .map((window) => {
      const label = window.kind === 'weekly' ? t('models.usageWeek') : t('models.usageInterval')
      if (window.unlimited) return `${label} ∞`
      if (typeof window.remaining_percent !== 'number') return ''
      return `${label} ${window.remaining_percent}%`
    })
    .filter(Boolean)
  return parts.join(' · ')
})

/** The one sentence a row gets, and only when it explains something the row
 *  itself cannot show: a login that ended will come back, and an environment's
 *  login cannot be ended here. */
const hint = computed(() => {
  if (isEnv.value) return t('models.accountEnvHint', { name: props.subscription.account?.name ?? '' })
  if (shown.value === 'dead') return t('models.accountDeadHint')
  return ''
})

/** Nothing is wrong with a working login, so nothing on it asks for attention. */
const quiet = computed(() => !isEnv.value && holdsLogin(shown.value))
</script>
