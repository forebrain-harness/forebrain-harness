<template>
  <!-- One service, one row (plan 422): its name and state, who the machine is
       signed in as, and — where there is something to do — an icon at the end.
       A working login shows both of its actions only under the pointer; a row
       that needs work shows them always, because a reader must not have to
       hover to find out what is wrong. -->
  <div class="acct" :class="{ 'acct-quiet': quiet }" :data-testid="`acct-row-${subscription.id}`">
    <div class="acct-main">
      <div class="acct-t">
        <span class="mrow-name">{{ subscription.name }}</span>
        <span class="tag" :class="tagClass" :data-testid="`acct-state-${subscription.id}`">{{ tagText }}</span>
      </div>
      <span class="mrow-sub">{{ accountText }}</span>
      <span v-if="hint" class="acct-hint" :data-testid="`acct-hint-${subscription.id}`">{{ hint }}</span>
      <p v-if="notice" class="acct-notice" role="status" :data-testid="`acct-notice-${subscription.id}`">{{ notice }}</p>
    </div>

    <div v-if="!isEnv" class="acct-acts">
      <button
        v-if="state === 'missing'"
        type="button"
        class="iconbtn"
        :aria-label="t('models.loginTitle', { name: subscription.name })"
        :title="t('models.loginAction')"
        :data-testid="`acct-login-${subscription.id}`"
        @click="emit('login', subscription.id)"
      >
        <LogIn class="ic" aria-hidden="true" />
      </button>
      <template v-else-if="state === 'dead' || state === 'unreachable'">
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

import type { SubscriptionRow } from '@/lib/api'
import { accountLine, isEnvKey, stateLabel, stateVariant } from '@/lib/subscriptionState'
import { t } from '@/locales'

const props = defineProps<{
  subscription: SubscriptionRow
  /** What this row's last sign-out ended in (a 409 external source), or none. */
  notice?: string
}>()

const emit = defineEmits<{
  login: [id: string]
  logout: [subscription: SubscriptionRow]
}>()

const state = computed(() => props.subscription.state)
const isEnv = computed(() => isEnvKey(props.subscription.account))

/** The badge: 「已登录」 green, 「登录已失效」 amber, 「未登录」 neutral. A login
 *  held by the environment is a working one, and says so. */
const tagText = computed(() => stateLabel(t, isEnv.value ? 'usable' : state.value))
const tagClass = computed(() => {
  const variant = stateVariant(isEnv.value ? 'usable' : state.value)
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

/** The one sentence a row gets, and only when it explains something the row
 *  itself cannot show: a login that ended will come back, and an environment's
 *  login cannot be ended here. */
const hint = computed(() => {
  if (isEnv.value) return t('models.accountEnvHint', { name: props.subscription.account?.name ?? '' })
  if (state.value === 'dead' || state.value === 'unreachable') return t('models.accountDeadHint')
  return ''
})

/** Nothing is wrong with a working login, so nothing on it asks for attention. */
const quiet = computed(() => !isEnv.value && state.value !== 'dead' && state.value !== 'unreachable' && state.value !== 'missing')
</script>
