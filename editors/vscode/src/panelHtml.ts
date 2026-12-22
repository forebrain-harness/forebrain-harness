import { randomBytes } from 'node:crypto';
import * as fs from 'node:fs';
import * as path from 'node:path';

export type PanelState =
  | { kind: 'connecting' }
  /** The app server answered and this window is using it; `session` names the conversation to open, if one was asked for. */
  | { kind: 'ready'; session?: string }
  | { kind: 'unavailable'; reason: 'no-binary' | 'error'; detail: string };

/**
 * The commands the webview may ask the host to run. The connection-state
 * document offers none today: a restart happens inside the host, bounded and
 * automatic, so there is no button to press.
 */
export const PANEL_COMMANDS = new Set(['forebrain.openPluginSettings']);

/**
 * What the host pushes when a view announces itself ready: the conversation a
 * pick asked for while it loaded, or else the one the host last saw bound — so
 * a chat view that comes back after a rebuild lands on the conversation it had
 * and re-binds its stream. The Sessions view is told which row to mark. Null
 * when there is nothing to steer (a fresh chat). Pure, so the rebuild replay is
 * held to its word without a VS Code instance.
 */
export function readyFrameFor(
  entry: 'index' | 'sessions',
  pending: { chat?: string; sessions?: string },
  observed: string | undefined,
): { type: 'openSession' | 'activeSession'; sessionId: string } | null {
  const sessionId = entry === 'index' ? (pending.chat ?? observed) : (pending.sessions ?? observed);
  if (!sessionId) return null;
  return { type: entry === 'index' ? 'openSession' : 'activeSession', sessionId };
}

/**
 * How a conversation picked in the Sessions view reaches the chat view. A page
 * that is already up said `ready` when it loaded and never says it again, so
 * the frame goes out now — a pick left waiting for a second `ready` was a click
 * that visibly did nothing. A page still loading takes the pick on its own
 * `ready`, through readyFrameFor. Pure, so both doors are pinned without a VS
 * Code instance.
 */
export function pickDelivery(
  pageLoaded: boolean,
  sessionId: string,
): { post?: { type: 'openSession'; sessionId: string }; pending?: string } {
  const id = sessionId.trim();
  if (!id) return {};
  return pageLoaded ? { post: { type: 'openSession', sessionId: id } } : { pending: id };
}

const SAFE_ID = /^[0-9a-f]{64}$/;  // the nonce of this page's own script

/** The slice of a VS Code webview the loader touches. */
export interface WebviewLike {
  readonly cspSource: string;
  asWebviewUri(uri: { readonly fsPath: string }): { toString(): string };
}

/** The slice of a VS Code Uri the loader touches. */
export interface UriLike {
  readonly fsPath: string;
}

/**
 * The native app's document: one built entry's index with its asset URLs
 * rewritten to webview URIs and a CSP that allows nothing but the webview's own
 * build. `entry` names the built html — `index` (the chat workbench) or
 * `sessions`. Nothing sensitive enters this document: the app reaches the app
 * server only through the host's RPC proxy.
 */
export function renderWebviewHtml(
  webview: WebviewLike,
  distRoot: UriLike,
  entry: string = 'index',
  copy?: PanelCopy,
): string {
  let index: string;
  try {
    index = fs.readFileSync(path.join(distRoot.fsPath, `${entry}.html`), 'utf-8');
  } catch {
    return missingBuildHtml(copy);
  }
  return rewriteIndexHtml(index, webview.cspSource, webview.asWebviewUri(distRoot).toString());
}

/**
 * Pure so the tests hold it to its word: every root-relative or Vite-relative
 * `assets/…` reference gains the webview base, and the CSP names the webview
 * scheme as the only source.
 */
export function rewriteIndexHtml(html: string, cspSource: string, baseUrl: string): string {
  const withUris = html
    .split('src="/assets/').join(`src="${baseUrl}/assets/`)
    .split('href="/assets/').join(`href="${baseUrl}/assets/`)
    .split('src="./assets/').join(`src="${baseUrl}/assets/`)
    .split('href="./assets/').join(`href="${baseUrl}/assets/`);
  const csp =
    `<meta http-equiv="Content-Security-Policy" content="default-src 'none'; ` +
    `script-src ${cspSource}; style-src ${cspSource} 'unsafe-inline'; img-src ${cspSource} data: blob:; font-src ${cspSource}">`;
  return withUris.includes('<head>') ? withUris.replace('<head>', `<head>${csp}`) : `${csp}${withUris}`;
}

/** What a panel shows when nobody ran the webview build yet. */
export function missingBuildHtml(copy: PanelCopy = DEFAULT_COPY): string {
  return `<html><body><p>${copy.missingBuildTitle}</p>` +
    '<pre>cd frontend &amp;&amp; corepack pnpm --filter @forebrain/vscode-webview build</pre></body></html>';
}

/**
 * The connection-state document: what the panel shows while this window has no
 * app server to talk to yet. It carries nothing sensitive and loads no app;
 * the host re-renders it once the child comes up.
 */
export function renderPanelHtml(
  state: PanelState,
  nonce: string = randomBytes(32).toString('hex'),
  copy: PanelCopy = DEFAULT_COPY,
): string {
  if (!SAFE_ID.test(nonce)) throw new Error('panel nonce must be 64 hex characters');
  return `<!DOCTYPE html>
<html lang="en"><head><meta charset="UTF-8">
<meta name="viewport" content="width=device-width, initial-scale=1.0">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'; script-src 'nonce-${nonce}';">
<title>Forebrain</title></head>
<body>${statusBody(state, copy)}
<script nonce="${nonce}">${panelScript()}</script>
</body></html>`;
}

function escapeHtml(text: string): string {
  return text
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;');
}

// VS Code's own theme variables, so the panel matches the editor it lives in.
const STYLE = `html,body{margin:0;height:100%;background:var(--vscode-panel-background);color:var(--vscode-foreground);font-family:var(--vscode-font-family);font-size:var(--vscode-font-size)}
#status{box-sizing:border-box;padding:1.5em;height:100%;display:flex;flex-direction:column;gap:.75em;justify-content:center}
#status h1{font-size:1em;margin:0;font-weight:600}
#status p{margin:0;color:var(--vscode-descriptionForeground);line-height:1.5}
#status button{align-self:flex-start;border:0;border-radius:2px;padding:.45em 1em;cursor:pointer;background:var(--vscode-button-background);color:var(--vscode-button-foreground);font-family:inherit;font-size:inherit}
#status button:hover{background:var(--vscode-button-hoverBackground,var(--vscode-button-background))}`;

interface Button {
  readonly label: string;
  readonly command: string;
}

interface Copy {
  readonly headline: string;
  readonly buttons: readonly Button[];
}

/** The connection document's reader-facing words, in the language the host speaks. */
export interface PanelCopy {
  readonly starting: string;
  readonly unavailable: string;
  readonly missingBuildTitle: string;
}

/** The English the document shipped with: the default keeps existing callers and tests unchanged. */
const DEFAULT_COPY: PanelCopy = {
  starting: 'Starting Forebrain…',
  unavailable: 'Forebrain could not start.',
  missingBuildTitle: 'The webview build is missing. Run it once:',
};

function copyFor(state: PanelState, copy: PanelCopy): Copy {
  if (state.kind === 'connecting') return { headline: copy.starting, buttons: [] };
  if (state.kind === 'ready') return { headline: '', buttons: [] };
  // No buttons: the host restarts the app server itself, a bounded number of
  // times, and nothing here tells the reader to start anything by hand.
  return { headline: copy.unavailable, buttons: [] };
}

function statusBody(state: PanelState, copy: PanelCopy): string {
  const view = copyFor(state, copy);
  const detail = state.kind === 'unavailable' ? `<p>${escapeHtml(state.detail)}</p>` : '';
  const buttons = view.buttons
    .map((b) => `<button data-command="${b.command}">${b.label}</button>`)
    .join('');
  const reason = state.kind === 'unavailable' ? state.reason : state.kind;
  return `<style>${STYLE}</style>
<div id="status" class="${reason}">
<h1>${view.headline}</h1>${detail}${buttons}
</div>`;
}

// The only script the state document runs: forward a whitelisted button to the
// host, and announce the page so a pick made while it loaded goes out now. It
// never sees the token.
function panelScript(): string {
  return `const vscode = acquireVsCodeApi();
for (const b of document.querySelectorAll('button[data-command]')) {
  b.addEventListener('click', () => vscode.postMessage({ type: 'command', id: b.dataset.command }));
}
vscode.postMessage({ type: 'ready' });`;
}