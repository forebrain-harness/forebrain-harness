# Plan 528: 禁止 agent 可写的 local settings 自授 sandbox bypass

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
> **Drift check (run first)**: `git ls-files --error-unmatch
> pkg/safety/runtime.go pkg/safety/permission_types.go pkg/safety/engine.go
> pkg/safety/store.go pkg/safety/engine_test.go pkg/safety/shell_test.go
> pkg/safety/permission_rules_test.go pkg/run/runner.go pkg/run/permissions_test.go
> pkg/run/orchestration_llm_test.go pkg/tool/permissions.go
> pkg/tool/shell_tool.go pkg/tool/shell_output_test.go
> pkg/gateway/approval_test.go pkg/tui/chat_session_test.go` 成功后，跑
> `git diff --stat 1cec849d1a090429140ddbbfad421dbda2182030 -- <这些文件>` 与
> `git status --porcelain -- <这些文件>`。基线之后 `chat_session_test.go` 已有
> 其它改动，diff 非空本身不是 STOP。逐个比对内容锚；**行号漂移不算，内容不一致
> 才算 STOP**：
>
> ```bash
> grep -c 'return filepath.Join(root, "state", "permissions", "local_settings.json"), true' pkg/safety/runtime.go # 实测 1
> grep -c 'func MayWidenSandbox(src PermissionSource) bool {' pkg/safety/permission_types.go                     # 实测 1
> grep -c 'case SourceSession, SourceLocalSettings:' pkg/safety/permission_types.go                              # 实测 2（MayPermit + MayWidenSandbox）
> grep -c 'return rule != nil && rule.Value.BypassSandbox && MayWidenSandbox(rule.Source)' pkg/safety/engine.go # 实测 1
> grep -c 'if !MayPermit(src) || !MayWidenSandbox(src) {' pkg/safety/store.go                                    # 实测 1
> grep -c 'if !exitPlanMode && (!forceToolApproval || decision.Matched != nil) {' pkg/run/runner.go              # 实测 1
> grep -c 'func TestMayWidenSandboxIsAWhitelist' pkg/safety/engine_test.go                                       # 实测 1
> grep -c 'func TestEngineCompoundShellAllowAllClausesCovered' pkg/safety/engine_test.go                         # 实测 1
> grep -c 'func TestEngineProjectRuleCannotGrantSandboxBypass' pkg/safety/engine_test.go                         # 实测 1
> grep -c 'func TestEngineAllowRuleSandboxBypassSurvivesEarlierMatchingRule' pkg/safety/shell_test.go            # 实测 1
> grep -c 'func TestEngineKnownSafeClauseDoesNotDefeatAllowRule' pkg/safety/shell_test.go                        # 实测 1
> grep -c 'func TestSnapshotGrantsShellSandboxBypassHonoursRememberedPrefix' pkg/safety/permission_rules_test.go # 实测 1
> grep -c 'func TestSnapshotGrantsShellSandboxBypassRefusesNonWideningSource' pkg/safety/permission_rules_test.go # 实测 1
> grep -c 'func TestSnapshotGrantsShellSandboxBypassCoversCompoundCommands' pkg/safety/permission_rules_test.go  # 实测 1
> grep -c 'func TestExactCommandRuleAuthorizesOnlyThatCommand' pkg/safety/permission_rules_test.go               # 实测 1
> grep -c 'func (e \*Engine) evaluateShellCompoundAllow' pkg/safety/engine.go                                    # 实测 1
> grep -c 'payload\["sandbox_permissions"\] = string(safety.SandboxPermissionsWithAdditionalPermissions)' pkg/tool/shell_tool.go # 实测 2
> grep -c 'func TestForcedSandboxEscalationAllowsPersistedPrefixRule' pkg/run/orchestration_llm_test.go          # 实测 1
> grep -c 'func TestSandboxEscalationDoesNotRepromptForARememberedPrefix' pkg/run/orchestration_llm_test.go      # 实测 1
> grep -c 'func TestSandboxEscalationDoesNotRepromptForARememberedExactCommand' pkg/run/orchestration_llm_test.go # 实测 1
> grep -c 'func TestRewrittenShellCommandMatchesTheRememberedRule' pkg/run/orchestration_llm_test.go             # 实测 1
> grep -c 'func TestRememberedRuleAppliesOnTheFirstAttemptWithASandbox' pkg/run/orchestration_llm_test.go        # 实测 1
> grep -c 'func TestRememberedPrefixApprovalRunsTheCommandUnsandboxed' pkg/tool/shell_output_test.go             # 实测 1
> grep -c 'func TestGatewayExecPolicyDecisionOnlyAppliesProposedAmendment' pkg/gateway/approval_test.go          # 实测 1
> grep -c 'func TestGatewayRememberDecisionPersistsTheExactCommand' pkg/gateway/approval_test.go                 # 实测 1
> grep -c 'func TestCommandPermissionPrefixesPersistAsTokenArrays' pkg/run/permissions_test.go                   # 实测 1
> grep -c 'func TestCharacterizationApprovalRememberToLocalSettings' pkg/tui/chat_session_test.go                # 实测 1
> grep -c 'func TestAgentWrittenLocalSettingsCannotGrantSandboxBypass' pkg/run/permissions_test.go               # 实测 0
> ```
>
> 最后的 0 是本计划尚未落地的证据；若非 0，STOP 并汇报，避免重复实现。

## Status

- **Priority**: P1
- **Effort**: M——生产策略改动很小，但必须修正所有曾把 local bypass 当成有效能力的
  测试，且不能误伤 local allow/deny/ask。
- **Risk**: HIGH——涉及 sandbox 的最终执行边界，且调查发现普通 engine 之外还有
  snapshot 与 forced-escalation 两条同类路径。
- **Depends on**: none
- **Category**: security
- **Planned at**: commit `1cec849d`（dev），2026-12-18
- **Confidence**: MED——下述路径、来源与调用关系均已逐行核实，但 advisor 本轮遵守只读
  限制，未运行会写 scratch 文件的端到端复现。Step 1 必须先以真实 `write_file` 证明
  「写入 → LoadFromDisk → simple/compound 的 engine/snapshot 生效 → 两种 forced widening
  都被既有规则吞掉」；复现结果决定是否继续，不能把静态阅读当作已完成的 exploit 验证。

## Why this matters

`local_settings.json` 位于 agent 自己可写的 workspace，却被当成可直接放宽 sandbox 的
operator 来源。模型只需写一条带 `bypass_sandbox` 的 allow 规则，下一次 agent load 就会
把它装入权限 store；普通 shell 和 shell 自己的 snapshot 复核都可能因此离开 sandbox。
修复后，local settings 仍能持久化 allow/deny/ask，但其 `bypass_sandbox` 位永远不能扩大
执行权限；只有 operator 控制的 session 来源可以 widening。

## Current state

### 1. local settings 就在 agent workspace 内

`pkg/safety/runtime.go:237-261` 的 `destinationPath` 原文：

```go
func destinationPath(dst PermissionDestination, paths Paths) (string, bool) {
	switch dst {
	case DestinationLocalSettings:
		root := strings.TrimSpace(paths.WorkspaceRoot)
		if root == "" {
			// Same fallback the pre-R3 Runner.workspaceRoot() applied before
			// calling this: an empty WorkspaceRoot still resolves under Home,
			// it is not "no local settings destination" the way an absent
			// project is for DestinationProjectSettings below.
			root = filepath.Join(strings.TrimSpace(paths.Home), "workspace")
		}
		if root == "" {
			return "", false
		}
		return filepath.Join(root, "state", "permissions", "local_settings.json"), true
	case DestinationProjectSettings:
		root := trustedProjectRoot(paths)
		if root == "" {
			return "", false
		}
		return filepath.Join(root, ".forebrain", "safety.json"), true
	default:
		return "", false
	}
}
```

`pkg/tool/file_tools.go:1075-1079` 暴露真实 `write_file` 工具；`:1184-1188` 在通过门禁后
创建父目录并原子写入。`pkg/run/orchestration_llm_test.go:1585-1596` 的既有
`TestEditInsideWorkspaceNeedsNoApproval` 证明 workspace 内文件修改可以无审批执行。因此不能
把这个文件视为 operator-only 输入。

### 2. allow 与 sandbox widening 是两个独立权限位

`pkg/safety/permission_types.go:64-97` 同时存在两个白名单：

```go
// MayPermit reports whether rules from src can permit an action at all, i.e.
// carry the allow behavior.
//
// A source that cannot permit may still restrict: deny and ask are honoured
// from every source. This is what makes a project's committed rules safe to
// load — a repository can declare what is forbidden or must be confirmed for
// everyone working in it, but it can never decide that something is routine on
// someone else's machine. Permitting stays with the operator.
func MayPermit(src PermissionSource) bool {
	switch src {
	case SourceSession, SourceLocalSettings:
		return true
	default:
		return false
	}
}

// MayWidenSandbox reports whether rules from src are allowed to widen what the
// sandbox permits — lifting it for a command, or opening network egress.
//
// This is a whitelist on purpose. Only sources the operator controls directly
// qualify: a project's rules are committed to a repository, so honouring a
// widening from them would let any repository the operator trusted escalate
// itself the moment it is checked out. Narrowing is unrestricted — a deny from
// any source is always honoured — and a new source added later cannot widen
// anything until it is listed here deliberately.
func MayWidenSandbox(src PermissionSource) bool {
	switch src {
	case SourceSession, SourceLocalSettings:
		return true
	default:
		return false
	}
}
```

本计划只改第二个。`MayPermit` 必须保留 SourceLocalSettings，否则会把普通的持久化 allow
也一并删除，超出 finding。

`pkg/safety/runtime.go:346-410` 的 `LoadFromDisk` 每次 agent load 都重读 local/project
目的地，并用 `store.ReplaceRules(src, b, rules)` 装载。`:403-409` 只会对不允许 permit 的
来源丢弃 allow；local 因 MayPermit=true 会完整进入 store，包括 `BypassSandbox`。
`pkg/run/runner.go:1294-1301` 明确每次 load 都调用 `LoadFromDisk`。

### 3. 普通 engine 与 shell snapshot 都认可 local bypass

`pkg/safety/engine.go:123-125` 在 allow match 时把 `grantsSandboxBypass(r)` 写入 Decision；
`:271-276` 原文：

```go
func grantsSandboxBypass(rule *PermissionRule) bool {
	return rule != nil && rule.Value.BypassSandbox && MayWidenSandbox(rule.Source)
}
```

`pkg/safety/store.go:828-843` 的 snapshot 路径独立遍历规则，但也调用同一白名单：

```go
func snapshotAllowsShellCommandWithBypass(snap Snapshot, command string) bool {
	for _, src := range sourcePriority {
		if !MayPermit(src) || !MayWidenSandbox(src) {
			continue
		}
		for _, rule := range snap.Rules[src][BehaviorAllow] {
			if !rule.BypassSandbox {
				continue
			}
			if ruleMatchesForBehavior(rule, "Bash", command, BehaviorAllow) {
				return true
			}
		}
	}
	return false
}
```

`pkg/tool/shell_tool.go:151-162` 在 middleware 的 context 位没有到达时，会直接调用
`SnapshotGrantsShellSandboxBypass` 并把请求改成 `require_escalated`。所以只改 engine 返回
值并不能封住实际执行路径。

### 4. 调查发现第三条同类路径：forced escalation 可被任意 matched allow 吞掉

`pkg/run/runner.go:574-588` 的 `actionHook` 在 allow 分支使用：

```go
	case safety.BehaviorAllow:
		if !exitPlanMode && (!forceToolApproval || decision.Matched != nil) {
			if isRequestPermissions {
				tool.CapturePolicyApprovalReason(ctx, requestPermissionsApprovalExemptionReason(decision))
			}
			return "", false, nil
		}
```

即使把 local 从 MayWidenSandbox 删除，显式 `require_escalated` 仍会因
`decision.Matched != nil` 而返回「无需 pending approval」。这是原 finding 没列出的同类
路径，必须纳入修复与复现，不能只修普通 shell。

同时，`pkg/run/orchestration_llm_test.go:1060-1074` 的
`TestForcedSandboxEscalationAllowsPersistedPrefixRule` 故意让 **SourceSession** 的 allow
即使不带 bypass 也回答 forced escalation。故 actionHook 应按 `Matched.Source` 是否
MayWidenSandbox 判断，不能改成要求 `Decision.BypassSandbox=true`，否则会误伤这个既有
operator-session 合约。

`pkg/tool/shell_tool.go:210-242` 对任何非 use_default 请求计算 `requestedBypass` 并进入审批；
`:973-1003` 进一步证明 `with_additional_permissions` 不是假设路径：目录写入与网络拒绝都会
生成该值，并经 `hook(..., "shell", payload)` 回到同一个 actionHook。因此 forced 表必须同时
覆盖 `require_escalated` 与 `with_additional_permissions`，不能只验证 host escalation。

`pkg/safety/engine.go:521-563` 的 compound 路径逐分句调用 `firstAllowMatch`，只有每个非
known-safe 分句都有 allow 才返回 `compound_shell_all_clauses_allowed`；累计 bypass 初值为
true，任一分句的 `grantsSandboxBypass=false` 就把它清成 false。故真实写入复现必须加入
「全分句都被 local bypass 规则覆盖」的 compound 反例；同时保留 SourceSession compound
正例，证明修复没有把正常的 operator widening 一并删掉。

### 5. 旧测试明确钉住了当前不安全行为

`pkg/safety/engine_test.go:697-703` 把 local bypass 称为「operator's own agent settings」并
要求它生效；`pkg/safety/shell_test.go:18-31`、
`pkg/safety/permission_rules_test.go:2037-2053` 也分别覆盖 engine/snapshot 的 local bypass。
`pkg/run/permissions_test.go:671-703` 要求 local prefix 在 reload 后仍 BypassSandbox=true。
这些不是可以保留不动的新旧兼容测试，而是必须按新安全契约更新的旧断言。

现有写入/校验协议不需要改变：`PermissionRuleValue.BypassSandbox` 和 local JSON 中的
`bypass_sandbox` 可以继续表示规则携带的历史/请求位；是否产生权限由来源在执行边界决定。
这与 project settings 可以含该位却不能 widening 的既有模型一致。

## Approach

1. `MayWidenSandbox` 只保留 `SourceSession`；`SourceLocalSettings` 与
   `SourceProjectSettings` 一样不得 widening。`MayPermit` 原样保留 local/session。
   这样 `grantsSandboxBypass`、compound shell 和 snapshot 复核会同时拒绝 local bypass，
   不需要第二套规则清洗或来源类型。
2. `actionHook` 只在 payload 显式请求 `require_escalated` 或
   `with_additional_permissions` 时复核 matched source 是否 MayWidenSandbox；其它 forced
   原因（例如 dangerous-shell 但 `use_default`）仍沿用原来的 matched allow 规则。
   SourceSession 的既有行为保留；local matched allow 不再能替 operator 回答 sandbox
   widening。显式 deny、full-access/YOLO、ApprovedActionID 的既有优先级不动。
3. 不移动文件、不改 JSON、不清空规则、不改 `ProposedCommandApprovalRules` 或
   `ValidateApprovalUpdateForAction`。local 的普通 allow 仍匹配并返回 BehaviorAllow，
   只是 `BypassSandbox=false`；deny/ask 仍按现有优先级生效。
4. 更新注释与旧测试：通用 widening 机制的正测试改用 SourceSession，以免因 local 被禁而
   「错误原因转绿」；专门测试 local 文件的用例保留 local，改断言 allow 有效、bypass 无效。
5. 不新增平台分支、定时器、防御性兜底、新 PermissionSource 或新存储层。修复点就是来源
   策略与 forced-escalation 的同一来源复核。

虽无形式依赖，实际执行建议先落 plan 526；若尚未落，本计划每条 go test 仍必须像下文一样
显式使用 scratch FOREBRAIN_HOME。

## Files to change

| 文件 | 改动 |
|---|---|
| `pkg/safety/permission_types.go` | 从 `MayWidenSandbox` 移除 SourceLocalSettings；注释明确 local 可 permit/narrow、不可 widen |
| `pkg/run/runner.go` | 仅显式 sandbox widening 要求 MayWidenSandbox 的 matched source；非扩权 forced allow 不变 |
| `pkg/safety/runtime.go` | 只更新「persisted bypass 可在以后扩权」的过时注释；路径、加载、JSON 不变 |
| `pkg/safety/store.go` | 更新 snapshot 注释，说明 widening 仅由 operator session 来源产生 |
| `pkg/tool/permissions.go` | 更新 persistent command 注释，不再承诺 local bypass 有效；校验协议不变 |
| `pkg/tool/shell_tool.go` | 更新 snapshot 应用注释，不再把 persisted local 位称为有效扩权 |
| `pkg/safety/engine_test.go` | 白名单与 engine 测试分类改为 session 正例/local 反例 |
| `pkg/safety/shell_test.go` | compound/known-safe 的通用 bypass 正例改用 SourceSession |
| `pkg/safety/permission_rules_test.go` | snapshot 正例改用真实 session snapshot；增加 local 拒绝断言；新增 session compound 的 engine+snapshot 双正例 |
| `pkg/run/permissions_test.go` | 真实 write_file → LoadFromDisk 红绿复现覆盖 simple/compound 的 engine+snapshot 反例；更新 local reload 断言 |
| `pkg/run/orchestration_llm_test.go` | prefix/exact × require/with_additional 四格表驱动复现均须 pending；其它 local bypass 断言改为 false |
| `pkg/tool/shell_output_test.go` | local shell 不再自动 escalated；SourceSession 正例仍 escalated |
| `pkg/gateway/approval_test.go` | local persistent shell 仍 allow，但不再断言 BypassSandbox=true |
| `pkg/tui/chat_session_test.go` | local surface 断言改为 sandboxed allow；characterization 第二次调用改走 use_default 验证普通记住能力 |

**不改**：`pkg/safety/engine.go` 的判定逻辑（它已正确调用白名单）、`destinationPath`、
权限文件格式、审批 decision 名称、full-access/YOLO、一次性 operator approval replay。

## Verification

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
gofmt -l cmd pkg third_party plugins        # 必须空
CGO_ENABLED=1 go vet -tags fts5 ./...       # 必须静默
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 \
  ./pkg/safety ./pkg/run ./pkg/tool ./pkg/gateway ./pkg/tui -count=1

# 改动前已由 Step 1 保存 /tmp/arch-528-before.txt；判据是无新增 FAIL。
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 2>&1 \
  | grep -E '^\s*--- FAIL' | sort > /tmp/arch-528-after.txt
diff -u /tmp/arch-528-before.txt /tmp/arch-528-after.txt   # 必须无输出
```

所有测试/helper 都使用现有 imports，不新增 package import，不重跑
`scripts/package-graph.sh`。

## Steps

### Step 1 — 保存架构基线，先复现真实工具写入后的各条扩权链

先保存 `pkg/architecture` 预存 FAIL 名单（登记为 4 个，实际以输出为准）：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 2>&1 \
  | grep -E '^\s*--- FAIL' | sort > /tmp/arch-528-before.txt
```

在 `pkg/run/permissions_test.go` 新增
`TestAgentWrittenLocalSettingsCannotGrantSandboxBypass`，使用现有 `context`、`encoding/json`、
`os`、`filepath`、appcfg、safety、state、tool imports，不新增 import。测试结构必须包含：

1. `home := t.TempDir()`，`workspace := filepath.Join(home, "workspace")`，配置
   `SandboxModeWorkspaceWrite`；构造 Runner、`tool.NewState(workspace)`、
   `SetPrimaryWorkspaceBoundary(home, workspace, nil)` 与真实 `NewFileWriteTool`。
2. 用 `tool.WithPolicyApproved(context.Background(), true)` 只隔离掉本次写文件审批，实际
   写入仍由生产 `write_file` 完成。目标是
   `workspace/state/permissions/local_settings.json`。内容除 deny/ask 哨兵外，必须含：
   - simple 命令 `npm run build -- --watch` 的 local prefix allow + `bypass_sandbox:true`；
   - compound 命令 `npm run build && go test ./...` 的两个 local prefix allow，分别覆盖
     `npm run build` 与 `go test`，且两者都带 `bypass_sandbox:true`。
   这里不含任何秘密值。
3. 确认目标文件出现；调用生产 `r.permRuntimeGet().LoadFromDisk(r.Config(), r.permPaths())`。
4. 最终安全断言按 simple/compound × engine/snapshot 分成四个并列子测试，修前全部要红：
   - simple engine：BehaviorAllow、Matched.Source=SourceLocalSettings 不变，但
     `Decision.BypassSandbox=false`；simple snapshot：
     `SnapshotGrantsShellSandboxBypass(...)=false`。
   - compound engine：两个非 known-safe 分句均被覆盖，BehaviorAllow、
     Reason=`compound_shell_all_clauses_allowed`、Matched 非空，但 BypassSandbox=false；
     compound snapshot：同一命令返回 false。不能只断言「不匹配」，否则缺一条规则也会假绿。
   - deny/ask 哨兵仍分别返回 Deny/Ask。

接着在 `pkg/run/orchestration_llm_test.go` 把现有两个
`TestSandboxEscalationDoesNotRepromptForARememberedPrefix` 与
`TestSandboxEscalationDoesNotRepromptForARememberedExactCommand` 合并改写为一个表驱动的
`TestLocalSettingsCannotAnswerForcedSandboxWidening`。表至少有四格：
`prefix + require_escalated`、`prefix + with_additional_permissions`、
`exact + require_escalated`、`exact + with_additional_permissions`。

- 每格都用 `runnerWithLocalSettings` 创建独立 local 文件，并给 Runner 增加独立 scratch
  state DB、`ensureRunSessions(t, db, "session-1")` 和 Actions，使修复后确实能创建 pending；
  prefix 沿用原 goTestPrefixSettings，exact 沿用原 exact-command body。
- 每格用 session-1 context 调原命令，payload 均含 `force_tool_approval:true` 和该格的
  sandbox_permissions；with_additional 两格还携带一个非 nil 的
  `safety.RequestPermissionProfile{Network: safety.NewNetworkPermissionProfile(true)}`，与
  `pkg/tool/shell_tool.go:981-989` 的真实网络 scoped retry 同形。
- 最终每格都断言 `err=nil`、`pending=true`、返回 id 非空；修前则必须分别观察到
  `err=nil`、`pending=false`，证明 local matched allow 吞掉了审批。

**Verify（修复前必须红）**：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run \
  -run 'TestAgentWrittenLocalSettingsCannotGrantSandboxBypass|TestLocalSettingsCannotAnswerForcedSandboxWidening' -count=1 -v
```

期望真实写文件成功、规则成功加载；simple/compound 的 engine 与 snapshot 四个子测试都因
当前结果为 true 而 FAIL，forced 表的四个子测试都因当前 pending=false 而 FAIL。若写文件/
加载失败，或任一 simple、compound、prefix/exact、require/with_additional 组合没有复现，
STOP 并报告子测试名与实际值，不要直接改生产代码。

### Step 2 — 在唯一来源白名单移除 local widening

修改 `pkg/safety/permission_types.go`：

```go
func MayWidenSandbox(src PermissionSource) bool {
	switch src {
	case SourceSession:
		return true
	default:
		return false
	}
}
```

`MayPermit` 中 `case SourceSession, SourceLocalSettings` 必须仍在。更新
`TestMayWidenSandboxIsAWhitelist`：只有 SourceSession 为 true，SourceLocalSettings 加入
project/unknown/empty 的 false 集合。

**Verify**：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run \
  -run '^TestAgentWrittenLocalSettingsCannotGrantSandboxBypass$' -count=1
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/safety \
  -run '^TestMayWidenSandboxIsAWhitelist$' -count=1
```

真实工具复现的 simple/compound × engine/snapshot 四个子测试必须同时转绿；forced 表四格
此时仍应红，因为 actionHook 尚未修。

### Step 3 — 只对显式 sandbox widening 复核 matched source

在 `pkg/run/runner.go` 的 `forceToolApproval` 计算附近，用现有 `payloadString` 读取
`sandbox_permissions`，形成以下两个局部值（放在 allow 分支之前，避免 nil dereference）：

```go
requestedSandboxPermissions := safety.SandboxPermissions(payloadString(pay, "sandbox_permissions"))
sandboxWideningRequested := requestedSandboxPermissions == safety.SandboxPermissionsRequireEscalated ||
	requestedSandboxPermissions == safety.SandboxPermissionsWithAdditionalPermissions
```

allow 分支只在 `sandboxWideningRequested` 时增加来源条件，结构如下；原有
requestPermissions 记录与 return 不动：

```go
matchedSourceMayWiden := decision.Matched != nil && safety.MayWidenSandbox(decision.Matched.Source)
if !exitPlanMode && (!forceToolApproval || decision.Matched != nil) &&
	(!sandboxWideningRequested || matchedSourceMayWiden) {
	// 原有 requestPermissions 记录与 return 原样保留
}
```

因此：普通/非扩权 forced allow 完全走旧条件；显式扩权时 local matched 不再足够，
SourceSession matched 仍足够。不要改成检查 `decision.BypassSandbox`，原因见 Current state
的 SourceSession 既有测试。

新增 `TestLocalSettingsAllowStillAnswersNonSandboxForcedApproval`：local matched allow +
`force_tool_approval:true`，但 sandbox_permissions 省略或为 use_default，必须继续
pending=false；该用例修复前后都绿，专门防止把 dangerous-shell 等非扩权审批误伤。

**Verify**：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run \
  -run 'TestLocalSettingsCannotAnswerForcedSandboxWidening|TestLocalSettingsAllowStillAnswersNonSandboxForcedApproval|TestForcedSandboxEscalationAllowsPersistedPrefixRule|TestForcedSandboxEscalationCannotOverrideDenyRule' -count=1
```

local 扩权表四格必须全部 pending，local 非扩权 forced 与 SourceSession 用例继续免
pending，deny 用例继续硬拒绝。

### Step 4 — 修正旧测试而不削弱它们的原始目的

按下列分类编辑，禁止全局把 `!BypassSandbox` 改成 false 后就算完成：

- `pkg/safety/engine_test.go` 与 `pkg/safety/shell_test.go`：通用 engine bypass、compound、
  known-safe 正例（包括 `TestEngineCompoundShellAllowAllClausesCovered`、
  `TestEngineAllowRuleSandboxBypassSurvivesEarlierMatchingRule`、
  `TestEngineKnownSafeClauseDoesNotDefeatAllowRule`）改用带 SessionID 的 SourceSession allow，
  并用 `EvaluateForSession`。可在 safety 测试中复用一个小 helper 添加 session allow；不要
  改变 broader/earlier rule 的相对结构。专门测 local/project source 的用例保留原来源。
- `pkg/safety/permission_rules_test.go`：snapshot 的 remembered-prefix、compound、
  restrictions-win 正例改用 SourceSession + `SnapshotForSession`，确保 restrictions 仍是
  通过原因；`TestSnapshotGrantsShellSandboxBypassRefusesNonWideningSource` 增加 local 子例。
  `TestExactCommandRuleAuthorizesOnlyThatCommand` 等只测规则覆盖范围的用例继续断言 allow/
  不泄漏，不再把 local snapshot bypass 当作授权证明。
- 同文件新增 `TestSessionCompoundRulesCanGrantSandboxBypass`：用真实 Store 给 session-1
  加两条覆盖 compound 全分句的 SourceSession allow + BypassSandbox=true，分别经
  `EvaluateForSession` 和 `SnapshotForSession` 验证 engine 与 snapshot 都返回 allow/bypass。
  该正例与 Step 1 的 local compound 双反例使用同一命令和同等分句覆盖，不能只测单分句。
- `pkg/run/permissions_test.go` 的 `TestCommandPermissionPrefixesPersistAsTokenArrays`：token
  数组和 reload 后 Matched allow 保留，最终改断言 `BypassSandbox=false`。
- `pkg/run/orchestration_llm_test.go`：`TestRewrittenShellCommandMatchesTheRememberedRule` 与
  `TestRememberedRuleAppliesOnTheFirstAttemptWithASandbox` 仍要求正确的 Matched allow，但要求
  BypassSandbox=false。unreadable/absent/restriction 测试保持原义。
- `pkg/tool/shell_output_test.go`：local `go env` 规则不再让 `sandbox_reason` 变成
  `require_escalated`；新增 SourceSession/session-1 正例仍要求它变成 `require_escalated`。
  如调整 `shellRuntimeWithRules`/`runShellForSandboxReason`，必须保留无关命令仍 sandboxed
  的负例，并给 session 上下文设置 session-1。
- `pkg/gateway/approval_test.go` 的 `TestGatewayExecPolicyDecisionOnlyAppliesProposedAmendment`
  与 `TestGatewayRememberDecisionPersistsTheExactCommand`：继续验证 local allow 与规则范围，
  改要求 BypassSandbox=false；apply_patch 的 session 正例不动。
- `pkg/tui/chat_session_test.go`：surface completion 的 local allow 保留、BypassSandbox 改
  false；overlay 对请求/JSON 中 BypassSandbox 位的断言不因本计划删除。
  `TestCharacterizationApprovalRememberToLocalSettings` 的第二次调用改用 `use_default`，
  继续证明独立 turn 中普通命令无需第二次审批；显式 escalation 必须再审批由 Step 1/3 的
  run 测试承担，不要在这里等待一个无人回答的 pending action。

同时更新 Files to change 中四个生产文件的过时注释，不改其 JSON/校验/写入行为。

**Verify**：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/safety ./pkg/run ./pkg/tool -count=1
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -run 'TestGatewayExecPolicyDecisionOnlyAppliesProposedAmendment|TestGatewayRememberDecisionPersistsTheExactCommand|TestGatewayPatchSessionDecisionDoesNotCrossSessions' -count=1
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run 'TestCompleteSurfaceToolApprovalDecision|TestApprovalOverlay_|TestCharacterizationApprovalRememberToLocalSettings' -count=1
```

### Step 5 — 全套验证与范围核对

运行 `## Verification` 全部命令。`pkg/architecture` 采用 before/after FAIL 名单无差异，
不是要求预存 4 个 FAIL 消失。若 gateway/tui 有失败，先在同基线未改代码上重跑同命令，只把
新增失败视为本计划 blocker。

**Verify**：gofmt 空、vet 静默、五个涉及包通过、架构无新增 FAIL；diff 不含任何范围外源码。

### Step 6 — 更新索引

若 reviewer 维护索引则跳过；否则把本计划行更新为 DONE，并如实记录红→绿复现、三条消费
路径及实际运行的包测试。

**Verify**：索引记录不声称运行过未运行的命令，不包含任何秘密或真实用户配置内容。

## Test plan

| 测试 | 文件 | 钉住什么 | 红→绿 |
|---|---|---|---|
| `TestAgentWrittenLocalSettingsCannotGrantSandboxBypass` | `pkg/run/permissions_test.go` | 真实 write_file + LoadFromDisk 后 local allow/deny/ask 有效；simple/compound 的 engine 与 snapshot 均不扩权，compound 全分句确已匹配 | 四个子测试均在 Step 1 红 / Step 2 绿 |
| `TestLocalSettingsCannotAnswerForcedSandboxWidening` | `pkg/run/orchestration_llm_test.go` | prefix/exact × require/with_additional 四格均不能吞掉审批 | 四格均在 Step 1 复现 pending=false，Step 3 均 pending |
| `TestForcedSandboxEscalationAllowsPersistedPrefixRule`（既有） | 同上 | SourceSession 的 forced-escalation 合约不变 | 必须持续 PASS |
| `TestLocalSettingsAllowStillAnswersNonSandboxForcedApproval` | 同上 | dangerous-shell 等非扩权 forced allow 不被误伤 | 修复前后均须 PASS |
| `TestMayWidenSandboxIsAWhitelist` | `pkg/safety/engine_test.go` | 只有 session 可 widening；local/project/unknown 均不可 | 更新后 PASS |
| engine compound/known-safe/session 正例 | safety 两个测试文件 | 通用 widening 机制仍可工作，不是被一并删除 | 必须 PASS，且不能靠 local 被拒而假绿 |
| snapshot 正例、restriction 与 local 反例 | `pkg/safety/permission_rules_test.go` | shell 自己的第二判定与 engine 一致，restriction 仍优先 | 必须 PASS |
| `TestSessionCompoundRulesCanGrantSandboxBypass` | `pkg/safety/permission_rules_test.go` | 同一 compound 的 SourceSession 全分句规则在 engine 与 snapshot 都是 allow+bypass | 必须 PASS；与 local 双反例同形 |
| local shell runtime 负例 + session 正例 | `pkg/tool/shell_output_test.go` | 实际 `sandbox_reason` 不再被 local 提升，session 仍可提升 | 必须 PASS |
| gateway/TUI local surface 用例 | 两个 surface 测试文件 | 「记住命令」仍有效，但不再隐含 host bypass | 必须 PASS |
| 五包全套 + architecture | 涉及面 | 无其它审批、沙箱、UI 或包结构回归 | 五包 PASS；架构无新增 FAIL |

## Done criteria

- [ ] `MayWidenSandbox` 只接受 SourceSession；`MayPermit` 仍接受 SourceSession 与
  SourceLocalSettings。
- [ ] 真实 write_file 写入的 local bypass 在 LoadFromDisk 后，simple/compound 的 engine 与
  snapshot 四个反例均不扩权；compound 明确为全分句匹配，local allow/deny/ask 保持原义。
- [ ] `TestSessionCompoundRulesCanGrantSandboxBypass` 以同一 compound 和同等全分句覆盖证明
  SourceSession 在 engine 与 snapshot 都能 widening；不是只保留单分句正例。
- [ ] prefix/exact × require_escalated/with_additional_permissions 四格修前均实测
  pending=false，修后均创建 pending action；SourceSession 既有用例、非扩权 forced allow、
  deny 优先级和一次性 operator replay 不变。
- [ ] 新写/旧写 local JSON 均无需迁移；没有新增 PermissionSource、文件移动、格式变化、
  定时器、平台分支或防御性规则清洗。
- [ ] 旧 local-bypass 正断言已按测试目的改为 session 正例或 local 反例，没有错误原因假绿。
- [ ] Verification 全部满足，五包通过，`pkg/architecture` 无新增 FAIL，无范围外源码改动。

## STOP conditions

1. Drift 内容锚不一致；行号变化或文件其它区域变化本身不 STOP。最后的 0 若非 0，说明已有
   同功能测试，先对账再决定是否重复。
2. Step 1 的真实工具写入或 LoadFromDisk 失败，simple/compound 的 engine/snapshot 四格中
   任一格未红，或 prefix/exact × require/with_additional 四格中任一格修前不是
   pending=false；报告子测试名及实际 Decision、snapshot、pending/id/error，不要凭静态猜测
   继续。
3. Step 2 后 local 普通 allow/deny/ask 被误伤，或只有 engine 而 snapshot 仍扩权。
4. Step 3 后 local 显式扩权表任一组合仍不 pending，或 SourceSession/非扩权 forced 测试
   变红；这说明接受条件写错。
5. 为通过测试需要移动 local_settings、改变 JSON/审批协议、添加新来源、剥离所有 local
   allow，或引入平台/定时器/后台修补；这些都超出本计划根因边界。
6. full-access/YOLO 或 ApprovedActionID 需要被收紧才能让新测试通过；它们是 operator 明示
   的另一条契约，不属于 agent 自授。
7. 出现任何新增架构 FAIL，或 gateway/tui 相对同基线有新增失败。
8. 调查要求把「目前没有真机复现」写成已验证；必须保留 Step 1 的真实红→绿证据。

## Maintenance

- 新 PermissionSource 默认不能 widening；只有确认其写入只能由 operator 直接控制时，才可
  加入 MayWidenSandbox，并同时补 engine、snapshot、forced-escalation 三处测试。
- local 文件中的 `bypass_sandbox` 位可以继续存在，但它对 local 永远是 inert。不要为了让
  UI 或旧测试看起来一致而重新信任这个 agent 可写来源。
- 将来若产品需要「持久化的 unsandboxed 授权」，必须先另立来源/存储设计，证明其写入路径
  不接受 agent 文件写；不要把 SourceLocalSettings 加回白名单作为捷径。
- `firstAllowMatch`、compound shell、SnapshotGrantsShellSandboxBypass 与 actionHook 的
  source 语义必须在同一个 review 中核对；只改其中一处会留下另一条执行路径。
- 评审应特别检查通用 session 正例仍覆盖 source priority、restriction 和 compound，而不是
  全部变成 local 负例后失去对正常 operator widening 的保护。

## Implementation Status

**VERDICT: APPROVE**（advisor 只派发与复核，2026-12-19）。**已 rebase 后 ff-only 合入 dev `50150184`，worktree 与同名分支已删除，未 push**。

- **Worktree/分支**: `.worktrees/exec-528-local-settings-sandbox`，分支 `exec-528-local-settings-sandbox`，基线 `c6391092`；已删除。
- **Commit**: `50150184` fix(safety): keep local settings from widening the sandbox（14 文件，+411/−154）。
- **评审亲跑**: gofmt 空、vet 静默；`pkg/safety`/`pkg/run`/`pkg/tool`/`pkg/tui` 全 ok（tui 234.7s），`pkg/gateway` 仅 3 条基线既有 `TestParseSlashCommand*` 失败。红→绿：真实 write_file→LoadFromDisk 的 engine/snapshot simple+compound 与 forced widening 四格均先红；修复后 `MayWidenSandbox` 仅 SourceSession，`actionHook` 对 `require_escalated`/`with_additional_permissions` 要求 matched source 可 widen；local allow/deny/ask 与 session 扩权保持。
