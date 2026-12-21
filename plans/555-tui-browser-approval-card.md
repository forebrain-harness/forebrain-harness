# Plan 555: TUI 浏览器审批卡——标题回退、主区事实行缺失与记住文案动词（真机走查发现）

- **Generated and delivered by**: qoqo/DeepSeek-Flash@max
- **Review rounds**: 0
- **Last review conclusion**: none

## Status

TODO（P1 / S / LOW；基线 `dev` `a5512d55`，本计划来自 owner 2026-12-21「tui端也必须支持 computer use 和 chrome 插件，必须真机验证」后的真机 TUI 走查）

## Why

plan 547 把浏览器桥接接进了三个表面（`pkg/process` → `pkg/tui/notify.go`、`pkg/gateway/serve_run.go`、`pkg/appserver/appserver.go`），plan 550 交付了扩展并跑了 Go 侧 live 测试。owner 要求 TUI 端同样支持并**真机验证**。2026-12-21 用 run-forebrain driver + 真 Chrome 159（扩展已 Load unpacked）走完 TUI 闭环，功能全部走通（详见「真机走查结果」），但审批卡的**呈现**有三处与 547 的设计不符：

1. 审批卡标题在真实请求上回退成 `Allow this call?`，而不是 `Let the agent do this in your browser?` / `Run this JavaScript in the page?`；
2. `browser_act` 的 `Action:` / `Site:` 事实行只写在 `ctrl+e` 的 Explain 块里，主区退化成把 gate payload 原样逐行打印（`Action` / `Rule content` / `Summary` / `Url`）；
3. 「记住」同意后的确认行是 `You approved forebrain to always fetch example.com`——动词来自 WebFetch（`fetch`），对浏览器动作是错的。

## 真机走查结果（功能面，已复现）

环境：dev `a5512d55` 构建的 TUI（`.forebrain/skills/run-forebrain/driver.sh` + 假 provider 脚本工具调用），真 Chrome 159，扩展 ID `offdaengnilonmdlhojbjjcbnkgigaji`；`~/.forebrain/browser-extension/bin/forebrain-browser-home` 临时指向 driver 的隔离 home（测试后已还原）。

命令（摘要）：

```bash
export FOREBRAIN_RUN_WORK=/private/tmp/fb-tui-chrome FOREBRAIN_RUN_SESSION=fb-tui-chrome FOREBRAIN_RUN_PORT=8791
D=.forebrain/skills/run-forebrain/driver.sh
$D start tool '[{"name":"browser_act","arguments":{"action":"tab_open","url":"https://example.com","title":"shot"}},{"name":"browser","arguments":{"action":"screenshot"}},{"name":"browser_act","arguments":{"action":"done","keep":false}}]'
sqlite3 /private/tmp/fb-tui-chrome/home/state/forebrain.state.sqlite "UPDATE fb_llm_models SET cap_images=1;"
$D submit '打开 example.com 截图并关闭'
```

真机观察到的审批卡：

```
Allow this call?
Action: tab_open
Rule content: domain:example.com
Summary: tab_open https://example.com
Url: https://example.com

> 1. Yes, proceed
  2. Yes, and don't ask again for `example.com`
  3. No
```

选 `2` + Enter 后的确认行：`✔ You approved forebrain to always fetch example.com`。

`browser_evaluate` 的审批卡：

```
Allow this call?
Expression: document.title
Summary: evaluate document.title
Url: https://example.com/

> 1. Yes, proceed
  2. No
```

功能面均 PASS：`browser_act tab_open` 发问并给「不再询问 `example.com`」选项 → 记住后同一站点 `click` **不再发问**；`browser_evaluate` 每次问且只有 accept/cancel；只读 `snapshot`/`read_text`/`tabs` 从不问；`browser` 工具卡显示 `Action:`/`Site:` 事实；截图在有视觉能力的模型下以 `▤ browser-….jpeg 2560×524 44.8 KB click to open` 出现在 TUI；`done` 关组；HOST_CHANGED 重放保护生效。

## Root cause（已逐环核实）

1. **标题回退**：`pkg/tui/overlays.go:1984` `approvalTitle` 用 `tool := strings.ToLower(strings.TrimSpace(approvalToolName(req)))` 查 `builtinApprovalTitles`（`overlays.go:2054`，键是注册名 snake_case：`"browser_act"` …）。`approvalToolName`（`:1970`）优先返回 `req.PermissionToolName`；而 `turn.BuildToolApprovalRequest`（`pkg/turn/approval.go:843`）把 `PermissionToolName` 设为 `safety.BuildToolApprovalSuggestion` 给的**规范 CamelCase 名**——`WebFetch`（`pkg/safety/runtime.go:607`）、`BrowserAct`（`:622`）、`BrowserEvaluate`（`:638`）、`WebSearch`（`:648`）。`strings.ToLower("BrowserAct")` = `"browseract"`，在表里查不到 → 落到 `approvalFallbackTitle`（`"Allow this call?"`）。同类失效的还有 `WebFetch`/`WebSearch`（既有 TUI live 路径同样回退）。
   测试为何没抓到：`pkg/tui/overlays_test.go:6238` 的 `TestEveryBuiltInToolHasAnApprovalTitle` 把 `PermissionToolName` 设成 snake `name`，而不是 `BuildToolApprovalRequest` 真实产生的规范名；`TestApprovalQuestionForBrowserKinds`（`:10032`）同样用 `PermissionToolName: tc.tool`。
2. **主区事实行缺失**：`isApprovalBrowserAct` 分支只写在 `if o.showExplain { … }` 块里（`pkg/tui/overlays.go:939`）；主内容链里 `isApprovalWebFetch` 分支（`:673`）之后直接走 `approvalArgLines` 通用兜底（`:768`），把 gate payload 的 4 个键原样打印。
3. **确认行动词**：`pkg/tui/channels.go:495` 对 domain 规则硬编码 `"You approved forebrain to always fetch " + host`，没有按工具区分。

## Scope

**In scope**（只能改这些）：

- `pkg/tui/overlays.go`：`approvalTitle` 的标题查找（支持规范权限名）+ 主内容链的 `browser_act` 事实行分支
- `pkg/tui/channels.go`：`approvalConfirmationText` 的 domain 规则确认动词按工具区分
- `pkg/tui/overlays_test.go`：回归测试与守卫加强

**Out of scope**：`pkg/turn`、`pkg/safety`、`pkg/run`、`pkg/tui` 其它文件、web/VS Code 文案表（它们的 live 路径已用 kind/tool 字段，不受影响）。

## Steps

### Step 1: 标题查找兼容规范权限名（overlays.go）

`approvalTitle` 里，构建 `builtinApprovalTitle` 的查找键时，除了 `tool = lower(approvalToolName(req))`，还要能命中注册名：例如先按现有 `tool` 查，未命中再用 `strings.ToLower(strings.TrimSpace(req.ToolName))` 重试（两者相同则只查一次）；`switch safety.CanonicalToolName(tool)` 的既有分支保持不变。

`pkg/tui/overlays_test.go`：

- 新增 `TestBuiltInApprovalTitleWithCanonicalPermissionToolName`（或并入 `TestApprovalQuestionForBrowserKinds`）：用 `turn.BuildToolApprovalRequest(turn.ApprovalSource{SessionID: "s", ToolName: "browser_act", ActionKind: "browser_act", ToolInput: map[string]any{"action": "tab_open", "url": "https://example.com"}}, nil)` 得到真实形状的请求（`PermissionToolName == "BrowserAct"`），断言 `approvalTitle(req) == "Let the agent do this in your browser?"`；同法断言 `browser_evaluate` → `"Run this JavaScript in the page?"`、`web_fetch` → `"Fetch this page from the public web?"`、`web_search` → `"Search the public web?"`。
- 加强 `TestEveryBuiltInToolHasAnApprovalTitle`：对每个内置工具额外构造一个 `PermissionToolName: safety.CanonicalToolName(name)` 的请求（或用 `safety.BuildToolApprovalSuggestion` 的 `PermissionToolName`，非空时），同样断言不是 `approvalFallbackTitle`。

**Verify**：`CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run 'Approval|Title|CardHead|ToolHeader' -count=1` → ok（新断言在修前先红、修后绿）。

### Step 2: 主内容区的 `browser_act` 事实行（overlays.go）

在 `buildApprovalContent` 的主内容链里、`isApprovalWebFetch(o.req)` 分支（`:673`）之后加 `} else if isApprovalBrowserAct(o.req) {`，写 `Action: <action>` 与 `Site: <url>`（复用 `approvalBrowserActFacts(o.req)`，空值不写）。Explain 块里的同款分支保留。

**Verify**：新增测试断言：`browser_act` payload `{"action":"tab_open","url":"https://example.com","summary":"tab_open https://example.com","rule_content":"domain:example.com"}` 的审批卡主区包含 `Action: tab_open` 与 `Site: https://example.com`，且不含 `Rule content:` / `Summary:`。可照 `pkg/tui/overlays_test.go` 里既有 `buildApprovalContent` 用例的构造方式（或复用 `TestApprovalQuestionForBrowserKinds` 邻近位置）。

### Step 3: 记住确认行的动词（channels.go）

`approvalConfirmationText` 的 domain 规则分支（`:495`）：若 `isApprovalBrowserAct(req)` → `"You approved forebrain to always act on " + host`；否则保持 `"always fetch " + host`。新增测试（照 `overlays_test.go:8219` 既有 web_fetch 用例）：`browser_act` 的 `accept_and_remember` → `"You approved forebrain to always act on example.com"`；`web_fetch` 既有断言不变。

**Verify**：`CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run 'Approval|Title|CardHead|ToolHeader' -count=1` → ok；`CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1` → ok；`gofmt -l pkg/tui` 空；`export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui` exit 0。

## Done criteria

- [ ] `CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run 'Approval|Title|CardHead|ToolHeader' -count=1` ok，含：真实形状 `browser_act`/`browser_evaluate`/`web_fetch`/`web_search` 请求的标题不再回退；主区 `browser_act` 卡含 `Action: tab_open` / `Site: https://example.com` 且不含 `Rule content:`；`browser_act` 记住确认行为 `always act on example.com`、`web_fetch` 仍为 `always fetch example.com`；加强后的内置工具标题守卫通过
- [ ] `CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1` ok（整包）
- [ ] `gofmt -l pkg/tui` 空；`go vet -tags fts5 ./pkg/tui` exit 0
- [ ] `git status --porcelain` 只含 `pkg/tui/overlays.go`、`pkg/tui/channels.go`、`pkg/tui/overlays_test.go`
- [ ] `plans/README.md` 555 状态行由评审方更新（执行器不写）

## STOP conditions

- 上述 root cause 引用（行号）与实际源码内容不符（行号漂移不算，内容不一致才算）。
- 修复需要改 `pkg/tui` 之外的生产文件（例如 `pkg/turn` / `pkg/safety` 的命名）。
- 任一步验证两次失败，或 `pkg/tui` 整包出现与本次改动无关的失败。

## Git workflow

- 分支 `exec-555-tui-browser-approval-card`，worktree `.worktrees/exec-555-tui-browser-approval-card`（从 dev HEAD `a5512d55` 建）。
- 一个 commit，Conventional Commits + DCO：`fix(tui): title and word the browser approval card`。
- 不 push、不合并；完成后由评审在 worktree 亲跑 Done 判据，合入后由评审重新构建 TUI 做真机复验（标题 / 主区事实 / 确认行）。

## Implementation Status

- **Verdict**: APPROVE（tech lead 亲跑复核；0 修订轮）
- **Worktree / branch**: `.worktrees/exec-555-tui-browser-approval-card` / `exec-555-tui-browser-approval-card`
- **Base commit**: `a5512d55`（dev HEAD）
- **Executor commit**: `6f947032` — `fix(tui): title and word the browser approval card`（3 文件 +137/−2，DCO）
- **Merge**: 已按 owner 常设规则 ff-only 合入 dev `a5512d55..6f947032`（未 push）；worktree 与分支已删除
- **Tasks**: Steps 1–3 完成；先红后绿（执行器先加 4 条断言，修前全部按计划失败：标题 `Allow this call?`、主区 `Rule content:/Summary:`、确认行 `always fetch`）。
- **Deviations**:
  - 加强后的 `TestEveryBuiltInToolHasAnApprovalTitle` 里新增的 canonical-PermissionToolName 请求必须**不带** `RequestedPermissions`（原请求带它会在 `approvalTitle` 最前面短路成 `Grant these permissions?`，永远走不到标题表）；该请求顺带抓到第六个同病受害者 `subagent_run`（PermissionToolName `Agent`），同一重试修复覆盖。
  - 无其它偏离；`plans/` 与 README 未进提交。
- **Verification run by tech lead (in worktree)**:
  - Scope: `git diff --stat a5512d55..HEAD` = 恰 3 个 in-scope 文件（`pkg/tui/overlays.go`、`pkg/tui/channels.go`、`pkg/tui/overlays_test.go`），worktree `git status --porcelain` 空（`go.work.sum` 已还原）。
  - `gofmt -l pkg/tui` 空；`CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui` exit 0。
  - `CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run 'Approval|Title|CardHead|ToolHeader' -count=1` → ok（27.4s）。
  - `CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1` → ok（233.7s）。
- **TUI 真机复验（dev `6f947032`，run-forebrain driver + 真 Chrome 159，隔离 home 临时写 marker 后已还原）**:
  - `browser_act tab_open` 审批卡：标题 `Let the agent do this in your browser?`，主区 `Action: tab_open` + `Site: https://example.com`（无 `Rule content:`/`Summary:`），选项 1/2/3 不变。
  - 选 2（不再询问）后确认行：`✔ You approved forebrain to always act on example.com`；截图以 `▤ browser-….jpeg 2560×1266 108.9 KB click to open` 出现在 TUI；`done` 关组。
  - 续跑一轮（记住的 domain 规则生效：`tab_open` 不再问）：`browser_evaluate` 审批卡标题 `Run this JavaScript in the page?`、仅 accept/No 两个选项；批准后返回 `Example Domain`，`done` 关组。
