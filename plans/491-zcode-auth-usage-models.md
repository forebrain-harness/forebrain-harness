# Plan 491: Implement the ZCode OAuth, project-token, quota and model-metadata foundation

> **Executor instructions**: Follow this plan step by step. Run every verification command and confirm its expected result before moving on. If a STOP condition occurs, stop and report; do not improvise a different protocol. This phase creates only the `plugins/subscriptions/zcode` foundation. It deliberately does not register a user-visible provider or generated bridge; plans 492 and 493 complete that path. When done, update this plan's row in `plans/README.md` only if the dispatcher did not reserve index maintenance.
>
> **Drift check (run first)**: `git diff --stat af8276cb -- plugins/subscriptions/zcode` and `git status --porcelain -- plugins/subscriptions/zcode`. Both must be empty. The baseline commit is `af8276cb8e1dd02a3d812c1c7ac3217d6b2606fd`. Uncommitted changes elsewhere in the shared tree are expected and are not this plan's drift. The only in-scope path is the new plugin directory.

## Status

- **Priority**: P1
- **Effort**: L
- **Risk**: HIGH (OAuth credentials, creation/reuse of a server-side API key, live quota semantics)
- **Depends on**: none; plans 492 and 493 depend on this phase
- **Category**: feature / security-sensitive third-party protocol integration
- **Planned at**: commit `af8276cb`, 2026-12-11

## Why this matters

The BigModel personal GLM Coding Plan is not an ordinary key-backed Anthropic provider. ZCode 4.2.0 performs CLI OAuth, derives a project access token (PAT), reads quota with that PAT, and resolves model metadata from an ordered remote rule document. Reusing the existing `zhipuai` key provider would skip those semantics and would not produce the required 5-hour and weekly balances or trustworthy model facts.

This phase implements the protocol evidence as tested Go code without exposing a half-wired login. Plan 492 adds registration, provisioning and the signed Anthropic transport; plan 493 adds the three-surface UI and real-account acceptance.

## Locked contract (do not reopen during execution)

- Product scope is **BigModel personal GLM Coding Plan**, matching the supplied BigModel screenshot and ZCode's standalone CLI path. Z.ai international, team plans, Start Plan, off-peak and highspeed variants are different products and are not silently added.
- Implement only the required **5-hour and weekly** allowance windows. The separate ZCode MCP allowance is documented below as reverse-engineering evidence, but no third quota kind or MCP UI is introduced.
- Use ZCode's **CLI polling OAuth**, not the Electron custom-URL callback, so the same flow works in TUI, remote web and VS Code.
- Do not read, import, decrypt or depend on `~/.zcode/v2/credentials.json`, the ZCode CA, its local proxy, or a running ZCode process. Forebrain performs its own login and stores its own credentials.
- The plugin source is in-tree and works out of the box. The earlier closed-source-plugin ruling was superseded; follow the current qoder-cn, WorkBuddy and QKey source layout.
- Provider id is `zcode`; do not change or reuse the existing key-backed `zhipuai` provider.
- Protocol version is the reverse-engineered constant `4.2.0`, not the Forebrain version and not a runtime guess.
- Tests and logs must use synthetic tokens. Never print or persist a real access token, PAT, private key, credential JSON or signed header value in plans, tests, build output or the final report.

## Current state and protocol evidence

### A. Existing Forebrain extension points

`pkg/subscription/registry.go` defines the shared environment and the model-offer path:

```go
type Env struct {
    Home string
    DB   *sql.DB
}

type Offer struct {
    Subscription string
    Plan         string
    Provider     string
    Model        string
    BaseURL      string
    APIPath      string
    ContextWindow int64
    Modalities   llm.Modalities
    Efforts      []string
    DefaultEffort string
    ReasoningOff *bool
}
```

`pkg/subscription/usage.go` already carries both required windows; no schema change is needed here:

```go
const (
    UsageInterval UsageWindowKind = "interval"
    UsageWeekly   UsageWindowKind = "weekly"
)

type UsageWindow struct {
    Kind             UsageWindowKind
    RemainingPercent *int
    Unlimited        bool
    ResetsAt         time.Time
}
```

The closest credential example is `plugins/subscriptions/workbuddy/auth.go`: `loadCredentials` reads DB section plus a `0600` JSON file and selects the fresher record; `saveCredentials` writes both and uses a temporary file plus rename; `refreshCredentials` uses `llm.CredentialMutex(credentialPath(home))` and re-reads inside the lock. Match those conventions rather than introducing another credential service.

### B. CLI OAuth, confirmed from ZCode source and a live unauthenticated probe

Source symbols: `GMo`, `_ji`, `nZc` in the ZCode 4.2.0 CLI bundle.

1. Generate a cryptographically random 32-byte value and hex-encode it. This is the polling secret, not a user credential.
2. `POST https://zcode.z.ai/api/v1/oauth/cli/init`
   - `Authorization: Bearer <poll-secret>`
   - `Content-Type: application/json`
   - body: `{"provider":"bigmodel"}`
3. Validate the envelope `code == 0` and `data` fields `flow_id`, `authorize_url`, `expires_at`, `poll_interval_sec >= 1`, optional `server_time`. Require an HTTPS authorize URL.
4. `GET https://zcode.z.ai/api/v1/oauth/cli/poll/{flow_id}` with the same polling secret. `pending` continues, `failed` ends, and `ready` must carry `token`, `user.user_id`, and `bigmodel.access_token` (camelCase variants accepted); refresh token is optional.
5. Bound the flow by the earlier of caller deadline and server expiry, compensate with `server_time`, and make every poll wait cancellable. A transport/network exception without a typed HTTP status is retried until the deadline. Typed OAuth responses retry only HTTP 408, 429 and 5xx; definitive business/auth errors fail immediately. Business code 3004 is an authentication timeout.

The live probe performed during planning, with no user credential, returned:

```text
client_config_http 200, envelope_code 0
oauth_init_http 200, envelope_code 0
fields authorize_url, expires_at, flow_id, poll_interval_sec, poll_token, server_time
authorize_origin https://bigmodel.cn, poll_interval_sec 2
oauth_poll_http 200, envelope_code 0, status pending
```

### C. Project access token derivation

Source symbol: `ProjectAccessTokenClient` in the ZCode CLI bundle.

1. `GET https://bigmodel.cn/api/biz/customer/getCustomerInfo`, with the raw BigModel business token as `Authorization` (no `Bearer` prefix for this personal-account call).
2. Select the default organization and default project exactly as ZCode does for the personal non-team path: exclude projects whose `projectType` string is `2`; prefer names containing `默认机构` and `默认项目`, otherwise the first available.
3. `GET /api/biz/v1/organization/{org}/projects/{project}/api_keys` and find `zcode-api-key`. If absent, create it with `{"name":"zcode-api-key","usageScene":1}`. This create-if-missing behavior is part of login approval; do not silently replace it with a differently named key.
4. `POST /api/biz/v1/organization/{org}/projects/{project}/api_keys/{apiKeyId}/access_tokens`
   - `Authorization: Bearer <BigModel business token>`
   - body: `{"clientType":"zcode","clientVersion":"4.2.0"}`
5. Parse the endpoint-specific envelope: success codes numeric/string `0` and `200` are accepted. Read `{enable,accessToken,tokenType:"Bearer",expiresIn,expiresAt}`; a missing `enable` means true, while `enable:false` is rejected. Require both positive `expiresIn` and `expiresAt`, but compute the cache expiry as **issuance-start time + `expiresIn` seconds**, not the response's `expiresAt`. Cache the org/project/key id and PAT fingerprint with the credential.
6. PAT issuance has up to two immediate attempts for network errors, timeouts, 429 and 5xx. A 429 sleep is 250–1000ms with jitter; every other retry and sleep is context-bounded. Refresh PAT early using ZCode's `expiresAt - 120s - random(0..60s)` rule. A later transient refresh failure may use a still-unexpired cached PAT and retry after 5 seconds; these are two distinct retry layers.
7. A forced refresh accepts the rejected PAT's SHA256 fingerprint. After acquiring the process-local credential lock, re-read: if another request already replaced that exact PAT, adopt the replacement instead of issuing another. A PAT authentication rejection gets one forced refresh, then surfaces the refusal. Process-local single-flight is all `llm.CredentialMutex` promises; use unique temporary files and an `UpdatedAt`/account-scope compare so a late result cannot overwrite a newer login from another process.
8. This ZCode version stores a BigModel refresh token but contains no exchange implementation. Therefore a rejected/expired business token means **re-login required**; do not invent a refresh grant.

### D. Quota contract

`BigModelUsageQuotaProvider.fetchQuota` uses:

```text
GET https://bigmodel.cn/api/monitor/usage/quota/limit
Authorization: <PAT>                  # raw PAT, no Bearer prefix
```

The response is an envelope whose `data.limits[]` entries can carry the shape below. The quota envelope differs from OAuth's strict `code == 0`: `success:false` is always rejected; a missing `code`, numeric `0`, or numeric `200` is accepted (the ZCode monitor guard does not accept string codes here).

```json
{
  "type": "TOKENS_LIMIT",
  "unit": 3,
  "number": 5,
  "percentage": 42.0,
  "remaining": 123,
  "nextResetTime": 1799999999000,
  "usageDetails": [{"modelCode":"GLM-5.4","usage":12}]
}
```

Renderer symbols `YB`, `ZBt`, `ZB`, `QB` establish the exact mapping:

- Token types are the equivalent set `TOKENS_LIMIT` and `CREDIT_LIMIT`; choose the first matching entry in server order.
- 5-hour: token type + `unit == 3` + `number == 5`.
- Weekly: token type + `unit == 6`, with no number constraint.
- `percentage` is **used**, so remaining is `clamp(100 - percentage, 0, 100)`. ZCode renders one decimal below 10 and integers at 10 or above; the shared Forebrain contract stores an integer, so round to the nearest integer rather than truncating.
- `nextResetTime` is Unix milliseconds and maps to `UsageWindow.ResetsAt`.
- Missing or non-finite percentage yields no percentage; do not invent 0% or 100% from `remaining`, `currentValue` or `usage`.

Reverse-only MCP evidence, not an implementation requirement: `GET https://zcode.z.ai/api/v1/mcp/usage` uses Bearer ZCode JWT plus `X-Bigmodel-Authorization: Bearer <business token>` and seconds-based `server_time/next_refresh_at`. Keep it out of this phase's shared usage result.

### E. Model list and full effective metadata

ZCode does not use the Anthropic `/models` endpoint. It resolves:

```text
GET https://zcode.z.ai/api/v1/client/configs?app_version=4.2.0&platform=<dynamic-client-platform>
Authorization: <ZCode JWT>            # raw JWT, not Bearer
→ data.configs.builtin_provider_config_json (HTTPS CDN URL, no userinfo)
→ bounded provider JSON document
```

The client platform is a dedicated mapping, separate from the later `X-Platform` header mapping: `darwin/arm64→darwin-aarch64`, `darwin/amd64→darwin-x86_64`, `linux/amd64→linux-x86_64`, `linux/arm64→linux-aarch64`, `windows/amd64→windows-x86_64`, `windows/arm64→windows-aarch64`; other architecture values pass through in the same `<goos>-<arch>` form. Add golden tests rather than reusing the Node header mapping.

The client-config and CDN reads have a 20-second budget, reject redirects, and cap each body at **10,000,000 bytes** (decimal, not 10 MiB). Cache by release URL; an unchanged URL is not downloaded again. A failed live refresh may use the shipped fallback and mark its offers `FromStaticList=true`.

Apply rules in this exact order, overlaying only fields present in each later rule:

1. `modelRules`
2. `modelApiRules` (respect `apiTypeMatch`)
3. `providerSiteRules` (respect both `apiTypeMatch` and normalized `baseUrlMatch`)
4. `templateModelRules` (only when a template id actually exists; the account provider does not invent one)
5. `builtinProviderModelRules` (exact provider id + model id)

Matches are full, case-insensitive regular-expression matches. Reject an unsupported Go RE2 expression instead of silently broadening it. Deep-merge nested objects; replace scalar and array values.

For `account:bigmodel-individual-coding-plan`, the installed revision-53 fallback and the live public configuration name these rows:

| Model | Context | Max output | Reasoning values | Default effort (last value) | Inputs |
|---|---:|---:|---|---|---|
| GLM-5.4 | 500,000 | 128,000 | low / high / max | max | text, image, video, pdf |
| GLM-5.3 | 500,000 | 128,000 | low / high / max | max | text, image |
| GLM-5.3-Flash | 1,000,000 | 128,000 | low / high / max | max | text, image, video, pdf |

All three have tool calling, native web search and mid-conversation-system support; audio and JSON Schema output are false. Preserve those additional boolean answers in the internal model record for plan 492's offer mapping. The `modelApiRules` mapping for this endpoint emits `max_tokens` plus `thinking.type=enabled` and `output_config.effort=<reasoningLevel>`.

Golden-source details that must be encoded in tests, not inferred from the screenshot: in the installed revision-53 `zcode-builtin.json`, GLM-5.3 first inherits generic GLM image/video/PDF support, the BigModel `providerSiteRules` entry `baseUrlMatch=https://open\\.bigmodel\\.cn/api/anthropic/?` enables image+video for every model, and the later exact `modelMatch=glm-5\\.3` + `apiTypeMatch=anthropic-messages` entry disables video only; GLM-5.4 and GLM-5.3-Flash keep video+PDF. The later `.*glm-5\\.3` and `.*glm-5\\.4.*` model rules set their 500K windows, while the Flash row retains 1M. These ordered rules are the fixture source of truth.

## Commands you will need

Run from the repository root; do not write absolute checkout paths into scripts.

| Purpose | Command | Expected on success |
|---|---|---|
| Fresh-worktree native dependencies | `scripts/fetch-libtokenizers.sh && scripts/fetch-pdfium.sh && scripts/fetch-pdfium-fonts.sh` | exit 0; ignored `third_party` inputs present (use the owner's configured proxy if required) |
| Native dependency path | `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"` | points at the fetched PDFium triple |
| Focused tests | `CGO_ENABLED=1 go test -tags fts5 ./plugins/subscriptions/zcode -count=1` | all pass |
| Shared usage compatibility | `CGO_ENABLED=1 go test -tags fts5 ./pkg/subscription -count=1` | all pass |
| Vet | `CGO_ENABLED=1 go vet -tags fts5 ./plugins/subscriptions/zcode` | exit 0, no output |
| Format | `gofmt -l plugins/subscriptions/zcode` | no output |
| Cross-OS portability check | `go vet -tags fts5 ./plugins/subscriptions/zcode` plus a source-level assertion that the package has no cgo, no `//go:build` tags and no `syscall`/`golang.org/x/sys` use | passes; the package is one portable state machine |
| Windows compile check | `GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build ./plugins/subscriptions/zcode` | see the note below — this command cannot succeed on this host for any package under `pkg/subscription` |

The cross-OS note: `pkg/subscription` → `pkg/process` → `pkg/pdf` → go-pdfium is a cgo chain, so `CGO_ENABLED=0` cross-compilation of **any** package under it fails with `undefined: PdfiumImplementation` on a host without mingw-w64 (verified on this machine for `pkg/subscription` and `plugins/subscriptions/workbuddy` at the baseline commit). The repository's own Windows verification is the native `windows-latest` runner in `.github/workflows/ci.yml`, which enables CGO with mingw-w64 and fetches the Windows PDFium. Therefore the local cross-OS gate is the source-level portability assertion plus the host build; a green `GOOS=windows` compile on this host is not achievable and must not be reported as a failure of this phase.

The real provider document's shape (verified against ZCode 4.2.0's revision-53 document) is:

```text
{
  "schemaVersion": 1,
  "revision": 53,
  "config": {
    "providerConfigRules": {
      "templateRules": [ { "templateId": "...", "config": { "builtinModelIds": [...], "api": { "type": "...", "baseUrl": "..." } } } ],
      "providerRules":  [ { "providerId": "account:bigmodel-individual-coding-plan",
                            "providerName": "...",
                            "config": { "builtinModelIds": ["GLM-5.4","GLM-5.3","GLM-5.3-Flash"],
                                         "api": { "type": "anthropic-messages", "baseUrl": "https://open.bigmodel.cn/api/anthropic" } } } ]
    },
    "modelConfigRules": {
      "modelRules":                [ { "modelMatch": "...", "config": { "enabled": true, "properties": { "contextWindow": 500000, "inputFormat": { "supportsText": true, "supportsImage": true, "supportsVideo": false, "supportsAudio": false, "supportsPdf": false }, "outputFormat": { "supportsText": true }, "supportsToolCall": true, "supportsJsonSchemaOutput": false, "supportsNativeWebSearch": false, "supportsMidConversationSystem": false }, "optionSpecs": { "reasoningLevel": { "values": ["low","high","max"] }, "maxOutputTokens": { "max": 128000 } } } } ],
      "modelApiRules":             [ { "modelMatch": "...", "apiTypeMatch": "anthropic-messages", "config": { "optionSpecs": { "maxOutputTokens": { "map": "..." }, "reasoningLevel": { "map": "..." } } } } ],
      "providerSiteRules":         [ { "modelMatch": "...", "apiTypeMatch": "...", "baseUrlMatch": "...", "config": { "properties": { "inputFormat": { "supportsImage": true, "supportsVideo": true } } } } ],
      "templateModelRules":        [ { "templateId": "...", "modelId": "...", "config": { ... } } ],
      "builtinProviderModelRules": [ { "providerId": "account:bigmodel-individual-coding-plan", "modelId": "GLM-5.4", "config": { "enabled": true } } ]
    }
  }
}
```

The parser must read **that** shape: the account provider's model ids come from `providerConfigRules.providerRules[].config.builtinModelIds` and its api type/base URL from `config.api`; a rule's facts live under `config.properties` (`contextWindow`, `inputFormat.supports*`, `outputFormat.supportsText`, `supportsToolCall`, `supportsJsonSchemaOutput`, `supportsNativeWebSearch`, `supportsMidConversationSystem`) and `config.optionSpecs` (`reasoningLevel.values` → the ordered levels, `maxOutputTokens.max` → the output cap). `config.enabled` false removes the model. The `map` strings are ZCode's own request-body templates and are not metadata — ignore them. `baseUrlMatch` compares against the base URL normalized the way ZCode does (trailing slashes removed, query/fragment preserved).

Golden facts recomputed from the installed revision-53 document, for reference in the tests:

| Model | Context | Max output | Levels | Default | Inputs | Other true facts |
|---|---:|---:|---|---|---|---|
| GLM-5.4 | 500,000 | 128,000 | low/high/max | max | text, image, video, pdf | tools, native web search, mid-conversation system |
| GLM-5.3 | 500,000 | 128,000 | low/high/max | max | text, image | tools, native web search, mid-conversation system |
| GLM-5.3-Flash | 1,000,000 | 128,000 | low/high/max | max | text, image, video, pdf | tools, native web search, mid-conversation system |

GLM-5.3's PDF support is off because the generic `.*glm-5\.3.*` model rule sets `supportsPdf: false` and the later exact `glm-5\.3` provider-site rule only clears video; the BigModel-wide provider-site rule re-enables image and video but not PDF. Audio and JSON-Schema output are false everywhere.

## Scope

**In scope (the only files this phase may create or modify):**

- `plugins/subscriptions/zcode/zcode.go` — constants, shared types, bounded JSON/HTTP helpers
- `plugins/subscriptions/zcode/auth.go` — CLI OAuth, credentials, PAT resolution and refresh
- `plugins/subscriptions/zcode/models.go` — live release download and ordered rule resolver
- `plugins/subscriptions/zcode/models_static.go` — revision-53 fallback for the three rows above
- `plugins/subscriptions/zcode/usage.go` — quota fetch and `subscription.UsageReader` implementation
- `plugins/subscriptions/zcode/auth_test.go`
- `plugins/subscriptions/zcode/models_test.go`
- `plugins/subscriptions/zcode/usage_test.go`
- `plans/README.md` — index row only

**Out of scope:**

- `plugin.go`, `transport.go`, `signing.go`, `frontend/index.ts` and the two generated bridges; these belong to plan 492.
- Any change under `pkg/**`, `frontend/**`, `editors/**`, `cmd/**`, or to another subscription plugin.
- BigModel refresh-token grants, team variants, MCP quota UI, LLM calls, and importing ZCode's encrypted local credential store.

## Git workflow

- Work in the dispatcher's isolated worktree, normally `.worktrees/491-zcode-auth-usage-models`, created from the dispatcher's HEAD.
- Do not commit, push or merge unless the owner explicitly instructs it.
- Do not use `git stash`; the main checkout may contain other agents' work.
- Scope compliance is judged against the executor's dispatch-time HEAD, captured **before the first edit** with `BASE="$(git rev-parse HEAD)"`, not by requiring unrelated baseline files to remain unchanged.

## Steps

### Step 1: Add bounded protocol primitives and synthetic fixtures

Create `zcode.go` with endpoint/version constants, the unregistered `zcodeSubscription` shell used by this phase's `UsageReader` and plan 492's registration, typed errors distinguishing missing login, rejected login, transient vendor failure and malformed response, and a JSON helper that:

- accepts a caller context and an explicit per-operation timeout;
- rejects redirect-following and foreign-origin credential forwarding;
- caps response bodies (64 KiB OAuth, 1 MiB PAT/quota, 10 MiB client config/CDN);
- decodes envelope errors without including credential material or full sensitive bodies;
- allows synthetic `httptest` endpoints through dependency injection, while production constants remain HTTPS.

Add table-driven tests for envelope code, non-2xx, timeout/cancellation, oversized and malformed responses. Assert generated polling secrets are 64 lowercase hex characters and differ across calls.

**Verify**: `CGO_ENABLED=1 go test -tags fts5 ./plugins/subscriptions/zcode -run 'Test(ZCode|OAuth|Bounded)' -count=1` → all new primitive tests pass.

### Step 2: Implement CLI OAuth and atomic credential persistence

In `auth.go`, implement the CLI flow as an injectable state machine with a small login handle suitable for plan 492's `subscription.Login` adapter. `Start` returns the authorize URL immediately after init; `Wait` polls; `Cancel` stops both timer and in-flight request. No goroutine or timer may survive `Wait`/`Cancel`.

Store a versioned credential record containing ZCode JWT, business access/optional refresh token, public user display fields, org/project/key id, PAT and its computed expiry, PAT fingerprint, plus `UpdatedAt`. Secrets stay out of `Account` output and errors. Use section `auth.zcode`, file `<home>/zcode.json` mode `0600`, DB+file dual write, a unique `os.CreateTemp` sibling plus rename, and `llm.CredentialMutex` for process-local refresh. The newer `UpdatedAt` wins; an invalid one side returns a typed error instead of silently destroying the other. A late write must re-check account scope and `UpdatedAt` so another process's newer login is not overwritten.

Tests follow `plugins/subscriptions/workbuddy/workbuddy_test.go` patterns: pending→ready, poll retry classification, server-time deadline, cancel, missing ready fields, file permission, fresh-side selection, single-flight and logout removing only Forebrain's own record.

**Verify**: `CGO_ENABLED=1 go test -tags fts5 ./plugins/subscriptions/zcode -run 'Test(OAuth|Credential|Login|Logout)' -count=1` → all pass, including cancellation and single-flight.

### Step 3: Implement PAT derivation and freshness

Implement customer/project resolution, find-or-create `zcode-api-key`, PAT issuance and the early-refresh cache. Keep PAT resolution under the same per-home credential lock, re-read after acquiring it, and compare account scope before saving a late result. Never call PAT issuance for a static model fallback or a local account-name read.

Tests must prove:

- default org/project selection and projectType=2 exclusion;
- existing key reuse and creation only when absent, with exact request bodies;
- Bearer-vs-raw Authorization on each endpoint;
- numeric/string `0` and `200` PAT envelopes, missing `enable` defaulting true, and `enable:false` rejected;
- cache expiry from issuance-start + `expiresIn`, including a deliberately conflicting response `expiresAt`;
- the two immediate PAT attempts with bounded jitter, early refresh, and a still-valid cached PAT on a later transient error;
- a rejected-PAT fingerprint causing lock-waiters to adopt an already-replaced PAT rather than issuing duplicates;
- one refresh after PAT rejection, then failure;
- business-token rejection becomes re-login required, never a made-up refresh grant;
- two concurrent refreshes issue one PAT request, and a late result cannot overwrite a newer record written through a different handle.

**Verify**: `CGO_ENABLED=1 go test -tags fts5 ./plugins/subscriptions/zcode -run 'Test(Project|PAT|Refresh)' -count=1` → all pass.

### Step 4: Implement 5-hour and weekly `UsageReader`

Implement `Usage(ctx, env) (subscription.Usage, bool, error)`. Missing login returns `found=false` without a vendor call. Otherwise resolve a fresh PAT and perform the raw-PAT quota request. Preserve server order in the two returned windows, map first equivalent-type match, remaining percent and reset milliseconds. No MCP window and no model-family guess.

Tests cover both token types, first-match priority, unit/number filtering, clamping, rounding, absent percentage, reset conversion, no login, expired PAT and malformed quota response. Envelope cases include missing `code`, numeric `0`, numeric `200`, `success:false`, and a string code that must not be accepted by the quota guard.

**Verify**: `CGO_ENABLED=1 go test -tags fts5 ./plugins/subscriptions/zcode -run 'TestUsage' -count=1 && CGO_ENABLED=1 go test -tags fts5 ./pkg/subscription -count=1` → all pass.

### Step 5: Implement remote model release and the revision-53 fallback

Implement client-config/CDN download, release-URL memoization and the ordered rule resolver. Keep the network client injectable and the fallback as Go data, not a runtime dependency on `/Applications/ZCode.app`.

The internal model record must retain id, context window, maximum output, ordered efforts, default effort (last value), every input modality with explicit answers, tool-call/native-web-search/mid-conversation-system/JSON-Schema flags and `FromStaticList`. Do not collapse unknown to false: use pointers for optional boolean facts.

Tests use the exact rule sequence that makes the three rows in the table, including the provider-site overlay that gives GLM-5.3 image support while a later exact GLM-5.3 rule disables video. Also cover a future model id, disabled model removal, bad regex, redirect, >10 MiB body, unchanged URL and malformed release.

**Verify**: `CGO_ENABLED=1 go test -tags fts5 ./plugins/subscriptions/zcode -run 'Test(Model|Release|Rule)' -count=1` → all pass and the three effective rows equal the table field-for-field.

### Step 6: Run phase gates and record evidence

Use the dispatch-time `$BASE` captured in the Git workflow section, not a newly recomputed HEAD. Run all commands in “Commands you will need”, then mark the new untracked files with intent-to-add so `git diff` actually checks them (this stages no file content and creates no commit):

```bash
git add -N -- plugins/subscriptions/zcode
git diff --check -- plugins/subscriptions/zcode
git diff --stat "$BASE" -- plugins/subscriptions/zcode
git status --porcelain -- plugins/subscriptions/zcode
```

Expected: exactly the eight in-scope plugin files (five production + three tests) plus the separately maintained index row are changed; no generated bridge and no `plugin.go` exists yet. Record test counts and the compile-only limitation for non-host operating systems.

**Verify**: `CGO_ENABLED=1 go vet -tags fts5 ./plugins/subscriptions/zcode && test -z "$(gofmt -l plugins/subscriptions/zcode)"` → exit 0 and no format output.

## Test plan

- **Happy paths**: OAuth pending→ready, existing/new API key, PAT refresh, two quota windows, three effective model rows and one future model.
- **Failure paths**: cancellation, timeout, 408/429/5xx classification, business rejection, malformed/oversized responses, redirect, disabled PAT, missing plan, bad regex and CDN failure fallback.
- **Concurrency/resource paths**: PAT single-flight, late-result account-scope rejection, login timer/goroutine cleanup, unchanged release URL memoization.
- **Security**: synthetic credentials only, exact raw/Bearer header rules, no cross-origin credential forwarding, `0600` file, no secret in error strings or test logs.
- **Structural pattern**: use `plugins/subscriptions/workbuddy/workbuddy_test.go` for login/refresh and `plugins/subscriptions/qkey/qkey_test.go` for protocol golden tests.

Verification: all focused tests plus `pkg/subscription`, vet, gofmt and both cross-OS compile checks pass.

## Done criteria

- [ ] OAuth/PAT code implements every endpoint, header form and timeout/retry rule listed above; no BigModel refresh grant is invented.
- [ ] Usage returns the correct first 5-hour and weekly windows with used→remaining conversion and reset times; MCP is absent.
- [ ] Effective metadata for all three models matches the table, including default `max`, all input modalities and additional boolean capabilities — and the parser reads the real ZCode provider document shape described in "Commands you will need" (a document whose rules carry `config.properties` / `config.optionSpecs`, not a flat fields object), proven by parsing a real-shaped fixture that yields the three rows.
- [ ] No code imports or reads ZCode's credential file, CA or running local endpoint.
- [ ] All commands in “Commands you will need” pass.
- [ ] Only the in-scope plugin files and the index row changed relative to dispatch-time `$BASE`.
- [ ] No real credential appears in the diff, test output or report (`git diff --check` is also clean).

## STOP conditions

Stop and report instead of improvising if:

- The live protocol requires a different OAuth grant, endpoint, PAT field or quota mapping from the evidence above.
- Implementation appears to require a BigModel refresh-token grant, team account support, a third usage kind, or reading ZCode's encrypted credential store.
- A required model rule cannot be represented without weakening full-match or overlay semantics.
- A verification step fails twice after a reasonable fix, or a failure is in another agent's in-progress files.
- The change seems to require a file outside the stated scope.

## Maintenance notes

- Plan 492 must reuse `EnsureFreshCredentials`/PAT resolution from this phase rather than duplicating PAT logic in the transport.
- A future ZCode version bump must update the protocol constant, fallback model fixture and golden evidence together.
- Reviewer scrutiny: raw versus Bearer auth, PAT early-refresh races, find-or-create side effects, percentage inversion, rule overlay order, and body/redirect limits.
- Windows/Linux checks here are compile-only; real three-platform behavior still uses one Go state machine with no platform-specific降级 branch.

## Implementation Status

**Verdict**: APPROVE (after one revision round).

**Worktree**: `.worktrees/491-zcode-auth-usage-models`, branch `491-zcode-auth-usage-models` (kept; merging is the owner's decision, which they delegated to the reviewer).

**Commits**: `8f22c6db` (feat: the ZCode sign-in, quota and model foundation) → `2d3cfcca` (fix: read the provider document in the shape ZCode sends) → merged into `dev` as `9db1a27a` ("Merge plan 491: the ZCode sign-in, quota and model foundation", DCO signed off; fast-forward was impossible because another agent had advanced `dev` to `692c483c`, so the merge is `--no-ff` and carries only the eight plugin files).

**Reviewer's own verification** (in the executor worktree, before the merge):

- `CGO_ENABLED=1 go test -tags fts5 ./plugins/subscriptions/zcode -count=1` → ok
- `CGO_ENABLED=1 go test -tags fts5 ./pkg/subscription -count=1` → ok
- `CGO_ENABLED=1 go vet -tags fts5 ./plugins/subscriptions/zcode` → exit 0, no output
- `gofmt -l plugins/subscriptions/zcode` → no output
- `git diff --check baf49cf9..HEAD` → exit 0
- `bash scripts/check-dco.sh baf49cf9 HEAD` → 2 commits signed off
- scope: `git diff --stat baf49cf9..HEAD` → exactly the eight in-scope files (5 production + 3 tests), no `plugin.go`, no generated bridge, no `pkg/**` change
- `TestModelTheInstalledDocumentResolvesTheThreeRows` and `TestModelTheShippedFixtureAgreesWithTheInstalledDocument` ran (not skipped) against the machine's installed ZCode revision-53 document and passed.

**Revision round 1** (both findings were mine to verify, both confirmed by the reviewer in the worktree):

1. *Blocker* — the document parser read an invented flat shape (`provider`/`apiType`/`models[]`/`rules[].fields`), so the real document decoded to `provider=""`, `modelRules=0` and the live path would always fall back to the shipped table. Fixed in `2d3cfcca`: the parser now reads ZCode's real shape (`config.providerConfigRules.providerRules[]` for the account provider's model ids and api type/base URL; `config.modelConfigRules.*[].config.properties` and `.optionSpecs` for the facts; `config.enabled` removes a model; the `optionSpecs.*.map` request templates are ignored). The tests now parse a real-shaped fixture **and** the installed document itself.
2. *Blocker* — the fixture had asserted GLM-5.3's PDF-off on the exact `glm-5.3` provider-site rule, which the real document does not do (the real rule clears video only; PDF is off because the `.*glm-5\.3.*` model rule clears it and the BigModel provider-site rule re-grants image+video but not PDF). Fixed: the fixture now carries the real chain, and `TestModelThePDFOfGLM53FallsOutOfTheModelRules` proves the provenance by removing that model rule and watching PDF return.

**Plan corrections made by the reviewer during this phase** (the plan file is the reviewer's to maintain):

- The cross-OS compile command was unexecutable on this host for *any* package under `pkg/subscription`: `pkg/subscription` → `pkg/process` → `pkg/pdf` → go-pdfium is a cgo chain, so `CGO_ENABLED=0` cross-compilation fails with `undefined: PdfiumImplementation`. Verified on the baseline commit for `pkg/subscription`, `plugins/subscriptions/workbuddy` and `plugins/subscriptions/qkey`, and this machine has no mingw-w64. The repository's real Windows gate is the native `windows-latest` CI runner with mingw-w64 and the Windows PDFium. The plan now states the local gate as a source-level portability assertion plus the host build, and records that a green `GOOS=windows` compile is not achievable here and must not be reported as a phase failure.
- The plan now carries the real provider-document shape verbatim, so a later executor does not re-invent it.

**Deviations accepted**:

- The document's `.*glm-4\.6(?!v).*` rule cannot be expressed in Go's RE2 (no negative lookahead). The resolver rejects that rule instead of broadening it, records it in `resolution.RejectedRules`, and logs it. It affects only GLM-4.6 model ids, never the three this plan names.
- `getCustomerInfo`'s `organizations[].projects[]` shape and the `api_keys` list spelling (`api_keys`/`apiKeys`) are not fixed by the reverse-engineering evidence; the implementation accepts both spellings and documents the shape it reads.

**Not done / left to later phases**: no provider registration, no generated bridge, no `plugin.go`, no transport and no UI — those are plans 492 and 493. The plugin is deliberately not registered, so no surface can reach a half-wired sign-in yet.

**Later correction (plan 493's live acceptance, 2026-12-12) — this phase's APPROVE was partly wrong, and the fix landed in `9ddba76b`**: the live BigModel account answered with the vendor's own field spellings, which this phase did not read. The account answer states `organizationId` / `organizationName` and `projectId` / `projectName` (not `id` / `name`) and states `projectType` as a **number** rather than a string, so the whole organization list failed to decode; the key list carries its rows as the envelope's own `data` array and names each row's id `apiKey`, so the list was read as an object and refused. The result was that the sign-in, the quota read and every signed request failed against a real account ("the account answer listed no organization"). The plan's section C only said "exclude projects whose `projectType` string is `2`" and never fixed the field names, so this phase invented them; the ZCode bundle's own schemas (`b5s`, `FUr` in the CLI bundle) spell them `organizationId`, `projectName`, `projectType: string|number`, `apiKey`, and the fix now reads both spellings and the numeric type. **The semantics never changed**: the default organization is still the one whose name says 默认机构, the default project the one whose name says 默认项目, and a team project is still the one whose type is 2. Lesson for the record: a protocol is only known once a real account has answered it, and this phase's evidence was source-only.
