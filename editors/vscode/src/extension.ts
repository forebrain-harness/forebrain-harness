import * as vscode from 'vscode';
import { createHash } from 'node:crypto';
import { readFileSync } from 'node:fs';
import path from 'node:path';
import { ChatPanel } from './panel';
import { pickDelivery, readyFrameFor, renderWebviewHtml, type PanelState } from './panelHtml';
import { binaryCandidates, readAppServerConfig } from './config';
import { AppServerLink, childEnv, httpBackend } from './appServer';
import { workspaceRootOf } from './workspaceRoot';
import { CONVERSATION_VIEW_TYPE, conversationUriText, reviewDestination, sessionIdOf } from './conversationSurface';
import { SETTINGS_VIEW_TYPE, settingsCountOf, settingsPageOf, settingsUriText, type SettingsPage } from './settingsSurface';
import { EMPTY_SESSION_STATE, reduceSessionMessage, reconcilePending, shouldNotifyRunEnd, type RunEnd, type SessionState } from './sessionState';
import { SessionSocket, type ServerMessage } from './sessionSocket';
import { StatusBar } from './statusBar';
import { Approvals } from './approvals';
import { Deliverables } from './deliverables';
import { ForebrainCommands } from './commands';
import { WebviewRpc } from './webviewRpc';
import { openableExternalUrl } from './openExternalUrl';
import { registerChatParticipant } from './chatParticipant';

// Module level so that `deactivate` can reach them: the subscription below
// disposes them too, but a shutdown closes the socket rather than racing it.
let link: AppServerLink | undefined;
let socket: SessionSocket | undefined;
/** The host socket's link state: what the status bar's "not connected" reads. */
let linkUp = false;
/**
 * Bumped whenever the host socket is torn down or rebuilt, so an `open()` still
 * in flight from a previous generation cannot bind a socket that is no longer
 * the live one.
 */
let socketGeneration = 0;
/** The home the live child was started with; '' when it runs the core's default. */
let runningHome = '';

/** The answer for an image the panel cannot show: no address either way. */
const NO_IMAGE = { src: '', fileUri: '' } as const;

/** One image's ceiling: past this it is a file, not a preview. The raw route
 *  refuses long before it (twice the largest image part the engine reads); this
 *  is the panel's own backstop, so nothing oversized is ever written. */
const MAX_IMAGE_BYTES = 32 * 1024 * 1024;

/** The image directory stays bounded: the newest 256 files, at most 512 MiB. */
const MAX_IMAGE_FILES = 256;
const MAX_IMAGE_DIR_BYTES = 512 * 1024 * 1024;

/**
 * What this extension hands out once it is active: the three facts an
 * integration run or another extension can ask the window about itself. It is
 * read-only — nothing here changes a conversation, it reports the one the chat
 * page says it is showing — except `openSession`, which is the same call the
 * Sessions view's pick makes, so a test drives the path the reader drives.
 */
export interface ForebrainExtensionApi {
  /** The conversation the chat page last reported it is showing, '' for none. */
  activeSession: () => string;
  /** Whether the chat page is up and listening (it has sent `ready`). */
  chatReady: () => boolean;
  /** Hands the chat view a conversation, as a pick in the Sessions view does. */
  openSession: (sessionId: string) => Promise<void>;
  /** The home the running core was started in; '' when it runs `~/.forebrain`. */
  home: () => string;
}

/**
 * The secondary sidebar became a public contribution point in 1.106 (1.105
 * still gated it behind a proposed-API check). Below that the chat view falls
 * back to the activity bar — the same capability key the manifest's `when`
 * clauses read, so exactly one of the two chat containers is ever shown.
 */
function supportsSecondarySidebar(): boolean {
  const [major, minor] = vscode.version.split('.').map((part) => Number.parseInt(part, 10));
  if (!Number.isFinite(major) || !Number.isFinite(minor)) return false;
  return major > 1 || (major === 1 && minor >= 106);
}

export async function activate(context: vscode.ExtensionContext): Promise<ForebrainExtensionApi> {
  const output = vscode.window.createOutputChannel('Forebrain');
  const log = (line: string) => output.appendLine(`${new Date().toISOString()} ${line}`);

  const secondary = supportsSecondarySidebar();
  await vscode.commands.executeCommand('setContext', 'forebrain.doesNotSupportSecondarySidebar', !secondary);
  await vscode.commands.executeCommand('setContext', 'forebrain.sessionsListEnabled', true);
  // Focus follows the capability, never visibility: the chat view that exists
  // on this VS Code is the one the command opens.
  const chatViewId = secondary ? 'forebrain.chatSecondary' : 'forebrain.chatSidebar';
  const focusChat = () => void vscode.commands.executeCommand(`${chatViewId}.focus`);

  /** The conversation the webview last bound — the panel's current session. */
  let observed: string | undefined;
  const statusBar = new StatusBar(() => socket?.boundSession ?? observed, `${chatViewId}.focus`);
  // The fold of everything the host socket receives: one state, the surfaces.
  const state: { current: SessionState } = { current: EMPTY_SESSION_STATE };

  /** The last run end announced natively: a reconnect's replay must not announce it again. */
  let notifiedRunEnd = '';

  /** The doorway for a run that ended badly: the panel may be off screen, and
   *  the status bar alone cannot say whether a turn finished or broke. */
  const announceRunEnd = async (end: RunEnd): Promise<void> => {
    const headline =
      end.op === 'run_cancelled'
        ? vscode.l10n.t('Forebrain: the run was cancelled.')
        : vscode.l10n.t('Forebrain: the run failed.');
    const openPanel = vscode.l10n.t('Open panel');
    const choice = await vscode.window.showWarningMessage(end.error ? `${headline}\n${end.error}` : headline, openPanel);
    if (choice === openPanel) focusChat();
  };

  const reflect = (previous: SessionState, next: SessionState): void => {
    statusBar.update(next, linkUp);
    approvals.onState(previous, next, chatPanel.visible);
    deliverables.onRunEnd(previous, next);
    const end = next.lastRunEnd;
    if (end && shouldNotifyRunEnd(previous, next, notifiedRunEnd, chatPanel.visible)) {
      notifiedRunEnd = end.runId;
      void announceRunEnd(end);
    }
  };

  /** A different conversation: the old one's approvals do not belong to it. */
  const reset = (): void => {
    const previous = state.current;
    state.current = EMPTY_SESSION_STATE;
    reflect(previous, state.current);
  };

  /** The live link, for the calls that can only run while it exists. */
  const requireLink = (): AppServerLink => {
    if (!link) throw new Error('the app server is not connected');
    return link;
  };

  const listener = (msg: ServerMessage): void => {
    const previous = state.current;
    state.current = reduceSessionMessage(state.current, msg);
    if (state.current !== previous) reflect(previous, state.current);
  };

  const approvals = new Approvals({
    http: () => httpBackend(requireLink()),
    boundSession: () => socket?.boundSession,
    notificationsEnabled: () => vscode.workspace.getConfiguration('forebrain').get<boolean>('approvalNotifications', true),
    focusPanel: focusChat,
    reconciled: (pendingIds) => {
      const previous = state.current;
      state.current = reconcilePending(state.current, pendingIds);
      if (state.current !== previous) reflect(previous, state.current);
    },
    log,
    l10n: { t: (source, ...args) => vscode.l10n.t(source, ...(args as (string | number | boolean)[])) },
    notify: {
      warning: async (message, ...items) => vscode.window.showWarningMessage(message, ...items),
      information: async (message, ...items) => vscode.window.showInformationMessage(message, ...items),
      error: async (message) => {
        void vscode.window.showErrorMessage(message);
      },
    },
    pick: async (items, placeHolder) =>
      (
        await vscode.window.showQuickPick(
          items.map((item) => ({ label: item.label })),
          { placeHolder },
        )
      )?.label,
  });

  const deliverables = new Deliverables({ http: () => httpBackend(requireLink()), boundSession: () => socket?.boundSession, log });

  const commands = new ForebrainCommands({
    workspaceState: context.workspaceState,
    connected: () => Boolean(link?.isReady),
    http: () => httpBackend(requireLink()),
    observedSession: () => observed,
    showSession: async (id) => {
      if (!link?.isReady) throw new Error(vscode.l10n.t('the panel is not connected'));
      setPanelState({ kind: 'ready', session: id });
    },
    startTurn: async (sessionId, content) => {
      if (!socket) throw new Error(vscode.l10n.t('the app server link is not up'));
      if (socket.boundSession !== sessionId) await socket.bind(sessionId, 0);
      return socket.startRun(sessionId, content);
    },
    focusPanel: focusChat,
    log,
  });

  const onConnectionState = (panelState: PanelState): void => {
    if (panelState.kind === 'ready' && !socket && link) {
      const session = new SessionSocket({
        server: link,
        log,
        listener,
        onLink: (up) => {
          linkUp = up;
          statusBar.update(state.current, up);
        },
      });
      socket = session;
      // A new socket knows no session: the fallback bind is the only thing that
      // can put it on the conversation the panel is showing.
      const generation = ++socketGeneration;
      void session
        .open()
        .then(async () => {
          // The socket was torn down (or replaced) while `open()` was in flight:
          // binding it would put frames on a link the host no longer reads.
          if (generation !== socketGeneration || socket !== session) return;
          if (observed !== undefined && session.boundSession !== observed) await session.bind(observed, 0);
        })
        .catch((err: unknown) => log(`session socket: ${err instanceof Error ? err.message : String(err)}`));
      return;
    }
    if (panelState.kind !== 'ready' && socket) {
      const closing = socket;
      ++socketGeneration;
      socket = undefined;
      linkUp = false;
      reset();
      void closing.close();
    }
  };

  // The three views of the alignment contract: the chat workbench in two
  // containers (one app, shown by capability) and the Sessions list. Each holds
  // its own RPC dispatcher; the host socket follows whichever conversation the
  // chat view binds.
  const distRoot = () => vscode.Uri.joinPath(context.extensionUri, 'webview', 'dist');
  /** A session a view asked for while the target view was still loading: the
   *  webview announces itself with a `ready` frame, and the pending pick goes
   *  out then. A rebuild lands on the conversation it had. */
  const pendingSession: { chat?: string; sessions?: string } = {};
  const pushThemeTo = (webview: vscode.Webview): void => {
    const kind = vscode.window.activeColorTheme.kind;
    void webview.postMessage({
      type: 'theme',
      dark: kind === vscode.ColorThemeKind.Dark || kind === vscode.ColorThemeKind.HighContrast,
    });
  };

  // A runtime toggle over the queue setting: the setting is the default, this
  // is a switch for the running window (codex's follow-up queue vs steer).
  let followUpOverride: 'steer' | 'queue' | null = null;

  /** The window's layout: the folders, the directory they run in, and the two
   *  composer settings the panel reads from this install. */
  /** How many settings this extension contributes, for the settings tree's
   *  「扩展设置（N）」: read once from this extension's own manifest, so a
   *  setting a later plan adds is counted without editing the page. */
  const settingsCount = settingsCountOf(
    JSON.parse(readFileSync(vscode.Uri.joinPath(context.extensionUri, 'package.json').fsPath, 'utf-8')),
  );
  const workspaceFrame = (): {
    type: 'workspace'
    folders: string[]
    root?: string
    settings: {
      followUpQueueMode: 'steer' | 'queue'
      composerEnterBehavior: 'send' | 'newline'
      settingsCount: number
    }
  } => {
    const folders = (vscode.workspace.workspaceFolders ?? []).map((folder) => folder.uri.fsPath);
    const config = vscode.workspace.getConfiguration('forebrain');
    return {
      type: 'workspace',
      folders,
      root: workspaceRootOf({ folders, workspaceFile: vscode.workspace.workspaceFile?.fsPath }),
      settings: {
        followUpQueueMode: followUpOverride ?? (config.get<string>('followUpQueueMode', 'steer') === 'queue' ? 'queue' : 'steer'),
        composerEnterBehavior: config.get<string>('composerEnterBehavior', 'send') === 'newline' ? 'newline' : 'send',
        settingsCount,
      },
    };
  };
  const pushWorkspaceTo = (webview: vscode.Webview): void => {
    void webview.postMessage(workspaceFrame());
  };
  /** The webview's language override; empty means the app follows VS Code. */
  const pushLocaleTo = (webview: vscode.Webview): void => {
    const locale = vscode.workspace.getConfiguration('forebrain').get<string>('localeOverride', '').trim();
    void webview.postMessage({ type: 'locale', locale });
  };

  const setPanelState = (panelState: PanelState): void => {
    chatPanel.setState(panelState);
    sessionsPanel.setState(panelState);
    onConnectionState(panelState);
  };

  /** The tool images this window shows, beside its own storage: the one
   *  directory a `file:` address from the panel may name, and the host's own
   *  writes are what fill it. */
  const imagesRoot = (): vscode.Uri => vscode.Uri.joinPath(context.globalStorageUri, 'images');
  /** What this host wrote and may therefore open: the guard's only source. */
  const writtenImages = new Set<string>();

  /**
   * Writes one image beside the host's storage under its content hash — the
   * same image asked for twice is written once — and answers its address. The
   * name keeps the extension the reader's file had, so the OS opener hands it
   * to the right application.
   */
  const writeImage = async (bytes: Buffer, sourcePath: string): Promise<vscode.Uri> => {
    const dir = imagesRoot();
    await vscode.workspace.fs.createDirectory(dir);
    const digest = createHash('sha256').update(bytes).digest('hex').slice(0, 16);
    const ext = path.extname(sourcePath).toLowerCase().replace(/[^.a-z0-9]/g, '').slice(0, 8);
    const file = vscode.Uri.joinPath(dir, `${digest}${ext}`);
    // Ours from here on: a file already on disk carries the same bytes the
    // hash names, and a write that fails below is only a missing preview.
    writtenImages.add(file.fsPath);
    try {
      await vscode.workspace.fs.stat(file);
    } catch {
      await vscode.workspace.fs.writeFile(file, bytes);
      await pruneImages().catch((err: unknown) => {
        log(`images: trimming ${dir.fsPath} failed: ${err instanceof Error ? err.message : String(err)}`);
      });
    }
    return file;
  };

  /** Keeps the image directory bounded — newest first, 256 files and 512 MiB.
   *  A file dropped here leaves the openable set with it. */
  const pruneImages = async (): Promise<void> => {
    const dir = imagesRoot();
    const files: { uri: vscode.Uri; mtime: number; size: number }[] = [];
    for (const [name] of await vscode.workspace.fs.readDirectory(dir)) {
      const uri = vscode.Uri.joinPath(dir, name);
      try {
        const st = await vscode.workspace.fs.stat(uri);
        if ((st.type & vscode.FileType.File) === 0) continue;
        files.push({ uri, mtime: st.mtime, size: st.size });
      } catch {
        continue;
      }
    }
    files.sort((a, b) => b.mtime - a.mtime);
    let total = 0;
    for (let index = 0; index < files.length; index += 1) {
      total += files[index].size;
      // The file just written is the newest: it is never the one thrown away.
      if (index === 0 || (index < MAX_IMAGE_FILES && total <= MAX_IMAGE_DIR_BYTES)) continue;
      try {
        await vscode.workspace.fs.delete(files[index].uri, { useTrash: false });
      } catch {
        continue;
      }
      writtenImages.delete(files[index].uri.fsPath);
    }
  };

  /**
   * One tool image, end to end: the bytes come over this host's own app-server
   * link (`GET /api/workspace/file/raw`, base64 because JSON-RPC has no bytes
   * of its own), the host writes them and answers the two addresses the panel
   * needs — `src` for `<img>`, `fileUri` for the OS opener. An empty `src` says
   * the panel cannot show it; the reader sees one short line instead of a
   * broken picture. Nothing here throws to the webview.
   */
  const loadImageFor = async (
    webview: vscode.Webview,
    imagePath: string,
    scope: { sessionId?: string; projectId?: string },
  ): Promise<{ src: string; fileUri: string }> => {
    const query = new URLSearchParams({ path: imagePath });
    if (scope.sessionId) query.set('session_id', scope.sessionId);
    if (scope.projectId) query.set('project_id', scope.projectId);
    let reply: { status: number; body: string };
    try {
      reply = await requireLink().request<{ status: number; body: string }>('http', {
        method: 'GET',
        path: `/api/workspace/file/raw?${query.toString()}`,
        headers: {},
        binary: true,
      });
    } catch (err) {
      log(`image ${imagePath}: reading it failed: ${err instanceof Error ? err.message : String(err)}`);
      return NO_IMAGE;
    }
    if (reply.status < 200 || reply.status >= 300) {
      log(`image ${imagePath}: the raw route answered ${reply.status}`);
      return NO_IMAGE;
    }
    const bytes = Buffer.from(String(reply.body ?? ''), 'base64');
    if (bytes.byteLength === 0) return NO_IMAGE;
    if (bytes.byteLength > MAX_IMAGE_BYTES) {
      log(`image ${imagePath}: ${bytes.byteLength} bytes is past the ${MAX_IMAGE_BYTES}-byte ceiling`);
      return NO_IMAGE;
    }
    try {
      const file = await writeImage(bytes, imagePath);
      return { src: webview.asWebviewUri(file).toString(), fileUri: file.toString() };
    } catch (err) {
      log(`image ${imagePath}: writing it failed: ${err instanceof Error ? err.message : String(err)}`);
      return NO_IMAGE;
    }
  };

  /** The RPC dependencies every surface (sidebar views and editor tabs) shares.
   *  `webview` is the surface it serves: the image bridge builds addresses for
   *  exactly that webview. */
  const rpcDepsFor = (
    post: (message: unknown) => void,
    webview: vscode.Webview,
  ): ConstructorParameters<typeof WebviewRpc>[0] => ({
      post,
      server: () => requireLink(),
      log,
      workspaceRoots: () => (vscode.workspace.workspaceFolders ?? []).map((folder) => folder.uri.fsPath),
      workspaceTrusted: () => vscode.workspace.isTrusted,
      trustSet: async (root, trusted) => {
        await httpBackend(requireLink()).postJson('/api/host/trust', { path: root, trusted });
      },
      showWarningModal: async (message, detail, confirmLabel, cancelLabel) =>
        vscode.window.showWarningMessage(message, { modal: true, detail }, confirmLabel, cancelLabel),
      bindSession: async (sessionId) => {
        // The webview bound a conversation: the host socket follows it there.
        observed = sessionId;
        reset();
        const current = socket;
        if (current && current.boundSession !== sessionId) await current.bind(sessionId, 0);
      },
      openChatSession: openChatSessionInHost,
      reportActiveSession: async (sessionId) => {
        pendingSession.sessions = sessionId;
        void vscode.commands.executeCommand('forebrain.sessionsList.focus');
      },
      openDeliverable: async (path) => {
        await deliverables.openArtifact(path);
      },
      openPlanDoc: async (path) => {
        const uri = vscode.Uri.file(path);
        if (path.toLowerCase().endsWith('.md')) {
          await vscode.commands.executeCommand('markdown.showPreview', uri);
        } else {
          await vscode.window.showTextDocument(uri, { preview: false });
        }
      },
      openFileRange: (request) => deliverables.openRange(request),
      // An empty window picks a folder: it opens in THIS window. A window that
      // already has folders is never replaced.
      openWorkspaceFolder: async (root) => {
        if ((vscode.workspace.workspaceFolders ?? []).length > 0) return;
        await vscode.commands.executeCommand('vscode.openFolder', vscode.Uri.file(root), { forceReuseWindow: true });
      },
      // A page the reader has to see outside VS Code — an OAuth approval, a
      // key console. Only an absolute https address leaves this window, or a
      // file this host wrote for the panel to look at; a failing open is an
      // answer the panel can show, never an exception.
      openExternal: async (url) => {
        const openable = openableExternalUrl(url, writtenImages);
        if (!('url' in openable)) {
          log(`webview rpc: refusing to open ${JSON.stringify(url).slice(0, 120)} (${openable.reason})`);
          return { opened: false, reason: openable.reason };
        }
        try {
          await vscode.env.openExternal(vscode.Uri.parse(openable.url));
        } catch (err) {
          log(`webview rpc: opening ${openable.url} failed: ${err instanceof Error ? err.message : String(err)}`);
          return { opened: false, reason: 'failed' };
        }
        return { opened: true };
      },
      openSettingsTab: (page) => openSettingsTab(page),
      loadWorkspaceImage: (imagePath, scope) => loadImageFor(webview, imagePath, scope),
    });

  const wireView = (view: vscode.WebviewView, entry: 'index' | 'sessions'): void => {
    const rpc = new WebviewRpc(rpcDepsFor((message) => void view.webview.postMessage(message), view.webview));
    view.webview.onDidReceiveMessage((m: unknown) => {
      // The app announces itself once its transport is installed; anything a
      // view asked for while it loaded goes out now — and the chat view that
      // comes back after a rebuild lands on the conversation it had, so the
      // re-bind and the history reload replay the snapshot.
      if ((m as { type?: unknown })?.type === 'ready') {
        // The app is listening now: push the theme again (the resolve-time push
        // races the bundle load) and hand it the conversation it had.
        pushThemeTo(view.webview);
        const frame = readyFrameFor(entry, pendingSession, observed);
        if (frame) {
          if (entry === 'index') pendingSession.chat = undefined;
          else pendingSession.sessions = undefined;
          void view.webview.postMessage(frame);
        }
      }
      rpc.onMessage(m);
    });
    const themeSubscription = vscode.window.onDidChangeActiveColorTheme(() => pushThemeTo(view.webview));
    view.onDidDispose(() => {
      rpc.dispose();
      themeSubscription.dispose();
    });
    context.subscriptions.push(themeSubscription);
    pushThemeTo(view.webview);
    void vscode.commands.executeCommand('setContext', 'forebrain.panelVisible', true);
    // The app binds its project pill to this window's layout before anything else.
    pushWorkspaceTo(view.webview);
    pushLocaleTo(view.webview);
  };

  const chatPanel = new ChatPanel(distRoot, imagesRoot, 'index', (view) => wireView(view, 'index'));
  const sessionsPanel = new ChatPanel(distRoot, imagesRoot, 'sessions', (view) => wireView(view, 'sessions'));

  /** A conversation tab is the same workbench in a custom editor; its document
   *  carries only the session id. */
  class ConversationDocument implements vscode.CustomDocument {
    constructor(readonly uri: vscode.Uri) {}
    dispose(): void {}
  }
  const conversationEditor: vscode.CustomReadonlyEditorProvider<ConversationDocument> = {
    openCustomDocument(uri) {
      return new ConversationDocument(uri);
    },
    resolveCustomEditor(document, panel): void {
      // The tab loads the same bundle the views do, and the images this host
      // writes for it: without both roots the page could read neither.
      panel.webview.options = {
        enableScripts: true,
        localResourceRoots: [distRoot(), imagesRoot()],
      };
      const rpc = new WebviewRpc(rpcDepsFor((message) => void panel.webview.postMessage(message), panel.webview));
      panel.webview.html = renderWebviewHtml(panel.webview, distRoot(), 'index');
      pushThemeTo(panel.webview);
      pushWorkspaceTo(panel.webview);
      pushLocaleTo(panel.webview);
      const sessionId = sessionIdOf(document.uri);
      if (sessionId) void panel.webview.postMessage({ type: 'openSession', sessionId });
      panel.webview.onDidReceiveMessage((m: unknown) => rpc.onMessage(m));
      panel.onDidDispose(() => rpc.dispose());
    },
  };
  const openConversation = async (sessionId?: string): Promise<void> => {
    const id = String(sessionId ?? '').trim();
    if (!id) return;
    await vscode.commands.executeCommand('vscode.openWith', vscode.Uri.parse(conversationUriText(id)), CONVERSATION_VIEW_TYPE);
  };

  /** The settings pages in an editor tab (plan 422): the same models page the
   *  sidebar draws, widened — a rail on the left, one model per row on the
   *  right. Its document carries only which page to draw. */
  class SettingsDocument implements vscode.CustomDocument {
    constructor(readonly uri: vscode.Uri) {}
    dispose(): void {}
  }
  const settingsEditor: vscode.CustomReadonlyEditorProvider<SettingsDocument> = {
    openCustomDocument(uri) {
      return new SettingsDocument(uri);
    },
    resolveCustomEditor(document, panel): void {
      panel.webview.options = {
        enableScripts: true,
        localResourceRoots: [distRoot(), imagesRoot()],
      };
      const rpc = new WebviewRpc(rpcDepsFor((message) => void panel.webview.postMessage(message), panel.webview));
      panel.webview.html = renderWebviewHtml(panel.webview, distRoot(), 'index');
      const page = settingsPageOf(document.uri);
      const pushPage = (): void => void panel.webview.postMessage({ type: 'openSettings', page });
      pushThemeTo(panel.webview);
      pushWorkspaceTo(panel.webview);
      pushLocaleTo(panel.webview);
      pushPage();
      panel.webview.onDidReceiveMessage((m: unknown) => {
        // The page announces itself once its transport is installed: the theme
        // and the page it was opened on go out again, because the resolve-time
        // pushes raced the bundle load.
        if ((m as { type?: unknown })?.type === 'ready') {
          pushThemeTo(panel.webview);
          pushWorkspaceTo(panel.webview);
          pushLocaleTo(panel.webview);
          pushPage();
          return;
        }
        rpc.onMessage(m);
      });
      panel.onDidDispose(() => rpc.dispose());
    },
  };
  /** Opens one settings page in the editor area; the palette entry and the
   *  panel's own 「在编辑器页签打开」 both come through here. */
  const openSettingsTab = async (page: SettingsPage): Promise<void> => {
    await vscode.commands.executeCommand('vscode.openWith', vscode.Uri.parse(settingsUriText(page)), SETTINGS_VIEW_TYPE);
  };
  /** /review: inline keeps the chat, separate opens its own editor tab. */
  const startReview = async (): Promise<void> => {
    const config = vscode.workspace.getConfiguration('forebrain');
    const delivery = config.get<string>('reviewDelivery', 'inline') === 'separate' ? 'separate' : 'inline';
    const root = workspaceFrame().root ?? '';
    try {
      const created = await httpBackend(requireLink()).postJson<{ id: string }>('/api/chat/sessions', {
        title: '评审',
        ...(root ? { folder: root } : {}),
      });
      const destination = reviewDestination(delivery, created.id);
      if (destination.kind === 'separate') {
        await vscode.commands.executeCommand('vscode.openWith', vscode.Uri.parse(conversationUriText(created.id)), CONVERSATION_VIEW_TYPE);
        return;
      }
      focusChat();
      chatPanel.post({ type: 'openSession', sessionId: created.id });
    } catch (err) {
      log(`review: ${err instanceof Error ? err.message : String(err)}`);
    }
  };

  /**
   * A conversation picked for the chat view. A page that is up takes it now
   * (it never says `ready` twice); one still loading keeps the pick for its own
   * `ready`. Once the page takes it, it reports the conversation back through
   * `reportActiveSession`, so a reload lands where the reader was rather than
   * on a stale pick.
   */
  async function openChatSessionInHost(sessionId: string): Promise<void> {
    focusChat();
    if (!sessionId) return;
    const plan = pickDelivery(chatPanel.pageLoaded, sessionId);
    if (plan.post) chatPanel.post(plan.post);
    else if (plan.pending) pendingSession.chat = plan.pending;
  }

  const boot = async (): Promise<void> => {
    if (link) return; // still the in-flight guard: a second boot must not spawn a second child
    // Declared outside the try so the catch can clear a link whose start failed;
    // leaving it would make every later boot return here and the panel stuck.
    let server: AppServerLink | undefined;
    try {
      const config = readAppServerConfig(vscode.workspace.getConfiguration('forebrain'));
      const candidates = binaryCandidates(config.binaryPath, context.extension.extensionPath, process.platform, process.arch, process.env);
      server = new AppServerLink(candidates, log, childEnv(config.home));
      link = server;
      runningHome = config.home;
      server.onState(setPanelState);
      await server.start();
    } catch (err) {
      if (link === server) link = undefined;
      // Through the same door as every other state: a link left half-started
      // here would keep a socket retrying against nothing.
      log(`startup failed: ${err instanceof Error ? err.message : String(err)}`);
      setPanelState({ kind: 'unavailable', reason: 'error', detail: err instanceof Error ? err.message : String(err) });
    }
  };

  context.subscriptions.push(
    output,
    statusBar,
    approvals,
    vscode.window.registerWebviewViewProvider('forebrain.chatSidebar', chatPanel, { webviewOptions: { retainContextWhenHidden: true } }),
    vscode.window.registerWebviewViewProvider('forebrain.chatSecondary', chatPanel, { webviewOptions: { retainContextWhenHidden: true } }),
    vscode.window.registerWebviewViewProvider('forebrain.sessionsList', sessionsPanel, { webviewOptions: { retainContextWhenHidden: true } }),
    vscode.commands.registerCommand('forebrain.openPanel', focusChat),
    vscode.commands.registerCommand('forebrain.newChat', () => {
      focusChat();
      chatPanel.post({ type: 'newChat' });
    }),
    vscode.window.registerCustomEditorProvider(CONVERSATION_VIEW_TYPE, conversationEditor, {
      webviewOptions: { enableFindWidget: false, retainContextWhenHidden: true },
    }),
    vscode.commands.registerCommand('forebrain.openConversation', (sessionId?: string) => openConversation(sessionId)),
    vscode.window.registerCustomEditorProvider(SETTINGS_VIEW_TYPE, settingsEditor, {
      webviewOptions: { enableFindWidget: false, retainContextWhenHidden: true },
    }),
    vscode.commands.registerCommand('forebrain.manageModels', () => openSettingsTab('models')),
    vscode.commands.registerCommand('forebrain.startReview', () => startReview()),
    vscode.commands.registerCommand('forebrain.toggleFollowUpQueue', () => {
      const current = workspaceFrame().settings.followUpQueueMode;
      followUpOverride = current === 'queue' ? 'steer' : 'queue';
      chatPanel.post(workspaceFrame());
      sessionsPanel.post(workspaceFrame());
    }),
    // Opened from the connection-state document or the app: the plugin's own
    // settings page in VS Code, never a browser surface.
    vscode.commands.registerCommand('forebrain.openPluginSettings', () => {
      void vscode.commands.executeCommand('workbench.action.openSettings', 'forebrain');
    }),
    vscode.commands.registerCommand('forebrain.addToThreadSelection', () => commands.askAboutSelection()),
    vscode.commands.registerCommand('forebrain.addFileToThread', (uri?: vscode.Uri) => commands.askAboutFile(uri)),
    vscode.commands.registerCommand('forebrain.openDeliveredFile', () => deliverables.openDeliveredFile()),
    vscode.workspace.onDidChangeWorkspaceFolders(() => {
      // A folder added or removed changes the directory a conversation runs in;
      // both views re-bind their pill from the same frame.
      const frame = workspaceFrame();
      chatPanel.post(frame);
      sessionsPanel.post(frame);
    }),
    vscode.workspace.onDidChangeConfiguration((e) => {
      // A different binary or a different home needs a fresh child: the core
      // reads its home once, when it starts, exactly as `forebrain --home` does.
      if (!e.affectsConfiguration('forebrain.binaryPath') && !e.affectsConfiguration('forebrain.home')) return;
      // A different binary needs a fresh child; the old one may still be
      // running, so it is disposed, not dropped.
      const previous = link;
      const previousSocket = socket;
      link = undefined;
      socket = undefined;
      linkUp = false;
      void (async () => {
        // Close the old socket before the link it rides is disposed: dropping
        // the reference alone leaves its subscriptions folding frames on a link
        // that is about to die.
        await previousSocket?.close();
        await previous?.dispose();
        await boot();
      })();
    }),
    chatPanel.onCommand((id) => void vscode.commands.executeCommand(id)),
    sessionsPanel.onCommand((id) => void vscode.commands.executeCommand(id)),
    {
      dispose: () => {
        void socket?.close();
        socket = undefined;
        linkUp = false;
        void link?.dispose();
      },
    },
  );
  // Before the first event arrives: the status bar needs its first line.
  statusBar.update(state.current, false);
  // Plan 410 spike: the native Chat participant. Experimental echo only; see
  // chatParticipant.ts for what it does not do and how to turn it off.
  registerChatParticipant(context);
  await boot();
  if (vscode.workspace.getConfiguration('forebrain').get<boolean>('openOnStartup', true)) {
    void focusChat();
  }
  return {
    activeSession: () => String(pendingSession.sessions ?? ''),
    chatReady: () => chatPanel.pageLoaded,
    openSession: openChatSessionInHost,
    home: () => runningHome,
  };
}

export async function deactivate(): Promise<void> {
  await socket?.close();
  socket = undefined;
  linkUp = false;
  await link?.dispose();
  link = undefined;
}
