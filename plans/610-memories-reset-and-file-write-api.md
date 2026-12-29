# Plan 610: 修复记忆 reset 的 session 参数与诱导 all 的报错、写文件接口的中文转义上限与尾随 JSON、resetMemories 类型收口

- **Generated and delivered by**: qoqo/DeepSeek-Flash@max
- **Review rounds**: 1
- **Last review conclusion**: APPROVE

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving on. If
> anything in the "STOP conditions" section occurs, stop and report — do not
> improvise. 不改 `plans/README.md`，不改本计划文件（状态由 reviewer 维护）。本计划覆盖发现编号 **F15、F16**。
>
> **Drift check (run first)**:
> `git status --porcelain -- pkg/gateway/memories_api.go pkg/gateway/memories_api_test.go frontend/src/lib/api.ts frontend/src/lib/api.test.ts`
> 在从 `7d193fea` 切出的干净 worktree 里应为**空输出**。对照 `Current state` 逐段核对 `handleMemoriesReset`、`handleMemoriesFileWrite`、`resetMemories` 三处的逐字摘录以及 `frontend/src/lib/api.test.ts` 的文件尾锚点（允许行号移动，以及**别的计划**在 `handleMemoriesSettings`/`writeMemoriesSettings`（计划 620 之后）与 `api.ts` 的 `memorySettings`/`updateMemorySettings`/`memoryFilesList`（计划 626）里的改动带来的行号/非目标段变化——本计划不动那些段）。本计划要改的摘录与 `Current state` 内容不符 → `STOP 1`。

## Status

- **Priority**: P0
- **Effort**: M
- **Risk**: LOW（改的是两个 HTTP handler 的参数读取/上限/尾随检查与一个前端封装的参数类型；不动状态库结构、不动 SQL、不动落盘内容格式）
- **Depends on**: none
- **Category**: bug
- **Planned at**: commit `7d193fea`（dev，2026-12-28；基线树为 Wave 1 公共基线 `/private/tmp/memory-plans-gen/base/w1-src`）

## Owner decisions

本批定死的契约选择（逐字执行，不给执行器留二选一）：

1. **F15 两条 400 文案逐字定稿**（纯文本、无 JSON 花括号、绝不出现 `all` 引导、点明缺的参数名让调用方能自纠）：
   - `scope == "session"` 且解析出的 `session_id` 为空 → `session memory reset requires session_id (query parameter or session_id body field)`
   - `session_id` 非空但 `sessionProjectKey` 为空（会话没绑项目 / 不属于本 agent）→ `this session has no project memory scope to reset; specify scope=project with project_id or scope=global`
2. **`session_id` 两种传法都收**：query `?session_id=` 优先，为空时取 body 的 `session_id` 字段（新增 body 字段；body 仍 `DisallowUnknownFields`）。
3. **半清态如实报告逐字格式串**：`memory store rows were reset but file cleanup failed: %w`（`fmt.Errorf` 包装，handler 原样把 `err.Error()` 回 500）。顺序保持「先 store 后文件」，**不**改成先文件后 store。
4. **F16 线缆预算**：`limit := int64(6*memory.MemoryFileMaxBytes + (1 << 16))`，改用 `http.MaxBytesReader(w, r.Body, limit)`；超线缆预算回 413 `request body too large`（`http.MaxBytesError` 判定）；解码后内容超 2 MiB 仍按既有 413 `content exceeds the 2 MiB write limit` 不变；尾随 JSON 回 400 `trailing JSON content`（与同文件 `handleMemoriesSettings` 文案逐字一致）。
5. **`resetMemories` 签名最终方案（628 前后都能过 `vue-tsc`）**：参数写成**可选的判别联合**，无参调用在发出任何 HTTP 请求之前同步返回 rejected Promise，错误文本逐字 `memory reset requires an explicit scope`；三类 scope 各发各自 body（见 Step 4 的逐字代码）。这样 628（删掉 Web 设置页那个按钮）在 610 之后执行时 `MemorySwitchesTab.vue` 的无参调用仍能编译；610 在 628 之后执行时无参分支仍在，同样能编译。
6. **分工（写在 Maintenance notes 同步）**：Web 设置页 `MemorySwitchesTab.vue` 里那个「重置记忆」错误按钮由后续计划 **628** 按 owner 裁决直接移除——**本计划不改 `MemorySwitchesTab.vue`**，也不改它的测试。
7. **主控裁决（2026-12-28，送冷读前）**：`frontend/src/lib/api.test.ts` 加入本计划的固定 In scope（主控已更新 `plans.json` 并核过与其余 28 份计划零冲突），由本计划在 Step 1 追加 3 条契约单测钉住 `resetMemories`：① 无参调用 → rejected Promise（错误文本逐字 `memory reset requires an explicit scope`）且**不发任何 HTTP 请求**；② `{ scope: 'session', sessionId: 's-1' }` → `POST /api/memories/reset` 的线缆 body 逐字 `{ scope: 'session', session_id: 's-1' }`（不带 `project_id`）；③ `project`/`global`/`all` 三种 scope 的线缆 body 分别是 `{ scope: 'project', project_id: 'prj_1' }`、`{ scope: 'global' }`、`{ scope: 'all' }`。测试用 `axios.defaults.adapter` 记录真正发出的请求（与文件里 `concurrent reads` 那段同一手法），断言在**线缆 JSON** 上而不是在 stub 的方法上。

## Why this matters

- **F15**：今天任何不带 `?session_id=` 的空体 reset（前端 `resetMemories()` 无参就是发 `{}`）都被 400 拒掉，而错误文案主动写着 `use {"scope":"all"}`——一个只想「清掉本会话在项目里的记忆」的 agent 被后端指去**清空整个 agent 的全部记忆**（global 根 + 所有 project 根）。同时 body 传 `session_id` 会被 `DisallowUnknownFields` 拒掉，调用方连正确的写法都没有。就算 `session_id` 给对了，只要有项目记忆，`clearScope` 的「先删库行、再删文件」在文件这半失败时只回一个裸 I/O 错误，调用方看不出库里的行已经被删掉了。
- **F16**：`PUT /memories/file` 把 2 MiB 的内容上限错加在**编码后的 JSON 线缆字节**上，中文（被转义成 `\uXXXX`）在 1.2 MB 时就被 `unexpected EOF` 拒掉，而同一时刻按解码后长度是合法的；再叠一个「只解一个 JSON 文档、尾随内容静默吞掉」的缺口，`{"content":"first"}{"content":"second"}` 会 200 而只落盘 `first`。修好之后：中文按 2 MiB 真实内容算、多余文档被明确拒绝、回显的 `path` 与实际落盘路径同一种拼写。

## Root cause and evidence

全部在基线树（`/private/tmp/memory-plans-gen/base/w1-src`，commit `7d193fea`）实跑复现，日志见本节。

### F15：`scope=session` 的默认空体 + 无 query `session_id` → 必 400，文案诱导 `{"scope":"all"}`；`clearScope` 先删库后清文件

因果链：

1. `frontend/src/lib/api.ts:4151-4158` 的旧 `resetMemories(body?)` 在无 `scope` 时把 body 发成 `{}`（`{ scope?: string; project_id?: string } | Record<string, never>` 兜底分支），注释还写着「An absent body keeps the endpoint's default (the calling session's project)」——按 `Current state` 的代码，这个默认值后端是拿不到会话的。
2. `pkg/gateway/memories_api.go:127-130` 空 `Scope` 默认成 `"session"`。
3. `pkg/gateway/memories_api.go:144` 只从 `r.URL.Query().Get("session_id")` 取会话 id；body struct（`:110-113`）只有 `Scope`/`ProjectID`，且 `:121` 开了 `DisallowUnknownFields`——body 里想传 `session_id` 会被拒。
4. 没有 query `session_id` 时 `sid == ""` → `s.sessionProjectKey(r.Context(), "")`（`pkg/gateway/server.go:590-595` → `projectKeyForSession` `:610-616`，查不到项目）返回 `""` → `:147` 回 400 ``this session has no project to reset; use {"scope":"all"}``。
5. 这条文案把调用方推去 `:154-173` 的 `"all"` 分支：`s.MemoryStore.Reset`（清全 agent 的行）+ `memory.Clear(global)` + `roots.ListProjectScopes()` 遍历清全部 project 根。**一个参数缺失被答成「那你清空全部吧」。**
6. `clearScope`（`:131-136`）先 `s.MemoryStore.ResetScope` 提交 SQLite 删除，再 `memory.Clear(roots.Scope(target))` 删磁盘；后半失败时 handler 只回 `err.Error()` 的 500，DB 行已经删掉（`pkg/memory/control.go:16-20` 对 symlink 根会拒绝清理）。
7. `"all"` 分支的 `memory.Clear`（`:159-173`）是同一模式：`Reset` 已提交后，文件这半失败也回裸错误。

基线树实跑（探针测试，结果摘录）：

```
PROBE F15 empty-body: status=400 body="this session has no project to reset; use {\"scope\":\"all\"}\n"
PROBE F15 body-session-id: status=400 body="json: unknown field \"session_id\"\n"
```

（探针同时确认：给 project 记忆根换成 symlink 后 `{"scope":"project","project_id":...}` 回 500 且 body 是 `memory.Clear` 的裸错误 `refusing to clear symlinked memories root ...`，而库里的行已被 `ResetScope` 删掉；Step 1 的新测试把这一条钉成回归断言。）

### F16：`PUT /memories/file` 的 2 MiB 错加在 JSON 线缆字节上，尾随 JSON 被静默吞掉，回显路径未清理

因果链：

1. `pkg/gateway/memories_api.go:388` `json.NewDecoder(io.LimitReader(r.Body, memory.MemoryFileMaxBytes+(1<<16))).Decode(&body)`：限的是**编码后**字节（`2<<20 + 64 KiB = 2,162,688`，`pkg/memory/files.go:41` `MemoryFileMaxBytes = 2 << 20`）。
2. JSON 字符串转义的最坏比例是 6:1：`\u4e2d` 用 6 个 ASCII 字节表达 3 字节 UTF-8；ASCII 被转义时 6 字节表达 1 字节。40 万个汉字（`\u4e2d` × 400,000）解码后 1,200,000 字节——远小于 2 MiB（`pkg/memory/files.go:418` 的写上限放行）——但 JSON 线缆 2,400,014 字节 > 2,162,688，`Decode` 读到被截断的 JSON → `unexpected EOF` → 400。
3. 只 `Decode` 一次，没有第二次 `Decode` 的 `io.EOF` 尾随检查；同文件 `handleMemoriesSettings:38-41` 有这道检查。
4. `:404` 回显 `"path": filepath.ToSlash(rel)`，`rel` 只是 `strings.TrimSpace` 后的 query 原文，而真正落盘路径被 `resolveMemoryFilePath` 归一过（`notes//echo.md` 写到 `notes/echo.md`）。

基线树实跑（探针测试，结果摘录）：

```
PROBE F16 encoded-bytes=2400014 decoded-bytes=1200000
PROBE F16 chinese: status=400 body="unexpected EOF\n"
PROBE F16 trailing: status=200 body="{\"ok\":true,\"path\":\"notes/two.md\"}\n"
PROBE F16 trailing landed content="first"
PROBE echo raw="notes//echo.md" status=200 body="{\"ok\":true,\"path\":\"notes//echo.md\"}\n"
PROBE echo raw="notes/./echo2.md" status=200 body="{\"ok\":true,\"path\":\"notes/./echo2.md\"}\n"
```

## Current state

全部摘录来自基线树（`7d193fea`）。`pkg/gateway/memories_api.go` 是 `/api/memories/*` 的 handler 层，`pkg/gateway/memories_api_test.go` 是它的端到端单测（httptest + 真 sqlite 状态库），`frontend/src/lib/api.ts` 是 Web 端唯一 HTTP 封装。

- `pkg/gateway/memories_api.go` import 块（`:3-15`）：

```go
import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strings"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/memory"
)
```

- `handleMemoriesReset` 的 doc comment（`:88-95`）逐字：

```go
// handleMemoriesReset is the one endpoint every memory clear goes through
// (decision D10). The request body names the scope: {"scope": "session"} (the
// default an empty body keeps answering) clears the calling session's
// project, "all" wipes every scope of the calling primary agent, "global"
// clears the agent's cross-project memory, and "project" clears one
// registered project (project_id required). Store rows and files are cleared
// as a pair — either alone leaves the half-cleared state the other half
// remembers.
```

- 同一 handler 内要改的三段（`:110-113`、`:131-136`、`:138-153`）：

```go
	var body struct {
		Scope     string `json:"scope"`
		ProjectID string `json:"project_id"`
	}
```

```go
	clearScope := func(target memory.Scope) error {
		if err := s.MemoryStore.ResetScope(r.Context(), target); err != nil {
			return err
		}
		return memory.Clear(roots.Scope(target))
	}
```

```go
	case "session":
		// The session scope clears the memory of the conversation that asked,
		// which is its own project's scope. The gateway process has no launch
		// project of its own, so the key is resolved from the named session's
		// project (session_id, the gateway's usual caller-supplied parameter),
		// never from the base runner.
		sid := strings.TrimSpace(r.URL.Query().Get("session_id"))
		key := s.sessionProjectKey(r.Context(), sid)
		if key == "" {
			http.Error(w, `this session has no project to reset; use {"scope":"all"}`, http.StatusBadRequest)
			return
		}
```

- `"all"` 分支的文件清理段（`:154-173`）：

```go
	case "all":
		if err := s.MemoryStore.Reset(r.Context()); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if err := memory.Clear(roots.Scope(memory.GlobalScope())); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		scopes, err := roots.ListProjectScopes()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		for _, projectScope := range scopes {
			if err := memory.Clear(roots.Scope(projectScope)); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
		}
```

- `handleMemoriesFileWrite` 的 body 读取与回显（`:376-406`，此处只摘要改的两段）：

```go
	var body struct {
		Content string `json:"content"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, memory.MemoryFileMaxBytes+(1<<16))).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if len(body.Content) > memory.MemoryFileMaxBytes {
		http.Error(w, "content exceeds the 2 MiB write limit", http.StatusRequestEntityTooLarge)
		return
	}
```

```go
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok":   true,
		"path": filepath.ToSlash(rel),
	})
```

- 同文件里做样板的一段（**不改**，只对照风格）：`handleMemoriesSettings` 的尾随 JSON 检查 `:38-42`：

```go
		var trailing any
		if err := decoder.Decode(&trailing); err != io.EOF {
			http.Error(w, "trailing JSON content", http.StatusBadRequest)
			return
		}
```

- `pkg/gateway/memories_api_test.go` 的现成夹具（照抄它们，不要另建 fixture）：

  - `:164` `func memoriesFilesServer(t *testing.T) (*Server, memory.Root, memory.Root, string)`：真 sqlite `state.OpenStateForTest` + `memory.NewStore(db, "main")` + `Runner{Deps: &run.Deps{Home: home, WorkspaceRoot: filepath.Join(home, "workspace"), ProjectKey: "-Test-memfiles"}}`，返回 `(server, globalRoot, projectRoot, project.ID)`；`projectRoot` 是 `roots.Scope(memory.Scope{Kind: memory.ScopeProject, Key: "-Test-memfiles"})`。
  - `:193` `func writeMemoryFile(t *testing.T, root memory.Root, rel string, content string, modTime time.Time) string`
  - `:211` `func memoriesFileGet(t *testing.T, s *Server, path string) *httptest.ResponseRecorder`
  - `:218` `func memoriesFilePut(t *testing.T, s *Server, path, body string) *httptest.ResponseRecorder`
  - `:43` `TestMemoriesResetClearsStoreAndFiles`：`projects.Create(ctx, state.CreateProjectInput{Name: "memreset", Root: projectRoot})` + `state.NewSessionStore(db, "main").Ensure(ctx, "s-mem", "s-mem")` + `projects.BindSession(ctx, "s-mem", project.ID)`；随后 `key := state.ProjectKeyForRoot(projectRoot)`，记忆根用 `roots.Scope(memory.Scope{Kind: memory.ScopeProject, Key: key})` 算（**会话 scope 的 key 是 `state.ProjectKeyForRoot(project.Root)` 派生出来的**，不是项目自己存的 `ProjectKey`，见 `pkg/gateway/server.go:610-616`）。新测试照这个口径建会话，才能和 handler 算到同一个目录。
  - `:436` `TestMemoriesResetGlobalAndProjectScopes`：`reset := func(body string) ...` 的写法 + 「Malformed asks are refused, not guessed」那段。
  - 文件末尾 `:527` `TestMemoriesFileWriteRefusesMalformedNoteName` 的最后两行（Step 1 的追加锚点）：

```go
	require.Contains(t, rr.Body.String(), "path must stay inside the memory root")
	require.NoFileExists(t, filepath.Join(global.MemoryRoot, "extensions", "ad_hoc", "notes", "my-note.md"))
}
```

  - 现有 `^func TestMemories` 共 **14** 个；测试文件已 import `context`、`encoding/json`、`net/http`、`net/http/httptest`、`os`、`path/filepath`、`strings`、`testing`、`time`、`appcfg`、`memory`、`process`、`run`、`state`、`testkit`、`require`——Step 1 的新测试只用这些，**不加 import**。

- `pkg/gateway/memories_api.go` 相关的上游契约（只读了解，不改）：

  - `pkg/memory/files.go:41` `MemoryFileMaxBytes = 2 << 20`；`:417-420` `FileService.Write` 对 `len(content) > MemoryFileMaxBytes` 回 `ErrMemoryFileWriteTooLarge`；`:180-197` `resolveMemoryFilePath` 归一化路径。
  - `pkg/memory/control.go:54` `func Clear(root Root) error`；`:16-20` 对 symlink 根回 `refusing to clear symlinked memories root %s`。
  - `pkg/gateway/api_routes.go:59` `api.Post("/memories/reset", s.handleMemoriesReset)`。

- `frontend/src/lib/api.ts`（`:4151-4158`）的 `resetMemories` 逐字：

```ts
  resetMemories(body?: { scope?: 'session' | 'all' | 'global' | 'project'; projectId?: string }) {
    // An absent body keeps the endpoint's default (the calling session's
    // project); the memory pages name their scope explicitly.
    return postJson<{ ok: boolean; scope?: string }, { scope?: string; project_id?: string } | Record<string, never>>(
      '/memories/reset',
      body && body.projectId ? { scope: body.scope, project_id: body.projectId } : body?.scope ? { scope: body.scope } : {},
    )
  },
```

  - `postJson`（`:2987-2989`）：`function postJson<TResponse, TBody>(url: string, body: TBody) { return api.post<TResponse>(url, toSnakeCase(body)).then((res) => res.data) }`——`toSnakeCase`（`src/lib/case.ts:18`，`snakecase-keys`）把 `sessionId` 与已经下划线写的 `session_id` 都映射成 `session_id`（已实跑核对）。
  - 全仓生产调用方只有 3 处：`frontend/src/components/settings/MemorySwitchesTab.vue:56` `await forebrainApi.resetMemories()`（**无参**，该按钮由计划 628 移除，本计划不动这个文件）、`frontend/src/components/project/ProjectMemory.vue:184` `forebrainApi.resetMemories({ scope: 'project', projectId: props.projectId })`、`frontend/src/views/MemoriesView.vue:164` `forebrainApi.resetMemories({ scope: 'global' })`。后两处天然满足新类型，**不改**。
  - 现有测试：`frontend/src/views/MemoriesView.test.ts:148` 断言 `toHaveBeenCalledWith({ scope: 'global' })`；`frontend/src/components/settings/MemorySwitchesTab.test.ts:34,95,100` 用 `vi.spyOn(forebrainApi, 'resetMemories').mockResolvedValue({ ok: true })` 后断言 `toHaveBeenCalled()`；`ProjectMemory.test.ts` 不断言调用参数。三处都不改。

- `frontend/src/lib/api.test.ts`（主控裁决后加入 In scope；本计划只在文件末尾追加一个 `describe`，**不改**任何既有 describe）：

  - 头部 import 逐字（`:1-4`）：`import axios, { type InternalAxiosRequestConfig } from 'axios'`、`import { afterEach, describe, expect, it, vi } from 'vitest'`、`import { forebrainApi, __apiClient, getErrorMessage } from './api'`——新 `describe` 只用这些已 import 的符号，**不加 import**。
  - 规模：`grep -c '^describe(' frontend/src/lib/api.test.ts` → **12**；`grep -c '^  it(' frontend/src/lib/api.test.ts` → **41**（实测 `pnpm exec vitest run src/lib/api.test.ts` → 41 passed）。全文件**没有** `resetMemories` / `memories/reset` 字样（`grep -c 'resetMemories\|memories/reset'` → **0**）。
  - 两种现成 mock 手法：① 方法 spy——`vi.spyOn(__apiClient, 'post').mockResolvedValueOnce({ data: ... })` 后 `expect(post).toHaveBeenCalledWith('/agents/primary/switch', { agent_id: 'review' })`（`.test.ts:26-34` 一带）；② **传输层 adapter**——`axios.defaults.adapter = async (config) => ({ data: ..., status: 200, statusText: 'OK', headers: {}, config })` 记录真正发出的请求（`side questions` 段 `:754` 起、`concurrent reads` 段 `:782` 起的 `transport(answer)` helper + `afterEach(() => { axios.defaults.adapter = original; vi.restoreAllMocks() })`）。新测试用第 ② 种：它捕获到的 `config.data` 是 axios 序列化后的**线缆 JSON 字符串**（实测断言可用：`config.baseURL === '/api'`、`config.url === '/memories/reset'`、`config.method` 小写 `post`、`config.data` 形如 `{"scope":"session","session_id":"s-1"}`）。
  - 文件尾锚点（新 `describe` 追加在这一段之后；这三行在文件里**唯一**）：

```ts
    expect(sent).toHaveLength(2)
  })
})
```

- 项目约定：Go 侧 `gofmt` 干净是硬要求；Conventional Commits + `git commit -s`（DCO）+ footer `Executed-by: <UI footer 模型显示名>@<effort>`（须过 `scripts/check-commit-message.sh`）；Gateway API 错误文本一律英文短句、无中点 `·`；注释用英文（沿用文件风格）；路径比较一律 `filepath.ToSlash` / `filepath.FromSlash`，保证 Windows/macOS/Linux 语义一致。

## Commands you will need

设 `WT` 为派发方给你的 worktree 根（如 `.worktrees/plan-610`），`MAIN_CHECKOUT` 为主检出路径（派发方告知；命令里不要写死 `/Users/...`）。

```bash
# worktree 准备（只在缺件时做一次）：Go 侧 go:embed 要 pkg/gateway/dist，third_party 是软链，前端 node_modules 是 gitignored
cd "$WT"
cp -R "$MAIN_CHECKOUT/pkg/gateway/dist/." pkg/gateway/dist/    # 覆盖 .gitkeep，补齐真实构建产物（缺它 ./pkg/architecture 的 TestWebBuildLoadsNoExternalAsset 会红）
for n in libtokenizers pdfium; do [ -e "third_party/$n" ] || ln -sfn "$MAIN_CHECKOUT/third_party/$n" "third_party/$n"; done
ln -sfn "$MAIN_CHECKOUT/frontend/node_modules" frontend/node_modules
ln -sfn "$MAIN_CHECKOUT/ai-elements-vue/packages/elements/node_modules" ai-elements-vue/packages/elements/node_modules
ln -sfn "$MAIN_CHECKOUT/ai-elements-vue/packages/shadcn-vue/node_modules" ai-elements-vue/packages/shadcn-vue/node_modules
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
| gofmt | `gofmt -l pkg/gateway/memories_api.go pkg/gateway/memories_api_test.go` | 无输出（exit 0） |
| vet | `cd "$TREE" && go_env go vet -tags fts5 ./pkg/gateway` | exit 0，无输出 |
| 焦点测试（F15 reset） | 下方代码块 A 的命令 | exit 0；`grep -c '^--- PASS:'` 恰等于 7，`! grep -q 'no tests to run'` |
| 焦点测试（F16 write） | 下方代码块 B 的命令 | exit 0；`grep -c '^--- PASS:'` 恰等于 3，`! grep -q 'no tests to run'` |
| 本计划全部记忆用例 | 下方代码块 C 的命令 | exit 0；`grep -c '^--- PASS:'` 恰等于 21，`grep -c '^--- FAIL:'` 为 0，`! grep -q 'no tests to run'` |
| 归属包回归 | `cd "$TREE" && go_env go test -tags fts5 ./pkg/gateway -count=1` | `ok`（实跑约 32–35s，单条 < 3 分钟） |
| 架构门禁 | `cd "$TREE" && go_env go test -tags fts5 ./pkg/architecture -count=1` | `ok`（约 8s） |
| 前端类型检查 | `cd "$TREE/frontend" && pnpm exec vue-tsc --noEmit --incremental false`（**必须带 `--incremental false`**：`frontend/tsconfig*.tsbuildinfo` 是 git 跟踪文件，不带会把它们写脏） | exit 0，输出里 `grep -c 'error TS'` 为 0 |
| 前端组件回归 | `cd "$TREE/frontend" && pnpm exec vitest run src/views/MemoriesView.test.ts src/components/project/ProjectMemory.test.ts src/components/settings/MemorySwitchesTab.test.ts` | 3 个测试文件全绿（16 个用例） |
| api 单测（本计划新增 3 条） | `cd "$TREE/frontend" && pnpm exec vitest run src/lib/api.test.ts` | `Test Files 1 passed (1)`、`Tests 44 passed (44)`（既有 41 + 本计划新增 3） |

```bash
# A：F15 reset 焦点（7 个用例）
cd "$TREE" && go_env go test -tags fts5 ./pkg/gateway -count=1 -v \
  -run '^TestMemoriesResetSessionScopeNeedsSessionID$|^TestMemoriesResetSessionWithoutProjectNamesScope$|^TestMemoriesResetAllScopeWipesEveryScope$|^TestMemoriesResetReportsHalfClearedOnFileFailure$|^TestMemoriesResetClearsStoreAndFiles$|^TestMemoriesResetGlobalAndProjectScopes$|^TestMemoriesResetRequiresStoreAndLeavesFilesUntouched$' \
  > /tmp/plan610-reset.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/plan610-reset.log; grep -c '^--- FAIL:' /tmp/plan610-reset.log; ! grep -q 'no tests to run' /tmp/plan610-reset.log

# B：F16 写文件焦点（3 个用例）
cd "$TREE" && go_env go test -tags fts5 ./pkg/gateway -count=1 -v \
  -run '^TestMemoriesFileWriteAcceptsEscapedNonASCIIContent$|^TestMemoriesFileWriteRefusesTrailingJSON$|^TestMemoriesFileWriteEchoesCleanedPath$' \
  > /tmp/plan610-write.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/plan610-write.log; ! grep -q 'no tests to run' /tmp/plan610-write.log

# C：本计划全部记忆用例（21 个）
cd "$TREE" && go_env go test -tags fts5 ./pkg/gateway -count=1 -v -run '^TestMemories' \
  > /tmp/plan610-memories.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/plan610-memories.log; grep -c '^--- FAIL:' /tmp/plan610-memories.log; ! grep -q 'no tests to run' /tmp/plan610-memories.log
```

## Scope

**In scope**（只许修改这四个文件）：

- `pkg/gateway/memories_api.go`
- `pkg/gateway/memories_api_test.go`
- `frontend/src/lib/api.ts`
- `frontend/src/lib/api.test.ts`（只在文件末尾追加一个 `describe('memory reset requests', ...)`，**不改**现有任何 describe；主控裁决 2026-12-28 加入）

**Out of scope**（不要碰，哪怕看起来相关）：

- `plans/README.md` 与本计划文件（状态由 reviewer 维护）。
- `pkg/gateway/memories_api.go` 的 `handleMemoriesSettings` 与 `writeMemoriesSettings`：**计划 620 之后会改这里**，本计划一个字都不动（也不要顺手给 settings 加 `session_id`）。
- `frontend/src/lib/api.ts` 的 `memorySettings` / `updateMemorySettings` / `memoryFilesList`：**计划 626 会删这三个死封装**，本计划只改 `resetMemories` 方法与它自己的注释，不碰那三个方法。
- `frontend/src/components/settings/MemorySwitchesTab.vue` 与 `MemorySwitchesTab.test.ts`（那个错误按钮由计划 628 移除）；`frontend/src/components/project/ProjectMemory.vue`、`frontend/src/views/MemoriesView.vue`（现有调用天然满足新类型）；`frontend/src/lib/api.test.ts` 里**既有**的 12 个 describe 与 41 条用例（只许在文件末尾追加新 describe）。
- `pkg/memory/**`（`FileService.Write`、`Clear`、`MemoryFileMaxBytes` 一律不改）、`pkg/gateway/files_write.go` 等其它 handler、任何状态库 schema/SQL。

## Git workflow

在派发方提供的 worktree（形如 `.worktrees/plan-610`）内工作，**不要自己创建 worktree**。按逻辑单元提交（Conventional Commits，例如 `fix(memory): require session_id on session reset and budget escaped file writes`），提交用 `git commit -s`（DCO）并带 footer `Executed-by: <你的 UI footer 模型显示名>@<effort>`（必须能过 `scripts/check-commit-message.sh`）。**永不 push、永不 merge 到用户分支**。本计划不涉及 SQL 字面量，**不需要**再生 `pkg/architecture/testdata/sqlite_sql_snapshot.json`。

## Steps

### Step 0: 核实基线与漂移检查（不改代码）

```bash
cd "$WT"
git status --porcelain -- pkg/gateway/memories_api.go pkg/gateway/memories_api_test.go frontend/src/lib/api.ts frontend/src/lib/api.test.ts
grep -c 'func (s \*Server) handleMemoriesReset' pkg/gateway/memories_api.go
grep -c 'func (s \*Server) handleMemoriesFileWrite' pkg/gateway/memories_api.go
grep -n 'use {"scope":"all"}' pkg/gateway/memories_api.go
grep -n 'io.LimitReader(r.Body, memory.MemoryFileMaxBytes' pkg/gateway/memories_api.go
grep -c '^func TestMemories' pkg/gateway/memories_api_test.go
grep -n 'resetMemories(body?:' frontend/src/lib/api.ts
grep -rn 'forebrainApi.resetMemories(' frontend/src --include=*.vue
grep -c '^describe(' frontend/src/lib/api.test.ts
grep -c '^  it(' frontend/src/lib/api.test.ts
grep -c 'resetMemories\|memories/reset\|memory reset requests' frontend/src/lib/api.test.ts
```

在干净 worktree 上的实跑期望（作者在基线树核过）：

- 第一条：空输出（若你的 worktree 里有 620/626 的改动，只允许 `git status` 里出现本清单文件，且本计划要改的段落摘录仍与 `Current state` 一致）。
- 两条 `grep -c`：各 **1**。
- `grep -n 'use {"scope":"all"}'`：**1 行**（基线是 `:147`，内容必须是 ``http.Error(w, `this session has no project to reset; use {"scope":"all"}`, http.StatusBadRequest)``）。
- `grep -n 'io.LimitReader(r.Body, memory.MemoryFileMaxBytes'`：**1 行**（基线是 `:388`，含 `(1<<16)`）。
- `grep -c '^func TestMemories'`：**14**。
- `grep -n 'resetMemories(body?:'`：**1 行**（基线是 `api.ts:4151`）。
- `grep -rn 'forebrainApi.resetMemories(' frontend/src --include=*.vue`：**3 行**（`MemorySwitchesTab.vue:56` 无参 / `ProjectMemory.vue:184` project / `MemoriesView.vue:164` global）。
- `grep -c '^describe('`：**12**；`grep -c '^  it('`：**41**（两者说明 `api.test.ts` 还没有本计划的新 describe）；`grep -c 'resetMemories\|memories/reset\|memory reset requests'`：**0**。若已被改过 → 说明别的计划动过它，**STOP 1**。

任何一条与上面不符（内容不符，不是行号移动）→ `STOP 1`。

### Step 1: 新增回归测试（此步不改生产代码，必须先红）

本步只有测试块，共 **3 个 EDIT 块**，按顺序：

1. `pkg/gateway/memories_api_test.go`：锚在 `TestMemoriesFileWriteRefusesMalformedNoteName` 的结尾，追加 4 个 reset 用例（F15）；
2. `pkg/gateway/memories_api_test.go`：锚在第 1 块新追加的最后一个用例结尾，追加 3 个写文件用例（F16）；
3. `frontend/src/lib/api.test.ts`：锚在文件末尾 `concurrent reads` 那个 describe 的结尾，追加 `describe('memory reset requests', ...)` 3 条契约单测（钉住 `resetMemories` 的无参拒绝 / session body / project·global·all body）。

**本步只加测试，验证预期失败**；本步结束后累计补丁块数 = **K_red = 3**（`python3 /tmp/memory-plans-gen/replay.py --plan <本计划> --tree <副本> --upto-block 3` 机械验证：恰好只回放这 3 个测试块，不含任何生产块）。注意第 3 块在修 `api.ts`（Step 4）之前**一直红**，Step 1/2/3 的红态里它都在，Step 4 才转绿。

<!-- EDIT pkg/gateway/memories_api_test.go -->
Find:
```go
	require.Contains(t, rr.Body.String(), "path must stay inside the memory root")
	require.NoFileExists(t, filepath.Join(global.MemoryRoot, "extensions", "ad_hoc", "notes", "my-note.md"))
}
```
Replace:
```go
	require.Contains(t, rr.Body.String(), "path must stay inside the memory root")
	require.NoFileExists(t, filepath.Join(global.MemoryRoot, "extensions", "ad_hoc", "notes", "my-note.md"))
}

// F15 (plan 610): a session-scoped reset names its session, in the query
// parameter the gateway has always taken or in the body field the endpoint
// now accepts, and a reset that names no session is refused with a message
// saying which parameter is missing — never one that points the caller at the
// wider all-scope wipe.
func TestMemoriesResetSessionScopeNeedsSessionID(t *testing.T) {
	s, globalRoot, _, _ := memoriesFilesServer(t)
	ctx := context.Background()
	sessionRoot := t.TempDir()
	project, err := s.Projects.Create(ctx, state.CreateProjectInput{Name: "memreset", Root: sessionRoot})
	require.NoError(t, err)
	require.NoError(t, state.NewSessionStore(s.MemoryStore.DB, "main").Ensure(ctx, "s-mem", "s-mem"))
	require.NoError(t, s.Projects.BindSession(ctx, "s-mem", project.ID))
	roots, err := memory.ResolveRootsForAgent(s.Runner.StateRoot())
	require.NoError(t, err)
	sessionScope := roots.Scope(memory.Scope{Kind: memory.ScopeProject, Key: state.ProjectKeyForRoot(sessionRoot)})

	reset := func(target, body string) *httptest.ResponseRecorder {
		rr := httptest.NewRecorder()
		s.handleMemoriesReset(rr, httptest.NewRequest(http.MethodPost, target, strings.NewReader(body)))
		return rr
	}

	// No session named at all: an empty body, an empty object, or a bare
	// session scope all get the same refusal, and it names the parameter that
	// is missing without offering the all-scope wipe as the way out.
	const needsSession = "session memory reset requires session_id (query parameter or session_id body field)"
	for _, body := range []string{"", "{}", `{"scope":"session"}`} {
		rr := reset("/api/memories/reset", body)
		require.Equal(t, http.StatusBadRequest, rr.Code, body)
		require.Equal(t, needsSession, strings.TrimSpace(rr.Body.String()), body)
		require.NotContains(t, rr.Body.String(), "all")
		require.NotContains(t, rr.Body.String(), "{")
	}

	// The body stays strict JSON: an unknown field is refused, not ignored.
	rr := reset("/api/memories/reset", `{"scope":"session","session_id":"s-mem","extra":1}`)
	require.Equal(t, http.StatusBadRequest, rr.Code, rr.Body.String())
	require.Contains(t, rr.Body.String(), `unknown field "extra"`)

	// The body field names the session and clears that session's own project
	// scope, leaving the agent's global memory alone.
	writeMemoryFile(t, sessionScope, "MEMORY.md", "# session", time.Time{})
	writeMemoryFile(t, globalRoot, "MEMORY.md", "# global", time.Time{})
	rr = reset("/api/memories/reset", `{"scope":"session","session_id":"s-mem"}`)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	require.Contains(t, rr.Body.String(), `"scope":"session"`)
	entries, err := os.ReadDir(sessionScope.MemoryRoot)
	require.NoError(t, err)
	require.Empty(t, entries)
	require.FileExists(t, filepath.Join(globalRoot.MemoryRoot, "MEMORY.md"))

	// The query parameter the endpoint has always taken still names it too.
	writeMemoryFile(t, sessionScope, "MEMORY.md", "# session again", time.Time{})
	rr = reset("/api/memories/reset?session_id=s-mem", "")
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	entries, err = os.ReadDir(sessionScope.MemoryRoot)
	require.NoError(t, err)
	require.Empty(t, entries)
	require.FileExists(t, filepath.Join(globalRoot.MemoryRoot, "MEMORY.md"))
}

// A session that carries no project — bound to none, or unknown to this agent —
// has nothing to reset in the session scope, and the refusal names the scopes
// that can be asked for instead, never the all-scope wipe.
func TestMemoriesResetSessionWithoutProjectNamesScope(t *testing.T) {
	s, _, _, _ := memoriesFilesServer(t)
	ctx := context.Background()
	require.NoError(t, state.NewSessionStore(s.MemoryStore.DB, "main").Ensure(ctx, "s-orphan", "s-orphan"))
	const noProject = "this session has no project memory scope to reset; specify scope=project with project_id or scope=global"
	for _, ask := range []struct{ target, body string }{
		{"/api/memories/reset?session_id=s-orphan", ""},
		{"/api/memories/reset", `{"scope":"session","session_id":"s-orphan"}`},
		{"/api/memories/reset?session_id=never-seen", ""},
	} {
		rr := httptest.NewRecorder()
		s.handleMemoriesReset(rr, httptest.NewRequest(http.MethodPost, ask.target, strings.NewReader(ask.body)))
		require.Equal(t, http.StatusBadRequest, rr.Code, ask.target+" "+ask.body)
		require.Equal(t, noProject, strings.TrimSpace(rr.Body.String()), ask.target+" "+ask.body)
		require.NotContains(t, rr.Body.String(), "all")
	}
}

// The explicit all-scope wipe is not hurt by any of the above: it still clears
// every scope of the agent in one call.
func TestMemoriesResetAllScopeWipesEveryScope(t *testing.T) {
	s, globalRoot, projectRoot, _ := memoriesFilesServer(t)
	writeMemoryFile(t, globalRoot, "MEMORY.md", "# global", time.Time{})
	writeMemoryFile(t, projectRoot, "MEMORY.md", "# project", time.Time{})

	rr := httptest.NewRecorder()
	s.handleMemoriesReset(rr, httptest.NewRequest(http.MethodPost, "/api/memories/reset", strings.NewReader(`{"scope":"all"}`)))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	require.Contains(t, rr.Body.String(), `"scope":"all"`)
	for _, root := range []memory.Root{globalRoot, projectRoot} {
		entries, err := os.ReadDir(root.MemoryRoot)
		require.NoError(t, err)
		require.Empty(t, entries)
	}
}

// F15 (plan 610): the store half and the file half of a reset cannot be one
// transaction, so when the rows are already gone and the file cleanup then
// fails the answer says exactly that instead of a bare I/O error — and asking
// for the same reset again converges once the file half can run.
func TestMemoriesResetReportsHalfClearedOnFileFailure(t *testing.T) {
	s, globalRoot, projectRoot, projectID := memoriesFilesServer(t)
	writeMemoryFile(t, globalRoot, "MEMORY.md", "# global", time.Time{})
	writeMemoryFile(t, projectRoot, "MEMORY.md", "# project", time.Time{})
	const halfCleared = "memory store rows were reset but file cleanup failed: "

	// A symlinked memory root is what memory.Clear refuses; the store rows are
	// already deleted by then.
	saved := filepath.Join(t.TempDir(), "saved-project")
	require.NoError(t, os.Rename(projectRoot.MemoryRoot, saved))
	require.NoError(t, os.Symlink(saved, projectRoot.MemoryRoot))
	scopeAsk := `{"scope":"project","project_id":"` + projectID + `"}`
	rr := httptest.NewRecorder()
	s.handleMemoriesReset(rr, httptest.NewRequest(http.MethodPost, "/api/memories/reset", strings.NewReader(scopeAsk)))
	require.Equal(t, http.StatusInternalServerError, rr.Code, rr.Body.String())
	require.True(t, strings.HasPrefix(strings.TrimSpace(rr.Body.String()), halfCleared), rr.Body.String())

	// Restoring the root and repeating the very same request finishes the job.
	require.NoError(t, os.Remove(projectRoot.MemoryRoot))
	require.NoError(t, os.Rename(saved, projectRoot.MemoryRoot))
	rr = httptest.NewRecorder()
	s.handleMemoriesReset(rr, httptest.NewRequest(http.MethodPost, "/api/memories/reset", strings.NewReader(scopeAsk)))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	entries, err := os.ReadDir(projectRoot.MemoryRoot)
	require.NoError(t, err)
	require.Empty(t, entries)

	// The all-scope wipe reports the same half-state the same way.
	savedGlobal := filepath.Join(t.TempDir(), "saved-global")
	require.NoError(t, os.Rename(globalRoot.MemoryRoot, savedGlobal))
	require.NoError(t, os.Symlink(savedGlobal, globalRoot.MemoryRoot))
	rr = httptest.NewRecorder()
	s.handleMemoriesReset(rr, httptest.NewRequest(http.MethodPost, "/api/memories/reset", strings.NewReader(`{"scope":"all"}`)))
	require.Equal(t, http.StatusInternalServerError, rr.Code, rr.Body.String())
	require.True(t, strings.HasPrefix(strings.TrimSpace(rr.Body.String()), halfCleared), rr.Body.String())
}
```

<!-- EDIT pkg/gateway/memories_api_test.go -->
Find:
```go
	rr = httptest.NewRecorder()
	s.handleMemoriesReset(rr, httptest.NewRequest(http.MethodPost, "/api/memories/reset", strings.NewReader(`{"scope":"all"}`)))
	require.Equal(t, http.StatusInternalServerError, rr.Code, rr.Body.String())
	require.True(t, strings.HasPrefix(strings.TrimSpace(rr.Body.String()), halfCleared), rr.Body.String())
}
```
Replace:
```go
	rr = httptest.NewRecorder()
	s.handleMemoriesReset(rr, httptest.NewRequest(http.MethodPost, "/api/memories/reset", strings.NewReader(`{"scope":"all"}`)))
	require.Equal(t, http.StatusInternalServerError, rr.Code, rr.Body.String())
	require.True(t, strings.HasPrefix(strings.TrimSpace(rr.Body.String()), halfCleared), rr.Body.String())
}

// F16 (plan 610): the write ceiling is the decoded content size, so a memory
// file that fits it is accepted however its JSON spelled the text — one
// escaped rune costs 6 wire bytes where the rune itself is 3.
func TestMemoriesFileWriteAcceptsEscapedNonASCIIContent(t *testing.T) {
	s, global, _, _ := memoriesFilesServer(t)
	const runes = 400000
	escaped := `{"content":"` + strings.Repeat(`\u4e2d`, runes) + `"}`
	// The 1.2 MB of UTF-8 the escapes spell fits the 2 MiB ceiling; the 2.4 MB
	// of JSON that spells it is what the old wire limit refused.
	require.Less(t, 3*runes, memory.MemoryFileMaxBytes)
	require.Greater(t, len(escaped), memory.MemoryFileMaxBytes+1<<16)

	rr := memoriesFilePut(t, s, "/api/memories/file?scope=global&path=notes/zh.md", escaped)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	raw, err := os.ReadFile(filepath.Join(global.MemoryRoot, "notes", "zh.md"))
	require.NoError(t, err)
	require.Len(t, raw, 3*runes)
	require.Equal(t, runes, strings.Count(string(raw), "中"))

	// A small Chinese note still round-trips as itself.
	rr = memoriesFilePut(t, s, "/api/memories/file?scope=global&path=notes/small.md", `{"content":"你好，记忆"}`)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	raw, err = os.ReadFile(filepath.Join(global.MemoryRoot, "notes", "small.md"))
	require.NoError(t, err)
	require.Equal(t, "你好，记忆", string(raw))

	// The content ceiling itself is unchanged: decoded content over 2 MiB gets
	// the answer it has always got, and nothing lands on disk.
	rr = memoriesFilePut(t, s, "/api/memories/file?scope=global&path=notes/big.md", `{"content":"`+strings.Repeat("x", memory.MemoryFileMaxBytes+1)+`"}`)
	require.Equal(t, http.StatusRequestEntityTooLarge, rr.Code, rr.Body.String())
	require.Contains(t, rr.Body.String(), "content exceeds the 2 MiB write limit")
	require.NoFileExists(t, filepath.Join(global.MemoryRoot, "notes", "big.md"))

	// A wire body past the escaped budget is refused as too large rather than
	// as malformed JSON.
	rr = memoriesFilePut(t, s, "/api/memories/file?scope=global&path=notes/huge.md", `{"content":"`+strings.Repeat(`\u4e2d`, 2200000)+`"}`)
	require.Equal(t, http.StatusRequestEntityTooLarge, rr.Code, rr.Body.String())
	require.Contains(t, rr.Body.String(), "request body too large")
	require.NoFileExists(t, filepath.Join(global.MemoryRoot, "notes", "huge.md"))
}

// F16 (plan 610): the write endpoint reads one JSON document and nothing
// after it, the rule the settings endpoint has always kept; trailing content
// is refused instead of silently dropped.
func TestMemoriesFileWriteRefusesTrailingJSON(t *testing.T) {
	s, global, _, _ := memoriesFilesServer(t)
	for _, body := range []string{
		`{"content":"first"}{"content":"second"}`,
		`{"content":"first"} {}`,
		`{"content":"first"} tail`,
	} {
		rr := memoriesFilePut(t, s, "/api/memories/file?scope=global&path=notes/two.md", body)
		require.Equal(t, http.StatusBadRequest, rr.Code, body)
		require.Equal(t, "trailing JSON content", strings.TrimSpace(rr.Body.String()), body)
		require.NoFileExists(t, filepath.Join(global.MemoryRoot, "notes", "two.md"), body)
	}
	// Trailing whitespace is not a second document.
	rr := memoriesFilePut(t, s, "/api/memories/file?scope=global&path=notes/two.md", "{\"content\":\"kept\"}\n")
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	raw, err := os.ReadFile(filepath.Join(global.MemoryRoot, "notes", "two.md"))
	require.NoError(t, err)
	require.Equal(t, "kept", string(raw))
}

// F16 (plan 610): the path the write answer echoes is the cleaned relative
// path the file actually landed at, not the spelling the caller happened to
// send.
func TestMemoriesFileWriteEchoesCleanedPath(t *testing.T) {
	s, global, _, _ := memoriesFilesServer(t)
	for _, ask := range []struct{ requested, echoed string }{
		{"notes//double.md", "notes/double.md"},
		{"notes/./dot.md", "notes/dot.md"},
		{"notes/plain.md", "notes/plain.md"},
	} {
		rr := memoriesFilePut(t, s, "/api/memories/file?scope=global&path="+ask.requested, `{"content":"x"}`)
		require.Equal(t, http.StatusOK, rr.Code, ask.requested+" "+rr.Body.String())
		var answer struct {
			OK   bool   `json:"ok"`
			Path string `json:"path"`
		}
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &answer))
		require.Equal(t, ask.echoed, answer.Path, ask.requested)
		// The echoed path is where the file really is: the read endpoint finds
		// it at that spelling.
		read := memoriesFileGet(t, s, "/api/memories/file?scope=global&path="+answer.Path)
		require.Equal(t, http.StatusOK, read.Code, answer.Path)
		require.FileExists(t, filepath.Join(global.MemoryRoot, filepath.FromSlash(ask.echoed)))
	}
}
```

<!-- EDIT frontend/src/lib/api.test.ts -->
Find:
```ts
    expect(sent).toHaveLength(2)
  })
})
```
Replace:
```ts
    expect(sent).toHaveLength(2)
  })
})

/**
 * `POST /memories/reset` names its scope — and, for a session reset, the
 * session it clears (plan 610). The transport under the layer records what
 * actually went out, so the assertions are on the wire body, not on a stubbed
 * method.
 */
describe('memory reset requests', () => {
  const original = axios.defaults.adapter
  let sent: Array<{ url?: string; baseURL?: string; method?: string; data?: unknown }> = []

  function transport() {
    axios.defaults.adapter = async (config) => {
      sent.push({ url: config.url, baseURL: config.baseURL, method: config.method, data: config.data })
      return { data: { ok: true }, status: 200, statusText: 'OK', headers: {}, config }
    }
  }

  afterEach(() => {
    axios.defaults.adapter = original
    vi.restoreAllMocks()
  })

  it('refuses a reset that names no scope without sending anything', async () => {
    sent = []
    transport()

    await expect(forebrainApi.resetMemories()).rejects.toThrow('memory reset requires an explicit scope')
    expect(sent).toHaveLength(0)
  })

  it('names the session of a session reset in the body', async () => {
    sent = []
    transport()

    await forebrainApi.resetMemories({ scope: 'session', sessionId: 's-1' })

    expect(sent).toHaveLength(1)
    expect(sent[0].baseURL).toBe('/api')
    expect(sent[0].url).toBe('/memories/reset')
    expect(sent[0].method?.toLowerCase()).toBe('post')
    expect(JSON.parse(String(sent[0].data))).toEqual({ scope: 'session', session_id: 's-1' })
  })

  it('sends the project, global and all scopes in the shape the gateway takes', async () => {
    sent = []
    transport()

    await forebrainApi.resetMemories({ scope: 'project', projectId: 'prj_1' })
    await forebrainApi.resetMemories({ scope: 'global' })
    await forebrainApi.resetMemories({ scope: 'all' })

    expect(sent.map((one) => JSON.parse(String(one.data)))).toEqual([
      { scope: 'project', project_id: 'prj_1' },
      { scope: 'global' },
      { scope: 'all' },
    ])
  })
})
```

**Verify**（两条命令各自必须**失败**：Go 6 条红 + vitest 2 条红；失败必须是行为断言失败，不是编译失败、模块加载失败、mock 报错或 `no tests to run`）：

```bash
# 1) Go 红态
cd "$TREE" && go_env go test -tags fts5 ./pkg/gateway -count=1 -v -run '^TestMemories' > /tmp/plan610-red.log 2>&1; echo "exit=$?"
grep -c '^--- FAIL:' /tmp/plan610-red.log   # 期望 6
grep -c '^--- PASS:' /tmp/plan610-red.log   # 期望 15（14 个既有 + TestMemoriesResetAllScopeWipesEveryScope）
grep -q 'no tests to run' /tmp/plan610-red.log && echo "BAD: no tests"; grep -c 'build failed' /tmp/plan610-red.log   # 期望 0

# 2) vitest 红态（api.test.ts：41 个既有全绿 + 3 条新用例里 2 条红、1 条护栏绿）
cd "$TREE/frontend" && pnpm exec vitest run src/lib/api.test.ts > /tmp/plan610-red-vitest.log 2>&1; echo "exit=$?"
grep -E 'Tests .*(failed|passed)' /tmp/plan610-red-vitest.log   # 期望看到 2 failed | 42 passed (44)
```

红态必须看到这 6 个 Go 测试名（`--- FAIL:` 行）——**它们是 F15/F16 的缺陷回归**：

- `TestMemoriesResetSessionScopeNeedsSessionID`（关键失败行：`expected: "session memory reset requires session_id (query parameter or session_id body field)"` / `actual: "this session has no project to reset; use {\"scope\":\"all\"}"`）
- `TestMemoriesResetSessionWithoutProjectNamesScope`（实际 body 是带 `{"scope":"all"}` 的旧文案）
- `TestMemoriesResetReportsHalfClearedOnFileFailure`（实际 body 是 `refusing to clear symlinked memories root ...`，不带前半句）
- `TestMemoriesFileWriteAcceptsEscapedNonASCIIContent`（`status=400 body="unexpected EOF"`）
- `TestMemoriesFileWriteRefusesTrailingJSON`（实际 200，期望 400）
- `TestMemoriesFileWriteEchoesCleanedPath`（实际回显 `notes//double.md`，期望 `notes/double.md`）

以及 vitest 的 2 条红（`api.test.ts`，**行为断言失败**、不是 mock 报错）：

- `memory reset requests > refuses a reset that names no scope without sending anything` → `AssertionError: promise resolved "{ ok: true }" instead of rejecting`（旧代码无参发的是 `{}`：请求真发出去了，也真回来了）
- `memory reset requests > names the session of a session reset in the body` → `AssertionError: expected { scope: 'session' } to deeply equal { scope: 'session', session_id: 's-1' }`（旧 `resetMemories` 不看 body 的 `sessionId`，把它丢了）

第 3 条 vitest 用例 `sends the project, global and all scopes in the shape the gateway takes` 与 Go 的 `TestMemoriesResetAllScopeWipesEveryScope` 在基线就绿（它们分别是三种既有 scope 形状与 `{"scope":"all"}` 语义的护栏，不是缺陷回归）。`build failed` 计数必须为 **0**；vitest 必须是 `Tests 2 failed | 42 passed (44)`（`Test Files 1 failed (1)`）。若失败原因不是上面几条（例如编译错、import 错、TypeError）→ 先核对块文本是否贴错（`STOP 5`）。

### Step 2: 修 F15 的 reset 端点（`pkg/gateway/memories_api.go`）

依次应用下面 6 个 EDIT 块（1–2 是 import 与 doc comment，3 是 body 字段，4 是 `cleanupFailure`/`clearScope`，5 是 session 分支的两条新 400 文案与 query/body 双来源，6 是 `"all"` 分支的同款半清态报告）。

<!-- EDIT pkg/gateway/memories_api.go -->
Find:
```go
	"errors"
	"io"
```
Replace:
```go
	"errors"
	"fmt"
	"io"
```

<!-- EDIT pkg/gateway/memories_api.go -->
Find:
```go
// handleMemoriesReset is the one endpoint every memory clear goes through
// (decision D10). The request body names the scope: {"scope": "session"} (the
// default an empty body keeps answering) clears the calling session's
// project, "all" wipes every scope of the calling primary agent, "global"
// clears the agent's cross-project memory, and "project" clears one
// registered project (project_id required). Store rows and files are cleared
// as a pair — either alone leaves the half-cleared state the other half
// remembers.
```
Replace:
```go
// handleMemoriesReset is the one endpoint every memory clear goes through
// (decision D10). The request body names the scope: {"scope": "session"} (the
// default an empty body keeps answering) clears the named session's project
// scope, the session being named by the session_id query parameter or body
// field — a session reset that names no session is refused with a message
// saying which parameter is missing, never one that points at the wider "all"
// wipe. "all" wipes every scope of the calling primary agent, "global" clears
// the agent's cross-project memory, and "project" clears one registered
// project (project_id required). Store rows and files are cleared as a pair —
// either alone leaves the half-cleared state the other half remembers — so a
// failure of the file half after the store half landed is reported as exactly
// that.
```

<!-- EDIT pkg/gateway/memories_api.go -->
Find:
```go
	var body struct {
		Scope     string `json:"scope"`
		ProjectID string `json:"project_id"`
	}
```
Replace:
```go
	var body struct {
		Scope     string `json:"scope"`
		ProjectID string `json:"project_id"`
		SessionID string `json:"session_id"`
	}
```

<!-- EDIT pkg/gateway/memories_api.go -->
Find:
```go
	clearScope := func(target memory.Scope) error {
		if err := s.MemoryStore.ResetScope(r.Context(), target); err != nil {
			return err
		}
		return memory.Clear(roots.Scope(target))
	}
```
Replace:
```go
	// cleanupFailure names the half-state honestly: the store rows are already
	// gone when the file half fails, and asking for the same reset again
	// converges, because both halves are idempotent.
	cleanupFailure := func(err error) error {
		return fmt.Errorf("memory store rows were reset but file cleanup failed: %w", err)
	}
	// clearScope clears one scope: its store rows first, its files second. The
	// two halves cannot share a transaction — the rows live in SQLite, the
	// files on disk — so the store goes first and a failure of the file half is
	// reported through cleanupFailure instead of as a bare I/O error.
	clearScope := func(target memory.Scope) error {
		if err := s.MemoryStore.ResetScope(r.Context(), target); err != nil {
			return err
		}
		if err := memory.Clear(roots.Scope(target)); err != nil {
			return cleanupFailure(err)
		}
		return nil
	}
```

<!-- EDIT pkg/gateway/memories_api.go -->
Find:
```go
		// The session scope clears the memory of the conversation that asked,
		// which is its own project's scope. The gateway process has no launch
		// project of its own, so the key is resolved from the named session's
		// project (session_id, the gateway's usual caller-supplied parameter),
		// never from the base runner.
		sid := strings.TrimSpace(r.URL.Query().Get("session_id"))
		key := s.sessionProjectKey(r.Context(), sid)
		if key == "" {
			http.Error(w, `this session has no project to reset; use {"scope":"all"}`, http.StatusBadRequest)
			return
		}
```
Replace:
```go
		// The session scope clears the memory of the conversation that asked,
		// which is its own project's scope. The gateway process has no launch
		// project of its own, so the key is resolved from the named session's
		// project (session_id, the gateway's usual caller-supplied parameter,
		// named in the query or in the body), never from the base runner.
		sid := strings.TrimSpace(r.URL.Query().Get("session_id"))
		if sid == "" {
			sid = strings.TrimSpace(body.SessionID)
		}
		if sid == "" {
			http.Error(w, "session memory reset requires session_id (query parameter or session_id body field)", http.StatusBadRequest)
			return
		}
		key := s.sessionProjectKey(r.Context(), sid)
		if key == "" {
			http.Error(w, "this session has no project memory scope to reset; specify scope=project with project_id or scope=global", http.StatusBadRequest)
			return
		}
```

<!-- EDIT pkg/gateway/memories_api.go -->
Find:
```go
		if err := memory.Clear(roots.Scope(memory.GlobalScope())); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		scopes, err := roots.ListProjectScopes()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		for _, projectScope := range scopes {
			if err := memory.Clear(roots.Scope(projectScope)); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
		}
```
Replace:
```go
		if err := memory.Clear(roots.Scope(memory.GlobalScope())); err != nil {
			http.Error(w, cleanupFailure(err).Error(), http.StatusInternalServerError)
			return
		}
		scopes, err := roots.ListProjectScopes()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		for _, projectScope := range scopes {
			if err := memory.Clear(roots.Scope(projectScope)); err != nil {
				http.Error(w, cleanupFailure(err).Error(), http.StatusInternalServerError)
				return
			}
		}
```

**Verify**（F15 转绿；此时 F16 的 3 个写文件用例仍红，Step 3 转绿；`api.test.ts` 的 2 条新用例也仍红，Step 4 转绿）：

```bash
cd "$TREE" && go_env go test -tags fts5 ./pkg/gateway -count=1 -v \
  -run '^TestMemoriesResetSessionScopeNeedsSessionID$|^TestMemoriesResetSessionWithoutProjectNamesScope$|^TestMemoriesResetAllScopeWipesEveryScope$|^TestMemoriesResetReportsHalfClearedOnFileFailure$|^TestMemoriesResetClearsStoreAndFiles$|^TestMemoriesResetGlobalAndProjectScopes$|^TestMemoriesResetRequiresStoreAndLeavesFilesUntouched$' > /tmp/plan610-reset.log 2>&1; echo "exit=$?"
grep -c '^--- PASS:' /tmp/plan610-reset.log   # 期望 7
grep -c '^--- FAIL:' /tmp/plan610-reset.log   # 期望 0
grep -q 'no tests to run' /tmp/plan610-reset.log && echo "BAD: no tests"
cd "$TREE" && gofmt -l pkg/gateway/memories_api.go   # 无输出
```

### Step 3: 修 F16 的写文件端点（`pkg/gateway/memories_api.go`）

依次应用下面 2 个 EDIT 块（解码与尾随检查，然后回显路径清理）。

<!-- EDIT pkg/gateway/memories_api.go -->
Find:
```go
	var body struct {
		Content string `json:"content"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, memory.MemoryFileMaxBytes+(1<<16))).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if len(body.Content) > memory.MemoryFileMaxBytes {
		http.Error(w, "content exceeds the 2 MiB write limit", http.StatusRequestEntityTooLarge)
		return
	}
```
Replace:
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

<!-- EDIT pkg/gateway/memories_api.go -->
Find:
```go
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok":   true,
		"path": filepath.ToSlash(rel),
	})
```
Replace:
```go
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok":   true,
		"path": filepath.ToSlash(filepath.Clean(rel)),
	})
```

**Verify**（F16 转绿；本计划全部 21 个记忆用例转绿；`./pkg/gateway` 与 `./pkg/architecture` 全绿）：

```bash
cd "$TREE" && go_env go test -tags fts5 ./pkg/gateway -count=1 -v \
  -run '^TestMemoriesFileWriteAcceptsEscapedNonASCIIContent$|^TestMemoriesFileWriteRefusesTrailingJSON$|^TestMemoriesFileWriteEchoesCleanedPath$' > /tmp/plan610-write.log 2>&1; echo "exit=$?"
grep -c '^--- PASS:' /tmp/plan610-write.log   # 期望 3
grep -q 'no tests to run' /tmp/plan610-write.log && echo "BAD: no tests"

cd "$TREE" && go_env go test -tags fts5 ./pkg/gateway -count=1 -v -run '^TestMemories' > /tmp/plan610-memories.log 2>&1; echo "exit=$?"
grep -c '^--- PASS:' /tmp/plan610-memories.log   # 期望 21
grep -c '^--- FAIL:' /tmp/plan610-memories.log   # 期望 0
grep -q 'no tests to run' /tmp/plan610-memories.log && echo "BAD: no tests"

cd "$TREE" && gofmt -l pkg/gateway/memories_api.go pkg/gateway/memories_api_test.go   # 无输出
cd "$TREE" && go_env go vet -tags fts5 ./pkg/gateway                                  # 无输出，exit 0
cd "$TREE" && go_env go test -tags fts5 ./pkg/gateway -count=1                        # ok（约 32–35s）
cd "$TREE" && go_env go test -tags fts5 ./pkg/architecture -count=1                   # ok（约 8s）
```

### Step 4: 前端 `resetMemories` 类型收口（`frontend/src/lib/api.ts`）

只改 `resetMemories` 方法与它自己的两行注释（`memorySettings`/`updateMemorySettings`/`memoryFilesList` 一个字节都不动）。

<!-- EDIT frontend/src/lib/api.ts -->
Find:
```ts
  resetMemories(body?: { scope?: 'session' | 'all' | 'global' | 'project'; projectId?: string }) {
    // An absent body keeps the endpoint's default (the calling session's
    // project); the memory pages name their scope explicitly.
    return postJson<{ ok: boolean; scope?: string }, { scope?: string; project_id?: string } | Record<string, never>>(
      '/memories/reset',
      body && body.projectId ? { scope: body.scope, project_id: body.projectId } : body?.scope ? { scope: body.scope } : {},
    )
  },
```
Replace:
```ts
  resetMemories(
    body?:
      | { scope: 'project'; projectId: string }
      | { scope: 'global' | 'all' }
      | { scope: 'session'; sessionId: string },
  ) {
    // Every reset names its scope; a session reset names its session too, and
    // the gateway refuses an ask that names no session, so a caller that
    // passes nothing is refused here rather than on a round trip.
    if (!body) return Promise.reject(new Error('memory reset requires an explicit scope'))
    const payload =
      body.scope === 'project'
        ? { scope: body.scope, project_id: body.projectId }
        : body.scope === 'session'
          ? { scope: body.scope, session_id: body.sessionId }
          : { scope: body.scope }
    return postJson<{ ok: boolean; scope?: string }, { scope: string; project_id?: string; session_id?: string }>(
      '/memories/reset',
      payload,
    )
  },
```

**Verify**（`api.test.ts` 的 3 条新用例与既有 41 条全绿 = 44 passed；类型检查 0 错 + 三个组件测试文件全绿；`MemorySwitchesTab.vue` 的无参调用必须仍能编译）：

```bash
cd "$TREE/frontend" && pnpm exec vitest run --reporter=verbose src/lib/api.test.ts > /tmp/plan610-api-vitest.log 2>&1; echo "exit=$?"
grep -c '44 passed' /tmp/plan610-api-vitest.log                    # 期望 1（Tests 44 passed (44)）
grep -c '✓.*memory reset requests' /tmp/plan610-api-vitest.log     # 期望 3（三条新用例真的跑到并绿；不带 --reporter=verbose 时通过用例名不会打印）

cd "$TREE/frontend" && pnpm exec vue-tsc --noEmit --incremental false > /tmp/plan610-tsc.log 2>&1; echo "exit=$?"
grep -c 'error TS' /tmp/plan610-tsc.log     # 期望 0
cd "$TREE/frontend" && pnpm exec vitest run src/views/MemoriesView.test.ts src/components/project/ProjectMemory.test.ts src/components/settings/MemorySwitchesTab.test.ts
# 期望：Test Files 3 passed (3)，Tests 16 passed (16)
cd "$TREE" && git status --porcelain -- frontend/tsconfig.tsbuildinfo frontend/tsconfig.node.tsbuildinfo   # 必须空（--incremental false 不写 tsbuildinfo）
```

### Step 5: 收尾核对（不改代码）

```bash
cd "$WT"
gofmt -l pkg/gateway/memories_api.go pkg/gateway/memories_api_test.go
git status --porcelain
git diff --stat
```

- `gofmt -l` 无输出。
- `git status --porcelain` 只有四个 In scope 文件被改（`M pkg/gateway/memories_api.go`、`M pkg/gateway/memories_api_test.go`、`M frontend/src/lib/api.ts`、`M frontend/src/lib/api.test.ts`），没有 untracked 垃圾（如 `.vite`、`tsbuildinfo`、`*.log`）。
- 按 Git workflow 提交，提交信息带 `Executed-by:` footer。

## Test plan

新增 7 个测试（全部在 `pkg/gateway/memories_api_test.go`；参照的现有模式：`memoriesFilesServer`（`:164`）、`writeMemoryFile`（`:193`）、`memoriesFilePut`（`:218`）、`memoriesFileGet`（`:211`）、`TestMemoriesResetClearsStoreAndFiles`（`:43` 的建会话/绑项目/`state.ProjectKeyForRoot` 口径）、`TestMemoriesResetGlobalAndProjectScopes`（`:436` 的 `reset` 闭包与 malformed 拒绝段）、`TestMemoriesSettingsStrictJSONAndStorePrecondition`（`:128` 的「未知字段 400」断言风格））：

| 测试名 | 覆盖 |
|---|---|
| `TestMemoriesResetSessionScopeNeedsSessionID` | 缺陷回归（F15）：空 body / `{}` / `{"scope":"session"}` 三种无会话请求 → 400 + 逐字新文案（且不含 `all`、不含 `{`）；body 带未知字段仍 400（`unknown field "extra"`，DisallowUnknownFields 保留）；body `session_id` 与 query `session_id` 两条路都能 200 清掉该会话项目 scope 且不动 global |
| `TestMemoriesResetSessionWithoutProjectNamesScope` | 缺陷回归（F15）：已存在但未绑项目的会话、从未见过的会话（query 与 body 两种传法）→ 400 + 逐字第二条新文案，不含 `all` |
| `TestMemoriesResetAllScopeWipesEveryScope` | 边界护栏：`{"scope":"all"}` 语义不许被误伤（global 与 project 两个记忆根都被清空、200、回 `"scope":"all"`）。基线即绿，两侧都是绿 |
| `TestMemoriesResetReportsHalfClearedOnFileFailure` | 缺陷回归（F15 半清态）：project scope 与 all scope 两条路径下把记忆根换成 symlink 让 `memory.Clear` 拒绝 → 500 且 body 以 `memory store rows were reset but file cleanup failed: ` 开头；恢复目录后重放同一请求 → 200 且目录清空（幂等收敛） |
| `TestMemoriesFileWriteAcceptsEscapedNonASCIIContent` | 缺陷回归（F16 中文）：`\u4e2d` × 400,000（线缆 2.4 MB / 解码 1.2 MB）→ 200，落盘 1,200,000 字节且正文是 400,000 个「中」；小中文串往返正确；解码后超 2 MiB 仍 413 `content exceeds the 2 MiB write limit` 且不落盘；线缆超预算（`\u4e2d` × 2,200,000）→ 413 `request body too large` 且不落盘 |
| `TestMemoriesFileWriteRefusesTrailingJSON` | 缺陷回归（F16 尾随）：`{...}{...}`、`{...} {}`、`{...} tail` 三种 → 400 + 逐字 `trailing JSON content` 且文件未写；尾随换行仍 200 且内容正确（不误伤） |
| `TestMemoriesFileWriteEchoesCleanedPath` | 缺陷回归（F16 回显）：`notes//double.md` → `notes/double.md`、`notes/./dot.md` → `notes/dot.md`、`notes/plain.md` 原样；回显的 path 用读接口能读到同一个文件（`path` 与实际落盘一致） |

另有 3 条前端单测（`frontend/src/lib/api.test.ts` 末尾新增 `describe('memory reset requests', ...)`，用 `axios.defaults.adapter` 捕获线缆请求；参照同文件 `concurrent reads`（`:782` 起）/`side questions`（`:754` 起）的 transport 手法）：

| 测试名 | 覆盖 |
|---|---|
| `memory reset requests > refuses a reset that names no scope without sending anything` | 缺陷回归（F15 前端侧）：无参 `forebrainApi.resetMemories()` → rejected Promise 且错误文本逐字 `memory reset requires an explicit scope`，adapter 记录到 **0** 条请求（不再发一个必 400 的 `{}`） |
| `memory reset requests > names the session of a session reset in the body` | 缺陷回归（F15/F16 前端侧）：`{ scope: 'session', sessionId: 's-1' }` → `POST`（`baseURL='/api'`、`url='/memories/reset'`），线缆 JSON 逐字 `{ scope: 'session', session_id: 's-1' }`（`postJson` 后仍是 `session_id`，不带 `project_id`） |
| `memory reset requests > sends the project, global and all scopes in the shape the gateway takes` | 边界护栏：`project` → `{ scope: 'project', project_id: 'prj_1' }`、`global` → `{ scope: 'global' }`、`all` → `{ scope: 'all' }`，三个形状不变。旧代码下同样通过，两侧都绿 |

回归包与预期：`./pkg/gateway` 全量 `ok`（约 32–40s）、`./pkg/architecture` 全量 `ok`（约 8–13s）、`go vet ./pkg/gateway` 无输出、`gofmt -l` 无输出、`pnpm exec vue-tsc --noEmit --incremental false` 0 错、`src/lib/api.test.ts` **44 passed (44)**（既有 41 + 新增 3）、`MemoriesView.test.ts` + `ProjectMemory.test.ts` + `MemorySwitchesTab.test.ts` 三文件 16 用例全绿。

## Done criteria

- [ ] `git status --porcelain -- pkg/gateway/memories_api.go pkg/gateway/memories_api_test.go frontend/src/lib/api.ts frontend/src/lib/api.test.ts` 恰为 4 行修改（`M` 这四个文件）；`git diff --name-only` 不含这四个文件以外的任何路径。
- [ ] `grep -c '^func TestMemories' pkg/gateway/memories_api_test.go` → **21**。
- [ ] `grep -cE '^func TestMemories(ResetSessionScopeNeedsSessionID|ResetSessionWithoutProjectNamesScope|ResetAllScopeWipesEveryScope|ResetReportsHalfClearedOnFileFailure|FileWriteAcceptsEscapedNonASCIIContent|FileWriteRefusesTrailingJSON|FileWriteEchoesCleanedPath)\(t \*testing\.T\) \{$' pkg/gateway/memories_api_test.go` → **7**。
- [ ] `grep -Fc 'use {"scope":"all"}' pkg/gateway/memories_api.go` → **0**。
- [ ] `grep -Fc 'session memory reset requires session_id (query parameter or session_id body field)' pkg/gateway/memories_api.go` → **1**。
- [ ] `grep -Fc 'this session has no project memory scope to reset; specify scope=project with project_id or scope=global' pkg/gateway/memories_api.go` → **1**。
- [ ] `grep -Fc 'memory store rows were reset but file cleanup failed' pkg/gateway/memories_api.go` → **1**。
- [ ] `grep -Fc '6*memory.MemoryFileMaxBytes' pkg/gateway/memories_api.go` → **1**。
- [ ] `grep -Fc 'trailing JSON content' pkg/gateway/memories_api.go` → **2**（settings 原有 1 处 + write 新增 1 处）。
- [ ] `grep -Fc 'request body too large' pkg/gateway/memories_api.go` → **2**（两次 `Decode` 各一条）。
- [ ] `grep -Fc 'filepath.ToSlash(filepath.Clean(rel))' pkg/gateway/memories_api.go` → **1**。
- [ ] `grep -Fc '{ scope: body.scope, session_id: body.sessionId }' frontend/src/lib/api.ts` → **1**（不要用更短的 `session_id: body.sessionId`，那会数到 `:5540` 另一处方法）；`grep -Fc 'memory reset requires an explicit scope' frontend/src/lib/api.ts` → **1**。
- [ ] `grep -c '^describe(' frontend/src/lib/api.test.ts` → **13**（既有 12 + 新增 `memory reset requests`）；`grep -c '^  it(' frontend/src/lib/api.test.ts` → **44**（既有 41 + 新增 3）；`grep -Fc "describe('memory reset requests'" frontend/src/lib/api.test.ts` → **1**。
- [ ] 焦点测试 F15：`-run` 见 Commands 代码块 A，`grep -c '^--- PASS:'` = **7**、`grep -c '^--- FAIL:'` = **0**、`no tests to run` 为 0、命令 exit 0。
- [ ] 焦点测试 F16：`-run` 见 Commands 代码块 B，`grep -c '^--- PASS:'` = **3**、`no tests to run` 为 0、命令 exit 0。
- [ ] 本计划全部记忆用例：`-run '^TestMemories'`，`grep -c '^--- PASS:'` = **21**、`grep -c '^--- FAIL:'` = **0**、`no tests to run` 为 0、命令 exit 0。
- [ ] `go test -tags fts5 ./pkg/gateway -count=1` → `ok`；`go test -tags fts5 ./pkg/architecture -count=1` → `ok`；`go vet -tags fts5 ./pkg/gateway` exit 0；`gofmt -l pkg/gateway/memories_api.go pkg/gateway/memories_api_test.go` 无输出。
- [ ] `cd frontend && pnpm exec vue-tsc --noEmit --incremental false` exit 0 且 `grep -c 'error TS'` = **0**；`git status --porcelain -- frontend/tsconfig.tsbuildinfo frontend/tsconfig.node.tsbuildinfo` 空。
- [ ] `cd frontend && pnpm exec vitest run src/views/MemoriesView.test.ts src/components/project/ProjectMemory.test.ts src/components/settings/MemorySwitchesTab.test.ts` → `Test Files 3 passed (3)`、`Tests 16 passed (16)`。
- [ ] `cd frontend && pnpm exec vitest run src/lib/api.test.ts` → `Test Files 1 passed (1)`、`Tests 44 passed (44)`（既有 41 + 新增 3），命令 exit 0。
- [ ] 未改 `handleMemoriesSettings`/`writeMemoriesSettings`/`memorySettings`/`updateMemorySettings`/`memoryFilesList`/`MemorySwitchesTab.vue`：`git diff -U0 -- pkg/gateway/memories_api.go frontend/src/lib/api.ts` 的 diff 行里不出现这些符号；`git diff -U0 -- frontend/src/lib/api.test.ts` 的 diff 只有 `+` 行（纯追加，既有 12 个 describe / 41 条用例一行未删改：`git diff -U0 -- frontend/src/lib/api.test.ts | grep -c '^-[^-]'` → **0**）。

## STOP conditions

1. Step 0 的锚点/摘录与 `Current state` 不符（内容漂移，不是行号移动），或 `grep -c 'use {"scope":"all"}'` 已不是 1 行、`^func TestMemories` 计数已不是 14。
2. 前置计划契约符号缺失：`memoriesFilesServer` / `writeMemoryFile` / `memoriesFilePut` / `memoriesFileGet` / `state.ProjectKeyForRoot` / `memory.MemoryFileMaxBytes` / `postJson` 中任何一个在目标文件里找不到（说明基线被人改过）。
3. 完成本计划必须改 Out of scope 文件（例如要动 `MemorySwitchesTab.vue`、`pkg/memory/**`、`files_write.go`，或要改 `api.test.ts` 里**既有**的 describe 才能过 typecheck 或测试）——停下报告，不要偷偷改。
4. 架构门禁（`fanOutBudgets`/分层/SQL 快照/schema 迁移）或任何仓库守卫要求超出本计划契约（本计划不涉及 SQL 与状态库结构；若为此要你加迁移或改快照，停下）。
5. 同一 Verify 命令修一次后第二次仍失败 → 停止并附两次完整输出。
6. 回归失败点落在非本计划改动的 peer 文件上（例如别人正在改的 `pkg/memory/recall.go`、`pkg/tui/recall_panel.go`、`frontend/src/lib/memoryRecall.ts`）→ 原样上报，不修、不回退、不绕过。

## Maintenance notes

- **628 分工 / 过渡保护**：Web 设置页 `MemorySwitchesTab.vue` 那个「重置记忆」按钮（它今天发的是无参 `resetMemories()` → 后端必 400）由后续计划 **628** 按 owner 裁决直接移除；本计划不改那个文件。为了 610 与 628 两套执行顺序都不破 `vue-tsc`，`resetMemories` 的参数保留**可选**，无参调用在发请求前同步 `Promise.reject(new Error('memory reset requires an explicit scope'))`（前端运行时防护：不再把一个必 400 的 `{}` 发出去）。628 落地后这段无参分支就没有生产调用方了；是否把它收紧成非可选参数由 reviewer 在 628 合并后的清理计划里决定（`api.ts` 不在 628 的 In scope）。
- **测试覆盖（2026-12-28 主控裁决扩 scope 后）**：`resetMemories` 的「无参拒绝且不发请求」「session body 形状」「project/global/all 形状」已由 `frontend/src/lib/api.test.ts` 末尾新增的 `describe('memory reset requests', ...)` 3 条用例长期钉住（用 `axios.defaults.adapter` 记录真正发出的请求，断言在线缆 JSON 上）。该文件其余 12 个 describe / 41 条用例一行未改。
- **非功能面**：
  - 延迟/资源：`reset` 只多一次 `strings.TrimSpace` 判断；`PUT /memories/file` 线缆上限从 2 MiB+64 KiB 放到 6×2 MiB+64 KiB（12.6 MB）——这是为 6:1 最坏转义算的硬上限，且改用 `http.MaxBytesReader` 后超限读取即刻中止（比原来的 `io.LimitReader` 截断更早停，不把超量 body 读进内存）。单次请求内存峰值上限仍是 12.6 MB 线缆字节。
  - 健壮性：`clearScope` 保持「先 store 后文件」的固定顺序（两半不能同事务）；文件半失败时 500 文案点名已经发生的半（`memory store rows were reset but file cleanup failed: %w`），重试同一 reset 收敛（两半都幂等）。`"all"` 分支的两处 `memory.Clear` 失败也走同一包装；`ListProjectScopes()` 失败（只读）仍回裸错误，未包装——它不改状态，重试同样收敛，本计划刻意不扩。
  - 跨平台：`filepath.ToSlash(filepath.Clean(rel))` 让回显与实际落盘路径在 Windows（`\` 归一为 `/`）与 Unix 上一致；`notes//x.md`、`notes/./x.md` 在三种 OS 上都被归一。
  - 并发/取消：无新增长等待或锁；`r.Context()` 用法未变。
- **同模式未覆盖的同族站点（Out of scope，留给后续）**：`pkg/gateway/files_write.go:209` 的 `handleWorkspaceFileWrite` 用同一句 `io.LimitReader(r.Body, workspaceFileMaxBytes+(1<<16))` 把 1 MiB 限加在线缆字节上，对转义后的非 ASCII 内容有同样问题；`pkg/gateway/memories_api.go:420` 的 `handleMemoriesFilesDelete` 也是单次 `Decode` 无尾随检查。两个都不在本计划的固定 In scope 里，未改。
- **回滚**：四个文件同一提交，`git revert <sha>` 即回滚；无数据迁移、无持久格式变更（回滚后无状态残留）。

## 评审记录

### 起草 dry-run 自验（作者实跑）

- **基线树与副本**：公共基线 `/private/tmp/memory-plans-gen/base/w1-src`（= `7d193fea`）；作者副本由 `python3 /tmp/memory-plans-gen/mktree.py <树> --from-tree /private/tmp/memory-plans-gen/base/w1-src --go --fe` 建（最终一轮用 `/private/tmp/memory-plans-gen/scratch/a610r` 做红态、`/private/tmp/memory-plans-gen/scratch/a610g` 做绿态，跑完已删）。
- **副本准备（作者实测必要）**：(a) `mktree.py` 早先版本因 `pkg/gateway/dist/.gitkeep` 已建目录而跳过 dist 拷贝 → 需要 `cp -R "$MAIN/pkg/gateway/dist/." "$TREE/pkg/gateway/dist/"`（不补，`./pkg/architecture` 的 `TestWebBuildLoadsNoExternalAsset` 会报 `no documents were read ...`；主控后来修好了 `mktree.py` 与基线树，`a610r`/`a610g` 上 dist 已自带）；(b) 副本的 `ai-elements-vue` 是**真目录**（由 tracked 文件拷贝而来）而不是软链，缺包级 `node_modules` → 建 `ai-elements-vue/packages/elements/node_modules` 与 `.../shadcn-vue/node_modules` 两条软链（外加 `frontend/node_modules`）后 `vue-tsc` 才干净（不建时 381 条错全在 `../ai-elements-vue/**` 与由它连带出的 `src/**` implicit any）。计划里「Commands you will need」的 worktree 准备命令已含这几步。
- **红态验证（`--upto-block 3`）**：干净副本 `a610r`，`python3 /tmp/memory-plans-gen/replay.py --plan plans/610-...md --tree <a610r> --upto-block 3` → `OK 610-memories-reset-and-file-write-api.md: edits=3 new_files=0 files=frontend/src/lib/api.test.ts,pkg/gateway/memories_api_test.go`（只含 3 个测试块，无生产块）。
  - Go：`go test -tags fts5 ./pkg/gateway -count=1 -v -run '^TestMemories'` → **exit=1，`--- PASS:` 15，`--- FAIL:` 6，`build failed` 0，`no tests to run` 0**。6 个红（失败名 + 关键行原文）：
    - `TestMemoriesResetSessionScopeNeedsSessionID`：`expected: "session memory reset requires session_id (query parameter or session_id body field)"` / `actual  : "this session has no project to reset; use {\"scope\":\"all\"}"`
    - `TestMemoriesResetSessionWithoutProjectNamesScope`：`expected: "this session has no project memory scope to reset; specify scope=project with project_id or scope=global"` / `actual  : "this session has no project to reset; use {\"scope\":\"all\"}"`
    - `TestMemoriesResetReportsHalfClearedOnFileFailure`：`Error: Should be true`，`Messages: refusing to clear symlinked memories root /private/tmp/.../workspace/memories/projects/-Test-memfiles`
    - `TestMemoriesFileWriteAcceptsEscapedNonASCIIContent`：`expected: 200` / `actual  : 400`，`Messages: unexpected EOF`
    - `TestMemoriesFileWriteRefusesTrailingJSON`：`expected: 400` / `actual  : 200`，`Messages: {"content":"first"}{"content":"second"}`
    - `TestMemoriesFileWriteEchoesCleanedPath`：`expected: "notes/double.md"` / `actual  : "notes//double.md"`
    - 15 个 PASS 里含 `TestMemoriesResetAllScopeWipesEveryScope`（护栏，基线即绿，与计划 Step 1 的预期一致）。
  - vitest：`pnpm exec vitest run src/lib/api.test.ts` → **exit=1，`Tests 2 failed | 42 passed (44)`，`Test Files 1 failed (1)`**。两条红都是**行为断言**失败：
    - `memory reset requests > refuses a reset that names no scope without sending anything`：`AssertionError: promise resolved "{ ok: true }" instead of rejecting`
    - `memory reset requests > names the session of a session reset in the body`：`AssertionError: expected { scope: 'session' } to deeply equal { scope: 'session', session_id: 's-1' }`
    - 第 3 条 `sends the project, global and all scopes in the shape the gateway takes` 基线即绿（三种既有 scope 形状的护栏）。
- **绿态验证**：干净副本 `a610g`，全量 replay → `OK ...: edits=12 new_files=0 files=frontend/src/lib/api.test.ts,frontend/src/lib/api.ts,pkg/gateway/memories_api.go,pkg/gateway/memories_api_test.go`；`gofmt -l pkg/gateway/memories_api.go pkg/gateway/memories_api_test.go` 无输出；`diff -u base/frontend/src/lib/api.test.ts <a610g>/…/api.test.ts | grep -c '^-[^-]'` → **0**（纯追加，既有行一行未删改）；`grep -c '^describe('` → **13**、`grep -c '^  it('` → **44**。结果：
  - `go test -tags fts5 ./pkg/gateway -count=1 -v -run '^TestMemories'` → exit 0，`--- PASS:` **21**，`--- FAIL:` 0，`no tests to run` 0（7 个新测试名逐个出现在 `--- PASS:` 行里）。
  - `go test -tags fts5 ./pkg/gateway ./pkg/architecture -count=1` → `ok .../pkg/gateway 39.341s`、`ok .../pkg/architecture 9.893s`，`EXIT=0`（并发机器负载下约 33–40s / 8–13s）。
  - `go vet -tags fts5 ./pkg/gateway` → exit 0，无输出。
  - 前端类型检查：`a610g/frontend` 建好三条 node_modules 软链后 `pnpm exec vue-tsc --noEmit --incremental false` → **exit 0，`error TS` 计数 0**（含未改动的 `MemorySwitchesTab.vue:56` 无参调用）。
  - 基线对照（主检出只读）：`cd frontend && pnpm exec vue-tsc --noEmit --incremental false` → exit 0 / 0 error TS；前后 `frontend/tsconfig.tsbuildinfo` md5 `287369c4…`、`frontend/tsconfig.node.tsbuildinfo` md5 `50a8339a…` 均未变，`git status --porcelain -- frontend` 只有别人的两处预存修改（该命令不写 tsbuildinfo）。
  - `pnpm exec vitest run --reporter=verbose src/lib/api.test.ts` → `Test Files 1 passed (1)`、`Tests 44 passed (44)`（既有 41 + 新增 3），三条新用例名各带 `✓` 出现。
  - `pnpm exec vitest run src/views/MemoriesView.test.ts src/components/project/ProjectMemory.test.ts src/components/settings/MemorySwitchesTab.test.ts` → `Test Files 3 passed (3)`、`Tests 16 passed (16)`。
  - 前端运行时行为另有一份**临时探针**（只在早期开发副本 `a610/frontend/src/lib/zz_probe_reset.test.ts` 跑过、跑完已删、未进计划）：3 passed —— 无参 reject 且 `__apiClient.post` 未被调用；`{scope:'session',sessionId}` 发 `('/memories/reset', {scope:'session', session_id:'s-1'})`；project/global/all 形状不变。它后来被 `api.test.ts` 里的 3 条正式用例取代。
- **反证（mutation）**：在 `a610-green`（早期绿态副本，代码与 `a610g` 逐字一致）上对 `pkg/gateway/memories_api.go` 逐条改坏一处、跑定向测试、跑完立刻从备份恢复（最后 `diff -q` 确认文件已还原为绿态版本）：
  1. 把 `sid == ""` 那条新文案换回旧 ``use {"scope":"all"}`` → `TestMemoriesResetSessionScopeNeedsSessionID` **FAIL**（`actual  : "this session has no project to reset; use {\"scope\":\"all\"}"`），同命令里另外 3 个 reset 用例仍 PASS。
  2. 删掉第二次 `decoder.Decode(&trailing)` 尾随检查整段 → `TestMemoriesFileWriteRefusesTrailingJSON` **FAIL**（`expected: 400` / `actual  : 200`），同命令另 2 个写用例仍 PASS。
  3. 线缆预算 `6*memory.MemoryFileMaxBytes` 改回 `memory.MemoryFileMaxBytes`（旧的 2 MiB+64 KiB 限）→ `TestMemoriesFileWriteAcceptsEscapedNonASCIIContent` **FAIL**（`expected: 200` / `actual  : 413`，`Messages: request body too large`）。
  4. `filepath.ToSlash(filepath.Clean(rel))` 改回 `filepath.ToSlash(rel)` → `TestMemoriesFileWriteEchoesCleanedPath` **FAIL**（`expected: "notes/double.md"` / `actual  : "notes//double.md"`）。
  5. `clearScope` 里的 `return cleanupFailure(err)` 改回旧的 `return memory.Clear(roots.Scope(target))` → `TestMemoriesResetReportsHalfClearedOnFileFailure` **FAIL**（`Error: Should be true`，`Messages: refusing to clear symlinked memories root ...`），同命令的 `TestMemoriesResetSessionScopeNeedsSessionID` 仍 PASS。
- **测试片段三问自检**：① helper 签名实读——`memoriesFilesServer(t) (*Server, memory.Root, memory.Root, string)`（`:164`）、`writeMemoryFile(t, root, rel, content, modTime) string`（`:193`）、`memoriesFilePut(t, s, path, body) *httptest.ResponseRecorder`（`:218`）、`memoriesFileGet(t, s, path)`（`:211`），新测试只调用它们和已 import 的包（`context`/`json`/`os`/`filepath`/`strings`/`state`/`memory`/`time`/`require`/`httptest`），无新增 import；前端新 `describe` 只用 `api.test.ts` 已 import 的 `axios`/`afterEach`/`describe`/`expect`/`it`/`vi`/`forebrainApi`，无新增 import；② fake/触发前置——Go 侧没有 fake：真 sqlite（`state.OpenStateForTest`）、真 `memory.Store`、真 `FileService`、真磁盘根，session 用 `state.NewSessionStore(...).Ensure` + `Projects.BindSession` 真绑定，`ProjectKeyForRoot` 口径与 handler 的 `sessionProjectKey` 一致；前端用 `axios.defaults.adapter` 记录真正发出的请求（与同文件 `concurrent reads` 段同一手法），`afterEach` 里恢复 `original` 并 `vi.restoreAllMocks()`，不残留全局改动；③ mount/stub 默认值——Go 侧没有 stub；前端三个组件测试文件用的是各自既有 mock（`vi.spyOn(forebrainApi, 'resetMemories')` 等都仍满足新签名），没有顶掉被测对象。
- **未跑及原因**：`go test ./...` 全仓全量（耗时超单条 3 分钟上限，按规则只跑受影响包 `./pkg/gateway` 与 `./pkg/architecture`）；前端只跑受影响文件（`src/lib/api.test.ts` + 三个记忆组件测试），未跑整个 vitest 套件；Windows/Linux 真机（只在 macOS 上跑；路径逻辑用 `filepath.ToSlash/Clean` 且有断言覆盖）；真实模型会话（本改动是 HTTP 参数与上限，不是模型行为）。

### 补充 api.test.ts 契约单测（送冷读前主控批准扩 scope）

- **裁决与改动**：主控 2026-12-28 批准把 `frontend/src/lib/api.test.ts` 加入本计划固定 In scope（`plans.json` 已更新，与其余 28 份计划零冲突），并要求在 Step 1 末尾补 3 条自动化单测钉住 `resetMemories` 契约。改动是**纯追加**：在 `api.test.ts` 末尾 `concurrent reads` describe 之后新增 `describe('memory reset requests', ...)`（transport 用 `axios.defaults.adapter` 记录真正发出的请求；`afterEach` 恢复 `axios.defaults.adapter` 并 `vi.restoreAllMocks()`）。既有 12 个 describe / 41 条用例一行未动（`diff -u base… <a610g>… | grep -c '^-[^-]'` → **0**）。
- **块顺序与 K 更新**：新块插在测试区末尾（**第 3 块**、仍是「只加测试」块），生产块顺延到第 4–12 块。`replay.py --list-blocks` → **12 块**；**K_red = 3**（测试块 1..3 连续在前、生产块 4..12 连续在后，`--upto-block 3` 严格等于「只加测试、未加生产」）；**K_total = 12**。
- **红态（`a610r` 干净副本，`--upto-block 3`）**：`replay.py … --upto-block 3` → `edits=3 new_files=0 files=frontend/src/lib/api.test.ts,pkg/gateway/memories_api_test.go`；`pnpm exec vitest run src/lib/api.test.ts` → **exit=1，`Tests 2 failed | 42 passed (44)`**：
  - `memory reset requests > refuses a reset that names no scope without sending anything`：`AssertionError: promise resolved "{ ok: true }" instead of rejecting`（旧 `resetMemories()` 无参发 `{}`、请求真发出去了）
  - `memory reset requests > names the session of a session reset in the body`：`AssertionError: expected { scope: 'session' } to deeply equal { scope: 'session', session_id: 's-1' }`（旧代码丢掉 `sessionId`）
  - 两条都是行为断言失败（不是 mock 报错、不是 TypeError）；第 3 条 `sends the project, global and all scopes in the shape the gateway takes` 基线即绿（护栏）。同一份 `a610r` 上 Go 红态不变：6 FAIL / 15 PASS / build failed 0 / no tests 0。
- **绿态（`a610g` 干净副本，全量 12 块）**：`replay.py … --tree <a610g>` → `edits=12 new_files=0 files=frontend/src/lib/api.test.ts,frontend/src/lib/api.ts,pkg/gateway/memories_api.go,pkg/gateway/memories_api_test.go`；
  - `pnpm exec vitest run --reporter=verbose src/lib/api.test.ts` → **exit 0，`Tests 44 passed (44)`**（既有 41 + 新增 3；三条新用例名各带 `✓` 出现，`grep -c '✓.*memory reset requests'` → 3）；
  - `pnpm exec vitest run src/views/MemoriesView.test.ts src/components/project/ProjectMemory.test.ts src/components/settings/MemorySwitchesTab.test.ts` → `Test Files 3 passed (3)`、`Tests 16 passed (16)`；
  - `go test -tags fts5 ./pkg/gateway -count=1 -v -run '^TestMemories'` → exit 0，`--- PASS:` **21**，`--- FAIL:` 0，`no tests to run` 0；
  - `go test -tags fts5 ./pkg/gateway ./pkg/architecture -count=1` → `ok .../pkg/gateway 39.341s`、`ok .../pkg/architecture 9.893s`，`EXIT=0`；`go vet -tags fts5 ./pkg/gateway` exit 0；`gofmt -l` 无输出；
  - `pnpm exec vue-tsc --noEmit --incremental false` → exit 0，`error TS` 0（新测试里的 `config` 参数靠 `axios.defaults.adapter` 的上下文类型推断，不需要额外注解）。
  - 主检出未受任何影响：作者只在 `/tmp` 副本跑上述命令，主检出只新增本计划文件。

### 第 1 轮独立冷读评审（VERDICT: APPROVE，无 findings）

- **独立评审员（未参与起草，qkey/deepseek-flash）**：`VERDICT: APPROVE`，`FINDINGS: NONE`。评审在 `/tmp` 自建干净副本实跑全部核查，主仓只读未改，自有 `/tmp/cr610-review` 已删。
- **结构/范围**：`replay.py --list-blocks` 12 块（测试块 1–3 连续在前 `K_red=3`；生产块 4–12 在后 `K_total=12`）；全部块目标 ⊆ 4 个固定 In scope 文件；Scope/Drift/Done 的路径清单一致。
- **红态（干净副本 `--upto-block 3`）**：Go `-run '^TestMemories'` → exit=1，`--- FAIL:`=6、`--- PASS:`=15、无 build failed、无 `no tests to run`，6 条失败均为行为断言；vitest `api.test.ts` → exit=1，`Tests 2 failed | 42 passed (44)`（两条均为行为断言，非 TypeError）。
- **绿态（干净副本全量 12 块）**：`Tests 44 passed (44)`（整文件）；单跑 `-t 'memory reset requests'` → `3 passed | 41 skipped (44)`（adapter 复原有隔离，无顺序依赖/污染）；Go `-run '^TestMemories'` → `PASS=21 FAIL=0`；`go test ./pkg/gateway` ok（33.859s）、`./pkg/architecture` ok（11.805s，快照未变）；`gofmt -l` 空、`go vet ./pkg/gateway` exit 0；前端三个记忆组件测试 `16 passed`；`vue-tsc --noEmit --incremental false` exit 0、0 TS 错且 `tsbuildinfo` md5 未变；webview `vue-tsc` exit 0（`MemoriesSettingsPage.vue` 调新签名不受影响）。
- **Done criteria 实跑**：全部 grep/计数（`^func TestMemories`=21、7 函数精确模式=7、`use {"scope":"all"}`=0、两条新 400 文案各 1、`memory store rows were reset but file cleanup failed`=1、`6*memory.MemoryFileMaxBytes`=1、`trailing JSON content`=2、`request body too large`=2、`filepath.ToSlash(filepath.Clean(rel))`=1、`{ scope: body.scope, session_id: body.sessionId }`=1、`memory reset requires an explicit scope`=1、`^describe(`=13、`^  it(`=44 等）在最终回放树逐条实测等于期望；`api.test.ts` diff 纯追加；未触碰 `handleMemoriesSettings`/死封装/`MemorySwitchesTab.vue`。
- **Mutation 反证（3 条，恢复后复绿）**：①删第二次 `decoder.Decode(&trailing)` → `TestMemoriesFileWriteRefusesTrailingJSON` 1 FAIL；②线缆预算改回 1× → `TestMemoriesFileWriteAcceptsEscapedNonASCIIContent` 1 FAIL；③`api.ts` 无参 reject 改回 `{}` → vitest `memory reset requests` 首条 FAIL。
- **评审结论**：`APPROVE`（full round = 1，无 finding，无需闭环轮）。未跑项：全仓 `./...`、Windows 真机、真实模型会话（与作者自验的未跑项一致）。
- **批级顺手修正（626 冷读 CR626-01 同型）**：worktree 准备循环原为 `third_party/*`，会在被跟踪的 `third_party/silk/` 真实目录内落出 `third_party/silk/silk` 未跟踪软链；已改为只对取回件 `libtokenizers`/`pdfium` 做 `[ -e ] || ln -sfn`（不改任何回放块与红绿计数）。

## 执行记录（2026-12-29）

- **评审**：**APPROVE**（0 修订轮）。F15 焦点 7 PASS、F16 焦点 3 PASS、`-run '^TestMemories'` 21 PASS；`pkg/gateway` `ok 18.642s`、`pkg/architecture` `ok 3.131s`；前端 `vitest` 4 文件 60 passed、`vue-tsc --noEmit` 零报错、tsbuildinfo 未污染；11 项 grep 门全中，`api.test.ts` 纯追加（删除行 0）。
- **执行者**：`qkey/DeepSeek-Flash@max`，worktree `.worktrees/exec-610-memories-reset-api`，提交 `4c498d68`（`fix(memory): require session_id on session reset and budget escaped file writes`）。
- **收口**：ff-only 落 dev `4c498d68`（未 push）；worktree/分支已删。
- **裁决**：执行器报告 `banned` grep = 1，reviewer 核实是 git hunk 头标签（`@@ … func writeMemoriesSettings(...)`），`^[+-]` 改动行 0 命中，不算越界。
