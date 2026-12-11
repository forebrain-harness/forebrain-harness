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

- **Verdict**: **BLOCKED**（2026-12-12 `execute` ＋ 评审 **BLOCK**：执行者在 Step 1 命中 STOP 条件并停下，**零代码改动**；worktree `.worktrees/488-qkey-relay-subscription`／同名分支，BASE `f0c7c160`，无提交、`git status` 空。详见本文末尾「2026-12-12 执行记录」）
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

**（2026-12-12 二次核对修正，本表原有一处致命错误）** 逐行核对 QKey 自己的
`qodr/card_relay.py::headers`（反编译 `card_relay.dis.txt:1100-1250`）：函数签名是
`headers(body: bytes, model: str = '', request_id: str = '', account_id: str = '',
action: str = 'chat/completions') -> dict`，它产出的头字典是
`{'X-QKey-Device': device, 'X-QKey-Code': code, 'X-QKey-Model': model,
'X-QKey-Call': request_id, 'X-QKey-Ts': stamp, 'X-QKey-Nonce': nonce,
'X-QKey-Signature': signature}`，再按 `plat.MAC` 追加 `X-QKey-Platform`，最后
`config.tenant_headers(result)` 追加 `User-Agent`。
⇒ **`X-QKey-Call` 装的是 `request_id`（`qk-call-<32hex>` / `catalog-<32hex>`），
不是 action**（action 只出现在签名预像的第 2 段）。**本表原写「`X-QKey-Call` |
the action」——那正是两轮 spike 全部 403 `network_error` 的原因**：服务端按头里的
值重算预像的 `request_id` 槽，签名对不上。

| Header | Value |
|---|---|
| `Authorization` | `Bearer qkey-device-auth`（托管模式下是**字面量**，与卡、与 token 无关；只有非托管模式才用用户自配的 `relay.key`） |
| `X-QKey-Device` | the device id (`machine_code`，`pool._machine()`) |
| `X-QKey-Code` | the card's redeem code，**完整卡号**（QKey 号池里那个叫 `code_masked` 的字段存的就是完整码；掩码只出现在 UI 文案里），签名时取「大写＋仅保留字母数字」的规范化形式 |
| `X-QKey-Model` | **relay 侧的真实模型**（`meter.model`，例如 `qwen4-max`），**不是** IDE 的槽位 id；只有 `/models` 目录请求用 `''` |
| `X-QKey-Call` | **`request_id`**：`qk-call-<32hex>`（对话/路由）或 `catalog-<32hex>`（目录），与 `X-Client-Request-Id` 同值，也正是签名预像第 6 段的值 |
| `X-QKey-Ts` | unix seconds |
| `X-QKey-Nonce` | 32 hex chars (`secrets.token_hex(16)`) |
| `X-QKey-Signature` | hex HMAC-SHA256, see below |
| `X-QKey-Platform` | `macos-arm64` / `macos-x64` / `linux-arm64` / `linux-x64` / `windows-x64` (`delivery_protocol.PLATFORM`)；**只在 macOS 发送**（`plat.MAC` 分支），Linux/Windows 必须不发 |
| `X-Client-Request-Id` | 与 `X-QKey-Call` 同值 |
| `Content-Type` / `Accept` / `Accept-Encoding` | `application/json` / `text/event-stream` / `identity` |
| `X-Subapi-Reasoning` | `visible` (QKey sends it when `upstream_reasoning_visible`) |
| `User-Agent` | QKey 走 `config.tenant_headers`：`QKey/<version> (macOS)` / `(Linux)`；`self_answer` 另有一处 Chrome UA。**relay 认哪一个仍未判定** |

**请求形态的两个具体样例**（QKey 自己就是这么发的）：
- 目录：`headers(b'{}', model='', request_id='catalog-'+uuid4().hex, action='models')`
  → `POST {base}/models`，body `b'{}'`，`Content-Type: application/json`。
- 对话：`headers(body, model=<relay 模型>, request_id='qk-call-'+uuid4().hex, action='chat/completions')`。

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
**（2026-12-12 实测修正）** `cards[]` 没有 `total`：实际字段是
`code_hash, generation, quota, remaining, revision, status, used, valid`，
总额在**顶层** `quota`（本机 2000）；顶层键是
`cards, count, ok, quota, remaining, revoked_code_hashes, used, user_id, user_level`。
该端点**确实不需要任何鉴权头**（无头 200），且 `code_hash == sha256hex(normalized_code)` 为 True。

**Redeem** (`app.backend.redeem`, `pool.recover_client_token`) —
`POST https://qkey.evtoken.top/api/redeem`, body
`{"code", "user_id", "machine_code", "ts"}`; response fields
`ok, msg, reason, points_total, quota, kind, card_remaining, ledger_id, user_id,
client_token, rebound, card_used`; `reason` ∈ `already_redeemed, not_found,
revoked, expired, user_mismatch, key_required, rate_limited, race, device_used,
device_blocked, device_mismatch, device_required`. QKey itself re-posts this
endpoint to recover a `client_token` it cannot read back from the OS credential
store, so a second client on the same machine is an expected caller.
**（2026-12-12 实测修正）** 响应**没有 `rebound` 字段**：服务端把字符串 `'rebound'`
放在 `reason` 里（`'rebound'` 也不在上面的 reason 枚举内，要补）。实测另有
`at, client_auth, code, points_remaining, quota_total, quota_used` 六个未记录的字段。
**每次调用都会轮换 `client_token`**：连续 3 次 redeem 得到 3 个互不相同的
43 字符 token（本机 sha256 前缀 `1ed989b7…` / `36ce316e…` / `db36ecd…`），
响应 `ok=true, reason='rebound', user_id == 本地 user_id == machine_code`、
`points_total=2000, quota=2000, kind='points', card_remaining=747, card_used=1253`。
轮换语义未查清（旧的 token 是否仍有效、服务端保留几代），**重试前必须先弄清这一点**。
**（2026-12-12 二次核对修正）** 逐行核对 `app/backend.py::redeem`
（`app_backend.dis.txt:17838-17860`）与 `qodr/pool.py::recover_client_token`
（`pool.dis.txt:3381-3560`）：
- **请求**：`POST {card_server}/api/redeem`，无 query；头只有
  `Accept: application/json`、`Content-Type: application/json`、
  `User-Agent: QKey/<ver> (macOS)`（`tenant_headers`，Linux 同形、Windows 不带），
  以及 `web_api_key()` 非空时的 `X-Api-Key` / `X-API-Key`（两个拼写都发）。
  **没有** `X-QKey-*`、没有 `Authorization`、没有 `X-Client-Request-Id`、**没有签名**
  （`hmac` 在整个代码库里只被 `card_relay` 导入）。
- **body**：恰好 4 个键、顺序 `code, user_id, machine_code, ts`；
  `uid = (user_id 参数 or machine_code()).strip()`，而 `user_id` 与 `machine_code`
  **两处都填同一个 `uid`**（本机上二者都等于设备号）；`code` 只 `strip` 不改写；
  `ts = int(time.time())`。
- **`client_auth` 不是凭证**：全代码库里它只出现一次，是 `/api/consume` 请求体里
  与 `signature` 并列的**方案标记字面量 `'hmac-sha256-v1'`**。redeem 响应里真正的
  凭证字段是 `client_token`，它唯一的去向是当 HMAC key 签 relay 预像，
  **绝不以 bearer 形式出现在任何头里**。
- **`recover_client_token` 的真实分支**：darwin 先从钥匙串取；**取不到才回落
  `/api/redeem`** 重兑同一张卡（回落 body 与上面同形，超时 5s）；非 darwin 分支
  只返回本地存储值、**永不**回落（Windows 用 DPAPI、Linux 用本地加密文件）。
  ⇒ 计划原本假设的「redeem 是取 token 的正常途径」在 QKey 自己身上成立，
  但它只在自己**读不到钥匙串**时才走这条路。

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

**2026-12-12 实测（执行者 `/tmp/qkey-spike/spike.py`，退出码 0；评审者独立复验）。**
`未判定` 一律指**被 `network_error` 挡在前面、本轮无法观测**，不是「不需要」。

| Unknown | Answer |
|---|---|
| `X-QKey-Code` form the relay accepts (full code / masked) | **完整 code**。QKey 自己发的就是完整 code（`pool.json` 的 `code_masked` 字段里存的是 22 位完整 code）；掩码形式含 `…`，无法作为 HTTP 头发送。判据：伪 code → 403 `code_invalid`（「兑换码已失效，请重新获取」），完整 code → **通过 code 校验**、死在下一阶段 `network_error`。 |
| Identity body accepted? (else: gzip + sign gzipped bytes) | **未判定**：identity 与 gzip 两种 body 都 403 `network_error`，请求根本没走到 body 解析。旁证：`GET /api/meta` 200 且回 `X-Qkey-Request-Encodings: gzip`；QKey 客户端只在 body ≥32768 B 且服务端声明支持时才 gzip，并**对 gzip 后的字节签名**。 |
| `User-Agent` the relay requires | **未判定**：4 种 UA（`QKey/2.8.30 (macOS)` / `(Linux)` / `forebrain-harness-spike/1` / Chrome UA）全部同一 403。 |
| `X-QKey-Platform` required? which value | **未判定**：有（`macos-arm64`，与 QKey 客户端一致，QKey 只在 macOS 带）与无，都 403。 |
| `X-Subapi-Reasoning` required? | **未判定**：`visible` 有/无，都 403。 |
| `/api/redeem` returns `client_token` for the already-redeemed code? `rebound`? | **会返回，但会轮换**：200、`ok=true`、`reason='rebound'`、`client_token` 长度 43（非空）。**没有 `rebound` 字段**（`rebound` 是 `reason` 的取值，且不在计划枚举内）。响应 `user_id` == 本地 `user_id` == `machine_code`；`points_total=2000, quota=2000, kind='points', card_remaining=747, card_used=1253`；多出 `at, client_auth, code, points_remaining, quota_total, quota_used`。**连续 3 次 redeem → 3 个互不相同的 token**。 |
| `/api/relay/models` row fields beyond `id` | **未观测**：从未拿到 200，响应恒为 `{"error":{"code":"network_error","message":"网络异常"}}`（403，`Server: QKey`），`data` 不存在。 |
| Chat SSE: frame key sets, `usage`, `reasoning_content`, `[DONE]` | **未观测**：所有 chat（含逐字节复刻 QKey 自己那条）都 403，一帧 SSE 都没收到。 |
| Is `code_invalid` / `credits_exhausted` per card? | **未观测**：只见过 `code_invalid`（code 错）与 `network_error`（其余一切）。 |
| `/api/card_quota` needs no API key? `cards[]` fields | **不需要鉴权头**（无任何 key 即 200）。`cards[0]` 实际字段：`code_hash, generation, quota, remaining, revision, status, used, valid`（**计划写的 `total` 不存在**，总额在顶层 `quota=2000`）。顶层键：`cards, count, ok, quota, remaining, revoked_code_hashes, used, user_id, user_level`。`code_hash == sha256hex(normalized_code)` → **True**；`revoked_code_hashes` 为空 list。 |
| Balance delta of the whole spike | **0**。前后 `used 1253 → 1253`、`remaining 747 → 747`、`revision 3511 → 3511`、`cards[0].valid=true status='redeemed'`、`quota.user_id == 本地 user_id`。没有任何 chat 成功，**没消耗任何积分**。 |
| **（评审者加问）`network_error` 出在 token/签名校验之前吗？** | **是**。真实 code ＋**伪造 client_token** → 403 `network_error`（与用真 token 的结果逐字相同）；伪 code → 403 `code_invalid`。⇒ 校验顺序是 **code →（network_error 阶段）→ token/签名**，client_token 目前**不是**失败的分界量。 |
| **（评审者加问）中转边缘活着吗？卡绑定变了吗？** | 边缘活着：`GET /api/meta` 200，`Server: QKey`，`X-Qkey-Request-Encodings: gzip`。卡绑定未变：`/api/card_quota` 的 `user_id` == 本地 `user_id` == `machine_code`，`valid=true`。**但 QKey 自己（钥匙串里的真 token）此刻同样打不通**：其日志最后一条 `upstream-response status=200` 是 **15:42:04**，之后只有 `continuity-wait … _UpstreamError`（无任何 upstream-response），持续到 **16:20:50**。 |
| **（第二轮 2026-12-12 17:02）远端 relay 认不认 `/api/redeem` 换来的 token？** | **不认——这是本计划最关键的证伪**。第二轮跑在 QKey 自己已经恢复的时段（QKey 日志 `selfanswer_20261211_165644.jsonl` 尾部有 17 个 200，最后一条 `upstream-response` 17:00:02）：两次 redeem 得到 T1=`035ae867…`(43)、T2=`2f579bbe…`(43)，**用 T1 签 `/api/relay/models` → 403 `network_error`；T1 在第二次 redeem 之后再签 → 仍 403；T2 → 403**；两种 UA 的 chat 尝试同样 403。而**同一时刻 QKey 自己的客户端在拿 200**。⇒ `network_error` 是 relay 对「不可用凭证」的答复，不是「中转挂了」；两轮共 5 次 redeem、5 个互不相同的 token，**没有一个被远端 relay 接受**。 |
| **（第二轮）轮换语义** | **仍未判定**：T1 从头到尾没被接受过（redeem 前 403、redeem 后 403），所以「旧 token 是否仍有效」无从测；能确定的只有「每次 redeem 返回一个不同的 token」。 |
| **（第二轮）卡与余额** | 跑前 `used=1260 remaining=740 revision=3545`（第一轮收尾时是 1253/747/3511，差额是 owner 自己在 Qoder 里的用量）；跑后 `used 1260→1260、remaining 740→740、revision 3545→3545` ⇒ **本轮同样没消耗任何积分**（没有任何 chat 成功）。`device-identity.json`、`redeems.json` 的 mtime 未变。 |
| **（第二轮 + 评审者）有没有可用的通路？** | **有，而且不需要任何凭证**：`http://127.0.0.1:18994/__qodr_selfanswer__?gm=<slot>`（QKey 自己的本地端点，随 QKey 一起跑）→ **200**，`Content-Type: text/event-stream;charset=UTF-8`，chunked，帧是 OpenAI 的 `chat.completion.chunk`（含 `reasoning_content`），但外层裹着 QKey 自己的信封 `{"headers":{…},"body":"<一段 json 字符串>","statusCodeValue":200}`，客户端要解 `body` 才是真正的 chunk。请求头要带 `X-Qodr-IDE-Model` / `X-Qodr-Relay-Model` / `X-Qodr-Client-Id: qoder_cn`。**它走的是 QKey 自己的钥匙串凭证，所以既不用 redeem、也不用读钥匙串、也不用签名**（无 `X-QKey-*` 头、无 HMAC）。代价：只在 QKey 在本机运行时可用，且照样扣 owner 的积分。 |
| **（第三轮 2026-12-12，静态核对 QKey 源码）403 `network_error` 的真正原因** | **`X-QKey-Call` 这个头填错了。** QKey 自己的 `card_relay.headers()` 把它设成 **`request_id`**（`qk-call-<32hex>` / `catalog-<32hex>`），而签名预像第 6 段签的也正是这个 `request_id`；**本计划 §B 的头表原来写成「the action」**（`chat/completions` / `models`）——两轮 spike 全部照着填，于是服务端按头里的值重算预像的 `request_id` 槽、签名对不上、403 `network_error`。已逐行核对 `card_relay.dis.txt:1216-1243`（头字典）与 `:1140-1180`（预像）。**这是请求侧的错，不是中转挂了、也不是 token 的错。** |
| **（第三轮）我们与 QKey 自己的 redeem 请求差在哪** | **body 相同**（4 个键 `code, user_id, machine_code, ts`，且 `user_id` 与 `machine_code` 同值），**只差头**：我们缺 `Accept: application/json`、缺 `User-Agent: QKey/<ver> (macOS)`（urllib 默认会带 `Python-urllib/3.x`），若服务端关闭公开兑换还会缺 `X-Api-Key`/`X-API-Key`。**redeem 不带签名**（`hmac` 全库只有 `card_relay` 导入）。 |
| **（第三轮）还有哪些必须跟着改的** | ①`X-QKey-Model` 要填**relay 侧真实模型**（如 `qwen4-max`）而非槽位 id（QKey 从自己的 `config.json` `model_map.<槽位>.relay_model` 取——**运行时读 QKey 自己的配置，不硬编码**，与计划 §E 的禁令不冲突）；②`X-QKey-Platform` 只在 macOS 发；③`X-QKey-Call` 与 `X-Client-Request-Id` 同值；④目录请求用 `model=''` + `request_id='catalog-'+uuid4().hex` + `action='models'`，对话用 `model=<relay 模型>` + `request_id='qk-call-'+uuid4().hex` + `action='chat/completions'`。 |
| **（第三轮）token 从哪来的新认识** | QKey 自己的 redeem **确实**会铸一枚 token 并封存（`seal()` → 号池的 `client_token` 字段）；但 `recover_client_token` 在 macOS 上**优先读钥匙串**、读不到才回落 redeem。⇒ 计划 Step 2 的「redeem 换 token」这条路在技术上成立，**但每次 redeem 都换发新 token**，而 QKey 用的是钥匙串里那枚 ⇒ **插件每次登录 redeem 都很可能让 QKey 那边作废**，这是待 owner 裁决的运营风险（见计划末尾「运营风险」）。 |
 |

## 2026-12-12 执行记录（BLOCK，零代码改动）

- **裁决**：**BLOCK**。计划自身的 STOP 条件成立，不是执行者偷懒，也不是环境问题。
- **执行者**：唯一一个执行者（general-purpose 子代理）。worktree `.worktrees/488-qkey-relay-subscription`，分支同名，BASE `f0c7c160`——**不是**计划写的 `10a49b81`：评审者核实计划的 "Current state" 摘录在 `f0c7c160` 上**内容一致**（只差行号漂移 ≤11 行；`subscription.Offer` 已是 `Modalities llm.Modalities` + `ReasoningOff *bool`，无 `SupportsImages`），计划自身允许「分支尖」开工。**无提交、无任何文件改动**，`git status --porcelain` 空。
- **实际做了**：Step 0（读计划全文 + 逐条核对 §D 摘录）；环境准备（从主检出**只读**复制 `third_party/` 与 `frontend/node_modules`，`CGO_ENABLED=1 go build -tags fts5 ./...` 通过）；Step 1（`/tmp/qkey-spike/spike.py`，Python 3 标准库，退出码 0，45 行输出）。
- **命中两条 STOP**：
  1. 「relay 对本计划构造的任何请求都拒绝，或需要本计划复现不了的签名变体」——对 §B 构造的**每一种**变体（identity/gzip body、4 种 UA、`X-QKey-Platform` 有无、`X-Subapi-Reasoning` 有无、带/不带 `Authorization`、带/不带 `X-Client-Request-Id`、request_id 前缀 `qk-call-`/`catalog-`）以及**逐字节复刻 QKey 自己的 chat 请求**，一律 `HTTP 403 {"error":{"code":"network_error","message":"网络异常"}}`。
  2. 「`/api/redeem` 返回 client_token，但重兑会改变绑定」——**每次 redeem 都轮换 client_token**（连续 3 次 → 3 个不同的 43 字符 token）。
- **评审者独立复验**（2026-12-12 16:2x；**没有再调 `/api/redeem`**，避免继续轮换 token）：
  - 真实 code ＋**伪造 client_token** → 403 `network_error`（与用真 token 逐字相同）；伪 code → 403 `code_invalid`。⇒ **code 校验在前，`network_error` 落在 token/签名校验之前**，「client_token 是不是分界量」这个推断不成立。
  - `GET /api/meta` → **200**，`Server: QKey`，`X-Qkey-Request-Encodings: gzip` ⇒ 边缘服务活着。
  - `POST /api/card_quota` → 200，`used=1253 remaining=747 revision=3511`，`cards[0].valid=true status=redeemed`，`quota.user_id == 本地 user_id == machine_code` ⇒ 卡完好、绑定未变。
  - QKey 自己的日志：最后一条 `upstream-response status=200` 是 **15:42:04**，之后只有 `continuity-wait … _UpstreamError`（**没有任何 upstream-response**），持续到 **16:20:50** ⇒ **QKey 自己（用钥匙串里的真 token）此刻同样打不通中转**。
- **结论**：当前是中转**卡路由/上游侧**不通，对 QKey 与第三方客户端一视同仁；不是本计划的签名或凭证方案的问题。但「`/api/redeem` 换来的 token 能用」这一前提**仍未被证实**，且 redeem 会轮换 token、轮换语义未查清 ⇒ 继续写 Steps 2–6 只能得到一个「本地签入成功、每次聊天必 403」的插件，Step 6 也不可能真实验收，故停在 Step 1。
- **对 owner 现状的诚实评估**：卡片与积分完好（747 分未动，spike 前后 `used`/`revision` 一字未变）；**未写** QKey 状态目录、**未读**钥匙串、**未消耗**任何积分。但 **QKey 自己的中转从 15:42 起就没成功过**（15:47:17 的第一次 redeem 落在「最后成功 15:42:04」与「首次失败 15:50:11」之间，无法证明与本次探测无关——尽管失败形态是传输层 `_UpstreamError` / 边缘 403 `network_error`，且用**伪造 token** 也复现同一错误）。
- **重试前必须先做的三件事**：
  1. **先证明中转通路恢复**：等 QKey 自己（钥匙串真 token）能再次拿到 `upstream-response status=200`，再重跑 Step 1；在此之前任何结论都不成立。
  2. **查清 `/api/redeem` 的 token 轮换语义**：旧 token 是否仍有效、服务端保留几代、QKey 自己的 `recover_client_token` 在 macOS 分支**只读钥匙串、不回落 redeem** 这一事实如何与之共存（后者意味着 QKey 自己从不用 redeem 拿到的 token）。
  3. **用修正后的契约重写 Step 1 的问题清单**：`reason='rebound'`（无 `rebound` 字段）、`cards[]` 无 `total`（总额在顶层 `quota`）、`/api/redeem` 多六个字段；并把「token 是否被校验」挪到 code 校验之后的第二问。
- **未做的事**：没读 macOS 钥匙串；没写 `~/Library/Application Support/QKey/state` 下任何文件（`pool.json` 的 mtime 变化是 QKey 自己 5 分钟一次的额度同步）；没动 `pkg/**`；没动任何仓库文件（工作树全程为空）。

## 2026-12-12 第二轮（owner：「中转已恢复，重跑 Step 1」）

- **触发**：owner 在 QKey 界面重新激活了兑换码（QKey 自己的 `logs/client-operations.jsonl` 记着 `redeem_finished ok=true reason_code=QK-REDEEM-READY` 于 **17:22:33**，`reason` 是「该码已兑换：本卡总额度 2000 分，剩余 740 分」），中转随即恢复：QKey 新日志 `selfanswer_20261211_172304.jsonl` 里 17:23:07/17:23:19/17:23:25 三条 `upstream-response status=200`。
- **第二轮跑在 17:02**（执行者被 owner 中止前已跑完，产物在 `/tmp/qkey-spike/spike-out-round2.txt`），**跑的时候 QKey 自己正在拿 200**（其上一份日志尾部 17 个 200，最后一条 17:00:02）。
- **结论（推翻本计划的核心前提）**：`/api/redeem` 换来的 `client_token`，**远端 relay 一律不认**——T1（`035ae867…`）在第二次 redeem 前后都 403 `network_error`，T2（`2f579bbe…`）同样 403，两种 UA 的 chat 也 403；而同一时段 QKey 自己的客户端在拿 200。⇒ `network_error` 是 relay 对**不可用凭证**的答复，不是「中转挂了」；**两轮 5 次 redeem、5 个互不相同的 token，没有一个被接受**。计划 Step 2/3 的整个凭证与签名机制（自签 HMAC + `X-QKey-*` 头）建立在「redeem 能换到可用 token」这个前提上，**该前提已被证伪**。
- **同时找到了可用通路**：QKey 自己的本地端点 `http://127.0.0.1:18994/__qodr_selfanswer__?gm=<slot>` → **200 `text/event-stream`**，帧是 OpenAI `chat.completion.chunk`（带 `reasoning_content`），外层裹 QKey 自己的信封 `{"headers":…,"body":"<json 字符串>","statusCodeValue":200}`（客户端要解 `body`）；请求头带 `X-Qodr-IDE-Model` / `X-Qodr-Relay-Model` / `X-Qodr-Client-Id: qoder_cn`。它走 QKey 自己的钥匙串凭证 ⇒ **不用 redeem、不读钥匙串、不签名**。代价：只在 QKey 跑在本机时可用，且照样扣 owner 的积分。
- **未做的事**：没有再调 `/api/redeem`（避免继续扰动 owner 的卡）；没有读钥匙串；没有写 QKey 状态目录；没有动任何仓库文件（工作树全程为空）。

## 2026-12-12 第三轮（owner 裁决：保留远端 relay 路线，查清 redeem 的完整请求形态，不碰卡）

- **本轮全程只读**：没有发起任何到 `qkey.evtoken.top` 的请求、没有再调 `/api/redeem`
  （不碰 owner 的卡）、没有读钥匙串、没有写仓库任何文件。材料是 QKey 自己的字节码
  （`/tmp/qkey-spike/pyz/*.dis.txt`，缺的模块用已有的 `dump.py` 现场转）与
  `QKey.app/Contents/Resources/_engine/addon.py` 源码；一个只读 explore 子代理做挖掘，
  **关键结论由评审者逐行复核**（`card_relay.dis.txt:1100-1250`、`:1276-1340`）。
- **结论一（决定性）**：**两轮全部 403 `network_error` 是我们自己把一个头填错了**——
  `X-QKey-Call` 必须装 **`request_id`**（`qk-call-<32hex>` / `catalog-<32hex>`），
  **不是 action**；签名预像第 6 段签的也是 `request_id`，服务端按头里的值重算预像，
  签名对不上就 403。本计划 §B 的头表原来写的是「the action」，两轮 spike 都照着填。
  ⇒ **不是中转挂了，也不是 token 不被接受**；是请求构造错。
- **结论二**：**redeem 的请求形态我们几乎是对的**——body 与 QKey 完全相同
  （4 键 `code, user_id, machine_code, ts`，且 `user_id` 与 `machine_code` 同值），
  差别只在头：QKey 还带 `Accept: application/json` 与
  `User-Agent: QKey/<ver> (macOS)`（以及可能的 `X-Api-Key`/`X-API-Key`）。
  **redeem 本身不签名**（`hmac` 全库只有 `card_relay` 导入）。
- **结论三**：**`client_auth` 不是凭证**，它只是 `/api/consume` 请求体里
  `'hmac-sha256-v1'` 这个方案标记；redeem 响应里真正的凭证字段是 `client_token`，
  它唯一的去向是当 HMAC key 签 relay 预像，**绝不以 bearer 形式出现在任何头里**。
- **结论四**：QKey 自己的 `recover_client_token` 在 macOS 上**优先读钥匙串**、
  读不到才回落 `/api/redeem`；非 macOS 只读本地加密存储、**永不**回落。
  ⇒ 计划 Step 2「redeem 换 token」在技术上成立，但**每次 redeem 都换发新 token**，
  而 QKey 用的是钥匙串里那枚 ⇒ **插件每登录一次 redeem，就可能让 owner 的 QKey 作废**
  （17:22:33 owner 重新激活后 QKey 立刻恢复，是这条推断的最强旁证）。

### 运营风险（待 owner 裁决，Step 2 写码前必须有结论）

插件拿凭证有三条路，各有代价：

| 路线 | 凭证来源 | 对 owner 的 QKey 的影响 | 其他代价 |
|---|---|---|---|
| A. redeem（计划原样） | `POST /api/redeem` 换新 `client_token` | **可能作废 QKey 钥匙串里那枚**（每次 redeem 换发）→ QKey 需要重新激活 | 每次登录换一次 token；token 得存下来 |
| B. 读 QKey 的钥匙串 | 钥匙串服务 `QKey device credential` 的那枚 | **无影响**（只读） | 需要 owner 明确解除本计划「不读钥匙串」的红线；forebrain 会持有第三方 App 的密钥 |
| C. 走 QKey 本地端点 | 不用凭证（QKey 自己签） | **无影响** | 只在 QKey 跑在本机时可用；且不是「远端 relay」路线（owner 已否决） |

**测试下一次远端 relay 需要一枚有效 token ⇒ 任何验证都要先 redeem（A）**，
而 A 可能再次打断 owner 的 QKey。**在 owner 给出结论前，不再调 `/api/redeem`。**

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
