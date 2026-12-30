# Plan 490: 迁移进来的图片写成 file_reference 并回填已导入的内联图片

> **Executor instructions**: 严格按步骤顺序执行。先读完整份计划再动手。
> 执行总顺序：Git workflow 的 `bootstrap` 块 → 顶部 `drift-check` 块 → Step 0 基线 → Step 1（`s1`）→ Step 2（`s2`，含官方快照再生）→ Step 3（`s3`）→ Step 4 全量门禁（串行逐块跑）→ Step 5 单笔提交 → Done criteria 全部块。
> 每个 Verify / 门禁 / Done 代码块都必须实际运行并核对退出码与期望的 marker 字符串；不满足时立即停止并按 `STOP conditions` 编号汇报，不要即兴发挥、不要放宽断言。
>
> **机器块应用规则（executor 只用普通文件工具，绝不需要 Python 来改代码）**：
> - `<!-- BEGIN NEWFILE ... -->` 块用 `write_file` 创建：内容就是紧邻 ` ```go ` 到 ` ``` ` 之间的全部文本；创建前目标文件必须不存在（Drift 块已断言两个新文件 `test ! -e`，Steps 1/2 在 `write_file` 前也给出 `test ! -e` 预检命令）。
> - 除 `sqlite_sql_snapshot.json` 之外的 `EDIT` 块一律用 `edit_file` 应用：应用前先确认该块的 `Find` 文本在当前文件里**恰好出现 1 次**（`strings.Count(s, find) == 1`），再整段替换为 `Replace with` 文本。按组（`s1` → `s2` → `s3`）和组内文档顺序依次应用；后面的 `EDIT` 可能锚定前面块写入的内容，严禁跳序并行改同一文件。
> - **`pkg/architecture/testdata/sqlite_sql_snapshot.json` 绝不手工编辑、绝不用 `edit_file` 改、绝不运行 `scripts/package-graph.sh`。** 计划里两个 snapshot `EDIT` 块只是给 `parse_plan`/`apply_blocks` 机器回放核对字典序插入位置用的记录（作者已证明它们顺序回放的结果与官方生成器输出逐字节 `cmp` 相同）。executor 跳过这两个 `EDIT` 块，只在 Step 2b 运行官方生成器 bash 块 `# plan490: s2-snapshot-regen` 生成该文件。除这个 snapshot 外，其他全部 7 个 `EDIT` 块都用 `edit_file` 应用、2 个 `NEWFILE` 块都用 `write_file` 创建。
> - 所有 `bash` 块都在**你自己的 git worktree 根目录**下用 POSIX `/bin/sh` 语义执行（脚本内容粘贴给 `/bin/sh` 或直接运行；不要用 `bash` 专有特性如 `<(...)`、`pipefail`）。每个 bash 块自包含全部环境变量与 `mktemp` 临时目录并在 `EXIT` trap 清理，**不依赖跨块环境变量或跨块基线文件**。唯一例外是 `BASE=` 字面量：下面三个块各有唯一一行以 `BASE=2be6d7c0db1226537f21f7fd8b8f8cfd22f92536` 开头的 `BASE=` 整行（`precommit-static-arch`、`commit-one`、`done-scope`，各块恰好 1 处；请按整行内容定位替换，不要按固定行号改行）——先读 `drift-check` 打印的 `START_BASE=`，若 `START_BASE` 不是 `2be6d7c0...`（串行执行时前面计划已合入，通常会更靠后），就把这三个块里的 `BASE=...` 那一行整行替换成 `BASE=<你记录的 START_BASE 40 位小写 hex>` 再运行。`drift-check` 里的 `002ae1f2` 与 `2be6d7c0...` 是核对历史不变量的固定常量，**不要替换**。
> - `plans/README.md` 与本计划文件以及整个 `plans/` 目录由 advisor 专属维护：你**不更新状态行、不改任何 `plans/` 文件、不 stage、不 commit 它们**。`pkg/architecture/testdata/graph.json` 与 `pkg/run/` 同样零改动（`done-scope` 会强制断言）。
> - 离线规则：所有 `go` 命令都已在块内设置 `GOPROXY=off`（**绝不设置 `GOSUMDB=off`**）、`CGO_ENABLED=1`、`PKG_CONFIG_PATH`、`-tags fts5` 与临时 `FOREBRAIN_HOME`/`GOTMPDIR`。禁止 `go clean -cache`、禁止联网拉依赖、禁止 `make ui`/`pnpm install`/`scripts/test-db.sh up`/`docker`/`scripts/package-graph.sh`、禁止 `git push`/`git merge`/`git rebase`/`--no-verify`。

## Top drift check（Bootstrap 之后、任何编辑之前最先核对）

`git diff 002ae1f2 2be6d7c0 -- <5 个范围文件>` 作者已实测为空，且排在 490 之前的串行计划（`573, 476, 478, 479, 480, 481, 482, 483`）均不修改这 5 个文件（`484`/`485` 在 490 之后才跑）。因此在本计划串行轮到你时，这 5 个文件相对 `002ae1f2` 的 diff 与工作区状态仍应为空、两个新文件仍应不存在、快照仍为 306 条且全部 `Find` 锚点恰好 1 次。下面任一条不满足都不要套用 `EDIT`，直接触发 **STOP #1**。

```bash
# plan490: drift-check
set -eu
SCOPE_PATHS="pkg/architecture/testdata/sqlite_sql_snapshot.json pkg/migrate/images.go pkg/migrate/images_test.go pkg/migrate/plan.go pkg/migrate/sessions.go"
git merge-base --is-ancestor 2be6d7c0db1226537f21f7fd8b8f8cfd22f92536 HEAD
test -z "$(git diff 002ae1f2 -- $SCOPE_PATHS)"
test -z "$(git status --porcelain -- $SCOPE_PATHS)"
test ! -e pkg/migrate/images.go
test ! -e pkg/migrate/images_test.go
test "$(grep -c '^func RunSource(' pkg/migrate/plan.go || true)" = "1"
test "$(grep -c '^func importOneSession(' pkg/migrate/sessions.go || true)" = "1"
test "$(grep -c '^func appendSessionDelta(' pkg/migrate/sessions.go || true)" = "1"
python3 - <<'PY'
import json
s = json.load(open('pkg/architecture/testdata/sqlite_sql_snapshot.json'))
assert isinstance(s, list) and len(s) == 306 and all(isinstance(x, str) for x in s), ('snapshot len', len(s))
assert s == sorted(set(s)), 'snapshot not sorted unique'
assert sum('FROM fb_messages m JOIN fb_sessions s' in x for x in s) == 0
sess = open('pkg/migrate/sessions.go').read()
plan = open('pkg/migrate/plan.go').read()
checks = [
    ('S1', sess, 'type SessionOutcome struct {\n\tSourcePath string\n\tTargetID   string\n\tTitle      string\n\tStatus     string\n\tReason     string\n\tMessages   int\n\tIsChild    bool\n}\n'),
    ('S2', sess, '\tproject, _, err := state.NewProjectStore(opts.DB, opts.AgentID).FindOrCreateByRoot(ctx, root, state.CreateProjectInput{ResourceAccess: true, ProjectType: state.ProjectTypeCoding})\n\tif err != nil {\n\t\toutcome.Status = StatusFailed\n\t\toutcome.Reason = err.Error()\n\t\treturn outcome, 0\n\t}\n\n\ttx, err := dbx.BeginTx(ctx, opts.DB, nil)\n'),
    ('S3', sess, '\tif err = insertSession(ctx, tx, opts, targetID, parentID, parsed, project); err == nil {\n\t\tvar inserted int\n\t\tinserted, err = insertRows(ctx, tx, targetID, parsed)\n'),
    ('S4', sess, '\tif opts.DryRun {\n\t\toutcome.Status = StatusUpdated\n\t\toutcome.Messages = len(newRows)\n\t\toutcome.Reason = ""\n\t\treturn outcome, len(newRows)\n\t}\n\ttx, err := dbx.BeginTx(ctx, opts.DB, nil)\n'),
    ('RunSource', plan, 'func RunSource(ctx context.Context, source string, opts *Options, progress func(Progress)) (*Report, error) {\n\tswitch Kind(strings.TrimSpace(strings.ToLower(source))) {\n\tcase "", KindClaude:\n\t\treturn RunClaude(ctx, opts, progress)\n\tcase KindCodex:\n\t\treturn RunCodex(ctx, opts, progress)\n\tcase KindWorkBuddy:\n\t\treturn RunWorkBuddy(ctx, opts, progress)\n\tcase KindQoderCN, KindQoder:\n\t\treturn RunQoder(ctx, Kind(strings.TrimSpace(strings.ToLower(source))), opts, progress)\n\tcase KindZCode:\n\t\treturn RunZCode(ctx, opts, progress)\n\tdefault:\n\t\treturn nil, fmt.Errorf("unknown migration source %q", source)\n\t}\n}\n'),
]
for name, src, anchor in checks:
    n = src.count(anchor)
    assert n == 1, (name, n)
print('ANCHORS_OK snapshot=306 find_anchors=5')
PY
START_BASE=$(git rev-parse HEAD)
case "$START_BASE" in *[!0123456789abcdef]* | "") echo "FAIL START_BASE not lowercase hex: $START_BASE" >&2; exit 1 ;; esac
test "${#START_BASE}" = "40"
printf 'START_BASE=%s\n' "$START_BASE"
echo "DRIFT_OK"
```

期望：退出码 0，输出含 `ANCHORS_OK snapshot=306 find_anchors=5`、一行 `START_BASE=<40位hex>`（本计划 dry run 起点处为 `2be6d7c0db1226537f21f7fd8b8f8cfd22f92536`）和最后一行 `DRIFT_OK`。**把 `START_BASE` 那行的值原样记下来**，用于上面提到的三个 `BASE=` 块替换。

## Status

- **Priority**: P2（收敛迁移会话图片的存储形状，消除重复 base64 与双形状读取成本）
- **Effort**: M（1 个 248 行新实现文件 + 4 处接线 + `RunSource` 汇总/回填 + 16 个新测试 + 官方快照再生）
- **Risk**: MED（往项目目录写附件文件、重写已导入迁移行的 `parts`；`os.Root` 根目录约束、先验后写、保留内联、CAS 更新四道防线防止丢字节与越界写）
- **Depends on**: 串行批次顺序排在 `573 → 476 → 478 → 479 → 480 → 481 → 482 → 483` 之后（其中 `476` 已包含在起点基线 `2be6d7c0` 内，Top Drift 断言 `2be6d7c0` 是 `HEAD` 祖先）；`484`、`485` 排在 490 之后。与 `483` 分工互补：`483` 的内联扫描保留不动（见 Maintenance），本计划**不删**它。
- **Category**: tech-debt / migration（migrate 写入的存储形状收敛）
- **Planned at**: commit `2be6d7c0db1226537f21f7fd8b8f8cfd22f92536`（dev，含 476；2026-12-30 全量源码复核与端到端 dry run）。原始草稿写于 `0b403f49`，本次刷新行号均指 `2be6d7c0`。

## Why this matters

`/migrate` 导入的会话图片被原样内联写进 `fb_messages.parts`（`{"type":"image","source":{"type":"base64","media_type":...,"data":...}}`）：

1. **存储与解析反复为同一批字节付费**：源转录里本来就有一份图片，内联 base64 又把体积放大并写进状态库每一行 `parts`；每次 `ParseMessage` / 转录加载都要解析这段 base64。
2. **同一事实两种存储形状**：原生/终端附件已经是 `file_reference`（行里只有路径引用），重放与历史图片门禁因此有引用与内联两条读取路径。把迁移图片的外部化收敛到写入路径（导入时外部化 + 已导入存量行回填），迁移行里的有效图片统一落成项目下的真实附件文件与 `file_reference`。
3. **重放兼容不改 `pkg/run`/`pkg/state`**：引用形状完全复用现有的 `state.FileReferencePartJSON` / `ParseMessageParts` / `ExtractFileRefInfos` / `rehydrateMessageFileMedia` 管线，`PathResolver` 把绝对路径 `file_id` 原样解析回来。

注意边界：`source.type == "url"` 的图片块没有本地字节可落盘；解码/嗅探不合格或写盘失败的 base64 块**有意保留内联**以免丢字节；compact 边界嵌套的 `ReplacementHistory` 图片也不在顶层块遍历内。因此 **`pkg/run/image_input.go` 里 plan 483 的内联扫描继续承担兜底职责，本计划落地后也不能删它**（见 Maintenance）。

## Current state（已逐行对照 `2be6d7c0` 源码核实）

### 入口 `RunSource`（`pkg/migrate/plan.go:160-175`）

当前 `RunSource` 直接 `return RunX(...)`，签名行 `func RunSource(ctx context.Context, source string, opts *Options, progress func(Progress)) (*Report, error)` 在 `:160`：

```go
func RunSource(ctx context.Context, source string, opts *Options, progress func(Progress)) (*Report, error) {
	switch Kind(strings.TrimSpace(strings.ToLower(source))) {
	case "", KindClaude:
		return RunClaude(ctx, opts, progress)
	case KindCodex:
		return RunCodex(ctx, opts, progress)
	case KindWorkBuddy:
		return RunWorkBuddy(ctx, opts, progress)
	case KindQoderCN, KindQoder:
		return RunQoder(ctx, Kind(strings.TrimSpace(strings.ToLower(source))), opts, progress)
	case KindZCode:
		return RunZCode(ctx, opts, progress)
	default:
		return nil, fmt.Errorf("unknown migration source %q", source)
	}
}
```

核实过的被调签名（全部在 `pkg/migrate/plan.go`）：`RunClaude`（`:427`）、`RunCodex`（`:521`）、`RunZCode`（`:657`）、`RunWorkBuddy`（`:770`）均为 `(ctx context.Context, opts *Options, progress func(Progress)) (*Report, error)`；`RunQoder`（`:853`）为 `(ctx context.Context, kind Kind, opts *Options, progress func(Progress)) (*Report, error)`。各 `RunX` 第一行就是 `if err := opts.validate(); err != nil { return nil, err }`（`opts == nil` 会在那里 panic 前由方法解引用，保持原调用语义即可；我们在后置块里额外写 `opts != nil` 守卫）。`Report`（`plan.go:12-42`）有 `Notices []string`（`:36`）与 `Sessions []SessionOutcome`（`:19`）。`PlanSource`（`:178`）是独立的预览分派，**本计划一个字都不改它**。`opts.validate()`（`:417`）只校验 `OnlyProject` 需要非空 `CurrentProjectRoot`。

### 导入写入点、ledger 与 DryRun 真相（`pkg/migrate/sessions.go`）

- `SessionOutcome`（`:158-167`）当前字段依次为：`SourcePath string`、`TargetID string`、`Title string`、`Status string`、`Reason string`、`Messages int`、`IsChild bool`。
- `importUnitsCapture`（`:240-345`）：
  - `opts.DryRun == true` 走 `:277-308` 的独立分支：只调 `sessionOutcomeFor` / `countSessionDelta` 做**读**判断并 append outcome 后 `continue`，**根本不会调用 `importOneSession` 或 `appendSessionDelta`**。所以 DryRun 下 `SessionOutcome.ImagesWritten` 恒为 0。
  - 非 DryRun 时若 ledger 命中（`:309` `hit` 为真）且 `sessionOutcomeFor` 报 `"already migrated"`（`!pending`），走 `appendSessionDelta`（`:315`）；fast path 指纹匹配且会话归属/绑定正常时 `fastPathOutcome`（`:354-376`）更早直接返回 `StatusSkipped`（reason `reasonUnchangedSinceLastRun`）——**已导入且未变的会话在第二次 `RunSource` 会被 ledger 跳过，不会重解析、不会重导入**。这就是回填必须直接查 `fb_messages` 而不能依赖重新导入会话的原因。
  - 在 ledger 存在之前的旧迁移会话（`hit == false` 且 `StatusSkipped`/`"already migrated"`）也只补记指纹（`:323-331`），同样不重写旧行——只能靠回填处理。
- `importOneSession`（`:607-667`）：`importProjectRoot(opts, parsed.Cwd)` 取根（`OnlyProject` 时取 `opts.CurrentProjectRoot`，否则取 `parsed.Cwd`），`root == ""` 直接跳过；随后 `state.NewProjectStore(...).FindOrCreateByRoot(...)` 拿 `project`（`:629`）；再之后才 `dbx.BeginTx(ctx, opts.DB, nil)`（`:636`）→ `insertSession` → `insertRows` → `recordUnit` → `Commit`。`insertSession`（`:868-888`）把 `project.Root` 写进 `fb_sessions.cwd`（`:877` 参数位置）并写 `origin = "migrated"`（`:878`）。
- `appendSessionDelta`（`:726-795`）：会话 id 变量就是 **`unit.TargetID`**（`outcome.TargetID`、查询 `migratedMessageIDsSelectSQL` 参数、`withdrawPlaceholders` 参数、`insertRowsFiltered` 的 `session_id` 参数 `tx` 调用 `:773`、`migratedSessionTouchSQL` 的 `targetID` 参数 `:776` 全部用 `unit.TargetID`）。过滤出 `newRows`（`:741-746`）与 `len(newRows) == 0` 早退之后，`:755` 是 `if opts.DryRun`（返回 `StatusUpdated`），`:761` 才是 `tx, err := dbx.BeginTx(...)`；非 DryRun 时 `:773` 调 `insertRowsFiltered(ctx, tx, unit.TargetID, newRows)` 把 `newRows` 写进库。`newRows` 是函数内新建的 slice（元素是值拷贝），就地改 `newRows[i].PartsJSON` 不会污染调用方的 `parsed.Rows`。`strings` 已在 `sessions.go` import 中使用。
- `Options`（`source.go:460-505`）有 `DryRun`、`Only []string`、`CurrentProjectRoot`、`OnlyProject`、`SourceRoot`（Claude 源目录即 `~/.claude` 那一层；`claudeRootAt(explicit)` 在 `source.go:316-322` 优先使用非空且存在的 `opts.SourceRoot`，优先于 `claudeRootOverride` 和 `CLAUDE_HOME`）、`Home`、`AgentID`、`AgentWorkspace`、`ConfigPath`、`DB *sql.DB`。`opts.now()`（`source.go:511`）对 nil `Now` 安全返回 `time.Now()`。

### 行内图片是怎么产生的（本计划不改 parser）

`pkg/migrate/parse.go:442-445` 对 Claude `base64` image 块调 `llm.ImageBase64(...)`；`codex_parse.go:425-431` 与 `workbuddy_parse.go` 同样产生不带 `SourcePath` 的 `llm.ImageBase64`。`state.MessagePartsJSON`（`pkg/state/usage.go:182-195`）因此写出内联 `map[string]any`：

```json
{"type":"image","source":{"type":"base64","media_type":"image/png","data":"..."}}
```

落库后 `row.PartsJSON` 是 `json.Marshal` 过的紧凑 JSON 数组（键按字典序排列，`:` 后无空格，形如 `"type":"image"`）。

### `file_reference` 的真实写入与读取形状（与 `llm.ContentPart` 区分）

持久化到 `parts` 列的不是 `llm.ContentPart` 结构体的 JSON（`llm.ContentPart` 的字段是 `Type`/`Text`/`MIMEType` 等内存字段，`file_reference` 不是它的序列化分支）。持久化形状由 `state.FileReferencePartJSON` 决定（`pkg/state/message_parts.go:105-131`）：

- `state.FileReferencePartJSON(fileID, label, mimeType)`（3 个 string 参数 → string）输出 `map[string]any` 经 `json.Marshal` 的对象：必有 `"type":"file_reference"` 和 `"file_id"`（trim 后字符串）；`label` 非空才写 `"label"`；`mime_type` 非空才写 `"mime_type"`。我们传入非空 `label` 和嗅探出的非空 `mime`，所以三个字段都在。
- 读者 1：`state.ParseMessageParts`（`message_parts.go:534`、`:577-597`）把 `file_reference` 折叠成一行 `llm.Text("[attachment] " + label或fileID + " (" + mime + ")")`（`mime_type` 非空时）。传了 `label` 与 `mime_type` 时精确为 `"[attachment] " + label + " (" + mimeType + ")"`。
- 读者 2：`state.ExtractFileRefInfos(partsJSON)`（`pkg/state/file_service.go:834` → `fileEntries` `:864-885`）返回 `[]state.FileRefInfo{FileID, Label, MIMEType}`，字段分别取自 `file_id`、`label`、`mime_type`。
- 重放：`pkg/run/transcript.go` 的 `rehydrateMessageFileMedia`（`:411` 起）用 `fileReferencePlaceholder(ref)`（`:547-562`，拼法与上面 `ParseMessageParts` 完全一致）匹配文本占位并替换；`PathResolver.ResolveFilePath`（`:331-338`）对绝对路径 `file_id` 原样返回 `(abs, true)`；user 行随后 `llm.ImageFile(absPath)`（`pkg/llm/llm.go:223`）按路径读字节并用 `ImageMIMEType` 嗅探。
- 嗅探函数 `llm.ImageMIMEType(path, data)`（`pkg/llm/llm.go:245-256`）只对 `data[:min(512,len(data))]` 调 `http.DetectContentType`，只返回 `"image/jpeg"`、`"image/png"`、`"image/gif"`、`"image/webp"` 四种之一或 `""`；**不做完整图片解码**（我们的 helper 也只调 `ImageMIMEType`，不调用 `image.Decode`）。

### 回填可复用的现有 store 方法与测试 DB 助手

- CAS 更新方法已存在：`(*state.SessionStore).UpdateMessagePartsIfUnchanged(ctx, q dbtx, rowID int64, partsJSON, previousPartsJSON string) (bool, error)`（`pkg/state/session_store.go:3547-3574`），底层 SQL `updateMessagePartsIfUnchangedSQL`（`:306-313`）已有 SQLite/MySQL（`?`）/PostgreSQL（`$1..$4`）三臂且已在快照里，带 `EXISTS (SELECT 1 FROM fb_sessions s WHERE s.id=fb_messages.session_id AND s.agent_id=?)` 租户归属检查。行为：CAS 更新行数 `>0` 返回 `(true, nil)`；`0` 行且行仍属本 agent（如并发改过 `parts`）返回 `(false, nil)`（`messageRowOwnershipError` `:3611` 对 owned session 返回 nil error）；真 SQL/权限错误才返回非 nil `error`。`state.NewSessionStore(opts.DB, opts.AgentID)`（`:832`）会 trim `agentID`，`s.AgentID()`（`:851`）返回 trim 后值。repo 现有先例 `pkg/memory/citation_backfill.go:153` 正是直接在文件/字节准备之后、事务外调 `store.UpdateMessagePartsIfUnchanged(...)` 做 CAS，避免长事务持写锁。
- `dbx.SQL.For(d)` 与 `dbx.DialectOf(opts.DB)`：`state.Open`/`OpenFromConfig` 已调 `dbx.Register`（`pkg/state/db.go:79`、`:165`）注册方言，`dbx.DialectOf(opts.DB)` 在 SQLite/MySQL/Postgres 上分别返回对应 `dbx.Dialect`，与 `sessions.go:673`、`:732` 的现有用法一致。测试里的临时 SQL 用 `dbx.Rebind(dbx.DialectOf(opts.DB), ...)` 改写占位符（repo 测试标准写法，见 `sessions_test.go:272`、`:603`；`dbx.Rebind` 对 Postgres 把单引号字符串外的 `?` 改成 `$1,$2,...`）。
- `state.OpenStateForTest(ctx, absSQLitePath)`（`pkg/state/db.go:288-297`，env 常量 `testDatabaseURLVar = "FOREBRAIN_TEST_DATABASE_URL"` 在 `:279`）：未设该 env 时就是 `Open(ctx, absSQLitePath, nil)` 的本地 SQLite 文件；设为 `mysql://...` 或 `postgres://...` 时按 `sha256(absSQLitePath)` 前 8 字节十六进制算出独立库名 `fbt_<16hex>` 并 `DROP`/`CREATE` 新库后 `OpenFromConfig`（自动建齐 schema 与迁移），**每个不同的 `absSQLitePath` 得到服务器上独立的新库**。`OpenStateForTest` 与 `Open` 都自动建 schema（含 `fb_sessions`、`fb_messages`、`fb_projects`、`fb_migration_units` 等全部表）。
- `pkg/migrate/sessions_test.go` 的现成测试助手（BASE 已有符号，可直接复用）：
  - `buildFixtureHome(t) *fixtureHome`（`sessions_test.go:50`）
  - `(*fixtureHome).options(t, dryRun) *Options`（`sessions_test.go:114-145`）：内部 `:116` **正是调 `state.OpenStateForTest(context.Background(), filepath.Join(t.TempDir(), "state.db"))`** 打开 DB（因此默认跑 SQLite、设 `FOREBRAIN_TEST_DATABASE_URL` 时自动跑服务器 scratch 库），配置 `AgentID: "main"`、独立 `Home`/`AgentWorkspace`/`ConfigPath` 并用 `seedMigrateSections` 播种（注释明确写明跨三种方言安全）。我们的测试复用它拿到配好的 DB 与目录，再覆写 `opts.SourceRoot` 指向自建的干净源目录并设 `opts.Only = []string{"sessions"}`，无需 `stubClaudeRoot` 全局变量（`claudeRootAt` 优先看 `SourceRoot`）。
  - `encodeProjectPath(path string) string`（`assets.go:82`）把真实项目目录转成 Claude `projects/<encoded>` 目录名。`discoverClaude(root)`（`claude.go:128-172`）遍历 `<root>/projects/<encoded>/*.jsonl` 即可发现会话；JSONL 用户行最小必需字段与 `testdata/session.jsonl` 一致（`type:"user"`, `uuid`, `timestamp` RFC3339, `cwd`, `sessionId`, `message:{role:"user",content:[...]}`，缺 `timestamp`/`cwd` 等会导致行不映射或根回退，我们全部写齐）。目标会话 ID 从 `report.Sessions` 的 `outcome.TargetID` 读取，不靠猜 `"cli-"` 前缀（虽然 `claudeSessionTarget` 在 `sessions.go:476` 确实是 `"cli-" + sessionID`）。
  - `testdata/session.jsonl` 自身的 `u-u4` 行是 `aGk=`（解码为 `"hi"` 的非图片字节），所以迁移后仍保留内联；本计划从不修改 `testdata/` 文件，也绝不把 `aGk=` 当成外部化成功。

### 三条表结构与跨方言事实（已从三份 schema 文件核对）

- `fb_messages`：`id` 在 SQLite 为 `INTEGER PRIMARY KEY AUTOINCREMENT`、MySQL 为 `BIGINT ... AUTO_INCREMENT`、Postgres 为 `BIGINT GENERATED BY DEFAULT AS IDENTITY`（三方言扫描进 `int64` 都安全）；`session_id` NOT NULL；`role` CHECK 限定枚举；`parts` 为 `TEXT`/`LONGTEXT NOT NULL DEFAULT '[]'`（`schema.sql:114`、`schema_mysql.sql:163`、`schema_postgres.sql:169`）；`message_id TEXT NOT NULL DEFAULT ''`（三方言均 NOT NULL）。表定义在 `schema.sql:107-129` 结束，没有其它无默认值 NOT NULL 列。
- `fb_sessions`：`id` 主键、`agent_id` NOT NULL、`origin` NOT NULL `CHECK (origin IN ('native','migrated'))`、`cwd` 三方言均 `TEXT NOT NULL DEFAULT ''`（`schema.sql:86`、`schema_mysql.sql:104`、`schema_postgres.sql:99`）。schema 文件中没有针对 `fb_sessions` 的 DDL `TRIGGER`。
- 因此回填 SQL 只需要标准 `JOIN`/`WHERE`/`LIKE`/整数比较/`ORDER BY ... LIMIT 200`，**不使用任何 SQLite/MySQL/PG 专有 JSON 函数**：`LIKE` 粗筛后在 Go 里用 `encoding/json` 精确解析判断，方言差异只剩占位符（`dbx.SQL` 三臂显式写出 `?` 与 `$1,$2`）。全部列非 NULL 所以 `Scan` 进 `string`/`int64` 不会撞 NULL 扫描错误。

### SQL 快照与架构守卫

- `scripts/sqlite-sql-snapshot/main.go`：flags 是 `-root`（默认 `"."`）与 `-out`（默认 `pkg/architecture/testdata/sqlite_sql_snapshot.json`），从仓库根运行 `go run ./scripts/sqlite-sql-snapshot -root . -out <path>`（本计划统一加 `-tags fts5` 运行）即可。它调用 `architecture.SQLiteStatements(root)`（`pkg/architecture/sqlite_sql.go:45` → `sqliteStatementScan` `:67-132`），只扫 `pkg/` 下非 `_test.go` 的 `.go` 文件，收集 `dbx.SQL` 复合字面量的 **`SQLite:` 臂字符串字面量**与裸字符串查询实参，放进 `map[string]bool` 去重后 `sort.Strings` 排序，`json.MarshalIndent(stmts, "", "  ")` 加一个换行写出。`_test.go` 和 `pkg/state/dbx` 不在扫描范围。
- 当前 `pkg/architecture/testdata/sqlite_sql_snapshot.json` 是 **306** 个字符串的已排序无重复 JSON 数组（作者用 `len(json.load(...)) == 306` 实测）。`updateMessagePartsIfUnchangedSQL` 的 SQLite 臂**已在 306 条里**，所以复用 `UpdateMessagePartsIfUnchanged` 不新增快照条目；新增的只有 `images.go` 里两条新 `dbx.SQL` 的 `SQLite:` 臂 → 再生后 **308 = 306 + 2**。
- `pkg/architecture` 全量测试包含：`TestSQLiteStatementsUnchanged`、`TestStatementsHaveDialectArms`（新 SQL 必须写 `dbx.SQL` 三臂，不能给查询调用传裸 SQL 字符串字面量）、`TestEveryDBXSQLArmIsFilled`（三臂都非空）、`TestNoBareHandleWrites`（只匹配 4 个特定写形状 regex，见 `dialect_coverage.go:625-646`，不匹配我们的 SELECT 与 `UpdateMessagePartsIfUnchanged`）、`TestFanOutOnlyShrinks`（`cache_test.go:220` `"migrate": {current: 8, target: 8}`；`images.go` 新 import 的 `llm`/`state`/`dbx` 三个包早已被 `parse.go`/`sessions.go` 非测试代码 import，`images_test.go` 用的包也全已被现有测试 import，包级 fan-out 不变）、`TestImportsAreGroupedStdlibFirst`（`cache_test.go:1409`：stdlib 一组、第三方/本模块包一组，两组之间恰好一个空行）、`TestFileNamesHaveAtMostTwoUnderscores`（`images.go` 0 个、`images_test.go` 1 个下划线）。**不要运行 `scripts/package-graph.sh`，`graph.json` 保持零 diff**。

## Commands you will need

| 用途 | 命令 | 期望成功结果 |
|---|---|---|
| 依赖准备（离线） | 见 Git workflow 的 `bootstrap` 块 | `BOOTSTRAP_OK`，`git status --porcelain` 空 |
| 格式检查 | `gofmt -l pkg/migrate`（或本计划 4 个 `.go` 文件） | 无输出 |
| 静态检查 | `go vet -tags fts5 ./pkg/migrate` | 退出码 0，无错误输出 |
| 迁移包测试 | `go test -tags fts5 ./pkg/migrate -count=1` | `ok`，退出码 0 |
| 聚焦图片/回填/会话导入竞态测试 | 见下方 `step0-race-baseline`（基线 5 个）、`s3-green-verify`（新 16 个）与 `precommit-migrate-race`/`done-gates-race`（21 个）代码块 | `ok`，`-list` 与顶层 PASS 数精确相等、0 `DATA RACE` |
| 架构门（快照/方言/fan-out/import 分组/文件名） | `go test -tags fts5 ./pkg/architecture -count=1` | `ok`，退出码 0 |
| 方言静态守卫 | `bash scripts/test-db.sh check` | 退出码 0，输出 `engine arms: 13 rows, ...` |

上面所有 `go` 命令实际运行都走各步骤里自包含的 bash 块（已带 `PKG_CONFIG_PATH`、`CGO_ENABLED=1`、`GOPROXY=off`、临时 `FOREBRAIN_HOME`/`GOTMPDIR` 和 `-tags fts5`）。涉及筛选测试名的命令见各 Step 的 fenced bash 块（不在表格里写 `-run`）。本机 Docker 不可用，**绝不运行** `scripts/test-db.sh up` / `scripts/test-db.sh all` 或任何 `docker` 命令。

## Scope

**In scope（你唯一允许修改、stage、commit 的 5 个文件，下面是 `LC_ALL=C sort` 后的精确顺序）**：

1. `pkg/architecture/testdata/sqlite_sql_snapshot.json` — **仅由官方生成器 bash 块再生**（306 → 308 条，+2）；绝不用 `edit_file` 手工改
2. `pkg/migrate/images.go` — **新建**（`NEWFILE` in `s2`）：2 条三臂 `dbx.SQL`、`safeSegment`、`stringField`、`externalizeRowImages`、`externalizeSessionImages`、`backfillInlineImages`
3. `pkg/migrate/images_test.go` — **新建**（`NEWFILE` in `s1`，随后 `EDIT` in `s3`）：共 16 个测试（`s1` 2 个行为测试 + `s3` 14 个单元/集成测试）及配套测试助手
4. `pkg/migrate/plan.go` — 1 个 `EDIT`（`s2`）：`RunSource` 分派后非 DryRun 汇总回填与非重复计数 Notice
5. `pkg/migrate/sessions.go` — 4 个 `EDIT`（`s2` S1–S4）：`SessionOutcome` 加 `ImagesWritten`/`ImagesKept` 两字段，`importOneSession` 与 `appendSessionDelta` 在事务外调用外部化

**Out of scope（一个字符都不要改，也不得 stage/commit）**：

- `plans/**`（含 `plans/README.md` 与本计划文件）——advisor 专属。
- `pkg/run/**`（包括 plan 483 的 `pkg/run/image_input.go`、`image_input_test.go` 与 `transcript.go`）——483 的内联扫描保留原样；重放管线已能读 `file_reference`。
- `pkg/architecture/testdata/graph.json`、`pkg/architecture/cache_test.go`（`fanOutBudgets` 绝不改）、`pkg/architecture/*` 其它任何文件与脚本、`scripts/package-graph.sh`。
- `pkg/state/**`（不加导出函数、不改 SQL、不改 schema）、`pkg/llm/**`、三个 parser（`pkg/migrate/parse.go`、`codex_parse.go`、`workbuddy_parse.go` 保持原样——外部化在解析成 `PartsJSON` 之后做，parser 一行不改）、`pkg/migrate/assets.go`/`ledger.go`/`toolmap.go`/`source.go`/`claude.go`。
- `PlanSource` 预览输出、`scripts/test-db.sh`、`third_party/silk`（tracked，保持不动）、`.git/`、`third_party/`（Bootstrap 建的平台内部 symlink 被 `.gitignore` 忽略，但也不要 `git add` 它们）。
- 行为层面不做的改动：不下载 URL 图片、不改写 `origin='native'` 会话的行、不递归改写 compact 边界嵌套 `ReplacementHistory` JSON 内部的图片、不加附件清理/删除逻辑、不改公开签名。

## Git workflow

- 工作区：在被派发的隔离 worktree 内执行（分支与 worktree 由派发方从起点 HEAD 创建好）；全程不要 `git push`、不要 merge/rebase 回别的分支、不要改 `dev`。
- **只产生 1 笔提交**：所有代码、测试和官方再生快照在 Step 1–4 全部转绿后，在 Step 5 一次性 `git commit -s` 提交（红测试阶段**绝不 commit**）。不要 `git commit --amend` 任何已有提交、不要 `--no-verify`。
- 提交信息：Conventional Commits 小写标题（≤100 字符、结尾无句点），正文 `Why:`/`What:`/`Verification:`，footer 恰一条 `Executed-by: qoqo/Kimi-K3.2-Flash@max`（这是预期 footer；若你自己的 UI footer 模型/effort 与此不同，把 heredoc 里的这一行同步换成你 footer 的 `Model@Effort`——绝不能用内部名 `kmodel`），`git commit -s` 自动追加 `Signed-off-by: wubin1989 <328454505@qq.com>`。脚本会用 `scripts/check-commit-message.sh` 校验并断言 `Signed-off-by` 1 次、`Executed-by` 1 次、`kmodel` 0 次。
- 带字面量 `BASE=2be6d7c0db1226537f21f7fd8b8f8cfd22f92536` 的 bash 块共 3 个（`precommit-static-arch`、`commit-one`、`done-scope`）：若 Drift 记录的 `START_BASE` 不同，把该块的 `BASE=` 行替换成 `BASE=<START_BASE>` 再运行。

**Bootstrap（先跑这一块，为 worktree 准备被 gitignore 的 cgo 依赖与 `dist`；幂等，可安全重复跑）**：

下面脚本建 `third_party/libtokenizers` 与 `third_party/pdfium` 真实目录，只对 `$MAIN` 里存在的具名平台子目录（`darwin_amd64 darwin_arm64 windows_amd64 linux_amd64 linux_arm64`）且本地尚不存在的路径做 `ln -s`（绝不 `*` 通配链接、绝不碰 `$MAIN` 里遗留的自指 `libtokenizers` symlink、绝不把顶层目录做成 symlink），绝不触碰 tracked 的 `third_party/silk`，把 `$MAIN/pkg/gateway/dist/.` 拷进 `pkg/gateway/dist/`，最后断言 `git status --porcelain` 为空。

```bash
# plan490: bootstrap
set -eu
MAIN="$(git rev-parse --path-format=absolute --git-common-dir)"
MAIN="${MAIN%/.git}"
test -d "$MAIN/third_party/silk"
test -d third_party/silk
mkdir -p third_party/libtokenizers third_party/pdfium
for sub in libtokenizers pdfium; do
  for p in darwin_amd64 darwin_arm64 windows_amd64 linux_amd64 linux_arm64; do
    if [ -d "$MAIN/third_party/$sub/$p" ] && [ ! -e "third_party/$sub/$p" ]; then
      ln -s "$MAIN/third_party/$sub/$p" "third_party/$sub/$p"
    fi
  done
done
mkdir -p pkg/gateway/dist
cp -R "$MAIN/pkg/gateway/dist/." pkg/gateway/dist/
test -d third_party/silk/internal
test -z "$(git status --porcelain)"
echo "BOOTSTRAP_OK"
```

期望：退出码 0，最后一行 `BOOTSTRAP_OK`（接着跑顶部 `drift-check` → `DRIFT_OK`）。

## Approach

### 1. 落盘路径、文件名与引用 JSON（逐字规则）

- **目录**：`<root>/.forebrain/attachments/migrated/<safeSegment(targetID)>/`，其中 `<root>` 在首次导入取 `project.Root`（`FindOrCreateByRoot` 返回的规范根）、在 delta 追加取 `fb_sessions.cwd`（导入时写入的就是 `project.Root`）、在回填取 `fb_sessions.cwd`。`safeSegment` 只保留 ASCII `[a-zA-Z0-9._-]`、其余字符换 `_`、去掉前导 `.`、截到 64 字节、空则退回 `"msg"`（全部是 ASCII 所以按字节截断不会切碎 UTF-8；`".."` 会变 `"msg"`，`"../evil"` 会变 `"_evil"`，永远不可能产出含分隔符或 `.`/`..` 的路径段）。
- **文件名**：`<safeSegment(row.MessageID)>-<块下标 i>-<sha256(data) 前 4 字节的 hex>.<ext>`；`ext` 由**嗅探出的** `mime` 查表（`image/png`→`png`、`image/jpeg`→`jpg`、`image/gif`→`gif`、`image/webp`→`webp`）。文件名带内容哈希前缀，天然让同长度不同内容的字节落到不同文件名。
- **占用冲突绝不覆盖**：目标相对路径已存在时先用 `rroot.ReadFile` 读出比较——`bytes.Equal(existing, data)` 相等就直接复用该文件（幂等，不重写、不改 mtime）；若已存在但内容**不同**（例如预先放置的同长度不同内容文件或哈希前缀碰撞），换带 `-1` 到 `-15` 后缀的候选路径继续找（找到空位用临时文件 `rroot.WriteFile` + `rroot.Rename` 写入，或找到内容完全相同的已有文件复用）；最多试 16 个候选仍不行就保留内联 `kept++`。**任何情况下都不覆盖内容不同的已有文件，也不把别的字节指给本行。** `label` 取最终 `filepath.Base(chosen)`，保证即使消歧改名后 `label` 仍严格等于 `file_id` 的 basename。
- **引用 JSON**：`parts[i] = json.RawMessage(state.FileReferencePartJSON(filepath.Join(root, chosen), filepath.Base(chosen), mime))`，其中 `filepath.Join(root, chosen)` 是 `<root>` 下的绝对路径，`mime` 是 `llm.ImageMIMEType` 嗅探出的值。非图片块与非 base64 图片块的 `json.RawMessage` 原样放回数组，不改内容；写回 `row.PartsJSON` 时用 `json.Marshal(parts)`。

### 2. 四道安全硬规则与边界语义（全部由 `s3` 测试钉住）

1. **任何失败保留该块内联且只把 `kept` 加一，绝不丢字节、绝不让导入因图片失败而失败**：base64 解码失败、解码后为空、`llm.ImageMIMEType` 返回 `""`（例如 `aGk=` 解码成 `"hi"` 被嗅探为 `text/plain`，`mime == ""`）、`media_type` 去空白转小写后不以 `image/` 开头、`ensureDir` 失败、`WriteFile`/`Rename` 失败或候选耗尽——全部走 `kept++; continue`，`row.PartsJSON` 保持原样（除非该行另有其它图片成功外部化）。
2. **`source.type != "base64"` 的块（含 `url`）与非 `image` 块直接 `continue`**：不计 `written`、也不计 `kept`，字节与 JSON 完全不动；全是 url 图的一行返回 `w=0, k=0` 且不建任何目录。
3. **根目录必须先已存在且是绝对路径目录，绝不凭空建项目根**：`ensureDir` 惰性执行一次（一行内第一张图要落盘时才跑，所以全是坏图或全是 url 图时**连 `.forebrain` 都不会创建**）。先检查 `root != "" && filepath.IsAbs(root)` 与 `os.Stat(root)` 成功且 `st.IsDir()`，然后 `os.OpenRoot(root)` 拿到 `*os.Root`（`rroot`），非 DryRun 时只在 `rroot` 上执行 `MkdirAll(relDir, 0o755)`（整个 `images.go` 里 `MkdirAll` 字样**只出现这一次**，注释里也不写这个词）。
4. **所有文件系统写入/读取/重命名都通过 `*os.Root` 根句柄（`os.OpenRoot`）完成，不靠 `EvalSymlinks` 字符串前缀的 check-then-act**：Go 的 `os.Root` 在 `openat` 层拒绝逃逸出根目录的符号链接。作者已实测：当 `.forebrain/attachments/migrated`、`.forebrain/attachments` 或 `.forebrain` 是指向根外目录的 symlink 时，`r.MkdirAll(relDir, ...)` 直接返回 `path escapes from parent` 错误（即使根外预先建好了 `<targetID>` 子目录也一样拒绝，`WriteFile` 同样拒绝），于是 `ensureDir` 返回 false、行保留内联、根外目录零文件写入。这比原来的 `EvalSymlinks` 前缀比较更强且没有 TOCTOU 窗口。
- **MIME 一致性规则（钉在测试里）**：声明的 `media_type` 只做 `image/` 前缀门槛；落盘扩展名与写入 `mime_type` 一律用**字节嗅探结果** `mime`（例如声明 `image/png` 但实际是 JPEG 字节 → 存成 `.jpg`、`mime_type: "image/jpeg"`；声明 `application/pdf` 即使是 PNG 字节也保留内联 `kept++`）。`ImageMIMEType` 只嗅前 512 字节不解码完整图片，所以测试里 PNG/JPEG/GIF 用 stdlib 编码器生成真实字节，WebP 用可被 `http.DetectContentType` 识别为 `image/webp` 的最小 RIFF 头（`"RIFF"` + 4 字节长度 + `"WEBPVP8 "`，作者实测 `http.DetectContentType` 返回 `image/webp`）。
- **DryRun 语义**：`externalizeRowImages(..., dryRun=true)` 对可外部化的块返回 `w`（表示「将外部化多少个」，供 helper 级语义统计）且**不建目录、不写文件、不改 `row.PartsJSON`**；不可外部化的块仍计 `kept`。而 `RunSource` 在 `opts.DryRun` 时**根本不调用** `backfillInlineImages`、也不追加任何图片 Notice；`importUnitsCapture` 的 dry 分支本来就不调用 `importOneSession`/`appendSessionDelta`。因此端到端 DryRun 零文件写入、零 DB 写入、零图片相关新 Notice（`TestBackfillSessionsDryRunNeverWritesFilesOrDB` 钉住这一点）。

### 3. 导入接线（`sessions.go` S1–S4）

- **S1**：`SessionOutcome` 末尾加 `ImagesWritten int` 和 `ImagesKept int`（gofmt 列对齐已算好，`gofmt -l` 为空）。全文件不含提及这两个名字的注释，因此 `grep -c 'ImagesWritten' pkg/migrate/sessions.go` 精确等于 **3**（字段声明 1 行 + 两个赋值行各 1），`ImagesKept` 同理精确等于 **3**。
- **S2 / S3（`importOneSession`）**：在 `FindOrCreateByRoot` 成功之后、`dbx.BeginTx` **之前**（文件 I/O 不进写事务，避开 `_txlock=immediate` 全局写锁窗口）：
  `rowsCopy := append([]parsedRow(nil), parsed.Rows...)` 拷贝行 slice（值拷贝 struct，改 `rowsCopy[i].PartsJSON` 不动调用方 `parsed.Rows`），调 `outcome.ImagesWritten, outcome.ImagesKept = externalizeSessionImages(project.Root, targetID, rowsCopy, opts.DryRun)`。随后用浅拷贝 `parsedToWrite := *parsed; parsedToWrite.Rows = rowsCopy` 传给 `insertSession` 与 `insertRows`（`parsedToWrite` 的其它聚合字段与原 `parsed` 完全一致），失败路径与成功路径都通过既有 `outcome` 返回，函数签名与原有返回值不变。
- **S4（`appendSessionDelta`）**：放在 `if opts.DryRun` **之前**（`len(newRows) == 0` 早退之后，空增量不做任何事）：
  `sessionCwd` 初始 `""`，用 `opts.DB.QueryRowContext(ctx, migratedSessionCwdSelectSQL.For(dbx.DialectOf(opts.DB)), unit.TargetID, strings.TrimSpace(opts.AgentID)).Scan(&sessionCwd)` 查询（`err != nil` 时把 `sessionCwd` 置回 `""`），然后 `outcome.ImagesWritten, outcome.ImagesKept = externalizeSessionImages(sessionCwd, unit.TargetID, newRows, opts.DryRun)`。会话 ID 统一用 `unit.TargetID`（与 `insertRowsFiltered` 写入的 `session_id` 以及 `fb_sessions.id` 一致）；取不到 `cwd` 或为空时 helper 按规则保留内联并计 `kept`。随后非 DryRun 的 `:773` `insertRowsFiltered(ctx, tx, unit.TargetID, newRows)` 原样写 `newRows`（已是外部化后的 `PartsJSON`）。

### 4. 回填（`backfillInlineImages`）设计

- SQL 常量 `migratedInlineImageRowsSelectSQL`（`dbx.SQL` 三臂齐全）：

```text
SQLite/MySQL: SELECT m.id, m.session_id, m.message_id, m.parts, s.cwd FROM fb_messages m JOIN fb_sessions s ON s.id = m.session_id WHERE s.agent_id=? AND s.origin='migrated' AND m.parts LIKE '%"type":"image"%' AND m.id>? ORDER BY m.id LIMIT 200
Postgres:     SELECT m.id, m.session_id, m.message_id, m.parts, s.cwd FROM fb_messages m JOIN fb_sessions s ON s.id = m.session_id WHERE s.agent_id=$1 AND s.origin='migrated' AND m.parts LIKE '%"type":"image"%' AND m.id>$2 ORDER BY m.id LIMIT 200
```

  另一条 `migratedSessionCwdSelectSQL` 三臂为 `SELECT cwd FROM fb_sessions WHERE id=? AND agent_id=?`（Postgres 用 `$1`/`$2`）。所有 `.For(dbx.DialectOf(opts.DB))` 取对应方言字符串，参数顺序严格对应 `agentID` 再 `lastID`（Postgres `$1`=agent、`$2`=lastID）或 `unit.TargetID` 再 `agentID`（`$1`=id、`$2`=agent）。
- **键集分页（keyset pagination）防漏行也防死循环**：每批 `LIMIT 200`，按 `m.id > lastID ORDER BY m.id` 前进，`lastID` 对批内每一行都推进（**不管该行是成功 CAS、保留内联还是保持原样**）。因此像 `aGk=` 这种永远保留内联、永远匹配 `LIKE` 预筛的行也不会让下一页重复扫到它造成死循环；CAS 不修改 `m.id`，更新过的行从后续页的 `WHERE` 里自然消失也不会跳过未处理行。`len(batch) < 200` 时处理完该批即返回。`ctx.Err() != nil` 立即中断返回错误；`rows.Scan` 后立即处理但**先 `rows.Close()` 再循环写库**（每批读完先收集进 `batch` slice 并关闭 `rows` 与检查 `rows.Err()`，不在游标未关时执行写操作——这对 MySQL 连接尤其必要）。
- **事务外逐行 CAS**：文件外部化在 `externalizeRowImages` 内完成（写盘在事务外），随后用 `store.UpdateMessagePartsIfUnchanged(ctx, opts.DB, r.id, pr.PartsJSON, r.parts)`（复用现有三臂 SQL 与 `EXISTS` 归属检查）按旧 `parts` 字节做 compare-and-swap。`pr.PartsJSON == r.parts || w == 0` 时不发 UPDATE，只累加 `k`。CAS 返回 `!ok` 或 `uerr != nil` 时不覆盖并发写者：`kept += w + k`（未落库的外部化块实际还留在库里，计入剩余内联是诚实的；已写盘的孤儿附件文件无害留盘），`uerr != nil` 时记第一个 `firstErr` 并继续扫完其余行，最后连同 `firstErr` 一起返回。
- **范围只限 `origin='migrated'` 且属于本 `opts.AgentID` 的会话**：`origin='native'` 的原生会话即使行里有内联图片也绝不会被 `SELECT` 选中（测试里显式把一行 `origin` 改成 `'native'` 并放入有效内联 PNG 验证一个字节不动）。

### 5. `RunSource` 分派、回填与 Notice 的非重复计数语义

`plan.go` 只改 `RunSource` 一个函数（`EDIT` 块整函数替换，签名行与 5 个 case 表达式逐字保留）：

- `var report *Report; var err error`，5 个分支分别改为 `report, err = RunX(...)`（`KindQoderCN, KindQoder` 分支仍传 `Kind(strings.TrimSpace(strings.ToLower(source)))`），`default` 仍 `return nil, fmt.Errorf("unknown migration source %q", source)`。
- 紧跟 `if err != nil || report == nil { return report, err }`：今天 `RunSource` 写的是 `return RunClaude(...)` 等直接返回被调函数的 `(*Report, error)`，所以失败时返回 `report, err`（包括非 nil 的部分 `report` 与非 nil `err` 组合）与旧行为**逐字等价**，绝不把 `report` 改成 `nil`、也绝不吞掉 `err`。只有 `err == nil` 且 `report != nil` 才继续走回填。
- 再进 `if opts != nil && !opts.DryRun`（非 DryRun 才跑回填）：
  1. 累加 `importWritten`：只累加 `outcome.Status == StatusMigrated || outcome.Status == StatusUpdated` 的 `outcome.ImagesWritten`（`StatusFailed` 的事务回滚了不算落库外部化；ledger 跳过的 `StatusSkipped` 为 0；DryRun 的 `ImagesWritten` 虽为 0 但也已整体被 `!opts.DryRun` 挡在外面）。
  2. `backfillWritten, backfillKept, backfillErr := backfillInlineImages(ctx, opts)`。若 `backfillErr != nil`，向 `report.Notices` 追加 `"image backfill incomplete: "+backfillErr.Error()`，函数最后仍 `return report, nil`（导入报告已产出不作废，问题如实写进 Notice）。
  3. 当且仅当 `importWritten+backfillWritten > 0` 时追加**一行**汇总 Notice：
     `fmt.Sprintf("migrated images: externalized %d, kept inline %d", importWritten+backfillWritten, backfillKept)`。
     - **externalized 为什么不会双算**：导入时已外部化的块在落库行里已是 `file_reference` 而不再是 `"type":"image"`，紧随其后的回填 SELECT 不会把它们当图片块再外部化一次；回填只统计 CAS 成功落库的行里新外部化的块数 `bw`。所以 `importWritten + backfillWritten` 恰好是本次运行真实外部化的图片块总数。
     - **kept inline 为什么取 `backfillKept` 而不取导入 `kept` 之和再加回填 `kept`**：一行里若有 1 张好 PNG 和 1 个坏块 `aGk=`，导入时好 PNG 外部化、`ImagesKept=1`；这行落库后仍含 `"type":"image"`（坏块），回填会再看到它并计 `kept=1`。如果 Notice 用导入 `kept` 加回填 `kept` 就会把这个仍内联的坏块算成 2 个。而**回填在导入完成后对全库仍含 `"type":"image"` 的本 agent 迁移行做了一遍扫描，它的 `kept` 正是当前仍留在内联的 base64 图片块总数**（对混合行也算 1 次，且 ledger 跳过的旧行也包含在内）。因此 Notice 里的 `kept inline` 只取 `backfillKept`，得到精确无重复的结果：`TestBackfillSessionsReportsNonDuplicatedImageTotals` 断言 `ImagesWritten==1, ImagesKept==1`（outcome 字段各自如实计）且 Notice 精确含 `"migrated images: externalized 1, kept inline 1"`（绝不是 `kept inline 2`）。
     - 0 张图片被外部化时不发汇总 Notice（例如只有 `aGk=` 的导入完全不会多一行 `"externalized 0"` Notice），保持无图片导入与既有 Notice 断言完全兼容。`plan.go` 中 `"migrated images: externalized"` 字面量**恰好出现 1 次**（Done grep == 1）。
  - `opts.DryRun == true` 或 `err != nil` 时不进该分支：DryRun 零文件写入、零 DB 写入、不追加任何 `"migrated images:"` 或 `"image backfill"` Notice（`!opts.DryRun` 守卫若被删掉，DryRun 会对库中存量内联行跑出 `backfillWritten=1` 并追加汇总 Notice，测试中的 Notice 断言立即变红——作者已用变异验证这一点）。

## Test plan

全部 16 个新测试都在 `pkg/migrate/images_test.go`（同包 `package migrate`，可用包内未导出符号 `parsedRow` 等）。测试名都不含下划线；所有回填端到端测试以 `TestBackfillSessions` 开头（同时匹配 `scripts/test-db.sh` migrate arm 的 `Codex|Sessions|LSP` 片段里的 `Sessions`）；另外 16 个全部在 `done-live-db` 的直接 URL `-run` 正则里显式覆盖。所有测试都不调用 `t.Parallel()`、不使用 `t.Run` 子测试（因此 `-v` 日志里顶层 `--- PASS:` 行数就是精确顶层测试数，且全部避免并发改环境竞争）；所有需要 DB 的测试都经 `fixture.options` 内部的 `state.OpenStateForTest` 开库（每条测试独立 `t.TempDir()` → 服务器上独立 `fbt_` scratch 库），纯文件 helper 测试直接用 `t.TempDir()`。在 SQLite 默认与 MySQL/PG 服务器上 16 个测试都应 `PASS`、**零 `SKIP`**（非 root 运行；只有 `os.Geteuid()==0` 或 `os.Symlink` 返回 `os.ErrPermission` 这两个真实环境权限原因才允许对应测试 Skip，而 `done-live-db` 在服务器腿断言 `SKIP == 0` 正是防止环境假覆盖）。

| 测试 | 所在组 | 钉住什么 |
|---|---|---|
| `TestRunClaudeExternalizesTheImagesItImports` | `s1` | `RunSource` 导入内联真 PNG 后 DB `parts` 变 1 个 `file_reference`（精确键 `type/file_id/label/mime_type`）、无 `"type":"image"`、不含原 base64、落在 `<cwd>/.forebrain/attachments/migrated/<targetID>/` 下唯一 `.png` 且字节逐字相等、text 块不变、`ParseMessageParts` 占位精确为 `[attachment] <label> (image/png)`、Notice 精确含 `externalized 1, kept inline 0`、二次 `RunSource` 幂等；额外用不带回填的 `RunClaude` 单独钉住首次导入外部化本身（防回填掩盖导入失效） |
| `TestBackfillSessionsRewritesAnAlreadyImportedRow` | `s1` | 先 `RunSource` 导入（ledger 已记录），SQL `UPDATE` 把行 `parts` 重置为内联 PNG 并删掉已落盘附件目录模拟 legacy 内联行；第二次 `RunSource` 会话被 ledger `StatusSkipped` 跳过但回填把该行外部化并重建磁盘文件、Notice 精确 `externalized 1, kept inline 0` |
| `TestExternalizeRowImagesWritesReferenceAndPreservesOtherParts` | `s3` | 单行 text+PNG+text：其它块原始 JSON 逐字节不变、引用目录精确 `<root>/.forebrain/attachments/migrated/<targetID>`、文件字节相等、三段占位顺序与格式精确 |
| `TestExternalizeRowImagesSniffsSupportedFormatsAndExtensions` | `s3` | PNG（`png.Encode`）、JPEG（`jpeg.Encode`）、GIF（`gif.Encode`+`palette.Plan9`）、WebP（RIFF 最小头）4 格式嗅探、扩展名与 `mime_type`；声明 `image/png` 实际 JPEG 字节按嗅探存 `.jpg`；`application/pdf` 即使 PNG 字节也保留内联且不建目录 |
| `TestExternalizeRowImagesKeepsInvalidBase64InlineWithoutCreatingDir` | `s3` | `aGk=` 与非法 base64 字符串单独成行时 `w=0, k=1`、行原样、`.forebrain` 目录不创建；混合行坏块保留内联、好块外部化 |
| `TestExternalizeRowImagesLeavesURLImagesUntouchedAndUncounted` | `s3` | `source.type:"url"` 块不改写、不计 `written` 也不计 `kept`、单独成行不建目录；与 PNG 混行时 url 块 JSON 逐字节不变 |
| `TestExternalizeRowImagesIsIdempotentOnSecondCall` | `s3` | 同一行第二次跑 helper 返回 `w=0, k=0`、`PartsJSON` 不变、文件 mtime 不变 |
| `TestExternalizeRowImagesSanitizesTraversalIDsInsideRoot` | `s3` | `targetID` 为 `../evil`/`..`/`a/b\c` 且 `MessageID` 为 `../../.ssh/authorized_keys`：`filepath.Rel` 不逃逸 `root`、落在 `migrated/` 内、根外无 `evil` 路径 |
| `TestExternalizeRowImagesDoesNotCreateNonexistentRoot` | `s3` | 不存在的嵌套 `root`、空 `root`、相对路径 `root` 全部 `w=0, k=1` 保留内联，连父目录都不被创建 |
| `TestExternalizeRowImagesRejectsSymlinkEscapeOutsideRoot` | `s3` | `.forebrain`、`attachments`、`attachments/migrated` 三层任一为指向根外目录的 symlink 都被 `os.Root` 拒绝：行保留内联、根外目录零文件；只在 `os.Symlink` 报 `os.ErrPermission` 时 Skip |
| `TestExternalizeRowImagesKeepsInlineWhenTargetDirIsReadOnly` | `s3` | 目标目录 chmod `0o555`（非 root）写失败保留内联、目录里不留 `.tmp` 文件；`t.Cleanup`（在 `t.TempDir` 之后注册，LIFO 先于 RemoveAll 执行）与 `defer` 双保险恢复 `0o755` |
| `TestExternalizeRowImagesHandlesSameSizeDifferentBytesCollisionSafely` | `s3` | 黑盒探测出目标首候选文件名后预放同长度不同字节文件：原文件字节不被覆盖、新行引用指向另一个含正确新字节的文件；内容完全相同时复用已有文件不新增文件 |
| `TestBackfillSessionsIsANoOpOnASecondRun` | `s3` | 回填成功后直接调 `backfillInlineImages` 返回 `w=0, k=0`，再跑第三次 `RunSource` 不改行不改文件且不再出现图片汇总 Notice |
| `TestBackfillSessionsReportsNonDuplicatedImageTotals` | `s3` | 一行 1 好 PNG + 1 坏 `aGk=`：`outcome.ImagesWritten=1`/`ImagesKept=1`，Notice 精确 `externalized 1, kept inline 1`（非重复计数），DB 里好 PNG base64 消失而 `aGk=` 仍在 |
| `TestBackfillSessionsLeavesOnlyUnexternalizableInlineImages` | `s3` | 直接调 `backfillInlineImages` 返回 `w=1, k=1`；`origin='native'` 会话的有效内联 PNG 一个字节不动；再不带 `LIKE` 预筛扫全部 `origin='migrated'` 行逐块用 `llm.ImageMIMEType` 验证没有任何可外部化图片残留内联，且确实扫到恰好 1 个不可外部化的 `aGk=`（非空测）；函数末尾另用独立 fixture 做分页边界（200 个永久保留 `aGk=` 行在第 1 页 + 5 个有效 PNG 行在第 2 页，断言首次回填 `w=5, k=200`、二次回填 `w=0, k=200`）与 `RunClaude` delta 外部化（第二次导入新增 1 条含图消息，`StatusUpdated`、`Messages=1`、`ImagesWritten=1`、库里新行为 `file_reference` 字节等于 PNG、旧文本行逐字不变） |
| `TestBackfillSessionsDryRunNeverWritesFilesOrDB` | `s3` | 同一 DB 里预置 ledger 已导入的内联图片行，DryRun `RunSource` 不改 DB 行、不改附件文件集合、不产生任何 `"migrated images:"`/`"image backfill"` Notice；helper 级 `dryRun=true` 也不写盘不改行 |

**回归网**：Step 3 的 `s3-green-verify` 显式跑 5 个既有导入/会话测试（`TestRunClaudeImportsEverythingAndIsIdempotent`、`TestRunClaudeDryRunWritesNothing`、`TestImportBindsConversationsToAProject`、`TestImportSessionReplayAndBoundary`、`TestImportSubagentSession`），Step 4 与 Done 跑 `./pkg/migrate` 全包非 race，并对同一显式 21 测试名集合（16 个新测试 + 5 个既有会话导入测试）跑聚焦 `-race`，再跑 `./pkg/architecture` 全包。绝不修改 `pkg/migrate/testdata/` 或任何既有测试文件去迁就本改动。

## Steps

下面所有 bash 块都是列首顶格的独立代码围栏（围栏语言标记为小写 bash，不缩进、不在引用块或表格里），第一行是唯一的 `# plan490: <slug>` 标记。应用 `NEWFILE`/`EDIT` 时用上面 Executor instructions 说的普通文件工具；每个 `EDIT` 应用前确认 `Find` 在当前文件 `count == 1`（不为 1 立即触发 **STOP #4**，不要模糊匹配或改锚点）。

### Step 0: 任何编辑之前跑全量基线（pristine tree 必须全绿）

确认工作区还没有任何代码改动（Bootstrap 已跑且 `git status --porcelain` 为空）。依次**串行**运行下面三块（每块自包含环境、临时目录与清理 trap，直接绿判据，无需保存基线文件）：

1. 全量 `./pkg/migrate`（非 race）基线——期望 `rc=0`、`ok` 1 行、0 `--- FAIL:`，打印 `STEP0_MIGRATE_BASELINE_OK`（作者实测约 13–20s）：

本块失败 → **STOP #2**。

```bash
# plan490: step0-migrate-baseline
set -eu
WORK="$(mktemp -d /private/tmp/fb-490-step0-migrate-baseline.XXXXXX)"
FOREBRAIN_HOME="$WORK/home"
GOTMPDIR="$WORK/gotmp"
TMPDIR="$GOTMPDIR"
mkdir -p "$FOREBRAIN_HOME" "$GOTMPDIR"
PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
CGO_ENABLED=1
GOPROXY=off
export PKG_CONFIG_PATH CGO_ENABLED GOPROXY FOREBRAIN_HOME GOTMPDIR TMPDIR
unset FOREBRAIN_MIGRATE_REALDATA
trap 'rm -rf "$WORK"' EXIT
LOG="$WORK/test.log"
rc=0
go test -tags fts5 ./pkg/migrate -count=1 -timeout=150s >"$LOG" 2>&1 || rc=$?
if [ "$rc" -ne 0 ]; then tail -n 60 "$LOG" >&2; echo "FAIL migrate baseline rc=$rc" >&2; exit 1; fi
ok_n=$(grep -cE '^ok[[:space:]]' "$LOG" || true)
fail_n=$(grep -cE '^--- FAIL:' "$LOG" || true)
bf=$(grep -c 'build failed' "$LOG" || true)
[ "$ok_n" = "1" ] && [ "$fail_n" = "0" ] && [ "$bf" = "0" ] || { tail -n 40 "$LOG" >&2; echo "FAIL migrate baseline counts ok=$ok_n fail=$fail_n bf=$bf" >&2; exit 1; }
echo "STEP0_MIGRATE_BASELINE_OK"
```

2. 聚焦基线 `-race`（`step0-race-baseline`）：用一组**显式点名的 21 个测试名正则**（16 个本计划新图片/回填测试 + 5 个既有会话导入测试）跑 `-race`。在 Step 0 尚未加测试的 BASE 上，这 21 个名字里只有 5 个既有测试存在，所以块内先核对 `-list` 恰为 **5**，再跑 `-v` 核对 `top_pass=5 top_fail=0 skip=0 race=0`，打印 `STEP0_RACE_BASELINE_OK list=5 top_pass=5 top_fail=0 skip=0 race=0`。为什么 `-race` 用聚焦选择而不门全包：作者实测全包 `-race` 在低负载时干净全绿（非 `-v` 约 86s、`-v` 约 92s，`top_pass=160 skip=2`），但在多会话并发编译把本机 load average 推到约 214 时全包 `-race` 基线实测因 CPU 饥饿超过 150s Go 内部超时而失败；为给 Step 4 与 Done 一个稳定低于 170s 预算且语义对准本改动的竞态门，按预案采用「新图片/回填测试 + 会话导入测试」聚焦 `-race` 精确计数门（Step 0 先验基线 5 个全绿、改动后验满 21 个全绿），同时 Step 4 与 Done 保留 `./pkg/migrate` **全包非 race** `ok` 全量门与 `s3` 的新 16 测试 `-race` 门：

本块失败 → **STOP #2**（不因为基线慢或红而悄悄改用宽松门禁）。

```bash
# plan490: step0-race-baseline
set -eu
WORK="$(mktemp -d /private/tmp/fb-490-step0-race-baseline.XXXXXX)"
FOREBRAIN_HOME="$WORK/home"
GOTMPDIR="$WORK/gotmp"
TMPDIR="$GOTMPDIR"
mkdir -p "$FOREBRAIN_HOME" "$GOTMPDIR"
PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
CGO_ENABLED=1
GOPROXY=off
export PKG_CONFIG_PATH CGO_ENABLED GOPROXY FOREBRAIN_HOME GOTMPDIR TMPDIR
unset FOREBRAIN_MIGRATE_REALDATA
trap 'rm -rf "$WORK"' EXIT
RE_R='^(TestRunClaudeExternalizesTheImagesItImports|TestBackfillSessionsRewritesAnAlreadyImportedRow|TestExternalizeRowImagesWritesReferenceAndPreservesOtherParts|TestExternalizeRowImagesSniffsSupportedFormatsAndExtensions|TestExternalizeRowImagesKeepsInvalidBase64InlineWithoutCreatingDir|TestExternalizeRowImagesLeavesURLImagesUntouchedAndUncounted|TestExternalizeRowImagesIsIdempotentOnSecondCall|TestExternalizeRowImagesSanitizesTraversalIDsInsideRoot|TestExternalizeRowImagesDoesNotCreateNonexistentRoot|TestExternalizeRowImagesRejectsSymlinkEscapeOutsideRoot|TestExternalizeRowImagesKeepsInlineWhenTargetDirIsReadOnly|TestExternalizeRowImagesHandlesSameSizeDifferentBytesCollisionSafely|TestBackfillSessionsIsANoOpOnASecondRun|TestBackfillSessionsReportsNonDuplicatedImageTotals|TestBackfillSessionsLeavesOnlyUnexternalizableInlineImages|TestBackfillSessionsDryRunNeverWritesFilesOrDB|TestRunClaudeImportsEverythingAndIsIdempotent|TestRunClaudeDryRunWritesNothing|TestImportBindsConversationsToAProject|TestImportSessionReplayAndBoundary|TestImportSubagentSession)$'
LL="$WORK/list.log"
lrc=0
go test -tags fts5 ./pkg/migrate -list "$RE_R" -count=1 >"$LL" 2>&1 || lrc=$?
list_n=$(grep -cE '^Test' "$LL" || true)
[ "$lrc" = "0" ] && [ "$list_n" = "5" ] || { cat "$LL" >&2; echo "FAIL race baseline -list lrc=$lrc list_n=$list_n want 5 existing on BASE" >&2; exit 1; }
LOG="$WORK/test.log"
rc=0
go test -tags fts5 -race ./pkg/migrate -run "$RE_R" -count=1 -v -timeout=120s >"$LOG" 2>&1 || rc=$?
top_pass=$(grep -cE '^--- PASS:' "$LOG" || true)
top_fail=$(grep -cE '^--- FAIL:' "$LOG" || true)
skip_n=$(grep -cE '^--- SKIP:' "$LOG" || true)
race_n=$(grep -c 'DATA RACE' "$LOG" || true)
bf=$(grep -c 'build failed' "$LOG" || true)
ok_n=$(grep -cE '^ok[[:space:]]' "$LOG" || true)
if [ "$rc" -ne 0 ] || [ "$top_pass" != "5" ] || [ "$top_fail" != "0" ] || [ "$skip_n" != "0" ] || [ "$race_n" != "0" ] || [ "$bf" != "0" ] || [ "$ok_n" != "1" ]; then
  tail -n 80 "$LOG" >&2
  echo "FAIL race baseline rc=$rc top_pass=$top_pass top_fail=$top_fail skip=$skip_n race=$race_n bf=$bf ok=$ok_n" >&2
  exit 1
fi
printf 'STEP0_RACE_BASELINE_OK list=%s top_pass=%s top_fail=%s skip=%s race=%s
' "$list_n" "$top_pass" "$top_fail" "$skip_n" "$race_n"
```

3. 全量 `./pkg/architecture` 基线（含 306 快照守卫、fan-out、文件名与方言守卫，Bootstrap 已拷 `dist`）——期望 `ok` 且快照 `len==306`，打印 `STEP0_ARCH_BASELINE_OK`：

本块失败 → **STOP #2**。

```bash
# plan490: step0-arch-baseline
set -eu
WORK="$(mktemp -d /private/tmp/fb-490-step0-arch-baseline.XXXXXX)"
FOREBRAIN_HOME="$WORK/home"
GOTMPDIR="$WORK/gotmp"
TMPDIR="$GOTMPDIR"
mkdir -p "$FOREBRAIN_HOME" "$GOTMPDIR"
PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
CGO_ENABLED=1
GOPROXY=off
export PKG_CONFIG_PATH CGO_ENABLED GOPROXY FOREBRAIN_HOME GOTMPDIR TMPDIR
unset FOREBRAIN_MIGRATE_REALDATA
trap 'rm -rf "$WORK"' EXIT
LOG="$WORK/test.log"
rc=0
go test -tags fts5 ./pkg/architecture -count=1 -timeout=120s >"$LOG" 2>&1 || rc=$?
if [ "$rc" -ne 0 ]; then tail -n 60 "$LOG" >&2; echo "FAIL arch baseline rc=$rc" >&2; exit 1; fi
ok_n=$(grep -cE '^ok[[:space:]]' "$LOG" || true)
fail_n=$(grep -cE '^--- FAIL:' "$LOG" || true)
[ "$ok_n" = "1" ] && [ "$fail_n" = "0" ] || { tail -n 40 "$LOG" >&2; echo "FAIL arch baseline counts" >&2; exit 1; }
python3 - <<'PY'
import json
s = json.load(open('pkg/architecture/testdata/sqlite_sql_snapshot.json'))
assert isinstance(s, list) and len(s) == 306
PY
echo "STEP0_ARCH_BASELINE_OK"
```

### Step 1（组 `s1`）：新建只含 2 个 BASE 行为测试的 `pkg/migrate/images_test.go`

先用 shell 跑预检 `test ! -e pkg/migrate/images_test.go`（必须退出 0），再用 `write_file` 创建下面的 `NEWFILE` 块到 `pkg/migrate/images_test.go`。它**只引用 BASE 已有的符号与结构体字段**（`RunSource`、`RunClaude`、`Options`、`StatusSkipped`、`parsedRow` 不需要——连 `parsedRow` 都不用；只经 `report.Sessions` 与 `state.ExtractFileRefInfos`/`state.ParseMessageParts` 读结果，绝不引用 `ImagesWritten`/`ImagesKept` 或 `externalize*` 新函数），所以它在未改任何生产代码的 BASE 上编译与 `go vet` 都通过，但断言会**行为性失败**而不是编译失败。`s1` 的 import 块只 import `s1` 用到的包（stdlib 组 + 空行 + `state`/`dbx` 组，符合 `TestImportsAreGroupedStdlibFirst`）；共享 helper（`testPNGBytes`、`textPartBlock`、`base64ImageBlock`、`partsJSONOf`、`writeClaudeSourceFixture`、`newImageImportOptions`、`importedTargetID`、`readSessionParts`、`sessionCwdOf`）也都在本文件内定义且只用 `s1` 已 import 的包。

<!-- BEGIN NEWFILE path=pkg/migrate/images_test.go group=s1 -->
```go
package migrate

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/state/dbx"
)

func testPNGBytes(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func textPartBlock(t *testing.T, text string) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{"type": "text", "text": text})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func base64ImageBlock(mediaType, b64Data string) string {
	b, _ := json.Marshal(map[string]any{
		"type": "image",
		"source": map[string]any{
			"type":       "base64",
			"media_type": mediaType,
			"data":       b64Data,
		},
	})
	return string(b)
}

func partsJSONOf(t *testing.T, blocks ...string) string {
	t.Helper()
	raw := make([]json.RawMessage, 0, len(blocks))
	for _, b := range blocks {
		raw = append(raw, json.RawMessage(b))
	}
	out, err := json.Marshal(raw)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func writeClaudeSourceFixture(t *testing.T, sid string, contentBlocks []string) string {
	t.Helper()
	projDir := t.TempDir()
	srcRoot := t.TempDir()
	dir := filepath.Join(srcRoot, "projects", encodeProjectPath(projDir))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	content := make([]json.RawMessage, 0, len(contentBlocks))
	for _, b := range contentBlocks {
		content = append(content, json.RawMessage(b))
	}
	lineBytes, err := json.Marshal(map[string]any{
		"type":      "user",
		"uuid":      sid + "-u1",
		"timestamp": "2026-09-01T10:00:00Z",
		"cwd":       projDir,
		"gitBranch": "main",
		"sessionId": sid,
		"message":   map[string]any{"role": "user", "content": content},
	})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, sid+".jsonl")
	if err := os.WriteFile(path, append(lineBytes, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	return srcRoot
}

func newImageImportOptions(t *testing.T, srcRoot string, dryRun bool) *Options {
	t.Helper()
	fixture := buildFixtureHome(t)
	opts := fixture.options(t, dryRun)
	opts.SourceRoot = srcRoot
	opts.Only = []string{"sessions"}
	opts.CurrentProjectRoot = ""
	return opts
}

func importedTargetID(t *testing.T, report *Report) string {
	t.Helper()
	if len(report.Sessions) != 1 || report.Sessions[0].TargetID == "" {
		t.Fatalf("expected one imported session outcome, got %+v", report.Sessions)
	}
	return report.Sessions[0].TargetID
}

func readSessionParts(t *testing.T, opts *Options, targetID string) string {
	t.Helper()
	ctx := context.Background()
	var n int
	if err := opts.DB.QueryRowContext(ctx, dbx.Rebind(dbx.DialectOf(opts.DB), `SELECT COUNT(*) FROM fb_messages WHERE session_id=?`), targetID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("expected 1 message row for session %s, got %d", targetID, n)
	}
	var parts string
	if err := opts.DB.QueryRowContext(ctx, dbx.Rebind(dbx.DialectOf(opts.DB), `SELECT parts FROM fb_messages WHERE session_id=?`), targetID).Scan(&parts); err != nil {
		t.Fatal(err)
	}
	return parts
}

func sessionCwdOf(t *testing.T, opts *Options, targetID string) string {
	t.Helper()
	var cwd string
	if err := opts.DB.QueryRowContext(context.Background(), dbx.Rebind(dbx.DialectOf(opts.DB), `SELECT cwd FROM fb_sessions WHERE id=?`), targetID).Scan(&cwd); err != nil {
		t.Fatal(err)
	}
	return cwd
}

func TestRunClaudeExternalizesTheImagesItImports(t *testing.T) {
	ctx := context.Background()
	pngBytes := testPNGBytes(t)
	b64 := base64.StdEncoding.EncodeToString(pngBytes)
	textBlock := textPartBlock(t, "look at this")
	srcRoot := writeClaudeSourceFixture(t, "s-img-e2e", []string{textBlock, base64ImageBlock("image/png", b64)})
	opts := newImageImportOptions(t, srcRoot, false)

	report, err := RunSource(ctx, "claude", opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	targetID := importedTargetID(t, report)
	partsJSON := readSessionParts(t, opts, targetID)
	refs := state.ExtractFileRefInfos(partsJSON)
	if len(refs) != 1 || strings.Contains(partsJSON, `"type":"image"`) {
		t.Fatalf("claude import left inline image instead of one file_reference: refs=%d parts=%s", len(refs), partsJSON)
	}
	ref := refs[0]
	sessCwd := sessionCwdOf(t, opts, targetID)
	expectedDir := filepath.Join(sessCwd, ".forebrain", "attachments", "migrated", targetID)
	if ref.MIMEType != "image/png" || ref.Label == "" || filepath.Base(ref.FileID) != ref.Label || !filepath.IsAbs(ref.FileID) {
		t.Fatalf("unexpected file_reference fields: %+v", ref)
	}
	if filepath.Clean(filepath.Dir(ref.FileID)) != filepath.Clean(expectedDir) {
		t.Fatalf("file_reference path = %q, want under %q", ref.FileID, expectedDir)
	}
	body, err := os.ReadFile(ref.FileID)
	if err != nil || !bytes.Equal(body, pngBytes) {
		t.Fatalf("attachment bytes mismatch: err=%v got=%d want=%d", err, len(body), len(pngBytes))
	}
	entries, err := os.ReadDir(expectedDir)
	if err != nil || len(entries) != 1 || !strings.HasSuffix(entries[0].Name(), ".png") {
		t.Fatalf("expected exactly one .png attachment in %s: entries=%v err=%v", expectedDir, entries, err)
	}
	var rawParts []json.RawMessage
	if err := json.Unmarshal([]byte(partsJSON), &rawParts); err != nil || len(rawParts) != 2 {
		t.Fatalf("parts array shape changed: len=%d err=%v raw=%s", len(rawParts), err, partsJSON)
	}
	if string(rawParts[0]) != textBlock {
		t.Fatalf("text part changed: %s want %s", rawParts[0], textBlock)
	}
	var refMap map[string]any
	if err := json.Unmarshal(rawParts[1], &refMap); err != nil {
		t.Fatal(err)
	}
	if refMap["type"] != "file_reference" || refMap["file_id"] != ref.FileID || refMap["label"] != ref.Label || refMap["mime_type"] != "image/png" {
		t.Fatalf("file_reference json fields mismatch: %s", rawParts[1])
	}
	parsedParts, _, _, _ := state.ParseMessageParts(partsJSON, "")
	wantPlaceholder := "[attachment] " + ref.Label + " (image/png)"
	if len(parsedParts) != 2 || parsedParts[0].Text != "look at this" || parsedParts[1].Text != wantPlaceholder {
		t.Fatalf("ParseMessageParts placeholder mismatch: %+v want second text %q", parsedParts, wantPlaceholder)
	}
	if !strings.Contains(strings.Join(report.Notices, "\n"), "migrated images: externalized 1, kept inline 0") {
		t.Fatalf("report notices missing externalized image summary: %v", report.Notices)
	}
	if _, err := RunSource(ctx, "claude", opts, nil); err != nil {
		t.Fatal(err)
	}
	if again := readSessionParts(t, opts, targetID); again != partsJSON {
		t.Fatalf("second RunSource changed externalized parts:\nbefore=%s\nafter=%s", partsJSON, again)
	}
	againBody, err := os.ReadFile(ref.FileID)
	if err != nil || !bytes.Equal(againBody, pngBytes) {
		t.Fatalf("second RunSource changed attachment bytes: err=%v", err)
	}

	// RunClaude has no post-import backfill, so it pins import-time externalization alone.
	srcRoot2 := writeClaudeSourceFixture(t, "s-img-direct", []string{textBlock, base64ImageBlock("image/png", b64)})
	directOpts := newImageImportOptions(t, srcRoot2, false)
	directReport, err := RunClaude(ctx, directOpts, nil)
	if err != nil {
		t.Fatal(err)
	}
	directTarget := importedTargetID(t, directReport)
	directParts := readSessionParts(t, directOpts, directTarget)
	directRefs := state.ExtractFileRefInfos(directParts)
	if len(directRefs) != 1 || strings.Contains(directParts, `"type":"image"`) {
		t.Fatalf("RunClaude import-time externalization missing: refs=%d parts=%s", len(directRefs), directParts)
	}
	directBody, err := os.ReadFile(directRefs[0].FileID)
	if err != nil || !bytes.Equal(directBody, pngBytes) {
		t.Fatalf("RunClaude attachment bytes mismatch: err=%v", err)
	}
}

func TestBackfillSessionsRewritesAnAlreadyImportedRow(t *testing.T) {
	ctx := context.Background()
	pngBytes := testPNGBytes(t)
	b64 := base64.StdEncoding.EncodeToString(pngBytes)
	textBlock := textPartBlock(t, "look at this")
	imgBlock := base64ImageBlock("image/png", b64)
	inlineParts := partsJSONOf(t, textBlock, imgBlock)
	srcRoot := writeClaudeSourceFixture(t, "s-backfill-legacy", []string{textBlock, imgBlock})
	opts := newImageImportOptions(t, srcRoot, false)

	first, err := RunSource(ctx, "claude", opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	targetID := importedTargetID(t, first)
	if _, err := opts.DB.ExecContext(ctx, dbx.Rebind(dbx.DialectOf(opts.DB), `UPDATE fb_messages SET parts=? WHERE session_id=?`), inlineParts, targetID); err != nil {
		t.Fatal(err)
	}
	migratedRoot := filepath.Join(sessionCwdOf(t, opts, targetID), ".forebrain", "attachments", "migrated")
	if err := os.RemoveAll(migratedRoot); err != nil {
		t.Fatal(err)
	}

	second, err := RunSource(ctx, "claude", opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(second.Sessions) != 1 || second.Sessions[0].Status != StatusSkipped {
		t.Fatalf("second RunSource did not skip via ledger: %+v", second.Sessions)
	}
	partsAfter := readSessionParts(t, opts, targetID)
	refs := state.ExtractFileRefInfos(partsAfter)
	if len(refs) != 1 || strings.Contains(partsAfter, `"type":"image"`) {
		t.Fatalf("backfill left legacy inline image unexternalized: refs=%d parts=%s", len(refs), partsAfter)
	}
	body, err := os.ReadFile(refs[0].FileID)
	if err != nil || !bytes.Equal(body, pngBytes) {
		t.Fatalf("backfilled attachment bytes mismatch: err=%v", err)
	}
	if !strings.Contains(strings.Join(second.Notices, "\n"), "migrated images: externalized 1, kept inline 0") {
		t.Fatalf("second RunSource backfill notice mismatch: %v", second.Notices)
	}
}
```
<!-- END NEWFILE -->

**Verify（`s1` BASE 行为红）**：运行下面整块。它先核对 `images.go` 不存在、`sessions.go`/`plan.go` 相对 `HEAD` 零 diff、`gofmt` 为空、`go vet` 在 BASE 上通过（证明不是编译红）、`-list` 恰好列出 2 个测试，再运行这 2 个测试并核对精确的 `rc=1`、`top_pass=0`、`top_fail=2`、`build failed`（`bf`）=0、`panic:`=0、两条指定失败断言文本都在日志里，最后核对 `git status --porcelain` **精确等于** `'?? pkg/migrate/images_test.go'`（只有这一个新未跟踪文件）。

期望退出码 0，最后一行精确打印 `S1_RED_OK list=2 top_pass=0 top_fail=2 rc=1 bf=0 panic=0`。任何一项不符触发 **STOP #3**。**绝不在这个阶段 commit**。

```bash
# plan490: s1-red-verify
set -eu
WORK="$(mktemp -d /private/tmp/fb-490-s1-red-verify.XXXXXX)"
FOREBRAIN_HOME="$WORK/home"
GOTMPDIR="$WORK/gotmp"
TMPDIR="$GOTMPDIR"
mkdir -p "$FOREBRAIN_HOME" "$GOTMPDIR"
PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
CGO_ENABLED=1
GOPROXY=off
export PKG_CONFIG_PATH CGO_ENABLED GOPROXY FOREBRAIN_HOME GOTMPDIR TMPDIR
unset FOREBRAIN_MIGRATE_REALDATA
trap 'rm -rf "$WORK"' EXIT
test -f pkg/migrate/images_test.go
[ ! -e pkg/migrate/images.go ]
git diff --quiet HEAD -- pkg/migrate/sessions.go pkg/migrate/plan.go
[ -z "$(gofmt -l pkg/migrate/images_test.go)" ]
go vet -tags fts5 ./pkg/migrate >"$WORK/vet.log" 2>&1 || { cat "$WORK/vet.log" >&2; echo "FAIL s1 vet on BASE" >&2; exit 1; }
LL="$WORK/list.log"
lrc=0
go test -tags fts5 ./pkg/migrate -list '^(TestRunClaudeExternalizesTheImagesItImports|TestBackfillSessionsRewritesAnAlreadyImportedRow)$' -count=1 >"$LL" 2>&1 || lrc=$?
list_n=$(grep -cE '^Test' "$LL" || true)
[ "$lrc" = "0" ] && [ "$list_n" = "2" ] || { cat "$LL" >&2; echo "FAIL s1 list lrc=$lrc list_n=$list_n" >&2; exit 1; }
LOG="$WORK/red.log"
rc=0
go test -tags fts5 ./pkg/migrate -run '^(TestRunClaudeExternalizesTheImagesItImports|TestBackfillSessionsRewritesAnAlreadyImportedRow)$' -count=1 -v -timeout=120s >"$LOG" 2>&1 || rc=$?
top_pass=$(grep -cE '^--- PASS:' "$LOG" || true)
top_fail=$(grep -cE '^--- FAIL:' "$LOG" || true)
bf=$(grep -c 'build failed' "$LOG" || true)
panics=$(grep -c 'panic:' "$LOG" || true)
[ "$rc" = "1" ] && [ "$top_pass" = "0" ] && [ "$top_fail" = "2" ] && [ "$bf" = "0" ] && [ "$panics" = "0" ] || {
  tail -n 80 "$LOG" >&2
  echo "FAIL s1 red counts rc=$rc top_pass=$top_pass top_fail=$top_fail bf=$bf panic=$panics" >&2
  exit 1
}
grep -qF 'claude import left inline image instead of one file_reference' "$LOG" || { echo "FAIL missing test1 failure text" >&2; tail -n 60 "$LOG" >&2; exit 1; }
grep -qF 'backfill left legacy inline image unexternalized' "$LOG" || { echo "FAIL missing test2 failure text" >&2; tail -n 60 "$LOG" >&2; exit 1; }
porcelain=$(git status --porcelain)
[ "$porcelain" = '?? pkg/migrate/images_test.go' ] || { printf 'FAIL porcelain after s1:\n%s\n' "$porcelain" >&2; exit 1; }
printf 'S1_RED_OK list=%s top_pass=%s top_fail=%s rc=%s bf=%s panic=%s\n' "$list_n" "$top_pass" "$top_fail" "$rc" "$bf" "$panics"
```

### Step 2a（组 `s2`）：新建 `images.go` 并接线 `sessions.go` 与 `plan.go`

先跑预检 `test ! -e pkg/migrate/images.go`（必须退出 0），再按下面文档顺序用 `write_file`（仅第一个 `NEWFILE`，创建前目标不存在）和 `edit_file`（后 5 个 `EDIT`，每个应用前 `Find` 在当前文件 `count == 1`）应用这 6 个机器块。`images.go` 与 `sessions.go` S1–S4、`plan.go` 在同一组一次就位，因此 `s2` 应用完立刻就能编译并通过 `go vet`。

<!-- BEGIN NEWFILE path=pkg/migrate/images.go group=s2 -->
```go
package migrate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/state/dbx"
)

var (
	migratedInlineImageRowsSelectSQL = dbx.SQL{
		SQLite:   `SELECT m.id, m.session_id, m.message_id, m.parts, s.cwd FROM fb_messages m JOIN fb_sessions s ON s.id = m.session_id WHERE s.agent_id=? AND s.origin='migrated' AND m.parts LIKE '%"type":"image"%' AND m.id>? ORDER BY m.id LIMIT 200`,
		MySQL:    `SELECT m.id, m.session_id, m.message_id, m.parts, s.cwd FROM fb_messages m JOIN fb_sessions s ON s.id = m.session_id WHERE s.agent_id=? AND s.origin='migrated' AND m.parts LIKE '%"type":"image"%' AND m.id>? ORDER BY m.id LIMIT 200`,
		Postgres: `SELECT m.id, m.session_id, m.message_id, m.parts, s.cwd FROM fb_messages m JOIN fb_sessions s ON s.id = m.session_id WHERE s.agent_id=$1 AND s.origin='migrated' AND m.parts LIKE '%"type":"image"%' AND m.id>$2 ORDER BY m.id LIMIT 200`,
	}
	migratedSessionCwdSelectSQL = dbx.SQL{
		SQLite:   `SELECT cwd FROM fb_sessions WHERE id=? AND agent_id=?`,
		MySQL:    `SELECT cwd FROM fb_sessions WHERE id=? AND agent_id=?`,
		Postgres: `SELECT cwd FROM fb_sessions WHERE id=$1 AND agent_id=$2`,
	}
)

// Page size for keyset-scanned backfill batches; must match the SQL page limit.
const backfillPageSize = 200

// safeSegment keeps one ASCII path segment with no separators and no leading dots.
func safeSegment(raw string) string {
	var b strings.Builder
	for _, r := range raw {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	s := strings.TrimLeft(b.String(), ".")
	if len(s) > 64 {
		s = s[:64]
	}
	if s == "" {
		return "msg"
	}
	return s
}

func stringField(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	s, _ := m[key].(string)
	return s
}

// externalizeRowImages rewrites base64 image parts to file_reference parts in
// place on row. Every failure keeps that block inline and counts it in kept;
// url parts and non-image parts are neither touched nor counted. Sniffed bytes
// decide extension and stored MIME type; media_type only has to be image/*.
func externalizeRowImages(root, targetID string, row *parsedRow, dryRun bool) (written, kept int) {
	var parts []json.RawMessage
	if err := json.Unmarshal([]byte(row.PartsJSON), &parts); err != nil {
		return 0, 0
	}
	root = strings.TrimSpace(root)
	relDir := filepath.Join(".forebrain", "attachments", "migrated", safeSegment(targetID))
	var rroot *os.Root
	defer func() {
		if rroot != nil {
			_ = rroot.Close()
		}
	}()
	dirTried, dirOK := false, false
	ensureDir := func() bool {
		if dirTried {
			return dirOK
		}
		dirTried = true
		if root == "" || !filepath.IsAbs(root) {
			return false
		}
		st, err := os.Stat(root)
		if err != nil || !st.IsDir() {
			return false
		}
		r, err := os.OpenRoot(root)
		if err != nil {
			return false
		}
		if !dryRun {
			if err := r.MkdirAll(relDir, 0o755); err != nil {
				_ = r.Close()
				return false
			}
		}
		rroot, dirOK = r, true
		return true
	}
	changed := false
	for i, raw := range parts {
		var block map[string]any
		if json.Unmarshal(raw, &block) != nil || strings.TrimSpace(stringField(block, "type")) != "image" {
			continue
		}
		source, _ := block["source"].(map[string]any)
		if strings.TrimSpace(stringField(source, "type")) != "base64" {
			continue
		}
		data, derr := base64.StdEncoding.DecodeString(strings.TrimSpace(stringField(source, "data")))
		mime := llm.ImageMIMEType("", data)
		mediaType := strings.ToLower(strings.TrimSpace(stringField(source, "media_type")))
		if derr != nil || len(data) == 0 || mime == "" || !strings.HasPrefix(mediaType, "image/") || !ensureDir() {
			kept++
			continue
		}
		ext := map[string]string{"image/png": "png", "image/jpeg": "jpg", "image/gif": "gif", "image/webp": "webp"}[mime]
		sum := sha256.Sum256(data)
		name := safeSegment(row.MessageID) + "-" + strconv.Itoa(i) + "-" + hex.EncodeToString(sum[:4]) + "." + ext
		if dryRun {
			written++
			continue
		}
		relFile := filepath.Join(relDir, name)
		chosen := ""
		for attempt := 0; attempt < 16; attempt++ {
			cand := relFile
			if attempt > 0 {
				cand = strings.TrimSuffix(relFile, "."+ext) + "-" + strconv.Itoa(attempt) + "." + ext
			}
			existing, rerr := rroot.ReadFile(cand)
			if rerr == nil {
				if bytes.Equal(existing, data) {
					chosen = cand
					break
				}
				continue
			}
			if !os.IsNotExist(rerr) {
				break
			}
			tmpRel := cand + "." + strconv.Itoa(os.Getpid()) + ".tmp"
			if werr := rroot.WriteFile(tmpRel, data, 0o600); werr != nil {
				break
			}
			if merr := rroot.Rename(tmpRel, cand); merr != nil {
				_ = rroot.Remove(tmpRel)
				break
			}
			chosen = cand
			break
		}
		if chosen == "" {
			kept++
			continue
		}
		parts[i] = json.RawMessage(state.FileReferencePartJSON(filepath.Join(root, chosen), filepath.Base(chosen), mime))
		written++
		changed = true
	}
	if !changed || dryRun {
		return written, kept
	}
	body, err := json.Marshal(parts)
	if err != nil {
		return 0, written + kept
	}
	row.PartsJSON = string(body)
	return written, kept
}

func externalizeSessionImages(root, targetID string, rows []parsedRow, dryRun bool) (written, kept int) {
	for i := range rows {
		w, k := externalizeRowImages(root, targetID, &rows[i], dryRun)
		written += w
		kept += k
	}
	return written, kept
}

// backfillInlineImages scans migrated rows that still hold base64 image blocks
// with keyset paging (so rows that stay inline never loop forever) and rewrites
// each changed row with a compare-and-swap outside any write transaction.
func backfillInlineImages(ctx context.Context, opts *Options) (written, kept int, err error) {
	type bfRow struct {
		id                   int64
		sid, mid, parts, cwd string
	}
	store := state.NewSessionStore(opts.DB, opts.AgentID)
	dialect := dbx.DialectOf(opts.DB)
	agentID := strings.TrimSpace(opts.AgentID)
	var lastID int64
	var firstErr error
	for {
		if ctx.Err() != nil {
			return written, kept, ctx.Err()
		}
		rows, qerr := opts.DB.QueryContext(ctx, migratedInlineImageRowsSelectSQL.For(dialect), agentID, lastID)
		if qerr != nil {
			return written, kept, qerr
		}
		var batch []bfRow
		for rows.Next() {
			var r bfRow
			if serr := rows.Scan(&r.id, &r.sid, &r.mid, &r.parts, &r.cwd); serr != nil {
				_ = rows.Close()
				return written, kept, serr
			}
			batch = append(batch, r)
		}
		rerr := rows.Err()
		_ = rows.Close()
		if rerr != nil {
			return written, kept, rerr
		}
		for _, r := range batch {
			lastID = r.id
			pr := parsedRow{MessageID: r.mid, PartsJSON: r.parts}
			w, k := externalizeRowImages(r.cwd, r.sid, &pr, opts.DryRun)
			if opts.DryRun {
				written += w
				kept += k
				continue
			}
			if pr.PartsJSON == r.parts || w == 0 {
				kept += k
				continue
			}
			ok, uerr := store.UpdateMessagePartsIfUnchanged(ctx, opts.DB, r.id, pr.PartsJSON, r.parts)
			if uerr != nil || !ok {
				kept += w + k
				if uerr != nil && firstErr == nil {
					firstErr = uerr
				}
				continue
			}
			written += w
			kept += k
		}
		if len(batch) < backfillPageSize {
			return written, kept, firstErr
		}
	}
}
```
<!-- END NEWFILE -->

<!-- BEGIN EDIT id=s2-sessions-s1-outcome-fields path=pkg/migrate/sessions.go group=s2 -->
Find:
```go
type SessionOutcome struct {
	SourcePath string
	TargetID   string
	Title      string
	Status     string
	Reason     string
	Messages   int
	IsChild    bool
}
```
Replace with:
```go
type SessionOutcome struct {
	SourcePath    string
	TargetID      string
	Title         string
	Status        string
	Reason        string
	Messages      int
	IsChild       bool
	ImagesWritten int
	ImagesKept    int
}
```
<!-- END EDIT -->

<!-- BEGIN EDIT id=s2-sessions-s2-import-externalize path=pkg/migrate/sessions.go group=s2 -->
Find:
```go
	project, _, err := state.NewProjectStore(opts.DB, opts.AgentID).FindOrCreateByRoot(ctx, root, state.CreateProjectInput{ResourceAccess: true, ProjectType: state.ProjectTypeCoding})
	if err != nil {
		outcome.Status = StatusFailed
		outcome.Reason = err.Error()
		return outcome, 0
	}

	tx, err := dbx.BeginTx(ctx, opts.DB, nil)
```
Replace with:
```go
	project, _, err := state.NewProjectStore(opts.DB, opts.AgentID).FindOrCreateByRoot(ctx, root, state.CreateProjectInput{ResourceAccess: true, ProjectType: state.ProjectTypeCoding})
	if err != nil {
		outcome.Status = StatusFailed
		outcome.Reason = err.Error()
		return outcome, 0
	}

	rowsCopy := append([]parsedRow(nil), parsed.Rows...)
	outcome.ImagesWritten, outcome.ImagesKept = externalizeSessionImages(project.Root, targetID, rowsCopy, opts.DryRun)

	tx, err := dbx.BeginTx(ctx, opts.DB, nil)
```
<!-- END EDIT -->

<!-- BEGIN EDIT id=s2-sessions-s3-write-rows-copy path=pkg/migrate/sessions.go group=s2 -->
Find:
```go
	if err = insertSession(ctx, tx, opts, targetID, parentID, parsed, project); err == nil {
		var inserted int
		inserted, err = insertRows(ctx, tx, targetID, parsed)
```
Replace with:
```go
	parsedToWrite := *parsed
	parsedToWrite.Rows = rowsCopy
	if err = insertSession(ctx, tx, opts, targetID, parentID, &parsedToWrite, project); err == nil {
		var inserted int
		inserted, err = insertRows(ctx, tx, targetID, &parsedToWrite)
```
<!-- END EDIT -->

<!-- BEGIN EDIT id=s2-sessions-s4-delta-externalize path=pkg/migrate/sessions.go group=s2 -->
Find:
```go
	if opts.DryRun {
		outcome.Status = StatusUpdated
		outcome.Messages = len(newRows)
		outcome.Reason = ""
		return outcome, len(newRows)
	}
	tx, err := dbx.BeginTx(ctx, opts.DB, nil)
```
Replace with:
```go
	sessionCwd := ""
	if err := opts.DB.QueryRowContext(ctx, migratedSessionCwdSelectSQL.For(dbx.DialectOf(opts.DB)), unit.TargetID, strings.TrimSpace(opts.AgentID)).Scan(&sessionCwd); err != nil {
		sessionCwd = ""
	}
	outcome.ImagesWritten, outcome.ImagesKept = externalizeSessionImages(sessionCwd, unit.TargetID, newRows, opts.DryRun)

	if opts.DryRun {
		outcome.Status = StatusUpdated
		outcome.Messages = len(newRows)
		outcome.Reason = ""
		return outcome, len(newRows)
	}
	tx, err := dbx.BeginTx(ctx, opts.DB, nil)
```
<!-- END EDIT -->

<!-- BEGIN EDIT id=s2-plan-runsource-backfill-notice path=pkg/migrate/plan.go group=s2 -->
Find:
```go
func RunSource(ctx context.Context, source string, opts *Options, progress func(Progress)) (*Report, error) {
	switch Kind(strings.TrimSpace(strings.ToLower(source))) {
	case "", KindClaude:
		return RunClaude(ctx, opts, progress)
	case KindCodex:
		return RunCodex(ctx, opts, progress)
	case KindWorkBuddy:
		return RunWorkBuddy(ctx, opts, progress)
	case KindQoderCN, KindQoder:
		return RunQoder(ctx, Kind(strings.TrimSpace(strings.ToLower(source))), opts, progress)
	case KindZCode:
		return RunZCode(ctx, opts, progress)
	default:
		return nil, fmt.Errorf("unknown migration source %q", source)
	}
}
```
Replace with:
```go
func RunSource(ctx context.Context, source string, opts *Options, progress func(Progress)) (*Report, error) {
	var report *Report
	var err error
	switch Kind(strings.TrimSpace(strings.ToLower(source))) {
	case "", KindClaude:
		report, err = RunClaude(ctx, opts, progress)
	case KindCodex:
		report, err = RunCodex(ctx, opts, progress)
	case KindWorkBuddy:
		report, err = RunWorkBuddy(ctx, opts, progress)
	case KindQoderCN, KindQoder:
		report, err = RunQoder(ctx, Kind(strings.TrimSpace(strings.ToLower(source))), opts, progress)
	case KindZCode:
		report, err = RunZCode(ctx, opts, progress)
	default:
		return nil, fmt.Errorf("unknown migration source %q", source)
	}
	if err != nil || report == nil {
		return report, err
	}
	if opts != nil && !opts.DryRun {
		importWritten := 0
		for _, outcome := range report.Sessions {
			if outcome.Status == StatusMigrated || outcome.Status == StatusUpdated {
				importWritten += outcome.ImagesWritten
			}
		}
		backfillWritten, backfillKept, backfillErr := backfillInlineImages(ctx, opts)
		if backfillErr != nil {
			report.Notices = append(report.Notices, "image backfill incomplete: "+backfillErr.Error())
		}
		if importWritten+backfillWritten > 0 {
			report.Notices = append(report.Notices, fmt.Sprintf("migrated images: externalized %d, kept inline %d", importWritten+backfillWritten, backfillKept))
		}
	}
	return report, nil
}
```
<!-- END EDIT -->

**Step 2a Verify**：运行下面块。注意此时**先不要**跑 `./pkg/architecture`（生产 SQL 已新增 2 条而快照还没再生，`TestSQLiteStatementsUnchanged` 此刻红是预期中间态，下一步快照再生后转绿）。本块核对 `gofmt` 4 个 `.go` 文件为空、`go vet` 通过、Step 1 的 2 个测试转绿（`-list` 2、`top_pass=2 top_fail=0 rc=0`）以及 6 个非快照 grep 精确计数。

期望退出码 0，最后一行精确为 `S2_GREEN_OK list=2 top_pass=2 top_fail=0`。失败触发 **STOP #4**。

```bash
# plan490: s2-green-verify
set -eu
WORK="$(mktemp -d /private/tmp/fb-490-s2-green-verify.XXXXXX)"
FOREBRAIN_HOME="$WORK/home"
GOTMPDIR="$WORK/gotmp"
TMPDIR="$GOTMPDIR"
mkdir -p "$FOREBRAIN_HOME" "$GOTMPDIR"
PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
CGO_ENABLED=1
GOPROXY=off
export PKG_CONFIG_PATH CGO_ENABLED GOPROXY FOREBRAIN_HOME GOTMPDIR TMPDIR
unset FOREBRAIN_MIGRATE_REALDATA
trap 'rm -rf "$WORK"' EXIT
test -f pkg/migrate/images.go
[ -z "$(gofmt -l pkg/migrate/images.go pkg/migrate/images_test.go pkg/migrate/sessions.go pkg/migrate/plan.go)" ] || { echo "FAIL gofmt at s2: $(gofmt -l pkg/migrate/images.go pkg/migrate/images_test.go pkg/migrate/sessions.go pkg/migrate/plan.go)" >&2; exit 1; }
go vet -tags fts5 ./pkg/migrate >"$WORK/vet.log" 2>&1 || { cat "$WORK/vet.log" >&2; echo "FAIL s2 vet" >&2; exit 1; }
LL="$WORK/list.log"
lrc=0
go test -tags fts5 ./pkg/migrate -list '^(TestRunClaudeExternalizesTheImagesItImports|TestBackfillSessionsRewritesAnAlreadyImportedRow)$' -count=1 >"$LL" 2>&1 || lrc=$?
list_n=$(grep -cE '^Test' "$LL" || true)
[ "$lrc" = "0" ] && [ "$list_n" = "2" ] || { echo "FAIL s2 list lrc=$lrc list_n=$list_n" >&2; exit 1; }
LOG="$WORK/test.log"
rc=0
go test -tags fts5 ./pkg/migrate -run '^(TestRunClaudeExternalizesTheImagesItImports|TestBackfillSessionsRewritesAnAlreadyImportedRow)$' -count=1 -v -timeout=120s >"$LOG" 2>&1 || rc=$?
top_pass=$(grep -cE '^--- PASS:' "$LOG" || true)
top_fail=$(grep -cE '^--- FAIL:' "$LOG" || true)
ok_n=$(grep -cE '^ok[[:space:]]' "$LOG" || true)
if [ "$rc" != "0" ] || [ "$top_pass" != "2" ] || [ "$top_fail" != "0" ] || [ "$ok_n" != "1" ]; then
  tail -n 80 "$LOG" >&2
  echo "FAIL s2 green rc=$rc top_pass=$top_pass top_fail=$top_fail" >&2
  exit 1
fi
g2=$(grep -c 'migrated images: externalized' pkg/migrate/plan.go || true)
[ "$g2" = "1" ] || { echo "FAIL grep 'migrated images: externalized' in pkg/migrate/plan.go: got $g2 want 1" >&2; exit 1; }
g3=$(grep -c 'externalizeSessionImages(' pkg/migrate/sessions.go || true)
[ "$g3" = "2" ] || { echo "FAIL grep 'externalizeSessionImages(' in pkg/migrate/sessions.go: got $g3 want 2" >&2; exit 1; }
g4=$(grep -c '^func backfillInlineImages(' pkg/migrate/images.go || true)
[ "$g4" = "1" ] || { echo "FAIL grep '^func backfillInlineImages(' in pkg/migrate/images.go: got $g4 want 1" >&2; exit 1; }
g5=$(grep -c 'ImagesWritten' pkg/migrate/sessions.go || true)
[ "$g5" = "3" ] || { echo "FAIL grep 'ImagesWritten' in pkg/migrate/sessions.go: got $g5 want 3" >&2; exit 1; }
g6=$(grep -c 'ImagesKept' pkg/migrate/sessions.go || true)
[ "$g6" = "3" ] || { echo "FAIL grep 'ImagesKept' in pkg/migrate/sessions.go: got $g6 want 3" >&2; exit 1; }
g7=$(grep -c 'MkdirAll' pkg/migrate/images.go || true)
[ "$g7" = "1" ] || { echo "FAIL grep 'MkdirAll' in pkg/migrate/images.go: got $g7 want 1" >&2; exit 1; }
printf 'S2_GREEN_OK list=%s top_pass=%s top_fail=%s\n' "$list_n" "$top_pass" "$top_fail"
```

### Step 2b（仍是组 `s2`）：只用官方生成器再生 SQL 快照（严禁手改 JSON）

生产 SQL 改动已在 `s2` 全部就位（`s3` 只改 `images_test.go` 测试，不再改任何生产 SQL）。**你（executor）对 `pkg/architecture/testdata/sqlite_sql_snapshot.json` 的唯一动作就是运行下面这个 bash 块**，绝不打开它手工编辑、绝不用 `edit_file` 改它：

- 块内把当前 `HEAD` 里的原始快照读出到临时文件作 `old` 基准（因此无论工作区里的 snapshot 目前是 306 条还是已被回放改动过都能正确比较）。
- 运行两次官方生成器 `go run -tags fts5 ./scripts/sqlite-sql-snapshot -root . -out ...` 到两个独立临时文件并 `cmp` 要求逐字节相同（证明确定性与排序稳定），再把生成结果拷到 `pkg/architecture/testdata/sqlite_sql_snapshot.json`。
- Python 断言：`old` 恰 306 条、`new` 恰 308 条、全部字符串、`new == sorted(set(new))`（排序与唯一性保持）、`collections.Counter(old) - Counter(new)` 为空（原 306 条一条不少、一字未改）、`Counter(new) - Counter(old)` 恰好 2 条，且这 2 条正是本计划新增的回填 SELECT（含 `FROM fb_messages m JOIN fb_sessions s` 与 `s.origin='migrated'`）与 session `cwd` SELECT（`SELECT cwd FROM fb_sessions WHERE id=...`），并把这两条 SQL 原文打印出来供冷审核对。

期望退出码 0，stdout 有两行 `ADDED_SQL: ...`（按字典序先打印 `SELECT cwd ...` 那条，再打印 `SELECT m.id, ...` 那条），最后打印精确一行：

```text
SNAPSHOT_REGEN_OK old=306 new=308 added=2
```

若新增不是恰好 +2 或混进了任何其它语句的变化，触发 **STOP #5**——停下汇报并保留证据，绝不手工编辑 JSON 凑数。

```bash
# plan490: s2-snapshot-regen
set -eu
WORK="$(mktemp -d /private/tmp/fb-490-s2-snapshot-regen.XXXXXX)"
FOREBRAIN_HOME="$WORK/home"
GOTMPDIR="$WORK/gotmp"
TMPDIR="$GOTMPDIR"
mkdir -p "$FOREBRAIN_HOME" "$GOTMPDIR"
PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
CGO_ENABLED=1
GOPROXY=off
export PKG_CONFIG_PATH CGO_ENABLED GOPROXY FOREBRAIN_HOME GOTMPDIR TMPDIR
unset FOREBRAIN_MIGRATE_REALDATA
trap 'rm -rf "$WORK"' EXIT
git show HEAD:pkg/architecture/testdata/sqlite_sql_snapshot.json > "$WORK/old.json"
go run -tags fts5 ./scripts/sqlite-sql-snapshot -root . -out "$WORK/gen1.json" >"$WORK/gen1.log" 2>&1 || { cat "$WORK/gen1.log" >&2; exit 1; }
go run -tags fts5 ./scripts/sqlite-sql-snapshot -root . -out "$WORK/gen2.json" >"$WORK/gen2.log" 2>&1 || { cat "$WORK/gen2.log" >&2; exit 1; }
cmp "$WORK/gen1.json" "$WORK/gen2.json"
cp "$WORK/gen1.json" pkg/architecture/testdata/sqlite_sql_snapshot.json
python3 - "$WORK/old.json" pkg/architecture/testdata/sqlite_sql_snapshot.json <<'PY'
import json, sys
from collections import Counter
old = json.load(open(sys.argv[1]))
new = json.load(open(sys.argv[2]))
assert isinstance(old, list) and len(old) == 306, ('old len', len(old))
assert isinstance(new, list) and len(new) == 308 and all(isinstance(x, str) for x in new), ('new len', len(new))
assert new == sorted(set(new)), 'new not sorted unique'
co, cn = Counter(old), Counter(new)
removed = list((co - cn).elements())
added = sorted((cn - co).elements())
assert removed == [], ('removed SQL present', removed)
assert len(added) == 2, ('added count', len(added))
assert any(x.startswith('SELECT cwd FROM fb_sessions WHERE id=') for x in added), added
assert any('FROM fb_messages m JOIN fb_sessions s' in x and "s.origin='migrated'" in x for x in added), added
for s in added:
    print('ADDED_SQL:', s)
PY
echo "SNAPSHOT_REGEN_OK old=306 new=308 added=2"
```

#### 机器回放专用的两个 snapshot `EDIT` 记录块（executor 跳过，不用 `edit_file` 执行）

下面两个 `EDIT` 块（`path=pkg/architecture/testdata/sqlite_sql_snapshot.json group=s2`）的作用是让计划机器块里的 `path` 集合（`NEWFILE` ∪ `EDIT`）精确等于 Scope 的 5 个文件，并记录两条新 SQL 在字典序 JSON 数组里的精确插入位置（`Find` 是插入点后面那一行已有字符串的 JSON 行，回放后 `json.MarshalIndent` 转义与排序与官方生成器逐字节一致）。

- **executor**：**不要**对它们运行 `edit_file`，跳过它们即可——Step 2b 的官方生成器块已经写好了同一个字节级结果。
- **advisor / 冷审 / `parse_plan`+`apply_blocks` 回放**：按顺序对所有 11 个机器块做 `apply_blocks` 时，这两个块都能 `Find` 恰好 1 次应用成功；作者在独立目录对全部 11 个块顺序执行 `apply_blocks` 后，用 `cmp` 验证过它生成的 snapshot 与 Step 2b 官方生成器写出的 snapshot **逐字节相同**，4 个 `.go` 文件也与 executor 文件工具流程逐字节相同。

<!-- BEGIN EDIT id=s2-snapshot-sql-1 path=pkg/architecture/testdata/sqlite_sql_snapshot.json group=s2 -->
Find:
```json
  "SELECT m.id, m.time_created, m.data, p.id, p.data FROM message m LEFT JOIN part p ON p.message_id = m.id WHERE m.session_id = ? ORDER BY COALESCE(m.sequence, 0), m.time_created, m.id, p.sequence, p.time_created, p.id",
```
Replace with:
```json
  "SELECT m.id, m.session_id, m.message_id, m.parts, s.cwd FROM fb_messages m JOIN fb_sessions s ON s.id = m.session_id WHERE s.agent_id=? AND s.origin='migrated' AND m.parts LIKE '%\"type\":\"image\"%' AND m.id\u003e? ORDER BY m.id LIMIT 200",
  "SELECT m.id, m.time_created, m.data, p.id, p.data FROM message m LEFT JOIN part p ON p.message_id = m.id WHERE m.session_id = ? ORDER BY COALESCE(m.sequence, 0), m.time_created, m.id, p.sequence, p.time_created, p.id",
```
<!-- END EDIT -->

<!-- BEGIN EDIT id=s2-snapshot-sql-2 path=pkg/architecture/testdata/sqlite_sql_snapshot.json group=s2 -->
Find:
```json
  "SELECT cwd, title FROM fb_sessions WHERE id=? AND agent_id=?",
```
Replace with:
```json
  "SELECT cwd FROM fb_sessions WHERE id=? AND agent_id=?",
  "SELECT cwd, title FROM fb_sessions WHERE id=? AND agent_id=?",
```
<!-- END EDIT -->

### Step 3（组 `s3`）：向 `images_test.go` 追加 import 与 14 个单元/集成测试

先应用第 1 个 `EDIT`（扩充 `import (...)`，只增加 `errors`、`image/color/palette`、`image/gif`、`image/jpeg`、`llm`——这 5 个包在下方新测试里全部实际用到，stdlib 组与 ext 组各一组、中间恰好一个空行），再应用第 2 个 `EDIT`（以 `s1` 最后一个测试的末尾三行为唯一 `Find` 锚点，保留这三行原文并在后面追加 helper 与 14 个测试函数）。这 2 个 `EDIT` 都作用在 Step 1 由 `NEWFILE` 创建的 `pkg/migrate/images_test.go` 上——顺序应用机制（`NEWFILE` → 后续 `EDIT`）已由作者在 dry run 里用 `apply_blocks` 和 executor 文件工具流程双重验证。`s3` **不修改** `images.go`、`sessions.go`、`plan.go` 的任何一行，所以生产 SQL 零变化（Done 的官方生成器 `cmp` 会独立证明快照与生产 SQL 完全一致）。

<!-- BEGIN EDIT id=s3-images-test-imports path=pkg/migrate/images_test.go group=s3 -->
Find:
```go
import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/state/dbx"
)
```
Replace with:
```go
import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color/palette"
	"image/gif"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/state/dbx"
)
```
<!-- END EDIT -->

<!-- BEGIN EDIT id=s3-images-test-unit-cases path=pkg/migrate/images_test.go group=s3 -->
Find:
```go
	if !strings.Contains(strings.Join(second.Notices, "\n"), "migrated images: externalized 1, kept inline 0") {
		t.Fatalf("second RunSource backfill notice mismatch: %v", second.Notices)
	}
}
```
Replace with:
```go
	if !strings.Contains(strings.Join(second.Notices, "\n"), "migrated images: externalized 1, kept inline 0") {
		t.Fatalf("second RunSource backfill notice mismatch: %v", second.Notices)
	}
}

func urlImageBlock(u string) string {
	b, _ := json.Marshal(map[string]any{
		"type":   "image",
		"source": map[string]any{"type": "url", "url": u},
	})
	return string(b)
}

func filesUnderDir(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			return nil
		}
		body, rerr := os.ReadFile(p)
		if rerr == nil {
			rel, _ := filepath.Rel(dir, p)
			out[rel] = string(body)
		}
		return nil
	})
	return out
}

func sameFileMap(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if bv, ok := b[k]; !ok || bv != v {
			return false
		}
	}
	return true
}

func TestExternalizeRowImagesWritesReferenceAndPreservesOtherParts(t *testing.T) {
	root := t.TempDir()
	pngBytes := testPNGBytes(t)
	textA := textPartBlock(t, "alpha")
	textB := textPartBlock(t, "omega")
	row := parsedRow{MessageID: "m-ref-1", PartsJSON: partsJSONOf(t, textA, base64ImageBlock("image/png", base64.StdEncoding.EncodeToString(pngBytes)), textB)}
	orig := row.PartsJSON

	w, k := externalizeRowImages(root, "sess-1", &row, false)
	if w != 1 || k != 0 || row.PartsJSON == orig {
		t.Fatalf("w=%d k=%d changed=%v, want 1/0/true", w, k, row.PartsJSON != orig)
	}
	var raw []json.RawMessage
	if err := json.Unmarshal([]byte(row.PartsJSON), &raw); err != nil || len(raw) != 3 {
		t.Fatalf("parts len=%d err=%v", len(raw), err)
	}
	if string(raw[0]) != textA || string(raw[2]) != textB {
		t.Fatalf("non-image parts changed: %s / %s", raw[0], raw[2])
	}
	refs := state.ExtractFileRefInfos(row.PartsJSON)
	if len(refs) != 1 {
		t.Fatalf("refs=%d want 1", len(refs))
	}
	wantDir := filepath.Join(root, ".forebrain", "attachments", "migrated", "sess-1")
	if refs[0].MIMEType != "image/png" || filepath.Dir(refs[0].FileID) != wantDir || filepath.Base(refs[0].FileID) != refs[0].Label {
		t.Fatalf("unexpected ref: %+v want dir %s", refs[0], wantDir)
	}
	body, err := os.ReadFile(refs[0].FileID)
	if err != nil || !bytes.Equal(body, pngBytes) {
		t.Fatalf("file bytes mismatch err=%v", err)
	}
	parsedParts, _, _, _ := state.ParseMessageParts(row.PartsJSON, "")
	wantPlaceholder := "[attachment] " + refs[0].Label + " (image/png)"
	if len(parsedParts) != 3 || parsedParts[0].Text != "alpha" || parsedParts[1].Text != wantPlaceholder || parsedParts[2].Text != "omega" {
		t.Fatalf("rehydrated placeholder sequence mismatch: %+v", parsedParts)
	}
}

func TestExternalizeRowImagesSniffsSupportedFormatsAndExtensions(t *testing.T) {
	pngBytes := testPNGBytes(t)
	var jbuf bytes.Buffer
	if err := jpeg.Encode(&jbuf, image.NewRGBA(image.Rect(0, 0, 4, 4)), nil); err != nil {
		t.Fatal(err)
	}
	var gbuf bytes.Buffer
	if err := gif.Encode(&gbuf, image.NewPaletted(image.Rect(0, 0, 2, 2), palette.Plan9), nil); err != nil {
		t.Fatal(err)
	}
	webpBytes := append([]byte("RIFF"), 0x24, 0x00, 0x00, 0x00)
	webpBytes = append(webpBytes, []byte("WEBPVP8 ")...)

	cases := []struct {
		name, media, wantMIME, ext string
		data                       []byte
	}{
		{"png", "image/png", "image/png", ".png", pngBytes},
		{"jpeg", "image/jpeg", "image/jpeg", ".jpg", jbuf.Bytes()},
		{"gif", "image/gif", "image/gif", ".gif", gbuf.Bytes()},
		{"webp", "image/webp", "image/webp", ".webp", webpBytes},
		{"sniff overrides declared png for jpeg bytes", "image/png", "image/jpeg", ".jpg", jbuf.Bytes()},
	}
	for _, tc := range cases {
		root := t.TempDir()
		row := parsedRow{MessageID: "m-fmt", PartsJSON: partsJSONOf(t, base64ImageBlock(tc.media, base64.StdEncoding.EncodeToString(tc.data)))}
		w, k := externalizeRowImages(root, "s-fmt", &row, false)
		if w != 1 || k != 0 {
			t.Errorf("%s: w=%d k=%d, want 1/0", tc.name, w, k)
			continue
		}
		refs := state.ExtractFileRefInfos(row.PartsJSON)
		if len(refs) != 1 || refs[0].MIMEType != tc.wantMIME || !strings.HasSuffix(refs[0].FileID, tc.ext) || !strings.HasSuffix(refs[0].Label, tc.ext) {
			t.Errorf("%s: unexpected refs %+v want mime %s ext %s", tc.name, refs, tc.wantMIME, tc.ext)
			continue
		}
		body, err := os.ReadFile(refs[0].FileID)
		if err != nil || !bytes.Equal(body, tc.data) {
			t.Errorf("%s: file bytes mismatch err=%v", tc.name, err)
		}
	}

	root := t.TempDir()
	row := parsedRow{MessageID: "m-nonimg", PartsJSON: partsJSONOf(t, base64ImageBlock("application/pdf", base64.StdEncoding.EncodeToString(pngBytes)))}
	orig := row.PartsJSON
	w, k := externalizeRowImages(root, "s-fmt", &row, false)
	if w != 0 || k != 1 || row.PartsJSON != orig {
		t.Fatalf("non-image media_type must stay inline: w=%d k=%d", w, k)
	}
	if _, err := os.Stat(filepath.Join(root, ".forebrain")); !os.IsNotExist(err) {
		t.Fatalf(".forebrain created for non-image media_type: err=%v", err)
	}
}

func TestExternalizeRowImagesKeepsInvalidBase64InlineWithoutCreatingDir(t *testing.T) {
	badData := []string{"aGk=", "!!!not-base64!!!"}
	for _, d := range badData {
		root := t.TempDir()
		row := parsedRow{MessageID: "m-bad", PartsJSON: partsJSONOf(t, base64ImageBlock("image/png", d))}
		orig := row.PartsJSON
		w, k := externalizeRowImages(root, "s-bad", &row, false)
		if w != 0 || k != 1 || row.PartsJSON != orig {
			t.Fatalf("data=%q: want kept inline 0/1, got w=%d k=%d", d, w, k)
		}
		if _, err := os.Stat(filepath.Join(root, ".forebrain")); !os.IsNotExist(err) {
			t.Fatalf("data=%q: .forebrain created for bad-only row: err=%v", d, err)
		}
	}

	root := t.TempDir()
	badBlock := base64ImageBlock("image/png", "aGk=")
	row := parsedRow{MessageID: "m-mixed", PartsJSON: partsJSONOf(t, badBlock, base64ImageBlock("image/png", base64.StdEncoding.EncodeToString(testPNGBytes(t))))}
	w, k := externalizeRowImages(root, "s-bad", &row, false)
	if w != 1 || k != 1 || !strings.Contains(row.PartsJSON, `"data":"aGk="`) || len(state.ExtractFileRefInfos(row.PartsJSON)) != 1 {
		t.Fatalf("mixed row: w=%d k=%d parts=%s", w, k, row.PartsJSON)
	}
}

func TestExternalizeRowImagesLeavesURLImagesUntouchedAndUncounted(t *testing.T) {
	root := t.TempDir()
	u := urlImageBlock("https://example.com/pic.png")
	onlyURL := parsedRow{MessageID: "m-url", PartsJSON: partsJSONOf(t, u)}
	w, k := externalizeRowImages(root, "s-url", &onlyURL, false)
	if w != 0 || k != 0 || onlyURL.PartsJSON != partsJSONOf(t, u) {
		t.Fatalf("url-only row must be untouched and uncounted: w=%d k=%d parts=%s", w, k, onlyURL.PartsJSON)
	}
	if _, err := os.Stat(filepath.Join(root, ".forebrain")); !os.IsNotExist(err) {
		t.Fatalf("url-only row created .forebrain: err=%v", err)
	}

	mixed := parsedRow{MessageID: "m-url2", PartsJSON: partsJSONOf(t, u, base64ImageBlock("image/png", base64.StdEncoding.EncodeToString(testPNGBytes(t))))}
	w, k = externalizeRowImages(root, "s-url", &mixed, false)
	var raw []json.RawMessage
	if err := json.Unmarshal([]byte(mixed.PartsJSON), &raw); err != nil || len(raw) != 2 {
		t.Fatalf("mixed url parts unmarshal failed: err=%v", err)
	}
	if w != 1 || k != 0 || string(raw[0]) != u {
		t.Fatalf("url part must stay byte-identical and uncounted: w=%d k=%d first=%s", w, k, raw[0])
	}
}

func TestExternalizeRowImagesIsIdempotentOnSecondCall(t *testing.T) {
	root := t.TempDir()
	row := parsedRow{MessageID: "m-idem", PartsJSON: partsJSONOf(t, base64ImageBlock("image/png", base64.StdEncoding.EncodeToString(testPNGBytes(t))))}
	w1, k1 := externalizeRowImages(root, "s-idem", &row, false)
	if w1 != 1 || k1 != 0 {
		t.Fatalf("first call w=%d k=%d", w1, k1)
	}
	parts1 := row.PartsJSON
	refs := state.ExtractFileRefInfos(parts1)
	st1, err := os.Stat(refs[0].FileID)
	if err != nil {
		t.Fatal(err)
	}
	w2, k2 := externalizeRowImages(root, "s-idem", &row, false)
	st2, err := os.Stat(refs[0].FileID)
	if err != nil {
		t.Fatal(err)
	}
	if w2 != 0 || k2 != 0 || row.PartsJSON != parts1 || !st1.ModTime().Equal(st2.ModTime()) {
		t.Fatalf("second call not idempotent: w=%d k=%d mtimeChanged=%v", w2, k2, !st1.ModTime().Equal(st2.ModTime()))
	}
}

func TestExternalizeRowImagesSanitizesTraversalIDsInsideRoot(t *testing.T) {
	pngBytes := testPNGBytes(t)
	for i, targetID := range []string{"../evil", "..", "a/b\\c"} {
		base := t.TempDir()
		root := filepath.Join(base, "proj")
		if err := os.MkdirAll(root, 0o755); err != nil {
			t.Fatal(err)
		}
		row := parsedRow{MessageID: "../../.ssh/authorized_keys", PartsJSON: partsJSONOf(t, base64ImageBlock("image/png", base64.StdEncoding.EncodeToString(pngBytes)))}
		w, k := externalizeRowImages(root, targetID, &row, false)
		if w != 1 || k != 0 {
			t.Fatalf("case %d: w=%d k=%d", i, w, k)
		}
		refs := state.ExtractFileRefInfos(row.PartsJSON)
		rel, err := filepath.Rel(root, refs[0].FileID)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			t.Fatalf("case %d: path escaped root: rel=%q err=%v", i, rel, err)
		}
		migPrefix := filepath.Join(".forebrain", "attachments", "migrated") + string(filepath.Separator)
		if !strings.HasPrefix(rel, migPrefix) {
			t.Fatalf("case %d: path outside migrated dir: rel=%q", i, rel)
		}
		body, err := os.ReadFile(refs[0].FileID)
		if err != nil || !bytes.Equal(body, pngBytes) {
			t.Fatalf("case %d: file bytes mismatch err=%v", i, err)
		}
		if _, err := os.Stat(filepath.Join(base, "evil")); !os.IsNotExist(err) {
			t.Fatalf("case %d: evil path created outside root: err=%v", i, err)
		}
	}
}

func TestExternalizeRowImagesDoesNotCreateNonexistentRoot(t *testing.T) {
	pngBlock := base64ImageBlock("image/png", base64.StdEncoding.EncodeToString(testPNGBytes(t)))
	base := t.TempDir()
	missingRoot := filepath.Join(base, "missing", "nested")
	for _, root := range []string{missingRoot, "", filepath.Join("rel-nonexistent", "proj")} {
		row := parsedRow{MessageID: "m-noroot", PartsJSON: partsJSONOf(t, pngBlock)}
		orig := row.PartsJSON
		w, k := externalizeRowImages(root, "s-noroot", &row, false)
		if w != 0 || k != 1 || row.PartsJSON != orig {
			t.Fatalf("root=%q: w=%d k=%d, want 0/1 unchanged", root, w, k)
		}
	}
	if _, err := os.Stat(filepath.Join(base, "missing")); !os.IsNotExist(err) {
		t.Fatalf("nonexistent root parent was created: err=%v", err)
	}
	if _, err := os.Stat("rel-nonexistent"); !os.IsNotExist(err) {
		t.Fatalf("relative root was created in cwd: err=%v", err)
	}
}

func TestExternalizeRowImagesRejectsSymlinkEscapeOutsideRoot(t *testing.T) {
	subs := []string{
		filepath.Join(".forebrain", "attachments", "migrated"),
		filepath.Join(".forebrain", "attachments"),
		".forebrain",
	}
	for _, sub := range subs {
		root := t.TempDir()
		outside := t.TempDir()
		linkPath := filepath.Join(root, sub)
		if err := os.MkdirAll(filepath.Dir(linkPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if serr := os.Symlink(outside, linkPath); serr != nil {
			if errors.Is(serr, os.ErrPermission) {
				t.Skipf("symlink privilege error: %v", serr)
			}
			t.Fatalf("os.Symlink(%q): %v", sub, serr)
		}
		orig := partsJSONOf(t, base64ImageBlock("image/png", base64.StdEncoding.EncodeToString(testPNGBytes(t))))
		row := parsedRow{MessageID: "m-sym", PartsJSON: orig}
		w, k := externalizeRowImages(root, "s-sym", &row, false)
		if w != 0 || k != 1 || row.PartsJSON != orig {
			t.Fatalf("sub=%s symlink escape not rejected: w=%d k=%d", sub, w, k)
		}
		if got := filesUnderDir(t, outside); len(got) != 0 {
			t.Fatalf("sub=%s wrote %d files outside root", sub, len(got))
		}
	}
}

func TestExternalizeRowImagesKeepsInlineWhenTargetDirIsReadOnly(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root bypasses directory mode bits")
	}
	root := t.TempDir()
	dir := filepath.Join(root, ".forebrain", "attachments", "migrated", safeSegment("s-ro"))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	defer func() { _ = os.Chmod(dir, 0o755) }()
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	orig := partsJSONOf(t, base64ImageBlock("image/png", base64.StdEncoding.EncodeToString(testPNGBytes(t))))
	row := parsedRow{MessageID: "m-ro", PartsJSON: orig}
	w, k := externalizeRowImages(root, "s-ro", &row, false)
	if w != 0 || k != 1 || row.PartsJSON != orig {
		t.Fatalf("read-only dir must keep inline: w=%d k=%d", w, k)
	}
	if got := filesUnderDir(t, dir); len(got) != 0 {
		t.Fatalf("read-only dir gained files: %d", len(got))
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestExternalizeRowImagesHandlesSameSizeDifferentBytesCollisionSafely(t *testing.T) {
	png1 := testPNGBytes(t)
	png2 := append([]byte(nil), png1...)
	png2[len(png2)-1] ^= 0xff
	if len(png1) != len(png2) || bytes.Equal(png1, png2) || llm.ImageMIMEType("", png2) != "image/png" {
		t.Fatalf("test fixture bytes not same-size different-bytes valid PNG")
	}

	probeRoot := t.TempDir()
	probeRow := parsedRow{MessageID: "m-coll", PartsJSON: partsJSONOf(t, base64ImageBlock("image/png", base64.StdEncoding.EncodeToString(png2)))}
	if w, k := externalizeRowImages(probeRoot, "s-coll", &probeRow, false); w != 1 || k != 0 {
		t.Fatalf("probe externalize failed: %d/%d", w, k)
	}
	probeRefs := state.ExtractFileRefInfos(probeRow.PartsJSON)
	candName := probeRefs[0].Label

	root := t.TempDir()
	plantedDir := filepath.Join(root, ".forebrain", "attachments", "migrated", "s-coll")
	if err := os.MkdirAll(plantedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	plantedPath := filepath.Join(plantedDir, candName)
	if err := os.WriteFile(plantedPath, png1, 0o600); err != nil {
		t.Fatal(err)
	}
	row := parsedRow{MessageID: "m-coll", PartsJSON: partsJSONOf(t, base64ImageBlock("image/png", base64.StdEncoding.EncodeToString(png2)))}
	w, k := externalizeRowImages(root, "s-coll", &row, false)
	if w != 1 || k != 0 {
		t.Fatalf("collision case w=%d k=%d, want 1/0", w, k)
	}
	gotPlanted, err := os.ReadFile(plantedPath)
	if err != nil || !bytes.Equal(gotPlanted, png1) {
		t.Fatalf("pre-existing different-bytes file was modified: err=%v", err)
	}
	refs := state.ExtractFileRefInfos(row.PartsJSON)
	if len(refs) != 1 || refs[0].FileID == plantedPath {
		t.Fatalf("collision did not disambiguate path: refs=%+v planted=%s", refs, plantedPath)
	}
	gotNew, err := os.ReadFile(refs[0].FileID)
	if err != nil || !bytes.Equal(gotNew, png2) {
		t.Fatalf("new row reference does not point to new bytes: err=%v", err)
	}

	// Same bytes at the same candidate path reuse the existing file without writing another.
	probeRow2 := parsedRow{MessageID: "m-coll", PartsJSON: partsJSONOf(t, base64ImageBlock("image/png", base64.StdEncoding.EncodeToString(png2)))}
	if w, k := externalizeRowImages(probeRoot, "s-coll", &probeRow2, false); w != 1 || k != 0 {
		t.Fatalf("identical bytes reuse w=%d k=%d", w, k)
	}
	refs2 := state.ExtractFileRefInfos(probeRow2.PartsJSON)
	if len(refs2) != 1 || refs2[0].FileID != probeRefs[0].FileID || len(filesUnderDir(t, filepath.Join(probeRoot, ".forebrain"))) != 1 {
		t.Fatalf("identical bytes not reused cleanly: %+v", refs2)
	}
}

func TestBackfillSessionsIsANoOpOnASecondRun(t *testing.T) {
	ctx := context.Background()
	textBlock := textPartBlock(t, "noop")
	imgBlock := base64ImageBlock("image/png", base64.StdEncoding.EncodeToString(testPNGBytes(t)))
	inlineParts := partsJSONOf(t, textBlock, imgBlock)
	srcRoot := writeClaudeSourceFixture(t, "s-backfill-noop", []string{textBlock, imgBlock})
	opts := newImageImportOptions(t, srcRoot, false)

	r1, err := RunSource(ctx, "claude", opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	targetID := importedTargetID(t, r1)
	migratedRoot := filepath.Join(sessionCwdOf(t, opts, targetID), ".forebrain", "attachments", "migrated")
	if _, err := opts.DB.ExecContext(ctx, dbx.Rebind(dbx.DialectOf(opts.DB), `UPDATE fb_messages SET parts=? WHERE session_id=?`), inlineParts, targetID); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(migratedRoot); err != nil {
		t.Fatal(err)
	}
	r2, err := RunSource(ctx, "claude", opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(r2.Notices, "\n"), "migrated images: externalized 1, kept inline 0") {
		t.Fatalf("backfill run notice = %v", r2.Notices)
	}
	partsAfter := readSessionParts(t, opts, targetID)
	if len(state.ExtractFileRefInfos(partsAfter)) != 1 {
		t.Fatalf("second RunSource did not backfill inline row: %s", partsAfter)
	}
	filesAfterBackfill := filesUnderDir(t, migratedRoot)
	if len(filesAfterBackfill) != 1 {
		t.Fatalf("expected 1 backfilled file, got %d", len(filesAfterBackfill))
	}
	w, k, err := backfillInlineImages(ctx, opts)
	if err != nil || w != 0 || k != 0 {
		t.Fatalf("direct backfill after externalization: w=%d k=%d err=%v", w, k, err)
	}
	r3, err := RunSource(ctx, "claude", opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	if again := readSessionParts(t, opts, targetID); again != partsAfter {
		t.Fatalf("third RunSource changed parts")
	}
	if afterFiles := filesUnderDir(t, migratedRoot); !sameFileMap(filesAfterBackfill, afterFiles) {
		t.Fatalf("third RunSource rewrote files")
	}
	if strings.Contains(strings.Join(r3.Notices, "\n"), "migrated images:") || strings.Contains(strings.Join(r3.Notices, "\n"), "image backfill") {
		t.Fatalf("unexpected notice on no-op run: %v", r3.Notices)
	}
}

func TestBackfillSessionsReportsNonDuplicatedImageTotals(t *testing.T) {
	ctx := context.Background()
	pngB64 := base64.StdEncoding.EncodeToString(testPNGBytes(t))
	blocks := []string{textPartBlock(t, "mixed"), base64ImageBlock("image/png", pngB64), base64ImageBlock("image/png", "aGk=")}
	srcRoot := writeClaudeSourceFixture(t, "s-counts", blocks)
	opts := newImageImportOptions(t, srcRoot, false)

	report, err := RunSource(ctx, "claude", opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Sessions) != 1 {
		t.Fatalf("sessions=%d", len(report.Sessions))
	}
	outcome := report.Sessions[0]
	if outcome.ImagesWritten != 1 || outcome.ImagesKept != 1 {
		t.Fatalf("outcome ImagesWritten=%d ImagesKept=%d, want 1/1", outcome.ImagesWritten, outcome.ImagesKept)
	}
	if !strings.Contains(strings.Join(report.Notices, "\n"), "migrated images: externalized 1, kept inline 1") {
		t.Fatalf("notice not non-duplicated: %v", report.Notices)
	}
	parts := readSessionParts(t, opts, outcome.TargetID)
	if !strings.Contains(parts, `"type":"file_reference"`) || !strings.Contains(parts, `"data":"aGk="`) || strings.Contains(parts, pngB64) {
		t.Fatalf("parts storage wrong: %s", parts)
	}
}

func TestBackfillSessionsLeavesOnlyUnexternalizableInlineImages(t *testing.T) {
	ctx := context.Background()
	pngB64 := base64.StdEncoding.EncodeToString(testPNGBytes(t))
	textBlock := textPartBlock(t, "t")
	pngBlock := base64ImageBlock("image/png", pngB64)
	badBlock := base64ImageBlock("image/png", "aGk=")

	src1 := writeClaudeSourceFixture(t, "s-mig-1", []string{textBlock, pngBlock})
	opts := newImageImportOptions(t, src1, false)
	r1, err := RunSource(ctx, "claude", opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	tid1 := importedTargetID(t, r1)

	src2 := writeClaudeSourceFixture(t, "s-nat-2", []string{textBlock, pngBlock})
	opts.SourceRoot = src2
	r2, err := RunSource(ctx, "claude", opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	var tid2 string
	for _, s := range r2.Sessions {
		if s.SourcePath != "" && strings.Contains(s.SourcePath, "s-nat-2.jsonl") {
			tid2 = s.TargetID
		}
	}
	if tid2 == "" || tid2 == tid1 {
		t.Fatalf("could not locate second imported session: %+v", r2.Sessions)
	}

	inlineMig := partsJSONOf(t, textBlock, pngBlock, badBlock)
	inlineNative := partsJSONOf(t, textBlock, pngBlock)
	if _, err := opts.DB.ExecContext(ctx, dbx.Rebind(dbx.DialectOf(opts.DB), `UPDATE fb_messages SET parts=? WHERE session_id=?`), inlineMig, tid1); err != nil {
		t.Fatal(err)
	}
	if _, err := opts.DB.ExecContext(ctx, dbx.Rebind(dbx.DialectOf(opts.DB), `UPDATE fb_messages SET parts=? WHERE session_id=?`), inlineNative, tid2); err != nil {
		t.Fatal(err)
	}
	if _, err := opts.DB.ExecContext(ctx, dbx.Rebind(dbx.DialectOf(opts.DB), `UPDATE fb_sessions SET origin='native' WHERE id=?`), tid2); err != nil {
		t.Fatal(err)
	}

	w, k, err := backfillInlineImages(ctx, opts)
	if err != nil || w != 1 || k != 1 {
		t.Fatalf("backfillInlineImages w=%d k=%d err=%v, want 1/1/nil", w, k, err)
	}
	migParts := readSessionParts(t, opts, tid1)
	if !strings.Contains(migParts, `"type":"file_reference"`) || !strings.Contains(migParts, `"data":"aGk="`) || strings.Contains(migParts, pngB64) {
		t.Fatalf("migrated row not externalized as expected: %s", migParts)
	}
	nativeParts := readSessionParts(t, opts, tid2)
	if nativeParts != inlineNative || !strings.Contains(nativeParts, pngB64) {
		t.Fatalf("native row was touched: %s", nativeParts)
	}

	rows, err := opts.DB.QueryContext(ctx, dbx.Rebind(dbx.DialectOf(opts.DB), `SELECT m.parts FROM fb_messages m JOIN fb_sessions s ON s.id=m.session_id WHERE s.origin='migrated' AND s.agent_id=?`), strings.TrimSpace(opts.AgentID))
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	remainingInline := 0
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			t.Fatal(err)
		}
		var parts []map[string]any
		if err := json.Unmarshal([]byte(p), &parts); err != nil {
			t.Fatal(err)
		}
		for _, b := range parts {
			bt, _ := b["type"].(string)
			if strings.TrimSpace(bt) != "image" {
				continue
			}
			src, _ := b["source"].(map[string]any)
			st, _ := src["type"].(string)
			if strings.TrimSpace(st) != "base64" {
				continue
			}
			d, _ := src["data"].(string)
			data, _ := base64.StdEncoding.DecodeString(strings.TrimSpace(d))
			if mime := llm.ImageMIMEType("", data); mime != "" {
				t.Fatalf("externalizable inline image (%s) still left in migrated parts: %s", mime, p)
			}
			remainingInline++
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if remainingInline != 1 {
		t.Fatalf("expected exactly the 1 unexternalizable aGk= block left inline, got %d", remainingInline)
	}

	// Page-boundary check: 200 unexternalizable inline rows on page 1 and 5 valid PNG rows on page 2.
	sidP := "s-page-boundary"
	keepTextP := textPartBlock(t, "page-kept")
	valTextP := textPartBlock(t, "page-valid")
	srcP := writeClaudeSourceFixture(t, sidP, []string{keepTextP, badBlock})
	optsP := newImageImportOptions(t, srcP, false)
	globP, gerrP := filepath.Glob(filepath.Join(srcP, "projects", "*", sidP+".jsonl"))
	if gerrP != nil || len(globP) != 1 {
		t.Fatalf("page source jsonl glob: n=%d err=%v", len(globP), gerrP)
	}
	rawFirstP, rfErrP := os.ReadFile(globP[0])
	if rfErrP != nil {
		t.Fatal(rfErrP)
	}
	var tmplP map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(rawFirstP), &tmplP); err != nil {
		t.Fatal(err)
	}
	var bufP bytes.Buffer
	for i := 0; i < 205; i++ {
		tb := keepTextP
		if i >= 200 {
			tb = valTextP
		}
		content := []json.RawMessage{json.RawMessage(tb), json.RawMessage(badBlock)}
		rec := map[string]any{
			"type":      "user",
			"uuid":      fmt.Sprintf("%s-u%d", sidP, i),
			"timestamp": fmt.Sprintf("2026-09-01T10:%02d:%02dZ", i/60, i%60),
			"cwd":       tmplP["cwd"],
			"gitBranch": "main",
			"sessionId": sidP,
			"message":   map[string]any{"role": "user", "content": content},
		}
		lb, merr := json.Marshal(rec)
		if merr != nil {
			t.Fatal(merr)
		}
		bufP.Write(lb)
		bufP.WriteByte('\n')
	}
	if err := os.WriteFile(globP[0], bufP.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	repP, impErrP := RunClaude(ctx, optsP, nil)
	if impErrP != nil {
		t.Fatal(impErrP)
	}
	targetP := importedTargetID(t, repP)
	var totalRowsP int
	if err := optsP.DB.QueryRowContext(ctx, dbx.Rebind(dbx.DialectOf(optsP.DB), `SELECT COUNT(*) FROM fb_messages WHERE session_id=?`), targetP).Scan(&totalRowsP); err != nil || totalRowsP != 205 {
		t.Fatalf("expected 205 imported rows for page session, got %d err=%v", totalRowsP, err)
	}
	validPartsP := partsJSONOf(t, valTextP, pngBlock)
	upResP, upErrP := optsP.DB.ExecContext(ctx, dbx.Rebind(dbx.DialectOf(optsP.DB), `UPDATE fb_messages SET parts=? WHERE session_id=? AND parts LIKE '%page-valid%'`), validPartsP, targetP)
	if upErrP != nil {
		t.Fatal(upErrP)
	}
	if nUp, rerr := upResP.RowsAffected(); rerr != nil || nUp != 5 {
		t.Fatalf("expected to seed 5 valid rows on page 2, affected=%d err=%v", nUp, rerr)
	}
	wP, kP, bErrP := backfillInlineImages(ctx, optsP)
	if bErrP != nil || wP != 5 || kP != 200 {
		t.Fatalf("page-boundary backfill w=%d k=%d err=%v, want 5/200/nil", wP, kP, bErrP)
	}
	var inlineLeftP int
	if err := optsP.DB.QueryRowContext(ctx, dbx.Rebind(dbx.DialectOf(optsP.DB), `SELECT COUNT(*) FROM fb_messages WHERE session_id=? AND parts LIKE '%"type":"image"%'`), targetP).Scan(&inlineLeftP); err != nil || inlineLeftP != 200 {
		t.Fatalf("expected 200 inline rows left after page backfill, got %d err=%v", inlineLeftP, err)
	}
	w2P, k2P, bErr2P := backfillInlineImages(ctx, optsP)
	if bErr2P != nil || w2P != 0 || k2P != 200 {
		t.Fatalf("second page backfill w=%d k=%d err=%v, want 0/200/nil", w2P, k2P, bErr2P)
	}

	// Delta externalization check: RunClaude has no post-import backfill, so delta ImagesWritten pins S4.
	sidD := "s-claude-delta-cover"
	textD := textPartBlock(t, "delta-first")
	srcD := writeClaudeSourceFixture(t, sidD, []string{textD})
	optsD := newImageImportOptions(t, srcD, false)
	repD1, errD1 := RunClaude(ctx, optsD, nil)
	if errD1 != nil {
		t.Fatal(errD1)
	}
	targetD := importedTargetID(t, repD1)
	beforePartsD := readSessionParts(t, optsD, targetD)
	globD, gerrD := filepath.Glob(filepath.Join(srcD, "projects", "*", sidD+".jsonl"))
	if gerrD != nil || len(globD) != 1 {
		t.Fatalf("delta jsonl glob: n=%d err=%v", len(globD), gerrD)
	}
	rec2D := map[string]any{
		"type":      "user",
		"uuid":      sidD + "-u2",
		"timestamp": "2026-09-01T10:05:00Z",
		"cwd":       tmplP["cwd"],
		"gitBranch": "main",
		"sessionId": sidD,
		"message": map[string]any{
			"role": "user",
			"content": []json.RawMessage{
				json.RawMessage(textPartBlock(t, "delta-second")),
				json.RawMessage(pngBlock),
			},
		},
	}
	line2D, mErrD := json.Marshal(rec2D)
	if mErrD != nil {
		t.Fatal(mErrD)
	}
	fD, oErrD := os.OpenFile(globD[0], os.O_APPEND|os.O_WRONLY, 0o644)
	if oErrD != nil {
		t.Fatal(oErrD)
	}
	if _, wErrD := fD.Write(append(line2D, '\n')); wErrD != nil {
		_ = fD.Close()
		t.Fatal(wErrD)
	}
	if cErrD := fD.Close(); cErrD != nil {
		t.Fatal(cErrD)
	}
	repD2, errD2 := RunClaude(ctx, optsD, nil)
	if errD2 != nil {
		t.Fatal(errD2)
	}
	foundD := false
	for _, outD := range repD2.Sessions {
		if outD.TargetID == targetD {
			foundD = true
			if outD.Status != StatusUpdated || outD.Messages != 1 || outD.ImagesWritten != 1 {
				t.Fatalf("delta outcome = %+v, want StatusUpdated Messages=1 ImagesWritten=1", outD)
			}
		}
	}
	if !foundD {
		t.Fatalf("delta RunClaude returned no outcome for %s: %+v", targetD, repD2.Sessions)
	}
	rowsD, qErrD := optsD.DB.QueryContext(ctx, dbx.Rebind(dbx.DialectOf(optsD.DB), `SELECT parts FROM fb_messages WHERE session_id=?`), targetD)
	if qErrD != nil {
		t.Fatal(qErrD)
	}
	var partsListD []string
	for rowsD.Next() {
		var s string
		if err := rowsD.Scan(&s); err != nil {
			_ = rowsD.Close()
			t.Fatal(err)
		}
		partsListD = append(partsListD, s)
	}
	rowsErrD := rowsD.Err()
	_ = rowsD.Close()
	if rowsErrD != nil || len(partsListD) != 2 {
		t.Fatalf("expected 2 message rows after delta, got %d err=%v", len(partsListD), rowsErrD)
	}
	pngBytesD := testPNGBytes(t)
	sawOldD, sawNewD := false, false
	for _, p := range partsListD {
		if p == beforePartsD {
			sawOldD = true
			continue
		}
		if strings.Contains(p, `"type":"image"`) {
			t.Fatalf("delta row still has inline image after RunClaude: %s", p)
		}
		refsD := state.ExtractFileRefInfos(p)
		if len(refsD) != 1 {
			t.Fatalf("delta row file_reference count = %d, want 1: %s", len(refsD), p)
		}
		bodyD, bErrD := os.ReadFile(refsD[0].FileID)
		if bErrD != nil || !bytes.Equal(bodyD, pngBytesD) {
			t.Fatalf("delta attachment bytes mismatch: err=%v", bErrD)
		}
		sawNewD = true
	}
	if !sawOldD || !sawNewD {
		t.Fatalf("delta rows missing unchanged first row or externalized new row: sawOld=%v sawNew=%v", sawOldD, sawNewD)
	}
}

func TestBackfillSessionsDryRunNeverWritesFilesOrDB(t *testing.T) {
	ctx := context.Background()
	textBlock := textPartBlock(t, "dry")
	imgBlock := base64ImageBlock("image/png", base64.StdEncoding.EncodeToString(testPNGBytes(t)))
	inlineParts := partsJSONOf(t, textBlock, imgBlock)
	srcRoot := writeClaudeSourceFixture(t, "s-dry-run", []string{textBlock, imgBlock})
	opts := newImageImportOptions(t, srcRoot, false)

	r, err := RunSource(ctx, "claude", opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	targetID := importedTargetID(t, r)
	sessCwd := sessionCwdOf(t, opts, targetID)
	if _, err := opts.DB.ExecContext(ctx, dbx.Rebind(dbx.DialectOf(opts.DB), `UPDATE fb_messages SET parts=? WHERE session_id=?`), inlineParts, targetID); err != nil {
		t.Fatal(err)
	}
	migratedRoot := filepath.Join(sessCwd, ".forebrain", "attachments", "migrated")
	beforeFiles := filesUnderDir(t, migratedRoot)
	beforeDBParts := readSessionParts(t, opts, targetID)

	dryOpts := *opts
	dryOpts.DryRun = true
	dryReport, err := RunSource(ctx, "claude", &dryOpts, nil)
	if err != nil {
		t.Fatal(err)
	}
	if after := readSessionParts(t, opts, targetID); after != beforeDBParts {
		t.Fatalf("dry run mutated DB parts: %s", after)
	}
	if afterFiles := filesUnderDir(t, migratedRoot); !sameFileMap(beforeFiles, afterFiles) {
		t.Fatalf("dry run changed attachment files: before=%d after=%d", len(beforeFiles), len(afterFiles))
	}
	joined := strings.Join(dryReport.Notices, "\n")
	if strings.Contains(joined, "migrated images:") || strings.Contains(joined, "image backfill") {
		t.Fatalf("dry run ran backfill or externalization summary: notices=%v", dryReport.Notices)
	}

	helperRow := parsedRow{MessageID: "dry-row", PartsJSON: inlineParts}
	hw, hk := externalizeRowImages(sessCwd, targetID, &helperRow, true)
	if hw != 1 || hk != 0 || helperRow.PartsJSON != inlineParts {
		t.Fatalf("helper dry run mutated row or miscounted: hw=%d hk=%d", hw, hk)
	}
	if afterFiles := filesUnderDir(t, migratedRoot); !sameFileMap(beforeFiles, afterFiles) {
		t.Fatalf("helper dry run wrote files")
	}
}
```
<!-- END EDIT -->

**Step 3 Verify（`s3` 全绿）**：运行下面整块。它依次串行核对：`gofmt` 4 个 `.go` 文件为空、`go vet` 通过；全部新测试 `-list` 恰为 **16** 个且 `-v` 运行 `top_pass=16 top_fail=0 skip=0`；指定的 5 个既有会话/导入测试 `-list` 恰为 5 个且 `top_pass=5 top_fail=0`；对全部 16 个新测试跑 `-race`（`top_pass=16 race=0`）；全量 `./pkg/architecture` `ok`（证明 308 快照守卫、dialect arms、fan-out 不变、`TestImportsAreGroupedStdlibFirst`、零/单下划线文件名、`graph.json` 零 diff 全过）。

期望退出码 0，脚本末尾依次打印这 4 行 marker：

```text
S3_NEW_OK list=16 top_pass=16 top_fail=0 skip=0
S3_EXISTING_OK list=5 top_pass=5 top_fail=0
S3_RACE_OK top_pass=16 race=0
S3_GREEN_OK arch=ok
```

失败触发 **STOP #4**（若是快照/SQL 相关架构断言失败见 **STOP #5**）。

```bash
# plan490: s3-green-verify
set -eu
WORK="$(mktemp -d /private/tmp/fb-490-s3-green-verify.XXXXXX)"
FOREBRAIN_HOME="$WORK/home"
GOTMPDIR="$WORK/gotmp"
TMPDIR="$GOTMPDIR"
mkdir -p "$FOREBRAIN_HOME" "$GOTMPDIR"
PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
CGO_ENABLED=1
GOPROXY=off
export PKG_CONFIG_PATH CGO_ENABLED GOPROXY FOREBRAIN_HOME GOTMPDIR TMPDIR
unset FOREBRAIN_MIGRATE_REALDATA
trap 'rm -rf "$WORK"' EXIT
[ -z "$(gofmt -l pkg/migrate/images.go pkg/migrate/images_test.go pkg/migrate/sessions.go pkg/migrate/plan.go)" ] || { echo "FAIL gofmt at s3: $(gofmt -l pkg/migrate/images.go pkg/migrate/images_test.go pkg/migrate/sessions.go pkg/migrate/plan.go)" >&2; exit 1; }
go vet -tags fts5 ./pkg/migrate >"$WORK/vet.log" 2>&1 || { cat "$WORK/vet.log" >&2; echo "FAIL s3 vet" >&2; exit 1; }
RE_NEW='^Test(BackfillSessions|ExternalizeRowImages|RunClaudeExternalizesTheImagesItImports)'
LL="$WORK/newlist.log"
lrc=0
go test -tags fts5 ./pkg/migrate -list "$RE_NEW" -count=1 >"$LL" 2>&1 || lrc=$?
list_n=$(grep -cE '^Test' "$LL" || true)
[ "$lrc" = "0" ] && [ "$list_n" = "16" ] || { cat "$LL" >&2; echo "FAIL s3 new list lrc=$lrc list_n=$list_n" >&2; exit 1; }
LOG="$WORK/new.log"
rc=0
go test -tags fts5 ./pkg/migrate -run "$RE_NEW" -count=1 -v -timeout=120s >"$LOG" 2>&1 || rc=$?
top_pass=$(grep -cE '^--- PASS:' "$LOG" || true)
top_fail=$(grep -cE '^--- FAIL:' "$LOG" || true)
skip_n=$(grep -cE '^--- SKIP:' "$LOG" || true)
if [ "$rc" != "0" ] || [ "$top_pass" != "16" ] || [ "$top_fail" != "0" ] || [ "$skip_n" != "0" ]; then
  tail -n 80 "$LOG" >&2
  echo "FAIL s3 new tests rc=$rc top_pass=$top_pass top_fail=$top_fail skip=$skip_n" >&2
  exit 1
fi
printf 'S3_NEW_OK list=%s top_pass=%s top_fail=%s skip=%s\n' "$list_n" "$top_pass" "$top_fail" "$skip_n"

RE_EX='^(TestRunClaudeImportsEverythingAndIsIdempotent|TestRunClaudeDryRunWritesNothing|TestImportBindsConversationsToAProject|TestImportSessionReplayAndBoundary|TestImportSubagentSession)$'
EL="$WORK/exlist.log"
lrc=0
go test -tags fts5 ./pkg/migrate -list "$RE_EX" -count=1 >"$EL" 2>&1 || lrc=$?
elist_n=$(grep -cE '^Test' "$EL" || true)
[ "$lrc" = "0" ] && [ "$elist_n" = "5" ] || { echo "FAIL s3 existing list lrc=$lrc n=$elist_n" >&2; exit 1; }
ELOG="$WORK/ex.log"
rc=0
go test -tags fts5 ./pkg/migrate -run "$RE_EX" -count=1 -v -timeout=120s >"$ELOG" 2>&1 || rc=$?
etop_pass=$(grep -cE '^--- PASS:' "$ELOG" || true)
etop_fail=$(grep -cE '^--- FAIL:' "$ELOG" || true)
if [ "$rc" != "0" ] || [ "$etop_pass" != "5" ] || [ "$etop_fail" != "0" ]; then
  tail -n 80 "$ELOG" >&2
  echo "FAIL s3 existing tests rc=$rc pass=$etop_pass fail=$etop_fail" >&2
  exit 1
fi
printf 'S3_EXISTING_OK list=%s top_pass=%s top_fail=%s\n' "$elist_n" "$etop_pass" "$etop_fail"

RLOG="$WORK/race.log"
rc=0
go test -tags fts5 -race ./pkg/migrate -run "$RE_NEW" -count=1 -v -timeout=120s >"$RLOG" 2>&1 || rc=$?
rpass=$(grep -cE '^--- PASS:' "$RLOG" || true)
rfail=$(grep -cE '^--- FAIL:' "$RLOG" || true)
rrace=$(grep -c 'DATA RACE' "$RLOG" || true)
if [ "$rc" != "0" ] || [ "$rpass" != "16" ] || [ "$rfail" != "0" ] || [ "$rrace" != "0" ]; then
  tail -n 80 "$RLOG" >&2
  echo "FAIL s3 race rc=$rc pass=$rpass fail=$rfail race=$rrace" >&2
  exit 1
fi
printf 'S3_RACE_OK top_pass=%s race=%s\n' "$rpass" "$rrace"

ALOG="$WORK/arch.log"
rc=0
go test -tags fts5 ./pkg/architecture -count=1 -timeout=120s >"$ALOG" 2>&1 || rc=$?
aok=$(grep -cE '^ok[[:space:]]' "$ALOG" || true)
afail=$(grep -cE '^--- FAIL:' "$ALOG" || true)
if [ "$rc" != "0" ] || [ "$aok" != "1" ] || [ "$afail" != "0" ]; then
  tail -n 80 "$ALOG" >&2
  echo "FAIL s3 arch rc=$rc ok=$aok fail=$afail" >&2
  exit 1
fi
echo "S3_GREEN_OK arch=ok"
```

### Step 4: 提交前全量门禁（三块严格串行，一块过了再跑下一块）

所有 `s1`–`s3` 验证都过后，按顺序串行运行 Step 4 的三块全量门禁。任一块失败都不要提交，按 **STOP #9**（提交前门禁未过）或对应具体条件（数据安全/快照类见 **STOP #5**/**STOP #6**）汇报。

1. `precommit-migrate-full`：全量 `go test -tags fts5 ./pkg/migrate -count=1 -timeout=150s` → 期望 `rc=0`、`ok` 1 行、0 `--- FAIL:`、0 `build failed`，打印 `STEP4_MIGRATE_FULL_OK`。

```bash
# plan490: precommit-migrate-full
set -eu
WORK="$(mktemp -d /private/tmp/fb-490-precommit-migrate-full.XXXXXX)"
FOREBRAIN_HOME="$WORK/home"
GOTMPDIR="$WORK/gotmp"
TMPDIR="$GOTMPDIR"
mkdir -p "$FOREBRAIN_HOME" "$GOTMPDIR"
PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
CGO_ENABLED=1
GOPROXY=off
export PKG_CONFIG_PATH CGO_ENABLED GOPROXY FOREBRAIN_HOME GOTMPDIR TMPDIR
unset FOREBRAIN_MIGRATE_REALDATA
trap 'rm -rf "$WORK"' EXIT
test -z "$(git status --porcelain -- plans)"
LOG="$WORK/test.log"
rc=0
go test -tags fts5 ./pkg/migrate -count=1 -timeout=150s >"$LOG" 2>&1 || rc=$?
ok_n=$(grep -cE '^ok[[:space:]]' "$LOG" || true)
fail_n=$(grep -cE '^--- FAIL:' "$LOG" || true)
bf=$(grep -c 'build failed' "$LOG" || true)
if [ "$rc" != "0" ] || [ "$ok_n" != "1" ] || [ "$fail_n" != "0" ] || [ "$bf" != "0" ]; then
  tail -n 80 "$LOG" >&2
  echo "FAIL precommit migrate full rc=$rc ok=$ok_n fail=$fail_n bf=$bf" >&2
  exit 1
fi
echo "STEP4_MIGRATE_FULL_OK"
```

2. `precommit-migrate-race`：聚焦 `-race`——用与 Step 0 同一个显式 21 测试名正则（16 个新图片/回填测试 + 5 个既有会话导入测试，名字全部精确锚定 `$`，不受其它计划新增测试影响），块内先核对 `-list` 恰为 **21**，再运行 `go test -tags fts5 -race ./pkg/migrate`（`-count=1 -v -timeout=120s`）核对 `rc=0`、`top_pass=21`、`top_fail=0`、`skip=0`（`SKIP == 0` 证明 21 个全在真实执行）、`DATA RACE=0`、`build failed=0`、`ok` 1 行，打印 `STEP4_RACE_OK list=21 top_pass=21 top_fail=0 skip=0 race=0`。本块总运行时间远低于 170s 预算。

```bash
# plan490: precommit-migrate-race
set -eu
WORK="$(mktemp -d /private/tmp/fb-490-precommit-migrate-race.XXXXXX)"
FOREBRAIN_HOME="$WORK/home"
GOTMPDIR="$WORK/gotmp"
TMPDIR="$GOTMPDIR"
mkdir -p "$FOREBRAIN_HOME" "$GOTMPDIR"
PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
CGO_ENABLED=1
GOPROXY=off
export PKG_CONFIG_PATH CGO_ENABLED GOPROXY FOREBRAIN_HOME GOTMPDIR TMPDIR
unset FOREBRAIN_MIGRATE_REALDATA
trap 'rm -rf "$WORK"' EXIT
RE_R='^(TestRunClaudeExternalizesTheImagesItImports|TestBackfillSessionsRewritesAnAlreadyImportedRow|TestExternalizeRowImagesWritesReferenceAndPreservesOtherParts|TestExternalizeRowImagesSniffsSupportedFormatsAndExtensions|TestExternalizeRowImagesKeepsInvalidBase64InlineWithoutCreatingDir|TestExternalizeRowImagesLeavesURLImagesUntouchedAndUncounted|TestExternalizeRowImagesIsIdempotentOnSecondCall|TestExternalizeRowImagesSanitizesTraversalIDsInsideRoot|TestExternalizeRowImagesDoesNotCreateNonexistentRoot|TestExternalizeRowImagesRejectsSymlinkEscapeOutsideRoot|TestExternalizeRowImagesKeepsInlineWhenTargetDirIsReadOnly|TestExternalizeRowImagesHandlesSameSizeDifferentBytesCollisionSafely|TestBackfillSessionsIsANoOpOnASecondRun|TestBackfillSessionsReportsNonDuplicatedImageTotals|TestBackfillSessionsLeavesOnlyUnexternalizableInlineImages|TestBackfillSessionsDryRunNeverWritesFilesOrDB|TestRunClaudeImportsEverythingAndIsIdempotent|TestRunClaudeDryRunWritesNothing|TestImportBindsConversationsToAProject|TestImportSessionReplayAndBoundary|TestImportSubagentSession)$'
LL="$WORK/list.log"
lrc=0
go test -tags fts5 ./pkg/migrate -list "$RE_R" -count=1 >"$LL" 2>&1 || lrc=$?
list_n=$(grep -cE '^Test' "$LL" || true)
[ "$lrc" = "0" ] && [ "$list_n" = "21" ] || { cat "$LL" >&2; echo "FAIL precommit race -list lrc=$lrc list_n=$list_n want 21" >&2; exit 1; }
LOG="$WORK/test.log"
rc=0
go test -tags fts5 -race ./pkg/migrate -run "$RE_R" -count=1 -v -timeout=120s >"$LOG" 2>&1 || rc=$?
top_pass=$(grep -cE '^--- PASS:' "$LOG" || true)
top_fail=$(grep -cE '^--- FAIL:' "$LOG" || true)
skip_n=$(grep -cE '^--- SKIP:' "$LOG" || true)
race_n=$(grep -c 'DATA RACE' "$LOG" || true)
bf=$(grep -c 'build failed' "$LOG" || true)
ok_n=$(grep -cE '^ok[[:space:]]' "$LOG" || true)
if [ "$rc" != "0" ] || [ "$top_pass" != "21" ] || [ "$top_fail" != "0" ] || [ "$skip_n" != "0" ] || [ "$race_n" != "0" ] || [ "$bf" != "0" ] || [ "$ok_n" != "1" ]; then
  tail -n 80 "$LOG" >&2
  echo "FAIL precommit race rc=$rc top_pass=$top_pass top_fail=$top_fail skip=$skip_n race=$race_n bf=$bf" >&2
  exit 1
fi
printf 'STEP4_RACE_OK list=%s top_pass=%s top_fail=%s skip=%s race=%s
' "$list_n" "$top_pass" "$top_fail" "$skip_n" "$race_n"
```

3. `precommit-static-arch`：静态、架构、快照 grep、越界文件与提交范围预检。块内唯一以 `BASE=2be6d7c0db1226537f21f7fd8b8f8cfd22f92536` 开头的整行（在本块中后段、不是第 3 行）——若你的 `START_BASE` 不是它，先按整行匹配把这行改成 `BASE=<你的 START_BASE>`（本块内的 `git diff`/`git status` 是**提交前工作区核对**，明确标注非 committed diff）。

期望打印 `ARCH_FULL_OK`、快照与接线 7 个 grep 全过（脚本静默断言）、`test-db.sh check` 输出尾部（含 `engine arms: 13 rows, every package with arms listed`）、`STATIC_DB_CHECK_OK` 与最后一行 `STEP4_STATIC_ARCH_OK`。

```bash
# plan490: precommit-static-arch
set -eu
WORK="$(mktemp -d /private/tmp/fb-490-precommit-static-arch.XXXXXX)"
FOREBRAIN_HOME="$WORK/home"
GOTMPDIR="$WORK/gotmp"
TMPDIR="$GOTMPDIR"
mkdir -p "$FOREBRAIN_HOME" "$GOTMPDIR"
PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
CGO_ENABLED=1
GOPROXY=off
export PKG_CONFIG_PATH CGO_ENABLED GOPROXY FOREBRAIN_HOME GOTMPDIR TMPDIR
unset FOREBRAIN_MIGRATE_REALDATA
trap 'rm -rf "$WORK"' EXIT
BASE=2be6d7c0db1226537f21f7fd8b8f8cfd22f92536
case "$BASE" in *[!0123456789abcdef]* | "") echo "FAIL BASE hex" >&2; exit 1 ;; esac
test "${BASE}" != "" && test "${#BASE}" = "40"
want_status=$(printf '%s\n' \
    ' M pkg/architecture/testdata/sqlite_sql_snapshot.json' \
    '?? pkg/migrate/images.go' \
    '?? pkg/migrate/images_test.go' \
    ' M pkg/migrate/plan.go' \
    ' M pkg/migrate/sessions.go' | LC_ALL=C sort)
got_status=$(git status --porcelain | LC_ALL=C sort)
[ "$got_status" = "$want_status" ] || { printf 'FAIL unexpected git status:\n%s\n' "$got_status" >&2; exit 1; }
# Pre-commit worktree zero-diff checks (not committed scope).
git diff --quiet "$BASE" -- plans pkg/run pkg/architecture/testdata/graph.json
test -z "$(git status --porcelain -- plans pkg/run pkg/architecture/testdata/graph.json)"
go vet -tags fts5 ./pkg/migrate >"$WORK/vet.log" 2>&1 || { cat "$WORK/vet.log" >&2; echo "FAIL vet" >&2; exit 1; }
[ -z "$(gofmt -l pkg/migrate/images.go pkg/migrate/images_test.go pkg/migrate/sessions.go pkg/migrate/plan.go)" ] || { echo "FAIL gofmt" >&2; exit 1; }
ALOG="$WORK/arch.log"
rc=0
go test -tags fts5 ./pkg/architecture -count=1 -timeout=120s >"$ALOG" 2>&1 || rc=$?
aok=$(grep -cE '^ok[[:space:]]' "$ALOG" || true)
afail=$(grep -cE '^--- FAIL:' "$ALOG" || true)
if [ "$rc" != "0" ] || [ "$aok" != "1" ] || [ "$afail" != "0" ]; then
  tail -n 80 "$ALOG" >&2
  echo "FAIL arch full rc=$rc" >&2
  exit 1
fi
echo "ARCH_FULL_OK"
dc_rc=0
bash scripts/test-db.sh check >"$WORK/dbcheck.log" 2>&1 || dc_rc=$?
tail -n 5 "$WORK/dbcheck.log"
if [ "$dc_rc" -ne 0 ] || ! grep -q 'engine arms:' "$WORK/dbcheck.log"; then
  echo "FAIL test-db.sh check rc=$dc_rc" >&2
  exit 1
fi
echo "STATIC_DB_CHECK_OK"
g1=$(grep -c 'FROM fb_messages m JOIN fb_sessions s' pkg/architecture/testdata/sqlite_sql_snapshot.json || true)
[ "$g1" = "1" ] || { echo "FAIL grep 'FROM fb_messages m JOIN fb_sessions s' in pkg/architecture/testdata/sqlite_sql_snapshot.json: got $g1 want 1" >&2; exit 1; }
g2=$(grep -c 'migrated images: externalized' pkg/migrate/plan.go || true)
[ "$g2" = "1" ] || { echo "FAIL grep 'migrated images: externalized' in pkg/migrate/plan.go: got $g2 want 1" >&2; exit 1; }
g3=$(grep -c 'externalizeSessionImages(' pkg/migrate/sessions.go || true)
[ "$g3" = "2" ] || { echo "FAIL grep 'externalizeSessionImages(' in pkg/migrate/sessions.go: got $g3 want 2" >&2; exit 1; }
g4=$(grep -c '^func backfillInlineImages(' pkg/migrate/images.go || true)
[ "$g4" = "1" ] || { echo "FAIL grep '^func backfillInlineImages(' in pkg/migrate/images.go: got $g4 want 1" >&2; exit 1; }
g5=$(grep -c 'ImagesWritten' pkg/migrate/sessions.go || true)
[ "$g5" = "3" ] || { echo "FAIL grep 'ImagesWritten' in pkg/migrate/sessions.go: got $g5 want 3" >&2; exit 1; }
g6=$(grep -c 'ImagesKept' pkg/migrate/sessions.go || true)
[ "$g6" = "3" ] || { echo "FAIL grep 'ImagesKept' in pkg/migrate/sessions.go: got $g6 want 3" >&2; exit 1; }
g7=$(grep -c 'MkdirAll' pkg/migrate/images.go || true)
[ "$g7" = "1" ] || { echo "FAIL grep 'MkdirAll' in pkg/migrate/images.go: got $g7 want 1" >&2; exit 1; }
echo "STEP4_STATIC_ARCH_OK"
```

### Step 5: 单笔提交（代码 + 测试 + 官方再生快照同一笔）

Step 4 三块全部通过后立刻执行下面 `commit-one` 块。块内唯一 `BASE=` 整行（第 3 行）有字面量 `BASE=2be6d7c0db1226537f21f7fd8b8f8cfd22f92536`：若你的 `START_BASE` 不同，先替换成 `BASE=<START_BASE>` 再运行。

块内自检包括：应用 `BASE` 后提交前尚无新提交（`rev-list --count "$BASE..HEAD"` == 0）、当前脏/未跟踪文件精确等于 5 个 Scope 文件、提交标题/ footer 过 `scripts/check-commit-message.sh`、显式 `git add` 精确 5 个路径后 `git diff --cached --name-only` 排序与期望 5 行 `diff` 为空、`git commit -s -F "$msg"`（不用 `--no-verify`）、提交后再查 `check-commit-message.sh`、`Signed-off-by` 计数 1、`Executed-by:` 计数 1、`kmodel` 计数 0、`git rev-list --count "$BASE..HEAD"` == 1、`git status --porcelain` 完全为空。

期望退出码 0，stdout 最后出现 `COMMIT_OK`（git 自身的 `[detached HEAD <sha>] ...` 输出在它前面几行属正常）。然后继续执行下方 Done criteria。

```bash
# plan490: commit-one
set -eu
BASE=2be6d7c0db1226537f21f7fd8b8f8cfd22f92536
case "$BASE" in *[!0123456789abcdef]* | "") echo "FAIL BASE hex" >&2; exit 1 ;; esac
test "${#BASE}" = "40"
test "$(git rev-list --count "$BASE..HEAD")" = "0" || { echo "FAIL pre-existing commits after BASE before commit-one" >&2; exit 1; }
WORK="$(mktemp -d /private/tmp/fb-490-commit-work.XXXXXX)"
msg=$(mktemp /private/tmp/fb-490-msg.XXXXXX)
trap 'rm -rf "$WORK"; rm -f "$msg"' EXIT
want_status=$(printf '%s\n' \
    ' M pkg/architecture/testdata/sqlite_sql_snapshot.json' \
    '?? pkg/migrate/images.go' \
    '?? pkg/migrate/images_test.go' \
    ' M pkg/migrate/plan.go' \
    ' M pkg/migrate/sessions.go' | LC_ALL=C sort)
got_status=$(git status --porcelain | LC_ALL=C sort)
[ "$got_status" = "$want_status" ] || { printf 'FAIL unexpected git status:\n%s\n' "$got_status" >&2; exit 1; }
cat > "$msg" <<'EOF'
fix(migrate): store imported inline images as file_reference attachments

Why:
Migrated sessions persisted inline base64 images in fb_messages.parts, duplicating bytes and giving replay and history image gates two shapes to read.

What:
Externalize top-level inline base64 images to project attachment files before session import transactions, run a CAS backfill over migrated rows after RunSource imports, and report non-duplicated externalized and kept-inline totals. URL parts, unexternalizable base64 blocks, and native sessions stay untouched.

Verification:
- go test -tags fts5 ./pkg/migrate -count=1 (ok)
- go test -tags fts5 -race ./pkg/migrate (focused 21 image/backfill/session-import tests, ok, 0 DATA RACE)
- go test -tags fts5 ./pkg/architecture -count=1 (ok, snapshot regenerated 306 to 308 by scripts/sqlite-sql-snapshot)
- go vet -tags fts5 ./pkg/migrate and gofmt clean on the 4 Go scope files
- bash scripts/test-db.sh check (static dialect arms ok)
- snapshot generator two-temp cmp and committed snapshot cmp reproducible
- Live DB legs result recorded in execution report (OK or NOT RUN (environment))

Executed-by: qoqo/Kimi-K3.2-Flash@max
EOF
bash scripts/check-commit-message.sh "$msg"
git add pkg/architecture/testdata/sqlite_sql_snapshot.json pkg/migrate/images.go pkg/migrate/images_test.go pkg/migrate/plan.go pkg/migrate/sessions.go
git diff --cached --name-only > "$WORK/staged.unsorted"
LC_ALL=C sort "$WORK/staged.unsorted" > "$WORK/staged.txt"
cat > "$WORK/want.txt" <<'EOF'
pkg/architecture/testdata/sqlite_sql_snapshot.json
pkg/migrate/images.go
pkg/migrate/images_test.go
pkg/migrate/plan.go
pkg/migrate/sessions.go
EOF
diff -u "$WORK/want.txt" "$WORK/staged.txt"
git commit -s -F "$msg"
git log -1 --format=%B > "$WORK/committed.txt"
bash scripts/check-commit-message.sh "$WORK/committed.txt"
so=$(grep -c '^Signed-off-by: wubin1989 <328454505@qq.com>$' "$WORK/committed.txt" || true)
eb=$(grep -c '^Executed-by: ' "$WORK/committed.txt" || true)
km=$(grep -c 'kmodel' "$WORK/committed.txt" || true)
[ "$so" = "1" ] && [ "$eb" = "1" ] && [ "$km" = "0" ] || { echo "FAIL trailer counts so=$so eb=$eb km=$km" >&2; exit 1; }
test "$(git rev-list --count "$BASE..HEAD")" = "1"
test -z "$(git status --porcelain)"
echo "COMMIT_OK"
```

## Done criteria

全部 Done 块都在 **Step 5 提交之后**、工作区干净状态下逐块串行运行。每个块都不依赖其它块留下的临时文件或环境变量（临时目录全在 `/private/tmp` 由各自 trap 清理）。全部满足才算完成：

- [ ] `done-gates-migrate` 退出码 0：全量 `./pkg/migrate` 非 race `ok`（`DONE_MIGRATE_FULL_OK`）、16 个新测试 `-list` 16 且 `top_pass=16`（`DONE_NEW16_OK top_pass=16`）、`go vet` 退出 0、4 个 `.go` 文件 `gofmt -l` 为空、7 个精确 grep 计数全过，最后打印 `DONE_GATES_MIGRATE_OK`。
- [ ] `done-gates-race` 退出码 0：聚焦 21 个图片/回填/会话导入测试（显式 21 个名字正则，块内 `-list` 断言恰 21）的 `-race -v` 单块运行，`top_pass=21`、`top_fail=0`、`skip=0`、`DATA RACE` 0、`build failed` 0、`ok` 1 行、工作树前后均干净，最后打印 `DONE_GATES_RACE_OK list=21 top_pass=21`。
- [ ] `done-gates-arch-snapshot` 退出码 0：全量 `./pkg/architecture` `ok`（`DONE_ARCH_FULL_OK`）；官方生成器连跑两次到两个临时文件 `cmp` 相等、再与仓库内 committed `pkg/architecture/testdata/sqlite_sql_snapshot.json` `cmp` 逐字节相等且长度==308（打印 `SNAPSHOT_REPRODUCIBLE_OK`）；`bash scripts/test-db.sh check` 静态检查退出 0 并打印其输出尾部与 `STATIC_DB_CHECK_OK`；最后打印 `DONE_GATES_ARCH_OK`。
- [ ] `done-live-db` 退出码 0（机器可判 token 规则如下）：
  - 块内**不调用任何 `docker` 命令**，只用 Python `socket.create_connection(("127.0.0.1", port), timeout=1.5)` 分别探测 MySQL `13306` 与 PostgreSQL `15432`。
  - 每个引擎独立判定，只会出现两种合法状态 token：
    - `OK`：端口可达，且直接 URL 跑 `FOREBRAIN_TEST_DATABASE_URL='<test-db.sh:28-29 的 URL>' go test -tags fts5 ./pkg/migrate -run <覆盖全部16个新测试的正则> -count=1 -v -timeout=90s` 实测 `rc=0`、`^ok` 1 行、`--- PASS:`（顶格顶层）恰 16、`--- SKIP:` == 0、`--- FAIL:` == 0、`build failed` == 0 → 打印 `MYSQL_LIVE_OK ...` + `LIVE_DB_MYSQL=OK`（PG 对应 `PG_LIVE_OK ...` + `LIVE_DB_PG=OK`）。
    - `NOT_RUN`：**且仅当**该端口不可达（TCP connect 失败）→ 不运行该引擎的 `go test`，打印 `MYSQL_LIVE_NOT_RUN (environment): <错误>` + `LIVE_DB_MYSQL=NOT_RUN`（PG 对应 `PG_LIVE_NOT_RUN (environment):` + `LIVE_DB_PG=NOT_RUN`）。
  - 最后一行汇总 `LIVE_DB_SUMMARY mysql=<mysql_state> pg=<pg_state>`，其中 `<mysql_state>` 与 `<pg_state>` 各为 `OK` 或 `NOT_RUN`（两者独立，例如一可达一不可达时是 `mysql=OK pg=NOT_RUN`）。合法通过完成的全部情形只有这 4 种汇总：`LIVE_DB_SUMMARY mysql=OK pg=OK`、`LIVE_DB_SUMMARY mysql=OK pg=NOT_RUN`、`LIVE_DB_SUMMARY mysql=NOT_RUN pg=OK`、`LIVE_DB_SUMMARY mysql=NOT_RUN pg=NOT_RUN`。块退出码为 0 当且仅当没有任何引擎落在 `FAIL`（即每个引擎都真是 `OK` 或 `NOT_RUN`）且块结束时 `git status --porcelain` 为空；`=OK` 行只在真实 16 测试全过的分支打印，任何失败分支绝不打印 `=OK`。
  - 汇报要求：在你的最终执行报告里原样粘贴 `LIVE_DB_MYSQL=...`、`LIVE_DB_PG=...` 与 `LIVE_DB_SUMMARY ...` 行以及（若 `NOT_RUN`）对应的 `(environment):` 原因行。`NOT_RUN` 是环境不可达事实，**不是代码门禁失败、不触发 STOP**；提交说明里的 Verification 行写的就是 `Live DB legs result recorded in execution report (OK or NOT RUN (environment))`，因此提交说明与真实结果一致、不会虚报。禁止为了跑出 `OK` 去启动 Docker、拉镜像或改网络配置。
- [ ] `done-scope` 退出码 0 并打印 `SCOPE_AND_COMMITS_OK commits=1`：块内唯一 `BASE=` 整行（块内第 3 行）为字面量 `2be6d7c0db1226537f21f7fd8b8f8cfd22f92536`（若你的 `START_BASE` 不同，先把该行替换为 `BASE=<START_BASE>`——它同时仍是 `2be6d7c0...` 的合法 40 位小写 hex 后代基线且 `2be6d7c0...` 仍须为 `HEAD` 祖先；校验 `BASE` 严格 40 位小写 hex、`git merge-base --is-ancestor "$BASE" HEAD` 与 `2be6d7c0...` 祖先检查、`git rev-list --count "$BASE..HEAD"` == 1、`git diff --name-only "$BASE" HEAD` 经 `LC_ALL=C sort` 后 `diff` 精确等于 5 个排序 Scope 文件、`plans`/`pkg/run`/`graph.json` 相对 `BASE` 到 `HEAD` 零 diff、工作区与 index（含 untracked）`git status --porcelain` 完全为空、对范围内每个提交跑 `check-commit-message.sh` 且 `Signed-off-by`/`Executed-by`/`kmodel` 计数为 1/1/0）。

```bash
# plan490: done-gates-migrate
set -eu
WORK="$(mktemp -d /private/tmp/fb-490-done-gates-migrate.XXXXXX)"
FOREBRAIN_HOME="$WORK/home"
GOTMPDIR="$WORK/gotmp"
TMPDIR="$GOTMPDIR"
mkdir -p "$FOREBRAIN_HOME" "$GOTMPDIR"
PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
CGO_ENABLED=1
GOPROXY=off
export PKG_CONFIG_PATH CGO_ENABLED GOPROXY FOREBRAIN_HOME GOTMPDIR TMPDIR
unset FOREBRAIN_MIGRATE_REALDATA
trap 'rm -rf "$WORK"' EXIT
test -z "$(git status --porcelain)"
LOG="$WORK/full.log"
rc=0
go test -tags fts5 ./pkg/migrate -count=1 -timeout=150s >"$LOG" 2>&1 || rc=$?
ok_n=$(grep -cE '^ok[[:space:]]' "$LOG" || true)
fail_n=$(grep -cE '^--- FAIL:' "$LOG" || true)
bf=$(grep -c 'build failed' "$LOG" || true)
if [ "$rc" != "0" ] || [ "$ok_n" != "1" ] || [ "$fail_n" != "0" ] || [ "$bf" != "0" ]; then
  tail -n 80 "$LOG" >&2
  echo "FAIL done full migrate rc=$rc" >&2
  exit 1
fi
echo "DONE_MIGRATE_FULL_OK"

RE_NEW='^Test(BackfillSessions|ExternalizeRowImages|RunClaudeExternalizesTheImagesItImports)'
LL="$WORK/newlist.log"
go test -tags fts5 ./pkg/migrate -list "$RE_NEW" -count=1 >"$LL" 2>&1
list_n=$(grep -cE '^Test' "$LL" || true)
NLOG="$WORK/new.log"
nrc=0
go test -tags fts5 ./pkg/migrate -run "$RE_NEW" -count=1 -v -timeout=120s >"$NLOG" 2>&1 || nrc=$?
npass=$(grep -cE '^--- PASS:' "$NLOG" || true)
nfail=$(grep -cE '^--- FAIL:' "$NLOG" || true)
if [ "$nrc" != "0" ] || [ "$list_n" != "16" ] || [ "$npass" != "16" ] || [ "$nfail" != "0" ]; then
  tail -n 80 "$NLOG" >&2
  echo "FAIL done new16 list=$list_n pass=$npass fail=$nfail" >&2
  exit 1
fi
echo "DONE_NEW16_OK top_pass=16"

go vet -tags fts5 ./pkg/migrate >"$WORK/vet.log" 2>&1 || { cat "$WORK/vet.log" >&2; exit 1; }
[ -z "$(gofmt -l pkg/migrate/images.go pkg/migrate/images_test.go pkg/migrate/sessions.go pkg/migrate/plan.go)" ] || { echo "FAIL done gofmt" >&2; exit 1; }
g1=$(grep -c 'FROM fb_messages m JOIN fb_sessions s' pkg/architecture/testdata/sqlite_sql_snapshot.json || true)
[ "$g1" = "1" ] || { echo "FAIL grep 'FROM fb_messages m JOIN fb_sessions s' in pkg/architecture/testdata/sqlite_sql_snapshot.json: got $g1 want 1" >&2; exit 1; }
g2=$(grep -c 'migrated images: externalized' pkg/migrate/plan.go || true)
[ "$g2" = "1" ] || { echo "FAIL grep 'migrated images: externalized' in pkg/migrate/plan.go: got $g2 want 1" >&2; exit 1; }
g3=$(grep -c 'externalizeSessionImages(' pkg/migrate/sessions.go || true)
[ "$g3" = "2" ] || { echo "FAIL grep 'externalizeSessionImages(' in pkg/migrate/sessions.go: got $g3 want 2" >&2; exit 1; }
g4=$(grep -c '^func backfillInlineImages(' pkg/migrate/images.go || true)
[ "$g4" = "1" ] || { echo "FAIL grep '^func backfillInlineImages(' in pkg/migrate/images.go: got $g4 want 1" >&2; exit 1; }
g5=$(grep -c 'ImagesWritten' pkg/migrate/sessions.go || true)
[ "$g5" = "3" ] || { echo "FAIL grep 'ImagesWritten' in pkg/migrate/sessions.go: got $g5 want 3" >&2; exit 1; }
g6=$(grep -c 'ImagesKept' pkg/migrate/sessions.go || true)
[ "$g6" = "3" ] || { echo "FAIL grep 'ImagesKept' in pkg/migrate/sessions.go: got $g6 want 3" >&2; exit 1; }
g7=$(grep -c 'MkdirAll' pkg/migrate/images.go || true)
[ "$g7" = "1" ] || { echo "FAIL grep 'MkdirAll' in pkg/migrate/images.go: got $g7 want 1" >&2; exit 1; }
echo "DONE_GATES_MIGRATE_OK"
```

```bash
# plan490: done-gates-race
set -eu
WORK="$(mktemp -d /private/tmp/fb-490-done-gates-race.XXXXXX)"
FOREBRAIN_HOME="$WORK/home"
GOTMPDIR="$WORK/gotmp"
TMPDIR="$GOTMPDIR"
mkdir -p "$FOREBRAIN_HOME" "$GOTMPDIR"
PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
CGO_ENABLED=1
GOPROXY=off
export PKG_CONFIG_PATH CGO_ENABLED GOPROXY FOREBRAIN_HOME GOTMPDIR TMPDIR
unset FOREBRAIN_MIGRATE_REALDATA
trap 'rm -rf "$WORK"' EXIT
test -z "$(git status --porcelain)"
RE_R='^(TestRunClaudeExternalizesTheImagesItImports|TestBackfillSessionsRewritesAnAlreadyImportedRow|TestExternalizeRowImagesWritesReferenceAndPreservesOtherParts|TestExternalizeRowImagesSniffsSupportedFormatsAndExtensions|TestExternalizeRowImagesKeepsInvalidBase64InlineWithoutCreatingDir|TestExternalizeRowImagesLeavesURLImagesUntouchedAndUncounted|TestExternalizeRowImagesIsIdempotentOnSecondCall|TestExternalizeRowImagesSanitizesTraversalIDsInsideRoot|TestExternalizeRowImagesDoesNotCreateNonexistentRoot|TestExternalizeRowImagesRejectsSymlinkEscapeOutsideRoot|TestExternalizeRowImagesKeepsInlineWhenTargetDirIsReadOnly|TestExternalizeRowImagesHandlesSameSizeDifferentBytesCollisionSafely|TestBackfillSessionsIsANoOpOnASecondRun|TestBackfillSessionsReportsNonDuplicatedImageTotals|TestBackfillSessionsLeavesOnlyUnexternalizableInlineImages|TestBackfillSessionsDryRunNeverWritesFilesOrDB|TestRunClaudeImportsEverythingAndIsIdempotent|TestRunClaudeDryRunWritesNothing|TestImportBindsConversationsToAProject|TestImportSessionReplayAndBoundary|TestImportSubagentSession)$'
LL="$WORK/list.log"
lrc=0
go test -tags fts5 ./pkg/migrate -list "$RE_R" -count=1 >"$LL" 2>&1 || lrc=$?
list_n=$(grep -cE '^Test' "$LL" || true)
[ "$lrc" = "0" ] && [ "$list_n" = "21" ] || { cat "$LL" >&2; echo "FAIL done race -list lrc=$lrc list_n=$list_n want 21" >&2; exit 1; }
LOG="$WORK/test.log"
rc=0
go test -tags fts5 -race ./pkg/migrate -run "$RE_R" -count=1 -v -timeout=120s >"$LOG" 2>&1 || rc=$?
top_pass=$(grep -cE '^--- PASS:' "$LOG" || true)
top_fail=$(grep -cE '^--- FAIL:' "$LOG" || true)
skip_n=$(grep -cE '^--- SKIP:' "$LOG" || true)
race_n=$(grep -c 'DATA RACE' "$LOG" || true)
bf=$(grep -c 'build failed' "$LOG" || true)
ok_n=$(grep -cE '^ok[[:space:]]' "$LOG" || true)
if [ "$rc" != "0" ] || [ "$top_pass" != "21" ] || [ "$top_fail" != "0" ] || [ "$skip_n" != "0" ] || [ "$race_n" != "0" ] || [ "$bf" != "0" ] || [ "$ok_n" != "1" ]; then
  tail -n 80 "$LOG" >&2
  echo "FAIL done race rc=$rc top_pass=$top_pass top_fail=$top_fail skip=$skip_n race=$race_n" >&2
  exit 1
fi
test -z "$(git status --porcelain)"
printf 'DONE_GATES_RACE_OK list=%s top_pass=%s
' "$list_n" "$top_pass"
```

```bash
# plan490: done-gates-arch-snapshot
set -eu
WORK="$(mktemp -d /private/tmp/fb-490-done-gates-arch-snapshot.XXXXXX)"
FOREBRAIN_HOME="$WORK/home"
GOTMPDIR="$WORK/gotmp"
TMPDIR="$GOTMPDIR"
mkdir -p "$FOREBRAIN_HOME" "$GOTMPDIR"
PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
CGO_ENABLED=1
GOPROXY=off
export PKG_CONFIG_PATH CGO_ENABLED GOPROXY FOREBRAIN_HOME GOTMPDIR TMPDIR
unset FOREBRAIN_MIGRATE_REALDATA
trap 'rm -rf "$WORK"' EXIT
test -z "$(git status --porcelain)"
ALOG="$WORK/arch.log"
rc=0
go test -tags fts5 ./pkg/architecture -count=1 -timeout=120s >"$ALOG" 2>&1 || rc=$?
aok=$(grep -cE '^ok[[:space:]]' "$ALOG" || true)
afail=$(grep -cE '^--- FAIL:' "$ALOG" || true)
if [ "$rc" != "0" ] || [ "$aok" != "1" ] || [ "$afail" != "0" ]; then
  tail -n 80 "$ALOG" >&2
  echo "FAIL done arch rc=$rc" >&2
  exit 1
fi
echo "DONE_ARCH_FULL_OK"

go run -tags fts5 ./scripts/sqlite-sql-snapshot -root . -out "$WORK/direct1.json" >"$WORK/g1.log" 2>&1 || { cat "$WORK/g1.log" >&2; exit 1; }
go run -tags fts5 ./scripts/sqlite-sql-snapshot -root . -out "$WORK/direct2.json" >"$WORK/g2.log" 2>&1 || { cat "$WORK/g2.log" >&2; exit 1; }
cmp "$WORK/direct1.json" "$WORK/direct2.json"
cmp "$WORK/direct1.json" pkg/architecture/testdata/sqlite_sql_snapshot.json
python3 - <<'PY'
import json
s = json.load(open('pkg/architecture/testdata/sqlite_sql_snapshot.json'))
assert isinstance(s, list) and len(s) == 308 and all(isinstance(x, str) for x in s)
assert s == sorted(set(s))
PY
echo "SNAPSHOT_REPRODUCIBLE_OK"

dc_rc=0
bash scripts/test-db.sh check >"$WORK/dbcheck.log" 2>&1 || dc_rc=$?
tail -n 5 "$WORK/dbcheck.log"
if [ "$dc_rc" -ne 0 ] || ! grep -q 'engine arms:' "$WORK/dbcheck.log"; then
  echo "FAIL done test-db.sh check rc=$dc_rc" >&2
  exit 1
fi
echo "STATIC_DB_CHECK_OK"
test -z "$(git status --porcelain)"
echo "DONE_GATES_ARCH_OK"
```

```bash
# plan490: done-live-db
set -u
WORK="$(mktemp -d /private/tmp/fb-490-done-live-db.XXXXXX)"
FOREBRAIN_HOME="$WORK/home"
GOTMPDIR="$WORK/gotmp"
TMPDIR="$GOTMPDIR"
mkdir -p "$FOREBRAIN_HOME" "$GOTMPDIR"
PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
CGO_ENABLED=1
GOPROXY=off
export PKG_CONFIG_PATH CGO_ENABLED GOPROXY FOREBRAIN_HOME GOTMPDIR TMPDIR
unset FOREBRAIN_MIGRATE_REALDATA
trap 'rm -rf "$WORK"' EXIT

cat > "$WORK/probe.py" <<'PY'
import socket, sys
port = int(sys.argv[1])
try:
    s = socket.create_connection(("127.0.0.1", port), timeout=1.5)
    s.close()
except Exception as e:
    print("%s: %s" % (type(e).__name__, e))
    sys.exit(1)
PY

RE_LIVE='^Test(BackfillSessions|ExternalizeRowImages|RunClaudeExternalizesTheImagesItImports)'
overall=0
mysql_state="NOT_RUN"
pg_state="NOT_RUN"

mprobe=0
python3 "$WORK/probe.py" 13306 >"$WORK/mysql_probe.log" 2>&1 || mprobe=$?
if [ "$mprobe" -ne 0 ]; then
  reason=$(tail -n 1 "$WORK/mysql_probe.log")
  echo "MYSQL_LIVE_NOT_RUN (environment): $reason"
  echo "LIVE_DB_MYSQL=NOT_RUN"
else
  MLOG="$WORK/mysql_test.log"
  mrc=0
  FOREBRAIN_TEST_DATABASE_URL='mysql://root:fb@127.0.0.1:13306/fbt' go test -tags fts5 ./pkg/migrate -run "$RE_LIVE" -count=1 -v -timeout=90s >"$MLOG" 2>&1 || mrc=$?
  mpass=$(grep -cE '^--- PASS:' "$MLOG" || true)
  mfail=$(grep -cE '^--- FAIL:' "$MLOG" || true)
  mskip=$(grep -cE '^--- SKIP:' "$MLOG" || true)
  mbf=$(grep -c 'build failed' "$MLOG" || true)
  mok=$(grep -cE '^ok[[:space:]]' "$MLOG" || true)
  if [ "$mrc" -eq 0 ] && [ "$mpass" = "16" ] && [ "$mfail" = "0" ] && [ "$mskip" = "0" ] && [ "$mbf" = "0" ] && [ "$mok" = "1" ]; then
    echo "MYSQL_LIVE_OK top_pass=$mpass skip=$mskip"
    echo "LIVE_DB_MYSQL=OK"
    mysql_state="OK"
  else
    echo "MYSQL leg failed on reachable port: rc=$mrc pass=$mpass fail=$mfail skip=$mskip bf=$mbf" >&2
    tail -n 60 "$MLOG" >&2
    mysql_state="FAIL"
    overall=1
  fi
fi

pprobe=0
python3 "$WORK/probe.py" 15432 >"$WORK/pg_probe.log" 2>&1 || pprobe=$?
if [ "$pprobe" -ne 0 ]; then
  reason=$(tail -n 1 "$WORK/pg_probe.log")
  echo "PG_LIVE_NOT_RUN (environment): $reason"
  echo "LIVE_DB_PG=NOT_RUN"
else
  PLOG="$WORK/pg_test.log"
  prc=0
  FOREBRAIN_TEST_DATABASE_URL='postgres://postgres:fb@127.0.0.1:15432/postgres?sslmode=disable' go test -tags fts5 ./pkg/migrate -run "$RE_LIVE" -count=1 -v -timeout=90s >"$PLOG" 2>&1 || prc=$?
  ppass=$(grep -cE '^--- PASS:' "$PLOG" || true)
  pfail=$(grep -cE '^--- FAIL:' "$PLOG" || true)
  pskip=$(grep -cE '^--- SKIP:' "$PLOG" || true)
  pbf=$(grep -c 'build failed' "$PLOG" || true)
  pok=$(grep -cE '^ok[[:space:]]' "$PLOG" || true)
  if [ "$prc" -eq 0 ] && [ "$ppass" = "16" ] && [ "$pfail" = "0" ] && [ "$pskip" = "0" ] && [ "$pbf" = "0" ] && [ "$pok" = "1" ]; then
    echo "PG_LIVE_OK top_pass=$ppass skip=$pskip"
    echo "LIVE_DB_PG=OK"
    pg_state="OK"
  else
    echo "PG leg failed on reachable port: rc=$prc pass=$ppass fail=$pfail skip=$pskip bf=$pbf" >&2
    tail -n 60 "$PLOG" >&2
    pg_state="FAIL"
    overall=1
  fi
fi

if [ -n "$(git status --porcelain)" ]; then
  echo "LIVE DB legs left worktree dirty" >&2
  git status --porcelain >&2
  overall=1
fi
echo "LIVE_DB_SUMMARY mysql=$mysql_state pg=$pg_state"
if [ "$overall" -eq 0 ]; then
  exit 0
fi
exit 1
```

```bash
# plan490: done-scope
set -eu
BASE=2be6d7c0db1226537f21f7fd8b8f8cfd22f92536
case "$BASE" in *[!0123456789abcdef]* | "") echo "FAIL BASE not lowercase hex: $BASE" >&2; exit 1 ;; esac
test "${#BASE}" = "40" || { echo "FAIL BASE length != 40: $BASE" >&2; exit 1; }
WORK="$(mktemp -d /private/tmp/fb-490-done-scope.XXXXXX)"
trap 'rm -rf "$WORK"' EXIT
git merge-base --is-ancestor "$BASE" HEAD || { echo "FAIL BASE not ancestor of HEAD" >&2; exit 1; }
git merge-base --is-ancestor 2be6d7c0db1226537f21f7fd8b8f8cfd22f92536 HEAD || { echo "FAIL 2be6d7c0 not ancestor of HEAD" >&2; exit 1; }
commits=$(git rev-list --count "$BASE..HEAD")
test "$commits" = "1" || { echo "FAIL commits after BASE=$commits want 1" >&2; exit 1; }
test -z "$(git status --porcelain)" || { echo "FAIL worktree/index dirty:" >&2; git status --porcelain >&2; exit 1; }
git diff --name-only "$BASE" HEAD > "$WORK/got.unsorted"
LC_ALL=C sort "$WORK/got.unsorted" > "$WORK/got.txt"
cat > "$WORK/want.txt" <<'EOF'
pkg/architecture/testdata/sqlite_sql_snapshot.json
pkg/migrate/images.go
pkg/migrate/images_test.go
pkg/migrate/plan.go
pkg/migrate/sessions.go
EOF
diff -u "$WORK/want.txt" "$WORK/got.txt" || { echo "FAIL committed file set != exact 5 scope files" >&2; exit 1; }
git diff --quiet "$BASE" HEAD -- plans pkg/run pkg/architecture/testdata/graph.json || { echo "FAIL plans/pkg/run/graph.json changed vs BASE" >&2; exit 1; }
for c in $(git rev-list "$BASE..HEAD"); do
  git log -1 --format=%B "$c" > "$WORK/msg-$c.txt"
  bash scripts/check-commit-message.sh "$WORK/msg-$c.txt"
  so=$(grep -c '^Signed-off-by: wubin1989 <328454505@qq.com>$' "$WORK/msg-$c.txt" || true)
  eb=$(grep -c '^Executed-by: ' "$WORK/msg-$c.txt" || true)
  km=$(grep -c 'kmodel' "$WORK/msg-$c.txt" || true)
  [ "$so" = "1" ] && [ "$eb" = "1" ] && [ "$km" = "0" ] || { echo "FAIL commit $c trailers so=$so eb=$eb km=$km" >&2; exit 1; }
done
test -z "$(git status --porcelain)" || { echo "FAIL worktree dirty after checks" >&2; exit 1; }
printf 'SCOPE_AND_COMMITS_OK commits=%s\n' "$commits"
```

## STOP conditions

出现下列任一情况立即停止并汇报（写明触发的编号、执行的块、退出码与日志/命令输出证据），不要即兴修改断言、缩小范围或改计划文件：

1. **STOP #1（Drift 不符）**：`drift-check` 非零或未打印 `DRIFT_OK`——包括 `2be6d7c0...` 不是 `HEAD` 祖先、5 个范围文件相对 `002ae1f2` 有 diff、工作区这 5 个路径非干净、两个新文件已存在、快照不是 306 条有序唯一字符串、S1–S4 或 `RunSource` 原始 `Find` 锚点 `count != 1`。不要强行套 `Find` 或手改锚点。
2. **STOP #2（Step 0 基线不干净）**：Step 0 三块中任意一块未按精确预期全绿（`pkg/migrate` 全包非 race、`pkg/migrate` 聚焦基线 `-race` 的 `-list` 5 且 `top_pass=5/top_fail=0/skip=0/race=0`、`pkg/architecture` `ok`）。不在脏基线上开始写测试，也不修改既有代码去凑基线。
3. **STOP #3（`s1` 不是精确的 BASE 行为红）**：`s1-red-verify` 失败——`go vet`/`gofmt` 不过、`-list` 不是 2、`build failed` 非 0（出现编译失败）、出现 `panic:`、测试 `rc != 1`、`top_pass`/`top_fail` 不是 `0`/`2`、两条指定失败文本缺任意一条、或 `git status --porcelain` 不只是 `?? pkg/migrate/images_test.go`。绝不提交红状态，也不为了让 BASE 变绿而提前改生产代码。
4. **STOP #4（EDIT 锚点或 `s2`/`s3` 编译与测试验证失败）**：任何非快照 `EDIT` 的 `Find` 在应用前 `count != 1`；或 `s2-green-verify`、`s3-green-verify` 非零（含 `gofmt`、`go vet`、2/16 新测试、5 个既有测试、新测试 `-race` 失败或 `skip != 0`）。允许核对是否因自己漏应用或错序应用了某个块并在纠正文件状态后重跑同一块一次；仍失败即停止汇报。
5. **STOP #5（SQL 快照异常或需要计划外 SQL）**：`s2-snapshot-regen` 的 `Counter` 差不是恰好 `old=306 new=308 added=2 removed=0`、排序/唯一性破坏、新增 2 条不是预期的回填 SELECT 与 session `cwd` SELECT；或 Done `SNAPSHOT_REPRODUCIBLE_OK` 的 `cmp` 不等；或实现过程中你认为还需要第三条新 SQL。停下汇报实际 diff/SQL 原文，**绝不手工编辑 JSON**、绝不运行 `scripts/package-graph.sh`。
6. **STOP #6（数据安全硬规则被破坏）**：任何测试或运行观察到字节丢失/被改坏、写到 `<root>` 之外、符号链接逃逸导致根外文件被写、给不存在的项目根建了目录、`url` 图片块被改写、或 `origin='native'` 会话的行被回填改动。这是比单个测试失败更严重的正确性红线，禁止通过删断言或把测试改松来绕过。
7. **STOP #7（引用/占位形状不兼容或被迫改出范围文件）**：持久化的 `file_reference` 键与 `state.FileReferencePartJSON`（`type`/`file_id`/`label`/`mime_type`）不一致、`ParseMessageParts` 占位与重放用的 `[attachment] <label> (<mime>)` 形状不一致；或你发现必须修改 `pkg/run`、`pkg/state`、三个 parser、`scripts/test-db.sh`、`pkg/architecture` 测试代码或 `plans/` 才能让方案成立。不要改出范围文件去适配。
8. **STOP #8（live DB 端口可达但测试失败）**：`done-live-db` 中某引擎端口 TCP 探测**可达**，但 `go test` 非零、`top_pass != 16`、出现 `--- SKIP:` 或 `build failed`（块会打印 `LIVE_DB_SUMMARY` 含 `FAIL` 并以非零退出）。此时该引擎确实在线可跑而代码在服务器方言上失败——停止汇报完整失败日志。注意区分：**端口不可达导致的 `NOT_RUN` 是允许的正常退出 0 结果，绝不触发本条 STOP**；也不允许用启动 Docker/拉镜像来把 `NOT_RUN` 改成 `OK`。
9. **STOP #9（提交前门禁或提交/Scope/Done 门禁失败）**：Step 4 任一块失败（不提交）；`commit-one` 或 Done 的 `done-gates-*`、`done-scope` 非零或未打印各自要求的 marker（含提交信息不过 `check-commit-message.sh`、trailer 计数不对、提交数不是 1、`git diff --name-only "$BASE" HEAD` 不等于 5 个文件、`graph.json`/`pkg/run`/`plans` 有 diff、工作区脏）。不要 `--no-verify`，不要 amend 已有提交，不要改 `done-scope` 脚本绕过。如果 `done-scope` 失败且当前 `BASE` 替换行填错，先核对 `git rev-parse HEAD` 与你记录的 `START_BASE` 再按正确 `START_BASE` 重跑未修改的原始块（排除填错 `BASE` 后仍失败即汇报）。
10. **STOP #10（任何 Verify 连续两次失败或中途发现树被外部改动）**：同一步骤在排除自身漏改/错序并核对无并发进程改本 worktree 后，原样重跑一次仍失败；或执行期间发现 5 个 Scope 文件以外的源码文件在工作区变脏（`git status --porcelain` 出现非预期条目且非 `done-live-db` 已自证清空的临时文件——正常所有块跑完工作区都必须干净）。停下报告现场，保留现场不清理他人的改动。

## Maintenance

- **磁盘与孤儿文件代价**：每张成功外部化的迁移图片在项目目录里多一份文件（源转录里原有内容保留）。本计划**不加清理逻辑**：删除会话不会自动删 `<项目根>/.forebrain/attachments/migrated/` 下的文件；若导入外部化后 DB 事务回滚或回填 CAS 冲突未落库，磁盘上可能留下未被引用的孤儿附件文件（无害占盘，绝不丢字节）。未来若做清理，应按 `migrated/<safeSegment(targetID)>/` 目录维度结合现存 `file_id` 引用扫描另立方案，不要在本目录手工 `rm`。
- **读写锁与延迟**：外部化与回填都只在用户触发的 `RunSource` 非 DryRun 导入完成后跑一次（不在每次对话轮次或读历史的热路径上；生产 `RunSource` 调用点是 `/migrate` 真跑入口）。所有文件 I/O 与逐行 CAS UPDATE 都在 `dbx.BeginTx` 写事务之外，不会拿着 `_txlock=immediate` 全局写锁等磁盘写文件。回填用 `m.id` 主键 keyset 分页（每页 200 行），每页内存有界、按主键顺序扫描；`m.parts LIKE '%"type":"image"%'` 是预筛，精确判断在 Go 里 `encoding/json` 解析。
- **`LIKE` 预筛对紧凑 JSON 的依赖**：预筛字面量 `%"type":"image"%` 依赖 `:` 后无空格——当前所有 `parts` 写路径都经 `json.Marshal`（`state.MessagePartsJSON` / `externalizeRowImages` 的 `json.Marshal`）输出紧凑 JSON，假设成立。若将来有写路径用带空格的 JSON（如 `"type": "image"`）往 `parts` 写内联图片，预筛会漏掉存量回填（新导入的行仍在导入接线处外部化，不依赖预筛）。届时应去掉 `LIKE` 预筛改为纯 `m.id > ?` 分页并在 Go 里筛（同步官方再生快照——条数仍为 308，只是替换那一条字符串内容），不要手改 JSON。`TestBackfillSessionsLeavesOnlyUnexternalizableInlineImages` 中（新增分页边界段之前）的校验故意不带 `LIKE` 直接查全部迁移行来验证「留下的都是不可外部化块」这一不变量。
- **为什么 plan 483 的内联扫描不能删**：本计划外部化后，以下图片块仍然内联留在 `parts` 里：(a) `source.type == "url"` 的图片（没有本地字节可写，下载不在范围内）；(b) 坏 base64、非四种嗅探格式、非 `image/` `media_type`、根目录缺失/只读/符号链接逃逸等失败而保留内联的 base64 块；(c) compact 边界 part 内嵌的 `ReplacementHistory` JSON 里的图片（helper 只遍历顶层 `parts` 数组，不递归进边界 JSON——边界行若因含 `"type":"image"` 字样被预筛选中，helper 顶层解析不到可外部化块就原样不动）。`pkg/run/image_input.go` 里 plan 483 加的内联扫描正是覆盖这些残留内联块的承重防线，**本计划落地后也必须保留它**；原生会话本就不走 `RunSource` 的 `file_reference` 转换，其历史内联图片同样依赖既有读取与门禁路径。
- **跨方言维护注意**：新增 SQL 只用标准表连接、等值条件、`LIKE` 与整数比较/`LIMIT`，不依赖任何数据库专有 JSON SQL 函数；`dbx.SQL` 三臂占位符手工核对顺序（Postgres `$1/$2`），CAS 复用已有 `UpdateMessagePartsIfUnchanged`。修改 `images.go` 的 `dbx.SQL` 字符串时必须重跑官方快照生成器并跑全量 `pkg/architecture`；以后修 bug 若改了语句文本，本计划的 `s2-snapshot-regen` 基线数（306）已随 490 落地变成历史，不应再拿 490 的一次性步骤去对后续提交重跑（490 是一次性迁移收敛计划）。


## Review notes

- **Refresh cold-read round 1（2026-12-30，fresh `plan` reviewer，`high` 档）**：`REVISE`，3 条 finding（F1 MEDIUM、F2/F3 LOW）；评审时 `EXEC_DIGEST` 首尾均为 `41c4ac832b15eac539996757d12ebf1bdd7af4db4b1c10481501610b707102af`。评审在一次性 clone（内层 linked worktree，`START_BASE=72ee4016`）按 executor 路径（跳过 2 个快照 EDIT、跑官方 `s2-snapshot-regen`）完整跑通全链：Drift/Bootstrap 幂等/Step 0 三门基线、`s1` 红（`S1_RED_OK list=2 top_pass=0 top_fail=2 rc=1 bf=0 panic=0`，确认 `s1` 只用 BASE 符号 0 个新字段引用）、`s2` 绿、快照 306→308（`SNAPSHOT_REGEN_OK old=306 new=308 added=2`，两条新增 SQL 与 `dbx.SQL` `SQLite:` 臂一致）、误先应用 2 个快照 EDIT 后重跑 regen 仍恢复且纯回放与执行器路径 5 文件逐字节相等、`s3` 绿（16/5/16 `-race`）、Step 4 三门、单提交与全部 Done 门禁（`done-gates-arch-snapshot` 两次生成器输出与工作区快照 `cmp` 相等且 308 有序唯一）。验证了三处 `BASE` 替换后全过与默认 `2be6d7c0` 不替换各自 fail-closed；10 个 `done-scope` 负例（含隔离 `kmodel` 在官方脚本放行下被 `done-scope` 拦）全拒；`LIKE` 预筛紧凑 JSON 与 parser `llm.ImageBase64`→`MessagePartsJSON` 形状逐键匹配、`FileReferencePartJSON(fileID,label,mimeType)` 参数序与 `rehydrateMessageFileMedia`/`PathResolver` 对绝对 `file_id` 重放匹配；`opts.AgentID` 空/`" main "`/`"custom-tenant"` 探针确认 `NewSessionStore`/`AgentID()`/`insertSession` 同用 `strings.TrimSpace`（空值在 `insertSession` 被 DDL `TRIM(agent_id) <> ''` 干净拒绝为 `StatusFailed`，不存在静默漏回填）；`os.Root` 根外 symlink 防护（含末级 `<targetID>` 目录预植 symlink 两种模式）、`safeSegment` 非 ASCII 转 `_` 截 64 字节（5000 emoji 文件名仅 ~79B ASCII）、16 候选碰撞耗尽无 `.tmp` 残留；与计划 483 新门禁叠加后 9 个聚焦测试 + 重放/`historyRefCarriesAnImage` 一致探针通过（现存 ref → 图片 part & gate true，删文件后均 false，残留 `aGk=` 内联仍被 483 inline 扫描看到）；clean 代码 200 整页（`w=200` 且第二次 `0,0`）、205（前 200 kept + 后 5 有效 → `w=5,k=200`）、201 混合分页探针全过；`done-live-db` 关端口 `NOT_RUN`、双 dummy `FAIL`、单 dummy `mysql=FAIL pg=NOT_RUN` 与关监听后恢复 `NOT_RUN` 全符预期、无 `=OK` 假绿；聚焦 21 `-race` 替代全包 `-race` 的取舍认可为非阻断。作者计划内变异 (a)/(b)/(c) 均按声明精确变红，另实测 `LIMIT 200→3` 与 S4 `newRows→nil` 两个变异 16 个计划测试全绿（对应 F1/F2）而评审外部探针均红。真实 MySQL/PG `OK` 腿为 `NOT RUN (environment)`（13306/15432 拒连、禁用 docker），从未伪造。
- **Advisor vet & 修复（round 1 后，三条均亲核成立；两处按编译顺序约束修正评审建议稿细节）**：
  - **F1（MEDIUM，分页终止判据与 `LIMIT` 变异无测试抓）**：亲核 `LIMIT 200→3` 时 16 测试全绿而回填静默只写第 1 页。修复：`images.go` 新增 `const backfillPageSize = 200`（无标识符注释避免触发 grep 锚）并把循环末尾改为 `if len(batch) < backfillPageSize`（SQL 三臂 `LIMIT 200` 字符串字面量**保持不变**，故官方快照 306→308 字符串与生成器结果逐字节不变）；在 **`s3`** 的既有测试 `TestBackfillSessionsLeavesOnlyUnexternalizableInlineImages` 函数末尾追加自包含独立 fixture 段（**不加顶层测试函数、不加 `t.Run`**，`list=16`/`list=21`/live `16` 等计数全不变）：同一 `origin='migrated'` 会话 205 个不同 `uuid` 记录（前 200 个 `"page-kept"` + `aGk=`、后 5 个 `"page-valid"` + `aGk=`，`RunClaude` 导入时零外部化），再经 `dbx.Rebind` 的 `UPDATE ... AND parts LIKE '%page-valid%'` 把后 5 行改为有效 PNG 内联（`RowsAffected()==5`、总行数断言 `205`），断言首次 `backfillInlineImages` `w=5, k=200, err=nil`、库内剩余 `"type":"image"` 行恰 `200`、第二次 `w=0, k=200, err=nil`。
    - **对评审建议稿的两处实证修正**：①第二次回填建议值 `0,0,nil` 与实码不符——`backfillInlineImages` 对仍保留的 200 个 `aGk=` 行每次都会 `kept += k`，正确幂等值是 **`w=0, k=200, err=nil`**（advisor 亲跑确认通过）；②分页段调用的 `backfillInlineImages` 在 `s2` 才定义，故只放 `s3`（`s1` NEWFILE `images_test.go` **逐字节未变**，`s1` BASE `go vet`/`bf=0` 不受影响）。
  - **F2（LOW，`appendSessionDelta` 的 S4 外部化与 `ImagesWritten` 无测试抓）**：亲核 S4 传 `nil` 行时 `RunSource` 后置 backfill 会收拾 delta 内联行从而掩盖 S4 失效，16 测试全绿。修复：在**同一个 `s3` 宿主测试函数末尾**（F1 段之后）追加独立 `optsD` fixture 段——先 `writeClaudeSourceFixture` 纯文本首行 `RunClaude` 导入（捕获 `beforePartsD`），再向 `.jsonl`（`filepath.Glob` 定位）append 第 2 条 user JSONL（`text + pngBlock`、新 `uuid`、保留 `cwd`/`sessionId`）后再次 `RunClaude`，断言 outcome `Status == StatusUpdated`、`Messages == 1`、`ImagesWritten == 1`、DB 恰 2 行且 1 行逐字等于 `beforePartsD`、另 1 行无 `"type":"image"` 且 1 个 `file_reference` 的文件字节等于 PNG 原字节。同样只放 `s3`（`ImagesWritten` 字段在 `s2` 才加入 `SessionOutcome`，放 `s1` 会破坏 BASE 编译）。
  - **F3（LOW，`BASE=` 行号引用写错）**：三处误导行号（line 11「三个块第 3 行」、`precommit-static-arch`「块内第 3 行」（实际块内第 14 行）、`done-scope` checklist「块内第 2 行」（实际块内第 3 行））改为按「唯一以 `BASE=2be6d7c0...` 开头的 `BASE=` 整行（各块恰好 1 处，按整行内容定位，不按固定行号）」表述，`commit-one` 散文一并统一。同步 Test plan 对应行与 Maintenance 中「不带 `LIKE` 校验」位置说明（现位于新增分页段之前）。顺手把 4 处 `case` 的 `[!0-9a-f]` 改为 locale 安全 `[!0123456789abcdef]`（消除 `A`*40 落到 `git merge-base` 才拒的小瑕疵）。
- **Advisor 亲跑验证（2026-12-30，临时链接 worktree，均已删除）**：原块主链全绿——`drift-check`、`bootstrap`×2、`s1` `S1_RED_OK list=2 top_pass=0 top_fail=2 rc=1 bf=0 panic=0`、`s2` 绿、`s2-snapshot-regen` `SNAPSHOT_REGEN_OK old=306 new=308 added=2` 且**纯回放 11 块所得快照与官方生成器快照逐字节相等**（`PURE_REPLAY_SNAPSHOT_EQUAL OK`）、`s3` 四 marker 全对（`list=16`/`16 PASS`/`16 race PASS`/arch `ok`）、`precommit-migrate-race` 21/21、`precommit-static-arch`、`commit-one` 5 文件单提交、Done 三门禁（`DONE_GATES_MIGRATE_OK`、`DONE_GATES_RACE_OK list=21 top_pass=21`、`SNAPSHOT_REPRODUCIBLE_OK`/`DONE_GATES_ARCH_OK`）与 `done-scope`（`SCOPE_AND_COMMITS_OK commits=1`）全过；`done-scope` `A`*40 在 `zh_CN.UTF-8` 下 `rc=1` stderr 干净报 `FAIL BASE not lowercase hex`（非 128）。四变异实测（均 `BF=0` 并恢复）：SQL `LIMIT 200→3` → 红报 `w=0 k=3 ... want 5/200`；`const backfillPageSize = 3`（SQL 仍 `LIMIT 200`）→ `INNER_RC=0`（数学良性：`200<3` 为假继续读第 2 页与空页直到 `0<3` 退出，仍得正确 `w=5, k=200`，仅多一次空查询）；真正危险方向 `const backfillPageSize = 300` → 红报 `w=0 k=200 ... want 5/200`（第 1 页后提前退出被抓）；S4 传 `nil` → 红报 `ImagesWritten:0 ... want ... ImagesWritten=1`。机械复核：4 个 Go 文件内存回放后经 `gofmt` 标准输入比对逐字节相等，`s1` NEWFILE 未动，所有临时 worktree/scratch/脚本已清理。修订后 `EXEC_DIGEST = 383c42e1f980043534ebaadb79053c4176ada4697d3492fdfe289d603f7c338c`（追加本 `Review notes` 后复算不变）。


- **Round 1 聚焦闭环（2026-12-30，原审者 `subagent_continue`）：`APPROVE`，`F1 CLOSED`、`F2 CLOSED`、`F3 CLOSED`，无本次修订直接引入的新回归**。评审确认两处 advisor 调整均合理（(a) 第二次回填 `w=0, k=200` 因为剩余 200 个 `aGk=` 行仍匹配 `LIKE` 且各贡献 `k=1`，实跑精确通过；`const=3` 良性方向实测 16/16 PASS；(b) F1/F2 断言放 `s3` 而非 `s1` 避免 `ImagesWritten`/`backfillInlineImages` 未定义污染 `s1` BASE 编译）。逆向撤销（只撤 `images.go` 两行注释+const、`backfillPageSize` 改回 `200`、删 `s3` import `"fmt"` 行、删 `s3` unit repl 177 行纯插入段、4 处 char class 还原，不动散文）重算哈希精确等于旧 `EXEC_DIGEST = 41c4ac832b15eac539996757d12ebf1bdd7af4db4b1c10481501610b707102af`，另与从只读状态库恢复的上轮 2593 行文本逐字段比对相等——证明其余 8 个机器块（含 `s1` NEWFILE、`plan.go`、4 个 `sessions.go` EDIT、2 个快照 EDIT）逐字节未变，18 个 bash 中仅索引 0/11/12/17 各改 1 行 `case` 字符类（含 `done-live-db` 逐字未变）。首尾 `EXEC_DIGEST` 均为 `383c42e1f980043534ebaadb79053c4176ada4697d3492fdfe289d603f7c338c`。原块实测：`s1` 红 `S1_RED_OK list=2 top_pass=0 top_fail=2 rc=1 bf=0 panic=0`、官方快照 `SNAPSHOT_REGEN_OK old=306 new=308 added=2`（两条 `ADDED_SQL` 与上轮完全一致，生成器快照与全 11 块纯回放快照 49491 字节逐字节相等）、`s3` 四 marker（`list=16`/16 PASS/16 `-race` PASS/arch `ok`）、`precommit-migrate-race` 21 PASS、`precommit-static-arch`（7 grep 与 `test-db.sh check` 全过）、`commit-one` 单提交、`done-gates-*` 三门与 `done-scope`（`SCOPE_AND_COMMITS_OK commits=1`）全过；执行器路径与全 11 块纯回放目录 5 个目标文件最终逐字节相等。`done-scope` 39 hex、`z`*40、`A`*40（`zh_CN.UTF-8` 与 `en_US.UTF-8`）负例全部 `rc=1` 无 OK marker，`A`*40 首关 stderr 精确 `FAIL BASE not lowercase hex: AAA...`。在完整 16 新测试集合上复跑变异：`LIMIT 200→3`（`top_fail=1, BF=0`，精确报 `page-boundary backfill w=0 k=3 ... want 5/200/nil`）、`const backfillPageSize = 300`（`top_fail=1, BF=0`，报 `w=0 k=200 ... want 5/200/nil`）、S4 `newRows→nil`（`top_fail=1, BF=0`，在 delta 段 `images_test.go:946` 报 `ImagesWritten:0` 而非前面初始导入段）三个均被行为测试直接抓红；恢复后 `done-scope` 复跑绿。未重跑项如实记录：Step 0 基线与 `s2-green-verify`（门禁已被后续块覆盖）、`done-live-db`（与上轮逐字节相同，上轮已实测 closed/dummy 三态，真 MySQL/PG `OK` 腿仍 `NOT RUN (environment)`）。所有临时 clone/内层 worktree/脚本已清理，端口 13306/15432 仍拒连，主仓未动。

**Cold-read convergence 汇总**：独立完整冷读 1 轮（round 1 `REVISE`，F1 MEDIUM、F2/F3 LOW）→ advisor vet 并就地最小修复 → 原审者聚焦闭环 1 次 `APPROVE`（闭环不计新完整轮）。最终结论：**APPROVE（可执行）**，验证时 `EXEC_DIGEST = 383c42e1f980043534ebaadb79053c4176ada4697d3492fdfe289d603f7c338c`。
## Implementation Status

- **Verdict**: **APPROVE（已合并 `dev`，未 push）**。独立冷读 1 个完整轮（round 1 `REVISE`：F1 MEDIUM 分页终止判据 `len(batch)<backfillPageSize` 与 `LIMIT` 变异无测试抓、F2 LOW `appendSessionDelta` S4 外部化与 `ImagesWritten` 无测试抓、F3 LOW 三处 `BASE=` 行号引用错误及顺手 4 处 locale 安全 hex 字符类）→ advisor vet 就地最小修复（`const backfillPageSize = 200` + 循环终止常量比较、S4 205 行跨页 fixture 与 `w=0,k=200` 幂等二次回填断言、S4 `ImagesWritten==1` 增量 fixture 断言放 `s3` 保持 `s1` 与 `list=16`/`list=21` 不变、按 `BASE=` 整行定位替换、`[!0123456789abcdef]`）→ 原审者聚焦闭环 `APPROVE`（F1–F3 全 CLOSED，逆向撤销哈希精确还原旧 `41c4ac83…`，无新增直接回归）。批准执行时 `EXEC_DIGEST = 383c42e1f980043534ebaadb79053c4176ada4697d3492fdfe289d603f7c338c`（首尾一致）。源码执行 **0 修订轮、0 次脚本重跑**（首轮 9 个文件工具机器块 + 官方快照生成器 + 全部门禁一次通过，advisor 复核 `APPROVE` 后 `--ff-only` 合入）。
- **Worktree / branch**: `.worktrees/exec-490-images` / `exec-490-images`（复核完成后已 `git worktree remove --force` / `git branch -d` / `git worktree prune` 删除；`git worktree list` 只剩主检出；未 push）。**执行插曲**：首位 `kmodel@high` 执行器把 18 个 bash 脚本全文打印进上下文后，`req_bytes=217909` 对 `api.qoder.sh` 持续收到 **HTTP 405**（退避重试 5 分钟以上无进展，worktree 仍在 BASE 零代码改动），advisor 关闭该子代理、清理其空 worktree/分支后，改为 **advisor 预提取并 sha256 校验脚本 + `zhipuai/glm-5.3-flash@high` 执行器只跑脚本与按精确区间读取机器块**重派，一次通过。
- **BASE / commit**: `START_BASE = c33d212c4fc185b1eb933e3bca74db9e7fc3e4db`（含 567/568/570/573/476/478/479/480/481/482/483），唯一一笔提交 **`1b9c9d9972ab5ee0a1ed0e4295c2b252060e2db8`**（`fix(migrate): store imported inline images as file_reference attachments`），精确 5 文件 `numstat`：`2 0 pkg/architecture/testdata/sqlite_sql_snapshot.json`、`251 0 pkg/migrate/images.go`、`1042 0 pkg/migrate/images_test.go`、`26 5 pkg/migrate/plan.go`、`22 9 pkg/migrate/sessions.go`（+1343/−14）。提交后 `git status --porcelain` 完全为空；`graph.json`、`pkg/run`、`plans/` 相对 `START_BASE` 提交 diff 均 0 字节。trailer：`Signed-off-by` 精确 1/总 1（`wubin1989 <328454505@qq.com>`）、`Executed-by: zhipuai/glm-5.3-flash@high` 1、`kmodel` 0；`scripts/check-commit-message.sh` 在 `commit-one` 内提交前后各跑一次均通过。
- **执行与脚本/快照边界**：`EXEC_DIGEST` 首尾均 `383c42e1…`。`pkg/migrate/images_test.go`（Step 1）与 `pkg/migrate/images.go`（Step 2）由 `write_file` 创建（创建前 `test ! -e`），7 个非快照 `EDIT`（`s2` 5 个在 `sessions.go` 4 + `plan.go` 1、`s3` 2 个在 `images_test.go`）全部用 `edit_file` 按文档顺序应用且每次 `Find` `count==1`；**2 个快照 `EDIT`（`s2-snapshot-sql-1`/`s2-snapshot-sql-2`）按计划跳过**，`sqlite_sql_snapshot.json` **只由官方生成器块 `s2-snapshot-regen` 写入**（306→308，`SNAPSHOT_REGEN_OK old=306 new=308 added=2`；两条 `ADDED_SQL` 分别为 `SELECT cwd FROM fb_sessions WHERE id=? AND agent_id=?` 与 `SELECT m.id, m.session_id, m.message_id, m.parts, s.cwd FROM fb_messages m JOIN fb_sessions s ON s.id = m.session_id WHERE s.agent_id=? AND s.origin='migrated' AND m.parts LIKE '%"type":"image"%' AND m.id>? ORDER BY m.id LIMIT 200`）。18 个 `# plan490:` bash 中 15 个逐字等于计划块、3 个脚本仅含许可字面替换（`precommit-static-arch`、`commit-one`、`done-scope` 各 1 处 `BASE=` 整行换为字面 `START_BASE`；`commit-one` heredoc `Executed-by:` 换为实际执行器 footer `zhipuai/glm-5.3-flash@high`）；advisor 生成时与事后均核对脚本 sha256 未被执行器改动。
- **执行器全链实测 marker（advisor 已逐份核对磁盘 `.out`/`.rc` 18/18 在盘且 `.rc` 全 `0`）**：`bootstrap` `BOOTSTRAP_OK` → `drift-check` `ANCHORS_OK snapshot=306 find_anchors=5` / `START_BASE=c33d212c…` / `DRIFT_OK` → Step 0 三门 `STEP0_MIGRATE_BASELINE_OK`、`STEP0_RACE_BASELINE_OK list=5 top_pass=5 top_fail=0 skip=0 race=0`、`STEP0_ARCH_BASELINE_OK` → `s1` 红 `S1_RED_OK list=2 top_pass=0 top_fail=2 rc=1 bf=0 panic=0`（未提交）→ `s2` Step 2a `S2_GREEN_OK list=2 top_pass=2 top_fail=0`（快照再生前，不跑 arch）→ Step 2b 快照再生 `306→308 added=2` → `s3` 四 marker `S3_NEW_OK list=16 top_pass=16 top_fail=0 skip=0`、`S3_EXISTING_OK list=5 top_pass=5 top_fail=0`、`S3_RACE_OK top_pass=16 race=0`、`S3_GREEN_OK arch=ok` → Step 4 `STEP4_MIGRATE_FULL_OK`、`STEP4_RACE_OK list=21 top_pass=21 top_fail=0 skip=0 race=0`、`ARCH_FULL_OK`/`STATIC_DB_CHECK_OK`/`STEP4_STATIC_ARCH_OK` → `commit-one` `COMMIT_OK` → 提交后 Done 顺序 `done-gates-migrate`（`DONE_MIGRATE_FULL_OK`、`DONE_NEW16_OK top_pass=16`、`DONE_GATES_MIGRATE_OK`）、`done-gates-race`（`DONE_GATES_RACE_OK list=21 top_pass=21`）、`done-gates-arch-snapshot`（`DONE_ARCH_FULL_OK`、`SNAPSHOT_REPRODUCIBLE_OK`、`STATIC_DB_CHECK_OK`、`DONE_GATES_ARCH_OK`）、`done-live-db`（`rc=0`）、`done-scope`（末行精确 `SCOPE_AND_COMMITS_OK commits=1`）。所有块执行后 porcelain 均保持干净。
- **advisor 独立复核（全部亲自做，非引用执行器报告）**：
  1. `EXEC_DIGEST` 独立复算匹配；worktree 分支/HEAD/`rev-list` 计数 1/精确 5 文件 scope/porcelain 空/暂存空/`check-commit-message.sh`/trailer 计数全部独立通过；保护文件 `graph.json`、`pkg/run`、`plans/` 相对 `START_BASE` 提交 diff 0 字节。
  2. **全量机器块回放**：从 `START_BASE` git blob 物化到一次性 `/private/tmp` 临时目录，用共享 `parse_plan`/`apply_blocks` 按计划文档顺序**纯回放全部 11 个机器块（含执行器跳过的 2 个快照 `EDIT`）**，所得 5 个文件与提交 `1b9c9d99` 的 5 个 git blob **逐字节相等**（证明跳过 2 个快照 `EDIT` + 官方生成器路径与纯回放完全等价，无手改快照）。
  3. 核对执行器保留的 18 个脚本 sha256 与 advisor 预提取 `manifest.json` 全等（未被改动），18 个磁盘 `.out` 全部含上述声明 marker、`.rc` 全为 `0`，`done-live-db` 零 `=OK`，`done-scope` 末行精确。
  4. **advisor 从计划重新提取 5 个 Done 原块**（不复制执行器脚本；仅 `done-scope` `BASE=` 行换字面 `START_BASE`）在提交后 worktree 串行重跑：`done-gates-migrate`、`done-gates-race`、`done-gates-arch-snapshot`、`done-live-db`、`done-scope` 全部 `rc=0`（`ADV_ALL_5_DONE_OK`），输出与执行器一致、porcelain 保持空；并通读 `images.go` 全文与 `plan.go`/`sessions.go` 完整 diff。
  5. 复核后已清理 advisor 与执行器全部 `/private/tmp/fb490-exec-*`、`fb490-scripts/`、`adv490-done/` 临时文件（预存参考文件 `fb-490-patch-notes.md`、`fb-490-images.go` 未动）。
- **Merge close-out 与合并后 smoke**：主检出 `dev` 在 `c33d212c` 确认非 `plans/` 工作区干净、暂存为空后执行 `git merge --ff-only exec-490-images` 快进到 `1b9c9d9972ab5ee0a1ed0e4295c2b252060e2db8`，同批删 worktree/分支/`git worktree prune`（`git worktree list` 仅主检出、分支不存在）。合并后主检出串行亲跑 smoke（`GOPROXY=off`、私有 `GOTMPDIR`/`FOREBRAIN_HOME` 带 trap 清理）：`go test -tags fts5 ./pkg/migrate -count=1`（`ok ... 9.175s`）与 `go test -tags fts5 ./pkg/architecture -count=1`（`ok ... 2.976s`，快照 308 与官方生成器一致）全绿（`MAIN_SMOKE_490_OK`）。`plans/` 未提交未 stage，从未 push。
- **MySQL / PostgreSQL live 腿状态（诚实披露）**：**`NOT RUN (environment)`** —— 本机 `127.0.0.1:13306`（MySQL）与 `127.0.0.1:15432`（PostgreSQL）端口均关闭（`ConnectionRefusedError: [Errno 61] Connection refused`），规则禁止启动 Docker。executor 与 advisor 两次 `done-live-db` 实测均 `rc=0` 且原样输出：
  `MYSQL_LIVE_NOT_RUN (environment): ConnectionRefusedError: [Errno 61] Connection refused`、`LIVE_DB_MYSQL=NOT_RUN`、`PG_LIVE_NOT_RUN (environment): ConnectionRefusedError: [Errno 61] Connection refused`、`LIVE_DB_PG=NOT_RUN`、`LIVE_DB_SUMMARY mysql=NOT_RUN pg=NOT_RUN`，零 `=OK` 行。手动复跑：先 `bash scripts/test-db.sh up` 起库，再直接设 `FOREBRAIN_TEST_DATABASE_URL` 为 `'mysql://root:fb@127.0.0.1:13306/fbt'` 或 `'postgres://postgres:fb@127.0.0.1:15432/postgres?sslmode=disable'` 运行 `go test -tags fts5 ./pkg/migrate -v -count=1 -run '<done-live-db 块内 16 个图片回填/外部化测试正则>'`（16 个测试名见 `s3-green-verify`/`done-live-db` 块，不要用 `test-db.sh` 的 migrate arm 代替——其 arm 正则不完整匹配全部 16 个）。
- **Maintenance 披露与边界（随代码交付）**：
  1. **事务外文件 I/O 与 CAS**：`importOneSession`（复制 `rowsCopy` 后外部化、用 `parsedToWrite` 浅拷贝写事务，不改调用方 `parsed.Rows`）与 `appendSessionDelta`（先查 `cwd` 再外部化 `newRows`）都在 `dbx.BeginTx` 写事务之前外部化；`backfillInlineImages` 用 `m.id` keyset 分页（SQL `LIMIT 200` + `backfillPageSize=200`）逐页在事务外处理并用 `store.UpdateMessagePartsIfUnchanged` 做事务外 CAS（SQL `WHERE m.id=? AND agent_id=? AND parts LIKE ...` 与 `LIMIT` 配合保证严格前进不死循环——page 满 200 且全部 kept 时 `lastID` 仍前进到页末 `r.id`），避免磁盘 I/O 持全局写锁；仅非 DryRun 的 `RunSource` 触发回填，不在热路径。
  2. **`LIKE` 紧凑 JSON 预筛依赖**：预筛 `m.parts LIKE '%"type":"image"%'` 依赖当前所有写路径的紧凑 `json.Marshal` 输出（冒号后无空格）；若未来出现带空格 JSON 写入器漏筛，应去掉 `LIKE` 预筛并重跑官方生成器（语句数保持 308），绝不手改快照。
  3. **孤儿附件与内容寻址复用**：写文件成功后若事务回滚或 CAS 冲突/失败，`<root>/.forebrain/attachments/migrated/<safeSegment(targetID)>/` 下可能留下未被任何行引用的孤儿附件文件（无数据丢失、DB 不指向它们，本计划不加清理）；同名同字节内容复用既有文件（`bytes.Equal`），异字节碰撞用 `-1..-15` 最多 16 个候选消歧、绝不覆盖，16 个全占用则该块保留内联（计 `kept`）。
  4. **路径与 symlink 安全**：所有读写经 `*os.Root`（`openat` 级逃逸拒绝，无 TOCTOU）；`safeSegment` 只保留 ASCII 字母数字与 `._-`、去掉前导点、截 64 字节、空则回退 `"msg"`，root 非绝对目录或不可打开时不建目录、保留内联；临时文件 `<name>.<pid>.tmp` 写后 `Rename`。
  5. **URL 图片与 483 内联扫描必须保留**：`source.type=="url"` 图片块无本地字节，原样保留内联且不计 `written`/`kept`；解码失败/空字节/非 `image/*` media_type/超候选的图片也保留内联。因此 **483 在 `image_input.go` 的内联 `Parts` 扫描绝不能因 490 落地而删除**——URL 内联、未外部化内联及 `ReplacementHistory` 紧凑嵌套内联图片仍靠它判定。
  6. **Notice 与计数口径**：`kept inline` 只统计最终仍内联的图片块数（CAS 冲突时把已写未生效的 `w` 也计入 `kept`，无重复计数）；仅当 `importWritten + backfillWritten > 0` 时发汇总 Notice（`migrated images: externalized %d, kept inline %d`），0 外部化不发汇总 Notice；回填出错追加 `image backfill incomplete: ...` Notice 而不吞掉已导入报告。DryRun 在 `importOneSession`/`appendSessionDelta` 内只计算不落盘（`!changed || dryRun` 不改 `PartsJSON` 不写文件）且不跑 `RunSource` 后置回填、无图片 Notice。
