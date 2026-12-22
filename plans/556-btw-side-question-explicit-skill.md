# Plan 556: `/btw` 旁路提问读到在途轮次显式选中的技能——`/audit …` 加载的 SKILL.md 正文进入旁路请求，位置与轮次自身请求相同

- **Generated and delivered by**: zhipuai/glm-5.4@max
- **Review rounds**: 0
- **Last review conclusion**: none

## Status

DONE（P1 / S / LOW；2026-12-21 execute＋tech lead APPROVE，commit `df6e4c2b` 已 ff-only 合入 dev；计划基线 `dev` `6f947032`，工作树对 in-scope 文件干净。来源：owner 2026-12-21 报障「隔离 qoqo/DeepSeek-Flash 的会话，一开始就加载了 audit 技能……但是 btw 里的回答说没有加载过 audit 技能……请定位根因并修复 bug」）

**漂移检查（任何一步之前；在 dispatch 建好的工作树里跑）**：

```bash
git diff --stat 6f947032 -- pkg/run/side_question.go pkg/run/side_question_test.go pkg/run/runner.go pkg/state/file_service.go pkg/architecture/cache_test.go
git status --porcelain -- pkg/run/side_question.go pkg/run/side_question_test.go pkg/run/runner.go pkg/state/file_service.go pkg/architecture/cache_test.go
git diff --stat 6f947032 HEAD -- pkg/run/skills.go pkg/run/transcript.go pkg/state/message_sync.go pkg/run/compaction.go pkg/run/orchestration_llm.go pkg/state/session_store.go pkg/state/rewind.go pkg/tui/chat_session.go pkg/turn/session.go pkg/run/orchestration_llm_test.go
```

期望：三条都为空（内容与基线一致；行号漂移不算）。第一条或第二条不为空 → 工作树里的 in-scope 文件与基线不同，对照「Current state」逐条比对摘录，任何摘录对不上即 STOP。第三条不为空 → 「Current state」引用的 out-of-scope 文件在基线之后变过，逐条重读被引摘录（`skills.go` 的 `Ephemeral`、`transcript.go:274-276` 的判据、`message_sync.go` 的跳过、`file_service.go` 之外的三处）并对不上即 STOP。dispatch 的工作树从 HEAD 建；HEAD 若已在 in-scope 文件上领先基线，第一条会显示出来。

## Why

owner 在一个隔离会话里用 `/audit 评审 266aa90 …` 开场：终端回放显示 `● Skill audit └ Loaded from …/.system/audit/SKILL.md`，主轮次也确实按 audit 技能工作了。同一轮进行中，owner 用 `/btw` 问「系统内置的 audit 技能是否有 code review 的 variant」，旁路回答却说「本会话里没有加载过 audit 的 SKILL.md 正文，只看得到它的描述」，并建议「在主对话里 skill(audit) 后按它的 variant 表选」。**旁路回答是错的**：技能已加载、全文就在这一轮自身的请求里，只是 `/btw` 的请求看不到。后果：`/btw` 在最需要它的时刻（一轮 `/audit`、`/improve`、`/review-plan` 的工作进行中）对「当前技能说了什么」这类问题一律答「不知道」，还会给出错误建议；同样走 `sideQuestionPrefix` 的提示建议（`sideQuestionSummarizer`，`pkg/run/compaction.go:510-527`）在同一情形下也读不到技能。默认权限模式下这类轮次停在审批门是常态，而「停在审批门时提问」正是 `/btw` 的既定场景（`TestSideQuestionAnswersAnUnansweredCallWithAPlaceholder`、`sideQuestionHistory` 的注释都以它为前提）——owner 的现象在那个最常见的时刻原样复现。

### 根因链（已逐环核实）

1. `/audit …` 到达表面 → 技能命令登记选择（TUI：`pkg/tui/chat_session.go:3588-3591` `run.WithExplicitSkillSelection(agBase, skillName, skillPath)`；gateway 同理）→ `Runner.RunContent` → `r.preloadExplicitSkills(ctx)`（`pkg/run/runner.go:1696`）读盘、画 Skill 卡，把激活内容种进这一轮的 ctx（`WithExplicitSkillActivations`，`pkg/run/skills.go:562-578`）。
2. `transcriptSession.build`（`pkg/run/transcript.go:222-229`、`:276-286`）在**本轮用户消息之前**追加 `explicitSkillActivationMessage(activation)`——一条 `IsMeta=true`、**`Ephemeral=true`** 的消息（`pkg/run/skills.go:728-751`，注释原话：「Rebuilt from the slash-command context on every request, so it must never be persisted」）。所以轮次自身的每个请求都带全文。
3. 存储层从不写它：`pkg/state/message_sync.go:126-128`（`appendMessage` 对 `Ephemeral` 直接返回）与 `:497-512`（`stripUnpersistedMessages`）。这是**有记录的设计取舍**（重试会累积副本；与 pre-pipeline 用户行错位导致 `AppendMessageSequence` 重贴整轮），由 `TestExplicitSkillActivationMessageIsEphemeral`（`pkg/run/orchestration_llm_test.go:1433`）钉住。本计划**不动**这条取舍。
4. `run.AskSideQuestion` → `sideQuestionPrefix`（`pkg/run/side_question.go:130-148`）＝ `transcript.head(ctx)` ＋ `sideQuestionHistory` ＝ `ListTranscriptMessagesWithRefs` 读到的**已落盘行**。激活消息不是行 → 旁路请求里没有它；旁路模型只看得到系统提示词技能目录里的**描述**。这正是它答「只看得到它的描述」的原因。
5. 真实会话数据（只读 sqlite，`~/.forebrain/state/forebrain.state.sqlite`）：会话 `cli-358ab18f-1de3-4ad6-be0d-63c6a50bc692`、run `b3ed4609-…`——行 921603 用户行（content `/audit 评审 266aa90 …`，parts `评审 266aa90 …`）、行 921604 已落盘的 `<forebrain_environment_context>` meta 行（8661 B）、随后 assistant/reasoning/tool 行；**0 行**含激活导语「The user selected the」或 SKILL.md 正文「Audit and planning workflows」。

**被排除的竞争解释**：① 技能没加载——Skill 卡与轮次请求（Step 1 测试可见）都带全文；② 旁路读错了会话——旁路请求带的是本会话的用户行与工具行；③ 环境附言也丢了——行 921604 已落盘，不受影响（`promptCacheEnvironmentMessage` 不设 `Ephemeral`）；④ 模型幻觉——请求里确实没有正文，DeepSeek-Flash 是照它看到的作答，换任何模型结果一样；⑤ steer 带技能的情形——steer 的激活是**落盘**的（`pkg/run/orchestration_llm.go:196` `msg.Ephemeral = false`），旁路看得到，不在本计划范围。

### 复现（先于修复）

Step 1 的 `TestSideQuestionReadsTheInFlightTurnsExplicitSkill` 在基线 `6f947032` 上的输出（行号以实际为准）：

```
--- FAIL: TestSideQuestionReadsTheInFlightTurnsExplicitSkill (0.02s)
    side_question_test.go:492: the side request must carry the turn's skill activation ahead of its user row; message 4 is {"Role":"assistant","Parts":[{"Type":"text","Text":"it compacts conversations",…}],"IsMeta":false,"Ephemeral":false}, want {"Role":"user","Parts":[{"Type":"text","Text":"The user selected the `review` skill for this request. …","IsMeta":true,"Ephemeral":true}
```

轮次请求里有激活消息（`Ephemeral:true`），旁路请求里用户行 `review it` 之前是上一轮的答 `it compacts conversations`——没有激活。Step 2 之后同一测试 PASS。

### 现有测试为什么没抓到

`TestSideQuestionRequestStartsLikeTheConversation`（`pkg/run/side_question_test.go:98`）逐字节比对轮次请求与旁路请求，但那一轮**没有显式技能**（没有 ephemeral 消息），两者本来就一致；缺口只在 `/<skill>` 开场的轮次出现。

## Design（修法与取舍）

**让旁路请求带上在途轮次的激活消息，放在轮次自身请求放它的位置。**

- **记录在哪**：Runner 上一个按会话键的记录板 `turnActivationBoard`（自有锁；零值可用）。`RunContent` 在 `preloadExplicitSkills` 成功后、`main.Run` 之前登记（`beginTurnActivations`），轮次返回时清除——**但停在审批门（`IsRequiresAction`）时不清**：停驻的仍是会话的这一轮，等待时提问正是旁路提问的时刻，重放快照里也仍带着激活。
- **谁结束一条记录**：会话的**下一轮**（非 resume 的 `RunContent`）在入口先清除上一轮留下的记录（`endTurnActivations`；resume 与同一 Runner 上的子代理 run 不清——子代理经 `withoutExplicitSkills` 既不登记也不碰父会话的键）。审批门的 resume 不覆盖已有记录：首次尝试的记录仍指向轮次用户行，而停驻后最新行是 tool_calls 行，新记录找不到它；resume **接管这条记录的结束**（无论它带不带技能选择）——恢复后的轮次正常返回时记录清除，再次停驻则继续保留。进程重启后 resume 没有记录、表面又带了选择时才重新登记（位置可能落到末尾，见 Maintenance）。
- **放在哪**：轮次的用户行之前（与 `build` 一致）。行由 id 定位，所以 `state.TranscriptEntry` 新增 `RowID`（`ListTranscriptMessagesWithRefs` 从 `storedMessage.ID` 填）。运行开始时读两个事实：`LastTranscriptRowID`（`startRowID`）与 `LatestUserMessageRowID`；若用户行就是最新行（每个表面都在 run 之前写好它：`turn.PersistUserTurn` 的调用方 `pkg/tui/chat_session.go:3570`（同一函数 `:3588-3591` 把技能选择放进 agent ctx）、`pkg/gateway/server.go:2667,2776`、`pkg/gateway/run_control.go:1659`、`pkg/gateway/channels.go:543`、`pkg/process/worker_cli.go:101`），记 `userRowID`。定位时按 id 找到后还要用 **`build` 自己的判据**复核（`transcript.go:274-276`：轮次输入文本包含该行文本，`turnOwnsRow`）——不经表面进入的 run（`RunText`、hook）落在一个「最新行是更早的用户消息」的会话上时，位置猜中也不算。复核不过或 id 已被 compaction 替换 → 找 `startRowID` 之后第一条真实用户行（无表面行的 run 在首次 flush 写它）；仍没有 → 放在已落盘历史之后、问题之前。晚到总比缺席好。
- **为什么不落盘激活消息**：见根因链第 3 条，有测试钉住的设计取舍；steer 路径落盘是因为把激活带来的那条 steer 本身就落盘在那个位置。
- **为什么不是简单追加到末尾**：540 的承重设计是「请求以会话自身请求的字节开头」以复用前缀缓存；放对位置＝与在途请求逐字节相同的前缀（只多出问题）。追加到末尾从用户行起就失去缓存，在途的工具结果要全价重读。
- **生命周期语义**：轮次正常返回（答完、出错、被取消）后记录清除；停在审批门时保留到会话的下一轮开始。之后（下一轮起）的 `/btw` 读到的是「会话这一轮会读到的」：没有上一轮的激活（技能是 per-turn 契约，`explicitSkillActivationMessage` 原文「follow them for this turn」）。这与主对话的视角一致。
- **行读不到时**（`LastTranscriptRowID` 出错）：记录标 `startKnown=false`，旁路请求不做任何搜索、激活放已落盘历史之后——绝不把激活插到会话第一条用户消息之前。
- **Runner 字段棘轮**：`pkg/architecture` 的 `TestRunnerOnlyShrinks` 把 `runnerFields` 钉在 28，新增字段必须把基线提到 29 并写明理由（先例：`attemptLedger`「28 fields (was 27)」注释，`cache_test.go:1011-1015`）。本计划照先例提基线，不绕过（把板子塞进 `transcriptSession` 值类型会在 fork 分支的拷贝里丢失，是隐式耦合）。

## Current state

- `pkg/run/side_question.go:130-148` `sideQuestionPrefix`：head ＋ `sideQuestionHistory`，再 `withPendingToolResults`。`:150-165` `sideQuestionHistory`（注释以「停在审批门时提问」为设计前提）：`ListTranscriptMessagesWithRefs` → `rehydrateImageReferences` → `[]llm.Message`（行 id 在这里丢掉）。摘录：

```golang
func (t transcriptSession) sideQuestionHistory(ctx context.Context, sessionID string) ([]llm.Message, error) {
	entries, err := t.store.ListTranscriptMessagesWithRefs(ctx, sessionID, 5000)
	if err != nil {
		return nil, err
	}
	transcript := rehydrateImageReferences(ctx, t.resolver, entries, t.mediaKindsFor(ctx, entries), t.pageCount)
	if len(transcript) == 0 {
		transcript = []llm.Message{}
	}
	return transcript, nil
}
```

- `pkg/run/runner.go:1696-1702`：`preloaded, err := r.preloadExplicitSkills(ctx)` → 失败即返回 → `res, err := main.Run(preloaded, parts...)`。`:258-259` 字段 `tools *tool.State`、`mu runnerLocks`（新字段插在这两者之间，棘轮基线随之 +1）。
- `pkg/run/skills.go:549-552` `explicitSkillActivation{SkillName, Content}`；`:562-606` ctx 存取（`WithExplicitSkillActivations` / `explicitSkillActivationsFromContext`）；`:728-751` `explicitSkillActivationMessage(activation) llm.Message`（每次调用新建消息；`IsMeta`、`Ephemeral`）。
- `pkg/run/transcript.go:211-292` `build`：`:222` 读激活；`:263-287` 决定它们相对本轮用户行的位置；`:274-276` 是 `turnOwnsRow` 复用的判据原文：

```golang
		lastText := llm.TextContent(transcript[len(transcript)-1].Parts...)
		curText := llm.TextContent(currentUser.Parts...)
		if lastText != "" && strings.Contains(curText, lastText) {
```

- `pkg/state/file_service.go:820-825` `TranscriptEntry{Message, FileRefs}`（所有构造都是键值字面量，加字段不破坏任何调用方）；`:904-907` 其构造处。`pkg/state/session_store.go:2437-2451` `LastTranscriptRowID`（最新可见行，0 表示没有）；`pkg/state/rewind.go:347-373` `LatestUserMessageRowID`（最新非 meta 用户行）。`listProjectedMessageRows`（`session_store.go:2620-2677`）给 compaction 重建的行负 id、之后的真实行保留原 id——所以按 id 定位在投影下也成立，被替换的行找不到就是找不到。
- `pkg/architecture/cache_test.go:1011-1017`：`// 28 fields (was 27): attemptLedger …` ＋ `runnerFields = 28`。同文件 `TestTestFilesCorrespondToProductionFiles` 要求 X_test.go 配 X.go——本计划不新建文件。
- 惯例：注释写「为什么」不写「做了什么」，引用测试名与计划号；`gofmt`；直接 `go` 命令需 `PKG_CONFIG_PATH`（见下）。测试夹具范本：`newSideQuestionRunner`（`pkg/run/side_question_test.go:67-89`，两行已落盘历史：`what does the service do?` / `it compacts conversations`）、`sideQuestionScriptLLM`（`:19-64`，`reply(n)` 返回 `*llm.Result`——**不能返回 nil**，链会解引用）、`writeProbeSkill`（`orchestration_llm_test.go:6335`）。

## Commands you will need

| Purpose | Command | Expected on success |
|---|---|---|
| gofmt | `gofmt -l cmd pkg` | 空输出 |
| 聚焦测试 | `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -run 'TestSideQuestion\|TestTurnActivationPosition' -count=1 -v` | 10 个顶层 `--- PASS`（5 个既有 ＋ 5 个新）＋ `TestTurnActivationPosition` 7 个子测试 PASS，0 FAIL |
| 并发 | 见下方项目符号 | `ok`，无 DATA RACE |
| 整包 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run ./pkg/state ./pkg/architecture -count=1` | 三行 `ok`（`pkg/run` ≈ 57s） |
| vet | `CGO_ENABLED=1 go vet -tags fts5 ./...` | exit 0（无输出） |

表格单元格里的 `\|` 是 Markdown 转义——命令里写 `|`（下面两条可直接复制）：

- 聚焦：`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -run 'TestSideQuestion|TestTurnActivationPosition' -count=1 -v` → **10 个顶层 PASS**（5 个既有 ＋ 5 个新）＋ `TestTurnActivationPosition` **7 个子测试 PASS**，0 FAIL。先 `go test -tags fts5 -list 'TestSideQuestion|TestTurnActivationPosition' ./pkg/run` 应列出恰好 10 个 `Test…`（少了说明模式没对上，不要继续）。
- 并发：`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 -race ./pkg/run -run 'TestSideQuestion|TestTurnActivationPosition|TestPreloadExplicitSkill|TestExplicitSkillActivation' -count=1` → `ok`，无 DATA RACE；`-list` 同模式应列出 18 个。

（fresh worktree 接线：`third_party/libtokenizers`、`third_party/pdfium` 从主检出 symlink；`pkg/gateway/dist` 从主检出拷入——`pkg/architecture` 需要。`third_party/silk` 是仓库内源码，不要动。）

## Scope

**In scope**（只改这些文件）：
- `pkg/run/side_question.go`
- `pkg/run/side_question_test.go`
- `pkg/run/runner.go`
- `pkg/state/file_service.go`
- `pkg/architecture/cache_test.go`

**Out of scope**（不要碰，即便看起来相关）：
- `pkg/run/skills.go` `explicitSkillActivationMessage` 的 `Ephemeral=true` 与 `pkg/state/message_sync.go` 对 ephemeral 的跳过——有记录的设计取舍，有测试钉住；改它才是回归。
- `conversationSummarizer`（`pkg/run/compaction.go:465-497`，compaction 摘要请求）：摘要请求不是「会话的下一轮请求」，compaction 之后激活仍由 ctx 重建进在途请求；见 Maintenance notes。
- `pkg/tui`、`pkg/gateway`、`editors/`：三端 `/btw` 面板与 REST 路由不变；它们调用的是 `Core.AskSideQuestion`，修复在引擎内。
- 系统技能文件 `~/.forebrain/skills/.system/audit/SKILL.md`：本缺陷与技能内容无关。

## Git workflow

- 由 dispatch 在 `.worktrees/<短 kebab 名>` 下从 HEAD 建隔离工作树；**不要** push、不要合并进 owner 的 `dev`。
- 一个逻辑单元一次提交，Conventional Commits、简短、`-s` 签名（`git log` 先例：`feat(turn): answer /btw beside the conversation without entering it`）。建议：`fix(run): let /btw read the turn's explicit skill activations`。若项目规则或 operator 禁止提交，留在工作树并说明。
- 完成后按计划更新 `plans/README.md` 的 556 行（被 reviewer 派发且被告知由其维护索引时除外）。

## Steps

### Step 1: 回归测试（先红）

<!-- BEGIN EDIT test-import pkg/run/side_question_test.go -->
**Find**（在 `pkg/run/side_question_test.go` 中恰好出现一次）：

```golang
import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
)
```

**Replace with**：

```golang
import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)
```
<!-- END EDIT test-import -->

<!-- BEGIN EDIT test-cases pkg/run/side_question_test.go -->
**Find**（在 `pkg/run/side_question_test.go` 中恰好出现一次）：

```golang
	if _, err := AskSideQuestion(ctx, loaded, "cli-btw-fail", "why?", nil); err == nil || err.Error() != "provider down" {
		t.Fatalf("a failed request came back as %v", err)
	}
}
```

**Replace with**：

```golang
	if _, err := AskSideQuestion(ctx, loaded, "cli-btw-fail", "why?", nil); err == nil || err.Error() != "provider down" {
		t.Fatalf("a failed request came back as %v", err)
	}
}

// explicitSkillActivationPrefix opens the message a user-selected skill's
// instructions travel in (explicitSkillActivationMessage). No stored row ever
// carries it: the message is rebuilt from the slash context on every request.
const explicitSkillActivationPrefix = "The user selected the `"

// TestSideQuestionReadsTheInFlightTurnsExplicitSkill pins what a side question
// asked while a /<skill> turn is running reads: the skill instructions the
// turn's own request carries. They are an ephemeral message — never stored
// (TestExplicitSkillActivationMessageIsEphemeral) — so the stored rows alone
// do not have them, and a side request built from the rows alone answered that the
// session never loaded the skill (owner 2026-12-21: /btw beside /audit). The
// side request carries the same message where the turn's request put it: ahead
// of the turn's user row, which every surface stores before the run begins.
func TestSideQuestionReadsTheInFlightTurnsExplicitSkill(t *testing.T) {
	ctx := context.Background()
	const sid = "cli-btw-skill"
	skillPath := filepath.Join(t.TempDir(), "skills", "review", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(skillPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(skillPath, []byte("---\nname: review\ndescription: review changes\n---\nReview the change, then stop.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	model := &sideQuestionScriptLLM{}
	r, sessions := newSideQuestionRunner(t, model, sid)
	// The surface stored this turn's user row before the run began
	// (turn.PersistUserTurn); nothing of the run itself is stored yet.
	if _, err := sessions.Append(ctx, sid, "user", "review it"); err != nil {
		t.Fatal(err)
	}
	model.reply = func(n int) *llm.Result {
		if n == 0 {
			// Beside the turn's first request, while it is in flight.
			if _, err := AskSideQuestion(ctx, r, sid, "which skill did the user select?", nil); err != nil {
				t.Fatalf("side question: %v", err)
			}
		}
		msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("plain answer")})
		return &llm.Result{Message: &msg}
	}
	runCtx := WithExplicitSkillSelection(llm.WithAgentSessionID(ctx, sid), "review", skillPath)
	if _, err := RunText(r, runCtx, "review it"); err != nil {
		t.Fatal(err)
	}
	turn := model.recorded(t, 0)
	side := model.recorded(t, 1)
	activation := -1
	for i, msg := range turn.messages {
		if strings.HasPrefix(msg.TextContent(), explicitSkillActivationPrefix) {
			activation = i
		}
	}
	if activation < 0 {
		t.Fatal("the turn's request does not carry the skill activation")
	}
	want, _ := json.Marshal(turn.messages[activation])
	for i := 1; i < len(side.messages); i++ {
		if msg := side.messages[i]; msg.Role != llm.RoleUser || msg.IsMeta || msg.TextContent() != "review it" {
			continue
		}
		// The turn's stored user row: the activation sits right ahead of it.
		got, _ := json.Marshal(side.messages[i-1])
		if string(got) != string(want) {
			t.Fatalf("the side request must carry the turn's skill activation ahead of its user row; message %d is %s, want %s", i-1, got, want)
		}
		return
	}
	t.Fatal("the side request does not carry the turn's user row")
}

// TestSideQuestionSkillActivationsEndWithTheTurn pins the record's other two
// sides. A run entered without a surface row (RunText, a hook) stores its user
// row at its first flush, so a question asked beside its first request finds
// no row to place the activations ahead of and gets them after everything
// stored — present, ahead of the question. And the record is the turn's: once
// the turn returns, a side question reads what the conversation's next turn
// would, nothing — and no row of the transcript ever carries the activations.
func TestSideQuestionSkillActivationsEndWithTheTurn(t *testing.T) {
	ctx := context.Background()
	const sid = "cli-btw-skill-end"
	skillPath := filepath.Join(t.TempDir(), "skills", "review", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(skillPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(skillPath, []byte("---\nname: review\ndescription: review changes\n---\nReview the change, then stop.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	model := &sideQuestionScriptLLM{}
	r, sessions := newSideQuestionRunner(t, model, sid)
	model.reply = func(n int) *llm.Result {
		if n == 0 {
			if _, err := AskSideQuestion(ctx, r, sid, "which skill did the user select?", nil); err != nil {
				t.Fatalf("side question: %v", err)
			}
		}
		msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("plain answer")})
		return &llm.Result{Message: &msg}
	}
	runCtx := WithExplicitSkillSelection(llm.WithAgentSessionID(ctx, sid), "review", skillPath)
	if _, err := RunText(r, runCtx, "review it"); err != nil {
		t.Fatal(err)
	}
	// The chain's own context sits ahead of the conversation; what this pins
	// is the tail: the stored answer the fixture began with, then the
	// activation, then the question — nothing of the turn was stored when it
	// was asked, so there was no row to place the activation ahead of.
	beside := model.recorded(t, 1)
	tail := beside.messages[len(beside.messages)-3:]
	if stored := tail[0]; stored.Role != llm.RoleAssistant || stored.TextContent() != "it compacts conversations" {
		t.Fatalf("ahead of the activation = (%s) %q, want the stored answer", stored.Role, stored.TextContent())
	}
	if act := tail[1]; act.Role != llm.RoleUser || !strings.HasPrefix(act.TextContent(), explicitSkillActivationPrefix) {
		t.Fatalf("ahead of the question = (%s) %q, want the skill activation", act.Role, act.TextContent())
	}
	if last := tail[2]; last.Role != llm.RoleUser || !strings.HasSuffix(last.TextContent(), "\n\nwhich skill did the user select?") {
		t.Fatalf("the activation must sit ahead of the question, got (%s) %q", last.Role, last.TextContent())
	}
	// The turn returned: the next side question is the next turn's reading.
	if _, err := AskSideQuestion(ctx, r, sid, "and now?", nil); err != nil {
		t.Fatal(err)
	}
	after := model.recorded(t, model.count()-1)
	for i, msg := range after.messages {
		if strings.Contains(msg.TextContent(), explicitSkillActivationPrefix) {
			t.Fatalf("message %d carries a skill activation after the turn returned", i)
		}
	}
	rows, err := sessions.ListRecentMessages(ctx, sid, 50)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if strings.Contains(row.Content, explicitSkillActivationPrefix) || strings.Contains(row.PartsJSON, explicitSkillActivationPrefix) {
			t.Fatalf("a transcript row carries the skill activation: %+v", row)
		}
	}
}

// TestSideQuestionReadsTheSkillsOfATurnParkedAtAGate pins the record's life
// across an approval gate: a turn that stops at one is still the
// conversation's turn — the question asked while it waits is a side
// question's own moment (TestSideQuestionAnswersAnUnansweredCallWithAPlaceholder)
// — so the activations outlive RunContent's return with RequiresActionError,
// still ahead of the turn's user row — beside the resumed run's own first
// request too. Resumed to its end, the turn is over and so is its record; the
// next turn of the conversation is a new one, and reads nothing of the one
// before it.
func TestSideQuestionReadsTheSkillsOfATurnParkedAtAGate(t *testing.T) {
	ctx := context.Background()
	const sid = "cli-btw-skill-gate"
	skillPath := filepath.Join(t.TempDir(), "skills", "review", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(skillPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(skillPath, []byte("---\nname: review\ndescription: review changes\n---\nReview the change, then stop.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	model := &sideQuestionScriptLLM{}
	r, sessions := newSideQuestionRunner(t, model, sid)
	if _, err := sessions.Append(ctx, sid, "user", "review it"); err != nil {
		t.Fatal(err)
	}
	// Every write is a question, and the question is the gate the turn parks
	// at. The write names the workspace: one outside it is refused by the
	// workspace guard before anyone is asked.
	target := filepath.Join(r.workspaceRoot(), "btw-gate.txt")
	r.tools.SetActionHook(func(context.Context, string, any) (string, bool, error) {
		return "act-1", true, nil
	})
	turnRequests := 0
	model.reply = func(n int) *llm.Result {
		if QuerySourceFromContext(model.recorded(t, n).ctx) != SideQuestionSource {
			turnRequests++
			switch turnRequests {
			case 1:
				call := llm.AssistantMessage(nil, llm.ToolCall{ID: "call-write", Type: llm.ToolTypeFunction,
					Function: llm.FunctionCall{Name: "write_file", Arguments: `{"file_path":` + strconv.Quote(target) + `,"content":"x"}`}})
				return &llm.Result{Message: &call}
			case 2:
				// The resumed run's first request is in flight: asked beside
				// it, the activation is still ahead of the turn's user row —
				// a resumed run is the same turn, and must not read as a new
				// one that cleared the record.
				if _, err := AskSideQuestion(ctx, r, sid, "beside the resumed run?", nil); err != nil {
					t.Fatalf("side question beside the resumed run: %v", err)
				}
				beside := model.recorded(t, model.count()-1).messages
				act := -1
				for i, msg := range beside {
					if strings.HasPrefix(msg.TextContent(), explicitSkillActivationPrefix) {
						act = i
					}
				}
				if act < 0 || act+1 >= len(beside) || beside[act+1].Role != llm.RoleUser || beside[act+1].IsMeta || beside[act+1].TextContent() != "review it" {
					t.Fatalf("beside the resumed run the activation must sit right ahead of the user row (activation at %d)", act)
				}
			}
		}
		msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("plain answer")})
		return &llm.Result{Message: &msg}
	}
	runCtx := WithExplicitSkillSelection(llm.WithAgentSessionID(ctx, sid), "review", skillPath)
	_, err := RunText(r, runCtx, "review it")
	var rae *tool.RequiresActionError
	if !errors.As(err, &rae) || rae == nil {
		t.Fatalf("the turn did not park at the gate: %v", err)
	}
	// Beside the parked turn.
	if _, err := AskSideQuestion(ctx, r, sid, "which skill did the user select?", nil); err != nil {
		t.Fatal(err)
	}
	side := model.recorded(t, 1)
	var activation string
	for i, msg := range side.messages {
		if strings.HasPrefix(msg.TextContent(), explicitSkillActivationPrefix) {
			activation = msg.TextContent()
			if next := side.messages[i+1]; next.Role != llm.RoleUser || next.IsMeta || next.TextContent() != "review it" {
				t.Fatalf("the activation must sit right ahead of the parked turn's user row, got (%s) %q", next.Role, next.TextContent())
			}
		}
	}
	if !strings.Contains(activation, "Review the change, then stop.") {
		t.Fatal("the side request beside the parked turn does not carry the turn's skill activation")
	}
	// Approved, the turn resumes to its end — the surface submits the resume
	// without the skill selection; beside its first request the activation is
	// still there (checked in the reply hook above). The turn is over: so is
	// its record.
	resumeCtx := tool.WithApprovedActionID(tool.WithToolApprovalResume(
		llm.WithAgentSessionID(ctx, sid), &tool.ToolApprovalResumeState{Session: rae.SessionSnapshot}), "act-1")
	if _, err := RunText(r, resumeCtx, "review it"); err != nil {
		t.Fatalf("resume: %v", err)
	}
	if _, err := AskSideQuestion(ctx, r, sid, "and the resume?", nil); err != nil {
		t.Fatal(err)
	}
	for i, msg := range model.recorded(t, 4).messages {
		if strings.HasPrefix(msg.TextContent(), explicitSkillActivationPrefix) {
			t.Fatalf("message %d carries the finished turn's skill activation", i)
		}
	}
	// The next turn is a new one, and reads nothing of the one before it.
	if _, err := RunText(r, llm.WithAgentSessionID(ctx, sid), "thanks"); err != nil {
		t.Fatal(err)
	}
	if _, err := AskSideQuestion(ctx, r, sid, "and now?", nil); err != nil {
		t.Fatal(err)
	}
	for i, msg := range model.recorded(t, model.count()-1).messages {
		if strings.HasPrefix(msg.TextContent(), explicitSkillActivationPrefix) {
			t.Fatalf("message %d carries the previous turn's skill activation", i)
		}
	}
}
```
<!-- END EDIT test-cases -->

三个新测试（第四个 `TestTurnActivationPosition` 引用 Step 2 的新类型，Step 2 末尾再加）：`TestSideQuestionReadsTheInFlightTurnsExplicitSkill`（生产路径：表面先写用户行；在轮次首个请求进行中提问；断言旁路请求里该用户行**前一条**与轮次请求里的激活消息逐字节相等）、`TestSideQuestionSkillActivationsEndWithTheTurn`（无表面行的 run 在首次 flush 前被问 → 激活在已落盘历史之后、问题之前；轮次返回后再问 → 无激活；transcript 任何行都不含激活导语）、`TestSideQuestionReadsTheSkillsOfATurnParkedAtAGate`（轮次停在审批门——`write_file` 的每次写都经 action hook 发问——`RunText` 以 `IsRequiresAction` 返回后仍能问到激活、位置仍在用户行之前；批准后以 `WithToolApprovalResume` 恢复（resume **不带**技能选择，表面就是这么提交的），在恢复后轮次的首个请求进行中再问——激活仍在用户行之前（resume 不是新轮次）；恢复到结束后再问无激活；会话的下一轮不带技能 → 仍无激活）。

**Verify**：`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -run 'TestSideQuestion' -count=1 -v` → 三个新测试 **FAIL**：`TestSideQuestionReadsTheInFlightTurnsExplicitSkill`（`the side request must carry the turn's skill activation ahead of its user row`）、`TestSideQuestionSkillActivationsEndWithTheTurn`（`ahead of the activation = (user) "what does the service do?", want the stored answer`）、`TestSideQuestionReadsTheSkillsOfATurnParkedAtAGate`（`the side request beside the parked turn does not carry the turn's skill activation`），其余 **5 个** `TestSideQuestion*` PASS。这就是基线上的复现；把输出贴进 Implementation Status。若任一新测试意外 PASS，STOP：基线行为与根因链不符。

### Step 2: 行 id、Runner 记录板、旁路请求放置

<!-- BEGIN EDIT entry-rowid pkg/state/file_service.go -->
**Find**（在 `pkg/state/file_service.go` 中恰好出现一次）：

```golang
// TranscriptEntry pairs a parsed message with its file reference infos
// extracted from the raw PartsJSON.
type TranscriptEntry struct {
	Message  llm.Message
	FileRefs []FileRefInfo
}
```

**Replace with**：

```golang
// TranscriptEntry pairs a parsed message with its file reference infos
// extracted from the raw PartsJSON.
type TranscriptEntry struct {
	Message  llm.Message
	FileRefs []FileRefInfo
	// RowID is the stored row the entry was read from, so a reader that places
	// something beside the history can address a row by identity rather than
	// by position. A row a compaction checkpoint rebuilt carries the negative
	// id that projection gives it (listProjectedMessageRows).
	RowID int64
}
```
<!-- END EDIT entry-rowid -->

<!-- BEGIN EDIT entry-rowid-fill pkg/state/file_service.go -->
**Find**（在 `pkg/state/file_service.go` 中恰好出现一次）：

```golang
		out = append(out, TranscriptEntry{
			Message:  msg,
			FileRefs: ExtractFileRefInfos(row.PartsJSON),
		})
```

**Replace with**：

```golang
		out = append(out, TranscriptEntry{
			Message:  msg,
			FileRefs: ExtractFileRefInfos(row.PartsJSON),
			RowID:    row.ID,
		})
```
<!-- END EDIT entry-rowid-fill -->

<!-- BEGIN EDIT side-import pkg/run/side_question.go -->
**Find**（在 `pkg/run/side_question.go` 中恰好出现一次）：

```golang
import (
	"context"
	"errors"
	"log/slog"
	"strings"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
)
```

**Replace with**：

```golang
import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)
```
<!-- END EDIT side-import -->

<!-- BEGIN EDIT side-prefix pkg/run/side_question.go -->
**Find**（在 `pkg/run/side_question.go` 中恰好出现一次）：

```golang
	prefix := make([]llm.Message, 0, len(head)+len(history)+1)
	prefix = append(prefix, head...)
	prefix = append(prefix, history...)
	return withPendingToolResults(prefix, sideQuestionPendingResult), tools, nil
```

**Replace with**：

```golang
	prefix := make([]llm.Message, 0, len(head)+len(history)+1)
	prefix = append(prefix, head...)
	prefix = append(prefix, r.withTurnActivations(sessionID, history)...)
	return withPendingToolResults(prefix, sideQuestionPendingResult), tools, nil
```
<!-- END EDIT side-prefix -->

<!-- BEGIN EDIT side-history-and-board pkg/run/side_question.go -->
**Find**（在 `pkg/run/side_question.go` 中恰好出现一次）：

```golang
// sideQuestionHistory is the stored conversation as history reads it, minus
// the repair. A side question may be asked while the conversation waits at an
// approval gate, and the dangling tool_calls row that wait persisted must
// survive for the replay that resumes it; the placeholder results the side
// request needs are appended to its own copy instead.
func (t transcriptSession) sideQuestionHistory(ctx context.Context, sessionID string) ([]llm.Message, error) {
	entries, err := t.store.ListTranscriptMessagesWithRefs(ctx, sessionID, 5000)
	if err != nil {
		return nil, err
	}
	transcript := rehydrateImageReferences(ctx, t.resolver, entries, t.mediaKindsFor(ctx, entries), t.pageCount)
	if len(transcript) == 0 {
		transcript = []llm.Message{}
	}
	return transcript, nil
}
```

**Replace with**：

```golang
// sideQuestionHistory is the stored conversation as history reads it, minus
// the repair. A side question may be asked while the conversation waits at an
// approval gate, and the dangling tool_calls row that wait persisted must
// survive for the replay that resumes it; the placeholder results the side
// request needs are appended to its own copy instead.
func (t transcriptSession) sideQuestionHistory(ctx context.Context, sessionID string) ([]sideHistoryRow, error) {
	entries, err := t.store.ListTranscriptMessagesWithRefs(ctx, sessionID, 5000)
	if err != nil {
		return nil, err
	}
	transcript := rehydrateImageReferences(ctx, t.resolver, entries, t.mediaKindsFor(ctx, entries), t.pageCount)
	out := make([]sideHistoryRow, 0, len(transcript))
	for i, msg := range transcript {
		out = append(out, sideHistoryRow{rowID: entries[i].RowID, msg: msg})
	}
	return out, nil
}

// sideHistoryRow is one stored row of the history a side question reads: the
// message the model is sent, and the row it came from.
type sideHistoryRow struct {
	rowID int64
	msg   llm.Message
}

// turnActivationBoard is what a conversation's in-flight turn carries that no
// stored row has: the explicit skill activations its requests are built with
// (explicitSkillActivationMessage — ephemeral by design, see
// TestExplicitSkillActivationMessageIsEphemeral). One slot per conversation, set
// when a turn's skills are loaded (beginTurnActivations) and cleared when the
// turn returns, so a side question asked beside the turn reads what the turn's
// own request reads, and one asked after it reads what the conversation's next
// turn would: nothing. Nothing here blocks a turn: the board has its own lock
// and is read only while a side request is being built.
type turnActivationBoard struct {
	mu    sync.Mutex
	slots map[string]turnActivations
}

// turnActivations is one in-flight turn's record. userRowID is the turn's own
// user row when the run could tell it was: the newest row when the run began
// was a user row (the surface stored it before the run — every surface does,
// turn.PersistUserTurn) whose text the turn's input carries, the test
// transcriptSession.build makes of the same row. startRowID is the newest row
// there was when the run began, so a run that stores its own user row at its
// first flush (RunText, a hook) finds it as the first user row the person
// typed after that row; startKnown is false when that row could not be read,
// and then nothing stored is searched at all.
type turnActivations struct {
	activations []explicitSkillActivation
	inputText   string
	userRowID   int64
	startRowID  int64
	startKnown  bool
}

func (b *turnActivationBoard) begin(sessionID string, rec turnActivations) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.slots == nil {
		b.slots = map[string]turnActivations{}
	}
	b.slots[sessionID] = rec
}

func (b *turnActivationBoard) end(sessionID string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.slots, sessionID)
}

func (b *turnActivationBoard) forSession(sessionID string) (turnActivations, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	rec, ok := b.slots[sessionID]
	return rec, ok
}

// endTurnActivations ends whatever record a conversation's previous turn
// left: a new turn reads only its own skills. A resumed run is not a new turn
// — the approval gate paused the same one, and the record still names its user
// row — and neither is a child run of this Runner, which runs on a session of
// its own.
func (r *Runner) endTurnActivations(ctx context.Context) {
	if r == nil || tool.ToolApprovalResumeFromContext(ctx) != nil || tool.IsSubagentRunFromContext(ctx) {
		return
	}
	if sessionID := strings.TrimSpace(llm.AgentSessionIDFromContext(ctx)); sessionID != "" {
		r.turnActivations.end(sessionID)
	}
}

// beginTurnActivations records the turn's explicit skill activations for the
// side questions asked beside it; the returned func clears the record when the
// turn returns. Nil means the turn neither carries one nor owns one — a turn
// without a /<skill> selection, or a child of this Runner
// (withoutExplicitSkills) — so there is nothing to record and, crucially,
// nothing for its return to clear: a child never ends its parent's record.
//
// A resumed run is the same turn, paused at an approval gate: it keeps the
// record its first attempt made — that one still names the turn's user row,
// which a fresh one could not find, the parked tool_calls row being the newest
// row now — whether or not the resume carries the selection again, and it
// owns that record's end like the attempt that made it.
func (r *Runner) beginTurnActivations(ctx, preloaded context.Context, parts []llm.ContentPart) func() {
	if r == nil {
		return nil
	}
	// Keyed by the conversation whose transcript the turn's requests read —
	// the same id AskSideQuestion is asked against.
	sessionID := strings.TrimSpace(llm.AgentSessionIDFromContext(ctx))
	if sessionID == "" || r.SessionStore == nil {
		return nil
	}
	end := func() { r.turnActivations.end(sessionID) }
	if _, kept := r.turnActivations.forSession(sessionID); kept && tool.ToolApprovalResumeFromContext(ctx) != nil {
		return end
	}
	activations, ok := explicitSkillActivationsFromContext(preloaded)
	if !ok {
		return nil
	}
	rec := turnActivations{activations: activations, inputText: llm.TextContent(parts...)}
	if last, err := r.SessionStore.LastTranscriptRowID(ctx, sessionID); err == nil {
		rec.startRowID, rec.startKnown = last, true
		if anchor, err := r.SessionStore.LatestUserMessageRowID(ctx, sessionID); err == nil && anchor > 0 && anchor == last {
			rec.userRowID = anchor
		}
	}
	r.turnActivations.begin(sessionID, rec)
	return end
}

// withTurnActivations is the history a side question reads, with the in-flight
// turn's explicit skill activations where its own request carries them: ahead
// of the turn's user row (transcriptSession.build). The run's own user row is
// found by id, and trusted only while it still reads as that row
// (turnOwnsRow). Otherwise the activations go ahead of the first row the
// person typed after the run began — the row a run without a surface row
// stores at its first flush — and a history that has no such row, or whose
// rows could not be read when the run began (asked before that flush; a
// compaction has replaced it) gets them after everything stored: late is
// better than absent, and the question still follows them.
func (r *Runner) withTurnActivations(sessionID string, history []sideHistoryRow) []llm.Message {
	rec, ok := r.turnActivations.forSession(sessionID)
	out := make([]llm.Message, 0, len(history)+len(rec.activations))
	if !ok || len(rec.activations) == 0 {
		for _, row := range history {
			out = append(out, row.msg)
		}
		return out
	}
	pos := activationPosition(rec, history)
	for i := 0; i < pos; i++ {
		out = append(out, history[i].msg)
	}
	// Built per request, as the turn's own request builds them: the chain
	// this copy goes through may rewrite a message in place.
	for _, activation := range rec.activations {
		out = append(out, explicitSkillActivationMessage(activation))
	}
	for i := pos; i < len(history); i++ {
		out = append(out, history[i].msg)
	}
	return out
}

// activationPosition is the history index the in-flight turn's activations go
// ahead of; len(history) when nothing stored marks the turn's user row.
func activationPosition(rec turnActivations, history []sideHistoryRow) int {
	if rec.userRowID > 0 {
		for i := range history {
			if history[i].rowID == rec.userRowID {
				if turnOwnsRow(rec, history[i].msg) {
					return i
				}
				break
			}
		}
	}
	if !rec.startKnown {
		return len(history)
	}
	for i := range history {
		if history[i].rowID > rec.startRowID && history[i].msg.Role == llm.RoleUser && !history[i].msg.IsMeta {
			return i
		}
	}
	return len(history)
}

// turnOwnsRow is transcriptSession.build's own test of a stored user row —
// "this is the plain message the surface wrote for my input": the turn's
// input carries the row's text. A run entered without a surface row, over a
// conversation whose newest row is an older message the person typed, fails
// it and is placed by the row it stores itself.
func turnOwnsRow(rec turnActivations, msg llm.Message) bool {
	text := llm.TextContent(msg.Parts...)
	return text != "" && strings.Contains(rec.inputText, text)
}
```
<!-- END EDIT side-history-and-board -->

<!-- BEGIN EDIT runner-field pkg/run/runner.go -->
**Find**（在 `pkg/run/runner.go` 中恰好出现一次）：

```golang
	tools         *tool.State
	mu            runnerLocks
```

**Replace with**：

```golang
	tools         *tool.State
	mu            runnerLocks
	// turnActivations holds each conversation's in-flight turn's explicit
	// skill activations — the one part of a turn's request no stored row
	// carries — for the side questions asked beside it (see
	// beginTurnActivations). Guarded by its own lock.
	turnActivations turnActivationBoard
```
<!-- END EDIT runner-field -->

<!-- BEGIN EDIT runner-runcontent pkg/run/runner.go -->
**Find**（在 `pkg/run/runner.go` 中恰好出现一次）：

```golang
	preloaded, err := r.preloadExplicitSkills(ctx)
	if err != nil {
		// The Skill failure card has already been shown; ending here keeps the
		// turn from spending an LLM request on instructions that never loaded.
		return nil, err
	}
	res, err := main.Run(preloaded, parts...)
```

**Replace with**：

```golang
	// A new turn of the conversation ends the skills its previous turn
	// carried for its side questions; a resumed run is the same turn.
	r.endTurnActivations(ctx)
	preloaded, err := r.preloadExplicitSkills(ctx)
	if err != nil {
		// The Skill failure card has already been shown; ending here keeps the
		// turn from spending an LLM request on instructions that never loaded.
		return nil, err
	}
	// Beside this turn, a side question reads the skills it loaded: they are
	// never stored (explicitSkillActivationMessage), so the record lives here
	// for exactly as long as the turn runs — including a wait at an approval
	// gate, which is a side question's own moment.
	parked := false
	if end := r.beginTurnActivations(ctx, preloaded, parts); end != nil {
		defer func() {
			if !parked {
				end()
			}
		}()
	}
	res, err := main.Run(preloaded, parts...)
	parked = IsRequiresAction(err)
```
<!-- END EDIT runner-runcontent -->

<!-- BEGIN EDIT runner-fields-baseline pkg/architecture/cache_test.go -->
**Find**（在 `pkg/architecture/cache_test.go` 中恰好出现一次）：

```golang
// 28 fields (was 27): attemptLedger is the run's attempt ledger (plan 181).
// One instance serves the conversation chain, the compaction summary's chain
// and the image-refusal recorder, which is why it hangs off the Runner rather
// than off any one chain — a per-chain ledger would restart the call numbers
// every time a summary or a refusal ran between two chat calls.
const (
	runnerFields = 28
```

**Replace with**：

```golang
// 28 fields (was 27): attemptLedger is the run's attempt ledger (plan 181).
// One instance serves the conversation chain, the compaction summary's chain
// and the image-refusal recorder, which is why it hangs off the Runner rather
// than off any one chain — a per-chain ledger would restart the call numbers
// every time a summary or a refusal ran between two chat calls.
//
// 29 fields (was 28): turnActivations is each conversation's in-flight turn's
// explicit skill activations, kept for the side questions (/btw) asked beside
// the turn (plan 556). It hangs off the Runner because the two parties are
// different callers of one Runner — the turn records when its skills load,
// the side request reads while the turn is still running — and no chain of
// the turn owns both; a stored row cannot hold it (the message is ephemeral
// by design, see TestExplicitSkillActivationMessageIsEphemeral).
const (
	runnerFields = 29
```
<!-- END EDIT runner-fields-baseline -->

停驻后被撤回的轮次——`endTurnActivations` 唯一承重的路径——接在 Step 1 的第三个测试之后：

<!-- BEGIN EDIT test-withdrawn pkg/run/side_question_test.go -->
**Find**（在 `pkg/run/side_question_test.go` 中恰好出现一次）：

```golang
			t.Fatalf("message %d carries the previous turn's skill activation", i)
		}
	}
}
```

**Replace with**：

```golang
			t.Fatalf("message %d carries the previous turn's skill activation", i)
		}
	}
}

// TestSideQuestionEndsAParkedTurnsSkillsWithTheNextTurn pins the other way a
// parked turn ends: withdrawn (Esc) or never resumed — nothing resumes it, so
// no return clears its record; the conversation's next turn does, before it
// reads anything. It is the one path endTurnActivations is load-bearing on.
func TestSideQuestionEndsAParkedTurnsSkillsWithTheNextTurn(t *testing.T) {
	ctx := context.Background()
	const sid = "cli-btw-skill-withdrawn"
	skillPath := filepath.Join(t.TempDir(), "skills", "review", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(skillPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(skillPath, []byte("---\nname: review\ndescription: review changes\n---\nReview the change, then stop.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	model := &sideQuestionScriptLLM{}
	r, sessions := newSideQuestionRunner(t, model, sid)
	if _, err := sessions.Append(ctx, sid, "user", "review it"); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(r.workspaceRoot(), "btw-withdrawn.txt")
	r.tools.SetActionHook(func(context.Context, string, any) (string, bool, error) {
		return "act-1", true, nil
	})
	model.reply = func(n int) *llm.Result {
		if n == 0 {
			call := llm.AssistantMessage(nil, llm.ToolCall{ID: "call-write", Type: llm.ToolTypeFunction,
				Function: llm.FunctionCall{Name: "write_file", Arguments: `{"file_path":` + strconv.Quote(target) + `,"content":"x"}`}})
			return &llm.Result{Message: &call}
		}
		msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("plain answer")})
		return &llm.Result{Message: &msg}
	}
	if _, err := RunText(r, WithExplicitSkillSelection(llm.WithAgentSessionID(ctx, sid), "review", skillPath), "review it"); !IsRequiresAction(err) {
		t.Fatalf("the turn did not park at the gate: %v", err)
	}
	// Withdrawn: nothing resumes it. The next turn is a new one, and reads
	// nothing of the one it ends.
	if _, err := RunText(r, llm.WithAgentSessionID(ctx, sid), "thanks"); err != nil {
		t.Fatal(err)
	}
	if _, err := AskSideQuestion(ctx, r, sid, "and the withdrawn turn?", nil); err != nil {
		t.Fatal(err)
	}
	for i, msg := range model.recorded(t, 2).messages {
		if strings.HasPrefix(msg.TextContent(), explicitSkillActivationPrefix) {
			t.Fatalf("message %d carries the withdrawn turn's skill activation", i)
		}
	}
}
```
<!-- END EDIT test-withdrawn -->

放置函数的纯测试（7 个情形），接在它之后：

<!-- BEGIN EDIT test-position pkg/run/side_question_test.go -->
**Find**（在 `pkg/run/side_question_test.go` 中恰好出现一次）：

```golang
			t.Fatalf("message %d carries the withdrawn turn's skill activation", i)
		}
	}
}
```

**Replace with**：

```golang
			t.Fatalf("message %d carries the withdrawn turn's skill activation", i)
		}
	}
}

// TestTurnActivationPosition pins, on the placement alone, where the in-flight
// turn's skill activations go in the history a side question reads: ahead of
// the turn's own user row; ahead of the row a run without a surface row
// stores at its first flush, once it is there; after everything stored when
// no row marks the turn yet. The row the run guessed by position is trusted
// only while it reads as the turn's input (turnOwnsRow): a conversation whose
// newest row is an older message the person typed must not take them.
func TestTurnActivationPosition(t *testing.T) {
	user := func(rowID int64, text string) sideHistoryRow {
		return sideHistoryRow{rowID: rowID, msg: llm.UserMessage(llm.Text(text))}
	}
	answer := func(rowID int64) sideHistoryRow {
		return sideHistoryRow{rowID: rowID, msg: llm.AssistantMessage([]llm.ContentPart{llm.Text("answer")})}
	}
	rec := func(input string, userRowID, startRowID int64) turnActivations {
		return turnActivations{
			activations: []explicitSkillActivation{{SkillName: "review", Content: "<skill>\n<name>review</name>\nReview carefully.\n</skill>"}},
			inputText:   input,
			userRowID:   userRowID,
			startRowID:  startRowID,
			startKnown:  true,
		}
	}
	cases := []struct {
		name     string
		history  []sideHistoryRow
		rec      turnActivations
		recorded bool
		want     []string
	}{
		{
			name:     "the turn's own row, which the surface stored before the run",
			history:  []sideHistoryRow{user(1, "first?"), answer(2), user(3, "review it")},
			rec:      rec("review it", 3, 3),
			recorded: true,
			want:     []string{"first?", "answer", "ACT", "review it"},
		},
		{
			name:     "the turn's input carries the stored row's text, as build compares them",
			history:  []sideHistoryRow{user(1, "first?"), answer(2), user(3, "review it")},
			rec:      rec("Context note.\nreview it", 3, 3),
			recorded: true,
			want:     []string{"first?", "answer", "ACT", "review it"},
		},
		{
			name:     "the newest row is an older message the person typed: not the turn's",
			history:  []sideHistoryRow{user(1, "first?"), answer(2), user(3, "again?")},
			rec:      rec("review it", 3, 3),
			recorded: true,
			want:     []string{"first?", "answer", "again?", "ACT"},
		},
		{
			name:     "the row a run without a surface row stored at its first flush",
			history:  []sideHistoryRow{user(1, "first?"), answer(2), user(3, "again?"), user(4, "review it"), answer(5)},
			rec:      rec("review it", 3, 3),
			recorded: true,
			want:     []string{"first?", "answer", "again?", "ACT", "review it", "answer"},
		},
		{
			name:     "the row a compaction replaced",
			history:  []sideHistoryRow{answer(-1), answer(4)},
			rec:      rec("review it", 3, 3),
			recorded: true,
			want:     []string{"answer", "answer", "ACT"},
		},
		{
			name:    "the rows could not be read when the run began: nothing is searched",
			history: []sideHistoryRow{user(1, "first?"), answer(2)},
			rec: func() turnActivations {
				r := rec("review it", 0, 0)
				r.startKnown = false
				return r
			}(),
			recorded: true,
			want:     []string{"first?", "answer", "ACT"},
		},
		{
			name:     "a conversation with no turn in flight",
			history:  []sideHistoryRow{user(1, "first?"), answer(2)},
			recorded: false,
			want:     []string{"first?", "answer"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := &Runner{}
			if tc.recorded {
				r.turnActivations.begin("cli-position", tc.rec)
			}
			var got []string
			for _, msg := range r.withTurnActivations("cli-position", tc.history) {
				text := msg.TextContent()
				if strings.HasPrefix(text, explicitSkillActivationPrefix) {
					text = "ACT"
				}
				got = append(got, text)
			}
			if strings.Join(got, "|") != strings.Join(tc.want, "|") {
				t.Fatalf("placement = %v, want %v", got, tc.want)
			}
		})
	}
}
```
<!-- END EDIT test-position -->

**Verify**：`gofmt -l cmd pkg` 空；聚焦测试命令 → Step 1 的三个测试与 Step 2 的两个测试全 PASS（10 个顶层 ＋ 7 个子测试）；整包命令三行 `ok`；`CGO_ENABLED=1 go build -tags fts5 ./...` exit 0。

### Step 3: 红绿对照（证明测试钉住的是这条因果链）

六处突变，每处只做一次、跑聚焦命令、记下输出、改回：

- **A 不登记**：`runner.go` 的 `if end := r.beginTurnActivations(ctx, preloaded, parts); end != nil {` → `if end := func() func() { return nil }(); end != nil {`。期望：三个在途/停驻测试 **FAIL**，`TestTurnActivationPosition` 与 5 个既有 PASS（放置函数不经 RunContent）。
- **B 不复核**：`side_question.go` `activationPosition` 的 `if turnOwnsRow(rec, history[i].msg) {` → `if true {`。期望：`TestTurnActivationPosition` 的 `the newest row is an older message…` 与 `the row a run without a surface row stored…` 两个子测试 **FAIL**，其余 PASS。
- **C 停驻也清除**：`runner.go` 的 `parked = IsRequiresAction(err)` → `_ = IsRequiresAction`（`parked` 保持 false：停驻也清除）。期望：只有 `TestSideQuestionReadsTheSkillsOfATurnParkedAtAGate` **FAIL**（`does not carry the turn's skill activation`）。
- **D 新一轮不清除**：`side_question.go` `endTurnActivations` 函数体整体换成 `_ = ctx`。期望：只有 `TestSideQuestionEndsAParkedTurnsSkillsWithTheNextTurn` **FAIL**（`message N carries the withdrawn turn's skill activation`）；门测试不受影响——它恢复到结束的那一轮由 resume 接管的 `end` 清掉了记录，走不到下一轮清除。
- **E resume 不接管结束**：`side_question.go` `beginTurnActivations` 里 resume 分支的 `return end` → `return nil`。期望：只有 `TestSideQuestionReadsTheSkillsOfATurnParkedAtAGate` **FAIL**（`message N carries the finished turn's skill activation`）。
- **F resume 被当成新轮次**：`side_question.go` `endTurnActivations` 的守卫 `tool.ToolApprovalResumeFromContext(ctx) != nil ||` 整段删掉。期望：只有 `TestSideQuestionReadsTheSkillsOfATurnParkedAtAGate` **FAIL**（`beside the resumed run the activation must sit right ahead of the user row (activation at -1)`）。

**Verify**：六处改回后 `git diff --stat` 只含 Scope 的 5 个文件；聚焦命令 10 个顶层 ＋ 7 个子测试全 PASS。把六次输出记进 Implementation Status。

### Step 4: 门禁

**Verify**：Commands 表全部通过（gofmt 空、`-race` ok、整包三行 ok、`go vet ./...` exit 0）。

## Test plan

- 新增（全在 `pkg/run/side_question_test.go`）：
  - `TestSideQuestionReadsTheInFlightTurnsExplicitSkill`——本缺陷的回归（生产路径、精确位置、逐字节相等）。
  - `TestSideQuestionSkillActivationsEndWithTheTurn`——无表面行路径的 fallback 位置；轮次返回后记录清除；激活从不落盘。
  - `TestSideQuestionReadsTheSkillsOfATurnParkedAtAGate`——审批门停驻：记录保留、位置不变；恢复后的轮次进行中仍在原位；resume 到结束 → 记录清除；会话下一轮仍无激活。
  - `TestSideQuestionEndsAParkedTurnsSkillsWithTheNextTurn`——停驻后撤回/永不恢复：会话下一轮清除（`endTurnActivations` 的唯一红测试）。
  - `TestTurnActivationPosition`——放置函数 7 情形：表面已写行／输入包含行文本（build 判据）／最新行是更早的用户消息（不得误认）／首次 flush 写的行／行被 compaction 替换／行读不到时不搜索／无在途轮次。
- 既有范本：`TestSideQuestionRequestStartsLikeTheConversation`（同文件 `:98`）的字节比对写法、`newSideQuestionRunner` 夹具。
- 验证：聚焦命令 → 全 PASS；`-race` → ok。

## Done criteria

- [x] `gofmt -l cmd pkg` 空
- [x] `go test -tags fts5 -list 'TestSideQuestion|TestTurnActivationPosition' ./pkg/run` 列出恰好 10 个测试；`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -run 'TestSideQuestion|TestTurnActivationPosition' -count=1 -v` → 10 个顶层测试全 PASS（5 个既有 + 5 个新）＋ `TestTurnActivationPosition` 7 个子测试 PASS
- [x] `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 -race ./pkg/run -run 'TestSideQuestion|TestTurnActivationPosition|TestPreloadExplicitSkill|TestExplicitSkillActivation' -count=1` → ok，无 DATA RACE（`-list` 同模式 18 个）
- [x] `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run ./pkg/state ./pkg/architecture -count=1` → 三行 `ok`
- [x] `CGO_ENABLED=1 go vet -tags fts5 ./...` exit 0
- [x] `grep -n "runnerFields = 29" pkg/architecture/cache_test.go` 恰好 1 行；`grep -n "Ephemeral = true" pkg/run/skills.go` 仍恰好 1 行（设计取舍未动）
- [x] `git status --porcelain` 只列出 Scope 的 5 个文件
- [x] Implementation Status 记录了 Step 1 红输出与 Step 3 六次红输出
- [x] `plans/README.md` 556 行已更新（或由 reviewer 维护）

## STOP conditions

- 漂移检查不为空且「Current state」任一摘录与活代码对不上。
- Step 1 的 `TestSideQuestionReadsTheInFlightTurnsExplicitSkill` 在基线上 PASS（根因链与实际不符）。
- 任何一步 Verify 失败两次（合理修正后仍失败）。
- `-list` 列出的测试数不是 10 / 18（模式或测试名对不上；不要靠「ok」放行）。
- 修复看起来需要改 Out of scope 的文件（尤其 `skills.go` 的 `Ephemeral` 或 `message_sync.go`）。
- `TestRunnerOnlyShrinks` 以 `runnerFields = 29` 仍报 `Runner has 30 fields`（基线在别处又长了一个字段）——停下报告，不要继续加基线。

## Maintenance notes

- **以后谁会动这里**：任何给轮次请求加「每请求重建、不落盘」注入（新的 ephemeral 消息）的人，必须同时让旁路请求带上它——否则 `/btw` 会重演本缺陷。今天的 ephemeral 消息只有一条（显式技能激活）；环境附言 `promptCacheEnvironmentMessage` 是落盘的。
- **评审要盯**：`beginTurnActivations` 的两个 store 读（`LastTranscriptRowID`、`LatestUserMessageRowID`）在每轮 **有显式技能时** 各多一次（无技能的轮次零开销）；记录板自带锁、只在旁路请求构建时读；`withTurnActivations` 每次新建激活消息（链可能原地改写消息）。
- **已知边界（有意接受）**：① 在途轮次中途 compaction 替换了用户行 → 找不到 id → 激活放在已落盘历史之后（若之后有 steer 用户行，会放在它之前——compaction＋steer＋显式技能＋同轮 `/btw` 四者同时发生才会出现）。② 进程在审批门停驻期间重启：内存记录丢失，resume 若带了选择会重新登记，但此时最新行是停驻的 tool_calls 行、`userRowID=0` → 激活落到已落盘历史之后（不是用户行之前）；resume 没带选择则读不到。③ 停驻后被撤回（Esc）或永不恢复的轮次：记录（含 SKILL.md 全文）保留到会话下一轮开始或 Runner 被回收——这段空档里 `/btw` 仍读到被撤回轮次的技能，而下一轮不会；接受（没有「撤回」钩子可挂，每会话至多一条；由 `TestSideQuestionEndsAParkedTurnsSkillsWithTheNextTurn` 钉住下一轮必清）。④ 无表面行进入的 run（`RunText`、hook）在首次 flush **之前**被问 → 激活放在已落盘历史之后（没有行可定位）；flush 之后 → 精确位置。⑤ 轮次正常返回后 `/btw` 不再带激活——与主对话视角一致（per-turn 契约）。⑥ 同一会话两条 run 并发的 ABA：轮次 1 停驻后被撤回、轮次 2 在途时，轮次 1 的**迟到 resume** 会经 resume 分支接管并删掉轮次 2 的记录（轮次 2 的 `/btw` 暂时回到修复前的行为，下一轮自愈）；前提本身是既有隐患（`runExistingSupervised` 无活体检查，迟到 resume 还会把它的行插进在途轮次的 transcript），不在本计划范围、未加防御。⑦ 进程内记录板覆盖不到：轮次在本进程、`/btw` 走同库的另一个 `forebrain serve` 进程（`ErrSessionAwaitingApprovalElsewhere` 证明该拓扑存在）；`RunnerPool` 驱逐（24h）后旁路拿到新 Runner；fork 子代理续跑在 `RunContent` 之外自行加载显式技能（`subagent.go:3965-3977`）不登记——这些场景仍答「没加载」，不致错、不回归。
- **相邻观察（未修、未立项，留 owner）**：compaction 的 `preservedSkillInstructions`（`pkg/assembly/service.go:955-1007`）只识别 `skill` 工具结果里的 `<skill>` 块与它自己早先的保留消息，不识别显式激活消息（导语「The user selected the」）；`/<skill>` 开场的轮次若中途 compaction，激活消息可能在摘要后丢失、本轮余下请求不再带技能正文。未验证（需要真实 compaction 的复现），不在本计划范围。
- **真实模型验收（留 owner / 有真机的执行者）**：TUI 里 `/audit <小任务>` 开始一轮，进行中 `/btw 本会话加载了哪个技能？正文第一句是什么？` → 答案应点名 audit 并引用 SKILL.md 正文首句（`# Audit and planning workflows`），不再说「没有加载过」。

## 评审记录

**Round 1（2026-12-21，零上下文 `plan` 子代理冷读；基线 `6f947032`；在一次性 worktree 里逐块应用全部 11 个 EDIT 块、按 Step 1 复现红、跑完 Commands 表与两处突变）→ REVISE，7 条发现全部经本人对源码逐条复核后折入：**

- **R1（MAJOR）审批门停驻时记录被清**：`defer end()` 在 `main.Run` 以 `RequiresActionError` 返回时照常执行，而停驻等待正是 `/btw` 的既定场景（`TestSideQuestionAnswersAnUnansweredCallWithAPlaceholder`）。修：`parked = IsRequiresAction(err)` 时不清；会话下一轮（非 resume）入口 `endTurnActivations` 清除；resume 不覆盖已有记录（停驻后最新行是 tool_calls 行，新记录找不到用户行）。新增 `TestSideQuestionReadsTheSkillsOfATurnParkedAtAGate` 钉住两端（停驻时仍可读到、下一轮清除），Step 3 加突变 C/D 各自证伪。
- **R2（MINOR）** Step 1 Verify「其余 7 个 PASS」→ 实为 5 个，已改。
- **R3（MINOR）** 测试注释引用了不存在的 `TestExplicitSkillActivationIsNotPersisted`（唯一出处是 `skills.go:748` 的陈旧注释）→ 改为 `TestExplicitSkillActivationMessageIsEphemeral`。
- **R4（MINOR）** Commands 表格里的 `\|` 转义照抄会零匹配（`-race` 行只期望 `ok` → 假绿）→ 表下给出可复制的项目符号形式 ＋ `-list` 计数（9 / 17），Done criteria 与 STOP 同步。
- **R5（MINOR）** `LastTranscriptRowID` 出错时 `startRowID=0` 会命中会话第一条用户行 → 记录加 `startKnown`，读不到时不搜索、放末尾；`TestTurnActivationPosition` 加一例。
- **R6（MINOR）** 漂移检查只列 in-scope 文件 → 追加 10 个被引 out-of-scope 文件的只读 diff。
- **R7（MINOR）** Git workflow「从 HEAD 建工作树」vs 基线 → 漂移检查改为在 dispatch 工作树里跑，HEAD 领先基线会在第一条显示。
- 行号勘误：`file_service.go` 的 `TranscriptEntry` 为 820-825；`chat_session.go` 的 `WithExplicitSkillSelection` 为 3591（3588 起是注释）；`TestSideQuestionRequestStartsLikeTheConversation` 为 `:99`。
- 评审确认无缺陷的点（证据见其 CHECKS）：`TranscriptEntry{` 全仓字面量皆键值；`rehydrateImageReferences` 与 entries 一一对应；`runnerFields` 提基线符合先例格式且 `runnerShape` 只数导出方法；位置判据与 `build` 同源（`Agent.Run→prepareSession→sessionBuilder` 传入的正是 RunContent 的 parts）；嵌套 run 不碰记录板（`RunFork` 不经 RunContent，子代理 `withoutExplicitSkills`）；锁序无嵌套；slots 按会话一键、随轮次删除。其提醒 `-race` 对跨 goroutine 并发证明力有限（新测试都在轮次自己的 goroutine 内同步调用 `AskSideQuestion`），并发安全由记录板 mutex 的构造保证。

**Round 2（同一位评审的闭环复核；在一次性 worktree 里重放 11 块、Step 1 三红、Commands 表、突变 A–D，并自写探针直驱 `RunContent` 的 resume 路径）→ REVISE：R1/R2/R4/R5/R6/R7 CLOSED；R3 仍 OPEN（`test-cases` 块里的测试注释仍引用不存在的测试名）；R8（MINOR）表格与 Step 2 Verify 的计数过期（3 个新/6 子测试、两个测试）、`:409` 重复句、`:27` 行号；R9（MAJOR）resume 命中已有记录时 `beginTurnActivations` 返回 nil → 恢复后的轮次正常返回时记录不清，直到下一轮才清——与「轮次正常返回后清除」相悖，探针实证。**处置：R3 改为 `TestExplicitSkillActivationMessageIsEphemeral`；R8 全部改正；R9 改为 resume **接管记录的结束**（`return end`，带不带技能选择都一样），门测试追加「批准后 resume 到结束 → 再问无激活」，Step 3 加突变 E（`return nil`）并实证恰好只让门测试变红。评审同时确认：轮次与 `/btw` 在同一进程里经 `env.RunnerForTurn` 取同一个按会话的 Runner（不存在「轮次在 A、旁路在 B」）；`IsSubagentRunFromContext` 只在子代理宿主设置；所有表面的 resume 都带 `ToolApprovalResumeFromContext`；锁序无嵌套、`-race` ok。

**Round 3（同一位评审的第二次闭环复核；1057 行版；一次性 worktree 重放 11 块、Step 1 三红、Commands 表、突变 A–E）→ REVISE：R3/R8/R9 CLOSED；新 R10（MAJOR）——R9 的修订让门测试的 resume 段先于「下一轮」段清掉记录，突变 D（`endTurnActivations` 置空）不再让任何测试变红，`endTurnActivations` 失去唯一的红测试。处置：新增 `TestSideQuestionEndsAParkedTurnsSkillsWithTheNextTurn`（停驻 → 不 resume → 下一轮 → `/btw` 无激活），放 Step 2（基线上它本就通过，不是复现）；突变 D 的期望改为恰好只让它变红（已实证 `message 5 carries the withdrawn turn's skill activation`）；计数改为 10 顶层 / `-list` 10 与 18。评审同时确认：同一会话不可能同时有两条停驻轮次（`liveRunRefusal`/`ErrSessionAwaitingApproval`）；子代理经 worker 会话键与 `RunFork`，不会借 resume 分支结束父记录；resume 再带选择时 preload 照旧、记录保留首次的 `userRowID`（位置正确）；被拒绝的门也走 resume 并接管 `end`，窗口收窄到「Esc 撤回且不 resume」。**

**最终独立验证（2026-12-21，全新上下文的 `verification` 子代理，对 1132 行定稿；一次性 worktree 里应用 12 块、Step 1 三红、Commands 全表、突变 A–E，并自写对抗探针：并发 8 goroutine×6 问×30 轮与轮次返回竞速 `-race` 0 不一致、二次停驻、带/不带选择的 resume、pre-hook 改写输入、`-list`/计数/引用行号逐条核对）→ PASS，4 条 MINOR 全部折入：F1——`endTurnActivations` 的 resume 守卫此前没有红测试（删掉守卫聚焦套件仍全绿，探针在恢复后轮次进行中提问读不到激活）→ 门测试在 resume 的首个请求里再问一次并断言原位，Step 3 加突变 F（已实证恰好只让门测试变红）；F2——ABA 迟到 resume 接管别的轮次的记录（前提是既有隐患）→ 列为已知边界 ⑥、不加防御；F3——跨进程 `/btw`、RunnerPool 驱逐、fork 续跑自载技能 → 已知边界 ⑦；F4——行号勘误（`side_question_test.go:98`、`assembly/service.go:955-1007`、`transcript.go:276-286`）。验证确认：12 块逐一唯一应用、只改 5 个 in-scope 文件；Step 1 恰 3 FAIL（消息逐字一致）＋ 5 PASS；10 顶层 ＋ 7 子测试、`-list` 10/18、`-race` ok、三包 ok、vet 0；突变 A–E 各恰好只让具名测试变红；旁路请求与轮次首请求逐字节相同 7/7；`Ephemeral = true` 与 `message_sync.go` 未动；计数处处一致。**

**评审闭环（同一位 `plan` 评审，对 1161 行定稿）→ APPROVE**：R10 CLOSED（`TestSideQuestionEndsAParkedTurnsSkillsWithTheNextTurn`＋突变 D 恰好只让它变红；计数 10/18/7 处处一致）、F1 CLOSED（门测试在恢复后首个请求内再问并断言原位；突变 F 恰好只让门测试变红；判别器 `QuerySourceFromContext` 与下标经探针实证）、F2/F3 按已知边界 ⑥⑦ 记录、F4 行号勘误；无新发现、无直接回归。**评审账目**：完整独立轮次 2 轮（R1 冷读 REVISE；定稿 `verification` PASS），同一评审闭环 3 次（R2/R3/R10+F1），每条原始发现 R1–R10、F1–F4 均有明确 CLOSED 处置；聚焦验证＝六处突变各恰好只让具名测试变红；未跑＝真实模型/真实表面验收（留 owner）。

## Implementation Status

**DONE（2026-12-21 execute＋tech lead 评审 APPROVE，0 修订轮）**

- **Worktree／分支**：`.worktrees/exec-556-btw-side-question-explicit-skill-r4`／同名分支（合并后已删除）；基线 HEAD `34b9d02f`（dev；in-scope 与被引 out-of-scope 文件对计划基线 `6f947032` 无漂移，三条漂移命令为空）。
- **Commit**：`df6e4c2b` `fix(run): let /btw read the turn's explicit skill activations`（`-s`，5 文件 +639/−6，全 in-scope）；已 `git merge --ff-only` 合入 dev（`34b9d02f..df6e4c2b`），未 push。
- **Executor**：zhipuai/glm-5.3-flash（owner 指令）。此前三次派发未完成即关闭、其工作树与分支已删：两次 qoqo/DeepSeek-Flash（第一次在 Step 1 测试后约 15 分钟无 LLM 回合，判为挂起；第二次按 owner 指令换模型）、一次 qoqo/Qwen4-Max（owner 取消）。
- **Step 1 红输出（executor 报告，基线）**：`TestSideQuestionReadsTheInFlightTurnsExplicitSkill`（`the side request must carry the turn's skill activation ahead of its user row; message 4 is {"Role":"assistant",…"it compacts conversations"…}, want {"Role":"user",…"The user selected the `review` skill…","IsMeta":true,"Ephemeral":true}`）、`TestSideQuestionSkillActivationsEndWithTheTurn`（`ahead of the activation = (user) "what does the service do?", want the stored answer`）、`TestSideQuestionReadsTheSkillsOfATurnParkedAtAGate`（`the side request beside the parked turn does not carry the turn's skill activation`）；其余 5 个既有 `TestSideQuestion*` PASS。
- **Step 3 突变红输出（executor 报告，均已改回）**：A 不登记 → 恰三个在途/停驻测试 FAIL；B 不复核 → 恰 `TestTurnActivationPosition` 的 `the newest row is an older message…` 与 `the row a run without a surface row stored…` FAIL；C 停驻也清除 → 恰门测试 FAIL（`does not carry the turn's skill activation`）；D 新一轮不清除 → 恰 `TestSideQuestionEndsAParkedTurnsSkillsWithTheNextTurn` FAIL（`message 5 carries the withdrawn turn's skill activation`）；E resume 不接管结束 → 恰门测试 FAIL（`message 5 carries the finished turn's skill activation`）；F resume 被当成新轮次 → 恰门测试 FAIL（`beside the resumed run the activation must sit right ahead of the user row (activation at -1)`）。
- **偏差（按 merit 接受）**：① 突变 D 以语义等价方式实现（守卫保留、`end` 调用包进 `if false`），红输出与计划预期一致；② fresh worktree 的 `pkg/gateway/dist` 只有 `.gitkeep`，整包首跑 `pkg/architecture` 的 `TestWebBuildLoadsNoExternalAsset` FAIL，拷入主检出 dist 后重跑 ok（gitignored 产物，未进提交）；③ 本机 `go` 不在 PATH，executor 全程用 `/usr/local/go/bin/go`。
- **tech lead 亲跑（worktree 内，commit `df6e4c2b`）**：`gofmt -l cmd pkg` 空；`-list` 恰 10 / 18；聚焦 10 个顶层 PASS ＋ `TestTurnActivationPosition` 7 个子测试 PASS、0 FAIL；`-race` `ok`（2.04s）无 DATA RACE；`pkg/run` 58.3s / `pkg/state` / `pkg/architecture` 三行 `ok`；`go vet ./...` exit 0；`runnerFields = 29` 1 行、`Ephemeral = true` 1 行；`git status --porcelain` 干净；diff 全文审阅——删除行恰为计划替换的 6 行，新增 5 个测试函数与计划一致；抽检突变 B → 恰两个子测试 FAIL（已还原）。
- **合并后主树门禁（dev `dc34ae19`，含 558）**：gofmt 空；vet 0；`pkg/llm`/`assembly`/`run`(59.9s)/`state`/`memory`/`architecture` 六包 `ok`。
- **留 owner**：真实模型验收（TUI `/audit <小任务>` 进行中 `/btw 本会话加载了哪个技能？正文第一句是什么？` → 应点名 audit 并引用 SKILL.md 正文首句）。
