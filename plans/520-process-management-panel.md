# 520 — 后台进程管理面板（TUI + web + VS Code，running 列表 + 停止 + bounded log）

> **Executor instructions**：518 的退出状态机未落地不得开始。严格按步骤验证；手动停止只有在引擎确认 `running:false` 后才能从 UI 移除。完成后由 reviewer 更新索引。

## Status

- **Priority**: P1 · **Effort**: L · **Risk**: HIGH（破坏性停止操作 + 跨 runner 聚合）
- **Planned at**: dev `669681ee`，2026-12-16
- **Depends on**: 518
- **Worktree**: `.worktrees/exec-520-process-panel`，从 518 合并后的 dev tip 创建。

## Binding owner contract

- 三端：TUI、web、VS Code。
- 范围：当前 harness 进程内、main + pooled project runner、跨会话；子 agent 进程骑 conversation runner，因此同一聚合覆盖。
- 只列当前 running；不展示历史 exited，不剪枝 registry，不改变 process 工具 list/log 的既有语义。
- 手动停止杀进程组，不按 PID 另杀；不得触发退出唤醒。
- 不承诺其他 harness 进程或 gateway replica 的列表/stop/log；该限制必须在 UI/文档中明确，不能静默假装已聚合。

## Current state / 复用约束

- `processRegistry.records` 永不删除，`running()` 已过滤 `!handle.Exited()`；面板访问器必须做快照，不能返回历史全部。
- `processKill` 已有 bounded settle/`awaitProcessSettled`；新 API 必须收敛到同一 record-kill helper，不能另写一套只发信号就返回的逻辑。
- `processList` 在 registry 锁外读 record；新增 killReason 时必须同时统一快照同步规则，避免 list/stop race。
- 复用 `RunnerPool.Runners()` + `env.Runner`，不要复制 `sweepToolState` 或 gateway `liveRunners` 造第三份枚举。
- 518 的 seek-tail helper 在 tool 包内共享；log 查询必须经 `tool.State.BackgroundProcessLog`，pkg/process 不得直接访问私有 record。
- 项目 router 参数为 `:id`；控制面 token 中间件继续负责认证，不新增第二套 ACL。

## Design

### A. 引擎访问器

`pkg/tool` 新增：

```go
type ProcessInfo struct {
    ID, PID int
    Command, WorkDir, SessionID, LogPath string
    Running bool
    StartedAtMS int64
    ExitCode, ExitSignal int
    LogBytes int64
    KillReason string
}
```

- `State.BackgroundProcesses() []ProcessInfo`：在 registry 锁内取一致快照，只返回 running，按开始时间/id 稳定排序。
- `State.KillBackgroundProcess(id, reason) (ProcessInfo, error)`：与模型 kill、teardown 共用 helper；固定顺序 `suppress/claim → 锁内写 reason → handle.Kill → bounded await → 最终快照`。
- 已 exited 的 stop 幂等成功并返回 running:false；未知 id 返回统一 not-found；超时仍 running 时返回可识别的 stopping/conflict，而不是成功移除。
- `State.BackgroundProcessLog(id, tailLines) (ProcessLogView, error)`：允许读取已退出但仍在 registry 的日志；同时限制 tail 行数（1..2000）和读取字节（复用 518 的 64 KiB 上限），关闭文件；处理未知 id、文件不存在和超大单行。
- processList 可增加 `kill_reason`，但既有字段/动作不变。

### B. Environment 聚合

`Env.ListBackgroundProcesses()`、`Env.KillBackgroundProcess(id,reason)`、`Env.BackgroundProcessLog(id,tail)`：

- 快照只含 `env.Runner` 与 `env.RunnerPool().Runners()`；nil 安全，pool 锁内取 slice、锁外调用。
- id 在同一 state root 由 O_EXCL 全局分配；stop/log 按 id 在各 State 路由，命中唯一 record。
- 聚合排序/去重规则固定；不得调用 surface 的 Runner.Tools() 自己拼另一份。

### C. REST

- `GET /api/v1/processes`
- `POST /api/v1/processes/:id/stop`，body `{reason?:string}`；reason  trim 后非空、长度 ≤4 KiB，缺省 `stopped by the user from the processes panel`。
- `GET /api/v1/processes/:id/log?tail=N`，N 默认 200、最大 2000。

规定 400（非法 id/参数）、404（未知 id）、409（stop 后仍 running）、200（成功/幂等停止）及一致 JSON error 形状。未认证请求必须被现有 control-plane 规则拒绝。

### D. 三端 UI

**共享 web 组件**：新增 `frontend/src/components/processes/ProcessesPanel.vue`，web route 与 VS Code host 都只是薄壳；共享搜索、排序、确认停止、toast/error、日志详情。VS Code 复用现有 transport/forebrainApi，不新增 RPC 层。

- 只展示 running；支持命令/session 搜索和稳定排序。
- stop 必须确认；收到 `running:false` 才移除，409 显示 stopping，其它错误保留行并反馈。
- live 刷新使用明确 interval + visibilitychange + unmount 清理；隐藏停止、显示立即 refresh；请求不得重叠，失败不清空当前列表。
- 空态 `No background processes running`。

**web**：`ProcessesView.vue` 仅路由壳，注册 `/processes` 与 nav/i18n。

**VS Code**：`App.vue` 增加明确入口/关闭/错误状态，复用共享 ProcessesPanel。

**TUI**：`/processes` slash → `handleProcesses` → `uiPanel{kind:"processes"}`；`pkg/tui/render.go` 与 panel key/action 分派一起接。支持刷新、日志、确认停止；以引擎返回状态为准，不做乐观删除。

## Scope

- `pkg/tool/process_tool.go`、相关测试；如需拆分仅新增同包 `process_access.go` 与测试。
- `pkg/process/process_access.go`（新）及测试；必要时 `runner_pool.go` 仅做复用接线。
- `pkg/gateway/processes_api.go`（新）、路由注册文件及测试。
- `pkg/turn/slash.go`、`pkg/tui/commands.go`、`pkg/tui/run.go`、`pkg/tui/render.go` 及测试。
- `frontend/src/components/processes/ProcessesPanel.vue`（新）及测试、`views/ProcessesView.vue`（新）及测试、router、`App.vue`、`lib/api.ts`、locales。
- `editors/vscode/webview/src/App.vue`、共享 transport/API 接入及测试。
- `plans/README.md`（仅 reviewer）。

不改：518 唤醒逻辑、519 卡、522 离屏语义、process 工具 schema、registry 剪枝、跨 replica 转发、approval/权限语义。

## Commands

```bash
export PATH=/usr/local/go/bin:$PATH
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
gofmt -l cmd pkg third_party plugins
CGO_ENABLED=1 go vet -tags fts5 ./...
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tool ./pkg/process ./pkg/gateway ./pkg/tui ./pkg/turn ./pkg/architecture -count=1
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 -race ./pkg/tool ./pkg/process -run 'TestBackgroundProcess|TestProcess' -count=1
cd frontend && corepack pnpm install --frozen-lockfile && pnpm typecheck && pnpm test
cd frontend && corepack pnpm --filter @forebrain/vscode-webview typecheck && corepack pnpm --filter @forebrain/vscode-webview test
```

## Steps

1. **Drift/依赖**：518 的退出 suppress/claim 与 seek-tail 存在，否则 STOP；从该 dev tip 建 worktree。
2. **先写引擎红测**：running-only、kill 不唤醒、reason 同步、重复 stop、未知 id、bounded settle、list/stop race、64 KiB/行数/超大单行/文件消失。当前访问器不存在时以编译红记录，完成骨架后必须证明行为断言在旧逻辑上会红。
3. **实现统一 kill/snapshot/log**：模型 kill、面板 kill、teardown 复用同一 helper；focused Go + race 绿。
4. **Env/REST**：复用 Runners；覆盖 main+pooled、子 agent、id 路由、认证、400/404/409、tail 上限。
5. **共享 UI + web**：先写搜索/排序/确认/409/错误保留/隐藏停轮询/请求不重叠/卸载清理测试，再实现；web 壳接路由/nav。
6. **VS Code/TUI**：共享组件接入 VS Code；TUI 完成 render 与 key/action 接线和测试。
7. **红/绿反证**：去 suppress，停止后唤醒测试红；去 running 过滤， exited 行测试红；kill 不等待，409/复活测试红；恢复全绿。
8. **门禁与真机**：跑 Commands。起 main 会话与子 agent 两个进程，TUI/web/VS Code 都看到两者；停止其一后确认消失且不产生唤醒 turn，日志可读，隐藏 web 页无继续轮询。三端截图。

## Done criteria

- [ ] Commands 全绿，新增破坏性/并发/失败路径由红转绿。
- [ ] 三端只列当前 harness 的 running；main/pool/subagent 均覆盖。
- [ ] 所有停止入口共享 claim/suppress、reason、进程组 Kill 和 bounded settle；停止不唤醒。
- [ ] UI 仅在 running:false 后移除；409/网络错误不会丢行或假报成功。
- [ ] log 同时受行数与字节限制；route 使用 `:id`；认证和错误响应有全链测试。
- [ ] web 隐藏停止轮询、恢复刷新、无重叠请求、卸载清理有测试。
- [ ] diff 仅 scope；三端截图及“不唤醒”日志齐全。

## STOP / Maintenance

- 需要改 process schema、权限边界或 518 的状态机才能完成 → STOP。
- 需要复制第三份 runner 聚合或让 process 访问 tool 私有 record → STOP，回到本设计。
- owner 若要求跨 replica，另行立计划做认证转发/聚合，不在本计划扩张。
- registry O(n) 历史记录扫描保留为已知限制；只有 owner 改裁才可做剪枝。

## Implementation Status

- **Verdict**：**APPROVE**（2026-12-16；零修订轮；评审方在 worktree 复跑全部 Commands 并读 diff）。
- **Worktree**：`.worktrees/exec-520-process-panel`，分支 `exec-520-process-panel`，基线 `681873d4`（rebase 到 `48135a0f` 后提交 `f0185737`），**未 push**。
- **范围**：26 文件 +3661/−64（pkg/tool/process_access.go 新 + process_tool.go、pkg/process/process_access.go 新、pkg/gateway/processes_api.go 新 + api_extra.go 路由、pkg/turn/slash.go、pkg/tui chat_session/commands/run/render 及测试、frontend ProcessesPanel/ProcessesView/router/App/api/locales、VS Code webview App.vue 及测试）；`git status --porcelain` 空（worktree 的 third_party 软链与 dist 产物是 gitignored）。
- **评审方复跑的 done 判据（worktree 内，HEAD `f0185737`）**：
  - `gofmt -l cmd pkg third_party plugins` 空；`CGO_ENABLED=1 go vet -tags fts5 ./...` exit 0。
  - `go test -tags fts5 ./pkg/tool ./pkg/process ./pkg/gateway ./pkg/tui ./pkg/turn ./pkg/architecture -count=1` → 六包全 ok（tool 24.6s、process 249s、gateway 14.3s、tui 232s、turn 5.9s、architecture 2.8s）。
  - `go test -tags fts5 -race ./pkg/tool ./pkg/process -run 'TestBackgroundProcess|TestProcess' -count=1` → 两包 ok。
  - frontend `pnpm typecheck` 0 错、`pnpm test` 212 files / 1836 tests passed；`corepack pnpm --filter @forebrain/vscode-webview` typecheck 0 错、test 13 files / 189 passed。
- **测试审计**：tool 7 条（running-only 排序、stop suppress 不唤醒 + reason + list kill_reason、幂等/未知 id、bounded settle → ErrProcessStillRunning、list/stop race `-race`、log 64 KiB/行数/超大单行/文件消失/已退出可读）；process 2 条（main+pooled 聚合、面板 stop 不唤醒）；gateway 5 条（main+pooled 列表、stop+reason+log、400/404/409/500 一致 JSON、409 携带 running snapshot、401 认证）；TUI 6 条；web ProcessesPanel 12 条（搜索/排序、空态、scope 文案、确认后仅 running:false 移除、409/running:true 保留 stopping、其它错误保留行、刷新失败保留行、隐藏停轮询+恢复立即刷新+无重叠请求、卸载清理、日志抽屉/错误）；VS Code App 3 条（入口、列表/日志/stop POST、错误与关闭）。
- **实现要点**：`ProcessInfo`/`ProcessLogView`/`BackgroundProcesses`（锁内快照 running-only，log size 锁外）/`KillBackgroundProcess`/`BackgroundProcessLog`；`killProcessRecord` 统一 `processKill`、面板 stop、`KillProcesses`（suppress→reason→进程组 Kill→bounded settle→快照）；`readProcessLogTailWindow` 与 518 共用 64 KiB seek 窗口；`Environment.List/Kill/BackgroundProcessLog` 复用 `env.Runner` + `RunnerPool().Runners()` 并按 id 路由；REST `/api/v1/processes` 三路由走既有 control-plane 认证；web/VS Code 共享 `ProcessesPanel.vue`（3s 轮询 + visibilitychange + unmount 清理 + inFlight 防重叠）；TUI `/processes` 面板列表/详情/确认/日志与刷新。
- **已接受的偏差**：① `pkg/tui/chat_session.go` 不在显式文件清单内，但需要三个 `ChatSession` Panel* 方法作为真实 session 的引擎调用面（否则 `run.go` 的 `processPanelSession` 落不到真实 session），属必要接线，判合理；② `processKillSettleTimeout` 由 const 改 var（仅测试缩短以证明 bounded settle，注释写明生产不改）；③ web log/stop 用 RowAction 图标按钮（与其它表格一致）；④ VS Code 宿主真机截图未做（本环境无 extension host），由 App.test.ts 覆盖；TUI 证据为 tmux 文本抓取。
- **真机（fake provider，不连真实模型；证据 `$TMPDIR/fb-520`）**：TUI 起两个进程，`/processes` 列出两者+scope note、详情、日志页显示 `panel-log-line`、确认页、stop #2 → 列表只剩 #1 且消息数 7→7、0 条 process-exit 行（不唤醒）；Web 真 gateway + 构建 UI + headless Chrome：GET 两行、隐藏 7s 0 次轮询、可见立即 1 次、日志抽屉 `web-panel-log-line`、stop 后行移除且 0 条 process-exit；截图在 `$TMPDIR/fb-520/shots/*.png`。pooled/subagent 覆盖由 `TestListBackgroundProcessesAggregatesMainAndPooledRunners`（真实 pooled project runner）证明。
- **合并**：`git merge --ff-only exec-520-process-panel` 落 dev `f0185737`（rebase 至 `48135a0f` 后 ff，26 文件 +3661/−64）；worktree 与同名分支删除，未 push。
