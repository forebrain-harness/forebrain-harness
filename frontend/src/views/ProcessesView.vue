<template>
  <div
    class="flex flex-1 flex-col overflow-y-auto bg-[var(--forebrain-bg)] px-3 pb-12 pt-6 sm:px-6"
    data-testid="processes-view"
  >
    <div class="mx-auto flex w-full max-w-5xl flex-col gap-4">
      <ProcessesPanel />
    </div>
  </div>
</template>

<script setup lang="ts">
/**
 * The /processes route (plan 520): a thin shell over the shared
 * ProcessesPanel, which both the web page and the VS Code webview mount.
 */
import ProcessesPanel from '@/components/processes/ProcessesPanel.vue'
</script>
