# 435 · TUI 思考强度档位：显示真实 wire 值、删掉「默认」项、删掉「模型设置」标记

**Status**: DONE
**Baseline**: `dev` `f731411a`（plan 434 已合并 + owner 2026-12-03 的 `submit`；相对 `ce2b25d7` 本计划触及的文件只有行号漂移——`pkg/tui/setup.go` `customThinkingLevels` 从 `:1168` 移到 `:1173`，内容一致；所有「行号为 dev」的引用以函数名定位为准）
**Priority**: P0 · **Effort**: M · **Risk**: MED（三端共用的 `pkg/turn` 标签表 + 四个 TUI 选择器 + `/connect` 页序）
**Depends on**: 无（434 已合并；可先执行）。**合并序**：435 的 `TestEffortEnglishLabelMatchesTheWebEnTable` 在 436 Step 1 落地前为红，所以 435 **须在 436 之后或同时合并**进 `dev`，否则 `dev` 上 `pkg/turn` 红。
**Phase of**: 435 → 436 → 437（三份独立可执行；三份全部落地才算完成 owner 裁决）

## Why

owner 2026-12-02/03 原话（按时间顺序；后条覆盖前条中的「默认 medium」）：

> 「tui端的这个面板UI必须修改一下，不显示中文和英文Label，只显示英文真实值，即实际发送给llm的值即可。tui端/vscode端/web端的英文的思考强度档位都显示真实发给llm的值，off必须统一改为none」
> 「tui端和vscode端和web端的英文的思考强度档位必须全小写，off改为none」
> 「删掉 default/默认 这个档位选项」「未配置默认就不传思考档位」「存量会话空 pin：仅新数据生效，存量不动」
> 「默认思考档位改成必选」
> 「选1，但是不要标 「模型设置」标签，对用户透明，用户不需要关心，默认选中默认值即可」
> 「把现有各端的 「模型设置」标签 都删掉，对用户透明，不需要向用户暴露细节」

三端现状都是「显示名」（`Off` / `xHigh` / `Minimal` / `Default`），与 wire 值不一致；四个 TUI 选择器里都有一项「Provider default / Follow the model default / Default」= 空值 `""`；`/model` 第二屏与 exit-plan 审批页用齿轮标记「模型行配置的默认档」。本计划把 TUI 侧（`pkg/turn` + `pkg/tui`）改为：英文档位显示 wire 值且全小写、每个选择器删掉空值项、删掉「模型设置」齿轮、`customThinkingLevels` 面板只显示 wire 值、预选口径与 web 统一为「离 `medium` 最近」。web/VS Code 侧由 [436](436-web-effort-labels-wire-values.md) 承担；模型表单摊平由 [437](437-model-form-flat-required-effort.md) 承担。

**推翻的旧裁决**（只作背景，不再遵循）：2026-11-18 「effort picker rows show display name only, drop raw wire id suffix」（`8e936d7b`）；2026-11-19 「Off 行不带 wire id」。本计划以更晚的 owner 裁决为准。

## 范围内的契约

1. **英文标签 = wire 值全小写**：`none / minimal / low / medium / high / xhigh / max`。`Off → none`，`xHigh → xhigh`。未知档位原样返回（现状）。
2. **四个 TUI 选择器删掉空值项**：`/connect` 的「Default reasoning effort」页、`/model` 第二屏、exit-plan 审批的档位页、config panel 的 effort 字段。列表只剩模型可发送的档位。
3. **「模型设置」标记三端删除**：TUI 的 `/model` 第二屏齿轮（`FromSetting`）与 exit-plan 审批页齿轮；`PickerItem.FromSetting` 字段（`from_setting` JSON）一并删除，web 侧 `effort-setting-tag` 由 436 删。
4. **预选口径 = 离 `medium` 最近**（三端唯一口径，与 436/437 一致；owner「默认选中默认值即可」）：模型行配置了默认档 → 它；否则在模型档位里按 `effortLevelOrder` 取最近的：`medium` 本身 → `medium` 之后第一个存在的 → `medium` 之前最后一个存在的；模型无档位但能关思考（`Off`）→ `none`；都没有 → 无预选（该模型不进任何档位选择）。实现在 `pkg/turn` 一处：`PreselectedEffort(configured string, levels []string, off bool) string`。
5. **`/connect` 档位页对有档位的模型是必答页**（owner「默认思考档位改成必选」在 TUI 的落地）：`run()` 的循环里 Esc = `forward=false` = **回退一页**（`step(pages, -1)`），从不前进；删掉 `Provider default` 后，列表永远非空（无档位模型整页跳过，见 6），所以走完 `/connect` 的有档位模型**必然**写入具体档位。这是现状控制流的自然结果，不改 `run()`。
6. **无档位模型整页跳过**（owner「无档位时不显示该字段，不算必选」）：`effortLevels.empty()` 为真时 `flowPages()` 不含 `setupPageEffort`。**跳页不得泄漏旧答案**：`options()` / `probeParams()` / `reviewFacts()` 现状无条件读 `s.defaultEffort`（`options()` 注释「The page always answered」——本契约打破了该不变量）。场景：默认分支给模型 A 答 `high` → Esc 回模型页改选无档位的 B → 档位页跳过 → review 仍显示「Default reasoning effort: high」并保存 `cap_default_effort=high`。修法：新增 `answeredEffort()`——`effortAnswered && effortIdentity == effortTargetFor().key()` 才返回 `s.defaultEffort`，否则 `""`；三处改读它。
7. **运行时语义不变**：`effort == ""` 仍表示「请求不带 effort 参数」。本计划**不**改 `pkg/run`、`pkg/config`、`pkg/process`、`pkg/state`、`pkg/gateway`（除 golden），不迁移数据。存量会话/模型行的 `""` 原样保留。
8. **存量空 pin 的显示**：`/model` 第二屏与 exit-plan 审批页打开时，光标停在契约 4 的预选档位（行默认 → 最近 medium → none）；不再有空项可停。config panel 的 `editEffort`：**已存档位在列表里 → 光标停它、✓ 跟它**（现状不变），否则停预选、无 ✓。footer 强度段、审批行 `(effort: …)` 后缀：会话 `effort == ""` 时继续不显示（现状）。config panel 值列的 `""` 显示 `default`（仅值列，不是选项）。
9. **`/connect` 自定义模型的「Thinking levels this model supports」勾选页**（owner 截图的面板）：每行只显示 wire 值，删掉中文与 `English` 列。它仍**允许一个都不勾**（= 模型不支持任何档位 → 整页跳过档位页），因为这是「模型支持哪些档位」的能力声明。

## 现状摘录（基线 `ce2b25d7`，`git show dev:` 逐行核对；行号为 dev）

### 唯一标签表 `pkg/turn/models.go` `EffortEnglishLabel`

```go
func EffortEnglishLabel(id string) string {
	switch strings.ToLower(strings.TrimSpace(id)) {
	case "":
		return "Default"
	case "none":
		return "Off"
	…
	case "xhigh":
		return "xHigh"
	…
	}
	return strings.TrimSpace(id)
}
```

同文件 `effortLevelOrder = []string{"none", "minimal", "low", "medium", "high", "xhigh", "max"}`（dev `:269`）；`OrderedEfforts(levels []string) []string`（`:275`）。

非测试调用点（12 处）：`pkg/tui/setup.go` 四处（含 `thinkingLabel`）、`pkg/tui/config_panel.go` 两处、`pkg/tui/overlays.go` 一处、`pkg/tui/reducer.go` `effortFooterLabel`（已 `ToLower`）、`pkg/tui/channels.go` `approvalEffortSuffix`、`pkg/turn/executor.go` 三处。

### 空值项的四个入口 + 齿轮（按函数名定位；行号为 dev）

| 选择器 | 函数 | 空值项 | 齿轮 |
|---|---|---|---|
| `/connect` 档位页 | `pkg/tui/setup.go` `effortPageChoices` 末尾 `labels = append(labels, reasoningEffortUnset)`；`const reasoningEffortUnset = "Provider default"`；`effortPageLabel("")` 返回它 | 末项 | 无 |
| `/model` 第二屏 | `pkg/turn/executor.go` `execModel` 的 effort picker：`if current == "" \|\| configured == "" { ids = append([]string{""}, ids...) }`；`ValueLabel: EffortEnglishLabel(effort)`；`FromSetting: effort != "" && effort == configured` | 首项 | `pkg/tui/run.go` picker 渲染按 `FromSetting` 画齿轮 |
| exit-plan 审批 | `pkg/tui/overlays.go` `enterPlanEffortMode`：`if DefaultEffort == "" { options = append([]string{""}, options...) }`；唯一调用方 `overlays.go` `:1712-1713` 已有 `if len(selected.Efforts) != 0` 守卫 | 首项 | 同函数内 `effort == DefaultEffort` 画齿轮 |
| config panel | `pkg/tui/config_panel.go` `editEffort`：`rowDefault := SelectItem{Label: configRowDefaultEffort}` 末项；`configRowDefaultEffort = "Follow the model default"`；`configEffortSummary("")` 与 `configFieldValueText` 返回它 | 末项 | 无 |

`PickerItem` `pkg/turn/model.go`：`FromSetting bool \`json:"from_setting,omitempty"\``。

### `/connect` 页序（dev 行号）

`setupPageEffort` 在 `setup.go` 共 7 处：`:397` 常量、`:531` `run()` 分发、`:570` **唯一硬编码赋值**（`setupReviewEndpointChanged`：换端点后回档位页重问，`s.page, s.back = setupPageEffort, true`）、`:613/:621/:623/:625` `flowPages()` 的四张列表。`pageIndex()` 对不在列表的页返回 0 → `step(pages, 1)` 会跳到 `pages[1]`，所以 `:570` 的目标必须随 `flowPages()` 变。`run()` 循环里 `pages := s.flowPages()` 每轮调用一次（`:509`），回答后再读一次（`:585`）。

### 截图面板 `pkg/tui/setup.go` `customThinkingLevels`

```go
var customThinkingLevels = []struct{ Level, English, Chinese string }{
	{"minimal", "Minimal", "极低"}, {"low", "Low", "低"}, … {"max", "Max", "极致"},
}
var customThinkingOff = struct{ Level, English, Chinese string }{"none", "Off", "关闭思考"}
…
items = append(items, SelectItem{Label: level.Level + " " + level.Chinese, Description: level.English})
items = append(items, SelectItem{Label: customThinkingOff.Level + " " + customThinkingOff.Chinese, Description: customThinkingOff.English})
```

### fakeSelector 的「取消」语义（`pkg/tui/chat_session_test.go` `fakeSelector.Select`）

`selects` 耗尽时：`defaultOption == ""` → `("", false, nil)`（取消）；否则 `(defaultOption, true, nil)`（选预选）。**没有**独立的取消字段——测试里模拟 Esc 只能靠耗尽 + 空预选，而删掉空项后预选永不为空，所以 `/connect` 档位页在测试里**无法被 Esc**，只能被回答。

### 工作树注意

主树有**他人未提交**的改动：`pkg/tui/setup.go` 的三个 hunk 落在 `customTestConnection`（`customThinkingLevels` 之后），不重叠；`pkg/tui/setup_test.go` 新增 `TestConnectSetupPanelTestConnectionStaysInThePanel` / `…ReportsItsAnswer`。执行器在新 worktree 从 `dev` 开分支——这些未提交改动**不在** worktree 里，本计划所有行号以 `dev` 为准。

## 改动文件（且仅这些）

- `pkg/turn/models.go` — `EffortEnglishLabel`；新增 `PreselectedEffort`
- `pkg/turn/model.go` — `PickerItem.FromSetting` 删除
- `pkg/turn/executor.go` — `/model` 第二屏构造 + `chooseReasoningEffort` 文案
- `pkg/tui/setup.go` — `customThinkingLevels` / `customThinkingOff` / `customThinkingLevels()`；`effortLevels`（加 `preselect()`）；`effortPageChoices` / `effortPageLabel` / `effortDefault` / `promptDefaultEffort` / `flowPages` / `setupReviewEndpointChanged`；`reasoningEffortUnset`；`thinkingLabel`
- `pkg/tui/overlays.go` — `enterPlanEffortMode`、档位行绘制（删齿轮、光标用预选）
- `pkg/tui/run.go` — `/model` picker 渲染删 `FromSetting` 齿轮分支；无 Current 时光标用预选
- `pkg/tui/config_panel.go` — `editEffort`、`configEffortSummary`、`configFieldValueText`、`configRowDefaultEffort`
- `pkg/tui/reducer.go` — `effortFooterLabel` 注释
- 测试：`pkg/turn/model_test.go`、`pkg/tui/commands_test.go`、`pkg/tui/config_panel_test.go`、`pkg/tui/overlays_test.go`、`pkg/tui/reducer_test.go`、`pkg/tui/setup_test.go`、`pkg/tui/chat_session_test.go`

**范围外**：`pkg/run/*`、`pkg/config/*`、`pkg/process/*`、`pkg/state/*`、`pkg/gateway/*`（运行时与存储不动；gateway 若有 golden 钉住 `from_setting`，只更新 golden）；`frontend/**`、`editors/**`（436/437）；`pkg/tui/setup.go` 的 `customTestConnection`/`pickModel`/`providerModelOptions`。子代理配置的 TUI 侧（`subagent_models[].reason_effort`、`agents.<name>.default_reasoning_effort`）走 config panel 的 `editEffort`，自动覆盖。

## 执行环境

```bash
git worktree add .worktrees/exec-435-tui-effort-wire -b exec-435-tui-effort-wire dev
cd .worktrees/exec-435-tui-effort-wire
```

## 步骤

每步结束跑该步的 check；全绿（或标注的预期红）再进下一步。

### Step 1 · 标签表 + 预选口径

`pkg/turn/models.go`：

```go
// EffortEnglishLabel is how a terminal surface writes one thinking level: the
// wire id itself, lower-cased — the value the request carries (owner
// 2026-12-02: 「只显示英文真实值，即实际发送给llm的值」; 「必须全小写，off改为none」).
// "" is a row without a configured level and reads "default"; no picker lists
// it. The table matches frontend/src/locales/index.ts en, kept in step by
// TestEffortEnglishLabelMatchesTheWebEnTable. A level this build does not rank
// is shown as its own id.
func EffortEnglishLabel(id string) string {
	id = strings.ToLower(strings.TrimSpace(id))
	if id == "" {
		return "default"
	}
	return id
}

// PreselectedEffort is the level a picker opens on when nothing pins one — the
// one rule for every surface (owner 2026-12-03: 「默认选中默认值即可」): the
// level the row configures when the model offers it; else the level nearest
// "medium" in effortLevelOrder (medium, then the next higher, then the nearest
// lower); else "none" when the model can only switch thinking off (off is true
// only when "none" is one of the model's sendable levels); else "" (a model
// with nothing to pick shows no effort field at all).
func PreselectedEffort(configured string, levels []string, off bool) string {
	configured = strings.ToLower(strings.TrimSpace(configured))
	ordered := OrderedEfforts(levels)
	if configured != "" && ((configured == "none" && off) || slices.Contains(ordered, configured)) {
		return configured
	}
	if len(ordered) == 0 {
		if off {
			return "none"
		}
		return ""
	}
	at := slices.Index(effortLevelOrder, "medium")
	for _, level := range effortLevelOrder[at:] {
		if slices.Contains(ordered, level) {
			return level
		}
	}
	for i := at - 1; i >= 0; i-- {
		if slices.Contains(ordered, effortLevelOrder[i]) {
			return effortLevelOrder[i]
		}
	}
	return ordered[0]
}
```

`slices` 未 import（`pkg/turn/models.go:4-18`）则加；`effortLevelOrder` 同包（`:269`）。「仅未知档位」的模型（如 `["ultra"]`）落到最后的 `ordered[0]`，与 TS 版的 `efforts[0] ?? ''` 对齐。

新增 `answeredEffort`（契约 6）：
```go
// answeredEffort is the level this flow chose for the model it now names, ""
// when the page was skipped for a model without levels: the review, the probe
// and the save read this, never s.defaultEffort, which may belong to a model
// the person stepped back from (owner 2026-12-03: nothing is saved for a
// model that cannot take it).
func (s *llmSetup) answeredEffort() string {
	if s.effortAnswered && s.effortIdentity == s.effortTargetFor().key() {
		return s.defaultEffort
	}
	return ""
}
```

`""` → `"default"` 只在**句子**里出现（`executor.go` 的 `at … reasoning effort` / `set to …`、config panel 值列）；选择器列表里不再有空项。

同时改 `model_test.go` 的 `TestEffortEnglishLabelMatchesTheWebEnTable`：上方加注释「en 表由 plan 436 改为 wire 值；本测试在 436 落地前为预期红」；两个附加断言改为 `"ultra"` / `"high"`（`" HIGH "` → `"high"`）。**不要**为了让它绿去改 frontend。

新增 `TestPreselectedEffort`（表驱动九例，与 436 的 TS 九例同输入输出；Go 另加大小写折叠例）：`("high", [low medium high], false)→high`；`("", [low medium high], false)→medium`；`("", [low high], false)→high`；`("", [xhigh max], false)→xhigh`；`("", [minimal low], false)→low`；`("", [], true)→none`；`("", [], false)→""`；`("none", [low], true)→none`（off 为真时 none 是可发送档位）；`("", [none low high], true)→high`（none 不抢位）；`("HIGH", [low high], false)→high`（Go 独有：大小写折叠）。

**Check 1**：
```bash
export FOREBRAIN_HOME="$(mktemp -d)"
CGO_ENABLED=1 go build -tags fts5 ./pkg/turn ./pkg/tui
CGO_ENABLED=1 go test -tags fts5 -count=1 ./pkg/turn -run 'TestPreselectedEffort|TestEffortEnglishLabelMatchesTheWebEnTable' -v
```
预期：build exit 0；`TestPreselectedEffort` PASS（`--- PASS: TestPreselectedEffort` 1 行）；`TestEffortEnglishLabelMatchesTheWebEnTable` **FAIL**，失败信息形如 `level "none" is named "Off" in frontend/src/locales/index.ts`（**任一**键不匹配即可，map 遍历顺序随机；不能是 panic）。

### Step 2 · `/model` 第二屏删空项 + 删齿轮 + 光标用预选

`pkg/turn/executor.go` `execModel` 的 effort picker 段：

- 删 `if current == "" || configured == "" { ids = append([]string{""}, ids...) }`。
- 在 `ids := OrderedEfforts(chosen.ReasoningEfforts)` 之后加：
  ```go
  // A conversation that pins no level (a legacy empty pin) opens on the one
  // rule every surface shares — the row's default, else the nearest to medium
  // — so the picker has a row under the cursor whenever the model offers one.
  // A pin the row no longer sends is left as it is: no row is Current and the
  // terminal opens on the first level (run.go's `current == -1`), which stays.
  if current == "" {
      current = PreselectedEffort(configured, ids, slices.Contains(ids, "none"))
  }
  ```
  **事实**：`chosen.ReasoningEfforts` **可以含 `none`**——`pkg/llm/catalog.go` `applyModelOverride` 在 `ReasoningOff` 为真时前插 `"none"`，经 `modelReasoningEffortsForRow → SetupReasoningEfforts` 原样保留。所以 `off` 参数定死为 `slices.Contains(ids, "none")`。**`current := -1` 兜底保留**：`settings.Selection.Effort` 从未对协议裁剪后的档位列表校验（`executor.go:925`），会话钉着行已不发送的档位（行编辑、协议切换、`models.json` 覆盖）时无 Current 项——可达，不是死码。
- `PickerItem`：`ValueLabel: EffortEnglishLabel(effort)`（= wire 值）；删 `FromSetting: …` 行；`Current: effort == current` 不变（`current` 经预选后必在 `ids` 里，除非 `ids` 为空——那时 picker 不出现，见 `execModel` 上方 `len(ids)==0` 的早返回，确认存在）。
- `pkg/turn/model.go` 删 `FromSetting` 字段。grep `FromSetting` 全仓非测试：只剩 `executor.go`（本步删）与 `pkg/tui/run.go`。
- `pkg/tui/run.go` picker 渲染：删按 `FromSetting` 加齿轮的分支；**`current := -1` 的「无 Current 项」分支保留**（理由见 Step 2：钉着行已不发送的档位时可达），注释写明「a pin the row no longer sends is Current on nothing; the first level is where the cursor lands」。`selectorGearGlyph`/`panelAccentStyle` 若无其他引用则删 import。
- `chooseReasoningEffort`：`:984` `if effort != ""` 校验保持；`:999` `SelectModel(..., &effort)` 保持（旧客户端 3 段式 `decodeEffortChoice` 仍可能送 `""`）；`:997`/`:1002` 文案不变。按 Enter 在 Current 行**会写入**预选档位（用户主动按下即钉；与 web 436 的 `choose()` 口径一致——436 同步改为写）。

**两份计划落地之间**：`from_setting` 从 JSON 消失，web 读 `option.fromSetting` 为 `undefined`，`effort-setting-tag` 不画，无破坏。

**Check 2**：
```bash
CGO_ENABLED=1 go test -tags fts5 -count=1 ./pkg/turn -run 'TestModelEffortPicker|TestChooseReasoningEffort|TestSlashPicker' -v
```
更新 `model_test.go`：
- `TestModelEffortPickerMatchesTheWebChipOrder`：`values == {"Default","Minimal","Low","Medium","High"}` → `{"minimal","low","medium","high"}`；`:1107` 的 `labels` 含 `""` 断言删。
- `TestModelEffortPickerOffersDefaultOnlyWhenTheTruthIsToShow` → **删除**（主题不存在）。
- `TestModelEffortPickerMarksFromSettingApartFromCurrent` → **改名** `TestModelEffortPickerOpensOnTheRowsDefaultForALegacyEmptyPin`：`current=""`、`configured="high"`、efforts `[low medium high]` → `Items[2].Current==true`，JSON 不含 `from_setting`。
- `TestChooseReasoningEffortAcceptsTheExplicitDefault` **保留**（旧客户端兼容路径必须有测试）。
- 新增 `TestModelEffortPickerOpensOnTheNearestToMediumWhenTheRowHasNoDefault`：`current=""`、`configured=""`、efforts `[low high]` → `Items[1].Current==true`（`high`）。
- 基线 `--- PASS` 为 7；改后 7（删 1 增 1）。

### Step 3 · `/connect` 档位页删空项 + 无档位跳页 + 页序

`pkg/tui/setup.go`：

- `effortPageChoices`：删 `labels = append(labels, reasoningEffortUnset)` / `values[reasoningEffortUnset] = ""`；注释改为「the off switch first, the levels in the one picker order; values maps a label to the wire id it saves」。
- `effortPageLabel`：改为 `return turn.EffortEnglishLabel(effort)`（`""` → `"default"`，只用于 review 行与错误句）。
- `effortLevels` 加方法：
  ```go
  // preselect is where the page opens when nothing names a level: the one rule
  // every surface shares (turn.PreselectedEffort).
  func (e effortLevels) preselect() string {
      return turn.PreselectedEffort("", e.Levels, e.Off)
  }
  ```
- `effortDefault`：四处 `reasoningEffortUnset` 回落改为 `effortPageLabel(offered.preselect())`；首条守卫改为
  ```go
  if answered := s.answeredEffort(); answered != "" && offered.allows(answered) {
      return effortPageLabel(answered), ""
  }
  ```
  （身份比对 `effortIdentity == t.key()` 已在 `answeredEffort()` 里，这里不重复；原守卫 `offered.allows(s.defaultEffort)` 对 `""` 为真，会让 `effortPageLabel("")` 返回不在列表里的 `"default"`；改后 `values[selected]` 永不为 `""`，`effortAnswered && defaultEffort==""` 不可达，按 owner 规则不加防御，注释写明）；`:2536` note 文案改为 `effortPageLabel(stored) + " is no longer available for this model."`；`:2541-2543` 订阅 listing 自带默认保持（`t.Offer.DefaultEffort` 非空且在档位 → 它，否则落到 `preselect()`）。注释重写（删「finally the provider's own default」）。
- **跳页不泄漏（契约 6）**：`options()` 的 `effort := s.defaultEffort`、`probeParams()` 的 `appcfg.WithReasoningEffort(base, s.defaultEffort)`、`reviewFacts()` 的 `effortPageLabel(s.defaultEffort)` 三处改读 `s.answeredEffort()`。`options()` 上方注释「The page always answered…」重写为「The page answered for the model it now names, or was skipped for a model without levels — either way the row's old value is replaced, by "" in the skipped case」。
- `promptDefaultEffort`：`title` 里 `offered.empty()` 那句删掉（整页跳过，见下）。Esc 路径（`return false, err`）不变——契约 5。
- `flowPages()`：四张列表里的 `setupPageEffort` 拿出来，改为 `if s.offersEffortPage() { pages = append(pages, setupPageEffort) }` 再接后续页。新增：
  ```go
  // offersEffortPage reports whether the model in force has a level to pick:
  // the page with nothing to list would be an empty list (owner 2026-12-03:
  // a model without levels shows no effort field at all). It opens the state
  // DB only once a model is named — on the provider page there is nothing to
  // look up, and the stored row would not be this flow's.
  func (s *llmSetup) offersEffortPage() bool {
      if s.effortTargetFor().Model == "" {
          return false
      }
      target := s.effortTargetFor()
      row, found, err := s.storedRow()
      if err != nil { return true }
      return !s.effortLevelsFor(target, row, found).empty()
  }
  ```
  `flowPages()` 每轮被调两次（`run()` `:509` 与 `:585`），`offersEffortPage()` 经 `storedRow()` 打开 state DB——**可接受**（`storedRow` 本就被 `effortDefault` 在档位页调用；DB 是本地 SQLite），函数注释写明。**但 `setChoice` 必须先关它**：`setChoice` 的 `*s = llmSetup{…}` 会丢掉 `s.db` 句柄不关——回到供应商页再换一家，每次泄漏一个连接（现状就有，`offersEffortPage` 让它更常触发）。`setChoice` 开头加 `s.closeState()`（`stateDB()` 懒开，下次用到再开）。`Model == ""` 的早返回仍保留（供应商页没有模型可查）。
- `setupReviewEndpointChanged`（`:570`）：`s.page, s.back = setupPageEffort, true` → 目标改为「有档位页就回它，否则落到它之后那页」：
  ```go
  // A different endpoint is a different model row, so the level and the
  // authorization below it are answered again; a model without levels has no
  // level page to go back to, and goes on from where it would have been.
  pages := s.flowPages()
  if slices.Contains(pages, setupPageEffort) {
      s.page, s.back = setupPageEffort, true
  } else {
      s.page, s.back = pageAfterEffort(pages), true
  }
  ```
  ```go
  // pageAfterEffort is the first page after the level page in the flow — the
  // connection test for a custom model, the subagent page for every other way
  // in — for a model whose level page is skipped. All four flowPages branches
  // carry Subagents; Custom carries Connection too.
  func pageAfterEffort(pages []int) int {
      for _, page := range pages {
          if page == setupPageConnection || page == setupPageSubagents {
              return page
          }
      }
      return pages[len(pages)-1]
  }
  ```
  **不能**只写 `pageAfterEffort`：有档位模型换端点后 `answeredEffort()` 因 identity 变了返回 `""`，跳过重问会保存 `cap_default_effort=""`，违背「必选」。`review()` 只在 `!Custom && Subscription == ""` 分支提供「Change endpoint」，所以生产中 `pageAfterEffort` 恒返回 `setupPageSubagents`；Connection 分支只有直调单测会走。**现状无「Change endpoint」测试**（grep `setupReviewEndpointChanged` 在 `*_test.go` 为 0），Step 6 新增两例。
- `reasoningEffortUnset` 常量删除。grep `Provider default` 在 `setup.go`：`:2391`（`effortLevels` 文档注释 `"Provider default" is saying nothing`）一并改写。
- `thinkingLabel`：`turn.EffortEnglishLabel("none")` 现返回 `"none"`，无需改。

**Check 3**：
```bash
CGO_ENABLED=1 go build -tags fts5 ./pkg/tui
```
预期：build exit 0（生产代码已无 `reasoningEffortUnset` 引用）。**此时 `go test ./pkg/tui` 一定是 `[build failed]`**——`setup_test.go` 67 处、`chat_session_test.go` 3 处仍引用 `reasoningEffortUnset`，`commands_test.go:5185` 仍引用 `FromSetting`，`config_panel_test.go` 21 处仍引用 `configRowDefaultEffort`（Step 4 删）。断言级验证在 Step 6 之后做；本步不跑 test。

### Step 4 · exit-plan 审批删空项 + 删齿轮 + 光标用预选；config panel 删空项

`pkg/tui/overlays.go`：
- `enterPlanEffortMode`：删 `if strings.TrimSpace(selected.DefaultEffort) == "" { options = append([]string{""}, options...) }`；`planEffortOptions` 只含 `selected.Efforts`。光标：现状「`effort == DefaultEffort` 则停它」→ 改为「`effort == turn.PreselectedEffort(selected.DefaultEffort, selected.Efforts, false)` 则停它」。`planEffortCursor = 0` 的初值**保留并注释**：`PreselectedEffort` 对「仅未知档位」的 `Efforts`（如 `["ultra"]`）返回 `ordered[0]`，必在列表里，所以循环必有命中；但保留初值让「无命中」时停首档而不是越界——这与 `/model` 第二屏 `current := -1` 兜底同口径（可达性不同：这里不可达，但它是循环初值不是分支，不删）。
- 档位行绘制：删齿轮分支（`if effort != "" && effort == DefaultEffort { row += " " + …selectorGearGlyph }` 整段）；`panelAccentStyle`/`selectorGearGlyph` 若无其他引用则删。
- `planEffortOptions` 字段注释里 `"" being the bare 「Default」 entry` 删掉。
- `:1614` `effort := o.planEffortOptions[o.planEffortCursor]` 现在永远非空。

`pkg/tui/config_panel.go`：
- `editEffort`：删 `rowDefault` 项及其 `Status`；**光标规则（契约 8）**：`stored != "" && slices.Contains(levels, stored)` → `defaultIdx` = 存量索引、该项 `Status = ✓`（现状不变）；否则 `defaultIdx` = `PreselectedEffort(configSiblingConfiguredEffort(doc, path), levels, false)` 在 `levels` 里的索引、**无 ✓**。删 `if idx == len(items)-1 { return p.assign(doc, path, "", …) }`。注释重写（删「then the empty value — Row default … last」段），加一句「clearing the level is a config-file edit (owner 2026-12-03: the empty level is no longer a row)」。
- `configSiblingConfiguredEffort` **新增**，来源钉死：`ModelChoice.ConfiguredEffort` 在 `pkg/turn/models.go` `:847` 是 `appcfg.ReasoningEffort(configured.Params)`——**不是** cap 字段。config panel 已有 `configSiblingModelRef` 拿行引用、`configModelEfforts` 拿档位列表；用同一行解析路径（`appcfg.ResolveModelRef` 返回的 `entry`）取 `entry.Params` 后 `appcfg.ReasoningEffort(entry.Params)`。若 config panel 拿不到 `entry`（只有档位列表），**STOP**（见 STOP 条件）。
- **空列表守卫**：`configEffortLevels` 可以返回空——`configModelEfforts` 在 Google 协议（`filterSendableEfforts` → nil）、Anthropic 行档位全被裁掉、或 ref 失效（`ResolveModelRef` 失败且不是 `a/b` 形）时返回 nil，存量也为空则列表空。现状靠末项 `rowDefault` 保证 ≥1 行；删掉后 `items` 可能为 0，Enter 写 nothing——一个无解页。`editEffort` 在 `levels := p.configEffortLevels(doc, path, cur)` 之后加：
  ```go
  if len(levels) == 0 {
      // The model row offers nothing this build can send for it: no level to
      // pick, and nothing to clear to (owner 2026-12-03: the empty level is no
      // longer a row). The page says so and leaves the value as it is.
      return doc, configEffortNoLevelsNotice
  }
  ```
  `configEffortNoLevelsNotice = "This model has no thinking level this build can send."`（与 `configEffortNeedsModelNotice` 同列、同显示路径）。
- `configRowDefaultEffort` 常量删除；`configEffortSummary` 改为 `return turn.EffortEnglishLabel(level)`（`""` → `"default"`，仅值列）；`configFieldValueText` 两处 `configRowDefaultEffort` 改 `turn.EffortEnglishLabel("")`。grep `configRowDefaultEffort` 全部引用（含测试）。**保留** `configEffortNeedsModelNotice`。

**Check 4**：
```bash
CGO_ENABLED=1 go build -tags fts5 ./pkg/tui
grep -n "configRowDefaultEffort\|reasoningEffortUnset\|FromSetting\|selectorGearGlyph" pkg/tui pkg/turn --include=*.go | grep -v _test.go
```
预期：build exit 0；grep **0 命中**（`selectorGearGlyph` 常量本体 `overlays.go:5021` 也删——它只剩测试引用 `commands_test.go:5204/:5221`，Step 6 同改）。仍不跑 test（`[build failed]` 持续到 Step 6）。

### Step 5 · `customThinkingLevels` 面板只显示 wire 值

`pkg/tui/setup.go`：

```go
// customThinkingLevels are the levels a person may tick for a model no source
// documents, in the one order every picker draws them (turn's effort order).
// Each row is the wire id itself — the value the request carries (owner
// 2026-12-02) — so the web form's boxes read the same.
var customThinkingLevels = []string{"minimal", "low", "medium", "high", "xhigh", "max"}

// customThinkingOff is the capability page's seventh item: whether the model can
// turn thinking off at all. It is a capability the row keeps in its own column,
// never a level, so it is ticked independently of the six above and never
// travels in the level list (plan 311).
const customThinkingOff = "none"
```

`customThinkingLevels()`：
```go
items := make([]SelectItem, 0, len(customThinkingLevels)+1)
checked := make([]int, 0, len(s.efforts)+1)
for _, level := range customThinkingLevels {
	items = append(items, SelectItem{Label: level})
	if slices.Contains(s.efforts, level) {
		checked = append(checked, len(items)-1)
	}
}
items = append(items, SelectItem{Label: customThinkingOff})
if s.offDeclared {
	checked = append(checked, len(items)-1)   // 保留：重连时已存的关闭能力要打勾
}
```
`customThinkingLevels[idx].Level` → `customThinkingLevels[idx]`。grep `customThinkingLevels\[` / `\.Chinese` / `\.English` 在 `pkg/tui/` 全部出现（含测试）。

**Check 5**：`CGO_ENABLED=1 go build -tags fts5 ./pkg/tui` exit 0。测试在 Step 6 统一跑。

### Step 6 · 测试同步

按函数名定位（行号为 dev，仅作参考）。**`reasoningEffortUnset` 在 `setup_test.go` 共 67 行**，全部要改；下表列的是语义变化点，其余「过页用的 `reasoningEffortUnset`」改为该测试上下文的具体档位（**逐个看 fakeSelector 的 `selects` 顺序与 `answer()` 脚本**，不要盲替）。

**脚本偏移（删页的隐性风险）**：`flowPages()` 跳过档位页后，该流程之后所有 `selects`/`confirms`/`inputs` 的位置整体前移一位；`fakeSelector.Select` 在脚本耗尽时**回落到 `defaultOption` 并返回 `(defaultOption, true, nil)`**（`chat_session_test.go` `fakeSelector.Select`），所以偏移的脚本会「通过」而不断言任何东西。**先盘点再改**：对 `setup_test.go` / `chat_session_test.go` 里每个走 `/connect` 到 review 的用例，确认其夹具的模型**有档位**（`catalogModelOptions`/`installEffortTestCatalog` 种了 `reasoning_options`）还是**无档位**；无档位的用例脚本里原档位页那一位要删掉，并在该用例加 `selector.failUnexpectedSelect = true`（若该 fake 支持）或断言 `len(selector.selectLabels)` 等于期望页数——两者选一，报告里列出每个被改的用例名。

| 文件 | 测试 | 改法 |
|---|---|---|
| `pkg/tui/commands_test.go` | `TestSlashModelEffortPickerRendersTheWebLabels` | 自构的 `PickerItem{Label:"", ValueLabel:"Default", FromSetting:true}` 行删除（删字段后不编译）；`len(got)==4` → `3`；`"Off"/"xHigh"` → `"none"/"xhigh"` |
| 同 | `:5204`、`:5221` 的 `selectorGearGlyph` 断言 | 随常量删除一起删 |
| `pkg/tui/config_panel_test.go` | `TestConfigPanelEffortPickerOffersTheModelsLevels` / `…OffersOffWhenTheRowAllowsIt` / `…DropsOffOnTheMessagesProtocol` / `…OnAStoredModelRow` | 期望列表去掉末项 `configRowDefaultEffort`；**且 `Low/Medium/High` → 小写** |
| 同 | `…WritesTheChosenLevel` | `pick: configRowDefaultEffort → ""` 子用例删除；`xHigh→xhigh` 改 `xhigh→xhigh` |
| 同 | helper `effortPickerItems` | 以 `configRowDefaultEffort` 定位 picker 页 → 改以 `"default"`（值列）或 picker 标题定位 |
| 同 | `TestConfigPanelRendersTheValueColumn` / `…BuiltinSubagentsEntryProjectsTheAgentsStore` / `…EffortValueLabels` / `…NestedTemplateExploreTypePage` | 值列 `== configRowDefaultEffort` → `== "default"` |
| 同 | `…OnASubagentEntry` / `…SystemSubagentPinEditsInPlace` | `{label:"xHigh"}` → `"xhigh"` |
| 同 | `…ModelPickerWritesPassTheStoreValidator` | `{label: configRowDefaultEffort, ok: true}` 子用例删除 |
| 同 | `…EffortPickerNeedsAModel` | 定位方式同 helper |
| `pkg/tui/overlays_test.go` | `…ConfirmsWithThePickedLevel` | 行 `== "Off"` → `"none"`；齿轮断言删 |
| 同 | `…OffersDefaultForARowWithoutOne` | **删除**；替换为 `TestExitPlanEffortPickerOpensOnTheNearestToMediumForARowWithoutOne`：`DefaultEffort=""`、`Efforts=[low high]` → 第一行 `❯ high`、全文无 `default` 字样、无齿轮字符 |
| 同 | `…LeavesAirBelowTheQuestion` | `HasPrefix(…, "Off")` → `"none"` |
| `pkg/tui/reducer_test.go` | `TestComposerFooterUsesTheOneEffortLabelTable` | `:6540` `Contains(got, "glm-5.3 off")` → `"glm-5.3 none"`；`:6545` 的 `Contains(got, "glm-5.3 none")` 负断言**删除**（现在应为正） |
| `pkg/tui/setup_test.go` | `TestConfigureEffortPageUsesTheModelsLevels` | `want` 去掉 `reasoningEffortUnset`；默认项断言改为「行默认 / 最近 medium」 |
| 同 | `TestConnectDefaultEffortDefaultSelection` | `answer()` 脚本与 `selectOptions`/`selectDefaults` 全是 `"Low"/"Medium"/"High"` 大写 → 全改小写；`"Off"` → `"none"` |
| 同 | `TestConnectDefaultEffortNavigation` | 四个子测（dev `:4292/:4308/:4331/:4350`）：子测 1 已钉「Esc → 回模型页」，**不动**；`:4380` `selectOptions` / `:4385` `selectDefaults` 的 `Low/Medium/High/Off` 改小写；无「want it cleared」子测（首轮评审误报） |
| 同 | `TestConnectDefaultEffortOffSplit` | `"Off"` → `"none"`；「stale none → provider default」子用例改为「stale none → 最近 medium」 |
| 同 | `…RendersSingleChoice` | `"Low","Medium","High","Provider default"` → `"low","medium","high"`；`"Off"/"xHigh"` → `"none"/"xhigh"` |
| 同 | `…ProbeAndSession` | `{label: reasoningEffortUnset, want: ""}` 子用例删除 |
| 同 | `TestSubscriptionFlowDropsSettledSignInPage` | `flowPages()` 的 `want` 去掉 `setupPageEffort`（测试里无模型行 → 跳页）；**再加一例** `TestSubscriptionFlowKeepsTheEffortPageForAModelWithLevels`：种一个有档位的模型行 → `want` 含 `setupPageEffort` |
| 同 | `TestCustomModelFlowSavesTheProviderItDescribes` | review fact `"Default reasoning effort": reasoningEffortUnset` → `"default"` |
| 同 | `setup_test.go` 注释含 `Provider default`（`:2183`、`:3849`、`:3879`、`:4131`、`:4965`，grep 兜底） | 改写 |
| `pkg/tui/chat_session_test.go` | `TestPromptMainLLMSetupChatGPTUsesOAuthWithoutAPIKey` | `selects` 含 `reasoningEffortUnset` → 具体档位 |
| 同 | `TestPromptMainLLMSetupProviderDefaultLeavesEffortUnset` | **删除**（契约 5：档位页不可 Esc 跳过）。Esc → 回退已由 `TestConnectDefaultEffortNavigation` 子测 1 覆盖，且 `setup_test.go:4082-4104` 已有 `effortBackSelector`（`Select` 返回 `("", false, nil)` 的 stub）——**不新造 stub**；若要保留一条「Esc 不写 `s.defaultEffort`」的直调断言，用 `effortBackSelector` 调 `s.promptDefaultEffort()` 一次，断言 `(false, nil)`、`s.defaultEffort == ""`、`s.effortAnswered == false` |
| 同 | `TestChooseModelEffortLeavesTheConfigFileAlone` | `"set to xHigh."` → `"set to xhigh."` |
| `pkg/turn/model_test.go` | `…"set to High."` 两例 | → `"high"` |

新增：
- `pkg/tui/setup_test.go` `TestConfigureEffortPageSkipsWhenTheModelWithNoLevels`：**夹具**——自定义模型，能力页一个不勾、也不勾关闭（`thinkingAnswered=true, efforts=[], offDeclared=false`）→ `effortLevelsFor` 返回已知且空 → `flowPages()` 不含 `setupPageEffort`。**不要**用「目录命中且 `reasoning_options` 为空」做夹具：dev 上 `asksThinkingLevels()` 对该情况返回 **true**（`len(levels)==0` → 会进能力页问），不是跳页。再直调 `s.setupReviewEndpointChanged` 分支（走 `run()` 的 review → Change endpoint，或直接构造 `s.page = setupPageReview` 后驱动）→ `s.page` 落在 `pageAfterEffort(flowPages())`（默认分支 = `setupPageSubagents`）。
- `pkg/tui/setup_test.go` `TestConfigureReviewEndpointChangedReasksTheLevelForAModelWithLevels`（**现状无 Change endpoint 测试，评审 #1 回归**）：默认分支、模型有档位、档位页答 `high` → review 选「Change endpoint…」→ 改端点 → 断言下一页是 `setupPageEffort`（`selector.selectLabels` 末项标题含「Default reasoning effort」），**不是** `setupPageSubagents`；再答 `low` 保存 → `*options.CapDefaultEffort == "low"`。
- `pkg/tui/setup_test.go` `TestConfigureEffortPageSkippedLeaksNoStaleAnswer`（契约 6 回归）：默认分支给模型 A（有档位）答 `high` → 回模型页改选无档位的 B → `flowPages()` 跳过档位页 → 断言 `s.options().CapDefaultEffort` 非 nil 且 `*==""`、`s.probeParams()` 不含 `reasoning.effort`、review fact「Default reasoning effort」值为 `"default"`。
- `pkg/tui/setup_test.go` `TestConfigureEffortPageOpensOnTheNearestToMedium`：有档位 `[low high]`、行默认空 → `selector.selectDefaults[档位页]` 为 `"high"`。
- `pkg/tui/config_panel_test.go` `TestConfigPanelEffortPickerSaysSoWhenTheModelSendsNoLevel`：sibling 模型走 Google 协议（或 ref 失效）→ `editEffort` 返回 `configEffortNoLevelsNotice`，不开 picker，doc 不变。

**Check 6**：
```bash
export FOREBRAIN_HOME="$(mktemp -d)"
gofmt -l cmd pkg third_party plugins        # 必须无输出
CGO_ENABLED=1 go vet -tags fts5 ./pkg/turn ./pkg/tui
CGO_ENABLED=1 go test -tags fts5 -count=1 ./pkg/turn ./pkg/tui
```
预期：`ok` 两行；**允许且仅允许** `TestEffortEnglishLabelMatchesTheWebEnTable` 红（436 落地后转绿）。若其他红，诊断后修，不要用 `-run` 绕过。`TestCustomModelFlow*` 若断言 `minimal 极低` 等则更新为纯 wire 值。

### Step 7 · 更广的检查

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export FOREBRAIN_HOME="$(mktemp -d)"
CGO_ENABLED=1 go vet -tags fts5 ./...
CGO_ENABLED=1 go test -tags fts5 -count=1 ./pkg/gateway ./pkg/process ./pkg/run
```
预期：vet exit 0；三个包 `ok`。`/model` picker 的 JSON 形状变了（`from_setting` 消失）——`pkg/gateway` 若有 golden 钉住该字段，更新 golden 并在报告里列出；若 golden 之外有读取逻辑依赖该字段，STOP（越界到 436）。

## 测试计划

- **新增**：`TestPreselectedEffort`（`pkg/turn`，表驱动 10 例）、`TestModelEffortPickerOpensOnTheNearestToMediumWhenTheRowHasNoDefault`、`TestExitPlanEffortPickerOpensOnTheNearestToMediumForARowWithoutOne`、`TestConfigureEffortPageSkipsWhenTheModelWithNoLevels`、`TestConfigureReviewEndpointChangedReasksTheLevelForAModelWithLevels`、`TestConfigureEffortPageSkippedLeaksNoStaleAnswer`、`TestConfigureEffortPageOpensOnTheNearestToMedium`、`TestSubscriptionFlowKeepsTheEffortPageForAModelWithLevels`、`TestConfigPanelEffortPickerSaysSoWhenTheModelSendsNoLevel`。
- **改**：上表全部。
- **回归**：`pkg/turn` + `pkg/tui` 全绿（除标注的一条预期红）；`pkg/gateway`/`pkg/process`/`pkg/run` 全绿。
- **失败路径**：旧 3 段式 `decodeEffortChoice` 送 `""` → 仍接受；会话钉着行已不发送的档位 → `/model` 第二屏无 Current、光标停首档；无档位模型 `/connect` 不进档位页、Change endpoint 落到 effort 之后那页、`options()` 不泄漏上一个模型的档位；有档位模型 Change endpoint 回档位页重问；config panel sibling 模型无档位 → 提示句不开 picker；`promptDefaultEffort` 收到 `("", false, nil)` → 不写 `s.defaultEffort`。

## Done 判据

1. `git diff --name-only dev` 只含「改动文件」节列出的路径。
2. `grep -rn "reasoningEffortUnset\|configRowDefaultEffort\|Follow the model default\|Provider default" pkg/tui pkg/turn` → **0 命中**（含测试、含注释）。
3. `grep -rn "FromSetting\|from_setting\|selectorGearGlyph" pkg/tui pkg/turn pkg/gateway --include=*.go` → 0 命中（含测试——`commands_test.go:5204/:5221` 的齿轮断言随常量一起删；gateway golden 里的字段随 golden 更新归零）。
4. `grep -rn '"Off"\|"xHigh"\|"Minimal"' pkg/tui pkg/turn` → 0 命中。
5. `grep -n "Chinese\|极低\|关闭思考" pkg/tui/setup.go` → 0 命中。
6. Step 6/7 命令结果如预期；`TestEffortEnglishLabelMatchesTheWebEnTable` 是唯一允许的红，报告里写明「由 436 转绿」。
7. 真机：`make build` 后在 Terminal 里跑 `./build/bin/forebrain` → `/connect` → 自定义模型 → 档位勾选页每行只有 wire 值；有档位模型进「Default reasoning effort」页、列表无「Provider default」、光标在最近 medium；`/model` 选模型后第二屏只有档位、无「Default」、无齿轮；footer 在 `effort=""` 的存量会话不显示强度段、在 `none` 的会话显示 `none`。截图三张附报告（`run-forebrain` skill 的截图方式）。

## STOP 条件

- 基线 drift：`git show dev:pkg/turn/models.go | grep -c 'return "Off"'` ≠ 1，或 `pkg/tui/setup.go` 的 `flowPages()` 四张列表里 `setupPageEffort` 的位置与摘录不符。
- `flowPages` 改页序后，除 `:570` 之外还有其他硬编码页常量的回退目标（grep `s.page, s.back =` 全部出现）→ 列出并逐个按「flowPages 切片索引」改；若超过 3 处 → STOP 报告。
- config panel 现有的行解析路径拿不到 `entry.Params`（`configSiblingConfiguredEffort` 无法在不新增 `pkg/process`/`pkg/state` 依赖的前提下实现）→ STOP；改为仅「最近 medium」回落并在报告里写明 config panel 不读行默认。
- `pkg/gateway` golden 之外有读取 `from_setting` 的逻辑 → STOP（越界到 436）。
- config panel 删空项后，既有「恢复默认」按钮（`configDefaultActionLabel`）对 effort 字段的行为与本计划冲突 → STOP 报告。
- 任何一步需要改 `pkg/run`、`pkg/config`、`pkg/process`、`pkg/state` → STOP。
- Step 6 需要改的测试用例超过本表 + 67 行 `reasoningEffortUnset` 替换之外 **30 行** → STOP 报告，不要即兴改语义。

## 维护说明

- **合并序**：435 须在 436 之后或同时合并进 `dev`（golden test 依赖 436 的 en 表）。
- 标签表现在与 web en 表**逐字相同**（都是 wire 值），`TestEffortEnglishLabelMatchesTheWebEnTable` 的意义从「对照显示名」变为「防 web 改回显示名」；保留。
- 预选口径 `turn.PreselectedEffort` 与 web `preselectedEffort`（436）是同一规则的 Go/TS 两份实现，九个共享用例同输入输出；Go 另折大小写并收 `off` 参数。改口径时两处同改。
- `/connect` 档位页对有档位模型是必答页——这是现状 `run()` 循环 + 删空项的自然结果，owner「默认思考档位改成必选」在 TUI 就这样落地；没有新增「Esc 留在页面」的逻辑。跳页时 `answeredEffort()` 保证不泄漏上一个模型的答案；有档位模型 Change endpoint 回档位页重问（`slices.Contains(pages, setupPageEffort)`），无档位才落到之后那页。
- `run.go` picker 的 `current := -1` 兜底**保留**：会话钉着行已不发送的档位（行编辑/协议切换）时无 Current 项，可达；不是死码。
- config panel `editEffort` 对「sibling 模型无可发送档位」改为提示句（`configEffortNoLevelsNotice`），不开空 picker。
- `FromSetting`/齿轮删除后，`/model` 与 web chip 不再提示「这档是模型行默认」——owner 明示「对用户透明，不需要向用户暴露细节」。
- 存量 `""` 的会话在 `/model` 第二屏会以预选档位为 `Current`，按 Enter 即**写入**该档位（从「不传」变成「显式传」）——用户主动操作，可接受；436 的 `choose()` 同口径。
- 旧 note `extensions/ad_hoc/notes/2026-11-18-*effort*` 与 `2026-11-19T10-18-21-effort-off-row-no-wire-id.md` 已被本裁决覆盖；执行器不改 memory，由本会话的 agent 在落地后追加覆盖 note。

## Implementation Status

**Verdict**: APPROVE（tech lead 在执行器 worktree 内独立重跑全部 Done 判据）
**Worktree**: `.worktrees/exec-435-tui-effort-wire`，分支 `exec-435-tui-effort-wire`
**Executor**: alibaba/deepseek-v4.1-flash-1017
**Commits**: `5316cd2a` on `f731411a`（15 files，+885/−562）
**合并序提醒**: 须在 436 之后或同时合并进 `dev`（`TestEffortEnglishLabelMatchesTheWebEnTable` 依赖 436 的 en 表）。

### 评审者亲跑（worktree 内）
- Done 1 scope：`git diff --name-only f731411a..HEAD` = 15 个清单内文件；`git status --porcelain` 空。
- Done 2/3/4/5 grep：`reasoningEffortUnset|configRowDefaultEffort|Follow the model default|Provider default` 0；`FromSetting|from_setting|selectorGearGlyph` 0（含 pkg/gateway）；`"Off"|"xHigh"|"Minimal"` 0；`Chinese|极低|关闭思考` 0。
- `gofmt -l cmd pkg third_party plugins` 空；`go vet -tags fts5 ./pkg/turn ./pkg/tui` exit 0；`go vet -tags fts5 ./...` exit 0。
- `go test ./pkg/turn ./pkg/tui`：`pkg/tui` **ok**（228s）；`pkg/turn` 仅 `TestEffortEnglishLabelMatchesTheWebEnTable` FAIL（`level "xhigh" is named "xHigh" in frontend/src/locales/index.ts`）——唯一允许的红，436 落地后转绿。
- `go test ./pkg/gateway ./pkg/process ./pkg/run`：三包 **ok**。gateway 无 golden 钉 `from_setting`。
- Done 7 真机：执行器用 tmux `capture-pane` 文本截图三张（能力页 `minimal/low/medium/high/xhigh/max/none` 无中文无英文列；档位页 `none/minimal/❯ low` 无 Provider default 无齿轮；`/model` 第二屏同；footer `custom/gpt-4o-vendor low`）。PNG 截图未做（执行器环境限制，已申报）。

### 偏差（执行器主动申报，评审核定为契约内）
- **超出 STOP 阈值**：测试 diff +604/−380（计划表 + 67 + 30 的上限被超过）。原因：计划的测试表不完整——另有 ~12 个用例断言了被删的空行或显示名（`TestModelEffortPickerOrdersTheRowsOwnLevelsWhenTheCatalogHasNone`、`TestChooseModelUsesTheModelsOwnEffortLevels`、`TestConnectDefaultEffortSubscriptionPersistsAfterExecute`、`TestConnectDefaultEffortUsesSelectedIdentity` 子用例、`TestConnectSetupPanelTestConnection*`、`TestConfigPanelAgentPageSharedDefinitionIsReadOnly` 等）。逐条审核：语义变化仅为契约要求（删空行、小写、预选、无档位跳页、Esc 回退落点）。
- `TestConnectDefaultEffortSubscriptionPersistsAfterExecute` 第二趟原「选 provider default 清空」路径消失 → 改为「用户选的档位胜过存量 `low` 与 listing 的 `medium`」。
- `TestConnectDefaultEffortUsesSelectedIdentity` 的 primary-row 子用例：该行无档位 → 改为断言无页且 `answeredEffort()==""`（不泄漏）。
- `TestConnectDefaultEffortNavigation` 订阅子测：`chatGPTLike()` 无档位，为保留「Esc 在档位页」前提给 offer 加了 `Efforts`。
- `TestCustomModelFlowSavesTheProviderItDescribes`：review 行为 `"medium"` 而非计划写的 `"default"`——fake 对（现在必答的）档位页答了预选默认。计划此处写错，执行器对。
- 新增 `TestPromptMainLLMSetupEffortPageEscAnswersNothing`（复用 `effortBackSelector`，按计划不新造 stub）。
- 环境：worktree 缺 gitignored `third_party/`，从主树复制；Go build cache 残留已删 434 worktree 的 pkg-config 结果致链接失败，`go clean -cache` 修复。无仓库改动。

### 未做
- PNG 截图（Done 7 的「截图」以文本捕获代替）。

**Merged**: `dev` `be7d7d2d`（owner 2026-12-03「合并回主树dev分支，再删除worktree和同名分支」；ff 合并，rebase 后提交 `5316cd2a`→`be7d7d2d`）；worktree 与同名分支已删除。合并态验证见 README 索引条目。
