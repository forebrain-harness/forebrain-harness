<template>
  <!-- The idle composer's next-step suggestion, as the editor's own settings
       page (plan 453): the same block the web settings page draws, reached
       from the tab's own rail. The block reads and writes the settings form
       the page owns, so a save is one PATCH carrying the two
       `agents.prompt_suggestion.*` paths. -->
  <div class="fhs" data-testid="suggestion-settings-page">
    <div class="wide-main">
      <PromptSuggestionModelGroup :form="form" />
    </div>
  </div>
</template>

<script setup lang="ts">
/**
 * The next-step suggestion's page in the editor's settings tab (plan 453): one
 * global row — a configured model row and a thinking level — for the idle
 * composer's prediction. An empty model row leaves the suggestion on the
 * conversation's own model, which is what it has always done.
 *
 * The page owns the form because the webview has no SettingsView to load it:
 * the block reads the stored values the form holds.
 */
import { onMounted } from 'vue'

import PromptSuggestionModelGroup from '@/components/settings/PromptSuggestionModelGroup.vue'
import { useSettingsForm } from '@/components/settings/form/useSettingsForm'

const form = useSettingsForm()

onMounted(() => {
  void form.load()
})
</script>
