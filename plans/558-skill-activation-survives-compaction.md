# Plan 558: 显式选中的技能在轮次中途 compaction 后不再丢失——compactor 与 memory 转写都认得 runner 自己的激活消息

- **Generated and delivered by**: zhipuai/glm-5.4@max
- **Review rounds**: 0
- **Last review conclusion**: none

## Status

DONE（P1 / S / LOW；2026-12-21 execute＋tech lead APPROVE，commit `dc34ae19`（rebase 自 `ca08eab5`）已 ff-only 合入 dev；计划基线 `dev` `e9a0b735`，工作树对 in-scope 文件干净。来源：owner 2026-12-21 裁决「相邻观察 必须验证，如果是缺陷，必须立项修复」——指 plans/556 Maintenance 里的相邻观察：`/<skill>` 开场的轮次若中途 compaction，激活消息可能丢失。**已复现为缺陷**；独立评审顺带实证了同一导语的第二个缺口——steer 带的技能激活会原样进入 memory 转写——一并修，见下。）

**漂移检查（任何一步之前；在 dispatch 建好的工作树里跑）**：

```bash
git diff --stat e9a0b735 -- pkg/llm/llm.go pkg/run/skills.go pkg/assembly/service.go pkg/assembly/service_test.go pkg/run/compaction_test.go pkg/memory/pipeline.go pkg/memory/pipeline_test.go
git status --porcelain -- pkg/llm/llm.go pkg/run/skills.go pkg/assembly/service.go pkg/assembly/service_test.go pkg/run/compaction_test.go pkg/memory/pipeline.go pkg/memory/pipeline_test.go
git diff --stat e9a0b735 HEAD -- pkg/run/transcript.go pkg/run/orchestration_llm.go pkg/run/compaction.go pkg/run/side_question.go pkg/run/skills_test.go pkg/run/side_question_test.go
```

期望：三条都为空（行号漂移不算）。前两条不为空 → in-scope 文件与基线不同，对照「Current state」逐条比对，任何摘录对不上即 STOP。第三条不为空 → 被引的 out-of-scope 文件在基线之后变过，逐条重读被引摘录（`transcript.go` 的 `build`、`orchestration_llm.go:196` 的 steer 激活）并对不上即 STOP。

## Why

一轮以 `/<skill> …` 开场的工作（`/audit`、`/improve`、`/review-plan`……）在工具结果把上下文推过阈值时会中途 compaction。compaction 把历史换成「摘要 ＋ 保留的最近几条用户消息」，技能说明是行为指令不是对话，所以 compactor 专门有一段把它们**重新挂回去**（`assembly.preservedSkillInstructions`，注释原话：「losing them mid-run degrades the work with no visible error」）。但这段只认两种来源：模型经 `skill` 工具加载的结果，和它自己上一次挂回去的消息。**用户按名字选的技能**（`/audit …`，以及带技能的 steer）走的是 runner 自己的一条 meta 消息，导语不同——compaction 之后它被当作普通历史丢掉，本轮余下的每个请求都不再带技能正文，没有任何报错。对 `/audit` 这种「指令即契约」的轮次，这意味着后半程脱离契约工作。同一导语还有第二个缺口（评审顺带实证）：带技能的 steer 激活是**落盘**的，memory 转写按 `PreservedSkillLead` 剥离 compactor 的保留消息，却不认这条导语——技能正文以「用户说的话」进入记忆提取的转写。

### 根因链（已逐环核实，含真实复现）

1. `transcriptSession.build`（`pkg/run/transcript.go:222-229`、`:276-286`）把 `explicitSkillActivationMessage(activation)`（`pkg/run/skills.go:728-751`）放在本轮用户消息之前：`IsMeta=true`、`Ephemeral=true`，正文＝导语段（「The user selected the `<name>` skill for this request. …」四句）＋空行＋`<skill>` 块。steer 带的技能是同一条消息（`pkg/run/orchestration_llm.go:196`，只多了 `Ephemeral=false`）。
2. 轮次中途 compaction：`assembly.Service.compactMessages`（`pkg/assembly/service.go:479-560`）→ `localCompact`（`:622`）→ 替换历史＝摘要 ＋ `retainedRealUserMessages`（`:907-926`，**只留非 meta 的用户行**）；远程（provider-native）路径的替换由模型给出。
3. `preservedSkillInstructions`（`:955-1007`，调用处 `:546-549`）只在两种消息上 `keep(block)`：`Role == tool` 且调用方是 `skill` 工具且文本以 `<skill>` 开头；`Role == user && IsMeta && HasPrefix(text, llm.PreservedSkillLead)`。显式激活消息的导语是「The user selected the `」——两条都不命中 → `kept` 为空 → 不挂回。
4. `injectInitialContext`（`:1058`）只在最后一条真实用户消息前补回系统提示，不碰激活。orchestration LLM 随后把替换历史当作在途会话采纳（`pkg/run/orchestration_llm.go:1015-1050`），本轮后续请求都建立在它之上——`build` 一轮只跑一次，不会重建激活。
5. **复现**（Step 1 的 `TestExplicitSkillActivationSurvivesMidTurnCompaction`，真实 `preloadExplicitSkills` → 真实 `transcript.build` → 真实 `CompactionService(r, sessions).TryCompactOnMessages`，基线 `e9a0b735`）：compaction 前在途列表带技能正文 1 次；compaction 后 **0 次**，替换历史为 `[user what does the service do?][user review it][system …][user Another language model started to solve…]`。

6. **第二个缺口**：steer 带的技能激活 `Ephemeral=false`（`orchestration_llm.go:196`）会落盘；`serializeTranscriptForMemories`（`pkg/memory/pipeline.go:344-376`）只剥三种 part——`# agents.md instructions…</instructions>`、整段恰为 `<skill>…</skill>`、`PreservedSkillLead` 开头——显式激活的 part 以导语开头、以块结尾，三条都不命中 → 原样进入转写，`IsMeta` 还被置回 false（`:374`），记忆提取把它当用户的话读。复现见 Step 1 的 `TestSerializeTranscriptForMemoriesLeavesOutASteersSkillActivation`。

**被排除的竞争解释**：① 激活消息被 `retainedRealUserMessages` 当用户行留下——不会，它跳过 `IsMeta`；② 下一请求会从 ctx 重建——不会，`build` 每轮一次，之后由 orchestration LLM 维护在途列表；③ 远程 compaction 会保留——provider 的替换历史是否保留一条靠前的 meta 用户消息没有保证，`containsSkillBlock` 为 false 时同样落到 `preservedSkillInstructions`，同一缺口；④ 只影响 `/skill` 开场——steer 带的技能是同一条消息（落盘），替换历史照样丢它，compaction 侧同一缺陷；`/skill` 开场的激活从不落盘，所以 memory 侧只影响 steer 这一种。

### 现有测试为什么没抓到

`pkg/assembly/service_test.go:603-820` 的 `TestPreservedSkill*` 一族只构造 `skill` 工具结果（`appendSkillActivation`，`:540`）与 compactor 自己的保留消息；没有任何用例构造 runner 的显式激活消息。`pkg/run` 侧的中途 compaction 测试（`compaction_test.go:52`、`:158`）用桩 `TryCompact`/`recordCompactionAdoption` 替换历史，不经真实的保留逻辑。

## Design（修法与取舍）

**让 compactor 像 recognize `skill` 工具结果一样 recognize runner 自己的激活消息：按导语认来源，只挂回 `<skill>` 块。**

- **导语进 `pkg/llm`**：`const ExplicitSkillActivationLead = "The user selected the `"`，紧挨 `PreservedSkillLead`（`pkg/llm/llm.go:423-429`，那段注释已说明「两层按这一行互认，改它要同时看两个调用方」）。`explicitSkillActivationMessage` 改为从常量拼出同一句话——**字节不变**，由既有 `TestExplicitSkillActivationMessageNamesTheTurnContract`（`pkg/run/skills_test.go:326`）、`TestExplicitSkillActivationMessageCarriesNoToolVocabulary`（`:297`）、`TestSkillToolMatchesExplicitActivationByteForByte`（`:486`，技能工具结果与显式激活的 `<skill>` 块逐字节相等）钉住。
- **compactor 加一条来源**（`preservedSkillInstructions`）：`Role == user && IsMeta && HasPrefix(text, llm.ExplicitSkillActivationLead)` → 块＝第一个空行之后的全部（`strings.Cut(text, "\n\n")`），交给同一个 `keep`：按 `<name>` 去重（最新一份赢，与技能工具结果跨来源去重）、受同一预算约束、绝不输出半个块。导语段本身不挂回（它说的是「本轮」）。`IsMeta` 是承重守卫：用户亲手敲出同样开头的消息不是技能。
- **为什么不认 `<skill>` 块本身**：`preservedSkillInstructions` 的既有原则——「A source is recognized by what produced it, never by what it looks like」；任何工具都能返回以 `<skill>` 开头的文本（文件、MCP），那是内容不是本会话采纳的指令。导语 ＋ `IsMeta` ＋ `Role == user` 三者合起来只有 runner 的激活消息能满足（steer 的那条也是）。
- **memory 转写同样按导语剥离**：`serializeTranscriptForMemories` 的过滤条件加一个 `strings.HasPrefix(text, llm.ExplicitSkillActivationLead)`——`/<skill>` 开场的激活从不落盘，转写本就读不到；steer 带的那条会落盘，此后与 compactor 的保留消息一样被留在转写之外。compaction 挂回的保留消息早已按 `PreservedSkillLead` 剥离（`:357`），不用动。
- **与 plans/556 的关系**：独立。556 让 `/btw` 读到在途轮次的激活；compaction 之后 556 找不到被替换的用户行、把激活放到已落盘历史之后，而 compactor 挂回的保留消息本身就在 checkpoint 行里——两条路都让 `/btw` 看得到技能正文。556 未执行也不影响本计划。
- **被权衡的替代**：① 把显式激活改成落盘——556 已论证过为何不动这条设计取舍；② 在 orchestration LLM 采纳替换历史时泛化地保留一切 ephemeral 消息——改动面更大，且 compactor 已有「挂回技能」的既有机制，补一个来源更小；③ 给 `llm.Message` 加一个「这是技能激活」的字段代替导语匹配——新增 API 面并要改所有适配器的序列化，不值。

## Current state

- `pkg/llm/llm.go:423-429`：

```golang
// PreservedSkillLead opens the meta user message a compaction appends to keep
// the instructions of the skills the conversation activated (pkg/assembly).
// Two layers key on this exact line: the compactor recognizes its own earlier
// output by it, and the memory transcript leaves the message out by it, so
// skill instructions are never extracted as something the user said. Change it
// only with both callers in view.
const PreservedSkillLead = "These skills are active in this conversation; their instructions remain in force:"
```

- `pkg/run/skills.go:736`（`explicitSkillActivationMessage` 的正文拼接，`:728-751`）：

```golang
	text := "The user selected the `" + activation.SkillName + "` skill for this request. " +
		"Its full instructions are included below; follow them for this turn. " +
		"You do not need to read its SKILL.md again. " +
		"The workflow those instructions describe is this turn's contract: run it in the session's current mode, and produce the deliverables it names where it names them.\n\n" +
		strings.TrimSpace(activation.Content)
```

- `pkg/assembly/service.go:955-1007` `preservedSkillInstructions`：末尾向前扫；两条 case（技能工具结果 / 自己的保留消息）调同一个 `keep(block)`；注释 `:947-954` 列出「只认两种来源」。调用处 `:546-549`：`if strategy != strategyRemote || !containsSkillBlock(replacement) { preserved = preservedSkillInstructions(messages, …); replacement = append(replacement, preserved...) }`。
- `pkg/memory/pipeline.go:352-358`（`serializeTranscriptForMemories` 的 part 过滤）：

```golang
			for _, part := range message.Parts {
				text := strings.TrimSpace(part.Text)
				lower := strings.ToLower(text)
				if (strings.HasPrefix(lower, "# agents.md instructions") && strings.HasSuffix(lower, "</instructions>")) ||
					(strings.HasPrefix(lower, "<skill>") && strings.HasSuffix(lower, "</skill>")) ||
					strings.HasPrefix(text, llm.PreservedSkillLead) {
					continue
				}
```

- 测试夹具：`preservedSkillService(t)`（`pkg/assembly/service_test.go:571-581`，本地摘要 compactor）、`skillBlock(name, path, body)`（`:534`）、`appendSkillActivation`（`:540`）、`realisticAgentHistory(n)`（`:1281`）、`joinedMessageText`、`providerLikeLLM`（结构合法性校验）；memory 侧范本 `TestSerializeTranscriptForMemoriesLeavesOutPreservedSkills`（`pkg/memory/pipeline_test.go:93`）。`pkg/run` 侧：`newSideQuestionRunner`（`pkg/run/side_question_test.go:67-89`，加载好的 Runner ＋ 两行已落盘历史）、`CompactionService(r, sessions)`（`pkg/run/compaction.go:401`）与 `.ConversationSummary(sid)`（走会话自己的摘要链，测试里到达 `SetLLMOverrideForTest` 的模型）。
- 惯例：注释写「为什么」；`gofmt`；直接 `go` 命令需 `PKG_CONFIG_PATH`（见下）；`pkg/architecture` 的 `TestTestFilesCorrespondToProductionFiles` 要求 X_test.go 配 X.go——本计划不新建文件；`pkg/assembly`（层 2）不得 import `pkg/run`（层 3），所以导语常量放在三层都能 import 的 `pkg/llm`。

## Commands you will need

先 `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"`，所有 `go test` 前 `FOREBRAIN_HOME="$(mktemp -d)"`、`CGO_ENABLED=1`、`-tags fts5`。

| Purpose | Command | Expected on success |
|---|---|---|
| gofmt | `gofmt -l cmd pkg` | 空输出 |
| assembly 聚焦 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/assembly -run 'TestPreservedSkill' -count=1 -v` | 13 个顶层 PASS（10 个既有 ＋ 3 个新）＋ 子测试 PASS 共 6（新 4 ＋ 既有 `TestPreservedSkillRemoteCompaction` 的 2），0 FAIL |
| run 聚焦 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -run 'TestExplicitSkillActivation\|TestSkillToolMatchesExplicitActivationByteForByte' -count=1 -v` | 6 个顶层 PASS（5 个既有 ＋ 1 个新），0 FAIL |
| memory 聚焦 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory -run 'TestSerializeTranscriptForMemories' -count=1 -v` | 3 个顶层 PASS（2 个既有 ＋ 1 个新），0 FAIL |
| 整包 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/llm ./pkg/assembly ./pkg/run ./pkg/memory ./pkg/architecture -count=1` | 五行 `ok`（`pkg/run` ≈ 60s） |
| vet | `CGO_ENABLED=1 go vet -tags fts5 ./...` | exit 0（无输出） |

表格单元格里的 `\|` 是 Markdown 转义——命令里写 `|`（下面可直接复制）：

- run 聚焦：`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -run 'TestExplicitSkillActivation|TestSkillToolMatchesExplicitActivationByteForByte' -count=1 -v` → 先 `go test -tags fts5 -list 'TestExplicitSkillActivation|TestSkillToolMatchesExplicitActivationByteForByte' ./pkg/run` 应列出恰好 6 个 `Test…`。

（fresh worktree 接线：`third_party/libtokenizers`、`third_party/pdfium` 从主检出 symlink；`pkg/gateway/dist` 从主检出拷入——`pkg/architecture` 需要；基线已有 `pkg/gateway/dist/.gitkeep`，用 `cp -R <主检出>/pkg/gateway/dist/. pkg/gateway/dist/`，不要嵌套成 `dist/dist`。`third_party/silk` 是仓库内源码，不要动。）

## Scope

**In scope**（只改这些文件）：
- `pkg/llm/llm.go`
- `pkg/run/skills.go`
- `pkg/assembly/service.go`
- `pkg/assembly/service_test.go`
- `pkg/run/compaction_test.go`
- `pkg/memory/pipeline.go`
- `pkg/memory/pipeline_test.go`

**Out of scope**（不要碰，即便看起来相关）：
- `pkg/run/transcript.go` `build` 与 `explicitSkillActivationMessage` 的 `Ephemeral=true`、`pkg/state/message_sync.go`——落盘设计取舍（plans/556 根因链第 3 条），改它才是回归。
- `pkg/run/orchestration_llm.go` 的 compaction 采纳逻辑、`retainedRealUserMessages`、`injectInitialContext`、保留消息的格式与 `PreservedSkillLead`。
- `pkg/memory/pipeline.go` 之外的 memory 提取逻辑（stage 1/2、转写格式）。
- plans/556 的任何文件（独立的 /btw 修复，未执行）。

## Git workflow

- 由 dispatch 在 `.worktrees/<短 kebab 名>` 下从 HEAD 建隔离工作树；**不要** push、不要合并进 owner 的 `dev`。漂移检查在工作树里跑（HEAD 领先基线时第一条会显示）。
- 一个逻辑单元一次提交，Conventional Commits、简短、`-s` 签名（`git log` 先例：`feat(turn): answer /btw beside the conversation without entering it`）。建议：`fix(assembly): keep a user-selected skill through a mid-turn compaction`。若项目规则或 operator 禁止提交，留在工作树并说明。
- 完成后把 `plans/README.md` 里 558 那一行（立项时已加在 557 之后）改为 DONE（被 reviewer 派发且被告知由其维护索引时除外）。

## Steps

### Step 1: 导语常量、字节不变的拼接、回归测试（先红）

<!-- BEGIN EDIT llm-lead pkg/llm/llm.go -->
**Find**（在 `pkg/llm/llm.go` 中恰好出现一次）：

```golang
const PreservedSkillLead = "These skills are active in this conversation; their instructions remain in force:"
```

**Replace with**：

```golang
const PreservedSkillLead = "These skills are active in this conversation; their instructions remain in force:"

// ExplicitSkillActivationLead opens the meta user message that carries a skill
// the person selected by name — a turn that starts with /<skill> …, or a
// steer that carries one. The runner builds that message from it (pkg/run),
// the compactor recognizes the message by it so the instructions survive a
// mid-turn compaction (pkg/assembly), and the memory transcript leaves it out
// by it so the instructions are never extracted as something the user said
// (pkg/memory) — the same three-way contract PreservedSkillLead has. The lead
// paragraph ends at the first blank line; what follows is the rendered <skill>
// block. Change it only with all three callers in view.
const ExplicitSkillActivationLead = "The user selected the `"
```
<!-- END EDIT llm-lead -->

<!-- BEGIN EDIT run-lead pkg/run/skills.go -->
**Find**（在 `pkg/run/skills.go` 中恰好出现一次）：

```golang
	text := "The user selected the `" + activation.SkillName + "` skill for this request. " +
```

**Replace with**：

```golang
	text := llm.ExplicitSkillActivationLead + activation.SkillName + "` skill for this request. " +
```
<!-- END EDIT run-lead -->

<!-- BEGIN EDIT assembly-tests pkg/assembly/service_test.go -->
**Find**（在 `pkg/assembly/service_test.go` 中恰好出现一次）：

```golang
	if got := svc.summaryInputBudget(context.Background(), nil, "deepseek", "deepseek-not-in-any-catalog", ""); got <= 0 {
		t.Fatalf("budget with the row = %d, want a positive budget", got)
	}
}
```

**Replace with**：

```golang
	if got := svc.summaryInputBudget(context.Background(), nil, "deepseek", "deepseek-not-in-any-catalog", ""); got <= 0 {
		t.Fatalf("budget with the row = %d, want a positive budget", got)
	}
}

// explicitActivationMessage is the shape of the runner's own message for a
// skill the person selected by name (pkg/run explicitSkillActivationMessage):
// a meta user message — ephemeral, so no stored row has it — whose lead
// paragraph ends at the first blank line and whose remainder is the block.
func explicitActivationMessage(name, block string) llm.Message {
	msg := llm.UserMessage(llm.Text(llm.ExplicitSkillActivationLead + name + "` skill for this request. " +
		"Its full instructions are included below; follow them for this turn.\n\n" + block))
	msg.IsMeta = true
	msg.Ephemeral = true
	return msg
}

// A skill the person selected by name — a turn opened with /<skill> …, or a
// steer carrying one — reaches the compactor in the runner's meta message,
// which the replacement otherwise drops with the rest of the history. It is
// kept exactly like a skill the model loaded through the skill tool: without
// it the rest of the turn runs without the instructions and nothing says so.
func TestPreservedSkillExplicitSelectionIsKept(t *testing.T) {
	ctx := context.Background()
	block := skillBlock("review", "/s/review/SKILL.md", "Review carefully.")
	history := append(realisticAgentHistory(3), explicitActivationMessage("review", block), llm.UserMessage(llm.Text("review it")))
	replacement, _, err := preservedSkillService(t).compactLiveMessages(ctx, history, "s1", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	joined := joinedMessageText(replacement)
	if got := strings.Count(joined, "Review carefully."); got != 1 {
		t.Fatalf("Review carefully. appears %d times, want 1: %q", got, joined)
	}
	last := replacement[len(replacement)-1]
	if last.Role != llm.RoleUser || !last.IsMeta || !strings.HasPrefix(last.TextContent(), preservedSkillLead) {
		t.Fatalf("last message = %+v, want the meta user message opening with the lead", last)
	}
	if strings.Contains(joined, "The user selected the") {
		t.Fatalf("the lead paragraph was kept too; only the block is re-attached: %q", joined)
	}
	if _, err := (&providerLikeLLM{limitTokens: 1 << 20}).Execute(ctx, replacement, nil); err != nil {
		t.Fatalf("replacement is not a structurally valid request: %v", err)
	}
}

// The same skill from both sources is one copy, and the newest wins whichever
// produced it: the name is read from the block, not from how it arrived.
func TestPreservedSkillExplicitSelectionDedupesWithTheTool(t *testing.T) {
	ctx := context.Background()
	older := skillBlock("review", "/s/review/SKILL.md", "Review once.")
	newer := skillBlock("review", "/s/review/SKILL.md", "Review twice.")
	for _, tc := range []struct {
		name    string
		history []llm.Message
		keep    string
		drop    string
	}{
		{"the tool loaded it, then the person selected it",
			append(appendSkillActivation(realisticAgentHistory(2), "s1", older), explicitActivationMessage("review", newer)),
			"Review twice.", "Review once."},
		{"the person selected it, then the tool loaded it",
			appendSkillActivation(append(realisticAgentHistory(2), explicitActivationMessage("review", older)), "s1", newer),
			"Review twice.", "Review once."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			replacement, _, err := preservedSkillService(t).compactLiveMessages(ctx, tc.history, "s1", false, nil)
			if err != nil {
				t.Fatal(err)
			}
			joined := joinedMessageText(replacement)
			if strings.Count(joined, tc.keep) != 1 || strings.Contains(joined, tc.drop) {
				t.Fatalf("kept %q and dropped %q not honored: %q", tc.keep, tc.drop, joined)
			}
		})
	}
}

// The lead alone makes nothing a skill: typed by the person it is their words
// (a message the person typed is never meta), and a meta message with the lead
// but no block carries nothing to keep.
func TestPreservedSkillExplicitSelectionNeedsTheRunnerAndABlock(t *testing.T) {
	ctx := context.Background()
	block := skillBlock("review", "/s/review/SKILL.md", "Review carefully.")
	typed := llm.UserMessage(llm.Text(llm.ExplicitSkillActivationLead + "review` skill for this request.\n\n" + block))
	hollow := llm.UserMessage(llm.Text(llm.ExplicitSkillActivationLead + "review` skill for this request."))
	hollow.IsMeta = true
	for _, tc := range []struct {
		name string
		msg  llm.Message
	}{
		{"typed by the person", typed},
		{"meta with the lead and no block", hollow},
	} {
		t.Run(tc.name, func(t *testing.T) {
			history := append(realisticAgentHistory(2), tc.msg)
			replacement, _, err := preservedSkillService(t).compactLiveMessages(ctx, history, "s1", false, nil)
			if err != nil {
				t.Fatal(err)
			}
			joined := joinedMessageText(replacement)
			if strings.Contains(joined, preservedSkillLead) {
				t.Fatalf("a message that is not the runner's activation was kept as a skill: %q", joined)
			}
			// The person's own words stay what they are — a real user turn the
			// compaction retains verbatim — and are never re-attached as a skill.
			if tc.msg.IsMeta && strings.Contains(joined, "Review carefully.") {
				t.Fatalf("a lead with no block produced a skill: %q", joined)
			}
		})
	}
}
```
<!-- END EDIT assembly-tests -->

<!-- BEGIN EDIT run-test-import pkg/run/compaction_test.go -->
**Find**（在 `pkg/run/compaction_test.go` 中恰好出现一次）：

```golang
	"path/filepath"
	"strings"
```

**Replace with**：

```golang
	"path/filepath"
	"strconv"
	"strings"
```
<!-- END EDIT run-test-import -->

<!-- BEGIN EDIT run-test pkg/run/compaction_test.go -->
**Find**（在 `pkg/run/compaction_test.go` 中恰好出现一次）：

```golang
	if containsName(seen, "write_file") || !containsName(seen, "read_file") {
		t.Fatalf("the summary request carried %v, want the typed subagent's filtered table", seen)
	}
}
```

**Replace with**：

```golang
	if containsName(seen, "write_file") || !containsName(seen, "read_file") {
		t.Fatalf("the summary request carried %v, want the typed subagent's filtered table", seen)
	}
}

// handoffLLM answers every request with one sentence: what a summary request
// needs, and nothing a placement assertion can mistake for a skill.
type handoffLLM struct{}

func (handoffLLM) Execute(context.Context, []llm.Message, []*llm.Tool) (*llm.Result, error) {
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("handoff summary of the work so far")})
	return &llm.Result{Message: &msg}, nil
}

// TestExplicitSkillActivationSurvivesMidTurnCompaction pins that a turn opened
// with /<skill> keeps the skill's instructions through a mid-turn compaction.
// The live list the turn's requests are built from carries the activation as
// an ephemeral meta message (explicitSkillActivationMessage); the compactor
// re-attaches a skill the model loaded through the skill tool
// (assembly.preservedSkillInstructions) and must do the same for the one the
// user selected, or the rest of the turn runs without the instructions and
// nothing says so (owner 2026-12-21: /audit beside /btw, adjacent finding).
func TestExplicitSkillActivationSurvivesMidTurnCompaction(t *testing.T) {
	ctx := context.Background()
	const sid = "cli-skill-compact"
	skillPath := filepath.Join(t.TempDir(), "skills", "review", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(skillPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(skillPath, []byte("---\nname: review\ndescription: review changes\n---\nReview carefully, then stop.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r, sessions := newSideQuestionRunner(t, handoffLLM{}, sid)
	if _, err := sessions.Append(ctx, sid, "user", "review it"); err != nil {
		t.Fatal(err)
	}
	// The turn's request, built the way the agent builds it from the skills
	// the preload loaded, then one tool round of progress.
	preloaded, err := r.preloadExplicitSkills(WithExplicitSkillSelection(llm.WithAgentSessionID(ctx, sid), "review", skillPath))
	if err != nil {
		t.Fatal(err)
	}
	live, _, err := r.transcript.build(preloaded, []llm.ContentPart{llm.Text("review it")})
	if err != nil {
		t.Fatal(err)
	}
	live = append(live,
		llm.AssistantMessage([]llm.ContentPart{llm.Text("looking")}, llm.ToolCall{ID: "call-grep", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "grep", Arguments: `{}`}}),
		llm.ToolResultMessage("call-grep", llm.Text("tool output")),
	)
	if n := skillBodyCopies(live); n != 1 {
		t.Fatalf("the live list carries the skill body %d times, want the one activation", n)
	}
	// The production compaction service, forced as an over-threshold request.
	svc := CompactionService(r, sessions)
	summarize := svc.ConversationSummary(sid)
	if summarize == nil {
		t.Fatal("a loaded runner has no conversation summarizer")
	}
	replacement, ok, err := svc.TryCompactOnMessages(llm.WithAgentSessionID(ctx, sid), live, r.main.Tools(), sid, false, summarize, 1<<20)
	if err != nil || !ok {
		t.Fatalf("compaction did not run: ok=%v err=%v", ok, err)
	}
	if n := skillBodyCopies(replacement); n != 1 {
		t.Fatalf("the compacted context carries the skill body %d times, want 1: the rest of the turn would run without the skill it was opened with\nroles: %v", n, transcriptRolesText(replacement))
	}
	for _, msg := range replacement {
		if strings.Contains(msg.TextContent(), "Review carefully, then stop.") && (msg.Role != llm.RoleUser || !msg.IsMeta) {
			t.Fatalf("the re-attached skill is not a meta user message: (%s) meta=%v", msg.Role, msg.IsMeta)
		}
	}
}

// skillBodyCopies counts the messages that carry the test skill's body.
func skillBodyCopies(messages []llm.Message) int {
	n := 0
	for _, msg := range messages {
		if strings.Contains(msg.TextContent(), "Review carefully, then stop.") {
			n++
		}
	}
	return n
}

func transcriptRolesText(messages []llm.Message) string {
	out := make([]string, 0, len(messages))
	for _, msg := range messages {
		text := msg.TextContent()
		if len(text) > 40 {
			text = text[:40] + "…"
		}
		out = append(out, msg.Role+":"+"meta="+strconv.FormatBool(msg.IsMeta)+":"+text)
	}
	return strings.Join(out, " | ")
}
```
<!-- END EDIT run-test -->

<!-- BEGIN EDIT memory-test pkg/memory/pipeline_test.go -->
**Find**（在 `pkg/memory/pipeline_test.go` 中恰好出现一次）：

```golang
func TestParseStage1IsStrict(t *testing.T) {
```

**Replace with**：

```golang
// A skill a steer carries is the runner's own meta message for a skill the
// person selected by name — persisted, unlike the one a turn opens with, so
// the memory extraction does read its row. Its instructions are not something
// the person said either: the transcript leaves the message out by the lead
// the runner builds it from, as it does the compactor's preserved message.
func TestSerializeTranscriptForMemoriesLeavesOutASteersSkillActivation(t *testing.T) {
	block := "<skill>\n<name>review</name>\n<path>/s/review/SKILL.md</path>\nReview carefully.\n</skill>"
	activation := llm.UserMessage(llm.Text(llm.ExplicitSkillActivationLead + "review` skill for this request. Its full instructions are included below; follow them for this turn.\n\n" + block))
	activation.IsMeta = true
	out, err := serializeTranscriptForMemories([]llm.Message{activation, llm.UserMessage(llm.Text("remember this"))})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "Review carefully.") || strings.Contains(out, "The user selected the") {
		t.Fatalf("a steer's skill activation reached the memory transcript as something the user said: %q", out)
	}
	if !strings.Contains(out, "remember this") {
		t.Fatalf("the real user turn was lost: %q", out)
	}
}

func TestParseStage1IsStrict(t *testing.T) {
```
<!-- END EDIT memory-test -->

五个新测试：assembly 侧 `TestPreservedSkillExplicitSelectionIsKept`（runner 形状的 meta 消息 → 挂回一次、只有块、结构合法）、`TestPreservedSkillExplicitSelectionDedupesWithTheTool`（两种来源同一技能只留最新一份，两个方向）、`TestPreservedSkillExplicitSelectionNeedsTheRunnerAndABlock`（用户亲手敲的导语不是技能；有导语无块什么也不挂）；run 侧 `TestExplicitSkillActivationSurvivesMidTurnCompaction`（真实 preload → 真实 build → 真实 `CompactionService` 的中途 compaction → 替换历史仍带技能正文一次，且是 meta 用户消息）、memory 侧 `TestSerializeTranscriptForMemoriesLeavesOutASteersSkillActivation`（steer 形状的激活消息不进转写，真实用户行仍在）。

**Verify**：assembly 聚焦 → `TestPreservedSkillExplicitSelectionIsKept` **FAIL**（`Review carefully. appears 0 times, want 1`）、`TestPreservedSkillExplicitSelectionDedupesWithTheTool/the tool loaded it, then the person selected it` **FAIL**（`kept "Review twice." and dropped "Review once." not honored`；另一方向的子测试 PASS——那是跨来源去重的守卫，基线上本来成立）、`…NeedsTheRunnerAndABlock` 两个子测试 PASS，10 个既有 PASS。run 聚焦 → `TestExplicitSkillActivationSurvivesMidTurnCompaction` **FAIL**（`the compacted context carries the skill body 0 times, want 1: the rest of the turn would run without the skill it was opened with`），5 个既有 PASS（含三条字节/措辞钉子——常量拼接必须字节不变）。memory 聚焦 → `TestSerializeTranscriptForMemoriesLeavesOutASteersSkillActivation` **FAIL**（`a steer's skill activation reached the memory transcript as something the user said`），2 个既有 PASS。这就是基线上的复现；把输出贴进 Implementation Status。若 run 或 memory 的新测试在基线上 PASS，STOP：根因链与实际不符。

### Step 2: compactor 识别 runner 的激活消息

<!-- BEGIN EDIT assembly-doc pkg/assembly/service.go -->
**Find**（在 `pkg/assembly/service.go` 中恰好出现一次）：

```golang
// A source is recognized by what produced it, never by what it looks like:
// only the skill tool's own result carries an activation, and only this
// file's own earlier message carries earlier activations. Any other tool can
// return text that opens with <skill> — a file the model read, an MCP
// response — and that is content, not an instruction the conversation adopted.
func preservedSkillInstructions(messages []llm.Message, budget int, e llm.Estimator) []llm.Message {
```

**Replace with**：

```golang
// A source is recognized by what produced it, never by what it looks like:
// only the skill tool's own result carries an activation, only this file's own
// earlier message carries earlier activations, and only the runner's own meta
// message (llm.ExplicitSkillActivationLead) carries a skill the person
// selected by name — a turn opened with /<skill> … or a steer carrying one,
// whose instructions the live list holds as a message (the steer's copy is
// also a stored row; a turn-opening one is rebuilt per request). Any
// other tool can return text that opens with <skill> — a file the model read,
// an MCP response — and that is content, not an instruction the conversation
// adopted; nor does a message the person typed count, meta or not being the
// difference the lead alone cannot make.
func preservedSkillInstructions(messages []llm.Message, budget int, e llm.Estimator) []llm.Message {
```
<!-- END EDIT assembly-doc -->

<!-- BEGIN EDIT assembly-case pkg/assembly/service.go -->
**Find**（在 `pkg/assembly/service.go` 中恰好出现一次）：

```golang
				if !keep(preservedSkillOpen + parts[j]) {
					return preservedSkillMessage(kept)
				}
			}
		}
	}
	return preservedSkillMessage(kept)
}
```

**Replace with**：

```golang
				if !keep(preservedSkillOpen + parts[j]) {
					return preservedSkillMessage(kept)
				}
			}
		case msg.Role == llm.RoleUser && msg.IsMeta && strings.HasPrefix(text, llm.ExplicitSkillActivationLead):
			// The runner's message for a skill the person selected by name: a
			// lead paragraph, a blank line, then the one rendered block — the
			// same block the skill tool returns (a pinned test keeps the two
			// byte-identical), so the same name dedupe applies across sources.
			_, block, found := strings.Cut(text, "\n\n")
			if !found {
				continue
			}
			if !keep(strings.TrimSpace(block)) {
				return preservedSkillMessage(kept)
			}
		}
	}
	return preservedSkillMessage(kept)
}
```
<!-- END EDIT assembly-case -->

<!-- BEGIN EDIT memory-filter pkg/memory/pipeline.go -->
**Find**（在 `pkg/memory/pipeline.go` 中恰好出现一次）：

```golang
					strings.HasPrefix(text, llm.PreservedSkillLead) {
```

**Replace with**：

```golang
					strings.HasPrefix(text, llm.PreservedSkillLead) ||
					strings.HasPrefix(text, llm.ExplicitSkillActivationLead) {
```
<!-- END EDIT memory-filter -->

**Verify**：`gofmt -l cmd pkg` 空；assembly 聚焦 13 个顶层 ＋ 6 个子测试全 PASS；run 聚焦 6 个全 PASS；memory 聚焦 3 个全 PASS；整包五行 `ok`；`CGO_ENABLED=1 go build -tags fts5 ./...` exit 0。

### Step 3: 红绿对照

四处突变，每处只做一次、跑对应聚焦、记下输出、改回：

- **A 来源不命中**：新 case 的 `strings.HasPrefix(text, llm.ExplicitSkillActivationLead):` → `strings.HasPrefix(text, llm.ExplicitSkillActivationLead) && false:`。期望：assembly 的 `IsKept` 与 `DedupesWithTheTool/the tool loaded it…` **FAIL**，run 的 `TestExplicitSkillActivationSurvivesMidTurnCompaction` 也 **FAIL**（它走同一条真实保留逻辑），其余 PASS（同 Step 1）。
- **B 去掉 `IsMeta` 守卫**：新 case 的 `msg.Role == llm.RoleUser && msg.IsMeta && strings.HasPrefix(…)` → 去掉 `msg.IsMeta && `。期望：只有 `NeedsTheRunnerAndABlock/typed by the person` **FAIL**（`a message that is not the runner's activation was kept as a skill`）。
- **C 把整段文本当块**：`if !keep(strings.TrimSpace(block)) {` → 前面加一行 `_ = block`，并把 `keep(strings.TrimSpace(block))` 改成 `keep(text)`。期望：同 A——assembly 两条 ＋ run 的端到端测试 **FAIL**（导语段让 `<name>` 解析不出来，块被整体放弃）。
- **D 转写不剥导语**：`pkg/memory/pipeline.go` 新加的 `|| strings.HasPrefix(text, llm.ExplicitSkillActivationLead)` 删掉。期望：只有 `TestSerializeTranscriptForMemoriesLeavesOutASteersSkillActivation` **FAIL**（同 Step 1）。

**Verify**：四处改回后 `git diff --stat` 只含 Scope 的 7 个文件；三组聚焦全 PASS。把四次输出记进 Implementation Status。

### Step 4: 门禁

**Verify**：Commands 表全部通过（gofmt 空、三组聚焦、整包五行 ok、`go vet ./...` exit 0）。

## Test plan

- 新增（assembly，`pkg/assembly/service_test.go`）：
  - `TestPreservedSkillExplicitSelectionIsKept`——本缺陷的核心回归。
  - `TestPreservedSkillExplicitSelectionDedupesWithTheTool`——与技能工具结果跨来源去重、最新赢（两个方向）。
  - `TestPreservedSkillExplicitSelectionNeedsTheRunnerAndABlock`——导语本身不构成技能（非 meta；无块）。
- 新增（run，`pkg/run/compaction_test.go`）：`TestExplicitSkillActivationSurvivesMidTurnCompaction`——端到端：真实激活消息经真实 compaction 服务仍存活（本缺陷的真实复现）。
- 新增（memory，`pkg/memory/pipeline_test.go`）：`TestSerializeTranscriptForMemoriesLeavesOutASteersSkillActivation`——steer 带的技能激活不进转写（第二个缺口）。
- 既有范本：`TestPreservedSkillLocalCompactionKeepsIt`（`service_test.go:603`）、`TestOrchestrationAutoCompactsDuringTurnWithoutSnapshot`（`compaction_test.go:52`）。
- 验证：三组聚焦全 PASS；整包五行 ok。

## Done criteria

- [x] `gofmt -l cmd pkg` 空
- [x] `go test -tags fts5 -list 'TestPreservedSkill' ./pkg/assembly` 列出 13 个测试；聚焦命令 → 13 个顶层 PASS、`grep -c '^    --- PASS'` 为 6（新 4 ＋ 既有 2）
- [x] `go test -tags fts5 -list 'TestExplicitSkillActivation|TestSkillToolMatchesExplicitActivationByteForByte' ./pkg/run` 列出 6 个；聚焦命令 → 6 个 PASS
- [x] `go test -tags fts5 -list 'TestSerializeTranscriptForMemories' ./pkg/memory` 列出 3 个；聚焦命令 → 3 个 PASS
- [x] `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/llm ./pkg/assembly ./pkg/run ./pkg/memory ./pkg/architecture -count=1` → 五行 `ok`
- [x] `CGO_ENABLED=1 go vet -tags fts5 ./...` exit 0
- [x] `grep -c "ExplicitSkillActivationLead" pkg/llm/llm.go pkg/run/skills.go pkg/assembly/service.go pkg/memory/pipeline.go` 依次为 `2 / 1 / 2 / 1`（llm 与 assembly 各含一行注释）；`grep -c "Ephemeral = true" pkg/run/skills.go` 仍恰好 1 行
- [x] `git status --porcelain` 只列出 Scope 的 7 个文件
- [x] Implementation Status 记录了 Step 1 红输出与 Step 3 四次红输出
- [x] `grep -c '558-skill-activation-survives-compaction.md' plans/README.md` ≥ 1，且该行状态已改为 DONE（或由 reviewer 维护）

## STOP conditions

- 漂移检查前两条不为空且「Current state」任一摘录与活代码对不上；第三条不为空且被引摘录对不上。
- Step 1 的 `TestExplicitSkillActivationSurvivesMidTurnCompaction` 或 `TestSerializeTranscriptForMemoriesLeavesOutASteersSkillActivation` 在基线上 PASS（根因链与实际不符）。
- 任何一条字节/措辞钉子（`TestExplicitSkillActivationMessageNamesTheTurnContract`、`…CarriesNoToolVocabulary`、`TestSkillToolMatchesExplicitActivationByteForByte`）在 Step 1 后变红——常量拼接没有做到字节不变，停下修拼接而不是改钉子。
- 任何一步 Verify 失败两次（合理修正后仍失败）。
- 修复看起来需要改 Out of scope 的文件。

## Maintenance notes

- **以后谁会动这里**：任何新增「技能指令进上下文」的生产者（新的加载路径、新的消息形状）都要让 `preservedSkillInstructions`（compaction 后仍在）与 `serializeTranscriptForMemories`（不进记忆转写）认得它——否则那条路径的技能会在中途 compaction 后静默丢失，或以「用户说的话」进入记忆。认来源的凭据是 `pkg/llm` 里的导语常量，改导语要同时看 run、assembly、memory 三处（`PreservedSkillLead` 的注释是先例）。
- **评审要盯**：新 case 只在 `IsMeta` 用户消息上触发；块从第一个空行后截取，依赖 `explicitSkillActivationMessage` 的「导语段＝一段、然后空行、然后块」这一形状（有钉子测试锁住文本）；`keep` 的预算与去重对两种来源一视同仁。
- **有意不做**：导语段本身不挂回（「本轮」语义随 compaction 过期）；steer 带的技能在 compaction 侧同样受益，不为它单加 compaction 测试（同一条消息、同一个导语，`TestExplicitSkillActivationSurvivesMidTurnCompaction` 覆盖的是消息形状）；memory 侧只为 steer 加测试（`/<skill>` 开场的激活从不落盘，转写读不到）。
- **真实模型验收（留 owner / 有真机的执行者）**：TUI 里 `/audit <需要多轮工具调用的大任务>`，把窗口设小让中途 compaction 发生；compaction 卡之后问 `/btw 当前技能说明的第一句是什么？`，答案应引用 SKILL.md 正文首句而不是「不知道」。

## 评审记录

**Round 1（2026-12-21，零上下文 `plan` 子代理冷读；基线 `e9a0b735`；一次性 worktree 里逐块应用 7 块、按 Step 1 复现红、跑完 Commands 表与突变 A–C）→ APPROVE，4 条 MINOR 全部经本人复核后折入：**
- **F1** Done criteria 的 `ExplicitSkillActivationLead` 计数按字面不可满足（llm.go 与 service.go 各多一行注释）→ 改为 `grep -c` 期望 `2 / 1 / 2 / 1`。
- **F2** assembly 子测试总数是 6 不是 4（既有 `TestPreservedSkillRemoteCompaction` 占 2）→ 表格与 Done criteria 改为「新 4 ＋ 既有 2」。
- **F3** 计划写「更新 README 558 行」而行尚不存在 → 立项时已加行，改为「改为 DONE」＋ `grep -c` 判据。
- **F4（范围扩展）** 计划称「显式激活从不落盘、memory 读不到」——对 steer 带的激活不成立（`orchestration_llm.go:196` `Ephemeral=false`）：评审用只读探针实证该 part 原样进入 `serializeTranscriptForMemories`、`IsMeta` 置回 false。本人复现（Step 1 的 `TestSerializeTranscriptForMemoriesLeavesOutASteersSkillActivation` 基线红）后一并修：过滤条件加导语一项（Step 2），突变 D 钉住；这是 owner「相邻观察是缺陷必须立项」裁决范围内的同一导语缺口，并入本计划而不另立。
- 评审核实无缺陷的点：`strings.Cut(text, "\n\n")` 对真实文本稳健（导语段内无空行、`TrimSpace` 后首字符即导语）；块与技能工具结果逐字节相同（`:486` 钉子）→ `<name>` 去重与预算生效；生产代码里导语唯一生产者是 `skills.go:736`，在途 steer 的尾部本就被 `withProvisionalTail` 排除在 compaction 输入外，不会挂回两份；远程路径两种结果都无重复/丢失；与 556 零文件重叠、无矛盾。环境备注：基线已有 `pkg/gateway/dist/.gitkeep`，fresh worktree 拷 dist 用 `cp -R <主检出>/pkg/gateway/dist/. pkg/gateway/dist/`（避免嵌套成 `dist/dist`）。

**闭环（同一位评审，qoqo/Qwen4-Max；对 623 行含 memory 折入的定稿重放 9 块、引用其 A–D 与五包/vet 日志、另做落盘往返与 part 级过滤探针）→ APPROVE**：F1/F2/F4 CLOSED（计数 2/1/2/1、子测试 6、memory 红绿与突变 D 全部实证）；F3（README 558 行）由 dispatch 立项时补行后 CLOSED；F5（Step 4「两组」→「三组」）、F6（两段生产注释仍带「no stored row has」「both callers」的过度声明）已就地改字：`assembly-doc` 改为「the steer's copy is also a stored row; a turn-opening one is rebuilt per request」，`llm-lead` 改为三方契约（run / assembly / memory）「all three callers」。评审明示接受 part 级文本过滤（与既有 `PreservedSkillLead` 子句同类；typed 导语同样被剥是既有行为；证据文件写入用原始 messages，不变）。改字后重跑三组聚焦与五包门禁全绿。

## Implementation Status

**DONE（2026-12-21 execute＋tech lead 评审 APPROVE，0 修订轮）**

- **Worktree／分支**：`.worktrees/exec-558-skill-activation-survives-compaction`／同名分支（合并后已删除）；基线 `e9a0b735`（漂移检查三条为空）。
- **Commit**：`ca08eab5` → rebase 到 dev（556 之后）为 `dc34ae19` `fix(assembly): keep a user-selected skill through a mid-turn compaction`（`-s`，7 文件 +257/−6，全 in-scope）；已 `git merge --ff-only` 合入 dev（`df6e4c2b..dc34ae19`），未 push。
- **Executor**：qoqo/DeepSeek-Flash。
- **Step 1 红输出（executor 报告，基线）**：assembly `TestPreservedSkillExplicitSelectionIsKept`（`Review carefully. appears 0 times, want 1`）、`…DedupesWithTheTool/the tool loaded it, then the person selected it`（`kept "Review twice." and dropped "Review once." not honored`）；run `TestExplicitSkillActivationSurvivesMidTurnCompaction`（`the compacted context carries the skill body 0 times, want 1 …`）；memory `TestSerializeTranscriptForMemoriesLeavesOutASteersSkillActivation`（`a steer's skill activation reached the memory transcript as something the user said`）；其余（含三条字节/措辞钉子）PASS。
- **Step 3 突变红输出（executor 报告，均已改回）**：A 来源不命中 → assembly `IsKept` ＋ `Dedupes/the tool loaded it…` ＋ run 端到端 FAIL；B 去 `IsMeta` 守卫 → 恰 `NeedsTheRunnerAndABlock/typed by the person` FAIL；C 整段当块 → 同 A；D 转写不剥导语 → 恰 memory 新测试 FAIL。
- **偏差**：首次 `go build ./...` 因磁盘满失败，executor 执行 `go clean -cache` 后重跑（仅环境，未触碰仓库文件）。
- **tech lead 亲跑（worktree 内，commit `ca08eab5`）**：gofmt 空；`-list` 13 / 6 / 3；assembly 13 顶层 PASS ＋ 6 子测试 PASS、0 FAIL；run 6 PASS；memory 3 PASS；`pkg/llm`/`assembly`/`run`(56.0s)/`memory`/`architecture` 五行 `ok`；vet 0；`ExplicitSkillActivationLead` 计数 2/1/2/1、`Ephemeral = true` 1 行；status 干净；diff 全文与计划全部 EDIT 块逐块一致；抽检突变 B → 恰 `typed by the person` FAIL（已还原）。
- **合并后主树门禁**：见 556 的 Implementation Status（六包 ok、vet 0、gofmt 空）。
- **留 owner**：真实模型验收（TUI 小窗口 `/audit <需要多轮工具调用的大任务>` 中途 compaction 后 `/btw 当前技能说明的第一句是什么？` → 应引用 SKILL.md 正文首句）。
