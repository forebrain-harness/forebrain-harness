# Plan 488: 在 forebrain harness 里用 QKey 中转积分（新增 `plugins/subscriptions/qkey` 订阅插件）

> **Executor instructions**: Follow this plan step by step. Run every verification
> command and confirm the expected result before moving to the next step. If
> anything in the "STOP conditions" section occurs, stop and report — do not
> improvise. When done, update the status row for this plan in `plans/README.md`
> — unless a reviewer dispatched you and told you they maintain the index.
>
> **Drift check (run first)**: `git diff --stat 10a49b81 -- cmd/forebrain/plugins_local_gen.go frontend/src/plugins/local_subscriptions.gen.ts plugins/subscriptions/qkey`
> and `git status --porcelain -- cmd/forebrain/plugins_local_gen.go frontend/src/plugins/local_subscriptions.gen.ts plugins/subscriptions/qkey`.
> Both must be **empty** (the plugin directory does not exist yet, and the two
> generated bridges are untouched at the baseline). If either is not empty,
> compare the "Current state" excerpts against the live code before proceeding;
> on a mismatch, treat it as a STOP condition.
>
> **The main tree is dirty on purpose.** Other agents have uncommitted work in
> `pkg/subscription/**`, `pkg/gateway/**`, `pkg/tui/**`, `pkg/llm/catalog.go`,
> `plugins/subscriptions/{qodercn,workbuddy}/**` and `plans/README.md`. Those are
> **not** yours: do not read them as the baseline, do not modify, revert, stash
> or commit them. Work in your own worktree created from `10a49b81`.

## Status

- **Priority**: P1
- **Effort**: M
- **Risk**: MED
- **Depends on**: none
- **Category**: direction
- **Planned at**: commit `10a49b81`, 2026-12-11

## Why this matters

The owner sees 788 credits in Qoder CN when it is opened through QKey, and 0 when
it is opened directly. Reverse engineering QKey 2.8.30 shows why: **those 788
credits are not Qoder credits at all.** QKey installs its own CA, MITMs Qoder's
HTTPS, intercepts every chat request and answers it from **its own relay**
(`https://qkey.evtoken.top/api/relay`, OpenAI protocol), then rewrites Qoder's
usage responses so the IDE's 「我的用量」 panel shows QKey's balance. The owner's
own Qoder account is exhausted (`state/official-credits-desktop.json`: host
`openapi.qoder.com.cn`, total 5100, used 5100, remaining 0).

This plan makes those credits usable from forebrain harness by adding one
subscription plugin that talks to QKey's relay with the owner's own QKey
credentials. After it lands, `/connect` offers 「QKey 中转」, a sign-in imports
the local QKey install's device id and redeem code, mints the per-card
`client_token` through QKey's own `/api/redeem`, and a model row sends chat
turns through the relay. Nothing under `pkg/**` changes, and nothing in QKey's
own state is written.

The credentials are the owner's own (a card they redeemed). Whether QKey's
terms allow a non-QKey client is the owner's call; this plan uses the same
device+card signature QKey itself sends and bypasses no QKey control.

## Current state

### A. What QKey actually does (evidence, read-only)

- App: `/Users/doudou/Applications/QKey.app`, bundle id `top.evtoken.qkey`,
  version 2.8.30; PyInstaller bundle with CPython 3.12, pywebview UI, Flask,
  mitmproxy 12.2.3. Only one Python file ships as source:
  `Contents/Resources/_engine/addon.py` (1838 lines, the mitmproxy addon).
  Everything else is in the embedded PYZ (`qodr.*`, `app.*`, `mac.*`,
  `linux.*`).
- Observed process shape (`ps -Ao pid,command`):
  - `QKey --mitmdump --listen-host 127.0.0.1 --listen-port 18990 --set confdir=<state>/mitm … -s …/_engine/addon.py --allow-hosts '.*qoder\.(sh|com|com\.cn)$|…'`
  - `open -W -n -a "/Applications/Qoder CN.app" --env HTTP_PROXY=http://127.0.0.1:18990 … --env NODE_EXTRA_CA_CERTS=<state>/mitm/mitmproxy-ca-cert.pem …`
  - Qoder itself runs with `--proxy-server=http://127.0.0.1:18990 --ignore-certificate-errors-spki-list=…`.
- The addon (`addon.py:16-18`) documents the routes: **B** = intercept the chat
  POST entirely and answer from QKey's own relay; **C** = downgrade to Qoder's
  free model and still forward. `state/config.json` on this machine has
  `self_answer.enabled = true`, `relay.route = "self_answer"`,
  `relay.auth_type = "qkey-device"`, `relay.protocol = "openai"`,
  `relay.base = "https://qkey.evtoken.top"`, `pool.card_server = "https://qkey.evtoken.top"`,
  `delivery/relay-migration.json` → `route_mode: "relay-only"`.
- The IDE's usage panel is spoofed two ways: the proxy serves
  `GET https://api3.qoder.sh/__qkey__/usage` (an injected patch in the IDE's own
  `main.js` / `workbench.desktop.main.js` makes the credit service read it), and
  the addon rewrites Qoder's own `/sash/api/v2/me/usage` and
  `/algo/api/v2/quota/usage` responses.

### B. The relay contract this plan implements (read from `qodr.card_relay`, `qodr.self_answer`, `qodr.pool`, `qodr.config`)

Base URL: `https://qkey.evtoken.top/api/relay`
(`config.relay_server()` + `card_relay.base_url()`; `config.HOSTED_RELAY_SERVER = "https://qkey.evtoken.top"`).

**Chat** — `POST {base}/chat/completions`, body is OpenAI chat-completions JSON
(`model`, `messages`, `stream`, plus `tools` / `tool_choice` /
`max_tokens`|`max_completion_tokens` / `stream_options.include_usage` /
`reasoning_effort`), response is OpenAI SSE (`chat.completion.chunk`, with
`reasoning_content` on thinking deltas and `usage` on the last chunk).
`action = "chat/completions"`.

**Model list** — `POST {base}/models`, body `{}`, `action = "models"`,
response `{"data": [{"id": "<slot>"}]}`. The ids are QKey's **private slot
ids** (`qmodel_latest`, `qmodel_38max`, `qfmodel`, `kmodel_latest`, `gmodel`,
`dmodel`, `dfmodel`, `jmodel`, `mmodel`, `xmodel`, `auto`, `hungerg`,
`ultimate`, `fast`, `performance`, `efficient`, `smodel`, `cmodel`, …). The
vendor model behind a slot is decided server-side and can change without notice.

**Headers** (`card_relay.headers` + `self_answer._stream_once_impl`):

| Header | Value |
|---|---|
| `Authorization` | `Bearer qkey-device-auth` (literal placeholder, not a secret) |
| `X-QKey-Device` | the device id (`machine_code`) |
| `X-QKey-Code` | the card's redeem code, exactly as QKey stores it |
| `X-QKey-Model` | the model id sent in the body |
| `X-QKey-Call` | the action (`chat/completions`, `models`) |
| `X-QKey-Ts` | unix seconds |
| `X-QKey-Nonce` | 32 hex chars (`secrets.token_hex(16)`) |
| `X-QKey-Signature` | hex HMAC-SHA256, see below |
| `X-QKey-Platform` | `macos-arm64` / `macos-x64` / `linux-arm64` / `linux-x64` / `windows-x64` (`delivery_protocol.PLATFORM`; QKey sends it only on macOS) |
| `X-Client-Request-Id` | `qk-call-<32 hex>` (same value that is signed) |
| `Content-Type` / `Accept` / `Accept-Encoding` | `application/json` / `text/event-stream` / `identity` |
| `X-Subapi-Reasoning` | `visible` (QKey sends it when `upstream_reasoning_visible`) |
| `User-Agent` | QKey sends `QKey/<version> (macOS)` / `(Linux)` via `config.tenant_headers`, and a Chrome UA from `self_answer`; **which one the relay requires is unknown** |

**Signature** (`card_relay.headers`):

```
normalized = "".join(ch for ch in code.upper() if ch.isalnum())
fields     = "qkey.relay.v1|" + action + "|" + device + "|" + normalized + "|" +
             model + "|" + request_id + "|" + sha256hex(body_bytes) + "|" + ts + "|" + nonce
key        = sha256(client_token_utf8).digest()
signature  = hex(HMAC-SHA256(key, fields.encode()))
```

`body_bytes` is the **exact byte string on the wire**. QKey gzips large request
bodies (`relay-request-compressed` in its logs) and signs the gzipped bytes;
whether the relay accepts an identity body is unknown.

**Relay errors** (`self_answer`): HTTP 403 with `error.code` ∈
`code_invalid` / `credits_exhausted` / `free_model_wait`; QKey renders them as
`兑换码已失效，请重新获取` / `余额不足，请兑换新的激活码`.

**Balance** (`pool.sync_remote_authority`) — `POST https://qkey.evtoken.top/api/card_quota`,
body `{"machine_code": …, "codes": [<full codes>]}`, `Content-Type: application/json`,
**no API-key header**; response `{"ok": true, "cards": [{"code_hash", "used", "revision", "total"}], "revoked_code_hashes": […]}`,
where `code_hash = sha256hex(normalized_code)`. Used by this plan only to verify
the spike did no damage; the balance meter is plan 489.

**Redeem** (`app.backend.redeem`, `pool.recover_client_token`) —
`POST https://qkey.evtoken.top/api/redeem`, body
`{"code", "user_id", "machine_code", "ts"}`; response fields
`ok, msg, reason, points_total, quota, kind, card_remaining, ledger_id, user_id,
client_token, rebound, card_used`; `reason` ∈ `already_redeemed, not_found,
revoked, expired, user_mismatch, key_required, rate_limited, race, device_used,
device_blocked, device_mismatch, device_required`. QKey itself re-posts this
endpoint to recover a `client_token` it cannot read back from the OS credential
store, so a second client on the same machine is an expected caller.

### C. Credentials on this machine (locations and types only — never copy a value)

QKey state dir: `$QODR_STATE` → `$QKEY_STATE` → per-OS default
(`~/Library/Application Support/QKey/state` on macOS,
`%LOCALAPPDATA%\QKey\state` on Windows, `$XDG_DATA_HOME/QKey/state` or
`~/.local/share/QKey/state` on Linux — `qodr.plat.default_state_dir`).

| File | Field | Type | Used by this plan |
|---|---|---|---|
| `state/device-identity.json` | `machine_code` | device id, `XXXX-XXXX-XXXX-XXXX` | yes (`X-QKey-Device`, `/api/redeem`) |
| `state/redeems.json` | `user_id`, `codes[].code` | user id (= the device id here), **full redeem code in plaintext** | yes |
| `state/redeems.json` | `codes[].client_token` | **sealed reference** (`mac-keychain-v2:<sha256>`), not the token | no — must be ignored |
| `state/pool.json` | `accounts[].code_masked`, `accounts[].client_token` | on this install `code_masked` holds the full code; `client_token` is sealed | no |
| macOS Keychain, service `QKey device credential` | — | the raw per-card `client_token` | **no — never read it** |
| `state/mitm/mitmproxy-ca.pem` | — | private key of a CA trusted by this machine | no |

Nothing under the state dir may be written by this plan.

### D. The repo's extension points (all verified at `10a49b81`)

- `plugins/subscriptions/qodercn/plugin.go` — the exemplar plugin. `init()` at
  `:27-42` registers three things:
  ```go
  config.RegisterProviderPlugin(config.BuiltinProvider{ID: "qodercn", …, LoginBacked: true, Endpoints: …})
  llm.RegisterProviderFactory("qodercn", newQoderCNLLM)
  subscription.Register(qoderCNSubscription{})
  ```
  `newQoderCNLLM` at `:46-63` builds the client:
  ```go
  transport := &Transport{Home: root}
  return openai.NewCompatLLMWithTransport("", "https://gateway.qoder.com.cn", req.Model, 0, req.MaxOutputTokens, "", req.ParamsJSON, transport), nil
  ```
  The sign-in surface is `qoderCNSubscription`: `ID/Label/Flows/Probe/Account/
  Logout/Start` (`:70-222`), `Offers` (`:227`), `Provision` (`:257`, one line:
  `subscription.ProvisionRows(ctx, env, offers, "qodercn")`), `RefreshKey`
  (`:262`, `subscription.ErrNoKeyToRefresh`). `qoderLogin` (`:184-222`) is the
  `Login` handle shape — `AuthorizeURL`, `UserCode`, `Submit`, `Wait`, `Cancel`.
- `plugins/subscriptions/qodercn/transport.go:35-59` — the transport shape:
  `type Transport struct{ …; base http.RoundTripper }`, `SetBase`,
  `OwnsUserAgent() bool { return true }`, `RoundTrip`.
- `plugins/subscriptions/qodercn/auth.go:33-34,72,113` — credentials live in the
  state store under one section: `const credentialSection = "auth.qodercn"`,
  `(&state.ConfigStore{DB: db}).LoadCredential(ctx, credentialSection)` /
  `.SaveCredential(ctx, credentialSection, raw)`.
- `pkg/llm/llm.go:559-626` — `ProviderLLMRequest{Provider, Model, APIKey, BaseURL,
  APIPath, MaxOutputTokens, ParamsJSON}`, `ProviderLLMFactory`,
  `RegisterProviderFactory`, `HasProviderFactory`, `BuildProviderLLM`. A
  provider that registered a factory builds its own client (`pkg/run/config.go`
  calls `BuildProviderLLM` before the key/URL checks).
- `pkg/llm/openai/compat_llm.go:63-104` — `NewCompatLLMWithTransport(apiKey,
  baseURL, model, temperature, maxTokens, apiPath, paramsJSON, extra)`. `extra`
  is injected **outermost** and **must accept the client's own wrapper chain
  through `SetBase`**, "a transport without that method is used on its own,
  dropping the reasoning-normalizing and usage-accounting wrappers". The client
  already sends `stream: true` + `stream_options.include_usage`, normalizes
  `reasoning_content`, and merges `paramsJSON` verbatim (that is how
  `reasoning_effort` reaches the relay).
- `pkg/subscription/registry.go:31-183,447` — `Subscription`, `Login`, `Offer`,
  `ProvisionOptions`, `Env{Home string; DB *sql.DB}`, `ErrNoKeyToRefresh`,
  `ProvisionRows(ctx, env, offers, source)`.
- `scripts/gen-subscription-plugins.sh` — scans `plugins/subscriptions/<id>/`
  and rewrites the two committed bridges
  `cmd/forebrain/plugins_local_gen.go` and
  `frontend/src/plugins/local_subscriptions.gen.ts`. It is idempotent; `make
  ui` / `make build` also call it.
- `plugins/subscriptions/qodercn/frontend/index.ts` — the frontend plugin
  definition (`SubscriptionFrontendPlugin { id, describe?, waitingHint?,
  hideEmptyUserCode?, customStepComponent? }`).
- `pkg/architecture/cache_test.go:418,474,755,871` — the package guards walk
  `base := filepath.Join(root, "pkg")`, so a `plugins/` package is outside them.
  Run the architecture tests anyway (Step 5) to prove it.

### E. Constraints this plan must honor

- **Three-platform parity** (owner rule, 2026-12-08): the state-dir resolution
  and every request path must behave identically on Windows, macOS and Linux.
  No "unsupported on this OS" branch, no silent skip.
- `gofmt -l cmd pkg third_party plugins` must print nothing — `plugins` is in
  the lint set.
- **No `pkg/**` change.** If the plugin cannot be built on the existing registry
  / factory / subscription APIs, that is a STOP, not a licence to edit `pkg/`.
- Never log, print or embed the redeem code or the `client_token`; never read
  the Keychain; never write under QKey's state dir.
- Model ids are QKey's private slots: **never** hardcode a slot → vendor-model
  mapping, and never hardcode a credit price.

## Commands you will need

| Purpose | Command | Expected on success |
|---|---|---|
| Native deps for direct `go` | `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"` | no output |
| Regenerate plugin bridges | `scripts/gen-subscription-plugins.sh` | exit 0; the two bridge files gain exactly one import each |
| Format | `gofmt -l cmd pkg third_party plugins` | prints nothing |
| Vet | `CGO_ENABLED=1 go vet -tags fts5 ./...` | exit 0 |
| Plugin tests | `CGO_ENABLED=1 go test -tags fts5 ./plugins/subscriptions/qkey/... -count=1` | `ok`, all new tests pass |
| Architecture guards | `CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture/... -count=1` | no **new** failure. `plans/README.md` at `10a49b81` records two pre-existing FAILs (`TestImportsAreGroupedStdlibFirst`, `TestSQLiteStatementsUnchanged`); run this once on the untouched baseline to establish the actual known set, then require that nothing new appears |
| Frontend | `cd frontend && pnpm install && pnpm typecheck && pnpm test` | exit 0 |
| Full suite | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./... -count=1` (or `make test`) | exit 0 |
| Build the binary | `CGO_ENABLED=1 go build -tags fts5 -o ./build/bin/forebrain ./cmd/forebrain` | exit 0 |

## Suggested executor toolkit

- The project's `run-forebrain` skill (`.forebrain/skills/run-forebrain/`) to
  drive the TUI for Step 6's real sign-in and one chat turn.
- `frontend-design` if any UI is touched. This plan adds no layout: only the
  plugin's `describe` / `waitingHint` strings.

## Scope

**In scope** (the only files you may create or modify):

- `plugins/subscriptions/qkey/plugin.go` (create)
- `plugins/subscriptions/qkey/auth.go` (create)
- `plugins/subscriptions/qkey/relay.go` (create)
- `plugins/subscriptions/qkey/transport.go` (create)
- `plugins/subscriptions/qkey/models.go` (create)
- `plugins/subscriptions/qkey/qkey_test.go` (create)
- `plugins/subscriptions/qkey/frontend/index.ts` (create)
- `cmd/forebrain/plugins_local_gen.go` (generated — only via the script)
- `frontend/src/plugins/local_subscriptions.gen.ts` (generated — only via the script)
- `plans/README.md` (the status row of this plan, at the very end)

**Out of scope** (do NOT touch, even though they look related):

- `plugins/subscriptions/qodercn/**` — the official Qoder CN client disguise
  (COSY bearer + `RemoteChatAsk` + Qoder-native SSE). A different protocol; the
  QKey relay is plain OpenAI. Mixing them would be two protocols in one plugin.
- `pkg/**` — every capability this plan needs already exists behind
  `RegisterProviderPlugin` / `RegisterProviderFactory` / `subscription.Register`.
- The usage meter: `pkg/subscription/usage.go`, `pkg/gateway/subscriptions_api.go`,
  `pkg/tui/setup.go`, `frontend/src/components/models/SubscriptionLoginFlow.vue`,
  `editors/vscode/webview/src/components/settings/AccountRow.vue` and the two
  i18n keys. QKey's credits are a non-refilling balance, not a rolling window;
  the existing `UsageWindow` has only `interval`/`weekly` kinds with hard-coded
  「5h」/「wk」 labels, so a meter needs its own plan (**plan 489**).
- QKey's own files (`~/Library/Application Support/QKey/**`) — read-only, and
  only `device-identity.json` and `redeems.json` are read at all.
- The macOS Keychain, and any local credit accounting (the relay meters
  server-side; QKey's `price_table.json` is its own local estimate).

## Git workflow

- Branch / worktree: `.worktrees/488-qkey-relay-subscription` created from
  `10a49b81` (or from the branch tip if it moved and the "Current state"
  excerpts still match).
- Commit style follows the plugin history, e.g. `56943678 feat(plugins): ship
  qodercn and workbuddy in-tree` and `3a261297 feat(subscription): name the
  signed-in account and offer its sign-out (plan 374)`. Use
  `feat(plugins): add the QKey relay subscription plugin (plan 488)` and sign
  off (`git commit -s`).
- Do NOT push, do NOT merge into `dev`, do NOT touch the main tree's
  uncommitted work.

## Steps

### Step 1: 协议验证（一次性脚本，放 `/tmp`，不入库，联网）

Write `/tmp/qkey-spike/spike.py` (Python 3, standard library only) and run it.
It must print **shapes and lengths, never a credential value**. Budget the whole
spike at a handful of credits: one or two minimal chats on the cheapest slot,
plus the variant probes, which must all be tiny. It answers the six things
static reading cannot:

1. Read `device-identity.json` (`machine_code`) and `redeems.json` (`user_id`,
   `codes[].code`). Print the code's length and its masked form only.
2. `POST https://qkey.evtoken.top/api/card_quota` with
   `{"machine_code": …, "codes": [<every code>]}` → status, top-level keys, and
   the field names of `cards[0]`. Confirm `code_hash == sha256hex(normalized_code)`.
3. `POST https://qkey.evtoken.top/api/redeem` with
   `{"code", "user_id", "machine_code", "ts"}` → status, which documented fields
   are present, whether `client_token` is non-empty (**print its length only**),
   and the value of `rebound` / `user_id`.
4. With that token, sign and `POST …/api/relay/models` (`action = "models"`,
   body `{}`) → status and the `data[].id` list.
5. One minimal streaming chat against the **cheapest** slot from step 4:
   `{"model": <slot>, "messages": [{"role": "user", "content": "hi"}],
   "stream": true, "stream_options": {"include_usage": true}, "max_tokens": 16}`
   → status, the key sets of the first three SSE frames, whether `usage` and
   `reasoning_content` appear, and whether the stream ends with `[DONE]`.
6. Variants, one request each: identity body vs gzip body; `User-Agent` =
   `QKey/2.8.30 (macOS)` / `QKey/2.8.30 (Linux)` / `forebrain-harness-spike/1`;
   `X-QKey-Platform` present vs absent; `X-Subapi-Reasoning` present vs absent;
   `X-QKey-Code` = full code vs the `code[:12] + "…" + code[-6:]` form.

Then re-run step 2 and record how `used` / `revision` moved, and confirm
`device-identity.json`, `redeems.json` and `pool.json` have unchanged mtimes
(this plan never writes them).

Record every answer in this plan's **Spike results** section (fill the `TODO`s).

**Verify**: the script exits 0; all six items are answered; `git status
--porcelain` in the worktree is still empty (nothing was written into the repo).

**STOP if**: `/api/redeem` returns no `client_token`, or `ok: false`, or a
`rebound` / `user_id` change that could affect QKey (re-check with step 2 and,
if needed, one chat through QKey itself); or the relay rejects an identity body
or requires a header this plan cannot reproduce; or the relay answers 403
`code_invalid` for both code forms.

### Step 2: 凭证导入与存储（`plugins/subscriptions/qkey/auth.go`）

- `const credentialSection = "auth.qkey"`, and a stored shape
  `{"server", "device", "user_id", "codes": [...], "tokens": {"<code>": "<opaque>"}, "obtained_at"}`
  read/written through `(&state.ConfigStore{DB: db}).LoadCredential/SaveCredential`
  (exemplar `plugins/subscriptions/qodercn/auth.go:33-113`).
- `stateDir()`: `$QODR_STATE` → `$QKEY_STATE` → per-OS default from §C. One
  function, one table; the three platforms differ only in the path.
- `importLocal(ctx)`: read `device-identity.json` (validate `machine_code`
  against `[A-Za-z0-9][A-Za-z0-9._:-]{3,127}`) and `redeems.json` (`user_id`,
  every `codes[].code`). **Ignore `codes[].client_token` — it is a sealed
  reference, not a token.** A missing file is a typed "no QKey install here",
  not an error.
- `redeem(ctx, server, code, userID, device)`: `POST {server}/api/redeem` with
  the four fields; require `ok` and a non-empty `client_token`; map every
  documented `reason` to a typed error with user-safe text. Redeem each imported
  code; a code that fails is recorded and skipped; the import fails only when no
  code yields a token.
- Redact the code and the token in every error and log line.

**Verify**: `CGO_ENABLED=1 go test -tags fts5 ./plugins/subscriptions/qkey/... -run 'TestStateDir|TestImport|TestRedeem' -count=1` → `ok`.

### Step 3: 中转签名与传输（`relay.go`, `transport.go`）

- `relay.go`: one function that builds the header set from
  `(device, code, model, action, requestID, body []byte, ts, nonce, clientToken)`
  exactly as specified in §B, plus `requestID = "qk-call-" + 32 hex`.
  `normalizeCode` keeps only `isalnum` of the upper-cased code.
- `transport.go`: `type Transport struct { Home string; base http.RoundTripper }`
  with `SetBase`, `OwnsUserAgent() bool { return true }` and `RoundTrip` that
  reads the body, parses `model` from it, signs, sets the headers, restores the
  body (`io.NopCloser(bytes.NewReader(body))` + `req.ContentLength`) and
  delegates — the shape of `plugins/subscriptions/qodercn/transport.go:35-59`.
  The transport signs the **exact bytes it sends**; if the spike showed the relay
  needs gzip, gzip first and sign the gzipped bytes with `Content-Encoding: gzip`.
- Map relay 403 `error.code` ∈ `code_invalid` / `credits_exhausted` /
  `free_model_wait` to typed errors carrying QKey's own wording; never surface a
  raw upstream body.
- If the spike showed the failure is **per card**, rotate through the imported
  codes on `code_invalid` / `credits_exhausted` (bounded, in-process, no
  persisted state) and fail only when every code is refused. If the spike showed
  otherwise, sign with the first code and surface the error.

**Verify**: `CGO_ENABLED=1 go test -tags fts5 ./plugins/subscriptions/qkey/... -run 'TestSign|TestTransport' -count=1` → `ok`, including a golden vector (fixed inputs → pinned hex, computed once and cross-checked against the spike's Python implementation), a test that changing one body byte changes the signature, and a test that no header carries the token.

### Step 4: 订阅面与模型目录（`plugin.go`, `models.go`, `frontend/index.ts`）

- `init()`: register the provider row
  `config.BuiltinProvider{ID: "qkey", Label: "QKey", LabelZH: "QKey 中转", Hint: …, LoginBacked: true, Endpoints: []config.ProviderEndpoint{{BaseURL: "https://qkey.evtoken.top/api/relay", ChoiceLabel: "Sign in with QKey", Hint: …}}}`,
  the factory `llm.RegisterProviderFactory("qkey", newQKeyLLM)` and
  `subscription.Register(qkeySubscription{})`.
- `newQKeyLLM`: `openai.NewCompatLLMWithTransport("", "https://qkey.evtoken.top/api/relay", req.Model, 0, req.MaxOutputTokens, "", req.ParamsJSON, &Transport{Home: root})`.
- `Flows()` → `[]string{subscription.FlowDeviceCode}` (the only flow every
  surface can drive); `Start` runs import + redeem in a goroutine and returns a
  `Login` whose `AuthorizeURL()` and `UserCode()` are empty and whose `Wait`
  returns the outcome (mirror `qoderLogin`, `plugin.go:184-222`); `Submit`
  returns a clear "this sign-in needs no pasted code" error.
- `Probe`: **local only, no network** — stored credential → `turn.SignInUsable`;
  none stored but a local QKey install exists → `turn.SignInMissing`; nothing at
  all → `turn.SignInMissing`. (A network probe would slow the account page and
  can be charged.)
- `Account`: the masked code (`首 12 位 + … + 末 6 位`) or the device id — never
  the raw code.
- `Logout`: `SaveCredential(ctx, credentialSection, nil)`, then return
  `subscription.ErrExternalLogin` wrapped when a local QKey install will
  re-import on the next sign-in (mirror `plugin.go:133-151`).
- `Offers`: `POST {relay}/models` (`action = "models"`) → one
  `subscription.Offer{Subscription: "qkey", Provider: "qkey", Model: id, Name: id,
  BaseURL: "https://qkey.evtoken.top/api/relay", APIPath: "/chat/completions"}`
  per `data[].id`. Leave `ContextWindow`, `Modalities`, `Efforts`,
  `DefaultEffort` and `ReasoningOff` unset — the listing states none of them,
  and an undeclared capability is answered by the catalog.
- `Provision`: `subscription.ProvisionRows(ctx, env, offers, "qkey")`.
  `RefreshKey`: `subscription.ErrNoKeyToRefresh`.
- `frontend/index.ts`: `{ id: 'qkey', describe, waitingHint, hideEmptyUserCode: true }`.
- Run `scripts/gen-subscription-plugins.sh`.

**Verify**: `CGO_ENABLED=1 go test -tags fts5 ./plugins/subscriptions/qkey/... -count=1` → `ok`; `git diff --stat cmd/forebrain/plugins_local_gen.go frontend/src/plugins/local_subscriptions.gen.ts` shows exactly one added import in each.

### Step 5: 门禁与全量验证

Run, in order: `gofmt -l cmd pkg third_party plugins`; `CGO_ENABLED=1 go vet -tags fts5 ./...`;
the plugin tests; `CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture/... -count=1`;
`cd frontend && pnpm install && pnpm typecheck && pnpm test`; then the full suite.

**Verify**: every command in "Commands you will need" produces its expected
result; `git status --porcelain` lists only in-scope files.

### Step 6: 真机验收

Build the binary, start the TUI (project `run-forebrain` skill), `/connect` →
「QKey 中转」 → sign in → pick one model → send one short prompt.

**Verify**: the answer streams back; re-reading `/api/card_quota` shows the
balance moved by that one call; QKey itself still starts and its own pool still
re-syncs; `plans/README.md` row 488 updated.

**STOP if**: the TUI or the web modal cannot render a sign-in with no URL and no
user code (do not invent a fake code — report it).

## Spike results

Filled by the executor after Step 1. `TODO` until then.

| Unknown | Answer |
|---|---|
| `X-QKey-Code` form the relay accepts (full code / masked) | TODO |
| Identity body accepted? (else: gzip + sign gzipped bytes) | TODO |
| `User-Agent` the relay requires | TODO |
| `X-QKey-Platform` required? which value | TODO |
| `X-Subapi-Reasoning` required? | TODO |
| `/api/redeem` returns `client_token` for the already-redeemed code? `rebound`? | TODO |
| `/api/relay/models` row fields beyond `id` | TODO |
| Chat SSE: frame key sets, `usage`, `reasoning_content`, `[DONE]` | TODO |
| Is `code_invalid` / `credits_exhausted` per card? | TODO |
| `/api/card_quota` needs no API key? `cards[]` fields | TODO |
| Balance delta of the whole spike | TODO |

## Test plan

All new tests go in `plugins/subscriptions/qkey/qkey_test.go` (structural
pattern: `plugins/subscriptions/qodercn/qodercn_test.go`). No `pkg/**` test
changes.

- **Signature golden vector**: fixed device / code / token / model / request id /
  body / ts / nonce → pinned hex; plus "one flipped body byte changes the
  signature" and "the header set carries no token".
- **`normalizeCode`**: lower case, dashes, spaces, non-ASCII dropped; empty
  result is an error.
- **Transport**: body is read, signed and restored (`ContentLength` correct);
  `model` is taken from the body; `SetBase` is honoured; a 403 with
  `error.code = credits_exhausted` becomes the typed error with QKey's wording
  and no raw body.
- **State dir**: a table over `darwin` / `windows` / `linux` with the env
  overrides, asserting identical behaviour and only the path differing.
- **Import**: both files present → credentials; `redeems.json` present but
  `device-identity.json` missing → typed not-found; a `client_token` field in
  `redeems.json` is **never** used as a token.
- **Redeem**: `ok` + token → stored; every documented `reason` → its typed
  error; `ok` without a token → error; one failing code among several → the
  others still import.
- **Models**: `{"data":[{"id":…}]}` parsed; empty `data` is an error; offers
  carry no capability fields.
- **Subscription surface**: `Probe` performs no HTTP (assert with a transport
  that fails the test if called); `Start`'s `Wait` returns the import result;
  `Logout` clears the section and reports `ErrExternalLogin` when a local
  install exists; `Provision` delegates to `ProvisionRows`.
- **Card rotation** (only if the spike showed per-card failures): first code
  refused → second code used; all refused → one error.

Verification: `CGO_ENABLED=1 go test -tags fts5 ./plugins/subscriptions/qkey/... -count=1`
→ all pass; then the full suite.

## Done criteria

ALL must hold:

- [ ] `plugins/subscriptions/qkey/` exists, has a package comment, and is gofmt-clean
- [ ] `scripts/gen-subscription-plugins.sh` regenerated both bridges; each gained exactly one import
- [ ] `gofmt -l cmd pkg third_party plugins` prints nothing
- [ ] `CGO_ENABLED=1 go vet -tags fts5 ./...` exits 0
- [ ] `CGO_ENABLED=1 go test -tags fts5 ./plugins/subscriptions/qkey/... -count=1` passes, including the signature golden vector
- [ ] `CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture/... -count=1` shows no new failure
- [ ] `cd frontend && pnpm typecheck && pnpm test` exits 0
- [ ] the full suite passes
- [ ] `git status --porcelain` lists only in-scope files
- [ ] a real sign-in plus one chat turn through the plugin succeeded, and `/api/card_quota` shows that one call's debit
- [ ] no file under QKey's state dir was written, and the Keychain was never read
- [ ] the Spike results table is filled in
- [ ] `plans/README.md` row 488 updated

## STOP conditions

Stop and report back (do not improvise) if:

- Any "Current state" excerpt does not match the live code at your baseline.
- Step 1 shows `/api/redeem` will not return a `client_token` for the
  already-redeemed code, or that re-redeeming changes the binding in a way that
  affects QKey. **Do not** fall back to reading the Keychain.
- Step 1 shows the relay rejects an identity body, or requires a header or a
  signature variant this plan cannot reproduce.
- The plugin cannot be built without modifying `pkg/**`.
- The three-platform state-dir resolution cannot be made equivalent on all three
  operating systems.
- The TUI or web cannot render a sign-in with no URL and no user code.
- A step's verification fails twice after a reasonable fix attempt.

## Maintenance notes

- **Slot ids are QKey's private routing keys.** `qmodel_latest` may be Qwen4-Max
  today and something else tomorrow; the relay decides. Never hardcode a
  slot → vendor mapping, and never hardcode a price.
- **Credits are metered server-side** (`card_relay.RemoteMeter`: "Server owns
  all credits"). QKey's local `pool.json` will lag until it re-syncs through
  `/api/card_quota`, so QKey's UI may show a stale balance after forebrain
  spends credits. This plugin keeps no local balance and no price table.
- **A QKey upgrade can change the wire contract.** A sudden 401/403 from the
  relay after a QKey update means `qkey.relay.v1`, the header set or the
  `client_token` handling changed — re-run Step 1's spike before touching code.
- **Security posture of the state dir** (not this plan's doing, worth knowing):
  `state/redeems.json` holds a redeem code in plaintext and
  `state/mitm/mitmproxy-ca.pem` is the private key of a CA this machine trusts.
  Do not copy the state dir anywhere; if either leaks, re-redeem a fresh card
  and remove QKey's CA from the keychain.
- **What a reviewer must scrutinize**: no secret in logs, errors or tests; no
  write under QKey's state dir; no Keychain access; the signature covers the
  exact bytes on the wire; the three platforms differ only in the state-dir path.
- **Deferred on purpose**: the credits meter — a `credits` window kind in
  `pkg/subscription/usage.go` plus the gateway, TUI, web and VS Code labels and
  i18n keys (**plan 489**). Also deferred: any local model-catalogue cache.
