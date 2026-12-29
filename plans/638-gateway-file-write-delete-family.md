# Plan 638: 网关同族写删接口修复（workspace 写 1 MiB 线缆上限与 memories delete 尾随 JSON，F15/F16 同族既有缺陷）

- **Generated and delivered by**: qkey/deepseek-flash@max
- **Review rounds**: 1
- **Last review conclusion**: APPROVE (第 1 轮冷读直接 APPROVE → CR638-01..05 修订 → focused 闭环评审 APPROVE，全部 CLOSED)

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving on. If
> anything in the "STOP conditions" section occurs, stop and report — do not
> improvise. 不改 `plans/README.md`，不改本计划文件（状态由 reviewer 维护）。本计划是**既有缺陷补立**：610 计划在 Maintenance notes 里上报的「同模式未覆盖的同族站点」（F15/F16 同族）由本计划收口，改的是**同一族三个 handler 的请求体读取**——两个 1 MiB 内容上限写接口（workspace 文件写、技能文件写）与一个批量删除接口（memories 批删）。
>
> **Drift check (run first)**:
> `git status --porcelain -- pkg/gateway/files_write.go pkg/gateway/files_write_test.go pkg/gateway/memories_api.go pkg/gateway/memories_api_test.go pkg/gateway/skills_download.go pkg/gateway/skills_download_test.go`
> 在从 `7d193fea` 切出的干净 worktree 里应为**空输出**。对照 `Current state` 逐段核对三处：`handleWorkspaceFileWrite` 的 body 声明与解码段、`handleMemoriesFilesDelete` 的 body 声明与解码段、`handleSkillFileWriteWith` 的 body 声明与解码段；以及 610 已定的契约摘录（`handleMemoriesFileWrite` 的解码与尾随检查、`handleMemoriesSettings` 的尾随检查）。允许行号移动，也允许**前置计划**（610、620 已合入基线树）在 `memories_api.go` 其它段带来的变化。本计划要改的这三段摘录与 `Current state` 内容不符（内容漂移，不是行号移动）→ `STOP 1`。

## Status

- **Priority**: P1
- **Effort**: M
- **Risk**: LOW（只改三个 handler 的请求体预算/错误分类与尾随检查；不动限值常量、不动路由、不动落盘格式、不动状态库与 SQL）
- **Depends on**: `plans/610-memories-reset-and-file-write-api.md`、`plans/620-memories-settings-atomic-contract.md`（两者改过 `pkg/gateway/memories_api.go` 与其测试；本计划沿用 610 定稿的线缆预算公式、`request body too large` / `trailing JSON content` 文案与状态码）
- **Category**: bug
- **Planned at**: commit `7d193fea`（dev，2026-12-28；基线树为 Wave 6 公共基线 `/private/tmp/memory-plans-gen/base/post-633`，已含 605–633 全部最终块）

## Owner decisions

本批定死的契约选择（逐字执行，不给执行器留二选一）：

1. **F15 同族（`PUT /api/workspace/file`）线缆预算沿用 610 的公式**：`limit := int64(6*workspaceFileMaxBytes + (1 << 16))`（= 6,356,992 字节 = 6×1 MiB + 64 KiB），改用 `http.MaxBytesReader(w, r.Body, limit)`。理由与 610 逐字同构：JSON 编码器对非 ASCII 内容转义成 `\uXXXX`（3 字节 rune → 6 线缆字节），对 ASCII 也转义时 1 字节 → 6 线缆字节，6:1 是最坏比例；**内容上限 `workspaceFileMaxBytes`（1 MiB）本身一个字都不改**，仍在解码后按 `len(body.Content)` 判定。
2. **F15 的同族错误分类逐字定稿**：超线缆预算 → `413` + body 逐字 `request body too large`（`errors.As(err, &tooLarge)` 判定 `*http.MaxBytesError`，两次 `Decode` 都要判）；其它解码错误仍 `400` + `err.Error()`（**既有文案不动**）；解码后内容超限仍 `413` + 既有逐字 `content exceeds the 1 MiB write limit`（不变）。首解码阶段与尾随阶段超预算都回同一个 `413 request body too large`。
3. **F16 同族（`PUT /api/workspace/file`）尾随检查逐字定稿**：首解码之后再 `decoder.Decode(&trailing)`，`err != io.EOF` → `400` + body 逐字 `trailing JSON content`（与 610 在 `handleMemoriesFileWrite`、以及本文件相邻接口保持同一句）；尾随空白不算第二个文档（`Decode` 返回 `io.EOF`，正常放行）。
4. **F16 同族（`POST /api/memories/files/delete`）线缆预算定死为 `1 << 16`（65,536 线缆字节）**，用 `http.MaxBytesReader(w, r.Body, 1<<16)` 表达，**不放大**。理由：该 body 只装路径（`Paths []string`），数量上限由 `memory.MemoryDeleteMaxPath = 100` 钉住（同 handler 下方 `at most 100 paths per delete` 拒绝），6:1 最坏转义下 64 KiB 线缆 ≈ **每条路径 109 个被转义的 rune**，远超记忆根里任何真实文件名（单个路径分量 ≤ 255 字节，批删来自 UI 选中行，实测 100 条普通路径约 6 KB 线缆）；`1<<16` 也是这个 handler 从来的读取预算，**保留它等于不改变任何今天能成功的请求**，只把「静默截断 → `unexpected EOF` 的 400」改成「明确的 `413 request body too large`」。
5. **`POST /api/memories/files/delete` 的错误分类与尾随检查逐字定稿**：超预算（两次 `Decode` 任一阶段）→ `413` + `request body too large`；尾随 JSON → `400` + `trailing JSON content`；其它解码错误仍 `400` + `err.Error()`；`paths` 为空 → 既有 `400 paths required`；超过 100 条 → 既有 `400 at most 100 paths per delete`；逐条删除结果的 `deleted`/`results` 响应形状一个字不动。
6. **不改** `workspaceFileMaxBytes`（`1 << 20`）、`workshopFileMaxBytes`（`1 << 20`）、`memory.MemoryFileMaxBytes`（`2 << 20`）、`memory.MemoryDeleteMaxPath`（100）、任何路由与任何成功响应形状；**不改** 610 已落地的 `handleMemoriesFileWrite` / `handleMemoriesSettings`（它们是本计划的契约参照，不是修改对象）。
7. **F15/F16 同族第三站点收入本计划（主控裁决：既有缺陷必须立项、同族穷举，不留作后续）**：`pkg/gateway/skills_download.go` 的 `handleSkillFileWriteWith`（`PUT /api/skills/{name}/file`，技能工作台写文件）与 workspace 写是同一个缺陷的两半——`limit := int64(6*workshopFileMaxBytes + (1 << 16))`、`http.MaxBytesReader(w, r.Body, limit)`、两段 `Decode` 都判 `*http.MaxBytesError` → `413 request body too large`、尾随 → `400 trailing JSON content`、解码后 `len(body.Content) > workshopFileMaxBytes` → 既有 `413 content exceeds the 1 MiB write limit` 逐字不变。该 handler 其余步骤（`skills_download.go` 的 `workshopSkillDir` 解析、built-in 只读 403、`tool.ValidateArchiveRelPath`、`tool.ResolveWithinRoots`、符号链接/非常规文件拒绝、`svc.Refresh()`、成功响应 `{"ok":true,"path":…}`）一个字不动。
8. **同族穷举的边界（写进 Maintenance notes，附实测计数）**：本计划收口的是「**1 MiB 级内容上限这一族**」（1 MiB 内容上限被加到线缆字节上）——在本计划之后这一族清零（三处：`files_write.go` / `skills_download.go` / 610 已修的 `memories_api.go` 写文件）。**不声称**整个 `pkg/gateway` 的请求体读取就此干净：`grep -c 'json.NewDecoder(io.LimitReader(r.Body' pkg/gateway/*.go`（非测试）实测 **23** 处、裸 `json.NewDecoder(r.Body)` 实测 **34** 处，减去本计划收口的 3 处与 610 已收口的 1 处，仍有约 20 处在读请求体时不拒绝尾随文档（F16 同族）。其中三处另有可复现的同类缺陷（**不改代码、不扩 scope**，主控未裁定，列在这里供后续计划立项）：
   - (a) `pkg/gateway/memories_api.go:179-191` 的 `handleMemoriesReset`：`io.ReadAll(io.LimitReader(r.Body, 64<<10))` 再单次 `Decode`（`decoder.DisallowUnknownFields()`）——超限被静默截断成 `400 unexpected EOF`，尾随 JSON 被静默丢弃。就在本计划的 In scope 文件里（与批删 `:530` 同型），记 F16 同族。
   - (b) `pkg/gateway/btw_api.go:24-29,84-99`：`sideQuestionMaxBytes = 16 << 10` 对 `sideQuestionBodyLimit = 64 << 10`（只 4×），而 Go 客户端会把 11,000 字节的 `<` 文本编码成 `\u003c`×6 ≈ 66,000 线缆字节 > 65,536 → 被 `request body is not a JSON object: http: request body too large` 拒掉（内容本身只有 11,000 ≤ 16,384，合法）。
   - (c) `pkg/gateway/processes_api.go:26-31,165-182`：`processStopReasonLimit = 4 << 10` 对 `processStopBodyLimit = 8 << 10`（只 2×），1,365 个「中」经 `json.dumps` 转义成 8,190 + 框架 = 8,204 线缆字节 > 8,192 → 被拒（解码内容 4,095 ≤ 4,096，合法）。
   以上三处与其余配置型 handler **不在本计划的固定 In scope 里**（主控只裁定第三条 1 MiB 内容上限站点），列在 Maintenance notes 供后续计划统一收口；`STOP 3` 覆盖「有人要求本计划顺手改它们」的情形。

## Why this matters

- **`PUT /api/workspace/file`（F15 同族）**：1 MiB 的内容上限今天被错加在**编码后的 JSON 线缆字节**上，线缆预算只有 `workspaceFileMaxBytes + (1<<16)` = **1,114,112 字节**。按转义比例算出的实测阈值：CJK 被转成 `\uXXXX`（3 字节 rune → 6 字节，即 2:1）时，解码内容只要超过 **557,056 字节（≈544 KB）** 线缆就撞破预算；6:1 最坏转义（Go `json.Marshal` 把 `<`、`>`、`&` 写成 `\u003c` 这类）下阈值降到 **185,685 字节（≈181 KB）**。于是**任何会转义 `\uXXXX` 或会做 HTML 转义的 API 客户端**（Python 的 `json.dumps` 默认 `ensure_ascii=True`、带 HTML 转义的 Go 调用方）写的 181–544 KB 合法内容今天都被 `400 unexpected EOF` 拒掉，而按真实内容长度它完全合法；反过来，浏览器工作台的 `JSON.stringify` 发裸 UTF-8（`frontend/src/lib/api.ts` 的 `workspaceWrite`，基线 `:4347-4352`），350 KB 中文只有 ≈700 KB 线缆 < 1,114,112，今天是**通过**的——也就是说这条接口今天把「最坏转义长度」当成了拒绝依据，替合法内容答 400。同一处还只解一个 JSON 文档：`{"path":"notes/a.md","content":"first"}{"path":"notes/a.md","content":"second"}` 会 `200`，只落盘 `first`，后面的内容被静默丢弃——调用方以为整份内容都在。
- **`PUT /api/skills/{name}/file`（F15 同族第三站点）**：技能工作台的写接口是同一个缺陷的复刻品——技能文件内容上限也是 1 MiB、线缆预算同样是 `workshopFileMaxBytes + (1<<16)` = 1,114,112 字节，所以同一条阈值成立（CJK 2:1 下解码内容 > ≈544 KB 即被拒）。用中文写一份技能笔记/配置（例如 `evals/evals.json` 里带中文用例名）在内容 900 KB 时就被 `400 unexpected EOF` 拒掉，草稿里什么都没落；尾随文档同样被静默丢弃（`{"content":"first"} {}` 会 `200` 并写进草稿）。技能文件是模型/用户协作编辑的产物，被这样拒掉时界面上只看到「JSON 坏了」，没人能猜到是转义把线缆撑爆了。
- **`POST /api/memories/files/delete`（F16 同族）**：同一个「只解一个文档」的缺口让 `{"paths":["notes/x.md"]} {}` 之类请求 `200` 且真的删了文件，尾随内容无人过问；而 64 KiB 预算被 `io.LimitReader` 静默截断，超过预算的批次得到的是 `400 unexpected EOF`（被当成「JSON 写坏了」），不是「这一批太大了」。修好之后：三条接口与 610 定稿的兄弟接口（`PUT /api/memories/file`）在请求体契约上完全一致——一条文档、超预算说太大、尾随说尾随。

## Root cause and evidence

全部在基线树（`/private/tmp/memory-plans-gen/base/post-633`，= `7d193fea` + 605–633 最终块）实跑复现，探针测试原文见本节。

### F15 同族：`handleWorkspaceFileWrite` 把 1 MiB 内容上限加在 JSON 线缆字节上

因果链（每环都在基线树核实）：

1. `pkg/gateway/files_write.go:23` 定义内容上限 `const workspaceFileMaxBytes = 1 << 20`（1,048,576 字节，`read` 端点与 `write` 端点共用）。
2. `pkg/gateway/files_write.go:209` 的 `handleWorkspaceFileWrite` 用 `json.NewDecoder(io.LimitReader(r.Body, workspaceFileMaxBytes+(1<<16))).Decode(&body)`：`io.LimitReader` 限的是**编码后的线缆字节**（预算 1,114,112 字节）。
3. JSON 字符串转义最坏比例 6:1：`\u4e2d` 用 6 个 ASCII 字节表达 3 个 UTF-8 字节。30 万个「中」= 900,000 字节 UTF-8（**小于** 1 MiB 内容上限，`pkg/gateway/files_write.go:221` 的 `len(body.Content) > workspaceFileMaxBytes` 会放行），但线缆是 1,800,035 字节 > 1,114,112 → `LimitReader` 在线缆中途截断 → `Decode` 读到半个 JSON → `unexpected EOF` → `pkg/gateway/files_write.go:210` 回 `400`，与真实原因（内容其实合法）无关。
4. 同一处只 `Decode` 一次，没有第二次 `Decode` 的 `io.EOF` 尾随检查（610 已在 `pkg/gateway/memories_api.go:491-501` 的 `handleMemoriesFileWrite` 与 `pkg/gateway/memories_api.go:50-55` 的 `handleMemoriesSettings` 定死这道检查）→ 尾随文档被静默丢弃。

基线树实跑（探针 `pkg/gateway/zz_probe638_test.go`，`-run TestProbe638`，结果原文）：

```
PROBE 638 workspace wire-bytes=1800035 decoded-bytes=900000 limit=1114112
PROBE 638 workspace-chinese: status=400 body="unexpected EOF"
PROBE 638 workspace-trailing: status=200 body="{\"ok\":true,\"path\":\"notes/trail.md\"}" landed="first"
PROBE 638 workspace-ascii-900k: status=200 exists=true
PROBE 638 workspace-over-content: status=413 body="content exceeds the 1 MiB write limit"
```

（探针同时确认两条**不该被误伤**的边界：900 KB 纯 ASCII 今天就是 `200` 并真的落盘；解码后内容超 1 MiB 今天就是 `413 content exceeds the 1 MiB write limit`。修后这两条必须逐字不变——Step 1 的测试把它们钉成断言。）

### F16 同族：`handleMemoriesFilesDelete` 单次 `Decode`，尾随 JSON 静默丢弃、超预算被截断成「坏 JSON」

因果链：

1. `pkg/gateway/memories_api.go:530`（`handleMemoriesFilesDelete`，handler 起于 `:518`）用 `json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&body)`：单次解码，无尾随检查。
2. 尾随文档因此被静默丢弃：文件照删、回 `200`，调用方无从知道后半段没被读。
3. `io.LimitReader` 的 64 KiB 预算被超过时是**静默截断**，`Decode` 得到半个 JSON → `unexpected EOF` → `:531` 回 `400`（把「太大了」说成「JSON 坏了」），与 610 在 `:480-501` 定死的「超预算 → `413 request body too large`」不一致。

基线树实跑（同一探针，结果原文）：

```
PROBE 638 delete-trailing "{\"paths\":[\"notes/trail.md\"]}{\"paths\":[]}": status=200 body="{\"deleted\":1,\"ok\":true,\"results\":[{\"path\":\"notes/trail.md\",\"ok\":true}]}" stillExists=false
PROBE 638 delete-trailing "{\"paths\":[\"notes/trail.md\"]} {}": status=200 body="{\"deleted\":1,\"ok\":true,\"results\":...}" stillExists=false
PROBE 638 delete-trailing "{\"paths\":[\"notes/trail.md\"]} tail": status=200 body="{\"deleted\":1,\"ok\":true,\"results\":...}" stillExists=false
PROBE 638 delete wire-bytes=72851 paths=60
PROBE 638 delete-oversized: status=400 body="unexpected EOF"
PROBE 638 delete-oversized deleted=0
PROBE 638 delete "{\"paths\":[]}": status=400 body="paths required"
PROBE 638 delete "not json": status=400 body="invalid character 'o' in literal null (expecting 'u')"
PROBE 638 delete "{}": status=400 body="paths required"
PROBE 638 delete 101 paths: status=400 body="at most 100 paths per delete"
```

（探针同时确认四条**不该被误伤**的边界：空 `paths` 与缺字段都是既有 `400 paths required`；坏 JSON 仍是既有 `400` + 原文；101 条仍是既有 `400 at most 100 paths per delete`。修后逐字不变。）

### F15/F16 同族第三站点：`handleSkillFileWriteWith` 的 1 MiB 上限同样加在线缆字节上、且无尾随检查

因果链（每环都在基线树核实）：

1. `pkg/gateway/skills_download.go:590` 定义技能文件的内容上限 `const workshopFileMaxBytes = 1 << 20`（读端点 `:797` 与写端点共用）。
2. `:819` 的 `func (s *Server) handleSkillFileWriteWith(launch safety.ProjectContext, w http.ResponseWriter, r *http.Request)`（由 `:816` 的 `handleSkillFileWrite` 用 `agentSkillScope()` 调用）在 `:837` 同样是 `json.NewDecoder(io.LimitReader(r.Body, workshopFileMaxBytes+(1<<16))).Decode(&body)`：预算 1,114,112 线缆字节，限的是**编码后**字节。
3. 6:1 转义下同一算术成立：30 万个「中」= 900,000 字节 UTF-8（**小于** 1 MiB，`:841` 的 `len(body.Content) > workshopFileMaxBytes` 会放行），线缆 1,800,014 字节 > 1,114,112 → 截断 → `unexpected EOF` → `:838` 回 `400`，技能草稿里什么都没落。
4. 同一处只 `Decode` 一次，无 `io.EOF` 尾随检查 → 尾随文档被静默丢弃，文件照写、回 `200`。

基线树实跑（探针 `pkg/gateway/zz_probe638s_test.go`，`-run TestProbe638SkillWrite`，结果原文）：

```
PROBE 638 skill wire=1800014 decoded=900000 limit=1114112
PROBE 638 skill-chinese: status=400 body="unexpected EOF"
PROBE 638 skill-chinese landed=false bytes=0
PROBE 638 skill-trailing "{\"content\":\"first\"}{\"content\":\"second\"}": status=200 body="{\"ok\":true,\"path\":\"trail.md\"}"
PROBE 638 skill-trailing "{\"content\":\"first\"} {}": status=200 body="{\"ok\":true,\"path\":\"trail.md\"}"
PROBE 638 skill-trailing "{\"content\":\"first\"} tail": status=200 body="{\"ok\":true,\"path\":\"trail.md\"}"
PROBE 638 skill-ws: status=200 body="{\"ok\":true,\"path\":\"trail.md\"}"
PROBE 638 skill-over: status=413 body="content exceeds the 1 MiB write limit"
```

（探针同时确认两条**不该被误伤**的边界：解码后内容超 1 MiB 今天就是 `413 content exceeds the 1 MiB write limit`；带尾随换行的正常 body 今天就是 `200` 且真的写进草稿。修后逐字不变——Step 1 的测试把它们钉成断言。）

### 同族三站点清单（本计划收口全部三处）

| 站点 | handler | 缺陷 | 归本计划 |
|---|---|---|---|
| `pkg/gateway/files_write.go:209` | `handleWorkspaceFileWrite` | 1 MiB 内容上限加在线缆字节上 + 无尾随检查 | Step 2（第 4 块） |
| `pkg/gateway/memories_api.go:530` | `handleMemoriesFilesDelete` | 64 KiB 预算静默截断成「坏 JSON」 + 无尾随检查 | Step 3（第 5 块） |
| `pkg/gateway/skills_download.go:837` | `handleSkillFileWriteWith` | 1 MiB 内容上限加在线缆字节上 + 无尾随检查 | Step 4（第 6 块） |

（`pkg/gateway/memories_api.go:480-501` 的 `handleMemoriesFileWrite` 是 610 已收口的第四处，本计划只把它当契约参照。）

### 竞争解释与排除

- 「只是前端没发对 body」：排除。探针直接对三个 handler 发线缆字节，不经任何前端；三处缺陷都在 handler 的解码段，与调用方无关。
- 「`MaxBytesReader` 已在上游生效，所以只是错误文案问题」：排除。`api_routes.go` 上只给这三个路由做注册，无 body 限制中间件——`grep -n 'files/delete\|workspace.Put("/file"\|skills.Put("/:name/file"' pkg/gateway/api_routes.go` 在基线恰好命中 **3 行**（`:63` 批删、`:121` 技能文件写、`:152` workspace 写），三行都是纯注册；上游没有任何 `MaxBytesReader`，截断完全由 handler 里的 `io.LimitReader` 造成。
- 「放大 delete 的预算才算修好」：排除。批删 body 只装 ≤100 条路径，真实批次线缆约 6 KB；`1<<16` 是既有预算，缺陷是**截断的报错形态**而不是预算太小（见 Owner decisions 4 的算术）。
- 「技能文件写不是同族，它读的是技能目录不是记忆/工作区」：排除。同为「1 MiB 文本内容 + JSON `content` 字段 + `io.LimitReader` 加在编码后字节上」的写接口，探针在基线上给出与 workspace 写逐字相同的症状（`400 unexpected EOF` / 尾随 `200`），修法与契约也同一份（Owner decisions 7）。

## Current state

`pkg/gateway/files_write.go` 是工作台文件树（`/api/workspace/*`）的 handler 层，`pkg/gateway/files_write_test.go` 是它的端到端单测（httptest + 真 sqlite 状态库 + 真磁盘根）；`pkg/gateway/memories_api.go` 是 `/api/memories/*` 的 handler 层，`pkg/gateway/memories_api_test.go` 是它的端到端单测；`pkg/gateway/skills_download.go` 是技能（下载/删除/离线安装/工作台文件读写）的 handler 层，`pkg/gateway/skills_download_test.go` 是它的单测。以下摘录全部来自基线树。

- `pkg/gateway/files_write.go` 的 import 块（`:3-19`）逐字（**本计划不需要改 import**：`errors`、`io`、`net/http`、`encoding/json` 都已导入）：

```go
import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/skill"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)
```

- 内容上限常量（`pkg/gateway/files_write.go:20-23`）：

```go
// workspaceFileMaxBytes is the largest text file the workbench's editor reads
// or writes. The editor is for text; anything larger is not something to open
// in a browser textarea, so the read refuses it rather than truncating.
const workspaceFileMaxBytes = 1 << 20
```

- `func (s *Server) handleWorkspaceFileWrite(w http.ResponseWriter, r *http.Request)`（`:196`）的 body 声明与解码段（`:204-224`，本计划改的就是 `:209-212` 这三行；`:221-224` 的内容上限判定保持原样）：

```go
	var body struct {
		Path    string `json:"path"`
		Content string `json:"content"`
		Create  bool   `json:"create"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, workspaceFileMaxBytes+(1<<16))).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if trimmed := strings.TrimSpace(body.Path); trimmed != "" {
		rel = trimmed
	}
	if rel == "" {
		http.Error(w, "path required", http.StatusBadRequest)
		return
	}
	create = create || body.Create
	if len(body.Content) > workspaceFileMaxBytes {
		http.Error(w, "content exceeds the 1 MiB write limit", http.StatusRequestEntityTooLarge)
		return
	}
```

- 610 已定稿的同族契约（`pkg/gateway/memories_api.go:470-505` 的 `handleMemoriesFileWrite`，本计划**照此形状**修 workspace 写，**不改**这一段）：

```go
	var body struct {
		Content string `json:"content"`
	}
	// The wire body is the JSON encoding of the content: an encoder that
	// escapes non-ASCII text spells a 3-byte rune as 6 ASCII bytes ("\u4e2d"),
	// and one that escapes ASCII too spends the same 6 bytes on a single byte,
	// so 6 wire bytes per content byte is the worst case. The wire budget is
	// the content ceiling at that ratio; the content ceiling itself is still
	// checked below, on the decoded length, with the answer it has always
	// given.
	limit := int64(6*memory.MemoryFileMaxBytes + (1 << 16))
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	var tooLarge *http.MaxBytesError
	if err := decoder.Decode(&body); err != nil {
		if errors.As(err, &tooLarge) {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	// One JSON document and nothing after it, the rule the settings endpoint
	// keeps: trailing content is refused instead of silently dropped.
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		if errors.As(err, &tooLarge) {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "trailing JSON content", http.StatusBadRequest)
		return
	}
	if len(body.Content) > memory.MemoryFileMaxBytes {
		http.Error(w, "content exceeds the 2 MiB write limit", http.StatusRequestEntityTooLarge)
		return
	}
```

- `func (s *Server) handleMemoriesFilesDelete(w http.ResponseWriter, r *http.Request)`（`pkg/gateway/memories_api.go:518`）的 body 声明、解码段与两条既有 400（`:527-541`，本计划改的就是 `:530-533`；`:534-541` 的 `paths required` 与 `at most 100 paths per delete` 保持原样）：

```go
	var body struct {
		Paths []string `json:"paths"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if len(body.Paths) == 0 {
		http.Error(w, "paths required", http.StatusBadRequest)
		return
	}
	if len(body.Paths) > memory.MemoryDeleteMaxPath {
		http.Error(w, "at most 100 paths per delete", http.StatusBadRequest)
		return
	}
```

- 相关常量（`pkg/memory/files.go:39-51`，本计划不改）：

```go
const (
	// MemoryFileMaxBytes is one memory file's read and write ceiling.
	MemoryFileMaxBytes = 2 << 20
	// MemoryListMaxPage caps the listing's page size.
	MemoryListMaxPage = 50
	// MemoryListDefaultPage is the listing's page size when the caller names
	// none: a table of files reads 20 at a time.
	MemoryListDefaultPage = 20
	// MemoryFilePreviewRunes is how much of a memory file's first line a
	// table cell shows; anything longer is cut with an ellipsis.
	MemoryFilePreviewRunes = 160
	// MemoryDeleteMaxPath caps one batch delete.
	MemoryDeleteMaxPath = 100
)
```

- `pkg/gateway/files_write_test.go` 的 import 块（`:3-20`）逐字（**新测试不需要新增 import**）：

```go
import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/state/dbx"
	"github.com/forebrain-harness/forebrain-harness/pkg/testkit"
	"github.com/stretchr/testify/require"
)
```

- 现有测试 helper（`pkg/gateway/files_write_test.go`，新测试直接用）：
  - `func workspaceWriteServer(t *testing.T) (s *Server, projectRoot string)`（`:184`）：真 home（`t.TempDir()`）、真 sqlite（`state.OpenStateForTest`）、一个根为 `t.TempDir()` 的项目、会话 `S1` 绑到该项目，且预置 `notes/seed.md`。返回的 `root` 就是文件视图根，`notes/` 已存在。
  - `func writeReq(t *testing.T, method, url string, body any) *http.Request`（`:208`）：`json.Marshal(body)` 后塞进 `httptest.NewRequest`——**会转义非 ASCII**，所以凡是「线缆里必须逐字是 `\uXXXX`」的用例，本计划一律直接 `strings.NewReader` 手写线缆。已有用例的写法参照 `TestWorkspaceFileReadWriteCreateRenameDelete`（`:224`）。
  - `workspaceFileMaxBytes` 在同包内可直接引用（`require.Less(t, 3*runes, workspaceFileMaxBytes)`）。

- `pkg/gateway/memories_api_test.go` 的 import 块（`:3-20`）逐字（**新测试不需要新增 import**）：`context`、`encoding/json`、`net/http`、`net/http/httptest`、`os`、`path/filepath`、`strings`、`testing`、`time`、`appcfg`、`memory`、`process`、`run`、`state`、`testkit`、`require`。
- 现有测试 helper（`pkg/gateway/memories_api_test.go`）：
  - `func memoriesFilesServer(t *testing.T) (*Server, memory.Root, memory.Root, string)`（`:371`）：真 home/真 sqlite，返回 `(server, globalRoot, projectRoot, projectID)`，两个记忆根都已 `MkdirAll`。
  - `func writeMemoryFile(t *testing.T, root memory.Root, rel string, content string, modTime time.Time) string`（`:400`）：在记忆根下真的写出文件（自动建父目录），返回绝对路径。
  - `func memoriesFilesDelete(t *testing.T, s *Server, path, body string) *httptest.ResponseRecorder`（`:433`）：POST 一个**逐字** body（`strings.NewReader`，不转义），直接调 `s.handleMemoriesFilesDelete`。
  - 参照写法：`TestMemoriesFilesDeleteRefusesCoreAndEscapes`（`:578`）用局部 `post(body string)` 闭包；`TestMemoriesFileWriteRefusesTrailingJSON`（`:928`）是本计划在 delete 侧要对齐的兄弟用例（`require.Equal(t, "trailing JSON content", strings.TrimSpace(rr.Body.String()), body)`）。

- `pkg/gateway/skills_download.go` 的 import 块（`:3-20`）逐字（**本计划不需要改 import**：`errors`（`:554-558` 的 `errors.Is`）与 `io`（`:275` `io.Copy`、`:541` `io.ReadAll`）都已导入并在别处使用）：

```go
import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/skill"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)
```

- 内容上限常量（`pkg/gateway/skills_download.go:589-591`）：

```go
// workshopFileMaxBytes is one skill file's read and write ceiling.
const workshopFileMaxBytes = 1 << 20
const workshopFilesMaxEntries = 2000
```

- `func (s *Server) handleSkillFileWrite(w http.ResponseWriter, r *http.Request)`（`:815`）与 `func (s *Server) handleSkillFileWriteWith(launch safety.ProjectContext, w http.ResponseWriter, r *http.Request)`（`:819`）的 body 声明与解码段（`:834-844`，本计划改的就是 `:837-840` 这三行；`:841-844` 的内容上限判定保持原样）：

```go
	var body struct {
		Content string `json:"content"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, workshopFileMaxBytes+(1<<16))).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if len(body.Content) > workshopFileMaxBytes {
		http.Error(w, "content exceeds the 1 MiB write limit", http.StatusRequestEntityTooLarge)
		return
	}
```

- 同一 handler 的其它步骤（`skills_download.go:824-833` 的技能解析与 built-in 403、`:845-878` 的路径校验/落盘/刷新/成功响应）**一个字不动**，摘录只用来确认改动边界：

```go
	name := strings.TrimSpace(ParamsFromContext(r.Context()).ByName("name"))
	dir, svc, ok := s.workshopSkillDir(launch, name, true)
	if !ok {
		http.Error(w, "skill not found", http.StatusNotFound)
		return
	}
	if s.skillDirIsBuiltin(dir) {
		http.Error(w, "built-in skills are read-only; copy the skill to a layer you own and edit it there", http.StatusForbidden)
		return
	}
```

```go
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "path": rel})
}
```

- `pkg/gateway/skills_download_test.go` 的 import 块（`:3-21`）逐字（**新测试不需要新增 import**：`net/http`、`net/http/httptest`、`os`、`path/filepath`、`strings`、`testing`、`require` 都已导入）：

```go
import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/skill"
	state "github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/testkit"
	"github.com/stretchr/testify/require"
)
```

- 现有测试 helper（`pkg/gateway/skills_download_test.go`，新测试直接用）：
  - `func workshopServer(t *testing.T) (*Server, string, string)`（`:330`）：返回 `(server, agentSkill 目录, builtin 目录)`。`agentSkill` 是 `<workspace>/skills/workshop-skill`（可写的 agent 层技能，里面预置 `SKILL.md` 与 `evals/evals.json`），`builtin` 是 `<home>/skills/.system/builtin-skill`（只读）。
  - `func writeGatewaySkill(t *testing.T, root string, name string) string`（`:25`）：在 `root` 下建一个带合法 `SKILL.md` 的技能目录。
  - `func withNamedParam(r *http.Request, name, value string) *http.Request`（`pkg/gateway/agents_api_test.go:357`）：给 `httptest.NewRequest` 塞路由参数——写接口从 `ParamsFromContext(r.Context()).ByName("name")` 取技能名，所以新测试必须用 `withNamedParam(req, "name", "workshop-skill")`。
  - **草稿路径**（现有用例 `TestWorkshopSkillFilesListReadAndWrite`（`:345`）已钉死）：一个版本化技能的 workshop 写落到 `<技能目录的父目录>/.drafts/<name>`，即 `filepath.Join(filepath.Dir(agentSkill), ".drafts", "workshop-skill")`；正式目录不动。新测试的落盘断言就落在草稿目录里。
  - 参照写法：`TestWorkshopSkillFileGuards`（`:393`）展示了本文件里 PUT 一个 `strings.NewReader` body 的既有写法（`s.handleSkillFileWrite(rr, withNamedParam(...))`）。
- 项目约定：`gofmt` 干净是硬要求；Conventional Commits + `git commit -s`（DCO）+ footer `Executed-by: qkey/deepseek-flash@max`；Gateway 错误文本一律英文短句、无中点 `·`、不暴露内部字段/JSON 片段；注释沿用文件风格（英文）；路径比较一律 `filepath.ToSlash`/`filepath.FromSlash`，保证 Windows/macOS/Linux 语义一致。

## Commands you will need

设 `WT` 为派发方给你的 worktree 根（如 `.worktrees/plan-638`），`MAIN_CHECKOUT` 为主检出路径（派发方告知；命令里不要写死绝对家目录）。

```bash
# worktree 准备（只在缺件时做一次）：Go 侧 go:embed 要 pkg/gateway/dist，third_party 取回件是软链
cd "$WT"
cp -R "$MAIN_CHECKOUT/pkg/gateway/dist/." pkg/gateway/dist/    # 覆盖 .gitkeep，补齐真实构建产物（缺它 ./pkg/architecture 的 TestWebBuildLoadsNoExternalAsset 会红）
for n in libtokenizers pdfium; do [ -e "third_party/$n" ] || ln -sfn "$MAIN_CHECKOUT/third_party/$n" "third_party/$n"; done
```

```bash
# Go 测试的公共环境前缀。TREE / PKG_CONFIG_PATH / go_env 都是 shell 状态：
# 每开一个新 shell 都要先跑一遍这三行，下面 A/B/C/D 与表格里的命令都依赖它们。
export TREE="$WT"
export PKG_CONFIG_PATH="$TREE/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
go_env() { FOREBRAIN_HOME="$(mktemp -d)" GOTMPDIR="${TMPDIR:-/tmp}" CGO_ENABLED=1 "$@"; }
```

| Purpose | Command | Expected on success |
|---|---|---|
| gofmt | `gofmt -l pkg/gateway/files_write.go pkg/gateway/files_write_test.go pkg/gateway/memories_api.go pkg/gateway/memories_api_test.go pkg/gateway/skills_download.go pkg/gateway/skills_download_test.go` | 无输出（exit 0） |
| vet | `cd "$TREE" && go_env go vet -tags fts5 ./pkg/gateway` | exit 0，无输出 |
| 焦点测试（workspace 写，本计划新增 2 条） | 下方代码块 A 的命令 | exit 0；`grep -c '^--- PASS:'` 恰等于 2，`! grep -q 'no tests to run'` |
| 焦点测试（memories delete，本计划新增 1 条） | 下方代码块 B 的命令 | exit 0；`grep -c '^--- PASS:'` 恰等于 1，`! grep -q 'no tests to run'` |
| 焦点测试（技能文件写，本计划新增 2 条） | 下方代码块 C 的命令 | exit 0；`grep -c '^--- PASS:'` 恰等于 2，`! grep -q 'no tests to run'` |
| 同族回归（workspace 文件接口 8 条 + memories 批删 2 条 + 技能工作台文件 4 条） | 下方代码块 D 的命令 | exit 0；`grep -c '^--- PASS:'` 恰等于 14，`grep -c '^--- FAIL:'` 为 0 |
| 归属包回归 | `cd "$TREE" && go_env go test -tags fts5 ./pkg/gateway -count=1` | `ok`（实跑约 25–40s，单条 < 3 分钟） |
| 架构门禁 | `cd "$TREE" && go_env go test -tags fts5 ./pkg/architecture -count=1` | `ok`（实跑约 3–14s） |

```bash
# A：workspace 写焦点（2 个用例）
cd "$TREE" && go_env go test -tags fts5 ./pkg/gateway -count=1 -v \
  -run '^TestWorkspaceFileWriteAcceptsEscapedNonASCIIContent$|^TestWorkspaceFileWriteRefusesTrailingJSON$' \
  > /tmp/plan638-workspace.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/plan638-workspace.log; grep -c '^--- FAIL:' /tmp/plan638-workspace.log; ! grep -q 'no tests to run' /tmp/plan638-workspace.log

# B：memories 批删焦点（1 个用例）
cd "$TREE" && go_env go test -tags fts5 ./pkg/gateway -count=1 -v \
  -run '^TestMemoriesFilesDeleteRefusesTrailingAndOversizedBody$' \
  > /tmp/plan638-delete.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/plan638-delete.log; ! grep -q 'no tests to run' /tmp/plan638-delete.log

# C：技能文件写焦点（2 个用例）
cd "$TREE" && go_env go test -tags fts5 ./pkg/gateway -count=1 -v \
  -run '^TestWorkshopSkillFileWriteAcceptsEscapedNonASCIIContent$|^TestWorkshopSkillFileWriteRefusesTrailingJSON$' \
  > /tmp/plan638-skill.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/plan638-skill.log; grep -c '^--- FAIL:' /tmp/plan638-skill.log; ! grep -q 'no tests to run' /tmp/plan638-skill.log

# D：同族回归（14 个用例：workspace 文件接口 8 条 + memories 批删 2 条 + 技能工作台文件 4 条）
cd "$TREE" && go_env go test -tags fts5 ./pkg/gateway -count=1 -v -run '^TestWorkspaceFile|^TestMemoriesFilesDelete|^TestWorkshopSkillFile' \
  > /tmp/plan638-family.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/plan638-family.log; grep -c '^--- FAIL:' /tmp/plan638-family.log; ! grep -q 'no tests to run' /tmp/plan638-family.log
```

## Scope

**In scope**（只许修改这六个文件，硬边界；第三对文件由主控按「既有缺陷必须立项/同族穷举」口径裁决并入）：

- `pkg/gateway/files_write.go`
- `pkg/gateway/files_write_test.go`
- `pkg/gateway/memories_api.go`
- `pkg/gateway/memories_api_test.go`
- `pkg/gateway/skills_download.go`
- `pkg/gateway/skills_download_test.go`

**Out of scope**（不要碰，哪怕看起来相关）：

- `plans/README.md` 与本计划文件（状态由 reviewer 维护）。
- `pkg/gateway/memories_api.go` 里的 `handleMemoriesFileWrite`（:461-516 一带）与 `handleMemoriesSettings`（:20-60 一带）：**610/620 已定稿**，本计划只把它们当契约参照，一个字都不改。
- `pkg/gateway/skills_download.go` 里除 `handleSkillFileWriteWith` 解码段以外的一切：`workshopFileMaxBytes`/`workshopFilesMaxEntries` 常量、`handleSkillDownload`/`handleSkillsDownloadBatch`/`handleSkillDelete`/`handleSkillsInstallUpload`（`:514` 起的上传 handler 有自己的 `MaxBytesReader`）、`handleSkillFilesList`/`handleSkillFileRead`、`workshopSkillDir`（`:656`）、`tool.ValidateArchiveRelPath`/`tool.ResolveWithinRoots` 的拒绝、成功响应形状——一个字不动。
- 其余「单次 `Decode`、无尾随检查」的**配置型** handler（`api_extra_workspace.go`、`api_extra_projects.go`、`api_extra_sessions.go`、`api_extra_approvals.go`、`api_extra_lsp.go`、`api_extra_settings.go`、`host_dirs.go`、`project_dirs.go`、`mcp_oauth_api.go`、`mcp_write_api.go`、`subagents_api.go`、`agents_api.go`、`skills_download.go:333` 的上传批量体等；实测 `json.NewDecoder(io.LimitReader(r.Body…` 23 处、`json.NewDecoder(r.Body)` 34 处，非测试）：它们的 body 只装小对象、没有 1 MiB 内容上限，**不在本计划固定 In scope**，`STOP 3` 覆盖。
- `pkg/memory/**`（`MemoryFileMaxBytes`、`MemoryDeleteMaxPath`、`FileService` 的读写与拒绝一律不改）、`pkg/gateway/api_routes.go`（路由不动）、任何状态库 schema/SQL/snapshot、任何前端/VS Code 代码。

## Git workflow

在派发方提供的 worktree（形如 `.worktrees/plan-638`）内工作，**不要自己创建 worktree**。按逻辑单元提交（Conventional Commits，例如 `fix(gateway): budget escaped file writes and refuse trailing request bodies`），提交用 `git commit -s`（DCO）并带 footer `Executed-by: qkey/deepseek-flash@max`（必须能过 `scripts/check-commit-message.sh` 与 `Executed-by` 格式规则）。**永不 push、永不 merge 到用户分支**。本计划不涉及 SQL 字面量与状态库结构，**不需要**再生 `pkg/architecture/testdata/sqlite_sql_snapshot.json`。

## Steps

### Step 0: 核实基线与漂移检查（不改代码）

```bash
cd "$WT"
git status --porcelain -- pkg/gateway/files_write.go pkg/gateway/files_write_test.go pkg/gateway/memories_api.go pkg/gateway/memories_api_test.go pkg/gateway/skills_download.go pkg/gateway/skills_download_test.go
grep -c 'func (s \*Server) handleWorkspaceFileWrite' pkg/gateway/files_write.go
grep -c 'func (s \*Server) handleMemoriesFilesDelete' pkg/gateway/memories_api.go
grep -c 'func (s \*Server) handleSkillFileWriteWith' pkg/gateway/skills_download.go
grep -n 'io.LimitReader(r.Body, workspaceFileMaxBytes' pkg/gateway/files_write.go
grep -n 'io.LimitReader(r.Body, 1<<16)' pkg/gateway/memories_api.go
grep -n 'io.LimitReader(r.Body, workshopFileMaxBytes' pkg/gateway/skills_download.go
grep -c '^func TestWorkspaceFile' pkg/gateway/files_write_test.go
grep -c '^func TestMemories' pkg/gateway/memories_api_test.go
grep -c '^func TestWorkshopSkillFile' pkg/gateway/skills_download_test.go
grep -c '^func Test' pkg/gateway/skills_download_test.go
grep -c 'trailing JSON content' pkg/gateway/files_write.go
grep -c 'trailing JSON content' pkg/gateway/memories_api.go
grep -c 'trailing JSON content' pkg/gateway/skills_download.go
grep -c 'request body too large' pkg/gateway/memories_api.go
grep -c 'request body too large' pkg/gateway/skills_download.go
grep -c 'MaxBytesReader' pkg/gateway/memories_api.go
grep -c 'MaxBytesReader' pkg/gateway/skills_download.go
grep -c 'io.LimitReader' pkg/gateway/skills_download.go
grep -c 'workshopFileMaxBytes' pkg/gateway/skills_download.go
grep -c '^func workshopServer' pkg/gateway/skills_download_test.go
grep -c 'func withNamedParam' pkg/gateway/agents_api_test.go
```

在干净 worktree 上的实跑期望（作者在基线树 post-633 核过）：

- 第一条：空输出。
- 三条 handler 定义 `grep -c`（`handleWorkspaceFileWrite` / `handleMemoriesFilesDelete` / `handleSkillFileWriteWith`）→ 各 **1**。
- `grep -n 'io.LimitReader(r.Body, workspaceFileMaxBytes'` → **恰 1 行**（基线是 `pkg/gateway/files_write.go:209`，内容含 `workspaceFileMaxBytes+(1<<16)`）。
- `grep -n 'io.LimitReader(r.Body, 1<<16)'` → **恰 1 行**（基线是 `pkg/gateway/memories_api.go:530`；`:179` 的 `io.ReadAll(io.LimitReader(r.Body, 64<<10))` 不匹配这个串）。
- `grep -n 'io.LimitReader(r.Body, workshopFileMaxBytes'` → **恰 1 行**（基线是 `pkg/gateway/skills_download.go:837`）。
- `grep -c '^func TestWorkspaceFile' pkg/gateway/files_write_test.go` → **6**（本计划新增后为 8）。
- `grep -c '^func TestMemories' pkg/gateway/memories_api_test.go` → **28**（本计划新增后为 29）。
- `grep -c '^func TestWorkshopSkillFile' pkg/gateway/skills_download_test.go` → **2**（本计划新增后为 4）；`grep -c '^func Test' pkg/gateway/skills_download_test.go` → **16**（本计划新增后为 18）。
- `grep -c 'trailing JSON content' pkg/gateway/files_write.go` → **0**（新增后 1）；`… memories_api.go` → **2**（settings 1 + file write 1；新增后 3）；`… skills_download.go` → **0**（新增后 1）。
- `grep -c 'request body too large' pkg/gateway/memories_api.go` → **2**（新增后 4）；`… skills_download.go` → **0**（新增后 2）。
- `grep -c 'MaxBytesReader' pkg/gateway/memories_api.go` → **1**（新增后 2）；`… skills_download.go` → **2**（`:333` 与 `:521` 的上传路径；新增后 3）。
- `grep -c 'io.LimitReader' pkg/gateway/skills_download.go` → **1**（新增后 0）；`grep -c 'workshopFileMaxBytes'` → **5**（常量、注释、读上限、写解码、内容上限；改后仍是 5）。
- `grep -c '^func workshopServer' pkg/gateway/skills_download_test.go` → **1**；`grep -c 'func withNamedParam' pkg/gateway/agents_api_test.go` → **1**（这两条确认新测试要用的 helper 都在）。

任何一条与上面不符（内容不符，不是行号移动）→ `STOP 1`。

### Step 1: 新增回归测试（此步不改生产代码，必须先红）

本步只有测试块，共 **3 个 EDIT 块**，按顺序：

1. `pkg/gateway/files_write_test.go`：锚在 `TestWorkspaceFileReadLimit` 结尾（该函数尾 5 行含 `big.txt` 与 `workspaceFileMaxBytes+1`，全文唯一），追加 2 个 workspace 写用例（F15 转义 / F16 尾随；尾随用例末尾另有一组「尾随文档超线缆预算 → 413 而不是 400」的断言，钉住尾随 `Decode` 里的 `*http.MaxBytesError` 分支）。
2. `pkg/gateway/memories_api_test.go`：锚在文件最后一个函数 `TestMemoriesFileWriteEchoesCleanedPath` 结尾（`require.FileExists(t, filepath.Join(global.MemoryRoot, filepath.FromSlash(ask.echoed)))` + `}` + `}`，全文唯一），追加 1 个批删用例（F16 尾随 + 超预算）。
3. `pkg/gateway/skills_download_test.go`：锚在 `TestWorkshopSkillFileGuards` 结尾（`require.Contains(t, rr.Body.String(), "read-only")` 后接 `require.Equal(t, http.StatusNotFound, rr.Code)` + `}`，全文唯一），追加 2 个技能文件写用例（F15 转义 / F16 尾随；同型末尾那组 413 断言同样在这里）。

**本步只加测试，验证预期失败**；本步结束后累计补丁块数 = **K_red = 3**（`python3 /tmp/memory-plans-gen/replay.py --plan <本计划> --tree <副本> --upto-block 3` 机械验证：恰好只回放这 3 个测试块，不含任何生产块）。三块测试各自的转绿时刻：块 1 在 Step 2（第 4 块）之后，块 2 在 Step 3（第 5 块）之后，块 3 在 Step 4（第 6 块）之后。

<!-- EDIT pkg/gateway/files_write_test.go -->
Find:
```go
	big := filepath.Join(root, "big.txt")
	require.NoError(t, os.WriteFile(big, bytes.Repeat([]byte("x"), workspaceFileMaxBytes+1), 0o644))
	rec := httptest.NewRecorder()
	s.handleWorkspaceFileRead(rec, httptest.NewRequest(http.MethodGet, "/api/workspace/file?session_id=S1&path=big.txt", nil))
	require.Equal(t, http.StatusRequestEntityTooLarge, rec.Code, rec.Body.String())
}
```
Replace:
```go
	big := filepath.Join(root, "big.txt")
	require.NoError(t, os.WriteFile(big, bytes.Repeat([]byte("x"), workspaceFileMaxBytes+1), 0o644))
	rec := httptest.NewRecorder()
	s.handleWorkspaceFileRead(rec, httptest.NewRequest(http.MethodGet, "/api/workspace/file?session_id=S1&path=big.txt", nil))
	require.Equal(t, http.StatusRequestEntityTooLarge, rec.Code, rec.Body.String())
}

// F15 (plan 638): the 1 MiB write ceiling is the decoded content size, so a
// workspace file that fits it is written however its JSON spelled the text —
// one escaped rune costs 6 wire bytes where the rune itself is 3.
func TestWorkspaceFileWriteAcceptsEscapedNonASCIIContent(t *testing.T) {
	s, root := workspaceWriteServer(t)
	const runes = 300000
	escaped := `{"path":"notes/zh.md","content":"` + strings.Repeat(`\u4e2d`, runes) + `"}`
	// The 900 KB of UTF-8 the escapes spell fits the 1 MiB ceiling; the 1.8 MB
	// of JSON that spells it is what the old wire limit refused.
	require.Less(t, 3*runes, workspaceFileMaxBytes)
	require.Greater(t, len(escaped), workspaceFileMaxBytes+(1<<16))

	rec := httptest.NewRecorder()
	s.handleWorkspaceFileWrite(rec, httptest.NewRequest(http.MethodPut, "/api/workspace/file?session_id=S1", strings.NewReader(escaped)))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	raw, err := os.ReadFile(filepath.Join(root, "notes", "zh.md"))
	require.NoError(t, err)
	require.Len(t, raw, 3*runes)
	require.Equal(t, runes, strings.Count(string(raw), "中"))

	// A small Chinese file still round-trips as itself.
	rec = httptest.NewRecorder()
	s.handleWorkspaceFileWrite(rec, writeReq(t, http.MethodPut, "/api/workspace/file?session_id=S1",
		map[string]any{"path": "notes/small.md", "content": "你好，工作区"}))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	raw, err = os.ReadFile(filepath.Join(root, "notes", "small.md"))
	require.NoError(t, err)
	require.Equal(t, "你好，工作区", string(raw))

	// The content ceiling itself is unchanged: decoded content over 1 MiB gets
	// the answer it has always got, and nothing lands on disk.
	rec = httptest.NewRecorder()
	s.handleWorkspaceFileWrite(rec, httptest.NewRequest(http.MethodPut, "/api/workspace/file?session_id=S1",
		strings.NewReader(`{"path":"notes/big.md","content":"`+strings.Repeat("x", workspaceFileMaxBytes+1)+`"}`)))
	require.Equal(t, http.StatusRequestEntityTooLarge, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), "content exceeds the 1 MiB write limit")
	require.NoFileExists(t, filepath.Join(root, "notes", "big.md"))

	// A wire body past the escaped budget is refused as too large rather than
	// as malformed JSON.
	rec = httptest.NewRecorder()
	s.handleWorkspaceFileWrite(rec, httptest.NewRequest(http.MethodPut, "/api/workspace/file?session_id=S1",
		strings.NewReader(`{"path":"notes/huge.md","content":"`+strings.Repeat(`\u4e2d`, 1100000)+`"}`)))
	require.Equal(t, http.StatusRequestEntityTooLarge, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), "request body too large")
	require.NoFileExists(t, filepath.Join(root, "notes", "huge.md"))
}

// F16 (plan 638): the workspace write reads one JSON document and nothing
// after it, the rule the memories write endpoint keeps; trailing content is
// refused instead of silently dropped.
func TestWorkspaceFileWriteRefusesTrailingJSON(t *testing.T) {
	s, root := workspaceWriteServer(t)
	for _, body := range []string{
		`{"path":"notes/two.md","content":"first"}{"path":"notes/two.md","content":"second"}`,
		`{"path":"notes/two.md","content":"first"} {}`,
		`{"path":"notes/two.md","content":"first"} tail`,
	} {
		rec := httptest.NewRecorder()
		s.handleWorkspaceFileWrite(rec, httptest.NewRequest(http.MethodPut, "/api/workspace/file?session_id=S1", strings.NewReader(body)))
		require.Equal(t, http.StatusBadRequest, rec.Code, body)
		require.Equal(t, "trailing JSON content", strings.TrimSpace(rec.Body.String()), body)
		require.NoFileExists(t, filepath.Join(root, "notes", "two.md"), body)
	}

	// Trailing whitespace is not a second document.
	rec := httptest.NewRecorder()
	s.handleWorkspaceFileWrite(rec, httptest.NewRequest(http.MethodPut, "/api/workspace/file?session_id=S1",
		strings.NewReader(`{"path":"notes/two.md","content":"kept"}`+"\n")))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	raw, err := os.ReadFile(filepath.Join(root, "notes", "two.md"))
	require.NoError(t, err)
	require.Equal(t, "kept", string(raw))

	// A trailing document past the wire budget is answered as too large, not
	// as trailing content: the budget is what the reader hits first.
	require.NoError(t, os.Remove(filepath.Join(root, "notes", "two.md")))
	rec = httptest.NewRecorder()
	s.handleWorkspaceFileWrite(rec, httptest.NewRequest(http.MethodPut, "/api/workspace/file?session_id=S1",
		strings.NewReader(`{"path":"notes/two.md","content":"kept"}`+strings.Repeat(" ", 7200000)+`{}`)))
	require.Equal(t, http.StatusRequestEntityTooLarge, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), "request body too large")
	require.NoFileExists(t, filepath.Join(root, "notes", "two.md"))
}
```

<!-- EDIT pkg/gateway/memories_api_test.go -->
Find:
```go
		read := memoriesFileGet(t, s, "/api/memories/file?scope=global&path="+answer.Path)
		require.Equal(t, http.StatusOK, read.Code, answer.Path)
		require.FileExists(t, filepath.Join(global.MemoryRoot, filepath.FromSlash(ask.echoed)))
	}
}
```
Replace:
```go
		read := memoriesFileGet(t, s, "/api/memories/file?scope=global&path="+answer.Path)
		require.Equal(t, http.StatusOK, read.Code, answer.Path)
		require.FileExists(t, filepath.Join(global.MemoryRoot, filepath.FromSlash(ask.echoed)))
	}
}

// F16 (plan 638): the batch delete reads one JSON document and nothing after
// it, like every write endpoint beside it; trailing content is refused
// instead of silently dropped, and a body past the wire budget is answered as
// too large rather than as truncated JSON.
func TestMemoriesFilesDeleteRefusesTrailingAndOversizedBody(t *testing.T) {
	s, global, _, _ := memoriesFilesServer(t)
	for _, body := range []string{
		`{"paths":["notes/one.md"]}{"paths":[]}`,
		`{"paths":["notes/one.md"]} {}`,
		`{"paths":["notes/one.md"]} tail`,
	} {
		writeMemoryFile(t, global, "notes/one.md", "bye", time.Time{})
		rec := memoriesFilesDelete(t, s, "/api/memories/files/delete?scope=global", body)
		require.Equal(t, http.StatusBadRequest, rec.Code, body)
		require.Equal(t, "trailing JSON content", strings.TrimSpace(rec.Body.String()), body)
		require.FileExists(t, filepath.Join(global.MemoryRoot, "notes", "one.md"), body)
	}

	// Trailing whitespace is not a second document: the batch lands.
	writeMemoryFile(t, global, "notes/one.md", "bye", time.Time{})
	rec := memoriesFilesDelete(t, s, "/api/memories/files/delete?scope=global", `{"paths":["notes/one.md"]}`+"\n")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NoFileExists(t, filepath.Join(global.MemoryRoot, "notes", "one.md"))

	// A batch past the wire budget is refused as too large, and the paths it
	// names are left alone: the whole batch is refused before any deletion.
	writeMemoryFile(t, global, "notes/one.md", "kept", time.Time{})
	long := "notes/" + strings.Repeat("a", 1200) + ".md"
	paths := []string{"notes/one.md"}
	for i := 0; i < 60; i++ {
		paths = append(paths, long)
	}
	padded, err := json.Marshal(map[string]any{"paths": paths})
	require.NoError(t, err)
	require.Greater(t, len(padded), 1<<16)
	rec = memoriesFilesDelete(t, s, "/api/memories/files/delete?scope=global", string(padded))
	require.Equal(t, http.StatusRequestEntityTooLarge, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), "request body too large")
	require.FileExists(t, filepath.Join(global.MemoryRoot, "notes", "one.md"))
}
```

<!-- EDIT pkg/gateway/skills_download_test.go -->
Find:
```go
	s.handleSkillFileWrite(rr, req)
	require.Equal(t, http.StatusForbidden, rr.Code)
	require.Contains(t, rr.Body.String(), "read-only")

	// Unknown skill names do not resolve to anything.
	rr = httptest.NewRecorder()
	s.handleSkillFilesList(rr, withNamedParam(httptest.NewRequest(http.MethodGet, "/api/skills/missing/files", nil), "name", "missing"))
	require.Equal(t, http.StatusNotFound, rr.Code)
}
```
Replace:
```go
	s.handleSkillFileWrite(rr, req)
	require.Equal(t, http.StatusForbidden, rr.Code)
	require.Contains(t, rr.Body.String(), "read-only")

	// Unknown skill names do not resolve to anything.
	rr = httptest.NewRecorder()
	s.handleSkillFilesList(rr, withNamedParam(httptest.NewRequest(http.MethodGet, "/api/skills/missing/files", nil), "name", "missing"))
	require.Equal(t, http.StatusNotFound, rr.Code)
}

// F15 (plan 638): the 1 MiB ceiling is the decoded content size, so a skill
// file that fits it is written however its JSON spelled the text — one escaped
// rune costs 6 wire bytes where the rune itself is 3.
func TestWorkshopSkillFileWriteAcceptsEscapedNonASCIIContent(t *testing.T) {
	s, agentSkill, _ := workshopServer(t)
	// The workshop write of a versioned skill lands in its draft.
	draft := filepath.Join(filepath.Dir(agentSkill), ".drafts", "workshop-skill")
	const runes = 300000
	escaped := `{"content":"` + strings.Repeat(`\u4e2d`, runes) + `"}`
	// The 900 KB of UTF-8 the escapes spell fits the 1 MiB ceiling; the 1.8 MB
	// of JSON that spells it is what the old wire limit refused.
	require.Less(t, 3*runes, workshopFileMaxBytes)
	require.Greater(t, len(escaped), workshopFileMaxBytes+(1<<16))

	rr := httptest.NewRecorder()
	req := withNamedParam(httptest.NewRequest(http.MethodPut, "/api/skills/workshop-skill/file?path=notes/zh.md", strings.NewReader(escaped)), "name", "workshop-skill")
	s.handleSkillFileWrite(rr, req)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	raw, err := os.ReadFile(filepath.Join(draft, "notes", "zh.md"))
	require.NoError(t, err)
	require.Len(t, raw, 3*runes)
	require.Equal(t, runes, strings.Count(string(raw), "中"))

	// A small Chinese file still round-trips as itself.
	rr = httptest.NewRecorder()
	req = withNamedParam(httptest.NewRequest(http.MethodPut, "/api/skills/workshop-skill/file?path=notes/small.md", strings.NewReader(`{"content":"你好，技能"}`)), "name", "workshop-skill")
	s.handleSkillFileWrite(rr, req)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	raw, err = os.ReadFile(filepath.Join(draft, "notes", "small.md"))
	require.NoError(t, err)
	require.Equal(t, "你好，技能", string(raw))

	// The content ceiling itself is unchanged: decoded content over 1 MiB gets
	// the answer it has always got, and nothing lands in the draft.
	rr = httptest.NewRecorder()
	req = withNamedParam(httptest.NewRequest(http.MethodPut, "/api/skills/workshop-skill/file?path=big.md", strings.NewReader(`{"content":"`+strings.Repeat("x", workshopFileMaxBytes+1)+`"}`)), "name", "workshop-skill")
	s.handleSkillFileWrite(rr, req)
	require.Equal(t, http.StatusRequestEntityTooLarge, rr.Code, rr.Body.String())
	require.Contains(t, rr.Body.String(), "content exceeds the 1 MiB write limit")
	require.NoFileExists(t, filepath.Join(draft, "big.md"))

	// A wire body past the escaped budget is refused as too large rather than
	// as malformed JSON.
	rr = httptest.NewRecorder()
	req = withNamedParam(httptest.NewRequest(http.MethodPut, "/api/skills/workshop-skill/file?path=huge.md", strings.NewReader(`{"content":"`+strings.Repeat(`\u4e2d`, 1100000)+`"}`)), "name", "workshop-skill")
	s.handleSkillFileWrite(rr, req)
	require.Equal(t, http.StatusRequestEntityTooLarge, rr.Code, rr.Body.String())
	require.Contains(t, rr.Body.String(), "request body too large")
	require.NoFileExists(t, filepath.Join(draft, "huge.md"))
}

// F16 (plan 638): the skill file write reads one JSON document and nothing
// after it, the rule the memories write endpoint keeps; trailing content is
// refused instead of silently dropped.
func TestWorkshopSkillFileWriteRefusesTrailingJSON(t *testing.T) {
	s, agentSkill, _ := workshopServer(t)
	draft := filepath.Join(filepath.Dir(agentSkill), ".drafts", "workshop-skill")
	for _, body := range []string{
		`{"content":"first"}{"content":"second"}`,
		`{"content":"first"} {}`,
		`{"content":"first"} tail`,
	} {
		rr := httptest.NewRecorder()
		req := withNamedParam(httptest.NewRequest(http.MethodPut, "/api/skills/workshop-skill/file?path=trail.md", strings.NewReader(body)), "name", "workshop-skill")
		s.handleSkillFileWrite(rr, req)
		require.Equal(t, http.StatusBadRequest, rr.Code, body)
		require.Equal(t, "trailing JSON content", strings.TrimSpace(rr.Body.String()), body)
		require.NoFileExists(t, filepath.Join(draft, "trail.md"), body)
	}

	// Trailing whitespace is not a second document.
	rr := httptest.NewRecorder()
	req := withNamedParam(httptest.NewRequest(http.MethodPut, "/api/skills/workshop-skill/file?path=trail.md", strings.NewReader(`{"content":"kept"}`+"\n")), "name", "workshop-skill")
	s.handleSkillFileWrite(rr, req)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	raw, err := os.ReadFile(filepath.Join(draft, "trail.md"))
	require.NoError(t, err)
	require.Equal(t, "kept", string(raw))

	// A trailing document past the wire budget is answered as too large, not
	// as trailing content: the budget is what the reader hits first.
	require.NoError(t, os.Remove(filepath.Join(draft, "trail.md")))
	rr = httptest.NewRecorder()
	req = withNamedParam(httptest.NewRequest(http.MethodPut, "/api/skills/workshop-skill/file?path=trail.md", strings.NewReader(`{"content":"kept"}`+strings.Repeat(" ", 7200000)+`{}`)), "name", "workshop-skill")
	s.handleSkillFileWrite(rr, req)
	require.Equal(t, http.StatusRequestEntityTooLarge, rr.Code, rr.Body.String())
	require.Contains(t, rr.Body.String(), "request body too large")
	require.NoFileExists(t, filepath.Join(draft, "trail.md"))
}
```

**Verify（红态）**——此步必须失败，且失败必须是**行为断言失败**（`expected` / `actual` 原文），不是 `build failed`、不是 `no tests to run`：

```bash
cd "$TREE" && go_env go test -tags fts5 ./pkg/gateway -count=1 -v -run '^TestWorkspaceFile|^TestMemoriesFilesDelete|^TestWorkshopSkillFile' > /tmp/plan638-red.log 2>&1; echo "exit=$?"
grep -c '^--- PASS:' /tmp/plan638-red.log   # 期望 9（基线即绿的 6 条 workspace 文件接口 + 1 条既有批删用例 + 2 条既有技能工作台文件用例）
grep -c '^--- FAIL:' /tmp/plan638-red.log   # 期望 5（本计划新增的 5 条：workspace 2 + 批删 1 + 技能写 2）
grep -q 'build failed' /tmp/plan638-red.log && echo "BAD: build failed"
! grep -q 'no tests to run' /tmp/plan638-red.log
```

红态里五条失败用例的失败原文必须是（作者在基线树实测，`Error: Not equal`）：

- `TestWorkspaceFileWriteAcceptsEscapedNonASCIIContent`：`expected: 200` / `actual  : 400`，`Messages: unexpected EOF`
- `TestWorkspaceFileWriteRefusesTrailingJSON`：`expected: 400` / `actual  : 200`，`Messages: {"path":"notes/two.md","content":"first"}{"path":"notes/two.md","content":"second"}`
- `TestMemoriesFilesDeleteRefusesTrailingAndOversizedBody`：`expected: 400` / `actual  : 200`，`Messages: {"paths":["notes/one.md"]}{"paths":[]}`
- `TestWorkshopSkillFileWriteAcceptsEscapedNonASCIIContent`：`expected: 200` / `actual  : 400`，`Messages: unexpected EOF`
- `TestWorkshopSkillFileWriteRefusesTrailingJSON`：`expected: 400` / `actual  : 200`，`Messages: {"content":"first"}{"content":"second"}`

（红态里两个尾随用例的最后那组「尾随文档超线缆预算 → 413」断言**不会被走到**：它们排在前面三种尾随断言之后，前面已经先失败——所以红态的 PASS/FAIL 计数与不加这组断言时完全相同。）

### Step 2: 修 `handleWorkspaceFileWrite` 的请求体读取（F15/F16 同族）

1 个 EDIT 块（只改解码段；内容上限判定、创建的父目录、技能草稿重定向等其余逻辑一个字不动）。本步完成后**累计块数 = 4**（第 4 块）。

<!-- EDIT pkg/gateway/files_write.go -->
Find:
```go
	if err := json.NewDecoder(io.LimitReader(r.Body, workspaceFileMaxBytes+(1<<16))).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
```
Replace:
```go
	// The wire body is the JSON encoding of the content: an encoder that
	// escapes non-ASCII text spells a 3-byte rune as 6 ASCII bytes ("\u4e2d"),
	// and one that escapes ASCII too spends the same 6 bytes on a single byte,
	// so 6 wire bytes per content byte is the worst case. The wire budget is
	// the content ceiling at that ratio; the content ceiling itself is still
	// checked below, on the decoded length, with the answer it has always
	// given.
	limit := int64(6*workspaceFileMaxBytes + (1 << 16))
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	var tooLarge *http.MaxBytesError
	if err := decoder.Decode(&body); err != nil {
		if errors.As(err, &tooLarge) {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	// One JSON document and nothing after it, the rule the memories write
	// endpoint keeps: trailing content is refused instead of silently dropped.
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		if errors.As(err, &tooLarge) {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "trailing JSON content", http.StatusBadRequest)
		return
	}
```

**Verify**（workspace 2 条转绿；此时 memories 批删 1 条与技能写 2 条仍红，分别在 Step 3、Step 4 转绿）：

```bash
cd "$TREE" && go_env go test -tags fts5 ./pkg/gateway -count=1 -v \
  -run '^TestWorkspaceFileWriteAcceptsEscapedNonASCIIContent$|^TestWorkspaceFileWriteRefusesTrailingJSON$' > /tmp/plan638-ws-green.log 2>&1; echo "exit=$?"
grep -c '^--- PASS:' /tmp/plan638-ws-green.log   # 期望 2
grep -c '^--- FAIL:' /tmp/plan638-ws-green.log   # 期望 0
! grep -q 'no tests to run' /tmp/plan638-ws-green.log
gofmt -l pkg/gateway/files_write.go              # 无输出
```

### Step 3: 修 `handleMemoriesFilesDelete` 的请求体读取（F16 同族）

1 个 EDIT 块（只改解码段；`paths required`、`at most 100 paths per delete`、逐条删除与响应形状一个字不动）。本步完成后**累计块数 = 5**（此时技能写的 2 条仍红，Step 4 转绿）。

<!-- EDIT pkg/gateway/memories_api.go -->
Find:
```go
	var body struct {
		Paths []string `json:"paths"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
```
Replace:
```go
	var body struct {
		Paths []string `json:"paths"`
	}
	// The body is a batch of paths, at most MemoryDeleteMaxPath of them
	// (refused below), and the wire JSON of a path can cost 6 bytes per byte,
	// so 64 KiB of wire is about 109 escaped runes for every path of a full
	// batch: the ceiling this handler has always read with, now enforced on
	// the reader so a body past it is answered as too large instead of as
	// truncated JSON.
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16))
	var tooLarge *http.MaxBytesError
	if err := decoder.Decode(&body); err != nil {
		if errors.As(err, &tooLarge) {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	// One JSON document and nothing after it, the rule every write endpoint
	// keeps: trailing content is refused instead of silently dropped.
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		if errors.As(err, &tooLarge) {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "trailing JSON content", http.StatusBadRequest)
		return
	}
```

**Verify**（批删转绿；技能写 2 条仍红，Step 4 转绿）：

```bash
cd "$TREE" && go_env go test -tags fts5 ./pkg/gateway -count=1 -v \
  -run '^TestMemoriesFilesDeleteRefusesTrailingAndOversizedBody$' > /tmp/plan638-del-green.log 2>&1; echo "exit=$?"
grep -c '^--- PASS:' /tmp/plan638-del-green.log   # 期望 1
! grep -q 'no tests to run' /tmp/plan638-del-green.log
gofmt -l pkg/gateway/memories_api.go             # 无输出
```

### Step 4: 修 `handleSkillFileWriteWith` 的请求体读取（F15/F16 同族第三站点）

1 个 EDIT 块（只改解码段；`workshopSkillDir` 解析、built-in 403、`ValidateArchiveRelPath`、`ResolveWithinRoots`、符号链接/非常规文件拒绝、`svc.Refresh()`、成功响应 `{"ok":true,"path":…}` 一个字不动）。本步完成后**全部块数 = K_total = 6**。

<!-- EDIT pkg/gateway/skills_download.go -->
Find:
```go
	if err := json.NewDecoder(io.LimitReader(r.Body, workshopFileMaxBytes+(1<<16))).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
```
Replace:
```go
	// The wire body is the JSON encoding of the content: an encoder that
	// escapes non-ASCII text spells a 3-byte rune as 6 ASCII bytes ("\u4e2d"),
	// and one that escapes ASCII too spends the same 6 bytes on a single byte,
	// so 6 wire bytes per content byte is the worst case. The wire budget is
	// the content ceiling at that ratio; the content ceiling itself is still
	// checked below, on the decoded length, with the answer it has always
	// given.
	limit := int64(6*workshopFileMaxBytes + (1 << 16))
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	var tooLarge *http.MaxBytesError
	if err := decoder.Decode(&body); err != nil {
		if errors.As(err, &tooLarge) {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	// One JSON document and nothing after it, the rule the memories write
	// endpoint keeps: trailing content is refused instead of silently dropped.
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		if errors.As(err, &tooLarge) {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "trailing JSON content", http.StatusBadRequest)
		return
	}
```

**Verify**（焦点转绿；随后跑三族同族回归、包回归、架构门禁、vet）：

```bash
cd "$TREE" && go_env go test -tags fts5 ./pkg/gateway -count=1 -v \
  -run '^TestWorkshopSkillFileWriteAcceptsEscapedNonASCIIContent$|^TestWorkshopSkillFileWriteRefusesTrailingJSON$' > /tmp/plan638-skill-green.log 2>&1; echo "exit=$?"
grep -c '^--- PASS:' /tmp/plan638-skill-green.log   # 期望 2
grep -c '^--- FAIL:' /tmp/plan638-skill-green.log   # 期望 0
! grep -q 'no tests to run' /tmp/plan638-skill-green.log
gofmt -l pkg/gateway/skills_download.go              # 无输出
cd "$TREE" && go_env go test -tags fts5 ./pkg/gateway -count=1 -v -run '^TestWorkspaceFile|^TestMemoriesFilesDelete|^TestWorkshopSkillFile' > /tmp/plan638-family.log 2>&1; echo "exit=$?"
grep -c '^--- PASS:' /tmp/plan638-family.log        # 期望 14
grep -c '^--- FAIL:' /tmp/plan638-family.log        # 期望 0
cd "$TREE" && go_env go test -tags fts5 ./pkg/gateway -count=1        # ok
cd "$TREE" && go_env go test -tags fts5 ./pkg/architecture -count=1   # ok
cd "$TREE" && go_env go vet -tags fts5 ./pkg/gateway                  # exit 0，无输出
```

## Test plan

| 测试名 | 覆盖 |
|---|---|
| `TestWorkspaceFileWriteAcceptsEscapedNonASCIIContent` | 缺陷回归（F15 同族）：`\u4e2d` × 300,000（线缆 1,800,035 字节 / 解码 900,000 字节）→ `200`，落盘 900,000 字节且是 300,000 个「中」；小中文 `你好，工作区` 往返正确；解码后超 1 MiB 仍 `413 content exceeds the 1 MiB write limit` 且不落盘（内容上限不变）；线缆超预算（`\u4e2d` × 1,100,000 = 6.6 MB > 6,356,992）→ `413 request body too large` 且不落盘（错误分类按 610 定稿） |
| `TestWorkspaceFileWriteRefusesTrailingJSON` | 缺陷回归（F16 同族）：`{...}{...}`、`{...} {}`、`{...} tail` 三种尾随 → `400` + 逐字 `trailing JSON content`，且目标文件一个字符都没写；尾随换行仍 `200` 且内容正确（不误伤）；**尾随文档超线缆预算**（`content` 文档 + `strings.Repeat(" ", 7200000)` + `{}`，线缆 > 6,356,992）→ `413` + 逐字 `request body too large` 且目标文件不存在（钉住尾随 `Decode` 里的 `*http.MaxBytesError` 分支：删掉它这里会变 `400 trailing JSON content`） |
| `TestMemoriesFilesDeleteRefusesTrailingAndOversizedBody` | 缺陷回归（F16 同族）：三种尾随 → `400` + 逐字 `trailing JSON content` 且文件仍在（不删）；尾随换行仍 `200` 且文件真的删了（不误伤）；线缆 72,8xx 字节的批次（> `1<<16`）→ `413 request body too large` 且批里点名的既有文件仍在（整批在删除前被拒） |
| `TestWorkshopSkillFileWriteAcceptsEscapedNonASCIIContent` | 缺陷回归（F15 同族第三站点）：`\u4e2d` × 300,000（线缆 1,800,014 字节 / 解码 900,000 字节）→ `200`，草稿 `<root>/.drafts/workshop-skill/notes/zh.md` 里落盘 900,000 字节且是 300,000 个「中」；小中文 `你好，技能` 往返正确；解码后超 1 MiB 仍 `413 content exceeds the 1 MiB write limit` 且草稿里没有这个文件；线缆超预算（`\u4e2d` × 1,100,000）→ `413 request body too large` 且不落盘 |
| `TestWorkshopSkillFileWriteRefusesTrailingJSON` | 缺陷回归（F16 同族第三站点）：三种尾随 → `400` + 逐字 `trailing JSON content` 且草稿里没有 `trail.md`；尾随换行仍 `200` 且草稿里内容正确（不误伤）；**尾随文档超线缆预算**（同样的 `7200000` 空白 + `{}`）→ `413` + `request body too large` 且草稿里没有 `trail.md`（同一条 `*http.MaxBytesError` 分支） |

侧护栏（两侧都绿的既有用例，Step 1 的红态与全量绿态必须都是 PASS）：`TestWorkspaceFileReadWriteCreateRenameDelete`、`TestWorkspaceFileReadLimit`、`TestWorkspaceFileRawServesImageBytes`、`TestWorkspaceFileRawServesAgentWorkspaceImage`、`TestWorkspaceFileRawServesAgentWorkspaceImageWithoutFileView`、`TestWorkspaceFileRawRefusesForeignSession`、`TestMemoriesFilesDeleteRefusesCoreAndEscapes`（含 `{"paths":[]}` → `400 paths required`）、`TestWorkshopSkillFilesListReadAndWrite`（技能工作台的列表/读/写三段流程，钉住草稿落点）、`TestWorkshopSkillFileGuards`（越界路径 400、built-in 403、未知技能 404）。

参照的现有测试模式：`TestWorkspaceFileReadWriteCreateRenameDelete`（`pkg/gateway/files_write_test.go:224`，真 server + 真磁盘断言）、`TestMemoriesFileWriteAcceptsEscapedNonASCIIContent`（`pkg/gateway/memories_api_test.go:887`，610 在兄弟接口上的同一手法）、`TestMemoriesFileWriteRefusesTrailingJSON`（`:928`）、`TestMemoriesFilesDeleteRefusesCoreAndEscapes`（`:578`）、`TestWorkshopSkillFileGuards`（`pkg/gateway/skills_download_test.go:393`，本文件里 PUT 一个 `strings.NewReader` body 的既有写法）。

回归包与预期：`./pkg/gateway` 全量 `ok`（约 25–40s）、`./pkg/architecture` 全量 `ok`（约 3–14s）、`go vet -tags fts5 ./pkg/gateway` exit 0、六个目标文件 `gofmt -l` 无输出。

## Done criteria

- [ ] `git status --porcelain -- pkg/gateway/files_write.go pkg/gateway/files_write_test.go pkg/gateway/memories_api.go pkg/gateway/memories_api_test.go pkg/gateway/skills_download.go pkg/gateway/skills_download_test.go` 恰为 6 行（这六个文件）；`git diff --name-only -- pkg/gateway` 不含这六个文件以外的路径。
- [ ] `grep -c '^func TestWorkspaceFile' pkg/gateway/files_write_test.go` → **8**（既有 6 + 新增 2）。
- [ ] `grep -c '^func TestMemories' pkg/gateway/memories_api_test.go` → **29**（既有 28 + 新增 1）；`grep -c '^func TestMemoriesFilesDelete' pkg/gateway/memories_api_test.go` → **2**。
- [ ] `grep -c '^func TestWorkshopSkillFile' pkg/gateway/skills_download_test.go` → **4**（既有 2 + 新增 2）；`grep -c '^func Test' pkg/gateway/skills_download_test.go` → **18**（既有 16 + 新增 2）。
- [ ] `grep -cE '^func (TestWorkspaceFileWriteAcceptsEscapedNonASCIIContent|TestWorkspaceFileWriteRefusesTrailingJSON|TestMemoriesFilesDeleteRefusesTrailingAndOversizedBody)\(t \*testing\.T\) \{$' pkg/gateway/files_write_test.go pkg/gateway/memories_api_test.go` 的输出里两行计数分别为 **2** 与 **1**。
- [ ] `grep -cE '^func (TestWorkshopSkillFileWriteAcceptsEscapedNonASCIIContent|TestWorkshopSkillFileWriteRefusesTrailingJSON)\(t \*testing\.T\) \{$' pkg/gateway/skills_download_test.go` → **2**。
- [ ] 尾随超预算断言在测试里真的就位：`grep -Fc '7200000' pkg/gateway/files_write_test.go` → **1**、`grep -Fc '7200000' pkg/gateway/skills_download_test.go` → **1**；`grep -Fc 'request body too large' pkg/gateway/files_write_test.go` → **2**、`grep -Fc 'request body too large' pkg/gateway/skills_download_test.go` → **2**（各一条「线缆超预算」+ 一条「尾随超预算」）。
- [ ] `grep -Fc 'io.LimitReader' pkg/gateway/files_write.go` → **0**；`grep -Fc 'trailing JSON content' pkg/gateway/files_write.go` → **1**；`grep -Fc 'request body too large' pkg/gateway/files_write.go` → **2**；`grep -Fc '6*workspaceFileMaxBytes' pkg/gateway/files_write.go` → **1**；`grep -Fc 'workspaceFileMaxBytes' pkg/gateway/files_write.go` → **5**（常量与读/写上限判定的既有 4 处 + 线缆预算 1 处，位置换了、条数没变）。
- [ ] `grep -Fc 'io.LimitReader' pkg/gateway/memories_api.go` → **1**（只剩 `:179` 那处 `io.ReadAll(io.LimitReader(...))`）；`grep -Fc 'trailing JSON content' pkg/gateway/memories_api.go` → **3**；`grep -Fc 'request body too large' pkg/gateway/memories_api.go` → **4**；`grep -Fc 'MaxBytesReader' pkg/gateway/memories_api.go` → **2**。
- [ ] `grep -Fc 'io.LimitReader' pkg/gateway/skills_download.go` → **0**；`grep -Fc 'trailing JSON content' pkg/gateway/skills_download.go` → **1**；`grep -Fc 'request body too large' pkg/gateway/skills_download.go` → **2**；`grep -Fc '6*workshopFileMaxBytes' pkg/gateway/skills_download.go` → **1**；`grep -Fc 'MaxBytesReader' pkg/gateway/skills_download.go` → **3**（既有 `:333`/`:521` 两处上传路径 + 本计划新增 1 处）；`grep -Fc 'workshopFileMaxBytes' pkg/gateway/skills_download.go` → **5**（注释、常量、读上限、线缆预算、内容上限，条数与基线相同）。
- [ ] 焦点测试（workspace 写）：`-run` 见 Commands 代码块 A，`grep -c '^--- PASS:'` = **2**、`grep -c '^--- FAIL:'` = **0**、`no tests to run` 为 0、命令 exit 0。
- [ ] 焦点测试（memories 批删）：`-run` 见 Commands 代码块 B，`grep -c '^--- PASS:'` = **1**、`no tests to run` 为 0、命令 exit 0。
- [ ] 焦点测试（技能文件写）：`-run` 见 Commands 代码块 C，`grep -c '^--- PASS:'` = **2**、`grep -c '^--- FAIL:'` = **0**、`no tests to run` 为 0、命令 exit 0。
- [ ] 同族回归：`-run '^TestWorkspaceFile|^TestMemoriesFilesDelete|^TestWorkshopSkillFile'`，`grep -c '^--- PASS:'` = **14**、`grep -c '^--- FAIL:'` = **0**、`no tests to run` 为 0、命令 exit 0。
- [ ] `go test -tags fts5 ./pkg/gateway -count=1` → `ok`；`go test -tags fts5 ./pkg/architecture -count=1` → `ok`；`go vet -tags fts5 ./pkg/gateway` exit 0 无输出；`gofmt -l pkg/gateway/files_write.go pkg/gateway/files_write_test.go pkg/gateway/memories_api.go pkg/gateway/memories_api_test.go pkg/gateway/skills_download.go pkg/gateway/skills_download_test.go` 无输出。
- [ ] 未改 610/620 已定稿的段：`grep -Fc '6*memory.MemoryFileMaxBytes' pkg/gateway/memories_api.go` → **1**；`grep -Fc 'content exceeds the 2 MiB write limit' pkg/gateway/memories_api.go` → **2**；`grep -Fc 'feature_enabled is required when thread_id is given' pkg/gateway/memories_api.go` → **1**（三个数字与基线完全相同）；`git diff -U0 -- pkg/gateway/memories_api.go | grep -c '^-[^-]'` → **1**（唯一被删的行是 `io.LimitReader(r.Body, 1<<16)` 那条 `if`；紧随其后的 `http.Error(w, err.Error(), ...)` 与 `return` 在新块里原样复用，diff 会当成公共行对齐）。
- [ ] 技能写 handler 的其它步骤一字未改：`git diff -U0 -- pkg/gateway/skills_download.go | grep -c '^-[^-]'` → **1**（唯一被删的行是 `io.LimitReader(r.Body, workshopFileMaxBytes+(1<<16))` 那条 `if`）；`grep -Fc 'const workshopFileMaxBytes = 1 << 20' pkg/gateway/skills_download.go` → **1**；`grep -Fc 'content exceeds the 1 MiB write limit' pkg/gateway/skills_download.go` → **1**。
- [ ] 未改常量与路由：`git status --porcelain -- pkg/gateway/api_routes.go pkg/memory/files.go` → 空输出；`grep -Fc 'const workspaceFileMaxBytes = 1 << 20' pkg/gateway/files_write.go` → **1**。

## STOP conditions

1. Step 0 的锚点/摘录与 `Current state` 不符（内容漂移，不是行号移动），或任一条计数与 Step 0 的期望不符（`^func TestWorkspaceFile` 不是 6、`^func TestMemories` 不是 28、`^func TestWorkshopSkillFile` 不是 2、三条 `io.LimitReader(r.Body, …)` 不是各 1 行等）。
2. 前置计划契约符号缺失：`workspaceFileMaxBytes`、`workshopFileMaxBytes`、`handleWorkspaceFileWrite`、`handleMemoriesFilesDelete`、`handleSkillFileWriteWith`、`memory.MemoryDeleteMaxPath`、`workspaceWriteServer`、`writeReq`、`memoriesFilesServer`、`writeMemoryFile`、`memoriesFilesDelete`、`workshopServer`、`withNamedParam` 中任何一个在目标文件/测试文件里找不到（说明基线被人改过）。
3. 完成本计划必须改 Out of scope 文件（例如为了继续穷举同族站点去动 `pkg/gateway/api_extra_workspace.go`、`api_extra_projects.go`、`host_dirs.go`、`subagents_api.go`，或为了通过测试去改 `pkg/memory/**`、`api_routes.go`、610/620 已定稿的段、`skills_download.go` 里技能写以外的 handler）——停下报告，不要偷偷改。
4. 架构门禁（`fanOutBudgets`/分层/SQL 快照/schema 迁移）或任何仓库守卫要求超出本计划契约（本计划不涉及 SQL 与状态库结构；若为此要你加迁移、改快照或改路由，停下）。
5. 同一 Verify 命令修一次后第二次仍失败 → 停止并附两次完整输出。
6. 回归失败点落在非本计划改动的 peer 文件上（例如别人正在改的 `pkg/tui/*`、`pkg/memory/recall.go`、`frontend/src/lib/memoryRecall.ts`）→ 原样上报，不修、不回退、不绕过。

## Maintenance notes

- **同族三站点收口完毕（主控裁决：既有缺陷必须立项/同族穷举）**：本计划收口「**1 MiB 级内容上限这一族**」（内容上限被加到线缆字节上 + 无尾随检查）的**全部三个站点**（`PUT /api/workspace/file`、`PUT /api/skills/{name}/file`、`POST /api/memories/files/delete`），加 610 已收口的 `PUT /api/memories/file` 共四处——这一族清零。**不声称** `pkg/gateway` 的请求体读取整体干净（见下一条与 Owner decisions 8）。
- **仍然只剩「单次 `Decode`、无尾随检查」的配置型 handler**（不在本计划 In scope，附实测计数）：非测试代码里 `json.NewDecoder(io.LimitReader(r.Body…` **23** 处（`api_extra_approvals.go:1517`、`api_extra_lsp.go:380`、`api_extra_projects.go:307/398/468/714/982`、`api_extra_sessions.go:95/250/702`、`api_extra_workspace.go:472/544`、`host_dirs.go:197/276`、`mcp_oauth_api.go:639/834/891`、`mcp_write_api.go:142`、`project_dirs.go:168`、`subagents_api.go:676`、`skills_download.go:333` 的上传批量体，加本计划收口的 3 处与 610 收口的 1 处），以及连限都没有的 `json.NewDecoder(r.Body)` **34** 处。它们的 body 只装小配置对象（没有 1 MiB 内容、也没有 6:1 转义放大），所以 F15 不适用；但 F16（尾随文档被静默丢弃）在这一族里同样存在。建议后续用一个 gateway 级共享 decoder（`decodeOneJSONBody(w, r, limit, into)`，统一 `MaxBytesReader` + 尾随 `io.EOF` + `request body too large` / `trailing JSON content` 两句文案）一次性收口；`pkg/gateway` 里已有的同类形状还有 `handleMemoriesSettings`、`decodePrimaryAgentBody`（`agents_api.go:557`）、`handleWebSessionCreate`（`controlplane.go:582`）。这些都要改本计划 In scope 之外的共享/peer 文件，本计划不扩。
- **非功能面**：
  - 延迟/资源：workspace 写与技能写的线缆上限各自从 `1 MiB + 64 KiB` 放到 `6×1 MiB + 64 KiB`（6,356,992 字节）——这是为 6:1 最坏转义算出的硬上限，且改用 `http.MaxBytesReader` 后超限即停止读取并回 413（比 `io.LimitReader` 先截断再当坏 JSON 更早、更省内存）；单请求线缆峰值上限仍是 6.36 MB。批删的线缆上限**不变**（`1<<16`），只多一次 `Decode`（读到 `io.EOF` 即返回，成本是常量）。
  - 健壮性：三条路径都是「先读完再动状态」，尾随与超预算在写入任何文件内容之前拒绝——**拒绝时不会写入任何文件内容**；技能写仍可能由 `workshopSkillDir(forWrite=true)`（`skills_download.go:826` 在解码前调用 → `EnsureDraft`）建出空草稿目录（既有行为，非本计划引入），两个新测试只断言内容文件不落盘（`require.NoFileExists`）。没有新增等待、锁、goroutine 或后台任务，`r.Context()` 用法未变。
  - 跨平台：`http.MaxBytesReader` 与 `io.EOF` 语义在三种 OS 上一致；本计划不新增路径比较逻辑。测试里的中文内容为 UTF-8 字面量，Windows 上同样有效。
  - 用户可见文案：新增的 `request body too large` / `trailing JSON content` 与 610 逐字一致（英文短句、无中点、不暴露内部字段或 JSON 片段），UI 侧不需要新翻译键。
- **刻意延后**：`workspaceFileMaxBytes`、`workshopFileMaxBytes` 与 `MemoryFileMaxBytes` 的**数值**不动（本次只修「上限加错位置」）；README/文档不提这几处 handler 的行为细节，故不随本计划改。另有**三处同族缺陷只上报、不改**（主控未裁定扩 scope；详见 Owner decisions 8）：(a) `pkg/gateway/memories_api.go:179-191` 的 `handleMemoriesReset`——`io.ReadAll(io.LimitReader(r.Body, 64<<10))` + 单次 `Decode`，超限静默截断成 `400 unexpected EOF`、尾随 JSON 静默丢弃（与批删同型，就在本计划 In scope 文件里，记 F16 同族）；(b) `pkg/gateway/btw_api.go:24-29,84-99`——`sideQuestionMaxBytes = 16<<10` 对 `sideQuestionBodyLimit = 64<<10` 只有 4×，Go 客户端把 11,000 字节 `<`-文本编码成 ≈66,000 线缆字节 > 65,536 → `request body is not a JSON object: http: request body too large`；(c) `pkg/gateway/processes_api.go:26-31,165-182`——`processStopReasonLimit = 4<<10` 对 `processStopBodyLimit = 8<<10` 只有 2×，1,365 个「中」经 `json.dumps` = 8,204 > 8,192 被拒。三处都建议随「gateway 级共享 decoder」那一步一起修。
- **回滚**：六个文件同一提交，`git revert <sha>` 即回滚；无数据迁移、无持久格式变更，回滚后无残留状态（被拒的请求从未写盘）。
- **reviewer 必查点**：① 三处首个 `Decode` 与尾随 `Decode` 都判了 `*http.MaxBytesError`（漏第二条会把超大尾随误报成 400）；② 三处内容上限判定仍在解码之后、文案未变；③ `io.LimitReader` 在 `files_write.go` 与 `skills_download.go` 归零后 `io` 仍有使用者（`files_write.go:500/502` 的 `io.ReadFull`/`io.SeekStart`、`skills_download.go:275/541` 的 `io.Copy`/`io.ReadAll`），import 不需要改；④ 批删预算没有被悄悄放大；⑤ 技能写的草稿落点（`<root>/.drafts/<name>`）与 built-in 只读 403 未被顺手动过。

## 评审记录

### 起草 dry-run 自验（作者实跑）

- **基线树与副本**：公共基线 `/private/tmp/memory-plans-gen/base/post-633`（= `7d193fea` + 605–633 全部最终块）。专属副本都在 `/tmp` 内（`a638` 做 workspace/批删基线复现、`a638x` 做技能写基线复现、`a638R` 做红态、`a638G` 做绿态与 mutation），用 `python3 /tmp/memory-plans-gen/mktree.py <树> --from-tree /private/tmp/memory-plans-gen/base/post-633 --go` 建；跑完全部副本都已删除。
- **基线复现（探针）**：在基线副本里放临时探针 `pkg/gateway/zz_probe638_test.go` 与 `pkg/gateway/zz_probe638s_test.go`（**已删，不进计划、不进仓库**），`go test -tags fts5 ./pkg/gateway -count=1 -v -run TestProbe638` 的原文见 `Root cause and evidence` 三节，与本节 Step 1 的红态预期一一对应。
- **红态验证（`--upto-block 3`）**：干净副本 `a638R`（CR638-01 修订后在 `a638v2R` 重跑，数字不变），`python3 /tmp/memory-plans-gen/replay.py --plan plans/638-gateway-file-write-delete-family.md --tree <a638R> --upto-block 3` → `OK …: edits=3 new_files=0 files=pkg/gateway/files_write_test.go,pkg/gateway/memories_api_test.go,pkg/gateway/skills_download_test.go`（只回放 3 个测试块，无生产块）；`go test -tags fts5 ./pkg/gateway -count=1 -v -run '^TestWorkspaceFile|^TestMemoriesFilesDelete|^TestWorkshopSkillFile'` → **exit=1，`--- PASS:` 9，`--- FAIL:` 5，`build failed` 0，`no tests to run` 0**，五条失败原文（`Error: Not equal`）：
  - `TestWorkspaceFileWriteAcceptsEscapedNonASCIIContent`：`expected: 200` / `actual  : 400`，`Messages: unexpected EOF`
  - `TestWorkspaceFileWriteRefusesTrailingJSON`：`expected: 400` / `actual  : 200`，`Messages: {"path":"notes/two.md","content":"first"}{"path":"notes/two.md","content":"second"}`
  - `TestMemoriesFilesDeleteRefusesTrailingAndOversizedBody`：`expected: 400` / `actual  : 200`，`Messages: {"paths":["notes/one.md"]}{"paths":[]}`
  - `TestWorkshopSkillFileWriteAcceptsEscapedNonASCIIContent`：`expected: 200` / `actual  : 400`，`Messages: unexpected EOF`
  - `TestWorkshopSkillFileWriteRefusesTrailingJSON`：`expected: 400` / `actual  : 200`，`Messages: {"content":"first"}{"content":"second"}`
  - 9 个 PASS 是基线即绿的 6 条 workspace 文件接口用例 + `TestMemoriesFilesDeleteRefusesCoreAndEscapes` + `TestWorkshopSkillFilesListReadAndWrite` + `TestWorkshopSkillFileGuards`（与 Step 1 的预期一致；三条测试块互不干扰，旧红不因新块消失）。
- **绿态验证（全量 6 块）**：干净副本 `a638G`（CR638-01 修订后在 `a638v2G` 重跑：焦点 A 2 / B 1 / C 2、同族 D **14** PASS / 0 FAIL、`gofmt -l` 空、`./pkg/gateway` ok 15.311s、`./pkg/architecture` ok 2.651s、`go vet` exit 0——加入两组 413 断言后计数与结果均未变），`replay.py --plan … --tree <a638G>` → `OK …: edits=6 new_files=0 files=pkg/gateway/files_write.go,pkg/gateway/files_write_test.go,pkg/gateway/memories_api.go,pkg/gateway/memories_api_test.go,pkg/gateway/skills_download.go,pkg/gateway/skills_download_test.go`（目标文件恰为六个 In scope 文件）；`gofmt -l` 对这六个文件无输出；结果：
  - 焦点 A（workspace 写）→ exit 0，`--- PASS:` **2**，`--- FAIL:` 0，`no tests to run` 0。
  - 焦点 B（memories 批删）→ exit 0，`--- PASS:` **1**，`--- FAIL:` 0，`no tests to run` 0。
  - 焦点 C（技能文件写）→ exit 0，`--- PASS:` **2**，`--- FAIL:` 0，`no tests to run` 0。
  - 同族 D（`^TestWorkspaceFile|^TestMemoriesFilesDelete|^TestWorkshopSkillFile`）→ exit 0，`--- PASS:` **14**，`--- FAIL:` 0，`no tests to run` 0（14 条名字逐个出现在 `--- PASS:` 行里；焦点 A/B/C 的 5 条新用例也在其中）。
  - `go test -tags fts5 ./pkg/gateway -count=1` → `ok …/pkg/gateway 17.912s`；`go test -tags fts5 ./pkg/architecture -count=1` → `ok …/pkg/architecture 3.398s`（SQL 快照未变）；`go vet -tags fts5 ./pkg/gateway` → exit 0，无输出。
  - Done criteria 里全部 grep 计数在 `a638G` 上逐条实跑并等于计划写的数字（`^func TestWorkspaceFile`=8、`^func TestMemories`=29、`^func TestMemoriesFilesDelete`=2、`^func TestWorkshopSkillFile`=4、`^func Test`(skills_download_test)=18、三组新函数精确模式 2/1/2、`files_write.go` 的 `io.LimitReader`=0 / `trailing JSON content`=1 / `request body too large`=2 / `6*workspaceFileMaxBytes`=1 / `workspaceFileMaxBytes`=5、`memories_api.go` 的 `io.LimitReader`=1 / `trailing JSON content`=3 / `request body too large`=4 / `MaxBytesReader`=2、`skills_download.go` 的 `io.LimitReader`=0 / `trailing JSON content`=1 / `request body too large`=2 / `6*workshopFileMaxBytes`=1 / `MaxBytesReader`=3 / `workshopFileMaxBytes`=5、610/620 段 `6*memory.MemoryFileMaxBytes`=1 / `content exceeds the 2 MiB write limit`=2 / `feature_enabled is required when thread_id is given`=1）。
  - 三个生产文件的「被删行」计数（副本非 git 仓，用 `diff -u base <green> | grep -c '^-[^-]'` 代替 `git diff -U0`，同一种 myers 对齐）：`files_write.go` = **1**、`memories_api.go` = **1**、`skills_download.go` = **1**，删掉的都只有那条 `io.LimitReader` 的 `if` 行；三个测试文件均 **0**（纯追加）。
- **反证（mutation）**：在绿态副本 `a638G` 上故意改坏 5 处（三站点各覆盖），跑定向测试、跑完立即从备份恢复（每次 `diff -q` 确认已还原，最后复跑同族 D 仍 14 PASS / 0 FAIL）：
  1. `files_write.go` 的线缆预算 `int64(6*workspaceFileMaxBytes + (1 << 16))` 改回 `int64(workspaceFileMaxBytes + (1 << 16))`（旧预算）→ `TestWorkspaceFileWriteAcceptsEscapedNonASCIIContent` **FAIL**（`expected: 200` / `actual  : 413`，`Messages: request body too large`），同命令的 `TestWorkspaceFileWriteRefusesTrailingJSON` 仍 PASS。
  2. 删掉 `memories_api.go` 批删里第二次 `decoder.Decode(&trailing)` 整段（保留 `MaxBytesReader`）→ `TestMemoriesFilesDeleteRefusesTrailingAndOversizedBody` **FAIL**（`expected: 400` / `actual  : 200`，`Messages: {"paths":["notes/one.md"]}{"paths":[]}`）。
  3. 批删的 `http.MaxBytesReader(w, r.Body, 1<<16)` 改回 `io.LimitReader(r.Body, 1<<16)`（保留尾随检查）→ 同一用例 **FAIL**（`expected: 413` / `actual  : 400`，`Messages: unexpected EOF`）。
  4. 删掉 `skills_download.go` 技能写里第二次 `decoder.Decode(&trailing)` 整段（保留 6× 预算）→ `TestWorkshopSkillFileWriteRefusesTrailingJSON` **FAIL**（`expected: 400` / `actual  : 200`，`Messages: {"content":"first"}{"content":"second"}`），同命令的 `TestWorkshopSkillFileWriteAcceptsEscapedNonASCIIContent` 仍 PASS。
  5. `skills_download.go` 的线缆预算 `int64(6*workshopFileMaxBytes + (1 << 16))` 改回 `int64(workshopFileMaxBytes + (1 << 16))` → `TestWorkshopSkillFileWriteAcceptsEscapedNonASCIIContent` **FAIL**（`expected: 200` / `actual  : 413`，`Messages: request body too large`）；再把该站点的 `http.MaxBytesReader(w, r.Body, limit)` 换回 `io.LimitReader(r.Body, limit)`（保留 6× 预算与尾随检查）→ 同一用例 **FAIL**（`expected: 413` / `actual  : 400`，`Messages: unexpected EOF`，来自那条 6.6 MB 线缆的「超预算应为 413」断言）。
- **测试片段三问自检**：① helper 签名实读——`workspaceWriteServer(t) (*Server, string)`（`files_write_test.go:184`）、`writeReq(t, method, url, body) *http.Request`（`:208`）、`memoriesFilesServer(t) (*Server, memory.Root, memory.Root, string)`（`memories_api_test.go:371`）、`writeMemoryFile(t, root, rel, content, modTime) string`（`:400`）、`memoriesFilesDelete(t, s, path, body) *httptest.ResponseRecorder`（`:433`）、`workshopServer(t) (*Server, string, string)`（`skills_download_test.go:330`）、`withNamedParam(r, name, value) *http.Request`（`agents_api_test.go:357`）；三个测试文件的新用例只用各自已 import 的包（`httptest`/`http`/`os`/`filepath`/`strings`/`time`/`json`/`memory`/`require`），**无新增 import**；② fake/触发前置——没有 fake：真 sqlite（`state.OpenStateForTest`）、真 `Server`、真磁盘根/真记忆根/真技能草稿目录，会话 `S1` 由 `projects.BindSession` 真绑定，技能由 `workshopServer` 真建（agent 层可写 + built-in 只读），`writeMemoryFile`/写接口真的落盘所以「拒绝时文件仍在」「成功时文件真被删/真落草稿」都是磁盘事实而不是 mock 计数，路由参数用 `withNamedParam(req, "name", "workshop-skill")` 真走 `ParamsFromContext`；③ mount/stub 默认值——Go 侧无 stub，`workspaceWriteServer` 预置的 `notes/seed.md`、`workshopServer` 预置的 `SKILL.md`/`evals/evals.json` 都不会被新用例的路径（`notes/zh.md`、`notes/small.md`、`notes/two.md`、`notes/one.md`、`notes/zh.md`/`notes/small.md`/`trail.md`）撞上，`writeReq` 会转义非 ASCII 的事实已被新用例绕开（凡固定线缆字节处一律手写 `strings.NewReader`）。
- **未跑及原因**：`go test ./...` 全仓全量（耗时超单条 3 分钟上限，按规则只跑受影响包 `./pkg/gateway` 与 `./pkg/architecture`）；Windows/Linux 真机（只在 macOS 上跑；本改动只用 `http.MaxBytesReader`/`io.EOF`，无平台相关逻辑）；真实浏览器/前端会话（本计划不触及前端与 UI 文案，新增文案是 gateway 内部错误串，不新增界面文案）；技能面板的前端渲染（`handleSkillFileWriteWith` 只改请求体读取，响应形状未变）。

### 补充：同族第三站点（技能文件写）并入本计划（主控裁决扩 scope）

- **裁决**：主控机械核查通过后按 owner「既有缺陷必须立项/同族穷举」口径裁定——本计划 Maintenance notes 里上报的同族第三站点 `pkg/gateway/skills_download.go` 的 `handleSkillFileWriteWith`（`json.NewDecoder(io.LimitReader(r.Body, workshopFileMaxBytes+(1<<16))).Decode(&body)` + 无尾随检查）**必须纳入本计划一并修复**，不能留作后续。
- **扩 scope 与改写**：In scope 由 4 文件扩为 **6 文件**（+ `pkg/gateway/skills_download.go`、`pkg/gateway/skills_download_test.go`，主控已点名）；Owner decisions 新增第 7 条（同族第三站点同一修法、`limit := int64(6*workshopFileMaxBytes + (1 << 16))`）与第 8 条（同族穷举边界附实测计数）；Header 的 drift check、`## Scope`/Out of scope、`## Current state`（新增 `handleSkillFileWriteWith` 与 `skills_download_test.go` 实读摘录）、`## Root cause and evidence`（新增第三站点因果链 + 探针原文 + 三站点清单表）、`## Test plan`、`## Done criteria`、`## STOP conditions`、`## Maintenance notes` 全部同步；`## Status` 的 Risk/Effort 措辞从「两个/一个 handler」改为「三个 handler」。
- **块序与 K 重算**：新测试块插入测试区末尾（第 3 块），新生产块排在生产区末尾（第 6 块）。`replay.py --list-blocks` → **6 块**（`1` files_write_test.go、`2` memories_api_test.go、`3` skills_download_test.go、`4` files_write.go、`5` memories_api.go、`6` skills_download.go）；测试块 1..3 连续在前 → **K_red = 3**（`--upto-block 3` 严格等于「只加测试、未加生产」）；**K_total = 6**。Step 累计块数同步为 Step 1 = 3、Step 2 = 4、Step 3 = 5、Step 4 = 6；Commands 表新增代码块 C（技能写焦点）并把原「同族回归」改为代码块 D（三族 14 条）。
- **基线复现（新站点）**：临时探针 `pkg/gateway/zz_probe638s_test.go`（`-run TestProbe638SkillWrite`，已删）实测：`wire=1800014 decoded=900000 limit=1114112` → `status=400 body="unexpected EOF"` 且草稿未落盘；三种尾随 → 各 `status=200` 且 `path=trail.md` 真的写进草稿；尾随换行 → `200`；解码后超 1 MiB → `413 content exceeds the 1 MiB write limit`。原文见 `Root cause and evidence` 的第三站点小节。
- **红态（干净副本 `a638R`，`--upto-block 3`）**：`edits=3 new_files=0 files=pkg/gateway/files_write_test.go,pkg/gateway/memories_api_test.go,pkg/gateway/skills_download_test.go`；`go test … -run '^TestWorkspaceFile|^TestMemoriesFilesDelete|^TestWorkshopSkillFile'` → **exit=1，`--- PASS:` 9，`--- FAIL:` 5**（`build failed` 0、`no tests to run` 0）：原有 3 条红一条不少，新增的 2 条（`TestWorkshopSkillFileWriteAcceptsEscapedNonASCIIContent` `expected: 200 / actual: 400 / Messages: unexpected EOF`、`TestWorkshopSkillFileWriteRefusesTrailingJSON` `expected: 400 / actual: 200 / Messages: {"content":"first"}{"content":"second"}`）同时红。
- **绿态（干净副本 `a638G`，全量 6 块）**：`edits=6`，六个 In scope 文件；gofmt 空；焦点 A=2 / B=1 / C=2 PASS，同族 D=14 PASS / 0 FAIL；`./pkg/gateway` ok（17.912s）、`./pkg/architecture` ok（3.398s）、`go vet ./pkg/gateway` exit 0。
- **mutation（新站点）**：删技能写尾随检查 → `TestWorkshopSkillFileWriteRefusesTrailingJSON` FAIL（`expected: 400` / `actual: 200`）；预算改回 1× → `TestWorkshopSkillFileWriteAcceptsEscapedNonASCIIContent` FAIL（`expected: 200` / `actual: 413`）；`MaxBytesReader` 换回 `io.LimitReader` → 同一用例 FAIL（`expected: 413` / `actual: 400`，`unexpected EOF`）。三次都已恢复（`diff -q` 确认），恢复后同族 D 复跑 14 PASS / 0 FAIL。
- **是否还需继续扩 scope**：`pkg/gateway` 里「1 MiB 级内容上限加在线缆字节上」这一族经本计划后清零（三处 + 610 的一处）；其余只剩配置型 handler 的「无尾随检查」（实测 `io.LimitReader(...).Decode` 23 处、裸 `Decode(r.Body)` 34 处，非测试），已按主控口径写成 Owner decisions 8 + Maintenance notes 的后续计划建议，本计划不扩。

### 修订记录（第 1 轮评审后）

第 1 轮冷读评审 **VERDICT: APPROVE**，无 BLOCKER/MAJOR，5 条 MINOR 全部已改。本轮只改本计划文件（主仓源码/测试未动），验证仍在 `/tmp` 新树进行（`a638v2R` 红态、`a638v2G` 绿态与 mutation），跑完已删。

- **CR638-01（尾随 `Decode` 的 413 分支无测试钉住）**：评审在绿树删掉 `files_write.go` 尾随 `decoder.Decode(&trailing)` 里的 `errors.As` 分支后相关测试仍全 PASS。改法：① 块 1 的 `TestWorkspaceFileWriteRefusesTrailingJSON` 末尾（尾随换行那条之后）追加一组断言——先 `os.Remove(notes/two.md)`，再发 `{"path":"notes/two.md","content":"kept"}` + `strings.Repeat(" ", 7200000)` + `{}`（线缆 7,200,042 > 6,356,992）→ `require.Equal(t, http.StatusRequestEntityTooLarge, rec.Code, …)` + `require.Contains(…, "request body too large")` + `require.NoFileExists(notes/two.md)`；② 块 3 的 `TestWorkshopSkillFileWriteRefusesTrailingJSON` 同型追加一组（先 `os.Remove(draft/trail.md)`，同样 7.2 MB 空白 + `{}` → `413` + `request body too large` + 草稿里没有 `trail.md`）。两个测试文件都已 import `strings` 与 `os`（`files_write_test.go:3-20`、`skills_download_test.go:3-21`），**无需改 import 块**。红/绿实跑：红态（`--upto-block 3`，`a638v2R`）**PASS 9 / FAIL 5**（与修改前相同——新断言排在前面三种尾随断言之后，红态被前面的失败挡住，五条失败原文与 Step 1 列出的逐字一致）；绿态（全量 6 块，`a638v2G`）焦点 A **2** / B **1** / C **2** PASS、同族 D **14** PASS / 0 FAIL、`gofmt -l` 空、`./pkg/gateway` `ok 15.311s`、`./pkg/architecture` `ok 2.651s`、`go vet` exit 0。**新 mutation（两组）**：删 `files_write.go` 尾随 `Decode` 的 `errors.As` 分支（保留 `trailing JSON content` 400）→ `TestWorkspaceFileWriteRefusesTrailingJSON` **FAIL**（`expected: 413` / `actual  : 400`，`Messages: trailing JSON content`），同命令的 `TestWorkspaceFileWriteAcceptsEscapedNonASCIIContent` 仍 PASS；删 `skills_download.go` 同型分支 → `TestWorkshopSkillFileWriteRefusesTrailingJSON` **FAIL**（`expected: 413` / `actual  : 400`，`Messages: trailing JSON content`）。两次都从备份恢复（`diff -q` 确认），恢复后同族 D 复跑 14 PASS。Done criteria 新增一条钉住这两组断言存在（`7200000` 各 1 处、`request body too large` 各 2 处，实测 `1/1/2/2`）；`^func Test*` 等既有计数未变（新断言都在既有测试函数内部）。
- **CR638-02（Why this matters 阈值算术）**：「约 350 KB」已删，换成按旧线缆预算 **1,114,112 字节** 算出的实测阈值——CJK 转义 `\uXXXX`（2:1）下解码内容 **> 557,056 字节（≈544 KB）** 触发；6:1 最坏转义（Go `json.Marshal` 把 `<`、`>`、`&` 写成 `\u003c`）下 **> 185,685 字节（≈181 KB）** 触发；并写明 350 KB 中文 ≈700 KB 线缆 < 1,114,112，**今天是通过的**（与 300k 中文 = 900,000 字节的探针一致）。用户故事改成「**任何会转义 `\uXXXX` 或会做 HTML 转义的 API 客户端**（Python `json.dumps` 默认 `ensure_ascii=True`、带 HTML 转义的 Go 调用方）」，并注明浏览器工作台 `JSON.stringify` 发裸 UTF-8（`frontend/src/lib/api.ts` 的 `workspaceWrite`，基线 `:4347-4352`）不会触发——结论收成「这条接口把最坏转义长度当成拒绝依据，替合法内容答 400」；技能写那一段也补上「同一条阈值（CJK 2:1 下 > ≈544 KB）」。
- **CR638-03（同族穷举措辞过头 + 漏三处）**：Owner decisions 8 与 Maintenance notes 的「清零」收窄为「**1 MiB 级内容上限这一族清零**（三处 + 610 一处）」，并明确「**不声称** `pkg/gateway` 的请求体读取整体干净」；补上三条只上报不改的同族缺陷：(a) `pkg/gateway/memories_api.go:179-191` 的 `handleMemoriesReset`（`io.ReadAll(io.LimitReader(r.Body, 64<<10))` + 单次 `Decode` → 超限静默截断成 400 `unexpected EOF`、尾随 JSON 静默丢弃；就在本计划 In scope 文件里、与批删 `:530` 同型，记 F16 同族）；(b) `pkg/gateway/btw_api.go:24-29,84-99`（`sideQuestionMaxBytes = 16<<10` 对 `sideQuestionBodyLimit = 64<<10` 只 4×，Go 客户端把 11,000 字节 `<`-文本编码成 ≈66,000 线缆 > 65,536 → `request body is not a JSON object: http: request body too large`）；(c) `pkg/gateway/processes_api.go:26-31,165-182`（`processStopReasonLimit = 4<<10` 对 `processStopBodyLimit = 8<<10` 只 2×，1,365 个「中」经 `json.dumps` = 8,204 > 8,192 被拒）。三处均**不改代码、不扩 scope**，建议随「gateway 级共享 decoder」那一步一起修。（三处结论作者已在基线树逐行读码核对：`memories_api.go:179/184-191`、`btw_api.go:26/28/84/89/98`、`processes_api.go:29/31/165/170/179`。）
- **CR638-04（健壮性描述过头）**：Maintenance notes 非功能·健壮性收窄为「**拒绝时不会写入任何文件内容**；技能写仍可能由 `workshopSkillDir(forWrite=true)`（`skills_download.go:826` 在解码前调用 → `EnsureDraft`）建出空草稿目录（既有行为，非本计划引入），两个新测试只断言内容文件不落盘」。
- **CR638-05（引用命令不可复现）**：Root cause「竞争解释与排除」第 2 条里的 `skills/:name/file` 改成 `skills.Put("/:name/file"`；实测 `grep -n 'files/delete\|workspace.Put("/file"\|skills.Put("/:name/file"' pkg/gateway/api_routes.go` 在基线恰好命中 **3 行**（`:63`、`:121`、`:152`），计划里把这三行与计数写明。
- **块数/K 未变**：修订只改了块 1 与块 3 的 Replace 文本（未增删块），`replay.py --list-blocks` 仍是 **6 块**，**K_red = 3**、**K_total = 6**；Step 1 的累计块数说明与红态期望（9 PASS / 5 FAIL）也已同步。
- **修订后复核（作者自查）**：`python3 /tmp/memory-plans-gen/check_plan.py … --red-prefix 3 --min-pass 14` → `ok=true`、`errors: []`、`warnings: []`、`block_count: 6`、`untouched_scope: []`；red 5 fails（无 `build failed` / 无 `no tests to run`）、green 14 pass。临时树 `a638v2R` / `a638v2G` / `cp638` 均已删除；未跑 `go clean -cache`；主仓只多本计划文件。

### 第 1 轮修订 focused 闭环（同一评审员，qkey/deepseek-flash@max）

评审结论：**APPROVE**，CR638-01..05 全部 CLOSED（评审独立在 `/tmp/r638v2*` 建树复跑，跑完已删）：

- **CR638-01 CLOSED**：块 1（files_write_test.go）与块 3（skills_download_test.go）在尾随换行用例后各加一组断言：先 `os.Remove` 紧邻上一条写出的文件，再发首文档 + `strings.Repeat(" ", 7200000)` + `{}`（实测线缆 workspace 7,200,042 / skills 7,200,020，均 > 预算 6*1MiB+64KiB = 6,356,992，首 Decode 必成功、MaxBytesError 落在尾随 Decode）→ 413 + `request body too large` + `NoFileExists`。评审独立 mutation：删 workspace 尾随 `errors.As` → `TestWorkspaceFileWriteRefusesTrailingJSON` FAIL（`expected: 413 / actual: 400`，`trailing JSON content`），删 skills 同型分支 → `TestWorkshopSkillFileWriteRefusesTrailingJSON` 同文本 FAIL；还原后 14 PASS。红态 `--upto-block 3` 仍 PASS 9 / FAIL 5（五条失败原文不变）。
- **CR638-02 CLOSED**：Why this matters 阈值改为实测（CJK 2:1 解码 > 557,056 B ≈544 KB；6:1 最坏 > 185,685 B ≈181 KB；350 KB 中文 ≈700 KB 线缆今天通过）；用户故事改为会转义 API 客户端（Python `json.dumps`、Go HTML 转义），浏览器 `JSON.stringify` 裸 UTF-8（`api.ts:4347-4352`）不触发。
- **CR638-03 CLOSED**：口径收窄为「1 MiB 级内容上限这一族清零（三处 + 610 一处）」+「不声称整个 `pkg/gateway` 请求体读取干净」，并补三条只上报不改（评审逐行核对源码）：(a) `memories_api.go:179-191` `handleMemoriesReset`（`io.ReadAll(io.LimitReader(r.Body, 64<<10))` + 单次 Decode，无尾随检查）；(b) `btw_api.go:24-29,84-99`（`sideQuestionMaxBytes=16<<10` 对 `sideQuestionBodyLimit=64<<10`）；(c) `processes_api.go:26-31,165-182`（`processStopReasonLimit=4<<10` 对 `processStopBodyLimit=8<<10`，1,365 个「中」json.dumps 8,204 > 8,192）。
- **CR638-04 CLOSED**：健壮性句收窄为「拒绝时不会写入任何文件内容；技能写仍可能由 `workshopSkillDir(forWrite=true)`（`skills_download.go:826` 解码前调用 → `EnsureDraft`）建出空草稿目录（既有行为），两个新测试只断言内容文件不落盘」。
- **CR638-05 CLOSED**：grep 模式改为 `files/delete\|workspace.Put("/file"\|skills.Put("/:name/file"`，基线实跑命中 3 行 `:63` / `:121` / `:152`。

评审复跑：6 块/K_red=3/K_total=6/目标 ⊆ 6 文件未变；红态 exit=1 PASS 9 / FAIL 5（原文逐字一致）；绿态同族 14 PASS / 0 FAIL、`./pkg/gateway` ok 15.651s、`./pkg/architecture` ok 2.693s、`go vet` exit 0、六文件 `gofmt` 空；Done criteria 新计数（`7200000` 各 1、`request body too large` 各 2）实跑一致；生产三文件被删行仍各 1 行。未跑（focused，未扩大）：全仓 `./...`、Windows/Linux、真实浏览器会话。

## 执行记录（2026-12-29）

- **评审**：**APPROVE**（0 修订轮）。焦点 A 2 PASS、B 1 PASS、C 2 PASS、同族 D 14 PASS，`pkg/gateway` `ok 14.735s`、`pkg/architecture` `ok 2.583s`；逐条 grep 门全中，含三个「只删一行」证据（`git diff -U0 | grep -c '^-[^-]'` 在三个生产文件各 1，即那条 `io.LimitReader(...)` 的 `if`）；`io.LimitReader` 在新改两处归 0、`memories_api.go` 仍 1（reset 那处留给 641）；610/620 定稿锚点与常量/路由未动。
- **执行者**：`qkey/DeepSeek-Flash@max`，worktree `.worktrees/exec-638-file-write-delete`，提交 `8a8a0567`（`fix(gateway): budget escaped file writes and refuse trailing request bodies`）。
- **收口**：ff-only 落 dev `8a8a0567`（未 push）；worktree/分支已删。
