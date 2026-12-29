# Plan 606: 修复 TurnMemoryReads 全局记忆路径丢 `global/` 前缀与跨作用域同名去重（F07）

- **Generated and delivered by**: qoqo/DeepSeek-Flash@max
- **Review rounds**: 1
- **Last review conclusion**: APPROVE

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving on. If
> anything in the "STOP conditions" section occurs, stop and report — do not
> improvise. Do not edit `plans/README.md` or this plan file (the reviewer
> maintains their status).
>
> **Drift check (run first)**: `git status --porcelain -- pkg/memory/turn_reads.go pkg/memory/turn_reads_test.go`
> and read `pkg/memory/turn_reads.go` + `pkg/memory/turn_reads_test.go` against
> `Current state` below (line numbers may move; the quoted function bodies and
> comments must match). A clean worktree cut from `7d193fea` lacking the main
> tree's uncommitted Excerpt fix (`pkg/memory/recall.go` / `pkg/tui` /
> `frontend`) is **expected** — this plan touches neither `excerptOf` nor any of
> those files. Content mismatch → STOP 1.

## Status

- **Priority**: P1
- **Effort**: S
- **Risk**: LOW（只改 `TurnMemoryReads` 的返回值拼写与去重键，不改收集器口径、不写库、不迁数据；回滚 = 回退提交）
- **Depends on**: none
- **Category**: bug
- **Planned at**: commit `7d193fea`（dev，2026-12-28）

## Owner decisions（本计划已定死的契约，不给执行器留二选一）

1. **模型可见路径口径**：`pkg/memory/instruction.go` 给模型的规则写明全局记忆用 `global/` 前缀寻址、裸 `MEMORY.md` 指项目记忆。`TurnMemoryReads` 返回的必须是**模型可见路径**：global 条目带 `global/` 前缀（如 `global/MEMORY.md`、`global/extensions/ad_hoc/notes/<file>.md`），项目条目保持记忆根相对路径（如 `MEMORY.md`）。
2. **不改 `NormalizeMemoryPath` / 收集器的内部约定**：`RecalledEntry.Scope`（`"project"` / `"global"`）与 `RecalledEntry.Path`（**不带** `global/` 的根相对裸路径，例如 `MEMORY.md`）是既有测试（`pkg/memory/recall_test.go:260`）钉死的内部事实，**不要改** `pkg/memory/recall.go`。`global/` 前缀只在 `TurnMemoryReads` 组装返回值时按 `seed.entry.Scope` 拼上。
3. **不改调用方**：`pkg/run/citation_reminder.go:125` 把 `TurnMemoryReads` 的返回值原样拼进提醒文本，返回值改对后调用方自动正确；`pkg/run/citation_reminder.go` 不在本计划 In scope，不要改。

## Why this matters

记忆引用提醒（`pkg/run/citation_reminder.go`）在作答前会把本回合读过的记忆文件路径列给模型看，并要求模型用 `report_memory_citations` 引用「该文件的模型可见路径」。现状下 `TurnMemoryReads` 返回的是**不带 `global/` 的裸路径**，并且按裸路径跨作用域去重：同一回合既读了全局 `global/MEMORY.md` 又读了项目 `MEMORY.md` 时，返回值只剩一条 `MEMORY.md`（先读的那个赢），模型既拿不到全局文件的正确路径，也不知道自己还漏引了另一个作用域的同名文件；模型按提醒里的 `MEMORY.md` 去引用，会把全局那次的引用记到项目文件上，`cited` 面板失真。

## Root cause and evidence（发现编号 F07）

**因果链（逐环源码，基线 `7d193fea`）**

1. `pkg/memory/recall.go:789` `recordOfToolCall` 把本回合的工具调用转成 `recalledSeed`：`memories_read` → `recordMemoryRead`（`:829`，对结果 JSON 的 `path` 调 `NormalizeMemoryPath`），`memories_search` → `recordMemorySearch`（`:854`，对 `matches[].path` 调 `NormalizeMemoryPath`），`read_file` → `recordFileRead`（`:882`），`shell` → `recordShellGrep`（`:900`）。
2. `NormalizeMemoryPath`（`pkg/memory/recall.go:229`）剥掉 `global/` 别名：`resolveMemoryPath`（`:240`）在 `:270-275` 把 `global/MEMORY.md` 归一为 `ScopeGlobal` + 根相对裸路径 `MEMORY.md`（`recall_test.go:260` 的向量 `{"global prefix", "global/MEMORY.md", ScopeGlobal, "MEMORY.md", true}` 钉死了这条约定）。`seed()`（`recall.go:806`）把 `Scope: string(scope)`、`Path: path` 写进 `seed.entry`。所以对 `TurnMemoryReads` 来说，**全局与项目的 `MEMORY.md` 的 `entry.Path` 都是 `"MEMORY.md"`，唯一区分是 `entry.Scope`**（`"global"` / `"project"`）。
3. `pkg/memory/turn_reads.go:47-53` 的 `(*RecallCollector).TurnMemoryReads` 用 `seen := make(map[string]bool)` 以 `seed.entry.Path` 单独作去重键，并把 `seed.entry.Path` 原样 `append` 进 `paths`：**去重跨作用域合并、输出不带 `global/`**。
4. 调用方 `pkg/run/citation_reminder.go:125` 拿到 `paths` 后交给 `memoryCitationReminderText`（`:26-40`），后者在 `:37` 原样 `strings.Join(listed, ", ")` 进 `"this turn you read memory files (...)"`，并要求模型按「that file's model-visible path」引用。`pkg/memory/instruction.go:88` 给模型的规则却是「prefix `global/` for the global scope」，裸 `MEMORY.md` 指项目记忆。提醒因此给出了**模型无法据此引用全局文件**的路径，还吞掉了同名的另一个作用域文件。

**复现（主控在基线树已实跑；本计划 Step 1 的红态回放是同一复现的机械版）**

同一回合先 `memories_read` `global/MEMORY.md`（结果 JSON `path` 为 `global/MEMORY.md`）、再 `memories_read` `MEMORY.md`：`TurnMemoryReads` 只返回 `["MEMORY.md"]`（全局那次被吞，且留下的路径没有 `global/`）；期望 `["global/MEMORY.md", "MEMORY.md"]`。

**竞争解释与排除**：`NormalizeMemoryPath` 自身对吗？——它按 `resolveMemoryPath` 已经正确给出 `ScopeGlobal` + `MEMORY.md`（`recall_test.go:260` 绿），错在调用方把 `Scope` 丢了。调用方拼错？——`citation_reminder.go:125` 只是把返回值原样拼接，路径文本来自 `TurnMemoryReads`。`recordOfToolCall` 的 `memories_list` 排除/去重？——`turn_reads_test.go` 既有用例已钉住 `memories_list` 不返回，问题只在 `turn_reads.go` 的两行。

## Current state

目标文件角色：`pkg/memory/turn_reads.go` 是「本回合读过哪些记忆」的唯一入口（`package memory`，可直接用包内常量 `RecallScopeGlobal`），只调收集器的 `recordOfToolCall`、不复制任何口径；`pkg/memory/turn_reads_test.go` 是它的三个既有用例。

- `pkg/memory/turn_reads.go:10-24`（逐字，注释里现在的路径口径写成 `normalized model-visible paths`）：
  ```go
  // TurnMemoryReads returns the memory paths one turn's tool calls showed the
  // model, by the collector's own rules (recordOfToolCall): a memories_read
  // result, a memories_search match window, a read_file inside a memory root, or
  // a shell grep whose shown hits land in one. memories_list shows paths rather
  // than content and is not a read. Paths are the normalized model-visible
  // paths, deduped in first-seen order.
  //
  // The derivation is the collector's, not a second copy of it: the same seeds
  // the recall view records as looked-up entries are the ones reported here, so
  // a turn this says read MEMORY.md is exactly a turn the view shows MEMORY.md as
  // recalled. The request path may call this once per request; it reaches the
  // store at most once (recordFileRead and recordShellGrep resolve a relative
  // path through the session's own working directory, cached in cwds and
  // swallowed on error). It reads no message rows, calls nothing else on the
  // store and writes nothing.
  ```
- `pkg/memory/turn_reads.go:25-57` 函数本体（逐字，`seen` 只按 `Path` 去重）：
  ```go
  func (c *RecallCollector) TurnMemoryReads(ctx context.Context, sessionID, projectKey string, msgs []llm.Message) []string {
  	if c == nil || len(msgs) == 0 {
  		return nil
  	}
  	results := make(map[string]string)
  	for _, m := range msgs {
  		if m.Role != llm.RoleTool || strings.TrimSpace(m.ToolCallID) == "" {
  			continue
  		}
  		if text := llm.TextContent(m.Parts...); text != "" {
  			results[m.ToolCallID] = text
  		}
  	}
  	node := sessionNode{id: strings.TrimSpace(sessionID), role: RecallRoleMain}
  	cwds := make(map[string]*sessionDir)
  	seen := make(map[string]bool)
  	var paths []string
  	for _, m := range msgs {
  		if m.Role != llm.RoleAssistant {
  			continue
  		}
  		for _, call := range m.ToolCalls {
  			for _, seed := range c.recordOfToolCall(ctx, node, projectKey, RecallAgentMain, call, results[call.ID], 0, cwds) {
  				if seed.entry.Path == "" || seen[seed.entry.Path] {
  					continue
  				}
  				seen[seed.entry.Path] = true
  				paths = append(paths, seed.entry.Path)
  			}
  		}
  	}
  	return paths
  }
  ```
- 类型核对（已实读）：`RecalledEntry.Scope` 是 `string`（`pkg/memory/recall.go:59`）；`seed()` 赋 `string(scope)`，其中 `scope` 是 `ScopeKind`（`pkg/memory/scope.go:21-30` 的 `ScopeGlobal ScopeKind = "global"` / `ScopeProject ScopeKind = "project"`）；而 `RecallScopeGlobal` 是**无类型字符串常量** `"global"`（`pkg/memory/recall.go:129`，与 `RecallScopeProject = "project"` 成对）。因此 `seed.entry.Scope == RecallScopeGlobal` 直接合法、无需转换；不要拿 `ScopeGlobal`（`ScopeKind` 类型）直接比 `string`。
- `pkg/memory/turn_reads_test.go:45-59`（现有 `TestTurnMemoryReadsFromSearchAndFileTools` 里**钉住了旧错误输出**的一行，本计划必须把它改成新契约）：
  ```go
  	searchResult, err := json.Marshal(SearchResponse{Queries: []string{"rule"}, Matches: []SearchMatch{
  		{Path: "extensions/ad_hoc/notes/n1.md", MatchLineNumber: 2, ContentStartLineNumber: 1, Content: "one\ntwo\nthree"},
  		{Path: "global/MEMORY.md", MatchLineNumber: 1, ContentStartLineNumber: 1, Content: "global line"},
  	}})
  ```
  与
  ```go
  	if len(paths) != 2 || paths[0] != "extensions/ad_hoc/notes/n1.md" || paths[1] != "MEMORY.md" {
  		t.Fatalf("search paths = %v, want both matched files in hit order", paths)
  	}
  ```
  第二处 fixture 的 `matches[].path` 是 `global/MEMORY.md`（全局），旧断言 `paths[1] != "MEMORY.md"` 钉的正是「全局被剥成裸路径」的缺陷输出；修后应为 `global/MEMORY.md`。
- `pkg/memory/turn_reads_test.go:89-133` 的 `TestTurnMemoryReadsDedupesAndSkipsNonReads` 只断言项目路径 `MEMORY.md` 的去重、`memories_list` 不算读、无工具调用返回空、根外文件不算读——这些行为本计划**全部保持**。
- 既有测试夹具（实读，不改）：`turn_reads_test.go:12` `func turnMsgs(calls []llm.Message, results []llm.Message) []llm.Message`；`recall_test.go:20` `func newRecallFixture(t *testing.T) (context.Context, *state.SessionStore, *RecallCollector, string)`（返回已有 `s-main` 会话、项目根建好、`projectKey`）；`recall_test.go:82` `func assistantWithCall(t *testing.T, name, arguments, callID string) llm.Message`；`recall_test.go:89` `func toolResult(t *testing.T, callID, text string) llm.Message`；`turn_reads_test.go` 现有 import 只有 `encoding/json`、`testing`、`llm`（新测试只用这三者，**不需要改 import**）。
- 项目约定：`gofmt` 必须干净；Conventional Commits；测试文件函数名不得含多余下划线；文案不用中点 `·`、不暴露内部字段；跨平台路径在 Go 侧统一用 slash（`filepath.ToSlash` 已是本包惯例，本计划不引入任何路径拼接、无 Windows 差异）。

## Commands you will need

在 worktree 根目录执行；先 `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"`（若派发方已给等价环境按派发方为准），所有 `go test` 带 `CGO_ENABLED=1`、`-tags fts5`、`-count=1`、`FOREBRAIN_HOME="$(mktemp -d)"`。

| Purpose | Command | Expected on success |
|---|---|---|
| gofmt | `gofmt -l pkg/memory` | 无输出 |
| vet | `CGO_ENABLED=1 go vet -tags fts5 ./pkg/memory` | exit 0，无输出 |
| 焦点测试（5 个 TurnMemoryReads 用例） | 下方代码块第 1 条 | exit 0，`--- PASS:` 恰 5 行（含 2 个新测试），且 `no tests to run` 0 行 |
| 红态验证（Step 1 后） | 下方代码块第 2 条 | exit 非 0，`--- FAIL:` 恰 3 行（见 Step 1），`no tests to run` 0 行 |
| 回归（受影响包） | 下方代码块第 3 条 | exit 0，包结果 `ok` |
| 架构门禁 | 下方代码块第 4 条 | exit 0 |

```bash
# 1) 焦点测试：既有 3 个 + 新增 2 个
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory -run '^TestTurnMemoryReadsFromMemoriesRead$|^TestTurnMemoryReadsFromSearchAndFileTools$|^TestTurnMemoryReadsDedupesAndSkipsNonReads$|^TestTurnMemoryReadsGlobalPathsCarryPrefix$|^TestTurnMemoryReadsDedupesPerScopeNotPerPath$' -count=1 -v > /tmp/turn_reads_focus.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/turn_reads_focus.log; grep -c '^--- FAIL:' /tmp/turn_reads_focus.log; grep -c 'no tests to run' /tmp/turn_reads_focus.log

# 2) 红态（Step 1 测试已就位、生产尚未修）：3 个用例应 FAIL
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory -run '^TestTurnMemoryReadsFromSearchAndFileTools$|^TestTurnMemoryReadsGlobalPathsCarryPrefix$|^TestTurnMemoryReadsDedupesPerScopeNotPerPath$' -count=1 -v > /tmp/turn_reads_red.log 2>&1; echo "exit=$?"; grep -c '^--- FAIL:' /tmp/turn_reads_red.log; grep -c 'no tests to run' /tmp/turn_reads_red.log

# 3) 回归全包
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory -count=1

# 4) 架构门禁
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1
```

`pkg/architecture` 说明：`TestWebBuildLoadsNoExternalAsset` 扫描 `pkg/gateway/dist` 下的构建产物。worktree 若 `pkg/gateway/dist` 只有被跟踪的 `.gitkeep`（没有前端构建产物），该条会以 `no documents were read under .../pkg/gateway/dist` 失败——这是产物缺失的树的环境现象，与本计划改动无关；按派发方要求从主检出复制产物后再跑（`cp -R "${MAIN_CHECKOUT}/pkg/gateway/dist/." pkg/gateway/dist/`），或如实记录该条因 dist 未构建失败、其余全绿。不要改测试、不要改 `pkg/gateway`。

## Scope

**In scope**（只许修改这些文件）：
- `pkg/memory/turn_reads.go`
- `pkg/memory/turn_reads_test.go`

**Out of scope**（不要碰）：
- `plans/README.md` 与本计划文件（由 reviewer 维护）。
- `pkg/memory/recall.go` / `pkg/memory/recall_test.go`（兄弟计划 605 负责召回归一与 `NormalizeMemoryPath` 的 `..` 归一；兄弟计划 618 负责 grep 信封；本计划**不改** `NormalizeMemoryPath` 的返回约定，也不碰 `recordOfToolCall` / `recordMemoryRead` / `recordMemorySearch` / `recordFileRead` / `recordShellGrep`）。本计划的测试只用 `memories_read` 夹具，不依赖 shell grep 信封行为。
- `pkg/run/citation_reminder.go` / `pkg/run/citation_reminder_test.go`（调用方直接消费 `paths`，无需改动即自动正确）。
- `pkg/memory/instruction.go`（`global/` 规则文案不动）、`pkg/tui/**`、`frontend/**`、`editors/**`（三端展示）。

## Git workflow

在派发方提供的 worktree（形如 `.worktrees/<name>`）内工作，不要自己创建 worktree。按逻辑单元提交（Conventional Commits，例如 `fix(memory): keep global/ prefix and per-scope dedupe in TurnMemoryReads`），提交用 `git commit -s`（DCO）并带 footer `Executed-by: <你的 UI footer 模型显示名>@<effort>`（必须能通过 `scripts/check-commit-message.sh` 与 `Executed-by` 格式规则）。**永不 push、永不 merge 到用户分支**。若派发简报要求留工作区不提交则按简报执行。

## Steps

### Step 0: 核实基线与漂移检查（不改代码）

在 worktree 根执行：

```bash
git status --porcelain -- pkg/memory/turn_reads.go pkg/memory/turn_reads_test.go
grep -c 'seen\[seed.entry.Path\]' pkg/memory/turn_reads.go
grep -c 'paths = append(paths, seed.entry.Path)' pkg/memory/turn_reads.go
grep -c 'seed.entry.Scope' pkg/memory/turn_reads.go
grep -n 'paths\[1\] != "MEMORY.md"' pkg/memory/turn_reads_test.go
grep -c '^func TestTurnMemoryReads' pkg/memory/turn_reads_test.go
grep -rnE 'TestTurnMemoryReadsGlobalPathsCarryPrefix|TestTurnMemoryReadsDedupesPerScopeNotPerPath' pkg/ | wc -l
```

在基线 `7d193fea` 实跑过的期望输出：
- `git status --porcelain -- pkg/memory/turn_reads.go pkg/memory/turn_reads_test.go` → 无输出（干净）。
- `grep -c 'seen\[seed.entry.Path\]'` → `2`（`:48` 判断 + `:51` 置位）。
- `grep -c 'paths = append(paths, seed.entry.Path)'` → `1`。
- `grep -c 'seed.entry.Scope'` → `0`。
- 第 5 条 → 恰 1 行：`57:	if len(paths) != 2 || paths[0] != "extensions/ad_hoc/notes/n1.md" || paths[1] != "MEMORY.md" {`（行号可能漂移，内容必须一致）。
- `grep -c '^func TestTurnMemoryReads'` → `3`。
- 最后一条 → `0`（新测试名全仓无重名）。
- 再核对 `pkg/memory/turn_reads.go` 的注释与函数体与 `Current state` 摘录一致（内容不符 → STOP 1）。

### Step 1: 新增回归测试并修正旧断言（此步不改生产代码，必须先红）

两个 EDIT 块，均只改 `pkg/memory/turn_reads_test.go`：

**块 1** —— 把既有 `TestTurnMemoryReadsFromSearchAndFileTools` 里钉住旧错误输出的一行改为新契约（这是**修正缺陷断言**，不是放宽断言：fixture 的匹配项本来就是 `global/MEMORY.md`，旧断言期望被剥掉前缀的 `MEMORY.md`，与修复后的模型可见路径语义相悖）：

<!-- EDIT pkg/memory/turn_reads_test.go -->
Find:
```go
	if len(paths) != 2 || paths[0] != "extensions/ad_hoc/notes/n1.md" || paths[1] != "MEMORY.md" {
		t.Fatalf("search paths = %v, want both matched files in hit order", paths)
	}
```
Replace:
```go
	if len(paths) != 2 || paths[0] != "extensions/ad_hoc/notes/n1.md" || paths[1] != "global/MEMORY.md" {
		t.Fatalf("search paths = %v, want both matched files in hit order", paths)
	}
```

**块 2** —— 在 `turn_reads_test.go` 末尾追加两个新测试（`Find` 锚在最后一条既有测试的结尾，全文唯一）。第一个钉「全局条目带 `global/` 前缀、项目条目保持根相对、保序」；第二个钉「同一路径重复读仍只一条、跨作用域同名不合并、nil 消息返回 nil」：

<!-- EDIT pkg/memory/turn_reads_test.go -->
Find:
```go
	if paths := collector.TurnMemoryReads(ctx, "s-main", projectKey, msgs); len(paths) != 0 {
		t.Fatalf("a file outside the memory roots is not a memory read: %v", paths)
	}
}
```
Replace:
```go
	if paths := collector.TurnMemoryReads(ctx, "s-main", projectKey, msgs); len(paths) != 0 {
		t.Fatalf("a file outside the memory roots is not a memory read: %v", paths)
	}
}

// TestTurnMemoryReadsGlobalPathsCarryPrefix pins the model-visible spelling:
// a global entry keeps the "global/" prefix the memories_* tools and the
// instruction address it by, a project entry stays memories-root-relative, and
// the order is the order the reads appeared in.
func TestTurnMemoryReadsGlobalPathsCarryPrefix(t *testing.T) {
	ctx, _, collector, projectKey := newRecallFixture(t)
	globalCore, err := json.Marshal(ReadResponse{Path: "global/MEMORY.md", StartLineNumber: 1, Content: "global rule\nsecond line"})
	if err != nil {
		t.Fatal(err)
	}
	projectNote, err := json.Marshal(ReadResponse{Path: "extensions/ad_hoc/notes/n1.md", StartLineNumber: 1, Content: "project note"})
	if err != nil {
		t.Fatal(err)
	}
	globalNote, err := json.Marshal(ReadResponse{Path: "global/extensions/ad_hoc/notes/g1.md", StartLineNumber: 1, Content: "global note"})
	if err != nil {
		t.Fatal(err)
	}
	msgs := turnMsgs(
		[]llm.Message{
			assistantWithCall(t, "memories_read", `{"path":"global/MEMORY.md"}`, "c1"),
			assistantWithCall(t, "memories_read", `{"path":"extensions/ad_hoc/notes/n1.md"}`, "c2"),
			assistantWithCall(t, "memories_read", `{"path":"global/extensions/ad_hoc/notes/g1.md"}`, "c3"),
		},
		[]llm.Message{toolResult(t, "c1", string(globalCore)), toolResult(t, "c2", string(projectNote)), toolResult(t, "c3", string(globalNote))},
	)
	paths := collector.TurnMemoryReads(ctx, "s-main", projectKey, msgs)
	want := []string{"global/MEMORY.md", "extensions/ad_hoc/notes/n1.md", "global/extensions/ad_hoc/notes/g1.md"}
	if len(paths) != len(want) || paths[0] != want[0] || paths[1] != want[1] || paths[2] != want[2] {
		t.Fatalf("paths = %v, want %v", paths, want)
	}
}

// TestTurnMemoryReadsDedupesPerScopeNotPerPath pins both halves of the dedupe
// key: reading the same file twice still yields one entry, while a global
// MEMORY.md and a project MEMORY.md are two different files and both stay.
func TestTurnMemoryReadsDedupesPerScopeNotPerPath(t *testing.T) {
	ctx, _, collector, projectKey := newRecallFixture(t)
	globalCore, err := json.Marshal(ReadResponse{Path: "global/MEMORY.md", StartLineNumber: 1, Content: "global rule"})
	if err != nil {
		t.Fatal(err)
	}
	projectCore, err := json.Marshal(ReadResponse{Path: "MEMORY.md", StartLineNumber: 1, Content: "project rule"})
	if err != nil {
		t.Fatal(err)
	}
	msgs := turnMsgs(
		[]llm.Message{
			assistantWithCall(t, "memories_read", `{"path":"global/MEMORY.md"}`, "c1"),
			assistantWithCall(t, "memories_read", `{"path":"global/MEMORY.md"}`, "c2"),
			assistantWithCall(t, "memories_read", `{"path":"MEMORY.md"}`, "c3"),
		},
		[]llm.Message{toolResult(t, "c1", string(globalCore)), toolResult(t, "c2", string(globalCore)), toolResult(t, "c3", string(projectCore))},
	)
	paths := collector.TurnMemoryReads(ctx, "s-main", projectKey, msgs)
	if len(paths) != 2 || paths[0] != "global/MEMORY.md" || paths[1] != "MEMORY.md" {
		t.Fatalf("paths = %v, want the global and project MEMORY.md once each", paths)
	}
	if paths := collector.TurnMemoryReads(ctx, "s-main", projectKey, nil); paths != nil {
		t.Fatalf("nil messages = %v, want nil", paths)
	}
}
```

**本步结束后累计补丁块数 = 2**（`K_red = 2`；作者已用 `replay.py --upto-block 2` 实跑证红，见文末评审记录）。

**Verify（预期红，非编译红）**：跑 `Commands you will need` 代码块第 2 条（命令逐字如下）：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory -run '^TestTurnMemoryReadsFromSearchAndFileTools$|^TestTurnMemoryReadsGlobalPathsCarryPrefix$|^TestTurnMemoryReadsDedupesPerScopeNotPerPath$' -count=1 -v > /tmp/turn_reads_red.log 2>&1; echo "exit=$?"; grep -c '^--- FAIL:' /tmp/turn_reads_red.log; grep -c 'no tests to run' /tmp/turn_reads_red.log
```

预期：`exit=1`；`grep -c '^--- FAIL:'` → `3`；`no tests to run` → `0`；日志里三行失败为：
- `--- FAIL: TestTurnMemoryReadsFromSearchAndFileTools`，失败断言关键字 `search paths = [`；
- `--- FAIL: TestTurnMemoryReadsGlobalPathsCarryPrefix`，失败断言关键字 `paths = [`（首元素为 `MEMORY.md` 而非 `global/MEMORY.md`）；
- `--- FAIL: TestTurnMemoryReadsDedupesPerScopeNotPerPath`，失败断言关键字 `want the global and project MEMORY.md once each`（`paths = [MEMORY.md]`，长度 1 ≠ 2）。

若出现 `build failed` / `[no tests to run]` 或失败数量不是 3 → STOP 5。

### Step 2: 修 `TurnMemoryReads`（去重键加 scope、全局条目拼 `global/` 前缀）

两个 EDIT 块，只改 `pkg/memory/turn_reads.go`。

**块 3** —— 更新文档注释，写明返回的是模型可见路径（全局带 `global/` 前缀）且按 scope+path 去重：

<!-- EDIT pkg/memory/turn_reads.go -->
Find:
```go
// TurnMemoryReads returns the memory paths one turn's tool calls showed the
// model, by the collector's own rules (recordOfToolCall): a memories_read
// result, a memories_search match window, a read_file inside a memory root, or
// a shell grep whose shown hits land in one. memories_list shows paths rather
// than content and is not a read. Paths are the normalized model-visible
// paths, deduped in first-seen order.
//
// The derivation is the collector's, not a second copy of it: the same seeds
// the recall view records as looked-up entries are the ones reported here, so
// a turn this says read MEMORY.md is exactly a turn the view shows MEMORY.md as
// recalled. The request path may call this once per request; it reaches the
// store at most once (recordFileRead and recordShellGrep resolve a relative
// path through the session's own working directory, cached in cwds and
// swallowed on error). It reads no message rows, calls nothing else on the
// store and writes nothing.
```
Replace:
```go
// TurnMemoryReads returns the memory paths one turn's tool calls showed the
// model, by the collector's own rules (recordOfToolCall): a memories_read
// result, a memories_search match window, a read_file inside a memory root, or
// a shell grep whose shown hits land in one. memories_list shows paths rather
// than content and is not a read. Paths are the model-visible paths: a global
// entry carries the "global/" prefix the memories_* tools and the instruction
// address it by (global/MEMORY.md), a project entry is memories-root-relative
// (MEMORY.md). They are deduped per scope and path, in first-seen order, so a
// global MEMORY.md and a project MEMORY.md are two entries and neither hides
// the other.
//
// The derivation is the collector's, not a second copy of it: the same seeds
// the recall view records as looked-up entries are the ones reported here, so
// a turn this says read MEMORY.md (or global/MEMORY.md) is exactly a turn the
// view shows the project (or global) scope's MEMORY.md as recalled. The
// request path may call this once per request; it reaches the store at most
// once (recordFileRead and recordShellGrep resolve a relative path through
// the session's own working directory, cached in cwds and swallowed on
// error). It reads no message rows, calls nothing else on the store and writes
// nothing.
```

**块 4** —— 去重键改成 `Scope + "|" + Path`（与 `recall.go:581` `mergeRecalled` 的 `name := record.entry.Scope + "|" + record.entry.Path` 同形状）；空 `Path` 仍跳过；输出时 `Scope == RecallScopeGlobal` 的条目拼 `"global/"` 前缀，项目条目原样：

<!-- EDIT pkg/memory/turn_reads.go -->
Find:
```go
			for _, seed := range c.recordOfToolCall(ctx, node, projectKey, RecallAgentMain, call, results[call.ID], 0, cwds) {
				if seed.entry.Path == "" || seen[seed.entry.Path] {
					continue
				}
				seen[seed.entry.Path] = true
				paths = append(paths, seed.entry.Path)
			}
```
Replace:
```go
			for _, seed := range c.recordOfToolCall(ctx, node, projectKey, RecallAgentMain, call, results[call.ID], 0, cwds) {
				if seed.entry.Path == "" {
					continue
				}
				key := seed.entry.Scope + "|" + seed.entry.Path
				if seen[key] {
					continue
				}
				seen[key] = true
				path := seed.entry.Path
				if seed.entry.Scope == RecallScopeGlobal {
					path = "global/" + path
				}
				paths = append(paths, path)
			}
```

**本步结束后累计补丁块数 = 4**（`K_total = 4`：2 个测试块 + 2 个生产块）。

**Verify**：
1. `gofmt -l pkg/memory` → 无输出。
2. `CGO_ENABLED=1 go vet -tags fts5 ./pkg/memory` → exit 0。
3. 跑 `Commands you will need` 代码块第 1 条：`exit=0`、`grep -c '^--- PASS:'` → `5`、`grep -c '^--- FAIL:'` → `0`、`no tests to run` → `0`。
4. 跑第 3 条（`./pkg/memory -count=1` 全包）→ 包结果 `ok`。
5. 跑第 4 条（`./pkg/architecture -count=1`）→ 包结果 `ok`。

若第 3/4/5 条失败：按 STOP 5 处理（同一修复只允许一次再改）。

## Test plan

新增/修改的测试（全部在 `pkg/memory/turn_reads_test.go`，参照既有 `TestTurnMemoryReadsDedupesAndSkipsNonReads` 的 `newRecallFixture` + `turnMsgs` + `assistantWithCall` + `toolResult` 夹具模式）：

| 测试 | 覆盖 |
|---|---|
| `TestTurnMemoryReadsGlobalPathsCarryPrefix`（新） | 缺陷回归：同回合 `memories_read` 全局 `global/MEMORY.md`、项目 `extensions/ad_hoc/notes/n1.md`、全局笔记 `global/extensions/ad_hoc/notes/g1.md` → 返回 `["global/MEMORY.md", "extensions/ad_hoc/notes/n1.md", "global/extensions/ad_hoc/notes/g1.md"]`（保序，global 条目带前缀、项目条目根相对）。修复前：全局两条被剥前缀（首元素为 `MEMORY.md`）。 |
| `TestTurnMemoryReadsDedupesPerScopeNotPerPath`（新） | 缺陷回归 + 边界：同一全局 `MEMORY.md` 读两次只留一条；跨作用域同名（全局 `global/MEMORY.md` 与项目 `MEMORY.md`）各自保留、互不吞并（修复前只剩 `[MEMORY.md]`）；`TurnMemoryReads(..., nil)` 返回 `nil`（`c == nil || len(msgs) == 0` 的既有契约）。 |
| `TestTurnMemoryReadsFromSearchAndFileTools`（既有，改一行断言） | 缺陷回归：`memories_search` 命中全局 `global/MEMORY.md` 的窗口返回 `global/MEMORY.md`（旧断言 `MEMORY.md` 钉的是缺陷输出）；其余（项目命中、`read_file`、`shell` grep）断言不动，继续回归。 |
| `TestTurnMemoryReadsFromMemoriesRead`（既有，不改） | 回归：项目笔记路径不带前缀、单条返回。 |
| `TestTurnMemoryReadsDedupesAndSkipsNonReads`（既有，不改） | 回归：同项目路径去重、`memories_list` 不算读、无工具调用为空、根外文件不算读。 |

回归包：`./pkg/memory`（全量）、`./pkg/architecture`（门禁）；预期全绿。`pkg/run` 不在 In scope，但调用方只读消费 `[]string`，本计划签名未变（若派发方要求可另跑 `./pkg/run -run 'MemoryCitationReminder'` 作参考，非本计划门禁）。

## Done criteria

每条都在 worktree 根、路径限定、实跑核过：

- [ ] `gofmt -l pkg/memory` 无输出；`CGO_ENABLED=1 go vet -tags fts5 ./pkg/memory` exit 0。
- [ ] `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory -run '^TestTurnMemoryReadsFromMemoriesRead$|^TestTurnMemoryReadsFromSearchAndFileTools$|^TestTurnMemoryReadsDedupesAndSkipsNonReads$|^TestTurnMemoryReadsGlobalPathsCarryPrefix$|^TestTurnMemoryReadsDedupesPerScopeNotPerPath$' -count=1 -v > /tmp/turn_reads_focus.log 2>&1; echo $?` → `0`，且 `grep -c '^--- PASS:' /tmp/turn_reads_focus.log` → `5`、`grep -c 'no tests to run' /tmp/turn_reads_focus.log` → `0`。
- [ ] `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory -count=1` → `ok 	github.com/forebrain-harness/forebrain-harness/pkg/memory`。
- [ ] `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1` → `ok`。
- [ ] `grep -c 'seed.entry.Scope == RecallScopeGlobal' pkg/memory/turn_reads.go` → `1`；`grep -c 'seen\[seed.entry.Path\]' pkg/memory/turn_reads.go` → `0`；`grep -c 'key := seed.entry.Scope + "|" + seed.entry.Path' pkg/memory/turn_reads.go` → `1`；`grep -c 'paths\[1\] != "global/MEMORY.md"' pkg/memory/turn_reads_test.go` → `1`。
- [ ] `git status --porcelain -- pkg/memory/turn_reads.go pkg/memory/turn_reads_test.go` 只列出这两个路径（改动/已提交后为空）；`git diff --name-only 7d193fea -- pkg/run pkg/memory/instruction.go pkg/memory/backend.go pkg/memory/files.go pkg/gateway editors` → **空**（未碰这些 Out of scope 路径）。注意：含 Excerpt 修复的树里 `pkg/memory/recall.go`、`pkg/memory/recall_test.go`、`pkg/tui/recall_panel.go`、`pkg/tui/recall_panel_test.go`、`frontend/src/lib/memoryRecall.ts`、`frontend/src/components/chat/MemoryRecallPopover.test.ts` 以及 `plans/README.md` 的未提交/前置改动会让全仓 `git status` 非空——**预期、不判红、不要动**；从 `7d193fea` 切出的干净 worktree 里这些文件则无差异，同样不判红。
- [ ] 逻辑提交（Conventional Commits，`-s` + `Executed-by:` footer），未 push。

## STOP conditions

1. Step 0 的任一 grep 计数/内容与期望不符（尤其 `pkg/memory/turn_reads.go` 摘录与 `Current state` 对不上，或 `paths[1] != "MEMORY.md"` 已不是 1 处）——内容漂移，停止并报告。
2. `pkg/memory/turn_reads.go` 里已经出现 `seed.entry.Scope` 或 `RecallScopeGlobal`（说明本计划已被别人做过），或 `pkg/memory/recall.go` 的 `NormalizeMemoryPath` / `seed()` 契约符号（`RecallScopeGlobal`、`RecallScopeProject`、`seed.entry.Scope`）不存在。
3. 需要修改 `pkg/memory/recall.go`、`pkg/run/citation_reminder.go` 或任何 Out of scope 文件才能让测试通过或修掉缺陷。
4. 架构门禁 `fanOutBudgets`/分层规则或 SQL 快照、schema 迁移约束要求超出本计划契约（本计划不涉及 SQL/schema；若被要求加迁移列/表，停下报告）。
5. Step 1 的红态不是测试失败（`build failed` / `no tests to run`），或失败的测试名/数量不是那 3 条；或同一 Verify 修复一次后第二次仍失败 —— 停止并附两次完整输出。
6. 回归失败点落在非本计划改动的 peer 文件/包上（原样上报，不修、不回退、不绕过）。
7. `pkg/memory/turn_reads_test.go` 的 `Find` 锚（末尾既有测试的结尾或搜索断言行）在目标文件里匹配次数不是 1。

## Maintenance notes

- **延迟/资源**：改动只在内存 map 上多拼一个短键和一次字符串前缀，O(1)/条，无新增 I/O、无新增库读取、无 goroutine/连接；`TurnMemoryReads` 仍是最多一次 `SessionWorkingDir` 读库（既有缓存 `cwds` 不动）。
- **健壮性**：新键 `Scope + "|" + Path` 中的 `|` 不可能出现在 `Scope`（只有 `"project"`/`"global"`）或记忆相对路径里（与 `mergeRecalled` 同形），不会碰撞；空 `Path` 仍跳过；nil receiver / 空 `msgs` 返回 `nil` 的既有契约保持。
- **跨平台**：无路径拼接、无 `filepath` 调用，只做字符串前缀，Windows/macOS/Linux 行为一致（路径分隔在 `NormalizeMemoryPath` 层已归一为 `/`）。
- **reviewer 必查点**：`global/` 只在输出端拼、没有改 `NormalizeMemoryPath` 的返回约定；去重键同时含 scope 与 path；旧断言只改那一行且语义是修正而非放宽；`TurnMemoryReads` 没有新增第二份收集口径（仍只调 `recordOfToolCall`）。
- **刻意延后**：`pkg/run/citation_reminder.go` 的提醒文本是否要对路径去重/排序不在本计划（调用方直接吃顺序）；三端 recall 面板的展示路径由既有 `RecalledEntry.Scope/Path` 决定，不归本计划。
- **回滚**：回退本提交即可；无状态库/数据迁移，已产生的提醒文本不落库。

## 评审记录

### 起草 dry-run 自验（作者实跑）

- **基线树与隔离树**：公共基线 `/private/tmp/memory-plans-gen/base/w1-src`（`mktree.py` 建树时与主检出 `pkg/memory` 相关文件逐字节相同）。每次实验都重建专属树：
  `rm -rf /private/tmp/memory-plans-gen/scratch/a606 && python3 /tmp/memory-plans-gen/mktree.py /private/tmp/memory-plans-gen/scratch/a606 --from-tree /private/tmp/memory-plans-gen/base/w1-src --go`
  以下命令均在 `/private/tmp/memory-plans-gen/scratch/a606`（`os.path.realpath` 后）根目录执行，并前置
  `export PKG_CONFIG_PATH="$TREE/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"`、`FOREBRAIN_HOME="$TREE/.home"`、`GOTMPDIR="$TREE/.gotmp"`、`CGO_ENABLED=1`。
- **红态（`--upto-block 2`，仅测试块）**：
  - `python3 /tmp/memory-plans-gen/replay.py --plan /Users/doudou/workspace/unionj-cloud/forebrain-harness/plans/606-turn-memory-reads-global-path.md --tree /private/tmp/memory-plans-gen/scratch/a606 --upto-block 2` → `OK 606-turn-memory-reads-global-path.md: edits=2 new_files=0 files=pkg/memory/turn_reads_test.go`
  - `go test -tags fts5 ./pkg/memory -run '^TestTurnMemoryReadsFromSearchAndFileTools$|^TestTurnMemoryReadsGlobalPathsCarryPrefix$|^TestTurnMemoryReadsDedupesPerScopeNotPerPath$' -count=1 -v > /tmp/turn_reads_red.log 2>&1` → `exit=1`，`grep -c '^--- FAIL:' /tmp/turn_reads_red.log` → `3`，`grep -c 'no tests to run'` → `0`（非编译红）。失败原文：
    - `turn_reads_test.go:58: search paths = [extensions/ad_hoc/notes/n1.md MEMORY.md], want both matched files in hit order` → `--- FAIL: TestTurnMemoryReadsFromSearchAndFileTools (0.01s)`
    - `turn_reads_test.go:164: paths = [MEMORY.md extensions/ad_hoc/notes/n1.md extensions/ad_hoc/notes/g1.md], want [global/MEMORY.md extensions/ad_hoc/notes/n1.md global/extensions/ad_hoc/notes/g1.md]` → `--- FAIL: TestTurnMemoryReadsGlobalPathsCarryPrefix (0.01s)`
    - `turn_reads_test.go:191: paths = [MEMORY.md], want the global and project MEMORY.md once each` → `--- FAIL: TestTurnMemoryReadsDedupesPerScopeNotPerPath (0.01s)`
- **绿态（全量回放）**：新建干净树后 `python3 /tmp/memory-plans-gen/replay.py --plan .../plans/606-turn-memory-reads-global-path.md --tree /private/tmp/memory-plans-gen/scratch/a606` → `OK 606-turn-memory-reads-global-path.md: edits=4 new_files=0 files=pkg/memory/turn_reads.go,pkg/memory/turn_reads_test.go`。
  - `gofmt -l pkg/memory` → 无输出。
  - `go vet -tags fts5 ./pkg/memory` → `vet_exit=0`。
  - 焦点测试（`Commands you will need` 第 1 条）→ `focus_exit=0`，`PASS=5 FAIL=0 NOTEST=0`：`TestTurnMemoryReadsFromMemoriesRead`、`TestTurnMemoryReadsFromSearchAndFileTools`、`TestTurnMemoryReadsDedupesAndSkipsNonReads`、`TestTurnMemoryReadsGlobalPathsCarryPrefix`、`TestTurnMemoryReadsDedupesPerScopeNotPerPath`；包结果 `ok github.com/forebrain-harness/forebrain-harness/pkg/memory 0.416s`。
  - 回归 `go test -tags fts5 ./pkg/memory -count=1` → `ok github.com/forebrain-harness/forebrain-harness/pkg/memory 5.120s`。
  - 架构门禁 `go test -tags fts5 ./pkg/architecture -count=1`：首次在未复制 `pkg/gateway/dist` 的 scratch 树上仅 `TestWebBuildLoadsNoExternalAsset` 失败（`no documents were read under .../pkg/gateway/dist; the guard would pass on anything`，因 scratch 树的 dist 只有 `.gitkeep`，`mktree.py` 的 copytree 分支因目录已存在而跳过）；执行 `cp -R /Users/doudou/workspace/unionj-cloud/forebrain-harness/pkg/gateway/dist/. $TREE/pkg/gateway/dist/` 后复跑 → `ok github.com/forebrain-harness/forebrain-harness/pkg/architecture 2.634s`。该现象与本次改动无关，已写入 `Commands you will need` 的 dist 说明。
- **反证（mutation）**：在绿态副本 `pkg/memory/turn_reads.go` 把输出端全局前缀守卫改坏——把
  `path := seed.entry.Path` / `if seed.entry.Scope == RecallScopeGlobal { path = "global/" + path }` 替换为只剩 `path := seed.entry.Path`（保留按 scope 去重）——复跑同一条焦点 `-run`：`mut_exit=1`，`--- FAIL: TestTurnMemoryReadsFromSearchAndFileTools`（`search paths = [extensions/ad_hoc/notes/n1.md MEMORY.md]`）、`--- FAIL: TestTurnMemoryReadsGlobalPathsCarryPrefix`（`paths = [MEMORY.md extensions/ad_hoc/notes/n1.md extensions/ad_hoc/notes/g1.md]`）、`--- FAIL: TestTurnMemoryReadsDedupesPerScopeNotPerPath`（`paths = [MEMORY.md MEMORY.md]`）。随后从备份恢复并 `cmp -s` 确认与原绿态文件一致。
- **测试片段三问自检**：① helper 签名实读——`newRecallFixture(t) (ctx, store, collector, projectKey)`（`recall_test.go:20`）、`turnMsgs(calls, results)`（`turn_reads_test.go:12`）、`assistantWithCall(t, name, arguments, callID)`（`recall_test.go:82`）、`toolResult(t, callID, text)`（`recall_test.go:89`）、`ReadResponse{Path, StartLineNumber, Content, Truncated}`（`backend.go:147-152`），新测试只用了既有 import（`encoding/json`、`testing`、`llm`）；② 触发前置真实——夹具建真 state 库、真 `s-main` 会话与项目记忆根，`memories_read` 的 seed 由 `recordMemoryRead` 对结果 JSON 的 `path` 调 `NormalizeMemoryPath` 产生（`global/MEMORY.md`→`ScopeGlobal`+`MEMORY.md`；`MEMORY.md`→`ScopeProject`+`MEMORY.md`），旧代码实测确实吞掉全局；③ 无 mount/stub 顶掉被测对象——`TurnMemoryReads` 直接吃 `llm.Message` 列表，不经过 LLM/提醒层。
- **未跑项及原因**：`go test ./...` 全仓全量（超范围且耗时，主控统一跑）；`pkg/run` 的 `citation_reminder` 测试（调用方在 Out of scope，本计划不改签名，未跑）；Windows 真机（在 macOS arm64 实跑；本改动无路径拼接/无 `filepath` 调用，平台差异不适用）；真实模型会话（本缺陷是返回值层，夹具精确复现）。
- **最终交稿前回放**：写完本记录后在全新树 `b606` 重建并全量回放，与绿态树 `a606` 逐字节 `cmp` `pkg/memory/turn_reads.go`、`pkg/memory/turn_reads_test.go` 一致（两文件 `cmp` 无差异），焦点 `-run` 复跑 `PASS=5 FAIL=0`，确认文档内嵌块与测试通过的版本逐字一致。

### 独立冷读评审记录（Round 1）

- **Verdict**：**APPROVE**（评审员：非作者 `plan` 子代理，模型 `qoqo/Kimi-K3.2-Flash`，未参与起草；发现编号前缀 `CR606`，Findings = NONE）。全计划 full review round 计 **1** 轮；主控独立机械验收（`check_plan.py`）亦 PASS。
- **评审亲自执行的检查（全部非主控代报）**：
  - 机械块与静态：`--list-blocks` 4 块（1–2 测试、3–4 生产，`K_red=2`/`K_total=4` 相符）；`check_plan.py` `ok:true, errors:[]`，`gofmt` 空，STOP 编号闭合，`-run` 无 `\|`。
  - 干净副本前缀 2 块回放 → `exit=1`，`--- FAIL:`=3（`TestTurnMemoryReadsFromSearchAndFileTools` / `TestTurnMemoryReadsGlobalPathsCarryPrefix` / `TestTurnMemoryReadsDedupesPerScopeNotPerPath`），非编译失败、`no tests to run`=0，失败文案与计划逐字一致。
  - 干净副本全量回放 → `gofmt -l` 空、`go vet` exit 0、5 个精确测试 `--- PASS:`=5；`./pkg/memory -count=1` 全包 `ok`（25.809s）、`./pkg/architecture` `ok`（10.838s）、参照 `./pkg/run` 的 `MemoryCitationReminder|CitationReminder` 8 PASS。
  - 两组 mutation（去 `Scope|` 去重键；去掉 `global/` 前缀分支）→ 分别精确变红预期测试，恢复后 `cmp -s` 相同。
  - 在 `/tmp` 真实 `git clone` + `git worktree`（`7d193fea`）上核了「干净基线」「带 Excerpt 修复」「提交前」「`-s` 提交后」四种状态下 scoped `git status`/`git diff` 与 Done 判据全部成立；临时 clone/worktree 已清理。
- **未跑**：Windows 真机（纯字符串与 map 逻辑，跨平台无系统调用分支）；`./...` 全仓其余包（Out of scope 包未改）。

## 执行记录（2026-12-29）

- **评审**：reviewer 亲跑 → **APPROVE**（0 修订轮）。`gofmt` / `go vet` 干净；五条焦点 `exit=0` / 5 PASS；`pkg/memory` `ok 5.497s`、`pkg/architecture` `ok 2.754s`；四条形状 grep 全中（`seed.entry.Scope == RecallScopeGlobal` = 1、`seen[seed.entry.Path]` = 0、`key := seed.entry.Scope + "|" + seed.entry.Path` = 1、`paths[1] != "global/MEMORY.md"` = 1）。
- **执行者**：`qkey/DeepSeek-Flash@max`，worktree `.worktrees/exec-606-turn-memory-reads`，提交 `dae2fff5`（`fix(memory): keep the global/ prefix and scope the dedupe in TurnMemoryReads`）。
- **收口**：ff-only 落 dev `dae2fff5`（未 push）；worktree/分支已删。
- **偏差**：执行器报告 `git diff --name-only 7d193fea -- pkg/run …` 非空——对账为 `7d193fea..d2a44615` 之间已合入的他人提交（603/604 等），非本计划改动。
