<template>
  <!-- One service's sign-in, on its own page (plan 422): the title names the
       service, and the flow underneath handles exactly that one. -->
  <div class="fhs" data-testid="provider-login">
    <div class="page">
      <div class="page-head">
        <button type="button" class="iconbtn" :aria-label="t('models.backToAccounts')" data-testid="login-back" @click="emit('back')">
          <ArrowLeft class="ic" aria-hidden="true" />
        </button>
        <span class="page-title" data-testid="login-title">{{ t('models.loginTitle', { name: name || subscriptionId }) }}</span>
        <span class="grow" />
      </div>
      <div class="page-body">
        <!-- The steps are the web's own flow: the device code, the paste-back
             branch, the poll and the model picker all live there, so this page
             cannot drift from the modal the web draws. `page` tells it there is
             no list to step back to and that opening it means signing in
             again, even when a login still works. -->
        <SubscriptionLoginFlow
          variant="page"
          :initial-id="subscriptionId"
          :mode="mode"
          @close="emit('back')"
          @saved="emit('saved')"
          @changed="emit('changed')"
        />
      </div>
      <div class="page-foot">
        <button type="button" class="btn" data-testid="login-cancel" @click="emit('back')">{{ t('common.cancel') }}</button>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
/**
 * The sign-in page for one subscription. It reads the subscriptions once for
 * the title's service name — the flow reads them again for its own state,
 * which is the copy that must be current — and draws the flow's step 2.
 */
import { onMounted, ref } from 'vue'
import { ArrowLeft } from 'lucide-vue-next'

import SubscriptionLoginFlow from '@/components/models/SubscriptionLoginFlow.vue'
import { forebrainApi } from '@/lib/api'
import { t } from '@/locales'

import './settings.css'

const props = defineProps<{
  subscriptionId: string
  /** 继续用这个账号 (a row click) rather than signing this service in again
   *  (an icon on the row). */
  mode?: 'login' | 'continue'
}>()

const emit = defineEmits<{
  back: []
  saved: []
  changed: []
}>()

/** The service's display name; the id stands in until the read answers. */
const name = ref('')

onMounted(async () => {
  try {
    const rows = await forebrainApi.subscriptions()
    name.value = rows.find((row) => row.id === props.subscriptionId)?.name ?? ''
  } catch {
    // The title keeps the id: a name nobody could read is not worth a banner.
  }
})
</script>