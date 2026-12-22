<template>
  <!-- The shell owns the viewport height; the thread just fills what is left
       of it, so the composer stays pinned without guessing the chrome's size. -->
  <div class="chat-shell flex h-full min-h-0 w-full flex-1 overflow-hidden">
    <div class="relative flex min-h-0 min-w-0 flex-1 flex-row overflow-hidden bg-[var(--forebrain-surface)]">
      <main
        class="flex h-full min-h-0 w-full flex-1 flex-col overflow-hidden"
        :class="{ 'chat-col--fresh': isFreshChat }"
      >
        <div class="min-h-0 flex-1 overflow-hidden">
          <!-- The new-conversation page: the greeting above the composer, and
               both centred in the pane with the quick starts under them
               (prototype .nc) — nothing above the composer to clip what the
               project pill's chooser opens. -->
          <!-- A batch project takes no conversation (plan 153): the engine never
               shows a batch session the asking tools, so the greeting, the
               composer and the quick starts give way to one line and the way to
               the task page. -->
          <div v-if="batchGate" class="w-full max-w-[760px]" data-testid="chat-batch-gate">
            <h2 class="chat-greeting">{{ batchTarget?.name }}</h2>
            <div class="mt-4 grid gap-3 rounded-[10px] border border-[var(--forebrain-divider)] bg-[var(--forebrain-surface)] px-[18px] py-4">
              <p class="m-0 text-[13px] leading-[1.6] text-[var(--forebrain-text-2)]">{{ t('chat.batchGateBody') }}</p>
              <div class="flex flex-wrap items-center gap-2">
                <Button
                  type="button"
                  class="forebrain-btn forebrain-btn-primary h-auto gap-1.5 text-xs"
                  data-testid="chat-batch-new-task"
                  @click="openBatchTasks(true)"
                >
                  <ListChecks class="size-3.5" aria-hidden="true" />{{ t('chat.batchNewTask') }}
                </Button>
                <Button
                  type="button"
                  class="forebrain-btn forebrain-btn-ghost h-auto text-xs"
                  data-testid="chat-batch-view-tasks"
                  @click="openBatchTasks(false)"
                >
                  {{ t('chat.batchViewTasks') }}
                </Button>
              </div>
              <span class="text-[11px] text-[var(--forebrain-muted-text)]">{{ t('chat.batchGateHint') }}</span>
            </div>
          </div>
          <div v-else-if="isFreshChat" data-testid="chat-greeting">
            <h2 class="chat-greeting">{{ t('chat.greeting') }}</h2>
          </div>
          <!-- The thread is the conversation's own: a subagent's work is read
               in the drawer beside it, never in place of it. -->
          <Conversation
            v-else
            ref="conversationRef"
            class="relative h-full overscroll-contain"
            :aria-label="t('chat.threadAria')"
            @scroll.passive="onThreadScroll"
          >
            <ConversationContent class="chat-thread-col gap-4 px-0 pt-6 pb-2">
            <!-- A new conversation whose first message created its project
                 says so once, at the top of the thread. -->
            <div v-if="createdLine" class="sys-line" data-testid="created-project-line">
              <FolderPlus class="size-4" aria-hidden="true" />
              {{ t('chat.createdProject', { name: createdLine.name }) }}
            </div>
            <!-- An old link into a batch execution still opens it, read-only,
                 and says where its own page is (plan 153 B6). The task's id is
                 not in this conversation's facts, so the link lands on the
                 project's task list — which is where the task is found. -->
            <div
              v-if="batchSession && !batchTask && sessionProject"
              class="sys-line"
              data-testid="batch-old-link"
            >
              <Lock class="size-4" aria-hidden="true" />
              {{ t('chat.batchReadonlyMode') }}
              <RouterLink
                :to="`/projects/${encodeURIComponent(sessionProject.id)}/tasks`"
                class="font-medium text-[var(--forebrain-brand-1)] hover:underline"
                data-testid="batch-open-task-page"
              >{{ t('chat.batchOpenTaskPage') }}</RouterLink>
            </div>
            <Alert v-if="historyError" variant="destructive" class="mb-4">
              <CircleAlert class="size-4" />
              <AlertTitle>{{ t('chat.historyLoadFailed') }}</AlertTitle>
              <AlertDescription class="space-y-2">
                <div class="whitespace-pre-line">{{ historyError }}</div>
                <Button
                  type="button"
                  class="forebrain-btn forebrain-btn-ghost h-auto text-xs"
                  :disabled="historyLoading || !sessionId"
                  @click="sessionId && loadMessages(sessionId)"
                >{{ t('chat.retry') }}</Button>
              </AlertDescription>
            </Alert>
            <!--
              The MCP startup, while it is happening. It is live state pushed on its
              own socket op, and it is the answer to "why is the first turn waiting":
              the terminal shows the same line, so both surfaces say the same thing
              about the same runner.
            -->
            <div
              v-if="mcpStartupLabel"
              class="mb-4 flex items-center gap-3 text-[11px] uppercase tracking-[0.28em] text-[var(--forebrain-muted-text)]"
              aria-live="polite"
              data-field="mcp-startup"
            >
              <span class="h-px flex-1 bg-[var(--forebrain-rule-line)]" />
              <span class="min-w-0 text-center font-mono leading-relaxed">{{ mcpStartupLabel }}</span>
              <span class="h-px flex-1 bg-[var(--forebrain-rule-line)]" />
            </div>
            <!-- A conversation whose directory is gone can only be read: the
                 notice sits at the head of its thread and the composer takes
                 nothing until the directory is back. -->
            <div v-if="missingDir" class="forebrain-err-block mb-4" role="alert" data-testid="dir-missing-notice">
              <CircleAlert class="size-3.5" aria-hidden="true" />
              <div>
                {{ t('chat.dirMissingLine', { dir: missingDir }) }}
                <span class="forebrain-err-s">{{ t('chat.dirMissingRecover') }}</span>
              </div>
            </div>
            <McpNotice :failures="mcpFailures" />
            <template v-if="messages.length || isStreaming">
              <div class="space-y-4">
                <template v-for="(msg, idx) in messages" :key="msg.id ?? idx">
                  <!-- A message the session model could not take: it stays in
                       the thread and only the request was withheld, so the
                       notice under it names the model and offers the model
                       picker as the way out. -->
                  <div
                    v-if="msg.role === 'notice' && msg.imageRefusal"
                    class="forebrain-err-block"
                    role="alert"
                    data-testid="image-refused-notice"
                    :data-image-refusal-kind="imageRefusalKind(msg)"
                  >
                    <ImageOff class="size-3.5" aria-hidden="true" />
                    <div>
                      <b>{{ msg.imageRefusal.modelName || msg.imageRefusal.model || sessionModelData?.model || '' }}</b> {{ t(imageRefusalSentence(msg)) }}
                      <span class="forebrain-err-s">
                        {{ t('chat.imageRefusedRecover') }}
                        <button type="button" class="rewind-undo" data-testid="image-refused-switch" @click="modelChipRef?.openMenu()">{{ t('chat.imageRefusedSwitch') }}</button>
                      </span>
                    </div>
                  </div>
                  <!-- A slash command's reply: UI output only, never part of the
                       transcript, so it is a notice card, not a message. -->
                  <div
                    v-else-if="msg.role === 'notice'"
                    class="mx-auto max-w-3xl rounded-lg border border-border bg-card px-4 py-3 text-sm text-card-foreground whitespace-pre-wrap break-words"
                  ><template v-if="msg.content">{{ msg.content }}</template><SlashPickerCard
                      v-if="msg.picker"
                      :class="msg.content ? 'mt-3 whitespace-normal' : 'whitespace-normal'"
                      :picker="msg.picker"
                      :picked="msg.picked"
                      @choose="(value) => pickFromNotice(msg, value)"
                    /></div>
                  <!-- v-if outside the loop: the role does not change per plan
                       block, and Vue gives v-if priority over v-for on the
                       same element, which reads as if it did. -->
                  <template v-if="msg.role === 'assistant'">
                  <template v-for="(block, planIdx) in getPlanBlocks(msg)" :key="planIdx">
                    <div class="space-y-2" :data-plan-block="`${msg.id ?? idx}-${planIdx}`">
                      <div class="flex items-center gap-2 text-sm font-medium text-[var(--forebrain-text)]">
                        <CheckCircle class="size-4 text-[var(--forebrain-brand-1)]" />
                        {{ t('chat.progress') }}
                      </div>
                      <div class="text-sm text-muted-foreground mb-2">{{ t('chat.taskPlan') }}</div>
                      <Plan :default-open="true">
                        <PlanHeader>
                          <div>
                            <PlanTitle>{{ t('chat.executionPlan') }}</PlanTitle>
                            <p class="text-sm text-muted-foreground mt-1">{{ block.plan.question }}</p>
                          </div>
                          <PlanTrigger />
                        </PlanHeader>
                        <PlanContent>
                          <div class="space-y-2">
                            <Task v-for="s in block.plan.steps" :key="s.stepId" :default-open="s.stepId === '1'">
                              <TaskTrigger :title="`${s.stepId}. ${s.description}`" />
                              <TaskContent>
                                <template v-if="Array.isArray(s.parameters?.query) && s.parameters.query.length">
                                  <TaskItem v-for="(q, qi) in s.parameters.query" :key="`qp-${qi}`"
                                    :class="qi < s.parameters.query.length - 1 ? 'line-through text-muted-foreground' : undefined">
                                    {{ q }}
                                  </TaskItem>
                                </template>
                                <TaskItem v-else>{{ s.description }}</TaskItem>
                                <TaskItem v-if="(s.estimatedTime ?? 0) > 0">{{ t('chat.estimate') }}: {{ s.estimatedTime }}s</TaskItem>
                              </TaskContent>
                            </Task>
                          </div>
                        </PlanContent>
                      </Plan>
                    </div>
                  </template>
                  </template>
                  <Message v-if="msg.role !== 'notice' && messageHasBubble(msg)" :from="messageBubbleRole(msg.role)" class="max-w-full overflow-visible">
                      <MessageContent :class="messageContentClass(msg.role)">
                      <!-- A letter from another agent (plan 200 §3): left-aligned
                           and unframed, never a bubble of the reader's own. A
                           delivery note is the same row with the opposite
                           meaning — what became of the messages this
                           conversation sent. Both are the first links of the
                           chain below, so a peer row never falls through to the
                           reader's bubble or the prose fallback. -->
                      <PeerMessageCard
                        v-if="msg.role === 'user' && msg.origin === 'peer'"
                        :data-peer-landing="String(msg.id ?? '').startsWith('peer-landing-') ? msg.id : undefined"
                        :from-name="msg.peerFromName"
                        :mark="msg.peerMark"
                        :tone="msg.peerTone"
                        :body="msg.peerBody"
                        :content="msg.content"
                        :kind="peerKindOf(peerDirectory, msg.peerFromName)"
                        :same-tree="peerSameTreeOf(peerDirectory, msg.peerFromName)"
                        :created-at="msg.createdAt"
                      />
                      <PeerDeliveryCard
                        v-else-if="msg.role === 'user' && msg.origin === 'peer_status'"
                        :receipts="msg.peerReceipts ?? []"
                      />
                      <!-- A background process's exit note (plans 518/519):
                           the card the engine read out of the reminder, never
                           the reader's bubble and never the reminder itself. -->
                      <ProcessExitCard
                        v-else-if="msg.role === 'user' && msg.origin === 'process'"
                        :body="msg.processExitBody ?? ''"
                        :failed="msg.processExitFailed === true"
                        :exit-code="msg.processExitCode"
                        :exit-signal="msg.processExitSignal"
                      />
                      <!-- What the turn said and did (owner 2026-11-28): the
                           work behind one fold at the head of the turn, the
                           answer it ends on in the reader's own column. The
                           fold opens onto the same activity line the turn
                           always drew — one vertical line, each card on a node
                           that says what it is. The lifecycle's own cards keep
                           their places outside it. -->
                      <div v-else-if="hasVisibleBlocks(msg.blocks) && drawnBlocks(msg.blocks).length" class="msg-blocks">
                        <template v-for="(seg, segIdx) in turnSegmentsOf(msg)" :key="`${msg.id ?? idx}-seg-${segIdx}`">
                          <ActivityFold
                            v-if="seg.kind === 'fold'"
                            :line="workedLineOf(msg, t)"
                            :state="foldStateOf(msg)"
                          >
                            <template v-for="(run, runIdx) in seg.runs" :key="`${msg.id ?? idx}-seg-${segIdx}-run-${runIdx}`">
                              <ActivityLine v-if="run.line">
                                <!-- One checklist card per turn, holding what the
                                     list looks like now: the earlier updates are
                                     history, and history is the workbench's
                                     business (prototype :1272). It opens the line:
                                     the todo the turn works through comes first. -->
                                <ActivityStep v-if="segIdx === firstFoldIndexOf(msg) && runIdx === 0 && planUpdateOf(msg)" node="todo">
                                  <PlanUpdateCard :plan="planUpdateOf(msg)!" />
                                </ActivityStep>
                                <template v-for="(block, blockIdx) in run.items" :key="timelineBlockKey(block, blockIdx)">
                                  <!-- The turn's answer is drawn in the reader's
                                       column below, not on the line. -->
                                  <template v-if="block !== seg.answer">
                                    <!-- The prototype's .think: a quiet row, the
                                         same card the subagent tab and the workshop
                                         draw, so a block reads the same wherever it
                                         is shown. -->
                                    <ActivityStep v-if="block.kind === 'thinking'" node="think">
                                      <ThinkingCard :block="block" />
                                    </ActivityStep>
                                    <!-- The agent's own words hang on the brand mark. -->
                                    <ActivityStep v-else-if="block.kind === 'assistant'" node="say" class="al-say">
                                      <MessageResponse :content="block.text" />
                                    </ActivityStep>
                                    <!-- The node names the call's state (a clock while
                                         it waits on the reader); the head already
                                         carries the words, so the node never repeats
                                         them. -->
                                    <ActivityStep
                                      v-else-if="block.kind === 'tool' && !block.step.subagentCall"
                                      :node="{ status: statusOf(block.step) }"
                                    >
                                      <ToolCallCard
                                        :step="block.step"
                                        :scope="workbenchScope"
                                        :default-open="false"
                                        :pending-action="gatePendingOf(msg, block.step.stepId)"
                                        @open-doc="openDocTab"
                                        @open-agent="openSubagentTab"
                                      />
                                    </ActivityStep>
                                    <!-- A subagent_* call is one card: the call's own
                                         facts and the tasks it dispatched, checked,
                                         waited for or stopped — its prompt and its
                                         result JSON stay out of the conversation. -->
                                    <ActivityStep v-else-if="block.kind === 'tool'" node="subagent">
                                      <SubagentCallCard
                                        :step="block.step"
                                        :live="subagentCallTasks.get(block.step.stepId)"
                                        :now="subagentNow"
                                        :active-agent-id="drawerVisible ? shownActive : ''"
                                        @open="openSubagentTab"
                                      />
                                    </ActivityStep>
                                    <!-- An execution dispatched with no call of its own
                                         — a plan review, a runtime dispatch — is the
                                         same card, keyed by its execution. -->
                                    <ActivityStep v-else-if="block.kind === 'subagent'" node="subagent">
                                      <SubagentCallCard
                                        :step="block.step"
                                        :live="subagentCallTasks.get(block.stepId)"
                                        :now="subagentNow"
                                        :active-agent-id="drawerVisible ? shownActive : ''"
                                        @open="openSubagentTab"
                                      />
                                    </ActivityStep>
                                    <!-- A settled approval is one line on the line,
                                         with no node of its own. -->
                                    <ActivityStep v-else-if="block.kind === 'approval'" :node="null">
                                      <ApprovalCard :block="block" />
                                    </ActivityStep>
                                  </template>
                                </template>
                              </ActivityLine>
                            </template>
                          </ActivityFold>
                          <!-- The answer: the turn's last words, at the left
                               margin and the full measure, the one full-weight
                               text a turn has. -->
                          <MessageResponse
                            v-else-if="seg.kind === 'answer' && seg.block.kind === 'assistant'"
                            class="turn-answer"
                            :content="seg.block.text"
                          />
                          <!-- Off the line: the cards the lifecycle owns, each
                               in its own place. -->
                          <template v-else-if="seg.kind === 'card'">
                            <CompactionCard
                              v-if="seg.run.item.kind === 'compaction'"
                              :data="seg.run.item.compaction"
                            />
                            <GoalLine
                              v-else-if="seg.run.item.kind === 'goal'"
                              :goal="seg.run.item.goal"
                              @open-check="openSubagentTab"
                            />
                            <RunErrorBlock
                              v-else-if="seg.run.item.kind === 'error'"
                              :text="seg.run.item.text"
                              :detail="seg.run.item.detail"
                              :session="sessionId ?? ''"
                              :started-at="msg.runStartedAt"
                              :at="failedAtOf(msg)"
                            />
                          </template>
                        </template>
                        <!-- A turn that only updated the todo, or only spoke,
                             still draws its one-card line. -->
                        <ActivityLine v-if="firstFoldIndexOf(msg) < 0 && planUpdateOf(msg)">
                          <ActivityStep node="todo">
                            <PlanUpdateCard :plan="planUpdateOf(msg)!" />
                          </ActivityStep>
                        </ActivityLine>
                      </div>
                      <!-- What the user sent reads exactly as they wrote it, the way
                           the terminal shows it: never reinterpreted as Markdown.
                           A message the runtime sent on their behalf says who
                           sent it, above the words. -->
                      <div v-else-if="msg.role === 'user' && (String(msg.content ?? '').trim() || msg.attachments?.length)" class="u-wrap" :data-session-anchor="isAnchorMessage(msg) ? '' : undefined">
                        <!-- Who sent it, when it was not the reader: the engine's
                             heartbeat or a schedule. It sits beside the bubble,
                             not inside it — the bubble holds the words alone
                             (prototype :3016). -->
                        <p v-if="originLabel(msg.origin)" data-testid="message-origin"
                          class="u-origin">{{ originLabel(msg.origin) }}</p>
                        <div class="u">
                          <div v-if="String(msg.content ?? '').trim()" class="whitespace-pre-wrap break-words">{{ msg.content }}</div>
                          <!-- The prototype's .u-atts: what the message attached sits in
                               the bubble, under the words, as the terminal shows it —
                               each chip downloads by its name and previews by its mark. -->
                          <UserAttachments
                            v-if="msg.attachments?.length"
                            :attachments="msg.attachments"
                            :session-id="sessionId"
                            :row-id="msg.rowId"
                          />
                        </div>
                        <!-- The prototype's .u-acts: on hover (or keyboard focus) the
                             two actions the message offers — rewind to here and copy. -->
                        <div class="u-acts">
                          <button
                            type="button"
                            class="icon-btn"
                            v-tip:top="isStreaming ? t('chat.rewindBusy') : t('chat.rewind')"
                            :aria-label="t('chat.rewindAria')"
                            :disabled="isStreaming"
                            data-testid="message-rewind"
                            @click="openRewind(msg)"
                          >
                            <History class="size-3.5" aria-hidden="true" />
                          </button>
                          <button
                            type="button"
                            class="icon-btn"
                            v-tip:top="t('chat.copyMessage')"
                            :aria-label="t('chat.copyMessage')"
                            data-testid="message-copy"
                            @click="copyMessage(msg)"
                          >
                            <Copy class="size-3.5" aria-hidden="true" />
                          </button>
                        </div>
                      </div>
                      <MessageResponse v-else-if="String(msg.content ?? '').trim()" :key="`msg-content-${msg.id ?? idx}`" :content="msg.content" />
                      <div
                        v-if="msg.role === 'assistant' && msg.turnDiffs?.length"
                        class="mt-3 rounded-lg border border-[var(--forebrain-divider)] bg-[var(--forebrain-surface)] px-3 py-3"
                      >
                        <DiffView
                          :files="msg.turnDiffs"
                          :summary="msg.turnDiffs[0]?.summary"
                          :total-lines="msg.turnDiffs.reduce((s, d) => s + (d.added ?? 0) + (d.deleted ?? 0), 0)"
                        />
                      </div>
                      <!-- 本轮交付物 (plan 153 A7, owner 2026-10-27): every file
                           the turn handed back — presented, kept as a plan, or
                           listed by the run's end frame — in one group after
                           the turn's last words. It is not a step of the
                           activity line: the line ends with the prose, and only
                           the run's own worked line may follow. -->
                      <ArtifactList
                        v-if="deliverablesOf(msg).length"
                        :artifacts="deliverablesOf(msg)"
                        :label="deliverableLabelOf(msg)"
                        @preview="openDeliverable"
                      />
                      <!-- The run's closing line is the fold's handle now
                           (owner 2026-11-28): it opens the turn instead of
                           closing it, so the turn does not draw it twice. A
                           turn with nothing to fold still closes with it. -->
                      <RunWorkedLine v-if="firstFoldIndexOf(msg) < 0" class="ml-8" :line="workedLineOf(msg, t)" />
                    </MessageContent>
                  </Message>
                </template>
              </div>
              <Alert v-if="error" variant="destructive" class="mt-2">
                <CircleAlert class="size-4" />
                <AlertTitle>{{ t('chat.requestFailed') }}</AlertTitle>
                <AlertDescription class="whitespace-pre-line">{{ error }}</AlertDescription>
              </Alert>
            </template>
            <!-- The undo line the prototype's .sys-line draws: after a rewind it
                 says what happened and offers to put it all back, until a new
                 message fixes the rewind. It sits outside the empty/messages
                 split, because a rewind can leave the thread with nothing to
                 show and the undo must outlive that. -->
            <div v-if="rewindLine" class="sys-line rewind-line" data-testid="rewind-undo-line" style="color: var(--forebrain-text-2)">
              <History class="size-3.5" aria-hidden="true" />
              <span>{{ rewindLine.text }}</span>
              <button type="button" class="rewind-undo" data-testid="rewind-undo" @click="undoRewind">{{ t('chat.rewindUndo') }}</button>
            </div>
            <!-- What the thread's own tail still holds (plan 138): the agent's
                 questions, and the requests no tool card of this conversation
                 carries — an old session's rows, a gate with no card — in the
                 waiting card's own frame. The gates that belong to calls hang
                 on their cards above; the plan approval waits where the input
                 is. -->
            <ApprovalCard
              :anchored-action-ids="anchoredActionIds"
              can-open-agent
              @open-agent="openSubagentTab"
              @focus-composer="focusComposer"
            />
            <!-- A send the runtime refused because this conversation is
                 already running somewhere else: the words wait in the
                 composer, whole, and the thread says why nothing went. -->
            <div v-if="busyNotice" class="forebrain-err-block mt-4" role="alert" data-testid="busy-notice">
              <CircleAlert class="size-3.5" aria-hidden="true" />
              <div>
                {{ busyNoticeText }}
                <span class="forebrain-err-s">{{ t('chat.messageBackInComposer') }}</span>
              </div>
            </div>
            </ConversationContent>
            <ConversationScrollButton :label="t('chat.scrollToLatest')" />
            <template #overlay>
              <SessionAnchors
                ref="sessionAnchorsRef"
                v-model:list-open="anchorsOpen"
                :messages="messages"
                :can-load-older="!!sessionId && !olderExhausted"
                :loading-older="olderLoading"
                @load-older="loadOlderMessages"
              />
            </template>
          </Conversation>
        </div>


        <div v-show="!batchGate" class="chat-composer z-10 shrink-0 bg-[var(--forebrain-surface)]">
          <!-- The run's own state, where the terminal draws it: above the
               queue preview and the composer, gone the moment the run ends. -->
          <RunStatusLine
            v-if="runLine && !isFreshChat"
            data-testid="run-status-line"
            class="mb-1.5"
            :label="runLine.label"
            :reason="runLine.reason"
            :plan="runLine.plan"
          />
          <!-- A batch execution takes the composer's place with one read-only
               line (plan 153 A11): the input's own width and corner, the lock,
               what this view is, and the acts this run's state allows. -->
          <div v-if="batchReadonly" class="task-readonly-bar" data-testid="batch-readonly-bar">
            <Lock class="size-3.5 shrink-0" aria-hidden="true" />
            <span>{{ t('chat.batchReadonlyMode') }}</span>
            <span class="grow" />
            <span>{{ t('chat.batchSandboxNote') }}</span>
            <span v-if="batchModelLabel" class="mono">{{ batchModelLabel }}</span>
            <BatchRunActions
              v-if="batchTask"
              :status="String(batchTask.status)"
              @stop="emit('batch-stop')"
              @continue="emit('batch-continue')"
              @rerun="emit('batch-rerun')"
            />
          </div>
          <template v-else>
          <!-- The plan approval takes the input's place while the planner
               waits (plan 138, as the terminal's overlay takes its composer):
               no card in the thread, the plan and its verdicts here, the input
               — draft, attachments, queue — hidden whole underneath, so it
               returns exactly as it was left. -->
          <PlanApprovalDock
            v-if="exitPlanPending"
            :action="exitPlanPending"
            :session-id="sessionId ?? ''"
            :session-type="sessionInfo?.projectType ?? ''"
            :on-open-plan="openPlanTab"
          />
          <!-- The provider's own root is a bare slot, so the hide that keeps
               the composer's state alive sits on a real element around it. -->
          <div v-show="!exitPlanPending" class="contents">
            <PromptInputProvider
              :max-files="composerMaxFiles"
              accept="image/*,application/pdf"
              @submit="handleSubmit"
              @error="handleComposerError"
            >
            <Alert v-if="composerNotice" variant="destructive" class="mb-2">
              <CircleAlert class="size-4" />
              <AlertTitle>{{ composerNotice.title }}</AlertTitle>
              <AlertDescription class="whitespace-pre-line">{{ composerNoticeDetail }}</AlertDescription>
            </Alert>
            <AutoContinueBanner :state="autoContinueForView('')" @cancel="cancelAutoContinue('')" />
            <!-- A side question (/btw, plan 542) and its answer: above the
                 composer, never in the thread, the way the terminal draws it. -->
            <BtwPanel :store="sideQuestions" />
            <!-- A spent free tier whose row the product also sells at a paid
                 rate: the same two answers the terminal offers. -->
            <PaidTierBanner :offer="paidTierOffer" @use="usePaidTier" @dismiss="dismissPaidTierOffer" />
            <!-- A peer message waiting for the person (plan 200 §3): the one
                 thing above the composer that is a question rather than a
                 notice, so it is framed like an approval. -->
            <PeerHeldBanner
              v-if="heldPeer"
              :held="heldPeer"
              :landing-rect="peerLandingRect"
              @release="releasePeerMessage"
              @deny="denyPeerMessage"
              @settled="settlePeerMessage"
            />
            <!-- The recommendation card owns its own goodbye: the answer's
                 result line stays up briefly, then the card closes itself. -->
            <LspRecommendationCard
              v-if="lspRecommendation"
              :recommendation="lspRecommendation"
              :session-id="sessionId ?? undefined"
              @close="lspRecommendation = null"
            />
            <div class="relative">
              <PendingInputQueuePopover
                :preview="pendingInputPreview"
                @edit-last-queued="restoreLastQueuedMessage"
                @interrupt-run="interruptAndSendPendingSteers"
              />
              <!-- The prototype's .composer (:500): a 12px corner, one hairline,
                   no shadow — and the project pill drawn inside it, at the top,
                   the way .ctop is drawn inside the box. -->
              <PromptInput
                multiple
                global-drop
                class="w-full [&_[data-slot=input-group]]:rounded-xl [&_[data-slot=input-group]]:border-[var(--forebrain-divider-strong)] [&_[data-slot=input-group]]:bg-[var(--forebrain-surface)] [&_[data-slot=input-group]]:shadow-none [&_[data-slot=input-group]]:ring-0 [&_[data-slot=input-group]]:has-[[data-slot=input-group-control]:focus]:border-[var(--forebrain-brand-1)] [&_[data-slot=input-group]]:has-[[data-slot=input-group-control]:focus-visible]:border-[var(--forebrain-brand-1)] [&_[data-slot=input-group]]:has-[[data-slot=input-group-control]:focus]:ring-2 [&_[data-slot=input-group]]:has-[[data-slot=input-group-control]:focus-visible]:ring-2 [&_[data-slot=input-group]]:has-[[data-slot=input-group-control]:focus]:ring-[var(--forebrain-brand-1)]/20 [&_[data-slot=input-group]]:has-[[data-slot=input-group-control]:focus-visible]:ring-[var(--forebrain-brand-1)]/20"
                :class="composerLocked ? 'composer-locked' : ''"
              >
                <PromptInputHeader v-if="isFreshChat" class="composer-ctop">
                  <ProjectPill
                    ref="pillRef"
                    :projects="projects"
                    :selected="target"
                    :invalid="pillInvalid"
                    @select="pickTarget"
                    @browse="openFolderDialog"
                  />
                </PromptInputHeader>
                <PromptInputBody>
                  <ForebrainPromptTextarea ref="promptRef" :placeholder="composerPlaceholder" :bots="availableBots"
                    :bots-fetch-done="botsFetchDone" :during-run="isStreaming" :queue-visible="composerQueueVisible"
                    :suggestion="suggestion"
                    :disabled="composerLocked" :scope="workbenchScope" attach-save
                    @files-picked="onFilesPicked"
                    @queue-follow-up="markNextSubmissionAsQueued"
                    @edit-last-queued="restoreLastQueuedMessage"
                    @interrupt-run="interruptAndSendPendingSteers"
                    @suggestion-accepted="acceptSuggestion"
                    @typed="onComposerTyped"
                    @escape="cancelAutoContinue('')" />
                </PromptInputBody>
                <PromptInputFooter class="px-2! pb-2! flex-wrap">
                  <!-- The composer's own bar, in the prototype's order (:503,
                       gap 8px): on the left the "+", whose sheet holds the plan
                       mode and approval switches; on the right the context
                       ring, the model, the reasoning effort, then send. Every
                       chip is drawn whether or not its data has landed yet, so
                       the bar keeps its shape from the first frame — the effort
                       chip is the one exception: once the data says the model
                       has no levels, it is not drawn. The row wraps because a
                       narrow composer (the subagent drawer is open) cannot hold
                       two groups side by side: they used to overlap, and the
                       model chip took the clicks meant for the "+" sheet. -->
                  <div class="flex min-w-0 flex-1 flex-wrap items-center gap-2">
                    <ComposerPlusMenu
                      ref="composerPlusRef"
                      :disabled="composerLocked"
                      :side-questions="true"
                      :mode="mode"
                      :mode-disabled="isStreaming || composerLocked"
                      :session-id="sessionId"
                      @insert="insertPlusCommand"
                      @select-mode="selectMode"
                    />
                  </div>
                  <div class="flex items-center gap-2">
                    <ContextRing
                      v-if="contextUsedPercent != null"
                      :percent="contextUsedPercent"
                      @open="workbench.openOn('context')"
                    />
                    <ModelChip
                      ref="modelChipRef"
                      :session-id="sessionId ?? ''"
                      :selection="sessionModelData"
                      :options="sessionModelData?.options ?? []"
                      :disabled="composerLocked || !sessionModelData"
                      :compact="drawerVisible"
                      @saved="loadSessionModel(sessionId ?? '')"
                      @pick="pickDraftModel"
                    />
                    <EffortChip
                      v-if="!sessionModelData || sessionEfforts.length"
                      :effort="sessionModelData?.effort ?? ''"
                      :efforts="sessionEfforts"
                      :default-effort="sessionDefaultEffort"
                      :disabled="composerLocked || !sessionModelData"
                      @select="selectEffort"
                    />
                    <PromptInputSubmit
                      :status="submitStatus"
                      :disabled="composerLocked"
                      :label="submitLabel"
                      @stop="cancel"
                    />
                  </div>
                </PromptInputFooter>
              </PromptInput>
            </div>
            </PromptInputProvider>
          </div>
          <!-- The quick starts, under the composer, exactly as the new-chat
               page's prototype draws them. -->
          <div v-if="isFreshChat && !batchGate" class="starters" data-testid="chat-starters">
            <button
              v-for="starter in starters"
              :key="starter.action"
              type="button"
              class="starter"
              data-testid="chat-starter"
              @click="runStarter(starter.action)"
            >
              <component :is="starter.icon" class="size-3.5" aria-hidden="true" />
              {{ t(starter.label) }}
            </button>
          </div>
          </template>
        </div>
      </main>
      <!-- The subagents this conversation dispatched, beside it: one tab each,
           mounted for as long as the tab is open so a draft, an attachment or
           a scroll position stays with the subagent it belongs to. -->
      <SubagentDrawer
        v-if="drawerVisible"
        :tabs="drawerRecords"
        :active="shownActive"
        :records="conversationSubagents"
        :seen="seenAgentActivity"
        :overlay="workbenchOverlay"
        :now="subagentNow"
        :plan-tabs="planTabs"
        :active-plan="planActive"
        :doc-tabs="docTabs"
        :active-doc="docActive"
        :order="drawerTabOrder"
        @select="selectSubagentTab"
        @close-tab="closeSubagentTab"
        @open="openSubagentTab"
        @collapse="collapseSubagentDrawer"
        @escape-key="planActive || docActive ? collapseSubagentDrawer() : handleSubagentEscape(shownActive)"
        @select-plan="selectPlanTab"
        @close-plan="closePlanTab"
        @select-doc="selectDocTab"
        @close-doc="closeDocTab"
      >
        <!-- The open plan documents: their own tabs beside the subagents', and
             the subagents stay mounted underneath so a draft, an attachment or
             a scroll position survives a look at the plan. -->
        <PlanDoc
          v-for="tab in planTabs"
          v-show="tab.id === planActive"
          :key="tab.id"
          :path="tab.path"
          :at="tab.at"
          :done="tab.done"
          :total="tab.total"
          :markdown="tab.markdown"
        />
        <!-- The documents a card head opened — a whole command, a whole title,
             a whole output — in the same drawer, beside everything else. -->
        <template v-for="tab in docTabs">
          <ToolDocCommand
            v-if="tab.kind === 'command'"
            v-show="tab.id === docActive && !planActive"
            :key="tab.id"
            :command="tab.command ?? tab.text"
          />
          <ToolDocOutput
            v-else-if="tab.kind === 'output' && outputSourceOf(tab)"
            v-show="tab.id === docActive && !planActive"
            :key="tab.id"
            :source="outputSourceOf(tab)!"
          />
          <ToolDocTitle
            v-else-if="tab.kind === 'title'"
            v-show="tab.id === docActive && !planActive"
            :key="tab.id"
            :text="tab.text"
          />
          <ArtifactPreview
            v-else-if="tab.kind === 'artifact' && tab.artifact"
            v-show="tab.id === docActive && !planActive"
            :key="tab.id"
            :artifact="tab.artifact"
          />
          <FileDoc
            v-else-if="tab.kind === 'file' && tab.file"
            v-show="tab.id === docActive && !planActive"
            :key="tab.id"
            :file="tab.file"
          />
        </template>
        <SubagentTab
          v-for="record in drawerRecords"
          v-show="!planActive && !docActive && record.agentId === shownActive"
          :key="record.agentId"
          :ref="(el) => setSubagentTabRef(record.agentId, el)"
          :record="record"
          :fold-state="browseStateFor(record.agentId).folds"
          :call-tasks="subagentCallTasks"
          :now="subagentNow"
          :scope="workbenchScope"
          :active-agent-id="shownActive"
          :pending-input="subagentPendingInput[record.agentId] ?? emptyPendingInputPreview()"
          :auto-continue="autoContinueForView(record.agentId)"
          :notice="subagentNotices[record.agentId] ?? null"
          :context="subagentContextTarget === record.agentId ? { data: subagentContextDebug, loading: subagentContextLoading } : null"
          :readonly="batchReadonly"
          @submit="(m) => handleSubagentSubmit(record.agentId, m)"
          @fold-change="(v) => updateAgentFold(record.agentId, v)"
          @open-agent="openSubagentTab"
          @open-doc="openDocTab"
          @stop="stopSubagent(record.agentId)"
          @pause="pauseSubagent(record.agentId)"
          @edit-last-queued="recallIntoTab(record.agentId)"
          @interrupt-run="interruptSubagentToSend(record.agentId)"
          @typed="cancelAutoContinue(record.agentId)"
          @escape-key="handleSubagentEscape(record.agentId)"
          @files-picked="(files) => onFilesPicked(files, record.agentId)"
          @cancel-auto-continue="cancelAutoContinue(record.agentId)"
          @refresh-context="openSubagentContext(record.agentId)"
          @dismiss-notice="subagentNotices[record.agentId] = null"
        />
      </SubagentDrawer>
      <!-- The agents on this machine (plan 200 §3): the same drawer the
           subagents use, opened from the top bar's identity blocks. -->
      <PeerDrawer
        v-if="peerDrawerOpen"
        :held="heldPeers"
        :files="peerDirectory.files"
        :same-tree="peerDirectory.sameTree"
        :other="peerDirectory.other"
        :other-total="peerDirectory.otherTotal"
        :page="peerDirectoryPage"
        :page-size="PEER_DIRECTORY_PAGE_SIZE"
        :now="peerNow"
        :overlay="workbenchOverlay"
        data-testid="peer-drawer"
        @close="peerDrawerOpen = false"
        @release="releasePeerMessage"
        @deny="denyPeerMessage"
        @page-change="changePeerPage"
      />
      <ChatWorkbench
        v-if="workbench.open.value && !isFreshChat && !drawerVisible"
        :records="runningRoster"
        :loading="rosterLoading"
        :error="rosterError"
        :overlay="workbenchOverlay"
        :scope="workbenchScope"
        :root-path="sessionProject?.root ?? ''"
        :requested-tab="workbench.requested.value"
        :hide-changes="notACodeConversation"
        @requested-tab-shown="workbench.consumed()"
        @close="workbench.close()"
        @view="viewRoster"
        @cancel="cancelRoster"
        @cancel-all="cancelAll"
        @insert-ref="insertWorkspaceRef"
        @open-plan="openPlanTab"
      />
      <FolderDialog
        v-if="folderOpen"
        :projects="projects"
        :initial-path="target?.root"
        @select="onFolderPick"
        @cancel="folderOpen = false"
      />
      <TrustDialog
        v-if="trustOpen && trustTarget"
        :target="trustTarget"
        @confirm="confirmTrust"
        @cancel="cancelTrust"
      />
      <!-- The project's MCP and language-server entries nobody has confirmed:
           a session re-resolves what it would load, and an entry the project
           declares waits for one answer on one panel before it can run. -->
      <ProjectServersConsentDialog
        :open="projectServersOpen"
        :mcp="projectServersMcp"
        :lsp="projectServersLsp"
        :busy="projectServersBusy"
        :error="projectServersError"
        @confirm="confirmProjectServers"
        @decline-all="declineAllProjectServers"
        @close="declineAllProjectServers"
      />
      <RewindDialog
        v-if="rewindTarget"
        :message="rewindTarget.content"
        :preview="rewindPreview"
        :busy="rewindBusy"
        :error="rewindError"
        @restore="applyRewind"
        @cancel="closeRewind"
      />
      <AttachSaveDialog
        :open="attachOpen"
        :project="attachProject"
        :files="attachRows"
        :initial-dir="attachDir"
        @confirm="confirmAttach"
        @cancel="closeAttach"
      />
    </div>
  </div>
</template>

<script setup lang="ts">
import { h, ref, computed, nextTick, onMounted, onUnmounted, watch, withDirectives, provide } from 'vue'
import { RouterLink, useRoute, useRouter } from 'vue-router'
import { CheckCircle, CircleAlert, Bot, ImageOff, PanelRight, FolderGit2, FolderPlus, FileText, Map, Hammer, Clock, History, Copy, ListChecks, ListTree, Lock, ChevronRight } from 'lucide-vue-next'
import { Alert, AlertDescription, AlertTitle } from '@repo/shadcn-vue/components/ui/alert'
import { Button } from '@repo/shadcn-vue/components/ui/button'
import ProjectPill from '@/components/chat/ProjectPill.vue'
import FolderDialog from '@/components/chat/FolderDialog.vue'
import RewindDialog from '@/components/chat/RewindDialog.vue'
import TrustDialog from '@/components/chat/TrustDialog.vue'
import ProjectServersConsentDialog from '@/components/chat/ProjectServersConsentDialog.vue'
import SessionHeartbeat from '@/components/chat/SessionHeartbeat.vue'
import BadgeComponent from '@/components/common/BadgeComponent.vue'
import SubagentCallCard from '@/components/chat/SubagentCallCard.vue'
import SubagentDrawer from '@/components/chat/SubagentDrawer.vue'
import SubagentTab from '@/components/chat/SubagentTab.vue'
import RunStatusLine from '@/components/chat/RunStatusLine.vue'
import SlashPickerCard from '@/components/chat/SlashPickerCard.vue'
import ActivityLine from '@/components/chat/ActivityLine.vue'
import ActivityFold, { type FoldState } from '@/components/chat/ActivityFold.vue'
import ActivityStep from '@/components/chat/ActivityStep.vue'
import PeerMessageCard from '@/components/chat/PeerMessageCard.vue'
import SessionAnchors from '@/components/chat/SessionAnchors.vue'
import { isAnchorMessage, sessionAnchorsOf } from '@/components/chat/sessionAnchors'
import PeerDeliveryCard from '@/components/chat/PeerDeliveryCard.vue'
import ProcessExitCard from '@/components/chat/ProcessExitCard.vue'
import PeerHeldBanner from '@/components/chat/PeerHeldBanner.vue'
import PeerDrawer from '@/components/chat/PeerDrawer.vue'
import PeerMark from '@/components/chat/PeerMark.vue'
import PlanUpdateCard from '@/components/chat/PlanUpdateCard.vue'
import ToolCallCard, { statusOf } from '@/components/chat/ToolCallCard.vue'
import ToolDocCommand from '@/components/chat/ToolDocCommand.vue'
import ToolDocOutput from '@/components/chat/ToolDocOutput.vue'
import ToolDocTitle from '@/components/chat/ToolDocTitle.vue'
import ThinkingCard from '@/components/chat/ThinkingCard.vue'
import ApprovalCard from '@/components/chat/ApprovalCard.vue'
import PlanApprovalDock from '@/components/chat/PlanApprovalDock.vue'
import BatchRunActions from '@/components/chat/BatchRunActions.vue'
import McpNotice from '@/components/chat/McpNotice.vue'
import ComposerPlusMenu from '@/components/chat/ComposerPlusMenu.vue'
import UserAttachments from '@/components/chat/UserAttachments.vue'
import ModelChip from '@/components/chat/ModelChip.vue'
import EffortChip from '@/components/chat/EffortChip.vue'
import ContextRing from '@/components/chat/ContextRing.vue'
import {
  Conversation,
  ConversationContent,
  ConversationScrollButton,
} from '@repo/elements/conversation'
import {
  Message,
  MessageContent,
  MessageResponse,
} from '@repo/elements/message'
import {
  Plan,
  PlanContent,
  PlanHeader,
  PlanTitle,
  PlanTrigger,
} from '@repo/elements/plan'
import {
  Task,
  TaskContent,
  TaskItem,
  TaskTrigger,
} from '@repo/elements/task'
import {
  PromptInput,
  PromptInputBody,
  PromptInputFooter,
  PromptInputHeader,
  PromptInputProvider,
  PromptInputSubmit,
} from '@repo/elements/prompt-input'
import ForebrainPromptTextarea, { type BotOption } from '@/components/ForebrainPromptTextarea.vue'
import ChatWorkbench from '@/components/chat/ChatWorkbench.vue'
import RunWorkedLine from '@/components/chat/RunWorkedLine.vue'
import ArtifactList from '@/components/chat/ArtifactList.vue'
import ArtifactPreview from '@/components/chat/ArtifactPreview.vue'
import RunErrorBlock from '@/components/chat/RunErrorBlock.vue'
import PendingInputQueuePopover from '@/components/PendingInputQueuePopover.vue'
import AutoContinueBanner from '@/components/chat/AutoContinueBanner.vue'
import BtwPanel from '@/components/chat/BtwPanel.vue'
import PaidTierBanner from '@/components/chat/PaidTierBanner.vue'
import LspRecommendationCard from '@/components/chat/LspRecommendationCard.vue'
import DiffView from '@/components/DiffView.vue'
import CompactionCard from '@/components/chat/CompactionCard.vue'
import GoalLine from '@/components/chat/GoalLine.vue'
import { FOREBRAIN_GOAL_EVALUATOR_AGENT_TYPE } from '@/lib/forebrainGatewayRuntime'
import { agentRosterConversationTarget, useAgentRoster } from '@/composables/useAgentRoster'
import { artifactsOfPresentFiles, displayPathOf, planArtifactOf, turnDeliverables, turnDiffTotals, type ArtifactView } from '@/lib/artifacts'
import { docTabFor } from '@/composables/useDocTabs'
import { useChatStream, workedLineOf, emptyPendingInputPreview, hasVisibleBlocks, stepHoldsNoCard, stoppedCardSaysNothing, timelineBlockKey, formatRuntimeStatusLabel, formatTransportRetryLine, type ChatMessage, type PlanBlock, type SubagentTranscript, type TimelineBlock } from '@/composables/useChatStream'
import { usePendingActions } from '@/composables/usePendingActions'
import { providePendingActions } from '@/composables/providePendingActions'
import { peerKindOf, peerSameTreeOf, providePeerDirectory } from '@/composables/providePeerDirectory'
import type { DocTab } from '@/composables/useDocTabs'
import { blockOnActivityLine, foldTurnSegments, groupActivityRuns } from '@/lib/activityRuns'
import { subagentPhase } from '@/lib/subagentStatus'
import { type PlanTab, type SessionPlan } from '@/composables/useSessionPlans'
import { planProgress, planTitle } from '@/lib/planProgress'
import { formatClock } from '@/lib/time'
import { taskStatusLabel, taskStatusVariant, type BatchRunFacts } from '@/lib/tasks'
import PlanDoc from '@/components/chat/PlanDoc.vue'
import { useLastSession } from '@/composables/useLastSession'
import { useTopbar } from '@/composables/useTopbar'
import { useWorkbench } from '@/composables/useWorkbench'
import { useWorkspaceTree, migrateWorkspaceTree } from '@/composables/useWorkspaceTree'
import { useChatSessions } from '@/composables/useChatSessions'
import { useSessionInfo, sessionHeaderTitle } from '@/composables/useSessionInfo'
import { usePrimaryAgents } from '@/composables/usePrimaryAgents'
import { getErrorMessage, forebrainApi, type AgentRosterRow, type PeerHeldRow, type ProjectRecord, type ProjectServerPendingRow, type RewindPreview, type SessionContextDebug, type SessionModelOption, type SessionModelResponse, type SlashCommandRecord, type WorkspaceScope } from '@/lib/api'
import { targetFromFolder, targetFromProject, type ProjectTarget } from '@/lib/projectTarget'
import { formatProviderError } from '@/lib/providerError'
import { isAllowedAttachmentType, type ComposerSubmission, type PickedFile, type SubmittedAttachment } from '@/lib/composerSubmission'
import AttachSaveDialog, { type AttachFileRow } from '@/components/chat/AttachSaveDialog.vue'
import tip from '@/directives/tip'
import { sessionTitleFromContent } from '@/lib/sessionTitle'
import { sessionModelOptionInForce } from '@/lib/sessionModel'
import { useI18n } from '@/locales'
import type { I18nKey } from '@/locales'
import { captureHostParam, isNativeWebviewHost, isVscodeHost, openFileLineKey, sendFileRangeToHost } from '@/lib/fileLineLinks'
import FileDoc from '@/components/chat/FileDoc.vue'
// The panel's iframe URL names the host once; write it down before any
// navigation drops the query, so every later page still knows it is embedded.
captureHostParam()
const { lastSessionId } = useLastSession()
const workbench = useWorkbench()

/** Only agents actually running reach the workbench card and the toggle's
 *  badge: an idle primary in the roster is not a live agent. */
const runningRoster = computed(() =>
  rosterRecords.value.filter((row) => String(row.status ?? '').trim().toLowerCase() === 'running'))

// Below lg the workbench overlays the conversation instead of narrowing it.
const workbenchOverlay = ref(false)
let workbenchMq: MediaQueryList | null = null
function syncWorkbenchOverlay() {
  workbenchOverlay.value = workbenchMq?.matches ?? false
}

/** The open conversation's own facts — title and project — read from the
 * session itself by id, not from the drawer's list. */
const { sessionInfo, loadSessionInfo } = useSessionInfo()

/** The project the open conversation belongs to, when it belongs to one. */
const sessionProject = computed(() => sessionInfo.value?.project ?? null)

/** The words of the thread's first user message: what the engine names a
 *  session after, and therefore what the top bar calls it until it has. */
const firstUserText = computed(() => {
  const first = messages.value.find((message) => message.role === 'user')
  return first ? String(first.content ?? '') : ''
})

/** The conversation's name, read from the session itself. A session the server
 *  has not titled yet is named by what the engine will name it after: its first
 *  user message, first line, at most 50 characters (plan 072). */
const sessionTitle = computed(() => {
  const info = sessionInfo.value
  // A title equal to the session id is the placeholder a fresh row carries.
  const titled = info && info.title && info.title !== sessionId.value ? info : null
  const temporary = sessionTitleFromContent(firstUserText.value)
  return sessionHeaderTitle(titled, temporary || t('nav.chat'))
})
const { t, locale } = useI18n()
const router = useRouter()

// ---- The conversation's row in the shell's top bar (plan 016 step 1) ----

const { set: setTopbar } = useTopbar()

/**
 * A refusal that says this conversation is already running a turn: it is the
 * thread's to say, not the composer's — the words wait in the composer whole
 * while the notice names why nothing went. The code is kept, so the sentence
 * follows the viewer's language for as long as it is on screen.
 */
// The code the runtime sent, not a guessed one: the same refusal has two
// sentences — running here, running on another surface — and only the runtime
// knows which one happened (prototype :3854).
const busyNotice = ref('')
const busyNoticeText = computed(() => busyNotice.value
  ? (formatProviderError({ code: busyNotice.value }, locale.value) ?? '')
  : '')

// The factories run inside the shell's render, so the row tracks this
// conversation's own state — title, project, heartbeat, roster — without the
// page re-registering anything.

/**
 * A batch execution read here rather than in the conversation page (plan 153):
 * the run page mounts this view with the facts its own page loaded, and the
 * view answers with the acts it may not perform itself — the page owns the
 * gateway calls, this view owns the reading.
 */
const props = withDefaults(defineProps<{
  taskRun?: BatchRunFacts | null
}>(), { taskRun: null })

const emit = defineEmits<{
  (e: 'batch-stop'): void
  (e: 'batch-continue'): void
  (e: 'batch-rerun'): void
}>()

/** The execution this page was opened on, when it was opened that way. */
const batchTask = computed(() => props.taskRun)
/** Whether this conversation runs as a batch execution at all: the session's
 *  own frozen type, which is what an old link into one still carries. */
const batchSession = computed(() => String(sessionInfo.value?.projectType ?? '').trim().toLowerCase() === 'batch')
/**
 * A batch conversation is read-only here (owner 2026-10-27): no composer, no
 * queue, no mode switch — the engine never gives a batch session the asking
 * tools, and nobody joins an unattended run. The read-only bar takes the
 * composer's place, and the top bar offers only what a viewer may do.
 */
const batchReadonly = computed(() => Boolean(batchTask.value) || batchSession.value)
/** Office creative work and batch executions do not change the project's own
 *  files (owner 2026-10-27): their workbench offers no 变更文件 tab. */
const notACodeConversation = computed(() => {
  const type = String(sessionInfo.value?.projectType ?? '').trim().toLowerCase()
  return type === 'office' || type === 'batch'
})
const batchModelLabel = computed(() => String(batchTask.value?.model ?? '').trim())

setTopbar({
  // A batch execution is read, never joined (plan 153 A11): the row names the
  // task it belongs to and which run of it this is, carries the run's state
  // beside that, and offers only the acts this state allows. An old link into
  // a batch conversation has no task to name, so it keeps the ordinary title.
  leading: () => (batchTask.value
    ? (() => {
      const run = batchTask.value!
      return [
        h('div', { class: 'forebrain-topbar-crumb' }, [
          h(RouterLink, {
            to: `/projects/${encodeURIComponent(run.projectId)}/tasks/${encodeURIComponent(run.taskId)}`,
            class: 'font-medium text-[var(--forebrain-brand-1)] hover:underline',
            'data-testid': 'batch-run-crumb-task',
          }, { default: () => run.title }),
          h(ChevronRight, { class: 'size-3.5 text-[var(--forebrain-muted-text)]', 'aria-hidden': 'true' }),
          withDirectives(h('span', {
            class: 'forebrain-topbar-name font-mono',
            'data-testid': 'batch-run-crumb-name',
          }, t('tasks.runHead', { n: run.seq })), [[tip, t('tasks.runHead', { n: run.seq }), 'bottom', { trunc: true }]]),
        ]),
        h(BadgeComponent, {
          variant: taskStatusVariant(String(run.status)),
          'data-testid': 'batch-run-status',
        }, { default: () => taskStatusLabel(String(run.status)) }),
        h(BatchRunActions, {
          status: String(run.status),
          onStop: () => emit('batch-stop'),
          onContinue: () => emit('batch-continue'),
          onRerun: () => emit('batch-rerun'),
        }),
      ]
    })()
    : (isFreshChat.value ? [] : [
      withDirectives(h('span', {
        class: 'forebrain-topbar-title',
        'data-testid': 'chat-session-title',
      }, sessionTitle.value), [[tip, sessionTitle.value, 'bottom', { trunc: true }]]),
    // A project's conversation says whose it is and leads back to that
    // project's space, where its sessions are listed.
    ...(sessionProject.value ? [(() => {
      const project = sessionProject.value!
      return withDirectives(h(RouterLink, {
        to: `/projects/${encodeURIComponent(project.id)}/overview`,
        class: 'chat-project-tag',
        'data-testid': 'chat-project-tag',
      }, { default: () => [h(FolderGit2, { 'aria-hidden': 'true' }), project.name] }), [[tip, t('chat.openProjectSpace'), 'bottom']])
    })()] : []),
    ])),
  trailing: () => [
    // The agents working in this directory (plan 200 §3): their identity blocks
    // stacked, with the count beside them. It is the one control that says the
    // machine has other people on it, and it opens the drawer that names them.
    ...(sessionId.value && !isFreshChat.value && peerCrowd.value.length ? [h('button', {
      type: 'button',
      class: 'forebrain-chip-btn peer-crowd',
      'aria-expanded': String(peerDrawerOpen.value),
      'aria-label': t('chat.peerCrowdAria', { count: peerCrowd.value.length }),
      'data-testid': 'peer-drawer-toggle',
      onClick: togglePeerDrawer,
    }, [
      h('span', { class: 'peer-crowd-stack' }, peerCrowd.value.slice(0, 3).map((agent) => h(PeerMark, {
        mark: agent.mark,
        tone: agent.tone,
        name: agent.name,
        kind: agent.name.includes('.') ? 'sub' : 'agent',
      }))),
      h('span', { class: 'peer-crowd-count' }, String(peerCrowd.value.length)),
    ])] : []),
    // The conversation's own prompts (plan 548): the way into the anchor list
    // when the rail is hidden (a narrow pane) or the reader would rather pick
    // from the list than hover the ticks.
    ...(sessionId.value && !isFreshChat.value && !batchReadonly.value && anchorCount.value > 0 ? [h('button', {
      type: 'button',
      class: 'forebrain-chip-btn',
      'aria-haspopup': 'listbox',
      'aria-expanded': String(anchorsOpen.value),
      'data-testid': 'session-anchors-toggle',
      onClick: () => { anchorsOpen.value = !anchorsOpen.value },
    }, [
      h(ListTree, { class: 'size-3.5', 'aria-hidden': 'true' }),
      h('span', {}, t('chat.anchors')),
      h('span', { class: 'forebrain-chip-count' }, String(anchorCount.value)),
    ])] : []),
    // The heartbeat is this conversation's, so its control sits in the
    // conversation's row; without a conversation there is nothing for it to
    // ask again — and a batch execution is nobody's to schedule.
    ...(sessionId.value && !batchReadonly.value ? [h(SessionHeartbeat, { sessionId: sessionId.value })] : []),
    // The subagent drawer answers for this conversation's subagents, so its
    // control appears with the first one dispatched — never before.
    ...(!isFreshChat.value && conversationSubagents.value.length ? [h('button', {
      type: 'button',
      class: 'forebrain-chip-btn',
      'aria-pressed': String(drawerVisible.value),
      'data-testid': 'subagent-drawer-toggle',
      onClick: toggleSubagentDrawer,
    }, [
      h(Bot, { class: 'size-3.5', 'aria-hidden': 'true' }),
      h('span', {}, t('chat.subagentDrawer')),
      // The badge counts what is running now, not what is open.
      ...(runningSubagentCount.value ? [h('span', { class: 'forebrain-chip-count' }, String(runningSubagentCount.value))] : []),
    ])] : []),
    // The third column belongs to a conversation: a new chat has none yet.
    ...(isFreshChat.value ? [] : [h('button', {
      type: 'button',
      class: 'forebrain-chip-btn',
      'aria-pressed': String(workbench.open.value),
      'data-testid': 'workbench-toggle',
      onClick: () => workbench.toggle(),
    }, [
      h(PanelRight, { class: 'size-3.5', 'aria-hidden': 'true' }),
      h('span', {}, t('chat.workbench')),
    ])]),
  ],
})

const promptRef = ref<InstanceType<typeof ForebrainPromptTextarea> | null>(null)
// How many files the composer takes for one message.
const composerMaxFiles = 5
const availableBots = ref<BotOption[]>([])
const botsFetchDone = ref(true)

// ---- "Save to" attach dialog (plan 030) ----

/** The files a paste, drop or pick handed up, waiting to be saved. */
const attachPending = ref<PickedFile[]>([])
const attachProject = ref<{ id: string; name: string } | null>(null)
/** The project's last attach directory the dialog opens on ('' is the root). */
const attachDir = ref('')
const attachOpen = ref(false)
/** Which composer the files being saved belong to: a subagent's tab, or the
 *  conversation's own when empty. */
const attachTarget = ref('')
/** The attach upload in flight, so a send that races it waits, not drops it. */
let pendingAttachUpload: Promise<void> | null = null

const attachRows = computed<AttachFileRow[]>(() =>
  attachPending.value.map((f) => ({
    filename: f.filename,
    size: f.file.size,
    mediaType: f.mediaType,
    fromClipboard: f.fromClipboard ?? false,
  })))

// ---- New-conversation project picker (plan 029) ----

/**
 * A brand-new conversation — no session opened yet — shows the greeting, the
 * project pill and the quick starts. A conversation that exists (even one with
 * no messages yet, opened from the project space) keeps the plain composer.
 */
const isFreshChat = computed(() =>
  !sessionId.value && !messages.value.length && !isStreaming.value)


const projects = ref<ProjectRecord[]>([])
const target = ref<ProjectTarget | null>(null)
const pillRef = ref<InstanceType<typeof ProjectPill> | null>(null)
const pillInvalid = ref(false)
const folderOpen = ref(false)
const trustOpen = ref(false)
const trustTarget = ref<ProjectTarget | null>(null)
let trustResolver: ((ok: boolean) => void) | null = null
// The project a new conversation's first message just created, shown once as
// a system line at the top of its thread.
const createdLine = ref<{ name: string } | null>(null)

// ---- Rewind to before a message (plan 033) ----

/** The message the open rewind dialog targets, and the preview it loaded. */
const rewindTarget = ref<ChatMessage | null>(null)
const rewindPreview = ref<RewindPreview | null>(null)
const rewindBusy = ref(false)
const rewindError = ref('')
/** The system line under the thread after a rewind, until a new message fixes it. */
const rewindLine = ref<{ text: string } | null>(null)

function firstLineText(text: string): string {
  const line = String(text ?? '').split('\n')[0] ?? ''
  return line.length > 60 ? `${line.slice(0, 60)}…` : line
}

/** Opens the confirm dialog for one user message, loading its file preview. */
async function openRewind(msg: ChatMessage) {
  if (isStreaming.value) return
  const sid = String(sessionId.value ?? '').trim()
  if (!sid) return
  let target = msg
  let rowId = Number(msg.rowId ?? 0)
  if (!rowId) {
    // A message sent live has no row id yet: the messages API is its source
    // (plan 033), so read the transcript back and find it there. Its ordinal
    // among the user messages is what identifies it across the reload, whose
    // ids differ from the live ones.
    const ordinal = messages.value.filter((m) => m.role === 'user').findIndex((m) => m.id === msg.id)
    await loadMessages(sid)
    const users = messages.value.filter((m) => m.role === 'user')
    const match = ordinal >= 0
      ? users[ordinal]
      : users.find((m) => m.content === msg.content)
    rowId = Number(match?.rowId ?? 0)
    if (!rowId) return
    target = match ?? msg
  }
  rewindTarget.value = target
  rewindPreview.value = null
  rewindError.value = ''
  try {
    rewindPreview.value = await forebrainApi.rewindPreview(sid, rowId)
  } catch (cause) {
    rewindError.value = getErrorMessage(cause)
  }
}

function closeRewind() {
  rewindTarget.value = null
  rewindPreview.value = null
  rewindError.value = ''
}

/** Copies one message's text, as the hover action offers. */
async function copyMessage(msg: ChatMessage) {
  try {
    await navigator.clipboard.writeText(String(msg.content ?? ''))
  } catch {
    // A denied clipboard is not worth an error line: the copy just did not happen.
  }
}

/** Runs the rewind the dialog confirmed: removes the trailing bubbles, puts the
 * anchor back in the composer, and leaves the undo line. */
async function applyRewind(payload: { mode: 'both' | 'chat' | 'code'; keepPaths: string[] }) {
  const sid = String(sessionId.value ?? '').trim()
  const rowId = Number(rewindTarget.value?.rowId ?? 0)
  if (!sid || !rowId || rewindBusy.value) return
  rewindBusy.value = true
  rewindError.value = ''
  try {
    const res = await forebrainApi.rewind(sid, { messageId: rowId, mode: payload.mode, keepPaths: payload.keepPaths })
    rewindLine.value = {
      text: payload.mode === 'code'
        ? t('chat.rewindDoneCode', { n: res.restored.length, text: firstLineText(res.anchorText) })
        : t('chat.rewindDoneBoth', { n: res.restored.length }),
    }
    promptRef.value?.restoreSubmission({ text: res.anchorText, attachments: [], mentionImages: [] })
    closeRewind()
    await loadMessages(sid)
  } catch (cause) {
    const detail = getErrorMessage(cause)
    rewindError.value = detail === 'session_busy' ? t('chat.rewindBusy') : detail
  } finally {
    rewindBusy.value = false
  }
}

/** Undoes the pending rewind: files and conversation come back. */
async function undoRewind() {
  const sid = String(sessionId.value ?? '').trim()
  if (!sid) return
  try {
    await forebrainApi.rewindUndo(sid)
    rewindLine.value = null
    await loadMessages(sid)
  } catch (cause) {
    error.value = getErrorMessage(cause)
  }
}

const starters: Array<{ icon: unknown; label: I18nKey; action: string }> = [
  { icon: FileText, label: 'chat.starterInit', action: '/init' },
  { icon: Map, label: 'chat.starterPlan', action: '@plan' },
  { icon: Hammer, label: 'chat.starterSkill', action: '@workshop' },
  { icon: Clock, label: 'chat.starterCron', action: '@cron' },
]

async function loadProjects() {
  try {
    projects.value = await forebrainApi.projectsList({ sort: 'updated', requireDir: true })
  } catch {
    projects.value = []
  }
}

/**
 * The project the pill preselects: the one the last-used conversation belonged
 * to, so a new chat picks up where the user left off.
 */
async function defaultTarget() {
  const lid = String(lastSessionId.value ?? '').trim()
  if (!lid) return null
  try {
    const info = await forebrainApi.chatSession(lid)
    if (!info.project) return null
    const match = projects.value.find((p) => p.id === info.project?.id)
    if (match) return targetFromProject(match)
    return {
      projectId: info.project.id,
      name: info.project.name,
      root: '',
      isNew: false,
      trustLevel: 'trusted',
      projectType: info.project.projectType,
    } as ProjectTarget
  } catch {
    return null
  }
}

function pickTarget(next: ProjectTarget) {
  target.value = next
  pillInvalid.value = false
}

/**
 * The picked project when it is a batch one (plan 153). A batch project's work
 * is its tasks, not a conversation: the engine never gives a batch session the
 * asking tools, so the new-chat page offers the task page instead of a composer
 * that could not be used.
 */
const batchTarget = computed(() =>
  (target.value && target.value.projectType === 'batch' ? target.value : null))
const batchGate = computed(() => isFreshChat.value && Boolean(batchTarget.value))

/** The picked batch project's task page — and, for 新建任务, the flag its
 *  dialog opens on. The page itself arrives with plan 153's task segment. */
function openBatchTasks(newTask: boolean) {
  const id = String(batchTarget.value?.projectId ?? '')
  if (!id) return
  void router.push({ path: `/projects/${encodeURIComponent(id)}/tasks`, query: newTask ? { new: '1' } : {} })
}

function openFolderDialog() {
  folderOpen.value = true
}

function onFolderPick(path: string) {
  folderOpen.value = false
  const existing = projects.value.find((p) => p.root === path)
  target.value = targetFromFolder(path, existing)
  pillInvalid.value = false
}

/** A pick from the composer's "+" menu: the goal command or a skill's command
 *  goes into the composer the way a quick start does, ready for its argument. */
function insertPlusCommand(text: string) {
  promptRef.value?.restoreSubmission({ text, attachments: [], mentionImages: [] })
}

function runStarter(action: string) {
  if (action === '@plan') {
    // The Plan starter switches the conversation into Plan mode through the
    // gateway's switch_mode op, the same path the plan switch in the "+" sheet uses.
    void selectMode('plan')
    return
  }
  if (action === '@workshop') {
    void router.push({ name: 'workshop' })
    return
  }
  if (action === '@cron') {
    // Cron lives in a project space (web plan 035); until then jump to the
    // project space.
    void router.push({ name: 'projects' })
    return
  }
  promptRef.value?.restoreSubmission({ text: `${action} `, attachments: [], mentionImages: [] })
}

/**
 * Ask once whether a directory nobody has judged may be trusted — the same
 * question, and the same record, as the terminal's launch prompt. Resolves
 * with the user's answer.
 */
function askTrust(t: ProjectTarget): Promise<boolean> {
  trustTarget.value = t
  trustOpen.value = true
  return new Promise((resolve) => {
    trustResolver = resolve
  })
}

async function confirmTrust() {
  const t = trustTarget.value
  trustOpen.value = false
  if (t) {
    try {
      await forebrainApi.hostTrustSet(t.root, true)
      t.trustLevel = 'trusted'
    } catch {
      // A failure to record the decision still lets the send proceed: the
      // prompt is an added gate, not the mechanism.
    }
  }
  trustResolver?.(true)
  trustResolver = null
}

function cancelTrust() {
  trustOpen.value = false
  trustResolver?.(false)
  trustResolver = null
}

/**
 * Writes the model, effort and approval preset a new chat's chips were set to
 * onto the conversation its first message just opened. A write that fails
 * leaves that conversation on the default; the chips then read what it really
 * runs on, so nothing claims a choice the server does not hold.
 */
async function applyDraftChoices(id: string) {
  const model = draftModel.value
  const preset = composerPlusRef.value?.takeDraft() ?? null
  draftModel.value = null
  const writes: Promise<unknown>[] = []
  if (model) writes.push(forebrainApi.saveSessionModel(id, model).catch(() => undefined))
  if (preset) writes.push(forebrainApi.sessionPreset(id, preset).catch(() => undefined))
  await Promise.all(writes)
}

/**
 * Open the conversation this send belongs to: the current one, or a new one in
 * the picked project. Returns null when nothing was opened — no project picked
 * (the pill is marked) or the trust prompt was declined — so the caller keeps
 * the message in the composer.
 */
async function ensureSessionForSend(): Promise<string | null> {
  if (sessionId.value) return sessionId.value
  const picked = target.value
  if (!picked) {
    pillInvalid.value = true
    pillRef.value?.focus()
    return null
  }
  if (picked.trustLevel === 'unknown') {
    const trusted = await askTrust(picked)
    if (!trusted) return null
  }
  try {
    const created = await forebrainApi.chatSessionCreate({
      ...(picked.projectId ? { projectId: picked.projectId } : { folder: picked.folder }),
    })
    createdLine.value = created.created ? { name: created.project?.name ?? picked.name } : null
    // What the chips were set to before there was a conversation becomes this
    // conversation's own choice, ahead of its first turn (and before the page
    // re-reads the session's chips, so they show what it will really run on).
    await applyDraftChoices(created.id)
    sessionId.value = created.id
    // The tree the pill's project already loaded is this conversation's file
    // view now: carry it over so the first send does not flash an empty tree.
    migrateWorkspaceTree({ projectId: picked.projectId }, { sessionId: created.id })
    // The address bar is the one source of the open session; `new` has done
    // its job and is dropped.
    await router.replace({ query: { session: created.id } })
    return created.id
  } catch (cause) {
    const message = getErrorMessage(cause)
    if (message.includes('session_directory_missing')) {
      composerNotice.value = {
        title: t('chat.messageNotSent'),
        detail: t('chat.sessionDirMissing', { dir: picked.root }),
      }
    } else {
      composerNotice.value = { title: t('chat.messageNotSent'), detail: message }
    }
    return null
  }
}

/**
 * A file the user attached is saved into the project before the message is
 * sent. The conversation is opened first — an upload belongs to a session, and
 * a project is where it lands, so no project picked marks the pill exactly as
 * a send would — then the "save to" dialog is shown. Nothing uploads until it
 * is confirmed; a cancel simply drops the files.
 *
 * `agentId` names the composer the files came from: a subagent's tab while it
 * is open, the conversation's own composer otherwise.
 */
async function onFilesPicked(files: PickedFile[], agentId = '') {
  const allowed = files.filter((f) => isAllowedAttachmentType(f.mediaType, f.filename))
  if (!allowed.length) return
  const opened = await ensureSessionForSend()
  if (!opened) return
  const project = await attachProjectFor(opened)
  if (!project) return
  attachTarget.value = String(agentId ?? '').trim()
  attachPending.value = allowed
  attachProject.value = { id: project.id, name: project.name }
  attachDir.value = project.lastAttachDir ?? ''
  attachOpen.value = true
}

/** The project a conversation belongs to, in the shape the dialog needs. */
async function attachProjectFor(session: string): Promise<{ id: string; name: string; lastAttachDir: string } | null> {
  try {
    const info = await forebrainApi.chatSession(session)
    if (!info.project) return null
    return { id: info.project.id, name: info.project.name, lastAttachDir: info.project.lastAttachDir ?? '' }
  } catch {
    return null
  }
}

function closeAttach() {
  attachOpen.value = false
  attachPending.value = []
  attachTarget.value = ''
}

/** Save the waiting files into dir and hand them to the composer, which sends
 *  them by id with the next message. A send that lands before the upload
 *  finishes waits for it (waitForPendingAttachUpload), so an attachment
 *  confirmed and sent in quick succession is never dropped. */
async function confirmAttach(dir: string) {
  const session = sessionId.value
  const pending = attachPending.value
  if (!session || !pending.length) {
    closeAttach()
    return
  }
  const run = (async () => {
    const uploaded: SubmittedAttachment[] = []
    for (const item of pending) {
      try {
        const res = await forebrainApi.filesUpload(item.file, session, dir)
        uploaded.push({ fileId: res.fileId, filename: item.filename, mediaType: item.mediaType })
      } catch (error) {
        // The dialog stays open so the user can retry; nothing the user
        // attached is lost.
        composerNotice.value = {
          title: t('chat.messageNotSent'),
          detail: `${t('chat.uploadFailed', { name: item.filename })}\n${getErrorMessage(error)}`,
        }
        return
      }
    }
    const target = attachTarget.value
    if (target) subagentComposer(target)?.addUploaded(uploaded)
    else promptRef.value?.addUploaded(uploaded)
  })()
  pendingAttachUpload = run
  try {
    await run
  } finally {
    if (pendingAttachUpload === run) pendingAttachUpload = null
  }
  closeAttach()
}

/** A send that lands while an attach upload is in flight waits for it: the
 *  attachment must be in the composer before the message takes what it holds.
 *  A failed upload resolves too — the message then carries no attachment, and
 *  the failure is already shown. */
async function waitForPendingAttachUpload() {
  while (pendingAttachUpload) {
    await pendingAttachUpload
  }
}

// A message the runtime sent on the person's behalf says who sent it, above
// the words; an origin this build does not know says nothing at all.
function originLabel(origin?: string): string {
  if (origin === 'heartbeat') return t('chat.originHeartbeat')
  if (origin === 'cron') return t('chat.originCron')
  return ''
}

function insertWorkspaceRef(path: string) {
  // Routed through the shared engine so a clicked image is attached rather
  // than named, exactly as picking it from the @ menu would be.
  void promptRef.value?.insertWorkspacePath?.(path)
}

function markNextSubmissionAsQueued() {
  nextSubmissionDisposition.value = 'queue'
}

/** The caret goes where the reader's next words belong: an ask card's
 *  「和它聊聊」drops the question and hands the turn back to the composer. */
function focusComposer() {
  void nextTick(() => promptRef.value?.focus())
}

/** The conversation's own queue: taking the newest queued message back into
 *  the composer. A subagent's queue is its tab's, handled in that tab. */
async function restoreLastQueuedMessage() {
  const submission = await editLastQueuedMessage()
  if (!submission) return
  promptRef.value?.restoreSubmission(submission)
}

async function interruptAndSendPendingSteers() {
  await sendPendingSteersAfterInterrupt()
}

const { sessions, fetchSessions } = useChatSessions()

const route = useRoute()
const { refreshToken, adoptActivePrimaryAgent, activeId: activePrimaryId } = usePrimaryAgents()

/**
 * Answers the picker a slash command put on a notice. A primary agent picked
 * from /agent is a tenant switch, which the rest of the page follows the way
 * it follows the agent switcher.
 */
async function pickFromNotice(msg: ChatMessage, value: string) {
  if (!msg.id || !msg.picker || msg.picked !== undefined) return
  await choose(msg.id, { command: msg.picker.command, value })
  if (msg.picker.command === 'agent') {
    // This conversation belongs to the agent being left; it leaves the
    // address bar before the page is rebuilt for the new tenant, the same
    // order the rail's switcher follows.
    if (value !== activePrimaryId.value && route.query.session) {
      await router.replace({ query: { ...route.query, session: undefined } })
    }
    await adoptActivePrimaryAgent()
  }
}
const {
  records: rosterRecords,
  loading: rosterLoading,
  error: rosterError,
  loadRoster,
  cancelRoster,
  cancelAll,
} = useAgentRoster()

const {
  sessionId,
  mode,
  isStreaming,
  error,
  messages,
  sessionArtifacts,
  historyLoading,
  historyError,
  subagents,
  subagentCallTasks,
  subagentNow,
  mcpStatus,
  autoContinueForView,
  cancelAutoContinue,
  paidTierOffer,
  usePaidTier,
  dismissPaidTierOffer,
  suggestion,
  acceptSuggestion,
  dismissSuggestion,
  heldPeers,
  peerDirectory,
  peerDirectoryPage,
  refreshPeerDirectory,
  answerPeerHeld,
  lspRecommendation,
  pendingActionsVersion,
  contextSignals,
  pendingInputPreview,
  subagentPendingInput,
  subagentReturnedDraft,
  runtimeStatus,
  takeSubagentReturnedDraft,
  sendToSubagent,
  recallSubagentInput,
  pauseSubagent,
  interruptSubagentToSend,
  loadSubagentContext,
  loadSubagentBudget,
  returnedDraft,
  takeReturnedDraft,
  takeReturnedNotice,
  takeReturnedNoticeCode,
  send,
  switchMode,
  choose,
  editLastQueuedMessage,
  cancel,
  sendPendingSteersAfterInterrupt,
  loadMessages,
  loadOlderMessages,
  olderLoading,
  olderExhausted,
  switchToSession,
  resetForNewChat,
  rebindSessionObserver,
  sideQuestions,
} = useChatStream({ sideQuestions: true })

// The peer directory, shared down the tree: a subagent's letter cards ask the
// same two lookups of it the conversation's own letters do.
providePeerDirectory(peerDirectory)

// ---- The conversation's anchors (plan 548) ----
/** Whether the anchor list is open; the top bar's button toggles it and the
 *  component closes it (`v-model:list-open`). */
const anchorsOpen = ref(false)
const sessionAnchorsRef = ref<InstanceType<typeof SessionAnchors> | null>(null)
/** How many prompts the loaded transcript holds — the top bar's way in. */
const anchorCount = computed(() => sessionAnchorsOf(messages.value).length)

/**
 * The file view this page's composer and workbench address: the open
 * conversation, or — before it exists — the project the composer's pill has
 * chosen. It is the scope the tree, the @ picker and a picked image all
 * resolve their root from.
 */
const workbenchScope = computed<WorkspaceScope>(() => {
  const sid = String(sessionId.value ?? '').trim()
  if (sid) return { sessionId: sid }
  const pid = String(target.value?.projectId ?? '').trim()
  if (pid) return { projectId: pid }
  return {}
})
const { refresh: workspaceTreeRefresh } = useWorkspaceTree(workbenchScope)

/**
 * drawnBlocks is what the timeline draws: the message's blocks, minus a card
 * the runtime withholds (the exit-plan gate's wait) and a card a stop left
 * with nothing to say. A `present_files` call is drawn — as its head alone
 * (ToolCallCard's headOnly); its block stays on the message whole, and the
 * delivery group and the fallbacks behind it read the files from it.
 */
function drawnBlocks(blocks?: ChatMessage['blocks']): NonNullable<ChatMessage['blocks']> {
  return (blocks ?? []).filter((block) =>
    !(block.kind === 'tool' && (stepHoldsNoCard(block.step) || stoppedCardSaysNothing(block.step))))
}

/**
 * The turn's blocks folded into activity-line runs (owner 2026-10-25): the
 * turn's own action cards hang on one line, everything else keeps its place.
 */
function activityRunsOf(msg: ChatMessage) {
  return groupActivityRuns(drawnBlocks(msg.blocks), blockOnActivityLine)
}

/**
 * The turn as the reader meets it (owner 2026-11-28): its work behind one
 * fold, the answer it ends on, and the lifecycle's cards in their own places.
 */
function turnSegmentsOf(msg: ChatMessage) {
  return foldTurnSegments(activityRunsOf(msg))
}

/** Where the turn's first fold sits, or -1 when it has none. */
function firstFoldIndexOf(msg: ChatMessage): number {
  return turnSegmentsOf(msg).findIndex((seg) => seg.kind === 'fold')
}

/**
 * What the turn is doing now, in the words the call cards already use: a gate
 * waiting on the reader — a tool card's, or the plan approval that waits at
 * the input's place — the live run, or a turn that has settled.
 */
function foldStateOf(msg: ChatMessage): FoldState {
  if (msg.role !== 'assistant') return 'done'
  for (const block of msg.blocks ?? []) {
    if (block.kind === 'tool' && gatePendingOf(msg, block.step.stepId)) return 'awaiting'
  }
  // The plan approval is not parked on a tool card, so the lookup above never
  // sees it. It is the conversation's own planner that is waiting: its turn is
  // the last assistant message while the approval is pending, and that turn
  // waits on the reader like any gated one.
  if (exitPlanPending.value && lastAssistantMessage() === msg) return 'awaiting'
  const last = messages.value[messages.value.length - 1]
  if (isStreaming.value && last === msg) return 'running'
  return 'done'
}

/** The conversation's latest assistant turn. */
function lastAssistantMessage(): ChatMessage | undefined {
  for (let i = messages.value.length - 1; i >= 0; i--) {
    const message = messages.value[i]
    if (message?.role === 'assistant') return message
  }
  return undefined
}

/**
 * When a turn failed, in milliseconds: the run's own end when the row carried
 * one, else the moment the row was written. The error card hands it to the log
 * page's window (plan 288).
 */
function failedAtOf(msg: ChatMessage): number {
  const finished = msg.runFinishedAt ? Date.parse(msg.runFinishedAt) : Number.NaN
  if (!Number.isNaN(finished)) return finished
  return msg.createdAt ?? Date.now()
}

/** The turn's todo card, when the turn has one (it opens the line). */
function planUpdateOf(msg: ChatMessage) {
  if (msg.role !== 'assistant') return undefined
  return latestPlanUpdate(msg)
}

/**
 * The conversation's delivered files by the run that delivered them, built
 * once per list: a turn asks for its own run's rows, and the page never
 * re-scans the whole list for every message on every render.
 */
const artifactsByRun = computed(() => {
  // globalThis.Map: this file imports the map icon under the name Map.
  const byRun = new globalThis.Map<string, ArtifactView[]>()
  for (const artifact of sessionArtifacts.value) {
    const runId = String(artifact.runId ?? '').trim()
    if (!runId) continue
    const rows = byRun.get(runId)
    if (rows) rows.push(artifact)
    else byRun.set(runId, [artifact])
  }
  return byRun
})

/**
 * The files this turn delivered, as the one group that closes it (plan 153
 * A7, owner 2026-10-27): the kept plan, the files each `present_files` card of
 * the turn named, what the run's end frame listed, and — for a turn whose
 * frame is gone — what the conversation's artifact list holds for its run,
 * merged by file path (one row per file, the later version's content in the
 * first place). The cards themselves draw no files: this group is the one
 * place they are met, under the turn's last words.
 *
 * The group is what a finished turn hands over: a turn that failed or was
 * stopped delivers nothing (owner 2026-11-23), whatever it presented or
 * registered on the way. A turn that recorded no run-end keeps its files.
 */
function deliverablesOf(msg: ChatMessage): ArtifactView[] {
  if (msg.role !== 'assistant') return []
  if (msg.completedNormally === false) return []
  const sid = String(sessionId.value ?? '').trim()
  const presented: ArtifactView[] = []
  const plan: ArtifactView[] = []
  for (const block of msg.blocks ?? []) {
    if (block.kind !== 'tool') continue
    const name = String(block.step.toolName ?? '').trim()
    if (name === 'present_files') {
      presented.push(...artifactsOfPresentFiles(block.step.result, sid))
      continue
    }
    if (name === 'exit_plan_mode') {
      const kept = planArtifactOf(block.step.result, sid)
      if (kept) plan.push(kept)
    }
  }
  const runId = String(msg.runId ?? '').trim()
  const fallback = runId ? artifactsByRun.value.get(runId) ?? [] : []
  // The rows are located by path and counted by the turn's own diffs
  // (owner 2026-11-19), both against the session's project root, and both
  // after the merge: one decoration over the turn's one group. The root and
  // the session's project type also bound the group: an office or batch
  // conversation keeps only in-project rows, a coding one keeps every
  // changed file, inside or outside the project (owner 2026-12-15).
  const root = sessionProject.value?.root
  const totals = turnDiffTotals(msg.turnDiffs, root)
  return turnDeliverables({
    presented,
    plan,
    frame: msg.artifacts ?? [],
    fallback,
  }, root, String(sessionInfo.value?.projectType ?? '')).map((row) => {
    const displayPath = displayPathOf(row, root)
    const counts = totals.get(displayPath)
    return {
      ...row,
      displayPath,
      ...(counts ? { added: counts.added, deleted: counts.deleted } : {}),
    }
  })
}

/**
 * What the group is called: a turn that kept a plan and delivered nothing but
 * that plan says so — the reader asked for nothing to run — and every other
 * turn delivered files. The question is asked of the rows' own origin, which
 * a reloaded turn answers from the conversation's artifact list as well as a
 * live one does: a replayed card keeps its `plan_only` fact but never the
 * exit call's envelope, so the envelope cannot be what names the group.
 */
function deliverableLabelOf(msg: ChatMessage): string {
  const rows = deliverablesOf(msg)
  const onlyPlan = rows.length > 0 && rows.every((row) => row.origin === 'plan')
  return onlyPlan ? t('chat.artifactPlanGroup') : t('chat.artifactGroup')
}

/** Opens one delivered file in the drawer's preview tab. */
function openDeliverable(artifact: ArtifactView) {
  openDocTab(docTabFor('artifact', artifact.name, { artifact }))
}

/**
 * The conversation's own model choice — what runs this session and what it
 * may be switched to. The chip writes it, the top bar names it, and the
 * effort chip reads the levels the catalog offers for the model in force.
 */
const sessionModelData = ref<SessionModelResponse | null>(null)
/** The composer's model chip, so a refusal in the thread can open its menu. */
const modelChipRef = ref<InstanceType<typeof ModelChip> | null>(null)

/**
 * Which of the three image notices a message carries. A refusal recorded before
 * the kinds existed reads as `unsupported`, which is the sentence it was drawn
 * with then.
 */
function imageRefusalKind(msg: { imageRefusal?: { kind?: 'unsupported' | 'rejected' | 'remembered' } }): 'unsupported' | 'rejected' | 'remembered' {
  return msg.imageRefusal?.kind ?? 'unsupported'
}

/**
 * The sentence that goes with that kind: the model's catalog entry says it takes
 * no images, the provider refused one and the turn went on without it, or this
 * conversation already paid for that refusal and the turn was withheld. Three
 * facts, three sentences, one block — and one way out of all three, the model
 * picker.
 */
function imageRefusalSentence(msg: { imageRefusal?: { kind?: 'unsupported' | 'rejected' | 'remembered' } }): 'chat.imageRefusedLine' | 'chat.imageRejectedNow' | 'chat.imageRejectedRemembered' {
  switch (imageRefusalKind(msg)) {
    case 'rejected':
      return 'chat.imageRejectedNow'
    case 'remembered':
      return 'chat.imageRejectedRemembered'
    default:
      return 'chat.imageRefusedLine'
  }
}

let sessionModelGeneration = 0

/** The "+" sheet, so a new chat's approval pick can be carried into its session. */
const composerPlusRef = ref<InstanceType<typeof ComposerPlusMenu> | null>(null)

/**
 * What a new chat's model and effort chips have been set to, until its first
 * message opens the conversation and the page writes it as that conversation's
 * own choice. The chips themselves work before there is a session: they read
 * the agent's default (`chatModelDefault`) and the pick is held here. A new
 * chat opened from a conversation inherits that conversation's live model
 * (owner 2026-12-18): the server marks the inheritance, and the inherited
 * choice — effort included — is held here the same way a pick is, so the
 * first message pins it as the new conversation's own row, as /new does.
 */
const draftModel = ref<{ modelId?: string; provider: string; model: string; effort?: string } | null>(null)

async function loadSessionModel(sid: string | null, from?: string | null) {
  const generation = ++sessionModelGeneration
  if (!sid) draftModel.value = null
  try {
    // No session yet: the model a new conversation would start on. Leaving a
    // conversation for a new chat names it as the source the server inherits
    // from; without one the agent's derived default answers.
    const res = sid ? await forebrainApi.sessionModel(sid) : await forebrainApi.chatModelDefault(from ?? undefined)
    if (generation === sessionModelGeneration) {
      sessionModelData.value = res
      if (!sid && res.inheritedFrom) {
        draftModel.value = { modelId: res.modelId, provider: res.provider, model: res.model, effort: res.effort }
      }
    }
  } catch {
    // Without the facts the chips stay hidden: nothing is invented for a
    // conversation whose model could not be read.
    if (generation === sessionModelGeneration) sessionModelData.value = null
  }
}

/** A model picked on a new chat: held without an effort — the server pins the
 *  one the model is configured with when the first message opens the session —
 *  and the chip shows that configured effort meanwhile. */
function pickDraftModel(option: SessionModelOption) {
  const data = sessionModelData.value
  if (!data) return
  draftModel.value = { modelId: option.id, provider: option.provider, model: option.model }
  sessionModelData.value = { ...data, modelId: option.id, provider: option.provider, model: option.model, effort: option.defaultEffort ?? '' }
}

watch(sessionId, (sid, previousSid) => {
  // The conversation being left is the one a new chat inherits its model from.
  void loadSessionModel(sid, previousSid)
}, { immediate: true })

/** The option the conversation's selection names, per the shared catalog. */
const sessionModelOption = computed(() => sessionModelOptionInForce(sessionModelData.value))
/** The reasoning levels the model in force offers. */
const sessionEfforts = computed(() => sessionModelOption.value?.efforts ?? [])
/** The effort the model page configured for the model in force. */
const sessionDefaultEffort = computed(() => sessionModelOption.value?.defaultEffort ?? '')

/** The effort pick writes the session's own row; the model stays as it is. */
async function selectEffort(effort: string) {
  const sid = sessionId.value
  const data = sessionModelData.value
  if (!data) return
  if (!sid) {
    draftModel.value = { modelId: data.modelId, provider: data.provider, model: data.model, effort }
    sessionModelData.value = { ...data, effort }
    return
  }
  try {
    const saved = await forebrainApi.saveSessionModel(sid, { modelId: data.modelId, provider: data.provider, model: data.model, effort })
    sessionModelData.value = { ...data, modelId: saved.modelId, provider: saved.provider, model: saved.model, effort: saved.effort }
  } catch {
    // The chip keeps the state it had; the next load reconciles with the row.
  }
}

/**
 * The directory this conversation runs in, when the session itself says it is
 * gone: the thread carries the read-only notice and the composer takes
 * nothing until the directory is back.
 */
const missingDir = computed(() => {
  const project = sessionProject.value
  return project?.missing ? (project.root ?? '') : null
})

const composerLocked = computed(() => Boolean(missingDir.value))

const nextSubmissionDisposition = ref<'steer' | 'queue'>('steer')

// The right-hand subagent drawer (owner 2026-10-18): which subagents are open
// as tabs, which one is in front, and whether the drawer is shown.
const drawerOpen = ref(false)
const drawerTabs = ref<string[]>([])
const drawerActive = ref('')
/** This conversation's subagents as the "+" menu lists them: a goal's checks
 *  only once opened. */
const conversationSubagents = computed(() => subagents.value.filter((record) => (
  record.agentType !== FOREBRAIN_GOAL_EVALUATOR_AGENT_TYPE || drawerTabs.value.includes(record.agentId)
)))
const drawerRecords = computed(() => drawerTabs.value
  .map((id) => subagents.value.find((record) => record.agentId === id))
  .filter((record): record is SubagentTranscript => Boolean(record)))
// The plan documents open in the same drawer as their own tabs (plan 085): a
// plan's row in the workbench opens its text here, rendered, rather than in a
// dialog over the conversation. planActive is the plan tab in front, empty
// while a subagent's tab is.
const planTabs = ref<PlanTab[]>([])
const planActive = ref('')
// The documents a card head opened, in the same drawer (owner 2026-10-25): a
// whole command or a whole title that its one-line head could not hold. The
// same content is the same tab — docTabFor digests it — so re-opening focuses.
const docTabs = ref<DocTab[]>([])
const docActive = ref('')
// The order the tabs were opened in, across all kinds. The drawer is one
// surface: a plan document opened between two subagents sits between them, the
// way the prototype's single tab array does (:4740). The list only records
// opens — what is actually drawn is derived below, so a stale entry can never
// hide a live tab.
const drawerOrder = ref<string[]>([])
const drawerTabOrder = computed(() => {
  const alive = new Set<string>([
    ...drawerTabs.value,
    ...planTabs.value.map((tab) => tab.id),
    ...docTabs.value.map((tab) => tab.id),
  ])
  const ordered = drawerOrder.value.filter((key) => alive.has(key))
  const known = new Set(ordered)
  for (const id of drawerTabs.value) {
    if (!known.has(id)) {
      known.add(id)
      ordered.push(id)
    }
  }
  for (const tab of planTabs.value) {
    if (!known.has(tab.id)) {
      known.add(tab.id)
      ordered.push(tab.id)
    }
  }
  for (const tab of docTabs.value) {
    if (!known.has(tab.id)) {
      known.add(tab.id)
      ordered.push(tab.id)
    }
  }
  return ordered
})
const drawerVisible = computed(() => drawerOpen.value
  && (drawerRecords.value.length > 0 || planTabs.value.length > 0 || docTabs.value.length > 0)
  && !isFreshChat.value)
/** The tab in front; a closed or unknown id falls back to the first one open. */
const shownActive = computed(() => (
  drawerRecords.value.some((record) => record.agentId === drawerActive.value)
    ? drawerActive.value
    : (drawerRecords.value[0]?.agentId ?? '')
))
const runningSubagentCount = computed(() =>
  conversationSubagents.value.filter((record) => subagentPhase(record.status) === 'active').length)

// Each open tab's composer, so a returned draft, a recalled message or an
// uploaded file reaches the composer of the subagent it belongs to.
type SubagentComposer = {
  takeAttached: () => Pick<ComposerSubmission, 'attachments' | 'mentionImages'>
  hasAttached: () => boolean
  restoreSubmission: (submission: ComposerSubmission, unsent?: File[]) => void
  addUploaded: (attachments: SubmittedAttachment[]) => void
  insertWorkspacePath: (path: string, isDir?: boolean) => void
}
// (A plain record rather than a Map: the icon set this file imports already
// owns the name Map.)
const subagentTabRefs: Record<string, SubagentComposer> = {}
function setSubagentTabRef(agentId: string, el: unknown) {
  if (el) subagentTabRefs[agentId] = el as SubagentComposer
  else delete subagentTabRefs[agentId]
}
function subagentComposer(agentId: string): SubagentComposer | null {
  return subagentTabRefs[String(agentId ?? '').trim()] ?? null
}

/** A refusal or note for one tab, in that tab's own composer. */
const subagentNotices = ref<Record<string, { title: string; detail: string } | null>>({})

// The updatedSeq each subagent was at when the user last looked at it, so the
// drawer can mark the tabs that have said something since.
const seenAgentActivity = ref<Record<string, number>>({})

type ViewBrowseState = {
  scrollTop: number
  follow: boolean
  folds: Record<string, boolean>
}

/** What the drawer was showing the last time this conversation was read. */
type PersistedDrawerState = {
  open: boolean
  tabs: string[]
  active: string
}

type PersistedSessionBrowseState = {
  seenAgentActivity: Record<string, number>
  views: Record<string, ViewBrowseState>
  drawer?: PersistedDrawerState
}

const primaryViewKey = '$primary'
const conversationRef = ref<unknown>(null)
const viewBrowseStates = ref<Record<string, ViewBrowseState>>({})
let restoringBrowseState = false
let browsePersistTimer: ReturnType<typeof setTimeout> | null = null

function browseStorageKey(sid: string): string {
  return `forebrain:chat-browse:v1:${sid}`
}

function conversationElement(): HTMLElement | null {
  const raw = conversationRef.value as { $el?: unknown } | HTMLElement | null
  if (!raw) return null
  const candidate = raw instanceof HTMLElement ? raw : raw.$el
  return candidate instanceof HTMLElement ? candidate : null
}

function defaultBrowseState(): ViewBrowseState {
  return { scrollTop: 0, follow: true, folds: {} }
}

function browseStateFor(agentId: string): ViewBrowseState {
  return viewBrowseStates.value[agentId || primaryViewKey] ?? defaultBrowseState()
}

function emptyDrawerState(): PersistedDrawerState {
  return { open: false, tabs: [], active: '' }
}

/** The drawer a stored entry describes; an entry that never had one opens shut.
 *  An entry written before the drawer existed names an open agent view in a
 *  field of its own, and that is deliberately not migrated: the drawer is a
 *  different surface, so a conversation nobody reopened starts closed. */
function readStoredDrawer(parsed: Partial<PersistedSessionBrowseState>): PersistedDrawerState {
  const drawer = parsed.drawer as Partial<PersistedDrawerState> | undefined
  if (!drawer || typeof drawer !== 'object') return emptyDrawerState()
  return {
    open: drawer.open === true,
    tabs: Array.isArray(drawer.tabs) ? drawer.tabs.filter((id): id is string => typeof id === 'string') : [],
    active: typeof drawer.active === 'string' ? drawer.active : '',
  }
}

function readSessionBrowseState(sid: string): PersistedSessionBrowseState {
  if (typeof window === 'undefined' || !sid) {
    return { seenAgentActivity: {}, views: {}, drawer: emptyDrawerState() }
  }
  try {
    const parsed = JSON.parse(window.localStorage.getItem(browseStorageKey(sid)) ?? '{}') as Partial<PersistedSessionBrowseState>
    return {
      seenAgentActivity: parsed.seenAgentActivity && typeof parsed.seenAgentActivity === 'object'
        ? parsed.seenAgentActivity
        : {},
      views: parsed.views && typeof parsed.views === 'object' ? parsed.views : {},
      drawer: readStoredDrawer(parsed),
    }
  } catch {
    return { seenAgentActivity: {}, views: {}, drawer: emptyDrawerState() }
  }
}

function persistSessionBrowseState(sid = String(sessionId.value ?? '').trim()) {
  if (typeof window === 'undefined' || !sid) return
  try {
    window.localStorage.setItem(browseStorageKey(sid), JSON.stringify({
      seenAgentActivity: seenAgentActivity.value,
      views: viewBrowseStates.value,
      drawer: { open: drawerOpen.value, tabs: drawerTabs.value, active: drawerActive.value },
    } satisfies PersistedSessionBrowseState))
  } catch {
    // Browsing remains functional when storage is unavailable or full.
  }
}

function scheduleBrowsePersist() {
  if (browsePersistTimer) clearTimeout(browsePersistTimer)
  browsePersistTimer = setTimeout(() => {
    browsePersistTimer = null
    persistSessionBrowseState()
  }, 80)
}

// Only the thread's own scroll is kept — a tab follows its own stream — so the
// state is filed under the one key the conversation has.
function recordCurrentBrowseState() {
  if (restoringBrowseState) return
  const el = conversationElement()
  if (!el) return
  const key = primaryViewKey
  const prior = viewBrowseStates.value[key] ?? defaultBrowseState()
  viewBrowseStates.value = {
    ...viewBrowseStates.value,
    [key]: {
      ...prior,
      scrollTop: Math.max(0, el.scrollTop),
      follow: el.scrollHeight - el.clientHeight - el.scrollTop <= 32,
    },
  }
  scheduleBrowsePersist()
}

async function restoreCurrentBrowseState() {
  await nextTick()
  const el = conversationElement()
  if (!el) return
  const state = browseStateFor(primaryViewKey)
  restoringBrowseState = true
  el.scrollTop = state.follow ? el.scrollHeight : Math.min(state.scrollTop, Math.max(0, el.scrollHeight - el.clientHeight))
  window.setTimeout(() => { restoringBrowseState = false }, 0)
}

// Scrolling the thread to its top pages in the conversation's earlier rows
// (plan 173). The viewport is anchored through the same conversation element
// the browse state reads — its height is measured before the page lands and
// the difference restored after it renders — so the rows the reader was
// looking at stay under the viewport instead of jumping a page up.
async function onThreadScroll() {
  recordCurrentBrowseState()
  const el = conversationElement()
  if (!el || el.scrollTop > 32) return
  if (olderExhausted.value || olderLoading.value || historyLoading.value) return
  const priorHeight = el.scrollHeight
  const priorTop = el.scrollTop
  const added = await loadOlderMessages()
  if (added <= 0) return
  await nextTick()
  el.scrollTop = el.scrollHeight - priorHeight + priorTop
  el.scrollTop = el.scrollHeight - priorHeight + priorTop
}

function updateAgentFold(agentId: string, value: { id: string; open: boolean }) {
  const key = String(agentId ?? '').trim()
  const foldID = String(value?.id ?? '').trim()
  if (!key || !foldID) return
  const prior = viewBrowseStates.value[key] ?? defaultBrowseState()
  viewBrowseStates.value = {
    ...viewBrowseStates.value,
    [key]: { ...prior, folds: { ...prior.folds, [foldID]: Boolean(value.open) } },
  }
  scheduleBrowsePersist()
}

// Whether the conversation's queue preview shows anything: recalling the
// newest message is offered exactly as long as one is shown.
const composerQueueVisible = computed(() => {
  const preview = pendingInputPreview.value
  return preview.pendingSteers.length + preview.rejectedSteers.length + preview.queuedMessages.length > 0
})

// The commands a subagent's own view may run, by name and class, from the
// server's own classification (plan 007's D4). Skill commands act on the
// subagent; the rest belong to or are hidden from its view.
const subagentSlashRecords = ref<SlashCommandRecord[]>([])
/** The table is the same for every subagent, so it is fetched once per page. */
let subagentSlashLoaded = false

// The subagent's full context report, drawn with the conversation's own panel.
const subagentContextTarget = ref('')
const subagentContextDebug = ref<SessionContextDebug | null>(null)
const subagentContextLoading = ref(false)

/** The command name a slash line begins with, lowercase; '' when it is not one. */
function slashCommandName(text: string): string {
  const trimmed = text.trim()
  if (!trimmed.startsWith('/')) return ''
  return (trimmed.slice(1).split(/\s+/, 1)[0] ?? '').toLowerCase()
}

function markAgentSeen(agentId: string) {
  const entry = subagents.value.find((row) => row.agentId === agentId)
  if (!entry) return
  seenAgentActivity.value = { ...seenAgentActivity.value, [agentId]: entry.updatedSeq }
}

/** A message the boundary gave back to a tab's composer, if any is waiting. */
function applySubagentReturnedDraft(agentId: string) {
  const draft = takeSubagentReturnedDraft(agentId)
  if (draft) subagentComposer(agentId)?.restoreSubmission(draft)
}

/** Takes the newest message waiting in a tab's queue back into its composer. */
async function recallIntoTab(agentId: string) {
  const id = String(agentId ?? '').trim()
  if (!id) return
  const submission = await recallSubagentInput(id)
  if (submission) subagentComposer(id)?.restoreSubmission(submission)
}

/** The commands a subagent's own view may run, from the server's classification. */
async function refreshSubagentSlashCommands() {
  try {
    const res = await forebrainApi.slashCommands('webchat', '', { subagentView: true })
    subagentSlashRecords.value = Array.isArray(res.records) ? res.records : []
  } catch {
    subagentSlashRecords.value = []
  }
}

/**
 * Opens a subagent as a drawer tab: the tab joins the open ones when it is not
 * there yet and comes to the front either way. The drawer unseats the
 * workbench, because the two share the right-hand column.
 */
async function openSubagentTab(agentId: string) {
  const id = String(agentId ?? '').trim()
  if (!id) return
  if (!drawerTabs.value.includes(id)) drawerTabs.value = [...drawerTabs.value, id]
  if (!drawerOrder.value.includes(id)) drawerOrder.value = [...drawerOrder.value, id]
  drawerActive.value = id
  planActive.value = ''
  drawerOpen.value = true
  workbench.close()
  markAgentSeen(id)
  void loadSubagentBudget(id)
  if (!subagentSlashLoaded) {
    subagentSlashLoaded = true
    void refreshSubagentSlashCommands()
  }
  await nextTick()
  // A draft that came back with a just-ended execution lands in the composer
  // that is now on screen.
  applySubagentReturnedDraft(id)
  scheduleBrowsePersist()
}

/** Brings an already open tab to the front. */
function selectSubagentTab(agentId: string) {
  const id = String(agentId ?? '').trim()
  if (!id) return
  drawerOpen.value = true
  drawerActive.value = id
  planActive.value = ''
  docActive.value = ''
  markAgentSeen(id)
  void loadSubagentBudget(id)
  scheduleBrowsePersist()
}

/**
 * Opens one of the conversation's plan documents as a drawer tab (plan 085):
 * 查看全文 in the workbench's plan row lands here. A plan that is already open
 * is only brought to the front, and the workbench gives up the column the way
 * it does for a subagent.
 */
function openPlanTab(plan: SessionPlan) {
  const id = `plan:${plan.name}`
  if (!planTabs.value.some((tab) => tab.id === id)) {
    const { done, total } = planProgress(plan.markdown)
    planTabs.value = [...planTabs.value, {
      id,
      label: `${t('chat.benchPlan')} ${planTitle(plan.markdown) || plan.name}`,
      path: plan.path,
      at: formatClock(plan.updatedAt),
      done,
      total,
      markdown: plan.markdown,
    }]
  }
  if (!drawerOrder.value.includes(id)) drawerOrder.value = [...drawerOrder.value, id]
  planActive.value = id
  drawerOpen.value = true
  workbench.close()
  scheduleBrowsePersist()
}

/** Brings an already open plan tab to the front. */
function selectPlanTab(id: string) {
  if (!planTabs.value.some((tab) => tab.id === id)) return
  drawerOpen.value = true
  planActive.value = id
  docActive.value = ''
  scheduleBrowsePersist()
}

/**
 * Closes a plan tab. The document is only being put away — the file stays in
 * the conversation's history — and the tab to its left takes the front. The
 * last tab out of an otherwise empty drawer closes the drawer.
 */
function closePlanTab(id: string) {
  const open = planTabs.value
  const index = open.findIndex((tab) => tab.id === id)
  if (index < 0) return
  const rest = open.filter((tab) => tab.id !== id)
  planTabs.value = rest
  drawerOrder.value = drawerOrder.value.filter((key) => key !== id)
  if (planActive.value === id) planActive.value = rest[rest.length - 1]?.id ?? ''
  if (!rest.length && !drawerRecords.value.length && !docTabs.value.length) drawerOpen.value = false
  scheduleBrowsePersist()
}

/**
 * An output tab's read source, with its retrieval id present — an output tab
 * is only ever opened with one, but the tab type keeps the field optional.
 */
function outputSourceOf(tab: DocTab): { sessionId: string; agentId?: string; retrieveId: number } | undefined {
  const source = tab.source
  if (!source?.sessionId || !source.retrieveId) return undefined
  return source as { sessionId: string; agentId?: string; retrieveId: number }
}

/**
 * Opens one document a card head worded: a whole command, a whole title. The
 * same content is the same tab, so opening it again only brings it to the
 * front. It opens in the conversation's own drawer — from the conversation's
 * cards and from a subagent's alike. A file link re-opening its tab moves the
 * tab's range instead of opening a second one.
 */
function openDocTab(tab: DocTab) {
  const index = docTabs.value.findIndex((open) => open.id === tab.id)
  if (index < 0) {
    docTabs.value = [...docTabs.value, tab]
  } else if (tab.kind === 'file') {
    docTabs.value = docTabs.value.map((open) => (open.id === tab.id ? tab : open))
  }
  if (!drawerOrder.value.includes(tab.id)) drawerOrder.value = [...drawerOrder.value, tab.id]
  docActive.value = tab.id
  planActive.value = ''
  drawerOpen.value = true
  scheduleBrowsePersist()
}

// The prose file:line links of this conversation's whole subtree: in a VS Code
// host — the old panel's iframe or the native webview's transport — the range
// goes to the host, which opens the editor; in a browser it opens as a
// read-only tab of this drawer, at the lines named.
provide(openFileLineKey, (ref) => {
  if (isVscodeHost() || isNativeWebviewHost()) {
    sendFileRangeToHost(ref)
    return
  }
  openDocTab(docTabFor('file', '', {
    file: { path: ref.path, lineFrom: ref.from, lineTo: ref.to, scope: workbenchScope.value },
  }))
})

/** Brings an already open document tab to the front. */
function selectDocTab(id: string) {
  if (!docTabs.value.some((tab) => tab.id === id)) return
  drawerOpen.value = true
  docActive.value = id
  planActive.value = ''
  scheduleBrowsePersist()
}

/**
 * Closes a document tab; the document is only put away. The tab to its left
 * takes the front, and the last tab out of an otherwise empty drawer closes
 * the drawer.
 */
function closeDocTab(id: string) {
  const open = docTabs.value
  const index = open.findIndex((tab) => tab.id === id)
  if (index < 0) return
  const rest = open.filter((tab) => tab.id !== id)
  docTabs.value = rest
  drawerOrder.value = drawerOrder.value.filter((key) => key !== id)
  if (docActive.value === id) docActive.value = rest[rest.length - 1]?.id ?? ''
  if (!rest.length && !drawerRecords.value.length && !planTabs.value.length) drawerOpen.value = false
  scheduleBrowsePersist()
}

/**
 * Closes a tab. The subagent keeps running — a closed tab is a window shut,
 * not a stop — and the tab to its right takes the front, else the one to its
 * left; the last one out closes the drawer.
 */
function closeSubagentTab(agentId: string) {
  const id = String(agentId ?? '').trim()
  const open = drawerTabs.value
  const index = open.indexOf(id)
  if (index < 0) return
  const rest = open.filter((tab) => tab !== id)
  drawerTabs.value = rest
  drawerOrder.value = drawerOrder.value.filter((key) => key !== id)
  if (drawerActive.value === id) drawerActive.value = rest[index] ?? rest[index - 1] ?? ''
  // The drawer is one surface with three kinds of tab: closing the last
  // subagent while a document is still open puts the document in front
  // instead of hiding what the reader was reading (prototype :4745).
  if (!rest.length) {
    if (!planTabs.value.length && !docTabs.value.length) drawerOpen.value = false
    else if (!planActive.value && !docActive.value) {
      planActive.value = planTabs.value[planTabs.value.length - 1]?.id
        ?? docTabs.value[docTabs.value.length - 1]?.id
        ?? ''
    }
  }
  scheduleBrowsePersist()
}

/** The top bar's control: shut when open, open when shut, opening the first
 *  subagent of the conversation when none is open yet. */
function toggleSubagentDrawer() {
  if (drawerOpen.value) {
    collapseSubagentDrawer()
    return
  }
  if (drawerTabs.value.length || planTabs.value.length || docTabs.value.length) {
    drawerOpen.value = true
    workbench.close()
    scheduleBrowsePersist()
    return
  }
  const first = conversationSubagents.value.find((record) => subagentPhase(record.status) === 'active')
    ?? conversationSubagents.value[0]
  if (first) void openSubagentTab(first.agentId)
}

function collapseSubagentDrawer() {
  drawerOpen.value = false
  scheduleBrowsePersist()
}

// The drawer and the workbench share the right-hand column: opening either
// one puts the other away. The template also refuses to draw both.
watch(() => workbench.open.value, (open) => {
  if (open) drawerOpen.value = false
})

// Staying on a tab keeps it marked read as it works, so a dot means "said
// something while you were elsewhere" and nothing else.
watch(subagents, () => {
  if (drawerVisible.value && shownActive.value) markAgentSeen(shownActive.value)
}, { deep: true })

// A subagent from a previous session is not this session's: the drawer
// reopens on what that conversation had, which is usually nothing.
watch(sessionId, (sid, previousSid) => {
  // A synchronous watch runs before useChatStream clears the old message DOM,
  // so the last scroll anchor is still measurable during A -> B switches.
  if (previousSid) {
    recordCurrentBrowseState()
    persistSessionBrowseState(previousSid)
  }
  const restored = readSessionBrowseState(String(sid ?? '').trim())
  seenAgentActivity.value = restored.seenAgentActivity
  viewBrowseStates.value = restored.views
  const drawer = restored.drawer ?? emptyDrawerState()
  drawerTabs.value = drawer.tabs
  drawerOrder.value = [...drawer.tabs]
  drawerActive.value = drawer.active
  drawerOpen.value = drawer.open
  // A plan document belongs to the conversation whose plans it came from, so
  // the tabs close with it rather than showing another conversation's file.
  planTabs.value = []
  planActive.value = ''
  // One conversation's notices and context report are not the next one's.
  subagentNotices.value = {}
  subagentContextTarget.value = ''
  subagentContextDebug.value = null
  void restoreCurrentBrowseState()
}, { flush: 'sync' })

/**
 * Esc in a subagent's tab (D1): interrupt it to send what is queued behind it;
 * otherwise cancel its own pending continuation; otherwise collapse the drawer
 * — the web's way of leaving the subagent's view, the same meanings in the same
 * order as the terminal. A message that has already left the composer is the
 * subagent's to take: there is no withdrawing it (plan 142).
 */
async function handleSubagentEscape(agentId: string) {
  const id = String(agentId ?? '').trim()
  if (!id) return
  if (await interruptSubagentToSend(id)) return
  if (autoContinueForView(id)) {
    cancelAutoContinue(id)
    return
  }
  collapseSubagentDrawer()
}

onUnmounted(() => {
  recordCurrentBrowseState()
  persistSessionBrowseState()
  if (browsePersistTimer) clearTimeout(browsePersistTimer)
})

/**
 * The MCP startup line: how many servers have settled, and which ones the
 * session is still waiting on. Empty once the generation settles — the line
 * describes a wait, and there is nothing to wait for afterwards.
 */
const mcpStartupLabel = computed(() => {
  const status = mcpStatus.value
  if (!status || !status.pending) return ''
  const connecting = status.servers.filter((row) => row.connStatus === 'connecting')
  if (!connecting.length) return ''
  return t('chat.mcpStarting', {
    settled: status.servers.length - connecting.length,
    total: status.servers.length,
    names: connecting.map((row) => row.name).join(', '),
  })
})

/**
 * The servers that failed to start, with the text the server itself produced.
 * A gateway session has no status line to read afterwards, so this is where a
 * failure stays visible; the text is never rewritten, because it is the only
 * copy that came from the server.
 */
const mcpFailures = computed(() =>
  (mcpStatus.value?.servers ?? [])
    .filter((row) => row.connStatus === 'error' && (row.error ?? '').trim())
    .map((row) => ({ name: row.name, error: (row.error ?? '').trim() })),
)
/**
 * How full the context window is, from the newest usage number the
 * conversation holds — the same figure the footer's gauge is drawn from, and
 * what the exit-plan card's clear-context choice says it would free. Null
 * before the first turn reports a budget.
 */
const contextUsedPercent = computed(() => {
  for (let i = messages.value.length - 1; i >= 0; i--) {
    const left = messages.value[i]?.tokenBudget?.percentLeft
    if (typeof left === 'number' && Number.isFinite(left)) {
      return Math.max(0, Math.min(100, 100 - left))
    }
  }
  return null
})

// The conversation's one pending-actions store (plan 138), provided down the
// tree: the waiting tool cards read the same loaded requests and answer
// through the same endpoints the thread's tail surface does, so a gate is one
// state wherever it is decided.
const pendingActions = providePendingActions(usePendingActions({
  sessionId: computed(() => sessionId.value),
  version: computed(() => pendingActionsVersion.value),
  contextUsedPercent,
}))

/**
 * The request a tool card is parked on: the timeline's approval block names
 * the call the gate holds, and the store's pending list says whether it is
 * still asking. Null on every settled call.
 */
function gatePendingOf(msg: ChatMessage, stepId: string) {
  const blocks = (msg.blocks ?? []).filter((block): block is Extract<TimelineBlock, { kind: 'approval' }> => block.kind === 'approval')
  return pendingActions.pendingForStep(stepId, blocks)
}

/** The ids whose gates hang on a tool card of this conversation — plus the
 *  plan approval while it waits where the input is — so the tail's own
 *  fallback list holds every request that is not one of them. */
const anchoredActionIds = computed(() => {
  const ids = new Set<string>()
  for (const message of messages.value) {
    for (const block of message.blocks ?? []) {
      if (block.kind !== 'tool') continue
      const found = gatePendingOf(message, block.step.stepId)
      if (found) ids.add(found.id)
    }
  }
  if (exitPlanPending.value) ids.add(exitPlanPending.value.id)
  return ids
})

/** The exit-plan approval taking the input's place, when the conversation's
 *  own planner is the one waiting (a subagent's gate waits in its own view). */
const exitPlanPending = computed(() => {
  const approvals = pendingActions.pendingApprovals.value
  return approvals.find((a) => !a.agentId && pendingActions.isExitPlan(a)) ?? null
})

// The conversation's workspace facts now live behind the workbench's own
// tabs (web 017); this page keeps only its roster and its browse state.
watch(sessionId, () => {
  void loadRoster()
})

const submitStatus = computed(() => (isStreaming.value ? 'streaming' : 'ready'))

// The prototype writes the composer's own words (:3081): what it takes, the
// two characters that reach a command and a file — and, when the conversation's
// directory is gone, the only thing it can say, because it can take nothing.
const composerPlaceholder = computed(() => (
  composerLocked.value ? t('chat.placeholderLocked') : t('chat.placeholder')
))

// Typing in the idle composer stops a continuation waiting on a usage limit and
// dismisses the next-step ghost (plan 344): once the reader writes their own
// message, the prediction is gone and does not return if they clear the draft
// again. Both calls no-op when there is nothing to clear.
function onComposerTyped() {
  cancelAutoContinue('')
  dismissSuggestion()
}

// One button, two jobs: it submits a turn, or it stops the one running — so its
// name has to say which of the two it is about to do.
const submitLabel = computed(() => (
  isStreaming.value ? t('chat.stopAria') : t('chat.sendAria')
))

/**
 * The run's own line above the composer, in the terminal's order: the state,
 * then the checklist. Nothing is drawn while no run is under way. A network
 * retry replaces the whole line: the reason, then the countdown with the
 * attempt.
 */
const runLine = computed(() => {
  const status = runtimeStatus.value
  if (status.kind === 'idle') return null
  if (status.retry) {
    // The once-a-second timer replaces runtimeStatus.value wholesale, so this
    // line re-reads — and re-counts down — every tick; the elapsedMs read
    // keeps that refresh a tracked dependency even if the timer stops
    // replacing the object.
    void status.elapsedMs
    return { ...formatTransportRetryLine(status.retry, t), plan: undefined }
  }
  const { label, plan } = formatRuntimeStatusLabel(status, t)
  if (!label) return null
  return { reason: undefined, label, plan }
})

/**
 * A roster row's "view": a subagent of this conversation opens in the drawer,
 * one from another conversation opens that conversation and then its tab.
 */
function viewRoster(row: AgentRosterRow) {
  if (row.kind === 'subagent' && subagents.value.some((record) => record.agentId === row.id)) {
    void openSubagentTab(row.id)
    return
  }
  const target = agentRosterConversationTarget(row)
  if (!target) return
  void router.push(target)
}

/** Stops one subagent from its tab; a refusal is that tab's to say. */
async function stopSubagent(agentId: string) {
  const id = String(agentId ?? '').trim()
  if (!id) return
  try {
    await forebrainApi.subagentCancel(id)
  } catch (cause) {
    subagentNotices.value = {
      ...subagentNotices.value,
      [id]: { title: t('chat.requestFailed'), detail: getErrorMessage(cause) },
    }
  }
}

async function selectMode(next: string) {
  const target = next === 'plan' ? 'plan' : next === 'agent' ? 'agent' : null
  if (!target || mode.value === target || isStreaming.value) return
  // Mode belongs to a conversation: a brand-new chat opens one first, the same
  // way a send does, so the switch has a session to write into. The web chat
  // switches mode through the gateway's switch_mode op, not a slash command.
  const sid = await ensureSessionForSend()
  if (!sid) return
  try {
    await switchMode(target, { sessionId: sid })
  } catch (cause) {
    composerNotice.value = { title: t('chat.requestFailed'), detail: getErrorMessage(cause) }
  }
}

function getPlanBlocks(msg: { plan?: { question?: string; steps?: unknown[] } | null; planBlocks?: PlanBlock[] }): PlanBlock[] {
  if (msg.planBlocks && msg.planBlocks.length > 0) {
    return msg.planBlocks
  }
  if (msg.plan) {
    return [{ plan: msg.plan as PlanBlock['plan'] }]
  }
  return []
}

/** The checklist a turn carries now: the last update it made, because the
 *  earlier ones are the same list earlier in the run. */
function latestPlanUpdate(msg: ChatMessage) {
  const updates = msg.planUpdates
  return updates && updates.length ? updates[updates.length - 1] : null
}

function messageBubbleRole(role: string): 'user' | 'assistant' {
  return role === 'user' ? 'user' : 'assistant'
}

/**
 * messageHasBubble reports whether a stored row has anything to say in a bubble.
 *
 * A row that only issued a tool call carries no text at all: its card is what
 * the row means, and an empty bubble beside that card is just noise. The same
 * goes for a row whose only content is a card the timeline already draws, and
 * for a row whose only block is a card-less gate's anchor, which draws
 * nothing.
 */
function messageHasBubble(msg: ChatMessage): boolean {
  // A background process's exit note is drawn by its own card (plan 519),
  // whatever its content carries.
  if (msg.origin === 'process') return true
  if (String(msg.content ?? '').trim()) return true
  if (msg.attachments?.length) return true
  if (msg.role !== 'assistant') return false
  if (hasVisibleBlocks(msg.blocks) && drawnBlocks(msg.blocks).length) return true
  if (msg.planUpdates?.length || msg.planBlocks?.length) return true
  return Boolean(msg.turnDiffs?.length || workedLineOf(msg, t).label)
}

function messageContentClass(role: string): string | undefined {
  if (role === 'user') {
    // The design draws the user's bubble as `.u`, inside a `.u-wrap` that also
    // holds the hover actions: the message column itself carries no chrome.
    // Otherwise the column's own background and padding swallow the actions
    // row (an invisible 24px strip under the words) and the attachment list,
    // and every bubble reads looser than the design.
    return 'gap-0 group-[.is-user]:rounded-none group-[.is-user]:bg-transparent group-[.is-user]:px-0 group-[.is-user]:py-0'
  }
  // The prototype's .a: 13px at 1.55, its parts 10px apart (.a { gap: 10px }).
  return 'w-full min-w-0 max-w-full overflow-visible break-words gap-[10px] text-[13px] leading-[1.55] [&_pre]:max-w-full [&_pre]:overflow-x-auto [&_table]:block [&_table]:max-w-full [&_table]:overflow-x-auto'
}

// ---- peers on this machine (plan 200 §3) ----

/** The drawer's page size, matching the gateway's own default. */
const PEER_DIRECTORY_PAGE_SIZE = 20

const peerDrawerOpen = ref(false)
/** The clock the drawer's relative times are read against; it only has to move
 *  while the drawer is open, which is when anyone is reading them. */
const peerNow = ref(Date.now())
let peerNowTimer: ReturnType<typeof setInterval> | null = null

/** The agents working in this directory tree — the top bar's crowd. */
const peerCrowd = computed(() => peerDirectory.value.sameTree)

function togglePeerDrawer() {
  peerDrawerOpen.value = !peerDrawerOpen.value
  if (peerDrawerOpen.value) {
    void refreshPeerDirectory()
    peerNow.value = Date.now()
    if (!peerNowTimer) peerNowTimer = setInterval(() => { peerNow.value = Date.now() }, 30_000)
  } else if (peerNowTimer) {
    clearInterval(peerNowTimer)
    peerNowTimer = null
  }
}

function closePeerDrawer() {
  peerDrawerOpen.value = false
  if (peerNowTimer) {
    clearInterval(peerNowTimer)
    peerNowTimer = null
  }
}

function changePeerPage(page: number) {
  void refreshPeerDirectory(page)
}

/** The held message the banner is showing: the oldest one waiting. */
const heldPeer = computed(() => heldPeers.value[0] ?? null)

/** Where the released letter will land, so the banner's flight ends where the
 *  reader will read it. The letter carries its own id as a hook. */
const peerLandingId = ref('')
function peerLandingRect(): DOMRect | null {
  const id = peerLandingId.value
  if (!id) return null
  const el = document.querySelector(`[data-peer-landing="${CSS.escape(id)}"]`)
  return el ? el.getBoundingClientRect() : null
}

/**
 * Releasing a held message lands it in the thread as the letter it always was,
 * then tells the engine. The banner collapses around the flight; the engine's
 * own settled event is what removes the row everywhere.
 */
async function releasePeerMessage(held: PeerHeldRow) {
  const id = `peer-landing-${held.msgId}`
  peerLandingId.value = id
  const body = String(held.peerBody ?? '').trim() || String(held.preview ?? '').trim()
  // The letter lands in the turn running now when the conversation is mid-run:
  // it continues that run's turn. Released into an idle conversation it opens
  // a new implicit turn of its own (plan 563); the engine's canonical delivery
  // makes the same decision from the event's run.
  const activeRun = String(contextSignals.value.activeRunId ?? '').trim()
  const continues = isStreaming.value && activeRun !== ''
  messages.value = [...messages.value, {
    id,
    role: 'user',
    content: body,
    origin: 'peer',
    ...(continues ? { runId: activeRun } : {}),
    beginsConversationTurn: !continues,
    peerFromName: held.fromName ?? '',
    peerBody: body,
    peerMark: held.mark,
    peerTone: held.tone,
    createdAt: held.heldAtMs || Date.now(),
  }]
  void answerPeerHeld(held.msgId, true)
  await nextTick()
}

/** Denying leaves the thread's own line saying what happened, so the refusal is
 *  as visible as the message would have been. */
async function denyPeerMessage(held: PeerHeldRow) {
  void answerPeerHeld(held.msgId, false)
  messages.value = [...messages.value, {
    id: `peer-denied-${held.msgId}`,
    role: 'notice',
    content: t('chat.peerDeniedLine', { name: held.fromName || t('chat.peerUnknownAgent') }),
  }]
}

/** The banner has collapsed; its held row is no longer the one to show. */
function settlePeerMessage(held: PeerHeldRow) {
  heldPeers.value = heldPeers.value.filter((row) => row.msgId !== held.msgId)
  if (peerLandingId.value === `peer-landing-${held.msgId}`) peerLandingId.value = ''
}

/** The drawer's agent list is read when the conversation changes, so the top
 *  bar's crowd and a letter's header both have it before anyone opens it. */
watch(sessionId, (sid) => {
  closePeerDrawer()
  if (sid) void refreshPeerDirectory()
}, { immediate: true })

/**
 * Sends what the composer submitted in a subagent's own view to that subagent.
 * Only ordinary text and skill commands belong to the subagent: text runs its
 * next execution and a skill command is sent to it with the skill activated
 * (plan 007's D4). Every built-in command — /compact, /context and the rest —
 * belongs to the conversation, not the subagent, so this view refuses it with
 * one sentence; the conversation's own composer and panels are where those run.
 */
async function handleSubagentSubmit(agentId: string, message: { text: string; files?: unknown[] }) {
  const id = String(agentId ?? '').trim()
  if (!id) return
  const text = (message.text ?? '').trim()
  const files = message.files ?? []
  const composer = subagentComposer(id)
  const attachedByComposer = composer?.hasAttached() ?? false
  if (!text && files.length === 0 && !attachedByComposer) return
  const refuse = (detail: string) => {
    subagentNotices.value = { ...subagentNotices.value, [id]: { title: t('chat.messageNotSent'), detail } }
  }
  // A shell line is the conversation's, never the subagent's.
  if (text.startsWith('!')) {
    refuse(t('chat.subagentViewCommand'))
    return
  }
  if (text.startsWith('/')) {
    const name = slashCommandName(text)
    // The subagent view's table is skills only: every built-in is hidden here
    // because it belongs to the conversation, so a name the table does not know
    // is refused with the same sentence the gateway answers.
    const record = subagentSlashRecords.value.find((row) => String(row.name ?? '').toLowerCase() === name)
    if (!record) {
      refuse(t('chat.subagentViewCommand'))
      return
    }
    // A skill command: sent raw; the gateway expands it for this subagent.
  }
  await waitForPendingAttachUpload()
  const attached = composer?.takeAttached() ?? { attachments: [], mentionImages: [] }
  subagentNotices.value = { ...subagentNotices.value, [id]: null }
  // Attachments were saved into the project when they were added (the "save to"
  // dialog), so the submission just carries what the composer already holds.
  const submission: ComposerSubmission = { text, attachments: attached.attachments, mentionImages: attached.mentionImages }
  await sendToSubagent(id, submission)
}

/** Opens a subagent's full context report, drawn with the conversation's own panel. */
async function openSubagentContext(agentId: string) {
  const id = String(agentId ?? '').trim()
  if (!id) return
  subagentContextTarget.value = id
  subagentContextLoading.value = true
  subagentContextDebug.value = null
  try {
    const data = await loadSubagentContext(id)
    if (subagentContextTarget.value === id) subagentContextDebug.value = data
  } finally {
    if (subagentContextTarget.value === id) subagentContextLoading.value = false
  }
}

async function handleSubmit(message: { text: string; files?: { url?: string; filename?: string; mediaType?: string; file?: File }[] }) {
  // The composer is the conversation's own: a subagent's messages are typed in
  // its tab, never here (rule 9).
  const text = (message.text ?? '').trim()
  const files = message.files ?? []
  const attachedByComposer = promptRef.value?.hasAttached() ?? false
  if (!text && files.length === 0 && !attachedByComposer) return
  // Sending a new message fixes a pending rewind on the server; the undo line
  // goes with it, so it never offers to undo something that cannot come back.
  rewindLine.value = null
  // A send that goes through retires the busy notice: whatever ran on the
  // other end has ended, and this turn is the conversation's again.
  busyNotice.value = ''
  // Everything the composer attached leaves it with this message at once, so
  // an image picked while the files upload belongs to the next one.
  await waitForPendingAttachUpload()
  const attached = promptRef.value?.takeAttached() ?? { attachments: [], mentionImages: [] }
  composerNotice.value = null
  // The first message of a new chat opens its conversation first, in the
  // project the user picked. Without a project — or if the trust prompt is
  // declined — nothing is sent and the message stays in the composer.
  if (!sessionId.value) {
    const opened = await ensureSessionForSend()
    if (!opened) {
      promptRef.value?.restoreSubmission({ text: message.text ?? '', ...attached })
      return
    }
  }
  const activeInputDisposition = isStreaming.value ? nextSubmissionDisposition.value : undefined
  nextSubmissionDisposition.value = 'steer'
  // Files were saved into the project when they were attached (the "save to"
  // dialog), so this send only carries what the composer already holds: its
  // uploaded attachments and its @ images.
  const submission: ComposerSubmission = { text, attachments: attached.attachments, mentionImages: attached.mentionImages }
  await send(text, {
    // The address bar is the one source of which session is open. The
    // composer's submit can land before the route watcher has applied a
    // just-pushed session switch, so read the target here rather than
    // trusting the (possibly one-tick-stale) sessionId ref.
    sessionId: String(route.query.session ?? '').trim() || sessionId.value || undefined,
    attached: submission,
    activeInputDisposition,
  })
}

// A message the boundary handed back to a subagent's composer goes straight
// back into that tab's composer when the tab is mounted; a tab that is not
// open keeps it under its id until it is (openSubagentTab restores it).
watch(subagentReturnedDraft, () => {
  for (const agentId of drawerTabs.value) applySubagentReturnedDraft(agentId)
}, { deep: true })

// A message that never became a turn — withdrawn before it began, handed back
// by a run that ended before taking it, or not taken by a run that had just
// ended — is the user's draft again, with everything it attached.
watch(returnedDraft, () => {
  const draft = takeReturnedDraft()
  if (draft) promptRef.value?.restoreSubmission(draft)
  const notice = takeReturnedNotice()
  const noticeCode = takeReturnedNoticeCode()
  // A busy refusal is the thread's to say: the conversation is running
  // somewhere else, and the block under its last message names why nothing
  // went while the words wait in the composer. Every other refusal stays the
  // composer's own notice.
  if (noticeCode === 'session_running' || noticeCode === 'session_running_elsewhere') {
    busyNotice.value = noticeCode
    return
  }
  // A refusal may arrive as the stable code alone (a subagent that ended before
  // it took the message, plan 143): its sentence is written where it is drawn.
  if (notice || noticeCode) {
    composerNotice.value = { title: t('chat.messageNotSent'), detail: notice ?? '', ...(noticeCode ? { detailCode: noticeCode } : {}) }
  }
})

/** What the composer has to tell the user about a message or file it kept. */
const composerNotice = ref<{ title: string; detail: string; detailCode?: string } | null>(null)
// A refusal the runtime classified carries its code: its sentence is written
// when the notice is drawn, in the language the viewer is reading then —
// including a switch made while the notice is on screen — the way a run's
// error block does. The runtime's own sentence shows only when the code is
// not one this build knows.
const composerNoticeDetail = computed(() => {
  const notice = composerNotice.value
  if (!notice) return ''
  const code = notice.detailCode?.trim()
  return (code ? formatProviderError({ code }, locale.value) : null) ?? notice.detail
})

/**
 * The composer turned files away as they were added — past the file limit, or
 * of a type it does not accept. The user hears about it; nothing is dropped
 * without a word.
 */
function handleComposerError(err: { code: string; message: string }) {
  const detail = err.code === 'max_files'
    ? t('chat.attachTooMany', { max: composerMaxFiles })
    : err.code === 'accept'
      ? t('chat.attachUnsupported')
      : err.message
  composerNotice.value = { title: t('chat.fileNotAdded'), detail }
}

watch(isStreaming, (streaming, wasStreaming) => {
  if (wasStreaming && !streaming) {
    fetchSessions()
    // A finished turn may have changed the workspace; refresh the tree only
    // when it has been loaded at all (the workbench was opened once).
    void workspaceTreeRefresh()
    void loadRoster()
  }
})

watch(refreshToken, () => {
  void loadRoster()
})

onMounted(async () => {
  workbenchMq = window.matchMedia('(max-width: 1023px)')
  syncWorkbenchOverlay()
  workbenchMq.addEventListener('change', syncWorkbenchOverlay)
  void fetchSessions()
  void loadRoster()
  void loadProjects()
  void (async () => {
    target.value = await defaultTarget()
  })()
})

// The address bar is the one source of which session is open: every entry
// point navigates, and this watch applies the result.
watch(() => route.query.session, (value) => {
  const sid = String(value ?? '').trim()
  // A conversation switch clears the "created project" line and any busy
  // notice: both belong to the thread that was just opened.
  if (sid !== String(sessionId.value ?? '').trim()) {
    createdLine.value = null
    busyNotice.value = ''
  }
  // A new conversation is the page itself: the workbench column belongs to a
  // conversation, so asking for one closes it rather than leaving it behind —
  // and so does the thread, which would otherwise stay on screen under an
  // address that names no session (and keep taking the composer's messages).
  if (!sid) {
    workbench.close()
    if (sessionId.value) resetForNewChat()
  }
  if (sid && sid !== sessionId.value) switchToSession(sid)
}, { immediate: true })

watch(sessionId, (sid) => {
  void loadSessionInfo(sid)
}, { immediate: true })

/**
 * The project whose MCP and language-server entries this conversation would
 * load: the open conversation's own project, or — before one is open — the
 * project the composer has picked. A conversation that belongs to no project
 * has no project scope, so there is nothing to ask about.
 */
const projectServersScopeId = computed(() => {
  const sid = String(sessionId.value ?? '').trim()
  if (sid) return String(sessionProject.value?.id ?? '').trim()
  return String(target.value?.projectId ?? '').trim()
})

/** The entries the project declares and nobody has confirmed yet, in the two
 * groups the dialog asks about. */
const projectServersMcp = ref<ProjectServerPendingRow[]>([])
const projectServersLsp = ref<ProjectServerPendingRow[]>([])
const projectServersOpen = ref(false)
const projectServersBusy = ref(false)
const projectServersError = ref('')
let projectServersGeneration = 0

/**
 * Read what the dialog would ask about: the project's undecided MCP and
 * language-server entries in one read. Nothing pending keeps the dialog
 * closed; a read that could not be made is not an empty list — the entries
 * stay pending and the next session asks again.
 */
async function loadProjectServers(projectId: string): Promise<void> {
  const generation = ++projectServersGeneration
  try {
    const answer = await forebrainApi.projectServersPending(projectId)
    if (generation !== projectServersGeneration) return
    projectServersMcp.value = answer.mcp
    projectServersLsp.value = answer.lsp
    projectServersOpen.value = answer.mcp.length > 0 || answer.lsp.length > 0
  } catch (cause) {
    if (generation !== projectServersGeneration) return
    projectServersError.value = getErrorMessage(cause)
  }
}

/**
 * Record the whole answer at once: every entry the dialog listed is decided —
 * checked means allowed, unchecked means declined — and the switch turns on
 * with it. Each choice carries the fingerprint of the row the dialog showed,
 * so a project file that moved under the operator is refused whole and asked
 * about again.
 */
async function answerProjectServers(payload: { allowed: Record<string, boolean>; alwaysAllow?: boolean }): Promise<void> {
  const projectId = projectServersScopeId.value
  if (!projectId || projectServersBusy.value) return
  projectServersBusy.value = true
  projectServersError.value = ''
  const choice = (rows: ProjectServerPendingRow[]) =>
    rows.map((row) => ({ name: row.name, fingerprint: row.fingerprint, allow: payload.allowed[row.name] === true }))
  try {
    await forebrainApi.projectServersConsent(projectId, {
      mcp: choice(projectServersMcp.value),
      lsp: choice(projectServersLsp.value),
      alwaysAllow: payload.alwaysAllow === true,
    })
    // The read decides whether anything is still asking: nothing pending
    // closes the dialog, and entries that changed during the flight come back
    // as rows of their own.
    await loadProjectServers(projectId)
    // The answer is what this session's own MCP reconcile will find, so the
    // conversation is bound again: the gateway reconciles on every bind, and
    // the entries the reader allowed are up in the session they are in.
    rebindSessionObserver()
  } catch (cause) {
    projectServersError.value = getErrorMessage(cause)
    // The list is read again, so an entry that changed under the dialog is
    // shown again with its new fingerprint instead of the one that failed,
    // and the dialog stays open to ask about what is still pending.
    await loadProjectServers(projectId)
  } finally {
    projectServersBusy.value = false
  }
}

function confirmProjectServers(payload: { allowed: Record<string, boolean>; alwaysAllow: boolean }): void {
  void answerProjectServers(payload)
}

/** Decline every listed entry — the button, and the dialog's own close (×,
 * Escape, the mask): both are recorded, so nothing asked is asked again. */
function declineAllProjectServers(): void {
  void answerProjectServers({ allowed: {} })
}

// A conversation that opens re-resolves what it would load, so the entries
// awaiting an answer are read when the conversation changes and when the
// project it belongs to changes.
watch([sessionId, projectServersScopeId], () => {
  const projectId = projectServersScopeId.value
  if (!projectId) {
    projectServersMcp.value = []
    projectServersLsp.value = []
    projectServersOpen.value = false
    return
  }
  void loadProjectServers(projectId)
}, { immediate: true })

// Every refresh of the shared list (a turn's end, the drawer opening, a
// rename) re-reads the open conversation's own facts, so a title the
// gateway just wrote shows up without leaving the page.
watch(sessions, () => {
  void loadSessionInfo(sessionId.value)
})

// Keep the address bar honest when the session changes from inside the view
// (a slash command switching sessions, a roster jump).
watch(sessionId, (sid) => {
  // While a send is streaming, the address bar leads: a send into the
  // session the drawer just opened would otherwise be dragged back to the
  // previous session's URL here.
  if (sid && !isStreaming.value && route.query.session !== sid) {
    // A real session is open, so the new-conversation marker has done its job.
    const query: Record<string, string> = {}
    for (const [key, value] of Object.entries(route.query)) {
      if (key !== 'new' && typeof value === 'string') query[key] = value
    }
    query.session = sid
    void router.replace({ query })
  }
})

/**
 * `?agent=<id>` asks for one subagent's tab of the open conversation — the way
 * a roster jump from another page lands on it. The parameter is spent as soon
 * as it is answered, so a reload does not reopen what the user closed.
 */
watch([() => route.query.agent, () => subagents.value.length, historyLoading], () => {
  const agentId = String(route.query.agent ?? '').trim()
  if (!agentId) return
  if (subagents.value.some((record) => record.agentId === agentId)) {
    void openSubagentTab(agentId)
  } else if (historyLoading.value) {
    // Still loading: the subagent may yet arrive with its event pages.
    return
  }
  // Nothing answers to that id: the parameter is spent either way.
  const query: Record<string, string> = {}
  for (const [key, value] of Object.entries(route.query)) {
    if (key !== 'agent' && typeof value === 'string') query[key] = value
  }
  void router.replace({ query })
}, { immediate: true })



onUnmounted(() => {
  workbenchMq?.removeEventListener('change', syncWorkbenchOverlay)
})
</script>

<style scoped>
/* The top bar's crowd of agents (plan 200 §3): their identity blocks stacked,
   the first on top, with the count beside them. It is the one control that
   says the machine has other people on it. */
.peer-crowd {
  position: relative;
}

.peer-crowd-stack {
  display: inline-flex;
  align-items: center;
}

/* Each block overlaps the one behind it, so three agents read as a pile
   rather than a row of chips. */
.peer-crowd-stack > .peer-mark {
  position: relative;
  box-shadow: 0 0 0 2px var(--forebrain-surface);
}

.peer-crowd-stack > .peer-mark + .peer-mark {
  margin-left: -2px;
}

.peer-crowd-count {
  font-variant-numeric: tabular-nums;
}

/* The prototype's .col (chat column) and .thread padding: the scroll container
   spans the pane so the scrollbar sits at its right edge, while the column —
   width and breathers — is what the reader reads. */
.chat-thread-col {
  width: min(760px, 100% - 48px);
  margin-inline: auto;
}

/* The turn's pieces: the fold's block, then the answer, 12px apart (owner
   2026-12-22); a card's own margins never add to that. */
.msg-blocks {
  display: grid;
  gap: 12px;
}

/* The prototype's .al-say: the assistant's own words hang on the brand mark,
   aligned with the line's content column. Inside the fold they are the turn's
   narration, a notch quieter than the answer the turn ends on. */
.msg-blocks :deep(.al-say) {
  font-size: 14px;
  line-height: 1.75;
  color: var(--forebrain-text);
}

.msg-blocks :deep(.activity-fold .al-say) {
  font-size: 12.5px;
  line-height: 1.62;
  color: var(--forebrain-text-2);
}

/* The answer (owner 2026-11-28): the turn's last words at the left margin and
   the full measure — the one full-weight text a turn has. */
.msg-blocks .turn-answer {
  font-size: 15px;
  line-height: 1.78;
  color: var(--forebrain-text);
}

/* New-conversation page (plan 029): the greeting above the composer, the
   project pill at the composer's top-left, and the quick starts below it. */
.chat-greeting {
  font-size: 22px;
  font-weight: 600;
  letter-spacing: -0.01em;
  color: var(--forebrain-text);
}

/* The new-conversation page is one centred column (prototype .nc, owner
   2026-10-18): greeting, composer and quick starts centred as a group, 22px
   apart, inside a 24px inset — so the pane's top and bottom insets match
   whatever the group's height is. */
.chat-col--fresh {
  justify-content: center;
  align-items: center;
  gap: 22px;
  padding: 24px;
}

.chat-col--fresh > * {
  flex: none;
}

/* The prototype's .composer: the same width as the column above it, with the
   pane's bottom breather carried by its own margin. */
.chat-composer {
  flex: none;
  width: min(760px, 100% - 48px);
  margin: 0 auto 16px;
}

.chat-col--fresh .chat-composer {
  margin-bottom: 0;
}

/* The read-only bar of a batch execution (plan 153 A11, prototype
   .task-readonly-bar): the input's own width and corner, a hairline box on the
   page's tint, the state's acts on its right. */
.task-readonly-bar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px 14px;
  width: min(760px, 100% - 48px);
  margin: 0 auto;
  padding: 10px 12px;
  border: 1px solid var(--forebrain-divider);
  border-radius: 12px;
  background: var(--forebrain-bg-alt);
  color: var(--forebrain-muted-text);
  font-size: 11.5px;
}

.task-readonly-bar .grow {
  flex: 1;
}

.task-readonly-bar .mono {
  font-family: var(--forebrain-mono-font);
  color: var(--forebrain-text-2);
}

.task-readonly-bar > svg.lucide {
  color: var(--forebrain-muted-text);
}

@media (max-width: 780px) {
  .task-readonly-bar .grow {
    display: none;
  }
}

.chat-col--fresh .starters {
  padding-top: 22px;
}

/* The prototype's .composer .ctop (:875): the project pill inside the box's
   top edge, 8px down and 10px in from it. */
.ctop,
.composer-ctop {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 8px 10px 0;
  position: relative;
}

/* A conversation whose directory is gone can take nothing: the box says so by
   its surface alone (prototype .composer.locked). */
.composer-locked :deep([data-slot='input-group']) {
  background: var(--forebrain-bg-alt);
}

.starters {
  display: flex;
  flex-wrap: wrap;
  gap: 10px;
  justify-content: center;
  padding-top: 12px;
}

.starter {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  height: 32px;
  padding: 0 12px;
  border: 1px solid var(--forebrain-divider);
  border-radius: 8px;
  background: var(--forebrain-surface);
  color: var(--forebrain-text-2);
  font-size: 12.5px;
  cursor: pointer;
}

.starter:hover {
  border-color: var(--forebrain-divider-strong);
  color: var(--forebrain-text);
}

/* The prototype's .sys-line: a muted 12px line centred in the column, with the
   green kept for its icon alone (prototype :776-777). */
.sys-line {
  justify-self: center;
  display: flex;
  align-items: center;
  gap: 6px;
  width: 100%;
  justify-content: center;
  font-size: 12px;
  color: var(--forebrain-muted-text);
  padding: 4px 0;
}

.sys-line svg.lucide {
  width: 14px;
  height: 14px;
  color: var(--forebrain-success);
}

/* The prototype's .u-wrap / .u / .u-acts (plan 033): the user's own words are
   the bubble and nothing else — the actions sit under it on the page, and what
   the message attached sits in it. */
.u-wrap {
  display: grid;
  justify-items: end;
  gap: 2px;
}
.u {
  justify-self: end;
  /* The prototype's .u: no width of its own — the bubble is sized to the words
     and capped at 80% of the column — so a long message stays inside the row. */
  max-width: 80%;
  background: var(--forebrain-brand-soft);
  border-radius: 10px;
  padding: 9px 13px;
}
.u-origin {
  justify-self: end;
  font-size: 11px;
  color: var(--forebrain-muted-text);
}
.u-acts {
  display: flex;
  gap: 2px;
  opacity: 0;
  transition: opacity 120ms ease;
}
.u-wrap:hover .u-acts,
.u-wrap:focus-within .u-acts {
  opacity: 1;
}
.u-acts .icon-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 28px;
  height: 28px;
  border-radius: 6px;
  color: var(--forebrain-muted-text);
}
.u-acts .icon-btn:hover:not(:disabled) {
  background: var(--forebrain-button-alt-hover-bg);
  color: var(--forebrain-text-2);
}
.u-acts .icon-btn:disabled {
  opacity: 0.4;
  cursor: not-allowed;
}
@media (prefers-reduced-motion: reduce) {
  .u-acts {
    transition: none;
  }
}
.rewind-undo {
  font-size: 12px;
  color: var(--forebrain-brand-1);
  background: none;
  border: none;
  padding: 0;
  cursor: pointer;
}
.rewind-undo:hover {
  text-decoration: underline;
}

</style>
