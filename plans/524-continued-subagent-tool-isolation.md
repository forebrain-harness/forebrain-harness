# 续跑子代理不得重新获得子代理派发工具

## Status

- **Priority**: P1 · **Effort**: S · **Risk**: MED
- **Planned at**: dev `a83c4d576e1dde98d63cfece72c9dba109722f68`，2026-12-17
- **Depends on**: 无
- **Execution**: 在独立 worktree 分支实施并提交；主树不提交、不合并，merge 由 owner 决定。
- **Independent review**: qoqo/Kimi-K3.1-Pro max 独立红→绿复现后 APPROVE；唯一非阻塞建议（显式 build + 全新 dump 目录）已折入 Step 6。
- **Parallel-session coordination**: 与后续 525（退役 one-shot、所有子代理始终可续跑）按 **524 → 525** worktree+rebase 串行，525 从 524 的 `470959b3` 接续。525 不改 `subagentRecordContext`；实际新增的 524 测试夹具不含 `HistoryEntry.Continuable`，删除该字段无需再适配本测试。

## Owner contract

任何类型的 subagent 都不能派发 subagent，只允许“主代理 → 子代理”两层。必须从源头保证子代理的模型请求不包含 `subagent_*`，让子代理不知道存在这类工具，从而不产生嵌套调用和失败重试。

明确不加新的直接调用守卫、拒绝分支、错误兜底、重试或提示词约束；现有守卫原样保留，但不能把“调用后报错”当作本需求的修复。

## 已复现缺陷与根因

### 真机复现

使用 `run-forebrain` skill 的现有 `subagent-limit` fake-provider 场景，设置 `FAKE_SUBAGENT_DISPATCH=send`，让后台子代理在 usage-limit 后自动续跑；`FAKE_DUMP_DIR` 保存每个真实请求。当前基线实测：

```text
SUBAGENT-LIMIT answered after the reset
request-0002.json subagent_tools=<none>
request-0005.json subagent_tools=subagent_run,subagent_fanout,subagent_send,subagent_list,subagent_status,subagent_wait,subagent_continue,subagent_close
```

即首次执行正确，自动续跑后全部 8 个派发/管理工具重新出现在请求里。这直接解释子代理为什么会尝试派发孙代理。

### 因果链

1. 首次派发经 `pkg/run/subagent.go` 的 `subagentExecContext`，其中有：

   ```go
   hostCtx = tool.WithSubagentRun(hostCtx, true)
   ```

   所以首次请求的既有列表过滤器 `dropSubagentManagementTools` 正常生效。

2. 工具续跑 `continueSubagentRecord` 与自动续跑 `startSubagentContinuation` 都经 `subagentRecordContext` 从历史记录重建子代理身份。当前函数恢复 fork/type/model/session/root 等字段，却从主代理调用上下文直接开始：

   ```go
   hostCtx := withoutExplicitSkills(ctx)
   ```

   全文没有恢复 `WithSubagentRun`。

3. `dropSubagentManagementTools` 的既有入口是：

   ```go
   if !tool.IsSubagentRunFromContext(ctx) || len(tools) == 0 {
       return tools
   }
   ```

   标记在续跑重建时丢失，因此请求过滤器原样返回 `subagent_*`。这不是提示词问题，也不是需要再加一个调用后守卫的问题。

4. 同一函数同时服务 typed、自定义 typed 与 fork 记录；在同一处恢复标记即可覆盖三者的续跑。执行中的 interrupt-to-send / pause 后续 attempt 继承已标记的执行上下文，不是另一条缺口。

### 已排除的解释

- **首次派发过滤器坏了**：否；真机首次请求为 `<none>`，且 `subagentExecContext` 已设置标记。
- **需要在 `RunSubagentSupervised` 再加一个守卫**：否；生产调用由 `executeSubagent` 进入，缺陷在进入它之前的续跑上下文重建处已产生。本计划不改 `pkg/process/worker_cli.go`。
- **给每个内置类型分别加禁派表项**：否；会复制同一规则，也覆盖不了 fork/自定义和未来的续跑路径。根因是共享身份字段没有被重建。
- **旧测试证明嵌套是受支持需求**：否；`TestNestedTypedDispatchPersistsCleanly` 直接调用低层 supervisor、绕过真实执行上下文，并明确以嵌套成功为期望，与当前 owner 契约冲突，必须改写。

## Approach（单点根因修复）

只改 `pkg/run/subagent.go` 的 `subagentRecordContext` 开头：

```go
// Rebuilding a child's context must not turn it back into the primary agent:
// the request tool filter keys on this marker before the model sees any tools.
hostCtx := tool.WithSubagentRun(withoutExplicitSkills(ctx), true)
```

用它替换当前的 `hostCtx := withoutExplicitSkills(ctx)`。不移动首次派发已有标记，不新增第二套过滤逻辑，不改任何守卫或错误文案。

这样现有两条请求过滤入口——`typedSubagentToolFilterLLM.Execute` 与 `effectiveToolsForContext`——都会在 LLM 请求前调用既有 `dropSubagentManagementTools`，从工具列表源头删除整个 `subagent_*` 家族。

## Scope

仅允许：

- `pkg/run/subagent.go`
- `pkg/run/subagent_test.go`
- `pkg/process/worker_cli_test.go`（只替换已过时的嵌套成功测试）
- `plans/README.md`（索引，仅 reviewer 维护，executor 不改）

明确不改：`pkg/process/worker_cli.go`、`pkg/tool/*`、任何 guard/error/retry、系统提示词、工具 schema/注册开关、TUI/web/VS Code、状态库与公共 API。

## Steps

### 1. Drift check 与基线

```bash
git rev-parse HEAD
git diff a83c4d576e1dde98d63cfece72c9dba109722f68 -- \
  pkg/run/subagent.go pkg/run/subagent_test.go pkg/process/worker_cli_test.go
```

预期 HEAD 为该基线或后续提交；scoped diff 在开工时若不为空，先核对内容。上述三个函数的当前代码摘录不匹配是 STOP；仅行号变化不是 STOP。确认没有其他 agent 正在编辑这三份文件。

fresh worktree 只复用主树已取回的可再生构建依赖，不在验证期间重新下载：

```bash
MAIN="$(git worktree list | sed -n '1s/ .*//p')"
mkdir -p third_party
for name in libtokenizers pdfium; do
  if [ ! -e "third_party/$name" ]; then ln -s "$MAIN/third_party/$name" "third_party/$name"; fi
done
if [ ! -e pkg/gateway/dist ]; then ln -s "$MAIN/pkg/gateway/dist" pkg/gateway/dist; fi
```

这些均为 gitignored 接线，不得提交；目标缺失则 STOP 并报告。

### 2. 先加真实红测：续跑后的列表不含派发工具

在 `pkg/run/subagent_test.go` 的现有一层规则测试附近新增：

```go
func TestContinuedSubagentDoesNotSeeSubagentTools(t *testing.T)
```

复用本文件现有 `ctxCaptureSubagentExecutor`、`subagentsEnabledConfig`、`subagentManagementToolNamesForTest`、`mustSubagentStubTool`，不要新增 mock 框架。表格覆盖：

- `AgentKind:"typed", AgentType:"general-purpose", RuntimeKind:"typed_subagent", DefSource:"built-in"`
- `AgentKind:"typed", AgentType:"repo-scout", RuntimeKind:"typed_subagent", DefSource:"custom"`
- `AgentKind:"fork", AgentType:"fork", RuntimeKind:"fork_subagent", DefSource:"parent"`

每行用 `continueSubagentRecord` 真正跑一次续跑，executor 捕获实际执行 context；输入工具列表为 `read_file` + 既有 8 个 `subagent_*` stub，调用生产函数 `dropSubagentManagementTools(captured, tools)`，断言结果只剩 `read_file`。测试不调用守卫、不制造工具失败。

在生产代码未改时运行：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run \
  -run '^TestContinuedSubagentDoesNotSeeSubagentTools$' -count=1
```

必须红。当前实测三种类型都失败，典型输出：

```text
continued child tool list = read_file,subagent_run,subagent_fanout,subagent_send,subagent_status,subagent_wait,subagent_continue,subagent_close,subagent_list, want only read_file
```

若测试不红，STOP，不得修改断言来迁就实现。

### 3. 替换过时的嵌套成功测试

在 `pkg/process/worker_cli_test.go` 将 `TestNestedTypedDispatchPersistsCleanly` 整体替换为：

```go
func TestTypedSubagentFirstRequestHidesSubagentTools(t *testing.T)
```

沿用该文件现有 `envWithScriptedLLM`、`birthWorkerSession` 测试模式和 imports：

- fake provider 只返回一次普通文本 `outer answer`，不脚本化任何嵌套工具调用。
- 调用 `RunSubagentSupervised` 时显式提供真实执行边界已有的 `tool.WithSubagentType(..., "general-purpose")` 与 `tool.WithSubagentRun(..., true)`；低层 supervisor 测试不能再用“不带身份的主上下文”模拟子代理。
- 断言只发生一次 provider 请求、一次成功完成，无工具失败/重试。
- 解码该请求的 `tools[].function.name`；任何 `strings.HasPrefix(name, "subagent_")` 都令测试失败，同时断言 `read_file` 仍存在，防止用“清空全部工具”假修复。

此测试钉住真实 wire 契约；步骤 2 才是本次缺陷的红→绿承重测试。

### 4. 实施单点修复

按 Approach 修改 `subagentRecordContext`，然后运行：

```bash
gofmt -w pkg/run/subagent.go pkg/run/subagent_test.go pkg/process/worker_cli_test.go
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run ./pkg/process \
  -run '^(TestContinuedSubagentDoesNotSeeSubagentTools|TestTypedSubagentFirstRequestHidesSubagentTools)$' -count=1
```

预期两包均 `ok`，步骤 2 的三个子测试全部转绿。

### 5. 相关回归与静态检查

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run \
  -run 'TestContinuedSubagentDoesNotSeeSubagentTools|TestSubagentToolsRefuseInsideSubagentRuns|TestSubagentToolListHidesManagementTools|TestPrepareSubagentRefusedFromSubagentRun|TestContinueSubagent' -count=1
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process \
  -run 'TestTypedSubagentFirstRequestHidesSubagentTools|TestTypedSubagentFirstRequestIsUnchangedByPersistence|TestApprovalResumeDoesNotRewriteTheSubagentPrompt' -count=1
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 -race ./pkg/run \
  -run 'TestContinuedSubagentDoesNotSeeSubagentTools|TestSubagentToolListHidesManagementTools' -count=1
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run ./pkg/process -count=1
CGO_ENABLED=1 go vet -tags fts5 ./pkg/run ./pkg/process
gofmt -l pkg/run/subagent.go pkg/run/subagent_test.go pkg/process/worker_cli_test.go
```

预期全部 exit 0，gofmt 无输出。若整包出现失败，先与未改基线对照并诊断；不得通过放宽旧断言消除失败。

### 6. 真机验收：首次与自动续跑都不暴露工具

使用 `run-forebrain` skill，独立 `FOREBRAIN_RUN_WORK` / `FOREBRAIN_RUN_SESSION` / `FOREBRAIN_RUN_PORT`，隔离 HOME，禁止真实付费模型。改代码后必须重新 build，不能复用旧二进制。

核心场景：

```bash
export FOREBRAIN_RUN_WORK="$(mktemp -d "${TMPDIR:-/tmp}/fb-524-nested.XXXXXX")"
export FOREBRAIN_RUN_SESSION=fb-524-nested
export FOREBRAIN_RUN_PORT=8796
D="$MAIN/.forebrain/skills/.versions/run-forebrain/v2/driver.sh"
# 从 executor worktree 构建；driver start 复用这个二进制，不构建主树。
CGO_ENABLED=1 go build -tags fts5 -o "$FOREBRAIN_RUN_WORK/forebrain" ./cmd/forebrain
scripts/install-dictionary.sh "$FOREBRAIN_RUN_WORK"
scripts/install-assets.sh "$FOREBRAIN_RUN_WORK"
ENABLE_SUBAGENT=1 FAKE_SUBAGENT_DISPATCH=send FAKE_LIMIT_SECONDS=2 \
  FAKE_DUMP_DIR="$FOREBRAIN_RUN_WORK/dump" \
  "$D" start subagent-limit 'continued answer'
"$D" submit 'start the probe'
```

有界等待 `$FOREBRAIN_RUN_WORK/provider.log` 出现 `SUBAGENT-LIMIT answered after the reset`（最多 20 秒，失败即 STOP，不留无限等待），然后解析 `dump/request-*.json`：

- 找 system 内容含 `You are a general-purpose subagent` 的请求；必须至少观察到首次与续跑两条。
- 每条提取 `tools[].function.name`，断言没有任何 `subagent_` 前缀。
- 预期首次和续跑都打印 `subagent_tools=<none>`；出现任何一个工具即 FAIL。
- 最后 `"$D" stop`，不读取或修改真实 `~/.forebrain`。

规划阶段已用同一真机场景对单点修复做 overlay 验证，结果为：

```text
request-0002.json subagent_tools=<none>
request-0005.json subagent_tools=<none>
PASS: initial and continued child requests expose no subagent tools
```

执行后必须在实际工作树改动上重新取得同等证据。

## Non-functional requirements

- **首次成功率 / UX**：正常子代理请求不再包含可派发孙代理的工具，因此不会诱发这类失败调用；不新增错误卡或重试。
- **Latency**：只在续跑上下文重建时增加一次既有 `context.WithValue`；没有额外 LLM/DB/网络调用，也不在每次按键或流式 hot path 工作。
- **Resources**：不新增 goroutine、锁、句柄、定时器或持久数据。
- **Robustness**：不改变取消、审批、续跑和并发语义；测试继续覆盖 typed/custom/fork。
- **Maintainability**：身份仍由现有 `WithSubagentRun` 表示，过滤仍由现有 `dropSubagentManagementTools` 负责；只修复 record-context 重建遗漏，无第二套规则。

## Done criteria

- [ ] 新续跑回归在未改生产代码时三种类型都红，单点修复后都绿。
- [ ] 真实 provider 请求测试证明 `subagent_*` 为零且 `read_file` 保留；成功路径只有一次普通模型请求，无工具失败。
- [ ] 真机首次与自动续跑请求均不含 `subagent_*`，自动续跑确实完成。
- [ ] 生产 diff 只有 `subagentRecordContext` 恢复既有标记；没有新增 guard、错误兜底、重试、提示词或工具注册分支。
- [ ] 所有 Commands 通过；diff 仅限 Scope，未碰其他 agent 的 TUI 文件。
- [ ] 旧“嵌套派发成功”测试不再存在，新增测试不能通过删除过滤断言来转绿。

## STOP conditions

- 步骤 2 在当前基线不红，或实际失败原因与本文因果链不一致。
- 需要修改 `pkg/process/worker_cli.go`、工具守卫、提示词、schema 或 surface 才能满足请求。
- 修复后任何首次/续跑子代理请求仍暴露 `subagent_*`。
- 为通过测试而增加直接调用拒绝、错误兜底、重试，或放宽既有测试。
- scoped 内容出现他人未协调改动，或同一验证连续两轮仍不收敛。

## Maintenance notes

未来新增子代理续跑/恢复入口时，必须复用 `subagentRecordContext` 或同等完整地恢复子代理身份；不得只恢复 model/type 而遗漏 `WithSubagentRun`。审查重点是每次模型请求的实际工具表，而不是事后的拒绝文本。无 schema、配置或 UI 后续工作。

## Implementation Status

- **Verdict**: **APPROVE**（2026-12-17）。计划各任务均完成；唯一未转绿项是下面单列的预存在 `pkg/process` 挂起，当前/基线对照证明与 524 无关。
- **Executor**: alibaba/deepseek-v4.1-flash-1017；基线 `a83c4d57`，提交 `470959b3 fix(subagent): a continued child keeps its identity, so it never sees subagent tools`。owner 随后指示合并并清理：已 ff-only 合入主树 `dev@470959b3`，合并后 tree `b9de7a6c` 与已评审提交完全相同；worktree `.worktrees/exec-524-continued-tools` 与同名分支均已删除，未 push。相同代码未重复运行已通过的检查。
- **实现**: `subagentRecordContext` 在重建入口恢复既有 `WithSubagentRun`；没有新增 guard、错误兜底、重试、提示词或注册分支。新增 typed built-in / typed custom / fork 的真实续跑工具表回归；旧 `TestNestedTypedDispatchPersistsCleanly` 已替换为真实请求工具表测试。新测试夹具不含 `Continuable` 字段，525 删除该字段无需再适配此测试。
- **Scope**: `git diff --stat a83c4d57..HEAD` 恰为 3 文件 +136/−35：`pkg/run/subagent.go`、`pkg/run/subagent_test.go`、`pkg/process/worker_cli_test.go`；生产文件仅第一项。`git diff --check`、worktree `git status --porcelain` 均干净。fresh-worktree 的 `third_party/{libtokenizers,pdfium}` 与 `pkg/gateway/dist` 软链均为未提交的 gitignored 接线。
- **Reviewer 独立红→绿**: 用 overlay 只把 `pkg/run/subagent.go` 换回 `a83c4d57`，保留新增测试，`TestContinuedSubagentDoesNotSeeSubagentTools` 的 built-in/custom/fork 三个子测试全部 FAIL，均列出 `read_file` + 全部 8 个 `subagent_*`；恢复正常实现后，两个新测试所在 `./pkg/run ./pkg/process` 聚焦命令均 exit 0。
- **Reviewer 聚焦与静态检查**: 524 的 run/process focused sets 全部 exit 0；run race set `ok`（1.729s）；`go vet -tags fts5 ./pkg/run ./pkg/process` exit 0；三份 scoped 文件 gofmt 无输出。
- **Reviewer 整包**: `pkg/run` 全包 `ok`（48.376s）；`pkg/process` 排除下述预存在用例后全包 `ok`（59.171s）。未过滤的 `pkg/process` 不能宣称通过：`TestFailedTypedSubagentKeepsWhatItDid` 挂起。reviewer 分别以当前实现和 baseline-subagent overlay 跑同一单测、同为 `-timeout 30s`，两边都 `panic: test timed out`，栈均经 `streamRetryLLM.Execute` → `run.networkRetryLLM.Execute` → 该测试。此为预存在网络重试问题，524 未修改、未跳过仓库内测试，也不在本计划扩修。
- **Reviewer 真机**: 从 executor worktree 重新 build，使用独立隔离 HOME/tmux/port 8797 跑 `subagent-limit` + `FAKE_SUBAGENT_DISPATCH=send`；日志实际到达 `SUBAGENT-LIMIT answered after the reset`。请求转储中首次 `request-0002.json` 与自动续跑 `request-0005.json` 均为 `child subagent_tools=<none> read_file=True`；同时观察到主代理请求仍携带该家族，证明解析有正对照。真实 TUI 验收 PASS，隔离实例已停止。
- **偏差/遗留**: 无实现偏差；仅有上述预存在整包挂起。无 schema、配置、surface 或后续 524 工作。
