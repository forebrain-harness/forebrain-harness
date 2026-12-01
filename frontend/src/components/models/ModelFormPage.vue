<template>
  <!-- A settings page's frame for the model form (plan 422): the title bar with
       its way back, the fields, and the two buttons that end it. The form
       itself — fields, validation, the test request, the catalog lookup — is
       ModelFormDrawer's, drawn here instead of in a drawer. -->
  <div class="mfp">
    <div class="mfp-head">
      <button type="button" class="mfp-iconbtn" :aria-label="t('models.backToModels')" data-testid="models-form-back" @click="emit('close')">
        <ArrowLeft aria-hidden="true" />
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
        <PanelTop aria-hidden="true" />
      </button>
    </div>
    <div class="mfp-body"><slot /></div>
    <div v-if="$slots.footer" class="mfp-foot"><slot name="footer" /></div>
  </div>
</template>

<script setup lang="ts">
/**
 * The frame the model form wears when the panel draws it as a page. Its tokens
 * are the editor's own (`--vscode-*`), because this page is meant to read as
 * one of VS Code's settings pages; the web's drawer keeps its own look.
 */
import { ArrowLeft, PanelTop } from 'lucide-vue-next'

import { t } from '@/locales'

withDefaults(
  defineProps<{
    title: string
    /** Present when the page may widen itself into an editor tab. */
    onOpenTab?: () => void
  }>(),
  { onOpenTab: undefined },
)

const emit = defineEmits<{ close: [] }>()
</script>

<style scoped>
.mfp {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
  background: var(--vscode-editor-background, #1e1e1e);
  color: var(--vscode-foreground, #cccccc);
  font-size: 13px;
}
.mfp-head {
  height: 34px;
  flex: none;
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 0 8px 0 6px;
  border-bottom: 1px solid var(--vscode-panel-border, #2b2b2b);
}
.mfp-title {
  font-size: 13px;
  font-weight: 600;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
  min-width: 0;
}
.mfp-grow {
  flex: 1;
}
.mfp-iconbtn {
  width: 26px;
  height: 26px;
  flex: none;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  border: 0;
  background: transparent;
  color: var(--vscode-descriptionForeground, #9d9d9d);
  border-radius: 4px;
  padding: 0;
  cursor: pointer;
}
.mfp-iconbtn:hover,
.mfp-iconbtn:focus-visible {
  background: var(--vscode-list-hoverBackground, #2a2d2e);
  color: var(--vscode-foreground, #cccccc);
}
.mfp-iconbtn svg {
  width: 15px;
  height: 15px;
  fill: none;
  stroke: currentColor;
  stroke-width: 2;
  stroke-linecap: round;
  stroke-linejoin: round;
}
.mfp-body {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  overflow-x: hidden;
}
.mfp-foot {
  flex: none;
  display: flex;
  gap: 6px;
  justify-content: flex-end;
  align-items: center;
  padding: 8px 10px;
  border-top: 1px solid var(--vscode-panel-border, #2b2b2b);
  background: var(--vscode-editor-background, #1e1e1e);
}
</style>