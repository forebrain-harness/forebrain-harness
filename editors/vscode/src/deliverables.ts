// What a finished turn delivered, and the one thing worth doing with it:
// opening it in the editor.
//
// A delivery is refused unless it is inside a workspace folder — except in a
// coding conversation, where every changed file, inside or outside the project
// directory, is a deliverable (owner 2026-12-15). The decision itself is
// deliverableGate.ts, which is pure and tested; this is the thin part that
// draws it.
import * as vscode from 'vscode';
import * as fs from 'node:fs';
import {
  clampLineRange,
  deliverableOpenKind,
  fileRangeRequestOf,
  openableDeliverables,
  resolveWorkspaceFile,
  shouldAnnounceDelivery,
} from './deliverableGate';
import type { DeliveredFile, SessionState } from './sessionState';

/** One row of `GET /api/chat/sessions/<id>/artifacts`. */
interface Artifact {
  readonly path: string;
  readonly title?: string;
  readonly name?: string;
}

/** The slice of `GET /api/chat/sessions/<id>` this module reads. */
interface SessionInfo {
  readonly project_type?: string;
  readonly projectType?: string;
}

export interface HttpBackendLike {
  getJson<T>(path: string): Promise<T>;
}

export interface DeliverableDeps {
  /** The REST surface of this window's app server. */
  readonly http: () => HttpBackendLike;
  readonly boundSession: () => string | undefined;
  readonly log: (line: string) => void;
}

export class Deliverables {
  /** The last run whose delivery was announced: a replay after a reconnect must not announce it twice. */
  private announced = '';
  /** Whether each session already read is a coding conversation (frozen at birth). */
  private readonly codingSessions = new Map<string, boolean>();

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
      const [openable] = this.openable(files, await this.codingSession());
      if (openable) await vscode.commands.executeCommand('revealInExplorer', vscode.Uri.file(openable.path));
    }
  }

  private openable(files: readonly DeliveredFile[], allowOutside: boolean): readonly DeliveredFile[] {
    const roots = (vscode.workspace.workspaceFolders ?? []).map((folder) => folder.uri.fsPath);
    return openableDeliverables(files, roots, allowOutside);
  }

  /**
   * Whether the bound conversation is a coding one: its deliveries may live
   * outside the workspace folders (owner 2026-12-15). A session that names no
   * type reads as coding — the engine's own default — while a type that
   * cannot be read keeps the workspace gate.
   */
  private async codingSession(): Promise<boolean> {
    const session = this.deps.boundSession();
    if (!session) return false;
    const known = this.codingSessions.get(session);
    if (known !== undefined) return known;
    try {
      const info = await this.deps
        .http()
        .getJson<SessionInfo>(`/api/chat/sessions/${encodeURIComponent(session)}`);
      const type = String(info.project_type ?? info.projectType ?? '').trim().toLowerCase();
      const coding = type === '' || type === 'coding';
      this.codingSessions.set(session, coding);
      return coding;
    } catch (err) {
      this.deps.log(
        `deliverables: session type not read for ${session}: ${err instanceof Error ? err.message : String(err)}`,
      );
      return false;
    }
  }

  private async open(path: string): Promise<void> {
    if (this.openable([{ path, title: '' }], await this.codingSession()).length === 0) {
      void vscode.window.showInformationMessage(vscode.l10n.t('Forebrain: this delivery is outside the workspace: {0}', path));
      return;
    }
    const uri = vscode.Uri.file(path);
    switch (deliverableOpenKind(path)) {
      case 'image':
        await vscode.commands.executeCommand('vscode.open', uri);
        return;
      case 'markdown':
        await vscode.commands.executeCommand('markdown.showPreview', uri);
        return;
      case 'external':
        await vscode.env.openExternal(uri);
        return;
      default:
        // A code file the agent changed: its own diff editor beside the SCM
        // entry — unchanged regions collapse there by default — and the
        // source itself in front. No git, nothing changed, or the command
        // missing just means the plain editor, which is still the file.
        try {
          await vscode.commands.executeCommand('git.openChange', uri);
        } catch {
          // fall through to the plain editor
        }
        await vscode.window.showTextDocument(uri, { preview: false });
    }
  }

  /** The thread's deliverable eye: open one delivered path by its kind. The
   *  outside-the-workspace refusal is the same gate every route here uses. */
  async openArtifact(path: string): Promise<void> {
    await this.open(path);
  }

  /**
   * A file:line link the Web UI posted (plan file-line-range-links): resolve
   * the path against the workspace folders, stat it before anything opens,
   * then show the source with the named lines selected and centred. Every
   * extension the link whitelist admits reads as source here — md and html
   * included, the way workbuddy's own editor shows them; the delivery command
   * above keeps its kind routes, this path has none. The selection is the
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