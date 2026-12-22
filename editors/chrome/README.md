# Forebrain Browser (Chrome extension)

The extension that lets a forebrain agent **read and act in your own Chrome** —
your logins, your sessions, your tabs — without copying cookies anywhere.

The agent never gets a browser of its own: it works in a tab group inside your
window, in background tabs, and hands the tab back to you the moment a page
asks for a password or a captcha.

## Install

```bash
forebrain browser install --from editors/chrome/dist   # or without --from when
forebrain browser install                             # a packaged binary ships it
```

The installer copies the extension into `~/.forebrain/browser-extension`, writes
the native-messaging host manifest for every Chrome it finds, and opens
`chrome://extensions`. Then, once:

1. Turn on **Developer mode** in `chrome://extensions`.
2. **Load unpacked** → pick `~/.forebrain/browser-extension`.
3. The extension id must read `offdaengnilonmdlhojbjjcbnkgigaji` (its manifest
   pins the public key; the host manifest only lets that id in).

Open the toolbar popup: it says **已连接 · connected** once a forebrain process
is running, and shows which process (`pid`, `surface`). `forebrain browser status`
prints the same from the terminal.

Building from a checkout: `make chrome` (it runs `npm ci` and esbuild in this
directory). The extension is platform independent, so one build serves every
release target; the release packages carry it beside the binary.

## What the agent can do

| Tool | What it reaches |
| --- | --- |
| `browser` | `status`, `tabs`, `snapshot`, `locate`, `read_text`, `screenshot`, `wait_for`, `console_logs`, `network_log`, `page_health` — read-only, never asks |
| `browser_act` | `tab_open`, `navigate`, `click`, `hover`, `type`, `fill_form`, `press_key`, `scroll`, `upload`, `dialog`, `handover`, `done`, `clear_site_data`, `tab_activate`, `tab_close`, `tab_adopt` — asks once per site, and can remember `domain:<host>` |
| `browser_evaluate` | one JavaScript expression in the page — asks every time, because the expression can read anything the page can |

## What it cannot do

- **Browser pages.** `chrome:`, `devtools:`, `edge:`, `file:`, `view-source:`,
  other extensions' pages and the Chrome Web Store are refused (`PROTECTED_PAGE`).
- **A host you blocked.** `agents.defaults.browser.blocked_hosts` (and the
  popup's block list) refuse the host before anything reaches the browser
  (`BLOCKED_HOST`); `*.bank.com` matches the subdomains, not `bank.com`.
- **Another site than the one you approved.** Every page-changing call carries
  the host you approved; if the page moved, the call fails with `HOST_CHANGED`
  and the agent has to ask again.
- **Your own tabs.** The agent only closes tabs of the conversation's own group:
  when you rename that group it is yours and is never closed.
- **Anything when it is switched off.** The popup's switch makes every tool
  answer `EXT_DISABLED`.

## Privacy

Nothing leaves this machine. The only channel is a Unix socket under
`~/.forebrain/run/browser/`, opened by a native-messaging host that Chrome
starts for this extension alone (`com.forebrain_harness.browser`, whose
`allowed_origins` names exactly the id above). There is no TCP port, no token
and no remote server.

What the extension stores is in `chrome.storage.local` of this profile:

- `forebrainBrowser` — this conversation's tab groups (id, title, colour, last use)
- `forebrainBrowserHandover` — which tab you are working on after a login
- `forebrainBrowserSettings` — the switch, the block list and the profile label

Screenshots and page text travel to the forebrain process that asked for them
and are handled like any other tool result there. The debugger is attached only
while a tool is acting on a tab and is detached after a minute of idleness.

## A login or a captcha

The page helper spots a login wall (a visible password field next to a sign-in
button, a captcha widget or a one-time-code field) and the result carries a
`NEEDS_HUMAN:` paragraph. The agent then calls `handover`: the tab comes to the
front, the badge reads **登录**, a notification fires, and the agent waits for
you (up to 170 s) or stops. Finish in Chrome, tell the agent you are done, and
it takes a fresh snapshot.

## Development

```bash
cd editors/chrome
npm ci
npm run typecheck      # tsc --noEmit
npm test               # node --test on the pure modules (dist-test/)
node build.mjs         # dist/{background,popup,page}.js + manifest + pages
node scripts/smoke.mjs # checks the built extension before it ships
```

`src/page.ts` is compiled to a self-contained `dist/page.js` (no import, no
export, no `require`) because Chrome injects it as a classic script into every
frame. The rest of the extension is a service worker (`background.ts`) and the
popup (`popup.ts`).

The live end-to-end check drives a real Chrome with the extension loaded:

```bash
FOREBRAIN_BROWSER_LIVE=1 CGO_ENABLED=1 go test -tags fts5 ./pkg/browser \
  -run TestLiveExtension -count=1 -v
```

It is skipped unless `FOREBRAIN_BROWSER_LIVE` is set: it needs the extension
loaded in a running Chrome and uses the real forebrain home (the host Chrome
starts only knows the home the installer recorded).
