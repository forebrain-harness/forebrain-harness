<template>
  <ForebrainModal :open="open" size="xl" :title="t('models.subscribeTitle')" @close="emit('close')">
    <!-- The flow owns the three steps; this shell only puts the modal around
         them (plan 422). The panel draws the same flow on its own page. -->
    <SubscriptionLoginFlow
      v-if="open"
      :initial-id="initialId"
      :known="known"
      @close="emit('close')"
      @saved="emit('saved')"
      @changed="emit('changed')"
    />
  </ForebrainModal>
</template>

<script setup lang="ts">
/**
 * The one door into every subscription (plan 266): pick it, sign in to it, then
 * choose the models it unlocked. The modal shell over {@link SubscriptionLoginFlow}
 * — the flow itself is shared with the plugin's settings page, which draws the
 * same steps on a page instead of in a dialog (plan 422).
 */
import ForebrainModal from '@/components/common/ForebrainModal.vue'
import SubscriptionLoginFlow from '@/components/models/SubscriptionLoginFlow.vue'
import type { SubscriptionRow } from '@/lib/api'
import { useI18n } from '@/locales'

withDefaults(
  defineProps<{
    open: boolean
    /** A subscription to open on (the drawer's 「重新登录」); '' starts at step 1. */
    initialId?: string
    /** Known subscriptions, when the caller already read them. */
    known?: SubscriptionRow[]
  }>(),
  { initialId: '', known: () => [] },
)

const emit = defineEmits<{ close: []; saved: []; changed: [] }>()

const { t } = useI18n()
</script>
