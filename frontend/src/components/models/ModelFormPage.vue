<template>
  <!-- A settings page's frame for the model form (plan 422): the title bar with
       its way back, the fields, and the two buttons that end it. The form
       itself — fields, validation, the test request, the catalog lookup — is
       ModelFormDrawer's, drawn here instead of in a drawer. -->
  <div class="mfp">
    <div class="mfp-head">
      <button type="button" class="mfp-iconbtn" :aria-label="t('models.backToModels')" data-testid="models-form-back" @click="emit('close')">
        <svg class="mfp-icon" viewBox="0 0 16 16" aria-hidden="true"><path d="m10 3-5 5 5 5M5 8h8" /></svg>
      </button>
      <span class="mfp-title" data-testid="models-form-title">{{ title }}</span>
      <span class="mfp-grow" />
      <button
        v-if="onOpenTab"
        type="button"
        class="mfp-iconbtn"
        :aria-label="t('models.openInTab')"
        :title="t('models.openInTab')"
        data-testid="models-form-open-tab"
        @click="onOpenTab()"
      >
        <svg class="mfp-icon" viewBox="0 0 16 16" aria-hidden="true"><rect x="2" y="3" width="12" height="10" rx="1" /><path d="M2 6h12M7 6v7" /></svg>
      </button>
    </div>
    <div class="mfp-body" :inert="inert"><slot /></div>
    <div v-if="$slots.footer" class="mfp-foot" :inert="inert"><slot name="footer" /></div>
  </div>
</template>

<script setup lang="ts">
/**
 * The frame the model form wears when the panel draws it as a page. Its tokens
 * are the editor's own (`--vscode-*`), because this page is meant to read as
 * one of VS Code's settings pages; the web's drawer keeps its own look. The
 * rules live in `modelFormPage.css`, which also styles the fields the form
 * puts inside this frame.
 */
import { t } from '@/locales'

withDefaults(
  defineProps<{
    title: string
    /** Present when the page may widen itself into an editor tab. */
    onOpenTab?: () => void
    /** The page is behind a dialog that owns the keyboard. */
    inert?: boolean
  }>(),
  { onOpenTab: undefined, inert: false },
)

const emit = defineEmits<{ close: [] }>()
</script>
