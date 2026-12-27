<template>
  <Tool
    ref="cardRoot"
    class="tool-card"
    :class="{ 'tool-card--on-line': onLine, 'tool-card--waiting': isWaiting }"
    :open="effectiveOpen ?? undefined"
    :default-open="open == null ? openedByDefault : undefined"
    @update:open="onOpenChange"
  >
    <ToolHeader
      :title="title"
      :parts="headerParts"
      :lang="lang"
      :exit-code="exitCode"
      :status="toolStatus"
      :status-label="toolStatusLabel"
      :status-on-node="onLine"
      :foldable="!headOnly"
    >
      <template #after-title>
        <!-- The eye: the head's one line ended in an ellipsis, or the command
             has lines of its own — the whole text opens in the drawer. -->
        <Button
          v-if="showEye"
          type="button"
          variant="ghost"
          size="icon"
          class="tool-eye"
          :aria-label="t('chat.showAll')"
          v-tip:top="t('chat.showAll')"
          data-testid="tool-show-all"
          @click.stop="openDoc"
        >
          <Eye class="size-[13px]" aria-hidden="true" />
        </Button>
      </template>
    </ToolHeader>
    <!-- A head-only card (a delivery) has no output area at all: the fold, the
         chevron and this panel are the body's, and the turn's delivery group
         is where its files are listed and opened. -->
    <ToolContent v-if="!headOnly" class="tool-card-body" :class="{ 'tool-card-body--gated': isWaiting && gateFooter }">
      <!-- While the call waits on the reader, what the decision turns on is
           the panel (plan 138): the gate's facts replace the result the call
           has not produced yet. -->
      <ToolGateFacts
        v-if="isWaiting && pendingAction"
        :action="pendingAction"
        :gate="approvalGateOf(pendingAction)"
        :requester="gateRequester"
        :can-open-agent="canOpenAgent"
        @open-agent="(agentId) => emit('open-agent', agentId)"
      />
      <!-- A settled refusal is one sentence, then the words the user gave
           (prototype ⑬⑭, .tool-b .say / .said): the call never ran, so there
           is no result to draw — only what happened to it. -->
      <div v-else-if="isRefused" class="tool-refused" data-testid="tool-refused">
        <p class="say">{{ refusalSentence }}</p>
        <p v-if="refusalWords" class="said">
          <CornerDownRight class="size-3.5 shrink-0" aria-hidden="true" />
          <span>{{ refusalWords }}</span>
        </p>
      </div>
      <!-- An image step's pixels live behind a URL, never in the step payload:
           the thumbnail fetches them from the workspace raw endpoint, and a
           click opens the full image in a new tab. A surface that cannot read
           the workspace by URL (the VS Code panel) loads the image through its
           own portal instead and answers two addresses: one for the picture,
           one for the click — this card asks whichever it was given. -->
      <template v-else-if="previewUrl">
        <a
          :href="previewUrl"
          v-tip:top="t('chat.toolImageOpen')"
          target="_blank"
          rel="noopener"
          class="tool-media"
          @click="onImageClick"
        >
          <img
            v-if="showsThumbnail"
            :src="thumbnailSrc"
            :alt="previewAlt"
            loading="lazy"
            class="max-h-40 w-auto rounded-md border border-border object-contain"
          />
        </a>
        <!-- One line, one trigger: the image still loading, an image that is
             not available, or a click that could not open it. -->
        <div v-if="imageNoticeLine" class="tool-media-meta" role="status" data-testid="tool-image-notice">
          {{ imageNoticeLine }}
        </div>
        <!-- The thumbnail's facts, mirroring the TUI's ▤ line (width×height,
             encoded size, scaled). Each segment is honest per block kind: a
             sent image reports its encoded bytes, a refused or degraded one
             the on-disk size; unknown segments are omitted rather than shown
             as 0. -->
        <div v-if="imageMetaLine" class="tool-media-meta">{{ imageMetaLine }}</div>
      </template>
      <!-- An answered question is the conversation's own record: the question
           in the agent's words, then each answer under it — never the raw
           result as one paragraph of text. -->
      <AskDoneCard v-else-if="isAnsweredAsk" :entries="askEntries" />
      <!-- A declined question keeps its body: what was asked, one line each, the
           way the terminal's card lists it (never the engine's clarify text). -->
      <ToolOutput
        v-else-if="isDeclinedAsk"
        :output="declinedAskText || t('chat.toolNoOutput')"
        :error-text="''"
      />
      <!-- A shell call's body is its result only (plan 137): the streams, the
           files, the notes and the truncation footer, from the gateway's own
           card facts — never the Markdown body the card once rendered. While
           it runs the same panel carries the tail of what it has printed. -->
      <ShellCardBody
        v-else-if="isShellBody"
        :card="shellCard"
        :status="toolStatus"
        :live-output="step.output ?? ''"
        :command="command"
        :doc-source="docSource"
        @open-doc="emit('open-doc', $event)"
      />
      <!-- A file tool's card opens with its turn diff (plan 137): the same
           unified rows every diff draws, with line numbers and added/removed
           backgrounds for every write and edit; what follows the diff section
           (diagnostics and the like) renders as it always has. -->
      <template v-else-if="fileDiff">
        <DiffBlock
          v-if="fileDiff.unifiedDiff"
          :rows="parseUnifiedDiff(fileDiff.unifiedDiff)"
        />
        <ToolOutput :output="fileDiffOutput" :error-text="''" />
      </template>
      <!-- A plan kept as the deliverable (plan 148): the call did what the
           reader asked — nothing was executed — and the plan file itself is
           the turn's delivery, drawn below the turn's last words. -->
      <div v-else-if="isKeptPlan" class="tool-kept-plan" data-testid="tool-kept-plan">
        <p>{{ t('chat.toolKeptPlan') }}</p>
      </div>
      <!-- A peer_list answer is the machine's roster, drawn in the peer
           design language (plan 200 §3): identity blocks, status, what each
           agent is doing and where. -->
      <PeerRosterCard
        v-else-if="peerRoster && !step.error"
        :answer="readableAnswer!"
      />
      <!-- A peer_send answer is the message that left and where it went. -->
      <PeerSendCard
        v-else-if="peerSend && !step.error"
        :send="readableAnswer!.send!"
      />
      <!-- A list_usable_models answer is the model roster, drawn as provider
           groups with the thinking levels as chips (plan 337); an empty roster
           still draws its own localized state. -->
      <UsableModelsCard
        v-else-if="usableModels && !step.error"
        :answer="readableAnswer!"
      />
      <!-- A memory citation's rows, one per recorded entry: the same words
           the terminal draws, and never the raw arguments. A call that
           recorded nothing has no rows and no body at all. -->
      <ToolAnswerBody
        v-else-if="citationRows.length && !step.error"
        :answer="{ rows: citationRows }"
      />
      <!-- A call whose body is its answer itself — a tool with no card of its
           own, a row a migrated session recorded — lists the answer's fields
           and its text, read by the engine; never the JSON it arrived in. -->
      <ToolAnswerBody
        v-else-if="readableAnswer && !step.error"
        :answer="readableAnswer"
      />
      <!-- A skill card's facts carry the whole user-facing text ("Loaded
           from …" / "Failed to load from …" plus the raw error), so the
           separate error line would repeat what the body already says. -->
      <ToolOutput
        v-else
        :output="factsBodyText"
        :error-text="isSkill ? '' : (step.error || facts?.errorText || '')"
      />
    </ToolContent>
    <!-- A call waiting on the reader (plan 138): what the decision turns on is
         the panel above, and the question with its answers closes the card on
         its own tinted footer — one card, one node, no second box at the
         thread's end. -->
    <ToolContent v-if="isWaiting && gateFooter" class="tool-card-gate">
      <ToolGateFooter
        :action="gateFooter.action"
        :options="gateFooter.options"
        :decision-label="gateFooter.decisionLabel"
        :submit="gateFooter.submit"
        :refuse-with-words="gateFooter.refuseWithWords"
        :refuse-and-stop="gateFooter.refuseAndStop"
        :submitting="gateFooter.submitting"
        :error="gateFooter.error"
      />
    </ToolContent>
  </Tool>
</template>

<script lang="ts">
/**
 * statusOf is the card's state in the prototype's own vocabulary
 * (app-preview.html :3130), as a pure function so the view that draws the
 * card on the activity line can use the same state as the card's node.
 */
export type ToolCardStatus = 'running' | 'awaiting' | 'done' | 'denied' | 'canceled' | 'error'

export function statusOf(step: { status?: string; error?: string }): ToolCardStatus {
  const status = String(step.status ?? '').trim().toLowerCase()
  if (status === 'canceled' || status === 'cancelled') return 'canceled'
  if (status === 'denied') return 'denied'
  if (step.error || status === 'failed' || status === 'error') return 'error'
  if (status === 'awaiting approval' || status === 'awaiting_approval' || status === 'approval-requested') return 'awaiting'
  if (!status || status === 'running' || status === 'pending') return 'running'
  return 'done'
}
</script>

<script setup lang="ts">
/**
 * One tool call, drawn the same way for the conversation and for a subagent: a
 * call is a call, and the two views had better agree about what it says. The
 * caller owns the open state (the subagent view persists it per transcript, the
 * conversation does not), so the card works both controlled and not.
 *
 * The head is one line (owner 2026-10-25): the engine's three header parts —
 * the action grey, the object dark in mono, the suffix grey — with the
 * duration on the right and the fold at the end. The body holds the result
 * only; the command is the title, and the whole of either opens in the
 * drawer from the title's eye when the one line could not hold it.
 */
import { computed, nextTick, onMounted, ref, watch, type ComponentPublicInstance } from 'vue'
import { CornerDownRight, Eye } from 'lucide-vue-next'
import { Button } from '@repo/shadcn-vue/components/ui/button'
import { Tool, ToolHeader, ToolContent, ToolOutput } from '@repo/elements/tool'
import { t, useI18n } from '@/locales'
import { forebrainApi, type WorkspaceScope } from '@/lib/api'
import {
  skillCardTitle,
  imageBytesLabel,
  answeredAskEntriesFromFacts,
  cardFactsFrom,
  factsHeaderParts,
  fileDiffFromRaw,
  memoryCitationRows,
  previewFieldsFromMeta,
  readableAnswerFrom,
  shellCardFromRaw,
  stepShowsHeadOnly,
  type AnsweredAskEntry,
  type CardFacts,
  type CardFactsWeb,
  type FileDiffFacts,
  type HeaderParts,
  type ReadableAnswer,
  type ShellCard,
  type SubagentToolStep,
} from '@/composables/useChatStream'
import { injectPendingActions } from '@/composables/providePendingActions'
import { useSurfaceNavigation } from '@/composables/provideSurfaceNavigation'
import type { ActionRow } from '@/composables/usePendingActions'
import { approvalGateOf } from '@/lib/approvalGates'
import type { ApprovalDecisionOption } from '@/lib/approvalSuggestions'
import { useTruncated } from '@/composables/useTruncated'
import { docTabFor, type DocTab } from '@/composables/useDocTabs'
import { parseUnifiedDiff } from '@/lib/unifiedDiff'
import AskDoneCard from './AskDoneCard.vue'
import DiffBlock from './DiffBlock.vue'
import ShellCardBody from './ShellCardBody.vue'
import ToolAnswerBody from './ToolAnswerBody.vue'
import PeerRosterCard from './PeerRosterCard.vue'
import PeerSendCard from './PeerSendCard.vue'
import UsableModelsCard from './UsableModelsCard.vue'
import ToolGateFacts from './ToolGateFacts.vue'
import ToolGateFooter from './ToolGateFooter.vue'

const props = withDefaults(defineProps<{
  step: SubagentToolStep
  open?: boolean
  defaultOpen?: boolean
  /**
   * Whether the card hangs on the activity line (the default): the head then
   * carries no box of its own and the state lives on the line's node. A
   * caller drawing the card on its own passes false and gets the boxed head
   * with the state in it.
   */
  onLine?: boolean
  /**
   * The request this call is parked on, when it is waiting on the reader
   * (plan 138): the panel becomes the gate's facts and the footer below holds
   * the question and its answers. Null on every settled call.
   */
  pendingAction?: ActionRow | null
  /**
   * The file view an image step's pixels are fetched from. Absent (or empty)
   * leaves the image step's text body showing with no thumbnail — the raw
   * endpoint resolves the root from exactly this scope.
   */
  scope?: WorkspaceScope
  /**
   * The subagent whose view this card sits in, when it sits in one: the
   * drawer's output page reads a subagent's spool through its own route.
   */
  agentId?: string
}>(), {
  open: undefined,
  defaultOpen: false,
  onLine: true,
  pendingAction: null,
  scope: undefined,
  agentId: undefined,
})

const emit = defineEmits<{
  (e: 'update:open', value: boolean): void
  /** The whole text the head could not hold, opened as a drawer document. */
  (e: 'open-doc', tab: DocTab): void
  /** A subagent-raised gate's requester line, opening that subagent's view. */
  (e: 'open-agent', agentId: string): void
}>()

const { locale } = useI18n()
const lang = computed(() => (locale.value === 'zh' ? 'zh' : 'en') as 'zh' | 'en')

/**
 * The call's versioned card facts (plan 521B), when the payload carried a
 * document this build reads. Every branch below renders from them alone
 * (plan 521E); without usable facts the card draws its head and no body.
 */
const facts = computed<CardFacts | undefined>(() => cardFactsFrom(props.step.cardFacts))

/** The facts result, when the facts are there. */
const factsResult = computed(() => facts.value?.result)

/** The tool's own name: the facts' when they are there, else the step's. */
const toolName = computed(() => String(facts.value?.tool ?? props.step.toolName ?? '').trim())

/** The call's status word: the facts' when they are there, else the step's. */
const statusWord = computed(() => String(facts.value?.status ?? '').trim() || String(props.step.status ?? '').trim())

/** The shared tool meta the facts carry, camel-cased, as a record. */
const factsMeta = computed<Record<string, unknown>>(() => {
  const meta = factsResult.value?.meta
  return meta && typeof meta === 'object' && !Array.isArray(meta) ? meta as Record<string, unknown> : {}
})

/** The call's input: the facts' copy when it names one, else the step's. */
const input = computed<Record<string, unknown> | undefined>(() => {
  const fromFacts = factsMeta.value.input
  if (fromFacts && typeof fromFacts === 'object' && !Array.isArray(fromFacts)) return fromFacts as Record<string, unknown>
  return props.step.input
})

/** The preview facts a thumbnail is drawn from: the facts' meta first. */
const previewFields = computed(() => {
  const fromFacts = previewFieldsFromMeta(factsMeta.value)
  if (fromFacts.previewKind) return fromFacts
  return {
    previewKind: props.step.previewKind,
    previewPath: props.step.previewPath,
    previewMIME: props.step.previewMIME,
    previewWidth: props.step.previewWidth,
    previewHeight: props.step.previewHeight,
    previewBytes: props.step.previewBytes,
    previewScaled: props.step.previewScaled,
  }
})

/** The skill identity the card's head names: the facts' first. */
const category = computed(() => String(factsMeta.value.category ?? props.step.category ?? '').trim().toLowerCase())
const skillName = computed(() => String(factsResult.value?.skill?.name ?? props.step.skillName ?? '').trim())
const skillPath = computed(() => String(factsResult.value?.skill?.path ?? props.step.skillPath ?? '').trim())

/**
 * isSkill marks a skill load: its facts carry the whole user-facing text
 * ("Loaded from …" / "Failed to load from …" plus the raw error), so the
 * separate error line would repeat what the body already says.
 */
const isSkill = computed(() => category.value === 'skill')

/**
 * previewUrl is the image step's pixel URL, built from the same file view every
 * other workspace read uses. Empty for a non-image step, a step with no path,
 * or a caller that passed no scope — the card then shows the text body alone.
 */
const previewUrl = computed(() => {
  if (String(previewFields.value.previewKind ?? '').trim() !== 'image') return ''
  const path = String(previewFields.value.previewPath ?? '').trim()
  if (!path) return ''
  const scope = props.scope ?? {}
  if (!scope.sessionId && !scope.projectId) return ''
  return forebrainApi.workspaceFileRawUrl(scope, path)
})

/**
 * previewAlt names the image for assistive tech and for the moment before it
 * loads: its file name and, when the meta carried them, its pixel size. A
 * block whose header did not parse (or a surface that never learned the size)
 * falls back to the size-free variant rather than announcing 0×0.
 */
const previewAlt = computed(() => {
  const name = String(previewFields.value.previewPath ?? '').trim().split('/').pop() || 'image'
  const width = previewFields.value.previewWidth ?? 0
  const height = previewFields.value.previewHeight ?? 0
  if (!width || !height) return t('chat.toolImageAltNoDims', { name })
  return t('chat.toolImageAlt', { name, width, height })
})

/**
 * imageMetaLine is the muted caption under the thumbnail, aligned with the
 * TUI's "▤ name WxH bytes scaled": every segment that is known appears,
 * every unknown one is omitted, and "scaled" only ever names a downscale the
 * engine actually ran.
 */
const imageMetaLine = computed(() => {
  if (String(previewFields.value.previewKind ?? '').trim() !== 'image') return ''
  const segments: string[] = []
  const width = previewFields.value.previewWidth ?? 0
  const height = previewFields.value.previewHeight ?? 0
  if (width > 0 && height > 0) segments.push(`${width}×${height}`)
  if ((previewFields.value.previewBytes ?? 0) > 0) {
    segments.push(imageBytesLabel(previewFields.value.previewBytes ?? 0))
  }
  if (previewFields.value.previewScaled) segments.push('scaled')
  return segments.join(' ')
})

/**
 * toolStatus maps the runtime's own status onto the states the prototype names
 * (app-preview.html :3130). A call parked on the user's approval has a state of
 * its own — it is not "running", and the reader is the reason it is not done.
 * A call the user refused is denied; one that never ran — a run that stopped
 * under it, a prompt that was dismissed — is canceled. Neither produced output
 * and neither is an error (the alternative painted them red), but a canceled
 * call must never read as a refusal: a conversation that asks for no approvals
 * refused nothing. The facts' status is the call's own word; the step's
 * status stands in for a payload written before facts.
 */
const toolStatus = computed(() => statusOf({
  status: statusWord.value,
  error: props.step.error,
}))

/**
 * A call waiting on the reader keeps its card open — the facts and the
 * question are the card's whole point while it waits, so the fold cannot hide
 * them (plan 138). The parent's own open state stands everywhere else.
 */
const isWaiting = computed(() => Boolean(props.pendingAction))

const effectiveOpen = computed(() => (isWaiting.value ? true : props.open))

/** The conversation's own pending-actions store, when this tree has one. */
const pendingStore = injectPendingActions()

/** Who is blocked on this gate, when a subagent raised it. */
const gateRequester = computed(() => (
  props.pendingAction && pendingStore ? pendingStore.requesterLabel(props.pendingAction) : ''
))

/** Whether the requester line can open that subagent's own view. */
const canOpenAgent = computed(() => Boolean(pendingStore))

/**
 * The footer's plumbing, read from the conversation's shared store: the
 * engine's own options, their family-true labels, and the two refusals. A
 * card drawn outside a provider (a harness, a story) has no store to read and
 * no footer — it keeps the ordinary call it always was.
 */
const gateFooter = computed(() => {
  const action = props.pendingAction
  const store = pendingStore
  if (!action || !store) return null
  return {
    action,
    options: store.approvalDecisionOptions(action),
    decisionLabel: (option: ApprovalDecisionOption) => store.approvalDecisionLabel(option, action),
    submit: (option: ApprovalDecisionOption) => void store.submitApprovalDecision(action, option),
    refuseWithWords: (a: ActionRow, words: string) => store.refuseWithWords(a, words),
    refuseAndStop: (a: ActionRow) => store.refuseAndStop(a),
    submitting: Boolean(store.submitting.value[action.id]),
    error: store.errors.value[action.id] ?? '',
  }
})

/**
 * A question the reader declined: the card lists what was asked, so it is
 * not the ordinary refusal sentence.
 */
const isDeclinedAsk = computed(() => toolName.value === 'user_interaction' && toolStatus.value === 'denied')

/**
 * A settled refusal draws two lines: the one sentence that says what happened
 * to this call, then — when the user gave their words — those words under the
 * arrow (prototype ⑬⑭). The engine's own display body stays untranslated
 * model-facing text; the sentence here is the reader's.
 */
const isRefused = computed(() => toolStatus.value === 'denied' && !isDeclinedAsk.value)

/** The user's own words from refusing the call: the facts' first, else the step's. */
const refusalWords = computed(() => String(facts.value?.denyFeedback ?? props.step.denyFeedback ?? '').trim())

const refusalSentence = computed(() => {
  const name = toolName.value.toLowerCase()
  if (name === 'shell') return t('chat.refusedShell')
  if (name === 'write_file' || name === 'edit_file' || name === 'apply_patch') return t('chat.refusedFile')
  return t('chat.refusedCall')
})

/**
 * A settled question's entries: the facts' questions and answers (plan 521B).
 * Empty when the facts carry no ask branch.
 */
const askEntries = computed<AnsweredAskEntry[]>(() => (
  answeredAskEntriesFromFacts(facts.value, t('chat.askNoAnswer'))
))

/** A declined question's body: the questions and the options each offered. */
const declinedAskText = computed(() => {
  const questions = factsResult.value?.ask?.questions ?? []
  return questions.map((q) => {
    const text = String(q?.question ?? '').trim() || String(q?.header ?? '').trim()
    const options = (q?.options ?? []).map((opt) => String(opt ?? '').trim()).filter(Boolean)
    return options.length ? `${text} (${options.join(' / ')})` : text
  }).filter(Boolean).join('\n')
})

/**
 * isAnsweredAsk marks a question call that was answered: its body is the
 * question and the answer, drawn as the card the prototype gives a settled ask
 * (app-preview.html :3305). A question the user declined, or one still
 * waiting, keeps the ordinary body — there is no answer to show.
 */
const isAnsweredAsk = computed(() => (
  toolName.value === 'user_interaction'
  && toolStatus.value === 'done'
  && askEntries.value.length > 0
))

/**
 * The prototype draws a settled ask open (:3113) and a kept plan's facts line
 * open (:4842): the answer is the point of the card, so it is not hidden
 * behind the fold. A live call still opens closed, as every other call's card
 * does, and so does an ordinary exit — only keeping the plan is an answer. A
 * declined ask opens too: the question replay is the card's whole body.
 */
const openedByDefault = computed(
  () => props.defaultOpen || isAnsweredAsk.value || isKeptPlan.value || isDeclinedAsk.value,
)

const toolStatusLabel = computed(() => {
  const labels = {
    running: t('chat.toolStatusRunning'),
    awaiting: t('chat.toolStatusAwaiting'),
    done: t('chat.toolStatusDone'),
    denied: t('chat.toolStatusDenied'),
    canceled: t('chat.toolStatusCanceled'),
    error: t('chat.toolStatusError'),
  }
  return labels[toolStatus.value]
})

/**
 * The facts' card head: action, target, suffix and duration, from the facts
 * alone (plan 521E).
 */
const headerParts = computed<HeaderParts | undefined>(() => factsHeaderParts(facts.value))

/** The facts head joined the way the engine joins DisplayHeader. */
const factsHead = computed(() => {
  const head = headerParts.value
  if (!facts.value || !String(facts.value.action ?? '').trim() || !head) return ''
  return [head.action, head.target ?? '', [head.suffix, head.duration].filter(Boolean).join(' ')]
    .filter(Boolean).join(' ')
})

/** The skill identity the card's head names, as skillCardTitle reads it. */
const skillStep = computed<SubagentToolStep>(() => ({
  ...props.step,
  toolName: toolName.value,
  status: statusWord.value || props.step.status,
  category: category.value || undefined,
  skillName: skillName.value || undefined,
  skillPath: skillPath.value || undefined,
}))

/**
 * The title of a skill load comes from the structured identity via
 * skillCardTitle, never from the argument summary: the invocation carried no
 * arguments worth printing, and "review-agent {"explicit":true}" is exactly
 * the noise this card exists to prevent.
 */
const title = computed(() => {
  // The facts' three parts are the same wording the engine header carries,
  // joined the way DisplayHeader reads it (plan 521B).
  if (factsHead.value) return factsHead.value
  // A question call's head says the one thing it did — that the agent asked —
  // and leaves the questions to the card's own tab row (prototype :3299).
  if (toolName.value === 'user_interaction') {
    return toolStatus.value === 'running' || toolStatus.value === 'awaiting'
      ? t('chat.askRunning')
      : t('chat.askAsked')
  }
  const skill = skillCardTitle(skillStep.value)
  if (skill !== undefined) return skill
  if (statusWord.value.toLowerCase().startsWith('cancel')) {
    return t('chat.toolCanceled')
  }
  return toolName.value
})

/** The full shell command, when the engine recorded the call's input. */
const command = computed(() => String(input.value?.command ?? '').trim())

/**
 * A shell call's card facts (plan 521B): the facts' shell branch only
 * (plan 521E). An empty shell branch is a call that got no shell result at
 * all (denied, canceled).
 */
const shellCard = computed<ShellCard | undefined>(() => {
  const raw = factsResult.value?.shell as unknown
  if (raw && typeof raw === 'object' && !Array.isArray(raw) && Object.keys(raw as Record<string, unknown>).length > 0) {
    return shellCardFromRaw(raw)
  }
  return undefined
})

/** A file tool's turn diff: the facts' file.diff only (plan 521E). */
const fileDiff = computed<FileDiffFacts | undefined>(() => (
  fileDiffFromRaw(factsResult.value?.file?.diff)
))

/** The lsp diagnostics facts a file card prints under its diff. */
const fileDiagnosticsText = computed(() => {
  const d = factsResult.value?.diagnostics
  if (!d || (!Number(d.new) && !(d.pendingFiles?.length ?? 0))) return ''
  const lines: string[] = []
  const count = Number(d.new ?? 0) || 0
  if (count === 0) {
    lines.push('lsp diagnostics: pending')
  } else {
    const files = Number(d.files ?? 0) || 0
    lines.push(`lsp diagnostics: ${count} new in ${files} ${files === 1 ? 'file' : 'files'}`)
  }
  for (const item of d.items ?? []) {
    if (!item) continue
    let text = `  ${String(item.severity ?? '').trim()} ${item.line ?? 0}:${item.column ?? 0} ${String(item.message ?? '').replace(/\r?\n/g, ' / ')}`
    if (item.source && item.code) text += ` [${item.source} ${item.code}]`
    else if (item.source) text += ` [${item.source}]`
    else if (item.code) text += ` [${item.code}]`
    lines.push(text)
  }
  for (const path of d.pendingFiles ?? []) {
    lines.push(`diagnostics for ${path} are still being computed and will follow`)
  }
  return lines.join('\n')
})

const fileDiffOutput = computed(() => (
  [String(fileDiff.value?.rest ?? '').trim(), fileDiagnosticsText.value].filter(Boolean).join('\n')
))

/**
 * The call's answer for a reader: the facts' answer branch (process, memory,
 * peers or generic), or a settled web search's results worded the way the
 * terminal words them (pkg/cardview formatWebSearch).
 */
function isWebSearchTool(name: string): boolean {
  const lower = name.toLowerCase()
  return lower === 'web_search' || lower === 'websearch'
}

function isWebFetchTool(name: string): boolean {
  const lower = name.toLowerCase()
  return lower === 'web_fetch' || lower === 'webfetch'
}

function webSearchMarkdownText(value: string): string {
  return value.replace(/[\\`*_[\]]/g, (ch) => `\\${ch}`)
}

function webSearchMarkdownURL(value: string): string {
  return value.replace(/[\\() ]/g, (ch) => (ch === ' ' ? '%20' : `\\${ch}`))
}

function webSearchBodyOf(w: CardFactsWeb): string {
  if (!w.parsed) return 'Web search completed, but its results could not be displayed.'
  const status = Number(w.status ?? 0) || 0
  if (status >= 400) {
    let message = `Web search failed (HTTP ${status}).`
    const error = String(w.error ?? '').trim()
    if (error) message += ` ${error}`
    return message
  }
  const results = w.results ?? []
  if (!results.length) {
    const error = String(w.error ?? '').trim()
    return error ? `Web search could not be completed: ${error}` : 'No search results found.'
  }
  let out = `**${results.length} search result${results.length === 1 ? '' : 's'}**`
  results.forEach((result, index) => {
    const title = String(result?.title ?? '').trim() || String(result?.url ?? '').trim() || `Result ${index + 1}`
    const url = String(result?.url ?? '').trim()
    out += `\n\n${index + 1}. `
    if (url) out += `[${webSearchMarkdownText(title)}](${webSearchMarkdownURL(url)})`
    else out += `**${webSearchMarkdownText(title)}**`
    const published = String(result?.published ?? '').trim()
    if (published) out += `\n   _Published: ${webSearchMarkdownText(published)}_`
    const snippet = String(result?.snippet ?? '').trim()
    if (snippet) out += `\n   ${webSearchMarkdownText(snippet)}`
  })
  if (w.truncated) out += '\n\nSome provider response data was omitted because it was too large.'
  return out
}

/** A fetched page's body from its facts; an unread one says so (pkg/cardview formatWebFetch). */
function webFetchBodyOf(w: CardFactsWeb): string {
  if (!w.parsed) return 'Web fetch completed, but its content could not be displayed.'
  return String(w.text ?? '')
}

const readableAnswer = computed<ReadableAnswer | undefined>(() => {
  const r = factsResult.value
  if (!r) return undefined
  const answer = readableAnswerFrom(r.process) ?? readableAnswerFrom(r.memory) ?? readableAnswerFrom(r.peers) ?? readableAnswerFrom(r.generic)
  if (answer) return answer
  if (r.web && isWebSearchTool(toolName.value) && toolStatus.value === 'done') {
    return { rows: [], text: webSearchBodyOf(r.web) }
  }
  return undefined
})

/**
 * The plain text body a facts-only card prints for the families with no
 * richer component (skill source line, web results, lsp/retrieve/notes text,
 * memory content, generic previews).
 */
const factsBodyText = computed(() => {
  const f = facts.value
  const r = f?.result
  if (!f || !r) return ''
  if (isSkill.value) {
    const path = String(r.skill?.path ?? '').trim()
    if (path) {
      if (String(f.status ?? '').trim().toLowerCase() === 'failed' && String(f.errorText ?? '').trim()) {
        return `Failed to load from ${path}\n${String(f.errorText).trim()}`
      }
      return `Loaded from ${path}`
    }
  }
  if (r.generic?.text) return r.generic.text
  if (r.web) {
    if (isWebFetchTool(toolName.value)) return webFetchBodyOf(r.web)
    if (isWebSearchTool(toolName.value)) return ''
    return String(r.web.text ?? '').trim()
  }
  if (r.lsp?.text) return r.lsp.text
  if (r.retrieve?.text) return r.retrieve.text
  if (r.notes?.text) return r.notes.text
  const memory = r.memoryDetail
  if (memory?.content) return memory.content
  if (memory?.matches?.length) {
    return memory.matches.map((match) => String(match?.content ?? '').trim()).filter(Boolean).join('\n\n')
  }
  const generic = r.genericCard
  if (generic?.previewText) return generic.previewText
  if (generic?.stdoutPreview) return generic.stdoutPreview
  return ''
})

/**
 * A shell call draws the shell body when it carries card facts or is still
 * running (its tail streams in place of them). A settled call with no facts
 * draws no body (plan 521E).
 */
const isShellBody = computed(() => (
  toolName.value.toLowerCase() === 'shell'
  && (Boolean(shellCard.value) || toolStatus.value === 'running')
))

/**
 * A delivery's card is its head alone (stepShowsHeadOnly, bound to the
 * runtime's tool.ToolStepHeadOnly): "Delivered report.pdf +2" says everything
 * it has to say, and the turn's delivery group lists the files. Nothing is
 * folded under the head — not the body the step recorded, not an older row's.
 */
const headOnly = computed(() => stepShowsHeadOnly({ toolName: toolName.value }))

/** A non-zero exit rides the head left of the duration; 0 and absent are the same. */
/** A peer_list answer draws the roster; an empty roster still draws its own
 * empty state, which is why the note counts. A list_usable_models answer is
 * the model roster's own card even when empty (plan 337 Q4): its note must
 * not route it here. */
const peerRoster = computed(() => {
  const answer = readableAnswer.value
  const isModelRoster = toolName.value.toLowerCase() === 'list_usable_models'
  return Boolean(answer && !isModelRoster && ((answer.peers?.length ?? 0) > 0 || answer.note))
})

/** A peer_send answer draws the message and its delivery. */
const peerSend = computed(() => Boolean(readableAnswer.value?.send))

/** A list_usable_models answer draws the model roster; an empty roster still
 * draws its own localized state, which is why the note counts. */
const usableModels = computed(() => {
  const answer = readableAnswer.value
  return Boolean(answer && ((answer.models?.length ?? 0) > 0 || answer.note))
})

/** A memory citation's rows: one per recorded entry, the engine's words. A
 * call that recorded nothing leaves the body empty — the head says it all. */
const citationRows = computed(() => memoryCitationRows(facts.value))

const exitCode = computed(() => shellCard.value?.exitCode ?? null)

/** Where the drawer's output page reads a truncated call's whole output from. */
const docSource = computed(() => {
  const sessionId = String(props.scope?.sessionId ?? '').trim()
  if (!sessionId) return undefined
  const agentId = String(props.agentId ?? '').trim()
  return { sessionId, ...(agentId ? { agentId } : {}) }
})

/**
 * The eye appears when the head's one line could not hold its text, or when
 * the command has lines of its own — a multi-line command reads whole in the
 * drawer, never squeezed onto one line (owner 2026-10-25).
 */
const multiLineCommand = computed(() => command.value.includes('\n'))

// The title area is measured where the head drew it; the card re-measures
// whenever the head's words change, because a resize alone will not fire.
const cardRoot = ref<ComponentPublicInstance | HTMLElement | null>(null)
const titleArea = ref<HTMLElement | null>(null)
const { truncated, recheck } = useTruncated(titleArea)

function resolveTitleArea() {
  const raw = cardRoot.value
  const el = raw instanceof HTMLElement ? raw : (raw?.$el as HTMLElement | undefined)
  titleArea.value = el?.querySelector('.ttl') ?? null
}
// The room the head has depends on the fold and on whether the state sits on
// the node; the words themselves decide how much of it the title needs.
const headInputs = computed(() => [headerParts.value, title.value, props.onLine, lang.value])

onMounted(() => nextTick(() => {
  resolveTitleArea()
  recheck()
}))
watch(headInputs, () => nextTick(() => {
  resolveTitleArea()
  recheck()
}))

const showEye = computed(() => truncated.value || multiLineCommand.value)

/** Whether the exit kept the plan as the deliverable (plan 148): the facts' fact first. */
const planOnly = computed(() => {
  const r = factsResult.value
  if (r?.plan?.planOnly === true || r?.meta?.planOnly === true) return true
  return props.step.planOnly === true
})

/** A kept-plan exit (plan 148): the plan is the deliverable, nothing ran. */
const isKeptPlan = computed(() => (
  toolName.value === 'exit_plan_mode'
  && toolStatus.value === 'done'
  && planOnly.value
))

/** Opens the whole text — the command as it ran, else the title — as a document tab. */
function openDoc() {
  if (command.value) {
    emit('open-doc', docTabFor('command', command.value, { command: command.value }))
    return
  }
  emit('open-doc', docTabFor('title', title.value))
}

/**
 * The image portal, when this surface has one. The web page has none: its own
 * raw URL is the image, and an <img> pointed at it is right there. The VS Code
 * panel cannot reach the workspace by URL at all — `/api/…` in a webview is a
 * 404 — so its host loads the bytes and answers two addresses: `src` for the
 * picture, `fileUri` for the OS opener.
 */
const navigation = useSurfaceNavigation()

/** Where the picture stands: `idle` is the web's own URL, unchanged. */
const imageStatus = ref<'idle' | 'loading' | 'ready' | 'unavailable'>('idle')
const resolvedSrc = ref('')
const resolvedFileUri = ref('')
const imageNotice = ref<'' | 'open-failed'>('')

/**
 * Whether the card is open, in the card's own terms: the caller's state where
 * it holds one, the card's default where it does not — the same two things the
 * fold itself is drawn from. The pixels are fetched only once it opens; a
 * folded card draws no media block at all, and a panel that loaded every image
 * in a long transcript would pay for every one of them.
 */
const expanded = ref(props.open ?? openedByDefault.value)
// A controlled caller can fold the card without reka-ui answering `update:open`
// (the subagent view drives the fold from its own store), so the state is
// followed rather than only heard.
watch(() => props.open, (value) => {
  if (value != null) expanded.value = value
})

function onOpenChange(value: boolean) {
  expanded.value = value
  emit('update:open', value)
}

/** The path the loaded addresses belong to: the same image re-opened is not re-read. */
let loadedPath = ''
/** Which read is the current one: a faster, older answer must not win. */
let imageRequest = 0

async function loadImage() {
  const loader = navigation.loadWorkspaceImage
  if (!loader || !expanded.value) return
  const path = String(previewFields.value.previewPath ?? '').trim()
  if (!path || !previewUrl.value) return
  if (imageStatus.value === 'ready' && loadedPath === path) return
  const request = ++imageRequest
  resolvedSrc.value = ''
  resolvedFileUri.value = ''
  loadedPath = ''
  imageNotice.value = ''
  imageStatus.value = 'loading'
  let answer: { src: string; fileUri: string }
  try {
    answer = await loader(path, props.scope ?? {})
  } catch {
    if (request === imageRequest) imageStatus.value = 'unavailable'
    return
  }
  if (request !== imageRequest) return
  if (!answer.src) {
    // Too large, refused or gone: one sentence, never a broken picture.
    imageStatus.value = 'unavailable'
    return
  }
  resolvedSrc.value = answer.src
  resolvedFileUri.value = answer.fileUri
  loadedPath = path
  imageStatus.value = 'ready'
}

watch([() => previewFields.value.previewPath, expanded], () => void loadImage(), { immediate: true })

/** Whether the picture is drawn at all: `idle` and `ready` are the two that are. */
const showsThumbnail = computed(() => imageStatus.value === 'idle' || imageStatus.value === 'ready')

/** What the picture is drawn from: the host's address once it answered, else the card's own URL. */
const thumbnailSrc = computed(() => (imageStatus.value === 'ready' ? resolvedSrc.value : previewUrl.value))

/** The media block's one muted line — at most one trigger speaks. */
const imageNoticeLine = computed(() => {
  if (imageStatus.value === 'loading') return t('chat.toolImageLoading')
  if (imageStatus.value === 'unavailable') return t('chat.toolImageUnavailable')
  if (imageNotice.value === 'open-failed') return t('chat.toolImageOpenFailed')
  return ''
})

/**
 * A click on the thumbnail. A surface with no portal keeps the link it always
 * had — the picture opens in a new tab. A surface with one hands the file it
 * loaded to the OS: the webview URL the picture is drawn from is not something
 * an OS opens, so the click asks for the file's own address instead.
 */
function onImageClick(event: MouseEvent) {
  const loader = navigation.loadWorkspaceImage
  if (!loader) return
  event.preventDefault()
  if (!resolvedFileUri.value) return
  void navigation.openExternal(resolvedFileUri.value).then((result) => {
    if (!result.opened) imageNotice.value = 'open-failed'
  })
}
</script>

<style scoped>
/* On the activity line the row carries no box (prototype .al-run > .tool,
   :423): the head is bare, the result one panel under it. */
.tool-card--on-line {
  border: 0;
  border-radius: 0;
  background: transparent;
  overflow: visible;
}

.tool-card--on-line :deep(.tool-head) {
  gap: 8px;
  min-width: 0;
  min-height: 22px;
  padding: 2px 0;
  background: transparent;
  border-bottom: 0;
}

/* The compact line's row text (owner 2026-12-22): the action word 12px grey,
   the object 11.5px in the second text colour (no longer full ink), the
   suffix and the duration a notch smaller still — the whole row is an index
   beside the answer, not prose. */
.tool-card--on-line :deep(.tool-head .ttl) {
  gap: 8px;
}

.tool-card--on-line :deep(.tool-head .verb) {
  color: var(--forebrain-muted-text);
  font-size: 12px;
}

.tool-card--on-line :deep(.tool-head .pv),
.tool-card--on-line :deep(.tool-head .pv.cmdt) {
  font-size: 11.5px;
  color: var(--forebrain-text-2);
}

.tool-card--on-line :deep(.tool-head .sfx) {
  font-size: 11.5px;
  color: var(--forebrain-muted-text);
}

.tool-card--on-line :deep(.tool-head .solo) {
  font-size: 12px;
  color: var(--forebrain-text-2);
}

.tool-card--on-line :deep(.tool-head .dur) {
  font-size: 11px;
}

.tool-card--on-line :deep(.tool-head .tool-head-chev) {
  width: 12px;
  height: 12px;
  opacity: 0.7;
}

.tool-card--on-line :deep(.tool-head:hover .tool-head-chev) {
  opacity: 1;
}

.tool-card--on-line :deep(.tool-head:hover .verb),
.tool-card--on-line :deep(.tool-head:hover .solo) {
  color: var(--forebrain-text-2);
}

/* On a touch screen the compact row grows back to a tappable 32px. */
@media (pointer: coarse) {
  .tool-card--on-line :deep(.tool-head) {
    min-height: 32px;
  }
}

/* The kept-plan answer is one plain sentence, the same facts line the
   prototype's exit card draws. */
.tool-kept-plan p {
  margin: 2px 0 4px;
  font: 12.5px/1.6 var(--forebrain-ui-font);
  color: var(--forebrain-text-2);
}

/* The result panel: one bordered, 8px-corner panel under the bare head
   (prototype .al-run > .tool > .tool-h + *, :435-438), on the page surface so
   it reads as a panel on the fold's block. A gate footer follows as a second
   panel of the same frame, so the top panel keeps no bottom edge of its own. */
.tool-card--on-line :deep(.tool-card-body) {
  margin-top: 2px;
  border: 1px solid var(--forebrain-divider);
  border-radius: 8px 8px 0 0;
  background: var(--forebrain-page-bg);
}

.tool-card--on-line :deep(.tool-card-body:last-child) {
  border-radius: 8px;
}

/* The gate's own panel: the frame's sides and bottom; its top edge is the
   footer's own brand border (prototype .tool-b + .gate-ask). */
.tool-card--on-line :deep(.tool-card-gate) {
  border-left: 1px solid var(--forebrain-divider);
  border-right: 1px solid var(--forebrain-divider);
  border-bottom: 1px solid var(--forebrain-divider);
  border-radius: 0 0 8px 8px;
  overflow: hidden;
}

/* The gate footer draws its own single top hairline; keeping the facts
   panel's bottom border too would double that seam into a 2px rule. */
.tool-card--waiting :deep(.tool-card-body--gated) {
  border-bottom: 0;
}

/* The waiting frame is the one place a thread asks for a hand, so it is the
   one place louder (prototype .tool.waiting, :675): both panels take the
   brand's border colour; a card drawn off the line colours its own frame. */
.tool-card--waiting :deep(.tool-card-body),
.tool-card--waiting :deep(.tool-card-gate) {
  border-color: var(--forebrain-brand-border);
}

.tool-card--waiting {
  border-color: var(--forebrain-brand-border);
}

/* A settled refusal: the sentence in the body's own voice, the user's words
   under the arrow (prototype .tool-b .say / .said, :704-706). */
.tool-refused {
  display: grid;
  gap: 6px;
  font-size: 13px;
  line-height: 1.6;
}

.tool-refused .say {
  margin: 0;
  color: var(--forebrain-text-2);
}

.tool-refused .said {
  display: flex;
  gap: 7px;
  align-items: flex-start;
  margin: 0;
  color: var(--forebrain-text);
}

.tool-refused .said svg.lucide {
  width: 14px;
  height: 14px;
  margin-top: 4px;
  color: var(--forebrain-muted-text);
}

/* The eye (prototype .app .tt-all, :454): a quiet 20px square on the compact
   row, the brand's tint only while it is pointed at. */
.tool-eye {
  width: 20px;
  height: 20px;
  flex: none;
  border-radius: 5px;
  color: var(--forebrain-muted-text);
  transition: background 0.15s, color 0.15s;
}

.tool-eye:hover {
  background: var(--forebrain-brand-soft);
  color: var(--forebrain-brand-1);
}

.tool-media {
  display: block;
  width: fit-content;
  margin: 9px 11px 0;
}

.tool-media-meta {
  margin: 6px 11px 0;
  font-size: 12px;
  color: var(--forebrain-muted-text);
}
</style>
