# Plan 560: Remove every middle-dot connector from TUI copy

- **Generated and delivered by**: qoqo/DeepSeek-Flash@max
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan
> in `plans/README.md` — unless a reviewer dispatched you and told you they
> maintain the index.
>
> **Drift check (run first)**:
> `git diff --stat 4ddfeadd -- pkg/tui/render.go pkg/tui/commands.go pkg/tui/setup.go pkg/tui/run_test.go pkg/tui/setup_test.go pkg/tui/commands_test.go`
> and `git status --porcelain -- <the same paths>`. plans/559 (the /shortcut
> panel) also edits render.go and commands.go, in disjoint regions:
> render.go's `buildUIPanel` ~8630 + a new `buildShortcutPanel` beside
> `buildStatusPanel` ~9000, and commands.go's new `handleShortcut` ~2873
> (far from the /processes text fallback ~2955). When 559 has landed, its
> hunks are expected drift. Any OTHER difference means comparing the
> "Current state" excerpts against the live code before proceeding; a
> content mismatch is a STOP condition. Moved line numbers alone are not.

## Status

- **Priority**: P2
- **Effort**: S
- **Risk**: LOW
- **Depends on**: execute AFTER plans/559 (both touch pkg/tui/render.go and
  pkg/tui/commands.go in disjoint regions; sequential execution avoids
  merge friction)
- **Category**: Bug Fix（文案裁决合规）
- **Planned at**: commit `4ddfeadd` (dev), 2026-12-21

## Why this matters

Owner ruling 2026-11-16 (verbatim: 「我很讨厌文案之间用 · 连接，去掉文案里
的所有的 ·，改成空格」): every `·` connector between pieces of copy on
every surface — TUI panels/cards/hints, web, prototypes — is replaced by
spaces. A full sweep of production `pkg/tui` at planning time found exactly
**six connector strings in three files** (below); everything else that
looks like a dot is a list-bullet glyph or a comment, not a connector, and
stays. This plan brings all six into compliance, updates the tests that
pin the old copy, and adds no-connector guards so they cannot regress.

## Current state

Excerpts read at dev `4ddfeadd`; line numbers are anchors, match by content.

### The six connectors (the complete sweep)

```go
// pkg/tui/render.go:9564 (buildProcessesPanel list rows)
label := fmt.Sprintf("#%d %s  pid %d · %s · %s", info.ID, info.Command, info.PID, processPanelSessionLabel(info), processPanelStarted(info))
// pkg/tui/render.go:9667 (process log page subtitle)
b.subtitle(fmt.Sprintf("%s · %s · %s · %d lines", strings.TrimSpace(view.Command), state, humanBytesLabel(int(view.Bytes)), view.Lines))
// pkg/tui/commands.go:2955 (/processes plain-text report fallback)
fmt.Fprintf(&b, "#%d pid %d %s\n  session %s · started %s\n",
// pkg/tui/setup.go:1156 (account plan-meter usage line)
return strings.Join(parts, " · ")
// pkg/tui/setup.go:1211 (per-model usage line)
return strings.Join(parts, " · ")
// pkg/tui/setup.go:2685 (sign-in offer endpoint + facts)
return endpoint + " · " + facts
```

Sweep classification (the rest stays): `overlays.go:6179` and
`reducer.go:7132` recognize `"· "` as a list BULLET in panelReportLine;
`render.go:3966` returns the bullet glyph; `render.go:53`/`:5314` and
`setup.go:1110` are comments (the setup.go:1110 and setup_test.go:1121
example comments are updated for consistency, the render.go comments stay
as historical notes). `reducer.go`'s `···` fold markers are ellipses, not
connectors.

### The tests that pin the old copy

`pkg/tui/run_test.go` — `TestProcessesPanelListLayout` (9581) folds
whitespace with `strings.Fields` before matching:

```go
// run_test.go:9598-9599
"#1 npm run dev pid 4242 · sess-a",
"#2 go run ./cmd/api pid 4243 · sess-b",
```

`TestProcessesPanelDetailLogAndConfirmedStop` (9641), log-page leg: the
variable is `logPage` (9680), folded inline at the want-list loop (9688):

```go
// run_test.go:9683
"npm run dev · running",
```

`pkg/tui/setup_test.go` — EXACT comparisons (`!=`), so the two-space
replacement must appear verbatim in the wants:

```go
// 1138 (TestAccountPageShowsThePlanMeter, Contains)
"5h 58% · wk ∞"
// 1213 (TestUsageMeterLineShowsTheResets)
"5h 100% 15:04 · wk 0% 2026-12-20"
// 1242 (TestUsageMeterLineOmitsAMissingReset)
"5h 58% · wk 58%"
// 1268 (TestUsageMeterLineKeepsTheUnlimitedFigure)
"5h ∞ · wk ∞"
// 1285 (TestUsageMeterLineShowsOneSharePerModel)
"GLM-5.4 100% · GLM-5.3-Flash 50% · 2026-12-14"
// 1298 (TestUsageMeterLineShowsTheTimeOfTodaysModelReset)
"GLM-5.4 100% · 15:04"
// 1436-1438 (TestOfferFactsCarryTheListingsFacts)
"https://api.z.ai/api/coding/paas/v4/messages · 500k window out 128k low/high/max Images, PDF, Video",
"https://api.z.ai/api/coding/paas/v4/messages · 500k window out 128k low/high/max Images",
"https://api.z.ai/api/coding/paas/v4/messages · 1M window out 128k low/high/max Images, PDF, Video",
```

`pkg/tui/commands_test.go` — the /processes text-fallback test (~6380)
pins `"session sess-a"` via Contains (no dot) — it passes before AND after;
no change needed, only the new guard.

No other test pins the six strings: the remaining `·` test hits are
no-connector guards (chat_surface_test.go:477, reducer_test.go:7121,
setup_test.go:87, render_test.go:1436/1472), bullet-wrap tests
(reducer_test.go:5424/5428) and the glyph-width table (render_test.go:57).

### The guard precedent — `pkg/tui/reducer_test.go:7121`

```go
if strings.Contains(plain, " · ") {
	t.Fatalf("row %q draws a separator", plain)
}
```

## Commands you will need

```bash
export CGO_ENABLED=1
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export GOCACHE="$PWD/.gocache"
```

| Purpose | Command | Expected on success |
|---|---|---|
| Build | `go build -tags fts5 ./...` | exit 0 |
| Focused tests | the fenced command below (RE2 alternation, bare pipe) | all `--- PASS`, exit 0 |
| Package suite | `FOREBRAIN_HOME="$(mktemp -d)" go test -tags fts5 ./pkg/tui -count=1 -timeout 30m` | `ok`, exit 0 |
| Vet | `go vet -tags fts5 ./pkg/tui` | exit 0 |
| Format | `gofmt -l pkg/tui` | prints nothing |

The focused gate (kept out of the table: a markdown cell forces `\|`, and
Go's `-run` is RE2 where `\|` is a LITERAL pipe — the gate would run zero
tests and exit 0, a false green):

```bash
FOREBRAIN_HOME="$(mktemp -d)" go test -tags fts5 ./pkg/tui \
  -run 'TestProcessesPanel|TestHandleProcessesPanelAndTextFallback|TestUsageMeter|TestAccountPage|TestOfferFacts' \
  -count=1 -v
```

## Scope

**In scope**:

- `pkg/tui/render.go` — ONLY the two format strings at ~9564 and ~9667.
- `pkg/tui/commands.go` — ONLY the format string at ~2955.
- `pkg/tui/setup.go` — ONLY the three joins/concats at ~1156, ~1211, ~2685
  (+ the ~1110 example comment).
- `pkg/tui/run_test.go` — the three pinned wants + no-connector guards in
  the same two tests.
- `pkg/tui/setup_test.go` — the nine pinned wants + the ~1121 example
  comment + a no-connector guard in one usage-meter test.
- `pkg/tui/commands_test.go` — a no-connector guard in the text-fallback
  test only.

**Out of scope**:

- Any other render.go region (plans/559 owns buildUIPanel/buildShortcutPanel).
- Bullet glyphs (render.go:3966, overlays.go:6179, reducer.go:7132) and
  `···` fold markers — markers, not connectors.
- render.go:53/:5314 historical comments.
- Any other surface (web/VS Code already compliant per the sweep).

## Git workflow

- Worktree `.worktrees/exec-560-tui-middle-dot-connectors`, branch
  `exec-560-tui-middle-dot-connectors`, from HEAD (after 559 landed). Never
  push or merge into the user's branch.
- Fresh-worktree wiring: copy gitignored `pkg/gateway/dist` from the main
  checkout and symlink `third_party/*` if missing (environment, not diff).
- One commit, DCO signoff (`git commit -s`), e.g.
  `fix(tui): drop middle-dot connectors from panel, usage and offer copy`.

## Steps

### Step 1: Red guards

Add no-connector guards (the precedent above) at four places:

1. `TestProcessesPanelListLayout`, after the existing want-list loop — the
   variables `folded` and `joined` exist there:

```go
if strings.Contains(folded, "·") {
	t.Fatalf("processes list draws a middle-dot connector:\n%s", joined)
}
```

2. `TestProcessesPanelDetailLogAndConfirmedStop`, after the log want-list
   loop — the variable there is `logPage` (NOT folded/joined; those live in
   the other test), fold inline:

```go
if strings.Contains(strings.Join(strings.Fields(logPage), " "), "·") {
	t.Fatalf("process log page draws a middle-dot connector:\n%s", logPage)
}
```

3. The /processes text-fallback test in commands_test.go (~6380), inside
   the block loop where `block.frame.Content` is checked:

```go
if strings.Contains(block.frame.Content, "·") {
	t.Fatalf("processes fallback draws a middle-dot connector:\n%s", block.frame.Content)
}
```

4. `TestUsageMeterLineOmitsAMissingReset` (setup_test.go:1242), after its
   exact comparison:

```go
if strings.Contains(line, "·") {
	t.Fatalf("usage meter line draws a middle-dot connector: %q", line)
}
```

**Verify**: the focused fenced command → FAIL on the new guards (the old copy still draws `·`), compiling cleanly. A compile error here is a defect in the guard placement, not the expected red — fix the placement (the variables must be the ones in scope).

### Step 2: The copy fix

Replace `" · "` with `"  "` (two spaces — keeps fact groups separated; the
rule says spaces) in all six strings:

```go
// render.go:9564
label := fmt.Sprintf("#%d %s  pid %d  %s  %s", ...)
// render.go:9667
b.subtitle(fmt.Sprintf("%s  %s  %s  %d lines", ...))
// commands.go:2955
fmt.Fprintf(&b, "#%d pid %d %s\n  session %s  started %s\n", ...)
// setup.go:1156 and :1211
return strings.Join(parts, "  ")
// setup.go:2685
return endpoint + "  " + facts
```

Update the pinned wants:

- run_test.go (Fields folds the double spaces, so single spaces here):
  `"#1 npm run dev pid 4242 sess-a"`, `"#2 go run ./cmd/api pid 4243 sess-b"`,
  `"npm run dev running"`.
- setup_test.go (EXACT comparisons — two spaces verbatim):
  `"5h 58%  wk ∞"`, `"5h 100% 15:04  wk 0% 2026-12-20"`, `"5h 58%  wk 58%"`,
  `"5h ∞  wk ∞"`, `"GLM-5.4 100%  GLM-5.3-Flash 50%  2026-12-14"`,
  `"GLM-5.4 100%  15:04"`, and the three endpoint lines with
  `messages  500k` / `messages  1M`.
- Comments: setup.go:1110 and setup_test.go:1121 examples
  `"5h 58% · wk ∞"` → `"5h 58%  wk ∞"` (and `"5h 58% · wk 12%"` likewise).

**Verify**: the focused fenced command → all `--- PASS`, exit 0.

### Step 3: Full gates

1. `FOREBRAIN_HOME="$(mktemp -d)" go test -tags fts5 ./pkg/tui -count=1 -timeout 30m` → `ok`.
2. `go vet -tags fts5 ./pkg/tui` → exit 0; `gofmt -l pkg/tui` → empty.
3. Connector sweep: `grep -rn "·" pkg/tui/*.go | grep -v _test | grep -v "···"`
   → remaining hits are ONLY the bullet-glyph lines (render.go:3966,
   overlays.go:6179, reducer.go:7132) and comments (render.go:53, :5314).
   No format string or Join carries a connector.

**Verify**: all three green.

## Test plan

No new test files. The four guards are the regression: any future
connector in the process list, log subtitle, text fallback or usage meter
turns them red. The nine setup pins and three run pins move to the
space-separated form. The offer-facts test (1436-1438) moves with the
setup.go:2685 fix.

## Done criteria

- [ ] `go build -tags fts5 ./...` exit 0.
- [ ] Focused tests pass WITH the four new guards present.
- [ ] `pkg/tui` suite `ok` (30m timeout); vet 0; gofmt empty.
- [ ] The Step 3 sweep shows no connector in any format string/Join —
      remaining `·` hits are the bullet glyphs and the two render.go
      comments only.
- [ ] Only the six in-scope files modified.
- [ ] `plans/README.md` status row updated.

## STOP conditions

- The drift check finds in-scope content beyond 559's disclosed render.go
  hunks that contradicts the excerpts.
- A connector appears OUTSIDE the six listed strings (the sweep contract
  moved — report; do not silently widen scope).
- A guard does not compile because the named variable is not in scope at
  the insertion point (place it against the real variable; the log leg uses
  `logPage`, the list leg uses `folded`/`joined`).
- The focused verification fails twice after a reasonable fix attempt.
- The fix appears to require touching an out-of-scope file.

## Maintenance notes

- The no-connector guards now cover the deliverables rows, the process
  list, the log subtitle, the text fallback and the usage meter; a new TUI
  surface with facts should carry the same guard (owner 2026-11-16 rule).
- Bullet glyphs (`· ` as a list marker) and `···` fold markers are
  explicitly allowed; do not "fix" them.
- Two spaces is the chosen replacement (fact groups stay separated); the
  setup exact-comparison tests encode it verbatim.

## Review notes

- **2026-12-21 计划阶段**：owner 裁决「相邻 · 违规另立小计划一并修」→
  立项。初稿仅 render.go 两处；批量冷读 F4 活体证伪「仅两处」→ 扩围至
  全部 6 处连接符 3 文件（render.go ×2、commands.go ×1、setup.go ×3），
  更名 560-tui-middle-dot-connectors.md。F3（日志腿守卫变量）/F5（grep
  判据）同轮折入。
- **收敛门**：同评审批量闭环 F1–F5 全 CLOSED（560 部分：六字符串与全部
  钉值逐字核实、四守卫变量作用域活体编译红→绿、setup 精确两空格钉值
  通过）；全新 verification 终 gate **PASS**（一次性 worktree：四守卫恰
  4 红→六修+钉值后焦点门 29 PASS、全量 pkg/tui ok、sweep 余命中恰为
  bullet glyph×3＋注释×2、worktree 已删）。焦点门补
  TestHandleProcessesPanelAndTextFallback（guard-3 所在测试）。
  与 559 共享 render.go/commands.go 不相交区域，执行序 559→560。

## Implementation Status

**DONE（2026-12-21 execute＋tech lead 评审 APPROVE，0 修订轮）**

- **Worktree／分支**：`.worktrees/exec-560-tui-middle-dot-connectors`／同名分支（合并后已删除）；基线 HEAD `93b64087`（含 559；drift check 对 `4ddfeadd` 仅见 559 的 render.go +25 / commands.go +15 两个不相交 hunk）。
- **Commit**：`e6fdd9d1` `fix(tui): drop middle-dot connectors from panel, usage and offer copy`（`-s`，6 文件 +32/−20，全 in-scope）；已 `git merge --ff-only` 合入 dev（`93b64087..e6fdd9d1`），未 push。
- **tech lead 亲跑（worktree 内）**：`go build -tags fts5 ./...` exit 0；焦点门 `TestProcessesPanel|TestHandleProcessesPanelAndTextFallback|TestUsageMeter|TestAccountPage|TestOfferFacts` 29 测试全 `--- PASS`；`pkg/tui` 整包 `ok`（231.2s）；`go vet -tags fts5 ./pkg/tui` 0、`gofmt -l pkg/tui` 空；connector sweep 余命中恰为 `overlays.go:6179`、`reducer.go:7132`、`render.go:3966`（bullet glyph/表）与 `render.go:53`/`:5314` 注释；四守卫已就位（进程列表 `folded`、日志腿内联折叠 `logPage`、文本回落 `block.frame.Content`、用量行 `line`）；diff 全文审阅——恰好六处 `" · "`→`"  "`、九处 setup 精确钉值、三处 run 折叠钉值、两处示例注释、四守卫；`git status --porcelain` 干净。
- **偏差**：无。executor 的 Step 1 红证据：四守卫逐一 FAIL（`run_test.go:9606`、`:9696`、`setup_test.go:1246`、`commands_test.go:6393`）。
- **合并后主树门禁（dev `e6fdd9d1`）**：`go clean -cache` 后 `pkg/tui`/`pkg/turn`/`pkg/architecture` 三包 `ok`、`go build -tags fts5 ./...` exit 0。