# Plan 490: 迁移进来的图片不再内联进 `parts_json`——写成 `file_reference`，门禁与重放只剩一条路径

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan
> in `plans/README.md` — unless a reviewer dispatched you and told you
> maintain the index.
>
> **Drift check (run first)**: `git ls-files --error-unmatch pkg/migrate/sessions.go
> pkg/migrate/plan.go pkg/architecture/testdata/sqlite_sql_snapshot.json` 成功后，跑
> `git diff --stat 0b403f49 -- <这三个文件>` 与 `git status --porcelain -- <这三个文件>`。
> **期望：两条都无输出**（`pkg/migrate/images.go` 与 `pkg/migrate/images_test.go` 是本计划新建的，
> 不在 `ls-files` 里）。若第一条有输出，只要下面三条内容锚仍吻合就继续（行号漂移不算）：
>
> ```bash
> grep -c '^func importOneSession(' pkg/migrate/sessions.go    # 期望 1
> grep -c '^func appendSessionDelta(' pkg/migrate/sessions.go  # 期望 1
> grep -c '^func RunSource(' pkg/migrate/plan.go               # 期望 1
> ```

## Status

- **Priority**: P2（不是缺陷，是把 plan 483 留下的第二条路径收敛掉：收益是「会话里有没有图片」
  只剩一个答案来源、迁移会话的行不再带 base64）
- **Effort**: M（一个约 150 行的新文件 + 两处接线 + 一次性回填 + 八个测试）
- **Risk**: MED（会往项目目录里写文件、会重写已导入行的 `parts_json`；三条硬规则把
  「丢字节 / 越界写 / 凭空建目录」挡在门外）
- **Depends on**: 无。与 plan 483 不同文件（483 只改 `pkg/run/image_input*.go`）。
  软顺序：483 先落地时门禁靠它那段扫描兜底；**本计划落地并回填之后，那段扫描可以删**——
  那是另一个独立的小改动，不在本计划里。
- **Category**: tech-debt / migration（migrate 写入的存储形状）
- **Planned at**: commit `0b403f49`（dev），2026-12-11，源码零改动。下文行号均指该提交。

## Why this matters

`/migrate` 导入的会话里，图片是**内联**存进 `fb_messages.parts` 的：
`{"type":"image","source":{"type":"base64","media_type":…,"data":…}}`。它没有 `file_reference`，于是：

1. **门禁要多走一条路**。`sessionHistoryCarriesImage`（`pkg/run/image_input.go:208-228`）问
   「这段历史里有没有图片」，按引用回答最便宜；内联块没有引用，plan 483 只能再扫一遍重建后的
   `msg.Parts`。两条路径并存，谁漏一条就是假阴性。
2. **每行都带 base64**。状态库体积、`Report.SourceBytes` 的增长估算、每次 `ParseMessage` 的解析开销
   都按图片字节付，而同一个字节在源转录里本来就有一份。
3. **同一个事实有两种存储形状**。任何按 `entry.FileRefs` 写的判据都会漏掉内联块——
   483 的 finding 就是这么来的。

本计划在**写入前**把内联块换成 `file_reference`：字节落到
`<项目根>/.forebrain/attachments/migrated/<会话 id>/`，行里只留一条引用。写完之后
「有没有图片」只有一个答案来源，483 的扫描可以删。

## Current state（已逐行核对）

### 三个写内联块的地方（都在 `pkg/migrate`）

`pkg/migrate/parse.go:378-390`（Claude 的 `image` 块）：

```go
		case "image":
			if block.Source != nil && strings.EqualFold(block.Source.Type, "base64") {
				msg.Parts = append(msg.Parts, llm.ImageBase64(block.Source.MediaType, block.Source.Data))
			}
```

`pkg/migrate/codex_parse.go:373-397`（`input_image` → `codexImagePart`，`:425-431` 返回
`llm.ImageBase64(mediaType, data)`），以及 `:648` / `:679-693`（`replacement_history` 里的 `input_image`）。
`pkg/migrate/workbuddy_parse.go:250-274`（`image_blob_ref`：先 `os.ReadFile(block.BlobPath)`，
再 `llm.ImageBase64(mime, base64.StdEncoding.EncodeToString(body))`）。

三处的 `llm.ImageBase64` 都不带 `SourcePath`，于是 `state.MessagePartsJSON`
（`pkg/state/usage.go:178-196`）走这一支：

```go
		case llm.ContentTypeImageBase64:
			if src := strings.TrimSpace(part.SourcePath); src != "" {
				blocks = append(blocks, map[string]any{
					"type":      PartTypeFileReference,
					"file_id":   src,
					"label":     filepath.Base(src),
					"mime_type": strings.TrimSpace(part.MIMEType),
				})
				break
			}
			if strings.TrimSpace(part.ImageBase64) != "" || strings.TrimSpace(part.MIMEType) != "" {
				blocks = append(blocks, map[string]any{
					"type": "image",
					"source": map[string]any{
						"type":       "base64",
						"media_type": strings.TrimSpace(part.MIMEType),
						"data":       strings.TrimSpace(part.ImageBase64),
					},
				})
			}
```

### 引用长什么样、重放怎么认出它

- **写**：`state.FileReferencePartJSON(fileID, label, mimeType)`（`pkg/state/message_parts.go:103-125`）
  → `{"type":"file_reference","file_id":…,"label":…,"mime_type":…}`（空 `label`/`mime_type` 的键会被省掉）。
- **读**：`state.ParseMessageParts`（`:567-587`）把它变成一行文本占位 `[attachment] <label> (<mime>)`；
  `state.ExtractFileRefInfos`（`pkg/state/file_service.go:827-831` → `fileEntries`）把它变成
  `state.FileRefInfo{FileID, Label, MIMEType}`。
- **重放**：`pkg/run/transcript.go` 的 `rehydrateMessageFileMedia`（`:411-507`）在
  `parts[j].Text == fileReferencePlaceholder(ref)`（`:512-524`）时把占位换成真图片。
  **占位文本必须与 `ParseMessageParts` 拼的完全一致**，所以引用必须带 `label`（或 `file_id`），
  `mime_type` 可空（空则重放时按文件头嗅探）。
- **解析器**：`PathResolver`（`transcript.go:296-304`）把 `file_id` 当绝对路径原样返回、不查存在性；
  `ChainResolver`（`:313-325`）把终端的绝对路径与网关的 upload id 两个命名空间串起来——
  **绝对路径在两端都能解析**。

### 导入流程里能拿到什么

- `importOneSession`（`pkg/migrate/sessions.go:596-655`）：先 `root := importProjectRoot(opts, parsed.Cwd)`
  （`:577-589`），空则整段跳过；再
  `state.NewProjectStore(opts.DB, opts.AgentID).FindOrCreateByRoot(ctx, root, …)` 拿到 `project`
  （`project.Root` 是规范根、`project.ID` 是绑定）；**然后**才 `dbx.BeginTx` →
  `insertSession`（`:830-852`）→ `insertRows`（`:872-878`）→ `recordUnit` → `Commit`。
- `appendSessionDelta`（`:693-761`）：按 `message_id` 过滤出新增行 `newRows`，非 DryRun 时开事务
  `insertRowsFiltered`（`:880` 起）。它**不**算项目根——会话已经绑定，根就在 `fb_sessions.cwd`
  （`insertSession` 写进去的就是 `project.Root`）。
- 行结构 `parsedRow`（`pkg/migrate/parse.go:64-84`）：`MessageID`（源 uuid，可能为空）、`PartsJSON`、`Role`…
- `SessionOutcome`（`sessions.go:148-156`）：`SourcePath / TargetID / Title / Status / Reason / Messages / IsChild`。
- 入口：`RunSource`（`pkg/migrate/plan.go:160-172`）分派到 `RunClaude` / `RunCodex` / `RunWorkBuddy`；
  生产调用点只有 `pkg/tui/chat_slash.go:1028`（真跑）与 `:1049`（`PlanSource` 预览）。
- `Report`（`plan.go:12-45`）有 `Notices []string`——一行说明就够，不需要新结构。

### 两条既有约束

1. **SQL 快照守卫**。`pkg/architecture` 的 `TestSQLiteStatementsUnchanged`（`sqlite_sql_test.go:22-71`）
   要求 `pkg/` 下所有 SQL 字面量与 `pkg/architecture/testdata/sqlite_sql_snapshot.json` **集合相等**。
   本计划新增三条语句（回填 SELECT、回填 UPDATE、delta 路径取 `cwd` 的 SELECT），所以必须再生快照：
   `go run ./scripts/sqlite-sql-snapshot -out pkg/architecture/testdata/sqlite_sql_snapshot.json`。
2. **SQLite 写锁**。状态库 DSN 带 `_txlock=immediate`（`pkg/state/db.go:420`），任何写事务在 `BEGIN`
   那一刻就取下整库写锁。所以**文件 I/O 与回填的逐行 UPDATE 都不许放进导入事务里**。

## Approach

一个新文件 `pkg/migrate/images.go`（同包；`parse.go` 已经 import 了 `encoding/json` / `os` / `path/filepath`，
不新增包边），三件事：

1. `externalizeRowImages(root, targetID string, row *parsedRow, dryRun bool) (written, kept int)`——
   把一行 `PartsJSON` 里的内联 base64 图片块换成 `file_reference`，字节写到磁盘。
2. `externalizeSessionImages(root, targetID string, rows []parsedRow, dryRun bool) (written, kept int)`——
   逐行调上面那个；`importOneSession` 与 `appendSessionDelta` 在**开事务之前**调它。
3. `backfillInlineImages(ctx context.Context, opts *Options) (written, kept int, err error)`——
   一次性把**已经导入**的行也换掉；`RunSource` 在三个分支返回之后调它。

### 三条硬规则（都必须照做）

**1. 任何失败都保留内联块，绝不丢字节。** base64 解不开、`media_type` 不是 `image/`、目录建不出来、
写文件失败、路径越界——这五种情况都**原样保留**那一块，只把 `kept` 加一。
导入本身不许因为一张图片外部化失败而失败。

**2. 只写进「已存在、且解析后仍在其中」的项目根。** 根必须 `os.Stat` 成功且是目录
（**不许 `MkdirAll` 一个不存在的项目根**——源转录里的 `cwd` 是任意路径，凭空建目录树是在别人的
文件系统上撒野）；建好 `<root>/.forebrain/attachments/migrated/<targetID>` 之后，对根与目标目录各做一次
`filepath.EvalSymlinks`，要求
`evalDir == evalRoot || strings.HasPrefix(evalDir, evalRoot+string(filepath.Separator))`，否则整行保留内联。

**3. 从源 id 派生文件名时要消毒。** `MessageID` 来自源转录，可能是 `../../.ssh/authorized_keys`。
`safeSegment` 只保留 `[A-Za-z0-9._-]`、其余换 `_`、去掉前导点、截到 64 字符、空则退回 `msg`；
拼出路径后 `filepath.Clean`，并再过一次规则 2 的包含判定。

### 落盘形状（逐字）

- 目录：`<project.Root>/.forebrain/attachments/migrated/<safeSegment(targetID)>/`，`os.MkdirAll(dir, 0o755)`。
- 文件：`<safeSegment(messageID 或 "row<id>")>-<块序号>.<ext>`；`ext` 由 `media_type` 映射
  （`image/png`→`png`、`image/jpeg`→`jpg`、`image/gif`→`gif`、`image/webp`→`webp`，其余或为空→`img`）。
- 写：同目录 `os.WriteFile(tmp, bytes, 0o600)` 后 `os.Rename(tmp, final)`（原子替换）；
  目标已存在且 `Size()` 相同就跳过写（幂等）。`tmp` 用 `final + ".tmp"`。
- 引用：`state.FileReferencePartJSON(final, filepath.Base(final), mime)`；`mime` 为空时传空串
  （`fileEntryPartJSON` 会省掉 `mime_type` 键，重放时按文件头嗅探）。

### 重写 `parts_json`（逐字）

用 `[]json.RawMessage` 逐块处理，**其它块一个字节都不动**：

```go
	var parts []json.RawMessage
	if err := json.Unmarshal([]byte(row.PartsJSON), &parts); err != nil {
		return 0, 1 // 不是 JSON 数组：保留原样
	}
	changed := false
	for i, raw := range parts {
		var block map[string]any
		if json.Unmarshal(raw, &block) != nil {
			continue
		}
		if strings.TrimSpace(stringField(block, "type")) != "image" {
			continue
		}
		source, _ := block["source"].(map[string]any)
		if strings.TrimSpace(stringField(source, "type")) != "base64" {
			continue // url 型内联图片不在本计划范围（见 Maintenance）
		}
		// 规则 1/2/3 的判定；成功则 parts[i] = json.RawMessage(refJSON); changed = true
	}
	if !changed {
		return 0, kept
	}
	body, err := json.Marshal(parts)
	if err != nil {
		return 0, kept // 理论上不可能；保底保留原样
	}
	row.PartsJSON = string(body)
```

`stringField` 是 `pkg/state` 的私有助手（`message_parts.go`），`pkg/migrate` 看不见——
**在本文件里写一个同形的三行私有函数**（`map[string]any` → `string`，取不到就 `""`），
不要给 `pkg/state` 加导出函数。

### 回填（逐字）

```go
	migratedInlineImageRowsSelectSQL = dbx.SQL{
		SQLite: `SELECT m.id, m.session_id, m.message_id, m.parts, s.cwd
FROM fb_messages m JOIN fb_sessions s ON s.id = m.session_id
WHERE s.agent_id=? AND s.origin='migrated' AND m.parts LIKE '%"type":"image"%'`,
		MySQL: `SELECT m.id, m.session_id, m.message_id, m.parts, s.cwd
FROM fb_messages m JOIN fb_sessions s ON s.id = m.session_id
WHERE s.agent_id=? AND s.origin='migrated' AND m.parts LIKE '%"type":"image"%'`,
		Postgres: `SELECT m.id, m.session_id, m.message_id, m.parts, s.cwd
FROM fb_messages m JOIN fb_sessions s ON s.id = m.session_id
WHERE s.agent_id=$1 AND s.origin='migrated' AND m.parts LIKE '%"type":"image"%'`,
	}
	migratedMessagePartsUpdateSQL = dbx.SQL{
		SQLite:   `UPDATE fb_messages SET parts=? WHERE id=? AND parts=?`,
		MySQL:    `UPDATE fb_messages SET parts=? WHERE id=? AND parts=?`,
		Postgres: `UPDATE fb_messages SET parts=$1 WHERE id=$2 AND parts=$3`,
	}
	migratedSessionCwdSelectSQL = dbx.SQL{
		SQLite:   `SELECT cwd FROM fb_sessions WHERE id=? AND agent_id=?`,
		MySQL:    `SELECT cwd FROM fb_sessions WHERE id=? AND agent_id=?`,
		Postgres: `SELECT cwd FROM fb_sessions WHERE id=$1 AND agent_id=$2`,
	}
```

- `LIKE '%"type":"image"%'` 只是**预筛**（`json.Marshal` 的输出在 `:` 后没有空格，所以今天不会漏）；
  精确判定仍走上面的 JSON 解析。Step 5 的第三个测试会**解析全部迁移行**证明没有漏网之鱼——
  漏了就按 STOP 2 去掉 `LIKE` 改成全表扫。
- `UPDATE` 用旧 `parts` 做比较并交换（CAS）：并发写不会互相覆盖；`RowsAffected() == 0` 记为 `kept`。
- **按会话分批提交**（每个 `session_id` 一个事务），不要一个大事务扫全库。
- `opts.DryRun` 时只统计不写。
- 回填只用 `fb_sessions.cwd` 当项目根（迁移时写进去的就是 `project.Root`），同样受硬规则 2 约束。
- 回填**只**碰 `origin='migrated'` 的会话（`WHERE` 里已经限定）；原生会话的行一个字节都不动。

### 接线与汇报

- `importOneSession`：在 `FindOrCreateByRoot` 之后、`dbx.BeginTx` **之前**调
  `externalizeSessionImages(project.Root, targetID, parsed.Rows, opts.DryRun)`，
  把 `written` / `kept` 记到 `outcome` 上（成功与失败两条返回路径都写）。
- `appendSessionDelta`：过滤出 `newRows` 之后、开事务之前调同一个函数；根用
  `migratedSessionCwdSelectSQL` 取（取不到或为空 → 整批保留内联，`kept` 计入含图的那些行）。
- `SessionOutcome` 加两个字段：`ImagesWritten int` / `ImagesKept int`。
- `RunSource` 改成「跑完三个分支之一 → 回填 → 汇总」：把「各会话计数之和 + 回填计数」写成一行
  `report.Notices`（`written+kept > 0` 才加；DryRun 时写「将」字样）。
  `PlanSource`（预览）**不**跑回填，也不在预览里报这个数。

## Files to change

| 文件 | 改动 |
|---|---|
| `pkg/migrate/images.go` | 新建：`safeSegment`、私有 `stringField`、`externalizeRowImages`、`externalizeSessionImages`、`backfillInlineImages`、三条新 `dbx.SQL` |
| `pkg/migrate/images_test.go` | 新建：八个用例（见 Test plan） |
| `pkg/migrate/sessions.go` | `SessionOutcome` 加两个字段；`importOneSession` 与 `appendSessionDelta` 各加一次调用 |
| `pkg/migrate/plan.go` | `RunSource` 汇总 + 回填 + 一行 Notice |
| `pkg/architecture/testdata/sqlite_sql_snapshot.json` | 再生（新增三条语句） |

**不在范围内**（看着相关但不要动）：`pkg/run/image_input.go`（483 的扫描留着，删它是另一个小改动）、
`pkg/state/*`（不改任何存储形状、不加导出函数）、三个 parser 里的 `llm.ImageBase64` 调用
（外部化发生在解析之后，parser 一个字都不改）、`pkg/migrate/assets.go` / `ledger.go` / `toolmap.go`、
`PlanSource` 的预览数字、任何清理/删除逻辑、URL 型内联图片。

## Verification

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
gofmt -l cmd pkg third_party plugins                                   # 期望：空
CGO_ENABLED=1 go vet -tags fts5 ./...                                  # 期望：静默
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/migrate -count=1          # 期望：ok
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/state ./pkg/run -count=1   # 期望：ok
# 架构门：改动前存基线，改动后必须无输出
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 2>&1 | grep -E '^\s*--- FAIL' | sort > /tmp/arch-before.txt
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 2>&1 | grep -E '^\s*--- FAIL' | sort | diff /tmp/arch-before.txt -
# 方言门：三条新语句都带三臂，SQLite 跑不出 PostgreSQL 的编号错误
scripts/test-db.sh up && scripts/test-db.sh all                        # 本机没有 Docker 时停下报告，不要当作通过
```

## Steps

### Step 1 — `pkg/migrate/images.go`：单行外部化

写 `safeSegment`、私有 `stringField`、`externalizeRowImages` 与 `externalizeSessionImages`，
按「落盘形状」「重写 parts_json」两节逐字实现，三条硬规则各配一个早返回（都走「保留内联 + `kept++`」）。

**Verify**：

```bash
gofmt -l pkg/migrate                              # 空
CGO_ENABLED=1 go vet -tags fts5 ./pkg/migrate     # 静默（此时还没有调用方，未使用的函数不报错）
```

### Step 2 — 单行外部化的四个用例

在 `pkg/migrate/images_test.go` 写：

1. `TestExternalizeRowImagesWritesAReferenceAndKeepsEveryOtherPart`：一行 = 一个 text 块 + 一个内联 base64 PNG →
   文件存在且字节等于解码结果；`parts_json` 里没有 `"type":"image"`；text 块**逐字节**不变
   （用 `[]json.RawMessage` 逐块比较）；`state.ExtractFileRefInfos` 给出 `FileID == <绝对路径>`、
   `MIMEType == "image/png"`；`state.ParseMessageParts` 解析出的占位文本等于
   `"[attachment] " + filepath.Base(final) + " (image/png)"`。
2. `TestExternalizeRowImagesIsIdempotent`：同一行跑两次，第二次 `written == 0 && kept == 0`，
   `parts_json` 不变，文件 mtime 不变。
3. `TestExternalizeRowImagesKeepsTheRowWhenItCannotWrite`：四种失败各一次（base64 非法 /
   `media_type` 为 `application/pdf` / 根不存在 / 目标目录只读）→ `parts_json` 原样、`kept == 1`、`written == 0`。
4. `TestExternalizeRowImagesRefusesAPathThatLeavesTheProjectRoot`：`MessageID = "../../evil"` 的行落在根内
   （消毒生效）；把 `<root>/.forebrain/attachments/migrated` 预先做成指向根外的符号链接 → 整行保留内联。

**Verify**：`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/migrate -run 'TestExternalizeRowImages' -count=1 -v` → 四个 PASS。

### Step 3 — 接进 `importOneSession` 与 `appendSessionDelta`

- `SessionOutcome` 加 `ImagesWritten` / `ImagesKept`。
- `importOneSession`：`FindOrCreateByRoot` 之后、`dbx.BeginTx` 之前调
  `externalizeSessionImages(project.Root, targetID, parsed.Rows, opts.DryRun)`，把计数写进 `outcome`
  （成功与失败两条返回路径都写）。
- `appendSessionDelta`：过滤出 `newRows` 之后、开事务之前调同一个函数；根用
  `migratedSessionCwdSelectSQL` 取。

**Verify**：

```bash
gofmt -l pkg/migrate && CGO_ENABLED=1 go vet -tags fts5 ./pkg/migrate
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/migrate -count=1    # 全绿
grep -c 'externalizeSessionImages(' pkg/migrate/sessions.go                              # 期望 2
```

### Step 4 — 端到端：一个带图片的转录

**不新建 testdata 文件**：转录里的 `cwd` 必须是测试自己建的真实目录（硬规则 2 要求根存在），
所以这一行由用例现场写——照 `parse_test.go:374-380` 的写法（`os.WriteFile(path, []byte(body), 0o644)`），
`body` 里带一个 Claude `image` 块（1x1 PNG 的 base64）与 `"cwd":"<t.TempDir()>"`。
写 `TestRunClaudeExternalizesTheImagesItImports`：照 `parse_test.go:404-410` 的既有夹具
（`buildFixtureHome(t)` + `stubClaudeRoot(t, fixture)` + `fixture.options(t, false)`）跑 `RunClaude`，
断言：报告里有一条 `migrated`；该会话的行里没有内联块；`<项目根>/.forebrain/attachments/migrated/<targetID>/`
下有一个文件；`report.Notices` 里有一行提到图片。同一个用例再跑一遍 `DryRun=true` 的变体，
断言**没有**文件被写、`parts_json` 也没被改（DryRun 不写盘）。
（既有的 `pkg/migrate/testdata/session.jsonl` 一个字节都不要改——别的用例按行数断言它。）

**Verify**：`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/migrate -run 'TestRunClaudeExternalizes' -count=1 -v` → PASS。

### Step 5 — 回填

写 `backfillInlineImages`（两条 `dbx.SQL`、按会话分批、CAS、DryRun 只统计）与三个用例：

- `TestBackfillRewritesAnAlreadyImportedRow`：先用 `insertRows` 造一行内联行（会话 `origin='migrated'`、
  `cwd` 指向真实临时目录），回填后断言行里是引用、文件存在。
- `TestBackfillIsANoOpOnASecondRun`：第二次 `written == 0 && kept == 0`。
- `TestBackfillLeavesNoInlineImageBlocks`：**解析全部 `origin='migrated'` 的行**，
  断言没有一个内联 base64 块——这条同时给 `LIKE` 预筛兜底（STOP 2）。

**Verify**：`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/migrate -run 'TestBackfill' -count=1 -v` → 三个 PASS。

### Step 6 — `RunSource` 汇总 + 再生 SQL 快照

- `RunSource` 改成跑完分支后调 `backfillInlineImages`，把「各会话计数之和 + 回填计数」写成一行
  `report.Notices`（`written+kept > 0` 才加）。
- 再生快照并跑架构门：

```bash
go run ./scripts/sqlite-sql-snapshot -out pkg/architecture/testdata/sqlite_sql_snapshot.json
git diff --stat -- pkg/architecture/testdata/sqlite_sql_snapshot.json     # 期望：只新增三条语句
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 2>&1 | grep -E '^\s*--- FAIL' | sort | diff /tmp/arch-before.txt -
```

**Verify**：快照 diff 只有新增的三条；架构门无输出。

### Step 7 — 全套门禁

跑 Verification 一节的全部命令（含方言门）。

## Test plan

| 测试 | 文件 | 钉住什么 |
|---|---|---|
| `TestExternalizeRowImagesWritesAReferenceAndKeepsEveryOtherPart` | `images_test.go` | 字节落盘、引用形状、占位文本、其它块逐字节不变 |
| `TestExternalizeRowImagesIsIdempotent` | 同上 | 第二次跑不重写文件、不改行 |
| `TestExternalizeRowImagesKeepsTheRowWhenItCannotWrite` | 同上 | 四种失败都保留内联、不抛错 |
| `TestExternalizeRowImagesRefusesAPathThatLeavesTheProjectRoot` | 同上 | id 消毒 + 符号链接逃逸被拒 |
| `TestRunClaudeExternalizesTheImagesItImports` | 同上 | 端到端：真跑写盘、DryRun 不写 |
| `TestBackfillRewritesAnAlreadyImportedRow` / `…IsANoOpOnASecondRun` / `…LeavesNoInlineImageBlocks` | 同上 | 回填正确、幂等、无漏网 |
| `pkg/migrate` 既有全套 | — | 回归网：行数、状态、指纹、增量追加 |

## Done criteria

```bash
# 1. 接线与回填都在
grep -c 'externalizeSessionImages(' pkg/migrate/sessions.go                        # 2
grep -c '^func backfillInlineImages(' pkg/migrate/images.go                         # 1
# 2. 计数进了 outcome 与报告
grep -c 'ImagesWritten' pkg/migrate/sessions.go                                    # ≥ 2
grep -c 'Notices = append(report.Notices' pkg/migrate/plan.go                      # 1
# 3. 三条新语句都进了快照（快照只存 SQLite 臂，一条一句）
grep -c 'FROM fb_messages m JOIN fb_sessions s' pkg/architecture/testdata/sqlite_sql_snapshot.json   # 1
grep -c 'UPDATE fb_messages SET parts=' pkg/architecture/testdata/sqlite_sql_snapshot.json           # 1
grep -c 'SELECT cwd FROM fb_sessions WHERE id=' pkg/architecture/testdata/sqlite_sql_snapshot.json    # 1
# 4. 没有越界写：MkdirAll 只出现在 migrated 目录那一处
grep -c 'MkdirAll' pkg/migrate/images.go                                            # 1
# 5. 门禁
gofmt -l cmd pkg third_party plugins                                                # 空
CGO_ENABLED=1 go vet -tags fts5 ./...                                               # 静默
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/migrate ./pkg/state ./pkg/run -count=1   # ok
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 2>&1 | grep -E '^\s*--- FAIL' | sort | diff /tmp/arch-before.txt -   # 无输出
git status --porcelain -- ':!plans'                                                 # 只有 Files to change 里的文件
```

## STOP conditions

1. **`fb_messages` 在某个方言上没有可用的行主键**（回填的 CAS 依赖 `id`）。停下汇报 `schema_*.sql` 的实际列。
2. **`TestBackfillLeavesNoInlineImageBlocks` 找到预筛漏掉的行**（说明 `LIKE '%"type":"image"%'` 不可靠）：
   去掉 `LIKE` 改成全表扫（按会话分批仍然成立），并把这条写进报告。
3. **重写后的引用在重放时不生效**（`rehydrateMessageFileMedia` 找不到占位）：说明 `ParseMessageParts` 与
   `fileReferencePlaceholder` 的拼法变了。停下汇报，**不要**改 `pkg/run`。
4. **快照再生改动了三条新语句之外的任何语句**：说明工作区里有别人的 SQL 改动。停下汇报，不要提交快照。
5. **你认为「往非启动项目里写文件」不可接受**：本计划按 owner 裁决写
   `<项目根>/.forebrain/attachments/migrated/`，根来自源转录的 `cwd`（与 migrate 绑定项目的规则同源），
   硬规则 2 只保证「根已存在且不越界」。若要收窄到「只写启动项目」，停下问 owner。
6. **回填要重写非 `origin='migrated'` 的行**：不要。原生会话的行一个字节都不动。
7. **磁盘写满或权限拒绝导致导入失败**：`kept` 本应如实计数、导入照常成功；出现失败说明硬规则 1 被破坏了，停下汇报。

## Maintenance

- **磁盘代价**：每张迁移图片在项目里多一份（源转录里的原图还在）。与终端附件一致，**本计划不加清理**——
  会话删除时这些文件不会被删；要收敛得另做（按 `migrated/<会话 id>/` 目录整体删）。
- **483 的扫描可以删**：本计划落地并回填之后，`pkg/run/image_input.go` 里那段扫 `entry.Message.Parts` 的循环
  不再是承重逻辑。删它是一个独立的小改动；删之前先跑一次 `TestBackfillLeavesNoInlineImageBlocks`。
- **`LIKE` 预筛的形状假设**：`json.Marshal` 不在 `:` 后加空格，所以 `%"type":"image"%` 成立。
  若将来有别的写路径用带空格的 JSON 写内联块，预筛会漏——Step 5 的第三个测试就是为此存在的。
- **URL 型内联图片不在范围内**（`source.type == "url"`，来自 provider 响应，`pkg/llm/openai/*`）：
  它们没有可落盘的字节，下载是另一个决定。门禁继续靠 483 的扫描覆盖它们。
- **命名**：`migrated/` 这个目录名把迁移产物与终端附件（`attachments/` 根目录）分开；
  若将来做统一的附件清理，按这个前缀识别。
- **与 plan 483 的分工**：483 让门禁在两种存储形状并存时也不漏拒；本计划把两种形状收敛成一种。
  两者都落地之后，`image_input.go` 的门禁只剩引用一条路。
