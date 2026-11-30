# 395 — Plan 模式计划文件统一到项目工作区 plans/（删除 state 区路径模式，按会话归属，复用 improve 结构）

- **Planned at commit**: `8189b1e8`（dev，2026-11-29）
- **Status**: DONE（2026-11-30 execute＋tech lead APPROVE；见文末「Implementation Status」）
- **类别**: Feature ＋ 架构重构（plan 模式存储层重架构）
- **优先级**: P1
- **工作量**: L（偏大：存储层重写＋接线＋写入守卫＋数十个既有测试迁移）
- **风险**: **HIGH**（放宽 plan 模式「项目只读」安全不变量；删除一条有文档裁决的隔离机制；共享目录编号竞态；项目内 plans/ 的 symlink 边界）
- **依赖**: 004（每会话计划目录，已 DONE）将被本计划**取代/删除**；368（显式技能闸门）、387/390/391（scratch 边界）保留。
- **复核修订**: v2（2026-11-29 review-plan，基线 `8189b1e8` 实读核验＋冷读批判后原地修订）。修订要点：步骤序改 add→switch→delete（原 Step 1 删旧 API 会令后续包级闸门编译红）；补漏生产调用方（TUI 两处 AgentContextForProject、chat_surface PlanScope/PlanReviewRun、turn/model.go StatusSource、migrate writeExtractedPlan）；README.md 排除归属（否则单计划分支恒死、共享索引灌进审批卡）；plans/ 目录级 symlink 逃逸防线；Switch 仅 agent→plan 清归属；集合同/提醒/exit message 全部逐字定稿；S1 断言路径、FAKE_DUMP_DIR 复用、tsbuildinfo 回归脏文件等验收修正。详见 plans/README.md 复核条目。

---

## owner 裁决（本计划的承重前提，执行器不得更改）

1. **统一生成路径**：plan 模式的计划文件直接写进**当前项目工作区**的 `<projectRoot>/plans/`，与内置 audit/improve 技能**共享同一目录和同一 `README.md` 索引**，完全复用其命名/索引/组织规则（`NNN-<slug>.md` 单调编号＋`README.md` 索引＋状态表）。
2. **彻底删除旧路径模式**：删除 state 区每会话路径 `<stateRoot>/plans/<projectKey>/<sessionID>/`（例：`~/.forebrain/workspace/plans/-Users-doudou-workspace-unionj-cloud-forebrain-harness/cli-c85e7476-…`）。**不留 legacy 回退、不做迁移**（owner 明令「彻底删除」）。
3. **共享目录＋按会话归属**（owner 在澄清问答中选定）：目录与 README 共享、编号单调；但**每个会话记住自己本次写的计划文件**，审批/评审/执行**只认本会话 authored 的集**，绝不把 /improve 或别的会话刚写的文件当成你的当前计划。新增会话级计划归属字段。

## 0. 漂移检查（开工第一步）

基线 `8189b1e8`。在**执行器隔离 worktree**（从 HEAD 新建）里运行：

```bash
git rev-parse --short HEAD   # 起草时 == 8189b1e8；执行时 HEAD 可能已前进，不以 SHA 相等为闸门
git status --porcelain -- pkg/state pkg/tool pkg/run pkg/process pkg/turn pkg/gateway pkg/tui pkg/agent pkg/migrate cmd
git diff 8189b1e8 -- pkg/state/plan.go pkg/state/mode.go pkg/process/session_context.go pkg/tool/state.go pkg/tool/session_tools.go pkg/tool/shell_tool.go pkg/tool/file_tools.go pkg/run/config.go pkg/turn/approval.go pkg/turn/executor.go pkg/turn/model.go pkg/gateway/api_extra.go pkg/migrate/codex_assets.go
```

- 期望：worktree 内这些目录 status 无输出。**判据是内容**：HEAD 前进但 in-scope 承重内容未变 → 正常继续；承重摘录（§2）实质变化 → **STOP 报告**，不即兴适配。
- **已知 committed 漂移（预期，非 STOP）**：起草后主树落了一笔并行 WIP `9cfe24ad`（chore: land pending WIP ahead of VS Code Codex-model rewrite），其中 `pkg/gateway/api_extra.go` 的改动集中在 :7137 起的 projectRow/handleProjectsList（require_dir/visibleProjects），**与本计划承重面无关**；本计划引用的 api_extra.go 锚点（:3098/:3125/:3138/:3162/:4588/:4883/:5274）已在 `9cfe24ad` 上复核——行号与内容均未变。执行时 `git diff 8189b1e8 -- pkg/gateway/api_extra.go` 非空属预期；若 diff 触及 plan 相关 handler（handleSessionPlanMarkdown/handleSessionPlans/handleSessionApprovalRequest/AgentContextForProject 调用点）的承重内容 → 按符号重新定位并核对摘录，实质不符才 STOP。
- **主树脏文件说明**：起草时主树带计划 394 的未提交 frontend/VS Code 改动，以及 `pkg/gateway/api_extra.go`、`pkg/gateway/api_extra_test.go`、`plans/README.md` 的未提交改动（并行会话工作），均与本计划无关，不许删/改/stash/提交。执行在从 HEAD 新建的 worktree 里，那些改动不带进来；「零 diff」判据以 worktree 为准。**复核/起草侧核对锚点一律 `git show 8189b1e8:<path>`，不读主树工作副本。**

## 1. Why this matters

owner 用 `/improve` 产出 `plans/NNN-*.md`＋`plans/README.md`；同时用产品内 plan 模式规划工作。今天这是**两个世界**：improve 写进**项目工作区** `plans/`，plan 模式写进 **state 区** `<stateRoot>/plans/<key>/<session>/`（stateRoot＝`<home>/workspace`，即 `~/.forebrain/workspace/plans/…`）。owner 要统一成一个世界——plan 模式的产出落进项目 `plans/`、维护同一个 README 索引、同一套 NNN 命名，所有计划（无论来自 improve 还是交互式 plan 模式）同目录、同编号、同索引。

附带解决原始痛点：大架构/系统性重构/复杂功能需要**跨多期的多份计划**。统一后一次 plan 会话可产出多份 `NNN-<slug>.md`（一个计划集），README 索引按执行序＋依赖＋状态表组织，审批/评审/执行覆盖本会话的整集。

**为什么是 HIGH 风险**：这推翻两条有文档裁决的设计——
- [session_context.go:26-28](file:///Users/doudou/workspace/unionj-cloud/forebrain-harness/pkg/process/session_context.go#L26)：「allowed plan path 是会话自己的计划目录……两个会话 never share a writable region」（每会话隔离）。
- [session_context.go:51-55](file:///Users/doudou/workspace/unionj-cloud/forebrain-harness/pkg/process/session_context.go#L51) ＋ [state.go:1118-1131](file:///Users/doudou/workspace/unionj-cloud/forebrain-harness/pkg/tool/state.go#L1118)：计划目录在 **state 区**，plan 模式因此对**项目只读**。

统一进项目 `plans/` 必然放宽「项目只读」为「项目内仅 `plans/` 可写，其余只读」（与 improve 自身规则一致），并用**会话归属**取代「目录隔离」来防串扰。执行器必须把这两处不变量的改写当作核心安全改动对待，测试先红后绿。新增攻击面：`<project>/plans/` 由项目内容控制（恶意仓库可带目录 symlink），§3.1 的解析防线是承重安全改动。

## 2. Current state（摘录经复核者于基线 `8189b1e8` 实读核实）

### 2.1 旧存储层 — `pkg/state/plan.go`（**末步整体删除其路径模式**）

```go
func PlanDirForProject(workspaceRoot, projectKey string) string {
	root := strings.TrimSpace(workspaceRoot)
	key := sanitizeSegment(projectKey)
	if key == "" {
		return filepath.Join(root, "plans")
	}
	return filepath.Join(root, "plans", key)
}
func PlanDirForSession(workspaceRoot, projectKey, sessionID string) string {
	return filepath.Join(PlanDirForProject(workspaceRoot, projectKey), planSessionSegment(sessionID))
}
func PlanPathForSession(workspaceRoot, projectKey, sessionID string) string {
	dir := PlanDirForSession(workspaceRoot, projectKey, sessionID)
	if f := newestMarkdown(dir); f != "" { return f }
	return filepath.Join(dir, "plan.md")
}
```

`sanitizeSegment`（:84-99）与 `planSessionSegment`（:57-71）仅被上述两函数使用（grep 证实），随旧 API 一并删除。**不存在 `sanitizeSessionDir` 这个符号**（v1 稿误名）。`isPlanMarkdown`（:104-113）非隐藏/非目录/`.md` 大小写无关；`newestMarkdown`（:117-139）按 mtime；`PlanFile{Path,Name,UpdatedAt,Markdown}`（:145-150）；`maxListedPlanBytes = 1<<20`（:155）；`PlansForSession`（:159-199）历史列表；`GetPlanForSession`（:203-213）/`SetPlanForSession`（:217-221，**零生产调用方**，仅测试用）；`CopySessionPlans`（:227-265，/fork 保 mtime，唯一生产调用方 executor.go:1110）；`ImplementationHeading = "## Implementation Status"`（:273）；`HasImplementationRecord`（:279-286）。包 doc（:11-15）「无 sidecar/无写入钩子」、`RemoveSessionStateFiles` 注释（mode.go:184-187）「plans 不删，owner 2026-10-09」——**这些裁决随路径模式删除一并更新**。

### 2.2 接线 — `pkg/process/session_context.go:59`（**改**）

```go
agCtx = tool.WithAllowedPlanPath(agCtx, state.PlanDirForSession(stateRoot, projectKey, tool.PlanSessionIDFromContext(agCtx)))
```

`AgentContextForProject(base, stateRoot, sid, projectKey)` 当前**不接收项目根**。生产调用方共 **8 处 7 文件**（grep 穷举证实；v1 稿漏 TUI 两处、误列 channels.go——channels.go 零命中，不是调用方）：
- `pkg/process/run_executor.go:137`（`x.env.stateRoot()` / `x.env.SessionProjectKey`；`Deps.ProjectRoot` 存在）。
- `pkg/gateway/approval.go:611`、`run_control.go:1581`、`api_extra.go:4883`＋`:5274`、`server.go:2582`（`s.stateRoot()` / `s.sessionProjectKey`）。
- `pkg/tui/chat_session.go:2547`、`pkg/tui/chat_turn.go:822`（`s.stateRoot()` / `runnerProjectKey(s.runner())`）。

**项目根必须显式传参**：`tool.WithProjectRoot` 仅在 run 路径设置（`pkg/run/runner.go:1537`、`subagent.go:1699/1969/2671`），在上述 agBase 构造**之后**，gateway/TUI 的 base ctx 不携带它。项目根解析复用既有 seam：gateway 用 `s.Projects.ProjectForSession(ctx, sid)`（与 `gate.ProjectRoot` 同源，gateway/approval.go:63-72）；TUI 用 runner 的项目根（`runnerProjectKey` 同源 accessor）。`tool.WithProjectRoot`/`ProjectRootFromContext`（state.go:616/623）在**工具执行 ctx** 里可取（run 路径已设），enter/exit/shell env 用它。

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

持久化于 `<stateRoot>/state/modes/<sid>.json`（`modePath`:59-65）；`Get`/`Set`（:67-101，Set 整条覆盖）；`Switch`（:116-140）进 plan 模式时**无条件**清 `HasExitedPlan/PlanKeptOnly/PlanHandOff`（:124-131，含 plan→plan）——归属字段改为**仅 agent→plan 清**（§3.2）。`KeepPlanOnly`/`HandOffPlan`（:144-162）走 Switch。`RemoveSessionStateFiles`（:188-199）删 mode/todo/intermediate，**不删 plans**（注释 :184-187 引 PlanDirForSession，需更新）。`HasExitedPlan` 注释（:27-30）描述重入读旧计划——随新语义更新。

### 2.4 写入守卫 — `pkg/tool/state.go`（**放宽到项目 plans/＋symlink 防线在接线层**）

```go
func (s *State) GuardWrite(ctx context.Context, absPath string) error {
	planTarget := isSanctionedPlanWrite(ctx, absPath)
	mode := strings.ToLower(strings.TrimSpace(ModeFromContext(ctx)))
	if mode == "plan" && !planTarget {
		if !s.planModeScratchTarget(absPath) || s.ProtectedWriteReason(ctx, absPath) != "" {
			return fmt.Errorf("plan mode: write blocked (only the plan directory and OS temp scratch are writable); call exit_plan_mode first")
		}
	}
	// … review scope / isolated worktree / batch workspace confinement 原样 …
}
```

`isSanctionedPlanWrite`（:1234-1246）：**先纯词法** `isWithinDir(cleanAbs, cleanAllowed) || cleanAbs == cleanAllowed` 放行，symlink 归一化父目录比较只是**额外放行**（不是拒绝）；`isWithinDir`（:1326-1342）纯 `filepath.Rel`，拒子目录/目录本身/越界。`ProtectedWriteReason`（:1201-1219）sanctioned 短路返回 ""。`atomicWrite`（file_tools.go:1163-1180）tmp 建在 `filepath.Dir(target)` 再 rename——**跟随目录级 symlink**。因此 allowed plan path 的**取值**必须保证解析后仍在项目内（§3.1），守卫逻辑本身不改。GuardWrite 头注释（:1119-1122）描述旧 state 区位置（「~/.forebrain/workspace/plans/…」）——随改。`tool.State` 持 `processStateRoot`（:140）与 `fileChangeRecorder`（:134）；`st.mu` 存在（SetRuntimeSessionMode 用）。`SetRuntimeSessionMode`（:379-398）/`ContextWithRuntimeSessionMode`（:400-426）在 run 内传递 mode＋planPath。

### 2.5 enter/exit 工具 — `pkg/tool/session_tools.go`

`newEnterPlanModeTool(st, stateRoot, projectKeys...)`（:379-459）：闭包持 `stateRoot`；`isReentry := prev.HasExitedPlan`（:420）；`state.Switch`（:426）；`planDir := state.PlanDirForSession(...)`（:430）；`st.SetRuntimeSessionMode(ctx, sid, "plan", planDir)`（:431）；`existingContent, _ := state.GetPlanForSession(...)`（:435，**Switch 之后读**）；`nextSteps`（:438 默认/:445 重入/:447 有计划）叫模型「create a NEW <descriptive-name>.md plan file inside plan_dir」。结果 `{mode, plan_file, reason, next_steps}`。

`newExitPlanModeToolFor`（:710-858）：`planDir`（:772）/`planFile := state.PlanPathForSession(...)`（:773）；三分支 hand-off（:788-813）/keep-only（:814-833，`registerKeptPlanArtifact`:534，唯一调用方 :828）/普通批准（:835-855）。普通批准 message/on_completion 被测试逐字钉死（session_tools_test.go:764/855，on_completion :767/852）。`enterPlanModeDescription`（:348-360）/`exitPlanModeDescription`（:362）在**缓存 tools 前缀**——不改（plan 368）。

执行合同 `planExecutionContractFormat`（:577-609）/`planHandOffContractFormat`（:628-688）是**整块常量**（孪生合同，"must move with it when either changes"）；**基线不存在共享节常量**（`planExecuteContractSection` 等 grep 零命中）——§3.8 的提取是**创建动作**。`ApprovedPlanExecutionPrompt`（:614）/`HandOffPlanExecutionPrompt`（:696）。钉死测试 `TestApprovedPlanExecutionPromptContract`（session_tools_test.go:780）/`TestHandOffContractRendersVerbatim`（:987-1066）。exit/批准测试块实际 **:675-962**。

### 2.6 提醒/循环/审批/表面（复核证实事实）

- `pkg/run/config.go`：`planModeLLM.Execute`（:762-851，planDir:815、planFile:816、planExists:817-820、**`ctx = tool.WithAllowedPlanPath(ctx, planDir)`:829**、reminder:844-847）；`executeImplementationPhase`（:911-950，planDir:913、**WithAllowedPlanPath:916**、GetPlanForSession:927、HasImplementationRecord 早退:928-930、节流:931-934、planFile:935、builders:936-946）；标记 `planImplementationReminderMarker`（:955）；`buildPlanModeReminder`（:1096-1217，sparse 无计划:1147-1151、exists 串:1154-1157、reentrySection:1159-1167、历史节:1176-1182、Phase4:1192、末尾 `+ agent.SinglePlanModePrompt`:1216）；office 常量（:1226-1286，其中 :1237「The most recently modified .md file is the one shown for approval」）golden 钉死（config_test.go:2083 只钉四个 format 常量）；`buildOfficePlanModeReminder` 末尾也拼 `agent.SinglePlanModePrompt`（:1323）。`analyzePlanReminders`:1044、`analyzeImplementationReminders`:960、`stableReminderForRun`:885。
- `pkg/agent/advisor_prompts.go`：`SinglePlanModePrompt`（:51-55，标题「## Single-plan workflow」，正文含 "Write one plan…"）只进提醒不进系统提示（生产引用仅 config.go:1216/:1323）；`TestAdvisorPromptSelfContained`（advisor_prompts_test.go:76-101，禁词表 :81-92：SKILL.md/.claude/~/.forebrain/forebrain.yaml/http(s):///供应商名/内置工具名，大小写不敏感 Contains）；`PlanHandoffQualityPrompt`（:34-49，缓存，:48 已有 "monotonic NNN-short-slug.md names and an index with … TODO/IN PROGRESS/DONE/BLOCKED/REJECTED status" 词汇）——**不改**。
- `pkg/turn/approval.go`：`PendingApprovalGate.PendingForRun`（:1934）内 `req.PlanFilePath`（:1996，req 是 `*ToolApprovalRequest`）；`PlanScope` 是 gate **字段**（:1884，签名 `(ctx, sessionID) (stateRoot, projectKey string)`，唯一调用点 :1995；注入方 gateway/approval.go:43＋tui/chat_surface.go:606；测试桩 approval_test.go:757/1315）；**`ProjectRoot` 字段已存在**（:1890-1894，注入 gateway/approval.go:63＋tui/chat_surface.go:621）——复用它，PlanScope 签名不动。`RunPlanReview`（:1754-1839，GetPlanForSession:1809、Request:1827-1832）；`PlanReviewRun`（:1704，含 StateRoot/ProjectKey，构造方 api_extra.go:4885＋chat_surface.go:1212）；`Request{Plan,PlanPath,Model,Again}`（:1033-1046）；`MaxPlanChars=24000`（:1010）；`writePlanSection`（:1098-1130，:1103「The plan file is %s: the conversation's own plan file, **kept outside the project**, and the document the user is asked to approve.」——新布局下此句为假，须改；无测试钉该句，grep 证实）。`BuildReReviewPrompt` 共享同节。
- `pkg/turn/model.go:939`：`BuildStatusReport` 用 `GetPlanForSession(src.StateRoot, src.ProjectKey, sid)` 置 `rep.Work.PlanSet`；`StatusSource` 构造方 gateway/slash_handlers.go:92＋tui/chat_slash.go:117（**需加 ProjectRoot**）。
- 表面：TUI `overlays.go` approvalPlanContent（:2422-2432）/approvalPlanFilePath（:2434-2451，已有 ToolInputJSON plan_file fallback :2440-2450）；`chat_surface.go:600` 注释引 PlanPathForSession（随改）、:1212 PlanReviewRun 构造。网关 `api_extra.go` handleSessionApprovalRequest（:4588-4671，plan_text:4618-4623）/handleSessionPlanMarkdown（:3098-3132，读 :3125）/handleSessionPlans（:3138-3188，**Path＝`filepath.Rel(stateRoot, p.Path)`:3178**，注释「so the user's home directory never reaches the browser」；前端仅显示用，useSessionPlans.ts/PlanApprovalDock.vue 实读证实）；`executor.go` execPlan（:419-458，**仅 agent→plan 才 Switch**:427-430，裸 /plan 读 :441）；shell env `shell_tool.go:30-51`（planFile:= :45、**FOREBRAIN_PLAN_FILE 发射 :47、FOREBRAIN_PLAN_DIR 已存在 :48**）。
- /fork：`executor.go:1110` `state.CopySessionPlans(stateRoot, ctx.projectKey(), src, dst)`。
- migrate：`pkg/migrate/codex_assets.go:533-570 writeExtractedPlan` 用 `PlanDirForProject`(:535)/`PlanDirForSession`(:537)＋`os.WriteFile`，三态幂等（up-to-date/diverged/installed）＋ledger 记录 Name/Path/BodySha256；调用方 assets.go:1039（无项目无会话）/:1048（Claude，有 `session.Cwd` 真根）、codex_assets.go:469（`projectKey = memory.ProjectKey(memory.ProjectRoot(cwd))`:457）。
- 测试辅助：`hasToolNamed` 是生产代码（orchestration_llm.go:**2916**，不可重定义）；capturingLLM（orchestration_llm_test.go:**2877**）/setMode（:**2910**）。

## 3. 设计契约（执行器照此实现）

### 3.1 存储位置：项目工作区 plans/，删除 state 区模式

- 计划目录＝`<projectRoot>/plans/`。平铺 `NNN-<slug>.md`＋`README.md`，与 improve 同目录同结构。
- **symlink 防线（承重安全改动）**：`PlanDir(projectRoot, stateRoot)` 在项目根非空时，把 `<projectRoot>/plans` 经 symlink 解析（复用 `normalizeRootPath`/`PathWithinRoot` 的最深存在父目录解析，目录尚不存在时按父目录判定），**解析后必须仍在解析后的项目根内**；否则（plans 是逃逸 symlink，如恶意仓库带 `plans -> ~/.forebrain`）回退 `<stateRoot>/plans`。理由：`isSanctionedPlanWrite` 词法先行＋`atomicWrite` 跟随目录 symlink（§2.4），allowed path 本身若解析出项目，plan 模式可无审批写项目外（含 home）。守卫逻辑不改，防线在取值层。
- 项目根为空（gateway/channel 无 launch-project）时的兜底：`<stateRoot>/plans/`（**仅此一档**，非每会话子目录）。这是唯一保留 state 区的情形。执行器若发现无项目根场景占比高到需要别的方案 → STOP 报告。
- **删除**（末步，§7 Step 10）：`PlanDirForProject`/`PlanDirForSession`/`PlanPathForSession`/`GetPlanForSession`/`SetPlanForSession`/`PlansForSession`/`CopySessionPlans`/`sanitizeSegment`/`planSessionSegment` 整体删除，**不留旧签名兼容壳**（owner：彻底删除）。调用方在 Steps 3-9 先切到新名 API（§3.4），删除时零引用。

### 3.2 会话归属（防串扰的核心）

- `state.State` 加字段：

```go
// PlanFiles are the absolute paths of the plan files THIS conversation authored
// in the project's plans/ directory during the current planning episode. The
// project plans/ directory is shared with the improve skill and other
// conversations; ownership — not "newest in the directory" — is what makes a
// plan this conversation's current plan, so approval/review/execution never
// pick up another writer's file. README.md is the shared index, never a phase:
// it is not recorded here. Cleared when enter_plan_mode starts a fresh episode
// (agent -> plan); a plan -> plan transition keeps the episode's ownership.
PlanFiles []string `json:"plan_files,omitempty"`
```

- `Switch`（mode.go:124-131）：**仅当 `cur.Mode != ModePlan`**（agent→plan，含重入）时 `next.PlanFiles = nil`（新 episode）；plan→plan 保留（模型在 plan 模式里误调一次 enter_plan_mode 不得抹掉本 episode 已写的集）。重入（agent→plan）清＝owner「重新规划＝新集」；旧文件仍在磁盘与 README，只是不再归属本会话。同步更新 `HasExitedPlan` 注释（:27-30）。
- **归属记录钩子**：新增 `tool.State.RecordPlanWrite(ctx, absPath)`——当一次**被放行的计划写入**成功（write_file/edit_file/apply_patch 的成功路径），把 absPath 去重追加进本会话 `PlanFiles` 并持久化。规则：
  - 仅当 `isSanctionedPlanWrite(ctx, absPath)` 为真且 mode==plan 时记录；**`filepath.Base(absPath) == "README.md"` 永不记录**（索引不是阶段；否则每个 episode 写 README 都令 owned≥2，单计划分支恒死、共享索引被当阶段灌进审批卡）。
  - 用 `tool.State.processStateRoot`（:140）＋`PlanSessionIDFromContext(ctx)` 定位 mode 文件；**在 `st.mu` 内** Get→append→Set（`state.Set` 整条覆盖，无锁读改写会丢并行子代理的归属；子代理经 PlanSessionIDFromContext 共享父会话归属）。跨进程同会话残余竞态记 §12。
  - 落点：file_tools.go 的 write_file（recordFileChange :1107 附近）/edit_file（:1355 附近）/apply_patch（:1961-2011 附近）成功返回前。apply_patch 经 shell_tool.go:131 拦截走 file_tools（GuardWrite :1786/:1808 适用），是文件工具路径。apply_patch 的 delete/move：delete 不记（解析层过滤已删文件）；move 记目的路径。若这些工具拿不到 stateRoot → 用 `processStateRoot`；若仍不可达 → **STOP 报告**，不要即兴把钩子塞进 GuardWrite（守卫是纯检查，不应有持久化副作用）。
  - 持久化复用 `state.RecordPlanOwnership(stateRoot, sid, absPath)`（新 helper，Get→去重 append→Set；migrate 也用）。
- **当前计划解析＝归属口径**：`PlanSetForSession(projectRoot, stateRoot, sid)` 读 `State.PlanFiles`，过滤出仍存在于 `PlanDir(projectRoot, stateRoot)` 正下方的 **regular**（`DirEntry.Type().IsRegular()`，拒 symlink——防 owned 文件被换成 symlink 后 Document 读出界内容）、非 README.md 的 `.md` 文件，去重，按 NNN 数字序（无 NNN 前缀的按名字排在后）。**不解析共享 README 的链接来定成员**——README 是全项目索引（含 improve 的几百份），成员只认本会话归属。这使串扰在解析层就不可能发生。

### 3.3 计划集结构（完全复用 improve plans/ 约定）

- **索引**：`<projectRoot>/plans/README.md`——全项目共享索引，plan 模式与 improve 共同维护。组织规则复用 improve：执行/优先顺序、依赖图、状态表（列至少 `# / 标题 / 依赖 / 状态`，状态词表 **TODO / IN PROGRESS / DONE / BLOCKED / REJECTED**，执行器随各期落地回写状态列）。plan 模式产出计划时**追加/更新自己的索引行**，不删改 improve 的行。README 写入经文件工具（sanctioned），但**不记归属**（§3.2）。
- **阶段/单计划文件**：`NNN-<slug>.md`，NNN 单调递增（读现有 `plans/` 的最大 NNN＋1 续号；与 improve 共号段）。每份自身遵循同一 plan-template（drift check / Status / Why / Current state 摘录 / Commands / Scope / 带 Verify 的有序 Steps / Test plan / Done criteria / STOP / Maintenance）。
- **集 vs 单计划**：一次 enter→exit episode 内本会话归属的**阶段文件数**（README 除外）＝1 → 单计划；>1 → 计划集（多期）。执行序＝NNN 序。写 001＋README 仍是单计划（测试钉死）。
- **编号竞态**：并发会话/improve 可能撞号（仓里已有 391 撞号先例）。缓解＝写前扫 max＋1；撞号不致命（文件名含 slug，README 行可区分）。列为已知限制（§12），不做分布式锁。
- **状态表供 owner 阅读；机器实现循环仍以各期 `## Implementation Status` heading 闭合**（无状态推导，不读表）。

### 3.4 新存储 API（`pkg/state/plan_set.go` 新增；旧 plan.go API 末步删除）

```go
// PlanDir returns the project's shared plan directory: <projectRoot>/plans.
// projectRoot empty falls back to <stateRoot>/plans (the one remaining state-area
// case, for gateway/channel runs with no launch project). A plans/ symlink that
// resolves outside the resolved project root also falls back to <stateRoot>/plans
// (the guard admits whatever this returns; the value must stay inside the project).
func PlanDir(projectRoot, stateRoot string) string

// PlanSet is the plan material a conversation's approval/review/execution cover,
// resolved by OWNERSHIP (State.PlanFiles), never by "newest in the shared dir".
// README.md is never a phase.
type PlanSet struct {
	Entry  PlanFile   // single: the file; set: README.md index (if present) else newest owned
	Phases []PlanFile // set: the owned NNN files in execution order; single: nil
}
func (s PlanSet) IsSet() bool          // len(Phases) > 0
func (s PlanSet) EntryPath() string    // navigation/approval-path surface
func (s PlanSet) PhasePaths() []string
func (s PlanSet) CurrentPath() string  // newest OWNED phase by mtime; empty set: EntryPath
func (s PlanSet) Document() string     // single: Entry text trim; set: owned phases concatenated (never README content)
func PlanSetForSession(projectRoot, stateRoot, sessionID string) PlanSet

// PlansForProject lists every non-hidden .md directly in PlanDir (README included),
// newest first, for the web history browse. "Current" stays ownership-resolved.
func PlansForProject(projectRoot, stateRoot string) ([]PlanFile, error)

// CopySessionPlanOwnership copies the source session's PlanFiles to the target's
// mode file (/fork: shared project files, copied ownership).
func CopySessionPlanOwnership(stateRoot, fromSessionID, toSessionID string) error

// RecordPlanOwnership appends absPath (dedup) to the session's PlanFiles via
// Get -> append -> Set. Callers serialize (tool.State.mu); README.md is skipped.
func RecordPlanOwnership(stateRoot, sessionID, absPath string) error
```

- `PlanSetForSession`：`owned := state.Get(stateRoot, sid).PlanFiles` → 过滤（§3.2）→ 去重 → NNN 序。空 → `PlanSet{Entry: PlanFile{Path: filepath.Join(PlanDir, "plan.md")}}`（Document ""，"no plan yet"）。1 个 → Entry=该文件。>1 → Phases=owned 全部，Entry=README.md（存在时）否则 owned[0]。
- **Entry=README 仅作导航/审批路径表面**（plan_file/PlanFilePath/FOREBRAIN_PLAN_FILE）；提醒头的 "current plan file" 用 `CurrentPath()`（最新归属阶段，§3.10）；审批卡/评审/plan-md 的**内容**一律 `Document()`，**绝不渲染整份共享 README**（那会把 improve 的几百份索引灌进审批卡，也是 prompt-injection 面）。
- `Document()`：单计划＝`strings.TrimSpace(Entry.Markdown)`（与今天 GetPlanForSession 同形）；集＝按序拼接各 owned 阶段，每段前 `\n\n---\n\n**Plan file <i>/<N>: <name>**\n\n`（`<name>`＝base 文件名；渲染契约，测试钉死）。**总量上限** `maxPlanDocumentBytes = 1<<20`：超限时截断最后一段文本并追加逐字标记 `\n\n[truncated: the set continues in the plan files listed above]`（每文件仍沿用 `maxListedPlanBytes` 1MB 上限，超限 Markdown 留空）。
- 旧名 `GetPlanForSession`/`SetPlanForSession`/`PlansForSession`/`CopySessionPlans` **不重写、直接删除**（Step 10）：调用方改用 `PlanSetForSession(...).Document()`/`PlansForProject`/`CopySessionPlanOwnership`；migrate 直接写文件＋`RecordPlanOwnership`（§3.12），不需要 SetPlanForSession。

### 3.5 写入守卫放宽（核心安全改动）

- 接线（§3.6）把 allowed plan path 设为 `PlanDir(projectRoot, stateRoot)`（含 §3.1 symlink 解析回退）。`isSanctionedPlanWrite`/`isWithinDir` **逻辑不变**：只放行该目录正下方文件。于是 plan 模式可写项目 `plans/`，项目其余仍只读（GuardWrite:1124-1131 的 `!planTarget` 分支照旧拒绝）。
- `ProtectedWriteReason`（:1201-1219）：`isSanctionedPlanWrite` 为真返回 ""（已有）——项目 plans/ 写入不再触发保护审批。项目根恰在 home 内时 sanctioned 短路同样生效（与旧 state 区计划同机制）；执行器确认 `IsProtectedMetadataPath`/`PathInsidePrimaryHome` 不误伤，若误伤 → STOP 报告边界。
- GuardWrite 头注释（:1119-1122）更新为新位置描述。
- **测试先红**：新增「plan 模式可写 `<project>/plans/x.md`、拒写 `<project>/src/x.go`、拒写 `<project>/plans/sub/x.md`（子目录）、拒写越界、**plans 为逃逸 symlink 时 allowed path 回退 stateRoot/plans 且 `<project>/plans/x.md` 被拒**」矩阵；旧「项目只读」断言按新不变量改写。

#### 3.5.1 shell 写计划目录的不变量（归属完整性的承重前提，执行器必须保持）

`RecordPlanWrite` 只挂在 write_file/edit_file/apply_patch 成功路径，**shell/process 命令不经它**（`recordFileChange` 同样只被 file_tools.go 调用，shell 从不进文件改动账本——既有事实）。归属之所以**完整**，靠的是下面这条不变量：**plan 模式下 shell 默认写不进计划目录**，于是文件工具是计划文件的**唯一**作者路径。实读核实（基线 `8189b1e8`）：

- 沙箱路径（常规，非 danger-full-access）：plan 模式 `shellSandboxProfile` 置 `readOnlyWorker=true`（shell_tool.go:1757-1759）→ `ProfileReadOnly`。其写例外集 `readOnlyExtraWriteRoots`（:1797-1810）＝结构化 grants＋review scope＋`planModeScratchWrites`（:1781-1786，仅 `safety.ShellScratchRoots()`＝OS temp＋/tmp，再剔除含 state 根者）。**计划目录不在其中**。`promoteReadOnlyWriteScope`（:1863-1877）把这组例外设为**整份**策略（`exclusiveWritablePaths=true`），项目其余不可写。故 shell 写 `<project>/plans/x.md` 被沙箱拒。
- danger-full-access 路径（无沙箱）：`planModeShellGate`（:1927-1952）用 `ShellScratchWriteVerdict(cmd, ShellScratchRoots(), cwd)`，roots 仅 temp/tmp。写计划目录＝Outside → **Refuse**；不可证明＝Ask。故 shell 写计划目录默认仍被拒。
- 结论：把 allowed plan path 从 state 区移到 `<project>/plans/` **只改 GuardWrite（文件工具）的取值**，**绝不**把计划目录加进 shell 的写例外集或 scratch 证明的 roots。两条 shell 防线照旧把计划目录挡在外面，归属钩子因此覆盖全部计划作者路径。

**已知窄缝（§12，不关闭）**：
1. 用户**批准**一条不可证明的 shell 写（Ask→批准，`ApprovedActionIDFromContext` 置位，:1766-1768/:1937-1939）会把 profile 升为 workspace-write，该命令可能落进计划目录而**不被归属**。「批准即逃生舱」哲学的既有后果。缓解＝提醒词 steer「用 write_file 写计划、不要用 shell 建」；**不**尝试对共享目录里的不透明 shell 写做自动归属（before/after 快照在共享目录里有并发竞态，会重新引入串扰）。若 owner 要彻底关闭此缝 → 另一条裁决，**STOP 确认**，不在本计划擅自改 `planModeShellGate` 的批准分支。
2. scratch 证明在 depth0 按 **cwd** 收窄 roots（shell_scratch.go:135-142）：项目恰位于 OS temp 下（验收环境正是如此）且命令 cwd 在项目外（如 `cd /tmp && printf x > $PROJ/plans/x.md`）时，含项目的 scratch root 不被剔除，gate 可能 Allow 而落 plans/ 不归属。沙箱路径用 `scratchRootsOutsideState`（AllowedRoots 基）不受此影响。T39b 钉成已知缝；S5 保持 cwd=$PROJ。

### 3.6 接线（session_context.go ＋ 8 调用方 ＋ config.go 两处）

- `AgentContextForProject` **增项目根入参**（显式传参，§2.2：base ctx 不携带）：

```go
agCtx = tool.WithAllowedPlanPath(agCtx, state.PlanDir(projectRoot, stateRoot))
```

- 8 调用方（§2.2）传入项目根：run_executor 用 `x.env`/`Deps.ProjectRoot`；gateway 五处用 `s.Projects.ProjectForSession(ctx, sid)`（与 gate.ProjectRoot 同源，可提一个小 helper 复用）；TUI 两处用 runner 的项目根（与 `runnerProjectKey` 同源 accessor）。`AgentContext`（session_context.go:15）委托照旧（projectRoot 空→兜底）。
- **`pkg/run/config.go:829` 与 `:916` 的 `WithAllowedPlanPath(ctx, planDir)` 同步改 `PlanDir(projectRoot, stateRoot)`**（这两处在 run 内重设 allowed path，漏改则提醒驱动的 plan 模式写入仍被旧值挡）。projectRoot 取 `tool.ProjectRootFromContext(ctx)`（run 路径已设，runner.go:1537）。
- `SetRuntimeSessionMode`/`ContextWithRuntimeSessionMode` 传的 planPath 改为项目 plans/ 目录（enter 工具 :431、exit 三分支）。

### 3.7 提示词（命名/编号/README 维护＋集契约；全部逐字定稿）

- `SinglePlanModePrompt`（advisor_prompts.go:51-55）**整体替换**为下述常量（工具中立，禁词表已实跑零命中），标题 "## Plan workflow"：

```
## Plan workflow

When the user already describes the change, skip the broad audit and findings selection and investigate only enough to specify it. Resolve ambiguities from the project first, then ask every remaining question that materially changes the work or creates real risk in one interaction, each with a recommended answer. Write the plan to the handoff quality bar into the project's plans/ directory - the rest of the project stays read-only in plan mode (OS temp scratch is writable) - and do not implement it before approval. A focused change is one plan file named NNN-<slug>.md, continuing the monotonic numbering already in plans/. Work too large for one readable plan - a system-wide refactor, an architecture change, a feature spanning multiple stages - is a plan set: one self-contained NNN-<slug>.md file per phase, plus the shared README.md index that lists the phases in execution order with their dependencies and a status table. Every phase stands alone to the same quality bar.
```

  同步 `pkg/agent/testdata/advisor_prompts.golden.json` 的该键（用探针取准确 JSON 转义，不手敲）。**注意**：office 全量提醒也拼此常量（config.go:1323）——office 随之收到 NNN/集指引；office 四个 format 常量刻意冻结（见下 tradeoff）。
- 全量提醒追加节 `planSetContractSection`（config.go 新常量，**调用方在 buildPlanModeReminder/buildOfficePlanModeReminder 返回后追加**，构建器签名不动，office golden 不动）：

```

## Plans live in the project's plans/ directory

- Plan files are written to <project>/plans/, the same directory and structure the improve skill uses: NNN-<slug>.md files with monotonic numbering and a shared README.md index. The rest of the project is read-only in plan mode.
- Read plans/README.md and the existing NNN files first; continue numbering from the highest NNN + 1. Do not renumber or delete files you did not write.
- One focused change is one NNN-<slug>.md file. Multi-stage work is a set: one self-contained NNN-<slug>.md per phase (001-, 002-, ... in execution order), each following the same plan template as a single plan - drift check, Status, Why, current-state excerpts, commands, scope, ordered steps with verification, test plan, done criteria, STOP conditions, maintenance.
- Maintain README.md as the index: add a row per plan file with its title, dependencies and status (TODO / IN PROGRESS / DONE / BLOCKED / REJECTED), in execution order. Only README.md links to the plan files; plan files refer to each other in plain text.
- Approval, review and execution cover the plan files this conversation wrote. The "current plan file" named above is the most recently modified file you authored; refine it or add phases - your set stays the plan under approval.
```

- 稀疏提醒追加 `planSetSparseNoteFormat`（仅 IsSet 时追加）：` Plan set active: %d files you authored in plans/, execution order by NNN - approval covers your whole set.`
- `buildPlanModeReminder` 措辞更新（**逐字**，其余段落不动；TestCodingPlanReminderUnchanged 是 Contains 断言，下列更新保留其全部钉死短语）：
  - sparse 无计划（:1147-1151）替换为：`"Plan mode active. Write/edit plan files only inside %s - project writes blocked; OS temp scratch ($TMPDIR, /tmp) is writable. No plan file yet: create a NEW NNN-<slug>.md file continuing the highest NNN in plans/ + 1 (write_file creates the directory if it does not exist yet - do not create it with shell). Call exit_plan_mode when plan ready."`
  - exists 串（:1154-1157）替换为：无计划 `"(no plan file exists yet - create a NEW NNN-<slug>.md file continuing the highest NNN in plans/ + 1, e.g. '001-add-auth-validation.md'. The directory may not exist yet: write_file creates the directory on the first plan file, so do not create it with shell)"`；有计划 `fmt.Sprintf("(current plan file %s is the most recently modified file you wrote this episode - edit_file to refine it, or create a NEW NNN-<slug>.md file to start a fresh plan)", planFile)`。
  - 历史节（:1176-1182「## Plan files preserve history」整块）替换为：

```
## Plan files preserve history

- Plans live in the project's plans/ directory, shared with the improve skill's backlog: NNN-<slug>.md files with monotonic numbering and a shared README.md index.
- Continue numbering from the highest NNN already in plans/ + 1. Do not renumber, overwrite or delete files you did not write.
- One focused change is one NNN-<slug>.md file. Multi-stage work is a set: one self-contained NNN-<slug>.md per phase, each following the same plan template.
- To refine a plan you wrote this episode, edit_file it in place; a substantially new plan is a new NNN file.
- The plan files this conversation wrote this episode are the set under approval - ownership, not the newest file in the shared directory, decides what approval, /plan show and status surface.
```

  - Phase 4（:1192）替换为：`Phase 4 - Final Plan: write the plan to a new NNN-<slug>.md file in the project's plans/ directory (or refine the current one). Use clear sections (Context, Approach, Files to change, Verification, Tasks). For a plan set, add the README.md index row for each phase.`
  - reentrySection（:1159-1167）逻辑不动（新归属下 planExists 首轮恒 false，该节自然不渲染，无害）。
- enter 工具 nextSteps **逐字**（§3.9：planExists 恒 false，仅两分支）：
  - 默认：`"Explore the codebase, design the approach, then create a NEW NNN-<slug>.md plan file inside plan_dir, continuing the highest NNN already in plans/ + 1 (choose a slug based on the task, e.g. '001-add-auth-validation.md'). Add its row to plans/README.md. Then call exit_plan_mode."`
  - 重入（isReentry）：`"Re-entering plan mode starts a fresh planning episode. Earlier plans stay in plans/ and its README.md index. Read them first if this continues earlier work; editing a plan file brings it into this episode's set, and a NEW NNN-<slug>.md file (highest NNN + 1) starts a fresh plan. Then call exit_plan_mode."`
- **office tradeoff（刻意）**：四个 office format 常量与 golden 冻结不动（:1237「most recently modified」句在归属解析下措辞陈旧，但 office 归属解析与 coding 同一机制，行为正确）；office 全量提醒经 :1323 继承新 SinglePlanModePrompt＋调用方追加集节。`TestOfficePromptsSayNothingAboutCode` 只扫 office/batch 系统提示，不扫 SinglePlanModePrompt（实读证实）——不红。
- 缓存前缀三常量（enter/exit 描述、PlanHandoffQualityPrompt）**不改**。

### 3.8 执行合同（共享节提取＝创建动作＋集变体；单文件渲染除位置句外逐字节不变）

**提取**（基线无共享节常量，grep 零命中）：从 `planExecutionContractFormat`（:577-609）提取 `planExecuteContractSection`（「## Execute against the approved contract」整块，4 条）与 `planSelfReviewSection`（「## Review your own work before claiming completion」整块）；从 `planHandOffContractFormat`（:628-688）提取 `planHandOffBeforeDispatchSection`（「## Before you dispatch」整块）、`planHandOffExecutorPreamble`（dispatch 第 2 部分逐字 preamble）、`planHandOffReportFormat`（第 3 部分报告格式）、`planHandOffReviewSection`（「## Review: your real job」整块）、`planHandOffVerdictSection`（「## Verdict」整块）。重组单文件两合同，**既有钉死测试立即复跑必须绿**（逐字节守卫）。

**新增集变体**（模型可见，逐字定稿；`%[n]s` 占位符，渲染无 `%!` 残留）：

`ApprovedPlanSetExecutionPrompt(entry string, phases []string) string`——`planSetExecutionContractFormat`，占位符 %[1]s＝索引路径、%[2]s＝阶段路径块（每行两空格缩进，`  <abs>` 以 `\n` 连接）、%[3]s＝`state.ImplementationHeading`：

```
You are the primary executor of an approved plan set. The index is:

  %[1]s

The phase files, in execution order:

%[2]s

They remain writable in this mode; keep each original plan readable beside its implementation record.

You own implementation and review in the current approved workspace. Do not create a separate executor, worktree, branch, commit, merge or push unless the user or approved plan explicitly requires it.

Run each phase's drift check when you start that phase; a later phase's baseline may assume earlier phases landed.

## Execute against the approved contract

<planExecuteContractSection 逐字>

## Review your own work before claiming completion

<planSelfReviewSection 逐字>

## Close the plan loop

Work the phases in the order listed. Before the final answer, mark each plan task done, partially done or not done and append exactly the heading %[3]s to EACH phase file as you finish it. Record what landed and where, every deviation and why, anything not done, and each verification result. Update the README.md status table row for each phase as it lands (TODO / IN PROGRESS / DONE / BLOCKED / REJECTED); do not edit rows that are not yours. The set is complete when every phase carries its record.

Finish with this report structure; omit STOPPED BECAUSE unless stopped:

STATUS: COMPLETE | STOPPED
STEPS: per phase, per step — done/skipped + verification result
STOPPED BECAUSE: the exact condition and observation
FILES CHANGED: list
NOTES: deviations, surprises, judgment calls and anything left unresolved
```

`HandOffPlanSetExecutionPrompt(entry string, phases []string, modelDisplay, modelRef, effort string) string`——`planSetHandOffContractFormat`，占位符 %[1]s＝索引、%[2]s＝modelDisplay（用两次）、%[3]s＝阶段块、%[4]s＝model/effort 参数子句（与单文件同形：`model %q`＋可选 `, reasoning_effort %q`）、%[5]s＝heading：

```
You are the tech lead for an approved plan set. The user handed its implementation to another model, %[2]s. The index is:

  %[1]s

The phase files, in execution order:

%[3]s

They remain writable in this mode; keep each original plan readable beside its implementation record.

You do not implement the set yourself. One executor subagent per phase does, on %[2]s, each in its own git worktree. You dispatch them in the order listed, review each one's work the way a tech lead reviews a pull request against its spec, and give the verdict. Never merge, push, rebase or commit on the user's current branch, and never remove an executor's worktree or branch: merging is the user's decision.

## Before you dispatch

<planHandOffBeforeDispatchSection 逐字；第 2 条的 drift check 按每期执行，依赖期确认前置已落地>

## Dispatch one executor per phase

Read the whole phase file now. For each phase in the order listed, call subagent_run with subagent_type "general-purpose", %[4]s, a short title naming the phase, and a task made of these four parts, in order:

The model and thinking level in every call are the user's own approval choices: pass them exactly as written, the same on every call. Never substitute another model or thinking level, and never add a thinking level the call does not name.

1. Where to work. Pick a short kebab-case name after the phase file (the phase file name is the natural source) and pass it as subagent_run's "worktree" argument. The dispatch creates <main worktree>/.worktrees/<name> on a new branch <name> from HEAD and runs the executor inside it: every read, edit, command and commit happens there and nowhere else. Your brief tells the executor it is already in that worktree; never ask it to create one.
2. This preamble, word for word:
   <planHandOffExecutorPreamble 逐字>
3. This report format:
   <planHandOffReportFormat 逐字>
4. The phase plan itself, copied in whole, followed by its file path. Do not summarize or shorten it.

Wait for each executor's report and give its verdict before dispatching the next phase. APPROVE: continue to the next phase. BLOCK: stop; do not dispatch the remaining phases. When a phase depends on an earlier phase's work being merged into the checkout the next worktree starts from, tell the user it is ready to merge and wait for them with user_interaction; never merge it yourself.

## Review: your real job

<planHandOffReviewSection 逐字>

## Verdict

<planHandOffVerdictSection 逐字>

## Close the plan loop

Before your final answer, mark each plan task done, partially done or not done and append exactly the heading %[5]s to EACH phase file as its verdict lands. Record the verdict, the worktree path and branch, the executor's commits, every deviation and why, anything not done, and each verification result you ran yourself. Update the README.md status table row for each phase (TODO / IN PROGRESS / DONE / BLOCKED / REJECTED); do not edit rows that are not yours.

Finish with this report; omit BLOCKED BECAUSE unless blocked:

VERDICT: APPROVE | BLOCK
WORKTREE: per phase — path and branch (merging them is the user's decision)
CHECKS: each done criterion of each phase - pass or fail, from your own run
SCOPE: files changed, and anything outside scope
BLOCKED BECAUSE: what stopped it
NOTES: deviations, revision rounds, anything left unresolved
```

**语义裁决**：每期一个执行器、按序串行、依赖期由 owner 合并（沿用 2026-11-10「merging is the user's decision」），不自动跨 worktree 变基。状态词表含 REJECTED。

**writePlanSection 位置句**（approval.go:1103，单文件与集两分支共用，**替换**旧「kept outside the project」句）：`"The plan file is %s: the conversation's own plan file in the project's plans/ directory, and the document the user is asked to approve."` 集分支（`len(req.PlanPaths) > 0`）在位置句前渲染：`fmt.Fprintf(b, "The plan set's index is %s. Its phase files, in execution order:\n", req.PlanPath)`＋逐行 `\n  %s`＋`"\n\nRead every file of the set with your read tools before you judge anything: the document below is the phases concatenated, and a review of the excerpt alone is not a review of the set.\n\n"`；截断逻辑（planExcerpt/MaxPlanChars）原样。单文件分支除位置句外逐字节不变；新位置句＋集分支加钉死测试。

### 3.9 enter/exit 工具接归属

- enter：`planDir := state.PlanDir(projectRoot, stateRoot)`（projectRoot 取 `tool.ProjectRootFromContext(ctx)`）；`SetRuntimeSessionMode(..., planDir)`；**删除 existingContent 读**（Switch 仅 agent→plan 清，enter 必走该转换→归属恒空→planExists 恒 false）；`respPlanFile` 恒 ""；nextSteps 按 §3.7 两分支（默认/重入，isReentry 仍取 prev.HasExitedPlan）。结果形状不变。
- exit：`set := state.PlanSetForSession(projectRoot, stateRoot, planSID)`；`planFile := set.EntryPath()`。三分支：
  - 普通批准：单计划 message/on_completion 逐字不变；集 → message 逐字 `"Exited plan mode. You can now make edits, run tools, and take actions. Implement the approved plan set (" + strconv.Itoa(len(set.Phases)) + " phase files in NNN order); the index is " + planFile + "."`，on_completion=`ApprovedPlanSetExecutionPrompt(planFile, set.PhasePaths())`，结果加 `plan_files`（owned 绝对路径数组）。
  - hand-off：单计划不变；集 → message 逐字 `"Exited plan mode. The user handed this plan set to " + display + ": dispatch one executor subagent per phase in NNN order on that model, each in its own git worktree, then review each one's work. Do not implement the plans yourself."`，on_completion=`HandOffPlanSetExecutionPrompt`，加 plan_files。
  - keep-only：单计划不变（message 通用）；集 → 对 owned 逐个 `registerKeptPlanArtifact`，`artifact`=Entry 的、`artifacts`=全部，加 plan_files。
- exit 结果/审批门用的 plan_file 一律来自**归属集**，绝不取共享目录最新。

### 3.10 实现循环（归属口径，按期闭合）

- `planModeLLM.Execute`：`planDir := state.PlanDir(projectRoot, w.stateRoot)`；`set := state.PlanSetForSession(projectRoot, w.stateRoot, planSID)`；**`planFile := set.CurrentPath()`**（最新归属阶段；空集回退 EntryPath）；`planExists := strings.TrimSpace(set.Document()) != ""`；WithAllowedPlanPath:829 改 planDir。提醒构建器签名不动，调用方按 IsSet 追加集节/sparse note。
- `executeImplementationPhase`：WithAllowedPlanPath:916 改 planDir；HasExitedPlan/PlanKeptOnly/子代理守卫原样。单计划分支逐字保留今天行为（Document→空/已有 heading 早退→builders）。集分支：Entry 空→早退；遍历 Phases，第一个无 `HasImplementationRecord` 的＝target；全部有→循环闭合早退；节流原样；reminder＝`buildPlanSetImplementationReminder(set, target, kind)`：
  - sparse 逐字：`fmt.Sprintf("Plan follow-through required. Plan set: %d of %d phases carry their implementation record. Next phase: %s. Append the implementation record to it when its work is done.", done, total, target.Path)`
  - full 逐字：`planImplementationReminderMarker + "\n\n" + ApprovedPlanSetExecutionPrompt(set.EntryPath(), set.PhasePaths())`
  - office sparse 变体：同 sparse 格式（新常量，非四个冻结常量之一）。
  - hand-off（`st.PlanHandOff.Model!=""`）＝`buildPlanSetHandOffReminder`：sparse 逐字 `fmt.Sprintf("Plan follow-through required. Plan set handed to %s: %d of %d phases carry their implementation record. Next phase: %s. Dispatch its executor, review, and record the verdict.", display, done, total, target.Path)`；full＝marker＋`HandOffPlanSetExecutionPrompt`。
- 标记常量/analyze*/stableReminderForRun **不改**。

### 3.11 审批门 / 评审 / 表面

- `PendingForRun`（approval.go:1934）：`req.PlanFilePath = PlanSetForSession(g.ProjectRoot(ctx, sessionID), stateRoot, sessionID).EntryPath()`——**复用既有 `ProjectRoot` 字段**（:1890-1894），PlanScope 签名不动。
- `RunPlanReview`：`PlanReviewRun` 加 `ProjectRoot string` 字段（构造方 api_extra.go:4885 用 ProjectForSession、chat_surface.go:1212 用 runner 根）；`set := PlanSetForSession(in.ProjectRoot, in.StateRoot, sessionID)`；`plan := set.Document()`；空→ErrNoPlan；`Request{Plan, PlanPath: set.EntryPath(), PlanPaths: set.PhasePaths()（仅 IsSet 填）, Model, Again}`。`Request` 加 `PlanPaths []string`。writePlanSection 按 §3.8。`process.PlanReviewer.Review` 经 BuildPrompt/BuildReReviewPrompt→writePlanSection 原样转发，无需改。
- `/plan`（executor.go:419-458）：**读在 Switch 前**（先 `PlanSetForSession(...).Document()`，再按原逻辑 agent→plan Switch），避免新 episode 清空后显示 "no plan yet"；集显示 Document。
- `StatusSource`（model.go）加 `ProjectRoot` 字段（构造方 gateway/slash_handlers.go:92、tui/chat_slash.go:117）；:939 改 `PlanSetForSession(src.ProjectRoot, src.StateRoot, sid).Document() != ""`。
- 网关 plan-md（api_extra.go:3125）/approval-request plan_text（:4618-4623）：`PlanSetForSession(projectRoot, stateRoot, sid).Document()`（projectRoot 经 ProjectForSession）。wire 不加字段。
- handleSessionPlans（:3162）：`PlansForProject(projectRoot, stateRoot)`；**Path 基准改项目根**（`filepath.Rel(projectRoot, p.Path)`→`plans/NNN-x.md`；projectRoot 空时基准 stateRoot），保持相对 slash 形状（前端仅显示用，零改动）。
- TUI approvalPlanContent（overlays.go:2422）：`PlanSetForSession(...).Document()`（按归属，不读共享目录最新）；读失败→"No plan found."。chat_surface.go:600 注释更新。
- shell env（shell_tool.go:45-48）：FOREBRAIN_PLAN_FILE＝`PlanSetForSession(...).EntryPath()`、FOREBRAIN_PLAN_DIR＝`PlanDir(projectRoot, stateRoot)`（projectRoot 取 `tool.ProjectRootFromContext(ctx)`，run 路径已设）。这两个变量是**信息性/供读取**；plan 模式下 shell 默认**写不进**该目录（§3.5.1）。
- **前端/VS Code 零改动**（plan_text 承载集文档；Path 形状不变）。

### 3.12 fork / migrate / RemoveSessionStateFiles

- **/fork**（executor.go:1110）：计划是**项目共享** artifact——fork **不复制项目 plans/**（文件已在那），而是**复制归属**：`CopySessionPlanOwnership(stateRoot, src, dst)`（拷 mode 文件的 PlanFiles）。若 owner 意图 fork 应产生独立副本 → STOP 确认（裁决取「共享文件＋复制归属」）。
- **migrate**（围绕 `writeExtractedPlan` 重写，codex_assets.go:533-570）：
  - 签名增 `projectRoot`；调用方 assets.go:1039（空→兜底）/:1048（`memory.ProjectRoot(session.Cwd)`）、codex_assets.go:469（`memory.ProjectRoot(cwd)`，:457 已算）传入。
  - dest＝`PlanDir(projectRoot, workspace)/<name>.md`，**保留提取名（无 NNN 前缀**——历史导入，解析层排在 NNN 文件后**）**；不再按会话建子目录。
  - 写成功后 `state.RecordPlanOwnership(workspace, sessionID, dest)`（sessionID 非空时）。
  - 三态幂等与 ledger 机制保留；ledger 记录新 dest 路径——**升级后首次重跑会因旧 ledger 路径不匹配而一次性重装**（旧 state 区文件留磁盘不读，owner 不迁移），§12 陈述。
  - `SetPlanForSession` 无生产调用方，随旧 API 删除。
- `RemoveSessionStateFiles`（mode.go:188）：更新注释（plans 现在是项目 artifact，不随会话删；归属字段随 mode 文件删）。

## 4. Commands（CGO 必需，fts5 tag 必需）

| 用途 | 命令 | 期望 |
|---|---|---|
| 构建 | `CGO_ENABLED=1 go build -tags fts5 ./...` | exit 0 |
| 定点包 | `CGO_ENABLED=1 go test -tags fts5 ./pkg/state ./pkg/tool ./pkg/run ./pkg/process ./pkg/turn ./pkg/gateway ./pkg/tui ./pkg/agent ./pkg/migrate -count=1` | 全 ok（tui ~200s） |
| vet | `CGO_ENABLED=1 go vet -tags fts5 ./...` | exit 0 |
| 格式 | `gofmt -l cmd pkg third_party plugins` | 无输出 |
| 全量 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./... -count=1` | 仅预存红 |
| 前端回归 | `cd frontend && pnpm typecheck && pnpm test && pnpm build` | 全绿；**回归后 `git checkout -- frontend/tsconfig.tsbuildinfo frontend/tsconfig.node.tsbuildinfo`**（两文件 git-tracked，typecheck 会弄脏，撞 scope 闸门） |

**已知预存红（非回归，不顺手修）**：`pkg/architecture TestTestFilesCorrespondToProductionFiles`（pkg/tui/deliverables_outcome_test.go 无配对生产文件）；全新 worktree 无 `pkg/gateway/dist` 时 `TestWebBuildLoadsNoExternalAsset` 直接 Fatal（无 skip；从主检出只读复制 dist 与 third_party/{pdfium,libtokenizers}，gitignored）。架构测试钉：每包 doc.go、生产文件 ≤34（全局常量 maxProductionFilesPerPackage，cache_test.go:1536）、X_test.go beside X.go。`pkg/state` 现 31 生产文件（`git ls-tree 8189b1e8:pkg/state --name-only | grep '\.go$' | grep -v _test | wc -l`），新增 plan_set.go → 32，合规。

## 5. Scope

**In scope**：`pkg/state/plan.go`（末步删旧 API）、`pkg/state/plan_set.go`（新）、`pkg/state/mode.go`（PlanFiles 字段＋Switch 仅 agent→plan 清＋注释）、`pkg/state/plan_test.go`（末步迁移/删除旧用例）＋`plan_set_test.go`（新）＋`mode_test.go`、`pkg/process/session_context.go`（＋test，接线）、8 调用方（run_executor.go / gateway approval.go·run_control.go·api_extra.go·server.go / **tui chat_session.go·chat_turn.go**）、`pkg/tool/state.go`（RecordPlanWrite＋守卫注释，逻辑不变）、`pkg/tool/file_tools.go`（归属钩子）、`pkg/tool/session_tools.go`（＋test）、`pkg/tool/shell_tool.go`（env）、`pkg/tool/request_permissions_test.go`（迁移）、`pkg/run/config.go`（＋config_test.go、orchestration_llm_test.go）、`pkg/agent/advisor_prompts.go`（＋golden）、`pkg/turn/approval.go`（＋test）·`executor.go`（＋test）·`model.go`（＋model_test.go，StatusSource.ProjectRoot）、`pkg/gateway/api_extra.go`（＋test）·`slash_handlers.go`（StatusSource 构造）、`pkg/tui/overlays.go`（＋test）·`chat_surface.go`（PlanReviewRun 构造＋注释）·`chat_slash.go`（StatusSource 构造）·`chat_session_test.go`（迁移）、`pkg/migrate/codex_assets.go`·`assets.go`（＋assets_test.go·codex_test.go 迁移）、`plans/395-*.md`·`plans/README.md`。

**Out of scope（不许碰）**：`enterPlanModeDescription`/`exitPlanModeDescription`/`PlanHandoffQualityPrompt`（缓存前缀）；`pkg/run/testdata/office_plan_prompts.golden.json` 与四个 office 格式常量（集节调用方追加）；`isSanctionedPlanWrite`/`isWithinDir` 的**逻辑**（只改 allowed 取值＋接线层 symlink 解析）；**shell 的写例外集与 scratch 证明**——`planModeScratchWrites`/`readOnlyExtraWriteRoots`/`safety.ShellScratchRoots`/`planModeShellGate` 的 roots **不许加进计划目录**（§3.5.1）；`analyzePlanReminders`/`analyzeImplementationReminders`/`stableReminderForRun`/两标记常量；`frontend/`·`editors/vscode/`（零改动；tsbuildinfo 回归后还原）；`scripts/acceptance/fake_provider.py`（**复用既有 FAKE_DUMP_DIR**，不加新开关）；`pkg/process/run_executor.go` 的 PlanReviewer.Review（原样转发）；`pkg/event/plan_progress.go`（session_todo，无关）；`PendingApprovalGate.PlanScope` 签名（复用 ProjectRoot 字段）。

## 6. Git workflow

分支 `feat/project-plans-unification`；隔离 worktree `.worktrees/project-plans-unification`（派发方建）。Conventional Commits：`feat(plan)!: unify plan storage into the project plans/ directory`（`!` 标记 breaking：删除 state 区路径模式）＋Why/What/Verification 正文；`git commit -s`（DCO）。**不 push/merge/不动用户当前分支**。提交前 `git status --porcelain` 核对只含 in-scope。

## 7. Steps（add→switch→delete：每步结束时整树可编译、该步闸门可绿；旧 API 末步删）

### Step 0 — 基线闸门
§0 漂移＋§4 build/vet/gofmt/定点包（含 pkg/migrate），记录基线（仅预存红）。

### Step 1 — 会话归属字段＋新存储 API（**只加不删**，红→绿）
1. mode.go 加 `PlanFiles`＋Switch **仅 agent→plan 清**＋HasExitedPlan 注释；mode_test 断言：agent→plan 清、plan→plan 保留、持久化。
2. 新增 plan_set.go：`PlanDir`（含 symlink 解析回退）、`PlanSet`/`PlanSetForSession`/`PlansForProject`/`CopySessionPlanOwnership`/`RecordPlanOwnership`（§3.4）。**旧 plan.go API 原样保留**。
3. 先写 plan_set_test.go（T1–T12＋T41–T45）跑红（编译失败）→ 实现到绿。
**Verify**：`CGO_ENABLED=1 go test -tags fts5 ./pkg/state -count=1` 全 ok（旧 plan_test.go 仍绿）。

### Step 2 — 写入归属钩子＋守卫矩阵（红→绿）
1. tool.State.RecordPlanWrite（st.mu 内 Get→append→Set，README 排除，仅 plan＋sanctioned）；接进 file_tools.go write/edit/patch 成功路径；GuardWrite 头注释更新。
2. **迁移 request_permissions_test.go 全部旧 API 用法**（:2537/:2545/:2575/:2622/:2629/:2721/:2749/:3139/:3140）到项目根口径（构造临时项目根＋WithProjectRoot＋写 `<project>/plans/`＋设归属）。
3. 写守卫矩阵测试（T13–T16＋T42 symlink）：可写项目 plans/ 正下方、拒项目其余、拒 plans/ 子目录、拒越界、symlink 回退、归属记录正确。先红后绿。
**Verify**：`CGO_ENABLED=1 go test -tags fts5 ./pkg/tool -run 'TestGuardWrite|TestRecordPlanWrite|TestPlanMode' -v -count=1 2>&1 | tee /tmp/fb395-step2.log`，然后 `grep -c '^--- PASS' /tmp/fb395-step2.log` **≥15**（基线既有 15 个匹配测试：TestGuardWriteAppliesTheReviewScope / TestGuardWriteConfinesBatchWrites / TestGuardWriteRefusesOutsideTheIsolatedWorktree / TestPlanModeEditFileAllowsPlanFileBlocksOthers / TestPlanModeGuardWriteAdmitsOSScratchAndBlocksProject / TestPlanModeReadOnlyProfileGainsScratchWritesOnly / TestPlanModeReadOnlySubagentCannotWritePlanFile / TestPlanModeShellGateScratchVerdictMatrix / TestPlanModeShellGateSplitsReadOnlyWritesAndUnproven / TestPlanModeUsesReadOnlyShellProfile / TestPlanModeWriteFileAllowsPlanFile / TestPlanModeWriteFileAllowsPlanFileUnderStateRoot / TestPlanModeWriteFileBlocksNonPlanPath / TestPlanModeWriteFileReachesThePlanDirectoryThroughAnotherSpelling / TestPlanModeWriteFileStaysInOwnSessionPlanDir，迁移后改名者按新名计）＋新增 T13–T16/T42；`grep -c '^--- FAIL'` ＝0；日志无 `[no tests to run]`。session_tools_test.go 旧 API 用法此时仍可编译（旧 API 未删）。

### Step 3 — 接线（session_context ＋ 8 调用方）
1. AgentContextForProject 增 projectRoot 入参，allowed plan path＝PlanDir；PlanDir symlink 解析。
2. 8 调用方传项目根（gateway 提 ProjectForSession helper；TUI 用 runner 根）；SetRuntimeSessionMode planPath 同步。
3. 迁移 session_context_test.go＋chat_session_test.go 接线断言（:1573/:1622/:1623 等）。
**Verify**：`CGO_ENABLED=1 go test -tags fts5 ./pkg/process -count=1` 绿；`CGO_ENABLED=1 go build -tags fts5 ./...` 0。

### Step 4 — 合同共享节＋集变体
提取共享节（创建动作）、重组单文件合同（既有钉死测试立即复跑必须绿）；加集变体＋钉死测试（T17–T19）。
**Verify**：`CGO_ENABLED=1 go test -tags fts5 ./pkg/tool -run 'TestApprovedPlan|TestHandOff|TestPlanSet' -v -count=1 2>&1 | tee /tmp/fb395-step4.log`，然后 `grep -c '^--- PASS' /tmp/fb395-step4.log` **≥3**（既有 TestApprovedPlanExecutionPromptContract / TestApprovedPlanExecutionPromptIsTheExitPayload / TestHandOffContractRendersVerbatim）＋新增 T17–T19；`grep -c '^--- FAIL'` ＝0；无 `[no tests to run]`；渲染无 `%!`。

### Step 5 — enter/exit 接归属＋shell env
按 §3.9 改 enter/exit（enter 删 existingContent 读）；shell_tool FOREBRAIN_PLAN_FILE/DIR 改新 API。**迁移 session_tools_test.go 全部旧 API 用法**（:187/:395/:763/:851/:874 等）到项目根口径；加集 exit 测试（T20–T23）。
**Verify**：`CGO_ENABLED=1 go test -tags fts5 ./pkg/tool -count=1` 全 ok。

### Step 6 — 提醒＋实现循环
config.go：Execute/executeImplementationPhase 接归属集（planDir/planFile=CurrentPath/planExists；**:829/:916 WithAllowedPlanPath 改 PlanDir**；单分支逐字保留）；§3.7 措辞逐字替换＋planSetContractSection/sparse note 调用方追加＋四新构建器（§3.10 逐字）。迁移 config_test.go 与 orchestration_llm_test.go 的 state 区计划用法。加 T24–T29。
**Verify**：`CGO_ENABLED=1 go test -tags fts5 ./pkg/run -count=1` 全 ok；office golden `git diff` 空；TestCodingPlanReminderUnchanged 绿。

### Step 7 — SinglePlanModePrompt＋advisor golden
按 §3.7 逐字替换；探针取 JSON 转义更新 golden 该键。
**Verify**：`CGO_ENABLED=1 go test -tags fts5 ./pkg/agent -count=1` 全 ok（禁词＋golden 键集）。

### Step 8 — 审批门/评审//plan//fork/StatusSource/writePlanSection
approval.go：PendingForRun 复用 gate.ProjectRoot；RunPlanReview 用 PlanReviewRun.ProjectRoot；Request.PlanPaths；**writePlanSection 位置句替换＋集分支（§3.8）＋钉死测试 T46**。executor.go：execPlan 读在 Switch 前、/fork 改 CopySessionPlanOwnership。model.go：StatusSource.ProjectRoot＋:939。构造方：gateway/slash_handlers.go:92、tui/chat_slash.go:117、tui/chat_surface.go:1212（＋:600 注释）。迁移 approval_test.go（含 :757/:1315 PlanScope 桩——签名不动，桩不必改）/executor_test.go/model_test.go（:73）。加 T30–T35＋T44＋T46。
**Verify**：`CGO_ENABLED=1 go test -tags fts5 ./pkg/turn -count=1` 全 ok；`CGO_ENABLED=1 go build -tags fts5 ./...` 0。

### Step 9 — 表面：网关＋TUI＋migrate
api_extra.go 两端点（Document/PlansForProject＋Path 基准）＋:4885 PlanReviewRun.ProjectRoot；overlays.go approvalPlanContent 按归属集；migrate writeExtractedPlan 重写（§3.12）。迁移 api_extra_test.go/slash_handlers_test.go/channels_test.go/assets_test.go/codex_test.go 的 state 区用法。加 T36–T38＋migrate 归属/幂等测试。
**Verify**：`CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway ./pkg/tui ./pkg/migrate -count=1` 全 ok。

### Step 10 — 删除旧 API（彻底删除，owner 裁决）
删 plan.go 的 PlanDirForProject/PlanDirForSession/PlanPathForSession/GetPlanForSession/SetPlanForSession/PlansForSession/CopySessionPlans/sanitizeSegment/planSessionSegment；旧 plan_test.go 用例迁移/删除（TestPlanSessionsResolveOnlyTheirOwnPlans→归属隔离测试已在 plan_set_test；TestCopySessionPlans*→CopySessionPlanOwnership 语义）；mode.go:184-187 注释更新；包 doc 更新。
**Verify**：`grep -rn "PlanDirForSession\|PlanDirForProject\|PlanPathForSession\|GetPlanForSession\|SetPlanForSession\|PlansForSession\|CopySessionPlans\|planSessionSegment\|sanitizeSegment" pkg cmd` **零命中**；`CGO_ENABLED=1 go build -tags fts5 ./...` 0；`CGO_ENABLED=1 go test -tags fts5 ./pkg/state -count=1` 绿。

### Step 11 — 真机验收（§9 S1–S5）
driver＋FAKE_TOOL_SCRIPT＋**既有 FAKE_DUMP_DIR**（不改 fake_provider.py）。取证存 plans/395-accept-*.txt。

### Step 12 — 全量门禁＋收尾
§4 全量＋前端回归（**回归后还原两个 tsbuildinfo**）；scope 核对；§6 提交；回写 Status 与索引行。

## 8. Test plan（新增＋既有迁移）

**新增**：
- plan_set_test.go：T1 无归属→Document ""；T2 单归属文件→Document＝其文本；T3 多归属→集，Phases 按 NNN 序（故意 mtime 乱序验证序来自 NNN）；T4 归属文件被删→过滤掉；T5 **共享目录里别的会话/improve 的文件不被吸入**（核心防串扰）；T6 无 NNN 前缀归属文件排序；T7 超 1MB 成员 Markdown 空；T8 Document 集渲染逐字；T9 项目根空→stateRoot/plans 兜底；T10 README 存在→集 Entry＝README；T11 PlanFiles 去重；T12 Switch agent→plan 清 PlanFiles。
- mode_test.go：T12b 归属持久化＋**plan→plan 保留**。
- tool 守卫：T13 可写 `<project>/plans/x.md`；T14 拒 `<project>/src/x.go`；T15 拒 `<project>/plans/sub/x.md`；T16 RecordPlanWrite 记归属（plan 模式＋sanctioned 才记，README 不记）。
- 合同：T17 自执行集逐字节；T18 交接集逐字节（effort 空/非空）；T19 单文件两合同既有钉死零改动绿。
- exit：T20 集普通批准 plan_files/集合同/message 逐字；T21 单计划 message 逐字节回归；T22 集 hand-off；T23 集 keep-only artifacts。
- run：T24 全量提醒含集节（主代理，coding＋office）/不含（子代理）；T25 稀疏集 note；T26 循环点名第一个未完成期；T27 全完成→无提醒；T28 hand-off 集合同；T29 office 集 sparse。
- turn：T30 Pending PlanFilePath＝归属 Entry（gate.ProjectRoot 注入）；T31 RunPlanReview Plan＝集文档/PlanPaths；T32 writePlanSection 集截断；T33 空归属→ErrNoPlan；T34 /plan 集文档＋**读在 Switch 前**；T35 /fork 复制归属。
- 表面：T36 plan-md 集文档＋/plans Path 基准＝项目根；T37 approval plan_text 集文档；T38 TUI approvalPlanContent 归属集。
- **shell 不变量（§3.5.1）**：T39 plan 模式下 shell 写 `<project>/plans/NNN-x.md` 默认被挡——沙箱口径断言 `readOnlyExtraWriteRoots`/`planModeScratchWrites` **不含**计划目录；danger-full-access 口径断言 `planModeShellGate(ctx, true, safety.ShellMutationWrites, "cat > <project>/plans/x.md", cwd)`＝`PlanModeShellRefuse`（cwd＝项目内），而同一路径 `write_file` 经 GuardWrite 放行**且** `RecordPlanWrite` 记进 PlanFiles（样板：shell_output_test.go:406/:599 gate 测试＋request_permissions_test.go:2682）。T39b 钉已知窄缝：项目位于 OS temp 下、cwd 在项目外（`cd /tmp && …`）时 gate＝Allow（scratch 证明按 cwd 收窄，§3.5.1 缝 2），且 shell 写不触发 RecordPlanWrite。T40 钉批准逃生舱：置 `ApprovedActionIDFromContext` 后 gate＝Allow，shell 写**不**触发 RecordPlanWrite。
- **T41 README 排除**：写 001＋README→owned 仅 001、IsSet()=false、Document 不含 README 内容（单计划分支存活）。
- **T42 symlink 防线**：`<project>/plans` 为指向项目外（如 home）的 symlink→PlanDir 回退 `<stateRoot>/plans`；`write_file <project>/plans/x.md` 被 GuardWrite 拒；owned 文件被换成 symlink→解析过滤（DirEntry.Type）。
- **T43 plan→plan 保留**：plan 模式里再调 enter_plan_mode→PlanFiles 不变。
- **T44 /plan 读在 Switch 前**：agent 模式有旧归属→裸 /plan 显示旧计划内容（而非 "no plan yet"）。
- **T45 Document 总量上限**：多阶段超 1MB→截断标记逐字。
- **T46 writePlanSection**（approval_test.go）：新位置句逐字＋集分支路径块逐字。

**既有迁移（最大 labor，步骤归属已钉）**：所有旧 API 测试用法改为项目根口径（构造临时项目根、`tool.WithProjectRoot`、写文件到 `<project>/plans/`、设归属）——request_permissions_test（Step 2）、session_context_test＋chat_session_test（Step 3）、session_tools_test（Step 5）、config_test＋orchestration_llm_test（Step 6）、approval_test＋model_test（Step 8）、api_extra_test＋slash_handlers_test＋channels_test＋assets_test＋codex_test（Step 9）、plan_test（Step 10）。跨会话泄漏回归 `TestPlanSessionsResolveOnlyTheirOwnPlans`（plan_test.go:224）**改写为归属隔离测试**（共享目录、不同归属互不串扰），保留其防串扰精神。`TestCopySessionPlans*`（:289/:331）改为 `CopySessionPlanOwnership` 语义。

样板：plan_test.go 的 t.TempDir＋os.WriteFile＋os.Chtimes；exit 测试 session_tools_test.go:675-962；提醒辅助 capturingLLM/setMode（orchestration_llm_test.go:2877/2910）、hasToolNamed 是生产代码（orchestration_llm.go:2916，不可重定义）。

## 9. 真机验收（driver 隔离 home；取证 plans/395-accept-*.txt）

准备：`FOREBRAIN_RUN_WORK="$(mktemp -d)/fb395" bash scripts/acceptance/driver.sh build`，随后 `driver.sh start`（**git init 在 cmd_start**，$WORK/proj 成为 git 仓库＝项目根）。dump 用**既有** `FAKE_DUMP_DIR`（fake_provider.py:76-80，全请求体→requests.jsonl，默认关）。

- **S1 计划落项目 plans/**：脚本 enter_plan_mode→write_file 写 `$PROJ/plans/001-foundation.md`（＋README 行）→exit。断言 `$PROJ/plans/001-foundation.md` 存在、**`$HOME_DIR/workspace/plans/` 不存在**（旧 state 区路径＝`<stateRoot>/plans`，stateRoot＝`<home>/workspace`；v1 稿断 `$HOME_DIR/plans/` 恒真，证不了删除）。
- **S2 审批卡显示本会话集**：写 001/002＋README，exit→审批面板 capture 含 `Plan file 1/2: 001-foundation.md`、`Plan file 2/2: 002-rollout.md`，**不含 README 索引内容**。
- **S3 防串扰**：审批前在 `$PROJ/plans/` 放一个**更新的他人文件** `999-other.md`（模拟 improve/别的会话）；断言审批卡**不**含 999-other 内容、PlanFilePath 仍指本会话归属（集＝README 路径）。
- **S4 循环按期推进**：批准后纯文本轮＋FAKE_DUMP_DIR dump→提醒点名 001；给 001 加 `## Implementation Status`→下一轮点名 002；两期都加→无 "Plan follow-through required"。
- **S5 项目只读＋shell 不变量**：plan 模式尝试 write_file `$PROJ/src/x.go`→被拒（"call exit_plan_mode first"）；写 `$PROJ/plans/ok.md`→放行且归属记进 PlanFiles。再试 shell `printf x > $PROJ/plans/shell.md`（danger-full-access 口径，**cwd=$PROJ**）→被 gate 拒、文件不出现、PlanFiles 不含它（§3.5.1/T39 真机取证）。
- web/VS Code 真机以 handler 级 Go 测试为证，目视留 owner（同 392 先例）。

## 10. Done criteria（机器可查）

1. §4 build/vet/gofmt 净；九包定点全 ok；全量仅预存红。
2. 单文件合同钉死测试＋office golden＋TestCodingPlanReminderUnchanged＋advisor golden/禁词全绿；office golden `git diff` 空。
3. T1–T46 存在且绿；既有 state 区测试全部迁移到项目根口径。
4. `grep -rn "PlanDirForSession\|PlanDirForProject\|PlanPathForSession\|GetPlanForSession\|SetPlanForSession\|PlansForSession\|CopySessionPlans\|planSessionSegment\|sanitizeSegment" pkg cmd` **零命中**（旧路径模式彻底删除）；`grep -rn "PlanFiles" pkg/state/mode.go` ≥1；`grep -rn "RecordPlanWrite" pkg/tool` ≥1；`grep -rn "func PlanDir(" pkg/state/plan_set.go` ≥1。
5. S1–S5 取证成立：计划在 `$PROJ/plans/`、`$HOME_DIR/workspace/plans/` 不存在、防串扰、项目只读。
6. `git diff --name-only` 只含 §5 in-scope；frontend/·editors/vscode/·缓存常量零 diff（**tsbuildinfo 已还原**）。
7. 本文件 Status 翻 DONE/BLOCKED；索引行同步。

## 11. STOP conditions

1. 归属钩子无法在 write/edit/patch 成功路径持久化 State（拿不到 stateRoot）→ STOP，不塞进 GuardWrite。
2. 无项目根场景（gateway/channel）占比高到 `<stateRoot>/plans/` 兜底不够 → STOP 报告。
3. 项目根恰在 FOREBRAIN_HOME 内致 `PathInsidePrimaryHome` 误伤 plans/ 写入（sanctioned 短路应已覆盖）→ STOP 报告边界。
4. 单文件合同重组后既有钉死测试修不绿 → STOP。
5. 新 SinglePlanModePrompt 触发禁词且无法保持语义改写 → STOP。
6. /fork 语义（共享文件＋复制归属 vs 独立副本）与 owner 意图不符 → STOP 确认。
7. 全量出现新红且定位到本批 → 修；定位不到 → STOP。
8. 删除旧路径模式牵出未预见的生产调用方（非测试）无法干净迁移 → STOP 报告清单。
9. 实测发现 plan 模式下 shell **默认就能写进**计划目录（§3.5.1 不变量不成立，例如某调用方把项目 plans/ 混进了 shell 写例外集）→ STOP 报告：归属完整性已被破坏，须先修 shell 防线或重设归属机制，不许在「shell 也能写」的前提下假装钩子完整。
10. plans/ symlink 解析回退（§3.1）与某调用方的项目根解析冲突（如 ProjectForSession 返回未解析根）→ STOP 报告，不即兴放宽防线。

## 12. Maintenance notes

- **安全不变量改写**：plan 模式从「项目只读」变为「项目内仅 plans/ 可写」。守卫逻辑（isWithinDir 拒子目录/越界）＋**接线层 symlink 解析**（PlanDir 回退）是这条新不变量的防线——改它必须复跑守卫矩阵（含 T42）＋真机 S5。
- **归属是防串扰的根**：当前计划解析只认 State.PlanFiles（README 除外），绝不取共享目录最新。任何「便利地回退到 newest-in-dir」的改动都会重新引入串扰，禁止。
- **归属完整性靠 shell 不变量（§3.5.1）**：RecordPlanWrite 只挂文件工具；其所以覆盖全部计划作者路径，是因为 plan 模式 shell 默认写不进计划目录。**改 shell 写例外集/scratch roots/计划目录可写性时必须复跑 T39/T39b/T40＋S5**。已知窄缝：① 用户批准的不透明 shell 写（Ask→批准）可落进计划目录而不被归属（T40）；② 项目位于 OS temp 下且命令 cwd 在项目外时 scratch 证明可 Allow（T39b）；③ 用户批准的**结构化写 grant** 若指向 plans/ 也会进 readOnlyExtraWriteRoots（同属「批准即逃生舱」）。三者均不自动归属（竞态），提醒词 steer 用 write_file 缓解。agent 模式（/improve、批准后实施）shell 可写 plans/，但那不是 plan 会话作者路径，不归属——正是防串扰所需。
- **归属生命周期**：仅 agent→plan 清（重入＝新集）；plan→plan 保留（防误调 enter 抹集）。/resume 升级前已批准在实施的旧会话：mode 文件无 PlanFiles→实施提醒静默停止（owner 不迁移的已知后果，旧计划文件留磁盘不读）。
- **共享 README**：plan 模式只追加/更新自己的索引行，不删改 improve 的行；README 不记归属、不进 Document。状态表供 owner 阅读；机器循环按各期 heading 闭合，不读表。
- **编号竞态**：并发会话/improve 共号段，写前扫 max＋1 缓解；撞号不致命（slug 区分）。仓里 391 撞号是先例。不做分布式锁。
- **RecordPlanWrite 并发**：st.mu 内读改写；跨进程同会话（罕见）残余竞态不闭合。
- **孪生合同**：共享节改一处必须复跑单文件＋集两套钉死测试。
- **缓存前缀**：enter/exit 描述、PlanHandoffQualityPrompt 未动；集契约在提醒（调用方追加），office golden 刻意不动（office :1237「most recently modified」句措辞陈旧但行为正确；office 全量提醒继承新 SinglePlanModePrompt）。
- **web dock 眼睛**：打开 sessionPlans 最新文件——共享目录里可能是 improve 的文件；后续可让 dock 优先打开本会话归属（前端改动，另立项）。/plans Path 基准＝项目根（前端仅显示用）。
- **旧 state 区文件**：彻底删除路径模式后，磁盘上遗留的 `<stateRoot>/plans/<key>/<sid>/` 不再被读取，也不迁移（owner 明令）。owner 可自行清理。migrate ledger 记新 dest 路径，升级后首次重跑一次性重装（§3.12）。
- **tsbuildinfo**：frontend/tsconfig*.tsbuildinfo 是 git-tracked 构建产物，typecheck 会弄脏——前端回归后还原，不入提交。
- **计划号**：395 顺延 394；391 碰撞仍待 owner 裁决，与本计划无关。
---

## Implementation Status

**VERDICT: APPROVE**（2026-11-30，advisor 亲跑复核；两轮执行器，Round 1 STOPPED＋Round 2 修复后 COMPLETE）

- **Worktree**: `.worktrees/project-plans-unification`，分支 `project-plans-unification`，BASE `9cfe24ad`。**已按 owner 指令 rebase 到 dev `46022f7c` 后 ff-only 落 dev（`46022f7c..3d3ee872`，2026-11-30，未 push）**；**worktree 与分支已按 owner 指令清理（2026-11-30：`git worktree remove` ＋ `git branch -d`，删前核实 worktree 干净、分支 tip `3d3ee872` 是 dev 祖先）**。
- **Commits**: `349843ef` `feat(plan)!: unify plan storage into the project plans/ directory`（44 文件，+3171/−1102，DCO）＋ `b9249431` `fix(plan): resolve the plan directory from the conversation's own runner`（3 源文件＋1 测试＋4 份验收取证，+176/−6，DCO）。rebase 到 dev `46022f7c` 后重写为 `2d631c54` ＋ `3d3ee872`（rebase 零冲突：dev 那笔 `46022f7c` 只碰 `pkg/process/peer*.go` 与 `pkg/state/session_store*.go`，与本案 48 文件无交集）。

### 执行轮次

- **Round 1**（`349843ef`）：Step 0–10 全绿；Step 11 真机 STOP —— exit_plan_mode 卡片渲染 `No plan found.`，归属未落盘。执行器按 STOP 1 报告，未即兴改设计。
- **Round 2**（`b9249431`）：定位根因并修复。**根因不是 `/tmp` vs `/private/tmp` 拼写**：探针实测四个 seam（`AgentContextForProject` 的 projectRoot / 工具 ctx 的 allowed plan path / `planModeLLM` 的 `ProjectRootFromContext` / 工具 ctx 的 mode）在 plan 模式下**一致且 sanctioned=true**，两期都被 `RecordPlanWrite` 记账。真正断点是 **TUI 用两个 runner 回答「哪个项目」**：写入路径用 `s.runner()`（surface 自己的 runner），审批门／评审／状态用 `conversationRunner(sid)`。会话绑定的项目与 surface 项目不同时，写入落一个 `plans/`、卡片读另一个 ⇒ `entry=<另一目録>/plans/plan.md docLen=0` ⇒ `No plan found.`。
- **修复**：`ChatSession.planProjectRoot(sessionID)`（`pkg/tui/chat_session.go`）＝`conversationRunner(sessionID)` 的一处答案；`chat_session.go:2571`、`chat_turn.go:823`、审批门 `chat_surface.go` 的 `ProjectRoot` 全部改走它。**未动**：`isSanctionedPlanWrite`/`isWithinDir` 逻辑、`RecordPlanWrite` 的 sanctioned 闸门、shell 写例外集与 scratch roots、T39/T40 的已知缝。
- **新证据**：`TestPlanSeamsResolveTheSameProjectRoot`（`pkg/tui/chat_session_test.go`）令 surface 项目 ≠ 会话项目，断言接线值／审批门值／解析出的计划都来自会话的 runner；旧访问器下 FAIL（"Not equal"），修复后 PASS。

### 我方（advisor）亲跑的判据

| 判据 | 结果 |
|---|---|
| `CGO_ENABLED=1 go build -tags fts5 ./...`（worktree HEAD） | exit 0 |
| `./pkg/state` `./pkg/tool` `./pkg/turn` `./pkg/run` `./pkg/agent` `./pkg/gateway` `./pkg/migrate` `./pkg/process` `./pkg/tui` 全量 | 全部 ok（5.4 / 22.0 / 4.4 / 45.9 / 0.3 / 13.3 / 2.8 / 233.5 / 211.1 s） |
| `gofmt -l cmd pkg third_party plugins` | 无输出 |
| 九符号删除 grep（`PlanDirForSession\|PlanDirForProject\|PlanPathForSession\|GetPlanForSession\|SetPlanForSession\|PlansForSession\|CopySessionPlans\|planSessionSegment\|sanitizeSegment` over `pkg cmd`） | **0** |
| `PlanFiles` in `pkg/state/mode.go` / `RecordPlanWrite` in `pkg/tool` / `func PlanDir(` in `plan_set.go` | 4 / 10 / `plan_set.go:44` |
| `TestPlanSeamsResolveTheSameProjectRoot` | ok 0.7s |
| scope：`git diff --name-only 9cfe24ad..HEAD` | 48 文件，全部落在 §5（44）与 §9 取证（4 份 `plans/395-accept-*.txt`）；`frontend/`·`editors/` **零**；worktree status 干净 |

### 验收（执行器取证，`plans/395-accept-*.txt`）

S1 计划落 `$PROJ/plans/` 且 `$HOME_DIR/workspace/plans/` 不存在；S2 卡片逐字渲染 `Plan file 1/2: 001-foundation.md` / `Plan file 2/2: 002-rollout.md`；S3 植入最新 `999-other.md` 后卡片零命中；S4 实现循环点名；S5 `write_file $PROJ/src/x.go` 被拒＋`shell printf x > $PROJ/plans/…` 被沙箱拒。S4 的两点如实限制留在取证文件里（本次无 README 故 entry 回退首期；稀疏 "Next phase" 在本节奏未现身，期次推进由 T26 钉住）。

### 已接受偏差（判其动机，非驳回）

1. `pkg/state` 不能 import `pkg/tool`（单向依赖），`PlanDir` 就地镜像最深存在父目录的 symlink 解析（`resolvePlanPath`/`planPathWithin`），未复用 `normalizeRootPath`。
2. `SinglePlanModePrompt` 定稿里的 "a system-wide refactor" 触发 `TestAdvisorPromptStaysSourceNeutral` 禁词，按 STOP 5 的逃生条款改为 "a system-wide restructuring"，语义不变。
3. TUI 审批浮层无 session 句柄，集文档经内部 `turn.ToolApprovalRequest.PlanText` 传递（HTTP wire 不变），浮层优先用它、保留读文件 fallback。
4. `/plan` 的「读在 Switch 前」按契约实现，但其「可见收益」不可观测（进 plan 模式先返回模式消息），测试改钉可观测契约。
5. 执行器另修一处解析缺陷：归属记录与解析出的目录可能用不同拼写（`/var` vs `/private/var`），`ownedPlanFiles` 改用 `samePlanDir` 比较（本轮实测该修复对归属过滤是必需的，对守卫不是）。
6. **前端回归未跑**：worktree 无 `frontend/node_modules`，且 diff 内 `frontend/`·`editors/vscode/` 零改动，typecheck/test/build 证明不了任何东西；未触碰 tsbuildinfo。
7. 全量 `./...` 由执行器在 Round 1 末跑过，唯一红为预存 `pkg/architecture TestTestFilesCorrespondToProductionFiles`；Round 2 只加一个测试文件，改以九包定点（我方全量亲跑）覆盖。

### 遗留（S2 已独立复现；一条验收工具缺陷本期修掉）

- **S2/S3 已由 advisor 独立复现（2026-11-30）**：隔离 home 驱动 TUI ＋ 修好的 fake provider，脚本 `enter_plan_mode → write 001 → write 002 → exit`（**object 形态 arguments**）。实测 `plan_files` 两期齐备、卡片逐字渲染 `Plan file 1/2: 001-foundation.md` / `Plan file 2/2: 002-rollout.md`。此前「未能独立复现」的原因不在产品，见下条。
- **根因在验收工具 `scripts/acceptance/fake_provider.py`（本期已修）**：`serve_tool_script` 只在**非流式**分支把脚本里的 `arguments` 规范成 JSON 字符串，流式分支把对象原样塞进 `delta.tool_calls[].function.arguments`；compat 线上该字段必须是字符串，客户端解不出来 ⇒ 该轮事件被判「零输出」⇒ 客户端**改用非流式重发**（`pkg/llm/openai/compat_llm.go` 的既有回退）⇒ 重发那一次吃掉**下一条**脚本条目。于是脚本第 0 条静默丢失、每次只执行一条——这就是我两次「进不了 plan 模式」的真相，也是执行器第一轮 STOP 与我复跑失败的共同误导源。修法＝在读脚本处一次性规范化（`_wire_arguments`），两种应答形状共用一个行为；`stream_tool_call` 同步改走它（旧写法对字符串参数会二次编码）。验证：流式 chunk 的 `arguments` 现为字符串；object 脚本三条全落盘（E0/E1/E2）；string 脚本仍三条全落盘（回归 S0/S1/S2）；S2 端到端见上。**该文件本在 §5 out-of-scope**（「复用既有 FAKE_DUMP_DIR，不加新开关」），本次修改由 owner 直接指令（必须定位根因并彻底修复）覆盖：未新增任何开关，只让两种入参形态同一行为。
- 顺带观察（预存、与本计划无关、未修）：agent 模式下 `exit_plan_mode` 仍会弹出审批卡；`enter_plan_mode` 在 `approval_policy: on-request` 下需要用户批准。
- 验收取证 4 份 txt 是新增文件（§9 要求），未并入源码提交；由 owner 决定是否保留在 `plans/`。
- 391 撞号仍待 owner 裁决，与本计划无关。

### 落 dev 后的门禁（主树，2026-11-30）

`git merge --ff-only` 落 `46022f7c..3d3ee872`（无 merge commit）。主树复核：`go build -tags fts5 ./...` 0；`pkg/run` 45.2s／`pkg/agent` 3.2s／`pkg/gateway` 13.7s／`pkg/migrate` 4.8s／`pkg/tui` 210.4s 全 ok；rebase 后先在 worktree 跑 `pkg/state` 4.4s／`pkg/process` 242.1s／`pkg/tool` 20.5s／`pkg/turn` 4.9s 全 ok；`gofmt -l cmd pkg third_party plugins` 空；九符号删除 grep 仍 0。

**一次假红（预存、非本批）**：四包并行跑时 `pkg/tool` 曾 FAIL，单跑与重跑均绿。原因在 `pkg/tool/shell_tool_test.go:2241` 用固定主机路径 `os.TempDir()/batch-escape`——并行跑多个包时两个测试二进制争同一路径，写入被沙箱以 `Operation not permitted` 拒绝，断言随顺序翻转。该文件不在本计划 diff 内，未修（预存测试设计缺陷，另计）。
