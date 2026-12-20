# Plan 544: 跨进程 peer 消息即时旁路回答——扩展到 busy 子代理（双通道＋生命周期绑定）

> **REJECTED（2026-12-19，owner 裁决）**：随 543 一并否决——并行 LLM 旁路回答＋生命周期绑定经两轮外部评审
> rework，属过度工程。owner 改选最 AI-native 的工具说明引导方案，见 **545**
> （`plans/545-peer-background-nonblocking-guidance.md`）。本文保留作历史分析，勿执行。

- **Generated and delivered by**: qoqo/Kimi-K3.1-Pro@max
- **Review rounds**: 6
- **Last review conclusion**: Verdict: approve — 上轮唯一的索引残留已修复，当前计划集 **no material problems**。

> **Executor instructions**: 按步骤顺序执行，每步跑验证命令并确认预期结果后再进下一步。触发
> "STOP conditions" 时停下报告，不要即兴发挥。完成后更新 `plans/README.md` 本计划状态行——
> 除非评审方派发你并声明由其维护索引。
>
> **前置**：依赖 543（`plans/543-peer-immediate-side-reply-primary.md`）已落地——复用其
> `peer.FrameKindSideReply`、`run.AskPeerSideReply`/`PeerSideReplyPrompt`/`sideQuestionMessages(prompt)`、
> `pkg/process/peer_side_reply.go` 的 `sendSideReply`（身份参数化）/在途守卫/常量、`pkg/run` 的
> `Controller.SteerSeq`/`SteerPending`/`RunContext`/`InputQueue.SteerSeq`/`PendingSteerSeq`。先读 543 Current state。
>
> **Drift check（先跑）**:
> `git diff --stat <543 落地 SHA> -- pkg/run/subagent.go pkg/run/subagent_test.go pkg/run/side_question.go pkg/run/side_question_test.go pkg/run/controller.go pkg/run/turn_input.go pkg/process/peer_inbound.go pkg/process/peer_side_reply.go pkg/process/peer_side_reply_test.go`
> 与 `git status --porcelain -- pkg/run pkg/process plans`。把下面摘录与现场对照；内容不符即 STOP 1。仅行号漂移不算不符。

## Status

- **Priority**: P1
- **Effort**: M
- **Risk**: MED（为子代理重建忠实请求前缀；与 live 子代理执行并发；生命周期绑定）
- **Depends on**: plans/543-peer-immediate-side-reply-primary.md
- **Category**: direction（owner 裁决：子代理也覆盖；即时回答形态 A）
- **Planned at**: commit `a6d67050`（dev），2026-12-19（543 落地后重钉基线）

## Why this matters

owner 裁决子代理目标也走即时旁路回答。发给 busy 子代理（`peer_list` 可见、`<会话>/<roster key>`）的 peer
消息现状经 `run.SteerLiveSubagent` 插话进子代理队列，同样要等子代理正在执行的长工具调用结束才被读到。
本计划让这类消息也立即得到一条基于**子代理自身上下文**的旁路回答回给发信方，steer 照旧，并同 543 做
**生命周期绑定**（仅 Steered 触发、ctx 系子代理 run、发送前 steer 未消费守卫），避免误发/迟发重造过时消息。

承重可行性（已核实）：`r.summaryLLM`（`runner.go:955-1045`）含全部 typed-subagent wrapper，按 ctx 标记自动
替换系统提示/过滤工具/路由模型。子代理 continuation 的官方"从 record 忠实重建上下文"路径
`subagentRecordContext`（`subagent.go:2882`）一次装齐全部前缀标记。复用它＋`sideQuestionPrefix(workerSessionID)`
即让旁路请求与子代理自己的 turn 同前缀。**唯一忠实性缺口**：`AskSideQuestion` 把 QuerySource 硬覆盖为
`side_question`，会改 `memoryCaptureAllowedForSource`→换冻结 memory instruction 变体→前缀字节分叉；子代理
旁路**必须保留 `record.QuerySource`（`agent:*`）**。

## Current state

基线 `a6d67050`（dev）。签名均已逐行核实：

- `pkg/run/subagent.go`
  - `mergedSubagentRecord(r, conversationSessionID, agentKey) (agent.HistoryEntry, bool, error)`(:3444)：
    `agent.GetMerged(fac.subagentScopeRoot(), agent.Query{SessionID:conv, TaskID:agentKey})`。**无导出 record 入口→新函数落 pkg/run。**
  - `subagentRecordPin(ctx, fac, record) (SubagentModelOverride, error)`(:2834)：`record.Model==""`→空 pin；
    `ModelLive` 重读当前行，行被撤→**报错**（continuation 同语义）。
  - `subagentRecordContext(ctx, fac, record, pin) context.Context`(:2882)：装 `WithSubagentRun(true)`、
    fork/typed 标记、`WithSubagentModelOverride(pin)`、custom `WithSubagentToolPolicy`、`WithHookAgentID`、
    `WithConversationSessionID(record.SessionID)`、`llm.WithAgentSessionID(record.WorkerSessionID)`、双 root、
    `WithIsolatedWorktree`、batch 标记、`llm.WithPromptCacheKey`、`WithQuerySource(record.QuerySource)`。
  - `SteerLiveSubagent(r, conv, agentKey, in) (SubagentDelivery, error)`(:3130)→`steerRunningSubagent`(:3099)：
    `ch.queue.Steer(in)`→`SubagentDeliverySteered`(:3060)；runtime 未附着→`SubagentDeliveryQueued`(:3065)；
    `ch.running==nil`→`ErrSubagentNotRunning`；key 未知→`ErrSubagentNotFound`。**不过滤 Origin**。
  - **queue↔Controller（生命周期承重）**：`ch.queue = control.SessionQueue(workerSessionID)`(:882)、
    `ch.control = control`(:881)、`ch.runID = record.RunID`(:872)。子代理 run 经 `TrackChild` 注册进 Controller，
    其 queue 即 Controller 的会话队列→**543 的 `Control.SteerPending(runID,seq)`/`RunContext(runID)` 对子代理 run 同样适用**。
  - `subagentRunContext`(:1681) 装 `llm.WithoutUsageAccumulator`(:1682)。worker transcript 存于 `workerSessionID`(:2221)；
    fork 系统冻结 `SessionPromptState(workerSessionID, forkSystemPromptKey)`(:1947)。
- `pkg/run/side_question.go`（543 后）：`sideQuestionPrefix(ctx,transcript,tools,sessionID)`(:130) fork 分支按 sessionID 读冻结系统、
  用 `r.LoadedTools()`；`sideQuestionMessages(prefix,question,prior,prompt)`；`PeerSideReplyPrompt`（逐字 golden）；
  `AskSideQuestion`(:78) 快照 main/transcript/summaryLLM，`chain.Execute` 锁外；返回含 `CutOff`。
- `pkg/run/runner.go:955-1045`：summaryChain 含 typed wrapper；`r.mu.load` 只快照指针；wrapper 并发安全；零 transcript 写。
- `pkg/run/controller.go`/`turn_input.go`（543 后）：`Controller.SteerPending(runID,seq) bool`（`Get(runID)`→`state.input.PendingSteerSeq`；
  run 不存在→false）、`Controller.RunContext(runID)(context.Context,bool)`、`InputQueue.SteerSeq(in)(int,bool)`。
- `pkg/process/peer_inbound.go` `deliverToSubagent`(:677)：`runner,ok:=BoundRunnerForSession(ctx,target.SessionID)`；
  `_,err:=run.SteerLiveSubagent(runner,target.SessionID,target.AgentKey,peerInput(PeerPrompt{...Origin:state.MessageOriginPeer...}))`；
  `err==nil`→return ""；`ErrSubagentNotRunning`→转交 dispatcher（`deliverToPrimary` note+信封，:695-700）；`ErrSubagentNotFound`→`peerRefusedAgentGone`。
- `pkg/process/peer_side_reply.go`（543）：`sendSideReply(ctx, replyFromAgentID, fromName, modeSessionID, a, answer)`
  （回复门/全新 chain/Kind/pacer/KeyDir/tracker.remember）；`sideReplyInFlight map[string]bool`；`peerSideReplyNote`/`peerSideReplyNotice`/`peerSideReplyTimeout`。
- `pkg/process/peers.go`：`peerService.name/addr/hopKey/layout.Dir`（mu 下）、`modeFor`(:1496)、`peerSlug`(:1609)。
- `pkg/process/peer_outbound.go:465` `sender`：子代理名 `name+"."+peerSlug(key)`、id `sid+"/"+key`（`selfID`:451）。
- 测试基建：`pkg/process/peer_side_reply_test.go`（543 建，`peerTestView`/`peerTestDirsFor`/`sideReplyAsk` seam）；
  `pkg/run/subagent_test.go`（record/channel 夹具）；`pkg/run/side_question_test.go`。

### 约定

- 模型可见文本 provider-neutral 英文、逐字固定＋golden；always-on 无开关；防乒乓用 `Kind` 不加次数帽（裁决 8）。
- 子代理旁路只读：不写 transcript、不开 run、不执行工具、不膨胀 gauge（`WithoutUsageAccumulator`）。

### 忠实性边界（诚实披露，非正确性问题）

- **前缀忠实 ≠ 整请求逐字相同**：planMode/LSP/peerAwareness/sessionTodo 尾部 reminder 在 summaryChain **之外**
  （`runner.go:1051-1065`），旁路按设计不带（与 compaction/btw 同），live 子代理轮带。head+history+system+tools 忠实。
- **PromptCacheKey 缓存分区可能不同→缓存 MISS**：旁路 ctx 源自 run ctx，无 dispatch cacheKey→`subagentRecordContext`
  回落 `record.SessionID`（`subagent.go:2952-2956`），live dispatch 可能带自己的 cacheKey（:2177）。前缀字节忠实，
  provider 缓存键可能不同→该次旁路可能整段前缀重计费。即时回答的代价，非正确性问题；不为此接 dispatch cacheKey。

## Commands you will need

| Purpose | Command | Expected |
|---|---|---|
| Env | `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"` | — |
| Build | `CGO_ENABLED=1 go build -tags fts5 ./...` | exit 0 |
| Vet | `CGO_ENABLED=1 go vet -tags fts5 ./pkg/run ./pkg/process` | exit 0 |
| Fmt | `gofmt -l pkg/run pkg/process` | 无输出 |
| 聚焦测试 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run ./pkg/process ./pkg/turn -count=1` | all pass |
| 子代理旁路定点 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process -run '^TestPeerSideReplySubagent' -count=1 -v` | 7 `--- PASS`（Step 3 七条） |
| 前缀忠实定点 | `CGO_ENABLED=1 go test -tags fts5 ./pkg/run -run '^TestSubagentSideQuestion' -count=1 -v` | 5 `--- PASS`（Step 1 五条） |
| 架构守卫 | `CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1` | 无新增 FAIL（配对守卫含 543 已满足） |

**Fresh worktree 接线**：同 543——`third_party/pdfium`/`libtokenizers` symlink 主树、`pkg/gateway/dist` 拷主检出；
architecture 先采集基线 FAIL 名单再判"无新增"。

## Scope

**In scope**:
- `pkg/run/side_question.go`、`pkg/run/side_question_test.go`（`AskSubagentSideQuestion`）
- `pkg/run/subagent.go`、`pkg/run/subagent_test.go`（`SteerLiveSubagentSeq` 捕获 seq）
- `pkg/process/peer_inbound.go`（`deliverToSubagent` 触发＋seq 捕获）
- `pkg/process/peer_side_reply.go`（子代理触发/生命周期守卫/注记；复用 543 sendSideReply）
- `pkg/process/peer_side_reply_test.go`（子代理用例）
- `plans/README.md`（状态行）

**Out of scope**:
- 543 共享机制主体（Kind/sendSideReply 门/链/pacer/在途守卫/常量/Controller 接缝）——复用。
- `subagentRecordContext`/`subagentRecordPin`/`mergedSubagentRecord` 本体——复用不改。
- 子代理 steer/转交 dispatcher/审批 行为语义；`/btw` 子代理视图（仍 `SubagentViewHidden`，`slash.go:117`）；
  TUI/web 渲染；信封线格式；surface queue hook。

## Git workflow

- 隔离 worktree `.worktrees/exec-544-peer-side-reply-subagent`（从 543 落地后 dev HEAD 建分支同名）；不 push、不合并进用户分支；
  APPROVE 后评审方 ff-only 合并、删 worktree/分支。conventional commits（`feat(peer): immediate side reply for busy subagents`）。无关改动不碰。

## Steps

### Step 1: `run.AskSubagentSideQuestion`（忠实重建子代理前缀的只读请求）

`pkg/run/side_question.go` 新增：
```go
func AskSubagentSideQuestion(ctx context.Context, r *Runner, conversationSessionID, agentKey, message string) (SideQuestionResult, error)
```
体：
1. `record, ok, err := mergedSubagentRecord(r, conversationSessionID, agentKey)`；err/!ok→返回 err。
2. `fac := r.subagentFactory()`；`pin, err := subagentRecordPin(ctx, fac, record)`；err→返回 err（行被撤响亮失败，无回复）。
3. `hostCtx := subagentRecordContext(ctx, fac, record, pin)`（已装 AgentSessionID=worker、QuerySource=record.QuerySource、双 root、pin、policy、PromptCacheKey）。
4. `if strings.TrimSpace(record.Model)=="" { hostCtx = r.conversationModelSelection(hostCtx, record.SessionID) }`（无 pin 继承父会话 selection；worker 无 row）。
5. `hostCtx = llm.WithMutedForegroundStream(hostCtx)`；`llm.WithoutOutputLimitContinuation(hostCtx)`；`llm.WithoutUsageAccumulator(hostCtx)`。
   **不要** `WithQuerySource(SideQuestionSource)`——保留 `record.QuerySource`（忠实性缺口，承重）。
6. `r.mu.load.RLock()` 快照 main/transcript/chain；nil→`ErrSideQuestionNotLoaded`。
7. `prefix, tools, err := r.sideQuestionPrefix(hostCtx, transcript, main.Tools(), record.WorkerSessionID)`。
8. `messages := sideQuestionMessages(prefix, message, nil, PeerSideReplyPrompt)`；`res, err := chain.Execute(hostCtx, messages, tools)`。
9. 返回 `SideQuestionResult{Answer:TrimSpace(res.Message.TextContent()), ToolCalled:len(res.Message.ToolCalls)>0, CutOff:llm.OutputLimitReached(res.StopReason)}`。

**Verify**: `go build -tags fts5 ./pkg/run` exit 0；`side_question_test.go` 加 `TestSubagentSideQuestion*` **五条**：
①typed 前缀忠实（system 被替换为 type prompt 含特征串、tools 不含 `subagent_*` 管理工具、QuerySource==record.QuerySource 非 side_question）；
②fork 冻结系统分支（head==frozen）；③无 pin 继承父 selection；④不写 transcript/不执行工具/WithoutUsageAccumulator 在 ctx/CutOff 透传；
⑤record 不存在→err、pin 行被撤→err。`go test -tags fts5 ./pkg/run -run '^TestSubagentSideQuestion' -count=1` 5 PASS。

### Step 2: `SteerLiveSubagentSeq`＋子代理触发＋生命周期守卫

`pkg/run/subagent.go`：`SteerLiveSubagentSeq(r, conv, agentKey, in) (SubagentDelivery, int, error)`——
与 `SteerLiveSubagent` 同 lookup，`steerRunningSubagent` 改用 `ch.queue.SteerSeq(in)` 返回 seq（Steered 时有效；
Queued/err 时 seq=0）。`SteerLiveSubagent` 保留给旧调用方。

`pkg/process/peer_inbound.go` `deliverToSubagent`：`_, err := run.SteerLiveSubagent(...)` 改
`delivery, seq, err := run.SteerLiveSubagentSeq(...)`；`err==nil && delivery==run.SubagentDeliverySteered` 时调
`in.maybeSideReplySubagent(ctx, a, target, runner, envelope, seq)`（Queued 不触发）。return "" 不变。
注：Steered 同步返回（runtime 已附着），无 543 异步 Wake 竞态。

`pkg/process/peer_side_reply.go`：
- `maybeSideReplySubagent(ctx, a, target, runner, envelope, seq)`：
  1. `a.Frame.Forebrain.Kind==FrameKindSideReply`→return。
  2. 在途 key=`target.SessionID+"/"+target.AgentKey`；`sideReplyInFlight[key]` 已 true→return；否则置 true。
  3. `go in.runSubagentSideReply(key, target, runner, a, envelope, seq)`。
- `runSubagentSideReply(...)`：
  - `defer` 清在途。
  - **ctx 系子代理 run**：`record,_,_ := run.MergedSubagentRecord(...)`（需导出包装，见下）取 `record.RunID`；
    `runCtx,ok:=Control.RunContext(record.RunID)`；`base:=runCtx`(ok)否则 `svc.ctx`；`ctx,cancel:=WithTimeout(base,peerSideReplyTimeout)`；`defer cancel()`。
  - `res,err:=run.AskSubagentSideQuestion(ctx,runner,target.SessionID,target.AgentKey,envelope)`；
    `err!=nil||Answer==""||ToolCalled||CutOff`→log return（**CutOff 视为失败**）。
  - **发送前守卫**：`!Control.SteerPending(record.RunID, seq)`→return（`Get(runID)` 失败＝run 已结束，或 steer 已消费——一并覆盖）。
  - 身份：`fromName=svc.name+"."+peerSlug(target.AgentKey)`（mu 下取 name）；`replyFromAgentID=target.SessionID+"/"+target.AgentKey`。
  - `in.sendSideReply(ctx, replyFromAgentID, fromName, target.SessionID, a, res.Answer)`（mode 用父会话 modeFor；门/链/pacer/Kind 复用 543）。
  - **注记进子代理**：`run.SteerLiveSubagent(runner,target.SessionID,target.AgentKey,peerInput(PeerPrompt{SessionID:target.SessionID, Text:fmt.Sprintf(peerSideReplyNote,peerDisplayName(envelope),res.Answer), Origin:state.MessageOriginPeerStatus}))`；
    `ErrSubagentNotRunning`→转交 dispatcher `in.deliverNote(ctx,target.SessionID,note)`；`ErrSubagentNotFound`/其他→`slog.Debug` 接受（回复已发，注记 best-effort）。
- **record 导出包装**：`mergedSubagentRecord` 未导出；新增导出 `run.MergedSubagentRecord(r, conv, agentKey) (agent.HistoryEntry, bool, error)`
  薄包装（或 `run.SubagentRunID(r, conv, agentKey) (string, bool)` 只取 RunID，更窄）。**取后者**：`SubagentRunID` 内部调 `mergedSubagentRecord` 返回 `record.RunID`。

**Verify**: `go build -tags fts5 ./pkg/run ./pkg/process` exit 0；Step 3 测试。

### Step 3: 测试（`pkg/process/peer_side_reply_test.go` 加 `TestPeerSideReplySubagent*`，复用 543 夹具＋fake asker seam）

**七条**（先红后绿）：
1. busy 子代理 Steered → steer 照旧＋触发：发信方收 `Kind==side-reply`、`FromAgent==会话/rosterKey`、`ToAgent==原 FromAgent` 帧；子代理队列收 origin peer-status 注记。
2. Queued（runtime 未附着）→ 不触发。
3. 防乒乓：`Kind==side-reply` 入站 → 不触发。
4. 在途守卫：同子代理第二条 → asker 调用次数==1。
5. asker 失败/空/ToolCalled/**CutOff** → 无回复无注记，steer 不受影响。
6. **消费先于旁路返回**：asker 阻塞期间子代理消费 steer → `SteerPending=false` → 丢弃不发。
7. **run 已结束**：asker 阻塞期间子代理 run 结束 → `SteerPending`（Get 失败）false / runCtx cancel → 丢弃；注记时 `ErrSubagentNotRunning` → 转交 dispatcher primary。

**Verify**: 上表"子代理旁路定点" → 7 `--- PASS`；`-race` 跑 1/4/6/7 无 race。

## Test plan

- 新测试：`side_question_test.go`（TestSubagentSideQuestion 五条）、`subagent_test.go`（SteerLiveSubagentSeq）、
  `peer_side_reply_test.go`（TestPeerSideReplySubagent 七条）。
- 样板：`side_question_test.go`、`subagent_test.go`、`peer_inbound_test.go`/`peer_side_reply_test.go`（543）。
- 回归：543 主代理用例、既有子代理 steer/continuation、/btw 全过。
- 验证：聚焦三包＋architecture 无新增 FAIL。真实模型双进程子代理即时回复手工验收留 owner。

## Done criteria

ALL must hold:
- [ ] `CGO_ENABLED=1 go build -tags fts5 ./...` exit 0
- [ ] `CGO_ENABLED=1 go vet -tags fts5 ./pkg/run ./pkg/process` exit 0
- [ ] `gofmt -l pkg/run pkg/process` 无输出
- [ ] `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run ./pkg/process ./pkg/turn -count=1` 全 pass
- [ ] 子代理旁路定点 7 PASS；前缀忠实定点 5 PASS
- [ ] `go test -tags fts5 ./pkg/architecture -count=1` 无新增 FAIL
- [ ] `grep -n "AskSubagentSideQuestion" pkg/run/side_question.go`、`grep -n "SteerLiveSubagentSeq" pkg/run/subagent.go` 命中
- [ ] 前缀忠实用例断言 QuerySource==record.QuerySource（非 side_question）且 system 被 type prompt 替换
- [ ] `git status --porcelain -- pkg/run pkg/process plans` 仅 in-scope 文件
- [ ] `plans/README.md` 状态行更新

## STOP conditions

1. Current state 摘录与现场不符。
2. 某步验证合理修复后仍两次失败。
3. 需改 out-of-scope 文件（subagentRecordContext/Pin/mergedSubagentRecord 本体、steer/转交行为、/btw 视图、渲染、surface hook）。
4. **前缀忠实无法达成**：保留 record.QuerySource 后 system/tools/memory 仍与 live 子代理不一致（某标记只在 dispatch prep 内可得）——报告证据，勿用近似前缀冒充忠实。
5. **生命周期接缝对子代理失效**：`Control.SteerPending(record.RunID,seq)`/`RunContext(record.RunID)` 取不到子代理 run
   （state.input ≠ ch.queue，或子代理 run 未按 record.RunID 注册）——报告，勿覆盖 surface hook 或加锁掩盖。
6. 与 live 子代理执行并发出现 transcript 写或锁竞争（`-race` 红）——报告。
7. typedToolFilter 未过滤工具（缺 WithSubagentRun/ToolPolicy）致子代理看到全套管理工具——报告（忠实性缺口）。

## Maintenance notes

- 评审重点：QuerySource 保留 `agent:*`（memory 变体忠实）；pin 行被撤响亮失败；WithoutUsageAccumulator 不膨胀 gauge；
  仅 Steered 触发＋发送前 SteerPending 守卫（覆盖 run 结束与消费）；Kind 防乒乓。
- 真实模型验收（owner）：A 派跑长 shell 的子代理，B `peer_send` 给该子代理 → B 立即收子代理上下文旁路回答；
  子代理主循环 shell 结束后读原文＋注记；若子代理先读原文，旁路应被丢弃。
- 延后：旁路专属 surface 卡片（复用普通 peer 消息卡）。

## Provenance

- 原稿由 qoqo/Qwen4-Max@xhigh 起草，经 qoqo/Kimi-K3.1-Pro 外部评审修订；头部自动戳记最新交付模型与评审轮次
  （原作者与修订者以此区分）。基线 dev `a6d67050`（543 落地后重钉）。**本计划已 REJECTED，见 545。**
- Round 1 内部冷读：SOUND（前缀忠实成立）＋S4/S5/S6 诚实披露折入。
- Round 2 外部评审（qoqo/Kimi-K3.1-Pro）：rework——F1 生命周期绑定（owner 裁决 A）、F2 测试配对（复用 543 peer_side_reply.go）、F3 CutOff、F4 定稿，全部折入。