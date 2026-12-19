# Plan 538: YAML 直接依赖收敛到 `go.yaml.in/yaml/v3`，用差分测试守住配置语义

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
> **Drift check (run first)**: `git ls-files --error-unmatch go.mod go.sum
> pkg/config/marshal.go pkg/config/agent_llm.go pkg/config/lsp.go
> pkg/config/load.go pkg/config/file_keys.go pkg/config/secrets.go
> pkg/config/channel_migration.go pkg/lsp/catalog.go pkg/lsp/project.go
> pkg/mcp/project_config.go pkg/memory/skills.go pkg/migrate/assets.go
> pkg/process/config_db.go pkg/process/config_import.go pkg/skill/skill.go
> pkg/run/config.go pkg/gateway/api_extra.go`
> 成功后，对以上文件及本计划列出的测试文件跑
> `git diff --stat 1cec849d1a090429140ddbbfad421dbda2182030 -- <这些文件>` 与
> `git status --porcelain -- <这些文件>`。再确认内容锚
> （**行号漂移不算，内容不一致才算 STOP**）：
>
> ```bash
> grep -c 'go.yaml.in/yaml/v2 v2.4.4' go.mod                              # 期望 1
> grep -c 'gopkg.in/yaml.v3 v3.0.1' go.mod                                # 期望 1
> grep -c 'go.yaml.in/yaml/v3 v3.0.5 // indirect' go.mod                  # 期望 1
> grep -c 'go.yaml.in/yaml/v4 v4.0.0-rc.2 // indirect' go.mod             # 期望 1
> grep -c '"go.yaml.in/yaml/v2"' pkg/config/marshal.go                    # 期望 1
> grep -c 'yamlv3 "gopkg.in/yaml.v3"' pkg/config/marshal.go               # 期望 1
> grep -c 'out := make(yaml.MapSlice' pkg/config/marshal.go               # 期望 1
> grep -c 'func (s \*StringList) UnmarshalYAMLNode' pkg/config/marshal.go  # 期望 1
> grep -c 'yaml.UnmarshalStrict(data, &e)' pkg/lsp/catalog.go             # 期望 1
> grep -c 'yaml.UnmarshalStrict(data, &e)' pkg/lsp/catalog_test.go        # 期望 1
> grep -c 'var doc yamlv3.Node' pkg/config/file_keys.go                   # 期望 1
> grep -c 'err := yaml.Unmarshal(raw, &doc)' pkg/config/channel_migration.go  # 期望 1
> grep -c 'yaml.Unmarshal(\[\]byte(text), &document)' pkg/gateway/api_extra.go  # 期望 1
> grep -c 'func (p \*LLMProviderYAML) UnmarshalYAML(n \*yaml.Node) error' pkg/run/config.go  # 期望 1
> rg -n --glob '*.go' '"go.yaml.in/yaml/v2"' pkg cmd plugins | wc -l     # 期望 20
> rg -n --glob '*.go' '"gopkg.in/yaml.v3"' pkg cmd plugins | wc -l       # 期望 6
> (rg -n --glob '*.go' 'yaml:"[^"]*,inline(?:,|")' pkg cmd plugins || true) | wc -l  # 期望 0
> ```
>
> 两个 import 总数和 `inline` 的 0 都是迁移前提，不只是统计信息。出现新的直接
> import 文件、新的 `inline` 用法，或上游已经做过一部分迁移时，STOP 并重估步骤，
> 不要机械执行替换。

## Status

- **Priority**: P3（当前没有证据证明某一份线上配置已经被错误解析；风险在于同一套
  配置长期穿过不同 YAML 语义，下一次修改才可能把差异变成用户故障）
- **Effort**: L（26 个现存直接 import 文件；还要迁移 `MapSlice`、严格解码、自由格式
  标量和对应的兼容测试，不是一次全局 import 替换）
- **Risk**: MED（配置读写面宽，涉及启动文件、一次性导入、MCP/LSP 项目文件、skill
  frontmatter 与注释保留编辑；差分测试把主要风险变成可判失败的门）
- **Depends on**: none
- **Category**: tech-debt / dependencies & migration（审计 F27）
- **Planned at**: commit `1cec849d`（dev），2026-12-18。基线完整 SHA 为
  `1cec849d1a090429140ddbbfad421dbda2182030`。下文行号按本次读取位置记录；
  内容锚优先于行号。本计划阶段只读核对，未运行 build/test。

## Why this matters

`go.mod` 同时直接要求 v2 与旧路径 v3，构建图还含新路径 v3 和间接 v4-rc。尤其
`pkg/config` 一边用 v2 的 `MapSlice` 控制写出顺序，一边用 v3 的 `Node` 保留注释、处理
provider 配置；自由格式参数还会把 YAML 标量转成 JSON，v2/v3 对 YAML 1.1 布尔拼写的
非类型化答案不同，v3 的字符串键 mapping 又会让现有 secret 扫描漏掉整棵子树。收敛到一个
大版本可以消除“改了某个入口就改变另一入口语义”的维护成本，但迁移本身必须用可运行的
前后差分证明有效配置不改变，并修掉扫描对 map 类型的隐式假设。

## Current state

### 依赖与直接 import 全景

`go.mod:42,49,114-115` 原文为：

```go
	go.yaml.in/yaml/v2 v2.4.4
	gopkg.in/yaml.v3 v3.0.1
	// …
	go.yaml.in/yaml/v3 v3.0.5 // indirect
	go.yaml.in/yaml/v4 v4.0.0-rc.2 // indirect
```

只读执行 `GOFLAGS=-mod=readonly go mod graph` 可见 v4 由
`github.com/anthropics/anthropic-sdk-go@v1.80.0`、
`github.com/invopop/jsonschema@v0.14.0`、`github.com/pb33f/ordered-map/v2@v2.3.1`
等上游要求。**本计划不动这些上游，也不承诺移除间接 v4。**

以下清单来自对 `pkg cmd plugins` 的全部 Go 文件搜索；没有 `cmd` 或 `plugins` 命中。

| 包 | `go.yaml.in/yaml/v2`（20 个文件） | `gopkg.in/yaml.v3`（6 个文件） | 语义职责 |
|---|---|---|---|
| `pkg/config` | 生产：`channel_migration.go`、`file_keys.go`、`load.go`、`marshal.go`、`secrets.go`；测试：`agents_test.go`、`config_test.go`、`file_keys_test.go`、`load_test.go`、`lsp_test.go`、`marshal_test.go` | 生产：`file_keys.go`、`marshal.go`；测试：`llm_models_test.go` | 启动配置、一次性旧配置导入、自由格式 JSON 对象、secret 扫描、顺序与注释 |
| `pkg/process` | `config_db.go`、`config_import.go` | — | 初始启动文件、旧配置迁入数据库 |
| `pkg/lsp` | `catalog.go`、`project.go`、`catalog_test.go` | — | 内嵌 catalog 严格解析、项目 LSP 文件 |
| `pkg/mcp` | `project_config.go` | — | 项目 MCP 读写与排序 |
| `pkg/memory` | `skills.go` | — | 待提升 authored skill 的 frontmatter |
| `pkg/migrate` | `assets.go` | — | 迁移时读写项目 MCP 文件 |
| `pkg/skill` | `skill.go` | — | `SKILL.md` frontmatter 与 `allowed-tools` |
| `pkg/run` | — | `config.go` | `LLMProviderYAML` 的 `yaml.Node` 解码 |
| `pkg/gateway` | — | `api_extra.go` | 配置编辑器的 YAML 语法检查 |
| `pkg/safety` | — | `permission_rules_test.go` | red-team YAML fixtures |

按生产文件算是 v2 13 个、旧路径 v3 4 个；但**不能据此选 v2**。v2 没有 v3 的
`Node`/注释编辑模型，迁回 v2 会迫使本计划重写在用的文档编辑功能或再引入一个 YAML AST，
那不是收敛。

### 顺序、注释和严格解析不是可牺牲项

`pkg/config/marshal.go:10-11,23-39` 同时存在两个包和 v2 有序 map：

```go
	"go.yaml.in/yaml/v2"
	yamlv3 "gopkg.in/yaml.v3"
	// …
func (r Root) MarshalYAML() (any, error) {
	v := reflect.ValueOf(r)
	t := v.Type()
	out := make(yaml.MapSlice, 0, t.NumField())
	for i := 0; i < t.NumField(); i++ {
		// …
		out = append(out, yaml.MapItem{Key: name, Value: fv.Interface()})
	}
	return out, nil
}
```

`pkg/config/file_keys.go:133-182` 的 `SetGatewayToken` 明确要求“不重排其它内容、保留
注释”，其实现是 `yamlv3.Unmarshal` 到 `yamlv3.Node`，再 `NewEncoder`、
`SetIndent(2)` 写回。`pkg/gateway/api_extra.go:10296-10300` 也用 `yaml.Node` 做语法检查；
`pkg/run/config.go:62-112` 逐个读取 `Node.Content`，保留 `model` 的标量/列表两种形状。

`pkg/lsp/catalog.go:108-128` 目前依赖 v2 的严格入口：

```go
	var e CatalogEntry
	if err := yaml.UnmarshalStrict(data, &e); err != nil {
		catalogErr = fmt.Errorf("lsp catalog %s: %w", name, err)
		return
	}
```

`pkg/lsp/catalog_test.go:169-190` 又独立对每个内嵌 catalog 调一次
`yaml.UnmarshalStrict`。全仓 `KnownFields` 当前为 0，`UnmarshalStrict` 恰好就是上述 2
处；`yaml:",inline"` 当前为 0。仓库内没有 `<<:` 字面量，但用户手写 YAML 仍可使用 merge
key 和锚点，不能因为仓库 fixtures 没有就把它们排除出验证。

另一个必须单独处理的入口是 `LoadLegacyFileSections`（`pkg/config/file_keys.go:107-123`）：
它为了跳过类型错误的旧 section，会吞掉任何 `*yaml.TypeError`。v3 的重复 key 也报
`*yaml.TypeError`，所以“让 v3 自己报错”在这条 legacy 路径不够；迁移后必须先做结构化
重复 key 检查，再继续既有类型容错，否则重复键会被误吞。

### 自由格式值会穿过 YAML→JSON 边界

`pkg/config/agent_llm.go:166-186` 的 `LLMRequestParams.MarshalYAML` /
`UnmarshalYAML`，以及 `pkg/config/lsp.go:155-175` 的 `LSPJSONObject` 对应方法，会把 YAML
解到 `interface{}` 再转成 JSON。`agent_llm.go:225-247` 已有统一转换点
`toJSONCompatibleValue`，处理 `map[interface{}]interface{}`、`map[string]interface{}` 和
`[]interface{}`。这两个类型必须保留 v2 的标量结果，不能只替换 import。

`pkg/config/secrets.go:13-18` 也把文件解到 `interface{}` 后扫描。它的
`isAllowedConfigSecretValue`（:147-159）区分字符串和其它类型，因此标量解析变化可能改变
接受/拒绝结果，必须复用同一兼容逻辑。`pkg/lsp/project.go:65-73` 的 `map[string]any` 只读
顶层 key 来生成未知 key note，值类型不参与决策，不需要额外适配。

secret 扫描还有一个独立的根因必须随迁移修掉：v3 会把字符串键 mapping 解成
`map[string]interface{}`，而 `scanPlaintextConfigSecrets`（`secrets.go:52-79`）目前只有
`case map[interface{}]interface{}` 与 `case []interface{}`。因此嵌套在数组或 mapping 中的
字符串键 map 会原样穿过 switch，secret-like key 根本不会被访问，扫描静默返回成功。本包已有
`toJSONCompatibleValue`（`agent_llm.go:225-247`）同时认识两种 map；本计划让扫描复用它统一
遍历，而不是再写一套只对 v3 有效的 secret 规则。

### v2.4.4 → v3.0.5 的逐条对照

下表来自本机两份上游源码的实际读取，不是凭大版本印象推断。尤其 timestamp 在
v2.4.4 已经支持，不能照搬旧版 v2 的说明。

| 语义/API | v2.4.4 现状 | v3.0.5 目标 | 本计划处理 |
|---|---|---|---|
| 有序输出 | `yaml.MapSlice` / `MapItem` 保留 `Root` 字段声明顺序 | 没有 `MapSlice`；`Node.Encode` 可构造 mapping node | `Root.MarshalYAML` 改为返回 `yaml.Node`，按字段顺序追加 key/value node；`rendersEmpty` 仍使用目标包编码器 |
| 严格字段 | `UnmarshalStrict` 同时拒绝未知字段与重复 mapping key | `Decoder.KnownFields(true)` 管未知字段；重复 key 默认检查 | 新增 catalog 专用 decoder helper，不开启全仓严格模式；生产与测试共用同一严格语义 |
| 旧式自定义解码 | `UnmarshalYAML(func(interface{}) error)` | 仍由内部 `obsoleteUnmarshaler` 支持 | `AgentLLMProviderConfig`、`NetworkMITMConfig` 等旧式方法不重写；只有需要访问标量风格的两个 JSON 类型改成 `UnmarshalYAML(*yaml.Node)` |
| YAML 1.1 布尔 | 非类型化 `y/yes/on/n/no/off` 解为 bool | typed bool 仍接受这些拼写；非类型化值解为 string | 在一个 Node 标量兼容 helper 中只处理 plain、未显式 `!!str` 的旧拼写；quoted 字符串保持字符串。用于 LLM params、LSP object 和 secret 扫描 |
| `0o` 八进制 | `strconv.ParseInt(plain, 0, 64)` 已把 `0o777` 解为整数 511 | 同样解为整数 511 | **不需要兼容分支**。保留 `0o777`/`+0o777`/`-0o777` 差分，golden 分别为 `511`/`511`/`-511`；只有 quoted 或显式 `!!str` 保持字符串 |
| timestamp | 支持 | 支持 | 不加兼容分支；把 plain/quoted timestamp 放进差分测试 |
| merge key / anchor | 支持 | 支持 | 新增 `FileRoot` merge、显式覆盖、alias 标量测试；不改变 merge 优先级 |
| `inline` | 支持，但本仓使用数为 0 | 支持 | 本计划不新增；drift 后若出现先用例再迁移 |
| 重复 mapping key | 非严格 `Unmarshal` 可 last-wins；`UnmarshalStrict` 拒绝 | 默认返回 `*yaml.TypeError` | **有意收紧**：普通入口直接报错；legacy 入口先用 Node 结构检查，避免既有 `TypeError` 容错吞掉它。新增两条路径的拒绝测试。若产品要求保留 last-wins，STOP；不得写去重器冒充兼容 |
| 编码排版 | 默认 v2 排版 | v3 默认缩进为 4；`SetIndent` 可调整 | 兼容目标是解析语义、字段顺序和注释，不是全文件字节排版；现有 byte-sensitive 测试必须原样通过，`SetGatewayToken` 继续 `SetIndent(2)` |
| base-60 float | 不支持 | 不支持 | 无迁移工作；不要为它增加防御分支 |

### 既有测试是兜底，不是全部证明

- `pkg/config/marshal_test.go:10-45`：显式 `false` 与 `omitempty`。
- `pkg/config/file_keys_test.go:60-81`：空 `FileRoot` 仍写 `{}`，启动 key 不丢。
- `pkg/config/file_keys_test.go:133-170`：改 token 后注释仍在，其它启动值不变。
- `pkg/config/config_test.go:119-187`、`pkg/config/lsp_test.go:67-105`：自由格式参数/对象及
  错误形状。
- `pkg/config/agents_test.go:17-80`：YAML/JSON round-trip；`llm_models_test.go:611-634` 还钉住
  runtime-only 字段不得写入 YAML。
- `pkg/lsp/catalog_test.go:169-190`：每个内嵌 YAML 都经过严格解析。

本计划新增的差分必须先证明 v2 答案，再让 v3 对同一 golden 作答；只把测试 import 换成
v3 后跑绿不算前后对比。

## Approach

1. **目标定为 `go.yaml.in/yaml/v3 v3.0.5` 唯一直接 YAML 实现。** 所有第一方
   `go.yaml.in/yaml/v2` 与 `gopkg.in/yaml.v3` import 都迁到这里。选择它而不是 v2，是因为
   `Node`、注释编辑和 provider 解码已经在生产路径使用；选择新路径而不是继续
   `gopkg.in/yaml.v3`，是因为 `go.mod` 已有 v3.0.5，且它和现有旧路径 v3 API 对应。
2. **兼容边界是“文档和测试承诺的有效配置”。** 这些输入在 v2/v3 下的结构、标量和
   错误/接受决定必须一致。重复 mapping key 是唯一明示收紧：它不再有 last-wins 结果；
   不为它、不为类型错误的 `allowed-tools` 标量、不为不可能恢复的原始排版写定制解码器。
3. **只做一个标量兼容实现。** 在 `pkg/config/marshal.go` 内新增未导出 Node helper，递归
   处理 `Content` 与 `Alias`（用 visited 防止环），仅修改 plain YAML 1.1 布尔的解析准备，
   再交给 `Node.Decode`。`0o`/`+0o`/`-0o` 与 timestamp 直接交给 v3；quoted scalar、显式
   `!!str`、merge key 原样保留。`LLMRequestParams`、`LSPJSONObject` 与 secret 扫描复用它；
   不得在三个文件各写一份。
4. **secret 扫描在源头修 map 类型假设。** 在同一个 type switch 分支接收
   `map[interface{}]interface{}` 与 `map[string]interface{}`，先复用
   `toJSONCompatibleValue` 归一为字符串键 map，再执行现有的一套 keyPath/secret 判断；数组递归
   不变。不得只补一个顶层的 v3 特判，因为嵌套 mapping/slice 也必须到达。
5. **先差分，后删旧依赖。** 在旧依赖仍在时，用 v2 的 `interface{}` 解码结果生成规范化
   JSON 基线，与 v3+helper 的结果逐案比较；typed struct 用 `reflect.DeepEqual`。永久测试保存
   v2 golden，不依赖 v2 才能运行。最后再 `go mod tidy`。
6. **间接依赖有明确边界。** `go.yaml.in/yaml/v4`、上游自带的 `gopkg.in/yaml.v2`、以及
   `go mod tidy` 后仍可能留下的间接 `gopkg.in/yaml.v3` 都不属于本计划。不得为消除它们升级
   Anthropic SDK、jsonschema、ordered-map 或其它上游。
7. 不新增平台分支、不新增定时器、不新增包；测试放在对应生产文件的既有 `_test.go` 中。

## Files to change

| 文件 | 改动 |
|---|---|
| `go.mod`、`go.sum` | 将 `go.yaml.in/yaml/v3 v3.0.5` 提升为直接依赖；移除第一方不再需要的 v2 直接要求并 tidy |
| `pkg/config/marshal.go` | 合并为 v3 import；`Root.MarshalYAML` 改为有序 `yaml.Node`；新增唯一的 v2 标量兼容 helper；保留 `StringList` 两种既有入口 |
| `pkg/config/agent_llm.go`、`pkg/config/lsp.go` | 两个 JSON 自由格式类型改用 `UnmarshalYAML(*yaml.Node)` 并复用 helper；保留字符串 JSON 与对象校验 |
| `pkg/config/secrets.go` | 非类型化解码复用标量 helper；两种 map 先经 `toJSONCompatibleValue` 归一后共用扫描遍历，修掉嵌套子树漏扫 |
| `pkg/config/load.go`、`file_keys.go`、`channel_migration.go` | 迁移 v2/旧 v3 import；保留 `TypeError` 容错、注释编辑、encoder indent 与 `FileRoot` 行为 |
| `pkg/config/marshal_test.go`、`config_test.go`、`lsp_test.go`、`secrets_test.go` | 新增前后差分、标量、merge/anchor、重复 key、secret 接受/拒绝测试；最后移除 v2 测试 import |
| `pkg/config/agents_test.go`、`file_keys_test.go`、`load_test.go`、`llm_models_test.go` | 迁移测试 import，保留并运行既有 golden/round-trip |
| `pkg/lsp/catalog.go`、`project.go`、`catalog_test.go` | `KnownFields(true)` 严格解码；迁移项目解析与 catalog 测试，新增未知字段/重复 key 用例 |
| `pkg/process/config_db.go`、`config_import.go` | 迁移 import，验证初始文件与 legacy import |
| `pkg/mcp/project_config.go` | 迁移 import，保持排序、严格写入与未知字段现状 |
| `pkg/memory/skills.go`、`pkg/skill/skill.go`、`pkg/skill/skill_test.go` | 迁移 frontmatter 解析；验证字符串/列表 `allowed-tools` 与 authored skill |
| `pkg/migrate/assets.go` | 迁移项目 MCP 读写 |
| `pkg/run/config.go` | 旧路径 v3 改为新路径；`LLMProviderYAML` Node 逻辑不变 |
| `pkg/gateway/api_extra.go` | 旧路径 v3 改为新路径；语法检查与错误行号逻辑不变 |
| `pkg/safety/permission_rules_test.go` | 测试 fixture 解析改新路径 |

**不改**：`pkg/config/permission_profiles.go` 等仅使用旧式 callback、且不直接 import YAML 的
文件；`pkg/architecture/testdata/graph.json`（第一方包间 import 不变）；`plans/README.md`
（除非 executor 按顶部约定更新本行状态）；任何上游模块、前端文件、配置文件样例中的秘密值。

## Verification

`pkg/architecture` 已知预存 4 个 FAIL，判据是**无新增 FAIL**，不是要求它全绿。Step 1
在改动前把失败名单写到固定的 `/tmp/forebrain-538-before/architecture.fail`；迁移后的统一
门禁如下，整个块从仓库根执行，不继承任何先前 shell 变量或 cwd：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
rm -rf /tmp/forebrain-538-after
mkdir -p /tmp/forebrain-538-after
gofmt -l cmd pkg third_party plugins        # 必须空
CGO_ENABLED=1 go vet -tags fts5 ./...       # 必须静默
FOREBRAIN_HOME="$(mktemp -d /tmp/forebrain-538-after/home.XXXXXX)" CGO_ENABLED=1 go test -tags fts5 \
  ./pkg/config ./pkg/process ./pkg/migrate ./pkg/memory ./pkg/lsp ./pkg/mcp \
  ./pkg/skill ./pkg/run ./pkg/gateway ./pkg/safety -count=1
FOREBRAIN_HOME="$(mktemp -d /tmp/forebrain-538-after/home.XXXXXX)" CGO_ENABLED=1 go test -tags fts5 \
  ./pkg/architecture -count=1 2>&1 | grep -E '^\s*--- FAIL' | sort \
  > /tmp/forebrain-538-after/architecture.fail
diff /tmp/forebrain-538-before/architecture.fail /tmp/forebrain-538-after/architecture.fail  # 必须无输出

go mod tidy -diff                           # 必须无输出
rg -n --glob '*.go' '(go\.yaml\.in/yaml/v2|gopkg\.in/yaml\.v3)' pkg cmd plugins  # 必须空
grep -c 'go.yaml.in/yaml/v3 v3.0.5$' go.mod # 期望 1：直接依赖；indirect 行不会匹配
grep -c 'gopkg.in/yaml.v3 v3.0.1$' go.mod   # 期望 0：若仍需它只能以 indirect 存在
```

第一方包间 import 不变，所以 `scripts/package-graph.sh` 不需要重跑。若实际改动导致
`git diff -- pkg/architecture/testdata/graph.json` 非空，STOP 并说明原因，不要顺手提交它。

## Steps

### Step 1 — 固定 v2 基线与架构失败名单

先运行 architecture baseline 和现存配置测试。这个块自包含：先设置 PDFium，再使用固定
before scratch 保存失败名单；不要把它放到设置环境变量之前：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
rm -rf /tmp/forebrain-538-before
mkdir -p /tmp/forebrain-538-before
FOREBRAIN_HOME="$(mktemp -d /tmp/forebrain-538-before/home.XXXXXX)" CGO_ENABLED=1 go test -tags fts5 \
  ./pkg/architecture -count=1 2>&1 | grep -E '^\s*--- FAIL' | sort \
  > /tmp/forebrain-538-before/architecture.fail
FOREBRAIN_HOME="$(mktemp -d /tmp/forebrain-538-before/home.XXXXXX)" CGO_ENABLED=1 go test -tags fts5 \
  ./pkg/config ./pkg/lsp -count=1
```

期望 baseline 文件包含已知的 4 个 FAIL，config/lsp 现存测试通过；若名单不同，先确认是否
是基线漂移，不要覆盖 after 判据。

在既有测试文件中加入基线用例，仍暂用 v2：

- `pkg/config/config_test.go` / `lsp_test.go`：自由格式对象包含 `yes/no/on/off/y/n`、quoted
  `"yes"`、`0777`、`0o777`、`+0o777`、`-0o777`、plain/quoted timestamp、嵌套 sequence/map；
  将 `toJSONCompatibleValue` 后的 JSON 固定为 golden。三个 plain `0o` case 的期望值依次是
  `511`、`511`、`-511`；quoted `"0o777"` 与显式 `!!str 0o777` 的期望值是字符串 `"0o777"`。
- `pkg/config/marshal_test.go`：`FileRoot` 的 merge、显式 key 覆盖 merge、alias 标量；记录
  `Root` 字段顺序与 `omitempty` 结果。
- `pkg/config/secrets_test.go`：plain `on` 与 quoted `"on"` 在 secret-like key 下的当前
  接受/拒绝结果；再为两种 map 各加一组嵌套 mapping→slice→mapping 用例：非法标量 secret
  （例如 `api_key: 123`）必须拒绝，合法 `${ENV_NAME}` 必须接受。测试值只用明显假值，不写
  真实秘密。
- `pkg/lsp/catalog_test.go`：未知字段和重复 key 当前都被 `UnmarshalStrict` 拒绝。
- `pkg/skill/skill_test.go` 已有适用用例则补充字符串与列表 `allowed-tools`，不要为类型错误
  的布尔标量建立兼容承诺。

**Verify**：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 \
  ./pkg/config ./pkg/lsp ./pkg/skill -count=1 -run 'YAML|Yaml|Catalog|AllowedTools|Secret' -v
```

期望现存与新增 v2 基线全部通过；失败先修正计划证据，不进入迁移。

### Step 2 — 加一个可运行的 v2↔v3 差分，再实现唯一标量 helper

在 `pkg/config/marshal_test.go` 暂时保留 v2 import，同时加入目标 v3。构造一个共用 case 表，
每案用 v2 解码到 `interface{}` 并经 `toJSONCompatibleValue` + `json.Marshal` 得基线，再用
v3 Node + 新 helper 得候选；两者逐案比较。typed `FileRoot` case 另用 `reflect.DeepEqual`。
case 必须覆盖 Step 1 的标量、merge/anchor 和重复 key：重复 key 只断言“v2 非严格可接受、
v3 明确拒绝”，不得要求相等。

在 `pkg/config/marshal.go` 实现未导出 helper：

- 输入/输出围绕 `yaml.Node`，最终仍由 `Node.Decode` 完成解码，不实现第二套 YAML parser。
- 递归 `Content` 与 `Alias`，visited 防止 alias 环；不新增 goroutine、timer 或全局缓存。
- plain 旧布尔按 v2 的精确拼写表归一成 bool：true 为 `y`、`Y`、`yes`、`Yes`、`YES`、
  `on`、`On`、`ON`；false 为 `n`、`N`、`no`、`No`、`NO`、`off`、`Off`、`OFF`。
  quoted 或显式 `!!str` 不动；`true/false` 的大小写形式两边本来就一致，不进兼容表。
- `0o`/`+0o`/`-0o` 不写任何兼容分支；由 v3 解为整数，与 v2 golden 比较。quoted 或显式
  `!!str` 仍保持字符串。
- 对 `LLMRequestParams` 与 `LSPJSONObject` 改为 v3 的 `UnmarshalYAML(*yaml.Node)`，复用
  helper 后沿用原有 `llmParamsYAMLValueToJSONBytes` / `lspObjectYAMLValueToJSONBytes`。
- `secrets.go` 先解 Node，再复用 helper 得到扫描值；把 `case map[interface{}]interface{}` 扩成
  同时接收 `map[string]interface{}` 的分支，并先调用 `toJSONCompatibleValue` 归一为
  `map[string]interface{}` 再共用现有遍历。`lsp/project.go` 只读 key，维持普通
  `yaml.Unmarshal`。

目标分支形状如下（`x` 在多类型分支中是 `interface{}`，不能直接 range）：

```go
case map[interface{}]interface{}, map[string]interface{}:
	entries := toJSONCompatibleValue(x).(map[string]interface{})
	for key, rawValue := range entries {
		nextPath := appendKeyPath(keyPath, key)
		// 后续 isSecretLikeConfigKey、递归和错误文本沿用现有实现。
	}
```

**Verify**：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/config -count=1 \
  -run 'YAML|Yaml|Secret' -v
```

期望 v2↔v3 差分除“重复 key 的明示收紧”外全部相等，永久 golden 全绿；三个 plain `0o`
case 都得到整数，quoted/显式 `!!str` 得到字符串。两种 map 的嵌套 secret 正反用例都必须通过：
非法标量被拒绝、合法 `${ENV_NAME}` 被接受。若出现新的差异，STOP 并把它加入对照表，不得
删除 case。

### Step 3 — 用有序 `yaml.Node` 替换 `MapSlice`，迁移 `pkg/config`

把 `Root.MarshalYAML` 改为 mapping node：每个保留字段依次创建一个 string key node 和一个
由 `Node.Encode(fv.Interface())` 得到的 value node。保持 `yamlFieldName`、`rendersEmpty`、
显式 false、空 section 省略的既有判据。`StringList.UnmarshalYAML` 旧式 callback 保留；
`UnmarshalYAMLNode` 只改 import 别名，不改标量/列表语义。

迁移本表列出的所有 `pkg/config` 生产与测试 import。`file_keys.go` 合并两个 YAML import，
保留 `SetGatewayToken` 的 Node 编辑和 `SetIndent(2)`。`LoadLegacyFileSections` 在读取旧文件时
先解成 Node 并沿 mapping content 检查重复 key：发现重复立即返回错误；没有重复才按原路径
解码并继续识别、容忍 section 类型错误。检查必须基于 Node 结构，不能匹配错误字符串，也不能
把其它 `*yaml.TypeError` 一并改成拒绝。

**Verify**：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
gofmt -l pkg/config                         # 必须空
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/config -count=1
```

期望全部通过，尤其 `TestMarshalYAMLPreservesFalseBooleanConfiguration`、
`TestFileRootIsTheWholeFile`、`TestSetGatewayTokenWritesIntoAnyFileShape` 和自由格式差分。
`LoadLegacyFileSections` 的新测试还必须同时证明：重复 key 被拒绝，普通 section 类型错误仍被
既有容错跳过。

### Step 4 — 用 `KnownFields(true)` 保留 LSP catalog 严格性

在 `pkg/lsp/catalog.go` 增加一个只服务 catalog 的解码函数：`bytes.NewReader(data)`、
`yaml.NewDecoder`、`KnownFields(true)`、`Decode(&e)`。保持现有单文档行为；不要给其它配置
入口开启严格字段。`catalog_test.go` 用同一 helper 检查每个内嵌文件，并保留一个独立的
未知字段/重复 key 负例，证明 helper 的开关确实生效。`project.go` 仅迁移 import，不把未知
顶层 key 从 note 改成错误。

**Verify**：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/lsp -count=1 \
  -run 'Catalog|Project' -v
```

期望内嵌 catalog 全过；未知字段和重复 key 都失败；项目文件的未知顶层 key 仍按原 note 返回。

### Step 5 — 迁移其余直接与间接消费包

逐文件将旧 import 改为 `go.yaml.in/yaml/v3`，不做行为改写：

- `pkg/process/config_db.go`、`config_import.go`；
- `pkg/mcp/project_config.go`、`pkg/migrate/assets.go`；
- `pkg/memory/skills.go`、`pkg/skill/skill.go`；
- `pkg/run/config.go`、`pkg/gateway/api_extra.go`；
- `pkg/safety/permission_rules_test.go` 及尚未迁移的直接测试 import。

`skill.Parse` 的 repair fallback、`allowed-tools` 字符串/列表规则、MCP 排序、gateway 的
`yamlParseSyntax` 错误文本提取和 `run` 的 `model` 双形状都保持原样。

**Verify**：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 \
  ./pkg/process ./pkg/mcp ./pkg/migrate ./pkg/memory ./pkg/skill ./pkg/run ./pkg/gateway ./pkg/safety -count=1
```

期望全部通过。若只在某个包出现 v3 语义差异，返回 Step 2 的对照表定位，不在该包偷偷加
第二个兼容实现。

### Step 6 — 删除临时双库测试依赖并 tidy

把 Step 2 的临时差分改成永久 golden：保留 case、v2 期望值和 v3 实际断言，删除测试中的 v2
import。此时再运行 `go mod tidy`，使 `go.yaml.in/yaml/v3 v3.0.5` 成为直接依赖并移除不再
需要的直接 v2 要求。允许 tidy 为上游保留间接 `gopkg.in/yaml.v3`；不要求 v4 消失。

**Verify**：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
go mod tidy -diff
rg -n --glob '*.go' '(go\.yaml\.in/yaml/v2|gopkg\.in/yaml\.v3)' pkg cmd plugins  # 必须空
grep -c 'go.yaml.in/yaml/v3 v3.0.5$' go.mod                                      # 期望 1
grep -c 'gopkg.in/yaml.v3 v3.0.1$' go.mod                                        # 期望 0
```

### Step 7 — 跑统一门禁并复核前后语义

执行 `## Verification` 的全部命令。另以 `-v` 重跑永久 golden、merge/anchor、严格解析与
secret 用例，测试日志中必须能看到这些 case 名称，防止过滤表达式让关键测试零运行。

**Verify**：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
mkdir -p /tmp/forebrain-538-after
FOREBRAIN_HOME="$(mktemp -d /tmp/forebrain-538-after/home.XXXXXX)" CGO_ENABLED=1 go test -tags fts5 \
  ./pkg/config ./pkg/lsp -count=1 -run 'YAML|Yaml|Catalog|Secret' -v \
  | tee /tmp/forebrain-538-after/focused.log
rg -n '^(=== RUN|--- PASS)' /tmp/forebrain-538-after/focused.log
```

期望目标 case 全部有 `=== RUN` 与对应 `--- PASS`；统一门禁符合 `## Verification`。

## Test plan

| 测试位置 | 覆盖 | 通过判据 |
|---|---|---|
| `pkg/config/marshal_test.go` | `Root` 字段顺序、显式 false、空 section、`FileRoot` merge/alias/覆盖、v2 golden→v3 | 结构与标量一致；注释保留测试不退化；重复 key 只有明确拒绝这一预期差异 |
| `pkg/config/config_test.go`、`lsp_test.go` | 自由格式 JSON 的 YAML 1.1 布尔、quoted bool、`0o777`/`+0o777`/`-0o777`、`0777`、timestamp、嵌套 map/list | v2 基线与 v3+helper 规范化 JSON 逐字节相同；plain `0o` 为 `511/511/-511`，quoted/显式 `!!str` 为字符串；字符串 JSON 与错误形状沿用原规则 |
| `pkg/config/secrets_test.go` | plain/quoted 旧布尔；两种 map 的 mapping→slice→mapping 嵌套 secret；非法标量与合法 `${ENV_NAME}` | 两种 map 都拒绝非法标量、接受合法 env 引用；接受/拒绝决定与 v2 一致；日志和测试数据不含真实秘密 |
| `pkg/lsp/catalog_test.go` | 全部内嵌 catalog、未知字段、重复 key | 内嵌文件全过；两类坏文件均报错；项目 LSP 未知 key 仍是 note |
| `pkg/config/agents_test.go`、`file_keys_test.go`、`load_test.go`、`llm_models_test.go` | 既有 round-trip、空文件、runtime-only 字段、旧配置容错 | 原测试不削断言地通过 |
| `pkg/skill/skill_test.go`、`pkg/mcp/project_config_test.go`、`pkg/migrate/*_test.go` | frontmatter、项目文件与迁移写回 | 合法字符串/列表/结构不变；repair 与排序不变 |
| 受影响包全套 | `pkg/config process migrate memory lsp mcp skill run gateway safety` | `## Verification` 命令全绿 |
| `pkg/architecture` | 包形状/既有规则 | 与改动前失败名单 diff 为空；已知 4 个 FAIL 之外不得新增 |

## Done criteria

- [ ] 第一方 Go 文件中不再存在 `go.yaml.in/yaml/v2` 或 `gopkg.in/yaml.v3` import，drift 中的
  20/6 两个计数都降为 0。
- [ ] `go.mod` 只有一个不带 `// indirect` 的 `go.yaml.in/yaml/v3 v3.0.5`；没有直接
  `go.yaml.in/yaml/v2` 或 `gopkg.in/yaml.v3`。间接 v4/其它上游 YAML 不被当作失败。
- [ ] 所有有效配置的永久 golden 与迁移前 v2 结果一致；YAML 1.1 布尔、quoted scalar、
  `0o`（plain 为 `511/511/-511`，quoted/显式 `!!str` 为字符串）、timestamp、merge/anchor
  均有实际运行的 case。
- [ ] secret 扫描对两种 map 的嵌套 mapping/slice 都实际拒绝非法标量、接受合法
  `${ENV_NAME}`；不存在被 switch 静默跳过的 `map[string]interface{}` 子树。
- [ ] 重复 mapping key 的收紧有独立测试与计划记录；没有定制去重器，没有通过删除差分 case
  来制造绿色。
- [ ] `Root` 顺序、显式 false、`FileRoot {}`、注释保留、catalog 未知字段拒绝均通过原测试。
- [ ] `gofmt` 为空、`go vet` 静默、受影响包测试全过、architecture 无新增 FAIL、
  `go mod tidy -diff` 为空。
- [ ] 未新增平台分支、timer、包或前端改动；未修改上游依赖来消除间接 v4。
- [ ] `git status` 只含本计划 `Files to change` 中的文件；`plans/README.md` 只按顶部约定更新。

## STOP conditions

出现以下任一情况，停止并报告，不要即兴扩大方案：

- 任一 drift 内容锚不符；发现清单之外的新 YAML import、`inline` 用法或已完成的局部迁移。
- 某个文档/测试承诺的有效配置在 v2 与 v3+helper 下结果不同，或差异需要第二份标量兼容实现。
- `Root` 顺序、注释、显式 false、旧配置 `TypeError` 容错、catalog 严格字段检查无法保留，
  或任一 map 类型的嵌套 secret 用例仍会漏扫。
- 产品契约要求重复 mapping key 继续 last-wins，或要求所有 YAML 输出字节完全不变。
- 为复用 helper 需要新增包、形成 import cycle、修改上游模块或处理间接 v4。
- 必须修改 `Files to change` 之外的文件才能通过；同一验证在合理修正后仍失败两次。

## Maintenance

- 新 Go 代码一律 import `go.yaml.in/yaml/v3`；review 时同时检查“包路径”和“是否把非类型化
  YAML 标量交给 JSON/字符串判断”，不要只看编译是否通过。
- 新增自由格式 YAML 字段时，应复用现有 JSON 转换路径并添加对应 scalar/merge 用例；新增 typed
  struct 字段则优先使用普通 v3 解码，不要把兼容 helper 扩散成全仓默认。
- secret 扫描的任何重构都必须同时跑 `map[string]interface{}`、`map[interface{}]interface{}`
  和数组嵌套用例；`0o` 则按普通整数处理，只有 quoted/显式 `!!str` 才是字符串。
- `Root.MarshalYAML` 的 Node 顺序就是配置文件顺序；新增字段要继续依赖声明顺序和
  `rendersEmpty`，不要改成普通 map。
- 间接 v4 的收敛只能随上游升级另行立项；review 不应要求本计划顺手清除它。

## Implementation Status

**VERDICT: APPROVE**（advisor 只派发与复核，2026-12-19）。**已 rebase 后 ff-only 合入 dev `a62e59cd`，worktree 与同名分支已删除，未 push**。

- **Worktree/分支**: `.worktrees/exec-538-one-yaml-major`，分支 `exec-538-one-yaml-major`；已删除。
- **Commit**: `a62e59cd` refactor(yaml): one YAML major for every first-party reader（29 文件，+653/−97）。
- **评审亲跑**: gofmt 空、vet 静默；10 包测试：config/lsp/process/mcp/migrate/memory/skill/run/safety ok，gateway 仅 3 条基线既有 `TestParseSlashCommand*` 失败；`go mod tidy -diff` 空；`rg '(go.yaml.in/yaml/v2|gopkg.in/yaml.v3)' pkg cmd plugins` 无输出；go.mod 仅 `go.yaml.in/yaml/v3 v3.0.5` 直接依赖。迁移含 v2 标量兼容、Root 有序 Node、KnownFields 严格 catalog、嵌套 secret map 扫描修复；计划 534 拆分后旧 `pkg/gateway/api_extra.go` 的 yaml 语法检查在 `api_extra_settings.go` 迁移并验证。架构 FAIL 名单无新增（仅环境性缺 dist）。
