/**
 * Deliverables (plan 146/153): what an office or batch conversation handed
 * back, and how a surface draws it.
 *
 * Three places carry the same rows — the `present_files` card's structured
 * output, the run-end frames' `artifacts`, and the conversation's artifact
 * list — so every one of them is read into one shape here. Nothing is
 * guessed: `kind`, `preview` and `size` are the engine's own
 * (pkg/tool/artifacts.go's classification), and a file the model never
 * presented does not become a row.
 */
import type { Component } from 'vue'
import type { I18nKey } from '@/locales'
import {
  BookOpenText,
  BookText,
  Code,
  File,
  FileArchive,
  FileAudio,
  FileCode2,
  FileImage,
  FileJson2,
  FileSpreadsheet,
  FileText,
  FileType2,
  FileVideo,
  Film,
  Image,
  Music,
  Palette,
  Presentation,
  Ruler,
  Table,
} from 'lucide-vue-next'

/** The engine's class of a delivered file (pkg/tool/artifacts.go). */
export type ArtifactKind =
  | 'document'
  | 'spreadsheet'
  | 'presentation'
  | 'pdf'
  | 'image'
  | 'video'
  | 'audio'
  | 'html'
  | 'markdown'
  | 'text'
  | 'archive'
  | 'design'
  | 'cad'
  | 'other'

/**
 * How a surface may show a file in place — the engine's `preview` value.
 * `''` means download only: nothing here renders it.
 */
export type ArtifactPreviewKind =
  | ''
  | 'image'
  | 'video'
  | 'audio'
  | 'pdf'
  | 'html'
  | 'markdown'
  | 'text'
  | 'docx'
  | 'sheet'
  | 'office_pdf'
  | 'archive'

/**
 * Who put a file in the conversation (pkg/state/artifact_store.go's origins):
 * the model's own `present_files`, a batch task's output folder collected
 * because the task presented nothing, or an office plan kept as the
 * deliverable. `''` is a row that did not say — the card's own structured rows
 * predate the field.
 */
export type ArtifactOrigin = 'model' | 'fallback' | 'plan' | ''

/** One row of the delivery group (and of the card that named the files). */
export interface ArtifactView {
  /** The conversation the file belongs to; every URL below hangs off it. */
  sessionId: string
  id: string
  /** The run that delivered it, when the row says — what ties a file to the
   *  turn whose delivery group draws it. */
  runId?: string
  /** Where the file came from. What names a delivery group is asked of this,
   *  so a reloaded turn answers it from the artifact list alone. */
  origin: ArtifactOrigin
  /** The file's own name — what a row and a drawer tab are titled by. */
  name: string
  /** The model's short title when it gave one, else the name. */
  title: string
  kind: ArtifactKind
  preview: ArtifactPreviewKind
  size: number
  /** The bytes are gone from disk (the row outlives them). */
  missing: boolean
  /** The bytes are no longer the ones that were presented. */
  changed: boolean
  /** `…/content?disposition=attachment`, or '' when there is no session. */
  downloadUrl: string
  /** `…/content?disposition=inline`: what an in-place preview reads. */
  contentUrl: string
  /** `…/preview.pdf`, for an office document LibreOffice converted. */
  previewUrl?: string
  /** `…/entries`, for an archive's directory list. */
  entriesUrl?: string
  /** The row's own absolute path, when a source carried it (a REST row, a
   *  kept plan's envelope). Audit fact, read by displayPathOf. */
  path?: string
  /** The same file relative to the project directory, when a source carried
   *  it. The structured rows' `rel_path`. */
  relPath?: string
  /** The label the delivery row draws (owner 2026-11-19): the path the file
   *  is located by, computed once per delivery by displayPathOf. */
  displayPath?: string
  /** The turn's own net change to this file, when the turn counted it: the
   *  pair a delivered row ends in. */
  added?: number
  deleted?: number
}

/** A kind's label key and glyph. The keys live in the locale tables. */
const KIND_TABLE: Record<ArtifactKind, { labelKey: I18nKey; icon: Component }> = {
  document: { labelKey: 'chat.artifactKindDocument', icon: FileText },
  spreadsheet: { labelKey: 'chat.artifactKindSpreadsheet', icon: Table },
  presentation: { labelKey: 'chat.artifactKindPresentation', icon: Presentation },
  pdf: { labelKey: 'chat.artifactKindPdf', icon: FileText },
  image: { labelKey: 'chat.artifactKindImage', icon: Image },
  video: { labelKey: 'chat.artifactKindVideo', icon: Film },
  audio: { labelKey: 'chat.artifactKindAudio', icon: Music },
  html: { labelKey: 'chat.artifactKindHtml', icon: Code },
  markdown: { labelKey: 'chat.artifactKindMarkdown', icon: FileText },
  text: { labelKey: 'chat.artifactKindText', icon: FileText },
  archive: { labelKey: 'chat.artifactKindArchive', icon: FileArchive },
  design: { labelKey: 'chat.artifactKindDesign', icon: Palette },
  cad: { labelKey: 'chat.artifactKindCad', icon: Ruler },
  other: { labelKey: 'chat.artifactKindOther', icon: File },
}

/** A kind the engine sent, narrowed to the table above. */
export function artifactKind(kind: unknown): ArtifactKind {
  const key = String(kind ?? '').trim().toLowerCase()
  return key in KIND_TABLE ? (key as ArtifactKind) : 'other'
}

/** A known filename suffix refines the engine's broad kind (owner 2026-12-22).
 * Code, Office documents, PDFs and media must not all collapse to FileText. */
const EXTENSION_ICONS = new Map<string, Component>()
for (const [icon, extensions] of [
  [FileCode2, 'ts tsx mts cts js jsx mjs cjs vue svelte go rs py java c h cc cpp hpp cs sh bash zsh fish sql yaml yml toml xml css scss less rb php swift kt kts dart lua r scala clj ex exs'],
  [FileJson2, 'json jsonl geojson map'],
  [BookOpenText, 'md markdown mdx'],
  [FileText, 'txt log text'],
  [FileType2, 'doc docx odt rtf'],
  [BookText, 'pdf'],
  [FileSpreadsheet, 'xls xlsx csv tsv ods numbers'],
  [Presentation, 'ppt pptx odp key'],
  [FileImage, 'png jpg jpeg gif webp svg bmp tif tiff avif heic ico'],
  [FileVideo, 'mp4 mov mkv avi webm m4v mpg mpeg'],
  [FileAudio, 'mp3 wav ogg oga m4a aac flac opus'],
  [FileArchive, 'zip tar gz tgz bz2 xz 7z rar'],
  [Code, 'html htm xhtml'],
] as const) {
  for (const extension of extensions.split(' ')) EXTENSION_ICONS.set(extension, icon)
}

/** The locale key naming a kind (文档 / 表格 / …). */
export function artifactKindLabelKey(kind: unknown): I18nKey {
  return KIND_TABLE[artifactKind(kind)].labelKey as I18nKey
}

/** The glyph a row, a drawer tab and the delivery head draw. A known suffix
 *  wins over a conflicting broad kind; an unknown or missing suffix keeps the
 *  kind's glyph. Dotfiles such as .env have no suffix for this purpose. */
export function artifactKindIcon(kind: unknown, name?: unknown): Component {
  const file = String(name ?? '').trim().split(/[\\/]/).pop() ?? ''
  const cut = file.lastIndexOf('.')
  if (cut > 0 && cut < file.length - 1) {
    const icon = EXTENSION_ICONS.get(file.slice(cut + 1).toLowerCase())
    if (icon) return icon
  }
  return KIND_TABLE[artifactKind(kind)].icon
}

/** How a Web deliverable eye opens to match TUI's native behaviour (owner
 *  2026-12-23): `.html`/`.htm` go to the browser via the host's browser opener,
 *  raster images go to the host's OS image viewer, and other kinds open in the
 *  drawer's in-page preview tab. `svg` is text here just as in TUI. */
export function deliverableOpensExternallyOnHost(name: unknown): 'browser' | 'system' | 'preview' {
  const file = String(name ?? '').trim().toLowerCase()
  const ext = file.includes('.') ? file.slice(file.lastIndexOf('.') + 1) : ''
  if (ext === 'html' || ext === 'htm') return 'browser'
  if (['png', 'jpg', 'jpeg', 'gif', 'bmp', 'webp', 'ico', 'avif'].includes(ext)) return 'system'
  return 'preview'
}

/** A preview value the engine sent, narrowed to the dispatcher's cases. */
const PREVIEW_KINDS: readonly ArtifactPreviewKind[] = [
  'image', 'video', 'audio', 'pdf', 'html', 'markdown', 'text',
  'docx', 'sheet', 'office_pdf', 'archive',
]

export function artifactPreview(preview: unknown): ArtifactPreviewKind {
  const key = String(preview ?? '').trim().toLowerCase()
  return (PREVIEW_KINDS as readonly string[]).includes(key) ? (key as ArtifactPreviewKind) : ''
}

/**
 * humanSize reads a byte count the way the engine prints it
 * (pkg/tool/artifacts.go HumanSize): one decimal on KB, MB and GB, plain
 * bytes under a kilobyte. A card that said "1.2 MB" while the notification
 * said "1232896 B" would be two accounts of one file.
 */
export function humanSize(bytes: number): string {
  const n = Number(bytes)
  if (!Number.isFinite(n) || n <= 0) return '0 B'
  if (n >= 1 << 30) return `${(n / (1 << 30)).toFixed(1)} GB`
  if (n >= 1 << 20) return `${(n / (1 << 20)).toFixed(1)} MB`
  if (n >= 1 << 10) return `${(n / (1 << 10)).toFixed(1)} KB`
  return `${Math.round(n)} B`
}

/** The three URLs a delivered file is reached by, from its conversation. */
function urlsFor(sessionId: string, id: string, preview: ArtifactPreviewKind) {
  if (!sessionId || !id) return { downloadUrl: '', contentUrl: '' }
  const base = `/api/chat/sessions/${encodeURIComponent(sessionId)}/artifacts/${encodeURIComponent(id)}`
  return {
    downloadUrl: `${base}/content?disposition=attachment`,
    contentUrl: `${base}/content?disposition=inline`,
    ...(preview === 'office_pdf' ? { previewUrl: `${base}/preview.pdf` } : {}),
    ...(preview === 'archive' ? { entriesUrl: `${base}/entries` } : {}),
  }
}

/** A row's origin, narrowed to the three the engine writes; '' when it names
 *  none (a card's own structured row, or a row older than the field). */
export function artifactOrigin(origin: unknown): ArtifactOrigin {
  const key = String(origin ?? '').trim().toLowerCase()
  return key === 'model' || key === 'fallback' || key === 'plan' ? key : ''
}

/**
 * artifactView reads one row into the shape the card draws. The row may be
 * the gateway's REST row (which already carries URLs and the two disk facts)
 * or the engine's own structured row off a card or a run-end frame (which
 * carries neither) — the missing half is built from the conversation it
 * belongs to. Null when the row names no file at all.
 *
 * Keys are the camelCase the whole client speaks: axios converts REST bodies
 * on the way in and the socket's frames are converted on arrival, so a
 * `rel_path` never reaches this function.
 */
export function artifactView(sessionId: string, raw: unknown): ArtifactView | null {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return null
  const row = raw as Record<string, unknown>
  const id = String(row.id ?? '').trim()
  if (!id) return null
  const name = String(row.name ?? '').trim()
  const preview = artifactPreview(row.preview)
  const built = urlsFor(sessionId, id, preview)
  const title = String(row.title ?? '').trim() || name
  const path = String(row.path ?? '').trim()
  const relPath = String(row.relPath ?? '').trim()
  return {
    sessionId,
    id,
    ...(String(row.runId ?? '').trim() ? { runId: String(row.runId).trim() } : {}),
    origin: artifactOrigin(row.origin),
    name,
    title,
    ...(path ? { path } : {}),
    ...(relPath ? { relPath } : {}),
    kind: artifactKind(row.kind),
    preview,
    size: Number(row.size) || 0,
    missing: row.missing === true,
    changed: row.changed === true,
    downloadUrl: String(row.downloadUrl ?? '').trim() || built.downloadUrl,
    contentUrl: String(row.contentUrl ?? '').trim() || built.contentUrl,
    ...(String(row.previewUrl ?? '').trim() || built.previewUrl
      ? { previewUrl: String(row.previewUrl ?? '').trim() || built.previewUrl }
      : {}),
    ...(String(row.entriesUrl ?? '').trim() || built.entriesUrl
      ? { entriesUrl: String(row.entriesUrl ?? '').trim() || built.entriesUrl }
      : {}),
  }
}

/** One list of rows, rows that are not a file dropped. */
export function artifactViews(sessionId: string, rows: unknown): ArtifactView[] {
  if (!Array.isArray(rows)) return []
  return rows.flatMap((row) => {
    const view = artifactView(sessionId, row)
    return view ? [view] : []
  })
}

/**
 * artifactsOfPresentFiles reads the `present_files` card's structured output:
 * `presented[]{id,name,rel_path,title,kind,preview,size}` (pkg/tool/artifacts.go).
 * A completion that produced no such shape — a refusal, a row stored without
 * its structured half — yields none, and the group then falls back on the
 * run's end frame and the conversation's artifact list.
 */
export function artifactsOfPresentFiles(result: unknown, sessionId: string): ArtifactView[] {
  if (!result || typeof result !== 'object' || Array.isArray(result)) return []
  // A presented file is one the model put forward: the card's rows carry no
  // origin, and registration gave every one of them that same one.
  return artifactViews(sessionId, (result as Record<string, unknown>).presented)
    .map((view): ArtifactView => ({ ...view, origin: 'model' }))
}

/**
 * planArtifactOf reads the artifact an `exit_plan_mode` kept as a deliverable
 * (plan 148): the call's envelope carries `{plan_only, plan_file, artifact:
 * {id,name,kind,preview,size}}` and registers that file with origin `plan`.
 * The artifact subset names no path, but the envelope's own plan file is one
 * (a kept plan lives outside the project), so it reaches the row: the group's
 * row can be located by it.
 */
export function planArtifactOf(result: unknown, sessionId: string): ArtifactView | null {
  if (!result || typeof result !== 'object' || Array.isArray(result)) return null
  const envelope = result as Record<string, unknown>
  if (envelope.planOnly !== true && envelope.plan_only !== true) return null
  const view = artifactView(sessionId, envelope.artifact)
  // The envelope names no origin: a file reached through this call is the
  // plan that was kept, which is what registration records with it.
  if (!view) return null
  const planFile = String(envelope.planFile ?? envelope.plan_file ?? '').trim()
  return { ...view, origin: 'plan', ...(view.path || planFile ? { path: view.path || planFile } : {}) }
}

/**
 * displayPathOf is the label a delivered row draws (owner 2026-11-19): the
 * path the file is located by. An absolute path inside the session's project
 * root loses the root prefix — the boundary is a whole separator, so
 * `/work/a` is not inside `/work/ab` — and one outside it stays absolute; a
 * root is required before any absolute path is relativized. Absolute means
 * any of the three shapes the shipped targets produce: a POSIX root (`/…`), a
 * Windows drive letter (`C:/…`, case-insensitive — the drive, and with it the
 * whole comparison, as Windows compares paths) and a UNC share
 * (`//server/share/…`, case-insensitive the same way); POSIX paths stay
 * case-sensitive, the way Linux compares them. A structured row without an
 * absolute path reads its `relPath`, and a legacy row with neither falls back
 * to its name. Relative output always speaks `/`.
 */
export function displayPathOf(row: { path?: unknown; relPath?: unknown; name?: unknown }, root?: string): string {
  const toSlashes = (value: string): string => value.replace(/\\/g, '/')
  const path = toSlashes(String(row.path ?? '').trim())
  const relPath = toSlashes(String(row.relPath ?? '').trim())
  const name = String(row.name ?? '').trim()
  const base = root ? toSlashes(String(root).trim().replace(/\/+$/, '')) : ''
  // A Windows-style path compares case-insensitively across its whole length
  // (drive letters, UNC hosts and shares are case-insensitive there); a POSIX
  // path compares case-sensitively.
  const windowsStyle = /^[a-zA-Z]:/.test(path) || path.startsWith('//')
  if (windowsStyle || path.startsWith('/')) {
    if (base) {
      const fold = (value: string): string => (windowsStyle ? value.toLowerCase() : value)
      if (fold(path) === fold(base)) return '.'
      if (fold(path.slice(0, base.length + 1)) === `${fold(base)}/`) {
        return path.slice(base.length + 1)
      }
    }
    return path
  }
  if (path) return path
  return relPath || name
}

/** One counted file of a turn, as `turn_diff_updated` carries it. Kept
 *  structural here so this module owns no socket types. */
export interface TurnDiffEntry {
  path?: string | number | undefined
  old_path?: string | number | undefined
  status?: string | undefined
  added?: number | undefined
  deleted?: number | undefined
  binary?: boolean | undefined
}

/**
 * turnDiffTotals aggregates a turn's own diffs into the counts its delivered
 * rows end in, keyed by the same display path the rows are labeled by — one
 * pass per turn, so no row re-scans the diffs. The wire's counts are
 * `omitempty`: a created file carries `added` alone and a deleted one
 * `deleted` alone, so a missing side on a counted diff is zero. A binary
 * change, a row with no number on either side (mode-only, malformed), and a
 * pair of zeros say nothing — they are not guessed into a pair.
 */
export function turnDiffTotals(turnDiffs: readonly TurnDiffEntry[] | undefined, root?: string): ReadonlyMap<string, { added: number; deleted: number }> {
  const totals = new Map<string, { added: number; deleted: number }>()
  if (!turnDiffs?.length) return totals
  for (const entry of turnDiffs) {
    if (!entry || typeof entry !== 'object' || entry.binary === true) continue
    const addedRaw = Number(entry.added)
    const deletedRaw = Number(entry.deleted)
    const hasAdded = Number.isFinite(addedRaw)
    const hasDeleted = Number.isFinite(deletedRaw)
    // A counted diff has a number on at least one side; the protocol reads
    // the missing side as zero.
    if (!hasAdded && !hasDeleted) continue
    const added = hasAdded ? addedRaw : 0
    const deleted = hasDeleted ? deletedRaw : 0
    if (added === 0 && deleted === 0) continue
    const key = displayPathOf({ path: String(entry.path ?? entry.old_path ?? '') }, root)
    if (!key) continue
    const have = totals.get(key)
    totals.set(key, have ? { added: have.added + added, deleted: have.deleted + deleted } : { added, deleted })
  }
  return totals
}

/**
 * runFrameArtifacts reads what a run's end frame listed (`artifacts[]`, the
 * wire shape of pkg/event.Artifact). Every way a run ends carries it. Each row
 * names its own conversation, so a frame reaches this with the row's session
 * in hand; `sessionId` is only the fallback for a row that left it out. The
 * frame carries the row's origin too; a frame recorded before the field
 * existed can only have presented files.
 */
export function runFrameArtifacts(payload: unknown, sessionId = ''): ArtifactView[] {
  if (!payload || typeof payload !== 'object' || Array.isArray(payload)) return []
  const rows = (payload as Record<string, unknown>).artifacts
  if (!Array.isArray(rows)) return []
  return rows.flatMap((raw) => {
    const own = raw && typeof raw === 'object' && !Array.isArray(raw)
      ? String((raw as Record<string, unknown>).sessionId ?? '').trim()
      : ''
    const view = artifactView(own || sessionId, raw)
    return view ? [{ ...view, origin: view.origin || 'model' }] : []
  })
}

/**
 * groupKey is the file a delivery group row is identified by — the same file
 * identity the terminal draws with (pkg/tui/reducer.go's deliverablePathKey).
 * The artifact id cannot be it: `present_files` records a new version row each
 * time a path is presented, so one file delivered twice carries two ids.
 *
 * relPath first, because the structured rows of every source carry the
 * project-relative path — a presented row and the run-end frame's row of one
 * file agree on it whatever root the surface knows, so a session whose project
 * root is unknown still merges them instead of splitting them. Plan rows carry
 * no relPath (a kept plan lives outside the project), so they fall back to the
 * label displayPathOf draws, which is the absolute path the exit envelope and
 * the frame both name.
 */
const groupKey = (row: ArtifactView, root?: string): string => {
  const rel = String(row.relPath ?? '').trim().replace(/\\/g, '/')
  return rel || displayPathOf(row, root)
}

/**
 * dedupeArtifacts merges rows into one row per file: the first occurrence sets
 * the position, a later row for the same file replaces its content — the newest
 * presentation wins the id, the size and the title, the place stays. A row that
 * names no file at all has no identity to merge by and is kept as it arrives.
 */
export function dedupeArtifacts(rows: ArtifactView[], root?: string): ArtifactView[] {
  const indexByKey = new Map<string, number>()
  const out: ArtifactView[] = []
  for (const row of rows) {
    const key = groupKey(row, root)
    if (!key) {
      out.push(row)
      continue
    }
    const at = indexByKey.get(key)
    if (at === undefined) {
      indexByKey.set(key, out.length)
      out.push(row)
    } else {
      out[at] = row
    }
  }
  return out
}

/**
 * withinProjectRoot says whether a delivered row may sit in the group of an
 * office or batch conversation: the owner ruled (2026-11-19) that a file
 * created or modified this turn but outside the project workspace is not a
 * deliverable there — being inside the project is a necessary condition. A
 * coding conversation keeps every changed file, inside or outside the project
 * directory (owner 2026-12-15), so turnDeliverables skips this gate for it.
 * The one row that lives outside an office project is a kept plan (plans are
 * stored under the workspace root), which used to reach the group by its
 * absolute path. A row the surface cannot judge keeps: a root that is missing
 * or blank must not silently drop rows (displayPathOf with a blank base would
 * read every absolute row as outside), and a row that names no absolute path
 * is in the project by construction. An absolute row is judged by the same
 * rule the label is drawn by — outside, displayPathOf hands the path back
 * unchanged.
 */
export function withinProjectRoot(row: { path?: unknown; relPath?: unknown; name?: unknown }, root?: string): boolean {
  if ((root ?? '').trim() === '') return true
  const slashed = String(row.path ?? '').trim().replace(/\\/g, '/')
  const absolute = /^[a-zA-Z]:/.test(slashed) || slashed.startsWith('/')
  if (!absolute) return true
  return displayPathOf(row, root) !== slashed
}

/**
 * turnDeliverables is the turn's one delivery group (plan 153 A7, owner
 * 2026-10-27): every source of delivered files — a "keep the plan only" exit's
 * plan, what each `present_files` card named, the run's end frame, and, after
 * a reload, what the conversation's artifact list holds for that run — merged
 * by file path into the single list the turn shows once, under its last words.
 * One row per file: a path the turn presented twice is one row, holding the
 * later version's content.
 *
 * Order carries meaning: the plan comes first (it is what the reader asked
 * for), then the files in the order the model presented them, then whatever
 * only a frame or the list knew about. The first occurrence keeps its
 * position while a later row for the same file supplies the content, so a file
 * that is both presented and listed keeps its presented place, and a reloaded
 * turn — its card rebuilt from the same structured rows — shows exactly what
 * the live one did. In an office or batch conversation rows outside the
 * session's project root are not deliverables (owner 2026-11-19) and are
 * dropped once, over the merged group; a coding conversation keeps them
 * (owner 2026-12-15: every changed file is delivered, wherever it lives), and
 * a root the surface does not know drops nothing.
 */
export function turnDeliverables(input: {
  /** The rows each `present_files` card of this turn named. */
  presented: ArtifactView[]
  /** The plan file a kept-plan exit registered. */
  plan: ArtifactView[]
  /** What this run's end frame listed. */
  frame: ArtifactView[]
  /** The artifact list's rows for this run (a reload's fallback). */
  fallback: ArtifactView[]
}, root?: string, projectType?: string): ArtifactView[] {
  const merged = dedupeArtifacts([...input.plan, ...input.presented, ...input.frame, ...input.fallback], root)
  const type = String(projectType ?? '').trim().toLowerCase()
  if (type === 'office' || type === 'batch') {
    return merged.filter((row) => withinProjectRoot(row, root))
  }
  return merged
}
