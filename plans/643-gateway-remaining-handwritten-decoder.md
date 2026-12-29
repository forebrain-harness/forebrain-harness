# Plan 643: 网关剩余 10 处手写 MaxBytesReader decoder 并入 decodeJSONBody（7 个兄弟文件，642 刻意延后的清零）

- **Generated and delivered by**: qkey/deepseek-flash@max
- **Review rounds**: 1
- **Last review conclusion**: APPROVE (第 1 轮冷读直接 APPROVE；CR643-01 文档级 MINOR 已修)

> **Executor instructions**: 逐步执行，每条 Verify 跑完并确认预期结果再往下。遇到 STOP conditions 立刻停下报告，不得自行发挥。不改 `plans/README.md`，不改本计划文件（状态由 reviewer 维护）。本计划是 642 的下半场：642 把 `pkg/gateway` 里 64 处解码统一到 `pkg/gateway/json_body.go` 的 `decodeJSONBody`，并把 **7 个兄弟文件里的 10 处已带 `http.MaxBytesReader` 的手写 decoder** 留在白名单（owner 追问「为什么要刻意延后」→ 没有技术阻塞，只是沿用了 642 的固定 scope）。本计划把这 **10 处全部**并入同一 helper，使 `pkg/gateway` 生产代码里 `json.NewDecoder(` 只剩 **3 处**（helper 自身 1 + 2 处非请求体读取），**零手写请求体 decoder**。
>
> **Drift check (run first)**:
> `git status --porcelain -- pkg/gateway/btw_api.go pkg/gateway/btw_api_test.go pkg/gateway/controlplane.go pkg/gateway/controlplane_test.go pkg/gateway/login_api.go pkg/gateway/login_api_test.go pkg/gateway/models_api.go pkg/gateway/models_api_test.go pkg/gateway/processes_api.go pkg/gateway/processes_api_test.go pkg/gateway/skill_versions.go pkg/gateway/skill_versions_test.go pkg/gateway/skills_download.go pkg/gateway/skills_download_test.go`
> 在从 `7d193fea` 切出的干净 worktree 里应为**空输出**。再对照 `Current state` 逐段核对 10 处站点摘录、`json_body.go` 的 helper API 摘录与 4 条既有测试摘录（`TestWebSessionCreateRejectsOversizedBody`、`TestAuthLoginPastedCallbackNeedsAPendingChatGPTLogin` 的 `"a body past the limit"` 子测试、`TestSideQuestionAskReadsOneJSONDocumentWithinItsBudget`、`TestProcessesAPIStopReadsOneJSONDocumentWithinItsBudget`）。允许行号移动；`Depends on` 计划（638、641、642）合入基线树带来的变化属**预期**（`json_body.go` 存在、`btw_api.go`/`processes_api.go` 已有 641 的 `MaxBytesReader` + 双 `Decode`、`skills_download.go` 已有 638 的 `limit` 段）。**本计划要改的代码块摘录与 `Current state` 内容不符（内容漂移，不是行号移动）→ `STOP 1`**；`Depends on` 的契约符号（`decodeJSONBody`、`jsonBodyStrict()`、`jsonBodyAllowEmpty()`、`errJSONBodyTooLarge`、`errJSONTrailing`、`jsonBodyStatus`、`writeJSONBodyError`、`jsonBodyLimitDefault`）任一缺失 → `STOP 2`。

## Status

- **Priority**: P2
- **Effort**: S
- **Risk**: LOW（只把 7 个兄弟文件里 10 处**已经在用 `http.MaxBytesReader`** 的手写 decoder 改调同一个 helper；预算数值、`DisallowUnknownFields`、空 body 语义、普通解析错误的状态码与文案逐字不变；新增行为只有「尾随 JSON → 400 `trailing JSON content`」与「超预算 → 413 `request body too large`」两条家族统一拒绝；1 条既有测试断言按契约更新（400 → 413，tightening），`./pkg/gateway` 与 `./pkg/architecture` 全包可跑）
- **Depends on**: `plans/638-gateway-file-write-delete-family.md`、`plans/641-gateway-body-read-family.md`、`plans/642-gateway-json-body-decoder-unify.md`（638 定稿「一个 JSON 文档 + `request body too large` 413 + `trailing JSON content` 400」；641 把同一契约铺到 `/btw` 与 `/processes/:id/stop` 并钉下 `6*内容上限 + (1<<16)` 公式；642 把这套契约收敛成 `pkg/gateway/json_body.go` 的 `decodeJSONBody` 并把本计划这 10 处留在白名单。本计划只做并入，**不改 `json_body.go`**）
- **Category**: bug
- **Planned at**: commit `7d193fea`（dev，2026-12-28；Wave 6；基线树 `/private/tmp/memory-plans-gen/base/post-642` = post-641 + 642 最终 85 块回放，已含 638/641/642 修复）

## Owner decisions

owner 追问 642 的方案为什么把 10 处刻意延后，并要求「网关泛化 decoder 一致性本期闭环」——642 的白名单里没有技术阻塞（这 10 处**已经**带 `http.MaxBytesReader`、不会被截断，只是缺尾随检查、与家族实现分叉），只是沿用了 642 的固定 scope。本计划把这 10 处清零。以下契约本批定死，执行器不得二选一：

1. **helper 复用，不改 `pkg/gateway/json_body.go`**：10 处一律改调 `decodeJSONBody(w, r, <原预算>, &dst, <opts...>)`。`json_body.go` 的签名/常量/哨兵**一个字都不改**（`decodeJSONBody`、`jsonBodyStrict()`、`jsonBodyAllowEmpty()`、`errJSONBodyTooLarge`、`errJSONTrailing`、`jsonBodyStatus`、`writeJSONBodyError`、`jsonBodyLimitSmall`、`jsonBodyLimitDefault`）。`json_body.go` 与 `json_body_test.go` 都在 **Out of scope**。
2. **预算数值不变（逐站点见下表）**：`4096`、`8<<10`、`1<<20`（写作 `jsonBodyLimitDefault`，数值逐位相同）、`16<<10` ×3、`64<<10`、`sideQuestionBodyLimit`、`processStopBodyLimit`、`limit := int64(6*workshopFileMaxBytes + (1 << 16))`。**不新增、不收紧、不放宽任何一个预算**。
3. **strict 只在今天 strict 的站点**：只有 `handleWebSessionCreate`（`controlplane.go`）今天调 `decoder.DisallowUnknownFields()` → 传 `jsonBodyStrict()`；其余 9 处**不加** strict。
4. **空 body 语义逐站点按基线判断（不改语义）**：
   - `readSideQuestion`（`btw_api.go`）与 `readProcessStopReason`（`processes_api.go`）今天把首个 `Decode` 的 `io.EOF` 当成**没有 body**（btw 继续落到「question 必填」400 `invalid_question`，processes 返回 `""` 用面板默认句）→ 传 `jsonBodyAllowEmpty()`，行为逐字不变。
   - `handleAuthLoginCallback`（`login_api.go`）今天空 body 答 400 `bad_request` → 不传 allowEmpty，`writeJSONBodyError(w, err, "bad_request")` 让空 body / 截断 body 仍答 400 `bad_request`。
   - `skill_versions.go` 三处（publish / restore / pull）外面有 `if r.Body != nil` 守卫 → **守卫保留**（`httptest.NewRequest(..., nil)` 的 `r.Body` 是 nil，`http.MaxBytesReader` 会读到 nil），守卫内不传 allowEmpty（今天空 body 也进 `Decode` 并答 400）。
   - `decodeLLMModelBody`、`handleSkillsDownloadBatchWith`、`handleSkillFileWriteWith` 三处今天空 body 也进 `Decode` → 不传 allowEmpty，行为不变（`io.EOF` 原样返回，按各自的普通错误分支回答）。
5. **错误映射逐站点逐字保留今天的形状与文案**（下表「错误形状」列）；两个**新增**的统一拒绝按家族句子写进该 handler 自己的形状：
   - 超预算 → **413** + 文案逐字 `request body too large`；
   - 尾随 JSON → **400** + 文案逐字 `trailing JSON content`。
6. **10 处逐站点契约表（定死，执行器照表落地）**：

| # | 文件 / 站点 | 今日预算 | 今日 strict | 空 body | 今日错误形状（逐字） | 改后错误形状 | 新增行为 | 641 哨兵处置 |
|---|---|---|---|---|---|---|---|---|
| 1 | `btw_api.go` `readSideQuestion`（`handleSideQuestionAsk` 调） | `sideQuestionBodyLimit` | 否 | 当「没有 body」 | 413 `{"error":"body_too_large","message":"request body too large"}`；缺 question 400 `{"error":"invalid_question","message":"question must not be blank"}`；其它 400 `{"error":"invalid_body","message":"request body is not a JSON object: <err>"}`；尾随 400 `{"error":"invalid_body","message":"trailing JSON content"}` | **逐字不变**（尾随走 `readSideQuestion` 返回的 `errJSONTrailing`，落 handler 默认分支 → `invalid_body` + `trailing JSON content`；超预算走 `errJSONBodyTooLarge` → 413 `body_too_large`） | 无（641 已有） | 删 `errSideQuestionBodyTooLarge` / `errSideQuestionTrailingJSON`，handler 改判 `errJSONBodyTooLarge` |
| 2 | `controlplane.go` `handleWebSessionCreate` | `4096` | **是** | 当空文档（`{}`） | 解析失败 400 `err.Error()`；尾随 400 `trailing JSON content`；超预算今天 **400** `http: request body too large` | 解析失败 400 `err.Error()`（`writeJSONBodyError(w, err, "")`）；尾随 400 `trailing JSON content`；超预算 **413 `request body too large`** | 超预算 400 → **413**（tightening，既有测试断言同步更新） | — |
| 3 | `login_api.go` `handleAuthLoginCallback` | `8<<10` | 否 | 400 `bad_request` | 任何解码失败或不带 url → 400 `bad_request` | 解码失败 400 `bad_request`（`writeJSONBodyError(w, err, "bad_request")`）；空 url 400 `bad_request`（原句不变）；超预算 **413 `request body too large`**；尾随 **400 `trailing JSON content`** | 超预算 413 / 尾随 400（今天都答 400 `bad_request`；尾随今天被静默接受、回调直接 202） | — |
| 4 | `models_api.go` `decodeLLMModelBody`（签名 `(w, r, into any) bool` 不变，7 个调用点不动（本文件 5 处 + `subscriptions_api.go:448` + `variables_api.go:74`）） | `1<<20` → `jsonBodyLimitDefault` | 否 | 解析失败 400 | 任何解码失败 → 400 `{"error": <llmText "请求格式不正确" / "the request body is not valid JSON">}` | `jsonBodyStatus(err, llmText(r, "请求格式不正确", "the request body is not valid JSON"))` → 超预算 **413 `{"error":"request body too large"}`**、尾随 **400 `{"error":"trailing JSON content"}`**、其余 400 双语原句（`writeJSONStatus`，形状不变） | 超预算 413 / 尾随 400（今天两者都是 400 同一句；尾随今天被静默接受） | — |
| 5 | `processes_api.go` `readProcessStopReason`（`handleProcessStop` 调） | `processStopBodyLimit` | 否 | 当「没有 body」（返回 `""`） | 413 `{"error":"body_too_large","message":"request body too large"}`；其它 400 `{"error":"invalid_body","message":"request body is not a JSON object: <err>"}`；尾随 400 `invalid_body` + `trailing JSON content`；空 reason 400 `invalid_reason` | **逐字不变**（同 #1 的机制） | 无（641 已有） | 删 `errProcessBodyTooLarge` / `errProcessTrailingJSON`，handler 改判 `errJSONBodyTooLarge` |
| 6 | `skill_versions.go` `handleSkillPublishWith` | `16<<10` | 否 | 400（`if r.Body != nil` 守卫保留） | 解码失败 400 `err.Error()` | 解码失败 400 `err.Error()`（`writeJSONBodyError(w, err, "")`）；超预算 **413 `request body too large`**；尾随 **400 `trailing JSON content`** | 超预算 413 / 尾随 400（尾随今天被静默接受，**草稿直接发布成 v(N+1)**） | — |
| 7 | `skill_versions.go` `handleSkillVersionRestoreWith` | `16<<10` | 否 | 同 #6 | 同 #6 | 同 #6 | 同 #6 | — |
| 8 | `skill_versions.go` `handleSkillPullWith` | `16<<10` | 否 | 同 #6 | 同 #6 | 同 #6 | 同 #6 | — |
| 9 | `skills_download.go` `handleSkillsDownloadBatchWith` | `64<<10` | 否 | 400 | 解码失败 400 `err.Error()` | 解码失败 400 `err.Error()`（`writeJSONBodyError(w, err, "")`）；超预算 **413 `request body too large`**；尾随 **400 `trailing JSON content`** | 超预算 413 / 尾随 400（尾随今天被静默接受，**直接回 200 的 zip**） | — |
| 10 | `skills_download.go` `handleSkillFileWriteWith` | `limit := int64(6*workshopFileMaxBytes + (1 << 16))` | 否 | 400 | 超预算 413 `request body too large`；尾随 400 `trailing JSON content`；其它 400 `err.Error()` | **逐字不变**（改调 helper 后走 `writeJSONBodyError(w, err, "")`：413 / 400 trailing / 400 `err.Error()` 三段逐一相同） | 无（638 已有） | — |

7. **唯一改动的既有断言（tightening，非放宽）**：`pkg/gateway/controlplane_test.go` 的 `TestWebSessionCreateRejectsOversizedBody` 对 8192 字节的 `POST /api/auth/session` body 期望 `400` → 改成 `http.StatusRequestEntityTooLarge` + `want 413`（同一个拒绝，状态码从「格式错」改成家族统一的「太大」）；`pkg/gateway/login_api_test.go` 的 `TestAuthLoginPastedCallbackNeedsAPendingChatGPTLogin` 的 `"a body past the limit"` 子测试对 9 KiB 的 body 期望 `400 bad_request` → 改成 `413 request body too large`（同样是 tightening）。这两条是 7 个文件里**全部**被改动的既有断言；执行中发现**其它**既有断言与新契约冲突 → `STOP 4`。
8. **不改**：路由（`pkg/gateway/api_routes.go`）、`pkg/gateway/json_body.go` 及其测试、成功响应形状、任何常量（`sideQuestionBodyLimit`、`sideQuestionMaxBytes`、`processStopBodyLimit`、`processStopReasonLimit`、`workshopFileMaxBytes`、`skillsDownloadMaxNames`）、`decodeLLMModelBody` 的签名与 7 个调用点、`cacheLLMModel`/`handleSkillFileWriteWith` 的 `content exceeds the 1 MiB write limit` 判定、任何 SQL/schema/snapshot、任何前端（`frontend/**`）与 VS Code（`editors/**`）代码。
9. **收口后的白名单（验收计数）**：本计划落地后 `pkg/gateway` 生产代码里 `json.NewDecoder(` 恰为 **3** 处 —— `json_body.go:72`（helper 自身，642 新增）+ `api_extra_settings.go:1493`（`strings.NewReader(string(raw))`，不是请求体）+ `wsevents.go:364`（`bytes.NewReader(raw)`，不是请求体）；`json.NewDecoder(http.MaxBytesReader` / `json.NewDecoder(r.Body` / `json.NewDecoder(io.LimitReader(r.Body` 三形态合计为 **0**（除 helper 自身的那一行，它计在 `http.MaxBytesReader` 形态里 → 见 Done criteria 的判据写法：`grep -rn "json.NewDecoder(http.MaxBytesReader…" pkg/gateway/*.go | grep -v _test | grep -v '^pkg/gateway/json_body.go:'` = 0）。

## Why this matters

- **同一个网关里，同一件事今天仍有两种答案**。请求体带第二份 JSON（`{"names":["one"]}{"names":["two"]}`）：`memories`/files/btw/processes/skills 文件写会 400 `trailing JSON content`；而 `login` 的回调、`models` 的写、`skill_versions` 的 publish/restore/pull、`skills` 批量下载 **5 处仍静默丢掉第二份**、按第一份成功返回 200（本计划实跑探针：publish 带 `{"note":"v2"}{"note":"another"}` **直接把草稿发布成 v2 并回 200**；批量下载带两份 `names` **回了 200 的 zip**；login 回调带第二份 **回了 202、登录直接完成**）。客户端无法知道哪一份生效。
- **超预算的 body 仍被说成两种话**：`controlplane` 的签到、`login` 回调、`models` 写、`skill_versions` 三处、`skills` 批量下载共 **7 处**把「太大」答成 `400 http: request body too large` / `400 请求格式不正确` / `400 bad_request`，而 638/641/642 的站点答 `413 request body too large`。调用方无法写一条统一的重试/提示逻辑。
- 修好之后：`pkg/gateway` 里**所有**请求体解码只有一个实现、一种分类（413 太大 / 400 尾随 / 400 该 handler 原句），10 处今天所有能成功的请求仍然成功；`json.NewDecoder(` 只剩 helper 自身与 2 处非请求体读取，642 的「刻意延后」清零。

## Root cause and evidence

因果链（每环在基线树 `/private/tmp/memory-plans-gen/base/post-642` 核实）：

1. **触发**：`pkg/gateway` 生产代码里 10 处请求体 decoder 用 `json.NewDecoder(http.MaxBytesReader(w, r.Body, <budget>))` 手写（实测 `grep -rn "json.NewDecoder(" pkg/gateway/*.go | grep -v _test` → **13** 行 = 1 helper + **10 处站点** + 2 非请求体；`grep -rl` → 10 个文件）。这 10 处分属 7 个兄弟文件：`btw_api.go:99`、`controlplane.go:585`、`login_api.go:450`、`models_api.go:1410`、`processes_api.go:180`、`skill_versions.go:77/154/192`、`skills_download.go:333/845`。
2. **`json.Decoder.Decode` 只读第一个值**：第一个 JSON 文档之后的字节留在 reader 里且从不再次读取。641 只在 `btw_api.go` 与 `processes_api.go` 上补了第二个 `Decode`（这两处行为已对）；**其余 8 处仍是单次 `Decode`** → 第二份文档被静默丢弃，请求按第一份执行并返回 200。
3. **手写的超预算分类各自为政**：`controlplane.go:585` / `login_api.go:450` / `models_api.go:1410` / `skill_versions.go:77,154,192` / `skills_download.go:333` 拿到 `*http.MaxBytesError` 后直接 `http.Error(w, err.Error(), 400)` 或落进「格式错」文案，于是「太大」被报成 400；只有 `skills_download.go:845`（638）与 `btw`/`processes`（641）正确答 413。
4. **641 的哨兵与 642 的哨兵重复**：`errSideQuestionBodyTooLarge`/`errSideQuestionTrailingJSON`（`btw_api.go:41-42`）与 `errProcessBodyTooLarge`/`errProcessTrailingJSON`（`processes_api.go:50-51`）与 642 的 `errJSONBodyTooLarge`/`errJSONTrailing`（`json_body.go:28-29`）文本逐字相同，两套实现同时存在。

基线树探针（在 `/private/tmp/p643` 里用一份临时 `_test.go` 实跑，随后已删；`./pkg/gateway` 基线 `ok`）：

```
=== RUN   TestProbe643BaselineBehaviour
    zz_probe643_test.go:25: PROBE controlplane oversize = 400 "http: request body too large"
    zz_probe643_test.go:34: PROBE login trailing = 202 ""
    zz_probe643_test.go:41: PROBE models trailing = ok=true code=200 body="" id=m1
    zz_probe643_test.go:48: PROBE models oversize = ok=false code=400 body="{\"error\":\"请求格式不正确\"}"
    zz_probe643_test.go:67: PROBE skill publish trailing = 200 "{\"status\":\"ok\",\"version\":2}"
    zz_probe643_test.go:72: PROBE skill restore oversize = 400 "http: request body too large"
    zz_probe643_test.go:80: PROBE skills batch trailing = 200 ct="application/zip" len=204
    zz_probe643_test.go:85: PROBE skills batch oversize = 400 "http: request body too large"
--- PASS: TestProbe643BaselineBehaviour (0.02s)
```

三条读得出来：① `POST /api/skills/gw-ops/publish` 带 `{"note":"v2"}{"note":"another"}` **照样把草稿发布成 v2**（200，第二份被丢掉）；② `POST /api/skills/download` 带 `{"names":["one"]}{"names":["two"]}` **照样回了 200 的 zip**；③ `POST /api/auth/login/chatgpt/<id>/callback` 带一份合法地址**加一份第二文档** 照样 **202**、登录完成。同时四个站点的超预算都答 `400`（`http: request body too large` / `请求格式不正确`），而 638/641 的站点答 413。

## Current state

以下摘录全部读自基线树 `/private/tmp/memory-plans-gen/base/post-642`（行号仅作参考）。

**`pkg/gateway/json_body.go`（642 定稿的共享实现，本计划只调用它，一个字不改）**：

```go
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
```

```go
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

func writeJSONBodyError(w http.ResponseWriter, err error, fallback string) {
	status, message, _ := jsonBodyStatus(err, fallback)
	http.Error(w, message, status)
}
```

哨兵与常量（`json_body.go:14-30`）：`jsonBodyLimitSmall = 1 << 16`、`jsonBodyLimitDefault = 1 << 20`、`errJSONBodyTooLarge = errors.New("request body too large")`、`errJSONTrailing = errors.New("trailing JSON content")`。

**站点 1（#1）`pkg/gateway/btw_api.go`：641 的哨兵 + 手写 decoder（已对，但实现分叉）**

```go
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

```go
func readSideQuestion(w http.ResponseWriter, r *http.Request) (string, error) {
	var body struct {
		Question *string `json:"question"`
	}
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

（`btw_api.go` 的 `"encoding/json"` 与 `"io"` 两个 import 只被这一段用到：改后变成未使用 import，必须同一步删掉。）

**站点 2（#2）`pkg/gateway/controlplane.go`（`handleWebSessionCreate`：已有 strict + 尾随检查，超预算答 400）**

```go
	cfg := s.liveCfg() // liveCfg: runtime snapshot (plan 217) — must not be persistedConfig
	var req webSessionRequest
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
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

（`controlplane.go` 的 `"io"` 只被 `err != io.EOF` 这一行用到；`"encoding/json"` 还有 `json.Marshal`/`json.Unmarshal` 两处 → 只删 `"io"`。）

**站点 3（#3）`pkg/gateway/login_api.go`（`handleAuthLoginCallback`：单次 `Decode`，任何失败都答 `bad_request`）**

```go
	var body struct {
		URL string `json:"url"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&body); err != nil || strings.TrimSpace(body.URL) == "" {
		http.Error(w, "bad_request", http.StatusBadRequest)
		return
	}
	if login.status != authLoginPending || login.login == nil {
```

**站点 4（#4）`pkg/gateway/models_api.go`（`decodeLLMModelBody`，7 个调用点，签名不改）**

```go
// decodeLLMModelBody reads one JSON body, answering a malformed one itself.
func decodeLLMModelBody(w http.ResponseWriter, r *http.Request, into any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(into); err != nil {
		writeJSONStatus(w, http.StatusBadRequest, map[string]any{
			"error": llmText(r, "请求格式不正确", "the request body is not valid JSON"),
		})
		return false
	}
	return true
}
```

调用点（不动）：`models_api.go:716`、`:770`、`:989`、`:1046`、`:1108`，`subscriptions_api.go:448`，`variables_api.go:74`。`llmText(r, zh, en)` 在 `models_api.go:292`，无 `Accept-Language` 时取中文（`prefersEnglish` 返回 false）。该文件的 `"encoding/json"` **只**被 `decodeLLMModelBody` 那一行用到（`grep -n "\bjson\." pkg/gateway/models_api.go` 只命中 `:1410`）→ 改调 helper 后必须同一步删掉这个 import，否则编译不过。

**站点 5（#5）`pkg/gateway/processes_api.go`：641 的哨兵 + 手写 decoder**

```go
	// errProcessReasonTooLong refuses a reason past processStopReasonLimit.
	errProcessReasonTooLong = fmt.Errorf("reason is longer than %d bytes", processStopReasonLimit)
	// errProcessBodyTooLarge and errProcessTrailingJSON keep the wire contract
	// the settings and memory endpoints hold: a body past its budget is too
	// large, and nothing follows the one JSON document.
	errProcessBodyTooLarge = errors.New("request body too large")
	errProcessTrailingJSON = errors.New("trailing JSON content")
)
```

```go
		if errors.Is(err, errProcessBodyTooLarge) {
			writeProcessError(w, http.StatusRequestEntityTooLarge, "body_too_large", err.Error(), nil)
			return
		}
```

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

（`processes_api.go` 的 `"encoding/json"` 与 `"io"` 都只被这一段用到 → 两个 import 都要删。）

**站点 6–8（#6/#7/#8）`pkg/gateway/skill_versions.go`（publish / restore / pull 三处，外面都有 `if r.Body != nil` 守卫）**

```go
	var body struct {
		Note string `json:"note"`
	}
	if r.Body != nil {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
```

```go
	var body struct {
		ReplaceDraft bool `json:"replace_draft"`
	}
	if r.Body != nil {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	svc, err := s.skillLifecycleService(launch)
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	if err := svc.RestoreVersionAsDraft(name, version, body.ReplaceDraft); err != nil {
```

```go
	if err := svc.PullUpdate(r.Context(), name, body.ReplaceDraft); err != nil {
```

（`skill_versions.go` 的 `"encoding/json"` 还被 `json.NewEncoder(w).Encode(...)` 多处使用 → **不删 import**。）

**站点 9–10（#9/#10）`pkg/gateway/skills_download.go`**

```go
	var body struct {
		Names []string `json:"names"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
```

```go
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
	if len(body.Content) > workshopFileMaxBytes {
```

（`skills_download.go` 的 `"io"` 还被 `io.Copy`/`io.ReadAll` 用，`"errors"` 还被上传分支用，`"encoding/json"` 还被 `json.NewEncoder` 用 → **不删 import**。）

**既有测试摘录（本计划要改/要复用的锚点）**

`pkg/gateway/controlplane_test.go`（夹具 `webSessionTestServer`，本计划改断言 400 → 413）：

```go
func TestWebSessionCreateRejectsOversizedBody(t *testing.T) {
	_, handler := webSessionTestServer("gw-secret")

	big := fmt.Sprintf(`{"token":"%s"}`, strings.Repeat("a", 8192))
	req := httptest.NewRequest(http.MethodPost, "/api/auth/session", strings.NewReader(big))
	rr := httptest.NewRecorder()
	handler(rr, req)

	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rr.Code)
	}
}
```

`pkg/gateway/login_api_test.go`（`loginStubs(t)` / `loginAPIServer(t)` / `startLogin` / `awaitPending` / `loginStatus` / `pastedCallback(do, provider, id, pasted)` 都是该文件里现成的 helper；`gatewayDo` 形如 `do(method, target, body...)`，带 body 时设 `Content-Type: application/json`）：

```go
	t.Run("a body past the limit", func(t *testing.T) {
		loginStubs(t)
		_, do := loginAPIServer(t)
		id := startLogin(t, do, authLoginChatGPT)
		awaitPending(t, do, authLoginChatGPT, id)

		big, err := json.Marshal(map[string]string{"url": strings.Repeat("x", 9<<10)})
		require.NoError(t, err)
		rec := do(http.MethodPost, "/api/auth/login/"+authLoginChatGPT+"/"+id+"/callback", string(big))
		require.Equal(t, http.StatusBadRequest, rec.Code)
		require.Equal(t, "bad_request", strings.TrimSpace(rec.Body.String()))
	})
}
```

`pkg/gateway/btw_api_test.go`（641 已钉住 #1 的响应形状，本计划**一行不改**，改后必须仍然全绿）：

```go
	// One JSON document and nothing after it.
	for _, body := range []string{`{"question":"why?"}{"question":"again"}`, `{"question":"why?"} {}`, `{"question":"why?"} tail`} {
		rr := ask(body)
		require.Equal(t, http.StatusBadRequest, rr.Code, body)
		code, message := errorOf(rr)
		require.Equal(t, "invalid_body", code, body)
		require.Equal(t, "trailing JSON content", message, body)
	}
```

`pkg/gateway/processes_api_test.go`（641 已钉住 #5 的响应形状，本计划**一行不改**）：

```go
	rec = f.do(http.MethodPost, stop, huge, f.token)
	require.Equal(t, http.StatusRequestEntityTooLarge, rec.Code, rec.Body.String())
	answer := decodeProcessBody(t, rec)
	require.Equal(t, "body_too_large", answer["error"])
	require.Equal(t, "request body too large", answer["message"])
```

`pkg/gateway/skill_versions_test.go` 现成夹具：`newSkillVersionsServer(t, home) (*Server, skillsRoot)` 与 `versionRouteReq(method, target string, params map[string]string, body string) *http.Request`（`body == ""` 时 `httptest.NewRequest(..., nil)`，`r.Body` 为 nil）；`pkg/gateway/skills_download_test.go` 现成夹具：`rulesServer(t) (*Server, home, workspace)`、`writeGatewaySkill(t, dir, name)`。

**项目约定**：Go 文件 gofmt 无输出；测试用 `CGO_ENABLED=1 go test -tags fts5 … -count=1`，并带 `PKG_CONFIG_PATH="$TREE/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"`；Conventional Commits + `git commit -s`；用户可见文案不用中点 `·`、不暴露内部字段名；本计划新增的任何文案都只用家族既有两句（`trailing JSON content` / `request body too large`），不新增句子。

## Commands you will need

设 `WT` 为派发方给你的 worktree 根（如 `.worktrees/plan-643`），`MAIN_CHECKOUT` 为主检出路径（派发方告知；命令里不要写死绝对家目录）。

```bash
# worktree 准备（只在缺件时做一次）：Go 侧 go:embed 要 pkg/gateway/dist，third_party 取回件是软链
cd "$WT"
cp -R "$MAIN_CHECKOUT/pkg/gateway/dist/." pkg/gateway/dist/    # 覆盖 .gitkeep，补齐真实构建产物（缺它 ./pkg/architecture 的 TestWebBuildLoadsNoExternalAsset 会红）
for n in libtokenizers pdfium; do [ -e "third_party/$n" ] || ln -sfn "$MAIN_CHECKOUT/third_party/$n" "third_party/$n"; done
```

```bash
# Go 测试的公共环境前缀。TREE / PKG_CONFIG_PATH / go_env 都是 shell 状态：
# 每开一个新 shell 都要先跑一遍这三行，下面 A–E 与表格里的命令都依赖它们。
export TREE="$WT"
export PKG_CONFIG_PATH="$TREE/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
go_env() { FOREBRAIN_HOME="$(mktemp -d)" GOTMPDIR="${TMPDIR:-/tmp}" CGO_ENABLED=1 "$@"; }
```

| Purpose | Command | Expected on success |
|---|---|---|
| gofmt | `cd "$TREE" && gofmt -l pkg/gateway/` | 无输出（exit 0） |
| vet（同时是整包编译门） | `cd "$TREE" && go_env go vet -tags fts5 ./pkg/gateway` | exit 0，无输出 |
| 手写请求体 decoder 归零 | `cd "$TREE" && grep -rn "json.NewDecoder(http.MaxBytesReader\|json.NewDecoder(r.Body\|json.NewDecoder(io.LimitReader(r.Body" pkg/gateway/*.go \| grep -v _test \| grep -v '^pkg/gateway/json_body.go:' \| wc -l` | 恰为 `0` |
| `json.NewDecoder(` 总量 | `cd "$TREE" && grep -rn "json.NewDecoder(" pkg/gateway/*.go \| grep -v _test \| wc -l` | 恰为 `3`（`json_body.go` + `api_extra_settings.go:1493` + `wsevents.go:364`） |
| 共享实现站点数 | `cd "$TREE" && grep -rn "decodeJSONBody(" pkg/gateway/*.go \| grep -v _test \| wc -l` | 恰为 `75`（1 个定义 + 74 个调用点） |
| 焦点测试 A（btw + processes 形状不变） | 下方代码块 A | exit 0；`grep -c '^--- PASS:'` 恰等于 2，`grep -c '^--- FAIL:'` 为 0，`! grep -q 'no tests to run'` |
| 焦点测试 B（本计划新增/更新的回归 5 条） | 下方代码块 B | exit 0；`grep -c '^--- PASS:'` 恰等于 5，`grep -c '^--- FAIL:'` 为 0，`! grep -q 'no tests to run'` |
| 同族回归 C（7 个兄弟文件既有测试 16 条） | 下方代码块 C | exit 0；`grep -c '^--- PASS:'` 恰等于 16，`grep -c '^--- FAIL:'` 为 0，`! grep -q 'no tests to run'` |
| 归属包回归 | `cd "$TREE" && go_env go test -tags fts5 ./pkg/gateway -count=1` | `ok`（实跑约 16s） |
| 架构门禁 | `cd "$TREE" && go_env go test -tags fts5 ./pkg/architecture -count=1` | `ok`（实跑约 3s） |

```bash
# A：641 已钉住的形状不变（2 条，本计划一行不改，改后必须仍绿）
cd "$TREE" && go_env go test -tags fts5 ./pkg/gateway -count=1 -v \
  -run '^TestSideQuestionAskReadsOneJSONDocumentWithinItsBudget$|^TestProcessesAPIStopReadsOneJSONDocumentWithinItsBudget$' \
  > /tmp/plan643-shape.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/plan643-shape.log; grep -c '^--- FAIL:' /tmp/plan643-shape.log; ! grep -q 'no tests to run' /tmp/plan643-shape.log

# B：本计划新增/更新的 5 条回归（Step 1 落地，Step 3–8 逐站点转绿）
cd "$TREE" && go_env go test -tags fts5 ./pkg/gateway -count=1 -v \
  -run '^TestWebSessionCreateRejectsOversizedBody$|^TestAuthLoginPastedCallbackNeedsAPendingChatGPTLogin$|^TestDecodeLLMModelBodyClassifiesOversizeAndTrailing$|^TestSkillVersionWritesRefuseTrailingAndOversizeBody$|^TestSkillDownloadBatchRefusesTrailingAndOversizeBody$' \
  > /tmp/plan643-focused.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/plan643-focused.log; grep -c '^--- FAIL:' /tmp/plan643-focused.log; ! grep -q 'no tests to run' /tmp/plan643-focused.log

# C：7 个兄弟文件的同族回归（16 条既有测试，全部不在本计划改动面之外的断言）
cd "$TREE" && go_env go test -tags fts5 ./pkg/gateway -count=1 -v \
  -run '^TestBuildCoreServerServesSideQuestions$|^TestSideQuestionsAPIWithoutAnEngine$|^TestWebSessionCreateSetsCookieForValidToken$|^TestWebSessionCreateMarksCookieSecureBehindHTTPS$|^TestWebSessionCreateRejectsWrongToken$|^TestWebSessionRoutesThroughFullChain$|^TestAuthLoginChatGPTAcceptsAPastedCallback$|^TestAuthLoginPastedCallbackRejectionIsReportedAndKeepsTheLoginPending$|^TestAuthLoginPastedCallbackNeverLeaksTheAddress$|^TestProcessesAPIStopRecordsReasonAndLogStaysReadable$|^TestProcessesAPIErrorsAreTypedAndConsistent$|^TestProcessesAPIStopConflictCarriesTheRunningProcess$|^TestSkillVersionRoutesServeStatePublishDiffDownload$|^TestWorkshopSkillFileWriteAcceptsEscapedNonASCIIContent$|^TestWorkshopSkillFileWriteRefusesTrailingJSON$|^TestSkillDownloadBatchHasOneTopDirPerSkill$|^TestSkillDownloadBatchMissingNamesFailsWholeRequest$|^TestSkillDownloadBatchCapsNames$|^TestLLMModelsAPIRefusesTheSameIdentity$|^TestLLMModelsAPIUpdateKeepsOrClearsTheKey$' \
  > /tmp/plan643-family.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/plan643-family.log; grep -c '^--- FAIL:' /tmp/plan643-family.log; ! grep -q 'no tests to run' /tmp/plan643-family.log
```

## Scope

**In scope**（只许修改这 **14** 个文件 = 7 生产 + 7 配对测试，硬边界，不得增删）：

生产文件（7 个）：

- `pkg/gateway/btw_api.go`
- `pkg/gateway/controlplane.go`
- `pkg/gateway/login_api.go`
- `pkg/gateway/models_api.go`
- `pkg/gateway/processes_api.go`
- `pkg/gateway/skill_versions.go`
- `pkg/gateway/skills_download.go`

测试文件（7 个）：

- `pkg/gateway/btw_api_test.go`（**不改任何一行**：641 的 `TestSideQuestionAskReadsOneJSONDocumentWithinItsBudget` 已经是 #1 形状不变的钉住方，本计划只要求它仍然绿）
- `pkg/gateway/controlplane_test.go`（只改 `TestWebSessionCreateRejectsOversizedBody` 一条断言 400 → 413）
- `pkg/gateway/login_api_test.go`（只改 `"a body past the limit"` 子测试的断言 + 新增 `"a body with a second document"` 子测试）
- `pkg/gateway/models_api_test.go`（只新增 `TestDecodeLLMModelBodyClassifiesOversizeAndTrailing`）
- `pkg/gateway/processes_api_test.go`（**不改任何一行**：641 的 `TestProcessesAPIStopReadsOneJSONDocumentWithinItsBudget` 已经是 #5 形状不变的钉住方）
- `pkg/gateway/skill_versions_test.go`（只新增 `TestSkillVersionWritesRefuseTrailingAndOversizeBody`）
- `pkg/gateway/skills_download_test.go`（只新增 `TestSkillDownloadBatchRefusesTrailingAndOversizeBody`）

**Out of scope**（不要碰，哪怕看起来相关）：

- `plans/README.md` 与本计划文件（状态由 reviewer 维护）。
- `pkg/gateway/json_body.go` 与 `pkg/gateway/json_body_test.go`（642 的共享实现：**一个字都不改**，本计划只调用它）。
- `pkg/gateway/api_extra_settings.go:1493`（`strings.NewReader(string(raw))`）与 `pkg/gateway/wsevents.go:364`（`bytes.NewReader(raw)`）：**不是请求体读取**，`json.NewDecoder(` 收口后仍剩这两处，它们不在本计划的白名单清理面内。
- `pkg/gateway/api_routes.go`、`pkg/gateway/server.go`、`pkg/gateway/subscriptions_api.go`、`pkg/gateway/variables_api.go`（`decodeLLMModelBody` 的调用点在它们里面，**签名不变、调用点不动**）。
- 上述 7 个生产文件里**除解码段以外**的一切：路由注册、成功响应形状、`handleSkillFileWriteWith` 的 `content exceeds the 1 MiB write limit` 判定、`handleSkillsDownloadBatchWith` 的 `names required` / `at most 50 skills per download` / `missing` 逻辑、`handleWebSessionCreate` 的 token 比较与 cookie 下发、`handleAuthLoginCallback` 的 `callbackReason` 与 409/404 分支、`readSideQuestion` 的 `question is longer than N bytes`、`readProcessStopReason` 的 `reason must not be blank when given` / `reason is longer than N bytes`、`llmText`/`llmRowProviderName`。
- `pkg/memory/**`、`pkg/config/**`、`pkg/state/**`、任何 SQL/schema/`pkg/architecture/testdata/sqlite_sql_snapshot.json`（本计划不涉及 SQL 字面量）。
- 任何前端（`frontend/**`）与 VS Code（`editors/**`）代码与文案。

## Git workflow

在派发方提供的 worktree（形如 `.worktrees/plan-643`）内工作，**不要自己创建 worktree**。按逻辑单元提交（Conventional Commits，例如 `fix(gateway): fold the last ten request-body decoders into decodeJSONBody`），提交用 `git commit -s`（DCO）并带 footer `Executed-by: qkey/deepseek-flash@max`（必须能过 `scripts/check-commit-message.sh` 与 `Executed-by` 格式规则）。**永不 push、永不 merge 到用户分支**。本计划不涉及 SQL 字面量与状态库结构，**不需要**再生 `pkg/architecture/testdata/sqlite_sql_snapshot.json`。

## Steps

### Step 0: 核实基线与漂移检查（不改代码）

```bash
cd "$WT"
git status --porcelain -- pkg/gateway/btw_api.go pkg/gateway/btw_api_test.go pkg/gateway/controlplane.go pkg/gateway/controlplane_test.go pkg/gateway/login_api.go pkg/gateway/login_api_test.go pkg/gateway/models_api.go pkg/gateway/models_api_test.go pkg/gateway/processes_api.go pkg/gateway/processes_api_test.go pkg/gateway/skill_versions.go pkg/gateway/skill_versions_test.go pkg/gateway/skills_download.go pkg/gateway/skills_download_test.go
grep -rn "json.NewDecoder(" pkg/gateway/*.go | grep -v _test | wc -l
grep -rn "json.NewDecoder(http.MaxBytesReader\|json.NewDecoder(r.Body\|json.NewDecoder(io.LimitReader(r.Body" pkg/gateway/*.go | grep -v _test | wc -l
grep -rn "json.NewDecoder(http.MaxBytesReader" pkg/gateway/btw_api.go pkg/gateway/controlplane.go pkg/gateway/login_api.go pkg/gateway/models_api.go pkg/gateway/processes_api.go pkg/gateway/skill_versions.go pkg/gateway/skills_download.go
grep -rn "decodeJSONBody(\|writeJSONBodyError(\|jsonBodyStatus(" pkg/gateway/*.go | grep -v _test | wc -l
grep -c "func decodeJSONBody\|func writeJSONBodyError\|func jsonBodyStatus\|func jsonBodyStrict\|func jsonBodyAllowEmpty" pkg/gateway/json_body.go
grep -c "errSideQuestionBodyTooLarge\|errSideQuestionTrailingJSON" pkg/gateway/btw_api.go
grep -c "errProcessBodyTooLarge\|errProcessTrailingJSON" pkg/gateway/processes_api.go
grep -c 'want 400' pkg/gateway/controlplane_test.go
grep -c 'a body past the limit' pkg/gateway/login_api_test.go
grep -c '^func TestDecodeLLMModelBodyClassifiesOversizeAndTrailing' pkg/gateway/models_api_test.go
grep -c '^func TestSkillVersionWritesRefuseTrailingAndOversizeBody' pkg/gateway/skill_versions_test.go
grep -c '^func TestSkillDownloadBatchRefusesTrailingAndOversizeBody' pkg/gateway/skills_download_test.go
```

期望输出（全部在 post-642 基线树上实跑核对过）：`git status` 空；`json.NewDecoder(` = **13**；三形态合计 = **11**（= `json_body.go:72` 的 1 处 helper 自身 + 本计划要清的 **10** 处站点，`grep -rl` 命中 10 个文件）；逐文件 `http.MaxBytesReader` 命中恰为 **10** 行 —— `btw_api.go:99`、`controlplane.go:585`、`login_api.go:450`、`models_api.go:1410`、`processes_api.go:180`、`skill_versions.go:77`、`skill_versions.go:154`、`skill_versions.go:192`、`skills_download.go:333`、`skills_download.go:845`（该 grep 只扫这 7 个文件，不含 `json_body.go`）；`decodeJSONBody(|writeJSONBodyError(|jsonBodyStatus(` 合计 = **128**；`json_body.go` 里 5 个定义计数 = **5**；`btw_api.go` 的 `errSideQuestionBodyTooLarge|errSideQuestionTrailingJSON` 命中行 = **7**、`processes_api.go` 的同族 = **7**（`grep -c` 数的是行数）；`controlplane_test.go` 的 `want 400` = **1**；`login_api_test.go` 的 `a body past the limit` = **1**；三条新测试函数计数 `TestDecodeLLMModelBodyClassifiesOversizeAndTrailing` / `TestSkillVersionWritesRefuseTrailingAndOversizeBody` / `TestSkillDownloadBatchRefusesTrailingAndOversizeBody` 都 = **0**。再逐段核对 `Current state` 的 10 处站点摘录、`json_body.go` 的 `decodeJSONBody` / `jsonBodyStatus` / `writeJSONBodyError` 摘录与 4 条既有测试摘录。任一摘录内容不符 → `STOP 1`；`decodeJSONBody` 等契约符号缺失 → `STOP 2`。

### Step 1: 新增回归测试（此步不改生产代码，必须先红）

五个 EDIT 块，全部只改测试文件：`controlplane_test.go` 更新 1 条既有断言（400 → 413，tightening）；`login_api_test.go` 更新 `"a body past the limit"` 子测试并新增 `"a body with a second document"` 子测试；`models_api_test.go` / `skill_versions_test.go` / `skills_download_test.go` 各追加 1 条新测试。**本步不改任何生产代码**。

本步结束后**累计补丁块数 = 5**（`K_red = 5`）；`python3 /tmp/memory-plans-gen/replay.py --plan <本计划> --tree <副本树> --upto-block 5` 应当让代码停在「只有测试、没有生产改动」的状态，跑下方 Verify 必须红。

<!-- EDIT pkg/gateway/controlplane_test.go -->
Find:
```go
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rr.Code)
	}
}
```
Replace:
```go
	if rr.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413", rr.Code)
	}
	if body := strings.TrimSpace(rr.Body.String()); body != "request body too large" {
		t.Fatalf("body = %q, want %q", body, "request body too large")
	}
}
```

<!-- EDIT pkg/gateway/login_api_test.go -->
Find:
```go
	t.Run("a body past the limit", func(t *testing.T) {
		loginStubs(t)
		_, do := loginAPIServer(t)
		id := startLogin(t, do, authLoginChatGPT)
		awaitPending(t, do, authLoginChatGPT, id)

		big, err := json.Marshal(map[string]string{"url": strings.Repeat("x", 9<<10)})
		require.NoError(t, err)
		rec := do(http.MethodPost, "/api/auth/login/"+authLoginChatGPT+"/"+id+"/callback", string(big))
		require.Equal(t, http.StatusBadRequest, rec.Code)
		require.Equal(t, "bad_request", strings.TrimSpace(rec.Body.String()))
	})
}
```
Replace:
```go
	t.Run("a body past the limit", func(t *testing.T) {
		loginStubs(t)
		_, do := loginAPIServer(t)
		id := startLogin(t, do, authLoginChatGPT)
		awaitPending(t, do, authLoginChatGPT, id)

		big, err := json.Marshal(map[string]string{"url": strings.Repeat("x", 9<<10)})
		require.NoError(t, err)
		rec := do(http.MethodPost, "/api/auth/login/"+authLoginChatGPT+"/"+id+"/callback", string(big))
		require.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
		require.Equal(t, "request body too large", strings.TrimSpace(rec.Body.String()))
	})

	t.Run("a body with a second document", func(t *testing.T) {
		loginStubs(t)
		_, do := loginAPIServer(t)
		id := startLogin(t, do, authLoginChatGPT)
		awaitPending(t, do, authLoginChatGPT, id)

		// One JSON document and nothing after it: the second document is
		// refused, and the refused paste never reaches the flow.
		body := `{"url":"http://localhost:1455/auth/callback?code=c&state=st-1"}{"url":"second"}`
		rec := do(http.MethodPost, "/api/auth/login/"+authLoginChatGPT+"/"+id+"/callback", body)
		require.Equal(t, http.StatusBadRequest, rec.Code)
		require.Equal(t, "trailing JSON content", strings.TrimSpace(rec.Body.String()))

		code, status := loginStatus(t, do, authLoginChatGPT, id)
		require.Equal(t, http.StatusOK, code)
		require.Equal(t, authLoginPending, status.Status, "a refused paste must not end the login")
	})
}
```

<!-- EDIT pkg/gateway/models_api_test.go -->
Find:
```go
	for _, option := range (&Server{}).sessionModelOptions(english, cfg, "main") {
		switch option.ID {
		case "via-step":
			require.Equal(t, "StepFun", option.ProviderName)
		case "via-neco":
			require.Equal(t, "necoapi", option.ProviderName)
		case "bare":
			require.Equal(t, "Custom", option.ProviderName)
		}
	}
}
```
Replace:
```go
	for _, option := range (&Server{}).sessionModelOptions(english, cfg, "main") {
		switch option.ID {
		case "via-step":
			require.Equal(t, "StepFun", option.ProviderName)
		case "via-neco":
			require.Equal(t, "necoapi", option.ProviderName)
		case "bare":
			require.Equal(t, "Custom", option.ProviderName)
		}
	}
}

// decodeLLMModelBody keeps the models page's own error shape and its sentence
// for a body the decoder could not read, while a body past its 1 MiB wire
// budget is too large and a second document is trailing content.
func TestDecodeLLMModelBodyClassifiesOversizeAndTrailing(t *testing.T) {
	decode := func(body string) *httptest.ResponseRecorder {
		t.Helper()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/models", strings.NewReader(body))
		var into map[string]any
		require.False(t, decodeLLMModelBody(rec, req, &into), "decodeLLMModelBody accepted %q", body)
		return rec
	}
	errorOf := func(rec *httptest.ResponseRecorder) string {
		t.Helper()
		var answer struct {
			Error string `json:"error"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &answer), "refusal is not the JSON error shape: %q", rec.Body.String())
		return answer.Error
	}

	// A body the decoder could not read keeps the sentence this page has
	// always answered with.
	rec := decode(`not json`)
	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	require.Equal(t, "请求格式不正确", errorOf(rec))

	// One JSON document and nothing after it.
	rec = decode(`{"id":"m1"}{"id":"m2"}`)
	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	require.Equal(t, "trailing JSON content", errorOf(rec))

	// A body past the 1 MiB wire budget is too large, not malformed.
	rec = decode(`{"id":"` + strings.Repeat("x", 1<<20+16) + `"}`)
	require.Equal(t, http.StatusRequestEntityTooLarge, rec.Code, rec.Body.String())
	require.Equal(t, "request body too large", errorOf(rec))
}
```

<!-- EDIT pkg/gateway/skill_versions_test.go -->
Find:
```go
	sid := scopeServerToRoot(t, s, home, filepath.Join(home, "workspaces", "review"))
	// The tree's path parameter is relative to the session's project root.
	rr := getWorkspaceTree(t, s, sid, "skills")
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	require.NotContains(t, rr.Body.String(), ".versions")
}
```
Replace:
```go
	sid := scopeServerToRoot(t, s, home, filepath.Join(home, "workspaces", "review"))
	// The tree's path parameter is relative to the session's project root.
	rr := getWorkspaceTree(t, s, sid, "skills")
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	require.NotContains(t, rr.Body.String(), ".versions")
}

// The version write routes read one JSON document within a 16 KiB wire budget:
// trailing content is refused instead of dropped by the decoder, and a body
// past the budget is too large rather than a parse failure.
func TestSkillVersionWritesRefuseTrailingAndOversizeBody(t *testing.T) {
	s, _ := newSkillVersionsServer(t, t.TempDir())

	// Publish: a second document does not become the note of a publish.
	rr := httptest.NewRecorder()
	s.handleSkillPublish(rr, versionRouteReq(http.MethodPost, "/api/skills/gateway-ops/publish",
		map[string]string{"name": "gateway-ops"}, `{"note":"v2"}{"note":"another"}`))
	require.Equal(t, http.StatusBadRequest, rr.Code, rr.Body.String())
	require.Equal(t, "trailing JSON content", strings.TrimSpace(rr.Body.String()))

	// Pull: the same rule on the other body that carries replace_draft.
	rr = httptest.NewRecorder()
	s.handleSkillPull(rr, versionRouteReq(http.MethodPost, "/api/skills/gateway-ops/pull",
		map[string]string{"name": "gateway-ops"}, `{"replace_draft":true} tail`))
	require.Equal(t, http.StatusBadRequest, rr.Code, rr.Body.String())
	require.Equal(t, "trailing JSON content", strings.TrimSpace(rr.Body.String()))

	// Restore: a body past the 16 KiB wire budget is too large.
	rr = httptest.NewRecorder()
	s.handleSkillVersionRestore(rr, versionRouteReq(http.MethodPost, "/api/skills/gateway-ops/versions/1/restore",
		map[string]string{"name": "gateway-ops", "v": "1"},
		`{"replace_draft":true,"pad":"`+strings.Repeat("x", 20<<10)+`"}`))
	require.Equal(t, http.StatusRequestEntityTooLarge, rr.Code, rr.Body.String())
	require.Equal(t, "request body too large", strings.TrimSpace(rr.Body.String()))
}
```

<!-- EDIT pkg/gateway/skills_download_test.go -->
Find:
```go
	rr := httptest.NewRecorder()
	s.handleSkillsDownloadBatch(rr, httptest.NewRequest(http.MethodPost, "/api/skills/download", &buf))
	require.Equal(t, http.StatusBadRequest, rr.Code)
}
```
Replace:
```go
	rr := httptest.NewRecorder()
	s.handleSkillsDownloadBatch(rr, httptest.NewRequest(http.MethodPost, "/api/skills/download", &buf))
	require.Equal(t, http.StatusBadRequest, rr.Code)
}

// The batch download body is one JSON document within a 64 KiB wire budget:
// trailing content is refused instead of downloaded, and a body past the
// budget is too large rather than a parse failure.
func TestSkillDownloadBatchRefusesTrailingAndOversizeBody(t *testing.T) {
	s, _, workspace := rulesServer(t)
	writeGatewaySkill(t, filepath.Join(workspace, "skills"), "one")

	// A second document does not silently become the list that is downloaded.
	rr := httptest.NewRecorder()
	s.handleSkillsDownloadBatch(rr, httptest.NewRequest(http.MethodPost, "/api/skills/download",
		strings.NewReader(`{"names":["one"]}{"names":["two"]}`)))
	require.Equal(t, http.StatusBadRequest, rr.Code, rr.Body.String())
	require.Equal(t, "trailing JSON content", strings.TrimSpace(rr.Body.String()))

	rr = httptest.NewRecorder()
	s.handleSkillsDownloadBatch(rr, httptest.NewRequest(http.MethodPost, "/api/skills/download",
		strings.NewReader(`{"names":["`+strings.Repeat("x", 64<<10)+`"]}`)))
	require.Equal(t, http.StatusRequestEntityTooLarge, rr.Code, rr.Body.String())
	require.Equal(t, "request body too large", strings.TrimSpace(rr.Body.String()))
}
```

**Verify**（此步必须红）：

```bash
cd "$TREE" && go_env go test -tags fts5 ./pkg/gateway -count=1 -v \
  -run '^TestWebSessionCreateRejectsOversizedBody$|^TestAuthLoginPastedCallbackNeedsAPendingChatGPTLogin$|^TestDecodeLLMModelBodyClassifiesOversizeAndTrailing$|^TestSkillVersionWritesRefuseTrailingAndOversizeBody$|^TestSkillDownloadBatchRefusesTrailingAndOversizeBody$' \
  > /tmp/plan643-red.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/plan643-red.log; grep -c '^--- FAIL:' /tmp/plan643-red.log; ! grep -q 'no tests to run' /tmp/plan643-red.log; grep -n 'want\|FAIL:\|Error:\|expected:' /tmp/plan643-red.log | head -40
```

预期：`exit=1`、`^--- PASS:` = **0**、`^--- FAIL:` = **5**（**不是** build failed、**不是** `no tests to run`）。红态失败断言原文见 `评审记录`（Step 1 实跑：`controlplane_test.go:408: status = 400, want 413`、`login_api_test.go:769: Not equal: expected: 413 / actual: 400`、`models_api_test.go: Not equal` 等，随后写进评审记录）。若出现编译失败 → 停下检查测试块（`STOP 5`）。

### Step 2: `pkg/gateway/btw_api.go`（站点 #1）并删掉不再使用的 `"encoding/json"` 与 `"io"` import

四个 EDIT 块：删除 641 的两个哨兵（它们与 `errJSONBodyTooLarge`/`errJSONTrailing` 文本逐字相同）、handler 改判 `errJSONBodyTooLarge`、`readSideQuestion` 改调 `decodeJSONBody(..., jsonBodyAllowEmpty())`、删两个未使用 import（**必须是本文件最后一块**，否则中间状态编译不过）。累计补丁块数 = 5 + 4 = **9**。

<!-- EDIT pkg/gateway/btw_api.go -->
Find:
```go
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
Replace:
```go
var (
	// errSideQuestionRequired refuses a missing or blank question.
	errSideQuestionRequired = errors.New("question must not be blank")
)
```

<!-- EDIT pkg/gateway/btw_api.go -->
Find:
```go
		switch {
		case errors.Is(err, errSideQuestionBodyTooLarge):
			status, code = http.StatusRequestEntityTooLarge, "body_too_large"
		case errors.Is(err, errSideQuestionRequired):
			code = "invalid_question"
		}
```
Replace:
```go
		switch {
		case errors.Is(err, errJSONBodyTooLarge):
			status, code = http.StatusRequestEntityTooLarge, "body_too_large"
		case errors.Is(err, errSideQuestionRequired):
			code = "invalid_question"
		}
```

<!-- EDIT pkg/gateway/btw_api.go -->
Find:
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
Replace:
```go
	// An empty body reads as no body at all, the way it always has: it is the
	// missing question it has always been answered as, not a malformed body.
	if err := decodeJSONBody(w, r, sideQuestionBodyLimit, &body, jsonBodyAllowEmpty()); err != nil {
		if errors.Is(err, errJSONBodyTooLarge) || errors.Is(err, errJSONTrailing) {
			return "", err
		}
		return "", fmt.Errorf("request body is not a JSON object: %v", err)
	}
	if body.Question == nil {
```

<!-- EDIT pkg/gateway/btw_api.go -->
Find:
```go
import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)
```
Replace:
```go
import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)
```

**Verify**：`gofmt -l pkg/gateway/btw_api.go` 无输出；`go_env go vet -tags fts5 ./pkg/gateway` exit 0；再跑 btw 的三条测试（`-run '^TestSideQuestionAskReadsOneJSONDocumentWithinItsBudget$|^TestSideQuestionsAPIWithoutAnEngine$|^TestBuildCoreServerServesSideQuestions$'`）→ `^--- PASS:` 恰为 **3**、`^--- FAIL:` 为 0、`! grep -q 'no tests to run'`；`grep -c "errSideQuestionBodyTooLarge\|errSideQuestionTrailingJSON" pkg/gateway/btw_api.go` → **0**。

### Step 3: `pkg/gateway/controlplane.go`（站点 #2）并删掉不再使用的 `"io"` import

两个 EDIT 块：`handleWebSessionCreate` 改调 `decodeJSONBody(w, r, 4096, &req, jsonBodyStrict())` + `writeJSONBodyError(w, err, "")`；再删 `"io"` import（**本文件最后一块**）。累计补丁块数 = 9 + 2 = **11**。

<!-- EDIT pkg/gateway/controlplane.go -->
Find:
```go
	var req webSessionRequest
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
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
	var req webSessionRequest
	// One JSON document and no unknown field, the rule this sign-in endpoint
	// has always held: the wire budget bounds the body, a body past it is too
	// large, and whatever follows the document is trailing content.
	if err := decodeJSONBody(w, r, 4096, &req, jsonBodyStrict()); err != nil {
		writeJSONBodyError(w, err, "")
		return
	}
```

<!-- EDIT pkg/gateway/controlplane.go -->
Find:
```go
import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
```
Replace:
```go
import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
```

**Verify**：`gofmt -l pkg/gateway/controlplane.go` 无输出；`go_env go vet -tags fts5 ./pkg/gateway` exit 0；`-run '^TestWebSession'` → `^--- PASS:` 恰为 **5**（`TestWebSessionCreateSetsCookieForValidToken`、`TestWebSessionCreateMarksCookieSecureBehindHTTPS`、`TestWebSessionCreateRejectsWrongToken`、`TestWebSessionCreateRejectsOversizedBody`、`TestWebSessionRoutesThroughFullChain`）、`^--- FAIL:` 为 0。

### Step 4: `pkg/gateway/login_api.go`（站点 #3）

一个 EDIT 块（该文件 `"encoding/json"` 还被 `json.NewEncoder` 三处使用，**无需改 import**）。累计补丁块数 = 11 + 1 = **12**。

<!-- EDIT pkg/gateway/login_api.go -->
Find:
```go
	var body struct {
		URL string `json:"url"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&body); err != nil || strings.TrimSpace(body.URL) == "" {
		http.Error(w, "bad_request", http.StatusBadRequest)
		return
	}
```
Replace:
```go
	var body struct {
		URL string `json:"url"`
	}
	if err := decodeJSONBody(w, r, 8<<10, &body); err != nil {
		writeJSONBodyError(w, err, "bad_request")
		return
	}
	if strings.TrimSpace(body.URL) == "" {
		http.Error(w, "bad_request", http.StatusBadRequest)
		return
	}
```

**Verify**：`gofmt -l pkg/gateway/login_api.go` 无输出；`go_env go vet -tags fts5 ./pkg/gateway` exit 0；`-run '^TestAuthLoginPastedCallback|^TestAuthLoginChatGPTAcceptsAPastedCallback$'` → `^--- PASS:` 恰为 **4**（`TestAuthLoginPastedCallbackRejectionIsReportedAndKeepsTheLoginPending`、`TestAuthLoginPastedCallbackNeedsAPendingChatGPTLogin`、`TestAuthLoginPastedCallbackNeverLeaksTheAddress`、`TestAuthLoginChatGPTAcceptsAPastedCallback`）、`^--- FAIL:` 为 0。

### Step 5: `pkg/gateway/models_api.go`（站点 #4，`decodeLLMModelBody` 签名不变）并删掉不再使用的 `"encoding/json"` import

两个 EDIT 块：`decodeLLMModelBody` 改调 `decodeJSONBody(w, r, jsonBodyLimitDefault, into)` + `jsonBodyStatus`/`writeJSONStatus`（7 个调用点一行不动）；再删 `"encoding/json"` import（`models_api.go` 里它**只**被 `decodeLLMModelBody` 那一行用到 → 不删就编译不过；**本文件最后一块**）。累计补丁块数 = 12 + 2 = **14**。

<!-- EDIT pkg/gateway/models_api.go -->
Find:
```go
// decodeLLMModelBody reads one JSON body, answering a malformed one itself.
func decodeLLMModelBody(w http.ResponseWriter, r *http.Request, into any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(into); err != nil {
		writeJSONStatus(w, http.StatusBadRequest, map[string]any{
			"error": llmText(r, "请求格式不正确", "the request body is not valid JSON"),
		})
		return false
	}
	return true
}
```
Replace:
```go
// decodeLLMModelBody reads one JSON body, answering a malformed one itself. A
// body past its 1 MiB wire budget is a 413, a second document is a 400
// trailing JSON content, and a body the decoder could not read keeps the
// sentence this page has always answered with. The refusal keeps the page's
// own error shape.
func decodeLLMModelBody(w http.ResponseWriter, r *http.Request, into any) bool {
	if err := decodeJSONBody(w, r, jsonBodyLimitDefault, into); err != nil {
		status, message, _ := jsonBodyStatus(err, llmText(r, "请求格式不正确", "the request body is not valid JSON"))
		writeJSONStatus(w, status, map[string]any{"error": message})
		return false
	}
	return true
}
```

<!-- EDIT pkg/gateway/models_api.go -->
Find:
```go
import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
```
Replace:
```go
import (
	"context"
	"errors"
	"log/slog"
	"net/http"
```

**Verify**：`gofmt -l pkg/gateway/models_api.go` 无输出；`go_env go vet -tags fts5 ./pkg/gateway` exit 0；`-run '^TestDecodeLLMModelBodyClassifiesOversizeAndTrailing$|^TestLLMModelsAPIRefusesTheSameIdentity$|^TestLLMModelsAPIUpdateKeepsOrClearsTheKey$|^TestLLMModelsAPICapsValidationVocabularyOnly$|^TestModelsAPIRoundTripsTheCatalogProvider$'` → `^--- PASS:` 恰为 **5**、`^--- FAIL:` 为 0。

### Step 6: `pkg/gateway/processes_api.go`（站点 #5）并删掉不再使用的 `"encoding/json"` 与 `"io"` import

四个 EDIT 块：删 641 的两个哨兵、handler 改判 `errJSONBodyTooLarge`、`readProcessStopReason` 改调 `decodeJSONBody(..., jsonBodyAllowEmpty())`、删两个未使用 import（**本文件最后一块**）。累计补丁块数 = 14 + 4 = **18**。

<!-- EDIT pkg/gateway/processes_api.go -->
Find:
```go
	// errProcessReasonTooLong refuses a reason past processStopReasonLimit.
	errProcessReasonTooLong = fmt.Errorf("reason is longer than %d bytes", processStopReasonLimit)
	// errProcessBodyTooLarge and errProcessTrailingJSON keep the wire contract
	// the settings and memory endpoints hold: a body past its budget is too
	// large, and nothing follows the one JSON document.
	errProcessBodyTooLarge = errors.New("request body too large")
	errProcessTrailingJSON = errors.New("trailing JSON content")
)
```
Replace:
```go
	// errProcessReasonTooLong refuses a reason past processStopReasonLimit.
	errProcessReasonTooLong = fmt.Errorf("reason is longer than %d bytes", processStopReasonLimit)
)
```

<!-- EDIT pkg/gateway/processes_api.go -->
Find:
```go
		if errors.Is(err, errProcessBodyTooLarge) {
			writeProcessError(w, http.StatusRequestEntityTooLarge, "body_too_large", err.Error(), nil)
			return
		}
```
Replace:
```go
		if errors.Is(err, errJSONBodyTooLarge) {
			writeProcessError(w, http.StatusRequestEntityTooLarge, "body_too_large", err.Error(), nil)
			return
		}
```

<!-- EDIT pkg/gateway/processes_api.go -->
Find:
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
Replace:
```go
	// An empty body reads as no body at all, the way it always has: the caller
	// turns it into the panel's default sentence.
	if err := decodeJSONBody(w, r, processStopBodyLimit, &body, jsonBodyAllowEmpty()); err != nil {
		if errors.Is(err, errJSONBodyTooLarge) || errors.Is(err, errJSONTrailing) {
			return "", err
		}
		return "", fmt.Errorf("request body is not a JSON object: %v", err)
	}
	if body.Reason == nil {
```

<!-- EDIT pkg/gateway/processes_api.go -->
Find:
```go
import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
```
Replace:
```go
import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
```

**Verify**：`gofmt -l pkg/gateway/processes_api.go` 无输出；`go_env go vet -tags fts5 ./pkg/gateway` exit 0；`-run '^TestProcessesAPI'` → `^--- PASS:` 恰为 **6**（`TestProcessesAPIListCoversMainAndPooledRunners`、`TestProcessesAPIStopRecordsReasonAndLogStaysReadable`、`TestProcessesAPIErrorsAreTypedAndConsistent`、`TestProcessesAPIStopConflictCarriesTheRunningProcess`、`TestProcessesAPIRequiresControlPlaneAuth`、`TestProcessesAPIStopReadsOneJSONDocumentWithinItsBudget`）、`^--- FAIL:` 为 0；`grep -c "errProcessBodyTooLarge\|errProcessTrailingJSON" pkg/gateway/processes_api.go` → **0**。

### Step 7: `pkg/gateway/skill_versions.go`（站点 #6/#7/#8，三处都保留 `if r.Body != nil` 守卫）

三个 EDIT 块，预算都是 `16<<10`，各不相同的上下文（`Note` / `RestoreVersionAsDraft` / `PullUpdate`）保证 `Find` 唯一。**不改 import**（`"encoding/json"` 还被 `json.NewEncoder` 使用）。累计补丁块数 = 18 + 3 = **21**。

<!-- EDIT pkg/gateway/skill_versions.go -->
Find:
```go
	var body struct {
		Note string `json:"note"`
	}
	if r.Body != nil {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
```
Replace:
```go
	var body struct {
		Note string `json:"note"`
	}
	if r.Body != nil {
		if err := decodeJSONBody(w, r, 16<<10, &body); err != nil {
			writeJSONBodyError(w, err, "")
			return
		}
	}
```

<!-- EDIT pkg/gateway/skill_versions.go -->
Find:
```go
	var body struct {
		ReplaceDraft bool `json:"replace_draft"`
	}
	if r.Body != nil {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	svc, err := s.skillLifecycleService(launch)
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	if err := svc.RestoreVersionAsDraft(name, version, body.ReplaceDraft); err != nil {
```
Replace:
```go
	var body struct {
		ReplaceDraft bool `json:"replace_draft"`
	}
	if r.Body != nil {
		if err := decodeJSONBody(w, r, 16<<10, &body); err != nil {
			writeJSONBodyError(w, err, "")
			return
		}
	}
	svc, err := s.skillLifecycleService(launch)
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	if err := svc.RestoreVersionAsDraft(name, version, body.ReplaceDraft); err != nil {
```

<!-- EDIT pkg/gateway/skill_versions.go -->
Find:
```go
	var body struct {
		ReplaceDraft bool `json:"replace_draft"`
	}
	if r.Body != nil {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	svc, err := s.skillLifecycleService(launch)
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	if err := svc.PullUpdate(r.Context(), name, body.ReplaceDraft); err != nil {
```
Replace:
```go
	var body struct {
		ReplaceDraft bool `json:"replace_draft"`
	}
	if r.Body != nil {
		if err := decodeJSONBody(w, r, 16<<10, &body); err != nil {
			writeJSONBodyError(w, err, "")
			return
		}
	}
	svc, err := s.skillLifecycleService(launch)
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	if err := svc.PullUpdate(r.Context(), name, body.ReplaceDraft); err != nil {
```

**Verify**：`gofmt -l pkg/gateway/skill_versions.go` 无输出；`go_env go vet -tags fts5 ./pkg/gateway` exit 0；`-run '^TestSkillVersionWritesRefuseTrailingAndOversizeBody$|^TestSkillVersionRoutesServeStatePublishDiffDownload$|^TestSkillDiffServesOneFileWithItsLines$|^TestSkillListCarriesVersionStateAndDraftRows$|^TestSkillToggleRefusesDraftOnlySkill$|^TestWorkspaceTreeHidesVersionStore$'` → `^--- PASS:` 恰为 **6**、`^--- FAIL:` 为 0、`! grep -q 'no tests to run'`。

### Step 8: `pkg/gateway/skills_download.go`（站点 #9/#10，都不改 import）

两个 EDIT 块。累计补丁块数 = 21 + 2 = **23**（`K_total = 23`）。

<!-- EDIT pkg/gateway/skills_download.go -->
Find:
```go
	var body struct {
		Names []string `json:"names"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
```
Replace:
```go
	var body struct {
		Names []string `json:"names"`
	}
	if err := decodeJSONBody(w, r, 64<<10, &body); err != nil {
		writeJSONBodyError(w, err, "")
		return
	}
```

<!-- EDIT pkg/gateway/skills_download.go -->
Find:
```go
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
	if len(body.Content) > workshopFileMaxBytes {
```
Replace:
```go
	limit := int64(6*workshopFileMaxBytes + (1 << 16))
	if err := decodeJSONBody(w, r, limit, &body); err != nil {
		writeJSONBodyError(w, err, "")
		return
	}
	if len(body.Content) > workshopFileMaxBytes {
```

**Verify**：`gofmt -l pkg/gateway/skills_download.go` 无输出；`go_env go vet -tags fts5 ./pkg/gateway` exit 0；`-run '^TestSkillDownloadBatch'` → `^--- PASS:` 恰为 **4**；`-run '^TestWorkshopSkillFileWrite'` → `^--- PASS:` 恰为 **2**。

### Step 9: 整包 + 架构门禁 + 站点归零

```bash
cd "$TREE" && gofmt -l pkg/gateway/ \
  && go_env go vet -tags fts5 ./pkg/gateway \
  && go_env go test -tags fts5 ./pkg/gateway -count=1 \
  && go_env go test -tags fts5 ./pkg/architecture -count=1
grep -rn "json.NewDecoder(" pkg/gateway/*.go | grep -v _test | wc -l
grep -rn "json.NewDecoder(http.MaxBytesReader\|json.NewDecoder(r.Body\|json.NewDecoder(io.LimitReader(r.Body" pkg/gateway/*.go | grep -v _test | grep -v '^pkg/gateway/json_body.go:' | wc -l
grep -rn "decodeJSONBody(" pkg/gateway/*.go | grep -v _test | wc -l
grep -rn "writeJSONBodyError(" pkg/gateway/*.go | grep -v _test | wc -l
```

预期：`./pkg/gateway` **ok**（实跑约 16s）；`./pkg/architecture` **ok**（实跑约 3s）；四个计数依次为 **3** / **0** / **75** / **64**（`json.NewDecoder(` 剩 3 = helper 自身 1 + 两处非请求体；手写请求体 decoder 归零；`decodeJSONBody(` 75 = 定义 1 + 调用 74；`writeJSONBodyError(` 64 = 定义 1 + 调用 63）。再跑一遍 Commands 里的代码块 A（2 PASS）、B（5 PASS）、C（20 PASS，以实跑值为准）确认形状不变与同族回归。

## Test plan

新增/更新的测试都在 In scope 的测试文件里；参照的现有模式：`controlplane_test.go` 的 `webSessionTestServer` + `httptest`（本包既有风格）、`login_api_test.go` 的 `loginStubs(t)` / `loginAPIServer(t)` / `startLogin` / `awaitPending` / `loginStatus`（`TestAuthLoginPastedCallbackNeedsAPendingChatGPTLogin` 现成夹具）、`models_api_test.go` 的 `require` 断言风格与 `httptest.NewRecorder`、`skill_versions_test.go` 的 `newSkillVersionsServer(t, home)` + `versionRouteReq`、`skills_download_test.go` 的 `rulesServer(t)` + `writeGatewaySkill(t, dir, name)`。

| 测试 | 文件 | 覆盖 |
|---|---|---|
| `TestWebSessionCreateRejectsOversizedBody`（既有，**断言更新 400 → 413**） | `controlplane_test.go` | 站点 #2：8192 字节的 body 超 4096 预算 → 413 + `request body too large`（旧行为 400 `http: request body too large`，tightening） |
| `TestAuthLoginPastedCallbackNeedsAPendingChatGPTLogin/a_body_past_the_limit`（既有子测试，**断言更新 400 → 413**） | `login_api_test.go` | 站点 #3：9 KiB 的 body 超 `8<<10` 预算 → 413 + `request body too large`（旧行为 400 `bad_request`） |
| `TestAuthLoginPastedCallbackNeedsAPendingChatGPTLogin/a_body_with_a_second_document`（**新子测试**） | `login_api_test.go` | 站点 #3 缺陷回归：`{"url":"…"}{"url":"second"}` → 400 `trailing JSON content`，且登录仍处 `pending`（旧行为：静默接受第一份并 202 完成登录） |
| `TestDecodeLLMModelBodyClassifiesOversizeAndTrailing`（**新**） | `models_api_test.go` | 站点 #4：截断 body 保留 400 + `请求格式不正确`（原句不变）；尾随文档 → 400 `{"error":"trailing JSON content"}`；超 1 MiB → 413 `{"error":"request body too large"}`（旧行为：两者都 400 `请求格式不正确`） |
| `TestSkillVersionWritesRefuseTrailingAndOversizeBody`（**新**） | `skill_versions_test.go` | 站点 #6/#8/#7：publish 尾随 → 400 `trailing JSON content`（旧行为：**直接发布 v2 回 200**）；pull 尾随 → 同句；restore 超 `16<<10` → 413 `request body too large`（旧行为 400 `http: request body too large`） |
| `TestSkillDownloadBatchRefusesTrailingAndOversizeBody`（**新**） | `skills_download_test.go` | 站点 #9：尾随 `{"names":["two"]}` → 400 `trailing JSON content`（旧行为：**回 200 的 zip**）；超 `64<<10` → 413 `request body too large`（旧行为 400 `http: request body too large`） |
| `TestSideQuestionAskReadsOneJSONDocumentWithinItsBudget`（641，**一行不改**） | `btw_api_test.go` | 站点 #1 形状不变：转义问题过 64 KiB 旧限仍 200、尾随 400 `invalid_body` + `trailing JSON content`、超预算 413 `body_too_large` + `request body too large`、空 body 仍 400 `invalid_question` |
| `TestProcessesAPIStopReadsOneJSONDocumentWithinItsBudget`（641，**一行不改**） | `processes_api_test.go` | 站点 #5 形状不变：尾随 400 `invalid_body` + `trailing JSON content`、超预算 413 `body_too_large` + `request body too large`、转义原因在预算内仍 200 |
| `TestWorkshopSkillFileWriteAcceptsEscapedNonASCIIContent` / `TestWorkshopSkillFileWriteRefusesTrailingJSON`（638，**一行不改**） | `skills_download_test.go` | 站点 #10 形状不变：413 `request body too large`、400 `trailing JSON content`、`content exceeds the 1 MiB write limit` 三条逐字保留 |

**代表站点与覆盖分配**：10 个站点里 9 个有专属测试（#1/#5 由 641 既有测试钉住，其余 7 个由上表 5 个新增/更新测试覆盖），第 10 个（`handleSkillFileWriteWith`）由 638 的两条既有测试钉住；所有站点的共同代码路径（读一个文档、尾随拒绝、超预算分类）由 642 的 `json_body_test.go` 的 9 条 helper 单测钉住（本计划不改它，但整包会跑它）。

**回归包**：`./pkg/gateway`（整包 ok，含 642 的 `TestDecodeJSONBody*` 与 610/620/638/641 的家族测试）、`./pkg/architecture`（整包 ok，含 `TestFileNamesHaveAtMostTwoUnderscores` / `TestTestFilesCorrespondToProductionFiles` / `TestFanOutOnlyShrinks`；本计划不新增文件、不新增依赖 → fan-out 只可能持平）。

## Done criteria

- [ ] `git status --porcelain -- pkg/gateway/btw_api.go pkg/gateway/btw_api_test.go pkg/gateway/controlplane.go pkg/gateway/controlplane_test.go pkg/gateway/login_api.go pkg/gateway/login_api_test.go pkg/gateway/models_api.go pkg/gateway/models_api_test.go pkg/gateway/processes_api.go pkg/gateway/processes_api_test.go pkg/gateway/skill_versions.go pkg/gateway/skill_versions_test.go pkg/gateway/skills_download.go pkg/gateway/skills_download_test.go` 列出的路径里，**7 个生产文件 + 5 个测试文件**被改动（`btw_api.go`、`controlplane.go`、`login_api.go`、`models_api.go`、`processes_api.go`、`skill_versions.go`、`skills_download.go` 共 7 个生产，加上 `controlplane_test.go`、`login_api_test.go`、`models_api_test.go`、`skill_versions_test.go`、`skills_download_test.go` 共 5 个测试 = **12** 个 `M`；`btw_api_test.go` 与 `processes_api_test.go` 必须**不出现**在这条输出里），且**没有 In scope 之外**的 `pkg/gateway` 文件出现在 `git status --porcelain -- pkg/gateway/` 里（多一行 → 越界）。
- [ ] 手写请求体 decoder 归零：`grep -rn "json.NewDecoder(http.MaxBytesReader\|json.NewDecoder(r.Body\|json.NewDecoder(io.LimitReader(r.Body" pkg/gateway/*.go | grep -v _test | grep -v '^pkg/gateway/json_body.go:' | wc -l` → 恰为 `0`。
- [ ] `json.NewDecoder(` 总量对齐：`grep -rn "json.NewDecoder(" pkg/gateway/*.go | grep -v _test | wc -l` → 恰为 `3`；`grep -rn "json.NewDecoder(" pkg/gateway/*.go | grep -v _test | grep -c '^pkg/gateway/json_body.go:'` → 恰为 `1`。
- [ ] 共享实现被全部站点使用：`grep -rn "decodeJSONBody(" pkg/gateway/*.go | grep -v _test | wc -l` → 恰为 `75`（定义 1 + 调用 74）；`grep -rn "writeJSONBodyError(" pkg/gateway/*.go | grep -v _test | wc -l` → 恰为 `64`（定义 1 + 调用 63）。
- [ ] 641 的四个重复哨兵已消失：`grep -rn "errSideQuestionBodyTooLarge\|errSideQuestionTrailingJSON\|errProcessBodyTooLarge\|errProcessTrailingJSON" pkg/gateway/*.go | wc -l` → 恰为 `0`。
- [ ] `json_body.go` 未被改动：`git status --porcelain -- pkg/gateway/json_body.go pkg/gateway/json_body_test.go` → 空输出。
- [ ] `decodeLLMModelBody` 签名与调用点未变：`grep -c "func decodeLLMModelBody(w http.ResponseWriter, r \*http.Request, into any) bool" pkg/gateway/models_api.go` → `1`；`grep -rn "decodeLLMModelBody(" pkg/gateway/*.go | grep -v _test | wc -l` → `8`（定义 1 + 调用 7）。
- [ ] 预算字面量未被改：`grep -c "decodeJSONBody(w, r, 4096, &req, jsonBodyStrict())" pkg/gateway/controlplane.go` → `1`；`grep -c "decodeJSONBody(w, r, 8<<10, &body)" pkg/gateway/login_api.go` → `1`；`grep -c "decodeJSONBody(w, r, 16<<10, &body)" pkg/gateway/skill_versions.go` → `3`；`grep -c "decodeJSONBody(w, r, 64<<10, &body)" pkg/gateway/skills_download.go` → `1`；`grep -c "decodeJSONBody(w, r, limit, &body)" pkg/gateway/skills_download.go` → `1`；`grep -c "decodeJSONBody(w, r, sideQuestionBodyLimit, &body, jsonBodyAllowEmpty())" pkg/gateway/btw_api.go` → `1`；`grep -c "decodeJSONBody(w, r, processStopBodyLimit, &body, jsonBodyAllowEmpty())" pkg/gateway/processes_api.go` → `1`；`grep -c "decodeJSONBody(w, r, jsonBodyLimitDefault, into)" pkg/gateway/models_api.go` → `1`。
- [ ] `gofmt -l pkg/gateway/` 无输出；`go vet -tags fts5 ./pkg/gateway` exit 0。
- [ ] 焦点测试 A（代码块 A）exit 0，`grep -c '^--- PASS:'` 恰为 `2`，`grep -c '^--- FAIL:'` 为 `0`，`! grep -q 'no tests to run'`。
- [ ] 焦点测试 B（代码块 B）exit 0，`grep -c '^--- PASS:'` 恰为 `5`，`grep -c '^--- FAIL:'` 为 `0`，`! grep -q 'no tests to run'`。
- [ ] 同族回归 C（代码块 C）exit 0，`grep -c '^--- PASS:'` 恰为 `20`，`grep -c '^--- FAIL:'` 为 `0`。
- [ ] 整包：`go test -tags fts5 ./pkg/gateway -count=1` → `ok`。
- [ ] 架构门禁：`go test -tags fts5 ./pkg/architecture -count=1` → `ok`。
- [ ] 未触碰任何 Out of scope 路径：`git status --porcelain -- plans/README.md frontend editors pkg/memory pkg/state pkg/config pkg/architecture pkg/gateway/json_body.go pkg/gateway/json_body_test.go pkg/gateway/api_routes.go pkg/gateway/subscriptions_api.go pkg/gateway/variables_api.go` 空输出。
- [ ] 提交信息符合 Conventional Commits + `git commit -s` + footer `Executed-by: qkey/deepseek-flash@max`，且未 push：`git log --format=%B -1 | grep -c 'Executed-by: qkey/deepseek-flash@max'` → 恰为 `1`。

## STOP conditions

1. Step 0 实跑计数/摘录与 `Current state` 不符（`json.NewDecoder(` 不是 13 / 三形态合计不是 11；10 处站点摘录、`json_body.go` 的 `decodeJSONBody` / `jsonBodyStatus` / `writeJSONBodyError` 摘录、或 4 条既有测试摘录任一段内容不同）。
2. 前置计划契约符号缺失：`pkg/gateway/json_body.go` 里找不到 `decodeJSONBody` / `jsonBodyStrict` / `jsonBodyAllowEmpty` / `errJSONBodyTooLarge` / `errJSONTrailing` / `jsonBodyStatus` / `writeJSONBodyError` / `jsonBodyLimitDefault` 中的任何一个（642 未合入或签名不同）。
3. 需要修改 Out of scope 文件才能完成（例如为了统一 `api_extra_settings.go:1493` / `wsevents.go:364` 两处非请求体读取、为了改 `json_body.go` 的签名、或为了动 `decodeLLMModelBody` 的调用点 `subscriptions_api.go` / `variables_api.go`）。
4. 发现**除** `controlplane_test.go` 的 `TestWebSessionCreateRejectsOversizedBody` 与 `login_api_test.go` 的 `"a body past the limit"` 两条已定稿更新（Owner decisions 7）之外的**既有**测试断言与本计划的统一契约冲突（尾随 400 / 超预算 413 / 空 body 语义），或必须放宽既有断言才能通过。
5. 同一处 Verify 修一次后第二次仍失败 —— 停下并把两次完整输出一起上报。
6. 回归失败点落在非本计划改动的文件上（例如主检出里其它 agent 正在改的 `pkg/tui/*`）—— 原样上报，不修、不回退、不绕过。
7. `pkg/architecture` 的 `TestFanOutOnlyShrinks` / `TestTestFilesCorrespondToProductionFiles` / `TestFileNamesHaveAtMostTwoUnderscores` 变红，而修正需要改门禁或改包结构（超出本计划契约）。

## Maintenance notes

- **行为变更清单（给发版说明）**：① `/api/auth/login/:provider/:id/callback`、`/api/models`（`decodeLLMModelBody` 的 7 个调用点，含 subscriptions / variables 两个页面）、`/api/skills/:name/publish`、`/api/skills/:name/versions/:v/restore`、`/api/skills/:name/pull`、`/api/skills/download` 这 6 条路线的请求体现在要求「一个 JSON 文档」：第二份文档或尾随字节 → `400 trailing JSON content`（此前 5 处静默接受并按第一份执行）；② 同一批路线（加 `POST /api/auth/session`）的请求体超线缆预算 → `413 request body too large`（此前 7 处答 400 `http: request body too large` / `请求格式不正确` / `bad_request`）；③ 预算数值一个没变，所以今天在预算内的请求**全部仍然成功**（唯一被改写的既有测试断言是 `TestWebSessionCreateRejectsOversizedBody` 与 login 的 `"a body past the limit"` 子测试，两条都是 tightening）。
- **非功能**：不新增依赖、不新增文件、不做额外拷贝（仍是流式 `Decoder`）；每处多一次尾随 `Decode` 的代价是「读完首文档后的一次 `Read`」，对已结束的 body 立即得到 `io.EOF`（642 已实测）；`http.MaxBytesReader` 的 `w` 在这些站点都非 nil，超预算时照旧提示服务器关连接。无 goroutine、无定时器、无锁、无文件句柄变化；无新增 SQL/状态库结构/快照；无新增包级符号（反而删掉 4 个哨兵 → `pkg/gateway` 的生产符号只减不增）。
- **跨平台**：只涉及 `strings.TrimSpace` 与 HTTP 层，Windows/macOS/Linux 行为一致；没有新增路径比较。
- **reviewer 必查点**：① 10 处的「今天文案」是否逐字保留（`body_too_large`/`invalid_body`/`invalid_question`/`invalid_reason`/`bad_request`/`请求格式不正确`/`content exceeds the 1 MiB write limit`）；② 预算字面量是否一个字没改（`4096` / `8<<10` / `16<<10`×3 / `64<<10` / `sideQuestionBodyLimit` / `processStopBodyLimit` / `limit` / `jsonBodyLimitDefault`）；③ `jsonBodyStrict()` 在本计划里只在 `controlplane.go` 新增 1 处（642 已有的 3 处不动），`jsonBodyAllowEmpty()` 只在本计划的 `btw_api.go` 与 `processes_api.go` 各新增 1 处（642 已有的 2 处不动）；④ `skill_versions.go` 三处的 `if r.Body != nil` 守卫是否保留（3 处）；⑤ `json_body.go` 与 7 个 `decodeLLMModelBody` 调用点是否一行未动；⑥ 被改写的既有断言是否只有那两条（Owner decisions 7）；⑦ 三个 import 是否按步删除且只删确实未使用的（`btw_api.go` 删 `encoding/json`+`io`、`controlplane.go` 删 `io`、`processes_api.go` 删 `encoding/json`+`io`、`models_api.go` 删 `encoding/json`），而 `skill_versions.go` / `skills_download.go` / `login_api.go` 的 import 不动。
- **刻意延后**：无。642 白名单里的 10 处本计划全部清零；收口后 `json.NewDecoder(` 只剩 `json_body.go`（helper 自身）与 `api_extra_settings.go:1493` / `wsevents.go:364` 两处**非请求体**读取（`strings.NewReader(string(raw))`、`bytes.NewReader(raw)`，读的是内存里已有的字符串/字节，不是 `r.Body`），它们不在本计划的清理面内，也不该被清理。
- **回滚**：单 commit 可整段 revert（14 个文件全部是就地替换，没有新文件、没有迁移、没有 schema、没有配置项），回滚无残留状态。

## 评审记录

### 起草 dry-run 自验（作者实跑）

- **基线树**：`/private/tmp/memory-plans-gen/base/post-642`（= post-641 + 642 最终 85 块回放）。作者专属验证树：`python3 /tmp/memory-plans-gen/mktree.py /tmp/p643 --from-tree /private/tmp/memory-plans-gen/base/post-642 --go` → `/private/tmp/p643`（**已删，见末条**）。
- **回放命令**：`python3 /tmp/memory-plans-gen/replay.py --plan <本计划> --tree /private/tmp/p643`（定稿 **23 块**全部 applied、0 个新文件、每块 `Find` 恰 1 次命中；触及 **12** 个文件 ⊆ In scope 的 14 个）。
- **机械检查**：`python3 /tmp/memory-plans-gen/check_plan.py --num 643 --base …/base/post-642 --skip-run` → `ok: true`、`errors: []`、`block_count: 23`、唯一 warning = `scope files never touched by any block: ['pkg/gateway/btw_api_test.go', 'pkg/gateway/processes_api_test.go']`（**预期**：这两个测试文件的 641 断言已钉住 #1/#5 的形状不变，本计划一行不改、只要求它们继续绿；见 Scope 与 Test plan 的说明）。
- **红态验证**：`--upto-block 5`（Step 1 之后）跑 Step 1 的 Verify → `exit=1`、`^--- PASS:` = **0**、`^--- FAIL:` = **5**、`grep -q 'no tests to run'` 未命中（**不是** build failed、**不是** `no tests to run`）。失败断言原文：
  - `controlplane_test.go:409: status = 400, want 413`
  - `login_api_test.go:769: Not equal: expected: 413 / actual  : 400`（子测试 `a_body_past_the_limit`）
  - `login_api_test.go:783: Not equal: expected: 400 / actual  : 202`（子测试 `a_body_with_a_second_document`——尾随文档被静默接受，回调直接 202）
  - `models_api_test.go:1762: Should be false / decodeLLMModelBody accepted "{\"id\":\"m1\"}{\"id\":\"m2\"}"`
  - `skill_versions_test.go:279: Not equal: expected: "trailing JSON content" / actual  : "skill \"gateway-ops\" not found"`（测试夹具里没有建 skill，第二份文档被丢掉后 handler 直接进业务分支）
  - `skills_download_test.go:122: Not equal: expected: 400 / actual  : 200`（批量下载照旧回了 200 的 zip）
- **绿态验证**（全量 23 块回放后）：`gofmt -l pkg/gateway/` 无输出；`go vet -tags fts5 ./pkg/gateway` exit 0 无输出；代码块 A → `^--- PASS:` **2** / FAIL 0；代码块 B → `^--- PASS:` **5** / FAIL 0 / `no tests to run` 0；代码块 C → `^--- PASS:` **20** / FAIL 0；`go test -tags fts5 ./pkg/gateway -count=1` → `ok …pkg/gateway 16.926s`；`go test -tags fts5 ./pkg/architecture -count=1` → `ok …pkg/architecture 2.850s`。各 Step 的 Verify 逐个实跑通过（btw **3** PASS / `^TestWebSession` **5** PASS / login **4** PASS / models **5** PASS / `^TestProcessesAPI` **6** PASS / skill_versions **6** PASS / `^TestSkillDownloadBatch` **4** PASS / `^TestWorkshopSkillFileWrite` **2** PASS，全部 FAIL 0）。收口计数实跑：`json.NewDecoder(` = **3**、手写请求体 decoder = **0**、`json_body.go` 自身 = **1**、`decodeJSONBody(` = **75**、`writeJSONBodyError(` = **64**、四个 641 哨兵 = **0**、`decodeLLMModelBody(` = **8**（定义 1 + 调用 7）、`skill_versions.go` 的 `if r.Body != nil {` = **3**、8 条预算字面量 grep 各为 1/1/3/1/1/1/1/1。`diff -rq` 比对基线与回放树：`pkg/gateway` 下只有这 12 个 `.go` 文件 + 由 mktree 从主检出复制的 `dist/` 不同（`dist/` 不是本计划改动）。
- **反证（mutation，在 `/private/tmp/p643/pkg/gateway` 上改后 `cp` 回原位；判据为代码块 B 的 5 条或对应单条）**：
  1. `controlplane.go` 把站点 #2 改回手写单次 `Decode`（`json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))` + `DisallowUnknownFields`，无尾随检查）→ 代码块 B `PASS=4 FAIL=1`，红的是 `TestWebSessionCreateRejectsOversizedBody`（`controlplane_test.go:409: status = 400, want 413`）。
  2. `btw_api.go` 去掉 `jsonBodyAllowEmpty()` → `TestBuildCoreServerServesSideQuestions` 红：`btw_api_test.go:242: POST "" = 400 "{\"error\":\"invalid_body\",\"message\":\"request body is not a JSON object: EOF\"}\n", want 400 invalid_question` —— 证明 #1 的 `jsonBodyAllowEmpty()` 是承重的（空 body 语义由 641 的既有测试钉住）。
  3. `login_api.go` 把 fallback 从 `"bad_request"` 改成 `""` → `TestAuthLoginPastedCallbackNeedsAPendingChatGPTLogin` 红：`login_api_test.go:756: expected: "bad_request" / actual  : "invalid character 'o' in literal null (expecting 'u')"` —— 证明「普通解析错误仍答 `bad_request`」被钉住。
  4. `skill_versions.go` 把 restore 站点改回手写单次 `Decode` → `TestSkillVersionWritesRefuseTrailingAndOversizeBody` 红：`skill_versions_test.go:293: expected: 413 / actual  : 400`。
  5. `skills_download.go` 把批量下载站点改回手写单次 `Decode` → `TestSkillDownloadBatchRefusesTrailingAndOversizeBody` 红：`skills_download_test.go:122: expected: 400 / actual  : 200`（尾随文档又被静默接受）。
  6. `models_api.go` 把分类去掉（改回「任何错误都 400 + 双语原句」）→ `TestDecodeLLMModelBodyClassifiesOversizeAndTrailing` 红：`models_api_test.go:1764: expected: "trailing JSON content" / actual  : "请求格式不正确"`。
  六组都确认「预期的那条测试变红」，每次随后 `cp` 回原位并复跑绿态（gofmt 仍无输出、代码块 B 仍 5 PASS）。
- **测试片段三问自检**：① helper 签名实读（`decodeLLMModelBody(w, r, into any) bool` 是包级函数，可直接单测；`webSessionTestServer(token) (*Server, http.HandlerFunc)`、`loginStubs(t)` / `loginAPIServer(t)` / `startLogin` / `awaitPending` / `loginStatus`、`newSkillVersionsServer(t, home) (*Server, string)` / `versionRouteReq(method, target, params, body)`、`rulesServer(t) (*Server, string, string)` / `writeGatewaySkill(t, dir, name)` 都是既有 helper，作者已 grep 函数定义逐字读签名）；② fake/触发前置真实（`newSkillVersionsServer` 在 `t.TempDir()` 里建 `forebrain.yaml` + 真实状态库 + `skills` 根；publish/restore/pull 走真 handler，`versionRouteReq` 把路由参数放进 context，与 `TestSkillVersionRoutesServeStatePublishDiffDownload` 同一条路；`rulesServer`/`writeGatewaySkill` 与既有 `TestSkillDownloadBatch*` 同一条路；models 的 `decodeLLMModelBody` 单测不经任何 handler 前置）；③ 默认值不顶掉被测对象（5 条新/改测试都不设 `Content-Type`/`Accept-Language`，所以 #4 的 fallback 语言是中文默认值，已由实跑核实；`skill_versions` 三条断言分别落在业务调用前后，`if r.Body != nil` 守卫照常走到）。**没有新增 import**：`controlplane_test.go`（`strings` 已在）、`login_api_test.go`（`json`/`strings`/`net/http`/`require` 已在）、`models_api_test.go`（`httptest`/`strings`/`net/http`/`json`/`require` 已在）、`skill_versions_test.go`（`httptest`/`strings`/`net/http`/`require` 已在）、`skills_download_test.go`（`filepath`/`strings`/`httptest`/`http`/`require` 已在）——回放后 `gofmt`/`vet` 无输出即证明。
- **未跑项及原因**：`./...` 全仓全量（单条命令时长预算与本机 12 GiB 磁盘余量；本计划只改 `pkg/gateway`，已跑该包 + `pkg/architecture` 两个门禁）；前端/VS Code 测试与 typecheck（本计划不改前端与 VS Code，两条新状态码都在网关侧）；Windows 真机（无环境）；真实模型会话（不涉及）；主检出里 `pkg/tui/*` 的并行改动（不属于本计划，未触碰、未验证）。
- **临时树清理**：验证树 `/private/tmp/p643`、`/tmp/p643-bak`、`/tmp/p643chk`、`/tmp/p643chk.json`、`/tmp/p643-*.log` 在计划定稿后删除；未触碰 `/tmp/memory-plans-gen/{base,replay.py,mktree.py,plans.json}`。

### 第 1 轮独立冷读评审（VERDICT: APPROVE）

- **独立评审员（未参与起草）**：`VERDICT: APPROVE`，无 BLOCKER/MAJOR。独立在 `/tmp/p643*` 建树复跑：10 站点契约与基线逐条对上（`#2` controlplane 原本就 `DisallowUnknownFields()`，传 `jsonBodyStrict()` 非新增严格性；`#1/#5` `jsonBodyAllowEmpty()` 与既有空 body 分支等价，且既有 641 测试承重（反证：去掉 processes AllowEmpty → 2 FAIL）；`#3` `decodeLLMModelBody` 签名/7 调用点不变；三处 `if r.Body != nil` 保留；4 处 import 删净可编译）；行为风险面：前端登录回调/批量下载/publish/restore/pull 全用 `JSON.stringify` 单文档且只看 `!res.ok`，收紧无客户端回归，`_ =` 忽略站点 0；23 块/目标 12 文件 ⊆ 14（btw_api_test/processes_api_test 零块属预期）；红态 `--upto-block 5` exit=1 / PASS 0 / FAIL 5 / 0 no-tests（行号 409/769/783/1762/279/122 与计划逐字一致）；绿态 gofmt/vet 空、A=2 PASS、B=5 PASS、C=20 PASS、各 Step Verify PASS 数 3/5/4/5/6/6/4/2 全 FAIL 0、`./pkg/gateway` ok、`./pkg/architecture` ok 2.7s；收口计数 `json.NewDecoder(`=3、手写请求体三形态=0（排除 helper 自身 1）、`decodeJSONBody(`=75、`writeJSONBodyError(`=64、641 四哨兵=0、`decodeLLMModelBody(`=8、`if r.Body != nil`=3、8 条预算字面量各 1；mutation 抽跑（skills_download 批量改回单次 Decode → `TestSkillDownloadBatchRefusesTrailingAndOversizeBody` FAIL 400/200）+ 计划外反证（processes 去 AllowEmpty → 2 FAIL）；前端/editors grep 无 413/400 硬编码。观察项（不入 finding）：绿树首次整包一次 FAIL 后同树 8 次+冷 home 3 次+复跑 6 次共 17/17 ok，归因环境瞬态；执行期若整包失败按 STOP 5 原样上报留存失败测试名。
- **CR643-01（MINOR，Done criteria 第 1 条计数）**：前半句「**5 个生产文件 + 3 个测试文件**被改动」与同句括号及实跑 12 = 7 生产 + 5 测试矛盾 → 已改为「**7 个生产文件 + 5 个测试文件**被改动（= 12 个 `M`）」（与括号里 `btw_api_test.go`/`processes_api_test.go` 不得出现一致）。
- **评审轮次**：full round = 1（首次冷读直接 APPROVE），无需闭环轮；1 条文档级 MINOR 由主控修净（不改任何回放块/计数）。未跑项：全仓 `./...`、前端/VS Code 测试与 typecheck（未改该两侧，仅 grep 调用方）、Windows 真机。

## 执行记录（2026-12-29）

- **评审**：**APPROVE**（0 修订轮）。代码块 A 2 PASS、B 5 PASS、C 20 PASS、`pkg/gateway` `ok 15.358s`、`pkg/architecture` `ok 2.478s`；收口计数与计划逐字一致（手写请求体 decoder 0、`json.NewDecoder(` 3 且 helper 内 1、`decodeJSONBody(` 75、`writeJSONBodyError(` 64、641 的四个重复哨兵 0、`decodeLLMModelBody` 签名 1 / 调用 8、八处预算字面量各 1（`skill_versions.go` 3）、12 个改动文件）；`json_body.go` 与其测试未改。
- **执行者**：`qkey/DeepSeek-Flash@max`，worktree `.worktrees/exec-643-remaining-decoder`，提交 `b682d17e`（`fix(gateway): fold the last ten request-body decoders into decodeJSONBody`）。
- **收口**：ff-only 落 dev `b682d17e`（未 push）；worktree/分支已删。
- **计划内部不一致（已按要求从优）**：Commands 表写代码块 C 期望 16 PASS、Done criteria 写 20（正则确列 20 条），实跑 20 PASS / 0 FAIL，按 Done criteria。
