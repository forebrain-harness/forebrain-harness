import { computed, getCurrentScope, onScopeDispose, reactive, ref, watch, type Ref } from 'vue'
import { forebrainApi, getErrorMessage, type SideExchangeRecord, type SideQuestionOutcome } from '@/lib/api'
import { useI18n } from '@/locales'

/**
 * One conversation's side questions (/btw, plans 540 and 542): asked beside the
 * conversation and answered from its context without entering it. The engine
 * keeps the exchanges and answers the question through plan 540's routes; this
 * store is what the web page and the VS Code panel both draw their panel from,
 * so the two show the same thing.
 *
 * Nothing here becomes a turn. A `/btw` line is taken out of the composer
 * before it is sent, while the conversation is idle or mid-turn alike — a line
 * that reached the model mid-turn would be a steer, which is the one thing a
 * side question is not.
 *
 * Closing the panel while this page's own question is still being answered
 * withdraws it, the way Claude Code's panel does; a question only adopted
 * from the record keeps running.
 */
export type SideQuestionEntry = {
  /** Engine in-flight/outcome id when known; question text is not an id. */
  id?: string
  question: string
  /** The kept answer, or — on a notice — the sentence standing in for one. */
  answer: string
  /** The engine is still answering it. */
  pending: boolean
  /** A notice about the answer rather than an answer: why the request failed,
   *  that the model asked for a tool, that the question was withdrawn. */
  notice: boolean
}

/** What the panel draws: whether it is open and which entry is on screen. */
export type SideQuestionsState = {
  open: boolean
  /** The entry on screen, as an index into entries (newest first). */
  view: number
  /** One line under the content: the usage, a copy's or a clear's outcome. */
  notice: string
}

export type SideQuestions = ReturnType<typeof useSideQuestions>

/** How often the record is re-read while a question another page asked — or
 *  this one, before a reload — is still being answered: its answer lands in
 *  the engine, not in a request of this page's own. */
export const SIDE_QUESTION_POLL_MS = 1500
const SIDE_QUESTION_POLL_FAILURE_LIMIT = 5

/**
 * The side-question line of a composer submission: "/btw" then the question,
 * case-insensitively, with the question's inner spacing kept. A bare "/btw"
 * asks for the panel. Null for anything else — including "/btwfoo", which is
 * not this command (the gateway answers an unknown name its own way).
 */
export function parseSideQuestionLine(text: string): { question: string } | null {
  const line = String(text ?? '').trim()
  if (!/^\/btw(?:\s|$)/i.test(line)) return null
  return { question: line.slice(4).trim() }
}

/**
 * The conversation's side questions. sessionId is the conversation on screen:
 * when it changes the panel becomes the next conversation's, and a question
 * the last one left waiting is not withdrawn — the engine keeps answering it,
 * and its record holds the answer when that conversation is opened again.
 */
export function useSideQuestions({ sessionId, enabled = true }: { sessionId: Ref<string | null>; enabled?: boolean }) {
  const { t } = useI18n()
  const state = reactive<SideQuestionsState>({ open: false, view: 0, notice: '' })
  /** The exchanges the engine kept, oldest first, as its record last read. */
  const exchanges = ref<SideExchangeRecord[]>([])
  const activeSessionId = ref(String(sessionId.value ?? '').trim())
  /** The question on screen ahead of the kept ones: the one just asked, or one
   *  the engine did not keep. Null once its answer is kept. */
  const live = ref<SideQuestionEntry | null>(null)
  // The question this page asked and is still waiting on, with what withdraws
  // it. Null for a question another page asked, or this one before a reload:
  // that one is only seen through the record.
  let waiting: { sessionId: string; question: string; controller: AbortController } | null = null
  let poll: ReturnType<typeof setInterval> | null = null
  let pollReading = false
  let refreshEpoch = 0
  let refreshFailures = 0

  /** Everything the panel can show, newest first. */
  const entries = computed<SideQuestionEntry[]>(() => [
    ...(live.value ? [live.value] : []),
    ...[...exchanges.value].reverse().map((ex) => ({ question: ex.question, answer: ex.answer, pending: false, notice: false })),
  ])
  const current = computed<SideQuestionEntry | null>(() => entries.value[state.view] ?? null)
  const hasHistory = computed(() => exchanges.value.length > 0)

  function stopPolling() {
    if (poll) {
      clearInterval(poll)
      poll = null
    }
  }

  function syncPolling() {
    // Only an adopted question needs polling. The interval never overlaps its
    // own reads, and a permanently failing gateway does not create a request
    // every 1.5 seconds forever.
    const foreign = live.value?.pending === true && waiting === null && refreshFailures < SIDE_QUESTION_POLL_FAILURE_LIMIT
    if (foreign && !poll) {
      poll = setInterval(() => {
        if (pollReading) return
        pollReading = true
        void refresh().finally(() => { pollReading = false })
      }, SIDE_QUESTION_POLL_MS)
    }
    if (!foreign) stopPolling()
  }

  function adopt(sessionIdNow: string) {
    return sessionIdNow === activeSessionId.value
  }

  function bind(sessionIdNow: string) {
    if (sessionIdNow === activeSessionId.value) return
    // The old request is not aborted when its conversation leaves the screen;
    // its controller is forgotten so a late response cannot settle the new one.
    waiting = null
    activeSessionId.value = sessionIdNow
    live.value = null
    exchanges.value = []
    state.open = false
    state.view = 0
    state.notice = ''
    refreshEpoch++
    refreshFailures = 0
    stopPolling()
  }

  /** Re-read the record for the panel's explicit target conversation. A stale
   * result is not an error: a newer read or DELETE owns the state now. */
  async function refresh(): Promise<'ok' | 'stale' | 'error'> {
    const sid = activeSessionId.value
    if (!sid) return 'stale'
    const epoch = ++refreshEpoch
    try {
      const snap = await forebrainApi.sideQuestions(sid)
      if (!adopt(sid) || epoch !== refreshEpoch) return 'stale'
      const recovered = refreshFailures > 0
      refreshFailures = 0
      if (recovered) state.notice = ''
      exchanges.value = Array.isArray(snap?.exchanges) ? snap.exchanges : []
      const inFlight = String(snap?.inFlight?.question ?? '').trim()
      if (inFlight && waiting === null) {
        live.value = { id: String(snap.inFlight?.id ?? ''), question: inFlight, answer: '', pending: true, notice: false }
      } else if (!inFlight && live.value?.pending === true && waiting === null) {
        live.value = null
      }
      if (state.view >= entries.value.length) state.view = 0
      syncPolling()
      return 'ok'
    } catch (err) {
      if (adopt(sid) && epoch === refreshEpoch) {
        refreshFailures++
        state.notice = getErrorMessage(err)
        syncPolling()
      }
      return 'error'
    }
  }

  /** Record how the engine settled this page's own request. */
  async function settle(out: SideQuestionOutcome): Promise<void> {
    const sid = activeSessionId.value
    const question = String(out.question ?? '').trim()
    if (out.kept === true) {
      // The engine records before answering. Reloading is the only de-duping:
      // two identical exchanges are separate records, never a text collision.
      const result = await refresh()
      if (!adopt(sid)) return
      if (result === 'stale') return
      // waiting was released before this refresh, so another page's new
      // in-flight row may already have been adopted. Never clear that pending
      // entry just because this page's own answer was kept.
      const adoptedPending = result === 'ok' && live.value?.pending === true
      if (!adoptedPending) live.value = null
      if (result === 'error' && !adoptedPending) {
        // A response arrived but its confirmation read failed: keep the answer
        // visible locally rather than dropping it with the failed refresh.
        live.value = { id: out.id, question, answer: String(out.response ?? ''), pending: false, notice: false }
      }
    } else {
      live.value = {
        id: out.id,
        question,
        answer: String(out.response ?? '') || t('chat.btw.cancelled'),
        pending: false,
        // answered && !kept is a cut-off answer, still markdown and copyable;
        // failed/synthetic/cancelled/busy are notices instead.
        notice: out.status !== 'answered',
      }
    }
    state.view = 0
    state.notice = ''
    if (out.status !== 'cancelled') state.open = true
    syncPolling()
  }

  /**
   * Ask one side question, or — with none — open the panel. targetSessionId is
   * the session this submission addressed (the route may be one tick ahead of
   * useChatStream's ref); the panel binds to it without mutating that owner ref.
   */
  async function ask(question: string, targetSessionId?: string): Promise<boolean> {
    const sid = String(targetSessionId ?? sessionId.value ?? '').trim()
    if (!sid) {
      bind('')
      state.open = true
      state.notice = t('chat.btw.noSession')
      return false
    }
    bind(sid)
    state.notice = ''
    state.open = true
    if (!question) {
      // Bare /btw never clears a pending entry. It reopens it and refreshes the
      // record; usage appears only when there is really nothing to show.
      if (!live.value?.pending) live.value = null
      await refresh()
      if (!adopt(sid)) return true
      if (entries.value.length === 0) state.notice = t('chat.btw.usage')
      state.view = 0
      return true
    }
    // Client-side single-flight protects the controller as well as the engine's
    // busy reply: a second submission never replaces the first one's slot.
    if (waiting || live.value?.pending) {
      state.notice = t('chat.btw.busy')
      state.view = 0
      return true
    }
    state.view = 0
    live.value = { question, answer: '', pending: true, notice: false }
    const controller = new AbortController()
    waiting = { sessionId: sid, question, controller }
    syncPolling()
    try {
      const out = await forebrainApi.sideQuestionAsk(sid, question, controller.signal)
      if (waiting?.controller !== controller) return true
      // Release this request before the confirmation read: refresh may then
      // adopt another page's in-flight question and start polling it.
      waiting = null
      await settle(out)
      syncPolling()
    } catch (err) {
      if (waiting?.controller !== controller) return true
      waiting = null
      if (controller.signal.aborted) {
        live.value = { question, answer: t('chat.btw.cancelled'), pending: false, notice: true }
        syncPolling()
        return true
      }
      // The POST may have been accepted even when its response was lost (or a
      // host proxy timed out). Read before declaring failure: an in-flight row
      // means adopt and keep polling; a kept row means show it with the error.
      const result = await refresh()
      if (!adopt(sid)) return true
      if (result === 'stale') return true
      if (result === 'ok' && live.value?.pending) {
        state.notice = ''
        syncPolling()
        return true
      }
      if (result === 'error' && live.value?.pending) {
        live.value = { question, answer: getErrorMessage(err), pending: false, notice: true }
      }
      state.notice = getErrorMessage(err)
      syncPolling()
    }
    return true
  }

  /** Drop what the conversation kept. A question still being answered is the
   *  engine's to finish and stays on screen. */
  async function clear(): Promise<void> {
    const sid = activeSessionId.value
    if (!sid) return
    // Invalidate every GET that started before the DELETE. A late pre-clear
    // response must not resurrect the exchanges it just read.
    refreshEpoch++
    try {
      await forebrainApi.sideQuestionsClear(sid)
    } catch (err) {
      state.notice = getErrorMessage(err)
      return
    }
    if (!adopt(sid)) return
    exchanges.value = []
    await refresh()
    if (!adopt(sid)) return
    // The DELETE is authoritative even if the confirmation GET failed; any
    // concurrent writer's newer record is what the successful refresh returns.
    state.notice = t('chat.btw.cleared')
    if (state.view >= entries.value.length) state.view = 0
  }

  /** Closing the panel is taking the question back: a question this page
   *  asked and is still waiting on is withdrawn, and the engine settles it as
   *  cancelled. A question the panel only adopted — another page's, or this
   *  one's before a reload — is not this panel's to withdraw. */
  function withdraw() {
    const current = waiting
    if (!current || live.value?.pending !== true) return
    waiting = null
    current.controller.abort()
    live.value = { question: current.question, answer: t('chat.btw.cancelled'), pending: false, notice: true }
  }

  function close() {
    state.open = false
    withdraw()
  }

  /** Move by delta entries: positive is an earlier question, negative a later one. */
  function show(delta: number) {
    const n = entries.value.length
    if (n === 0) {
      state.view = 0
      return
    }
    state.view = Math.min(Math.max(state.view + delta, 0), n - 1)
    state.notice = ''
  }

  /** Put the answer on screen on the clipboard. */
  async function copy(): Promise<void> {
    const answer = current.value?.answer ?? ''
    if (!answer) return
    try {
      await navigator.clipboard.writeText(answer)
      state.notice = t('chat.btw.copied')
    } catch {
      // A clipboard the page may not write is not an error the reader can act
      // on: the text stays selectable in place.
    }
  }

  watch(sessionId, (next) => {
    if (!enabled) return
    bind(String(next ?? '').trim())
    void refresh()
  })

  if (getCurrentScope()) onScopeDispose(() => {
    refreshEpoch++
    stopPolling()
  })

  return { state, entries, current, hasHistory, ask, refresh, clear, close, withdraw, show, copy }
}
