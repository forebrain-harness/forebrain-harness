# Plan 482: 两个工具循环都没有上界——一个一直要工具的模型能让回合永远不结束，烧掉的是真钱

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan
> in `plans/README.md` — unless a reviewer dispatched you and told you
> maintain the index.
>
> **Drift check (run first)**: `git ls-files --error-unmatch pkg/run/orchestration_llm.go
> pkg/run/orchestration_llm_test.go pkg/agent/agent.go pkg/agent/errors.go
> pkg/agent/agent_test.go pkg/tool/orchestration.go pkg/tool/orchestration_test.go`
> 成功后，跑 `git diff --stat 10a49b81 -- <这七个文件>` 与
> `git status --porcelain -- <这七个文件>`。**期望：两条都无输出**（这七个文件自基线起没人动过）。
> 再确认内容锚（**行号漂移不算，内容不一致才算 STOP**）：
>
> ```bash
> grep -c 'res, err := w.inner.Execute(callCtx, session, tools)' pkg/run/orchestration_llm.go   # 期望 1
> grep -c 'transcript.beginAttempt()' pkg/run/orchestration_llm.go                              # 期望 1
> grep -c 'var ErrTurnStoppedByRejection = errors.New' pkg/run/orchestration_llm.go             # 期望 1
> grep -c 'func MaxToolConcurrencyFromEnv() int' pkg/tool/orchestration.go                      # 期望 1
> grep -c 'iterationResult, err := a.handleAgentIteration(iterCtx, session, iteration, stats)' pkg/agent/agent.go   # 期望 1
> grep -c 'ErrSessionSaveFailed = errors.New("session save failed")' pkg/agent/errors.go        # 期望 1
> grep -rn 'MaxIterations\|maxIterations\|iterationLimit\|ErrMaxIter' pkg/ | grep -v _test.go   # 期望：**空**
> ```
>
> 最后一条是本计划成立的前提：仓库里**目前没有任何**迭代上界。若它不再为空，
> 说明已经有人做过这件事，STOP 并汇报。

## Status

- **Priority**: P1（唯一一个「进程不崩、日志不报错、但账单一直涨」的失败模式。
  两个循环都是 `for {}` 无条件循环，退出完全依赖模型自己不再要工具）
- **Effort**: M（两处各加 5 行左右；真正的工作量在两个测试的构造上——
  需要一个「永远要工具」的假模型）
- **Risk**: MED（改动点在主回合循环的最热路径上。上界设得比任何真实回合都高，
  所以正常路径不可能被触发；风险在于**返回错误的时机**——见 Approach 里对
  steer 投递的讨论，那一段必须照做，不能简化）
- **Depends on**: 无。与 plan 476–481 全部不同文件（476/479 改 `pkg/run/subagent*.go`，
  478 改 `pkg/run/runner.go` 与 `pkg/tool/registry*.go`/`session_tools.go`；本计划改
  `pkg/run/orchestration_llm*.go`、`pkg/tool/orchestration*.go`、`pkg/agent/*`）。
  476 的 done 判据已收窄为「`pkg/run/subagent_report.go` 与 `pkg/tool/display_header.go` 零 diff」，
  与本计划的 `pkg/tool/orchestration*.go` 不相交。
  Part A（`pkg/run`）与 Part B（`pkg/agent`）互相独立，可分别提交。
- **Category**: correctness / 失控循环（run + agent）
- **Planned at**: commit `10a49b81`（dev），2026-12-10，源码零改动。下文行号均指该提交。

## Why this matters

仓库里有**两层**工具循环，两层都没有次数上界。

### 第一层：`pkg/run` 的编排循环

`pkg/run/orchestration_llm.go` 的 `(*toolOrchestrationLLM).Execute`（:277 起）
在 :625 开一个 `for {}`，到 :1233 才闭合。循环体的骨架是：

```go
	for {                                                              // :625
		ctx = w.state.ContextWithRuntimeSessionMode(ctx)               // :626
		partialCapture.Set(session)                                    // :631
		callCtx, abandonCall := context.WithCancelCause(ctx)           // :634
		…
		transcript.beginAttempt()                                      // :720
		res, err := w.inner.Execute(callCtx, session, tools)           // :721
		…
		session = append(session, *res.Message)                        // :1148
		transcript.flush(ctx, session, modelForTranscript(), latestUsage)   // :1153
		… 执行工具 …
		transcript.flush(ctx, session, modelForTranscript(), latestUsage)   // :1204
		… 取 steer …
	}                                                                  // :1233
```

唯一的自然出口是 :1125 的 `return endTurn(res, latestUsage)`——即模型这一轮
**没有再要工具**。其余出口都是异常路径：:892 / :1179 的 `ErrTurnStoppedByRejection`
（用户不带说明地拒绝）、:894 / :1186 的错误、:947 / :989 / :1211。

也就是说：**只要模型每轮都至少要求一个工具调用，这个循环就永远转下去。**
每转一圈就是一次真实的、计费的 provider 请求（:721），外加一批工具执行。
上下文会被中途压缩（`adoptPendingReplacement`，:369-377）——所以它甚至不会
因为上下文超长而自己死掉，压缩恰恰是让它能一直转下去的机制。

现实触发方式不是「模型坏了」这么戏剧化：

- 一个 `shell` 命令写成了轮询（`while ! test -f x; do sleep 1; done`）不返回，
  模型看到超时就再发一次；
- 一个工具每次都返回「还差一点，请再试一次」；
- 一个 skill 的提示让模型进入了自我循环（读文件 → 不满意 → 再读）。

这三种在长跑 gateway 上都出现过同类形态，而**现有的止损手段只有用户按 Esc**。
一个后台跑的 subagent（`pkg/run/subagent.go`）没有用户在看，它就一直转到进程被杀。

### 第二层：`pkg/agent` 的迭代循环

`pkg/agent/agent.go` 的 `(*Agent).Run`（:206 起）：

```go
	iteration := 0                                                     // :226
	defer func() { … Iterations: iteration … }()                        // :228-262
	for {                                                              // :264
		iteration++
		a.tracer.Trace(AgentIterationEvent{… Iteration: iteration …})
		iterCtx := WithIteration(ctx, iteration)
		iterationResult, err := a.handleAgentIteration(iterCtx, session, iteration, stats)
		if err != nil {
			return nil, err
		}
		session = iterationResult.session
		…
		// If finalMessage is nil, it means the agent executed tool calls and needs to call the LLM again.
		if iterationResult.lastMessage != nil {                        // :287
			return &Result{…}, nil
		}
	}                                                                  // :296
```

`handleAgentIteration`（:330-389）每次只做**一次** LLM 调用（:333），
`len(msg.Message.ToolCalls) == 0` 时才返回 `lastMessage`（:351-353）。
所以这一层的失控条件和第一层完全一样：模型每轮都要工具 ⇒ `lastMessage` 永远是
nil ⇒ 循环永不返回。`iteration` 这个计数器**已经在数了**，只是没人拿它和任何
上界比较——`RunSummary` 里它只是个事后统计数字。

这一层在 forebrain-harness 的主路径上被第一层包住了（`runner.go:1273` 用
`toolOrchestrationLLM` 当 `a.llm`，所以 `agent.Run` 通常一次迭代就结束）。
但 `pkg/agent` 是一个独立可用的包，任何直接给它一个裸 `llm.LLM` 的调用方
（测试、插件、未来的嵌入式用法）都会走到这条无界路径。两层都补，才是真的补上。

### 为什么这是 P1 而不是 P2

- **无上限的花费**：其他所有失控模式都撞在某个外部限制上（上下文长度、超时、
  磁盘）。这个不撞——中途压缩把上下文限制解掉了。
- **无声**：不 panic、不报错、不写 warn。`AgentIterationEvent` 一直在发，
  但那是 tracer 事件，没人在数第 900 次和第 9 次的区别。
- **唯一的止损是人**：Esc。而 subagent 和 cron 触发的回合没有人看着。

## Current state

### 仓库里现成的「环境变量可调上界」先例

`pkg/tool/orchestration.go`（文件首行注释：`// Tool-call orchestration helpers and the intermediate tool.`）：

```go
const defaultToolConcurrency = 10                                      // :19

func MaxToolConcurrencyFromEnv() int {                                 // :26
	raw := strings.TrimSpace(os.Getenv("FOREBRAIN_MAX_TOOL_USE_CONCURRENCY"))
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return defaultToolConcurrency
	}
	return n
}                                                                      // :33
```

它的调用方正是本计划要改的循环：`pkg/run/orchestration_llm.go:669`
`limit: tool.MaxToolConcurrencyFromEnv(),`。`pkg/run` 已经导入 `pkg/tool`，
所以把这个新的读取函数放在它旁边**不引入任何新的包依赖**，也不需要让
`pkg/run` 新增一个 `os.Getenv`（`pkg/run` 的非测试文件里目前只有一处
`os.Getenv`，在 `config.go:555`，读的还是 `opencode.APIKeyEnv`）。

对应的测试先例，`pkg/tool/orchestration_test.go:39-48`（`package tool`，内部包）：

```go
func TestMaxToolConcurrencyFromEnv(t *testing.T) {
	t.Setenv("FOREBRAIN_MAX_TOOL_USE_CONCURRENCY", "4")
	if got := MaxToolConcurrencyFromEnv(); got != 4 {
		t.Fatalf("concurrency=%d", got)
	}
	t.Setenv("FOREBRAIN_MAX_TOOL_USE_CONCURRENCY", "bad")
	if got := MaxToolConcurrencyFromEnv(); got != 10 {
		t.Fatalf("default concurrency=%d", got)
	}
}
```

### 循环内的模型调用点只有一处

```bash
grep -n 'w\.inner\.Execute' pkg/run/orchestration_llm.go
```

```
721:		res, err := w.inner.Execute(callCtx, session, tools)
1784:			return w.inner.Execute(ctx, next, nil)
1806:		return w.inner.Execute(ctx, next, nil)
3152:	return w.inner.Execute(ctx, messages, tools)
```

:1784 / :1806 在 `applyStopHooks`（:1743 起）里，:3152 在 `codegraphPromptLLM`
（:3148 起）里——都不在这个循环内。所以「一次循环迭代 == 一次模型调用」在
`Execute` 里是精确成立的，计数器不需要区分调用点。

### 循环体里的 `continue` 有五处

`:841`、`:938`、`:949`、`:1116`、`:1196`（`:1196` 是 :1193-1197 那个
「按 ToolCalls 顺序补结果」内层 for 的 continue，不是循环体的）。
前四处**全部**由用户行为驱动（steer 队列非空、steer 被撤回），不是模型驱动的。
模型驱动的回路是「模型要工具 → 工具跑完 → :1204 flush → :1224 取 steer → 回到循环头」。
这个事实决定了检查点该放在哪里，见下。

### steer 投递一旦 `CommitNow` 就不能回滚

`pkg/run/turn_input.go`：

```go
func (d *SteerDelivery) CommitNow() bool {                             // :287
	if d == nil || !d.sendNow {
		return false
	}
	return d.Commit()
}

func (d *SteerDelivery) Rollback() bool {                              // :303
	…
	if d.settled {
		return false                                                  // :311
	}
	…
}
```

`Commit()`（:257-275）把 `d.settled = true` 并 `r.notifyDelivered(entries)`。
所以循环体尾部 :1224-1232 那个块跑完之后（它调了 `delivery.CommitNow()`），
下一次进入循环头时，`inFlightSteers` 指向一个**已投递、不可回滚**的 delivery，
那些 steer 消息在 `session` 里但**没有 flush**（:1201-1203 的注释说得很清楚：
「a steer is provisional until the model answers it, so it is never part of a flush」）。

`Execute` 自己的错误路径对此有明确态度（:957-965）：

```go
			// If the provider produced no model output, this call did not establish
			// delivery. Returning the steers to the queue is what lets the turn
			// boundary resubmit them: the surface treats a delivered steer as
			// answered, so leaving them consumed here shows the user a sent
			// message that no model ever saw and stalls the conversation. Unwind
			// them out of the session too, …
```

**结论**：在循环头直接 `return nil, ErrModelCallLimit` 会踩进这个坑——
一条已投递的 steer 既没被回答，也没落库。所以本计划在返回前先 flush，
理由见 Approach。

### 回合结束的落库先例（拒绝路径）

`pkg/run/orchestration_llm.go:1169-1179`：

```go
		if stopped {
			// The user refused a call without words, answered where it asked: …
			// the turn ends without another model request — the surface finishes it like a cancel (129).
			for _, result := range results {
				session = append(session, toolResultMessage(result))
			}
			partialCapture.Set(session)
			transcript.flush(context.WithoutCancel(ctx), session, modelForTranscript(), latestUsage)
			return nil, ErrTurnStoppedByRejection
		}
```

这是「回合在不再发模型请求的前提下结束」的现成模板：`partialCapture.Set` +
`transcript.flush(context.WithoutCancel(ctx), …)` + `return nil, <sentinel>`。
本计划照抄这个形状，只把 `latestUsage` 换成 `nil`——因为 `latestUsage` 声明在
循环体内（`:1017 latestUsage := usageCopy(res)`），在循环头**不在作用域里**；
`nil` 是这个 flush 的既有写法（:544、:701、:831 都传 `nil`）。

### 哨兵错误的声明位置与文风

`pkg/run/orchestration_llm.go:1548-1552`：

```go
// ErrTurnStoppedByRejection is the resume outcome of a refusal without words:
// the refusal is recorded on the parked call and the turn ends there, waiting
// for the user to speak. Surfaces treat it as a user cancel — no error card,
// the run ends cancelled.
var ErrTurnStoppedByRejection = errors.New("the user refused a tool call and stopped the turn")
```

新的 `ErrModelCallLimit` 就声明在它下面，同样的三行注释形状。

### `pkg/agent` 的哨兵错误块

`pkg/agent/errors.go`（全 63 行）:22-31：

```go
var (
	// ErrUndefinedLLM is returned when creating an agent with a nil LLM client.
	ErrUndefinedLLM = errors.New("undefined LLM client")
	// ErrDescriptionRequired is returned when creating an agent with an empty description.
	ErrDescriptionRequired = errors.New("agent description is required")
	// ErrNameRequired is returned when creating an agent with an empty name.
	ErrNameRequired = errors.New("agent name is required")
	// ErrSessionSaveFailed is returned when the memory save after a successful run fails.
	ErrSessionSaveFailed = errors.New("session save failed")
)
```

新的 `ErrMaxIterations` 加在这个 `var (…)` 块的末尾（`ErrSessionSaveFailed` 之后），
同样的单行注释形状。

### `pkg/agent` 的非测试文件不读环境变量

```bash
grep -rn 'os.Getenv' pkg/agent/ --include='*.go' | grep -v _test.go
```

结果为空。所以 Part B 的上界是一个**普通常量**，不是 env 可调的——
在一个从不读 env 的包里为了一致性而引入第一个 `os.Getenv` 是反方向的改动。
需要调这个值的场景（测试）用不到它：测试直接跑满常量次数即可，见 Test plan。

### `pkg/agent/agent_test.go` 是外部测试包，且 stub 会重复最后一个响应

```go
package agent_test                                                     // :15

// stubLLM returns responses in the order they are given. Successive calls
// beyond the provided list repeat the last element.
type stubLLM struct { … }                                              // :30-49

func (s *stubLLM) Execute(_ context.Context, _ []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	…
	idx := s.callIdx
	if idx >= len(s.responses) {
		idx = len(s.responses) - 1                                     // :44-46
	}
	s.callIdx++
	return s.responses[idx], s.errs[idx]
}
```

**这个「重复最后一个」的行为就是天然的失控模型**：给一个只含 tool-call 的
stub，它会永远要工具。

现成可抄的夹具，`pkg/agent/agent_test.go:272-299`：

```go
func TestRun_ToolCall_ToolErrors_AgentContinues(t *testing.T) {
	// A tool that errors produces an error message in the conversation rather
	// than terminating the agent loop.
	errTool := mustTool(t, "fail_tool", func(_ context.Context, _ *struct{}) (string, error) {
		return "", errors.New("tool broke")
	})

	stub := &stubLLM{
		responses: []*llm.Result{
			toolCallResult("fail_tool", "call-1", "{}"),
			textResult("recovered"),
		},
		errs: []error{nil, nil},
	}

	a := mustNew(t, stub, "agent", "desc")
	if err := a.AddTool(errTool); err != nil {
		t.Fatalf("AddTool: %v", err)
	}

	result, err := a.Run(context.Background(), llm.Text("break it"))
	…
}
```

辅助函数：`mustNew(t, client, name, desc)` :101、`mustTool(t, name, fn)` :110、
`toolCallResult(toolName, callID, arguments)` :81、`textResult(content)` :70、
`makeStub(pairs ...any)` :52。

### `pkg/run/orchestration_llm_test.go` 是内部测试包

`pkg/run/orchestration_llm_test.go:1` 是 `package run`（内部），所以可以直接
`errors.Is(err, ErrModelCallLimit)`，也可以用 `t.Setenv` 改上界
（`t.Setenv` 在 `pkg/run` 的测试里已广泛使用，如 `capture_test.go:270/293/316/396`）。
imports（:3-30）已含 `context`、`errors`、`fmt`、`testing`、`llm`、`event`、
`toolpkg`，本计划的新测试**不需要新增任何 import**。

现成可抄的夹具，`pkg/run/orchestration_llm_test.go:2201-2231`：

```go
func TestOrchestrationReportsTheSettledRequestAndBillsEveryCall(t *testing.T) {
	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "echo", ReadOnly: true, ConcurrencySafe: true})
	echo, err := llm.NewTool("echo", "echoes its input", func(context.Context, *struct{}) (string, error) {
		return "ok", nil
	})
	if err != nil {
		t.Fatalf("echo tool: %v", err)
	}

	batch := llm.AssistantMessage(nil, llm.ToolCall{
		ID: "call-1", Type: llm.ToolTypeFunction,
		Function: llm.FunctionCall{Name: "echo", Arguments: `{}`},
	})
	…
	res, err := wrapToolOrchestrationLLM(inner, st).Execute(
		context.Background(), []llm.Message{llm.UserMessage(llm.Text("go"))}, []*llm.Tool{echo},
	)
	…
}
```

同文件 :2175-2190 的 `scriptedRoundLLM` **不能**直接用于失控测试——它把
`results` 消耗完之后返回 `text("done")`（:2183-2186），也就是会自己收尾。
需要一个新的、永远要工具的假模型（见 Test plan）。

## Approach

分两部分，互不依赖，可以分两次提交。**Part A 先做**：它是主路径，
也是唯一在 forebrain-harness 里真正会被走到的那一层。

### Part A：`pkg/run` 的模型调用上界

1. **在 `pkg/tool/orchestration.go` 加一个 env 可调的上界**，紧挨
   `MaxToolConcurrencyFromEnv`，逐字照抄它的形状：

   ```go
   const defaultMaxModelCallsPerTurn = 1000

   // MaxModelCallsPerTurnFromEnv bounds how many provider requests one
   // orchestration turn may make. A model that keeps asking for tools would
   // otherwise loop forever: mid-turn compaction lifts the context-length limit
   // that would eventually have stopped it, so the only remaining stop is a
   // human pressing Esc — and a subagent has nobody watching it.
   func MaxModelCallsPerTurnFromEnv() int {
   	raw := strings.TrimSpace(os.Getenv("FOREBRAIN_MAX_MODEL_CALLS_PER_TURN"))
   	n, err := strconv.Atoi(raw)
   	if err != nil || n <= 0 {
   		return defaultMaxModelCallsPerTurn
   	}
   	return n
   }
   ```

   `defaultMaxModelCallsPerTurn` 放在 `defaultToolConcurrency`（:19）下面一行。
   函数放在 `MaxToolConcurrencyFromEnv`（:33）之后、`PartitionToolCalls`（:35）之前。
   `os` / `strconv` / `strings` 都已在 import 里（`MaxToolConcurrencyFromEnv` 就用这三个）。

   **为什么是 1000**：仓库里最长的真实回合（一个跑完整 skill、几十次 shell +
   读写的 plan 执行）在几十次模型调用量级。1000 比它高一个数量级以上，
   所以正常路径永远不会撞到；同时它足够低，撞到时烧掉的钱和时间还是有限的。
   不要「保险起见」调成 10000——那等于没上界。

2. **在循环外声明计数器**，位置在 `pkg/run/orchestration_llm.go` 的 `endTurn`
   闭包结束（:624 的 `}`）之后、`for {`（:625）之前：

   ```go
   	// modelCalls counts the provider requests this turn has made. The loop
   	// below only ends on its own when the model stops asking for tools, and a
   	// mid-turn compaction lifts the context limit that would otherwise have
   	// stopped a runaway — so the bound is what stands between a model that
   	// keeps asking and an unbounded bill.
   	modelCalls := 0
   	modelCallLimit := tool.MaxModelCallsPerTurnFromEnv()
   ```

   在循环外读一次 env（而不是每次迭代读）：一个回合中途改上界没有意义，
   而且这跟 `limit: tool.MaxToolConcurrencyFromEnv()`（:669，在循环体内每次
   构造 executor 时读）不同——那个是并发度，改了立刻生效也无害。

3. **在循环头检查并计数**。`for {`（:625）之后、`ctx = w.state.ContextWithRuntimeSessionMode(ctx)`
   （:626）之前插入：

   ```go
   		if modelCalls >= modelCallLimit {
   			// The bound tripped at the top of an iteration, so the session may
   			// still be carrying steers the previous iteration's delivery block
   			// already committed (CommitNow makes Rollback a no-op, see
   			// turn_input.go): they were reported delivered, the model never
   			// answers them, and a flush is the only thing that keeps them from
   			// being a user message nobody can see. Same shape as the refusal
   			// path below, with nil usage because latestUsage is scoped to the
   			// loop body.
   			partialCapture.Set(session)
   			transcript.flush(context.WithoutCancel(ctx), session, modelForTranscript(), nil)
   			return nil, ErrModelCallLimit
   		}
   		modelCalls++
   ```

   **放在循环头而不是紧挨 :721 的调用点**，理由：`:634` 建了
   `callCtx, abandonCall := context.WithCancelCause(ctx)`，`:648` 注册了
   `rt.bindCallAbort(...)`，而 `abandonCall(nil)` 和 `rt.endCall()` 在 :726-729
   才执行。在 :720 之前 return 会把这两件事跳过——留下一个未取消的 context
   和一个没被 `endCall` 的 runtime。循环头是循环体里**唯一**还没有任何这类
   待清理状态的位置。

   **放在循环头而不是工具轮尾（:1204 之后）**，理由：工具轮尾只能覆盖模型驱动的
   那一条回路，`:841`/`:938`/`:949`/`:1116` 四个 `continue` 会绕过它。
   循环头覆盖所有路径，包括第一次迭代（`0 >= 1000` 为假，无副作用）。

4. **声明哨兵错误**，紧跟 `ErrTurnStoppedByRejection`（:1552）之后：

   ```go
   // ErrModelCallLimit is what a turn ends on when it has asked the model as
   // many times as MaxModelCallsPerTurnFromEnv allows and the model is still
   // asking for tools. Unlike a refusal this is not the mechanism working — it
   // is a runaway, so surfaces show it as an error and the run fails. Everything
   // the turn produced is already in the transcript: the loop flushes after each
   // block, and the bound flushes once more before it returns.
   var ErrModelCallLimit = errors.New("the turn stopped asking the model: it hit the per-turn model call limit")
   ```

   **不要**把它加进任何 `errors.Is(err, context.Canceled) || errors.Is(err, ErrTurnStoppedByRejection)`
   的分支（`supervisor.go:78`、`goal.go:265`、`chat_turn.go:1184`、
   `chat_session.go:3017`、`server.go:3068`）。那几处的语义是「用户主动停的，
   不算错误」，而撞上界是失控，**必须**被当成失败：运行状态 failed、
   出错误卡。这是本计划和 plan 129/155/159 语义的分界线，别混。

### Part B：`pkg/agent` 的迭代上界

5. **加常量**。`pkg/agent/agent.go` 的 import 块结束（:27 的 `)`）之后、
   `// Agent runs a chat loop using an llm.LLM and optional tools.`（:29）之前：

   ```go
   // maxIterations bounds one Run. handleAgentIteration makes exactly one LLM
   // call, and Run only stops on its own when that call comes back without tool
   // calls — so a model that keeps asking for tools loops forever without it.
   const maxIterations = 1000
   ```

   1000 与 Part A 同值。两层都在时，Part A 先触发（一次 agent 迭代 == 一次
   `Execute` == 至多 1000 次模型调用），Part B 是给「`a.llm` 是裸 LLM」那种
   配置兜底的。

6. **加哨兵错误**。`pkg/agent/errors.go` 的 `var (…)` 块里，
   `ErrSessionSaveFailed`（:30）之后：

   ```go
   	// ErrMaxIterations is returned when the agent loop hits maxIterations
   	// without the model ever answering without tool calls.
   	ErrMaxIterations = errors.New("agent stopped: it hit the maximum iteration count")
   ```

7. **在循环里检查**。`pkg/agent/agent.go` 的 `iteration++`（:265）之后、
   `a.tracer.Trace(AgentIterationEvent{…})`（:266）之前：

   ```go
   		if iteration > maxIterations {
   			return nil, ErrMaxIterations
   		}
   ```

   放在 `iteration++` 之后 ⇒ 实际最多执行 `maxIterations` 次迭代，
   第 `maxIterations+1` 次进入时返回（**所以测试断言的是 `stub.callIdx == 1000`，不是 1001**：
   第 1001 次进入时在 `handleAgentIteration` 之前就 return 了，不会再调 LLM）。放在 `Trace` 之前 ⇒ 不发一个
   `AgentIterationEvent` 却什么也不做。

   **不需要 flush / partialCapture 之类的收尾**：`pkg/agent` 没有 transcript
   写入器，`Run` 的 defer（:228-262）只发 `AgentEndEvent` 与 `AgentRunSummaryEvent`
   （`saveSession` 在 `agent.go:317-319` 是 `return nil` 空实现，不落库）。
   `return nil, ErrMaxIterations` 会走那个 defer：两个事件都带上这个错误和迭代数。
   **这正是想要的**——失控在 telemetry 里可见。

   **不要**把 `maxIterations` 做成可配置的字段（`Agent` 结构体加字段 +
   `SetMaxIterations`）。没有调用方需要它，而 `pkg/agent` 现有的可调项
   都是 `SetTracer` / `SetSessionBuilder` 这类**行为注入**，不是数值调参。

### 明确不做的三件事

- **不在撞上界时合成一个答案**。`:1205-1212` 的 `shouldStopAfterToolResult`
  确实有「合成 `llm.AssistantMessage([]llm.ContentPart{llm.Text("done")})` 并正常
  返回」的先例，但那是一个**工具主动要求停**的语义（工具知道自己做完了）。
  撞上界是失控，合成一个「done」会把它伪装成正常收尾：运行状态 completed、
  没有错误卡、用户看到一句凭空出现的 "done"。返回错误，让两端按失败处理。
  这不丢内容——循环每轮都 flush（:1153、:1204），撞上界时又 flush 一次。
- **不加定时器 / 墙钟上界**。`pkg/run/supervisor.go:40-41` 已经有 `WallPollInterval` /
  `OnWallExceeded` 这对墙钟钩子，但全仓没有任何生产调用方接线它们（`grep -rn` 只命中
  `supervisor.go` 自身）；本计划不接线——次数上界是确定性的、可测的，墙钟不是。
- **不改三平台判断**。本计划不引入任何平台分支。

## Files to change

| 文件 | 改动 | 规模 |
|---|---|---|
| `pkg/tool/orchestration.go` | 新增 `defaultMaxModelCallsPerTurn` 常量 + `MaxModelCallsPerTurnFromEnv()` | +12 行 |
| `pkg/tool/orchestration_test.go` | 新增 `TestMaxModelCallsPerTurnFromEnv` | +11 行 |
| `pkg/run/orchestration_llm.go` | 循环外声明计数器（:624 后）；循环头检查（:625 后）；新增 `ErrModelCallLimit`（:1552 后） | +22 行 |
| `pkg/run/orchestration_llm_test.go` | 新增 `runawayToolLLM` 类型 + `TestExecuteStopsATurnThatKeepsAskingTheModel` | +45 行 |
| `pkg/agent/agent.go` | 新增 `maxIterations` 常量（:27 后）；循环内检查（:265 后） | +7 行 |
| `pkg/agent/errors.go` | 新增 `ErrMaxIterations` | +2 行 |
| `pkg/agent/agent_test.go` | 新增 `TestRun_ToolCall_NeverAnswers_StopsAtMaxIterations` | +25 行 |

**不在范围内**（不要碰）：

- `pkg/run/supervisor.go`、`pkg/run/goal.go`、`pkg/tui/chat_turn.go`、
  `pkg/tui/chat_session.go`、`pkg/gateway/server.go` 里那些
  `errors.Is(err, context.Canceled) || errors.Is(err, ErrTurnStoppedByRejection)`
  分支。撞上界**不该**被当成取消。
- `applyStopHooks`（:1743-1818）里的 `w.inner.Execute`（:1784、:1806）。
  那是回合结束钩子的重新提问，本身有固定次数，不是循环。
- `codegraphPromptLLM.Execute`（:3148-3153）。单次转发。
- `pkg/run/subagent.go`。subagent 的回合走的也是 `toolOrchestrationLLM.Execute`，
  Part A 自动覆盖它，不需要单独改。
- `pkg/agent/agent.go` 的 defer 块（:228-262）。它已经正确处理错误返回。

## Verification

每个 Step 后面都有自己的 Verify。全部做完后跑这套（仓库的标准门禁）：

```bash
# 在你自己工作区的根目录执行（不要 `cd` 到别的 checkout——被派发到 worktree 时那会跑错树）
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"

gofmt -l cmd pkg third_party plugins
# 期望：空输出

CGO_ENABLED=1 go vet -tags fts5 ./...
# 期望：静默

FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tool -count=1
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/agent -count=1
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -count=1
# 期望：三个都 ok

CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 2>&1 | grep -E '^\s*--- FAIL' | sort | diff /tmp/arch-before.txt -
# 期望：无输出（FAIL 名单与改动前逐行相同；基线 `10a49b81` 上是
# `TestImportsAreGroupedStdlibFirst` 与 `TestSQLiteStatementsUnchanged` 两条）。
# 改动前先跑一次存基线：
#   FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 2>&1 | grep -E '^\s*--- FAIL' | sort > /tmp/arch-before.txt
```

本计划不新增也不删除任何包间 import（`pkg/run` 已经导入 `pkg/tool`），
所以**不需要**重跑 `scripts/package-graph.sh` / 更新 `graph.json`。

## Steps

### Step 1 — `pkg/tool`：加上界读取函数

在 `pkg/tool/orchestration.go` 的 `const defaultToolConcurrency = 10`（:19）
下面一行加 `const defaultMaxModelCallsPerTurn = 1000`；
在 `MaxToolConcurrencyFromEnv`（:26-33）之后、`PartitionToolCalls`（:35）之前
加 Approach 第 1 条里的 `MaxModelCallsPerTurnFromEnv`，注释一并照抄。

在 `pkg/tool/orchestration_test.go` 的 `TestMaxToolConcurrencyFromEnv`（:39-48）
之后加：

```go
func TestMaxModelCallsPerTurnFromEnv(t *testing.T) {
	t.Setenv("FOREBRAIN_MAX_MODEL_CALLS_PER_TURN", "3")
	if got := MaxModelCallsPerTurnFromEnv(); got != 3 {
		t.Fatalf("limit=%d", got)
	}
	t.Setenv("FOREBRAIN_MAX_MODEL_CALLS_PER_TURN", "bad")
	if got := MaxModelCallsPerTurnFromEnv(); got != 1000 {
		t.Fatalf("default limit=%d", got)
	}
	t.Setenv("FOREBRAIN_MAX_MODEL_CALLS_PER_TURN", "0")
	if got := MaxModelCallsPerTurnFromEnv(); got != 1000 {
		t.Fatalf("zero must fall back to the default, got %d", got)
	}
}
```

**Verify**:

```bash
gofmt -l pkg/tool/orchestration.go pkg/tool/orchestration_test.go    # 期望：空
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tool -run 'TestMaxModelCallsPerTurnFromEnv|TestMaxToolConcurrencyFromEnv' -count=1 -v
# 期望：两个 PASS
```

### Step 2 — `pkg/run`：声明哨兵错误

在 `pkg/run/orchestration_llm.go` 的 `var ErrTurnStoppedByRejection = …`（:1552）
之后加 Approach 第 4 条里的 `ErrModelCallLimit`，注释一并照抄。

**Verify**:

```bash
grep -c 'var ErrModelCallLimit = errors.New' pkg/run/orchestration_llm.go   # 期望 1
CGO_ENABLED=1 go vet -tags fts5 ./pkg/run
# 期望：静默（此时 ErrModelCallLimit 还没被使用，但导出的包级变量不会触发 unused）
```

### Step 3 — `pkg/run`：计数器与循环头检查

按 Approach 第 2、3 条改 `pkg/run/orchestration_llm.go`：
在 `endTurn` 闭包收尾（:624 的 `}`）与 `for {`（:625）之间插入计数器声明；
在 `for {` 与 `ctx = w.state.ContextWithRuntimeSessionMode(ctx)`（:626）之间
插入检查块。两段注释都照抄。

**Verify**:

```bash
gofmt -l pkg/run/orchestration_llm.go                                   # 期望：空
CGO_ENABLED=1 go vet -tags fts5 ./pkg/run                               # 期望：静默
grep -n 'modelCalls >= modelCallLimit' pkg/run/orchestration_llm.go     # 期望：1 处，行号紧跟 `for {`
grep -n 'modelCalls++' pkg/run/orchestration_llm.go                     # 期望：1 处
grep -n 'res, err := w.inner.Execute(callCtx, session, tools)' pkg/run/orchestration_llm.go   # 期望：仍为 1 处，未被改动
```

**再人工核对一次插入位置**：打开 `for {` 那一段，确认新块在
`ctx = w.state.ContextWithRuntimeSessionMode(ctx)` **之前**，也在
`callCtx, abandonCall := context.WithCancelCause(ctx)` **之前**。
若插到了 `callCtx` 之后，STOP —— 那会漏掉 `abandonCall(nil)` 和 `rt.endCall()`。

### Step 4 — `pkg/run`：失控测试

在 `pkg/run/orchestration_llm_test.go` 的 `TestOrchestrationReportsTheSettledRequestAndBillsEveryCall`
（:2201-2259）之后加：

```go
// runawayToolLLM never answers: every call asks for the same tool again. The
// tool call ID moves so each batch is a distinct call rather than a repeat the
// loop could dedupe.
type runawayToolLLM struct {
	mu    sync.Mutex
	calls int
}

func (m *runawayToolLLM) Execute(context.Context, []llm.Message, []*llm.Tool) (*llm.Result, error) {
	m.mu.Lock()
	m.calls++
	n := m.calls
	m.mu.Unlock()
	msg := llm.AssistantMessage(nil, llm.ToolCall{
		ID: fmt.Sprintf("call-%d", n), Type: llm.ToolTypeFunction,
		Function: llm.FunctionCall{Name: "echo", Arguments: `{}`},
	})
	return &llm.Result{Message: &msg}, nil
}

func (m *runawayToolLLM) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls
}

// The tool loop only ends on its own when the model stops asking for tools, and
// a mid-turn compaction lifts the context limit that would otherwise have
// stopped a runaway. Without the bound this test does not terminate.
func TestExecuteStopsATurnThatKeepsAskingTheModel(t *testing.T) {
	t.Setenv("FOREBRAIN_MAX_MODEL_CALLS_PER_TURN", "3")

	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "echo", ReadOnly: true, ConcurrencySafe: true})
	echo, err := llm.NewTool("echo", "echoes its input", func(context.Context, *struct{}) (string, error) {
		return "ok", nil
	})
	if err != nil {
		t.Fatalf("echo tool: %v", err)
	}

	inner := &runawayToolLLM{}
	res, err := wrapToolOrchestrationLLM(inner, st).Execute(
		context.Background(), []llm.Message{llm.UserMessage(llm.Text("go"))}, []*llm.Tool{echo},
	)
	if !errors.Is(err, ErrModelCallLimit) {
		t.Fatalf("execute err = %v, want ErrModelCallLimit", err)
	}
	if res != nil {
		t.Fatalf("result = %+v, want nil when the turn hit the bound", res)
	}
	if got := inner.count(); got != 3 {
		t.Fatalf("model calls = %d, want exactly the limit (3): the check must fire before the next call, not after it", got)
	}
}

// A turn that answers normally must not come anywhere near the bound: this is
// the regression net for the check being on the wrong side of the counter.
func TestExecuteLeavesABoundedTurnAlone(t *testing.T) {
	t.Setenv("FOREBRAIN_MAX_MODEL_CALLS_PER_TURN", "3")

	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "echo", ReadOnly: true, ConcurrencySafe: true})
	echo, err := llm.NewTool("echo", "echoes its input", func(context.Context, *struct{}) (string, error) {
		return "ok", nil
	})
	if err != nil {
		t.Fatalf("echo tool: %v", err)
	}

	batch := llm.AssistantMessage(nil, llm.ToolCall{
		ID: "call-1", Type: llm.ToolTypeFunction,
		Function: llm.FunctionCall{Name: "echo", Arguments: `{}`},
	})
	answer := llm.AssistantMessage([]llm.ContentPart{llm.Text("answer")})
	inner := &scriptedRoundLLM{results: []*llm.Result{{Message: &batch}, {Message: &answer}}}

	res, err := wrapToolOrchestrationLLM(inner, st).Execute(
		context.Background(), []llm.Message{llm.UserMessage(llm.Text("go"))}, []*llm.Tool{echo},
	)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if res == nil || res.Message == nil || res.Message.TextContent() != "answer" {
		t.Fatalf("result = %+v, want the answer the model gave on the second call", res)
	}
}
```

**红→绿验证（这一步是本计划唯一能证明「修好了」的地方，不要跳过）**：

```bash
# 先确认新测试在改动前会挂：把 Step 3 的检查块整段注释掉，
# **同时把 `modelCallLimit := tool.MaxModelCallsPerTurnFromEnv()` 那一行也注释掉**
# （只留 `modelCalls := 0` 与 `modelCalls++`；留着 modelCallLimit 会因「声明未使用」编译失败，
#  那样得到的是 build failed，不是本步要的超时红）
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run \
  -run 'TestExecuteStopsATurnThatKeepsAskingTheModel' -count=1 -timeout 30s
# 期望：FAIL（超时或 err = <nil>）。这就证明了改动前循环确实不终止。

# 恢复检查块
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run \
  -run 'TestExecuteStopsATurnThatKeepsAskingTheModel|TestExecuteLeavesABoundedTurnAlone' -count=1 -v
# 期望：两个 PASS，且总耗时远小于 30s
```

**Verify**（恢复后）:

```bash
gofmt -l pkg/run/orchestration_llm_test.go                             # 期望：空
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -count=1
# 期望：ok（全套，不只是新测试）
```

### Step 5 — `pkg/agent`：常量、哨兵、检查

按 Approach 第 5、6、7 条改 `pkg/agent/agent.go`（常量 + 循环内检查）和
`pkg/agent/errors.go`（`ErrMaxIterations`）。注释照抄。

**Verify**:

```bash
gofmt -l pkg/agent/agent.go pkg/agent/errors.go                        # 期望：空
grep -c 'const maxIterations = 1000' pkg/agent/agent.go                # 期望 1
grep -c 'ErrMaxIterations = errors.New' pkg/agent/errors.go            # 期望 1
CGO_ENABLED=1 go vet -tags fts5 ./pkg/agent                            # 期望：静默
```

**人工核对插入位置**：`if iteration > maxIterations` 必须在 `iteration++`
（:265）**之后**、`a.tracer.Trace(AgentIterationEvent{…})`（:266）**之前**。

### Step 6 — `pkg/agent`：失控测试

在 `pkg/agent/agent_test.go` 的 `TestRun_ToolCall_ToolErrors_AgentContinues`
（:272-299）之后加：

```go
func TestRun_ToolCall_NeverAnswers_StopsAtMaxIterations(t *testing.T) {
	// stubLLM repeats its last response forever, so a stub holding only a tool
	// call is a model that never stops asking for tools. Without the bound this
	// loop does not terminate.
	tool := mustTool(t, "spin", func(_ context.Context, _ *struct{}) (string, error) {
		return "again", nil
	})

	stub := makeStub(toolCallResult("spin", "call-1", "{}"), nil)

	a := mustNew(t, stub, "agent", "desc")
	if err := a.AddTool(tool); err != nil {
		t.Fatalf("AddTool: %v", err)
	}

	result, err := a.Run(context.Background(), llm.Text("spin"))
	if !errors.Is(err, agent.ErrMaxIterations) {
		t.Fatalf("Run err = %v, want agent.ErrMaxIterations", err)
	}
	if result != nil {
		t.Fatalf("result = %+v, want nil when the loop hit the bound", result)
	}
	if got := stub.callIdx; got != 1000 {
		t.Fatalf("llm calls = %d, want exactly maxIterations (1000): the check fires before the call that would have been the 1001st", got)
	}
}
```

注意：`stubLLM.callIdx` 是小写字段，但本测试在 `package agent_test` 里
**能**访问它，因为 `stubLLM` 就定义在这个测试文件里（:30-49），不是 `pkg/agent` 的类型。

**红→绿验证**：

```bash
# 临时把 Step 5 的 `if iteration > maxIterations { … }` 注释掉
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/agent \
  -run 'TestRun_ToolCall_NeverAnswers_StopsAtMaxIterations' -count=1 -timeout 30s
# 期望：FAIL（超时）。

# 恢复
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/agent \
  -run 'TestRun_ToolCall' -count=1 -v
# 期望：新测试与既有 TestRun_ToolCall_* 全部 PASS
```

**Verify**:

```bash
gofmt -l pkg/agent/agent_test.go                                       # 期望：空
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/agent -count=1
# 期望：ok
```

### Step 7 — 全套门禁

跑 Verification 一节的完整命令序列。

**Verify**: 全部符合期望输出，`pkg/architecture` 的 FAIL 名单与 `/tmp/arch-before.txt` 逐行相同。

## Test plan

| 测试 | 文件 | 类型 | 断言 |
|---|---|---|---|
| `TestMaxModelCallsPerTurnFromEnv` | `pkg/tool/orchestration_test.go` | 单元（新） | `"3"`→3；`"bad"`→1000；`"0"`→1000 |
| `TestExecuteStopsATurnThatKeepsAskingTheModel` | `pkg/run/orchestration_llm_test.go` | 红→绿（新） | `errors.Is(err, ErrModelCallLimit)`；`res == nil`；`inner.count() == 3`（正好等于上界，不是上界+1） |
| `TestExecuteLeavesABoundedTurnAlone` | `pkg/run/orchestration_llm_test.go` | 回归网（新） | 一个「一批工具 + 一个答案」的正常回合在上界=3 时照常返回答案 |
| `TestRun_ToolCall_NeverAnswers_StopsAtMaxIterations` | `pkg/agent/agent_test.go` | 红→绿（新） | `errors.Is(err, agent.ErrMaxIterations)`；`result == nil`；`stub.callIdx == 1000` |
| `TestOrchestrationReportsTheSettledRequestAndBillsEveryCall` | `pkg/run/orchestration_llm_test.go` | 既有回归 | 不变（2 次调用的回合，远低于默认上界） |
| `TestRun_ToolCall_ToolErrors_AgentContinues` | `pkg/agent/agent_test.go` | 既有回归 | 不变（2 次迭代） |
| `pkg/run` / `pkg/agent` / `pkg/tool` / `pkg/gateway` / `pkg/tui` / `pkg/turn` 全套 | — | 既有回归 | 全 ok |

**为什么两个红→绿测试值得写**：Step 4 和 Step 6 的「先注释掉检查、确认测试挂」
这一步，是整个计划里唯一能证明「改动前循环真的不终止」的证据。
跳过它就只剩「加了个 if，编译过了」。

**测试耗时**：`TestRun_ToolCall_NeverAnswers_StopsAtMaxIterations` 跑满 1000 次
迭代，每次一个 goroutine 执行一个立即返回的工具。实测量级在 100ms 以内
（对比：`pkg/event/notify_test.go` 的 `TestConcurrentSubscribePublish` 做 100×50 次投递）。
若在你的环境里超过 5s，STOP 并汇报——那说明 `handleToolCall` 或 `stats`
里有本计划没看到的昂贵操作，加常量上界会拖慢整个 `pkg/agent` 测试包。

## Done criteria

```bash
# 在你自己工作区的根目录执行（不要 `cd` 到别的 checkout）

# Part A
grep -c 'const defaultMaxModelCallsPerTurn = 1000' pkg/tool/orchestration.go          # 1
grep -c 'func MaxModelCallsPerTurnFromEnv() int' pkg/tool/orchestration.go            # 1
grep -c 'FOREBRAIN_MAX_MODEL_CALLS_PER_TURN' pkg/tool/orchestration.go                # 1
grep -c 'modelCallLimit := tool.MaxModelCallsPerTurnFromEnv()' pkg/run/orchestration_llm.go   # 1
grep -c 'return nil, ErrModelCallLimit' pkg/run/orchestration_llm.go                  # 1
grep -c 'var ErrModelCallLimit = errors.New' pkg/run/orchestration_llm.go             # 1
grep -c 'func TestMaxModelCallsPerTurnFromEnv' pkg/tool/orchestration_test.go         # 1
grep -c 'func TestExecuteStopsATurnThatKeepsAskingTheModel' pkg/run/orchestration_llm_test.go  # 1

# Part B
grep -c 'const maxIterations = 1000' pkg/agent/agent.go                               # 1
grep -c 'return nil, ErrMaxIterations' pkg/agent/agent.go                             # 1
grep -c 'ErrMaxIterations = errors.New' pkg/agent/errors.go                           # 1
grep -c 'func TestRun_ToolCall_NeverAnswers_StopsAtMaxIterations' pkg/agent/agent_test.go   # 1

# 哨兵没被误当成「用户取消」
grep -rn 'ErrModelCallLimit' pkg/run/supervisor.go pkg/run/goal.go pkg/tui/ pkg/gateway/   # 期望：空

# 没有顺手改别的东西（相对你开工时的 HEAD，先 `git rev-parse HEAD` 记作 $BASE；
# 不能用 10a49b81——基线之后 dev 上已有 51 个文件的无关改动）
git diff --stat $BASE -- . ':!plans'
# 期望：只有上表 7 个文件
git status --porcelain
# 期望：只有上表 7 个文件 + plans/README.md 的状态行（若你被要求维护索引）

# 循环本身没被重写：模型调用点仍是一处、仍在原位
grep -c 'res, err := w.inner.Execute(callCtx, session, tools)' pkg/run/orchestration_llm.go   # 1
grep -c 'iterationResult, err := a.handleAgentIteration(iterCtx, session, iteration, stats)' pkg/agent/agent.go   # 1

export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
gofmt -l cmd pkg third_party plugins                                                  # 空
CGO_ENABLED=1 go vet -tags fts5 ./...                                                 # 静默
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tool ./pkg/agent ./pkg/run -count=1   # 三个 ok
```

## STOP conditions

1. Drift check 的最后一条 grep（`MaxIterations|maxIterations|iterationLimit|ErrMaxIter`）
   **不为空**：已经有人加上界了。STOP，汇报现有实现，别叠加第二套。
2. `pkg/run/orchestration_llm.go` 的 diff 里出现了**基线没有的** `return` / `continue`
   （`git diff $BASE -- pkg/run/orchestration_llm.go | grep -E '^[+-].*(return|continue)'` 非空）：
   循环形状变了，检查点的位置需要重新论证。STOP。
   （不要拿「Current state 列出的清单」当判据：`:1052`/`:1054`/`:1085`/`:1093` 这几条错误返回
   本来就不在那份清单里，干净树上 grep 就会命中。）
3. 插入位置无法落在 `callCtx, abandonCall := context.WithCancelCause(ctx)`（:634）
   **之前**：会漏掉 `abandonCall(nil)` / `rt.endCall()`。STOP。
4. Step 4 或 Step 6 的红→绿验证里，注释掉检查后测试**没有**挂：
   说明你的假模型其实会自己收尾（`scriptedRoundLLM` 耗尽后返回 `done`，
   `stubLLM` 的最后一个响应如果是 `textResult` 也会收尾）。
   修夹具，别改断言去迁就。若夹具怎么改都不挂，STOP。
5. `TestRun_ToolCall_NeverAnswers_StopsAtMaxIterations` 单次运行超过 5 秒：
   `pkg/agent` 的每次迭代里有本计划没看到的昂贵操作，1000 这个常量会拖慢
   整个测试包。STOP，汇报实测耗时，等 owner 决定是降常量还是给 `pkg/agent`
   开一个可注入的上界。
6. `pkg/architecture` 出现新的 FAIL 名字（与 `/tmp/arch-before.txt` diff 非空）：
   本计划不改任何 import 边，新增失败说明动了别的东西。STOP。
7. 你发现自己在给 `errors.Is(err, context.Canceled) || errors.Is(err, ErrTurnStoppedByRejection)`
   的分支加 `ErrModelCallLimit`：**不要加**。那会把一次失控记成用户取消
   （运行状态 cancelled、不出错误卡）。若你认为应该加，STOP 并说明理由，
   这是 owner 的产品决定，不是执行细节。
8. `w.inner.Execute` 的调用点不再是唯一的一处（`grep -n 'w\.inner\.Execute' pkg/run/orchestration_llm.go`
   在 `Execute` 函数体内出现两次以上）：计数器的语义前提被破坏。STOP。

## Maintenance

- **上界撞到了怎么排查**：错误文案是 `the turn stopped asking the model: it hit
  the per-turn model call limit`。先 `grep` transcript 里最后几十条 tool_result，
  找出反复出现的那个工具——几乎都是同一个工具反复返回「还没好」。
  真正的修复在那个工具的提示或返回文案上，不在上界上。
  **不要**通过调大 `FOREBRAIN_MAX_MODEL_CALLS_PER_TURN` 来「修」它。
- **改上界默认值**：`defaultMaxModelCallsPerTurn`（`pkg/tool/orchestration.go`）
  和 `maxIterations`（`pkg/agent/agent.go`）是两个独立常量，故意不共享。
  改任一个都要同步改对应测试里硬编码的期望值（`1000` 出现在
  `TestMaxModelCallsPerTurnFromEnv` 和 `TestRun_ToolCall_NeverAnswers_StopsAtMaxIterations`
  的 `1000` 里）。
- **未来若给 subagent 单独设上界**：subagent 走的也是
  `toolOrchestrationLLM.Execute`，所以在 Part A 的计数器上分叉（按
  `tool.AgentIDFromContext(ctx)` 之类区分）就够了，不需要第二套机制。
  但那会引入一个「哪种回合用哪个上界」的表格，属于产品决定，先问 owner。
- **与 plan 476（fanout 的 `RanFor`）的交互**：一个撞上界的 subagent 会以
  `ErrModelCallLimit` 结束，它的 fanout 行会带上 plan 476 修好的真实耗时。
  两个计划互不依赖，但一起落地时排查体验最好。
- **review 时盯什么**：(1) 检查块是否在 `callCtx` 创建之前；
  (2) flush 用的是 `context.WithoutCancel(ctx)` 和 `nil` usage，不是 `ctx` 和
  `latestUsage`（后者在循环头不在作用域，用了编译不过——所以这条其实是编译器兜的）；
  (3) 有没有人顺手把 `ErrModelCallLimit` 塞进「按取消处理」的分支。
