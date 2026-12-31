<template>
  <div class="wv-app">
    <!-- The panel's own settings (plan 422): a whole page where the
         conversation was, drawn like the editor's settings — and the same
         pages, with a rail, when the host opens them in an editor tab. -->
    <SettingsWorkbench
      v-if="settingsTabPage !== null"
      :page="settingsTabPage"
      :settings-count="settingsCount"
      :project-id="settingsProjectId"
      :has-project-scope="settingsHasProjectScope"
      :on-open-native="() => transport.openPluginSettings()"
    />
    <div v-else-if="settingsPage" class="wv-page" data-testid="settings-page-host">
      <SettingsPages :on-open-tab="openSettingsTab" @back="settingsPage = false" />
    </div>
    <!-- The processes panel (plan 520): what is running in this harness process,
         drawn by the shared ProcessesPanel the web page mounts too. Its entry
         is the header's terminal button and its close hands the window back to
         the conversation; a failed read shows the panel's own error state. -->
    <div v-else-if="processesOpen" class="wv-page wv-processes-page" data-testid="processes-page-host">
      <div class="wv-processes-head">
        <b>{{ t('nav.processes') }}</b>
        <span class="grow" />
        <button
          type="button"
          class="wv-icon-btn"
          :aria-label="t('common.close')"
          :title="t('common.close')"
          data-testid="processes-close"
          @click="processesOpen = false"
        >
          <X class="size-3.5" aria-hidden="true" />
        </button>
      </div>
      <div class="wv-processes-body">
        <ProcessesPanel />
      </div>
    </div>
    <div v-else class="wv-chat">
    <header class="wv-h" data-testid="webview-header">
      <span class="wv-h-title">{{ headerTitle }}</span>
      <span class="grow" />
      <!-- No conversation yet, nothing to act on: a new chat would reset the
           empty one, and the subagent drawer and the workbench both draw
           nothing without a conversation. The three stay out of an empty
           window until there is one (owner 2026-11-30). -->
      <template v-if="!isFreshChat">
        <button
          v-if="anchorCount > 0"
          type="button"
          class="wv-icon-btn"
          :aria-label="t('chat.anchors')"
          :title="t('chat.anchors')"
          :aria-expanded="anchorsOpen ? 'true' : 'false'"
          aria-haspopup="listbox"
          data-testid="header-anchors"
          @click="anchorsOpen = !anchorsOpen"
        ><ListTree class="size-3.5" aria-hidden="true" /></button>
        <button
          type="button"
          class="wv-icon-btn"
          :aria-label="t('chatDrawer.newChat')"
          :title="t('chatDrawer.newChat')"
          data-testid="header-new-chat"
          @click="newChat"
        >
          <Plus class="size-3.5" aria-hidden="true" />
        </button>
        <button
          type="button"
          class="wv-icon-btn"
          :aria-label="t('chat.subagentDrawer')"
          :title="t('chat.subagentDrawer')"
          data-testid="header-subagents"
          @click="openSubagentDrawer"
        >
          <Bot class="size-3.5" aria-hidden="true" />
        </button>
        <button
          type="button"
          class="wv-icon-btn"
          :aria-label="t('chat.workbench')"
          :title="t('chat.workbench')"
          data-testid="header-workbench"
          @click="workbench.toggle()"
        >
          <PanelRight class="size-3.5" aria-hidden="true" />
        </button>
        <button
          type="button"
          class="wv-icon-btn"
          :aria-label="t('nav.processes')"
          :title="t('nav.processes')"
          data-testid="header-processes"
          @click="processesOpen = true"
        >
          <SquareTerminal class="size-3.5" aria-hidden="true" />
          <!-- The running count beside the icon (plan 654): the header says
               work is still going even when the chat page is not on screen. -->
          <span v-if="backgroundProcesses.length > 0" data-testid="header-processes-count">{{ backgroundProcesses.length }}</span>
        </button>
      </template>
    </header>
    <main class="wv-main">
      <!-- A batch project on this surface: the task runs elsewhere, so there
           is nothing to compose and no entry to offer. -->
      <div v-if="batchGate" class="wv-empty" data-testid="chat-batch-gate">
        <div>
          <h3>{{ target?.name }}</h3>
          <p>{{ t('chat.panelBatchGateBody') }}</p>
        </div>
      </div>
      <!-- The new chat's own page: the same hero the prototype draws, with
           the project pill in the composer. -->
      <div v-else-if="isFreshChat" class="wv-empty" data-testid="webview-empty-hero">
        <div>
          <span class="wv-empty-mark" aria-hidden="true"><Sparkles class="size-4" /></span>
          <h3>{{ t('chat.panelEmptyTitle') }}</h3>
        </div>
      </div>
      <!-- The MCP servers that failed to start, named where the thread begins. -->
      <McpNotice v-if="mcpFailures.length" :failures="mcpFailures" />
      <ThreadView
        v-show="!isFreshChat"
        class="wv-thread-scroll"
        :messages="messages"
        :session-id="sessionId"
        :is-streaming="isStreaming"
        :error="error"
        :history-loading="historyLoading"
        :history-error="historyError"
        :scope="workbenchScope"
        :busy-notice="busyNotice"
        :session-artifacts="sessionArtifacts"
        :subagent-call-tasks="subagentCallTasks"
        :now="subagentNow"
        :active-agent-id="drawerVisible ? shownActive : ''"
        :list-open="anchorsOpen"
        :can-load-older="!!sessionId && !olderExhausted"
        :loading-older="olderLoading"
        :active-run-id="activeRunId"
        :plan-pending="Boolean(exitPlanPending)"
        :project-root="sessionInfo?.project?.root ?? ''"
        :project-type="sessionInfo?.project?.projectType ?? ''"
        @update:list-open="anchorsOpen = $event"
        @load-older="loadOlderMessages"
        @choose="pickFromNotice"
        @copy-message="copyMessage"
        @rewind="openRewind"
        @retry-history="retryHistory"
        @focus-composer="focusComposer"
        @open-deliverable="openDeliverable"
        @open-doc="openDocTab"
        @open-agent="openSubagentTab"
      />
    </main>
    <!-- The session's todo checklist, above the composer: the chip in the
         bar toggles it. -->
    <TodoPanel
      v-if="todosOpen && latestTodo"
      :todo="latestTodo"
      :unread="todoUnread"
      :flash="todoFlash"
      @read="markTodoRead"
      @read-all="markAllTodosRead"
      @close="todosOpen = false"
    />
    <!-- The plan approval takes the input's place while the planner waits:
         no card in the thread, the dock here, the composer underneath. -->
    <PlanApprovalDock
      v-if="exitPlanPending"
      :action="exitPlanPending"
      :session-id="sessionId ?? ''"
      :session-type="sessionInfo?.project?.projectType ?? ''"
      :on-open-plan="openPlanDoc"
    />
    <!-- A side question (/btw, plan 542) and its answer: above the composer,
         never in the thread — the panel the web page mounts too. -->
    <BtwPanel :store="sideQuestions" />
    <ComposerBar
      v-show="!exitPlanPending && !batchGate"
      ref="composerRef"
      :side-questions="true"
      :session-id="sessionId"
      :mode="mode"
      :is-streaming="isStreaming"
      :composer-locked="composerLocked"
      :placeholder="composerPlaceholder"
      :submit-label="submitLabel"
      :submit-status="submitStatus"
      :session-model-data="sessionModelData"
      :session-efforts="sessionEfforts"
      :session-default-effort="sessionDefaultEffort"
      :scope="workbenchScope"
      :suggestion="suggestion"
      :queue-visible="queueVisible"
      :pending-input-preview="pendingInputPreview"
      :available-bots="availableBots"
      :bots-fetch-done="botsFetchDone"
      :context-used-percent="contextUsedPercent"
      :session-output-rate="sessionOutputRate"
      :composer-notice="composerNotice"
      :fresh-chat="isFreshChat"
      :enter-behavior="composerEnterBehavior"
      :projects="projects"
      :target="target"
      :target-locked="targetLocked"
      :pill-invalid="pillInvalid"
      :runtime-status="runtimeStatus"
      :auto-continue="autoContinueForView('')"
      :background-processes="backgroundProcesses"
      :held-peer="heldPeer"
      :todo-count-text="todoCountText"
      :todo-total="todoTotal"
      :todo-unread="todoUnread.length"
      :todos-open="todosOpen"
      :compact="drawerVisible"
      @send="handleSubmit"
      @stop="cancel()"
      @select-mode="selectMode"
      @select-effort="selectEffort"
      @pick-model="pickDraftModel"
      @model-saved="loadSessionModel(sessionId ?? '')"
      @files-picked="onFilesPicked"
      @queue-follow-up="nextSubmissionDisposition = 'queue'"
      @edit-last-queued="restoreLastQueuedMessage"
      @interrupt-run="interruptAndSendPendingSteers"
      @typed="onComposerTyped"
      @escape="cancelAutoContinue('')"
      @suggestion-accepted="acceptSuggestion"
      @insert-plus="insertPlusCommand"
      @pick-target="pickTarget"
      @browse-folder="browseFolder"
      @toggle-todos="todosOpen = !todosOpen"
      @open-context="workbench.openOn('context')"
      @manage-memory="openMemorySettings"
      @peer-release="releaseHeldPeer"
      @peer-deny="denyHeldPeer"
      @peer-settled="settleHeldPeer"
      @view-processes="processesOpen = true"
    />
    <!-- The subagents this conversation dispatched, beside the thread: one
         tab each, its own composer, its own queue. -->
    <SubagentDrawer
      v-if="drawerVisible"
      :tabs="drawerRecords"
      :active="shownActive"
      :records="conversationSubagents"
      :seen="seenAgentActivity"
      :now="subagentNow"
      :overlay="true"
      :doc-tabs="docTabs"
      :active-doc="docActive"
      :order="drawerOrder"
      @select="selectSubagentTab"
      @close-tab="closeSubagentTab"
      @open="openSubagentTab"
      @collapse="drawerOpen = false"
      @select-doc="selectDocTab"
      @close-doc="closeDocTab"
      @escape-key="docActive ? closeDocTab(docActive) : (drawerOpen = false)"
    >
      <!-- The documents a card head opened — a whole command, a whole title,
           a whole output — in the same drawer, beside the subagents. -->
      <template v-for="tab in docTabs">
        <ToolDocCommand
          v-if="tab.kind === 'command'"
          v-show="tab.id === docActive"
          :key="tab.id"
          :command="tab.command ?? tab.text"
        />
        <ToolDocOutput
          v-else-if="tab.kind === 'output' && outputSourceOf(tab)"
          v-show="tab.id === docActive"
          :key="tab.id"
          :source="outputSourceOf(tab)!"
        />
        <ToolDocTitle
          v-else-if="tab.kind === 'title'"
          v-show="tab.id === docActive"
          :key="tab.id"
          :text="tab.text"
        />
      </template>
      <SubagentTab
        v-for="record in drawerRecords"
        v-show="!docActive && record.agentId === shownActive"
        :key="record.agentId"
        :ref="(el: unknown) => setSubagentTabRef(record.agentId, el)"
        :record="record"
        :fold-state="agentFolds[record.agentId] ?? {}"
        :call-tasks="subagentCallTasks"
        :now="subagentNow"
        :scope="workbenchScope"
        :active-agent-id="shownActive"
        :pending-input="subagentPendingInput[record.agentId] ?? emptyPendingInputPreview()"
        :auto-continue="autoContinueForView(record.agentId)"
        :notice="subagentNotices[record.agentId] ?? null"
        @submit="onSubagentSubmit(record.agentId, $event)"
        @fold-change="onSubagentFold(record.agentId, $event)"
        @open-agent="openSubagentTab"
        @open-doc="openDocTab"
        @stop="stopSubagent(record.agentId)"
        @pause="pauseSubagent(record.agentId)"
        @edit-last-queued="recallIntoTab(record.agentId)"
        @interrupt-run="interruptSubagentToSend(record.agentId)"
        @typed="cancelAutoContinue(record.agentId)"
        @files-picked="(files: PickedFile[]) => onFilesPicked(files, record.agentId)"
        @dismiss-notice="subagentNotices[record.agentId] = null"
      />
    </SubagentDrawer>
    <!-- The workbench: what is alive and what it spent, the context report and
         the files this conversation changed. 工作目录 is left out: the VS Code
         window already shows the project directory in its Explorer.
         The sidebar is narrow, so it overlays the thread rather than narrowing
         it — the same overlay the web uses below its lg breakpoint. -->
    <ChatWorkbench
      v-if="workbench.open.value && !isFreshChat && !drawerVisible"
      :records="runningRoster"
      :loading="rosterLoading"
      :error="rosterError"
      :streaming="isStreaming"
      :overlay="true"
      :scope="workbenchScope"
      :root-path="sessionInfo?.project?.root ?? ''"
      :requested-tab="workbench.requested.value"
      :hide-changes="hideChangesTab"
      :hide-tree="true"
      @requested-tab-shown="workbench.consumed()"
      @close="workbench.close()"
      @view="viewRoster"
      @cancel="cancelRoster"
      @cancel-all="cancelAll"
      @insert-ref="insertWorkspaceRef"
      @open-plan="openPlanDoc"
    />
    <!-- The folder the next conversation runs in: the same browser the web
         opens from the pill, over the host's own directory listing. -->
    <FolderDialog
      v-if="folderOpen"
      :projects="projects"
      :initial-path="target?.root"
      @select="onFolderPick"
      @cancel="folderOpen = false"
    />
    <!-- An attached file is saved into the project before it is sent: the
         same "save to" dialog the web asks, nothing uploads until confirmed. -->
    <AttachSaveDialog
      :open="attachOpen"
      :project="attachProject"
      :files="attachRows"
      :initial-dir="attachDir"
      @confirm="confirmAttach"
      @cancel="closeAttach"
    />
    <!-- The language server the turn recommended: the card owns its own
         install poll and its goodbye, exactly as the web's does. -->
    <LspRecommendationCard
      v-if="lspRecommendation"
      :recommendation="lspRecommendation"
      :session-id="sessionId ?? undefined"
      @close="lspRecommendation = null"
    />
    <!-- The project's servers that still want an answer, asked in the panel
         the way the web asks them, and recorded the same way. -->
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
    <!-- Rewinding to a message: the preview says what it takes back. -->
    <RewindDialog
      v-if="rewindOpen"
      :message="rewindTarget?.content ?? ''"
      :preview="rewindPreview"
      :busy="rewindBusy"
      :error="rewindError"
      :savepoint-supported="sessionInfo?.savepointSupported !== false"
      @restore="restoreRewind"
      @cancel="rewindOpen = false"
    />
    <!-- The rewind undo line: after a rewind it offers to put it all back. -->
    <div v-if="rewindLine" class="wv-undo-line" data-testid="rewind-undo-line">
      <span>{{ rewindLine }}</span>
      <button type="button" class="wv-retry" data-testid="rewind-undo" @click="undoRewind">{{ t('chat.rewindUndo') }}</button>
    </div>
    </div>
    <!-- The shared icon actions use v-tip; the webview needs the same one
         renderer the web app mounts, or their hover labels never appear. -->
    <AppTooltip />
  </div>
</template>

<script setup lang="ts">
// The chat workbench: the state machine is useChatStream — the same one the
// web's conversation runs, over the injected transport — and this shell only
// wires it to the panels' surfaces: the header, the thread, the composer.
// The trust question rides the host's three-branch RPC; no TrustDialog is
// drawn here. What its steps own is not wired yet: the todo chip, the
// approval gate, the plan dock, the deliverable group.
import { computed, inject, onMounted, ref, watch } from 'vue'
import { Bot, ListTree, PanelRight, Plus, Sparkles, SquareTerminal, X } from 'lucide-vue-next'
import ComposerBar from './components/ComposerBar.vue'
import ThreadView from './components/ThreadView.vue'
import TodoPanel from './components/TodoPanel.vue'
import SettingsPages from './components/settings/SettingsPages.vue'
import SettingsWorkbench from './components/settings/SettingsWorkbench.vue'
import McpNotice from '@/components/chat/McpNotice.vue'
import LspRecommendationCard from '@/components/chat/LspRecommendationCard.vue'
import PlanApprovalDock from '@/components/chat/PlanApprovalDock.vue'
import BtwPanel from '@/components/chat/BtwPanel.vue'
import ProjectServersConsentDialog from '@/components/chat/ProjectServersConsentDialog.vue'
import RewindDialog from '@/components/chat/RewindDialog.vue'
import FolderDialog from '@/components/chat/FolderDialog.vue'
import AttachSaveDialog from '@/components/chat/AttachSaveDialog.vue'
import ChatWorkbench from '@/components/chat/ChatWorkbench.vue'
import ToolDocCommand from '@/components/chat/ToolDocCommand.vue'
import ToolDocOutput from '@/components/chat/ToolDocOutput.vue'
import ToolDocTitle from '@/components/chat/ToolDocTitle.vue'
import SubagentDrawer from '@/components/chat/SubagentDrawer.vue'
import SubagentTab from '@/components/chat/SubagentTab.vue'
import ProcessesPanel from '@/components/processes/ProcessesPanel.vue'
import AppTooltip from '@/components/common/AppTooltip.vue'
import { TRANSPORT_KEY } from './transport'
import { useChatStream, emptyPendingInputPreview, type ChatMessage, type PlanUpdateData } from '@/composables/useChatStream'
import { sessionAnchorsOf } from '@/components/chat/sessionAnchors'
import { useChatSessions } from '@/composables/useChatSessions'
import { usePendingActions } from '@/composables/usePendingActions'
import { providePendingActions } from '@/composables/providePendingActions'
import { providePeerDirectory } from '@/composables/providePeerDirectory'
import { provideSurfaceNavigation } from '@/composables/provideSurfaceNavigation'
import { useWorkbench } from '@/composables/useWorkbench'
import { agentRosterConversationTarget, useAgentRoster } from '@/composables/useAgentRoster'
import { type DocTab } from '@/composables/useDocTabs'
import { getErrorMessage, forebrainApi, type AgentRosterRow, type ProjectRecord, type SessionModelOption, type SessionModelResponse, type WorkspaceScope } from '@/lib/api'
import type { ArtifactView } from '@/lib/artifacts'
import { baseName, sameRoot, targetFromFolder, targetFromProject, type ProjectTarget } from '@/lib/projectTarget'
import { lastSessionIdValue } from '@/composables/useLastSession'
import { isAllowedAttachmentType, type PickedFile, type SubmittedAttachment } from '@/lib/composerSubmission'
import type { BotOption } from '@/components/ForebrainPromptTextarea.vue'
import { t } from '@/locales'

const injectedTransport = inject(TRANSPORT_KEY)
// main.ts is the only mount point and it always provides; a missing transport
// is a wiring bug, not a state to render around.
const transport: NonNullable<typeof injectedTransport> = injectedTransport
  ?? (() => { throw new Error('the chat workbench needs the webview transport provided') })()

/**
 * The settings page on screen (plan 422): `true` while the panel's own pages
 * replace the conversation. Which of them, and the walk between them, belongs
 * to {@link SettingsPages}; opening is a local decision, so the page is here
 * before any request is answered.
 */
const settingsPage = ref(false)

/** The processes page (plan 520): the shared ProcessesPanel over this harness
 *  process's running background processes. The header's terminal button opens
 *  it and its close hands the window back to the conversation. */
const processesOpen = ref(false)

/** The page a settings tab was opened on, or null when this webview is the
 *  sidebar. The host posts it; the tab draws its own rail around the pages. */
const settingsTabPage = ref<'models' | 'accounts' | 'suggestions' | 'memory' | null>(null)

/** How many settings this extension contributes — the host's own count, for
 *  the tab's 「扩展设置（N）」. Never a number written down here. */
const settingsCount = ref(0)

/**
 * Opens these pages in an editor tab: where the sidebar's 340–440px widens to
 * a rail and full-width rows. The narrow layouts used to push drawers sideways
 * for this width; a tab is the editor's own answer.
 */
function openSettingsTab(): void {
  void transport.openSettingsTab('models')
}

/** The recall popover's Manage memory link (plan 586/588): the settings tab's
 *  own Memories page, opened through the host exactly as the settings button
 *  opens its model list. Memory is managed there, never inside the popover. */
function openMemorySettings(): void {
  void transport.openSettingsTab('memory')
}

const stream = useChatStream({ sideQuestions: true })
const {
  sessionId, mode, isStreaming, error, messages, historyLoading, historyError,
  mcpStatus,
  suggestion, acceptSuggestion, dismissSuggestion,
  cancelAutoContinue, autoContinueForView,
  pendingInputPreview, editLastQueuedMessage, sendPendingSteersAfterInterrupt, lspRecommendation,
  runtimeStatus, send, cancel, switchMode, switchToSession, resetForNewChat,
  loadOlderMessages, olderLoading, olderExhausted,
  sideQuestions,
  subagents, subagentCallTasks, subagentNow, subagentPendingInput,
  sendToSubagent, recallSubagentInput, pauseSubagent, interruptSubagentToSend,
  loadSubagentBudget, heldPeers, answerPeerHeld, peerDirectory,
  backgroundProcesses,
  sessionArtifacts, sessionOutputRate,
} = stream

// This panel draws the footer's ⇄ count, so its same-tree roster is read live
// — once per bind and again on the server's change event (plan 466). The web
// leaves the switch off: its conversations draw no count.
stream.setPeerTreeLive(true)

// The conversation's prompts (plan 548): the header's way into the anchor list
// appears with the first one the person sent.
const anchorsOpen = ref(false)
const anchorCount = computed(() => sessionAnchorsOf(messages.value).length)

// The cards' "open the page that owns this" has no router here: another
// conversation is this panel's own switch, and the one settings page this
// surface owns is the model drawer — everything else has no entry at all,
// which the capability answer says before a card offers it.
provideSurfaceNavigation({
  openConversation: (sid) => {
    if (sid && sid !== sessionId.value) void switchToSession(sid)
  },
  openSettingsPage: (tab) => {
    if (tab === 'models') settingsPage.value = true
  },
  supportsSettingsPage: (tab) => tab === 'models',
  // A page the reader has to see in a browser — an OAuth approval, a key
  // console — leaves through the host, which judges the address.
  openExternal: (url) => transport.openExternal(url),
  // The panel cannot read the workspace itself: a tool image's pixels come
  // through the host, which writes them where this page may show and open them.
  loadWorkspaceImage: (path, scope) => transport.loadWorkspaceImage(path, scope),
})

// The workbench column and the machine's running roster — the same two
// composables the web's chat page runs.
const workbench = useWorkbench()
const {
  records: rosterRecords,
  loading: rosterLoading,
  error: rosterError,
  loadRoster,
  cancelRoster,
  cancelAll,
} = useAgentRoster()
const runningRoster = computed(() =>
  rosterRecords.value.filter((row) => String(row.status ?? '').trim().toLowerCase() === 'running'))

const queueVisible = computed(() => Boolean(
  pendingInputPreview.value.pendingSteers.length
  || pendingInputPreview.value.queuedMessages.length,
))

const { sessions, fetchSessions } = useChatSessions()

// ---- session steering (the Sessions view's pick arrives here) ----
transport.onOpenSession((sid) => {
  if (sid !== sessionId.value) switchToSession(sid)
})
watch(sessionId, (sid) => {
  if (sid) transport.reportActiveSession(sid)
})

// The header names the conversation: the shared session store carries the
// titles, so the panel reads the same list the Sessions view does.
const headerTitle = computed(() => {
  if (!sessionId.value) return t('sidebar.untitledChat')
  const row = sessions.value.find((candidate) => candidate.id === sessionId.value)
  return row?.title ?? t('chatDrawer.untitled')
})

function newChat() {
  resetForNewChat()
}
transport.onNewChat(() => newChat())
// A settings tab is this same app in the editor area: the host names the page
// it was opened on, and nothing here ever leaves that tab.
transport.onOpenSettings((page) => {
  settingsTabPage.value = page
})

// ---- the fresh chat: project pill, the first send ----
const projects = ref<ProjectRecord[]>([])
const target = ref<ProjectTarget | null>(null)
const pillInvalid = ref(false)

/**
 * The project whose memory the settings tab manages (plan 588): the
 * conversation's own target, judged the way the web's project tab judges
 * scope — a project with no project key has no memory scope of its own, and
 * the tab then shows the global memory only.
 */
const settingsProjectId = computed(() => {
  const id = String(target.value?.projectId ?? '').trim()
  if (!id) return ''
  return projects.value.find((project) => project.id === id)?.id ?? ''
})
const settingsHasProjectScope = computed(() => {
  const id = String(target.value?.projectId ?? '').trim()
  if (!id) return false
  return Boolean(projects.value.find((project) => project.id === id)?.projectKey)
})
const isFreshChat = computed(() => !sessionId.value && !messages.value.length && !isStreaming.value)
/** A batch project's fresh chat takes no conversation: no composer, no CTAs. */
const batchGate = computed(() => isFreshChat.value && target.value?.projectType === 'batch')

const workbenchScope = computed<WorkspaceScope>(() => {
  const sid = String(sessionId.value ?? '').trim()
  if (sid) return { sessionId: sid }
  const pid = String(target.value?.projectId ?? '').trim()
  if (pid) return { projectId: pid }
  return {}
})

const composerLocked = computed(() => false)

const nextSubmissionDisposition = ref<'steer' | 'queue'>('steer')
/** Enter sends or inserts a newline, from the plugin's setting. */
const composerEnterBehavior = ref<'send' | 'newline'>('send')
const busyNotice = ref('')
const composerNotice = ref<{ title: string; detail: string; detailCode?: string } | null>(null)

/** The panel's placeholder names the newline shortcut the entered setting
 *  leaves free; the web page keeps the shared copy unchanged. */
const composerPlaceholder = computed(() =>
  t('chat.placeholder') + t(composerEnterBehavior.value === 'newline' ? 'chat.placeholderEnterNewlineHint' : 'chat.placeholderNewlineHint'),
)
const submitStatus = computed(() => (isStreaming.value ? 'streaming' as const : 'ready' as const))
const submitLabel = computed(() => (isStreaming.value ? t('chat.stopAria') : t('chat.sendAria')))

const availableBots = ref<BotOption[]>([])
// The @ picker's bot section: the panel lists none until its step owns the
// roster, and the fetch is done so the picker does not wait on one.
const botsFetchDone = ref(true)
async function loadProjects() {
  try {
    projects.value = await forebrainApi.projectsList({ sort: 'updated', requireDir: true })
  } catch {
    projects.value = []
  }
}

/** The window's folder layout, pushed by the host when it resolves and whenever
 *  folders change; a single folder or a multi-root file directory is the
 *  conversation's project root. */
const workspaceRoot = ref<string | undefined>(undefined)
const targetLocked = computed(() => Boolean(workspaceRoot.value))

/**
 * Binds the pill to the window's root: an existing project locks it, an unseen
 * single folder stays lazy, a multi-root directory is created eagerly. Any
 * failure still leaves a target, because a locked window must always have one.
 */
async function bindWorkspaceTarget(folders: string[], root?: string): Promise<void> {
  workspaceRoot.value = root
  await loadProjects()
  if (!root) return
  const match = projects.value.find((project) => sameRoot(project.root, root))
  if (match) {
    target.value = targetFromProject(match)
    pillInvalid.value = false
    return
  }
  if (folders.length <= 1) {
    target.value = targetFromFolder(root, undefined)
    return
  }
  try {
    const created = await forebrainApi.projectCreate({ name: baseName(root), root })
    target.value = targetFromProject(created)
  } catch (cause) {
    const response = (cause as { response?: { status?: number; data?: { error?: string; project?: ProjectRecord } } }).response
    if (response?.status === 409 && response.data?.error === 'project_root_taken' && response.data.project) {
      target.value = targetFromProject(response.data.project)
      return
    }
    target.value = targetFromFolder(root)
  }
}

transport.onWorkspace(({ folders, root, settings }) => {
  if (settings) {
    nextSubmissionDisposition.value = settings.followUpQueueMode
    composerEnterBehavior.value = settings.composerEnterBehavior
    settingsCount.value = settings.settingsCount
  }
  void bindWorkspaceTarget(folders, root)
})

/** The pill preselects the last conversation's project only in a window with no
 *  folder of its own, where the global chooser is the point. */
onMounted(() => {
  void loadProjects()
  void fetchSessions()
  const lid = String(lastSessionIdValue() ?? '').trim()
  if (!lid || workspaceRoot.value) return
  void forebrainApi.chatSession(lid).then((info) => {
    if (workspaceRoot.value || !info.project) return
    const match = projects.value.find((p) => p.id === info.project?.id)
    target.value = match
      ? targetFromProject(match)
      : { projectId: info.project.id, name: info.project.name, root: '', isNew: false, trustLevel: 'trusted', projectType: info.project.projectType } as ProjectTarget
  }).catch(() => undefined)
})

function pickTarget(next: ProjectTarget) {
  target.value = next
  pillInvalid.value = false
  // An empty window has no project of its own: the pick opens the folder in
  // THIS window, so the reload binds and locks it. A window with a workspace
  // never calls this.
  if (!workspaceRoot.value && next.root) void transport.openWorkspaceFolder(next.root)
}

// ---- the folder the next conversation runs in ----
const folderOpen = ref(false)

function browseFolder() {
  folderOpen.value = true
}

function onFolderPick(path: string) {
  folderOpen.value = false
  const existing = projects.value.find((p) => p.root === path)
  target.value = targetFromFolder(path, existing)
  pillInvalid.value = false
}

const composerRef = ref<InstanceType<typeof ComposerBar> | null>(null)

function focusComposer() {
  composerRef.value?.focus()
}
void focusComposer

function insertPlusCommand(text: string) {
  composerRef.value?.restoreSubmission({ text, attachments: [], mentionImages: [] })
}

function onComposerTyped() {
  cancelAutoContinue('')
  dismissSuggestion()
}

// Trust is VS Code's own workspace-trust decision: the extension stays off in
// an untrusted folder and asks nothing. A first send into a directory nobody
// has judged still records the same silent trust the terminal writes, so the
// engine's trust gate is satisfied without drawing any box of our own.
async function ensureSessionForSend(): Promise<string | null> {
  if (sessionId.value) return sessionId.value
  const picked = target.value
  if (!picked) {
    pillInvalid.value = true
    composerRef.value?.focusPill()
    return null
  }
  if (picked.trustLevel === 'unknown') {
    void transport.trustRecord(picked.root)
  }
  try {
    const created = await forebrainApi.chatSessionCreate({
      ...(picked.projectId ? { projectId: picked.projectId } : { folder: picked.folder }),
    })
    await applyDraftChoices(created.id)
    sessionId.value = created.id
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

/** What the chips were set to before there was a conversation becomes this
 *  conversation's own choice, ahead of its first turn. */
async function applyDraftChoices(id: string) {
  const model = draftModel.value
  const preset = composerRef.value?.takeDraftPreset() ?? null
  draftModel.value = null
  const writes: Promise<unknown>[] = []
  if (model) writes.push(forebrainApi.saveSessionModel(id, model).catch(() => undefined))
  if (preset) writes.push(forebrainApi.sessionPreset(id, preset).catch(() => undefined))
  await Promise.all(writes)
}

// ---- send / stop ----
async function handleSubmit(message: { text: string }) {
  const text = (message.text ?? '').trim()
  const attachedByComposer = composerRef.value?.hasAttached() ?? false
  if (!text && !attachedByComposer && pendingAttachUpload === null) return
  busyNotice.value = ''
  await waitForPendingAttachUpload()
  const attached = composerRef.value?.takeAttached() ?? { attachments: [], mentionImages: [] }
  if (!text && !attached.attachments.length && !attached.mentionImages.length) return
  composerNotice.value = null
  if (!sessionId.value) {
    const opened = await ensureSessionForSend()
    if (!opened) {
      composerRef.value?.restoreSubmission({ text: message.text ?? '', ...attached })
      return
    }
  }
  const activeInputDisposition = isStreaming.value ? nextSubmissionDisposition.value : undefined
  nextSubmissionDisposition.value = 'steer'
  await send(text, {
    sessionId: sessionId.value ?? undefined,
    attached: { attachments: attached.attachments, mentionImages: attached.mentionImages },
    activeInputDisposition,
  })
}

/** The conversation's own queue: taking the newest queued message back into
 *  the composer. */
async function restoreLastQueuedMessage() {
  const submission = await editLastQueuedMessage()
  if (!submission) return
  composerRef.value?.restoreSubmission(submission)
}

async function interruptAndSendPendingSteers() {
  await sendPendingSteersAfterInterrupt()
}

// ---- attachments: saved into the project, then uploaded over the RPC ----
/** The files a pick or drop handed up, waiting to be saved through the dialog. */
const attachPending = ref<PickedFile[]>([])
const attachProject = ref<{ id: string; name: string } | null>(null)
const attachDir = ref('')
const attachOpen = ref(false)
/** Which composer the files being saved belong to: a subagent's tab, or the
 *  conversation's own when empty. */
const attachTarget = ref('')
let pendingAttachUpload: Promise<void> | null = null
let attachUploadTail: Promise<void> = Promise.resolve()
let attachUploadSeq = 0

/** Clipboard pictures land in the project's own attachments folder, the
 *  terminal's place for a pasted screenshot, with no "save to" dialog. */
const CLIPBOARD_ATTACH_DIR = '.forebrain/attachments'
const IMAGE_MEDIA_TYPES: Record<string, string> = {
  png: 'image/png',
  jpg: 'image/jpeg',
  jpeg: 'image/jpeg',
  gif: 'image/gif',
  webp: 'image/webp',
}

const attachRows = computed(() =>
  attachPending.value.map((f) => ({
    filename: f.filename,
    size: f.file.size,
    mediaType: f.mediaType,
    fromClipboard: f.fromClipboard ?? false,
  })))

/** The image type a picked file stands for, by its own type or its suffix
 *  (a pasted screenshot often carries no type). Empty for anything else. */
function imageMediaTypeOf(item: PickedFile): string {
  const declared = String(item.mediaType ?? '').trim().toLowerCase()
  if (declared.startsWith('image/')) return declared
  const name = String(item.filename || item.file?.name || '').toLowerCase()
  const dot = name.lastIndexOf('.')
  if (dot < 0) return ''
  return IMAGE_MEDIA_TYPES[name.slice(dot + 1)] ?? ''
}

function attachmentMediaTypeOf(item: PickedFile): string {
  return imageMediaTypeOf(item) || String(item.mediaType ?? '').trim() || item.file?.type || ''
}

function isClipboardImage(item: PickedFile): boolean {
  return item.fromClipboard === true && imageMediaTypeOf(item) !== ''
}

/** The File handed to the upload: given the image type the file stands for,
 *  so the stored copy is typed as the picture it is. */
function uploadFileOf(item: PickedFile): File {
  const type = attachmentMediaTypeOf(item)
  if (!type || item.file.type === type) return item.file
  return new File([item.file], item.file.name || item.filename || 'attachment', { type })
}

// One upload queue for the dialog and clipboard saves: a send that lands while
// an upload is running waits for every queued attach to finish first.
function queueAttachUpload(work: () => Promise<void>): Promise<void> {
  const seq = ++attachUploadSeq
  const run = attachUploadTail.then(work, work)
  const tail = run.then(() => undefined, () => undefined).then(() => {
    if (seq === attachUploadSeq) pendingAttachUpload = null
  })
  attachUploadTail = tail
  pendingAttachUpload = tail
  return tail
}

function addUploadedToComposer(targetAgent: string, uploaded: SubmittedAttachment[]) {
  if (!uploaded.length) return
  if (targetAgent) subagentComposer(targetAgent)?.addUploaded(uploaded)
  else composerRef.value?.addUploaded(uploaded)
}

interface UploadedPicked {
  uploaded: SubmittedAttachment[]
  failure: { item: PickedFile; cause: unknown } | null
}

async function uploadPickedFiles(
  files: PickedFile[],
  dir: string,
  session: string,
  options?: { createDir?: boolean; rememberDir?: boolean },
): Promise<UploadedPicked> {
  const uploaded: SubmittedAttachment[] = []
  for (const item of files) {
    try {
      const res = await forebrainApi.filesUpload(uploadFileOf(item), session, dir, options)
      uploaded.push({
        fileId: res.fileId,
        filename: res.name || item.filename || item.file?.name || t('chat.attachment'),
        mediaType: attachmentMediaTypeOf(item),
      })
    } catch (cause) {
      return { uploaded, failure: { item, cause } }
    }
  }
  return { uploaded, failure: null }
}

/**
 * A file the user attached is saved into the project before the message is
 * sent. A picture pasted from the clipboard goes straight into
 * .forebrain/attachments; every other file opens the "save to" dialog first,
 * and nothing uploads until it is confirmed.
 */
async function onFilesPicked(files: PickedFile[], agentId = '') {
  const allowed = files.filter((f) => isAllowedAttachmentType(f.mediaType, f.filename))
  if (!allowed.length) return
  const targetAgent = String(agentId ?? '').trim()
  const clipboardImages = allowed.filter(isClipboardImage)
  const pending = allowed.filter((f) => !isClipboardImage(f))
  if (clipboardImages.length) {
    void queueAttachUpload(async () => {
      const opened = await ensureSessionForSend()
      if (!opened) return
      const project = await attachProjectFor(opened)
      if (!project) return
      const { uploaded, failure } = await uploadPickedFiles(clipboardImages, CLIPBOARD_ATTACH_DIR, opened, {
        createDir: true,
        rememberDir: false,
      })
      if (failure) {
        composerNotice.value = {
          title: t('chat.attachmentNotSaved'),
          detail: t('chat.attachmentUploadFailed', {
            name: failure.item.filename || failure.item.file?.name || t('chat.attachment'),
            reason: getErrorMessage(failure.cause),
          }),
        }
        return
      }
      addUploadedToComposer(targetAgent, uploaded)
    })
  }
  if (pending.length) {
    const opened = await ensureSessionForSend()
    if (!opened) return
    const project = await attachProjectFor(opened)
    if (!project) return
    attachTarget.value = targetAgent
    attachPending.value = pending
    attachProject.value = { id: project.id, name: project.name }
    attachDir.value = project.lastAttachDir ?? ''
    attachOpen.value = true
  }
}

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

/** Save the waiting files into dir and hand them to the composer they came
 *  from. A send that lands before the upload finishes waits for it. */
async function confirmAttach(dir: string) {
  const session = sessionId.value
  const pending = attachPending.value
  if (!session || !pending.length) {
    closeAttach()
    return
  }
  const targetAgent = attachTarget.value
  await queueAttachUpload(async () => {
    const { uploaded, failure } = await uploadPickedFiles(pending, dir, session)
    if (failure) {
      // The dialog stays open so the user can retry; nothing attached is lost.
      composerNotice.value = {
        title: t('chat.messageNotSent'),
        detail: `${t('chat.uploadFailed', { name: failure.item.filename })}\n${getErrorMessage(failure.cause)}`,
      }
      return
    }
    addUploadedToComposer(targetAgent, uploaded)
  })
  closeAttach()
}

async function waitForPendingAttachUpload() {
  while (pendingAttachUpload) {
    await pendingAttachUpload
  }
}

// ---- refusals the runtime hands back ----
watch(stream.returnedDraft, () => {
  const draft = stream.takeReturnedDraft()
  if (draft) composerRef.value?.restoreSubmission(draft)
  const notice = stream.takeReturnedNotice()
  const noticeCode = stream.takeReturnedNoticeCode()
  if (noticeCode === 'session_running' || noticeCode === 'session_running_elsewhere') {
    busyNotice.value = noticeCode
    return
  }
  if (notice || noticeCode) {
    composerNotice.value = { title: t('chat.messageNotSent'), detail: notice ?? '', ...(noticeCode ? { detailCode: noticeCode } : {}) }
  }
})

// ---- model / effort chips ----
// A new chat opened from a conversation inherits that conversation's live
// model (owner 2026-12-18): the server marks the inheritance, and the
// inherited choice — effort included — is held as the draft, so the first
// message pins it as the new conversation's own row, as /new does.
const draftModel = ref<{ modelId?: string; provider: string; model: string; effort?: string } | null>(null)
const sessionModelData = ref<SessionModelResponse | null>(null)
let sessionModelGeneration = 0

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
    if (generation === sessionModelGeneration) sessionModelData.value = null
  }
}

watch(sessionId, (sid, previousSid) => {
  // The conversation being left is the one a new chat inherits its model from.
  void loadSessionModel(sid, previousSid)
}, { immediate: true })

function pickDraftModel(option: SessionModelOption, effort?: string) {
  const data = sessionModelData.value
  if (!data) return
  draftModel.value = { modelId: option.id, provider: option.provider, model: option.model, ...(effort === undefined ? {} : { effort }) }
  sessionModelData.value = { ...data, modelId: option.id, provider: option.provider, model: option.model, effort: effort ?? option.defaultEffort ?? '' }
}

// The catalog facts name the option in force; without a shared catalog row
// the selection itself is the answer (the web reads the same two). A session
// whose model payload carries no options list is the same "no catalog row"
// case, not a crash.
const sessionModelOption = computed(() =>
  (sessionModelData.value?.options ?? []).find((o) => o.id === sessionModelData.value?.modelId) ?? null)
const sessionEfforts = computed(() => sessionModelOption.value?.efforts ?? [])
const sessionDefaultEffort = computed(() => sessionModelOption.value?.defaultEffort ?? '')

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

async function selectMode(next: string) {
  const targetMode = next === 'plan' ? 'plan' : next === 'agent' ? 'agent' : null
  if (!targetMode || mode.value === targetMode || isStreaming.value) return
  await switchMode(targetMode, { sessionId: sessionId.value ?? undefined })
}

// ---- helpers ----
function pickFromNotice(message: ChatMessage, value: string) {
  // A primary agent picked from /agent is a tenant switch on the web; the
  // panel has no tenant chrome, so a pick resolves through the same choose
  // call and nothing else.
  if (!message.id || !message.picker || message.picked !== undefined) return
  void stream.choose(message.id, { command: message.picker.command, value })
}

const contextUsedPercent = computed(() => {
  for (let i = messages.value.length - 1; i >= 0; i--) {
    const left = messages.value[i]?.tokenBudget?.percentLeft
    if (typeof left === 'number' && Number.isFinite(left)) {
      return Math.max(0, Math.min(100, 100 - left))
    }
  }
  return null
})

function copyMessage(message: ChatMessage) {
  void navigator.clipboard?.writeText(message.content ?? '').catch(() => undefined)
}

function retryHistory() {
  const sid = sessionId.value
  if (!sid) return
  void stream.loadMessages(sid)
}

// A finished turn refreshes the shared list, exactly as the web's page does.
watch(isStreaming, (streaming, wasStreaming) => {
  if (wasStreaming && !streaming) void fetchSessions()
})

// ============================================================================
// Steps 7-9. The gates decide through the same pending store the tail
// surface reads; the runtime cards, the drawers and the consent dialog are
// the web's own components, driven by the same composable state.
// ============================================================================

// ---- pending actions: the gates decide through approvals.decide ----
const pendingActions = usePendingActions({
  sessionId: computed(() => sessionId.value),
  version: computed(() => stream.pendingActionsVersion.value),
  contextUsedPercent,
})
providePendingActions(pendingActions)
// The peer directory the letters' sender labels read — the conversation's own
// cards and a subagent's ask the same two questions of the same directory.
providePeerDirectory(peerDirectory)

/** The exit-plan approval parked where the input is (Step 8's dock). */
const exitPlanPending = computed(() =>
  pendingActions.pendingApprovals.value.find((row) => pendingActions.isExitPlan(row)) ?? null)

/** The run this panel is observing right now, when any (plan 563): the turn
 *  projection reads it so a run started elsewhere still draws live. */
const activeRunId = computed(() => String(stream.contextSignals.value.activeRunId ?? '').trim())

// ---- the session's own facts: project, kind ----
const sessionInfo = ref<import('@/lib/api').ChatSessionInfo | null>(null)
watch(sessionId, (sid) => {
  sessionInfo.value = null
  if (!sid) return
  void forebrainApi.chatSession(sid).then((info) => {
    sessionInfo.value = info
  }).catch(() => undefined)
}, { immediate: true })

// ---- the project's servers that still want an answer ----
const projectServersScopeId = computed(() => {
  const sid = String(sessionId.value ?? '').trim()
  if (sid) return String(sessionInfo.value?.project?.id ?? '').trim()
  return String(target.value?.projectId ?? '').trim()
})
const projectServersMcp = ref<import('@/lib/api').ProjectServerPendingRow[]>([])
const projectServersLsp = ref<import('@/lib/api').ProjectServerPendingRow[]>([])
const projectServersOpen = ref(false)
const projectServersBusy = ref(false)
const projectServersError = ref('')
let projectServersGeneration = 0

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

async function answerProjectServers(payload: { allowed: Record<string, boolean>; alwaysAllow?: boolean }): Promise<void> {
  const projectId = projectServersScopeId.value
  if (!projectId || projectServersBusy.value) return
  projectServersBusy.value = true
  projectServersError.value = ''
  const choice = (rows: import('@/lib/api').ProjectServerPendingRow[]) =>
    rows.map((row) => ({ name: row.name, fingerprint: row.fingerprint, allow: payload.allowed[row.name] === true }))
  try {
    await forebrainApi.projectServersConsent(projectId, {
      mcp: choice(projectServersMcp.value),
      lsp: choice(projectServersLsp.value),
      alwaysAllow: payload.alwaysAllow === true,
    })
    await loadProjectServers(projectId)
    // The answer is what this session's own MCP reconcile will find, so the
    // conversation is bound again.
    stream.rebindSessionObserver()
  } catch (cause) {
    projectServersError.value = getErrorMessage(cause)
    await loadProjectServers(projectId)
  } finally {
    projectServersBusy.value = false
  }
}

function confirmProjectServers(payload: { allowed: Record<string, boolean>; alwaysAllow: boolean }): void {
  void answerProjectServers({ ...payload, alwaysAllow: payload.alwaysAllow })
}
function declineAllProjectServers(): void {
  void answerProjectServers({ allowed: {} })
}

// A conversation that opens (or a project the pill picks) re-reads what it
// would ask about; nothing pending keeps the dialog closed.
watch(projectServersScopeId, (projectId) => {
  if (projectId) void loadProjectServers(projectId)
}, { immediate: true })

// ---- MCP servers that failed to start ----
const mcpFailures = computed(() =>
  (mcpStatus.value?.servers ?? [])
    .filter((row) => row.connStatus === 'error' && (row.error ?? '').trim())
    .map((row) => ({ name: row.name, error: (row.error ?? '').trim() })),
)

// ---- the peer letters and the directory ----
const heldPeer = computed(() => heldPeers.value[0] ?? null)

async function releaseHeldPeer(held: import('@/lib/api').PeerHeldRow) {
  if (await answerPeerHeld(held.msgId, true)) settleHeldPeer(held)
}
async function denyHeldPeer(held: import('@/lib/api').PeerHeldRow) {
  if (await answerPeerHeld(held.msgId, false)) settleHeldPeer(held)
}
function settleHeldPeer(held: import('@/lib/api').PeerHeldRow) {
  // answerPeerHeld already dropped it from heldPeers; the banner reads that
  // list, so nothing else to clear here.
  void held
}

// ---- rewind ----
const rewindOpen = ref(false)
const rewindTarget = ref<ChatMessage | null>(null)
const rewindPreview = ref<import('@/lib/api').RewindPreview | null>(null)
const rewindBusy = ref(false)
const rewindError = ref('')
const rewindLine = ref<string | null>(null)

async function openRewind(msg: ChatMessage) {
  if (isStreaming.value) return
  const sid = String(sessionId.value ?? '').trim()
  if (!sid) return
  const rowId = Number(msg.rowId ?? 0)
  if (!rowId) {
    // A message sent live has no row id yet: read the transcript back and
    // find it by its ordinal among the user messages.
    const ordinal = messages.value.filter((m) => m.role === 'user').findIndex((m) => m.id === msg.id)
    await stream.loadMessages(sid)
    const users = messages.value.filter((m) => m.role === 'user')
    const match = ordinal >= 0 ? users[ordinal] : undefined
    if (!match?.rowId) return
    rewindTarget.value = match
  } else {
    rewindTarget.value = msg
  }
  rewindOpen.value = true
  rewindError.value = ''
  rewindBusy.value = true
  try {
    rewindPreview.value = await forebrainApi.rewindPreview(sid, Number(rewindTarget.value?.rowId ?? 0))
  } catch (cause) {
    rewindError.value = getErrorMessage(cause)
  } finally {
    rewindBusy.value = false
  }
}

async function restoreRewind(payload: { mode: 'both' | 'chat' | 'code'; keepPaths: string[] }) {
  const sid = String(sessionId.value ?? '').trim()
  const messageId = Number(rewindTarget.value?.rowId ?? 0)
  if (!sid || !messageId) return
  rewindBusy.value = true
  try {
    const res = await forebrainApi.rewind(sid, { messageId, mode: payload.mode, keepPaths: payload.keepPaths })
    rewindOpen.value = false
    rewindLine.value = payload.mode === 'code'
      ? t('chat.rewindDoneCode', { n: res.restored.length, text: (rewindTarget.value?.content ?? '').split('\n')[0] ?? '' })
      : t('chat.rewindDoneBoth', { n: res.restored.length })
    composerRef.value?.restoreSubmission({ text: res.anchorText, attachments: [], mentionImages: [] })
    await stream.loadMessages(sid)
  } catch (cause) {
    const detail = getErrorMessage(cause)
    rewindError.value = detail === 'savepoint_unsupported'
      ? t('chat.rewindUnsupported')
      : detail === 'session_busy'
        ? t('chat.rewindBusy')
        : detail
  } finally {
    rewindBusy.value = false
  }
}

async function undoRewind() {
  const sid = String(sessionId.value ?? '').trim()
  if (!sid) return
  try {
    await forebrainApi.rewindUndo(sid)
    rewindLine.value = null
    await stream.loadMessages(sid)
  } catch (cause) {
    error.value = getErrorMessage(cause)
  }
}

// ---- the subagent drawer ----
const drawerOpen = ref(false)
const drawerTabs = ref<string[]>([])
const drawerActive = ref('')
const seenAgentActivity = ref<Record<string, number>>({})
const agentFolds = ref<Record<string, Record<string, boolean>>>({})
const subagentTabRefs: Record<string, {
  takeAttached: () => Pick<import('@/lib/composerSubmission').ComposerSubmission, 'attachments' | 'mentionImages'>
  hasAttached: () => boolean
  restoreSubmission: (submission: import('@/lib/composerSubmission').ComposerSubmission, unsent?: File[]) => void
  addUploaded: (attachments: SubmittedAttachment[]) => void
}> = {}

function setSubagentTabRef(agentId: string, el: unknown) {
  const id = String(agentId ?? '').trim()
  if (el) subagentTabRefs[id] = el as (typeof subagentTabRefs)[string]
  else delete subagentTabRefs[id]
}
function subagentComposer(agentId: string) {
  return subagentTabRefs[String(agentId ?? '').trim()] ?? null
}

const conversationSubagents = computed(() => subagents.value)
const drawerRecords = computed(() => drawerTabs.value
  .map((id) => subagents.value.find((record) => record.agentId === id))
  .filter((record): record is NonNullable<typeof record> => Boolean(record)))
const drawerVisible = computed(() => drawerOpen.value
  && (drawerRecords.value.length > 0 || docTabs.value.length > 0)
  && !isFreshChat.value)
const shownActive = computed(() => (
  drawerRecords.value.some((record) => record.agentId === drawerActive.value)
    ? drawerActive.value
    : (drawerRecords.value[0]?.agentId ?? '')
))

function markAgentSeen(agentId: string) {
  const entry = subagents.value.find((row) => row.agentId === agentId)
  if (!entry) return
  seenAgentActivity.value = { ...seenAgentActivity.value, [agentId]: entry.updatedSeq }
}

function openSubagentTab(agentId: string) {
  const id = String(agentId ?? '').trim()
  if (!id) return
  if (!drawerTabs.value.includes(id)) drawerTabs.value = [...drawerTabs.value, id]
  drawerActive.value = id
  drawerOpen.value = true
  markAgentSeen(id)
  void loadSubagentBudget(id)
}

function selectSubagentTab(agentId: string) {
  const id = String(agentId ?? '').trim()
  if (!id) return
  drawerOpen.value = true
  drawerActive.value = id
  markAgentSeen(id)
  void loadSubagentBudget(id)
}

function closeSubagentTab(agentId: string) {
  const rest = drawerTabs.value.filter((tab) => tab !== agentId)
  const index = drawerTabs.value.indexOf(agentId)
  drawerTabs.value = rest
  if (drawerActive.value === agentId) drawerActive.value = rest[index] ?? rest[index - 1] ?? ''
}

function updateAgentFold(agentId: string, value: { id: string; open: boolean }) {
  const foldID = String(value?.id ?? '').trim()
  if (!agentId || !foldID) return
  const prior = agentFolds.value[agentId] ?? {}
  agentFolds.value = { ...agentFolds.value, [agentId]: { ...prior, [foldID]: Boolean(value.open) } }
}

const subagentNotices = ref<Record<string, { title: string; detail: string } | null>>({})

function onSubagentSubmit(agentId: string, message: { text: string }) {
  void handleSubagentSubmit(agentId, message)
}

function onSubagentFold(agentId: string, value: { id: string; open: boolean }) {
  updateAgentFold(agentId, value)
}

async function handleSubagentSubmit(agentId: string, message: { text: string }) {
  const id = String(agentId ?? '').trim()
  const text = (message.text ?? '').trim()
  const composer = subagentComposer(id)
  const attachedByComposer = composer?.hasAttached() ?? false
  if (!text && !attachedByComposer && pendingAttachUpload === null) return
  const refuse = (detail: string) => {
    subagentNotices.value = { ...subagentNotices.value, [id]: { title: t('chat.messageNotSent'), detail } }
  }
  // A shell line is the conversation's, never the subagent's.
  if (text.startsWith('!') || text.startsWith('/')) {
    refuse(t('chat.subagentViewCommand'))
    return
  }
  await waitForPendingAttachUpload()
  const attached = composer?.takeAttached() ?? { attachments: [], mentionImages: [] }
  if (!text && !attached.attachments.length && !attached.mentionImages.length) return
  subagentNotices.value = { ...subagentNotices.value, [id]: null }
  await sendToSubagent(id, { text, attachments: attached.attachments, mentionImages: attached.mentionImages })
}

function stopSubagent(agentId: string) {
  void forebrainApi.subagentCancel(agentId).catch((cause) => {
    subagentNotices.value = {
      ...subagentNotices.value,
      [agentId]: { title: t('chat.requestFailed'), detail: getErrorMessage(cause) },
    }
  })
}

async function recallIntoTab(agentId: string) {
  const submission = await recallSubagentInput(agentId)
  if (!submission) return
  subagentComposer(agentId)?.restoreSubmission(submission)
}

// ---- the session's todos: chip counts, unread, flash ----
const todosOpen = ref(false)
const todoUnread = ref<number[]>([])
const todoFlash = ref<number[]>([])
let todoFlashTimer: ReturnType<typeof setTimeout> | null = null
const TODO_UNREAD_KEY = 'forebrain.todos.unread'

const latestTodo = computed(() => {
  for (let i = messages.value.length - 1; i >= 0; i--) {
    const updates = messages.value[i]?.planUpdates
    if (updates?.length) return updates[updates.length - 1]
  }
  return null
})
const todoTotal = computed(() => latestTodo.value?.items.length ?? 0)
const todoCountText = computed(() => {
  const items = latestTodo.value?.items ?? []
  const done = items.filter((item) => ['completed', 'done'].includes(String(item.status ?? '').trim().toLowerCase())).length
  return `${done}/${items.length}`
})

function persistTodos() {
  const sid = String(sessionId.value ?? '').trim()
  if (!sid) return
  try { localStorage.setItem(`${TODO_UNREAD_KEY}.${sid}`, JSON.stringify(todoUnread.value)) } catch { /* storage refused: unread stays in memory */ }
}

watch(latestTodo, (todo) => {
  const sid = String(sessionId.value ?? '').trim()
  if (!todo || !sid) return
  let previous: PlanUpdateData['items'] = []
  try { previous = JSON.parse(localStorage.getItem(`${TODO_UNREAD_KEY}.snapshot.${sid}`) ?? '[]') as PlanUpdateData['items'] } catch { previous = [] }
  const changed = todo.items
    .map((item, index) => (!previous[index] || JSON.stringify(previous[index]) !== JSON.stringify(item) ? index : -1))
    .filter((index) => index >= 0)
  if (changed.length === 0) return
  const merged = [...new Set([...todoUnread.value, ...changed])].sort((a, b) => a - b)
  todoUnread.value = merged
  todoFlash.value = changed
  if (todoFlashTimer) clearTimeout(todoFlashTimer)
  todoFlashTimer = setTimeout(() => { todoFlash.value = [] }, 1500)
  persistTodos()
  try { localStorage.setItem(`${TODO_UNREAD_KEY}.snapshot.${sid}`, JSON.stringify(todo.items)) } catch { /* as above */ }
}, { deep: true })

watch(sessionId, (sid) => {
  const key = `${TODO_UNREAD_KEY}.${String(sid ?? '').trim()}`
  try { todoUnread.value = JSON.parse(localStorage.getItem(key) ?? '[]') as number[] } catch { todoUnread.value = [] }
})

function markTodoRead(index: number) {
  todoUnread.value = todoUnread.value.filter((unread) => unread !== index)
  persistTodos()
}
function markAllTodosRead() {
  todoUnread.value = []
  persistTodos()
}

// ---- the documents a card head opened (whole command / title / output) ----
const docTabs = ref<DocTab[]>([])
const docActive = ref('')
/** The order tabs were opened in, across subagents and documents alike. */
const drawerOrder = ref<string[]>([])

function outputSourceOf(tab: DocTab): { sessionId: string; agentId?: string; retrieveId: number } | undefined {
  const source = tab.source
  if (!source?.sessionId || !source.retrieveId) return undefined
  return source as { sessionId: string; agentId?: string; retrieveId: number }
}

/** The same content is the same tab: opening it again only brings it front. */
function openDocTab(tab: DocTab) {
  if (!docTabs.value.some((open) => open.id === tab.id)) docTabs.value = [...docTabs.value, tab]
  if (!drawerOrder.value.includes(tab.id)) drawerOrder.value = [...drawerOrder.value, tab.id]
  docActive.value = tab.id
  drawerOpen.value = true
}

function selectDocTab(id: string) {
  if (!docTabs.value.some((tab) => tab.id === id)) return
  drawerOpen.value = true
  docActive.value = id
}

function closeDocTab(id: string) {
  const rest = docTabs.value.filter((tab) => tab.id !== id)
  const index = docTabs.value.findIndex((tab) => tab.id === id)
  docTabs.value = rest
  drawerOrder.value = drawerOrder.value.filter((tab) => tab !== id)
  if (docActive.value === id) docActive.value = rest[index]?.id ?? rest[index - 1]?.id ?? ''
}

// ---- the drawers' own openers (the header's buttons) ----
function openSubagentDrawer() {
  const first = subagents.value[0]?.agentId ?? ''
  if (first) openSubagentTab(first)
  else drawerOpen.value = true
}

// ---- the workbench column ----
/** The 变更文件 tab hides for a conversation that cannot hold a savepoint:
 *  batch executions and any session whose scope rewinds the conversation
 *  alone (the same rule the web applies). An office conversation with a live
 *  project root keeps the tab, because its rewinds restore files too. */
const hideChangesTab = computed(() => {
  const type = String(sessionInfo.value?.projectType ?? '').trim().toLowerCase()
  return type === 'batch' || sessionInfo.value?.savepointSupported === false
})

/** A roster row's "view": a subagent of this conversation opens in the drawer,
 *  one from another conversation opens that conversation and then its tab. */
const pendingRosterAgent = ref('')
function viewRoster(row: AgentRosterRow) {
  if (row.kind === 'subagent' && subagents.value.some((record) => record.agentId === row.id)) {
    openSubagentTab(row.id)
    return
  }
  const target = agentRosterConversationTarget(row)
  const query = ((target ?? {}) as { query?: Record<string, string> }).query ?? {}
  const sid = String(query.session ?? '').trim()
  if (!sid) return
  const agent = String(query.agent ?? '').trim()
  if (sid === sessionId.value) {
    if (agent) openSubagentTab(agent)
    return
  }
  pendingRosterAgent.value = agent
  void switchToSession(sid)
}

// The conversation a jump landed on loads its own subagents; the tab the jump
// named opens as soon as that list carries it.
watch(subagents, (records) => {
  const agent = pendingRosterAgent.value
  if (!agent) return
  if (!records.some((record) => record.agentId === agent)) return
  pendingRosterAgent.value = ''
  openSubagentTab(agent)
})

function insertWorkspaceRef(path: string) {
  void composerRef.value?.insertWorkspacePath?.(path)
}

// The roster is read when the workbench opens, and again after a turn ends —
// the same two moments the web reads it.
watch(() => workbench.open.value, (open) => {
  if (open) void loadRoster()
})
watch(isStreaming, (streaming, wasStreaming) => {
  if (wasStreaming && !streaming && workbench.open.value) void loadRoster()
})

// ---- the plan dock's eye, and the deliverable eye ----
function openPlanDoc(plan: { path: string }) {
  transport.openPlanDoc(plan.path)
}
function openDeliverable(artifact: ArtifactView) {
  // displayPath is a display label (relative inside the project). Locate by
  // the row's absolute path or rel_path; the host resolves a relative one
  // against the session's project root and workspace folders.
  const path = artifact.path || artifact.relPath || artifact.displayPath || ''
  if (!path) return
  transport.openDeliverable(path)
}
</script>

<style scoped>
.wv-app {
  display: flex;
  flex-direction: column;
  height: 100vh;
  background: var(--forebrain-bg);
  color: var(--forebrain-text);
  font-family: var(--forebrain-ui-font);
  font-size: 13px;
}
.wv-chat {
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
}
.wv-h {
  flex: none;
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 8px 12px;
  border-bottom: 1px solid var(--forebrain-divider);
  background: var(--forebrain-bg);
}
.wv-h-title {
  font-size: 13px;
  font-weight: 600;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.wv-icon-btn {
  display: inline-grid;
  place-items: center;
  width: 24px;
  height: 24px;
  border-radius: 6px;
  border: 1px solid var(--forebrain-divider);
  background: var(--forebrain-surface);
  color: var(--forebrain-text-2);
  cursor: pointer;
}
.wv-main {
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
  overflow: hidden;
}
/* The processes page (plan 520): a header with the close button over the
   shared panel's scrolling body. */
.wv-processes-page {
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
}
.wv-processes-head {
  flex: none;
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 8px 12px;
  border-bottom: 1px solid var(--forebrain-divider);
}
.wv-processes-head b {
  font-size: 13px;
  font-weight: 600;
}
.wv-processes-body {
  flex: 1;
  min-height: 0;
  overflow: auto;
  padding: 12px;
  max-width: 1080px;
  width: 100%;
  margin: 0 auto;
}
.wv-thread-scroll {
  flex: 1;
  min-height: 0;
}
.wv-empty {
  flex: 1;
  display: grid;
  place-items: center;
  padding: 16px;
}
.wv-empty > div {
  max-width: 420px;
  text-align: center;
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 8px;
}
.wv-empty-mark {
  display: inline-grid;
  place-items: center;
  width: 32px;
  height: 32px;
  border-radius: 10px;
  background: var(--forebrain-brand-soft);
  color: var(--forebrain-brand-1);
  margin-bottom: 4px;
}
.wv-empty h3 {
  margin: 0;
  font-size: 15px;
  color: var(--forebrain-text);
}
.wv-empty p {
  margin: 0;
  font-size: 12.5px;
  line-height: 1.6;
  color: var(--forebrain-muted-text);
}
</style>
