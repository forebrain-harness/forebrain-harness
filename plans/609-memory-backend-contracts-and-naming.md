# Plan 609: 修复 Backend 全局绝对路径路由、List 分页、search 大小写、note 撞名与行号/空切片/注释边界（F08 / F19 / F20 / F21 / F48 backend 部分）

- **Generated and delivered by**: qoqo/DeepSeek-Flash@max
- **Review rounds**: 1
- **Last review conclusion**: APPROVE

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving on. If
> anything in the "STOP conditions" section occurs, stop and report — do not
> improvise. Do not edit `plans/README.md` or this plan file (the reviewer
> maintains their status).
>
> **Drift check (run first)**: `git status --porcelain -- pkg/memory/backend.go pkg/memory/backend_test.go`
> and read `pkg/memory/backend.go` + `pkg/memory/backend_test.go` against
> `Current state` below (line numbers may move; the quoted function bodies and
> comments must match). A clean worktree cut from `7d193fea` lacking the main
> tree's uncommitted Excerpt fix (`pkg/memory/recall.go` / `pkg/tui` /
> `frontend`) is **expected** — this plan touches neither `excerptOf` nor any of
> those files. Content mismatch → STOP 1.

## Status

- **Priority**: P1
- **Effort**: M
- **Risk**: LOW（只改 `pkg/memory/backend.go` 的路由/列表/搜索 scope/笔记命名/行起点与两处空切片初始化，以及 `pkg/memory/backend_test.go`；无 schema、无 SQL 字面量、无新依赖、无新文件；`pkg/migrate` 幂等契约由现有整包测试作外部验收尺）
- **Depends on**: none
- **Category**: bug
- **Planned at**: commit `7d193fea`（dev，2026-12-28）

## Owner decisions（本计划已定死的契约，不给执行器留二选一）

1. **F08 绝对路径路由口径**：`pkg/memory/instruction.go:88` 逐字承诺 `An absolute path inside either base path also resolves.`。`Backend.route` 必须对**落在某个 mount 根内**的绝对路径按该 mount 路由：用 `rootRelative(m.root, filepath.FromSlash(trimmed))` 取 mount 根相对路径，命中时返回 `b.mountBackend(m.root), &rel, m.prefix, true`（`mounted=true` 让它与相对 `global/...` 走同一套 `joinDisplay` 显示逻辑）。结果是 `Read(absGlobalFile).Path == "global/MEMORY.md"`（与 `Read("global/MEMORY.md").Path` 一致；`Backend.Read` 外层在 `mounted` 时对 `response.Path` 做 `joinDisplay`，见 `Current state`）、`List` 的 `Entries[].Path` 与 `Search` 的 `Matches[].Path` 同形带 `global/` 前缀。相对路径（`global/...`、裸相对 `MEMORY.md`）与主根绝对路径行为字节不变；落在所有根之外的绝对路径仍被拒绝（主根：`must stay within the memories root`；scope-less 后端：`memory root is empty`）。
2. **F19 挂载目录项归属分页**：合成的 `global` 目录项必须在 `list` 生成 `entries` 并排序之后、游标 `startIndex` 检查/切片之前并入 `entries` 并再次排序，参与 `max_results` / `NextCursor` / `Truncated` / `startIndex` 边界；只在列 `b.Root` 本身（`path == b.Root`）且 `len(b.mounts) > 0` 时注入，列子目录不注入；同时删掉 `Backend.List` 外层旧的分页后 `append`。
3. **F20 大小写不敏感卷的 scope 拼写**：`search` 的 `scope` 用**磁盘目录项真实拼写**计算——从 `b.Root` 起逐段 `os.ReadDir` 当前目录，先找 `entry.Name() == segment` 精确匹配，找不到再找 `strings.EqualFold(entry.Name(), segment)` 的条目作为实际名称，拼接到当前真实目录；任何一步（读目录失败或找不到条目）失败则退回调用方原 `start`。不改 `resolve` 接受调用方拼写的既有行为；大小写敏感卷上 `resolve` 已拒错误大小写，行为不变。
4. **F21 同名笔记契约（主控 2026-12-28 裁决，逐字要点）**：
   - 「同名同内容 = 幂等重试不重复写」。`addAdHocNote` 的 `O_EXCL` 打开遇 `errors.Is(openErr, fs.ErrExist)` 时，先 `os.ReadFile` 读该候选已落盘字节；若与本次要写入的正文**文件字节**相同（已核实：`addAdHocNote` 写盘就是 `note` 参数原样，`writeAndClose` 直接 `file.WriteString(note)`，无头部、无追加换行）→ **返回与今天逐字完全相同的报错** `fmt.Errorf("ad-hoc note '%s' already exists", candidate)`（保留原格式字符串与包装方式；第一次候选 `candidate == filename`，与旧报错逐字一致）。读失败也退回这条 `already exists` 报错路径。绝不另建 `-2` 副本、绝不覆盖原文件。
   - 「同名不同内容 = 两条不同记忆都必须保留」。内容不同 → 按 `-2`、`-3`… 后缀继续 `O_EXCL` 原子创建；slug 超长按 `pkg/memory/files.go` `NewNoteRelPath` 的同一规则收缩（`room := 80 - len(suffix)`，超出则 `strings.TrimRight(slug[:room], "-")`，stamp 与连字符占 stem 前 20 字节）；每个候选若再撞 `ErrExist` 都走同样的「读该候选比字节，同内容幂等报错、不同内容试下一后缀」逻辑；循环上限 `const maxAdHocNoteAttempts = 100`，超限返回 `fmt.Errorf("ad-hoc note '%s' has too many same-name notes", filename)`。
   - **不改 `pkg/migrate/**`**：其 5 个全局指令导入器（`assets.go:1185`、`codex_assets.go:259`、`qoder_assets.go:117`、`workbuddy_assets.go:317`、`zcode_assets.go:80`）对同一指令重复导入时正文字节天然相同，继续走幂等 `already exists` 分支；`./pkg/migrate` 现有整包测试作为该幂等契约的外部验收尺。
5. **F48 backend 部分**：`lineStart` 不把文件末尾换行之后的 EOF 当作新行起点——`"only-line\n"` 的 `line_offset=2` 必须报 `line_offset exceeds file length`（与 `textLines` 的 1 行语义一致）；`list` 的 `entries` 与 `search` 的 `matches` 用 `make(..., 0)` 初始化，空结果 JSON 为 `"entries":[]` / `"matches":[]` 而非 `null`；`WithSearchIndex` 注释改为与 `search` 实现一致（无索引直接报 `memory search index unavailable`，不是子串回退）。**F48 的其余部分**（`frontend/src/lib/api.ts` 死封装与 `pkg/tool/session_tools.go`、`pkg/run/memory_llm.go` 的过期描述）由计划 626 负责（见 Maintenance notes）。
6. **与后续串行计划的边界**：计划 630（`Backend.read` 行边界截断）与 633（`searchFile` 旧词复核）声明 `Depends on` 本计划。本计划**不改** `Backend.read` 的正文截断逻辑（`MiddleTokens` 行保留不动）与 `searchFile` 的打分/匹配循环（`:855` 的 `var matches []SearchMatch` 属于 `searchFile`，不改）；只改 `search` 外层（scope 计算与 `matches` 初始化）等本计划目标函数。

## Why this matters

- 模型按提示词（`instruction.go:88`）把绝对路径抄进 `memories_read` / `memories_list` / `memories_search` 时，全局记忆今天 100% 被拒（`must stay within the memories root`，无项目身份的会话是 `memory root is empty`），跨项目偏好既读不到也不会重试。
- 列记忆根时分页：`global` 合成项挤在分页之后追加，`max_results=1` 的第 1 页返回 2 项、第 2 页又出现一次 `global`，翻页既不守 `max_results` 也重复。
- macOS/Windows 上 `memories_search` 带 `path` 且大小写与磁盘不同（例如 `memory.md`）静默返回 0 命中、无错误，模型会当成「没记过这件事」。
- 同一秒里同一 slug 的第二篇 ad-hoc 笔记（`memories_add_ad_hoc_note` 的服务端秒级时间戳 + slug）直接报错丢掉；不同内容的第二条记忆必须保留，而重复投递的同一篇必须幂等不复制。
- 一行带尾换行的文件 `line_offset=2` 返回空正文假成功；空列表/空搜索序列化为 `null`，消费端必须特判缺失字段。

## Root cause and evidence（F08 / F19 / F20 / F21 / F48 backend 部分）

### F08：`Backend.route` 不认 mount 内的绝对路径

1. `pkg/memory/instruction.go:88` 逐字承诺 `An absolute path inside either base path also resolves.`（位于 `readPathToolGuidance` 常量内）。
2. `Backend.route`（`pkg/memory/backend.go:80-101`）只匹配 `trimmed == m.prefix`（`"global"`）或 `strings.CutPrefix(trimmed, m.prefix+"/")`；绝对路径既不等于 `"global"` 也不以 `"global/"` 开头，原样留在主根 `b`。
3. `Backend.Read` / `List` / `Search` 把未路由的绝对路径交给 `resolve`（`backend.go:223-285`）：`:236-246` 对绝对路径用 `rootRelative(b.Root, rel)` 判归属，全局绝对路径不在主根内 → `path '<abs>' must stay within the memories root`；无项目会话 `NewScoped("", globalRoot)` 的 `b.Root` 被 `New("")` 的 `filepath.Clean("")` 变成 `"."`，`resolve:224` 直接 `memory root is empty`。
4. 复现（基线树实跑）：`Read(globalRoot/MEMORY.md)` → `err=path '<...>/global/MEMORY.md' must stay within the memories root`；`List(globalRoot)` / `Search(..., Path: globalRoot/MEMORY.md)` 同错；`NewScoped("", globalRoot).Read(globalRoot/MEMORY.md)` → `err=memory root is empty`；而相对 `Read("global/MEMORY.md")` 正常且 `Path == "global/MEMORY.md"`。
5. 返回路径契约核对（已实读）：`Backend.Read`（`:385-399`）：`target, routed, prefix, mounted := b.route(&pathValue)` → `request.Path = *routed` → `target.read` 返回 `ReadResponse{Path: request.Path, ...}` → `if mounted { response.Path = joinDisplay(prefix, response.Path) }`，所以绝对路径路由到 mount 后 `Path` 自动归一为 `"global/MEMORY.md"`，与相对形式一致。`Backend.List`（`:310`）与 `Backend.Search`（`:469`）把 `response.Path` 设回 `original`（相对与绝对都保留调用方原样，既有行为，不改）。
6. 竞争解释与排除：`NormalizeMemoryPath` 认同一绝对路径（`recall.go:246-255` 把 global root 下的绝对路径归为 `ScopeGlobal`）说明缺陷在 Backend 的路由而非别名层；`resolve` 对**主根**内绝对路径本来就支持（基线实跑主根绝对路径读成功）说明只要 `route` 把全局绝对路径送入 mount backend，`resolve` 的挂载根相对解析即可完成。

### F19：`global` 目录项在 `target.list` 分页切片之后才追加

1. `Backend.List`（`backend.go:292-312`）先调用 `target.list(request)`；`list` 在 `:371-380` 完成 `startIndex` 边界检查、`end := min(len(entries), startIndex+maxResults)`、`NextCursor` 与 `Truncated` 计算并切片返回。
2. 外层 `:304-309` 在 `!mounted && len(b.mounts) > 0 && (original == nil || strings.TrimSpace(*original) == "")` 时把 `Entry{Path: m.prefix, EntryType: EntryDirectory}` `append` 到已经切好页的 `response.Entries`，再排序；既不查游标页也不扣 `maxResults`。
3. 复现（基线树实跑，项目根含 `MEMORY.md` + `extensions/`，全局挂载存在）：
   - `List(MaxResults: 1)` 第 1 页：`n=2 entries=[{MEMORY.md file} {global directory}] next=1 trunc=true`；第 2 页：`n=2 entries=[{extensions directory} {global directory}] next=<nil> trunc=false`（每页超 1 项且 `global` 页页重复）。
   - `List(MaxResults: 2)` 第 1 页：`n=3 entries=[{MEMORY.md file} {extensions directory} {global directory}] next=<nil> trunc=false`（3 > 2 且无下一页）。

### F20：`search` 的 `scope` 用调用方拼写，与 `WalkDir` 的磁盘真实拼写不符

1. `Backend.search`（`backend.go:473-604`）：`start, err := b.resolve(request.Path)`（`:496`）。在大小写不敏感文件系统（macOS APFS、Windows NTFS）上 `resolve`（`:258-284`）逐段 `os.Lstat` 成功并返回保留**调用方拼写**的 `current`（例如 `<root>/memory.md`）。
2. `scope := displayPath(b.Root, start)`（`:519`）得到 `"memory.md"`；`filepath.WalkDir(b.Root, ...)`（`:521`）遍历出的 `file.path` 是磁盘真实名 `"MEMORY.md"`（`:544` `rel := displayPath(b.Root, path)`）。
3. `withinScope(file.path, scope)`（`pkg/memory/ftsindex.go:190-195`）是大小写敏感比较 `path == scope || strings.HasPrefix(path, scope+"/")` → 所有文件被滤掉，`matches` 为空且 `err == nil`。
4. 复现（基线树实跑，本机 macOS 卷 `os.Stat(root/memory.md)` 成功）：`Search(Queries:["needle"], Path:"memory.md")` → `matches=0 err=<nil>`；`Search(..., Path:"EXTENSIONS/AD_HOC/NOTES/NOTE.MD")` → `matches=0 err=<nil>`；同卷精确拼写 `Path:"MEMORY.md"` → 1 命中。

### F21：同秒同 slug 的 `O_EXCL` 撞名直接报错丢笔记

1. `StampNoteFilename`（`backend.go:807-813`）用秒级 UTC `2006-01-02T15-04-05` + `-` + slug + `.md`；工具层 `pkg/tool/session_tools.go:1238` 每次调用按 `time.Now()` 现戳。同一秒里同一 slug 的两次写入得到**同一个文件名**。
2. `addAdHocNote`（`backend.go:694-697`）：`os.OpenFile(..., os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)` 遇 `errors.Is(err, fs.ErrExist)` 立刻 `return "", fmt.Errorf("ad-hoc note '%s' already exists", filename)`，第二篇正文丢失。
3. 复现（基线树实跑，固定文件名 `2026-05-26T13-42-08-review-style.md` 连写两次不同正文）：first 成功 `extensions/ad_hoc/notes/2026-05-26T13-42-08-review-style.md`，second → `err=ad-hoc note '2026-05-26T13-42-08-review-style.md' already exists`。
4. 管理面已有先例：`pkg/memory/files.go:540-575` 的 `FileService.NewNoteRelPath` 对已存在名字用 `-2`、`-3`… 后缀，并把 slug 收缩到 `80 - len(suffix)`（`strings.TrimRight(slugPart[:room], "-")`），stamp + 连字符占 stem 前 20 字节；`backend.go` 的 `validateNoteFilename`/`noteSlugProblem` 用同一 80 字节 slug 上限。
5. 跨子系统约束（已实跑证实）：`pkg/migrate` 5 个全局指令导入函数不做存在性预检，直接依赖 `AddAdHocNote` 对已存在名字返回 `already exists` 报错来跳过已导入笔记（`assets.go:1185`、`codex_assets.go:259`、`qoder_assets.go:117`、`workbuddy_assets.go:317`、`zcode_assets.go:80`，`AddAdHocNote` 返回值被 `_,` 丢弃）。实验：**纯后缀**修法让 `./pkg/migrate` 3 个既有测试变红（`TestImportQoderMemoriesWritesGlobalProjectAndRowNotes`、`TestRunZCodeImportsEverythingAndIsIdempotent`、`TestConsolidationTriggersOnGlobalInstructionsAlone`，第二次/第三次 run 又写一篇 `-2` 重复笔记并再次触发 consolidation）；按 Owner decisions #4 加内容判等分支后 `./pkg/migrate` 整包绿（`ok ... 24.301s`）。`AddAdHocNote` 写盘字节就是 `note` 原样（`writeAndClose(file, note)` → `file.WriteString(note)`，无任何包装），所以 `os.ReadFile` 比 `string(existing) == note` 即比实际写盘的完整字节。

### F48：`lineStart` 尾换行幻影行、空切片 JSON `null`、过期 `WithSearchIndex` 注释

1. `lineStart`（`backend.go:1189-1203`）：`line != 1` 时遍历 rune，遇 `'\n'` 就 `current++` 并 `if current == line { return index + 1, true }`。文件 `"only-line\n"`（len 10）`line=2` 在第 9 字节 `\n` 处 `current=2` → 返回 `(10, true)`；`Backend.read`（`:437-448`）得到 `selected = content[10:10] == ""`、`Truncated=false`，返回 `ReadResponse{Path:"MEMORY.md", StartLineNumber:2, Content:"", Truncated:false}` 成功假象。`line=3` 则正常报 `line_offset exceeds file length`。与 `textLines`（`:1041-1058`）对 `"only-line\n"` 只产出 1 行不一致。
2. 复现（基线树实跑）：`Read(LineOffset:2)` → `resp={Path:MEMORY.md StartLineNumber:2 Content: Truncated:false} err=<nil>`；`LineOffset:3` → `err=line_offset exceeds file length`。
3. `list` 的 `var entries []Entry`（`:343`）在空目录/无记忆文件时保持 nil；`search` 的 `var matches []SearchMatch`（`:584`）在无命中时保持 nil；JSON marshal 实跑输出：`{"path":null,"entries":null,"next_cursor":null,"truncated":false}` 与 `{"queries":["needle"],"path":null,"matches":null}`。注意 `:855` 的 `var matches []SearchMatch` 属于 `searchFile`，本计划不改。
4. `WithSearchIndex` 注释（`:52-55`）写 `A Backend without one still searches — by exact substring alone, in path order.`，与 `search`（`:478-480`）`if b.index == nil { return SearchResponse{}, fmt.Errorf("memory search index unavailable") }` 矛盾（且检索早已完全是索引职责，见 `:474-477` 注释）。

## Current state

目标文件角色：`pkg/memory/backend.go` 是记忆 Backend（路由 / List / Read / Search / ad-hoc note 存储 / 匹配辅助），被专用记忆工具（`pkg/tool/session_tools.go`）与迁移导入（`pkg/migrate/**`）共用；`pkg/memory/backend_test.go` 是它的测试（基线 16 个 `Test*` 函数）。

以下摘录均在基线树 `/private/tmp/memory-plans-gen/base/w1-src` 逐字实读：

- `pkg/memory/backend.go:52-59`（过期注释）：
  ```go
  // WithSearchIndex returns a copy of b whose searches also consult the FTS5
  // index in db: lines that share a term with a query become candidates, and
  // every result is ordered by its bm25 relevance instead of by path. A Backend
  // without one still searches — by exact substring alone, in path order.
  func (b Backend) WithSearchIndex(db *sql.DB) Backend {
  	b.index = newSearchIndex(db)
  	return b
  }
  ```
- `pkg/memory/backend.go:80-101`（`route`，F08 目标）：
  ```go
  // route resolves which physical root a request path belongs to. A path equal
  // to a mount's prefix, or prefixed with "<prefix>/", routes to that mount with
  // the prefix stripped; everything else — including a nil or blank path, which
  // means "the root itself" — stays on the primary root. mounted is false for
  // the primary-root case, which callers use to know a response path needs no
  // prefix stitched back on.
  func (b Backend) route(path *string) (target Backend, routed *string, prefix string, mounted bool) {
  	if path == nil {
  		return b, path, "", false
  	}
  	trimmed := strings.TrimSpace(*path)
  	for _, m := range b.mounts {
  		if trimmed == m.prefix {
  			sub := ""
  			return b.mountBackend(m.root), &sub, m.prefix, true
  		}
  		if rest, ok := strings.CutPrefix(trimmed, m.prefix+"/"); ok {
  			return b.mountBackend(m.root), &rest, m.prefix, true
  		}
  	}
  	return b, path, "", false
  }
  ```
- `pkg/memory/backend.go:287-312`（`Backend.List`，F19 目标）：
  ```go
  // List routes to the primary root or, for a "global"-prefixed path, to the
  // global mount. Listing the primary root itself (path nil or blank) appends a
  // synthetic "global" directory entry when a mount is configured, so the model
  // can discover the cross-project scope by listing rather than only from the
  // prose that describes it.
  func (b Backend) List(request ListRequest) (ListResponse, error) {
  	original := request.Path
  	target, routed, prefix, mounted := b.route(request.Path)
  	request.Path = routed
  	response, err := target.list(request)
  	if err != nil {
  		return ListResponse{}, err
  	}
  	if mounted {
  		for i := range response.Entries {
  			response.Entries[i].Path = joinDisplay(prefix, response.Entries[i].Path)
  		}
  	} else if len(b.mounts) > 0 && (original == nil || strings.TrimSpace(*original) == "") {
  		for _, m := range b.mounts {
  			response.Entries = append(response.Entries, Entry{Path: m.prefix, EntryType: EntryDirectory})
  		}
  		sort.Slice(response.Entries, func(i, j int) bool { return response.Entries[i].Path < response.Entries[j].Path })
  	}
  	response.Path = original
  	return response, nil
  }
  ```
- `pkg/memory/backend.go:343` 与 `:366-380`（`list` 的 entries 初始化与分页点，F48 + F19 目标）：
  ```go
  	var entries []Entry
  	if info.Mode().IsRegular() {
  ```
  与
  ```go
  			entries = append(entries, Entry{Path: entryRel, EntryType: entryType})
  		}
  		sort.Slice(entries, func(i, j int) bool { return entries[i].Path < entries[j].Path })
  	}
  	if startIndex > len(entries) {
  		return ListResponse{}, fmt.Errorf("cursor '%d' exceeds result count", startIndex)
  	}
  	end := min(len(entries), startIndex+maxResults)
  	var next *string
  	if end < len(entries) {
  		value := strconv.Itoa(end)
  		next = &value
  	}
  	return ListResponse{Path: request.Path, Entries: entries[startIndex:end], NextCursor: next, Truncated: next != nil}, nil
  }
  ```
- `pkg/memory/backend.go:383-399`（`Read` 外层；路由后 `mounted` 时 `response.Path` 经 `joinDisplay` 归一）：
  ```go
  // Read routes to the primary root or, for a "global"-prefixed path, to the
  // global mount.
  func (b Backend) Read(request ReadRequest) (ReadResponse, error) {
  	pathValue := request.Path
  	target, routed, prefix, mounted := b.route(&pathValue)
  	if routed != nil {
  		request.Path = *routed
  	}
  	response, err := target.read(request)
  	if err != nil {
  		return ReadResponse{}, err
  	}
  	if mounted {
  		response.Path = joinDisplay(prefix, response.Path)
  	}
  	return response, nil
  }
  ```
- `pkg/memory/backend.go:451-455`（`Search` 注释；函数体 `:456-471` 与 `Read` 同形，不改）：
  ```go
  // Search routes to the primary root or, for a "global"-prefixed path, to the
  // global mount. An omitted path searches only the primary root: reaching the
  // global scope always requires the explicit "global" (or "global/...") path,
  // so a broad, unscoped search never silently pulls another scope's content
  // into the results.
  ```
- `pkg/memory/backend.go:496-521` 与 `:583-586`（`search` 的 scope 与 matches 初始化，F20 + F48 目标）：
  ```go
  	start, err := b.resolve(request.Path)
  	if err != nil {
  		return SearchResponse{}, err
  	}
  	info, err := os.Lstat(start)
  	...
  	scope := displayPath(b.Root, start)
  	var files []indexedFile
  	err = filepath.WalkDir(b.Root, func(path string, entry fs.DirEntry, walkErr error) error {
  ```
  与
  ```go
  	floor := minIndexRelevance(dbx.DialectOf(b.index.db))
  	var matches []SearchMatch
  	for _, file := range files {
  ```
- `pkg/memory/backend.go:630-633`（`AddAdHocNote` 注释）与 `:665-713`（`addAdHocNote` 全文，F21 目标；关键尾部）：
  ```go
  // AddAdHocNote writes a note to the requested scope and returns the
  // memories-root-relative path of the created note. A global-scope note comes
  // back prefixed with "global/" so it reads straight back through the same
  // Backend, exactly like any other mounted path.
  ```
  ```go
  	file, err := os.OpenFile(filepath.Join(dir, filename), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
  	if errors.Is(err, fs.ErrExist) {
  		return "", fmt.Errorf("ad-hoc note '%s' already exists", filename)
  	}
  	if err != nil {
  		return "", fmt.Errorf("I/O error while reading memories: %w", err)
  	}
  	// The returned path is a promise that the note is readable, so the write
  	// must be fully flushed before it is made: a deferred Close would drop the
  	// error that a full or networked filesystem only reports there. Remove the
  	// stub on failure so a retry with the same filename is not rejected as a
  	// duplicate.
  	name := file.Name()
  	writeErr := writeAndClose(file, note)
  	if writeErr != nil {
  		_ = os.Remove(name)
  		return "", fmt.Errorf("I/O error while reading memories: %w", writeErr)
  	}
  	return AdHocNotePath(filename), nil
  }
  ```
- `pkg/memory/backend.go:985-991`（`displayPath`，`canonicalMemoryPath` 将紧随其后）：
  ```go
  func displayPath(root, path string) string {
  	rel, err := filepath.Rel(root, path)
  	if err != nil || rel == "." {
  		return ""
  	}
  	return filepath.ToSlash(rel)
  }
  ```
- `pkg/memory/backend.go:1189-1203`（`lineStart`，F48 目标）：
  ```go
  func lineStart(content string, line int) (int, bool) {
  	if line == 1 {
  		return 0, true
  	}
  	current := 1
  	for index, char := range content {
  		if char == '\n' {
  			current++
  			if current == line {
  				return index + 1, true
  			}
  		}
  	}
  	return 0, false
  }
  ```
- `pkg/memory/ftsindex.go:190-195`（`withinScope`，不改）：
  ```go
  func withinScope(path, scope string) bool {
  	if scope == "" {
  		return true
  	}
  	return path == scope || strings.HasPrefix(path, scope+"/")
  }
  ```
- `pkg/memory/files.go:546-575`（`NewNoteRelPath` 的 -N 后缀与 slug 收缩规则，本计划照抄规则但不改该文件）：
  ```go
  	stem := strings.TrimSuffix(stamped, ".md")
  	for n := 1; ; n++ {
  		candidate := stem
  		if n > 1 {
  			suffix := "-" + strconv.Itoa(n)
  			// The slug part is everything after the 20-byte stamp; shrink it
  			// so stamp + slug + suffix stays within the ceiling.
  			room := 80 - len(suffix)
  			slugPart := slug
  			if len(slugPart) > room {
  				slugPart = strings.TrimRight(slugPart[:room], "-")
  			}
  			candidate = stamped[:20] + slugPart + suffix
  		}
  ```
- `pkg/memory/instruction.go:88` 逐字：`... prefix \`global/\` for the global scope. An absolute path inside either base path also resolves. Paths never include the memories/ or projects/<key>/ components of the base path.`
- `pkg/memory/backend_test.go:1-12` 现有 import 块（本计划新增 `encoding/json` 与 `errors` 两个标准库包；其余既有）：
  ```go
  package memory

  import (
  	"fmt"
  	"os"
  	"path/filepath"
  	"sort"
  	"strings"
  	"testing"

  	"github.com/forebrain-harness/forebrain-harness/pkg/testkit"
  )
  ```
- `pkg/memory/backend_test.go:125-150` 既有 `TestAddAdHocNoteCreatesOnlyNewValidatedFile` 中钉住旧「重复即报错」的断言（本计划必须把它改成新契约；同函数其余断言不动）：
  ```go
  	if _, err := backend.AddAdHocNote(AdHocNoteScopeProject, filename, "replacement"); err == nil {
  		t.Fatal("duplicate note accepted")
  	}
  ```
- 测试 helper（实读签名，均在同包测试文件里可直接用，不改）：
  - `backend_test.go:377` `func strPtr(s string) *string { return &s }`
  - `ftsindex_test.go:57-59` `const filler = ...`；`ftsindex_test.go:68-70` `func padded(body string) string { return body + strings.Repeat(filler, 25) }`；`ftsindex_test.go:72-80` `func testSearchIndexDB(t *testing.T) *sql.DB`（打开一次性 `state.sqlite` 并 `t.Cleanup` 关闭）
  - `backend_test.go:266-326` `TestScopedBackendReadsListsAndSearchesTheGlobalMount` 是 scoped backend 夹具模式（`projectRoot`/`globalRoot` + `NewScoped(...).WithSearchIndex(testSearchIndexDB(t))` + `padded("... needle\n")` 保证 bm25 过相关性下限）；`backend_test.go:328-363` `TestScopedBackendRoutesAdHocNotesByScope` 是 ad-hoc note 测试模式。
- 项目约定：`gofmt` 必须干净；Conventional Commits；文案不用中点 `·`；跨平台路径在 Go 侧用 `filepath.FromSlash`/slash 归一（`resolve` 已是此模式），Windows/macOS/Linux 行为对齐。

## Commands you will need

在 worktree 根目录执行。**fresh worktree 准备**（`go:embed` 需要真实前端产物、`third_party` 需要软链；`MAIN_CHECKOUT` 用派发方告知的主检出路径，**不要写死 `/Users/...`**）：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
cp -R "${MAIN_CHECKOUT}/pkg/gateway/dist/." pkg/gateway/dist/
for d in "${MAIN_CHECKOUT}"/third_party/*; do ln -sfn "$d" "third_party/$(basename "$d")"; done
```

| Purpose | Command | Expected on success |
|---|---|---|
| gofmt | `gofmt -l pkg/memory` | 无输出 |
| vet | 下方代码块第 7 条 | exit 0，无输出 |
| 焦点测试（10 个：9 新 + 1 既有改断言） | 下方代码块第 1 条 | exit 0，`--- PASS:` 恰 10 行、`--- FAIL:` 0 行、`no tests to run` 0 行 |
| 红态验证（Step 1 后） | 下方代码块第 2 条 | exit 非 0，`--- FAIL:` 恰 10 行、`--- PASS:` 0 行、`no tests to run` 0 行（见 Step 1） |
| 回归 `./pkg/memory` 全包 | 下方代码块第 3 条 | 包结果 `ok` |
| 回归 `./pkg/migrate` 全包（F21 幂等外部验收尺） | 下方代码块第 4 条 | 包结果 `ok`（实测约 24–40s） |
| SQL 快照守卫（本计划不改 SQL） | 下方代码块第 5 条 | exit 0，`--- PASS: TestSQLiteStatementsUnchanged` |
| 架构门禁全包 | 下方代码块第 6 条 | 包结果 `ok`（需已复制 `pkg/gateway/dist`） |
| 调用方参考回归（非门禁） | 下方代码块第 8 条 | 包结果 `ok`（实测约 95s） |

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"

# 1) 焦点测试：9 个新测试 + 1 个既有改断言测试
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory -run '^TestScopedBackendRoutesAbsoluteMountPaths$|^TestScopelessBackendRoutesAbsoluteMountPaths$|^TestListPagesSyntheticGlobalMountWithinMaxResults$|^TestSearchScopeMatchesCallerCaseOnCaseInsensitiveVolumes$|^TestAdHocNoteSameNameCollisionTakesNextSuffix$|^TestAdHocNoteIdenticalCollisionReturnsAlreadyExists$|^TestAdHocNoteCollisionLimitReturnsError$|^TestReadRejectsTheLineAfterATrailingNewline$|^TestEmptyListAndSearchEncodeAsEmptyArrays$|^TestAddAdHocNoteCreatesOnlyNewValidatedFile$' -count=1 -v > /tmp/plan609_focus.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/plan609_focus.log; grep -c '^--- FAIL:' /tmp/plan609_focus.log; grep -c 'no tests to run' /tmp/plan609_focus.log

# 2) 红态（Step 1 测试就位、生产未修）：10 个用例全部失败
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory -run '^TestScopedBackendRoutesAbsoluteMountPaths$|^TestScopelessBackendRoutesAbsoluteMountPaths$|^TestListPagesSyntheticGlobalMountWithinMaxResults$|^TestSearchScopeMatchesCallerCaseOnCaseInsensitiveVolumes$|^TestAdHocNoteSameNameCollisionTakesNextSuffix$|^TestAdHocNoteIdenticalCollisionReturnsAlreadyExists$|^TestAdHocNoteCollisionLimitReturnsError$|^TestReadRejectsTheLineAfterATrailingNewline$|^TestEmptyListAndSearchEncodeAsEmptyArrays$|^TestAddAdHocNoteCreatesOnlyNewValidatedFile$' -count=1 -v > /tmp/plan609_red.log 2>&1; echo "exit=$?"; grep -c '^--- FAIL:' /tmp/plan609_red.log; grep -c '^--- PASS:' /tmp/plan609_red.log; grep -c 'no tests to run' /tmp/plan609_red.log

# 3) 回归 pkg/memory 全包
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory -count=1

# 4) 回归 pkg/migrate 全包（幂等契约外部验收尺）
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/migrate -count=1

# 5) SQL 快照守卫
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -run '^TestSQLiteStatementsUnchanged$' -count=1 -v

# 6) 架构门禁全包（需已复制 pkg/gateway/dist，否则 TestWebBuildLoadsNoExternalAsset 会以 dist 无产物失败）
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1

# 7) go vet
CGO_ENABLED=1 go vet -tags fts5 ./pkg/memory

# 8) 调用方参考回归（非门禁）
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tool -count=1
```

`pkg/architecture` 说明：`TestWebBuildLoadsNoExternalAsset` 扫描 `pkg/gateway/dist` 下的构建产物。worktree 若 `pkg/gateway/dist` 只有被跟踪的 `.gitkeep`（scratch/干净树常见），该条会以 `no documents were read under .../pkg/gateway/dist` 失败——这是产物缺失的树的环境现象，与本计划改动无关；按上面 fresh worktree 准备命令从主检出复制产物后再跑。不要改该测试、不要改 `pkg/gateway`。

## Scope

**In scope**（只许修改这些文件）：
- `pkg/memory/backend.go`
- `pkg/memory/backend_test.go`

**Out of scope**（不要碰）：
- `plans/README.md` 与本计划文件（由 reviewer 维护）。
- `pkg/migrate/**`：不改；其现有整包测试（尤其 `TestImportQoderMemoriesWritesGlobalProjectAndRowNotes`、`TestRunZCodeImportsEverythingAndIsIdempotent`、`TestConsolidationTriggersOnGlobalInstructionsAlone`）作为 F21 幂等契约的外部验收尺。
- `pkg/memory/files.go` / `pkg/memory/files_test.go`（兄弟计划 607 负责隐藏与 Core；本计划只照 `NewNoteRelPath` 同规则在 `backend.go` 实现候选名，不调用/不改它）。
- `pkg/memory/ftsindex.go` / `pkg/memory/ftsindex_test.go`（兄弟计划 633 负责旧词复核与 mtime nsec；`withinScope` 不改）。
- `pkg/memory/truncate.go` / `pkg/memory/truncate_test.go` 与 `Backend.read` 正文截断（计划 630 `Depends on` 本计划；`MiddleTokens` 行保留不动）；`searchFile` 的匹配/打分循环（含 `:855` 的 `var matches []SearchMatch`；计划 633）。
- `pkg/memory/recall.go` / `pkg/memory/recall_test.go`（605/618/627/630/632）、`pkg/memory/instruction.go`（提示词文案不动）。
- `pkg/tool/session_tools.go`、`pkg/run/memory_llm.go`、`frontend/src/lib/api.ts`（计划 626 负责 F48 剩余部分：过期描述与死封装）。
- `pkg/architecture/**`、`pkg/memory/store.go` 等其它记忆子系统文件、`plans/` 其它计划文件。

## Git workflow

在派发方提供的 worktree（形如 `.worktrees/<name>`）内工作，不要自己创建 worktree。按逻辑单元提交（Conventional Commits，例如 `fix(memory): route absolute mount paths and keep backend list/search/note contracts`），提交用 `git commit -s`（DCO）并带 footer `Executed-by: <你的 UI footer 模型显示名>@<effort>`（必须能通过 `scripts/check-commit-message.sh` 与 `Executed-by` 格式规则）。**永不 push、永不 merge 到用户分支**。若派发简报要求留工作区不提交则按简报执行。

## Steps

### Step 0: 核实基线与漂移检查（不改代码）

在 worktree 根执行：

```bash
git status --porcelain -- pkg/memory/backend.go pkg/memory/backend_test.go
grep -c '^func (b Backend) route(path \*string)' pkg/memory/backend.go
grep -c '^func (b Backend) List(request ListRequest)' pkg/memory/backend.go
grep -c '^func (b Backend) list(request ListRequest)' pkg/memory/backend.go
grep -c '^func (b Backend) search(request SearchRequest)' pkg/memory/backend.go
grep -c '^func (b Backend) addAdHocNote(' pkg/memory/backend.go
grep -c '^func lineStart(' pkg/memory/backend.go
grep -c 'already exists' pkg/memory/backend.go
grep -c 'still searches — by exact substring alone, in path order' pkg/memory/backend.go
grep -c '^func displayPath(' pkg/memory/backend.go
grep -c 'var entries \[\]Entry' pkg/memory/backend.go
grep -c 'var matches \[\]SearchMatch' pkg/memory/backend.go
grep -c 'An absolute path inside either base path also resolves.' pkg/memory/instruction.go
grep -c '^func Test' pkg/memory/backend_test.go
grep -c '^func TestSearchWindowStopsAtTheSidesOfTheMatch' pkg/memory/backend_test.go
grep -c 'duplicate note accepted' pkg/memory/backend_test.go
grep -rn 'AddAdHocNote(memory.AdHocNoteScopeGlobal' pkg/migrate/*.go | grep -v _test | wc -l
grep -rnE '^func (TestScopedBackendRoutesAbsoluteMountPaths|TestScopelessBackendRoutesAbsoluteMountPaths|TestListPagesSyntheticGlobalMountWithinMaxResults|TestSearchScopeMatchesCallerCaseOnCaseInsensitiveVolumes|TestAdHocNoteSameNameCollisionTakesNextSuffix|TestAdHocNoteIdenticalCollisionReturnsAlreadyExists|TestAdHocNoteCollisionLimitReturnsError|TestReadRejectsTheLineAfterATrailingNewline|TestEmptyListAndSearchEncodeAsEmptyArrays)\(' pkg/ | wc -l
```

在基线 `7d193fea` 实跑过的期望输出（按上面顺序）：
- `git status --porcelain -- pkg/memory/backend.go pkg/memory/backend_test.go` → 无输出（干净）。
- `1`（route）/ `1`（List）/ `1`（list）/ `1`（search）/ `1`（addAdHocNote）/ `1`（lineStart）/ `1`（`already exists`）/ `1`（过期注释）/ `1`（displayPath）/ `1`（`var entries []Entry`）/ `2`（`var matches []SearchMatch`：`:584` 的 `search` 与 `:855` 的 `searchFile` 各一，**切勿改 `:855`**）/ `1`（instruction 绝对路径承诺）/ `16`（`^func Test`）/ `1`（末尾测试锚）/ `1`（`duplicate note accepted`）/ `5`（migrate 全局指令导入器）/ `0`（9 个新测试名全仓无重名）。
- 再核对 `pkg/memory/backend.go` 的 `route`、`Backend.List`、`list` 分页段、`Read` 外层、`search` 的 `scope`/`matches` 段、`AddAdHocNote`/`addAdHocNote`、`displayPath`、`lineStart` 与 `Current state` 摘录一致（内容不符 → STOP 1）。

### Step 1: 新增回归测试并修正旧断言（此步不改生产代码，必须先红）

三个 EDIT 块，均只改 `pkg/memory/backend_test.go`：

**块 1** —— 给测试文件 import 块加 `encoding/json`（空切片 JSON 断言）与 `errors`（`errors.Is(err, ErrNotFound)`）：

<!-- EDIT pkg/memory/backend_test.go -->
Find:
```go
import (
	"fmt"
	"os"
```
Replace:
```go
import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
```

**块 2** —— 把既有 `TestAddAdHocNoteCreatesOnlyNewValidatedFile` 里钉住旧「重复即报错」的断言改为新契约（这是**修正缺陷断言**，不是放宽：同名不同正文现在必须避让到 `-2` 且绝不覆盖原文件；同内容幂等报错由块 3 的新测试另钉）：

<!-- EDIT pkg/memory/backend_test.go -->
Find:
```go
	if _, err := backend.AddAdHocNote(AdHocNoteScopeProject, filename, "replacement"); err == nil {
		t.Fatal("duplicate note accepted")
	}
```
Replace:
```go
	// A colliding name with a different body never overwrites the file
	// already there: it takes the next -N suffix instead
	// (TestAdHocNoteSameNameCollisionTakesNextSuffix).
	replacement, err := backend.AddAdHocNote(AdHocNoteScopeProject, filename, "replacement")
	if err != nil {
		t.Fatal(err)
	}
	if want := AdHocNotesDir + "/2026-05-26T13-42-08-review-style-2.md"; replacement != want {
		t.Fatalf("colliding note path = %q, want %q", replacement, want)
	}
	if kept, err := os.ReadFile(path); err != nil || string(kept) != "Keep review comments concise." {
		t.Fatalf("original note = %q, err = %v", kept, err)
	}
```

**块 3** —— 在 `backend_test.go` 末尾追加 9 个新测试（`Find` 锚在最后一条既有测试 `TestSearchWindowStopsAtTheSidesOfTheMatch` 的结尾，全文唯一）。逐个覆盖：F08 scoped / scope-less 绝对路径路由；F19 分页；F20 大小写不敏感卷 scope；F21 不同正文后缀（含 80 字节 slug 收缩）、同内容幂等报错、撞名上限；F48 尾换行幻影行、空切片 JSON：

<!-- EDIT pkg/memory/backend_test.go -->
Find:
```go
	if want := match.MatchLineNumber - searchContextLines; match.ContentStartLineNumber != want {
		t.Fatalf("content starts at line %d, want %d", match.ContentStartLineNumber, want)
	}
}
```
Replace:
```go
	if want := match.MatchLineNumber - searchContextLines; match.ContentStartLineNumber != want {
		t.Fatalf("content starts at line %d, want %d", match.ContentStartLineNumber, want)
	}
}

// The memory instructions tell the model an absolute path inside either base
// path resolves, so a path copied verbatim out of the layout has to land on
// the mounted global root instead of being refused as outside the primary
// root.
func TestScopedBackendRoutesAbsoluteMountPaths(t *testing.T) {
	projectRoot := filepath.Join(t.TempDir(), "project")
	globalRoot := filepath.Join(t.TempDir(), "global")
	for _, dir := range []string{
		projectRoot,
		filepath.Join(globalRoot, "extensions", "ad_hoc", "notes"),
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(projectRoot, "MEMORY.md"), []byte(padded("project needle\n")), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(globalRoot, "MEMORY.md"), []byte(padded("global needle\n")), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(globalRoot, "extensions", "ad_hoc", "notes", "g.md"), []byte(padded("global note needle\n")), 0o644); err != nil {
		t.Fatal(err)
	}
	backend := NewScoped(projectRoot, globalRoot).WithSearchIndex(testSearchIndexDB(t))

	read, err := backend.Read(ReadRequest{Path: filepath.Join(globalRoot, "MEMORY.md"), LineOffset: 1})
	if err != nil {
		t.Fatalf("read by absolute global path: %v", err)
	}
	if !strings.HasPrefix(read.Content, "global needle\n") || read.Path != "global/MEMORY.md" {
		t.Fatalf("absolute global read = %#v", read)
	}
	relativeRead, err := backend.Read(ReadRequest{Path: "global/MEMORY.md", LineOffset: 1})
	if err != nil || relativeRead.Path != read.Path || relativeRead.Content != read.Content {
		t.Fatalf("relative global read = %#v, err = %v", relativeRead, err)
	}
	projectRead, err := backend.Read(ReadRequest{Path: filepath.Join(projectRoot, "MEMORY.md"), LineOffset: 1})
	if err != nil || !strings.HasPrefix(projectRead.Content, "project needle\n") {
		t.Fatalf("absolute project read = %#v, err = %v", projectRead, err)
	}

	listed, err := backend.List(ListRequest{Path: &globalRoot, MaxResults: 10})
	if err != nil {
		t.Fatalf("list by absolute global root: %v", err)
	}
	if len(listed.Entries) != 2 || listed.Entries[0].Path != "global/MEMORY.md" || listed.Entries[1].Path != "global/extensions" {
		t.Fatalf("absolute global listing = %#v", listed.Entries)
	}
	subdir := filepath.Join(globalRoot, "extensions")
	sub, err := backend.List(ListRequest{Path: &subdir, MaxResults: 10})
	if err != nil {
		t.Fatalf("list by absolute global subdirectory: %v", err)
	}
	if len(sub.Entries) != 1 || sub.Entries[0].Path != "global/extensions/ad_hoc" {
		t.Fatalf("absolute global subdirectory listing = %#v", sub.Entries)
	}

	absGlobalFile := filepath.Join(globalRoot, "MEMORY.md")
	byFile, err := backend.Search(SearchRequest{Queries: []string{"needle"}, Path: &absGlobalFile, TopK: 10})
	if err != nil {
		t.Fatalf("search by absolute global file: %v", err)
	}
	if len(byFile.Matches) != 1 || byFile.Matches[0].Path != "global/MEMORY.md" {
		t.Fatalf("absolute global file search = %#v", byFile.Matches)
	}
	byRoot, err := backend.Search(SearchRequest{Queries: []string{"needle"}, Path: &globalRoot, TopK: 10})
	if err != nil {
		t.Fatalf("search by absolute global root: %v", err)
	}
	foundPaths := make([]string, 0, len(byRoot.Matches))
	for _, match := range byRoot.Matches {
		foundPaths = append(foundPaths, match.Path)
	}
	sort.Strings(foundPaths)
	if strings.Join(foundPaths, ",") != "global/MEMORY.md,global/extensions/ad_hoc/notes/g.md" {
		t.Fatalf("absolute global root search = %v", foundPaths)
	}

	elsewhere := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.MkdirAll(elsewhere, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(elsewhere, "MEMORY.md"), []byte("secret\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := backend.Read(ReadRequest{Path: filepath.Join(elsewhere, "MEMORY.md"), LineOffset: 1}); err == nil {
		t.Fatal("absolute path outside every root accepted")
	}
}

func TestScopelessBackendRoutesAbsoluteMountPaths(t *testing.T) {
	globalRoot := filepath.Join(t.TempDir(), "global")
	if err := os.MkdirAll(globalRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(globalRoot, "MEMORY.md"), []byte(padded("global needle\n")), 0o644); err != nil {
		t.Fatal(err)
	}
	backend := NewScoped("", globalRoot).WithSearchIndex(testSearchIndexDB(t))
	absGlobal := filepath.Join(globalRoot, "MEMORY.md")
	read, err := backend.Read(ReadRequest{Path: absGlobal, LineOffset: 1})
	if err != nil {
		t.Fatalf("scope-less read by absolute global path: %v", err)
	}
	if !strings.HasPrefix(read.Content, "global needle\n") || read.Path != "global/MEMORY.md" {
		t.Fatalf("scope-less absolute global read = %#v", read)
	}
	listed, err := backend.List(ListRequest{Path: &globalRoot, MaxResults: 10})
	if err != nil {
		t.Fatalf("scope-less list by absolute global root: %v", err)
	}
	if len(listed.Entries) != 1 || listed.Entries[0].Path != "global/MEMORY.md" {
		t.Fatalf("scope-less absolute global listing = %#v", listed.Entries)
	}
	searched, err := backend.Search(SearchRequest{Queries: []string{"needle"}, Path: &absGlobal, TopK: 10})
	if err != nil {
		t.Fatalf("scope-less search by absolute global path: %v", err)
	}
	if len(searched.Matches) != 1 || searched.Matches[0].Path != "global/MEMORY.md" {
		t.Fatalf("scope-less absolute global search = %#v", searched.Matches)
	}
	if _, err := backend.Read(ReadRequest{Path: filepath.Join(t.TempDir(), "elsewhere.md"), LineOffset: 1}); err == nil {
		t.Fatal("absolute path outside every root accepted")
	}
	if _, err := backend.List(ListRequest{MaxResults: 10}); err == nil {
		t.Fatal("scope-less backend listed a primary root")
	}
}

// The global mount is a directory of the primary root, so it belongs to the
// root's own listing inside max_results and the cursor's pages, not stitched
// on after a page was cut where it exceeds max_results and repeats on every
// page.
func TestListPagesSyntheticGlobalMountWithinMaxResults(t *testing.T) {
	projectRoot := filepath.Join(t.TempDir(), "project")
	globalRoot := filepath.Join(t.TempDir(), "global")
	if err := os.MkdirAll(filepath.Join(projectRoot, "extensions", "ad_hoc", "notes"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(globalRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectRoot, "MEMORY.md"), []byte("project\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(globalRoot, "MEMORY.md"), []byte("global\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	backend := NewScoped(projectRoot, globalRoot)

	collected := make([]string, 0, 3)
	cursor := ""
	pages := 0
	for {
		var cursorPtr *string
		if cursor != "" {
			cursorPtr = &cursor
		}
		page, err := backend.List(ListRequest{Cursor: cursorPtr, MaxResults: 1})
		if err != nil {
			t.Fatalf("page %d: %v", pages+1, err)
		}
		if len(page.Entries) > 1 {
			t.Fatalf("page %d returned %d entries for max_results 1: %#v", pages+1, len(page.Entries), page.Entries)
		}
		for _, entry := range page.Entries {
			collected = append(collected, entry.Path)
		}
		pages++
		if page.NextCursor == nil {
			if page.Truncated {
				t.Fatalf("last page truncated without a next cursor: %#v", page)
			}
			break
		}
		if !page.Truncated {
			t.Fatalf("page %d has a next cursor but is not truncated: %#v", pages, page)
		}
		if pages > 5 {
			t.Fatalf("pages did not end: %v", collected)
		}
		cursor = *page.NextCursor
	}
	want := "MEMORY.md,extensions,global"
	if strings.Join(collected, ",") != want {
		t.Fatalf("paged entries = %v, want %s", collected, want)
	}
	extensions := "extensions"
	sub, err := backend.List(ListRequest{Path: &extensions, MaxResults: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(sub.Entries) != 1 || sub.Entries[0].Path != "extensions/ad_hoc" {
		t.Fatalf("subdirectory listing = %#v", sub.Entries)
	}
}

// On a case-insensitive filesystem resolve finds a file in whatever case the
// caller spelled it, while the walk reports the on-disk spelling; a scope
// built from the caller's spelling used to filter every match out and answer
// with an empty result instead of the file.
func TestSearchScopeMatchesCallerCaseOnCaseInsensitiveVolumes(t *testing.T) {
	root := filepath.Join(t.TempDir(), "memories")
	if err := os.MkdirAll(filepath.Join(root, "extensions", "ad_hoc", "notes"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "MEMORY.md"), []byte(padded("needle in memory\n")), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "extensions", "ad_hoc", "notes", "note.md"), []byte(padded("note needle\n")), 0o644); err != nil {
		t.Fatal(err)
	}
	_, caseErr := os.Stat(filepath.Join(root, "memory.md"))
	caseInsensitive := caseErr == nil
	backend := New(root).WithSearchIndex(testSearchIndexDB(t))

	exact, err := backend.Search(SearchRequest{Queries: []string{"needle"}, Path: strPtr("MEMORY.md"), TopK: 10})
	if err != nil || len(exact.Matches) != 1 || exact.Matches[0].Path != "MEMORY.md" {
		t.Fatalf("exact path search = %#v, err = %v", exact.Matches, err)
	}
	lowerFile := "memory.md"
	if !caseInsensitive {
		if _, err := backend.Search(SearchRequest{Queries: []string{"needle"}, Path: &lowerFile, TopK: 10}); !errors.Is(err, ErrNotFound) {
			t.Fatalf("wrong-case path on a case-sensitive volume: err = %v, want ErrNotFound", err)
		}
		return
	}
	found, err := backend.Search(SearchRequest{Queries: []string{"needle"}, Path: &lowerFile, TopK: 10})
	if err != nil {
		t.Fatalf("wrong-case file path search: %v", err)
	}
	if len(found.Matches) != 1 || found.Matches[0].Path != "MEMORY.md" {
		t.Fatalf("wrong-case file path search = %#v", found.Matches)
	}
	lowerDir := "EXTENSIONS/AD_HOC/NOTES/NOTE.MD"
	inDir, err := backend.Search(SearchRequest{Queries: []string{"needle"}, Path: &lowerDir, TopK: 10})
	if err != nil {
		t.Fatalf("wrong-case nested path search: %v", err)
	}
	if len(inDir.Matches) != 1 || inDir.Matches[0].Path != "extensions/ad_hoc/notes/note.md" {
		t.Fatalf("wrong-case nested path search = %#v", inDir.Matches)
	}
}

// Two different notes written in the same second under the same slug used to
// collide on O_EXCL and lose the second one with an error. The store's own
// note names already take a -2, -3, ... suffix; a different note takes the
// same suffix and never overwrites the file already there.
func TestAdHocNoteSameNameCollisionTakesNextSuffix(t *testing.T) {
	root := filepath.Join(t.TempDir(), "memories")
	backend := New(root)
	filename := "2026-05-26T13-42-08-review-style.md"
	first, err := backend.AddAdHocNote(AdHocNoteScopeProject, filename, "first body")
	if err != nil {
		t.Fatal(err)
	}
	if first != AdHocNotesDir+"/"+filename {
		t.Fatalf("first path = %q", first)
	}
	second, err := backend.AddAdHocNote(AdHocNoteScopeProject, filename, "second body")
	if err != nil {
		t.Fatal(err)
	}
	secondName := "2026-05-26T13-42-08-review-style-2.md"
	if second != AdHocNotesDir+"/"+secondName {
		t.Fatalf("second path = %q, want %q", second, AdHocNotesDir+"/"+secondName)
	}
	third, err := backend.AddAdHocNote(AdHocNoteScopeProject, filename, "third body")
	if err != nil {
		t.Fatal(err)
	}
	thirdName := "2026-05-26T13-42-08-review-style-3.md"
	if third != AdHocNotesDir+"/"+thirdName {
		t.Fatalf("third path = %q, want %q", third, AdHocNotesDir+"/"+thirdName)
	}
	for name, want := range map[string]string{filename: "first body", secondName: "second body", thirdName: "third body"} {
		content, err := os.ReadFile(filepath.Join(root, "extensions", "ad_hoc", "notes", name))
		if err != nil {
			t.Fatal(err)
		}
		if string(content) != want {
			t.Fatalf("%s content = %q, want %q", name, content, want)
		}
	}
	longSlug := strings.Repeat("a", 77) + "-bc"
	longName := "2026-05-26T13-42-08-" + longSlug + ".md"
	longBackend := New(filepath.Join(t.TempDir(), "memories"))
	if _, err := longBackend.AddAdHocNote(AdHocNoteScopeProject, longName, "long first"); err != nil {
		t.Fatal(err)
	}
	longSecond, err := longBackend.AddAdHocNote(AdHocNoteScopeProject, longName, "long second")
	if err != nil {
		t.Fatal(err)
	}
	wantLong := AdHocNotesDir + "/2026-05-26T13-42-08-" + strings.Repeat("a", 77) + "-2.md"
	if longSecond != wantLong {
		t.Fatalf("long slug second path = %q, want %q", longSecond, wantLong)
	}
}

// The same note written again under the same name is a retry, not a second
// note: the store keeps the refusal it always gave, so a re-imported note is
// skipped instead of landing as another copy, and the file on disk is the one
// that was already there.
func TestAdHocNoteIdenticalCollisionReturnsAlreadyExists(t *testing.T) {
	root := filepath.Join(t.TempDir(), "memories")
	backend := New(root)
	filename := "2026-05-26T13-42-08-review-style.md"
	first, err := backend.AddAdHocNote(AdHocNoteScopeProject, filename, "same body")
	if err != nil {
		t.Fatal(err)
	}
	if first != AdHocNotesDir+"/"+filename {
		t.Fatalf("first path = %q", first)
	}
	_, err = backend.AddAdHocNote(AdHocNoteScopeProject, filename, "same body")
	if want := "ad-hoc note '" + filename + "' already exists"; err == nil || err.Error() != want {
		t.Fatalf("identical note error = %v, want %q", err, want)
	}
	entries, err := os.ReadDir(filepath.Join(root, "extensions", "ad_hoc", "notes"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != filename {
		t.Fatalf("notes on disk = %v, want only %s", entries, filename)
	}
	// The same rule holds once the name has moved to -2: a retry of the
	// second note is refused there too rather than taking a -3.
	second, err := backend.AddAdHocNote(AdHocNoteScopeProject, filename, "different body")
	if err != nil {
		t.Fatal(err)
	}
	secondName := "2026-05-26T13-42-08-review-style-2.md"
	if second != AdHocNotesDir+"/"+secondName {
		t.Fatalf("second path = %q, want %q", second, AdHocNotesDir+"/"+secondName)
	}
	_, err = backend.AddAdHocNote(AdHocNoteScopeProject, filename, "different body")
	if want := "ad-hoc note '" + secondName + "' already exists"; err == nil || err.Error() != want {
		t.Fatalf("-2 identical note error = %v, want %q", err, want)
	}
	entries, err = os.ReadDir(filepath.Join(root, "extensions", "ad_hoc", "notes"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("notes on disk = %d, want 2", len(entries))
	}
}

// A directory where every suffixed name is taken still fails with an error
// instead of looping forever, and the note is never overwritten.
func TestAdHocNoteCollisionLimitReturnsError(t *testing.T) {
	root := filepath.Join(t.TempDir(), "memories")
	backend := New(root)
	filename := "2026-05-26T13-42-08-review-style.md"
	seen := make(map[string]bool)
	for attempt := 1; attempt <= 100; attempt++ {
		path, err := backend.AddAdHocNote(AdHocNoteScopeProject, filename, fmt.Sprintf("body %d", attempt))
		if err != nil {
			t.Fatalf("attempt %d: %v", attempt, err)
		}
		if seen[path] {
			t.Fatalf("attempt %d reused path %q", attempt, path)
		}
		seen[path] = true
	}
	_, err := backend.AddAdHocNote(AdHocNoteScopeProject, filename, "over the limit")
	if err == nil {
		t.Fatal("a name past the collision limit was accepted")
	}
	if !strings.Contains(err.Error(), "ad-hoc note") {
		t.Fatalf("collision limit error = %v", err)
	}
	entries, err := os.ReadDir(filepath.Join(root, "extensions", "ad_hoc", "notes"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 100 {
		t.Fatalf("notes on disk = %d, want 100", len(entries))
	}
	tenth, err := os.ReadFile(filepath.Join(root, "extensions", "ad_hoc", "notes", "2026-05-26T13-42-08-review-style-10.md"))
	if err != nil {
		t.Fatal(err)
	}
	if string(tenth) != "body 10" {
		t.Fatalf("tenth note content = %q", tenth)
	}
}

// A trailing newline ends the last line rather than starting an empty one:
// reading the line after it must fail like any other out-of-range offset
// instead of returning an empty body that claims the file has that line.
func TestReadRejectsTheLineAfterATrailingNewline(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "MEMORY.md"), []byte("only-line\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	backend := New(root)
	first, err := backend.Read(ReadRequest{Path: "MEMORY.md", LineOffset: 1})
	if err != nil {
		t.Fatal(err)
	}
	if first.Content != "only-line\n" || first.Truncated {
		t.Fatalf("first line = %#v", first)
	}
	if _, err := backend.Read(ReadRequest{Path: "MEMORY.md", LineOffset: 2}); err == nil ||
		!strings.Contains(err.Error(), "line_offset exceeds file length") {
		t.Fatalf("line after the trailing newline: err = %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "MEMORY.md"), []byte("first\nsecond\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	last, err := backend.Read(ReadRequest{Path: "MEMORY.md", LineOffset: 2})
	if err != nil {
		t.Fatal(err)
	}
	if last.Content != "second\n" {
		t.Fatalf("last line = %#v", last)
	}
	if _, err := backend.Read(ReadRequest{Path: "MEMORY.md", LineOffset: 3}); err == nil ||
		!strings.Contains(err.Error(), "line_offset exceeds file length") {
		t.Fatalf("line past the last line: err = %v", err)
	}
}

// An empty result set is an empty JSON array, not null: a client told matches
// is null has to special-case a missing list where [] reads as what it is,
// "nothing matched".
func TestEmptyListAndSearchEncodeAsEmptyArrays(t *testing.T) {
	backend := New(t.TempDir()).WithSearchIndex(testSearchIndexDB(t))
	listed, err := backend.List(ListRequest{MaxResults: 10})
	if err != nil {
		t.Fatal(err)
	}
	encodedList, err := json.Marshal(listed)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encodedList), `"entries":[]`) {
		t.Fatalf("empty list encoded = %s, want entries as []", encodedList)
	}
	searched, err := backend.Search(SearchRequest{Queries: []string{"needle"}, TopK: 10})
	if err != nil {
		t.Fatal(err)
	}
	encodedSearch, err := json.Marshal(searched)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encodedSearch), `"matches":[]`) {
		t.Fatalf("empty search encoded = %s, want matches as []", encodedSearch)
	}
}
```

**本步结束后累计补丁块数 = 3**（`K_red = 3`；作者已用 `replay.py --upto-block 3` 实跑证红，见文末评审记录）。

**Verify（预期红，非编译红）**：跑 `Commands you will need` 代码块第 2 条（命令逐字如下）：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory -run '^TestScopedBackendRoutesAbsoluteMountPaths$|^TestScopelessBackendRoutesAbsoluteMountPaths$|^TestListPagesSyntheticGlobalMountWithinMaxResults$|^TestSearchScopeMatchesCallerCaseOnCaseInsensitiveVolumes$|^TestAdHocNoteSameNameCollisionTakesNextSuffix$|^TestAdHocNoteIdenticalCollisionReturnsAlreadyExists$|^TestAdHocNoteCollisionLimitReturnsError$|^TestReadRejectsTheLineAfterATrailingNewline$|^TestEmptyListAndSearchEncodeAsEmptyArrays$|^TestAddAdHocNoteCreatesOnlyNewValidatedFile$' -count=1 -v > /tmp/plan609_red.log 2>&1; echo "exit=$?"; grep -c '^--- FAIL:' /tmp/plan609_red.log; grep -c '^--- PASS:' /tmp/plan609_red.log; grep -c 'no tests to run' /tmp/plan609_red.log
```

预期：`exit=1`；`grep -c '^--- FAIL:'` → `10`；`grep -c '^--- PASS:'` → `0`；`no tests to run` → `0`；日志里 10 行失败为（关键断言原文）：
- `--- FAIL: TestAddAdHocNoteCreatesOnlyNewValidatedFile`，`backend_test.go:151: ad-hoc note '2026-05-26T13-42-08-review-style.md' already exists`；
- `--- FAIL: TestScopedBackendRoutesAbsoluteMountPaths`，`read by absolute global path: path '.../global/MEMORY.md' must stay within the memories root`；
- `--- FAIL: TestScopelessBackendRoutesAbsoluteMountPaths`，`scope-less read by absolute global path: memory root is empty`；
- `--- FAIL: TestListPagesSyntheticGlobalMountWithinMaxResults`，`page 1 returned 2 entries for max_results 1: ...`；
- `--- FAIL: TestSearchScopeMatchesCallerCaseOnCaseInsensitiveVolumes`，`wrong-case file path search = []memory.SearchMatch(nil)`（大小写不敏感卷；Linux 大小写敏感卷上这条走分支、修复前就会 PASS，属回归腿）；
- `--- FAIL: TestAdHocNoteSameNameCollisionTakesNextSuffix`，`ad-hoc note '2026-05-26T13-42-08-review-style.md' already exists`；
- `--- FAIL: TestAdHocNoteIdenticalCollisionReturnsAlreadyExists`，`ad-hoc note '2026-05-26T13-42-08-review-style.md' already exists`（失败在「different body」建 `-2` 的那一步）；
- `--- FAIL: TestAdHocNoteCollisionLimitReturnsError`，`attempt 2: ad-hoc note '...' already exists`；
- `--- FAIL: TestReadRejectsTheLineAfterATrailingNewline`，`line after the trailing newline: err = <nil>`；
- `--- FAIL: TestEmptyListAndSearchEncodeAsEmptyArrays`，`empty list encoded = {"path":null,"entries":null,...}, want entries as []`。

若出现 `build failed` / `[no tests to run]` 或 FAIL 数量不是 10 → STOP 5/7。

### Step 2: F08 —— `route` 认 mount 根内的绝对路径（并同步三处路由文档注释）

三个 EDIT 块，只改 `pkg/memory/backend.go`。

**块 4** —— `route` 的文档注释与函数体：在现有 mount 循环内，相对前缀匹配之后，增加「绝对路径落在该 mount 根内」分支（`filepath.FromSlash` 让 Windows 反斜杠/盘符路径同样成立；`rootRelative` 拒绝逃出 mount 根的 `..` 或落在别的根；相对前缀 `global` / `global/...` 的既有匹配逻辑不受影响）：

<!-- EDIT pkg/memory/backend.go -->
Find:
```go
// route resolves which physical root a request path belongs to. A path equal
// to a mount's prefix, or prefixed with "<prefix>/", routes to that mount with
// the prefix stripped; everything else — including a nil or blank path, which
// means "the root itself" — stays on the primary root. mounted is false for
// the primary-root case, which callers use to know a response path needs no
// prefix stitched back on.
func (b Backend) route(path *string) (target Backend, routed *string, prefix string, mounted bool) {
	if path == nil {
		return b, path, "", false
	}
	trimmed := strings.TrimSpace(*path)
	for _, m := range b.mounts {
		if trimmed == m.prefix {
			sub := ""
			return b.mountBackend(m.root), &sub, m.prefix, true
		}
		if rest, ok := strings.CutPrefix(trimmed, m.prefix+"/"); ok {
			return b.mountBackend(m.root), &rest, m.prefix, true
		}
	}
	return b, path, "", false
}
```
Replace:
```go
// route resolves which physical root a request path belongs to. A path equal
// to a mount's prefix, or prefixed with "<prefix>/", routes to that mount with
// the prefix stripped; so does an absolute path naming the mount's own root or
// anything under it, which the memory instructions allow the model to copy out
// of the layout verbatim. Everything else — including a nil or blank path,
// which means "the root itself" — stays on the primary root. mounted is false
// for the primary-root case, which callers use to know a response path needs
// no prefix stitched back on.
func (b Backend) route(path *string) (target Backend, routed *string, prefix string, mounted bool) {
	if path == nil {
		return b, path, "", false
	}
	trimmed := strings.TrimSpace(*path)
	for _, m := range b.mounts {
		if trimmed == m.prefix {
			sub := ""
			return b.mountBackend(m.root), &sub, m.prefix, true
		}
		if rest, ok := strings.CutPrefix(trimmed, m.prefix+"/"); ok {
			return b.mountBackend(m.root), &rest, m.prefix, true
		}
		if filepath.IsAbs(filepath.FromSlash(trimmed)) {
			if rel, ok := rootRelative(m.root, filepath.FromSlash(trimmed)); ok {
				return b.mountBackend(m.root), &rel, m.prefix, true
			}
		}
	}
	return b, path, "", false
}
```

**块 5** —— `Backend.Read` 文档注释（补上绝对路径路由；`Read` 函数体不改——`mounted` 时 `response.Path = joinDisplay(prefix, response.Path)` 已把绝对路径归一为 `global/...`）：

<!-- EDIT pkg/memory/backend.go -->
Find:
```go
// Read routes to the primary root or, for a "global"-prefixed path, to the
// global mount.
func (b Backend) Read(request ReadRequest) (ReadResponse, error) {
```
Replace:
```go
// Read routes to the primary root or, for a "global"-prefixed path or an
// absolute path inside the global mount root, to the global mount.
func (b Backend) Read(request ReadRequest) (ReadResponse, error) {
```

**块 6** —— `Backend.Search` 文档注释（同上；`Search` 函数体不改）：

<!-- EDIT pkg/memory/backend.go -->
Find:
```go
// Search routes to the primary root or, for a "global"-prefixed path, to the
// global mount. An omitted path searches only the primary root: reaching the
// global scope always requires the explicit "global" (or "global/...") path,
// so a broad, unscoped search never silently pulls another scope's content
// into the results.
```
Replace:
```go
// Search routes to the primary root or, for a "global"-prefixed path or an
// absolute path inside the global mount root, to the global mount. An omitted
// path searches only the primary root: reaching the global scope always
// requires the explicit "global" (or "global/...") path, so a broad, unscoped
// search never silently pulls another scope's content into the results.
```

**本步结束后累计补丁块数 = 6**。

**Verify**：`gofmt -l pkg/memory` 无输出；跑 `-run '^TestScopedBackendRoutesAbsoluteMountPaths$|^TestScopelessBackendRoutesAbsoluteMountPaths$|^TestScopedBackendReadsListsAndSearchesTheGlobalMount$' -count=1 -v` → `exit=0`，`--- PASS:` 恰 3 行、`no tests to run` 0 行。

### Step 3: F19 —— `global` 目录项并入 `list` 的分页之前

两个 EDIT 块，只改 `pkg/memory/backend.go`。

**块 7** —— 删掉 `Backend.List` 外层分页后的 `else if ... append` 块并更新注释（`mounted` 分支的 `joinDisplay` 保留）：

<!-- EDIT pkg/memory/backend.go -->
Find:
```go
// List routes to the primary root or, for a "global"-prefixed path, to the
// global mount. Listing the primary root itself (path nil or blank) appends a
// synthetic "global" directory entry when a mount is configured, so the model
// can discover the cross-project scope by listing rather than only from the
// prose that describes it.
func (b Backend) List(request ListRequest) (ListResponse, error) {
	original := request.Path
	target, routed, prefix, mounted := b.route(request.Path)
	request.Path = routed
	response, err := target.list(request)
	if err != nil {
		return ListResponse{}, err
	}
	if mounted {
		for i := range response.Entries {
			response.Entries[i].Path = joinDisplay(prefix, response.Entries[i].Path)
		}
	} else if len(b.mounts) > 0 && (original == nil || strings.TrimSpace(*original) == "") {
		for _, m := range b.mounts {
			response.Entries = append(response.Entries, Entry{Path: m.prefix, EntryType: EntryDirectory})
		}
		sort.Slice(response.Entries, func(i, j int) bool { return response.Entries[i].Path < response.Entries[j].Path })
	}
	response.Path = original
	return response, nil
}
```
Replace:
```go
// List routes to the primary root or, for a "global"-prefixed path or an
// absolute path inside the global mount root, to the global mount. Listing
// the primary root itself includes a synthetic "global" directory entry when
// a mount is configured, so the model can discover the cross-project scope by
// listing rather than only from the prose that describes it. The entry takes
// its place in the listing before the cursor pages it, so a page never carries
// more than max_results entries and the entry appears on exactly one page.
func (b Backend) List(request ListRequest) (ListResponse, error) {
	original := request.Path
	target, routed, prefix, mounted := b.route(request.Path)
	request.Path = routed
	response, err := target.list(request)
	if err != nil {
		return ListResponse{}, err
	}
	if mounted {
		for i := range response.Entries {
			response.Entries[i].Path = joinDisplay(prefix, response.Entries[i].Path)
		}
	}
	response.Path = original
	return response, nil
}
```

**块 8** —— 在 `list` 的目录 `entries` 排序之后、游标 `startIndex` 检查之前，把 `b.mounts` 的目录项并入 `entries` 再排序（只在列 `b.Root` 本身时；`mountBackend` 的 `mounts` 为 nil，mounted 时天然不重复）：

<!-- EDIT pkg/memory/backend.go -->
Find:
```go
		sort.Slice(entries, func(i, j int) bool { return entries[i].Path < entries[j].Path })
	}
	if startIndex > len(entries) {
```
Replace:
```go
		sort.Slice(entries, func(i, j int) bool { return entries[i].Path < entries[j].Path })
	}
	// A mount is a directory of the primary root even though its files live
	// elsewhere on disk, so listing the root itself has to offer it. It joins
	// the entries here rather than after the page is cut, or it would slip
	// past max_results and be repeated on every page.
	if path == b.Root && len(b.mounts) > 0 {
		for _, m := range b.mounts {
			entries = append(entries, Entry{Path: m.prefix, EntryType: EntryDirectory})
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].Path < entries[j].Path })
	}
	if startIndex > len(entries) {
```

**本步结束后累计补丁块数 = 8**。

**Verify**：`gofmt -l pkg/memory` 无输出；跑 `-run '^TestListPagesSyntheticGlobalMountWithinMaxResults$|^TestScopedBackendReadsListsAndSearchesTheGlobalMount$|^TestBlankCursorStartsAtTheFirstPage$' -count=1 -v` → `exit=0`，`--- PASS:` 恰 3 行、`no tests to run` 0 行。

### Step 4: F20 —— `search` 的 `scope` 用磁盘真实拼写

两个 EDIT 块，只改 `pkg/memory/backend.go`。

**块 9** —— `search` 的 `scope` 改用 `canonicalMemoryPath(b.Root, start)`（只改这一行调用与注释；`resolve`、`WalkDir`、`withinScope`、`searchFile` 均不动）：

<!-- EDIT pkg/memory/backend.go -->
Find:
```go
	scope := displayPath(b.Root, start)
	var files []indexedFile
```
Replace:
```go
	// The walk below reports each file under its on-disk spelling, so the
	// scope has to be spelled the same way: on a case-insensitive filesystem a
	// caller's "memory.md" resolves to "MEMORY.md", and a scope built from the
	// caller's spelling would filter every match out.
	scope := displayPath(b.Root, canonicalMemoryPath(b.Root, start))
	var files []indexedFile
```

**块 10** —— 在 `displayPath` 之后新增不导出的小 helper `canonicalMemoryPath`（逐段 `os.ReadDir` 精确匹配优先、找不到再 `strings.EqualFold` 候选；任何一步失败退回原 `start`；Linux 大小写敏感卷上精确匹配必中，行为不变）：

<!-- EDIT pkg/memory/backend.go -->
Find:
```go
func displayPath(root, path string) string {
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == "." {
		return ""
	}
	return filepath.ToSlash(rel)
}
```
Replace:
```go
func displayPath(root, path string) string {
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == "." {
		return ""
	}
	return filepath.ToSlash(rel)
}

// canonicalMemoryPath replaces every component of path below root with the
// spelling its directory entry has on disk. On a case-insensitive filesystem
// (macOS, Windows) resolve finds a file in whatever case the caller spelled
// it, while the walk reports the on-disk spelling: a search scope built from
// the caller's spelling would then match nothing at all. A component with no
// entry of its own leaves the path as the caller spelled it.
func canonicalMemoryPath(root, path string) string {
	rel := displayPath(root, path)
	if rel == "" {
		return path
	}
	current := filepath.Clean(root)
	for _, segment := range strings.Split(rel, "/") {
		entries, err := os.ReadDir(current)
		if err != nil {
			return path
		}
		actual := ""
		for _, entry := range entries {
			if entry.Name() == segment {
				actual = segment
				break
			}
		}
		if actual == "" {
			for _, entry := range entries {
				if strings.EqualFold(entry.Name(), segment) {
					actual = entry.Name()
					break
				}
			}
		}
		if actual == "" {
			return path
		}
		current = filepath.Join(current, actual)
	}
	return current
}
```

**本步结束后累计补丁块数 = 10**。

**Verify**：`gofmt -l pkg/memory` 无输出；跑 `-run '^TestSearchScopeMatchesCallerCaseOnCaseInsensitiveVolumes$|^TestScopedBackendReadsListsAndSearchesTheGlobalMount$' -count=1 -v` → `exit=0`，`--- PASS:` 恰 2 行、`no tests to run` 0 行。

### Step 5: F21 —— `addAdHocNote` 同内容幂等 / 不同内容 `-2` 后缀

两个 EDIT 块，只改 `pkg/memory/backend.go`。

**块 11** —— 更新 `AddAdHocNote` 文档注释（写明永不覆盖、不同内容走 `-2` 后缀、返回实际落盘名）：

<!-- EDIT pkg/memory/backend.go -->
Find:
```go
// AddAdHocNote writes a note to the requested scope and returns the
// memories-root-relative path of the created note. A global-scope note comes
// back prefixed with "global/" so it reads straight back through the same
// Backend, exactly like any other mounted path.
```
Replace:
```go
// AddAdHocNote writes a note to the requested scope and returns the
// memories-root-relative path of the created note. A global-scope note comes
// back prefixed with "global/" so it reads straight back through the same
// Backend, exactly like any other mounted path. An existing note is never
// overwritten: a name already taken by a different note takes a -2, -3, …
// suffix and the returned path is the name the note actually landed on.
```

**块 12** —— 用 `const maxAdHocNoteAttempts`、`adHocNoteCandidate` 与新的 `addAdHocNote` 整函数替换旧实现（`O_EXCL` 遇 `ErrExist`：读该候选比字节，同内容返回与今天逐字相同的 `already exists` 报错、读失败同样退回该报错；不同内容下一个后缀；上限 100 次后报 `has too many same-name notes`；`ensureDirectory` 检查与文件写入/清理逻辑保持不动）：

<!-- EDIT pkg/memory/backend.go -->
Find:
```go
func (b Backend) addAdHocNote(filename, note string) (string, error) {
	if err := validateNoteFilename(filename); err != nil {
		return "", err
	}
	if strings.TrimSpace(note) == "" {
		return "", fmt.Errorf("ad-hoc note must not be empty")
	}
	// b.Root itself (and everything above it) is never model-influenced — it is
	// built entirely from the agent's workspace and the session's scope, and a
	// consolidation agent's file tools are confined inside it, so it cannot
	// reach up to replace this directory or an ancestor with a symlink. Only
	// the path below it (extensions/ad_hoc/notes, walked component-by-component
	// below with symlink checks at each step) is agent-writable and needs that
	// defense. MkdirAll here just creates however many levels a fresh scope
	// root needs; ensureDirectory below still verifies b.Root itself is not a
	// symlink before anything is written under it.
	if err := os.MkdirAll(b.Root, 0o755); err != nil {
		return "", fmt.Errorf("I/O error while reading memories: %w", err)
	}
	dir := b.Root
	for _, component := range strings.Split(AdHocNotesDir, "/") {
		if err := ensureDirectory(dir); err != nil {
			return "", err
		}
		dir = filepath.Join(dir, component)
	}
	if err := ensureDirectory(dir); err != nil {
		return "", err
	}
	file, err := os.OpenFile(filepath.Join(dir, filename), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, fs.ErrExist) {
		return "", fmt.Errorf("ad-hoc note '%s' already exists", filename)
	}
	if err != nil {
		return "", fmt.Errorf("I/O error while reading memories: %w", err)
	}
	// The returned path is a promise that the note is readable, so the write
	// must be fully flushed before it is made: a deferred Close would drop the
	// error that a full or networked filesystem only reports there. Remove the
	// stub on failure so a retry with the same filename is not rejected as a
	// duplicate.
	name := file.Name()
	writeErr := writeAndClose(file, note)
	if writeErr != nil {
		_ = os.Remove(name)
		return "", fmt.Errorf("I/O error while reading memories: %w", writeErr)
	}
	return AdHocNotePath(filename), nil
}
```
Replace:
```go
// maxAdHocNoteAttempts bounds the -2, -3, … suffixes a new ad-hoc note tries
// before giving up, so a directory whose colliding names are all taken fails
// with an error instead of looping forever.
const maxAdHocNoteAttempts = 100

// adHocNoteCandidate is the filename attempt n stores an ad-hoc note under:
// the first attempt keeps the stamped name, and each later one takes a -2,
// -3, … suffix, the slug shrinking the way NewNoteRelPath shrinks its own so
// the 80-byte slug ceiling holds. The stamp and the hyphen after it are the
// first 20 bytes of the stem.
func adHocNoteCandidate(filename string, attempt int) string {
	if attempt <= 1 {
		return filename
	}
	stem := strings.TrimSuffix(filename, ".md")
	suffix := "-" + strconv.Itoa(attempt)
	room := 80 - len(suffix)
	slug := stem[20:]
	if len(slug) > room {
		slug = strings.TrimRight(slug[:room], "-")
	}
	return stem[:20] + slug + suffix + ".md"
}

// addAdHocNote writes a new note file, never replacing an existing one. A
// name already taken either holds this same note — the write is a retry, and
// the collision is refused exactly as it always was — or holds a different
// note, which moves on to the next -2, -3, … candidate so the second memory
// is kept instead of lost to the name.
func (b Backend) addAdHocNote(filename, note string) (string, error) {
	if err := validateNoteFilename(filename); err != nil {
		return "", err
	}
	if strings.TrimSpace(note) == "" {
		return "", fmt.Errorf("ad-hoc note must not be empty")
	}
	// b.Root itself (and everything above it) is never model-influenced — it is
	// built entirely from the agent's workspace and the session's scope, and a
	// consolidation agent's file tools are confined inside it, so it cannot
	// reach up to replace this directory or an ancestor with a symlink. Only
	// the path below it (extensions/ad_hoc/notes, walked component-by-component
	// below with symlink checks at each step) is agent-writable and needs that
	// defense. MkdirAll here just creates however many levels a fresh scope
	// root needs; ensureDirectory below still verifies b.Root itself is not a
	// symlink before anything is written under it.
	if err := os.MkdirAll(b.Root, 0o755); err != nil {
		return "", fmt.Errorf("I/O error while reading memories: %w", err)
	}
	dir := b.Root
	for _, component := range strings.Split(AdHocNotesDir, "/") {
		if err := ensureDirectory(dir); err != nil {
			return "", err
		}
		dir = filepath.Join(dir, component)
	}
	if err := ensureDirectory(dir); err != nil {
		return "", err
	}
	// O_EXCL is the whole safety of a new note: the name that is free is the
	// one this call created, so two writers in the same second never share or
	// overwrite a file. A taken name is read back — the note is written
	// verbatim, so a file holding these exact bytes is this same note already
	// stored and is refused the way a collision always was; different bytes
	// are a different note and move on to the next candidate.
	var file *os.File
	stored := ""
	for attempt := 1; ; attempt++ {
		if attempt > maxAdHocNoteAttempts {
			return "", fmt.Errorf("ad-hoc note '%s' has too many same-name notes", filename)
		}
		candidate := adHocNoteCandidate(filename, attempt)
		opened, openErr := os.OpenFile(filepath.Join(dir, candidate), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if errors.Is(openErr, fs.ErrExist) {
			existing, readErr := os.ReadFile(filepath.Join(dir, candidate))
			if readErr != nil || string(existing) == note {
				return "", fmt.Errorf("ad-hoc note '%s' already exists", candidate)
			}
			continue
		}
		if openErr != nil {
			return "", fmt.Errorf("I/O error while reading memories: %w", openErr)
		}
		file = opened
		stored = candidate
		break
	}
	// The returned path is a promise that the note is readable, so the write
	// must be fully flushed before it is made: a deferred Close would drop the
	// error that a full or networked filesystem only reports there. Remove the
	// stub on failure so the name is free again for the next attempt.
	name := file.Name()
	writeErr := writeAndClose(file, note)
	if writeErr != nil {
		_ = os.Remove(name)
		return "", fmt.Errorf("I/O error while reading memories: %w", writeErr)
	}
	return AdHocNotePath(stored), nil
}
```

**本步结束后累计补丁块数 = 12**。

**Verify**：`gofmt -l pkg/memory` 无输出；跑 `-run '^TestAdHocNoteSameNameCollisionTakesNextSuffix$|^TestAdHocNoteIdenticalCollisionReturnsAlreadyExists$|^TestAdHocNoteCollisionLimitReturnsError$|^TestAddAdHocNoteCreatesOnlyNewValidatedFile$|^TestScopedBackendRoutesAdHocNotesByScope$|^TestScopelessProjectRootRejectsProjectScopedNotes$' -count=1 -v` → `exit=0`，`--- PASS:` 恰 6 行、`no tests to run` 0 行；再跑 `Commands you will need` 第 4 条（`./pkg/migrate -count=1` 全包）→ 包结果 `ok`（F21 幂等外部验收尺；若它变红 → STOP 2）。

### Step 6: F48 —— 尾换行幻影行、空切片 JSON `[]`、`WithSearchIndex` 注释

四个 EDIT 块，只改 `pkg/memory/backend.go`。

**块 13** —— `WithSearchIndex` 注释改成与 `search` 实现一致（无索引直接报错，不是子串回退）：

<!-- EDIT pkg/memory/backend.go -->
Find:
```go
// WithSearchIndex returns a copy of b whose searches also consult the FTS5
// index in db: lines that share a term with a query become candidates, and
// every result is ordered by its bm25 relevance instead of by path. A Backend
// without one still searches — by exact substring alone, in path order.
```
Replace:
```go
// WithSearchIndex returns a copy of b whose searches consult the FTS5 index
// in db: lines that share a term with a query become candidates, and every
// result is ordered by its bm25 relevance instead of by path. Without an
// index a search cannot run at all and answers with an error saying so.
```

**块 14** —— `list` 的 `entries` 用非 nil 空切片初始化（空结果 JSON `"entries":[]`；`regular` 分支重新赋值、目录分支 append、`entries[startIndex:end]` 切片都仍正确）：

<!-- EDIT pkg/memory/backend.go -->
Find:
```go
	var entries []Entry
	if info.Mode().IsRegular() {
```
Replace:
```go
	entries := make([]Entry, 0)
	if info.Mode().IsRegular() {
```

**块 15** —— `search` 的 `matches` 用非 nil 空切片初始化（用 `floor := ...` 与 `for _, file := range files {` 锚定，确保只改 `search` 这一处，**不动 `searchFile` 里 `:855` 的同名声明**）：

<!-- EDIT pkg/memory/backend.go -->
Find:
```go
	floor := minIndexRelevance(dbx.DialectOf(b.index.db))
	var matches []SearchMatch
	for _, file := range files {
```
Replace:
```go
	floor := minIndexRelevance(dbx.DialectOf(b.index.db))
	matches := make([]SearchMatch, 0)
	for _, file := range files {
```

**块 16** —— `lineStart`：只有 `\n` 后面确实还有字节（`index+1 < len(content)`）才算下一行起点，尾换行后的 EOF 不产生幻影行：

<!-- EDIT pkg/memory/backend.go -->
Find:
```go
func lineStart(content string, line int) (int, bool) {
	if line == 1 {
		return 0, true
	}
	current := 1
	for index, char := range content {
		if char == '\n' {
			current++
			if current == line {
				return index + 1, true
			}
		}
	}
	return 0, false
}
```
Replace:
```go
// lineStart returns the byte offset the 1-indexed line begins at, or false
// when the file has no such line. A newline that ends the last line is not
// the start of another one: a file "one\n" holds one line, not two.
func lineStart(content string, line int) (int, bool) {
	if line == 1 {
		return 0, true
	}
	current := 1
	for index, char := range content {
		if char == '\n' {
			current++
			if current == line && index+1 < len(content) {
				return index + 1, true
			}
		}
	}
	return 0, false
}
```

**本步结束后累计补丁块数 = 16**（`K_total = 16`：3 个测试块 + 13 个生产块）。

**Verify**：`gofmt -l pkg/memory` 无输出；跑 `-run '^TestReadRejectsTheLineAfterATrailingNewline$|^TestEmptyListAndSearchEncodeAsEmptyArrays$|^TestReadUsesOneIndexedLines$|^TestReadTruncatesTheMiddleByApproximateTokenBudget$' -count=1 -v` → `exit=0`，`--- PASS:` 恰 4 行、`no tests to run` 0 行。

### Step 7: 全量验证（不改代码）

1. `gofmt -l pkg/memory` → 无输出；`CGO_ENABLED=1 go vet -tags fts5 ./pkg/memory` → exit 0。
2. 跑 `Commands you will need` 第 1 条（10 个焦点测试）→ `exit=0`、`--- PASS:` 恰 10、`--- FAIL:` 0、`no tests to run` 0。
3. 跑第 3 条 `./pkg/memory -count=1` 全包 → 包结果 `ok`。
4. 跑第 4 条 `./pkg/migrate -count=1` 全包 → 包结果 `ok`。
5. 跑第 5 条 SQL 快照守卫 → `--- PASS: TestSQLiteStatementsUnchanged`，包结果 `ok`（本计划不改 SQL 字面量，快照文件不在 scope）。
6. 跑第 6 条 `./pkg/architecture -count=1` 全包（先确认已复制 `pkg/gateway/dist`）→ 包结果 `ok`。
7. （参考，非门禁）跑第 8 条 `./pkg/tool -count=1` 全包 → 包结果 `ok`。

## Test plan

新增/修改的测试（全部在 `pkg/memory/backend_test.go`；参照既有 `TestScopedBackendReadsListsAndSearchesTheGlobalMount` 的 `NewScoped(projectRoot, globalRoot).WithSearchIndex(testSearchIndexDB(t))` + `padded(...)` 夹具、`TestAddAdHocNoteCreatesOnlyNewValidatedFile` 的 `New(root)` + `AddAdHocNote` 夹具、`strPtr` helper）：

| 测试 | 覆盖 |
|---|---|
| `TestScopedBackendRoutesAbsoluteMountPaths`（新） | F08 缺陷回归 + 边界：scoped backend 对全局绝对路径 `Read`（内容+`Path=="global/MEMORY.md"` 与相对形式一致）、`List`（挂载根与子目录，条目带 `global/` 前缀）、`Search`（绝对文件→1 命中、绝对根→2 命中集合）全部成功；主根绝对路径读仍成功（既有行为）；所有根之外的绝对路径仍被拒。修复前首读即 `must stay within the memories root`。 |
| `TestScopelessBackendRoutesAbsoluteMountPaths`（新） | F08 缺陷回归：`NewScoped("", globalRoot)` 的 `Read`/`List`/`Search` 全局绝对路径成功并返回 `global/...`；根外绝对路径仍拒；`List(nil)` 仍报 `memory root is empty`（无主根语义不变）。修复前 `memory root is empty`。 |
| `TestListPagesSyntheticGlobalMountWithinMaxResults`（新） | F19 缺陷回归 + 边界：`MaxResults=1` 连翻游标页 → 每页恰 1 项、总集 `MEMORY.md,extensions,global` 不重不漏、中途页 `Truncated=true` 且有 `NextCursor`、末页无 cursor 且 `Truncated=false`；列 `extensions` 子目录不混入 `global`。修复前第 1 页 2 项。 |
| `TestSearchScopeMatchesCallerCaseOnCaseInsensitiveVolumes`（新） | F20 缺陷回归：精确 `Path:"MEMORY.md"` 始终 1 命中；`os.Stat(root/"memory.md")` 判卷：大小写不敏感卷（macOS 实跑）上 `memory.md` 与 `EXTENSIONS/AD_HOC/NOTES/NOTE.MD` 均命中 1 条且返回磁盘拼写路径（修复前 0 命中、err nil）；大小写敏感卷（Linux）上错误大小写路径返回 `errors.Is(err, ErrNotFound)`（回归腿）。 |
| `TestAdHocNoteSameNameCollisionTakesNextSuffix`（新） | F21 缺陷回归 + 边界：固定文件名连写 3 篇不同正文 → 原文件名、`-2`、`-3` 三个不同路径，各自正文完整互不覆盖；80 字节 slug `a*77 + "-bc"` 第二次撞名 → slug 收缩到 77 个 `a`（去尾 `-`）再 `-2`（与 `NewNoteRelPath` 同规则）。修复前第二次报 `already exists`。 |
| `TestAdHocNoteIdenticalCollisionReturnsAlreadyExists`（新） | F21 幂等契约钉死：同名同正文第二次 → 返回与旧实现逐字相同的 `ad-hoc note '<filename>' already exists` 报错、目录里仍只有 1 个文件；再写不同正文 → `-2`；对 `-2` 重试同正文 → `ad-hoc note '<...-2.md>' already exists`，目录里仍只有 2 个文件（覆盖候选链上的内容判等分支）。修复前在「different body 建 -2」一步失败；纯后缀变异版本在本测试变红（见评审记录）。 |
| `TestAdHocNoteCollisionLimitReturnsError`（新） | F21 边界：同文件名依次写 100 篇不同正文 → 100 个互不相同的路径全部成功（含 `-10` 正文正确）；第 101 次返回含 `ad-hoc note` 的明确错误；磁盘恰 100 个文件（上限守卫不无限循环）。修复前 attempt 2 报 `already exists`。 |
| `TestReadRejectsTheLineAfterATrailingNewline`（新） | F48 缺陷回归 + 边界：`"only-line\n"` line 1 正常返回，line 2 → `line_offset exceeds file length`（修复前返回 Content `""`、err nil 的假成功）；`"first\nsecond\n"` line 2 返回 `"second\n"`、line 3 报错（多行尾换行契约不回归）。 |
| `TestEmptyListAndSearchEncodeAsEmptyArrays`（新） | F48 缺陷回归：空根 `List` 的 JSON 含 `"entries":[]`；空根 `Search` 的 JSON 含 `"matches":[]`（修复前分别是 `"entries":null` / `"matches":null`）。 |
| `TestAddAdHocNoteCreatesOnlyNewValidatedFile`（既有，改 1 段断言） | F21 缺陷回归：第二次调用同文件名不同正文改为成功并落到 `2026-05-26T13-42-08-review-style-2.md`，原文件正文 `Keep review comments concise.` 保持不变；非法文件名仍拒（该断言不动）。旧断言 `duplicate note accepted` 钉的正是被修复的缺陷行为。 |

回归包与预期：`./pkg/memory` 全包 `ok`；`./pkg/migrate` 全包 `ok`（F21 幂等外部验收尺——其 5 个全局指令 importer 依赖同内容 `already exists` 跳过）；`./pkg/architecture` 全包 `ok`（含 `TestSQLiteStatementsUnchanged`，本计划不改 SQL）；`./pkg/tool` 全包 `ok`（调用方参考，已实跑 95s）。

## Done criteria

每条都在 worktree 根、路径限定、实跑核过：

- [ ] `gofmt -l pkg/memory` 无输出；`CGO_ENABLED=1 go vet -tags fts5 ./pkg/memory` exit 0。
- [ ] `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory -run '^TestScopedBackendRoutesAbsoluteMountPaths$|^TestScopelessBackendRoutesAbsoluteMountPaths$|^TestListPagesSyntheticGlobalMountWithinMaxResults$|^TestSearchScopeMatchesCallerCaseOnCaseInsensitiveVolumes$|^TestAdHocNoteSameNameCollisionTakesNextSuffix$|^TestAdHocNoteIdenticalCollisionReturnsAlreadyExists$|^TestAdHocNoteCollisionLimitReturnsError$|^TestReadRejectsTheLineAfterATrailingNewline$|^TestEmptyListAndSearchEncodeAsEmptyArrays$|^TestAddAdHocNoteCreatesOnlyNewValidatedFile$' -count=1 -v > /tmp/plan609_focus.log 2>&1; echo $?` → `0`，且 `grep -c '^--- PASS:' /tmp/plan609_focus.log` → `10`、`grep -c '^--- FAIL:' /tmp/plan609_focus.log` → `0`、`grep -c 'no tests to run' /tmp/plan609_focus.log` → `0`。
- [ ] `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory -count=1` → `ok 	github.com/forebrain-harness/forebrain-harness/pkg/memory`。
- [ ] `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/migrate -count=1` → `ok 	github.com/forebrain-harness/forebrain-harness/pkg/migrate`（幂等契约外部验收尺，尤其 `TestImportQoderMemoriesWritesGlobalProjectAndRowNotes`、`TestRunZCodeImportsEverythingAndIsIdempotent`、`TestConsolidationTriggersOnGlobalInstructionsAlone` 全绿）。
- [ ] `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -run '^TestSQLiteStatementsUnchanged$' -count=1 -v` → `--- PASS: TestSQLiteStatementsUnchanged`，包结果 `ok`（未改 SQL 字面量、未改 `pkg/architecture/testdata/sqlite_sql_snapshot.json`）。
- [ ] `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1` → `ok`（`pkg/gateway/dist` 已从主检出复制）。
- [ ] grep 门（在 worktree 实跑）：`grep -c '^func canonicalMemoryPath' pkg/memory/backend.go` → `1`；`grep -c '^func adHocNoteCandidate' pkg/memory/backend.go` → `1`；`grep -c 'maxAdHocNoteAttempts = 100' pkg/memory/backend.go` → `1`；`grep -c 'filepath.IsAbs(filepath.FromSlash(trimmed))' pkg/memory/backend.go` → `1`；`grep -c 'path == b.Root && len(b.mounts) > 0' pkg/memory/backend.go` → `1`；`grep -c 'entries := make(\[\]Entry, 0)' pkg/memory/backend.go` → `1`；`grep -c 'matches := make(\[\]SearchMatch, 0)' pkg/memory/backend.go` → `1`（`searchFile` 的 `var matches []SearchMatch` 仍为 `1`：`grep -c 'var matches \[\]SearchMatch' pkg/memory/backend.go` → `1`）；`grep -c 'still searches — by exact substring alone' pkg/memory/backend.go` → `0`；`grep -c 'index+1 < len(content)' pkg/memory/backend.go` → `1`；`grep -c '^func Test' pkg/memory/backend_test.go` → `25`。
- [ ] `git status --porcelain -- pkg/memory/backend.go pkg/memory/backend_test.go` 只列出这两个路径（提交后为空）；`git diff --name-only 7d193fea -- pkg/migrate pkg/tool pkg/run pkg/memory/files.go pkg/memory/ftsindex.go pkg/memory/truncate.go pkg/memory/recall.go pkg/memory/instruction.go pkg/architecture frontend/src/lib/api.ts` → **空**（未碰 Out of scope 路径）。注意：含 Excerpt 修复的树里 `pkg/memory/recall.go`、`pkg/memory/recall_test.go`、`pkg/tui/recall_panel.go`、`pkg/tui/recall_panel_test.go`、`frontend/src/lib/memoryRecall.ts`、`frontend/src/components/chat/MemoryRecallPopover.test.ts` 与 `plans/README.md` 的未提交改动会让全仓 `git status` 非空——**预期、不判红、不要动**；从 `7d193fea` 切出的干净 worktree 里这些文件无差异，同样不判红。
- [ ] 逻辑提交（Conventional Commits，`-s` + `Executed-by:` footer），未 push。

## STOP conditions

1. Step 0 的任一 grep 计数/内容与期望不符（尤其 `pkg/memory/backend.go` 的 `route`、`Backend.List`、`list` 分页段、`search` 的 `scope`/`matches` 段、`addAdHocNote`、`displayPath`、`lineStart` 摘录与 `Current state` 对不上，或 `duplicate note accepted` 已不是 1 处）——内容漂移，停止并报告。
2. Step 5 后 `./pkg/migrate -count=1` 变红（`TestImportQoderMemoriesWritesGlobalProjectAndRowNotes` / `TestRunZCodeImportsEverythingAndIsIdempotent` / `TestConsolidationTriggersOnGlobalInstructionsAlone` 等）——说明 F21 的内容判等幂等分支没按 `Owner decisions #4` 实现（例如 `already exists` 报错格式/字节比较被改坏），停止并附完整输出；**不得**去改 `pkg/migrate` 或绕过。
3. 需要修改任何 Out of scope 文件（`pkg/migrate/**`、`pkg/tool/session_tools.go`、`pkg/memory/files.go`、`pkg/memory/truncate.go`、`pkg/architecture/**` 等）才能让测试通过或修掉缺陷。
4. 架构门禁（`fanOutBudgets`/分层规则）、SQL 快照或 schema 迁移约束要求超出本计划契约（本计划不涉及 SQL/schema；若被要求加迁移列/表或改快照，停下报告）。
5. Step 1 的红态不是预期测试失败（`build failed` / `[no tests to run]` / FAIL 数 ≠ 10 / PASS 数 ≠ 0），或任一 Step 的 Verify 计数与预期不符；或同一 Verify 修复一次后第二次仍失败 —— 停止并附两次完整输出。
6. 回归失败点落在非本计划改动的 peer 文件/包上（原样上报，不修、不回退、不绕过）。
7. 任一 EDIT 块的 `Find` 在目标文件里匹配次数不是 1（例如兄弟/后续计划已在同一区域改过 `Backend.read`、`searchFile`、`files.go`）——停止并报告。
8. `pkg/memory/backend.go` 里已经出现 `canonicalMemoryPath` / `adHocNoteCandidate` / `maxAdHocNoteAttempts`（本计划已被执行过）或 `pkg/memory/instruction.go` 不再含 `An absolute path inside either base path also resolves.`（提示词契约被改）——停止并报告。

## Maintenance notes

- **延迟/资源**：
  - `route` 每次调用只多一次 `filepath.IsAbs`，且仅在某 mount 的绝对路径比较时调用一次 `filepath.Rel`（常数级，无 I/O）。
  - `canonicalMemoryPath` 只在 `search` 的 `scope` 计算处调用一次，对 scope 路径每一段 `os.ReadDir` 一次（深度 = scope 路径段数，最多几段；无递归、无文件内容读取、无新增 DB 调用）。
  - `addAdHocNote` 的正常路径（无撞名）仍是一次 `O_EXCL` 打开，无额外 I/O；撞名时才读回候选文件（每次候选一次 `os.ReadFile`），最多 `maxAdHocNoteAttempts = 100` 次候选，上限封死；`TestAdHocNoteCollisionLimitReturnsError` 实测约 0.34s（100 篇 + 1 次超限尝试）。
- **健壮性与并发**：
  - 新笔记创建仍以 `O_EXCL` 原子性为唯一安全基础，绝不覆盖已有文件；同内容判等只发生在 `O_EXCL` 已失败之后（不是 `os.Stat` 预检），没有 TOCTOU 型的误覆盖窗口。
  - 两个并发写者同候选不同正文同时撞 `ErrExist`：各自读到的可能是对方刚创建、尚在写入的文件字节 → 与自身 `note` 不等 → 各自去试下一后缀 `O_EXCL`，绝不会丢写或覆盖（最坏多试一轮后缀）。同内容并发：读到相等字节的一方返回原 `already exists`；读到空/部分字节的一方去建 `-2`（保守，不丢写）。读失败（权限/被删等）退回 `already exists` 报错，不静默覆盖。
  - 写失败（`writeAndClose` 失败）仍 `os.Remove` 新建的桩文件，返回 I/O 错误；`ensureDirectory` 逐段 symlink 防御与 `MkdirAll` 逻辑原样保留。
- **跨平台（Windows/macOS/Linux 对齐）**：
  - `route` 的绝对路径判定用 `filepath.IsAbs(filepath.FromSlash(trimmed))`：Windows 下 `C:\...` 与 `C:/...` 都判为绝对并走 `filepath.Rel`（`rootRelative` 会 `filepath.Clean` 两侧）；Unix 下 `/...` 是绝对，反斜杠是合法文件名字符、不做替换（不误伤 Unix 文件名）。大小写不敏感（APFS/NTFS）由 `canonicalMemoryPath` 处理；Linux 大小写敏感卷上 `resolve` 已拒绝错误拼写，精确匹配优先不改变行为（测试用 `os.Stat` 判卷分腿）。
  - 后缀收缩只按字节/ASCII（slug 字母表限定 lowercase ASCII、数字、`-`），无平台差异。
- **reviewer 必查点**：
  - F08：绝对路径只在**落在 mount 根内**时被路由（`rootRelative` 拒 `..` 逃逸）；主根绝对路径与相对 `global/...` 行为不变；`Read(absGlobal).Path == "global/MEMORY.md"` 且与相对形式逐字一致；`List`/`Search` 的 `response.Path` 仍为调用方原样（既有行为）。
  - F19：合成项只在 `path == b.Root` 注入（列 `extensions` 不注入）；只在 `list` 一处注入、外层旧 `append` 已删（mounted 分支 `mountBackend` 的 `mounts == nil` 天然不重复）；分页/游标/Truncated 作用在合并后全量列表上。
  - F20：`canonicalMemoryPath` 精确匹配优先、`EqualFold` 仅作回退；读取目录失败/条目缺失退回原 `start`；不改 `resolve`、不改 `withinScope`。
  - F21：第一次候选的报错与今天逐字一致（`fmt.Errorf("ad-hoc note '%s' already exists", candidate)`，`candidate == filename`）；`addAdHocNote` 写盘内容就是 `note` 原样（`writeAndClose` → `WriteString(note)`），故 `string(existing) == note` 是文件字节判等；slug 收缩与 `files.go` `NewNoteRelPath` 同规则（`80 - len(suffix)`、`TrimRight(..., "-")`、stem 前 20 字节为 stamp+连字符）；上限 100 与错误信息含 `ad-hoc note`；`TestAdHocNoteIdenticalCollisionReturnsAlreadyExists` 防止未来误改成「同内容也造 `-2` 副本」；`./pkg/migrate` 全包绿是外部验收。
  - F48：`lineStart` 只加 `index+1 < len(content)` 守卫，`line == 1` 与无尾换行最后一行契约不变；`searchFile` 的 `var matches []SearchMatch`（`:855`）未被误改；`Backend.read` 的 `MiddleTokens` 行未动（留给计划 630）。
- **权衡（已接受）**：F21 采用「同内容返回原 `already exists` 报错」而非静默成功——对模型在同一秒重复投递同一篇同正文笔记是拒绝而非成功，但内容已在盘、不丢数据，且这让 `pkg/migrate` 5 个依赖旧报错的导入器与任何按旧错误文本判断的调用方行为零变化、不扩 scope（主控 2026-12-28 裁决）。另一可选修法是改 `pkg/migrate` 5 个导入器先做存在性预检（实测同样全绿），但跨子系统且把 TOCTOU 预检带回来，未采用。
- **刻意延后 / 分工**：
  - F48 剩余部分由计划 626 负责：`frontend/src/lib/api.ts` 死封装与 `pkg/tool/session_tools.go`、`pkg/run/memory_llm.go` 的过期「子串/并发」描述（`session_tools.go:1539-1541` 的 `Without it the tools still search, by exact substring in path order` 与 `backend.go` 的 `WithSearchIndex` 注释同源，本计划只改 `backend.go` 这一处）。
  - 计划 630（`Backend.read` 行边界截断）与 633（`searchFile` 旧词复核）`Depends on` 本计划，串行在本计划之后修改 `backend.go`/`backend_test.go`；本计划已避开其目标区域（`Backend.read` 正文与 `searchFile` 循环未动）。
  - `adHocNoteCandidate` 的 slug 收缩规则与 `files.go` `NewNoteRelPath`（`pkg/memory/files.go:553-565`，由计划 607 负责、本计划不改）是同规则的两处实现：`files.go` 是带 `FileScope`/`Lstat` 预检的 service 方法，无法在 `addAdHocNote` 的 `O_EXCL` 循环里直接调用；抽出共享 helper 需改 `files.go`（Out of scope），延期到 607 或后续计划；两处规则已由本计划测试（80 字节 slug 收缩向量）钉住。
  - `Backend.List`/`Search` 的 `response.Path` 对绝对请求仍回显调用方原样（与既有相对请求回显一致），不在此计划改为规范路径（无调用方依赖，改动会改变 `SearchResponse.Path` 契约）。
- **回滚**：回退本提交即可；无状态库 schema/SQL/数据迁移，已落盘的 ad-hoc 笔记无需搬迁；回滚后同秒同 slug 撞名恢复旧报错行为、空切片恢复 `null`、绝对全局路径恢复被拒。

## 评审记录

### 起草 dry-run 自验（作者实跑）

- **基线树与隔离树**：公共基线 `/private/tmp/memory-plans-gen/base/w1-src`（基线 `7d193fea` 的源文件拷贝，无 `.git`；Step 0 的 grep 计数都在该树实跑，`git status` 一行留给执行器在 worktree 跑）。每次实验都重建专属树：
  `python3 /tmp/memory-plans-gen/mktree.py /private/tmp/memory-plans-gen/scratch/<tree> --from-tree /private/tmp/memory-plans-gen/base/w1-src --go`
  以下命令均在对应 scratch 树根目录执行，并前置
  `export PKG_CONFIG_PATH="$TREE/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"`、`FOREBRAIN_HOME="$TREE/.home"`、`GOTMPDIR="$TREE/.gotmp"`、`CGO_ENABLED=1`。跑 `./pkg/architecture` 前已按 `Commands you will need` 从主检出复制 `pkg/gateway/dist`（`cp -R "$MAIN_CHECKOUT/pkg/gateway/dist/." "$TREE/pkg/gateway/dist/"`）。
- **红态（`--upto-block 3`，仅测试块）**：
  - `python3 /tmp/memory-plans-gen/replay.py --plan .../plans/609-memory-backend-contracts-and-naming.md --tree /private/tmp/memory-plans-gen/scratch/b609 --upto-block 3` → `OK 609-memory-backend-contracts-and-naming.md: edits=3 new_files=0 files=pkg/memory/backend_test.go`
  - 跑 `Commands you will need` 第 2 条 → `exit=1`，`grep -c '^--- FAIL:'` → `10`，`grep -c '^--- PASS:'` → `0`，`grep -c 'no tests to run'` → `0`（非编译红）。失败原文：
    - `backend_test.go:151: ad-hoc note '2026-05-26T13-42-08-review-style.md' already exists` → `--- FAIL: TestAddAdHocNoteCreatesOnlyNewValidatedFile`
    - `backend_test.go:510: read by absolute global path: path '.../global/MEMORY.md' must stay within the memories root` → `--- FAIL: TestScopedBackendRoutesAbsoluteMountPaths`
    - `backend_test.go:585: scope-less read by absolute global path: memory root is empty` → `--- FAIL: TestScopelessBackendRoutesAbsoluteMountPaths`
    - `backend_test.go:646: page 1 returned 2 entries for max_results 1: []memory.Entry{...{Path:"MEMORY.md", EntryType:"file"}, ...{Path:"global", EntryType:"directory"}}` → `--- FAIL: TestListPagesSyntheticGlobalMountWithinMaxResults`
    - `backend_test.go:715: wrong-case file path search = []memory.SearchMatch(nil)` → `--- FAIL: TestSearchScopeMatchesCallerCaseOnCaseInsensitiveVolumes`（本机 macOS 大小写不敏感卷命中该分支）
    - `backend_test.go:744: ad-hoc note '2026-05-26T13-42-08-review-style.md' already exists` → `--- FAIL: TestAdHocNoteSameNameCollisionTakesNextSuffix`
    - `backend_test.go:813: ad-hoc note '2026-05-26T13-42-08-review-style.md' already exists` → `--- FAIL: TestAdHocNoteIdenticalCollisionReturnsAlreadyExists`（失败在「different body 建 `-2`」一步；同内容幂等腿旧实现本来就拒，故此测试在红态整体失败）
    - `backend_test.go:842: attempt 2: ad-hoc note '2026-05-26T13-42-08-review-style.md' already exists` → `--- FAIL: TestAdHocNoteCollisionLimitReturnsError`
    - `backend_test.go:890: line after the trailing newline: err = <nil>` → `--- FAIL: TestReadRejectsTheLineAfterATrailingNewline`
    - `backend_test.go:922: empty list encoded = {"path":null,"entries":null,"next_cursor":null,"truncated":false}, want entries as []` → `--- FAIL: TestEmptyListAndSearchEncodeAsEmptyArrays`
- **各 Step Verify 渐进计数（`--upto-block K`，每次全新树 v609_K）**：
  - `K=6`（Step 2 后）→ `edits=6`；`-run '^TestScopedBackendRoutesAbsoluteMountPaths$|^TestScopelessBackendRoutesAbsoluteMountPaths$|^TestScopedBackendReadsListsAndSearchesTheGlobalMount$'` → `exit=0 PASS=3 FAIL=0 NOTESTS=0`。
  - `K=8`（Step 3 后）→ `edits=8`；`-run '^TestListPagesSyntheticGlobalMountWithinMaxResults$|^TestScopedBackendReadsListsAndSearchesTheGlobalMount$|^TestBlankCursorStartsAtTheFirstPage$'` → `exit=0 PASS=3 FAIL=0 NOTESTS=0`。
  - `K=10`（Step 4 后）→ `edits=10`；`-run '^TestSearchScopeMatchesCallerCaseOnCaseInsensitiveVolumes$|^TestScopedBackendReadsListsAndSearchesTheGlobalMount$'` → `exit=0 PASS=2 FAIL=0 NOTESTS=0`。
  - `K=12`（Step 5 后）→ `edits=12`；`-run '^TestAdHocNoteSameNameCollisionTakesNextSuffix$|^TestAdHocNoteIdenticalCollisionReturnsAlreadyExists$|^TestAdHocNoteCollisionLimitReturnsError$|^TestAddAdHocNoteCreatesOnlyNewValidatedFile$|^TestScopedBackendRoutesAdHocNotesByScope$|^TestScopelessProjectRootRejectsProjectScopedNotes$'` → `exit=0 PASS=6 FAIL=0 NOTESTS=0`。
  - `K=16`（Step 6 后）→ `edits=16`；`-run '^TestReadRejectsTheLineAfterATrailingNewline$|^TestEmptyListAndSearchEncodeAsEmptyArrays$|^TestReadUsesOneIndexedLines$|^TestReadTruncatesTheMiddleByApproximateTokenBudget$'` → `exit=0 PASS=4 FAIL=0 NOTESTS=0`。
- **绿态（全量回放，干净树 c609）**：
  - `python3 /tmp/memory-plans-gen/replay.py --plan .../plans/609-memory-backend-contracts-and-naming.md --tree /private/tmp/memory-plans-gen/scratch/c609` → `OK 609-memory-backend-contracts-and-naming.md: edits=16 new_files=0 files=pkg/memory/backend.go,pkg/memory/backend_test.go`。
  - 回放产物与作者手工验证树 `a609` 的 `pkg/memory/backend.go`、`pkg/memory/backend_test.go` 逐字节 `cmp` 一致（无差异）。
  - `gofmt -l pkg/memory` → 无输出；`CGO_ENABLED=1 go vet -tags fts5 ./pkg/memory` → `vet_exit=0`。
  - 焦点测试（`Commands you will need` 第 1 条）→ `focus_exit=0`，`PASS=10 FAIL=0 NOTESTS=0`：`TestAddAdHocNoteCreatesOnlyNewValidatedFile`、`TestScopedBackendRoutesAbsoluteMountPaths`、`TestScopelessBackendRoutesAbsoluteMountPaths`、`TestListPagesSyntheticGlobalMountWithinMaxResults`、`TestSearchScopeMatchesCallerCaseOnCaseInsensitiveVolumes`、`TestAdHocNoteSameNameCollisionTakesNextSuffix`、`TestAdHocNoteIdenticalCollisionReturnsAlreadyExists`、`TestAdHocNoteCollisionLimitReturnsError`、`TestReadRejectsTheLineAfterATrailingNewline`、`TestEmptyListAndSearchEncodeAsEmptyArrays`；包结果 `ok github.com/forebrain-harness/forebrain-harness/pkg/memory 3.698s`。
  - 回归 `go test -tags fts5 ./pkg/memory -count=1` → `ok github.com/forebrain-harness/forebrain-harness/pkg/memory 23.724s`。
  - 回归 `go test -tags fts5 ./pkg/migrate -count=1`（F21 幂等外部验收尺）→ `ok github.com/forebrain-harness/forebrain-harness/pkg/migrate 15.026s`。
  - SQL 快照守卫 `-run '^TestSQLiteStatementsUnchanged$' -count=1 -v` → `--- PASS: TestSQLiteStatementsUnchanged (0.91s)`，包结果 `ok`（本计划未改 SQL，快照文件未动）。
  - 架构门禁 `go test -tags fts5 ./pkg/architecture -count=1`（已复制 dist）→ `ok github.com/forebrain-harness/forebrain-harness/pkg/architecture 6.788s`。（未复制 dist 的 scratch 树上 `TestWebBuildLoadsNoExternalAsset` 会报 `no documents were read under .../pkg/gateway/dist`，是产物缺失环境现象，已写入 `Commands you will need` 的 fresh worktree 准备步骤。）
  - 调用方参考回归 `go test -tags fts5 ./pkg/tool -count=1`（与 c609 两文件逐字节相同的 a609 树上实跑）→ `ok github.com/forebrain-harness/forebrain-harness/pkg/tool 95.370s`。
- **反证（mutation，在绿态树 `backend.go` 副本上逐项改坏 → 复跑 → 从备份恢复并 `cmp` 确认一致）**：
  - **F08**：删掉 `route` 里整个 `if filepath.IsAbs(filepath.FromSlash(trimmed)) { ... }` 分支 → 复跑 `-run '^TestScopedBackendRoutesAbsoluteMountPaths$|^TestScopelessBackendRoutesAbsoluteMountPaths$'`：`exit=1`，`--- FAIL: TestScopedBackendRoutesAbsoluteMountPaths`（`read by absolute global path: ... must stay within the memories root`）与 `--- FAIL: TestScopelessBackendRoutesAbsoluteMountPaths`（`scope-less read by absolute global path: memory root is empty`）。
  - **F19**：在已修好的 `Backend.List` 上重新加回旧的外层 `else if len(b.mounts) > 0 && ...` append 块（保留 `list` 内合并，即恢复旧缺陷的重复注入）→ 复跑 `-run '^TestListPagesSyntheticGlobalMountWithinMaxResults$|^TestScopedBackendReadsListsAndSearchesTheGlobalMount$'`：`exit=1`，`--- FAIL: TestScopedBackendReadsListsAndSearchesTheGlobalMount`（`root entries = [... {Path:"global"...}, {Path:"global"...}]` 重复两项）与 `--- FAIL: TestListPagesSyntheticGlobalMountWithinMaxResults`（`page 1 returned 2 entries for max_results 1`）。
  - **F21**：把 `if errors.Is(openErr, fs.ErrExist)` 分支的内容判等整段删成只剩 `continue`（纯后缀修法）→ 复跑 `-run '^TestAdHocNoteIdenticalCollisionReturnsAlreadyExists$'`：`exit=1`，`--- FAIL: TestAdHocNoteIdenticalCollisionReturnsAlreadyExists`（`identical note error = <nil>, want "ad-hoc note '2026-05-26T13-42-08-review-style.md' already exists"`）；同一纯后缀版本在 `./pkg/migrate` 上正是本计划禁止的 3 测试变红（`TestImportQoderMemoriesWritesGlobalProjectAndRowNotes`、`TestRunZCodeImportsEverythingAndIsIdempotent`、`TestConsolidationTriggersOnGlobalInstructionsAlone`），故内容判等分支由 F21 裁决 B 定死。
  - **F20**：把 `scope := displayPath(b.Root, canonicalMemoryPath(b.Root, start))` 改回 `scope := displayPath(b.Root, start)` → 复跑 `-run '^TestSearchScopeMatchesCallerCaseOnCaseInsensitiveVolumes$'`：`exit=1`，`--- FAIL: TestSearchScopeMatchesCallerCaseOnCaseInsensitiveVolumes`（`wrong-case file path search = []memory.SearchMatch{}`）。
  - **F48**：把 `if current == line && index+1 < len(content)` 改回 `if current == line` → 复跑 `-run '^TestReadRejectsTheLineAfterATrailingNewline$|^TestReadUsesOneIndexedLines$'`：`exit=1`，`--- FAIL: TestReadRejectsTheLineAfterATrailingNewline`（`line after the trailing newline: err = <nil>`），同时 `--- PASS: TestReadUsesOneIndexedLines`（既有行偏移契约不受影响）。
- **测试片段三问自检**：① helper 签名实读——`testSearchIndexDB(t) *sql.DB`（`ftsindex_test.go:72`，真实一次性 `state.sqlite`）、`padded(body) string`（`ftsindex_test.go:68`，补 `filler`×25 让 bm25 过相关性下限）、`strPtr(s) *string`（`backend_test.go:377`）、`AddAdHocNote(scope, filename, note) (string, error)` / `AdHocNotesDir` / `AdHocNotePath` / `ErrNotFound`（`backend.go` 包内符号），新测试只用既有 import + 新增 `encoding/json`、`errors`；② 触发前置真实——全部走公开 `Backend` API 与真实临时目录/真实 `os.OpenFile(O_EXCL)`/真实 `WalkDir`+FTS5 索引库，无 fake/stub；F20 用 `os.Stat(root/"memory.md")` 判定当前卷是否大小写不敏感（macOS 实跑命中该分支；Linux 走 `ErrNotFound` 回归腿）；F21 用固定时间戳文件名连写真实文件，不依赖 `time.Now()` 秒边界；③ 无 mount/stub 顶掉被测对象——`New(...)`/`NewScoped(...)` 直接构造被测 Backend，`WithSearchIndex(testSearchIndexDB(t))` 挂真实索引，唯一「夹具」是填充文本 `padded`/`filler`（既有测试共用）与目录创建。
- **未跑项及原因**：`go test ./...` 全仓全量（主控统一跑；本计划跑到 `pkg/memory`、`pkg/migrate`、`pkg/architecture`、`pkg/tool` 四包）；Windows/Linux 真机（本机 macOS arm64 实跑；Windows 盘符/反斜杠与 Linux 大小写敏感分支只在代码与测试分支里覆盖，未上真机）；真实模型会话（本缺陷是 Backend 契约层，临时目录 + 真实索引库已精确复现）。
- **最终交稿前回放**：写完本节后再次在全新树重建并全量回放（`edits=16`），产物与绿态 c609 的 `pkg/memory/backend.go`、`pkg/memory/backend_test.go` 逐字节 `cmp` 无差异、焦点 `-run` 复跑 `PASS=10 FAIL=0 NOTESTS=0`，确认文档内嵌块与测试通过版本逐字一致；随后清理作者自己的 scratch 验证树。

### 独立冷读评审记录（Round 1 → APPROVE）

- **Verdict**：**APPROVE**（非作者 `plan` 评审员 `qoqo/Kimi-K3.2-Flash`；Findings = NONE）。full review round = 1；主控 `check_plan.py` / `run_go_mech.py` 亦 PASS（9 个测试块触碰函数全在绿态 PASS、红态断言红）。
- **评审亲自实跑**：16 块（K_red=3/K_total=16）全量与各中间 K（3/6/8/10/12/16）逐树回放与 Verify 全符（K=6 PASS 3、K=8 PASS 3、K=10 PASS 2、K=12 PASS 6、K=16 PASS 4）；前缀 3 块红态 10 FAIL / 0 PASS（非编译）；全量焦点 10 PASS、`gofmt`/`vet` 干净；`./pkg/memory`（29.1s）、`./pkg/migrate`（20.9s）、`./pkg/architecture`（12.1s 及 SQL 快照守卫）全包绿；`./pkg/tool` 首轮 1 条墙钟预算测试负载下超时（10.47s>10s），单跑 PASS、安静环境整包复跑 `ok`（与计划无关）。
- **边界与 mutation**：F08 `Read` 绝对全局路径返回 `global/MEMORY.md` 与相对一致；F20 `canonicalMemoryPath` 精确优先/`EqualFold` 回退、`scope` 与 `WalkDir` 同用 `displayPath(b.Root,...)` 无 `/tmp` vs `/private/tmp` 前缀混用、Linux 精确命中不走路径折叠；F21 内容判等核对 `writeAndClose` 原样写盘字节、无循环 `defer` 句柄堆积、slug≤80/文件名≤128；`lineStart` 与 `textLines` 口径一致；Done 11 条 grep 全中。4 组评审 mutation（含自创漏 `path == b.Root` 与仅 `matches` 改 nil）全精确变红；另自写边界探针（软链祖先根、不可读父目录回退、4 种 80 字节极端 slug×100 候选、16 并发写入唯一路径、7 组换行矩阵）全部 PASS；F21 纯后缀 mutation 同时打红 `pkg/migrate` 3 个幂等测试证明内容判等分支承重。Windows/Linux 真机未跑（逻辑已逐行核对）。

## 执行记录（2026-12-29）

- **评审**：**APPROVE**（0 修订轮）。10 条焦点 10 PASS；`pkg/memory` `ok 8.139s`、`pkg/migrate` `ok 11.566s`（幂等外部尺）、`pkg/architecture` `ok 5.051s` 且 `TestSQLiteStatementsUnchanged` PASS；11 项 grep 门全中（`canonicalMemoryPath` / `adHocNoteCandidate` / `maxAdHocNoteAttempts = 100` 各 1、绝对路径挂载路由守卫 1、`path == b.Root && len(b.mounts) > 0` 1、空切片两处各 1、`index+1 < len(content)` 1、`^func Test` = 25）。
- **执行者**：`qkey/DeepSeek-Flash@max`，worktree `.worktrees/exec-609-backend-contracts`，提交 `f87eb489`（`fix(memory): route absolute mount paths and keep backend list/search/note contracts`）。
- **收口**：ff-only 落 dev `f87eb489`（未 push）；worktree/分支已删。
