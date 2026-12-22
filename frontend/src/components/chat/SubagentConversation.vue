<template>
  <section class="space-y-4" :aria-label="t('chat.subagentViewAria')">
    <div class="space-y-4">
      <template v-for="(seg, segIdx) in segments" :key="segIdx">
        <!-- Each execution's work folds behind one handle, the same fold the
             conversation draws (owner 2026-11-28). Inside it the cards hang on
             one activity line; here the speaker is the robot, so the say node
             is the robot on the brand tint. -->
        <ActivityFold
          v-if="seg.kind === 'fold'"
          :line="seg.line"
          :state="isRunning && segIdx === lastFoldIndex ? 'running' : 'done'"
        >
        <template v-for="(run, runIdx) in seg.runs" :key="`${segIdx}-${runIdx}`">
        <ActivityLine v-if="run.line">
          <template v-for="(block, idx) in run.items" :key="block.id || (block.kind === 'tool' ? block.step.stepId : `${record.agentId}-block-${idx}`)">
            <template v-if="block !== seg.answer">
            <ActivityStep v-if="block.kind === 'thinking'" node="think">
              <ThinkingCard :block="block" />
            </ActivityStep>
            <ActivityStep v-else-if="block.kind === 'assistant'" node="sub-say" class="al-say">
              <MessageResponse :content="block.text" />
            </ActivityStep>
            <!-- The node names the call's state; the head carries the words. -->
            <ActivityStep
              v-else-if="block.kind === 'tool' && !block.step.subagentCall"
              :node="{ status: statusOf(block.step) }"
            >
              <ToolCallCard
                :step="block.step"
                :scope="scope"
                :agent-id="record.agentId"
                :open="foldOpen(blockFoldId(block, startOf(run) + idx), false)"
                :pending-action="gateOf(block.step.stepId)"
                @update:open="updateFold(blockFoldId(block, startOf(run) + idx), $event)"
                @open-doc="(tab) => emit('open-doc', tab)"
                @open-agent="(agentId) => emit('open-agent', agentId)"
              />
            </ActivityStep>
            <!-- A subagent_* call this agent made is the same card the
                 conversation draws — here is where a nested dispatch belongs,
                 never in the main conversation. -->
            <ActivityStep v-else-if="block.kind === 'tool'" node="subagent">
              <SubagentCallCard
                :step="block.step"
                :live="callTasks?.get(block.step.stepId)"
                :now="now"
                :active-agent-id="activeAgentId"
                @open="emit('open-agent', $event)"
              />
            </ActivityStep>
            <ActivityStep v-else-if="block.kind === 'subagent'" node="subagent">
              <SubagentCallCard
                :step="block.step"
                :live="callTasks?.get(block.stepId)"
                :now="now"
                :active-agent-id="activeAgentId"
                @open="emit('open-agent', $event)"
              />
            </ActivityStep>
            <ActivityStep v-else-if="block.kind === 'plan'" node="todo">
              <PlanUpdateCard :plan="block.plan" />
            </ActivityStep>
            <!-- A settled approval is one line on the line, with no node. -->
            <ActivityStep v-else-if="block.kind === 'approval'" :node="null">
              <ApprovalCard :block="block" />
            </ActivityStep>
            <!-- A letter another agent wrote to this subagent: a step on the
                 line whose node is the sender's identity block (the
                 prototype's .step>.pm), carrying the same card the
                 conversation draws for its own letters. The step is the
                 library's own — ActivityStep's node vocabulary has no peer
                 block — under the activity-step class so the line runs
                 through it. A subagent sender is outlined in its parent's
                 tone, the name's own shape saying so, as the drawer's rows
                 read it. -->
            <ChainOfThoughtStep v-else-if="block.kind === 'letter'" class="activity-step letter-step">
              <template #icon>
                <PeerMark
                  :mark="block.mark ?? ''"
                  :tone="block.tone ?? 0"
                  :name="block.fromName"
                  :kind="(block.fromName ?? '').includes('.') ? 'sub' : 'agent'"
                />
              </template>
              <PeerMessageCard
                :from-name="block.fromName"
                :mark="block.mark"
                :tone="block.tone"
                :body="block.body"
                :content="block.content"
                :kind="peerKindOf(peerDirectory, block.fromName)"
                :same-tree="peerSameTreeOf(peerDirectory, block.fromName)"
                :created-at="block.createdAt"
              />
            </ChainOfThoughtStep>
            <!-- A background process's exit note this subagent was handed
                 (plans 518/519): the conversation's own card on the activity
                 line, never a bubble of the reader's words and never the
                 model-facing reminder. -->
            <ChainOfThoughtStep v-else-if="block.kind === 'process-exit'" class="activity-step process-exit-step">
              <template #icon>
                <span class="process-exit-node" aria-hidden="true"><Terminal /></span>
              </template>
              <ProcessExitCard
                :body="block.body"
                :failed="block.failed"
                :exit-code="block.exitCode"
                :exit-signal="block.exitSignal"
              />
            </ChainOfThoughtStep>
            </template>
          </template>
        </ActivityLine>
        </template>
        </ActivityFold>

        <!-- The execution's last words, in the reader's own column. -->
        <MessageResponse
          v-else-if="seg.kind === 'answer' && seg.block.kind === 'assistant'"
          class="turn-answer"
          :content="seg.block.text"
        />

        <!-- Everything else keeps its own place: the task it was handed, the
             user's own words in this tab, the cards the lifecycle owns. -->
        <template v-else-if="seg.kind === 'card'">
          <div
            v-if="seg.run.item.kind === 'prompt'"
            class="subagent-task"
            :class="{ 'is-open': taskOpen(seg.run.item, startOf(seg.run)) }"
            data-testid="subagent-task-card"
          >
            <div class="subagent-task-cap">{{ t('chat.subagentTaskCap') }}</div>
            <p class="subagent-task-body">{{ seg.run.item.text }}</p>
            <button
              type="button"
              class="subagent-task-more"
              :aria-expanded="taskOpen(seg.run.item, startOf(seg.run))"
              :aria-label="taskOpen(seg.run.item, startOf(seg.run)) ? t('chat.subagentTaskCollapse') : t('chat.subagentTaskExpand')"
              data-testid="subagent-task-toggle"
              @click="toggleTask(seg.run.item, startOf(seg.run))"
            >
              <ChevronUp v-if="taskOpen(seg.run.item, startOf(seg.run))" aria-hidden="true" />
              <ChevronDown v-else aria-hidden="true" />
            </button>
          </div>

          <!-- A message the user sent this subagent from its own view: the user's
               own message, not the dispatching agent's instruction. -->
          <Message v-else-if="seg.run.item.kind === 'user'" from="user" data-testid="subagent-user-message">
            <MessageContent class="whitespace-pre-wrap">{{ seg.run.item.text }}</MessageContent>
            <Avatar class="size-8 shrink-0 ring-1 ring-border">
              <AvatarFallback class="bg-muted">
                <User class="size-4 text-muted-foreground" />
              </AvatarFallback>
            </Avatar>
          </Message>

          <CompactionCard
            v-else-if="seg.run.item.kind === 'compaction'"
            :data="seg.run.item.compaction"
          />

          <GoalLine
            v-else-if="seg.run.item.kind === 'goal'"
            :goal="seg.run.item.goal"
          />


          <!-- An execution with nothing to fold still closes with its own
               worked line; one with work carries it on the fold's handle. -->
          <RunWorkedLine
            v-else-if="seg.run.item.kind === 'worked'"
            :line="formatWorkedDurationLabel(seg.run.item.durationMs, t, seg.run.item.finishedAt, seg.run.item.plan)"
          />

          <RunPausedLine v-else-if="seg.run.item.kind === 'paused'" />

          <RunStoppedLine v-else-if="seg.run.item.kind === 'stopped'" :status="seg.run.item.status" :reason="seg.run.item.reason" />

          <RunErrorBlock
            v-else-if="seg.run.item.kind === 'error'"
            :text="seg.run.item.text"
            :detail="seg.run.item.detail"
          />
        </template>
      </template>

      <p
        v-if="!isRunning && !hasAnswer"
        class="px-1 text-[13px] text-[var(--forebrain-muted-text)]"
      >
        {{ t('chat.subagentNoAnswer') }}
      </p>

      <!-- This agent's own requests no card of its transcript carries (plan
           138): a gate with no card — the exit-plan gate above all — waits
           here, in the waiting card's own frame, at its flow's end. -->
      <ApprovalCard
        :agent-id="record.agentId"
        :anchored-action-ids="anchoredActionIds"
        can-open-agent
        @open-agent="(agentId) => emit('open-agent', agentId)"
      />
    </div>
  </section>
</template>

<script setup lang="ts">
/**
 * One subagent's conversation, drawn with the same message primitives as the
 * main thread so its tab reads like a channel rather than a debug panel. The
 * blocks arrive in the order the subagent produced them — its thinking, its
 * text, and the calls it made, interleaved — which is the same record the
 * terminal keeps on that subagent's own screen.
 *
 * It draws the transcript and nothing about the execution's state: the task it
 * was handed opens it as a collapsed card, and the model, the context budget,
 * the clock and the checklist all live in the composer bar of the tab that
 * holds it (SubagentTab).
 */
import { computed } from 'vue'
import { ChevronDown, ChevronUp, Terminal, User } from 'lucide-vue-next'
import { Message, MessageContent, MessageResponse } from '@repo/elements/message'
import { ChainOfThoughtStep } from '@repo/elements/chain-of-thought'
import { Avatar, AvatarFallback } from '@repo/shadcn-vue/components/ui/avatar'
import ActivityLine from '@/components/chat/ActivityLine.vue'
import ActivityFold from '@/components/chat/ActivityFold.vue'
import ActivityStep from '@/components/chat/ActivityStep.vue'
import PeerMark from '@/components/chat/PeerMark.vue'
import PeerMessageCard from '@/components/chat/PeerMessageCard.vue'
import ProcessExitCard from '@/components/chat/ProcessExitCard.vue'
import RunWorkedLine from '@/components/chat/RunWorkedLine.vue'
import RunPausedLine from '@/components/chat/RunPausedLine.vue'
import RunStoppedLine from '@/components/chat/RunStoppedLine.vue'
import ThinkingCard from '@/components/chat/ThinkingCard.vue'
import PlanUpdateCard from '@/components/chat/PlanUpdateCard.vue'
import CompactionCard from '@/components/chat/CompactionCard.vue'
import GoalLine from '@/components/chat/GoalLine.vue'
import ToolCallCard, { statusOf } from '@/components/chat/ToolCallCard.vue'
import SubagentCallCard from '@/components/chat/SubagentCallCard.vue'
import ApprovalCard from '@/components/chat/ApprovalCard.vue'
import RunErrorBlock from '@/components/chat/RunErrorBlock.vue'
import { formatWorkedDurationLabel, stoppedCardSaysNothing, type WorkedLine, type SubagentCallTaskLive, type TimelineBlock, type SubagentTranscript } from '@/composables/useChatStream'
import { injectPendingActions } from '@/composables/providePendingActions'
import { injectPeerDirectory, peerKindOf, peerSameTreeOf } from '@/composables/providePeerDirectory'
import type { ActionRow } from '@/composables/usePendingActions'
import type { DocTab } from '@/composables/useDocTabs'
import { groupActivityRuns, blockOnActivityLine, foldTurnSegments, type ActivityRun, type TurnSegment } from '@/lib/activityRuns'
import { subagentPhase } from '@/lib/subagentStatus'
import type { WorkspaceScope } from '@/lib/api'
import { t } from '@/locales'

const props = withDefaults(defineProps<{
  record: SubagentTranscript
  foldState?: Record<string, boolean>
  /** The live bindings of the subagent_* cards this transcript draws. */
  callTasks?: ReadonlyMap<string, ReadonlyMap<number, SubagentCallTaskLive>>
  /** The stream's shared clock, so the cards' walking rows tick with it. */
  now?: number
  /** The file view an image step's thumbnail is fetched from, if any. */
  scope?: WorkspaceScope
  /** The tab the drawer has in front, so a nested dispatch opens there marked. */
  activeAgentId?: string
}>(), {
  foldState: () => ({}),
  callTasks: undefined,
  now: undefined,
  scope: undefined,
  activeAgentId: '',
})
const emit = defineEmits<{
  (e: 'fold-change', value: { id: string; open: boolean }): void
  (e: 'open-agent', agentId: string): void
  (e: 'open-doc', tab: DocTab): void
}>()

const hasAnswer = computed(() => props.record.blocks.some((block) => block.kind === 'assistant'))

/**
 * drawnBlocks is what this tab draws: the transcript minus a stopped call's
 * card that says nothing - this view's own stop line is the one account of it,
 * the way the conversation's is in the main view (stoppedCardSaysNothing).
 */
const drawnBlocks = computed(() => props.record.blocks.filter((block) =>
  !(block.kind === 'tool' && stoppedCardSaysNothing(block.step))))

/** The turn's cards folded into activity-line runs, each run carrying where
 *  it starts in the drawn list so a block's fold id stays the one its
 *  persisted state was written under. A letter and a background process's
 *  exit note hang on the line too — steps whose nodes are their own — and
 *  only a subagent's transcript produces them, so the shared line table does
 *  not know them. */
const runs = computed(() => {
  let offset = 0
  return groupActivityRuns(drawnBlocks.value, (block) => block.kind === 'letter' || block.kind === 'process-exit' || blockOnActivityLine(block)).map((run) => {
    const start = offset
    offset += run.line ? run.items.length : 1
    return { ...run, start }
  })
})

/**
 * Where a run starts in the drawn list. The fold hands the runs back by
 * reference, so a block's fold id stays the one its persisted state was
 * written under even though the turn is now folded.
 */
const startByRun = computed(() => {
  const map = new globalThis.Map<ActivityRun<TimelineBlock>, number>()
  for (const run of runs.value) map.set(run, run.start)
  return map
})
const startOf = (run: ActivityRun<TimelineBlock>) => startByRun.value.get(run) ?? 0

/**
 * The transcript as the reader meets it (owner 2026-11-28): each execution's
 * work behind one fold, its last words in the reader's own column. An
 * execution ends at its worked block, which becomes that fold's handle rather
 * than a line of its own; the task, the reader's words and the lifecycle's
 * cards keep their places between folds.
 */
const segments = computed(() => {
  type Fold = Extract<TurnSegment<TimelineBlock>, { kind: 'fold' }> & { line?: WorkedLine }
  type Rest = Exclude<TurnSegment<TimelineBlock>, { kind: 'fold' }>
  const out: (Fold | Rest)[] = []
  let stretch: ActivityRun<TimelineBlock>[] = []
  type WorkedRun = Extract<ActivityRun<TimelineBlock>, { line: false }>
  const flush = (worked?: WorkedRun) => {
    if (!stretch.length) {
      // Nothing to fold: the execution keeps its own closing line.
      if (worked) out.push({ kind: 'card', run: worked })
      return
    }
    const block = worked?.item as Extract<TimelineBlock, { kind: 'worked' }> | undefined
    const line = block
      ? formatWorkedDurationLabel(block.durationMs, t, block.finishedAt, block.plan)
      : undefined
    for (const seg of foldTurnSegments(stretch)) {
      out.push(seg.kind === 'fold' ? { ...seg, line } : seg)
    }
    stretch = []
  }
  for (const run of runs.value) {
    if (!run.line && run.item.kind === 'worked') {
      flush(run)
      continue
    }
    if (!run.line) {
      flush()
      out.push({ kind: 'card', run })
      continue
    }
    stretch.push(run)
  }
  flush()
  return out
})

/** The last fold is the execution in flight while the subagent is active. */
const lastFoldIndex = computed(() => {
  let found = -1
  segments.value.forEach((seg, i) => { if (seg.kind === 'fold') found = i })
  return found
})

const isRunning = computed(() => subagentPhase(props.record.status) === 'active')

/** The conversation's own pending-actions store: a gate this subagent raised
 *  hangs on its own call's card here, the same way the conversation's do. */
const pending = injectPendingActions()

/** The conversation's peer directory, for a letter's sender labels: the same
 *  directory the conversation's own letters read. Outside a provider the
 *  lookups answer nothing, and the card simply carries no label. */
const peerDirectory = injectPeerDirectory()

/** This transcript's approval blocks: the gate records that name a call. */
const approvalBlocks = computed(() => props.record.blocks.filter(
  (block): block is Extract<TimelineBlock, { kind: 'approval' }> => block.kind === 'approval',
))

/** The pending request one of this subagent's calls is parked on. */
function gateOf(stepId: string): ActionRow | null {
  return pending?.pendingForStep(stepId, approvalBlocks.value) ?? null
}

/** The ids whose gates hang on a card of this transcript; the tail below
 *  answers this agent's requests that are not one of them. */
const anchoredActionIds = computed(() => {
  if (!pending) return []
  const ids: string[] = []
  for (const block of props.record.blocks) {
    if (block.kind !== 'tool') continue
    const found = gateOf(block.step.stepId)
    if (found) ids.push(found.id)
  }
  return ids
})

function blockFoldId(block: TimelineBlock, index: number): string {
  if (block.id) return `${block.kind}:${block.id}`
  if (block.kind === 'tool' && block.step.stepId) return `tool:${block.step.stepId}`
  return `${block.kind}:${index}`
}

function foldOpen(id: string, fallback: boolean): boolean {
  return Object.prototype.hasOwnProperty.call(props.foldState, id)
    ? Boolean(props.foldState[id])
    : fallback
}

function updateFold(id: string, open: boolean) {
  emit('fold-change', { id, open })
}

/** The task card starts collapsed — its frame is what matters, not the whole brief. */
function taskOpen(block: TimelineBlock, index: number): boolean {
  return foldOpen(blockFoldId(block, index), false)
}

function toggleTask(block: TimelineBlock, index: number) {
  updateFold(blockFoldId(block, index), !taskOpen(block, index))
}
</script>

<style scoped>
/* The prototype's .al-say: the subagent's own words, the turn's narration on
   the compact activity line — a notch quieter than the answer it ends on. */
.al-say {
  font-size: 12.5px;
  line-height: 1.62;
  color: var(--forebrain-text-2);
}

/* A letter's step (the prototype's .step>.pm + .step .letter, :87 and
   :115-116): the sender's identity block is the node, so the card's own
   header block steps out and the body's rule starts at the column. The step
   metrics are the activity step's own (ActivityStep.vue) — this step is the
   library's ChainOfThoughtStep under the same class, because a peer block is
   not one of ActivityStep's nodes. */
.letter-step {
  gap: 12px;
  animation: none;
  min-width: 0;
}

.letter-step :deep(.flex-1) {
  min-width: 0;
}

.letter-step :deep(.peer-letter) {
  margin: 0;
}

/* The peer mark is a node, not part of the card: it paints above the line. */
.letter-step :deep(.peer-mark) {
  position: relative;
  z-index: 1;
}

.letter-step :deep(.peer-letter .who .peer-mark) {
  display: none;
}

.letter-step :deep(.peer-letter .text) {
  margin-left: 0;
  padding-left: 14px;
  font-size: 14px;
}

/* A process exit note's step: the same library step under the activity-step
   class, with the quiet terminal mark as its node (the note is the engine's
   report, not a step of the subagent's own work), and the card's own margins
   given back to the line. Its metrics are the compact activity step's own:
   14px node column, 8px gap. */
.process-exit-step {
  gap: 8px;
  animation: none;
  min-width: 0;
}

.process-exit-step :deep(.flex-1) {
  min-width: 0;
}

.process-exit-node {
  position: relative;
  z-index: 1;
  width: 14px;
  height: 14px;
  margin-top: 2px;
  box-sizing: border-box;
  border-radius: 50%;
  display: grid;
  place-items: center;
  background: var(--activity-surface, var(--forebrain-bg));
  color: var(--forebrain-muted-text);
}

.process-exit-node :deep(svg) {
  width: 11px;
  height: 11px;
  stroke-width: 2;
}

.process-exit-step :deep(.process-exit) {
  margin: 0;
}
</style>

<style scoped>
/* The prototype's .sa-task: the frame around the transcript, cut to a few
   lines with a fade until the reader opens it. */
.subagent-task {
  position: relative;
  border: 1px solid var(--forebrain-divider);
  border-radius: 10px;
  background: var(--forebrain-bg-alt);
  padding: 10px 12px;
  font-size: 12.5px;
  color: var(--forebrain-text-2);
}

.subagent-task-cap {
  font-size: 11px;
  color: var(--forebrain-muted-text);
  margin-bottom: 4px;
}

.subagent-task-body {
  margin: 0;
  white-space: pre-wrap;
}

.subagent-task:not(.is-open) .subagent-task-body {
  max-height: 76px;
  overflow: hidden;
  -webkit-mask-image: linear-gradient(#000 55%, transparent);
  mask-image: linear-gradient(#000 55%, transparent);
}

.subagent-task-more {
  position: absolute;
  left: 50%;
  bottom: -12px;
  margin-left: -12px;
  width: 24px;
  height: 24px;
  border-radius: 50%;
  border: 1px solid var(--forebrain-divider);
  background: var(--forebrain-surface);
  color: var(--forebrain-muted-text);
  display: grid;
  place-items: center;
  cursor: pointer;
}

.subagent-task-more:hover {
  color: var(--forebrain-text);
}

.subagent-task-more svg {
  width: 14px;
  height: 14px;
}
</style>
