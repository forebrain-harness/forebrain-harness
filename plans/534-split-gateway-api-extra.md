# Plan 534: 按 API 面拆开 gateway 的 10,338 行巨文件，函数体一字不改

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
> **Drift check (run first)**: 基线是
> `1cec849d1a090429140ddbbfad421dbda2182030`。先在仓库根目录运行完整 WIP/目标门，
> 输出必须为空且 11 个目标文件都必须尚不存在；若 `approval_test.go` 或任一目标已有
> 另一 agent 的 WIP，先停下并确认其已合入 dev，不得 stash、覆盖或把旧基线重新写回：
>
> ```bash
> git status --porcelain -- pkg/gateway/api_extra.go pkg/gateway/api_extra_test.go pkg/gateway/approval_test.go pkg/gateway/{api_routes,api_extra_approvals,api_extra_workspace,api_extra_sessions,api_extra_subagents,api_extra_skills,api_extra_settings,api_extra_projects,api_extra_helpers,api_extra_lsp,api_extra_tasks}.go
> for path in pkg/gateway/{api_routes,api_extra_approvals,api_extra_workspace,api_extra_sessions,api_extra_subagents,api_extra_skills,api_extra_settings,api_extra_projects,api_extra_helpers,api_extra_lsp,api_extra_tasks}.go; do
>   test ! -e "$path" || { echo "target already exists: $path"; exit 1; }
> done
> ```
>
> 再跑 `git ls-files --error-unmatch pkg/gateway/api_extra.go pkg/gateway/api_extra_test.go pkg/gateway/approval_test.go pkg/architecture/cache_test.go`，
> 以及 `git diff --stat 1cec849d1a090429140ddbbfad421dbda2182030 -- pkg/gateway/api_extra.go pkg/gateway/api_extra_test.go pkg/gateway/approval_test.go pkg/architecture/cache_test.go`。
> 行号漂移不算，只核对下列内容锚：
>
> ```bash
> grep -c '^func ' pkg/gateway/api_extra.go                                                       # 基线实测 287；当前实测 287
> grep -c '^func (s \*Server) AttachExtraRoutes(routes Routes) {' pkg/gateway/api_extra.go          # 基线/当前均 1
> grep -c '^func (s \*Server) handleActionsAnswer(w http.ResponseWriter, r \*http.Request) {' pkg/gateway/api_extra.go # 基线/当前均 1
> grep -c '^func (s \*Server) handleActionsDeny(w http.ResponseWriter, r \*http.Request) {' pkg/gateway/api_extra.go   # 基线/当前均 1
> grep -c '^func (s \*Server) handleSettings(w http.ResponseWriter, r \*http.Request) {' pkg/gateway/api_extra.go      # 基线/当前均 1
> grep -c '^var settingsFieldList = \[\]settingsField{' pkg/gateway/api_extra.go                    # 基线/当前均 1
> grep -c '^func (s \*Server) handleProjectLSPConsent(w http.ResponseWriter, r \*http.Request) {' pkg/gateway/api_extra.go # 基线/当前均 1
> grep -c '"gateway": {current: 19, target: 6}' pkg/architecture/cache_test.go                     # 基线/当前均 1
> ```
>
> 任一锚为 0 或函数总数变化就 STOP；若只是位置移动而内容仍相同，继续。
> `git diff --stat` 非空本身不 STOP（并行改动可能已经合并），但必须重读
> Current state 摘录；摘录内容改变就 STOP。执行时从**当前源文件**移动声明，
> 绝不能用 `git show` 的旧文本覆盖已合并修正。

## Status

- **Priority**: P3
- **Effort**: L（11 个目标文件、287 个函数；工作量在逐面移动、逐面编译与测试，不在设计）
- **Risk**: HIGH（审批、项目、设置、批任务和 LSP 都经这里注册；漏移动一个声明或改错 import 会同时影响多个面）
- **Depends on**: `plans/532-gateway-approval-answer-deny-tests.md`（先落审批 answer/deny 测试网）
- **Category**: tech-debt（F23）
- **Planned at**: commit `1cec849d`（dev），2026-12-18。下文行号、规模和摘录均指完整基线 `1cec849d1a090429140ddbbfad421dbda2182030`，不是未提交 WIP。

## Why this matters

`pkg/gateway/api_extra.go` 把路由注册、会话、审批、技能、项目、批任务、LSP、设置等面塞在同一个 10,338 行文件里，287 个函数使评审、冲突解决和按面回归都变成全文件搜索。这里又是并行开发热点；任何改动都会与无关 API 面争用同一文件。拆分后每个面有明确归属，编译与测试可以逐面进行；本计划不改变路由、响应、时序或任何函数签名。

## Current state

### 文件规模与路由入口

基线 `pkg/gateway/api_extra.go` 实测 **10,338 行、287 个 `^func ` 声明**。`api_extra.go:42-47`：

```go
func (s *Server) AttachExtraRoutes(routes Routes) {
	if s != nil {
		s.approvalRecovery.Do(func() { go s.recoverResolvedApprovalWaits() })
	}
	api := routes.Group("/api")
	api.Post("/auth/session", s.handleWebSessionCreate)
```

所有 handler 仍在同一个 `gateway` 包内，因此拆分不需要改调用方、导出名称或方法 receiver。

审批 answer/deny 目前分别在 `api_extra.go:4488` 与 `:5086`。answer 开头（`:4488-4504`）：

```go
func (s *Server) handleActionsAnswer(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	if s.Actions == nil {
		http.Error(w, "actions disabled", http.StatusServiceUnavailable)
		return
	}
	id := ParamsFromContext(r.Context()).ByName("id")
	if strings.TrimSpace(id) == "" {
		http.NotFound(w, r)
		return
	}
	var ans state.AskAnswer
	if err := json.NewDecoder(r.Body).Decode(&ans); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
```

deny 开头（`:5086-5099`）使用同样的 POST、`Actions` 和 route id 检查。**基线没有 answer/deny 的完整权限路径测试网**；`plans/README.md:76` 的 F21 明确要求它先于 F23。532 的新增测试归属 `pkg/gateway/approval_test.go`，不是 `api_extra_test.go`。执行时 532 必须已 DONE 并合入 dev，且该文件同时具有：直接 handler 级 answer/deny 测试；从 `NewRestServer`＋`AttachExtraRoutes` 进入的真实路由测试；以及经 `forwardRunOpToActionOwner` 到真实 owner HTTP chain、用 owner 内部端点观测证明 forwarding 的 answer/deny 测试。只有 helper/手注 route params 或共享 DB 终态断言不算网。基线树中 532 计划尚不存在，因此执行时若文件、测试或上述任一覆盖层级缺失，都必须 STOP。

### 分组清单（完整覆盖 287 个函数）

下列区间只用于在基线上解释归属；执行时按首个/末个符号和当前内容定位，不按旧行号机械切片。每个声明都带上紧邻的 doc comment；关联的 `type`、const block、var block 与 `init()` 跟随所属面移动。

| 目标文件 | 基线来源区间 | 函数数 | 顶层 type 数 | 内容边界与职责 |
|---|---:|---:|---:|---|
| `api_routes.go` | 42–479 | 1 | 0 | `AttachExtraRoutes`；路由注册保持原顺序 |
| `api_extra_approvals.go` | 480–551；4372–5456；8434–8840 | 32 | 10 | `recoverResolvedApprovalWaits` 至 `propagateProjectPermissionUpdate`；审批恢复、actions、plan review、approval defaults、preset 与项目权限 |
| `api_extra_workspace.go` | 552–1439 | 26 | 3 | `handleWorkspaceTree` 至 `handleFileText`；workspace、模型发现、slash/tools、权限查询与文件 |
| `api_extra_sessions.go` | 1440–3405 | 43 | 11 | `createSessionWithBirth` 至 `compactResultBody`；会话、模型选择、消息、peers、事件、plan/todo 与 compact |
| `api_extra_subagents.go` | 3406–4371 | 32 | 2 | `writeSubagentViewError` 至 `handleRunEvents`；subagent 视图、输入/暂停/预算、rewind、run 列表 |
| `api_extra_skills.go` | 5457–6092 | 34 | 0 | `handleSkillsList` 至 `skillLifecyclePhaseMessage`；技能 CRUD、安装与进度通知 |
| `api_extra_settings.go` | 6093–7165；9447–10338 | 66 | 12 | `handleWorkerInternalEvent` 至 `missingColonSyntax`；config/channels/hooks/cron/heartbeat 与 settings schema/patch/YAML 诊断 |
| `api_extra_projects.go` | 7166–8433 | 31 | 3 | `projectPayload` 至 `handleProjectRuleFile`；项目、项目会话、批任务入口、rules 与 cron preview |
| `api_extra_helpers.go` | 8841–8893 | 4 | 0 | `pathParam`、`writeJSON`、`writeJSONStatus`、`copyTaskInputs`；仅既有包内 helper |
| `api_extra_lsp.go` | 8894–9297 | 13 | 1 | `lspControlFor` 至 `handleProjectLSPConsent`；LSP snapshot/action/recommendation/consent |
| `api_extra_tasks.go` | 9298–9446 | 5 | 0 | `taskPageWindow` 至 `handleTaskOne`；task list/read |
| **合计** | **42–10338 无缺口** | **287** | **42** | package/import 块不移动，最后删除空壳原文件 |

### import 与架构预算

基线 `api_extra.go:3-40` 的 import 包括标准库、14 个内部包（`agent`、`assembly`、`channel`、`config`、`event`、`llm`、`memory`、`process`、`run`、`safety`、`skill`、`state`、`tool`、`turn`）和 `gopkg.in/yaml.v3`。拆成同包文件后，每个新文件只保留自己用到的 import，但**包级 import 并集必须逐项不变**。

`pkg/architecture/cache_test.go:249-252` 实测：

```go
	"tui": {current: 20, target: 6},
	// 18 → 19 with plan 265: the models page drives pkg/subscription's registry
	// (the sign-ins) instead of spelling them out itself.
	"gateway": {current: 19, target: 6},
```

因此 gateway 的包级 fan-out 必须仍为 19；增多或减少都说明移动有误，STOP。审计登记的“cache_test.go:246”在该基线上只是注释行，真正的预算条目是 `:252`。

## Approach

1. **先串行、后移动。** 确认 532 已合并，`api_extra.go`、`approval_test.go` 与所有待创建目标均无 WIP，且目标文件尚不存在。先保存包级 import 集合和 architecture FAIL 名单，作为改动前基线。
2. **只做声明级剪切。** 从当前 `api_extra.go` 把完整声明（含 doc comment 和关联常量）移到表中目标文件；不改函数体、签名、receiver、路由顺序、错误文案、注释内容或测试。不得顺手改名、拆函数、合并 helper。
3. **同包、同 import 并集。** 新文件均为 `package gateway`；只裁剪各文件 import。不要引入 `goimports`、新依赖、新平台分支或新定时器。
4. **每面立即验证。** 每面移动后先 `go build ./pkg/gateway`，再跑该面的既有测试；审批面跑整个 gateway 包，以确保 532 的 answer/deny 测试全部执行。
5. **最后删除空壳。** 所有声明离开后才删除 `api_extra.go`，跑完整测试、import 并集对比和 architecture 无新增 FAIL 判据。纯移动不需要 `scripts/package-graph.sh`。

## Files to change

> **修订 2026-12-19（architecture 命名守卫）**：删除 `api_extra.go` 后 `api_extra_test.go` 会失去同名生产文件配对（`TestTestFilesCorrespondToProductionFiles`），且新生产文件名必须 ≤2 个下划线（含 `.go` 前 stem）。因此首面文件命名为 `pkg/gateway/api_routes.go`（1 函数），同时把 `pkg/gateway/api_extra_test.go` 仅做 `git mv` 为 `pkg/gateway/api_routes_test.go`（内容逐字节不变，不修改任何测试）；其余 `api_extra_*.go` stem 均为 2 个下划线，合规。不改 `pkg/architecture/cache_test.go`。

| 文件 | 改动 |
|---|---|
| `pkg/gateway/api_extra.go` | 所有声明移出后删除；不得保留转发包装或第二份实现 |
| `pkg/gateway/api_routes.go` | 新建；路由注册，1 个函数（原拟名 `api_routes.go` 作废） |
| `pkg/gateway/api_routes_test.go` | 由 `pkg/gateway/api_extra_test.go` 纯 `git mv`，内容逐字节不变（配对 `api_routes.go`，满足 architecture 守卫） |
| `pkg/gateway/api_extra_approvals.go` | 新建；审批面，32 个函数及关联声明 |
| `pkg/gateway/api_extra_workspace.go` | 新建；workspace/discovery/files 面，26 个函数及关联声明 |
| `pkg/gateway/api_extra_sessions.go` | 新建；会话面，43 个函数及关联声明 |
| `pkg/gateway/api_extra_subagents.go` | 新建；subagent/rewind/run 面，32 个函数及关联声明 |
| `pkg/gateway/api_extra_skills.go` | 新建；技能面，34 个函数及关联声明 |
| `pkg/gateway/api_extra_settings.go` | 新建；config/settings 面，66 个函数及关联声明 |
| `pkg/gateway/api_extra_projects.go` | 新建；项目/批入口/rules 面，31 个函数及关联声明 |
| `pkg/gateway/api_extra_helpers.go` | 新建；4 个既有包内 helper |
| `pkg/gateway/api_extra_lsp.go` | 新建；LSP 面，13 个函数及关联声明 |
| `pkg/gateway/api_extra_tasks.go` | 新建；task 面，5 个函数 |

**不改（内容）**：`pkg/gateway/approval_test.go`（532 的 handler、真实路由和 owner-forwarding 测试网，本计划只运行）、`pkg/gateway/api_extra_test.go` 的测试内容（仅 `git mv` 为 `api_routes_test.go`）、其他 gateway 文件、前端、`pkg/architecture/cache_test.go`、任何函数体或签名、`go.mod`/`go.sum`。若编译要求修改其中任何测试内容，STOP。

## Verification

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export PLAN_TMP="$(mktemp -d)"

# 改动前保存包级 import 并集与 4 个预存 architecture FAIL。
go list -tags fts5 -f '{{join .Imports "\n"}}' ./pkg/gateway | sort -u > "$PLAN_TMP/gateway-imports.before"
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 > "$PLAN_TMP/arch.before.out" 2>&1 || true
grep -E '^\s*--- FAIL' "$PLAN_TMP/arch.before.out" | sort > "$PLAN_TMP/arch.before"
wc -l < "$PLAN_TMP/arch.before"    # 期望 4；否则 STOP

# 每面都跑（相关 -run 见 Steps）：
CGO_ENABLED=1 go build -tags fts5 ./pkg/gateway
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -count=1 -run '<该面的测试表达式>'

# 最终强制门：
gofmt -l cmd pkg third_party plugins        # 必须空
CGO_ENABLED=1 go vet -tags fts5 ./...       # 必须静默
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -count=1

go list -tags fts5 -f '{{join .Imports "\n"}}' ./pkg/gateway | sort -u > "$PLAN_TMP/gateway-imports.after"
diff -u "$PLAN_TMP/gateway-imports.before" "$PLAN_TMP/gateway-imports.after"   # 必须无输出
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 > "$PLAN_TMP/arch.after.out" 2>&1 || true
grep -E '^\s*--- FAIL' "$PLAN_TMP/arch.after.out" | sort > "$PLAN_TMP/arch.after"
comm -13 "$PLAN_TMP/arch.before" "$PLAN_TMP/arch.after"   # 必须无输出：没有新增 FAIL
```

`|| true` 只用于预期非零的 architecture 预存失败；若输出含编译错误、panic 或测试未运行，不能用 FAIL 名单对比掩盖，必须 STOP。import 并集不变，因此**不重跑** `scripts/package-graph.sh`，也不更新 `graph.json`。

## Steps

### Step 1 — 串行闸门、532 测试网与改动前基线

确认 `plans/532-gateway-approval-answer-deny-tests.md` 已存在且 DONE；从当前 `pkg/gateway/approval_test.go` 核对并记录七类测试到 `$PLAN_TMP/approval-tests.txt`：`TestHTTPActionsAnswerSubmitsAskAnswer`、`TestHTTPActionsDenyRecordsReason`、所有权/未知 id/并发测试，以及 `TestHTTPActionsAnswerAndDenyThroughRegisteredRoutes` 和 `TestHTTPActionsAnswerAndDenyForwardToOwningReplica`。逐个人工确认前一类直接覆盖 handler，后两者分别从 `AttachExtraRoutes` 真实路由进入、经 `forwardRunOpToActionOwner` 到达 owner 且有内部端点观测；不能只按测试名放行。运行本文件 Verification 的 import/architecture 基线命令。

**Verify**：

```bash
# 必须空；任何一个目标已存在都 STOP，不能覆盖他人文件。
git status --porcelain -- pkg/gateway/api_extra.go pkg/gateway/api_extra_test.go pkg/gateway/approval_test.go pkg/gateway/{api_routes,api_extra_approvals,api_extra_workspace,api_extra_sessions,api_extra_subagents,api_extra_skills,api_extra_settings,api_extra_projects,api_extra_helpers,api_extra_lsp,api_extra_tasks}.go
for path in pkg/gateway/{api_routes,api_extra_approvals,api_extra_workspace,api_extra_sessions,api_extra_subagents,api_extra_skills,api_extra_settings,api_extra_projects,api_extra_helpers,api_extra_lsp,api_extra_tasks}.go; do
  test ! -e "$path" || { echo "target already exists: $path"; exit 1; }
done
for test_name in TestHTTPActionsAnswerSubmitsAskAnswer TestHTTPActionsDenyRecordsReason TestHTTPActionsAnswerAndDenyThroughRegisteredRoutes TestHTTPActionsAnswerAndDenyForwardToOwningReplica TestHTTPActionsAnswerAndDenyRejectAnotherPrimaryAgentsAction TestHTTPActionsAnswerAndDenyRejectUnknownID TestConcurrentHTTPActionsAnswerAndDenyHaveOneWinner; do
  grep -c "^func ${test_name}" pkg/gateway/approval_test.go   # 每项期望 1
done
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -count=1 -run 'TestHTTPActions|TestConcurrentHTTPActions' -v
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -count=1
```

期望七个测试各存在一次、聚焦测试和整个 gateway 包均通过；若 532 缺失、任一覆盖层级缺失、目标文件已存在或基线红，STOP，不做拆分。

### Step 2 — 移动包内 helper 与路由注册

把 `pathParam`、`writeJSON`、`writeJSONStatus`、`copyTaskInputs` 移入 `api_extra_helpers.go`；把 `AttachExtraRoutes` 整体移入 `api_routes.go`；把 `api_extra_test.go` 用 `git mv` 改名为 `api_routes_test.go`（内容零改动）。路由语句顺序和 `approvalRecovery.Do` 的位置逐字保留。

**Verify**：

```bash
CGO_ENABLED=1 go build -tags fts5 ./pkg/gateway
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -count=1 -run 'TestHTTPActionsAnswerAndDenyThroughRegisteredRoutes|TestHTTPActionsAnswerAndDenyForwardToOwningReplica|TestWorkspaceTreeListsOneLevelDirectoriesFirst|TestChatSessionsAreFilteredByPurpose'
```

期望 build 成功且四个测试 PASS：前两者立即证明移动 `AttachExtraRoutes` 后真实 answer/deny 路由与 owner-forwarding 仍有 characterization 网，后两者检查其它既有路由。

### Step 3 — 移动 workspace/discovery/files 面

按表移动当前 `handleWorkspaceTree` 至 `handleFileText` 的 26 个函数及 3 个 type、关联 const/var；包括模型发现、slash/tools、权限查询与上传/下载/parse/text。不要修改 `modelsDiscoveryTimeout`。

**Verify**：

```bash
CGO_ENABLED=1 go build -tags fts5 ./pkg/gateway
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -count=1 -run 'TestWorkspaceTree|TestWorkspaceSnippet|TestHandleModelsList|TestFileUploadBelongsToAnOwnedSession|TestPermissionRules'
```

期望 build 成功、匹配测试全部 PASS。

### Step 4 — 移动会话面

移动 `createSessionWithBirth` 至 `compactResultBody` 的 43 个函数与关联声明，包括 peers、消息事件、plan/todo、session model 和 compact；不要把下一面的 subagent 声明带入。

**Verify**：

```bash
CGO_ENABLED=1 go build -tags fts5 ./pkg/gateway
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -count=1 -run 'TestChatSessions|TestChatSession|TestChatMessages|TestHandlePeers|TestSessionPeersHeld|TestSessionPlan|TestSessionCostSummary'
```

期望 build 成功、所有匹配测试 PASS。

### Step 5 — 移动 subagent/rewind/run 面

移动 `writeSubagentViewError` 至 `handleRunEvents` 的 32 个函数与 2 个 type；`compactResultBody` 已属于上一文件，不重复复制。

**Verify**：

```bash
CGO_ENABLED=1 go build -tags fts5 ./pkg/gateway
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -count=1 -run 'TestSubagent|TestRunSubagents|TestRunEvents|TestSessionInterruptSend'
```

期望 build 成功、所有匹配测试 PASS。

### Step 6 — 移动审批面并跑完整测试网

移动三组当前声明：审批恢复、`handleActions` 至 `resumeGatewayRun`、approval defaults/preset/project permission，共 32 个函数与 10 个 type。保留 `dispatchGatewayResume` var 和 `gatewayResumeState` 等关联声明。answer/deny 函数体尤其不得改一个 token。

**Verify**：

```bash
CGO_ENABLED=1 go build -tags fts5 ./pkg/gateway
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -count=1
```

期望整个包 PASS；这比只跑 `-run` 多付出的时间是本高风险面的强制测试网。

### Step 7 — 移动技能面

移动 `handleSkillsList` 至 `skillLifecyclePhaseMessage` 的 34 个函数，连同 lifecycle task/notify 的关联声明；不要复制到 settings 文件。

**Verify**：

```bash
CGO_ENABLED=1 go build -tags fts5 ./pkg/gateway
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -count=1 -run 'TestSkillsList|TestProjectScopedSkills'
```

期望 build 成功、匹配测试 PASS。

### Step 8 — 移动 config/settings 面

移动两组共 66 个函数与 12 个 type：worker internal event/config/channels/hooks/cron/heartbeat，以及 settings schema/reflection/patch/YAML syntax。`settingsFieldList`、`settingsResolvedField`、相关 var block 和唯一 `init()` 必须一起移动；不得修改 secret mask 或任何凭据值。

**Verify**：

```bash
CGO_ENABLED=1 go build -tags fts5 ./pkg/gateway
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -count=1 -run 'TestConfigFile|TestConfigEndpoint|TestChannels|TestCron|TestHeartbeat|TestSettings'
```

期望 build 成功、匹配测试 PASS，输出不打印任何秘密值。

### Step 9 — 移动项目/批入口/rules 面

移动 `projectPayload` 至 `handleProjectRuleFile` 的 31 个函数与 3 个 type，包括 `agentRuleFiles`、project/batch const block 和 cron preview。`pathParam` 等公共 helper 已在 Step 2，不复制。

**Verify**：

```bash
CGO_ENABLED=1 go build -tags fts5 ./pkg/gateway
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -count=1 -run 'TestProjects|TestProject|TestBatchProject|TestRuleFile'
```

期望 build 成功、匹配测试 PASS。

### Step 10 — 移动 LSP 面

移动 `lspControlFor` 至 `handleProjectLSPConsent` 的 13 个函数、`lspServerPage` 和关联声明；不要改控制接口或 consent 校验。

**Verify**：

```bash
CGO_ENABLED=1 go build -tags fts5 ./pkg/gateway
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -count=1 -run 'TestLSP|TestProjectLSP'
```

期望 build 成功、匹配测试 PASS。

### Step 11 — 移动 task 面并删除空壳原文件

移动 `taskPageWindow` 至 `handleTaskOne` 的 5 个函数。确认原文件只剩 package/import 和空白后删除 `api_extra.go`；若仍有任何声明，回到分组表找漏项，不得直接删除。

**Verify**：

```bash
CGO_ENABLED=1 go build -tags fts5 ./pkg/gateway
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -count=1 -run 'TestTaskReadEndpoints|TestProjectTaskNotifyValidation|TestBatchProjectSessionCreate'
find pkg/gateway -maxdepth 1 -name 'api_extra_*.go' ! -name '*_test.go' -exec grep -h '^func ' {} + | wc -l   # 期望 287
test ! -e pkg/gateway/api_extra.go
```

期望 build/test PASS、函数总数 287、原文件不存在。

### Step 12 — 全套验证与索引

运行 Verification 的最终强制门，检查 `git diff` 只有文件移动和各文件 import 裁剪；随后把本计划索引行更新为 DONE（若 reviewer 维护索引则跳过）。

**Verify**：

```bash
gofmt -l cmd pkg third_party plugins
CGO_ENABLED=1 go vet -tags fts5 ./...
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -count=1
diff -u "$PLAN_TMP/gateway-imports.before" "$PLAN_TMP/gateway-imports.after"
comm -13 "$PLAN_TMP/arch.before" "$PLAN_TMP/arch.after"
```

期望 gofmt 空、vet 静默、测试 PASS、三个对比均无输出。

## Test plan

| 测试 | 文件 | 钉住什么 | 本计划是否新增 |
|---|---|---|---|
| 532 的 handler 级 answer/deny、所有权、未知 id 与并发测试 | `pkg/gateway/approval_test.go` | handler 权限、reply/resume、持久化和竞争行为不变 | 否；532 必须先落，Step 1/6 执行 |
| `TestHTTPActionsAnswerAndDenyThroughRegisteredRoutes`、`TestHTTPActionsAnswerAndDenyForwardToOwningReplica` | `pkg/gateway/approval_test.go` | 真实 `AttachExtraRoutes` 路由及 `forwardRunOpToActionOwner` owner HTTP chain 不变 | 否；Step 1、移动路由后的 Step 2、Step 6 都执行 |
| `TestWorkspaceTree*`、`TestHandleModelsList*`、`TestFileUploadBelongsToAnOwnedSession` | 同上 | workspace/discovery/files 路由仍可用 | 否 |
| `TestChatSession*`、`TestChatMessages*`、`TestSessionPlan*` | 同上 | 会话与事件面不丢 handler | 否 |
| `TestActionPlanReview*`、`TestApprovalDefaultGetPut`、`TestSessionPreset*` | 同上 | 审批与 preset 声明完整移动 | 否 |
| `TestProjects*`、`TestBatchProject*`、`TestTaskReadEndpoints` | 同上 | 项目、批任务和 task 路由不变 | 否 |
| `TestLSP*`、`TestProjectLSP*`、`TestSettings*` | 同上 | LSP 与 settings 面不变 | 否 |
| `pkg/architecture` | `pkg/architecture/cache_test.go` | gateway fan-out 不变化；无新增 FAIL | 否；只允许原 4 个 FAIL |

本计划是零行为变更的文件移动，**没有红→绿测试，也不应为了制造红→绿而改生产代码**。判据是每面编译+相关测试、最终全包测试、287 个函数守恒、import 并集不变。

## Done criteria

```bash
# 1. 原文件消失，11 个目标文件存在。
test ! -e pkg/gateway/api_extra.go
ls pkg/gateway/{api_routes,api_extra_approvals,api_extra_workspace,api_extra_sessions,api_extra_subagents,api_extra_skills,api_extra_settings,api_extra_projects,api_extra_helpers,api_extra_lsp,api_extra_tasks}.go

# 2. 声明数量守恒，answer/deny 与路由入口各只有一份。
find pkg/gateway -maxdepth 1 -name 'api_extra_*.go' ! -name '*_test.go' -exec grep -h '^func ' {} + | wc -l   # 287
grep -R -c '^func (s \*Server) AttachExtraRoutes(routes Routes) {' pkg/gateway/api_extra_*.go | grep -c ':1$'    # 1
grep -R -c '^func (s \*Server) handleActionsAnswer' pkg/gateway/api_extra_*.go | grep -c ':1$'                    # 1
grep -R -c '^func (s \*Server) handleActionsDeny' pkg/gateway/api_extra_*.go | grep -c ':1$'                      # 1

# 3. 包级 import 不变，gateway 预算仍是 19。
diff -u "$PLAN_TMP/gateway-imports.before" "$PLAN_TMP/gateway-imports.after"
grep -c '"gateway": {current: 19, target: 6}' pkg/architecture/cache_test.go   # 1
comm -13 "$PLAN_TMP/arch.before" "$PLAN_TMP/arch.after"                        # 空

# 4. 格式、vet、完整 gateway 测试。
gofmt -l cmd pkg third_party plugins
CGO_ENABLED=1 go vet -tags fts5 ./...
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -count=1

# 5. 范围检查：只应有原文件删除和 11 个新文件；cache_test.go 不应修改。
git status --porcelain -- pkg/gateway pkg/architecture
```

所有命令必须满足注释中的期望值；reviewer 还必须逐 hunk 确认没有函数体/签名编辑。`plans/README.md` 状态更新按 Executor instructions 处理。

## STOP conditions

1. 532 文件仍不存在、未 DONE，或 `pkg/gateway/approval_test.go` 缺少 handler 级、真实 `AttachExtraRoutes` 路由级、owner-forwarding 级任一 answer/deny 测试；手注 route params 或仅看共享 DB 终态不算替代。
2. `api_extra.go`、`approval_test.go` 或任一待创建目标有未提交 WIP，或目标文件在开工前已经存在；不得与另一 agent 并行编辑、覆盖或复用该文件。
3. 任一 drift 内容锚为 0、函数总数不是 287，或 Current state 摘录内容改变。
4. 某个移动需要修改函数体、签名、receiver、路由注册顺序、测试或 out-of-scope 文件才能编译。
5. 每面 build/测试出现新失败；不要先移动下一面再集中修。
6. 包级 import 并集发生任何增删，或 gateway fan-out 不再是 19；变少也 STOP，因为纯移动不应改变依赖。
7. `pkg/architecture` 出现新增 FAIL，或输出含编译错误/panic。
8. 原文件准备删除时仍有声明，或新文件合计函数数不是 287。
9. 发现需要新增平台分支、定时器、依赖、包装层或 public API 才能完成“纯移动”。
10. 两次合理修正后同一验证仍失败；保留现场并汇报，不扩大改动。

## Maintenance

- 新 gateway handler 应进入对应 API 面文件，不再新建 `api_extra.go` 或把无关声明塞进 `api_extra_helpers.go`。helpers 文件只保留真正跨面的既有小 helper；新增 helper 优先归属使用它的面。
- 路由注册仍集中在 `api_routes.go`。新增/调整路由时，reviewer 应检查注册顺序和所属面文件，避免同名 handler 两份实现。
- settings 的 `init()` 与 `settingsFieldList` 是同一面初始化语义；后续修改 settings schema 时二者必须继续同文件、同初始化顺序。
- 审批 answer/deny 的测试网是长期护栏，不是拆分时的一次性工具。修改审批 handler、resume 或权限判断前必须先运行完整 `pkg/gateway` 测试。
- 本计划刻意不合并近似 helper、不重排路由、不改错误文案，也不降低 gateway fan-out 预算；那些都是需要另行论证的后续工作。

## Implementation Status

**VERDICT: APPROVE**（advisor 只派发与复核，2026-12-19；2 轮：首轮因 architecture 命名守卫 STOP 后修订）。**已 rebase 后 ff-only 合入 dev `9c91bc8e`，worktree 与同名分支已删除，未 push**。

- **Worktree/分支**: `.worktrees/exec-534-split-gateway-api-extra`，分支 `exec-534-split-gateway-api-extra`；已删除。
- **Commit**: `9c91bc8e` refactor(gateway): split api_extra.go into one file per API face（13 文件：删除 `api_extra.go`，新增 `api_routes.go` + 10 个 `api_extra_*.go`，`api_extra_test.go` 纯 R100 改名为 `api_routes_test.go`）。
- **修订（2026-12-19）**: `api_routes.go` 替代原拟 `api_extra_routes.go`；`api_extra_test.go` 内容逐字节不变地 `git mv` 为 `api_routes_test.go`，满足 `TestFileNamesHaveAtMostTwoUnderscores` 与 `TestTestFilesCorrespondToProductionFiles`。
- **评审亲跑**: 287 函数/42 type/349 顶层声明与基线逐字节比对 0 mismatch；gofmt 空、vet 静默；architecture 守卫测试 PASS、FAIL 名单与 before 相同（仅环境性缺 dist）；聚焦 `TestHTTPActions|TestConcurrentHTTPActions` ok；全包 `pkg/gateway` 仅 3 条基线既有 `TestParseSlashCommand*` 失败；529 `handleChannels`、b4a24e26 改动与 `approval_test.go` 保持原样。
