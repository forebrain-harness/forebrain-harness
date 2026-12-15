# Plan 517: Add a QoQo subscription plugin that bills the local QoQo card pool

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan
> in `plans/README.md` — unless a reviewer dispatched you and told you they
> maintain the index.
>
> **Drift check (run first)**:
> `git diff --stat b4c02be3..HEAD -- plugins/subscriptions/qkey plugins/subscriptions/qodercn plugins/subscriptions/zcode/usage.go pkg/subscription pkg/llm pkg/gateway/subscriptions_api.go pkg/tui/setup.go pkg/config/provider_registry.go scripts/gen-subscription-plugins.sh frontend/src/plugins/subscriptionPlugin.ts frontend/src/lib/subscriptionUsage.ts`
> Expected: empty output. Any line here means a cited source changed since
> the plan was written; re-read that file and reconcile the excerpts below
> before copying.
> This plan creates a NEW plugin directory (`plugins/subscriptions/qoqo/`)
> and copies protocol code out of `qodercn`. If any of the source files named
> in "Current state" changed since `b4c02be3`, compare the excerpts below
> against the live code before copying; on a mismatch, treat it as a STOP
> condition. The new `qoqo/` directory itself does not exist yet — that is
> expected, not drift.

## Status

- **Priority**: P1
- **Effort**: L
- **Risk**: MED
- **Depends on**: none
- **Category**: direction
- **Planned at**: commit `b4c02be3`, 2026-12-15

## Why this matters

QoQo (`/Applications/QoQo.app`, v1.11.16) is a locally installed Tauri app
that runs a MITM proxy on `127.0.0.1:8903` and injects a rotating pool of
prepaid Qoder **international** cards into Qoder traffic. The owner wants the
harness to spend those pool credits from `/connect`, the way the existing
`qkey` subscription spends a QKey relay card.

The integration surface was reverse-engineered and **validated live** during
planning (read-only GET probes plus two minimal chat POSTs that spent ~32
pool credits): sending Qoder-protocol requests through QoQo's proxy with a
**fabricated** client identity makes QoQo re-sign them with the active pool
card and return real data. Concretely, through `http://127.0.0.1:8903`:

- `GET https://openapi.qoder.sh/sash/api/v2/me/usage` → `200` with the card's
  credit balance (`userQuota.remaining/total`, `addOnQuota`, `expiresAt`).
- `GET https://openapi.qoder.sh/api/v2/user/plan` → `200` with the card's
  plan tier (`planTierName:"Pro Plus"`, `endDate`, `featureAllowed`).
- `GET https://openapi.qoder.sh/algo/api/v2/model/list?Encode=1` (with the
  COSY header suite) → `200` with the full model catalog (groups `app`,
  `chat`, `assistant`, `experts`, …; keys `auto`, `ultimate`, `fast`,
  `efficient`, `smodel`, `qmodel_latest`, `qmodel_38max`, `dmodel`, `gmodel`,
  …).
- `POST https://openapi.qoder.sh/algo/api/v2/service/pro/sse/agent_chat_generation?FetchKeys=llm_model_result&AgentId=agent_common&Encode=1`
  (COSY-signed `RemoteChatAsk`, `Encode=1` body) → `200 text/event-stream`
  with real model output, in the **exact** SSE envelope `qodercn` already
  unwraps.

So the new plugin is `qkey`'s sign-in shape (local import, no browser) plus
`qodercn`'s wire protocol (COSY + `Encode=1` + `RemoteChatAsk` + SSE unwrap),
aimed at `openapi.qoder.sh` **through the local proxy** with a dummy identity
QoQo replaces. No Qoder login, no QoQo vault decryption, and no QoQo state
mutation is required.

## Current state

### The plugin pattern (copy these conventions)

Subscription plugins live in-tree under `plugins/subscriptions/<id>/` and are
bridged into the binary and the web UI by `scripts/gen-subscription-plugins.sh`
(which writes `cmd/forebrain/plugins_local_gen.go` and
`frontend/src/plugins/local_subscriptions.gen.ts`). A plugin's `plugin.go`
registers three things in `init()`. Verbatim from
`plugins/subscriptions/qkey/plugin.go:27-40`:

```go
func init() {
	config.RegisterProviderPlugin(config.BuiltinProvider{
		ID: "qkey", Label: "QKey", LabelZH: "QKey 中转",
		Hint:        "Use the credits of your QKey relay",
		LoginBacked: true,
		Endpoints: []config.ProviderEndpoint{{
			BaseURL:     relayBaseURL,
			ChoiceLabel: "Sign in with QKey",
			Hint:        "Import the credential from your local QKey install",
		}},
	})
	llm.RegisterProviderFactory("qkey", newQKeyLLM)
	subscription.Register(qkeySubscription{})
}
```

The LLM factory wraps a Chat Completions client with a custom transport
(`plugins/subscriptions/qkey/plugin.go:45-61`):

```go
func newQKeyLLM(req llm.ProviderLLMRequest) (llm.LLM, error) {
	root, err := home.Root()
	if err != nil {
		return nil, err
	}
	transport := &Transport{Home: root}
	return openai.NewCompatLLMWithTransport(
		"",           // the credential is the HMAC key, never an API key
		relayBaseURL, // the relay's own endpoint
		req.Model,
		0,
		req.MaxOutputTokens,
		"",
		req.ParamsJSON,
		transport,
	), nil
}
```

`qkey`'s sign-in is a **local import** with no browser and no code:
`Flows() []string { return []string{subscription.FlowDeviceCode} }`,
`Start` runs `importLocal` in a goroutine and saves the credential,
`Probe` reads the stored credential only (no network), `Logout` clears it and
returns `subscription.ErrExternalLogin` when the local install is still
present, `RefreshKey` returns `subscription.ErrNoKeyToRefresh`. Read
`plugins/subscriptions/qkey/plugin.go:63-212` in full before writing
`qoqo/plugin.go` — it is the structural template.

The interfaces the plugin must satisfy are in `pkg/subscription/registry.go`:

```go
type Subscription interface {
	ID() string
	Label() (en, zh string)
	Flows() []string
	Probe(ctx context.Context, env Env) turn.SignInCheck
	Start(ctx context.Context, env Env, flow string) (Login, error)
	Offers(ctx context.Context, env Env) ([]Offer, error)
	Provision(ctx context.Context, env Env, offers []Offer, opts ProvisionOptions) ([]string, error)
	RefreshKey(ctx context.Context, env Env, modelID string) error
}
type Login interface {
	AuthorizeURL() string
	UserCode() string
	Submit(ctx context.Context, pasted string) error
	Wait(ctx context.Context) error
	Cancel()
}
type Env struct { Home string; DB *sql.DB }
```

Optional capabilities are discovered by type assertion on the subscription
value (`pkg/gateway/subscriptions_api.go:250,678`, `pkg/tui/setup.go:1078,1255`):

```go
type AccountReader interface { Account(ctx context.Context, env Env) (Account, bool, error) }
type LogoutRemover interface { Logout(ctx context.Context, env Env) error }
type UsageReader   interface { Usage(ctx context.Context, env Env) (Usage, bool, error) }
```

`Account{Name, Detail string; PlanExpiresAt time.Time}` is defined in
`pkg/subscription/account.go:11-26`. Since commit `d0610d7f` (already in this
base) every surface's account line shows **`Account.Name` alone**; `Detail`
and `PlanExpiresAt` are only serialized in gateway JSON
(`pkg/gateway/subscriptions_api.go:262-266`) and read by no TUI, web, or VS
Code code. Put the whole visible identity in `Name`; the other two fields can
stay zero.

`Usage{Model string; Windows []UsageWindow; Models []ModelUsage}` with
`ModelUsage{Model, Name string; RemainingPercent *int; RemainingUnits,
TotalUnits *int64; ResetsAt time.Time}` (`pkg/subscription/usage.go:39-69`).
The gateway serializes both `windows` and `models`
(`pkg/gateway/subscriptions_api.go:699-731`); a credit balance with real
remaining/total numbers belongs in `Models`. The web/TUI meter
(`frontend/src/lib/subscriptionUsage.ts`) renders each model entry as
`<Name or Model> <remaining_percent>%` plus the earliest `resets_at` date,
and **skips entries whose `Name` and `Model` are both empty or whose percent
is nil**; the remaining/total unit numbers appear only in the gateway JSON
(`remaining_units`/`total_units`), not in the rendered text. `Name` is
therefore required for a meter row to show.

`Provision` delegates to `subscription.ProvisionRows(ctx, env, offers,
"qoqo")` (see `qkey/plugin.go:205-207`). `Offer` fields are in
`pkg/subscription/registry.go:87-163`; `qodercn/plugin.go:227-254` is the
exemplar for building offers from a model listing (ContextWindow, Modalities,
Efforts, DefaultEffort, ReasoningOff).

### The wire protocol to reuse (from `qodercn`)

`qodercn` already speaks the exact protocol QoQo's upstream expects. These
files are the source to copy:

- `plugins/subscriptions/qodercn/crypto.go` — **pure stdlib**, no CN-specific
  state. Contains `EncodePayload`/`DecodePayload` (the `Encode=1` custom
  alphabet + third-rotation codec), `GenerateRuntimeAuthFields` (AES-128-CBC
  `encryptUserInfo` + RSA-sealed `cosyKey` from a UID and token),
  `SignCosyBearer` (the `Bearer COSY.<b64>.<md5>` Authorization),
  `CredentialEncrypt/Decrypt`, and the embedded 1024-bit RSA public key.
  Copy this file into `qoqo/crypto.go` with the edits in Step 2 (package and
  error prefixes, delete the local catalog-cache cipher and its imports,
  rewrite the package doc comment). The codec alphabet and RSA key are
  protocol constants shared by the CN and international gateways (validated:
  the international listing and chat both decoded with this codec).

- `plugins/subscriptions/qodercn/identity.go` — `PrepareRequestHeaders`
  builds the full Cosy-* header suite + signed Authorization. The header
  set (verbatim `identity.go:181-229`):

```go
func PrepareRequestHeaders(creds Credentials, id MachineIdentity, spec PrepareSpec) (url string, headers http.Header, body string, err error) {
	if strings.TrimSpace(creds.UID) == "" || creds.EncryptUserInfo == "" || creds.CosyKey == "" {
		return "", nil, "", fmt.Errorf("qodercn: credentials carry no runtime auth fields; sign in again")
	}
	url = strings.TrimRight(GatewayBaseURL, "/") + "/algo" + spec.Path
	headers = http.Header{}
	headers.Set("Accept", "application/json, text/plain, */*")
	headers.Set("User-Agent", UserAgent)
	headers.Set("Login-Version", "v2")
	headers.Set("Cosy-Version", CosyVersion)
	headers.Set("Cosy-ClientType", ClientType)
	headers.Set("Cosy-Business-Product", BusinessProduct)
	headers.Set("Cosy-Business-Type", BusinessType)
	headers.Set("Cosy-Scene", DefaultScene)
	headers.Set("Cosy-Data-Policy", "agree")
	headers.Set("Cosy-Date", strconv.FormatInt(time.Now().Unix(), 10))
	headers.Set("Cosy-Key", creds.CosyKey)
	headers.Set("Cosy-MachineId", id.MachineID)
	headers.Set("Cosy-MachineToken", id.MachineToken)
	headers.Set("Cosy-MachineType", id.MachineType)
	headers.Set("Cosy-MachineOS", MachineOS())
	headers.Set("Cosy-MachineHostname", machineHostname())
	headers.Set("Cosy-User", creds.UID)
	// … Organization-Id/Tags when present …
	if spec.ModelKey != "" {
		headers.Set("X-Model-Key", spec.ModelKey)
		// X-Model-Source: spec.ModelSource or "system"
	}
	requestID, err := newUUIDv4()
	if err != nil {
		return "", nil, "", err
	}
	headers.Set("Authorization", SignCosyBearer(requestID, creds.EncryptUserInfo, creds.CosyKey,
		headers.Get("Cosy-Date"), spec.EncodedBody, spec.SignPath))
	body = spec.EncodedBody
	if body != "" { headers.Set("Content-Type", "application/json") }
	return url, headers, body, nil
}
```

  Constants (`identity.go:25-44`): `CosyVersion = "1.1.79-hotfix.19"`,
  `ClientType = "5"`, `BusinessProduct = "cli"`, `BusinessType = "agent"`,
  `DefaultScene = "app"`, `UserAgent = "qoder/" + CosyVersion`,
  `GatewayBaseURL = "https://gateway.qoder.com.cn"`. For `qoqo`,
  **`GatewayBaseURL` becomes `"https://openapi.qoder.sh"`** (the host that
  serves both the listing and chat for a non-IDE client — `api.qoder.sh`
  answers `404 Region Not Found` to our probes). The `~/.qoder-cn`
  machine-identity probe is **not** needed: QoQo replaces the identity, so
  `qoqo` fabricates a stable local UUID (see Step 3).

- `plugins/subscriptions/qodercn/transport.go` — the `RemoteChatAsk` rewrite
  and SSE unwrap. Copy the request-building and SSE-handling code; the
  load-bearing pieces:
  - `inferPath = "/api/v2/service/pro/sse/agent_chat_generation?FetchKeys=llm_model_result&AgentId=agent_common&Encode=1"`,
    `inferSignPath = "/api/v2/service/pro/sse/agent_chat_generation"`
    (`transport.go:27-30`).
  - `remoteChatAsk` struct + `buildRemoteChatAsk` (`transport.go:237-374`):
    field order matters; `stream:true`, `chat_task:"FREE_INPUT"`,
    `agent_id:"agent_common"`, `task_id:"common"`, `version:"3"`,
    `source:1`, `is_reply:true`, `model_config{key,display_name,is_vl,
    is_reasoning,max_input_tokens,source:"system",format:"openai"}`,
    `parameters{max_tokens default 32000, reasoning_effort→enable_thinking,
    context_length}`. `session_type` was `"qoderclicn"` in the probe and the
    international gateway accepted it — keep it.
  - `ensureToolCallContents` (`transport.go:387-419`): a tool-only assistant
    turn needs `content:""` not null. Copy verbatim.
  - `scanQoderFrames` / `unwrapQoderSSEStream` / `assembleQoderCompletion`
    (`transport.go:446-785`): the gateway wraps every chunk as
    `data:{"headers":{…},"body":"<escaped OpenAI chunk JSON>","statusCodeValue":200,"statusCode":"OK"}`
    and terminates with `[DONE]`; quota/error frames become `*llm.APIError`.
    **This is byte-identical to what the international gateway returned in
    the live probe** — copy verbatim.
  - `RoundTrip` (`transport.go:59-104`): read OpenAI chat JSON → `send` →
    if non-SSE return as-is → if `!chat.Stream` fold via
    `assembleQoderCompletion` → else `unwrapQoderSSEStream`. **Drop** the
    401/403 `ForceRefreshCredentials` retry (there is no harness credential
    to refresh; QoQo owns card switching). A 401/403 means QoQo did not swap
    the identity — surface it as `*llm.APIError` (see Step 4).

- `plugins/subscriptions/qodercn/models.go` — the listing decoder and
  capability table. `qoderModelRecord` (`models.go:30-46`) matches the
  international listing exactly (`key`, `display_name`, `max_input_tokens`,
  `is_vl`, `is_reasoning`, `context_config`, `thinking_config`).
  `decodeModelList` (`models.go:323-354`) reads the top-level scene map and
  prefers `app` → `chat` → `assistant` (`scenePreference`, `models.go:104`).
  `contextWindow()` serves the largest `context_config` tier;
  `thinkingLevels()`/`effortLevels()` map `thinking_config` to the host's
  closed effort order `none/minimal/low/medium/high/xhigh/max`
  (`reasoningEffortOrder`, `models.go:89`). `toLLMModel`,
  `installBuiltinModels`, `inputLimitOf` (`models.go:234-441`) publish the
  capability rows. Copy these; **delete `fetchModelList`** (its body needs the
  removed `EnsureFreshCredentials`; `FetchModels` loads the `SignIn` directly
  instead), rewrite `requestModelList` to dial through the proxy with the
  fabricated credential (Step 6), and replace `staticQoderModels` with the
  international fallback table (Step 6 gives the captured rows).

### QoQo facts (reverse-engineered, validated)

- Config file: `~/Library/Application Support/QoQo/config.json` — **plain
  JSON**, readable. Keys that matter: `proxy_host` (`"127.0.0.1"`),
  `proxy_port` (`8903`), `enable_proxy` (`true`), `work_mode` (`"pool"`),
  `cn_mode_enabled` (`false`). The proxy URL is
  `http://<proxy_host>:<proxy_port>`. Platform state dirs: macOS
  `~/Library/Application Support/QoQo`, Windows `%LOCALAPPDATA%/QoQo`, Linux
  `$XDG_DATA_HOME/QoQo` or `~/.local/share/QoQo` (mirror
  `qkey/auth.go:170-190` `defaultStateDir`, but the QoQo dir has no `state`
  suffix and the config sits at its root).
- The engine child listens on the proxy port; the log
  (`~/Library/Logs/qoqo_rust/qoqo_rust_engine_*.log`) shows
  `代理已监听 127.0.0.1:8903` and, for chat,
  `[AppPolicy] 原生 COSY 转号池签名 host=api.qoder.sh path=/algo/api/v2/service/pro/sse/agent_chat_generation…`
  — i.e. QoQo detects a native COSY request and **re-signs it with the pool
  card**. It also strips `cosy-sigpath/bodyhash/bodylength` and injects
  `business.id/business.name/aliyun_user_type` into the chat body. The
  harness does not need to send those; QoQo adds them.
- TLS: QoQo's MITM CA is a `mitmproxy` CA trusted in the macOS login
  keychain. **Go's default system cert pool trusts it** (validated: a Go
  `http.Transport` with `Proxy` set and NO `InsecureSkipVerify` got `200`
  through the proxy). Do not disable TLS verification. Fallback if a machine
  does not trust it: load the CA via
  `/usr/bin/security find-certificate -a -c mitmproxy -p login.keychain`
  into an `x509.CertPool` (Step 5 notes this).
- Usage response shape (live, `GET …/sash/api/v2/me/usage` through proxy with
  a plain dummy `Authorization: Bearer jt-dummytoken123`):

```json
{"displayMode":"qoder","qoderUsage":{
  "addOnQuota":{"percentage":0.0,"remaining":100.0,"total":100.0,"unit":"credits","used":0.0},
  "expiresAt":1799953110000,"isQuotaExceeded":false,
  "totalUsagePercentage":0.0355,"usageType":"credits",
  "userId":"01a265de-…","userType":"personal_professional_plus",
  "userQuota":{"percentage":0.0355,"remaining":2990,"total":3100,"unit":"credits","used":110}}}
```

- Plan response shape (live, `GET …/api/v2/user/plan`): `planTierName:"Pro
  Plus"`, `plan:"PLAN_TIER_PRO_PLUS"`, `quota:2990`,
  `endDate:1799953110000`, `id:"<userId>"`, `featureAllowed{agent,quest,
  expert,mcp,…}`, `isQuotaExceeded:false`. **No email/name field** — the
  card email is sealed in QoQo's vault and rotates on card switch. The plugin
  does **not** call this endpoint: the account line shows `Account.Name` only
  (see "Optional capabilities" above), and the usage response already
  carries `expiresAt`.
- The chat SSE answer (live, model `auto`, `max_tokens:16`) was
  `200 text/event-stream;charset=UTF-8` with frames
  `data:{"headers":{"Content-Type":["application/json"]},"body":"{\"choices\":[{\"delta\":{\"reasoning_content\":\"The\"},…}],\"model\":\"auto\",\"object\":\"chat.completion.chunk\",…}","statusCodeValue":200,"statusCode":"OK"}`
  — exactly `qodercn`'s envelope.

### Approaches considered and REJECTED (do not pursue)

1. **QoQo's "OpenAI reverse server" on port 8910.** The config keys exist
   (`openai_reverse_enabled/port/api_key/default_model:"Qwen3.7-Max"/
   force_model`) but the binary contains the string
   `OpenAI 反代尚未接入（Rust 引擎无该监听器），未做任何改动` ("OpenAI reverse not
   yet wired; the Rust engine has no such listener"), there is no
   `completions` string anywhere in the binary, and nothing listens on 8910.
   It is a UI stub. **Rejected.**
2. **Decrypting QoQo's vault** (`session.json`, `account_credentials.json`,
   `pool.json` are `SEC1`-magic ciphertext; `credential.key` is 32 raw
   bytes). Naive AES-256-GCM / ChaCha20-Poly1305 with that key (nonce 12/16,
   trailing 16-byte tag) all failed — the key is hardware-wrapped
   (`crates/secure-store`, `antirev`, `.tamper`). The design must **not**
   depend on reading these files. **Rejected.**
3. **QoQo's engine IPC port (64016) / LazyUpstream forwarder (64015).** 64016
   speaks a custom framed protocol (`crates/ipc`), not HTTP; 64015 is an
   internal forwarder. Neither is a stable public surface. **Rejected** in
   favor of the MITM proxy, which is the documented client-access path.
4. **`api.qoder.sh` as the API host.** It answers `404 Region Not Found` to
   non-IDE clients on both `/algo/api/v2/model/list` and the chat path. Use
   `openapi.qoder.sh` (validated `200` on listing, chat, usage, plan).

### Repo conventions to match

- Comment style: every exported symbol has a doc comment that explains
  *why*, in full sentences (see any `qkey`/`qodercn` file). Package doc
  comment at the top of `plugin.go` or `crypto.go`. Match the voice.
- Error handling: sentinel `var Err… = errors.New("qoqo: …")`, wrapped with
  `%w`; user-facing refusal messages are bilingual (zh — en), e.g.
  `qkey/transport.go:199-211`. Never print a token or full card number.
- Credential storage: dual-home — `state.ConfigStore{DB}.SaveCredential(ctx,
  section, raw)` plus a `0600` file under `home.Root()`; the fresher
  `ObtainedAt` wins on load. See `qkey/auth.go:88-154`. Section
  `"auth.qoqo"`, file `qoqo.json`.
- Test seams: package-level `var` for the injectable dependency
  (`qkey/auth.go:380 var readSecret = platformSecret`;
  `qodercn/auth.go var httpClient = &http.Client{Timeout: 30*time.Second}`).
  Tests drive an `httptest.Server` instead of the network.
- Bilingual labels: `Label() (en, zh string)`, frontend `describe(locale)`,
  `waitingHint(locale)` with `locale === 'zh'` branches.
- The plugin must compile and register **only** when its directory exists;
  `init()` does the registration, nothing runs at import otherwise.

## Commands you will need

Go is at `/usr/local/go/bin/go` (NOT on `PATH` in this environment — use the
absolute path, or `export PATH=/usr/local/go/bin:$PATH` once per shell).

| Purpose | Command | Expected on success |
|---|---|---|
| Generate bridges | `scripts/gen-subscription-plugins.sh` | prints `gen-subscription-plugins: N Go plugin(s), M frontend plugin(s) bridged` (from the 4-plugin base: `5 Go …, 4 frontend …` after Step 8, `5 Go …, 5 frontend …` after Step 9), exit 0 |
| Build binary | `CGO_ENABLED=1 /usr/local/go/bin/go build -o /tmp/forebrain-517 ./cmd/forebrain` | exit 0 (output to `/tmp` so a local `./forebrain` binary is not clobbered; `/forebrain` is gitignored anyway) |
| Plugin tests | `CGO_ENABLED=1 /usr/local/go/bin/go test -tags fts5 ./plugins/subscriptions/qoqo/... -count=1` | `ok …`, all pass |
| Neighbor tests (no regression) | `CGO_ENABLED=1 /usr/local/go/bin/go test -tags fts5 ./plugins/subscriptions/qodercn/... ./plugins/subscriptions/qkey/... -count=1` | `ok …` |
| Frontend install | `cd frontend && CI=true corepack pnpm install --frozen-lockfile` | exit 0 |
| Frontend typecheck | `cd frontend && corepack pnpm typecheck` | exit 0, no errors |
| Frontend unit tests | `cd frontend && corepack pnpm test` | all pass |

If the scoped Go test fails to link `tokenizers`/`pdfium`, build the native
deps once (`make libtokenizers pdfium pdfium-fonts`) or fall back to the full
`make test` (which builds them). The full suite is `CGO_ENABLED=1 go test
-tags fts5 ./... -count=1` (`Makefile:116-117`).

## Scope

**In scope** (the only files you should create or modify):
- `plugins/subscriptions/qoqo/plugin.go` (create)
- `plugins/subscriptions/qoqo/config.go` (create)
- `plugins/subscriptions/qoqo/auth.go` (create)
- `plugins/subscriptions/qoqo/crypto.go` (create — copy of `qodercn/crypto.go` without the catalog-cache section)
- `plugins/subscriptions/qoqo/identity.go` (create — adapted copy)
- `plugins/subscriptions/qoqo/transport.go` (create — adapted copy)
- `plugins/subscriptions/qoqo/models.go` (create — adapted copy)
- `plugins/subscriptions/qoqo/usage.go` (create)
- `plugins/subscriptions/qoqo/qoqo_test.go` (create; add `config_test.go`,
  `transport_test.go`, `usage_test.go`, `models_test.go` as needed)
- `plugins/subscriptions/qoqo/frontend/index.ts` (create)
- `cmd/forebrain/plugins_local_gen.go` and
  `frontend/src/plugins/local_subscriptions.gen.ts` — **only** via
  `scripts/gen-subscription-plugins.sh` (generated; do not hand-edit)
- `plans/README.md` — status row only

**Out of scope** (do NOT touch, even though they look related):
- `plugins/subscriptions/qodercn/*`, `qkey/*`, `zcode/*`, `workbuddy/*` —
  copy code OUT of them; never refactor or "share" it by editing them. Each
  plugin is self-contained by design.
- `pkg/subscription/*`, `pkg/llm/*`, `pkg/config/*`, `pkg/gateway/*`,
  `pkg/tui/*` — the interfaces already support everything needed; no host
  change is required. If you believe a host change is needed, STOP.
- Anything under `~/Library/Application Support/QoQo/` or
  `/Applications/QoQo.app` — **read-only**, never write. The plugin reads
  `config.json` only; it never opens the `SEC1` vault files.
- `scripts/gen-subscription-plugins.sh` — run it, do not edit it.

## Git workflow

- Branch: `advisor/517-qoqo-subscription` (repo uses `dev`/`main`; advisor
  plans use `advisor/NNN-<slug>`).
- Commit per logical unit; conventional-commit style matching `git log`
  (e.g. `feat(subscription): add QoQo pool plugin`,
  `feat(migrate): import ZCode history`). One commit per step is fine.
- Do NOT push or open a PR unless the operator instructed it.

## Steps

### Step 1: Scaffold the config reader and the proxy seams

Create `plugins/subscriptions/qoqo/config.go`. It reads QoQo's plain-JSON
config and answers the proxy URL. Model the platform state-dir rules on
`qkey/auth.go:158-190`, but the QoQo directory is `…/QoQo` (no `state`
suffix) and the config is `config.json` at its root.

Target shape:

```go
package qoqo

// qoqoConfig is the part of QoQo's config.json the plugin reads.
type qoqoConfig struct {
	ProxyHost   string `json:"proxy_host"`
	ProxyPort   int    `json:"proxy_port"`
	EnableProxy bool   `json:"enable_proxy"`
	CNMode      bool   `json:"cn_mode_enabled"`
}

var (
	// ErrNoLocalInstall is returned when QoQo's config is absent or its proxy
	// is turned off: there is nothing local to import.
	ErrNoLocalInstall = errors.New("qoqo: no local QoQo install was found")
	// ErrCNModeUnsupported rejects QoQo's CN mode: only the international pool
	// routed through openapi.qoder.sh was validated.
	ErrCNModeUnsupported = errors.New("qoqo: QoQo 国内模式 (CN mode) is not supported; turn it off in QoQo — 请在 QoQo 中关闭国内模式")
)

// qoqoStateDir is the pure platform rule: QoQo keeps its state at
// ~/Library/Application Support/QoQo on macOS, %LOCALAPPDATA%/QoQo on
// Windows, and $XDG_DATA_HOME/QoQo (or ~/.local/share/QoQo) on Linux.
func qoqoStateDir(goos, home, localAppData, xdgData string) string { /* … */ }

// stateDir uses QOQO_STATE when set, otherwise qoqoStateDir(runtime.GOOS, …)
// with os.UserHomeDir/os.Getenv. Only QOQO_STATE is read — QODR_STATE belongs
// to qkey and points at a different app's state.
func stateDir() (string, error) { /* … */ }

// loadConfig reads QoQo's config.json. Wraps ErrNoLocalInstall when absent.
func loadConfig() (qoqoConfig, error) { /* os.ReadFile(filepath.Join(dir,"config.json")) … */ }

// proxyURL answers http://host:port, defaulting host to 127.0.0.1 and port to
// 8903 when the config omits them (port <= 0). ok=false when enable_proxy is
// false. Build host:port with net.JoinHostPort.
func (c qoqoConfig) proxyURL() (string, bool) { /* … */ }

// proxyTransport dials through QoQo's local MITM proxy. It is a var so tests
// substitute an httptest server's transport.
//
// The proxy is mandatory: an unparseable URL returns a transport that fails
// every request instead of falling back to a direct dial. Never set
// InsecureSkipVerify — system roots trust QoQo's mitmproxy CA (see Step 5).
var proxyTransport = func(proxyURL string) http.RoundTripper { /* … */ }

// proxyClient is the client for the non-streaming GET calls (usage, model
// listing). Chat does not use it: streaming responses must not carry a
// client-level timeout.
func proxyClient(proxyURL string) *http.Client {
	return &http.Client{Timeout: 30 * time.Second, Transport: proxyTransport(proxyURL)}
}
```

Notes:

- `proxyURL()` builds `"http://" + net.JoinHostPort(host, strconv.Itoa(port))`
  so IPv6 literals work. `proxyTransport` should cache one
  `*http.Transport{Proxy: http.ProxyURL(u)}` per URL in a `sync.Map` (reuse
  connections across turns); on `url.Parse` failure it must return a
  `http.RoundTripper` whose `RoundTrip` returns an error
  (`qoqo: invalid QoQo proxy URL …`), never `http.DefaultTransport`.
- `CNMode` is checked by `importLocal` (Step 3), not by `loadConfig`.
- There is no extra test-seam var or env var beyond `QOQO_STATE`: tests use
  `t.Setenv("QOQO_STATE", dir)`.

**Verify**: `CGO_ENABLED=1 /usr/local/go/bin/go build ./plugins/subscriptions/qoqo/`
→ exit 0 (the package compiles even before `plugin.go` exists).

### Step 2: Copy the protocol crypto (minus the local catalog cache)

Copy `plugins/subscriptions/qodercn/crypto.go` to
`plugins/subscriptions/qoqo/crypto.go` with these edits:

1. `package qodercn` → `package qoqo`; every `qodercn:` error-message prefix
   → `qoqo:`.
2. Delete the trailing **model-cache section** (from the comment
   `// The local model cache (~/.qoder-cn/.models/<uid>/catalog-v7) format:`
   through the end of `EncryptModelCache`): `modelCacheMagic`,
   `modelCacheHKDFSalt`, `modelCacheHKDFInfo`, `modelCacheKeyLength`,
   `DecryptModelCache`, `EncryptModelCache`. The QoQo plugin never reads the
   official client's catalog cache. Drop the imports that only that section
   used: `crypto/hkdf`, `crypto/sha256`, and `io`.
3. Rewrite the package doc comment (`crypto.go:1-13`): describe the QoQo
   plugin and the shared Qoder protocol codec — do not name Qoder CN,
   `qodercn`, or `~/.qoder-cn`.

Change nothing else — the RSA public key, the `customAlpha` alphabet,
`EncodePayload`/`DecodePayload`, `GenerateRuntimeAuthFields`,
`SignCosyBearer`, `CredentialEncrypt/Decrypt` are protocol constants and pure
functions validated against the international gateway. The `RuntimeAuthInput`
struct field order is wire order — do not reorder.

**Verify**: `grep -n "qodercn\|qoder-cn\|ModelCache" plugins/subscriptions/qoqo/crypto.go`
→ no matches. Do **not** run `go build` yet: the copied crypto calls the
identity constants and `newUUIDv4` that Step 3 creates, so the package build
gate is at the end of Step 3.

### Step 3: Identity, the fabricated credential, and the stored sign-in

Create `plugins/subscriptions/qoqo/identity.go`, adapted from
`qodercn/identity.go`:

- Keep `CosyVersion`, `ClientType`, `BusinessProduct`, `BusinessType`,
  `DefaultScene`, `UserAgent`, `MachineIdentity`, `MachineOS()`,
  `machineHostname()`, `syncOnceString`, `newUUIDv4()`, `mustUUIDv4()`,
  `PrepareSpec`, `PrepareRequestHeaders` (the header suite is identical).
  Change every `qodercn:` error prefix in the copied code to `qoqo:`
  (including `identity.go:183` and `:235`).
- Set `GatewayBaseURL = "https://openapi.qoder.sh"` (a `var`, overridable in
  tests) and add
  `func openapiURL(path string) string { return strings.TrimRight(GatewayBaseURL, "/") + path }`
  for the non-`/algo` paths (usage, import probe). **Remove**
  `AuthPageBaseURL`, `OAuthClientID`, `QoderHomeDir`, `qoderHomeOverride`,
  `probeLocalMachineIdentity`, `umidCache` — there is no official-client probe
  and no browser flow.
- `LoadOrCreateMachineIdentity(forebrainHome)` keeps only the local-file
  branch: read/create `<forebrainHome>/qoqo-machine.json` with a UUIDv4
  `MachineID` and `MachineType: ClientType` (drop the `~/.qoder-cn` probe and
  the `qodercn-machine.json` filename).
- Rewrite every doc comment copied from `qodercn/identity.go` that names Qoder
  CN or `~/.qoder-cn` (the package header at lines 1-5 and the functions
  above).
- Define the credential the transport signs with. It needs the two
  organization fields `PrepareRequestHeaders` reads (kept empty for the
  fabricated identity):

```go
// Credentials is the fabricated client identity QoQo re-signs. The token is a
// placeholder, never a real Qoder credential; QoQo swaps in the pool card.
type Credentials struct {
	UID              string
	OrganizationID   string
	OrganizationTags []string
	EncryptUserInfo  string
	CosyKey          string
}

// dummyToken is the placeholder OAuth token the fabricated identity seals. It
// is synthetic, not a secret, and never reaches the gateway as a real
// credential: QoQo re-signs every COSY request with the active pool card.
const dummyToken = "jt-dummytoken123"

// fabricateCredentials builds the runtime auth fields from a stable local UID.
func fabricateCredentials(uid string) (Credentials, error) {
	enc, key, err := GenerateRuntimeAuthFields(RuntimeAuthInput{
		UID: uid, SecurityOAuthTok: dummyToken, DataPolicyAgreed: true,
	})
	if err != nil {
		return Credentials{}, err
	}
	return Credentials{UID: uid, EncryptUserInfo: enc, CosyKey: key}, nil
}
```

`dummyToken` is the exact `jt-`-prefixed placeholder the live probes sent to
`/sash/api/v2/me/usage` and the chat path. It is not a credential.

Create `plugins/subscriptions/qoqo/auth.go` for the stored sign-in record.
Name the stored record **`SignIn`** (the wire type in `identity.go` is
`Credentials`; do not also define a `Credential` type). The record holds no
token — QoQo owns the card identity — and no plan fields:

```go
const credentialSection = "auth.qoqo"

// SignIn is the stored QoQo sign-in: that this machine imported its local
// QoQo install, and the proxy URL observed at import. It holds no token —
// QoQo owns the card identity.
type SignIn struct {
	ProxyURL   string    `json:"proxy_url"`
	ObtainedAt time.Time `json:"obtained_at"`
}

func signInPath(home string) string { return filepath.Join(home, "qoqo.json") }
func loadSignIn(ctx context.Context, db *sql.DB, home string) (SignIn, bool, error)
func saveSignIn(ctx context.Context, db *sql.DB, home string, s SignIn) error
func clearSignIn(ctx context.Context, db *sql.DB, home string) error
```

Copy the dual-home logic from `qkey/auth.go:82-154` verbatim apart from those
names: `state.ConfigStore{DB}` section `credentialSection`, file `0600`/dir
`0700` under `home`, fresher `ObtainedAt` wins on load, `db != nil` guards.
The stable fabricated UID is **not** stored: it is
`LoadOrCreateMachineIdentity(home).MachineID` (used by `send`, Step 4).

`importLocal(ctx context.Context) (SignIn, error)` is the whole sign-in. It
makes one non-streaming GET and **no** plan call:

1. `cfg, err := loadConfig()`; wrap `ErrNoLocalInstall` when absent.
2. If `cfg.CNMode` → return `ErrCNModeUnsupported`.
3. `proxy, ok := cfg.proxyURL()`; if `!ok` → wrap `ErrNoLocalInstall` with
   "enable QoQo's proxy — 请在 QoQo 中开启代理".
4. TCP-dial the proxy host:port with a 2s timeout:
   `u, _ := url.Parse(proxy); conn, err := net.DialTimeout("tcp", u.Host, 2*time.Second)`
   (close `conn` on success). On failure → wrap `ErrNoLocalInstall` with
   "the QoQo engine is not listening on <host:port> — 请先启动 QoQo".
5. `GET openapiURL("/sash/api/v2/me/usage")` with header
   `Authorization: Bearer `+dummyToken, sent with
   `proxyClient(proxy).Do(req.WithContext(ctx))`. Require `200`; any other
   status is an error naming the status (do not echo the body). Drain and
   close the body (`io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))`);
   `isQuotaExceeded:true` is **not** an error (the pool may switch cards).
   The usage JSON is decoded later in Step 7; import only proves the proxy
   and bearer reach the pool.
6. Return `SignIn{ProxyURL: proxy, ObtainedAt: time.Now().UTC()}, nil`.

Sign-in never reads QoQo's vault files, never prints the config, and never
logs the token.

**Verify**: `CGO_ENABLED=1 /usr/local/go/bin/go build ./plugins/subscriptions/qoqo/`
→ exit 0.

### Step 4: The transport (proxy dialer + RemoteChatAsk + SSE unwrap)

Create `plugins/subscriptions/qoqo/transport.go`, adapted from
`qodercn/transport.go`:

- Copy `openAIChatRequest`, `wireMessage`, `textOf`, `remoteModelConfig`,
  `remoteChatContext`, `remoteChatContextExtra`, `remoteParameters`,
  `remoteChatAsk`, `buildRemoteChatAsk`, `ensureToolCallContents`,
  `modelDisplayName`, `sseEnvelope`, `scanQoderFrames`,
  `unwrapQoderSSEStream`, `streamedChunk`, `assembledToolCall`,
  `assembledCompletion`, `assembledChoice`, `assembledMessage`,
  `assembleQoderCompletion`, `unwrapSSEPayload`, `qoderFailure`,
  `qoderFailureDetails`, `qoderEnvelopeFailure`, `unwindJSONString`, and the
  `inferPath`/`inferSignPath`/`sessionType` constants — verbatim, except:
  change `qodercn:` prefixes → `qoqo:` and
  `llm.Lookup("qodercn", …)` → `llm.Lookup("qoqo", …)`, change the
  `staticQoderModels()` call inside `modelDisplayName`
  (`qodercn/transport.go:424`) to `staticQoQoModels()` (Step 6's table), and
  rewrite copied doc comments that name Qoder CN or `qodercn`.
- `Transport{Home string; DB *sql.DB}` with
  `OwnsUserAgent() bool { return true }`. **Do not** give it `base`/`SetBase`:
  the compat client uses an injected transport standalone when it has no
  `SetBase` (`pkg/llm/openai/compat_llm.go:62-66`), and the client's base
  chain ends in `http.DefaultTransport`, which would bypass QoQo's proxy.
  Wrap the proxy transport with the host's watchdog/tracing wrapper instead:

```go
// roundTripper dials through QoQo's local MITM proxy, which re-signs the
// request with the active pool card. The proxy is mandatory: never fall back
// to http.DefaultTransport (a direct dial bypasses the pool). System TLS roots
// trust QoQo's mitmproxy CA on macOS; never set InsecureSkipVerify.
//
// llm.WrapHTTPTransport re-adds the stream watchdog and the process-installed
// tracing wrapper that the compat client would otherwise install around its
// base chain. The other compat wrappers (CacheUsageTransport,
// normalizeOpenAICompatReasoningRoundTripper, enableThinkingChatRoundTripper,
// native media) are intentionally not applied: they expect the OpenAI
// /chat/completions shape, while this transport rewrites the request to the
// COSY RemoteChatAsk envelope and unwraps the COSY SSE envelope itself.
func (t *Transport) roundTripper(proxyURL string) http.RoundTripper {
	return llm.WrapHTTPTransport(proxyTransport(proxyURL))
}
```

- `RoundTrip` (`qodercn/transport.go:59-104`): after decoding the OpenAI
  request body and `chat`, load the stored sign-in once:

```go
signIn, ok, err := loadSignIn(req.Context(), t.DB, t.Home)
if err != nil {
	return nil, err
}
if !ok || signIn.ProxyURL == "" {
	return nil, errors.New("qoqo: no QoQo sign-in is stored; run /connect to sign in")
}
```

  Pass `signIn` to `send`, and **remove** the 401/403
  `ForceRefreshCredentials` retry. If `send`'s response status is 401 or 403,
  drain/close the body (`io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))`;
  do not echo it) and return
  `&llm.APIError{StatusCode: resp.StatusCode, Message: "qoqo: QoQo 未用号池卡片签名（请确认引擎在运行且号池有可用卡片） — the QoQo proxy did not sign the request with a pool card; check that the QoQo engine is running and the pool has an active card"}`.
  Otherwise keep the non-SSE passthrough, the `!chat.Stream` fold via
  `assembleQoderCompletion`, and the streaming unwrap.
- `send(ctx, chat, model, signIn)`:
  - `identity := LoadOrCreateMachineIdentity(t.Home)`;
  - `creds, err := fabricateCredentials(identity.MachineID)`;
  - build `remoteChatAsk` with `buildRemoteChatAsk`, encode with
    `EncodePayload`, sign with
    `PrepareRequestHeaders(creds, identity, PrepareSpec{Path: inferPath,
    EncodedBody: encoded, SignPath: inferSignPath, ModelKey: model,
    ModelSource: "system"})`;
  - POST with `ctx`, using
    `&http.Client{Transport: t.roundTripper(signIn.ProxyURL)}` — no
    client-level timeout (streaming; the request context governs).

**Verify**: `grep -n "ForceRefreshCredentials\|SetBase" plugins/subscriptions/qoqo/transport.go`
→ no matches, and `gofmt -l plugins/subscriptions/qoqo/transport.go` prints
nothing. Do **not** run `go build` here: the copied builder calls
`inputLimitOf`/`staticQoQoModels`, which Step 6 creates; the package build
gate is at the end of Step 6.

### Step 5: TLS fallback note (no code unless needed)

The default system cert pool trusts QoQo's CA on macOS (validated). If a
target machine does not trust it (TLS `x509: certificate signed by unknown
authority` through the proxy), the fallback is to load the mitmproxy CA into
the transport's `TLSClientConfig.RootCAs`:

```go
// only if system trust fails:
out, _ := exec.Command("/usr/bin/security", "find-certificate", "-a",
	"-c", "mitmproxy", "-p").Output() // searches the default (login) keychain
pool := x509.NewCertPool()
if !pool.AppendCertsFromPEM(out) {
	// STOP and report: no mitmproxy CA was found to trust
}
// &http.Transport{Proxy: …, TLSClientConfig: &tls.Config{RootCAs: pool}}
```

Do not add this unless the plain system-trust transport actually fails on the
target. Never use `InsecureSkipVerify: true` in shipped code. On non-darwin
targets there is no validated CA-extraction command: if system roots reject
the proxy there, STOP and report instead of guessing a trust-store path.

**Verify**: no command — this step changes nothing unless system trust fails.
If it fails, follow the STOP condition below; do not add code speculatively.

### Step 6: Models — listing through the proxy + static fallback

Create `plugins/subscriptions/qoqo/models.go`, adapted from
`qodercn/models.go`:

- Copy `modelListLimit`, `qoderModelRecord`, `qoderContextTier`,
  `qoderThinkingConfig`, `qoderThinkingEffort`, `thinking()`,
  `reasoningEffortOrder`, `modelListResponse`, `scenePreference`,
  `productionContextTiers`, `contextWindow()`, `thinkingLevels()`,
  `effortLevels()`, `thinkingCanBeDisabled()`, `toLLMModel`,
  `decodeModelList`, `installBuiltinModels`, `setModelInputLimits`,
  `inputLimitOf`, `defaultMaxOutputTokens`, and the
  `modelInputLimitsMu`/`modelInputLimits` var pair — verbatim except
  `qodercn:` prefixes → `qoqo:` and the provider id `"qoqo"` in
  `installBuiltinModels`/`llm.SetBuiltinModels`/`llm.Lookup`. Rewrite copied
  doc comments that name Qoder CN or `qodercn`.
- **Delete** `readCatalogCache` (it reads `~/.qoder-cn` via the removed
  `QoderHomeDir`/`DecryptModelCache`), `fetchModelList` entirely (its body
  needs the removed `EnsureFreshCredentials`; `FetchModels` below replaces
  it), the `os` and `path/filepath` imports (only the cache read used them),
  and the package doc comment's catalog-cache paragraph. Rewrite the package
  doc comment so it names neither Qoder CN nor catalog-v7.
- `requestModelList` becomes:

```go
func requestModelList(ctx context.Context, proxyURL string, creds Credentials, identity MachineIdentity) ([]qoderModelRecord, int, error)
```

  It builds the URL + headers with
  `PrepareRequestHeaders(creds, identity, PrepareSpec{Path: "/api/v2/model/list?Encode=1", SignPath: "/api/v2/model/list"})`,
  creates `http.NewRequestWithContext(ctx, http.MethodGet, url, nil)`, assigns
  `req.Header = headers`, and sends with `proxyClient(proxyURL).Do(req)` (no
  401 retry). Non-200 → `*llm.APIError{StatusCode, Message}` naming the status
  and a trimmed body, exactly like `qodercn/models.go:290-297`; the success
  path reads at most `modelListLimit`, decodes with `decodeModelList`, and
  errors when zero records came back.
- `FetchModels(ctx context.Context, db *sql.DB, home string) ([]qoderModelRecord, error)`
  never returns an error; it resolves in this order:
  1. `signIn, ok, err := loadSignIn(ctx, db, home)` → if `err != nil || !ok ||
     signIn.ProxyURL == ""`, return `staticQoQoModels(), nil`.
  2. `identity := LoadOrCreateMachineIdentity(home)`;
     `creds, err := fabricateCredentials(identity.MachineID)`; on error return
     the static table.
  3. `records, _, err := requestModelList(ctx, signIn.ProxyURL, creds, identity)`;
     on error or `len(records) == 0`, return the static table; else `records`.
- `staticQoQoModels()` — the international fallback. The live `app` scene
  captured during planning (use these; `context_config` tiers
  200K/400K/1M as in `productionContextTiers`):

```go
func staticQoQoModels() []qoderModelRecord {
	return []qoderModelRecord{
		{Key: "auto", DisplayName: "Auto", MaxInputTokens: 200000, IsVL: true, IsDefault: true, Contexts: productionContextTiers},
		{Key: "ultimate", DisplayName: "Ultimate", MaxInputTokens: 1000000, IsVL: true, IsReasoning: true, Contexts: productionContextTiers,
			Thinking: thinking(true, "high", "low", "medium", "high", "xhigh", "max")},
		{Key: "fast", DisplayName: "Fast", MaxInputTokens: 200000, IsVL: true, Contexts: productionContextTiers},
		{Key: "efficient", DisplayName: "Efficient", MaxInputTokens: 200000, IsVL: true, Contexts: productionContextTiers},
		{Key: "smodel", DisplayName: "Sonus", MaxInputTokens: 200000, IsVL: true, Contexts: productionContextTiers},
		// The named-vendor aliases the international listing also carries
		// (same keys qodercn's static table uses); keep them so offers exist
		// for the models the pool unlocks beyond the app scene:
		{Key: "qmodel_latest", DisplayName: "Qwen4-Max-Preview", MaxInputTokens: 1000000, IsVL: true, IsReasoning: true, Contexts: productionContextTiers,
			Thinking: thinking(true, "xhigh", "xhigh", "high", "low")},
		{Key: "qmodel_38max", DisplayName: "Qwen3.8-Max", MaxInputTokens: 180000, IsVL: true, IsReasoning: true, Contexts: productionContextTiers,
			Thinking: thinking(true, "medium", "xhigh", "low", "medium")},
	}
}

var defaultCheckedModels = map[string]bool{"auto": true, "ultimate": true, "qmodel_latest": true}
```

  (The live listing is the authority; the static table only needs to be a
  believable fallback. Prefer the live `app` scene when it answers.)

**Verify**: `CGO_ENABLED=1 /usr/local/go/bin/go build ./plugins/subscriptions/qoqo/`
→ exit 0.

### Step 7: Usage — the credits meter

Create `plugins/subscriptions/qoqo/usage.go`. Model the structure on
`zcode/usage.go:45-64`:

```go
// qoqoUsage answers the pool's remaining credits.
//
// found is false when this machine holds no sign-in: the vendor is not asked.
// A request failure returns found=true with the error, matching zcodeUsage.
func qoqoUsage(ctx context.Context, env subscription.Env) (subscription.Usage, bool, error) {
	signIn, ok, err := loadSignIn(ctx, env.DB, env.Home)
	if err != nil {
		return subscription.Usage{}, false, err
	}
	if !ok || signIn.ProxyURL == "" {
		return subscription.Usage{}, false, nil
	}
	envelope, err := fetchPoolUsage(ctx, signIn.ProxyURL)
	if err != nil {
		return subscription.Usage{}, true, err
	}
	return usageFromEnvelope(envelope), true, nil
}
```

`fetchPoolUsage(ctx, proxyURL)`:

- `GET openapiURL("/sash/api/v2/me/usage")` with header
  `Authorization: Bearer `+dummyToken, sent with
  `proxyClient(proxyURL).Do(req.WithContext(ctx))`. Plain bearer suffices on
  this path (no COSY needed — validated).
- Non-200 → error naming the status and a bounded snippet of the body
  (`io.LimitReader(resp.Body, 1<<16)`, then close); the gateway turns this
  into its 503 response and the account line stays visible.
- Decode the body with `json.Unmarshal` into:

```go
type usageEnvelope struct {
	QoderUsage struct {
		UserQuota       quotaBlock `json:"userQuota"`
		AddOnQuota      quotaBlock `json:"addOnQuota"`
		ExpiresAt       int64      `json:"expiresAt"`
		IsQuotaExceeded bool       `json:"isQuotaExceeded"`
		UsageType       string     `json:"usageType"`
	} `json:"qoderUsage"`
}

type quotaBlock struct {
	Remaining float64 `json:"remaining"`
	Total     float64 `json:"total"`
	Used      float64 `json:"used"`
	Unit      string  `json:"unit"`
}
```

`usageFromEnvelope(env)` maps to
`subscription.Usage{Models: []subscription.ModelUsage{…}}`:

- One row for the plan pool, always:
  - `Model: ""` (the pool meters credits plan-wide, not per model),
  - `Name: "Credits"` — **must be non-empty**: the frontend meter skips rows
    whose `Name` and `Model` are both empty
    (`frontend/src/lib/subscriptionUsage.ts`),
  - `RemainingUnits: ptr(int64(math.Round(userQuota.Remaining)))`,
    `TotalUnits: ptr(int64(math.Round(userQuota.Total)))`,
  - `RemainingPercent: remainingPercent(userQuota.Remaining, userQuota.Total)`,
  - `ResetsAt: resetTime(expiresAt)`.
- A second row `Name: "Add-on"` when `addOnQuota.Total > 0`, same unit/percent
  mapping and the same `ResetsAt`.
- Helpers, following `zcode/usage.go:230-247` and `:274-284`:
  - `func ptr[T any](v T) *T { return &v }` — the unit/percent fields are
    pointers.
  - `remainingPercent(remaining, total float64) *int`: nil when `total <= 0`;
    else `pct := int(math.Round(100 * remaining / total))`, clamped 0..100,
    pointer to it.
  - `resetTime(ms int64) time.Time`: zero when `ms <= 0`; else
    `time.UnixMilli(ms).UTC()`. Never emit a 1970 timestamp.
- `IsQuotaExceeded` needs no special casing: an exhausted pool maps to
  `remaining == 0` → 0%; QoQo switches cards on its own.
- Live fixture check: `remaining:2990, total:3100` → `RemainingPercent` is
  exactly **96** (`100*2990/3100 = 96.45`, rounded), `RemainingUnits=2990`,
  `TotalUnits=3100`; `expiresAt:1799953110000` → UTC of that millisecond;
  `addOnQuota{remaining:100,total:100}` → an `Add-on` row at 100%.

**Verify**: `CGO_ENABLED=1 /usr/local/go/bin/go build ./plugins/subscriptions/qoqo/`
→ exit 0.

### Step 8: The front door — plugin.go

Create `plugins/subscriptions/qoqo/plugin.go`, structurally copying
`qkey/plugin.go` (local-import sign-in) with `qodercn/plugin.go`'s Offers:

- `init()`:
  - `installBuiltinModels(staticQoQoModels())` (so capability rows exist
    before the first live listing, like `qodercn/plugin.go:30`);
  - `config.RegisterProviderPlugin(config.BuiltinProvider{ID: "qoqo",
    Label: "QoQo", LabelZH: "QoQo 号池", Hint: "Use the credits of your local
    QoQo card pool", LoginBacked: true, Endpoints: []config.ProviderEndpoint{{
    BaseURL: GatewayBaseURL, ChoiceLabel: "Sign in with QoQo", Hint: "Import
    the local QoQo proxy; requests bill its active pool card"}}})`;
  - `llm.RegisterProviderFactory("qoqo", newQoQoLLM)`;
  - `subscription.Register(qoqoSubscription{})`.
  Use `GatewayBaseURL` (not a literal) so one host constant feeds the header
  builder, the provider endpoint, and offers.
- `newQoQoLLM(req llm.ProviderLLMRequest) (llm.LLM, error)`:
  `home.Root()` → `&Transport{Home: root}` →
  `openai.NewCompatLLMWithTransport("", GatewayBaseURL, req.Model, 0,
  req.MaxOutputTokens, "", req.ParamsJSON, transport)`.
- `qoqoSubscription` methods:
  - `ID() "qoqo"`; `Label() ("QoQo", "QoQo 号池")`;
    `Flows() []string{subscription.FlowDeviceCode}`.
  - `Probe`: load sign-in only (no network — mirror `qkey/plugin.go:79-88`);
    absent → `SignInMissing`, present → `SignInUsable`, load error →
    `SignInUnreachable`.
  - `Account`:

```go
func (qoqoSubscription) Account(ctx context.Context, env subscription.Env) (subscription.Account, bool, error) {
	_, ok, err := loadSignIn(ctx, env.DB, env.Home)
	if err != nil || !ok {
		return subscription.Account{}, false, err
	}
	return subscription.Account{Name: "QoQo 号池"}, true, nil
}
```

    `Name` is the whole visible account line (surfaces show only `Name` since
    `d0610d7f`); leave `Detail` and `PlanExpiresAt` zero. Never show the
    rotating card email. `found` is true iff a sign-in is stored.
  - `Logout`: `clearSignIn(ctx, env.DB, env.Home)`; then if `loadConfig()`
    succeeds → `fmt.Errorf("%w: the local QoQo install is still here and will
    be imported again next sign-in", subscription.ErrExternalLogin)`. A
    missing config is not an error.
  - `Start`: goroutine `signIn, err := importLocal(flowCtx)`; if `err == nil`,
    `err = saveSignIn(flowCtx, env.DB, env.Home, signIn)`; store `err` under
    the login handle's mutex and close `done`. The `qoqoLogin` handle copies
    `qkeyLogin` (`qkey/plugin.go:148-183`): `AuthorizeURL() ""`,
    `UserCode() ""`, `Submit` errors "reads the local QoQo proxy; there is no
    code to paste", `Wait`/`Cancel` identical.
  - `Offers`: `records, err := FetchModels(ctx, env.DB, env.Home)` →
    `installBuiltinModels(records)` → build `[]subscription.Offer` exactly
    like `qodercn/plugin.go:227-254` (copy `qoderModalities` as
    `qoqoModalities`): Subscription/Provider `"qoqo"`, Model `record.Key`, Name
    `record.DisplayName`, BaseURL `GatewayBaseURL`, APIPath
    `"/algo/api/v2/service/pro/sse/agent_chat_generation"`, ContextWindow
    `record.contextWindow()`, Modalities
    `llm.Modalities{llm.ModalityImage: record.IsVL}`, Default
    `defaultCheckedModels[record.Key] || record.IsDefault`,
    Efforts/DefaultEffort/ReasoningOff from `record.thinkingLevels()`.
  - `Provision`: `subscription.ProvisionRows(ctx, env, offers, "qoqo")`.
  - `RefreshKey`: `subscription.ErrNoKeyToRefresh`.
  - `Usage(ctx context.Context, env subscription.Env) (subscription.Usage, bool, error)`:
    `return qoqoUsage(ctx, env)` (makes `qoqoSubscription` satisfy
    `subscription.UsageReader`).

**Verify**:

- `scripts/gen-subscription-plugins.sh` → prints
  `gen-subscription-plugins: 5 Go plugin(s), 4 frontend plugin(s) bridged`
  (from the 4-plugin base at `b4c02be3`: the Go count is the baseline +1;
  qoqo's `frontend/index.ts` is not created until Step 9).
- `CGO_ENABLED=1 /usr/local/go/bin/go build -o /tmp/forebrain-517 ./cmd/forebrain`
  → exit 0.

### Step 9: The frontend plugin definition

Create `plugins/subscriptions/qoqo/frontend/index.ts`, mirroring
`qkey/frontend/index.ts`:

```ts
import type { SubscriptionFrontendPlugin } from '../../../../frontend/src/plugins/subscriptionPlugin'

const qoqoPlugin: SubscriptionFrontendPlugin = {
  id: 'qoqo',
  describe: (locale) =>
    locale === 'zh'
      ? '读取本机 QoQo 代理，导入号池积分并同步可用模型'
      : 'Import your local QoQo proxy and list the models its card pool serves',
  waitingHint: (locale) =>
    locale === 'zh'
      ? '正在探测本机 QoQo 引擎与号池余量，请确认 QoQo 已启动且代理已开启。'
      : 'Probing the local QoQo engine and pool balance. Make sure QoQo is running with its proxy enabled.',
  hideEmptyUserCode: true,
}

export default qoqoPlugin
```

**Verify**:

- `scripts/gen-subscription-plugins.sh` → prints
  `gen-subscription-plugins: 5 Go plugin(s), 5 frontend plugin(s) bridged`,
  and `grep -n qoqo frontend/src/plugins/local_subscriptions.gen.ts` matches.
- `cd frontend && corepack pnpm typecheck` → exit 0, no errors (`pnpm install
  --frozen-lockfile` first only if `frontend/node_modules` is missing).

### Step 10: Tests

Write `plugins/subscriptions/qoqo/qoqo_test.go` (plus `config_test.go`,
`transport_test.go`, `usage_test.go`, `models_test.go` as convenient). Model
the scaffolding on `plugins/subscriptions/qkey/qkey_test.go` and
`plugins/subscriptions/qodercn/qodercn_test.go` (`httptest.Server`, temp
`home`, `state.ConfigStore` test DB, `t.Setenv`).

The only test seams are the ones earlier steps define:

- `GatewayBaseURL` (identity.go `var`) — set to the `httptest.Server.URL`.
- `proxyTransport` (config.go `var`) — override to return
  `srv.Client().Transport`, so the proxy is bypassed and requests reach the
  test server directly.
- `QOQO_STATE` (env) — point `stateDir()`/`loadConfig()` at a temp dir
  containing a `config.json` fixture.

Every case that expects **no** local install must call
`t.Setenv("QOQO_STATE", t.TempDir())` before acting: this planning machine has
QoQo installed, so the default `stateDir()` would otherwise find the real
`config.json` and the assertion would test the wrong thing.

Copy these helpers into `qoqo_test.go`:

```go
// withGateway points the plugin at an httptest server and bypasses the proxy
// dial for the duration of the test.
func withGateway(t *testing.T, h http.Handler) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(h)
	oldBase, oldTransport := GatewayBaseURL, proxyTransport
	GatewayBaseURL = srv.URL
	proxyTransport = func(string) http.RoundTripper {
		if tr := srv.Client().Transport; tr != nil {
			return tr
		}
		return http.DefaultTransport
	}
	t.Cleanup(func() {
		GatewayBaseURL, proxyTransport = oldBase, oldTransport
		srv.Close()
	})
	return srv
}

// writeQoQoConfig writes QoQo's config.json under a temp QOQO_STATE dir.
func writeQoQoConfig(t *testing.T, proxyHost string, proxyPort int, enable, cnMode bool) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("QOQO_STATE", dir)
	raw, _ := json.Marshal(map[string]any{
		"proxy_host": proxyHost, "proxy_port": proxyPort,
		"enable_proxy": enable, "cn_mode_enabled": cnMode,
	})
	if err := os.WriteFile(filepath.Join(dir, "config.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}
```

Cover at minimum:

- `config.go`:
  - `qoqoStateDir` for darwin/windows/linux inputs (pure function — all three
    branches run on any host);
  - `stateDir` prefers `QOQO_STATE`;
  - `proxyURL()` defaults: empty host → `127.0.0.1`, `proxy_port` 0 → 8903;
    `enable_proxy:false` → ok=false; an IPv6 host is bracketed by
    `net.JoinHostPort`;
  - `loadConfig` with `QOQO_STATE` pointing at an empty dir →
    `errors.Is(err, ErrNoLocalInstall)`.
- `crypto.go`: copy the golden-vector tests from
  `qodercn/qodercn_test.go:72-220` (`TestCryptoCredentialEncryptGoldenVector`,
  `TestCryptoRuntimeAuthInputFieldOrderIsTheWasmOne`,
  `TestCryptoGenerateRuntimeAuthFieldsShape`,
  `TestCryptoEncodePayloadGoldenVector`,
  `TestCryptoPayloadRoundTripAllLengths`,
  `TestCryptoSignCosyBearerGoldenVectors`), adjusting only the package name
  and `qoqo:`/`qodercn:` strings. Do **not** copy
  `TestCryptoModelCacheRoundTripAndFraming` — the cache cipher is gone.
- `auth.go`:
  - `saveSignIn`/`loadSignIn` dual-home: DB row and `<home>/qoqo.json`; the
    fresher `ObtainedAt` wins; `clearSignIn` removes both;
  - `importLocal`:
    - config absent → `ErrNoLocalInstall`; `enable_proxy:false` →
      `ErrNoLocalInstall`; `cn_mode_enabled:true` → `ErrCNModeUnsupported`;
    - proxy not listening → `ErrNoLocalInstall`;
    - happy path: open `ln, err := net.Listen("tcp", "127.0.0.1:0")` (its
      address passes the TCP dial), `writeQoQoConfig` with its port, and
      `withGateway` serving `200` (any JSON body) → returns a `SignIn` whose
      `ProxyURL` is `http://127.0.0.1:<port>` and whose `ObtainedAt` is
      non-zero; close `ln` via `t.Cleanup`;
    - usage probe answers `500` → error, and no sign-in is saved.
- `transport.go`:
  - `withGateway` serving an SSE body:
    `data:{"headers":{"Content-Type":["application/json"]},"body":"<escaped OpenAI chunk JSON>","statusCodeValue":200,"statusCode":"OK"}\n\ndata:[DONE]\n\n`
    (escape `body` as a JSON string inside the envelope JSON). Seed a sign-in
    with `saveSignIn(ctx, nil, home, SignIn{ProxyURL: "http://127.0.0.1:1", ObtainedAt: time.Now()})`
    (the seam ignores the URL's reachability).
    - `stream:true` request → response is `text/event-stream`, every chunk is
      a plain OpenAI chunk (no `statusCodeValue`), ends `data: [DONE]`;
    - `stream:false` request → one `application/json` completion with the
      assembled content;
    - assert the server-side request carried `Authorization` starting
      `Bearer COSY.`, `X-Model-Key: <model>`, `Cosy-User`, and a body that
      `DecodePayload` turns into JSON with `stream:true`,
      `session_type:"qoderclicn"`, `chat_task:"FREE_INPUT"`;
    - a tool-only assistant message reaches the gateway with `content:""`
      (not `null`) — covers `ensureToolCallContents`;
    - `401` from the gateway → `errors.As(err, &apiErr)` with
      `apiErr.StatusCode == 401`; the server is called **once** (no refresh
      retry) and the response body is not leaked into the message;
    - no stored sign-in → error containing "no QoQo sign-in is stored".
- `models.go`:
  - `decodeModelList` on `{"app":[…],"chat":[…]}`, on the envelope shape, and
    on `{"models":[…]}` (a top-level JSON array is **not** a supported shape);
    the `app` scene wins; `contextWindow()` returns the largest
    `context_config` tier; `thinkingLevels()` maps efforts in
    `reasoningEffortOrder` with the off switch;
  - `FetchModels` with no sign-in returns `staticQoQoModels()` without
    touching the network (replace `proxyTransport` with a func that fails the
    test if called);
  - `FetchModels` with a sign-in and a live listing served by `withGateway`
    returns the live records; a `500` falls back to the static table;
  - `installBuiltinModels(staticQoQoModels())` publishes rows under provider
    `"qoqo"` (`_, ok := llm.Lookup("qoqo", "auto"); ok` must be true).
- `usage.go`:
  - the live fixture body (the exact JSON from "QoQo facts", with
    `remaining:2990, total:3100, expiresAt:1799953110000`, and
    `addOnQuota{remaining:100,total:100}`) served by `withGateway` + stored
    sign-in:
    - `found == true`, `err == nil`;
    - `Models[0]`: `Model == ""`, `Name == "Credits"`,
      `*RemainingUnits == 2990`, `*TotalUnits == 3100`,
      `*RemainingPercent == 96`,
      `ResetsAt.Equal(time.UnixMilli(1799953110000).UTC())`;
    - `Models[1]`: `Name == "Add-on"`, `*RemainingPercent == 100`;
  - `expiresAt:0` → `ResetsAt.IsZero()`; `total:0` → `RemainingPercent == nil`
    with `TotalUnits` pointing at 0; over-100/negative ratios clamp to
    100/0;
  - no sign-in → `found == false`, `err == nil`, server never called;
  - gateway `500` → `err != nil` and `found == true`.
- `plugin.go` surface (mirror `qkey_test.go:1196-1300`):
  - `Probe`: missing → `SignInMissing`; saved → `SignInUsable`;
  - `Account`: no sign-in → `ok=false`; saved sign-in →
    `Account.Name == "QoQo 号池"`, `Detail == ""`, `PlanExpiresAt.IsZero()`;
  - `Logout`: removes the sign-in; with `config.json` present returns
    `errors.Is(err, subscription.ErrExternalLogin)`; without config returns
    nil;
  - `Start` + `Wait` against a TCP listener + `withGateway` → signs in and
    saves; `Submit` returns the no-code error;
  - `Offers` returns one row per static/live record with
    `Subscription/Provider == "qoqo"`, `BaseURL == GatewayBaseURL`,
    `APIPath == "/algo/api/v2/service/pro/sse/agent_chat_generation"`;
  - `Provision` writes one login-backed row per offer (qkey test pattern);
  - `RefreshKey` returns `subscription.ErrNoKeyToRefresh`;
  - compile-time assertions that `qoqoSubscription` satisfies
    `subscription.UsageReader`, `subscription.AccountReader`, and
    `subscription.LogoutRemover`.

**Verify**: `CGO_ENABLED=1 /usr/local/go/bin/go test -tags fts5 ./plugins/subscriptions/qoqo/... -count=1`
→ `ok`, all new tests pass.

## Test plan

- New tests live in `plugins/subscriptions/qoqo/*_test.go`, modeled on
  `qkey/qkey_test.go` and `qodercn/qodercn_test.go` (httptest servers, temp
  home, test seams — never the real network or the real QoQo install). The
  seams are `GatewayBaseURL`, `proxyTransport`, and `QOQO_STATE`; the exact
  cases are listed in Step 10.
- Verification: `CGO_ENABLED=1 /usr/local/go/bin/go test -tags fts5 ./plugins/subscriptions/qoqo/... -count=1`
  → all pass; neighbor packages `qodercn`/`qkey` still pass (no regression).

## Done criteria

Machine-checkable. ALL must hold:

- [ ] `scripts/gen-subscription-plugins.sh` exits 0, prints
      `gen-subscription-plugins: 5 Go plugin(s), 5 frontend plugin(s) bridged`
      (from the 4-plugin base at `b4c02be3`; the delta is +1 Go, +1 frontend),
      and `grep -n qoqo cmd/forebrain/plugins_local_gen.go
      frontend/src/plugins/local_subscriptions.gen.ts` matches in both files.
- [ ] `CGO_ENABLED=1 /usr/local/go/bin/go build -o /tmp/forebrain-517 ./cmd/forebrain`
      exits 0.
- [ ] `CGO_ENABLED=1 /usr/local/go/bin/go test -tags fts5 ./plugins/subscriptions/qoqo/... -count=1`
      exits 0; tests cover config, crypto, auth (incl. `importLocal`),
      transport, models, usage, and the plugin surface
      (Probe/Account/Logout/Start/Offers/Provision/RefreshKey).
- [ ] `CGO_ENABLED=1 /usr/local/go/bin/go test -tags fts5 ./plugins/subscriptions/qodercn/... ./plugins/subscriptions/qkey/... -count=1`
      exits 0 (no regression in the copied-from neighbors).
- [ ] `cd frontend && corepack pnpm typecheck` exits 0.
- [ ] `grep -rnE "InsecureSkipVerify\s*:\s*true" plugins/subscriptions/qoqo/`
      returns no matches (TLS verification stays on; a comment may name the
      setting, code may not set it).
- [ ] `grep -rn "qodercn\|qoder-cn\|gateway.qoder.com.cn\|ForceRefreshCredentials\|readCatalogCache\|DecryptModelCache" plugins/subscriptions/qoqo/`
      returns no matches (CN host, package/error prefixes, official-client
      probe, catalog cache, and refresh loop are gone).
- [ ] `grep -rnE "session\.json|account_credentials|pool\.json|credential\.key|SEC1" plugins/subscriptions/qoqo/*.go`
      returns no matches (QoQo's vault files are never opened).
- [ ] No files outside the in-scope list are modified (`git status`).
- [ ] `plans/README.md` status row updated.
- [ ] **Live smoke (only on a machine with QoQo running, pool active):**
      build and run the harness (`CGO_ENABLED=1 go build -o /tmp/forebrain-517
      ./cmd/forebrain`), `/connect` → QoQo → sign in succeeds; the account
      line shows `QoQo 号池`; the usage meter shows the pool rows as
      `Credits <pct>%` and `Add-on <pct>%` plus the reset date (the rendered
      meter shows percentages and the reset date; the remaining/total unit
      numbers are only in the gateway JSON `remaining_units`/`total_units`);
      provisioning a model and sending one short chat completes and decrements
      the pool balance. If QoQo is not running, record this as "live smoke
      deferred — QoQo not available" rather than faking it.

## STOP conditions

Stop and report back (do not improvise) if:

- The `qodercn` source files named in "Current state" no longer match the
  excerpts (drift) — re-read them and report the delta before copying.
- The international gateway rejects the fabricated COSY identity through the
  proxy (chat returns 401/403 instead of 200) on a machine where the GET
  usage probe succeeds — this would mean QoQo's chat re-signing gates on
  something the probe didn't capture. Report the exact status/body; do not
  attempt to decrypt the vault or impersonate a real card.
- `openapi.qoder.sh` answers `404 Region Not Found` for the listing or chat
  through the proxy (the planning probe got 200; a different result means the
  QoQo version or region routing changed). Report; do not silently switch to
  `api.qoder.sh`.
- The sign-in usage probe (`/sash/api/v2/me/usage` with the dummy bearer)
  stops answering `200` (the planning probe got `200`). Report the status; do
  not try to sign with a real Qoder credential.
- QoQo is in CN mode (`cn_mode_enabled: true`) or the operator asks for CN
  mode support. Only the international pool was validated; report rather than
  loosening `ErrCNModeUnsupported`.
- The proxy TLS handshake fails with system roots AND the mitmproxy CA
  fallback (Step 5) also fails. Report; never ship `InsecureSkipVerify`.
- A step's verification fails twice after a reasonable fix attempt.
- The work appears to require editing an out-of-scope file (any `pkg/*`,
  another plugin, or QoQo's own state). The interfaces already support this
  plugin; a host change means the plan's premise is wrong — report it.
- You discover the QoQo "OpenAI reverse" port 8910 actually has a listener in
  the installed version (planning found it is a stub). If so, report — it may
  be a simpler surface, but do not pivot without confirmation.

## Maintenance notes

- **QoQo version drift.** The protocol was validated against v1.11.16. QoQo
  updates may change the proxy port default, the re-signing policy, or the
  upstream host. The config reader takes the port from `config.json` (not a
  hardcode), and `GatewayBaseURL` is a `var` — both are the first things to
  check if chat starts failing after a QoQo update. `SignIn.ProxyURL` is a
  snapshot taken at import; if the user changes QoQo's proxy port later, they
  must sign out and back in (a future plan could re-read `config.json` per
  request). The engine log (`~/Library/Logs/qoqo_rust/`) names the real
  upstream host/path per request.
- **Transport seam and wrapper chain.** `qoqo.Transport` deliberately has no
  `SetBase`, so the compat client uses it standalone instead of wrapping it in
  the base chain (`pkg/llm/openai/compat_llm.go:62-66`). `roundTripper` calls
  `llm.WrapHTTPTransport(proxyTransport(...))` itself to keep the stream
  watchdog and the process-installed tracing wrapper. If a host change adds a
  wrapper every provider client must apply (usage accounting, a new compat
  normalizer), diff the `roundTripperWithBase` chain in `compat_llm.go`
  against this transport and adopt what applies.
- **Shared protocol with qodercn.** `qoqo/crypto.go` is a deliberate copy of
  `qodercn/crypto.go` minus the local catalog-cache cipher. If the Qoder
  protocol codec/signature changes, BOTH copies must be updated. A reviewer
  should diff them when either changes. (They are separate packages by repo
  convention; do not merge them into a shared package without a separate plan
  — that touches out-of-scope hosts.)
- **Identity is fabricated, never a real credential.** `dummyToken` and the
  local UID are placeholders QoQo replaces. A reviewer must confirm no real
  Qoder token, card number, or vault key is ever read, stored, or logged.
  `Account` shows just `QoQo 号池` (surfaces render only `Account.Name` since
  `d0610d7f`); the rotating card email is never read or shown.
- **CN mode guard.** `importLocal` rejects `cn_mode_enabled: true` with
  `ErrCNModeUnsupported` because only the international pool behind
  `openapi.qoder.sh` was validated. A future plan may add CN support after a
  fresh probe; do not loosen the guard by guesswork.
- **Usage is a live call; Account/Probe are local.** Keep that split (it
  matches qkey/zcode): the account page must not spend credits or hit the
  network on every repaint. Only `Usage` and `Offers` call the gateway.
- **Deferred:** per-card switching UI, the 10605 queue/replay behavior, and
  SSE stall guards are QoQo's job (the engine owns them); the harness plugin
  deliberately does not reimplement them. If the pool exhausts mid-request,
  QoQo handles the switch; the plugin surfaces the gateway's answer. A future
  plan could expose QoQo's switch-history via its IPC, but that is a separate,
  larger surface and out of scope here.

## Implementation Status

- **Verdict**：**APPROVE**（2026-12-15；评审方在 worktree 复跑全部 done 判据、读完整个 diff 与五份测试文件，并亲自做真机 smoke；零修订轮）。
- **Worktree**：`.qoder/worktrees/agent-general-purpose-865eecc1`，分支 `advisor/517-qoqo-subscription`，基线 `b4c02be3`，评审期 tip `52a8b2f4`（7 commits：`83d086d9` config/seams、`062c3770` crypto/identity/import、`415243cb` transport/models、`065ca5fe` usage、`5e4861e1` plugin/frontend、`23298fff` `[DONE]` 修正、`52a8b2f4` tests）。worktree 建立在 main 的无 `plugins/` 提交（`bd2b8b8c`）上，执行器因此在 `b4c02be3` 新建分支，漂移检查为空。
- **合并（2026-12-15，owner 令「合并回主树 dev 分支，删除 worktree 和同名分支」）**：worktree 内 `git rebase --signoff b4c02be3` 给 7 个 commit 补 DCO `Signed-off-by: wubin1989 <328454505@qq.com>`（树与评审的 `52a8b2f4` 逐字节相同，新 tip `055865e4`：`3998a784` config/seams、`aaff2c94` crypto/identity/import、`dabd2c52` transport/models、`bf69a854` usage、`6ee2eda9` plugin/frontend、`80cf12bc` `[DONE]` 修正、`055865e4` tests）；主检出 `git merge --ff-only advisor/517-qoqo-subscription` 进 `dev`（`b4c02be3..055865e4`，16 文件 +4048/−2）。合并后主检出门禁复跑全绿：`gofmt -l plugins/subscriptions/qoqo cmd/forebrain` 无输出；`scripts/gen-subscription-plugins.sh` 5 Go/5 frontend 且代码路径 `git status` 干净；`go vet -tags fts5 ./plugins/subscriptions/qoqo/...` exit 0；`CGO_ENABLED=1 go build -o /tmp/forebrain-517 ./cmd/forebrain` exit 0；`qoqo`/`qodercn`/`qkey` 测试全 ok；`frontend && corepack pnpm typecheck` exit 0；三条合规 grep 无命中。worktree 与分支 `advisor/517-qoqo-subscription`、遗留的 `worktree-agent-general-purpose-865eecc1`（= `origin/main` `bd2b8b8c`，0 独有提交）均已删除，`.qoder/` 空目录已清，**未 push**。
- **范围**：16 文件 +4048/−2：`plugins/subscriptions/qoqo/{config,auth,crypto,identity,transport,models,usage,plugin}.go`、`frontend/index.ts`、5 个 `*_test.go`（14 个新文件），`cmd/forebrain/plugins_local_gen.go`（+1 行）与 `frontend/src/plugins/local_subscriptions.gen.ts`（+5/−1，qoqo 按字母序在第 3 位）均由 `scripts/gen-subscription-plugins.sh` 生成。无 `pkg/*`、无其他插件改动。

### 评审方复跑的 done 判据（worktree 内，HEAD `52a8b2f4`）

- `bash scripts/gen-subscription-plugins.sh` → `gen-subscription-plugins: 5 Go plugin(s), 5 frontend plugin(s) bridged`，exit 0；`grep -n qoqo cmd/forebrain/plugins_local_gen.go frontend/src/plugins/local_subscriptions.gen.ts` 两文件均命中；复跑后 `git status --short` 为空。
- `CGO_ENABLED=1 go build -o /tmp/forebrain-517 ./cmd/forebrain` → exit 0（仅 libtokenizers 的 link macOS 版本警告）。二进制 139,755,186 字节。
- `CGO_ENABLED=1 go test -tags fts5 ./plugins/subscriptions/qoqo/... -count=1` → `ok …/plugins/subscriptions/qoqo 0.431s`。
- `CGO_ENABLED=1 go test -tags fts5 ./plugins/subscriptions/qodercn/... ./plugins/subscriptions/qkey/... -count=1` → 两个包 `ok`。
- `cd frontend && corepack pnpm typecheck` → exit 0。
- `grep -rnE "InsecureSkipVerify\s*:\s*true" plugins/subscriptions/qoqo/`、`grep -rn "qodercn\|qoder-cn\|gateway.qoder.com.cn\|ForceRefreshCredentials\|readCatalogCache\|DecryptModelCache" plugins/subscriptions/qoqo/`、`grep -rnE "session\.json|account_credentials|pool\.json|credential\.key|SEC1" plugins/subscriptions/qoqo/*.go` → 全部无命中。
- 测试审计：五份测试都是承重断言——WASM golden 向量（`CredentialEncrypt`、`EncodePayload`、`SignCosyBearer` 的 b64+md5）、`PrepareRequestHeaders` 的 COSY 签名用独立 `signPreimageMD5` 复算、SSE 信封解包（6 行、末行 `data: [DONE]`、无 `statusCodeValue`、含 `choices`）、`RemoteChatAsk` 字段（`SessionType "qoderclicn"`、`ChatTask "FREE_INPUT"`、`ModelConfig.MaxInputTokens 180000`、`ContextLength 1_000_000`）、tool-only assistant 回合补 `content:""` 且不动 user 字节、401→`*llm.APIError` 不泄 body 且不重试、无登录不触网、双 home fresher-wins/clear、`importLocal` 的 CN mode/未监听/探针 500 不落盘、三种模型目录形状 + app 场景优先 + 顶层数组报错、静态表 efforts/default/off、`FetchModels` 无登录零网络/500 回落静态、usage fixture 2990/3100→96% + Add-on 100% + `ResetsAt` 毫秒、百分比 clamp 0..100 与 total=0→nil。`TestProvisionWritesOneRowPerOffer` 只断言返回 id 数（与 `qkey/qkey_test.go` 同款，非缺陷）。

### 真机 smoke（2026-12-15，评审方亲自；真实本机 QoQo 代理 `127.0.0.1:8903`，`cn_mode_enabled:false`，临时 forebrain home + `QOQO_STATE=""`；一次性 scratch test 跑完即删，worktree 保持干净）

- `importLocal` → `proxy=http://127.0.0.1:8903`，sign-in 落临时 home；`Account` → `Name:"QoQo 号池"`，`Detail:""`，`PlanExpiresAt` 零值。
- Usage：原始 `userQuota{Remaining:2747 Total:3200 Used:453}`、`addOn{Remaining:100 Total:100}`、`expiresAt:1799953110000`（2027-01-14 18:58:30 UTC）；渲染行 `Credits 86%` 与 `Add-on 100%`，`ResetsAt` 一致。
- 实时模型目录：`GET /algo/api/v2/model/list?Encode=1`（经代理）→ 200，解码 19 个模型（`auto,ultimate,fast,efficient,smodel,cmodel,qmodel_latest,qmodel_38max,qfmodel,mmodel_latest,jmodel,gmodel_latest,gmodel,gfmodel,kmodel_latest,dmodel,dfmodel,mmodel,xmodel`）；`Offers` 19 行，context window/efforts/default/off 全部正确。
- 短对话：`POST` 经 `Transport`（model `auto`，`stream:false`，`max_tokens:8`，user "Reply with the single word: ok"）→ 200 `chat.completion`，`content:"ok"`，`finish_reason:"stop"`，`usage.billable:true`，`credits:0.0011558557`。对话后立刻重读 usage：整数余额不变（2747/3200）——单条对话成本 0.00116 credits 远低于厂商 usage 块的整数粒度，非插件缺陷。
- **未驱动交互式 TUI**（`/connect` 面板渲染、积分表渲染、provision 后对话界面）——留待 owner 真机确认；上面的 smoke 直接调用了 TUI 会调用的同一批 Go 函数（`importLocal`/`Account`/`qoqoUsage`/`requestModelList`/`Offers`/`Transport.RoundTrip`）。

### 执行器记录的偏差与环境说明

- **commit `23298fff`（已判合理）**：`unwrapQoderSSEStream` 干净结束时总写 `data: [DONE]\n`（原 `qodercn` 只在 `!sawDone` 时写；`scanQoderFrames` 消费了上游 `[DONE]` 不转发，而计划 Step 10 要求客户端流以 `data: [DONE]` 收尾）。已核对 `pkg/llm/openai/compat_llm.go` 的流循环：以 `finish_reason` 定稿、normalizer 跳过 `[DONE]`，转发 `[DONE]` 是标准 OpenAI 终止符，行为安全。
- **gitignored 依赖**：worktree 缺 `third_party/libtokenizers`、`third_party/pdfium`、`assets/fonts`（gitignored）——执行器从主检出软链后 `CGO_ENABLED=1` 构建通过；frontend `node_modules` 软链主检出会让 `vue-tsc` 报 `ai-elements-vue` 的 TS2307，执行器改为 `CI=true corepack pnpm install --frozen-lockfile` 全新安装后 typecheck 通过。这些都在 gitignored 路径内，`git status` 干净。
- 维护提示见上文 Maintenance notes（QoQo 版本漂移、`SetBase` 缺省、`crypto.go` 与 qodercn 同源、CN mode 守卫、Usage 实调 vs Account/Probe 本地）。