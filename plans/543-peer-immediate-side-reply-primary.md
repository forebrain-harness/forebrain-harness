# Plan 543: 跨进程 peer 消息即时旁路回答——主代理会话与共享机制（双通道＋生命周期绑定）

> **REJECTED（2026-12-19，owner 裁决）**：本方案（并行 LLM 旁路回答＋生命周期绑定）经两轮外部评审 rework——
> 机械复杂、残余 TOCTOU 竞态、可能冗余回复、每 busy 消息一次 LLM 开销，属过度工程。owner 改选最 AI-native 的
> 工具说明引导方案，见 **545**（`plans/545-peer-background-nonblocking-guidance.md`）。本文保留作历史分析，勿执行。

- **Generated and delivered by**: qoqo/Kimi-K3.1-Pro@max
- **Review rounds**: 6
- **Last review conclusion**: Verdict: approve — 上轮唯一的索引残留已修复，当前计划集 **no material problems**。

> **Executor instructions**: 按步骤顺序执行，每步跑验证命令并确认预期结果后再进下一步。触发
> "STOP conditions" 时停下报告，不要即兴发挥。完成后更新 `plans/README.md` 本计划状态行——
> 除非评审方派发你并声明由其维护索引。
>
> **Drift check（先跑）**:
> `git diff --stat a6d67050 -- pkg/peer/frame.go pkg/peer/frame_test.go pkg/run/side_question.go pkg/run/side_question_test.go pkg/run/peer_tools.go pkg/run/peer_tools_test.go pkg/run/controller.go pkg/run/turn_input.go pkg/process/peer_inbound.go pkg/process/peer_side_reply.go pkg/process/peer_side_reply_test.go pkg/process/peer_outbound.go pkg/process/peers.go plans/CROSS_PROCESS_PEER_COORDINATION_DESIGN.md`
> 与 `git status --porcelain -- pkg/peer pkg/run pkg/process plans`。
> 若上述文件自本计划写成后有改动（已提交或未提交），把下面 "Current state" 摘录与现场逐条对照；
> 内容不符即 STOP 1。仅行号漂移不算不符。

## Status

- **Priority**: P1
- **Effort**: M
- **Risk**: MED（与 live turn 并行的只读 LLM 请求＋自动外发 peer 帧＋生命周期协调）
- **Depends on**: none（544 依赖本计划）
- **Category**: direction（owner 裁决：双通道＋子代理也覆盖；即时回答形态取 A＝LLM 旁路＋生命周期绑定）
- **Planned at**: commit `a6d67050`（dev），2026-12-19

## Why this matters

owner 报障：收信方 busy 时跨进程 peer 消息进 Message queue 排队，若收信方阻塞在子代理工具调用或长
shell 调用，消息要等该调用结束才被模型读到，收到时已过时。现状核实：steer 在下一个工具边界消费
（`InputQueue.Steer`，`pkg/run/turn_input.go:898`），plan 121 已能抢占"未启动"的调用，但**正在执行的
单个长调用照常跑完**，只有用户 Esc 能打断。`/btw` 引擎（`run.AskSideQuestion`，plans 540-542 已落地）
与 live turn **并行**、读已落盘历史、给在途工具调用补占位、走会话自己的模型链，不被长工具调用阻塞。

owner 裁决取**双通道**：steer 照旧（主代理下一边界读原文、可执行）；同时立即走 btw 引擎生成一条基于
收信方上下文的回答自动回给发信方，并给收信方主代理留"已代你即时回复"注记。btw 只读（不执行工具、不写
transcript、不开 run），只负责"即时回答"，"执行"仍由 steer 后的主代理承担。

**生命周期绑定（外部评审 F1，owner 裁决 A，承重）**：无绑定的旁路会误发或迟发，反重造"过时消息"——
①`deliverPrimaryOutcome`（`peer_inbound.go:775-806`）在 `Control.Steer` 失败（run 正收尾）时**回退 Wake**
却仍返回 `peerDelivered,""`，故"投递前 busy 快照"不足以判定真插话；②旁路请求最长 660s，期间主代理可能
已读原文并实质回答，迟到的旁路回答仍发出即过时。因此：**仅在真实 Steered 时启动**（传播投递结果，
区分 Steered/Woke）；**旁路 ctx 系于该 run**（run 结束即取消请求）；**发送前守卫**"同 run 代次＋原 steer
仍未被主代理消费"，已消费/已结束则丢弃不发。本计划覆盖主代理会话与全部共享机制；子代理在 544。

## Current state

基线 `a6d67050`（dev），工作区干净（仅 plans/）。

- `pkg/process/peer_inbound.go` — 入站管线。
  - `handleUserFrame`(:276)：admission → `route`(:386) → `holdCause`(:496) → `deliverTo`(:666)。成功投递不发回执。
  - `deliverTo`(:666)：`AgentKey!=""`→`deliverToSubagent`(:677)；否则 `deliverToPrimary`(:712)→`deliverPrimary`(:738)→`deliverPrimaryOutcome`(:771)。
  - `deliverPrimaryOutcome`(:771) 摘录（**F1 承重**）：
    ```go
    if runID, phase, ok := in.svc.env.Control.Find(sessionID); ok {
        switch phase {
        case run.Running, run.Waiting:
            if in.svc.env.Control.Steer(runID, peerInput(prompt)) {
                in.noteHandedFor(sessionID, prompt.Origin)
                return peerDelivered, ""        // ← 真插话
            }
        }
        ...                                  // Steer 失败/run 结束 → 落到下面 Wake
    }
    ...
    if err := in.surface.Wake(ctx, prompt); err != nil { ... }
    in.noteHandedFor(sessionID, prompt.Origin)
    return peerDelivered, ""                  // ← Wake 也返回 peerDelivered（无法区分）
    ```
    `peerDeliveryOutcome`(:747) 现有 `peerDelivered/peerBusyFinishing/peerBusyElsewhere/peerUnavailable`。
  - `release`(:1333)：held 放行后 `deliverTo`，成功发 `StatusDelivered`。
  - `deliverNote`(:727)：本进程注记经 `deliverPrimary`（origin `peer-status`）交给会话。
  - `sendReceipt`(:852)：回复门 `peer.DecodeAddress(a.Frame.From)`→`peer.ReplyTargetAllowed(target, a.Local, peer.SelfIdentity(), a.PeerFeatures)`；`peer.Send(...NoFollowSymlink,ExpectPID,Timeout)`（不带 KeyDir）。
  - `peerInbox`(:207)：`mu sync.Mutex`、`held`、`handed` 等；`newPeerInbox`(:233) 用 `peer.NewAdmission(peer.DefaultLimits)`。
- `pkg/run/controller.go` — `Controller.Steer(runID, in) bool`(:751)（`state.input.Steer`）；
  `Find(sessionID)(runID,phase,ok)`(:585)；`Queue(runID)(*InputQueue,string,bool)`(:357)；
  `RunState`(:120 附近) 字段 `ID/SessionID` 导出，`ctx context.Context`/`phase`/`input *InputQueue` **未导出**。
- `pkg/run/turn_input.go` — `InputQueue.Steer(in) bool`(:898)→`steer(in,true)`（`q.seq++` 分配序号，
  `q.steers=append`）；`QueuePreview`(:707) 仅 `Steers/Rejected/FollowUp []string`（**文本，无 MsgID/Seq 身份**）；
  `TurnInputEntry.Seq`(:27)。`steerMessage`（`orchestration_llm.go:260-266`）origin!=""→`IsMeta`。
- `pkg/run/side_question.go` — `AskSideQuestion`(:78)：`r.mu.load.RLock` 快照 `main/transcript/summaryLLM`，
  `chain.Execute` 在锁外；ctx 设 `WithAgentSessionID`/`conversationModelSelection`/`WithQuerySource(SideQuestionSource)`/
  `WithMutedForegroundStream`/`WithoutOutputLimitContinuation`；`sideQuestionPrefix`(:130) 读 head+history+占位。
  `sideQuestionMessages`(:222) 末行硬编码 `SideQuestionPrompt`。返回 `SideQuestionResult{Answer,ToolCalled,CutOff}`(:119-123)，
  `CutOff: llm.OutputLimitReached(res.StopReason)`。`SideQuestionSource="side_question"`(:20)。
- `pkg/run/runner.go:955-1045` — `summaryChain`(=`r.summaryLLM`) 含全部 prompt-shaping wrapper；并发安全
  （`r.mu.load` 只快照指针；零 transcript 写；主代理 /btw 已验证与 live turn 并发）。
- `pkg/peer/frame.go` — `FrameExtension{V,From,To}`(:55)；`UserFrameOptions{From,Content,Priority,FromAgent,ToAgent}`(:259)；
  `NewUserFrame`(:269) `if FromAgent!=""||ToAgent!="" { Forebrain=&FrameExtension{V:1,From,To} }`；
  `DecodeFrame`(:99) `json.Unmarshal` 忽略未知字段（旧 FB 读新帧）。CC 忽略整个 forebrain 块。
- `pkg/peer/client.go:95` `Send`：`KeyDir!=""`→`FindToken` 鉴权；空 KeyDir 未鉴权。`peer.Send` 源门按 pid 记录匹配 `frame.From`。
- `pkg/peer/hop.go` — `HopToken`(:31)；`CheckChain`(:54) 数 `selfHops`，**仅 `selfHops>=MaxSelfHops` 才 `ReasonHopLoop`**；
  `DefaultLimits.MaxSelfHops=10`（`guard.go:45`）。**已核实：继承来信链 `[A,B]` 回 A 时 `selfHops=1<10` 不丢**。
  故全新 chain 是清洁性选择（不累积自 hop），**防乒乓唯一承重件是 `Kind` 标记**（无它全新链因 selfHops 恒 0 无限乒乓）。
- `pkg/process/peer_outbound.go` — `env.outbound() *peerOutbound`(:118)；`peerOutbound{pacer *peer.Pacer, tracker *peerTracker}`；
  `pacer.Reserve(socket, time.Now())(ok,undo)`(:378)；`tracker.remember(msgID,sessionID,name,socket)`(:619)；
  `view.dir=svc.layout.Dir`(:168)；`peerOutboundView.sender`(:465)/`selfID`(:451)（子代理名 `name+"."+peerSlug(key)`、id `sid+"/"+key`）。
- `pkg/process/peers.go` — `peerService`(:216)：`ctx/cancel`、`hopKey`(:226)、`mu` 下 `addr/name/layout`；
  `modeFor(ctx,sid)`(:1496)、`peerSlug`(:1609)；`peers.go:362` 用 `env.outbound().tracker.receipt` 接 `onReceipt`。
- `pkg/run/peer_tools.go:36` `peerSendDescription`（原文见 Step 6）；等值 golden `pkg/run/peer_tools_test.go:543`；
  `:799` `TestPeerToolDescriptionsNameNoVendor` 是厂商名守卫（新句无品牌名→无需改）。
- **架构守卫（F2 承重）**：`pkg/architecture/cache_test.go:1563` `TestTestFilesCorrespondToProductionFiles`——
  `X_test.go` 必须有同名 `X.go` 配对，否则 FAIL（已复现 `peer_side_reply_test.go has no peer_side_reply.go beside it`）。
- 测试基建：`pkg/process/peer_inbound_test.go`（`peerTestView` 记录 publish/wake、`peerTestDirsFor` 四目录 override＋真 socket）；
  `pkg/run/side_question_test.go`；`pkg/run/controller_test.go`/`turn_input_test.go`；`pkg/peer/frame_test.go`。

### 约定

- 到达模型的文本 provider-neutral 英文、**逐字固定**（不抄第三方原文，plans 540-542 既定）；本计划所有模型可见文本配 golden。
- 跨进程协同固定开启、无开关（owner 2026-10-31）；本特性 always-on。
- owner 裁决 8 否决"同一对来回上限/每小时唤醒上限"——**不得加次数帽**；防乒乓只用 `Kind` 语义标记。
- 错误处理/命名跟随同文件风格（`peerRefused*` 常量、失败 `slog.Debug` 不阻断管线）。

## Commands you will need

| Purpose | Command | Expected |
|---|---|---|
| Env | `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"` | — |
| Build | `CGO_ENABLED=1 go build -tags fts5 ./...` | exit 0 |
| Vet | `CGO_ENABLED=1 go vet -tags fts5 ./pkg/peer ./pkg/run ./pkg/process` | exit 0 |
| Fmt | `gofmt -l pkg/peer pkg/run pkg/process` | 无输出 |
| 聚焦测试 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/peer ./pkg/run ./pkg/process ./pkg/turn -count=1` | all pass |
| 旁路定点 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process -run '^TestPeerSideReply' -count=1 -v` | 11 `--- PASS`（Step 5 十一条） |
| 架构守卫 | `CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -run '^TestTestFilesCorrespondToProductionFiles$' -count=1` | PASS（配对满足） |
| 架构全量 | `CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1` | 无**新增** FAIL（基线有既有 FAIL） |

**Fresh worktree 接线（零上下文执行器必读）**：`third_party/pdfium`、`third_party/libtokenizers`、`pkg/gateway/dist`
均 gitignored，新 worktree 不存在。先把主检出这些接进 worktree（`third_party/*` symlink 主树同名目录；
`pkg/gateway/dist` 拷主检出），否则 `pkg/pdf` cgo 与 architecture `TestWebBuildLoadsNoExternalAsset`（`web_assets_test.go:16`）FAIL。
architecture 先采集基线 FAIL 名单再判"无新增"。本仓 fresh worktree 惯例（plans 540-542 同）。

## Scope

**In scope**（仅可改）:
- `pkg/peer/frame.go`、`pkg/peer/frame_test.go`（`Kind` 标记）
- `pkg/run/side_question.go`、`pkg/run/side_question_test.go`（`sideQuestionMessages(prompt)`、`AskPeerSideReply`、`PeerSideReplyPrompt`）
- `pkg/run/controller.go`、`pkg/run/turn_input.go`（`SteerSeq`/`SteerPending`/`RunContext` 接缝；测试并入既有 `controller_test.go`/`turn_input_test.go`）
- `pkg/run/peer_tools.go`、`pkg/run/peer_tools_test.go`（描述＋golden）
- `pkg/process/peer_inbound.go`（`peerSteered` outcome＋投递结果传播＋触发挂钩）
- `pkg/process/peer_side_reply.go`（**新建**：旁路触发/在途守卫/生命周期守卫/回复发送/注记/常量）
- `pkg/process/peer_side_reply_test.go`（**新建**，与 `peer_side_reply.go` 配对）
- `plans/CROSS_PROCESS_PEER_COORDINATION_DESIGN.md`（追加裁决节）
- `plans/README.md`（状态行）

**Out of scope**（勿动）:
- `pkg/turn` board / `/btw` 面板 / gateway REST —— 旁路绕过 board。
- steer/wake/hold/admission/回执 的**行为**语义（"steer 照旧"；新增 outcome/接缝只是上报，不改投递行为）。
- 子代理目标旁路（544）；信封线格式（`envelope.go`）；TUI/web/VS Code 渲染；`Priority now/next`。
- surface 的 queue-preview hook（不覆盖、不改 `SetChangeHook`；生命周期守卫用发送前查询，不挂 hook）。

## Git workflow

- 隔离 worktree `.worktrees/exec-543-peer-side-reply`（从 HEAD 建分支同名）；不 push、不合并进用户分支；
  APPROVE 后由评审方 ff-only 合并回 dev、删 worktree/分支。
- 每逻辑单元一提交；conventional commits（如 `feat(peer): immediate side reply for busy primary conversations`）。
- 无关未提交改动不碰、不回滚、不格式化。

## Steps

### Step 1: 帧扩展 `Kind` 标记

`pkg/peer/frame.go`：`FrameExtension` 加 `Kind string \`json:"kind,omitempty"\``；`UserFrameOptions` 加 `Kind string`；
`NewUserFrame` 建块条件改 `FromAgent!=""||ToAgent!=""||Kind!=""`，块带 `Kind:o.Kind`。
常量 `FrameKindSideReply = "side-reply"`（注释：自动旁路回复标记；收到带此标记的帧不再触发自动回复，防乒乓；CC 忽略扩展块）。

**Verify**: `go build -tags fts5 ./pkg/peer` exit 0；`frame_test.go` 加 round-trip（`NewUserFrame{Kind:FrameKindSideReply}`
Encode/Decode 后 `Forebrain.Kind=="side-reply"`；旧帧无 kind→`Kind==""`）→ `go test -tags fts5 ./pkg/peer -run TestFrame -count=1` pass。

### Step 2: pkg/run 生命周期接缝（F1）

`pkg/run/turn_input.go`：`InputQueue.SteerSeq(in Input) (int, bool)`——与 `Steer` 同体（`steer` 内部已分配 `q.seq`），
返回该序号；未插话返回 `(0,false)`。`InputQueue.PendingSteerSeq(seq int) bool`——`q.mu` 下查 `q.steers` 是否含该 `Seq`。
`pkg/run/controller.go`：
- `Controller.SteerSeq(runID string, in Input) (int, bool)`——`Get`＋`state.mu` 下，Finishing/Finished 返回 `(0,false)`，
  否则 `state.input.SteerSeq(in)`（与 `Steer`(:751) 同闸）。
- `Controller.SteerPending(runID string, seq int) bool`——`Get` 后 `state.input.PendingSteerSeq(seq)`。
- `Controller.RunContext(runID string) (context.Context, bool)`——`Get`＋`state.mu` 下返回 `state.ctx`（run 结束 cancel 它）。

**Verify**: `go build -tags fts5 ./pkg/run` exit 0；`controller_test.go`/`turn_input_test.go` 加用例：SteerSeq 返回递增序号、
消费后（`Next`）PendingSteerSeq=false、RunContext 在 run cancel 后 `Err()!=nil`。`go test -tags fts5 ./pkg/run -run 'TestSteerSeq|TestSteerPending|TestRunContext' -count=1` pass。

### Step 3: `run.AskPeerSideReply`（复用引擎、换指令、无 board）

`pkg/run/side_question.go`：
- `sideQuestionMessages` 加 `prompt string` 参数，末行 `llm.UserMessage(llm.Text(prompt+"\n\n"+question))`；
  `AskSideQuestion` 调用处(:110)传 `SideQuestionPrompt`（行为不变）。
- **逐字固定**常量（golden 钉死，执行器不得润色）：
  ```go
  const PeerSideReplyPrompt = "A peer agent sent the message below while this conversation is busy with a long-running step. Answer it immediately from the conversation's context. You cannot run tools or take actions in this reply; the conversation's main agent will read the original message at its next step boundary and act on it then. For a request to act, acknowledge it and say it will be handled when the current step completes. Answer in the sender's language."
  ```
- `func AskPeerSideReply(ctx context.Context, r *Runner, sessionID, message string) (SideQuestionResult, error)`：
  把 `AskSideQuestion` 主体抽成共享 helper `askSide(ctx, r, sessionID, question, prior, prompt)`；
  `AskPeerSideReply` 调 `askSide(..., nil, PeerSideReplyPrompt)`。主代理 source 仍 `SideQuestionSource`（与 /btw 一致；
  子代理 source 忠实性在 544）。返回含 `CutOff`。

**Verify**: `side_question_test.go` 加 golden：`PeerSideReplyPrompt` 逐字相等；`AskPeerSideReply` 请求末条 user 文本
以该常量开头＋含 message；不写 transcript；`ToolCalled`/`CutOff` 透传。`go test -tags fts5 ./pkg/run -run TestSideQuestion -count=1` pass（既有 /btw 不回归）。

### Step 4: 投递结果传播＋旁路机制（`peer_side_reply.go`）

`pkg/process/peer_inbound.go`：
- `peerDeliveryOutcome` 加 `peerSteered`（真插话）；`deliverPrimaryOutcome` 的 Steer 成功分支改返回 `peerSteered`
  （Wake 分支仍 `peerDelivered`）。新增 `deliverToOutcome(ctx,a,target,envelope,msgID,fromName) (peerDeliveryOutcome, string)`
  与 `deliverPrimaryOutcome` 同路由但回报 outcome；`deliverTo`(string) 保留给转交等旧调用方。
  **Steer 成功分支用 `Control.SteerSeq` 捕获 `(runID, seq)`**，经 outcome 附带回报（定义 `peerDeliveryResult{outcome peerDeliveryOutcome, refusal string, runID string, seq int}`，
  `deliverToOutcome` 返回它；steered 时填 runID/seq）。
- `handleUserFrame`/`release`：primary 目标改走 `deliverToOutcome`；`refusal==""` 且 `outcome==peerSteered` 时调
  `in.maybeSideReply(ctx, a, target, envelope, res.runID, res.seq)`。（子代理目标仍走 `deliverTo`，544 接管。）

`pkg/process/peer_side_reply.go`（新建，与 test 配对）：
- 常量：`peerSideReplyTimeout = 660 * time.Second`（注释同 /btw board 上限）；
  `peerSideReplyNotice`（回复正文前置中性一行，逐字）：
  `"Immediate side reply sent while this agent is busy; its main agent will read your original message and act on it at its next step boundary."`；
  `peerSideReplyNote`（给收信方主代理 meta 注记模板，逐字，两占位＝发信方名/回答）：
  `"While busy, you immediately side-replied to %s: %q. The original message is queued for your next step boundary; act on it then. No need to reply again unless you have more to add."`。
- `peerInbox` 加字段 `sideReplyInFlight map[string]bool`（`mu` 守护；`newPeerInbox` 初始化）；
  加可测 seam 字段 `sideReplyAsk func(ctx context.Context, sid, envelope string) (run.SideQuestionResult, error)`
  （默认实现＝`RunnerForTurn`＋`run.AskPeerSideReply`；测试替换之——**确定 seam，非条件式**）。
- `maybeSideReply(ctx, a, target, envelope, runID, seq)`：
  1. `a.Frame.Forebrain.Kind==FrameKindSideReply` → return（防乒乓）。
  2. `target.AgentKey!=""` → return（544）。
  3. `in.mu` 下 `sideReplyInFlight[sid]` 已 true → return；否则置 true。
  4. `go in.runSideReply(sid, runID, seq, a, envelope)`。
- `runSideReply(sid, runID, seq, a, envelope)`：
  - `defer` 清 `sideReplyInFlight[sid]`。
  - **ctx 系 run**：`runCtx, ok := in.svc.env.Control.RunContext(runID)`；`base := runCtx`（ok 时）否则 `in.svc.ctx`；
    `ctx, cancel := context.WithTimeout(base, peerSideReplyTimeout)`；`defer cancel()`。（run 结束→runCtx cancel→请求取消。）
  - `res, err := in.sideReplyAsk(ctx, sid, envelope)`；`err!=nil || res.Answer=="" || res.ToolCalled || res.CutOff`
    → `slog.Debug` return（**CutOff 视为失败**，F3；steer 不受影响）。
  - **发送前新鲜度守卫（F1）**：`rid, phase, ok := Control.Find(sid)`；`!ok || rid!=runID || phase∉{Running,Waiting}`
    → return（run 已结束/换代）；`!Control.SteerPending(runID, seq)` → return（原 steer 已被主代理消费）。
  - `in.sendSideReply(ctx, sid /*replyFromAgentID*/, svc.name /*fromName，mu 下快照*/, sid /*modeSessionID*/, a, res.Answer)`。
- `sendSideReply(ctx, replyFromAgentID, fromName, modeSessionID string, a peerArrival, answer string)`（身份参数化，544 复用）：
  - 快照 `in.svc.mu` 下 `addr/hopKey/layout.Dir`；`mode := modeFor(ctx, modeSessionID)`；`fromName` 主代理＝`svc.name`。
  - 回复门（同 sendReceipt）：`DecodeAddress(a.Frame.From)`→`ReplyTargetAllowed(...)`，不通过→return。
  - 信封 `peer.Build(Envelope{From:addr, FromName:fromName, FromMode:mode, HopChain:[]string{HopToken(hopKey,addr)}, Body:peerSideReplyNotice+"\n\n"+answer})`（全新 chain，清洁性）。
  - 帧 `NewUserFrame{From:addr, Content:envelope, FromAgent:replyFromAgentID, ToAgent:a.Frame.FromAgent, Kind:FrameKindSideReply}`。
  - **外发限速**：`port:=env.outbound()`；`port!=nil` 时 `ok,undo:=port.pacer.Reserve(target,time.Now())`；`!ok`→return；
    `peer.Send(ctx,target,frame,SendOptions{NoFollowSymlink:true,KeyDir:dir,ExpectPID:a.PeerPID,Timeout:peerReceiptTimeout})`；
    err→`undo()`＋return（不发注记）。
  - 成功：`port.tracker.remember(frame.MsgID, modeSessionID, peerDisplayName(envelope), target)`；
    注记：主代理 `in.deliverNote(ctx, modeSessionID, fmt.Sprintf(peerSideReplyNote, peerDisplayName(envelope), answer))`
    （子代理注记路径在 544 参数化）。

**Verify**: `go build -tags fts5 ./pkg/process` exit 0；Step 5 测试钉行为。

### Step 5: 测试（`pkg/process/peer_side_reply_test.go`，复用 `peerTestView`/`peerTestDirsFor`，替换 `sideReplyAsk`）

模型 after `peer_inbound_test.go`。**十一条**（每条先红后绿）：
1. busy 主代理 Steered → steer 照旧＋触发旁路：发信方收到 user 帧 `Kind=="side-reply"`、`ToAgent==原 FromAgent`、
   `from-mode` 收信方模式、hop-chain 仅收信方 token；收信会话收 origin peer-status 注记。
2. 防乒乓：`Kind=="side-reply"` 入站 → 正常 steer，不触发（asker 未调）。
3. **busy→Wake 回退（F1）**：`Control.Steer` 返回 false（run Finishing）→ 走 Wake → outcome≠peerSteered → **不触发**。
4. **消费先于旁路返回（F1）**：fake asker 阻塞期间主代理消费 steer（`Next` 取走）→ `SteerPending=false` → 旁路返回后**丢弃不发**。
5. **run 已结束（F1）**：asker 阻塞期间 run 结束（`Find` 不命中/runCtx cancel）→ 丢弃不发（请求被取消或发送前守卫拒）。
6. 在途守卫：同会话第二条在第一条在途时到达 → asker 调用次数==1。
7. asker 失败/空答案/ToolCalled/**CutOff** → 无回复帧无注记，steer 不受影响（CutOff 单列断言）。
8. held（模式不匹配）挂起期间不触发；`release` 放行到 busy run（Steered）→ 触发。
9. 回复门 `ReplyTargetAllowed` 拒绝 → 不发帧。
10. 子代理目标（`AgentKey!=""`）→ 本计划不触发。
11. 外发限速：pacer Reserve 失败 → 不发帧 steer 不受影响；Send 失败 → undo 退还。

**Verify**: 上表"旁路定点"命令 → 11 `--- PASS`；`-race` 跑 1/4/5/6 无 race。

### Step 6: `peer_send` 描述＋golden

`pkg/run/peer_tools.go:36` 在 "A running agent receives it at its next tool boundary." 后补（**best-effort 措辞，F4**）：
`"A busy agent may first send an immediate side reply from its current context, then reads your message at that boundary."`
（其余原文不动）。同步 `peer_tools_test.go:543` 等值 golden（`:799` 厂商名守卫无需改）。

**Verify**: `go test -tags fts5 ./pkg/run -run TestPeer -count=1` pass。

### Step 7: 设计文档追加裁决

`plans/CROSS_PROCESS_PEER_COORDINATION_DESIGN.md` 末尾加 "## 追加裁决（owner 2026-12-19）：busy 收信方即时旁路回答"：
双通道（steer 照旧＋立即旁路回答）、旁路只读不执行、**生命周期绑定**（仅 Steered 触发、ctx 系 run、发送前同 run 代次＋steer 未消费守卫）、
`Kind=side-reply` 防乒乓（不加次数帽，遵裁决 8）、全新 hop-chain 是清洁性选择（继承链单次自 hop 不被丢，`MaxSelfHops=10`）、
CutOff 视为失败、always-on、子代理在 544。§5.2 投递表加注记指向本节。

**Verify**: `grep -c "即时旁路回答" plans/CROSS_PROCESS_PEER_COORDINATION_DESIGN.md` ≥1。

## Test plan

- 新测试：`frame_test.go`（Kind）、`side_question_test.go`（AskPeerSideReply＋prompt golden）、`controller_test.go`/`turn_input_test.go`
  （SteerSeq/SteerPending/RunContext）、`peer_side_reply_test.go`（Step 5 十一条）、`peer_tools_test.go`（golden）。
- 样板：`peer_inbound_test.go`、`side_question_test.go`、`controller_test.go`。
- 回归：/btw（`pkg/turn`、`pkg/run`）、peer 入站/外发（`pkg/process`）全过。
- 验证：聚焦四包＋architecture 配对守卫 PASS＋全量无新增 FAIL。真实模型双进程即时回复手工验收留 owner。

## Done criteria

ALL must hold:
- [ ] `CGO_ENABLED=1 go build -tags fts5 ./...` exit 0
- [ ] `CGO_ENABLED=1 go vet -tags fts5 ./pkg/peer ./pkg/run ./pkg/process` exit 0
- [ ] `gofmt -l pkg/peer pkg/run pkg/process` 无输出
- [ ] `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/peer ./pkg/run ./pkg/process ./pkg/turn -count=1` 全 pass
- [ ] 旁路定点命令 11 `--- PASS`；`go test -tags fts5 ./pkg/architecture -run '^TestTestFilesCorrespondToProductionFiles$' -count=1` PASS
- [ ] `go test -tags fts5 ./pkg/architecture -count=1` 无新增 FAIL
- [ ] `grep -n "FrameKindSideReply" pkg/peer/frame.go`、`grep -n "AskPeerSideReply" pkg/run/side_question.go`、`grep -n "peerSteered" pkg/process/peer_inbound.go` 命中
- [ ] `pkg/process/peer_side_reply.go` 与 `peer_side_reply_test.go` 并存（配对）
- [ ] `git status --porcelain -- pkg/peer pkg/run pkg/process plans` 仅 in-scope 文件
- [ ] `plans/README.md` 状态行更新

## STOP conditions

1. Current state 摘录与现场不符。
2. 某步验证合理修复后仍两次失败。
3. 需改 out-of-scope 文件（board、`envelope.go`、steer/hold **行为**、surface queue hook、渲染）。
4. `env.outbound()`（`peer_outbound.go:118`）返回 nil 或结构不符——报告，勿新建第二套台账。
5. 防乒乓失效（`Kind` 帧仍触发，或两进程互回停不下）——报告（Kind 是唯一承重防环件，不得改次数帽）。
   注：「继承链也能过 admission（selfHops=1<10）」是已核实事实，非停机条件。
6. 生命周期守卫无法用导出接缝实现（`RunContext`/`SteerPending` 取不到 run ctx/queue）——报告，勿覆盖 surface hook 或加锁掩盖。
7. 旁路与 live turn 并发出现 transcript 写或锁竞争（`-race` 红）——报告。

## Maintenance notes

- 544 复用 `peer_side_reply.go` 的 `maybeSideReply`/`sendSideReply`/在途守卫/`Kind`/常量与 Step 2 接缝，
  触发扩到 `deliverToSubagent`（Steered）、回复 `FromAgent` 改子代理 id、注记经 `SteerLiveSubagent`。
- 评审重点：仅 Steered 触发（busy→Wake 不触发）；发送前同 run 代次＋steer 未消费守卫；ctx 系 run；
  CutOff 视为失败；Kind 防乒乓不得改次数帽；全新 chain 是清洁性（非防丢）；旁路只读；steer/hold/admission 行为零改动。
- 真实模型验收（owner）：两 TUI 同树，A 跑长 shell（`sleep 60`），B `peer_send` 给 A → B 立即收旁路回答（不等 60s）；
  A 主代理 shell 结束后读原文＋注记；若 A 在旁路返回前已读原文，旁路应被丢弃（不重复回答）。
- 延后：子代理旁路（544）；旁路专属 surface 卡片（复用普通 peer 消息卡）。

## Provenance

- 原稿由 qoqo/Qwen4-Max@xhigh 起草，经 qoqo/Kimi-K3.1-Pro 外部评审修订；头部自动戳记最新交付模型与评审轮次
  （原作者与修订者以此区分）。基线 dev `a6d67050`。**本计划已 REJECTED，见 545。**
- Round 1 内部冷读（plan 子代理）：M1 hop-chain 理由证伪（`MaxSelfHops=10`）＋S1-S8 折入。
- Round 2 外部评审（qoqo/Kimi-K3.1-Pro）：rework——F1 生命周期绑定（owner 裁决 A）、F2 测试配对、F3 CutOff、F4 定稿，全部折入。