import * as path from 'node:path'

/** What this window was opened on: the folders, and the multi-root file if any. */
export interface WorkspaceLayout {
  readonly folders: readonly string[]
  readonly workspaceFile?: string
}

/**
 * The directory a conversation runs in for this window:
 * one folder is the project root itself; several are rooted at the saved
 * `.code-workspace` file's directory, falling back to the first folder.
 */
export function workspaceRootOf(layout: WorkspaceLayout): string | undefined {
  const folders = layout.folders.map((folder) => folder.trim()).filter(Boolean)
  if (folders.length === 0) return undefined
  if (folders.length === 1) return folders[0]
  const workspaceFile = layout.workspaceFile?.trim() ?? ''
  if (workspaceFile.toLowerCase().endsWith('.code-workspace')) {
    const dir = dirName(workspaceFile)
    if (dir) return dir
  }
  return folders[0]
}

/** A parent directory that keeps working when the path only uses `\`. */
export function dirName(target: string): string {
  const trimmed = target.trim()
  if (!trimmed) return ''
  if (trimmed.includes('\\') && !trimmed.includes('/')) return path.win32.dirname(trimmed)
  return path.posix.dirname(trimmed)
}

/** Roots compare equal regardless of trailing separators. */
export function sameRoot(a: string, b: string): boolean {
  const left = a.trim().replace(/[\\/]+$/, '')
  const right = b.trim().replace(/[\\/]+$/, '')
  return left.length > 0 && left === right
}
