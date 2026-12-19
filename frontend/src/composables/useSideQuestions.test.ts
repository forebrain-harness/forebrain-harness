import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { nextTick, ref } from 'vue'

import { setLocale } from '@/locales'
import { forebrainApi, type SideExchangeRecord, type SideQuestionOutcome } from '@/lib/api'
import { parseSideQuestionLine, SIDE_QUESTION_POLL_MS, useSideQuestions } from './useSideQuestions'

const answered = (question: string, response: string, extra: Partial<SideQuestionOutcome> = {}): SideQuestionOutcome =>
  ({ id: 'o-1', status: 'answered', question, response, kept: true, ...extra })

describe('parseSideQuestionLine', () => {
  it('takes "/btw" and the question after it, keeping the question\'s spacing', () => {
    expect(parseSideQuestionLine('/btw why this approach?')).toEqual({ question: 'why this approach?' })
    expect(parseSideQuestionLine('  /BTW  why  this?  ')).toEqual({ question: 'why  this?' })
    expect(parseSideQuestionLine('/btw')).toEqual({ question: '' })
    expect(parseSideQuestionLine('/btw   ')).toEqual({ question: '' })
  })

  it('is not this command for anything else', () => {
    expect(parseSideQuestionLine('/btwfoo')).toBeNull()
    expect(parseSideQuestionLine('/btw-tool why')).toBeNull()
    expect(parseSideQuestionLine('and /btw why')).toBeNull()
    expect(parseSideQuestionLine('why')).toBeNull()
    expect(parseSideQuestionLine('')).toBeNull()
  })
})

describe('useSideQuestions', () => {
  const sessionId = ref<string | null>('s-1')

  beforeEach(() => {
    setLocale('en')
    sessionId.value = 's-1'
  })
  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('asks beside the conversation: the panel opens at once, the answer replaces the spinner', async () => {
    vi.spyOn(forebrainApi, 'sideQuestions').mockResolvedValue({ exchanges: [{ question: 'why this approach?', answer: 'a side answer' }] })
    const ask = vi.spyOn(forebrainApi, 'sideQuestionAsk')
    const store = useSideQuestions({ sessionId })
    expect(store.state.open).toBe(false)

    let release!: (out: SideQuestionOutcome) => void
    ask.mockReturnValueOnce(new Promise((resolve) => { release = resolve }))
    const asking = store.ask('why this approach?')
    expect(store.state.open).toBe(true)
    expect(store.current.value).toMatchObject({ question: 'why this approach?', answer: '', pending: true })

    release(answered('why this approach?', 'a side answer'))
    await asking
    expect(ask).toHaveBeenCalledWith('s-1', 'why this approach?', expect.any(AbortSignal))
    expect(store.current.value).toMatchObject({ question: 'why this approach?', answer: 'a side answer', pending: false, notice: false })
    expect(store.hasHistory.value).toBe(true)
  })

  it('keeps only answers', async () => {
    vi.spyOn(forebrainApi, 'sideQuestions').mockResolvedValue({ exchanges: [{ question: 'first?', answer: 'an answer' }] })
    vi.spyOn(forebrainApi, 'sideQuestionAsk')
      .mockResolvedValueOnce(answered('first?', 'an answer'))
      .mockResolvedValueOnce({ id: 'o-2', status: 'failed', question: 'second?', response: '(API error: provider down)', kept: false })
      .mockResolvedValueOnce({ id: 'o-3', status: 'cancelled', question: 'third?', response: '', kept: false })
      .mockResolvedValueOnce({ id: 'o-4', status: 'busy', question: 'fourth?', response: 'A side question is already being answered.', kept: false })
    const store = useSideQuestions({ sessionId })

    await store.ask('first?')
    expect(store.entries.value).toHaveLength(1)
    // A failed question is shown with its sentence and not kept.
    await store.ask('second?')
    expect(store.current.value).toMatchObject({ question: 'second?', answer: '(API error: provider down)', notice: true })
    expect(store.hasHistory.value).toBe(true)
    expect(store.entries.value).toHaveLength(2)
    // A withdrawn one says so.
    await store.ask('third?')
    expect(store.current.value).toMatchObject({ question: 'third?', answer: 'The side question was cancelled.', notice: true })
    // The engine's refusal of a second question in flight is a notice too.
    await store.ask('fourth?')
    expect(store.current.value).toMatchObject({ question: 'fourth?', answer: 'A side question is already being answered.', notice: true })
    expect(store.entries.value).toHaveLength(2)
  })

  it('moves between the questions and never out of them', async () => {
    const exchanges: SideExchangeRecord[] = [
      { question: 'first?', answer: 'one' },
      { question: 'second?', answer: 'two' },
    ]
    vi.spyOn(forebrainApi, 'sideQuestions').mockResolvedValue({ exchanges })
    const store = useSideQuestions({ sessionId })
    await store.refresh()
    // Newest first.
    expect(store.entries.value.map((entry) => entry.question)).toEqual(['second?', 'first?'])
    expect(store.current.value?.question).toBe('second?')
    store.show(1)
    expect(store.state.view).toBe(1)
    expect(store.current.value?.question).toBe('first?')
    store.show(1)
    expect(store.state.view).toBe(1)
    store.show(-1)
    store.show(-1)
    expect(store.state.view).toBe(0)
  })

  it('adopts a question left to finish on its own, and re-reads the record until it lands', async () => {
    vi.useFakeTimers()
    try {
      const snap = { exchanges: [] as SideExchangeRecord[], inFlight: { id: 'f-1', question: 'the slow one' } as { id: string; question: string } | undefined }
      vi.spyOn(forebrainApi, 'sideQuestions').mockImplementation(async () => ({ exchanges: [...snap.exchanges], inFlight: snap.inFlight ? { ...snap.inFlight } : undefined }))
      const store = useSideQuestions({ sessionId })
      await store.refresh()
      expect(store.current.value).toMatchObject({ question: 'the slow one', pending: true })

      // The engine settles it between two reads: the record now holds it and
      // no longer lists it in flight.
      snap.exchanges = [{ question: 'the slow one', answer: 'finally' }]
      snap.inFlight = undefined
      await vi.advanceTimersByTimeAsync(SIDE_QUESTION_POLL_MS + 1)
      expect(store.current.value).toMatchObject({ question: 'the slow one', answer: 'finally', pending: false })

      // Once nothing is in flight the record is not read again.
      const reads = vi.mocked(forebrainApi.sideQuestions).mock.calls.length
      await vi.advanceTimersByTimeAsync(SIDE_QUESTION_POLL_MS * 3)
      expect(forebrainApi.sideQuestions).toHaveBeenCalledTimes(reads)
    } finally {
      vi.useRealTimers()
    }
  })

  it('reopens the last question on a bare /btw, and says the usage with nothing to show', async () => {
    const list = vi.spyOn(forebrainApi, 'sideQuestions').mockResolvedValue({ exchanges: [] })
    const ask = vi.spyOn(forebrainApi, 'sideQuestionAsk')
    const store = useSideQuestions({ sessionId })
    await store.ask('')
    expect(store.state.open).toBe(true)
    expect(store.state.notice).toBe('Usage: /btw <your question>')
    expect(store.current.value).toBeNull()
    expect(ask).not.toHaveBeenCalled()

    list.mockResolvedValue({ exchanges: [{ question: 'earlier?', answer: 'kept' }] })
    await store.ask('')
    expect(store.current.value).toMatchObject({ question: 'earlier?', answer: 'kept' })
    expect(store.state.notice).toBe('')
    expect(ask).not.toHaveBeenCalled()
  })

  it('drops the kept questions through the engine and leaves a question in flight alone', async () => {
    let records = [{ question: 'a?', answer: 'one' }, { question: 'b?', answer: 'two' }]
    vi.spyOn(forebrainApi, 'sideQuestions').mockImplementation(async () => ({ exchanges: records }))
    const clear = vi.spyOn(forebrainApi, 'sideQuestionsClear').mockImplementation(async () => {
      records = []
      return { ok: true }
    })
    const store = useSideQuestions({ sessionId })
    await store.refresh()
    expect(store.hasHistory.value).toBe(true)
    await store.clear()
    expect(clear).toHaveBeenCalledWith('s-1')
    expect(store.hasHistory.value).toBe(false)
    expect(store.state.notice).toBe('Side questions cleared')
    await store.clear()
    expect(store.state.notice).toBe('Side questions cleared')
  })

  it('shows why a request the engine did not accept failed', async () => {
    vi.spyOn(forebrainApi, 'sideQuestions').mockResolvedValue({ exchanges: [] })
    vi.spyOn(forebrainApi, 'sideQuestionAsk').mockRejectedValue(new Error('gateway down'))
    const store = useSideQuestions({ sessionId })
    await store.ask('why?')
    expect(store.state.notice).toBe('gateway down')
    expect(store.current.value).toBeNull()
    expect(store.hasHistory.value).toBe(false)
  })

  it('becomes the next conversation\'s when the conversation on screen changes', async () => {
    const list = vi.spyOn(forebrainApi, 'sideQuestions').mockResolvedValue({ exchanges: [] })
    const ask = vi.spyOn(forebrainApi, 'sideQuestionAsk')
    const store = useSideQuestions({ sessionId })
    await store.refresh()
    let release!: (out: SideQuestionOutcome) => void
    ask.mockReturnValueOnce(new Promise((resolve) => { release = resolve }))
    const asking = store.ask('asked in the first?')
    sessionId.value = 's-2'
    await nextTick()
    // The panel of the conversation that left is gone; the question is not
    // withdrawn, and its answer is not drawn over the next conversation.
    expect(store.state.open).toBe(false)
    expect(store.entries.value).toHaveLength(0)
    release(answered('asked in the first?', 'late answer'))
    await asking
    expect(store.state.open).toBe(false)
    expect(store.entries.value).toHaveLength(0)
    expect(list).toHaveBeenLastCalledWith('s-2')
  })

  it('takes the question back when the panel closes while it is still being answered', async () => {
    vi.spyOn(forebrainApi, 'sideQuestions').mockResolvedValue({ exchanges: [] })
    const signals: AbortSignal[] = []
    // The request honours its signal the way axios does.
    vi.spyOn(forebrainApi, 'sideQuestionAsk').mockImplementation((_sid, _question, signal) => {
      signals.push(signal as AbortSignal)
      return new Promise((_, reject) => {
        signal?.addEventListener('abort', () => reject(new DOMException('Aborted', 'AbortError')))
      })
    })
    const store = useSideQuestions({ sessionId })
    const asking = store.ask('why this approach?')
    expect(store.state.open).toBe(true)
    store.close()
    expect(store.state.open).toBe(false)
    expect(signals[0]?.aborted, 'the request is withdrawn').toBe(true)
    await asking
    expect(store.current.value).toMatchObject({ question: 'why this approach?', answer: 'The side question was cancelled.', notice: true })
    expect(store.hasHistory.value).toBe(false)
    expect(store.state.open, 'a withdrawn question reopens nothing').toBe(false)

    // An adopted question — another page's — is not this panel's to withdraw.
    const list = vi.spyOn(forebrainApi, 'sideQuestions')
    list.mockResolvedValue({ exchanges: [], inFlight: { id: 'f-1', question: 'asked elsewhere?' } })
    await store.refresh()
    expect(store.current.value).toMatchObject({ question: 'asked elsewhere?', pending: true })
    store.close()
    expect(store.current.value).toMatchObject({ question: 'asked elsewhere?', pending: true })
  })

  it('asks nothing with no conversation open', async () => {
    const ask = vi.spyOn(forebrainApi, 'sideQuestionAsk')
    sessionId.value = null
    const store = useSideQuestions({ sessionId })
    expect(await store.ask('why?')).toBe(false)
    expect(ask).not.toHaveBeenCalled()
  })

  it('puts the answer on the clipboard when the page allows it', async () => {
    vi.spyOn(forebrainApi, 'sideQuestions').mockResolvedValue({ exchanges: [{ question: 'why?', answer: 'the answer' }] })
    const store = useSideQuestions({ sessionId })
    await store.refresh()
    const writeText = vi.fn().mockResolvedValue(undefined)
    const had = Object.prototype.hasOwnProperty.call(navigator, 'clipboard')
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText } })
    try {
      await store.copy()
    } finally {
      if (!had) delete (navigator as { clipboard?: unknown }).clipboard
    }
    expect(writeText).toHaveBeenCalledWith('the answer')
    expect(store.state.notice).toBe('Copied to clipboard')
  })

  it('does not replace the first pending request or its controller', async () => {
    vi.spyOn(forebrainApi, 'sideQuestions').mockResolvedValue({ exchanges: [{ question: 'same?', answer: 'first answer' }] })
    let release!: (out: SideQuestionOutcome) => void
    const ask = vi.spyOn(forebrainApi, 'sideQuestionAsk').mockReturnValueOnce(new Promise((resolve) => { release = resolve }))
    const store = useSideQuestions({ sessionId })
    const first = store.ask('same?')
    await store.ask('second?')
    expect(ask).toHaveBeenCalledTimes(1)
    expect(store.current.value).toMatchObject({ question: 'same?', pending: true })
    expect(store.state.notice).toBe('A side question is already being answered.')
    await store.ask('')
    expect(store.current.value).toMatchObject({ question: 'same?', pending: true })
    release(answered('same?', 'first answer'))
    await first
    expect(store.current.value).toMatchObject({ question: 'same?', answer: 'first answer', pending: false })
  })

  it('asks and displays on the submission\'s explicit session, even when the owner ref lags', async () => {
    vi.spyOn(forebrainApi, 'sideQuestions').mockResolvedValue({ exchanges: [{ question: 'why?', answer: 'new session answer' }] })
    const ask = vi.spyOn(forebrainApi, 'sideQuestionAsk').mockResolvedValue(answered('why?', 'new session answer'))
    const store = useSideQuestions({ sessionId })
    await store.ask('why?', 's-new')
    expect(ask).toHaveBeenCalledWith('s-new', 'why?', expect.any(AbortSignal))
    expect(store.current.value).toMatchObject({ question: 'why?', answer: 'new session answer' })
    expect(sessionId.value).toBe('s-1')
    sessionId.value = 's-new'
    await nextTick()
    expect(store.current.value).toMatchObject({ question: 'why?', answer: 'new session answer' })
  })

  it('adopts a request whose POST response was lost, then shows the answer', async () => {
    let snap: { exchanges: SideExchangeRecord[]; inFlight?: { id: string; question: string } } = {
      exchanges: [], inFlight: { id: 'engine-1', question: 'slow?' },
    }
    vi.spyOn(forebrainApi, 'sideQuestions').mockImplementation(async () => snap)
    vi.spyOn(forebrainApi, 'sideQuestionAsk').mockRejectedValue(new Error('response lost'))
    const store = useSideQuestions({ sessionId })
    await store.ask('slow?')
    expect(store.current.value).toMatchObject({ id: 'engine-1', question: 'slow?', pending: true })
    snap = { exchanges: [{ question: 'slow?', answer: 'landed' }] }
    await store.refresh()
    expect(store.current.value).toMatchObject({ question: 'slow?', answer: 'landed', pending: false })
  })

  it('keeps two identical exchanges as two entries', async () => {
    const same = { question: 'why?', answer: 'because' }
    let records = [same]
    vi.spyOn(forebrainApi, 'sideQuestions').mockImplementation(async () => ({ exchanges: records }))
    vi.spyOn(forebrainApi, 'sideQuestionAsk').mockImplementation(async () => {
      records = [same, same]
      return answered('why?', 'because')
    })
    const store = useSideQuestions({ sessionId })
    await store.refresh()
    await store.ask('why?')
    expect(store.entries.value.map((entry) => entry.question)).toEqual(['why?', 'why?'])
    expect(store.entries.value).toHaveLength(2)
  })

  it('treats a cut-off answer as answer text rather than a notice', async () => {
    vi.spyOn(forebrainApi, 'sideQuestions').mockResolvedValue({ exchanges: [] })
    vi.spyOn(forebrainApi, 'sideQuestionAsk').mockResolvedValue({ id: 'cut', status: 'answered', question: 'long?', response: 'cut **short**', kept: false })
    const store = useSideQuestions({ sessionId })
    await store.ask('long?')
    expect(store.current.value).toMatchObject({ answer: 'cut **short**', notice: false, pending: false })
  })

  it('does not turn /btw into a turn when no conversation exists', async () => {
    const ask = vi.spyOn(forebrainApi, 'sideQuestionAsk')
    sessionId.value = null
    const store = useSideQuestions({ sessionId })
    expect(await store.ask('why?')).toBe(false)
    expect(store.state.notice).toBe('Open a conversation before asking a side question.')
    expect(ask).not.toHaveBeenCalled()
  })

  it('adopts another page\'s in-flight question that appears during the confirmation read', async () => {
    vi.spyOn(forebrainApi, 'sideQuestions').mockResolvedValue({
      exchanges: [{ question: 'own?', answer: 'own answer' }],
      inFlight: { id: 'other', question: 'other page?' },
    })
    const ask = vi.spyOn(forebrainApi, 'sideQuestionAsk').mockResolvedValue(answered('own?', 'own answer'))
    const store = useSideQuestions({ sessionId })
    await store.ask('own?')
    expect(store.current.value).toMatchObject({ id: 'other', question: 'other page?', pending: true })
    await store.ask('third?')
    expect(ask).toHaveBeenCalledTimes(1)
    expect(store.state.notice).toBe('A side question is already being answered.')
  })

  it('does not resurrect cleared history when a pre-DELETE GET lands late', async () => {
    let finishOld!: (snap: { exchanges: SideExchangeRecord[] }) => void
    vi.spyOn(forebrainApi, 'sideQuestions')
      .mockImplementationOnce(() => new Promise((resolve) => { finishOld = resolve }))
      .mockResolvedValue({ exchanges: [] })
    vi.spyOn(forebrainApi, 'sideQuestionsClear').mockResolvedValue({ ok: true })
    const store = useSideQuestions({ sessionId })
    const oldRead = store.refresh()
    await store.clear()
    finishOld({ exchanges: [{ question: 'old?', answer: 'stale' }] })
    await oldRead
    expect(store.hasHistory.value).toBe(false)
    expect(store.current.value).toBeNull()
  })

  it('does not duplicate a kept answer when a newer bare /btw read wins', async () => {
    let finishFirst!: (snap: { exchanges: SideExchangeRecord[] }) => void
    let startFirstRead!: () => void
    const firstReadStarted = new Promise<void>((resolve) => { startFirstRead = resolve })
    vi.spyOn(forebrainApi, 'sideQuestions')
      .mockImplementationOnce(() => new Promise((resolve) => {
        finishFirst = resolve
        startFirstRead()
      }))
      .mockResolvedValueOnce({ exchanges: [{ question: 'own?', answer: 'own answer' }] })
    vi.spyOn(forebrainApi, 'sideQuestionAsk').mockResolvedValue(answered('own?', 'own answer'))
    const store = useSideQuestions({ sessionId })
    const asking = store.ask('own?')
    // Let the answered POST enter settle() and own the first controlled read.
    // The later bare /btw then owns the newer read that wins refreshEpoch.
    await firstReadStarted
    await store.ask('')
    finishFirst({ exchanges: [{ question: 'own?', answer: 'own answer' }] })
    await asking
    expect(store.entries.value).toHaveLength(1)
    expect(store.current.value).toMatchObject({ question: 'own?', answer: 'own answer' })
  })

  it('does not restore a kept answer after a DELETE invalidates its confirmation read', async () => {
    let finishFirst!: (snap: { exchanges: SideExchangeRecord[] }) => void
    vi.spyOn(forebrainApi, 'sideQuestions')
      .mockImplementationOnce(() => new Promise((resolve) => { finishFirst = resolve }))
      .mockResolvedValueOnce({ exchanges: [] })
    vi.spyOn(forebrainApi, 'sideQuestionsClear').mockResolvedValue({ ok: true })
    vi.spyOn(forebrainApi, 'sideQuestionAsk').mockResolvedValue(answered('own?', 'own answer'))
    const store = useSideQuestions({ sessionId })
    const asking = store.ask('own?')
    await store.clear()
    finishFirst({ exchanges: [{ question: 'own?', answer: 'own answer' }] })
    await asking
    expect(store.hasHistory.value).toBe(false)
    expect(store.current.value).toBeNull()
  })

  it('stops polling after repeated record failures', async () => {
    vi.useFakeTimers()
    try {
      const list = vi.spyOn(forebrainApi, 'sideQuestions')
        .mockResolvedValueOnce({ exchanges: [], inFlight: { id: 'f-1', question: 'slow?' } })
        .mockRejectedValue(new Error('gateway down'))
      const store = useSideQuestions({ sessionId })
      await store.refresh()
      await vi.advanceTimersByTimeAsync(SIDE_QUESTION_POLL_MS * 8)
      expect(list).toHaveBeenCalledTimes(1 + 5)
      expect(store.state.notice).toBe('gateway down')
    } finally {
      vi.useRealTimers()
    }
  })
})
