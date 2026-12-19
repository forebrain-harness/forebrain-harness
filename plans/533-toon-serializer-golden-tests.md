# Plan 533: 为 TOON 与 TOML 的导出解析入口建立直接黄金测试

- **Generated and delivered by**: qoqo/DeepSeek-Flash@max
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan
> in `plans/README.md` — unless a reviewer dispatched you and told you they
> maintain the index.
>
> **Drift check (run first)**: planned-at 基线是
> `1cec849d1a090429140ddbbfad421dbda2182030`。先跑
> `git diff --stat 1cec849d1a090429140ddbbfad421dbda2182030 -- pkg/tool/serialize.go pkg/mcp/toon_filter.go pkg/mcp/toon_filter_test.go`
> 与 `git status --porcelain -- pkg/tool/serialize.go pkg/tool/serialize_test.go pkg/mcp/toon_filter.go pkg/mcp/toon_filter_test.go`。
> 再确认内容锚（**行号漂移不算，内容不一致才算 STOP**）：
>
> ```bash
> cd "$(git rev-parse --show-toplevel)"
> export BASE="$(git rev-parse HEAD)"
> export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
> grep -c '^func EncodeTOON(v any) string' pkg/tool/serialize.go                                      # 期望 1
> grep -c '^func JSONToTOON(raw string) (string, bool)' pkg/tool/serialize.go                        # 期望 1
> grep -c 'dec.UseNumber()' pkg/tool/serialize.go                                                   # 期望 1
> grep -c 'if out == "" || len(out) >= len(trimmed)' pkg/tool/serialize.go                          # 期望 1
> grep -c '^func ParseTOMLDocument(src string) (map\[string\]tomlValue, error)' pkg/tool/serialize.go # 期望 1
> grep -c '^func TestApplyTOONCompressesUniformJSONArray' pkg/mcp/toon_filter_test.go               # 期望 1
> grep -c 'if encoded, ok := tool.JSONToTOON(text); ok && len(encoded) < len(text)' pkg/mcp/toon_filter.go # 期望 1
> grep -Rns --include='*_test.go' -E 'EncodeTOON|JSONToTOON|ParseTOMLDocument' pkg | wc -l          # 期望 0
> test ! -e pkg/tool/serialize_test.go                                                               # 必须成功：文件尚不存在
> ```
>
> 若最后一条已经非零，打开现有测试逐案对账；覆盖本计划全部矩阵就 STOP 报告重复，
> 不要建立第二个序列化测试入口。

## Status

- **Priority**: P2（编码结果直接进入模型上下文；错误重编码会改变模型看到的工具数据）
- **Effort**: M（一个测试文件；TOON 形态矩阵与 TOML 子集解析都要直接固定）
- **Risk**: LOW（只新增 characterization tests，不改生产输出）
- **Depends on**: none
- **Category**: tests（2026-12-10 审计 F22）
- **Planned at**: commit `1cec849d`（dev），2026-12-18

## Why this matters

`pkg/mcp` 会把 MCP 工具结果里的 JSON 文本块改写成 TOON，改写后的字符串直接进入模型
上下文。现有测试只从 MCP 外层验证“通常能压缩、失败时保留原文”，没有直接钉住
`pkg/tool` 的标量、嵌套、表头、数字精度、unicode、quoting 和空输入语义；一个排序、
数字或引号回归可能在外层测试仍显示“变小了”时改变数据。TOML 部分也要按真实导出
面补测：本文件没有 TOML 编码器，唯一导出的是 `ParseTOMLDocument`。

## Current state

### 导出 API 盘点：一共三个，不存在第四个 TOML 编码入口

`pkg/tool/serialize.go` 当前 1032 行，包级导出函数为：

| 函数 | 位置 | 当前职责 |
|---|---|---|
| `EncodeTOON(v any) string` | `pkg/tool/serialize.go:19` | 把 JSON unmarshal 后的 Go 值写成 TOON；去掉末尾换行 |
| `JSONToTOON(raw string) (string, bool)` | `pkg/tool/serialize.go:28` | JSON 解码、`UseNumber`、拒绝 trailing document；TOON 不更短就 fail-open |
| `ParseTOMLDocument(src string) (map[string]tomlValue, error)` | `pkg/tool/serialize.go:545` | 解析仓库明确支持的 TOML 子集；不是编码器 |

`JSONToTOON` 的完整控制面在 `pkg/tool/serialize.go:28-51`：

```go
func JSONToTOON(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return raw, false
	}
	// Only objects and arrays carry structural overhead worth removing.
	if c := trimmed[0]; c != '{' && c != '[' {
		return raw, false
	}
	var v any
	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		return raw, false
	}
	// Reject trailing content: a concatenation of documents is not a value.
	if dec.More() {
		return raw, false
	}
	out := EncodeTOON(v)
	if out == "" || len(out) >= len(trimmed) {
		return raw, false
	}
	return out, true
}
```

TOON 形态选择位于同文件 :54-157：object key 排序；array 依次选择 empty、inline、
uniform-object tabular、list。`toonTabularFields`（:223-253）要求至少两行、key 集相同且
值都是 scalar；`toonNumberToken`（:344-359）对 canonical `json.Number` 直传原始数字；
`toonNeedsQuote`（:434-462）会在字符串像数字、含结构字符或行内逗号时加引号。

TOML 支持面写在 `pkg/tool/serialize.go:510-545`：table header、array of tables、
quoted segment、四种字符串、integer/boolean/float、array、inline table 和注释。它不是
完整 TOML 标准实现；测试只能固定这份文档化子集，不得为了让测试“更全”而扩展 parser。

### 现有七条 MCP 测试都是间接用例

`pkg/mcp/toon_filter.go:69-77` 的实际消费点：

```go
if typ, _ := x["type"].(string); typ == "text" {
	if text, ok := x["text"].(string); ok && len(text) >= toonMinBytes {
		if encoded, ok := tool.JSONToTOON(text); ok && len(encoded) < len(text) {
			x["text"] = encoded
			changed = true
		}
	}
}
```

`pkg/mcp/toon_filter_test.go` 有七条测试：压缩 uniform array、非 JSON 文本、image、
非法 JSON、小结果、env opt-out、TOON-before-truncation。范式照
`TestApplyTOONCompressesUniformJSONArray`（:36-70）：标准库 testing、真实 JSON fixture、
明确断言外层形状与数据未丢。但它没有直接调用三个导出函数；上面的 drift grep 实测
全仓 `_test.go` 对它们的引用为 0。

## Approach

新建且只新建 `pkg/tool/serialize_test.go`，使用 `package tool` 和标准库
`testing` / `encoding/json` / `reflect` / `strings`。采用表驱动黄金测试，`want` 是完整
字符串或完整嵌套 map，不使用“包含几个字段就算通过”的弱断言。

- `EncodeTOON` 直接给 `map[string]any`、`[]any`、`json.Number` 等已解码值，逐字钉住
  编码形态。
- `JSONToTOON` 同时断言 `(output, ok)`；`ok=false` 时必须返回**原始 raw，包括原始
  前后空白**，不是 trimmed 版本。成功时额外断言 `len(output) < len(strings.TrimSpace(raw))`。
- `ParseTOMLDocument` 用 `reflect.DeepEqual` 固定嵌套 map、scalar 的 Go 类型、array 与
  array-of-tables；错误用例要求非 nil error，且不返回看似可用的部分文档。
- 不改生产代码、不引入第三方 golden 库、不写额外 `.golden` 文件。所有黄金值就在测试
  table 中，便于 review。

## Files to change

| 文件 | 改动 |
|---|---|
| `pkg/tool/serialize_test.go`（新建） | 三个导出函数的直接黄金测试、fail-open 矩阵、TOML 错误矩阵 |

**不改**：`pkg/tool/serialize.go`、`pkg/mcp/toon_filter.go`、
`pkg/mcp/toon_filter_test.go`、任何 MCP 输出阈值或环境变量。现有七条间接测试只作为
回归护栏，不复制成另一套 `pkg/tool` 外层测试。

## Verification

```bash
cd "$(git rev-parse --show-toplevel)"
export BASE="$(git rev-parse HEAD)"
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
gofmt -l cmd pkg third_party plugins        # 必须空
CGO_ENABLED=1 go vet -tags fts5 ./...       # 必须静默
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tool ./pkg/mcp -count=1
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tool -count=1 \
  -run 'TestEncodeTOONGolden|TestEncodeTOONFormsGolden|TestEncodeTOONQuotingGolden|TestJSONToTOONGolden|TestJSONToTOONFailsOpen|TestParseTOMLDocumentGolden|TestParseTOMLDocumentRejectsMalformedInput' -v
```

`pkg/tool` 已有 `TestMain`（`pkg/tool/session_tools_test.go:37-63`）会覆盖
`FOREBRAIN_HOME` 并安装词典；命令仍统一传 scratch home，不依赖开发机状态。
本计划不改 import 图，不重跑 `scripts/package-graph.sh`，也不需要 `pkg/architecture`。

## Steps

### Step 1 — 固定开工基线并跑现有间接护栏

```bash
cd "$(git rev-parse --show-toplevel)"
export BASE="$(git rev-parse HEAD)"
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
test -n "$BASE"
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/mcp -count=1 \
  -run 'TestApplyTOON|TestToonDisabledByEnv|TestProcessToolResultJSONAppliesTOONBeforeTruncation'
```

**Verify**: 七条既有相关测试全 PASS，块内 `test -n "$BASE"` 成功。若失败且本计划尚未写文件，
记录为开工基线失败，不改 serializer 去修它。

### Step 2 — 写 `EncodeTOON` 与成功侧 `JSONToTOON` 黄金表

新建 `TestEncodeTOONGolden`，至少包含下列精确用例（表里的 Go 字符串就是完整期望，
没有末尾换行）：

| 输入 | 完整期望 |
|---|---|
| `nil`、`true`、`"plain"` | 分别为 `null`、`true`、`plain` |
| `json.Number("9007199254740993")` | `9007199254740993`，不得变成 `9007199254740992` 或科学计数法 |
| `map[string]any{}`、`[]any{}` | 分别为空字符串、`[]` |
| 一个 `outer` object，内含 `text="你好"`、`enabled=true`、`missing=nil` | `"outer:\n  enabled: true\n  missing: null\n  text: 你好"`；同时证明嵌套缩进、key 排序与 unicode 不转义 |
| 两个 uniform object 组成的 array，字段为 `id` / `name` | `"[2]{id,name}:\n  1,first\n  2,第二"` |

新增 `TestEncodeTOONFormsGolden`，把基线 `serialize.go:80-93`、:135-181 的每个形态分支
写成独立子测试。以下输入均为直接构造的 Go 值，期望是完整 Go 字符串字面量；不得调用
`EncodeTOON` 或 `JSONToTOON` 生成 `want`：

| 分支 | 输入 | 精确 `want` |
|---|---|---|
| 非空 primitive inline array | `[]any{"alpha", json.Number("2"), true, nil}` | `"[4]: alpha,2,true,null"` |
| 两个统一嵌套 object 的 keyed-tabular | 根 map 的 `alpha` 为 `{id: json.Number("1"), name: "第一"}`，`beta` 为 `{id: json.Number("2"), name: "第二"}` | `"[2:]{id,name}:\n  alpha: 1,第一\n  beta: 2,第二"`；注意 keyed 表头是 `[2:]`，不是普通数组的 `[2]` |
| 单 object array 必须走 list，而非 tabular | `[]any{map[string]any{"id": json.Number("1"), "name": "only"}}` | `"[1]:\n  - id: 1\n    name: only"` |
| 异构 object array 必须走 list | 第一项 `{id: json.Number("1")}`，第二项 `{id: json.Number("2"), extra: true}` | `"[2]:\n  - id: 1\n  - extra: true\n    id: 2"`；第二项按 key 排序为 extra→id |
| 嵌套 list item，含非空与空 array | `[]any{[]any{json.Number("1"), json.Number("2")}, []any{}}` | `"[2]:\n  - [2]: 1,2\n  - []"`；固定 `spliceListMarker` 后内层 array 与 `- ` 同行 |

新增 `TestEncodeTOONQuotingGolden`，直接对应基线 `serialize.go:434-461`：

| 输入 Go string | 精确 `want`（Go 字面量） |
|---|---|
| `"123"` | `"\"123\""`：像数字的 string 必须仍可读回 string |
| `"true"`、`"false"`、`"null"` | 分别为 `"\"true\""`、`"\"false\""`、`"\"null\""` |
| `"[]"`、`"-"` | 分别为 `"\"[]\""` 与 `"\"-\""` |
| `"a:b"`、`"[x]"` | 分别为 `"\"a:b\""`、`"\"[x]\""`：结构字符触发 quoting |
| `" padded "` | `"\" padded \""`：首尾空白必须保留在引号内 |
| `"line\nbreak"` | `"\"line\\nbreak\""`：换行以反斜杠转义，不产生第二条 TOON 行 |
| `"- list"` | `"\"- list\""`：list-marker 前缀必须 quoting |
| `""` | `"\"\""`：空 string 是两个双引号，不是空文档 |
| 根标量 `"comma,here"` | `"comma,here"`：非 row 上下文的逗号不触发 quoting |
| `[]any{"comma,here"}` | `"[1]: \"comma,here\""`：同一 string 在 inline row 中必须 quoting |

这些 golden 全由上述基线分支逐字推导；若实际输出不同，先按 drift check 判断实现是否
已经变化，不得以当前输出反向覆盖表中的手工预期。

新建 `TestJSONToTOONGolden`，成功表至少放入：

1. raw：
   ```json
   [{"id":9007199254740993,"name":"张三"},{"id":2,"name":"server,west"}]
   ```
   期望：
   ```text
   [2]{id,name}:
     9007199254740993,张三
     2,"server,west"
   ```
   这一例同时钉住 array header、`UseNumber` 大整数精度、unicode、行内逗号 quoting。
2. raw：
   ```json
   {"outer":{"text":"你好","enabled":true,"missing":null}}
   ```
   期望：
   ```text
   outer:
     enabled: true
     missing: null
     text: 你好
   ```
3. 一个更长、重复字段的 uniform array fixture，断言输出稳定且确实更短；可复用
   `pkg/mcp/toon_filter_test.go:13-34` 的 rows 构造思路，但在本文件写小型本地 helper，
   不跨包复制 MCP envelope。

每个成功用例都用 `got == want && ok` 判等；不要只 `strings.Contains`。

**Verify**:

```bash
cd "$(git rev-parse --show-toplevel)"
export BASE="$(git rev-parse HEAD)"
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tool -count=1 \
  -run 'TestEncodeTOONGolden|TestEncodeTOONFormsGolden|TestEncodeTOONQuotingGolden|TestJSONToTOONGolden' -v
```

期望四个 PASS。若黄金值与实际输出不同，先逐行对照 drift 时的源码；不要直接把实际
输出抄成新预期。确认源码已发生语义漂移则 STOP。

### Step 3 — 写 `JSONToTOON` 的 fail-open 与“不更小”矩阵

新增 `TestJSONToTOONFailsOpen`，每例都要求 `ok == false && got == raw`：

| 场景 | raw |
|---|---|
| 空输入 | `""` |
| 只有空白，必须原样返回 | `" \n\t"` |
| 合法 scalar 不属于对象/数组转换面 | `"true"`、`" 1 "` |
| 非 JSON | `"{not json"` |
| trailing second document | `"{\"a\":1} {\"b\":2}"` |
| 空 object 编码为空，不能替换原文 | `"{}"` |
| TOON 比 JSON 更大，必须保留原文 | `"[1]"`（TOON 为 `[1]: 1`） |
| TOON 与 JSON 同长，也不能采用 | `"[]"` |

另加 malformed nested JSON 与只有前导 `[` 的输入，确保 decoder 错误路径也原样返回。
这些断言不得调用 `EncodeTOON` 生成 `want`；否则实现错时测试会跟着错。

**Verify**:

```bash
cd "$(git rev-parse --show-toplevel)"
export BASE="$(git rev-parse HEAD)"
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tool -count=1 \
  -run 'TestJSONToTOONFailsOpen' -v
```

期望 PASS，且每个子测试都明确检查原始空白与原始字节未丢。

### Step 4 — 按真实导出面写 TOML 黄金与错误表

新增 `TestParseTOMLDocumentGolden`。用一个文档同时覆盖注释、四种 scalar、quoted
header、unicode、array、inline table 和 array-of-tables；例如：

```toml
title = "演示" # trailing comment
enabled = true
count = 9007199254740993
ratio = 1.25
[projects."/path/含中文"]
servers = ["one", { name = "two", enabled = false }]
[[tests."browser@openai-bundled"]]
name = "first"
[[tests."browser@openai-bundled"]]
name = 'literal'
```

用完整 `map[string]any` 做 `reflect.DeepEqual`：`count` 必须是 `int64(9007199254740993)`，
`ratio` 必须是 `float64(1.25)`；`servers` 是 `[]any`，第二项是
`map[string]any{"name":"two", "enabled":false}`；两个 `tests` entry 顺序必须为
first → literal。另加 multi-line basic / literal string 与 escape 子用例，固定文档注释
声称支持的四种字符串，不要扩到 datetime 等未支持语法。

空输入与 comment-only 输入必须返回非 nil 空 map、nil error。

新增 `TestParseTOMLDocumentRejectsMalformedInput`，表驱动覆盖：unterminated header、
缺 `=`、unsupported scalar、unterminated string、unterminated array、table/value 冲突。
每例要求 `err != nil` 且 `doc == nil`，防止调用方误用部分解析结果。

**Verify**:

```bash
cd "$(git rev-parse --show-toplevel)"
export BASE="$(git rev-parse HEAD)"
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tool -count=1 \
  -run 'TestParseTOMLDocumentGolden|TestParseTOMLDocumentRejectsMalformedInput' -v
```

期望两个 PASS。若需要修改 parser 才能支持表中的文档，先核对该语法是否在
`serialize.go:510-533` 的明确支持清单；不在就删出测试，不在本计划扩 parser。

### Step 5 — 全套验证与范围核对

执行 `## Verification` 的全部命令，再跑：

```bash
cd "$(git rev-parse --show-toplevel)"
export BASE="$(git rev-parse HEAD)"
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
grep -c '^func TestEncodeTOONGolden' pkg/tool/serialize_test.go                         # 期望 1
grep -c '^func TestEncodeTOONFormsGolden' pkg/tool/serialize_test.go                   # 期望 1
grep -c '^func TestEncodeTOONQuotingGolden' pkg/tool/serialize_test.go                 # 期望 1
grep -c '^func TestJSONToTOONGolden' pkg/tool/serialize_test.go                       # 期望 1
grep -c '^func TestJSONToTOONFailsOpen' pkg/tool/serialize_test.go                    # 期望 1
grep -c '^func TestParseTOMLDocumentGolden' pkg/tool/serialize_test.go                # 期望 1
grep -c '^func TestParseTOMLDocumentRejectsMalformedInput' pkg/tool/serialize_test.go # 期望 1
git diff --exit-code "$BASE" -- pkg/tool/serialize.go pkg/mcp/toon_filter.go pkg/mcp/toon_filter_test.go
git status --porcelain -- pkg/
```

**Verify**: 七个计数均为 1；生产与 MCP 测试 diff 为空；`pkg/` 状态只新增
`pkg/tool/serialize_test.go`。若共享工作树有他人改动，只核对自己的文件，不回滚。

## Test plan

| 测试 | 文件 | 钉住什么 | 红→绿 |
|---|---|---|---|
| `TestEncodeTOONGolden` | `pkg/tool/serialize_test.go` | scalar、空值、嵌套 object、排序、uniform-array tabular、unicode、json.Number | 否：现有行为 characterization，首次即应 PASS |
| `TestEncodeTOONFormsGolden` | 同上 | primitive inline、keyed-tabular、单/异构 object list、嵌套 list item 的逐字形态 | 否：首次即应 PASS |
| `TestEncodeTOONQuotingGolden` | 同上 | 数字/布尔/null 样 string、结构字符、空白、转义、list 前缀与 row 上下文逗号 | 否：首次即应 PASS |
| `TestJSONToTOONGolden` | 同上 | 真实 JSON→TOON 的完整输出、大整数、行内 quoting、确实更短 | 否：首次即应 PASS |
| `TestJSONToTOONFailsOpen` | 同上 | 空/非法/scalar/trailing document、不更小或同长时 raw 逐字保留 | 否：首次即应 PASS |
| `TestParseTOMLDocumentGolden` | 同上 | 真实 TOML 子集的完整嵌套值、Go 类型与数组顺序 | 否：首次即应 PASS |
| `TestParseTOMLDocumentRejectsMalformedInput` | 同上 | malformed 输入有错误且不交出部分文档 | 否：首次即应 PASS |
| 既有七条 MCP TOON 测试 | `pkg/mcp/toon_filter_test.go` | MCP envelope、image、小结果、env、截断顺序不回归 | 既有护栏，必须继续 PASS |

## Done criteria

- [ ] 三个实际导出函数都有直接测试；没有虚构 TOML encoder，也没有测试未导出的 helper 代替公开入口。
- [ ] 大整数 `9007199254740993` 在直接编码与 JSON 转换两条路径都逐字保留。
- [ ] 标量、嵌套、primitive inline、uniform-array tabular、keyed-tabular、单/异构 list、嵌套 list item、空输入、非法 JSON、UseNumber、unicode、quoting 与不更小分支全部覆盖。
- [ ] TOML 成功黄金值覆盖文档化子集，错误表拒绝部分结果。
- [ ] 七个新测试与 `pkg/tool`、`pkg/mcp` 全套测试通过。
- [ ] `gofmt` 空、`go vet -tags fts5 ./...` 静默。
- [ ] 相对 `$BASE` 没有生产代码改动；`pkg/` 只新增 `pkg/tool/serialize_test.go`。
- [ ] 未新增依赖、golden 文件、平台分支、定时器或防御性生产兜底。
- [ ] 若非 reviewer 派发，`plans/README.md` 状态已更新；否则由 reviewer 维护。

## STOP conditions

1. drift 内容锚不符，或全仓测试引用不再是 0：先对账，不能照计划覆盖别人的测试。
2. 任一黄金值需要改变生产输出才能通过；本计划不是 serializer 行为修复。
3. 实际导出函数集合不再是这三个，或有人新增 TOML encoder：重新盘点后再评审，不能盲目录入。
4. 为构造用例需要第三方 TOON/TOML 库作为 oracle；那会引入新依赖并可能把别人的语义误当本仓契约。
5. `pkg/tool` 或 `pkg/mcp` 出现开工基线没有的新 FAIL。
6. 测试只能通过比较“输出包含若干子串”而说不清完整期望；这不符合黄金测试目标，STOP 修正测试数据。
7. 需要改 `serialize.go` 来支持超出其 doc-comment 的 TOML 语法。

## Maintenance

- TOON 形态选择、数字规范化或 quoting 规则改变时，必须有意更新黄金值并在 PR 解释
  模型可见差异；禁止用当前输出自动重写全部 golden。
- `JSONToTOON` 的 fail-open 是数据安全契约：新增提前返回路径时，必须返回原始 `raw`，
  并在此表中加一例。
- 新增导出序列化入口时先更新本计划的 API 盘点，再补对应直接测试；不要把测试移到
  `pkg/mcp` 让外层集成测试替代单元契约。
- reviewer 应特别核对大整数、逗号与 unicode 的期望字符串是否逐字完整，以及失败分支
  是否同时检查 `ok` 和原始输入，而不只检查 `ok=false`。

## Implementation Status

**VERDICT: APPROVE**（advisor 只派发与复核，2026-12-19）。**已 ff-only 合入 dev `e63af6fe`，worktree 与同名分支已删除，未 push**。

- **Worktree/分支**: `.worktrees/exec-533-toon-golden-tests`，分支 `exec-533-toon-golden-tests`，基线 `23e77e20`；已删除。
- **Commit**: `e63af6fe` test(tool): pin the TOON and TOML export entry points with golden tests（新文件 `pkg/tool/serialize_test.go`，+496）。
- **评审亲跑**: gofmt 空；七条新黄金测试全部 PASS（0.392s）；期望字符串为手工完整字面量，不使用被测函数生成；未改生产代码（`serialize.go`/`toon_filter.go` 零 diff）。
