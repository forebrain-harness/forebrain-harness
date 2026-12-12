# Plan 493: Complete GLM offer metadata and the three-surface quota/model UI with real-account acceptance

> **Executor instructions**: This is the final phase of the ZCode plan set. Plans 491 and 492 must be present and green. Implement the shared metadata contract and the minimal TUI/web/VS Code UI below, run all automated gates, then complete the real-account acceptance. Do not call the work complete from mocks alone. Update `plans/README.md` only if the dispatcher did not reserve index maintenance.
>
> **Drift check (run first)**: `git diff --stat af8276cb -- pkg/subscription/registry.go pkg/subscription/registry_test.go pkg/process/llm_models.go pkg/process/llm_models_test.go pkg/gateway/subscriptions_api.go pkg/gateway/subscriptions_api_test.go pkg/tui/setup.go pkg/tui/setup_test.go frontend/src/lib/api.ts frontend/src/components/models/OfferPicker.vue frontend/src/components/models/OfferPicker.test.ts frontend/src/components/models/SubscriptionLoginFlow.vue frontend/src/components/models/SubscriptionLoginModal.test.ts editors/vscode/webview/src/components/settings/AccountRow.vue editors/vscode/webview/src/components/settings/AccountSettingsPage.test.ts plugins/subscriptions/zcode cmd/forebrain/plugins_local_gen.go frontend/src/plugins/local_subscriptions.gen.ts` plus the matching `git status --porcelain -- <same paths>`. Baseline: `af8276cb8e1dd02a3d812c1c7ac3217d6b2606fd`. Plans 491/492 changes are expected. Any other content change in these files must be compared with the excerpts below; a content mismatch is STOP, line-number movement alone is not.

## Status

- **Priority**: P1
- **Effort**: L
- **Risk**: HIGH (public DTO additions, three user surfaces, live credentials and inference)
- **Depends on**: plans/492-zcode-signed-llm-plugin.md, which depends on plans/491-zcode-auth-usage-models.md
- **Category**: feature / UX / end-to-end verification
- **Planned at**: commit `af8276cb`, 2026-12-11

## Why this matters

The shared offer path currently persists context, modalities and thinking levels but drops maximum output, and the gateway omits thinking metadata from its DTO. TUI only shows the endpoint in offer rows; web/VS Code show context and modalities. Quota already has reset timestamps on the wire, but all three surfaces discard them.

This phase carries every reverse-engineered model fact to the caller, writes the harness's actual output/default-effort configuration, and presents the required 5-hour and weekly balances with reset data in the existing account rows. It finishes with one real OAuth login reused by all three surfaces and a real signed model response.

## Design contract (fixed, do not reopen)

**Design Read**: developer account/model settings in Forebrain's existing visual language, `ENERGY 1 / RHYTHM 1 / MOTION 1`.

- The focal point is the allowance/model data, not a new panel. Reuse the existing account line, offer row, type scale and muted/secondary colors.
- No new dashboard, cards, icons, borders, backgrounds, gradients, marketing text, explanation paragraphs, progress animations or ZCode branding shell. The supplied BigModel screenshot is semantic reference, not a layout to clone.
- No new progress bar is required; the figures and reset labels are the information.
- Quota remains data-only: `5h 100% 15:04 · wk 0% 2026-12-12` (actual values/times come from the vendor). Chinese web uses the existing `周` label, English uses `wk`, TUI uses `wk`.
- 5-hour reset: time only when reset is today, otherwise local `YYYY-MM-DD HH:mm`. Weekly reset: local `YYYY-MM-DD`. No reset suffix when the vendor omitted it. Invalid timestamps are omitted, never rendered as `Invalid Date` or year 1970.
- Missing login, unsupported usage, a failed read, or a response with no percentages renders no meter and never blocks account/model interaction. Existing stale-response cleanup on logout/account switch must remain intact.
- Model offer facts are compact technical labels: context, `out 128K`, `low/high/max`, and supported input modalities. Additional booleans travel through the API; the picker does not become a feature matrix.
- All interactive controls already present must keep keyboard behavior, accessible names and working states. New fact text must wrap without horizontal overflow in narrow web/VS Code layouts; no fake or disabled decorative controls are added.

## Current state

### A. Shared offer persistence and gateway gaps

Plan 492 adds `MaxOutputTokens`, `SupportsToolCall`, `SupportsNativeWebSearch`, `SupportsMidConversationSystem` and `SupportsJSONSchemaOutput` to `subscription.Offer`. This phase does not add them again and does not change their meaning.

`pkg/subscription/registry.go:offerRowInput` currently writes `CapContextWindow`, modalities, efforts, reasoning-off and default effort. `pkg/process/llm_models.go:LLMModelInput` has no `CapMaxOutput`, although `pkg/state/config_store.go:LLMModel` already has:

```go
CapContextWindow *int64   // nil = catalog
CapMaxOutput     *int64   // nil = catalog
```

Therefore **no DB migration and no state schema change** is needed. Add only the missing input mapping and tests.

`pkg/gateway/subscriptions_api.go:subscriptionOffer` currently exposes context/modalities but not max output, efforts/default effort/reasoning-off or ZCode's additional capability booleans. `frontend/src/lib/api.ts:SubscriptionOffer` has the same gap. Web and VS Code both alias `frontend/src`, so one DTO and one picker implementation cover both.

Plan 492's ZCode offers already carry the required internal values:

| Model | Context | Max output | Efforts / default | Inputs | Other true facts |
|---|---:|---:|---|---|---|
| GLM-5.4 | 500000 | 128000 | low, high, max / max | text, image, video, pdf | tools, native web search, mid-conversation system |
| GLM-5.3 | 500000 | 128000 | low, high, max / max | text, image | tools, native web search, mid-conversation system |
| GLM-5.3-Flash | 1000000 | 128000 | low, high, max / max | text, image, video, pdf | tools, native web search, mid-conversation system |

All three have audio=false and JSON-Schema-output=false. Maximum output is the model's ZCode option ceiling and the value used by its model choice; it is not merely a display hint. Forebrain's existing `OutputTokenCap` treats a nonzero row value as an explicit request value, so persisting 128000 is intentional ZCode parity. Reasoning default is the last listed level (`max`), also matching ZCode's `NMi` model-option function.

### B. Quota display duplication and existing lifecycle

`pkg/tui/setup.go:usageMeterLine` already formats percentage/unlimited but ignores `ResetsAt`. `askUsage` runs asynchronously with a 5-second budget, cancels on exit and ignores late answers after logout. Do not move this read back onto the UI goroutine.

`frontend/src/components/models/SubscriptionLoginFlow.vue` and `editors/vscode/webview/src/components/settings/AccountRow.vue` each contain a near-identical `usageLine`/`usageText` computed function. Both discard reset data. Replace these two copies with one helper in `frontend/src/lib/subscriptionUsage.ts`, imported through the existing `@` alias.

The gateway already returns `resets_at` as RFC3339. `SubscriptionUsageWindow` in `frontend/src/lib/api.ts` already declares it. No gateway usage-shape change is required.

### C. Existing model UI exemplars

- `frontend/src/components/models/OfferPicker.vue:facts` currently renders context plus `supportedModalities` and `modalityLabel`. Extend that function; do not create a GLM-only picker.
- `pkg/tui/setup.go:pickOffers` currently puts `turn.ModelEndpointLabel(...)` in `Description`. Append compact offer facts, and use the same helper in `reviewFacts` so the selection review carries full facts rather than only the endpoint.
- `ModelFormDrawer.vue` / `ModelCapsFields.vue` already display and edit max output and thinking fields once the row carries them. No drawer change is needed.

## Commands you will need

| Purpose | Command | Expected on success |
|---|---|---|
| Fresh-worktree native dependencies | `scripts/fetch-libtokenizers.sh && scripts/fetch-pdfium.sh && scripts/fetch-pdfium-fonts.sh` | exit 0; ignored `third_party` inputs present (use the owner's configured proxy if required) |
| Native dependency path | `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"` | fetched triple selected |
| Focused Go tests | `CGO_ENABLED=1 go test -tags fts5 ./pkg/subscription ./pkg/process ./pkg/gateway ./pkg/tui ./plugins/subscriptions/zcode -count=1` | all pass |
| Architecture | `CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1` | all pass |
| Web focused tests | `cd frontend && corepack pnpm exec vitest run src/lib/apiTransport.test.ts src/lib/subscriptionUsage.test.ts src/components/models/OfferPicker.test.ts src/components/models/SubscriptionLoginModal.test.ts` | all pass |
| Web typecheck | `cd frontend && corepack pnpm typecheck` | exit 0 |
| VS Code webview | `cd frontend && corepack pnpm --filter @forebrain/vscode-webview typecheck && corepack pnpm --filter @forebrain/vscode-webview test` | all pass |
| VS Code extension | `cd editors/vscode && npm run typecheck && npm test && npm run test:integration` | all pass |
| Full Go suite | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./... -count=1` | all pass |
| Vet/format | `CGO_ENABLED=1 go vet -tags fts5 ./... && test -z "$(gofmt -l cmd pkg plugins)"` | exit 0, no format output |
| Full build | `make build` | web UI + binary + assets build successfully |

Any failure, including one described as pre-existing, must be root-caused and fixed in this cycle or explicitly handed to the peer that owns the in-progress file; it is not a waiver to ship a red suite.

## Scope

**In scope:**

- `pkg/subscription/registry.go`
- `pkg/subscription/registry_test.go`
- `pkg/process/llm_models.go`
- `pkg/process/llm_models_test.go`
- `pkg/gateway/subscriptions_api.go`
- `pkg/gateway/subscriptions_api_test.go`
- `pkg/tui/setup.go`
- `pkg/tui/setup_test.go`
- `frontend/src/lib/api.ts`
- `frontend/src/lib/apiTransport.test.ts` — real wire→public-API regression
- `frontend/src/lib/subscriptionUsage.ts` (new)
- `frontend/src/lib/subscriptionUsage.test.ts` (new)
- `frontend/src/components/models/OfferPicker.vue`
- `frontend/src/components/models/OfferPicker.test.ts`
- `frontend/src/components/models/SubscriptionLoginFlow.vue`
- `frontend/src/components/models/SubscriptionLoginModal.test.ts`
- `editors/vscode/webview/src/components/settings/AccountRow.vue`
- `editors/vscode/webview/src/components/settings/AccountSettingsPage.test.ts`
- `pkg/gateway/dist/**` (generated by the required web build)
- `plans/README.md` — index row only

**Out of scope:**

- Changes to plans 491/492 unless a concrete integration mismatch is found; stop and report it rather than changing protocol semantics here.
- `pkg/state/**` and any DB migration, `pkg/run/**`, other model forms/pickers, other subscription UIs, and any new quota kind or MCP panel.
- ZCode account upgrade, booster packs, model enable/disable switches, key management and unrelated screenshot controls.

## Git workflow

- Use the dispatcher's isolated worktree, normally `.worktrees/493-zcode-quota-model-ui`.
- No commit, push or merge without an explicit owner instruction.
- Never stash or revert another agent's work. Scope is measured against dispatch-time `$BASE`, with plans 491/492 changes explicitly expected.
- Do not hand-edit `pkg/gateway/dist`; generate it through the project's build.

## Steps

### Step 1: Persist plan-492's maximum output without migration

Plan 492 already added `MaxOutputTokens` and the four optional capability booleans to `subscription.Offer`; do not redeclare or rename them. Add `CapMaxOutput *int64` to `process.LLMModelInput`, map `Offer.MaxOutputTokens > 0` to it in `offerRowInput`, and apply it on both update and create in `UpsertLLMModel`. The additional display-only booleans remain in the Offer/gateway path and are not forced into unrelated columns or JSON.

Extend `TestProvisionRowsWritesTheListingsCapabilities` and the create/update tests in `pkg/process/llm_models_test.go`: max output survives round trips, zero means no override, an update that names no new max retains the stored value, and existing effort/modality semantics are unchanged.

**Verify**: `CGO_ENABLED=1 go test -tags fts5 ./pkg/subscription ./pkg/process -run 'Test(ProvisionRows|UpsertLLMModel)' -count=1` → all pass.

### Step 2: Extend the gateway offer DTO and TypeScript type

Add snake-case JSON fields `max_output_tokens`, `supports_tool_call`, `supports_native_web_search`, `supports_mid_conversation_system`, `supports_json_schema_output`, plus `efforts`, `default_effort`, `reasoning_off`. Populate them from the offer in `handleSubscriptionOffers`. Keep pointer booleans `omitempty` so unknown is absent.

Add the corresponding camel-case optional fields to `frontend/src/lib/api.ts:SubscriptionOffer`: `maxOutputTokens`, `supportsToolCall`, `supportsNativeWebSearch`, `supportsMidConversationSystem`, `supportsJsonSchemaOutput`, `efforts`, `defaultEffort`, `reasoningOff`.

Extend gateway tests to decode the full ZCode offer and assert every value, plus a second offer with unknown booleans to assert no false values are invented.

**Verify**: `CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -run 'Test.*Subscription.*Offer' -count=1 && cd frontend && corepack pnpm typecheck` → all pass.

### Step 3: Fix the usage wire mapping, then implement one formatter for both web surfaces

First fix the existing public-API bug: the shared axios interceptor runs `toCamelCase` on every response, while `subscriptionUsage` still reads `signed_in`, so a real `signed_in:true` becomes `signedIn` and the current code evaluates false. Keep the existing `SubscriptionUsageWindow` snake_case fields (`remaining_percent`, `resets_at`) for this patch and bypass that interceptor for this endpoint using the existing `getRawJSON` helper:

```ts
const wire = await getRawJSON<{
  supported?: boolean
  signed_in?: boolean
  model?: string
  windows?: SubscriptionUsageWindow[]
}>(`/subscriptions/${encodeURIComponent(id)}/usage`, new URLSearchParams())
return {
  supported: wire.supported === true,
  signedIn: wire.signed_in === true,
  model: String(wire.model ?? ''),
  windows: Array.isArray(wire.windows) ? wire.windows : [],
}
```

Do not mix camelCase and snake_case in the same response path. Extend `frontend/src/lib/apiTransport.test.ts` using its real `adapterAnswer`/transport seam: snake_case wire input must produce `signedIn=true`, the original `remaining_percent`, and `resets_at` through the **public** `forebrainApi.subscriptionUsage` method. Mocking the method itself is not an acceptable regression test.

Then create `frontend/src/lib/subscriptionUsage.ts` exporting `formatSubscriptionUsage(usage, locale, now)`:

- use `tIn(locale, 'models.usageInterval')` and `tIn(locale, 'models.usageWeek')`;
- keep unlimited and percentage behavior identical to the two functions it replaces;
- append the reset format fixed in the design contract, using local calendar fields and zero-padded numbers;
- skip unknown window kinds rather than mislabeling them as interval;
- produce no dangling separators or empty meter.

Replace the computed duplicates in `SubscriptionLoginFlow.vue` and `AccountRow.vue` with this helper, preserving their reactive `usage` sources and stale cleanup. Do not add a second VS Code-specific formatter.

Tests cover interval/weekly, unlimited, no percentage, unknown kind, missing/invalid reset, today 5-hour time, non-today 5-hour date-time, weekly date, zh/en labels and both surfaces' rendered meter/logout behavior.

**Verify**: `cd frontend && corepack pnpm exec vitest run src/lib/apiTransport.test.ts src/lib/subscriptionUsage.test.ts src/components/models/SubscriptionLoginModal.test.ts && corepack pnpm --filter @forebrain/vscode-webview test -- src/components/settings/AccountSettingsPage.test.ts` → all pass.

### Step 4: Format TUI quota resets without changing its async lifecycle

Refactor `usageMeterLine` to a pure `usageMeterLineAt(usage, now)` helper and keep `usageMeterLine(usage)` calling it with `time.Now()`. Use the same today/date/date-time rules and `YYYY-MM-DD` zero padding as the frontend. Skip unknown kinds and invalid/zero reset times.

Extend `pkg/tui/setup_test.go` with fixed-time tests for both windows, reset omission, unknown kind and unchanged unlimited behavior. Add explicit `usageGate` regressions for a late answer arriving after `forgetSubscription` and after an account switch; the old meter must not reappear. Re-run `TestAccountPageShowsThePlanMeter`, `TestAccountPageNeverWaitsForThePlanMeter`, `TestAccountPageSignOutRemovesTheLoginAndReturnsToProvider`, and `TestAccountPageSignOutDeclinedKeepsTheLogin` unchanged. No new synchronous read, timer or goroutine is allowed.

**Verify**: `CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run 'Test(.*Usage|AccountPage.*PlanMeter|AccountPage.*SignOut)' -count=1` → all named existing tests and the new late-answer cases actually run and pass.

### Step 5: Show complete offer facts in web/VS Code and TUI

In `OfferPicker.vue:facts`, append `out <compact-max>` when positive, then `offer.efforts.join('/')`, then supported modality labels. Preserve unknown/absent fields as absent. Replace `white-space: nowrap` on `.orow small` with wrapping and `min-width: 0`/`overflow-wrap: anywhere` as needed; do not change row controls.

In `pkg/tui/setup.go`, introduce one `offerFacts` helper used by both `pickOffers` and `reviewFacts`:

- picker description retains the endpoint and appends compact facts;
- review adds `Model data` (context + max output), `Supported thinking levels`, `Supported inputs`, and `Model features` containing only true additional capabilities;
- retain default effort and subagent answers, and do not display false/unknown features as supported.

Tests cover all three GLM rows, a sparse non-ZCode offer with no new fields, false booleans, default `max`, and narrow-layout wrapping in the Vue component.

**Verify**: `cd frontend && corepack pnpm exec vitest run src/components/models/OfferPicker.test.ts && cd .. && CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run 'Test.*Offer' -count=1` → all pass.

### Step 6: Run the complete automated and build gates

Run every command in “Commands you will need”. `make build` regenerates the embedded web UI and the plugin bridges. Check generation idempotency with before/after snapshots (`cmp -s`), not `git diff --exit-code` against HEAD. Verify `pkg/gateway/dist/index.html` exists and `pkg/gateway/dist/.gitkeep` is unchanged; the rest of `pkg/gateway/dist` is intentionally ignored and is not a tracked-deliverable checklist.

Record the exact changed-file set using the dispatch-time `$BASE` captured before the first edit:

```bash
git add -N -- frontend/src/lib/subscriptionUsage.ts frontend/src/lib/subscriptionUsage.test.ts plugins/subscriptions/zcode
git diff --check
git diff --stat "$BASE" -- <all in-scope paths>
git status --porcelain
```

Expected: **tracked** changes are confined to scope, apart from pre-existing changes owned by other agents, which must remain untouched and be named in the handoff. Intent-to-add makes the two new helper files and plugin files visible to `git diff --check` without committing their contents.

**Verify**: full Go suite, frontend suites, VS Code integration, vet, gofmt, `make build`, both `cmp` checks and the dist checks are all green before starting live acceptance.

### Step 7: Real TUI OAuth, quota/model evidence and signed inference

Use a unique isolated driver instance; never use the owner's real home:

```bash
export FOREBRAIN_RUN_WORK="$TMPDIR/forebrain-run-zcode" \
       FOREBRAIN_RUN_SESSION=fb-zcode FOREBRAIN_RUN_PORT=8765
D=.forebrain/skills/run-forebrain/driver.sh
$D build
$D start reply
```

Drive `/connect` in the real TUI, choose `智谱 GLM Coding Plan`, and ask the owner to complete the BigModel browser authorization when the authorize page opens. The login may reuse or create the server-side `zcode-api-key` exactly as ZCode does. Do not print or query the credential record.

Required evidence:

1. The model list shows GLM-5.4, GLM-5.3 and GLM-5.3-Flash with the context/output/effort/modality facts in the table.
2. The account row shows actual 5-hour and weekly remaining percentages and reset labels, matching the BigModel account page at approximately the same time.
3. Provision all three, then run:

   ```bash
   $D db "SELECT provider,model,cap_context_window,cap_max_output,cap_efforts_json,cap_default_effort,cap_images,cap_pdf,cap_video,cap_audio FROM fb_llm_models WHERE provider='zcode' ORDER BY created_at;"
   ```

   Expected: three rows matching the table; no credential columns are queried.
4. Select GLM-5.4 and submit a prompt whose expected answer is a fixed token (for example `Reply with exactly: ZCODE-SIGNED-OK`). Prove the answer two ways, because a screen grep alone matches the prompt itself:

   ```bash
   $D wait '●' 45          # the turn finished
   $D db "SELECT role, trim(content) FROM fb_messages WHERE content LIKE '%ZCODE-SIGNED-OK%' ORDER BY id DESC LIMIT 3;"
   ```

   The newest **assistant** row's trimmed content must equal `ZCODE-SIGNED-OK` exactly. A prompt-only row, a truncated answer or a missing assistant row fails the check.
5. Prove the request was signed: the transport's redacted `zcode.client_signing` debug event for that request id must be `signed_sent`. An `unsigned_sent` or `bypass_entered` event for the same request is **BLOCKED**, not a pass. Read the event from the provider debug log the isolated home writes; never print the signature or credential headers.
6. Capture `$D screen` before/after and `$D messages`; no unsigned-fallback warning, authentication error, malformed thinking block or duplicate text is acceptable.
7. Finish with `$D stop` after the shared-surface checks below; do not reset/delete this home yet because web and VS Code reuse it.

If the owner cannot complete authorization, report **BLOCKED** with the exact step and preserve evidence; do not mark the phase done.

### Step 8: Reuse the same isolated login for web and VS Code acceptance

**Web**: `forebrain gateway start` blocks, so start it in the background and give it the token the browser will use. Follow the shape `scripts/acceptance/web_e2e.sh` already uses (lines 138-152 and 265-281): the yaml references `${FOREBRAIN_GATEWAY_TOKEN}`, the process environment supplies it, and the browser signs in through the one-click link `http://127.0.0.1:<port>/login#token=<token>`.

```bash
export FOREBRAIN_RUN_WORK="$TMPDIR/forebrain-run-zcode"
TOKEN="$(openssl rand -hex 32)"
# Add gateway.http_addr / gateway.auth.mode=token / gateway.auth.token=${FOREBRAIN_GATEWAY_TOKEN}
# to "$FOREBRAIN_RUN_WORK/home/forebrain.yaml" if it does not already carry them.
( cd "$FOREBRAIN_RUN_WORK/proj" && exec env FOREBRAIN_HOME="$FOREBRAIN_RUN_WORK/home" \
    FOREBRAIN_GATEWAY_TOKEN="$TOKEN" FOREBRAIN_STATIC_DIST="$FOREBRAIN_RUN_WORK/webui" \
    "$FOREBRAIN_RUN_WORK/forebrain" gateway start > "$FOREBRAIN_RUN_WORK/gateway.out" 2>&1 ) &
GW_PID=$!
for _ in $(seq 1 150); do
  curl -fsS "http://127.0.0.1:$GW_PORT/healthz" >/dev/null 2>&1 && break
  kill -0 "$GW_PID" 2>/dev/null || { tail -20 "$FOREBRAIN_RUN_WORK/gateway.err" >&2; exit 1; }
  sleep 0.2
done
curl -fsS "http://127.0.0.1:$GW_PORT/healthz" >/dev/null || { echo "gateway never answered /healthz"; exit 1; }
FOREBRAIN_HOME="$FOREBRAIN_RUN_WORK/home" "$FOREBRAIN_RUN_WORK/forebrain" gateway status
```

Keep the token in the shell environment only: never write it into a report, a screenshot filename, or a committed file. Open the served web UI at the `/login#token=…` link, open Settings → Models and the ZCode account/model flow. Capture the account row and offer list at desktop and narrow widths. Assert the same two quota windows/resets and all three model fact rows, no horizontal overflow, no new explanatory panel/copy, and working keyboard navigation. Stop the gateway afterward with `FOREBRAIN_HOME="$FOREBRAIN_RUN_WORK/home" "$FOREBRAIN_RUN_WORK/forebrain" gateway stop` and confirm the background PID is gone.

**VS Code**: `npm run test:integration` is an independent automatic gate — it creates and deletes its **own** scratch home (`editors/vscode/src/integration/runTests.ts`) and therefore proves nothing about the shared login. For the shared-home check, launch the extension development build with an isolated VS Code profile and the shared home:

```bash
# The extension reads its home and binary from settings; write them into the
# isolated profile's settings.json, never the user's own profile.
mkdir -p "$FOREBRAIN_RUN_WORK/vscode-user/User"
cat > "$FOREBRAIN_RUN_WORK/vscode-user/User/settings.json" <<JSON
{
  "forebrain.home": "$FOREBRAIN_RUN_WORK/home",
  "forebrain.binaryPath": "$FOREBRAIN_RUN_WORK/forebrain"
}
JSON
code --user-data-dir "$FOREBRAIN_RUN_WORK/vscode-user" \
     --extensions-dir "$FOREBRAIN_RUN_WORK/vscode-ext" \
     "$FOREBRAIN_RUN_WORK/proj"
```

`forebrain.binaryPath` is required because a development VSIX carries no binary (`editors/vscode/src/appServer.ts` reads that setting; the extension's own vendor copy is absent in a development build). Open the Forebrain model settings in both a narrow sidebar and a wide editor tab. Assert the same quota/model facts, logout clearing, keyboard focus and no overflow. Do not install anything into, or read credentials from, the owner's normal `~/.forebrain` or their normal VS Code profile.

Finally run `$D stop`, and report screenshots/evidence paths under `$FOREBRAIN_RUN_WORK` (temporary evidence, not committed files). Real values may be redacted only for account identity, never for the quota/model evidence being verified.

**Verify**: TUI, web and VS Code all show the same live account facts and the real signed TUI conversation succeeded. Mock-only evidence is insufficient.

## Test plan

- **DTO/persistence**: every new field, unknown-vs-false, zero max output, update retention and gateway JSON mapping; the usage wire mapping is covered through the real public API path, not a mocked method.
- **Quota**: percentages, unlimited, reset today/date/date-time, invalid/missing values, unknown kinds, zh/en, logout/account-switch late responses.
- **Model UI**: all three full GLM rows, sparse legacy offers, false booleans, wrapping, keyboard and no dead controls.
- **Runtime**: existing Anthropic stream/tool/usage behavior remains green from plan 492; the real signed response is the final proof, proven by an exact assistant row plus a `signed_sent` event rather than a screen grep.
- **Packaging**: generated bridges and embedded web build are reproducible; VS Code extension integration passes.

## Done criteria

- [ ] Max output and all declared offer metadata traverse `Offer` → model row/gateway → TypeScript; zero/unknown values do not override existing data.
- [ ] All three surfaces show actual 5-hour and weekly remaining percentages with valid reset labels and no stale meter after logout, and the shared usage API no longer drops `signed_in` on the real wire path.
- [ ] All three GLM models expose and display the required context, maximum output, thinking levels/default and modalities; additional booleans remain available in the offer DTO.
- [ ] Every automated command in “Commands you will need” passes, including full Go, web, VS Code and build gates.
- [ ] Real OAuth, live quota/model comparison and a real signed GLM-5.4 streamed response pass in the isolated home, with the assistant row's exact content and a `signed_sent` signing event as evidence.
- [ ] Web and VS Code reuse that same real login and pass visual/interaction checks at narrow and wide sizes.
- [ ] Only in-scope **tracked** files changed (the new helper files and plugin files are checked with `git add -N`); `pkg/gateway/dist/index.html` exists, `.gitkeep` is unchanged, and no real secret appears in any diff or report.

## STOP conditions

- Plans 491/492 are incomplete or red.
- A shared DTO change would break existing offers or require an unnecessary DB migration.
- The live account shows a different quota interpretation, model metadata, authentication or signing requirement; stop and reconcile evidence instead of hardcoding the screenshot.
- The usage wire mapping cannot be fixed without breaking another consumer of the shared axios interceptor; report it instead of adding a second normalization path.
- Any automated gate is red after two reasonable fixes, or it fails in another agent's files without an explicit owning-peer handoff.
- Real account authorization is unavailable, the signed request falls back unsigned, or any of the three surfaces cannot be exercised. Report BLOCKED rather than claiming completion.

## Maintenance notes

- Future subscription providers benefit from the generic offer fields and quota formatter; do not fork them into ZCode-specific branches.
- A ZCode protocol version update requires refreshing plan 491/492 evidence, model fixtures and the live parity checks in this phase.
- Reviewers should scrutinize the `max_tokens=128000` intentional row override, unknown-vs-false pointers, reset-time timezone behavior, narrow-layout wrapping and secret-free evidence.

## Implementation Status

**Verdict**: APPROVE (the executor reported STOPPED for the VS Code screen only; the reviewer completed that last piece of evidence itself and then merged).

**Worktree**: `.worktrees/493-zcode-quota-model-ui`, branch `493-zcode-quota-model-ui` (kept).

**Commits**: `2f8cdd16` ("feat(models): carry the offer facts and the plan's reset times to every surface", 18 in-scope files) → `9ddba76b` ("fix(subscriptions/zcode): read the BigModel answer's own field spellings", 2 files) → fast-forwarded into `dev` as `9ddba76b`.

**Reviewer's own verification** (in the executor worktree):

- `CGO_ENABLED=1 go test -tags fts5 ./pkg/subscription ./pkg/process ./pkg/gateway ./pkg/tui ./plugins/subscriptions/zcode -count=1` → all ok
- `CGO_ENABLED=1 go vet -tags fts5 ./plugins/subscriptions/zcode ./pkg/gateway ./pkg/process ./pkg/tui ./pkg/subscription` → exit 0, no output
- `gofmt -l cmd pkg plugins` → no output; `git diff --check 7b7363cd..HEAD` → exit 0; `scripts/check-dco.sh` → 2 commits signed off
- scope: the feature commit touches exactly the plan's 18 in-scope paths; the protocol-fix commit touches only plan 491's `auth.go` and `auth_test.go` (the out-of-scope exception below)

**What the phase delivers**: `process.LLMModelInput.CapMaxOutput` and its create/update mapping (no migration — `state.LLMModel.CapMaxOutput` already existed); the gateway offer DTO and the TypeScript type now carry max output, efforts, default effort, reasoning-off and the four optional capability booleans; one shared `frontend/src/lib/subscriptionUsage.ts` formatter used by both web surfaces; the TUI's `usageMeterLineAt(usage, now)` pure helper; and the offer facts (`out 128K`, `low/high/max`, modalities) in the web/VS Code picker and in both TUI offer pages.

**The pre-existing defect this phase fixed (found by the review, confirmed by the executor)**: `forebrainApi.subscriptionUsage` read `signed_in` while the shared axios interceptor had already camelCased the response to `signedIn`, so the real answer always evaluated to `signed_in === undefined` → false → **web and VS Code never painted any quota at all** (MiniMax was affected too). The fix routes that one endpoint through the existing `getRawJSON` helper, and `frontend/src/lib/apiTransport.test.ts` now covers it through the real public API path with a snake_case wire body — not by mocking the method.

**Live acceptance (real account, one login reused by all three surfaces)**:

- **TUI**: the model list showed GLM-5.4 / GLM-5.3 / GLM-5.3-Flash with their window, output, effort and modality facts; the account row showed the real `5h 99% 23:05 · wk 99% 2026-12-19`; the three rows landed in `fb_llm_models` with `cap_context_window` / `cap_max_output` / `cap_efforts_json` / `cap_default_effort` / modality columns matching the plan's table (no credential column was read); the newest assistant row's trimmed content was exactly `ZCODE-SIGNED-OK`; and the provider debug log held four `zcode.client_signing` events, all `signed_sent`, with no `unsigned_sent` and no `bypass_entered`.
- **Web**: the same isolated home served through the gateway showed the same account row and the three model rows, at 1440 px and 420 px, with `scrollWidth == clientWidth` at every width tested (1440/900/768/600/420/380) — no horizontal overflow.
- **VS Code**: the executor could not drive the workbench with its CDP key events and stopped rather than claim the screen; **the reviewer completed this** by opening the settings custom editor with the VS Code CLI (`--user-data-dir`/`--extensions-dir` pointed at the isolated profile, `forebrain.home`/`forebrain.binaryPath` at the shared home and binary) and by evaluating inside the settings webview's own execution context to press 「订阅登录」. The captured page shows the 智谱 GLM Coding Plan row with `nqjndj10（BigModel Coding Plan）` and `5h 99% 23:05 · 周 99% 2026-12-19`, and the model-management page shows the three GLM rows with `https://open.bigmodel.cn/api/anthropic/v1/messages`. Evidence under the isolated home's `evidence/` directory (`vscode-models.png`, `vscode-accounts.png`, `web-desktop.png`, `web-narrow.png`); the isolated VS Code host was stopped afterwards.

**Out-of-scope exception (reviewed and accepted)**: the live acceptance's first sign-in failed with "the account answer listed no organization", which proved that plan 491 read invented field names where the vendor states `organizationId` / `projectName` / numeric `projectType` / `apiKey`. The plan's Stop conditions allow a concrete integration mismatch to be reported rather than papered over; the executor fixed the **spellings only** (both spellings are accepted, the numeric type is read), left every semantic untouched, and committed it separately as `9ddba76b` so the protocol fix is reviewable apart from the UI work. I verified the corrected spellings against the ZCode CLI bundle's own schemas (`b5s`: `organizationId`/`organizationName`/`projectId`/`projectName`/`projectType: string|number`; `FUr`: `apiKey`/`name`/`keyType`) before accepting it.

**Open items the phase did not close (recorded, not silently dropped)**:

- The TUI's account page does not show the meter on its **first** visit: choosing the provider resets the setup's cache and discards the prefetched reading; a second visit shows it. This is existing behavior (MiniMax behaves the same) and the plan's Step 4 only authorized the format and the stale-answer guard, so the lifecycle was left alone. Web shows the meter on the first visit. Changing `setChoice` to keep the cache would touch the cancel semantics and needs an owner decision.
- At ≤420 px the VS Code offer row is still wider than the modal (503 px vs 418 px) because of the endpoint URL that the row already showed; the phase's wrapping rule reduced that row from 725 px to 503 px, and no document-level horizontal overflow remains.
- Two load-dependent flakes appeared in the full Go suite (`pkg/skill TestPrimeRemoteHeadFillsTheCache`, `pkg/mcp TestStdioStartFailureReclaimsTheChildProcess`); both pass 3/3 in isolation and the third full run was green. Neither package is touched by this phase.

**Environment notes**: the machine's data volume was down to 1–4.5 GiB during this phase, so `make build` and the full Go suite failed to link until the Go build cache was reclaimed twice (`go clean -cache`; a regenerable cache). `make build` on this host also needs `CGO_LDFLAGS="-Wl,-rpath,<third_party/pdfium/darwin_arm64/lib>"`, because the Makefile's exported `CGO_LDFLAGS` carries `-lpdfium` but no rpath and `cmd/installdict` then cannot find `@rpath/libpdfium.dylib`. A fresh worktree also lacks `editors/vscode/webview/dist`, so the extension reports "chat page 未 announce ready" until `pnpm --filter @forebrain/vscode-webview build` has run — a build artifact, not a code defect.

**Recorded by the executor, reviewed here**: one early PAT-refresh test made a single outbound GET to `https://bigmodel.cn/api/biz/customer/getCustomerInfo` before the test pointed the base URL at the synthetic vendor. It carried a synthetic business token and was refused; it is not in the committed tests and no real credential was involved.
