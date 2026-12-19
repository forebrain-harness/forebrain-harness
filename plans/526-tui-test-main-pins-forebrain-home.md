# Plan 526: 让 pkg/tui 的 TestMain 永远使用一次性 FOREBRAIN_HOME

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
> **Drift check (run first)**: `git ls-files --error-unmatch
> pkg/tui/chat_session_test.go cmd/forebrain/main_test.go`
> 成功后，跑 `git diff --stat 1cec849d1a090429140ddbbfad421dbda2182030 --
> pkg/tui/chat_session_test.go cmd/forebrain/main_test.go` 与
> `git status --porcelain -- pkg/tui/chat_session_test.go
> cmd/forebrain/main_test.go`。基线之后 `chat_session_test.go` 已有其它改动；
> diff 非空本身不是 STOP。逐个比对下列内容锚，**行号漂移不算，内容不一致才算
> STOP**：
>
> ```bash
> grep -c '^func TestMain(m \*testing.M) {' pkg/tui/chat_session_test.go                         # 实测 1
> grep -c 'clipboardWriteText = func(context.Context, string) error { return nil }' pkg/tui/chat_session_test.go  # 实测 1
> grep -c 'llm.SetGlobalCatalogForTest(cat)' pkg/tui/chat_session_test.go                        # 实测 1
> grep -c 'os.Exit(m.Run())' pkg/tui/chat_session_test.go                                        # 实测 1
> grep -c 'os.MkdirTemp("", "forebrain-tui-tests-home-")' pkg/tui/chat_session_test.go           # 实测 0
> grep -c 'func TestMainPinsThrowawayHome' pkg/tui/chat_session_test.go                          # 实测 0
> grep -c 'home, err := os.MkdirTemp("", "forebrain-cmd-tests-home-")' cmd/forebrain/main_test.go # 实测 1
> ```
>
> 两条 0 表示本计划尚未落地；若已非 0，STOP 并汇报，避免重复实现。

## Status

- **Priority**: P1——这是其它计划安全运行 `pkg/tui` 测试的前置。
- **Effort**: S
- **Risk**: LOW
- **Depends on**: none
- **Category**: tests
- **Planned at**: commit `1cec849d`（dev），2026-12-18

## Why this matters

`pkg/tui` 会驱动真实 terminal 路径；继承 agent 会话里的 `FOREBRAIN_HOME` 就可能
迁移真实状态库、留下大体积备份，并等待用户正在运行的 forebrain 所持写锁。包级
`TestMain` 必须覆盖继承值，而不是仅在变量缺失时补值。修复后，整包默认只接触一次性
home，单个测试仍可用 `t.Setenv` 选择自己的临时目录。

## Current state

`pkg/tui/chat_session_test.go:12523-12533` 当前只有一个包级 `TestMain`，它保护系统
clipboard 并安装模型 catalog，但最后直接 `os.Exit(m.Run())`：

```go
func TestMain(m *testing.M) {
	// A selection released in a test copies like a real one; keep it off the
	// system clipboard of the machine running the suite.
	clipboardWriteText = func(context.Context, string) error { return nil }
	if data, err := llm.RepoModelsJSONForTest(); err == nil {
		if cat, err := llm.Parse(data); err == nil {
			llm.SetGlobalCatalogForTest(cat)
		}
	}
	os.Exit(m.Run())
}
```

该文件已经导入 `os`、`path/filepath`、`strings` 和 `testing`，本计划不需要任何 import
改动。`cmd/forebrain/main_test.go:24-34` 是要复用的范例：

```go
func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "forebrain-cmd-tests-home-")
	if err != nil {
		panic(err)
	}
	if err := os.Setenv("FOREBRAIN_HOME", home); err != nil {
		panic(err)
	}
	code := m.Run()
	_ = os.RemoveAll(home)
	os.Exit(code)
}
```

`pkg/tool/session_tools_test.go:29-62` 也在 `TestMain` 中覆盖继承的
`FOREBRAIN_HOME`，并在 `m.Run` 后清理临时目录。`FOREBRAIN.md:163-164` 明确要求：
测试不得继承 ambient home，包级 TestMain 必须覆盖继承值；其中记录的真实事故包括配置被
测试覆盖、大体积迁移备份与写锁等待。

## Approach

在同一个 `TestMain` 中用 `os.MkdirTemp` 创建并设置一次性 home，保存 `m.Run()` 的退出码，
清理后退出；clipboard 与 catalog 初始化原样保留。增加一个很小的包内测试，断言运行时
home 的 basename 带本计划专用前缀且目录存在。先在未修复代码上让该测试因继承的哨兵 home
变红，再实施修复使其变绿。不要用 `t.TempDir`：`TestMain` 没有 `*testing.T`。

不新增生产代码、平台分支、定时器或 package import；不改其它测试的语义。

## Files to change

| 文件 | 改动 |
|---|---|
| `pkg/tui/chat_session_test.go` | 在既有 `TestMain` 中覆盖 `FOREBRAIN_HOME`、保存退出码并清理；新增 `TestMainPinsThrowawayHome` 回归测试 |

**不改**：`cmd/forebrain/main_test.go` 与 `pkg/tool/session_tools_test.go` 只是范例；
不改 `FOREBRAIN.md`、go.mod 或任何生产源码。

## Verification

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
gofmt -l cmd pkg third_party plugins        # 必须空
CGO_ENABLED=1 go vet -tags fts5 ./...       # 必须静默
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1

# 显式放入一个继承哨兵；修复后测试通过，且哨兵路径未被创建。
ambient="$(mktemp -d)/ambient-home"
FOREBRAIN_HOME="$ambient" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui \
  -run '^TestMainPinsThrowawayHome$' -count=1
test ! -e "$ambient"
```

本计划不新增或删除任何包级 import，不重跑 `scripts/package-graph.sh`，也不需要运行
`pkg/architecture`。

## Steps

### Step 1 — 先加入回归测试并复现继承真实 home 的问题

在 `pkg/tui/chat_session_test.go` 的 `TestMain` 后添加：

```go
func TestMainPinsThrowawayHome(t *testing.T) {
	home := os.Getenv("FOREBRAIN_HOME")
	if !strings.HasPrefix(filepath.Base(home), "forebrain-tui-tests-home-") {
		t.Fatalf("package is using inherited FOREBRAIN_HOME %q", home)
	}
	info, err := os.Stat(home)
	if err != nil || !info.IsDir() {
		t.Fatalf("package home %q is not a directory: info=%v err=%v", home, info, err)
	}
}
```

此时不要改 `TestMain`。

**Verify（必须红）**：

```bash
ambient="$(mktemp -d)/ambient-home"
FOREBRAIN_HOME="$ambient" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui \
  -run '^TestMainPinsThrowawayHome$' -count=1
```

期望该测试 FAIL，并报告它正在使用路径末尾为 `ambient-home` 的继承值。这个探针只读环境
变量并 `Stat` 自身应使用的目录，不打开状态库。若它意外 PASS，说明已有其它 scratch-home
机制，STOP。

### Step 2 — 在 TestMain 中创建、覆盖并清理 scratch home

把 `TestMain` 调整为以下结构；现有 clipboard 与 catalog 代码逐字保留：

```go
func TestMain(m *testing.M) {
	// Never inherit an ambient home: these tests drive the real terminal path,
	// which can migrate the user's state DB and wait on its write lock. Override
	// even a non-empty value; a test needing another home uses t.Setenv.
	home, err := os.MkdirTemp("", "forebrain-tui-tests-home-")
	if err != nil {
		panic(err)
	}
	if err := os.Setenv("FOREBRAIN_HOME", home); err != nil {
		_ = os.RemoveAll(home)
		panic(err)
	}

	// 原有的 clipboard 与 catalog 初始化保持在这里，顺序不变。
	// ...
	code := m.Run()
	_ = os.RemoveAll(home)
	os.Exit(code)
}
```

实际编辑时必须展开并保留原有初始化代码，不要把省略号写进 Go 源码。`TestMain` 的注释
就是防回归说明：它明确禁止「仅当变量为空时才设置」的写法，并指向 `t.Setenv` 作为单测
覆盖入口。

**Verify（红变绿）**：

```bash
ambient="$(mktemp -d)/ambient-home"
FOREBRAIN_HOME="$ambient" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui \
  -run '^TestMainPinsThrowawayHome$' -count=1
test ! -e "$ambient"    # 必须成功：继承路径没有被创建
gofmt -l pkg/tui/chat_session_test.go    # 必须空
```

### Step 3 — 跑涉及面的完整门禁

执行 `## Verification` 中的全部命令。除回归测试外，`pkg/tui` 全套必须通过，证明清理与
包级 home 没破坏既有测试。

**Verify**：gofmt 空、vet 静默、`pkg/tui` 全部 PASS、哨兵路径不存在。

### Step 4 — 更新计划索引

若由 reviewer 派发且 reviewer 维护索引，跳过；否则只把本计划在 `plans/README.md` 的
状态行更新为 DONE，并记录实际跑过的命令。

**Verify**：`git status --porcelain` 中，除允许的索引更新外，本计划源码改动只有
`pkg/tui/chat_session_test.go`；不得出现 go.mod 或生产 `.go` 文件。

## Test plan

| 测试 | 文件 | 钉住什么 | 红→绿 |
|---|---|---|---|
| `TestMainPinsThrowawayHome` | `pkg/tui/chat_session_test.go` | 包测试运行时的 home 是本 TestMain 创建的一次性目录，不是继承值 | 是：Step 1 红，Step 2 绿 |
| 继承哨兵命令 | 命令行验收 | 即使父进程显式给出另一个 home，该路径也不会被创建或写入 | 是：Step 1 的测试红；Step 2 测试绿且 `test ! -e` 成功 |
| 既有 `pkg/tui` 全套 | `pkg/tui` | clipboard、catalog、真实 terminal 路径及退出码语义不回归 | 回归护栏，必须 PASS |

## Done criteria

- [ ] `TestMain` 使用 `os.MkdirTemp("", "forebrain-tui-tests-home-")`，无条件 `os.Setenv("FOREBRAIN_HOME", home)`。
- [ ] `m.Run()` 的退出码经变量保存，随后 `os.RemoveAll(home)`，最后 `os.Exit(code)`。
- [ ] clipboard 与 catalog 初始化仍存在且顺序未变。
- [ ] `TestMainPinsThrowawayHome` 在修复前红、修复后绿；显式继承的 `ambient-home` 未被创建。
- [ ] Verification 中 gofmt、vet、`pkg/tui` 全套均满足预期。
- [ ] 没有新增 import、平台分支、定时器或生产源码改动；索引按执行约定更新。

## STOP conditions

1. Drift check 的任一非零锚不再匹配原文，或两条 0 已变成非零；内容不一致才 STOP，
   单纯行号漂移或文件其它区域变化不 STOP。
2. Step 1 的回归测试在旧 TestMain 下竟然 PASS，或失败原因不是继承了 `ambient-home`。
3. 实现需要新增 import、另一个生产文件、平台专用分支或后台清理机制；这些都超出 S 级
   修复范围。
4. Step 2 后 `ambient-home` 被创建，或 scratch 目录未在 `m.Run` 后清理。
5. `pkg/tui` 出现失败时，先在本计划改动前的同基线重跑同一命令；若失败集合有新增项，
   STOP 并报告，不要把无关既存失败改到别的文件里。

## Maintenance

- 将来给 `pkg/tui` 增加 `TestMain` 初始化时，必须保留 scratch-home 设置在任何可能触及
  home 的初始化之前，并保留退出码后的清理。
- 不要使用 `t.TempDir` 替代 `os.MkdirTemp`，也不要把无条件 `os.Setenv` 改成「空才设置」。
- 单个测试确实需要专用 home 时继续用 `t.Setenv`；不要为了绕过包级保护而读取父进程原始
  `FOREBRAIN_HOME`。

## Implementation Status

**VERDICT: APPROVE**（advisor 只派发与复核，2026-12-18；executor general-purpose）。**已按 owner 指令于 2026-12-19 ff-only 合入 dev `1836a85a`（`bbff3f23..1836a85a`），worktree 与同名分支已删除，未 push**。

- **Worktree/分支**: `.worktrees/exec-526-tui-test-home`，分支 `exec-526-tui-test-home`，基线 `bbff3f23`（dev）；已删除。
- **Commits**: `1836a85a` test(tui): TestMain pins a throwaway FOREBRAIN_HOME（仅 `pkg/tui/chat_session_test.go`，+26/−1）。
- **评审亲跑**：`gofmt -l cmd pkg third_party plugins` 空；`CGO_ENABLED=1 go vet -tags fts5 ./...` 退出 0 静默；`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1` → ok（231.855s）；继承哨兵 `FOREBRAIN_HOME=$ambient ... -run '^TestMainPinsThrowawayHome$'` → ok 且 `test ! -e "$ambient"` 成功；旧 `TestMain`＋新测试通过 `go test -overlay` 复跑 → 退出 1、`FAIL: TestMainPinsThrowawayHome ... package is using inherited FOREBRAIN_HOME ".../ambient-home"`（红因符合预期）；scratch home 无残留；scope diff 仅 `pkg/tui/chat_session_test.go`。
- **偏差**: 新 worktree 缺 gitignored `third_party/pdfium`/`libtokenizers`，executor 以只读软链接接入主树（被 .gitignore 忽略，未进 diff）；链接器 macOS 版本/重复 `-lm` 警告为既存环境告警。无其它偏差，零修订轮。
- **合入后主检出复跑**: `gofmt -l pkg/tui/chat_session_test.go` 空；继承哨兵测试 ok（0.638s）且 `ambient-home` 未创建。
