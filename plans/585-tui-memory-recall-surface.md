# Plan 585: TUI footer 只读 memories 入口与 Memory recall 浮层

- **Generated and delivered by**: zcode-start-plan-global/GLM-5.4@max
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving on. If
> anything in "STOP conditions" occurs, stop and report — do not improvise.
>
> **Drift check (run first)**:
> `git diff --stat d084d910 -- pkg/tui pkg/memory` and
> `git status --porcelain -- pkg/tui pkg/memory`; content mismatch with
> "Current state" → STOP. (`d084d910` is the dev tip containing 584's landing;
> `pkg/memory` changed there for 584 — re-verify the Current state excerpts
> against it. `pkg/run` is not in this plan's paths.)

## Status

- **Priority**: P1
- **Effort**: M
- **Risk**: MED
- **Depends on**: `plans/584-memory-recall-collector.md` (and `583` through it);
  `plans/587-tui-memories-management-panel.md` (587 lands first and rewrites
  `/memories`: the old `memorySettingsPanel` and the `MemorySettings*` selector
  API are gone; this plan's Current state describes the tree after 587)
- **Category**: feature / ux
- **Planned at**: commit `d084d910`（dev，2026-12-27；583/587/588/598/584 已落地）

## Why this matters

The confirmed TUI prototype `plans/581-memory-recall-tui-prototype.html` defines
a read-only entry in the terminal footer (`memories M/N`) and a read-only
overlay styled exactly like the existing TUI slash panels. Users need to see
what entered the current session and what the model actually cited, with exact
source highlighting and no management actions in this surface. Owner rulings
for this surface:

- TUI footer `memories` is read-only; management only via `/memories`.
- Styling follows the existing TUI slash panel: dark `#131613` surface, blue
  `#87AFD7` accent, 21px line grid, `>` cursor, faint lowercase hints, two-space
  indentation; not the old amber/serif design.
- No `This session` subtitle; no `Manage in /memories` text; no duplicated
  Back/Go back action rows; no `partial`/truncated display; no `Read only` copy;
  no Recalled/Cited tabs or numbering; no middle-dot separators.
- `truncated` entries still count normally; cited details show honest
  snapshot/source line windows and multiple-citation switching.
- Footer hint style must match existing slash panels (`↑/↓ to navigate enter to
  open esc to close`; detail `←/→ citation esc to go back` / `esc to go back`).

## Current state

- Footer construction and click geometry live in `pkg/tui/reducer.go`:
  `composerFooterLine` (`:4660`), `composerFooterSidesLocked` (`:4718`),
  `footerPeerToken` (`:4685`), `peerScreenSpan` (`:4414`), the rendered
  `vpPeerSpan` (`:6029`, `:8129`) and `viewportClick` (`:8251`) resolve a click
  on the peer cell; the left footer half today is lead/model/effort/⇄peer
  joined by `joinFooterSegments` (`:4735`) — there is no "directory" segment in
  the footer. `pkg/tui/render.go` holds the `ComposerFooter` type (`:741`),
  `SetComposerFooter` (`:4560`), `SetPeerCount` (`:4629`) and the panel
  helpers. `pkg/tui/run.go:3013` (`openPeerTreePanel`) consumes the peer click.
- Session capability seam (the pattern plan 587 used for `/memories`): an
  interface + selector type in `pkg/tui/channels.go` (`MemoryLibrary` `:745`,
  `MemoryLibrarySelector` `:754`), the `ChatSession` implementation in
  `pkg/tui/chat_slash.go` (`:1440` onward), the wiring in
  `pkg/tui/commands.go:2485` and `pkg/tui/memory_panel.go:94`. `pkg/tui`
  already imports `pkg/memory` and `pkg/run`.
- Slash panel rendering helpers live in `pkg/tui/render.go` (`panelBuilder`,
  `slashPanel`, `panelTitleStyle`, `panelAccentStyle`, `panelHintStyle`,
  `panelCursor`) and overlays/selectors in `pkg/tui/overlays.go`.
- `/memories` is the library management panel plan 587 builds
  (`pkg/tui/memory_panel.go`; 587 deletes the old `memorySettingsPanel` from
  `pkg/tui/overlays.go` and the `MemorySettings*` selector API). Do not reuse
  that management panel or its tail-actions mechanics for this read-only
  overlay — separate entry, separate title, no management rows.
- Session/message/footer state and refresh hooks live in `pkg/tui/run.go`,
  `pkg/tui/chat_session.go`, `pkg/tui/reducer.go`, and the runner session
  interfaces; plan 584 exposes the shared Go collector.

## Commands you will need

| Purpose | Command | Expected on success |
|---|---|---|
| gofmt | `gofmt -l cmd pkg third_party plugins` | 无输出 |
| vet | `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui ./pkg/run` | exit 0 |
| Focused tests | the `-run` command in the code block below the table (a table cell cannot hold an unescaped pipe) | ok, and the new tests actually run (never `no tests to run`) |
| Full affected packages | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui ./pkg/run -count=1` | ok |
| Architecture | `CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1` | ok |

```
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui ./pkg/run -run 'MemoryRecall|Footer|SlashPanel' -count=1 -v
```

（`-run` 是 RE2：交替写未转义的 `|`，写成 `\|` 是字面竖线，一个测试都不跑却报 ok。新测试统一以 `TestMemoryRecall*` 命名。）

## Scope

**In scope**:
- `pkg/tui/render.go`, `pkg/tui/reducer.go`, `pkg/tui/run.go`,
  `pkg/tui/chat_session.go`, `pkg/tui/overlays.go`, related tests
  (`pkg/tui/*_test.go`)
- The session capability seam plan 587 used: `pkg/tui/channels.go` (interface
  + selector type), `pkg/tui/chat_slash.go` (`ChatSession` implementation that
  calls the collector), `pkg/tui/commands.go` (wiring) — and their tests
  (`chat_slash_test.go`, `run_test.go`,
  `chat_surface_test.go` fakes that implement the new interface)
- Read-only overlay model/state and click/keyboard handler in a new focused
  file `pkg/tui/memory_recall_panel.go` + `memory_recall_panel_test.go`

**Out of scope**:
- Collector/API and citation tool internals (plans 583/584).
- `/memories` management panel (plan 587).
- Web/VS Code (plans 586/588).
- Any memory editing, deleting, toggling or reset action inside the recall
  overlay.

## Steps

### Step 1: Add footer segment and click target

- Extend the footer state with memory recall counts through the session
  capability seam plan 587 used: a `MemoryRecallSource` interface +
  `MemoryRecallSelector` type in `pkg/tui/channels.go` (next to
  `MemoryLibrary`), implemented by `ChatSession` in `pkg/tui/chat_slash.go` by
  calling 584's collector `memory.NewRecallCollector(store, roots).Collect(ctx, sessionID)`
  directly (no HTTP; `pkg/tui` already imports `pkg/memory`), and wired in
  `pkg/tui/commands.go`. Refresh on session load, run completion, and when
  opening the overlay; do not create a new websocket event type. The response
  type is `memory.MemoryRecall` (584 Step 1) — read `Counts.Recalled`,
  `Counts.Cited`, `Counts.CitedPercent`, `Recalled`, `Cited`.
- Render `memories M/N` in the existing footer layout only when `N > 0`: insert
  it **after the effort segment and before the ⇄ peer segment** (the prototype's
  position; there is no "directory" footer segment). Narrow widths may omit
  the count/segment per existing footer truncation rules.
- Reuse the peer-count click-cell pattern in `pkg/tui/reducer.go`
  (`footerPeerToken` → `peerScreenSpan` → `vpPeerSpan` → `viewportClick`) with a
  second span so clicking the segment opens the overlay (`run.go` handles the
  peer click at `:3013`; add the memories case beside it). Do not bind Enter in
  the composer (composer Enter sends a message); click is the entry point.

**Verify**: the Commands-table focused command → `TestMemoryRecallFooter*` tests run and pass: N=0 hidden, N>0 display with `M/N`, click region opens the overlay, existing footer tests (`TestComposerFooter*`) unchanged.

### Step 2: Build the read-only overlay with panel builder conventions

Add a `memoryRecallPanel` overlay (new file `pkg/tui/memory_recall_panel.go`;
the response type is `memory.MemoryRecall` — do not shadow the name) using
`panelBuilder`/`slashPanel` conventions:

- Header: `Memory recall` only (no `This session` subtitle).
- Summary line: `M cited / N recalled`, `P% cited`, thin ratio bar; compact
  indentation aligned with other panel rows; no formula, session token total or
  subagent count string.
- Body groups: `Brought in automatically` and `Looked up by the model`; rows
  show scope, short path, auto-entry kind (`summary`/`note`), and `cited` mark
  when applicable; no per-row `auto`/`looked up`, no `partial`/truncated label;
  no `memories_list` entries.
- Empty state: when N=0 the footer entry is hidden and the overlay is not
  reachable; when M=0 with N>0 show the normal recalled list and header
  `0 cited / N recalled`, `0% cited` without treating 0% as a conclusion, and
  do not render a list-level `The model cited no memory.` banner (the confirmed
  prototype shows uncited detail copy `Not cited. It may be unused — or simply
  not reported.`). The prototype's empty-list lines (`The model cited no
  memory.` / `It may be unused — or simply not reported.`) belong only to the
  unreachable N=0 render branch and must not add a user-facing empty state.
- Footer hint: list `↑/↓ to navigate enter to open esc to close`; detail
  `←/→ citation esc to go back` when multiple citations, otherwise
  `esc to go back`. Lowercase, single-spaced, faint hint style; no action rows
  and no management link.

**Verify**: the Commands-table focused command → `TestMemoryRecallPanel*` tests (list/detail/empty layouts, hints verbatim) run and pass; follow the panelBuilder layout/hint test patterns in `pkg/tui/memory_panel_test.go` (`TestSlashPanelLayoutUnchangedWithoutTail` `:147`, `TestSlashPanelTailIsFixedAndHittable` `:171`, `TestMemoriesPanelHintsMatchPrototype` `:478`) — `overlays_test.go`/`config_panel_test.go` contain no panelBuilder output assertions.

### Step 3: Implement detail and interactions

- List navigation: ↑/↓ move cursor, Enter opens selected entry, Esc closes;
  mouse hover/click opens row (reuse panel hit regions/click mapping).
- Detail: show path, scope, source (`brought in`/`looked up`), single-entry
  tokens (e.g. `742 tokens`; no session aggregate), first-seen time and agent;
  for cited entries show `Source` line window with absolute line numbers and
  exact range highlight in blue accent (`#87AFD7` on dark surface), then all
  citation records (time, agent/session, range, note). Multiple citations switch
  with ←/→ or click, updating the highlight; no citations show `Snapshot` /
  `Result` excerpt and `Not cited. It may be unused — or simply not reported.`
- Missing position/snapshot: show `Location not recorded. No highlight
  available.`; never invent range/highlight.
- Replay/resume: persist/open overlay state only as transient UI state; replay
  must show the same read-only overlay content from collector data.

**Verify**: focused tests cover keyboard/mouse navigation, detail switching,
unavailable range fallback, Esc layering, and no management actions.

## Test plan

- `pkg/tui` reducer/render tests for footer entry, overlay list/detail, stats,
  cursor/hints, truncation, replay.
- Data fixture tests using collector stub/real temp memory root; cover
  `truncated:true` entry still counted and shown with no `partial`.
- Use existing slash panel golden tests as layout pattern; add Chinese/English
  copy where localized (match existing TUI copy conventions; no new middle-dot).

## Done criteria

- [ ] Footer shows `memories M/N` only when N>0 and click opens read-only
      overlay; no composer Enter conflict introduced.
- [ ] Overlay matches confirmed TUI prototype layout/palette/copy: no
      `This session`, no `Manage in /memories`, no Back/Go back action rows, no
      `partial`/truncated marker, no tabs/sequence numbers, no middle dots.
- [ ] List/detail/empty states, precise source highlight, multiple citations
      and honest unavailable fallback covered by tests.
- [ ] `gofmt` empty, vet exit 0, focused/full TUI+run tests and architecture
      tests pass; no files outside Scope modified.

## STOP conditions

- Collector API cannot be called from `pkg/tui` without a forbidden import cycle
  (`pkg/tui` must not import `pkg/gateway`; use the lower-layer collector seam).
- Existing footer click region logic cannot click-add a segment without
  breaking peer count geometry; report the exact geometry conflict.
- Existing slash panel builder cannot render fixed action/data regions without
  changing slash panel semantics for other commands; report and stop.
- Implementing the seam requires editing a file outside Scope (list it), or
  `pkg/tui` would need a new `pkg/...` import (fan-out 20 is at its ceiling);
  report and stop.
- The same verification fails twice after a corrective attempt; stop and report
  the two outputs rather than trying a third.

## Maintenance notes

- Keep the overlay read-only; future management actions belong only in
  `plans/587-tui-memories-management-panel.md`.
- If footer layout/truncation changes, update the click geometry tests and the
  `memories` segment width calculation together.

## 评审记录（execute 前独立冷读门禁，2026-12-27；文件头 Review rounds 由写入钩子维护，以本节为准）

- 第 1 轮（zhipuai/glm-5.3-flash 冷读，基线 `d084d910`）：REVISE，P585-01 BLOCKER（`-run '…\|…'` 零测试假绿）；P585-02/03 MAJOR（页脚符号归属写反、`vspPeerSpan` 不存在；Scope 缺 587 用过的会话接缝文件与模板 STOP）；P585-04…08 MINOR（行内命令缺环境、测试范本指错文件、页脚不存在的 directory 段、drift 路径、面板类型命名）。全部修订。
- 第 2 轮：P585-01…08 全部 CLOSED；新增 P585-09 MINOR（清单列了不存在的 `channels_test.go`）→ 已删。跨计划引用（`Counts.*`、`memory.NewRecallCollector(store, roots).Collect(ctx, sessionID)`、snapshot/CitationRecord 字段）与 584 逐字吻合 → **APPROVE**。派发前置：584 落地后以含 584 的 dev 尖为 `<BASELINE>`。

## Implementation Status（2026-12-27，execute）

- 执行器 `deepseek/DeepSeek-Flash@max`（owner 在 zhipuai 连续限流后指定；首次 glm 派发在限流前未产生任何改动），worktree `.worktrees/exec-585-tui-recall`，提交 `6c665021`（rebase 后 `3507e54f`），基线 `d084d910`；8 文件 +1646/−43（新 `pkg/tui/recall_panel.go` + 测试；`channels.go`、`chat_slash.go`、`reducer.go`、`render.go`、`run.go`、`run_test.go`）。
- 评审 **APPROVE**（tech lead 在 worktree 亲跑）：gofmt 空；vet 0；聚焦 `MemoryRecall|Footer|SlashPanel` 54 PASS / 0 FAIL（含 13 个 `TestMemoryRecall*`）；全量 tui 237.8s / run 75.5s / architecture ok；禁用串零命中；footer 位置断言为 model < memories < ⇄；N=0 隐藏；面板各态不含 Manage/Delete/Reset/Edit/Toggle/Clear/Back/Go back；`ChatSession` 经真实 store + 工作区读收集器。
- 已接受偏差：① 新文件名 `recall_panel.go`/`recall_panel_test.go`（计划建议的 `memory_recall_panel_test.go` 触发架构棘轮"≤2 下划线"）；② 未建 `MemoryRecallSelector`/`commands.go` 接线——入口是 `run.go` 的点击用例（与 peers/anchors 同为 run-loop `uiPanel`，无 slash 命令、无 rawSelector 模态），`ChatSession` 实现会话接缝供页脚与浮层读取；③ 页脚条目未做 hover 高亮（`controlHoverTarget` 在 Scope 外的 `plan_drawer.go`），点击可用；④ 收集器在会话加载、回合两端、打开浮层时同步读 sqlite（与网关每次请求同一调用，不在逐键路径）。
- 已 rebase 到 dev（586 之后）并 ff-only 落 dev（`3507e54f`）；worktree 与分支已删，未 push。环境备注：评审期间数据卷再次 100%（linker errno=28），按规程 `go clean -cache` 释放 11G 后重跑。
