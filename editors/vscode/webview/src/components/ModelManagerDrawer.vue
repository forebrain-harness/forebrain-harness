<template>
  <!-- The design's 560 is one record's form. This drawer is a five-column
       table: 652px of fixed columns plus an endpoint that needs ~216 to read a
       URL, and the table's own lay-out gives it whatever the container leaves
       (56px at 560 — one character per line). 900 is where the endpoint has
       room; the sheet's `max-width: 100%` keeps a narrower panel's drawer at the
       panel's own width. -->
  <ForebrainDrawer :open="open && !formOpen" :title="t('models.manage')" :width="900" @close="emit('close')">
    <div class="grid gap-3" data-testid="model-manager">
      <p v-if="error" class="rounded-lg border border-[var(--forebrain-danger)] px-4 py-3 text-sm text-[var(--forebrain-danger)]">{{ error }}</p>

      <ListToolbar>
        <template #left>
          <Input
            v-model="q"
            type="search"
            :placeholder="t('models.searchPlaceholder')"
            class="forebrain-field h-[34px] w-auto"
            style="max-width: 260px"
            data-testid="models-search"
          />
        </template>
        <template #actions>
          <Button
            type="button"
            class="forebrain-btn forebrain-btn-primary h-auto gap-1.5 text-xs"
            data-testid="models-add"
            @click="openAdd"
          >
            <Plus class="size-3.5" aria-hidden="true" />{{ t('models.add') }}
          </Button>
          <Button
            type="button"
            variant="ghost"
            class="forebrain-btn forebrain-btn--ghost h-auto gap-1.5 text-xs"
            data-testid="models-login"
            @click="openSubscribe('')"
          >
            <LogIn class="size-3.5" aria-hidden="true" />{{ t('models.subscribe') }}
          </Button>
          <Button
            type="button"
            variant="ghost"
            class="forebrain-btn forebrain-btn--ghost h-auto gap-1.5 text-xs"
            :disabled="loading"
            data-testid="models-refresh"
            @click="refresh"
          >
            <RotateCw class="size-3.5" aria-hidden="true" />{{ t('common.refresh') }}
          </Button>
        </template>
      </ListToolbar>

      <!-- The list has its own three states, and none of them holds the drawer
           shut: a request that hangs leaves 「加载中」 here, never a click that
           goes nowhere. -->
      <div v-if="loading && !rows.length" class="py-8 text-center text-sm text-[var(--forebrain-muted-text)]" data-testid="models-loading">
        {{ t('common.loading') }}
      </div>
      <ModelsTable
        v-else
        :rows="rows"
        @edit="openEdit"
        @remove="askRemove"
        @set-default="makeDefault"
      />

      <TablePager :total="total" :page="page" :page-size="pageSize" @update:page="page = $event" @update:page-size="pageSize = $event" />
    </div>
  </ForebrainDrawer>

  <!-- The form is the second drawer, not a panel inside the first: the list
       makes way for it and comes back when it closes. -->
  <ModelFormDrawer
    :open="open && formOpen"
    :mode="formMode"
    :row="formRow"
    :providers="providers"
    :protocols="protocols"
    :custom-id="customId"
    @close="formOpen = false"
    @saved="onSaved"
    @duplicate="gotoRow"
    @open-subscribe="(id: string) => openSubscribe(id)"
    @changed="onChanged"
  />

  <SubscriptionLoginModal
    :open="subscribeOpen"
    :initial-id="subscribeId"
    @close="subscribeOpen = false"
    @saved="onSubscribed"
    @changed="onChanged"
  />

  <ConfirmDialog
    :open="removeRow !== null"
    :title="t('models.deleteTitle')"
    :message="t('models.deleteMessage')"
    :confirm-label="t('models.delete')"
    danger
    @cancel="removeRow = null"
    @confirm="confirmRemove"
  />

  <!-- A row an agent defaults to, or one a setting pins by id, cannot go: the
       page names every owner instead of refusing in silence — the same words
       the web's models page uses. -->
  <ForebrainModal :open="refusedFor.length > 0" size="sm" :title="t('models.deleteRefusedTitle')" @close="refusedFor = []">
    <p class="text-[13px] text-[var(--forebrain-text-2)]">{{ t('models.deleteRefusedMessage') }}</p>
    <div class="mt-2 flex flex-wrap gap-1.5">
      <BadgeComponent v-for="agent in refusedFor" :key="agent" data-testid="models-refused-agent">{{ agent }}</BadgeComponent>
    </div>
    <template #footer>
      <Button type="button" class="forebrain-btn forebrain-btn-primary h-auto text-xs" data-testid="models-refused-ok" @click="refusedFor = []">
        {{ t('models.deleteRefusedOk') }}
      </Button>
    </template>
  </ForebrainModal>
</template>

<script setup lang="ts">
/**
 * The panel's own model management (plan 417): the install's models table, its
 * form and the subscription sign-in, in the conversation's own drawer.
 *
 * The web draws these three on a settings page the panel does not have — a
 * panel that sent its model menu to that page landed in the VS Code settings
 * editor, which has no models. Nothing here is a second implementation: the
 * table, the form and the sign-in modal are the web's own components, over the
 * panel's own RPC.
 *
 * The list holds its own state: a request that fails or hangs leaves its
 * section saying so, and never the drawer shut — opening is a local decision,
 * and only what is drawn afterwards waits on the network.
 */
import { defineAsyncComponent, ref, watch } from 'vue'
import { LogIn, Plus, RotateCw } from 'lucide-vue-next'
import { Button } from '@repo/shadcn-vue/components/ui/button'
import { Input } from '@repo/shadcn-vue/components/ui/input'

import BadgeComponent from '@/components/common/BadgeComponent.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import ForebrainDrawer from '@/components/common/ForebrainDrawer.vue'
import ForebrainModal from '@/components/common/ForebrainModal.vue'
import ListToolbar from '@/components/common/ListToolbar.vue'
import TablePager from '@/components/common/TablePager.vue'
import ModelsTable from '@/components/models/ModelsTable.vue'
import SubscriptionLoginModal from '@/components/models/SubscriptionLoginModal.vue'
import { useServerList } from '@/composables/useServerList'
import {
  forebrainApi,
  GatewayHttpError,
  getErrorMessage,
  type LlmModelPinRef,
  type LlmModelRow,
  type LlmProviderOption,
} from '@/lib/api'
import { refusedOwners } from '@/lib/modelPins'
import { useI18n } from '@/locales'

// The form carries CodeMirror through its params editor: it loads when a person
// actually adds or edits a model, not with the conversation.
const ModelFormDrawer = defineAsyncComponent(() => import('@/components/models/ModelFormDrawer.vue'))

const props = defineProps<{ open: boolean }>()
const emit = defineEmits<{ close: [] }>()

const { t } = useI18n()

const { rows, total, page, pageSize, q, loading, error, reload } = useServerList<LlmModelRow>(
  (query) => forebrainApi.llmModelsPage(query),
  { pageSize: 10 },
)

/** The registry the form is built from. Read once the drawer first opens, and a
 *  failure only leaves the picker on 「自定义」: a form that cannot name a
 *  built-in service still lets a person type one by hand. */
const providers = ref<LlmProviderOption[]>([])
const protocols = ref<{ apiPath: string; name: string }[]>([])
const customId = ref('custom')
let registryAsked = false

const formOpen = ref(false)
const formMode = ref<'add' | 'edit'>('add')
const formRow = ref<LlmModelRow | null>(null)

const subscribeOpen = ref(false)
const subscribeId = ref('')

const removeRow = ref<LlmModelRow | null>(null)
const refusedFor = ref<string[]>([])

async function loadRegistry(): Promise<void> {
  if (registryAsked) return
  registryAsked = true
  try {
    const listing = await forebrainApi.llmProviders()
    providers.value = listing.providers
    protocols.value = listing.protocols
    customId.value = listing.customId
  } catch {
    providers.value = []
  }
}

function refresh(): void {
  void reload()
}

function openAdd(): void {
  formMode.value = 'add'
  formRow.value = null
  formOpen.value = true
  void loadRegistry()
}

function openEdit(row: LlmModelRow): void {
  formMode.value = 'edit'
  formRow.value = row
  formOpen.value = true
  void loadRegistry()
}

function openSubscribe(id: string): void {
  subscribeId.value = id
  // The sign-in is a modal over the list, the way the web's page draws it: the
  // form (when it was the open drawer) steps aside rather than stacking.
  formOpen.value = false
  subscribeOpen.value = true
}

function onSaved(): void {
  formOpen.value = false
  void reload()
}

function onSubscribed(): void {
  subscribeOpen.value = false
  void reload()
}

/** A sign-in changed under an open form: the rows are reread, and the form's
 *  own snapshot is re-pointed at the fresh row so its source card flips in
 *  place instead of showing what was true when it opened. */
async function onChanged(): Promise<void> {
  const openId = formOpen.value ? formRow.value?.id : undefined
  await reload()
  if (openId) formRow.value = rows.value.find((row) => row.id === openId) ?? formRow.value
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
      // Both kinds of owner: the agents that default to the row, and the
      // settings that pin it by id (plan 345/347).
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

/** 「去编辑那一条」 on a duplicate refusal: whichever page the row sits on, the
 *  form opens on it — the same page-size-independent lookup the web makes. */
async function gotoRow(id: string): Promise<void> {
  formOpen.value = false
  try {
    const all = await forebrainApi.llmModelsPage({ page: 1, pageSize: 1000 })
    const index = all.rows.findIndex((row) => row.id === id)
    const row = all.rows[index]
    if (!row) {
      await reload()
      return
    }
    q.value = ''
    page.value = Math.floor(index / pageSize.value) + 1
    await reload()
    openEdit(rows.value.find((entry) => entry.id === id) ?? row)
  } catch (cause) {
    error.value = getErrorMessage(cause)
  }
}

// Opening asks for the first page, once per opening: the drawer is a surface a
// person comes back to, and what it showed last time is not what is stored now.
watch(
  () => props.open,
  (open) => {
    if (!open) return
    void reload()
    void loadRegistry()
  },
  { immediate: true },
)
</script>