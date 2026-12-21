# Plan 552: 让 `web_fetch` 的工具内审批闸门真正生效——预批准文档站不再每次都问、审批卡重新显示路由与私网事实

- **Generated and delivered by**: qoqo/DeepSeek-Flash@max
- **Review rounds**: 0
- **Last review conclusion**: none

## Status

TODO（P1 / S / MED；基线 `dev` `372cb2b8`，工作树对 in-scope 文件干净。来源：owner 2026-12-20「web_fetch 工具内闸门不可达的相邻问题 必须立项」；该问题由 plans/547 的独立评审顺带发现）

**漂移检查（任何一步之前）**：

```bash
git diff --stat 372cb2b8 -- pkg/run/permissions.go pkg/run/permissions_test.go pkg/tool/web_tools.go pkg/tool/web_tools_test.go
```

期望：空（内容与基线一致；行号漂移不算）。

## Why

`web_fetch` 自带一套**工具内**审批协议（`pkg/tool/web_tools.go:247-262`）：公共文档站（`webFetchPreapprovedHosts`，`:130-160`，含按路径前缀的 `webFetchPreapprovedPathPrefixes`）不问；其余站点问一次、可按 `domain:<host>` 记忆；问的时候把两件用户必须知道的事实放进 payload——`allow_private_ip`（私网地址已放开）与 `routed_provider`（经 DeepSeek 在服务端取回）。**这套协议在生产里不可达**：通用工具权限中间件（`pkg/run/permissions.go:46-128`）在工具体之前就按引擎的 `default_ask` 用模型原始参数发问，工具体只在「规则 Allow / 已批准重放 / 策略放行」时才被调到，而那三种情况工具体内的闸门又都直接跳过。后果：

1. `https://pkg.go.dev/testing`、`https://docs.python.org/…` 等 34 个公共文档站（外加 1 个按路径前缀免问的站点，`webFetchPreapprovedPathPrefixes`）**每次 fetch 都弹审批**——用户被训练成无脑点「同意」，审批失去信号价值；`webFetchPreapprovedHosts` 是死代码。
2. 审批卡**永远显示不出**「由 {provider} 在服务端取回」与「私网地址已放开」：TUI 读的 `routed_provider`/`allow_private_ip`（`pkg/tui/overlays.go:2440-2441`）只有工具体内闸门会写，中间件的原始参数 payload 里没有。

### 根因链（已逐环核实）

1. `pkg/run/permissions.go:46-48`：每个工具调用先 `GuardTool`，再 `decision := r.evaluateToolPermission(sessionID, name, payload)`（payload＝模型原始参数；`:83-90` 注入的 `category` 只进 hook payload，`permissionInput` 对 web_fetch 只取 `url`，`:718-721`）。
2. `pkg/safety/engine.go:137-170`：`web_fetch` 不在 `safeReadOnlyTools`/`safeInternalTools`/`approvalFreeTools`（`:481-485` 只有 capture、list_usable_models、peer_list、peer_send）任何免问表里，无规则命中时落到 `:170` `default_ask`。
3. `pkg/run/permissions.go:91-100`：只有 `BehaviorAllow` 才带 `WithPolicyApproved` 放行；`:113-128`：其余情况**除非** `toolOwnsApprovalProtocol(name)`（`:434-453`，只列 write_file/edit_file/user_interaction/enter_plan_mode/exit_plan_mode/skill_publish）否则 `r.actionHook(ctx, name, payload)` → `RequiresActionError`。`web_fetch` 不在该表 → 中间件发问，工具体未执行。
4. 工具体被调到的三种情形——规则 Allow（`WithPolicyApproved`）、带 `ApprovedActionID` 的重放（`:66-75`，同样 `WithPolicyApproved`）、策略放行——都满足 `web_tools.go:248` 的跳过条件 `ApprovedActionIDFromContext(ctx) == "" && !PolicyApprovedFromContext(ctx)`，闸门再次跳过。

**第二个断点（评审一轮 BLOCKER-1 发现）**：即便闸门能跑，它的事实也到不了审批卡——闸门返回 `ToolInput: in`（`web_tools.go:261`，`*WebFetchInput` 只有一个 `url` 字段），而每个表面都从 `RequiresActionError.ToolInput` 投影审批请求（`pkg/process/run_executor.go:304`、`pkg/turn/subagent_approval.go:64`、`pkg/tui/chat_surface.go:2070`、`pkg/gateway/approval.go:204`），TUI/gateway 还会用它**重新盖章等待行**（`pkg/tui/chat_session.go:3219-3222`、`pkg/gateway/server.go:3010-3015`、`run_control.go:1887-1892`），覆盖 `r.actionHook` 写进动作行的事实（`runner.go:704-712`）；TUI 读的 `req.ToolInputJSON`（`overlays.go:2443`）里永远没有 `routed_provider`/`allow_private_ip`。先例在这里是 `file_tools.go:1123` 的 **`ToolInput: payload`**。评审实测（真实闸门 + deepseek + allow_private_ip，经 `turn.BuildToolApprovalRequest`）：hook payload 含两个事实，但 `rae.ToolInput` 序列化后只有 `{"url":…}`，`approvalWebFetchRoute(req)` 得到 `routed="" private=false`——基线与「只登记」修法完全相同。

### 真实复现（先于修复；`go test -overlay`，不改仓库文件）

把真实 `web_fetch` 工具经**真实中间件** `r.newToolPermissionMiddleware()` 包起来调用（Runner 带真实 `state.ActionService` 与默认 `safety.Runtime`，ctx 带会话 id 与已存在的会话行；`next` 是桩，所以工具体不联网）。基线 `372cb2b8` 上的输出：

```
=== RUN   TestReproWebFetchPreapprovedThroughMiddleware/preapproved_host
    url=https://pkg.go.dev/testing asked=true hookCalls=0 reached=false err=requires action: 111753e4-… (web_fetch)
=== RUN   TestReproWebFetchPreapprovedThroughMiddleware/other_host
    url=https://example.com/ asked=true hookCalls=0 reached=false err=requires action: bdc9d48a-… (web_fetch)
```

预批准站 `pkg.go.dev` 被问（`asked=true`），且 `reached=false`——工具体根本没跑，`webFetchPreapprovedHosts` 没有机会生效。把 Step 2 的改动用 overlay 打上后同一条测试：两条都 `asked=false reached=true err=<nil>`——中间件放行，问题交回工具体（桩不问；真实工具体的提问由既有 `pkg/tool/web_tools_test.go:638-660` 一族覆盖）。

独立评审一轮用同一构造把**规则语义矩阵**在基线与 overlay 修法上各跑一遍（必须逐格相同，这是「规则语义不变」的证据）：deny 规则 → `permission denied (matched_deny_rule)`；allow 规则 → 放行且 `PolicyApproved`；never 策略下的 ask 规则 → `never_policy_converts_ask_to_deny`；显式 ask 规则命中预批准站（`WebFetch(domain:pkg.go.dev)` ask + `https://pkg.go.dev/testing`）→ 基线问、修法**不问**（评审二轮 C：唯一的有意语义变化，与 write_file 先例一致）；`approval_policy: never` → `never_policy_default_deny`；已批准重放 → 放行；YOLO（真实工具、回环页）→ 取回。评审同时抓到两处本计划首稿漏掉的东西：① 只登记不修 `ToolInput`，事实到不了卡（见根因链「第二个断点」）；② 登记后 **Runner 没接 `Actions` 时**，原来中间件会拒绝（`runner.go:651-653`「actions service is unavailable」，fail-closed），改后工具体 `hook == nil` 直接放行（fail-open）——生产总会接 `Actions`（`process/open.go:707-709`），但嵌入契约不能从 fail-closed 翻成 fail-open，Step 2b 的 fail-closed 分支封口。

### 现有测试为什么没抓到

`pkg/tool/web_tools_test.go:648 TestWebFetchPreapprovedURLSkipsPermission` 只测纯谓词 `IsWebFetchPreapprovedURL`/`ShouldWebFetchRequestPermission`；`:818 TestWebFetchSkipsPermissionHookWithApprovedActionID` 直接调 `tool.Handle`（工具体），从不经过中间件。中间件与工具体各自的测试都绿，拼起来却走不到。

## Current state

- `pkg/run/permissions.go:434-453` `toolOwnsApprovalProtocol(name)`：`write_file/edit_file`、`user_interaction/enter_plan_mode/exit_plan_mode`、`skill_publish` 三组返回 true，注释写明理由（「Asking here would bypass that ordering, turning an invalid path into an approval with no target or accept choices」）。这是本计划的机制改动点。
- 先例：文件工具的工具内闸门 `pkg/tool/file_tools.go:1116-1125`——`hook(ctx, "write_file", payload)` → `ok && id != ""` → **`CaptureToolRequiresAction(ctx, id, "write_file", map[string]any{"requires_action": true})`** → `&RequiresActionError{…, ToolInput: payload}`。`web_tools.go:247-262` 的闸门缺这一行 `CaptureToolRequiresAction`（中间件路径由 `permissions.go:121` 代为捕获；改成工具体发问后应由工具体自己捕获，与先例一致；没有它时 `pkg/run/orchestration_llm.go:2927` `toolCompletedPayload` 的 `errors.As(err, &req)`（`:2932`）兜底仍能得到 `requires_action`，所以捕获本身是「一致性」而非「承重」），而且返回的是 `ToolInput: in`（`:261`）——这正是事实到不了卡的断点。
- **fail-closed 先例**（评审一轮 MAJOR-1）：`pkg/tool/permissions.go:268-277`——文件工具在「没有审批 hook」时拒绝执行而不是无人值守地做（「an embedder that wired the file tools without an approval hook … refuse it instead of performing it unattended」）。`web_fetch` 闸门登记前靠中间件间接 fail-closed（`runner.go:651-653`），登记后必须自己守住。
- 中间件在 `toolOwnsApprovalProtocol` 之前已经处理了 Deny（`:57-62`，含 never 策略转成的 deny）与 Allow（`:91-100`）——登记后：操作员写的 deny/allow 规则照先生效；**显式 ask 规则不再强制提问**（评审二轮 C：`:113` 把 matched-ask 也交给工具，预批准且非私网的目标由工具决定不问，与 write_file 先例一致；`never` 策略下的 ask 规则仍由引擎转成 deny、在 `:57-62` 拒绝）；`approval_policy: never` 下引擎的 `never_policy_default_deny`（`engine.go:167-169`）仍在中间件拒绝，不会因为本改动而放行；YOLO 走引擎 Allow → `WithPolicyApproved`，闸门照旧跳过；batch 任务（`runner.go:525-535`）两条路同一 hook。
- `BuildToolApprovalSuggestion` 的 `WebFetch` 分支（`pkg/safety/runtime.go:603-612`）从 payload 的 `url` 推出 `domain:<host>` 前缀；`rememberAvailable`（`pkg/turn/approval.go:653-667`）对 WebFetch 允许记忆；`BuildApprovalDecisionOptions` 的 WebFetch 分支给出 `[accept, accept_and_remember, cancel]`——工具体 payload 同样含 `url`，记忆与选项都不受影响。
- 复现/回归测试的构造范本：`pkg/run/orchestration_llm_test.go:9122-9160`（`r := &Runner{Deps: &Deps{…}}; r.tools = toolpkg.NewState(t.TempDir()); wrapped := r.newToolPermissionMiddleware()(tool, next)`）；真实 ActionService 与会话行的搭法 `:940-1000`（`state.OpenStateForTest` + `ensureRunSessions(t, db, "session-1")` + `permRuntime: safety.NewRuntimeWithStore(safety.NewStore())`）；ctx 必须带 `toolpkg.WithConversationSessionID(ctx, id)`（`pkg/tool/state.go:297`），否则 actionHook 报「has no conversation to belong to」。
- `pkg/run/permissions_test.go` 已存在（测试文件按生产文件同名）。

## Commands you will need

| Purpose | Command | Expected on success |
| --- | --- | --- |
| 聚焦测试（先红后绿） | `CGO_ENABLED=1 go test -tags fts5 ./pkg/run -run 'TestWebFetch.*Middleware' -count=1 -v` | Step 2 写入后在 Step 1 之前红、Step 1 之后绿 |
| 两包 | `CGO_ENABLED=1 go test -tags fts5 ./pkg/run ./pkg/tool -count=1` | `ok` |
| 格式/vet | `gofmt -l pkg/run pkg/tool`；`export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; CGO_ENABLED=1 go vet -tags fts5 ./pkg/run ./pkg/tool` | 空 / exit 0 |
| 审批相关包 | `CGO_ENABLED=1 go test -tags fts5 ./pkg/safety ./pkg/turn ./pkg/tui -run 'Approval|WebFetch|Permission' -count=1` | `ok` |

## Scope

**In scope**（只能改这些）：

- `pkg/run/permissions.go`（`toolOwnsApprovalProtocol` 加一个 case + 注释）
- `pkg/tool/web_tools.go`（闸门：`ToolInput: payload`、补 `CaptureToolRequiresAction`、无 hook 时 fail-closed、注释更新）
- `pkg/run/permissions_test.go`（新增经中间件的回归测试）
- `pkg/tool/web_tools_test.go`（新增闸门返回值/捕获/fail-closed 的测试）
- `pkg/tui/overlays.go`（**仅注释**：`:2419-2423`「serializes the tool's own input … whose only field is the URL」在 `ToolInput: payload` 后过时，改为「serializes the gate's payload: the URL plus the routing and private-address facts」；不改逻辑）

**Out of scope**：

- 不改 `webFetchPreapprovedHosts` 的内容（哪些站点免问是产品决定；本计划只让现有列表重新生效）。列表重新承重后，新增条目须按「公共文档站、无登录态、无写操作」审慎评审。
- 不改中间件对其它工具的行为，不改引擎的免问表（`web_fetch` 是网络读，默认仍应问）。
- plans/547 已把 `browser`/`browser_act`/`browser_evaluate` 的登记写进它自己的 Step 7；若 552 与 547 并行执行，两边各加各的 case、不冲突。

## Git workflow

- 分支 `exec-552-web-fetch-owns-approval`，worktree `.worktrees/exec-552-web-fetch-owns-approval`（从 dev HEAD 建）。
- 一个 commit，Conventional Commits + DCO：`fix(run): let web_fetch own its approval question`。
- 不 push、不合并；评审在 worktree 亲跑 Done 判据。

## Steps

### Step 1: 登记前的回归测试（先红）

在 `pkg/run/permissions_test.go` 新增 `TestWebFetchPreapprovedHostIsNotAQuestionThroughMiddleware`，照「Current state」的范本构造：`st := toolpkg.NewState(t.TempDir())`，**同一个 `st`** 既 `r.tools = st` 又传给 `toolpkg.RegisterDefaultTools`（范本 `:9127`），真实 `web_fetch` 工具由一个捕获 `*llm.Tool` 的 `ToolAdder`（`AddTool(*llm.Tool) error`）拿到；`r.Actions = &state.ActionService{DB: db}`（`state.OpenStateForTest` + `ensureRunSessions(t, db, "conv-webfetch")`）、`permRuntime: safety.NewRuntimeWithStore(safety.NewStore())`、`st.SetActionHook` 计数；`wrapped := r.newToolPermissionMiddleware()(tool, next)`，`next` 置 `reached = true` 并返回 `"ok"`；ctx 用 `toolpkg.WithConversationSessionID(ctx, "conv-webfetch")`。「被问」的判定只认 `errors.As(err, new(*toolpkg.RequiresActionError))`——基线上中间件经 `r.actionHook` 直接发问，`st` 的 hook 计数不会动，别把它当「没问」（评审一轮 MINOR-4）。四个子测试：
- `preapproved host`：`{"url":"https://pkg.go.dev/testing"}` → 断言 `err == nil && reached`；
- `other host`：`{"url":"https://example.com/"}` → 断言 `err == nil && reached`（中间件不再自己问；工具体的提问由 `pkg/tool` 侧测试覆盖）；
- `deny rule still refuses before the tool`：`store := safety.NewStore(); store.AddRule(safety.SourceSession, safety.BehaviorDeny, safety.PermissionRuleValue{ToolName: "WebFetch", RuleContent: "domain:example.com", SessionID: "conv-webfetch"})`，`permRuntime: safety.NewRuntimeWithStore(store)`（评审二轮 D：会话来源的规则必须带 `SessionID`，否则被跳过——`pkg/safety/store.go:114`），调用 example.com → `reached == false`、错误文案 `permission denied (matched_deny_rule) by rule WebFetch(domain:example.com)`；
- `allow rule skips the question`：同形 `BehaviorAllow` → `reached == true` 且在 `next` 里 `toolpkg.PolicyApprovedFromContext(ctx) == true`。

**Verify**：`CGO_ENABLED=1 go test -tags fts5 ./pkg/run -run 'TestWebFetchPreapprovedHostIsNotAQuestionThroughMiddleware' -count=1 -v` → `preapproved host` 与 `other host` 两个子测试 **FAIL**（错误形如 `requires action: <uuid> (web_fetch)`，`reached=false`），两个规则子测试 PASS。这就是基线上的复现；把输出贴进 Implementation Status。

### Step 2: 登记 + 工具闸门三处改动 + 过时注释

**2a `pkg/run/permissions.go` `toolOwnsApprovalProtocol`**，在 `case "skill_publish":` 之前加：

```go
case "web_fetch":
	// The fetch tool owns its question (plan 552): it knows the public
	// documentation hosts that are not a question at all, and it is the only
	// place that can put the two facts the approval must disclose into the
	// payload — a private address being allowed, and the fetch being routed
	// through a third-party provider. Asking here with the raw arguments
	// asked about every documentation site and showed neither fact.
	return true
```

函数上方的 doc 注释补一句：登记的工具仍受 Deny/Allow 规则约束（中间件先判），只是「问不问」由工具自己决定。

**2b `pkg/tool/web_tools.go:247-262` 闸门三处改动**（评审一轮 BLOCKER-1/MAJOR-1）：

```go
gated := ShouldWebFetchRequestPermission(u.String()) || allowPrivate
if hook := st.ActionHook(); hook != nil && gated {
    if ApprovedActionIDFromContext(ctx) == "" && !PolicyApprovedFromContext(ctx) {
        payload := WebFetchPermissionPayload(u.String())
        if allowPrivate { payload["allow_private_ip"] = true }
        if dok { payload["routed_provider"] = "deepseek" }
        id, ok, err := hook(ctx, "web_fetch", payload)
        if err != nil { return "", err }
        if ok && id != "" {
            // The wait row and every surface project the request from
            // ToolInput (file_tools.go:1123 is the precedent): the URL alone
            // would drop the routing and private-address facts (plan 552).
            CaptureToolRequiresAction(ctx, id, "web_fetch", map[string]any{"requires_action": true})
            return "", &RequiresActionError{ActionID: id, ActionKind: "web_fetch", ToolName: "web_fetch", ToolInput: payload}
        }
    }
} else if gated && st.ActionHook() == nil && ApprovedActionIDFromContext(ctx) == "" && !PolicyApprovedFromContext(ctx) {
    // Fail closed like the file tools (permissions.go:268-277): a fetch that
    // needs a question must not run unattended because nobody can ask it.
    return "", fmt.Errorf("web_fetch: this fetch needs approval but no approval hook is wired")
}
```

闸门上方注释改为「这个闸门是生产路径上唯一的提问点（plan 552）：中间件对 web_fetch 只判规则，不替它问」。`approvalWebFetchURL`（`pkg/tui/overlays.go:2424-2430`）与 `toolInputURL`（`pkg/safety/runtime.go:1093`）对 map 都读 `url`；等待行按 call id/name 锚定（`pkg/turn/approval.go:2203-2211`），不依赖 URL 相等；重放用的仍是快照里的原始调用（与 write_file 相同）。

**2c `pkg/tui/overlays.go:2419-2423`**：仅改注释——「serializes the tool's own input … whose only field is the URL」改为说明现在序列化的是闸门 payload（URL + 路由/私网事实）；逻辑零改动，`go test ./pkg/tui -run 'Approval|WebFetch' -count=1` 仍 ok。

**2d `pkg/tool/web_tools_test.go` 既有无 hook 夹具补放行 hook**（评审二轮 A：fail-closed 的直接后果——不加，`go test ./pkg/tool -run TestWebFetch` 会有 16 个既有测试红，全是 `no approval hook is wired`：`ReportsRemainderWhenTruncated`、`RemainderIsReadableWithReadFile`、`SkipsSpillWhenPageFits`、`StopsAtCrossHostRedirect`、`FollowsSameHostRedirect`、`RefusesBinaryContentTypes`、`SniffsUndeclaredContentType`、`ReportsHTTPErrorStatus`、`KeepsErrorResponseDetail`、`SuccessHasNoErrorField`、`EnvelopeFitsBudgetWhenEscapingInflates`、`OutputCarriesContentOnce`、`DecodesDeclaredCharset`、`PrivateAccessRequiresOperatorConfig`、`DeepSeekAllowsPublicTarget`、`DeepSeekOversizedResponse`——它们用 `privateAccessRuntime()`/`routingRuntime(true)` 建真实工具且没设 hook，`allowPrivate` 使 `gated` 恒真）：在 `fetchLongArticle`（`:172` `st := NewState(workspace)` 后）、`TestWebFetchEnvelopeFitsBudgetWhenEscapingInflates`（`:596` 后）、`fetchForTest`（`:749-750`，先建 `st` 再传）、`TestWebFetchDeepSeekAllowsPublicTarget`（`:1470`）、`TestWebFetchDeepSeekOversizedResponse`（`:1501`）五处建 `st` 后加 `st.SetActionHook(func(context.Context, string, any) (string, bool, error) { return "", false, nil })`（hook 在场、答「无人挂起」→ 照常取回）。`TestWebFetchDeepSeekRefusesPrivateTarget`（`:1431`）不动。

**Verify**：Step 1 的测试 → 四个子测试全 PASS（`preapproved`：`reached=true`）；`CGO_ENABLED=1 go test -tags fts5 ./pkg/run ./pkg/tool -count=1` → `ok`（`./pkg/tool` 只在 2d 之后才 ok）；`gofmt -l pkg/run pkg/tool pkg/tui` 空。

### Step 3: 工具闸门的返回值、捕获与 fail-closed 测试

`pkg/tool/web_tools_test.go` 新增（评审一轮 MINOR-1/2/3、二轮 B：hook payload 里的两个事实已由 `TestWebFetchPayloadNamesRouting`（`:1532-1570`）与 `TestWebFetchAlwaysPromptsForPrivateAccess`（`:436-478`）覆盖，这里测的是**返回值**、捕获与 fail-closed；**直连路径用自建 `*http.Transport`（`web_tools.go:610-630`），`swapWebFetchTransport`（`:1415`，替换 `http.DefaultTransport`）对它无效，所以需要打桩的用例一律走 DeepSeek 路由路径**（路由客户端 `&http.Client{Timeout: 30s}`（`:272`）的 Transport 为 nil）：
- `TestWebFetchGateReturnCarriesDisclosureFacts`（承重）：`routingRuntime(true)`（`:1364`——已含 `AllowPrivateIP=true` 与 DeepSeek 配置 key，不需要 `t.Setenv`，也不必再叠 `privateAccessRuntime()`），hook 返回 `("act-1", true, nil)`，目标 `http://198.51.100.7/page`（IP 字面量，无 DNS，离线可跑；`resolveWebFetchDeepSeek`（`web_tools.go:56-75`）与 `webFetchHostAllowed`（`:1939-1960`）都是名字判定，`webFetchRoutableTarget` 对失败已容忍 `:1983-1988`）→ `errors.As` 出 `*RequiresActionError`，断言 `rae.ToolInput.(map[string]any)` 的 `["url"] == "http://198.51.100.7/page"`、`["allow_private_ip"] == true`、`["routed_provider"] == "deepseek"`（这正是 `approvalInputJSON` 序列化的东西，`pkg/turn/approval.go:886-902`；`pkg/tui/overlays_test.go:1941-1973` 已用同一 JSON 形状钉住卡片侧）。
- `TestWebFetchGateCapturesRequiresAction`：同一调用后 `ToolCompletionFromContext(ctx)` 捕获到 `ActionID == "act-1"`（范本：`grep -n "CaptureToolRequiresAction\|ToolCompletionFromContext" pkg/tool/*_test.go` 里 write_file 闸门的断言）。
- `TestWebFetchPreapprovedHostNeverReachesTheHook`：`t.Setenv("DEEPSEEK_API_KEY", "")` + `routingRuntime(false)`（Provider=deepseek、AllowPrivateIP=false、配置 key）+ `swapWebFetchTransport(t, &routedFetchTransport{respond: …})` 返回 `{"title":"Testing","content":"# MARKER-552"}`（范本 `TestWebFetchDeepSeekAllowsPublicTarget` `:1459-1488`）；`https://pkg.go.dev/testing` 预批准且非私网 → `gated=false` → hook 零调用、`transport.seen()` 恰一条、`err == nil`、正文含 `MARKER-552`（不走真实网络）。
- `TestWebFetchGateFailsClosedWithoutHook`：主例——`st := NewState(t.TempDir())` **不**设 ActionHook，默认 runtime，`PolicyApproved`/ApprovedActionID 都不在 ctx，对 `https://example.com/` 调 `tool.Handle` → 任何 I/O 之前拒绝，错误文案含 `no approval hook is wired`，且不是 `RequiresActionError`；对照组——同一 `st` + `routingRuntime(false)` + 同一桩 → 取回成功且 `len(transport.seen()) == 1`。

**Verify**：`CGO_ENABLED=1 go test -tags fts5 ./pkg/tool -run 'TestWebFetch' -count=1` → 全 PASS。

### Step 4: 门禁

**Verify**：`gofmt -l cmd pkg plugins` 空；`export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; CGO_ENABLED=1 go vet -tags fts5 ./...` exit 0；`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run ./pkg/tool ./pkg/safety ./pkg/turn ./pkg/tui -count=1` 无 FAIL（`pkg/tui` 的 `TestEveryBuiltInToolHasAnApprovalTitle` 不受影响：`web_fetch` 早已在三端表里）。

## Test plan

- 新测试：`pkg/run/permissions_test.go` 四个子测试（经中间件：预批准放行 / 其它站放行 / deny 规则仍拒 / allow 规则放行且 PolicyApproved）；`pkg/tool/web_tools_test.go` 四个（返回值携带披露事实 / 捕获 / 预批准不触 hook / 无 hook 时 fail-closed）。
- 既有测试保留（其中 2d 列出的五处夹具只加一行放行 hook，断言不变）：`TestWebFetchPreapprovedURLSkipsPermission`、`TestWebFetchSkipsPermissionHookWithApprovedActionID`、`TestWebFetchPermissionPayloadIncludesDomainRule`、`TestWebFetchPayloadNamesRouting`、`TestWebFetchAlwaysPromptsForPrivateAccess`。
- 红→绿：Step 1 的两个子测试在 Step 2 之前必红（输出留档），之后必绿。

## Done criteria

- [ ] `grep -n 'case "web_fetch":' pkg/run/permissions.go` 恰 1 行（在 `toolOwnsApprovalProtocol` 内）
- [ ] `grep -n 'CaptureToolRequiresAction\|ToolInput: payload\|no approval hook is wired' pkg/tool/web_tools.go` 三处各 ≥1 行
- [ ] `CGO_ENABLED=1 go test -tags fts5 ./pkg/run -run 'TestWebFetchPreapprovedHostIsNotAQuestionThroughMiddleware' -count=1` → ok，且 Implementation Status 贴有 Step 1 时的红色输出
- [ ] `CGO_ENABLED=1 go test -tags fts5 ./pkg/tool -run 'TestWebFetch' -count=1` → ok（含 `TestWebFetchGateReturnCarriesDisclosureFacts`、`TestWebFetchGateFailsClosedWithoutHook`）
- [ ] `git diff --stat 372cb2b8 -- pkg/tui/overlays.go` 只有注释行变更
- [ ] `gofmt -l cmd pkg plugins` 空；`go vet -tags fts5 ./...` exit 0；五包 `go test` 无 FAIL
- [ ] `git status --porcelain`（worktree 内）只含 in-scope 五个代码文件；`plans/README.md` 状态行与本计划文件在主工作区更新，不进 commit（评审二轮 E5：计划文件在 dev 上是未跟踪的，fresh worktree 里没有它）
- [ ] `plans/README.md` 552 状态行更新

## STOP conditions

- Step 1 的测试在基线上**不红**（中间件已经放行 web_fetch）——说明有人先修了或基线漂移，停下对表，不要重复登记。
- 登记后 `approval_policy: never` 下的既有测试变红（预期不变：never 的 deny 在中间件 `:57-62` 之前于登记生效；若红了说明 never 的实现路径与本文摘录不符）。
- 任一步验证两次失败；需要改 out-of-scope 文件（例如发现 TUI/web 审批卡对 `routed_provider` 之外还有依赖中间件 payload 的字段）。

## Maintenance notes

- `webFetchPreapprovedHosts` 从此重新承重：新增条目＝新增「免问站点」，只收公共文档站（无登录态、无写操作、无用户数据），并在 PR 里逐条说明。
- `toolOwnsApprovalProtocol` 现在列出四组「自己发问」的工具（文件写、用户交互/plan 模式、skill 发布、web_fetch）；新增自带审批协议的内置工具时要同步登记，并且**必须同时**做到两点，否则会重演本计划的两个断点：① 返回 `RequiresActionError{ToolInput: <payload map>}`（不是模型原始入参——表面从 ToolInput 投影审批请求并重新盖章等待行）；② 没有审批 hook 时 fail-closed（`pkg/tool/permissions.go:268-277` 先例）。plans/547 的三个 browser 工具走的是同一张表、同样两点。
- 评审重点：① 登记后 Deny/Allow/never/YOLO/batch 的规则语义是否真不变（评审一轮已用矩阵在基线与修法上逐格对照，执行器以四个子测试为准）；② `ToolInput: payload` 是否让 TUI/web 卡片真的显示 `routed_provider`/`allow_private_ip`（`pkg/tui/overlays_test.go:1941-1973` 钉住卡片侧；本计划的 `TestWebFetchGateReturnCarriesDisclosureFacts` 钉住闸门侧）；③ fail-closed 分支不会被 `PolicyApproved`/ApprovedActionID 之外的路径绕过。

## 评审记录（独立 plan 评审子代理零上下文冷读；文件头的 Review rounds 由写入钩子维护，这里记实际轮次）

- **一轮**（基线 `372cb2b8`，`go test -overlay` 复现）→ NEEDS-REWORK：BLOCKER-1 只登记不修 `ToolInput`，披露事实到不了审批卡（各表面从 `rae.ToolInput` 投影请求并重新盖章等待行）→ 改为 `ToolInput: payload` + 返回值测试；MAJOR-1 登记后无 `Actions` 的 Runner 从 fail-closed 翻成 fail-open → 闸门加无 hook 拒绝 + 测试；MINOR-1/2/3 测试去重、离线可跑（`routingRuntime(true)` + IP 字面量 + stub transport）；MINOR-4 Step 1 的「被问」判定改用 `errors.As`；MINOR-5 引用行号与站点数（34+1）；MINOR-6 vet 带 `PKG_CONFIG_PATH`。全部折入。评审同时确认：根因链、规则语义矩阵（deny/allow/never-ask/never/YOLO/batch/重放在基线与修法上逐格相同）、Step 1 测试构造范本均属实。
- **二轮**（overlay 打上修法实跑）→ NEEDS-REWORK：A fail-closed 让 16 个既有 `pkg/tool` 测试红（它们没设 hook）→ 加 Step 2d 五处夹具补放行 hook（评审实测补后 16 个全绿）；B 两个打桩测试按首稿写法不可构造——直连路径用自建 Transport，`swapWebFetchTransport` 只对 DeepSeek 路由客户端生效 → 改为 `routingRuntime(false)` + `routedFetchTransport` 桩（评审实测离线 0.00s 绿、桩恰见一条 POST）；C 显式 ask 规则命中预批准站不再强制提问（唯一有意语义变化，与 write_file 先例一致）→ 改 Current state 措辞并补进矩阵；D 规则预置必须带 `SessionID` → 写出精确 `store.AddRule` 调用；E 五处陈旧行。全部折入；评审确认 Step 2b 代码按原文可编译、gofmt/vet 干净、`./pkg/run` 全包与 `./pkg/safety ./pkg/turn ./pkg/tui -run 'Approval|WebFetch|Permission'` 在修法下全 ok。

## Implementation Status

- **Verdict**: APPROVE（tech lead 亲跑复核；0 修订轮）
- **Worktree / branch**: `.worktrees/exec-552-web-fetch-owns-approval` / `exec-552-web-fetch-owns-approval`
- **Base commit**: `b6765c4f`（派发时 dev HEAD）；合并前 rebase 到 `0722a344`（并行会话的 /processes 布局提交，与本计划零文件交集）
- **Executor commit**: 原 `2f084f19`，rebase 后 `8bde2304` — `fix(run): let web_fetch own its approval question`（5 文件 +320/−8，DCO）
- **Merge**: 已按 owner 常设规则 ff-only 合入 dev `0722a344..8bde2304`（未 push）；worktree 与分支 `exec-552-web-fetch-owns-approval` 已删除
- **Tasks**:
  - Step 1 先红回归测试 — done；基线红态（执行器输出留档）：`preapproved_host url=https://pkg.go.dev/testing asked=true reached=false err=requires action: 807e2ae2-… (web_fetch)`、`other_host url=https://example.com/ asked=true reached=false err=requires action: b5c70bbe-… (web_fetch)`，两个规则子测试 PASS
  - Step 2 登记 + 闸门 + 注释 + 五处夹具补放行 hook — done
  - Step 3 闸门返回值/捕获/fail-closed 四个新测试 — done
  - Step 4 门禁 — done
- **Deviations**:
  - 新 worktree 为构建/测试复用了主检出的 gitignored 原生依赖：`third_party/libtokenizers`、`third_party/pdfium` 符号链接，`pkg/gateway/dist` 复制（均未提交）。
  - `go test`/`go vet` 自动改写的 `go.work.sum` 已由执行器 `git checkout --` 还原，不在提交内。
  - Step 1 夹具安装了计数 `st.SetActionHook` 但未断言计数（基线中间件走 `r.actionHook`、修法后中间件委托 `next`，两条路径都不经过 `st` 的 hook），判定只用 `errors.As(err, new(*toolpkg.RequiresActionError))` + `reached`，与计划 MINOR-4 一致。
- **Verification run by tech lead (in worktree)**:
  - Scope: `git diff --stat b6765c4f..HEAD` = 恰 5 个 in-scope 文件（`pkg/run/permissions.go`、`pkg/run/permissions_test.go`、`pkg/tool/web_tools.go`、`pkg/tool/web_tools_test.go`、`pkg/tui/overlays.go` +320/−8），worktree `git status --porcelain` 空；diff 全文审阅，新测试断言有效。
  - Done 判据 greps：`grep -n 'case "web_fetch":' pkg/run/permissions.go` 恰 1 行（447，在 `toolOwnsApprovalProtocol` 内）；`grep -n 'CaptureToolRequiresAction\|ToolInput: payload\|no approval hook is wired' pkg/tool/web_tools.go` 命中 271/272/278；`git diff --stat 372cb2b8 -- pkg/tui/overlays.go` = 3 insertions / 4 deletions，仅注释行。
  - `gofmt -l cmd pkg plugins` 空；`CGO_ENABLED=1 go vet -tags fts5 ./...` exit 0（带 `PKG_CONFIG_PATH`）。
  - `CGO_ENABLED=1 go test -tags fts5 ./pkg/run -run 'TestWebFetchPreapprovedHostIsNotAQuestionThroughMiddleware' -count=1 -v` → 4/4 PASS（`preapproved_host asked=false reached=true err=<nil>`、`other_host asked=false reached=true err=<nil>`、deny 仍拒、allow 携 `PolicyApproved` 放行）。
  - `CGO_ENABLED=1 go test -tags fts5 ./pkg/tool -run 'TestWebFetch' -count=1` → ok。
  - `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run ./pkg/tool ./pkg/safety ./pkg/turn ./pkg/tui -count=1` → 五包全 ok（54.2s / 26.5s / 9.5s / 5.1s / 233.1s，无 FAIL）。
  - rebase 到 `0722a344` 后复跑：focused run ok 0.548s、focused tool ok 0.496s、gofmt 空。
