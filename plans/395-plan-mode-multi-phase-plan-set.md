# 395 — Plan 模式计划文件统一到项目工作区 plans/（删除 state 区路径模式，按会话归属，复用 improve 结构）

- **Planned at commit**: `8189b1e8`（dev，2026-11-29）
- **Status**: TODO
- **类别**: Feature ＋ 架构重构（plan 模式存储层重架构）
- **优先级**: P1
- **工作量**: L（偏大：存储层重写＋接线＋写入守卫＋数十个既有测试迁移）
- **风险**: **HIGH**（放宽 plan 模式「项目只读」安全不变量；删除一条有文档裁决的隔离机制；共享目录编号竞态）
- **依赖**: 004（每会话计划目录）将被本计划**取代/删除**；368（显式技能闸门）、387/390/391（scratch 边界）保留。

---

## owner 裁决（本计划的承重前提，执行器不得更改）

1. **统一生成路径**：plan 模式的计划文件直接写进**当前项目工作区**的 `<projectRoot>/plans/`，与内置 audit/improve 技能**共享同一目录和同一 `README.md` 索引**，完全复用其命名/索引/组织规则（`NNN-<slug>.md` 单调编号＋`README.md` 索引＋状态表）。
2. **彻底删除旧路径模式**：删除 state 区每会话路径 `<stateRoot>/plans/<projectKey>/<sessionID>/`（例：`.forebrain/workspace/plans/-Users-doudou-workspace-unionj-cloud-forebrain-harness/cli-c85e7476-…`）。**不留 legacy 回退、不做迁移**（owner 明令「彻底删除」）。
3. **共享目录＋按会话归属**（owner 在澄清问答中选定）：目录与 README 共享、编号单调；但**每个会话记住自己本次写的计划文件**，审批/评审/执行**只认本会话 authored 的集**，绝不把 /improve 或别的会话刚写的文件当成你的当前计划。新增会话级计划归属字段。

## 0. 漂移检查（开工第一步）

基线 `8189b1e8`。在**执行器隔离 worktree**（从 HEAD 新建）里运行：

```bash
git rev-parse --short HEAD   # 期望 8189b1e8
git status --porcelain -- pkg/state pkg/tool pkg/run pkg/process pkg/turn pkg/gateway pkg/tui pkg/agent cmd
git diff 8189b1e8 -- pkg/state/plan.go pkg/state/mode.go pkg/process/session_context.go pkg/tool/state.go pkg/tool/session_tools.go pkg/run/config.go
```

- 期望：worktree 内这些目录无输出、diff 为空。
- **主树脏文件说明**：起草时主树带计划 394 的未提交 frontend/VS Code 改动，与本计划无关，不许删/改/stash/提交。执行在从 HEAD 新建的 worktree 里，那些改动不带进来；「零 diff」判据以 worktree 为准。
- 基线 == HEAD 时 `git diff 8189b1e8..HEAD` 恒空属正常，用 `git diff 8189b1e8 -- <paths>` 与 `git status --porcelain -- <paths>` 判漂移。
- 承重摘录（§2）若已实质变化 → **STOP 报告**，不即兴适配。

## 1. Why this matters

owner 用 `/improve` 产出 `plans/NNN-*.md`＋`plans/README.md`；同时用产品内 plan 模式规划工作。今天这是**两个世界**：improve 写进**项目工作区** `plans/`，plan 模式写进 **state 区** `~/.forebrain/plans/<key>/<session>/`。owner 要统一成一个世界——plan 模式的产出落进项目 `plans/`、维护同一个 README 索引、同一套 NNN 命名，所有计划（无论来自 improve 还是交互式 plan 模式）同目录、同编号、同索引。

附带解决原始痛点：大架构/系统性重构/复杂功能需要**跨多期的多份计划**。统一后一次 plan 会话可产出多份 `NNN-<slug>.md`（一个计划集），README 索引按执行序＋依赖＋状态表组织，审批/评审/执行覆盖本会话的整集。

**为什么是 HIGH 风险**：这推翻两条有文档裁决的设计——
- [session_context.go:26-28](file:///Users/doudou/workspace/unionj-cloud/forebrain-harness/pkg/process/session_context.go#L26)：「allowed plan path 是会话自己的计划目录……两个会话never share a writable region」（每会话隔离）。
- [session_context.go:51-55](file:///Users/doudou/workspace/unionj-cloud/forebrain-harness/pkg/process/session_context.go#L51) ＋ [state.go:1118-1131](file:///Users/doudou/workspace/unionj-cloud/forebrain-harness/pkg/tool/state.go#L1118)：计划目录在 **state 区**，plan 模式因此对**项目只读**。

统一进项目 `plans/` 必然放宽「项目只读」为「项目内仅 `plans/` 可写，其余只读」（与 improve 自身规则一致），并用**会话归属**取代「目录隔离」来防串扰。执行器必须把这两处不变量的改写当作核心安全改动对待，测试先红后绿。

## 2. Current state（摘录经起草者实读核实，基线 `8189b1e8`）

### 2.1 旧存储层 — `pkg/state/plan.go`（**本计划重写/删除其路径模式**）

```go
func PlanDirForProject(workspaceRoot, projectKey string) string {
	if strings.TrimSpace(projectKey) == "" {
		return filepath.Join(workspaceRoot, "plans")
	}
	return filepath.Join(workspaceRoot, "plans", strings.TrimSpace(projectKey))
}
func PlanDirForSession(workspaceRoot, projectKey, sessionID string) string {
	return filepath.Join(PlanDirForProject(workspaceRoot, projectKey), sanitizeSessionDir(sessionID))
}
func PlanPathForSession(workspaceRoot, projectKey, sessionID string) string {
	dir := PlanDirForSession(workspaceRoot, projectKey, sessionID)
	if f := newestMarkdown(dir); f != "" { return f }
	return filepath.Join(dir, "plan.md")
}
```

`isPlanMarkdown`（:104-113）非隐藏/非目录/`.md` 大小写无关；`newestMarkdown`（:117-139）按 mtime；`PlanFile{Path,Name,UpdatedAt,Markdown}`（:145-150）；`maxListedPlanBytes = 1<<20`（:155）；`PlansForSession`（:159-199）历史列表；`GetPlanForSession`（:203-213）/`SetPlanForSession`（:217-221）；`CopySessionPlans`（:227-265，/fork 保 mtime）；`ImplementationHeading = "## Implementation Status"`（:273）；`HasImplementationRecord`（:279-286）。包 doc（:11-15）「无 sidecar/无写入钩子」、`RemoveSessionStateFiles` 注释（mode.go:184-187）「plans 不删，owner 2026-10-09」——**这些裁决随路径模式删除一并更新**。

### 2.2 接线 — `pkg/process/session_context.go:59`（**改**）

```go
agCtx = tool.WithAllowedPlanPath(agCtx, state.PlanDirForSession(stateRoot, projectKey, tool.PlanSessionIDFromContext(agCtx)))
```

`AgentContextForProject(base, stateRoot, sid, projectKey)` 当前**不接收项目根**。调用方（均能拿到项目根）：
- `pkg/process/run_executor.go:137`（`x.env.stateRoot()` / `x.env.SessionProjectKey`；`Deps.ProjectRoot` 存在）。
- `pkg/gateway/approval.go:611`、`run_control.go:1581`、`api_extra.go:4883/5274`、`server.go:2582`、`channels.go`（`s.stateRoot()` / `s.sessionProjectKey`）。

项目根经 `tool.WithProjectRoot`/`ProjectRootFromContext`（[state.go:616/623](file:///Users/doudou/workspace/unionj-cloud/forebrain-harness/pkg/tool/state.go#L616)，`ctxKeyProjectRoot`）在运行上下文里可取；`safety.Paths.ProjectRoot` 是已解析的项目目录。

### 2.3 会话状态 — `pkg/state/mode.go`（**加归属字段**）

```go
type State struct {
	Mode          Mode   `json:"mode"`
	Phase         string `json:"phase,omitempty"`
	PrePlanMode   Mode   `json:"pre_plan_mode,omitempty"`
	PlanTurnCount int    `json:"plan_turn_count,omitempty"`
	HasExitedPlan bool   `json:"has_exited_plan,omitempty"`
	PlanKeptOnly  bool   `json:"plan_kept_only,omitempty"`
	PlanHandOff   *PlanHandOff `json:"plan_hand_off,omitempty"`
	UpdatedAt     int64  `json:"updated_at,omitempty"`
}
```

持久化于 `state/modes/<sid>.json`（`modePath`:59-65）；`Get`/`Set`（:67-101）；`Switch`（:116-140）进 plan 模式时清 `HasExitedPlan/PlanKeptOnly/PlanHandOff`——**归属字段也在此清**。`KeepPlanOnly`/`HandOffPlan`（:144-162）走 Switch。`RemoveSessionStateFiles`（:188-199）删 mode/todo/intermediate，**不删 plans**（注释 :184-187 引 PlanDirForSession，需更新）。

### 2.4 写入守卫 — `pkg/tool/state.go`（**放宽到项目 plans/**）

```go
func (s *State) GuardWrite(ctx context.Context, absPath string) error {
	planTarget := isSanctionedPlanWrite(ctx, absPath)
	mode := strings.ToLower(strings.TrimSpace(ModeFromContext(ctx)))
	if mode == "plan" && !planTarget {
		if !s.planModeScratchTarget(absPath) || s.ProtectedWriteReason(ctx, absPath) != "" {
			return fmt.Errorf("plan mode: write blocked (only the plan directory and OS temp scratch are writable); call exit_plan_mode first")
		}
	}
	// … review scope / isolated worktree / batch workspace  confinement 原样 …
}
```

`isSanctionedPlanWrite`（:1234-1246）：只放行 `AllowedPlanPathFromContext` 目录**正下方**的文件（`isWithinDir` 拒子目录/目录本身/越界），symlink 归一化父目录比较。**守卫逻辑本身不改**——改的是 allowed plan path 的**取值**（从 state 区会话目录 → `<projectRoot>/plans/`）。`tool.State` 持 `processStateRoot`（:140）与 `fileChangeRecorder FileChangeRecorder`（:134）——归属记录钩子的落点。`SetRuntimeSessionMode`（:379-398）/`ContextWithRuntimeSessionMode`（:400-426）在 run 内传递 mode＋planPath。

### 2.5 enter/exit 工具 — `pkg/tool/session_tools.go`

`newEnterPlanModeTool(st, stateRoot, projectKeys...)`（:379-459）：闭包持 `stateRoot`；`state.Switch`（:426）；`planDir := state.PlanDirForSession(...)`（:430）；`st.SetRuntimeSessionMode(ctx, sid, "plan", planDir)`（:431）；`existingContent, _ := state.GetPlanForSession(...)`（:435）；`nextSteps`（:438/445/447）叫模型「create a NEW <descriptive-name>.md plan file inside plan_dir」。结果 `{mode, plan_file, reason, next_steps}`。

`newExitPlanModeToolFor`（:710-858）：`planFile := state.PlanPathForSession(...)`（:773）；三分支 hand-off（:788-813）/keep-only（:814-833，`registerKeptPlanArtifact`）/普通批准（:835-855）。普通批准 message/on_completion 被测试逐字钉死（session_tools_test.go:764/855）。`enterPlanModeDescription`（:348-360）/`exitPlanModeDescription`（:362）在**缓存 tools 前缀**——不改（plan 368）。

执行合同 `planExecutionContractFormat`（:577-609）/`planHandOffContractFormat`（:628-688）全文见基线（孪生合同，"must move with it when either changes"）；`ApprovedPlanExecutionPrompt`（:614）/`HandOffPlanExecutionPrompt`（:696）。钉死测试 `TestApprovedPlanExecutionPromptContract`（:780）/`TestHandOffContractRendersVerbatim`（:987-1066）。

### 2.6 提醒/循环/审批/表面（沿用 395 旧稿核实事实）

- `pkg/run/config.go`：`planModeLLM.Execute`（:762-851，planFile:816、planExists:817-820、reminder:844-847）；`executeImplementationPhase`（:911-950，GetPlanForSession:927、HasImplementationRecord 早退:927-930、节流:931-934、builders:936-946）；标记 `planImplementationReminderMarker`（:955）；`buildPlanModeReminder`（:1096-1217，历史节:1176-1182、Phase4:1192、末尾 SinglePlanModePrompt:1216）；office 常量（:1226-1286）golden 钉死。
- `pkg/agent/advisor_prompts.go`：`SinglePlanModePrompt`（:51-55，"Write one plan…"）只进提醒不进系统提示；`TestAdvisorPromptSelfContained`（advisor_prompts_test.go:76-101）禁工具名/供应商/URL；`PlanHandoffQualityPrompt`（:34-49，缓存，已有 "monotonic NNN-short-slug.md names and an index with … TODO/IN PROGRESS/DONE/BLOCKED/REJECTED status" 词汇）——**不改**。
- `pkg/turn/approval.go`：`Pending` PlanFilePath（:1996）；`RunPlanReview`（:1754-1839，GetPlanForSession:1809、Request:1827-1832）；`Request{Plan,PlanPath,Model,Again}`（:1033-1046）；`MaxPlanChars=24000`（:1010）；`writePlanSection`（:1098-1130）。`PlanScope` 返回 (stateRoot, projectKey)——**需改为能解析项目根＋会话归属**。
- 表面：TUI `overlays.go` approvalPlanContent（:2422-2432）/approvalPlanFilePath（:2434-2451，已有 ToolInputJSON plan_file fallback）；网关 `api_extra.go` handleSessionApprovalRequest（:4588-4671，plan_text:4618-4623）/handleSessionPlanMarkdown（:3098-3132）/handleSessionPlans（:3138-3188）；`executor.go` execPlan（:419-458）；shell env `shell_tool.go:30-50`（FOREBRAIN_PLAN_FILE:45）。
- /fork：`executor.go:1110` `state.CopySessionPlans(stateRoot, ctx.projectKey(), src, dst)`。

## 3. 设计契约（执行器照此实现）

### 3.1 存储位置：项目工作区 plans/，删除 state 区模式

- 计划目录＝`<projectRoot>/plans/`（projectRoot 来自 `tool.ProjectRootFromContext` / 接线传入）。平铺 `NNN-<slug>.md`＋`README.md`，与 improve 同目录同结构。
- **删除**：`PlanDirForProject`/`PlanDirForSession`/`sanitizeSessionDir` 的 state 区路径语义；`PlanPathForSession`/`GetPlanForSession`/`SetPlanForSession`/`PlansForSession`/`CopySessionPlans` 的 `(stateRoot, projectKey, sessionID)` 签名整体重写为项目根＋会话归属口径（见 §3.4）。**不留旧签名兼容壳**（owner：彻底删除）。
- 项目根为空（gateway/channel 无 launch-project）时的兜底：仍需要一个可写计划区。裁决：无项目根 → 回退到 `<stateRoot>/plans/`（**仅此一档**，非每会话子目录），并在提醒里说明。这是唯一保留 state 区的情形，执行器若发现无项目根场景占比高到需要别的方案 → STOP 报告。

### 3.2 会话归属（防串扰的核心）

- `state.State` 加字段：

```go
// PlanFiles are the absolute paths of the plan files THIS conversation authored
// in the project's plans/ directory during the current planning episode. The
// project plans/ directory is shared with the improve skill and other
// conversations; ownership — not "newest in the directory" — is what makes a
// plan this conversation's current plan, so approval/review/execution never
// pick up another writer's file. Cleared when enter_plan_mode starts a fresh
// episode.
PlanFiles []string `json:"plan_files,omitempty"`
```

- `Switch`（mode.go:124-131）进 plan 模式时 `next.PlanFiles = nil`（新episode）。re-entry 也清（重新规划＝新集；旧文件仍在磁盘与 README，只是不再归属本会话）。
- **归属记录钩子**：新增 `tool.State.RecordPlanWrite(ctx, absPath)`——当一次**被放行的计划写入**成功（write_file/edit_file/apply_patch 的成功路径），把 absPath 去重追加进本会话 `state.State.PlanFiles` 并 `state.Set` 持久化。用 `tool.State.processStateRoot`（:140）＋`PlanSessionIDFromContext(ctx)` 定位 mode 文件。仅当 `isSanctionedPlanWrite(ctx, absPath)` 为真且 mode==plan 时记录。
  - 落点：定位 write_file/edit_file/apply_patch 工具的成功返回前（它们经 `GuardWrite` 放行后写盘）。若这些工具拿不到 stateRoot → 用 `tool.State.processStateRoot`；若仍不可达 → **STOP 报告**，不要即兴把钩子塞进 GuardWrite（守卫是纯检查，不应有持久化副作用）。
- **当前计划解析＝归属口径**：`PlanSetForSession(projectRoot, sid)` 读 `State.PlanFiles`，过滤出仍存在于 `<projectRoot>/plans/` 正下方的_regular_ `.md` 文件，去重，按 NNN 数字序（无 NNN 前缀的按名字排在后）。**不解析共享 README 的链接来定成员**——README 是全项目索引（含 improve 的几百份），成员只认本会话归属。这使串扰在解析层就不可能发生。

### 3.3 计划集结构（完全复用 improve plans/ 约定）

- **索引**：`<projectRoot>/plans/README.md`——全项目共享索引，plan 模式与 improve 共同维护。组织规则复用 improve：执行/优先顺序、依赖图、状态表（列至少 `# / 标题 / 依赖 / 状态`，状态词表 **TODO / IN PROGRESS / DONE / BLOCKED / REJECTED**，执行器随各期落地回写状态列）。plan 模式产出计划时**追加/更新自己的索引行**，不删改 improve 的行。
- **阶段/单计划文件**：`NNN-<slug>.md`，NNN 单调递增（读现有 `plans/` 的最大 NNN＋1 续号；与 improve 共号段）。每份自身遵循同一 plan-template（drift check / Status / Why / Current state 摘录 / Commands / Scope / 带 Verify 的有序 Steps / Test plan / Done criteria / STOP / Maintenance）。
- **集 vs 单计划**：一次 enter→exit episode 内本会话归属的文件数＝1 → 单计划；>1 → 计划集（多期）。执行序＝NNN 序。
- **编号竞态**：并发会话/improve 可能撞号（仓里已有 391 撞号先例）。缓解＝写前扫 max＋1；撞号不致命（文件名含 slug，README 行可区分）。列为已知限制（§12），不做分布式锁。
- **状态表供 owner 阅读；机器实现循环仍以各期 `## Implementation Status` heading 闭合**（无状态推导，不读表）。

### 3.4 新存储 API（`pkg/state/plan.go` 重写 ＋ `plan_set.go` 新增）

```go
// PlanDir returns the project's shared plan directory: <projectRoot>/plans.
// projectRoot empty falls back to <stateRoot>/plans (the one remaining state-area
// case, for gateway/channel runs with no launch project).
func PlanDir(projectRoot, stateRoot string) string

// PlanSet is the plan material a conversation's approval/review/execution cover,
// resolved by OWNERSHIP (State.PlanFiles), never by "newest in the shared dir".
type PlanSet struct {
	Entry  PlanFile   // single: the file; set: README.md index (if present) else newest owned
	Phases []PlanFile // set: the owned NNN files in execution order; single: nil
}
func (s PlanSet) IsSet() bool          // len(Phases) > 0
func (s PlanSet) EntryPath() string
func (s PlanSet) PhasePaths() []string
func (s PlanSet) Document() string     // single: Entry text trim; set: owned phases concatenated
func PlanSetForSession(projectRoot, stateRoot, sessionID string) PlanSet
```

- `PlanSetForSession`：`owned := state.Get(stateRoot, sid).PlanFiles` → 过滤存在且为 `PlanDir` 正下方 regular `.md` → 去重 → NNN 序。空 → `PlanSet{Entry: PlanFile{Path: filepath.Join(PlanDir, "plan.md")}}`（Document ""，"no plan yet"）。1 个 → Entry=该文件。>1 → Phases=owned 全部，Entry=README.md（存在时）否则 owned[0]。
- `Document()`：单计划＝`strings.TrimSpace(Entry.Markdown)`（与今天 GetPlanForSession 同形）；集＝按序拼接各 owned 阶段，每段前 `\n\n---\n\n**Plan file <i>/<N>: <name>**\n\n`（渲染契约，测试钉死）。**不渲染整份共享 README**（那会把 improve 的几百份索引灌进审批卡）；README 是磁盘上的导航索引，审批卡显示本会话的计划实质内容。
- 每文件沿用 `maxListedPlanBytes`（1MB）上限，超限 Markdown 留空。
- `PlansForSession` 历史 API：改为列**本会话归属**的文件（或项目 plans/ 全部？裁决：列项目 plans/ 全部 .md 供 web 历史浏览，但「当前」仍按归属）。`/plans` 端点形状不变。
- `GetPlanForSession`/`SetPlanForSession`：重写为项目根口径。`SetPlanForSession(projectRoot, stateRoot, sid, content)` 写一个单计划文件并记归属（migrate 用）。`GetPlanForSession` = `PlanSetForSession(...).Document()`。

### 3.5 写入守卫放宽（核心安全改动）

- 接线（§3.6）把 allowed plan path 设为 `PlanDir(projectRoot, stateRoot)`＝`<projectRoot>/plans/`。`isSanctionedPlanWrite`/`isWithinDir` **逻辑不变**：只放行该目录正下方文件。于是 plan 模式可写项目 `plans/`，项目其余仍只读（GuardWrite:1124-1131 的 `!planTarget` 分支照旧拒绝）。
- `ProtectedWriteReason`（:1201-1219）：`isSanctionedPlanWrite` 为真返回 ""（已有）——项目 plans/ 写入不再触发保护审批。确认 `IsProtectedMetadataPath`/`PathInsidePrimaryHome` 不误伤 `<project>/plans/`（项目根不在 home 内时自然不伤；若项目根恰在 home 内 → STOP 报告边界）。
- **测试先红**：新增「plan 模式可写 `<project>/plans/x.md`、拒写 `<project>/src/x.go`、拒写 `<project>/plans/sub/x.md`（子目录）、拒写越界」矩阵；旧「项目只读」断言按新不变量改写。

#### 3.5.1 shell 写计划目录的不变量（归属完整性的承重前提，执行器必须保持）

`RecordPlanWrite` 只挂在 write_file/edit_file/apply_patch 成功路径，**shell/process 命令不经它**（`recordFileChange` 同样只被 file_tools.go 调用，shell 从不进文件改动账本——既有事实）。归属之所以**完整**，靠的是下面这条不变量：**plan 模式下 shell 默认写不进计划目录**，于是文件工具是计划文件的**唯一**作者路径。实读核实（基线 `8189b1e8`）：

- 沙箱路径（常规，非 danger-full-access）：plan 模式 `shellSandboxProfile` 置 `readOnlyWorker=true`（[shell_tool.go:1757-1759](file:///Users/doudou/workspace/unionj-cloud/forebrain-harness/pkg/tool/shell_tool.go#L1757)）→ `ProfileReadOnly`。其写例外集 `readOnlyExtraWriteRoots`（:1797-1810）＝结构化 grants＋review scope＋`planModeScratchWrites`（:1781-1786，仅 `safety.ShellScratchRoots()`＝OS temp＋/tmp，再剔除含 state 根者）。**计划目录不在其中**（旧 state 区不在 temp/tmp；新 `<project>/plans/` 也不在）。`promoteReadOnlyWriteScope`（:1863-1877）把这组例外设为**整份**策略（`exclusiveWritablePaths=true`），项目其余不可写。故 shell 写 `<project>/plans/x.md` 被沙箱拒。
- danger-full-access 路径（无沙箱）：`planModeShellGate`（:1927-1952）用 `ShellScratchWriteVerdict(cmd, ShellScratchRoots(), cwd)`，roots 仅 temp/tmp。写计划目录＝Outside → **Refuse**；不可证明＝Ask。故 shell 写计划目录默认仍被拒。
- 结论：把 allowed plan path 从 state 区移到 `<project>/plans/` **只改 GuardWrite（文件工具）的取值**，**绝不**把计划目录加进 shell 的写例外集或 scratch 证明的 roots。两条 shell 防线照旧把计划目录挡在外面，归属钩子因此覆盖全部计划作者路径。

**唯一窄缝（已知限制，§12）**：用户**批准**一条不可证明的 shell 写（Ask→批准，`ApprovedActionIDFromContext` 置位，:1766-1768/:1937-1939）会把 profile 升为 workspace-write，该命令可能落进计划目录而**不被归属**。这是「批准即逃生舱」哲学的既有后果，不在本计划关闭。缓解＝提醒词已 steer「用 write_file 写计划、不要用 shell 建」（plan 010 先例）；**不**尝试对共享目录里的不透明 shell 写做自动归属（before/after 快照在共享目录里有并发竞态，会重新引入串扰）。若 owner 要彻底关闭此缝（连批准也拒计划目录的 shell 写）→ 那是另一条裁决，**STOP 确认**，不在本计划擅自改 `planModeShellGate` 的批准分支。

### 3.6 接线（session_context.go ＋ 调用方）

- `AgentContextForProject` 增项目根入参（或从 `tool.ProjectRootFromContext(base)` 取）：

```go
agCtx = tool.WithAllowedPlanPath(agCtx, state.PlanDir(projectRoot, stateRoot))
```

- 六个调用方（§2.2）传入项目根：run_executor 用 `x.env`/`Deps.ProjectRoot`；gateway 用会话的项目根（`s.sessionProjectRoot` 或等价 accessor——定位现有项目根解析，与 `sessionProjectKey` 同源）。`tool.WithProjectRoot` 已在运行上下文设置（permissions/safety 用），接线优先复用它。
- `SetRuntimeSessionMode`/`ContextWithRuntimeSessionMode` 传的 planPath 改为项目 plans/ 目录（enter 工具 :431）。

### 3.7 提示词（命名/编号/README 维护＋集契约）

- `SinglePlanModePrompt`（advisor_prompts.go:51-55）改写，**工具中立**（禁词表自查），标题 "## Plan workflow"：

```
When the user already describes the change, skip the broad audit and findings selection and investigate only enough to specify it. Resolve ambiguities from the project first, then ask every remaining question that materially changes the work or creates real risk in one interaction, each with a recommended answer. Write the plan to the handoff quality bar into the project's plans/ directory - the rest of the project stays read-only in plan mode (OS temp scratch is writable) - and do not implement it before approval. A focused change is one plan file named NNN-<slug>.md, continuing the monotonic numbering already in plans/. Work too large for one readable plan - a system-wide refactor, an architecture change, a feature spanning multiple stages - is a plan set: one self-contained NNN-<slug>.md file per phase, plus the shared README.md index that lists the phases in execution order with their dependencies and a status table. Every phase stands alone to the same quality bar.
```

  同步 `pkg/agent/testdata/advisor_prompts.golden.json` 的该键（用探针取准确 JSON 转义，不手敲）。
- 全量提醒追加节 `planSetContractSection`（config.go，调用方追加，**构建器签名不动**，office golden 不动）：

```

## Plans live in the project's plans/ directory

- Plan files are written to <project>/plans/, the same directory and structure the improve skill uses: NNN-<slug>.md files with monotonic numbering and a shared README.md index. The rest of the project is read-only in plan mode.
- Read plans/README.md and the existing NNN files first; continue numbering from the highest NNN + 1. Do not renumber or delete files you did not write.
- One focused change is one NNN-<slug>.md file. Multi-stage work is a set: one self-contained NNN-<slug>.md per phase (001-, 002-, ... in execution order), each following the same plan template as a single plan - drift check, Status, Why, current-state excerpts, commands, scope, ordered steps with verification, test plan, done criteria, STOP conditions, maintenance.
- Maintain README.md as the index: add a row per plan file with its title, dependencies and status (TODO / IN PROGRESS / DONE / BLOCKED / REJECTED), in execution order. Only README.md links to the plan files; plan files refer to each other in plain text.
- Approval, review and execution cover the plan files this conversation wrote. The "current plan file" named above is the most recently modified file you authored; refine it or add phases - your set stays the plan under approval.
```

- 稀疏提醒追加 `planSetSparseNoteFormat`：` Plan set active: %d files you authored in plans/, execution order by NNN - approval covers your whole set.`
- `buildPlanModeReminder` 的「历史」节（:1176-1182）与 Phase 4（:1192）措辞更新：plan_dir 现指项目 plans/；「最新 .md＝current」改为「**本会话归属**的最新文件＝current」（防串扰措辞）。enter 工具 nextSteps（:438/445/447）同步：写进项目 plans/、续 NNN 号、维护 README。
- 缓存前缀三常量（enter/exit 描述、PlanHandoffQualityPrompt）**不改**。

### 3.8 执行合同（共享节提取＋集变体；单文件渲染逐字节不变）

沿用孪生合同共享节提取（`planExecuteContractSection`/`planSelfReviewSection`/`planHandOffBeforeDispatchSection`/`planHandOffDispatchCore`/`planHandOffReviewSection`/`planHandOffVerdictSection`/`planHandOffExecutorPreamble`），单文件两合同重组后必须与基线逐字节相同（既有钉死测试守卫）。

新增 `ApprovedPlanSetExecutionPrompt(entry string, phases []string)` 与 `HandOffPlanSetExecutionPrompt(entry string, phases []string, modelDisplay, modelRef, effort string)`：头列索引路径＋按序阶段路径块（每行两空格缩进）；自执行＝共享 execute/self-review 节＋收尾「append `%s` heading to EACH phase as finished; update README status table; complete when every phase carries its record; report STEPS per phase」；交接＝共享 before-dispatch/review/verdict 节＋「one executor per phase in NNN order, each own worktree named after the phase file, same user-chosen model/effort every call, wait for verdict before next; APPROVE→continue, BLOCK→stop; dependent phase needs earlier work merged → tell user ready-to-merge and wait via user_interaction, never merge yourself; per-phase heading + README status; WORKTREE per phase in report」。状态词表含 REJECTED。**语义裁决**：每期一个执行器、按序串行、依赖期由 owner 合并（沿用 2026-11-10「merging is the user's decision」），不自动跨 worktree 变基。全文逐字内联于执行器实现（占位符 %[1]s 索引、阶段块、%[n]s heading/model/effort），渲染无 `%!` 残留。

### 3.9 enter/exit 工具接归属

- enter：`planDir := state.PlanDir(projectRoot, stateRoot)`；`SetRuntimeSessionMode(..., planDir)`；`existingContent` 改读归属集；nextSteps 按 §3.7。Switch 已清 PlanFiles。
- exit：`set := state.PlanSetForSession(projectRoot, stateRoot, planSID)`；`planFile := set.EntryPath()`。三分支：
  - 普通批准：单计划 message/on_completion 逐字不变；集 → message 含 "plan set … N phase files in NNN order"，on_completion=`ApprovedPlanSetExecutionPrompt`，结果加 `plan_files`（owned 绝对路径数组）。
  - hand-off：单计划不变；集 → `HandOffPlanSetExecutionPrompt`，message "per phase in NNN order"，加 plan_files。
  - keep-only：单计划不变；集 → 对 owned 逐个 `registerKeptPlanArtifact`，`artifact`=Entry 的、`artifacts`=全部，加 plan_files。
- exit 结果/审批门用的 plan_file 一律来自**归属集**，绝不取共享目录最新。

### 3.10 实现循环（归属口径，按期闭合）

`executeImplementationPhase`：`set := PlanSetForSession(...)`。单计划分支逐字保留今天行为（GetPlan→空/已有 heading 早退→builders）。集分支：Entry 空→早退；遍历 Phases，第一个无 `HasImplementationRecord` 的＝target；全部有→循环闭合早退；节流原样；reminder＝`buildPlanSetImplementationReminder(set, target, kind)`（sparse 点名 target 路径＋进度 done/total；full＝marker＋`ApprovedPlanSetExecutionPrompt`）；office sparse 变体；hand-off（`st.PlanHandOff.Model!=""`）＝`buildPlanSetHandOffReminder`。标记常量/analyze*/stableReminderForRun **不改**。

### 3.11 审批门 / 评审 / 表面

- `Pending`：`req.PlanFilePath = PlanSetForSession(projectRoot, stateRoot, sid).EntryPath()`。`PlanScope` 需返回项目根（或改签名）——定位 PlanScope 定义与调用，传入项目根。
- `RunPlanReview`：`set := PlanSetForSession(...)`；`plan := set.Document()`；空→ErrNoPlan；`Request{Plan, PlanPath: set.EntryPath(), PlanPaths: <owned 绝对路径，仅 IsSet 填>, Model, Again}`。`Request` 加 `PlanPaths []string`。`writePlanSection` 集分支（列全部路径＋"Read every file of the set"），单文件分支逐字节不变。`process.PlanReviewer.Review` 原样转发，无需改。
- `/plan`（executor.go:441）：`PlanSetForSession(...).Document()`。
- 网关 plan-md（api_extra.go:3125）/approval-request plan_text（:4618-4623）：`PlanSetForSession(projectRoot, stateRoot, sid).Document()`。wire 不加字段。
- TUI approvalPlanContent（overlays.go:2422）：`PlanSetForSession(...).Document()`（按归属，不读共享目录最新）；读失败→"No plan found."。
- shell env（shell_tool.go:45）：FOREBRAIN_PLAN_FILE＝`PlanSetForSession(...).EntryPath()`、FOREBRAIN_PLAN_DIR＝`PlanDir(projectRoot, stateRoot)`。这两个变量是**信息性/供读取**（脚本/skill 据此定位计划）；plan 模式下 shell 默认**写不进**该目录（§3.5.1 不变量），计划作者路径只有文件工具。
- **前端/VS Code 零改动**（plan_text 承载集文档）。

### 3.12 fork / migrate / RemoveSessionStateFiles

- **/fork**（executor.go:1110）：旧 `CopySessionPlans` 复制 state 区会话目录。新模型下计划是**项目共享**artifact——fork 一个会话**不复制项目 plans/**（文件已在那），而是**复制归属**：把源会话 `State.PlanFiles` 拷给目标会话（目标 fork 后认同一批计划文件）。`CopySessionPlans` 重写为 `CopySessionPlanOwnership(stateRoot, from, to)`（拷 mode 文件的 PlanFiles）。若 owner 意图 fork 应产生独立副本 → STOP 确认（裁决取「共享文件＋复制归属」，因文件在项目里本就共享）。
- **migrate**：定位 `SetPlanForSession` 的生产调用方（migrate 命令），改为写进项目 plans/＋记归属。无 legacy state 区计划迁移（owner：彻底删除，旧 state 区文件留在磁盘但不再被读取）。
- `RemoveSessionStateFiles`（mode.go:188）：更新注释（plans 现在是项目 artifact，不随会话删；归属字段随 mode 文件删）。

## 4. Commands（CGO 必需，fts5 tag 必需）

| 用途 | 命令 | 期望 |
|---|---|---|
| 构建 | `CGO_ENABLED=1 go build -tags fts5 ./...` | exit 0 |
| 定点包 | `CGO_ENABLED=1 go test -tags fts5 ./pkg/state ./pkg/tool ./pkg/run ./pkg/process ./pkg/turn ./pkg/gateway ./pkg/tui ./pkg/agent -count=1` | 全 ok（tui ~200s） |
| vet | `CGO_ENABLED=1 go vet -tags fts5 ./...` | exit 0 |
| 格式 | `gofmt -l cmd pkg third_party plugins` | 无输出 |
| 全量 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./... -count=1` | 仅预存红 |
| 前端回归 | `cd frontend && pnpm typecheck && pnpm test && pnpm build` | 全绿 |

**已知预存红（非回归，不顺手修）**：`pkg/architecture TestTestFilesCorrespondToProductionFiles`（deliverables_outcome_test.go 无配对）；全新 worktree 无 `pkg/gateway/dist` 时 `TestWebBuildLoadsNoExternalAsset` 拒跑（从主检出只读复制 dist 与 third_party/{pdfium,libtokenizers}，gitignored）。架构测试钉：每包 doc.go、生产文件 ≤34、X_test.go beside X.go。`pkg/state` 现 31 生产文件，重写 plan.go＋新增 plan_set.go → 32，合规。

## 5. Scope

**In scope**：`pkg/state/plan.go`（重写路径模式）、`pkg/state/plan_set.go`（新）、`pkg/state/mode.go`（PlanFiles 字段＋Switch 清＋注释）、`pkg/state/plan_test.go`＋`plan_set_test.go`＋`mode_test.go`（迁移/新增）、`pkg/process/session_context.go`（＋test，接线）、六个调用方（run_executor.go / gateway approval.go·run_control.go·api_extra.go·server.go·channels.go）、`pkg/tool/state.go`（RecordPlanWrite＋守卫取值，逻辑不变）、write/edit/patch 工具成功路径（归属钩子）、`pkg/tool/session_tools.go`（＋test）、`pkg/tool/shell_tool.go`、`pkg/run/config.go`（＋config_test.go）、`pkg/agent/advisor_prompts.go`（＋golden）、`pkg/turn/approval.go`（＋test，PlanScope）·`executor.go`（＋test，/plan·/fork）、`pkg/gateway/api_extra.go`（＋test）、`pkg/tui/overlays.go`（＋test）、migrate 命令调用方、`plans/395-*.md`·`plans/README.md`。

**Out of scope（不许碰）**：`enterPlanModeDescription`/`exitPlanModeDescription`/`PlanHandoffQualityPrompt`（缓存前缀）；`pkg/run/testdata/office_plan_prompts.golden.json` 与四个 office 格式常量（集节调用方追加）；`isSanctionedPlanWrite`/`isWithinDir` 的**逻辑**（只改 allowed 取值）；**shell 的写例外集与 scratch 证明**——`planModeScratchWrites`/`readOnlyExtraWriteRoots`/`safety.ShellScratchRoots`/`planModeShellGate` 的 roots **不许加进计划目录**（§3.5.1：归属完整性靠 shell 默认写不进计划目录；本计划只改 GuardWrite 的文件工具取值，不动 shell 防线）；`analyzePlanReminders`/`analyzeImplementationReminders`/`stableReminderForRun`/两标记常量；`frontend/`·`editors/vscode/`（零改动）；`pkg/process/run_executor.go` 的 PlanReviewer.Review（原样转发）；`pkg/event/plan_progress.go`（session_todo，无关）。

## 6. Git workflow

分支 `feat/project-plans-unification`；隔离 worktree `.worktrees/project-plans-unification`（派发方建）。Conventional Commits：`feat(plan)!: unify plan storage into the project plans/ directory`（`!` 标记 breaking：删除 state 区路径模式）＋Why/What/Verification 正文；`git commit -s`（DCO）。**不 push/merge/不动用户当前分支**。提交前 `git status --porcelain` 核对只含 in-scope。

## 7. Steps（每步自带验证，按序）

### Step 0 — 基线闸门
§0 漂移＋§4 build/vet/gofmt/定点包，记录基线（仅预存红）。

### Step 1 — 会话归属字段＋存储层重写（红→绿）
1. mode.go 加 `PlanFiles`＋Switch 清；写 mode_test 断言进 plan 清空。
2. 重写 plan.go：`PlanDir(projectRoot, stateRoot)`、归属口径 `PlanSetForSession`/`GetPlanForSession`/`SetPlanForSession`/`PlansForSession`；新增 plan_set.go（PlanSet/Document）。**删除** PlanDirForProject/PlanDirForSession/sanitizeSessionDir 旧语义。
3. 先写 plan_set_test.go（T1–T12）跑红（编译失败）→ 实现到绿。
**Verify**：`go test -tags fts5 ./pkg/state -count=1` 全 ok。

### Step 2 — 写入归属钩子＋守卫放宽（红→绿）
1. tool.State.RecordPlanWrite（用 processStateRoot＋PlanSessionIDFromContext，持久化 PlanFiles）；接进 write/edit/patch 成功路径（仅 plan 模式＋sanctioned）。
2. 写守卫矩阵测试（T13–T16）：可写项目 plans/ 正下方、拒项目其余、拒 plans/ 子目录、拒越界、归属记录正确。先红后绿。
**Verify**：`go test -tags fts5 ./pkg/tool -run 'TestGuardWrite|TestRecordPlanWrite|TestPlanMode' -count=1` 绿。

### Step 3 — 接线（session_context ＋ 六调用方）
1. AgentContextForProject 取项目根（入参或 ProjectRootFromContext），allowed plan path＝PlanDir。
2. 六调用方传项目根；SetRuntimeSessionMode planPath 同步。
3. 迁移 session_context_test.go 既有断言（旧 PlanDirForSession 期望 → 项目 plans/）。
**Verify**：`go test -tags fts5 ./pkg/process -count=1` 绿；`go build -tags fts5 ./...` 0。

### Step 4 — 合同共享节＋集变体
提取共享节、重组单文件合同（既有钉死测试立即复跑必须绿）；加集变体＋钉死测试（T17–T19）。
**Verify**：`go test -tags fts5 ./pkg/tool -run 'TestApprovedPlan|TestHandOff|TestPlanSet' -count=1` 绿，无 `%!`。

### Step 5 — enter/exit 接归属＋shell env
按 §3.9 改 enter/exit；shell_tool FOREBRAIN_PLAN_FILE＝EntryPath。迁移 session_tools_test.go 的 SetPlanForSession/PlanDirForSession 用法到项目根口径；加集 exit 测试（T20–T23）。
**Verify**：`go test -tags fts5 ./pkg/tool -count=1` 全 ok。

### Step 6 — 提醒＋实现循环
config.go 加 planSetContractSection/sparse note/四新构建器；Execute 与 executeImplementationPhase 接归属集（单分支逐字保留）；更新历史节/Phase4 措辞。迁移 config_test.go 与 orchestration_llm_test.go 的 state 区计划用法。加 T24–T29。
**Verify**：`go test -tags fts5 ./pkg/run -count=1` 全 ok；office golden `git diff` 空；TestCodingPlanReminderUnchanged 绿。

### Step 7 — SinglePlanModePrompt＋advisor golden
按 §3.7 逐字替换；探针取 JSON 转义更新 golden 该键。
**Verify**：`go test -tags fts5 ./pkg/agent -count=1` 全 ok（禁词＋golden 键集）。

### Step 8 — 审批门/评审//plan//fork
approval.go Pending/RunPlanReview/Request.PlanPaths/writePlanSection 集分支；PlanScope 传项目根；executor.go execPlan 集文档、/fork 改 CopySessionPlanOwnership。迁移 approval_test.go/executor_test.go 的 state 区用法；加 T30–T35。
**Verify**：`go test -tags fts5 ./pkg/turn -count=1` 全 ok。

### Step 9 — 表面：网关＋TUI＋migrate
api_extra.go 两端点、overlays.go approvalPlanContent 按归属集；migrate 调用方改项目 plans/。迁移 api_extra_test.go/overlays_test.go/slash_handlers_test.go/channels_test.go 的 state 区用法；加 T36–T38。
**Verify**：`go test -tags fts5 ./pkg/gateway ./pkg/tui -count=1` 全 ok。

### Step 10 — 真机验收（§9 S1–S5）
driver＋FAKE_TOOL_SCRIPT；fake_provider.py 加 env 门控 dump。取证存 plans/395-accept-*.txt。

### Step 11 — 全量门禁＋收尾
§4 全量＋前端回归；scope 核对；§6 提交；回写 Status 与索引行。

## 8. Test plan（新增＋既有迁移）

**新增**：
- plan_set_test.go：T1 无归属→Document ""；T2 单归属文件→Document＝其文本；T3 多归属→集，Phases 按 NNN 序（故意 mtime 乱序验证序来自 NNN）；T4 归属文件被删→过滤掉；T5 **共享目录里别的会话/improve 的文件不被吸入**（核心防串扰：dir 里有更新的他人文件，本会话归属不变）；T6 无 NNN 前缀归属文件排序；T7 超 1MB 成员 Markdown 空；T8 Document 集渲染逐字；T9 项目根空→stateRoot/plans 兜底；T10 README 存在→集 Entry＝README；T11 PlanFiles 去重；T12 Switch 进 plan 清 PlanFiles。
- mode_test.go：T12 归属字段持久化/清空。
- tool 守卫：T13 可写 `<project>/plans/x.md`；T14 拒 `<project>/src/x.go`；T15 拒 `<project>/plans/sub/x.md`；T16 RecordPlanWrite 记归属（plan 模式＋sanctioned 才记）。
- 合同：T17 自执行集逐字节；T18 交接集逐字节（effort 空/非空）；T19 单文件两合同既有钉死零改动绿。
- exit：T20 集普通批准 plan_files/集合同；T21 单计划 message 逐字节回归；T22 集 hand-off；T23 集 keep-only artifacts。
- run：T24 全量提醒含集节（主代理）/不含（子代理）；T25 稀疏集 note；T26 循环点名第一个未完成期；T27 全完成→无提醒；T28 hand-off 集合同；T29 office 集 sparse。
- turn：T30 Pending PlanFilePath＝归属 Entry；T31 RunPlanReview Plan＝集文档/PlanPaths；T32 writePlanSection 集截断；T33 空归属→ErrNoPlan；T34 /plan 集文档；T35 /fork 复制归属。
- 表面：T36 plan-md 集文档；T37 approval plan_text 集文档；T38 TUI approvalPlanContent 归属集。
- **shell 不变量（§3.5.1，归属完整性的守卫）**：T39 plan 模式下 shell 写 `<project>/plans/NNN-x.md` 默认被挡——沙箱口径断言 `readOnlyExtraWriteRoots`/`planModeScratchWrites` **不含**计划目录（写例外仅 temp/tmp scratch）；danger-full-access 口径断言 `planModeShellGate(ctx, true, ShellMutationWrites, "cat > <project>/plans/x.md", cwd)`＝`PlanModeShellRefuse`，而同一路径 `write_file` 经 GuardWrite 放行**且** `RecordPlanWrite` 记进 PlanFiles（样板：shell_output_test.go 的 gate 测试＋request_permissions_test.go:2682 `TestPlanModeGuardWriteAdmitsOSScratchAndBlocksProject`）。T40 钉已知窄缝：置 `ApprovedActionIDFromContext` 后 `planModeShellGate`＝Allow（批准逃生舱），且 shell 写**不**触发 RecordPlanWrite（PlanFiles 不变）——把「批准的 shell 写不被归属」钉成显式已知限制，防执行器误以为已覆盖。

**既有迁移（最大 labor）**：所有 `state.SetPlanForSession(stateRoot, projectKey, sid, …)`/`PlanDirForSession`/`PlanPathForSession` 测试用法（session_context_test、request_permissions_test、orchestration_llm_test、session_tools_test、config_test、approval_test、api_extra_test、slash_handlers_test、channels_test、chat_session_test 等）改为项目根口径：构造临时项目根、`tool.WithProjectRoot`、写文件到 `<project>/plans/`、设归属。跨会话泄漏回归 `TestPlanSessionsResolveOnlyTheirOwnPlans` **改写为归属隔离测试**（共享目录、不同归属互不串扰），保留其防串扰精神。`TestCopySessionPlans*` 改为 `CopySessionPlanOwnership` 语义。

样板：plan_test.go 的 t.TempDir＋os.WriteFile＋os.Chtimes；exit 测试 session_tools_test.go:716-962；提醒辅助 capturingLLM/setMode（orchestration_llm_test.go:2874/2907）、hasToolNamed 是生产代码（orchestration_llm.go:2845，不可重定义）。

## 9. 真机验收（driver 隔离 home；取证 plans/395-accept-*.txt）

准备：`FOREBRAIN_RUN_WORK="$(mktemp -d)/fb395" bash scripts/acceptance/driver.sh build`。fake_provider.py 加 `FAKE_DUMP_REQUESTS` 门控 dump（默认关）。driver 的 scratch project 是 git 仓库（`$WORK/proj`），即项目根。

- **S1 计划落项目 plans/**：脚本 enter_plan_mode→write_file 写 `$PROJ/plans/001-foundation.md`（＋README 行）→exit。断言 `$PROJ/plans/001-foundation.md` 存在、`$HOME_DIR/plans/` **不存在**（旧 state 区路径已删）。
- **S2 审批卡显示本会话集**：写 001/002＋README，exit→审批面板 capture 含 `Plan file 1/2: 001-foundation.md`、`Plan file 2/2: 002-rollout.md`。
- **S3 防串扰**：审批前在 `$PROJ/plans/` 放一个**更新的他人文件** `999-other.md`（模拟 improve/别的会话）；断言审批卡**不**含 999-other 内容、PlanFilePath 仍指本会话归属。
- **S4 循环按期推进**：批准后纯文本轮＋dump→提醒点名 001；给 001 加 `## Implementation Status`→下一轮点名 002；两期都加→无 "Plan follow-through required"。
- **S5 项目只读＋shell 不变量**：plan 模式尝试 write_file `$PROJ/src/x.go`→被拒（"call exit_plan_mode first"）；写 `$PROJ/plans/ok.md`→放行且归属记进 PlanFiles。再试 shell `printf x > $PROJ/plans/shell.md`（danger-full-access 口径）→被 gate 拒、文件不出现、PlanFiles 不含它（§3.5.1/T39 真机取证）。
- web/VS Code 真机以 handler 级 Go 测试为证，目视留 owner（同 392 先例）。

## 10. Done criteria（机器可查）

1. §4 build/vet/gofmt 净；八包定点全 ok；全量仅预存红。
2. 单文件合同钉死测试＋office golden＋TestCodingPlanReminderUnchanged＋advisor golden/禁词全绿；office golden `git diff` 空。
3. T1–T40 存在且绿；既有 state 区测试全部迁移到项目根口径，无残留 `PlanDirForSession(stateRoot,…)` 编译引用。
4. `grep -rn "PlanDirForSession\|PlanDirForProject" pkg cmd` **零命中**（旧路径模式彻底删除）；`grep -rn "PlanFiles" pkg/state/mode.go` ≥1；`grep -rn "RecordPlanWrite" pkg/tool` ≥1；`grep -rn "func PlanDir(" pkg/state/plan.go` ≥1。
5. S1–S5 取证成立：计划在 `$PROJ/plans/`、`$HOME_DIR/plans/` 不存在、防串扰、项目只读。
6. `git diff --name-only` 只含 §5 in-scope；frontend/·editors/vscode/·缓存常量零 diff。
7. 本文件 Status 翻 DONE/BLOCKED；索引行同步。

## 11. STOP conditions

1. 归属钩子无法在 write/edit/patch 成功路径持久化 State（拿不到 stateRoot）→ STOP，不塞进 GuardWrite。
2. 无项目根场景（gateway/channel）占比高到 `<stateRoot>/plans/` 兜底不够 → STOP 报告。
3. 项目根恰在 FOREBRAIN_HOME 内致 `PathInsidePrimaryHome` 误伤 plans/ 写入 → STOP 报告边界。
4. 单文件合同重组后既有钉死测试修不绿 → STOP。
5. 新 SinglePlanModePrompt 触发禁词且无法保持语义改写 → STOP。
6. /fork 语义（共享文件＋复制归属 vs 独立副本）与 owner 意图不符 → STOP 确认。
7. 全量出现新红且定位到本批 → 修；定位不到 → STOP。
8. 删除旧路径模式牵出未预见的生产调用方（非测试）无法干净迁移 → STOP 报告清单。
9. 实测发现 plan 模式下 shell **默认就能写进**计划目录（§3.5.1 不变量不成立，例如某调用方把项目 plans/ 混进了 shell 写例外集）→ STOP 报告：归属完整性已被破坏，须先修 shell 防线或重设归属机制，不许在「shell 也能写」的前提下假装钩子完整。

## 12. Maintenance notes

- **安全不变量改写**：plan 模式从「项目只读」变为「项目内仅 plans/ 可写」。守卫逻辑（isWithinDir 拒子目录/越界）是这条新不变量的唯一防线——改它必须复跑守卫矩阵＋真机 S5。
- **归属是防串扰的根**：当前计划解析只认 State.PlanFiles，绝不取共享目录最新。任何「便利地回退到 newest-in-dir」的改动都会重新引入串扰，禁止。
- **归属完整性靠 shell 不变量（§3.5.1）**：RecordPlanWrite 只挂文件工具；其所以覆盖全部计划作者路径，是因为 plan 模式 shell 默认写不进计划目录（沙箱写例外仅 temp/tmp；danger-full-access gate 拒非 scratch 写）。**改 shell 写例外集/scratch roots/计划目录可写性时必须复跑 T39/T40＋S5**——一旦 shell 能写计划目录，归属即出现缺口。已知窄缝：用户批准的不透明 shell 写（Ask→批准）可落进计划目录而不被归属（T40 钉死）；这是「批准即逃生舱」的既有后果，提醒词 steer 用 write_file 缓解，不做共享目录的自动归属（竞态）。agent 模式（/improve、批准后实施）shell 可写 plans/，但那不是 plan 会话作者路径，不归属——正是防串扰所需。
- **共享 README**：plan 模式只追加/更新自己的索引行，不删改 improve 的行。状态表供 owner 阅读；机器循环按各期 heading 闭合，不读表。
- **编号竞态**：并发会话/improve 共号段，写前扫 max＋1 缓解；撞号不致命（slug 区分）。仓里 391 撞号是先例。不做分布式锁。
- **孪生合同**：共享节改一处必须复跑单文件＋集两套钉死测试。
- **缓存前缀**：enter/exit 描述、PlanHandoffQualityPrompt 未动；集契约在提醒（调用方追加），office golden 刻意不动。
- **web dock 眼睛**：打开 sessionPlans 最新文件——共享目录里可能是 improve 的文件；后续可让 dock 优先打开本会话归属（前端改动，另立项）。
- **旧 state 区文件**：彻底删除路径模式后，磁盘上遗留的 `~/.forebrain/plans/<key>/<sid>/` 不再被读取，也不迁移（owner 明令）。owner 可自行清理。
- **计划号**：395 顺延 394；391 碰撞仍待 owner 裁决，与本计划无关。