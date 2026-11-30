<template>
  <SessionsPanel
    :active-session-id="activeSessionId"
    :project-id="projectId"
    :scope-ready="scopeReady"
    @open="open"
    @create="create"
  />
</template>

<script setup lang="ts">
// The Sessions app's root: a pick hands the session to the host, which opens
// it in the chat view; the host reports back which conversation chat has on
// screen, and that row is the marked one.
//
// The list is this window's own: a conversation belongs to a project, and this
// view sits beside a folder that already is one, so it asks the endpoint for
// that project only (owner 2026-11-30). Before the host has said which folder
// this window has, the scope is unknown and nothing is asked — a list that
// opened on every project's conversations would offer to switch into one the
// window does not have.
import { inject, ref } from 'vue'
import SessionsPanel from './components/SessionsPanel.vue'
import { TRANSPORT_KEY } from './transport'
import { forebrainApi } from '@/lib/api'
import { sameRoot } from '@/lib/projectTarget'

const injectedTransport = inject(TRANSPORT_KEY)
// sessions-main.ts is the only mount point and it always provides.
const transport: NonNullable<typeof injectedTransport> = injectedTransport
  ?? (() => { throw new Error('the sessions view needs the webview transport provided') })()

const activeSessionId = ref('')
/** The window's project, once the host's workspace frame has named its folder. */
const projectId = ref('')
const scopeReady = ref(false)

transport.onActiveSession((sessionId) => {
  activeSessionId.value = sessionId
})

/** The project a window's folder is, by root: the folder may have no project
 *  yet (a first message creates one), and then this window has no
 *  conversations of its own to list. */
async function bindScope(root: string | undefined) {
  const path = String(root ?? '').trim()
  projectId.value = ''
  if (path) {
    try {
      const projects = await forebrainApi.projectsList({ sort: 'updated', requireDir: true })
      projectId.value = projects.find((project) => sameRoot(project.root, path))?.id ?? ''
    } catch {
      projectId.value = ''
    }
  }
  scopeReady.value = true
}

transport.onWorkspace(({ root }) => {
  void bindScope(root)
})

function open(sessionId: string) {
  transport.openChatSession(sessionId)
  // The chat view reports back when it follows; showing the pick at once
  // keeps the list honest while the other view loads.
  activeSessionId.value = sessionId
}

function create() {
  // A new chat is a chat-view affair: open chat without a session and its
  // fresh-chat page takes over.
  transport.openChatSession('')
}
</script>