# Plan 620: 修复 /memories/settings 部分生效、线程 0 行假成功与读旧值（F17）

- **Generated and delivered by**: qkey/deepseek-flash@max
- **Review rounds**: 1
- **Last review conclusion**: APPROVE（第 1 轮冷读 APPROVE；CR620-01/02/03 focused 复核 CLOSED）

> **Executor instructions**: 按 Step 0 → Step 4 顺序逐步执行，一次只应用一个 Step 里的补丁块；每一步的 **Verify** 都要真跑并把命令输出对照「期望」逐条确认（计数、退出码、失败测试名/失败行文本）。任何 STOP 条件触发时**立即停止并原样报告**（贴完整输出），不得自行发挥、不得用别的方式绕过（例如放宽断言、去掉测试、改别的文件）。只许改 `Scope` 里列出的 5 个文件；不要改 `plans/README.md`，不要改本计划文件（状态由 reviewer 维护）。绝不 `git stash`、绝不 `git checkout --` 丢弃他人改动、绝不 push。

> **Drift check (run first)**: 先跑
> ```bash
> git status --porcelain -- pkg/gateway/memories_api.go pkg/gateway/memories_api_test.go pkg/memory/store.go pkg/memory/store_test.go pkg/memory/instruction_test.go
> ```
> 再把下文 `Current state` 的每段摘录与目标文件里的对应函数逐段比对（只认内容，不认行号：本计划引用的 `file:line` 只作参考，前置计划或主树未提交的 Excerpt 修复都可能移动行号）。`Depends on` 的两个前置计划（610 改 `pkg/gateway/memories_api.go` 的 reset/文件写入部分，611 改 `pkg/memory/store.go` 的重置与水位部分）已经合入你的 worktree，因此 `handleMemoriesReset`、`persistedConfig`/`withConfigSection`/`failConfigSection`、`ResetScope` 必须都在；`pkg/gateway/memories_api.go` 的 `handleMemoriesSettings` 必须仍是「GET 读 `s.liveCfg()`、POST 先写 features 再写线程、失败直接 409」这个版本；`pkg/memory/store.go` 的 `SetThreadMemoryMode` 必须仍是「只在 `mode == ThreadMemoryEnabled` 时 `SELECT`、`UPDATE` 结果丢弃」这个版本。摘录与文件内容对不上（不是行号移动，而是代码不同）→ 触发 STOP 1。主仓工作区那份未提交的「Recall 未引用 Excerpt 改多行」修复与你的 5 个文件零交集：从 `7d193fea` 切出的干净 worktree 不含它属**预期**，本计划任何块都不碰 `excerptOf` 及其相邻区域。

## Status

- **Priority**: P1
- **Effort**: M
- **Risk**: MED（改一个 HTTP 设置端点的写入顺序与 HTTP 状态/文案契约，并让 `pkg/memory` 的 `SetThreadMemoryMode` 对 0 行返回错误；两处都有跨调用方影响面，需要按 Test plan 逐条回归）
- **Depends on**: `plans/610-memories-reset-and-file-write-api.md`（已 APPROVE：`memories_api.go` 的 reset/file 写入契约与 `api.ts`）、`plans/611-memory-reset-extraction-watermark.md`（已 APPROVE：`pkg/memory/store.go` 的 `ResetScope`/水位/纪元门）
- **Category**: bug
- **Planned at**: commit `7d193fea`（dev，2026-12-28；基线树含 610 全部 12 块 + 611 最终 9 块前置补丁与主树未提交 Excerpt 修复）

## Owner decisions

本批已定死的契约（执行器**不得**再二选一，全部逐字照做）：

1. **GET 与 POST 同一口径（读存储值）**：`GET /memories/settings` 的答案一律来自 `persistedConfig`（`fb_config` 的 `features` 段 + 文件里的启动段），与 POST 的响应同源；缺 `Env`/`Env.SQL` → `503` 且 body 逐字 `memory settings unavailable`；读本身出错 → `500` 且 body 为 `err.Error()`。**不要**再读 `s.liveCfg()`（进程运行时快照）。
2. **一次请求要么两侧都变、要么两侧都不变**：POST 的「开关」（`features.memories`）与「线程模式」（`fb_sessions.memory_mode`）是两个先后落地的写（不同事务，零 schema 改动），因此**先写开关、再写线程；线程写失败（任何错误）必须把 `features.memories` 写回本请求开始前的旧值**（旧值取 `withConfigSection` 回调里读到的 `cfg.Features.Memories` 原值，`nil` 就写回 `nil`，让 `features` 段回到没有该键的状态）。写回是**条件写回**：只有在当前存储值仍等于本次请求写入的值（`cfg.Features.Memories != nil && *cfg.Features.Memories == *req.FeatureEnabled`）时才写回 `previous`，若已被并发成功的另一个保存改过就**不动**（保留那个更新的值）；写回用 `context.WithoutCancel(r.Context())`（请求被取消/超时不能让写回失败），主写回仍用 `r.Context()`。写回本身失败 → 返回 `500`，body 逐字为 `"<线程错误>; the memory switch could not be put back: <写回错误>"`（两个错误都不吞）。
3. **线程不存在的错误与状态码**：`pkg/memory/store.go` 新增并导出
   ```go
   var ErrThreadNotFound = errors.New("会话不存在")
   ```
   `SetThreadMemoryMode` 在 `fb_sessions` 里查不到「本 store 主 agent 名下的该线程」时（`mode` 是 `enabled` 还是 `disabled` 都一样）返回该哨兵原值（不包装）。handler 把它映射为 `404`、body 逐字 `会话不存在`；`ErrBatchProjectUsesNoMemory` 映射为 `409`、body 为它自己的文案 `后台跑批项目不使用记忆`；其余错误（DB 错、未绑定 agent）映射为 `500`、body 为 `err.Error()`。**不得**保留旧的「任何线程错误都 409」。
4. **存在性判定用 `SELECT`，不用 `RowsAffected()`**：三方言语义不同——SQLite 的 `sqlite3_changes()` 计「WHERE 匹配到的行」（同值更新仍返回 1），PostgreSQL 返回被 UPDATE 处理的行数，而 **MySQL（`go-sql-driver/mysql`，`pkg/state/db.go` 的 `mysqlServerConfigFromURL` 没有设 `ClientFoundRows`）默认返回「值真正改变的行数」**：把线程从 `disabled` 再存一次 `disabled` 会得到 `0`，会被误判成「线程不存在」。所以判定一律走已有多方言常量 `memThreadProjectTypeSQL` 的 `SELECT ... FROM fb_sessions WHERE id=? AND agent_id=?`（`sql.ErrNoRows` → `ErrThreadNotFound`）。
5. **只带 `thread_id` 不带 `feature_enabled` 是 400**：线程模式只能由开关值推导，推不出来就拒绝，不再静默 200 空操作。状态码 `400`，body 逐字 `feature_enabled is required when thread_id is given`，且两侧都不改。
6. **旧的 0 行假成功断言必须更新，不是放宽缺陷断言**：`pkg/memory/instruction_test.go` 的 `TestThreadMemoryModeIsTenantScoped` 原断言 `globex.SetThreadMemoryMode(ctx, "acme-thread", ThreadMemoryEnabled)` 返回 `nil`，钉的正是 F17 的缺陷行为（WHERE 不匹配 0 行仍报成功）。主控已裁决把该测试文件纳入 In scope：只把这一处期望改成 `errors.Is(err, ErrThreadNotFound)`，并**强化**为 `enabled` 与 `disabled` 两个方向都必须是 `ErrThreadNotFound`，同时保留「acme 的 `memory_mode` 仍是 `disabled`」的断言；该文件其它内容一字不动。

## Why this matters

设置页的「记忆」开关是这个产品唯一的一处记忆总闸。现在同一个端点有三处会说谎：把总闸关掉时如果同时带了一个不存在（或属于别的 agent）的会话 id，接口先改了总闸再返回 200，而那个会话其实什么都没变；总闸或会话触发规则（后台跑批）时接口返回 409/失败，但总闸已经被落库；保存成功后再读一次设置，读到的却是本进程启动时的那份快照（旧值），页面于是把刚保存的状态显示反。用户会以为「已经关了」而记忆仍在写，或以为「保存没生效」而反复保存。修后：读与写同一口径、拒绝即零改动、未知会话明确 404，管理面看到的开关与存储一致。

## Root cause and evidence

复现（只应用本计划 Step 1 的测试块、生产代码未改时；作者在 `/private/tmp` 隔离树里实跑。机械复现：`python3 /tmp/memory-plans-gen/mktree.py /tmp/<你的树> --from-tree /private/tmp/memory-plans-gen/base/for-620 --go` 后 `python3 /tmp/memory-plans-gen/replay.py --plan plans/620-memories-settings-atomic-contract.md --tree /tmp/<你的树> --upto-block 1` 只落测试块；等价地，在你的 worktree 里做完 Step 1 后直接跑）：

```bash
TREE=<你的 /tmp 隔离树或 worktree 根>; cd "$TREE" && \
export PKG_CONFIG_PATH="$TREE/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)" && \
FOREBRAIN_HOME="$TREE/.home" GOTMPDIR="$TREE/.gotmp" CGO_ENABLED=1 \
go test -tags fts5 ./pkg/gateway -count=1 -v \
  -run '^(TestMemoriesSettingsGetAnswersStoredSwitchNotRuntime|TestMemoriesSettingsWriteIsVisibleToTheNextRead|TestMemoriesSettingsGetNeedsAStateDatabase|TestMemoriesSettingsUnknownThreadChangesNothing|TestMemoriesSettingsBatchThreadRefusalLeavesSwitchUnchanged|TestMemoriesSettingsThreadIDNeedsTheSwitch|TestMemoriesSettingsStoreFailureWritesNothing)$'
```

实测 `exit=1`，`--- FAIL:` 7 条、`--- PASS:` 0 条，逐条原文（`grep -E '^(--- (PASS|FAIL)|    memories)'`）：

```
    memories_api_test.go:208: GET answered the running process's switch (enabled=true) body="{\"settings\":{\"enabled\":true}}\n"
--- FAIL: TestMemoriesSettingsGetAnswersStoredSwitchNotRuntime (0.01s)
    memories_api_test.go:228: the read answered "{\"settings\":{\"enabled\":true}}\n" after the write answered "{\"settings\":{\"enabled\":false}}\n"
--- FAIL: TestMemoriesSettingsWriteIsVisibleToTheNextRead (0.01s)
    memories_api_test.go:243: status=200 body="{\"settings\":{\"enabled\":false}}\n"
--- FAIL: TestMemoriesSettingsGetNeedsAStateDatabase (0.00s)
    memories_api_test.go:258: status=200 body="{\"settings\":{\"enabled\":false}}\n"
--- FAIL: TestMemoriesSettingsUnknownThreadChangesNothing (0.01s)
    memories_api_test.go:301: a refused thread switch left the memory switch on
--- FAIL: TestMemoriesSettingsBatchThreadRefusalLeavesSwitchUnchanged (0.01s)
    memories_api_test.go:332: status=200 body="{\"settings\":{\"enabled\":true}}\n"
--- FAIL: TestMemoriesSettingsThreadIDNeedsTheSwitch (0.01s)
    memories_api_test.go:355: status=409 body="sql: database is closed\n"
--- FAIL: TestMemoriesSettingsStoreFailureWritesNothing (0.03s)
```

逐环因果链（`path:line` 为基线树实测位置；符号名是主锚点）：

1. **读旧值**：`pkg/gateway/memories_api.go:23` `func (s *Server) handleMemoriesSettings` 的 GET 分支第 26 行是
   `writeMemoriesSettings(w, memory.SettingsFromConfig(s.liveCfg())) // liveCfg: runtime snapshot (plan 217) — must not be persistedConfig`。
   `liveCfg()`（`pkg/gateway/server.go:560`）返回 `s.Env.Deps.Config()`，即进程启动时装配的运行时配置；而写入落在 `fb_config`（`withConfigSection` → `pkg/gateway/api_extra_settings.go:107` → `pkg/process/config_db.go:568` `UpdateRootSection` → `state.ConfigStore.UpdateSection`，下一次回合的配置同步才采用）。
   因此 POST 之后 GET 仍读到旧值：红态 `the read answered "enabled":true after the write answered "enabled":false`。同一路径下没有 `Env.SQL` 时 GET 还回 200 + `{"enabled":false}`（`SettingsFromConfig(nil)` 的零值），把「读不到」说成「记忆已关」（红态 `TestMemoriesSettingsGetNeedsAStateDatabase`）。
   竞争解释排除：不是缓存——`ComposedPersistedConfig`（`pkg/process/config_db.go:517`）每次都读 `fb_config`；实测红态显示 GET 根本没走存储。
2. **部分生效**：POST 分支 `pkg/gateway/memories_api.go:50-58` 先 `withConfigSection(r.Context(), "features", …)` 落库 `features.memories`，`:59-70` 才调 `SetThreadMemoryMode`，失败时 `:67` 直接 `http.Error(w, err.Error(), http.StatusConflict)` 返回，**没有把 `features.memories` 写回**。两个写不是同一事务：前者走 `UpdateSection` 的 `BEGIN IMMEDIATE` 事务，后者走 `dbx.Exec`（SQLite 单语句隐式事务；MySQL/PG 是自带短事务取全局写锁）。红态：batch 会话被 409 拒绝后 `ComposedPersistedConfig().EffectiveFeatures().Memories` 实测为 `true`（`a refused thread switch left the memory switch on`）；DB 不可用时 409 之后总闸同样是改过的。
3. **线程 0 行假成功**：`pkg/memory/store.go:401` `func (s *Store) SetThreadMemoryMode(ctx, threadID, mode string) error`，`:412-425` 只在 `mode == ThreadMemoryEnabled` 时 `SELECT project_type FROM fb_sessions WHERE id=? AND agent_id=?`（`memThreadProjectTypeSQL`，`store.go:26`），`:427` 的
   `_, err = dbx.Exec(ctx, s.DB, memThreadModeSQL.For(dbx.DialectOf(s.DB)), mode, threadID, agentID)`（`memThreadModeSQL`，`store.go:31`）
   把 `sql.Result` 丢掉：WHERE 匹配 0 行不是错误，函数返回 `nil`；`mode == ThreadMemoryDisabled` 时更是连存在性都不查。于是不存在的 `thread_id`、或属于别的 agent 的线程，都让 handler 走成功分支（红态 `status=200`，且总闸已被改成 `false`）。租户隔离由此只是「没改到」而不是「被告知不存在」：`pkg/memory/instruction_test.go:1417` 的 `TestThreadMemoryModeIsTenantScoped` 断言 `err == nil`，钉的正是这个 0 行假成功。
4. **只带 `thread_id` 被静默忽略**：`memoriesSettingsRequest` 的两个字段在 `:44`（store 前置）、`:50`（写开关）、`:59`（写线程）三处都用 `req.FeatureEnabled != nil && strings.TrimSpace(req.ThreadID) != ""` 一起判断，所以只给 `thread_id` 时三个分支全不进，返回 200 + 存储值（红态 `status=200 body="{\"settings\":{\"enabled\":true}}"`），用户以为改了这个会话的记忆。
5. **为什么修法不是检查 `RowsAffected()`**：`dbx.Exec`（`pkg/state/dbx/tx.go:144`）确实返回 `sql.Result`，但行数语义三方言不一致：SQLite 计匹配行（同值更新仍为 1）、PostgreSQL 计被处理行数，而 MySQL 驱动在未设 `ClientFoundRows` 时计「真正改变的行数」——`pkg/state/db.go:211` `mysqlServerConfigFromURL` 只设了 `ParseTime`/`InterpolateParams`/`MultiStatements`/字符集与 `transaction_isolation`，没有 `ClientFoundRows`，所以「把已是 `disabled` 的线程再存一次 `disabled`」在 MySQL 上返回 0。若用 `RowsAffected()==0 → 不存在`，MySQL 上重复保存同一值会被误拒为 404。故存在性判定改用已有的 `memThreadProjectTypeSQL` 的 `SELECT`（三方言都写了译文，零新 SQL 字面量），`UPDATE` 的结果仍按原样只取 `err`。

## Current state

目标文件角色：`pkg/gateway/memories_api.go` 是 gateway 的记忆 HTTP 面（设置、reset、文件读写）；`pkg/gateway/memories_api_test.go` 是它的测试；`pkg/memory/store.go` 是记忆状态库（`fb_memory_*` 与 `fb_sessions.memory_mode` 的唯一写入方）；`pkg/memory/store_test.go`（与 `pkg/memory/instruction_test.go`）是它的测试。以下摘录均在基线树 `for-620`（含 610/611 补丁）实读。

`pkg/gateway/memories_api.go` — 请求体与 handleMemoriesSettings（GET 读 liveCfg、POST 先写开关再写线程、失败即返 409）：

```go
type memoriesSettingsRequest struct {
	FeatureEnabled *bool  `json:"feature_enabled"`
	ThreadID       string `json:"thread_id"`
}

func (s *Server) handleMemoriesSettings(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeMemoriesSettings(w, memory.SettingsFromConfig(s.liveCfg())) // liveCfg: runtime snapshot (plan 217) — must not be persistedConfig
	case http.MethodPost:
		if s == nil || s.Env == nil || s.Env.SQL == nil {
			http.Error(w, "memory settings unavailable", http.StatusServiceUnavailable)
			return
		}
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
		if req.FeatureEnabled != nil && strings.TrimSpace(req.ThreadID) != "" && (s.MemoryStore == nil || s.MemoryStore.DB == nil) {
			http.Error(w, "memory settings unavailable", http.StatusServiceUnavailable)
			return
		}
		// The switch is stored in features.memories (plan 188 W10, one switch
		// since plan 205): the change lands on the next turn's configuration
		// sync; nothing reloads here.
		if req.FeatureEnabled != nil {
			if err := s.withConfigSection(r.Context(), "features", func(cfg *appcfg.Root) error {
				value := *req.FeatureEnabled
				cfg.Features.Memories = &value
				return nil
			}); err != nil {
				failConfigSection(w, err)
				return
			}
		}
		if req.FeatureEnabled != nil && strings.TrimSpace(req.ThreadID) != "" && s.MemoryStore != nil {
			mode := memory.ThreadMemoryDisabled
			if *req.FeatureEnabled {
				mode = memory.ThreadMemoryEnabled
			}
			if err := s.MemoryStore.SetThreadMemoryMode(r.Context(), req.ThreadID, mode); err != nil {
				http.Error(w, err.Error(), http.StatusConflict)
				return
			}
		}
		// The answer reports what was stored, not what the running process
		// still holds: the next turn adopts it.
		stored, err := s.persistedConfig(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeMemoriesSettings(w, memory.SettingsFromConfig(&stored))
	default:
		http.Error(w, "method", http.StatusMethodNotAllowed)
	}
}
```

`pkg/memory/store.go` — `memThreadProjectTypeSQL`/`memThreadModeSQL` 的现成三方言译文（`store.go:26-35`），以及 `SetThreadMemoryMode`（存在性只查 enabled 分支，UPDATE 结果丢弃）：

```go
	memThreadProjectTypeSQL = dbx.SQL{
		SQLite:   `SELECT project_type FROM fb_sessions WHERE id=? AND agent_id=?`,
		MySQL:    `SELECT project_type FROM fb_sessions WHERE id=? AND agent_id=?`,
		Postgres: `SELECT project_type FROM fb_sessions WHERE id=$1 AND agent_id=$2`,
	}
	memThreadModeSQL = dbx.SQL{
		SQLite:   `UPDATE fb_sessions SET memory_mode=? WHERE id=? AND agent_id=?`,
		MySQL:    `UPDATE fb_sessions SET memory_mode=? WHERE id=? AND agent_id=?`,
		Postgres: `UPDATE fb_sessions SET memory_mode=$1 WHERE id=$2 AND agent_id=$3`,
	}
```

```go
var ErrBatchProjectUsesNoMemory = errors.New("后台跑批项目不使用记忆")

// sessionProjectTypeBatch mirrors state.ProjectTypeBatch. This package does not
// import state, so the one value it must recognise is repeated here.
const sessionProjectTypeBatch = "batch"

// SetThreadMemoryMode flips one conversation's memory switch.
//
// A batch project's conversation is the one case this refuses: it is born
// disabled (the birth INSERT in pkg/state resolves the project type it is filed
// under), and this is the only path that could turn it back on — which would
// hand the extraction and phase-2 queries a batch transcript to remember. The
// switch that disables memory on such a conversation is allowed, since a caller
// storing the value the session already has is not a widening.
func (s *Store) SetThreadMemoryMode(ctx context.Context, threadID, mode string) error {
	if s == nil || s.DB == nil {
		return nil
	}
	threadID = strings.TrimSpace(threadID)
	mode = strings.TrimSpace(mode)
	if threadID == "" {
		return fmt.Errorf("thread_id is required")
	}
	if !ValidThreadMemoryMode(mode) {
		return fmt.Errorf("invalid memory mode %q", mode)
	}
	agentID, err := s.agent()
	if err != nil {
		return err
	}
	if mode == ThreadMemoryEnabled {
		var projectType string
		switch err := s.DB.QueryRowContext(ctx, memThreadProjectTypeSQL.For(dbx.DialectOf(s.DB)), threadID, agentID).Scan(&projectType); {
		case errors.Is(err, sql.ErrNoRows):
		case err != nil:
			return err
		case projectType == sessionProjectTypeBatch:
			return ErrBatchProjectUsesNoMemory
		}
	}
	_, err = dbx.Exec(ctx, s.DB, memThreadModeSQL.For(dbx.DialectOf(s.DB)), mode, threadID, agentID)
	return err
}
```

`pkg/memory/settings.go`（**不改**，只作语义锚点）：`SettingsFromConfig`（`settings.go:15`）与 `Enabled`（`settings.go:38`）决定 `{"settings":{"enabled":bool}}`；`Enabled(cfg)` = `cfg.EffectiveFeatures().Memories`，而 `FeaturesSection.Memories` 为 `nil` 时默认 `true`（`pkg/config/config.go:175-186` `EffectiveFeatures`，`boolValue(f.Memories, true)`）——所以测试里 `WithDepsConfig(&appcfg.Root{})` 代表「进程启动时开关 = 开」，可与存储值清楚区分。

`pkg/gateway/api_extra_settings.go`（**不改**，只作调用面锚点）：`persistedConfig`（`:91`，读文件 + `fb_config`，`fs.ErrNotExist` 视为空 root）、`withConfigSection`（`:107`，转 `env.UpdateRootSection`）、`failConfigSection`（`:135`，`InvalidSectionError` → 400，其余 → 500）。`pkg/gateway/server.go:560` `liveCfg()` 返回 `s.Env.Deps.Config()`。

`pkg/gateway/memories_api_test.go` 现有 settings 测试（2 个，本计划不改它们，只在其后追加）：`TestMemoriesSettingsValidRequestUpdatesConfig`（POST `{"feature_enabled":false}` → 200，`memories.max_unused_days` 保留）与 `TestMemoriesSettingsStrictJSONAndStorePrecondition`（未知字段/尾随 JSON → 400；`{"thread_id":"thread","feature_enabled":false}` 无 store → 503 且配置未变）。用到的真实 helper（`pkg/gateway/api_routes_test.go`）：`seedConfigDocument(t, db, doc)`（`ParseRootYAML` + 逐段写 `fb_config`）、`configSectionRow(t, db, section)`（读 `fb_config.value_json`）、`seedConfigRoot`、`seedConfigUpsertSQL`。测试文件已 import `context`/`encoding/json`/`net/http`/`net/http/httptest`/`os`/`path/filepath`/`strings`/`testing`/`time`/`appcfg`/`memory`/`process`/`run`/`state`/`testkit`/`require`（本计划追加的测试不需要新增 import）。

`pkg/memory/store_test.go` 的真实 helper：`newTestStore(t)`（`store_test.go:26`，agent = `main`）、`newTestStoreForAgent(t, agentID)`（`:31`）、`insertMemoryThread(t, store, id, mode, source, updatedAt)`（`:41`）、`insertMemoryThreadForAgent(...)`（`:46`，直插 `fb_sessions`）、常量 `testAgentID = "main"`、`testCwd = "/project"`；文件现 import `context`/`path/filepath`/`testing`/`time`/`state`/`dbx`（本计划需补 `errors`）。

`pkg/memory/settings_test.go`（**不改**）：`TestSetThreadMemoryModeRefusesBatchSessions`（`:78`）建一个 `ProjectTypeBatch` 项目 + `EnsureAt(ctx, "batch-run", "batch-run", SessionBirth{ProjectID: project.ID})` 的会话，断言 enabled 被拒（含中文文案 `后台跑批项目不使用记忆`）且 `memory_mode` 仍 `disabled`，再断言 `ThreadMemoryDisabled` 存储成功返回 `nil`——本计划修复后这两条仍成立（线程存在）。

`pkg/memory/instruction_test.go`（**在 In scope，只改一处期望**）：`TestThreadMemoryModeIsTenantScoped`（`:1413-1427`）用 `twoTenantStores(t)`（`instruction_test.go:1299`，同一 DB 上 `NewStore(db,"acme")` 与 `NewStore(db,"globex")`）插入 `acme` 的 `acme-thread`，然后 `globex.SetThreadMemoryMode(ctx, "acme-thread", ThreadMemoryEnabled)`，原断言 `if err := ...; err != nil { t.Fatal(err) }`，再读 `memory_mode` 断言仍是 `disabled`。该文件 import 里**没有** `errors`（`context`/`encoding/json`/`fmt`/`os`/`path/filepath`/`strconv`/`strings`/`testing`/`time` + `appcfg`/`state`/`dbx`），需要补一行。

`SetThreadMemoryMode` 全仓调用点（`grep -rn 'SetThreadMemoryMode' --include=*.go pkg cmd` 实测，共 4 处调用）：生产仅 `pkg/gateway/memories_api.go:66`；测试 `pkg/memory/settings_test.go:90`、`:102`（`batch-run` 线程真实存在）与 `pkg/memory/instruction_test.go:1417`（另一租户线程，唯一受 0 行返错影响的断言，本计划按 Owner decisions 第 6 条更新）。`pkg/process`、`pkg/run`、`pkg/tui`、`cmd/**` 无调用点。

项目约定：Go 代码 `gofmt` 干净（`gofmt -l` 无输出）；Conventional Commits（`fix(memory): ...`），提交 `git commit -s`（DCO）并带 footer `Executed-by: <UI footer 模型显示名>@<effort>`；用户可见错误文案不用说教、不暴露内部字段/工具名/JSON 片段、不用中点 `·`；测试不用 `t.Skip` 掩盖失败；服务端返回的 HTTP body 用 `http.Error`（带换行）。

## Commands you will need

先在你的 worktree 根准备（`MAIN_CHECKOUT` 由派发方给出主检出绝对路径，**不要**在脚本里写死用户名路径；本计划不需要 `frontend/node_modules`，因为不改前端）：

```bash
# 在派发方给的 worktree（形如 .worktrees/plan-620）根执行
MAIN_CHECKOUT=<主检出绝对路径>
mkdir -p pkg/gateway/dist third_party .gotmp .home
cp -R "$MAIN_CHECKOUT/pkg/gateway/dist/." pkg/gateway/dist/
for lib in libtokenizers pdfium; do [ -e "third_party/$lib" ] || ln -s "$MAIN_CHECKOUT/third_party/$lib" "third_party/$lib"; done
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export FOREBRAIN_HOME="$PWD/.home" GOTMPDIR="$PWD/.gotmp" CGO_ENABLED=1
go env GOOS GOARCH   # 确认 PKG_CONFIG_PATH 指向的目录存在
```

| Purpose | Command | Expected on success |
| --- | --- | --- |
| 格式 | `gofmt -l pkg/gateway/memories_api.go pkg/gateway/memories_api_test.go pkg/memory/store.go pkg/memory/store_test.go pkg/memory/instruction_test.go` | 无输出 |
| 静态检查 | `go vet -tags fts5 ./pkg/memory ./pkg/gateway` | 无输出、退出码 0 |
| 新增设置面测试（7 条） | 见下方代码块 A | `exit=0`、`--- PASS:` 恰 9（含既有 2 条）、`--- FAIL:` 0、`no tests to run` 0 |
| 线程模式测试（4 条） | 见下方代码块 B | `exit=0`、`--- PASS:` 恰 4、`--- FAIL:` 0、`no tests to run` 0 |
| 设置面回归 | `go test -tags fts5 ./pkg/gateway -count=1` | `ok  github.com/forebrain-harness/forebrain-harness/pkg/gateway`、退出码 0 |
| 记忆包回归 | `go test -tags fts5 ./pkg/memory -count=1` | `ok  github.com/forebrain-harness/forebrain-harness/pkg/memory`、退出码 0 |
| 架构门禁（含 SQL 快照） | `go test -tags fts5 ./pkg/architecture -count=1` | `ok  github.com/forebrain-harness/forebrain-harness/pkg/architecture`、退出码 0 |

代码块 A（设置面测试；`-run` 正则必须放在代码块里，不要写进表格）：

```bash
go test -tags fts5 ./pkg/gateway -count=1 -v \
  -run '^TestMemoriesSettings' > /tmp/p620-settings.log 2>&1; echo "exit=$?"
grep -c '^--- PASS:' /tmp/p620-settings.log   # 9
grep -c '^--- FAIL:' /tmp/p620-settings.log   # 0
grep -c 'no tests to run' /tmp/p620-settings.log   # 0
```

代码块 B（线程模式测试）：

```bash
go test -tags fts5 ./pkg/memory -count=1 -v \
  -run '^(TestSetThreadMemoryModeStoresTheSwitch|TestSetThreadMemoryModeRefusesThreadsThisAgentDoesNotOwn|TestSetThreadMemoryModeRefusesBatchSessions|TestThreadMemoryModeIsTenantScoped)$' \
  > /tmp/p620-thread.log 2>&1; echo "exit=$?"
grep -c '^--- PASS:' /tmp/p620-thread.log   # 4
grep -c '^--- FAIL:' /tmp/p620-thread.log   # 0
grep -c 'no tests to run' /tmp/p620-thread.log   # 0
```

红态验证（Step 1 之后，`--upto-block 1` 的等价物）：把代码块 A 的 `-run` 换成下面这一行，期望 `exit=1`、`--- FAIL:` 恰 7、`--- PASS:` 0：

```bash
go test -tags fts5 ./pkg/gateway -count=1 -v \
  -run '^(TestMemoriesSettingsGetAnswersStoredSwitchNotRuntime|TestMemoriesSettingsWriteIsVisibleToTheNextRead|TestMemoriesSettingsGetNeedsAStateDatabase|TestMemoriesSettingsUnknownThreadChangesNothing|TestMemoriesSettingsBatchThreadRefusalLeavesSwitchUnchanged|TestMemoriesSettingsThreadIDNeedsTheSwitch|TestMemoriesSettingsStoreFailureWritesNothing)$' \
  > /tmp/p620-red.log 2>&1; echo "exit=$?"
grep -c '^--- FAIL:' /tmp/p620-red.log   # 7
grep -c '^--- PASS:' /tmp/p620-red.log   # 0
```

## Scope

**In scope**（只许修改这 5 个文件）：

- `pkg/gateway/memories_api.go`
- `pkg/gateway/memories_api_test.go`
- `pkg/memory/store.go`
- `pkg/memory/store_test.go`
- `pkg/memory/instruction_test.go`

**Out of scope**（不要碰）：

- `plans/README.md` 与本计划文件 `plans/620-memories-settings-atomic-contract.md`（状态由 reviewer 维护）。
- `pkg/memory/settings.go`（`SettingsFromConfig`/`Enabled` 不改：GET 的口径靠 handler 换数据源解决，不动语义函数）。
- `pkg/gateway/api_extra_settings.go`、`pkg/gateway/server.go`（`persistedConfig`/`withConfigSection`/`failConfigSection`/`liveCfg` 原样使用，不改它们的契约）。
- `pkg/process/**`、`pkg/state/**`（`UpdateRootSection`/`ComposedPersistedConfig`/`fb_sessions` 的 schema 与 SQL 常量一律不动：本计划零 schema 改动、零新 SQL 字面量）。
- `pkg/config/**`（`EffectiveFeatures` 默认值不改）。
- `frontend/**`、`editors/**`（`frontend/src/lib/api.ts` 的 `memorySettings`/`updateMemorySettings` 与设置页 UI 不在本计划；前端 400 的展示属后续）。
- 兄弟计划负责的文件：`plans/610`（`memories_api.go` 的 reset/文件写入部分、`api.ts`）、`plans/611`（`pkg/memory/store.go` 的 `Reset`/`ResetScope`/水位与 `jobs.go`/`pipeline.go`）、`plans/627`（`pkg/memory/recall.go`、`pkg/state/session_store.go`）——这些文件里的其它区域与其测试不要改；本计划在 `store.go` 只动 `memThreadModeSQL` 下方 `SetThreadMemoryMode` 与其上紧邻的错误声明区。
- `pkg/memory/settings_test.go`、`pkg/memory/jobs_test.go`、`pkg/memory/pipeline_test.go`、`pkg/gateway/api_routes_test.go` 等其它测试文件（它们为只读参照；本计划只用它们已有的 helper）。

## Git workflow

在派发方提供的 worktree（形如 `.worktrees/plan-620`，不要自己创建/删除 worktree）内工作。**固定两个提交，顺序与内容照此，不要合并成一个、不要多分**（每个提交都要能通过 `scripts/check-commit-message.sh`，都用 `git commit -s` 并带 footer `Executed-by: qkey/deepseek-flash@max`）：

1. **提交一（只含块 1：`pkg/gateway/memories_api_test.go` 的测试块）** —— `test(memory): pin the settings atomic contract`。该提交自身可编译（只加了 helper 与 7 个测试函数），提交后 `go test -tags fts5 ./pkg/gateway -count=1 -run '^(TestMemoriesSettingsGetAnswersStoredSwitchNotRuntime|TestMemoriesSettingsWriteIsVisibleToTheNextRead|TestMemoriesSettingsGetNeedsAStateDatabase|TestMemoriesSettingsUnknownThreadChangesNothing|TestMemoriesSettingsBatchThreadRefusalLeavesSwitchUnchanged|TestMemoriesSettingsThreadIDNeedsTheSwitch|TestMemoriesSettingsStoreFailureWritesNothing)$'` 必须红（7 FAIL / 0 PASS）——这就是红态在历史里的落点。
2. **提交二（块 2、3、4、5、6、7：`pkg/memory/store.go` + `pkg/memory/instruction_test.go` + `pkg/memory/store_test.go` + `pkg/gateway/memories_api.go`）** —— `fix(memory): refuse unknown threads in SetThreadMemoryMode and keep settings atomic`。块 2 的 `ErrThreadNotFound` 必须先于块 3/4/5/6 对该符号的引用落地，所以 3/4/5/6 跟着生产块一起进提交二，提交二之后 `go vet`、Commands 段落的代码块 A/B 与 `./pkg/gateway`、`./pkg/memory`、`./pkg/architecture` 三个整包必须全绿。

**永不 push、永不 merge 到用户分支**，不要 `git stash`，不要 `git checkout --` 丢弃任何人的改动。

## Steps

### Step 0: 核实基线与漂移检查（不改代码）

在 worktree 根执行（`export PKG_CONFIG_PATH=... FOREBRAIN_HOME=... GOTMPDIR=... CGO_ENABLED=1` 已按 Commands 段落设置）：

```bash
git status --porcelain -- pkg/gateway/memories_api.go pkg/gateway/memories_api_test.go pkg/memory/store.go pkg/memory/store_test.go pkg/memory/instruction_test.go
grep -c 'writeMemoriesSettings(w, memory.SettingsFromConfig(s.liveCfg()))' pkg/gateway/memories_api.go
grep -c '^func (s \*Server) handleMemoriesSettings' pkg/gateway/memories_api.go
grep -c '^func (s \*Server) handleMemoriesReset' pkg/gateway/memories_api.go
grep -c '^func (s \*Server) persistedConfig' pkg/gateway/api_extra_settings.go
grep -c '^func (s \*Server) withConfigSection' pkg/gateway/api_extra_settings.go
grep -c '^func failConfigSection' pkg/gateway/api_extra_settings.go
grep -c '^func (s \*Store) ResetScope' pkg/memory/store.go
grep -c '^func (s \*Store) SetThreadMemoryMode' pkg/memory/store.go
grep -c 'ErrBatchProjectUsesNoMemory = errors.New' pkg/memory/store.go
grep -c 'if mode == ThreadMemoryEnabled {' pkg/memory/store.go
grep -c 'ErrThreadNotFound' pkg/memory/store.go
grep -c '^func TestMemoriesSettings' pkg/gateway/memories_api_test.go
grep -c '^func Test' pkg/memory/store_test.go
grep -c '^func TestThreadMemoryModeIsTenantScoped' pkg/memory/instruction_test.go
grep -c '^func TestSetThreadMemoryModeRefusesBatchSessions' pkg/memory/settings_test.go
grep -rn 'SetThreadMemoryMode' --include=*.go pkg cmd | grep -v '^pkg/memory/store.go' | wc -l
```

期望输出（作者在基线树实跑值，按上面顺序）：`git status` 为空（干净 worktree；若列出这 5 个文件说明有人已改过 → STOP 1）；`1`、`1`、`1`、`1`、`1`、`1`、`1`、`1`、`1`、`1`、`0`、`2`、`8`、`1`、`1`、`6`（最后一条是 `SetThreadMemoryMode` 除 `pkg/memory/store.go` 之外的引用行数：`pkg/memory/settings_test.go` 4 行（注释 + 函数声明 + 2 处调用）+ `pkg/memory/instruction_test.go` 1 行 + `pkg/gateway/memories_api.go` 1 行 = 6；若数值更大，先看是不是多了别的调用方 → STOP 4）。

再逐段对照上文 `Current state` 的 4 段摘录（`handleMemoriesSettings` 全文、`memThreadProjectTypeSQL`/`memThreadModeSQL`、`SetThreadMemoryMode` 全文、`TestThreadMemoryModeIsTenantScoped` 头 4 行），内容一致即通过。

**Verify**: 上述每条计数与期望逐一相等，`git status` 为空。

### Step 1: 新增回归测试（此步不改生产代码，必须先红）

只应用下面这 1 个 EDIT 块（测试块，追加 helper `memoriesSettingsServer`/`memoriesSettingsAnswer` 与 7 个测试函数到 `pkg/gateway/memories_api_test.go`）。**本步结束后累计补丁块数 = 1（这是 K_red；主控/评审可用 `python3 /tmp/memory-plans-gen/replay.py --plan <本计划> --tree <副本树> --upto-block 1` 机械验证到第 1 块为红态）**。

<!-- EDIT pkg/gateway/memories_api_test.go -->
Find:
```go
	if raw, err := os.ReadFile(configPath); err != nil || string(raw) != original {
		t.Fatalf("config file changed before store precondition: %q (%v)", raw, err)
	}
	if row := configSectionRow(t, db, "memories"); !strings.Contains(row, `"max_unused_days":30`) {
		t.Fatalf("stored section changed before store precondition: %s", row)
	}
}

// memoriesFilesServer builds a server with a real memory store, FTS index and
```
Replace:
```go
	if raw, err := os.ReadFile(configPath); err != nil || string(raw) != original {
		t.Fatalf("config file changed before store precondition: %q (%v)", raw, err)
	}
	if row := configSectionRow(t, db, "memories"); !strings.Contains(row, `"max_unused_days":30`) {
		t.Fatalf("stored section changed before store precondition: %s", row)
	}
}

// memoriesSettingsServer builds the settings surface over one state database
// holding the given forebrain.yaml document: the file is on disk, its sections
// are seeded into the state database, and the memory store is bound to that
// same database for the primary agent "main". The runtime configuration the
// server holds is the empty root — the switch a fresh process starts on — so a
// read of the stored value can be told apart from a read of the running one.
func memoriesSettingsServer(t *testing.T, document string) (*Server, *memory.Store) {
	t.Helper()
	home := t.TempDir()
	configPath := filepath.Join(home, "forebrain.yaml")
	if err := os.WriteFile(configPath, []byte(document), 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(home, "state.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	seedConfigDocument(t, db, document)
	env := (&process.Environment{Deps: &run.Deps{}, Root: home, ConfigPath: configPath, SQL: db}).WithDepsConfig(&appcfg.Root{})
	store := memory.NewStore(db, "main")
	return &Server{Home: home, Env: env, MemoryStore: store}, store
}

func memoriesSettingsAnswer(t *testing.T, recorder *httptest.ResponseRecorder) memory.Settings {
	t.Helper()
	var answer struct {
		Settings memory.Settings `json:"settings"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &answer); err != nil {
		t.Fatalf("body=%q: %v", recorder.Body.String(), err)
	}
	return answer.Settings
}

// TestMemoriesSettingsGetAnswersStoredSwitchNotRuntime pins what the settings
// page draws its toggle from: the stored switch, the same value a write
// answers with, never the switch the running process still holds. A process
// started with memory on would otherwise keep answering "on" for its whole
// life, whatever the settings page saved.
func TestMemoriesSettingsGetAnswersStoredSwitchNotRuntime(t *testing.T) {
	server, _ := memoriesSettingsServer(t, "features:\n  memories: false\n")
	recorder := httptest.NewRecorder()
	server.handleMemoriesSettings(recorder, httptest.NewRequest(http.MethodGet, "/memories/settings", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status=%d body=%q", recorder.Code, recorder.Body.String())
	}
	if settings := memoriesSettingsAnswer(t, recorder); settings.Enabled {
		t.Fatalf("GET answered the running process's switch (enabled=%v) body=%q", settings.Enabled, recorder.Body.String())
	}
}

// TestMemoriesSettingsWriteIsVisibleToTheNextRead pins that the write and the
// read answer with one value: a save followed by a read must not show the
// switch it replaced.
func TestMemoriesSettingsWriteIsVisibleToTheNextRead(t *testing.T) {
	server, _ := memoriesSettingsServer(t, "features:\n  memories: true\n")
	write := httptest.NewRecorder()
	server.handleMemoriesSettings(write, httptest.NewRequest(http.MethodPost, "/memories/settings", strings.NewReader(`{"feature_enabled":false}`)))
	if write.Code != http.StatusOK {
		t.Fatalf("write status=%d body=%q", write.Code, write.Body.String())
	}
	read := httptest.NewRecorder()
	server.handleMemoriesSettings(read, httptest.NewRequest(http.MethodGet, "/memories/settings", nil))
	if read.Code != http.StatusOK {
		t.Fatalf("read status=%d body=%q", read.Code, read.Body.String())
	}
	if read.Body.String() != write.Body.String() {
		t.Fatalf("the read answered %q after the write answered %q", read.Body.String(), write.Body.String())
	}
	if settings := memoriesSettingsAnswer(t, read); settings.Enabled {
		t.Fatalf("the saved switch reads as enabled=%v body=%q", settings.Enabled, read.Body.String())
	}
}

// TestMemoriesSettingsGetNeedsAStateDatabase pins the one precondition a
// settings read has: with no state database there is nothing to read the
// switch from, and an empty answer must not be passed off as "memory off".
func TestMemoriesSettingsGetNeedsAStateDatabase(t *testing.T) {
	server := &Server{Home: t.TempDir()}
	recorder := httptest.NewRecorder()
	server.handleMemoriesSettings(recorder, httptest.NewRequest(http.MethodGet, "/memories/settings", nil))
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("status=%d body=%q", recorder.Code, recorder.Body.String())
	}
	if got := strings.TrimSpace(recorder.Body.String()); got != "memory settings unavailable" {
		t.Fatalf("body=%q, want the unavailable message", got)
	}
}

// TestMemoriesSettingsUnknownThreadChangesNothing pins the answer a thread id
// no conversation of this agent owns gets: refused, and neither half of the
// save landed.
func TestMemoriesSettingsUnknownThreadChangesNothing(t *testing.T) {
	server, store := memoriesSettingsServer(t, "features:\n  memories: true\nmemories:\n  max_unused_days: 30\n")
	recorder := httptest.NewRecorder()
	server.handleMemoriesSettings(recorder, httptest.NewRequest(http.MethodPost, "/memories/settings", strings.NewReader(`{"feature_enabled":false,"thread_id":"missing-thread"}`)))
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("status=%d body=%q", recorder.Code, recorder.Body.String())
	}
	if got := strings.TrimSpace(recorder.Body.String()); got != "会话不存在" {
		t.Fatalf("body=%q, want the not-found message", got)
	}
	stored, err := server.Env.ComposedPersistedConfig(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !stored.EffectiveFeatures().Memories {
		t.Fatal("a refused save turned the memory switch off")
	}
	if row := configSectionRow(t, store.DB, "features"); !strings.Contains(row, `"memories":true`) {
		t.Fatalf("stored features section changed by a refused save: %s", row)
	}
	if row := configSectionRow(t, store.DB, "memories"); !strings.Contains(row, `"max_unused_days":30`) {
		t.Fatalf("stored section changed by a refused save: %s", row)
	}
}

// TestMemoriesSettingsBatchThreadRefusalLeavesSwitchUnchanged pins the batch
// rule on the settings surface: a batch project's conversation is refused, and
// the switch stored a moment earlier is put back, so the refusal leaves the
// switch as it was.
func TestMemoriesSettingsBatchThreadRefusalLeavesSwitchUnchanged(t *testing.T) {
	server, store := memoriesSettingsServer(t, "features:\n  memories: false\n")
	ctx := context.Background()
	project, err := state.NewProjectStore(store.DB, "main").Create(ctx, state.CreateProjectInput{Name: "batch", Root: t.TempDir(), ProjectType: state.ProjectTypeBatch})
	require.NoError(t, err)
	require.NoError(t, state.NewSessionStore(store.DB, "main").EnsureAt(ctx, "batch-run", "batch-run", state.SessionBirth{ProjectID: project.ID}))
	recorder := httptest.NewRecorder()
	server.handleMemoriesSettings(recorder, httptest.NewRequest(http.MethodPost, "/memories/settings", strings.NewReader(`{"feature_enabled":true,"thread_id":"batch-run"}`)))
	if recorder.Code != http.StatusConflict {
		t.Fatalf("status=%d body=%q", recorder.Code, recorder.Body.String())
	}
	if got := strings.TrimSpace(recorder.Body.String()); got != "后台跑批项目不使用记忆" {
		t.Fatalf("body=%q, want the batch rule's message", got)
	}
	stored, err := server.Env.ComposedPersistedConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if stored.EffectiveFeatures().Memories {
		t.Fatal("a refused thread switch left the memory switch on")
	}
	var mode string
	if err := store.DB.QueryRowContext(ctx, `SELECT memory_mode FROM fb_sessions WHERE id='batch-run'`).Scan(&mode); err != nil {
		t.Fatal(err)
	}
	if mode != memory.ThreadMemoryDisabled {
		t.Fatalf("memory_mode=%q, want %q", mode, memory.ThreadMemoryDisabled)
	}
}

// TestMemoriesSettingsThreadIDNeedsTheSwitch pins what a request naming a
// conversation but no switch means: no mode can be derived for the
// conversation, so it is refused instead of answered as a save that did
// nothing.
func TestMemoriesSettingsThreadIDNeedsTheSwitch(t *testing.T) {
	server, store := memoriesSettingsServer(t, "features:\n  memories: true\n")
	ctx := context.Background()
	require.NoError(t, state.NewSessionStore(store.DB, "main").Ensure(ctx, "s-thread", "s-thread"))
	modeOf := func() string {
		t.Helper()
		var mode string
		if err := store.DB.QueryRowContext(ctx, `SELECT memory_mode FROM fb_sessions WHERE id='s-thread'`).Scan(&mode); err != nil {
			t.Fatal(err)
		}
		return mode
	}
	before := modeOf()
	recorder := httptest.NewRecorder()
	server.handleMemoriesSettings(recorder, httptest.NewRequest(http.MethodPost, "/memories/settings", strings.NewReader(`{"thread_id":"s-thread"}`)))
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status=%d body=%q", recorder.Code, recorder.Body.String())
	}
	if got := strings.TrimSpace(recorder.Body.String()); got != "feature_enabled is required when thread_id is given" {
		t.Fatalf("body=%q, want the switch-required message", got)
	}
	if after := modeOf(); after != before {
		t.Fatalf("memory_mode=%q after the refused request, want %q", after, before)
	}
}

// TestMemoriesSettingsStoreFailureWritesNothing pins that a failure on the
// conversation half of a save leaves the switch as it was stored: either both
// halves land or neither does.
func TestMemoriesSettingsStoreFailureWritesNothing(t *testing.T) {
	server, store := memoriesSettingsServer(t, "features:\n  memories: true\n")
	ctx := context.Background()
	closed, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "closed.sqlite"))
	require.NoError(t, err)
	require.NoError(t, closed.Close())
	server.MemoryStore = memory.NewStore(closed, "main")
	recorder := httptest.NewRecorder()
	server.handleMemoriesSettings(recorder, httptest.NewRequest(http.MethodPost, "/memories/settings", strings.NewReader(`{"feature_enabled":false,"thread_id":"s-thread"}`)))
	if recorder.Code != http.StatusInternalServerError {
		t.Fatalf("status=%d body=%q", recorder.Code, recorder.Body.String())
	}
	stored, err := server.Env.ComposedPersistedConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !stored.EffectiveFeatures().Memories {
		t.Fatal("a failed save turned the memory switch off")
	}
	if row := configSectionRow(t, store.DB, "features"); !strings.Contains(row, `"memories":true`) {
		t.Fatalf("stored features section changed by a failed save: %s", row)
	}
}

// memoriesFilesServer builds a server with a real memory store, FTS index and
```

**Verify**: 先 `gofmt -l pkg/gateway/memories_api_test.go`（应无输出），再跑红态命令（Commands 段落最后一段代码块）。期望：`exit=1`、`--- FAIL:` 恰 7、`--- PASS:` 0、`no tests to run` 0，且失败行文本逐字匹配下列 7 条（顺序可能不同）：

- `GET answered the running process's switch (enabled=true) body="{\"settings\":{\"enabled\":true}}\n"` — `TestMemoriesSettingsGetAnswersStoredSwitchNotRuntime`
- `the read answered "{\"settings\":{\"enabled\":true}}\n" after the write answered "{\"settings\":{\"enabled\":false}}\n"` — `TestMemoriesSettingsWriteIsVisibleToTheNextRead`
- `status=200 body="{\"settings\":{\"enabled\":false}}\n"` — `TestMemoriesSettingsGetNeedsAStateDatabase`
- `status=200 body="{\"settings\":{\"enabled\":false}}\n"` — `TestMemoriesSettingsUnknownThreadChangesNothing`
- `a refused thread switch left the memory switch on` — `TestMemoriesSettingsBatchThreadRefusalLeavesSwitchUnchanged`
- `status=200 body="{\"settings\":{\"enabled\":true}}\n"` — `TestMemoriesSettingsThreadIDNeedsTheSwitch`
- `status=409 body="sql: database is closed\n"` — `TestMemoriesSettingsStoreFailureWritesNothing`

顺带确认这一状态（第 1 块）下 `go test -tags fts5 ./pkg/memory -count=1` 仍然 `ok`（红只红在新测试上）。任何编译失败（`build failed`）或 `[no tests to run]` 都**不算**通过 → STOP 6。

### Step 2: 生产块 —— `SetThreadMemoryMode` 认「线程不属于本 agent」并改为 SELECT 判存在性

只应用下面这 1 个 EDIT 块（`pkg/memory/store.go`：新增 `ErrThreadNotFound` 哨兵、把存在性判定从 `if mode == ThreadMemoryEnabled { SELECT }` 改为对所有 mode 先 `SELECT project_type`，`sql.ErrNoRows` → `ErrThreadNotFound`，batch 规则只在 `enabled` 时生效；`UPDATE` 结果仍只取 `err`）。

<!-- EDIT pkg/memory/store.go -->
Find:
```go
var ErrBatchProjectUsesNoMemory = errors.New("后台跑批项目不使用记忆")

// sessionProjectTypeBatch mirrors state.ProjectTypeBatch. This package does not
// import state, so the one value it must recognise is repeated here.
const sessionProjectTypeBatch = "batch"

// SetThreadMemoryMode flips one conversation's memory switch.
//
// A batch project's conversation is the one case this refuses: it is born
// disabled (the birth INSERT in pkg/state resolves the project type it is filed
// under), and this is the only path that could turn it back on — which would
// hand the extraction and phase-2 queries a batch transcript to remember. The
// switch that disables memory on such a conversation is allowed, since a caller
// storing the value the session already has is not a widening.
func (s *Store) SetThreadMemoryMode(ctx context.Context, threadID, mode string) error {
	if s == nil || s.DB == nil {
		return nil
	}
	threadID = strings.TrimSpace(threadID)
	mode = strings.TrimSpace(mode)
	if threadID == "" {
		return fmt.Errorf("thread_id is required")
	}
	if !ValidThreadMemoryMode(mode) {
		return fmt.Errorf("invalid memory mode %q", mode)
	}
	agentID, err := s.agent()
	if err != nil {
		return err
	}
	if mode == ThreadMemoryEnabled {
		var projectType string
		switch err := s.DB.QueryRowContext(ctx, memThreadProjectTypeSQL.For(dbx.DialectOf(s.DB)), threadID, agentID).Scan(&projectType); {
		case errors.Is(err, sql.ErrNoRows):
		case err != nil:
			return err
		case projectType == sessionProjectTypeBatch:
			return ErrBatchProjectUsesNoMemory
		}
	}
	_, err = dbx.Exec(ctx, s.DB, memThreadModeSQL.For(dbx.DialectOf(s.DB)), mode, threadID, agentID)
	return err
}
```
Replace:
```go
var ErrBatchProjectUsesNoMemory = errors.New("后台跑批项目不使用记忆")

// ErrThreadNotFound refuses a memory-mode change for a thread id no
// conversation of this store's primary agent answers to. The text is
// user-facing, like the batch rule's: the surfaces that offer the
// single-session toggle print it as it stands. A conversation another agent
// owns answers the same as one that does not exist, which is the tenant
// isolation every statement in this file keeps.
var ErrThreadNotFound = errors.New("会话不存在")

// sessionProjectTypeBatch mirrors state.ProjectTypeBatch. This package does not
// import state, so the one value it must recognise is repeated here.
const sessionProjectTypeBatch = "batch"

// SetThreadMemoryMode flips one conversation's memory switch.
//
// Two cases this refuses. A thread id no conversation of this store's primary
// agent answers to is ErrThreadNotFound: an UPDATE that matched no row is not a
// switch that landed, and a caller told otherwise reports a change it never
// stored. The existence check is this SELECT rather than the UPDATE's
// RowsAffected, which counts changed rows on MySQL: storing the value a
// conversation already has answers 0 there, and an existing conversation would
// read as missing.
//
// A batch project's conversation is the other: it is born disabled (the birth
// INSERT in pkg/state resolves the project type it is filed under), and this is
// the only path that could turn it back on — which would hand the extraction
// and phase-2 queries a batch transcript to remember. The switch that disables
// memory on such a conversation is allowed, since a caller storing the value
// the session already has is not a widening.
func (s *Store) SetThreadMemoryMode(ctx context.Context, threadID, mode string) error {
	if s == nil || s.DB == nil {
		return nil
	}
	threadID = strings.TrimSpace(threadID)
	mode = strings.TrimSpace(mode)
	if threadID == "" {
		return fmt.Errorf("thread_id is required")
	}
	if !ValidThreadMemoryMode(mode) {
		return fmt.Errorf("invalid memory mode %q", mode)
	}
	agentID, err := s.agent()
	if err != nil {
		return err
	}
	var projectType string
	switch err := s.DB.QueryRowContext(ctx, memThreadProjectTypeSQL.For(dbx.DialectOf(s.DB)), threadID, agentID).Scan(&projectType); {
	case errors.Is(err, sql.ErrNoRows):
		return ErrThreadNotFound
	case err != nil:
		return err
	case mode == ThreadMemoryEnabled && projectType == sessionProjectTypeBatch:
		return ErrBatchProjectUsesNoMemory
	}
	_, err = dbx.Exec(ctx, s.DB, memThreadModeSQL.For(dbx.DialectOf(s.DB)), mode, threadID, agentID)
	return err
}
```

**Verify**:
1. `gofmt -l pkg/memory/store.go` 无输出；`go vet -tags fts5 ./pkg/memory` 无输出。
2. `go test -tags fts5 ./pkg/memory -run '^TestSetThreadMemoryModeRefusesBatchSessions$' -count=1 -v > /tmp/p620-batch.log 2>&1; echo $?` → `0`、`--- PASS:` 恰 1、`no tests to run` 0（batch 规则与「存回已是的 disabled 值仍成功」都没被破坏）。
3. 本步的**已知中间红**（下一块就会更新它）：`go test -tags fts5 ./pkg/memory -run '^TestThreadMemoryModeIsTenantScoped$' -count=1 -v` 此时必须**失败**，失败行是 `instruction_test.go:1418` 一带的 `会话不存在`（旧断言要求 `nil`）。若它仍 PASS，说明你的 `ErrThreadNotFound` 没生效 → 回到块的 Replace 核对。除了这一条，`./pkg/memory` 不应该有别的失败。

### Step 3: 测试块 —— 更新被修复改变的旧断言，并新增 `SetThreadMemoryMode` 的两个单测

应用下面 4 个 EDIT 块（顺序：块 3 给 `pkg/memory/instruction_test.go` 补 `errors` import；块 4 更新 `TestThreadMemoryModeIsTenantScoped` 的期望；块 5 给 `pkg/memory/store_test.go` 补 `errors` import；块 6 在其末尾追加两个测试）。**这是修正测试自身对缺陷行为的旧期望 + 补 F17 的 store 级单测，不是放宽缺陷断言**：新断言比旧断言更严（两个方向都必须 `ErrThreadNotFound`，且仍断言另一方 `memory_mode` 未被改）。

<!-- EDIT pkg/memory/instruction_test.go -->
Find:
```go
import (
	"context"
	"encoding/json"
	"fmt"
```
Replace:
```go
import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
```

<!-- EDIT pkg/memory/instruction_test.go -->
Find:
```go
// TestThreadMemoryModeIsTenantScoped stops one agent from toggling memory on
// another agent's conversation, which would enlist it into that agent's
// pipeline.
func TestThreadMemoryModeIsTenantScoped(t *testing.T) {
	acme, globex := twoTenantStores(t)
	ctx := context.Background()
	now := time.Now().Unix()
	insertMemoryThreadForAgent(t, acme, "acme", "acme-thread", ThreadMemoryDisabled, SessionSourceTUI, now-100)

	if err := globex.SetThreadMemoryMode(ctx, "acme-thread", ThreadMemoryEnabled); err != nil {
		t.Fatal(err)
	}
```
Replace:
```go
// TestThreadMemoryModeIsTenantScoped stops one agent from toggling memory on
// another agent's conversation, which would enlist it into that agent's
// pipeline. Every switch on it is refused as not-found — a conversation
// another agent owns answers the same as one that does not exist — and its
// mode stays as it was.
func TestThreadMemoryModeIsTenantScoped(t *testing.T) {
	acme, globex := twoTenantStores(t)
	ctx := context.Background()
	now := time.Now().Unix()
	insertMemoryThreadForAgent(t, acme, "acme", "acme-thread", ThreadMemoryDisabled, SessionSourceTUI, now-100)

	if err := globex.SetThreadMemoryMode(ctx, "acme-thread", ThreadMemoryEnabled); !errors.Is(err, ErrThreadNotFound) {
		t.Fatalf("another tenant's conversation answered %v, want %v", err, ErrThreadNotFound)
	}
	if err := globex.SetThreadMemoryMode(ctx, "acme-thread", ThreadMemoryDisabled); !errors.Is(err, ErrThreadNotFound) {
		t.Fatalf("another tenant's conversation answered %v for the disabling switch, want %v", err, ErrThreadNotFound)
	}
```

<!-- EDIT pkg/memory/store_test.go -->
Find:
```go
import (
	"context"
	"path/filepath"
```
Replace:
```go
import (
	"context"
	"errors"
	"path/filepath"
```

<!-- EDIT pkg/memory/store_test.go -->
Find:
```go
	if title != "Preserved title" || parent != "parent" || window != "window" || mode != threadMemoryPolluted || source != SessionSourceTUI || cwd != "/preserved" || branch != "feature/reset" {
		t.Fatalf("reset changed session metadata: title=%q parent=%q window=%q mode=%q source=%q cwd=%q branch=%q", title, parent, window, mode, source, cwd, branch)
	}
}
```
Replace:
```go
	if title != "Preserved title" || parent != "parent" || window != "window" || mode != threadMemoryPolluted || source != SessionSourceTUI || cwd != "/preserved" || branch != "feature/reset" {
		t.Fatalf("reset changed session metadata: title=%q parent=%q window=%q mode=%q source=%q cwd=%q branch=%q", title, parent, window, mode, source, cwd, branch)
	}
}

// TestSetThreadMemoryModeStoresTheSwitch pins what the settings surface rests
// on: the switch lands on the conversation the store's own agent owns, and
// storing the value a conversation already has stays a success, so repeating a
// save is never answered with a refusal.
func TestSetThreadMemoryModeStoresTheSwitch(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	now := time.Now().Unix()
	insertMemoryThread(t, store, "thread-mode", ThreadMemoryDisabled, SessionSourceTUI, now)
	mode := func() string {
		t.Helper()
		var stored string
		if err := store.DB.QueryRowContext(ctx, dbx.Rebind(dbx.DialectOf(store.DB), `SELECT memory_mode FROM fb_sessions WHERE id=?`), "thread-mode").Scan(&stored); err != nil {
			t.Fatal(err)
		}
		return stored
	}
	if err := store.SetThreadMemoryMode(ctx, "thread-mode", ThreadMemoryEnabled); err != nil {
		t.Fatalf("switching a conversation on: %v", err)
	}
	if got := mode(); got != ThreadMemoryEnabled {
		t.Fatalf("memory_mode=%q, want %q", got, ThreadMemoryEnabled)
	}
	if err := store.SetThreadMemoryMode(ctx, "thread-mode", ThreadMemoryEnabled); err != nil {
		t.Fatalf("storing the value the conversation already has: %v", err)
	}
	if err := store.SetThreadMemoryMode(ctx, "thread-mode", ThreadMemoryDisabled); err != nil {
		t.Fatalf("switching a conversation off: %v", err)
	}
	if got := mode(); got != ThreadMemoryDisabled {
		t.Fatalf("memory_mode=%q, want %q", got, ThreadMemoryDisabled)
	}
}

// TestSetThreadMemoryModeRefusesThreadsThisAgentDoesNotOwn pins the refusal the
// settings surface answers an unknown conversation with: a thread id no row of
// this agent's answers to is ErrThreadNotFound for either switch, another
// agent's conversation included, and the rows stay as they were.
func TestSetThreadMemoryModeRefusesThreadsThisAgentDoesNotOwn(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	now := time.Now().Unix()
	insertMemoryThread(t, store, "thread-mode", ThreadMemoryDisabled, SessionSourceTUI, now)
	other := NewStore(store.DB, "other-agent")
	for _, tc := range []struct {
		name  string
		store *Store
		id    string
		mode  string
	}{
		{name: "no such conversation", store: store, id: "missing-thread", mode: ThreadMemoryEnabled},
		{name: "no such conversation, disabling switch", store: store, id: "missing-thread", mode: ThreadMemoryDisabled},
		{name: "another agent's conversation", store: other, id: "thread-mode", mode: ThreadMemoryEnabled},
		{name: "another agent's conversation, disabling switch", store: other, id: "thread-mode", mode: ThreadMemoryDisabled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.store.SetThreadMemoryMode(ctx, tc.id, tc.mode); !errors.Is(err, ErrThreadNotFound) {
				t.Fatalf("SetThreadMemoryMode(%q, %q)=%v, want %v", tc.id, tc.mode, err, ErrThreadNotFound)
			}
		})
	}
	var stored string
	if err := store.DB.QueryRowContext(ctx, dbx.Rebind(dbx.DialectOf(store.DB), `SELECT memory_mode FROM fb_sessions WHERE id=?`), "thread-mode").Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != ThreadMemoryDisabled {
		t.Fatalf("memory_mode=%q after the refused switches, want %q", stored, ThreadMemoryDisabled)
	}
}
```

**Verify**:
1. `gofmt -l pkg/memory/instruction_test.go pkg/memory/store_test.go` 无输出。
2. 跑 Commands 段落的代码块 B → `exit=0`、`--- PASS:` 恰 4、`--- FAIL:` 0、`no tests to run` 0（4 条：`TestSetThreadMemoryModeStoresTheSwitch`、`TestSetThreadMemoryModeRefusesThreadsThisAgentDoesNotOwn`、`TestSetThreadMemoryModeRefusesBatchSessions`、`TestThreadMemoryModeIsTenantScoped`）。
3. `go test -tags fts5 ./pkg/memory -count=1` → `ok`、退出码 0（整包回归）。

### Step 4: 生产块 —— 设置面：GET 读存储值、POST 全或无、未知线程 404、只带 `thread_id` 400

只应用下面这 1 个 EDIT 块（`pkg/gateway/memories_api.go`：重写 `handleMemoriesSettings`，并在其后加 `threadMemoryModeStatus`）。

<!-- EDIT pkg/gateway/memories_api.go -->
Find:
```go
func (s *Server) handleMemoriesSettings(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeMemoriesSettings(w, memory.SettingsFromConfig(s.liveCfg())) // liveCfg: runtime snapshot (plan 217) — must not be persistedConfig
	case http.MethodPost:
		if s == nil || s.Env == nil || s.Env.SQL == nil {
			http.Error(w, "memory settings unavailable", http.StatusServiceUnavailable)
			return
		}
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
		if req.FeatureEnabled != nil && strings.TrimSpace(req.ThreadID) != "" && (s.MemoryStore == nil || s.MemoryStore.DB == nil) {
			http.Error(w, "memory settings unavailable", http.StatusServiceUnavailable)
			return
		}
		// The switch is stored in features.memories (plan 188 W10, one switch
		// since plan 205): the change lands on the next turn's configuration
		// sync; nothing reloads here.
		if req.FeatureEnabled != nil {
			if err := s.withConfigSection(r.Context(), "features", func(cfg *appcfg.Root) error {
				value := *req.FeatureEnabled
				cfg.Features.Memories = &value
				return nil
			}); err != nil {
				failConfigSection(w, err)
				return
			}
		}
		if req.FeatureEnabled != nil && strings.TrimSpace(req.ThreadID) != "" && s.MemoryStore != nil {
			mode := memory.ThreadMemoryDisabled
			if *req.FeatureEnabled {
				mode = memory.ThreadMemoryEnabled
			}
			if err := s.MemoryStore.SetThreadMemoryMode(r.Context(), req.ThreadID, mode); err != nil {
				http.Error(w, err.Error(), http.StatusConflict)
				return
			}
		}
		// The answer reports what was stored, not what the running process
		// still holds: the next turn adopts it.
		stored, err := s.persistedConfig(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeMemoriesSettings(w, memory.SettingsFromConfig(&stored))
	default:
		http.Error(w, "method", http.StatusMethodNotAllowed)
	}
}
```
Replace:
```go
func (s *Server) handleMemoriesSettings(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		if s == nil || s.Env == nil || s.Env.SQL == nil {
			http.Error(w, "memory settings unavailable", http.StatusServiceUnavailable)
			return
		}
		// The answer reports what is stored — the same value a write answers
		// with — not the switch the running process still holds: the next
		// turn's configuration sync adopts a stored change.
		stored, err := s.persistedConfig(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeMemoriesSettings(w, memory.SettingsFromConfig(&stored))
	case http.MethodPost:
		if s == nil || s.Env == nil || s.Env.SQL == nil {
			http.Error(w, "memory settings unavailable", http.StatusServiceUnavailable)
			return
		}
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
		// A conversation's mode is the switch's value, so a request naming a
		// conversation carries the switch it means to store: without it there
		// is nothing to derive, and answering "saved" would be a lie.
		threadID := strings.TrimSpace(req.ThreadID)
		if threadID != "" && req.FeatureEnabled == nil {
			http.Error(w, "feature_enabled is required when thread_id is given", http.StatusBadRequest)
			return
		}
		if threadID != "" && (s.MemoryStore == nil || s.MemoryStore.DB == nil) {
			http.Error(w, "memory settings unavailable", http.StatusServiceUnavailable)
			return
		}
		// The switch is stored in features.memories (plan 188 W10, one switch
		// since plan 205): the change lands on the next turn's configuration
		// sync; nothing reloads here. What the section held before is kept so
		// a refusal of the conversation half can put it back.
		var previous *bool
		if req.FeatureEnabled != nil {
			if err := s.withConfigSection(r.Context(), "features", func(cfg *appcfg.Root) error {
				if cfg.Features.Memories != nil {
					was := *cfg.Features.Memories
					previous = &was
				}
				value := *req.FeatureEnabled
				cfg.Features.Memories = &value
				return nil
			}); err != nil {
				failConfigSection(w, err)
				return
			}
		}
		if threadID != "" {
			mode := memory.ThreadMemoryDisabled
			if *req.FeatureEnabled {
				mode = memory.ThreadMemoryEnabled
			}
			if err := s.MemoryStore.SetThreadMemoryMode(r.Context(), threadID, mode); err != nil {
				// The switch and the conversation are written one after the
				// other, so a refused or failed conversation half puts the
				// switch back — but only while the switch still holds the
				// value this request stored: a concurrent save that already
				// landed a newer value keeps it. Putting it back runs on a
				// context the caller's cancellation cannot reach, so an
				// aborted request does not decide whether the switch goes
				// back.
				if restoreErr := s.withConfigSection(context.WithoutCancel(r.Context()), "features", func(cfg *appcfg.Root) error {
					if cfg.Features.Memories != nil && *cfg.Features.Memories == *req.FeatureEnabled {
						cfg.Features.Memories = previous
					}
					return nil
				}); restoreErr != nil {
					msg := fmt.Sprintf("%s; the memory switch could not be put back: %s", err.Error(), restoreErr.Error())
					http.Error(w, msg, http.StatusInternalServerError)
					return
				}
				http.Error(w, err.Error(), threadMemoryModeStatus(err))
				return
			}
		}
		// The answer reports what was stored, not what the running process
		// still holds: the next turn adopts it.
		stored, err := s.persistedConfig(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeMemoriesSettings(w, memory.SettingsFromConfig(&stored))
	default:
		http.Error(w, "method", http.StatusMethodNotAllowed)
	}
}

// threadMemoryModeStatus is the answer a refused conversation switch gets: a
// thread id no conversation answers to is not found, the batch rule is a
// conflict with what the conversation may do, and anything else is the server's
// own failure.
func threadMemoryModeStatus(err error) int {
	switch {
	case errors.Is(err, memory.ErrThreadNotFound):
		return http.StatusNotFound
	case errors.Is(err, memory.ErrBatchProjectUsesNoMemory):
		return http.StatusConflict
	default:
		return http.StatusInternalServerError
	}
}
```

**Verify**:
1. `gofmt -l pkg/gateway/memories_api.go` 无输出；`go vet -tags fts5 ./pkg/gateway` 无输出。
2. 跑 Commands 段落的代码块 A → `exit=0`、`--- PASS:` 恰 9、`--- FAIL:` 0、`no tests to run` 0（9 条 = 既有 `TestMemoriesSettingsValidRequestUpdatesConfig`、`TestMemoriesSettingsStrictJSONAndStorePrecondition` + Step 1 的 7 条）。
3. 跑 Commands 段落的代码块 B → 仍 `exit=0`、`--- PASS:` 恰 4（Step 2 的哨兵与 handler 的 404 映射一致）。
4. 整包回归：`go test -tags fts5 ./pkg/gateway -count=1` → `ok`；`go test -tags fts5 ./pkg/memory -count=1` → `ok`；`go test -tags fts5 ./pkg/architecture -count=1` → `ok`（SQL 快照不该变：本计划零新 SQL 字面量）。

## Test plan

新增测试（全部真实 SQLite 状态库 + 真实 `fb_config` 行 + 真实 `SetThreadMemoryMode`，无 fake、无 stub、无 UI mount）：

`pkg/gateway/memories_api_test.go`（参照既有 `TestMemoriesSettingsValidRequestUpdatesConfig` / `TestMemoriesSettingsStrictJSONAndStorePrecondition` 的建库方式：`t.TempDir()` + `state.OpenStateForTest` + `seedConfigDocument` + `process.Environment{ConfigPath, SQL, Deps}.WithDepsConfig(&appcfg.Root{})`）：

1. `TestMemoriesSettingsGetAnswersStoredSwitchNotRuntime` — 缺陷回归（读旧值）：文件/`fb_config` 存 `features.memories: false`，运行时配置为空 root（`EffectiveFeatures().Memories` 默认 `true`）；GET 必须答 `enabled=false`。边界：`liveCfg` 与存储值相反才能区分数据源。
2. `TestMemoriesSettingsWriteIsVisibleToTheNextRead` — 缺陷回归（写后读一致）：POST `{"feature_enabled":false}` → 200，紧接 GET 的 body 必须与 POST 的 body **逐字相同**且 `enabled=false`。
3. `TestMemoriesSettingsGetNeedsAStateDatabase` — 失败路径/前置：`&Server{Home: t.TempDir()}`（无 Env/SQL）GET → 503、body 逐字 `memory settings unavailable`（不再把读不到说成 memory off）。
4. `TestMemoriesSettingsUnknownThreadChangesNothing` — 缺陷回归（0 行假成功）+ 原子性：POST `{"feature_enabled":false,"thread_id":"missing-thread"}` → 404、body 逐字 `会话不存在`；随后 `ComposedPersistedConfig().EffectiveFeatures().Memories` 仍 `true`，`configSectionRow(db,"features")` 含 `"memories":true`，`configSectionRow(db,"memories")` 仍含 `"max_unused_days":30`（回滚不碰别的段）。
5. `TestMemoriesSettingsBatchThreadRefusalLeavesSwitchUnchanged` — 缺陷回归（部分生效）+ 补偿写回：种子 `memories: false`，建 `ProjectTypeBatch` 项目与会话 `batch-run`（`EnsureAt`），POST `{"feature_enabled":true,"thread_id":"batch-run"}` → 409、body 逐字 `后台跑批项目不使用记忆`；总闸仍 `false`；`fb_sessions.memory_mode` 仍 `disabled`。
6. `TestMemoriesSettingsThreadIDNeedsTheSwitch` — 边界/契约：只带 `{"thread_id":"s-thread"}` → 400、body 逐字 `feature_enabled is required when thread_id is given`；会话 `memory_mode` 请求前后相同（先读后比，不依赖出生默认值）。
7. `TestMemoriesSettingsStoreFailureWritesNothing` — 失败路径（补偿分支的第二条触发面）：把一个 **已关闭** 的状态库包成 `memory.NewStore(closed, "main")` 挂到 `server.MemoryStore`，POST `{"feature_enabled":false,"thread_id":"s-thread"}` → 500、body 含 `database is closed`；总闸仍 `true` 且 `features` 段行仍含 `"memories":true`（说明开关被写回）。
8. 复用/不削弱的既有断言：`TestMemoriesSettingsValidRequestUpdatesConfig`、`TestMemoriesSettingsStrictJSONAndStorePrecondition`（本计划不改其一行；`{"thread_id":"thread","feature_enabled":false}` 无 store 仍必须 503——新代码里「只带 thread_id → 400」的检查排在 store 前置之前，但该请求同时带了 `feature_enabled`，所以仍走到 503）。

`pkg/memory/store_test.go`（参照 `newTestStore`/`insertMemoryThread` 的既有写法与 `TestSetThreadMemoryModeRefusesBatchSessions` 的断言风格）：

9. `TestSetThreadMemoryModeStoresTheSwitch` — 正常路径 + 幂等：对存在线程依次存 `enabled`（读回 `enabled`）、再存一次 `enabled`（必须成功——钉住「同值重复保存不是错误」这条三方言语义，见 Maintenance notes）、再存 `disabled`（读回 `disabled`）。
10. `TestSetThreadMemoryModeRefusesThreadsThisAgentDoesNotOwn` — 缺陷回归（0 行假成功，store 层）：4 个子用例——本 agent 的不存在线程 × `enabled`/`disabled`、另一 agent（`NewStore(store.DB,"other-agent")`）的线程 × `enabled`/`disabled`，都必须 `errors.Is(err, ErrThreadNotFound)`；最后断言那个真实线程的 `memory_mode` 仍是 `disabled`。

`pkg/memory/instruction_test.go`（更新旧期望，强化隔离断言）：

11. `TestThreadMemoryModeIsTenantScoped` — 由 `err == nil` 改为 `errors.Is(err, ErrThreadNotFound)`，并新增第二句对 `ThreadMemoryDisabled` 的同样断言；保留原有「acme 的 `memory_mode` 仍是 `disabled`」检查。

回归包与预期：`./pkg/memory` 全包 `ok`（含 `TestSetThreadMemoryModeRefusesBatchSessions`、611 的 `TestResetLeavesThreadsIntact` 等）；`./pkg/gateway` 全包 `ok`；`./pkg/architecture` 全包 `ok`（`TestSQLiteStatementsUnchanged` 不变，因为零新 SQL 字面量）。不涉及前端、不涉及 `pnpm`。

## Done criteria

- [ ] 改动只在 5 个文件内：`git status --porcelain -- pkg/gateway/memories_api.go pkg/gateway/memories_api_test.go pkg/memory/store.go pkg/memory/store_test.go pkg/memory/instruction_test.go` 之外无本计划产生的文件；`git diff --name-only`（未提交时）只列出这 5 个路径（提交后上述 `git status` 为空，仍需 `git show --stat HEAD` 只含这 5 个文件）。
- [ ] `grep -c '^func TestMemoriesSettings' pkg/gateway/memories_api_test.go` = `9`
- [ ] `grep -c '^func TestSetThreadMemoryMode' pkg/memory/store_test.go` = `2`
- [ ] `grep -c '^func Test' pkg/memory/store_test.go` = `10`
- [ ] `grep -c '!errors.Is(err, ErrThreadNotFound)' pkg/memory/instruction_test.go` = `2`
- [ ] `grep -c 'var ErrThreadNotFound = errors.New("会话不存在")' pkg/memory/store.go` = `1`
- [ ] `grep -c 'return ErrThreadNotFound' pkg/memory/store.go` = `1`
- [ ] `grep -c 'if mode == ThreadMemoryEnabled {' pkg/memory/store.go` = `0`（旧的只在 enabled 时查存在性已消失）
- [ ] `grep -c 'memThreadProjectTypeSQL.For' pkg/memory/store.go` = `1`（仍只有一个调用点，没有重复 SQL）
- [ ] `grep -c 'memThreadModeSQL = dbx.SQL' pkg/memory/store.go` = `1` 且 `git diff -- pkg/memory/store.go` 里 `memThreadModeSQL` 的 SQLite/MySQL/Postgres 三行未变
- [ ] `grep -c 'liveCfg' pkg/gateway/memories_api.go` = `0`
- [ ] `grep -c 'feature_enabled is required when thread_id is given' pkg/gateway/memories_api.go` = `1`
- [ ] `grep -c 'the memory switch could not be put back' pkg/gateway/memories_api.go` = `1`
- [ ] `grep -c '^func threadMemoryModeStatus' pkg/gateway/memories_api.go` = `1` 且 `grep -c 'threadMemoryModeStatus(err)' pkg/gateway/memories_api.go` = `1`
- [ ] `grep -c 'ErrThreadNotFound' pkg/gateway/memories_api.go` = `1`（只有 `threadMemoryModeStatus` 里那处 `errors.Is`）
- [ ] `gofmt -l pkg/gateway/memories_api.go pkg/gateway/memories_api_test.go pkg/memory/store.go pkg/memory/store_test.go pkg/memory/instruction_test.go` 无输出
- [ ] `go vet -tags fts5 ./pkg/memory ./pkg/gateway` 无输出、退出码 0
- [ ] 代码块 A：`exit=0`、`grep -c '^--- PASS:'` = `9`、`grep -c '^--- FAIL:'` = `0`、`grep -c 'no tests to run'` = `0`
- [ ] 代码块 B：`exit=0`、`grep -c '^--- PASS:'` = `4`、`grep -c '^--- FAIL:'` = `0`、`grep -c 'no tests to run'` = `0`
- [ ] `go test -tags fts5 ./pkg/gateway -count=1` 输出 `ok` 且退出码 0
- [ ] `go test -tags fts5 ./pkg/memory -count=1` 输出 `ok` 且退出码 0
- [ ] `go test -tags fts5 ./pkg/architecture -count=1` 输出 `ok` 且退出码 0
- [ ] `git log --format=%B -1` 含 `Signed-off-by:` 与 `Executed-by: qkey/deepseek-flash@max`，且 `./scripts/check-commit-message.sh` 对提交信息通过
- [ ] 未执行 `git stash`、未 push、未 merge：`git reflog show stash` 无本会话新增（或 `git stash list` 为空）

## STOP conditions

1. Step 0 的计数或 `Current state` 摘录与 worktree 里的内容不符（不是行号移动，而是 `handleMemoriesSettings` 已不是「GET 读 `liveCfg` + POST 先写开关后写线程 + 409」的版本，或 `SetThreadMemoryMode` 已含行数/存在性检查，或 `memThreadProjectTypeSQL`/`memThreadModeSQL` 两个常量缺失/变了译文）。
2. 前置计划（610/611）的契约符号缺失：`handleMemoriesReset`、`persistedConfig`、`withConfigSection`、`failConfigSection`、`ResetScope` 任一 grep 计数为 0。
3. 需要改 5 个 In scope 文件之外的文件才能让 Verify 通过（例如 `pkg/memory/settings.go`、`pkg/gateway/api_extra_settings.go`、`pkg/process/**`、`pkg/state/**`、`frontend/**`、`pkg/memory/settings_test.go` 等）——停下来报告，不要越界改。
4. Step 0 发现 `SetThreadMemoryMode` 有新的调用方（`grep -rn 'SetThreadMemoryMode' --include=*.go pkg cmd` 超过已列出的 4 处调用），其行为会被「0 行返错」改变而本计划未覆盖——停下报告。
5. `./pkg/architecture` 失败且失败点是 `TestSQLiteStatementsUnchanged`（`SQLite statements must stay byte-identical`）：本计划零 SQL 字面量改动，出现它说明前置补丁的 SQL 与快照不一致；**不得**擅自再生 `pkg/architecture/testdata/sqlite_sql_snapshot.json`（不在 In scope），停下报告。
6. 同一条 Verify 命令修一次后第二次仍失败（把两次完整输出都贴进报告，不要继续试第三个方案）；红态出现编译失败或 `[no tests to run]` 也算本条。
7. 回归失败点落在非本计划改动的文件/测试上（例如另一计划的 `*_test.go`）——原样上报，不修、不回退、不绕过。
8. 有人提出（或你发现）必须给 `fb_sessions` / `fb_config` 加列、加表、写迁移，或必须造跨包事务，才能满足「要么两侧都变、要么都不变」——本计划零 schema，停下报告。

## Maintenance notes

- **并发与事务边界（为什么是补偿而不是事务）**：`features` 段的写入走 `withConfigSection` → `pkg/process/config_db.go:568 UpdateRootSection` → `state.ConfigStore.UpdateSection`（`BEGIN IMMEDIATE` 事务）；`fb_sessions.memory_mode` 的写入走 `dbx.Exec`（SQLite 单语句隐式事务；MySQL/PG 自带短事务取全局写锁）。两者在 gateway 里是同一个状态库（`pkg/gateway/serve_run.go` 的 `memStore`/`Env.SQL` 同源），但没有共享事务句柄，跨包传事务要改 `pkg/process`/`pkg/state` 的公共 API（Out of scope）。所以契约用「先写开关、后写线程、线程失败把开关写回旧值」的补偿实现，回滚值是同一事务里读到的 `cfg.Features.Memories` 原值（含 `nil`）。
- **补偿窗口**：两个写之间进程崩溃/被 kill 会留下「开关已存、线程未改」；恢复后重发同一请求会收敛（幂等）。补偿是**条件写回**：同一事务里读到当前 `features.memories` 仍等于本次请求写入的值才写回 `previous`，所以「A 线程失败回滚时覆盖掉 B 并发成功写入的新值」这类丢失更新不会发生——B 的值留下，A 的请求照样返回线程错误（此时存储里是 B 的结果，是并发下的正确状态）。残余窗口只剩两种，都不再是「覆盖别人」：① 两个写之间进程被杀（重启后开关是新值、线程未改，重发即收敛）；② 写回本身失败（写回跑在 `context.WithoutCancel(r.Context())` 上，所以调用方中止 XHR 不会让它失败；真失败时返回 500 并把两个错误都写进 body，不吞掉任一个，与 `handleMemoriesReset` 的 `cleanupFailure` 同一直觉，此时开关留在新值、需重发同一请求收敛）。评审必查点：`previous` 必须是 `withConfigSection` 回调里读到的原值，不能在回调外重新读（会和并发写竞争）；条件判据必须是 `*cfg.Features.Memories == *req.FeatureEnabled`（「当前仍是本次写入的值」），不能写成别的比较。
- **三方言行数语义（评审必查）**：`RowsAffected()` 在本仓不可作存在性判据——SQLite 计匹配行、PostgreSQL 计处理行数、MySQL 驱动未设 `ClientFoundRows`（`pkg/state/db.go:211` `mysqlServerConfigFromURL`）时计「真正改变的行数」，同值重复保存返回 0。因此存在性一律走 `memThreadProjectTypeSQL` 的 `SELECT`；`TestSetThreadMemoryModeStoresTheSwitch` 里「再存一次同一值必须成功」就是这条语义的回归钉。
- **延迟与 I/O**：带 `thread_id` 的保存多一次主键 `SELECT`；失败时多一次 `features` 段读改写（补偿）。GET 由一次内存读变成一次 `fb_config` 读 + YAML 文件读（`ComposedPersistedConfig`），这是读写同口径的代价，设置页不是热路径。`./pkg/gateway` 全包实测 22.9s（改前同级），无新增慢测试。
- **失败时的读**：GET 现在要求 `Env`/`Env.SQL`（否则 503）且要求 `ConfigPath` 可用（否则 `persistedConfig` 报错 → 500）；这比旧行为更响，但不再把「读不到」伪装成 `enabled=false`。
- **与 610/611 的边界**：610 的 reset/文件写入语义、611 的 `ResetScope`/水位/纪元门一律不动；本计划在 `store.go` 只动 `SetThreadMemoryMode` 与其上紧邻的错误声明区，不动 `Reset`/`ResetScope`/`jobs.go`/`pipeline.go`，不动 `memThreadModeSQL`（三方言 SQLite/MySQL/Postgres 三行保持字节不变，因此 `sqlite_sql_snapshot.json` 不需要再生）。
- **刻意延后**：`frontend/src/lib/api.ts` 的 `updateMemorySettings(body: { featureEnabled?: boolean; threadId?: string })` 类型仍允许只传 `threadId`（网关会 400），前端改为必填属后续；`ValidThreadMemoryMode` 仍只接受 `enabled`/`disabled`，`polluted` 不经此接口暴露（不在本计划改）。
- **回滚**：`git revert` 两个提交即可，无 schema、无快照、无数据迁移；已写入的 `features.memories` 与 `fb_sessions.memory_mode` 是既有列值，回滚后语义回到旧版（GET 重新读运行时快照）。

## 评审记录

### 起草 dry-run 自验（作者实跑）

- **基线树**：`/private/tmp/memory-plans-gen/base/for-620`（= 610 全部 12 块 + 611 最终 9 块）。作者用了三棵 `/tmp` 树（都用 `python3 /tmp/memory-plans-gen/mktree.py <树> --from-tree /private/tmp/memory-plans-gen/base/for-620 --go` 建）：`/tmp/p620`（开发/绿态/反证）、`/tmp/p620-red`（红态回放）、`/tmp/p620-replay`（全量回放验证）。注：作者建第一棵树时 `base/for-620` 的 `pkg/architecture/testdata/sqlite_sql_snapshot.json` 还是 611 再生之前的旧文件（295 条，与 611 的 SQL 不一致 → `TestSQLiteStatementsUnchanged` 报 `SQLite statements must stay byte-identical: 295 snapshotted, 298 found`），把该文件对齐为 `base/for-620` 当下那份（298 条）后通过；后建的红态树与回放树直接拿到 298 条那份，无需任何处理。本计划零 SQL 字面量改动，故该快照不在 Scope 内。
- **回放（全量）**：`python3 /tmp/memory-plans-gen/replay.py --plan plans/620-memories-settings-atomic-contract.md --tree /tmp/p620-replay` → `OK 620-memories-settings-atomic-contract.md: edits=7 new_files=0 files=pkg/gateway/memories_api.go,pkg/gateway/memories_api_test.go,pkg/memory/instruction_test.go,pkg/memory/store.go,pkg/memory/store_test.go`；回放后的 5 个文件与作者开发树逐个 `diff -q` 全部 `same`（逐字节一致）。
- **红态（`--upto-block 1`，在 `/tmp/p620-red` 独立树上）**：`replay.py … --upto-block 1` → `OK … edits=1 … files=pkg/gateway/memories_api_test.go`；跑红态命令 `exit=1`，`--- FAIL:` 7、`--- PASS:` 0、`no tests to run` 0，7 条失败行原文逐字见 `Root cause and evidence`；同状态 `go test -tags fts5 ./pkg/memory -count=1` 仍 `ok`（红只在新测试上）。无 `build failed`。
- **绿态（全量回放后的 `/tmp/p620-replay`）**：代码块 A → `exit=0`、`--- PASS:` 9（2 条既有 + 7 条新增）、`--- FAIL:` 0、`no tests to run` 0；代码块 B → `exit=0`、`--- PASS:` 4、`--- FAIL:` 0、`no tests to run` 0；`go test -tags fts5 ./pkg/architecture -count=1` → `ok … pkg/architecture 2.563s`；`./pkg/memory` → `ok … 10.253s`；`./pkg/gateway` → `ok … 27.968s`（三者串联 `exit=0`）。作者树 `/tmp/p620` 上同样跑过：gateway 22.930s、memory 10.339s、architecture 5.117s 全 `ok`；`gofmt -l` 5 个文件无输出（两棵树都查过）；`go vet -tags fts5 ./pkg/memory ./pkg/gateway` 无输出、退出码 0。
- **反证（mutation，3 组，均在 `/tmp/p620` 副本上改坏再恢复，恢复后 md5 与改前一致）**：
  1. `pkg/memory/store.go` 把 `case errors.Is(err, sql.ErrNoRows): return ErrThreadNotFound` 改回 `return nil`（即旧的 0 行假成功）→ `TestMemoriesSettingsUnknownThreadChangesNothing` 红：`status=200 body="{\"settings\":{\"enabled\":false}}\n"`；`TestSetThreadMemoryModeRefusesThreadsThisAgentDoesNotOwn` 的 4 个子用例全红。
  2. `pkg/gateway/memories_api.go` 去掉补偿写回（失败直接 `http.Error(..., threadMemoryModeStatus(err))`）→ 3 条原子测试全红：`TestMemoriesSettingsUnknownThreadChangesNothing`（`a refused save turned the memory switch off`）、`TestMemoriesSettingsBatchThreadRefusalLeavesSwitchUnchanged`（`a refused thread switch left the memory switch on`）、`TestMemoriesSettingsStoreFailureWritesNothing`（`a failed save turned the memory switch off`）。
  3. `pkg/gateway/memories_api.go` 的 GET 改回 `memory.SettingsFromConfig(s.liveCfg())` → `TestMemoriesSettingsGetAnswersStoredSwitchNotRuntime`（`GET answered the running process's switch (enabled=true)`）与 `TestMemoriesSettingsWriteIsVisibleToTheNextRead`（`the read answered "{\"settings\":{\"enabled\":true}}\n" after the write answered "{\"settings\":{\"enabled\":false}}\n"`）红。
- **测试片段三问自检**：① helper 签名实读——`seedConfigDocument(t, *sql.DB, string)`、`configSectionRow(t, *sql.DB, string) string`（均在 `pkg/gateway/api_routes_test.go`）、`newTestStore(t) *Store`、`insertMemoryThread(t, *Store, id, mode, source string, updatedAt int64)`、`state.NewProjectStore(db, agentID).Create(ctx, CreateProjectInput{Name, Root, ProjectType})`、`state.NewSessionStore(db, agentID).Ensure(ctx, id, title)` / `.EnsureAt(ctx, id, title, SessionBirth{ProjectID})`、`process.Environment{...}.WithDepsConfig(*appcfg.Root) *process.Environment`、`memory.NewStore(db, agentID)`。② fake/触发前置：无 fake；`WithDepsConfig(&appcfg.Root{})` 明确把运行时开关设为「默认开、字段为 nil」，用来和存储值（`features.memories: false/true`）区分，正是被刻意设置的被测前提；DB 关闭模拟的是真实写失败，不是 stub。③ mount/stub 默认值：无 UI mount、无 stub 顶掉被测对象（测试全部走 `handleMemoriesSettings` 与 `SetThreadMemoryMode` 的真实实现，注入的只有 `*sql.DB` 与 `memory.Store`）。
- **未跑项及原因**：MySQL / PostgreSQL 真库（本机只有 SQLite，三方言行数语义按驱动默认行为 + `pkg/state/db.go` 实读判定，SQL 本身沿用已有的三方言常量且未改）；Windows；`./...` 全仓全量与 TUI 构建（本计划只动 4 个 Go 文件的局部函数，已跑 `./pkg/memory`、`./pkg/gateway`、`./pkg/architecture` 三个相关整包）；前端 `pnpm typecheck`/vitest（未改前端）；真实模型会话与真机 TUI（设置面只在 HTTP 层改动，端到端真实 home 验证留给 reviewer/owner 决定）。
- **临时树**：`/tmp/p620`、`/tmp/p620-red`、`/tmp/p620-replay` 在起草收尾时全部删除；`/tmp/memory-plans-gen/base/`、`replay.py`、`mktree.py`、`plans.json` 未删。主检出只读：除本计划文件外未写入任何仓库文件（`git status --porcelain -- plans/620-memories-settings-atomic-contract.md` 只应有本计划这一个新文件）。

### 冷读评审与 CR620-01..03 清理

- **第 1 轮独立冷读评审**：**APPROVE**（3 条 MINOR：CR620-01/02/03，主控核实成立）。评审核对的要点（与本计划记录一致）：红态 7 FAIL / 0 PASS / 无 build failed / 无 `no tests to run`；绿态 9 PASS（设置面）+ 4 PASS（线程模式）；`./pkg/gateway`、`./pkg/memory`、`./pkg/architecture` 三个整包 `ok`；反证 4 组（3 组起草期 mutation + 1 组评审期重复）；三方言行数语义核验（`pkg/state/db.go` `mysqlServerConfigFromURL` 未设 `ClientFoundRows` → MySQL 判「改变行」的陷阱成立，故用 `SELECT` 而不用 `RowsAffected()`）；中间态唯一红是 `pkg/memory/instruction_test.go:1418` 的 `TestThreadMemoryModeIsTenantScoped`（Step 2 之后、Step 3 更新期望之前），已按 Owner decisions 第 6 条处理，不是放宽缺陷断言。
- **CR620-01（MINOR，补偿写回可能覆盖并发成功写入）清理**：块 7 Replace 的补偿回调由「无条件 `cfg.Features.Memories = previous`」改为**条件写回**：
  ```go
  if cfg.Features.Memories != nil && *cfg.Features.Memories == *req.FeatureEnabled {
      cfg.Features.Memories = previous
  }
  ```
  即只有当前存储值仍是本次请求写入的值才回滚；已被并发成功的保存改过则不动（保留 B 的值，A 的请求仍返回线程错误）。同一契约已写进 `Owner decisions` 第 2 条与 `Maintenance notes` 的「补偿窗口」（并把残余窗口重述为①两写之间崩溃、②写回本身失败，都不再是覆盖别人）。`*req.FeatureEnabled` 的解引用安全：该代码在 `if threadID != ""` 分支内，而此前已 `if threadID != "" && req.FeatureEnabled == nil { 400; return }` 排除 nil（同块内 `if *req.FeatureEnabled` 亦已如此使用）。
- **CR620-02（MINOR，补偿用了可能已取消的请求 ctx）清理**：补偿写回改为 `s.withConfigSection(context.WithoutCancel(r.Context()), "features", …)`，主配置写与线程写仍用 `r.Context()`。`context` 已在 `pkg/gateway/memories_api.go` 的 import 里（无需新增 import，`go vet` 实测无输出）；`context.WithoutCancel` 在本仓已有先例（`pkg/tui/chat_session.go:3455`、`pkg/tui/run.go:4811`、`pkg/assembly/compact_lifecycle.go:55`），`go.mod` 为 `go 1.26.9`。注释与 `Maintenance notes` 同步说明。
- **CR620-03（MINOR，Git workflow 留二选一）清理**：`## Git workflow` 已定死**固定两个提交、删掉条件句**：提交一 `test(memory): pin the settings atomic contract`（只含块 1，自身可编译且红态落点）；提交二 `fix(memory): refuse unknown threads in SetThreadMemoryMode and keep settings atomic`（块 2/3/4/5/6/7——块 2 的 `ErrThreadNotFound` 必须先于 3/4/5/6 的引用落地，故测试期望更新随生产块进提交二，提交二后三包全绿）。两条模板、footer 与 `-s` 均写明。
- **清理后实测（`/tmp/p620c` 新树：`mktree.py … --from-tree base/for-620 --go`，改完删树）**：
  - `replay.py --list-blocks` → 仍 7 块；目标文件 ⊆ 5 个 In scope（`pkg/gateway/memories_api.go`、`pkg/gateway/memories_api_test.go`、`pkg/memory/store.go`、`pkg/memory/store_test.go`、`pkg/memory/instruction_test.go`）；`K_red = 1`、`K_total = 7`。
  - 干净树 `--upto-block 1`（`edits=1`）→ 红态 `exit=1`、`--- FAIL:` 7、`--- PASS:` 0、`no tests to run` 0、`build failed` 0。
  - 全量 7 块（`edits=7`）→ 代码块 A `exit=0` PASS 9 / FAIL 0 / no-tests 0；代码块 B `exit=0` PASS 4 / FAIL 0 / no-tests 0；`./pkg/architecture` `ok 2.695s`、`./pkg/memory` `ok 13.538s`、`./pkg/gateway` `ok 21.395s`（串联 `exit=0`）；`gofmt -l` 5 文件无输出；`go vet -tags fts5 ./pkg/memory ./pkg/gateway` 无输出、`exit=0`。
  - mutation 复验（改坏 → 跑 → 恢复，恢复后 `md5` 一致、`gofmt -l` 空）：**M1** 去掉补偿写回（`_ = previous` + 直接 `http.Error(…, threadMemoryModeStatus(err))`）→ 3 条原子测试全红（`a refused save turned the memory switch off` / `a refused thread switch left the memory switch on` / `a failed save turned the memory switch off`）；**M2** 把补偿 ctx 换回 `r.Context()` → 9 PASS / 0 FAIL（不变，单请求测试触不到取消）；**M3** 去掉条件写回（改回无条件）→ 9 PASS / 0 FAIL（不变，单请求测试里「当前值」必然仍等于刚写入的值）。
  - **CR620-01/02 两条守卫的验证边界（如实记录）**：条件写回与 `WithoutCancel` 都是并发/取消才生效的守卫，handler 内部两次写之间没有可注入的 hook，**无法构造确定性的单测**（要测需把回调抽成公共函数或给 Store 加钩子，超出本计划最小改动）；因此这两条由读码 + M2/M3 反证（删掉守卫测试仍全绿，说明现有测试覆盖不到它们，守卫是纯粹为并发/取消兜底）确认，未假装有测试覆盖。其余 CR620-01 相关行为（失败时开关确实被写回）由 3 条原子测试与 M1 覆盖。
- **本轮临时树**：`/tmp/p620c`（含 `.bak`、日志）在收尾时删除；本轮未创建其它树，未触碰除本计划文件以外的任何仓库文件。

（后续冷读评审记录由 reviewer/advisor 追加）
- **CR620-01..03 focused 闭环（同一评审员）**：`VERDICT: APPROVE`，三条均 `CLOSED`。实跑：块 7 条件写回 `if cfg.Features.Memories != nil && *cfg.Features.Memories == *req.FeatureEnabled { cfg.Features.Memories = previous }` 在回放树 `memories_api.go:101-104`（解引用安全：同分支前有 `req.FeatureEnabled == nil → 400` 守卫）；`context.WithoutCancel(r.Context())` 在补偿调用与回放树中各 1 处、无新 import、`go vet` exit 0；Git workflow 定死两提交无二选一残留；红 7 FAIL/0 PASS、绿代码块 A 9 PASS + B 4 PASS、`./pkg/memory` ok(8.5s)、`./pkg/gateway` ok(22.3s)、`./pkg/architecture` ok(4.0s)、`gofmt` 空；M1 去补偿写回 → 3 条原子测试红（其余 6 PASS）；Done 15 项 grep + `WithoutCancel`=1 全对；仅 5 个 In scope 文件变化；无 `/Users/` 硬编码。评审未跑项：M2/M3（守卫不可确定性单测，作者已如实记录）、MySQL/PG 真库、真机 TUI。

## 执行记录（2026-12-29）

- **评审**：**APPROVE**（0 修订轮）。代码块 A `^TestMemoriesSettings` 9 PASS、代码块 B 线程模式 4 PASS、`pkg/gateway` `ok 20.720s`、`pkg/memory` `ok 11.926s`、`pkg/architecture` `ok 3.928s`；16 条 grep 门全中（`memThreadModeSQL` 方言 SQL 行 diff 为空、`liveCfg` = 0、`threadMemoryModeStatus` 定义与调用各 1）；`git stash list` 0。
- **执行者**：`qkey/DeepSeek-Flash@max`，worktree `.worktrees/exec-620-memories-settings-atomic`，提交 `4905b3d7`（`test(memory): pin the settings atomic contract`）+ `9500a9f7`（`fix(memory): refuse unknown threads in SetThreadMemoryMode and keep settings atomic`）。
- **收口**：ff-only 落 dev `9500a9f7`（未 push）；worktree/分支已删。
- **环境坑（已写入后续简报）**：`GOTMPDIR` 设在 git worktree 内会让 git-aware 的项目测试把临时目录判成 worktree 而假红；reviewer 复跑用 `/tmp` 下的私有 GOTMPDIR 全绿。
