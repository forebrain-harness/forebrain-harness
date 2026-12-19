# Plan 532: 为 gateway 审批 answer/deny 端点补上真实路由、owner-forwarding 与持久化测试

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
> `git diff --stat 1cec849d1a090429140ddbbfad421dbda2182030 -- pkg/gateway/api_extra.go pkg/gateway/approval_test.go pkg/gateway/api_extra_test.go`
> 与 `git status --porcelain -- pkg/gateway/api_extra.go pkg/gateway/approval_test.go pkg/gateway/api_extra_test.go`。
> 基线之后的 `b4a24e26` 已知改过两个 `api_extra` 文件，使下文 handler 行号后移；
> **行号漂移不算，内容不一致才算 STOP**。再确认内容锚：
>
> ```bash
> cd "$(git rev-parse --show-toplevel)"
> export BASE="$(git rev-parse HEAD)"
> export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
> grep -c 'actions.Post("/:id/answer", s.forwardRunOpToActionOwner("action_answer", s.handleActionsAnswer))' pkg/gateway/api_extra.go  # 期望 1
> grep -c 'actions.Post("/:id/deny", s.forwardRunOpToActionOwner("action_deny", s.handleActionsDeny))' pkg/gateway/api_extra.go        # 期望 1
> grep -c 'func (s \*Server) handleActionsAnswer(w http.ResponseWriter, r \*http.Request)' pkg/gateway/api_extra.go                       # 期望 1
> grep -c 'func (s \*Server) handleActionsDeny(w http.ResponseWriter, r \*http.Request)' pkg/gateway/api_extra.go                         # 期望 1
> grep -c 'err = s.resolveGatewayApproval(r.Context(), id, turn.ApprovalReply{AskAnswerJSON: string(raw)})' pkg/gateway/api_extra.go        # 期望 1
> grep -c 'err := s.resolveGatewayApproval(r.Context(), id, turn.ApprovalReply{Choice: "deny", Reason: body.Reason})' pkg/gateway/api_extra.go # 期望 1
> grep -c '^func TestHTTPApprovalRejectsActionOwnedByAnotherPrimaryAgent' pkg/gateway/approval_test.go                                      # 期望 1
> grep -c '^func TestConcurrentHTTPApprovalLoserCannotApplyRememberedRule' pkg/gateway/approval_test.go                                     # 期望 1
> grep -c '^func newApprovalHTTPServer' pkg/gateway/approval_test.go                                                                         # 期望 1
> grep -c 'func (s \*Server) forwardRunOpToActionOwner(op string, inner http.HandlerFunc)' pkg/gateway/run_control.go                         # 期望 1
> grep -c '"action_answer":.*handleActionsAnswer' pkg/gateway/run_control.go                                                                  # 期望 1
> grep -c '"action_deny":.*handleActionsDeny' pkg/gateway/run_control.go                                                                      # 期望 1
> grep -c '^func newReplicaTestServer' pkg/gateway/controlplane_test.go                                                                       # 期望 1
> grep -c '^func TestRunBoundRoutesForwardToTheOwningReplica' pkg/gateway/run_control_test.go                                                 # 期望 1
> grep -Rns --include='*_test.go' -E 'handleActionsAnswer|handleActionsDeny' pkg/gateway | wc -l                                            # 期望 0
> ```
>
> 最后一条仍是零才说明 F21 尚未被别人补掉；若非零，先读新增测试。已覆盖本计划
> 全部场景就 STOP 并报告重复，不要另起近义测试。

## Status

- **Priority**: P2（审批是权限系统的 web 执行路径；answer/deny 当前没有直接 HTTP 测试）
- **Effort**: M（只加一个既有测试文件，但并发用例必须真的并发且不能 flaky）
- **Risk**: LOW（不改生产代码、不改 API、不改权限判定）
- **Depends on**: none
- **Category**: tests（2026-12-10 审计 F21）
- **Planned at**: commit `1cec849d`（dev），2026-12-18

## Why this matters

`/api/actions/:id/answer` 与 `/api/actions/:id/deny` 都会进入
`resolveGatewayApproval`，后者既检查 action 是否属于当前 primary agent，又提交持久化
状态并驱动 parked run 的后续路径。`approve` 已有 HTTP 级权限与冲突测试，这两个端点却
只能依赖手测；一次路由参数、所有权检查或 conflict 映射回归都可能让 web 用户看到
错误结果，甚至越权回答另一个 agent 的审批。本计划还要给 plan 534 的 `api_extra.go`
拆分留下真正的 characterization 网：既直接测 handler，也从 `AttachExtraRoutes` 的真实
路由进入，并证明 owner-forwarding 确实发生。只补外部可观察行为，不借测试之名重写审批逻辑。

## Current state

### 路由与 handler 已存在，但测试零引用

基线 `pkg/gateway/api_extra.go:274-276`（规划结束时当前行号为 :274-276，未变）：

```go
actions.Post("/:id/answer", s.forwardRunOpToActionOwner("action_answer", s.handleActionsAnswer))
actions.Post("/:id/approve", s.forwardRunOpToActionOwner("action_approve", s.handleActionsApprove))
actions.Post("/:id/deny", s.forwardRunOpToActionOwner("action_deny", s.handleActionsDeny))
```

基线 `pkg/gateway/api_extra.go:4488` 是 `handleActionsAnswer`；另一代理的已落提交
`b4a24e26` 在文件前部新增模型继承逻辑后，当前定义为 :4513。核心原文未变：

```go
var ans state.AskAnswer
if err := json.NewDecoder(r.Body).Decode(&ans); err != nil {
	http.Error(w, err.Error(), http.StatusBadRequest)
	return
}
raw, err := json.Marshal(ans)
// ...
err = s.resolveGatewayApproval(r.Context(), id, turn.ApprovalReply{AskAnswerJSON: string(raw)})
```

基线 `pkg/gateway/api_extra.go:5086` 是 `handleActionsDeny`，当前为 :5111：

```go
var body struct {
	Reason string `json:"reason"`
}
_ = json.NewDecoder(r.Body).Decode(&body)
err := s.resolveGatewayApproval(r.Context(), id, turn.ApprovalReply{Choice: "deny", Reason: body.Reason})
```

answer 对 `ErrApprovalConflict` 返回 409，对 `ErrRunNotFound` / `ErrActionNotFound`
返回 404，其余错误走 400；deny 额外把 `state.ErrNotPending` 映射为 409。这意味着真正
并发的不同回答，输家依交错时序可能看到 400 或 409；测试应钉住“只有一个生效”，不要
臆造两个端点今天并不具备的完全一致错误映射。

### 复用既有 HTTP 审批夹具，而不是另造服务器

`pkg/gateway/approval_test.go:383-414` 已有标准范式：

```go
func newApprovalHTTPServer(t *testing.T) (*Server, *state.ActionService) {
	t.Helper()
	db, err := state.Open(context.Background(), filepath.Join(t.TempDir(), "state.db"), nil)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	sessions := state.NewSessionStore(db, "main")
	for _, sid := range []string{"session-1", "session-2", "other-session", "current-session"} {
		require.NoError(t, sessions.Ensure(context.Background(), sid, sid))
	}
	actions := &state.ActionService{DB: db}
	return &Server{Actions: actions, Runner: &run.Runner{Deps: &run.Deps{Home: t.TempDir()}}}, actions
}

func postApprovalDecision(t *testing.T, s *Server, actionID string, body any) *httptest.ResponseRecorder {
	// marshal body；httptest.NewRequest；把 id 放进 ParamsKey context；直接调 handler
}
```

`TestHTTPApprovalRejectsActionOwnedByAnotherPrimaryAgent`
（`pkg/gateway/approval_test.go:178-201`）演示越权夹具：同一个 DB 上分别建立
`other-agent` 与 `current-agent` 的 `SessionStore`，server 只持有 current store，预期
404 且 action 保持 pending。`TestConcurrentHTTPApprovalLoserCannotApplyRememberedRule`
（:275-290）演示持久化冲突断言；本计划的并发用例要比它多走一步：真正启动两个
goroutine，而不是顺序发两请求。

answer 的 happy path 必须用 `ActionService.CreateAsk` 创建真实
`user_interaction`，其成功终态是 `state.ActionAnswered`，不是 `ActionApproved`。
`state.AskAnswer` / `AskAnswerItem` 的 JSON 字段定义在
`pkg/state/action_service.go:634-642`。`turn.ApprovalService.decideAsk`
（`pkg/turn/approval.go:456-489`）验证答案后调用 `AnswerAsk`，不要把 answer 写成
普通 shell 审批的 `accept`。

### 真实路由链与 owner-forwarding 夹具

`Server.AttachExtraRoutes` 从 `pkg/gateway/api_extra.go:42` 开始；真实请求链是：

```text
NewRestServer("")
  → s.AttachExtraRoutes(routes)
  → routes.Server.Handler.ServeHTTP
  → /api/actions/:id/{answer|deny}
  → forwardRunOpToActionOwner
  → routeParam("id") / runOwnerOfAction
  → 本地 handler，或 POST owner 的 /internal/v1/run-op
  → handleInternalRunOp
  → internalRunOps["action_answer" / "action_deny"]
  → owner 上的同一 handler
```

对应源码：`forwardRunOpToActionOwner` 在 `pkg/gateway/run_control.go:783-793`；
`internalRunOps` 的 answer/deny 映射在 :612-615；`handleInternalRunOp` 在 :639-673 恢复
body、注入 action id 并调用目标 handler。不要用手写 `ParamsKey` 的测试冒称覆盖这条链。

本地路由测试直接以 `newApprovalHTTPServer` 创建 server，再执行：

```go
routes := NewRestServer("")
s.AttachExtraRoutes(routes)
rec := httptest.NewRecorder()
routes.Server.Handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, body))
```

这里**不**手工设置 `ParamsKey`。`newApprovalHTTPServer` 的 `RunRT` 为 nil，所以
`AttachExtraRoutes` 启动的 `recoverResolvedApprovalWaits` 在
`pkg/gateway/api_extra.go:480-488` 的 nil 条件立即返回，不会留下本测试的恢复 timer。

forwarding 测试复用 `newReplicaTestServer`
（`pkg/gateway/controlplane_test.go:545-565`）及
`TestRunBoundRoutesForwardToTheOwningReplica`
（`pkg/gateway/run_control_test.go:2826-2866`）的真实 owner HTTP chain：
`httptest.NewServer(ServeHTTPChain(...))`、重新注册实际 owner URL、owner `CreateRun`、
entry `AttachExtraRoutes`。只在共享 DB 上断言最终状态还不够：entry 本地处理也会写同一个
DB，删掉 forwarding 后仍可能假绿。因此 owner 的 HTTP handler 必须在调用真实 chain 前，
对 `r.URL.Path == internalRunOpPath` 向一个有缓冲 channel 发送一次标记；answer 和 deny
各请求一次后分别断言 channel 长度为 1 和 2。这样误删 route 会得到 404，误删 wrapper
会让 owner 收不到请求，接错 internal op 会改变响应/终态，三种回归都能被测试发现。

## Approach

只改 `pkg/gateway/approval_test.go`：

1. 增加两个无业务逻辑的 HTTP 请求 helper，分别构造 `/answer`、`/deny` 请求并注入
   `ParamsKey` 的 `id`，与 `postApprovalDecision` 一样直接调用 handler。helper 接收
   已经序列化的 body，避免在 goroutine 内调用 `require.NoError` / `t.Fatal`。
2. 用真实 SQLite-backed `ActionService` 覆盖 answer 成功、deny 成功、错误 id、另一个
   primary agent 的 action，保留这些直接 handler 测试。
3. 新增本地真实路由测试：两个端点都从 `AttachExtraRoutes` 注册出的 router 进入，不注入
   route params。新增跨 replica 测试：answer 与 deny 都经 entry router 和
   `forwardRunOpToActionOwner` 到真实 owner HTTP chain，并用 owner 内部端点 channel 证明
   forwarding 发生，而非仅凭共享 DB 的终态推断。
4. 用 start channel 同时释放一个 answer 和一个 deny goroutine，二者回答同一个 ask 但
   决策不同。只断言语义不变量：恰好一个 200；另一个是当前实现可达的 400 或 409；
   最终行动状态与唯一成功方一致。不要通过 sleep 控制先后，不要新增定时器。
5. 跑普通聚焦测试与 `-race`。生产代码零改动；若测试暴露真实缺陷，STOP 并另报，不在
   这份“补测试”计划里顺手改行为。

## Files to change

| 文件 | 改动 |
|---|---|
| `pkg/gateway/approval_test.go` | 新增 answer/deny 请求 helper 与七组测试：answer、deny、真实注册路由、owner-forwarding、越权、未知 id、真实并发胜负 |

**不改**：`pkg/gateway/api_extra.go`、`pkg/gateway/api_extra_test.go`、前端文件、
`pkg/turn/approval.go`、`pkg/state/action_service.go`。尤其不要把新测试放进
`api_extra_test.go`：它在规划期间由另一代理修改并提交，放 `approval_test.go` 既符合
既有审批测试归属，也把冲突面降到零。

## Verification

```bash
cd "$(git rev-parse --show-toplevel)"
export BASE="$(git rev-parse HEAD)"
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
gofmt -l cmd pkg third_party plugins        # 必须空
CGO_ENABLED=1 go vet -tags fts5 ./...       # 必须静默
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -count=1
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -race -tags fts5 ./pkg/gateway -count=1 -timeout=90s \
  -run 'TestConcurrentHTTPActionsAnswerAndDenyHaveOneWinner|TestHTTPActionsAnswerAndDenyThroughRegisteredRoutes|TestHTTPActionsAnswerAndDenyForwardToOwningReplica'
```

本计划不改生产 import 或包依赖，不重跑 `scripts/package-graph.sh`；不需要跑
`pkg/architecture`。若 `pkg/gateway` 出现在开工基线已有的 FAIL，先保存完整失败名单，
改动后逐名比较；判据是无新增 FAIL，不得把别人的在途失败算到本计划，也不得修它。

## Steps

### Step 1 — 固定开工基线并验证既有夹具

```bash
cd "$(git rev-parse --show-toplevel)"
export BASE="$(git rev-parse HEAD)"
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
test -n "$BASE"
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -count=1 \
  -run 'TestHTTPApprovalRejectsActionOwnedByAnotherPrimaryAgent|TestHTTPPatchApprovalIsScopedToOwningSession|TestConcurrentHTTPApprovalLoserCannotApplyRememberedRule'
```

**Verify**: 上述三个既有测试全 PASS；块内 `test -n "$BASE"` 成功。若失败，先判断是不是本计划
开始前已有；不要改生产代码去迎合测试。

### Step 2 — 加请求 helper 与两个 happy-path 测试

在 `postApprovalDecision` 附近新增：

- `postActionAnswer(s *Server, actionID, body string) *httptest.ResponseRecorder`：
  POST `/api/actions/<id>/answer`，设置 `ParamsKey`，调用 `s.handleActionsAnswer`。
- `postActionDeny(s *Server, actionID, body string) *httptest.ResponseRecorder`：
  POST `/api/actions/<id>/deny`，同样注入 id，调用 `s.handleActionsDeny`。

新增 `TestHTTPActionsAnswerSubmitsAskAnswer`：

- `CreateAsk` 的 `SessionID` 为 `session-1`，一个问题 `q1`，选项 `yes` / `no`；
- 提交 `{"answers":[{"question_id":"q1","option_ids":["no"]}]}`；
- 断言 HTTP 200、`Content-Type` 含 `application/json`；
- 解码响应为 `state.Action`，并重新从 `actions.Get` 读取；两者均为
  `ActionAnswered`，`AnswerJSON` 可反序列化为同一个 `state.AskAnswer`，选项恰为 `no`。

新增 `TestHTTPActionsDenyRecordsReason`：

- `CreatePending` 建立 `session-1` 的 shell action；
- POST `{"reason":"not safe"}`；
- 断言 HTTP 200，响应及数据库均为 `ActionDenied`，`Error == "not safe"`；
- 再 POST 一个不同 reason 的 deny；它不得覆盖第一次的 reason。若当前幂等分支返回
  200，接受 200 但仍断言原文不变；若走冲突分支则接受 409。这里钉的是“不覆盖”。

**Verify**:

```bash
cd "$(git rev-parse --show-toplevel)"
export BASE="$(git rev-parse HEAD)"
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -count=1 \
  -run 'TestHTTPActionsAnswerSubmitsAskAnswer|TestHTTPActionsDenyRecordsReason' -v
```

期望两个 PASS。若 answer 得到 `ActionApproved` 或 nil action，检查夹具是否误用
`CreatePending`，不要修改预期来掩盖。

### Step 3 — 从真实注册路由覆盖 answer/deny，并证明请求到达 owner

新增一个只负责真实路由发送的 helper：
`doRoutedAction(routes *RestServer, path, body string) *httptest.ResponseRecorder`。
它用既有 `bytes` import 构造
`httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(body))`，再调用
`routes.Server.Handler.ServeHTTP`；不得设置 `ParamsKey` 或 `SetPathValue`，也不要为
helper 另造请求框架。

新增 `TestHTTPActionsAnswerAndDenyThroughRegisteredRoutes`：

1. `s, actions := newApprovalHTTPServer(t)`；`routes := NewRestServer("")`，随后
   `s.AttachExtraRoutes(routes)`。
2. 建立一个 `session-1` ask 与一个 shell pending action，分别 POST 真实路径
   `/api/actions/<id>/answer` 和 `/api/actions/<id>/deny`。
3. 两者都必须 200；响应及 `actions.Get` 分别证明 `ActionAnswered`（所选答案保留）和
   `ActionDenied`（reason 保留）。这不是直接 handler 测试的重复：删除任一
   `actions.Post` 注册时，对应请求必须在 router 处 404。

新增 `TestHTTPActionsAnswerAndDenyForwardToOwningReplica`，按下面顺序搭真实链路：

1. 用 `state.OpenStateForTest` 建立共享 DB，用 `state.NewSessionStore(db, "main")`
   Ensure `sid`。
2. 用 `newReplicaTestServer` 创建 owner，参数为共享 DB/home、owner 名、现有测试同款的
   本地占位 token（不是真实凭证）与占位 internal 地址。建
   `forwarded := make(chan struct{}, 4)` 和真实
   `chain := ServeHTTPChain(owner.Env, owner, http.HandlerFunc(http.NotFound))`；owner 的
   `httptest.NewServer` 收到 `internalRunOpPath` 时先 `forwarded <- struct{}{}`，再调用
   `chain.ServeHTTP`。HTTP handler 内不得调用 `require` / `t.Fatal`。
3. 用 `t.Cleanup(ownerServer.Close)` 注册清理（不要提前关闭），并像既有 forwarding
   范例一样用实际 `ownerServer.URL` 再 `RegisterReplica` 一次；`owner.RunRT.CreateRun(ctx, "sid", "hello")` 建立 live primary
   run。`LiveRunPeer` 的发现不需要 wait row，不要为测试额外 park run。
4. 用不同 owner 名创建 entry replica，`routes := NewRestServer("")` 并
   `entry.AttachExtraRoutes(routes)`。entry 的 Runner 为 nil，因此 Attach 的 approval
   recovery 立即返回，不新增 timer；owner 不需要 `AttachExtraRoutes`，真实
   `ServeHTTPChain` 已挂内部 run-op endpoint。
5. 在共享 DB 上分别创建 ask 与 shell action，经 **entry 的 routes** 发 answer 与 deny。
   answer 后断言 200、answered、答案正确且 `len(forwarded) == 1`；deny 后断言 200、
   denied、reason 正确且 `len(forwarded) == 2`。每个响应的 action id 也必须对应当前请求。
6. 不断言 entry/owner 谁写了共享 DB 来替代 channel：channel 才是 forwarding 的直接证据。
   若删掉 route，测试应在 404 失败；若删掉 owner wrapper，两个响应可能仍因本地处理而
   成功，但 channel 长度不增加，必须失败；若 op 映射接错，状态/答案/reason 断言失败。

**Verify**:

```bash
cd "$(git rev-parse --show-toplevel)"
export BASE="$(git rev-parse HEAD)"
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -race -tags fts5 ./pkg/gateway -count=1 -timeout=60s \
  -run 'TestHTTPActionsAnswerAndDenyThroughRegisteredRoutes|TestHTTPActionsAnswerAndDenyForwardToOwningReplica' -v
```

期望两个 PASS、owner 恰收到两次内部请求、无 race。若 forwarding 测试只能靠手工注入
route params 或绕过 `ServeHTTPChain` 才通过，STOP；它没有覆盖本计划要求的链路。

### Step 4 — 覆盖所有权与错误 id

新增 `TestHTTPActionsAnswerAndDenyRejectAnotherPrimaryAgentsAction`：完整复用
`approval_test.go:178-201` 的双 primary agent DB 夹具，对同一个 other-agent pending
action 分别调用 answer 与 deny。两次都必须 404，最后数据库仍为 pending，answer/error
均为空。answer body 可以是空 answers，因为所有权必须在业务答案生效前拒绝；若实现却在
所有权前返回 400，STOP 并报告这条实际顺序变化。

新增 `TestHTTPActionsAnswerAndDenyRejectUnknownID`：对两个端点分别使用
`missing-action-id`，均断言 404；再用空 id 直接调用 handler，均断言 404。空 id 用
`ParamsKey` 显式写空值，不依赖 router 是否会匹配空段。

**Verify**:

```bash
cd "$(git rev-parse --show-toplevel)"
export BASE="$(git rev-parse HEAD)"
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -count=1 \
  -run 'TestHTTPActionsAnswerAndDenyRejectAnotherPrimaryAgentsAction|TestHTTPActionsAnswerAndDenyRejectUnknownID' -v
```

期望两个 PASS，且没有任何 other-agent action 被写入终态。

### Step 5 — 写真正并发的 answer/deny 胜负测试

新增 `TestConcurrentHTTPActionsAnswerAndDenyHaveOneWinner`：

1. 用 `CreateAsk` 建立一个带 `yes` / `no` 的 pending ask。
2. 建立 `start := make(chan struct{})` 与容量为 2 的 result channel；两个 goroutine
   都先 `<-start`，一个提交 answer `yes`，另一个提交 deny `reason=refused`。
3. `close(start)` 后读取两个 result；不要在 goroutine 里调用 `require` 或 `t.Fatal`。
4. 断言恰好一个 response 为 200，另一个为 400 或 409。若 answer 成功，数据库必须是
   `ActionAnswered` 且答案为 `yes`；若 deny 成功，必须是 `ActionDenied` 且 reason 为
   `refused`。成功方之外的请求不得覆盖该状态或答案。
5. 不加 `time.Sleep`，不循环跑到“碰巧出现竞争”，不为测试新增生产 hook。

**Verify**:

```bash
cd "$(git rev-parse --show-toplevel)"
export BASE="$(git rev-parse HEAD)"
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -race -tags fts5 ./pkg/gateway -count=1 -timeout=60s \
  -run 'TestConcurrentHTTPActionsAnswerAndDenyHaveOneWinner' -v
```

期望 PASS 且无 race 报告。出现两个 200 且答案/拒绝原因不一致、最终状态不属于唯一
成功方、或 goroutine 泄露导致超时，都是 STOP，不得放宽断言。

### Step 6 — 全套验证与范围核对

执行 `## Verification` 的全部命令，再跑：

```bash
cd "$(git rev-parse --show-toplevel)"
export BASE="$(git rev-parse HEAD)"
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
grep -c '^func TestHTTPActionsAnswerSubmitsAskAnswer' pkg/gateway/approval_test.go                                      # 期望 1
grep -c '^func TestHTTPActionsDenyRecordsReason' pkg/gateway/approval_test.go                                           # 期望 1
grep -c '^func TestHTTPActionsAnswerAndDenyThroughRegisteredRoutes' pkg/gateway/approval_test.go                        # 期望 1
grep -c '^func TestHTTPActionsAnswerAndDenyForwardToOwningReplica' pkg/gateway/approval_test.go                         # 期望 1
grep -c '^func TestHTTPActionsAnswerAndDenyRejectAnotherPrimaryAgentsAction' pkg/gateway/approval_test.go                # 期望 1
grep -c '^func TestHTTPActionsAnswerAndDenyRejectUnknownID' pkg/gateway/approval_test.go                                 # 期望 1
grep -c '^func TestConcurrentHTTPActionsAnswerAndDenyHaveOneWinner' pkg/gateway/approval_test.go                         # 期望 1
git diff --exit-code "$BASE" -- pkg/gateway/api_extra.go pkg/gateway/api_extra_test.go pkg/turn/approval.go pkg/state/action_service.go
git diff --name-only "$BASE" -- pkg/
```

**Verify**: 七个计数均为 1；生产及 `api_extra_test.go` 的 diff 为空；最后一条只列
`pkg/gateway/approval_test.go`。若 reviewer 让多个代理共享工作树，只核对自己的 diff，
不回滚他人的文件。

## Test plan

| 测试 | 文件 | 钉住什么 | 类型 |
|---|---|---|---|
| `TestHTTPActionsAnswerSubmitsAskAnswer` | `pkg/gateway/approval_test.go` | 合法 ask answer 经 HTTP 到达 `AnswerAsk`，响应与 DB 都是 answered，答案不丢 | 新增 happy path |
| `TestHTTPActionsDenyRecordsReason` | 同上 | deny 的拒绝状态与 reason 持久化，后续请求不能覆盖第一次决定 | 新增 happy path + 幂等/冲突 |
| `TestHTTPActionsAnswerAndDenyThroughRegisteredRoutes` | 同上 | answer/deny 均由 `AttachExtraRoutes` 的真实 router 分发；误删注册会 404 | 新增路由 characterization |
| `TestHTTPActionsAnswerAndDenyForwardToOwningReplica` | 同上 | 两端点经真实 owner chain forwarding；内部端点 channel 证明不是 entry 本地处理 | 新增 replica 路由 characterization |
| `TestHTTPActionsAnswerAndDenyRejectAnotherPrimaryAgentsAction` | 同上 | 两端点都执行 primary-agent 所有权边界，404 且 pending 不变 | 新增权限回归 |
| `TestHTTPActionsAnswerAndDenyRejectUnknownID` | 同上 | 不存在 id 与空 id 都是 404 | 新增错误路径 |
| `TestConcurrentHTTPActionsAnswerAndDenyHaveOneWinner` | 同上 | 真正并发下只有一个不同决定生效；最终持久化与唯一成功响应一致；`-race` 干净 | 新增竞争回归 |
| 既有 `TestHTTPApproval*` / `TestHTTPPatchApproval*` | 同上 | approve/patch 权限与冲突行为没有被新 helper 或夹具影响 | 既有回归护栏 |

这些是测试补全，不要求人为制造红→绿。若新测试在漂移检查通过的真实基线上失败，
它是在报告缺口；STOP 并交出失败输出，不修改生产代码，也不把断言改宽到无意义。

## Done criteria

- [ ] 七个新测试均存在、通过；并发用例在 `-race` 下通过且没有 sleep 控序。
- [ ] answer 使用真实 `CreateAsk` 并断言 `ActionAnswered`；deny 断言 `ActionDenied` 与 reason。
- [ ] 两个真实路由测试都从 `AttachExtraRoutes` 进入且不手注 route params；owner-forwarding 用内部端点 channel 证明 answer/deny 各到达 owner 一次。
- [ ] 越权覆盖 answer 和 deny，二者均 404 且 other-agent action 保持 pending。
- [ ] 未知 id、空 id 都覆盖；并发不同回答恰好一个 200，最终状态与成功方一致。
- [ ] `gofmt -l cmd pkg third_party plugins` 为空；`CGO_ENABLED=1 go vet -tags fts5 ./...` 静默。
- [ ] `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -count=1` 无新增 FAIL。
- [ ] 相对 `$BASE`，`pkg/` 下只有 `pkg/gateway/approval_test.go` 被本计划修改。
- [ ] 未修改 `api_extra.go`、`api_extra_test.go`，未新增平台分支、定时器或生产防御性兜底。
- [ ] 若非 reviewer 派发，`plans/README.md` 的本计划状态已更新；否则由 reviewer 维护。

## STOP conditions

1. drift 的任一固定内容锚计数不符，或 answer/deny 已经有等价直接测试。
2. 为让测试通过而需要修改 `api_extra.go`、`turn/approval.go` 或 `state/action_service.go`。
3. 真实路由测试需要手注 params、绕过 `AttachExtraRoutes`，或 forwarding 只能靠共享 DB 终态而没有 owner 收到内部请求的直接证据。
4. 并发用例需要 sleep、生产 hook、固定执行先后或重试才能稳定通过。
5. 越权请求不是 404，或 other-agent action 的 pending/answer/error 任一被改变。
6. 新测试暴露真实权限或持久化缺陷；本计划只记录并报告，不把行为修复塞进来。
7. `pkg/gateway` 出现开工基线没有的新 FAIL，或 `-race` 报出这条新路径的 race。
8. 需要修改 `api_extra_test.go` 或另一代理正在处理的文件才能避免冲突。

## Maintenance

- plan 534 拆分 `api_extra.go` 时，七条测试必须原样通过；尤其不能为了降低拆分组装难度而
  改用手工 route params 或移除 owner 内部端点证据。
- 新增 action 类型时，answer 的合法 body 与终态必须同步扩展测试；不要把所有 action
  都当成 shell approval。
- 若以后统一 answer/deny 的 conflict 映射，可把并发输家的 `400 或 409` 收紧为明确的
  409，但那是独立生产行为改动，必须另有测试与说明。
- 审批 handler 若改为完整 router 测试，应保留这里的所有权、未知 id、并发不变量，不能
  只测路由是否注册。
- reviewer 重点检查 goroutine 内是否误用 `require`/`t.Fatal`、是否真的并发，以及最终
  DB 断言是否与唯一成功响应绑定；仅数 HTTP code 不足以证明“只有一边生效”。

## Implementation Status

**VERDICT: APPROVE**（advisor 只派发与复核，2026-12-19；1 轮 REVISE 适配 530 接口）。**已 rebase 后 ff-only 合入 dev `23e77e20`，worktree 与同名分支已删除，未 push**。

- **Worktree/分支**: `.worktrees/exec-532-approval-answer-deny-tests`，分支 `exec-532-approval-answer-deny-tests`，基线 `4d7e1813`；已删除。
- **Commits**: `dee638d5` test(gateway): cover the action answer and deny endpoints end to end + `23e77e20` test(gateway): adapt the forwarding test to ServeHTTPChain's error return（仅 `pkg/gateway/approval_test.go`，+318）。
- **评审亲跑**: gofmt 空、vet 静默；聚焦 `-race` 三测试 ok（1.846s）；全包 `pkg/gateway` 仅 3 条基线既有 `TestParseSlashCommand*` 失败。偏差：plan 530 合入后 `ServeHTTPChain` 返回 `(http.Handler, error)`，转发测试调用点按新签名断言 error 为 nil（唯一改动，已由 executor 完成）。
