# Forebrain for VS Code

The native Forebrain chat workbench in VS Code's side bar, plus a Sessions view and a thin native
layer (status bar, approval notifications, editor-to-chat commands, delivered files).

## What it is

The panel runs the same Vue components the Forebrain harness UI runs — the conversation thread, the
composer, approval cards, diffs, subagent and peer drawers, plan mode, `user_interaction` question
cards, the `session_todo` checklist, the workbench column — assembled into a workbench shaped for the
side bar.

Every window owns its own **app server**: the extension spawns `forebrain app-server` as a child and
speaks framed JSON-RPC to it over stdio. There is no service to discover, no origin to configure and
no token: the parent/child pipe is local trust. Closing the window ends the process.

Three views make up the alignment contract:

- **Forebrain** (chat) in the Secondary Side Bar on VS Code ≥ 1.106, falling back to the Activity Bar
  below that — one app, shown by the `forebrain.doesNotSupportSecondarySidebar` capability key.
- **Sessions** in its own Activity Bar container: the conversation list, new chat, search and switch.

## Install

Download the VSIX for your platform from the Release assets and install it — no Harness CLI, no first
run download, nothing to configure:

```bash
code --install-extension forebrain-vscode-<version>-<platform>.vsix
```

The five platforms are `darwin-arm64`, `darwin-x64`, `linux-x64`, `linux-arm64` and `win32-x64`. Each
VSIX carries its own `forebrain` binary with the assets it reads (`tokenizers/`, `dict/`, `fonts/`,
`models.json`, `libpdfium`), so the extension is a product on its own: it works offline and never looks
for an installation on the machine.

It keeps its data in `~/.forebrain` — the same home, with the same sessions, config, models and
credentials, that a locally installed `forebrain` uses. Set `forebrain.home` to work somewhere else,
and `forebrain.binaryPath` only to override the binary the extension ships (a development build, or a
replacement on an internal network).

To build the VSIXs yourself, see [Development](#development).

## Lifecycle

Each window owns its app-server child: closing the window ends it (SIGTERM plus stdin EOF), and killing the extension host closes the pipe so the child exits too — no orphan is left behind. There is no relay and no separately started service; the plugin is an independent surface, not a proxy for another product.

## Starting

Activation starts this window's app server. While it comes up the panel shows a plain connecting card;
when it answers its first call, the app loads. A child that exits is restarted a bounded number of
times; if it keeps dying, the panel says the app could not start and stays idle. Nothing has to be
started by hand and no command asks you to.

## Workspace trust

The extension declares `capabilities.untrustedWorkspaces.supported: false`: in an untrusted window the
views stay off until you trust the folder. Trusting a folder is VS Code's own decision; on top of it,
the first send into a directory nobody has judged asks once, through the host:

- a directory inside a trusted workspace folder is recorded automatically (the same record the
  terminal writes);
- a directory outside the workspace asks in a native modal — confirm records it, cancel sends nothing;
- an untrusted workspace refuses without asking.

A failure to record the decision still lets the send proceed: the prompt is an added gate, not the
mechanism.

## Settings

| Setting | Default | Meaning |
|---|---|---|
| `forebrain.binaryPath` | empty | Override the binary this window runs. Empty: the binary the extension ships. |
| `forebrain.home` | empty | Where Forebrain keeps its data (sessions, config, models, credentials). Empty: `~/.forebrain`, shared with a locally installed forebrain. |
| `forebrain.selectionTarget` | `current` | Where `Ask About Selection`/`Ask About File` sends: the session the panel is showing, or always a new one (`always-new`). |
| `forebrain.includeDiagnostics` | `true` | Append the file's current diagnostics to the prompt of `Ask About Selection`/`Ask About File`. |
| `forebrain.approvalNotifications` | `true` | Show a notification for an approval that arrives while the chat panel is not visible. |
| `forebrain.followUpQueueMode` | `steer` | What a follow-up sent while a turn runs does: steer the running turn, or queue for after it. |
| `forebrain.composerEnterBehavior` | `send` | What Enter does in the composer: send, or insert a newline. |
| `forebrain.openOnStartup` | `true` | Focus the Forebrain panel when the extension finishes starting. |
| `forebrain.localeOverride` | empty | Force the panel language (e.g. `zh-cn`); empty follows VS Code. |
| `forebrain.reviewDelivery` | `inline` | Where a finished review lands: the current chat, or its own editor tab. |

## Native integration

### The checklist

The agent's `session_todo` list lives in the panel: a chip above the composer toggles the checklist,
and an update lands unread until you acknowledge it. It is the agent's state — change it by asking,
not by clicking.

### Status bar

One line, left-aligned, always telling you what the host's own link knows:

| Text | Meaning |
|---|---|
| `$(radio-tower) Forebrain` | Connected; no turn running. |
| `$(sync~spin) Forebrain` | A turn is running. |
| `$(check-all) 3/7` | Appended: how far the agent's checklist is, `done/total`. |
| `$(bell) 2` | Appended: approvals waiting, and how many. |
| `$(debug-disconnect) Forebrain` | The app server link is down. |

Hovering shows the session id and the same counts; clicking focuses the chat view.

### Sending a selection or a file

- **`Forebrain: Ask About Selection`** — `Ctrl+Cmd+K` on macOS, `Ctrl+Alt+K` on Windows/Linux, or the
  editor's context menu (it needs a selection). The prompt starts with `In <path>:<start>-<end>:` and a
  fenced block of the selected code.
- **`Forebrain: Ask About File`** — the editor's context menu with nothing selected, or a file in the
  Explorer's context menu. The prompt starts with `File <path>:` and carries up to 64 KiB of the file.

Both need the app server up, and both ask the question in an input box first — **Esc cancels and
creates nothing**. `forebrain.includeDiagnostics` (on by default) adds the file's current diagnostics.

Where the turn lands: **the conversation the panel is showing**; failing that, the conversation this
extension last sent into; failing that, the newest conversation of the workspace folder's project;
failing that, a new conversation titled `VS Code: <file>`. `forebrain.selectionTarget: "always-new"`
makes every send start a new conversation instead.

### Approval notifications

An approval that arrives while the panel is **not visible** raises a VS Code notification with
`Approve`, `Deny` and `Open panel`. Approve/Deny go through the REST endpoint, so no panel reload is
needed; the fine choices stay in the panel's card. A question rather than a tool approval only offers
`Open panel`. A decision made elsewhere clears the waiting count within a few seconds: the host
reconciles the pending list every 4 seconds.

### Delivered files

When a turn ends having delivered files, a notification says `Forebrain delivered N file(s)` with
`Open…` and `Reveal`. In the panel, a delivered file's eye opens it by kind — code in its diff and the
editor, anything else with the OS. **Only paths inside a workspace folder open**; anything else is
named and left alone. A `file:line` link in a reply opens that file in the editor at the named lines,
with a native selection.

### How the native layer learns anything

The host opens its **own** chat socket on this window's app server (an observer connection) and binds
it to the conversation the chat view reports through the RPC `bind` call. That connection receives
`run_event` frames and folds them into the status bar, the approval list and the delivery list. It is
independent of the webview's own connection.

A dropped link is replaced when the app server comes back; a rebuilt webview announces itself ready
and is handed the conversation it had, so it re-binds and replays its history.

## How it works

```
VS Code side bar > Forebrain (chat) / Sessions
  bundled Vue app, fetch + WebSocket replaced by a postMessage transport
        |  rpc: http / ws.open / ws.send / bind / openFileRange / … (whitelisted)
        v
  extension host (Node)  WebviewRpc
        |  request bodies encode bytes as base64; response headers allowlisted
        v
  forebrain app-server (this window's child, stdio JSON-RPC)
```

The RPC surface is a whitelist: a method the host does not know is refused. Binary request bodies
cross as base64 because JSON-RPC has no bytes; binary responses come back as base64 and are decoded
before the page sees them. Each proxied call has a 60 s ceiling. Chat frames are coalesced into at most
one `postMessage` per turn of the event loop, in order, and a ping from the app server is answered so
its read deadline renews.

The app server registers the window as a **local peer**: its record carries `surface: vscode` and lists
the conversation the page is bound to, so a terminal working in the same folder lists this window, and
`peer_send` reaches it. A window with no conversation on screen registers too, but lists nobody —
it is not anyone's same-tree peer until it is showing a conversation.

## Known limitations

- **Remote windows are not supported**: use a local window.
- **Background batch projects are out of scope**: the panel is a coding conversation surface.

## Troubleshooting

- `View › Output › Forebrain` — connection decisions and why a start failed.
- `Help › Toggle Developer Tools › Console` — for a blank panel: the webview's own errors, including CSP.
- `forebrain app-server --help` — whether the CLI runs at all.

## Development

```bash
cd editors/vscode
npm install
npm run compile     # dist/extension.js and dist-test/*.test.js (esbuild)
npm run typecheck   # tsc --noEmit
npm test            # node --test on the built tests

# The webview app (from frontend/, the pnpm workspace root):
cd frontend
corepack pnpm install
corepack pnpm --filter @forebrain/vscode-webview typecheck   # vue-tsc --noEmit
corepack pnpm --filter @forebrain/vscode-webview test        # vitest run
corepack pnpm --filter @forebrain/vscode-webview build       # vite build → editors/vscode/webview/dist

bash scripts/build-vscode-forebrain-ext.sh   # 打开发用 VSIX（不带二进制）到 editors/vscode/out/

# The release VSIXs: one per platform, each carrying that platform's binary
# (~86 MB for darwin-arm64; the binary itself is most of it).
bash scripts/build-vscode-release-ext.sh                 # from npm/dist
bash scripts/build-vscode-release-ext.sh --from artifacts  # from downloaded release artifacts
```
