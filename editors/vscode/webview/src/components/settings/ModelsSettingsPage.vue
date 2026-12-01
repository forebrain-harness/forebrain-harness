<template>
  <!-- The models page, drawn the way VS Code's settings editor draws one: a
       search box, the actions for the whole group, then one row per model.
       It replaces the conversation in the sidebar, and it is the right-hand
       half of the settings tab; the rail is the tab's own. -->
  <div class="fhs" :data-testid="variant === 'tab' ? 'models-settings-tab' : 'models-settings'">
    <div class="page">
      <div v-if="variant === 'panel'" class="page-head">
        <button type="button" class="iconbtn" :aria-label="t('models.backToChat')" data-testid="models-back" @click="emit('back')">
          <ArrowLeft class="ic" aria-hidden="true" />
        </button>
        <span class="page-title">{{ t('models.modelsTitle') }}</span>
        <span class="grow" />
        <button
          type="button"
          class="iconbtn"
          :aria-label="t('models.openInTab')"
          :title="t('models.openInTab')"
          data-testid="models-open-tab"
          @click="openInTab"
        >
          <PanelTop class="ic" aria-hidden="true" />
        </button>
      </div>

      <div v-if="variant === 'panel'" class="search">
        <Search class="ic" aria-hidden="true" />
        <input
          v-model="q"
          type="search"
          :placeholder="t('models.searchPlaceholder')"
          :aria-label="t('models.searchPlaceholder')"
          data-testid="models-search"
        />
        <button v-if="q" type="button" class="clr" :aria-label="t('models.clearSearch')" data-testid="models-clear" @click="clearSearch">
          <X class="ic" aria-hidden="true" />
        </button>
      </div>

      <div v-if="variant === 'tab'" class="wide-head">
        <div class="search">
          <Search class="ic" aria-hidden="true" />
          <input
            v-model="q"
            type="search"
            :placeholder="t('models.searchPlaceholder')"
            :aria-label="t('models.searchPlaceholder')"
            data-testid="models-search"
          />
          <button v-if="q" type="button" class="clr" :aria-label="t('models.clearSearch')" data-testid="models-clear" @click="clearSearch">
            <X class="ic" aria-hidden="true" />
          </button>
        </div>
      </div>

      <div v-if="variant === 'panel'" class="page-actions">
        <button type="button" class="btn btn-primary" data-testid="models-add" @click="emit('add')">
          <Plus class="ic" aria-hidden="true" />{{ t('models.add') }}
        </button>
        <button type="button" class="btn" data-testid="models-login" @click="emit('subscribe', '')">
          <LogIn class="ic" aria-hidden="true" />{{ t('models.subscribe') }}
        </button>
        <span class="grow" />
        <button type="button" class="iconbtn" :aria-label="t('common.refresh')" :title="t('common.refresh')" data-testid="models-refresh" @click="refresh">
          <RotateCw class="ic" aria-hidden="true" />
        </button>
      </div>

      <div :class="variant === 'tab' ? 'wide-body' : 'page-body'">
        <div v-if="variant === 'tab'" class="page-actions">
          <button type="button" class="btn btn-primary" data-testid="models-add" @click="emit('add')">
            <Plus class="ic" aria-hidden="true" />{{ t('models.add') }}
          </button>
          <button type="button" class="btn" data-testid="models-login" @click="emit('subscribe', '')">
            <LogIn class="ic" aria-hidden="true" />{{ t('models.subscribe') }}
          </button>
          <span class="grow" />
          <button type="button" class="btn" data-testid="models-refresh" @click="refresh">
            <RotateCw class="ic" aria-hidden="true" />{{ t('common.refresh') }}
          </button>
        </div>

        <div class="group">
          <span class="gname">{{ t('models.colModel') }}</span>
          <span class="gcount">{{ countText }}</span>
        </div>

        <!-- Three states and the empty search, each saying what it is: a
             request that hangs leaves 「正在读取模型」 here, never a blank. -->
        <div v-if="loading && !rows.length" class="state" data-testid="models-loading">
          <span class="spin" aria-hidden="true" />{{ t('models.readingModels') }}
        </div>
        <div v-else-if="error" class="state" data-testid="models-error">
          <div class="lead">{{ t('models.loadFailed') }}</div>
          <div class="acts">
            <button type="button" class="btn" data-testid="models-retry" @click="refresh">{{ t('models.retry') }}</button>
          </div>
        </div>
        <div v-else-if="!rows.length && !q.trim()" class="state" data-testid="models-empty">
          <div class="lead">{{ t('models.emptyTitle') }}</div>
          <div class="acts">
            <button type="button" class="btn btn-primary" @click="emit('add')">
              <Plus class="ic" aria-hidden="true" />{{ t('models.add') }}
            </button>
            <button type="button" class="btn" @click="emit('subscribe', '')">{{ t('models.subscribe') }}</button>
          </div>
        </div>
        <div v-else-if="!rows.length" class="state" data-testid="models-no-match">
          {{ t('models.noMatch', { q: q.trim() }) }}
          <div class="acts">
            <button type="button" class="btn" data-testid="models-clear-search" @click="clearSearch">{{ t('models.clearSearch') }}</button>
          </div>
        </div>
        <ModelRow
          v-for="row in rows"
          v-else
          :key="row.id"
          :row="row"
          @edit="emit('edit', $event)"
          @set-default="makeDefault"
          @remove="askRemove"
        />
      </div>

      <ConfirmDialog
        :open="removeRow !== null"
        :title="t('models.deleteTitle')"
        :message="t('models.deleteMessage')"
        :confirm-label="t('models.delete')"
        danger
        data-testid="models-delete-dialog"
        @cancel="removeRow = null"
        @confirm="confirmRemove"
      />

      <!-- A row an agent defaults to, or a setting pins by id, cannot go: the
           page names every owner instead of refusing in silence. -->
      <ForebrainModal :open="refusedFor.length > 0" size="sm" :title="t('models.deleteRefusedTitle')" @close="refusedFor = []">
        <p>{{ t('models.deleteRefusedMessage') }}</p>
        <div class="refused">
          <span v-for="agent in refusedFor" :key="agent" class="tag" data-testid="models-refused-agent">{{ agent }}</span>
        </div>
        <template #footer>
          <button type="button" class="btn btn-primary" data-testid="models-refused-ok" @click="refusedFor = []">
            {{ t('models.deleteRefusedOk') }}
          </button>
        </template>
      </ForebrainModal>
    </div>
  </div>
</template>

<script setup lang="ts">
/**
 * The install's models, one row each (plan 422). This is the page the model
 * menu's 「管理模型」 opens in the sidebar, and the right-hand half of the same
 * page in an editor tab.
 *
 * The list is the server's: `useServerList` asks for a page and the search box
 * is its `q`, so the box narrows what the server sends rather than filtering a
 * copy here. One page carries the install's models — the count beside the group
 * header is the server's total, and there is no pager to hide rows behind
 * (a models list is a handful of rows; paging belongs to the conversation
 * lists).
 */
import { computed, ref } from 'vue'
import { ArrowLeft, LogIn, PanelTop, Plus, RotateCw, Search, X } from 'lucide-vue-next'

import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import ForebrainModal from '@/components/common/ForebrainModal.vue'
import ModelRow from './ModelRow.vue'
import { useServerList } from '@/composables/useServerList'
import { forebrainApi, GatewayHttpError, getErrorMessage, type LlmModelPinRef, type LlmModelRow } from '@/lib/api'
import { refusedOwners } from '@/lib/modelPins'
import { t } from '@/locales'

import './settings.css'

const props = withDefaults(
  defineProps<{
    /** `panel` draws the page's own title bar (the sidebar replaced the
     *  conversation); `tab` is the editor tab's right-hand half, whose rail the
     *  workbench draws. */
    variant?: 'panel' | 'tab'
    /** Opens the page in an editor tab; the panel passes its transport, the tab
     *  itself has none to offer. */
    onOpenTab?: () => void
  }>(),
  { variant: 'panel', onOpenTab: undefined },
)

const emit = defineEmits<{
  back: []
  add: []
  /** 「订阅登录」: '' opens the accounts page, a subscription id its sign-in. */
  subscribe: [subscriptionId: string]
  edit: [row: LlmModelRow]
}>()

const { rows, total, q, loading, error, reload } = useServerList<LlmModelRow>(
  (query) => forebrainApi.llmModelsPage(query),
  // One page of a models list is the whole list: the page has no pager (the
  // prototype has none either), so asking for ten would hide rows silently.
  { pageSize: 200 },
)

const removeRow = ref<LlmModelRow | null>(null)
const refusedFor = ref<string[]>([])

const countText = computed(() =>
  q.value.trim() ? t('models.groupCountFiltered', { shown: rows.value.length, total: total.value }) : t('models.groupCount', { n: total.value }),
)

function refresh(): void {
  void reload()
}

function clearSearch(): void {
  q.value = ''
}

function openInTab(): void {
  void props.onOpenTab?.()
}

async function makeDefault(row: LlmModelRow): Promise<void> {
  if (row.isDefault) return
  try {
    await forebrainApi.setDefaultLlmModel(row.id)
    await reload()
  } catch (cause) {
    error.value = getErrorMessage(cause)
  }
}

function askRemove(row: LlmModelRow): void {
  // The row already names its owners, so this click answers at once instead of
  // asking 「删除这个模型？」 and refusing a moment later (owner 2026-12-01).
  // The 409 below stays: the server knows an owner the row's copy may not.
  const owners = refusedOwners(t, row.defaultFor, row.pinnedBy)
  if (owners.length) {
    refusedFor.value = owners
    return
  }
  removeRow.value = row
}

async function confirmRemove(): Promise<void> {
  const row = removeRow.value
  removeRow.value = null
  if (!row) return
  try {
    await forebrainApi.deleteLlmModel(row.id)
    await reload()
  } catch (cause) {
    if (cause instanceof GatewayHttpError && cause.status === 409) {
      const defaults = cause.payload?.defaultFor
      const pins = cause.payload?.pinnedBy
      refusedFor.value = refusedOwners(
        t,
        Array.isArray(defaults) ? defaults.map(String) : [],
        Array.isArray(pins) ? (pins as LlmModelPinRef[]) : [],
      )
      return
    }
    error.value = getErrorMessage(cause)
  }
}

// Opening asks for the list once: what the page showed last time is not what
// is stored now.
void reload()

defineExpose({ reload })
</script>

<style scoped>
.refused {
  display: flex;
  flex-wrap: wrap;
  gap: 4px;
  margin-top: 8px;
}
</style>