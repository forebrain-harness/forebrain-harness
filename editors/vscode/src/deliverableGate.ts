// Pure decisions behind opening delivered files and file:line links.
//
// Deliverable opening (owner rulings 2026-12-23):
// - Every visible deliverable row can be opened once its file exists, whether
//   or not that file lives inside the current project or workspace folders.
// - Relative paths resolve under the session's project root or workspace roots
//   without escaping those bases; absolute paths open wherever on disk they are.
// - File types VS Code's editor area opens (code, text, markdown, html, svg,
//   images) open in the editor area; formats native VS Code cannot render go to
//   the OS default application. Link range requests (resolveWorkspaceFile) keep
//   their own workspace boundary.

import path from 'node:path';
import type { DeliveredFile } from './sessionState';

/**
 * How a path is compared: by the rules of its own spelling. A Windows path
 * (drive letter or UNC share) and a POSIX path are both handled — a workspace
 * folder is whatever the host reports, and the panel hands the host paths it
 * expects to see — so neither the decision nor the tests depend on which
 * operating system is running them.
 */
function pathRulesOf(p: string): path.PlatformPath {
  return /^(?:[A-Za-z]:[\\/]|\\\\)/.test(p) ? path.win32 : path.posix;
}

function isInside(resolved: string, root: string): boolean {
  if (resolved === root) return true;
  return resolved.startsWith(root + pathRulesOf(root).sep);
}

/** Paths a command may open in the editor: absolute, and inside one of the given
 *  workspace roots — or any absolute path when the conversation is coding. */
export function openableDeliverables(
  files: readonly DeliveredFile[],
  workspaceRoots: readonly string[],
  allowOutside = false,
): DeliveredFile[] {
  const roots = workspaceRoots.map((root) => pathRulesOf(root).resolve(root));
  return files.filter((file) => {
    const rules = pathRulesOf(file.path);
    if (!rules.isAbsolute(file.path)) return false;
    if (allowOutside) return true;
    const resolved = rules.resolve(file.path);
    return roots.some((root) => isInside(resolved, root));
  });
}

/** How a deliverable is opened, aligned with TUI's deliverable opener
 *  (owner 2026-12-23): HTML goes to the default browser, images and formats
 *  native VS Code cannot render go to the OS system viewer/default app; text
 *  and code (markdown and svg included) open in the editor area. */
export type DeliverableOpenKind = 'editor' | 'external';

const EXTERNAL_EXT = new Set([
  'html', 'htm',
  'png', 'jpg', 'jpeg', 'gif', 'bmp', 'webp', 'ico', 'avif',
  'pdf',
  'doc', 'docx', 'xls', 'xlsx', 'ppt', 'pptx', 'odt', 'ods', 'odp',
  'zip', 'tar', 'gz', 'tgz', 'bz2', 'xz', 'rar', '7z',
  'mp4', 'mov', 'webm', 'mkv', 'avi', 'mp3', 'wav', 'ogg', 'flac', 'm4a',
]);

/** The open route for a delivered file, by extension; anything unlisted is
 *  checked for binary bytes and otherwise opens in the editor. */
export function deliverableOpenKind(filePath: string): DeliverableOpenKind {
  const ext = path.extname(filePath).slice(1).toLowerCase();
  if (EXTERNAL_EXT.has(ext)) return 'external';
  return 'editor';
}

/** Default browser command argv for a local HTML path (TUI openHTMLInBrowser
 *  parity: on macOS LaunchServices' .html default may be an editor, so name the
 *  https handler's browser bundle explicitly). */
export function browserOpenArgv(
  filePath: string,
  goos: string,
  defaultBrowserBundleID: string,
): { name: string; args: string[] } {
  if (goos === 'darwin') return { name: 'open', args: ['-b', defaultBrowserBundleID, filePath] };
  if (goos === 'windows') return { name: 'rundll32', args: ['url.dll,FileProtocolHandler', filePath] };
  return { name: 'xdg-open', args: [filePath] };
}

/** The https (then http) handler's role-all bundle id out of LaunchServices'
 *  secure plist JSON, defaulting to Safari when none names one (TUI parity). */
export function bundleIDFromLSHandlersJSON(raw: string): string {
  try {
    const parsed = JSON.parse(raw) as {
      LSHandlers?: { LSHandlerURLScheme?: string; LSHandlerRoleAll?: string }[];
    };
    const handlers = Array.isArray(parsed.LSHandlers) ? parsed.LSHandlers : [];
    for (const scheme of ['https', 'http']) {
      const hit = handlers.find(
        (h) => String(h.LSHandlerURLScheme ?? '').toLowerCase() === scheme && String(h.LSHandlerRoleAll ?? '').trim() !== '',
      );
      if (hit?.LSHandlerRoleAll) return String(hit.LSHandlerRoleAll);
    }
  } catch {
    // Unreadable plist: factory default below.
  }
  return 'com.apple.Safari';
}

/** A NUL byte in the leading sample marks binary content (TUI's isTextFile
 *  rule): such a file opens in the OS default app rather than a text diff. */
export function looksBinaryBuffer(sample: Uint8Array): boolean {
  return sample.includes(0);
}

/** A file range the panel asked to open: a path and 1-based lines. */
export interface FileRangeRequest {
  readonly path: string;
  readonly startLine: number;
  readonly endLine: number;
}

/**
 * The shape a range request must have before anything resolves it. The panel
 * script checks its own copy first; the host never trusts that check — this is
 * the one the host runs on what actually arrived.
 */
export function fileRangeRequestOf(value: unknown): FileRangeRequest | null {
  if (typeof value !== 'object' || value === null) return null;
  const { path: requestPath, startLine, endLine } = value as Record<string, unknown>;
  if (typeof requestPath !== 'string' || requestPath.length === 0 || requestPath.includes('\0')) return null;
  if (typeof startLine !== 'number' || !Number.isInteger(startLine) || startLine < 1) return null;
  if (typeof endLine !== 'number' || !Number.isInteger(endLine) || endLine < startLine) return null;
  return { path: requestPath, startLine, endLine };
}

/**
 * Resolves a link's path against the workspace folders, in order, and returns
 * the first candidate that both stays inside a folder and exists. A relative
 * path is tried under every folder; an absolute one resolves to itself and
 * still must land inside a folder. `exists` is injected so the decision is
 * pure and tested; the caller hands it the filesystem.
 */
export function resolveWorkspaceFile(
  requestPath: string,
  workspaceRoots: readonly string[],
  exists: (candidate: string) => boolean,
): string | null {
  if (!requestPath || requestPath.includes('\0')) return null;
  const roots = workspaceRoots.map((root) => pathRulesOf(root).resolve(root));
  for (const root of roots) {
    const rootRules = pathRulesOf(root);
    const candidate = rootRules.resolve(root, requestPath);
    if (isInside(candidate, root) && exists(candidate)) return candidate;
  }
  return null;
}

/**
 * Resolves a deliverable's path into an absolute file on disk, independent of
 * workspace-folder membership. Relative candidates resolve under the session
 * project root and workspace folders without climbing outside a base; an
 * absolute candidate resolves to itself. Either way it must exist as a file.
 */
export function resolveDeliverableOpenPath(
  requestPath: string,
  bases: readonly string[],
  exists: (candidate: string) => boolean,
): string | null {
  if (!requestPath || requestPath.includes('\0')) return null;
  const rules = pathRulesOf(requestPath);
  if (rules.isAbsolute(requestPath)) {
    const candidate = rules.resolve(requestPath);
    return exists(candidate) ? candidate : null;
  }
  for (const base of bases) {
    if (!base || !base.trim()) continue;
    const baseRules = pathRulesOf(base);
    const root = baseRules.resolve(base);
    const candidate = baseRules.resolve(root, requestPath);
    if (isInside(candidate, root) && exists(candidate)) return candidate;
  }
  return null;
}

/** One repository's root, SCM diffable paths (working tree, index, merge) and
 *  untracked paths. */
export interface DeliverableRepoState {
  readonly rootPath: string;
  readonly scmChangedPaths: readonly string[];
  readonly untrackedPaths: readonly string[];
}

export interface DeliverableRepoMatch {
  /** The realpathed root of the deepest repository holding the file, if any. */
  readonly rootPath: string | null;
  /** Listed in workingTreeChanges, indexChanges or mergeChanges — what VS
   *  Code's `git.openChange` resolves via getSCMResource. */
  readonly scmChanged: boolean;
  /** Listed in untrackedChanges (which `git.openChange` does not resolve). */
  readonly untracked: boolean;
}

/** Matches a file to its repository and change lists after realpath resolution
 *  (so a symlinked base such as macOS /var → /private/var never misses), choosing
 *  the deepest matching repository for nested work trees. */
export function deliverableRepoMatch(
  filePath: string,
  repos: readonly DeliverableRepoState[],
  realpath: (p: string) => string,
): DeliverableRepoMatch {
  const fileReal = realpath(filePath);
  let rootPath: string | null = null;
  let scmChanged = false;
  let untracked = false;
  for (const repo of repos) {
    const rootReal = realpath(repo.rootPath);
    if (!isInside(fileReal, rootReal)) continue;
    if (rootPath !== null && rootReal.length <= rootPath.length) continue;
    rootPath = rootReal;
    untracked = repo.untrackedPaths.some((p) => realpath(p) === fileReal);
    scmChanged = !untracked && repo.scmChangedPaths.some((p) => realpath(p) === fileReal);
  }
  return { rootPath, scmChanged, untracked };
}

/**
 * Clamps a 1-based range to a document's line count: the start lands within
 * the file, the end never precedes it. A link past the file's end opens the
 * file at its last line instead of failing.
 */
export function clampLineRange(
  startLine: number,
  endLine: number,
  lineCount: number,
): { startLine: number; endLine: number } {
  const last = Math.max(1, lineCount);
  const start = Math.min(Math.max(1, startLine), last);
  const end = Math.min(Math.max(start, endLine), last);
  return { startLine: start, endLine: end };
}

/**
 * Whether a run's delivery is worth announcing: it exists, it is not the same
 * object the previous fold already held, and this run id has not been announced
 * before (a replay after a reconnect must not notify twice).
 */
export function shouldAnnounceDelivery(
  previous: { readonly runId: string } | null | undefined,
  next: { readonly runId: string } | null | undefined,
  announced: string,
): boolean {
  if (!next) return false;
  if (next === previous) return false;
  if (next.runId === announced) return false;
  return true;
}
