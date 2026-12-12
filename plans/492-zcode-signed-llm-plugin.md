# Plan 492: Register the ZCode subscription and implement its signed Anthropic LLM path

> **Executor instructions**: Follow this plan in order and run every verification gate. Do not substitute a bare bearer-token client for ZCode's V4 client-signing protocol. This phase depends on plan 491's auth, quota and model foundation being present and green. Update `plans/README.md` only if the dispatcher did not reserve index maintenance.
>
> **Drift check (run first)**: `git diff --stat af8276cb -- pkg/subscription/registry.go pkg/subscription/registry_test.go cmd/forebrain/plugins_local_gen.go frontend/src/plugins/local_subscriptions.gen.ts plugins/subscriptions/zcode` and `git status --porcelain -- pkg/subscription/registry.go pkg/subscription/registry_test.go cmd/forebrain/plugins_local_gen.go frontend/src/plugins/local_subscriptions.gen.ts plugins/subscriptions/zcode`. The baseline is `af8276cb8e1dd02a3d812c1c7ac3217d6b2606fd`. Plan 491's new files are expected, not drift. Confirm `auth.go`, `models.go`, `models_static.go`, `usage.go`, `zcode.go` and their tests exist, then run `CGO_ENABLED=1 go test -tags fts5 ./plugins/subscriptions/zcode -count=1`; a missing or red plan-491 foundation is a STOP. Any other change in this phase's named files is drift.
>
> **Known facts about plan 491's code** (verified by the reviewer after phase 491 landed, so you do not re-derive them): the plugin already ships `auth.go` (CLI OAuth + credentials + PAT), `usage.go` (the 5-hour/weekly quota reader), `models.go` (the provider-document resolver, reading ZCode's real document shape) and `models_static.go` (the shipped fallback table). Plan 491's `zcodeSubscription` is an unregistered shell that already implements `subscription.UsageReader`; this phase adds the rest of the subscription contract and the registration. Plan 491's model resolver returns the vendor's **wire ids** (`GLM-5.4`, `GLM-5.3`, `GLM-5.3-Flash`, uppercase) — use those ids in offers, not lowercased ones. It also exposes `resolution.RejectedRules` for rules Go's RE2 cannot express; that list is informational, and the only such rule in the current document (`.*glm-4\.6(?!v).*`) never touches the three models this plan offers.

## Status

- **Priority**: P1
- **Effort**: L
- **Risk**: HIGH (request signing, credentials, streaming, cross-platform identity)
- **Depends on**: plans/491-zcode-auth-usage-models.md
- **Category**: feature / security-sensitive third-party protocol integration
- **Planned at**: commit `af8276cb`, 2026-12-11

## Why this matters

A login and a model picker are not a working subscription. ZCode's Coding Plan inference requires a PAT, a ZCode-shaped Anthropic request, V4 handshake and Ed25519 request signing, proof of work, and separate retry behavior for signature rejection and PAT rejection. This phase wires those pieces into the existing plugin registry so `/connect`, web model management and VS Code can provision and call the models.

The UI metadata completion and real-account three-surface acceptance are plan 493. This phase must nevertheless expose a fully usable provider: registration, login, listing, provisioning, signed streaming inference and logout.

## Locked contract

- New provider and subscription id: `zcode`; label: `ZCode GLM Coding Plan` / `智谱 GLM Coding Plan`.
- Endpoint: `https://open.bigmodel.cn/api/anthropic`, display path `/v1/messages`; the effective POST is `https://open.bigmodel.cn/api/anthropic/v1/messages`.
- Use `anthropic.NewAgentLLMWithTransport`, not a new agent loop and not OpenAI Chat Completions. Preserve the existing Anthropic message conversion, replayed thinking, prompt caching, tool calls, SSE accumulation and error normalization.
- The transport may rewrite only ZCode-specific request attributes and headers. It must not truncate messages, drop tools, bypass prompt-cache markers or replace the SSE parser.
- Protocol/client version is `4.2.0`; `X-Title` is `Z Code@cli` because this integration follows the standalone CLI OAuth and client path.
- Keep the official V4 fail-open/fail-closed state machine exactly: invalid credential/disposal fails closed; eligible handshake failures send unsigned; signature rejection refreshes the private key once, and a second rejection enters unsigned bypass for that signer generation. This is ZCode's own behavior, not permission to omit signing on the first request.
- Never log a PAT, business token, signing secret, Ed25519 private key, `privateCipher`, signature, PoW preimage or complete credential-bearing header set. Logs may contain request id, origin and a small enumerated reason.
- Telemetry must sit **outside** the signing network function: `llm.WrapHTTPTransport(roundTripperFunc(t.roundTrip))`, where `t.roundTrip` is the function that attaches credentials/signatures and calls the raw base transport. Telemetry therefore sees the original unauthenticated request and final model response, never PAT/signature material. The V4 handshake uses a separate bounded raw client and never passes through payload telemetry. Do **not** use `llm.WrapHTTPTransport(nil)` as the base beneath already-authenticated requests; that ordering writes secrets to payload files.
- Emit only a redacted `zcode.client_signing` debug event with `signed_sent`, `unsigned_sent` or `bypass_entered`, request id, origin and reason. Plan 493 requires a real `signed_sent`; unsigned fallback is not accepted as proof of a signed conversation.
- No real-account calls in this phase's automated tests. Plan 493 performs the single shared real OAuth and LLM acceptance.

## Current state and source evidence

### A. Forebrain construction path

`plugins/subscriptions/qkey/plugin.go` is the current registration exemplar:

```go
func init() {
    config.RegisterProviderPlugin(config.BuiltinProvider{
        ID: "qkey", Label: "QKey", LabelZH: "QKey 中转",
        LoginBacked: true,
        Endpoints: []config.ProviderEndpoint{{BaseURL: relayBaseURL}},
    })
    llm.RegisterProviderFactory("qkey", newQKeyLLM)
    subscription.Register(qkeySubscription{})
}
```

`llm.ProviderLLMRequest` supplies `Model`, `BaseURL`, `APIPath`, `MaxOutputTokens` and `ParamsJSON`. `pkg/run` already calls `llm.BuildProviderLLM` and wraps the returned client in usage accounting; do not edit `pkg/run`.

**This phase**, not plan 493, adds the additive `subscription.Offer` fields required by ZCode offers: `MaxOutputTokens int64`, `SupportsToolCall`, `SupportsNativeWebSearch`, `SupportsMidConversationSystem`, `SupportsJSONSchemaOutput` (the last four `*bool`). Pointer booleans preserve unknown versus false. `pkg/subscription/registry_test.go` covers these fields without changing existing offer behavior. Plan 493 adds only `process.CapMaxOutput` persistence and the gateway/frontend/UI mappings. Until that later persistence lands, the existing `llm.OutputTokenCap` still limits a fresh ZCode row to 32000; do not claim that plan 492 already sends 128000 by default.

`pkg/llm/anthropic/agent_llm.go` provides:

```go
func NewAgentLLMWithTransport(
    apiKey, baseURL, model string, maxTokens int64,
    transport http.RoundTripper, effort ...string,
) llm.LLM
```

It sets `MaxTokens` and `OutputConfig.Effort` but does not add ZCode's mandatory `thinking.type=enabled`; the transport must add that field while retaining every other body member. `config.ParseLLMRequestParamsJSON` and `config.ReasoningEffort` are the existing way to recover the row's selected level from `ParamsJSON`.

Plan 491 supplies the unregistered `zcodeSubscription`, `EnsureFreshCredentials`, forced PAT refresh, `UsageReader`, the effective model resolver and `FromStaticList` fallback. Reuse them; do not create a second token cache in this phase.

### B. Generated bridge

`cmd/forebrain/plugins_local_gen.go` currently blank-imports qkey, qodercn and workbuddy. `frontend/src/plugins/local_subscriptions.gen.ts` imports their `frontend/index.ts` modules in the same order. `scripts/gen-subscription-plugins.sh` is executable and generates both files from `plugins/subscriptions/*`; run it, do not hand-maintain plugin order.

### C. ZCode identity and attribution headers

Source symbols `DKc`, `H4i`, `xbt`, `r1n` establish:

```text
x-api-key: <PAT>
Authorization: Bearer <PAT>
anthropic-version: 2023-06-01
Content-Type: application/json
User-Agent: ZCode/4.2.0 ai-sdk/anthropic/3.0.81
HTTP-Referer: https://zcode.z.ai
X-ZCode-App-Version: 4.2.0
X-Title: Z Code@cli
X-Release-Channel: production
X-Client-Language: <printable locale or unknown>
X-Client-Timezone: <printable IANA/local zone or unknown>
X-ZCode-Agent: glm
X-Platform: <goos>-<node-compatible-arch>
X-Os-Category: macos | windows | linux
X-Os-Version: <OS release>
x-request-id: <fresh UUID per attempt>
x-session-id: <normalized current session, or stable per-client fallback>
x-zcode-session-type: main | subagent | side_chat | other (other when unknown)
x-zcode-trace-id: <fresh UUID per Execute, stable across all retries/continuations>
```

Preserve an incoming `anthropic-beta` header; do not add `advanced-tool-use-2025-11-20` unless the caller actually enabled that feature. Optional `x-query-id`, `x-zcode-query-source`, `x-zcode-session-features` and `x-zcode-anomaly-guard` are sent only when equivalent execution facts exist; do not fabricate them.

Normalize session ids as ZCode does: strip a leading `sess_` and then `subagent_agent_` when present. Use `llm.AgentSessionIDFromContext`; when absent, generate one stable random id for the transport instance so signing never receives an empty session.

Node-compatible architecture names are `amd64→x64`, `arm64→arm64`, `386→ia32`, but the OS token in `X-Platform` is Node's `darwin`, `win32`, or `linux`, so examples are `darwin-arm64`, `win32-x64`, `linux-x64`. `X-Os-Category` is the separate mapping `darwin→macos`, `windows→windows`, `linux→linux`. Do not reuse plan 491's client-config mapping (`windows-x86_64`, `darwin-aarch64`, etc.) for this header. Implement OS release for macOS, Linux and Windows with equivalent behavior in build-tagged files, not a macOS-only header or a degraded Windows fallback.

### D. V4 credential parsing and handshake

Source symbols `UUr`, `ClientRequestSigningV4Signer`, `bwo`, `Swo`, `wwo`, `kwo`, `Wka` in the ZCode CLI bundle.

Accept both credential forms:

1. Three-segment project-access JWT: header must be `{alg:"HS256",typ:"JWT",sign_type:"SIGN"}`, payload must have `token_use:"project_access"` and nonempty `api_key`. `apiKeyId` is that payload value, `secret` and `credential` are the complete PAT, and the handshake field is `accessToken`.
2. Exactly one dot: `id.secret`; `apiKeyId=id`, `secret=secret`, `credential` is the complete value, and the handshake field is `apiKey`.

Reject all other forms as invalid credential.

Handshake:

```text
POST <model-origin>/api/paas/c1f3a7e2/v2/client
Authorization: <credential>             # raw, no Bearer
Content-Type: application/json
 timeout: 10s, redirect: manual

body (one field selected by credential form):
{ "accessToken"|"apiKey": <credential>, "nonce": <16-byte hex>, "sig": <base64>, "ts": <unix-ms> }
```

Cryptographic derivation:

- HKDF-SHA256 with salt `WD_CLIENT_SIGN_KDF_SALT`, 32-byte output; use the standard `crypto/hkdf`, already used by qodercn.
- Handshake HMAC key derives with info `getSignKey_hmac`.
- HMAC message is `get_sign_key\napiKeyId\nts\nnonce`; encode the HMAC-SHA256 result in standard Base64.
- Require response `code == 200` and nonempty `data.privateCipher` (business code 500 and all other codes follow the official fail-open-eligible handshake classification).
- Decrypt the signing key with info `ed25519_priv`, preserving **both** Base64 layers: Base64-decode `privateCipher`; first 12 bytes are IV, remaining bytes are AES-GCM ciphertext+128-bit tag; AAD is `apiKeyId`. AES-GCM plaintext is UTF-8 Base64 text, so Base64-decode that plaintext **again** to obtain PKCS8 Ed25519 bytes. Parse with `crypto/x509.ParsePKCS8PrivateKey` and type-check. The independent Node/WebCrypto golden fixture must use this exact nested structure, not a Go-generated self-consistent shortcut.

Request signing per attempt:

- New 16-byte random hex nonce and current Unix milliseconds.
- Message: `apiKeyId\nclient-ms\n4.2.0\nx-session-id\nnonce`.
- Standard Ed25519 signature, Base64 encoded.
- Set `X-Client-Ts`, `X-Client-Version`, `X-Client-Sig`, `X-Session-Id`, `X-Client-Nonce`, `X-App-Id: zcode`, `X-Client-Pow`.
- PoW is 8 leading zero bits. Preimage hash is SHA256 of `apiKeyId\nzcode\nx-session-id\nclient-ms`, hex encoded, then truncated to the **first 32 hexadecimal characters**. Candidate suffix is 12-byte random hex plus an 8-digit lowercase hex counter. Accept the first candidate for which SHA256 of `<32-char-preimage-prefix>\n<candidate>` has a zero first byte. Iterate a `uint64` counter bounded by `math.MaxUint32` so a uint32 wrap cannot create an infinite loop, and check the request context during enumeration. Include an independently computed known-answer test.

Cache the private key by credential fingerprint and handshake origin with a mutex/single-flight handshake and generation counter. A credential/origin change disposes the old generation. Never cache by plaintext token in a log or exposed map key; use a SHA256 fingerprint.

### E. Retry layers and body semantics

Keep these as separate layers:

1. **Signature layer**: detect `VERIFY_SIGNATURE_INVALID` and `VERIFY_APIKEY_EXPIRED` in a 401 envelope (`msg`, `reason`, `data.reason`, `error.reason/message`). Invalidate the signing key and retry once. A second signature rejection immediately performs the official third, unsigned attempt and enters bypass for later requests. Sanitize stale `X-Client-*`/`X-App-Id` headers before every signed or unsigned attempt.
2. **PAT layer**: a credential-auth failure (401/403, provider code `3007`, or PAT expiry) calls plan 491's forced PAT refresh once and replays the complete body with new signature material. A second refusal is returned to the Anthropic client. Do not treat a signature-invalid response as evidence that the business login died.
3. **Anthropic SDK layer**: preserve the SDK's existing default `MaxRetries=2` behavior for connection errors, 408, 409, 429 and 5xx. Tests must count these outer attempts too; a transport-only test cannot prove the complete request sequence.

Request bodies are replayable and capped at 32 MiB; never read an unbounded body. Decode as a JSON object with `json.Decoder.UseNumber`, preserve every member, and ensure:

```json
{
  "thinking": {"type":"enabled"},
  "output_config": {"effort":"low|high|max"},
  "max_tokens": 128000
}
```

`max_tokens` is the already-resolved request value (32000 before plan 493 persists the 128000 row override; 128000 afterward), not a hardcoded replacement for a caller's smaller probe. If effort is absent, apply the model default `max`; if present, retain it. Do not add temperature/top-k/top-p or remove replayed thinking blocks.

Wrap the constructed `llm.LLM` in a small `zcodeLLM{inner}` implementing only `Execute` (the Anthropic concrete type exposes no optional capability beyond that interface). Each `Execute` generates one random trace UUID, attaches it to the context with a plugin-private key, and delegates. All SDK retries and output-limit continuations under that Execute therefore reuse one trace ID. Every HTTP attempt gets a fresh request UUID, nonce and timestamp. A direct transport call without the context key uses a stable transport-instance fallback, not a random value per retry.

A foreign-origin redirected request fails before credentials or signature material are attached **and before the raw base transport runs**; clear inherited `Authorization`, `x-api-key` and `X-Client-*` headers as well, so the foreign server receives zero requests. A same-origin 307/308 replays the complete body and is re-signed. This fail-closed choice is an intentional security tightening over ZCode's `origin_mismatch → unsigned` behavior, so do not describe it as byte-for-byte identical fallback semantics. A 401 envelope read for retry classification is capped at 1 MiB; close every retry response, and restore the body before returning a final response. Successful/SSE bodies are never buffered; the existing Anthropic client consumes them.

## Commands you will need

| Purpose | Command | Expected on success |
|---|---|---|
| Fresh-worktree native dependencies | `scripts/fetch-libtokenizers.sh && scripts/fetch-pdfium.sh && scripts/fetch-pdfium-fonts.sh` | exit 0; ignored `third_party` inputs present (use the owner's configured proxy if required) |
| Native dependency path | `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"` | fetched triple selected |
| Plugin tests | `CGO_ENABLED=1 go test -tags fts5 ./plugins/subscriptions/zcode -count=1` | all pass |
| Anthropic compatibility | `CGO_ENABLED=1 go test -tags fts5 ./pkg/llm/anthropic -count=1` | all pass |
| Registry compatibility | `CGO_ENABLED=1 go test -tags fts5 ./pkg/config ./pkg/llm ./pkg/subscription -count=1` | all pass |
| Architecture | `CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1` | all pass; if the baseline has failures, the phase must not add any — compare the failing test names before and after, not the count |
| Frontend install/typecheck | `cd frontend && corepack pnpm install && corepack pnpm typecheck` | dependencies install and typecheck exits 0 |
| Build | `CGO_ENABLED=1 go build -tags fts5 -o "$TMPDIR/forebrain-492" ./cmd/forebrain` | exit 0 |
| Vet | `CGO_ENABLED=1 go vet -tags fts5 ./plugins/subscriptions/zcode` | no output |
| Format | `gofmt -l plugins/subscriptions/zcode cmd/forebrain/plugins_local_gen.go` | no output |
| Cross-OS portability | source-level assertions (no cgo, no `//go:build` in the plugin except the platform files, no `syscall`), plus `go vet` on the host | passes; see the note below |

The cross-OS note: `pkg/subscription` → `pkg/process` → `pkg/pdf` → go-pdfium is a cgo chain, so `CGO_ENABLED=0` cross-compilation fails with `undefined: PdfiumImplementation` on a host without mingw-w64 — verified on this machine at the baseline commit for `pkg/subscription`, `plugins/subscriptions/workbuddy` and `plugins/subscriptions/qkey`. The repository's real Windows gate is the native `windows-latest` runner in `.github/workflows/ci.yml` (mingw-w64 plus the Windows PDFium/libtokenizers). So the local three-platform evidence is: the platform-specific files are the only OS-dependent code, they are covered by golden tests on the host, and the plugin contains no other platform branch. Do not attempt to make a `GOOS=windows` compile work on this host and do not report it as a phase failure.

## Scope

**In scope:**

- `pkg/subscription/registry.go` — additive Offer fields only
- `pkg/subscription/registry_test.go` — Offer-field compatibility tests
- `plugins/subscriptions/zcode/plugin.go`
- `plugins/subscriptions/zcode/transport.go`
- `plugins/subscriptions/zcode/signing.go`
- `plugins/subscriptions/zcode/platform.go`
- `plugins/subscriptions/zcode/platform_unix.go` (`//go:build darwin || linux`)
- `plugins/subscriptions/zcode/platform_windows.go`
- `plugins/subscriptions/zcode/platform_other.go` (unsupported OS compile fallback; no effect on the three supported systems)
- `plugins/subscriptions/zcode/plugin_test.go`
- `plugins/subscriptions/zcode/transport_test.go`
- `plugins/subscriptions/zcode/signing_test.go`
- `plugins/subscriptions/zcode/platform_test.go`
- `plugins/subscriptions/zcode/frontend/index.ts`
- `cmd/forebrain/plugins_local_gen.go` (generated)
- `frontend/src/plugins/local_subscriptions.gen.ts` (generated)
- `plans/README.md` — index row only

**Out of scope:**

- Any edit to plan-491 files except a compile error directly caused by this phase's documented consumption; report such a mismatch instead of rewriting the protocol.
- `pkg/run/**`, `pkg/llm/anthropic/**`, other plugins, `pkg/gateway/dist/**`, web/VS Code components, `process.CapMaxOutput` persistence and gateway/TypeScript offer DTOs (plan 493).
- Real credential import, ZCode CA/proxy dependency, team plans, MCP quota and unauthenticated model fallback.

## Git workflow

- Use the dispatcher's isolated worktree, normally `.worktrees/492-zcode-signed-llm-plugin`.
- No commit, push or merge without an explicit owner instruction.
- Never stash or revert unrelated work. Capture `BASE="$(git rev-parse HEAD)"` before the first edit. Scope is measured against that dispatch-time `$BASE`, with plan-491 changes explicitly expected.

## Steps

### Step 1: Implement credential parsing and cryptographic golden tests

Create `signing.go` with pure helpers for PAT parsing, HKDF, HMAC, AES-GCM key decryption, Ed25519 signing and PoW. Use fixed synthetic key material and deterministic nonce/time/random readers in tests. Include golden vectors for both credential forms, exact handshake and business-message preimages, Base64 output, the **AES-GCM → UTF-8 Base64 text → Base64 decode → PKCS8** nested structure, an 8-bit PoW candidate using the 32-character hash prefix, and a `uint64` bounded counter. Generate the nested privateCipher fixture independently with Node/WebCrypto and pin its bytes, rather than asking the Go implementation under test to generate its own expected answer. Assert every sensitive error is redacted.

**Verify**: `CGO_ENABLED=1 go test -tags fts5 ./plugins/subscriptions/zcode -run 'Test(Signing|CredentialForm|HKDF|AES|Ed25519|ProofOfWork)' -count=1` → all golden tests pass.

### Step 2: Implement platform identity with equivalent three-platform behavior

Create `platform.go` plus the build-tagged implementations. Use `runtime.GOOS/GOARCH` for platform and category, Node-compatible architecture names, `time.Local.String()` with printable fallback for timezone, and printable `X-Client-Language` or `unknown`. On Darwin/Linux read the kernel release with `x/sys/unix.Uname`; on Windows call `RtlGetVersion` through `x/sys/windows` and format `Major.Minor.Build`. The unsupported-OS file exists only to keep other Go targets compiling and is never one of the three supported implementations.

Tests check header values with injected OS facts, printable-only values, nonempty host OS release, session normalization and stable fallback session id. Cross-compile the Windows and Unix legs; do not claim to have run the Windows leg on macOS.

**Verify**: `CGO_ENABLED=1 go test -tags fts5 ./plugins/subscriptions/zcode -run 'Test(Platform|Session|Identity)' -count=1` → all pass.

### Step 3: Implement V4 handshake, key cache and signature retry

Implement the 10-second handshake, single-flight cache and generation disposal. Use an injectable `http.RoundTripper` and clock/random sources. Implement the official signature-rejection parser and retry/bypass state machine, including stale-header sanitization.

Tests prove one handshake for concurrent requests, origin-scoped isolation, first signed attempt, private-key refresh after `VERIFY_SIGNATURE_INVALID`, the immediate third unsigned attempt after a second rejection and bypass on the next request, handshake-eligible unsigned behavior, invalid-credential fail-closed behavior, context cancellation and no secret in logs.

**Verify**: `CGO_ENABLED=1 go test -tags fts5 ./plugins/subscriptions/zcode -run 'Test(Handshake|Signature|Signer|KeyCache)' -count=1` → all pass.

### Step 4: Implement the authenticated Anthropic transport

Create `transport.go` with bounded replayable bodies, ZCode body mapping, identity/attribution headers, PAT refresh and the signing layer. The default raw base is `http.DefaultTransport`; wrap the **entire authenticated round-trip function** with `llm.WrapHTTPTransport(roundTripperFunc(t.roundTrip))` so watchdog/tracing sees only unauthenticated originals, while credential-bearing retries and the separate bounded handshake stay below/ outside payload telemetry. Keep streaming response bodies untouched.

Tests use `httptest` to inspect each attempt:

- exact endpoint and all required identity headers, including `ZCode/4.2.0 ai-sdk/anthropic/3.0.81` and Node-style `win32-x64` where injected;
- both PAT header forms and a foreign origin receiving **zero requests**, with inherited sensitive headers stripped before failure;
- same-origin 307/308 body replay and re-signing;
- `thinking`, `output_config.effort`, caller-sized `max_tokens`, prompt-cache and tool body preservation;
- fresh request IDs, stable trace ID across one Execute's SDK retries/continuations, new nonce/timestamp and stable session id;
- the SDK's outer retry count included in expected sequences;
- PAT refresh only on credential-auth rejection, then one complete replay;
- signature refresh is not a business-login refresh;
- >32 MiB refusal, malformed JSON refusal, bounded 401-envelope handling, retry-body closure/restoration, non-2xx/SSE error passthrough and cancellation.

Add an integration test that installs the real `telemetry.WrapLLMHTTPTransport`, executes a signed request and handshake against synthetic servers, then recursively inspects the generated payload files. They must not contain the synthetic PAT, `sig`, `privateCipher`, `X-Client-Sig` or any complete credential header. This test proves the transport ordering rather than relying on a header-name redaction list.

**Verify**: `CGO_ENABLED=1 go test -tags fts5 ./plugins/subscriptions/zcode -run 'TestTransport' -count=1` → all pass.

### Step 5: Add the Offer fields, then register provider, login, offers, provisioning and factory

First extend `pkg/subscription/registry.go:Offer` with `MaxOutputTokens int64` and the four optional capability booleans listed in Current state. Extend `pkg/subscription/registry_test.go` so legacy offers remain byte/behavior compatible and the new fields survive provisioning input. Do not add `process.CapMaxOutput` here; plan 493 owns persistence.

In `plugin.go`, implement the three `init` registrations and the full subscription interface:

- `Flows()` returns `device_code` only.
- `Start` adapts plan 491's login handle to `subscription.Login`; the surface owns browser opening.
- `Probe` uses a bounded fresh-PAT check and maps missing/rejected/transient to missing/dead/unreachable.
- `Account` shows only stored display name/email plus `BigModel Coding Plan`; `Logout` removes only Forebrain's credential and leaves model rows intact.
- `Offers` resolves plan-491 models into `subscription.Offer` rows with `Subscription:"zcode"`, `Plan:"coding-plan"`, `PlanLabel:"GLM Coding Plan"`, provider `zcode`, base/path above, `CatalogProvider:"zhipuai"`, the first GLM-5.4 row default, all capabilities, ordered efforts, default `max`, max output, additional booleans and `FromStaticList`.
- `Provision` calls `subscription.ProvisionRows`; `RefreshKey` returns `subscription.ErrNoKeyToRefresh`.

The LLM factory uses `anthropic.NewAgentLLMWithTransport` with a placeholder/empty client key, the ZCode transport, `req.MaxOutputTokens` (falling back to `llm.OutputTokenCap` for direct calls), and effort recovered via `config.ParseLLMRequestParamsJSON` + `config.ReasoningEffort`. Return the small `zcodeLLM{inner}` described above so every Execute has one fresh trace UUID shared by all retries/continuations; do not modify `pkg/run` or the Anthropic client.

`frontend/index.ts` provides only the existing plugin flow metadata and short login labels/hints needed by the generic `SubscriptionLoginFlow`; do not add a custom dashboard or quota component.

Add an integration test that constructs the factory against a mock server, executes a streaming call with `llm.WithAgentSessionID`, and proves the existing Anthropic parser receives text, thinking/tool events and usage while the mock sees the signed request. Model this on `pkg/llm/anthropic/agent_llm_test.go`.

**Verify**: `CGO_ENABLED=1 go test -tags fts5 ./plugins/subscriptions/zcode ./pkg/llm/anthropic -count=1` → all pass, including the signed factory/SSE integration.

### Step 6: Regenerate bridges and run phase gates

Use before/after snapshots, not a comparison against HEAD (the first generation is expected to add zcode and therefore differ from HEAD):

```bash
scripts/gen-subscription-plugins.sh
cp cmd/forebrain/plugins_local_gen.go "$TMPDIR/plugins_local_gen.492.go"
cp frontend/src/plugins/local_subscriptions.gen.ts "$TMPDIR/local_subscriptions.492.ts"
scripts/gen-subscription-plugins.sh
cmp -s cmd/forebrain/plugins_local_gen.go "$TMPDIR/plugins_local_gen.492.go"
cmp -s frontend/src/plugins/local_subscriptions.gen.ts "$TMPDIR/local_subscriptions.492.ts"
```

Both `cmp` calls must exit 0. Confirm the generated files add zcode after the existing plugins without reordering them. Then run every gate in “Commands you will need”, including the frontend install/typecheck and the real-telemetry payload test. Mark new files with intent-to-add before the final `git diff --check` so untracked files cannot evade the check.

**Verify**: `CGO_ENABLED=1 go build -tags fts5 -o "$TMPDIR/forebrain-492" ./cmd/forebrain && git add -N -- plugins/subscriptions/zcode && git diff --check` → exit 0.

## Test plan

- **Crypto**: credential forms, HKDF/HMAC/AES/Ed25519 golden vectors, PoW, malformed key material, redaction.
- **Protocol**: all headers/body members, PAT and signature retry independence, SDK outer retries, fail-open/fail-closed paths, foreign-origin zero-request protection, same-origin replay, malformed/oversized data.
- **Telemetry**: real `telemetry.WrapLLMHTTPTransport` payload inspection proves no PAT/signature/privateCipher/credential header is written.
- **Streaming**: signed factory request through the existing Anthropic text/thinking/tool/usage/error parsers.
- **Concurrency/resources**: handshake single-flight, generation disposal, PAT single-flight inherited from 491, body closure, timers and cancellation.
- **Registration**: provider is login-backed, existing plugin order is stable, provisioning creates keyless zcode rows, logout is local only.
- **Platforms**: host behavior plus Windows/Linux compile checks; no silent platform downgrade.

## Done criteria

- [ ] `zcode` appears through the generated registry bridges and provisions keyless model rows; the new Offer fields exist in this phase, with no dependency on plan-493 type edits.
- [ ] A real constructed LLM uses ZCode's V4 handshake, nested-Base64 private-key decryption, Ed25519 signature and 8-bit PoW on its first request; no initial bare-request shortcut exists.
- [ ] Official identity headers, body mapping, signature retry, PAT retry, SDK retry/trace semantics and foreign-origin protections match the evidence; real telemetry payload inspection contains none of those secrets.
- [ ] The existing Anthropic streaming/tool/usage stack works in the factory integration test.
- [ ] All commands in “Commands you will need” pass; generated bridges are idempotent.
- [ ] Only in-scope files changed relative to dispatch-time `$BASE`, apart from expected plan-491 files and the index row.
- [ ] Diff and logs contain no real credentials, private keys or signature values.

## STOP conditions

- Plan 491 is missing or its tests fail.
- A bare request is being proposed as a replacement for V4 signing, or a second signing implementation is needed in `pkg/run`.
- The server requires a different handshake field, signature preimage, PoW rule or body mapping.
- The implementation would send credentials/signature material to a different origin or log them.
- A platform cannot provide the required OS-release semantics without a降级 branch.
- A gate fails twice, fails in another agent's files, or requires out-of-scope edits.

## Maintenance notes

- Keep `4.2.0`, user agent, fallback model data and golden vectors under one version-review checklist.
- Reviewers must inspect retry order and prove signature rejection cannot trigger a business-login loop, while PAT refresh always produces a newly signed replay.
- The real-account signed request and three-surface UI acceptance are plan 493's required gate; do not mark that phase complete from mock evidence alone.

## Implementation Status

**Verdict**: APPROVE (first round, no revision needed).

**Worktree**: `.worktrees/492-zcode-signed-llm-plugin`, branch `492-zcode-signed-llm-plugin` (kept; the owner delegated the merge to the reviewer).

**Commit**: `7b7363cd` ("feat(zcode): register the ZCode subscription with its signed Anthropic path", DCO signed off) → fast-forwarded into `dev` as `7b7363cd` (the branch was a direct descendant of `9db1a27a`, so `--ff-only` applied and no merge commit was needed).

**Reviewer's own verification** (in the executor worktree before the merge):

- `CGO_ENABLED=1 go test -tags fts5 ./plugins/subscriptions/zcode ./pkg/llm/anthropic -count=1` → both ok
- `CGO_ENABLED=1 go test -tags fts5 ./pkg/config ./pkg/llm ./pkg/subscription -count=1` → all ok
- `CGO_ENABLED=1 go vet -tags fts5 ./plugins/subscriptions/zcode` → exit 0, no output
- `gofmt -l plugins/subscriptions/zcode cmd/forebrain/plugins_local_gen.go` → no output
- `git diff --check 9db1a27a..HEAD` → exit 0; `scripts/check-dco.sh` → 1 commit signed off
- scope: 16 in-scope paths only (11 new plugin files, 2 shared `pkg/subscription` files, 2 generated bridges, plus the plugin's frontend entry); `pkg/run`, `pkg/llm/anthropic` and the other plugins are untouched
- protocol spot-checks I ran myself against the ZCode bundle, not the executor's tests: handshake HMAC message `get_sign_key\napiKeyId\nts\nnonce`; the business signature message `apiKeyId\nms\n4.2.0\nsession\nnonce`; HKDF salts `WD_CLIENT_SIGN_KDF_SALT` / infos `getSignKey_hmac` and `ed25519_priv`; AES-GCM with AAD = apiKeyId and the **double** Base64 layer; the PoW preimage truncated to its first 32 hex characters with an 8-zero-bit target and a `uint64` counter bounded by `MaxUint32`.

**What the phase delivers**: the `zcode` provider registered as login-backed with a generated-bridge entry; the V4 handshake (10 s, manual redirect, bounded body), Ed25519 request signing and 8-bit PoW; the identity/attribution header set; the signed Anthropic transport with the body mapping (`thinking.type=enabled`, `output_config.effort`, caller-sized `max_tokens`) while preserving the existing Anthropic message, thinking, prompt-cache, tool and SSE handling; the three-layer retry (signature → PAT → Anthropic SDK's own `MaxRetries=2`); and the additive `subscription.Offer` fields.

**Security properties I verified in the code and tests**:

- The transport wraps the *authenticated* round-trip with `llm.WrapHTTPTransport`, so telemetry sees only the unauthenticated original; `TestTransportLeavesTheTelemetryPayloadClean` installs the real `telemetry.WrapLLMHTTPTransport` and asserts the written payload files contain neither the PAT, the handshake `sig`, the `privateCipher`, `X-Client-Sig` nor a bearer token.
- A foreign-origin request fails **before** the raw transport runs: `TestTransportRefusesAForeignOrigin` asserts the foreign server received **zero** requests, and inherited `Authorization` / `x-api-key` / `X-Client-*` headers are cleared. This is a deliberate tightening over ZCode's `origin_mismatch → unsigned` behavior and is documented as such in the code.
- Only a redacted `zcode.client_signing` event (`signed_sent` / `unsigned_sent` / `bypass_entered`, request id, origin, reason) is emitted; plan 493 requires a real `signed_sent` as acceptance evidence.

**Accepted deviations (all documented by the executor and checked by me)**:

- The transport reads the credential from Forebrain's `0600` credential file only (`DB=nil`): `llm.ProviderLLMRequest` carries no state handle and `pkg/run` is out of scope. Plan 491 always writes that file on sign-in and refresh, and `loadCredentials` prefers the fresher side by `UpdatedAt`, so the file is the live copy. This follows the existing `qkey` precedent.
- The Anthropic client requires a non-empty key, so the factory passes the placeholder `zcode-client`; the transport replaces it with the PAT before the request leaves.
- The Node golden-vector generator lives outside the repository (`$TMPDIR`); the pinned bytes and their derivation live in `signing_test.go`. The plan's scope list has no place for a generator script, and the vectors are pinned rather than regenerated.
- The refusal classifier reads the response envelope only for 401/403; successful and SSE bodies are never buffered.

**Recorded honestly**: `pkg/architecture` reports one failure (`TestWebBuildLoadsNoExternalAsset`) in a fresh worktree because `pkg/gateway/dist` is absent there. The executor captured the identical failure on the untouched baseline before its change, so no new failure was introduced. This is a worktree-artifact of the unbuilt web bundle, not a phase defect.

**Not done / left to plan 493**: `process.CapMaxOutput` persistence, the gateway/TypeScript offer DTOs, the three-surface UI, and the real-account acceptance (one OAuth, one quota comparison, one signed conversation, web + VS Code screens). Until 493 persists the 128000 row override, a fresh ZCode row still resolves through `llm.OutputTokenCap` to 32000 — this phase does not claim otherwise.

**Later correction (plan 493's live acceptance, 2026-12-12)**: this phase's own protocol evidence was source-only, and the live BigModel account contradicted part of what plan 491 handed it — the account answer's field spellings, which broke the sign-in this phase's transport depends on. The fix landed in `9ddba76b` and touched only plan 491's `auth.go` (the spelling compatibility plus the numeric `projectType`), not this phase's signing code. **The signing path itself was confirmed by the live run**: the provider debug log shows four `zcode.client_signing` events, all `signed_sent`, with no `unsigned_sent` and no `bypass_entered` — the V4 handshake, the nested-Base64 private-key decryption, the Ed25519 signature and the 8-bit PoW all worked against the real vendor.
