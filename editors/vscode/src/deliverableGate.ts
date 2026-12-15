// Which delivered files a command may open in the editor.
//
// A delivery is named by the agent, so its path is not trusted: a relative
// path never opens. For an office or batch conversation only an absolute path
// inside one of the window's workspace folders is openable; a coding
// conversation delivers every changed file, inside or outside the project
// directory (owner 2026-12-15), so an absolute path outside the folders opens
// there too.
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

/** How an openable delivery is opened. Code and text read in the editor; images
 *  and markdown use VS Code's own preview; the rest (PDF, Office, media,
 *  archives, HTML, SVG) VS Code cannot render, so they go to the OS default app
 *  through `vscode.env.openExternal`. Opening those as a text document — the
 *  original behaviour — showed binary garbage. */
export type DeliverableOpenKind = 'editor' | 'image' | 'markdown' | 'external';

const IMAGE_EXT = new Set(['png', 'jpg', 'jpeg', 'gif', 'bmp', 'webp', 'ico', 'avif']);
const MARKDOWN_EXT = new Set(['md', 'markdown', 'mdx']);
const EXTERNAL_EXT = new Set([
  'pdf', 'svg', 'html', 'htm',
  'doc', 'docx', 'xls', 'xlsx', 'ppt', 'pptx', 'odt', 'ods', 'odp',
  'zip', 'tar', 'gz', 'tgz', 'rar', '7z',
  'mp4', 'mov', 'webm', 'mkv', 'mp3', 'wav', 'ogg', 'flac',
]);

/** The open route for a delivered file, by extension; anything unlisted is code
 *  or text and reads in the editor. */
export function deliverableOpenKind(filePath: string): DeliverableOpenKind {
  const ext = path.extname(filePath).slice(1).toLowerCase();
  if (IMAGE_EXT.has(ext)) return 'image';
  if (MARKDOWN_EXT.has(ext)) return 'markdown';
  if (EXTERNAL_EXT.has(ext)) return 'external';
  return 'editor';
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