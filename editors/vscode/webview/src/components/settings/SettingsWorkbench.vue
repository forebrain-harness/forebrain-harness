<template>
  <!-- The settings tab (plan 422): the same pages the sidebar draws, with a
       rail of categories beside them. 「订阅账号」 is reached from the models
       page, so the rail's entries are categories and none of them counts
       pages — the count beside 「扩展设置」 is the settings the extension
       contributes, which is the editor's own number (owner 2026-12-01).
       The third entry is the idle composer's next-step suggestion (plan 453),
       appended last so the two that were there keep their place. -->
  <div class="fhs" data-testid="settings-workbench">
    <div class="wide">
      <nav class="rail" aria-label="设置分类">
        <div class="rail-h">Forebrain</div>
        <button
          type="button"
          class="rail-item"
          :aria-current="current === 'models' ? 'true' : undefined"
          data-testid="settings-rail-models"
          @click="openModels"
        >
          <span>{{ t('models.modelsTitle') }}</span>
          <span class="grow" />
        </button>
        <button type="button" class="rail-item" data-testid="settings-rail-native" @click="onOpenNative?.()">
          <span>{{ t('models.extensionSettings') }}</span>
          <span class="grow" />
          <span class="n" data-testid="settings-native-count">{{ countText }}</span>
        </button>
        <button
          type="button"
          class="rail-item"
          :aria-current="current === 'suggestions' ? 'true' : undefined"
          data-testid="settings-rail-suggestions"
          @click="openSuggestions"
        >
          <span>{{ t('models.promptSuggestionTitle') }}</span>
          <span class="grow" />
        </button>
      </nav>

      <div class="wide-main">
        <!-- The pages are {@link SettingsPages}, the same component the sidebar
             mounts: the list, the form behind it, the accounts and a sign-in all
             work here, and 返回 inside them walks the same way it does there. -->
        <SettingsPages ref="pages" variant="tab" :initial-page="page" @page="current = $event" />
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
/**
 * The models page in an editor tab: a rail on the left, the panel's pages on the
 * right. The rail only decides where 「模型管理」 goes and where 「扩展设置」 opens
 * — everything inside the pages is the sidebar's own machine, so the two
 * surfaces cannot drift and neither keeps a second copy of the walk.
 */
import { computed, ref } from 'vue'

import SettingsPages from './SettingsPages.vue'
import { t } from '@/locales'

import './settings.css'

const props = withDefaults(
  defineProps<{
    /** The page the tab was opened on. */
    page: 'models' | 'accounts' | 'suggestions'
    /** How many settings the extension contributes, from the host's own frame. */
    settingsCount?: number
    /** Opens the extension's settings in the editor, where they live. */
    onOpenNative?: () => void
  }>(),
  { settingsCount: 0, onOpenNative: undefined },
)

const pages = ref<InstanceType<typeof SettingsPages> | null>(null)

/** Which page is up, for the rail's own mark. */
const current = ref<'models' | 'accounts' | 'suggestions'>(props.page)

const countText = computed(() => t('models.groupCount', { n: props.settingsCount }))

/** 「模型管理」: the list, from wherever the tab had wandered. */
function openModels(): void {
  pages.value?.openModels()
  current.value = 'models'
}

/** 「下一步推荐」: the idle composer's suggestion row (plan 453). */
function openSuggestions(): void {
  pages.value?.openSuggestions()
  current.value = 'suggestions'
}
</script>