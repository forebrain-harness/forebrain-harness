# Plan 494: Add the ZCode Start Plan subscription — its own endpoint, its daily per-model balance, and its own quota line

> **Executor instructions**: Follow this plan step by step. Run every verification command and confirm the expected result before moving on. If any STOP condition occurs, stop and report; do not improvise around obstacles. A fresh worktree has no installed dependencies or build output: install and build what the verification commands need first. Commit your work in the worktree, on its own branch; never push, merge or touch any other branch. Skip any instruction to update a backlog index or the plan file: your reviewer maintains them. Before reporting, audit every claim against an actual tool result from this session.
>
> **Drift check (run first)**: `git diff --stat 9ddba76b -- plugins/subscriptions/zcode pkg/subscription pkg/gateway/subscriptions_api.go pkg/gateway/subscriptions_api_test.go pkg/tui/setup.go pkg/tui/setup_test.go frontend/src/lib/api.ts frontend/src/lib/subscriptionUsage.ts frontend/src/lib/subscriptionUsage.test.ts frontend/src/components/models/SubscriptionLoginFlow.vue frontend/src/components/models/SubscriptionLoginModal.test.ts editors/vscode/webview/src/components/settings/AccountRow.vue editors/vscode/webview/src/components/settings/AccountSettingsPage.test.ts frontend/src/lib/subscriptionState.ts frontend/src/lib/subscriptionState.test.ts cmd/forebrain/plugins_local_gen.go frontend/src/plugins/local_subscriptions.gen.ts` plus the matching `git status --porcelain -- <same paths>`. The baseline is `9ddba76b`. Plans 491/492/493 are already merged, so their files are the expected starting point, not drift. Run `CGO_ENABLED=1 go test -tags fts5 ./plugins/subscriptions/zcode -count=1` first; a red plugin package is a STOP.

## Status

- **Priority**: P1
- **Effort**: L
- **Risk**: HIGH (a second credential path on the same account, a live billing API, a new public DTO, a new user-visible surface)
- **Depends on**: plans/491-zcode-auth-usage-models.md, 492-zcode-signed-llm-plugin.md, 493-zcode-quota-model-ui.md — all merged
- **Category**: feature / UX
- **Planned at**: commit `9ddba76b`, 2026-12-12

## Why this matters

The BigModel account the owner signed in with holds **two** different plans, and only one of them works today. `智谱 GLM Coding Plan` spends the coding plan's project access token against `open.bigmodel.cn` and meters a rolling five-hour window plus a weekly one. **Start Plan** is a second product on the same account: it spends a daily token bucket per model against `zcode.z.ai`, and its balance is a different shape (per-model buckets, `remaining_units / total_units`, a plan expiry). The owner has this plan (ZCode shows it as "ZCODE WEEKEND BUILD" with GLM-5.4 at 100% of 100,000,000 tokens), so it must work in Forebrain Harness: its own entry, its own models, its own balance, and requests that spend *its* allowance.

## Locked contract (do not reopen during execution)

- Start Plan is a **separate provider and subscription** (`zcode-start-plan`), not a second plan inside the existing one: the inference endpoint, the credential, the model set and the quota semantics all differ. The owner chose this shape.
- The **same single BigModel sign-in** serves both. The credential Start Plan spends is the ZCode session JWT (`zcodejwttoken`), which plan 491 already stores in the shared `auth.zcode` record — so there is no second browser login and no second credential store.
- Start Plan requests are **not signed**. ZCode's own rule returns "no client request signing" for `access.type == "zhipu-account" && access.mode == "start-plan"`. There is no V4 handshake, no Ed25519 signature and no proof of work on this path; do not add them, and do not reuse the coding plan's signing transport for it.
- The credential travels in **two** headers, exactly as ZCode's Anthropic client sends it: `Authorization: Bearer <jwt>` and `x-api-key: <jwt>`, plus `anthropic-version: 2023-06-01`.
- The quota shown is **the remaining share per model** (`remaining_units / total_units`), the opposite sense of the coding plan's `percentage` (which is the share *used*). Do not reuse the coding plan's inversion here.
- Only the required two things are in scope: the Start Plan **entry** (login, models, requests) and its **balance**. Nothing else — no booster packs, no upgrade buttons, no plan switching, no MCP allowance.
- The UI is data-only and minimal (owner's standing rule): the account line names the plan, the quota line lists **one percentage per model** followed by the shared reset date. No new panel, no cards, no icons, no progress bars, no explanation text.
- Never print or persist the JWT, the business token or the PAT in a plan, test, log or report; tests use synthetic tokens.

## Current state and protocol evidence

### A. What ZCode itself does (verified against the 4.2.0 bundles)

The account provider rule in the installed provider document (`/Applications/ZCode.app/Contents/Resources/config/provider/zcode-builtin.json`, revision 53):

```json
{
  "providerId": "account:bigmodel-start-plan",
  "providerName": "Start Plan",
  "config": {
    "group": "bigmodel-family",
    "builtinModelIds": ["GLM-5.4", "GLM-5.3-Flash", "GLM-5.2", "GLM-5-Turbo"],
    "access": { "type": "zhipu-account", "mode": "start-plan", "accountType": "bigmodel" },
    "api": { "type": "anthropic-messages", "baseUrl": "https://zcode.z.ai/api/v1/zcode-plan/anthropic" }
  }
}
```

The effective request URL is the base plus `/v1/messages`: `https://zcode.z.ai/api/v1/zcode-plan/anthropic/v1/messages` (ZCode appends `/v1` to an Anthropic base URL that does not already end in it, then the SDK appends `/messages`).

Signing decision, verbatim from the CLI bundle:

```js
function Wka({ access: e, baseURL: t }) {
  if (
    e.type === "zhipu-account" &&
    (e.mode === "start-plan" || e.mode === "off-peak" || e.mode === "highspeed")
  )
    return !1;
  ...
```

The credential, from the host bundle's account auth service: a Start Plan request auth resolves to `{ apiKey: <zcodeJwtToken> }`, and the Anthropic provider then sends it twice — `x-api-key` (the SDK's key) and `Authorization: Bearer <jwt>` (the header wrapper). ZCode also sends no `x-session-id` on this path (it only sends it for the OpenCode Go endpoint), which is consistent with a path that does not sign.

Balance API, from the host bundle: `GET https://zcode.z.ai/api/v1/zcode-plan/billing/balance?app_version=4.2.0`, header `Authorization: Bearer <jwt>`, no body, 15 s timeout, envelope `{code, msg?, data?}` where `code !== 0` is an error. `data` carries:

```jsonc
{
  "server_time": 1790000000,                       // unix seconds
  "plans": [
    { "plan_id": "...", "name": "ZCODE WEEKEND BUILD", "status": "active",
      "starts_at": 1790000000, "ends_at": 1790000000,
      "entitlements": [ { "entitlement_id": "...", "show_name": "GLM-5.4",
                          "effective_at": 1790000000, "period": "daily" } ] }
  ],
  "balances": [
    { "entitlement_id": "...", "show_name": "GLM-5.4", "meter": "model_usage",
      "unit_type": "token", "capabilities": ["model:GLM-5.4"],
      "total_units": 100000000, "used_units": 0, "remaining_units": 100000000,
      "available_units": 100000000, "reserved_units": 0,
      "period_start": 1790000000, "period_end": 1790003600,
      "expires_at": 1790003600, "bucket_id": "...",
      "plan_id": "...", "user_plan_id": "..." }
  ]
}
```

How ZCode's own UI derives what the owner sees:

- The current plan is the one with `status == "active"` whose `plan_id` or `name` contains `start-plan` (or `start plan`); a plan whose `ends_at` is at or before `server_time` counts as expired.
- One row per bucket. The model's name is the bucket's `show_name`, or the `capabilities` entries with their `model:` prefix stripped.
- The percentage is `remaining_units / total_units` — the **remaining** share, shown as a percent.
- The numbers shown beside it are `remaining_units` and `total_units` formatted with thousands separators.
- The date beside the percentage is the bucket's `expires_at` (the daily reset): a time when it is today, otherwise a date.
- The plan's expiry line is `plans[].ends_at`, a date and time.

There is **no** top-level `entitlements` field, **no** `modelUsageDetails` field, and the `/api/v1/zcode-plan/billing/current` endpoint is defined but never used.

### B. The effective model metadata (recomputed from the installed document by the reviewer)

Resolving the same rule document against the Start Plan provider rule and the `zcode.z.ai` endpoint gives:

| Model | Context | Max output | Levels | Default | Inputs | Other true facts |
|---|---:|---:|---|---|---|---|
| GLM-5.4 | 500,000 | 128,000 | low / high / max | max | text, image, video, pdf | tools, native web search, mid-conversation system |
| GLM-5.3-Flash | 1,000,000 | 128,000 | low / high / max | max | text, image, video, pdf | tools, native web search, mid-conversation system |
| GLM-5.2 | 1,000,000 | 128,000 | disabled / high / max | max | text, image, video | tools, native web search, mid-conversation system |
| GLM-5-Turbo | 200,000 | 64,000 | disabled / enabled | enabled | text, image, video | tools, native web search, mid-conversation system |

Audio and JSON-Schema output are false for all four. The Start Plan endpoint's own site rules (`baseUrlMatch: https://zcode\.z\.ai/api/v1/zcode-plan/anthropic/?`) grant image+video and native web search + mid-conversation system, which is why these rows differ from the coding plan's.

### C. What already exists in this repository (plans 491–493, merged)

- `plugins/subscriptions/zcode/auth.go` — the CLI OAuth, the shared credential record (`section auth.zcode`, file `<home>/zcode.json`), the credential type with **`JWT`** (the ZCode session token) beside `BusinessToken`, `User`, `Org`, `Project`, `PAT` and `UpdatedAt`; `loadCredentials`, `saveCredentials`, `clearCredentials`, `NewLogin`, `EnsureFreshCredentials`, `ForceRefreshCredentials` and the `ErrNoLogin` / `ErrLoginRejected` errors.
- `plugins/subscriptions/zcode/models.go` — the provider-document reader (`fetchReleaseURL`, `fetchReleaseDocument`, `fetchModels`), the rule resolver (`resolveModels(document)` → `zcodeResolution`), `EffectiveModels(ctx, env)` and the shipped fallback table `staticZcodeModels()` in `models_static.go`. The resolver currently resolves **one** account provider (`bigModelAccountProvider = "account:bigmodel-individual-coding-plan"`) and one endpoint; Start Plan needs the same document resolved against `account:bigmodel-start-plan` and `https://zcode.z.ai/api/v1/zcode-plan/anthropic`.
- `plugins/subscriptions/zcode/plugin.go` — the provider registration, the LLM factory, the subscription contract, the offer builder, and `zcodeLLM` (the per-Execute trace id).
- `plugins/subscriptions/zcode/transport.go` — the **signed** coding-plan transport (V4 handshake, signature, PoW, PAT refresh). **Do not reuse it for Start Plan.**
- `pkg/subscription/usage.go` — the shared `Usage` / `UsageWindow` / `UsageReader` contract (two window kinds today: `interval`, `weekly`).
- `pkg/gateway/subscriptions_api.go` — the usage route `GET /api/subscriptions/:id/usage` and the offer DTO.
- `frontend/src/lib/subscriptionUsage.ts` — the shared web formatter (plan 493) and `frontend/src/lib/subscriptionState.ts` — the shared `accountLine` helper that web and VS Code both use.
- `pkg/tui/setup.go` — `usageMeterLine` / `usageMeterLineAt` and the account page that draws the meter.

### D. The shared contract this phase extends

```go
// pkg/subscription/usage.go
type Usage struct {
    Model   string
    Windows []UsageWindow
    // Models are the per-model balances of a plan that meters each model
    // on its own (Start Plan's daily token buckets). A plan that meters
    // windows instead leaves it empty.
    Models []ModelUsage
}

// ModelUsage is one model's balance.
type ModelUsage struct {
    Model            string
    Name             string
    RemainingPercent *int
    RemainingUnits   *int64
    TotalUnits       *int64
    ResetsAt         time.Time
}
```

The gateway answers the new shape as `models: [{model, name, remaining_percent, remaining_units, total_units, resets_at}]` beside the existing `windows`. The TypeScript side mirrors it as `SubscriptionUsage.models`.

The account line keeps its shape (`name（detail）`) and carries the plan expiry as its own field rather than inside the detail string, so each surface can format the date in its own locale:

```go
// pkg/subscription/account.go
type Account struct {
    Name       string
    Detail     string
    EnvKey     bool
    SharedPath string
    // PlanExpiresAt is when the plan the account holds ends, when the
    // vendor publishes one (Start Plan's plan end). Zero when unknown.
    PlanExpiresAt time.Time
}
```

The plan's **name** and **expiry** are known only after a live balance read, while an account is read locally, so the plugin caches the last-seen plan snapshot in the credential record (`start_plan` block: plan name + expiry + the timestamp it was seen) whenever the balance read answers. `Account` then reads that cached snapshot; a machine that never read the balance shows the account name alone.

## Commands you will need

| Purpose | Command | Expected on success |
|---|---|---|
| Fresh-worktree native dependencies | `scripts/fetch-libtokenizers.sh && scripts/fetch-pdfium.sh && scripts/fetch-pdfium-fonts.sh` | exit 0 (use the owner's proxy 127.0.0.1:7897 if a fetch stalls) |
| Native dependency path | `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"` | fetched triple selected |
| Plugin tests | `CGO_ENABLED=1 go test -tags fts5 ./plugins/subscriptions/zcode -count=1` | all pass |
| Shared contract tests | `CGO_ENABLED=1 go test -tags fts5 ./pkg/subscription ./pkg/gateway ./pkg/tui -count=1` | all pass |
| Web focused tests | `cd frontend && corepack pnpm exec vitest run src/lib/subscriptionUsage.test.ts src/lib/subscriptionState.test.ts src/components/models/SubscriptionLoginModal.test.ts` | all pass |
| Web typecheck | `cd frontend && corepack pnpm typecheck` | exit 0 |
| VS Code webview | `cd frontend && corepack pnpm --filter @forebrain/vscode-webview typecheck && corepack pnpm --filter @forebrain/vscode-webview test` | all pass |
| Build | `CGO_ENABLED=1 go build -tags fts5 -o "$TMPDIR/forebrain-494" ./cmd/forebrain` | exit 0 |
| Vet / format | `CGO_ENABLED=1 go vet -tags fts5 ./plugins/subscriptions/zcode ./pkg/subscription ./pkg/gateway ./pkg/tui && test -z "$(gofmt -l cmd pkg plugins)"` | exit 0, no output |

The `GOOS=windows` cross-compile command is **not** runnable on this host (the `pkg/subscription → pkg/process → pkg/pdf → go-pdfium` cgo chain cannot cross-compile without mingw-w64; verified on baseline packages too). The Windows gate is the repository's native `windows-latest` CI runner. Keep the Start Plan path free of platform branches so that gate needs nothing extra.

## Scope

**In scope (the only files this phase may create or modify):**

- `plugins/subscriptions/zcode/startplan.go` (new) — the Start Plan subscription, its registration, its offers and its balance reader
- `plugins/subscriptions/zcode/startplan_transport.go` (new) — the JWT-authenticated, unsigned Anthropic transport
- `plugins/subscriptions/zcode/startplan_test.go` (new)
- `plugins/subscriptions/zcode/models.go` — resolve the document for a **second** account provider and endpoint (additive)
- `plugins/subscriptions/zcode/models_static.go` — the Start Plan fallback table (additive)
- `plugins/subscriptions/zcode/auth.go` — cache the Start Plan plan snapshot in the credential record (additive)
- `pkg/subscription/usage.go` — `Usage.Models` and `ModelUsage`
- `pkg/subscription/account.go` — `Account.PlanExpiresAt`
- `pkg/subscription/registry_test.go` — the new fields' compatibility
- `pkg/gateway/subscriptions_api.go` — the usage DTO's `models` field and the account DTO's `plan_expires_at`
- `pkg/gateway/subscriptions_api_test.go`
- `pkg/tui/setup.go` — the per-model meter line and the plan expiry in the account line
- `pkg/tui/setup_test.go`
- `frontend/src/lib/api.ts` — `SubscriptionUsage.models`, `SubscriptionAccount.planExpiresAt`
- `frontend/src/lib/subscriptionUsage.ts` — the per-model line
- `frontend/src/lib/subscriptionUsage.test.ts`
- `frontend/src/lib/subscriptionState.ts` — the plan expiry in the account line
- `frontend/src/lib/subscriptionState.test.ts`
- `frontend/src/components/models/SubscriptionLoginFlow.vue` — draw the per-model line
- `frontend/src/components/models/SubscriptionLoginModal.test.ts`
- `editors/vscode/webview/src/components/settings/AccountRow.vue` — draw the per-model line
- `editors/vscode/webview/src/components/settings/AccountSettingsPage.test.ts`
- `cmd/forebrain/plugins_local_gen.go` (generated)
- `frontend/src/plugins/local_subscriptions.gen.ts` (generated)
- `plans/README.md` — index row only

**Out of scope:**

- The coding plan's transport, signing, quota mapping and offer path — unchanged.
- Z.ai international, team plans, off-peak and highspeed variants.
- Booster packs, plan upgrades, plan switching, MCP allowance.
- Any DB migration: `fb_llm_models` already has every column this needs (`cap_max_output` was added by plan 493).
- `pkg/run/**`, `pkg/llm/anthropic/**`, other plugins, the web models form and drawer.

## Git workflow

- Work in the dispatcher's isolated worktree, normally `.worktrees/494-zcode-start-plan`, created from the dispatcher's HEAD.
- Capture `BASE="$(git rev-parse HEAD)"` **before the first edit**.
- Commit with Conventional Commits and `git commit -s` (the repository requires a DCO sign-off); never push, merge or touch another branch.
- Never `git stash` or revert: the main checkout carries other agents' uncommitted work.

## Steps

### Step 1: Extend the shared contract with the per-model balance and the plan expiry

Add `ModelUsage` and `Usage.Models` to `pkg/subscription/usage.go`, and `Account.PlanExpiresAt` to `pkg/subscription/account.go`. Both are additive: a usage with no models and an account with no expiry mean exactly what they mean today.

Cover them in `pkg/subscription/registry_test.go`: an offer/provision round trip is unchanged, and the new fields survive where they are set.

**Verify**: `CGO_ENABLED=1 go test -tags fts5 ./pkg/subscription -count=1` → all pass.

### Step 2: Resolve the provider document for a second account provider

In `models.go`, make the resolver take the account provider rule and the endpoint instead of hard-coding the coding plan's. Keep the coding plan's behaviour byte-identical (its own provider id, its own endpoint, its own fallback table) — the coding plan's tests must stay green untouched.

- Add the Start Plan provider id `account:bigmodel-start-plan` and its endpoint `https://zcode.z.ai/api/v1/zcode-plan/anthropic` (api type `anthropic-messages`).
- The Start Plan fallback table in `models_static.go` carries the four rows of the table in "Current state" — GLM-5.4, GLM-5.3-Flash, GLM-5.2, GLM-5-Turbo with their windows, output caps, ordered levels, defaults, modalities and the four true capability flags, each marked `FromStaticList`.
- The resolver must pick the account provider rule whose `providerId` matches the requested one (the document publishes several: `account:bigmodel-individual-coding-plan`, `account:bigmodel-team-coding-plan`, `account:bigmodel-start-plan`, …), take that rule's `builtinModelIds` as the model set and its `config.api` as the endpoint, and apply the five rule groups in the documented order against that endpoint.

Add tests that resolve a real-shaped document for the Start Plan provider and assert the four rows of the table field-for-field, plus a test that the coding plan's rows are unchanged by the refactor.

**Verify**: `CGO_ENABLED=1 go test -tags fts5 ./plugins/subscriptions/zcode -run 'Test(Model|Release|Rule|StartPlan)' -count=1` → all pass, and the coding plan's own model tests still pass.

### Step 3: Read the balance API and map it to the shared usage

In `startplan.go`, implement the balance read:

- `GET https://zcode.z.ai/api/v1/zcode-plan/billing/balance?app_version=4.2.0`, `Authorization: Bearer <jwt>`, no body, 15 s timeout, no redirect following, a bounded response body, and an envelope check where `code !== 0` is an error carrying the vendor's message.
- The current plan is the `plans[]` entry that is `active` and whose `plan_id` or `name` contains `start-plan` (or `start plan`); a plan whose `ends_at` is at or before `server_time` counts as expired, and a document with no such plan means "no plan" (no meter, no error).
- Each `balances[]` bucket becomes one `ModelUsage`: the model's id from `capabilities[]` with the `model:` prefix stripped, the display name from `show_name`, `RemainingPercent` = `round(remaining_units / total_units × 100)` clamped to 0..100 (no total ⇒ no percentage), `RemainingUnits`/`TotalUnits` from the bucket, and `ResetsAt` from `expires_at`.
- The usage keeps the buckets in the order the vendor sent them.

Cache the plan snapshot (name + expiry + when it was seen) in the shared credential record whenever the read answers, so `Account` can name the plan locally.

Tests cover: the envelope's success and failure, the plan selection (active vs expired vs absent), the bucket-to-model mapping with and without `show_name`, the percentage computation including rounding and a missing total, the reset time, the expiry, and the credential cache update.

**Verify**: `CGO_ENABLED=1 go test -tags fts5 ./plugins/subscriptions/zcode -run 'Test(StartPlan|Balance)' -count=1` → all pass.

### Step 4: Register the Start Plan subscription and its offers

In `startplan.go`:

- `config.RegisterProviderPlugin` for id `zcode-start-plan`, label `ZCode Start Plan` / `智谱 Start Plan`, `LoginBacked: true`, one endpoint with `BaseURL: https://zcode.z.ai/api/v1/zcode-plan/anthropic` and `APIPath: config.APIPathAnthropicMessages`.
- `llm.RegisterProviderFactory("zcode-start-plan", …)` — an Anthropic client whose transport is the Start Plan one (step 5).
- `subscription.Register` for the Start Plan subscription.
- The subscription contract: `Flows()` → device code; `Start` → the **same** CLI OAuth flow plan 491 uses (one browser login serves both plans; when a usable credential is already stored, the flow reuses it instead of starting a second one); `Probe` → usable when a JWT is stored and the vendor still accepts it, missing when there is no credential, dead when the vendor refuses it, unreachable otherwise; `Account` → the account name plus the plan name from the cached snapshot and its expiry; `Logout` → removes Forebrain's own shared credential (the same one the coding plan uses — say so in the code comment); `Offers` → the four Start Plan models with their capabilities, `Plan: "start-plan"`, `CatalogProvider: "zhipuai"`, base URL and path above, the first model default; `Provision` → `subscription.ProvisionRows`; `RefreshKey` → `ErrNoKeyToRefresh`; `Usage` → the per-model balance of step 3.

**Verify**: `CGO_ENABLED=1 go test -tags fts5 ./plugins/subscriptions/zcode ./pkg/subscription -count=1` → all pass.

### Step 5: Implement the unsigned JWT transport

In `startplan_transport.go`:

- The credential is the stored **JWT** (not the PAT). It is read per request, so a re-login takes effect without a rebuild.
- The request carries `Authorization: Bearer <jwt>` and `x-api-key: <jwt>` (the SDK sets the key header from the key it was built with, so the factory passes the JWT as the client key) and `anthropic-version: 2023-06-01`.
- The identity headers match the coding plan's set **minus** the signing headers and **minus** `x-session-id` (ZCode sends no session id on this path): `User-Agent: ZCode/4.2.0 ai-sdk/anthropic/3.0.81`, `X-ZCode-App-Version: 4.2.0`, `X-Title: Z Code@cli`, `HTTP-Referer: https://zcode.z.ai`, `X-Release-Channel`, `X-Client-Language`, `X-Client-Timezone`, `X-ZCode-Agent: glm`, `X-Platform`, `X-Os-Category`, `X-Os-Version`, and the attribution headers `x-request-id` / `x-zcode-trace-id` / `x-zcode-session-type`.
- The body keeps the plan 492 mapping (`thinking.type=enabled`, `output_config.effort`, the caller's `max_tokens`) and every other member.
- **No** handshake, **no** signature, **no** PoW, **no** `X-Client-Sig` / `X-Client-Pow` / `X-App-Id`. A test must assert those headers are absent.

**Verify**: `CGO_ENABLED=1 go test -tags fts5 ./plugins/subscriptions/zcode -run 'Test(StartPlan|Transport)' -count=1` → all pass.

### Step 6: Carry the new shape through the gateway and the three surfaces

- `pkg/gateway/subscriptions_api.go`: the usage DTO gains `models` (the per-model entries) and the account DTO gains `plan_expires_at`; the plan's name rides in the existing account detail.
- `frontend/src/lib/api.ts`: `SubscriptionUsage.models` and `SubscriptionAccount.planExpiresAt`.
- `frontend/src/lib/subscriptionUsage.ts`: when `models` is non-empty, the line is one percentage per model followed by the shared reset date — `GLM-5.4 100% · GLM-5.3-Flash 100% · GLM-5.2 100% · GLM-5-Turbo 100% · 12月14日` — using the existing `models.usageInterval` / `models.usageWeek` window labels **not** for these (they are 5h / week); the model names are the data. The reset date is the earliest `resets_at`, formatted like the coding plan's weekly reset (`YYYY-MM-DD`, or the time when it is today). A plan with no models leaves today's rendering untouched.
- `frontend/src/lib/subscriptionState.ts`: `accountLine` appends the plan expiry to the detail — `name（ZCODE WEEKEND BUILD · 12月14日 09:00）` — formatted in the viewer's locale; the expiry is omitted when absent.
- `frontend/src/components/models/SubscriptionLoginFlow.vue` and `editors/vscode/webview/src/components/settings/AccountRow.vue`: draw the per-model line through the shared formatter (one implementation, two surfaces).
- `pkg/tui/setup.go`: the same shape for the terminal — a per-model line under the account line, and the plan expiry in the account line (the terminal's own date format).

Tests: the formatter's per-model branch (order, unknown kinds skipped, missing percentage, missing reset, the reset date formats), the account line with and without an expiry, and the gateway DTO's new fields.

**Verify**: `cd frontend && corepack pnpm exec vitest run src/lib/subscriptionUsage.test.ts src/lib/subscriptionState.test.ts src/components/models/SubscriptionLoginModal.test.ts && corepack pnpm typecheck && CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway ./pkg/tui -count=1` → all pass.

### Step 7: Regenerate the bridges and run the gates

```bash
scripts/gen-subscription-plugins.sh
cp cmd/forebrain/plugins_local_gen.go "$TMPDIR/plugins_local_gen.494.go"
cp frontend/src/plugins/local_subscriptions.gen.ts "$TMPDIR/local_subscriptions.494.ts"
scripts/gen-subscription-plugins.sh
cmp -s cmd/forebrain/plugins_local_gen.go "$TMPDIR/plugins_local_gen.494.go"
cmp -s frontend/src/plugins/local_subscriptions.gen.ts "$TMPDIR/local_subscriptions.494.ts"
```

Both `cmp` calls must exit 0. Then run every command in “Commands you will need”, plus the VS Code extension's own gates (`cd editors/vscode && npm run typecheck && npm test`), and finish with `git add -N` on the new files plus `git diff --check`.

**Verify**: `CGO_ENABLED=1 go build -tags fts5 -o "$TMPDIR/forebrain-494" ./cmd/forebrain && git add -N -- plugins/subscriptions/zcode frontend/src/lib && git diff --check` → exit 0.

### Step 8: Live acceptance — one login, two plans

The owner completes the BigModel browser authorization once. Then, in an isolated home (the same recipe plan 493 used: `.forebrain/skills/run-forebrain/driver.sh` with a unique `FOREBRAIN_RUN_WORK`, `FOREBRAIN_RUN_SESSION` and `FOREBRAIN_RUN_PORT`):

1. `/connect` lists **two** ZCode entries: `智谱 GLM Coding Plan` and `智谱 Start Plan`, and signing in to either serves both (one browser authorization).
2. The Start Plan entry's models are GLM-5.4 / GLM-5.3-Flash / GLM-5.2 / GLM-5-Turbo, each showing its context window, output cap and levels.
3. The account line shows the plan name and its expiry; the quota line shows one percentage per model and the shared reset date, and the numbers match the BigModel account page at about the same time.
4. Provision GLM-5.4 and run a turn: the assistant answers exactly the fixed token asked for. The provider debug log shows the request went to `zcode.z.ai/api/v1/zcode-plan/anthropic/v1/messages` and carries **no** `X-Client-Sig` / `X-Client-Pow` / `X-App-Id`.
5. The same home served through the gateway shows the Start Plan account row and its per-model percentages; the VS Code extension shows them too.

Evidence: the screens and the debug log under the isolated home. If the owner cannot authorize, report **BLOCKED** with the exact step — never claim the plan works from a mock.

## Test plan

- **Contract**: `Usage.Models` and `Account.PlanExpiresAt` are additive; the coding plan's usage and account answers are byte-identical to today.
- **Resolver**: the Start Plan provider rule and endpoint produce the four rows of the table; the coding plan's rows are unchanged.
- **Balance**: envelope success/failure, plan selection (active / expired / absent), bucket→model mapping, percentage (rounding, missing total), reset time, expiry, credential cache.
- **Transport**: both credential headers, the identity header set, the **absence** of every signing header, the body mapping, a foreign-origin refusal and no credential in the logs.
- **Surfaces**: the per-model line's order and formats, the account line with and without an expiry, the gateway DTO, and the coding plan's own line unchanged.
- **Live**: one authorization, two entries, the per-model balances, a real signed-free GLM-5.4 answer from the Start Plan endpoint.

## Done criteria

- [ ] `智谱 Start Plan` appears as its own entry in /connect and in the three surfaces' account lists, and one BigModel sign-in serves it and the coding plan.
- [ ] Its requests carry the ZCode JWT in `Authorization` and `x-api-key`, reach `https://zcode.z.ai/api/v1/zcode-plan/anthropic/v1/messages`, and carry no handshake, signature or PoW.
- [ ] Its four models expose their context window, output cap, levels and modalities, and a real GLM-5.4 turn answers from the Start Plan allowance.
- [ ] Its balance shows one remaining percentage per model plus the reset date on all three surfaces, and the numbers match the vendor's account page.
- [ ] The coding plan's entries, quota, models and requests are unchanged by this phase.
- [ ] Every command in “Commands you will need” passes; the generated bridges are idempotent; only in-scope files changed relative to `$BASE`.
- [ ] No real credential appears in any diff, test output or report.

## STOP conditions

- The live account's Start Plan answers a shape other than the one above (different envelope, different bucket fields, a different endpoint) — stop and reconcile the evidence instead of guessing.
- The Start Plan request needs a signature, a handshake or any header this plan does not send — that contradicts the vendor's own rule; stop and report.
- The account's plan expiry or per-model buckets cannot be read without a second sign-in — stop and report, because that contradicts "one login serves both".
- The shared contract cannot carry the per-model balance without breaking the coding plan's answers — stop and report.
- A verification fails twice, or a failure is in another agent's in-progress files.
- The owner cannot complete the authorization: report **BLOCKED**, not done.

## Maintenance notes

- The Start Plan path is deliberately unsigned. A future ZCode version that requires signing for `mode: "start-plan"` must add it in the Start Plan transport only, never by reusing the coding plan's signer implicitly.
- The plan snapshot cached in the credential record is display-only; the authoritative numbers are always the live balance read.
- A reviewer must check: no signing on this path, the remaining-share sense of the percentage, one percentage per model, and that the coding plan's own answers did not move.

## Implementation Status

**DONE（2026-12-12）**——worktree 分支 `494-zcode-start-plan` 的两个 DCO 提交（`4a33b444`、`8a627d6a`）以 `--no-ff` 合入 dev：`4f3cee6c`。登录、余额（带本安装自有设备 id 的 `X-Device-Mid`）、四个模型与三端额度行完成，余额端点真机 200。

- **订正**：执行期间把推理端的 `405 / 3012` 归因为「零信任客户端按进程注入」，该结论**错误**，已在 [496](496-zcode-start-plan-inference.md) 用实验推翻：Clash 代理、直连、零信任、TLS 栈、JWT 实例都不是判别点；真因是服务端的**官方客户端门**（鉴权 JWT ＋ UA 含 `ZCode/` 或 `X-ZCode-App-Version` ＋ `system` 前两块逐字等于官方两段）。推理由 496 打通。
- Done 判据里两条在 496 之后的最终形态：「a real GLM-5.4 turn answers from the Start Plan allowance」成立（496 真机 `START-PLAN-OK`，Start Plan 桶扣费）；「carry the JWT in `Authorization` and `x-api-key`」修正为只带 `Authorization`——官方请求不发 `x-api-key`。
- 本机计划的桶是一次性的（`period: one_time`），不是每日重置；行里的「重置日」实际是计划到期时间。
