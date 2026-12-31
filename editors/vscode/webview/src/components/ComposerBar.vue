<template>
  <div class="wv-composer" data-testid="webview-composer">
    <!-- The run's own state, where the terminal draws it: above the queue
         preview and the composer, gone the moment the run ends. -->
    <RunStatusLine v-if="runLine" data-testid="run-status-line" class="wv-runline" :label="runLine.label" :reason="runLine.reason" :plan="runLine.plan" />
    <div v-if="composerNotice" data-testid="composer-notice">
      <Alert variant="destructive">
        <CircleAlert class="size-4" />
        <AlertTitle>{{ composerNotice.title }}</AlertTitle>
        <AlertDescription class="whitespace-pre-line">{{ composerNoticeDetail }}</AlertDescription>
      </Alert>
    </div>
    <!-- A peer message waiting for the person: the one thing above the
         composer that is a question rather than a notice. -->
    <PeerHeldBanner
      v-if="heldPeer"
      :held="heldPeer"
      @release="(row: PeerHeldRow) => emit('peer-release', row)"
      @deny="(row: PeerHeldRow) => emit('peer-deny', row)"
      @settled="(row: PeerHeldRow) => emit('peer-settled', row)"
    />
    <!-- A spent usage limit the runtime will clear on its own: the wait is
         said, and typing in the composer cancels it. -->
    <AutoContinueBanner :state="autoContinue" @cancel="emit('escape')" />
    <!-- The conversation's background processes still running (plan 654):
         the same notice the web chat draws, opening the processes page. -->
    <BackgroundProcessesBanner :processes="backgroundProcesses" @view="emit('view-processes')" />
    <div class="wv-composer-relative">
      <PendingInputQueuePopover
        :preview="pendingInputPreview"
        @edit-last-queued="emit('edit-last-queued')"
        @interrupt-run="emit('interrupt-run')"
      />
      <PromptInputProvider :max-files="maxFiles" accept="image/*,application/pdf" @submit="onSubmit">
        <PromptInput
          multiple
          global-drop
          class="w-full [&_[data-slot=input-group]]:rounded-xl [&_[data-slot=input-group]]:border-[var(--forebrain-divider-strong)] [&_[data-slot=input-group]]:bg-[var(--forebrain-surface)] [&_[data-slot=input-group]]:shadow-none [&_[data-slot=input-group]]:ring-0 [&_[data-slot=input-group]]:has-[[data-slot=input-group-control]:focus]:border-[var(--forebrain-brand-1)] [&_[data-slot=input-group]]:has-[[data-slot=input-group-control]:focus-visible]:border-[var(--forebrain-brand-1)] [&_[data-slot=input-group]]:has-[[data-slot=input-group-control]:focus]:ring-2 [&_[data-slot=input-group]]:has-[[data-slot=input-group-control]:focus-visible]:ring-2 [&_[data-slot=input-group]]:has-[[data-slot=input-group-control]:focus]:ring-[var(--forebrain-brand-1)]/20 [&_[data-slot=input-group]]:has-[[data-slot=input-group-control]:focus-visible]:ring-[var(--forebrain-brand-1)]/20"
          :class="composerLocked ? 'wv-composer-locked' : ''"
        >
          <!-- The window's own folder is the project, and the Explorer beside
               this panel already names it: a locked window draws no pill. -->
          <PromptInputHeader v-if="freshChat && projectPillVisible" class="wv-ctop">
            <ProjectPill
              ref="pillRef"
              :projects="projects"
              :selected="target"
              :invalid="pillInvalid"
              @select="(next: ProjectTarget) => emit('pick-target', next)"
              @browse="emit('browse-folder')"
            />
          </PromptInputHeader>
          <PromptInputBody>
            <ForebrainPromptTextarea
              ref="promptRef"
              :enter-behavior="enterBehavior"
              :placeholder="placeholder"
              :bots="availableBots"
              :bots-fetch-done="botsFetchDone"
              :during-run="isStreaming"
              :queue-visible="queueVisible"
              :suggestion="suggestion"
              :disabled="composerLocked"
              :scope="scope"
              attach-save
              @queue-follow-up="emit('queue-follow-up')"
              @edit-last-queued="emit('edit-last-queued')"
              @interrupt-run="emit('interrupt-run')"
              @suggestion-accepted="emit('suggestion-accepted')"
              @typed="emit('typed')"
              @escape="emit('escape')"
              @files-picked="(files: PickedFile[]) => emit('files-picked', files)"
            />
          </PromptInputBody>
          <PromptInputFooter class="wv-composer-footer px-2! pb-2! flex-wrap">
            <div class="flex min-w-0 flex-1 flex-wrap items-center gap-2">
              <ComposerPlusMenu
                ref="composerPlusRef"
                :disabled="composerLocked"
                :side-questions="sideQuestions"
                :mode="mode"
                :mode-disabled="isStreaming || composerLocked"
                :session-id="sessionId"
                @insert="(text: string) => emit('insert-plus', text)"
                @select-mode="(next: string) => emit('select-mode', next)"
              />
              <!-- The session's todos, toggled in place: the panel's own
                   checklist, not a native tree. An unacknowledged update
                   hangs an unread badge on the chip. -->
              <button
                v-if="todoTotal > 0"
                type="button"
                class="wv-todo-chip"
                :class="{ 'wv-todo-chip--on': todosOpen }"
                data-testid="todos-toggle"
                :aria-expanded="todosOpen"
                aria-controls="forebrain-todos"
                :aria-label="todoUnread ? t('chat.todoChipUnread', { unread: todoUnread }) : t('chat.todos')"
                @click="emit('toggle-todos')"
              >
                {{ t('chat.todos') }}<span class="wv-todo-chip-n">{{ todoCountText }}</span>
                <span v-if="todoUnread" class="wv-todo-chip-badge" data-testid="todos-badge">{{ todoUnread }}</span>
              </button>
            </div>
            <div class="flex flex-wrap items-center gap-2">
              <SessionRateReadout :rate="sessionOutputRate" />
              <ContextRing v-if="contextUsedPercent != null" :percent="contextUsedPercent ?? 0" @open="emit('open-context')" />
              <ModelChip
                :session-id="sessionId ?? ''"
                :selection="sessionModelData"
                :options="sessionModelData?.options ?? []"
                :disabled="composerLocked || !sessionModelData"
                :compact="compact"
                hover-effort
                @saved="emit('model-saved')"
                @pick="(option: SessionModelOption, effort?: string) => emit('pick-model', option, effort)"
              />
              <EffortChip
                v-if="!sessionModelData || sessionEfforts.length"
                :effort="sessionModelData?.effort ?? ''"
                :efforts="sessionEfforts"
                :default-effort="sessionDefaultEffort"
                :disabled="composerLocked || !sessionModelData"
                @select="(next: string) => emit('select-effort', next)"
              />
              <!-- The conversation's memory recall, read-only: drawn only when
                   memory was recalled — from the first turn's first output,
                   where the engine's own injection is on disk — its footer
                   leaves for the settings tab's Memories page (plan 588). -->
              <MemoryRecallChip
                :session-id="sessionId"
                :running="isStreaming"
                :output-started="runtimeStatus.firstTokenMs != null"
                surface="vscode"
                @manage-memory="emit('manage-memory')"
              />
              <PeerTreeChip />
              <PromptInputSubmit
                :status="submitStatus"
                :disabled="composerLocked"
                class="wv-send"
                :label="submitLabel"
                @stop="emit('stop')"
              />
            </div>
          </PromptInputFooter>
        </PromptInput>
      </PromptInputProvider>
    </div>
  </div>
</template>

<script setup lang="ts">
// The composer, assembled from the same chips and the same textarea the
// web's composer is: the bar keeps its shape from the first frame, every
// chip draws whether or not its data has landed, and the send button carries
// both of its jobs. What the panel omits is what its steps own — the
// approval gate, the plan dock, the todo chip.
import { computed, ref } from 'vue'
import { CircleAlert } from 'lucide-vue-next'
import { Alert, AlertDescription, AlertTitle } from '@repo/shadcn-vue/components/ui/alert'
import {
  PromptInput,
  PromptInputBody,
  PromptInputFooter,
  PromptInputHeader,
  PromptInputProvider,
  PromptInputSubmit,
} from '@repo/elements/prompt-input'
import { formatProviderError } from '@/lib/providerError'
import {
  formatRuntimeStatusLabel,
  formatTransportRetryLine,
  type PendingInputPreview,
  type RuntimeStatus,
} from '@/composables/useChatStream'
import AutoContinueBanner from '@/components/chat/AutoContinueBanner.vue'
import BackgroundProcessesBanner from '@/components/chat/BackgroundProcessesBanner.vue'
import ComposerPlusMenu from '@/components/chat/ComposerPlusMenu.vue'
import PeerHeldBanner from '@/components/chat/PeerHeldBanner.vue'
import PeerTreeChip from '@/components/chat/PeerTreeChip.vue'
import type { PeerHeldRow, ProcessRecord } from '@/lib/api'
import type { AutoContinueState } from '@/lib/autoContinue'
import ContextRing from '@/components/chat/ContextRing.vue'
import SessionRateReadout from '@/components/chat/SessionRateReadout.vue'
import EffortChip from '@/components/chat/EffortChip.vue'
import MemoryRecallChip from '@/components/chat/MemoryRecallChip.vue'
import ModelChip from '@/components/chat/ModelChip.vue'
import ProjectPill from '@/components/chat/ProjectPill.vue'
import RunStatusLine from '@/components/chat/RunStatusLine.vue'
import ForebrainPromptTextarea, { type BotOption } from '@/components/ForebrainPromptTextarea.vue'
import PendingInputQueuePopover from '@/components/PendingInputQueuePopover.vue'
import type { ProjectRecord, SessionModelOption, SessionModelResponse, WorkspaceScope } from '@/lib/api'
import type { ProjectTarget } from '@/lib/projectTarget'
import type { ComposerSubmission, PickedFile } from '@/lib/composerSubmission'
import { useI18n } from '@/locales'

const { t } = useI18n()

const props = withDefaults(defineProps<{
  sessionId: string | null
  mode: string
  isStreaming: boolean
  composerLocked: boolean
  placeholder: string
  submitLabel: string
  submitStatus: 'ready' | 'streaming'
  sessionModelData: SessionModelResponse | null
  sessionEfforts: string[]
  sessionDefaultEffort: string
  scope: WorkspaceScope
  suggestion: string | null
  queueVisible: boolean
  pendingInputPreview: PendingInputPreview
  availableBots: BotOption[]
  botsFetchDone: boolean
  contextUsedPercent: number | null
  sessionOutputRate?: number | null
  composerNotice: { title: string; detail: string; detailCode?: string } | null
  freshChat: boolean
  /** Enter sends or inserts a newline; undefined keeps the shared default. */
  enterBehavior?: 'send' | 'newline'
  projects: ProjectRecord[]
  target: ProjectTarget | null
  /** Locked to this window's folder: the pill names it and offers no chooser. */
  targetLocked?: boolean
  pillInvalid: boolean
  runtimeStatus: RuntimeStatus
  /** The usage-limit continuation the composer's typing cancels. */
  autoContinue?: AutoContinueState | null
  /** The conversation's running background processes (plan 654). */
  backgroundProcesses?: ProcessRecord[]
  /** The oldest peer letter waiting to be released, if one is. */
  heldPeer?: PeerHeldRow | null
  /** The session's todo chip: the counts and the unacknowledged updates. */
  todoCountText?: string
  todoTotal?: number
  todoUnread?: number
  todosOpen?: boolean
  /** A drawer is open beside the thread: the chips read compact. */
  compact?: boolean
  /** This composer has the shared /btw panel mounted beside it. */
  sideQuestions?: boolean
}>(), {
  autoContinue: null,
  backgroundProcesses: () => [],
  heldPeer: null,
  todoCountText: '0/0',
  todoTotal: 0,
  todoUnread: 0,
  todosOpen: false,
  compact: false,
  sessionOutputRate: null,
})

const emit = defineEmits<{
  (e: 'send', message: { text: string }): void
  (e: 'stop'): void
  (e: 'select-mode', mode: string): void
  (e: 'select-effort', effort: string): void
  (e: 'pick-model', option: SessionModelOption, effort?: string): void
  (e: 'model-saved'): void
  (e: 'files-picked', files: PickedFile[]): void
  (e: 'queue-follow-up'): void
  (e: 'edit-last-queued'): void
  (e: 'interrupt-run'): void
  (e: 'typed'): void
  (e: 'escape'): void
  (e: 'suggestion-accepted'): void
  (e: 'insert-plus', text: string): void
  (e: 'pick-target', target: ProjectTarget): void
  (e: 'browse-folder'): void
  (e: 'toggle-todos'): void
  (e: 'open-context'): void
  /** The recall popover's Manage memory link: the settings tab's Memories page. */
  (e: 'manage-memory'): void
  (e: 'peer-release', held: PeerHeldRow): void
  (e: 'peer-deny', held: PeerHeldRow): void
  (e: 'peer-settled', held: PeerHeldRow): void
  /** The background-process banner's View button: the processes page. */
  (e: 'view-processes'): void
}>()

const promptRef = ref<InstanceType<typeof ForebrainPromptTextarea> | null>(null)
const pillRef = ref<InstanceType<typeof ProjectPill> | null>(null)
const composerPlusRef = ref<InstanceType<typeof ComposerPlusMenu> | null>(null)

const maxFiles = 10
const composerNoticeDetail = computed(() => {
  const notice = props.composerNotice
  if (!notice) return ''
  const code = notice.detailCode?.trim()
  return (code ? formatProviderError({ code }) : null) ?? notice.detail
})

/**
 * Whether the fresh chat draws its project pill at all. A window whose folder
 * is already the project has nothing to pick, and the pill would only repeat
 * the Explorer's own title — so it is gone there, resolved or not. It stays
 * where it is the only way to choose: a window with no folder open.
 */
const projectPillVisible = computed(() => !props.targetLocked)

/** The run line above the composer: state and checklist — or the transport
 *  retry's countdown when the link is down. */
const runLine = computed(() => {
  const status = props.runtimeStatus
  if (!status || status.kind === 'idle') return null
  if (status.retry) {
    void status.elapsedMs
    return { ...formatTransportRetryLine(status.retry, t), plan: undefined }
  }
  const { label, plan } = formatRuntimeStatusLabel(status, t)
  if (!label) return null
  return { reason: undefined, label, plan }
})

function onSubmit(message: { text: string; files?: unknown[] }) {
  emit('send', { text: message.text ?? '' })
}

defineExpose({
  restoreSubmission: (submission: ComposerSubmission, unsentFiles?: File[]) =>
    promptRef.value?.restoreSubmission(submission, unsentFiles),
  takeAttached: () => promptRef.value?.takeAttached() ?? { attachments: [], mentionImages: [] },
  hasAttached: () => promptRef.value?.hasAttached() ?? false,
  addUploaded: (attachments: Parameters<NonNullable<typeof promptRef.value>['addUploaded']>[0]) =>
    promptRef.value?.addUploaded(attachments),
  focus: () => promptRef.value?.focus(),
  focusPill: () => pillRef.value?.focus(),
  /** A workspace path the workbench's tree handed over: the shared engine
   *  attaches an image and names anything else, exactly as the @ menu does. */
  insertWorkspacePath: (path: string) => promptRef.value?.insertWorkspacePath(path),
  /** What a new chat's approval preset was set to, so its first send can
   *  write it onto the conversation it opens. Taking it clears the draft. */
  takeDraftPreset: () => composerPlusRef.value?.takeDraft() ?? null,
})
</script>

<style scoped>
.wv-composer {
  flex: none;
  padding: 6px 10px 10px;
  border-top: 1px solid var(--forebrain-divider);
  background: var(--forebrain-bg);
  display: flex;
  flex-direction: column;
  gap: 6px;
}
.wv-composer-relative {
  position: relative;
}
/* The message reads at the panel's own body size, not the web app's: the
   shared textarea draws 16px until `md:text-sm` steps it down on a wide
   viewport, and a panel this narrow never gets there. The placeholder stays a
   note under it — a note, not a line of the message (owner 2026-11-28/29). */
.wv-composer :deep(textarea) {
  font-size: 13px;
}
.wv-composer :deep(textarea::placeholder) {
  font-size: 12.5px;
}
/* The argument hint is drawn over the text as a second copy of it: it takes
   the same size, or a half-typed slash command sits at two sizes at once. */
.wv-composer :deep([data-testid="composer-argument-hint"]) {
  font-size: 13px;
}
/* Skill chips are drawn by the shared composer's mirror layer: keep its text
   metrics in step with the 13px textarea so the hidden raw token and the chip
   sit on the same baseline. */
.wv-composer :deep([data-testid="composer-skill-mirror"]) {
  font-size: 13px;
}
/* The composer's chips draw at the web app's 30px/12px, which a wide view can
   carry and this bar cannot: they outgrow the text they sit under. One step
   down for every chip keeps the row one weight (owner 2026-11-29). The "+"
   is not a chip: it keeps the prototype's 28px square and 16px mark. */
.wv-composer :deep(.forebrain-chip-btn:not(.forebrain-plus-btn)) {
  height: 26px;
  padding: 0 8px;
  gap: 5px;
  font-size: 11.5px;
}
.wv-composer :deep(.forebrain-chip-btn:not(.forebrain-plus-btn) svg.lucide) {
  width: 12px;
  height: 12px;
}
.wv-composer :deep(.forebrain-chip-btn:not(.forebrain-plus-btn) .forebrain-chip-caret) {
  width: 11px;
  height: 11px;
}
/* The send button is the row's last control and steps down with it. It is a
   shadcn button (`size-8`, 32px), not a chip, so nothing above reached it and
   it stood 6px taller than every control beside it. One size for the row: the
   chips' 26px, its arrow a step under theirs (owner 2026-11-30). */
.wv-composer :deep(.wv-send) {
  width: 26px;
  height: 26px;
  border-radius: 6px;
}
.wv-composer :deep(.wv-send svg) {
  width: 14px;
  height: 14px;
}
.wv-runline {
  padding: 0 2px;
}
.wv-ctop {
  padding: 8px 10px 0;
}
.wv-composer-locked {
  opacity: 0.6;
  pointer-events: none;
}
.wv-todo-chip {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  border: 1px solid var(--forebrain-divider);
  border-radius: 999px;
  background: var(--forebrain-surface);
  color: var(--forebrain-text-2);
  font-size: 11px;
  padding: 3px 8px;
  cursor: pointer;
  position: relative;
}
.wv-todo-chip--on {
  border-color: var(--forebrain-brand-1);
  color: var(--forebrain-brand-1);
}
.wv-todo-chip-n {
  font-family: var(--forebrain-mono-font);
  font-size: 10px;
}
.wv-todo-chip-badge {
  position: absolute;
  top: -6px;
  right: -6px;
  min-width: 14px;
  height: 14px;
  border-radius: 7px;
  background: var(--forebrain-brand-1);
  color: var(--forebrain-on-brand);
  font-size: 9px;
  line-height: 14px;
  text-align: center;
  padding: 0 3px;
  animation: wv-badge-pulse 1.6s ease-in-out infinite;
}
@keyframes wv-badge-pulse {
  50% { transform: scale(1.12); opacity: 0.85; }
}
@media (prefers-reduced-motion: reduce) {
  .wv-todo-chip-badge { animation: none; }
}
</style>
