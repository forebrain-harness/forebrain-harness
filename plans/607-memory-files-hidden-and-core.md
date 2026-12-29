# Plan 607: 统一记忆文件隐藏段判定并让 List 的 Core 与身份判定同源（F09 + F13 + F46）

- **Generated and delivered by**: qoqo/DeepSeek-Flash@max
- **Review rounds**: 2
- **Last review conclusion**: APPROVE (cross-plan CR607-08 / 607×610 合并树回归：修订后 focused 闭环评审 APPROVE)

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving on. If
> anything in the "STOP conditions" section occurs, stop and report — do not
> improvise. Do not edit `plans/README.md` or this plan file (the reviewer
> maintains their status).
>
> **Drift check (run first)**: `git status --porcelain -- pkg/memory/files.go pkg/memory/files_test.go`
> and read `pkg/memory/files.go` + `pkg/memory/files_test.go` against
> `Current state` below (line numbers may move; the quoted function bodies must
> match). A clean worktree cut from `7d193fea` lacking the main tree's
> uncommitted Excerpt fix (`pkg/memory/recall.go` / `pkg/tui` / `frontend`) is
> **expected** — none of those files is in this plan's Scope. Content mismatch →
> STOP 1.

## Status

- **Priority**: P1
- **Effort**: S
- **Risk**: LOW（只改 `pkg/memory/files.go` 内部三个谓词/查询，不改公共 API 签名、不写库、不迁数据；回滚 = 回退提交）
- **Depends on**: none
- **Category**: bug（管理侧隐藏边界 + Core 一致性，走与 587 管理修复一致的 `bug` 分类）
- **Planned at**: commit `7d193fea`（dev，2026-12-28）

## Owner decisions（本计划已定死的契约，不给执行器留二选一）

1. **一个隐藏谓词，逐段判定，只放行「首段之外的字面 `.` 段」**（跨计划复核 CR607-08 定死的契约）：`memoryHiddenEntry(rel string) bool` 改为按 `/` 逐段检查（先把 `\` 归一为 `/`），**首段以 `.` 开头即隐藏**（`./MEMORY.md` 继续被拒），**任一段是长度 > 1 的点开头名即隐藏**（`.git`、`.secret`、`.dot-note.md`、`..`，任何深度），**唯一放行的是下标 > 0 的字面单点段 `"."`**（当前目录的 no-op 段，路径清洗会折掉，例如 `notes/./dot.md`、`extensions/./ad_hoc/notes/normal.md` 不隐藏）。`resolveMemoryFilePath` 与 `isMemoryFile` 两处统一调用它，不再各写一份判断。与老实现的差异只在「中间的单个 `.` 段」：老谓词只截首段，`notes/./dot.md` 首段是 `notes` 被放行、`./MEMORY.md` 首段 `.` 被拒；把 `"."` 段一律判隐藏会让网关写文件端点把 `notes/./dot.md` 从 200 变成 400。这条规则同时满足两端既有契约：计划 610 新增的 `TestMemoriesFileWriteEchoesCleanedPath`（`pkg/gateway/memories_api_test.go`，不在本计划 Scope）钉 `PUT /api/memories/file?scope=global&path=notes/./dot.md` → **200** 且回显清洗后的 `notes/dot.md`；计划 587 钉 `./MEMORY.md` 仍返回 `ErrMemoryFilePath`（gateway `deleted:0`）。
2. **保持 `./MEMORY.md` 的既有拒绝行为（plan 587 钉住）**：已实读确认 `pkg/home.ValidateArchiveRelPath("./MEMORY.md")` **不拒绝**（`NormalizeForSecurity` 把 `./` 归一成 `MEMORY.md` 并放行），`"./MEMORY.md"` 之所以返回 `ErrMemoryFilePath` 是因为 `resolveMemoryFilePath` 把**原始 `rel`** 传给 `memoryHiddenEntry`，首段 `"."` 以 `.` 开头被当隐藏。新规则里首段 `.` 仍命中（`segment == "."` 的放行只对 `index > 0` 生效），所以 `TestMemoryFileServiceDeleteRefusesCoreFile` 的 `Delete("./MEMORY.md") == ErrMemoryFilePath` 与 `pkg/gateway` 的 `./MEMORY.md` 删除计数（`deleted:0`）都保持原样；**不要为了「美化」在别处额外清洗路径**。反方向的 `notes/./dot.md` 则由 `filepath.Join`/`path.Clean` 自己折成 `notes/dot.md`（`resolveMemoryFilePath` 与 `Read` 返回的 `Path` 都是清洗后的形式），这是既有的、被网关端点回显契约钉住的行为。
3. **不改内部路径约定与兄弟边界**：`NormalizeMemoryPath` / `resolveMemoryPath`（`pkg/memory/recall.go`，计划 605 负责）不改；`Backend`（`pkg/memory/backend.go`）不改；`List` 的 `Core` 只改 `collectMemoryFiles` 的取值来源，**不改** UI/后端批量勾选核心文件后跳过的行为、也不改 gateway `ok:true` 顶层契约（`pkg/gateway/memories_api.go` 与任何前端都不在 In scope）。

## Why this matters

`pkg/memory/files.go` 是 TUI `/memories` 面板、Web/VS Code 管理页与 gateway HTTP 文件端点共用的**唯一**记忆文件服务（`FileService`），隐藏规则与「什么算记忆文件」都在这里声明一次、各处共用。现在它有三处不一致：

- **F13**：隐藏判定只看路径首段。管理面（TUI/Web/VS Code/gateway）能**读、写、删**记忆子树里的隐藏项——`extensions/.secret/hidden.md`、`extensions/ad_hoc/notes/.dot-note.md`、`extensions/subrepo/.git/config`——尽管列表根本不显示它们；一次误点或恶意请求可以覆盖/删掉嵌套 `.git` 或任何点命名文件。
- **F09**：`isMemoryFile` 不排除嵌套点段。模型用通用 `read_file` 读到 `<记忆根>/extensions/.secret/x.md` 时，召回归一 `NormalizeMemoryPath` 会把它当作记忆文件记进 recall 账本（`Recalled` 多出一条从未被 `memories_list` / `memories_search` 暴露过的条目），三端 recall 面板与 cited 校验因此出现「幽灵记忆」。
- **F46**：`List` 的 `Core` 只按路径名匹配，而 `Read`/`Delete` 按文件身份（`os.SameFile`）判定。`MEMORY.md` 的硬链接 `alias.md` 在列表里 `core=false`（UI 不给锁标记、允许勾选删除），点进 `Read` 却 `core=true`，`Delete` 被拒——同一个文件三个答案。

修后三处共用同一条逐段谓词、同一个身份判定，管理面与召回账本对「隐藏的不是记忆」「核心是同一个文件」只有一个答案。

## Root cause and evidence（发现编号 F09 / F13 / F46）

**F13 — 管理侧隐藏检查只看首段**

1. `pkg/memory/files.go:138` `memoryHiddenEntry(rel string) bool` 先 `if i := strings.IndexByte(rel, '/'); i >= 0 { rel = rel[:i] }` 把 `rel` 截到第一个 `/` 前，再 `strings.HasPrefix(rel, ".")`：只判**首段**是否点开头（注释 `files.go:136-137` 自己写明 "only the first segment is examined"）。
2. `collectMemoryFiles`（`files.go:214`）调用它时传的是 `d.Name()`（单个名字，天然就是「一段」），所以**列表各层**都能正确跳过隐藏项（`filepath.SkipDir` / `return nil`）。
3. `resolveMemoryFilePath`（`files.go:185`）却把**完整相对路径** `rel` 传给同一函数：`extensions/.secret/hidden.md` 的首段是 `extensions`，`memoryHiddenEntry` 返回 false；随后 `home.ValidateArchiveRelPath`（不拒中间点段）与 `home.ResolveWithinRoots`（在根内）都放行，于是 `Read`/`Write`/`Delete` 全放行（主控已复现）。
4. 复现输入：`FileService.Read/Write/Delete`（`scope` 的 `MemoryRoot` 下真实存在 `extensions/.secret/hidden.md`、`extensions/ad_hoc/notes/.dot-note.md`、`extensions/subrepo/.git/config`）→ 修复前均返回 `nil` error（文件被读出/覆盖/删除），期望 `ErrMemoryFilePath`。

**F09 — `isMemoryFile` 不排嵌套点段**

1. `isMemoryFile`（`files.go:156`）只按 `MEMORY.md` / `memory_summary.md` 精确名、或 `extensions/`、`rollout_summaries/` 前缀返回 true，**不排除嵌套点段**；注释 `files.go:150-155` 声称隐藏项由 `memoryHiddenEntry` 管，但函数体根本没调它。
2. 召回归一 `NormalizeMemoryPath`（`pkg/memory/recall.go:229-235`）在 `resolveMemoryPath` 之后只问 `isMemoryFile(path)`：通用 `read_file` 读 `<项目记忆根>/extensions/.secret/x.md` 的绝对路径 → `recall.go:252-253` `underDir(projectRoot)` 成立 → `relSlash` 得 `extensions/.secret/x.md` → `isMemoryFile` 返回 true → 被 `recordFileRead`（`recall.go:882-892`）记成一条 recalled。
3. 而列表/搜索侧的 `Backend` 根本不暴露它：`Backend.resolve`（`backend.go:265-270`）见到任何点开头组件即 `notFoundError`，`Backend.list`（`backend.go:360`）与 `Backend.search` 的 WalkDir（`backend.go:528-533`）跳过所有点开头项——所以这条 recalled 是模型在记忆库里看不到、只靠「读到根内隐藏文件」才存在的幽灵条目。
4. 复现输入：`NormalizeMemoryPath(roots, projectKey, "extensions/.secret/x.md")` → 修复前 `ok=true`（`ScopeProject`, `extensions/.secret/x.md`），期望 `ok=false`。
5. 与计划 605 的关系：605 只改 `resolveMemoryPath` 对 `..` 的归一（`recall.go`），本计划在 `isMemoryFile` 里加隐藏检查，二者不重叠；605 之后 `isMemoryFile` 收到的 `rel` 是清理后路径，本计划测试直接调 `isMemoryFile` / 用无 `..` 的向量，不依赖 605 是否合入。

**F46 — `List` 的 `Core` 与 `Read`/`Delete` 身份判定不同源**

1. `collectMemoryFiles`（`files.go:245`）构造 `FileRow` 时 `Core: coreMemoryFiles[rel]` **只查路径名**；而 `Read`（`files.go:393`）与 `Delete`（`files.go:505`）调用的 `isCoreFile`（`files.go:401-409`）用 `os.Lstat` 对每个核心名取信息再 `os.SameFile(info, core)` 比**文件身份**。
2. 因此 `os.Link(MEMORY.md, alias.md)` 之后：`List` 里 `alias.md` 的 `Core=false`，`Read("alias.md")` 的 `Core=true`，`Delete("alias.md")` 返回 `ErrMemoryFileCore`（主控已复现）。
3. 复现输入：`List(scope, ...)` 中 `alias.md` 行 `Core == false`（修复前），而 `Read(scope, "alias.md")` `Core == true`、`Delete(scope, "alias.md")` 为 `ErrMemoryFileCore`；期望 `List` 里 `alias.md` 与 `MEMORY.md` 都 `Core == true`、`notes/plain.md` `Core == false`。

**竞争解释与排除**：`Read`/`Delete` 的 `isCoreFile` 错了吗？——`pkg/memory/files_test.go:217-239` 已把「硬链接同样被拒删」钉成既有行为，且它是「核心文件是 consolidation 拥有的那个文件」的语义基准，错的是 `List` 没跟上。隐藏规则该在 `Backend` 修？——`Backend.resolve/list/search` 已经逐段跳过点项（`backend.go:266-270,360,528-533`），缺的只是共享 `FileService` 与召回归一的 `isMemoryFile`。

## Current state

目标文件角色：`pkg/memory/files.go` 是记忆库的文件侧（列表/读/写/删/新建笔记的唯一实现，注释 `files.go:3-8` 说明所有管理面共用它、防漂移）；`pkg/memory/files_test.go` 是它的既有测试与夹具。

- `pkg/memory/files.go:129-143`（逐字，只查首段）：
  ```go
  // memoryHiddenEntry reports whether a memory-root-relative name is a hidden
  // entry — a single path segment beginning with a dot.
  //
  // A memory root is a git repository by design (pkg/memory/workspace.go), so its
  // `.git` bookkeeping lives inside the root yet is not memory. The agent-side
  // walker in pkg/memory/backend.go skips every dot-prefixed entry under the root;
  // the rule is stated once here so every surface's listing and path resolution
  // cannot drift from it. When called with a full relative path, only the first
  // segment is examined: a dot-prefixed first segment makes the whole path hidden.
  func memoryHiddenEntry(rel string) bool {
  	if i := strings.IndexByte(rel, '/'); i >= 0 {
  		rel = rel[:i]
  	}
  	return strings.HasPrefix(rel, ".")
  }
  ```
- `pkg/memory/files.go:145-167`（逐字，`isMemoryFile` 不含隐藏检查）：
  ```go
  // isMemoryFile reports whether a memory-root-relative path names a memory
  // file — the only thing memory search and the recall ledger count: the
  // summary, the registry, an extension input (ad-hoc notes and their
  // instructions included) or a rollout recap.
  //
  // A memory root also carries things that are not memory: authored skill
  // proposals (skills/), context-save checkpoints (context/), the consolidation
  // pipeline's working files (raw_memories.md, *_candidates.md,
  // phase2_workspace_diff.md) and hidden entries (.git, see memoryHiddenEntry).
  // None of them is a memory file, so the search walk, the listing and the
  // recall path map all ask this one predicate and cannot drift apart.
  func isMemoryFile(rel string) bool {
  	switch {
  	case rel == "MEMORY.md" || rel == "memory_summary.md":
  		return true
  	case strings.HasPrefix(rel, extensionsDir+"/"):
  		return true
  	case strings.HasPrefix(rel, rolloutSummariesDir+"/"):
  		return true
  	default:
  		return false
  	}
  }
  ```
- `pkg/memory/files.go:180-188`（`resolveMemoryFilePath` 的守卫，逐字）：
  ```go
  func (FileService) resolveMemoryFilePath(root Root, rel string) (string, error) {
  	rel = strings.TrimSpace(rel)
  	if err := home.ValidateArchiveRelPath(rel); err != nil {
  		return "", ErrMemoryFilePath
  	}
  	if memoryHiddenEntry(rel) {
  		return "", ErrMemoryFilePath
  	}
  ```
- `pkg/memory/files.go:199-206`（`collectMemoryFiles` 头部，逐字）：
  ```go
  // collectMemoryFiles walks one memory root and returns every regular file,
  // never descending into a hidden entry (see memoryHiddenEntry) and never
  // following a symlink out of it.
  func collectMemoryFiles(root Root) ([]FileRow, error) {
  	out := []FileRow{}
  ```
  以及 `files.go:240-246`（`Core` 只按路径名，逐字）：
  ```go
  		out = append(out, FileRow{
  			Path:      rel,
  			SizeBytes: info.Size(),
  			CreatedAt: createdAt,
  			UpdatedAt: updatedAt,
  			Core:      coreMemoryFiles[rel],
  		})
  ```
- `pkg/memory/files.go:399-409`（`isCoreFile`，逐字）：
  ```go
  // isCoreMemoryFile reports whether a file is one of its scope's core files.
  // The answer is by file identity, not by how the request spelled the path.
  func (FileService) isCoreFile(root Root, info os.FileInfo) bool {
  	for name := range coreMemoryFiles {
  		core, err := os.Lstat(filepath.Join(root.MemoryRoot, name))
  		if err == nil && os.SameFile(info, core) {
  			return true
  		}
  	}
  	return false
  }
  ```
- 文件顶部 `coreMemoryFiles`（`files.go:28-31`）= `{"MEMORY.md": true, "memory_summary.md": true}`；常量 `extensionsDir = "extensions"`、`rolloutSummariesDir = "rollout_summaries"`（`pkg/memory/storage.go:16-17`）；`AdHocNotesDir = "extensions/ad_hoc/notes"`（`pkg/memory/backend.go:609`）。
- 路径守卫事实（实读 `pkg/home/pathguard.go`）：`ValidateArchiveRelPath`（`:36-52`）先 `NormalizeForSecurity`（`pathCleanKeepRelative`，`:237-245` 用 `pathLikeClean` 丢掉 `.` 段）再判空/前导 `/`/`ContainsTraversal`；`"./MEMORY.md"` 会归一成 `"MEMORY.md"` 通过（`notes/./dot.md` 同样归一成 `notes/dot.md` 通过）；`"./MEMORY.md"` 在 `resolveMemoryFilePath` 被拒的唯一原因就是原始 `rel` 首段 `"."` 命中 `memoryHiddenEntry`（现有测试 `files_test.go:231` 钉住 `Delete("./MEMORY.md") == ErrMemoryFilePath`）。
- 网关写文件端点契约（实读 `pkg/gateway/memories_api.go:376-406` `handleMemoriesFileWrite`，`pkg/gateway` 不在本计划 Scope）：把查询参数 `path` 原样交给 `memory.FileService.Write`，成功时 200 + `{"ok":true,"path":...}`（基线树回显**原始** `rel`，计划 610 改为回显清洗后的路径）；`notes/./dot.md` 经 `ValidateArchiveRelPath` 通过后由 `filepath.Join` 折成 `notes/dot.md`，而 `./MEMORY.md` 必须先被 `memoryHiddenEntry` 拒掉（否则端点会把 `./MEMORY.md` 当 `MEMORY.md` 写入口径返回 200）。计划 610 的 `TestMemoriesFileWriteEchoesCleanedPath` 钉住 `notes/./dot.md` → 200 + 回显 `notes/dot.md`，因此谓词不得把中间的字面 `.` 段判成隐藏。
- `pkg/memory/files_test.go` 既有夹具（实读，不改）：
  - `:16` `func memoryFilesScope(t *testing.T) FileScope` —— `Root{MemoryRoot: t.TempDir(), StateRoot: t.TempDir()}` + `FileScope{Root: root, Name: "global"}`，并 `os.MkdirAll(root.MemoryRoot, 0o755)`。
  - `:23` `func memoryFilesWrite(t *testing.T, scope FileScope, rel, content string)` —— 建父目录并写文件（无 mtime 参数）。
  - `:99` `func writeMemoryFileAt(t *testing.T, scope FileScope, rel, content string, at time.Time)` —— 同上 + 可选 `os.Chtimes`；`at` 传 `time.Time{}` 即不改 mtime。
  - `:109` `TestMemoryFileServiceReadGuards`、`:137` `TestMemoryFileServiceWriteRejectsTraversalHiddenSymlink`、`:217` `TestMemoryFileServiceDeleteRefusesCoreFile`（`:226-229` 已无条件用 `os.Link` 做硬链接删除断言，沿用该跨平台先例，本计划不加 skip）、`:245` `TestMemoryFileServiceListSkipsHiddenEntries`（现只测首段 `.git/config`）、`:270` `TestMemoryFileServiceNewNoteRelPathVectors`（文件最后一个函数）。
  - 现有 import：`os`、`path/filepath`、`strconv`、`strings`、`testing`、`time`、`pkg/home`、`github.com/stretchr/testify/require` —— 新测试只用这些 + 包内符号（`ResolveRootsForAgent`、`ProjectKey`、`NormalizeMemoryPath`、`memoryHiddenEntry`、`isMemoryFile`），**不需要改 import**。
- 项目约定：`gofmt` 必须干净；Conventional Commits；文案不用中点 `·`、不暴露内部字段；测试文件名下划线门禁（本计划不改文件名）；路径按 slash（`filepath.FromSlash`）构造，Windows/macOS/Linux 语义一致（`os.SameFile` 在三平台均按文件身份；`os.Link` 在 Windows 需权限，但既有测试已无条件使用）。

## Commands you will need

在 worktree 根目录执行；先 `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"`（若派发方已给等价环境按派发方为准），所有 `go test` 带 `CGO_ENABLED=1`、`-tags fts5`、`-count=1`、`FOREBRAIN_HOME="$(mktemp -d)"`。

| Purpose | Command | Expected on success |
|---|---|---|
| gofmt | `gofmt -l pkg/memory` | 无输出 |
| vet | `CGO_ENABLED=1 go vet -tags fts5 ./pkg/memory` | exit 0，无输出 |
| 焦点测试（3 个新测试） | 下方代码块第 1 条 | exit 0，`--- PASS:` 恰 3 行，`no tests to run` 0 行 |
| 红态验证（Step 1 后） | 下方代码块第 2 条 | exit 非 0，`--- FAIL:` 恰 3 行（见 Step 1），`no tests to run` 0 行 |
| 回归（受影响包） | 下方代码块第 3 条 | exit 0，包结果 `ok` |
| 网关 memories 回归 | 下方代码块第 5 条 | exit 0，`--- PASS:` 恰 18 行，包结果 `ok` |
| 架构门禁 | 下方代码块第 4 条 | exit 0（见下方 dist 说明） |

```bash
# 1) 焦点测试：本计划新增的 3 个测试
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory -run '^TestMemoryFileServiceRefusesNestedHiddenPaths$|^TestMemoryHiddenEntryCoversEverySegment$|^TestMemoryFileServiceListCoreMatchesFileIdentity$' -count=1 -v > /tmp/mem_files_focus.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/mem_files_focus.log; grep -c '^--- FAIL:' /tmp/mem_files_focus.log; grep -c 'no tests to run' /tmp/mem_files_focus.log

# 2) 红态（Step 1 测试已就位、生产未修）：3 个新测试应 FAIL
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory -run '^TestMemoryFileServiceRefusesNestedHiddenPaths$|^TestMemoryHiddenEntryCoversEverySegment$|^TestMemoryFileServiceListCoreMatchesFileIdentity$' -count=1 -v > /tmp/mem_files_red.log 2>&1; echo "exit=$?"; grep -c '^--- FAIL:' /tmp/mem_files_red.log; grep -c 'no tests to run' /tmp/mem_files_red.log

# 3) 回归全包
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory -count=1

# 4) 架构门禁
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1

# 5) 网关 memories 回归（FileService 的 HTTP 调用方；不需要 dist 产物即可编译）
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -run 'Memories' -count=1 -v > /tmp/mem_files_gateway.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/mem_files_gateway.log; grep -c '^--- FAIL:' /tmp/mem_files_gateway.log
```

`pkg/architecture` 说明：`TestWebBuildLoadsNoExternalAsset` 扫描 `pkg/gateway/dist` 下的构建产物。fresh worktree 若 `pkg/gateway/dist` 只有被跟踪的 `.gitkeep`（没有前端构建产物），该条会以 `no documents were read under .../pkg/gateway/dist` 失败——这是**产物缺失的树**的既有环境现象，与本计划改动无关；处理方式按派发方要求：从主检出把产物复制到 worktree 的 `pkg/gateway/dist` 后再跑（`cp -R "${MAIN_CHECKOUT}/pkg/gateway/dist/." pkg/gateway/dist/`），或若派发方不允许，则如实记录「architecture 仅 `TestWebBuildLoadsNoExternalAsset` 因 dist 未构建失败，其余全绿」，不要改测试、不要改 `pkg/gateway`。

## Scope

**In scope**（只许修改这些文件）：
- `pkg/memory/files.go`
- `pkg/memory/files_test.go`

**Out of scope**（不要碰）：
- `plans/README.md` 与本计划文件（由 reviewer 维护）。
- `pkg/memory/recall.go` / `pkg/memory/recall_test.go`（兄弟计划 605 负责召回归一与全局 manifest 键；本计划不改 `NormalizeMemoryPath` 与 `resolveMemoryPath`，只让 `isMemoryFile` 自身拒绝隐藏段）。
- `pkg/memory/backend.go`（`Backend.resolve/list/search` 已逐段跳过点项，不改）。
- `pkg/memory/instruction.go`、`pkg/gateway/memories_api.go`、`pkg/gateway/memories_api_test.go`、`pkg/tui/memory_panel.go`、`pkg/tui/memory_panel_test.go`、`frontend/**`、`editors/**`（UI/后端「批量勾选核心文件后跳过」的行为与顶层 `ok:true` 契约是原型/测试钉住的，本计划不动）。
- `pkg/memory/workspace.go` 等其它文件；不改任何函数签名、不改导出 API。

## Git workflow

在派发方提供的 worktree（形如 `.worktrees/<name>`）内工作，不要自己创建 worktree。按逻辑单元提交（Conventional Commits，例如 `fix(memory): judge hidden memory path segments and core file identity consistently`），提交用 `git commit -s`（DCO）并带 footer `Executed-by: <你的 UI footer 模型显示名>@<effort>`（必须能通过 `scripts/check-commit-message.sh` 与 `Executed-by` 格式规则）。**永不 push、永不 merge 到用户分支**。若派发简报要求留工作区不提交则按简报执行。

## Steps

### Step 0: 核实基线与漂移检查（不改代码）

在 worktree 根执行：

```bash
git status --porcelain -- pkg/memory/files.go pkg/memory/files_test.go
grep -n 'func memoryHiddenEntry\|func isMemoryFile\|func (FileService) isCoreFile\|func collectMemoryFiles' pkg/memory/files.go
grep -n 'memoryHiddenEntry(rel)\|memoryHiddenEntry(d.Name())' pkg/memory/files.go
grep -n 'Core:      coreMemoryFiles\[rel\]' pkg/memory/files.go
grep -c 'coreFileInfos\|isCoreFileInfo' pkg/memory/files.go
grep -c '^func TestMemoryFileServiceListCoreMatchesFileIdentity\|^func TestMemoryFileServiceRefusesNestedHiddenPaths\|^func TestMemoryHiddenEntryCoversEverySegment' pkg/memory/files_test.go
grep -rnE 'TestMemoryFileServiceListCoreMatchesFileIdentity|TestMemoryFileServiceRefusesNestedHiddenPaths|TestMemoryHiddenEntryCoversEverySegment' pkg/ | wc -l
```

在基线 `7d193fea` 实跑过的期望输出：
- `git status --porcelain -- pkg/memory/files.go pkg/memory/files_test.go` → 无输出（干净）。
- 第 2 条 → 恰 4 行：`138:func memoryHiddenEntry(rel string) bool`、`156:func isMemoryFile(rel string) bool`、`202:func collectMemoryFiles(root Root) ([]FileRow, error)`、`401:func (FileService) isCoreFile(root Root, info os.FileInfo) bool`（行号可能漂移，签名内容必须一致）。
- 第 3 条 → 恰 2 行：`185:	if memoryHiddenEntry(rel) {`、`214:		if memoryHiddenEntry(d.Name()) {`。
- 第 4 条 → 恰 1 行：`245:			Core:      coreMemoryFiles[rel],`。
- 第 5 条 → `0`（辅助函数尚不存在）。
- 第 6/7 条 → `0`（3 个新测试名全仓无重名）。
- 再核对 `pkg/memory/files.go` 与 `pkg/memory/files_test.go` 的摘录与 `Current state` 一致（内容不符 → STOP 1）。

### Step 1: 新增回归测试（此步不改生产代码，必须先红）

两个 EDIT 块，只改 `pkg/memory/files_test.go`（不加 import）：

**块 1** —— 接在 `TestMemoryFileServiceListSkipsHiddenEntries` 之后追加两个测试：嵌套隐藏路径的管理面拒绝（F13）+ 隐藏谓词与 `isMemoryFile`/`NormalizeMemoryPath` 的一致（F09），外加「首段之外的单个 `.` 段放行」的服务级与谓词级断言（CR607-08：`notes/./dot.md` 写成功并落在 `notes/dot.md`、`./MEMORY.md` 仍 `ErrMemoryFilePath`）：

<!-- EDIT pkg/memory/files_test.go -->
Find:
```go
	// Ordinary memory files are unaffected.
	_, err = svc.Read(scope, "notes/x.md")
	require.NoError(t, err)
}
```
Replace:
```go
	// Ordinary memory files are unaffected.
	_, err = svc.Read(scope, "notes/x.md")
	require.NoError(t, err)
}

// TestMemoryFileServiceRefusesNestedHiddenPaths pins the hidden rule at every
// depth: a dot-prefixed segment under a memory subtree is as hidden as the
// root's own .git, so the listing skips it and Read, Write and Delete refuse
// it without touching the file.
func TestMemoryFileServiceRefusesNestedHiddenPaths(t *testing.T) {
	scope := memoryFilesScope(t)
	writeMemoryFileAt(t, scope, "MEMORY.md", "# core", time.Time{})
	writeMemoryFileAt(t, scope, "extensions/ad_hoc/notes/normal.md", "normal note", time.Time{})
	hidden := []string{
		"extensions/.secret/hidden.md",
		"extensions/ad_hoc/notes/.dot-note.md",
		"extensions/subrepo/.git/config",
	}
	for _, rel := range hidden {
		writeMemoryFileAt(t, scope, rel, "hidden body", time.Time{})
	}

	svc := FileService{}
	page, err := svc.List(scope, FileListQuery{Page: 1, PageSize: MemoryListMaxPage})
	require.NoError(t, err)
	require.Equal(t, 2, page.Total)
	for _, row := range page.Files {
		for _, rel := range hidden {
			require.NotEqual(t, rel, row.Path)
		}
	}
	for _, rel := range hidden {
		_, err = svc.Read(scope, rel)
		require.ErrorIs(t, err, ErrMemoryFilePath, rel)
		require.ErrorIs(t, svc.Write(scope, rel, []byte("overwritten")), ErrMemoryFilePath, rel)
		require.ErrorIs(t, svc.Delete(scope, rel), ErrMemoryFilePath, rel)
		raw, readErr := os.ReadFile(filepath.Join(scope.Root.MemoryRoot, filepath.FromSlash(rel)))
		require.NoError(t, readErr, rel)
		require.Equal(t, "hidden body", string(raw), rel)
	}
	// Ordinary memory files under the same subtrees keep working.
	content, err := svc.Read(scope, "extensions/ad_hoc/notes/normal.md")
	require.NoError(t, err)
	require.Equal(t, "normal note", content.Content)
	require.NoError(t, svc.Write(scope, "extensions/ad_hoc/notes/normal.md", []byte("updated note")))
	require.NoError(t, svc.Delete(scope, "extensions/ad_hoc/notes/normal.md"))
	require.NoFileExists(t, filepath.Join(scope.Root.MemoryRoot, "extensions", "ad_hoc", "notes", "normal.md"))

	// A single "." below the first segment is the current-directory no-op that
	// path cleaning folds away, not a hidden name: the write lands on the
	// cleaned file the gateway echoes back (notes/./dot.md → notes/dot.md),
	// while a leading "./" spelling is still refused as a path.
	require.NoError(t, svc.Write(scope, "notes/./dot.md", []byte("dotted")))
	readBack, err := svc.Read(scope, "notes/./dot.md")
	require.NoError(t, err)
	require.Equal(t, "notes/dot.md", readBack.Path)
	require.Equal(t, "dotted", readBack.Content)
	raw, readErr := os.ReadFile(filepath.Join(scope.Root.MemoryRoot, "notes", "dot.md"))
	require.NoError(t, readErr)
	require.Equal(t, "dotted", string(raw))
	_, err = svc.Read(scope, "./MEMORY.md")
	require.ErrorIs(t, err, ErrMemoryFilePath)
	require.ErrorIs(t, svc.Write(scope, "./MEMORY.md", []byte("x")), ErrMemoryFilePath)
}

// TestMemoryHiddenEntryCoversEverySegment pins the one hidden predicate and
// the memory-file predicate built on it: a dot-prefixed segment anywhere in a
// memory path is hidden, so the recall path map refuses it and a generic
// read_file of it never enters the ledger. The Windows backslash spelling of
// the same path is judged the same way, while a lone "." below the first
// segment is the current-directory no-op path cleaning folds away.
func TestMemoryHiddenEntryCoversEverySegment(t *testing.T) {
	for _, rel := range []string{
		".git",
		".git/config",
		"extensions/.secret/hidden.md",
		"extensions/ad_hoc/notes/.dot-note.md",
		"extensions/subrepo/.git/config",
		"./MEMORY.md",
		"extensions\\.secret\\hidden.md",
		"extensions\\.git\\config",
	} {
		require.True(t, memoryHiddenEntry(rel), rel)
		require.False(t, isMemoryFile(rel), rel)
	}
	for _, rel := range []string{
		"MEMORY.md",
		"memory_summary.md",
		"extensions/ad_hoc/notes/normal.md",
		"rollout_summaries/2026-12-27-session.md",
	} {
		require.False(t, memoryHiddenEntry(rel), rel)
		require.True(t, isMemoryFile(rel), rel)
	}
	// A lone "." below the first segment is the current-directory no-op that
	// path cleaning folds away, so it is not a hidden name: the gateway echoes
	// the cleaned path its write landed on (notes/./dot.md → notes/dot.md).
	// Only the memory-file whitelist decides whether such a path is memory —
	// extensions/./ad_hoc/notes/normal.md is, notes/./dot.md is not.
	for _, rel := range []string{
		"notes/./dot.md",
		"extensions/./ad_hoc/notes/normal.md",
	} {
		require.False(t, memoryHiddenEntry(rel), rel)
	}
	require.True(t, isMemoryFile("extensions/./ad_hoc/notes/normal.md"))
	require.False(t, isMemoryFile("notes/./dot.md"))

	roots, err := ResolveRootsForAgent(t.TempDir())
	require.NoError(t, err)
	projectKey := ProjectKey(t.TempDir())
	scope, path, ok := NormalizeMemoryPath(roots, projectKey, "extensions/.secret/x.md")
	require.False(t, ok)
	require.Empty(t, scope)
	require.Empty(t, path)
}
```

**块 2** —— 在文件末尾（`TestMemoryFileServiceNewNoteRelPathVectors` 之后）追加核心文件身份一致性测试（F46）：

<!-- EDIT pkg/memory/files_test.go -->
Find:
```go
	// Every returned path passes the service's own path validation.
	for _, returned := range []string{rel, rel2, relLong, relLong2} {
		_, err = home.ResolveWithinRoots(
			filepath.Join(scope.Root.MemoryRoot, filepath.FromSlash(returned)),
			[]string{scope.Root.MemoryRoot})
		require.NoError(t, err, returned)
	}
}
```
Replace:
```go
	// Every returned path passes the service's own path validation.
	for _, returned := range []string{rel, rel2, relLong, relLong2} {
		_, err = home.ResolveWithinRoots(
			filepath.Join(scope.Root.MemoryRoot, filepath.FromSlash(returned)),
			[]string{scope.Root.MemoryRoot})
		require.NoError(t, err, returned)
	}
}

// TestMemoryFileServiceListCoreMatchesFileIdentity pins one core rule across
// every surface: a file is core by file identity, so a hard link to MEMORY.md
// is flagged core in the listing exactly as it is in a read and refused a
// delete the way the file it links to is.
func TestMemoryFileServiceListCoreMatchesFileIdentity(t *testing.T) {
	scope := memoryFilesScope(t)
	writeMemoryFileAt(t, scope, "MEMORY.md", "# core", time.Time{})
	writeMemoryFileAt(t, scope, "notes/plain.md", "plain", time.Time{})
	require.NoError(t, os.Link(
		filepath.Join(scope.Root.MemoryRoot, "MEMORY.md"),
		filepath.Join(scope.Root.MemoryRoot, "alias.md")))

	svc := FileService{}
	page, err := svc.List(scope, FileListQuery{Page: 1, PageSize: MemoryListMaxPage})
	require.NoError(t, err)
	cores := map[string]bool{}
	for _, row := range page.Files {
		cores[row.Path] = row.Core
	}
	require.Equal(t, map[string]bool{"MEMORY.md": true, "alias.md": true, "notes/plain.md": false}, cores)

	content, err := svc.Read(scope, "alias.md")
	require.NoError(t, err)
	require.True(t, content.Core)
	require.ErrorIs(t, svc.Delete(scope, "alias.md"), ErrMemoryFileCore)
}
```

**本步结束后累计补丁块数 = 2**（`K_red = 2`；作者已用 `replay.py --upto-block 2` 实跑证红，见文末评审记录）。

**Verify（预期红，非编译红）**：跑 `Commands you will need` 代码块第 2 条（命令逐字如下）：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory -run '^TestMemoryFileServiceRefusesNestedHiddenPaths$|^TestMemoryHiddenEntryCoversEverySegment$|^TestMemoryFileServiceListCoreMatchesFileIdentity$' -count=1 -v > /tmp/mem_files_red.log 2>&1; echo "exit=$?"; grep -c '^--- FAIL:' /tmp/mem_files_red.log; grep -c 'no tests to run' /tmp/mem_files_red.log
```

预期：`exit=1`；`grep -c '^--- FAIL:'` → `3`；`no tests to run` → `0`；日志里三行失败为（作者实跑原文见评审记录）：
- `files_test.go:298` → `--- FAIL: TestMemoryFileServiceRefusesNestedHiddenPaths`，失败关键字 `Expected error with "path must stay inside the memory root" in chain but got nil`（`svc.Read` 隐藏路径竟返回 nil error）；
- `files_test.go:347` → `--- FAIL: TestMemoryHiddenEntryCoversEverySegment`，失败关键字 `Should be true`（`memoryHiddenEntry("extensions/.secret/hidden.md")` 为 false）；
- `files_test.go:454` → `--- FAIL: TestMemoryFileServiceListCoreMatchesFileIdentity`，失败关键字 `Not equal`（`cores` 里 `alias.md:false`）。

若出现 `build failed` / `[no tests to run]` 或失败数量不是 3 → STOP 5。

### Step 2: 一个逐段隐藏谓词（F13 + F09）

两个 EDIT 块，只改 `pkg/memory/files.go`。

**块 3** —— `memoryHiddenEntry` 改为逐段判定（`resolveMemoryFilePath` 与 `isMemoryFile` 共用；`collectMemoryFiles` 传单个 `d.Name()` 时行为不变）：首段以 `.` 开头、或任一段是长度 > 1 的点开头名（`.git`、`.secret`、`..`）即隐藏；**唯一放行的是下标 > 0 的字面单点段 `"."`**（当前目录 no-op，路径清洗折成 `notes/dot.md`——`## Owner decisions` 第 1 条的 CR607-08 契约，计划 610 的网关回显测试与 587 的 `./MEMORY.md` 拒绝同时成立）：

<!-- EDIT pkg/memory/files.go -->
Find:
```go
// memoryHiddenEntry reports whether a memory-root-relative name is a hidden
// entry — a single path segment beginning with a dot.
//
// A memory root is a git repository by design (pkg/memory/workspace.go), so its
// `.git` bookkeeping lives inside the root yet is not memory. The agent-side
// walker in pkg/memory/backend.go skips every dot-prefixed entry under the root;
// the rule is stated once here so every surface's listing and path resolution
// cannot drift from it. When called with a full relative path, only the first
// segment is examined: a dot-prefixed first segment makes the whole path hidden.
func memoryHiddenEntry(rel string) bool {
	if i := strings.IndexByte(rel, '/'); i >= 0 {
		rel = rel[:i]
	}
	return strings.HasPrefix(rel, ".")
}
```
Replace:
```go
// memoryHiddenEntry reports whether a memory-root-relative path names a hidden
// entry — a path segment beginning with a dot, at any depth.
//
// A memory root is a git repository by design (pkg/memory/workspace.go), so its
// `.git` bookkeeping lives inside the root yet is not memory, and a memory
// subtree can hold a dot-named file or directory of its own. The agent-side
// walker in pkg/memory/backend.go skips every dot-prefixed entry under the
// root; the rule is stated once here so every surface's listing and path
// resolution cannot drift from it. Every segment is examined: one hidden
// segment makes the whole path hidden, and a leading "." segment (the
// "./MEMORY.md" spelling the file service has always refused) is hidden too. A
// lone "." below the first segment is the current-directory no-op that path
// cleaning folds away — the gateway echoes the cleaned path — so only a real
// dot-prefixed name (".git", ".secret", "..") is hidden. A backslash is
// treated as a separator the way pkg/home's path guard treats it on every
// platform, so the Windows spelling of a hidden path
// (extensions\.git\config) is judged like the slash one.
func memoryHiddenEntry(rel string) bool {
	for index, segment := range strings.Split(strings.ReplaceAll(rel, "\\", "/"), "/") {
		if !strings.HasPrefix(segment, ".") {
			continue
		}
		if segment == "." && index > 0 {
			continue
		}
		return true
	}
	return false
}
```

**块 4** —— `isMemoryFile` 开头接入同一谓词（F09：召回归一 `NormalizeMemoryPath` 直接问它，嵌套点段因此被拒）：

<!-- EDIT pkg/memory/files.go -->
Find:
```go
func isMemoryFile(rel string) bool {
	switch {
	case rel == "MEMORY.md" || rel == "memory_summary.md":
		return true
```
Replace:
```go
func isMemoryFile(rel string) bool {
	if rel == "" || memoryHiddenEntry(rel) {
		return false
	}
	switch {
	case rel == "MEMORY.md" || rel == "memory_summary.md":
		return true
```

**本步结束后累计补丁块数 = 4**。

**Verify**：
1. `gofmt -l pkg/memory` → 无输出。
2. `CGO_ENABLED=1 go vet -tags fts5 ./pkg/memory` → exit 0。
3. 跑 `Commands you will need` 代码块第 1 条（带 `-v` 的 3 测试焦点 `-run`）：`exit` 非 0（应为 `1`），`grep -c '^--- PASS:'` → `2`，`grep -c '^--- FAIL:'` → `1`，`grep -c 'no tests to run'` → `0`；唯一 `--- FAIL:` 行必须是 `--- FAIL: TestMemoryFileServiceListCoreMatchesFileIdentity`（F46 测试仍是红，Step 3 的目标）；两行 `--- PASS:` 必须是 `TestMemoryFileServiceRefusesNestedHiddenPaths` 与 `TestMemoryHiddenEntryCoversEverySegment`。若 FAIL 不是恰这一条、或 PASS 计数不是 2 → STOP 5。
4. **不要在此步跑非 `-v` 的整包命令**（`Commands you will need` 第 3 条不打印 `--- PASS:` 行，无法核对计数）：整包回归 `./pkg/memory -count=1`、网关 `./pkg/gateway -run 'Memories'` 与架构门禁统一在 Step 3 全绿后执行（见 Step 3 Verify 第 4–6 条与 Done criteria）。

### Step 3: `List` 的 `Core` 改用文件身份（F46）

三个 EDIT 块，只改 `pkg/memory/files.go`，按序整体回放后编译通过（块 6 引入的 `coreInfos` 在块 7 被使用）。

**块 5** —— 把「核心文件身份」提取成两个包内小 helper，`isCoreFile` 改调它（行为完全等价：同样 `os.Lstat` 每个核心名、`err == nil` 才比较、`os.SameFile` 判等）：

<!-- EDIT pkg/memory/files.go -->
Find:
```go
// isCoreMemoryFile reports whether a file is one of its scope's core files.
// The answer is by file identity, not by how the request spelled the path.
func (FileService) isCoreFile(root Root, info os.FileInfo) bool {
	for name := range coreMemoryFiles {
		core, err := os.Lstat(filepath.Join(root.MemoryRoot, name))
		if err == nil && os.SameFile(info, core) {
			return true
		}
	}
	return false
}
```
Replace:
```go
// isCoreMemoryFile reports whether a file is one of its scope's core files.
// The answer is by file identity, not by how the request spelled the path.
func (FileService) isCoreFile(root Root, info os.FileInfo) bool {
	return isCoreFileInfo(coreFileInfos(root), info)
}

// coreFileInfos stats one scope's core files: the identities every "is this
// core" question compares against, resolved once per listing walk or call.
func coreFileInfos(root Root) []os.FileInfo {
	infos := make([]os.FileInfo, 0, len(coreMemoryFiles))
	for name := range coreMemoryFiles {
		core, err := os.Lstat(filepath.Join(root.MemoryRoot, name))
		if err == nil {
			infos = append(infos, core)
		}
	}
	return infos
}

// isCoreFileInfo reports whether info is one of the core files' identities.
func isCoreFileInfo(coreInfos []os.FileInfo, info os.FileInfo) bool {
	for _, core := range coreInfos {
		if os.SameFile(info, core) {
			return true
		}
	}
	return false
}
```

**块 6** —— `collectMemoryFiles` 在 WalkDir 之前解析一次核心文件身份（通常 0–2 个 Lstat，零每行开销）：

<!-- EDIT pkg/memory/files.go -->
Find:
```go
// collectMemoryFiles walks one memory root and returns every regular file,
// never descending into a hidden entry (see memoryHiddenEntry) and never
// following a symlink out of it.
func collectMemoryFiles(root Root) ([]FileRow, error) {
	out := []FileRow{}
```
Replace:
```go
// collectMemoryFiles walks one memory root and returns every regular file,
// never descending into a hidden entry (see memoryHiddenEntry) and never
// following a symlink out of it. A row's Core flag answers by file identity —
// the core files' identities are stat'd once before the walk — so the listing
// agrees with Read and Delete about a hard link to a core file.
func collectMemoryFiles(root Root) ([]FileRow, error) {
	coreInfos := coreFileInfos(root)
	out := []FileRow{}
```

**块 7** —— 构造 `FileRow` 时 `Core` 取「路径名命中或身份命中」（与 `isCoreFile` 同一判定）：

<!-- EDIT pkg/memory/files.go -->
Find:
```go
		out = append(out, FileRow{
			Path:      rel,
			SizeBytes: info.Size(),
			CreatedAt: createdAt,
			UpdatedAt: updatedAt,
			Core:      coreMemoryFiles[rel],
		})
```
Replace:
```go
		core := coreMemoryFiles[rel] || isCoreFileInfo(coreInfos, info)
		out = append(out, FileRow{
			Path:      rel,
			SizeBytes: info.Size(),
			CreatedAt: createdAt,
			UpdatedAt: updatedAt,
			Core:      core,
		})
```

**本步结束后累计补丁块数 = 7**（`K_total = 7`：2 个测试块 + 2 个 F13/F09 生产块 + 3 个 F46 生产块）。

**Verify**：
1. `gofmt -l pkg/memory` → 无输出。
2. `CGO_ENABLED=1 go vet -tags fts5 ./pkg/memory` → exit 0。
3. 跑 `Commands you will need` 代码块第 1 条：`exit=0`，`grep -c '^--- PASS:'` → `3`，`FAIL` → `0`，`no tests to run` → `0`。
4. 跑第 3 条：`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory -count=1` → 包结果 `ok`（既有隐藏/核心/删除测试全绿）。
5. 跑第 5 条（网关 memories 回归，`./pkg/gateway -run 'Memories' -count=1`）→ 包结果 `ok`（18 个既有 `Memories` 用例全绿）。
6. 跑第 4 条（`./pkg/architecture -count=1`）→ 包结果 `ok`（含上表 dist 说明）。

若任一失败：按 STOP 5 处理（同一修复只允许一次再改）。

## Test plan

新增/修改的测试（全部在 `pkg/memory/files_test.go`，参照既有 `memoryFilesScope` / `writeMemoryFileAt` / `TestMemoryFileServiceListSkipsHiddenEntries` / `TestMemoryFileServiceDeleteRefusesCoreFile` 的模式；`os.Link` 沿用既有用法不加 skip）：

| 测试 | 覆盖 |
|---|---|
| `TestMemoryFileServiceRefusesNestedHiddenPaths`（新） | 缺陷回归 F13 + 边界：`extensions/.secret/hidden.md`、`extensions/ad_hoc/notes/.dot-note.md`、`extensions/subrepo/.git/config` 造真实文件后，`List` 不含它们（总数为 2：`MEMORY.md` 与 `extensions/ad_hoc/notes/normal.md`），`Read`/`Write`/`Delete` 均返回 `ErrMemoryFilePath` 且文件内容/存在性不变；正常文件 `extensions/ad_hoc/notes/normal.md` 的 Read（内容正确）/Write/Delete 照旧成功（Write 覆盖后 Delete 移除）。**跨计划 CR607-08 契约的服务级断言**：`Write(scope, "notes/./dot.md", "dotted")` 成功、`Read(scope, "notes/./dot.md")` 回 `Path == "notes/dot.md"` 与内容 `dotted`、磁盘上文件确实落在 `notes/dot.md`（网关写文件端点回显清洗后路径的根）；同一测试末尾 `Read("./MEMORY.md")`/`Write("./MEMORY.md")` 仍为 `ErrMemoryFilePath`（587 拒绝行为与网关 `deleted:0` 的根）。 |
| `TestMemoryHiddenEntryCoversEverySegment`（新） | 缺陷回归 F13/F09 + 边界：`memoryHiddenEntry` 对 `.git`、`.git/config`、三段嵌套点项、`./MEMORY.md` 与反斜杠拼写 `extensions\\.secret\\hidden.md`、`extensions\\.git\\config` 为 true（后两条只在谓词表驱动里测，不写进真实文件系统 `hidden` slice——POSIX 上反斜杠是合法文件名字符），对 `MEMORY.md`/`memory_summary.md`/正常笔记/rollout recap 为 false；`isMemoryFile` 与之一致（隐藏路径 false、白名单路径 true）；非隐藏表另加两条「中间单个 `.` 段」向量 `notes/./dot.md`、`extensions/./ad_hoc/notes/normal.md` 断言 `memoryHiddenEntry == false`，并断言 `isMemoryFile("extensions/./ad_hoc/notes/normal.md") == true`、`isMemoryFile("notes/./dot.md") == false`（记忆文件白名单只看前缀，`notes/` 本就不在名单里）；`NormalizeMemoryPath(roots, projectKey, "extensions/.secret/x.md")` → `ok=false` 且 `scope`/`path` 为空。 |
| `TestMemoryFileServiceListCoreMatchesFileIdentity`（新） | 缺陷回归 F46：`os.Link(MEMORY.md, alias.md)` 后 `List` 的 `Core` 映射为 `{MEMORY.md: true, alias.md: true, notes/plain.md: false}`；`Read("alias.md").Core == true`；`Delete("alias.md") == ErrMemoryFileCore`。 |
| `TestMemoryFileServiceListSkipsHiddenEntries`、`TestMemoryFileServiceDeleteRefusesCoreFile`、`TestMemoryFileServiceReadGuards`、`TestMemoryFileServiceWriteRejectsTraversalHiddenSymlink`（既有，不改） | 回归：首段 `.git/config` 拒绝、`./MEMORY.md` 仍 `ErrMemoryFilePath`、硬链接拒绝删除、符号链接/遍历/过大文件守卫不变。 |

回归包：`./pkg/memory`（全量）、`./pkg/gateway -run 'Memories'`（FileService 的 HTTP 调用方，18 个既有用例）、`./pkg/architecture`（门禁）；预期全绿。`pkg/gateway` 不在 In scope 但只读消费 `FileService`，其 `TestMemoriesFilesSkipHiddenEntries`、`TestMemoriesFilesDeleteRefusesCoreAndEscapes` 等保持绿是本计划回归门的一项。

## Done criteria

每条都在 worktree 根、路径限定、实跑核过：

- [ ] `gofmt -l pkg/memory` 无输出；`CGO_ENABLED=1 go vet -tags fts5 ./pkg/memory` exit 0。
- [ ] `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory -run '^TestMemoryFileServiceRefusesNestedHiddenPaths$|^TestMemoryHiddenEntryCoversEverySegment$|^TestMemoryFileServiceListCoreMatchesFileIdentity$' -count=1 -v > /tmp/mem_files_focus.log 2>&1; echo $?` → `0`，且 `grep -c '^--- PASS:' /tmp/mem_files_focus.log` → `3`、`grep -c 'no tests to run' /tmp/mem_files_focus.log` → `0`。
- [ ] `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory -count=1` → `ok 	github.com/forebrain-harness/forebrain-harness/pkg/memory`。
- [ ] `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -run 'Memories' -count=1 -v > /tmp/mem_files_gateway.log 2>&1; echo $?` → `0`，且 `grep -c '^--- PASS:' /tmp/mem_files_gateway.log` → `18`、`grep -c '^--- FAIL:' /tmp/mem_files_gateway.log` → `0`。
- [ ] `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1` → `ok`（若 worktree 的 `pkg/gateway/dist` 仅 `.gitkeep`，按 `Commands you will need` 的 dist 说明处理后复跑，并在报告写明）。
- [ ] `grep -c 'func coreFileInfos' pkg/memory/files.go` → `1`；`grep -c 'func isCoreFileInfo' pkg/memory/files.go` → `1`；`grep -c 'isCoreFileInfo(coreInfos, info)' pkg/memory/files.go` → `1`；`grep -c 'Core:      coreMemoryFiles\[rel\]' pkg/memory/files.go` → `0`；`grep -c 'strings.IndexByte(rel' pkg/memory/files.go` → `0`；`grep -c 'if rel == "" || memoryHiddenEntry(rel)' pkg/memory/files.go` → `1`；`grep -Fc 'strings.ReplaceAll(rel, "\\", "/")' pkg/memory/files.go` → `1`；`grep -Fc '"extensions\\.secret\\hidden.md"' pkg/memory/files_test.go` → `1`；`grep -c 'func memoryHiddenEntry' pkg/memory/files.go` → `1`（谓词只有一个实现）；`grep -c 'memoryHiddenEntry(' pkg/memory/files.go` → `4`（1 处定义 + 3 处调用：`isMemoryFile`、`resolveMemoryFilePath`、`collectMemoryFiles`）；`grep -c 'segment == "." && index > 0' pkg/memory/files.go` → `1`（只放行首段之外的字面 `.` 段，CR607-08 契约）；`grep -Fc 'require.NoError(t, svc.Write(scope, "notes/./dot.md", []byte("dotted")))' pkg/memory/files_test.go` → `1`；`grep -Fc 'require.True(t, isMemoryFile("extensions/./ad_hoc/notes/normal.md"))' pkg/memory/files_test.go` → `1`；`grep -Fc 'require.False(t, isMemoryFile("notes/./dot.md"))' pkg/memory/files_test.go` → `1`。
- [ ] `git status --porcelain -- pkg/memory/files.go pkg/memory/files_test.go` 只列出这两个路径（改动/已提交后为空）；`git diff --name-only 7d193fea -- pkg/memory/backend.go pkg/memory/instruction.go pkg/memory/turn_reads.go pkg/memory/turn_reads_test.go pkg/gateway editors` → **空**（未碰这些 Out of scope 路径）。注意：含 Excerpt 修复的树里 `pkg/memory/recall.go`、`pkg/memory/recall_test.go`、`pkg/tui/recall_panel.go`、`pkg/tui/recall_panel_test.go`、`frontend/src/lib/memoryRecall.ts`、`frontend/src/components/chat/MemoryRecallPopover.test.ts` 以及 `plans/README.md` 的未提交/前置改动会让全仓 `git status` 非空——**预期、不判红、不要动**；从 `7d193fea` 切出的干净 worktree 里这些文件则无差异，同样不判红。
- [ ] 逻辑提交（Conventional Commits，`-s` + `Executed-by:` footer），未 push。

## STOP conditions

1. Step 0 的任一 grep 计数/内容与期望不符（尤其 `pkg/memory/files.go` 摘录与 `Current state` 对不上，或 `memoryHiddenEntry` 已不是首段截断实现）。
2. `pkg/memory/files.go` 里已经存在 `coreFileInfos`/`isCoreFileInfo` 或 `isMemoryFile` 已含隐藏检查（说明本计划已被别人做过），或 `memoryHiddenEntry` / `isMemoryFile` / `collectMemoryFiles` / `isCoreFile` / `coreMemoryFiles` / `ErrMemoryFilePath` / `ErrMemoryFileCore` / `ResolveRootsForAgent` / `ProjectKey` / `NormalizeMemoryPath` 任一契约符号不存在。
3. 需要修改 Out of scope 文件（如 `pkg/memory/recall.go`、`pkg/memory/backend.go`、`pkg/gateway/**`、`pkg/tui/**`、前端）才能让测试通过或修掉缺陷。
4. 架构门禁 `fanOutBudgets`/分层规则或 SQL 快照、schema 迁移约束要求超出本计划契约（本计划不涉及 SQL/schema；若被要求加迁移列/表，停下报告）。
5. Step 1 的红态不是测试失败（`build failed` / `no tests to run`），或失败的测试名/数量不是那 3 条；或同一 Verify 修复一次后第二次仍失败 —— 停止并附两次完整输出。
6. 回归失败点落在非本计划改动的 peer 文件/包上（原样上报，不修、不回退、不绕过）。
7. `pkg/memory/files_test.go` 或 `pkg/memory/files.go` 的 `Find` 锚在目标文件里匹配次数不是 1（Step 0 已确认基线为 1）。

## Maintenance notes

- **延迟/资源**：`collectMemoryFiles` 每次列表在 WalkDir 前多做 0–2 次 `Lstat`（核心文件固定两个名），零每文件开销；`memoryHiddenEntry` 从一次 `IndexByte` 变为一次 `strings.ReplaceAll` + `strings.Split`（每路径 1–5 段，线性、可忽略级别，与路径长度同阶）；无新增 I/O、无 goroutine/连接、无存储增长。
- **健壮性**：`memoryHiddenEntry` 对空串返回 false（`strings.Split("", "/")` 得 `[""]`，不以 `.` 开头），与旧行为一致；`..` 段以 `.` 开头、长度 2，仍判隐藏（`resolveMemoryFilePath` 的 `ValidateArchiveRelPath` 已先拒遍历，`NormalizeMemoryPath` 侧（605 后）先 `path.Clean` 再归一，不会因 `..` 误判）；唯一放行的点开头段是**下标 > 0 的字面单点段 `"."`**（当前目录 no-op，`filepath.Join`/`path.Clean` 会折掉它，例如 `notes/./dot.md` → `notes/dot.md`），首段 `.`（`./MEMORY.md`）与任何长度 > 1 的点开头名（`.git`、`.secret`、`..`）仍然隐藏——这两侧边界分别被计划 587 的 `Delete("./MEMORY.md") == ErrMemoryFilePath` + 网关 `deleted:0`（`pkg/gateway/memories_api_test.go`）与计划 610 的 `TestMemoriesFileWriteEchoesCleanedPath`（`notes/./dot.md` → 200 + 回显 `notes/dot.md`）钉住，合并树上必须同时绿；`isMemoryFile` 先判空串（旧实现空串落 default 返回 false，新实现同结果）；`os.SameFile` 比较的是 `os.FileInfo`，`coreFileInfos` 对不存在的核心文件静默跳过（与旧 `isCoreFile` 的 `err == nil` 分支等价），不会因核心文件缺失报错。
- **跨平台**：`resolveMemoryFilePath` 的输入 `rel` **不保证**是 slash 形式——它只做 `strings.TrimSpace`，Windows 调用方可能传 `extensions\.git\config` 这种反斜杠拼写，而 `pkg/home/pathguard.go:14,37` 在三平台都把 `\` 当路径分隔符归一（`ValidateArchiveRelPath` 会放行它，`filepath.Join` 在 Windows 也把它当分隔符）。因此 `memoryHiddenEntry` 自身先把 `\` 归一为 `/` 再逐段判断：`extensions\.secret\hidden.md` 与 `extensions/.secret/hidden.md` 同判隐藏（`TestMemoryHiddenEntryCoversEverySegment` 表驱动钉住反斜杠输入），`collectMemoryFiles` 的 `d.Name()` 与 `NormalizeMemoryPath` 的 slash 路径同样适用。目录遍历与 `filepath` 构造走 `filepath.FromSlash`；`os.SameFile` 三平台均按文件身份；`os.Link` 测试沿用既有先例。**Windows 实机未跑**：反斜杠拼写的正确性由 `pathguard.go` 的平台无关分隔符语义 + 反斜杠谓词输入测试直接保证，交接给 Windows CI 复验。
- **reviewer 必查点**：隐藏谓词只剩一个实现（`memoryHiddenEntry` 被 `resolveMemoryFilePath`、`collectMemoryFiles`、`isMemoryFile` 三处共用），且它自身把 `\` 归一为 `/` 后再逐段判断（Windows 反斜杠拼写与 POSIX 斜杠拼写同判）；放行面只有「下标 > 0 的字面 `.` 段」（`segment == "." && index > 0`），`./MEMORY.md` 仍被拒（`TestMemoryFileServiceDeleteRefusesCoreFile` 与 gateway `deleted:0` 保持绿），`notes/./dot.md` 放行并由路径清洗折成 `notes/dot.md`（计划 610 的网关回显契约）；`isCoreFile` 行为与改前逐分支等价；`List` 的 `Core` 与 `Read`/`Delete` 判定同源；未改任何导出 API 签名与 UI/网关契约。
- **刻意延后**：`pkg/gateway/memories_api.go` 批量勾选核心文件后跳过的逻辑与前端锁标记不改（F46 只让 `Core` 字段与身份一致，前端如何渲染不在本计划）；`Backend` 的重复隐藏判断（`backend.go` 自有的 `strings.HasPrefix(entry.Name(), ".")` 与 `resolve` 组件检查）保留不动——它按步进式遍历天然逐段，收敛到 `memoryHiddenEntry` 属可选清理。
- **回滚**：回退本提交即可；无状态库/数据迁移，无缓存/快照再生。

## 评审记录

### 起草 dry-run 自验（作者实跑）

- **基线树与隔离树**：公共基线 `/private/tmp/memory-plans-gen/base/w1-src`（与主检出 `pkg/memory/files.go`、`files_test.go` 逐字节相同）。每次实验重建专属树：
  `rm -rf /private/tmp/memory-plans-gen/scratch/a607 && python3 /tmp/memory-plans-gen/mktree.py /private/tmp/memory-plans-gen/scratch/a607 --from-tree /private/tmp/memory-plans-gen/base/w1-src --go`
  以下命令均在 `/private/tmp/memory-plans-gen/scratch/a607`（`os.path.realpath` 后）根目录执行，并前置
  `export PKG_CONFIG_PATH="$TREE/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"`、`FOREBRAIN_HOME="$TREE/.home"`、`GOTMPDIR="$TREE/.gotmp"`、`CGO_ENABLED=1`。
- **红态（`--upto-block 2`，仅测试块）**：
  - `python3 /tmp/memory-plans-gen/replay.py --plan /Users/doudou/workspace/unionj-cloud/forebrain-harness/plans/607-memory-files-hidden-and-core.md --tree /private/tmp/memory-plans-gen/scratch/a607 --upto-block 2` → `OK 607-memory-files-hidden-and-core.md: edits=2 new_files=0 files=pkg/memory/files_test.go`
  - `go test -tags fts5 ./pkg/memory -run '^TestMemoryFileServiceRefusesNestedHiddenPaths$|^TestMemoryHiddenEntryCoversEverySegment$|^TestMemoryFileServiceListCoreMatchesFileIdentity$' -count=1 -v > /tmp/mem_files_red.log 2>&1` → `exit=1`，`grep -c '^--- FAIL:' /tmp/mem_files_red.log` → `3`，`grep -c 'no tests to run'` → `0`（非编译红）。失败原文：
    - `files_test.go:298: Error: Expected error with "path must stay inside the memory root" in chain but got nil. Test: TestMemoryFileServiceRefusesNestedHiddenPaths` → `--- FAIL: TestMemoryFileServiceRefusesNestedHiddenPaths (0.00s)`
    - `files_test.go:327: Error: Should be true Test: TestMemoryHiddenEntryCoversEverySegment` → `--- FAIL: TestMemoryHiddenEntryCoversEverySegment (0.00s)`
    - `files_test.go:421: Error: Not equal: Test: TestMemoryFileServiceListCoreMatchesFileIdentity` → `--- FAIL: TestMemoryFileServiceListCoreMatchesFileIdentity (0.00s)`
- **绿态（全量回放）**：新建干净树后 `python3 /tmp/memory-plans-gen/replay.py --plan .../plans/607-memory-files-hidden-and-core.md --tree /private/tmp/memory-plans-gen/scratch/a607` → `OK 607-memory-files-hidden-and-core.md: edits=7 new_files=0 files=pkg/memory/files.go,pkg/memory/files_test.go`。
  - `gofmt -l pkg/memory` → 无输出。
  - `go vet -tags fts5 ./pkg/memory` → `vet_exit=0`。
  - 焦点测试（`Commands you will need` 第 1 条）→ `focus_exit=0`，`PASS=3 FAIL=0 NOTEST=0`：`TestMemoryFileServiceRefusesNestedHiddenPaths`、`TestMemoryHiddenEntryCoversEverySegment`、`TestMemoryFileServiceListCoreMatchesFileIdentity`；包结果 `ok github.com/forebrain-harness/forebrain-harness/pkg/memory 0.377s`。
  - 回归 `go test -tags fts5 ./pkg/memory -count=1` → `ok github.com/forebrain-harness/forebrain-harness/pkg/memory 5.623s`（既有 `TestMemoryFileServiceListSkipsHiddenEntries`、`TestMemoryFileServiceDeleteRefusesCoreFile`（含 `./MEMORY.md` 拒绝与硬链接拒删）全绿）。
  - 架构门禁 `go test -tags fts5 ./pkg/architecture -count=1`：scratch 树 dist 仅 `.gitkeep` 时仅 `TestWebBuildLoadsNoExternalAsset` 会因 `no documents were read` 失败；按 `Commands you will need` 的 dist 说明 `cp -R /Users/doudou/workspace/unionj-cloud/forebrain-harness/pkg/gateway/dist/. $TREE/pkg/gateway/dist/` 后 → `ok github.com/forebrain-harness/forebrain-harness/pkg/architecture 5.378s`。
- **反证（mutation，两处）**：
  1. 在绿态副本 `pkg/memory/files.go` 把 `memoryHiddenEntry` 改回**首段截断**实现（`if i := strings.IndexByte(rel, '/'); i >= 0 { rel = rel[:i] }; return strings.HasPrefix(rel, ".")`）→ `mut1_exit=1`：`--- FAIL: TestMemoryFileServiceRefusesNestedHiddenPaths`、`--- FAIL: TestMemoryHiddenEntryCoversEverySegment`；`--- PASS: TestMemoryFileServiceListCoreMatchesFileIdentity`（F46 测试不受影响，归属清晰）。随后从备份恢复并确认一致。
  2. 把 `core := coreMemoryFiles[rel] || isCoreFileInfo(coreInfos, info)` 改回只按路径名（`_ = coreInfos` + `core := coreMemoryFiles[rel]`，保持可编译）→ `mut2_exit=1`：`--- FAIL: TestMemoryFileServiceListCoreMatchesFileIdentity`（`files_test.go:421: Error: Not equal:`）；前两条测试仍 `--- PASS:`。随后恢复并确认一致。
- **测试片段三问自检**：① helper 签名实读——`memoryFilesScope(t) FileScope`（`files_test.go:16`）、`writeMemoryFileAt(t, scope, rel, content, at)`（`:99`）、既有硬链接写法 `os.Link`（`:226-229`，无条件调用，本测试沿用）；包内符号 `ResolveRootsForAgent`（`scope.go:134`）、`ProjectKey`（`scope.go:319`）、`NormalizeMemoryPath`（`recall.go:229`）实读；新测试不用新增 import（既有 `os`/`filepath`/`time`/`require` 足够）。② 触发前置真实——隐藏文件与硬链接都用真实临时目录上的 `os.MkdirAll`/`os.WriteFile`/`os.Link` 造出（嵌套 `.git` 只是普通目录名，不跑任何 git 命令）；`./MEMORY.md` 拒绝行为已从 `pkg/home/pathguard.go` 源码核对（`ValidateArchiveRelPath` 把 `./` 归一放行，拒绝来自 `memoryHiddenEntry` 的 `.` 段），现有 `files_test.go:231` 在全包回归中仍绿。③ 无 mount/stub 顶掉被测对象——`FileService` 是零值可用的纯结构，测试直接调真实文件系统。
- **未跑项及原因**：`go test ./...` 全仓全量（超范围/耗时，主控统一跑）；`./pkg/gateway -run 'MemoriesFiles'` 参考回归未跑（`pkg/gateway` 在 Out of scope 且本计划不改其代码/契约；`deleted:0` 与隐藏拒绝所依赖的 `FileService` 行为由 `./pkg/memory` 既有测试与新增测试覆盖）；`./pkg/tui` 面板测试未跑（同样 Out of scope）；Windows 真机（macOS arm64 实跑；`os.Link` 沿用既有测试先例）；真实模型会话（本缺陷是文件服务层谓词，夹具直接复现）。
- **最终交稿前回放**：写完本记录后在全新树 `b607` 重建并全量回放，与绿态树 `a607` 逐字节 `cmp` `pkg/memory/files.go`、`pkg/memory/files_test.go` 一致（两文件 `cmp` 无差异），焦点 `-run` 复跑 `PASS=3 FAIL=0`，确认文档内嵌块与测试通过的版本逐字一致。

### 修订记录（第 1 轮评审后）

- 评审结论：REVISE，2 finding（CR607-01 MAJOR、CR607-02 MINOR）。本次只改本计划文件（未改 606、未改任何源码/测试/README）；**块结构与计数不变：`K_red = 2`，`K_total = 7`**（`replay.py --list-blocks` 仍列 7 块，顺序：1–2 测试块、3–4 F13/F09 生产块、5–7 F46 生产块）。
- **CR607-01（Windows 反斜杠绕过嵌套隐藏段检查）**：
  - 根因：`resolveMemoryFilePath` 只 `TrimSpace(rel)` 就把 `rel` 交给 `memoryHiddenEntry` 与 `filepath.FromSlash`/`filepath.Join`；`pkg/home/pathguard.go:14,37` 在三平台都把 `\` 当路径分隔符归一（`ValidateArchiveRelPath("extensions\\.git\\config")` 放行），而逐段谓词用 `strings.Split(rel, "/")` 只切 `/`，Windows 拼写下 `extensions\.git\config` 被当成一整段 `extensions\.git`（首字符不是 `.`）而漏判——F13 在 Windows 未修干净。旧版 Maintenance notes 里「`resolveMemoryFilePath` 的输入已是 slash 形式」的前提不成立，已改。
  - 改块 3（`memoryHiddenEntry` Replace）：分段改为 `strings.Split(strings.ReplaceAll(rel, "\\", "/"), "/")`（先归一反斜杠再逐段；`.` 段仍命中 `strings.HasPrefix(segment, ".")`，`./MEMORY.md` 拒绝行为不变）；注释补明「backslash is treated as a separator the way pkg/home's path guard treats it on every platform, so the Windows spelling of a hidden path (extensions\.git\config) is judged like the slash one」。
  - 改块 1（`TestMemoryHiddenEntryCoversEverySegment` Replace）：true/false 表驱动新增两条反斜杠输入 `"extensions\\.secret\\hidden.md"`、`"extensions\\.git\\config"`（断言 `memoryHiddenEntry` 为 true 且 `isMemoryFile` 为 false）；**刻意不**把带 `\` 的字面路径加进 `TestMemoryFileServiceRefusesNestedHiddenPaths` 的真实文件系统 `hidden` slice（POSIX 上反斜杠是合法文件名字符，不是分隔符，会建出怪文件名并破坏 `page.Total == 2` 断言）。
  - 改 Maintenance notes：`延迟/资源` 换为 `strings.ReplaceAll` + `strings.Split`；`跨平台` 段改写为「`memoryHiddenEntry` 自身先把 `\` 归一为 `/` 再逐段判断，因此 Windows 反斜杠拼写与 POSIX 斜杠拼写行为一致」，并明写 **Windows 实机未跑**（由 `pathguard.go` 的平台无关分隔符语义 + 反斜杠谓词测试直接保证，交 Windows CI 复验）；`reviewer 必查点` 同步写明谓词自带 `\` 归一。
  - 改 Done criteria：新增 `grep -Fc 'strings.ReplaceAll(rel, "\\", "/")' pkg/memory/files.go` → `1` 与 `grep -Fc '"extensions\\.secret\\hidden.md"' pkg/memory/files_test.go` → `1`。
  - 改 Test plan 表：`TestMemoryHiddenEntryCoversEverySegment` 行补两条反斜杠向量与「不写进真实文件 `hidden` slice」的理由。
- **CR607-02（Step 2 中间步 Verify 引错命令）**：
  - 改 Step 2 Verify 第 3、4 条：第 3 条改跑 `Commands you will need` 第 1 条（带 `-v` 的 3 测试焦点 `-run`），断言 `exit` 非 0、`grep -c '^--- PASS:'` = **2**、`grep -c '^--- FAIL:'` = **1**、`no tests to run` = 0，唯一 FAIL 必须是 `TestMemoryFileServiceListCoreMatchesFileIdentity`，两行 PASS 必须是 `TestMemoryFileServiceRefusesNestedHiddenPaths` 与 `TestMemoryHiddenEntryCoversEverySegment`；第 4 条明确写「不要在此步跑非 `-v` 的整包命令（第 3 条不打印 `--- PASS:` 行）」，整包/网关/架构门禁统一放 Step 3。
  - 顺带把网关回归纳入门禁：`Commands` 表加「网关 memories 回归」行 + 代码块第 5 条（`./pkg/gateway -run 'Memories' -count=1 -v`，期望 `--- PASS:` 18 / `--- FAIL:` 0；实测无需 `pkg/gateway/dist` 产物即可编译，`.gitkeep` 树直接绿）；Step 3 Verify 增第 5 条并顺序重排（gofmt/vet/焦点/整包/网关/架构）；Done criteria 增一条网关判据；Test plan 回归包行改为 `./pkg/memory` + `./pkg/gateway -run 'Memories'` + `./pkg/architecture`。
- **修订后实跑（`/tmp/memory-plans-gen/scratch/a607-rev1`，`mktree.py --from-tree /private/tmp/memory-plans-gen/base/w1-src --go`，env 同「起草 dry-run 自验」）**：
  - `replay.py --list-blocks` → 7 块，顺序同前（块 1–2 测试、3–4 生产、5–7 生产）。
  - 红态（干净树 + `--upto-block 2`，`OK 607-memory-files-hidden-and-core.md: edits=2 new_files=0 files=pkg/memory/files_test.go`）：焦点 3 测试 → `exit=1`，`--- FAIL:` 3，`no tests to run` 0（非编译红）；失败原文：`files_test.go:298: Error: Expected error with "path must stay inside the memory root" in chain but got nil.`（`TestMemoryFileServiceRefusesNestedHiddenPaths`）、`files_test.go:330: Error: Should be true`（`TestMemoryHiddenEntryCoversEverySegment`）、`files_test.go:424: Error: Not equal:`（`TestMemoryFileServiceListCoreMatchesFileIdentity`）。
  - 绿态（干净树全量回放，`OK 607-memory-files-hidden-and-core.md: edits=7 new_files=0 files=pkg/memory/files.go,pkg/memory/files_test.go`）：`gofmt -l pkg/memory` 无输出；`go vet -tags fts5 ./pkg/memory` exit 0；焦点 `exit=0 PASS=3 FAIL=0 NOTEST=0`（`ok .../pkg/memory 0.565s`）；`./pkg/memory -count=1` → `ok ... 9.747s`；`./pkg/gateway -run 'Memories' -count=1 -v` → `gw_exit=0 PASS=18 FAIL=0`（`ok .../pkg/gateway 1.756s`）；`./pkg/architecture -count=1`（复制主检出 `pkg/gateway/dist` 产物后）→ `ok ... 8.952s`。
  - Done criteria grep 实测值：`func coreFileInfos`=1、`func isCoreFileInfo`=1、`isCoreFileInfo(coreInfos, info)`=1、`Core:      coreMemoryFiles[rel]`=0、`strings.IndexByte(rel`=0、`if rel == "" || memoryHiddenEntry(rel)`=1、`strings.ReplaceAll(rel, "\\", "/")`（`-F`）=1、`"extensions\\.secret\\hidden.md"`（`-F`）=1，全部与 Done criteria 写的一致。
  - 反斜杠 mutation：把绿态副本 `pkg/memory/files.go` 的 `strings.ReplaceAll(rel, "\\", "/")` 换回 `rel`（即谓词只切 `/`）→ `mut_exit=1 PASS=2 FAIL=1`，唯一 FAIL 为 `TestMemoryHiddenEntryCoversEverySegment`（`files_test.go:330: Error: Should be true`，`Messages: extensions\.secret\hidden.md`），`TestMemoryFileServiceRefusesNestedHiddenPaths` 与 `TestMemoryFileServiceListCoreMatchesFileIdentity` 仍 PASS；从备份恢复 `cmp -s` 一致，焦点复跑 `PASS=3 FAIL=0`，`gofmt` 无输出。
  - 最终交稿前回放：写完本节后重建全新树 `a607-rev1` 全量回放，`sha256` 与上述绿态逐字节一致（`files.go` `30ed6abd887f227ef7c724910138cceb7d7efa80bd6d6b53c6b2878f4f5efe88`、`files_test.go` `e0e97d24c467398fb3b67f383b37d1bad294575837e80e9855f26aab5e985ec6`），焦点 `PASS=3 FAIL=0`。
- **仍未跑项**：Windows 实机、`go test ./...` 全仓、真实模型会话（原因同「起草 dry-run 自验」；反斜杠谓词已由表驱动输入覆盖）。

（后续冷读评审记录由 reviewer/advisor 追加；评审闭环结论由主控追加）

### 修订记录（跨计划复核 CR607-08 后）

- 复核结论：主控在**全部计划（605–633）回放到位的合并树**上发现 `./pkg/gateway` 变红（CR607-08，MAJOR）——`TestMemoriesFileWriteEchoesCleanedPath`（`pkg/gateway/memories_api_test.go`，由计划 610 新增、钉住网关写文件端点的**既有**契约）期望 `PUT /api/memories/file?scope=global&path=notes/./dot.md` → **200** 且回显 `notes/dot.md`，实际 **400** `path must stay inside the memory root`（同一张表里的 `notes//double.md` → `notes/double.md`、`notes/plain.md` 都通过）。本次只改本计划文件（未改仓库源码/测试/README/其它计划）；**块结构与计数不变：`K_red = 2`，`K_total = 7`**（`replay.py --list-blocks` 仍 7 块，顺序：1–2 测试块、3–4 F13/F09 生产块、5–7 F46 生产块）。
- **根因**：块 3 原 Replace 的逐段谓词是「任一段以 `.` 开头即隐藏」，`notes/./dot.md` 的第 2 段是字面 `"."` 段 → 判隐藏 → `resolveMemoryFilePath` 返回 `ErrMemoryFilePath` → 网关 400。老谓词只截首段：`notes/./dot.md` 首段是 `notes` → 放行，并由 `filepath.Join`/`path.Clean` 折成 `notes/dot.md`；`./MEMORY.md` 首段是 `.` → 拒绝。两条既有契约（610 的 cleaned-path 回显、587 的 `./MEMORY.md` 拒绝）此前在各自树下都成立，合到一处后互斥。
- **调和契约（定死，逐字实现）**：① 首段以 `.` 开头仍隐藏（`./MEMORY.md` 继续被拒，`TestMemoryFileServiceDeleteRefusesCoreFile` 与网关 `deleted:0` 语义不变）；② 任一段是长度 > 1 的点开头名（`.git`、`.secret`、`.dot-note.md`、`..`）仍隐藏，任何深度、含反斜杠拼写；③ **只放行下标 > 0 的字面单点段 `"."`**（当前目录 no-op，路径清洗会折掉 → `notes/./dot.md`、`extensions/./ad_hoc/notes/normal.md` 不隐藏）。
- **改块 3（`memoryHiddenEntry` Replace）**：循环改为 `for index, segment := range strings.Split(strings.ReplaceAll(rel, "\\", "/"), "/")`，非点开头段 `continue`，`if segment == "." && index > 0 { continue }`，其余点开头段 `return true`，末尾 `return false`；注释改写为「首段 `.` 与真实点开头名隐藏、首段之外的字面 `.` 是路径清洗折掉的当前目录 no-op」。`strings.ReplaceAll` 反斜杠归一（CR607-01）与 `./MEMORY.md` 拒绝行为都保留。
- **改块 1（`pkg/memory/files_test.go` 两个新测试）**：
  - `TestMemoryHiddenEntryCoversEverySegment`：非隐藏表之后新增表驱动 `notes/./dot.md`、`extensions/./ad_hoc/notes/normal.md` 断言 `memoryHiddenEntry == false`，并断言 `isMemoryFile("extensions/./ad_hoc/notes/normal.md") == true`、`isMemoryFile("notes/./dot.md") == false`（记忆文件白名单只看前缀，`notes/` 本就不在名单里）；隐藏表（含 `./MEMORY.md` 与两条反斜杠拼写）与 `NormalizeMemoryPath("extensions/.secret/x.md") → ok=false` 原样保留；测试注释补一句「首段之外的字面 `.` 是当前目录 no-op」。
  - `TestMemoryFileServiceRefusesNestedHiddenPaths`：末尾新增服务级断言钉住网关契约的根——`Write(scope, "notes/./dot.md", "dotted")` 成功、`Read(scope, "notes/./dot.md")` 回 `Path == "notes/dot.md"`、`Content == "dotted"`、磁盘文件确实落在 `notes/dot.md`；`Read("./MEMORY.md")` 与 `Write("./MEMORY.md")` 仍 `ErrMemoryFilePath`。用既有 `memoryFilesScope`/`writeMemoryFileAt`/`FileService{}` 写法，不新增 import。
- **同步正文**：`## Owner decisions` 第 1、2 条改为上述定死的调和契约（逐字写明 610 的 `TestMemoriesFileWriteEchoesCleanedPath` 与 587 的 `./MEMORY.md` 两端既有测试）；`## Current state` 修正「路径守卫事实」一条（`notes/./dot.md` 归一后同样通过 `ValidateArchiveRelPath`）并新增「网关写文件端点契约」一条（`handleMemoriesFileWrite` 原样传 `rel`、基线树回显原始 `rel`、610 改为回显清洗路径）；`## Test plan` 两行补新向量与服务级断言；`## Done criteria` grep 计数按实跑新增 `func memoryHiddenEntry`=1、`memoryHiddenEntry(`=4、`segment == "." && index > 0`=1 与三条 `files_test.go` 断言各 1；`## Maintenance notes` 的「健壮性」「reviewer 必查点」写明与 610 网关回显契约 / 587 `./MEMORY.md` 拒绝的边界；`## Steps` Step 1 Verify 的三条失败行补实跑行号（`files_test.go:298/347/454`）。
- **修订后实跑（`/private/tmp/memory-plans-gen/scratch/...`，`mktree.py --from-tree /private/tmp/memory-plans-gen/base/w1-src --go`，env 同「起草 dry-run 自验」）**：
  - `replay.py --list-blocks` → 7 块。
  - 红态（`r607r2` + `--upto-block 2`，`OK 607-memory-files-hidden-and-core.md: edits=2 new_files=0 files=pkg/memory/files_test.go`）：焦点 3 测试 `red_exit=1`、`--- FAIL:` **3**、`--- PASS:` 0、`no tests to run` 0（非编译红）；失败原文 `files_test.go:298` `Error: Expected error with "path must stay inside the memory root" in chain but got nil.`（`TestMemoryFileServiceRefusesNestedHiddenPaths`）、`files_test.go:347` `Error: Should be true`（`TestMemoryHiddenEntryCoversEverySegment`）、`files_test.go:454` `Error: Not equal:`（`TestMemoryFileServiceListCoreMatchesFileIdentity`）。
  - 中间态（`m607` + `--upto-block 4`）：`gofmt -l pkg/memory` 无输出；焦点 `mid_exit=1`、`PASS=2 FAIL=1`，唯一 FAIL = `TestMemoryFileServiceListCoreMatchesFileIdentity`（与 Step 2 Verify 的断言一致）。
  - 绿态（`g607r2` 全量回放，`OK 607-memory-files-hidden-and-core.md: edits=7 new_files=0 files=pkg/memory/files.go,pkg/memory/files_test.go`）：与作者先手改验证的树 `a607r2` 两文件 `cmp` 逐字节一致；`gofmt -l pkg/memory` 无输出；`go vet -tags fts5 ./pkg/memory` exit 0；焦点 `focus_exit=0 PASS=3 FAIL=0 NOTEST=0`（`ok .../pkg/memory 0.495s`）；`./pkg/memory -count=1` → `ok .../pkg/memory 4.567s`；`./pkg/gateway -run 'Memories' -count=1 -v` → `gw_exit=0 PASS=18 FAIL=0`（`ok .../pkg/gateway 0.865s`）。
  - Done criteria 新增 grep 实测：`func memoryHiddenEntry`=1、`memoryHiddenEntry(`=4、`segment == "." && index > 0`=1、`if rel == "" || memoryHiddenEntry(rel)`=1、`strings.IndexByte(rel`=0、`require.NoError(t, svc.Write(scope, "notes/./dot.md", []byte("dotted")))`=1、`require.True(t, isMemoryFile("extensions/./ad_hoc/notes/normal.md"))`=1、`require.False(t, isMemoryFile("notes/./dot.md"))`=1。
  - **网关端点探针（临时文件，跑完即删，未写进本计划块）**：在绿态树加 `pkg/gateway/zzprobe607_test.go`（复用既有 `memoriesFilesServer`/`memoriesFilePut`/`memoriesFileGet`/`memoriesFilesDelete`），`go test -tags fts5 ./pkg/gateway -run '^TestProbe607DotSegmentPathWritesCleanedFile$' -count=1 -v` → `PASS`，原文：`write notes/./dot.md -> status=200 body={"ok":true,"path":"notes/./dot.md"}`（基线树回显**原始** `rel`，计划 610 才改成清洗后的 `notes/dot.md`）、`read notes/./dot.md -> status=200 body={"content":"dotted","core":false,"path":"notes/dot.md"}`、写后 `os.ReadFile(<root>/notes/dot.md)` 得 `dotted`（文件确实落在清洗后的路径）、`write ./MEMORY.md -> status=400 body=path must stay inside the memory root`、`delete ./MEMORY.md -> status=200 body={"deleted":0,...}`。随后 `rm -f pkg/gateway/zzprobe607_test.go` 并复跑 `./pkg/gateway -run 'Memories'` 得 18 PASS。
  - **反证（mutation，三组，均在绿态树改后从备份恢复并 `cmp -s` 确认一致）**：
    1. 去掉 `if segment == "." && index > 0 { continue }`（`.` 段一律隐藏）→ `mut1_exit=1 PASS=1 FAIL=2`：`files_test.go:317 Error: Received unexpected error:`（`svc.Write("notes/./dot.md")` 被拒）与 `files_test.go:368 Error: Should be false Messages: notes/./dot.md`。
    2. 把 `segment == "." && index > 0` 改成无条件 `segment == "." { continue }`（首段 `.` 也放行）→ `mut2_exit=1 PASS=1 FAIL=2`：`files_test.go:326 Error: Expected error with "path must stay inside the memory root" in chain but got nil.`（`Read("./MEMORY.md")` 被放行）与 `files_test.go:347 Error: Should be true Messages: ./MEMORY.md`。
    3. 谓词改回**首段截断**实现（CR607-01 那组）→ `mut3_exit=1 PASS=1 FAIL=2`：`files_test.go:298 Error: ... but got nil. Messages: extensions/.secret/hidden.md` 与 `files_test.go:347 Error: Should be true Messages: extensions/.secret/hidden.md`。
    三组恢复后焦点复跑 `PASS=3 FAIL=0`、`gofmt -l pkg/memory` 无输出。
  - **临时树用完即删**（`rm -rf`）：`a607r2`、`m607`、`r607r2`、`g607r2`、`f607r2`；主检出未产生本计划的任何改动。
  - **最终交稿前回放**：写完本节后在全新树 `f607r2` 重建并全量回放（`OK 607-memory-files-hidden-and-core.md: edits=7 new_files=0 files=pkg/memory/files.go,pkg/memory/files_test.go`），与绿态树 `g607r2` 两文件 `cmp` 无差异，sha256：`files.go` `9688736645de4b674eee064877e280dc8f609755f791174cc4e70a496189641e`、`files_test.go` `bf1da8c5b318ff2fe26171f87d3fa56a1c8fab9fa70a3d42e99db008c468e046`；计划内块标记恰 7 个（全部为既有块，无新建文件块）。
- **仍未跑项**：合并树上的 `TestMemoriesFileWriteEchoesCleanedPath`（计划 610 的测试不在本计划 Scope，由主控在合并树复跑）；Windows 实机；`go test ./...` 全仓；真实模型会话（原因同「起草 dry-run 自验」）。

## 独立冷读评审闭环结论（APPROVE）

### 独立冷读评审闭环记录（Round 1 修订后闭环 → APPROVE）

- **最终 Verdict**：**APPROVE**（原独立评审员 `qoqo/Kimi-K3.2-Flash` 闭环复核；CR607-01、CR607-02 均 **CLOSED**，无新回归）。full review round 计 1（第 1 轮 REVISE 2 项，修订后同评审闭环 APPROVE，不计新独立轮）。主控 `check_plan.py` 机械验收亦 PASS。
- **CR607-01 CLOSED 证据**：`memoryHiddenEntry` 已改 `strings.Split(strings.ReplaceAll(rel, "\", "/"), "/")`；谓词表含 `"extensions\.secret\hidden.md"` 与 `"extensions\.git\config"` 且未污染真实文件 `page.Total`；评审亲做 mutation 去 `ReplaceAll` → `PASS=2 FAIL=1`，唯一 FAIL=`TestMemoryHiddenEntryCoversEverySegment`（反斜杠样本），恢复 `cmp -s` 一致；Maintenance notes 错误前提已修正。
- **CR607-02 CLOSED 证据**：Step 2 Verify 改跑带 `-v` 焦点命令并断言 `PASS=2 / FAIL=1 / exit=1`（唯一 FAIL=`TestMemoryFileServiceListCoreMatchesFileIdentity`），在 `--upto-block 4` 树逐字实跑结果完全吻合；非 `-v` 整包命令移到 Step 3。
- **全量与回归**：7 块（K_red=2/K_total=7）`gofmt` 空、`go vet` 0、焦点 PASS=3；`./pkg/memory` 全包 `ok`（28.711s）、网关 `-run 'Memories'` 18 PASS、`./pkg/architecture` `ok`（11.554s）；Done 8 项 grep 实测 `1 1 1 0 0 1 1 1` 全符，STOP 闭合，In scope 两文件未变。Windows 实机未跑（反斜杠谓词单测与 pathguard 语义覆盖）。

### 跨计划 focused 闭环记录（CR607-08 → APPROVE）

- **最终 Verdict**：**APPROVE**（qkey/deepseek-flash@max 独立 verification 复核；**CR607-08 CLOSED**，原 CR607-01/02 复核亦 CLOSED，无新 finding）。背景：合并树（全部计划回放到位的树）上 `go test -tags fts5 ./pkg/gateway` 的 `TestMemoriesFileWriteEchoesCleanedPath`（计划 610 新增）对 `notes/./dot.md` 期望 200 回显 `notes/dot.md`，607 原逐段谓词把中间字面 `.` 段也判隐藏 → 400。修订契约：首段 `.` 仍隐藏（`./MEMORY.md` 照拒，587/607 既有断言不变）；任一段长度>1 的点开头名隐藏；仅下标>0 的字面 `.` 段允许（`if segment == "." && index > 0 { continue }`，保留反斜杠归一）。
- **闭环证据（复核员独立建树 for-626 = w1-src + 610 前置，回放 607 全量 7 块）**：`TestMemoriesFileWriteEchoesCleanedPath` PASS（`notes//double.md`/`notes/./dot.md`/`notes/plain.md` 三条全 200 且回显清洗路径，0.723s）；`./pkg/gateway -run Memories` 25 PASS / 0 FAIL；`./pkg/memory` `ok` 4.488s；`./MEMORY.md` 仍拒（`TestMemoryFileServiceDeleteRefusesCoreFile` + 新增 Read/Write 断言 + 网关 `{"paths":["./MEMORY.md","alias.md"]}` → `deleted:0`）。
- **反证**：删除 `if segment == "." && index > 0` 放宽点 → 内存焦点 `PASS=1 FAIL=2` 且网关 `TestMemoriesFileWriteEchoesCleanedPath` 复现原症状 `expected: 200 actual: 400 notes/./dot.md path must stay inside the memory root`（610 测试是真探测器、607 新断言钉住放宽）；mutation A（`.` 段无条件放行）→ `PASS=1 FAIL=2`（`Read("./MEMORY.md")` 被放行、`./MEMORY.md` 隐藏断言红）。
- **直接回归**：`--list-blocks` 仍 7 块、K_red=2、目标 ⊆ 2 个 In scope 文件；红态 `--upto-block 2` 3 FAIL/0 PASS/0 no-tests（行号 298/347/454 与计划逐字一致）；中间态 `--upto-block 4` 2 PASS/1 FAIL；绿态焦点 3 PASS、`gofmt` 空、`go vet` exit 0；Done 14 条 grep 实测 `1,1,1,0,0,1,1,1,1,4,1,1,1,1` 全符；STOP 1–7 闭合；无越界改动；对抗探针（17 谓词向量、11 种点拼写、隐藏子树 6 拼写、`notes/././dot.md` → `notes/dot.md`、`Write("notes/.")` 报扩展名错）全过。备注（不判红）：for-626 树上 `-run Memories` 为 25 PASS 而非 Done 记录的 18（18 是 w1-src 树的数），均 0 FAIL。

## 执行记录（2026-12-29）

- **评审**：**APPROVE**（0 修订轮）。焦点 3 PASS、`pkg/memory` `ok 5.283s`、`pkg/gateway -run Memories` 18 PASS、`pkg/architecture` `ok 2.681s`；14 条形状 grep 全中（`segment == "." && index > 0` = 1、`memoryHiddenEntry(` = 4、`Core:` 改按身份判定）；反斜杠向量因 reviewer 首轮转义写错得 0，按计划原文重跑得 1（核验命令问题，非改动问题）。
- **执行者**：`qkey/DeepSeek-Flash@max`，worktree `.worktrees/exec-607-memory-files-hidden-core`，提交 `fd743f3c`（`fix(memory): judge hidden memory path segments and core file identity consistently`）。
- **收口**：ff-only 落 dev `fd743f3c`（未 push）；worktree/分支已删。
