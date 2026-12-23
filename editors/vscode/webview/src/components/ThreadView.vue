<template>
  <!-- The thread follows the turn the way the web's does: the same
       stick-to-bottom conversation, and the same way back to the latest line
       once the reader has scrolled away from it. Every turn is drawn by the
       shared ConversationTurn (plan 563), from the same turn projection the
       web page renders. -->
  <Conversation class="wv-thread" :aria-label="t('chat.threadAria')" data-testid="webview-thread">
    <ConversationContent class="wv-thread-col">
    <!-- The history the app server still owes: a quiet pulse, and its refusal
         with the same way out the web gives — try again. -->
    <div v-if="historyLoading" class="wv-thread-pulse" data-testid="thread-history-loading" aria-label="…" />

    <div v-else-if="historyError" class="forebrain-err-block" role="alert" data-testid="thread-history-error">
      <CircleAlert class="size-3.5" aria-hidden="true" />
      <div>
        {{ t('chat.historyLoadFailed') }}
        <span class="forebrain-err-s">{{ historyError }}</span>
        <button type="button" class="wv-retry" data-testid="thread-history-retry" @click="emit('retry-history')">
          {{ t('chat.retry') }}
        </button>
      </div>
    </div>

    <div v-if="messages.length || isStreaming" class="wv-thread-list">
      <template v-for="entry in entries" :key="entry.key">
        <!-- What the reader sent reads exactly as they wrote it, never as
             Markdown. A message the runtime sent on their behalf says who. -->
        <Message
          v-if="entry.kind === 'prompt'"
          :from="'user'"
          class="max-w-full overflow-visible"
        >
          <MessageContent :class="messageContentClass('user')">
            <div v-if="String(entry.message.content ?? '').trim() || entry.message.attachments?.length" class="wv-user" :data-session-anchor="isAnchorMessage(entry.message) ? '' : undefined">
              <p v-if="originLabel(entry.message.origin)" data-testid="message-origin" class="wv-user-origin">
                {{ originLabel(entry.message.origin) }}
              </p>
              <div class="wv-user-bubble">
                <div v-if="String(entry.message.content ?? '').trim()" class="whitespace-pre-wrap break-words">{{ entry.message.content }}</div>
                <UserAttachments
                  v-if="entry.message.attachments?.length"
                  :attachments="entry.message.attachments"
                  :session-id="sessionId"
                  :row-id="entry.message.rowId"
                />
              </div>
              <div class="wv-user-acts">
                <button
                  type="button"
                  class="wv-icon-btn"
                  :title="isStreaming ? t('chat.rewindBusy') : t('chat.rewind')"
                  :aria-label="t('chat.rewindAria')"
                  :disabled="isStreaming"
                  data-testid="message-rewind"
                  @click="emit('rewind', entry.message)"
                >
                  <History class="size-3.5" aria-hidden="true" />
                </button>
                <button
                  type="button"
                  class="wv-icon-btn"
                  :aria-label="t('chat.copyMessage')"
                  data-testid="message-copy"
                  @click="emit('copy-message', entry.message)"
                >
                  <Copy class="size-3.5" aria-hidden="true" />
                </button>
              </div>
            </div>
          </MessageContent>
        </Message>
        <!-- One prompt's turn: one fold of its work, its settled answer and
             the files it handed back. -->
        <Message v-else :from="'assistant'" class="max-w-full overflow-visible">
          <MessageContent :class="messageContentClass('assistant')">
            <ConversationTurn
              :turn="entry.turn"
              :live="entry.turn.live"
              :session-id="sessionId"
              :scope="scope"
              :project-root="projectRoot"
              :project-type="projectType"
              :deliverables="deliverablesOf(entry.turn)"
              :subagent-call-tasks="subagentCallTasks"
              :now="now"
              :active-agent-id="activeAgentId ?? ''"
              :can-switch-model="false"
              :can-download-deliverable="false"
              @choose="(message: ChatMessage, value: string) => emit('choose', message, value)"
              @open-doc="(tab: DocTab) => emit('open-doc', tab)"
              @open-agent="(agentId: string) => emit('open-agent', agentId)"
              @open-deliverable="(artifact: ArtifactView) => emit('open-deliverable', artifact)"
            />
          </MessageContent>
        </Message>
      </template>
    </div>
    <!-- The thread's tail still holds what no card of this conversation
         carries — the agent's questions, and the requests with no card of
         their own (an old session's rows, a gate with no card). The gates
         that belong to calls hang on their cards above. -->
    <ApprovalCard
      :anchored-action-ids="anchoredActionIds"
      @focus-composer="emit('focus-composer')"
      @open-agent="(agentId: string) => emit('open-agent', agentId)"
    />
    <!-- A send the engine refused because the conversation runs somewhere
         else: the thread says why, the words wait in the composer. -->
    <div v-if="busyNotice" class="forebrain-err-block" role="alert" data-testid="busy-notice">
      <CircleAlert class="size-3.5" aria-hidden="true" />
      <div>{{ busyNoticeText }}</div>
    </div>
    <Alert v-if="error" variant="destructive" data-testid="thread-error">
      <CircleAlert class="size-4" />
      <AlertTitle>{{ t('chat.requestFailed') }}</AlertTitle>
      <AlertDescription class="whitespace-pre-line">{{ error }}</AlertDescription>
    </Alert>
    </ConversationContent>
    <ConversationScrollButton :label="t('chat.scrollToLatest')" />
    <template #overlay>
      <SessionAnchors
        :messages="messages"
        :list-open="listOpen"
        :can-load-older="canLoadOlder"
        :loading-older="loadingOlder"
        @update:list-open="(value: boolean) => emit('update:listOpen', value)"
        @load-older="emit('load-older')"
      />
    </template>
  </Conversation>
</template>

<script setup lang="ts">
// The conversation thread: the shared conversation turn projection and the one
// ConversationTurn renderer the web page also draws (plan 563). The parent
// draws the reader's own prompts with its bubble, attachments, copy and
// rewind; everything else about a turn is the component's.
import { computed } from 'vue'
import { CircleAlert, Copy, History } from 'lucide-vue-next'
import { Alert, AlertDescription, AlertTitle } from '@repo/shadcn-vue/components/ui/alert'
import { Message, MessageContent } from '@repo/elements/message'
import { Conversation, ConversationContent, ConversationScrollButton } from '@repo/elements/conversation'
import SessionAnchors from '@/components/chat/SessionAnchors.vue'
import { isAnchorMessage } from '@/components/chat/sessionAnchors'
import ApprovalCard from '@/components/chat/ApprovalCard.vue'
import ConversationTurn from '@/components/chat/ConversationTurn.vue'
import type { ArtifactView } from '@/lib/artifacts'
import UserAttachments from '@/components/chat/UserAttachments.vue'
import type { ChatMessage, SubagentCallTaskLive, TimelineBlock } from '@/composables/useChatStream'
import type { DocTab } from '@/composables/useDocTabs'
import { createConversationTurnProjector, createTurnDeliverablesCache, type ConversationTurn as ConversationTurnModel } from '@/lib/conversationTurns'
import { formatProviderError } from '@/lib/providerError'
import { injectPendingActions } from '@/composables/providePendingActions'
import type { WorkspaceScope } from '@/lib/api'
import { currentLocale, t } from '@/locales'

const props = withDefaults(defineProps<{
  messages: ChatMessage[]
  sessionId: string | null
  isStreaming: boolean
  error: string | null
  historyLoading: boolean
  historyError: string | null
  scope: WorkspaceScope
  /** The refusal code when the conversation runs somewhere else; '' is none. */
  busyNotice?: string
  /** This conversation's delivered files, as the app server listed them. */
  sessionArtifacts: ArtifactView[]
  /** The live task bindings of the subagent calls on the line. */
  subagentCallTasks: ReadonlyMap<string, ReadonlyMap<number, SubagentCallTaskLive>>
  /** The stream's shared clock, for a running call's elapsed. */
  now: number
  /** The subagent the drawer has in front, so its row reads as here. */
  activeAgentId?: string
  /** Whether the prompt list is open (plan 548); the header's button toggles it. */
  listOpen?: boolean
  /** Whether a page of earlier prompts can be asked for. */
  canLoadOlder?: boolean
  /** Whether that earlier page is in flight. */
  loadingOlder?: boolean
  /** The run the conversation is observing now, when any (plan 563). */
  activeRunId?: string
  /** The conversation's exit-plan approval is waiting on the reader. */
  planPending?: boolean
  /** The session project's root and type: in-project paths read relative. */
  projectRoot?: string
  projectType?: string
}>(), {
  busyNotice: '',
  activeAgentId: '',
  listOpen: false,
  canLoadOlder: false,
  loadingOlder: false,
  activeRunId: '',
  planPending: false,
  projectRoot: '',
  projectType: '',
})

const emit = defineEmits<{
  (e: 'choose', message: ChatMessage, value: string): void
  (e: 'copy-message', message: ChatMessage): void
  (e: 'rewind', message: ChatMessage): void
  (e: 'retry-history'): void
  (e: 'focus-composer'): void
  (e: 'open-deliverable', artifact: ArtifactView): void
  (e: 'open-doc', tab: DocTab): void
  (e: 'open-agent', agentId: string): void
  (e: 'update:listOpen', value: boolean): void
  (e: 'load-older'): void
}>()

/** One projector per thread: unchanged turns keep their turn object (and so
 *  their fold and list state) as deltas stream in. */
const projector = createConversationTurnProjector()

const entries = computed(() => projector.project(props.messages, {
  isStreaming: props.isStreaming,
  activeRunId: props.activeRunId,
  planPending: props.planPending,
}))

/** The conversation's delivered files grouped by the run that delivered them. */
const artifactsByRun = computed(() => {
  const byRun = new Map<string, ArtifactView[]>()
  for (const artifact of props.sessionArtifacts) {
    const runId = String(artifact.runId ?? '').trim()
    if (!runId) continue
    const rows = byRun.get(runId) ?? []
    rows.push(artifact)
    byRun.set(runId, rows)
  }
  return byRun
})

const deliverablesForTurn = createTurnDeliverablesCache()
function deliverablesOf(turn: ConversationTurnModel): ArtifactView[] {
  return deliverablesForTurn(turn, {
    sessionId: props.sessionId,
    projectRoot: props.projectRoot,
    projectType: props.projectType,
    artifactsByRun: artifactsByRun.value,
  })
}

// The conversation's one pending-actions store: gates decide through the same
// loaded requests the tail surface reads (plan 138). A thread mounted outside
// a provider — a bare test harness — simply carries no gates.
const pendingActions = injectPendingActions()

/** The request a tool card is parked on: the timeline's approval block names
 *  the call the gate holds, and the store's pending list says whether it is
 *  still asking. Null on every settled call. */
function gatePendingOf(msg: ChatMessage, stepId: string) {
  if (!pendingActions) return null
  const blocks = (msg.blocks ?? []).filter((block): block is Extract<TimelineBlock, { kind: 'approval' }> => block.kind === 'approval')
  return pendingActions.pendingForStep(stepId, blocks)
}

/** The ids whose gates hang on a tool card here, so the tail's own fallback
 *  list holds every request that is not one of them. */
const anchoredActionIds = computed(() => {
  const ids = new Set<string>()
  if (!pendingActions) return ids
  for (const message of props.messages) {
    for (const block of message.blocks ?? []) {
      if (block.kind !== 'tool') continue
      const found = gatePendingOf(message, block.step.stepId)
      if (found) ids.add(found.id)
    }
  }
  return ids
})

function messageContentClass(role: string): string | undefined {
  if (role === 'user') {
    return 'gap-0 group-[.is-user]:rounded-none group-[.is-user]:bg-transparent group-[.is-user]:px-0 group-[.is-user]:py-0'
  }
  return 'w-full min-w-0 max-w-full overflow-visible break-words gap-[10px] text-[13px] leading-[1.55] [&_pre]:max-w-full [&_pre]:overflow-x-auto [&_table]:block [&_table]:max-w-full [&_table]:overflow-x-auto'
}

function originLabel(origin?: string): string {
  if (origin === 'heartbeat') return t('chat.originHeartbeat')
  if (origin === 'cron') return t('chat.originCron')
  return ''
}

const busyNoticeText = computed(() =>
  props.busyNotice ? (formatProviderError({ code: props.busyNotice }, currentLocale.value) ?? '') : '')
</script>

<style scoped>
.wv-thread {
  min-height: 0;
}
/* The panel's assistant answer reads tighter than the web page's 15px/1.78
   .turn-answer: match the thread's 13px scale, and clear the paragraph
   margin inside list items that main.css's paragraph rule otherwise keeps. */
.wv-thread :deep(.turn-answer) {
  font-size: 13px;
  line-height: 1.5;
}
.wv-thread :deep(.turn-answer [data-stream-markdown="paragraph"]),
.wv-thread :deep(.turn-answer > [data-stream-markdown="unordered-list"]),
.wv-thread :deep(.turn-answer > [data-stream-markdown="ordered-list"]),
.wv-thread :deep(.turn-answer > [data-stream-markdown="task-list"]) {
  margin-bottom: 0.5em;
}
.wv-thread :deep(.turn-answer [data-stream-markdown="list-item"] > [data-stream-markdown="paragraph"]),
.wv-thread :deep(.turn-answer > :last-child) {
  margin-bottom: 0;
}
.wv-thread :deep(.turn-answer [data-stream-markdown="list-item"]) {
  padding-block: 0.06em;
}
.wv-thread-col {
  display: flex;
  flex-direction: column;
  gap: 16px;
  padding: 12px 14px 8px;
}
/* A wide panel keeps room for the anchor rail on the thread's left edge
   (plan 548); a narrow side bar hides the rail and keeps the original inset. */
@media (min-width: 900px) {
  .wv-thread-col {
    padding-left: 34px;
  }
}
.wv-thread-list {
  display: flex;
  flex-direction: column;
  gap: 16px;
}
.wv-thread-state {
  color: var(--forebrain-muted-text);
  font-size: 12px;
  padding: 8px 2px;
}
.wv-thread-pulse {
  width: 22px;
  height: 6px;
  border-radius: 3px;
  background: var(--forebrain-divider);
  animation: wv-pulse 1.2s ease-in-out infinite;
}
@keyframes wv-pulse {
  50% { opacity: 0.35; }
}
@media (prefers-reduced-motion: reduce) {
  .wv-thread-pulse { animation: none; }
}
.wv-user {
  position: relative;
}
.wv-user-origin {
  margin: 0 0 2px;
  font-size: 11px;
  color: var(--forebrain-muted-text);
}
.wv-user-bubble {
  background: var(--forebrain-bg-alt);
  border: 1px solid var(--forebrain-divider);
  border-radius: 0.5rem;
  padding: 8px 12px;
  font-size: 13px;
  line-height: 1.55;
  display: flex;
  flex-direction: column;
  gap: 6px;
}
.wv-user-acts {
  position: absolute;
  right: 0;
  bottom: -20px;
  display: none;
}
.wv-user:hover .wv-user-acts,
.wv-user-acts:focus-within {
  display: inline-flex;
  gap: 4px;
}
.wv-icon-btn {
  display: inline-grid;
  place-items: center;
  width: 22px;
  height: 22px;
  border-radius: 5px;
  border: 1px solid var(--forebrain-divider);
  background: var(--forebrain-surface);
  color: var(--forebrain-text-2);
  cursor: pointer;
}
.wv-retry {
  border: 0;
  background: none;
  color: var(--forebrain-brand-1);
  cursor: pointer;
  font: inherit;
  padding: 0;
  text-decoration: underline;
}
</style>
