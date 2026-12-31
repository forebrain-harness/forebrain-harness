<script setup lang="ts">
/**
 * The notice above the composer while the conversation's background processes
 * are still running (plan 654): the turn may have ended, but the work it
 * started did not. The button opens the same processes panel the navigation
 * offers, so the reader can watch or stop what is running.
 */
import { SquareTerminal } from 'lucide-vue-next'
import { Button } from '@repo/shadcn-vue/components/ui/button'
import type { ProcessRecord } from '@/lib/api'
import { useI18n } from '@/locales'

defineProps<{ processes: ProcessRecord[] }>()
const emit = defineEmits<{ (e: 'view'): void }>()

const { t } = useI18n()
</script>

<template>
  <div
    v-if="processes.length > 0"
    class="background-processes-banner mb-2 flex items-center gap-2 rounded-lg border px-3 py-2 text-[13px]"
    role="status"
    aria-live="polite"
    data-testid="background-processes-banner"
  >
    <SquareTerminal class="size-4 shrink-0" aria-hidden="true" />
    <span class="min-w-0 flex-1">{{ t('chat.backgroundProcessesRunning', { n: processes.length }) }}</span>
    <Button
      type="button"
      class="forebrain-btn forebrain-btn-ghost h-7 shrink-0 px-3 text-[12px]"
      data-testid="background-processes-view"
      @click="emit('view')"
    >
      {{ t('chat.backgroundProcessesView') }}
    </Button>
  </div>
</template>

<style scoped>
.background-processes-banner {
  border-color: rgba(96, 165, 250, 0.38);
  background: rgba(96, 165, 250, 0.12);
  color: rgb(37, 99, 235);
}

html.dark .background-processes-banner {
  color: rgb(147, 197, 253);
}
</style>