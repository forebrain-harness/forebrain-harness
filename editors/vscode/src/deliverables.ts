// What a finished turn delivered: every visible row opens when its file is on
// disk, independent of whether that file lives inside the current project or
// workspace folders (owner 2026-12-23).
//
// File types VS Code's editor area opens open there (changed code/text/markdown
// in a diff view, clean text and images in their editor tabs); formats native
// VS Code cannot render go to the OS default application.
import * as vscode from 'vscode';
import * as fs from 'node:fs';
import * as os from 'node:os';
import * as path from 'node:path';
import { execFile } from 'node:child_process';
import { promisify } from 'node:util';
import {
  browserOpenArgv,
  bundleIDFromLSHandlersJSON,
  clampLineRange,
  deliverableOpenKind,
  deliverableRepoMatch,
  fileRangeRequestOf,
  looksBinaryBuffer,
  resolveDeliverableOpenPath,
  resolveWorkspaceFile,
  shouldAnnounceDelivery,
  type DeliverableRepoState,
} from './deliverableGate';

const execFileAsync = promisify(execFile);
import type { DeliveredFile, SessionState } from './sessionState';

/** One row of `GET /api/chat/sessions/<id>/artifacts`. */
interface Artifact {
  readonly path: string;
  readonly title?: string;
  readonly name?: string;
}

/** The slice of `GET /api/chat/sessions/<id>` this module reads. */
interface SessionInfo {
  readonly project?: { readonly root?: string } | null;
}

interface GitChangeLike {
  readonly uri: vscode.Uri;
  /** Built-in git Status enum value (UNTRACKED = 7, IGNORED = 8): with
   *  git.untrackedChanges=mixed untracked rows sit in workingTreeChanges. */
  readonly status: number;
}

interface GitRepoLike {
  readonly rootUri: vscode.Uri;
  readonly state: {
    readonly workingTreeChanges: readonly GitChangeLike[];
    readonly indexChanges: readonly GitChangeLike[];
    readonly mergeChanges: readonly GitChangeLike[];
    readonly untrackedChanges: readonly GitChangeLike[];
  };
  /** Public git API: runs git status directly (does not wait for window focus
   *  the way file-watch auto refresh does). */
  status(): Promise<void>;
}

interface GitApiLike {
  readonly repositories: readonly GitRepoLike[];
}

const BASELINE_SCHEME = 'forebrain-deliverable-baseline';
let baselineSeq = 0;

/** Registers the empty baseline content provider used for untracked-file
 *  diffs, and ties its lifetime to the extension. */
export function registerDeliverableBaselineProvider(context: vscode.ExtensionContext): void {
  context.subscriptions.push(
    vscode.workspace.registerTextDocumentContentProvider(BASELINE_SCHEME, {
      provideTextDocumentContent: () => '',
    }),
  );
}

function isFileOnDisk(candidate: string): boolean {
  try {
    return fs.statSync(candidate).isFile();
  } catch {
    return false;
  }
}

/** Reads at most 8 KB to decide binary vs text, never a whole large file. */
function looksBinaryFile(filePath: string): boolean {
  let fd: number | undefined;
  try {
    fd = fs.openSync(filePath, 'r');
    const buf = Buffer.alloc(8192);
    const read = fs.readSync(fd, buf, 0, buf.length, 0);
    return looksBinaryBuffer(buf.subarray(0, read));
  } catch {
    return false;
  } finally {
    if (fd !== undefined) {
      try {
        fs.closeSync(fd);
      } catch {
        // Best-effort close after read.
      }
    }
  }
}

export interface HttpBackendLike {
  getJson<T>(path: string): Promise<T>;
}

/** Opens a local HTML deliverable in the desktop's default browser, the same
 *  command ladder TUI's openHTMLInBrowser runs. */
async function openHtmlInDefaultBrowser(filePath: string): Promise<void> {
  let bundle = 'com.apple.Safari';
  if (process.platform === 'darwin') {
    try {
      const plist = path.join(os.homedir(), 'Library', 'Preferences', 'com.apple.LaunchServices', 'com.apple.launchservices.secure.plist');
      const { stdout } = await execFileAsync('plutil', ['-convert', 'json', '-o', '-', plist], { timeout: 2_000 });
      bundle = bundleIDFromLSHandlersJSON(stdout);
    } catch {
      // Factory default below.
    }
  }
  const goos = process.platform === 'win32' ? 'windows' : process.platform === 'darwin' ? 'darwin' : 'linux';
  const { name, args } = browserOpenArgv(filePath, goos, bundle);
  await execFileAsync(name, args, { timeout: 10_000 });
}

export interface DeliverableDeps {
  /** The REST surface of this window's app server. */
  readonly http: () => HttpBackendLike;
  readonly boundSession: () => string | undefined;
  readonly log: (line: string) => void;
  /** Injectable browser launch (tests stub it so no GUI window spawns). */
  readonly openHtmlInBrowser?: (filePath: string) => Promise<void>;
}

export class Deliverables {
  /** The last run whose delivery was announced: a replay after a reconnect must not announce it twice. */
  private announced = '';
  /** Each session's project root, read once per session (failures not cached). */
  private readonly projectRoots = new Map<string, string>();

  constructor(private readonly deps: DeliverableDeps) {}

  onRunEnd(previous: SessionState, next: SessionState): void {
    const delivery = next.lastDelivery;
    if (!delivery) return;
    if (!shouldAnnounceDelivery(previous.lastDelivery, delivery, this.announced)) return;
    this.announced = delivery.runId;
    void this.announce(delivery.files);
  }

  /** `Forebrain: Open Delivered File`: what the last fifty artifacts of the session say. */
  async openDeliveredFile(): Promise<void> {
    const session = this.deps.boundSession();
    if (!session) {
      void vscode.window.showInformationMessage(vscode.l10n.t('Forebrain: open the panel and let it load a conversation first.'));
      return;
    }
    let artifacts: readonly Artifact[];
    try {
      const answer = await this.deps
        .http()
        .getJson<{ readonly items?: readonly Artifact[] }>(
          `/api/chat/sessions/${encodeURIComponent(session)}/artifacts?limit=50`,
        );
      artifacts = answer.items ?? [];
    } catch (err) {
      void vscode.window.showErrorMessage(
        vscode.l10n.t("Forebrain could not list the session's files: {0}", err instanceof Error ? err.message : String(err)),
      );
      return;
    }
    if (artifacts.length === 0) {
      void vscode.window.showInformationMessage(vscode.l10n.t('Forebrain: this session has not delivered a file.'));
      return;
    }
    const picked = await vscode.window.showQuickPick(
      artifacts.map((artifact) => ({
        label: artifact.title || artifact.name || artifact.path,
        description: artifact.path,
        path: artifact.path,
      })),
      { title: vscode.l10n.t('Delivered files') },
    );
    if (picked) await this.open(picked.path);
  }

  private async announce(files: readonly DeliveredFile[]): Promise<void> {
    const open = vscode.l10n.t('Open…');
    const reveal = vscode.l10n.t('Reveal');
    const choice = await vscode.window.showInformationMessage(
      vscode.l10n.t('Forebrain delivered {0} file(s)', files.length),
      open,
      reveal,
    );
    if (choice === open) {
      const picked = await vscode.window.showQuickPick(
        files.map((file) => ({ label: file.title || file.path, description: file.path, path: file.path })),
        { title: vscode.l10n.t('Delivered files') },
      );
      if (picked) await this.open(picked.path);
      return;
    }
    if (choice === reveal) {
      const projectRoot = await this.sessionProjectRoot();
      const roots = (vscode.workspace.workspaceFolders ?? []).map((folder) => folder.uri.fsPath);
      const target = files
        .map((file) => resolveDeliverableOpenPath(file.path, [projectRoot, ...roots], isFileOnDisk))
        .find((p): p is string => p !== null);
      if (target) await vscode.commands.executeCommand('revealInExplorer', vscode.Uri.file(target));
    }
  }

  /** The bound conversation's project root: turns a row's project-relative
   *  `rel_path` into an absolute file. '' when unbound or unreadable; a failure
   *  is logged and retried on the next click rather than cached. */
  private async sessionProjectRoot(): Promise<string> {
    const session = this.deps.boundSession();
    if (!session) return '';
    const known = this.projectRoots.get(session);
    if (known !== undefined) return known;
    try {
      const info = await this.deps
        .http()
        .getJson<SessionInfo>(`/api/chat/sessions/${encodeURIComponent(session)}`);
      const root = String(info.project?.root ?? '').trim();
      this.projectRoots.set(session, root);
      return root;
    } catch (err) {
      this.deps.log(
        `deliverables: session root not read for ${session}: ${err instanceof Error ? err.message : String(err)}`,
      );
      return '';
    }
  }

  private async open(rawPath: string): Promise<void> {
    const projectRoot = await this.sessionProjectRoot();
    const workspaceRoots = (vscode.workspace.workspaceFolders ?? []).map((folder) => folder.uri.fsPath);
    const filePath = resolveDeliverableOpenPath(rawPath, [projectRoot, ...workspaceRoots], isFileOnDisk);
    if (!filePath) {
      void vscode.window.showInformationMessage(vscode.l10n.t('Forebrain: could not find this delivery file: {0}', rawPath));
      return;
    }
    const uri = vscode.Uri.file(filePath);
    // Never reject back into fire-and-forget callers (the eye RPC, notification
    // and command-palette open): failures surface as a message on screen.
    try {
      const kind = deliverableOpenKind(filePath);
      if (kind === 'external') {
        const ext = path.extname(filePath).slice(1).toLowerCase();
        if (ext === 'html' || ext === 'htm') {
          await (this.deps.openHtmlInBrowser ?? openHtmlInDefaultBrowser)(filePath);
        } else {
          // Images, PDF, Office, archives, media: the OS default application
          // (image viewer for images), matching TUI's openWithSystemViewer.
          await this.openExternalOrThrow(uri);
        }
        return;
      }
      if (looksBinaryFile(filePath)) {
        await this.openExternalOrThrow(uri);
        return;
      }
      // Editor area: changed tracked text/code opens via SCM diff; untracked new
      // files open a diff against empty content; clean/ignored text opens plain.
      if (!(await this.openDiffInEditor(uri))) {
        await vscode.window.showTextDocument(uri, { preview: false });
      }
    } catch (err) {
      void vscode.window.showErrorMessage(
        vscode.l10n.t('Forebrain: could not open {0}: {1}', filePath, err instanceof Error ? err.message : String(err)),
      );
    }
  }

  /** Opens a non-editor deliverable with the operating system's default app. */
  private async openExternalOrThrow(uri: vscode.Uri): Promise<void> {
    if (!(await vscode.env.openExternal(uri))) {
      throw new Error('the operating system did not open a default application');
    }
  }

  /**
   * Opens a diff tab in the editor area and verifies it became the active tab.
   * - Tracked SCM changes use `git.openChange` (Working Tree / Index diff).
   * - Untracked new files are absent from `git.openChange`'s internal lookup, so
   *   they open via `vscode.diff` against an empty baseline document.
   * Returns false when the file is clean/ignored or outside any open git repo
   * (the caller then opens it as a plain text editor in the editor area).
   */
  private async openDiffInEditor(uri: vscode.Uri): Promise<boolean> {
    try {
      const cfg = vscode.workspace.getConfiguration('diffEditor');
      if (cfg.get('hideUnchangedRegions.enabled') === false) {
        await cfg.update('hideUnchangedRegions.enabled', true, vscode.ConfigurationTarget.Global);
      }
      const ext = vscode.extensions.getExtension('vscode.git');
      if (!ext) return false;
      const exports = (await ext.activate()) as { getAPI?: (version: number) => unknown } | undefined;
      if (typeof exports?.getAPI !== 'function') return false;
      const api = exports.getAPI(1) as GitApiLike | undefined;
      if (!api || !Array.isArray(api.repositories)) return false;

      const realpath = (p: string): string => {
        try {
          return fs.realpathSync(p);
        } catch {
          return p;
        }
      };
      const GIT_STATUS_UNTRACKED = 7;
      const GIT_STATUS_IGNORED = 8;
      const readRepos = (): DeliverableRepoState[] =>
        api.repositories.map((repo) => {
          const scm = [...repo.state.workingTreeChanges, ...repo.state.indexChanges, ...repo.state.mergeChanges];
          const untracked = repo.state.untrackedChanges;
          const untrackedPaths = [
            ...untracked.map((change) => change.uri.fsPath),
            ...scm.filter((change) => change.status === GIT_STATUS_UNTRACKED).map((change) => change.uri.fsPath),
          ];
          return {
            rootPath: repo.rootUri.fsPath,
            scmChangedPaths: scm
              .filter((change) => change.status !== GIT_STATUS_UNTRACKED && change.status !== GIT_STATUS_IGNORED)
              .map((change) => change.uri.fsPath),
            untrackedPaths,
          };
        });

      // Force one explicit git status before reading lists: file-watch auto
      // refresh waits for window focus, and a just-edited deliverable can be
      // clicked before that refresh runs. After status() resolves the lists
      // are current, so clean files never sit through a polling timeout.
      const initial = deliverableRepoMatch(uri.fsPath, readRepos(), realpath);
      if (!initial.rootPath) {
        this.deps.log(`deliverables: no open git repo holds ${uri.fsPath} (repos=${api.repositories.length})`);
        return false;
      }
      const repo = api.repositories.find((r) => realpath(r.rootUri.fsPath) === initial.rootPath);
      if (repo) {
        try {
          await repo.status();
        } catch (err) {
          this.deps.log(`deliverables: git status failed for ${uri.fsPath}: ${String(err)}`);
        }
      }
      const match = deliverableRepoMatch(uri.fsPath, readRepos(), realpath);

      const fileReal = realpath(uri.fsPath);
      const diffIsActive = (): boolean => {
        const input = vscode.window.tabGroups.activeTabGroup.activeTab?.input;
        if (!(input instanceof vscode.TabInputTextDiff)) return false;
        try {
          return realpath(input.modified.fsPath) === fileReal || realpath(input.original.fsPath) === fileReal;
        } catch {
          return false;
        }
      };
      const confirmDiffActive = async (): Promise<boolean> => {
        const deadline = Date.now() + 2_000;
        while (!diffIsActive() && Date.now() < deadline) {
          await new Promise((resolve) => setTimeout(resolve, 50));
        }
        return diffIsActive();
      };

      if (match.scmChanged) {
        // git.openChange's getSCMResource compares Uri.toString() verbatim, not
        // by realpath: hand it the exact URI from git's own change list so a
        // symlinked path spelling (/var vs /private/var) still matches.
        const targetReal = realpath(uri.fsPath);
        const listedUri =
          [...(repo?.state.workingTreeChanges ?? []), ...(repo?.state.indexChanges ?? []), ...(repo?.state.mergeChanges ?? [])]
            .filter((c) => c.status !== 7)
            .map((c) => c.uri)
            .find((u) => realpath(u.fsPath) === targetReal) ?? uri;
        await vscode.commands.executeCommand('git.openChange', listedUri);
        const ok = await confirmDiffActive();
        if (!ok) this.deps.log(`deliverables: git.openChange did not make diff active for ${uri.fsPath}`);
        return ok;
      }
      if (match.untracked) {
        const baseline = uri.with({ scheme: BASELINE_SCHEME, query: `untracked=${++baselineSeq}` });
        await vscode.commands.executeCommand('vscode.diff', baseline, uri, `${path.basename(uri.fsPath)} (Untracked)`);
        const ok = await confirmDiffActive();
        if (!ok) this.deps.log(`deliverables: untracked diff did not become active for ${uri.fsPath}`);
        return ok;
      }
      this.deps.log(`deliverables: file not in git change lists after status for ${uri.fsPath} (lists=${api.repositories.map((r) => [r.state.workingTreeChanges.length, r.state.indexChanges.length, r.state.mergeChanges.length, r.state.untrackedChanges.length].join('/')).join(',')})`);
      return false;
    } catch (err) {
      this.deps.log(`deliverables: diff open failed for ${uri.fsPath}: ${err instanceof Error ? err.message : String(err)}`);
      return false;
    }
  }

  /** The thread's deliverable eye: open one delivered path by its kind. */
  async openArtifact(path: string): Promise<void> {
    await this.open(path);
  }

  /**
   * A file:line link the Web UI posted (plan file-line-range-links): resolve
   * the path against the workspace folders, stat it before anything opens,
   * then show the source with the named lines selected and centred. Every
   * extension the link whitelist admits reads as source here — md and html
   * included, the way the editor's own file view shows them; the delivery
   * command above keeps its kind routes, this path has none. The selection is the
   * highlight: VS Code's own, gone on the first click, no decoration.
   */
  async openRange(raw: unknown): Promise<void> {
    const request = fileRangeRequestOf(raw);
    if (!request) return;
    const roots = (vscode.workspace.workspaceFolders ?? []).map((folder) => folder.uri.fsPath);
    const resolved = resolveWorkspaceFile(request.path, roots, (candidate) => {
      try {
        return fs.statSync(candidate).isFile();
      } catch {
        return false;
      }
    });
    if (!resolved) {
      void vscode.window.showInformationMessage(
        vscode.l10n.t('Forebrain: no file to open at {0} in the workspace.', request.path),
      );
      return;
    }
    const document = await vscode.workspace.openTextDocument(vscode.Uri.file(resolved));
    const { startLine, endLine } = clampLineRange(request.startLine, request.endLine, document.lineCount);
    const editor = await vscode.window.showTextDocument(document, { preview: false });
    const from = new vscode.Position(startLine - 1, 0);
    const to = new vscode.Position(endLine - 1, document.lineAt(endLine - 1).text.length);
    editor.selection = new vscode.Selection(from, to);
    editor.revealRange(new vscode.Range(from, to), vscode.TextEditorRevealType.InCenter);
  }
}
