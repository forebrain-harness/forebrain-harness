<template>
  <!-- One conversation turn (plan 563): the work behind one activity fold, the
       answer it settles on in the reader's own column, then the files it
       delivered. Both the web page and the VS Code panel render this component
       from the shared turn projection, so a turn reads the same on either. -->
  <div class="conversation-turn" :data-turn-key="turn.key">
    <div v-if="turn.segments.length" class="msg-blocks">
      <template v-for="(seg, segIdx) in turn.segments" :key="`${turn.key}-seg-${segIdx}`">
        <ActivityFold v-if="seg.kind === 'fold'" :line="workedLine" :state="foldState">
          <template v-for="(run, runIdx) in seg.runs" :key="`${turn.key}-seg-${segIdx}-run-${runIdx}`">
            <ActivityLine v-if="run.line">
              <template v-for="activity in run.items" :key="activity.key">
                <template v-if="activity !== seg.answer">
                  <!-- A wrapped timeline block keeps its card exactly as before. -->
                  <template v-if="activity.kind === 'block'">
                    <ActivityStep v-if="activity.block.kind === 'thinking'" node="think">
                      <ThinkingCard :block="activity.block" />
                    </ActivityStep>
                    <ActivityStep v-else-if="activity.block.kind === 'assistant'" node="say" class="al-say">
                      <MessageResponse :content="activity.block.text" />
                    </ActivityStep>
                    <ActivityStep
                      v-else-if="activity.block.kind === 'tool' && !activity.block.step.subagentCall"
                      :node="{ status: statusOf(activity.block.step) }"
                    >
                      <ToolCallCard
                        :step="activity.block.step"
                        :scope="scope"
                        :default-open="false"
                        :pending-action="gatePendingOf(activity.message, activity.block.step.stepId)"
                        @open-doc="(tab: DocTab) => emit('open-doc', tab)"
                        @open-agent="(agentId: string) => emit('open-agent', agentId)"
                      />
                    </ActivityStep>
                    <ActivityStep v-else-if="activity.block.kind === 'tool'" node="subagent">
                      <SubagentCallCard
                        :step="activity.block.step"
                        :live="subagentCallTasks.get(activity.block.step.stepId)"
                        :now="now"
                        :active-agent-id="activeAgentId"
                        @open="(agentId: string) => emit('open-agent', agentId)"
                      />
                    </ActivityStep>
                    <ActivityStep v-else-if="activity.block.kind === 'subagent'" node="subagent">
                      <SubagentCallCard
                        :step="activity.block.step"
                        :live="subagentCallTasks.get(activity.block.stepId)"
                        :now="now"
                        :active-agent-id="activeAgentId"
                        @open="(agentId: string) => emit('open-agent', agentId)"
                      />
                    </ActivityStep>
                    <ActivityStep v-else-if="activity.block.kind === 'approval'" :node="null">
                      <ApprovalCard :block="activity.block" @open-agent="(agentId: string) => emit('open-agent', agentId)" />
                    </ActivityStep>
                    <ActivityStep v-else-if="activity.block.kind === 'plan'" node="todo">
                      <PlanUpdateCard :plan="activity.block.plan" />
                    </ActivityStep>
                    <ActivityStep v-else-if="activity.block.kind === 'error'" :node="{ status: 'error' }">
                      <RunErrorBlock
                        :text="activity.block.text"
                        :detail="activity.block.detail"
                        :session="sessionId ?? ''"
                        :started-at="activity.message.runStartedAt"
                        :at="failedAtOf(activity.message)"
                      />
                    </ActivityStep>
                    <ActivityStep v-else-if="activity.block.kind === 'compaction'" :node="null">
                      <CompactionCard :data="activity.block.compaction" />
                    </ActivityStep>
                    <ActivityStep v-else-if="activity.block.kind === 'goal'" :node="null">
                      <GoalLine :goal="activity.block.goal" @open-check="(agentId: string) => emit('open-agent', agentId)" />
                    </ActivityStep>
                    <!-- A gate block anchors its records and draws nothing. -->
                  </template>
                  <ActivityStep v-else-if="activity.kind === 'execution-plan'" node="todo">
                    <ExecutionPlanCard :plan="activity.plan" :block-id="activity.key" />
                  </ActivityStep>
                  <ActivityStep v-else-if="activity.kind === 'plan-update'" node="todo">
                    <PlanUpdateCard :plan="activity.plan" />
                  </ActivityStep>
                  <ActivityPeerStep
                    v-else-if="activity.kind === 'peer'"
                    :from-name="activity.message.peerFromName"
                    :mark="activity.message.peerMark"
                    :tone="activity.message.peerTone"
                    :body="activity.message.peerBody"
                    :content="activity.message.content"
                    :kind="peerKindOf(peerDirectory, activity.message.peerFromName)"
                    :same-tree="peerSameTreeOf(peerDirectory, activity.message.peerFromName)"
                    :created-at="activity.message.createdAt"
                    :landing-id="String(activity.message.id ?? '').startsWith('peer-landing-') ? activity.message.id : undefined"
                  />
                  <ActivityStep v-else-if="activity.kind === 'peer-delivery'" :node="null">
                    <PeerDeliveryCard :receipts="activity.message.peerReceipts ?? []" />
                  </ActivityStep>
                  <ActivityProcessStep
                    v-else-if="activity.kind === 'process-exit'"
                    :body="activity.message.processExitBody ?? ''"
                    :failed="activity.message.processExitFailed === true"
                    :exit-code="activity.message.processExitCode"
                    :exit-signal="activity.message.processExitSignal"
                  />
                  <!-- A UI-only notice: a slash command's reply, a picker, or the
                       quiet lifecycle line a cancelled run's placeholder becomes. -->
                  <ActivityStep v-else-if="activity.kind === 'notice'" :node="null">
                    <div v-if="activity.message.role === 'notice'" class="turn-notice" data-testid="thread-notice">
                      <template v-if="activity.message.content">{{ activity.message.content }}</template>
                      <SlashPickerCard
                        v-if="activity.message.picker"
                        :class="activity.message.content ? 'mt-3 whitespace-normal' : 'whitespace-normal'"
                        :picker="activity.message.picker"
                        :picked="activity.message.picked"
                        @choose="(value: string) => emit('choose', activity.message, value)"
                      />
                    </div>
                    <div v-else class="turn-notice-lifecycle" data-testid="turn-lifecycle-notice">{{ activity.text }}</div>
                  </ActivityStep>
                  <ActivityStep v-else-if="activity.kind === 'image-refusal'" :node="null">
                    <div
                      class="forebrain-err-block"
                      role="alert"
                      data-testid="image-refused-notice"
                      :data-image-refusal-kind="imageRefusalKind(activity.message)"
                    >
                      <ImageOff class="size-3.5" aria-hidden="true" />
                      <div>
                        <b>{{ activity.message.imageRefusal?.modelName || activity.message.imageRefusal?.model || '' }}</b>
                        {{ t(imageRefusalSentence(activity.message)) }}
                        <span v-if="canSwitchModel" class="forebrain-err-s">
                          {{ t('chat.imageRefusedRecover') }}
                          <button type="button" class="turn-switch" data-testid="image-refused-switch" @click="emit('switch-model')">
                            {{ t('chat.imageRefusedSwitch') }}
                          </button>
                        </span>
                      </div>
                    </div>
                  </ActivityStep>
                  <ActivityStep v-else-if="activity.kind === 'turn-diff'" :node="null">
                    <DiffView
                      :files="activity.message.turnDiffs ?? []"
                      :summary="t('chat.turnDiffs')"
                      :total-lines="diffTotalLines(activity.message)"
                      :root="projectRoot"
                    />
                  </ActivityStep>
                </template>
              </template>
            </ActivityLine>
          </template>
        </ActivityFold>
        <!-- The settled answer: the turn's last words, at full weight. -->
        <MessageResponse
          v-else-if="seg.kind === 'answer' && seg.block.kind === 'block' && seg.block.block.kind === 'assistant'"
          class="turn-answer"
          :content="seg.block.block.text"
        />
      </template>
    </div>
    <!-- The files the turn delivered: one group after the turn's last words. -->
    <ArtifactList
      v-if="deliverables.length"
      :artifacts="deliverables"
      :label="deliverableLabel"
      :can-download="canDownloadDeliverable"
      @preview="(artifact: ArtifactView) => emit('open-deliverable', artifact)"
    />
  </div>
</template>

<script setup lang="ts">
/**
 * ConversationTurn is the one renderer of a conversation turn (plan 563): the
 * web page and the VS Code panel both draw their turns through it from the
 * shared projection in lib/conversationTurns. It owns the fold's state, the
 * activity line's cards, the answer and the delivery group, and reads the
 * pending-actions and peer-directory stores the same way every card under the
 * page does.
 */
import { computed } from 'vue'
import { ImageOff } from 'lucide-vue-next'
import { MessageResponse } from '@repo/elements/message'
import ActivityFold, { type FoldState } from '@/components/chat/ActivityFold.vue'
import ActivityLine from '@/components/chat/ActivityLine.vue'
import ActivityPeerStep from '@/components/chat/ActivityPeerStep.vue'
import ActivityProcessStep from '@/components/chat/ActivityProcessStep.vue'
import ActivityStep from '@/components/chat/ActivityStep.vue'
import ApprovalCard from '@/components/chat/ApprovalCard.vue'
import ArtifactList from '@/components/chat/ArtifactList.vue'
import CompactionCard from '@/components/chat/CompactionCard.vue'
import DiffView from '@/components/DiffView.vue'
import ExecutionPlanCard from '@/components/chat/ExecutionPlanCard.vue'
import GoalLine from '@/components/chat/GoalLine.vue'
import PeerDeliveryCard from '@/components/chat/PeerDeliveryCard.vue'
import PlanUpdateCard from '@/components/chat/PlanUpdateCard.vue'
import RunErrorBlock from '@/components/chat/RunErrorBlock.vue'
import SlashPickerCard from '@/components/chat/SlashPickerCard.vue'
import SubagentCallCard from '@/components/chat/SubagentCallCard.vue'
import ThinkingCard from '@/components/chat/ThinkingCard.vue'
import ToolCallCard, { statusOf } from '@/components/chat/ToolCallCard.vue'
import type { ArtifactView } from '@/lib/artifacts'
import type { DocTab } from '@/composables/useDocTabs'
import type { WorkspaceScope } from '@/lib/api'
import {
  workedLineOf,
  type ChatMessage,
  type SubagentCallTaskLive,
  type TimelineBlock,
  type WorkedLine,
} from '@/composables/useChatStream'
import type { ConversationTurn } from '@/lib/conversationTurns'
import { injectPeerDirectory, peerKindOf, peerSameTreeOf } from '@/composables/providePeerDirectory'
import { injectPendingActions } from '@/composables/providePendingActions'
import { useI18n } from '@/locales'

const props = withDefaults(defineProps<{
  turn: ConversationTurn
  /** The turn is the one live now (its fold runs, waits or shows a failure open). */
  live: boolean
  sessionId: string | null
  scope: WorkspaceScope
  /** The conversation project's root, so in-project paths read relative. */
  projectRoot?: string
  projectType?: string
  /** The turn's delivered files, computed once by the parent. */
  deliverables: ArtifactView[]
  subagentCallTasks: ReadonlyMap<string, ReadonlyMap<number, SubagentCallTaskLive>>
  now: number
  activeAgentId?: string
  /** Whether the surface may open this conversation's model menu (web only). */
  canSwitchModel?: boolean
  /** Whether deliverable rows offer a download link (false on local VS Code). */
  canDownloadDeliverable?: boolean
}>(), {
  projectRoot: '',
  projectType: '',
  activeAgentId: '',
  canSwitchModel: false,
  canDownloadDeliverable: true,
})

const emit = defineEmits<{
  (e: 'choose', message: ChatMessage, value: string): void
  (e: 'open-doc', tab: DocTab): void
  (e: 'open-agent', agentId: string): void
  (e: 'open-deliverable', artifact: ArtifactView): void
  (e: 'switch-model'): void
}>()

const { t } = useI18n()
// The conversation's stores, injected the way every card under the page reads
// them; a turn mounted outside a provider (a bare harness) simply has none.
const pendingActions = injectPendingActions()
const peerDirectory = injectPeerDirectory()

/** The request a tool card is parked on, through the conversation's one store. */
function gatePendingOf(message: ChatMessage, stepId: string) {
  if (!pendingActions) return null
  const blocks = (message.blocks ?? []).filter((block): block is Extract<TimelineBlock, { kind: 'approval' }> => block.kind === 'approval')
  return pendingActions.pendingForStep(stepId, blocks)
}

const hasPendingGate = computed(() => props.turn.messages.some((message) =>
  (message.blocks ?? []).some((block) => block.kind === 'tool' && Boolean(gatePendingOf(message, block.step.stepId)))))

/** A picker waiting for the reader's choice is a pending decision too. */
const hasUnansweredPicker = computed(() => props.turn.activities.some((activity) =>
  activity.kind === 'notice' && Boolean(activity.message.picker) && !activity.message.picked))

/** A refusal the conversation cannot get past: the model will not take the image. */
function imageRefusalIsError(message: ChatMessage): boolean {
  const kind = message.imageRefusal?.kind ?? 'unsupported'
  return kind === 'unsupported' || kind === 'remembered'
}

const hasRefusalError = computed(() => props.turn.activities.some((activity) =>
  activity.kind === 'image-refusal' && imageRefusalIsError(activity.message)))

/** What the turn is doing now: a pending decision outranks a failure, which
 *  outranks the live run. A settled turn is done and folds away. */
const foldState = computed<FoldState>(() => {
  if (props.turn.planPendingForTurn || hasPendingGate.value || hasUnansweredPicker.value) return 'awaiting'
  if (props.turn.failed || hasRefusalError.value) return 'error'
  if (props.live || props.turn.live) return 'running'
  return 'done'
})

/** The fold's handle is the latest assistant message's own worked line. */
const workedLine = computed<WorkedLine>(() =>
  props.turn.answerOwner ? workedLineOf(props.turn.answerOwner, t) : { label: '' })

const deliverableLabel = computed(() => {
  const rows = props.deliverables
  if (!rows.length) return ''
  return rows.every((row) => row.origin === 'plan') ? t('chat.artifactPlanGroup') : t('chat.artifactGroup')
})

function diffTotalLines(message: ChatMessage): number {
  return (message.turnDiffs ?? []).reduce((sum, diff) => sum + (diff.added ?? 0) + (diff.deleted ?? 0), 0)
}

function failedAtOf(message: ChatMessage): number {
  const finished = message.runFinishedAt ? Date.parse(message.runFinishedAt) : Number.NaN
  if (!Number.isNaN(finished)) return finished
  return message.createdAt ?? Date.now()
}

function imageRefusalKind(message: { imageRefusal?: { kind?: 'unsupported' | 'rejected' | 'remembered' } }): string {
  return message.imageRefusal?.kind ?? 'unsupported'
}

function imageRefusalSentence(message: { imageRefusal?: { kind?: 'unsupported' | 'rejected' | 'remembered' } }): 'chat.imageRefusedLine' | 'chat.imageRejectedNow' | 'chat.imageRejectedRemembered' {
  switch (message.imageRefusal?.kind ?? 'unsupported') {
    case 'rejected':
      return 'chat.imageRejectedNow'
    case 'remembered':
      return 'chat.imageRejectedRemembered'
    default:
      return 'chat.imageRefusedLine'
  }
}
</script>

<style scoped>
.conversation-turn {
  display: grid;
  gap: 12px;
  min-width: 0;
}

/* The turn's pieces: the fold's block, then the answer, 12px apart (owner
   2026-12-22); a card's own margins never add to that. */
.msg-blocks {
  display: grid;
  gap: 12px;
  min-width: 0;
}

/* The prototype's .al-say: the assistant's own words hang on the brand mark —
   the turn's narration inside the fold, a notch quieter than the answer the
   turn ends on. */
.al-say {
  font-size: 12.5px;
  line-height: 1.62;
  color: var(--forebrain-text-2);
}

/* The answer (owner 2026-11-28): the turn's last words at the left margin and
   the full measure — the one full-weight text a turn has. */
.turn-answer {
  font-size: 15px;
  line-height: 1.78;
  color: var(--forebrain-text);
}

/* A slash command's reply, or any other UI-only line: a notice card, never
   part of the transcript. */
.turn-notice {
  margin: 0 auto;
  max-width: 46rem;
  border: 1px solid var(--forebrain-divider);
  border-radius: 0.5rem;
  background: var(--forebrain-surface);
  padding: 10px 14px;
  font-size: 13px;
  color: var(--forebrain-text);
  white-space: pre-wrap;
  word-break: break-word;
}

.turn-notice-lifecycle {
  font-size: 12.5px;
  line-height: 1.62;
  color: var(--forebrain-muted-text);
}

.turn-switch {
  font-size: 12px;
  color: var(--forebrain-brand-1);
  background: none;
  border: none;
  padding: 0;
  cursor: pointer;
}

.turn-switch:hover {
  text-decoration: underline;
}
</style>
