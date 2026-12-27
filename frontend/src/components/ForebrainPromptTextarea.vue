<script setup lang="ts">
import type { HTMLAttributes } from 'vue'
import { usePromptInput } from '@repo/elements/prompt-input'
import { cn } from '@repo/shadcn-vue/lib/utils'
import { Bot, ChevronLeft, ChevronRight, ChevronUp, FileText, Folder } from 'lucide-vue-next'
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import AttachmentPreviewDialog from '@/components/chat/AttachmentPreviewDialog.vue'
import ComposerAttachmentChip from '@/components/chat/ComposerAttachmentChip.vue'
import { forebrainApi, type MentionCandidate, type SlashCommandRecord, type WorkspaceScope } from '@/lib/api'
import { acceptSlash, parseMention, parseSlash, skillChipSpans } from '@/lib/composerTokens'
import { mergeSubmissions, type ComposerSubmission, type PickedFile, type SubmittedAttachment } from '@/lib/composerSubmission'
import { useI18n } from '@/locales'

export type BotOption = {
  id: string
  label: string
  mention: string
  description: string | null
  status?: string | null
}

type MentionMenuLevel = 'root' | 'bots' | 'files'

// Root menu rows, in display order. ArrowUp/Down move between them and
// ArrowRight/Enter/Tab opens the highlighted one.
const rootMenuRows: MentionMenuLevel[] = ['bots', 'files']

const props = defineProps<{
  placeholder?: string
  class?: HTMLAttributes['class']
  bots?: BotOption[]
  botsFetchDone?: boolean
  duringRun?: boolean
  /** Enter sends or inserts a newline; undefined keeps the shared default. */
  enterBehavior?: 'send' | 'newline'
  /**
   * The idle composer's next-step ghost (plan 344): a prediction of the reader's
   * next message, drawn as the placeholder while the draft is empty and no run is
   * in flight. Tab / Right / End takes it into the draft; Enter on an empty draft
   * sends it directly. The text is the model's own output, never a locale string.
   */
  suggestion?: string | null
  /**
   * The composer's queue preview shows a message. Recalling the newest one
   * (Shift+← or Alt+↑) works whenever one is shown: a subagent's view keeps
   * its own queue while the conversation is idle, and a page reloaded mid-run
   * shows the run's queue without having started it.
   */
  queueVisible?: boolean
  sideConversation?: boolean
  /**
   * This composer belongs to a subagent's tab: its "/" menu lists the commands
   * that view may run, as the server classifies them, rather than the
   * conversation's.
   */
  subagentView?: boolean
  /** A conversation whose directory is gone cannot continue: the composer
   *  takes no input until the directory is back. */
  disabled?: boolean
  /**
   * The conversation this composer belongs to: its session, or — for a
   * conversation not started yet — the project its pill has chosen. The @
   * picker resolves its candidates and its picks against that conversation's
   * file view.
   */
  scope?: WorkspaceScope
  /**
   * When true, a newly attached file leaves the composer at once and is handed
   * to the parent to save into the project through the "save to" dialog (the
   * upload happens on confirm, not at send). Off, the composer keeps the file
   * and it uploads when the message is sent.
   */
  attachSave?: boolean
}>()

const emit = defineEmits<{
  (e: 'queue-follow-up'): void
  (e: 'edit-last-queued'): void
  (e: 'interrupt-run'): void
  // The reader typed, pasted or deleted in the composer (never a programmatic
  // restore), and Escape with no run to interrupt: both stop a continuation
  // waiting on a usage limit, as they do in the terminal.
  (e: 'typed'): void
  (e: 'escape'): void
  // The reader took the idle composer's next-step ghost into the draft (Tab /
  // Right / End). The host tells the engine, which clears the unused-offer
  // backoff at accept time, as the terminal's key press does (plan 344).
  (e: 'suggestion-accepted'): void
  // Files the user just attached (picked, dropped or pasted), handed up for
  // the "save to" dialog when attachSave is on. They are already gone from the
  // composer's own list.
  (e: 'files-picked', files: PickedFile[]): void
}>()

const { textInput, setTextInput, submitForm, addFiles, clearFiles, files, removeFile } = usePromptInput()
const { t } = useI18n()
const textareaRef = ref<HTMLTextAreaElement | null>(null)
const botsListRef = ref<HTMLDivElement | null>(null)
const isComposing = ref(false)
const mentionOpen = ref(false)
const mentionMenuLevel = ref<MentionMenuLevel>('root')
const mentionStart = ref(0)
const mentionQuery = ref('')
const highlightIndex = ref(0)
const slashOpen = ref(false)
const slashQuery = ref('')
// The "/" token's offset: an accept replaces just the token.
const slashStart = ref(0)
const slashCommands = ref<SlashCommandRecord[]>([])
const slashHighlightIndex = ref(0)
const slashLoading = ref(false)
const slashListRef = ref<HTMLDivElement | null>(null)
let slashRequestSeq = 0
const filesListRef = ref<HTMLDivElement | null>(null)
const fileCandidates = ref<MentionCandidate[]>([])
const filesLoading = ref(false)
let filesRequestSeq = 0
// Workspace-relative paths of images the picker resolved this turn. They ride
// the submission separately from the text, because an attached image is not
// named in the prompt at all.
const mentionImages = ref<string[]>([])
// Files already uploaded for a message the composer was given back — withdrawn
// before its turn began, or recalled from the queue. They are sent by id again
// rather than uploaded twice.
const uploadedAttachments = ref<SubmittedAttachment[]>([])
// Whether the files the watcher below is about to hand up came from a paste.
let pastedFromClipboard = false

// With attachSave on, a file the user just attached does not wait in the
// composer: it is handed to the parent, which opens the "save to" dialog and
// uploads it once confirmed. The composer's own list is cleared either way, so
// a send never uploads it a second time and a cancel simply leaves nothing.
watch(
  () => files.value.length,
  () => {
    if (!props.attachSave || files.value.length === 0) return
    const pending: PickedFile[] = files.value.map((attachment) => ({
      file: attachment.file as File,
      filename: attachment.filename || attachment.file?.name || '',
      mediaType: attachment.mediaType || attachment.file?.type || '',
      fromClipboard: pastedFromClipboard,
    }))
    for (const attachment of [...files.value]) removeFile(attachment.id)
    pastedFromClipboard = false
    emit('files-picked', pending)
  },
)

/**
 * Adds attachments the composer has already uploaded (the parent saved them
 * through the "save to" dialog). They ride the next submission by id, exactly
 * like one given back from the queue.
 */
function addUploaded(attachments: SubmittedAttachment[]) {
  if (!attachments.length) return
  uploadedAttachments.value = [...uploadedAttachments.value, ...attachments]
}

const modelValue = computed({
  get: () => textInput.value,
  set: (val) => setTextInput(String(val)),
})

// The ghost rides the placeholder (plan 344): it shows only while the draft is
// empty and no run is in flight, so a prediction never overlays real input and
// never appears mid-run. The moment the reader types, the draft is non-empty and
// the ordinary placeholder returns.
const effectivePlaceholder = computed(() =>
  textInput.value === '' && !props.duringRun && props.suggestion ? props.suggestion : props.placeholder,
)

/**
 * Inserts a workspace path picked outside the composer (the file tree). It
 * goes through the same accept call as the @ picker so a clicked image is
 * attached rather than named, exactly as picking it from the menu would.
 */
async function insertWorkspacePath(path: string, isDir = false) {
  const el = textareaRef.value
  if (!el) return
  const draft = el.value
  const cursor = typeof el.selectionStart === 'number' ? el.selectionStart : draft.length
  // Accept against an empty token at the caret: there is no "@" to replace.
  const runeCursor = toRuneOffset(draft, cursor)
  let res
  try {
    res = await forebrainApi.mentionAccept({
      draft,
      token_start: runeCursor,
      token_end: runeCursor,
      path,
      is_dir: isDir,
    }, props.scope)
  } catch {
    return
  }
  setTextInput(res.draft)
  if (res.imagePath && !mentionImages.value.includes(res.imagePath)) {
    mentionImages.value = [...mentionImages.value, res.imagePath]
  }
  const caret = toUtf16Offset(res.draft, res.cursor)
  await nextTick()
  el.focus()
  el.setSelectionRange(caret, caret)
}

/**
 * Returns what the composer attached besides the files being picked now — the
 * uploads it was given back and the @ picker's images — and clears them for
 * the next turn.
 */
function takeAttached(): Pick<ComposerSubmission, 'attachments' | 'mentionImages'> {
  const taken = { attachments: uploadedAttachments.value, mentionImages: mentionImages.value }
  uploadedAttachments.value = []
  mentionImages.value = []
  return taken
}

function hasAttached(): boolean {
  return uploadedAttachments.value.length > 0 || mentionImages.value.length > 0
}

/**
 * Takes a message back whole — its text, its uploads, its @ images and any
 * picked file that never uploaded — ahead of whatever the composer holds now,
 * which follows it.
 */
function restoreSubmission(returned: ComposerSubmission, unsentFiles: File[] = []) {
  const merged = mergeSubmissions(returned, {
    text: textInput.value,
    attachments: uploadedAttachments.value,
    mentionImages: mentionImages.value,
  })
  setTextInput(merged.text)
  uploadedAttachments.value = merged.attachments
  mentionImages.value = merged.mentionImages
  if (unsentFiles.length) {
    const picked = files.value.flatMap((attachment) => (attachment.file ? [attachment.file] : []))
    clearFiles()
    addFiles([...unsentFiles, ...picked])
  }
  nextTick(() => {
    const el = textareaRef.value
    if (!el) return
    el.focus()
    el.setSelectionRange(el.value.length, el.value.length)
  })
}

function removeUploadedAttachment(fileId: string) {
  uploadedAttachments.value = uploadedAttachments.value.filter((attachment) => attachment.fileId !== fileId)
}

function removeMentionImage(path: string) {
  mentionImages.value = mentionImages.value.filter((image) => image !== path)
}

function uploadedAttachmentLabel(attachment: SubmittedAttachment): string {
  return attachment.filename || t('chat.attachment')
}

function mentionImageLabel(path: string): string {
  return path.split('/').filter(Boolean).pop() ?? path
}

// A picture waiting in the composer — picked or uploaded — opens the shared
// preview from its thumbnail, never a hover card over the text.
const previewing = ref<{ name: string; url: string } | null>(null)
function openPreview(name: string, url: string | undefined) {
  if (url) previewing.value = { name, url }
}

// An upload's thumbnail is read through the app's own fetch seam (so the VS
// Code panel draws it too, the way it draws every other gateway file) and
// revoked with the chip.
const uploadedPreviews = ref<Record<string, string>>({})
const previewLoads = new Set<string>()
async function loadUploadedPreview(attachment: SubmittedAttachment) {
  const { fileId, mediaType } = attachment
  if (!fileId || !mediaType.toLowerCase().startsWith('image/')) return
  if (uploadedPreviews.value[fileId] || previewLoads.has(fileId)) return
  previewLoads.add(fileId)
  try {
    const url = await forebrainApi.filePreviewUrl(fileId)
    if (!url) return
    if (!uploadedAttachments.value.some((item) => item.fileId === fileId)) {
      URL.revokeObjectURL(url)
      return
    }
    uploadedPreviews.value = { ...uploadedPreviews.value, [fileId]: url }
  } catch {
    // No bytes: the chip keeps its plain image glyph.
  } finally {
    previewLoads.delete(fileId)
  }
}
watch(uploadedAttachments, (list) => {
  const live = new Set(list.map((attachment) => attachment.fileId))
  for (const [fileId, url] of Object.entries(uploadedPreviews.value)) {
    if (live.has(fileId)) continue
    URL.revokeObjectURL(url)
    const rest = { ...uploadedPreviews.value }
    delete rest[fileId]
    uploadedPreviews.value = rest
  }
  for (const attachment of list) void loadUploadedPreview(attachment)
}, { immediate: true })
onBeforeUnmount(() => {
  for (const url of Object.values(uploadedPreviews.value)) URL.revokeObjectURL(url)
  uploadedPreviews.value = {}
  attResize?.disconnect()
  attResize = null
  if (chipFitRaf) cancelAnimationFrame(chipFitRaf)
  chipFitRaf = 0
  chipFitResize?.disconnect()
  chipFitResize = null
})

/** One chip in the composer's attachment row, in display order. */
interface ComposerAttachmentItem {
  key: string
  name: string
  tip: string
  kind: 'image' | 'file'
  previewUrl: string
  previewLabel: string
  removeLabel: string
  preview?: () => void
  remove: () => void
}

const attachmentItems = computed<ComposerAttachmentItem[]>(() => {
  const items: ComposerAttachmentItem[] = []
  for (const file of files.value) {
    const name = file.filename || t('chat.attachment')
    items.push({
      key: `file:${file.id}`,
      name,
      tip: name,
      kind: (file.mediaType || '').startsWith('image/') ? 'image' : 'file',
      previewUrl: file.url ?? '',
      previewLabel: t('chat.attachmentPreview', { name }),
      removeLabel: t('composer.removeAttachment'),
      preview: () => openPreview(name, file.url),
      remove: () => removeFile(file.id),
    })
  }
  for (const attachment of uploadedAttachments.value) {
    const name = uploadedAttachmentLabel(attachment)
    items.push({
      key: `uploaded:${attachment.fileId}`,
      name,
      tip: name,
      kind: attachment.mediaType.toLowerCase().startsWith('image/') ? 'image' : 'file',
      previewUrl: uploadedPreviews.value[attachment.fileId] ?? '',
      previewLabel: t('chat.attachmentPreview', { name }),
      removeLabel: t('composer.removeAttachment'),
      preview: () => openPreview(name, uploadedPreviews.value[attachment.fileId]),
      remove: () => removeUploadedAttachment(attachment.fileId),
    })
  }
  for (const path of mentionImages.value) {
    const name = mentionImageLabel(path)
    items.push({
      key: `mention:${path}`,
      name,
      tip: path,
      kind: 'image',
      previewUrl: '',
      previewLabel: t('chat.attachmentPreview', { name }),
      removeLabel: t('composer.removeAttachment'),
      remove: () => removeMentionImage(path),
    })
  }
  return items
})

// A row that outgrows the composer folds into one line of chips plus a +N
// button; +N expands into wrapped rows with a 收起 button. Widths come from
// the inert probe chips rendered beside the row (identical markup classes),
// and are re-read when the row's width or its attachments change.
const attListRef = ref<HTMLUListElement | null>(null)
const attProbeRef = ref<HTMLDivElement | null>(null)
const moreProbeRef = ref<HTMLElement | null>(null)
const attachmentsExpanded = ref(false)
const foldedAttachments = ref(false)
const visibleAttachmentCount = ref(Number.POSITIVE_INFINITY)
let attResize: ResizeObserver | null = null

const shownAttachmentItems = computed(() => {
  if (!foldedAttachments.value || attachmentsExpanded.value) return attachmentItems.value
  return attachmentItems.value.slice(0, visibleAttachmentCount.value)
})
const hiddenAttachmentCount = computed(() =>
  Math.max(0, attachmentItems.value.length - visibleAttachmentCount.value),
)

function measureAttachments() {
  const items = attachmentItems.value
  const list = attListRef.value
  if (!list || !items.length) {
    foldedAttachments.value = false
    visibleAttachmentCount.value = items.length
    if (!items.length) attachmentsExpanded.value = false
    return
  }
  const probe = attProbeRef.value
  const moreProbe = moreProbeRef.value
  if (!probe || !moreProbe) return
  const chips = Array.from(probe.children).filter((el): el is HTMLElement => el.classList.contains('att-chip'))
  const widths = chips.map((el) => el.getBoundingClientRect().width)
  const style = getComputedStyle(list)
  const available = Math.max(
    0,
    list.clientWidth - (parseFloat(style.paddingLeft) || 0) - (parseFloat(style.paddingRight) || 0),
  )
  if (available <= 0) {
    foldedAttachments.value = false
    visibleAttachmentCount.value = items.length
    return
  }
  const gap = parseFloat(style.columnGap || style.gap) || 8
  const rowWidth = (count: number, moreWidth: number) => {
    let total = 0
    for (let i = 0; i < count; i++) total += widths[i] ?? 0
    if (count > 0) total += gap * (count - 1)
    if (moreWidth > 0) total += (count > 0 ? gap : 0) + moreWidth
    return total
  }
  const total = items.length
  if (rowWidth(total, 0) <= available) {
    foldedAttachments.value = false
    visibleAttachmentCount.value = total
    attachmentsExpanded.value = false
    return
  }
  let visible = 0
  for (let k = total - 1; k >= 0; k--) {
    moreProbe.textContent = `+${total - k}`
    const moreWidth = moreProbe.getBoundingClientRect().width
    if (rowWidth(k, moreWidth) <= available) {
      visible = k
      break
    }
  }
  foldedAttachments.value = true
  visibleAttachmentCount.value = visible
}

function expandAttachments() {
  attachmentsExpanded.value = true
  void nextTick(() => {
    attListRef.value?.querySelector<HTMLElement>('[data-testid="attachments-collapse"]')?.focus()
  })
}

function collapseAttachments() {
  attachmentsExpanded.value = false
  void nextTick(() => {
    attListRef.value?.querySelector<HTMLElement>('[data-testid="attachments-expand"]')?.focus()
  })
}

watch(
  () => attachmentItems.value.map((item) => `${item.key}\u0000${item.name}`).join('\u0001'),
  () => {
    void nextTick(measureAttachments)
  },
)

watch(attListRef, (el, previous) => {
  if (previous) attResize?.unobserve(previous)
  if (!el) return
  if (typeof ResizeObserver !== 'undefined') {
    attResize ??= new ResizeObserver(() => measureAttachments())
    attResize.observe(el)
  }
  void nextTick(measureAttachments)
})

const skillCatalog = ref<Map<string, string>>(new Map())
let skillCatalogLoaded = false
const cursorPos = ref(0)
const mirrorRef = ref<HTMLDivElement | null>(null)

function rememberSkillRecords(records: SlashCommandRecord[]) {
  if (!records.length) return
  const next = new Map(skillCatalog.value)
  for (const r of records) {
    if (r.category !== 'skill') continue
    const display = (r.canonicalName || r.name || '').trim()
    if (!display) continue
    next.set(display.toLowerCase(), display)
    if (r.name) next.set(r.name.toLowerCase(), display)
  }
  skillCatalog.value = next
}

function resolveSkillName(name: string): string | undefined {
  return skillCatalog.value.get(name.toLowerCase())
}

async function loadSkillCatalog() {
  if (skillCatalogLoaded) return
  try {
    const res = await forebrainApi.slashCommands('webchat', '', {
      duringRun: props.duringRun === true,
      sideConversation: props.sideConversation === true,
      subagentView: props.subagentView === true,
    })
    rememberSkillRecords(Array.isArray(res.records) ? res.records : [])
    skillCatalogLoaded = true
  } catch {
    // Composer still works without chips; retry is allowed on next mount.
  }
}

const skillChipSpansForText = computed(() => skillChipSpans(textInput.value, resolveSkillName))
const editingSlashStart = computed(() => {
  if (!slashOpen.value) return -1
  const p = parseSlash(textInput.value, cursorPos.value)
  return p ? p.start : -1
})
// Skill tokens whose pill would reach the mirror's clipped right edge (or
// cross its left edge) render as full raw "/name" text instead of a clipped
// pill; resets on text or width changes and re-measures.
const hiddenChipStarts = ref<number[]>([])
let chipFitRaf = 0
let chipFitResize: ResizeObserver | null = null

const skillSegments = computed(() => {
  const text = textInput.value
  const segments: Array<
    { kind: 'text'; text: string; start?: number } |
    { kind: 'skill'; start: number; end: number; raw: string; name: string; editing: boolean }
  > = []
  let last = 0
  for (const span of skillChipSpansForText.value) {
    if (span.start > last) segments.push({ kind: 'text', text: text.slice(last, span.start) })
    segments.push({
      kind: 'skill',
      start: span.start,
      end: span.end,
      raw: span.raw,
      name: span.name,
      editing: span.start === editingSlashStart.value || hiddenChipStarts.value.includes(span.start),
    })
    last = span.end
  }
  if (last < text.length) segments.push({ kind: 'text', text: text.slice(last) })
  return segments
})
const showSkillMirror = computed(
  () => !isComposing.value && !props.disabled && textInput.value.length > 0 && skillChipSpansForText.value.length > 0,
)

function syncMirrorScroll() {
  if (mirrorRef.value && textareaRef.value) {
    mirrorRef.value.scrollTop = textareaRef.value.scrollTop
  }
}

// Read-only fit check: pills stay pure-CSS positioned inside the mirror's
// normal inline flow, so falling back to raw text leaves layout unchanged.
function syncChipFit() {
  const mirror = mirrorRef.value
  if (!mirror || !showSkillMirror.value) return
  const mr = mirror.getBoundingClientRect()
  const mcs = getComputedStyle(mirror)
  const innerLeft = mr.left + (parseFloat(mcs.paddingLeft) || 0)
  const innerRight = mr.right - (parseFloat(mcs.paddingRight) || 0)
  // Zero inner width means no layout is available (e.g. jsdom): do not hide.
  if (innerRight - innerLeft <= 0) return

  const failing = new Set<number>()
  for (const el of mirror.querySelectorAll<HTMLElement>('.composer-skill-token[data-start]')) {
    const pill = el.querySelector<HTMLElement>('.composer-skill-chip')
    const start = Number(el.dataset.start)
    if (!pill || !Number.isFinite(start)) continue
    const cr = pill.getBoundingClientRect()
    if (cr.right > innerRight - 4 || cr.left < innerLeft - 1) failing.add(start)
  }
  const current = hiddenChipStarts.value
  if (failing.size !== current.length || current.some((start) => !failing.has(start))) {
    hiddenChipStarts.value = Array.from(failing).sort((a, b) => a - b)
  }
}

function scheduleChipFit() {
  void nextTick(() => {
    if (chipFitRaf) cancelAnimationFrame(chipFitRaf)
    chipFitRaf = requestAnimationFrame(() => {
      chipFitRaf = 0
      syncChipFit()
    })
  })
}

watch([showSkillMirror, skillChipSpansForText], () => {
  hiddenChipStarts.value = []
  scheduleChipFit()
})

watch(textareaRef, (el, previous) => {
  if (previous) chipFitResize?.unobserve(previous)
  if (!el) return
  if (typeof ResizeObserver !== 'undefined') {
    chipFitResize ??= new ResizeObserver(() => {
      hiddenChipStarts.value = []
      scheduleChipFit()
    })
    chipFitResize.observe(el)
  }
})

onMounted(() => {
  void nextTick(measureAttachments)
  void loadSkillCatalog()
  scheduleChipFit()
})

/** Put the caret in the composer, for a caller that has just moved the reader's
 *  attention there (an ask card's「和它聊聊」). */
function focus() {
  textareaRef.value?.focus()
}

defineExpose({ insertWorkspacePath, takeAttached, hasAttached, restoreSubmission, addUploaded, focus })

const filteredBots = computed(() => {
  const list = props.bots ?? []
  const q = mentionQuery.value.toLowerCase()
  const filtered = list.filter((b) => {
    if (!q) return true
    if (b.id.toLowerCase().startsWith(q)) return true
    return b.label.toLowerCase().includes(q)
  })
  return filtered.sort((a, b) => {
    const aOnline = (a.status ?? '').toUpperCase() === 'ONLINE'
    const bOnline = (b.status ?? '').toUpperCase() === 'ONLINE'
    if (aOnline === bOnline) return 0
    return aOnline ? -1 : 1
  })
})

watch(mentionQuery, (query) => {
  highlightIndex.value = 0
  if (mentionOpen.value && mentionMenuLevel.value === 'files') {
    void fetchFileCandidates(query)
  }
})

watch(mentionOpen, (open) => {
  if (!open) {
    mentionMenuLevel.value = 'root'
    highlightIndex.value = 0
  }
})

watch(slashQuery, () => {
  slashHighlightIndex.value = 0
})

// The command a draft of exactly "/name " names. While nothing follows it, its
// argument hint — the variants a skill such as /audit takes — shows dimmed
// after it, as in the terminal composer, and goes once an argument is typed.
const hintCommand = ref<SlashCommandRecord | null>(null)
const hintOverlayRef = ref<HTMLDivElement | null>(null)
let hintRequestSeq = 0

function lockedCommandName(text: string): string {
  const match = /^\/([^\s/]+) +$/.exec(text)
  return match ? match[1].toLowerCase() : ''
}

function namesCommand(cmd: SlashCommandRecord, name: string): boolean {
  return cmd.name.toLowerCase() === name || (cmd.canonicalName || '').toLowerCase() === name
}

const argumentHint = computed(() => {
  const cmd = hintCommand.value
  const name = lockedCommandName(textInput.value)
  if (!cmd || !name || !namesCommand(cmd, name)) return ''
  return (cmd.argumentHint || '').trim()
})

watch(() => textInput.value, async (text) => {
  const name = lockedCommandName(text)
  if (!name) {
    hintCommand.value = null
    return
  }
  if (hintCommand.value && namesCommand(hintCommand.value, name)) return
  const req = ++hintRequestSeq
  try {
    const res = await forebrainApi.slashCommands('webchat', name, {
      duringRun: props.duringRun === true,
      sideConversation: props.sideConversation === true,
      subagentView: props.subagentView === true,
    })
    if (req !== hintRequestSeq) return
    const records = Array.isArray(res.records) ? res.records : []
    rememberSkillRecords(records)
    hintCommand.value = records.find((record) => namesCommand(record, name)) ?? null
  } catch {
    if (req === hintRequestSeq) hintCommand.value = null
  }
})

// 草稿不只被键盘改：提交会把它清空（宿主 submitForm → clearInput 直接写 ref），
// 撤回/召回也会整段写回。两个选择器都是按草稿算出来的，这类写入必须同样重算，
// 否则 @ 菜单会留在空输入框上，什么都不显示也关不掉。
watch(
  () => textInput.value,
  () => {
    nextTick(() => syncMentionState())
  },
)

// A hint longer than the composer's width wraps; the textarea grows to show
// it whole while it is there.
watch(argumentHint, async (hint) => {
  await nextTick()
  const area = textareaRef.value
  if (!area) return
  area.style.minHeight = hint && hintOverlayRef.value ? `${hintOverlayRef.value.scrollHeight}px` : ''
})

watch([slashOpen, slashQuery, () => props.duringRun, () => props.sideConversation, () => props.subagentView], async ([open, query]) => {
  if (!open) {
    slashCommands.value = []
    slashLoading.value = false
    return
  }
  const req = ++slashRequestSeq
  slashLoading.value = true
  try {
    const res = await forebrainApi.slashCommands('webchat', String(query), {
      duringRun: props.duringRun === true,
      sideConversation: props.sideConversation === true,
      subagentView: props.subagentView === true,
    })
    if (req !== slashRequestSeq) return
    const records = Array.isArray(res.records) ? res.records : []
    rememberSkillRecords(records)
    // Pressing "/" opens the skill picker: only skills are offered, wherever
    // the "/" stands in the draft (owner, 2026-11-26). The web exposes no
    // built-in command.
    slashCommands.value = records.filter((record) => record.category === 'skill')
  } catch {
    if (req !== slashRequestSeq) return
    slashCommands.value = []
  } finally {
    if (req === slashRequestSeq) slashLoading.value = false
  }
})

function openBotsSubmenu() {
  mentionMenuLevel.value = 'bots'
  highlightIndex.value = 0
  clampBotsHighlight()
  nextTick(() => scrollHighlightedBotIntoView())
}

function openFilesSubmenu() {
  mentionMenuLevel.value = 'files'
  highlightIndex.value = 0
  void fetchFileCandidates(mentionQuery.value)
}

function openSubmenu(level: MentionMenuLevel) {
  if (level === 'files') openFilesSubmenu()
  else openBotsSubmenu()
}

function backToRootMenu() {
  mentionMenuLevel.value = 'root'
  highlightIndex.value = 0
}

/**
 * UTF-16 string indices and the engine's rune offsets diverge as soon as the
 * draft holds astral characters, so token bounds are converted at the boundary
 * rather than assumed equal.
 */
function toRuneOffset(text: string, utf16Index: number): number {
  return Array.from(text.slice(0, utf16Index)).length
}

function toUtf16Offset(text: string, runeIndex: number): number {
  return Array.from(text).slice(0, runeIndex).join('').length
}

async function fetchFileCandidates(query: string) {
  const seq = ++filesRequestSeq
  filesLoading.value = true
  try {
    const res = await forebrainApi.mentionSearch(query, props.scope)
    if (seq !== filesRequestSeq) return
    fileCandidates.value = Array.isArray(res?.records) ? res.records : []
    if (highlightIndex.value >= fileCandidates.value.length) highlightIndex.value = 0
  } catch {
    if (seq !== filesRequestSeq) return
    fileCandidates.value = []
  } finally {
    if (seq === filesRequestSeq) filesLoading.value = false
  }
}

function scrollHighlightedFileIntoView() {
  const el = filesListRef.value?.querySelector<HTMLElement>(
    `[data-file-option-index="${highlightIndex.value}"]`,
  )
  el?.scrollIntoView({ block: 'nearest' })
}

/**
 * Applies a picked file through the shared engine. Every decision — bare path
 * versus attachment, where the cursor lands, whether the picker stays open to
 * drill into a directory — comes back from the server, so this surface cannot
 * drift from the terminal composer.
 */
async function applyFileCandidate(cand: MentionCandidate) {
  const el = textareaRef.value
  if (!el) return
  const draft = el.value
  const cursor = typeof el.selectionStart === 'number' ? el.selectionStart : draft.length
  const parsed = parseMention(draft, cursor)
  if (!parsed) return
  let res
  try {
    res = await forebrainApi.mentionAccept({
      draft,
      token_start: toRuneOffset(draft, parsed.start),
      token_end: toRuneOffset(draft, cursor),
      path: cand.path,
      is_dir: cand.isDir,
    }, props.scope)
  } catch {
    return
  }
  setTextInput(res.draft)
  if (res.imagePath && !mentionImages.value.includes(res.imagePath)) {
    mentionImages.value = [...mentionImages.value, res.imagePath]
  }
  const caret = toUtf16Offset(res.draft, res.cursor)
  if (res.keepOpen) {
    // A directory only advanced the token; keep drilling from the new query.
    mentionQuery.value = ''
  } else {
    mentionOpen.value = false
  }
  await nextTick()
  el.focus()
  el.setSelectionRange(caret, caret)
  if (res.keepOpen) syncMentionState()
}

function scrollHighlightedBotIntoView() {
  const idx = highlightIndex.value
  const el = botsListRef.value?.querySelector<HTMLElement>(`[data-bot-option-index="${idx}"]`)
  el?.scrollIntoView({ block: 'nearest' })
}

function clampBotsHighlight() {
  const len = filteredBots.value.length
  if (len === 0) {
    highlightIndex.value = 0
    return
  }
  if (highlightIndex.value >= len) highlightIndex.value = len - 1
  if (highlightIndex.value < 0) highlightIndex.value = 0
}

function syncMentionState() {
  const el = textareaRef.value
  if (!el) return
  const cursor = typeof el.selectionStart === 'number' ? el.selectionStart : el.value.length
  cursorPos.value = cursor
  const slashParsed = parseSlash(el.value, cursor)
  if (slashParsed) {
    slashOpen.value = true
    slashQuery.value = slashParsed.query
    slashStart.value = slashParsed.start
    mentionOpen.value = false
    syncMirrorScroll()
    return
  }
  slashOpen.value = false
  const parsed = parseMention(el.value, cursor)
  if (!parsed) {
    mentionOpen.value = false
    syncMirrorScroll()
    return
  }
  const wasOpen = mentionOpen.value
  mentionStart.value = parsed.start
  mentionQuery.value = parsed.query
  // The menu always has a Files row, which does not depend on the bot roster,
  // so it opens even while bots are still loading or none exist.
  mentionOpen.value = true
  if (!wasOpen) {
    mentionMenuLevel.value = 'root'
    highlightIndex.value = 0
  }
  if (mentionMenuLevel.value === 'bots') clampBotsHighlight()
  syncMirrorScroll()
}

function applyMention(bot: BotOption) {
  const el = textareaRef.value
  if (!el) return
  if ((bot.status ?? '').toUpperCase() !== 'ONLINE') return
  const cursor = typeof el.selectionStart === 'number' ? el.selectionStart : el.value.length
  const t = el.value
  const parsed = parseMention(t, cursor)
  if (!parsed) return
  const before = t.slice(0, parsed.start)
  const after = t.slice(cursor)
  const insert = bot.mention.endsWith(' ') ? bot.mention : `${bot.mention} `
  setTextInput(before + insert + after)
  mentionOpen.value = false
  nextTick(() => {
    const pos = (before + insert).length
    el.focus()
    el.setSelectionRange(pos, pos)
  })
}

function scrollHighlightedSlashIntoView() {
  const el = slashListRef.value?.querySelector<HTMLElement>(
    `[data-slash-option-index="${slashHighlightIndex.value}"]`,
  )
  el?.scrollIntoView({ block: 'nearest' })
}

function applySlashCommand(cmd: SlashCommandRecord) {
  const el = textareaRef.value
  if (!el) return
  const cursor = typeof el.selectionStart === 'number' ? el.selectionStart : el.value.length
  const parsed = parseSlash(el.value, cursor)
  if (!parsed) return
  // Only what was typed of the command is replaced, at the start of the
  // message or in the middle of it: the text after the cursor is the message
  // it was typed into, and stays.
  const accepted = acceptSlash(el.value, parsed.start, cursor, cmd.canonicalName || cmd.name)
  // The chosen record already carries its hint; no lookup is needed for it.
  rememberSkillRecords([cmd])
  hintCommand.value = cmd
  setTextInput(accepted.text)
  slashOpen.value = false
  const pos = accepted.cursor
  nextTick(() => {
    el.focus()
    el.setSelectionRange(pos, pos)
  })
}

function handleKeyDown(e: KeyboardEvent) {
  if (slashOpen.value && e.key === 'Escape') {
    e.preventDefault()
    slashOpen.value = false
    return
  }

  if (slashOpen.value) {
    if (e.key === 'ArrowDown') {
      e.preventDefault()
      const len = slashCommands.value.length
      if (len > 0) slashHighlightIndex.value = (slashHighlightIndex.value + 1) % len
      nextTick(() => scrollHighlightedSlashIntoView())
      return
    }
    if (e.key === 'ArrowUp') {
      e.preventDefault()
      const len = slashCommands.value.length
      if (len > 0) slashHighlightIndex.value = (slashHighlightIndex.value - 1 + len) % len
      nextTick(() => scrollHighlightedSlashIntoView())
      return
    }
    if ((e.key === 'Enter' && !e.shiftKey) || e.key === 'Tab') {
      const cmd = slashCommands.value[slashHighlightIndex.value]
      if (cmd) {
        e.preventDefault()
        applySlashCommand(cmd)
        return
      }
    }
  }

  if (mentionOpen.value && e.key === 'Escape') {
    e.preventDefault()
    if (mentionMenuLevel.value === 'bots') {
      backToRootMenu()
    } else {
      mentionOpen.value = false
    }
    return
  }

  // 只有 → 进子菜单；↑/↓ 仍归它（它永远有 Bots/Files 两行）。
  // Enter / Tab 落穿：草稿里有 @token 时一次 Enter 就能发送；Tab 交给下面的既有分支
  // （运行中走跟发，空闲时是浏览器默认行为）。
  if (mentionOpen.value && mentionMenuLevel.value === 'root') {
    if (e.key === 'ArrowDown') {
      e.preventDefault()
      highlightIndex.value = (highlightIndex.value + 1) % rootMenuRows.length
      return
    }
    if (e.key === 'ArrowUp') {
      e.preventDefault()
      highlightIndex.value =
        (highlightIndex.value - 1 + rootMenuRows.length) % rootMenuRows.length
      return
    }
    if (e.key === 'ArrowRight') {
      e.preventDefault()
      openSubmenu(rootMenuRows[highlightIndex.value] ?? 'bots')
      return
    }
  }

  if (mentionOpen.value && mentionMenuLevel.value === 'files') {
    if (e.key === 'ArrowLeft') {
      e.preventDefault()
      backToRootMenu()
      return
    }
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      const len = fileCandidates.value.length
      if (len > 0) {
        e.stopPropagation()
        e.preventDefault()
        const delta = e.key === 'ArrowDown' ? 1 : -1
        highlightIndex.value = (highlightIndex.value + delta + len) % len
        nextTick(() => scrollHighlightedFileIntoView())
      }
      return
    }
    if (e.key === 'Tab' || (e.key === 'Enter' && !e.shiftKey)) {
      const cand = fileCandidates.value[highlightIndex.value]
      if (cand) {
        e.preventDefault()
        void applyFileCandidate(cand)
        return
      }
      // 没有可选行：不 preventDefault、不 return —— Enter 落到发送分支，
      // Tab 落到浏览器默认行为（或运行中的跟发分支）。
    }
  }

  if (mentionOpen.value && mentionMenuLevel.value === 'bots') {
    if (e.key === 'ArrowLeft') {
      e.preventDefault()
      backToRootMenu()
      return
    }
    if (e.key === 'ArrowDown') {
      const len = filteredBots.value.length
      if (len > 0) {
        e.stopPropagation()
        e.preventDefault()
        highlightIndex.value = (highlightIndex.value + 1) % len
        nextTick(() => scrollHighlightedBotIntoView())
      }
      return
    }
    if (e.key === 'ArrowUp') {
      const len = filteredBots.value.length
      if (len > 0) {
        e.stopPropagation()
        e.preventDefault()
        highlightIndex.value = (highlightIndex.value - 1 + len) % len
        nextTick(() => scrollHighlightedBotIntoView())
      }
      return
    }
    if (e.key === 'Enter' && !e.shiftKey) {
      const bot = filteredBots.value[highlightIndex.value]
      if (bot) {
        e.preventDefault()
        applyMention(bot)
        return
      }
    }
    if (e.key === 'Tab') {
      const bot = filteredBots.value[highlightIndex.value]
      if (bot) {
        e.preventDefault()
        applyMention(bot)
        return
      }
    }
  }

  if (props.duringRun && e.key === 'Escape') {
    e.preventDefault()
    emit('interrupt-run')
    return
  }

  if (e.key === 'Escape') {
    emit('escape')
    return
  }

  if ((props.duringRun || props.queueVisible) && ((e.altKey && e.key === 'ArrowUp') || (e.shiftKey && e.key === 'ArrowLeft'))) {
    e.preventDefault()
    emit('edit-last-queued')
    return
  }

  // The idle composer's next-step ghost (plan 344): with an empty draft and a
  // suggestion showing, Tab / Right / End takes it into the draft — never sends.
  // The menus above already returned when open, so this only fires on a bare idle
  // composer. The host tells the engine to clear the backoff at accept time.
  if (!props.duringRun && textInput.value === '' && props.suggestion &&
    (e.key === 'Tab' || e.key === 'ArrowRight' || e.key === 'End')) {
    e.preventDefault()
    setTextInput(props.suggestion)
    emit('suggestion-accepted')
    return
  }

  if (e.key === 'Enter') {
    if (isComposing.value) return
    // "newline" makes Enter insert a break and Shift+Enter send; the default
    // keeps the web's Enter-sends behaviour.
    const sends = props.enterBehavior === 'newline' ? e.shiftKey : !e.shiftKey
    if (!sends) return
    e.preventDefault()
    // Enter on an empty draft with a ghost showing sends the prediction directly
    // (CC's enter-on-empty): fill it first so the submit carries the offered text,
    // which the engine then reads as an acceptance. submitForm reads the ref after
    // its files await, by which time the synchronous setTextInput has landed.
    if (!props.duringRun && textInput.value === '' && props.suggestion) {
      setTextInput(props.suggestion)
    }
    submitForm()
  }

  if (props.duringRun && e.key === 'Tab') {
    e.preventDefault()
    emit('queue-follow-up')
    submitForm()
    return
  }

  if (e.key === 'Backspace' && textInput.value === '' && files.value.length > 0) {
    const lastFile = files.value[files.value.length - 1]
    if (lastFile) removeFile(lastFile.id)
  }
}

function handlePaste(e: ClipboardEvent) {
  const items = e.clipboardData?.items
  if (!items) return

  const pastedFiles: File[] = []
  for (const item of Array.from(items)) {
    if (item.kind === 'file') {
      const file = item.getAsFile()
      if (file) pastedFiles.push(file)
    }
  }

  if (pastedFiles.length > 0) {
    e.preventDefault()
    pastedFromClipboard = true
    addFiles(pastedFiles)
  }
}

function onInput() {
  emit('typed')
  syncMentionState()
}

function setComposing(v: boolean) {
  isComposing.value = v
}

function onCompositionEnd() {
  setComposing(false)
  nextTick(() => syncMentionState())
}

function onRootRowClick(e: MouseEvent) {
  const target = e.target as HTMLElement | null
  if (target?.closest?.('[data-mention-chevron]')) {
    openBotsSubmenu()
    return
  }
  openBotsSubmenu()
}
</script>

<template>
  <div class="relative min-w-0 w-full flex-1">
    <div v-if="attachmentItems.length" class="relative">
      <ul ref="attListRef" class="flex flex-wrap items-center gap-2 px-3 pt-3" data-testid="attachments-row"
        :aria-label="t('prompt.attached')">
        <li v-for="item in shownAttachmentItems" :key="item.key">
          <ComposerAttachmentChip
            :name="item.name"
            :kind="item.kind"
            :tip="item.tip"
            :preview-url="item.previewUrl"
            :preview-label="item.previewLabel"
            :remove-label="item.removeLabel"
            @preview="item.preview?.()"
            @remove="item.remove()" />
        </li>
        <li v-if="foldedAttachments && !attachmentsExpanded">
          <button
            type="button"
            class="composer-att-fold"
            data-testid="attachments-expand"
            :aria-label="t('composer.expandAttachments', { count: hiddenAttachmentCount })"
            @click="expandAttachments"
          >+{{ hiddenAttachmentCount }}</button>
        </li>
        <li v-else-if="foldedAttachments && attachmentsExpanded">
          <button
            type="button"
            class="composer-att-fold"
            data-testid="attachments-collapse"
            :aria-label="t('composer.collapseAttachments')"
            @click="collapseAttachments"
          >
            <ChevronUp aria-hidden="true" />
            <span>{{ t('composer.collapseAttachments') }}</span>
          </button>
        </li>
      </ul>
      <div ref="attProbeRef" class="att-probe pointer-events-none invisible absolute left-0 top-0 flex w-max items-center gap-2" aria-hidden="true" inert>
        <ComposerAttachmentChip v-for="item in attachmentItems" :key="`probe-${item.key}`" measure
          :name="item.name" :kind="item.kind" :tip="item.tip" :preview-url="item.previewUrl"
          :preview-label="item.previewLabel" :remove-label="item.removeLabel" />
        <span ref="moreProbeRef" class="composer-att-fold" />
      </div>
    </div>
    <div class="relative">
    <div
      v-if="showSkillMirror"
      ref="mirrorRef"
      aria-hidden="true"
      data-testid="composer-skill-mirror"
      class="composer-skill-mirror pointer-events-none absolute inset-0 overflow-hidden whitespace-pre-wrap break-words px-3 py-3 text-base md:text-sm"
    ><template v-for="(seg, i) in skillSegments" :key="`${i}-${seg.start ?? 0}`"><span v-if="seg.kind === 'text'" class="composer-skill-text">{{ seg.text }}</span><span v-else-if="seg.editing" class="composer-skill-text">{{ seg.raw }}</span><span v-else class="composer-skill-token" :data-skill="seg.name" :data-start="seg.start" data-testid="composer-skill-chip"><span class="composer-skill-raw">{{ seg.raw }}</span><span class="composer-skill-chip"><span class="composer-skill-chip-name">{{ seg.name }}</span></span></span></template></div>
    <!-- No `leading-normal` beside `text-base … md:text-sm`: in Tailwind v4 a
         leading-* utility sets `--tw-leading`, which every text-* utility reads,
         so it would beat `md:text-sm`'s 20px line-height (v3's late-emitted
         `md:text-sm` won); text-base's own 24px is the same as leading-normal. -->
    <textarea ref="textareaRef" v-model="modelValue" data-slot="input-group-control" name="message"
      :placeholder="effectivePlaceholder" :disabled="disabled" :class="cn(
        'max-h-48 min-h-11 w-full min-w-0 flex-1 resize-none overflow-y-auto rounded-none border-0 bg-transparent px-3 py-3 align-top text-base shadow-none outline-hidden! focus:outline-hidden! focus-visible:outline-hidden! focus:ring-0! focus-visible:ring-0! dark:bg-transparent md:text-sm placeholder:text-muted-foreground [field-sizing:fixed]',
        props.class,
        showSkillMirror && 'composer-mirroring',
      )
        " @keydown="handleKeyDown" @input="onInput" @keyup="syncMentionState" @click="syncMentionState"
      @scroll="syncMirrorScroll" @select="syncMentionState" @paste="handlePaste" @compositionstart="setComposing(true)"
      @compositionend="onCompositionEnd" />
    <div v-if="argumentHint" ref="hintOverlayRef" aria-hidden="true" data-testid="composer-argument-hint"
      class="pointer-events-none absolute inset-x-0 top-0 overflow-hidden whitespace-pre-wrap break-words px-3 py-3 text-base md:text-sm">
      <span class="invisible">{{ textInput.trimEnd() }}</span><span class="text-muted-foreground"> {{ argumentHint }}</span>
    </div>
    </div>
    <div
      v-if="slashOpen"
      class="forebrain-menu"
      role="menu"
      :aria-label="t('prompt.slashMenu')"
    >
      <div v-if="slashCommands.length > 0" ref="slashListRef" class="forebrain-menu-body">
        <button
          v-for="(cmd, i) in slashCommands"
          :key="cmd.name"
          type="button"
          role="menuitem"
          :data-slash-option-index="i"
          :data-highlighted="i === slashHighlightIndex || undefined"
          class="forebrain-menu-row"
          :class="{ 'forebrain-menu-row--on': i === slashHighlightIndex }"
          @mouseenter="slashHighlightIndex = i"
          @mousedown.prevent="applySlashCommand(cmd)"
        >
          <span class="forebrain-menu-name">/{{ cmd.name }}</span>
          <!-- The skill's own declaration of what it takes, where a reader
               would type it: syntax, so it is set in mono and kept quiet. -->
          <span v-if="cmd.argumentHint" class="forebrain-menu-tag">{{ cmd.argumentHint }}</span>
          <span v-if="cmd.description" class="forebrain-menu-desc">{{ cmd.description }}</span>
        </button>
      </div>
      <div v-else class="forebrain-menu-empty">
        {{ slashLoading ? t('common.loading') : t('prompt.noSlashMatches') }}
      </div>
    </div>
    <div v-if="!slashOpen && mentionOpen" class="forebrain-menu"
      role="menu" :aria-label="t('prompt.mentionMenu')">
      <template v-if="mentionMenuLevel === 'root'">
        <div class="forebrain-menu-body">
          <button type="button" role="menuitem" :aria-expanded="false"
            :data-highlighted="highlightIndex === 0 || undefined"
            class="forebrain-menu-row" :class="{ 'forebrain-menu-row--on': highlightIndex === 0 }"
            @mouseenter="highlightIndex = 0" @mousedown.prevent="onRootRowClick">
            <Bot class="forebrain-menu-icon" aria-hidden="true" />
            <span class="forebrain-menu-label">{{ t('prompt.bot') }}</span>
            <span data-mention-chevron class="forebrain-menu-chevron"
              role="presentation" @mousedown.prevent.stop="openBotsSubmenu()">
              <ChevronRight class="forebrain-menu-icon" aria-hidden="true" />
            </span>
          </button>
          <button type="button" role="menuitem" :aria-expanded="false"
            :data-highlighted="highlightIndex === 1 || undefined"
            class="forebrain-menu-row" :class="{ 'forebrain-menu-row--on': highlightIndex === 1 }"
            @mouseenter="highlightIndex = 1" @mousedown.prevent="openFilesSubmenu()">
            <FileText class="forebrain-menu-icon" aria-hidden="true" />
            <span class="forebrain-menu-label">{{ t('prompt.file') }}</span>
            <span data-mention-chevron class="forebrain-menu-chevron"
              role="presentation" @mousedown.prevent.stop="openFilesSubmenu()">
              <ChevronRight class="forebrain-menu-icon" aria-hidden="true" />
            </span>
          </button>
        </div>
      </template>

      <template v-else-if="mentionMenuLevel === 'files'">
        <div class="forebrain-menu-strip">
          <button type="button" class="forebrain-menu-row forebrain-menu-row--back"
            @mousedown.prevent="backToRootMenu()">
            <ChevronLeft class="forebrain-menu-icon" aria-hidden="true" />
            <span class="forebrain-menu-label">{{ t('common.back') }}</span>
          </button>
        </div>
        <div ref="filesListRef" class="forebrain-menu-body">
          <template v-if="fileCandidates.length > 0">
            <button v-for="(cand, i) in fileCandidates" :key="cand.path" type="button" role="menuitem"
              :data-file-option-index="i" :data-highlighted="i === highlightIndex || undefined"
              class="forebrain-menu-row" :class="{ 'forebrain-menu-row--on': i === highlightIndex }"
              @mouseenter="highlightIndex = i" @mousedown.prevent="applyFileCandidate(cand)">
              <component :is="cand.isDir ? Folder : FileText" class="forebrain-menu-icon" aria-hidden="true" />
              <span class="forebrain-menu-path">{{ cand.path }}</span>
            </button>
          </template>
          <div v-else class="forebrain-menu-empty">
            {{ filesLoading ? t('common.loading') : t('prompt.noFileMatches') }}
          </div>
        </div>
      </template>

      <template v-else>
        <div class="forebrain-menu-strip">
          <button type="button" class="forebrain-menu-row forebrain-menu-row--back"
            @mousedown.prevent="backToRootMenu()">
            <ChevronLeft class="forebrain-menu-icon" aria-hidden="true" />
            <span class="forebrain-menu-label">{{ t('common.back') }}</span>
          </button>
        </div>
        <div ref="botsListRef" class="forebrain-menu-body">
          <template v-if="filteredBots.length > 0">
            <button v-for="(bot, i) in filteredBots" :key="bot.id" type="button" role="menuitem" :disabled="(bot.status ?? '').toUpperCase() !== 'ONLINE'"
              :aria-disabled="(bot.status ?? '').toUpperCase() !== 'ONLINE' ? 'true' : undefined"
              :data-bot-option-index="i" :data-highlighted="i === highlightIndex || undefined"
              class="forebrain-menu-row" :class="{ 'forebrain-menu-row--on': i === highlightIndex }"
              @mouseenter="highlightIndex = i">
              <span class="forebrain-menu-label">{{ bot.label }}</span>
              <span v-if="bot.description" class="forebrain-menu-desc">{{ bot.description }}</span>
            </button>
          </template>
          <div v-else class="forebrain-menu-empty">
            {{ (bots?.length ?? 0) === 0 ? t('prompt.noBots') : t('prompt.noBotMatches') }}
          </div>
        </div>
      </template>
    </div>
    <AttachmentPreviewDialog v-if="previewing"
      :name="previewing.name" kind="image"
      :url="previewing.url" :inline-url="previewing.url"
      @close="previewing = null" />
  </div>
</template>

<style scoped>
.composer-att-fold {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 4px;
  box-sizing: border-box;
  height: 32px;
  padding: 0 9px;
  border: 1px solid var(--forebrain-divider);
  border-radius: 8px;
  background: transparent;
  color: var(--forebrain-text-2);
  font-family: var(--forebrain-ui-font);
  font-size: 12px;
  line-height: 1;
  white-space: nowrap;
  cursor: pointer;
  transition: border-color 120ms ease, color 120ms ease, background 120ms ease;
}
.composer-att-fold:hover {
  border-color: var(--forebrain-divider-strong);
  background: var(--forebrain-bg-alt);
  color: var(--forebrain-text);
}
.composer-att-fold:focus-visible {
  outline: 2px solid var(--forebrain-brand-1);
  outline-offset: 2px;
}
.composer-att-fold svg {
  display: block;
  width: 12px;
  height: 12px;
  flex: none;
}
.composer-att-fold span {
  display: inline-flex;
  align-items: center;
}
@media (prefers-reduced-motion: reduce) {
  .composer-att-fold { transition: none; }
}
.composer-skill-mirror { color: var(--forebrain-text, inherit); }
.composer-skill-text { white-space: pre-wrap; }
.composer-skill-token {
  position: relative;
  white-space: inherit;
}
.composer-skill-raw { visibility: hidden; }
/* Full skill name, never ellipsized or clipped (owner 2026-12-27: "技能名无论长短
   必须完整显示"). The hidden .composer-skill-raw span alone owns line layout and
   wraps with the textarea, so chip width never shifts wrapping or the caret. The
   pill sizes to its own label (width: max-content, no overflow:hidden /
   text-overflow) at the start of the token's first line; if a pill would exceed
   the mirror's inner width it falls back to full raw text via syncChipFit. */
.composer-skill-chip {
  position: absolute;
  top: 0.14em;
  left: 0;
  transform: none;
  display: flex;
  align-items: center;
  justify-content: center;
  width: max-content;
  max-width: none;
  box-sizing: border-box;
  padding: 0 0.16em;
  height: 1.3em;
  border-radius: 0.36em;
  white-space: nowrap;
  pointer-events: none;
  color: var(--forebrain-brand-1);
  background: var(--forebrain-brand-soft);
  box-shadow:
    inset 0 0 0 1px var(--forebrain-brand-border),
    inset 0 1px 0 color-mix(in srgb, white 45%, transparent);
  font-size: 0.88em;
  font-weight: 600;
  letter-spacing: 0;
  line-height: 1;
  vertical-align: baseline;
  text-align: center;
}
.composer-skill-chip-name {
  display: inline-block;
  white-space: nowrap;
  font-size: 1em;
  line-height: 1;
}
.composer-mirroring {
  color: transparent !important;
  caret-color: var(--forebrain-text, CanvasText);
}
.composer-mirroring::selection {
  background: color-mix(in srgb, var(--forebrain-brand-1) 18%, transparent);
}
</style>
