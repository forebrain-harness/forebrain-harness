# Plan 448: peer_list 只列能发消息的 agent；子代理账本改尾部倒读并按 key 去重压缩

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. Do **not** edit `plans/README.md`: the advisor
> already added this plan's index row, and other agents are editing that file.
>
> **Drift check (run first)**: `git diff --stat 58433926 -- pkg/agent pkg/run`
> and `git status --porcelain -- pkg/agent pkg/run`. Both must be empty (the
> in-scope sources were clean when this plan was written). If any in-scope file
> has changed since — committed or not — compare the "Current state" excerpts
> against the live code before proceeding; on a mismatch, treat it as a STOP
> condition.

## Status

- **Priority**: P1
- **Effort**: M
- **Risk**: MED
- **Depends on**: none
- **Category**: perf（兼 bug：peer_list 的返回值不符合它自己的契约）
- **Planned at**: commit `58433926`（dev），2026-12-06
- **Cold read**: 2026-12-06 独立冷读评审（零上下文 plan 子代理，基线逐锚核实）
  提出 3 BLOCKER + 8 MUST + 8 SHOULD，**全部已折入本文件**（文件名违反架构守卫、
  测试夹具前提错、读错误传播未规定三条是硬伤；其余是机械判据与措辞）。

## Why this matters

`peer_list` 的描述是「List the agents you can message with peer_send」，但今天
它把**本会话账本里所有已结束的子代理**也列出来（最多 20 行）。这些行发不进
消息：`peer_send` 对任何非 running 的子代理一律返回
`{"status":"idle","hint":"…use subagent_continue"}`。它们只是噪音，还把唯一
真正能发消息的跨进程 peer 挤到最后一行（跨进程 peer 是 append 在已排序的本
会话行之后的）。

代价不止 token。`peer_list` 每次调用都走 `agent.ListMerged → ListHistory`，
而 `ListHistory` 是 `os.ReadFile` **整读**账本文件再 `strings.Split` 全部行、
从尾部逐行 `json.Unmarshal` 到凑够 limit。本机账本实测
`~/.forebrain/workspace/state/subagent-history.jsonl` = **56.4 MB / 3003 行 /
1276 个 key**（冷读评审复测 3004 行 / 1277 key，期间新增一条），账本只追加不
压缩，所以这个成本随使用时间单调增长。

落地后三件事为真：

1. `peer_list` 只返回**本会话正在执行**的子代理（running / waiting_approval）
   ＋ 跨进程 peer；它**不再读磁盘**。附带修掉一个既有毛刺：今天
   `ListMerged`（`subagent_history.go:219`）在合并后按 `UpdatedAt` 截断 20 行，
   刚结束的子代理会把久跑的 live 行挤出榜；只读 live registry 后不再发生。
2. `ListHistory` 从文件尾按块倒读，内存有界（不再整读 56 MB），语义逐字节不变。
3. 账本按 `entryKey` 去重压缩（每个 key 只保留最后一次追加的那一行——正是
   `ListHistory` 今天唯一会返回的那一行），实测 56.4 MB → **25.0 MB**。

## Current state

### 涉及的文件

- `pkg/run/peer_tools.go` — `peer_list` / `peer_send` 两个工具；本计划只改
  `peerList` 的**派发方分支**（`:195-216`）。
- `pkg/run/peer_tools_test.go` — 钉住 `peer_list` 返回行的 4 个测试（见 Step 2）。
- `pkg/agent/subagent_history.go` — 账本的唯一读写者：`historyPath` /
  `AppendHistory` / `ListHistory` / `ListMerged` / `entryKey` / `matchesQuery` /
  `normalizeEntry`。
- `pkg/agent/subagent_history_test.go` — 账本语义测试（4 个）；本计划的新测试
  **全部加在这里**。
- `pkg/agent/subagent_registry.go` — 进程内 live registry（`RegistryFor` /
  `Registry.List` / `Handle.Finish`）——只读，不改。
- **新建** `pkg/agent/history_lock_unix.go` / `pkg/agent/history_lock_windows.go`
  — 账本文件的跨进程互斥锁。**文件名各只有 2 个下划线**：
  `pkg/architecture` 的 `TestFileNamesHaveAtMostTwoUnderscores`
  （`pkg/architecture/cache_test.go:1446-1459`，`strings.Count(name, "_") > 2`
  即红）禁止 3 个下划线的文件名。**不要**新建 `*_lock_test.go`——锁的测试放进
  `subagent_history_test.go`（`TestTestFilesCorrespondToProductionFiles`，
  `cache_test.go:1502`，要求每个测试文件有同名生产文件）。

### 关键代码（今天的样子）

`pkg/run/peer_tools.go:183-227` — `peerList`，派发方分支读的是账本＋live 合并：

```go
195	} else {
196		records, err := agent.ListMerged(fac.subagentScopeRoot(), agent.Query{
197			SessionID: conversationSessionID,
198			Limit:     peerListLimit,          // = 20，见 :32-33
199		})
200		if err != nil {
201			return "", err
202		}
203		agents := make([]peerAgent, 0, len(records))
204		for _, record := range records {
205			agents = append(agents, peerAgent{
206				Name:   subagentRosterKey(record),
207				Kind:   strings.TrimSpace(record.AgentType),
208				Status: peerAgentStatus(subagentPhase(fac, record)),
209				Task:   truncateRunes(peerTaskText(record), peerTaskPreviewRunes),
210			})
211		}
212		// The agents at work are the ones the dispatcher is about to ask
213		// something; a finished one is history and belongs at the end.
214		sortPeerAgents(agents)
215		answer = peerListAnswer{Self: peerParentName, Agents: agents}
216	}
217	peers, err := peerListOtherProcesses(ctx, fac)
...
221	answer.Agents = append(answer.Agents, peers...)   // 跨进程 peer 排在已结束行之后
```

`pkg/run/peer_tools.go:430-439` + `pkg/run/subagent_progress.go:337-351` — 状态
判定：`running` / `waiting_approval` → `"running"`；账本里状态还是 running 但
本进程没在执行 → `"idle"`；其余 → `"finished"`。

`pkg/run/peer_tools.go:376-399` — 为什么 finished/idle 发不进消息：

```go
384	delivery, err := steerRunningSubagent(ch, Input{...})
385	if errors.Is(err, ErrSubagentNotRunning) {
386		return peerAnswerJSON(peerSendAnswer{
387			Status: "idle",
388			Hint:   "Your idle subagent takes no messages; use subagent_continue to give it new work.",
389		}), nil
390	}
```

`pkg/agent/subagent_history.go:127-185` — `ListHistory` 整读；顺序是
`normalizeEntry`（`:161`）→ `matchesQuery`（`:162`）→ `seen[entryKey]`（`:165-166`）：

```go
133	raw, err := os.ReadFile(historyPath(workspaceRoot))
...
145	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
...
152	for i := len(lines) - 1; i >= 0; i-- {      // 从尾部往回，seen 去重，先到先得
153		line := strings.TrimSpace(lines[i])
...
171		if !unbounded && len(out) >= limit { break }
```

`pkg/agent/subagent_history.go:298-307` — `entryKey`：有 `TaskID` 用
`task:`+TaskID，否则 `run:`+RunID，否则 `session/task/updated` 兜底。**去重与
压缩必须复用它，并且必须先 `normalizeEntry`（`:239-278`）再算 key**——第三形态
的 key 含 `UpdatedAt`，而 `normalizeEntry` 会从 `FinishedAt`/`StartedAt` 补
`UpdatedAt`。

`pkg/agent/subagent_registry.go:32-49` — `Handle.Finish` 把 handle 从 registry
摘掉（`:46` `reg.remove(keys, h)`），所以 live registry 里**只有还没结束的
执行**；`Registry.List`（`:242-278`）按 `matchesQuery` 过滤、按 `UpdatedAt`
倒序、上限同 `Query.Limit`。`ListMerged`（`:187-223`）的 live 一半就是
`RegistryFor(root).List(q)`。

### 「正在执行 ⇒ 一定有 live handle」这条不变量（Step 1 依赖它）

- `subagentChannel.setRunning` 只有**一个**调用点：`pkg/run/subagent.go:1319`
  （在 `runSubagentExecution`，定义在 `:1289`）。
- `runSubagentExecution` 的调用者：`execGeneralSubagent:2295`、
  `spawnAsyncSubagent:2442`、`startSubagentContinuation:3129`、
  `continueSubagentRecord:3504`、`runGoalEvaluator:5576`、
  `runPlanReviewAcrossApprovals:5601`。
- 走派发的都经过 `dispatchSubagent`（`:4469`）→ `startSubagent`（`:4483`），
  后者在 `:4260` 做 `agent.RegistryFor(fac.subagentScopeRoot()).Start(prep.entry, prep.stop)`；
  两条直连路径自己在 `:3115` 与 `:3478` Start。

### 必须遵守的既有约定与裁决

- **分层**（`FOREBRAIN.md`）：`pkg/agent` 是 layer 0，只允许 import `pkg/llm`；
  本计划**不新增任何 `pkg/...` import**（只用标准库与 `golang.org/x/sys/unix`，
  后者已是 `go.mod:45` 的直接依赖）。因此**不要**改
  `pkg/architecture/testdata/graph.json`——它由 `scripts/package-graph.sh` 生成。
- **import 分组**：新文件的 import 必须是「标准库一组 → 空行 → 外部一组」，
  混排会让 `TestImportsAreGroupedStdlibFirst`
  （`pkg/architecture/cache_test.go:1295`）变红。
- **跨进程锁的现成范式**：`pkg/gateway/login_lock_unix.go`（`unix.Flock`，
  `LOCK_EX|LOCK_NB`，进程死则内核放锁）与 `pkg/gateway/login_lock_windows.go`
  （具名 mutex）。本计划的锁照它的形状写，但要多一个**有界重试**。
- **plan 002 的记录**（`plans/002-subagent-view-input-freeze-ledger-read.md:323-325`
  「Out of scope」）：「owner 已定方向是『所有会话消息只存 SQLite』，账本整体
  迁库是下一期单独的计划；本期给它加缓存/索引是白做。」**owner 2026-12-06
  裁决**：本期做「尾部倒读 + 按 key 去重压缩」。因此本计划**不引入任何缓存或
  索引 sidecar**；压缩只删读者永远不会返回的旧行，唯一的派生文件是一把 0 字节
  的锁文件。
- **owner 常设规则**：不得自行 `git commit`（用户手动提交）；跑长测试前先看
  磁盘（本机数据卷已 98% 满，链接可能失败）。
- 描述常量 `peerListDescription` / `peerSendDescription`（`peer_tools.go:35-36`）
  被 `TestPeerToolDescriptionsAreTheStableText` 钉死：**本计划不改描述**（改后
  的行为反而更符合原描述）。

## Commands you will need

| Purpose | Command | Expected on success |
|---|---|---|
| Baseline | `git rev-parse --short HEAD` / `git status --porcelain -- pkg/agent pkg/run` | `58433926`（或派发基线）/ 空 |
| Disk | `df -h /System/Volumes/Data` | 可用 ≥ 3 GiB；不足先 `go clean -cache`（本机实测 4.0 GiB，余量薄） |
| Env | `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"` | — |
| Focused (agent) | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/agent -run 'TestListHistory\|TestListMerged\|TestCompactHistory\|TestAppendHistory\|TestMaybeCompact' -count=1` | `ok` |
| Focused (run) | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -run 'TestPeer' -count=1` | `ok` |
| Package gate | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/agent ./pkg/run -count=1` | 两个包都 `ok` |
| Architecture | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1` | **不出现 Step 0 失败清单之外的失败测试名**（清单变小＝别人修掉了，算通过） |
| Lint | `gofmt -l cmd pkg third_party plugins` | 无输出 |
| Vet | `CGO_ENABLED=1 go vet -tags fts5 ./pkg/agent ./pkg/run` | 无输出，exit 0 |

（以上命令在基线 `58433926` 上实跑过：`./pkg/agent` 定点 `ok 0.414s`、
`./pkg/run -run TestPeer` `ok 0.563s`、`gofmt` 无输出、`vet` exit 0。
`./pkg/architecture` 基线 **FAIL**，Step 0 记下的失败测试名是
`TestPackageShape` / `TestEveryPackageHasDocGo` /
`TestPackagesStayUnderThirtyProductionFiles` /
`TestTestFilesCorrespondToProductionFiles`——并行 agent 正在修它们，所以判据是
「无新增失败名」而不是「集合完全一致」。）

**本机无法验证的一条**：`CGO_ENABLED=0 GOOS=windows go build ./pkg/agent` 在
本仓库会因 `github.com/daulet/tokenizers: build constraints exclude all Go
files` 失败（与本计划无关的既有约束）。所以 Windows 那一半只能靠「照抄现成范
式 + `gofmt`」，见 Step 5。

## Suggested executor toolkit

无需加载技能：owner 裁决本期**不做真机验证**（TUI / web 的 peer_list 卡片渲染
代码不改，行数变化由 JSON 断言钉住）。

## Scope

**In scope**（只能改这些文件）:

- `pkg/run/peer_tools.go`
- `pkg/run/peer_tools_test.go`
- `pkg/agent/subagent_history.go`
- `pkg/agent/subagent_history_test.go`
- `pkg/agent/history_lock_unix.go`（新建）
- `pkg/agent/history_lock_windows.go`（新建）

**Out of scope**（看起来相关，但不要碰）:

- `plans/README.md` — 索引行由 advisor 维护，且有并行 agent 在改。
- `pkg/agent/subagent_registry.go` — live registry 语义不变。
- `pkg/run/subagent.go`、`pkg/run/subagent_progress.go` — 状态判定与执行路径不动
  （`pkg/run/subagent_test.go` 也不改，但必须保持绿）。
- `pkg/tui/**`、`pkg/gateway/**`、`frontend/**`、`editors/**` — 卡片只渲染
  `peer_list` 返回的行，JSON 形状不变（仍是 `{"self","agents":[…],"note"}`，
  行字段不变），不需要改。
- `subagent_list` / `subagent_status` / `subagent_wait` / `subagent_continue`
  的行为 — 它们**继续**返回已结束/idle 的记录（复盘与续跑要用），本计划只改
  `peer_list`。
- 账本**格式**与迁库 — 仍是每行一个 `HistoryEntry` 的 JSONL，仍是
  `<workspaceRoot>/state/subagent-history.jsonl`。
- `pkg/architecture/testdata/graph.json` — 不新增 `pkg/...` import，不要重新生成。

## Git workflow

- 遵守 owner 常设规则：**不 commit、不 push、不合并**；改动留在工作区（或派发
  给你的 worktree）供评审，在最终报告里说明。
- 若 owner 另行指示提交，按其指示执行（Conventional Commits，例：
  `perf(agent): read the subagent ledger from the tail and compact it by key`）。

## Steps

### Step 0: 记录基线

跑「Commands you will need」里的 Baseline / Disk / Focused 两条 / Architecture，
把 `pkg/architecture` 的**失败测试名清单**原样记下来（后面只比「有没有新增
失败名」）。同时确认 `pkg/run` 整包今天是绿的（Step 3 会碰 `ListHistory` 的错误
传播，`pkg/run/subagent_test.go:6707` 依赖它）。

**Verify**: `./pkg/agent` 定点与 `./pkg/run -run TestPeer` 都是 `ok`；架构测试的
失败清单已记录。

### Step 1: `peer_list` 只列本会话正在执行的子代理

改 `pkg/run/peer_tools.go` 的派发方分支（`:195-216`）：

1. 数据源从 `agent.ListMerged(fac.subagentScopeRoot(), agent.Query{…})` 换成
   **只读 live registry**：
   `records := agent.RegistryFor(fac.subagentScopeRoot()).List(agent.Query{SessionID: conversationSessionID, Limit: peerListLimit})`。
   `Registry.List` **不返回 error**，所以原来 `:200-202` 的
   `if err != nil { return "", err }` 要一并删掉（否则 `err` 未定义编译不过）。
   （`ListMerged` 的账本一半只可能贡献 non-running 行——`Handle.Finish` 已把
   结束的 handle 摘出 registry、`steerRunningSubagent` 对 `ch.running == nil`
   一律 `ErrSubagentNotRunning`——所以这一半对 `peer_list` 永远是白读。）
2. 循环里先算 `status := peerAgentStatus(subagentPhase(fac, record))`，
   `if status != "running" { continue }`（`peerAgentStatus` 已把
   `waiting_approval` 归为 `"running"`，所以审批门后的子代理仍会列出）。
3. **保留** `sortPeerAgents(agents)`、`peerAgentStatus`、`peerStatusRank`、
   `peerListLimit` 与两条描述常量——不要顺手删（本计划不改排序与描述）。
4. 子代理分支（`:186-194`）、`peerListOtherProcesses`、空名单的
   `Note: "No other agents are reachable right now."`（`:222-224`）全部不动。

**Verify**: `grep -n "agent.ListMerged" pkg/run/peer_tools.go` → 无输出。

### Step 2: 更新 `peer_list` 的测试（含夹具）

`pkg/run/peer_tools_test.go` 的 `running`（`:69-76`）今天**只**设 channel 的
running 执行，**没有**在 live registry 里起 handle——而 Step 1 之后
`peer_list` 只读 registry，所以必须先补上（`fac.subagentScopeRoot()` 就是
`f.root`，见 `pkg/run/factory.go:89-95`；`:317` 已有同款写法）：

```go
func (f *peerFixture) running(t *testing.T, entry agent.HistoryEntry) *subagentChannel {
	t.Helper()
	agent.RegistryFor(f.fac.subagentScopeRoot()).Start(entry, func() {})
	ch := subagentChannelFor(f.fac, entry)
	ch.mu.Lock()
	ch.running = &subagentExecution{executionID: "exec-" + entry.TaskID}
	ch.mu.Unlock()
	return ch
}
```

夹具其余部分（`newPeerFixture` / `record` / `call` / `primaryContext` /
`subagentContext`）不动。然后：

1. `TestPeerListNamesTheAgentsOneCanMessage`（约 `:257`）：断言从「2 个 agent、
   已结束的排最后」改为「**只有** `task-peer-busy` 这一个 running 的」；再加一
   条 `idle` 记录（`record(..., agent.StatusRunning)` 且**不**调 `running`），
   断言它也不出现。子代理分支的断言（原样）保持不变。
2. `TestPeerListMergesTheAgentsOfOtherProcesses`（约 `:598`）、
   `TestPeerToolsStayInsideABatchConversation`（约 `:685`）、
   `TestPeerToolsNameOnlyTheirOwnAgentsWithoutAPort`（约 `:718`）：这三条今天
   只 `record(..., agent.StatusRunning)`、**没有**调 `running`（靠账本行出行），
   改成 `entry := f.record(t, …); f.running(t, entry)`，这样它们期望的行数
   （3 / 1 / 1）不变。
3. 新增 `TestPeerListOmitsSubagentsThatTakeNoMessage`：账本里有 finished
   （`agent.StatusOK`）、idle（`StatusRunning` 但不 `running`）、以及一条真在执行
   的记录，另有别的会话的记录；断言 `agents` 只含那条正在执行的、且
   `kind` / `task` 字段仍正确。再补一例：会话里没有任何正在执行的子代理且没有
   跨进程 peer 时，答案带 `note`。
4. **不要**改 `TestPeerToolDescriptionsAreTheStableText`（约 `:483`）、
   `TestPeerToolDescriptionsNameNoVendor`（约 `:739`）、
   `TestPeerToolsAreNotSubagentManagementTools`。

**Verify**: `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -run 'TestPeer' -count=1` → `ok`。
**反证**（确认新测试真的在钉行为）：把 Step 1 的 `if status != "running" { continue }`
临时删掉再跑 `TestPeerListOmitsSubagentsThatTakeNoMessage` → 必须红；然后改回来。

### Step 3: `ListHistory` 改尾部倒读

在 `pkg/agent/subagent_history.go` 里把 `ListHistory`（`:127-185`）拆成两层，
**语义必须逐字节不变**（同一个 key 保留最后一次追加的行；先到 limit 就停；
最后按 `UpdatedAt` desc → `FinishedAt` desc → `StartedAt` desc 稳定排序；坏行跳过；
空行跳过；文件不存在返回 `[]HistoryEntry{}, nil`；root 不是绝对路径返回
`[]HistoryEntry{}, nil`；其它读错误返回 `nil, err`）：

```go
func ListHistory(workspaceRoot string, q Query) ([]HistoryEntry, error) {
	if !filepath.IsAbs(strings.TrimSpace(workspaceRoot)) {
		return []HistoryEntry{}, nil
	}
	f, err := os.Open(historyPath(workspaceRoot))
	if err != nil {
		if os.IsNotExist(err) {
			return []HistoryEntry{}, nil
		}
		return nil, err
	}
	defer f.Close()
	size, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return nil, err
	}
	return scanHistory(f, size, q)
}
```

`scanHistory(r io.ReaderAt, size int64, q Query) ([]HistoryEntry, error)` 的形状
（`io.ReaderAt` 是为了让测试能塞一个计数字节数的包装器）：

- 包级变量 `historyScanChunkBytes = 1 << 20`（1 MiB），**声明在
  `subagent_history.go`**，测试会临时改小。
- `out := make([]HistoryEntry, 0, capacity)`（`capacity = limit`，`unbounded` 时
  64），**任何分支都不返回 nil 切片**；早退与正常收尾走**同一条出口**：先
  `sort.SliceStable`（比较器逐字照抄 `:175-183`）再 `return out, nil`。
- `offset := size`；每轮读 `min(historyScanChunkBytes, offset)` 字节
  （`r.ReadAt(buf, offset)`，`offset` 先减），把这一块**接在上一轮遗留的
  `carry` 之前**（`data = append(append([]byte{}, buf...), carry...)`）。
- **`r.ReadAt` 的任何错误一律 `return nil, err`**——包括 EISDIR 与非 `io.EOF`
  的短读；**绝不能**把读错误当成「文件尾」收尾。`pkg/run/subagent_test.go:6707
  TestSubagentViewQueueQuestionsAnswerFromTheLiveChannel`（断言在 `:6746`）把账本
  路径换成**目录**（`os.Mkdir(ledger, …)`）后要求 `agent.GetMerged` 返回 error：
  `os.Open(目录)` 与 `Seek(0, io.SeekEnd)` 都成功，只有 `ReadAt` 报错，所以这条
  错误传播是硬要求。
- 在 `data` 里找第一个 `'\n'`：找不到就整块并入 `carry` 继续往前读；找到则
  `carry = data[:cut]`（文件更靠前的半行），`data[cut+1:]` 按 `'\n'` 切开后
  **从最后一行往回**处理。
- 每行：`bytes.TrimSpace` → 空则跳过 → `json.Unmarshal` 失败则跳过 →
  `normalizeEntry` → `matchesQuery` → `seen[entryKey]` 去重 → 追加 →
  `!unbounded && len(out) >= limit` 就走收尾出口。
- `offset` 归零后，`carry` 就是文件第一行，按同样规则处理（空则跳过）。

**Verify**: `awk '/^func ListHistory/,/^}/' pkg/agent/subagent_history.go | grep -c "os.ReadFile"` → `0`
（`grep -c` 输出 `0` 时 exit code 是 1，别当失败）；
`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/agent ./pkg/run -count=1` → 两个包都 `ok`
（`pkg/agent` 现有 4 个账本测试与 `pkg/run` 整包必须原样绿）。

### Step 4: 尾部倒读的测试

在 `pkg/agent/subagent_history_test.go` 新增（改 `historyScanChunkBytes` 时用
`t.Cleanup` 还原）：

1. `TestListHistoryMatchesTheWholeFileReader` — 在测试文件里留一份今天实现的
   **逐字副本** `listHistoryWholeFile(workspaceRoot string, q Query)`，构造一份
   账本（含同一 task 的多行、多个 session、一行坏 JSON、末尾没有换行的半行），
   对若干 `Query`（按 session、按 parent run、按 task id、`Limit: 1/2/20/-1`）
   断言 `reflect.DeepEqual(ListHistory(…), listHistoryWholeFile(…))`。
2. `TestListHistoryScansBackwardsAcrossChunkBoundaries` — `historyScanChunkBytes = 64`，
   写 50 条 `Task` 文本足够长（单行 > 64 字节）的记录，断言最新 N 条的顺序正确，
   且 `Limit: -1` 时能拿到文件**第一行**那条（倒读到文件头）。
3. `TestListHistoryReadsOnlyTheTailWhenTheLimitIsMet` — `historyScanChunkBytes = 4096`，
   夹具写 ≥ 40 KiB（约 10 块、每行 ~1 KiB），用一个实现 `io.ReaderAt` 的计数
   包装器包住文件，调 `scanHistory(counter, size, Query{SessionID: …, Limit: 2})`，
   断言返回 2 条、`counter.bytes <= 2*4096` 且 `counter.reads <= 2`
   （**不要**用默认 1 MiB 分块配小夹具——那样整读也满足断言，等于空断言）。

**Verify**: `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/agent -run 'TestListHistory' -count=1 -v` → 4 个旧测试 + 3 个新测试全过。
**反证**：把 `scanHistory` 里的 `carry = data[:cut]` 临时改成 `carry = nil`（丢半行）
再跑第 2 个测试 → 必须红；改回来。

### Step 5: 账本的跨进程锁

账本文件是**同一个 `workspaceRoot` 下的所有进程共用**的
（`historyPath`，`subagent_history.go:95-97`），压缩要替换文件（写临时文件 +
`os.Rename`），所以追加与压缩必须互斥，否则「rename 前已 open、rename 后才
write」的追加会写进已被 unlink 的旧 inode 而**丢失记录**。

1. **所有平台中立的符号都声明在 `pkg/agent/subagent_history.go`**：
   `historyLockWait = 2 * time.Second`、`historyLockPoll = 20 * time.Millisecond`、
   `errHistoryLockBusy`、`errHistoryLockUnsupported`、以及 Step 3/6 的
   `historyScanChunkBytes` / `historyCompactMinBytes` / `historyCompactGrowth` /
   `historyCompactMemo`。（声明在 build-tag 文件里会让无 tag 的
   `subagent_history.go` / `subagent_history_test.go` 在 Windows 上编译不过。）
2. 两个 build-tag 文件**只**定义同一签名的函数：
   ```go
   func acquireHistoryLock(workspaceRoot string) (release func(), err error)
   ```
   - `pkg/agent/history_lock_unix.go`（`//go:build !windows`）：照
     `pkg/gateway/login_lock_unix.go` 的形状——
     `os.OpenFile(historyPath(workspaceRoot)+".lock", os.O_CREATE|os.O_RDWR, 0o644)`
     + `unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB)`，在 `historyLockWait` 内每
     `historyLockPoll` 重试一次，超时返回 `errHistoryLockBusy`；`release` 做
     `LOCK_UN` + `Close`。import 分组：标准库一组、空行、`golang.org/x/sys/unix` 一组。
   - `pkg/agent/history_lock_windows.go`（`//go:build windows`）：`acquireHistoryLock`
     **直接 `return nil, errHistoryLockUnsupported`**，不 import `x/sys/windows`；
     文件头注释写清「本机无法编译验证 Windows 代码；无锁即不压缩（见
     `CompactHistory`），Windows 只享受尾部倒读」。**不要**在这里写具名 mutex。
3. `AppendHistory`（`:99-125`）的顺序写死为：
   `MkdirAll` → `release, err := acquireHistoryLock(root)`（**err 非 nil 也继续**）
   → `OpenFile`/`Write` → `fi, statErr := f.Stat()`（**必须在 Close 之前**）
   → `f.Close()` → `if release != nil { release() }` → **release 之后**才
   `maybeCompactHistory(root, fi.Size())`（`maybeCompactHistory` 是函数末尾的显式
   语句，不要放进 `defer`）。
4. 取舍是「**有界等待**（2 s，超时即无锁追加）」对「无限等待」：宁可接受一次压缩
   窗口内的极小丢行概率，也不让子代理生命周期被锁无限阻塞（压缩持锁约
   0.2–0.5 s，远小于 2 s，超时路径极少触发）。**等锁本身不丢记录，无锁追加才
   可能丢**——所以无锁分支写完再做一次校验：把 `f.Stat()` 与
   `os.Stat(historyPath(root))` 用 `os.SameFile` 比对，不同（说明压缩已 rename，
   这一行写进了被 unlink 的旧 inode）就把同一行重新追加一次。这一步把窗口进一步
   收窄（不能完全消除：rename 发生在校验之后仍会丢），真正的保证是锁。

**Verify**: `gofmt -l pkg/agent` → 无输出；`CGO_ENABLED=1 go vet -tags fts5 ./pkg/agent` → 无输出；
`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/agent -count=1` → `ok`。

### Step 6: 按 key 去重压缩 + 自动触发

在 `pkg/agent/subagent_history.go` 新增导出函数 `CompactHistory(workspaceRoot string) error`：

1. 先 `os.Stat(historyPath(workspaceRoot))`：**文件不存在或不是普通文件（目录）
   → 直接返回 nil**（不要为一个空目录建锁文件）。
2. 取锁（busy → 直接返回 `errHistoryLockBusy`，**不记 memo**，下次追加立刻重试）。
3. 整读账本（`os.ReadFile`；压缩是低频操作，实测全量解析 3003 行 ≈ 0.1 s 量级），
   按行处理：
   - 能 `json.Unmarshal` 的行**先 `entry = normalizeEntry(entry)`，再用
     `entryKey(entry)` 算 key**——与 `ListHistory`（`:161`→`:165`）逐字一致。
   - **每个 key 只保留最后一次出现的那一行**；但若同一个 key 的多行在
     `SessionID` / `ParentRunID` / `TaskID` / `RunID` 上出现不一致，**这些行全部
     保留**（`ListHistory` 是先 `matchesQuery` 再进 `seen`，按 `ParentRunID`
     查时旧行可能是唯一命中——宁可多留，绝不让读者少返回一行）。
   - 不能解析的行**原样保留**（不销毁任何取证信息），并保证输出每行都以 `'\n'`
     结尾（顺带修掉「崩溃留下的半行会把下一次追加吞成一行坏 JSON」这个既有隐患）。
4. 若 `len(kept) == len(lines)`（没有可删的）→ 不写文件。
5. 若压缩后体积 ≥ 原体积的 80%（省不到 20%）→ 不写文件。
6. 否则写同目录临时文件（`os.CreateTemp(dir, "subagent-history.jsonl.compact-*")`
   → `Write` → `Sync()` → `Close()` → `os.Chmod(tmp, orig.Mode().Perm())`
   **保持压缩前的权限**，不要硬编码 0644），再
   `os.Rename(tmp, historyPath(workspaceRoot))`（原子替换；读侧要么看到旧文件
   要么看到新文件，不会读到半截）。出错时删掉临时文件并返回 error。
7. **无论写不写**，只有在真正读完文件之后才把「本次看到的体积」记进包级
   `historyCompactMemo`（`sync.Map`：root → int64）。

触发（Step 5 第 3 条已经把它放在 `AppendHistory` 的末尾）：

```go
func maybeCompactHistory(workspaceRoot string, size int64) {
	if size < historyCompactMinBytes { return }              // 16 << 20
	if last, ok := historyCompactMemo.Load(workspaceRoot); ok && size < last.(int64)*historyCompactGrowth { return } // 2
	_ = CompactHistory(workspaceRoot)                          // 锁忙/出错：下次追加再试
}
```

`historyCompactMinBytes` / `historyCompactGrowth` 用包级变量（测试要临时改小）。
效果：现有 56.4 MB 账本会在**下一次追加**时被压到约 25.0 MB（一次性 ≈ 0.2–0.5 s，
发生在某个子代理生命周期的那次写上），之后要再翻一倍才再压。

**Verify**: `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/agent -count=1` → `ok`。

### Step 7: 压缩的测试

在 `pkg/agent/subagent_history_test.go` 新增（**不要**新建 `*_lock_test.go`）：

1. `TestCompactHistoryKeepsTheLastRowOfEveryKey` — 同一 task 追加 3 行（running →
   running → ok，Output 不同），压缩后文件里只剩最后那一行；不同 key 的行全部
   保留且**相对顺序不变**；文件权限与压缩前 `os.Stat` 的 `Mode().Perm()` 相同
   （不要硬编码 0644）。
2. `TestCompactHistoryIsLosslessForReaders` — 压缩前后对同一批 `Query` 调
   `ListHistory`，结果 `reflect.DeepEqual`（含 `Limit: -1`、按 `ParentRunID`
   的查询）。
3. `TestCompactHistoryKeepsRowsThatDisagreeOnScope` — 同一个 `TaskID` 的两行
   `ParentRunID` 不同：压缩后两行都在，且按各自 `ParentRunID` 查都能查到。
4. `TestCompactHistoryPreservesUnparseableLines` — 塞一行坏 JSON，压缩后它仍在，
   且它后面新追加的行仍能被 `ListHistory` 读到（不被吞）。
5. `TestCompactHistorySkipsWhenNothingIsGained` — 只有唯一 key 的账本：文件
   内容与权限都不变。
6. `TestCompactHistoryOnAMissingLedgerDoesNothing` — 账本不存在 / 路径是目录：
   返回 nil 且不创建锁文件。
7. `TestAppendHistoryAppendsWhileTheLockIsHeld` — 另一个 goroutine 先持锁（或把
   `historyLockWait` 临时设为 50ms 并让锁被占用），断言 `AppendHistory` 在超时后
   **仍然**把行写进去了（不丢记录、不无限等）。
8. `TestMaybeCompactHistoryTriggersOnGrowth` — 临时把 `historyCompactMinBytes`
   改到几百字节、`historyCompactGrowth` 保持 2；夹具必须**能省掉 >20%**（同一
   key 追加 3–4 行、每行 `Output` ≥ 1 KiB），否则「被压」断言落空。断言：超阈值
   后账本被压；紧接着再追加不触发（memo 生效）；体积翻倍后才再压。

**Verify**: `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/agent -run 'TestCompactHistory\|TestAppendHistory\|TestMaybeCompact' -count=1 -v` → 全过。
**反证**：把 Step 6 第 3 条改成「保留每个 key 的**第一**行」，`TestCompactHistoryIsLosslessForReaders` 必须红；改回来。

### Step 8: 全量门禁

**Verify**（逐条）:
- `gofmt -l cmd pkg third_party plugins` → 无输出
- `CGO_ENABLED=1 go vet -tags fts5 ./pkg/agent ./pkg/run` → 无输出
- `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/agent ./pkg/run -count=1` → 两个包 `ok`
- `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1` → 不出现 Step 0 清单之外的失败测试名
- `git status --porcelain -- pkg/agent pkg/run` → 只有 Scope 里那 6 个文件

## Test plan

- `pkg/run/peer_tools_test.go`：改夹具 `running`（补 registry Start）+ 改 4 个既有
  测试 + 新增 `TestPeerListOmitsSubagentsThatTakeNoMessage`（覆盖：finished 不出现、
  idle 不出现、running 出现且字段正确、空名单带 note）。结构照
  `TestPeerListNamesTheAgentsOneCanMessage`。
- `pkg/agent/subagent_history_test.go`：新增 3 个读侧测试（与整读实现等价、跨块
  边界、只读尾部）+ 8 个压缩/锁/触发测试。结构照
  `TestListHistoryFiltersAndCollapsesLatestRecords`。
- 不新增前端/TUI 测试：JSON 形状未变。

## Done criteria

ALL 必须成立：

- [ ] `gofmt -l cmd pkg third_party plugins` 无输出
- [ ] `CGO_ENABLED=1 go vet -tags fts5 ./pkg/agent ./pkg/run` 无输出、exit 0
- [ ] `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/agent ./pkg/run -count=1` 两个包 `ok`
- [ ] `pkg/architecture` 不出现 Step 0 失败清单之外的失败测试名（清单变小算通过）
- [ ] `grep -n "agent.ListMerged" pkg/run/peer_tools.go` 无输出
- [ ] `awk '/^func ListHistory/,/^}/' pkg/agent/subagent_history.go | grep -c "os.ReadFile"` → `0`（`ListHistory` 不再整读；`CompactHistory` 低频整读是允许的）
- [ ] `grep -rn "historyPath(" --include=*.go pkg` 只命中 `pkg/agent/subagent_history.go`、`pkg/agent/history_lock_unix.go`、`pkg/agent/history_lock_windows.go` 与 `pkg/agent/subagent_history_test.go`
- [ ] `ls pkg/agent | grep -c "_lock_test.go"` → `0`（锁测试在 `subagent_history_test.go` 里）
- [ ] 新测试存在且通过：`TestPeerListOmitsSubagentsThatTakeNoMessage`、
      `TestListHistoryMatchesTheWholeFileReader`、
      `TestListHistoryScansBackwardsAcrossChunkBoundaries`、
      `TestListHistoryReadsOnlyTheTailWhenTheLimitIsMet`、
      `TestCompactHistoryKeepsTheLastRowOfEveryKey`、
      `TestCompactHistoryIsLosslessForReaders`、
      `TestCompactHistoryKeepsRowsThatDisagreeOnScope`、
      `TestCompactHistoryPreservesUnparseableLines`、
      `TestCompactHistorySkipsWhenNothingIsGained`、
      `TestCompactHistoryOnAMissingLedgerDoesNothing`、
      `TestAppendHistoryAppendsWhileTheLockIsHeld`、
      `TestMaybeCompactHistoryTriggersOnGrowth`
- [ ] `git status --porcelain -- pkg/agent pkg/run` 只有 Scope 列出的 6 个文件
- [ ] 没有 commit / push / 合并（除非 owner 另行指示）

## STOP conditions

停下并上报，不要自行发挥：

- 「Current state」的摘录与磁盘上的代码对不上（基线漂移）。
- Step 1 的不变量被打破：出现新的 `setRunning` 调用点，或某条执行路径没有
  `RegistryFor(...).Start`（用 `grep -n "setRunning(\|RegistryFor(.*)\.Start(" pkg/run/subagent.go`
  复核）——那样「只读 live registry」会漏掉一个真能发消息的子代理。
- 出现 `ListHistory` 之外的账本文件读者（`grep -rn "subagent-history" --include=*.go pkg cmd scripts`
  复核）。**已知的非读者、不必 STOP**：`pkg/gateway/api_extra.go:216` 的路由字符串
  `/:id/subagent-history`（handler 在 `:4166`，走 `turn.SubagentHistoryQuery` →
  `agent.ListMerged`）、`pkg/run/subagent_test.go` 里对账本路径的测试断言。
- `ListHistory` 的语义不得不变才能让测试过（等价性测试红）——那说明压缩或倒读
  写错了，不要改读者语义来迁就。
- `pkg/agent` 需要新增 `pkg/...` import，或 `pkg/architecture` 出现 Step 0 清单之外的
  失败名——不要手改 `graph.json`。
- 任何一步的验证连续两次失败。
- 修复看起来需要动 Scope 之外的文件。

## Maintenance notes

- `peer_list` 从此**不读磁盘**；`subagent_list` / `subagent_status` /
  `subagent_wait` / `subagent_continue` / web roster 仍读账本（走尾部倒读）。
- 压缩是自动的（`AppendHistory` 触发，≥16 MiB 起、相对上次体积翻倍才再压）。
  **Windows 上不压缩**（锁返回 `errHistoryLockUnsupported`）：Windows 用户只拿到
  尾部倒读的收益；要补 Windows 压缩，得先补一个能验证的 Windows 锁（照
  `pkg/gateway/login_lock_windows.go` 的具名 mutex），这是本计划明确推迟的
  follow-up。
- 压缩只保留每个 key 最后一次追加的行——这正是 `ListHistory` 今天唯一会返回的
  行（scope 字段不一致的行例外，见 Step 6）。**将来若需要「某个子代理的执行
  过程」这类历史，必须先改账本格式**（迁 SQLite 那期），不能指望这个文件还有旧行。
- 锁文件 `<state>/subagent-history.jsonl.lock` 会长期存在（0 字节），删掉无害；
  压缩的临时文件 `subagent-history.jsonl.compact-*` 在进程被强杀时可能残留，同样无害。
- 与 plan 002 的记录并列阅读：那里写过「迁库前给账本加缓存/索引是白做」；
  owner 2026-12-06 裁决本期做尾部倒读＋去重压缩（无缓存、无索引 sidecar）。
- 真机未验（owner 裁决）。以后若改 peer_list 卡片的**渲染**，按
  `.forebrain/skills/run-forebrain/SKILL.md` 的真机流程走。
- reviewer 该盯的四处：① `scanHistory` 的 `carry` 拼接（跨块半行）与读错误传播；
  ② 压缩的「先 `normalizeEntry` 再 `entryKey`」＋「scope 不一致就全留」；
  ③ `AppendHistory` 的顺序（Stat 在 Close 前、release 之后才触发压缩）与
  「取锁失败仍追加」；④ 新文件名只有 2 个下划线、锁测试不新建 `*_lock_test.go`。

## Implementation Status（2026-12-06）

- **执行**：worktree `.worktrees/exec-448-peer-list-ledger`（分支同名，起点 dev `58433926`），
  Step 0–8 全部通过；改动**未提交**（owner 常设规则：用户手动提交），HEAD 仍 `58433926`，
  `git stash list` 空。
- **改动**：`pkg/agent/subagent_history.go`（尾部倒读 `scanHistory`、导出 `CompactHistory`、
  `maybeCompactHistory` 触发、`AppendHistory` 取锁＋无锁分支 `os.SameFile` 校验重放）、
  新建 `pkg/agent/history_lock_unix.go` / `history_lock_windows.go`、
  `pkg/agent/subagent_history_test.go`（11 个新测试）、`pkg/run/peer_tools.go`
  （`peer_list` 只读 live registry、只留 running）、`pkg/run/peer_tools_test.go`
  （夹具 `running` 补 registry handle、4 个测试改期望、新增 1 个）。
- **评审（只读，主会话亲跑）**：`gofmt -l cmd pkg third_party plugins` 空；
  `go vet -tags fts5 ./pkg/agent ./pkg/run` 空；`./pkg/agent` `ok 2.020s`、
  `./pkg/run` `ok 57.727s`。`pkg/architecture` 失败名与基线一致
  （`TestPackageShape` / `TestEveryPackageHasDocGo` /
  `TestPackagesStayUnderThirtyProductionFiles` / `TestTestFilesCorrespondToProductionFiles`
  ＋ worktree 缺 `pkg/gateway/dist` 造成的 `TestWebBuildLoadsNoExternalAsset`），
  其中 `TestTestFilesCorrespondToProductionFiles` 的 6 条明细仍是既有文件、不含本次新增；
  `TestFileNamesHaveAtMostTwoUnderscores` 与 `TestImportsAreGroupedStdlibFirst` PASS。
- **三条反证（`go test -overlay`，不改工作区）**：删 `status != "running"` 过滤 →
  `TestPeerListOmitsSubagentsThatTakeNoMessage` 红（列出 busy/idle/done 三行）；
  `carry = nil` → `TestListHistoryScansBackwardsAcrossChunkBoundaries` 红（`records = 0`）；
  压缩改成保留每个 key 的第一行 → `TestCompactHistoryIsLosslessForReaders` 红。
- **真实账本探针（`-overlay` 注入临时测试，只读）**：尾部倒读与整读实现
  `reflect.DeepEqual`，20 行 **9.6 ms**；在**复制件**上 `CompactHistory`
  56,604,628 → **25,087,596 B（44%）**、耗时 338 ms、权限不变；压缩前后
  `Limit:20` / `Limit:-1`（1279 行）/ 按 session 三种查询结果 `DeepEqual`。
- **偏差（已核实接受）**：① 新测试里 finished/idle 行也起了 live handle——否则
  `peer_list` 已不读盘，删掉过滤仍是绿，反证要求它必须红；② Step 5 的 Verify 与
  Step 6 一起落地（`maybeCompactHistory` 依赖 `CompactHistory`）；③ Step 4 的
  `-run TestListHistory` 实跑是 1 旧 + 3 新（计划写 4 旧 + 3 新，其余 3 个旧账本
  测试由整包运行覆盖）；④ worktree 缺 `pkg/gateway/dist` 使架构门禁多一条
  `TestWebBuildLoadsNoExternalAsset`，主树有 `dist`，与本次改动无关。
- **未验证**：Windows 那一半（`history_lock_windows.go`）本机无法编译
  （`CGO_ENABLED=0 GOOS=windows go build ./pkg/agent` 因
  `github.com/daulet/tokenizers` 的 build constraints 失败），仅过 `gofmt`；
  Windows 因此不压缩。
- **worktree 保留**至 owner 确认结果为最终态，再按其指示提交／合并／清理。
