<template>
  <component
    :is="shell"
    :open="isPage ? undefined : open"
    :title="shellTitle"
    :on-open-tab="onOpenTab"
    :inert="isPage && discardOpen ? true : undefined"
    @close="requestClose"
  >
    <!-- The page's fields live in a real `<form>`, so Enter in a text field
         saves the way the prototype's does; the drawer is a plain block and
         carries none of these attributes. -->
    <component
      :is="isPage ? 'form' : 'div'"
      ref="pageRef"
      :class="{ 'mf-page': isPage }"
      :novalidate="isPage ? '' : undefined"
      @submit.prevent="save"
      @input="onPageInput"
      @change="onPageChange"
    >
    <!-- A row a subscription wrote is not editable as a form: its endpoint,
         path and key come from the sign-in. The form says where they came
         from, how that sign-in stands, and the one thing that can be changed —
         the model's own capabilities. -->
    <template v-if="sourceRow">
      <div class="src" data-testid="models-source-card">
        <div class="src__head">
          <b>{{ t('models.sourceFrom') }}</b>
          <span>{{ sourceRow.sourceName || sourceRow.source }}<template v-if="sourceRow.sourcePlan"> {{ sourceRow.sourcePlan }}</template></span>
          <BadgeComponent v-if="stateLabel" :variant="stateVariant" data-testid="models-source-state">{{ stateLabel }}</BadgeComponent>
          <!-- The sign-in's actions are icons at the end of the head, the same as
               every other row's (owner 2026-12-01): grey at rest, red only under
               the pointer. The sign-out keeps its confirmation. -->
          <div class="src__acts">
            <RowAction
              :icon="sourceRow.loginBacked ? LogIn : RotateCw"
              :label="t('models.relogin')"
              data-testid="models-relogin"
              @click="emit('openSubscribe', sourceRow.source || '')"
            />
            <RowAction
              v-if="!sourceRow.loginBacked"
              :icon="KeyRound"
              :label="t('models.refreshKey')"
              :disabled="refreshing"
              data-testid="models-refresh-key"
              @click="refreshKey"
            />
            <RowAction
              v-if="sourceRow.sourceCanLogout"
              :icon="LogOut"
              :label="t('models.logout')"
              tone="danger"
              class="src-logout"
              data-testid="models-source-logout"
              @click="logoutOpen = true"
            />
          </div>
        </div>
        <!-- Who the row's sign-in is signed in as: the account's name alone,
             the plan in parentheses (no 「账号登录」, no dot). -->
        <div v-if="sourceRow.sourceAccount" class="src__acct" data-testid="models-source-account">
          <b>{{ sourceRow.sourceAccount.name }}</b>
          <span v-if="sourceAccountDetail">（{{ sourceAccountDetail }}）</span>
        </div>
      </div>

      <div class="rows">
        <div class="row"><div class="row__label"><b>{{ t('models.provider') }}</b></div><div><span class="row__ro">{{ sourceRow.providerName || sourceRow.provider }}</span></div></div>
        <div class="row"><div class="row__label"><b>{{ t('models.modelName') }}</b></div><div><span class="row__ro row__ro--mono">{{ sourceRow.model }}</span></div></div>
        <div class="row"><div class="row__label"><b>{{ t('models.baseUrl') }}</b></div><div><span class="row__ro row__ro--mono">{{ sourceRow.baseUrl }}</span></div></div>
        <div class="row"><div class="row__label"><b>{{ t('models.colPath') }}</b></div><div><span v-if="sourceRow.urlVerbatim" class="forebrain-path forebrain-path--na">{{ t('models.customProtocol') }}</span><span v-else class="forebrain-path">{{ sourceRow.apiPath }}</span></div></div>
        <div class="row">
          <div class="row__label"><b>{{ t('models.apiKey') }}</b></div>
          <div>
            <span v-if="sourceRow.apiKeySet" class="forebrain-keymask" data-testid="models-source-key">{{ bullets(sourceRow.apiKey) }}<b>{{ sourceRow.apiKeyLast4 }}</b></span>
            <span v-else class="row__ro row__ro--quiet">{{ t('models.accountLogin') }}</span>
            <span v-if="sourceRow.apiKeySet" class="row__note">{{ t('models.planKey') }}</span>
          </div>
        </div>
      </div>
      <div class="src__switch">
        <button type="button" data-testid="models-open-subscribe" @click="emit('openSubscribe', sourceRow.source || '')">
          {{ t('models.openSubscribe') }}
        </button>
      </div>
    </template>

    <!-- The panel's settings page (plan 438): the same fields, drawn as the
         editor's own settings page — 1:1 with
         plans/434-vscode-add-model-redesign-prototype.html. Every class is
         `mf-*` and the whole look lives in `modelFormPage.css`; the web drawer
         below is untouched. -->
    <template v-else-if="isPage">
      <div class="mf-field">
        <label class="mf-label" id="mf-provider-label">{{ t('models.provider') }}</label>
        <ProviderCombobox
          page
          v-model="draft.provider"
          :providers="providers"
          :custom-id="customId"
          :open="providerOpen"
          :invalid="Boolean(pageErrors.provider)"
          :described-by="pageErrors.provider ? 'mf-provider-error' : undefined"
          @update:open="providerOpen = $event"
          @update:model-value="onPageProvider"
        />
        <p v-if="pageErrors.provider" id="mf-provider-error" class="mf-error" role="alert">{{ pageErrors.provider }}</p>
      </div>

      <div class="mf-connection">
        <div class="mf-field">
          <label class="mf-label" for="mf-base-url">{{ t('models.baseUrl') }}</label>
          <EndpointInput
            page
            id="mf-base-url"
            v-model="draft.baseUrl"
            :endpoints="endpoints"
            :placeholder="'https://api.example.com/v1'"
            :invalid="Boolean(pageErrors.baseUrl)"
            :described-by="pageErrors.baseUrl ? 'mf-base-url-error' : undefined"
            @update:model-value="onPageBaseUrl"
            @pick="pickEndpoint"
          />
          <p v-if="pageErrors.baseUrl" id="mf-base-url-error" class="mf-error" role="alert">{{ pageErrors.baseUrl }}</p>
        </div>

        <div class="mf-field">
          <label class="mf-label" for="mf-protocol">{{ t('models.protocol') }}</label>
          <ProtocolPicker
            page
            id="mf-protocol"
            v-model="draft.apiPath"
            :verbatim="draft.verbatim"
            :allow-verbatim="isCustom"
            :stored-path="storedPath"
            :protocols="protocols"
            :disabled="protocolLocked"
            :invalid="Boolean(pageErrors.protocol)"
            :described-by="pageErrors.protocol ? 'mf-protocol-error' : undefined"
            @update:verbatim="draft.verbatim = $event; pageErrors.protocol = ''"
            @update:model-value="pageErrors.protocol = ''"
          />
          <p v-if="pageErrors.protocol" id="mf-protocol-error" class="mf-error" role="alert">{{ pageErrors.protocol }}</p>
        </div>
      </div>

      <div class="mf-field">
        <label class="mf-label" for="mf-api-key">{{ t('models.apiKey') }}</label>
        <div class="mf-secret">
          <input
            id="mf-api-key"
            v-model="draft.apiKey"
            :type="reveal ? 'text' : 'password'"
            class="mf-control mf-mono"
            autocomplete="off"
            spellcheck="false"
            :placeholder="t('models.pageApiKeyPlaceholder')"
            data-testid="models-api-key"
            @input="onAPIKeyInput"
            @blur="onAPIKeyBlur"
          />
          <button
            type="button"
            class="mf-eye"
            :aria-pressed="reveal"
            :aria-label="reveal ? t('models.pageKeyHide') : t('models.pageKeyShow')"
            :title="reveal ? t('models.pageKeyHide') : t('models.pageKeyShow')"
            @click="reveal = !reveal"
          >
            <svg viewBox="0 0 16 16" aria-hidden="true"><path d="M1.5 8s2.3-4 6.5-4 6.5 4 6.5 4-2.3 4-6.5 4S1.5 8 1.5 8Z" /><circle cx="8" cy="8" r="2" /></svg>
          </button>
        </div>
      </div>

      <div class="mf-field mf-field--model">
        <label class="mf-label" for="mf-model-name">{{ t('models.modelName') }}</label>
        <ModelNameInput
          page
          id="mf-model-name"
          v-model="draft.model"
          :options="providerModels"
          :selectable="modelSelectable"
          :loading="providerModelsLoading"
          :placeholder="providerModels.length ? t('models.pageModelNameExample', { id: providerModels[0] }) : t('models.pageModelNamePlaceholder')"
          :invalid="Boolean(pageErrors.model)"
          :described-by="pageErrors.model ? 'mf-model-error' : undefined"
          @update:model-value="onPageModelName"
        />
        <p v-if="pageErrors.model" id="mf-model-error" class="mf-error" role="alert">{{ pageErrors.model }}</p>
        <!-- The test connection belongs to the model name, not to the key
             (owner 2026-12-05): it is neither beside nor under the API Key
             field, it sits under this one, because the model name is what the
             test needs and what used to make the button answer with a refusal.
             It is still offered only once the gateway would accept it. -->
        <div v-if="canTest" class="mf-test-row">
          <button
            type="button"
            class="mfp-btn mfp-btn--secondary"
            :disabled="testing"
            data-testid="models-test"
            @click="test"
          >
            <span v-if="testing" class="mf-spin" aria-hidden="true" />
            {{ testing ? t('models.pageTesting') : t('models.test') }}
          </button>
          <p
            v-if="testState"
            class="mf-test-result"
            :class="testState === 'ok' ? 'mf-test-result--ok' : 'mf-test-result--error'"
            role="status"
            data-testid="models-test-result"
          >{{ pageTestText }}</p>
        </div>
      </div>

      <!-- Which provider's official data describes this model (owner
           2026-11-16): optional, never sent with a request, and it only decides
           which catalog entry the window, output limit and levels come from. -->
      <div v-if="isCustom" class="mf-field">
        <label class="mf-label" for="mf-catalog-provider">{{ t('models.catalogProvider') }}</label>
        <input
          id="mf-catalog-provider"
          v-model="draft.catalogProvider"
          class="mf-control mf-mono"
          autocomplete="off"
          spellcheck="false"
          data-testid="models-catalog-provider"
        />
        <p v-if="catalogMatched" class="mf-note mf-note--ok" data-testid="models-catalog-matched">{{ catalogMatched }}</p>
        <p v-else-if="catalogChecked" class="mf-note" data-testid="models-catalog-missing">{{ t('models.catalogNoMatch') }}</p>
      </div>

      <ModelCapsFields
        page
        :draft="draft.caps"
        :catalog="catalogCaps"
        :draft-efforts="draft.efforts"
        :source-efforts="sourceEfforts"
        :sendable-levels="sendableEfforts"
        :efforts-known="effortsKnown"
        :catalog-hit="catalogHit"
        :options="effortOptions"
        :efforts-loading="effortsLoading"
        :params="draft.params"
        :subagent-allowed="draft.subagentAllowed"
        :params-error="pageErrors.params"
        @update:draft="setCaps"
        @update:draft-efforts="draft.efforts = $event"
        @update:default-effort="setDefaultEffort"
        @update:params="draft.params = $event"
        @update:subagent-allowed="draft.subagentAllowed = $event"
      />

      <!-- A `<form>` with no submit button never submits on Enter, and the
           foot's Save is outside the form: this is the one the text fields
           reach, and no pointer can. -->
      <button type="submit" class="mf-submit-proxy" tabindex="-1" aria-hidden="true" />
    </template>

    <template v-else>
      <div class="models-field">
        <span class="models-field__label">{{ t('models.provider') }}</span>
        <ProviderCombobox
          v-model="draft.provider"
          :providers="providers"
          :custom-id="customId"
          :open="providerOpen"
          @update:open="providerOpen = $event"
        />
      </div>

      <div class="models-field">
        <span class="models-field__label">{{ t('models.baseUrl') }}</span>
        <EndpointInput
          v-model="draft.baseUrl"
          :endpoints="endpoints.length > 1 ? endpoints : []"
          :placeholder="'https://api.example.com/v1'"
          @pick="pickEndpoint"
        />
      </div>

      <div class="models-field">
        <span class="models-field__label">{{ t('models.protocol') }}</span>
        <ProtocolPicker
          v-model="draft.apiPath"
          :verbatim="draft.verbatim"
          :allow-verbatim="isCustom"
          :stored-path="storedPath"
          :protocols="protocols"
          :disabled="protocolLocked"
          @update:verbatim="draft.verbatim = $event"
        />
        <RequestUrlLine v-if="!isPage" :base-url="draft.baseUrl" :api-path="draft.apiPath" :verbatim="draft.verbatim" />
      </div>

      <div class="models-field">
        <span class="models-field__label">{{ t('models.apiKey') }}</span>
        <div class="keyrow">
          <span class="keyrow__box">
            <input
              v-model="draft.apiKey"
              :type="reveal ? 'text' : 'password'"
              class="keyrow__input"
              :class="{ 'keyrow__input--plain': reveal }"
              autocomplete="off"
              spellcheck="false"
              :placeholder="t('models.apiKeyPlaceholder')"
              :aria-label="t('models.apiKey')"
              data-testid="models-api-key"
              @input="onAPIKeyInput"
              @blur="onAPIKeyBlur"
            />
            <button
              type="button"
              class="keyrow__eye"
              :aria-label="reveal ? t('models.apiKeyHide') : t('models.apiKeyShow')"
              :data-reveal="reveal ? 'on' : 'off'"
              @click="reveal = !reveal"
            >
              <Eye v-if="reveal" class="size-3.5" aria-hidden="true" />
              <EyeClosed v-else class="size-3.5" aria-hidden="true" />
            </button>
          </span>
          <Button
            type="button"
            variant="ghost"
            class="forebrain-btn forebrain-btn--ghost h-[32px] shrink-0 text-xs"
            :disabled="testing"
            data-testid="models-test"
            @click="test"
          >
            {{ t('models.test') }}
          </Button>
        </div>
        <span v-if="testState === 'ok'" class="models-field__ok" data-testid="models-test-ok">{{ t('models.testOk') }}</span>
        <span v-else-if="testState" class="models-field__bad" data-testid="models-test-failed">{{ t('models.testFailed') }}：{{ testState }}</span>
      </div>

      <div class="models-field">
        <span class="models-field__label">{{ t('models.modelName') }}</span>
        <ModelNameInput
          v-model="draft.model"
          :options="providerModels"
          :selectable="modelSelectable"
          :loading="providerModelsLoading"
          :placeholder="t('models.modelNamePlaceholder')"
        />
      </div>

      <!-- Which provider's official data describes this model (owner
           2026-11-16): optional, never sent with a request, and it only decides
           which catalog entry the window, output limit and levels come from. -->
      <div v-if="isCustom" class="models-field">
        <span class="models-field__label">{{ t('models.catalogProvider') }}</span>
        <Input
          v-model="draft.catalogProvider"
          class="forebrain-field h-[32px] font-mono text-[12px]"
          autocomplete="off"
          spellcheck="false"
          data-testid="models-catalog-provider"
        />
        <span v-if="catalogMatched" class="models-field__ok" data-testid="models-catalog-matched">{{ catalogMatched }}</span>
        <span v-else-if="catalogChecked" class="models-field__hint" data-testid="models-catalog-missing">{{ t('models.catalogNoMatch') }}</span>
      </div>

      <!-- May the agent pick this row for a subagent on its own (plan 283)? The
           switch sits on the label's line, not centred on the label-and-hint
           block, so it reads as that field's own control. -->
      <div class="models-field models-switch-row">
        <SwitchComponent
          :model-value="draft.subagentAllowed"
          data-testid="models-subagent-allowed"
          @update:model-value="draft.subagentAllowed = $event === true"
        />
        <div class="models-switch-row__text">
          <span class="models-switch-row__label">{{ t('models.subagentAllowed') }}</span>
        </div>
      </div>

      <ModelCapsFields
        :draft="draft.caps"
        :catalog="catalogCaps"
        :draft-efforts="draft.efforts"
        :source-efforts="sourceEfforts"
        :sendable-levels="sendableEfforts"
        :efforts-known="effortsKnown"
        :catalog-hit="catalogHit"
        :options="effortOptions"
        :efforts-loading="effortsLoading"
        :params="draft.params"
        @update:draft="setCaps"
        @update:draft-efforts="draft.efforts = $event"
        @update:default-effort="setDefaultEffort"
        @update:params="draft.params = $event"
      />
    </template>

    </component>

    <!-- A refusal belongs to the surface that raised it: the page banner sits
         under the drawer's scrim. -->
    <div v-if="duplicateId" ref="refusalRef" class="forebrain-err-block dup" role="alert" data-testid="models-duplicate">
      <CircleAlert class="size-3.5" aria-hidden="true" />
      <div>
        <b class="dup__title">{{ t('models.duplicate') }}</b>
        <span class="forebrain-err-s">{{ t('models.duplicateHint') }}</span>
        <span class="dup__sig">
          <ModelSignature
            :model="draft.model"
            :provider-name="providerName"
            :base-url="draft.baseUrl"
            :api-path="draft.verbatim ? '' : draft.apiPath"
            :url-verbatim="draft.verbatim"
          />
        </span>
        <button type="button" class="dup__link" data-testid="models-goto-duplicate" @click="emit('duplicate', duplicateId)">
          {{ t('models.gotoDuplicate') }}
        </button>
      </div>
    </div>
    <div v-else-if="saveError" ref="refusalRef" class="forebrain-err-block" role="alert" data-testid="models-save-error">
      <CircleAlert class="size-3.5" aria-hidden="true" />
      <div>
        <b class="dup__title">{{ t('models.saveFailed') }}</b>
        <span class="forebrain-err-s">{{ saveError }}</span>
      </div>
    </div>

    <template #footer>
      <template v-if="isPage">
        <button type="button" class="mfp-btn mfp-btn--secondary" data-testid="models-cancel" @click="requestClose">
          {{ t('common.cancel') }}
        </button>
        <button
          type="button"
          class="mfp-btn mfp-btn--primary"
          :disabled="pageSaveDisabled"
          data-testid="models-save"
          @click="save"
        >
          {{ saving ? t('models.pageSaving') : t('common.save') }}
        </button>
      </template>
      <template v-else>
        <Button type="button" variant="ghost" class="forebrain-btn forebrain-btn--ghost h-auto text-xs" data-testid="models-cancel" @click="emit('close')">
          {{ t('common.cancel') }}
        </Button>
        <Button
          type="button"
          class="forebrain-btn forebrain-btn-primary h-auto text-xs"
          :disabled="saving || saveBlocked"
          data-testid="models-save"
          @click="save"
        >
          {{ saving ? t('common.loading') : t('common.save') }}
        </Button>
      </template>
    </template>
  </component>

  <!-- Leaving a page with unsaved changes asks first: the prototype's own
       340px dialog, drawn outside the page so the body and the foot can go
       inert behind it. -->
  <div v-if="discardOpen" class="mf-dialog-backdrop" @keydown="onDialogKeydown">
    <div
      class="mf-dialog"
      role="alertdialog"
      aria-modal="true"
      aria-labelledby="mf-discard-title"
      aria-describedby="mf-discard-message"
    >
      <h2 id="mf-discard-title">{{ t('models.pageDiscardTitle') }}</h2>
      <p id="mf-discard-message">{{ t('models.pageDiscardMessage') }}</p>
      <div class="mf-dialog-actions">
        <button ref="keepRef" type="button" class="mfp-btn mfp-btn--secondary" @click="closeDiscard">
          {{ t('models.pageKeepEditing') }}
        </button>
        <button type="button" class="mfp-btn mfp-btn--primary" @click="discardChanges">
          {{ t('models.pageDiscard') }}
        </button>
      </div>
    </div>
  </div>

  <!-- The sign-out asks first: removing a login is irreversible, the row stays
       but cannot call until the person signs in again, and a credential file
       another client shares is named so its sign-out is never silent. -->
  <ConfirmDialog
    :open="logoutOpen"
    :title="t('models.logoutTitle')"
    :message="logoutMessage"
    :confirm-label="t('models.logoutConfirm')"
    danger
    @cancel="logoutOpen = false"
    @confirm="doLogout"
  />
</template>

<script setup lang="ts">
/**
 * Add or edit one model (plan 266). A model is the four identity fields — the
 * service, the model name, the endpoint and the API path — plus whatever its
 * sign-in or its key needs; the capability rows, flat among them, are
 * everything the catalog already answers.
 *
 * Three things this drawer refuses to guess at:
 *
 * - **The key.** The gateway hands a stored key back in plaintext (owner
 *   2026-11-07) so the eye can really show it, and a body that carries the same
 *   value sends nothing: an untouched key is the stored key, and a blank one is
 *   not the clear.
 * - **A duplicate.** Four identical fields are one row (the table's own rule), so
 *   the refusal names the row that has them and this drawer offers to open it.
 * - **What a subscription row may change.** Nothing but the capabilities: its
 *   endpoint, path and key belong to the sign-in, and the drawer shows them
 *   read-only rather than as fields that would be rejected.
 */
import { computed, nextTick, onUnmounted, reactive, ref, watch } from 'vue'
import { CircleAlert, Eye, EyeClosed, KeyRound, LogIn, LogOut, RotateCw } from 'lucide-vue-next'
import { Button } from '@repo/shadcn-vue/components/ui/button'
import { Input } from '@repo/shadcn-vue/components/ui/input'

import BadgeComponent from '@/components/common/BadgeComponent.vue'
import RowAction from '@/components/common/RowAction.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import EndpointInput from '@/components/models/EndpointInput.vue'
import ModelNameInput from '@/components/models/ModelNameInput.vue'
import ForebrainDrawer from '@/components/common/ForebrainDrawer.vue'
import ModelFormPage from '@/components/models/ModelFormPage.vue'
import ModelCapsFields from '@/components/models/ModelCapsFields.vue'
import SwitchComponent from '@/components/common/SwitchComponent.vue'
import ModelSignature from '@/components/models/ModelSignature.vue'
import ProtocolPicker from '@/components/models/ProtocolPicker.vue'
import ProviderCombobox from '@/components/models/ProviderCombobox.vue'
import RequestUrlLine from '@/components/models/RequestUrlLine.vue'
import {
  forebrainApi,
  GatewayHttpError,
  getErrorMessage,
  type LlmModelCaps,
  type LlmModelRow,
  type LlmProviderEndpoint,
  type LlmProviderOption,
} from '@/lib/api'
import { useI18n } from '@/locales'
import {
  accountDetail,
  stateWord as stateWordOf,
  stateVariant as subscriptionStateVariant,
} from '@/lib/subscriptionState'
import { formatTokenCount } from '@/lib/forebrainGatewayRuntime'
import { EFFORT_LEVELS, preselectedEffort } from '@/lib/effortLabel'
import './modelFormPage.css'

const props = withDefaults(
  defineProps<{
    open: boolean
    mode: 'add' | 'edit'
    /** The row being edited; null when adding. */
    row?: LlmModelRow | null
    providers: LlmProviderOption[]
    protocols: { apiPath: string; name: string }[]
    customId?: string
    /** The provider an add starts on (the composer's 「添加自定义模型」). */
    presetProvider?: string
    /** Which frame this form wears. The web draws it in a drawer; the panel's
     *  settings page draws the same form as a page (plan 422), with the page's
     *  title bar and its two buttons at the foot. One form either way: the
     *  fields, the validation, the test request and the catalog lookup are
     *  here, once. */
    variant?: 'drawer' | 'settings-page'
    /** Present when the page may widen itself into an editor tab. */
    onOpenTab?: () => void
  }>(),
  { row: null, customId: 'custom', presetProvider: '', variant: 'drawer', onOpenTab: undefined },
)

/** The page's own frame, or the drawer's: both take a title, a footer slot and
 *  a close. */
const isPage = computed(() => props.variant === 'settings-page')
const shell = computed(() => (isPage.value ? ModelFormPage : ForebrainDrawer))
const shellTitle = computed(() => (props.mode === 'edit' ? t('models.drawerEdit') : t('models.drawerAdd')))

const emit = defineEmits<{
  close: []
  saved: []
  /** The refusal named an existing row: the page opens it. */
  duplicate: [id: string]
  /** Sign in again to the subscription that wrote this row. */
  openSubscribe: [subscriptionId: string]
  /** The row's sign-in was signed out (or an external source answered): the
   *  page that owns the rows refreshes them, and the drawer stays open on
   *  whatever the fresh row says. */
  changed: []
}>()

const { t } = useI18n()

interface Draft {
  provider: string
  endpointIndex: number
  baseUrl: string
  apiPath: string
  verbatim: boolean
  model: string
  catalogProvider: string
  subagentAllowed: boolean
  apiKey: string
  params: string
  caps: LlmModelCaps
  efforts: string[]
}

const draft = reactive<Draft>(blankDraft())
const reveal = ref(false)
const providerOpen = ref(false)
/** The provider's own model ids, live: what the name field offers (plan 434).
 *  Empty means there was nothing to offer — no request yet, a refused key, an
 *  unreachable host, an empty answer or the custom entry. */
const providerModels = ref<string[]>([])
const providerModelsLoading = ref(false)
/** The identity the list in hand answers for, so the same question asked twice
 *  costs one request. */
const providerModelsKey = ref('')
/** Bumped by every request and by every change that invalidates the list, so an
 *  answer that arrives after the form moved on is dropped instead of shown. */
let providerModelsSeq = 0
/** The key field's debounce (owner 2026-12-02): a request goes out 200ms after
 *  the last keystroke, or at once when the field loses focus — whichever comes
 *  first. */
let apiKeyDebounce: ReturnType<typeof setTimeout> | null = null
const saving = ref(false)
const refreshing = ref(false)
const testing = ref(false)
const testState = ref('')
const saveError = ref('')
const duplicateId = ref('')
/** The catalog's own values: what an untouched control follows, and what the
 *  numbers' placeholders show. */
const catalogCaps = ref<LlmModelCaps>({})
const sourceEfforts = ref<string[]>([])
/** Every level the protocol can send, from the last capability answer; all
 *  seven until one arrives, so the boxes are never hidden behind a lookup. */
const sendableEfforts = ref<string[]>([...EFFORT_LEVELS])
const effortsKnown = ref(false)
const effortsLoading = ref(false)
/** The refusal block, scrolled into view when it lands: the drawer's body
 *  scrolls, and a refusal the reader has to hunt for is the same bug in another
 *  form. */
const refusalRef = ref<HTMLElement | null>(null)
watch(
  () => [duplicateId.value, saveError.value] as const,
  async ([duplicate, failure]) => {
    if (!duplicate && !failure) return
    await nextTick()
    refusalRef.value?.scrollIntoView({ block: 'nearest' })
  },
)

/** The key the row stores, so an untouched field sends nothing. */
const originalKey = ref('')
/** The path the row stores when adding from an existing identity. */
const storedPath = ref('')

function blankDraft(): Draft {
  return {
    provider: '', endpointIndex: 0, baseUrl: '', apiPath: '', verbatim: false, model: '',
    catalogProvider: '',
    // A new row starts closed: the agent picks only what the user opened
    // (owner 2026-11-10, plan 283).
    subagentAllowed: false, apiKey: '', params: '', caps: {}, efforts: [],
  }
}

const sourceRow = computed(() => (props.row && props.row.source ? props.row : null))

const isCustom = computed(() => draft.provider === props.customId)

const providerName = computed(
  () => props.providers.find((provider) => provider.id === draft.provider)?.name ?? draft.provider,
)

const endpoints = computed<LlmProviderEndpoint[]>(
  () => props.providers.find((provider) => provider.id === draft.provider)?.endpoints ?? [],
)

/** A real provider and a key are both needed before there is anything to ask:
 *  the custom entry has no list, and a signed-in row's models come from the
 *  sign-in. Both fields stay editable in any order — this is the question, not
 *  a rule about the form. */
const canListProviderModels = computed(
  () => !isCustom.value && !sourceRow.value && Boolean(draft.provider) && Boolean(draft.apiKey.trim()),
)

/** The arrow appears only once a non-empty list actually arrived (owner
 *  2026-12-03): a refused key or an empty answer leaves the plain input, with
 *  no arrow to open. */
const modelSelectable = computed(() => providerModels.value.length > 0)

/** 「自定义协议」 sends to the address as stored, so it asks for the list as a
 *  Chat Completions endpoint — the protocol whose {base}/models is the one a
 *  gateway exposes. */
function providerModelsAPIPath(): string {
  return draft.verbatim ? '/chat/completions' : draft.apiPath
}

/** Ask the provider which models this key may use, once per identity. Every
 *  trigger point funnels here and the guard decides: a missing provider or key
 *  sends nothing (owner 2026-12-02: 只有服务商和api key都有值才发起请求). */
async function loadProviderModels(): Promise<void> {
  if (!canListProviderModels.value) return
  const apiPath = providerModelsAPIPath()
  const key = [draft.provider, draft.baseUrl, apiPath, draft.apiKey.trim()].join('|')
  if (key === providerModelsKey.value) return
  const seq = ++providerModelsSeq
  providerModelsLoading.value = true
  providerModels.value = []
  try {
    const answer = await forebrainApi.listLlmProviderModels({
      provider: draft.provider,
      baseUrl: draft.baseUrl,
      apiPath,
      apiKey: draft.apiKey.trim(),
      urlVerbatim: draft.verbatim,
    })
    if (seq !== providerModelsSeq) return
    providerModelsKey.value = key
    providerModels.value = Array.isArray(answer.models) ? answer.models.filter((id) => Boolean(id)) : []
  } catch {
    // Silent (owner 2026-12-02): a refused key, an unreachable host and an
    // answer that is not a list all leave the plain input, saying nothing.
  } finally {
    if (seq === providerModelsSeq) providerModelsLoading.value = false
  }
}

/** A keystroke in the key field: ask 200ms after the typing stops. */
function onAPIKeyInput(): void {
  if (apiKeyDebounce) clearTimeout(apiKeyDebounce)
  apiKeyDebounce = setTimeout(() => void loadProviderModels(), 200)
}

/** The key field lost focus: ask now, once — a request already debounced is
 *  superseded, not repeated (its `seq` is dropped when the new one starts). */
function onAPIKeyBlur(): void {
  if (apiKeyDebounce) {
    clearTimeout(apiKeyDebounce)
    apiKeyDebounce = null
  }
  void loadProviderModels()
}

onUnmounted(() => {
  if (apiKeyDebounce) clearTimeout(apiKeyDebounce)
})


/** The catalog entry the last answer came from ('' when nothing matched). */
const catalogId = ref('')
/** The catalog names this model — its answer matched an entry, or the opened
 *  row carries the id it matched when saved. Its levels are the catalog's
 *  business alone: this form offers none of its own, whatever the row stored. */
const catalogHit = computed(() => catalogId.value !== '')
/** True once a lookup has answered for the current provider and model name. */
const catalogChecked = ref(false)
/** True once the lookup for the current identity has settled — answered, failed
 *  or timed out. Save waits for it: a new row always stores a thinking level
 *  (owner 2026-12-03), and the answer is what says whether this model has one
 *  at all. `catalogChecked` stays the narrower fact that the catalog knows this
 *  model; a failed lookup settles here without checking anything, because the
 *  checkboxes are the supported answer a model no source lists gets. */
const catalogSettled = ref(false)
/** Bumped by every lookup, so a superseded one cannot claim the form is settled
 *  while the current question is still open. */
let capsSeq = 0
/** True while the drawer is filling the draft from a stored row, so the
 *  provider watcher does not mistake that for a person picking a provider. */
let restoringDraft = false

/** The matched entry and its window, in the terminal's compact spelling. */
const catalogMatched = computed(() => {
  if (!catalogId.value) return ''
  return t('models.catalogMatched', {
    model: catalogId.value,
    window: formatTokenCount(catalogCaps.value.contextWindow),
  })
})

/** Every field this form would store, so the section can say how many changed. */
const capsWrite = computed<LlmModelCaps>(() => {
  const out: LlmModelCaps = {}
  const catalog = catalogCaps.value
  const caps = draft.caps
  for (const key of ['images', 'pdf', 'video', 'audio', 'reasoning'] as const) {
    if (caps[key] !== undefined && caps[key] !== catalog[key]) out[key] = caps[key]
  }
  // An update replaces the stored caps whole. A model the catalog knows keeps
  // the catalog's answer, so nothing about levels travels; the boxes answer
  // only for a model it does not know, and a ticked 「关闭」 is stored as the
  // off switch, never as a level.
  if (!catalogHit.value && !effortsKnown.value && draft.efforts.length) {
    out.efforts = draft.efforts.filter((level) => level !== 'none')
    if (draft.efforts.includes('none')) out.reasoningOff = true
  }
  if (caps.defaultEffort) out.defaultEffort = caps.defaultEffort
  if (caps.contextWindow !== undefined && caps.contextWindow !== catalog.contextWindow) out.contextWindow = caps.contextWindow
  if (caps.maxOutput !== undefined && caps.maxOutput !== catalog.maxOutput) out.maxOutput = caps.maxOutput
  return out
})

/** The dropdown's own options: the levels this model can be given. A model the
 *  catalog knows, or one a source lists levels for, offers that list as it
 *  stands — a hit that names no levels names none — whatever the row stored; a
 *  model nothing lists offers the levels ticked by hand, 「关闭」 among them once
 *  it is ticked (owner 2026-12-05). The row's stored declaration only seeds the
 *  boxes when the drawer opens; after that the boxes are the answer. Either
 *  way the list is trimmed to what the protocol can send. */
const effortOptions = computed<string[]>(() => {
  const named = catalogHit.value || effortsKnown.value ? [...sourceEfforts.value] : [...draft.efforts]
  return (EFFORT_LEVELS as readonly string[]).filter((level) => named.includes(level) && sendableEfforts.value.includes(level))
})

/** The level is a required field (owner 2026-12-03): a stored level this row no
 *  longer offers, or none at all, opens on the one rule every surface shares —
 *  and that is what the form saves. A model whose source answers with no level
 *  shows no field and keeps no level (the stored one is dropped, so it is not
 *  saved for a model that cannot take it). */
watch(
  effortOptions,
  (levels) => {
    const stored = String(draft.caps.defaultEffort ?? '')
    if (!levels.length) {
      if (stored) setDefaultEffort('')
      return
    }
    if (stored && levels.includes(stored)) return
    setDefaultEffort(preselectedEffort(catalogCaps.value.defaultEffort, levels))
  },
  { immediate: true },
)

const saveBlocked = computed(() => {
  if (sourceRow.value) return false
  if (!draft.provider) return true
  // A custom provider must say which protocol it speaks: an address alone is
  // not a client, and 「自定义协议」 is the fourth choice that says so.
  if (isCustom.value && !draft.verbatim && !draft.apiPath) return true
  if (isCustom.value && !draft.verbatim && !draft.apiPath.trim().startsWith('/')) return true
  if (!draft.model.trim()) return true
  // The catalog's answer decides the level field (owner 2026-12-03: a new row
  // always saves one): nothing is saved before it settles — answered, failed
  // or timed out. A failure falls back to the boxes, which is a supported path.
  return !catalogSettled.value
})

/* ------------------------------------------------------------ the page's own
   state (plan 438). Nothing below this line runs for `variant="drawer"`: every
   handler is gated on `isPage`, and the drawer draws none of these classes. */

/** The form element the page's fields live in — the first invalid control is
 *  looked up inside it, so a second mounted form cannot steal the focus. */
const pageRef = ref<HTMLElement | null>(null)
/** Something the person typed or picked that has not been saved. */
const pageDirty = ref(false)
/** One message per field the gateway would refuse; cleared as each is fixed. */
const pageErrors = reactive({ provider: '', model: '', baseUrl: '', protocol: '', params: '' })
/** 「放弃未保存的更改？」 is open. */
const discardOpen = ref(false)
const keepRef = ref<HTMLButtonElement | null>(null)
/** Where the keyboard was when the dialog opened, so it can go back. */
let discardReturn: HTMLElement | null = null
/** The address decides the protocol: a registered line speaks one protocol, so
 *  the control is greyed out while the address is one of the provider's lines
 *  and takes that line's protocol; any other address releases it and keeps
 *  what the row had (owner 2026-12-05). */
const registeredLine = computed(() => endpoints.value.find((endpoint) => endpoint.baseUrl === draft.baseUrl.trim()) ?? null)
const protocolLocked = computed(() => registeredLine.value !== null)
watch(
  () => [draft.provider, draft.baseUrl] as const,
  () => {
    if (restoringDraft) return
    const line = registeredLine.value
    if (!line) return
    draft.apiPath = line.apiPath
    draft.verbatim = false
  },
)

/** `llmBaseURLLooksHTTP`, mirrored: a scheme the client can call and a host. */
function isHTTPBaseURL(value: string): boolean {
  try {
    const url = new URL(value)
    return (url.protocol === 'http:' || url.protocol === 'https:') && Boolean(url.host)
  } catch {
    return false
  }
}

/** `ParseLLMRequestParamsJSON`, mirrored: an object, or `null`, which the
 *  backend accepts and returns nil for. The page must not be stricter. */
function isJSONObject(raw: string): boolean {
  try {
    const parsed: unknown = JSON.parse(raw)
    if (parsed === null) return true
    return typeof parsed === 'object' && !Array.isArray(parsed)
  } catch {
    return false
  }
}

/** Everything `handleLLMModelTest` / `llmModelFromWrite` / `ProbeLLMModel`
 *  refuse outright, judged once and used in both places that need it: the test
 *  button's visibility and the page's own validation. */
function pageProblems(): { provider: boolean; model: boolean; baseUrl: '' | 'empty' | 'invalid'; protocol: boolean; protocolPath: boolean; params: boolean } {
  const base = draft.baseUrl.trim()
  return {
    provider: !draft.provider,
    model: !draft.model.trim(),
    baseUrl: !base ? 'empty' : isHTTPBaseURL(base) ? '' : 'invalid',
    protocol: isCustom.value && !draft.verbatim && !draft.apiPath.trim(),
    protocolPath: isCustom.value && !draft.verbatim && Boolean(draft.apiPath.trim()) && !draft.apiPath.trim().startsWith('/'),
    params: Boolean(draft.params.trim()) && !isJSONObject(draft.params.trim()),
  }
}

function pageHasProblem(problems: ReturnType<typeof pageProblems>): boolean {
  return problems.provider || problems.model || problems.baseUrl !== '' || problems.protocol || problems.protocolPath || problems.params
}

/** The test connection is offered only once the request would be accepted. A
 *  subscription row has no test at all: its identity comes from the sign-in. */
const canTest = computed(() => !sourceRow.value && !pageHasProblem(pageProblems()))

/** The catalog lookup is in flight for a name that is already typed (plan
 *  437's required level). An empty form is not this: the prototype's Save is
 *  clickable there and answers with inline messages instead. */
const catalogPending = computed(
  () => !sourceRow.value && Boolean(draft.provider) && Boolean(draft.model.trim()) && !catalogSettled.value,
)

const pageSaveDisabled = computed(() => saving.value || catalogPending.value)

/** What the test row says: the outcome, and the reason the gateway gave. */
const pageTestText = computed(() => {
  if (testState.value === 'ok') return t('models.pageTestOk')
  const reason = testState.value
  return reason ? `${t('models.pageTestFailed')}（${reason}）` : t('models.pageTestFailed')
})

function markDirty(): void {
  if (isPage.value) pageDirty.value = true
}

/** Writes the messages, then finds the first control the messages belong to.
 *  The lookup waits a tick: `:invalid` only becomes `aria-invalid` once Vue
 *  has rendered it, and a synchronous query would always find nothing. */
async function pageValidate(): Promise<boolean> {
  const problems = pageProblems()
  pageErrors.provider = problems.provider ? t('models.pageProviderRequired') : ''
  pageErrors.model = problems.model ? t('models.pageModelRequired') : ''
  pageErrors.baseUrl =
    problems.baseUrl === 'empty'
      ? t('models.pageBaseUrlRequired')
      : problems.baseUrl === 'invalid'
        ? t('models.pageBaseUrlInvalid')
        : ''
  pageErrors.protocol = problems.protocol
    ? t('models.pageProtocolRequired')
    : problems.protocolPath
      ? t('models.pageProtocolPath')
      : ''
  pageErrors.params = problems.params ? t('models.pageParamsInvalid') : ''
  if (!pageHasProblem(problems)) return true
  await nextTick()
  const first = pageRef.value?.querySelector<HTMLElement>('[aria-invalid="true"]')
  first?.focus()
  first?.scrollIntoView({ block: 'nearest' })
  return false
}

/** Leaving with unsaved changes asks first; anything else just leaves. */
function requestClose(): void {
  if (isPage.value && pageDirty.value) {
    discardReturn = document.activeElement as HTMLElement | null
    discardOpen.value = true
    void nextTick(() => keepRef.value?.focus())
    return
  }
  emit('close')
}

function closeDiscard(): void {
  discardOpen.value = false
  discardReturn?.focus()
  discardReturn = null
}

function discardChanges(): void {
  discardOpen.value = false
  discardReturn = null
  emit('close')
}

/** The dialog keeps the keyboard: Escape goes back to editing, Tab moves
 *  between its two buttons and nowhere else. */
function onDialogKeydown(event: KeyboardEvent): void {
  if (event.key === 'Escape') {
    event.preventDefault()
    closeDiscard()
    return
  }
  if (event.key !== 'Tab') return
  event.preventDefault()
  const buttons = [...(event.currentTarget as HTMLElement).querySelectorAll<HTMLButtonElement>('.mf-dialog button')]
  const current = buttons.indexOf(document.activeElement as HTMLButtonElement)
  buttons[(current + 1) % buttons.length]?.focus()
}

/** The provider search box is a control, but not a field the form stores:
 *  typing in it must not make the page dirty. */
function isSearchBox(target: EventTarget | null): boolean {
  return target instanceof HTMLElement && Boolean(target.closest('.mf-search'))
}

function onPageInput(event: Event): void {
  if (!isPage.value || isSearchBox(event.target)) return
  markDirty()
  const field = (event.target as HTMLElement).getAttribute('data-testid')
  if (field === 'models-base-url') pageErrors.baseUrl = ''
  else if (field === 'models-model-name') pageErrors.model = ''
  else if (field === 'models-params') pageErrors.params = ''
}

function onPageChange(event: Event): void {
  if (!isPage.value || isSearchBox(event.target)) return
  markDirty()
  if ((event.target as HTMLElement).getAttribute('data-testid') === 'models-protocol-select') {
    pageErrors.protocol = ''
  }
}

function onPageProvider(): void {
  pageErrors.provider = ''
  markDirty()
}

function onPageBaseUrl(): void {
  pageErrors.baseUrl = ''
  markDirty()
}

function onPageModelName(): void {
  pageErrors.model = ''
  markDirty()
}

// The sign-in's own words and colour come from the one shared judgement
// (plan 422), so this card, the table and the plugin's page cannot drift.
const stateVariant = computed(() => subscriptionStateVariant(sourceRow.value?.sourceState ?? ''))

const stateLabel = computed(() => stateWordOf(t, sourceRow.value?.sourceState ?? ''))

const sourceAccountDetail = computed(() =>
  sourceRow.value?.sourceAccount ? accountDetail(t, sourceRow.value.sourceAccount) : '',
)

/** The sign-out's confirmation is open. */
const logoutOpen = ref(false)

/** The sign-out confirmation's message: what is removed, and — when the
 *  credential file is another client's own — which client signs out with it. */
const logoutMessage = computed(() => {
  const shared = sourceRow.value?.sourceAccount?.sharedPath
  const text = t('models.logoutMessage')
  return shared ? text + t('models.logoutShared', { path: shared }) : text
})

/** The confirmed sign-out: the row stays, the page that owns it hears about
 *  it (so the table and this card's badge refresh), and an external source
 *  answering 409 is told as it is rather than as a failure. */
async function doLogout(): Promise<void> {
  const source = sourceRow.value?.source
  if (!source) return
  logoutOpen.value = false
  try {
    await forebrainApi.logoutSubscription(source)
  } catch (cause) {
    if (cause instanceof GatewayHttpError && cause.payload?.externalLogin) {
      emit('changed')
      return
    }
    saveError.value = getErrorMessage(cause) || t('models.logoutFailed')
    return
  }
  emit('changed')
}

/** The bullets a stored key is shown with: one per character it hides, held
 *  between four and twelve so a long key never widens the column. */
function bullets(key: string | undefined): string {
  const length = String(key ?? '').length || 32
  return '•'.repeat(Math.min(12, Math.max(4, length - 4)))
}

function setCaps(next: LlmModelCaps): void {
  draft.caps = next
}

function setDefaultEffort(level: string): void {
  draft.caps = { ...draft.caps, defaultEffort: level }
}

/** Picking an endpoint writes the address and the protocol it serves. */
function pickEndpoint(endpoint: LlmProviderEndpoint): void {
  draft.baseUrl = endpoint.baseUrl
  draft.apiPath = endpoint.apiPath
  draft.verbatim = false
  const index = endpoints.value.findIndex((item) => item.baseUrl === endpoint.baseUrl)
  draft.endpointIndex = Math.max(0, index)
  markDirty()
}

/**
 * Picking a provider starts the row from that provider's first endpoint. A
 * service with no endpoints is 「自定义」, whose address is whatever is typed.
 */
function resetForProvider(): void {
  storedPath.value = ''
  const first = endpoints.value[0]
  draft.endpointIndex = 0
  if (first) {
    draft.baseUrl = first.baseUrl
    draft.apiPath = first.apiPath
  } else {
    draft.baseUrl = ''
    draft.apiPath = ''
  }
  draft.verbatim = false
  draft.caps = { ...catalogCaps.value }
  draft.efforts = []
  // Only a custom row names the provider its data lives under (owner
  // 2026-11-16): another provider's row is described by its own pair.
  if (!isCustom.value) draft.catalogProvider = ''
}

watch(
  () => draft.provider,
  () => {
    // Opening the drawer on a stored row writes its provider too, and that is
    // not a person picking one: the row's own endpoint is already in the draft,
    // so re-deriving it from the provider's first endpoint would empty a custom
    // row's address and disable Save.
    if (restoringDraft) return
    resetForProvider()
    // The provider's first line just wrote the address and the protocol, so a
    // message about either is no longer true. Only messages that stopped being
    // true are cleared here; a service with no lines leaves both standing.
    if (isPage.value) {
      const problems = pageProblems()
      if (!problems.baseUrl) pageErrors.baseUrl = ''
      if (!problems.protocol) pageErrors.protocol = ''
    }
    void loadCaps()
  },
)

// The list in hand answers for one identity: a provider, an address or a
// protocol the form no longer names invalidates it. The key field is not in
// here — its changes are the debounce's own trigger (plan 434 Step 6).
//
// Declared after the watcher above on purpose: Vue runs these in declaration
// order, and the endpoint reset above writes the base URL the request must name.
// Invalidate first, then ask (the second watcher below), so a request is never
// thrown away by the invalidation that belongs to the same change.
watch(
  () => [draft.provider, draft.baseUrl, draft.apiPath] as const,
  () => {
    providerModelsSeq++
    providerModels.value = []
    providerModelsKey.value = ''
  },
)

// Picking a provider asks at once (owner 2026-12-02): the person who typed the
// key first gets the list the moment the provider names an endpoint. With no key
// the guard above sends nothing, and the key side asks when it is filled in.
watch(() => draft.provider, () => {
  if (apiKeyDebounce) {
    clearTimeout(apiKeyDebounce)
    apiKeyDebounce = null
  }
  void loadProviderModels()
})

/**
 * What this model can do by default, and which levels a source lists for it.
 * One request per settled identity: the answer decides whether the form shows
 * the level dropdown or the checkboxes, and it fills the numbers' placeholders.
 *
 * The timer is declared here, above the watcher that calls `loadCaps`: the
 * row watcher runs immediately, so a declaration further down would still be in
 * its temporal dead zone when the first call reads it.
 */
let capsTimer: ReturnType<typeof setTimeout> | null = null

// The endpoint chips write the address; a chip clicked back to where it was
// must not undo an edit the person made after it.
watch(
  () => [draft.provider, draft.model, draft.baseUrl, draft.catalogProvider, draft.apiPath] as const,
  () => {
    void loadCaps()
  },
)

// The protocol decides which levels can be sent (so does the provider name:
// anthropic, minimax), so the last answer no longer holds once either changes.
// A reset here — not inside loadCaps, which every keystroke calls — keeps the
// Messages boxes from flickering between seven and six while typing.
watch(
  () => [draft.provider, draft.apiPath] as const,
  () => {
    sendableEfforts.value = [...EFFORT_LEVELS]
  },
)

// A level the protocol cannot send is not this model's answer: a tick that
// stopped being sendable when the protocol changed goes with the protocol.
watch(sendableEfforts, (sendable) => {
  if (draft.efforts.some((level) => !sendable.includes(level))) {
    draft.efforts = draft.efforts.filter((level) => sendable.includes(level))
  }
})

/** The drawer is opened on another row: start from that row's values. */
watch(
  () => [props.open, props.row?.id, props.mode] as const,
  () => {
    if (!props.open) return
    restoringDraft = true
    testState.value = ''
    saveError.value = ''
    duplicateId.value = ''
    reveal.value = false
    providerOpen.value = false
    // A row that is opened, or another row, starts clean: nothing typed yet,
    // nothing to confirm.
    pageDirty.value = false
    discardOpen.value = false
    discardReturn = null
    Object.assign(pageErrors, { provider: '', model: '', baseUrl: '', protocol: '', params: '' })
    const row = props.row
    if (props.mode === 'edit' && row) {
      originalKey.value = row.apiKey ?? ''
      storedPath.value = row.apiPath
      Object.assign(draft, {
        provider: row.provider,
        endpointIndex: Math.max(
          0,
          endpoints.value.findIndex((endpoint) => endpoint.baseUrl === row.baseUrl && endpoint.apiPath === row.apiPath),
        ),
        baseUrl: row.baseUrl,
        apiPath: row.apiPath,
        verbatim: row.urlVerbatim,
        model: row.model,
        catalogProvider: row.catalogProvider ?? '',
        subagentAllowed: row.subagentAllowed,
        apiKey: row.apiKey ?? '',
        params: row.params ?? '',
        caps: { ...row.catalogCaps, ...row.caps },
        // 「关闭」 is stored as the off switch, never as a level (the gateway
        // refuses none inside efforts), so the stored switch ticks the first
        // box.
        efforts: [...(row.caps.reasoningOff ? ['none'] : []), ...(row.caps.efforts ?? [])],
      } satisfies Partial<Draft>)
      catalogCaps.value = { ...row.catalogCaps }
      catalogId.value = row.catalogId ?? ''
      catalogChecked.value = true
      sourceEfforts.value = [...(row.catalogCaps.efforts ?? [])]
      effortsKnown.value = row.effortsKnown
      void loadCaps()
      // A stored row whose address is one of its provider's registered lines
      // speaks that line's protocol, whatever the row stored: the draft is
      // corrected once the restore has ended, and nothing is marked dirty —
      // the correction lands with the next save.
      void settleRestore().then(() => {
        const line = registeredLine.value
        if (line) {
          draft.apiPath = line.apiPath
          draft.verbatim = false
        }
      })
      return
    }
    originalKey.value = ''
    Object.assign(draft, blankDraft())
    // A new row opens on the page dropdown's own first entry: with no provider
    // chosen there is no line to derive the protocol from, so the select shows
    // what the draft holds. Picking 自定义 empties it again (resetForProvider).
    draft.apiPath = props.protocols[0]?.apiPath ?? ''
    // An add opened from the composer starts on the provider it named: the
    // drawer is one form, and 「添加自定义模型」 is that form already on 自定义.
    if (props.presetProvider) {
      draft.provider = props.presetProvider
      resetForProvider()
    }
    catalogCaps.value = {}
    catalogId.value = ''
    catalogChecked.value = false
    sourceEfforts.value = []
    effortsKnown.value = false
    void settleRestore()
  },
  { immediate: true },
)

/**
 * Marks the draft as restored, one tick after the assignment above: the
 * provider watcher checks the flag to tell "the drawer filled this in" from
 * "the person picked a provider".
 */
async function settleRestore(): Promise<void> {
  await nextTick()
  restoringDraft = false
}

/** How long the capability lookup may take before the form treats it as failed.
 *  Save waits for that answer, and the API client's own timeout is ten minutes:
 *  a hung request must not hold the button grey that long (owner 2026-12-03). */
const CATALOG_TIMEOUT_MS = 8000

/** `work`, or a rejection once `ms` is up — whichever comes first. The timer is
 *  cleared either way, so an answer that beats it leaves nothing pending. */
async function withinTimeout<T>(work: Promise<T>, ms: number): Promise<T> {
  let timer: ReturnType<typeof setTimeout> | undefined
  const expiry = new Promise<never>((_, reject) => {
    timer = setTimeout(() => reject(new Error('the catalog did not answer in time')), ms)
  })
  try {
    return await Promise.race([work, expiry])
  } finally {
    if (timer) clearTimeout(timer)
  }
}

async function loadCaps(): Promise<void> {
  if (capsTimer) clearTimeout(capsTimer)
  const provider = draft.provider
  const model = draft.model.trim()
  const catalogProvider = draft.catalogProvider.trim()
  if (!provider || !model) {
    effortsLoading.value = false
    catalogChecked.value = false
    return
  }
  // Another provider, name or endpoint is another question: its own answer has
  // not arrived, so nothing is saved against the previous one.
  const seq = ++capsSeq
  catalogSettled.value = false
  effortsLoading.value = true
  capsTimer = setTimeout(() => {
    capsTimer = null
    void (async () => {
      try {
        const apiPath = draft.apiPath
        const answer = await withinTimeout(
          forebrainApi.llmModelCatalogCaps({
            provider,
            model,
            catalogProvider,
            baseUrl: draft.baseUrl,
            // The protocol decides which levels can be sent, so the answer is
            // about this endpoint's own shape (plan 311).
            apiPath,
            id: props.mode === 'edit' ? props.row?.id : undefined,
          }),
          CATALOG_TIMEOUT_MS,
        )
        // The answer is for one identity: a later keystroke owns the next one,
        // and an answer for another provider, name or protocol would overwrite it.
        if (draft.provider !== provider || draft.model.trim() !== model) return
        if (draft.catalogProvider.trim() !== catalogProvider) return
        if (draft.apiPath !== apiPath) return
        const { effortsKnown: known, effortsSource: _source, catalogId: matched, sendableEfforts: sendable, ...caps } = answer
        catalogCaps.value = caps
        catalogId.value = String(matched ?? '')
        catalogChecked.value = true
        sourceEfforts.value = [...(caps.efforts ?? [])]
        effortsKnown.value = known
        // Three states: an answer that predates the field changes nothing
        // (seven stands), null is a protocol without an effort parameter, and
        // an array is copied.
        if (sendable !== undefined) sendableEfforts.value = sendable === null ? [] : [...sendable]
      } catch {
        // The lookup is a convenience: without it the checkboxes are offered,
        // which is the same answer a model no source lists gets. The last
        // answer's levels go with it — they belong to another model, and the
        // boxes read the draft's own answer now.
        sourceEfforts.value = []
        effortsKnown.value = false
        sendableEfforts.value = [...EFFORT_LEVELS]
      } finally {
        // Settled once the last question asked has ended: answered, dropped by
        // the guards above (nothing else is coming for that identity), failed or
        // timed out. A newer request owns the flag until it ends itself.
        if (seq === capsSeq) {
          effortsLoading.value = false
          catalogSettled.value = true
        }
      }
    })()
  }, 400)
}

/** The capability body one save sends: only what differs from the catalog. */
function capsBody(): LlmModelCaps {
  return capsWrite.value
}

async function save(): Promise<void> {
  if (saving.value) return
  // The page answers a bad form with its own inline messages, and holds Save
  // while the catalog lookup that decides the level is still in flight. The
  // drawer keeps its own rule; a subscription row only changes capabilities,
  // so neither applies to it.
  if (isPage.value && !sourceRow.value) {
    if (!(await pageValidate()) || catalogPending.value) return
  } else if (saveBlocked.value) {
    return
  }
  saving.value = true
  saveError.value = ''
  duplicateId.value = ''
  try {
    if (sourceRow.value) {
      // A subscription row keeps its identity: only the capabilities travel.
      await forebrainApi.updateLlmModel(sourceRow.value.id, {
        caps: capsBody(),
        params: draft.params.trim(),
        subagentAllowed: draft.subagentAllowed,
      })
      emit('saved')
      return
    }
    const body = {
      provider: draft.provider,
      model: draft.model.trim(),
      baseUrl: draft.baseUrl.trim(),
      apiPath: draft.verbatim ? '/chat/completions' : draft.apiPath.trim(),
      urlVerbatim: draft.verbatim,
      params: draft.params.trim(),
      caps: capsBody(),
      subagentAllowed: draft.subagentAllowed,
      // Only a custom row names the provider its official data lives under;
      // "" is an answer (match the model name alone), not "leave it alone".
      ...(isCustom.value ? { catalogProvider: draft.catalogProvider.trim() } : {}),
      // An untouched key is the stored key: sending it back would be a write of
      // a value the person did not choose, and a blank one is not the clear.
      ...(draft.apiKey && draft.apiKey !== originalKey.value ? { apiKey: draft.apiKey } : {}),
    }
    if (props.mode === 'edit' && props.row) await forebrainApi.updateLlmModel(props.row.id, body)
    else await forebrainApi.createLlmModel(body)
    emit('saved')
  } catch (cause) {
    if (cause instanceof GatewayHttpError && cause.status === 409) {
      const existing = String(cause.payload?.existingId ?? '')
      if (existing) {
        duplicateId.value = existing
        return
      }
    }
    saveError.value = getErrorMessage(cause)
  } finally {
    saving.value = false
  }
}

async function test(): Promise<void> {
  if (testing.value) return
  testing.value = true
  testState.value = ''
  try {
    const answer = await forebrainApi.testLlmModel({
      ...(props.mode === 'edit' && props.row ? { id: props.row.id } : {}),
      provider: draft.provider,
      model: draft.model.trim(),
      baseUrl: draft.baseUrl.trim(),
      apiPath: draft.verbatim ? '/chat/completions' : draft.apiPath.trim(),
      urlVerbatim: draft.verbatim,
      ...(draft.apiKey && draft.apiKey !== originalKey.value ? { apiKey: draft.apiKey } : {}),
    })
    testState.value = answer.ok ? 'ok' : String(answer.error ?? t('models.testFailed'))
  } catch (cause) {
    testState.value = getErrorMessage(cause)
  } finally {
    testing.value = false
  }
}

async function refreshKey(): Promise<void> {
  const row = sourceRow.value
  if (!row || refreshing.value) return
  refreshing.value = true
  saveError.value = ''
  try {
    await forebrainApi.refreshLlmModelKey(row.id)
    emit('saved')
  } catch (cause) {
    saveError.value = getErrorMessage(cause)
  } finally {
    refreshing.value = false
  }
}
</script>

<style scoped>
/* The panel draws this form as a settings page (plan 422, redrawn by plan
   438): its fields are `mf-*` and their whole look lives in
   `modelFormPage.css`. What is left here is the subscription card, which the
   page still shows with the web's own styles. */
.mf-page .src {
  padding: 9px 12px 11px;
  border-bottom: 1px solid var(--vscode-panel-border, #2a2a2a);
}
.models-field {
  display: grid;
  gap: 6px;
  margin-top: 14px;
}
.models-field:first-child {
  margin-top: 4px;
}
.models-field__label {
  font-size: 12px;
  font-weight: 500;
  color: var(--forebrain-text-2);
}
.models-field__hint {
  font-size: 12px;
  line-height: 1.5;
  color: var(--forebrain-muted-text);
}
.models-field__ok {
  font-size: 12px;
  color: var(--forebrain-success);
}
.models-field__bad {
  font-size: 12px;
  color: var(--forebrain-danger);
  word-break: break-word;
}
.models-chips {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}
.models-chip {
  height: 26px;
  padding: 0 10px;
  border: 1px solid var(--forebrain-divider-strong);
  border-radius: 999px;
  background: var(--forebrain-surface);
  font-size: 12px;
  color: var(--forebrain-text-2);
}
.models-chip--on {
  border-color: var(--forebrain-brand-border);
  background: var(--forebrain-brand-soft);
  color: var(--forebrain-brand-1);
}
.models-sugg {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px;
  font-size: 12px;
  color: var(--forebrain-muted-text);
}
.models-sugg__item {
  height: 22px;
  padding: 0 8px;
  border: 0;
  border-radius: 5px;
  background: var(--forebrain-button-alt-bg);
  font-family: var(--forebrain-mono-font);
  font-size: 11.5px;
  color: var(--forebrain-text);
}
.models-sugg__item:hover {
  background: var(--forebrain-button-alt-hover-bg);
}
/* The key field and its button share one line: the box flexes, the button does
   not, so the row is as wide as the drawer at any width. */
.keyrow {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
}
.keyrow__box {
  position: relative;
  display: block;
  flex: 1;
  min-width: 0;
}
.keyrow__input {
  width: 100%;
  height: 32px;
  padding: 0 34px 0 10px;
  border: 1px solid var(--forebrain-divider-strong);
  border-radius: 6px;
  background: var(--forebrain-input-bg);
  font-family: var(--forebrain-mono-font);
  font-size: 12px;
  color: var(--forebrain-text);
  outline: none;
}
.keyrow__input--plain {
  font-size: 11.5px;
}
.keyrow__input:focus {
  border-color: var(--forebrain-brand-1);
  box-shadow: 0 0 0 3px var(--forebrain-brand-soft);
}
.keyrow__eye {
  position: absolute;
  top: 1px;
  right: 1px;
  width: 30px;
  height: 30px;
  display: grid;
  place-items: center;
  border: 0;
  border-radius: 5px;
  background: transparent;
  color: var(--forebrain-muted-text);
}
.keyrow__eye:hover {
  background: var(--forebrain-button-alt-bg);
  color: var(--forebrain-text);
}
/* The read-only facts of a subscription row, and the card above them. */
/* The authorization switch: control and its label on one line, the hint under
   the label (plan 283's prototype .row.sw-first). */
.models-switch-row {
  display: flex;
  align-items: flex-start;
  gap: 8px;
}

.models-switch-row__text {
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.models-switch-row__label {
  font-size: 13px;
  color: var(--forebrain-text);
  line-height: 18px;
}

.rows {
  margin-top: 10px;
}
.row {
  display: grid;
  grid-template-columns: 96px minmax(0, 1fr);
  align-items: center;
  gap: 10px;
  padding: 8px 0;
  border-top: 1px solid var(--forebrain-divider);
}
.row__label b {
  font-size: 12.5px;
  font-weight: 400;
  color: var(--forebrain-text-2);
}
.row__ro {
  font-size: 13px;
  color: var(--forebrain-text);
  word-break: break-all;
}
.row__ro--mono {
  font-family: var(--forebrain-mono-font);
  font-size: 12.5px;
}
.row__ro--quiet {
  color: var(--forebrain-muted-text);
}
.row__note {
  margin-left: 8px;
  font-size: 12px;
  color: var(--forebrain-muted-text);
}
.src {
  display: grid;
  gap: 10px;
  margin-top: 4px;
  padding: 12px 14px;
  border: 1px solid var(--forebrain-divider);
  border-radius: 10px;
  background: var(--forebrain-bg-alt);
}
.src__head {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 13px;
}
.src__head .src__acts {
  margin-left: auto;
  flex-wrap: nowrap;
  gap: 2px;
}
.src__head b {
  font-weight: 600;
}
.src p {
  margin: 0;
  font-size: 12px;
  line-height: 1.5;
  color: var(--forebrain-muted-text);
}
.src__acct {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  font-size: 12.5px;
}
.src__acct b {
  font-weight: 600;
  font-size: 12.5px;
  overflow-wrap: anywhere;
}
.src__acct span:not(.k) {
  color: var(--forebrain-muted-text);
  font-size: 12px;
}
/* At rest this icon is as grey as its neighbours; the red is what the pointer
   reveals, not what the card announces. */
.src-logout.forebrain-row-action--danger {
  color: var(--forebrain-muted-text);
}
.src-logout.forebrain-row-action--danger:hover {
  color: var(--forebrain-danger);
}
.src__acts {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}
.src__switch {
  display: flex;
  align-items: center;
  gap: 6px;
  margin-top: 10px;
  font-size: 12px;
  color: var(--forebrain-muted-text);
}
.src__switch button {
  border: 0;
  background: transparent;
  padding: 0;
  font-size: 12px;
  color: var(--forebrain-brand-1);
}
/* The refusal block is `.forebrain-err-block`, the one the page's other forms
   raise theirs with. A duplicate adds the row it named, and the way to it. */
.dup {
  margin-top: 12px;
}
.dup__title {
  display: block;
  font-weight: 600;
  color: var(--forebrain-danger);
}
.dup__sig {
  display: block;
  margin-top: 6px;
  padding: 7px 9px;
  border: 1px solid var(--forebrain-divider);
  border-radius: 6px;
  background: var(--forebrain-surface);
}
.dup__link {
  margin-top: 6px;
  border: 0;
  background: transparent;
  padding: 0;
  font-size: 12.5px;
  font-weight: 500;
  color: var(--forebrain-brand-1);
}
</style>
