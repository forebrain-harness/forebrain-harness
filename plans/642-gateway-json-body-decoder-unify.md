# Plan 642: 网关请求体 decoder 泛化一致性收口（共享 decode helper + 全部剩余裸/LimitReader JSON 解码站点）

- **Generated and delivered by**: qkey/deepseek-flash@max
- **Review rounds**: 1
- **Last review conclusion**: APPROVE (round 1 REVISE → 作者修订 → focused 闭环评审 APPROVE；CR642-01..03 全部 CLOSED)

> **Executor instructions**: 逐步执行，每条 Verify 跑完并确认预期结果再往下。遇到 STOP conditions 立刻停下报告，不得自行发挥。不改 `plans/README.md`，不改本计划文件（状态由 reviewer 维护）。本计划把 `pkg/gateway` 全部手写 JSON 请求体解码站点收敛到一个共享 decoder（新增 `pkg/gateway/json_body.go`）：post-641 基线实测 **19 个生产文件、54 处**裸 `json.NewDecoder(r.Body)` / `json.NewDecoder(io.LimitReader(r.Body, …))`，**外加同一批已在本计划 In scope 文件里的 5 处已带 `http.MaxBytesReader` 但缺尾随检查的手写 decoder（D 组，第 1 轮评审 CR642-01 纳入）与 610/638/641 已定稿的 5 处 `http.MaxBytesReader` + 双 `Decode`（C 组）**，合计 **64 处**统一到同一实现；契约统一为「一个 JSON 文档、尾随 → 400 `trailing JSON content`、超预算 → 413 `request body too large`、其余 parse 错误逐字保留各 handler 既有文案与响应形状」，C 组行为逐字不变。
>
> **Drift check (run first)**:
> `git status --porcelain -- pkg/gateway/agents_api.go pkg/gateway/agents_api_test.go pkg/gateway/api_extra_approvals.go pkg/gateway/api_extra_lsp.go pkg/gateway/api_extra_projects.go pkg/gateway/api_extra_sessions.go pkg/gateway/api_extra_settings.go pkg/gateway/api_extra_skills.go pkg/gateway/api_extra_subagents.go pkg/gateway/api_extra_workspace.go pkg/gateway/api_routes_test.go pkg/gateway/files_write.go pkg/gateway/host_dirs.go pkg/gateway/host_dirs_test.go pkg/gateway/mcp_oauth_api.go pkg/gateway/mcp_write_api.go pkg/gateway/memories_api.go pkg/gateway/mention.go pkg/gateway/project_dirs.go pkg/gateway/run_control.go pkg/gateway/skill_workshop.go pkg/gateway/subagents_api.go pkg/gateway/subagents_api_test.go`
> 在从 `7d193fea` 切出的干净 worktree 里应为**空输出**。再对照 `Current state` 逐段核对：`handleHostDirCreate` 的解码段、`decodePrimaryAgentBody` 全文、`handleWorkspaceWrite` 的 `limit := int64(6*workspaceFileMaxBytes + (1 << 16))` 段、`handleMemoriesSettings` 的解码段、`decodeMCPServerWrite` 全文、D 组的 `handleApprovalDefaultPut` / `handleBatchSandboxDefaultPut` / `handleSessionPreset` / `handleCronSettings` PUT / `handleInternalRunOp` 五段解码（`http.MaxBytesReader(w, r.Body, 4096)` ×4 与 `1<<20` ×1）、`api_routes_test.go` 的 `TestCronSettingsPutBoundsRequestBody` 段，以及 `pkg/architecture/cache_test.go` 的三处门禁摘录。允许行号移动，也允许**前置计划**（610、620、638、641 已合入基线树）在这些文件其它段带来的变化（例如 `memories_api.go` 已含 610/620/638/641 的四段 MaxBytesReader 代码、`files_write.go` 已含 638/641 的 `limit` 段、`btw_api.go`/`processes_api.go` 已有 641 的哨兵错误）。**本计划要改的代码块摘录与 `Current state` 内容不符（内容漂移，不是行号移动）→ `STOP 1`**；`Depends on` 的契约符号（`http.MaxBytesReader` + 双 `Decode` + `*http.MaxBytesError` 分类、`trailing JSON content`、`request body too large`、`6*X + (1<<16)` 公式）缺失 → `STOP 2`。

## Status

- **Priority**: P2
- **Effort**: L
- **Risk**: MED（一次改动 19 个生产文件、64 个解码站点（54 处裸/LimitReader + 5 处 C 组 + 5 处 D 组）的请求体读取与错误分类；每一处都只在「超预算」与「尾随文档」两个原本静默的行为上加拒绝，其它文案/状态码/响应形状逐字不变，且 `./pkg/gateway` 与 `./pkg/architecture` 全包可跑）
- **Depends on**: `plans/610-memories-reset-and-file-write-api.md`、`plans/620-memories-settings-atomic-contract.md`、`plans/638-gateway-file-write-delete-family.md`、`plans/641-gateway-body-read-family.md`（610 定稿「`http.MaxBytesReader` 线缆预算 + `*http.MaxBytesError` → 413 `request body too large` + 第二次 `Decode` 非 `io.EOF` → 400 `trailing JSON content`」；620 定稿「一个 JSON 文档且 nothing after」；638 把同一契约铺到三个写删接口并上报同族；641 收口 reset/side-question/process-stop 三处并钉下 `6*内容上限 + (1<<16)` 公式。本计划沿用这一整套公式、文案与状态码，把**剩余全部**手写 JSON 解码站点收进同一实现）
- **Category**: bug
- **Planned at**: commit `7d193fea`（dev，2026-12-28；基线树 `/private/tmp/memory-plans-gen/base/post-641` = w1-src + 605–633 全 29 份 + 634–641 全 8 份最终块，已含 610/620/638/641 修复）

## Owner decisions

owner 指令：网关其余配置型 handler 的泛化 decoder 一致性「本期必须立项解决」；638/641 的复盘已把「1 MiB 内容上限 + 线缆预算」和 3 处已证 body-read 缺陷修掉，本计划收口剩余全部站点。以下契约选择本批定死，执行器不得二选一：

1. **共享实现的落点与形状**：新建 `pkg/gateway/json_body.go`（配对测试 `pkg/gateway/json_body_test.go`），`pkg/gateway` 内**只此一处**解码请求体 JSON；两个文件都不新增任何 `pkg/...` 依赖（只用 stdlib：`encoding/json`、`errors`、`io`、`net/http`），因此 `pkg/architecture` 的 `fanOutBudgets["gateway"]`（current 19）与文件数不受影响；文件名 `json_body.go` / `json_body_test.go` 的 `_` 数为 1 / 2，满足 `TestFileNamesHaveAtMostTwoUnderscores`；`json_body_test.go` 声明测试函数且 `json_body.go` 在旁边，满足 `TestTestFilesCorrespondToProductionFiles`。
2. **函数签名（逐字）**：
   - `func decodeJSONBody(w http.ResponseWriter, r *http.Request, limit int64, dst any, opts ...jsonBodyOption) error`
   - `func jsonBodyStrict() jsonBodyOption`（等价于今天的 `DisallowUnknownFields()`）
   - `func jsonBodyAllowEmpty() jsonBodyOption`（首个 `Decode` 的 `io.EOF` 不算错误，`dst` 保持调用方声明的零值）
   - `func jsonBodyStatus(err error, fallback string) (status int, message string, classified bool)`
   - `func writeJSONBodyError(w http.ResponseWriter, err error, fallback string)`
   - 包级哨兵：`errJSONBodyTooLarge`（文本逐字 `request body too large`）、`errJSONTrailing`（文本逐字 `trailing JSON content`）；`limit` 用到的常量 `jsonBodyLimitSmall = 1 << 16`、`jsonBodyLimitDefault = 1 << 20`。
   - `decodeJSONBody` 内部固定用 `json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))`；首个 `Decode` 与尾随 `Decode` 的 `*http.MaxBytesError` 一律归成 `errJSONBodyTooLarge`；尾随 `Decode` 非 `io.EOF` 归成 `errJSONTrailing`；其它错误原样返回（`io.EOF` 在未给 `jsonBodyAllowEmpty()` 时原样返回）。
3. **`w` 可以为 nil**：`decodeMCPServerWrite(r)` 与 `decodeSubagentBody(r, out)` 的签名按 owner 要求**保留不变**（它们的 3 + 6 个调用点不动），因此这两个 helper 内部传 `nil`。`http.MaxBytesReader` 只在超预算时用 `w` 做一次 `requestTooLarge()` 类型断言提示服务器关连接，`nil` 接口断言为 false，读取与分类行为完全相同（已在基线 Go 1.26 的 `net/http/request.go` 源码核对）；这一句原样写进 `decodeJSONBody` 的 doc 注释。若执行器认为需要改这两个 helper 的签名，那是 **`STOP 3`**（超出本计划冻结的改动面）。
4. **限额表（定死，逐站点见 Steps 表）**：**今天已有 `io.LimitReader` / `MaxBytesReader` 的站点，数值一个字不改**（`1<<16` 写成 `jsonBodyLimitSmall`，`1<<20` 写成 `jsonBodyLimitDefault`，`6*X + (1<<16)` 的计算式与 `4096` 字面量原样保留）；**今天没有上限的 34 处补上统一默认**——只装 id/path/flag/switch 的 body 用 `jsonBodyLimitSmall`（64 KiB），装人打的文本/内容/整个配置节的 body 用 `jsonBodyLimitDefault`（1 MiB）。理由：今天能成功的请求，只要 body 不超过 64 KiB / 1 MiB 就**仍然成功**（两侧的边界见下一条），这两档都远大于真实载荷。
5. **空 body 语义（逐站点见 Steps 表）**：今天空 body 进 `Decode` 得到 `io.EOF` 并答 400 的站点，**仍然答 400 且文案不变**（helper 原样返回 `io.EOF`，`fallback == ""` 时就是 `EOF` 原文）；今天**允许**空 body 的两处（`handleActionsApprove`、`handleMemoriesReset`）用 `jsonBodyAllowEmpty()`，空 body 行为逐字不变；今天**忽略解码错误**的 4 处（下表带「忽略」的站点）继续忽略错误，只把读取改成有界（见第 8 条）。
6. **strict 只在今天 strict 的站点**：`memory settings`（`memories_api.go` 的 `handleMemoriesSettings`）、`memory reset`（`handleMemoriesReset`）、`decodePrimaryAgentBody` 三处用 `jsonBodyStrict()`，其它 61 处**不加** `DisallowUnknownFields`——加了会让今天能存的、带未知字段的请求变 400，那是未被要求的契约变更。
7. **错误映射（全部 64 处站点统一）**：`errors.Is(err, errJSONBodyTooLarge)` → **413** + 文本逐字 `request body too large`；`errors.Is(err, errJSONTrailing)` → **400** + 文本逐字 `trailing JSON content`；其它解析错误 → **400** + **该 handler 今天的文案与形状**（`err.Error()`、`"json"`、`"bad request"`、`"invalid body"`、`"invalid choice"`、`"internal run-op body: " + err.Error()`、`writeSettingsJSON{message:"请求格式不正确"}`、`mcpBadRequest("the request body is not an MCP server entry: %v", err)`、`subagentBadRequest("the request body is not a subagent entry: %v", err)` 逐字不变）。明文形状的 56 处统一走 `writeJSONBodyError(w, err, fallback)`；`fallback` 是今天那句固定文案，今天答 `err.Error()` 的站点传 `""`。4 处自定义形状（`patchSettings` 的 `writeSettingsJSON`、`decodeMCPServerWrite` 的 `&mcpAPIError{Status, Msg}`、`decodeSubagentBody` 的 `&subagentAPIError{Status, Msg}`、`handleInternalRunOp` 的前缀渲染）用 `jsonBodyStatus` 取 `(status, message, classified)` 后各自渲染。
8. **忽略错误的 4 处（白名单，语义不变）**：`api_extra_approvals.go` 的 `handleActionsDeny`、`api_extra_projects.go` 的 `handleProjectPin` 与 `handleProjectSessionsCreate`、`api_extra_sessions.go` 的 `handleChatSessionCreate` —— 写成 `_ = decodeJSONBody(w, r, <limit>, &body)`，**不新增 413、不新增 400**：这些 body 是可选的，解析失败时 handler 今天就用零值继续跑，把失败变成拒绝会改变「不带 body 也能用」的语义。唯一变化是读取现在有界（`jsonBodyLimitSmall` / `jsonBodyLimitDefault`）。
9. **一处显式文案收敛**：`handleActionsApprove` 今天自己写第二段 `Decode` 并答 `400 approval request must contain exactly one JSON value`，改成统一契约后答 `400 trailing JSON content`（状态码与形状不变，只是文案收敛到全包唯一的那一句；已 grep 确认没有测试钉住旧句）。
10. **既有测试只更新一条断言（契约更新，非放宽）**：作者在基线树读过 19 个文件相关测试并整包实跑——**恰好一条**既有断言钉住了本计划改掉的旧行为：`pkg/gateway/api_routes_test.go` 的 `TestCronSettingsPutBoundsRequestBody` 对 8192 字节的 `PUT /api/cron-settings` 期望 `400`，改成 413 后同步更新为 `http.StatusRequestEntityTooLarge` + `want 413`（是** tightening**：同一个拒绝，状态码从「格式错」改成家族统一的「太大」；紧随其后的 `strings.Contains(rec.Body.String(), "too large")` 与「被拒的写没有改动存储的 cron 节」两条断言一字不改）。其它既有测试**一行都不改、断言一个都不放宽**。**这是本计划唯一改动的既有断言**；Step 0/执行中发现**其它**既有断言与新契约冲突 → `STOP 4`。
11. **不改**：路由（`pkg/gateway/api_routes.go`）、成功响应形状、`handleMemoriesFileWrite` 的内容上限判定、`handleWorkspaceWrite` 的 `content exceeds the 1 MiB write limit`、`MemoryFileMaxBytes` / `MemoryDeleteMaxPath` / `workspaceFileMaxBytes` / `skill.MaxOfflineUploadBytes` 等常量、任何状态库 schema/SQL/snapshot、任何前端/VS Code 代码。
12. **白名单（本计划收口后仍不并入统一实现的 `json.NewDecoder(` 站点）**：收口后 `pkg/gateway` 生产代码里仍余 **13** 处 `json.NewDecoder(`：其中 1 处是本计划新增的共享实现（`json_body.go` 的 `decodeJSONBody`）、2 处不是请求体（`api_extra_settings.go:1493` 的 `strings.NewReader`、`wsevents.go:364` 的 `bytes.NewReader`），其余 **10** 处**已经**用 `http.MaxBytesReader` 且落在**本计划 In scope 之外**的 7 个兄弟文件：`btw_api.go:99`、`processes_api.go:180`、`controlplane.go:585`、`login_api.go:450`、`models_api.go:1410`、`skill_versions.go:77/154/192`（3 处）、`skills_download.go:333/845`（2 处）。它们**已被 1 MiB 或更小的线缆预算界住、不会截断**，唯一未统一的是「一个 JSON 文档、尾随 → 400」——并入需要把 In scope 扩到那 7 个文件 → **`STOP 3` 只适用于这 10 处**，作为后续计划上报。
13. **D 组 5 处并入（第 1 轮评审 CR642-01 裁决）**：`pkg/gateway` 里**本计划 In scope 文件内**其余 5 处已带 `http.MaxBytesReader` 但缺尾随检查的手写 decoder 一并统一（不需要扩文件清单）——`api_extra_approvals.go` 的 `handleApprovalDefaultPut`(:1234)、`handleBatchSandboxDefaultPut`(:1289)、`handleSessionPreset`(:1336) 各 `4096` 预算、`api_extra_settings.go` 的 `handleCronSettings` PUT(:705) `4096` 预算（四处的解析错误今天都答 `err.Error()`，`fallback` 传 `""`）、`run_control.go` 的 `handleInternalRunOp`(:647) `1<<20` 预算。**`handleInternalRunOp` 的渲染逐字定稿**：`status, message, classified := jsonBodyStatus(err, "")` 后，**只有非分类的普通解析错误**加上今天的前缀 `"internal run-op body: " + message`（今天这句逐字不变），分类错误按家族统一句直接写（413 `request body too large` / 400 `trailing JSON content`，不加前缀）——这样该接口的普通解析错误一字不改、两个新拒绝与全包逐字一致。`api_routes_test.go` 因本条进入 In scope（只为更新 `TestCronSettingsPutBoundsRequestBody` 那一条断言，见第 10 条）。

## Why this matters

- **同一个网关里，同一件事今天有 4 种答案**。请求体带第二份 JSON（`{"a":1}{"b":2}`）：`memories` 四档 reset、文件写删、memory settings 会 400 `trailing JSON content`；`approvals` 的 accept 会 400 但用另一句话；而**其余 57 处站点**（54 处裸/LimitReader 中除这两处之外的全部，加上本计划 D 组 5 处已带预算但缺尾随检查的手写 decoder）**静默丢掉第二份**、按第一份成功返回 200。客户端无法知道哪一份生效——这是请求体契约的分叉，不是某个接口的偶发 bug。
- **超预算的 body 被说成「你的 JSON 坏了」**。20 处用 `io.LimitReader` 的站点在 64 KiB / 1 MiB / 4 KiB 处**无声腰斩**请求，把「太大」翻译成 `400 json` / `400 unexpected EOF` / `400 bad request`；另外 5 处已带 `http.MaxBytesReader` 的手写 decoder（D 组）与 1 处 `decodePrimaryAgentBody` 虽然不截断，却也把「太大」答成 400 原文（`http: request body too large` / `internal run-op body: http: request body too large`）。本计划实跑探针：给 `POST /api/host/dirs` 发一个 128 KiB 的文档，得到的是 `400 "json"`，而发一个「文档刚好完整 + 后面补空格到超预算」的 body，handler **直接把文件夹建了出来**并回 201。
- **34 处根本没有上限**。`json.NewDecoder(r.Body)` 直接读到底，配置型接口（skills 上传、run input、hook/cron/channel 设置）对请求体大小不设界。
- 修好之后：`pkg/gateway` 内 In scope 的 **64 处**请求体解码只有一个实现、一种分类（413 太大 / 400 尾随 / 400 该 handler 原句），今天所有能成功的请求仍然成功，调用方第一次能从状态码分清「太大」「尾随」「格式错」；仍余的 10 处已带预算的站点（7 个兄弟文件）在 Owner decisions 12 白名单里，作为后续计划上报。

## Root cause and evidence

因果链（每环在基线树 `/private/tmp/memory-plans-gen/base/post-641` 核实）：

1. **触发**：任意配置型接口收到一批 JSON 请求体。`pkg/gateway` 生产代码里 **19 个文件、54 处**直接 `json.NewDecoder(r.Body).Decode(&x)` 或 `json.NewDecoder(io.LimitReader(r.Body, N)).Decode(&x)`（逐站点见下节表；实测命令 `grep -rn "json.NewDecoder(r.Body\|json.NewDecoder(io.LimitReader(r.Body" pkg/gateway/*.go | grep -v _test | wc -l` → **54**，`grep -rl … | wc -l` → **19**）。**同一批文件里还有 5 处**用了 `http.MaxBytesReader` + 单次 `Decode` 的手写 decoder（D 组，见下表；`grep -rn "json.NewDecoder(http.MaxBytesReader" pkg/gateway/*.go | grep -v _test` 里属于本计划 In scope 文件的 5 处），它们不截断但同样没有尾随检查、也把超预算答成 400。
2. **`json.Decoder.Decode` 只读第一个值**：它把第一个 JSON 文档之外的字节留在 reader 里且从不再次读取，于是第二份文档（或文档后面的任意尾随字节）被静默丢弃，请求按第一份执行并返回 200。641/638 已把这一条在 `memories`/`files`/`side-question`/`process-stop` 上定成契约（第二次 `Decode` 非 `io.EOF` → 400 `trailing JSON content`），但**其余 54 处与 D 组 5 处仍是单次 Decode**。
3. **`io.LimitReader` 静默截断**：它到预算第 N 字节就 `io.EOF`、不报错，于是超预算的 body 变成半个文档进 `Decode`，返回 `*json.SyntaxError` / `io.ErrUnexpectedEOF`，落到各 handler 的「格式错」分支（`400 json` 等）；而**文档恰好完整、只超预算**的那类请求会被当成合法请求执行。
4. **无上限**：34 处直接读 `r.Body`，不设界。
5. **4 处 `_ = …Decode(...)`** 把错误整个丢掉（body 可选的设计），其中 `api_extra_approvals.go:829` 的 `handleActionsDeny` 连读都没有界。

基线树探针（本计划 Step 1 的三条测试在**未改生产代码**时实跑，`./pkg/gateway` 基线 ok）：

```
=== RUN   TestHostDirCreateRefusesTrailingJSONBody
    host_dirs_test.go:216: trailing document: 201 {"path":"/private/tmp/p642/.gotmp/TestHostDirCreateRefusesTrailingJSONBody…/001/c"}
--- FAIL: TestHostDirCreateRefusesTrailingJSONBody (0.01s)
=== RUN   TestHostDirCreateRefusesOversizeBody
    host_dirs_test.go:240: oversize body: 201 {"path":"/private/tmp/p642/.gotmp/TestHostDirCreateRefusesOversizeBody…/001/c"}
--- FAIL: TestHostDirCreateRefusesOversizeBody (0.01s)
=== RUN   TestHostTrustRefusesTrailingJSONBody
    host_dirs_test.go:263: trailing document: 200 {"level":"trusted","ok":true}
--- FAIL: TestHostTrustRefusesTrailingJSONBody (0.01s)
FAIL	github.com/forebrain-harness/forebrain-harness/pkg/gateway	0.768s
```

三条都读得出来：`POST /api/host/dirs` 带 `{"parent":…,"name":"c"}{"name":"d"}` **照样把文件夹建了**（201）；把同一个文档后面补 64 KiB 空格（超 64 KiB 预算）**照样建了**（201）；`POST /api/host/trust` 带 `{"path":…,"trusted":true}{"trusted":false}` **把信任级别改成了 trusted**（200，第二份 `false` 被丢掉）。同一路线再发一个被 64 KiB 预算腰斩的文档（`{"parent":…,"name":"nnn…"}`，name 长 128 KiB）得到：

```
truncated document: 400 "json"
```

即「太大」被报成「JSON 坏了」。

## Current state

以下摘录全部读自基线树 `/private/tmp/memory-plans-gen/base/post-641`（行号仅作参考）。

**`pkg/gateway/host_dirs.go`（`handleHostDirCreate`，本计划改的代表站点之一，`io.LimitReader(r.Body, 1<<16)` + 固定文案 `json`）**：

```go
func (s *Server) handleHostDirCreate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Parent string `json:"parent"`
		Name   string `json:"name"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&body); err != nil {
		http.Error(w, "json", http.StatusBadRequest)
		return
	}
```

**`pkg/gateway/agents_api.go`（`decodePrimaryAgentBody`：已有 `MaxBytesReader` + strict + 尾随检查，但超预算仍答 400 原文）**：

```go
func decodePrimaryAgentBody(w http.ResponseWriter, r *http.Request, req *primaryAgentWriteRequest) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16))
	dec.DisallowUnknownFields()
	if err := dec.Decode(req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return false
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		http.Error(w, "trailing JSON content", http.StatusBadRequest)
		return false
	}
	return true
}
```

**`pkg/gateway/files_write.go`（`handleWorkspaceWrite` 的 610/638 定稿契约，本计划改调 helper 后响应必须逐字不变）**：

```go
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

**`pkg/gateway/memories_api.go`（`handleMemoriesSettings`：strict + 尾随检查，但没有线缆预算）**：

```go
		var req memoriesSettingsRequest
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var trailing any
		if err := decoder.Decode(&trailing); err != io.EOF {
			http.Error(w, "trailing JSON content", http.StatusBadRequest)
			return
		}
```

**`pkg/gateway/mcp_write_api.go`（`decodeMCPServerWrite`：签名只有 `r`，本计划保签名、内部传 `nil` w）**：

```go
// decodeMCPServerWrite reads one entry from a request body.
func decodeMCPServerWrite(r *http.Request) (mcpServerWrite, error) {
	var in mcpServerWrite
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&in); err != nil {
		return mcpServerWrite{}, mcpBadRequest("the request body is not an MCP server entry: %v", err)
	}
	return in, nil
}
```

**测试夹具（`pkg/gateway/host_dirs_test.go`，新测试复用它们）**：

```go
// newHostTestServer builds a server whose forebrain home is home, with a
// project store so directory listings can report which directories are
// already projects. browse is a directory outside the home to list.
func newHostTestServer(t *testing.T, home string) (*Server, *state.ProjectStore) { … }

func hostJSON(t *testing.T, s *Server, method, target string, body any) (*httptest.ResponseRecorder, map[string]any) { … }
```

`hostJSON` 把 `body` 先 `json.Marshal` 再发，发不出「尾随文档」和「超预算」这两种 body，因此 Step 1 在同一文件里新增 `hostRaw(t, s, method, target, raw)`（`httptest.NewRequest` + `strings.NewReader(raw)` + `s.ServeHTTPForTest(rec, req)`）；`ServeHTTPForTest` 定义在 `pkg/gateway/api_routes_test.go`（`func (s *Server) ServeHTTPForTest(w http.ResponseWriter, r *http.Request)`，内部 `NewRestServer` 注册全部路由）。`agents_api_test.go` / `subagents_api_test.go` 已 import `net/http`、`net/http/httptest`、`strings`、`testing` 和 `require`，所以新测试直接用；`decodePrimaryAgentBody` / `decodeSubagentBody` 是包级函数，可以不经 `Server` 直接单测。

**`pkg/architecture/cache_test.go` 门禁（新增两个文件必须满足）**：

```go
// TestFileNamesHaveAtMostTwoUnderscores enforces the owner's naming rule: a
// file name may contain at most two underscores, counted on the whole name
// including a test file's _test suffix, so chat_session_slash_handlers.go and
// session_store_paged_test.go are out while chat_session.go and
// session_store_test.go are in.
func TestFileNamesHaveAtMostTwoUnderscores(t *testing.T) { … }
```

```go
// TestTestFilesCorrespondToProductionFiles enforces the owner's rule that a
// unit-test file is named after the production file it covers: X_test.go must
// sit beside X.go.
func TestTestFilesCorrespondToProductionFiles(t *testing.T) { … }
```

```go
	// 18 → 19 with plan 265: the models page drives pkg/subscription's registry
	// (the sign-ins) instead of spelling them out itself.
	"gateway": {current: 19, target: 6},
```

`pkg/gateway` 实测 47 个生产文件 / 32 个测试文件（新增各 1 个后 48 / 33，仍满足「测试文件数 ≤ 生产文件数」）；该包没有文件数量上限的门禁，`TestPackageShape` 只要求每包 ≥ 2 个生产文件。

**项目约定**：`gofmt` 干净是硬要求；Conventional Commits + `git commit -s`（DCO）+ footer `Executed-by: qkey/deepseek-flash@max`；网关错误文案一律英文短句、无中点 `·`、不暴露内部字段或 JSON 片段；注释沿用文件风格（英文），一个函数一句 doc 注释；路径一律 `filepath.ToSlash`，Windows/macOS/Linux 语义一致。

**D 组的 5 处手写 `MaxBytesReader` decoder（`Current state` 摘录，逐字读自基线树）**——四处 4 KiB 预算的解析错误都是 `err.Error()`（`api_extra_approvals.go` 的 `handleApprovalDefaultPut` / `handleBatchSandboxDefaultPut` / `handleSessionPreset`，`api_extra_settings.go` 的 `handleCronSettings` PUT，四处形状相同）：

```go
	var req struct {
		Preset string `json:"preset"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
```

`pkg/gateway/run_control.go` 的 `handleInternalRunOp`（1 MiB 预算，错误文案带 `internal run-op body: ` 前缀）：

```go
	var req internalRunOpRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		http.Error(w, "internal run-op body: "+err.Error(), http.StatusBadRequest)
		return
	}
```

`pkg/gateway/api_routes_test.go` 里唯一被改写的既有断言（`TestCronSettingsPutBoundsRequestBody`，D4 的契约更新）：

```go
	rec := cronRequest(t, s, http.MethodPut, "/api/cron-settings", strings.Repeat("x", 8192), s.handleCronSettings)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("oversized body = %d %s, want 400", rec.Code, rec.Body.String())
	}
```

### 逐站点清单（基线 post-641，实跑枚举；54 处裸/LimitReader + 5 处已手写 MaxBytesReader（C）+ 5 处已带预算缺尾随检查（D）= 64 处）

「严格」= 今天是否 `DisallowUnknownFields()`；「空 body」= 今天空 body 的结果；「忽略」= 今天是否 `_ =` 丢掉解码错误；「新 limit」= 本计划写进 `decodeJSONBody` 的限额（`small` = `jsonBodyLimitSmall` 64 KiB，`def` = `jsonBodyLimitDefault` 1 MiB）。

**A. 裸 `json.NewDecoder(r.Body)`（34 处）**

| # | 文件:基线行 | handler / 函数 | 严格 | 空 body | 今天错误形状 | 忽略 | 新 limit |
|---|---|---|---|---|---|---|---|
| A1 | `agents_api.go:94` | `handlePrimaryAgentSwitch` | 否 | 400 `EOF` | `http.Error(err.Error(), 400)` | 否 | small |
| A2 | `api_extra_approvals.go:187` | `handleActionsAsk` | 否 | 400 `EOF` | `http.Error(err.Error(), 400)` | 否 | def |
| A3 | `api_extra_approvals.go:229` | `handleActionsAnswer` | 否 | 400 `EOF` | `http.Error(err.Error(), 400)` | 否 | def |
| A4 | `api_extra_approvals.go:289` | `handleActionsApprove` | 否 | **允许**（`!errors.Is(err, io.EOF)` 才判错） | 400 `err.Error()`；尾随自写 `approval request must contain exactly one JSON value` | 否 | small |
| A5 | `api_extra_approvals.go:615` | `handleActionPlanReview` | 否 | 400 `EOF` | `http.Error(err.Error(), 400)` | 否 | def |
| A6 | `api_extra_approvals.go:829` | `handleActionsDeny` | 否 | 忽略 | 无响应（`_ =`） | **是** | def |
| A7 | `api_extra_lsp.go:161` | `handleLSPRecommendationsReset` | 否 | 400 `bad request` | `http.Error("bad request", 400)` | 否 | small |
| A8 | `api_extra_lsp.go:190` | `handleLSPRecommendationDecision` | 否 | 400 `invalid choice` | `http.Error("invalid choice", 400)` | 否 | small |
| A9 | `api_extra_lsp.go:226` | `lspServerActionInput` | 否 | 400 `bad request` | `http.Error("bad request", 400)`，分支内 `return "", nil, false` | 否 | small |
| A10 | `api_extra_settings.go:42` | `handleWorkerInternalEvent` | 否 | 400 `EOF` | `http.Error(err.Error(), 400)` | 否 | def |
| A11 | `api_extra_settings.go:196` | `handleConfigFile`（PUT） | 否 | 400 `EOF` | `http.Error(err.Error(), 400)` | 否 | def |
| A12 | `api_extra_settings.go:300` | `handleChannels`（PUT） | 否 | 400 `EOF` | `http.Error(err.Error(), 400)` | 否 | def |
| A13 | `api_extra_settings.go:660` | `handleHooks`（PUT） | 否 | 400 `EOF` | `http.Error(err.Error(), 400)` | 否 | def |
| A14 | `api_extra_settings.go:849` | `handleCronJobs`（POST） | 否 | 400 `EOF` | `http.Error(err.Error(), 400)` | 否 | def |
| A15 | `api_extra_settings.go:889` | `handleCronJob`（PUT） | 否 | 400 `EOF` | `http.Error(err.Error(), 400)` | 否 | def |
| A16 | `api_extra_settings.go:1022` | `handleHeartbeat`（PUT） | 否 | 400 `EOF` | `http.Error(err.Error(), 400)` | 否 | def |
| A17 | `api_extra_settings.go:1626` | `patchSettings` | 否 | 400 `请求格式不正确` | `writeSettingsJSON(400, settingsPatchError{…})` | 否 | def |
| A18 | `api_extra_skills.go:89` | `handleSkillsCreateWith` | 否 | 400 `EOF` | `http.Error(err.Error(), 400)` | 否 | def |
| A19 | `api_extra_skills.go:128` | `handleSkillsUpdateWith` | 否 | 400 `EOF` | `http.Error(err.Error(), 400)` | 否 | def |
| A20 | `api_extra_skills.go:203` | `handleSkillsToggleWith` | 否 | 400 `EOF` | `http.Error(err.Error(), 400)` | 否 | small |
| A21 | `api_extra_skills.go:251` | `handleSkillsInstallWith` | 否 | 400 `EOF` | `http.Error(err.Error(), 400)` | 否 | small |
| A22 | `api_extra_subagents.go:188` | `handleSubagentInput` | 否 | 400 `EOF` | `http.Error(err.Error(), 400)`（在 `if r.Body != nil` 内） | 否 | def |
| A23 | `api_extra_subagents.go:368` | `handleSubagentQueuedInput` | 否 | 400 `EOF` | `http.Error(err.Error(), 400)`（同上） | 否 | def |
| A24 | `api_extra_subagents.go:647` | `handleSessionRewind` | 否 | 400 `EOF` | `http.Error(err.Error(), 400)`（同上） | 否 | small |
| A25 | `api_extra_subagents.go:748` | `handleSessionFileChangesRevert` | 否 | 400 `EOF` | `http.Error(err.Error(), 400)`（同上） | 否 | small |
| A26 | `files_write.go:305` | `handleWorkspaceRename` | 否 | 400 `EOF` | `http.Error(err.Error(), 400)` | 否 | small |
| A27 | `mcp_oauth_api.go:259` | `handleMCPOAuthPKCEStart` | 否 | 400 `EOF` | `http.Error(err.Error(), 400)` | 否 | small |
| A28 | `mcp_oauth_api.go:314` | `handleMCPOAuthPKCEFinish` | 否 | 400 `EOF` | `http.Error(err.Error(), 400)` | 否 | small |
| A29 | `mcp_oauth_api.go:711` | `handleMCPServerToggle` | 否 | 400 `bad request` | `http.Error("bad request", 400)` | 否 | small |
| A30 | `memories_api.go:44` | `handleMemoriesSettings` | **是** | 400 `EOF` | `http.Error(err.Error(), 400)` + 尾随检查 | 否 | small |
| A31 | `mention.go:86` | `handleMentionAccept` | 否 | 400 `invalid body` | `http.Error("invalid body", 400)` | 否 | def |
| A32 | `run_control.go:163` | `handleRunInput` | 否 | 400 `EOF` | `http.Error(err.Error(), 400)`（在 `if r.Body != nil` 内） | 否 | def |
| A33 | `run_control.go:216` | `handleRunQueuedInput` | 否 | 400 `EOF` | `http.Error(err.Error(), 400)`（同上） | 否 | def |
| A34 | `skill_workshop.go:163` | `handleSkillWorkshopFeedbackWith` | 否 | 400 `invalid body` | `http.Error("invalid body", 400)` | 否 | def |

**B. `json.NewDecoder(io.LimitReader(r.Body, N))`（20 处）**

| # | 文件:基线行 | handler / 函数 | 今天 N | 严格 | 空 body | 今天错误形状 | 忽略 | 新 limit |
|---|---|---|---|---|---|---|---|---|
| B1 | `api_extra_approvals.go:1517` | `handleProjectPermissionUpdate` | `1<<20` | 否 | 400 `json` | `http.Error("json", 400)` | 否 | def |
| B2 | `api_extra_lsp.go:380` | `handleProjectLSPConsent` | `1<<20` | 否 | 400 `EOF` | `http.Error(err.Error(), 400)` | 否 | def |
| B3 | `api_extra_projects.go:307` | `handleProjectsCreate` | `1<<20` | 否 | 400 `EOF` | `http.Error(err.Error(), 400)` | 否 | def |
| B4 | `api_extra_projects.go:398` | `handleProjectOne`（PATCH） | `1<<20` | 否 | 400 `EOF` | `http.Error(err.Error(), 400)` | 否 | def |
| B5 | `api_extra_projects.go:468` | `handleProjectPin` | `1<<16` | 否 | 忽略 | 无响应（`_ =`） | **是** | small |
| B6 | `api_extra_projects.go:714` | `handleProjectSessionsCreate` | `1<<16` | 否 | 忽略 | 无响应（`_ =`） | **是** | small |
| B7 | `api_extra_projects.go:982` | `handleCronPreview` | `4096` | 否 | 400 `EOF` | `http.Error(err.Error(), 400)` | 否 | `4096`（字面量不动） |
| B8 | `api_extra_sessions.go:95` | `handleChatSessionCreate` | `1<<20` | 否 | 忽略 | 无响应（`_ =`） | **是** | def |
| B9 | `api_extra_sessions.go:250` | `handleChatSessionTitle` | `1<<20` | 否 | 400 `json` | `http.Error("json", 400)` | 否 | def |
| B10 | `api_extra_sessions.go:702` | `handleChatSessionModelPut` | `1<<20` | 否 | 400 `EOF` | `http.Error(err.Error(), 400)` | 否 | def |
| B11 | `api_extra_workspace.go:472` | `handlePermissionEvaluate` | `1<<20` | 否 | 400 `json` | `http.Error("json", 400)` | 否 | def |
| B12 | `api_extra_workspace.go:544` | `handlePermissionUpdate` | `1<<20` | 否 | 400 `json` | `http.Error("json", 400)` | 否 | def |
| B13 | `host_dirs.go:197` | `handleHostDirCreate` | `1<<16` | 否 | 400 `json` | `http.Error("json", 400)` | 否 | small |
| B14 | `host_dirs.go:276` | `handleHostTrust`（POST） | `1<<16` | 否 | 400 `json` | `http.Error("json", 400)` | 否 | small |
| B15 | `mcp_oauth_api.go:639` | `handleProjectMCPConsent` | `1<<20` | 否 | 400 `EOF` | `http.Error(err.Error(), 400)` | 否 | def |
| B16 | `mcp_oauth_api.go:834` | `handleProjectServersConsent` | `1<<20` | 否 | 400 `EOF` | `http.Error(err.Error(), 400)` | 否 | def |
| B17 | `mcp_oauth_api.go:891` | `handleProjectServersAutoAllow` | `1<<20` | 否 | 400 `EOF` | `http.Error(err.Error(), 400)` | 否 | def |
| B18 | `mcp_write_api.go:142` | `decodeMCPServerWrite`（helper，签名不动） | `1<<20` | 否 | 400 `the request body is not an MCP server entry: EOF` | `mcpBadRequest(…%v, err)` → `&mcpAPIError{400, …}` | 否 | def |
| B19 | `project_dirs.go:168` | `handleProjectDirCreate` | `1<<16` | 否 | 400 `json` | `http.Error("json", 400)` | 否 | small |
| B20 | `subagents_api.go:676` | `decodeSubagentBody`（helper，签名不动） | `1<<20` | 否 | 400 `the request body is not a subagent entry: EOF` | `subagentBadRequest(…%v, err)` → `&subagentAPIError{400, …}` | 否 | def |

**C. 610/638/641 已手写的 `http.MaxBytesReader` + 双 `Decode`（5 处，改调同一 helper，响应逐字不变）**

| # | 文件:基线行 | handler / 函数 | 今天预算 | 严格 | 空 body | 新写法 |
|---|---|---|---|---|---|---|
| C1 | `agents_api.go:558` | `decodePrimaryAgentBody` | `1<<16` | **是** | 400 `EOF` | `decodeJSONBody(w, r, jsonBodyLimitSmall, req, jsonBodyStrict())` |
| C2 | `memories_api.go:182` | `handleMemoriesReset` | `64<<10` | **是** | **允许** | `decodeJSONBody(w, r, jsonBodyLimitSmall, &body, jsonBodyStrict(), jsonBodyAllowEmpty())` |
| C3 | `memories_api.go:491` | `handleMemoriesFileWrite` | `6*memory.MemoryFileMaxBytes + (1<<16)` | 否 | 400 `EOF` | `decodeJSONBody(w, r, limit, &body)`（`limit` 行保留） |
| C4 | `memories_api.go:546` | `handleMemoriesFilesDelete` | `1<<16` | 否 | 400 `EOF` | `decodeJSONBody(w, r, jsonBodyLimitSmall, &body)` |
| C5 | `files_write.go:217` | `handleWorkspaceWrite` | `6*workspaceFileMaxBytes + (1<<16)` | 否 | 400 `EOF` | `decodeJSONBody(w, r, limit, &body)`（`limit` 行保留） |

**D. 同一批 In scope 文件里已带 `http.MaxBytesReader` 但缺尾随检查的手写 decoder（5 处，第 1 轮评审 CR642-01 纳入；预算数值不变，新增尾随拒绝与超预算 413）**

| # | 文件:基线行 | handler / 函数 | 今天预算 | 严格 | 空 body | 今天错误形状 | 忽略 | 新 limit | 新写法 |
|---|---|---|---|---|---|---|---|---|---|
| D1 | `api_extra_approvals.go:1234` | `handleApprovalDefaultPut` | `4096` | 否 | 400 `EOF` | `http.Error(err.Error(), 400)` | 否 | `4096`（字面量不动） | `decodeJSONBody(w, r, 4096, &req)` + `writeJSONBodyError(w, err, "")` |
| D2 | `api_extra_approvals.go:1289` | `handleBatchSandboxDefaultPut` | `4096` | 否 | 400 `EOF` | `http.Error(err.Error(), 400)` | 否 | `4096` | 同上 |
| D3 | `api_extra_approvals.go:1336` | `handleSessionPreset` | `4096` | 否 | 400 `EOF` | `http.Error(err.Error(), 400)` | 否 | `4096` | 同上 |
| D4 | `api_extra_settings.go:705` | `handleCronSettings`（PUT） | `4096` | 否 | 400 `EOF` | `http.Error(err.Error(), 400)` | 否 | `4096` | 同上；连带更新 `api_routes_test.go` 里 `TestCronSettingsPutBoundsRequestBody` 的 400→413 一条断言（Owner decisions 10） |
| D5 | `run_control.go:647` | `handleInternalRunOp` | `1<<20` | 否 | 400 `EOF` | `http.Error("internal run-op body: "+err.Error(), 400)` | 否 | def | `decodeJSONBody(w, r, jsonBodyLimitDefault, &req)` + `jsonBodyStatus(err, "")`，非分类错误加回 `"internal run-op body: "` 前缀，分类错误按家族统一句写出（Owner decisions 13） |

**行为变化汇总（只有三件，逐站点适用）**：① 尾随文档 → 400 `trailing JSON content`（此前 **57 处**静默接受 = A 组 34 处里除 A4、A30 之外的 32 处 + B 组 20 处 + D 组 5 处；A4 收敛文案；A30/C1–C5 已是此语义）；② 超预算 → 413 `request body too large`（此前 B1–B20 答 400 parse 错、D1–D4 答 400 `EOF`/parse 错、D5 答 400 `internal run-op body: http: request body too large`、C1 答 400 `http: request body too large`、A1–A34 无上限；C2–C5 已是 413）；③ 今天没有上限的 34 处现在有 64 KiB / 1 MiB 上限（4 处 `_ =` 忽略站点只加界、不加拒绝）。**没有任何今天能成功的正常请求会变失败**——除了超过 64 KiB / 1 MiB 的 body，它们过去在 20 处根本读不完、在 34 处无界读。唯一被改写的既有断言是 `TestCronSettingsPutBoundsRequestBody` 的 400 → 413（tightening，Owner decisions 10）。

**前端 / VS Code 兼容性**：`grep -rn "413\|StatusRequestEntityTooLarge" frontend editors` 在生产代码里只命中 `frontend/src/components/chat/FileDoc.vue:70`（读文件超 1 MiB 的提示），与本计划改的接口无关；其余调用方按响应文本显示错误，故 400 的固定文案（`json`/`bad request`/…）只有「尾随」「超预算」两种情况换成新文案，而这两种情况今天本来就失败或根本没被拒绝过。本计划不改任何前端/VS Code 代码。

## Commands you will need

设 `WT` 为派发方给你的 worktree 根（如 `.worktrees/plan-642`），`MAIN_CHECKOUT` 为主检出路径（派发方告知；命令里不要写死绝对家目录）。

```bash
# worktree 准备（只在缺件时做一次）：Go 侧 go:embed 要 pkg/gateway/dist，third_party 取回件是软链
cd "$WT"
cp -R "$MAIN_CHECKOUT/pkg/gateway/dist/." pkg/gateway/dist/    # 覆盖 .gitkeep，补齐真实构建产物（缺它 ./pkg/architecture 的 TestWebBuildLoadsNoExternalAsset 会红）
for n in libtokenizers pdfium; do [ -e "third_party/$n" ] || ln -sfn "$MAIN_CHECKOUT/third_party/$n" "third_party/$n"; done
```

```bash
# Go 测试的公共环境前缀。TREE / PKG_CONFIG_PATH / go_env 都是 shell 状态：
# 每开一个新 shell 都要先跑一遍这三行，下面 A/B/C 与表格里的命令都依赖它们。
export TREE="$WT"
export PKG_CONFIG_PATH="$TREE/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
go_env() { FOREBRAIN_HOME="$(mktemp -d)" GOTMPDIR="${TMPDIR:-/tmp}" CGO_ENABLED=1 "$@"; }
```

| Purpose | Command | Expected on success |
|---|---|---|
| gofmt | `cd "$TREE" && gofmt -l pkg/gateway/` | 无输出（exit 0） |
| vet（同时是整包编译门） | `cd "$TREE" && go_env go vet -tags fts5 ./pkg/gateway` | exit 0，无输出 |
| 剩余裸/LimitReader 站点归零 | `cd "$TREE" && grep -rn "json.NewDecoder(r.Body\|json.NewDecoder(io.LimitReader(r.Body" pkg/gateway/*.go \| grep -v _test \| wc -l` | 恰为 `0` |
| 共享实现站点数 | `cd "$TREE" && grep -rn "decodeJSONBody(" pkg/gateway/*.go \| grep -v _test \| wc -l` | 恰为 `65`（1 个定义 + 64 个调用点） |
| 焦点测试 A（helper 单元测试 9 条） | 下方代码块 A | exit 0；`grep -c '^--- PASS:'` 恰等于 9，`grep -c '^--- FAIL:'` 为 0，`! grep -q 'no tests to run'` |
| 焦点测试 B（本计划新增/更新的回归 16 条） | 下方代码块 B | exit 0；`grep -c '^--- PASS:'` 恰等于 16，`grep -c '^--- FAIL:'` 为 0，`! grep -q 'no tests to run'` |
| 同族回归 C（610/620/638/641 的 memories + workspace 写家族 26 条） | 下方代码块 C | exit 0；`grep -c '^--- PASS:'` 恰等于 26，`grep -c '^--- FAIL:'` 为 0 |
| 归属包回归 | `cd "$TREE" && go_env go test -tags fts5 ./pkg/gateway -count=1` | `ok`（实跑约 17s） |
| 架构门禁 | `cd "$TREE" && go_env go test -tags fts5 ./pkg/architecture -count=1` | `ok`（实跑约 3s） |

```bash
# A：helper 单元测试（9 个用例，全部在 pkg/gateway/json_body_test.go）
cd "$TREE" && go_env go test -tags fts5 ./pkg/gateway -count=1 -v \
  -run '^TestDecodeJSONBody.*$|^TestJSONBodyStatusClassifies$|^TestWriteJSONBodyErrorAnswersTheClassification$' \
  > /tmp/plan642-helper.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/plan642-helper.log; grep -c '^--- FAIL:' /tmp/plan642-helper.log; ! grep -q 'no tests to run' /tmp/plan642-helper.log

# B：本计划新增/更新的回归（16 个用例：helper 9 + host_dirs 3 + agents 1 + subagents 1 + internal run-op 1 + 被更新断言的 cron settings 1）
cd "$TREE" && go_env go test -tags fts5 ./pkg/gateway -count=1 -v \
  -run '^TestDecodeJSONBody.*$|^TestJSONBodyStatusClassifies$|^TestWriteJSONBodyErrorAnswersTheClassification$|^TestHostDirCreateRefusesTrailingJSONBody$|^TestHostDirCreateRefusesOversizeBody$|^TestHostTrustRefusesTrailingJSONBody$|^TestDecodePrimaryAgentBodyRefusesOversizeAndTrailingDocument$|^TestDecodeSubagentBodyRefusesOversizeAndTrailingDocument$|^TestHandleInternalRunOpWordsItsOwnBodyFailure$|^TestCronSettingsPutBoundsRequestBody$' \
  > /tmp/plan642-focused.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/plan642-focused.log; grep -c '^--- FAIL:' /tmp/plan642-focused.log; ! grep -q 'no tests to run' /tmp/plan642-focused.log

# C：同族回归（26 个用例：memories settings/file-write/delete/reset + workspace 写）
cd "$TREE" && go_env go test -tags fts5 ./pkg/gateway -count=1 -v \
  -run '^TestMemoriesSettings.*$|^TestMemoriesFileWrite.*$|^TestMemoriesFilesDelete.*$|^TestMemoriesReset.*$|^TestWorkspaceFileWrite.*$' \
  > /tmp/plan642-family.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/plan642-family.log; grep -c '^--- FAIL:' /tmp/plan642-family.log; ! grep -q 'no tests to run' /tmp/plan642-family.log
```

## Scope

**In scope**（只许修改/新增这 **25** 个文件 = 生产 20 + 测试 5，硬边界，不得增删；`pkg/gateway/api_routes_test.go` 是第 1 轮评审 CR642-01 纳入 D4 后必需的一处既有断言更新，见 Owner decisions 10/13）：

生产文件（19 个既有 + 1 个新建）：

- `pkg/gateway/agents_api.go`
- `pkg/gateway/api_extra_approvals.go`
- `pkg/gateway/api_extra_lsp.go`
- `pkg/gateway/api_extra_projects.go`
- `pkg/gateway/api_extra_sessions.go`
- `pkg/gateway/api_extra_settings.go`
- `pkg/gateway/api_extra_skills.go`
- `pkg/gateway/api_extra_subagents.go`
- `pkg/gateway/api_extra_workspace.go`
- `pkg/gateway/files_write.go`
- `pkg/gateway/host_dirs.go`
- `pkg/gateway/json_body.go`（**新建**）
- `pkg/gateway/mcp_oauth_api.go`
- `pkg/gateway/mcp_write_api.go`
- `pkg/gateway/memories_api.go`
- `pkg/gateway/mention.go`
- `pkg/gateway/project_dirs.go`
- `pkg/gateway/run_control.go`
- `pkg/gateway/skill_workshop.go`
- `pkg/gateway/subagents_api.go`

测试文件（4 个既有 + 1 个新建）：

- `pkg/gateway/agents_api_test.go`
- `pkg/gateway/api_routes_test.go`（只为更新 `TestCronSettingsPutBoundsRequestBody` 的一条断言：400 → 413）
- `pkg/gateway/host_dirs_test.go`
- `pkg/gateway/json_body_test.go`（**新建**）
- `pkg/gateway/subagents_api_test.go`

**Out of scope**（不要碰，哪怕看起来相关）：

- `plans/README.md` 与本计划文件（状态由 reviewer 维护）。
- `pkg/gateway/api_routes.go`（路由不动）、`pkg/gateway/server.go`、`pkg/gateway/controlplane.go`、`pkg/gateway/btw_api.go`、`pkg/gateway/processes_api.go`、`pkg/gateway/models_api.go`、`pkg/gateway/login_api.go`、`pkg/gateway/skill_versions.go`、`pkg/gateway/skills_download.go`、`pkg/gateway/subscription*.go`、`pkg/gateway/wsevents.go`：这些文件里的 `json.NewDecoder(` 已各有 `MaxBytesReader` 或不是请求体（Owner decisions 12 的 13 处白名单里的 10 处 + 2 处非请求体），并入要扩 In scope 到那 7 个文件 → `STOP 3`。
- 上述 19 个生产文件里**除解码段以外**的一切：路由注册、成功响应形状、`handleMemoriesFileWrite` 的内容上限判定与 `content exceeds the 2 MiB write limit`、`handleWorkspaceWrite` 的 `content exceeds the 1 MiB write limit`、`handleCronPreview` 的 4096 预算字面量、`handleMemoriesReset` 的四档分发与 `cleanupFailure`、`handlePrimaryAgentSwitch` 的 resolver 逻辑、`handleCronSettings` 的 `config.ValidateCronSection` 与 `withConfigSection`、`handleInternalRunOp` 的 `internalRunOps` 分发与 `r.Clone` 转发、`mcpBadRequest`/`subagentBadRequest`/`failMCPWrite`/`failSubagentWrite` 的定义、各 handler 已有的其它校验。
- `pkg/gateway/api_routes_test.go` 里除 `TestCronSettingsPutBoundsRequestBody` 那一条断言（`400` → `http.StatusRequestEntityTooLarge` 与 `want 400` → `want 413`）之外的任何一行：该文件 245 个测试一个字都不改。
- `pkg/gateway/files_write.go`、`pkg/gateway/memories_api.go` 中 610/620/638/641 已定稿的语义（本计划只把它们的 5 段手写 `MaxBytesReader` 代码换成对同一 helper 的调用，响应逐字不变）。
- `pkg/memory/**`、`pkg/config/**`、`pkg/state/**`、任何 SQL/schema/`pkg/architecture/testdata/sqlite_sql_snapshot.json`（本计划不涉及 SQL 字面量）。
- 任何前端（`frontend/**`）与 VS Code（`editors/**`）代码与文案。

## Git workflow

在派发方提供的 worktree（形如 `.worktrees/plan-642`）内工作，**不要自己创建 worktree**。按逻辑单元提交（Conventional Commits，例如 `fix(gateway): route every configuration body through one JSON decoder`），提交用 `git commit -s`（DCO）并带 footer `Executed-by: qkey/deepseek-flash@max`（必须能过 `scripts/check-commit-message.sh` 与 `Executed-by` 格式规则）。**永不 push、永不 merge 到用户分支**。本计划不涉及 SQL 字面量与状态库结构，**不需要**再生 `pkg/architecture/testdata/sqlite_sql_snapshot.json`。

## Steps

### Step 0: 核实基线与漂移检查（不改代码）

```bash
cd "$WT"
git status --porcelain -- pkg/gateway/agents_api.go pkg/gateway/agents_api_test.go pkg/gateway/api_extra_approvals.go pkg/gateway/api_extra_lsp.go pkg/gateway/api_extra_projects.go pkg/gateway/api_extra_sessions.go pkg/gateway/api_extra_settings.go pkg/gateway/api_extra_skills.go pkg/gateway/api_extra_subagents.go pkg/gateway/api_extra_workspace.go pkg/gateway/api_routes_test.go pkg/gateway/files_write.go pkg/gateway/host_dirs.go pkg/gateway/host_dirs_test.go pkg/gateway/mcp_oauth_api.go pkg/gateway/mcp_write_api.go pkg/gateway/memories_api.go pkg/gateway/mention.go pkg/gateway/project_dirs.go pkg/gateway/run_control.go pkg/gateway/skill_workshop.go pkg/gateway/subagents_api.go pkg/gateway/subagents_api_test.go
grep -rn "json.NewDecoder(r.Body\|json.NewDecoder(io.LimitReader(r.Body" pkg/gateway/*.go | grep -v _test | wc -l
grep -rl "json.NewDecoder(r.Body\|json.NewDecoder(io.LimitReader(r.Body" pkg/gateway/*.go | grep -v _test | wc -l
grep -rn "json.NewDecoder(" pkg/gateway/*.go | grep -v _test | wc -l
grep -rc "decodeJSONBody\|jsonBodyLimit" pkg/gateway/*.go | grep -v _test | grep -v ':0' | wc -l
grep -c "json.NewDecoder(http.MaxBytesReader" pkg/gateway/api_extra_approvals.go pkg/gateway/api_extra_settings.go pkg/gateway/run_control.go
grep -c "internal run-op body: " pkg/gateway/run_control.go
grep -c 'oversized body = %d %s, want 400' pkg/gateway/api_routes_test.go
ls pkg/gateway/json_body.go pkg/gateway/json_body_test.go 2>&1
ls pkg/gateway/*.go | grep -v _test | wc -l
ls pkg/gateway/*_test.go | wc -l
grep -c '^func Test' pkg/gateway/host_dirs_test.go
grep -c '^func TestHostDirCreate\|^func TestHostTrust' pkg/gateway/host_dirs_test.go
grep -c '^func TestDecodePrimaryAgentBodyRefusesOversizeAndTrailingDocument' pkg/gateway/agents_api_test.go
grep -c '^func TestDecodeSubagentBodyRefusesOversizeAndTrailingDocument' pkg/gateway/subagents_api_test.go
grep -c 'decodeJSONBody\|jsonBodyStatus\|writeJSONBodyError' pkg/gateway/api_extra_settings.go pkg/gateway/memories_api.go
```

期望输出（在 post-641 基线上实跑核对过）：`git status` 空；站点数 = **54**；站点文件数 = **19**；`json.NewDecoder(` 总数 = **76**；`decodeJSONBody|jsonBodyLimit` 命中文件数 = **0**；D 组三文件的 `MaxBytesReader` 计数 = **3 / 1 / 1**；`internal run-op body: ` = **1**；`oversized body = %d %s, want 400` = **1**（`TestCronSettingsPutBoundsRequestBody` 里那条将被改成 413 的断言）；两个新文件 `No such file or directory`；生产文件 = **47**；测试文件 = **32**；`host_dirs_test.go` 测试函数 = **2**；`TestHostDirCreate|TestHostTrust` = **1**（只有 `TestHostTrustReadsAndWritesThreeStates`）；两条 `Refuses…` 新增测试计数 = **0**；最后一条各文件 = **0**。再逐段核对 `Current state` 的五段摘录（`handleHostDirCreate` 解码段、`decodePrimaryAgentBody`、`handleWorkspaceWrite` 的 `limit` 段、`handleMemoriesSettings` 解码段、`decodeMCPServerWrite`）、D 组三段摘录（四处 `4096` 的 `var req struct { … }` 形状、`handleInternalRunOp` 的 `1<<20` 段、`api_routes_test.go` 的 `TestCronSettingsPutBoundsRequestBody` 段）与 `pkg/architecture/cache_test.go` 的三处门禁摘录。任一摘录内容不符 → `STOP 1`。

### Step 1: 新增回归测试（此步不改生产代码，必须先红）

三个 EDIT 块：`pkg/gateway/host_dirs_test.go` 加 `hostRaw` 夹具与 3 条端到端回归（`TestHostDirCreateRefusesTrailingJSONBody` / `TestHostDirCreateRefusesOversizeBody` / `TestHostTrustRefusesTrailingJSONBody`）；`pkg/gateway/agents_api_test.go` 加 1 条（`TestDecodePrimaryAgentBodyRefusesOversizeAndTrailingDocument`）；`pkg/gateway/subagents_api_test.go` 加 1 条（`TestDecodeSubagentBodyRefusesOversizeAndTrailingDocument`）。这一步只让测试进入代码库，**不改任何生产代码**。

<!-- EDIT pkg/gateway/host_dirs_test.go -->
Find:
```go
	if body["level"] != "trusted" {
		t.Fatalf("re-trust after untrust: %v", body)
	}
}
```
Replace:
```go
	if body["level"] != "trusted" {
		t.Fatalf("re-trust after untrust: %v", body)
	}
}

// hostRaw sends a request whose body is exactly raw, so a handler that drops a
// second document or mis-reads an oversized one is seen doing it.
func hostRaw(t *testing.T, s *Server, method, target, raw string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	s.ServeHTTPForTest(rec, req)
	return rec
}

// TestHostDirCreateRefusesTrailingJSONBody: one request carries one document. A
// second one after it is refused instead of dropped, and the folder is not
// created for a request whose effect the caller cannot know.
func TestHostDirCreateRefusesTrailingJSONBody(t *testing.T) {
	browse := canonical(t, t.TempDir())
	home := canonical(t, t.TempDir())
	s, _ := newHostTestServer(t, home)

	doc, err := json.Marshal(map[string]any{"parent": browse, "name": "c"})
	if err != nil {
		t.Fatal(err)
	}
	rec := hostRaw(t, s, http.MethodPost, "/api/host/dirs", string(doc)+`{"name":"d"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("trailing document: %d %s", rec.Code, rec.Body.String())
	}
	if got := strings.TrimSpace(rec.Body.String()); got != "trailing JSON content" {
		t.Fatalf("body = %q, want %q", got, "trailing JSON content")
	}
	if _, err := os.Stat(filepath.Join(browse, "c")); !os.IsNotExist(err) {
		t.Fatalf("the refusal still created the folder: %v", err)
	}
}

// TestHostDirCreateRefusesOversizeBody: the read budget is 64 KiB. A body past
// it is answered as too large instead of being read as a document that ended
// where the budget did.
func TestHostDirCreateRefusesOversizeBody(t *testing.T) {
	browse := canonical(t, t.TempDir())
	home := canonical(t, t.TempDir())
	s, _ := newHostTestServer(t, home)

	doc, err := json.Marshal(map[string]any{"parent": browse, "name": "c"})
	if err != nil {
		t.Fatal(err)
	}
	rec := hostRaw(t, s, http.MethodPost, "/api/host/dirs", string(doc)+strings.Repeat(" ", 1<<16))
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversize body: %d %s", rec.Code, rec.Body.String())
	}
	if got := strings.TrimSpace(rec.Body.String()); got != "request body too large" {
		t.Fatalf("body = %q, want %q", got, "request body too large")
	}
	if _, err := os.Stat(filepath.Join(browse, "c")); !os.IsNotExist(err) {
		t.Fatalf("the refusal still created the folder: %v", err)
	}
}

// TestHostTrustRefusesTrailingJSONBody: the same rule where the body decides a
// trust level — the second document is refused, and the level is not changed.
func TestHostTrustRefusesTrailingJSONBody(t *testing.T) {
	home := canonical(t, t.TempDir())
	dir := canonical(t, t.TempDir())
	s, _ := newHostTestServer(t, home)

	doc, err := json.Marshal(map[string]any{"path": dir, "trusted": true})
	if err != nil {
		t.Fatal(err)
	}
	rec := hostRaw(t, s, http.MethodPost, "/api/host/trust", string(doc)+`{"trusted":false}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("trailing document: %d %s", rec.Code, rec.Body.String())
	}
	if got := strings.TrimSpace(rec.Body.String()); got != "trailing JSON content" {
		t.Fatalf("body = %q, want %q", got, "trailing JSON content")
	}
	_, body := hostJSON(t, s, http.MethodGet, "/api/host/trust?path="+dir, nil)
	if body["level"] != "unknown" {
		t.Fatalf("the refusal changed the trust level: %v", body)
	}
}
```

<!-- EDIT pkg/gateway/agents_api_test.go -->
Find:
```go
	_, found := lists["e2e-probe"]
	require.True(t, found, "the created agent is missing from the running configuration")
}
```
Replace:
```go
	_, found := lists["e2e-probe"]
	require.True(t, found, "the created agent is missing from the running configuration")
}

// TestDecodePrimaryAgentBodyRefusesOversizeAndTrailingDocument: the primary
// agent write body is read through the shared budget, so a body past it is 413
// and a second document is 400 trailing JSON content instead of the first one
// being applied.
func TestDecodePrimaryAgentBodyRefusesOversizeAndTrailingDocument(t *testing.T) {
	var req primaryAgentWriteRequest
	rec := httptest.NewRecorder()
	oversize := `{"id":"` + strings.Repeat("a", 1<<17) + `"}`
	if decodePrimaryAgentBody(rec, httptest.NewRequest(http.MethodPost, "/api/agents/primary", strings.NewReader(oversize)), &req) {
		t.Fatal("an oversize body decoded")
	}
	require.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
	require.Equal(t, "request body too large", strings.TrimSpace(rec.Body.String()))

	rec = httptest.NewRecorder()
	trailing := httptest.NewRequest(http.MethodPost, "/api/agents/primary", strings.NewReader(`{"id":"a"}{"id":"b"}`))
	if decodePrimaryAgentBody(rec, trailing, &req) {
		t.Fatal("a trailing document decoded")
	}
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Equal(t, "trailing JSON content", strings.TrimSpace(rec.Body.String()))
}
```

<!-- EDIT pkg/gateway/subagents_api_test.go -->
Find:
```go
	_, ok = f.config(t).Agents.SubagentModels["explore"]
	require.False(t, ok)
}
```
Replace:
```go
	_, ok = f.config(t).Agents.SubagentModels["explore"]
	require.False(t, ok)
}

// TestDecodeSubagentBodyRefusesOversizeAndTrailingDocument: the subagent write
// body is read through the shared budget and answered in this family's own
// shape, so an oversize body is 413 and a second document is 400 trailing JSON
// content instead of the first one being stored.
func TestDecodeSubagentBodyRefusesOversizeAndTrailingDocument(t *testing.T) {
	var in struct {
		Name string `json:"name"`
	}
	oversize := `{"name":"` + strings.Repeat("a", 2<<20) + `"}`
	err := decodeSubagentBody(httptest.NewRequest(http.MethodPost, "/api/agents/subagents/x", strings.NewReader(oversize)), &in)
	api, ok := err.(*subagentAPIError)
	require.True(t, ok, "err = %v", err)
	require.Equal(t, http.StatusRequestEntityTooLarge, api.Status)
	require.Equal(t, "request body too large", api.Msg)

	err = decodeSubagentBody(httptest.NewRequest(http.MethodPost, "/api/agents/subagents/x", strings.NewReader(`{"name":"a"}{"name":"b"}`)), &in)
	api, ok = err.(*subagentAPIError)
	require.True(t, ok, "err = %v", err)
	require.Equal(t, http.StatusBadRequest, api.Status)
	require.Equal(t, "trailing JSON content", api.Msg)
}
```

本步结束后累计补丁块数 = **3**（`K_red = 3`，可用 `python3 /tmp/memory-plans-gen/replay.py --plan <本计划> --tree <副本> --upto-block 3` 机械验证到第 3 块）。

**Verify**（必须先看到下面 **5 条失败**，不是编译失败、不是 `no tests to run`）：

```bash
cd "$TREE" && go_env go test -tags fts5 ./pkg/gateway -count=1 -v \
  -run '^TestHostDirCreateRefusesTrailingJSONBody$|^TestHostDirCreateRefusesOversizeBody$|^TestHostTrustRefusesTrailingJSONBody$|^TestDecodePrimaryAgentBodyRefusesOversizeAndTrailingDocument$|^TestDecodeSubagentBodyRefusesOversizeAndTrailingDocument$' \
  > /tmp/plan642-red.log 2>&1; echo "exit=$?"; grep -c '^--- FAIL:' /tmp/plan642-red.log; grep -E '^\s+\S+_test\.go:' /tmp/plan642-red.log
```

预期：`exit=1`；`grep -c '^--- FAIL:'` 恰等于 **5**；失败断言原文（基线实跑）：
- `host_dirs_test.go:216: trailing document: 201 {"path":"…/c"}`（尾随文档照样建了文件夹）
- `host_dirs_test.go:240: oversize body: 201 {"path":"…/c"}`（超 64 KiB 预算照样建了文件夹）
- `host_dirs_test.go:263: trailing document: 200 {"level":"trusted","ok":true}`（第二份 `{"trusted":false}` 被丢，级别改成了 trusted）
- `agents_api_test.go:710: Not equal: expected: 413 / actual : 400`（`decodePrimaryAgentBody` 超预算仍答 400 `http: request body too large`）
- `subagents_api_test.go:1409: Not equal: expected: 413 / actual : 400`（`decodeSubagentBody` 超预算返回的是 `subagentBadRequest` 的 400 typed 错误，不是 413）

### Step 2: 落共享 decoder 生产块 + 配套单元测试

两个 NEW FILE 块：`pkg/gateway/json_body.go`（共享实现，Owner decisions 1–3 的签名与常量）与 `pkg/gateway/json_body_test.go`（9 条单元测试）。本步之后 Step 1 的 5 条回归**仍然红**（handler 还没改），helper 自己的 9 条应当全绿。

<!-- NEW FILE pkg/gateway/json_body.go -->
```go
package gateway

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
)

// The wire budgets a request body is read with. Every configuration handler in
// this package reads its body through decodeJSONBody with one of them, so a
// body past the budget is refused as too large instead of being read as a
// malformed document.
const (
	// jsonBodyLimitSmall bounds a body that only names things: an id, a path, a
	// flag, a switch.
	jsonBodyLimitSmall = 1 << 16
	// jsonBodyLimitDefault bounds a body that carries something a person typed
	// or pasted: a message, a skill file, a config section.
	jsonBodyLimitDefault = 1 << 20
)

// The two body-level refusals decodeJSONBody answers with. A handler maps them
// the same way everywhere: too large is 413 request body too large, a second
// document is 400 trailing JSON content, and everything else is the handler's
// own sentence for a body it could not read.
var (
	errJSONBodyTooLarge = errors.New("request body too large")
	errJSONTrailing     = errors.New("trailing JSON content")
)

// jsonBodyOption tailors one decodeJSONBody call.
type jsonBodyOption func(*jsonBodyDecode)

// jsonBodyDecode is the settled shape of one body read.
type jsonBodyDecode struct {
	strict     bool
	allowEmpty bool
}

// jsonBodyStrict refuses a field the target does not name.
func jsonBodyStrict() jsonBodyOption {
	return func(o *jsonBodyDecode) { o.strict = true }
}

// jsonBodyAllowEmpty reads an empty body as no body at all: the first Decode's
// io.EOF is not a failure and the target stays as the caller declared it.
func jsonBodyAllowEmpty() jsonBodyOption {
	return func(o *jsonBodyDecode) { o.allowEmpty = true }
}

// decodeJSONBody reads exactly one JSON document from r.Body into dst.
//
// The body is read through http.MaxBytesReader, so a body past limit is refused
// as errJSONBodyTooLarge rather than cut in half and reported as a malformed
// document. A second document — or any byte after the first — is refused as
// errJSONTrailing instead of being silently dropped: one request carries one
// document, and a request that carried two leaves the caller unable to tell
// which one took effect. Anything else is the decoder's own error, handed back
// unchanged so the handler keeps the sentence it already answers with.
//
// w is the ResponseWriter the read budget is handed to. http.MaxBytesReader
// uses it only to tell the server to close the connection after an oversized
// body, so a caller with no writer of its own — a decoder helper whose callers
// answer in their own shape — may pass nil; the refusal and its classification
// are the same either way.
func decodeJSONBody(w http.ResponseWriter, r *http.Request, limit int64, dst any, opts ...jsonBodyOption) error {
	var cfg jsonBodyDecode
	for _, opt := range opts {
		opt(&cfg)
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	if cfg.strict {
		decoder.DisallowUnknownFields()
	}
	if err := decoder.Decode(dst); err != nil {
		if isJSONBodyTooLarge(err) {
			return errJSONBodyTooLarge
		}
		if cfg.allowEmpty && errors.Is(err, io.EOF) {
			return nil
		}
		return err
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		if isJSONBodyTooLarge(err) {
			return errJSONBodyTooLarge
		}
		return errJSONTrailing
	}
	return nil
}

// isJSONBodyTooLarge reports whether the read budget, not the document, is what
// stopped the decode.
func isJSONBodyTooLarge(err error) bool {
	var tooLarge *http.MaxBytesError
	return errors.As(err, &tooLarge)
}

// jsonBodyStatus is how a failed body read reads on the wire: a body past its
// budget is 413, a second document is 400 trailing JSON content, and any other
// parse failure is 400 with fallback — or with the decoder's own sentence when
// the handler has no wording of its own. classified says the failure was one of
// the two body-level refusals, so a handler that answers in its own shape can
// render them verbatim instead of rewording them.
func jsonBodyStatus(err error, fallback string) (status int, message string, classified bool) {
	switch {
	case errors.Is(err, errJSONBodyTooLarge):
		return http.StatusRequestEntityTooLarge, errJSONBodyTooLarge.Error(), true
	case errors.Is(err, errJSONTrailing):
		return http.StatusBadRequest, errJSONTrailing.Error(), true
	}
	if fallback == "" {
		return http.StatusBadRequest, err.Error(), false
	}
	return http.StatusBadRequest, fallback, false
}

// writeJSONBodyError answers a failed decodeJSONBody in the plain-text shape
// the configuration handlers answer in: pass the sentence the handler already
// replies with for a body it could not read, or "" where that sentence is the
// decoder's own.
func writeJSONBodyError(w http.ResponseWriter, err error, fallback string) {
	status, message, _ := jsonBodyStatus(err, fallback)
	http.Error(w, message, status)
}
```

<!-- NEW FILE pkg/gateway/json_body_test.go -->
```go
package gateway

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// jsonBodyRequest builds a request that carries raw as its body, the way a
// client that mis-encoded its JSON would send it.
func jsonBodyRequest(raw string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "/api/probe", strings.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	return req
}

// jsonBodyTarget is the shape a configuration handler decodes into.
type jsonBodyTarget struct {
	Name   string `json:"name"`
	Pinned bool   `json:"pinned"`
}

func TestDecodeJSONBodyReadsOneDocument(t *testing.T) {
	var in jsonBodyTarget
	rec := httptest.NewRecorder()
	err := decodeJSONBody(rec, jsonBodyRequest(`{"name":"alpha","pinned":true}`), jsonBodyLimitSmall, &in)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if in.Name != "alpha" || !in.Pinned {
		t.Fatalf("decoded %+v, want name alpha and pinned", in)
	}
}

func TestDecodeJSONBodyRefusesTrailingDocument(t *testing.T) {
	var in jsonBodyTarget
	rec := httptest.NewRecorder()
	err := decodeJSONBody(rec, jsonBodyRequest(`{"name":"alpha"}{"name":"beta"}`), jsonBodyLimitSmall, &in)
	if !errors.Is(err, errJSONTrailing) {
		t.Fatalf("err = %v, want %v", err, errJSONTrailing)
	}
}

func TestDecodeJSONBodyRefusesOversizeBody(t *testing.T) {
	var in jsonBodyTarget
	rec := httptest.NewRecorder()
	raw := `{"name":"` + strings.Repeat("a", 1<<12) + `"}`
	err := decodeJSONBody(rec, jsonBodyRequest(raw), 1024, &in)
	if !errors.Is(err, errJSONBodyTooLarge) {
		t.Fatalf("err = %v, want %v", err, errJSONBodyTooLarge)
	}
}

func TestDecodeJSONBodyRefusesOversizeTrailingBody(t *testing.T) {
	var in jsonBodyTarget
	rec := httptest.NewRecorder()
	raw := `{"name":"alpha"}` + strings.Repeat(" ", 1<<12)
	err := decodeJSONBody(rec, jsonBodyRequest(raw), 1<<8, &in)
	if !errors.Is(err, errJSONBodyTooLarge) {
		t.Fatalf("err = %v, want %v", err, errJSONBodyTooLarge)
	}
	if in.Name != "alpha" {
		t.Fatalf("the first document did not decode: %+v", in)
	}
}

func TestDecodeJSONBodyReportsMalformedBody(t *testing.T) {
	var in jsonBodyTarget
	rec := httptest.NewRecorder()
	err := decodeJSONBody(rec, jsonBodyRequest(`{"name":`), jsonBodyLimitSmall, &in)
	if err == nil {
		t.Fatal("a truncated document decoded")
	}
	if errors.Is(err, errJSONTrailing) || errors.Is(err, errJSONBodyTooLarge) {
		t.Fatalf("a malformed body was classified as a body-level refusal: %v", err)
	}
}

func TestDecodeJSONBodyEmptyBody(t *testing.T) {
	var in jsonBodyTarget
	rec := httptest.NewRecorder()
	err := decodeJSONBody(rec, jsonBodyRequest(""), jsonBodyLimitSmall, &in)
	if !errors.Is(err, io.EOF) {
		t.Fatalf("err = %v, want io.EOF", err)
	}
	rec = httptest.NewRecorder()
	in = jsonBodyTarget{}
	err = decodeJSONBody(rec, jsonBodyRequest("   "), jsonBodyLimitSmall, &in, jsonBodyAllowEmpty())
	if err != nil {
		t.Fatalf("an empty body was refused under jsonBodyAllowEmpty: %v", err)
	}
	if in.Name != "" || in.Pinned {
		t.Fatalf("an empty body changed the target: %+v", in)
	}
}

func TestDecodeJSONBodyStrictRefusesUnknownField(t *testing.T) {
	var in jsonBodyTarget
	rec := httptest.NewRecorder()
	err := decodeJSONBody(rec, jsonBodyRequest(`{"name":"alpha","surprise":1}`), jsonBodyLimitSmall, &in, jsonBodyStrict())
	if err == nil {
		t.Fatal("an unknown field decoded under jsonBodyStrict")
	}
	if !strings.Contains(err.Error(), "unknown field") {
		t.Fatalf("err = %v, want an unknown field refusal", err)
	}
}

func TestJSONBodyStatusClassifies(t *testing.T) {
	status, message, classified := jsonBodyStatus(errJSONBodyTooLarge, "json")
	if status != http.StatusRequestEntityTooLarge || message != "request body too large" || !classified {
		t.Fatalf("too large: %d %q %v", status, message, classified)
	}
	status, message, classified = jsonBodyStatus(errJSONTrailing, "json")
	if status != http.StatusBadRequest || message != "trailing JSON content" || !classified {
		t.Fatalf("trailing: %d %q %v", status, message, classified)
	}
	parse := errors.New("invalid character 'x'")
	status, message, classified = jsonBodyStatus(parse, "json")
	if status != http.StatusBadRequest || message != "json" || classified {
		t.Fatalf("plain with fallback: %d %q %v", status, message, classified)
	}
	status, message, classified = jsonBodyStatus(parse, "")
	if status != http.StatusBadRequest || message != parse.Error() || classified {
		t.Fatalf("plain without fallback: %d %q %v", status, message, classified)
	}
}

func TestWriteJSONBodyErrorAnswersTheClassification(t *testing.T) {
	rec := httptest.NewRecorder()
	writeJSONBodyError(rec, errJSONBodyTooLarge, "json")
	if rec.Code != http.StatusRequestEntityTooLarge || strings.TrimSpace(rec.Body.String()) != "request body too large" {
		t.Fatalf("too large: %d %q", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	writeJSONBodyError(rec, errJSONTrailing, "json")
	if rec.Code != http.StatusBadRequest || strings.TrimSpace(rec.Body.String()) != "trailing JSON content" {
		t.Fatalf("trailing: %d %q", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	writeJSONBodyError(rec, errors.New("invalid character 'x'"), "json")
	if rec.Code != http.StatusBadRequest || strings.TrimSpace(rec.Body.String()) != "json" {
		t.Fatalf("fallback: %d %q", rec.Code, rec.Body.String())
	}
}
```

本步结束后累计补丁块数 = **5**。

**Verify**：

```bash
cd "$TREE" && gofmt -l pkg/gateway/ && go_env go vet -tags fts5 ./pkg/gateway && go_env go test -tags fts5 ./pkg/gateway -count=1 -v \
  -run '^TestDecodeJSONBody.*$|^TestJSONBodyStatusClassifies$|^TestWriteJSONBodyErrorAnswersTheClassification$' \
  > /tmp/plan642-helper.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/plan642-helper.log; grep -c '^--- FAIL:' /tmp/plan642-helper.log; ! grep -q 'no tests to run' /tmp/plan642-helper.log
```

预期：gofmt 无输出；vet exit 0；`grep -c '^--- PASS:'` 恰等于 **9**；`grep -c '^--- FAIL:'` 为 **0**。

### Step 3: `pkg/gateway/agents_api.go` 两处（`handlePrimaryAgentSwitch` 解码段 + `decodePrimaryAgentBody`）并删掉不再使用的 `"io"` import

本步把 `agents_api.go` 的两处解码改调 helper：`handlePrimaryAgentSwitch` 补上 64 KiB 上限（原来无上限）与 413/尾随分类；`decodePrimaryAgentBody` 内部回落到同一 helper（strict + 64 KiB，响应形状与文案不变，只有「超预算」从 400 变 413、尾随文案逐字不变）；转换后 `"io"` 在该文件不再被使用（只剩 `io.EOF` 那一处，随块删除），因此最后一块删掉 import 行。

<!-- EDIT pkg/gateway/agents_api.go -->
Find:
```go
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
```
Replace:
```go
	if err := decodeJSONBody(w, r, jsonBodyLimitSmall, &req); err != nil {
		writeJSONBodyError(w, err, "")
		return
	}
```

<!-- EDIT pkg/gateway/agents_api.go -->
Find:
```go
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16))
	dec.DisallowUnknownFields()
	if err := dec.Decode(req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return false
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		http.Error(w, "trailing JSON content", http.StatusBadRequest)
		return false
	}
	return true
```
Replace:
```go
	if err := decodeJSONBody(w, r, jsonBodyLimitSmall, req, jsonBodyStrict()); err != nil {
		writeJSONBodyError(w, err, "")
		return false
	}
	return true
```

<!-- EDIT pkg/gateway/agents_api.go -->
Find:
```go
	"io"
	"log"
```
Replace:
```go
	"log"
```

本步结束后累计补丁块数 = **8**。

**Verify**：

```bash
cd "$TREE" && gofmt -l pkg/gateway/ && go_env go vet -tags fts5 ./pkg/gateway && go_env go test -tags fts5 ./pkg/gateway -count=1 -v \
  -run '^TestDecodePrimaryAgentBodyRefusesOversizeAndTrailingDocument$' \
  > /tmp/plan642-step3.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/plan642-step3.log; ! grep -q 'no tests to run' /tmp/plan642-step3.log
```

预期：gofmt 无输出；vet exit 0；`--- PASS:` 恰等于 **1**（红转绿）。

### Step 4: `pkg/gateway/api_extra_approvals.go` 九处（六处裸/LimitReader：`handleActionsAsk` / `handleActionsAnswer` / `handleActionsApprove` / `handleActionPlanReview` / `handleActionsDeny` / `handleProjectPermissionUpdate`；三处 D 组已带预算：`handleApprovalDefaultPut` / `handleBatchSandboxDefaultPut` / `handleSessionPreset`）并删掉 `"io"` import

`handleActionsApprove` 用自己的第二段 `Decode` 改由 helper 完成（`jsonBodyAllowEmpty()`：空 body 仍放行；尾随文案收敛为 `trailing JSON content`，状态码仍 400）；`handleActionsDeny` 是 4 处忽略站点之一，写成 `_ = decodeJSONBody(...)`（只加界）；`handleProjectPermissionUpdate` 原 1 MiB 预算不变、`json` 固定文案不变；D 组三处（`4096` 预算、`err.Error()` 文案）预算与文案不变，新增尾随 400 与超预算 413。

<!-- EDIT pkg/gateway/api_extra_approvals.go -->
Find:
```go
	if err := json.NewDecoder(r.Body).Decode(&form); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
```
Replace:
```go
	if err := decodeJSONBody(w, r, jsonBodyLimitDefault, &form); err != nil {
		writeJSONBodyError(w, err, "")
		return
	}
```

<!-- EDIT pkg/gateway/api_extra_approvals.go -->
Find:
```go
	if err := json.NewDecoder(r.Body).Decode(&ans); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
```
Replace:
```go
	if err := decodeJSONBody(w, r, jsonBodyLimitDefault, &ans); err != nil {
		writeJSONBodyError(w, err, "")
		return
	}
```

<!-- EDIT pkg/gateway/api_extra_approvals.go -->
Find:
```go
	decoder := json.NewDecoder(r.Body)
	decodeErr := decoder.Decode(&body)
	if decodeErr != nil && !errors.Is(decodeErr, io.EOF) {
		http.Error(w, decodeErr.Error(), http.StatusBadRequest)
		return
	}
	if decodeErr == nil {
		var trailing json.RawMessage
		if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
			http.Error(w, "approval request must contain exactly one JSON value", http.StatusBadRequest)
			return
		}
	}
```
Replace:
```go
	if err := decodeJSONBody(w, r, jsonBodyLimitSmall, &body, jsonBodyAllowEmpty()); err != nil {
		writeJSONBodyError(w, err, "")
		return
	}
```

<!-- EDIT pkg/gateway/api_extra_approvals.go -->
Find:
```go
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
```
Replace:
```go
	if err := decodeJSONBody(w, r, jsonBodyLimitDefault, &body); err != nil {
		writeJSONBodyError(w, err, "")
		return
	}
```

<!-- EDIT pkg/gateway/api_extra_approvals.go -->
Find:
```go
	_ = json.NewDecoder(r.Body).Decode(&body)
```
Replace:
```go
	_ = decodeJSONBody(w, r, jsonBodyLimitDefault, &body)
```

<!-- EDIT pkg/gateway/api_extra_approvals.go -->
Find:
```go
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&u); err != nil {
		http.Error(w, "json", http.StatusBadRequest)
		return
	}
```
Replace:
```go
	if err := decodeJSONBody(w, r, jsonBodyLimitDefault, &u); err != nil {
		writeJSONBodyError(w, err, "json")
		return
	}
```

<!-- EDIT pkg/gateway/api_extra_approvals.go -->
Find:
```go
	var req struct {
		Preset string `json:"preset"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
```
Replace:
```go
	var req struct {
		Preset string `json:"preset"`
	}
	if err := decodeJSONBody(w, r, 4096, &req); err != nil {
		writeJSONBodyError(w, err, "")
		return
	}
```

<!-- EDIT pkg/gateway/api_extra_approvals.go -->
Find:
```go
	var req struct {
		SandboxDefault *bool `json:"sandbox_default"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
```
Replace:
```go
	var req struct {
		SandboxDefault *bool `json:"sandbox_default"`
	}
	if err := decodeJSONBody(w, r, 4096, &req); err != nil {
		writeJSONBodyError(w, err, "")
		return
	}
```

<!-- EDIT pkg/gateway/api_extra_approvals.go -->
Find:
```go
	var req struct {
		SessionID string `json:"session_id"`
		Preset    string `json:"preset"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
```
Replace:
```go
	var req struct {
		SessionID string `json:"session_id"`
		Preset    string `json:"preset"`
	}
	if err := decodeJSONBody(w, r, 4096, &req); err != nil {
		writeJSONBodyError(w, err, "")
		return
	}
```

<!-- EDIT pkg/gateway/api_extra_approvals.go -->
Find:
```go
	"io"
	"log/slog"
```
Replace:
```go
	"log/slog"
```

本步结束后累计补丁块数 = **18**。

**Verify**：

```bash
cd "$TREE" && gofmt -l pkg/gateway/ && go_env go vet -tags fts5 ./pkg/gateway && go_env go test -tags fts5 ./pkg/gateway -count=1 -run '^TestApproval|^TestActions' > /tmp/plan642-step4.log 2>&1; echo "exit=$?"; grep -E '^(ok|FAIL|---)' /tmp/plan642-step4.log | head -5
```

预期：gofmt 无输出；vet exit 0；`ok`（该文件相关既有测试全绿；若该正则一个用例都没匹配上，`ok` 仍表示整包编译通过，Step 22 有整包回归兜底）。

### Step 5: `pkg/gateway/api_extra_lsp.go` 四处（`handleLSPRecommendationsReset` / `handleLSPRecommendationDecision` / `lspServerActionInput` / `handleProjectLSPConsent`）并删掉 `"io"` 与 `"encoding/json"` import

三处裸解码补 64 KiB 上限、固定文案 `bad request` / `invalid choice` 不变；`lspServerActionInput` 的错误分支保持 `return "", nil, false`；`handleProjectLSPConsent` 原 1 MiB 不变。该文件转换后 `json.` 只剩解码（全部换成 helper），`io.` 只剩 `io.LimitReader`，故两个 import 都删。

<!-- EDIT pkg/gateway/api_extra_lsp.go -->
Find:
```go
	var in struct {
		SessionID string `json:"session_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
```
Replace:
```go
	var in struct {
		SessionID string `json:"session_id"`
	}
	if err := decodeJSONBody(w, r, jsonBodyLimitSmall, &in); err != nil {
		writeJSONBodyError(w, err, "bad request")
		return
	}
```

<!-- EDIT pkg/gateway/api_extra_lsp.go -->
Find:
```go
	var in struct {
		Choice    string `json:"choice"`
		SessionID string `json:"session_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "invalid choice", http.StatusBadRequest)
		return
	}
```
Replace:
```go
	var in struct {
		Choice    string `json:"choice"`
		SessionID string `json:"session_id"`
	}
	if err := decodeJSONBody(w, r, jsonBodyLimitSmall, &in); err != nil {
		writeJSONBodyError(w, err, "invalid choice")
		return
	}
```

<!-- EDIT pkg/gateway/api_extra_lsp.go -->
Find:
```go
		ID        string `json:"id"`
		SessionID string `json:"session_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return "", nil, false
	}
```
Replace:
```go
		ID        string `json:"id"`
		SessionID string `json:"session_id"`
	}
	if err := decodeJSONBody(w, r, jsonBodyLimitSmall, &in); err != nil {
		writeJSONBodyError(w, err, "bad request")
		return "", nil, false
	}
```

<!-- EDIT pkg/gateway/api_extra_lsp.go -->
Find:
```go
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
```
Replace:
```go
	if err := decodeJSONBody(w, r, jsonBodyLimitDefault, &body); err != nil {
		writeJSONBodyError(w, err, "")
		return
	}
```

<!-- EDIT pkg/gateway/api_extra_lsp.go -->
Find:
```go
	"io"
	"net/http"
```
Replace:
```go
	"net/http"
```

<!-- EDIT pkg/gateway/api_extra_lsp.go -->
Find:
```go
	"encoding/json"
	"errors"
```
Replace:
```go
	"errors"
```

本步结束后累计补丁块数 = **24**。

**Verify**：

```bash
cd "$TREE" && gofmt -l pkg/gateway/ && go_env go vet -tags fts5 ./pkg/gateway && echo vet-ok
```

预期：gofmt 无输出；`vet-ok`（整包编译通过）。

### Step 6: `pkg/gateway/api_extra_projects.go` 五处（`handleProjectsCreate` / `handleProjectOne` PATCH / `handleProjectPin` / `handleProjectSessionsCreate` / `handleCronPreview`）

前两处 1 MiB 不变；`handleProjectPin` 与 `handleProjectSessionsCreate` 是忽略站点（`_ = decodeJSONBody(...)`，原 64 KiB 不变）；`handleCronPreview` 保留 `4096` 字面量预算（不改数值）。该文件的 `io.ReadAll(http.MaxBytesReader(…))` 仍在用 `io`，import 不动。

<!-- EDIT pkg/gateway/api_extra_projects.go -->
Find:
```go
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
```
Replace:
```go
	if err := decodeJSONBody(w, r, jsonBodyLimitDefault, &body); err != nil {
		writeJSONBodyError(w, err, "")
		return
	}
```

<!-- EDIT pkg/gateway/api_extra_projects.go -->
Find:
```go
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
```
Replace:
```go
		if err := decodeJSONBody(w, r, jsonBodyLimitDefault, &body); err != nil {
			writeJSONBodyError(w, err, "")
			return
		}
```

<!-- EDIT pkg/gateway/api_extra_projects.go -->
Find:
```go
	var body struct {
		Pinned bool `json:"pinned"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&body)
```
Replace:
```go
	var body struct {
		Pinned bool `json:"pinned"`
	}
	_ = decodeJSONBody(w, r, jsonBodyLimitSmall, &body)
```

<!-- EDIT pkg/gateway/api_extra_projects.go -->
Find:
```go
		ExternalRef string `json:"external_ref"`
		// Origin says which door the task came in by (api | web), default api.
		Origin string `json:"origin"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&body)
```
Replace:
```go
		ExternalRef string `json:"external_ref"`
		// Origin says which door the task came in by (api | web), default api.
		Origin string `json:"origin"`
	}
	_ = decodeJSONBody(w, r, jsonBodyLimitSmall, &body)
```

<!-- EDIT pkg/gateway/api_extra_projects.go -->
Find:
```go
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
```
Replace:
```go
	if err := decodeJSONBody(w, r, 4096, &body); err != nil {
		writeJSONBodyError(w, err, "")
		return
	}
```

本步结束后累计补丁块数 = **29**。

**Verify**：

```bash
cd "$TREE" && gofmt -l pkg/gateway/ && go_env go vet -tags fts5 ./pkg/gateway && echo vet-ok
```

### Step 7: `pkg/gateway/api_extra_sessions.go` 三处（`handleChatSessionCreate` / `handleChatSessionTitle` / `handleChatSessionModelPut`）并删掉 `"io"` import

`handleChatSessionCreate` 是忽略站点（原 1 MiB 不变）；另外两处 1 MiB 不变，`json` 与 `err.Error()` 文案各自不变。该文件 `io.` 只剩这三处 `LimitReader`，故删 import。

<!-- EDIT pkg/gateway/api_extra_sessions.go -->
Find:
```go
	_ = json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body)
```
Replace:
```go
	_ = decodeJSONBody(w, r, jsonBodyLimitDefault, &body)
```

<!-- EDIT pkg/gateway/api_extra_sessions.go -->
Find:
```go
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
		http.Error(w, "json", http.StatusBadRequest)
		return
	}
```
Replace:
```go
	if err := decodeJSONBody(w, r, jsonBodyLimitDefault, &body); err != nil {
		writeJSONBodyError(w, err, "json")
		return
	}
```

<!-- EDIT pkg/gateway/api_extra_sessions.go -->
Find:
```go
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
```
Replace:
```go
	if err := decodeJSONBody(w, r, jsonBodyLimitDefault, &body); err != nil {
		writeJSONBodyError(w, err, "")
		return
	}
```

<!-- EDIT pkg/gateway/api_extra_sessions.go -->
Find:
```go
	"io"
	"net/http"
```
Replace:
```go
	"net/http"
```

本步结束后累计补丁块数 = **33**。

**Verify**：

```bash
cd "$TREE" && gofmt -l pkg/gateway/ && go_env go vet -tags fts5 ./pkg/gateway && echo vet-ok
```

### Step 8: `pkg/gateway/api_extra_settings.go` 九处（八处裸解码：worker event / config file PUT / channels PUT / hooks PUT / cron jobs POST / cron job PUT / heartbeat PUT / `patchSettings`；一处 D 组已带预算：`handleCronSettings` PUT）+ `api_routes_test.go` 的一条断言更新

八处裸解码补 1 MiB 上限，固定错误形状不变（前四处 `err.Error()`，`patchSettings` 走 `writeSettingsJSON`）；`patchSettings` 用 `jsonBodyStatus(err, "请求格式不正确")` 保留原句，超预算/尾随分别答 413 / 400 且仍然包在 `settingsPatchError{Message: …}` 里。`handleCronSettings` PUT（D4）`4096` 预算不变、`err.Error()` 文案不变，新增尾随 400 与超预算 413；本步第 9 块把 `pkg/gateway/api_routes_test.go` 里 `TestCronSettingsPutBoundsRequestBody` 的那一条断言从 `400`/`want 400` 更新为 `http.StatusRequestEntityTooLarge`/`want 413`（Owner decisions 10，**契约更新非放宽**；该断言在第 10 块落地前是红的），第 10 块是 `handleCronSettings` 的生产块。该文件不 import `io`，无 import 变动。

<!-- EDIT pkg/gateway/api_extra_settings.go -->
Find:
```go
	if err := json.NewDecoder(r.Body).Decode(&ev); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
```
Replace:
```go
	if err := decodeJSONBody(w, r, jsonBodyLimitDefault, &ev); err != nil {
		writeJSONBodyError(w, err, "")
		return
	}
```

<!-- EDIT pkg/gateway/api_extra_settings.go -->
Find:
```go
		})
	case http.MethodPut:
		var req struct {
			YAML string `json:"yaml"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
```
Replace:
```go
		})
	case http.MethodPut:
		var req struct {
			YAML string `json:"yaml"`
		}
		if err := decodeJSONBody(w, r, jsonBodyLimitDefault, &req); err != nil {
			writeJSONBodyError(w, err, "")
			return
		}
```

<!-- EDIT pkg/gateway/api_extra_settings.go -->
Find:
```go
		if err := json.NewDecoder(r.Body).Decode(&section); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
```
Replace:
```go
		if err := decodeJSONBody(w, r, jsonBodyLimitDefault, &section); err != nil {
			writeJSONBodyError(w, err, "")
			return
		}
```

<!-- EDIT pkg/gateway/api_extra_settings.go -->
Find:
```go
		var req struct {
			Hooks config.HooksSettings `json:"hooks"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
```
Replace:
```go
		var req struct {
			Hooks config.HooksSettings `json:"hooks"`
		}
		if err := decodeJSONBody(w, r, jsonBodyLimitDefault, &req); err != nil {
			writeJSONBodyError(w, err, "")
			return
		}
```

<!-- EDIT pkg/gateway/api_extra_settings.go -->
Find:
```go
		})
	case http.MethodPost:
		var req cronJobRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
```
Replace:
```go
		})
	case http.MethodPost:
		var req cronJobRequest
		if err := decodeJSONBody(w, r, jsonBodyLimitDefault, &req); err != nil {
			writeJSONBodyError(w, err, "")
			return
		}
```

<!-- EDIT pkg/gateway/api_extra_settings.go -->
Find:
```go
		writeAgentsJSON(w, job)
	case http.MethodPut:
		var req cronJobRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
```
Replace:
```go
		writeAgentsJSON(w, job)
	case http.MethodPut:
		var req cronJobRequest
		if err := decodeJSONBody(w, r, jsonBodyLimitDefault, &req); err != nil {
			writeJSONBodyError(w, err, "")
			return
		}
```

<!-- EDIT pkg/gateway/api_extra_settings.go -->
Find:
```go
		var req struct {
			SessionID   string `json:"session_id"`
			IntervalSec int    `json:"interval_seconds"`
			Prompt      string `json:"prompt"`
			Paused      bool   `json:"paused"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
```
Replace:
```go
		var req struct {
			SessionID   string `json:"session_id"`
			IntervalSec int    `json:"interval_seconds"`
			Prompt      string `json:"prompt"`
			Paused      bool   `json:"paused"`
		}
		if err := decodeJSONBody(w, r, jsonBodyLimitDefault, &req); err != nil {
			writeJSONBodyError(w, err, "")
			return
		}
```

<!-- EDIT pkg/gateway/api_extra_settings.go -->
Find:
```go
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeSettingsJSON(w, http.StatusBadRequest, settingsPatchError{Message: "请求格式不正确"})
		return
	}
```
Replace:
```go
	if err := decodeJSONBody(w, r, jsonBodyLimitDefault, &req); err != nil {
		status, message, _ := jsonBodyStatus(err, "请求格式不正确")
		writeSettingsJSON(w, status, settingsPatchError{Message: message})
		return
	}
```

<!-- EDIT pkg/gateway/api_routes_test.go -->
Find:
```go
	rec := cronRequest(t, s, http.MethodPut, "/api/cron-settings", strings.Repeat("x", 8192), s.handleCronSettings)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("oversized body = %d %s, want 400", rec.Code, rec.Body.String())
	}
```
Replace:
```go
	rec := cronRequest(t, s, http.MethodPut, "/api/cron-settings", strings.Repeat("x", 8192), s.handleCronSettings)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body = %d %s, want 413", rec.Code, rec.Body.String())
	}
```

<!-- EDIT pkg/gateway/api_extra_settings.go -->
Find:
```go
	case http.MethodPut:
		var req struct {
			RetentionDays *int `json:"retention_days"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
```
Replace:
```go
	case http.MethodPut:
		var req struct {
			RetentionDays *int `json:"retention_days"`
		}
		if err := decodeJSONBody(w, r, 4096, &req); err != nil {
			writeJSONBodyError(w, err, "")
			return
		}
```

本步结束后累计补丁块数 = **43**。

**Verify**：

```bash
cd "$TREE" && gofmt -l pkg/gateway/ && go_env go vet -tags fts5 ./pkg/gateway && go_env go test -tags fts5 ./pkg/gateway -count=1 -v \
  -run '^TestCronSettings.*$' > /tmp/plan642-step8.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/plan642-step8.log; grep -c '^--- FAIL:' /tmp/plan642-step8.log
```

预期：gofmt 无输出；vet exit 0；`--- PASS:` 恰等于 **2**（`TestCronSettingsRoundTrip` + `TestCronSettingsPutBoundsRequestBody`，后者断言已更新为 413），`--- FAIL:` 为 **0**。

### Step 9: `pkg/gateway/api_extra_skills.go` 四处（`handleSkillsCreateWith` / `handleSkillsUpdateWith` / `handleSkillsToggleWith` / `handleSkillsInstallWith`）

四处都原无上限：前两处装 SKILL.md 正文用 1 MiB；后两处只装路径与引用用 64 KiB。文案一律保持 `err.Error()`。

<!-- EDIT pkg/gateway/api_extra_skills.go -->
Find:
```go
		Name    string `json:"name"`
		Content string `json:"content"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
```
Replace:
```go
		Name    string `json:"name"`
		Content string `json:"content"`
	}
	if err := decodeJSONBody(w, r, jsonBodyLimitDefault, &body); err != nil {
		writeJSONBodyError(w, err, "")
		return
	}
```

<!-- EDIT pkg/gateway/api_extra_skills.go -->
Find:
```go
	var body struct {
		Content string `json:"content"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
```
Replace:
```go
	var body struct {
		Content string `json:"content"`
	}
	if err := decodeJSONBody(w, r, jsonBodyLimitDefault, &body); err != nil {
		writeJSONBodyError(w, err, "")
		return
	}
```

<!-- EDIT pkg/gateway/api_extra_skills.go -->
Find:
```go
	var body struct {
		EnabledPaths []string `json:"enabled_paths"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
```
Replace:
```go
	var body struct {
		EnabledPaths []string `json:"enabled_paths"`
	}
	if err := decodeJSONBody(w, r, jsonBodyLimitSmall, &body); err != nil {
		writeJSONBodyError(w, err, "")
		return
	}
```

<!-- EDIT pkg/gateway/api_extra_skills.go -->
Find:
```go
		Name      string `json:"name"`
		SessionID string `json:"session_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
```
Replace:
```go
		Name      string `json:"name"`
		SessionID string `json:"session_id"`
	}
	if err := decodeJSONBody(w, r, jsonBodyLimitSmall, &body); err != nil {
		writeJSONBodyError(w, err, "")
		return
	}
```

本步结束后累计补丁块数 = **47**。

**Verify**：

```bash
cd "$TREE" && gofmt -l pkg/gateway/ && go_env go vet -tags fts5 ./pkg/gateway && echo vet-ok
```

### Step 10: `pkg/gateway/api_extra_subagents.go` 四处（`handleSubagentInput` / `handleSubagentQueuedInput` / `handleSessionRewind` / `handleSessionFileChangesRevert`）

四处都在 `if r.Body != nil { … }` 里（这层 nil 判断原样保留）。前两处装 message 文本用 1 MiB，后两处只装 id/path 用 64 KiB。文案保持 `err.Error()`。

<!-- EDIT pkg/gateway/api_extra_subagents.go -->
Find:
```go
	var req subagentInputRequest
	if r.Body != nil {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
```
Replace:
```go
	var req subagentInputRequest
	if r.Body != nil {
		if err := decodeJSONBody(w, r, jsonBodyLimitDefault, &req); err != nil {
			writeJSONBodyError(w, err, "")
			return
		}
```

<!-- EDIT pkg/gateway/api_extra_subagents.go -->
Find:
```go
	var req runInputRequest
	if r.Body != nil {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
```
Replace:
```go
	var req runInputRequest
	if r.Body != nil {
		if err := decodeJSONBody(w, r, jsonBodyLimitDefault, &req); err != nil {
			writeJSONBodyError(w, err, "")
			return
		}
```

<!-- EDIT pkg/gateway/api_extra_subagents.go -->
Find:
```go
	var req rewindRequest
	if r.Body != nil {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
```
Replace:
```go
	var req rewindRequest
	if r.Body != nil {
		if err := decodeJSONBody(w, r, jsonBodyLimitSmall, &req); err != nil {
			writeJSONBodyError(w, err, "")
			return
		}
```

<!-- EDIT pkg/gateway/api_extra_subagents.go -->
Find:
```go
	}
	if r.Body != nil {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
```
Replace:
```go
	}
	if r.Body != nil {
		if err := decodeJSONBody(w, r, jsonBodyLimitSmall, &req); err != nil {
			writeJSONBodyError(w, err, "")
			return
		}
```

本步结束后累计补丁块数 = **51**。

**Verify**：

```bash
cd "$TREE" && gofmt -l pkg/gateway/ && go_env go vet -tags fts5 ./pkg/gateway && echo vet-ok
```

### Step 11: `pkg/gateway/api_extra_workspace.go` 两处（`handlePermissionEvaluate` / `handlePermissionUpdate`）

原 1 MiB 预算不变，固定文案 `json` 不变。该文件仍用 `io.Reader`/`io.Copy`，import 不动。

<!-- EDIT pkg/gateway/api_extra_workspace.go -->
Find:
```go
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
		http.Error(w, "json", http.StatusBadRequest)
		return
	}
```
Replace:
```go
	if err := decodeJSONBody(w, r, jsonBodyLimitDefault, &body); err != nil {
		writeJSONBodyError(w, err, "json")
		return
	}
```

<!-- EDIT pkg/gateway/api_extra_workspace.go -->
Find:
```go
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&u); err != nil {
		http.Error(w, "json", http.StatusBadRequest)
		return
	}
```
Replace:
```go
	if err := decodeJSONBody(w, r, jsonBodyLimitDefault, &u); err != nil {
		writeJSONBodyError(w, err, "json")
		return
	}
```

本步结束后累计补丁块数 = **53**。

**Verify**：

```bash
cd "$TREE" && gofmt -l pkg/gateway/ && go_env go vet -tags fts5 ./pkg/gateway && echo vet-ok
```

### Step 12: `pkg/gateway/files_write.go` 两处（`handleWorkspaceWrite` 的 610/638 契约段 + `handleWorkspaceRename`）并删掉 `"encoding/json"` import

`handleWorkspaceWrite` 的 21 行 `MaxBytesReader` + 双 `Decode` 换成一次 `decodeJSONBody(w, r, limit, &body)`，`limit := int64(6*workspaceFileMaxBytes + (1 << 16))` 与它前面的注释原样保留，响应逐字不变（413/400 trailing/400 `err.Error()`）；`handleWorkspaceRename` 补 64 KiB 上限。转换后该文件 `json.` 只剩这两处解码，故删 `"encoding/json"`（`io` 仍被 `io.ReadFull`/`io.SeekStart` 使用，保留）。

<!-- EDIT pkg/gateway/files_write.go -->
Find:
```go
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
Replace:
```go
	if err := decodeJSONBody(w, r, limit, &body); err != nil {
		writeJSONBodyError(w, err, "")
		return
	}
```

<!-- EDIT pkg/gateway/files_write.go -->
Find:
```go
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
```
Replace:
```go
	if err := decodeJSONBody(w, r, jsonBodyLimitSmall, &body); err != nil {
		writeJSONBodyError(w, err, "")
		return
	}
```

<!-- EDIT pkg/gateway/files_write.go -->
Find:
```go
	"encoding/json"
	"errors"
```
Replace:
```go
	"errors"
```

本步结束后累计补丁块数 = **56**。

**Verify**：

```bash
cd "$TREE" && gofmt -l pkg/gateway/ && go_env go vet -tags fts5 ./pkg/gateway && go_env go test -tags fts5 ./pkg/gateway -count=1 -v \
  -run '^TestWorkspaceFileWrite.*$' > /tmp/plan642-step12.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/plan642-step12.log; grep -c '^--- FAIL:' /tmp/plan642-step12.log
```

预期：gofmt 无输出；vet exit 0；`--- PASS:` 恰等于 **2**，`--- FAIL:` 为 **0**。

### Step 13: `pkg/gateway/host_dirs.go` 两处（`handleHostDirCreate` / `handleHostTrust`）并删掉 `"io"` import

两处原 64 KiB 预算与固定文案 `json` 都不变；`handleHostTrust` 在 `case http.MethodPost:` 分支里（缩进两块），替换块保持同样缩进。该文件 `io.` 只剩这两个 `LimitReader`，故删 import。**本步让 Step 1 的三条 host_dirs 回归转绿。**

<!-- EDIT pkg/gateway/host_dirs.go -->
Find:
```go
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&body); err != nil {
		http.Error(w, "json", http.StatusBadRequest)
		return
	}
```
Replace:
```go
	if err := decodeJSONBody(w, r, jsonBodyLimitSmall, &body); err != nil {
		writeJSONBodyError(w, err, "json")
		return
	}
```

<!-- EDIT pkg/gateway/host_dirs.go -->
Find:
```go
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&body); err != nil {
			http.Error(w, "json", http.StatusBadRequest)
			return
		}
```
Replace:
```go
		if err := decodeJSONBody(w, r, jsonBodyLimitSmall, &body); err != nil {
			writeJSONBodyError(w, err, "json")
			return
		}
```

<!-- EDIT pkg/gateway/host_dirs.go -->
Find:
```go
	"io"
	"net/http"
```
Replace:
```go
	"net/http"
```

本步结束后累计补丁块数 = **59**。

**Verify**：

```bash
cd "$TREE" && gofmt -l pkg/gateway/ && go_env go vet -tags fts5 ./pkg/gateway && go_env go test -tags fts5 ./pkg/gateway -count=1 -v \
  -run '^TestHostDirCreateRefusesTrailingJSONBody$|^TestHostDirCreateRefusesOversizeBody$|^TestHostTrustRefusesTrailingJSONBody$|^TestHostDirsListsOnlyDirectories$|^TestHostTrustReadsAndWritesThreeStates$' \
  > /tmp/plan642-step13.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/plan642-step13.log; grep -c '^--- FAIL:' /tmp/plan642-step13.log
```

预期：gofmt 无输出；vet exit 0；`--- PASS:` 恰等于 **5**（3 条新回归 + 2 条既有 host 测试），`--- FAIL:` 为 **0**。

### Step 14: `pkg/gateway/mcp_oauth_api.go` 六处（PKCE start / PKCE finish / project MCP consent / server toggle / project servers consent / auto allow）并删掉 `"io"` import

`handleMCPServerToggle` 固定文案 `bad request` 不变；其余五处保持 `err.Error()`；三处原 1 MiB 预算不变，两处裸解码补 64 KiB。该文件 `io.` 只剩三个 `LimitReader`，故删 import。

<!-- EDIT pkg/gateway/mcp_oauth_api.go -->
Find:
```go
	}
	var body struct {
		ServerName string `json:"server_name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
```
Replace:
```go
	}
	var body struct {
		ServerName string `json:"server_name"`
	}
	if err := decodeJSONBody(w, r, jsonBodyLimitSmall, &body); err != nil {
		writeJSONBodyError(w, err, "")
		return
	}
```

<!-- EDIT pkg/gateway/mcp_oauth_api.go -->
Find:
```go
		ServerName string `json:"server_name"`
		State      string `json:"state"`
		Code       string `json:"code"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
```
Replace:
```go
		ServerName string `json:"server_name"`
		State      string `json:"state"`
		Code       string `json:"code"`
	}
	if err := decodeJSONBody(w, r, jsonBodyLimitSmall, &body); err != nil {
		writeJSONBodyError(w, err, "")
		return
	}
```

<!-- EDIT pkg/gateway/mcp_oauth_api.go -->
Find:
```go
		// and is required whenever decide is present: the decision is
		// recorded only against entries that still match them.
		Fingerprints []consentFingerprint `json:"fingerprints"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
```
Replace:
```go
		// and is required whenever decide is present: the decision is
		// recorded only against entries that still match them.
		Fingerprints []consentFingerprint `json:"fingerprints"`
	}
	if err := decodeJSONBody(w, r, jsonBodyLimitDefault, &body); err != nil {
		writeJSONBodyError(w, err, "")
		return
	}
```

<!-- EDIT pkg/gateway/mcp_oauth_api.go -->
Find:
```go
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
```
Replace:
```go
	if err := decodeJSONBody(w, r, jsonBodyLimitSmall, &in); err != nil {
		writeJSONBodyError(w, err, "bad request")
		return
	}
```

<!-- EDIT pkg/gateway/mcp_oauth_api.go -->
Find:
```go
		// AlwaysAllow turns the project's "always allow" switch on once both
		// kinds of the same answer were recorded.
		AlwaysAllow bool `json:"always_allow"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
```
Replace:
```go
		// AlwaysAllow turns the project's "always allow" switch on once both
		// kinds of the same answer were recorded.
		AlwaysAllow bool `json:"always_allow"`
	}
	if err := decodeJSONBody(w, r, jsonBodyLimitDefault, &body); err != nil {
		writeJSONBodyError(w, err, "")
		return
	}
```

<!-- EDIT pkg/gateway/mcp_oauth_api.go -->
Find:
```go
	var body struct {
		On bool `json:"on"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
```
Replace:
```go
	var body struct {
		On bool `json:"on"`
	}
	if err := decodeJSONBody(w, r, jsonBodyLimitDefault, &body); err != nil {
		writeJSONBodyError(w, err, "")
		return
	}
```

<!-- EDIT pkg/gateway/mcp_oauth_api.go -->
Find:
```go
	"io"
	"net/http"
```
Replace:
```go
	"net/http"
```

本步结束后累计补丁块数 = **66**。

**Verify**：

```bash
cd "$TREE" && gofmt -l pkg/gateway/ && go_env go vet -tags fts5 ./pkg/gateway && echo vet-ok
```

### Step 15: `pkg/gateway/mcp_write_api.go` 一处（`decodeMCPServerWrite`）并删掉 `"io"` 与 `"encoding/json"` import

`decodeMCPServerWrite(r)` 的签名不动（Owner decisions 3）：内部 `decodeJSONBody(nil, r, jsonBodyLimitDefault, &in)`；分类为超预算/尾随时返回 `&mcpAPIError{Status, Msg}`（`failMCPWrite` 已按 `api.Status` 写响应，故 413 自动到位），其它解析错误仍是 `mcpBadRequest("the request body is not an MCP server entry: %v", err)` 原文。转换后该文件 `json.` 与 `io.` 都不再被使用，两个 import 都删。

<!-- EDIT pkg/gateway/mcp_write_api.go -->
Find:
```go
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&in); err != nil {
		return mcpServerWrite{}, mcpBadRequest("the request body is not an MCP server entry: %v", err)
	}
	return in, nil
```
Replace:
```go
	if err := decodeJSONBody(nil, r, jsonBodyLimitDefault, &in); err != nil {
		status, message, classified := jsonBodyStatus(err, "")
		if classified {
			return mcpServerWrite{}, &mcpAPIError{Status: status, Msg: message}
		}
		return mcpServerWrite{}, mcpBadRequest("the request body is not an MCP server entry: %v", err)
	}
	return in, nil
```

<!-- EDIT pkg/gateway/mcp_write_api.go -->
Find:
```go
	"io"
	"net/http"
```
Replace:
```go
	"net/http"
```

<!-- EDIT pkg/gateway/mcp_write_api.go -->
Find:
```go
	"encoding/json"
	"errors"
```
Replace:
```go
	"errors"
```

本步结束后累计补丁块数 = **69**。

**Verify**：

```bash
cd "$TREE" && gofmt -l pkg/gateway/ && go_env go vet -tags fts5 ./pkg/gateway && echo vet-ok
```

### Step 16: `pkg/gateway/memories_api.go` 四处（`handleMemoriesSettings` / `handleMemoriesReset` / `handleMemoriesFileWrite` / `handleMemoriesFilesDelete`）并删掉 `"io"` import

`handleMemoriesSettings` 保留 strict 与尾随检查、补上 64 KiB 预算（此前无上限）；`handleMemoriesReset` 保持 strict + 允许空 body + 64 KiB；`handleMemoriesFileWrite` 保留 `limit := int64(6*memory.MemoryFileMaxBytes + (1 << 16))` 与 `content exceeds the 2 MiB write limit` 判定；`handleMemoriesFilesDelete` 保留 64 KiB。四段的响应逐字不变（610/620/638/641 的测试必须全绿）。转换后该文件 `io.` 只剩这四段里的 `io.EOF`，故删 import（`errors` 仍被 `errors.Is/As` 使用，保留）。

<!-- EDIT pkg/gateway/memories_api.go -->
Find:
```go
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var trailing any
		if err := decoder.Decode(&trailing); err != io.EOF {
			http.Error(w, "trailing JSON content", http.StatusBadRequest)
			return
		}
```
Replace:
```go
		if err := decodeJSONBody(w, r, jsonBodyLimitSmall, &req, jsonBodyStrict()); err != nil {
			writeJSONBodyError(w, err, "")
			return
		}
```

<!-- EDIT pkg/gateway/memories_api.go -->
Find:
```go
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	decoder.DisallowUnknownFields()
	var tooLarge *http.MaxBytesError
	if err := decoder.Decode(&body); err != nil && !errors.Is(err, io.EOF) {
		if errors.As(err, &tooLarge) {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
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
Replace:
```go
	if err := decodeJSONBody(w, r, jsonBodyLimitSmall, &body, jsonBodyStrict(), jsonBodyAllowEmpty()); err != nil {
		writeJSONBodyError(w, err, "")
		return
	}
```

<!-- EDIT pkg/gateway/memories_api.go -->
Find:
```go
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
```
Replace:
```go
	if err := decodeJSONBody(w, r, limit, &body); err != nil {
		writeJSONBodyError(w, err, "")
		return
	}
```

<!-- EDIT pkg/gateway/memories_api.go -->
Find:
```go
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
Replace:
```go
	if err := decodeJSONBody(w, r, jsonBodyLimitSmall, &body); err != nil {
		writeJSONBodyError(w, err, "")
		return
	}
```

<!-- EDIT pkg/gateway/memories_api.go -->
Find:
```go
	"io"
	"net/http"
```
Replace:
```go
	"net/http"
```

本步结束后累计补丁块数 = **74**。

**Verify**：

```bash
cd "$TREE" && gofmt -l pkg/gateway/ && go_env go vet -tags fts5 ./pkg/gateway && go_env go test -tags fts5 ./pkg/gateway -count=1 -v \
  -run '^TestMemoriesSettings.*$|^TestMemoriesFileWrite.*$|^TestMemoriesFilesDelete.*$|^TestMemoriesReset.*$' \
  > /tmp/plan642-step16.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/plan642-step16.log; grep -c '^--- FAIL:' /tmp/plan642-step16.log
```

预期：gofmt 无输出；vet exit 0；`--- PASS:` 恰等于 **24**，`--- FAIL:` 为 **0**。

### Step 17: `pkg/gateway/mention.go` 一处（`handleMentionAccept`）

裸解码补 1 MiB 上限（body 带草稿文本），固定文案 `invalid body` 不变。

<!-- EDIT pkg/gateway/mention.go -->
Find:
```go
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid body", http.StatusBadRequest)
		return
	}
```
Replace:
```go
	if err := decodeJSONBody(w, r, jsonBodyLimitDefault, &req); err != nil {
		writeJSONBodyError(w, err, "invalid body")
		return
	}
```

本步结束后累计补丁块数 = **75**。

**Verify**：

```bash
cd "$TREE" && gofmt -l pkg/gateway/ && go_env go vet -tags fts5 ./pkg/gateway && go_env go test -tags fts5 ./pkg/gateway -count=1 -run '^TestMention' > /tmp/plan642-step17.log 2>&1; echo "exit=$?"; grep -E '^(ok|FAIL)' /tmp/plan642-step17.log
```

预期：`ok`。

### Step 18: `pkg/gateway/project_dirs.go` 一处（`handleProjectDirCreate`）并删掉 `"io"` import

原 64 KiB 与固定文案 `json` 不变；该文件 `io.` 只剩这一个 `LimitReader`，故删 import。

<!-- EDIT pkg/gateway/project_dirs.go -->
Find:
```go
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&body); err != nil {
		http.Error(w, "json", http.StatusBadRequest)
		return
	}
```
Replace:
```go
	if err := decodeJSONBody(w, r, jsonBodyLimitSmall, &body); err != nil {
		writeJSONBodyError(w, err, "json")
		return
	}
```

<!-- EDIT pkg/gateway/project_dirs.go -->
Find:
```go
	"io"
	"net/http"
```
Replace:
```go
	"net/http"
```

本步结束后累计补丁块数 = **77**。

**Verify**：

```bash
cd "$TREE" && gofmt -l pkg/gateway/ && go_env go vet -tags fts5 ./pkg/gateway && go_env go test -tags fts5 ./pkg/gateway -count=1 -run '^TestProjectDir' > /tmp/plan642-step18.log 2>&1; echo "exit=$?"; grep -E '^(ok|FAIL)' /tmp/plan642-step18.log
```

预期：`ok`。

### Step 19: `pkg/gateway/run_control.go` 三处（`handleRunInput` / `handleRunQueuedInput` / `handleInternalRunOp`）+ 1 条 `json_body_test.go` 回归

`handleRunInput` 与 `handleRunQueuedInput` 都在 `if r.Body != nil { … }` 内（nil 判断原样保留），裸解码补 1 MiB 上限（带消息文本），文案保持 `err.Error()`。`handleInternalRunOp`（D5）预算 1 MiB 不变、解析错误逐字保留 `internal run-op body: ` 前缀，尾随与超预算按家族统一句（Owner decisions 13）。该文件其它地方仍用 `io.NopCloser`/`io.ReadAll`，import 不动。**本步第 1 块是测试块**（`json_body_test.go` 追加 `TestHandleInternalRunOpWordsItsOwnBodyFailure`，对未改的生产代码为红：实跑 `oversize: 400 "internal run-op body: http: request body too large\n"`），第 2、3 块是两个既有站点，第 4 块是 `handleInternalRunOp` 的生产块，步末 Verify 转绿。Step 1 的 K_red 仍只含 3 个测试块（`json_body_test.go` 到 Step 2 才存在）。

<!-- EDIT pkg/gateway/json_body_test.go -->
Find:
```go
	rec = httptest.NewRecorder()
	writeJSONBodyError(rec, errors.New("invalid character 'x'"), "json")
	if rec.Code != http.StatusBadRequest || strings.TrimSpace(rec.Body.String()) != "json" {
		t.Fatalf("fallback: %d %q", rec.Code, rec.Body.String())
	}
}
```
Replace:
```go
	rec = httptest.NewRecorder()
	writeJSONBodyError(rec, errors.New("invalid character 'x'"), "json")
	if rec.Code != http.StatusBadRequest || strings.TrimSpace(rec.Body.String()) != "json" {
		t.Fatalf("fallback: %d %q", rec.Code, rec.Body.String())
	}
}

// TestHandleInternalRunOpWordsItsOwnBodyFailure: the forwarded run-op endpoint
// keeps its own sentence for a body it could not read, and takes the shared
// refusals verbatim — too large is 413, a second document is 400 trailing JSON
// content.
func TestHandleInternalRunOpWordsItsOwnBodyFailure(t *testing.T) {
	s := &Server{}
	rec := httptest.NewRecorder()
	s.handleInternalRunOp(rec, jsonBodyRequest(`{"op":"`+strings.Repeat("a", 2<<20)+`"}`))
	if rec.Code != http.StatusRequestEntityTooLarge || strings.TrimSpace(rec.Body.String()) != "request body too large" {
		t.Fatalf("oversize: %d %q", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	s.handleInternalRunOp(rec, jsonBodyRequest(`{"op":"input"}{"op":"stop"}`))
	if rec.Code != http.StatusBadRequest || strings.TrimSpace(rec.Body.String()) != "trailing JSON content" {
		t.Fatalf("trailing: %d %q", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	s.handleInternalRunOp(rec, jsonBodyRequest(`{"op":`))
	if rec.Code != http.StatusBadRequest || !strings.HasPrefix(strings.TrimSpace(rec.Body.String()), "internal run-op body: ") {
		t.Fatalf("malformed: %d %q", rec.Code, rec.Body.String())
	}
}
```

<!-- EDIT pkg/gateway/run_control.go -->
Find:
```go
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	in := req.input()
```
Replace:
```go
		if err := decodeJSONBody(w, r, jsonBodyLimitDefault, &req); err != nil {
			writeJSONBodyError(w, err, "")
			return
		}
	}
	in := req.input()
```

<!-- EDIT pkg/gateway/run_control.go -->
Find:
```go
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	if strings.EqualFold(strings.TrimSpace(req.Action), "edit_last") {
```
Replace:
```go
		if err := decodeJSONBody(w, r, jsonBodyLimitDefault, &req); err != nil {
			writeJSONBodyError(w, err, "")
			return
		}
	}
	if strings.EqualFold(strings.TrimSpace(req.Action), "edit_last") {
```

<!-- EDIT pkg/gateway/run_control.go -->
Find:
```go
	var req internalRunOpRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		http.Error(w, "internal run-op body: "+err.Error(), http.StatusBadRequest)
		return
	}
```
Replace:
```go
	var req internalRunOpRequest
	if err := decodeJSONBody(w, r, jsonBodyLimitDefault, &req); err != nil {
		status, message, classified := jsonBodyStatus(err, "")
		if !classified {
			message = "internal run-op body: " + message
		}
		http.Error(w, message, status)
		return
	}
```

本步结束后累计补丁块数 = **81**。

**Verify**：

```bash
cd "$TREE" && gofmt -l pkg/gateway/ && go_env go vet -tags fts5 ./pkg/gateway && go_env go test -tags fts5 ./pkg/gateway -count=1 -v \
  -run '^TestHandleInternalRunOpWordsItsOwnBodyFailure$|^TestRunInput|^TestRunQueued' > /tmp/plan642-step19.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/plan642-step19.log; grep -c '^--- FAIL:' /tmp/plan642-step19.log
```

预期：gofmt 无输出；vet exit 0；`--- PASS:` ≥ **1**（`TestHandleInternalRunOpWordsItsOwnBodyFailure` 必在其中），`--- FAIL:` 为 **0**。

### Step 20: `pkg/gateway/skill_workshop.go` 一处（`handleSkillWorkshopFeedbackWith`）

裸解码补 1 MiB 上限（带 feedback 文本），固定文案 `invalid body` 不变。

<!-- EDIT pkg/gateway/skill_workshop.go -->
Find:
```go
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid body", http.StatusBadRequest)
		return
	}
```
Replace:
```go
	if err := decodeJSONBody(w, r, jsonBodyLimitDefault, &body); err != nil {
		writeJSONBodyError(w, err, "invalid body")
		return
	}
```

本步结束后累计补丁块数 = **82**。

**Verify**：

```bash
cd "$TREE" && gofmt -l pkg/gateway/ && go_env go vet -tags fts5 ./pkg/gateway && go_env go test -tags fts5 ./pkg/gateway -count=1 -run '^TestSkillWorkshop|^TestWorkshop' > /tmp/plan642-step20.log 2>&1; echo "exit=$?"; grep -E '^(ok|FAIL)' /tmp/plan642-step20.log
```

预期：`ok`。

### Step 21: `pkg/gateway/subagents_api.go` 一处（`decodeSubagentBody`）并删掉 `"io"` 与 `"encoding/json"` import

`decodeSubagentBody(r, out)` 的签名不动（Owner decisions 3）：内部 `decodeJSONBody(nil, r, jsonBodyLimitDefault, out)`；分类为超预算/尾随时返回 `&subagentAPIError{Status, Msg}`（`failSubagentWrite` 按 `api.Status` 写响应，413 自动到位），其它解析错误仍是 `subagentBadRequest("the request body is not a subagent entry: %v", err)` 原文。转换后该文件 `json.` 与 `io.` 都不再被使用，两个 import 都删。**本步让 Step 1 的最后一条回归转绿，16 条焦点测试至此全绿（代码块 B 的 16 条；Step 21 收口的是其中 `TestDecodeSubagentBodyRefusesOversizeAndTrailingDocument` 那一条）。**

<!-- EDIT pkg/gateway/subagents_api.go -->
Find:
```go
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(out); err != nil {
		return subagentBadRequest("the request body is not a subagent entry: %v", err)
	}
	return nil
```
Replace:
```go
	if err := decodeJSONBody(nil, r, jsonBodyLimitDefault, out); err != nil {
		status, message, classified := jsonBodyStatus(err, "")
		if classified {
			return &subagentAPIError{Status: status, Msg: message}
		}
		return subagentBadRequest("the request body is not a subagent entry: %v", err)
	}
	return nil
```

<!-- EDIT pkg/gateway/subagents_api.go -->
Find:
```go
	"io"
	"net/http"
```
Replace:
```go
	"net/http"
```

<!-- EDIT pkg/gateway/subagents_api.go -->
Find:
```go
	"encoding/json"
	"errors"
```
Replace:
```go
	"errors"
```

本步结束后累计补丁块数 = **85**（全部块）。

**Verify**：

```bash
cd "$TREE" && gofmt -l pkg/gateway/ && go_env go vet -tags fts5 ./pkg/gateway && go_env go test -tags fts5 ./pkg/gateway -count=1 -v \
  -run '^TestDecodeJSONBody.*$|^TestJSONBodyStatusClassifies$|^TestWriteJSONBodyErrorAnswersTheClassification$|^TestHostDirCreateRefusesTrailingJSONBody$|^TestHostDirCreateRefusesOversizeBody$|^TestHostTrustRefusesTrailingJSONBody$|^TestDecodePrimaryAgentBodyRefusesOversizeAndTrailingDocument$|^TestDecodeSubagentBodyRefusesOversizeAndTrailingDocument$' \
  > /tmp/plan642-focused.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/plan642-focused.log; grep -c '^--- FAIL:' /tmp/plan642-focused.log; ! grep -q 'no tests to run' /tmp/plan642-focused.log
```

预期：gofmt 无输出；vet exit 0；`--- PASS:` 恰等于 **14**，`--- FAIL:` 为 **0**。

### Step 22: 整包 + 架构门禁 + 站点归零

```bash
cd "$TREE" && gofmt -l pkg/gateway/ \
  && go_env go vet -tags fts5 ./pkg/gateway \
  && go_env go test -tags fts5 ./pkg/gateway -count=1 \
  && go_env go test -tags fts5 ./pkg/architecture -count=1
grep -rn "json.NewDecoder(r.Body\|json.NewDecoder(io.LimitReader(r.Body" pkg/gateway/*.go | grep -v _test | wc -l
grep -rn "json.NewDecoder(" pkg/gateway/*.go | grep -v _test | wc -l
grep -rn "decodeJSONBody(" pkg/gateway/*.go | grep -v _test | wc -l
grep -rn "writeJSONBodyError(" pkg/gateway/*.go | grep -v _test | wc -l
```

预期：`./pkg/gateway` **ok**（实跑约 16s）；`./pkg/architecture` **ok**（实跑约 3s）；四个计数依次为 **0** / **13** / **65** / **57**（裸/LimitReader 站点 0；剩余 `json.NewDecoder(` 13 = 1 共享实现 + 2 非请求体 + 10 白名单；`decodeJSONBody(` 65 = 定义 1 + 调用 64；`writeJSONBodyError(` 57 = 定义 1 + 调用 56）。再跑一遍 Commands 里的代码块 B（16 PASS）与代码块 C（26 PASS）确认 610/620/638/641 家族与 D 组回归未受影响。

## Test plan

新增测试全部在 In scope 的测试文件里，参照本包既有模式：`pkg/gateway/host_dirs_test.go` 的 `newHostTestServer` + `hostJSON` + `ServeHTTPForTest`（`api_routes_test.go`），`agents_api_test.go` / `subagents_api_test.go` 的 `require` 断言风格。

**新建 `pkg/gateway/json_body_test.go`（helper 单元测试 9 条 + Step 19 追加的 1 条 handler 回归 = 10 条；9 条 helper 在 Step 2 起全绿，第 10 条在 Step 19）**

| 测试 | 覆盖 |
|---|---|
| `TestDecodeJSONBodyReadsOneDocument` | 正常路径：一个文档 → nil，字段落到 `dst` |
| `TestDecodeJSONBodyRefusesTrailingDocument` | 缺陷回归：`{"name":"alpha"}{"name":"beta"}` → `errors.Is(err, errJSONTrailing)` |
| `TestDecodeJSONBodyRefusesOversizeBody` | 缺陷回归：文档本身超限（limit 1024，文档 ≈ 4 KiB）→ `errors.Is(err, errJSONBodyTooLarge)` |
| `TestDecodeJSONBodyRefusesOversizeTrailingBody` | 边界：文档完整、尾随字节超限 → 仍是 `errJSONBodyTooLarge`，且首个文档已解码 |
| `TestDecodeJSONBodyReportsMalformedBody` | 失败路径：截断文档 → 既不是 `errJSONTrailing` 也不是 `errJSONBodyTooLarge`（handler 原样用自己的句子） |
| `TestDecodeJSONBodyEmptyBody` | 空 body 语义：默认 `io.EOF`；`jsonBodyAllowEmpty()` 下 nil 且 `dst` 不变 |
| `TestDecodeJSONBodyStrictRefusesUnknownField` | `jsonBodyStrict()` 拒未知字段（错误文本含 `unknown field`） |
| `TestJSONBodyStatusClassifies` | 分类：413 + `request body too large`（classified）、400 + `trailing JSON content`（classified）、普通错误带 fallback 与不带 fallback 两种 |
| `TestWriteJSONBodyErrorAnswersTheClassification` | 明文形状写出：413 / 400 trailing / 400 fallback 三段状态码与正文 |
| `TestHandleInternalRunOpWordsItsOwnBodyFailure`（Step 19 追加） | `handleInternalRunOp`（D5 自定义形状站点）：超 1 MiB → 413 `request body too large`（无前缀）；尾随 → 400 `trailing JSON content`（无前缀）；截断文档 → 400 且正文以 `internal run-op body: ` 开头（旧前缀逐字保留） |

**`pkg/gateway/host_dirs_test.go` 新增（3 条，Step 1 红 → Step 13 绿）**

| 测试 | 覆盖 |
|---|---|
| `TestHostDirCreateRefusesTrailingJSONBody` | 端到端缺陷回归：尾随文档 → 400 `trailing JSON content`，且目录**没有**被创建（`os.IsNotExist`） |
| `TestHostDirCreateRefusesOversizeBody` | 端到端缺陷回归：文档后在 64 KiB 预算内补空格到超限 → 413 `request body too large`，目录没有创建 |
| `TestHostTrustRefusesTrailingJSONBody` | 端到端缺陷回归：尾随 `{"trusted":false}` → 400 `trailing JSON content`，信任级别仍是 `unknown` |

**`pkg/gateway/agents_api_test.go` 新增 1 条**、`pkg/gateway/subagents_api_test.go` 新增 1 条（Step 1 红 → Step 3 / Step 21 绿）；`pkg/gateway/api_routes_test.go` 更新 1 条既有断言（Step 8，400 → 413 的契约更新）

| 测试 | 覆盖 |
|---|---|
| `TestDecodePrimaryAgentBodyRefusesOversizeAndTrailingDocument` | `decodePrimaryAgentBody`（C1 strict 站点）：超 64 KiB → 413 `request body too large`；尾随 → 400 `trailing JSON content` |
| `TestDecodeSubagentBodyRefusesOversizeAndTrailingDocument` | `decodeSubagentBody`（B20 自定义形状站点）：超 1 MiB → `*subagentAPIError{Status:413, Msg:"request body too large"}`；尾随 → `{400, "trailing JSON content"}` |
| `TestCronSettingsPutBoundsRequestBody`（既有，断言更新 1 处） | D4 契约更新：8192 字节的 `PUT /api/cron-settings` 从 `400` 改成 `http.StatusRequestEntityTooLarge` + `want 413`；`strings.Contains(rec.Body.String(), "too large")` 与「被拒的写没有改动存储的 cron 节」两条断言一字不改 |

**代表站点与覆盖分配**：64 个站点里 7 个有专属测试（`decodePrimaryAgentBody`(C1)、`decodeSubagentBody`(B20)、`handleHostDirCreate`(B13)、`handleHostTrust`(B14)、`handleInternalRunOp`(D5)、`handleCronSettings`(D4 的断言更新)，加上 helper 本身覆盖全部 64 个站点共同的那一条代码路径）。其余 57 个站点由三条证据共同覆盖：① helper 的 9 条单元测试（站点之间唯一的差别是 `limit` / `strict` / `allowEmpty` / 错误渲染，均被单测钉住）；② 每个站点所属 handler 的既有测试（整包 `./pkg/gateway` ok 证明没有回归）；③ 每步 `go vet` + 整包编译证明调用点形态正确。这是本计划刻意接受的覆盖比例：64 个站点各写一条端到端测试会是 ~3000 行测试代码，换不来新的信息（它们的解码路径完全相同）。

**回归包**：`./pkg/gateway`（整包 ok，含 610/620/638/641 的 `TestMemories*` / `TestWorkspaceFileWrite*` / `TestProcesses*` / `TestBtw*`）、`./pkg/architecture`（整包 ok，含 `TestFileNamesHaveAtMostTwoUnderscores` / `TestTestFilesCorrespondToProductionFiles` / `TestFanOutOnlyShrinks`）。

## Done criteria

- [ ] `git status --porcelain -- pkg/gateway/agents_api.go pkg/gateway/agents_api_test.go pkg/gateway/api_extra_approvals.go pkg/gateway/api_extra_lsp.go pkg/gateway/api_extra_projects.go pkg/gateway/api_extra_sessions.go pkg/gateway/api_extra_settings.go pkg/gateway/api_extra_skills.go pkg/gateway/api_extra_subagents.go pkg/gateway/api_extra_workspace.go pkg/gateway/api_routes_test.go pkg/gateway/files_write.go pkg/gateway/host_dirs.go pkg/gateway/host_dirs_test.go pkg/gateway/json_body.go pkg/gateway/json_body_test.go pkg/gateway/mcp_oauth_api.go pkg/gateway/mcp_write_api.go pkg/gateway/memories_api.go pkg/gateway/mention.go pkg/gateway/project_dirs.go pkg/gateway/run_control.go pkg/gateway/skill_workshop.go pkg/gateway/subagents_api.go pkg/gateway/subagents_api_test.go` 这条命令列出的 **25** 个路径全部是 `M` 或 `??`（`git status --porcelain -- … | wc -l` 恰为 **25**），且**没有 In scope 之外**的 `pkg/gateway` 文件出现在 `git status --porcelain -- pkg/gateway/` 里（多一行 → 越界，少一个 → 未做完）。
- [ ] `pkg/gateway/json_body.go` 与 `pkg/gateway/json_body_test.go` 存在（`ls` 命中 2 行）。
- [ ] 剩余裸/LimitReader 解码站点归零：`grep -rn "json.NewDecoder(r.Body\|json.NewDecoder(io.LimitReader(r.Body" pkg/gateway/*.go | grep -v _test | wc -l` → `0`。
- [ ] 白名单与总量对齐：`grep -rn "json.NewDecoder(" pkg/gateway/*.go | grep -v _test | wc -l` → 恰为 `13`（= 1 处共享实现 + 10 处已带 `MaxBytesReader` 的白名单 + 2 处非请求体读取）。
- [ ] 共享实现被全部站点使用：`grep -rn "decodeJSONBody(" pkg/gateway/*.go | grep -v _test | wc -l` → 恰为 `65`（定义 1 + 调用 64）；`grep -rn "writeJSONBodyError(" pkg/gateway/*.go | grep -v _test | wc -l` → 恰为 `57`（定义 1 + 调用 56）。
- [ ] 4 处忽略站点保持忽略（判据用跨平台稳妥写法：`grep -rn "_ = decodeJSONBody(" pkg/gateway/*.go | grep -v _test | wc -l` 恰为 `4`；下面保留的旧写法已不再使用）：`grep -rn "^	_ = decodeJSONBody(" pkg/gateway/*.go | grep -v _test | wc -l` → 恰为 `4`。
- [ ] `gofmt -l pkg/gateway/` 无输出；`go vet -tags fts5 ./pkg/gateway` exit 0。
- [ ] 焦点测试 B（代码块 B）exit 0，`grep -c '^--- PASS:'` 恰为 `16`，`grep -c '^--- FAIL:'` 为 `0`，`! grep -q 'no tests to run'`。
- [ ] 同族回归 C（代码块 C）exit 0，`grep -c '^--- PASS:'` 恰为 `26`，`grep -c '^--- FAIL:'` 为 `0`。
- [ ] 整包：`go test -tags fts5 ./pkg/gateway -count=1` → `ok`。
- [ ] 架构门禁：`go test -tags fts5 ./pkg/architecture -count=1` → `ok`。
- [ ] 未触碰任何 Out of scope 路径：`git status --porcelain -- plans/README.md frontend editors pkg/memory pkg/state pkg/config pkg/architecture` 空输出。
- [ ] 提交信息符合 Conventional Commits + `git commit -s` + footer `Executed-by: qkey/deepseek-flash@max`，且未 push：`git log --format=%B -1 | grep -c 'Executed-by: qkey/deepseek-flash@max'` → 恰为 `1`。

## STOP conditions

1. Step 0 实跑计数/摘录与 `Current state` 不符（裸/LimitReader 站点数不是 54 / 19 文件；五段摘录或 D 组 5 段摘录或 `TestCronSettingsPutBoundsRequestBody` 摘录任一段内容不同；两个新文件已存在）。
2. 前置计划契约符号缺失：`pkg/gateway` 里找不到 `trailing JSON content` 与 `request body too large` 的 610/638/641 定稿段（`files_write.go` 的 `limit := int64(6*workspaceFileMaxBytes + (1 << 16))`、`memories_api.go` 的四段 `MaxBytesReader`），或 `errSideQuestionTrailingJSON`/`errProcessTrailingJSON` 不在。
3. 需要修改 Out of scope 文件才能完成（例如为了给 `decodeMCPServerWrite`/`decodeSubagentBody` 改签名而动别的文件、或把 Owner decisions 12 白名单里那 10 处已带 `MaxBytesReader` 的站点一起改 —— 那要扩 In scope 到 `btw_api.go`/`processes_api.go`/`controlplane.go`/`login_api.go`/`models_api.go`/`skill_versions.go`/`skills_download.go` 7 个兄弟文件）。
4. 发现**除** `TestCronSettingsPutBoundsRequestBody` 那条已定稿更新（Owner decisions 10）之外的**既有**测试断言与本计划的统一契约冲突（尾随 400 / 超预算 413 / 空 body 语义），或必须放宽既有断言才能通过。
5. 同一处 Verify 修一次后第二次仍失败 —— 停下并把两次完整输出一起上报。
6. 回归失败点落在非本计划改动的文件上（例如 `pkg/tui/*`、`pkg/run/*` 的 peer 改动）—— 原样上报，不修、不回退、不绕过。
7. `pkg/architecture` 的 `TestFileNamesHaveAtMostTwoUnderscores` / `TestTestFilesCorrespondToProductionFiles` / `TestFanOutOnlyShrinks` 因新增两个文件变红，而修正需要改门禁或改包结构（超出本计划契约）。

## Maintenance notes

- **行为变更清单（给发版说明）**：① `pkg/gateway` 全部配置型 JSON 请求体现在要求「一个 JSON 文档」，第二份文档或尾随字节 → `400 trailing JSON content`（此前 57 处静默接受；`handleActionsApprove` 的旧句 `approval request must contain exactly one JSON value` 收敛为这一句）；② 请求体超线缆预算 → `413 request body too large`（此前 B1–B20 答 400 parse 错、D1–D4 答 400、D5 答 400 `internal run-op body: http: request body too large`、C1 答 400 `http: request body too large`、A1–A34 无上限）；③ 34 处原无上限的解码现在有 64 KiB（只装 id/path/flag）或 1 MiB（装文本/内容）上限——若线上有客户端发超过 1 MiB 的 `run input` 消息或 `config.yaml` PUT，会看到新的 413；这是本条唯一的兼容性风险，且此前它是无界读。唯一被改写的既有测试断言是 `TestCronSettingsPutBoundsRequestBody` 的 400 → 413（同一拒绝、更准确的状态码）。
- **非功能**：新增 helper 不引入新依赖、不做额外拷贝（仍是流式 `Decoder`），单请求多读一次尾随 `Decode` 的代价是「读完首文档后的一次 `Read`」，对已结束的 body 立即得到 `io.EOF`；`http.MaxBytesReader` 在超预算时会提示服务器关闭连接（`decodeMCPServerWrite`/`decodeSubagentBody` 走 `nil` w，不带这个提示，服务器按自己的 256 KiB 上限排空后关连接——有界，不会挂住）。无 goroutine、无定时器、无锁、无文件句柄变化；无新增 SQL/状态库结构/快照。
- **跨平台**：只涉及 `strings.TrimSpace` 与 HTTP 层，Windows/macOS/Linux 行为一致；没有新增路径比较。
- **reviewer 必查点**：① 64 个站点的「今天文案」是否被逐字保留（尤其 `json` / `bad request` / `invalid body` / `invalid choice` / `internal run-op body: ` 前缀与两个 typed helper 的 `%v` 句式）；② 4 处 `_ =` 站点是否仍不拒绝；③ `decodeMCPServerWrite`/`decodeSubagentBody` 签名是否真的没动；④ `handleMemoriesSettings` 新增 64 KiB 上限是否会打掉任何既有 memories 测试（本计划实跑 24 条 memories 家族全绿）；⑤ `handleInternalRunOp` 的前缀只加在非分类错误上（Owner decisions 13），分类错误与全包逐字一致。
- **刻意延后**：**裸/LimitReader 的 54 处 + 同文件内 5 处已带预算的手写 decoder（C 组 5 处 + D 组 5 处，合计 64 处）全部统一到本 helper**；剩 **10 处**（`btw_api.go:99`、`processes_api.go:180`、`controlplane.go:585`、`login_api.go:450`、`models_api.go:1410`、`skill_versions.go:77/154/192`、`skills_download.go:333/845`，分属 7 个兄弟文件）**已带 `MaxBytesReader` 只是没有尾随检查**，刻意延后——并入要扩 In scope 到那 7 个文件（`STOP 3` 只适用于这 10 处）；`/btw` 与 `/processes/:id/stop` 的哨兵错误（641 的 `errSideQuestionTrailingJSON` / `errProcessTrailingJSON`）与 `errJSONTrailing` 语义相同，后续可用同一 helper 收敛成一套哨兵。
- **回滚**：单 commit 可整段 revert（新增的 `json_body.go`/`json_body_test.go` 随之删除）；没有数据迁移、没有 schema、没有配置项，回滚无残留状态。

## 评审记录

### 起草 dry-run 自验（作者实跑）

- **基线树**：`/private/tmp/memory-plans-gen/base/post-641`（= w1-src + 605–633 全 29 份 + 634–641 全 8 份最终块，已含 610/620/638/641）。作者专属验证树：`python3 /tmp/memory-plans-gen/mktree.py /tmp/p642 --from-tree /private/tmp/memory-plans-gen/base/post-641 --go` → `/private/tmp/p642`（**已删，见末条**）。
- **回放命令**：`python3 /tmp/memory-plans-gen/replay.py --plan <本计划> --tree <副本树>`（第 1 轮修订后共 **85 块**全部 applied，每块 Find 恰 1 次命中；初稿为 78 块，见下方修订记录）。
- **红态验证**：`--upto-block 3`（Step 1 之后）跑 Step 1 的 Verify → `exit=1`、`grep -c '^--- FAIL:'` = 5，断言原文：
  - `host_dirs_test.go:216: trailing document: 201 {"path":"/private/tmp/p642/.gotmp/TestHostDirCreateRefusesTrailingJSONBody…/001/c"}`
  - `host_dirs_test.go:240: oversize body: 201 {"path":"/private/tmp/p642/.gotmp/TestHostDirCreateRefusesOversizeBody…/001/c"}`
  - `host_dirs_test.go:263: trailing document: 200 {"level":"trusted","ok":true}`
  - `agents_api_test.go:710: Not equal: expected: 413 / actual : 400`（`TestDecodePrimaryAgentBodyRefusesOversizeAndTrailingDocument`：`decodePrimaryAgentBody` 仍答 400 `http: request body too large`）
  - `subagents_api_test.go:1409: Not equal: expected: 413 / actual : 400`（`TestDecodeSubagentBodyRefusesOversizeAndTrailingDocument`：`decodeSubagentBody` 仍返回 400 typed 错误）
  - `grep -c 'no tests to run'` = 0（不是没跑到测试）
  - 另有一条基线探针：被 64 KiB 预算腰斩的 `POST /api/host/dirs` 文档 → `400 "json"`（`truncated document: 400 "json"`），证明「太大」被报成「格式错」。
- **绿态验证**（全量 85 块回放后，第 1 轮修订版重跑）：`gofmt -l pkg/gateway/` 无输出；`go vet -tags fts5 ./pkg/gateway` exit 0；代码块 A → `--- PASS:` **9**、FAIL 0；代码块 B → `--- PASS:` **16**、FAIL 0、`no tests to run` 0；代码块 C → `--- PASS:` **26**、FAIL 0；`go test -tags fts5 ./pkg/gateway -count=1` → `ok  …pkg/gateway`（本轮两次实跑 15.5s / 15.9s）；`go test -tags fts5 ./pkg/architecture -count=1` → `ok  …pkg/architecture`（2.6s / 2.7s）；Step 8 的 `-run '^TestCronSettings.*$'` → 2 PASS / 0 FAIL（含更新后的 `TestCronSettingsPutBoundsRequestBody`）；Step 12 的 2 条 workspace 写用例全绿；Step 13 的 5 条 host 用例全绿；Step 16 的 24 条 memories 用例全绿；Step 19 的 `-run '^TestHandleInternalRunOpWordsItsOwnBodyFailure$|^TestRunInput|^TestRunQueued'` → 全绿。计数核对：裸/LimitReader 站点 **0**、`json.NewDecoder(` **13**、`decodeJSONBody(` **65**、`writeJSONBodyError(` **57**、`jsonBodyStatus(` **6**、`_ = decodeJSONBody(` **4**。
- **反证（mutation，在验证树 `/tmp/p642m` 上改 `pkg/gateway/json_body.go` 后 `cp` 恢复；判据集合 = 代码块 B 的 16 条）**：
  1. 删掉尾随 `Decode` 那段（`var trailing any … return errJSONTrailing`）→ **8 条**变红：`TestDecodeJSONBodyRefusesTrailingDocument`（`err = <nil>, want trailing JSON content`）、`TestDecodeJSONBodyRefusesOversizeTrailingBody`、`TestHostDirCreateRefusesTrailingJSONBody`（`trailing document: 201 …`）、`TestHostDirCreateRefusesOversizeBody`（第 1 轮评审 CR642-03 指出的第 8 条：这份 body 只在尾随区超预算，尾随检查被删后 handler 直接建了目录）、`TestHostTrustRefusesTrailingJSONBody`（`200 {"level":"trusted"}`）、`TestDecodePrimaryAgentBodyRefusesOversizeAndTrailingDocument`（`a trailing document decoded`）、`TestDecodeSubagentBodyRefusesOversizeAndTrailingDocument`（`err = <nil>`）、`TestHandleInternalRunOpWordsItsOwnBodyFailure`。
  2. 把 `http.MaxBytesReader(w, r.Body, limit)` 改回 `io.LimitReader(r.Body, limit)` → **7 条**变红：`TestDecodeJSONBodyRefusesOversizeBody`（`err = unexpected EOF, want request body too large`）、`TestDecodeJSONBodyRefusesOversizeTrailingBody`（`err = <nil>`）、`TestHostDirCreateRefusesOversizeBody`（`oversize body: 201 {"path":…}`）、`TestDecodePrimaryAgentBodyRefusesOversizeAndTrailingDocument`、`TestDecodeSubagentBodyRefusesOversizeAndTrailingDocument`、`TestHandleInternalRunOpWordsItsOwnBodyFailure`、`TestCronSettingsPutBoundsRequestBody`。
  3. 把 `jsonBodyStatus` 里 `errJSONBodyTooLarge` 的状态码从 413 改成 400 → **7 条**变红：`TestJSONBodyStatusClassifies`（`too large: 400 "request body too large" true`）、`TestWriteJSONBodyErrorAnswersTheClassification`、`TestHostDirCreateRefusesOversizeBody`（`oversize body: 400 request body too large`）、`TestDecodePrimaryAgentBodyRefusesOversizeAndTrailingDocument`、`TestDecodeSubagentBodyRefusesOversizeAndTrailingDocument`（第 1 轮评审 CR642-03 补上的第 5 条）、`TestHandleInternalRunOpWordsItsOwnBodyFailure`、`TestCronSettingsPutBoundsRequestBody`。
  三组都确认「预期的那条测试变红」，随后 `cp` 回原文件并复跑绿态（gofmt 仍无输出）。
- **测试片段三问自检**：① helper 签名实读（`decodePrimaryAgentBody(w, r, *primaryAgentWriteRequest) bool` 与 `decodeSubagentBody(r, out any) error` 都是包级函数，可直接单测；`redirect`/`Server` 不需要）；② fake/触发前置真实（`newHostTestServer` 已在 `host_dirs_test.go` 存在，`hostJSON` 已存在，新 `hostRaw` 只为发原始 body；路由走 `ServeHTTPForTest`，`/api/host/dirs` 与 `/api/host/trust` 已在其中注册并有既有测试覆盖）；③ 默认值不顶掉被测对象（`hostRaw` 只设 `Content-Type`，不动 body；新测试用 `t.TempDir()` 的 `browse`/`home`，`host_dirs` 的「不许在 home 内建目录」校验照常走到；`decodePrimaryAgentBody`/`decodeSubagentBody` 的单测不经过任何 handler 前置，直接验证 413/trailing 分类）。`host_dirs_test.go` 没有新增 import（用已有 `encoding/json`、`net/http`、`net/http/httptest`、`os`、`path/filepath`、`strings`）；`agents_api_test.go` / `subagents_api_test.go` 也没有新增 import（`httptest`、`strings`、`net/http`、`require` 都已在）。
- **未跑项及原因**：`./...` 全仓全量（超时预算与本机磁盘余量，本计划只改 `pkg/gateway`，已跑该包 + `pkg/architecture` 两个门禁）；前端/VS Code 测试与 typecheck（本计划不改前端与 VS Code，且已 grep 确认前端无相关状态码消费）；Windows 真机（无环境）；真实模型会话（不涉及）。
- **临时树清理**：验证树 `/private/tmp/p642` 与 `/tmp/pairs642.json`、`/tmp/steps642.json`、`/tmp/edit642.py`、`/tmp/gw642.log`、`/tmp/arch642.log` 在计划定稿后删除；未触碰 `/tmp/memory-plans-gen/{base,replay.py,mktree.py,plans.json}`。

### 修订记录（第 1 轮评审后）

评审结论 **REVISE**（1 MAJOR + 2 MINOR），逐条修法如下：

- **CR642-01（MAJOR，D 组 5 处纳入统一）**：新增表 **D** 与 Owner decisions 13，把 `api_extra_approvals.go:1234/1289/1336`（`handleApprovalDefaultPut` / `handleBatchSandboxDefaultPut` / `handleSessionPreset`）、`api_extra_settings.go:705`（`handleCronSettings` PUT）、`run_control.go:647`（`handleInternalRunOp`）五处已带 `http.MaxBytesReader` 的手写 decoder 一并改调 `decodeJSONBody`（预算数值与解析错误文案逐字不变，`4096` 与 `jsonBodyLimitDefault` 原样传；新增尾随 400 与超预算 413）。新增 5 个生产块（Step 4 三块、Step 8 一块、Step 19 一块）并把 Step 4/8/19 标题改为「九处 / 九处+断言更新 / 三处+1 条回归」；全部 Step 的「累计补丁块数」按新块序重算（3/5/8/18/24/29/33/43/47/51/53/56/59/66/69/74/75/77/81/82/85），`K_red` 仍为 **3**（Step 1 只含 3 个测试块，未新增测试块到 Step 1；D5 的回归放在 Step 19，和它的生产块同一步，`json_body_test.go` 在 Step 2 才存在）。**连带必需的一处 scope 增补**：D4 落地后 `pkg/gateway/api_routes_test.go` 的 `TestCronSettingsPutBoundsRequestBody` 断言 400 会红（整包实跑唯一失败），因此把该文件加入 In scope 并把那一条断言更新为 413（Owner decisions 10：tightening，非放宽；该文件 245 个测试只动这一条）；In scope 由「声称 25 实列 24」变为真 **25**（生产 20 + 测试 5）。白名单从 **18 → 13**（1 共享实现 + 2 非请求体 + 10 处已带预算的 7 个兄弟文件），Owner decisions 12 / Why this matters / Maintenance notes 按「裸/LimitReader 54 处 + 同文件内 5 处已带预算的手写 decoder 全部统一（合计 64）；剩 10 处（7 个兄弟文件，仅缺尾随检查）刻意延后，`STOP 3` 只适用于这 10 处」改写；`STOP 1/3/4` 与逐站点表/行为变化汇总同步（尾随静默接受 52 → **57** 处）。
- **CR642-02（MINOR，文件计数与 grep 稳妥化）**：Scope 标题改为「**25** 个文件 = 生产 20 + 测试 5」（初稿标题写 25 但只列了 24，第 1 轮修订后因 CR642-01 补入 `api_routes_test.go` 恰为 25，Done criteria 同步为「列出的 **25** 个路径全部 `M`/`??`，`git status --porcelain -- … | wc -l` 恰为 **25**」）；Done criteria 里忽略站点的判据从行首制表符锚定改成跨平台稳妥写法 `grep -rn "_ = decodeJSONBody(" pkg/gateway/*.go | grep -v _test | wc -l`（实跑同为 **4**，旧写法在该 bullet 里标注「已不再使用」）。
- **CR642-03（MINOR，mutation 数字）**：旧稿三组 mutation 只跑了不完整的子集，数字偏低；本轮用**代码块 B 的 16 条**判据重跑，实跑为 mutation 1 = **8** 条红（新增 `TestHostDirCreateRefusesOversizeBody` 与 `TestHandleInternalRunOpWordsItsOwnBodyFailure`）、mutation 2 = **7** 条红、mutation 3 = **7** 条红（新增 `TestDecodeSubagentBodyRefusesOversizeAndTrailingDocument`、`TestHandleInternalRunOpWordsItsOwnBodyFailure`、`TestCronSettingsPutBoundsRequestBody`），已按实跑改写上面的反证段与名单。

**新旧数字实跑对照**（同一验证法：`mktree --from-tree base/post-641 --go` → `replay.py` → gofmt/vet/测试，树已删）：

| 项 | 初稿 | 第 1 轮修订后（实跑） |
|---|---|---|
| 回放块数 / K_red / K_total | 78 / 3 / 78 | **85** / 3 / **85** |
| 统一站点 | 59（54 裸/LR + 5 C） | **64**（54 + 5 C + 5 D） |
| 白名单 `json.NewDecoder(` 总数 | 18（1 + 2 + 15） | **13**（1 + 2 + **10**，分属 7 个兄弟文件） |
| `decodeJSONBody(` | 60（1 + 59） | **65**（1 + 64） |
| `writeJSONBodyError(` | 53（1 + 52） | **57**（1 + 56） |
| `jsonBodyStatus(` | 5（1 + 4） | **6**（1 + 5） |
| `_ = decodeJSONBody(` | 4 | **4** |
| 裸/LimitReader 站点剩余 | 0 | **0** |
| In scope 文件 | 声称 25 / 实列 24 | **25** = 生产 20 + 测试 5 |
| 被改写的既有断言 | 0 | **1**（`TestCronSettingsPutBoundsRequestBody` 400→413） |
| 代码块 A / B / C PASS | 9 / 14 / 26 | **9 / 16 / 26** |
| `./pkg/gateway -count=1` | ok（16.7s） | **ok（15.5s / 15.9s 两次）** |
| `./pkg/architecture -count=1` | ok（3.0s） | **ok（2.6s / 2.7s 两次）** |
| gofmt / vet | 空 / exit 0 | **空 / exit 0** |
| mutation 1 / 2 / 3 | 6 / 5 / 4 | **8 / 7 / 7** |

**本轮新增/变更的验证事实（实跑，树 `/tmp/p642m`，已删）**：① 第 1 轮修订要在**初稿 78 块全量回放之后**再落 5 个生产块 + 2 个测试块，因此本轮先在已回放的树上验证「再应用新块 → 整包 ok」，再把新块按 Step 顺序写回计划并做一次**全新树的全量 85 块回放**（结果见上表）。② D4 的契约更新在 `api_routes_test.go` 落地前为红（实跑唯一失败：`api_routes_test.go:5297: oversized body = 413 request body too large, want 400`），落地后绿。③ `TestHandleInternalRunOpWordsItsOwnBodyFailure` 在 `run_control.go` 未改时实跑为红：`json_body_test.go:159: oversize: 400 "internal run-op body: http: request body too large\n"`。

### 第 1 轮修订 focused 闭环（同一评审员，qkey/deepseek-flash@max）

评审结论：**APPROVE**，CR642-01..03 全部 CLOSED（评审独立在 `/tmp/rev642b|c|d` 建树复跑，跑完已删）：

- **CR642-01 CLOSED**：方案 B 落地——D 组 5 处（`api_extra_approvals.go` 3 处、`api_extra_settings.go:705`、`run_control.go:647`）已改调 `decodeJSONBody`，预算数值不变（4096×4、`jsonBodyLimitDefault`×1）；D5 按 Owner decisions 13：`status, message, classified := jsonBodyStatus(err, "")` + `if !classified { message = "internal run-op body: " + message }`（分类错误不带前缀；新测试 `TestHandleInternalRunOpWordsItsOwnBodyFailure` 三段断言全绿）。`pkg/gateway/api_routes_test.go` 的既有断言只改那一条（`TestCronSettingsPutBoundsRequestBody` 400→413，tightening，全计划唯一被改的既有断言），In scope 最终 **25 文件 = 生产 20 + 测试 5**。白名单 18→**13**（`json.NewDecoder(`=13 = helper `json_body.go:72`(1) + 2 非请求体 + 10 处 7 个兄弟文件）；裸/LimitReader 剩余 **0**；`decodeJSONBody(`=65、`writeJSONBodyError(`=57、`jsonBodyStatus(`=6、`_ = decodeJSONBody(`=4；Owner decisions 12 / Why this matters / Maintenance 三处文案已改为「64 处全统一、剩 10 处（7 兄弟文件）刻意延后、STOP 3 只适用于那 10 处」。
- **CR642-02 CLOSED**：Scope 标题/正文/Done 一致为 25 文件（Step 0 列 23 个既有路径 = 25−2 新建），`Out of scope` 钉死 `api_routes_test.go` 除该断言外一行不改；忽略站点判据改 `grep -rn "_ = decodeJSONBody("` = 4（实跑 4）。
- **CR642-03 CLOSED**：mutation 以代码块 B 的 16 条判据实跑：删尾随 `Decode` 段 → `PASS=8 FAIL=8`，8 条名单与修订记录逐一对应；三组数字 8/7/7 与实跑一致。
- **评审复跑**：85 块（83 EDIT + 2 NEW）回放触及 25 文件 ⊆ In scope、无清单外；红态 `--upto-block 3` exit=1 / FAIL 5 / PASS 0 / 0 no-tests；块 80 红态 `json_body_test.go:159 oversize: 400 "internal run-op body: http: request body too large\n"`；绿态 A=9 PASS、B=16 PASS、C=26 PASS、`^TestCronSettings.*$`=2 PASS、`./pkg/gateway` ok 17.516s、`./pkg/architecture` ok 2.936s、gofmt/vet 空；Step 累计块数 3/5/8/18/24/29/33/43/47/51/53/56/59/66/69/74/75/77/81/82/85；STOP 1–7 闭合、`\|` 0、`Users/` 0。未跑（focused）：mutation 2/3 未重跑（第 1 轮已实跑同类，判据集合已扩为 16 条）、全仓 `./...`、前端/VS Code 构建、跨平台真机。

## 执行记录（2026-12-29）

- **评审**：**APPROVE**（0 修订轮）。代码块 A（helper 单测）9 PASS、B（新增/更新回归）16 PASS、C（610/620/638/641 家族 + workspace 写）26 PASS，`pkg/gateway` `ok 15.333s`、`pkg/architecture` `ok 2.518s`；收口计数与计划逐字一致（裸/`LimitReader` 站点 0、`json.NewDecoder(` 13、`decodeJSONBody(` 65、`writeJSONBodyError(` 57、`_ = decodeJSONBody(` 4）；两个新文件在位、25 个 in-scope 文件、越界目录零改动；reviewer 通读新增的 `json_body.go` 全文并抽查多个站点转换（每个 handler 原句/响应形状都保留）。
- **执行者**：`qkey/DeepSeek-Flash@max`，worktree `.worktrees/exec-642-gateway-json-body`，提交 `95910ceb`（`fix(gateway): route every configuration body through one JSON decoder`）。
- **收口**：ff-only 落 dev `95910ceb`（未 push）；worktree/分支已删。
- **行为变更（发版须知，计划自带）**：① 全部配置型 JSON 请求体要求「一个 JSON 文档」，第二份文档或尾随字节 → `400 trailing JSON content`（此前 57 处静默接受）；② 超线缆预算 → `413 request body too large`；③ 34 处原无上限的解码获得 64 KiB / 1 MiB 上限——若线上有客户端发 >1 MiB 的 `run input` 或 `config.yaml` PUT 会看到新的 413；④ 唯一被改写的既有断言是 `api_routes_test.go` 的 `TestCronSettingsPutBoundsRequestBody` 400→413（同一拒绝、更准确的状态码）。
- **执行插曲**：执行器首轮回放把块 1–3 在已改过的测试文件上重复应用（脚本不幂等），它在 vet 阶段发现、`git checkout --` 还原后重新单次应用；reviewer 核过每个新测试函数各出现一次、红态仍是干净 5 失败。
