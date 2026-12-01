import * as vscode from 'vscode';
import { PANEL_COMMANDS, renderPanelHtml, renderWebviewHtml, type PanelCopy, type PanelState } from './panelHtml';

/**
 * One native webview view of the alignment contract: the chat workbench (two
 * containers, one app, shown by capability) or the Sessions list. While this
 * window has no app server it shows the connection-state document; once ready
 * it loads the built app, which reaches the app server only through the host's
 * RPC proxy. `wire` attaches that proxy and the theme push once, when the view
 * resolves.
 */
export class ChatPanel implements vscode.WebviewViewProvider {
  private view?: vscode.WebviewView;
  /** The app bundle in this view announced itself; it listens from then on. */
  private loaded = false;
  private state: PanelState = { kind: 'connecting' };
  private readonly onCommandEmitter = new vscode.EventEmitter<string>();
  readonly onCommand = this.onCommandEmitter.event;

  constructor(
    private readonly distRoot: () => vscode.Uri,
    /** Where the host writes the tool images this view shows: the second root
     *  a webview may read from, beside the bundle it loads. */
    private readonly imagesRoot: () => vscode.Uri,
    private readonly entry: 'index' | 'sessions',
    private readonly wire: (view: vscode.WebviewView) => void,
  ) {}

  resolveWebviewView(view: vscode.WebviewView): void {
    this.view = view;
    // A resolved view carries a fresh document: nothing in it is listening
    // until that page says `ready`.
    this.loaded = false;
    view.webview.options = {
      enableScripts: true,
      localResourceRoots: [this.distRoot(), this.imagesRoot()],
    };
    view.webview.html = this.html(view);
    view.webview.onDidReceiveMessage((m: unknown) => {
      const type = (m as { type?: unknown })?.type;
      const id = (m as { type?: unknown; id?: unknown })?.id;
      // The page says `ready` once its transport is installed — the moment a
      // frame posted to it can no longer be lost to a load still in flight.
      if (type === 'ready') this.loaded = true;
      if (type === 'command' && typeof id === 'string' && PANEL_COMMANDS.has(id)) {
        this.onCommandEmitter.fire(id);
      }
    });
    this.wire(view);
  }

  private html(view: vscode.WebviewView): string {
    const copy: PanelCopy = {
      starting: vscode.l10n.t('Starting Forebrain…'),
      unavailable: vscode.l10n.t('Forebrain could not start.'),
      missingBuildTitle: vscode.l10n.t('The webview build is missing. Run it once:'),
    };
    return this.state.kind === 'ready'
      ? renderWebviewHtml(view.webview, this.distRoot(), this.entry, copy)
      : renderPanelHtml(this.state, undefined, copy);
  }

  /** Whether the panel is on screen: an approval notification is only worth showing when it is not. */
  get visible(): boolean {
    return this.view?.visible ?? false;
  }

  /**
   * Whether the app in this view is up and listening. A view whose document is
   * replaced loads a new page and says `ready` again, so a state change clears
   * it here rather than leaving a stale yes.
   */
  get pageLoaded(): boolean {
    return this.loaded;
  }

  /** Replaces the document: the connection state changed, so what loads changes. */
  setState(state: PanelState): void {
    this.state = state;
    if (this.view) {
      this.loaded = false;
      this.view.webview.html = this.html(this.view);
    }
  }

  /** Pushes one frame to the live view (the workspace layout), if it is up. */
  post(message: unknown): void {
    if (this.view) void this.view.webview.postMessage(message);
  }
}