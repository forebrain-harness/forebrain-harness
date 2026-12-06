# 447：`pkg/architecture` 去掉两个硬编码上限（包数 35／每包生产文件 34），改成层级登记制，并修掉 4 个既有红

> **执行者须知**：按步骤执行，每一步跑完验证命令并确认预期结果后再进入下一步。遇到「STOP 条件」里任意一条就停下报告，不要自行发挥。本计划**不 commit、不 push**（owner 规则：未授权不提交），改动留在工作树。
>
> **前置条件（每个新 shell 都要满足）**
>
> ```bash
> # 一次性：native 依赖（third_party/ 是 gitignored，干净 clone／新 worktree 里没有）
> scripts/fetch-libtokenizers.sh && scripts/fetch-pdfium.sh && scripts/fetch-pdfium-fonts.sh
> # 每个新 shell 都要 export（pkg/tui → pkg/tool → pkg/pdf 需要 pdfium cgo）
> export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
> ```
>
> `pkg/gateway/dist` 必须在位（`make ui`）。它只有 `.gitkeep` 被跟踪，所以**干净 worktree／clone 里 `TestWebBuildLoadsNoExternalAsset` 会多报一个红**（`no documents were read under …/pkg/gateway/dist`）。那一红不在本计划范围，跑 `make ui` 即可，不要当 STOP。本机下载要走本地代理（评审方实测裸下载 300s 超时停滞）：`export HTTP_PROXY=http://127.0.0.1:7897 HTTPS_PROXY=http://127.0.0.1:7897`；`make ui` 要 corepack + pnpm 全量装前端，只为让架构守卫绿时从主 checkout 拷一份 `pkg/gateway/dist` 更快。
>
> **Drift check（开工第一步）**：基线 `58433926`（dev）。先跑：
>
> ```bash
> git rev-parse --short=8 HEAD            # 记下来，写进实施记录
> git status --porcelain -- pkg/architecture pkg/appserver pkg/gateway pkg/lsp pkg/run pkg/tui
> FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 -v 2>&1 \
>   | grep -E '^--- (PASS|FAIL)' | sed 's/ (.*//' | sort | uniq -c | sort -rn | head -60
> ```
>
> 预期：主树（`pkg/gateway/dist` 在位）恰好 4 个 `--- FAIL`（`TestPackageShape`、`TestEveryPackageHasDocGo`、`TestPackagesStayUnderThirtyProductionFiles`、`TestTestFilesCorrespondToProductionFiles`）、48 个 `--- PASS`。在缺 `dist` 的 worktree 里是 5 红 47 绿，多出来的只能是 `TestWebBuildLoadsNoExternalAsset`。名字或条数再对不上即 STOP。`pkg/architecture`、`pkg/appserver` 下有别人未提交的改动也 STOP。另一会话正在改 `pkg/tui/setup*.go`、`pkg/gateway/models_api*.go`、`pkg/llm/*`、`pkg/config/*`、`frontend/**`、`editors/**`（plans/446）——那些不在本计划范围，一律不碰。
>
> **评审遗留物**：评审方在 `.worktrees/plan-review-*`（detached @`58433926`，共三个）各留了一份按本计划实施的复现（未提交，17 个文件改动，另拷入了 `third_party/` 与 `pkg/gateway/dist/`）。可当对照读，**不要在这些 worktree 里实施或提交**。

## Status

- **Priority**: P1
- **Effort**: M
- **Risk**: MED（graph.json 一次性追认历史漂移；新增同层边 `tui → subscription` 依赖 plans/446 拥有的 `pkg/tui/setup.go`）
- **Depends on**: 无（与 plans/446 零文件交集；但落地次序见 STOP conditions）
- **Category**: fix
- **Planned at**: dev `58433926`，2026-12-06
- **Status**: DONE（已执行＋评审 APPROVE；经 owner 授权 ff-only 落 dev `4477e41a`，未 push；worktree 与同名分支已删除）

## Why this matters

owner（2026-12-06）：「修 4 个红，必须把硬编码的 35 和 34 删掉，改成非硬编码的更合理更优的方式。这种硬编码的数值迟早会超过，必须再调高。」

`pkg/architecture` 在基线上有 4 个长期红（实测输出）：

```
--- FAIL: TestPackageShape (0.01s)
    cache_test.go:725: pkg contains 36 packages; maximum is 35
--- FAIL: TestEveryPackageHasDocGo (0.00s)
    cache_test.go:849: packages without doc.go:
          appserver
--- FAIL: TestPackagesStayUnderThirtyProductionFiles (0.01s)
    cache_test.go:1487: a package may hold at most 34 production files:
        pkg/gateway has 36 production files
--- FAIL: TestTestFilesCorrespondToProductionFiles (0.01s)
    cache_test.go:1522: every test file must be named after the production file it covers:
        pkg/gateway/login_lock_test.go has no login_lock.go beside it
        pkg/gateway/serve_core_test.go has no serve_core.go beside it
        pkg/lsp/jsonrpc_limit_test.go has no jsonrpc_limit.go beside it
        pkg/run/process_policy_test.go has no process_policy.go beside it
        pkg/tui/approval_wording_test.go has no approval_wording.go beside it
        pkg/tui/deliverables_outcome_test.go has no deliverables_outcome.go beside it
```

两个数字上限从没拦住过任何东西，只是在被超过时被人调高：包数 30→32→33→34→35（`cache_test.go:692-705` 的注释逐条记着理由），每包生产文件 20→30→31→34（`cache_test.go:1527-1536`）。同时它们掩盖了一个真漏洞：`packageLayer`（`cache_test.go:379-396`）只登记了 25 个顶层包，而 `pkg/` 下有 29 个顶层包（另有 7 个 depth-2 子包，合计 36 个目录）——`pkg/subscription` 与 `pkg/appserver` 不在表里，而 `TestLayerCeiling`（`:403-449`）与 `TestSameLayerEdgesAreEnumerated`（`:613-690`）都只遍历 `packageLayer`，所以这两个包**完全不被分层检查**。同一类洞还有一处：`TestLowerLayersDoNotImportSurfaces`（`:767-777`）是手写的 20 个包名清单，漏了 `packageLayer` 里的 `peer`、`pdf`、`lsp`。

另外 `pkg/architecture/testdata/graph.json` 在基线上已经陈旧：fixture 里 35 个包、没有 `pkg/appserver`，而 `go list ./pkg/...` 是 36 个。CI 的 `Verify package graph`（`.github/workflows/ci.yml:63-66`）因此**在基线上就是红的**。

## Decisions（owner 2026-12-06）

1. 两个硬编码上限必须删掉，换成非硬编码的判定。
2. 方案＝**删除 + 层级登记制**：`pkg/` 下每个包必须在 `packageLayer` 登记层级（`architecture`、`testutil` 显式豁免），未登记即红。全程没有数字。
3. `pkg/appserver` 与 `pkg/subscription` 都登记为 **Layer 5**。
4. graph.json 重新生成时一次性追认历史漂移（17 个包的纯 LOC 变化）＋新增 `pkg/appserver` 及其 6 条边，**在本计划内做**，不单独立计划。
   裁决来源：owner 在本计划的评审问答中（2026-12-06）选的选项「本计划内一并追认」——选项原文：「Step 6 本来就要重新生成（appserver 补 doc.go 会改它的 LOC）；分开做会留下『fixture 陈旧 → CI Verify package graph 红』的欠账，而执行者仍得跑一次脚本。diff 约 59 增／29 删，评审时按『appserver 相关变更 + 17 个包纯 LOC 历史漂移』两类读。」
5. `TestLowerLayersDoNotImportSurfaces` 的手写名单改成从 `packageLayer` 推导（层级 < 5 的全部包），**纳入本计划**。
   裁决来源：owner 在同一次评审问答中选的选项「纳入本计划」——选项原文：「把那条测试的固定名单换成『packageLayer 里层级 < 5 的全部包』；实测 peer/pdf/lsp 都不 import tui/gateway，推导后仍绿。改动只是一个循环，不碰其他逻辑。」

已否决、不要重新提的替代方案：testdata 数据基线棘轮（数字仍在，只是从代码搬进数据，超限仍要更新）；单文件 LOC 上限／每包 LOC 上限／百分位（同样是要调的数字）。

## Current state（摘录，行号为计划时，基线 `58433926`）

`pkg/architecture/cache_test.go`：

```go
// :692-705（连注释整段删）
// maxPackageCount is the ratchet on pkg's breadth. OpenCode's two new provider
// packages (pkg/llm/opencode, pkg/llm/google) raised it from 30; pkg/state/dbx
// raised it from 32, … pkg/subscription raised it from 34: …
const maxPackageCount = 35

// :720-726（只删中间三行；packages 下面还要用）
func TestPackageShape(t *testing.T) {
	root := findRepoRoot(t)
	base := filepath.Join(root, "pkg")
	packages := packageDirs(t, base)
	if len(packages) > maxPackageCount {
		t.Fatalf("pkg contains %d packages; maximum is %d", len(packages), maxPackageCount)
	}
	// 下面继续遍历 packages：深度 ≤2、allowedSubpackage、包名黑名单、每包 ≥2 个生产文件
}

// :379-396 packageLayer 末尾（加两项）
	"process": 4,
	"tui":     5, "gateway": 5,
}

// :564-606 sameLayerEdges 末尾（Layer 3 的注释之后紧跟右花括号）
	// Layer 3 has zero edges by design: session, turn and run connect only
	// through injected interfaces. TestLayer3PackagesDoNotImportEachOther
	// states that separately and more loudly, and both should stay.
}

// :767-777（手写名单 → 从 packageLayer 推导）
func TestLowerLayersDoNotImportSurfaces(t *testing.T) {
	root := findRepoRoot(t)
	for _, name := range []string{
		"agent", "assembly", "channel", "config", "event", "home", "hook", "llm", "mcp", "memory", "migrate", "process", "run", "safety", "session", "skill", "state", "telemetry", "tool", "turn",
	} {
		checkNoImports(t, filepath.Join(root, "pkg", name), []string{
			"github.com/forebrain-harness/forebrain-harness/pkg/tui",
			"github.com/forebrain-harness/forebrain-harness/pkg/gateway",
		})
	}
}

// :1461-1490（注释 + 整个测试删掉）
// TestPackagesStayUnderThirtyProductionFiles enforces the owner's cap on
// production files per package. …
func TestPackagesStayUnderThirtyProductionFiles(t *testing.T) { … }

// :1527-1536（注释 + 常量删掉）
// maxProductionFilesPerPackage is the cap on how many production files one
// package may hold. …
const maxProductionFilesPerPackage = 34

// :1594-1597（注释提到已不存在的预算，改写）
// TestEveryPackageHasAnImporter is P10-7's "无 importer 包" threshold, enforced
// rather than only reported: a package nothing imports is dead weight that the
// package-count and LOC budgets are still paying for, …
```

`pkg/appserver/appserver.go:1-5`（包注释在这里；`ws_socket.go:1` 只有 `package appserver`，全包没有第二处包注释）：

```go
// Package appserver runs one forebrain core server behind a stdio JSON-RPC
// channel. A surface that owns its window — the VS Code extension — spawns one
// per window: stdin carries framed requests, stdout carries framed answers,
// and the process ends with the window (stdin EOF or SIGTERM).
package appserver
```

六个没有同名生产文件的测试文件，以及它们该归属的生产文件：

| 源文件（行数／内容） | 目标文件 | 归属理由（生产符号位置） |
| --- | --- | --- |
| `pkg/gateway/login_lock_test.go`（31 行，1 测试） | `pkg/gateway/login_api_test.go` | `errLoginLockHeld` 在 `login_api.go:135` 被消费；锁的生产文件是按构建标签拆开的 `login_lock_unix.go`／`login_lock_windows.go`，没有 `login_lock.go` 可配对 |
| `pkg/gateway/serve_core_test.go`（73 行，1 测试） | **新建** `pkg/gateway/serve_run_test.go` | `CoreOptions` 在 `serve_run.go:41`、`BuildCoreServer` 在 `serve_run.go:83`；该生产文件目前没有测试文件 |
| `pkg/lsp/jsonrpc_limit_test.go`（109 行，3 测试 + `largeAttachmentFrame`） | `pkg/lsp/jsonrpc_test.go` | 测的是 `jsonrpc.go` 的连接帧上限 |
| `pkg/run/process_policy_test.go`（134 行，3 测试 + `processPolicyRunner`、`call`） | `pkg/run/permissions_test.go` | 判定在 `permissions.go:650`／`:668`／`:798`。**注意 import 别名**：源文件 `:11` 是 `toolpkg "…/pkg/tool"`，目标文件 `:19` 已裸名导入同一路径 |
| `pkg/tui/approval_wording_test.go`（90 行，1 测试 + `nameAdder`、`runRegisteredTools`） | `pkg/tui/overlays_test.go` | `builtinApprovalTitles` 在 `overlays.go:2065`，`overlays.go:2034`／`:2062` 的注释直接点名这个测试 |
| `pkg/tui/deliverables_outcome_test.go`（352 行，6 测试 + `presentThenLLM`、`uiCapture`、`deliverableFrames`、`presentFilesSession`） | 3 个 live 测试 + 4 个 helper → `pkg/tui/notify_test.go`；3 个 replay 测试 → `pkg/tui/commands_test.go` | live 闸门 `RunEndedMsg.EndedNormally`（`notify.go:201-205`）与 `runEndedNormally`（`notify.go:1285`）；replay 闸门 `renderReplayDeliverables`（`commands.go:800`）、`replayDelivery`（`commands.go:816`）、`replayFrameDeliverables`（`commands.go:836`）。replay 三个**不用**那 4 个 helper，它们用生产函数 `replayFrameDeliverables` 和 `reducer_test.go:6615` 的 `deliverableRows`／`:7243` 的 `replayedDeliverableTurns` |

## 计划时已验证的事实（不必重做）

- **守卫判定已用 overlay 探针实证，项目零改动**：把 `pkg/architecture/cache_test.go` 换成按本计划改写的副本（删两个上限；`packageLayer` 加 `"subscription": 5, "appserver": 5`；`sameLayerEdges` 加 `appserver→gateway`、`tui→subscription`、`gateway→subscription`；新增登记守卫），跑
  `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 -overlay <json> ./pkg/architecture -count=1 -v`
  → **50 PASS**，只剩 `TestEveryPackageHasDocGo` 与 `TestTestFilesCorrespondToProductionFiles` 两个红（这两个测试直接读真实文件系统，overlay 伪造不了，正是 Step 3／Step 4 要修的）。`TestLayerCeiling`、`TestSameLayerEdgesAreEnumerated`、`TestFanOutOnlyShrinks`、`TestEveryPackageHasAnImporter`、`TestLowerLayersDoNotImportSurfaces`、`TestPackageShape` 与新守卫全绿。
- 改完后的测试总数：52 − 1（删 `TestPackagesStayUnderThirtyProductionFiles`）+ 1（新登记守卫）= **52**（推导 lower-layers 名单不增删测试）。
- **搬移会撞 import 别名**：`pkg/run/process_policy_test.go:11` 用 `toolpkg "…/pkg/tool"`，`pkg/run/permissions_test.go:19` 已裸名导入同一路径。`TestNoDuplicateImportsWithinAFile`（`cache_test.go:1228-1288`）按 import path 收集名字、`len(names) > 1` 即红，消息形如 `pkg/run/permissions_test.go imports …/pkg/tool as <bare> and toolpkg`——**编译与 `go vet` 都过，只有架构守卫看得见**。
- `pkg/subscription` 的 `pkg/...` 导入：`llm/openai`、`llm/opencode`、`process`、`state`、`state/dbx`、`turn`、`config`；导入它的是 `pkg/tui/setup.go:27`、`pkg/gateway/subscriptions_api.go`、`pkg/gateway/login_api.go`，另有 `plugins/subscriptions/{qodercn,workbuddy}/plugin.go`（在 `pkg/` 之外，守卫不计入）。`pkg/appserver` 的生产导入：`gateway`、`lsp`、`memory`、`process`、`state`、`turn`（`event` 只在 `_test.go` 里）；导入它的是 `cmd/forebrain/app_server.go`。两者都登记为 Layer 5 后，新增的同层边只有 `appserver→gateway`、`tui→subscription`、`gateway→subscription` 三条。
- `peer`、`pdf`、`lsp` 都不 import `tui`／`gateway`，所以把 lower-layers 名单改成从 `packageLayer` 推导（层级 < 5 的 23 个包）后仍绿。
- 六个测试文件的顶层声明与目标包**无重名**（`pkg/run` 里其它 `call` 都是 fixture 的方法：`peer_tools_test.go:79`、`skills_test.go:536`），搬移不会撞名。
- **graph.json 重新生成的实测结果**（在 `/tmp` 跑 `scripts/package-graph.sh`，未改仓库）：包 35→36（新增 `appserver`）；23 个既有包变化——`gateway`／`lsp`／`memory`／`process`／`state`／`turn` 的 `fan_in` 各 +1（来自 appserver 的 6 条新边）且 loc 也变，其余 17 个包只有 loc 变（历史漂移，如 `tui` 59792→68410、`migrate` 8142→10156、`run` 26338→28467）；新增 6 条边 `appserver→{gateway,lsp,memory,process,state,turn}`；0 条边删除；diff 规模 59 增／29 删。
- `docs/plan/TUI_FIRST_RUNTIME_REFACTOR.md` **不存在**（`packageLayer` 的老注释引了它的 §3.2）。新写的注释不要再引这个路径。

## Scope

### In scope（只有这些文件可改）

| 文件 | 改动 |
| --- | --- |
| `pkg/architecture/cache_test.go` | 删两个上限；`packageLayer` 加两项；`sameLayerEdges` 加三条；新增登记守卫；lower-layers 名单改成从 `packageLayer` 推导；改写一条过期注释 |
| `pkg/appserver/doc.go`（新建） | 承接包注释 |
| `pkg/appserver/appserver.go` | 去掉包注释，只留 `package appserver` 与原有 import／代码 |
| `pkg/gateway/login_lock_test.go` → `pkg/gateway/login_api_test.go` | 原样搬 1 个测试，删源文件 |
| `pkg/gateway/serve_core_test.go` → `pkg/gateway/serve_run_test.go`（新建） | 原样搬 1 个测试，删源文件 |
| `pkg/lsp/jsonrpc_limit_test.go` → `pkg/lsp/jsonrpc_test.go` | 原样搬 3 个测试 + 1 个 helper，删源文件 |
| `pkg/run/process_policy_test.go` → `pkg/run/permissions_test.go` | 搬 3 个测试 + 2 个 helper（import 别名按 Step 4.4 收敛），删源文件 |
| `pkg/tui/approval_wording_test.go` → `pkg/tui/overlays_test.go` | 原样搬 1 个测试 + 2 个 helper，删源文件 |
| `pkg/tui/deliverables_outcome_test.go` → `pkg/tui/notify_test.go` + `pkg/tui/commands_test.go` | 按上表拆分，删源文件 |
| `FOREBRAIN.md`、`CONTRIBUTING.md`、`pkg/skill/system_assets/run/SKILL.md`、`.forebrain/skills/run-forebrain/SKILL.md`、`scripts/manifest-report.sh` | 只删掉对两个上限的表述，其余不动 |
| `pkg/architecture/testdata/graph.json` | 由 `scripts/package-graph.sh` 重新生成（含历史漂移，owner 已追认） |

### Out of scope（明确不做）

- 不改任何断言、不改任何生产逻辑：六个测试文件是**原样搬移**。唯一允许的改动是搬过来的代码里的标识符名（Step 4.4 的 `toolpkg` → `tool`）。
- 不给 `appserver`／`subscription` 加 `fanOutBudgets` 条目（没有测试要求；后续可做）。
- 不重构 `pkg/subscription` 对 `pkg/process` 的 import（层级味道，另立项）。
- 不改 `plans/` 里的历史计划文本（它们记录的是当时的数字）。
- 不改 `.forebrain/skills/.versions/**` 快照。
- 不碰另一会话的范围：`pkg/llm/*`、`pkg/config/*`、`pkg/gateway/models_api*.go`、`pkg/tui/setup*.go`、`frontend/**`、`editors/**`。
- 不动 `.worktrees/plan-review-1336827570`。
- 不 commit、不 push。

## Steps

### Step 0 — 基线复现

跑文首 Drift check，确认那 4 个红（缺 `dist` 的 worktree 里是 5 个，多出的只能是 `TestWebBuildLoadsNoExternalAsset`）、48 个 PASS。记下 HEAD。

### Step 1 — 删掉两个硬编码上限（`pkg/architecture/cache_test.go`）

1. 删 `maxPackageCount` 的注释与常量（`:692-705`）。
2. 删 `TestPackageShape` 里的三行计数判定（`:724-726`），保留 `packages := packageDirs(t, base)`（下面还要用）。
3. 删 `TestPackagesStayUnderThirtyProductionFiles` 的注释与整个函数（`:1461-1490`）。
4. 删 `maxProductionFilesPerPackage` 的注释与常量（`:1527-1536`）。注意它夹在 `TestTestFilesCorrespondToProductionFiles` 之后，别删到后者。

验证：

```bash
grep -n 'maxPackageCount\|maxProductionFilesPerPackage\|TestPackagesStayUnderThirtyProductionFiles' pkg/architecture/cache_test.go   # 必须无输出
gofmt -l pkg/architecture                                                                                                              # 必须无输出
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 -run 'TestPackageShape|TestTestFilesCorrespondToProductionFiles' -v 2>&1 | grep -E '^--- (PASS|FAIL)'
```

预期：`TestPackageShape` PASS（36 个包不再受限），`TestTestFilesCorrespondToProductionFiles` 仍 FAIL（Step 4 才修）。

### Step 2 — 层级登记制（`pkg/architecture/cache_test.go`）

1. `packageLayer` 末尾加两项，各带一句理由注释：
   - `"subscription": 5` —— 订阅登录注册表：每个 surface 都经它驱动登录，它自己 import `pkg/process`，只能排在 composition root 之上，现状归入 surface 侧。
   - `"appserver": 5` —— VS Code 扩展的 app-server surface（`cmd/forebrain/app_server.go` 调它），驱动 gateway 的 core server。
2. `sameLayerEdges` 末尾加 Layer 5 段：

   ```go
   	// Layer 5. appserver drives the gateway's core server; both surfaces reach
   	// the sign-in registry subscription owns.
   	"appserver": {"gateway"},
   	"tui":       {"subscription"},
   	"gateway":   {"subscription"},
   ```

3. 新增登记守卫（放在 `TestLayerCeiling` 之后即可）。注释只引 `packageLayer` 自己的说明，不要引 `docs/plan/TUI_FIRST_RUNTIME_REFACTOR.md`（该文件不存在）：

   ```go
   // nonDomainPackages are the two packages packageLayer's own comment keeps out
   // of the layer diagram: architecture is the guard package itself and testutil
   // exists only to serve tests. Every other package under pkg/ must declare its
   // layer in packageLayer — TestLayerCeiling and TestSameLayerEdgesAreEnumerated
   // only walk the table, so an unregistered package is never checked at all.
   var nonDomainPackages = map[string]bool{"architecture": true, "testutil": true}

   func TestEveryPackageIsInTheLayerTable(t *testing.T) {
   	root := findRepoRoot(t)
   	base := filepath.Join(root, "pkg")
   	var missing []string
   	for _, dir := range packageDirs(t, base) {
   		rel, err := filepath.Rel(base, dir)
   		if err != nil {
   			t.Fatal(err)
   		}
   		name := strings.Split(filepath.ToSlash(rel), "/")[0]
   		if _, ok := packageLayer[name]; ok || nonDomainPackages[name] {
   			continue
   		}
   		missing = append(missing, filepath.ToSlash(rel))
   	}
   	if len(missing) > 0 {
   		sort.Strings(missing)
   		t.Fatalf("packages missing from packageLayer:\n  %s", strings.Join(missing, "\n  "))
   	}
   }
   ```

   `filepath`、`sort`、`strings`、`packageDirs` 都已在该文件里，无需新增 import。

4. `TestLowerLayersDoNotImportSurfaces` 的手写名单换成从 `packageLayer` 推导（层级 < 5 的全部包；`tui`／`gateway`／`subscription`／`appserver` 自己是 Layer 5，被排除）：

   ```go
   func TestLowerLayersDoNotImportSurfaces(t *testing.T) {
   	root := findRepoRoot(t)
   	forbidden := []string{
   		"github.com/forebrain-harness/forebrain-harness/pkg/tui",
   		"github.com/forebrain-harness/forebrain-harness/pkg/gateway",
   	}
   	for name, layer := range packageLayer {
   		if layer >= 5 {
   			continue
   		}
   		checkNoImports(t, filepath.Join(root, "pkg", name), forbidden)
   	}
   }
   ```

验证：

```bash
gofmt -l pkg/architecture     # 无输出
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 -v \
  -run 'TestLayerCeiling|TestSameLayerEdgesAreEnumerated|TestEveryPackageIsInTheLayerTable|TestFanOutOnlyShrinks|TestPackageShape|TestEveryPackageHasAnImporter|TestLowerLayersDoNotImportSurfaces' 2>&1 | grep -E '^--- (PASS|FAIL)'
```

预期：七项全 PASS（探针已实证；推导后的名单比原来多 `peer`、`pdf`、`lsp`，三者都不 import 两个 surface）。

### Step 3 — `pkg/appserver` 补 `doc.go`

1. 新建 `pkg/appserver/doc.go`，内容只有那段包注释 + `package appserver`（无 import）。
2. 从 `pkg/appserver/appserver.go` 删掉同一段包注释，保留 `package appserver` 与其余全部内容。

验证：

```bash
gofmt -l pkg/appserver
CGO_ENABLED=1 go vet -tags fts5 ./pkg/appserver
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/appserver -count=1
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 -run TestEveryPackageHasDocGo -v 2>&1 | grep -E '^--- (PASS|FAIL)'
```

预期：前两条无输出／exit 0；第三条 `ok`；`TestEveryPackageHasDocGo` PASS。

### Step 4 — 六个测试文件归位

逐个做：把源文件的全部内容并入目标文件（import 块合并后保持 stdlib 一组、其余一组、无重复、无未使用），删掉源文件。**不改断言、不改测试逻辑、不改目标文件里已有的代码。** 若编译或架构守卫报重名／重复 import，只改搬过来的那个标识符。

- 4.1 `pkg/gateway/login_lock_test.go` → `pkg/gateway/login_api_test.go`
- 4.2 `pkg/gateway/serve_core_test.go` → 新建 `pkg/gateway/serve_run_test.go`（文件名两个下划线，符合 `TestFileNamesHaveAtMostTwoUnderscores`）
- 4.3 `pkg/lsp/jsonrpc_limit_test.go` → `pkg/lsp/jsonrpc_test.go`
- 4.4 `pkg/run/process_policy_test.go` → `pkg/run/permissions_test.go`。目标文件已裸名导入 `pkg/tool`（`:19`），搬过来的代码用的是别名 `toolpkg`（源文件 `:11`）：**删掉搬过来的那条 `toolpkg` import，把搬过来的代码里的 `toolpkg.` 改成 `tool.`**。否则同一路径两个名字，`TestNoDuplicateImportsWithinAFile` 红（编译与 vet 都不报）。
- 4.5 `pkg/tui/approval_wording_test.go` → `pkg/tui/overlays_test.go`
- 4.6 `pkg/tui/deliverables_outcome_test.go` → live 三个（`TestFailedTurnShowsNoDeliverables`、`TestCancelledTurnShowsNoDeliverables`、`TestCompletedTurnStillShowsDeliverables`）+ 四个 helper（`presentThenLLM`、`uiCapture`、`deliverableFrames`、`presentFilesSession`）进 `pkg/tui/notify_test.go`；replay 三个（`TestReplayShowsNoDeliverablesForFailedOrCancelledTurn`、`TestReplayCompletedEndingWinsOverAStrayError`、`TestReplayWithholdsTheGroupOfAFailedOrCancelledTurn`）进 `pkg/tui/commands_test.go`——它们只用生产函数 `replayFrameDeliverables` 与 `reducer_test.go` 里的 `deliverableRows`／`replayedDeliverableTurns`，不依赖 `notify_test.go` 的 helper，两个文件之间没有跨文件 helper 依赖。搬完在两块顶部各留一行注释说明按 live／replay 归属的理由。

**每搬完一个包**就跑（架构守卫必须一起跑，重名与重复 import 只有它看得见）：

```bash
gofmt -l pkg/<pkg>
CGO_ENABLED=1 go vet -tags fts5 ./pkg/<pkg>
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/<pkg> -count=1          # pkg/tui 加 -timeout 30m
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 2>&1 | tail -3   # 必须 ok
```

全部搬完后：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 -v 2>&1 | grep -cE '^--- PASS'   # 52
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 -v 2>&1 | grep -E '^--- FAIL'    # 无输出
```

预期：主树 52 PASS／0 FAIL；在缺 `pkg/gateway/dist` 的 worktree 里是 51 PASS／1 FAIL，且那一个 FAIL 只能是 `TestWebBuildLoadsNoExternalAsset`。

### Step 5 — 文档与脚本注释里删掉两个上限

只删与两个上限相关的字样，别动其余内容：

- `FOREBRAIN.md:164`：`at most 30 production files per package (at least 2)` → `at least 2 production files per package`。
- `CONTRIBUTING.md:125-128`：删掉 `at most 30 production files per package,`。
- `pkg/skill/system_assets/run/SKILL.md:146-148`：`which enforces at most 34 production files per package and at most two underscores in a file name` → `which enforces the package layering and at most two underscores in a file name`。
- `.forebrain/skills/run-forebrain/SKILL.md:514-516`：`enforces repo-wide structure (e.g. at most 20 production files per package)` → `enforces repo-wide structure (package layering, package shape, file naming)`。
- `scripts/manifest-report.sh:5-10` 头注释：`(package count, fan-out ratchet, production-file count, no-importer, cache baseline coverage)` → `(fan-out ratchet, no-importer, cache baseline coverage)`。
- `pkg/architecture/cache_test.go:1594-1597`：`the package-count and LOC budgets are still paying for` → `the fan-out budgets are still paying for`。

验证：

```bash
grep -rn 'production files per package\|production-file count\|package-count' \
  FOREBRAIN.md CONTRIBUTING.md pkg/skill/system_assets/run/SKILL.md \
  .forebrain/skills/run-forebrain/SKILL.md scripts/manifest-report.sh pkg/architecture/cache_test.go   # 必须无输出
sed -n '1,10p' scripts/manifest-report.sh
```

预期：grep 无输出；`manifest-report.sh` 第 2 行仍写着报告输出 `package count`（那是报告内容，保留），第 7 行的阈值清单里已没有 `package count` 与 `production-file count`。

### Step 6 — 重新生成包图（owner 已追认历史漂移）

```bash
scripts/package-graph.sh
git diff --stat -- pkg/architecture/testdata/graph.json          # 预期约 59 增 / 29 删
git show HEAD:pkg/architecture/testdata/graph.json > /tmp/graph_base.json
python3 - <<'PY'
import json
old = json.load(open('/tmp/graph_base.json'))
new = json.load(open('pkg/architecture/testdata/graph.json'))
tail = lambda p: p.rsplit('/', 1)[-1]
o = {tail(p['path']): p for p in old['packages']}
n = {tail(p['path']): p for p in new['packages']}
print('packages', len(o), '->', len(n), 'added', sorted(set(n) - set(o)), 'removed', sorted(set(o) - set(n)))
oe = {(tail(e['from']), tail(e['to'])) for e in old['edges']}
ne = {(tail(e['from']), tail(e['to'])) for e in new['edges']}
print('edges added', sorted(ne - oe))
print('edges removed', sorted(oe - ne))
print('fan_in changed', [(k, o[k]['fan_in'], n[k]['fan_in']) for k in sorted(o) if k in n and o[k]['fan_in'] != n[k]['fan_in']])
print('loc-only drift', [k for k in sorted(o) if k in n and o[k] != n[k] and o[k]['fan_in'] == n[k]['fan_in'] and o[k]['fan_out'] == n[k]['fan_out']])
PY
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 -run TestGraphFixture -v 2>&1 | grep -E '^--- (PASS|FAIL)'
```

预期：`packages 35 -> 36 added ['appserver'] removed []`；`edges added` 恰是 `appserver→{gateway,lsp,memory,process,state,turn}` 六条、`edges removed []`；`fan_in changed` 恰是 `gateway`／`lsp`／`memory`／`process`／`state`／`turn` 各 +1；`loc-only drift` 是其余 17 项（历史漂移，**不要手改 graph.json 去抹掉它**；其中 `google`／`openai`／`opencode` 是 `pkg/llm` 的 depth-2 子包——脚本按 import path 末段取名，所以按「项」数 17，不要按顶层目录数）；`TestGraphFixture` PASS。**只允许 `scripts/package-graph.sh` 生成，不许手工编辑 fixture。**

### Step 7 — 全量门禁

```bash
gofmt -l cmd pkg third_party plugins                       # 无输出
CGO_ENABLED=1 go vet -tags fts5 ./...                      # exit 0
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 -v 2>&1 | grep -cE '^--- PASS'   # 52
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./... -count=1 -timeout 30m
git status --porcelain
```

预期：前两条干净；`pkg/architecture` 52 PASS／0 FAIL；全量无 FAIL（记录 ok 包数与耗时）；`git status` 只列 in-scope 文件。

## Test plan

- 不新增功能测试。可选的 overlay 反证（不改仓库，评审方已实跑）：
  - 把 `"subscription": 5` 从 `packageLayer` 删掉的副本 overlay 进去 → **两条红**：`TestEveryPackageIsInTheLayerTable`（未登记）与 `TestSameLayerEdgesAreEnumerated`（`tui → subscription` 变成「列了但不存在」的边）。
  - 把 `"peer": 1` 删掉 → **只有 `TestEveryPackageIsInTheLayerTable` 红**；`TestLowerLayersDoNotImportSurfaces` 仍绿，因为推导名单只是不再检查 `peer`，不构成违规——这不是改错的信号。
  - 推导名单的覆盖增量（多出 `peer`、`pdf`、`lsp`）**无法用 overlay 反证**：给这三个包加 `pkg/tui` 的 import 必然成环（`pkg/tui → pkg/process → pkg/lsp`、`pkg/tui → pkg/process → pkg/peer`、`pkg/tui → pkg/tool → pkg/pdf`），所以只能靠代码审阅确认「这三者确实不 import 两个 surface」。换回正式文件即绿。
- 搬移的 15 个测试（1+1+3+3+1+6）逐个仍 PASS：`-run` 精确点名跑一遍，记录结果。
- `pkg/architecture` 全绿是核心判据：4 个红必须全部消失，且不引入新的红。

## Done criteria（机器可判）

1. `grep -c 'maxPackageCount\|maxProductionFilesPerPackage\|TestPackagesStayUnderThirtyProductionFiles' pkg/architecture/cache_test.go` == 0。
2. `grep -n '"subscription": 5\|"appserver": 5' pkg/architecture/cache_test.go` 两处命中；`sameLayerEdges` 里 `appserver`／`tui`／`gateway` 三条新边在位；`TestEveryPackageIsInTheLayerTable` 存在；`grep -c '"agent", "assembly"' pkg/architecture/cache_test.go` == 0（lower-layers 的手写名单那一行已消失）。
3. `go test -tags fts5 ./pkg/architecture -count=1 -v`：`--- PASS` 52 条、`--- FAIL` 0 条（缺 `dist` 的 worktree 里 51／1，且那 1 条是 `TestWebBuildLoadsNoExternalAsset`）。
4. `gofmt -l cmd pkg third_party plugins` 无输出；`go vet -tags fts5 ./...` exit 0；`pkg/gateway`／`pkg/lsp`／`pkg/run`／`pkg/tui`／`pkg/appserver` 单跑 ok；全量 `./... -timeout 30m` 零 FAIL。
5. `git status --porcelain` 只含 in-scope 文件；没有 commit。
6. Step 6 的语义比对符合预期：36 个包、6 条新边、0 条删除、`fan_in` 只在六个包各 +1、其余 17 个包只有 loc 变化。

## STOP conditions

- Step 0 的红不是预期那 4 个（缺 `dist` 时 5 个，多出的只能是 `TestWebBuildLoadsNoExternalAsset`）→ STOP，报告实际输出。
- Current state 的摘录与文件内容对不上（内容不符，不是行号漂移）→ STOP。
- Step 2 之后 `TestLayerCeiling`／`TestSameLayerEdgesAreEnumerated`／`TestEveryPackageIsInTheLayerTable`／`TestLowerLayersDoNotImportSurfaces` 任何一条红 → STOP（探针已证这几项在给定改动下为绿，红说明改错了）。
- 搬移测试文件时必须改断言、改生产代码、或改目标文件里已有代码才能编译 → STOP，报告。
- **`tui → subscription` 这条同层边依赖 plans/446 拥有的 `pkg/tui/setup.go:27`**：落地前先 `grep -n 'pkg/subscription"' pkg/tui/setup.go`。若该 import 已不存在，`TestSameLayerEdgesAreEnumerated` 会因「列了但不存在的边」红——此时**同步删掉 `sameLayerEdges` 里的 `"tui": {"subscription"}`**，不要反过来加 import。
- **与 plans/446 的次序**：446 改 `pkg/llm`、`pkg/config`、`pkg/gateway/models_api.go`、`pkg/tui/setup.go`，会再次改动 graph.json。446 先落地 → Step 6 的比对基线换成 446 落地后的 HEAD；446 后落地 → 446 的执行者必须重跑 `scripts/package-graph.sh` 并带上 graph.json，否则 CI 的 `Verify package graph` 立刻又红。
- 全量套件出现 in-scope 之外的红（例如 `pkg/llm`、`pkg/config`、`pkg/tui/setup*`、`frontend`）→ 报告，不修。
- 另一会话的未提交改动出现在 in-scope 文件里 → STOP，先问清归属。

## Maintenance notes

- **加包的闸门变了**：以后 `pkg/` 下新增包必须做三件事——在 `packageLayer` 登记层级（否则 `TestEveryPackageIsInTheLayerTable` 红）；与同层包互相 import 时在 `sameLayerEdges` 登记（双向校验，删掉依赖后必须同步删边）；在 `fanOutBudgets` 补一条预算或显式说明豁免（没有测试强制，但棘轮只覆盖已登记的包）。`architecture`、`testutil` 之外的豁免要写进 `nonDomainPackages` 并注明理由。
- **不再有包数／每包生产文件数上限**：可见性靠 `scripts/manifest-report.sh`（从 `graph.json` 输出包数、LOC、fan-in／fan-out），压力靠 `doc.go` 与评审。包变成 grab bag 不会再有机械红灯，这是本次裁决的已知代价。
- `TestLowerLayersDoNotImportSurfaces` 改成遍历 `packageLayer` 之后，失败信息里点名的包取决于 map 顺序（不确定）；与文件内其它遍历 map 的守卫一致，仅记录。
- **后续可做（不在本计划）**：给 `pkg/appserver`、`pkg/subscription` 补 `fanOutBudgets`；`pkg/subscription` import `pkg/process` 的层级味道（它本不该知道 composition root）。
- `graph.json` 在基线上已缺 `pkg/appserver` 并落后多笔提交；本计划重新生成后，CI 的 `Verify package graph` 才会绿。**任何后续改动 `pkg/...` 导入或包结构的计划都必须重跑 `scripts/package-graph.sh`。**

## Implementation Status

**Verdict: APPROVE**（评审方＝tech lead，2026-12-06；执行者 `alibaba/deepseek-v4.1-flash-1017`，一轮完成、零修订轮）

- **Worktree / 分支**：`.worktrees/447-architecture-guards-without-magic-caps`，分支 `447-architecture-guards-without-magic-caps`，基点 `58433926`，执行者提交 `f3078ae5`（单提交）。未 push、未合并——合并由 owner 决定。
- **落地内容**：Step 0–7 全部完成。删 `maxPackageCount`／`TestPackagesStayUnderThirtyProductionFiles`／`maxProductionFilesPerPackage`；`packageLayer` 登记 `subscription`、`appserver`＝5；`sameLayerEdges` 加三条 Layer 5 边；新增 `TestEveryPackageIsInTheLayerTable`＋`nonDomainPackages`；`TestLowerLayersDoNotImportSurfaces` 改为从 `packageLayer` 推导；`pkg/appserver/doc.go` 承接包注释；6 个测试文件原样归位（15 个测试）；5 处文档/脚本措辞；`graph.json` 由脚本重新生成。

**评审方亲自复跑的判据（worktree 内，未改动任何文件）**

| 判据 | 结果 |
| --- | --- |
| 1. 三个已删标识符 grep 计数 | 0 |
| 2. `"subscription": 5`／`"appserver": 5`、三条同层边、新守卫、`"agent", "assembly"` 手写名单 | 两处命中／三条在位／守卫在位／手写名单 0 命中 |
| 3. `go test -tags fts5 ./pkg/architecture -count=1 -v` | 52 PASS／0 FAIL |
| 4. `gofmt -l cmd pkg third_party plugins`／`go vet -tags fts5 ./...`／五个包单跑／全量 `./... -timeout 30m` | 无输出／exit 0／gateway 13.6s、lsp 42.3s、run 48.9s、tui 232.2s、appserver 5.2s 全 ok／exit 0、40 个 ok 包、零 FAIL |
| 5. 范围 | `git diff --stat 58433926..HEAD` 21 个文件全部在 in-scope 表内；工作树干净 |
| 6. graph.json 语义比对 | `packages 35 -> 36 added ['appserver']`、`edges added` 恰 6 条 appserver 边、`edges removed []`、`fan_in changed` 恰 gateway/lsp/memory/process/state/turn 各 +1、`loc-only drift` 17 项；重跑 `scripts/package-graph.sh` 与提交版逐字节相同（未手工编辑） |

**评审方另做的核验**

- 搬移的 15 个测试逐符号比对基线：全部逐字相同，唯一差异是计划要求的 `toolpkg.NewState` → `tool.NewState`；replay 三个之上多了一段 3 行归属注释（计划要求「各留一行说明」，多写两行无害）。
- overlay 反证（`/tmp`，worktree 未动）：删 `"subscription": 5` → `TestEveryPackageIsInTheLayerTable` 与 `TestSameLayerEdgesAreEnumerated` 两条红；删 `"peer": 1` → 只有登记守卫红，`TestLowerLayersDoNotImportSurfaces` 仍绿——与计划 Test plan 写的一致。
- `tui → subscription` 依赖的 `pkg/tui/setup.go:27` import 仍在（STOP 未触发）。

**偏差与说明**

1. 计划写「不 commit、不 push」；owner 的 hand-off 指令覆盖它，执行者在自己的分支上提交了 `f3078ae5`（未碰 dev、未 push）。
2. **计划缺陷（Step 5 验证自相矛盾）**：计划要求把 `FOREBRAIN.md:164` 改成 `at least 2 production files per package`，又要求 `grep 'production files per package'` 无输出——该短语在新措辞里仍在。执行者按计划给定的替换文本执行并如实上报；上限措辞（`at most 30/34/20 production`、`production-file count`）已全部消失。判据不受影响（Done criteria 未含这条 grep）。
3. 执行者两次用 `gofmt -w` 修正自己写入的对齐／尾换行；`third_party/` 与 `pkg/gateway/dist` 是从主 checkout 拷进 worktree 的 gitignored 产物，不在提交里。
4. 范围外的观察：`pkg/tool TestProcessWaitDeltasCarryTheActionAndCommand` 在执行者第一次全量跑里红过一次（隔离跑与第二次全量跑、评审方全量跑均绿）——全量负载下的既有 flake，未修改。

**合并时必须做的一件事**

执行 worktree 基于 `58433926`，而 dev 之后已前进到 `ae74023e`（plans/448 落地，改了 `pkg/agent/*` 与 `pkg/run/peer_tools*.go` 的生产 LOC）。本计划提交的 `graph.json` 是在 `58433926` 上生成的，**合并后必须在 dev 上再跑一次 `scripts/package-graph.sh` 并提交 graph.json**，否则 CI 的 `Verify package graph` 会红。448 新增的 `pkg/agent/history_lock_{unix,windows}.go` 各两个下划线，不触发文件名守卫。

**未做／后续**：`fanOutBudgets` 仍未给 `appserver`／`subscription` 条目；`pkg/subscription` import `pkg/process` 的层级味道未动。

**合并与清理（owner 授权，2026-12-06）**

- 合并前 dev 已前进到 `ae74023e`（plans/448）。分支在 worktree 里 `git rebase dev`（零冲突）→ 在新基上重跑 `scripts/package-graph.sh` 并 `commit --amend` 进同一提交（`f3078ae5` → `a930f763` → **`4477e41a`**）。
- 相对 dev 的 fixture 做语义比对：36 包、6 条 appserver 新边、0 删除、6 处 `fan_in` +1、17 项纯 LOC 漂移（448 改的 `pkg/agent`／`pkg/run` LOC 并入其中两项）。因此**合并后不需要再重跑 package-graph.sh**。
- rebase 后的门禁：`gofmt` 空、`go vet -tags fts5 ./...` exit 0、`pkg/architecture` 52 PASS／0 FAIL；全量第一次 exit 1——`pkg/process TestPeerServiceFollowsTheCCDirectory` 的 `t.TempDir` 清理竞态（`peers_test.go:388: unlinkat …/cc-sessions: directory not empty`），隔离跑 3/3 PASS、第二次全量 exit 0、40 包 ok 零 FAIL。`pkg/process` 不在本计划范围，未修改。
- ff-only 落 dev：合并前核对「主树脏文件」与「ff 会改的文件」零交集，他人 WIP（`pkg/run/compaction*.go`、`plans/*`、`.forebrain/skills/.versions/run-forebrain/manifest.json`、`.forebrain/skills/.drafts/`）全部原样保留。
- 清理：worktree `.worktrees/447-architecture-guards-without-magic-caps` 与分支 `447-architecture-guards-without-magic-caps` 已删除。评审遗留的三个 detached worktree `.worktrees/plan-review-*`（各 254M）随后经 owner 授权一并删除；`git worktree list` 现在只剩主树。
- 未 push。
