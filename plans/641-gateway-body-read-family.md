# Plan 641: 网关请求体读取同族收口（memories reset 截断/尾随、side question 与 process stop 线缆预算不足，638 复盘上报的既有缺陷）

- **Generated and delivered by**: qkey/deepseek-flash@max
- **Review rounds**: 1
- **Last review conclusion**: APPROVE (round 1 REVISE → 主控文档级修订 → focused 闭环评审 APPROVE；CR641-01/02 全部 CLOSED)

> **Executor instructions**: Follow this plan step by step. Run every verification command and confirm the expected result before moving on. If anything in the "STOP conditions" section occurs, stop and report — do not improvise. 不改 `plans/README.md`，不改本计划文件（状态由 reviewer 维护）。本计划是**既有缺陷补立**：638 计划在 Owner decisions 8 与 Maintenance notes 里上报的「同模式未覆盖的同族站点」(a)(b)(c)（F15/F16 同族）由本计划收口，改的是**三处 handler 的请求体读取与错误分类**：`POST /api/memories/reset`（静默截断成 `400 unexpected EOF` + 尾随丢弃）、`POST /api/chat/sessions/:id/side-questions`（线缆预算 4× < 6:1 最坏转义 + 尾随丢弃）、`POST /api/v1/processes/:id/stop`（线缆预算 2× < 6:1 最坏转义 + 尾随丢弃）。
>
> **Drift check (run first)**:
> `git status --porcelain -- pkg/gateway/memories_api.go pkg/gateway/memories_api_test.go pkg/gateway/btw_api.go pkg/gateway/btw_api_test.go pkg/gateway/processes_api.go pkg/gateway/processes_api_test.go`
> 在从 `7d193fea` 切出的干净 worktree 里应为**空输出**。对照 `Current state` 逐段核对三处：`handleMemoriesReset` 的 `io.ReadAll(io.LimitReader(r.Body, 64<<10))` 段、`readSideQuestion` 全文与 `sideQuestionBodyLimit`/`sideQuestionMaxBytes` 常量块、`readProcessStopReason` 全文与 `processStopBodyLimit`/`processStopReasonLimit` 常量块；以及 610 已定的契约参照（`handleMemoriesFileWrite` 的解码段与尾随检查、`handleMemoriesSettings` 的尾随检查）。允许行号移动，也允许**前置计划**（610、620 已合入基线树）在 `memories_api.go` 其它段带来的变化；**638 已合入时**（638 的 In scope 含 `memories_api.go` + `memories_api_test.go`）：Step 0 期望允许 `io.LimitReader` = 1、`^func TestMemories` = 29、`trailing JSON content` = 3、`request body too large` = 4、`MaxBytesReader` = 2、`^func TestMemoriesReset` = 7，Done 期望允许 `io.LimitReader` = 0、`trailing JSON content` = 4、`request body too large` = 6、`MaxBytesReader` = 3、`^func TestMemories` = 30（这些偏移不算 `STOP 1`）。本计划要改的三段摘录与 `Current state` 内容不符（内容漂移，不是行号移动）→ `STOP 1`。

## Status

- **Priority**: P2
- **Effort**: S
- **Risk**: LOW（只改三个 handler 的请求体预算/错误分类与尾随检查；不动内容上限常量、不动路由、不动成功响应形状、不动状态库与 SQL）
- **Depends on**: `plans/610-memories-reset-and-file-write-api.md`、`plans/620-memories-settings-atomic-contract.md`、`plans/638-gateway-file-write-delete-family.md`（610 在 `handleMemoriesFileWrite` 定稿了「`http.MaxBytesReader` 线缆预算 + `*http.MaxBytesError` → 413 `request body too large` + 第二次 `Decode` 非 `io.EOF` → 400 `trailing JSON content`」的契约，620 在 `handleMemoriesSettings` 定稿了「一个 JSON 文档且 nothing after」，638 把同一契约铺到三个写删接口并**上报了本计划要收口的三处既有缺陷**；本计划沿用的就是这一套公式、文案与状态码）
- **Category**: bug
- **Planned at**: commit `7d193fea`（dev，2026-12-28；基线树为 Wave 6 公共基线 `/private/tmp/memory-plans-gen/base/post-633`，已含 605–633 全部最终块，**不含** 634–640；本计划不依赖 638 已落地的代码，只沿用它定稿的契约，`memories_api.go` 里 `handleMemoriesFileWrite`（610）与 `handleMemoriesSettings`（620）已是参照体）

## Owner decisions

本批定死的契约选择（逐字执行，不给执行器留二选一）：

1. **`handleMemoriesReset`（`pkg/gateway/memories_api.go`）的线缆预算是 `64<<10`（65,536 字节），原地表达，不新增常量、不放大**：把 `io.ReadAll(io.LimitReader(r.Body, 64<<10))` + 单次 `Decode` 换成 `json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))`（保留 `decoder.DisallowUnknownFields()`）。理由：该 body 只装 `scope`/`project_id`/`session_id` 三个短字段，`64<<10` 是这个 handler 从来的读取预算；**保留它等于不改变任何今天能成功的请求**，只把「静默截断 → `400 unexpected EOF`」改成「明确的 `413 request body too large`」、把「尾随静默丢弃 → 200」改成「`400 trailing JSON content`」。
2. **`handleMemoriesReset` 的错误分类与空 body 兼容逐字定稿**：`*http.MaxBytesError`（首个 `Decode` 与尾随 `Decode` 两阶段都判）→ `413` + `http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)`；尾随（第二次 `Decode` 返回非 `io.EOF` 且不是超预算）→ `400` + `http.Error(w, "trailing JSON content", http.StatusBadRequest)`；首个 `Decode` 的 `io.EOF` **不是错误**（空 body / 纯空白 body 仍走 `scope` 默认 `session` 的老路，正文一个字不变）；其它解码错误仍 `400` + `err.Error()`（**既有文案不动**）。响应形状与 610 的 `handleMemoriesFileWrite` 逐字同构（纯文本 `http.Error`）。
3. **`readSideQuestion` 的线缆预算公式定死为 `sideQuestionBodyLimit = 6*sideQuestionMaxBytes + (1 << 16)`（= 163,840 字节）**：与 610/638 同一公式、同一理由——JSON 编码器把非 ASCII rune 拼成 `\uXXXX`（3 字节 rune → 6 线缆字节）、把 ASCII 也转义时 1 字节 → 6 线缆字节，6:1 是最坏比例，`(1<<16)` 是 JSON 框架与字段名的余量。**内容上限 `sideQuestionMaxBytes = 16 << 10` 一个字都不改**，仍在解码后按 `len(question)` 判定，超限仍 `400` + `code: "invalid_body"` + 逐字 `question is longer than 16384 bytes`（`fmt.Errorf("question is longer than %d bytes", sideQuestionMaxBytes)` 原文不改）。
4. **`readSideQuestion` 的签名不变**（仍是 `(w http.ResponseWriter, r *http.Request) (string, error)`），超预算与尾随各用一个包级哨兵错误，**新增两个包级 var**（在 `pkg/gateway/btw_api.go` 里，与 `errSideQuestionRequired` 同一个 `var` 块）：
   - `errSideQuestionBodyTooLarge = errors.New("request body too large")`
   - `errSideQuestionTrailingJSON = errors.New("trailing JSON content")`
   首解码与尾随 `Decode` 的 `*http.MaxBytesError` 都映射成 `errSideQuestionBodyTooLarge`；尾随非 EOF 且非超预算映射成 `errSideQuestionTrailingJSON`；其它解码错误仍 `fmt.Errorf("request body is not a JSON object: %v", err)` 原文不变；空 body 仍 `errSideQuestionRequired`。
5. **`handleSideQuestionAsk` 的新状态码与文案逐字定稿**（该接口的错误形状是 `writeJSONStatus` 的 JSON，`{"error": …, "message": …}`，这个形状不动；只新增一条状态码与一个错误码）：
   - 超预算 → `413` + `{"error":"body_too_large","message":"request body too large"}`（`message` 就是哨兵错误的 `Error()`）
   - 尾随 → `400` + `{"error":"invalid_body","message":"trailing JSON content"}`
   - 其余一律不变：`errSideQuestionRequired`（空白/缺失/空 body）→ `400` + `code: "invalid_question"`；内容超限与坏 JSON → `400` + `code: "invalid_body"`。`body_too_large` 是 `pkg/gateway` 既有的 snake_case 错误码风格（参照 `preview_too_large`，`pkg/gateway/session_files.go:679`）。
6. **`readProcessStopReason` 的线缆预算公式定死为 `processStopBodyLimit = 6*processStopReasonLimit + (1 << 16)`（= 90,112 字节）**，理由与第 3 条逐字同构。**内容上限 `processStopReasonLimit = 4 << 10` 一个字都不改**：解码后仍按 `len(reason)` 判定，超限仍 `errProcessReasonTooLong` → `400` + `code: "invalid_reason"` + 逐字 `reason is longer than 4096 bytes`；显式空白 reason 仍 `errProcessReasonRequired` → `400` + `code: "invalid_reason"` + 逐字 `reason must not be blank when given`；空 body / 无 `reason` 字段仍返回 `""`（调用方换成 `process.DefaultStopReason`，既有行为不动）。
7. **`readProcessStopReason` 的签名不变**（仍是 `(w http.ResponseWriter, r *http.Request) (string, error)`），**新增两个包级 var**（`pkg/gateway/processes_api.go` 的既有 `var (...)` 块内）：
   - `errProcessBodyTooLarge = errors.New("request body too large")`
   - `errProcessTrailingJSON = errors.New("trailing JSON content")`
   两段 `Decode` 的 `*http.MaxBytesError` 都映射成 `errProcessBodyTooLarge`；尾随非 EOF 且非超预算映射成 `errProcessTrailingJSON`；其它解码错误仍 `fmt.Errorf("request body is not a JSON object: %v", err)` 原文不变。
8. **`handleProcessesStop` 的新状态码与文案逐字定稿**（该接口的错误形状是 `writeProcessError` 的 `{"error": …, "message": …}`，这个形状不动；只新增一条状态码与一个错误码）：
   - 超预算 → `413` + `writeProcessError(w, http.StatusRequestEntityTooLarge, "body_too_large", err.Error(), nil)` → body 逐字 `{"error":"body_too_large","message":"request body too large"}`
   - 尾随 → `400` + `writeProcessError(w, http.StatusBadRequest, "invalid_body", err.Error(), nil)` → body 逐字 `{"error":"invalid_body","message":"trailing JSON content"}`（走 handler 既有的 `invalid_body` 兜底分支，不新增分支）
   - 其余一律不变。
9. **既有测试的口径**：作者已在基线树逐条读过 `memories_api_test.go` / `btw_api_test.go` / `processes_api_test.go` 的全部相关断言——**没有任何既有测试钉住旧行为**（三处今天都没有「超限 / 尾随」用例），因此**既有测试零改动**。新增测试全部按新契约断言。执行器**不许**放宽或改写任何既有断言；若某条既有断言与新契约冲突 → `STOP 1`。已核对的两条最易撞车的既有断言：`TestProcessesAPIErrorsAreTypedAndConsistent` 的 `stop malformed body`（body `{"reason":` → 仍 `400` + `invalid_body`）与 `TestBuildCoreServerServesSideQuestions` 的 `{}`/`{"question":"   "}`/空 body（→ 仍 `400` + `invalid_question`）。
10. **不改** `sideQuestionMaxBytes`、`processStopReasonLimit`、任何路由（`pkg/gateway/api_routes.go`）、任何成功响应形状、任何前端/VS Code 代码；**不改** 610/620/638 已定稿的 `handleMemoriesFileWrite` / `handleMemoriesSettings` / `handleMemoriesFilesDelete`（它们是本计划的契约参照，不是修改对象）。
11. **同族边界（刻意不扩）**：`pkg/gateway` 其余「单次 `Decode`、无尾随检查」的配置型 handler（实测非测试代码里 `io.LimitReader` 型 23 处、裸 `json.NewDecoder(r.Body)` 34 处）**不在本计划 In scope**，只收口本计划证出的三处；`STOP 3` 覆盖「有人要求顺手改它们」的情形。

## Why this matters

- **`POST /api/memories/reset`**：这是「清掉记忆」的唯一入口（D10，会话级/全局/项目级/全清四档）。今天它的 body 用 `io.ReadAll(io.LimitReader(r.Body, 64<<10))` 读——超过 64 KiB 的 body 被**静默截断**成半个 JSON，于是请求得到 `400 unexpected EOF`：调用方看到的是「我的 JSON 坏了」，真实原因却是「body 太大」。更要紧的是它只 `Decode` 一次：`{"scope":"global"}{"scope":"all"}` 会 `200` 且**只执行第一份**，第二份被静默丢弃——想全清的人以为清完了，实际只清了全局；一份被截断或带尾随的请求集里，没人能看出哪一档生效了。修好之后：太大说太大（413）、尾随说尾随（400 trailing JSON content），与 610 定稿的 `PUT /api/memories/file`、620 定稿的 `POST /api/memories/settings` 在请求体契约上完全一致。
- **`POST /api/chat/sessions/:id/side-questions`（/btw 旁问）**：内容上限 16 KiB，线缆预算却只有 64 KiB（4×），而 JSON 最坏转义是 6:1——一个**刚好在内容上限内**的问题（客户端把 ASCII 也转义如 `<`→`\u003c`，或 Go `json.Marshal` 转义 `<`/`>`/`&`，6:1；满额 16,384 字节的问题线缆 98,319 字节）会被旧 64 KiB 预算判成 `400 request body is not a JSON object: http: request body too large`。注意非 ASCII 的 `\uXXXX` 转义只有 2:1（3 字节 rune → 6 字节），满额 16,384 字节纯中文最坏 ≈32.8 KB < 旧 64 KiB 预算，纯中文撞不到旧预算；真正触发的是 ASCII 被转义的客户端（如 Go `json.Marshal`）。同时它也没有尾随检查：`{"question":"why?"}{"question":"again"}` 会 `200` 并只答第一问。
- **`POST /api/v1/processes/:id/stop`**：4 KiB 的停止理由对 8 KiB 线缆预算只有 2× 余量——1,365 个「中」（4,095 字节，合法）用 `\uXXXX` 拼出来是 8,203 字节 > 8,192，于是**一条合法的停止理由**被 `400 invalid_body` 拒掉，进程没被停（用户在进程面板里填了一句中文理由点停止，得到一句「request body is not a JSON object」）；尾随文档同样被静默接受（第二次停止理由被丢弃）。

## Root cause and evidence

全部在基线树（`/private/tmp/memory-plans-gen/base/post-633`，= `7d193fea` + 605–633 最终块）实跑复现，探针输出原文见本节。

### 缺陷 1：`handleMemoriesReset` 用 `io.LimitReader` 截断 + 单次 `Decode`（尾随丢弃）

因果链（每环在基线树核实）：

1. `pkg/gateway/memories_api.go:179` 的 `handleMemoriesReset`：`raw, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))`。`io.LimitReader` 到 65,536 字节就返回 `io.EOF`，**不报错**，`io.ReadAll` 于是拿到一段被腰斩的字节。
2. `pkg/gateway/memories_api.go:184-191`：`if len(bytes.TrimSpace(raw)) > 0 { decoder := json.NewDecoder(bytes.NewReader(raw)); decoder.DisallowUnknownFields(); if err := decoder.Decode(&body); err != nil { http.Error(w, err.Error(), http.StatusBadRequest); return } }`。被腰斩的 JSON 在 `Decode` 里报 `*json.SyntaxError`/`io.ErrUnexpectedEOF`（`unexpected EOF`），于是 `http.Error(w, err.Error(), 400)`——状态码是 400，body 逐字 `unexpected EOF`，与「太大」无关。
3. 同一段只解一个 JSON 文档：`json.Decoder.Decode` 读完第一个值就返回，`{"scope":"global"}{"scope":"all"}` 的第二份文档（以及 `{"scope":"global"} tail` 的尾随字节）**从未被读取**，请求 `200`，`body.Scope` 停留在第一份的值。610 在 `pkg/gateway/memories_api.go:491-501`（`handleMemoriesFileWrite`）与 620 在 `:50-55`（`handleMemoriesSettings`）已把「一个文档且 nothing after」定成契约，本 handler 是漏网的同族站点。

基线树探针输出（同一 `memoriesFilesServer` 夹具，`handleMemoriesReset` 直调）：

```
PROBE reset trailing "{\"scope\":\"global\"}{\"scope\":\"all\"}" -> status=200 body="{\"ok\":true,\"scope\":\"global\"}"
PROBE reset trailing "{\"scope\":\"global\"} tail" -> status=200 body="{\"ok\":true,\"scope\":\"global\"}"
PROBE reset over=71714 bytes -> status=400 body="unexpected EOF"
PROBE reset empty -> status=400 body="session memory reset requires session_id (query parameter or session_id body field)"
```

（第三行：70 KiB 的合法 JSON body 被截断成 `400 unexpected EOF`。第四行记录空 body 的老路——`scope` 默认 `session` 再因没给 `session_id` 报 400，这条兼容必须在修后原样保留。）

### 缺陷 2：`readSideQuestion` 的线缆预算只 4×，容不下 6:1 最坏转义；且无尾随检查

因果链：

1. `pkg/gateway/btw_api.go:23-29`：内容上限 `sideQuestionMaxBytes = 16 << 10`（16,384 字节），线缆预算 `sideQuestionBodyLimit = 64 << 10`（65,536 字节）——只 4×。
2. JSON 转义最坏 6:1：Go `json.Marshal` 把 `<`、`>`、`&` 写成 `\u003c`/`\u003e`/`\u0026`（1 字节 → 6 字节），`\u4e2d` 型非 ASCII 转义是 3 字节 rune → 6 字节（2:1）。一个内容刚好在 16,384 字节上限的 `<` 问题，线缆是 98,319 字节 > 65,536 → `MaxBytesReader` 在 `Decode` 途中报错。
3. `pkg/gateway/btw_api.go:84-89`：`dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, sideQuestionBodyLimit))`；`Decode` 出错后只区分 `io.EOF`（→ `errSideQuestionRequired`），其余一律 `fmt.Errorf("request body is not a JSON object: %v", err)`。`*http.MaxBytesError` 落在这一支，于是 610 定稿的「超预算 → 413」在这里变成了 400。
4. `pkg/gateway/btw_api.go:66-74` 的 `handleSideQuestionAsk` 把 `readSideQuestion` 的任何非 `errSideQuestionRequired` 错误写成 `400` + `code: "invalid_body"`——状态码无处可改成 413。
5. 同一段没有第二次 `Decode`：尾随文档被丢弃（610/620/638 的契约失守）。

基线树探针输出（`&Server{Core: &turn.Service{}}` + `AttachExtraRoutes` 走真路由表）：

```
PROBE btw worst-case escaped body=98319 bytes (limit=65536) -> status=400 body="{\"error\":\"invalid_body\",\"message\":\"request body is not a JSON object: http: request body too large\"}\n"
PROBE btw trailing -> status=200 body="{\"id\":\"\",\"status\":\"failed\",\"question\":\"why?\",\"response\":\"Side questions cannot be answered here: this surface has no side-question service.\",\"kept\":false}"
PROBE btw huge body=245775 bytes -> status=400 body="{\"error\":\"invalid_body\",\"message\":\"request body is not a JSON object: http: request body too large\"}\n"
```

（第一行是缺陷本体：一个**内容 16,384 字节、完全合法**的问题被判成「不是 JSON 对象」。第二行是尾随被静默接受。第三行说明「真的超线缆预算」今天也答 400，修后应为 413。）

### 缺陷 3：`readProcessStopReason` 的线缆预算只 2×，容不下 6:1 最坏转义；且无尾随检查

因果链：

1. `pkg/gateway/processes_api.go:26-35`：内容上限 `processStopReasonLimit = 4 << 10`（4,096 字节），线缆预算 `processStopBodyLimit = 8 << 10`（8,192 字节）——只 2×。
2. 一条 4,095 字节的合法理由（1,365 个「中」）用 `\uXXXX` 转义是 8,190 字节 + 框架 13 = 8,203 字节 > 8,192 → `MaxBytesReader` 报错。
3. `pkg/gateway/processes_api.go:166-171`：`Decode` 出错后只区分 `io.EOF`（→ `""`，调用方换默认理由），其余一律 `fmt.Errorf("request body is not a JSON object: %v", err)` → `handleProcessesStop`（`:137-145`）写成 `400` + `invalid_body`。理由从未被 `strings.TrimSpace` / `len(reason)` 量到。
4. 同一段没有第二次 `Decode`：`{"reason":"stop it"}{"reason":"again"}` 会 `200` 并真的停掉进程，第二份理由被丢弃。

基线树探针输出（`newProcessAPIFixture` + 真路由表 + 真 `sleep 30` 子进程）：

```
PROBE stop worst-case escaped body=8203 bytes (limit=8192) -> status=400 body="{\"error\":\"invalid_body\",\"message\":\"request body is not a JSON object: http: request body too large\"}\n"
PROBE stop trailing -> status=200 body="{\"id\":1,\"pid\":88635,\"command\":\"sleep 30\",\"work_dir\":\"/private/tmp/plans641/tree/.gotmp/TestZZProbeProcessStop251590866/002\",\"session\":\"sess-zz-probe\",\"log\":\"/private/tmp/plans641/tree/.gotmp/TestZZPro…"
PROBE stop huge body=240013 bytes -> status=400 body="{\"error\":\"invalid_body\",\"message\":\"request body is not a JSON object: http: request body too large\"}\n"
PROBE stop empty body -> status=200 body="{\"id\":1,\"pid\":88635,\"command\":\"sleep 30\",\"work_dir\":\"/private/tmp/plans641/tree/.gotmp/TestZZProbeProcessStop251590866/0…"
PROBE stop blank reason -> status=400 body="{\"error\":\"invalid_reason\",\"message\":\"reason must not be blank when given\"}\n"
```

（第一行是缺陷本体；第三行是「真超预算」今天也答 400，修后应为 413；第四、五行是**必须原样保留**的两条既有返回：空 body → 200 且用默认理由，显式空白 reason → 400 `invalid_reason`。）

### 竞争解释与排除

- **「是内容上限设小了，不是线缆预算」**：排除。三处探针里被拒的请求解码后内容分别是 16,384 / 4,095 字节，**都不超过各自内容上限**（`sideQuestionMaxBytes = 16384`、`processStopReasonLimit = 4096`）；且 `handleMemoriesReset` 本身没有任何内容上限。所以拒因只能是线缆预算与转义比例，不是内容上限。本计划因此**不动**任何内容上限（Owner decisions 3、6）。
- **「`*http.MaxBytesError` 已经能报 413」**：排除。基线树三处探针的响应状态码分别是 `400 / 400 / 400`（`request body is not a JSON object: http: request body too large`），因为三处都把 `Decode` 的错误一律写 400；只有 610 的 `handleMemoriesFileWrite`（`:482-489`）显式 `errors.As(err, &tooLarge)` 才答 413。
- **「客户端其实不会发转义体」**：排除，也不重要。`frontend/src/lib/api.ts` 的 axios 请求走 `JSON.stringify`（发裸 UTF-8），但 Go 侧 `json.Marshal`（`\u003c`）、Python `json.dumps` 默认 `ensure_ascii=True`（`\uXXXX`）、以及任何带 HTML 转义的调用方都会发转义体；服务端契约不该按客户端措辞拒绝一个合法内容。
- **「尾随就是 400 了」**：排除。探针第二行/第二行分别是 `200 / 200`：三个 handler 都只 `Decode` 一次。

## Current state

三个目标文件都是 `package gateway` 的 HTTP handler 层：`memories_api.go` 是记忆管理 REST（settings / reset / 文件读写删），`btw_api.go` 是 /btw 旁问 REST（plan 540），`processes_api.go` 是进程面板控制面（plan 520）。以下为基线树实读摘录（行号供定位，内容为准）。

### `pkg/gateway/memories_api.go` 的 `handleMemoriesReset` 解码段（基线 `:174-191`）

```go
	var body struct {
		Scope     string `json:"scope"`
		ProjectID string `json:"project_id"`
		SessionID string `json:"session_id"`
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if len(bytes.TrimSpace(raw)) > 0 {
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
```

`memories_api.go` 的 import 块（基线 `:3-16`）里的 `"bytes"` **只被这段用**（`grep -n 'bytes\.' pkg/gateway/memories_api.go` → 恰 `:184` 与 `:185` 两行），删掉这段后 `"bytes"` 会变成未使用 import，必须同批删掉：

```go
import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
```

### 契约参照 1：`handleMemoriesFileWrite` 的解码段（610 定稿，基线 `:470-505`）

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
```

### 契约参照 2：`handleMemoriesSettings` 的尾随检查（620 定稿，基线 `:44-55`）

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

### `pkg/gateway/btw_api.go` 的常量与哨兵（基线 `:23-32`）

```go
const (
	// sideQuestionBodyLimit bounds the ask request's body: a question of at
	// most sideQuestionMaxBytes plus its JSON framing.
	sideQuestionBodyLimit = 64 << 10
	// sideQuestionMaxBytes is the most a question may carry.
	sideQuestionMaxBytes = 16 << 10
)

// errSideQuestionRequired refuses a missing or blank question.
var errSideQuestionRequired = errors.New("question must not be blank")
```

### `pkg/gateway/btw_api.go` 的 `handleSideQuestionAsk` 错误映射（基线 `:66-76`）

```go
	question, err := readSideQuestion(w, r)
	if err != nil {
		code := "invalid_body"
		if errors.Is(err, errSideQuestionRequired) {
			code = "invalid_question"
		}
		writeJSONStatus(w, http.StatusBadRequest, map[string]any{"error": code, "message": err.Error()})
		return
	}
	writeJSON(w, s.Core.AskSideQuestion(r.Context(), sid, question))
}
```

`writeJSONStatus` 定义（`pkg/gateway/api_extra_helpers.go:23`）：`func writeJSONStatus(w http.ResponseWriter, status int, value any)` —— 设 `Content-Type: application/json`，`WriteHeader(status)`，再 `json.NewEncoder(w).Encode(value)`。

### `pkg/gateway/btw_api.go` 的 `readSideQuestion`（基线 `:78-102`，全文）

```go
// readSideQuestion decodes the ask body. question must be present, non-blank
// after trimming, and at most sideQuestionMaxBytes long.
func readSideQuestion(w http.ResponseWriter, r *http.Request) (string, error) {
	var body struct {
		Question *string `json:"question"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, sideQuestionBodyLimit))
	if err := dec.Decode(&body); err != nil {
		if errors.Is(err, io.EOF) {
			return "", errSideQuestionRequired
		}
		return "", fmt.Errorf("request body is not a JSON object: %v", err)
	}
	if body.Question == nil {
		return "", errSideQuestionRequired
	}
	question := strings.TrimSpace(*body.Question)
	if question == "" {
		return "", errSideQuestionRequired
	}
	if len(question) > sideQuestionMaxBytes {
		return "", fmt.Errorf("question is longer than %d bytes", sideQuestionMaxBytes)
	}
	return question, nil
}
```

### `pkg/gateway/processes_api.go` 的常量与哨兵（基线 `:26-44`）

```go
const (
	// processStopBodyLimit bounds the stop request body: a 4 KiB reason plus
	// its JSON framing.
	processStopBodyLimit = 8 << 10
	// processStopReasonLimit is the most bytes a stop reason may carry.
	processStopReasonLimit = 4 << 10
	// processLogDefaultTail is the line count the log view returns when the
	// request names none.
	processLogDefaultTail = 200
)

var (
	// errProcessReasonRequired refuses an explicitly empty reason: a caller
	// that names a reason gives one; a caller that has none omits the field
	// and gets the panel's default sentence.
	errProcessReasonRequired = errors.New("reason must not be blank when given")
	// errProcessReasonTooLong refuses a reason past processStopReasonLimit.
	errProcessReasonTooLong = fmt.Errorf("reason is longer than %d bytes", processStopReasonLimit)
)
```

### `pkg/gateway/processes_api.go` 的 `handleProcessesStop` 错误映射（基线 `:137-148`）

```go
	reason, err := readProcessStopReason(w, r)
	if err != nil {
		code := "invalid_body"
		if errors.Is(err, errProcessReasonRequired) || errors.Is(err, errProcessReasonTooLong) {
			code = "invalid_reason"
		}
		writeProcessError(w, http.StatusBadRequest, code, err.Error(), nil)
		return
	}
	if reason == "" {
		reason = process.DefaultStopReason
	}
```

`writeProcessError` 定义（同文件 `:49-55`）：`func writeProcessError(w http.ResponseWriter, status int, code, message string, extra map[string]any)` → `writeJSONStatus(w, status, body)`，`body` 恒含 `error` 与 `message`。

### `pkg/gateway/processes_api.go` 的 `readProcessStopReason`（基线 `:161-183`，全文）

```go
// readProcessStopReason decodes the stop body. An empty body — or an object
// without "reason" — answers "", which the caller turns into the panel's
// default sentence. A reason that is present must be non-blank after trimming
// and at most processStopReasonLimit bytes.
func readProcessStopReason(w http.ResponseWriter, r *http.Request) (string, error) {
	var body struct {
		Reason *string `json:"reason"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, processStopBodyLimit))
	if err := dec.Decode(&body); err != nil {
		if errors.Is(err, io.EOF) {
			return "", nil
		}
		return "", fmt.Errorf("request body is not a JSON object: %v", err)
	}
	if body.Reason == nil {
		return "", nil
	}
	reason := strings.TrimSpace(*body.Reason)
	if reason == "" {
		return "", errProcessReasonRequired
	}
	if len(reason) > processStopReasonLimit {
		return "", errProcessReasonTooLong
	}
	return reason, nil
}
```

### 测试文件实读：锚点、helper 签名与既有断言

`pkg/gateway/memories_api_test.go`（`import` 已含 `context`/`encoding/json`/`net/http`/`net/http/httptest`/`os`/`path/filepath`/`strings`/`testing`/`time`/`appcfg`/`memory`/`process`/`run`/`state`/`testkit`/`require`）——新增用例**无需改 import**。文件末尾（基线 `:968-972`）是追加锚点：

```go
	read := memoriesFileGet(t, s, "/api/memories/file?scope=global&path="+answer.Path)
	require.Equal(t, http.StatusOK, read.Code, answer.Path)
	require.FileExists(t, filepath.Join(global.MemoryRoot, filepath.FromSlash(ask.echoed)))
	}
}
```

要用的 helper（都在本文件，签名实读）：

```go
func memoriesFilesServer(t *testing.T) (*Server, memory.Root, memory.Root, string)
func writeMemoryFile(t *testing.T, root memory.Root, rel string, content string, modTime time.Time) string
func memoriesFilePut(t *testing.T, s *Server, path, body string) *httptest.ResponseRecorder
func memoriesGet(t *testing.T, s *Server, path string) *httptest.ResponseRecorder
```

`memoriesFilesServer` 建真 sqlite（`state.OpenStateForTest`）、真 `Server`（`MemoryStore`/`Runner`/`Projects` 齐备，故 `handleMemoriesReset` 的可用性前置已满足）、真 global/project 记忆根并 `MkdirAll` 好；返回 `(server, globalRoot, projectRoot, projectID)`。既有 reset 测试的写法（`:648-653`）就是本计划新用例的直调模式：

```go
	reset := func(body string) *httptest.ResponseRecorder {
		rr := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/memories/reset", strings.NewReader(body))
		s.handleMemoriesReset(rr, req)
		return rr
	}
```

`pkg/gateway/btw_api_test.go`（`import` 只有 `context`/`encoding/json`/`net/http`/`net/http/httptest`/`os`/`path/filepath`/`strings`/`sync`/`testing` + 项目包，**没有 `fmt`、没有 `require`**）——新增用例要用 `fmt.Sprintf` 与 `require`，故本计划含一个 import 块 EDIT（Owner decisions 已定死）。该文件走**真路由表**的既有写法（`:250-264`）：

```go
func TestSideQuestionsAPIWithoutAnEngine(t *testing.T) {
	s := &Server{}
	srv := NewRestServer("")
	s.AttachExtraRoutes(srv)
	for method, path := range map[string]string{
		http.MethodPost:   "/api/chat/sessions/s1/side-questions",
		http.MethodGet:    "/api/chat/sessions/s1/side-questions",
		http.MethodDelete: "/api/chat/sessions/s1/side-questions",
	} {
		rec := httptest.NewRecorder()
		srv.Handler.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(`{"question":"why?"}`)))
```

文件末尾（基线 `:266-270`）是追加锚点：

```go
	out := s.AskSideQuestion(context.Background(), "s1", "why?")
	if out.Status != turn.SideQuestionFailed || out.Response != turn.SideQuestionNoService {
		t.Fatalf("outcome = %+v", out)
	}
}
```

既有拒绝断言（`:238-242`，必须是修后仍绿的侧护栏）：``{}``、``{"question":"   "}``、`` ``（空 body）三种都期望 `400` + `"invalid_question"`。`turn.Service` 的零值可安全用于本用例：`turn/side_question.go:191` 的 `s.sideQuestions == nil` 分支直接返回 `SideQuestionOutcome{Status: SideQuestionFailed, Question: question, Response: SideQuestionNoService}`（于是「body 被接受」表现为 `200` 且 outcome 回显原问题）。

`pkg/gateway/processes_api_test.go`（`import` 已含 `context`/`encoding/json`/`errors`/`fmt`/`net/http`/`net/http/httptest`/`os`/`path/filepath`/`strings`/`testing`/`time` + 项目包 + `require`）——新增用例**无需改 import**。该文件走真路由表 + 真子进程的既有写法（`:44-99` `newProcessAPIFixture`、`:103-118` `(*processAPIFixture).startProcess`、`:139-152` `(*processAPIFixture).do(method, target, body, token)`、`:154-159` `decodeProcessBody(t, rec) map[string]any`），stop 路径是 `fmt.Sprintf("/api/v1/processes/%d/stop", id)`，token 用 `f.token`。既有 stop 用例（`:245-251`）确认响应里 `kill_reason` 字段就是理由原文：

```go
	rec := f.do(http.MethodPost, fmt.Sprintf("/api/v1/processes/%d/stop", id), `{"reason":"  stopped by the test  "}`, f.token)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	body := decodeProcessBody(t, rec)
	require.Equal(t, float64(id), body["id"])
	require.Equal(t, false, body["running"])
	require.Equal(t, "stopped by the test", body["kill_reason"])
```

既有拒绝表（`:307-309`，修后必须仍绿）：`stop blank reason`（`{"reason":"   "}` → `400 invalid_reason`）、`stop reason too long`（`4097` 个 `x` → `400 invalid_reason`）、`stop malformed body`（`{"reason":` → `400 invalid_body`），并且每条都断言 `error`/`message` 非空 + `Content-Type: application/json`。文件末尾（基线 `:389-391`）是追加锚点：

```go
	after := decodeProcessBody(t, send(http.MethodGet, "/api/v1/processes", "", f.token))
	require.Equal(t, float64(0), after["count"], "body %v", after)
}
```

### 项目约定

- gofmt 干净（对齐用 gofmt 结果）；注释与相邻代码同风格（英文注释、解释「为什么」）。
- 文案规则：英文短句、不说教、不暴露内部字段/工具名/JSON 片段、**禁止中点 `·`**（用破折号 `—` 或直接改写）。
- 不改任何 SQL 字面量、不碰状态库 schema（本计划不涉及，故**不需要**再生 `pkg/architecture/testdata/sqlite_sql_snapshot.json`）。
- 测试确定性：全部走真实 HTTP/handler（`httptest.ResponseRecorder` + 真 `Server` / 真路由表 / 真子进程），**不用 sleep**。
- Windows/macOS/Linux 一致：只用 `http.MaxBytesReader`、`io.EOF`、`encoding/json` 的跨平台语义；测试内容为 UTF-8 字面量与 ASCII 转义字面量。

## Commands you will need

设 `WT` 为派发方给你的 worktree 根（如 `.worktrees/plan-641`），`MAIN_CHECKOUT` 为主检出路径（派发方告知；命令里不要写死绝对家目录）。

```bash
# worktree 准备（只在缺件时做一次）：Go 侧 go:embed 要 pkg/gateway/dist，third_party 取回件是软链
cd "$WT"
cp -R "$MAIN_CHECKOUT/pkg/gateway/dist/." pkg/gateway/dist/    # 覆盖 .gitkeep，补齐真实构建产物（缺它 ./pkg/architecture 的 TestWebBuildLoadsNoExternalAsset 会红）
for n in libtokenizers pdfium; do [ -e "third_party/$n" ] || ln -sfn "$MAIN_CHECKOUT/third_party/$n" "third_party/$n"; done
```

```bash
# Go 测试的公共环境前缀。TREE / PKG_CONFIG_PATH / go_env 都是 shell 状态：
# 每开一个新 shell 都要先跑一遍这三行，下面 A/B/C/D/E 与表格里的命令都依赖它们。
export TREE="$WT"
export PKG_CONFIG_PATH="$TREE/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
go_env() { FOREBRAIN_HOME="$(mktemp -d)" GOTMPDIR="${TMPDIR:-/tmp}" CGO_ENABLED=1 "$@"; }
```

| Purpose | Command | Expected on success |
|---|---|---|
| gofmt | `cd "$TREE" && gofmt -l pkg/gateway/memories_api.go pkg/gateway/memories_api_test.go pkg/gateway/btw_api.go pkg/gateway/btw_api_test.go pkg/gateway/processes_api.go pkg/gateway/processes_api_test.go` | 无输出（exit 0） |
| vet | `cd "$TREE" && go_env go vet -tags fts5 ./pkg/gateway` | exit 0，无输出 |
| 焦点测试（memories reset，本计划新增 1 条） | 下方代码块 A 的命令 | exit 0；`grep -c '^--- PASS:'` 恰等于 1，`! grep -q 'no tests to run'` |
| 焦点测试（side question ask，本计划新增 1 条） | 下方代码块 B 的命令 | exit 0；`grep -c '^--- PASS:'` 恰等于 1，`! grep -q 'no tests to run'` |
| 焦点测试（process stop，本计划新增 1 条） | 下方代码块 C 的命令 | exit 0；`grep -c '^--- PASS:'` 恰等于 1，`! grep -q 'no tests to run'` |
| 同族回归（三条新用例 + 三处既有拒绝断言所在用例） | 下方代码块 D 的命令 | exit 0；`grep -c '^--- PASS:'` 恰等于 12，`grep -c '^--- FAIL:'` 为 0 |
| 归属包回归 | `cd "$TREE" && go_env go test -tags fts5 ./pkg/gateway -count=1` | `ok`（实跑约 15–40s，单条 < 3 分钟） |
| 架构门禁 | `cd "$TREE" && go_env go test -tags fts5 ./pkg/architecture -count=1` | `ok`（实跑约 3–14s） |

```bash
# A：memories reset 焦点（1 个新用例）
cd "$TREE" && go_env go test -tags fts5 ./pkg/gateway -count=1 -v \
  -run '^TestMemoriesResetReadsOneJSONDocumentWithinItsBudget$' \
  > /tmp/plan641-reset.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/plan641-reset.log; grep -c '^--- FAIL:' /tmp/plan641-reset.log; ! grep -q 'no tests to run' /tmp/plan641-reset.log

# B：side question ask 焦点（1 个新用例）
cd "$TREE" && go_env go test -tags fts5 ./pkg/gateway -count=1 -v \
  -run '^TestSideQuestionAskReadsOneJSONDocumentWithinItsBudget$' \
  > /tmp/plan641-btw.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/plan641-btw.log; grep -c '^--- FAIL:' /tmp/plan641-btw.log; ! grep -q 'no tests to run' /tmp/plan641-btw.log

# C：process stop 焦点（1 个新用例）
cd "$TREE" && go_env go test -tags fts5 ./pkg/gateway -count=1 -v \
  -run '^TestProcessesAPIStopReadsOneJSONDocumentWithinItsBudget$' \
  > /tmp/plan641-stop.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/plan641-stop.log; grep -c '^--- FAIL:' /tmp/plan641-stop.log; ! grep -q 'no tests to run' /tmp/plan641-stop.log

# D：同族回归（12 个顶层用例：3 条新用例 + 7 条既有 TestMemoriesReset* + TestSideQuestionsAPIWithoutAnEngine
#    + TestProcessesAPIErrorsAreTypedAndConsistent；TestBuildCoreServerServesSideQuestions 需要真 LLM 型号，
#    不在本组，它随 ./pkg/gateway 全包跑）
cd "$TREE" && go_env go test -tags fts5 ./pkg/gateway -count=1 -v \
  -run '^TestMemoriesResetReadsOneJSONDocumentWithinItsBudget$|^TestSideQuestionAskReadsOneJSONDocumentWithinItsBudget$|^TestProcessesAPIStopReadsOneJSONDocumentWithinItsBudget$|^TestMemoriesReset|^TestSideQuestionsAPIWithoutAnEngine$|^TestProcessesAPIErrorsAreTypedAndConsistent$' \
  > /tmp/plan641-family.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/plan641-family.log; grep -c '^--- FAIL:' /tmp/plan641-family.log; ! grep -q 'no tests to run' /tmp/plan641-family.log

# E：红态（Step 1 之后）：三条新用例必须红、其余 12 条必须绿
cd "$TREE" && go_env go test -tags fts5 ./pkg/gateway -count=1 -v \
  -run '^TestMemoriesReset|^TestSideQuestion|^TestBuildCoreServerServesSideQuestions$|^TestProcessesAPIStop' \
  > /tmp/plan641-red.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/plan641-red.log; grep -c '^--- FAIL:' /tmp/plan641-red.log; ! grep -q 'no tests to run' /tmp/plan641-red.log; ! grep -q 'build failed' /tmp/plan641-red.log
```

（历史探针命令：`go test -tags fts5 ./pkg/gateway -count=1 -v -run '^TestZZProbe'`，探针文件 `pkg/gateway/zzprobe_test.go` **已删**，只用于本计划 Root cause 的复现取证，不进仓库。）

## Scope

**In scope**（只许修改这六个文件，硬边界，不得增删）：

- `pkg/gateway/memories_api.go`
- `pkg/gateway/memories_api_test.go`
- `pkg/gateway/btw_api.go`
- `pkg/gateway/btw_api_test.go`
- `pkg/gateway/processes_api.go`
- `pkg/gateway/processes_api_test.go`

**Out of scope**（不要碰，哪怕看起来相关）：

- `plans/README.md` 与本计划文件（由 reviewer 维护状态）。
- 610/620/638 已定稿的段：`pkg/gateway/memories_api.go` 的 `handleMemoriesSettings`（`:23-126`）、`handleMemoriesFileWrite`（`:461-516`）、`handleMemoriesFilesDelete`（`:518-577`）——只作契约参照，一个字都不改。
- 三个 handler 里除请求体读取与错误分类以外的一切：`handleMemoriesReset` 的 `ResolveRootsForAgent` / `scope` 四档分发 / `clearScope` / `cleanupFailure` / 成功响应 `{"ok":true,"scope":…}`；`handleSideQuestionAsk` 的 `batchReadOnly` 包装、`sideQuestionAPIReady`、`s.Core.AskSideQuestion` 调用与响应；`handleProcessesStop` 的 `processAPIEnv`、`processIDParam`、`process.DefaultStopReason`、`env.KillBackgroundProcess`、`writeProcessStopFailure`；常量 `sideQuestionMaxBytes`、`processStopReasonLimit`、`processLogDefaultTail`——都不动。
- `pkg/gateway` 其余「单次 `Decode`、无尾随检查」的 handler（`api_extra_approvals.go`、`api_extra_lsp.go`、`api_extra_projects.go`、`api_extra_sessions.go`、`api_extra_workspace.go`、`api_extra_settings.go`、`host_dirs.go`、`project_dirs.go`、`mcp_oauth_api.go`、`mcp_write_api.go`、`subagents_api.go`、`login_api.go`、`models_api.go`、`run_control.go`、`skill_versions.go`、`skills_download.go:333`、`agents_api.go:558`、`controlplane.go:585` 等；实测非测试代码里 `json.NewDecoder(io.LimitReader(r.Body…` / `io.LimitReader` 型 **23** 处、裸 `json.NewDecoder(r.Body)` **34** 处）：它们的 body 只装小对象、没有可证缺陷在本计划范围内，**泛化收口不在本计划**（只修本计划证出的三处），`STOP 3` 覆盖。
- `pkg/gateway/api_routes.go`（路由不动）、`pkg/memory/**`、`pkg/process/**`、`pkg/turn/**`、任何状态库 schema/SQL/snapshot、任何前端/VS Code 代码与文案。

## Git workflow

在派发方提供的 worktree（形如 `.worktrees/plan-641`）内工作，**不要自己创建 worktree**。按逻辑单元提交（Conventional Commits，例如 `fix(gateway): read one JSON body within budget for memories reset, side questions and process stop`），提交用 `git commit -s`（DCO）并带 footer `Executed-by: qkey/deepseek-flash@max`（必须能过 `scripts/check-commit-message.sh` 与 `Executed-by` 格式规则）。**永不 push、永不 merge 到用户分支**。本计划不涉及 SQL 字面量与状态库结构，**不需要**再生 `pkg/architecture/testdata/sqlite_sql_snapshot.json`。

## Steps

### Step 0: 核实基线与漂移检查（不改代码）

```bash
cd "$WT"
git status --porcelain -- pkg/gateway/memories_api.go pkg/gateway/memories_api_test.go pkg/gateway/btw_api.go pkg/gateway/btw_api_test.go pkg/gateway/processes_api.go pkg/gateway/processes_api_test.go
grep -c 'func (s \*Server) handleMemoriesReset' pkg/gateway/memories_api.go
grep -n 'io.ReadAll(io.LimitReader(r.Body, 64<<10))' pkg/gateway/memories_api.go
grep -n 'bytes\.' pkg/gateway/memories_api.go
grep -n 'io.LimitReader' pkg/gateway/memories_api.go
grep -c 'func readSideQuestion' pkg/gateway/btw_api.go
grep -c 'func (s \*Server) handleSideQuestionAsk' pkg/gateway/btw_api.go
grep -n 'sideQuestionBodyLimit = 64 << 10' pkg/gateway/btw_api.go
grep -n 'sideQuestionMaxBytes = 16 << 10' pkg/gateway/btw_api.go
grep -n 'var errSideQuestionRequired' pkg/gateway/btw_api.go
grep -c 'func readProcessStopReason' pkg/gateway/processes_api.go
grep -c 'func (s \*Server) handleProcessesStop' pkg/gateway/processes_api.go
grep -n 'processStopBodyLimit = 8 << 10' pkg/gateway/processes_api.go
grep -n 'processStopReasonLimit = 4 << 10' pkg/gateway/processes_api.go
grep -c 'trailing JSON content' pkg/gateway/memories_api.go
grep -c 'request body too large' pkg/gateway/memories_api.go
grep -c 'MaxBytesReader' pkg/gateway/memories_api.go
grep -c 'trailing JSON content' pkg/gateway/btw_api.go
grep -c 'trailing JSON content' pkg/gateway/processes_api.go
grep -c 'MaxBytesReader' pkg/gateway/btw_api.go
grep -c 'MaxBytesReader' pkg/gateway/processes_api.go
grep -c '^func TestMemories' pkg/gateway/memories_api_test.go
grep -c '^func TestMemoriesReset' pkg/gateway/memories_api_test.go
grep -c '^func Test' pkg/gateway/btw_api_test.go
grep -c '^func Test' pkg/gateway/processes_api_test.go
grep -c '^func TestProcessesAPI' pkg/gateway/processes_api_test.go
grep -n 'fmt' pkg/gateway/btw_api_test.go
grep -c 'require' pkg/gateway/btw_api_test.go
grep -c '^func memoriesFilesServer' pkg/gateway/memories_api_test.go
grep -c '^func writeMemoryFile' pkg/gateway/memories_api_test.go
grep -c '^func newProcessAPIFixture' pkg/gateway/processes_api_test.go
```

在干净 worktree 上的实跑期望（作者在基线树 post-633 核过）：

- 第一条：空输出。
- `handleMemoriesReset` / `readSideQuestion` / `handleSideQuestionAsk` / `readProcessStopReason` / `handleProcessesStop` 五条定义 `grep -c` → 各 **1**。
- `grep -n 'io.ReadAll(io.LimitReader(r.Body, 64<<10))'` → **恰 1 行**（基线 `pkg/gateway/memories_api.go:179`）。
- `grep -n 'bytes\.' pkg/gateway/memories_api.go` → **恰 2 行**（`:184`、`:185`，即删段后必须一并删 import 的依据）。
- `grep -n 'io.LimitReader' pkg/gateway/memories_api.go` → **恰 2 行**（`:179` 的 `io.ReadAll(io.LimitReader(…))` 与 `:530` 批删的 `io.LimitReader(r.Body, 1<<16)`；本计划改后为 1 行；**若 638 已合入则为 1 行 / 改后 0 行**）。
- `sideQuestionBodyLimit = 64 << 10` → **恰 1 行**（`:26`）；`sideQuestionMaxBytes = 16 << 10` → **恰 1 行**（`:28`）；`var errSideQuestionRequired` → **恰 1 行**（`:32`）。
- `processStopBodyLimit = 8 << 10` → **恰 1 行**（`:29`）；`processStopReasonLimit = 4 << 10` → **恰 1 行**（`:31`）。
- `trailing JSON content`：`memories_api.go` → **2**（settings 1 + file write 1；**若 638 已合入则为 3**）、`btw_api.go` → **0**、`processes_api.go` → **0**。
- `request body too large`：`memories_api.go` → **2**（file write 两处；**若 638 已合入则为 4**）。
- `MaxBytesReader`：`memories_api.go` → **1**（**若 638 已合入则为 2**）、`btw_api.go` → **1**、`processes_api.go` → **1**。
- `^func TestMemories`（`memories_api_test.go`）→ **28**，其中 `^func TestMemoriesReset` → **7**（本计划新增后分别 29 / 8；**若 638 已合入则分别 29 / 7 → 改后 30 / 8**）。
- `^func Test`（`btw_api_test.go`）→ **2**（本计划新增后 3）；`^func Test`（`processes_api_test.go`）→ **5**，其中 `^func TestProcessesAPI` → **5**（本计划新增后各 6）。
- `grep -n 'fmt' pkg/gateway/btw_api_test.go` → **0 行**；`grep -c 'require' pkg/gateway/btw_api_test.go` → **0**（两条确认该测试文件确实待补 `fmt` 与 `require` import）。
- `memoriesFilesServer` / `writeMemoryFile` / `newProcessAPIFixture` 三条 helper 定义 `grep -c` → 各 **1**。
- `sideQuestionMaxBytes`、`processStopReasonLimit` 与 610/620 契约段：`grep -c '6\*memory.MemoryFileMaxBytes' pkg/gateway/memories_api.go` → **1**；`grep -c 'content exceeds the 2 MiB write limit' pkg/gateway/memories_api.go` → **2**。

任何一条与上面不符（内容不符，不是行号移动）→ `STOP 1`。

### Step 1: 新增回归测试（此步不改生产代码，必须先红）

本步只有测试块，共 **4 个 EDIT 块**，按顺序：

1. `pkg/gateway/memories_api_test.go`：锚在文件最后一个函数 `TestMemoriesFileWriteEchoesCleanedPath` 结尾（`require.FileExists(t, filepath.Join(global.MemoryRoot, filepath.FromSlash(ask.echoed)))` + `}` + `}`，全文唯一），追加新用例。
2. `pkg/gateway/btw_api_test.go`：改 import 块，补 `"fmt"`（stdlib 组）与 `"github.com/stretchr/testify/require"`（项目包组末尾，gofmt 排序正确）。
3. `pkg/gateway/btw_api_test.go`：锚在文件最后一个函数 `TestSideQuestionsAPIWithoutAnEngine` 结尾（`if out.Status != turn.SideQuestionFailed || out.Response != turn.SideQuestionNoService {` + `t.Fatalf("outcome = %+v", out)` + `}` + `}`，全文唯一），追加新用例。
4. `pkg/gateway/processes_api_test.go`：锚在文件最后一个函数 `TestProcessesAPIRequiresControlPlaneAuth` 结尾（`require.Equal(t, float64(0), after["count"], "body %v", after)` + `}`，全文唯一），追加新用例。

**本步只加测试，验证预期失败**；本步结束后累计补丁块数 = **K_red = 4**（`python3 /tmp/memory-plans-gen/replay.py --plan <本计划> --tree <副本> --upto-block 4` 机械验证：恰好只回放这 4 个测试块，不含任何生产块）。四块的转绿时刻：块 1 在 Step 2（第 5、6 块）之后，块 2 与块 3 在 Step 3（第 7、8、9 块）之后，块 4 在 Step 4（第 10、11、12 块）之后。

<!-- EDIT pkg/gateway/memories_api_test.go -->
Find:
```go
		require.FileExists(t, filepath.Join(global.MemoryRoot, filepath.FromSlash(ask.echoed)))
	}
}
```
Replace:
```go
		require.FileExists(t, filepath.Join(global.MemoryRoot, filepath.FromSlash(ask.echoed)))
	}
}

// F1 (plan 641): the reset body is one JSON document inside its wire budget,
// the rule the settings and memory-file endpoints keep: trailing content is
// refused instead of dropped, and a body past the budget is refused as too
// large instead of being cut in half and answered as a malformed document.
func TestMemoriesResetReadsOneJSONDocumentWithinItsBudget(t *testing.T) {
	s, global, _, _ := memoriesFilesServer(t)
	marker := filepath.Join(global.MemoryRoot, "MEMORY.md")
	reset := func(body string) *httptest.ResponseRecorder {
		rr := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/memories/reset", strings.NewReader(body))
		s.handleMemoriesReset(rr, req)
		return rr
	}

	// Trailing content is refused, and the refusal lands before anything is
	// cleared: the marker memory file is still there.
	writeMemoryFile(t, global, "MEMORY.md", "# keep", time.Time{})
	for _, body := range []string{`{"scope":"global"}{"scope":"all"}`, `{"scope":"global"} {}`, `{"scope":"global"} tail`} {
		rr := reset(body)
		require.Equal(t, http.StatusBadRequest, rr.Code, body)
		require.Equal(t, "trailing JSON content", strings.TrimSpace(rr.Body.String()), body)
		require.FileExists(t, marker, body)
	}

	// Trailing whitespace is not a second document: the reset runs.
	rr := reset("{\"scope\":\"global\"}\n")
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	require.NoFileExists(t, marker)

	// A body past the 64 KiB wire budget is refused as too large, and clears
	// nothing.
	writeMemoryFile(t, global, "MEMORY.md", "# keep", time.Time{})
	over := `{"scope":"global","session_id":"` + strings.Repeat("x", 70<<10) + `"}`
	rr = reset(over)
	require.Equal(t, http.StatusRequestEntityTooLarge, rr.Code, rr.Body.String())
	require.Contains(t, rr.Body.String(), "request body too large")
	require.FileExists(t, marker)
}
```

<!-- EDIT pkg/gateway/btw_api_test.go -->
Find:
```go
import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/mcp"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)
```
Replace:
```go
import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/mcp"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
	"github.com/stretchr/testify/require"
)
```

<!-- EDIT pkg/gateway/btw_api_test.go -->
Find:
```go
	if out.Status != turn.SideQuestionFailed || out.Response != turn.SideQuestionNoService {
		t.Fatalf("outcome = %+v", out)
	}
}
```
Replace:
```go
	if out.Status != turn.SideQuestionFailed || out.Response != turn.SideQuestionNoService {
		t.Fatalf("outcome = %+v", out)
	}
}

// F2 (plan 641): the ask body's wire budget covers the worst JSON spelling of
// a full-size question, and the body is one JSON document: a question at the
// content ceiling spelled in \uXXXX escapes is answered, trailing content is
// refused, and a body past the wire budget is a 413 rather than a bad request.
func TestSideQuestionAskReadsOneJSONDocumentWithinItsBudget(t *testing.T) {
	s := &Server{Core: &turn.Service{}}
	srv := NewRestServer("")
	s.AttachExtraRoutes(srv)
	ask := func(body string) *httptest.ResponseRecorder {
		rr := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/chat/sessions/s1/side-questions", strings.NewReader(body))
		srv.Handler.ServeHTTP(rr, req)
		return rr
	}
	errorOf := func(rec *httptest.ResponseRecorder) (string, string) {
		t.Helper()
		var answer struct {
			Error   string `json:"error"`
			Message string `json:"message"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &answer), "refusal is not the JSON error shape: %q", rec.Body.String())
		return answer.Error, answer.Message
	}

	// A question at the content ceiling whose JSON spells every byte as an
	// escape outgrows the 64 KiB wire limit this endpoint used to hold; the
	// question itself is legal, so it is decoded and sent on.
	full := strings.Repeat("<", sideQuestionMaxBytes)
	escaped, err := json.Marshal(map[string]string{"question": full})
	require.NoError(t, err)
	require.Greater(t, len(escaped), 64<<10, "the escaped question did not outgrow the old wire limit")
	rr := ask(string(escaped))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var out turn.SideQuestionOutcome
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &out), rr.Body.String())
	require.Equal(t, full, out.Question, "the decoded question did not survive the wire budget")

	// The content ceiling itself is unchanged, and it is still a bad request.
	tooLong, err := json.Marshal(map[string]string{"question": strings.Repeat("x", sideQuestionMaxBytes+1)})
	require.NoError(t, err)
	rr = ask(string(tooLong))
	require.Equal(t, http.StatusBadRequest, rr.Code, rr.Body.String())
	code, message := errorOf(rr)
	require.Equal(t, "invalid_body", code)
	require.Equal(t, fmt.Sprintf("question is longer than %d bytes", sideQuestionMaxBytes), message)

	// One JSON document and nothing after it.
	for _, body := range []string{`{"question":"why?"}{"question":"again"}`, `{"question":"why?"} {}`, `{"question":"why?"} tail`} {
		rr := ask(body)
		require.Equal(t, http.StatusBadRequest, rr.Code, body)
		code, message := errorOf(rr)
		require.Equal(t, "invalid_body", code, body)
		require.Equal(t, "trailing JSON content", message, body)
	}

	// Trailing whitespace is not a second document.
	rr = ask("{\"question\":\"why?\"}\n")
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

	// A body past the wire budget answers the 413 sentence the other
	// endpoints answer, never a 400 about a malformed body.
	huge, err := json.Marshal(map[string]string{"question": strings.Repeat("<", 40<<10)})
	require.NoError(t, err)
	require.Greater(t, len(huge), 6*sideQuestionMaxBytes+(1<<16))
	rr = ask(string(huge))
	require.Equal(t, http.StatusRequestEntityTooLarge, rr.Code, rr.Body.String())
	code, message = errorOf(rr)
	require.Equal(t, "body_too_large", code)
	require.Equal(t, "request body too large", message)
}
```

<!-- EDIT pkg/gateway/processes_api_test.go -->
Find:
```go
	require.Equal(t, float64(0), after["count"], "body %v", after)
}
```
Replace:
```go
	require.Equal(t, float64(0), after["count"], "body %v", after)
}

// F3 (plan 641): the stop body's wire budget covers the worst JSON spelling of
// a full-size reason, and the body is one JSON document: a reason under the
// ceiling spelled in \uXXXX escapes is accepted, trailing content is refused,
// and a body past the wire budget is a 413 in the API's own error shape.
func TestProcessesAPIStopReadsOneJSONDocumentWithinItsBudget(t *testing.T) {
	f := newProcessAPIFixture(t)
	id := f.startProcess(f.env.Runner.Tools(), "sess-api-body-budget", "sleep 30")
	stop := fmt.Sprintf("/api/v1/processes/%d/stop", id)

	// A reason under the ceiling whose JSON spells every rune as an escape is
	// a body the 8 KiB wire limit this endpoint used to hold refused before
	// the reason was ever measured.
	reason := strings.Repeat("中", processStopReasonLimit/3)
	wire := `{"reason":"` + strings.Repeat(`\u4e2d`, processStopReasonLimit/3) + `"}`
	require.LessOrEqual(t, len(reason), processStopReasonLimit)
	require.Greater(t, len(wire), 8<<10, "the escaped reason did not outgrow the old wire limit")
	rec := f.do(http.MethodPost, stop, wire, f.token)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, reason, decodeProcessBody(t, rec)["kill_reason"], "the decoded reason did not survive the wire budget")

	// One JSON document and nothing after it: the refusal keeps the API's own
	// error shape.
	for _, body := range []string{`{"reason":"stop it"}{"reason":"again"}`, `{"reason":"stop it"} {}`, `{"reason":"stop it"} tail`} {
		rec := f.do(http.MethodPost, stop, body, f.token)
		require.Equal(t, http.StatusBadRequest, rec.Code, body)
		require.Equal(t, "application/json", rec.Header().Get("Content-Type"), body)
		answer := decodeProcessBody(t, rec)
		require.Equal(t, "invalid_body", answer["error"], body)
		require.Equal(t, "trailing JSON content", answer["message"], body)
	}

	// Trailing whitespace is not a second document.
	rec = f.do(http.MethodPost, stop, "{\"reason\":\"bye\"}\n", f.token)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, "bye", decodeProcessBody(t, rec)["kill_reason"])

	// A body past the wire budget is a 413 in the same error shape, never a
	// 400 about a malformed body.
	huge := `{"reason":"` + strings.Repeat(`\u4e2d`, 40000) + `"}`
	require.Greater(t, len(huge), 6*processStopReasonLimit+(1<<16))
	rec = f.do(http.MethodPost, stop, huge, f.token)
	require.Equal(t, http.StatusRequestEntityTooLarge, rec.Code, rec.Body.String())
	answer := decodeProcessBody(t, rec)
	require.Equal(t, "body_too_large", answer["error"])
	require.Equal(t, "request body too large", answer["message"])
}
```

**Verify**（本步必须红，且不是编译失败、不是 `no tests to run`）：

```bash
cd "$TREE" && go_env go test -tags fts5 ./pkg/gateway -count=1 -v \
  -run '^TestMemoriesReset|^TestSideQuestion|^TestBuildCoreServerServesSideQuestions$|^TestProcessesAPIStop' \
  > /tmp/plan641-red.log 2>&1; echo "exit=$?"         # 期望 exit=1
grep -c '^--- PASS:' /tmp/plan641-red.log             # 期望 11
grep -c '^--- FAIL:' /tmp/plan641-red.log             # 期望 3
! grep -q 'no tests to run' /tmp/plan641-red.log      # 期望无匹配
! grep -q 'build failed' /tmp/plan641-red.log         # 期望无匹配
gofmt -l pkg/gateway/memories_api_test.go pkg/gateway/btw_api_test.go pkg/gateway/processes_api_test.go   # 无输出
```

三条失败必须是（各一行 `Error: Not equal`，见 `评审记录` 红态原文）：`TestMemoriesResetReadsOneJSONDocumentWithinItsBudget`（`expected: 400` / `actual: 200`）、`TestSideQuestionAskReadsOneJSONDocumentWithinItsBudget`（`expected: 200` / `actual: 400`，`request body is not a JSON object: http: request body too large`）、`TestProcessesAPIStopReadsOneJSONDocumentWithinItsBudget`（`expected: 200` / `actual: 400`，同一句）。11 条 PASS 是既有 `TestMemoriesReset*` 7 条 + `TestSideQuestionsAPIWithoutAnEngine` + `TestBuildCoreServerServesSideQuestions` + `TestProcessesAPIStopRecordsReasonAndLogStaysReadable` + `TestProcessesAPIStopConflictCarriesTheRunningProcess`（`^TestProcessesAPIStop` 这个前缀同时命中两条既有 stop 用例）。

### Step 2: 修 `handleMemoriesReset` 的请求体读取（缺陷 1）

2 个 EDIT 块：先删掉只因旧读取方式存在的 `"bytes"` import（否则本步不能编译），再换解码段。`ResolveRootsForAgent`、`scope` 四档分发、`clearScope`、`cleanupFailure`、成功响应 `{"ok":true,"scope":…}` 一个字不动。本步完成后**累计块数 = 6**。

<!-- EDIT pkg/gateway/memories_api.go -->
Find:
```go
import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
```
Replace:
```go
import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
```

<!-- EDIT pkg/gateway/memories_api.go -->
Find:
```go
	raw, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if len(bytes.TrimSpace(raw)) > 0 {
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
```
Replace:
```go
	// The body is measured, never cut in half: a body past this budget is
	// refused as too large instead of being read as a malformed document, and
	// an empty body keeps picking the default scope. One JSON document and
	// nothing after it, the rule the settings and memory-file endpoints keep.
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

**Verify**（reset 焦点转绿 + 既有 reset 用例仍绿）：

```bash
cd "$TREE" && go_env go test -tags fts5 ./pkg/gateway -count=1 -v \
  -run '^TestMemoriesReset' > /tmp/plan641-reset-green.log 2>&1; echo "exit=$?"
grep -c '^--- PASS:' /tmp/plan641-reset-green.log   # 期望 8（7 条既有 + 1 条新）
grep -c '^--- FAIL:' /tmp/plan641-reset-green.log   # 期望 0
! grep -q 'no tests to run' /tmp/plan641-reset-green.log
gofmt -l pkg/gateway/memories_api.go               # 无输出
grep -c 'io.LimitReader' pkg/gateway/memories_api.go   # 期望 1（只剩批删那处）
```

### Step 3: 修 `readSideQuestion` 与 `handleSideQuestionAsk`（缺陷 2）

3 个 EDIT 块：常量与哨兵 → handler 的错误映射 → 解码段。`sideQuestionMaxBytes`、`sideQuestionAPIReady`、`s.Core.AskSideQuestion` 调用与成功响应一个字不动。本步完成后**累计块数 = 9**。

<!-- EDIT pkg/gateway/btw_api.go -->
Find:
```go
const (
	// sideQuestionBodyLimit bounds the ask request's body: a question of at
	// most sideQuestionMaxBytes plus its JSON framing.
	sideQuestionBodyLimit = 64 << 10
	// sideQuestionMaxBytes is the most a question may carry.
	sideQuestionMaxBytes = 16 << 10
)

// errSideQuestionRequired refuses a missing or blank question.
var errSideQuestionRequired = errors.New("question must not be blank")
```
Replace:
```go
const (
	// sideQuestionBodyLimit bounds the ask request's wire body: the content
	// ceiling at the worst JSON escaping ratio — an encoder that spells a
	// 3-byte rune as "\uXXXX" spends 6 bytes, and one that escapes ASCII too
	// spends 6 on a single byte — plus its framing. The content ceiling itself
	// is still checked below, on the decoded length, with the answer it has
	// always given.
	sideQuestionBodyLimit = 6*sideQuestionMaxBytes + (1 << 16)
	// sideQuestionMaxBytes is the most a question may carry.
	sideQuestionMaxBytes = 16 << 10
)

var (
	// errSideQuestionRequired refuses a missing or blank question.
	errSideQuestionRequired = errors.New("question must not be blank")
	// errSideQuestionBodyTooLarge and errSideQuestionTrailingJSON keep the
	// wire contract the settings and memory-file endpoints hold: a body past
	// its budget is too large, and nothing follows the one JSON document.
	errSideQuestionBodyTooLarge = errors.New("request body too large")
	errSideQuestionTrailingJSON = errors.New("trailing JSON content")
)
```

<!-- EDIT pkg/gateway/btw_api.go -->
Find:
```go
	question, err := readSideQuestion(w, r)
	if err != nil {
		code := "invalid_body"
		if errors.Is(err, errSideQuestionRequired) {
			code = "invalid_question"
		}
		writeJSONStatus(w, http.StatusBadRequest, map[string]any{"error": code, "message": err.Error()})
		return
	}
```
Replace:
```go
	question, err := readSideQuestion(w, r)
	if err != nil {
		status := http.StatusBadRequest
		code := "invalid_body"
		switch {
		case errors.Is(err, errSideQuestionBodyTooLarge):
			status, code = http.StatusRequestEntityTooLarge, "body_too_large"
		case errors.Is(err, errSideQuestionRequired):
			code = "invalid_question"
		}
		writeJSONStatus(w, status, map[string]any{"error": code, "message": err.Error()})
		return
	}
```

<!-- EDIT pkg/gateway/btw_api.go -->
Find:
```go
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, sideQuestionBodyLimit))
	if err := dec.Decode(&body); err != nil {
		if errors.Is(err, io.EOF) {
			return "", errSideQuestionRequired
		}
		return "", fmt.Errorf("request body is not a JSON object: %v", err)
	}
	if body.Question == nil {
```
Replace:
```go
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, sideQuestionBodyLimit))
	var tooLarge *http.MaxBytesError
	if err := dec.Decode(&body); err != nil {
		if errors.Is(err, io.EOF) {
			return "", errSideQuestionRequired
		}
		if errors.As(err, &tooLarge) {
			return "", errSideQuestionBodyTooLarge
		}
		return "", fmt.Errorf("request body is not a JSON object: %v", err)
	}
	// One JSON document and nothing after it, the rule the settings endpoint
	// keeps: trailing content is refused instead of silently dropped.
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		if errors.As(err, &tooLarge) {
			return "", errSideQuestionBodyTooLarge
		}
		return "", errSideQuestionTrailingJSON
	}
	if body.Question == nil {
```

**Verify**（旁问焦点转绿 + 既有两条旁问用例仍绿）：

```bash
cd "$TREE" && go_env go test -tags fts5 ./pkg/gateway -count=1 -v \
  -run '^TestSideQuestion|^TestBuildCoreServerServesSideQuestions$|^TestSideQuestionsAPIWithoutAnEngine$' \
  > /tmp/plan641-btw-green.log 2>&1; echo "exit=$?"
grep -c '^--- PASS:' /tmp/plan641-btw-green.log   # 期望 3（1 条新 + 2 条既有）
grep -c '^--- FAIL:' /tmp/plan641-btw-green.log   # 期望 0
! grep -q 'no tests to run' /tmp/plan641-btw-green.log
gofmt -l pkg/gateway/btw_api.go                   # 无输出
grep -c 'errSideQuestionBodyTooLarge' pkg/gateway/btw_api.go   # 期望 5
```

### Step 4: 修 `readProcessStopReason` 与 `handleProcessesStop`（缺陷 3）

3 个 EDIT 块：常量与哨兵 → handler 的错误映射 → 解码段。`processStopReasonLimit`、`processAPIEnv`、`processIDParam`、`process.DefaultStopReason`、`env.KillBackgroundProcess`、`writeProcessStopFailure` 与 `writeProcessError` 一个字不动。本步完成后**全部块数 = K_total = 12**。

<!-- EDIT pkg/gateway/processes_api.go -->
Find:
```go
const (
	// processStopBodyLimit bounds the stop request body: a 4 KiB reason plus
	// its JSON framing.
	processStopBodyLimit = 8 << 10
	// processStopReasonLimit is the most bytes a stop reason may carry.
	processStopReasonLimit = 4 << 10
	// processLogDefaultTail is the line count the log view returns when the
	// request names none.
	processLogDefaultTail = 200
)

var (
	// errProcessReasonRequired refuses an explicitly empty reason: a caller
	// that names a reason gives one; a caller that has none omits the field
	// and gets the panel's default sentence.
	errProcessReasonRequired = errors.New("reason must not be blank when given")
	// errProcessReasonTooLong refuses a reason past processStopReasonLimit.
	errProcessReasonTooLong = fmt.Errorf("reason is longer than %d bytes", processStopReasonLimit)
)
```
Replace:
```go
const (
	// processStopBodyLimit bounds the stop request's wire body: the reason
	// ceiling at the worst JSON escaping ratio — an encoder that spells a
	// 3-byte rune as "\uXXXX" spends 6 bytes, and one that escapes ASCII too
	// spends 6 on a single byte — plus its framing. The reason ceiling itself
	// is still checked below, on the decoded length.
	processStopBodyLimit = 6*processStopReasonLimit + (1 << 16)
	// processStopReasonLimit is the most bytes a stop reason may carry.
	processStopReasonLimit = 4 << 10
	// processLogDefaultTail is the line count the log view returns when the
	// request names none.
	processLogDefaultTail = 200
)

var (
	// errProcessReasonRequired refuses an explicitly empty reason: a caller
	// that names a reason gives one; a caller that has none omits the field
	// and gets the panel's default sentence.
	errProcessReasonRequired = errors.New("reason must not be blank when given")
	// errProcessReasonTooLong refuses a reason past processStopReasonLimit.
	errProcessReasonTooLong = fmt.Errorf("reason is longer than %d bytes", processStopReasonLimit)
	// errProcessBodyTooLarge and errProcessTrailingJSON keep the wire contract
	// the settings and memory endpoints hold: a body past its budget is too
	// large, and nothing follows the one JSON document.
	errProcessBodyTooLarge = errors.New("request body too large")
	errProcessTrailingJSON = errors.New("trailing JSON content")
)
```

<!-- EDIT pkg/gateway/processes_api.go -->
Find:
```go
	reason, err := readProcessStopReason(w, r)
	if err != nil {
		code := "invalid_body"
		if errors.Is(err, errProcessReasonRequired) || errors.Is(err, errProcessReasonTooLong) {
			code = "invalid_reason"
		}
		writeProcessError(w, http.StatusBadRequest, code, err.Error(), nil)
		return
	}
```
Replace:
```go
	reason, err := readProcessStopReason(w, r)
	if err != nil {
		// A body past its wire budget answers too large, not a malformed
		// body; the rest keep the shape they have always had, with trailing
		// content riding the invalid_body code.
		if errors.Is(err, errProcessBodyTooLarge) {
			writeProcessError(w, http.StatusRequestEntityTooLarge, "body_too_large", err.Error(), nil)
			return
		}
		code := "invalid_body"
		if errors.Is(err, errProcessReasonRequired) || errors.Is(err, errProcessReasonTooLong) {
			code = "invalid_reason"
		}
		writeProcessError(w, http.StatusBadRequest, code, err.Error(), nil)
		return
	}
```

<!-- EDIT pkg/gateway/processes_api.go -->
Find:
```go
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, processStopBodyLimit))
	if err := dec.Decode(&body); err != nil {
		if errors.Is(err, io.EOF) {
			return "", nil
		}
		return "", fmt.Errorf("request body is not a JSON object: %v", err)
	}
	if body.Reason == nil {
```
Replace:
```go
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, processStopBodyLimit))
	var tooLarge *http.MaxBytesError
	if err := dec.Decode(&body); err != nil {
		if errors.Is(err, io.EOF) {
			return "", nil
		}
		if errors.As(err, &tooLarge) {
			return "", errProcessBodyTooLarge
		}
		return "", fmt.Errorf("request body is not a JSON object: %v", err)
	}
	// One JSON document and nothing after it, the rule the settings endpoint
	// keeps: trailing content is refused instead of silently dropped.
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		if errors.As(err, &tooLarge) {
			return "", errProcessBodyTooLarge
		}
		return "", errProcessTrailingJSON
	}
	if body.Reason == nil {
```

**Verify**（stop 焦点转绿 + 既有五条进程 API 用例仍绿）：

```bash
cd "$TREE" && go_env go test -tags fts5 ./pkg/gateway -count=1 -v \
  -run '^TestProcessesAPI' > /tmp/plan641-stop-green.log 2>&1; echo "exit=$?"
grep -c '^--- PASS:' /tmp/plan641-stop-green.log   # 期望 6（5 条既有 + 1 条新）
grep -c '^--- FAIL:' /tmp/plan641-stop-green.log   # 期望 0
! grep -q 'no tests to run' /tmp/plan641-stop-green.log
gofmt -l pkg/gateway/processes_api.go             # 无输出
grep -c 'errProcessBodyTooLarge' pkg/gateway/processes_api.go   # 期望 5
```

### Step 5: 同族回归 + 归属包 + 架构门禁 + 静态检查

```bash
cd "$TREE" && go_env go test -tags fts5 ./pkg/gateway -count=1 -v \
  -run '^TestMemoriesResetReadsOneJSONDocumentWithinItsBudget$|^TestSideQuestionAskReadsOneJSONDocumentWithinItsBudget$|^TestProcessesAPIStopReadsOneJSONDocumentWithinItsBudget$|^TestMemoriesReset|^TestSideQuestionsAPIWithoutAnEngine$|^TestProcessesAPIErrorsAreTypedAndConsistent$' \
  > /tmp/plan641-family.log 2>&1; echo "exit=$?"
grep -c '^--- PASS:' /tmp/plan641-family.log   # 期望 12
grep -c '^--- FAIL:' /tmp/plan641-family.log   # 期望 0
! grep -q 'no tests to run' /tmp/plan641-family.log

cd "$TREE" && go_env go test -tags fts5 ./pkg/gateway -count=1        # 期望 ok
cd "$TREE" && go_env go test -tags fts5 ./pkg/architecture -count=1   # 期望 ok
cd "$TREE" && go_env go vet -tags fts5 ./pkg/gateway                  # 期望 exit 0、无输出
cd "$TREE" && gofmt -l pkg/gateway/memories_api.go pkg/gateway/memories_api_test.go pkg/gateway/btw_api.go pkg/gateway/btw_api_test.go pkg/gateway/processes_api.go pkg/gateway/processes_api_test.go   # 期望无输出
```

## Test plan

| 测试名 | 覆盖 |
|---|---|
| `TestMemoriesResetReadsOneJSONDocumentWithinItsBudget` | 缺陷 1 回归：三种尾随 body（`{...}{...}`、`{...} {}`、`{...} tail`）→ `400` + body 逐字 `trailing JSON content`，且 marker 记忆文件仍在（拒绝发生在任何清理之前）；尾随换行 `{"scope":"global"}\n` → `200` 且 marker 真的被清掉（不误伤）；71,714 字节的合法 JSON body（> 64 KiB 预算）→ `413` + `request body too large`，且 marker 仍在（不再被截断成 `unexpected EOF`） |
| `TestSideQuestionAskReadsOneJSONDocumentWithinItsBudget` | 缺陷 2 回归：内容恰在 `sideQuestionMaxBytes` 上限、JSON 用 `\u003c` 转义（线缆 98,319 > 旧的 65,536）的问题 → `200` 且 outcome 回显原问题（旧预算下是 `400 invalid_body`）；内容上限仍按解码长度判定（`sideQuestionMaxBytes+1` 个 `x` → `400` + `invalid_body` + 逐字 `question is longer than 16384 bytes`）；三种尾随 → `400` + `invalid_body` + 逐字 `trailing JSON content`；尾随换行 → `200`；线缆 245,775 字节（40 KiB `<` 的问题）→ `413` + `body_too_large` + 逐字 `request body too large` |
| `TestProcessesAPIStopReadsOneJSONDocumentWithinItsBudget` | 缺陷 3 回归：4,095 字节理由（1,365 个「中」）用 `\u4e2d` 转义（线缆 8,203 > 旧的 8,192）→ `200` 且 `kill_reason` 等于解码后的原文（旧预算下是 `400 invalid_body`）；三种尾随 → `400` + `Content-Type: application/json` + `invalid_body` + 逐字 `trailing JSON content`；尾随换行 → `200` 且 `kill_reason` 是 `bye`；线缆 240,013 字节 → `413` + `body_too_large` + 逐字 `request body too large` |

侧护栏（红态与绿态都必须 PASS 的既有用例）：`TestMemoriesResetRequiresStoreAndLeavesFilesUntouched`、`TestMemoriesResetClearsStoreAndFiles`、`TestMemoriesResetGlobalAndProjectScopes`（含 `{"scope":"bogus"}` / `{"scope":"project"}` / `{"unknown":1}` 三条 400）、`TestMemoriesResetSessionScopeNeedsSessionID`、`TestMemoriesResetSessionWithoutProjectNamesScope`、`TestMemoriesResetAllScopeWipesEveryScope`、`TestMemoriesResetReportsHalfClearedOnFileFailure`、`TestSideQuestionsAPIWithoutAnEngine`、`TestBuildCoreServerServesSideQuestions`（含 `{}` / `{"question":"   "}` / 空 body 三条 `400 invalid_question`）、`TestProcessesAPIListCoversMainAndPooledRunners`、`TestProcessesAPIStopRecordsReasonAndLogStaysReadable`、`TestProcessesAPIErrorsAreTypedAndConsistent`（`stop blank reason` / `stop reason too long` / `stop malformed body` 三条仍 400 + `invalid_reason`/`invalid_body`）、`TestProcessesAPIStopConflictCarriesTheRunningProcess`、`TestProcessesAPIRequiresControlPlaneAuth`。

参照的现有测试模式：`TestMemoriesFileWriteRefusesTrailingJSON`（`pkg/gateway/memories_api_test.go:928`，610 在兄弟接口上的同一手法）、`TestMemoriesFileWriteAcceptsEscapedNonASCIIContent`（`:887`，转义线缆预算的同一手法）、`TestMemoriesResetGlobalAndProjectScopes`（`:643`，reset 直调 + `strings.NewReader` body 的既有写法）、`TestSideQuestionsAPIWithoutAnEngine`（`pkg/gateway/btw_api_test.go:250`，真路由表 `AttachExtraRoutes` 的既有写法）、`TestProcessesAPIErrorsAreTypedAndConsistent`（`pkg/gateway/processes_api_test.go:276`，真 fixture + `f.do` + 错误形状断言）。

回归包与预期：`./pkg/gateway` 全量 `ok`（约 15–40s）、`./pkg/architecture` 全量 `ok`（约 3–14s）、`go vet -tags fts5 ./pkg/gateway` exit 0 无输出、六个目标文件 `gofmt -l` 无输出。

## Done criteria

- [ ] `git status --porcelain -- pkg/gateway/memories_api.go pkg/gateway/memories_api_test.go pkg/gateway/btw_api.go pkg/gateway/btw_api_test.go pkg/gateway/processes_api.go pkg/gateway/processes_api_test.go` 恰为 6 行（这六个文件）；`git diff --name-only -- pkg/gateway` 不含这六个文件以外的路径。
- [ ] `grep -c '^func TestMemories' pkg/gateway/memories_api_test.go` → **29**（既有 28 + 新增 1；**若 638 已合入：30**）；`grep -c '^func TestMemoriesReset' pkg/gateway/memories_api_test.go` → **8**（既有 7 + 新增 1）。
- [ ] `grep -c '^func Test' pkg/gateway/btw_api_test.go` → **3**（既有 2 + 新增 1）；`grep -c '^func Test' pkg/gateway/processes_api_test.go` → **6**（既有 5 + 新增 1）；`grep -c '^func TestProcessesAPI' pkg/gateway/processes_api_test.go` → **6**。
- [ ] 三条新函数名逐字就位：`grep -c '^func TestMemoriesResetReadsOneJSONDocumentWithinItsBudget(t \*testing\.T) {$' pkg/gateway/memories_api_test.go` → **1**；`grep -c '^func TestSideQuestionAskReadsOneJSONDocumentWithinItsBudget(t \*testing\.T) {$' pkg/gateway/btw_api_test.go` → **1**；`grep -c '^func TestProcessesAPIStopReadsOneJSONDocumentWithinItsBudget(t \*testing\.T) {$' pkg/gateway/processes_api_test.go` → **1**。
- [ ] `pkg/gateway/memories_api.go`：`grep -Fc 'io.LimitReader'` → **1**（只剩批删那处）；`grep -Fc 'trailing JSON content'` → **3**；`grep -Fc 'request body too large'` → **4**；`grep -Fc 'MaxBytesReader'` → **2**；`grep -Fc '"bytes"'` → **0**（import 已删）；`grep -Fc 'io.ReadAll(io.LimitReader(r.Body, 64<<10))'` → **0**。（**若 638 已合入**：`io.LimitReader` 0、`trailing JSON content` 4、`request body too large` 6、`MaxBytesReader` 3，其余不变。）
- [ ] `pkg/gateway/btw_api.go`：`grep -Fc 'sideQuestionBodyLimit = 6*sideQuestionMaxBytes + (1 << 16)'` → **1**；`grep -Fc 'sideQuestionBodyLimit = 64 << 10'` → **0**；`grep -Fc 'sideQuestionMaxBytes = 16 << 10'` → **1**（内容上限未改）；`grep -Fc 'errSideQuestionBodyTooLarge'` → **5**（var 定义 + 注释行 + 解码段 2 处返回 + handler 1 处判定）；`grep -Fc 'errSideQuestionTrailingJSON'` → **3**（var 定义 + 注释行 + 解码段返回各 1）；`grep -Fc 'trailing JSON content'` → **1**；`grep -Fc 'request body too large'` → **1**；`grep -Fc 'body_too_large'` → **1**。
- [ ] `pkg/gateway/processes_api.go`：`grep -Fc 'processStopBodyLimit = 6*processStopReasonLimit + (1 << 16)'` → **1**；`grep -Fc 'processStopBodyLimit = 8 << 10'` → **0**；`grep -Fc 'processStopReasonLimit = 4 << 10'` → **1**（内容上限未改）；`grep -Fc 'errProcessBodyTooLarge'` → **5**；`grep -Fc 'errProcessTrailingJSON'` → **3**；`grep -Fc 'trailing JSON content'` → **1**；`grep -Fc 'request body too large'` → **1**；`grep -Fc 'body_too_large'` → **1**；`grep -Fc 'errProcessReasonTooLong'` → **4**（var 定义 + 注释行 + handler 判定 + 解码段返回各 1，未增未减）。
- [ ] 焦点测试（memories reset）：`-run` 见 Commands 代码块 A，`grep -c '^--- PASS:'` = **1**、`grep -c '^--- FAIL:'` = **0**、`no tests to run` 为 0、命令 exit 0。
- [ ] 焦点测试（side question ask）：代码块 B，`^--- PASS:` = **1**、`^--- FAIL:` = **0**、`no tests to run` 为 0、exit 0。
- [ ] 焦点测试（process stop）：代码块 C，`^--- PASS:` = **1**、`^--- FAIL:` = **0**、`no tests to run` 为 0、exit 0。
- [ ] 同族回归：代码块 D，`^--- PASS:` = **12**、`^--- FAIL:` = **0**、`no tests to run` 为 0、exit 0。
- [ ] `go test -tags fts5 ./pkg/gateway -count=1` → `ok`；`go test -tags fts5 ./pkg/architecture -count=1` → `ok`；`go vet -tags fts5 ./pkg/gateway` exit 0 无输出；六个目标文件 `gofmt -l` 无输出。
- [ ] 未改 610/620/638 已定稿段与路由：`grep -Fc '6*memory.MemoryFileMaxBytes' pkg/gateway/memories_api.go` → **1**；`grep -Fc 'content exceeds the 2 MiB write limit' pkg/gateway/memories_api.go` → **2**；`grep -Fc 'feature_enabled is required when thread_id is given' pkg/gateway/memories_api.go` → **1**；`grep -Fc 'paths required' pkg/gateway/memories_api.go` → **1**；`git status --porcelain -- pkg/gateway/api_routes.go pkg/memory pkg/process pkg/turn` → 空输出。
- [ ] 被删行只落在要替换的那三段（数字实测）：`git diff -U0 -- pkg/gateway/memories_api.go | grep -c '^-[^-]'` → **8**（`"bytes"` import 1 行 + 旧读取/解码段 7 行）；`git diff -U0 -- pkg/gateway/btw_api.go | grep -c '^-[^-]'` → **7**（旧常量/注释 2 行 + 旧 `sideQuestionBodyLimit` 1 行 + 旧 `errSideQuestionRequired` 注释与 `var` 2 行 + 旧 handler 判错 1 行 + 旧 `writeJSONStatus` 调用 1 行）；`git diff -U0 -- pkg/gateway/processes_api.go | grep -c '^-[^-]'` → **3**（旧常量注释 2 行 + 旧 `processStopBodyLimit` 1 行）；三个测试文件各 **0**（纯追加）。

## STOP conditions

1. Step 0 的锚点/摘录与 `Current state` 不符（内容漂移，不是行号移动），或任一条计数与 Step 0 的期望不符（**638 已合入时按 Drift check 的允许偏移核对**）（`^func TestMemories` 不是 28、`^func TestMemoriesReset` 不是 7、`^func Test`(btw) 不是 2、`^func Test`(processes) 不是 5、两条 `io.ReadAll(io.LimitReader(r.Body, 64<<10))` / `bytes\.` / `io.LimitReader` 行数不符、`sideQuestionBodyLimit = 64 << 10` / `processStopBodyLimit = 8 << 10` 不是各 1 行等）。
2. 前置计划契约符号缺失：`sideQuestionMaxBytes`、`sideQuestionBodyLimit`、`processStopReasonLimit`、`processStopBodyLimit`、`handleMemoriesReset`、`readSideQuestion`、`handleSideQuestionAsk`、`readProcessStopReason`、`handleProcessesStop`、`writeJSONStatus`、`writeProcessError`、`memory.MemoryFileMaxBytes`、`memoriesFilesServer`、`writeMemoryFile`、`newProcessAPIFixture`、`decodeProcessBody` 中任何一个在目标文件/测试文件里找不到（说明基线被人改过）。
3. 完成本计划必须改 Out of scope 文件（例如为了「同族穷举」去动 `api_extra_*.go`、`agents_api.go`、`controlplane.go`、`api_routes.go`，或为了通过测试去改 `pkg/memory/**`、`pkg/turn/**`、`pkg/process/**`、610/620/638 已定稿的 handler，或为了引入共享 decoder 而新建文件）——停下报告，不要偷偷改、不要新增共享 helper。
4. 架构门禁（`fanOutBudgets`/分层/SQL 快照/schema 迁移）或任何仓库守卫要求超出本计划契约（本计划不涉及 SQL 与状态库结构；若为此要你加迁移、改快照或改路由，停下）。
5. 同一 Verify 命令修一次后第二次仍失败 → 停止并附两次完整输出。
6. 回归失败点落在非本计划改动的 peer 文件上（例如主检出里别人正在改的 `pkg/tui/*`、或 `pkg/gateway` 里 `files_write.go`/`skills_download.go` 等相邻站点）→ 原样上报，不修、不回退、不绕过。
7. 若某条既有断言与新契约冲突（例如某条既有测试期望 `400` 而本计划要求 `413`，或期望尾随 `200`）→ 停下报告，**不要**改写既有断言（Owner decisions 9 已核对不存在这种用例）。

## Maintenance notes

- **同族边界（本计划收口三处，不声称整个 `pkg/gateway` 干净）**：本计划收口的是 638 上报的三处「请求体读取」既有缺陷（`POST /api/memories/reset`、`POST /api/chat/sessions/:id/side-questions`、`POST /api/v1/processes/:id/stop`）。收口后这一族在这三条接口上清零；**不声称** `pkg/gateway` 的请求体读取整体干净：非测试代码里 `json.NewDecoder(io.LimitReader(r.Body…` / `io.LimitReader(r.Body…` 型 **23** 处、裸 `json.NewDecoder(r.Body)` **34** 处，仍有约 50 处在读请求体时不拒绝尾随文档。建议后续用一个 gateway 级共享 decoder（例如 `decodeOneJSONBody(w, r, limit, into)`，统一 `MaxBytesReader` + 两次 `Decode` 的 `*http.MaxBytesError` 判定 + `request body too large` / `trailing JSON content` 两句文案），把配置型 handler 一次性收口；本计划刻意不做这件事（会动 In scope 外的文件）。
- **刻意不做**：不引入共享 helper（三处虽有同型代码，但跨文件共享会让单计划 worktree 之间产生交叉依赖；且三处的错误写入形状不同：`http.Error` 纯文本 / `writeJSONStatus` / `writeProcessError`）；不改三个内容上限常量；不改错误文案里既有的 `request body is not a JSON object: %v` 前缀（那是坏 JSON 的诊断句，仍保留）；不动任何路由与成功响应形状。
- **非功能面**：
  - 延迟/资源：三处的线缆上限分别从 `64 KiB`（reset，**不变**）、`64 KiB → 160 KiB`（旁问，6×16 KiB + 64 KiB）、`8 KiB → 88 KiB`（stop，6×4 KiB + 64 KiB）。放大的是为 6:1 最坏转义算出的硬上限，且改用 `http.MaxBytesReader` 后超限即停止读取并回 413（比 `io.LimitReader` 先截断再当坏 JSON 更早、更省内存）；单请求线缆峰值上限仍是 160 KiB / 88 KiB / 64 KiB。三处各多一次 `Decode`（读到 `io.EOF` 即返回，成本是常量）。
  - 健壮性：三处都是「先读完再动状态」，尾随与超预算在**任何状态改动之前**拒绝——reset 不会清掉任何记忆行或文件（新测试用 marker 文件钉住），stop 不会杀掉进程（测试里 413/400 之后 `kill_reason` 仍是首次成功停止写的值，进程仍可再停）。没有新增等待、锁、goroutine 或后台任务，`r.Context()` 用法未变；`handleMemoriesReset` 的空 body 兼容（`io.EOF` 不是错误）与 `readProcessStopReason` 的空 body → `""` → 默认理由都原样保留。
  - 跨平台：`http.MaxBytesReader` 与 `io.EOF` 语义在 Windows/macOS/Linux 一致；测试里的「中」与 `\u4e2d`/`\u003c` 是字面量，与平台无关；不新增路径比较逻辑。
  - 用户可见文案：新增的 `request body too large` / `trailing JSON content` 与 610/638 逐字一致（英文短句、无中点、不暴露内部字段或 JSON 片段）；新增错误码 `body_too_large` 沿用既有 snake_case 风格（`preview_too_large`）。`frontend/src/lib/api.ts:29-46` 的 `getErrorMessage` 会优先显示 `error` 字段（既有行为，本计划不改前端，也不新增翻译键）。
- **回滚**：六个文件同一提交，`git revert <sha>` 即回滚；无数据迁移、无持久格式变更，回滚后无残留状态（被拒的请求从未动任何状态）。
- **reviewer 必查点**：① 三处首个 `Decode` 与尾随 `Decode` 都判了 `*http.MaxBytesError`（漏任一条会把超预算误答成 400）；② 三处内容上限判定仍在解码之后、文案未变，常量数值未变；③ `handleMemoriesReset` 删掉 `"bytes"` import 后仍能编译（`io` 仍有使用者：`io.EOF`），`btw_api.go` / `processes_api.go` 的 `fmt`/`io`/`errors` import 不变；④ 空 body 的两条既有语义（reset 默认 `scope=session`、stop 默认理由）未被 `io.EOF` 处理改动；⑤ 413 真的以 HTTP 413 落到响应（旁问走 `writeJSONStatus`、stop 走 `writeProcessError`），不是只换了错误文案；⑥ 测试里 `require.Greater(t, len(escaped), 64<<10)` / `require.Greater(t, len(wire), 8<<10)` 这两条前提断言仍在（它们钉住「探针确实造出了旧预算会拒的线缆体」，删掉会让红/绿失效）。

## 评审记录

### 起草 dry-run 自验（作者实跑）

- **基线树与副本**：公共基线 `/private/tmp/memory-plans-gen/base/post-633`（= `7d193fea` + 605–633 全部最终块）。副本都在 `/tmp` 内、用 `python3 /tmp/memory-plans-gen/mktree.py <树> --from-tree /private/tmp/memory-plans-gen/base/post-633 --go` 建：`/private/tmp/plans641/tree`（基线复现探针）、`/private/tmp/plans641/red`（红态）、`/private/tmp/plans641/grn`（绿态与 mutation）；**跑完已全部删除**。
- **基线复现（探针）**：临时探针 `pkg/gateway/zzprobe_test.go`（**已删，不进计划、不进仓库**），`go test -tags fts5 ./pkg/gateway -count=1 -v -run '^TestZZProbe'`（非锚定前缀，探针已删），三节探针原文逐字抄进 `Root cause and evidence`（`status=200` × 2 的尾随、`status=400 body="unexpected EOF"` 的 71,714 字节 reset、`status=400 … http: request body too large` 的 98,319 字节旁问与 8,203 字节 stop）。
- **回放命令与结果**：
  - 红态：`python3 /tmp/memory-plans-gen/replay.py --plan plans/641-gateway-body-read-family.md --tree /private/tmp/plans641/red --upto-block 4` → `OK 641-gateway-body-read-family.md: edits=4 new_files=0 files=pkg/gateway/btw_api_test.go,pkg/gateway/memories_api_test.go,pkg/gateway/processes_api_test.go`（只回放 4 个测试块，无生产块）。
  - 绿态：`python3 /tmp/memory-plans-gen/replay.py --plan plans/641-gateway-body-read-family.md --tree /private/tmp/plans641/grn` → `OK 641-gateway-body-read-family.md: edits=12 new_files=0 files=pkg/gateway/btw_api.go,pkg/gateway/btw_api_test.go,pkg/gateway/memories_api.go,pkg/gateway/memories_api_test.go,pkg/gateway/processes_api.go,pkg/gateway/processes_api_test.go`（目标文件恰为六个 In scope 文件）。
  - `replay.py --list-blocks` → **12 块**（1 memories_api_test、2–3 btw_api_test、4 processes_api_test、5–6 memories_api、7–9 btw_api、10–12 processes_api）；测试块 1..4 连续在前 → **K_red = 4**、**K_total = 12**。
  - 测试环境：`PKG_CONFIG_PATH="$TREE/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"`、`FOREBRAIN_HOME="$TREE/.home"`、`GOTMPDIR="$TREE/.gotmp"`、`CGO_ENABLED=1`、`-tags fts5 -count=1`；共享默认 `GOCACHE`，**未跑 `go clean -cache`**。
- **红态验证（`--upto-block 4`）**：`go test -tags fts5 ./pkg/gateway -count=1 -v -run '^TestMemoriesReset|^TestSideQuestion|^TestBuildCoreServerServesSideQuestions$|^TestProcessesAPIStop'` → **exit=1，`--- PASS:` 11，`--- FAIL:` 3，`no tests to run` 0，`build failed` 0**。三条失败原文（`Error: Not equal`）：
  - `TestMemoriesResetReadsOneJSONDocumentWithinItsBudget`（`memories_api_test.go:993`）：`expected: 400` / `actual  : 200`，`Messages: {"scope":"global"}{"scope":"all"}`
  - `TestSideQuestionAskReadsOneJSONDocumentWithinItsBudget`（`btw_api_test.go:306`）：`expected: 200` / `actual  : 400`，`Messages: {"error":"invalid_body","message":"request body is not a JSON object: http: request body too large"}`
  - `TestProcessesAPIStopReadsOneJSONDocumentWithinItsBudget`（`processes_api_test.go:410`）：`expected: 200` / `actual  : 400`，`Messages: {"error":"invalid_body","message":"request body is not a JSON object: http: request body too large"}`
  - 11 条 PASS 逐条为 `TestBuildCoreServerServesSideQuestions`、`TestSideQuestionsAPIWithoutAnEngine`、`TestMemoriesResetRequiresStoreAndLeavesFilesUntouched`、`TestMemoriesResetClearsStoreAndFiles`、`TestMemoriesResetGlobalAndProjectScopes`、`TestMemoriesResetSessionScopeNeedsSessionID`、`TestMemoriesResetSessionWithoutProjectNamesScope`、`TestMemoriesResetAllScopeWipesEveryScope`、`TestMemoriesResetReportsHalfClearedOnFileFailure`、`TestProcessesAPIStopRecordsReasonAndLogStaysReadable`、`TestProcessesAPIStopConflictCarriesTheRunningProcess`（既有断言一条都没红）。
- **绿态验证（全量 12 块）**：
  - `gofmt -l` 六个目标文件 → 无输出（exit 0）。
  - 焦点 A（`^TestMemoriesResetReadsOneJSONDocumentWithinItsBudget$`）→ exit 0，`--- PASS:` **1**，`--- FAIL:` 0；焦点 B（旁问）→ exit 0，**1** / 0；焦点 C（stop）→ exit 0，**1** / 0；`^TestProcessesAPI` → **6** PASS / 0 FAIL。
  - 同族回归 D（代码块 D 的 `-run`）→ exit 0，`--- PASS:` **12**，`--- FAIL:` 0，`no tests to run` 0（12 条名字逐个出现在 `--- PASS:` 行里）。
  - `go test -tags fts5 ./pkg/gateway -count=1` → `ok github.com/forebrain-harness/forebrain-harness/pkg/gateway 16.438s`；`go test -tags fts5 ./pkg/architecture -count=1` → `ok …/pkg/architecture 2.833s`；`go vet -tags fts5 ./pkg/gateway` → exit 0，无输出。
  - Done criteria 的 grep 计数在绿态副本上逐条实跑并等于计划写的数字：`memories_api.go` 的 `io.LimitReader`=1 / `trailing JSON content`=3 / `request body too large`=4 / `MaxBytesReader`=2 / `"bytes"`=0 / `io.ReadAll(io.LimitReader(r.Body, 64<<10))`=0 / `6*memory.MemoryFileMaxBytes`=1 / `content exceeds the 2 MiB write limit`=2 / `feature_enabled is required when thread_id is given`=1 / `paths required`=1；`btw_api.go` 的 8 条（1/0/1/5/3/1/1/1）；`processes_api.go` 的 9 条（1/0/1/5/3/1/1/1/4）；测试文件 `^func TestMemories`=29 / `^func TestMemoriesReset`=8 / `^func Test`(btw)=3 / `^func Test`(processes)=6 / `^func TestProcessesAPI`=6、三条新函数名精确模式各 1、`trailing JSON content` 在 memories/btw/processes 测试里 2/1/1、`body_too_large` 在 btw/processes 测试里 1/1。
  - 被删行（副本非 git 仓，用 `git diff --no-index -U0` 对齐，与 `git diff -U0` 同一种 myers 对齐）：`memories_api.go` = **8**、`btw_api.go` = **7**、`processes_api.go` = **3**，三个测试文件各 **0**（纯追加）；删掉的都只落在被替换的那三段里（`"bytes"` import 与旧读取/解码段、旧常量注释/旧 var 头/旧判错行、旧常量注释与旧 `processStopBodyLimit`），没有任何 `return`/`http.Error` 语义行被顺手删掉。
- **反证（mutation）**：在绿态副本上故意改坏 7 处（三处站点各覆盖「预算」与「尾随 / 413 分支」），每次改前备份、跑完立即恢复（`diff -q` 确认已还原，最后复跑同族回归仍 12 PASS / 0 FAIL、`gofmt -l` 空）：
  1. `btw_api.go` 预算 `6*sideQuestionMaxBytes + (1 << 16)` 改回 `64 << 10` → `TestSideQuestionAskReadsOneJSONDocumentWithinItsBudget` **FAIL**（`expected: 200` / `actual: 413`）。
  2. 删掉 `btw_api.go` `readSideQuestion` 里的尾随 `dec.Decode(&trailing)` 整段（保留新预算）→ 同一用例 **FAIL**（`expected: 400` / `actual: 200`，`Messages: {"question":"why?"}{"question":"again"}`），同命令的 `TestSideQuestionsAPIWithoutAnEngine` 仍 PASS。
  3. `processes_api.go` 预算 `6*processStopReasonLimit + (1 << 16)` 改回 `8 << 10` → `TestProcessesAPIStopReadsOneJSONDocumentWithinItsBudget` **FAIL**（`expected: 200` / `actual: 413`）。
  4. 删掉 `processes_api.go` `readProcessStopReason` 的尾随 `dec.Decode(&trailing)` 整段 → 同一用例 **FAIL**（`expected: 400` / `actual: 200`，`Messages: {"reason":"stop it"}{"reason":"again"}`），同命令的 `TestProcessesAPIErrorsAreTypedAndConsistent` 仍 PASS。
  5. 删掉 `memories_api.go` reset 的尾随 `decoder.Decode(&trailing)` 整段（保留 `MaxBytesReader` 与 413 分支）→ `TestMemoriesResetReadsOneJSONDocumentWithinItsBudget` **FAIL**（`expected: 400` / `actual: 200`，`Messages: {"scope":"global"}{"scope":"all"}`）。
  6. `memories_api.go` reset 的线缆预算 `64<<10` 放大成 `1<<20` → 同一用例 **FAIL**（`expected: 413` / `actual: 200`，`Messages: {"ok":true,"scope":"global"}`）。
  7. 删掉 `btw_api.go` 首个 `Decode` 里的 `errors.As(err, &tooLarge)` 分支（保留尾随检查与新预算）→ `TestSideQuestionAskReadsOneJSONDocumentWithinItsBudget` **FAIL**（`expected: 413` / `actual: 400`，`Messages: {"error":"invalid_body","message":"request body is not a JSON object: http: request body too large"}`）——证明「超预算 → 413」确实以 HTTP 413 落到响应，而不是只换了文案。
- **测试片段三问自检**：① helper 签名实读——`memoriesFilesServer(t) (*Server, memory.Root, memory.Root, string)`、`writeMemoryFile(t, root, rel, content, modTime) string`（`memories_api_test.go`），`newProcessAPIFixture(t) *processAPIFixture`、`(*processAPIFixture).startProcess(st, sessionID, command) int`、`(*processAPIFixture).do(method, target, body, token) *httptest.ResponseRecorder`、`decodeProcessBody(t, rec) map[string]any`（`processes_api_test.go`），`NewRestServer("")` + `AttachExtraRoutes(srv)`（`btw_api_test.go` 既有用法）；新用例只用各自已 import 的包，唯一新增 import 是 `btw_api_test.go` 的 `fmt` 与 `github.com/stretchr/testify/require`（块 2 定死）；② fake/触发前置——没有 fake：真 sqlite（`state.OpenStateForTest`）、真 `Server`、真记忆根/真路由表/真 `sleep 30` 子进程；旁问用例的 `turn.Service` 是零值（`sideQuestions == nil`），只用于让 `handleSideQuestionAsk` 越过 `sideQuestionAPIReady` 的 503、并在 body 被接受时回 `200` + `SideQuestionOutcome{Status: failed, Question: <原问题>}`（`turn/side_question.go:191` 分支），断言只取 `out.Question` 与状态码，不依赖任何真实模型；③ mount/stub 默认值——Go 侧无 stub；`memoriesFilesServer` 的 global 记忆根由新用例自己写 marker `MEMORY.md` 再 `NoFileExists` 校验，`newProcessAPIFixture` 不预置任何进程（新用例自己 `startProcess` 拿 `id` 后再停），stop 用例里 400/413 都发生在 `KillBackgroundProcess` 之前（`kill_reason` 仍是首次成功停止写入的值，拒绝不会污染断言）。
- **未跑及原因**：`go test ./...` 全仓全量（耗时超单条 3 分钟上限，按规则只跑受影响包 `./pkg/gateway` 与 `./pkg/architecture`）；Windows/Linux 真机（只在 macOS 上跑；本改动只用 `http.MaxBytesReader`/`io.EOF`/`encoding/json` 的跨平台语义）；真实浏览器/VS Code 会话（本计划不触及前端与 UI 文案，新增两句是 gateway 内部错误串）；真实模型旁问会话（旁问用例用零值 `turn.Service`，引擎级行为由既有 `TestBuildCoreServerServesSideQuestions` 覆盖）；「把 `MaxBytesReader` 换回 `io.LimitReader`」未单跑（需同时恢复 `"bytes"` import，超出 mutation 范围；截断语义已由 6 号 mutation 与缺陷 1 的基线探针 `400 unexpected EOF` 共同覆盖）。

### 修订记录（第 1 轮评审后）

第 1 轮冷读评审结论 **REVISE**（2 MINOR，均为文档级算术/数字对账；块、契约、用例与 STOP 一字未改，仍 12 块、K_red=4、K_total=12）：

1. **CR641-01（MINOR，Why this matters 第 2 条中文触发场景算错）**：已把「贴 8 KB 中文→48 KB；11 KB 中文→66 KB 爆」的不实描述删掉，改为：非 ASCII `\uXXXX` 是 2:1（3 字节 rune→6 字节），满额 16,384 字节纯中文最坏 ≈32.8 KB < 旧 64 KiB 预算，纯中文撞不到旧预算；真正触发的是 ASCII 被转义的客户端（Go `json.Marshal` 把 `<`/`>`/`&` 写成 `\u003c` 等，6:1；满额 16,384 字节问题线缆 98,319 字节），被旧 64 KiB 预算判成 `400 request body is not a JSON object: http: request body too large`。缺陷 2 与修法不变。
2. **CR641-02（MINOR，638 先合入时数字判据会误触 STOP 1）**：已在 Drift check 的允许项里加「638 已合入时：Step 0 允许 `io.LimitReader`=1、`^func TestMemories`=29；Done 允许 `io.LimitReader`=0、`trailing JSON content`=4、`request body too large`=6、`MaxBytesReader`=3、`^func TestMemories`=30（不算 STOP 1）」，并在 Step 0 的 `io.LimitReader` / `^func TestMemories` 两条、Done criteria 对应两条与 STOP 1 文字里同步括注（评审实跑 638→641 两计划可干净顺序回放，同族 12 PASS，gofmt 干净）。**第二轮补正（CR641-02 余项）**：Step 0 的 `trailing JSON content`=2 / `request body too large`=2 / `MaxBytesReader`=1 三行各加「若 638 已合入：3 / 4 / 2」，`^func TestMemoriesReset` 的 638 允许值由 8 更正为 **7**（8 是本计划新增后的值），Drift check 允许项同步补列这三项与 `^func TestMemoriesReset`=7。

### 第 1 轮修订 focused 闭环（同一评审员，qkey/deepseek-flash@max）

评审结论：**APPROVE**，CR641-01/02 全部 CLOSED（评审独立在 `/tmp/rv641*` 建树复跑，跑完已删；两轮闭环确认）：

- **CR641-01 CLOSED**：`Why this matters` 第 2 条已重写为「非 ASCII `\uXXXX` 是 2:1，满额 16,384 字节纯中文最坏 ≈32.8 KB < 旧 64 KiB 预算，纯中文撞不到旧预算；真正触发的是 ASCII 被转义的客户端（Go `json.Marshal` 把 `<`/`>`/`&` 写成 `\u003c` 等，6:1；满额 16,384 字节问题线缆 98,319 字节）→ 旧预算回 `400 request body is not a JSON object: http: request body too large`」；与 `:28`（6:1 最坏）、`:84`（2:1）自洽，缺陷 2 与修法未变。
- **CR641-02 CLOSED**：Drift check 允许项已补列 638 已合入时 Step 0 允许 `io.LimitReader`=1、`^func TestMemories`=29、`trailing JSON content`=3、`request body too large`=4、`MaxBytesReader`=2、`^func TestMemoriesReset`=7；Done 允许 `io.LimitReader`=0、`trailing JSON content`=4、`request body too large`=6、`MaxBytesReader`=3、`^func TestMemories`=30；Step 0 的 `:577`/`:580`/`:581`/`:582`/`:583` 各行加 638 允许括注（`^func TestMemoriesReset` 638 允许值 7，改后 8）；Done `:1246`/`:1249` 与 STOP 1 同步括注；修订记录追加「第二轮补正（CR641-02 余项）」。评审实测 638-only 树 1/29/3/4/2/7、638+641 树 0/4/6/3/30 与 `^func TestMemoriesReset`=8 逐条相等；638→641 顺序回放 clean（`edits=6`→`edits=12`）且六文件 `gofmt` 空。

评审复跑：12 块/K_red=4/K_total=12/目标 ⊆ 6 文件未变；STOP 1–7 闭合、全文仅引 `STOP 1`(×7)/`STOP 3`(×2)；无 `/Users/`；表格 `-run` 未变。第 1 轮已实跑验证的块/契约/用例/红绿/mutation 因块内容逐字未变而沿用；本轮未重跑整包（纯文档级数字对账）。

## 执行记录（2026-12-29）

- **评审**：**APPROVE**（0 修订轮）。焦点 A/B/C 各 1 PASS、同族回归 D 12 PASS、`pkg/gateway` `ok 15.326s`、`pkg/architecture` `ok 2.707s`；逐条 grep 门全中且都落在计划为「638 已合入」预写的期望值上（`^func TestMemories` 30、`^TestMemoriesReset` 8、btw/processes 测试 3/6/6；`memories_api.go` `io.LimitReader` 0 / `trailing JSON content` 4 / `request body too large` 6 / `MaxBytesReader` 3；btw 与 processes 的新预算公式各 1、旧预算字面量各 0、内容上限保留、两个哨兵 5 与 3、`body_too_large` 1；删行 8/7/3、三个测试文件 0）。
- **执行者**：`qkey/DeepSeek-Flash@max`，worktree `.worktrees/exec-641-gateway-body-read`，提交 `68ac4232`（`fix(gateway): read one JSON body within budget for memories reset, side questions and stop`）。
- **收口**：ff-only 落 dev `68ac4232`（未 push）；worktree/分支已删。
