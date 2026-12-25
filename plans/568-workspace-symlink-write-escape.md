# Plan 568: 工作区写文件不再写穿符号链接，悬空链接逃不出项目根

- **Generated and delivered by**: qkey/kimi-k3.1-pro@max
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving on. If
> anything in "STOP conditions" occurs, stop and report. When done, update this
> plan's status row in `plans/README.md` unless your reviewer maintains it.
>
> **Drift check (run first)**: `git diff --stat 26983161 -- pkg/gateway/files_write.go pkg/gateway/files_write_test.go pkg/home/pathguard.go pkg/home/pathguard_test.go`
> and `git status --porcelain -- <same paths>`; on content mismatch, STOP.

## Status

- **Priority**: P1
- **Effort**: S
- **Risk**: MED
- **Depends on**: none
- **Category**: security
- **Planned at**: commit `26983161`, 2026-12-25

## Why this matters

Web 工作台保存文件走 `POST /api/workspace/file`（`handleWorkspaceFileWrite`）。它只用
`os.Lstat` 判断目标是目录，然后直接 `os.WriteFile`。它依赖的包含性检查
`home.ResolveWithinRoots` 用的是 `os.Stat`（跟随链接），而那行
`st.Mode()&os.ModeSymlink != 0` 是死代码（`Stat` 从不返回 symlink 模式）。结果：仓库里存在一个
**目标尚不存在**的符号链接（仓库自带，或 agent 通过 shell 建出来）时，`os.Stat` 失败 → 落进
「路径不存在」分支 → 只校验最近的已存在父目录（在根内）→ 返回原路径 → `os.WriteFile` 跟随链接，
在根外创建/覆盖文件。仓库里两个兄弟端点已经会拒绝 symlink
（`pkg/gateway/skills_download.go:857-861`、`pkg/gateway/memories_api.go:343-345`），
且 `home.OpenNoFollowForWrite` 已经存在（`pkg/skill/hub.go:267` 在用），本计划就是把这条路径补齐。

## Current state

- `pkg/gateway/files_write.go:241-262`（`handleWorkspaceFileWrite` 的核心）：

```go
	if info, statErr := os.Lstat(target); statErr == nil {
		if create {
			http.Error(w, "file already exists", http.StatusConflict)
			return
		}
		if info.IsDir() {
			http.Error(w, "not a file", http.StatusBadRequest)
			return
		}
	} else if !os.IsNotExist(statErr) {
		http.Error(w, statErr.Error(), http.StatusInternalServerError)
		return
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if err := os.WriteFile(target, []byte(body.Content), 0o644); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
```

- `pkg/home/pathguard.go:70-107`（`ResolveWithinRoots`）——死代码与「不存在路径」分支：

```go
	if st, err := os.Stat(abs); err == nil {
		if st.Mode()&os.ModeSymlink != 0 {          // never true: Stat follows links
			resolved, rerr := filepath.EvalSymlinks(abs)
			...
		} else if resolved, rerr := filepath.EvalSymlinks(abs); rerr == nil {
			...
		}
		return abs, nil
	}
	// For non-existing paths, validate nearest existing parent after symlink resolve.
	parent := abs
	for {
		if _, err := os.Stat(parent); err == nil {
			resolvedParent, rerr := filepath.EvalSymlinks(parent)
			...
			resolvedAbs := filepath.Clean(filepath.Join(resolvedParent, rel))
			if !isWithinRoots(resolvedAbs, roots) {
				return "", ErrPathNotAllowed
			}
			break
		}
		...
```

- 兄弟端点的正确写法：`pkg/gateway/skills_download.go:857-861` 与
  `pkg/gateway/memories_api.go:343-345` 都在写前拒绝 `os.ModeSymlink`。
- 已有的不跟随写接口：`grep -n "OpenNoFollowForWrite" -r pkg` 可得其签名与用法（先跑一次确认）。

## Commands you will need

| Purpose | Command | Expected on success |
|---------|---------|---------------------|
| gofmt | `gofmt -l cmd pkg third_party plugins` | 无输出 |
| vet | `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; CGO_ENABLED=1 go vet -tags fts5 ./pkg/gateway ./pkg/home` | exit 0 |
| 聚焦测试 | `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/home ./pkg/gateway -run 'PathGuard|ResolveWithinRoots|Workspace' -count=1` | ok |
| 构建 | `CGO_ENABLED=1 go build -tags fts5 ./...` | exit 0 |

## Scope

**In scope**:
- `pkg/home/pathguard.go`
- `pkg/home/pathguard_test.go`
- `pkg/gateway/files_write.go`
- `pkg/gateway/files_write_test.go`

**Out of scope**:
- `pkg/gateway/skills_download.go`、`pkg/gateway/memories_api.go`（已经正确拒绝 symlink，不动）。
- `handleWorkspaceRename` / 删除端点：它们只移动/删除已存在的路径，`Lstat`+`MkdirAll` 的写穿风险不适用；
  若 Step 4 检查发现同一个 `ResolveWithinRoots` 缺陷让它们能解析到根外，把它们记进报告，不要改。
- `pkg/gateway/session_files.go` 的附件落盘路径（另一套写入口，不在本发现的证据链上）。

## Git workflow

- Worktree: `.worktrees/568-workspace-symlink-write-escape`，从 `dev` HEAD 建。
- 每步一个提交；不要 push。

## Steps

### Step 1: 让 `ResolveWithinRoots` 用 `Lstat` 判断符号链接

把 `pkg/home/pathguard.go` 里 `os.Stat(abs)` 改成先 `os.Lstat(abs)`：

- 若 `err == nil` 且 `st.Mode()&os.ModeSymlink != 0`：用 `filepath.EvalSymlinks` 解析；
  解析失败（悬空链接）时返回 `"", ErrPathNotAllowed`（悬空链接的目标在磁盘上不存在，无法证明它在根内）。
- 否则保持现有行为（普通文件/目录：`EvalSymlinks` 后校验在根内）。
- 「不存在路径」分支保持原样（`os.Lstat` 同样报告 not-exist）。

**Verify**: `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/home -count=1` → ok（现有 pathguard 断言全部仍绿）

### Step 2: 写前拒绝 symlink 目标，并改用不跟随的写

在 `pkg/gateway/files_write.go` 的 `handleWorkspaceFileWrite` 里：

- `info, statErr := os.Lstat(target)` 命中时，若 `info.Mode()&os.ModeSymlink != 0`（无论 `create`
  与否），回 `http.Error(w, "path is a symbolic link", http.StatusBadRequest)` 并返回。
- 写文件改用仓库已有的不跟随写接口（`pkg/home` 的 `OpenNoFollowForWrite`，
  `grep -n "func OpenNoFollowForWrite" -r pkg/home` 取签名），写 `body.Content` 后关闭，错误照
  `http.Error` 回。若该接口需要创建父目录，保留前面的 `os.MkdirAll`。

**Verify**: 同上命令跑 `./pkg/gateway -run 'TestWorkspace' -count=1` → ok

### Step 3: 三条回归用例

照 `pkg/gateway/files_write_test.go` 现有工作区写用例的建服方式（`newTestServer` 一类夹具，先
`grep -n "func Test" pkg/gateway/files_write_test.go` 找同类）新增：

1. 根内存在一个**悬空** symlink 指向根外（`os.Symlink(filepath.Join(tmpDir,"evil.txt"), filepath.Join(root,"link.txt"))`），
   保存到 `link.txt` → 期望 400，且 `evil.txt` 仍不存在。
2. 根内 symlink 指向根内普通文件 → 也期望 400（行为与兄弟端点一致）。
3. 普通新文件保存 → 仍 200 且内容写入（防过度拒绝）。

并在 `pkg/home/pathguard_test.go` 加一条：悬空 symlink 路径 `ResolveWithinRoots` 返回 `ErrPathNotAllowed`。

**Verify**: `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -run 'Workspace' -count=1` → ok，新用例 3 条 PASS

## Test plan

- 新增：上面三条 gateway 用例 + 一条 home 用例（悬空 symlink）。
- 结构照 `pkg/gateway/files_write_test.go` 与 `pkg/home/pathguard_test.go` 现有用例。
- 回归点：普通保存仍 200；`create:true` 对已存在文件仍 409。

## Done criteria

- [ ] `gofmt -l cmd pkg third_party plugins` 无输出
- [ ] `CGO_ENABLED=1 go vet -tags fts5 ./pkg/gateway ./pkg/home` exit 0
- [ ] `go test ./pkg/home ./pkg/gateway -count=1` 全 ok，新用例 PASS
- [ ] `grep -n "os.Stat(abs)" pkg/home/pathguard.go` 不再命中（改用 `Lstat`）
- [ ] `git status` 只有 scope 内 4 个文件
- [ ] `plans/README.md` 状态行更新

## STOP conditions

Stop and report if:

- `ResolveWithinRoots` 的实际代码与上面摘录不一致。
- `OpenNoFollowForWrite` 不存在或签名与预期不同（不要自己再造一个）。
- 改动后已有 `pkg/home` / `pkg/gateway` 用例因「悬空 symlink 现在被拒」而变红，且变红的是
  `create:true` 建新文件的合法路径 —— 说明还有别的写入口依赖旧语义，先报告。
- 需要动 scope 之外的文件才能通过测试。

## Maintenance notes

- 任何新增的工作区写入口都必须走「`Lstat` 拒 symlink + 不跟随写」这两步；`ResolveWithinRoots`
  现在是唯一判定点，别在调用方另写一套。
- 评审重点：悬空链接的判定是否在 `create:false`（覆盖保存）与 `create:true` 两条路上都生效。
- 已知未覆盖：`handleWorkspaceRename` 的移动目标若是悬空链接，本次不改（见 out of scope）。
