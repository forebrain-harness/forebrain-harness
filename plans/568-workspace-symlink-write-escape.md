# Plan 568: 工作区写文件不再写穿符号链接，悬空链接逃不出项目根

- **Generated and delivered by**: qoqo/Kimi-K3.2-Flash@max
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step, applying the
> `BEGIN EDIT` blocks in exact Step/group order (`s1` 2 blocks, then `s2` 1 block,
> then `s3` 2 blocks). For each block, `Find` MUST occur EXACTLY ONCE in `path`
> (`strings.Count(content, find) == 1`); replace that one occurrence with
> `Replace with` using file-edit tools (no Python needed, no line-number edits).
> Run every verification command and confirm the expected result before moving
> to the next Step. If any STOP condition occurs, stop and report — do not
> improvise. The advisor maintains `plans/README.md` and this file's status;
> do not edit either file or anything else under `plans/`.
>
> **Drift check**: run the single canonical Drift block immediately below this quote, first thing in your
> assigned worktree (before Bootstrap and before any edit). Both `git` commands must print nothing
> (prior chain plans 567 and 644–648 do not touch these 4 files). Expect `DRIFT_OK` and exit 0.
> Content mismatch = STOP; line movement alone is not a mismatch. Record `git rev-parse HEAD` at work start
> and paste its 40 lowercase hex characters into Step 4's literal `BASE`.

Drift check（唯一 canonical 块，完整执行）：
```bash
test -z "$(git diff --stat 002ae1f2 -- pkg/home/pathguard.go pkg/home/pathguard_test.go pkg/gateway/files_write.go pkg/gateway/files_write_test.go)" &&
test -z "$(git status --porcelain -- pkg/home/pathguard.go pkg/home/pathguard_test.go pkg/gateway/files_write.go pkg/gateway/files_write_test.go)" &&
test "$(grep -c 'os.Stat(abs)' pkg/home/pathguard.go)" = "1" &&
test -z "$(grep -rn 'writeWorkspaceFileAtomic' pkg/gateway)" &&
test -z "$(grep -rnE 'TestWorkspaceFileWriteRefusesSymlinks|TestResolveWithinRoots_BlocksDanglingSymlink' pkg/gateway pkg/home)" &&
echo "DRIFT_OK"
```

## Status

- **Priority**: P1
- **Effort**: S
- **Risk**: MED（`ResolveWithinRoots` 被多个调用方共享，收紧「悬空叶子链接」的判定有跨入口行为半径，已在 Maintenance 与测试中覆盖）
- **Depends on**: none（排在 567 后串行执行；567 与 644–648 都不碰本计划 4 个文件）
- **Category**: security
- **Planned at**: 原稿 `26983161`（2026-12-25）；2026-12-30 对账刷新至 commit `002ae1f2`（dev），下文行号指 `002ae1f2`

## Why this matters

Web 工作台的文件写入 handler 是 `handleWorkspaceFileWrite`（`pkg/gateway/files_write.go:195`，测试以 `PUT /api/workspace/file?session_id=S1` 调用）。
它经 `resolveFilesPath`（`pkg/gateway/session_files.go:151-168`）调用 `tool.ResolveWithinRoots`
（`pkg/tool/state.go:3243-3245` 薄包装转发到 `home.ResolveWithinRoots`），随后只用 `os.Lstat` 判断 `IsDir()`，
最后直接 `os.WriteFile(target, ...)`（`files_write.go:250-270`）——`os.WriteFile` 跟随符号链接。

`home.ResolveWithinRoots`（`pkg/home/pathguard.go:54-116`）在 `:75` 用 `os.Stat(abs)`（跟随链接），
所以 `:76` 的 `st.Mode()&os.ModeSymlink != 0` 是死代码。当根内存在一个**目标尚不存在的叶子符号链接**
（仓库自带，或 agent 经 shell 建出，指向根外 `evil.txt`）时，`os.Stat(abs)` 失败 → 落入「最近已存在父目录」
分支（`:91-115`）→ 父目录在根内即放行并返回词法路径 `abs`（`canonicalCandidates` 含词法路径本身）→
`os.WriteFile` 跟随悬空链接，**在根外创建文件**。指向根外**已存在**目标的链接虽被 `:84-88` 的 `EvalSymlinks`
拦截（映射为 400），但指向**根内**普通文件的叶子 symlink 仍会被 `os.WriteFile` 写穿修改目标文件。

兄弟写入口都已在写前拒绝 symlink：`pkg/gateway/skills_download.go:864-868`（`Lstat` 判 `ModeSymlink` 回 400）
与记忆文件服务 `pkg/memory/files.go:213-215`（`handleMemoriesFileWrite` 在 `pkg/gateway/memories_api.go:447-483`
经 `memoryFiles.Write` 走这里）。记忆写入的落盘方式 `writeMemoryFileAtomic`（`pkg/memory/files.go:494-513`，
同目录 `os.CreateTemp` + 写内容 + `os.Rename` 原子覆盖）同时满足「不跟随叶子链接」与「覆盖已存在普通文件」，本计划采用同一写法。

**为什么不用原稿写的 `home.OpenNoFollowForWrite`（两条独立阻断原因）**：
1. 它是 `O_CREAT|O_EXCL|O_WRONLY|O_NOFOLLOW`（Windows 同样排他新建）的**仅新建**接口
   （`pkg/home/pathguard_unix.go:14`、`pathguard_windows.go:13`，无 `O_TRUNC` 且排他 `EEXIST`）。`handleWorkspaceFileWrite`
   主路径是 `create=false` 覆盖保存已存在文件，用它会让覆盖直接 500，打红既有
   `TestWorkspaceFileReadWriteCreateRenameDelete`（`files_write_test.go:252-261`）；也不能改它的 `O_EXCL`，否则破坏
   3 个 skill 解包调用点（`hub.go:267`、`offline.go:356`、`versions.go:1031`）的独占创建语义。
2. `pkg/gateway` 当前 `pkg/` import 扇出**恰好 19**，等于 `pkg/architecture/cache_test.go:260` 的 `fanOutBudgets["gateway"]`
   上限（`TestFanOutOnlyShrinks` 禁止增长，需 owner 特批）。`pkg/gateway` 当前没有任何文件 import `pkg/home`；
   `files_write.go` 调 `home.OpenNoFollowForWrite` 会新增 `pkg/home` import 使 fan-out 19→20，架构门必红。

改用 stdlib `os` 同目录临时文件 + `os.Rename` 原子覆盖只依赖 `os`/`path/filepath`（`files_write.go` 已 import），
fan-out 保持 19，且 `Rename` 替换目录项本身——既不写穿并发替换的 symlink inode，也不写穿硬链接共享 inode。

## Current state

以下在 `002ae1f2` 逐字核对（下方 `Find` 块就是从这些原文提取的；行号漂移不算，内容不一致算 STOP）：

1. `pkg/gateway/files_write.go:250-270`（落盘段逐字；前面 `:245` 已做 `target, redirectErr := s.skillRedirect(root, full)`，
   versioned skill 会把 `target` 改到 draft 路径，所以统一对 `target` 判型与写入）：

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
这段之后紧跟 `\twriteJSON(w, map[string]any{"ok": true, "path": rel})\n}` 结束函数（本计划保留 `writeJSON` 不动）。

2. `pkg/home/pathguard.go` 现有路径分支（`os.Stat(abs)` 那段，逐字见 Step 2 `Find` 块）：`os.Stat` 跟随 symlink，
   非悬空链接分支 `EvalSymlinks` 后查 `isWithinRoots`；不存在路径分支从 `// For non-existing paths...` 开始，
   用 `os.Stat(parent)` 找最近已存在父目录再 `EvalSymlinks`——**不存在路径分支保持不变**。
   `tool.ErrPathNotAllowed`（`pkg/tool/state.go:3233`）就是 `var ErrPathNotAllowed = home.ErrPathNotAllowed`
   （同一 sentinel），所以 `pathguard` 返回 `ErrPathNotAllowed` 时 `resolveFilesPath` 的 `errors.Is` 判真并由
   `writeWorkspacePathError`（`pkg/gateway/files_write.go:452-455`）映射为 **400**（非路径错误才 fall through 到 `writeFilesRootError`；若误返回原始 `rerr` 会落成 500，测试 #1 期望 400 因此要求显式返回 `ErrPathNotAllowed`）。

3. 测试夹具与 imports（advisor 已逐文件核对）：
   - `pkg/gateway/files_write_test.go` 已有 `workspaceWriteServer(t) (s *Server, projectRoot string)`（`:184`，已建
     `notes/seed.md` 内容为 `"seed"`）和 `writeReq(t, method, url string, body any)`（`:208`）。
     imports 已有 `net/http`、`net/http/httptest`、`os`、`path/filepath`、`testing`、`testkit`（`:20`）、`require`（`:21`），
     新测试**无需新增 import**。
   - `pkg/home/pathguard_test.go` imports 已有 `errors`（`:4`）、`os`、`path/filepath`、`testing`、`testkit`（`:9`），
     新测试**无需新增 import**。
   - 建 symlink 一律用 `testkit.SymlinkOrSkip(t, target, link)`（`pkg/testkit/symlink.go:16`，Windows 无权限时自动 skip，
     同文件既有用例均如此），不用裸 `os.Symlink`。
   - 既有计数锚：`grep -c '^func TestResolveWithinRoots' pkg/home/pathguard_test.go` = **4**（本计划 +1 后 `^TestResolveWithinRoots_` 顶层 PASS = **5**）；
     `grep -c '^func TestWorkspaceFile' pkg/gateway/files_write_test.go` = **8**（本计划 +1 后 `^TestWorkspaceFile` 顶层 PASS = **9**）。

## Commands you will need

每条 `go` 命令自带环境前缀（跨 shell 调用不保留 `export`）；`GOTMPDIR` 是 worktree 外 `/private/tmp` 下已存在的私有目录，
`FOREBRAIN_HOME` 用新建 scratch 目录。Shell 为 `/bin/sh`：所有代码块只用 POSIX 语法（无 `<(...)`、无跨调用变量依赖），
grep 或关系显式用 `grep -E`（不用 BRE `\|`），Go `-run` 是 RE2 且正则内竖线只放在代码块里（不放 Markdown 表格单元格）。

| Purpose | Command（worktree 根目录） | Expected on success |
|---|---|---|
| gofmt | `gofmt -l pkg/home/pathguard.go pkg/home/pathguard_test.go pkg/gateway/files_write.go pkg/gateway/files_write_test.go` | 无输出，exit 0 |
| vet | `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; CGO_ENABLED=1 go vet -tags fts5 ./pkg/home ./pkg/gateway` | exit 0 |
| home 全包 | 见下方独立代码块 | `ok ... pkg/home`，exit 0 |
| gateway 全包（基线/改后 SAME-SET） | 见 Step 0 与 Step 4 代码块 | 改前基线可编译；改后失败测试名集合与基线 `diff` 为空且退出码类别一致；新测试 PASS |
| `pkg/tool` 7 个路径/链接守卫 | 见下方代码块 | 7 个顶层 `--- PASS`、0 FAIL，exit 0 |
| 架构守卫（fan-out / 配对 / 快照） | 见下方代码块 | `ok ... pkg/architecture`，exit 0 |

home 全包命令：
```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)" GOTMPDIR="$(mktemp -d /private/tmp/fb-gotmp-568.XXXXXX)" FOREBRAIN_HOME="$(mktemp -d)"
CGO_ENABLED=1 go test -tags fts5 ./pkg/home -count=1
```

`pkg/tool` 7 个精确路径/链接守卫命令（函数名均已 grep 核实存在；无正则歧义、无 `\|`）：
```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)" GOTMPDIR="$(mktemp -d /private/tmp/fb-gotmp-568.XXXXXX)" FOREBRAIN_HOME="$(mktemp -d)"
log=$(mktemp /private/tmp/fb-568-tool.XXXXXX)
FOREBRAIN_HOME="$FOREBRAIN_HOME" CGO_ENABLED=1 go test -tags fts5 ./pkg/tool -run '^(TestPresentFilesRefusesSymlinkEscape|TestLedgerPathNormalizationSameFile|TestResolveWithinRootsSiblingPrimaryWorkspaceIsNotApprovable|TestReadPathDeniedBlocksSymlinkIntoDeniedSubtree|TestPlanModePlansSymlinkCannotEscapeTheProject|TestShellLedgerSymlinkDirGap|TestLoadedSkillWriteTargetCoversSymlinkEntryInsideRoot)$' -count=1 -v > "$log" 2>&1
rc=$?
pass_n=$(grep -c '^--- PASS: ' "$log")
fail_n=$(grep -c '^--- FAIL: ' "$log")
cat "$log"
rm -f "$log"
echo "rc=$rc top_pass=$pass_n top_fail=$fail_n"
test "$rc" = 0 && test "$pass_n" = "7" && test "$fail_n" = "0"
```

架构守卫命令（需已拷贝 `pkg/gateway/dist`，Bootstrap 已做）：
```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)" GOTMPDIR="$(mktemp -d /private/tmp/fb-gotmp-568.XXXXXX)" FOREBRAIN_HOME="$(mktemp -d)"
CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1
```

## Scope

**In scope**（只改这 4 个既有文件，不新建文件）：
- `pkg/home/pathguard.go`（只改 `ResolveWithinRoots` 的现有路径分支：`os.Stat(abs)` → `os.Lstat(abs)` 且悬空链接返回 `ErrPathNotAllowed`）
- `pkg/home/pathguard_test.go`（新增 1 个测试 `TestResolveWithinRoots_BlocksDanglingSymlink`）
- `pkg/gateway/files_write.go`（只改 `handleWorkspaceFileWrite` 的落盘段 + 新增私有 `writeWorkspaceFileAtomic` helper；不新增 import）
- `pkg/gateway/files_write_test.go`（新增 1 个测试函数 `TestWorkspaceFileWriteRefusesSymlinks` 含 3 个子测试；既有测试一行不改）

**Out of scope**（一律不改）：
- `pkg/home/pathguard_unix.go`、`pkg/home/pathguard_windows.go`（`OpenNoFollowForWrite` 保持 `O_EXCL` 原语义）。
- `pkg/gateway/skills_download.go`（注意其 `:864-868` 已 `Lstat` 拒 symlink、`:874` 仍 `os.WriteFile` —— 有残余 TOCTOU 窗口，只报告不改）与 `pkg/gateway/memories_api.go`、`pkg/memory/files.go`（已拒 symlink 且原子写，不改）。
- `handleWorkspaceRename` / `handleWorkspaceEntryDelete` 的 handler 代码不改（但它们经 `resolveFilesPath` 共享 `ResolveWithinRoots`，行为收紧见 Maintenance）。
- `pkg/tool`、`pkg/architecture/cache_test.go`（`fanOutBudgets` 绝不能上调）、`pkg/architecture/testdata/*`（不跑 `package-graph.sh`、不动 SQL 快照）、`session_files.go`、`project_dirs.go`。
- `plans/`、`plans/README.md`、`.git/` 下任何文件。也不要运行 `scripts/package-graph.sh` 或 `go clean -cache`。

## Git workflow

- 你由 dispatch 放进 `.worktrees/568-workspace-symlink-write-escape`、分支 `568-workspace-symlink-write-escape`
  （以 dispatch 实际给你的为准）；不要创建、重命名或切换 worktree/分支，不要 push、不要 merge、不要 rebase。
- **Bootstrap（在任何 `go test`/`go vet` 前执行一次）**：
  `libtokenizers`/`pdfium` 的 `.gitignore` 规则带尾斜杠，所以建**真实**父目录、只链内部明确平台子目录；
  `third_party/silk` 是 tracked 目录禁止往里链接；拷 `pkg/gateway/dist` 内容供 embed/架构测试使用：

  ```bash
  MAIN=/Users/doudou/workspace/unionj-cloud/forebrain-harness
  mkdir -p third_party/libtokenizers third_party/pdfium pkg/gateway/dist
  for sub in libtokenizers pdfium; do
    for p in darwin_amd64 darwin_arm64 windows_amd64 linux_amd64 linux_arm64; do
      if [ -d "$MAIN/third_party/$sub/$p" ]; then ln -sfn "$MAIN/third_party/$sub/$p" "third_party/$sub/$p"; fi
    done
  done
  test -d third_party/silk
  cp -R "$MAIN/pkg/gateway/dist/." pkg/gateway/dist/
  test -z "$(git status --porcelain)"
  ```
  期望整个块 exit 0（最后 `test -z` 确认工作树干净）。

- 建议 2–3 个逻辑提交（例如 `pathguard` Lstat + 测试一个、gateway 拒 symlink 与原子写 + 测试一个；或合并为一个干净提交均可，关键是先完成 Step 1 红测并保留红输出再改生产代码）。
  提交前把消息写入 worktree 外 `mktemp` 文件，跑 `scripts/check-commit-message.sh "$msg"` 通过后 `git add` **显式 4 个 in-scope 文件**（严禁 `-A`/`.`）并 `git commit -s -F "$msg"`：
  - 标题 conventional commit，≤100 字符、冒号后小写/数字开头、无句尾点，例如 `fix(gateway): refuse symlink targets on workspace file writes` 或 `fix(home): reject dangling symlinks in ResolveWithinRoots`。
  - `Executed-by:` 写本次执行器自己 UI footer 的 `Model@Effort`（本次派发记录为 `qoqo/Kimi-K3.2-Flash`、runtime effort `max`，即 `Executed-by: qoqo/Kimi-K3.2-Flash@max`；若自身 UI footer 不同以自身 UI footer 原值为准，禁止内部 id `kmodel`），作为正文最后一个 footer；随后 `git commit -s` 自动加一行 `Signed-off-by: wubin1989 <328454505@qq.com>`。
  - 提交后立即核对 `git log -1 --format=%B` 中 `^Executed-by:`、`^Signed-off-by:` 各恰好 1 行。

## Steps

### Step 0: 改动前基线采集（未改任何源码/测试、应用任何 `BEGIN EDIT` 块之前执行）

本 Step **必须在 Step 1 的 s1 测试块应用之前跑完**——否则刚加的红测会混进“基线失败集合”，导致 Step 4 的 SAME-SET 比对假失败（advisor 干跑实测抓到过一次这类顺序错，已把基线独立成前置 Step 0）。

1. 先跑上方 Commands 表下「`pkg/tool` 7 个精确路径/链接守卫命令」代码块 → 未改代码基线期望 `rc=0 top_pass=7 top_fail=0` 且末尾 `test` exit 0（若不满足，说明本机环境基线异常或上游已变，STOP 报告，不要改生产代码去追）。
2. 再跑 `pkg/gateway` 全包基线（把基线失败名集合与退出码写到 `/private/tmp`、文件名带本 worktree basename，跨 shell 调用确定性同名、不同 worktree 不冲突）：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)" GOTMPDIR="$(mktemp -d /private/tmp/fb-gotmp-568.XXXXXX)" FOREBRAIN_HOME="$(mktemp -d)"
tag=$(basename "$PWD")
log="/private/tmp/fb-568-gw-base-$tag.log"
fails="/private/tmp/fb-568-gw-base-$tag.fails"
rcfile="/private/tmp/fb-568-gw-base-$tag.rc"
FOREBRAIN_HOME="$FOREBRAIN_HOME" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -count=1 > "$log" 2>&1
rc=$?
grep -E '^--- FAIL:' "$log" | sed -E 's/ \([0-9.]+s\)$//' | sort -u > "$fails"
cat "$fails"
bf=$(grep -c 'build failed' "$log" || true)
echo "$rc" > "$rcfile"
rm -f "$log"
echo "gw-base exit=$rc build_failed=$bf fails=$(wc -l < "$fails" | tr -d ' ')"
test "$bf" = "0" && test "$rc" -le 1
```
期望末尾 `test` exit 0、`build_failed=0`（advisor 实测未加测试的 `002ae1f2` 基线预期 `exit=0 fails=0`；以你实采的 `.fails` 与 `.rc` 文件为准，**保留到 Step 4 比对完成后由 Step 4 代码块自删**）。同时确认 Drift 块已在 Bootstrap 前通过、Bootstrap 后工作树干净。

### Step 1: 先只加回归测试，跑出行为红（不改任何生产代码）

应用 2 个 `group=s1` 的 `EDIT` 块（只改两个 `_test.go` 文件；只用基线已有符号，编译必过；不加新 import）。

1. `pkg/home` 新测试在基线上：`link.txt -> outside/missing.txt`（目标不存在），当前 `ResolveWithinRoots` 走最近父目录返回 `(link, nil)`，`errors.Is(err, ErrPathNotAllowed)` 为 false → FAIL。
2. `pkg/gateway` 新测试在基线上：子测试 1 对悬空链接写入实际返回 200 并在根外创建 `evil.txt`（期望 400 + `NoFileExists`）→ FAIL；
   子测试 2 对根内普通文件的 symlink 写入实际返回 200 并把 `seed.md` 从 `"seed"` 改成 `"changed"`（期望 400 且 `"seed"` 不变）→ FAIL；
   子测试 3 正例（新建 200、覆盖 200 内容更新为 `"v2"`、`create:true` 冲突 409）在基线上**必须 PASS**（证明红来自缺陷本身而非夹具坏）。

<!-- BEGIN EDIT id=s1-home-test path=pkg/home/pathguard_test.go group=s1 -->
Find:
```go
func TestResolveWithinRoots_AllowsSymlinkInsideRoot(t *testing.T) {
```
Replace with:
```go
func TestResolveWithinRoots_BlocksDanglingSymlink(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	link := filepath.Join(root, "dangling.txt")
	testkit.SymlinkOrSkip(t, filepath.Join(outside, "missing.txt"), link)
	if _, err := ResolveWithinRoots(link, []string{root}); !errors.Is(err, ErrPathNotAllowed) {
		t.Fatalf("dangling symlink ResolveWithinRoots err = %v, want ErrPathNotAllowed", err)
	}
}

func TestResolveWithinRoots_AllowsSymlinkInsideRoot(t *testing.T) {
```
<!-- END EDIT -->

<!-- BEGIN EDIT id=s1-gateway-test path=pkg/gateway/files_write_test.go group=s1 -->
Find:
```go
// TestWorkspaceWritesRefuseEscapes pins the containment: a traversal, a
// symlink out of the root, .git, .versions, and the root itself are all
// refused by every write endpoint.
func TestWorkspaceWritesRefuseEscapes(t *testing.T) {
```
Replace with:
```go
func TestWorkspaceFileWriteRefusesSymlinks(t *testing.T) {
	put := func(t *testing.T, s *Server, body map[string]any) *httptest.ResponseRecorder {
		t.Helper()
		rec := httptest.NewRecorder()
		s.handleWorkspaceFileWrite(rec, writeReq(t, http.MethodPut, "/api/workspace/file?session_id=S1", body))
		return rec
	}

	t.Run("dangling symlink to outside root is refused", func(t *testing.T) {
		s, root := workspaceWriteServer(t)
		outside := t.TempDir()
		evil := filepath.Join(outside, "evil.txt")
		testkit.SymlinkOrSkip(t, evil, filepath.Join(root, "link.txt"))
		rec := put(t, s, map[string]any{"path": "link.txt", "content": "pwned"})
		require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
		require.NoFileExists(t, evil)
	})

	t.Run("symlink to inside-root file is refused", func(t *testing.T) {
		s, root := workspaceWriteServer(t)
		testkit.SymlinkOrSkip(t, filepath.Join(root, "notes", "seed.md"), filepath.Join(root, "alias.md"))
		rec := put(t, s, map[string]any{"path": "alias.md", "content": "changed"})
		require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
		raw, err := os.ReadFile(filepath.Join(root, "notes", "seed.md"))
		require.NoError(t, err)
		require.Equal(t, "seed", string(raw))
	})

	t.Run("regular create overwrite and conflict unchanged", func(t *testing.T) {
		s, root := workspaceWriteServer(t)
		rec := put(t, s, map[string]any{"path": "notes/new.md", "content": "v1", "create": true})
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		rec = put(t, s, map[string]any{"path": "notes/new.md", "content": "v2"})
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		raw, err := os.ReadFile(filepath.Join(root, "notes", "new.md"))
		require.NoError(t, err)
		require.Equal(t, "v2", string(raw))
		rec = put(t, s, map[string]any{"path": "notes/new.md", "content": "v3", "create": true})
		require.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	})
}

// TestWorkspaceWritesRefuseEscapes pins the containment: a traversal, a
// symlink out of the root, .git, .versions, and the root itself are all
// refused by every write endpoint.
func TestWorkspaceWritesRefuseEscapes(t *testing.T) {
```
<!-- END EDIT -->

**Verify 1（红测计数块，期望 `home_rc=1 home_fail=1` 与 `gw_rc=1 gw_top_pass=0 gw_top_fail=1`，无编译失败，正例子测试 PASS）**：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)" GOTMPDIR="$(mktemp -d /private/tmp/fb-gotmp-568.XXXXXX)" FOREBRAIN_HOME="$(mktemp -d)"
log1=$(mktemp /private/tmp/fb-568-redhome.XXXXXX)
FOREBRAIN_HOME="$FOREBRAIN_HOME" CGO_ENABLED=1 go test -tags fts5 ./pkg/home -run '^TestResolveWithinRoots_BlocksDanglingSymlink$' -count=1 -v > "$log1" 2>&1
home_rc=$?
home_fail=$(grep -c '^--- FAIL: ' "$log1")
cat "$log1"
log2=$(mktemp /private/tmp/fb-568-redgw.XXXXXX)
FOREBRAIN_HOME="$FOREBRAIN_HOME" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -run '^TestWorkspaceFileWriteRefusesSymlinks$' -count=1 -v > "$log2" 2>&1
gw_rc=$?
gw_top_pass=$(grep -c '^--- PASS: ' "$log2")
gw_top_fail=$(grep -c '^--- FAIL: ' "$log2")
cat "$log2"
pos_pass=$(grep -c 'PASS: TestWorkspaceFileWriteRefusesSymlinks/regular_create_overwrite_and_conflict_unchanged' "$log2")
rm -f "$log1" "$log2"
echo "home_rc=$home_rc home_fail=$home_fail gw_rc=$gw_rc gw_top_pass=$gw_top_pass gw_top_fail=$gw_top_fail pos_pass=$pos_pass"
test "$home_rc" = 1 && test "$home_fail" = 1 && test "$gw_rc" = 1 && test "$gw_top_pass" = 0 && test "$gw_top_fail" = 1 && test "$pos_pass" = 1
```
期望最后打印 `home_rc=1 home_fail=1 gw_rc=1 gw_top_pass=0 gw_top_fail=1 pos_pass=1` 且 `test` exit 0，输出无 `build failed`。
若不满足，STOP 报告实际输出。

### Step 2: `ResolveWithinRoots` 改用 `Lstat` 识别链接本体，悬空链接返回 `ErrPathNotAllowed`

应用 1 个 `group=s2` 的 `EDIT` 块（只改 `pkg/home/pathguard.go` 的现有路径分支；`os.Lstat` 只用 stdlib `os` 已 import，`pathguard` 不新增任何 import）。

<!-- BEGIN EDIT id=s2-pathguard-lstat path=pkg/home/pathguard.go group=s2 -->
Find:
```go
	// For existing paths, enforce realpath stays in allowed roots.
	if st, err := os.Stat(abs); err == nil {
		if st.Mode()&os.ModeSymlink != 0 {
			resolved, rerr := filepath.EvalSymlinks(abs)
			if rerr != nil {
				return "", rerr
			}
			if !isWithinRoots(filepath.Clean(resolved), roots) {
				return "", ErrPathNotAllowed
			}
		} else if resolved, rerr := filepath.EvalSymlinks(abs); rerr == nil {
			if !isWithinRoots(filepath.Clean(resolved), roots) {
				return "", ErrPathNotAllowed
			}
		}
		return abs, nil
	}
```
Replace with:
```go
	// For existing paths (including symlinks themselves), enforce realpath stays in allowed roots.
	if st, err := os.Lstat(abs); err == nil {
		if st.Mode()&os.ModeSymlink != 0 {
			resolved, rerr := filepath.EvalSymlinks(abs)
			if rerr != nil {
				// A dangling link's target cannot be proven inside allowed roots.
				return "", ErrPathNotAllowed
			}
			if !isWithinRoots(filepath.Clean(resolved), roots) {
				return "", ErrPathNotAllowed
			}
		} else if resolved, rerr := filepath.EvalSymlinks(abs); rerr == nil {
			if !isWithinRoots(filepath.Clean(resolved), roots) {
				return "", ErrPathNotAllowed
			}
		}
		return abs, nil
	}
```
<!-- END EDIT -->

**Verify**：
1. 跑上方「home 全包命令」→ exit 0 `ok`（整个 `pkg/home` 全绿，包括既有 4 个 `TestResolveWithinRoots_*` 与新用例）。
2. 核对 `^TestResolveWithinRoots_` 顶层 PASS 恰为 5：
```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)" GOTMPDIR="$(mktemp -d /private/tmp/fb-gotmp-568.XXXXXX)" FOREBRAIN_HOME="$(mktemp -d)"
log=$(mktemp /private/tmp/fb-568-pg.XXXXXX)
FOREBRAIN_HOME="$FOREBRAIN_HOME" CGO_ENABLED=1 go test -tags fts5 ./pkg/home -run '^TestResolveWithinRoots_' -count=1 -v > "$log" 2>&1
rc=$?
pass_n=$(grep -c '^--- PASS: ' "$log")
fail_n=$(grep -c '^--- FAIL: ' "$log")
rm -f "$log"
echo "rc=$rc top_pass=$pass_n top_fail=$fail_n"
test "$rc" = 0 && test "$pass_n" = "5" && test "$fail_n" = "0"
```
3. 预期的 gateway 中间态（只跑聚焦测试观察，不要求整包绿）：
   `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)" GOTMPDIR="$(mktemp -d /private/tmp/fb-gotmp-568-s2.XXXXXX)" FOREBRAIN_HOME="$(mktemp -d)"; CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -run '^TestWorkspaceFileWriteRefusesSymlinks$' -count=1 -v`
   期望：子测试 1（`dangling_symlink_to_outside_root_is_refused`）**PASS**（`resolveFilesPath` 已把悬空链接拒为 400），
   子测试 3（`regular_create_overwrite_and_conflict_unchanged`）**PASS**，子测试 2（`symlink_to_inside-root_file_is_refused`）**仍 FAIL**
   （指向根内普通文件的 symlink 在 `ResolveWithinRoots` 仍允许返回，等 Step 3 在写入层拒 symlink）。这是计划设计的中间态，Step 3 后全绿。

### Step 3: 写前拒 symlink，并改为同目录临时文件原子覆盖写（零新增 import、fan-out 不变）

依次应用 2 个 `group=s3` 的 `EDIT` 块（都在 `pkg/gateway/files_write.go`，互不重叠）：
- 先判 `symlink`（回 400 `"path is a symbolic link"`）再判 `create`（409）与 `IsDir`（400），保证 `create:true` 打到 symlink 上也是 400；
- 覆盖已存在普通文件保留原权限 `mode = info.Mode().Perm()`，新建默认 `0o644`；
- `writeWorkspaceFileAtomic` 在目标同目录 `os.CreateTemp` 写临时文件，失败/提前返回用 `defer` 清理临时文件，`Chmod`→`Write`→`Close`→`os.Rename` 原子覆盖（同文件系统内 rename，支持覆盖截断、不跟随叶子 symlink、不改硬链接共享 inode）；
- **禁止**新增 `"github.com/forebrain-harness/forebrain-harness/pkg/home"` 或其他任何 import。

<!-- BEGIN EDIT id=s3-gateway-write-block path=pkg/gateway/files_write.go group=s3 -->
Find:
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
Replace with:
```go
	mode := os.FileMode(0o644)
	if info, statErr := os.Lstat(target); statErr == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			http.Error(w, "path is a symbolic link", http.StatusBadRequest)
			return
		}
		if create {
			http.Error(w, "file already exists", http.StatusConflict)
			return
		}
		if info.IsDir() {
			http.Error(w, "not a file", http.StatusBadRequest)
			return
		}
		mode = info.Mode().Perm()
	} else if !os.IsNotExist(statErr) {
		http.Error(w, statErr.Error(), http.StatusInternalServerError)
		return
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if err := writeWorkspaceFileAtomic(target, []byte(body.Content), mode); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
```
<!-- END EDIT -->

<!-- BEGIN EDIT id=s3-gateway-helper path=pkg/gateway/files_write.go group=s3 -->
Find:
```go
// handleWorkspaceRename answers POST /api/workspace/rename: it renames a file
// or a directory within the file view, refusing an existing target, the root
// itself, a move of a directory into itself, and any whole skill directory.
func (s *Server) handleWorkspaceRename(w http.ResponseWriter, r *http.Request) {
```
Replace with:
```go
// writeWorkspaceFileAtomic writes content to a temporary file beside target and
// renames it over target, so an overwrite never writes through a symlink (nor
// through a hard link's shared inode) and never leaves a half-written file.
func writeWorkspaceFileAtomic(target string, content []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(target), ".workspace-write-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer func() { _ = os.Remove(tmpPath) }()
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(content); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpPath, target)
}

// handleWorkspaceRename answers POST /api/workspace/rename: it renames a file
// or a directory within the file view, refusing an existing target, the root
// itself, a move of a directory into itself, and any whole skill directory.
func (s *Server) handleWorkspaceRename(w http.ResponseWriter, r *http.Request) {
```
<!-- END EDIT -->

**Verify（全绿）**：
1. 跑 `gofmt -l` 4 个 in-scope 文件（无输出）；如新增代码因编辑器缩进导致 gofmt 提示，只允许 `gofmt -w` 本计划 4 个 in-scope 文件并复查无 diff 外的变化。
2. 精确三测试回归（新测试 + 两个兄弟防越界/skill draft 回归）：
```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)" GOTMPDIR="$(mktemp -d /private/tmp/fb-gotmp-568.XXXXXX)" FOREBRAIN_HOME="$(mktemp -d)"
log=$(mktemp /private/tmp/fb-568-gw3.XXXXXX)
FOREBRAIN_HOME="$FOREBRAIN_HOME" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -run '^(TestWorkspaceFileWriteRefusesSymlinks|TestWorkspaceWritesRefuseEscapes|TestWorkspaceSkillWriteLandsInDraft)$' -count=1 -v > "$log" 2>&1
rc=$?
pass_n=$(grep -c '^--- PASS: ' "$log")
fail_n=$(grep -c '^--- FAIL: ' "$log")
rm -f "$log"
echo "rc=$rc top_pass=$pass_n top_fail=$fail_n"
test "$rc" = 0 && test "$pass_n" = "3" && test "$fail_n" = "0"
```
3. `^TestWorkspaceFile` 前缀聚焦（期望 **9** 个顶层 PASS：`8` 个既有 + `1` 个新）：
```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)" GOTMPDIR="$(mktemp -d /private/tmp/fb-gotmp-568.XXXXXX)" FOREBRAIN_HOME="$(mktemp -d)"
log=$(mktemp /private/tmp/fb-568-gwf.XXXXXX)
FOREBRAIN_HOME="$FOREBRAIN_HOME" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -run '^TestWorkspaceFile' -count=1 -v > "$log" 2>&1
rc=$?
pass_n=$(grep -c '^--- PASS: ' "$log")
fail_n=$(grep -c '^--- FAIL: ' "$log")
rm -f "$log"
echo "rc=$rc top_pass=$pass_n top_fail=$fail_n"
test "$rc" = 0 && test "$pass_n" = "9" && test "$fail_n" = "0"
```
4. 跑上方「`pkg/tool` 7 个精确路径/链接守卫命令」代码块 → `rc=0 top_pass=7 top_fail=0`（与 Step 0 基线一致全绿；若有与拒悬空链接直接相关的新失败，STOP 报告测试名，不改 scope 外测试）。

### Step 4: 全量门禁、fan-out 证明与 scope/提交核对

1. 跑 Commands 表里的 `gofmt`、`vet`、`home 全包`、`架构守卫`（整包 `pkg/architecture` `ok`，证明 `TestFanOutOnlyShrinks` 下 `gateway` fan-out 仍 19、文件配对/SQL 快照无变化），并复跑 Step 3 的两个 gateway 聚焦块确认新测试 PASS。
2. `pkg/gateway` 全包改后 SAME-SET（与 Step 0 落盘的 `/private/tmp/fb-568-gw-base-<worktree basename>.fails` 比较，同时核对退出码与基线一致、无编译失败）：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)" GOTMPDIR="$(mktemp -d /private/tmp/fb-gotmp-568.XXXXXX)" FOREBRAIN_HOME="$(mktemp -d)"
tag=$(basename "$PWD")
base_fails="/private/tmp/fb-568-gw-base-$tag.fails"
base_rc="/private/tmp/fb-568-gw-base-$tag.rc"
log="/private/tmp/fb-568-gw-after-$tag.log"
test -f "$base_fails" && test -f "$base_rc" || { echo "STOP: missing baseline files"; exit 1; }
FOREBRAIN_HOME="$FOREBRAIN_HOME" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -count=1 > "$log" 2>&1
rc=$?
fails=$(mktemp /private/tmp/fb-568-gw-after-fails.XXXXXX)
grep -E '^--- FAIL:' "$log" | sed -E 's/ \([0-9.]+s\)$//' | sort -u > "$fails"
diff -u "$base_fails" "$fails"
d=$?
bf=$(grep -c 'build failed' "$log" || true)
brc=$(cat "$base_rc")
rm -f "$log" "$fails" "$base_fails" "$base_rc"
echo "after_exit=$rc base_exit=$brc diff_rc=$d build_failed=$bf"
test "$d" = 0 && test "$rc" = "$brc" && test "$bf" = "0"
```
期望 `after_exit` 等于 `base_exit`、`diff_rc=0`、`build_failed=0` 且末尾 `test` exit 0（基线为 0 失败时这里实测也是 `after_exit=0 base_exit=0`）。

3. 静态计数锚（在 worktree 根目录一次执行）：
```bash
test "$(grep -c 'os.Stat(abs)' pkg/home/pathguard.go || true)" = "0" &&
test "$(grep -c 'os.Lstat(abs)' pkg/home/pathguard.go || true)" = "1" &&
test "$(grep -cF 'writeWorkspaceFileAtomic(' pkg/gateway/files_write.go)" = "2" &&
test "$(grep -c 'OpenNoFollowForWrite' pkg/gateway/files_write.go || true)" = "0" &&
test -z "$(grep -rn 'writeWorkspaceFileAtomic' pkg/gateway --include='*.go' | grep -v 'pkg/gateway/files_write.go:' || true)" &&
echo "GREP_ANCHORS_OK"
```
（`writeWorkspaceFileAtomic(` 带左括号，只命中 `func` 定义与 1 次调用 = **2**，不会误数 doc 注释。）

4. 完成提交后，在**一次 shell 调用**里执行下面纯 POSIX `/bin/sh` 块（把 `BASE` 单引号占位文字替换为开工时记录的完整 40 位小写 hex SHA）：

```bash
BASE='<PASTE_YOUR_40_HEX_START_HEAD_HERE>'
case "$BASE" in *[!0-9a-f]* | "") echo "invalid BASE: set literal 40-hex SHA" >&2; exit 1 ;; esac
test "${#BASE}" = "40" || { echo "BASE must be 40 hex chars" >&2; exit 1; }
got=$(git diff --name-only "$BASE" HEAD | sort)
want=$(printf '%s\n' pkg/gateway/files_write.go pkg/gateway/files_write_test.go pkg/home/pathguard.go pkg/home/pathguard_test.go | sort)
test -z "$(git status --porcelain)" || { echo "worktree not clean:"; git status --porcelain; exit 1; }
test "$got" = "$want" || { echo "scope mismatch: got=[$got] want=[$want]" >&2; exit 1; }
for c in $(git rev-list "$BASE..HEAD"); do
  body=$(git log -1 --format=%B "$c") || exit 1
  printf '%s\n' "$body" | scripts/check-commit-message.sh - || exit 1
  test "$(printf '%s\n' "$body" | grep -c '^Signed-off-by:')" = "1" || { echo "bad Signed-off-by count in $c" >&2; exit 1; }
  test "$(printf '%s\n' "$body" | grep -c '^Signed-off-by: wubin1989 <328454505@qq.com>$')" = "1" || { echo "wrong signoff identity in $c" >&2; exit 1; }
  test "$(printf '%s\n' "$body" | grep -c '^Executed-by:')" = "1" || { echo "bad Executed-by count in $c" >&2; exit 1; }
done
echo "SCOPE_AND_COMMITS_OK $(git rev-list --count "$BASE..HEAD") commits"
```
→ 期望打印 `SCOPE_AND_COMMITS_OK <N> commits` 且 exit 0。向 advisor 报告 `BASE` 与提交 SHA。

## Test plan

- 新增（均在 Step 1 先落、基线跑出红/正例绿后实现）：
  - `TestResolveWithinRoots_BlocksDanglingSymlink`（`pkg/home/pathguard_test.go`）：悬空叶子链接指向根外不存在文件，期望 `errors.Is(err, ErrPathNotAllowed)`。基线行为红，Step 2 后绿。
  - `TestWorkspaceFileWriteRefusesSymlinks`（`pkg/gateway/files_write_test.go`，1 顶层含 3 子测试）：
    ① 根内悬空 symlink 指向根外 `evil.txt` → PUT 期望 400 且 `evil.txt` 不存在（基线 200 且 `evil.txt` 被创建 → 行为红）；
    ② 根内 symlink 指向根内 `notes/seed.md` → PUT 期望 400 且 `seed.md` 仍为 `"seed"`（基线 200 且被改写 → 行为红）；
    ③ 正例对照：普通新建 200、覆盖保存 200 且完整替换为 `"v2"`（防 `O_EXCL` 式过度修复）、`create:true` 冲突 409（基线即 PASS，防假红/防过度修复）。
- 既有回归覆盖点（由 `^TestWorkspaceFile` 9 顶层、精确 3 测试、`pkg/home` 全包、`pkg/tool` 7 守卫、`pkg/gateway` 全包 SAME-SET 与 `pkg/architecture` 全包覆盖）：
  `TestWorkspaceFileReadWriteCreateRenameDelete` 覆盖写与重命名；`TestWorkspaceWritesRefuseEscapes` 越界/链接越界/`.git`/`.versions`/根目录拒绝；
  `TestWorkspaceSkillWriteLandsInDraft` versioned skill 写重定向进 draft；`TestWorkspaceFileWriteAcceptsEscapedNonASCIIContent`（`8a8a0567` 预算）、
  `TestWorkspaceFileWriteRefusesTrailingJSON`（拒绝尾随 JSON）不变；`TestResolveWithinRoots_AllowsSymlinkInsideRoot`（链接目录下新子文件路径非悬空，仍放行且返回 Clean 路径）不变。

## Done criteria

Machine-checkable（executor 自跑；advisor 会在 worktree 独立重跑）：

- [ ] Step 1 在改任何生产代码前真实输出 `home_rc=1 home_fail=1 gw_rc=1 gw_top_pass=0 gw_top_fail=1 pos_pass=1`（断言红非编译红、正例 PASS），Step 2 中间态与 Step 3 全绿符合计划预期。
- [ ] `gofmt -l` 4 个 in-scope 文件无输出；`go vet -tags fts5 ./pkg/home ./pkg/gateway`（带 `PKG_CONFIG_PATH`）exit 0。
- [ ] `go test -tags fts5 ./pkg/home -count=1` `ok`；`^TestResolveWithinRoots_` 5 顶层 PASS；`^TestWorkspaceFile` 9 顶层 PASS；精确 3 测试块 3 顶层 PASS；`pkg/tool` 7 守卫 `7` 顶层 PASS 0 FAIL。
- [ ] `pkg/gateway` 全包失败测试名集合与 Step 0 未改代码基线逐字节一致（SAME-SET）、改后退出码等于 Step 0 `.rc` 记录的基线退出码且无 `build failed`（advisor 实测未加测试的 `002ae1f2` 基线预期为 `exit=0 fails=0`；以 Step 0 实采文件为准）；`pkg/architecture` 整包 `ok`（证明 `gateway` fan-out 未涨）。
- [ ] Step 4 第 3 项 grep 块输出 `GREP_ANCHORS_OK`（`os.Stat(abs)` 0、`os.Lstat(abs)` 1、`writeWorkspaceFileAtomic(` 2、`OpenNoFollowForWrite` 0，helper 只在 `files_write.go`）。
- [ ] Step 4 第 4 项单调用 POSIX 块 exit 0 打印 `SCOPE_AND_COMMITS_OK`：相对 40 位 hex `BASE` 恰好改 4 个 in-scope 文件，`git status --porcelain` 干净，提交均过脚本且 `Signed-off-by`/`Executed-by` 各 1 行；未改 `fanOutBudgets`、`plans/`、`.git/info/exclude`。
- [ ] `plans/README.md` 状态行与本计划文件由 advisor 维护（executor 跳过）。

## STOP conditions

触发任一条立即停止并报告（不要即兴绕过）：

1. 任一 `Find` 块在目标文件中出现次数不是恰好 1 次；或 Drift `DRIFT_OK` 块失败且 `Current state`/目标代码内容与摘录不一致（仅行号移动不算内容不一致）。
2. Step 1 红测出现 `build failed`/编译错误、未得到精确的红计数组合、或正例子测试 `regular create overwrite and conflict unchanged` 在基线上也失败。
3. Step 2 后现有 `pkg/home` 测试（尤其 `TestResolveWithinRoots_AllowsSymlinkInsideRoot`）变红——说明有既有语义契约依赖旧行为，**不要改既有断言硬凑**，STOP 报告。
4. Step 3 后普通文件的 `create=false` 覆盖或 `create=true` 新建失败（如覆盖 500、内容残留、权限异常），或 `pkg/tool` 7 个守卫相对基线出现新失败——STOP 报告，不改 scope 外测试。
5. 发现必须让 `files_write.go` import `pkg/home`、上调 `fanOutBudgets["gateway"]`、修改 `pathguard_unix.go`/`pathguard_windows.go` 或修改其他 scope 外文件才能通过门禁——STOP 报告冲突，不要越界改文件。
6. 某一步 Verify 在合理检查粘贴/命令拼写后连续失败两次。

## Maintenance notes

- **共享 `ResolveWithinRoots` 的收紧半径（必须写进交付报告）**：`home.ResolveWithinRoots` 经 `tool.ResolveWithinRoots` 同时服务
  `handleWorkspaceFileWrite`、`handleWorkspaceRename`/`handleWorkspaceEntryDelete`、workspace tree、以及 `project_dirs.go` 的项目目录/上传解析，
  还有 `pkg/tool` 的 `write_file`/`apply_patch` 路径解析。改为 `Lstat` 后，任何**悬空的叶子符号链接本身**在这些入口都会被拒 `ErrPathNotAllowed`（此前返回词法路径放行）——
  包括 `write_file` 原本用 `atomicWrite` rename 可安全替换悬空链接自身的场景，现在也提前在解析层拒绝。方向更安全，但属于跨入口可观察行为收紧；非悬空内部链接与非链接路径保持原语义。
  本计划只改 in-scope 4 文件，不改上述调用方代码，只要求在报告中如实记录这一半径。
- **原子覆盖写的收益与边界**：`Lstat` 拒已存在 symlink（400）+ 同目录临时文件 `os.Rename` 覆盖消除了 `Lstat` 到写的叶子链接替换窗口，也不写穿硬链接共享 inode；
  `Rename` 后文件 inode 会变（不影响新打开的读者，原先打开旧 inode 的 fd 仍读旧内容）。覆盖时保留原 `Perm()` 位（与记忆 `FileService.Write` 一致）。
  残余边界（既有设计，不在本次扩大）：`skillRedirect`（`files_write.go:245`）重定向后的 draft `target` 未再独立跑一次 `ResolveWithinRoots`；父目录级并发换链接不在文件 `Rename` 防护内。
- 同类未覆盖项（只报告不改）：`pkg/gateway/skills_download.go:874` 在 `Lstat` 后仍用 `os.WriteFile`（同类 TOCTOU 窗口）；`req.Skill`/`resolveSkillSubdir` 等其他已知问题归各自计划。
- 任何新增工作区写入口应复用「`ResolveWithinRoots` 包含性 + `Lstat` 拒链接 + 原子 rename 覆盖」的写法，不要再回退成直接 `os.WriteFile` 跟随链接。

## Review notes

- 2026-12-30 对账刷新（基线 `002ae1f2`）：`files_write.go`/`files_write_test.go` 自原稿 `26983161` 有两笔已合入提交（`8a8a0567` 转义预算/尾随 JSON、`95910ceb` 统一 `decodeJSONBody` 并移除 `encoding/json` import），只把落盘段行号从 `:243` 推到 `:250` 并新增 85 行测试，落盘目标段原文未变；`pathguard.go`/`pathguard_test.go` 自原稿 0 改动。原稿顶部 `<same paths>` 占位与 `26983161` diff 非空误判已改为 `002ae1f2` 显式 4 路径。
- 对账发现的两个 BLOCKER 已在刷新稿根治（无需改范围文件数）：
  ①原稿 Step 2 用 `OpenNoFollowForWrite`（`O_CREAT|O_EXCL`，无 `O_TRUNC`）做覆盖保存会让 `create=false` 必失败，打红既有覆盖测试；改为同目录临时文件 + `os.Rename` 原子覆盖（对齐 `writeMemoryFileAtomic` 先例）。
  ②原稿让 `pkg/gateway` import `pkg/home` 会把 `gateway` fan-out 从 19 推到 20，撞破 `fanOutBudgets["gateway"]=19`（且原 Done 不跑 `pkg/architecture` 漏检）；改为只复用 `files_write.go` 已有的 `os`/`path/filepath`，fan-out 不变，Done 加整包 `pkg/architecture` 硬门。
- 其他修正：补上**先红后绿**（原稿只改后跑绿）；红测只用基线已有符号（避免新 helper 编译红），配正例子测试基线 PASS 作对照；用真实夹具 `workspaceWriteServer`/`writeReq` 与 `testkit.SymlinkOrSkip` 替代不存在的 `newTestServer`/未定义 `tmpDir`/裸 `os.Symlink`；`rerr != nil` 明确返回 `ErrPathNotAllowed`（映射 400 而非 500）；去掉 `<same paths>`、`Step 4` 悬空引用、表格裸 `|` 和 Done 中 README 与 `git status` 互斥条件；补内层 symlink Bootstrap、显式提交消息文件校验、纯 POSIX 无 `<(...)` 无跨调用变量的 scope/commit 块（`git rev-list` 用 `"$BASE..HEAD"` 区间）。advisor 全链路干跑实测（2026-12-30，`/bin/sh`、临时 detached worktree 基线 `002ae1f2`、从正式文件解析 5 个 EDIT 块 `s1=2/s2=1/s3=2`）：Drift 与 Bootstrap 块 exit 0（Bootstrap 内 `git status --porcelain` 为空）；Step 0 未改代码基线 `pkg/tool` 7 守卫 `7/0` 全绿、`pkg/gateway` 全包实测 `gw-base exit=0 build_failed=0 fails=0`；Step 1 红测块实测精确输出 `home_rc=1 home_fail=1 gw_rc=1 gw_top_pass=0 gw_top_fail=1 pos_pass=1`（无编译失败、正例子测试 PASS）；Step 2 后 `pkg/home` 全包 ok、5 个 `TestResolveWithinRoots_` 顶层 PASS，gateway 中间态恰为子测试 1 PASS、子测试 3 PASS、子测试 2 以 `expected: 400 actual: 200` FAIL（注意 Go 子测试名保留连字符：`symlink_to_inside-root_file_is_refused`）；Step 3 后精确 3 测试块 `3/0`、`^TestWorkspaceFile` 块 `9/0`、`pkg/tool` 7 守卫 `7/0`。首轮干跑曾把全包基线误放在 s1 之后采（采进了新红测）及误写子测试连字符为下划线，均已修正后重跑确认。冷读评审结论追加在下方。

### 独立冷读门禁结论（advisor 记录）

- **Reviewer / rounds**: 全新独立 `plan` 冷读评审（未参与起草，独立 `b46f4aaf` / `002ae1f2` 临时 worktree 与 fresh clone 全链路实测）→ 第 1 个完整轮次 **REVISE**（仅 2 条文字标签缺陷：F1 medium Step 2 item 3 子测试名把保留连字符的 `symlink_to_inside-root_file_is_refused` 误写成下划线；F2 low Current state 把 400 映射函数误写为 `writeFilesRootError` 而非 `writeWorkspacePathError`；另有非阻断 side note 建议 Step 2 item 3 内联命令补 `GOTMPDIR`）。评审者独立实测了全部代码块/红绿计数/变异权限测试/fresh clone Bootstrap/反例 scope，确认机制与 scope 设计本身无缺陷。
- **修订与闭环（原审者 focused closure，不计新完整轮）**: advisor 三处全部落盘（F1 改连字符；F2 改 `` `writeWorkspacePathError`（`pkg/gateway/files_write.go:452-455`） `` 并注明非路径错误 fall through 到 `writeFilesRootError`；Step 2 item 3 内联命令补末尾 `X` 的 `GOTMPDIR`），闭环前文件 SHA-256 `ecb490be95344321856f1a882e4a9ff7271c56b29e8365ea3ad35552931a1ac3`。原审者复核返回 **`VERDICT: APPROVE`，F1 / F2 / SIDE_NOTE_GOTMPDIR 全部 CLOSED**，并核对 5 个 EDIT 块（`s1=2, s2=1, s3=2`）`Find` 全部 `count==1`、所有 `mktemp` 模板以 `X` 结尾、主检出未动。
- **执行前置复核（advisor）**: `dev` HEAD `b46f4aaff748f4a841d09f2608c4867157197ad1`，4 个目标文件 `git diff 002ae1f2` 与 `git status --porcelain` 均为空（`002ae1f2..b46f4aaf` 仅含 567 的 6 个不相交文件），`plans/` 外无 tracked 改动或 untracked 文件。本节仅为评审记录追加，代码块与 Verify 命令未改。

## Implementation Status

- **Verdict**: **APPROVE**（执行 **0 修订轮**；独立冷读门禁：1 完整轮 REVISE（仅 F1/F2 文字标签）→ 原审者聚焦闭环 **APPROVE**、F1/F2/GOTMPDIR 全 CLOSED）。
- **Worktree / branch**: `.worktrees/568-workspace-symlink-write-escape` / `568-workspace-symlink-write-escape`（合并与复核完成后均已删除；未 push）。
- **Executor task / commits**: `subagent-37fc88b4-12e6-4a19-b6f9-b8fe6e6ece9c`；`BASE=b46f4aaff748f4a841d09f2608c4867157197ad1`，单提交 **`80d33f903105b9fcae969b0894229a4426fba302`**（`fix(gateway): refuse symlink targets on workspace file writes`），4 文件 `+87/−4`。
- **Merge close-out**: 2026-12-30 在主检出 `dev` 执行 `git merge --ff-only 568-workspace-symlink-write-escape`（`b46f4aaf` → **`80d33f90`**），随后 `git worktree remove --force` 与 `git branch -d` 完成清理；未 push，未提交 `plans/`。
- **advisor 独立复核（非信报告自证）**：
  1. **块级逐字节一致**：用 `/private/tmp/fb_plan_blocks.py` 在 `BASE` 原始 blob 上顺序应用 5 个 `EDIT` 块，与执行器提交的 4 个文件逐一 `bytes` 相等（`BLOCK_BYTE_IDENTITY_OK`）——diff 无一行超出计划块。
  2. **Done 全项亲跑全绿**：`gofmt -l` 4 文件无输出；`go vet -tags fts5 ./pkg/home ./pkg/gateway` exit 0；`pkg/home` 全包 `ok`；`^TestResolveWithinRoots_` `5/0`；gateway 精确 3 测试 `3/0`、`^TestWorkspaceFile` `9/0`；`pkg/tool` 7 守卫 `7/0`；`GREP_ANCHORS_OK`；`SCOPE_AND_COMMITS_OK 1 commits`（`check-commit-message.sh` rc 0、`Signed-off-by: wubin1989 <328454505@qq.com>` 与 `Executed-by: qoqo/Kimi-K3.2-Flash@max` 各 1 行）。
  3. **独立基线 SAME-SET**：在临时 detached worktree（`b46f4aaf`）跑 `pkg/gateway` 全包基线 `base_rc=0 base_fails=0`，执行器 worktree 改后 `after_rc=0 after_fails=0 build_failed=0`，失败集合逐字节相等（临时 worktree 与临时目录已清理）。
  4. **两组独立生产回退变异红测**（在 `80d33f90` 临时 detached worktree、保留全部新测试，各自只回退一层生产修复）：
     - 只回退 `pkg/home/pathguard.go` 到 `BASE`：`TestResolveWithinRoots_BlocksDanglingSymlink` 行为红 `rc=1 fail=1 build_failed=0`。
     - 只回退 `pkg/gateway/files_write.go` 到 `BASE`（保留 `pathguard` Lstat 修复）：`TestWorkspaceFileWriteRefusesSymlinks` 整体 `rc=1 top_pass=0 top_fail=1 build_failed=0`，其中子测试 1（根外悬空链接）因子测试路径仍被 `Lstat` 拦截而 **PASS**（`s1_pass=1`）、子测试 2（根内文件链接写入）如期 **FAIL**（`s2_fail=1`）、正例子测试 3 **PASS**（`s3_pass=1`）——实证两层防护各自承重、不可互相替代。
  5. **合入后 `dev` 主树 smoke**：`pkg/home` 全包 `ok`、`TestWorkspaceFileWriteRefusesSymlinks` 与 `TestWorkspaceWritesRefuseEscapes` `ok`；`plans/` 外 `git status --porcelain` 与 untracked 均为空。
- **执行器 NOTES / 残余边界（如实记录，未扩大 scope）**：共享 `ResolveWithinRoots` 收紧半径——悬空叶子 symlink 本身现在在 `handleWorkspaceFileWrite`、rename/delete、workspace tree、`project_dirs.go` 目录/上传解析、`pkg/tool` `write_file`/`apply_patch` 解析处统一拒 `ErrPathNotAllowed`（含 `write_file` 原本可用 rename 安全替换悬空链接的场景；非悬空链接与不存在目标的新建子路径语义不变）。原子覆盖消除叶子链接替换与硬链接共享 inode 写穿、覆盖保留 `Perm()`，但 `Rename` 换 inode（旧 fd 仍读旧内容）；`skillRedirect` 后 draft `target` 未再独立跑 `ResolveWithinRoots` 与父目录并发换链接属既有边界未扩。同类未改项：`pkg/gateway/skills_download.go:874` 仍有 `Lstat` 后 `os.WriteFile` 的 TOCTOU 窗口（只报告不改）。cgo 链接仅有 `libtokenizers.a` macOS 版本与 `-lm` 既有告警。
