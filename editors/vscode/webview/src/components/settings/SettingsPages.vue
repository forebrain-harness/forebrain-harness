<template>
  <!-- The panel's settings, as pages (plan 422): the models list, the accounts
       behind it, one service's sign-in, and the form. The sidebar shows one at
       a time where the conversation was; the editor tab shows the same ones
       beside its rail. One machine, two frames. -->
  <div v-if="page === 'models' && formOpen" class="fhs">
    <ModelFormDrawer
      variant="settings-page"
      :open="true"
      :mode="formMode"
      :row="formRow"
      :providers="providers"
      :protocols="protocols"
      :custom-id="customId"
      :on-open-tab="onOpenTab"
      @close="closeForm"
      @saved="onFormSaved"
      @duplicate="gotoRow"
      @open-subscribe="openLogin"
      @changed="onFormChanged"
    />
  </div>
  <ProviderLoginPage
    v-else-if="loginFor !== null"
    :subscription-id="loginFor"
    :mode="loginMode"
    @back="loginFor = null"
    @saved="loginFor = null"
  />
  <AccountSettingsPage
    v-else-if="page === 'accounts'"
    :variant="variant"
    :on-open-tab="onOpenTab"
    @back="show('models')"
    @login="openLogin"
    @pick-models="continueLogin"
  />
  <MemoriesSettingsPage
    v-else-if="page === 'memory'"
    :project-id="projectId"
    :has-project-scope="hasProjectScope"
  />
  <SuggestionSettingsPage v-else-if="page === 'suggestions'" />
  <ModelsSettingsPage
    v-else
    :variant="variant"
    :on-open-tab="onOpenTab"
    @back="emit('back')"
    @add="openAdd"
    @edit="openEdit"
    @subscribe="openAccounts"
  />
</template>

<script setup lang="ts">
/**
 * The pages the panel's model management is made of, and the only place the
 * walk between them lives: list → form, list → accounts → one service's
 * sign-in. The sidebar and the editor tab both mount this, so neither can
 * drift from the other and neither keeps a second copy of the walk.
 */
import { defineAsyncComponent, ref } from 'vue'

import AccountSettingsPage from './AccountSettingsPage.vue'
import MemoriesSettingsPage from './MemoriesSettingsPage.vue'
import ModelsSettingsPage from './ModelsSettingsPage.vue'
import ProviderLoginPage from './ProviderLoginPage.vue'
import SuggestionSettingsPage from './SuggestionSettingsPage.vue'
import { forebrainApi, type LlmModelRow, type LlmProviderOption } from '@/lib/api'

// The form carries CodeMirror through its params editor: it loads when a person
// actually adds or edits a model, not with the conversation.
const ModelFormDrawer = defineAsyncComponent(() => import('@/components/models/ModelFormDrawer.vue'))

const props = withDefaults(
  defineProps<{
    /** `panel` is the sidebar (pages carry their own title bars); `tab` is the
     *  editor tab, whose rail the surface around this draws. */
    variant?: 'panel' | 'tab'
    /** Opens the page in an editor tab; the tab itself has none to offer. */
    onOpenTab?: () => void
    /** The page to open on: the tab was opened on one of them. */
    initialPage?: 'models' | 'accounts' | 'suggestions' | 'memory'
    /** The project whose memory the memories page manages; empty is no project. */
    projectId?: string
    /** Whether that project has a memory scope of its own. */
    hasProjectScope?: boolean
  }>(),
  { variant: 'panel', onOpenTab: undefined, initialPage: 'models', projectId: '', hasProjectScope: false },
)

const emit = defineEmits<{
  /** Back to the conversation: only the sidebar has one to go back to. */
  back: []
  /** The page on screen changed: the tab's rail marks the one it is showing. */
  page: [page: 'models' | 'accounts' | 'suggestions' | 'memory']
}>()

/** Which page is on screen; the form and a sign-in take over from it. */
const page = ref<'models' | 'accounts' | 'suggestions' | 'memory'>(props.initialPage)
const loginFor = ref<string | null>(null)
/** Why that sign-in page is open: signing in again (an icon on the row), or
 *  going on with the login the row already holds (the row itself). */
const loginMode = ref<'login' | 'continue'>('login')

/** The form, when it is open: which row, and whether the row is new. */
const formOpen = ref(false)
const formMode = ref<'add' | 'edit'>('add')
const formRow = ref<LlmModelRow | null>(null)

/** The registry the form is built from: the built-in services, the protocols,
 *  and the id the custom entry carries. Read when a form first opens; a
 *  failure only leaves the picker on 「自定义」. */
const providers = ref<LlmProviderOption[]>([])
const protocols = ref<{ apiPath: string; name: string }[]>([])
const customId = ref('custom')
let registryAsked = false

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

function closeForm(): void {
  formOpen.value = false
  formRow.value = null
}

/** 「订阅登录」: the accounts page, one row per service. */
function openAccounts(): void {
  loginFor.value = null
  show('accounts')
}

/** 「重新登录 / 换个账号」 on a row's own source card: that one service's sign-in,
 *  inside the page it was opened from. */
function openLogin(subscriptionId: string): void {
  loginMode.value = 'login'
  loginFor.value = subscriptionId
  show('accounts')
}

/** Clicking a row whose login works: the models that login unlocked, without
 *  asking the person to authorize anything again. */
function continueLogin(subscriptionId: string): void {
  loginMode.value = 'continue'
  loginFor.value = subscriptionId
  show('accounts')
}

/** One place that moves the page and tells the surface around it. */
function show(next: 'models' | 'accounts' | 'suggestions' | 'memory'): void {
  page.value = next
  emit('page', next)
}

/** A form was saved: the list behind it is remounted, so it rereads itself. */
function onFormSaved(): void {
  closeForm()
}

/** A sign-in changed under an open form: the row's own snapshot is re-pointed
 *  at the fresh one, so its source card flips in place. */
async function onFormChanged(): Promise<void> {
  const openId = formOpen.value ? formRow.value?.id : undefined
  if (!openId) return
  try {
    const answer = await forebrainApi.llmModelsPage({ page: 1, pageSize: 200 })
    formRow.value = answer.rows.find((row) => row.id === openId) ?? formRow.value
  } catch {
    // The card keeps what it had: the next open rereads it anyway.
  }
}

/** 「去编辑那一条」 on a duplicate refusal: the form opens on that row, wherever
 *  it sits in the list — the same page-size-independent lookup the web makes. */
async function gotoRow(id: string): Promise<void> {
  formOpen.value = false
  const all = await forebrainApi.llmModelsPage({ page: 1, pageSize: 1000 })
  const row = all.rows.find((entry) => entry.id === id)
  if (row) openEdit(row)
}

/** The rail's 「模型管理」: back to the list from wherever this is. */
function openModels(): void {
  loginFor.value = null
  closeForm()
  show('models')
}

/** The rail's 「下一步推荐」: the idle composer's suggestion row (plan 453). */
function openSuggestions(): void {
  loginFor.value = null
  closeForm()
  show('suggestions')
}

/** The rail's 「记忆管理」: the memory library (plan 588). */
function openMemories(): void {
  loginFor.value = null
  closeForm()
  show('memory')
}

defineExpose({ openModels, openSuggestions, openMemories })
</script>