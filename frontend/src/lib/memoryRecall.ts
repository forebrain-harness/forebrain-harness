/**
 * The memory-recall popover's pure reading of the session memories answer
 * (pkg/memory/recall.go): which citations belong to one recalled entry, the
 * source window a cited range highlights, the short path a row shows, and a
 * moment's clock. Everything the two chat surfaces share lives here; nothing
 * here counts, filters or invents — the collector's own `counts` are the only
 * numbers a surface draws, and a citation the collector could not place has
 * no window rather than a made-up one.
 */
import type { CitationRecord, MemoryRecall, RecalledEntry, RecallSnapshotLine } from '@/lib/api'

/** How many context lines a cited window draws above and below its range. */
const SOURCE_CONTEXT_LINES = 2

/** How many lines an uncited entry's excerpt draws (pkg/memory RecallExcerptMaxLines). */
const EXCERPT_MAX_LINES = 10

/** One drawn source line: the snapshot's line, and whether the citation hits it. */
export interface RecallSourceLine extends RecallSnapshotLine {
  hit: boolean
}

/** A citation's source window: the lines to draw and the range they highlight. */
export interface RecallSourceWindow {
  lines: RecallSourceLine[]
  startLine: number
  endLine: number
}

/** The citation records that name one recalled entry, in the order sent. */
export function citationsOf(recall: MemoryRecall, entry: RecalledEntry): CitationRecord[] {
  return (recall.cited ?? []).filter((record) => record.recalledId === entry.id)
}

/** Whether the model cited this entry at all. */
export function isCited(recall: MemoryRecall, entry: RecalledEntry): boolean {
  return citationsOf(recall, entry).length > 0
}

/** Whether a citation's range is a usable 1-indexed range of its own. */
export function hasCitationRange(citation: CitationRecord): boolean {
  return citation.lineStart >= 1 && citation.lineEnd >= citation.lineStart
}

/**
 * The source window a citation highlights: the cited lines the session was
 * shown, with their context. Context comes from the entry's snapshot — the
 * lines that entered context — so a line the model never saw is never drawn;
 * a citation the collector could not place (no window, or unavailable) has no
 * window at all, and the surface falls back honestly.
 */
export function citationSource(entry: RecalledEntry, citation: CitationRecord): RecallSourceWindow | null {
  const window = citation.window
  if (!citation.available || !window || !window.lines?.length) return null
  const startLine = hasCitationRange(citation) ? window.startLine : window.lines[0]!.number
  const endLine = hasCitationRange(citation) ? window.endLine : window.lines[window.lines.length - 1]!.number
  if (!(startLine >= 1) || endLine < startLine) return null
  const hit = new Set(window.lines.map((line) => line.number))
  const pool = entry.snapshot?.lines?.length ? entry.snapshot.lines : window.lines
  const lines = pool
    .filter((line) => line.number >= startLine - SOURCE_CONTEXT_LINES && line.number <= endLine + SOURCE_CONTEXT_LINES)
    .map((line) => ({ number: line.number, text: line.text, hit: hit.has(line.number) }))
  return { lines, startLine, endLine }
}

/** The text an uncited entry quotes back: its excerpt when the collector kept
 *  one, else the snapshot the model saw. Nothing is made up for an entry that
 *  carried neither. */
export function excerptOf(entry: RecalledEntry): string {
  const excerpt = String(entry.excerpt ?? '').trim()
  if (excerpt) return excerpt
  return (entry.snapshot?.lines ?? [])
    .map((line) => line.text)
    .join('\n')
    .trim()
    .split('\n')
    .slice(0, EXCERPT_MAX_LINES)
    .join('\n')
}

/** A recorded instant (RFC3339 on the wire) as the local hour and minute a
 *  compact row shows; an unreadable stamp is drawn as it came. */
export function recallClock(at: string): string {
  const date = new Date(String(at ?? ''))
  if (Number.isNaN(date.getTime())) return String(at ?? '')
  const pad = (value: number) => String(value).padStart(2, '0')
  return `${pad(date.getHours())}:${pad(date.getMinutes())}`
}
