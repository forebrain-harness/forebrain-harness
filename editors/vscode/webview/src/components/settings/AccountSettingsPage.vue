<template>
  <!-- The subscription accounts (plan 422): one row per service, each managed on
       its own — the way the web's settings page draws them. 「订阅账号」 is not a
       branch of the settings tree; the models page's 「订阅登录」 comes here. -->
  <div class="fhs" :data-testid="variant === 'tab' ? 'accounts-settings-tab' : 'accounts-settings'">
    <div class="page">
      <div class="page-head">
        <!-- In the tab the rail's 「模型管理」 is the way back (the prototype
             draws no arrow there); the sidebar's page needs its own. -->
        <button
          v-if="variant === 'panel'"
          type="button"
          class="iconbtn"
          :aria-label="t('models.backToModels')"
          data-testid="accounts-back"
          @click="emit('back')"
        >
          <ArrowLeft class="ic" aria-hidden="true" />
        </button>
        <span class="page-title">{{ t('models.accountsTitle') }}</span>
        <span class="grow" />
        <button
          v-if="variant === 'panel'"
          type="button"
          class="iconbtn"
          :aria-label="t('models.openInTab')"
          :title="t('models.openInTab')"
          data-testid="accounts-open-tab"
          @click="openInTab"
        >
          <PanelTop class="ic" aria-hidden="true" />
        </button>
      </div>

      <div class="page-body">
        <div class="group">
          <span class="gcount">{{ t('models.groupCount', { n: subscriptions.length }) }}</span>
        </div>
        <div v-if="loading && !subscriptions.length" class="state" data-testid="accounts-loading">
          <span class="spin" aria-hidden="true" />{{ t('models.readingAccounts') }}
        </div>
        <div v-else-if="error" class="state" data-testid="accounts-error">
          <div class="lead">{{ t('models.accountsLoadFailed') }}</div>
          <div class="acts">
            <button type="button" class="btn" data-testid="accounts-retry" @click="load">{{ t('models.retry') }}</button>
          </div>
        </div>
        <AccountRow
          v-for="row in ordered"
          v-else
          :key="row.id"
          :subscription="row"
          :notice="notices[row.id] ?? ''"
          :usage="usages[row.id]"
          @login="emit('login', $event)"
          @pick-models="emit('pickModels', $event)"
          @logout="askLogout"
        />
      </div>

      <!-- The sign-out is this service's own, and it asks first: the login this
           machine stores is removed, the models it added stay and cannot call
           until the person signs in again. A credential file another client
           shares is named, so its sign-out is never silent. -->
      <ForebrainModal
        :open="logoutRow !== null"
        size="sm"
        :title="t('models.logoutTitle')"
        @close="logoutRow = null"
      >
        <div class="fhs inline">
          <p class="dlg-acct" data-testid="logout-account">{{ logoutName }}</p>
          <p>{{ logoutMessage }}</p>
        </div>
        <template #footer>
          <div class="fhs inline fh-dialog-acts">
            <button type="button" class="btn btn-danger" data-testid="logout-confirm" @click="confirmLogout">
              {{ t('models.logoutConfirm') }}
            </button>
            <button type="button" class="btn" data-testid="logout-cancel" @click="logoutRow = null">
              {{ t('common.cancel') }}
            </button>
          </div>
        </template>
      </ForebrainModal>
    </div>
  </div>
</template>

<script setup lang="ts">
/**
 * Every subscription this install can sign in to, one row each. A sign-out is
 * that row's alone: the confirmation names the service and its account, and an
 * answer saying an external source will sign the machine back in is reported
 * on the row rather than claimed as a finished sign-out.
 */
import { computed, ref } from 'vue'
import { ArrowLeft, PanelTop } from 'lucide-vue-next'

import ForebrainModal from '@/components/common/ForebrainModal.vue'
import AccountRow from './AccountRow.vue'
import {
  forebrainApi,
  GatewayHttpError,
  getErrorMessage,
  type SubscriptionRow,
  type SubscriptionUsage,
} from '@/lib/api'
import { accountLine } from '@/lib/subscriptionState'
import { t } from '@/locales'

import './settings.css'

const props = withDefaults(
  defineProps<{
    variant?: 'panel' | 'tab'
    onOpenTab?: () => void
  }>(),
  { variant: 'panel', onOpenTab: undefined },
)

const emit = defineEmits<{
  back: []
  /** 「登录 / 重新登录 / 换个账号」: that one service's sign-in page. */
  login: [id: string]
  /** A working login's row was clicked: the models it unlocked. */
  pickModels: [id: string]
}>()

const subscriptions = ref<SubscriptionRow[]>([])
const loading = ref(false)
const error = ref('')
const logoutRow = ref<SubscriptionRow | null>(null)
/** What a sign-out ended in, per service: the external source that will sign
 *  this machine back in. Kept per row, so one row's answer is not another's. */
const notices = ref<Record<string, string>>({})
/** The plan meter of each service that meters one, per id. Read after the
 *  list, one request per signed-in row, and absent when the read fails: the
 *  meter is a decoration on a row whose account line is already true. */
const usages = ref<Record<string, SubscriptionUsage>>({})

/** Needs work first (a login that ended, then one that never happened), the
 *  working ones after; each group by name. */
const ordered = computed(() =>
  [...subscriptions.value].sort((a, b) => {
    const rank = (row: SubscriptionRow) => (row.state === 'dead' || row.state === 'unreachable' ? 0 : row.state === 'missing' ? 1 : 2)
    return rank(a) - rank(b) || a.name.localeCompare(b.name)
  }),
)

/** The confirmation names the service and, in parentheses, whose login it is —
 *  the same line the web's sign-out draws. */
const logoutName = computed(() => {
  const row = logoutRow.value
  if (!row) return ''
  const account = row.account
  return account ? `${row.name}（${accountLine(t, account)}）` : row.name
})

const logoutMessage = computed(() => {
  const shared = logoutRow.value?.account?.sharedPath
  const text = t('models.logoutMessage')
  return shared ? text + t('models.logoutShared', { path: shared }) : text
})

async function loadUsage(row: SubscriptionRow): Promise<void> {
  if (row.state !== 'usable') return
  try {
    const read = await forebrainApi.subscriptionUsage(row.id)
    if (!read.supported || !read.signedIn) return
    // A plan that meters each model on its own reports no window: its meter
    // is the per-model balances.
    if (!read.windows.length && !read.models?.length) return
    // The list may have been reread while this read was in flight (a sign-out
    // on this page): only a row that is still signed in keeps its meter.
    if (subscriptions.value.find((entry) => entry.id === row.id)?.state !== 'usable') return
    usages.value = { ...usages.value, [row.id]: read }
  } catch {
    // A vendor that will not answer leaves the row without a meter.
  }
}

async function load(): Promise<void> {
  loading.value = true
  error.value = ''
  try {
    subscriptions.value = await forebrainApi.subscriptions()
    // A row that is no longer signed in must not keep the meter it read while
    // it was: the list is the truth about who is signed in, the meter only
    // decorates a row that is.
    const usable = new Set(subscriptions.value.filter((row) => row.state === 'usable').map((row) => row.id))
    usages.value = Object.fromEntries(Object.entries(usages.value).filter(([id]) => usable.has(id)))
    // One read per signed-in row, beside the list: a row's meter arriving late
    // must never hold the page.
    for (const row of subscriptions.value) void loadUsage(row)
  } catch (cause) {
    error.value = getErrorMessage(cause)
  } finally {
    loading.value = false
  }
}

function askLogout(row: SubscriptionRow): void {
  logoutRow.value = row
}

async function confirmLogout(): Promise<void> {
  const row = logoutRow.value
  logoutRow.value = null
  if (!row) return
  try {
    await forebrainApi.logoutSubscription(row.id)
  } catch (cause) {
    if (cause instanceof GatewayHttpError && cause.payload?.externalLogin) {
      // The stored login is gone, but something else signs this machine back
      // in. Saying "signed out" here would be a lie (the web says the same).
      notices.value = { ...notices.value, [row.id]: t('models.logoutExternal') }
      await load()
      return
    }
    notices.value = { ...notices.value, [row.id]: t('models.logoutFailed') }
    return
  }
  notices.value = { ...notices.value, [row.id]: '' }
  await load()
}

function openInTab(): void {
  void props.onOpenTab?.()
}

// The page draws the state it can read now; a request that hangs leaves the
// spinner, never a page that never opened.
void load()
</script>