<template>
  <!-- The current session's output rate: a readout, not a control. The
       engine rounds it; a session with no reading renders nothing. -->
  <span
    v-if="shown"
    class="forebrain-session-rate"
    data-testid="session-rate"
  >{{ t('chat.benchUsageRateValue', { rate: formatted }) }}</span>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from '@/locales'

const props = defineProps<{ rate?: number | null }>()

const { t } = useI18n()

const shown = computed(() => typeof props.rate === 'number' && Number.isFinite(props.rate) && props.rate > 0)
const formatted = computed(() => (props.rate as number).toFixed(1))
</script>

<style scoped>
.forebrain-session-rate {
  display: inline-flex;
  align-items: center;
  padding: 0 2px;
  font-size: 11.5px;
  font-weight: 500;
  line-height: 1;
  color: var(--forebrain-text-2);
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
  user-select: none;
}
</style>
