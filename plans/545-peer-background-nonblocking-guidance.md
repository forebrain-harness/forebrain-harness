# Plan 545: 跨进程 peers 即时通信的 AI-native 方案——用工具说明引导模型偏好后台/非阻塞执行

- **Generated and delivered by**: qoqo/Kimi-K3.1-Pro@max
- **Review rounds**: 6
- **Last review conclusion**: Verdict: approve — 上轮唯一的索引残留已修复，当前计划集 **no material problems**。

> **Executor instructions**: 按步骤顺序执行，每步跑验证命令并确认预期结果后再进下一步。触发
> "STOP conditions" 时停下报告，不要即兴发挥。完成后更新 `plans/README.md` 本计划状态行——
> 除非评审方派发你并声明由其维护索引。
>
> **Drift check（先跑）**:
> `git diff --stat a6d67050 -- pkg/run/subagent.go pkg/run/peer_tools.go pkg/run/peer_tools_test.go pkg/run/subagent_test.go pkg/tool/process_tool.go pkg/tool/process_tool_test.go pkg/tool/shell_tool.go pkg/tool/shell_tool_test.go plans/README.md`
> 与 `git status --porcelain -- pkg/run pkg/tool plans`。若上述文件有改动，把下面摘录与现场对照；
> 内容不符即 STOP 1。仅行号漂移不算不符。

## Status

- **Priority**: P1
- **Effort**: S
- **Risk**: LOW（仅改模型可见的工具说明文本＋golden；零机制/并发改动）
- **Depends on**: none（取代 REJECTED 的 543/544）
- **Category**: direction（owner 裁决：最 AI-native，系统提示词/工具说明引导）
- **Planned at**: commit `a6d67050`（dev），2026-12-19

## Why this matters

owner 原始问题：收信方 busy 时跨进程 peer 消息进 Message queue 排队，阻塞在子代理/长 shell 工具调用时
一直收不到、收到也过时。根因是**主代理循环单线程、阻塞在长时间工具调用里**。543/544 的"并行 LLM 旁路
回答＋生命周期绑定"经两轮外部评审 rework（机械复杂、残余 TOCTOU 竞态、可能冗余、每 busy 消息一次 LLM），
属过度工程，已被 owner 否决。

owner 拍板最 AI-native 思路：**用工具说明引导模型倾向非阻塞 background 模式**——派发 background 子代理
（`subagent_send`）、用后台进程（`process`）跑长命令，少用阻塞式 `subagent_run`/`subagent_fanout`/
`subagent_wait`/前台 `shell`。后台任务结束**本就主动回报**主代理，主代理无需阻塞等待，于是长期保持前台
响应、即时收发 peer。零并发机制、零生命周期协调、零冗余回复、零额外 LLM 请求。工具说明每轮随工具定义
送达模型、正是"阻塞 vs 后台"的决策点，是最高杠杆落点。

**性质（诚实）**：行为倾向引导，降低主代理阻塞频率、提升 peer 响应性，**非硬保证**；**非零成本**——更长的
工具描述带来持续 schema token 增量与一次性前缀缓存失效（见 Maintenance）。它取代而非叠加 543/544 的机制。

## Current state

基线 `a6d67050`（dev），工作区干净（仅 plans/）。**关键（provider-facing 链已核实）：模型实际接收的是
`llm.NewTool` 的 `Description()`（descA）**——`pkg/llm/tool.go:46,64` 将 `description` 标注为
"as shown to the LLM"；`pkg/agent/agent.go:332` `tracedLLM.Execute(ctx, session, a.tools)` 直接传 `a.tools`；
`pkg/tool/registry.go:309-316 Register` 只注册工具、不用 meta 重写；provider-prefix 测试辅助
`serializeToolTable`（`pkg/run/runner_test.go:2745-2758`）读 `[]*llm.Tool.Description()` 构造前缀字节。
`RegisterToolMeta` 的 `meta.Description`（descB）是**注册/调度/目录元数据面**（`renderedToolTable`
（`config_test.go:547`）等读它），**不是直接进 provider 请求的那份**。
工具描述有**两种接线**（已逐字核实）：

- **单 desc 同设两处**（`addSubagentLifecycleTool`，`subagent.go:4473`）：`llm.NewTool(name, desc, fn)` 与
  `RegisterToolMeta(Description: desc)` 用**同一字符串**。适用 `subagent_send`(:4245)、`subagent_wait`(:4354)、
  `subagent_continue`(:4424)。→ 改那一个 desc 字面量即同时改 provider 面与元数据面。
- **两段不同文本**（`subagent_run`、`subagent_fanout`）：`llm.NewTool` 的 descA（**provider-facing，模型面，承重**）
  与 `RegisterToolMeta` 的 descB（元数据面，同步以保持一致）**不同**。
  - `subagent_run`：descA(:409) `"Run a bounded isolated agent for a subtask and return its final text output."`；
    descB(:505) `"Use when delegating one self-contained subtask and you want to block until it finishes: runs a bounded isolated agent and returns its final text output."`
  - `subagent_fanout`：descA(:4036) `"Run multiple subtasks concurrently in isolated agents and aggregate results. Returns a JSON array of results."`；
    descB(:4226) `"Use when running several independent subtasks at once: dispatches them concurrently in isolated agents and aggregates results."`
- **阻塞归类**：`subagentDispatchTool`(:639) 把 `subagent_run`、`subagent_fanout` 列为阻塞派发（`runAcrossApprovals`）；
  `subagent_wait` 阻塞至超时；前台 `shell` 阻塞至 timeout；`subagent_continue` 亦等待完成。
- **非阻塞替代**：`subagent_send`（fire-and-forget）、`process`（`processToolDescription`(:46) `"Run a command that outlives this call ... start returns immediately ... Prefer this over shell for anything that does not finish ..."`）。
- **后台主动回报（owner 断言，已核实）**：后台子代理 `pkg/process/one_shot.go:96 deliverSubagentReport`；
  后台进程 `pkg/run/runner.go:163 ProcessExitNote func(tool.ProcessExitInfo)`＋`pkg/tool/process_tool.go:109 notifyExit`。
- **peer 上下文**：`pkg/run/peer_tools.go:36` `peerSendDescription`（原文见 Step 5）。
- **主编码系统提示词**：`pkg/run/runner.go:1255 desc := cfg.Description`（默认 `"Forebrain Harness agent"`），config 驱动、
  无单一富文本常量 → 本方案以**工具说明**为落点。
- **golden**：`pkg/run/peer_tools_test.go:539 TestPeerToolDescriptionsAreTheStableText` 的 `want` map 逐字等值钉住
  `peer_list`(:542)、`peer_send`(:543)、`subagent_status`、`subagent_wait`(:545)、`subagent_list`（同时断言
  `registered.Description()` 与 `meta.Description`）；`pkg/tool/shell_tool_test.go:2412` 仅关键词断言
  `shellToolDescription` 含 `"timeout_ms defaults to 120000"`（追加文本保留该子串即不破）；`:799`
  `TestPeerToolDescriptionsNameNoVendor` 是厂商名守卫（新增句无品牌名→不受影响）。

### 约定

- 模型可见文本 provider-neutral 英文、**逐字固定**；每条改后配**完整等值 golden**（在所属包测试文件），关键词守卫仅作补充。
- 引导须**有分寸**：阻塞对"短小有界、立即需要结果"的任务仍合适；只引导"长任务/需保持 peer 响应"时偏后台。
- 每处新增是该工具特有侧面，不重复堆砌同一句原则。
- **文本精简**：控制 schema token 增量与一次性前缀缓存失效成本。

## Commands you will need

| Purpose | Command | Expected |
|---|---|---|
| Env | `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"` | — |
| Build | `CGO_ENABLED=1 go build -tags fts5 ./...` | exit 0 |
| Vet | `CGO_ENABLED=1 go vet -tags fts5 ./pkg/run ./pkg/tool` | exit 0 |
| Fmt | `gofmt -l pkg/run pkg/tool` | 无输出 |
| 聚焦测试 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run ./pkg/tool -count=1` | all pass |
| 描述 golden | `CGO_ENABLED=1 go test -tags fts5 ./pkg/run ./pkg/tool -run 'Descriptions|SteerTowardBackground' -count=1` | PASS |

（命令来自 FOREBRAIN.md，已核实。）

## Scope

**In scope**（仅可改）:
- `pkg/run/subagent.go`（`subagent_run` descA+descB、`subagent_send` desc、`subagent_wait` desc、`subagent_fanout` descA+descB）
- `pkg/run/peer_tools.go`（`peerSendDescription`）
- `pkg/tool/process_tool.go`（`processToolDescription`）
- `pkg/tool/shell_tool.go`（`shellToolDescription`）
- `pkg/run/peer_tools_test.go`（golden map 同步＋run/subagent 引导守卫）
- `pkg/run/subagent_test.go`（`subagent_run`/`subagent_send`/`subagent_fanout` 完整等值 golden）
- `pkg/tool/process_tool_test.go`（process 完整等值 golden＋守卫）
- `pkg/tool/shell_tool_test.go`（shell 完整等值 golden＋守卫）
- `plans/README.md`（状态行）

**Out of scope**（勿动）:
- 任何机制/并发/生命周期代码（543/544 的旁路、`peerSteered`、`SteerSeq`/`SteerPending`/`RunContext`、`peer_side_reply.go` 等）。
- 工具**行为**（`subagent_run`/`subagent_fanout` 仍阻塞派发、后台回报路径不变）——只改描述文本。
- `subagent_continue` 描述与行为（**排除**，见 Maintenance 残余限制）、`peerListDescription`、`subagent_status`、`subagent_list`。
- 主编码代理 config `Description`。

## Git workflow

- 隔离 worktree `.worktrees/exec-545-peer-background-guidance`（从 HEAD 建分支同名）；不 push、不合并进用户分支；
  APPROVE 后评审方 ff-only 合并回 dev、删 worktree/分支。conventional commits
  （如 `docs(tools): steer model toward background execution for peer responsiveness`）。无关改动不碰。

## Steps

### Step 1: `subagent_run` 双描述（descA 为 provider-facing 模型面，承重）

`pkg/run/subagent.go`：
- **descA（llm.NewTool，:409，provider-facing 模型面，承重）逐字改为**：
  `"Run a bounded isolated agent for a subtask and return its final text output. This call blocks; for long tasks or to stay responsive to peer messages, prefer subagent_send."`
- **descB（RegisterToolMeta，:505，元数据面，同步保持一致）逐字改为**：
  `"Use when delegating one self-contained subtask and you want to block until it finishes: runs a bounded isolated agent and returns its final text output. This call blocks. For a long task, or to stay responsive to incoming peer messages, prefer subagent_send (returns immediately; the subagent reports its result on completion)."`

**Verify**: `go build -tags fts5 ./pkg/run` exit 0。

### Step 2: `subagent_send`/`subagent_wait`（单 desc，改一处即两面）

`pkg/run/subagent.go`：
- `subagent_send`(:4246) desc 末尾**逐字追加**：
  `" The subagent reports its final result to you proactively on completion, so you never need to block waiting for it and stay responsive to peer messages."`
- `subagent_wait`(:4355) desc 末尾**逐字追加**：
  `" This call blocks up to the timeout. Avoid long waits when you must stay responsive to peer messages - a subagent's completion report arrives on its own."`

**Verify**: `go build -tags fts5 ./pkg/run` exit 0。

### Step 3: `subagent_fanout` 双描述（同类阻塞派发，纳入引导）

`pkg/run/subagent.go`：
- **descA（llm.NewTool，:4036，provider-facing 模型面，承重）末尾逐字追加**：
  `" This call blocks until all subtasks finish; to stay responsive to peer messages, prefer multiple subagent_send dispatches."`
- **descB（RegisterToolMeta，:4226，元数据面，同步保持一致）末尾逐字追加**：
  `" This call blocks until all subtasks finish. To stay responsive to peer messages, prefer multiple subagent_send dispatches (each reports back on completion)."`

**Verify**: `go build -tags fts5 ./pkg/run` exit 0。

### Step 4: `process`/`shell`（长命令后台决策点）

- `pkg/tool/process_tool.go:46` `processToolDescription` 末尾**逐字追加**：
  `" Background processes report their exit to you proactively on completion and start returns immediately, so using process instead of a blocking shell call for long commands keeps you responsive to peer messages."`
- `pkg/tool/shell_tool.go:93` `shellToolDescription` 末尾**逐字追加**：
  `" For a long-running command prefer the process tool (background) so it does not block your main loop, especially to stay responsive to peer messages."`

**Verify**: `go build -tags fts5 ./pkg/tool` exit 0；`shell_tool_test.go:2412` 的 `"timeout_ms defaults to 120000"` 子串仍在（追加不破）。

### Step 5: `peer_send`（peer 上下文原则句）

`pkg/run/peer_tools.go:36` `peerSendDescription` 末尾**逐字追加**：
`" To exchange peer messages promptly, keep your main loop non-blocking: dispatch long subtasks with subagent_send and long commands with the process tool (background) instead of blocking calls - background tasks report back on completion."`
（`peerListDescription`、`subagent_status`、`subagent_list` 不动。）

**Verify**: `go build -tags fts5 ./pkg/run` exit 0。

### Step 6: 完整等值 golden＋关键词守卫（分属各包，避免跨包引用未导出常量）

**golden 等值（每条描述在所属包测试文件逐字等值）**：
- `pkg/run/peer_tools_test.go:539` map：更新 `peer_send`(:543)、`subagent_wait`(:545) 为新文本。
- `pkg/run/subagent_test.go`：新增 `TestSubagentToolDescriptionsAreTheStableText`——对 `subagent_run`（descA+descB）、
  `subagent_send`、`subagent_fanout`（descA+descB）逐字等值（经 fixture 取 `registered.Description()` 与
  `fac.Tools.ToolMetaByName(...).Description`，同 `TestPeerToolDescriptionsAreTheStableText` 的取法）。
- `pkg/tool/process_tool_test.go`：新增 `TestProcessToolDescriptionIsTheStableText`——`processToolDescription` 逐字等值。
- `pkg/tool/shell_tool_test.go`：新增 `TestShellToolDescriptionIsTheStableText`——`shellToolDescription` 逐字等值。

**关键词守卫（补充，防引导被无意删改）**：
- `pkg/run/peer_tools_test.go` `TestToolDescriptionsSteerTowardBackground`：仅断言本包可及的
  `peerSendDescription` 含 `non-blocking`、`subagent_send` 描述含 `proactively`、`subagent_wait` 描述含 `blocks up to the timeout`、
  `subagent_run`/`subagent_fanout` 的 **descA（provider-facing）** 含 `subagent_send`（**不断言 pkg/tool 的未导出常量**）。
- `pkg/tool/process_tool_test.go`：`processToolDescription` 含 `Background processes report their exit to you proactively`
  （完整子串含 `to you`，与定稿一致）。
- `pkg/tool/shell_tool_test.go`：`shellToolDescription` 含 `process tool (background)`。

**Verify**: `go test -tags fts5 ./pkg/run ./pkg/tool -run 'Descriptions|SteerTowardBackground' -count=1` PASS（编译通过、无跨包未导出引用）。

## Test plan

- 更新：`TestPeerToolDescriptionsAreTheStableText` map（peer_send、subagent_wait）。
- 新增完整等值 golden：`TestSubagentToolDescriptionsAreTheStableText`（run 包）、`TestProcessToolDescriptionIsTheStableText`、
  `TestShellToolDescriptionIsTheStableText`（tool 包）。
- 新增关键词守卫：`TestToolDescriptionsSteerTowardBackground`（run 包，不跨包引用）＋process/shell 各自包内关键词断言。
- 回归：`pkg/run`、`pkg/tool` 全包过（仅文本变化，无行为改动）。
- 验证：build/vet/gofmt＋聚焦测试（含编译期检查，杜绝跨包未导出引用）。**真实模型 A/B** 留 owner。

## Done criteria

ALL must hold:
- [ ] `CGO_ENABLED=1 go build -tags fts5 ./...` exit 0
- [ ] `CGO_ENABLED=1 go vet -tags fts5 ./pkg/run ./pkg/tool` exit 0
- [ ] `gofmt -l pkg/run pkg/tool` 无输出
- [ ] `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run ./pkg/tool -count=1` 全 pass
- [ ] 七条描述（含 subagent_run/fanout 双份）按 Step 1-5 逐字改定；**每条 provider-facing descA/常量均有完整等值 golden**；关键词守卫不跨包引用未导出常量
- [ ] `go test -tags fts5 ./pkg/run ./pkg/tool -run 'Descriptions|SteerTowardBackground' -count=1` PASS
- [ ] `git status --porcelain -- pkg/run pkg/tool plans` 仅 in-scope 文件
- [ ] `plans/README.md` 状态行更新

## STOP conditions

1. Current state 摘录与现场不符（尤其某工具是单 desc 还是双 desc 接线与摘录不符）。
2. 某步验证合理修复后仍两次失败。
3. 需要改工具**行为**或新增机制代码——偏离"仅改工具说明"，停下报告。
4. 某描述被多处 golden 钉住且语义冲突无法同时满足——报告，勿删 golden 了事。
5. 新增测试因跨包引用未导出常量编译失败——把该断言移到常量所属包测试文件，勿导出生产常量迁就测试。

## Maintenance notes

- **非硬保证**：行为倾向引导；若实测模型仍频繁阻塞，再考虑机制层（另一计划）。
- **成本**：更长工具描述带来持续 schema token 增量＋一次性前缀缓存失效；已尽量精简，后续加新引导须同样克制。
- **残余限制**：`subagent_continue` 亦阻塞等待完成且无保留上下文的异步等价物，本期**排除**——不是所有场景都能非阻塞；
  `subagent_run`/`subagent_fanout` 对"短小有界、立即需要结果"仍是正确选择，引导仅针对长任务/peer 响应场景。
- **双描述接线**：`subagent_run`/`subagent_fanout` 的 **provider-facing 模型面是 `llm.NewTool` 的 `Description()`（descA）**
  （`a.tools` 直接进 `tracedLLM.Execute`；provider-prefix 由 `serializeToolTable` 读 `[]*llm.Tool.Description()` 构造），
  `RegisterToolMeta` 的 `meta.Description`（descB）是注册/调度/目录元数据面；改引导时**两处都要同步**（descA 承重、descB 保持一致）
  并防漂移；`addSubagentLifecycleTool` 类工具改单 desc 即可。
- 后续新增阻塞型工具，其描述应同样标注"阻塞＋何时偏后台"，并纳入对应等值 golden 与守卫。
- 真实模型验收（owner）：同树两进程，A 被引导后派 `subagent_send`/后台 `process` 跑长任务，B `peer_send` 给 A →
  A 前台保持响应、即时收发；后台任务结束 A 收到主动回报。

## Provenance

- 原稿由 qoqo/Qwen4-Max@xhigh 起草（543/544）；545 为 owner 改方向后立，经 qoqo/Kimi-K3.1-Pro 外部评审修订。
  头部自动戳记录最新交付模型与评审轮次（原作者与修订者以此区分）。基线 dev `a6d67050`。
- 方向演进：543/544（LLM 旁路＋生命周期绑定）两轮 rework → owner 改选最 AI-native 工具说明引导，立 545；
  543/544 标记 REJECTED。545 第 1 轮 approve-with-changes（测试分包/大小写/全等值 golden/双描述/fanout 与 continue 收口）全部折入。

## Implementation Status

- **Verdict: APPROVE（执行＋评审通过；owner 指令后已 ff-only 合入 dev `b3c60bd4`，worktree/分支已删）**。2026-12-19。
- **Worktree/branch**: `.worktrees/exec-545-peer-background-guidance`，分支 `exec-545-peer-background-guidance`（owner 指令合并后已删除）。
- **Executor**: minimax-mplan-cn/DeepSeek-Flash@max（general-purpose 子代理，owner 交接）。**Commit**: `b3c60bd4`
  `docs(tools): steer model toward background execution for peer responsiveness`（DCO signed-off，基于 `a6d67050`）。
- **Files changed（恰 8 个 in-scope，无越界）**: `pkg/run/subagent.go`、`pkg/run/peer_tools.go`、`pkg/tool/process_tool.go`、
  `pkg/tool/shell_tool.go`、`pkg/run/peer_tools_test.go`、`pkg/run/subagent_test.go`、`pkg/tool/process_tool_test.go`、
  `pkg/tool/shell_tool_test.go`。
- **评审（tech lead 在 worktree 亲跑，非采信执行器报告）**：
  - Scope：`git diff --stat a6d67050..HEAD` 恰上述 8 文件；`git status --porcelain` 干净（已提交）。
  - 全 diff 精读：7 处描述逐字与计划一致；`subagent_run`/`subagent_fanout` 双描述（descA provider-facing＋descB 元数据）均改；
    `subagent_send`/`subagent_wait` 单 desc 追加；`process`/`shell`/`peer_send` 追加。无机制/行为改动。
  - 新测试审计：全等值 golden（`TestSubagentToolDescriptionsAreTheStableText`、`TestProcessToolDescriptionIsTheStableText`、
    `TestShellToolDescriptionIsTheStableText`）＋关键词守卫（`TestToolDescriptionsSteerTowardBackground` 读 provider-facing
    `registered.Description()`=descA，不跨包引用 pkg/tool 未导出常量）。断言有意义、文本与计划逐字一致。
  - 亲跑命令：`gofmt -l pkg/run pkg/tool` 空；`go vet -tags fts5 ./pkg/run ./pkg/tool` exit 0；
    `go build -tags fts5 ./...` exit 0（仅 libtokenizers 既有 macOS 版本 ld 警告）；
    `FOREBRAIN_HOME=scratch go test -tags fts5 ./pkg/run ./pkg/tool -count=1` → `ok pkg/run 57.168s`、`ok pkg/tool 24.884s`、0 FAIL；
    描述聚焦 `-run 'Description|Descriptions|SteerTowardBackground'` 两包 ok。
- **偏差/说明**：
  1. 计划的聚焦命令正则 `Descriptions|SteerTowardBackground` 不匹配单数命名的 `TestProcessToolDescriptionIsTheStableText`/
     `TestShellToolDescriptionIsTheStableText`；执行器保留计划给定的测试名，二者由全包测试与更宽 `Description|...` 正则覆盖并 PASS。
     属计划文本小瑕疵，非实现缺陷；后续可将该正则改为 `Description|Descriptions|SteerTowardBackground`。
  2. 行号较计划摘录略有漂移（如 subagent_run descB :505→:507、fanout :4036→:4039），内容逐字一致——按计划"仅行号漂移不算 STOP"。
  3. 未跑真实模型 A/B（模型是否因此更多选 `subagent_send`/`process`、peer 往返是否更即时）——按计划留 owner。
- **合并（owner 2026-12-19 指令）**：`git merge --ff-only exec-545-peer-background-guidance` → dev HEAD `b3c60bd4`（8 文件 +124/−11）；
  `git worktree remove`＋`git branch -d` 完成。**合并态主树亲跑**：gofmt 空、build 两包 exit 0、
  `pkg/run` ok 58.017s＋`pkg/tool` ok 26.293s 零 FAIL。未 push（owner 未要求）。
- **未做**：真实模型 A/B 验收（owner）。