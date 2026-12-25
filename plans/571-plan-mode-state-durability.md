# Plan 571: 会话的 plan 模式/todo/计划来源戳原子落盘，`/plan` 不再在写失败时假报成功

- **Generated and delivered by**: qkey/kmodel_latest
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving on. If
> anything in "STOP conditions" occurs, stop and report. When done, update this
> plan's status row in `plans/README.md` unless your reviewer maintains it.
>
> **Drift check (run first)**: `git diff --stat 26983161 -- pkg/state/mode.go pkg/state/mode_test.go pkg/state/todo.go pkg/state/todo_test.go pkg/state/plan_provenance.go pkg/state/plan_provenance_test.go pkg/turn/executor.go pkg/turn/executor_test.go`
> and `git status --porcelain -- <same paths>`; on content mismatch, STOP.

## Status

- **Priority**: P1
- **Effort**: S
- **Risk**: LOW
- **Depends on**: none
- **Category**: bug
- **Planned at**: commit `26983161`, 2026-12-25

## Why this matters

`pkg/state` 下有四个小组件用 `os.WriteFile` 直接覆盖同一个 JSON 文件，都是「先截断再写」：

- `mode.go:100-113`（plan 模式状态）、`todo.go:52-57`（会话清单）、
  `plan_provenance.go:59-72`（写进用户计划文件的来源戳，且把文件权限无条件改成 0644）。

同一 home 上的第二个写方（网关 + 终端各翻一次模式、模型正在编辑计划文件时来源戳插入）
在截断与写完之间读，就拿到半个 JSON：

- `mode.Get`（`pkg/state/mode.go:89-92`）**吞掉** `json.Unmarshal` 错误并返回 `ModeAgent`：
  用户刚切到的 plan 模式被静默撤掉，`enter_plan_mode`/`exit_plan_mode` 的记录与
  `PlanFiles`/`PlanKeptOnly` 之后全部按 agent 走 —— 权限性质的状态**往松的方向失败**。
- `todo.Load` 返回错误，调用方显示成「没有清单」。

另外 `pkg/turn/executor.go:525-535` 的 `/plan` 把 `state.Switch` 的错误丢掉之后照样
`entered = true` 并回「Plan mode is on…」：写失败（home 只读、磁盘满）时界面说在 plan 模式，
落盘还是 agent。

仓库里已经有正确的写法可以照抄：`pkg/run/image_source.go:106-115` 与
`pkg/turn/rewind.go:689-706` 都是 temp 文件 + rename。

## Current state

- `pkg/state/mode.go:80-113`：

```go
func Get(home, sessionID string) (State, error) {
	p := modePath(home, sessionID)
	b, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return State{Mode: ModeAgent}, nil
		}
		return State{}, err
	}
	var st State
	if json.Unmarshal(b, &st) != nil {
		return State{Mode: ModeAgent}, nil
	}
	if st.Mode == "" {
		st.Mode = ModeAgent
	}
	st.Mode = normalizeMode(st.Mode)
	return st, nil
}

func Set(home, sessionID string, st State) error {
	p := modePath(home, sessionID)
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	st.UpdatedAt = time.Now().Unix()
	if st.Mode == "" {
		st.Mode = ModeAgent
	}
	st.Mode = normalizeMode(st.Mode)
	if strings.TrimSpace(string(st.PrePlanMode)) != "" {
		st.PrePlanMode = normalizeMode(st.PrePlanMode)
	}
	b, err := json.MarshalIndent(st, "", "  ")
	_ = err
	return os.WriteFile(p, append(b, '\n'), 0o600)
}
```

- `pkg/state/todo.go:52-57`：

```go
func Save(home, sessionID string, l List) error {
	p := todoPath(home, sessionID)
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	b, _ := json.MarshalIndent(l, "", "  ")
	p2 := append(b, '\n')
	return os.WriteFile(p, p2, 0o600)
}
```

- `pkg/state/plan_provenance.go:59-72`：`os.ReadFile` → 改文本 → `os.WriteFile(path, ..., 0o644)`（当前实现先 `sed -n '50,80p' pkg/state/plan_provenance.go` 确认原文再改；摘录若不一致就 STOP）。
- `pkg/turn/executor.go:520-535`（`/plan` 分支）：

```go
	st, _ := state.Get(ctx.stateRoot(), ctx.SessionID)
	existing := state.PlanSetForSession(ctx.ProjectRoot, ctx.stateRoot(), ctx.SessionID).Document()
	entered := false
	if st.Mode != state.ModePlan {
		_, _ = state.Switch(ctx.stateRoot(), ctx.SessionID, state.ModePlan)
		entered = true
	}
```

- 对照的正确写法 `pkg/run/image_source.go:106-115`（temp + rename）。先读一遍取实际函数名/形状。

## Commands you will need

| Purpose | Command | Expected on success |
|---------|---------|---------------------|
| gofmt | `gofmt -l cmd pkg third_party plugins` | 无输出 |
| vet | `CGO_ENABLED=1 go vet -tags fts5 ./pkg/state ./pkg/turn` | exit 0 |
| state 聚焦 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/state -run 'Mode\|Todo\|PlanProvenance' -count=1` | ok |
| turn 聚焦 | `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/turn -run 'Plan' -count=1` | ok |
| 构建 | `CGO_ENABLED=1 go build -tags fts5 ./...` | exit 0 |

## Scope

**In scope**:
- `pkg/state/mode.go`、`pkg/state/mode_test.go`
- `pkg/state/todo.go`、`pkg/state/todo_test.go`
- `pkg/state/plan_provenance.go`、`pkg/state/plan_provenance_test.go`
- `pkg/turn/executor.go`、`pkg/turn/executor_test.go`

**Out of scope**:
- `state.Get` 的其它调用方（`pkg/gateway/server.go:2146`、`pkg/tool/session_tools.go:1017` 等）—— 不改它们的错误处理。
- 其它 `os.WriteFile` 写状态的调用点（`pkg/agent/subagent_history.go`、`pkg/run` 等）—— 记进报告，不要改。
- 任何 schema/数据库改动（这三个文件不是数据库）。

## Git workflow

- Worktree: `.worktrees/571-plan-mode-state-durability`，从 `dev` HEAD 建。
- 每步一个提交；不要 push。

## Steps

### Step 1: 一个原子写辅助函数，三处改用它

在 `pkg/state/mode.go` 里加（`pkg/state` 的三个文件同包，直接调用即可）：

```go
// writeFileAtomic replaces path with data the same way pkg/run/image_source.go
// does: write a sibling temp file, fsync, then rename over the target, so a
// reader never sees a half-written file and a crash never truncates it.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error
```

实现要求：`os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp*")` → `Write` →
`Sync` → `Close` → `Chmod(perm)` → `os.Rename(tmp, path)`；任一步失败要 `os.Remove(tmp)` 并返回错误。

改三处：
- `mode.Set`：`MarshalIndent` 的错误要返回（删掉现有的 `_ = err`），末尾改 `return writeFileAtomic(p, append(b, '\n'), 0o600)`。
- `todo.Save`：同样返回 marshal 错误，改 `writeFileAtomic(..., 0o600)`。
- `plan_provenance.WritePlanProvenance`：改成先 `os.Stat` 取原文件权限（不存在则 0o644），再
  `writeFileAtomic(path, newBytes, perm)`，去掉无条件 0644。

**Verify**: `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/state -run 'Mode\|Todo\|PlanProvenance' -count=1` → ok

### Step 2: 损坏的 mode 文件不再静默吞掉

`mode.Get` 的 unmarshal 失败分支：加一条 `slog.Warn("session mode file is corrupt; treating the session as agent", "path", p)`，
并在该分支上写注释说明取舍（文件已损坏时不能把用户锁在 plan 模式里，写路径现在是原子的，
出现坏文件说明是外部破坏）。其余返回形状不变。

**Verify**: 同上 → ok（`pkg/state/mode_test.go` 若断言了「坏 JSON → 静默 agent」，把断言改成
「仍返回 agent 且不报错」，并在报告里点出这条断言改过）

### Step 3: `/plan` 在写失败时如实回答

`pkg/turn/executor.go` 的 `/plan` 分支改为：

```go
	if st.Mode != state.ModePlan {
		if _, err := state.Switch(ctx.stateRoot(), ctx.SessionID, state.ModePlan); err != nil {
			return Result{Handled: true, Reply: "Plan mode could not be switched on: " + err.Error()}
		}
		entered = true
	}
```

（`Result` 的既有字段照该文件里其它失败分支的写法，先 `grep -n "could not" pkg/turn/executor.go` 对齐措辞风格。）
不返回 `ModeChanged: true`，也不要继续往下走到 `ShouldContinueRun`。

**Verify**: `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/turn -run 'Plan' -count=1` → ok

### Step 4: 三条回归用例

- `pkg/state/mode_test.go`：`Set` 之后目标目录里不残留 `*.tmp*` 文件；写只读目录（`os.Chmod(dir, 0o500)`，用 `t.Cleanup` 恢复）时 `Set` 返回错误且原文件内容未变。
- `pkg/state/todo_test.go`：同规模的残留/错误断言一条。
- `pkg/turn/executor_test.go`：`/plan` 在 mode 文件所在目录不可写时不回「Plan mode is on」，且 `ModeChanged` 为 false（照该文件里现有 `/plan` 用例的夹具写；Windows 上 `0o500` 不拦写，用 `if runtime.GOOS == "windows" { t.Skip(...) }` 跳过该条）。

**Verify**: `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/state ./pkg/turn -run 'Mode\|Todo\|Plan' -count=1` → ok，新用例 PASS

## Test plan

见 Step 4；结构照 `pkg/state/mode_test.go` / `todo_test.go` / `pkg/turn/executor_test.go` 现有用例。
回归点：`mode.Get` 对不存在的文件仍返回 `ModeAgent, nil`；`Switch` 保留既有 bookkeeping 行为
（`mode_test.go` 里已有断言）。

## Done criteria

- [ ] `gofmt -l cmd pkg third_party plugins` 无输出
- [ ] `CGO_ENABLED=1 go vet -tags fts5 ./pkg/state ./pkg/turn` exit 0
- [ ] `go test ./pkg/state ./pkg/turn -count=1` 全 ok，新用例 PASS
- [ ] `grep -n "os.WriteFile" pkg/state/mode.go pkg/state/todo.go pkg/state/plan_provenance.go` 无输出
- [ ] `grep -n "_, _ = state.Switch" pkg/turn/executor.go` 无输出
- [ ] `git status` 只有 scope 内 8 个文件
- [ ] `plans/README.md` 状态行更新

## STOP conditions

Stop and report if:

- `mode.go` / `todo.go` / `plan_provenance.go` / `executor.go` 的代码与摘录不一致。
- `pkg/state` 里已经有一个原子写函数可用（先 `grep -rn "func write.*Atomic\|CreateTemp" pkg/state`）——
  复用它而不是新写一个，并把结论写进报告。
- `plan_provenance.WritePlanProvenance` 的签名与调用方（`pkg/run` 里）需要改动才能传入新参数。
- 改动使 `pkg/gateway` 或 `pkg/tool` 的既有测试变红（说明有调用方依赖「坏文件 = agent」以外的行为）。

## Maintenance notes

- 三处写入现在共用 `writeFileAtomic`；新加的小 JSON 状态文件照它写，不要再用 `os.WriteFile`。
- 评审重点：`plan_provenance` 是否保留了用户计划文件的原有权限；`mode.Get` 的坏文件分支是否只多了一条日志。
- 已知未改：`state.Get` 的其它调用方仍忽略错误（`st, _ := state.Get(...)`），这是本计划明确不碰的范围。

## Implementation record

- **Verdict**: APPROVE, zero revision rounds (advisor review, 2026-12-25).
- **Executor**: `qkey/kmodel_latest@default`, isolated worktree
  `.worktrees/571-plan-mode-state-durability`, branch
  `571-plan-mode-state-durability` from `26983161`, five commits (rebased onto
  `dev` `e9cd9176` → `5d4b127f`, `c5483475`, `fa5a4242`, `1f2c53a4`, `085ce595`);
  8 files, +237/−7. Landed on `dev` by `git merge --ff-only`
  (`e9cd9176..085ce595`); worktree and branch removed; not pushed.
- **Reproduction re-run by the reviewer** (the four production files reverted to
  `26983161`, the new tests kept): `TestSetFailsAndKeepsTheOldFileWhenTheModeDirIsUnwritable`,
  `TestTodoSaveFailsAndKeepsTheOldFileWhenTheDirIsUnwritable` and both subtests
  of `TestSlashPlanReportsASwitchThatCouldNotBeWritten` fail; with the change
  restored they pass.
- **Checks re-run by the reviewer in the worktree**: `gofmt -l cmd pkg third_party plugins`
  no output · `CGO_ENABLED=1 go vet -tags fts5 ./pkg/state ./pkg/turn` exit 0 ·
  `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/state ./pkg/turn -count=1`
  ok (18.0s / 11.4s) · `grep -n "os.WriteFile" pkg/state/mode.go pkg/state/todo.go pkg/state/plan_provenance.go`
  and `grep -n "_, _ = state.Switch" pkg/turn/executor.go` both no output.
- **Plan erratum found while executing**: the Verify commands in this plan write
  `-run 'Mode\|Todo\|PlanProvenance'`; in a shell the `\|` stays literal and the
  go test filter matches nothing, printing `ok` with `[no tests to run]`. Use
  `-run 'Mode|Todo|PlanProvenance'` / `-run 'Mode|Todo|Plan'` (no backslashes).
- **Documented deviations, accepted**: Windows skips were added to the chmod
  cases in `mode_test.go`, `todo_test.go` and the provenance permission case (the
  plan only asked for one on the executor case; `0o500` does not stop writes on
  Windows); an extra `TestWritePlanProvenanceKeepsTheFilesOwnPermissions` was
  added — it passes before the fix too, because `os.WriteFile` never chmods an
  existing file, so the old unconditional `0o644` was already inert.
- **Not converged, deliberately**: `pkg/config/atomic_write.go` already carries
  an unexported `writeFileAtomic` (symlink-following, Windows in-place fallback)
  and `pkg/run/image_source.go` a third atomic writer; the plan directed a local
  helper in `pkg/state`, so no convergence was attempted.
