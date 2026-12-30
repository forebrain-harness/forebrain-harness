# Plan 646: Make the OAuth callback handler answer duplicate requests instead of blocking forever

- **Generated and delivered by**: qoqo/Kimi-K3.2-Flash@max
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. The advisor maintains the `plans/README.md` index
> row for this plan; do not edit the index unless told to.
>
> **Drift check (run first)**: `git diff --stat 8f398631 -- pkg/mcp/oauth_listener.go pkg/mcp/oauth_listener_test.go`
> and `git status --porcelain -- pkg/mcp/oauth_listener.go pkg/mcp/oauth_listener_test.go`.
> On a content mismatch with the "Current state" excerpts, STOP. Moved line
> numbers alone are not a mismatch.

## Status

- **Priority**: P1
- **Effort**: S
- **Risk**: LOW
- **Depends on**: none
- **Category**: bug
- **Planned at**: commit `8f398631`, 2026-12-29

## Why this matters

`ListenForOAuthCode` starts a local HTTP server for the provider's redirect and
waits for the first result on a capacity-1 channel. The handler sends on that
channel unconditionally on every request — success and both error paths. Once
the buffer is full and no receiver remains, any further hit on the callback path
parks its handler goroutine forever on the full channel, holding its connection
open. Concretely: while `onReady` is still running (the main goroutine has not
reached the `select` yet), a first callback fills the buffer and a second
callback blocks; likewise a third request after the first result was consumed,
or a second after `ctx` cancellation. `srv.Shutdown` (1s timeout) cannot release
a goroutine blocked on a channel send. One leaked goroutine and held connection
per duplicate/late callback for the life of the process. Making the send
non-blocking lets every duplicate answer its HTTP request and return; the first
result still wins.

## Current state

Files (roles):

- `pkg/mcp/oauth_listener.go` — `ListenForOAuthCode` starts the callback server
  and waits for the authorization code.
- `pkg/mcp/oauth_listener_test.go` — existing tests drive the callback via the
  `onReady` URL (the pattern to model; note they fire the request in a detached
  `go func()` — the new test must NOT do that, see Step 1).

Excerpt as it exists today, `pkg/mcp/oauth_listener.go:40-81`:
```go
ch := make(chan result, 1)
mux := http.NewServeMux()
mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
	code := strings.TrimSpace(r.URL.Query().Get("code"))
	state := r.URL.Query().Get("state")
	switch {
	case code == "":
		http.Error(w, "authorization code not found", http.StatusBadRequest)
		ch <- result{err: fmt.Errorf("authorization code not found")}
	case state != expectedState:
		http.Error(w, "invalid state", http.StatusBadRequest)
		ch <- result{err: fmt.Errorf("invalid state")}
	default:
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("authorization received"))
		ch <- result{code: code}
	}
})
...
select {
case <-ctx.Done():
	return "", ctx.Err()
case res := <-ch:
	return res.code, res.err
}
```

The three `ch <- result{…}` sends (lines 48, 51, 55) are unconditional. `onReady`
is called at line 74, BEFORE the `select` at 76–81, which returns after the first
result and leaves no receiver.

Conventions: plain Go stdlib. Go `-run` uses RE2 — alternation is `|` inside
`^(...)`, never `\|` (a backslash-pipe matches a literal pipe and selects nothing).

## Commands you will need

Run every `go` command in the worktree shell AFTER the bootstrap (see Git
workflow) and with `PKG_CONFIG_PATH` exported.

| Purpose | Command | Expected on success |
|---------|---------|---------------------|
| Env | `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"` | exit 0 |
| Whole package | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/mcp -count=1` | ok |
| Vet | `CGO_ENABLED=1 go vet -tags fts5 ./pkg/mcp` | exit 0 |
| Format | `gofmt -l pkg/mcp/oauth_listener.go pkg/mcp/oauth_listener_test.go` | prints nothing |

Focused test command (kept out of the table because it contains `|`):
`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/mcp -run '^(TestListenForOAuthCode|TestOAuthCallbackDuplicateDoesNotBlock)' -count=1 -v`
→ 3 top-level `--- PASS` (the two existing `TestListenForOAuthCode…` plus the new
`TestOAuthCallbackDuplicateDoesNotBlock`), 0 `--- FAIL`, no "no tests to run".

## Scope

**In scope** (the only files you should modify):
- `pkg/mcp/oauth_listener.go`
- `pkg/mcp/oauth_listener_test.go`

**Out of scope** (do NOT touch):
- The first-result-wins semantics — a malformed first request still returns its
  error (existing behavior); changing that is a separate product decision.
- The OAuth token exchange / refresh logic elsewhere in `pkg/mcp`.
- `srv.Shutdown` / listener lifecycle — leave as is.
- The sole caller `pkg/tui/chat_slash.go:1296` (its `onReady` only publishes the
  auth URL) — the fix does not change the call contract.

## Git workflow

- Worktree `.worktrees/646-oauth-callback-nonblocking` under the project's main
  worktree, created from HEAD by the dispatch; never push or merge into the
  user's branch.
- **Bootstrap the worktree first**: `pkg/mcp`'s non-test dependency graph reaches
  `pkg/llm`→`hftok` (cgo libtokenizers) and `pkg/tool`→`pkg/pdf` (pdfium via
  pkg-config). A fresh worktree lacks the gitignored `third_party/*`. From the
  main worktree, symlink `third_party/libtokenizers`, `third_party/pdfium`,
  `third_party/silk` into the worktree (or run the `scripts/fetch-*.sh`), and
  COPY `pkg/gateway/dist` (go:embed `all:dist` does not follow symlinks). Then export `PKG_CONFIG_PATH` as in Commands. Without
  this, every `go test`/`go vet` fails in the cgo step.
- One commit; conventional style (`fix(mcp): answer duplicate oauth callbacks without blocking`),
  `Signed-off-by` (DCO) + `Executed-by:` display model name.

## Steps

### Step 1: Red regression test — a duplicate callback while the buffer is full

In `pkg/mcp/oauth_listener_test.go`, add `TestOAuthCallbackDuplicateDoesNotBlock`.
The reproduction MUST send both requests synchronously inside `onReady` (the
main goroutine is still at line 74, so the first send fills the capacity-1
buffer and the second send has no receiver). Do NOT fire the requests in a
detached `go func()` — that lets the main `select` drain the first result
immediately and the second would succeed even before the fix (a false green).

```go
func TestOAuthCallbackDuplicateDoesNotBlock(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var secondErr error
	code, err := ListenForOAuthCode(ctx, "/cb", "expected-state", func(callbackURL string) {
		resp, getErr := http.Get(callbackURL + "?code=abc123&state=expected-state")
		if getErr != nil {
			t.Errorf("first callback: %v", getErr)
			return
		}
		resp.Body.Close()
		// Buffer is now full and the main goroutine is still in onReady.
		client := &http.Client{Timeout: 2 * time.Second}
		resp2, getErr2 := client.Get(callbackURL + "?code=abc123&state=expected-state")
		secondErr = getErr2
		if resp2 != nil {
			resp2.Body.Close()
		}
	})
	if err != nil {
		t.Fatalf("ListenForOAuthCode: %v", err)
	}
	if code != "abc123" {
		t.Fatalf("code = %q, want abc123", code)
	}
	if secondErr != nil {
		t.Fatalf("duplicate callback blocked: %v", secondErr)
	}
}
```

**Verify**: `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/mcp -run '^TestOAuthCallbackDuplicateDoesNotBlock$' -count=1` → FAIL (`duplicate callback blocked: … context deadline exceeded` after the 2s client timeout), confirming the leak reproduces. (Before the fix the second handler parks until `onReady` returns and the `select` drains the buffer; the test failure is a clean 2s deadline FAIL, not a hung binary.)

### Step 2: Non-blocking send on all three handler paths

In `pkg/mcp/oauth_listener.go`, replace each unconditional `ch <- result{…}`
(lines 48, 51, 55) with a non-blocking send so a duplicate answers its HTTP
request and returns instead of parking:
```go
select {
case ch <- result{err: fmt.Errorf("authorization code not found")}:
default:
}
```
(and the analogous `result{err: …invalid state…}` and `result{code: code}` forms).
The HTTP response (`http.Error` / `w.Write`) stays exactly as it is — only the
channel send becomes non-blocking. The first result still wins: the capacity-1
buffer is empty before the first send, so the first send always lands before the
function returns.

**Verify**: `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/mcp -run '^TestOAuthCallbackDuplicateDoesNotBlock$' -count=1` → PASS.

### Step 3: Whole package + gates

**Verify**:
- `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/mcp -count=1` → ok (the existing `TestListenForOAuthCodeCapturesCodeAndValidatesState` and `TestListenForOAuthCodeRejectsWrongState` still pass)
- `CGO_ENABLED=1 go vet -tags fts5 ./pkg/mcp` → exit 0
- `gofmt -l pkg/mcp/oauth_listener.go pkg/mcp/oauth_listener_test.go` → prints nothing

## Test plan

- New `TestOAuthCallbackDuplicateDoesNotBlock` in `pkg/mcp/oauth_listener_test.go`:
  two synchronous callbacks inside `onReady`; the second completes within the 2s
  client timeout; first code returned. (Synchronous, not detached — see Step 1.)
- Regression: the existing capture-code and wrong-state tests stay green.
- Verification: the focused command (3 PASS) passes; whole `pkg/mcp` green.

## Done criteria

Machine-checkable. ALL must hold:

- [ ] `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/mcp -count=1` exits 0; the new duplicate-callback test exists and passes.
- [ ] The Step 1 test failed before Step 2 and passes after (reproduce-then-fix proven).
- [ ] `grep -cE '^[[:space:]]*ch <- result' pkg/mcp/oauth_listener.go` returns 0 (no standalone unconditional send remains) AND `grep -c 'case ch <- result' pkg/mcp/oauth_listener.go` returns 3 (all three sites converted to non-blocking).
- [ ] `CGO_ENABLED=1 go vet -tags fts5 ./pkg/mcp` exits 0.
- [ ] `gofmt -l pkg/mcp/oauth_listener.go pkg/mcp/oauth_listener_test.go` prints nothing.
- [ ] `git status --porcelain -- pkg/mcp` shows only the two in-scope files (untracked sibling `plans/64x-*.md` from parallel sessions are expected, not a violation).
- [ ] The `plans/README.md` index row for this plan exists and reflects the final status (advisor maintains the index).

## STOP conditions

Stop and report back (do not improvise) if:

- The code at the locations in "Current state" doesn't match the excerpts.
- A step's verification fails twice after a reasonable fix attempt.
- The fix appears to require touching an out-of-scope file.
- You discover the handler already sends non-blocking (assumption false) — report it.
- The Step 1 test passes BEFORE Step 2 (the reproduction did not reproduce) —
  report; do not proceed on a false green. Check that both requests are sent
  synchronously inside `onReady`.

## Maintenance notes

- First-result-wins is preserved: a malformed first request still aborts the
  flow with its error. If product later wants to ignore malformed duplicates and
  keep waiting for the real code, that is a separate change to the `select` at
  lines 76–81, not this fix.
- Reviewer should scrutinize: all three send sites converted (success + both
  error paths), the HTTP responses unchanged, and the first send still lands
  (capacity-1 buffer empty before it).

## Review notes

- Independent cold review (plan reviewer, baseline 8f398631): round 1 REVISE
  (F1 BLOCKER done-criterion grep matched the replacement substring, F2 MAJOR
  RE2 `\|` literal-pipe false-green + test-name mismatch, F3 MAJOR reproduction
  must be synchronous in onReady to fill the buffer, F4 MAJOR worktree cgo
  bootstrap + PKG_CONFIG_PATH, F5 MINOR scoped status / index). All five folded
  into this text; advisor verified the grep simulation and the onReady-before-
  select ordering (oauth_listener.go:74/76).

## Implementation Status

- **Verdict**: APPROVE（执行阶段 0 修订轮；执行器 `qoqo/Kimi-K3.2-Flash`）
- **Executor worktree / branch**: `.worktrees/646-oauth-callback-nonblocking`（已随合入清理）
- **Commits / merge**: 原提交 `d3d70aa6` rebase 到 `dev` `d62121cf` 后为 `f2a6a555`；rebase 前后 `git diff` 经 `cmp` 逐字节一致，`--ff-only` 落 `dev` `f2a6a555`。`check-commit-message.sh` 通过，`plans/` 未在执行器内改动。
- **Advisor verification (own runs)**: worktree 内 `pkg/mcp` 全套 PASS（15.653s）、聚焦 3 个顶层 `--- PASS` 且 0 FAIL、`go vet` exit 0、`gofmt -l` 空、无条件发送 `0` / `case ch <- result` `3`、`git status` 干净且仅 2 个 in-scope 文件；一次性 detached worktree 仅回退 `oauth_listener.go` 保留测试，`TestOAuthCallbackDuplicateDoesNotBlock` 在 2.01s 以 `duplicate callback blocked ... Client.Timeout exceeded` 如期 FAIL（红→绿闭环证实），临时 worktree 已删除。
- **主树 `go clean -cache` 后首轮的相邻 flake 记录（非本计划引入）**：冷编译负载下 `pkg/mcp` 全套里 `TestStdioStartFailureReclaimsTheChildProcess/server_never_answers_the_handshake` 报 `fixture ... never wrote its pid`（23.43s≈3s 启动预算+20s `waitForPid`），`bridge_test.go:84-88` 注释本就描述负载/冷二进制下 3s 截止早于 fixture 启动的情况；`bridge.go`/`bridge_test.go` 自 `8f398631` 零改动且不调用 `ListenForOAuthCode`。随后该测试 `-count=10` 10/10 PASS、`pkg/mcp` 全包第 3 次 PASS（18.546s），其余干净缓存门禁步骤全 PASS。是否加固该测试的冷启动等待属独立后续，不在 646 scope 内。