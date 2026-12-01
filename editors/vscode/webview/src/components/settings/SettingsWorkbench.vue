<template>
  <!-- The settings tab (plan 422): the same pages the sidebar draws, with a
       rail of categories beside them. 「订阅账号」 is reached from the models
       page, so the rail has exactly two entries and neither of them counts
       pages — the count beside 「扩展设置」 is the settings the extension
       contributes, which is the editor's own number (owner 2026-12-01). -->
  <div class="fhs" data-testid="settings-workbench">
    <div class="wide">
      <nav class="rail" aria-label="设置分类">
        <div class="rail-h">Forebrain</div>
        <button
          type="button"
          class="rail-item"
          :aria-current="page === 'models' ? 'true' : undefined"
          data-testid="settings-rail-models"
          @click="backToModels"
        >
          <span>{{ t('models.modelsTitle') }}</span>
          <span class="grow" />
        </button>
        <button type="button" class="rail-item" data-testid="settings-rail-native" @click="onOpenNative?.()">
          <span>{{ t('models.extensionSettings') }}</span>
          <span class="grow" />
          <span class="n" data-testid="settings-native-count">{{ countText }}</span>
        </button>
      </nav>

      <div class="wide-main">
        <ProviderLoginPage
          v-if="loginFor !== null"
          :subscription-id="loginFor"
          @back="loginFor = null"
          @saved="loginFor = null"
        />
        <AccountSettingsPage
          v-else-if="page === 'accounts'"
          variant="tab"
          @back="page = 'models'"
          @login="openLogin"
        />
        <ModelsSettingsPage v-else variant="tab" @add="() => {}" @edit="() => {}" @subscribe="() => { page = 'accounts' }" />
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
/**
 * The models page in an editor tab: a rail on the left, rows on the right. The
 * pages are the sidebar's own — no second copy of the list, the accounts or the
 * sign-in — and the rail only decides which one is on screen and where 返回
 * goes: a sign-in opened here comes back here, not to the conversation the
 * sidebar has hidden.
 *
 * The list's own 「添加模型」 and row clicks have nowhere to go in a tab: the
 * form is a page of the sidebar's machine, so the tab shows the pages it owns
 * and leaves creating and editing to the panel (the tab is for reading and for
 * the account work the sidebar is too narrow for).
 */
import { computed, ref } from 'vue'

import AccountSettingsPage from './AccountSettingsPage.vue'
import ModelsSettingsPage from './ModelsSettingsPage.vue'
import ProviderLoginPage from './ProviderLoginPage.vue'
import { t } from '@/locales'

import './settings.css'

const props = withDefaults(
  defineProps<{
    /** The page the tab was opened on. */
    page: 'models' | 'accounts'
    /** How many settings the extension contributes, from the host's own frame. */
    settingsCount?: number
    /** Opens the extension's settings in the editor, where they live. */
    onOpenNative?: () => void
  }>(),
  { settingsCount: 0, onOpenNative: undefined },
)

const emit = defineEmits<{ 'update:page': [page: 'models' | 'accounts'] }>()

/** The pages this tab walks through: the two the app draws, and a sign-in. */
const page = ref<'models' | 'accounts'>(props.page)
const loginFor = ref<string | null>(null)

const countText = computed(() => t('models.groupCount', { n: props.settingsCount }))

function backToModels(): void {
  loginFor.value = null
  page.value = 'models'
  emit('update:page', 'models')
}

function openLogin(id: string): void {
  loginFor.value = id
}
</script>