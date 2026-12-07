# 455：原生文件 / 图片部件的占用估算（mid-turn 高估、pre-turn 低估）

Status: DONE
Priority: P2
Depends on: 与 452 串行（同在 `pkg/llm`）；执行序 450 → 451 → 452 → 454 → 455。

## Why

同一份附件，mid-turn 与 pre-turn 的估算差几个数量级，两边都会因此误判：

- `llm.FilePartTokens`（`pkg/llm/native_media.go`）按「解码字节 / 4」计
  （注释：「which is what the same bytes would cost as text」）。一个 4 MB 的 PDF 因此
  估成 ~100 万 token，而 provider 对原生 PDF 按**渲染页**计（Anthropic 量级 ~1.5–3k
  token/页）。mid-turn 检查点（`pkg/run/compaction.go` 的 `requestOccupancy`）会因此
  在任何带大 PDF 的会话上立刻触发自动压缩。
- 图片按固定 `ImageTokens = 2000` / 张计（`pkg/llm/tokenizers.go` 的
  `estimateImageTokens`）。
- pre-turn 侧（`pkg/assembly/service.go` 的 `autoCompactDecision` →
  `pkg/state/usage.go` 的 `estimateMessageWith` → `ParseMessage`）把存储的
  `file_reference` 部件变成一行 `[attachment] label (mime)` 文本
  （`pkg/state/message_parts.go`），几乎不计；mid-turn 侧
  （`pkg/run/transcript.go` 的 `rehydrateImageReferences` /
  `rehydrateNativeMediaReference`）从磁盘字节重建部件，按上面的规则计。

owner 2026-12-06 裁决：**文件部件按 PDF 页数 × 2000**（读不到页数时退回保守上界），
**图片维持 2000 / 张**；两条路径必须读同一个数。

冷读评审两条硬约束：

- **不能在 `pkg/llm` 里数页**：现代 PDF 把页字典放进 FlateDecode 的 `/ObjStm`，字节里
  扫 `/Type` + `/Page` 会静默得 0；`pkg/llm`（layer 0）也不能 import `pkg/pdf`（layer 2，
  且 `pkg/pdf` 已 import `llm`，会成环）。页数必须在**读字节的地方**（`pkg/run`，
  layer 3）用 `pkg/pdf` 算。
- **`llm.ContentPart` 会被 JSON 序列化**（`turn.TurnRequest.Parts []llm.ContentPart` 带
  json tag，而 `ContentPart` 自身没有 tag），新增字段必须 `json:"-"`，否则会从线上写进去。

## Approach

- 页数在 `pkg/run` 读附件字节时用 `pkg/pdf` 算，`pages * ImageTokens` 写进
  `llm.ContentPart` 新增的 `EstimatedTokens`（`json:"-"`，注释写清「只给本地估算器看，
  永不上线」）。
  **`pkg/pdf` 今天没有只数页的入口**：只有
  `RenderFile(path string, data []byte, start, maxPages int, opts Options) (RenderResult, error)`
  （`pkg/pdf/render.go`），页数是 `RenderResult.PageCount` 字段，而它内部本来就是
  `FPDF_GetPageCount`（`render.go:111`）之后才渲染页。所以本计划给 `pkg/pdf` 加一个
  **只解析不渲染**的 `PageCount(path string, data []byte) (int, error)`，复用同一条
  打开文档 + `FPDF_GetPageCount` 的路径；若本构建无法新增，退回
  `RenderFile(path, data, 1, 1, opts).PageCount` 并在执行记录里写明渲染一页的耗时。
- `pkg/llm` 的 `FilePartTokens` / `estimateImageTokens`：`part.EstimatedTokens > 0` 时
  直接用它；否则走现有规则（图片 2000；文件按字节保守估，**不再做字节扫描**）。
- 读不到页数（不是 PDF、加密、PDFium 打不开）：非 PDF → 固定 `ImageTokens`；
  打不开的 PDF → 保守上界 `min(bytes/1024, 1000) * ImageTokens`
  （宁可估高触发一次压缩，也不要 50 倍低估到 provider 溢出才 reactive）。
- 存储侧：`pkg/state/usage.go` 的 `contentBlocksJSON` 在写 `file_reference` 部件时
  **只在 `EstimatedTokens > 0` 时**写 `est_tokens`（引用部件可能已经没有字节，必须显式
  判 `FileBase64` / `EstimatedTokens`，不能一律写 2000）；
  `pkg/state/message_parts.go` 的 `ParseMessageParts` 读它填回 `EstimatedTokens`。
- 两条路径的一致性来自「同一个函数作用在同一份字节上」：mid-turn 从磁盘重建后重算，
  pre-turn 读存下来的 `est_tokens`。写一条 `pkg/run` 测试钉住两者相等。

## Scope

In scope（只允许改这些）：
- `pkg/run`（`Deps` 加 `PageCount` 注入钩子 + 读附件字节处用它；一个「存的估算 == 重建后
  重算」测试；**不 import `pkg/pdf`**）
- `pkg/process`（把 `pdf.PageCount` 注入 `run.Deps.PageCount`；组合根）
- `pkg/pdf`（**新增只解析不渲染的 `PageCount`**；不改渲染路径）
- `pkg/architecture/cache_test.go`（**只改一行**：`fanOutBudgets["process"].current` 20 → 21，
  加一段与 2026-10-15 `tool` 先例同形、带日期的注；owner 2026-12-06 裁决）
- `pkg/llm/native_media.go`、`pkg/llm/tokenizers.go`、`pkg/llm/llm.go`
  （`ContentPart` 加 `EstimatedTokens int \`json:"-"\``）+ `pkg/llm` 测试
- `pkg/state/usage.go`（`contentBlocksJSON` 写 `est_tokens`）、
  `pkg/state/message_parts.go`（`ParseMessageParts` 读它）+ `pkg/state` 测试

Out of scope（明确不动）：
- `pkg/assembly/**`、`pkg/tui/**`、`pkg/gateway/**`
- 阈值 / 校准 / 用量口径（452）、写入侧（450）、投影（451）、生命周期（454）
- `pkg/pdf` 的渲染路径与其余 API
- `pkg/architecture/**` 除上面那一行外的一切（`run` 的 fan-out 保持 14；`tool` 不做
  pdf API 的通道）

## Baseline 与 drift check

基线：dev `ae74023e`（冷读评审时 HEAD 已到 `4477e41a`；以执行时的 `git log --oneline -1`
为准）。执行前：

```bash
git log --oneline -1
git status --porcelain pkg/llm pkg/state pkg/run pkg/pdf
grep -n "func FilePartTokens" -A 6 pkg/llm/native_media.go
grep -n "func filePartKey" -A 10 pkg/llm/native_media.go
grep -n "func estimateImageTokens" -A 14 pkg/llm/tokenizers.go
grep -n "ImageTokens =" pkg/llm/tokenizers.go
grep -n "case PartTypeFileReference" -A 16 pkg/state/message_parts.go
grep -n "case llm.ContentTypeFileBase64" -A 14 pkg/state/usage.go
grep -n "^type ContentPart struct" -A 40 pkg/llm/llm.go
grep -n "func rehydrateImageReferences\|func rehydrateNativeMediaReference" pkg/run/transcript.go
grep -n "^func RenderFile\|PageCount\|FPDF_GetPageCount" pkg/pdf/render.go
```

STOP 条件：任一符号语义与上面描述不符；或 `pkg/pdf` 的 `PageCount` 加不出来且
`RenderFile(…, 1, 1, …)` 的耗时不可接受（报告，不要自己写 PDF 解析器）；或对真实 PDF
页数明显不准（±30% 以上）；或改了 `process` 上限之后 `pkg/architecture` 仍红
（`run` 的 fan-out 必须保持 14，`process` 只允许 20 → 21 这一行改动）。

## Steps

### Step 1 — `ContentPart.EstimatedTokens` 与估算器优先读它

- `pkg/llm/llm.go`：`ContentPart` 加
  `EstimatedTokens int \`json:"-"\``（注释：只给本地估算器看，永不序列化给 provider /
  永不出现在行 JSON 里）。
- `pkg/llm/tokenizers.go` 的 `estimateImageTokens`：`part.EstimatedTokens > 0` 时用它；
  否则走现有规则。
- `pkg/llm/native_media.go` 的 `FilePartTokens`：删掉「字节 / 4」，改成
  `part.EstimatedTokens > 0 ? part.EstimatedTokens : 保守上界`
  （`min(len(decoded)/1024, 1000) * ImageTokens`；非 PDF 且无估算 → `ImageTokens`）。
  `filePartKey` 的「解码字节数」继续给 `FilePartSummary` 用。

Check：`TestFilePartTokensUsesTheCarriedEstimate`（带 `EstimatedTokens` 的 part 原样返回；
没有估算的 4 MB PDF 走保守上界而不是 ~100 万）、`TestEstimatedTokensNeverSerializes`
（`json.Marshal(llm.ContentPart{EstimatedTokens: 6000})` 里没有这个键）。

### Step 2 — 读字节处算页数（2026-12-06 执行 STOP 后修订：经 `pkg/process` 注入 seam）

**原写法被实测拦下**：`pkg/run` 直接 import `pkg/pdf` 会让 `pkg/run` 的 fan-out 从 14 涨到
15，而 `pkg/architecture/cache_test.go` 的 `fanOutBudgets["run"] = {current: 14, target: 12}`
注释写明「never raise it」（探针实测 `TestFanOutOnlyShrinks` 报
`pkg/run fan-out grew to 15, ceiling is 14`）。owner 2026-12-06 裁决：**注入 seam，不抬
ratchet**。

- `pkg/pdf`：新增 `PageCount(path string, data []byte) (int, error)` —— 打开文档 +
  `FPDF_GetPageCount`，**不渲染任何页**（照 `RenderFile` 里 `render.go:111` 之前的那段
  打开与计数逻辑抽出来）。`RenderFile` 保持原样。
- `pkg/run`：**不 import `pkg/pdf`**。在 `run.Deps` 加一个注入钩子
  `PageCount func(path string, data []byte) (int, error)`（与 `MCPDiagnostics` 同形：
  「installed by the composition root」；nil 时调用方退回保守上界），在把附件变成
  `llm.ContentPart` 的地方（`rehydrateImageReferences` / `rehydrateNativeMediaReference`
  与附件进入请求的那条路径）调它，`EstimatedTokens = max(pages, 1) * llm.ImageTokens`；
  取不到（不是 PDF / 打不开 / 钩子为 nil）时按 Approach 的保守上界。
- `pkg/process`（组合根）：把 `pdf.PageCount` 注入 `run.Deps.PageCount`。
  **`pkg/process` 的 fan-out 也刚好到顶**（`fanOutBudgets["process"] = {current: 20,
  target: -1}`；探针实测加上 `pkg/pdf` 后 `TestFanOutOnlyShrinks` 报
  `pkg/process fan-out grew to 21, ceiling is 20`）。`cache_test.go` 自己的注释写着
  「注入替代方案没有具有预算余量的宿主包（run、process、tui、gateway 都在最大值）」。
  owner 2026-12-06 裁决：**`process` 上限 20 → 21**，带一段与 2026-10-15 `tool` 先例
  同形、带日期的注；`run` 的 14 不动，`tool` 不做 pdf API 的通道。

Check：`TestPdfPageCountDoesNotRender`（20 页 PDF → 20；打不开的字节 → error）、
`TestAttachmentEstimateUsesTheRealPageCount`（一份 20 页的真实 PDF → 40000；一份
加密/损坏的 PDF → 保守上界；钩子为 nil 时也走保守上界）。

### Step 3 — 估算值随引用一起存

- `pkg/state/usage.go` 的 `contentBlocksJSON`：`PartTypeFileReference` 分支**只在
  `part.EstimatedTokens > 0` 时**写 `"est_tokens"`（引用部件可能已经没有字节，不能一律
  写 2000）。
- `pkg/state/message_parts.go` 的 `ParseMessageParts`：`PartTypeFileReference` 分支读
  `est_tokens` 填进 `EstimatedTokens`（仍保留 `[attachment] …` 文本部件给模型看）。

Check：`TestFileReferenceRowCarriesItsEstimate`（写一行带 20 页 PDF 的引用 →
`ParseMessage` 出来的 part 带 `EstimatedTokens == 40000`；没有估算的引用不带这个字段）。

### Step 4 — 两条路径读同一个数

Check：`TestStoredEstimateMatchesTheRehydratedOne`（`pkg/run`：同一份 PDF，存行时的
`est_tokens` == 重建部件后 `llm.EstimateMessageWith` 算出的数）。

### Step 5 — 门禁

**构建前置（否则会把环境失败当成自己的改动坏了）**：`pkg/llm` / `pkg/state` /
`pkg/run` 的门禁需要 `third_party/pdfium` 与 `third_party/libtokenizers`
（新 worktree 里从主 checkout 复制，或跑 `scripts/fetch-*.sh`）以及 Makefile 里那段
`PKG_CONFIG_PATH` / `CGO_LDFLAGS`
（`export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"`）。
跑门禁前先 `df -h /System/Volumes/Data`（数据卷满会让链接失败、sqlite 连接卡死）；
空间不足时 `go clean -cache`（评审实测回收 ~6 GB）。

```bash
gofmt -l cmd pkg third_party plugins
CGO_ENABLED=1 go vet -tags fts5 ./pkg/llm/... ./pkg/state/... ./pkg/run/...
CGO_ENABLED=1 go test -tags fts5 ./pkg/llm/... ./pkg/state ./pkg/run ./pkg/assembly -count=1
CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1
```

## Verification

- 单测先红后绿（把 `FilePartTokens` 换回 `size / 4` 必须红）。
- **真实 PDF 抽查是门禁，不是可选项**：拿本机任意 3 份 PDF（含一份扫描件、一份
  线性化文件），`pkg/pdf` 页数与 `pdfinfo` / 预览一致；不一致就报告，不要靠调常数掩盖。
- 真机（可选）：带一份 20 页 PDF 开会话，`context_budget` 与 footer 不应因它立刻触发
  压缩。

## Done criteria

- 文件部件不再按字节估 token（单测）。
- 页数由 `pkg/pdf` 在读字节处经 `run.Deps.PageCount`（`pkg/process` 注入）给出；
  `pkg/llm` 不做字节扫描、不 import `pkg/pdf`；`pkg/run` 不 import `pkg/pdf`，
  `run` 的 fan-out 保持 14；`process` 的 fan-out 按裁决 20 → 21（`pkg/architecture` 绿）。
- 存储的引用带着估算，pre-turn 读它、mid-turn 重算后与它相等（单测）。
- 图片仍是 2000 / 张（单测）。
- `EstimatedTokens` 不出现在任何 JSON 里（单测）。
- 真实 PDF 抽查通过；门禁全绿；改动只在 In scope。

## STOP conditions

- `pkg/pdf` 没有可用的页数接口，或对真实 PDF 明显不准（±30% 以上）：报告并停下来。
- 需要改 `ContentPart` 的 JSON 序列化形状（`EstimatedTokens` 必须 `json:"-"`）。
- 与 452 在 `pkg/llm` 的改动冲突。

## Maintenance

- provider 换 PDF 计费方式（按页 → 按字节 / 按 token）时，改
  「页数 × ImageTokens」这一处即可，两条路径会一起跟着变（存的是同一个数）。
- 新增「本地估算器要读的元数据」时，沿用 `EstimatedTokens` 这条路：读字节处算、
  存进 parts、估算器优先读。

## Implementation Status

**APPROVE（2026-12-06，tech lead 复核），已合并进 dev**

- 执行者：`zhipuai/glm-5.4`（effort max，owner 指定；此前 minimax-m4 的两次派发分别
  STOP / 被 429 打断，均无改动）。worktree
  `/Users/doudou/workspace/unionj-cloud/forebrain-harness/.worktrees/455-native-media-estimate`
  （分支 `455-native-media-estimate`）。4 个提交 `41cc52aa`（`pkg/pdf.PageCount`）→
  `990a07df`（process 上限 20 → 21）→ `c7dc46e9`（run/process seam）→ `16f9edf4`
  （估算器 + 存行），rebase 到 dev `809617d0` 后按 owner 指令由我 `--ff-only` 合并；
  随后单独提交 `d1db6dfa`（`chore(architecture): regenerate the package graph for the
  page-count estimate`）。worktree 与分支已删，未 push。中途一次 DNS 故障
  （`open.bigmodel.cn` 解析失败）打断，`subagent_continue` 续跑完成；网络故障不是 STOP。
- **两次 STOP，两次 owner 裁决**：
  1. `pkg/run` 直接 import `pkg/pdf` 会把 fan-out 从 14 抬到 15（ratchet「never raise it」）
     → 改为 `run.Deps.PageCount` 注入钩子 + `pkg/process` 注入。
  2. `pkg/process` 也刚到顶（`process {current: 20, target: -1}`，探针报
     `grew to 21, ceiling is 20`；`cache_test.go` 自己的注释写着「run、process、tui、
     gateway 都在最大值」）→ **owner 裁决：`process` 上限 20 → 21**，带与 2026-10-15
     `tool` 先例同形、带日期的注（唯一一处 `pkg/architecture` 改动）；`run` 的 14 不动，
     `tool` 不做 pdf API 的通道。
- 落地内容（23 文件 +677 −49）：`pkg/pdf.PageCount(path, data)`（只打开 +
  `FPDF_GetPageCount`，`RenderFile` 零改动）；`run.Deps.PageCount`（对应 `MCPDiagnostics`）、
  `(r *Runner).pageCount()`、`transcriptSession.pageCount` 经 `history()` →
  `rehydrateImageReferences` → `rehydrateNativeMediaReference` 传递，`build()` 顶部给
  本轮 parts 盖戳（`withFilePartEstimates`），只在 PDF MIME 下解码部件自身字节；
  `pkg/process` 的 `Open` 字面量装 `pdf.PageCount`、`runner_pool` 从 `baseDeps` 复制；
  `ContentPart.EstimatedTokens int json:"-"`；`FilePartTokens` = 携带的估算，否则
  `size==0 → 0`、非 PDF → `ImageTokens`、PDF → `min(max(bytes/1024,1),1000)×ImageTokens`；
  `contentBlocksJSON` 只在 `> 0` 时写 `est_tokens`，`ParseMessageParts` 读回。
- **我亲自复跑**（worktree 内，rebase 前）：
  - 11 条新测试全 `ok`（pdf 0.708s / llm 0.874s / state 1.011s / run 0.555s / process 1.016s）
  - 突变复核：把 `FilePartTokens` 换回 `size / 4` → `TestFilePartTokensUsesTheCarriedEstimate`
    FAIL；恢复后干净
  - `gofmt -l cmd pkg third_party plugins` 空；`./pkg/architecture` `ok 1.983s`
    （`run 14` / `process 21` / `tool 9`）；`grep -rn "forebrain-harness/pkg/pdf" pkg/run/*.go | grep -v _test` 为空
  - 门禁：`./pkg/pdf` `ok 0.963s`、`./pkg/llm/...` 8 包全 ok（llm 185.429s）、
    `./pkg/state` `ok 7.845s`、`./pkg/run` `ok 52.174s`、`./pkg/assembly` `ok 3.827s`
  - rebase 到 `809617d0` 后、合并后在主 checkout：architecture `ok 2.126s`、11 条新测试全 ok、
    6 个目录 gofmt 净
  - 真实 PDF 抽查（执行者做，8 份含线性化 Xcode License.pdf 15/15、扫描件 2/2 与
    231/231、普通 234/234、426/426、244/244、2/2、4/4；与 `pdfinfo` 偏差 0%；
    `git diff 5b48d859 HEAD -- pkg/pdf/` 为空，抽查结果对最终提交仍有效）
  - **未由我复跑**：`./pkg/process` 全量（执行者跑过 `ok 235s`；我只跑了它的注入测试）。
- 偏差与判断（均判为可接受）：
  1. 保守上界多了一个下限：`min(max(bytes/1024, 1), 1000) × ImageTokens`（计划原文对
     <1 KiB 的 PDF 会算出 0，不是「上界」）；既有断言 `FilePartTokens(300 bytes) == 75`
     改为 `ImageTokens`。
  2. `estimateImageTokens` 对**任何**带估算的部件类型都读 `EstimatedTokens`（pre-turn 读到的
     存储形状是 `[attachment]` 文本行，必须如此）；pre-turn 因此比存储值多算该行自身约 10 token。
  3. pool 构造点从 `Open` 的 `baseDeps` 复制而不是自己 import `pdf`；`open.go:204/207/220`
     的裸 `run.Deps{}` 是手工装配环境的空回退，保持裸。
  4. `UserInputParts`（导出，gateway 调用方不在 scope）传 nil 计数器，其 parts 在请求组装时
     由 `transcriptSession.build` 盖戳；`compaction.go` 的 `transcriptSession` 不带
     `nativeMedia`、从不重建 PDF，没拿计数器。
  5. `pkg/architecture` 的测试文件配对规则：注入测试放进既有 `open_test.go`。
  6. `graph.json` 的重新生成不在 In scope，按先例作为 dev 上的独立提交落地。
- 成本备注（执行者量的）：历史每次请求重建部件，所以每个 PDF 附件每次请求要打开一次
  pdfium —— 简单 20 页文件 67 µs，真实 15–40 MB 文件约 1 s/个。如成为问题，
  (path, size, mtime) 缓存是后续工作，不在本计划内。
- 未做：可选的真机复核（带一份 20 页 PDF 开会话）。
