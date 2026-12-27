/**
 * The path a New note entry writes to, and the one rule for it: the note
 * directory the library's pending-note injection reads
 * (pkg/memory/backend.go `AdHocNotesDir`), a UTC stamp ahead of a slug built
 * the way `noteSlugProblem` judges one — lowercase letters, digits and
 * hyphens, at most 80 bytes — so a note the page creates is a note the model
 * can read straight back. The stamp is `StampNoteFilename`'s: UTC, no colons.
 */

/** The library's only note directory, relative to a memory root. */
export const MEMORY_NOTE_DIR = 'extensions/ad_hoc/notes'

/** `noteSlugProblem`'s limit: the slug is 1 to 80 bytes of [a-z0-9-]. */
const SLUG_MAX_BYTES = 80

/** The slug a title becomes: every run of characters outside [a-z0-9] is one
 * hyphen, the ends are trimmed, the result cut to the byte limit, and a title
 * with nothing left (a CJK title, say) names the note `note`. */
function noteSlug(title: string): string {
  let slug = ''
  for (const char of title.toLowerCase()) slug += /[a-z0-9]/.test(char) ? char : '-'
  slug = slug.replace(/-+/g, '-').replace(/^-+/, '').replace(/-+$/, '')
  if (slug.length > SLUG_MAX_BYTES) slug = slug.slice(0, SLUG_MAX_BYTES).replace(/-+$/, '')
  return slug || 'note'
}

/** `StampNoteFilename`'s stamp: UTC, `YYYY-MM-DDTHH-MM-SS`, no colon or dot. */
function noteStamp(now: Date): string {
  return now.toISOString().slice(0, 19).replace(/:/g, '-')
}

/** The candidates in collision order, as file names: the plain name first,
 * then `-2`, `-3`, … before `.md`, the slug shrinking so the stem's slug part
 * stays within the byte limit whatever the suffix adds. */
function* noteCandidates(title: string, now: Date): Generator<string> {
  const slug = noteSlug(title)
  const stamp = noteStamp(now)
  yield `${stamp}-${slug}`
  for (let n = 2; ; n += 1) {
    const suffix = `-${n}`
    const budget = Math.max(SLUG_MAX_BYTES - suffix.length, 1)
    const base = slug.slice(0, budget).replace(/-+$/, '') || 'note'
    yield `${stamp}-${base}${suffix}`
  }
}

/** One candidate's place in the library: the note directory the pending-note
 * injection reads, a Markdown file under it. */
function noteFilePath(candidate: string): string {
  return `extensions/ad_hoc/notes/${candidate}.md`
}

function nextStep(candidates: Generator<string>): string {
  const step = candidates.next()
  if (step.done) throw new Error('unreachable: the note name stream never ends')
  return step.value
}

/** The path a new note is written at: the first candidate `exists` calls
 * free. Synchronous, for a check that already knows its answer. */
export function memoryNotePath(title: string, now: Date, exists: (path: string) => boolean): string {
  const candidates = noteCandidates(title, now)
  let current = nextStep(candidates)
  while (exists(noteFilePath(current))) current = nextStep(candidates)
  return noteFilePath(current)
}

/** The same walk for a check that asks the gateway: the pages pass one built
 * on `memoryFileRead`, where a 404 names a free path — never a constant
 * answer in place of asking. */
export async function nextFreeNotePath(title: string, now: Date, exists: (path: string) => Promise<boolean>): Promise<string> {
  const candidates = noteCandidates(title, now)
  let current = nextStep(candidates)
  while (await exists(noteFilePath(current))) current = nextStep(candidates)
  return noteFilePath(current)
}
