# Plan 483: 图片门禁为了回答一个是非题，把整个会话的图片全部解码一遍——而它问的是「有没有图片」

- **Generated and delivered by**: qoqo/Kimi-K3.2-Flash@max
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: 在你的隔离工作区根目录按 Step 0 → Step 5 → Done criteria 顺序执行每一步；每步的 Verify 代码块都必须按其预期 marker 与计数通过后再往下走。遇到 STOP conditions 任一条件立即停止并汇报，不要即兴改设计或改测试迁就实现。`plans/README.md` 与本计划文件由 advisor 维护，**executor 一律不要编辑它们**。
>
> 所有代码修改都通过机器可读 `EDIT` 块给出的 `Find` / `Replace with:` 完成：用你平时的文件编辑工具应用，group 顺序固定为 `s1-oversized-test` → `s2-impl` → `s3-remaining-tests`（严格等于文档顺序，不要重排或跳步）。每次替换前确认 `strings.Count(content, Find) == 1`（Go 语义：精确子串计数为 1，对「从 BASE 起按顺序应用到当前块之前」的文件内容计），再整段替换。本计划 4 个 `Find` 在各自目标 BASE 文件上单独计也都恰为 1，顺序应用时互不覆盖。不要拿「所有 group 都应用完之后」的最终文件去回头预检早期 `Find`（早期文本已被后续块扩展）。**不需要也不允许用 Python 脚本替你做源码修改**。所有 bash 代码块都在 `/bin/sh` 语义下自包含运行，禁止跨代码块依赖 export 的环境变量。

**Drift check（最先运行，在任何编辑前）**：在分配给你的工作区根目录跑下面这一块。它检查开工树干净、两个 in-scope 文件相对 `002ae1f2` 零改动（排在 483 之前的串行计划均不碰这两个文件，所以必须为空）、关键内容锚计数精确，并打印开工提交 `START_BASE`。

```bash
# plan483: drift-check
set -eu
git ls-files --error-unmatch pkg/run/image_input.go pkg/run/image_input_test.go pkg/run/transcript.go pkg/tui/chat_surface.go pkg/tui/chat_session.go pkg/gateway/server.go pkg/llm/llm.go pkg/llm/native_media.go >/dev/null
if [ -n "$(git status --porcelain)" ]; then
  echo "TOP_DRIFT_DIRTY_TREE see STOP #1"
  git status --porcelain
  exit 1
fi
START_BASE=$(git rev-parse HEAD)
case "$START_BASE" in ""|*[!0123456789abcdef]*) echo "START_BASE_BAD value=$START_BASE"; exit 1 ;; esac
[ "${#START_BASE}" = "40" ] || { echo "START_BASE_LEN_BAD"; exit 1; }
d=$(git diff 002ae1f2 -- pkg/run/image_input.go pkg/run/image_input_test.go)
if [ -n "$d" ]; then
  echo "TOP_DRIFT_INSCOPE_NONEMPTY see STOP #1"
  printf '%s\n' "$d"
  exit 1
fi
cnt_fixed() {
  c=$(grep -cF "$1" "$2" || true)
  [ "$c" = "$3" ] || { echo "ANCHOR_FAIL file=$2 got=$c want=$3 text=$1 see STOP #1"; exit 1; }
}
cnt_fixed 'func sessionHistoryCarriesImage' pkg/run/image_input.go 1
cnt_fixed 'rehydrateImageReferences(ctx, r.FileResolver, entries, NativeMediaKinds(ctx, r, sid), r.pageCount())' pkg/run/image_input.go 1
cnt_fixed 'func rehydrateMessageFileMedia' pkg/run/transcript.go 1
cnt_fixed 'func transcriptCarriesFileReference' pkg/run/transcript.go 1
cnt_fixed 'imgPart, err = llm.ImageFile(absPath)' pkg/run/transcript.go 1
cnt_fixed 'run.ImageTurnRefusal(ctx, s.runner(), sessionID' pkg/tui/chat_surface.go 1
cnt_fixed 'imageRefusal := run.ImageTurnRefusal(r.Context(), turnRunner, sid,' pkg/gateway/server.go 1
cnt_fixed 'func TestImageTurnRefusalCountsImagesAlreadyInTheConversation' pkg/run/image_input_test.go 1
cnt_fixed 'func ImageMIMEType(path string, data []byte) string' pkg/llm/llm.go 1
cnt_fixed 'func NativeMediaMIMEType(path string, data []byte) string' pkg/llm/native_media.go 1
echo "START_BASE=$START_BASE"
echo "TOP_DRIFT_OK START_BASE=$START_BASE"
```

期望最后一行为 `TOP_DRIFT_OK START_BASE=<40位小写hex>`（上方还会单独打印一行 `START_BASE=...`）。把 `START_BASE` 记下来：
- 下文 Step 4、Step 5、`done-scope` 中凡写有字面量行 `BASE=dda7c965f7b75f12c9511ffa59ea377e15d71117` 的单次调用块，默认开工基线就是本计划刷新基线 `dda7c965`。若你开工打印的 `START_BASE` 与它**不同**（例如串行前置计划已先合并），在运行每一个含该字面量行的块之前，把该块内那一行整体替换为 `BASE=<你打印的START_BASE>`（40 位小写 hex），再整块执行；不要把 `$BASE` 依赖跨 shell export 传递。
- 相对 `10a49b81` 的旧 diff 不再作为判据：自原稿基线后 `image_input.go`、`transcript.go`、`chat_surface.go`、`chat_session.go` 均有已合入的演进，本计划上面的内容锚与 `002ae1f2` 零 diff 锚才是当前事实。下文所有 `file:line` 行号均指 `dda7c965`（已核对 `002ae1f2..dda7c965` 在本计划引用的全部源码文件上零差异）；执行时再发生纯行号平移不算不一致，符号或分支内容不一致才算 STOP #1 / STOP #2。

## Status

- **Priority**: P1（每个回合都付的固定开销，付的是整会话图片的读取、解码、降采样重编码与 base64，只为得到一个 bool）
- **Effort**: L（生产代码净改动约 75 行，但正确性论证依赖逐分支对齐 `rehydrateMessageFileMedia` 判定树与内联 parts 行为，测试与门禁占主要工作量）
- **Risk**: HIGH（改的是「一个回合该不该被拒绝」的门禁。假阴性会把图片发给纯文本模型吃 provider 400；假阳性多拒一个已知会因图片被拒的回合。本设计只允许三类明列的单向假阳性，绝不允许假阴性）
- **Depends on**: 无代码符号依赖；按 owner 串行序在 `573`、`476`（fanout）、`478`、`479`、`480`、`481`、`482` 之后执行（已逐一核对这些计划的 in-scope 文件集与本计划 2 个文件零交集）。与 `plans/490-migrated-images-become-file-references.md` 不同文件，软顺序 483 先于 490。
- **Category**: perf
- **Planned at**: 原稿 commit `10a49b81`（2026-12-10）；2026-12-30 刷新至 commit `dda7c965f7b75f12c9511ffa59ea377e15d71117`（dev），源码核对时零改动。

## Why this matters

每个用户回合先在 surface / gateway 调图片门禁问一个**是非题**（历史里有没有会被重放的图片），随后组装请求时才真正重建历史并把图片字节发给模型。门禁现在用「完整重建」回答是非题：每回合把会话里每一张可重建的图片整文件读入、解码、按需降采样重编码、base64 编码，只为检查重建后 part 的 `Type` 字段。对于「模型已知不收图片」或「该会话+模型已被 provider 拒过一次图片」的长期状态，之后每个回合都在重复支付这笔解码成本。

本计划把门禁改成读已解析的 `FileRefs` + 每个候选文件最多 512 字节的文件头嗅探，并显式扫描各行解析后保留的内联图片 part（扫描放在 user/tool 的引用 role guard **之前**，避免漏掉 assistant 行内联图片造成假阴性）。请求组装路径 `rehydrateImageReferences` 一行不动。

## Current state

### 相关文件与调用链（行号均已在 `dda7c965` 打开核对）

- `pkg/run/image_input.go` — 本计划改的生产文件。`ImageTurnRefusal`（`:112-135`，4 参签名）有两个调用 `sessionHistoryCarriesImage` 的分支：`:125`（`recorded` provider 拒图记录分支，`attachesImage || sessionHistoryCarriesImage(...)`）与 `:131`（catalog 判为纯文本模型分支，`!attachesImage && !sessionHistoryCarriesImage(...)`）。`sessionHistoryCarriesImage` 当前在 `:212-232`（函数体 `:215-232`）。
- `pkg/run/image_input_test.go` — 本计划改的测试文件。既有 `withSessionModel` 在 `:24`；主要回归测试 `TestImageTurnRefusalCountsImagesAlreadyInTheConversation` 在 `:94-145`；`:3-20` 的 import 块已含 `context`、`encoding/base64`、`os`、`path/filepath`、`testing`、`llm`、`state`（本计划测试代码**不新增、不删除任何 import**，import diff 必须为空）。
- `pkg/run/transcript.go` — 请求组装路径（**不改**）。`transcriptSession.history` 在 `:171-192`；`rehydrateImageReferences` 在 `:403-409`（全文共 3 处字面出现：`:184` 调用、`:391` 注释、`:403` 定义）；`rehydrateMessageMedia` 在 `:438-444`；`rehydrateMessageFileMedia` 在 `:446-542`；`rehydrateNativeMediaReference` 在 `:589-622`；`PathResolver` 在 `:331-339`；`transcriptCarriesFileReference` 在 `:116-126`。
- `pkg/tui/chat_surface.go` / `pkg/tui/chat_session.go` / `pkg/gateway/server.go` — 调用方（**全部不改**）。TUI 门禁在 `chat_surface.go:382`；gateway 门禁在 `server.go:2533`（`:2528` 是注释）。
- `pkg/llm/llm.go` / `pkg/llm/native_media.go` / `pkg/llm/image_scale.go` — 既有嗅探与编码阶梯（**不改**，也不新增任何 `pkg/llm` 函数）。
- `pkg/state/message_parts.go` / `pkg/state/usage.go` / `pkg/state/file_service.go` — 内联 parts 序列化、解析与带引用列表查询（**不改**）。

门禁调用点与组装读取的当前源码：

```go
// pkg/tui/chat_surface.go:382-383（在 dispatchUserTurnContent 之前做门禁）
imageRefusal := run.ImageTurnRefusal(ctx, s.runner(), sessionID, len(submission.Attachments) > 0)
if err := s.dispatchUserTurnContent(ctx, sessionID, ch, modelText, rowContent, rawInput, parts, userPartsJSON, imageRefusal, goalObjective, skillName, skillPath, skills, batchInput, submission.CallerRendersReturnedError, "", io.Discard); err != nil {
```

gateway 同一门禁函数：`pkg/gateway/server.go:2533` 为 `imageRefusal := run.ImageTurnRefusal(r.Context(), turnRunner, sid, s.webMessageAttachesImage(r.Context(), attachments, mentionImages))`。

`ImageTurnRefusal` 中两个调用点（`pkg/run/image_input.go:117-135`）：

```go
	provider, model, refused := imageInputRefusedModel(ctx, r)
	if !refused {
		// The catalog has nothing against this model; the conversation's own
		// record may still. Same precondition either way: a text-only turn is
		// never withheld, because no refusal was ever paid for it.
		provider, model = r.agentModelFor(ctx)
		provider, model = strings.TrimSpace(provider), strings.TrimSpace(model)
		if reason, recorded, err := recordedImageRefusal(ctx, r, sid, provider, model); err == nil && recorded {
			if attachesImage || sessionHistoryCarriesImage(ctx, r, sid) {
				return &ImageInputRefusedError{Provider: provider, Model: model, Reason: reason, Observed: true}
			}
		}
		return nil
	}
	if !attachesImage && !sessionHistoryCarriesImage(ctx, r, sid) {
		return nil
	}
	return &ImageInputRefusedError{Provider: provider, Model: model}
```

当前 `sessionHistoryCarriesImage`（`pkg/run/image_input.go:212-232`）——这就是 `s2-impl` 中 `Find` 的精确原文：

```go
// sessionHistoryCarriesImage reports whether the next request of the session
// would replay an image: its history is rebuilt exactly as the request builds
// it (transcriptSession.history) and searched for image parts.
func sessionHistoryCarriesImage(ctx context.Context, r *Runner, sessionID string) bool {
	sid := strings.TrimSpace(sessionID)
	if r == nil || r.Deps == nil || r.SessionStore == nil || sid == "" {
		return false
	}
	entries, err := r.SessionStore.ListTranscriptMessagesWithRefs(ctx, sid, 5000)
	if err != nil {
		return false
	}
	for _, msg := range rehydrateImageReferences(ctx, r.FileResolver, entries, NativeMediaKinds(ctx, r, sid), r.pageCount()) {
		for _, part := range msg.Parts {
			if part.Type == llm.ContentTypeImageBase64 || part.Type == llm.ContentTypeImageURL {
				return true
			}
		}
	}
	return false
}
```

当前 import 块（`pkg/run/image_input.go:3-13`）——`s2-imports` 的 `Find` 原文：

```go
import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)
```

组装路径 `transcriptSession.history`（`pkg/run/transcript.go:171-192`）：

```go
func (t transcriptSession) history(ctx context.Context, sessionID string) ([]llm.Message, error) {
	unrepaired := false
	if tool.ToolApprovalResumeFromContext(ctx) == nil {
		if _, err := t.store.RepairDanglingToolResults(ctx, sessionID); err != nil {
			unrepaired = true
			slog.WarnContext(ctx, "transcript repair failed; the request carries a placeholder for each unanswered call",
				"session", sessionID, "err", err)
		}
	}
	entries, err := t.store.ListTranscriptMessagesWithRefs(ctx, sessionID, 5000)
	if err != nil {
		return nil, err
	}
	transcript := rehydrateImageReferences(ctx, t.resolver, entries, t.mediaKindsFor(ctx, entries), t.pageCount)
	if unrepaired {
		transcript = withPendingToolResults(transcript, historyPendingResult)
	}
	if len(transcript) == 0 {
		transcript = []llm.Message{}
	}
	return transcript, nil
}
```

`rehydrateImageReferences`（`transcript.go:403-409`）对每行调 `rehydrateMessageMedia`（`:438-444`）→ `rehydrateMessageFileMedia`（`:446-542`），其中 user 行走 `llm.ImageFile(absPath)`（`transcript.go:497`；`ImageFile` 在 `pkg/llm/llm.go:223-234` = `os.ReadFile` + `ImageMIMEType` + `ImagePartWithin`），tool 行先 `os.ReadFile`（`transcript.go:487`）再 `llm.ImagePartWithin`（`:494`）。`ImagePartWithin`（`pkg/llm/image_scale.go:90` 起，`:94` 先查 `len(data) > MaxImageDecodeBytes` 即 48 MiB 上限，见 `image_scale.go:27`）负责解码上限、webp 降采样限制、像素天花板、解码失败检查；`llm.ImageFile` 与 `ImagePartWithin` 都会再 base64 编码。门禁只取这些 part 的 `Type` 判 bool。

### `rehydrateMessageFileMedia` 判定树（新引用谓词逐分支对齐）

`pkg/run/transcript.go:446-542` 已逐行核对。下表「是图片吗」指该引用经重建后**新增**的图片 part；行内 `Parts` 原本已有的内联图片 part 不会被删除（见表后内联事实）。

| # | 条件 | 当前行 | rehydrate 行为 | 由该 ref 新增图片 part |
|---|---|---|---|---|
| 0 | `resolver == nil \|\| len(refs) == 0 \|\| (role != user && role != tool)` | `:447` | 原样返回 `msg` | **否** |
| 1 | `mime != "" && !strings.HasPrefix(mime, "image/")` 且 `media.Any()` | `:459-466` | `rehydrateNativeMediaReference` → 文件 part 或 note 文本，随后 `:467` `continue` | **否** |
| 2 | `mime != "" && !strings.HasPrefix(mime, "image/")` 且 `!media.Any()` | `:459, :467` | `continue` 在 `if media.Any()` 外，保留占位文本 | **否** |
| 3 | `mime == "" && media.Any()` 且 `rehydrateNativeMediaReference` 返回 true | `:469-473` | 文件 part（或失败时 note 文本，`rehydrateNativeMediaReference` 在 `:617` 失败也返回 true），`continue` | **否** |
| 4 | `mime == ""`（上面未接住）或 `mime` 以 `image/` 开头，`ResolveFilePath` 失败 | `:475-479` | `continue`，保留占位文本 | **否** |
| 5 | 同上，role == tool，`os.ReadFile` 失败 | `:482, :487-490` → `:499-524` | `UnsendableImageNote` 文本替换占位（找不到占位则只记 debug 日志，`!replaced` 不产图片） | **否** |
| 6 | 同上，tool 读成功，`mime == ""` 时先 `mime = llm.ImageMIMEType(absPath, data)`，再 `ImagePartWithin` 失败 | `:491-494` → `:499-524` | `UnsendableImageNote` 文本 | **否** |
| 7 | 同上，`ImagePartWithin` 成功且找到占位文本 | `:494` → `:527-535` | `imgPart` 替换占位（`:529-535` 只替换 `ContentTypeText` 且 `TrimSpace(Text) == placeholder` 的项；`:536-538` 找不到则不替换） | **是**（占位缺失时不替换） |
| 8 | role == user，`llm.ImageFile(absPath)` 失败 | `:496-497` → `:499-524` | `UnsendableImageNote` 文本 | **否** |
| 9 | role == user，`llm.ImageFile(absPath)` 成功且找到占位文本 | `:497` → `:527-535` | `imgPart` 替换占位 | **是**（占位缺失时不替换） |

`rehydrateNativeMediaReference`（`transcript.go:589-622`）对 `mime == ""` 的分支关键在于 `:604-607`：只有 `llm.NativeMediaMIMETypeOfFile(absPath)` 嗅探出的 kind 被 `media.Has(kind)` 接受时才返回 true 走 native；嗅探非 native 或该 kind 不被 `media` 接受时返回 false，落回 `:475` 起的图片分支。新谓词 `historyRefCarriesAnImage` 在已解析 `absPath`、已读 512 字节 `head` 后用同一个 `llm.NativeMediaMIMEType(absPath, head)`（`native_media.go:108-118` 与 `NativeMediaMIMETypeOfFile` 的 `:132-133` 读头逻辑一致）加 `media.Has` 复现这个判断。

### 内联图片 part 与 `ListTranscriptMessagesWithRefs` 的事实（为什么不能只扫 `FileRefs`）

- `ListTranscriptMessagesWithRefs`（`pkg/state/file_service.go:891-916`）跳过 compaction 边界行（`:902`）与 `ParseMessage` 返回 `!ok` 的行（`:905-907`），每行填入 `Message: msg`（`ParseMessage` 结果，`:910`）与 `FileRefs: ExtractFileRefInfos(row.PartsJSON)`（`:911`）。旧门禁与新门禁调用的是**同一个带 limit 5000 的查询**，因此 `entries` 集合完全一致。
- `ParseMessage`（`pkg/state/message_parts.go:382-418`）先跑 `ParseMessageParts`（`:390`；`case "image":` 在 `:563-576`，URL 型产 `ContentTypeImageURL`、base64 型产 `ContentTypeImageBase64`）：
  - user（`:392-395`）：`llm.UserMessage(parts...)` 保留图片 parts；
  - assistant（`:396-402`）：`llm.AssistantMessage(parts, ...)`（`llm.go:489-491`）保留图片 parts；
  - tool（`:403-412`）：有非空 `toolCallID` 才构造 `ToolResultMessage` 保留 parts（无 `toolCallID` 返回 `!ok`，根本不会进 `entries`）；
  - system（`:413-414`）：`llm.SystemMessage(llm.TextContent(parts...))` 压成纯文本——`llm.TextContent`（`llm.go:448-459`）只拼接 `ContentTypeText` 文本，system 行的 `Message.Parts` 里不再有图片 part。
- `rehydrateMessageFileMedia` 只替换占位文本，从不删除 `msg.Parts` 原有内联图片 part；`rehydrateMessageMedia` 的 `withImageSourceNotes` 只在 user 行追加文本 note（`transcript.go:440-442`）。所以旧门禁扫重建后 `msg.Parts` 看到的内联图片，恰好就是 `entry.Message.Parts` 里保留下来的图片 parts。这也解释了为什么内联扫描必须在 `role != user && role != tool` 过滤**之前**：assistant 行内联图片旧门禁同样会数到。
- 内联块来源（均**没有** `file_reference`）：`contentBlocksJSON`（`pkg/state/usage.go:134` 起）对 `ContentTypeImageURL` **恒写**内联 `image` URL 块（`:145-154`），对 `SourcePath` 为空的 `ContentTypeImageBase64` 写内联 base64 块（`:178-200`，写出条件在 `:191`）；`/migrate` 各 parser 也直接追加无 `SourcePath` 的 `llm.ImageBase64`：`pkg/migrate/parse.go:445`、`:449`，`codex_parse.go:432`，`workbuddy_parse.go:263`，`zcode_parse.go:583`、`:604`。这些行 `entry.FileRefs` 可以为空，漏扫内联 parts 就是假阴性。

### 已被测试钉住的行为与路径解析

- `TestImageTurnRefusalCountsImagesAlreadyInTheConversation`（`pkg/run/image_input_test.go:94-145`）钉住：空会话不拒；写入真实 1x1 PNG 引用后 text-only 模型拒；`os.Remove` 删除该图片文件后**不拒**（注释明写 "A stored image whose file is gone is not counted: no request would carry it"）。所以 `readFileHead` 在 `os.Open` 失败时必须返回 `(nil, false)`，引用谓词返回 `false`。
- `PathResolver.ResolveFilePath`（`transcript.go:333-339`）把 `file_id` trim 后若非绝对路径（`filepath.IsAbs` 为 false）或空串返回 `("", false)`（`:335-336`），否则原样返回绝对路径且不检查文件是否存在——存在性必须由打开/读取文件承担。

### 现成 512 字节嗅探与包依赖预算

- `llm.ImageMIMEType(path string, data []byte) string`（`pkg/llm/llm.go:245-255`）：只看 `data[:min(len,512)]` 的 `http.DetectContentType`，只返回 `"image/jpeg"`、`"image/png"`、`"image/gif"`、`"image/webp"` 四种之一，其余一律 `""`；`path` 不被读取（仅留在签名里）。注释明确写 "The sniff is authoritative"。
- `llm.NativeMediaMIMEType(path string, data []byte) string`（`pkg/llm/native_media.go:108-118`）：同样只看前 512 字节，只返回本 build 可发送的 PDF / audio / video MIME，其余 `""`。
- 只读文件头的先例 `NativeMediaMIMETypeOfFile`（`native_media.go:125-134`）：`os.Open` → `defer f.Close()` → `make([]byte, 512)` → `n, _ := f.Read(head)` → `NativeMediaMIMEType(path, head[:n])`。`readFileHead` 与它同形。
- import 变化只有 `image_input.go` 新增 stdlib `"os"`（不计入 `fanOutBudget`）和 `"github.com/forebrain-harness/forebrain-harness/pkg/state"`。`pkg/run` 已有大量非测试文件 import `pkg/state`（如 `transcript.go`），`fanOutBudgets["run"]` 为 `{current: 15, target: 12}`（`pkg/architecture/cache_test.go:225`），包级 fan-out 实测仍为 **15** 不变；`state` 在 Layer 1、`run` 在 Layer 3，L3→L1 向下依赖合法。由 `pkg/architecture` 全包 `ok`（含 `TestFanOutOnlyShrinks`，`cache_test.go:263`）机器证明，不需要重跑或改写 `scripts/package-graph.sh` / `graph.json`。

## Approach（owner 已定设计，不重新打开）

### Part A：引用级谓词 + 文件头嗅探 + role guard 前的内联扫描

1. `image_input.go` import 加 `"os"`（stdlib 组按字母序在 `"log/slog"` 后）与 `pkg/state`（ext 组按字母序在 `pkg/llm` 后、`pkg/tool` 前）。分组保持 stdlib 一组、模块内 ext 一组，`TestImportsAreGroupedStdlibFirst` 要求的分组不变。
2. `sessionHistoryCarriesImage` 保留 `sid` 修剪、四元 nil/空守卫（`r == nil || r.Deps == nil || r.SessionStore == nil || sid == ""`）、`ListTranscriptMessagesWithRefs(ctx, sid, 5000)`（limit 5000 不变）、读库失败返回 `false` 的 fail-open 方向，以及 `media := NativeMediaKinds(ctx, r, sid)`（旧实现每个回合同样调用它一次，不是新增 store 读）。
3. 每个 `entry` 的判定顺序严格为：
   - **先扫内联图片**：遍历 `entry.Message.Parts`，`part.Type == llm.ContentTypeImageBase64 || part.Type == llm.ContentTypeImageURL` 即 `return true`；
   - **再守引用 role guard**：`if entry.Message.Role != llm.RoleUser && entry.Message.Role != llm.RoleTool { continue }`；
   - **最后遍历引用**：`for _, ref := range entry.FileRefs` 调 `historyRefCarriesAnImage(ctx, r.FileResolver, ref, media)`，true 即 `return true`。
4. `historyRefCarriesAnImage` 分支顺序与判定树对应：
   - `mime := strings.TrimSpace(ref.MIMEType)`；`mime != "" && !strings.HasPrefix(mime, "image/")` → `false`（在 resolver 检查之前，与 `:459-467` 非图片引用永不产图片一致，也避免无意义文件读）；
   - `resolver == nil` → `false`；`resolver.ResolveFilePath(ctx, ref.FileID)` 返回 `!ok` → `false`（`transcript.go:475-479`）；
   - `readFileHead(absPath, imageSniffBytes)` 返回 `!ok` → `false`（文件没了/打不开 = 不算图片）；
   - `mime == "" && media.Any()` 且 `llm.NativeMediaKindOfMIME(llm.NativeMediaMIMEType(absPath, head))` 被 `media.Has(kind)` 接受 → `false`（native media 先判，对应 `:469` 与 `:604-608`）；
   - 最后返回 `llm.ImageMIMEType(absPath, head) != ""`。
5. `image_input.go` 中不再出现 `rehydrateImageReferences` 字面量（期望计数 **0**）和 `r.pageCount()`（**0**）；`ListTranscriptMessagesWithRefs(ctx, sid, 5000)` 计数 **1**；`entry.Message.Parts` 在全文件（含所有 doc 注释与行内注释）精确出现 **1** 次，即内联扫描的 `range entry.Message.Parts` 代码行本身。`transcript.go` 中 `rehydrateImageReferences` 仍为 **3** 处，一行未动。
6. 内联扫描顺序可由函数范围内三个唯一模式的行号验证：`range entry.Message.Parts`（1 处）< `entry.Message.Role != llm.RoleUser`（1 处）< `range entry.FileRefs`（1 处）。用 `awk` 截取 `sessionHistoryCarriesImage` 函数范围后 `grep -nE` 必须恰好匹配 3 行。下方 Steps 与 Done 的机器块全部内置这项断言。

上述完整生产替换放在 **Step 2 的同一个 group `s2-impl`**（2 个 `EDIT`：import + 函数与全部 helper 一次替换完），因此应用完该 group 立即编译通过，不存在「helper 已加但引用它的代码未加」或反向的中间断点。`imageSniffBytes`、`readFileHead`、`historyRefCarriesAnImage` 放在 `sessionHistoryCarriesImage` 之后、`imageInputRefusedModel` 之前（Go 包级声明顺序无关，位置紧凑可读）。

### 可证明的偏差方向：只有三类单向假阳性，绝不为假阴性

| 输入 | 旧门禁（重建后扫 `msg.Parts`） | 新门禁（引用 + 512B 头嗅探 + 内联 parts） | 方向 |
|---|---|---|---|
| 有效 PNG/JPEG/GIF/webp 且文件可读 | true | true | 一致 |
| 文件不存在 / `os.Open` 失败 | false（读失败换 `UnsendableImageNote`） | false（`readFileHead` `ok=false`） | 一致 |
| 引用无法解析（`ResolveFilePath` `!ok`） | false | false | 一致 |
| 存储 mime 非空且非 `image/`（PDF/audio/video/其他文件） | false（native 也只产文件 part 或 note） | false（分支早退） | 一致 |
| 存储 `image/tiff` 等非四种 mime 且字节也非四种 | false | false（`ImageMIMEType` 返回 `""`） | 一致 |
| **假阳性形状 ①**：tool 行存储 mime 是非四种 `image/*`（如 `image/tiff`），但字节其实是四种格式之一 | tool 行 false（`:491-494` 只有 `mime == ""` 才重嗅，非空 `image/tiff` 直接喂 `ImagePartWithin` 被拒）；user 行 true（`ImageFile` 只看字节） | user 行 true（一致）；tool 行 **true**（新谓词嗅字节得四种之一） | tool 行**假阳性**（多计，安全方向） |
| 存储 mime 为 `image/png` 但字节是文本 | false（`ImageMIMEType` 空 / decode 失败） | false（`ImageMIMEType` 空） | 一致 |
| mime 为空 + 字节为 PDF 且 `media.PDF` 可用 | false（native 接住） | false（native 嗅探 + `media.Has` 先判） | 一致 |
| mime 为空 + 字节为 PNG | true | true | 一致 |
| assistant / system 行上的 **引用** | false（`:447` 引用 role guard 不重建引用） | false（role guard 只挡 `FileRefs` 循环） | 一致 |
| `parts_json` 内联 `image` 块（`/migrate` 写入、`SourcePath` 空 base64、或 `ContentTypeImageURL`），行保留图片 part（user / assistant / 合法 tool 行） | true（重建后图片 part 仍在） | true（**role guard 之前**扫 `entry.Message.Parts`） | 一致（漏扫或扫描排在 role guard 后会漏 assistant 内联图 = **假阴性**，被测试禁止） |
| system 行原始 parts_json 里的内联块 | false（`ParseMessage` 在 `message_parts.go:414` 已压成纯文本） | false（`entry.Message.Parts` 同样已无图片 part） | 一致 |
| **假阳性形状 ②**：引用可解析、文件头可嗅为四种图片，但该行占位文本缺失（`:527-538` 找不到匹配 `placeholder` 的文本 part 而不替换） | false（没有图片 part 被放进 `msg.Parts`） | true（谓词不检查占位文本是否存在） | **假阳性**（多计，安全方向） |
| **假阳性形状 ③**：文件头嗅探为四种图片，但编码阶梯拒绝（`> llm.MaxImageDecodeBytes` 48 MiB、过大不可降采样 webp、超像素天花板、头之后字节损坏导致解码失败） | false（`ImagePartWithin` / `ImageFile` 报错，换 `UnsendableImageNote`） | true（只读 512B 头，不跑编码阶梯） | **假阳性**（多计，安全方向） |

为什么单向假阳性可接受、假阴性不可接受：假阳性触发的前提是 `!attachesImage` 且模型已知纯文本（`refused == true`）或该会话+模型已有 provider 拒图记录（`recorded == true`）且历史里另有一张真图或引用被判为图片——在形状 ③ 的旧门禁下，同会话其他真图或该拒图记录往往已让门禁处于拒绝态；即便只有这一张超上限图触发多拒，用户看到的也是明确的拒图说明与 `/model` 出路（`ImageInputRefusedError`），而不会把像素发给收不了的模型。反过来，假阴性会把图片送进纯文本模型导致 provider 400 并重发整个会话。因此三类多计全部留在注释与偏差表中明示，测试专门钉住形状 ③ 与内联顺序；绝不为了消假阳性去读整文件或跑解码。

### Part B：两次读为什么不合并（不改代码，防重复踩坑）

以下行号均在 `dda7c965` 核对：

`pkg/tui/chat_session.go` 的 `dispatchUserTurnContent`（定义在 `:3444`，调用入口在 `chat_surface.go:383`）在门禁 `chat_surface.go:382` 之后才运行，且顺序是：

1. `:3534-3542` 自己先跑 `s.sessStore().RepairDanglingToolResults(durable, sessionID)`（调用在 `:3535`，写事务，可能改行）；
2. 仅当 `imageRefusal == nil` 时在 `:3552-3556` 跑 `s.maybeAutoCompactBeforeAppend(...)`（`if imageRefusal == nil` 在 `:3552`，调用在 `:3553`）——图片被拒回合**跳过预压缩**，历史保持未压缩状态；
3. `:3601-3609` 当 `imageRefusal != nil && s.runSvc() != nil` 时先做 `SessionBusy` 检查；
4. **拒绝也照样写本回合 user 行**：`:3610-3616` 调 `turn.PersistUserTurn` 写入 `PartsJSON: userPartsJSON` 等字段，随后 `:3620` `if imageRefusal != nil`、`:3626` `return imageRefusal`（`:3621-3625` 注释明确说明消息保留在会话里供 `/model` 后重看，只是不启动 run）。

因此 `chat_surface.go:382` 的门禁读与 `transcript.go:171-192` 的 `history()` 读之间隔着：

- 本回合 user 行的写入（门禁读时不在库里，组装读时已在库里——`transcript.go:266-268` 注释 "The pre-pipeline write in dispatchUserTurnContent already stored a plain user message" 正是这件事）；
- `dispatchUserTurnContent` 自己的 repair（`:3535`）与可能的预压缩（`:3553`）；
- `history()` 读之前自己再跑一次 `RepairDanglingToolResults`（`transcript.go:174`）以及读后的 `unrepaired` 内存兜底 `withPendingToolResults`（`:185-187`，只补文本占位不产图片）。

结论：把门禁那次读的结果缓存/复用给组装路径（或反过来合并成一次读）会漏掉刚写入的 user 行及其附件、或跨过 repair/预压缩拿到旧快照。`attachesImage` 作为独立入参存在也正是这个原因：本回合附件在门禁执行时还没落库。Part A 之后门禁与组装仍各做一次 `ListTranscriptMessagesWithRefs`（各最多 5000 行 SQL + `ParseMessage`），这是刻意保留的正确边界；被消除的是门禁里的全图片解码/降采样/base64。`ImageTurnRefusal` 的 `:125` 与 `:131` 短路顺序（`attachesImage` 在前）也原样保留。

## Scope

**In scope（只允许修改这两个文件）**：
- `pkg/run/image_input.go`
- `pkg/run/image_input_test.go`

**排在 483 前的串行计划 in-scope 核对（已逐份打开其 `Scope` / `Files to change` 节核对，与上面 2 个文件零交集）**：
- `573`：`pkg/gateway/controlplane.go`、`pkg/gateway/controlplane_test.go`、`pkg/telemetry/redact.go`、`pkg/telemetry/redact_test.go`，以及条件性 `pkg/gateway/http_server.go`（均不在本计划 2 文件内）。
- `476`（串行链中的 `476-fanout-success-ran-for-measures-the-task.md`，非旧 CI 测试计划 `476-windows`）：`pkg/run/subagent.go`、`pkg/run/subagent_test.go`。
- `478`：`pkg/tool/registry.go`、`pkg/tool/session_tools.go`、`pkg/tool/registry_test.go`、`pkg/run/runner.go`。
- `479`：`pkg/run/supervisor.go`、`pkg/run/subagent.go`、`pkg/gateway/run_control.go`、`pkg/run/supervisor_test.go`、`pkg/run/subagent_test.go`。
- `480`：`pkg/turn/scheduler.go`、`pkg/turn/events.go`、`pkg/turn/scheduler_test.go`、`pkg/turn/events_test.go`。
- `481`：`pkg/event/notify.go`、`pkg/event/notify_test.go`、`pkg/session/lock.go`、`pkg/session/lock_test.go`（481 终稿 scope；Out of scope 还明确列了 `server.go`、`chat_surface.go`）。
- `482`：`pkg/tool/orchestration.go`、`pkg/tool/orchestration_test.go`、`pkg/run/orchestration_llm.go`、`pkg/run/orchestration_llm_test.go`、`pkg/agent/agent.go`、`pkg/agent/errors.go`、`pkg/agent/agent_test.go`。

它们有的碰 `pkg/run` 其他文件（`runner.go`、`subagent.go`、`orchestration_llm_test.go`），但都不碰 `pkg/run/image_input.go` 或 `pkg/run/image_input_test.go`，因此顶部 `git diff 002ae1f2 -- <这2个文件>` 在它们全部落地后仍为空。另外 `git diff 002ae1f2 dda7c965 -- pkg/run/image_input.go pkg/run/image_input_test.go` 已实测为空（`567` 改的是 `pkg/tui/image_open.go` 等其他文件，不是 `pkg/run/image_input.go`）。

**Out of scope（一个字符都不要改）**：
- `pkg/run/transcript.go`（请求组装路径 `rehydrateImageReferences` / `rehydrateMessageMedia` / `rehydrateMessageFileMedia` / `rehydrateNativeMediaReference` 全部保持原样）
- `pkg/llm/*`、`pkg/state/*`、`pkg/agent/*`、`pkg/tool/*`、`pkg/turn/*`、`pkg/event/*`、`pkg/session/*`、`pkg/telemetry/*`
- `pkg/tui/*`（含 `chat_surface.go`、`chat_session.go` 与 `image_open.go`——注意 `pkg/tui/image_open.go` 与本计划的 `pkg/run/image_input.go` 是完全不同的文件）、`pkg/gateway/*`（含 `server.go`）
- `plans/*`（含 `plans/README.md` 与本计划文件，全部由 advisor 维护）
- `third_party/silk` 的 tracked 内容（它是真实 tracked 目录，禁止 symlink 或替换；bootstrap 只在 `libtokenizers`、`pdfium` 两个 gitignored 目录内建平台子目录 symlink）
- 任何公开签名或调用方变化：`ImageTurnRefusal` 签名与 `:125`/`:131` 分支短路顺序不动；不改 SQL schema、不加 `LIKE` 查询、不加跨读缓存。

## Commands you will need

| Purpose | Command | Expected on success |
|---|---|---|
| 第三方库与 web dist 自举 | 见 Git workflow 的 bootstrap 代码块 | 输出 `BOOTSTRAP_OK`，`git status --porcelain` 为空 |
| 改前 `pkg/run` 全包基线 | 见 Step 0 的 `baseline-start` 与 `baseline-poll` 代码块 | 轮询输出 `BASELINE_READY rc=... fails=... build_failed=0 new483_in_base=0` |
| 本步定向测试与精确选测数 | 见 Step 1 / Step 2 / Step 3 各自 Verify 代码块（正则只在代码块里给出） | 各块打印 Step 中写明的 `*_OK` 精确 marker |
| 格式检查（仅 2 个 in-scope 文件） | `gofmt -l pkg/run/image_input.go pkg/run/image_input_test.go` | 输出为空 |
| 调用方与相关包静态检查 | `go vet -tags fts5 ./pkg/run ./pkg/gateway ./pkg/tui`（env 见 Step 4 代码块） | exit 0、静默 |
| 包间依赖与 web asset 架构门 | 见 Step 4 `precommit-arch` 代码块（全包 `go test -tags fts5 ./pkg/architecture -count=1`） | exit 0，日志含 `ok`、无 `--- FAIL:` |
| 提交信息脚本校验 | `scripts/check-commit-message.sh <msg-file>` | exit 0 |

## Git workflow

- 只在 dispatch 分配给你的 worktree 与分支内工作，所有命令在 worktree 根目录跑（不要 `cd` 到主检出或其他 checkout）。不要 push、不要 merge、不要 rebase 到其他分支、不要 `git stash`、不要 `git reset --hard`、不要 `git checkout --`。
- **只做 1 个提交**：在 Step 4 全部提交前门禁（含完整 `./pkg/run` SAME-SET）通过后一次性提交。提交标题用 Conventional Commits 小写开头、句尾无句号、整行 ≤100 字符（本计划用 `perf(run): sniff image heads in turn image gate instead of decoding them`）。
- **Footer 规则**：提交含恰好 1 个 `Signed-off-by: wubin1989 <328454505@qq.com>`（由 `git commit -s` 按仓库 user 配置生成）与恰好 1 个 `Executed-by: <provider>/<ModelName>@<effort>`。本计划模板默认写 `Executed-by: qoqo/Kimi-K3.2-Flash@max`（UI footer 的展示模型名 + `@` + effort）。如果你的 UI footer 显示的不是这个值，把 footer 里展示的 `Model` 值加 `@` 加 `Effort` 值，**同时替换** Step 5 提交代码块中 heredoc 里的 `Executed-by: qoqo/Kimi-K3.2-Flash@max` 那一行和下方 `grep -cF 'Executed-by: qoqo/Kimi-K3.2-Flash@max'` 字面量里的值；严禁使用内部 id `kmodel`。
- **Bootstrap（在任何 `go test` / `go vet` 之前运行一次）**：`third_party/libtokenizers` 与 `third_party/pdfium` 建成真实目录，只遍历 `darwin_amd64 darwin_arm64 windows_amd64 linux_amd64 linux_arm64` 这 5 个命名平台子目录；仅当主检出存在对应源目录且工作区目标 `[ ! -e ... ]` 且非已有 symlink 时才 `ln -s`（本机 macOS 主检出只有 `darwin_amd64`、`darwin_arm64`、`windows_amd64` 三个源目录，源目录存在性判断避免造出指向不存在 linux 目录的悬空 symlink；同时也绝不链接 `libtokenizers` 目录里那个同名自指软链项）。`pkg/gateway/dist` 从主检出拷入（`TestWebBuildLoadsNoExternalAsset` 需要 assets；`.gitignore:43` 忽略 `pkg/gateway/dist/*`、保留 tracked `.gitkeep`）。

```bash
# plan483: bootstrap
set -eu
MAIN=/Users/doudou/workspace/unionj-cloud/forebrain-harness
test -d "$MAIN/third_party/libtokenizers"
test -d "$MAIN/third_party/pdfium"
test -d "$MAIN/pkg/gateway/dist"
mkdir -p third_party/libtokenizers third_party/pdfium pkg/gateway/dist
for sub in libtokenizers pdfium; do
  for p in darwin_amd64 darwin_arm64 windows_amd64 linux_amd64 linux_arm64; do
    if [ -d "$MAIN/third_party/$sub/$p" ] && [ ! -e "third_party/$sub/$p" ] && [ ! -L "third_party/$sub/$p" ]; then
      ln -s "$MAIN/third_party/$sub/$p" "third_party/$sub/$p"
    fi
  done
done
test -d third_party/silk
test ! -L third_party/silk
cp -R "$MAIN/pkg/gateway/dist/." pkg/gateway/dist/
if [ -n "$(git status --porcelain)" ]; then
  echo "BOOTSTRAP_DIRTY_STATUS"
  git status --porcelain
  exit 1
fi
echo "BOOTSTRAP_OK"
```

- **Go 环境约定（每个 Go 代码块内部都已自带）**：`PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"`、`CGO_ENABLED=1`、`GOPROXY=off`、测试与 vet 带 `-tags fts5`，并给私有、已 canonicalize 的 `/private/tmp` 下 `FOREBRAIN_HOME` 与 `GOTMPDIR`（严禁把 `GOTMPDIR` 放在 worktree 内，否则 git-aware 测试会假红）。不要设全局 `CGO_LDFLAGS`。Go 包测试串行跑，绝不在后台 `pkg/run` 还在运行时并发跑另一个 `go test`/`go vet`。
- **前台 <3 分钟规则**：完整 `pkg/run` 在本机实测约 96 秒墙钟（包内 `81.392s`，冷缓存更久），因此 Step 0 基线与 Step 4 改后全包一律用「后台 launch 写 `.rc` + 短 shell 轮询」两块：先跑 start 块（立即返回 `*_STARTED`），再用**独立短 shell 调用**每隔 15–30 秒跑一次 poll 块，直到看到 `BASELINE_READY ...` 或 `AFTER_RUN_SAME_SET ...` 才继续。看到 `BASELINE_RUNNING` / `AFTER_RUN_RUNNING` 就继续等，不要把「正在跑」当失败，也不要在后台跑的同时编辑那两个 Go 文件。其余 focused / vet / architecture 块都是前台秒级到几十秒级命令。

## Verification（门禁总览与基线事实）

所有强制门禁都在 Steps 与 Done criteria 中给出完整可执行机器块，汇总如下（executor 不需要自己拼命令）：

1. **改前 pristine `pkg/run` 基线（Step 0）**：在任何源码/测试编辑前跑完整 `go test -tags fts5 ./pkg/run -count=1`。保存按列 0 `^--- FAIL:` 提取 `$3` 测试名并用 `LC_ALL=C sort` 排序后的 `.fails`、原子写入的 `.rc`、完整 `.log`。基线必须 `build failed` 计数为 0，失败名数与列 0 `--- FAIL:` 行数一致，且 4 个 483 新测试名都**不在**基线失败集合里（此时它们尚未加入代码）。本刷新在 `dda7c965` 实跑基线：墙钟 `96.12s`（go test 包耗时 `81.392s`），`rc=1`，`build_failed=0`，共 **5** 个顶层失败（均在 `orchestration_llm_test.go`）：
   - `TestActionHookRecordsTheRequestingSubagentOnTheAction`
   - `TestAdoptedReminderCompactionUnique`
   - `TestEditInsideAnotherPrimaryWorkspaceStaysRefused`
   - `TestEditOutsideWorkspaceAppliesAfterApproval`
   - `TestEditOutsideWorkspaceFromSubagentAsksForApproval`

   这组名字只作事实参考，不写死进通过条件——若 `START_BASE` 已包含更早串行计划（例如 482 也改了 `orchestration_llm_test.go`），以你 Step 0 实采的基线集合为准。门禁是**严格 SAME-SET**：改后 `.fails` 与基线 `.fails` `diff` 必须完全为空、改后 `rc` 必须等于基线 `rc`、两边 `build failed` 都为 0，且两边日志 `panic:`/`test timed out`/`exit status` 都为 0、`-v` 下各自顶层 `^=== RUN   [^/]+$` 启动数等于列首 `^--- (PASS|FAIL|SKIP): ` 完成数、`^FAIL` 汇总行计数相等（识别后台 panic、`os.Exit` 或超时导致的进程中途截断，即使不新增 `--- FAIL:` 也拦截）。全量 `pkg/run` 落日志加 `-v` 正是为此，列首 `^--- FAIL:` 仍只统计顶层失败测试（子测试行有缩进）。若某侧单独出现已知偶发 `TestSubagentToolResultsKeepTheirShape` TempDir 清理 flake 或任何单侧多/少失败，严格 `diff` 会失败 → 按 **STOP #9** 停下并保留基线/改后日志汇报，**绝不静默排除或白名单化任何测试名**。基线文件保留到 Done criteria 的两个后置块都通过之后，才由最后的 cleanup 块删除。
2. **红→绿三段 TDD**：Step 1 只加超上限测试，在 pristine 生产代码上拿**纯行为红**（`rc=1 top_pass=0 top_fail=1 build_failed=0 panic=0`，断言原文 `an oversized picture is counted: the gate reads the header, not the ladder's verdict`），不需要手工注释/恢复任何代码；Step 2 一个 group 落生产代码转绿；Step 3 加剩余表格与两个内联测试，连同既有 B20 门禁测试一起转绿。
3. **既有 B20 门禁选择器**：正则为 `'^(TestImageTurnRefusal|TestImageInputRefusal|TestImageRefusal)'`（精确写法见 Step 3 代码块）。已在 BASE `dda7c965` 用 `go test -list` 实测选中 **11** 个顶层测试（`image_input_test.go` 内 10 个：`TestImageInputRefusal` 3 个、`TestImageTurnRefusal` 5 个、`TestImageRefusalRecorder` 2 个；外加 `pkg/run/attempt_ledger_test.go` 的 `TestImageRefusalLeavesALedgerRow`），这 11 个均无子测试，`-v` 下 `pass=11 fail=0 skip=0`（Step 3 块内同时断言 `^--- SKIP:` 为 0、`no tests to run` 为 0、`top_run` 为 11）。
4. **Step 4 提交前强制门禁**：2 文件 `gofmt -l` 为空；静态计数与 awk 3 行顺序断言全过；`go vet -tags fts5 ./pkg/run ./pkg/gateway ./pkg/tui` exit 0；相对 `BASE`（开工 `START_BASE`）所有非范围消费者文件零 diff；`pkg/architecture` 全包 `ok`（`TestFanOutOnlyShrinks` PASS 证明 fan-out 仍 15）；覆盖全部新测试 + B20 的 focused `-race` 测试全绿；完整 `./pkg/run` 与 Step 0 严格 SAME-SET。全绿后才在 Step 5 提交 1 个 commit。
5. **Done criteria（提交后）**：`done-gates` 在已提交干净树上重新跑 `gofmt`、静态/顺序检查、vet、全包 `pkg/architecture`、focused `-race`，并复算保留的基线/改后 `.fails`/`.rc`/日志确认 SAME-SET 且当前两个文件哈希等于改后测试时哈希；`done-scope` 核对提交数恰 1、`want` 精确 2 文件、非范围文件与 `plans/` 零 diff、工作树干净、每条提交过脚本且 trailer 计数精确、`kmodel` 为 0。两者都通过后才跑 cleanup 块。

**刻意不放进强制门禁的重型套件**：不跑完整 `pkg/tui`（实测约 236s，本计划不改 `pkg/tui` 一行，调用方已由 `go vet` 与 `git diff "$BASE" HEAD` 零 diff 覆盖），也不要求全跑 `pkg/llm`、`pkg/state`、`pkg/gateway` 全套（同样零代码 diff，且被 vet、调用方不变与全包 `pkg/run` + `pkg/architecture` 覆盖）。它们可以作为 advisor 可选抽查，但不是完成条件。

## Steps

### Step 0 — 未改任何代码前采集完整 `pkg/run` 基线（group 无，源码零编辑）

前提：已在 worktree 根目录通过顶部 `drift-check`（看到 `TOP_DRIFT_OK`）与 Git workflow 的 `bootstrap`（看到 `BOOTSTRAP_OK`），且尚未应用任何 `EDIT` group。先跑下面 `baseline-start`，随后反复跑 `baseline-poll`（每次独立 shell 调用，间隔 15–30 秒）直到看到 `BASELINE_READY`。

```bash
# plan483: baseline-start
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export GOPROXY=off
export GOFLAGS=
tag=$(basename "$PWD")
log="/private/tmp/fb483-$tag-base.log"
rcf="/private/tmp/fb483-$tag-base.rc"
pidf="/private/tmp/fb483-$tag-base.pid"
fails="/private/tmp/fb483-$tag-base.fails"
if [ ! -f "$rcf" ] && [ -f "$pidf" ]; then
  oldpid=$(cat "$pidf")
  case "$oldpid" in
    ""|*[!0-9]*) ;;
    *) if kill -0 "$oldpid" 2>/dev/null; then echo "BASELINE_ALREADY_RUNNING pid=$oldpid"; exit 0; fi ;;
  esac
fi
rm -f "$rcf" "$pidf" "$fails" "$log"
fh=$(mktemp -d "/private/tmp/fb483-$tag-home.XXXXXX")
gtmp=$(mktemp -d "/private/tmp/fb483-$tag-gotmp.XXXXXX")
(
  rc=0
  FOREBRAIN_HOME="$fh" GOTMPDIR="$gtmp" go test -tags fts5 ./pkg/run -count=1 -v > "$log" 2>&1 || rc=$?
  rm -rf "$fh" "$gtmp"
  printf '%s\n' "$rc" > "$rcf.tmp.$$"
  mv "$rcf.tmp.$$" "$rcf"
) </dev/null >/dev/null 2>&1 &
pid=$!
printf '%s\n' "$pid" > "$pidf"
echo "BASELINE_STARTED pid=$pid log=$log"
```

**Verify（轮询块，直到输出 `BASELINE_READY`）**：上面代码块启动成功后立即返回（首跑输出 `BASELINE_STARTED` 或幂等提示 `BASELINE_ALREADY_RUNNING`）。下面轮询块未完成时输出 `BASELINE_RUNNING ...` 并 exit 0；完成且全部基线 sanity 通过时打印 `BASELINE_READY rc=<基线rc> fails=<失败名数> build_failed=0 new483_in_base=0` 并列出基线失败名，退出码 0。基线的 `.log`、`.rc`、`.fails` 留在 `/private/tmp`，后续 Step 与 Done 会读它们。

```bash
# plan483: baseline-poll
set -eu
tag=$(basename "$PWD")
log="/private/tmp/fb483-$tag-base.log"
rcf="/private/tmp/fb483-$tag-base.rc"
pidf="/private/tmp/fb483-$tag-base.pid"
fails="/private/tmp/fb483-$tag-base.fails"
if [ ! -f "$rcf" ]; then
  if [ -f "$pidf" ]; then
    pid=$(cat "$pidf")
    case "$pid" in
      ""|*[!0-9]*) ;;
      *) if kill -0 "$pid" 2>/dev/null; then echo "BASELINE_RUNNING pid=$pid"; exit 0; fi ;;
    esac
  fi
  echo "BASELINE_NOT_RUNNING_NO_RC see STOP #9"
  if [ -f "$log" ]; then tail -40 "$log"; fi
  exit 1
fi
brc=$(cat "$rcf")
case "$brc" in ""|*[!0-9]*) echo "BASELINE_RC_BAD value=$brc see STOP #9"; exit 1 ;; esac
bf=$(grep -c 'build failed' "$log" || true)
[ "$bf" = "0" ] || { echo "BASELINE_BUILD_FAILED count=$bf see STOP #9"; exit 1; }
bpanic=$(grep -c 'panic:' "$log" || true)
bto=$(grep -c 'test timed out' "$log" || true)
bexit=$(grep -c 'exit status' "$log" || true)
bstarted=$(grep -cE '^=== RUN   [^/]+$' "$log" || true)
bcompleted=$(grep -cE '^--- (PASS|FAIL|SKIP): ' "$log" || true)
[ "$bpanic" = "0" ] && [ "$bto" = "0" ] && [ "$bexit" = "0" ] && [ "$bstarted" = "$bcompleted" ] || { echo "BASELINE_PROCESS_ABORTED panic=$bpanic timeout=$bto exit_status=$bexit started=$bstarted completed=$bcompleted see STOP #9"; exit 1; }
tmpd=$(mktemp -d "/private/tmp/fb483-$tag-baseparse.XXXXXX")
trap 'rm -rf "$tmpd"' 0
awk '/^--- FAIL:/{if ($3 == "") { bad=1 } else { print $3 }} END { if (bad) exit 1 }' "$log" > "$tmpd/unsorted"
LC_ALL=C sort "$tmpd/unsorted" > "$tmpd/sorted"
mv "$tmpd/sorted" "$fails"
n=$(wc -l < "$fails" | tr -d ' ')
rawfail=$(grep -c '^--- FAIL:' "$log" || true)
[ "$n" = "$rawfail" ] || { echo "BASELINE_FAIL_COUNT_MISMATCH awk=$n raw=$rawfail see STOP #9"; exit 1; }
if [ -s "$fails" ]; then
  [ "$brc" -ne 0 ] || { echo "BASELINE_RC_INCONSISTENT fails=$n rc=$brc see STOP #9"; exit 1; }
else
  [ "$brc" = "0" ] || { echo "BASELINE_RC_NONZERO_NO_FAILS rc=$brc see STOP #9"; exit 1; }
  grep -qE '^ok[[:space:]]' "$log" || { echo "BASELINE_OK_LINE_MISSING see STOP #9"; exit 1; }
fi
if grep -Eq '^(TestHistoryRefCarriesAnImageJudgesAReferenceWithoutDecodingIt|TestSessionHistoryCarriesImageCountsAnOversizedPictureItCannotDecode|TestSessionHistoryCarriesImageCountsAnInlineImagePart|TestSessionHistoryCarriesImageCountsAnInlineImageOnAnAssistantRow)$' "$fails"; then
  echo "BASELINE_CONTAINS_NEW_483_FAIL see STOP #5"
  exit 1
fi
echo "BASELINE_READY rc=$brc fails=$n build_failed=0 new483_in_base=0"
cat "$fails"
```

若基线日志出现 `build failed`、`panic:`/`test timed out`/`exit status` 非 0 或顶层 `^=== RUN` 启动数不等于列首完成 verdict 数（进程被信号杀死、超时 panic 或 `os.Exit` 中途截断，无论此前是否已打印部分 `--- FAIL:`），轮询块都会按 STOP #9 拒绝；请查看 `.log` 尾部，不要在未拿到有效编译基线时继续改代码。

### Step 1 — 只加超上限测试，在 BASE 生产代码上拿真实行为红（group `s1-oversized-test`）

本 group 只有 **1 个 `EDIT`**（作用于 `pkg/run/image_input_test.go`）：在文件末尾追加 `TestSessionHistoryCarriesImageCountsAnOversizedPictureItCannotDecode`。它只调用基线已有符号（`sessionHistoryCarriesImage`、`ImageTurnRefusal`、`state.OpenStateForTest`、`state.NewSessionStore`、`PathResolver`、`withSessionModel`、`state.MessagePartsJSON`、`llm.UserMessage`、`state.AppendRawPartJSON`、`state.FileReferencePartJSON`、`llm.MaxImageDecodeBytes` 等），**不引用任何新 helper**，因此此刻生产代码 `image_input.go` 完全未动、编译必过。夹具用 Go `f.Truncate(llm.MaxImageDecodeBytes + 1)` 造稀疏文件（不写满 48 MiB 磁盘），绝不使用 shell `truncate` 命令。用普通文件编辑工具应用下面块，应用前确认 `Find` 计数恰为 1：

<!-- BEGIN EDIT id=s1-oversized-test-add path=pkg/run/image_input_test.go group=s1-oversized-test -->
Find:
```go
	reviewCtx := WithSubagentModelOverride(llm.WithAgentSessionID(ctx, sid), SubagentModelOverride{Provider: "acme", Model: "reviewer"})
	recorded := withImageRefusalRecorder(reviewCtx, r, sid)
	llm.ImageRefusalObserverFromContext(recorded)(reviewCtx, "no images here")

	if reason, ok, err := store.MediaRefusal(ctx, sid, "acme", "reviewer", "image"); err != nil || !ok || reason != "no images here" {
		t.Fatalf("reviewer record: ok=%v reason=%q err=%v", ok, reason, err)
	}
	if _, ok, err := store.MediaRefusal(ctx, sid, "openai", "gpt-main", "image"); err != nil || ok {
		t.Fatalf("the conversation's model was recorded as refusing: ok=%v err=%v", ok, err)
	}
}
```
Replace with:
```go
	reviewCtx := WithSubagentModelOverride(llm.WithAgentSessionID(ctx, sid), SubagentModelOverride{Provider: "acme", Model: "reviewer"})
	recorded := withImageRefusalRecorder(reviewCtx, r, sid)
	llm.ImageRefusalObserverFromContext(recorded)(reviewCtx, "no images here")

	if reason, ok, err := store.MediaRefusal(ctx, sid, "acme", "reviewer", "image"); err != nil || !ok || reason != "no images here" {
		t.Fatalf("reviewer record: ok=%v reason=%q err=%v", ok, reason, err)
	}
	if _, ok, err := store.MediaRefusal(ctx, sid, "openai", "gpt-main", "image"); err != nil || ok {
		t.Fatalf("the conversation's model was recorded as refusing: ok=%v err=%v", ok, err)
	}
}

// TestSessionHistoryCarriesImageCountsAnOversizedPictureItCannotDecode pins the
// size-cap over-count case among the gate's deliberate one-way disagreements
// (the deviation table lists the three false-positive shapes; none may
// under-count): a file whose header names a sendable image but whose size puts
// it past llm.MaxImageDecodeBytes. The rehydrator refuses it and substitutes an
// UnsendableImageNote, so the request carries no picture; the gate counts it,
// because answering that exactly means reading and decoding the very file the
// change exists to stop reading. The gate therefore over-refuses, in a
// conversation that is already refusing every turn, with the sentence that says
// how out. It must never under-refuse.
func TestSessionHistoryCarriesImageCountsAnOversizedPictureItCannotDecode(t *testing.T) {
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatalf("open state: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	sess := state.NewSessionStore(db, "main")
	if err := sess.Ensure(ctx, "s1", "s1"); err != nil {
		t.Fatalf("ensure session: %v", err)
	}
	r := &Runner{Deps: &Deps{SessionStore: sess}, FileResolver: PathResolver{}}
	textOnly := withSessionModel("deepseek", "deepseek-v4-pro")

	// A real png header, then nothing but zeroes past the decode ceiling. The
	// file is sparse, so this costs an inode and not 48 MiB of disk.
	huge := filepath.Join(t.TempDir(), "huge.png")
	head, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+/p9sAAAAASUVORK5CYII=")
	if err != nil {
		t.Fatalf("decode png: %v", err)
	}
	f, err := os.Create(huge)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := f.Write(head); err != nil {
		t.Fatalf("write header: %v", err)
	}
	if err := f.Truncate(llm.MaxImageDecodeBytes + 1); err != nil {
		t.Fatalf("truncate: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	text := "look at this"
	parts := state.MessagePartsJSON(llm.UserMessage(llm.Text(text)), text)
	parts = state.AppendRawPartJSON(parts, state.FileReferencePartJSON(huge, "huge.png", "image/png"))
	if _, err := sess.AppendStructuredMessage(ctx, "s1", "user", text, "", parts, "", "", "", "", state.MessageExecTiming{}); err != nil {
		t.Fatalf("append user row: %v", err)
	}

	if !sessionHistoryCarriesImage(textOnly, r, "s1") {
		t.Fatal("an oversized picture is counted: the gate reads the header, not the ladder's verdict")
	}
	if err := ImageTurnRefusal(textOnly, r, "s1", false); err == nil {
		t.Fatal("and so the turn is refused, which is the over-refusal this trade accepts")
	}
}
```
<!-- END EDIT -->

**Verify**：下面代码块自身退出码 **0** 才代表「预期红」已确认（测试本身的 `go test` 返回 1 由块内 `rc=0; ... || rc=$?` 捕获并断言）。它先用 `-list` 证明精确选中 1 个目标测试，再断言行为失败而非编译失败或 panic，且全工作区只有 `image_input_test.go` 被修改。

```bash
# plan483: s1-oversized-red
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export GOPROXY=off
export GOFLAGS=
tag=$(basename "$PWD")
tmpd=$(mktemp -d "/private/tmp/fb483-$tag-s1work.XXXXXX")
trap 'rm -rf "$tmpd"' 0
mkdir -p "$tmpd/home" "$tmpd/gotmp"
export FOREBRAIN_HOME="$tmpd/home"
export GOTMPDIR="$tmpd/gotmp"

gf=$(gofmt -l pkg/run/image_input.go pkg/run/image_input_test.go)
[ -z "$gf" ] || { echo "S1_GOFMT_FAIL: $gf"; exit 1; }

go test -tags fts5 ./pkg/run -list '^TestSessionHistoryCarriesImageCountsAnOversizedPictureItCannotDecode$' -count=1 > "$tmpd/list.log" 2>&1 || { cat "$tmpd/list.log"; echo "LIST_CMD_FAIL"; exit 1; }
awk '/^Test[A-Za-z0-9_]+$/{print}' "$tmpd/list.log" > "$tmpd/selected"
[ "$(wc -l < "$tmpd/selected" | tr -d ' ')" = "1" ] || { cat "$tmpd/list.log"; echo "S1_LIST_COUNT_BAD see STOP #5"; exit 1; }
grep -qx 'TestSessionHistoryCarriesImageCountsAnOversizedPictureItCannotDecode' "$tmpd/selected" || { echo "S1_LIST_NAME_BAD see STOP #5"; exit 1; }

log="$tmpd/red.log"
rc=0
go test -tags fts5 ./pkg/run -run '^TestSessionHistoryCarriesImageCountsAnOversizedPictureItCannotDecode$' -count=1 -v > "$log" 2>&1 || rc=$?
top_pass=$(grep -c '^--- PASS:' "$log" || true)
top_fail=$(grep -c '^--- FAIL:' "$log" || true)
build_failed=$(grep -c 'build failed' "$log" || true)
panics=$(grep -c 'panic:' "$log" || true)
top_run=$(grep -Ec '^=== RUN   Test[A-Za-z0-9_]*$' "$log" || true)
sub_pass=$(grep -cE '^[[:space:]]+--- PASS:' "$log" || true)
msgn=$(grep -Fc "an oversized picture is counted: the gate reads the header, not the ladder's verdict" "$log" || true)

status=$(git status --porcelain)
if [ "$rc" != "1" ] || [ "$top_pass" != "0" ] || [ "$top_fail" != "1" ] || [ "$build_failed" != "0" ] || [ "$panics" != "0" ] || [ "$top_run" != "1" ] || [ "$sub_pass" != "0" ] || [ "$msgn" != "1" ] || [ "$status" != " M pkg/run/image_input_test.go" ] || ! git diff --cached --quiet; then
  cat "$log"
  echo "S1_RED_BAD rc=$rc top_pass=$top_pass top_fail=$top_fail build_failed=$build_failed panic=$panics top_run=$top_run msg=$msgn status=[$status] see STOP #5"
  exit 1
fi
echo "S1_RED_OK rc=$rc top_pass=$top_pass top_fail=$top_fail build_failed=$build_failed panic=$panics top_run=$top_run msg=$msgn changed_files=1"
```

期望精确 marker 行：`S1_RED_OK rc=1 top_pass=0 top_fail=1 build_failed=0 panic=0 top_run=1 msg=1 changed_files=1`。若出现 `S1_RED_BAD`（例如 BASE 上返回 true 导致 PASS、或 `build failed`>0、或失败文案不同），触发 **STOP #5**，不要把测试删掉或注释掉强行往下走。

### Step 2 — 一次 group 落生产实现，超上限测试转绿（group `s2-impl`）

本 group `s2-impl` 含 **2 个 `EDIT`**，都在 `pkg/run/image_input.go`，按下面文档顺序用普通文件编辑工具依次应用（每次确认 `Find` `strings.Count == 1`）：

1. `s2-imports`：替换 import 块，加 `"os"` 与 `pkg/state`（保持 stdlib / 模块包两组）。
2. `s2-gate-helpers`：整段替换 `sessionHistoryCarriesImage` 旧 doc 与函数，写入新 `sessionHistoryCarriesImage`（内联 `Parts` 扫描在 role guard **之前**）、`imageSniffBytes = 512`、`readFileHead`、`historyRefCarriesAnImage`。所有注释都已避开 `entry.Message.Parts` 与 `rehydrateImageReferences` 字面量，并避开函数内三个顺序锚模式。

两个 `EDIT` 同属一个 group，应用完即编译完整；不要跨 group 拆开只应用一半。

<!-- BEGIN EDIT id=s2-imports path=pkg/run/image_input.go group=s2-impl -->
Find:
```go
import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)
```
Replace with:
```go
import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)
```
<!-- END EDIT -->

<!-- BEGIN EDIT id=s2-gate-helpers path=pkg/run/image_input.go group=s2-impl -->
Find:
```go
// sessionHistoryCarriesImage reports whether the next request of the session
// would replay an image: its history is rebuilt exactly as the request builds
// it (transcriptSession.history) and searched for image parts.
func sessionHistoryCarriesImage(ctx context.Context, r *Runner, sessionID string) bool {
	sid := strings.TrimSpace(sessionID)
	if r == nil || r.Deps == nil || r.SessionStore == nil || sid == "" {
		return false
	}
	entries, err := r.SessionStore.ListTranscriptMessagesWithRefs(ctx, sid, 5000)
	if err != nil {
		return false
	}
	for _, msg := range rehydrateImageReferences(ctx, r.FileResolver, entries, NativeMediaKinds(ctx, r, sid), r.pageCount()) {
		for _, part := range msg.Parts {
			if part.Type == llm.ContentTypeImageBase64 || part.Type == llm.ContentTypeImageURL {
				return true
			}
		}
	}
	return false
}
```
Replace with:
```go
// sessionHistoryCarriesImage reports whether the next request of the session
// would replay an image. It reads the stored references and at most the head
// of each file they name — never the pictures themselves: the question is
// whether a request would carry one, and rehydrating to answer it decoded,
// downscaled and base64-encoded every image in the conversation on every
// turn that asked. transcriptCarriesFileReference is the same rule for the
// non-image half. An image stored inline in parts_json is answered from the
// parsed parts, not from a reference — there is no reference.
func sessionHistoryCarriesImage(ctx context.Context, r *Runner, sessionID string) bool {
	sid := strings.TrimSpace(sessionID)
	if r == nil || r.Deps == nil || r.SessionStore == nil || sid == "" {
		return false
	}
	entries, err := r.SessionStore.ListTranscriptMessagesWithRefs(ctx, sid, 5000)
	if err != nil {
		return false
	}
	media := NativeMediaKinds(ctx, r, sid)
	for _, entry := range entries {
		// An image stored inline in parts_json replays as-is on rows whose parsed
		// parts keep image parts (ParseMessageParts image case,
		// pkg/state/message_parts.go:563-576; assistant parts kept by
		// llm.AssistantMessage, message_parts.go:396-402 and llm.go:489-491;
		// system rows are already flattened to text at message_parts.go:413-414).
		// The old gate scanned rebuilt parts on every row, so this inline scan
		// runs BEFORE the reference-only role filter below: skipping it for
		// assistant rows would under-refuse inline images there. /migrate writes
		// inline blocks (pkg/migrate/parse.go:445/:449, codex_parse.go:432,
		// workbuddy_parse.go:263, zcode_parse.go:583/:604) and so does
		// contentBlocksJSON when SourcePath is empty (pkg/state/usage.go:191),
		// and always for URL parts (usage.go:145). Inline blocks have no
		// file_reference for the loop below to see.
		for _, part := range entry.Message.Parts {
			if part.Type == llm.ContentTypeImageBase64 || part.Type == llm.ContentTypeImageURL {
				return true
			}
		}
		// References only rehydrate into parts on user and tool rows
		// (rehydrateMessageFileMedia's guard, transcript.go:447), so a reference
		// on an assistant or system row never becomes a part.
		if entry.Message.Role != llm.RoleUser && entry.Message.Role != llm.RoleTool {
			continue
		}
		for _, ref := range entry.FileRefs {
			if historyRefCarriesAnImage(ctx, r.FileResolver, ref, media) {
				return true
			}
		}
	}
	return false
}

// imageSniffBytes is what llm.ImageMIMEType and llm.NativeMediaMIMEType each
// look at. Both sniffs are documented authoritative on the head alone, so the
// gate never reads past it: it is asking whether a request would carry a
// picture, not building the picture.
const imageSniffBytes = 512

// readFileHead opens path and returns its first n bytes. ok is false when the
// file cannot be opened at all — the same fact that makes
// rehydrateMessageFileMedia substitute an unsendable note, and the one the
// gate's "a stored image whose file is gone is not counted" rule rests on.
func readFileHead(path string, n int) ([]byte, bool) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	head := make([]byte, n)
	read, _ := f.Read(head)
	return head[:read], true
}

// historyRefCarriesAnImage answers, from a stored reference alone, whether
// rehydrateMessageFileMedia would put an image part where that reference's
// placeholder sits. It mirrors the rehydrator's branch order —
// transcript.go:446-542 — and reads at most the first 512 bytes of the file,
// because both MIME sniffs are authoritative on the head.
//
// Where it is coarser than the rehydrator it errs one way only — over-counting
// (false positive), never under-counting: it does not run the encoding ladder
// (so a header-valid image over llm.MaxImageDecodeBytes, an over-budget or
// oversized webp, an image over the pixel ceiling, or bytes corrupt past the
// header are counted where the rehydrator substitutes an
// llm.UnsendableImageNote), it does not re-check placeholder presence, and on
// tool rows it sniffs bytes where the rehydrator feeds a stored non-four
// image/* MIME straight to ImagePartWithin. All three disagreements refuse a
// turn in a conversation that is already refusing, with the sentence that
// says how out; under-counting would send pixels to a model that cannot take
// them and pay a provider 400. An empty ImageMIMEType on the 512-byte head is
// decisive the safe way: llm.ImageFile names no type then (llm.go:228-231) and
// ImagePartWithin either refuses the stored MIME or fails decode
// (image_scale.go:94-145), so an empty sniff never hides a real image part.
func historyRefCarriesAnImage(ctx context.Context, resolver FileReferenceResolver, ref state.FileRefInfo, media llm.NativeMediaKinds) bool {
	mime := strings.TrimSpace(ref.MIMEType)
	if mime != "" && !strings.HasPrefix(mime, "image/") {
		// A PDF, an audio clip or a video replays as a file part when the
		// model takes that kind, and as the placeholder it has always been
		// otherwise. Neither is an image (transcript.go:459-468).
		return false
	}
	if resolver == nil {
		return false
	}
	absPath, ok := resolver.ResolveFilePath(ctx, ref.FileID)
	if !ok {
		// An unresolved reference keeps its placeholder (transcript.go:475-479).
		return false
	}
	head, ok := readFileHead(absPath, imageSniffBytes)
	if !ok {
		return false
	}
	if mime == "" && media.Any() {
		// An untyped reference is asked which of the two it is, native media
		// first, exactly as the rehydrator asks it (transcript.go:469 and
		// :604-608).
		if kind := llm.NativeMediaKindOfMIME(llm.NativeMediaMIMEType(absPath, head)); media.Has(kind) {
			return false
		}
	}
	// llm.ImageFile names no type for bytes that are not one of the four
	// formats it sends, and llm.ImagePartWithin refuses the same four's
	// complement — so an empty sniff here is the rehydrator's own "not an
	// image part" (llm.go:229-231, image_scale.go:94-103).
	return llm.ImageMIMEType(absPath, head) != ""
}
```
<!-- END EDIT -->

**Verify**：同时验证 gofmt、全文件字面计数、`sessionHistoryCarriesImage` 内 awk 截取的 3 行精确顺序、`-list` 选测计数与超上限测试转绿。awk 与 grep 的顺序块在 `awk` 函数范围内匹配 `range entry\.Message\.Parts`、`entry\.Message\.Role != llm\.RoleUser`、`range entry\.FileRefs`，输出恰好 3 行，行号严格递增，且第 1/2/3 行分别就是这三个模式（脚本逐行断言内容，不只看行号递增）。

```bash
# plan483: s2-impl-green
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export GOPROXY=off
export GOFLAGS=
tag=$(basename "$PWD")
tmpd=$(mktemp -d "/private/tmp/fb483-$tag-s2work.XXXXXX")
trap 'rm -rf "$tmpd"' 0
mkdir -p "$tmpd/home" "$tmpd/gotmp"
export FOREBRAIN_HOME="$tmpd/home"
export GOTMPDIR="$tmpd/gotmp"

gf=$(gofmt -l pkg/run/image_input.go pkg/run/image_input_test.go)
[ -z "$gf" ] || { echo "S2_GOFMT_FAIL: $gf see STOP #6"; exit 1; }

cnt_fixed() {
  c=$(grep -cF "$1" "$2" || true)
  [ "$c" = "$3" ] || { echo "STATIC_COUNT_FAIL file=$2 got=$c want=$3 text=$1 see STOP #6"; exit 1; }
}
cnt_fixed 'const imageSniffBytes = 512' pkg/run/image_input.go 1
cnt_fixed 'func readFileHead(path string, n int) ([]byte, bool)' pkg/run/image_input.go 1
cnt_fixed 'func historyRefCarriesAnImage(' pkg/run/image_input.go 1
cnt_fixed 'func sessionHistoryCarriesImage(' pkg/run/image_input.go 1
cnt_fixed 'rehydrateImageReferences' pkg/run/image_input.go 0
cnt_fixed 'rehydrateImageReferences' pkg/run/transcript.go 3
cnt_fixed 'r.pageCount()' pkg/run/image_input.go 0
cnt_fixed 'ListTranscriptMessagesWithRefs(ctx, sid, 5000)' pkg/run/image_input.go 1
cnt_fixed 'entry.Message.Parts' pkg/run/image_input.go 1
cnt_fixed 'if r == nil || r.Deps == nil || r.SessionStore == nil || sid == ""' pkg/run/image_input.go 1

ord="$tmpd/order.txt"
awk '/^func sessionHistoryCarriesImage\(/,/^}$/' pkg/run/image_input.go | grep -nE 'range entry\.Message\.Parts|entry\.Message\.Role != llm\.RoleUser|range entry\.FileRefs' > "$ord" || { echo "AWK_ORDER_GREP_FAIL see STOP #6"; exit 1; }
nlines=$(wc -l < "$ord" | tr -d ' ')
[ "$nlines" = "3" ] || { echo "AWK_ORDER_COUNT_BAD got=$nlines want=3 see STOP #6"; exit 1; }
l1=$(sed -n '1p' "$ord" | cut -d: -f1)
l2=$(sed -n '2p' "$ord" | cut -d: -f1)
l3=$(sed -n '3p' "$ord" | cut -d: -f1)
if [ "$l1" -lt "$l2" ] && [ "$l2" -lt "$l3" ]; then :; else echo "AWK_ORDER_NUM_BAD $l1 $l2 $l3 see STOP #6"; exit 1; fi
sed -n '1p' "$ord" | grep -qF 'range entry.Message.Parts' || { echo "AWK_ORDER_LINE1_BAD see STOP #6"; exit 1; }
sed -n '2p' "$ord" | grep -qF 'entry.Message.Role != llm.RoleUser' || { echo "AWK_ORDER_LINE2_BAD see STOP #6"; exit 1; }
sed -n '3p' "$ord" | grep -qF 'range entry.FileRefs' || { echo "AWK_ORDER_LINE3_BAD see STOP #6"; exit 1; }
cat "$ord"
echo "S2_STATIC_OK parts_literal=1 awk_lines=3 rehydrate_gate=0 rehydrate_transcript=3 list_with_refs=1"

go test -tags fts5 ./pkg/run -list '^TestSessionHistoryCarriesImageCountsAnOversizedPictureItCannotDecode$' -count=1 > "$tmpd/lo.log" 2>&1 || { cat "$tmpd/lo.log"; echo "LIST_CMD_FAIL"; exit 1; }
awk '/^Test[A-Za-z0-9_]+$/{print}' "$tmpd/lo.log" > "$tmpd/lo.names"
[ "$(wc -l < "$tmpd/lo.names" | tr -d ' ')" = "1" ] || { cat "$tmpd/lo.log"; echo "S2_LIST_OVERSIZED_BAD see STOP #6"; exit 1; }

go test -tags fts5 ./pkg/run -list '^TestSessionHistoryCarriesImage' -count=1 > "$tmpd/lsh.log" 2>&1 || { cat "$tmpd/lsh.log"; echo "LIST_CMD_FAIL"; exit 1; }
awk '/^Test[A-Za-z0-9_]+$/{print}' "$tmpd/lsh.log" > "$tmpd/lsh.names"
[ "$(wc -l < "$tmpd/lsh.names" | tr -d ' ')" = "1" ] || { cat "$tmpd/lsh.log"; echo "S2_LIST_SESSION_HISTORY_BAD see STOP #6"; exit 1; }

log="$tmpd/oversized.log"
rc=0
go test -tags fts5 ./pkg/run -run '^TestSessionHistoryCarriesImageCountsAnOversizedPictureItCannotDecode$' -count=1 -v > "$log" 2>&1 || rc=$?
pass=$(grep -c '^--- PASS:' "$log" || true)
fail=$(grep -c '^--- FAIL:' "$log" || true)
top_run=$(grep -Ec '^=== RUN   Test[A-Za-z0-9_]*$' "$log" || true)
all_pass=$(grep -c -- '--- PASS:' "$log" || true)
if [ "$rc" != "0" ] || [ "$pass" != "1" ] || [ "$fail" != "0" ] || [ "$top_run" != "1" ] || [ "$all_pass" != "1" ]; then
  cat "$log"
  echo "S2_GREEN_BAD exit=$rc pass=$pass fail=$fail see STOP #6"
  exit 1
fi
status=$(git status --porcelain)
expected_status=$(printf ' M pkg/run/image_input.go\n M pkg/run/image_input_test.go')
[ "$status" = "$expected_status" ] || { printf '%s\n' "$status"; echo "S2_STATUS_BAD see STOP #6"; exit 1; }
echo "S2_GREEN exit=0 pass=1 fail=0 top_run=1 list_oversized=1 list_session_history=1"
```

期望依次看到 `S2_STATIC_OK parts_literal=1 awk_lines=3 rehydrate_gate=0 rehydrate_transcript=3 list_with_refs=1` 与 `S2_GREEN exit=0 pass=1 fail=0 top_run=1 list_oversized=1 list_session_history=1`，代码块退出码 0。失败按 **STOP #6** 处理，不要改测试期望。

### Step 3 — 加入表格测试与两个内联测试，新测试 + B20 全绿（group `s3-remaining-tests`）

本 group `s3-remaining-tests` 只有 **1 个 `EDIT`**（`pkg/run/image_input_test.go`）：在既有最后一个测试 `TestImageRefusalRecorderRecordsTheSubagentsOwnModel` 末尾之后插入下面三个测试函数（`Find` 用基线原文件末 4 行——在 pristine BASE 文件上计数为 1，在 Step 1 已插入超上限测试之后计数仍为 1；新函数落在超上限测试之前，Go 函数顺序不影响编译或测试选择）：

- `TestHistoryRefCarriesAnImageJudgesAReferenceWithoutDecodingIt`：9 行表格、9 个不同子测试名。其中 `pdf := write("doc.pdf", []byte("%PDF-1.4\n%\xe2\xe3\xcf\xd3\n"))` 写真实 `%PDF-` 头字节，第 7 行 `an untyped reference is asked native media first` 用 `FileID: pdf, Label: "doc.pdf"` 让 native 嗅探真正读到 PDF 头（而不是拿文本文件冒充 PDF）；该行 `want: false` 与重放 native 文件 part 一致（此 bool 上 PDF 的 `ImageMIMEType` 也为空，native 早退对最终 bool 冗余是已知事实，本行确保走到 PDF 头分支且不产图片）。
- `TestSessionHistoryCarriesImageCountsAnInlineImagePart`：user 行内联 base64 图片（`SourcePath` 空，无 `file_reference`）被数到且 `ImageTurnRefusal` 拒绝。
- `TestSessionHistoryCarriesImageCountsAnInlineImageOnAnAssistantRow`：assistant 行内联 base64 图片同样被数到并拒绝，专门钉住「内联扫描在 role guard 之前」。把 role guard 移到内联扫描前时这个测试会变红（见 Maintenance 的 advisor-only mutation 说明）。

表格与内联测试在旧 BASE 生产代码上本来也会 PASS（它们钉的是回归面），所以**不**把它们混进 Step 1 的 pre-fix 红跑——Step 1 红门保持干净单一。本步全部使用 `image_input_test.go` 既有 import，import 块零改动。

<!-- BEGIN EDIT id=s3-more-tests-add path=pkg/run/image_input_test.go group=s3-remaining-tests -->
Find:
```go
	if _, ok, err := store.MediaRefusal(ctx, sid, "openai", "gpt-main", "image"); err != nil || ok {
		t.Fatalf("the conversation's model was recorded as refusing: ok=%v err=%v", ok, err)
	}
}
```
Replace with:
```go
	if _, ok, err := store.MediaRefusal(ctx, sid, "openai", "gpt-main", "image"); err != nil || ok {
		t.Fatalf("the conversation's model was recorded as refusing: ok=%v err=%v", ok, err)
	}
}

// TestHistoryRefCarriesAnImageJudgesAReferenceWithoutDecodingIt walks the
// reference-level predicate branch by branch against the decisions
// rehydrateMessageFileMedia makes (transcript.go:446-542). Every row here is a
// row the two must agree on; the deliberate over-count disagreements are
// pinned by TestSessionHistoryCarriesImageCountsAnOversizedPictureItCannotDecode.
func TestHistoryRefCarriesAnImageJudgesAReferenceWithoutDecodingIt(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()

	// A real 1x1 png, the same bytes the turn-gate test uses.
	pngBytes, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+/p9sAAAAASUVORK5CYII=")
	if err != nil {
		t.Fatalf("decode png: %v", err)
	}
	write := func(name string, data []byte) string {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, data, 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
		return p
	}
	png := write("real.png", pngBytes)
	text := write("notes.txt", []byte("this is not a picture at all"))
	textPNG := write("fake.png", []byte("this is not a picture at all"))
	pdf := write("doc.pdf", []byte("%PDF-1.4\n%\xe2\xe3\xcf\xd3\n"))
	gone := filepath.Join(dir, "deleted.png")

	allMedia := llm.NativeMediaKinds{PDF: true, Audio: true, Video: true}
	noMedia := llm.NativeMediaKinds{}

	tests := []struct {
		name     string
		ref      state.FileRefInfo
		resolver FileReferenceResolver
		media    llm.NativeMediaKinds
		want     bool
	}{
		{
			name:     "a stored png whose file is there",
			ref:      state.FileRefInfo{FileID: png, Label: "real.png", MIMEType: "image/png"},
			resolver: PathResolver{},
			media:    noMedia,
			want:     true,
		},
		{
			name:     "a stored png whose file is gone",
			ref:      state.FileRefInfo{FileID: gone, Label: "deleted.png", MIMEType: "image/png"},
			resolver: PathResolver{},
			media:    noMedia,
			want:     false,
		},
		{
			name:     "a stored image mime over bytes that are text",
			ref:      state.FileRefInfo{FileID: textPNG, Label: "fake.png", MIMEType: "image/png"},
			resolver: PathResolver{},
			media:    noMedia,
			want:     false,
		},
		{
			name:     "a mime that is not one of the four an image part can carry",
			ref:      state.FileRefInfo{FileID: text, Label: "notes.txt", MIMEType: "image/tiff"},
			resolver: PathResolver{},
			media:    noMedia,
			want:     false,
		},
		{
			name:     "a pdf reference is a file part, never an image",
			ref:      state.FileRefInfo{FileID: text, Label: "notes.txt", MIMEType: "application/pdf"},
			resolver: PathResolver{},
			media:    allMedia,
			want:     false,
		},
		{
			name:     "an untyped reference over png bytes is a picture",
			ref:      state.FileRefInfo{FileID: png, Label: "real.png"},
			resolver: PathResolver{},
			media:    noMedia,
			want:     true,
		},
		{
			name:     "an untyped reference is asked native media first",
			ref:      state.FileRefInfo{FileID: pdf, Label: "doc.pdf"},
			resolver: PathResolver{},
			media:    allMedia,
			want:     false,
		},
		{
			name:     "a reference no resolver can name",
			ref:      state.FileRefInfo{FileID: "relative/not-absolute.png", Label: "x", MIMEType: "image/png"},
			resolver: PathResolver{},
			media:    noMedia,
			want:     false,
		},
		{
			name:     "no resolver at all",
			ref:      state.FileRefInfo{FileID: png, Label: "real.png", MIMEType: "image/png"},
			resolver: nil,
			media:    noMedia,
			want:     false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := historyRefCarriesAnImage(ctx, tc.resolver, tc.ref, tc.media); got != tc.want {
				t.Fatalf("historyRefCarriesAnImage(%+v) = %v, want %v", tc.ref, got, tc.want)
			}
		})
	}
}

// TestSessionHistoryCarriesImageCountsAnInlineImagePart pins the half of the
// gate that has no reference to read: an image stored inline in parts_json
// (what /migrate writes, and what any part with no source path writes) is
// replayed as-is, so the gate must count it without opening any file.
func TestSessionHistoryCarriesImageCountsAnInlineImagePart(t *testing.T) {
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatalf("open state: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	sess := state.NewSessionStore(db, "main")
	if err := sess.Ensure(ctx, "s1", "s1"); err != nil {
		t.Fatalf("ensure session: %v", err)
	}
	r := &Runner{Deps: &Deps{SessionStore: sess}, FileResolver: PathResolver{}}
	textOnly := withSessionModel("deepseek", "deepseek-v4-pro")

	png, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+/p9sAAAAASUVORK5CYII=")
	if err != nil {
		t.Fatalf("decode png: %v", err)
	}
	// SourcePath is empty, so MessagePartsJSON writes an inline image block and
	// no file_reference: entry.FileRefs comes back empty for this row.
	text := "look at this"
	parts := state.MessagePartsJSON(llm.UserMessage(
		llm.Text(text),
		llm.ImageBase64("image/png", base64.StdEncoding.EncodeToString(png)),
	), text)
	if _, err := sess.AppendStructuredMessage(ctx, "s1", "user", text, "", parts, "", "", "", "", state.MessageExecTiming{}); err != nil {
		t.Fatalf("append user row: %v", err)
	}

	if !sessionHistoryCarriesImage(textOnly, r, "s1") {
		t.Fatal("an inline image part is not counted: the gate only looked at file references")
	}
	if err := ImageTurnRefusal(textOnly, r, "s1", false); err == nil {
		t.Fatal("a turn replaying an inline image must be refused on a text-only model")
	}
}

// TestSessionHistoryCarriesImageCountsAnInlineImageOnAnAssistantRow pins that the
// inline-parts scan is not skipped by the file-reference role filter: ParseMessage
// keeps inline image parts on assistant rows and rehydration leaves them in place,
// so the old gate counted them and the new gate must too.
func TestSessionHistoryCarriesImageCountsAnInlineImageOnAnAssistantRow(t *testing.T) {
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatalf("open state: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	sess := state.NewSessionStore(db, "main")
	if err := sess.Ensure(ctx, "s1", "s1"); err != nil {
		t.Fatalf("ensure session: %v", err)
	}
	r := &Runner{Deps: &Deps{SessionStore: sess}, FileResolver: PathResolver{}}
	textOnly := withSessionModel("deepseek", "deepseek-v4-pro")

	png, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+/p9sAAAAASUVORK5CYII=")
	if err != nil {
		t.Fatalf("decode png: %v", err)
	}
	text := "assistant inline picture"
	parts := state.MessagePartsJSON(llm.AssistantMessage([]llm.ContentPart{
		llm.Text(text),
		llm.ImageBase64("image/png", base64.StdEncoding.EncodeToString(png)),
	}), text)
	if _, err := sess.AppendStructuredMessage(ctx, "s1", "assistant", text, "", parts, "", "", "", "", state.MessageExecTiming{}); err != nil {
		t.Fatalf("append assistant row: %v", err)
	}

	if !sessionHistoryCarriesImage(textOnly, r, "s1") {
		t.Fatal("an inline image part on an assistant row is not counted: role filter ran before the inline scan")
	}
	if err := ImageTurnRefusal(textOnly, r, "s1", false); err == nil {
		t.Fatal("a turn replaying an assistant-row inline image must be refused on a text-only model")
	}
}
```
<!-- END EDIT -->

**Verify A（新测试自身的 `-list` 精确选择与 `-v` 计数）**：计数口径已按本机 Go 1.26 实跑核对——`--- PASS: ` 顶格行是父测试（`^--- PASS:`），子测试 PASS 行带 4 空格缩进（`^[[:space:]]+--- PASS:`）；而 `=== RUN` 在 Go 1.26 下父子都顶格，因此顶格运行数必须用 `'^=== RUN   Test[A-Za-z0-9_]*$'`（不带 `/`），子测试运行数用 `'^=== RUN   Test[A-Za-z0-9_]+/'`，绝不拿裸 `^=== RUN` 当顶层数。

```bash
# plan483: s3-new-tests-green
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export GOPROXY=off
export GOFLAGS=
tag=$(basename "$PWD")
tmpd=$(mktemp -d "/private/tmp/fb483-$tag-s3awork.XXXXXX")
trap 'rm -rf "$tmpd"' 0
mkdir -p "$tmpd/home" "$tmpd/gotmp"
export FOREBRAIN_HOME="$tmpd/home"
export GOTMPDIR="$tmpd/gotmp"

gf=$(gofmt -l pkg/run/image_input.go pkg/run/image_input_test.go)
[ -z "$gf" ] || { echo "S3_GOFMT_FAIL: $gf see STOP #7"; exit 1; }

sed -n '3,20p' pkg/run/image_input_test.go > "$tmpd/imp.act"
cat > "$tmpd/imp.exp" <<'EOF'
import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/state/dbx"
	toolpkg "github.com/forebrain-harness/forebrain-harness/pkg/tool"
)
EOF
diff -u "$tmpd/imp.exp" "$tmpd/imp.act" || { echo "S3_TEST_IMPORTS_CHANGED see STOP #7"; exit 1; }

for sig in \
  'func TestHistoryRefCarriesAnImageJudgesAReferenceWithoutDecodingIt(t *testing.T) {' \
  'func TestSessionHistoryCarriesImageCountsAnOversizedPictureItCannotDecode(t *testing.T) {' \
  'func TestSessionHistoryCarriesImageCountsAnInlineImagePart(t *testing.T) {' \
  'func TestSessionHistoryCarriesImageCountsAnInlineImageOnAnAssistantRow(t *testing.T) {'; do
  c=$(grep -cF "$sig" pkg/run/image_input_test.go || true)
  [ "$c" = "1" ] || { echo "S3_FUNC_COUNT_BAD got=$c sig=$sig see STOP #7"; exit 1; }
done

new4_re='^(TestHistoryRefCarriesAnImageJudgesAReferenceWithoutDecodingIt|TestSessionHistoryCarriesImageCountsAnOversizedPictureItCannotDecode|TestSessionHistoryCarriesImageCountsAnInlineImagePart|TestSessionHistoryCarriesImageCountsAnInlineImageOnAnAssistantRow)$'
go test -tags fts5 ./pkg/run -list "$new4_re" -count=1 > "$tmpd/l4.log" 2>&1 || { cat "$tmpd/l4.log"; echo "LIST_CMD_FAIL"; exit 1; }
awk '/^Test[A-Za-z0-9_]+$/{print}' "$tmpd/l4.log" > "$tmpd/l4.u"
LC_ALL=C sort "$tmpd/l4.u" > "$tmpd/l4.s"
printf '%s\n' TestSessionHistoryCarriesImageCountsAnInlineImageOnAnAssistantRow TestHistoryRefCarriesAnImageJudgesAReferenceWithoutDecodingIt TestSessionHistoryCarriesImageCountsAnInlineImagePart TestSessionHistoryCarriesImageCountsAnOversizedPictureItCannotDecode > "$tmpd/e4.u"
LC_ALL=C sort "$tmpd/e4.u" > "$tmpd/e4.s"
diff -u "$tmpd/e4.s" "$tmpd/l4.s" || { cat "$tmpd/l4.log"; echo "S3_LIST4_DIFF see STOP #7"; exit 1; }

go test -tags fts5 ./pkg/run -list '^TestSessionHistoryCarriesImage' -count=1 > "$tmpd/lsh.log" 2>&1 || { cat "$tmpd/lsh.log"; echo "LIST_CMD_FAIL"; exit 1; }
awk '/^Test[A-Za-z0-9_]+$/{print}' "$tmpd/lsh.log" > "$tmpd/lsh.u"
LC_ALL=C sort "$tmpd/lsh.u" > "$tmpd/lsh.s"
printf '%s\n' TestSessionHistoryCarriesImageCountsAnInlineImagePart TestSessionHistoryCarriesImageCountsAnOversizedPictureItCannotDecode TestSessionHistoryCarriesImageCountsAnInlineImageOnAnAssistantRow > "$tmpd/esh.u"
LC_ALL=C sort "$tmpd/esh.u" > "$tmpd/esh.s"
diff -u "$tmpd/esh.s" "$tmpd/lsh.s" || { cat "$tmpd/lsh.log"; echo "S3_LIST_SESSION_HISTORY_DIFF see STOP #7"; exit 1; }

echo "S3_LIST_NEW_OK list4=4 list_session_history=3 imports_changed=0"

# B23: table-only run — 1 parent PASS + 9 subtest PASS = 10 PASS lines.
log="$tmpd/table.log"
rc=0
go test -tags fts5 ./pkg/run -run '^TestHistoryRefCarriesAnImageJudgesAReferenceWithoutDecodingIt$' -count=1 -v > "$log" 2>&1 || rc=$?
top_pass=$(grep -c '^--- PASS:' "$log" || true)
sub_pass=$(grep -cE '^[[:space:]]+--- PASS:' "$log" || true)
all_pass=$(grep -c -- '--- PASS:' "$log" || true)
fail=$(grep -c '^--- FAIL:' "$log" || true)
top_run=$(grep -Ec '^=== RUN   Test[A-Za-z0-9_]*$' "$log" || true)
sub_run=$(grep -cE '^=== RUN   Test[A-Za-z0-9_]+/' "$log" || true)
if [ "$rc" != "0" ] || [ "$top_pass" != "1" ] || [ "$sub_pass" != "9" ] || [ "$all_pass" != "10" ] || [ "$fail" != "0" ] || [ "$top_run" != "1" ] || [ "$sub_run" != "9" ]; then
  cat "$log"
  echo "S3_TABLE_BAD exit=$rc see STOP #7"
  exit 1
fi
echo "S3_TABLE_OK exit=0 top_pass=1 sub_pass=9 all_pass_lines=10 fail=0 top_run=1 sub_run=9"

# All three TestSessionHistoryCarriesImage* tests together.
log="$tmpd/sh3.log"
rc=0
go test -tags fts5 ./pkg/run -run '^TestSessionHistoryCarriesImage' -count=1 -v > "$log" 2>&1 || rc=$?
pass=$(grep -c '^--- PASS:' "$log" || true)
fail=$(grep -c '^--- FAIL:' "$log" || true)
all_pass=$(grep -c -- '--- PASS:' "$log" || true)
top_run=$(grep -Ec '^=== RUN   Test[A-Za-z0-9_]*$' "$log" || true)
if [ "$rc" != "0" ] || [ "$pass" != "3" ] || [ "$fail" != "0" ] || [ "$all_pass" != "3" ] || [ "$top_run" != "3" ]; then
  cat "$log"
  echo "S3_SESSION_HISTORY_BAD exit=$rc see STOP #7"
  exit 1
fi
echo "S3_SESSION_HISTORY_GREEN exit=0 list=3 pass=3 fail=0 top_run=3"

# B26: the two inline tests exactly.
go test -tags fts5 ./pkg/run -list '^TestSessionHistoryCarriesImageCountsAnInlineImage' -count=1 > "$tmpd/li.log" 2>&1 || { cat "$tmpd/li.log"; echo "LIST_CMD_FAIL"; exit 1; }
awk '/^Test[A-Za-z0-9_]+$/{print}' "$tmpd/li.log" > "$tmpd/li.u"
LC_ALL=C sort "$tmpd/li.u" > "$tmpd/li.s"
printf '%s\n' TestSessionHistoryCarriesImageCountsAnInlineImagePart TestSessionHistoryCarriesImageCountsAnInlineImageOnAnAssistantRow > "$tmpd/ei.u"
LC_ALL=C sort "$tmpd/ei.u" > "$tmpd/ei.s"
diff -u "$tmpd/ei.s" "$tmpd/li.s" || { cat "$tmpd/li.log"; echo "S3_INLINE_LIST_DIFF see STOP #7"; exit 1; }
log="$tmpd/inline.log"
rc=0
go test -tags fts5 ./pkg/run -run '^TestSessionHistoryCarriesImageCountsAnInlineImage' -count=1 -v > "$log" 2>&1 || rc=$?
pass=$(grep -c '^--- PASS:' "$log" || true)
fail=$(grep -c '^--- FAIL:' "$log" || true)
top_run=$(grep -Ec '^=== RUN   Test[A-Za-z0-9_]*$' "$log" || true)
all_pass=$(grep -c -- '--- PASS:' "$log" || true)
if [ "$rc" != "0" ] || [ "$pass" != "2" ] || [ "$fail" != "0" ] || [ "$top_run" != "2" ] || [ "$all_pass" != "2" ]; then
  cat "$log"
  echo "S3_INLINE_BAD exit=$rc pass=$pass fail=$fail see STOP #7"
  exit 1
fi
echo "S3_INLINE_OK exit=0 list=2 pass=2 fail=0 top_run=2"
```

期望依次打印 `S3_LIST_NEW_OK list4=4 list_session_history=3 imports_changed=0`、`S3_TABLE_OK exit=0 top_pass=1 sub_pass=9 all_pass_lines=10 fail=0 top_run=1 sub_run=9`、`S3_SESSION_HISTORY_GREEN exit=0 list=3 pass=3 fail=0 top_run=3`、`S3_INLINE_OK exit=0 list=2 pass=2 fail=0 top_run=2`。

**Verify B（B20 既有门禁 11 个 + 与全部新测试合并跑）**：B20 正则原样用 `'^(TestImageTurnRefusal|TestImageInputRefusal|TestImageRefusal)'`，已实测在 BASE `-list` 选中 11 个、`-v` 得 11 个顶格 PASS 且 0 子测试。合并选择器在 RE2 裸 `|` 外用 `^(...)$` 整组锚定并给前三个前缀补 `.*`，精确选中 `11 + 4 = 15` 个顶层测试（其中 9 个子测试来自表格，因此顶格 PASS 15、`--- PASS:` 总行数 24）。

```bash
# plan483: s3-b20-and-combined-green
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export GOPROXY=off
export GOFLAGS=
tag=$(basename "$PWD")
tmpd=$(mktemp -d "/private/tmp/fb483-$tag-s3bwork.XXXXXX")
trap 'rm -rf "$tmpd"' 0
mkdir -p "$tmpd/home" "$tmpd/gotmp"
export FOREBRAIN_HOME="$tmpd/home"
export GOTMPDIR="$tmpd/gotmp"

b20_re='^(TestImageTurnRefusal|TestImageInputRefusal|TestImageRefusal)'
go test -tags fts5 ./pkg/run -list "$b20_re" -count=1 > "$tmpd/b20l.log" 2>&1 || { cat "$tmpd/b20l.log"; echo "LIST_CMD_FAIL"; exit 1; }
awk '/^Test[A-Za-z0-9_]+$/{print}' "$tmpd/b20l.log" > "$tmpd/b20l.u"
LC_ALL=C sort "$tmpd/b20l.u" > "$tmpd/b20l.s"
[ "$(wc -l < "$tmpd/b20l.s" | tr -d ' ')" = "11" ] || { cat "$tmpd/b20l.log"; echo "B20_LIST_COUNT_BAD see STOP #7"; exit 1; }
grep -qx 'TestImageTurnRefusalCountsImagesAlreadyInTheConversation' "$tmpd/b20l.s" || { echo "B20_ANCHOR_TEST_MISSING see STOP #7"; exit 1; }
echo "B20_LIST_OK count=11"

log="$tmpd/b20.log"
rc=0
go test -tags fts5 ./pkg/run -run "$b20_re" -count=1 -v > "$log" 2>&1 || rc=$?
pass=$(grep -c '^--- PASS:' "$log" || true)
sub_pass=$(grep -cE '^[[:space:]]+--- PASS:' "$log" || true)
all_pass=$(grep -c -- '--- PASS:' "$log" || true)
fail=$(grep -c '^--- FAIL:' "$log" || true)
top_run=$(grep -Ec '^=== RUN   Test[A-Za-z0-9_]*$' "$log" || true)
nt=$(grep -c 'no tests to run' "$log" || true)
skip=$(grep -cE '^--- SKIP:' "$log" || true)
if [ "$rc" != "0" ] || [ "$pass" != "11" ] || [ "$sub_pass" != "0" ] || [ "$all_pass" != "11" ] || [ "$fail" != "0" ] || [ "$top_run" != "11" ] || [ "$nt" != "0" ] || [ "$skip" != "0" ]; then
  cat "$log"
  echo "S3_B20_BAD exit=$rc pass=$pass fail=$fail see STOP #7（先查 role guard 是否误挡 user 引用、readFileHead 是否在 os.Open 失败返回 false；禁止改测试迁就）"
  exit 1
fi
echo "S3_B20_OK list=11 exit=0 pass=11 sub_pass=0 fail=0 top_run=11"

all_re='^(TestImageTurnRefusal.*|TestImageInputRefusal.*|TestImageRefusal.*|TestHistoryRefCarriesAnImageJudgesAReferenceWithoutDecodingIt|TestSessionHistoryCarriesImageCountsAnOversizedPictureItCannotDecode|TestSessionHistoryCarriesImageCountsAnInlineImagePart|TestSessionHistoryCarriesImageCountsAnInlineImageOnAnAssistantRow)$'
go test -tags fts5 ./pkg/run -list "$all_re" -count=1 > "$tmpd/alll.log" 2>&1 || { cat "$tmpd/alll.log"; echo "LIST_CMD_FAIL"; exit 1; }
awk '/^Test[A-Za-z0-9_]+$/{print}' "$tmpd/alll.log" > "$tmpd/alll.u"
LC_ALL=C sort "$tmpd/alll.u" > "$tmpd/alll.s"
[ "$(wc -l < "$tmpd/alll.s" | tr -d ' ')" = "15" ] || { cat "$tmpd/alll.log"; echo "ALL_LIST_COUNT_BAD see STOP #7"; exit 1; }
comm -23 "$tmpd/b20l.s" "$tmpd/alll.s" > "$tmpd/missing_from_all"
[ ! -s "$tmpd/missing_from_all" ] || { cat "$tmpd/missing_from_all"; echo "ALL_RE_NOT_SUPERSET_OF_B20 see STOP #7"; exit 1; }

log="$tmpd/all.log"
rc=0
go test -tags fts5 ./pkg/run -run "$all_re" -count=1 -v > "$log" 2>&1 || rc=$?
pass=$(grep -c '^--- PASS:' "$log" || true)
sub_pass=$(grep -cE '^[[:space:]]+--- PASS:' "$log" || true)
all_pass=$(grep -c -- '--- PASS:' "$log" || true)
fail=$(grep -c '^--- FAIL:' "$log" || true)
top_run=$(grep -Ec '^=== RUN   Test[A-Za-z0-9_]*$' "$log" || true)
sub_run=$(grep -cE '^=== RUN   Test[A-Za-z0-9_]+/' "$log" || true)
skip=$(grep -cE '^--- SKIP:' "$log" || true)
if [ "$rc" != "0" ] || [ "$pass" != "15" ] || [ "$sub_pass" != "9" ] || [ "$all_pass" != "24" ] || [ "$fail" != "0" ] || [ "$top_run" != "15" ] || [ "$sub_run" != "9" ] || [ "$skip" != "0" ]; then
  cat "$log"
  echo "S3_COMBINED_BAD exit=$rc pass=$pass fail=$fail see STOP #7"
  exit 1
fi
echo "S3_COMBINED_OK list=15 exit=0 top_pass=15 sub_pass=9 all_pass_lines=24 fail=0 top_run=15 sub_run=9"
```

期望依次打印 `B20_LIST_OK count=11`、`S3_B20_OK list=11 exit=0 pass=11 sub_pass=0 fail=0 top_run=11`、`S3_COMBINED_OK list=15 exit=0 top_pass=15 sub_pass=9 all_pass_lines=24 fail=0 top_run=15 sub_run=9`。若 `TestImageTurnRefusalCountsImagesAlreadyInTheConversation` 挂掉，按 **STOP #7** 处理，绝不修改该测试。

### Step 4 — 提交前强制门禁（全部在提交前跑绿）

以下五类门禁都在未提交源码上运行：静态/gofmt/vet/消费者零 diff、架构全包、focused `-race`、改后完整 `pkg/run` SAME-SET。全部串行执行；完整 `pkg/run` 仍用 start + 短轮询两块，不要在后台 `pkg/run` 运行期间启动别的 Go 命令。

#### Step 4a — gofmt、静态锚、调用方 vet、消费者零 diff

先确认块内 `BASE=` 行已按顶部规则替换为你的开工 `START_BASE`（若与默认值不同）。

```bash
# plan483: precommit-static-vet
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export GOPROXY=off
export GOFLAGS=
tag=$(basename "$PWD")
tmpd=$(mktemp -d "/private/tmp/fb483-$tag-prevet.XXXXXX")
trap 'rm -rf "$tmpd"' 0
mkdir -p "$tmpd/home" "$tmpd/gotmp"
export FOREBRAIN_HOME="$tmpd/home"
export GOTMPDIR="$tmpd/gotmp"

gf=$(gofmt -l pkg/run/image_input.go pkg/run/image_input_test.go)
[ -z "$gf" ] || { echo "PRE_GOFMT_FAIL: $gf"; exit 1; }

cnt_fixed() {
  c=$(grep -cF "$1" "$2" || true)
  [ "$c" = "$3" ] || { echo "PRE_STATIC_COUNT_FAIL file=$2 got=$c want=$3 text=$1 see STOP #6"; exit 1; }
}
cnt_fixed 'const imageSniffBytes = 512' pkg/run/image_input.go 1
cnt_fixed 'func readFileHead(path string, n int) ([]byte, bool)' pkg/run/image_input.go 1
cnt_fixed 'func historyRefCarriesAnImage(' pkg/run/image_input.go 1
cnt_fixed 'func sessionHistoryCarriesImage(' pkg/run/image_input.go 1
cnt_fixed 'rehydrateImageReferences' pkg/run/image_input.go 0
cnt_fixed 'rehydrateImageReferences' pkg/run/transcript.go 3
cnt_fixed 'r.pageCount()' pkg/run/image_input.go 0
cnt_fixed 'ListTranscriptMessagesWithRefs(ctx, sid, 5000)' pkg/run/image_input.go 1
cnt_fixed 'entry.Message.Parts' pkg/run/image_input.go 1
cnt_fixed 'if r == nil || r.Deps == nil || r.SessionStore == nil || sid == ""' pkg/run/image_input.go 1

ord="$tmpd/order.txt"
awk '/^func sessionHistoryCarriesImage\(/,/^}$/' pkg/run/image_input.go | grep -nE 'range entry\.Message\.Parts|entry\.Message\.Role != llm\.RoleUser|range entry\.FileRefs' > "$ord" || { echo "PRE_AWK_GREP_FAIL see STOP #6"; exit 1; }
[ "$(wc -l < "$ord" | tr -d ' ')" = "3" ] || { echo "PRE_AWK_COUNT_BAD see STOP #6"; exit 1; }
l1=$(sed -n '1p' "$ord" | cut -d: -f1)
l2=$(sed -n '2p' "$ord" | cut -d: -f1)
l3=$(sed -n '3p' "$ord" | cut -d: -f1)
if [ "$l1" -lt "$l2" ] && [ "$l2" -lt "$l3" ]; then :; else echo "PRE_AWK_ORDER_BAD see STOP #6"; exit 1; fi
sed -n '1p' "$ord" | grep -qF 'range entry.Message.Parts' || { echo "PRE_AWK_1_BAD see STOP #6"; exit 1; }
sed -n '2p' "$ord" | grep -qF 'entry.Message.Role != llm.RoleUser' || { echo "PRE_AWK_2_BAD see STOP #6"; exit 1; }
sed -n '3p' "$ord" | grep -qF 'range entry.FileRefs' || { echo "PRE_AWK_3_BAD see STOP #6"; exit 1; }
echo "PRE_STATIC_OK parts_literal=1 awk_lines=3 rehydrate_gate=0 rehydrate_transcript=3 list_with_refs=1"

vrc=0
go vet -tags fts5 ./pkg/run ./pkg/gateway ./pkg/tui > "$tmpd/vet.log" 2>&1 || vrc=$?
if [ "$vrc" != "0" ]; then
  cat "$tmpd/vet.log"
  echo "PRE_VET_FAIL rc=$vrc see STOP #10"
  exit 1
fi
echo "VET_OK exit=0 packages=3"

BASE=dda7c965f7b75f12c9511ffa59ea377e15d71117
case "$BASE" in ""|*[!0123456789abcdef]*) echo "BASE_BAD_FORMAT value=$BASE"; exit 1 ;; esac
[ "${#BASE}" = "40" ] || { echo "BASE_BAD_LEN"; exit 1; }
[ "$(git rev-parse HEAD)" = "$BASE" ] || { echo "PRE_HEAD_NOT_BASE head=$(git rev-parse HEAD) base=$BASE see STOP #10"; exit 1; }
git diff "$BASE" -- pkg/run/transcript.go pkg/tui/chat_surface.go pkg/tui/chat_session.go pkg/gateway/server.go pkg/llm pkg/state > "$tmpd/consumers.diff"
[ ! -s "$tmpd/consumers.diff" ] || { cat "$tmpd/consumers.diff"; echo "PRE_CONSUMER_DIFF_NONEMPTY see STOP #10"; exit 1; }
status=$(git status --porcelain)
expected_status=$(printf ' M pkg/run/image_input.go\n M pkg/run/image_input_test.go')
[ "$status" = "$expected_status" ] || { printf '%s\n' "$status"; echo "PRE_STATUS_BAD see STOP #10"; exit 1; }
git diff --cached --quiet || { echo "PRE_STAGED_DIFF_NONEMPTY see STOP #10"; exit 1; }
echo "PRE_DIFF_OK base=$BASE consumers_unchanged=1 worktree_files=2"
```

期望依次看到 `PRE_STATIC_OK ...`、`VET_OK exit=0 packages=3`、`PRE_DIFF_OK base=<START_BASE> consumers_unchanged=1 worktree_files=2`，块退出码 0。本块已断言 `git rev-parse HEAD` 等于 `BASE`：若忘记把块内默认 `BASE=dda7c965...` 替换为开工 `START_BASE` 会直接打印 `PRE_HEAD_NOT_BASE ... see STOP #10` 并非零退出，不会假通过。

#### Step 4b — `pkg/architecture` 全包 `ok`（含 fan-out 与 web asset 门）

`pkg/gateway/dist` 已在 bootstrap 拷入主检出构建产物，所以 `TestWebBuildLoadsNoExternalAsset` 能真实检查。全包必须 `ok`、exit 0、无任何 `--- FAIL:`（`TestFanOutOnlyShrinks` 在全包里运行且额外显式单跑确认 PASS；`run` 的 fan-out 保持预算 `15` 不增不减到需要下调预算的程度——若因删 import 反而降到 14，`TestFanOutOnly` 棘轮会要求下调 `current`，本计划不删 `pkg/run` 其他文件所以实测保持 15）。

```bash
# plan483: precommit-arch
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export GOPROXY=off
export GOFLAGS=
tag=$(basename "$PWD")
tmpd=$(mktemp -d "/private/tmp/fb483-$tag-arch.XXXXXX")
trap 'rm -rf "$tmpd"' 0
mkdir -p "$tmpd/home" "$tmpd/gotmp"
export FOREBRAIN_HOME="$tmpd/home"
export GOTMPDIR="$tmpd/gotmp"

log="$tmpd/arch-full.log"
rc=0
go test -tags fts5 ./pkg/architecture -count=1 > "$log" 2>&1 || rc=$?
top_fail=$(grep -c '^--- FAIL:' "$log" || true)
any_fail=$(grep -c -- '--- FAIL:' "$log" || true)
build_failed=$(grep -c 'build failed' "$log" || true)
okline=$(grep -cE '^ok[[:space:]]' "$log" || true)
if [ "$rc" != "0" ] || [ "$top_fail" != "0" ] || [ "$any_fail" != "0" ] || [ "$build_failed" != "0" ] || [ "$okline" -lt 1 ]; then
  tail -80 "$log"
  echo "ARCH_FULL_FAIL rc=$rc top_fail=$top_fail see STOP #8"
  exit 1
fi

go test -tags fts5 ./pkg/architecture -list '^(TestFanOutOnlyShrinks|TestWebBuildLoadsNoExternalAsset)$' -count=1 > "$tmpd/al.log" 2>&1 || { cat "$tmpd/al.log"; echo "LIST_CMD_FAIL"; exit 1; }
awk '/^Test[A-Za-z0-9_]+$/{print}' "$tmpd/al.log" > "$tmpd/al.names"
[ "$(wc -l < "$tmpd/al.names" | tr -d ' ')" = "2" ] || { cat "$tmpd/al.log"; echo "ARCH_GUARD_LIST_BAD see STOP #8"; exit 1; }

log2="$tmpd/arch-guards.log"
rc2=0
go test -tags fts5 ./pkg/architecture -run '^(TestFanOutOnlyShrinks|TestWebBuildLoadsNoExternalAsset)$' -count=1 -v > "$log2" 2>&1 || rc2=$?
pass2=$(grep -c '^--- PASS:' "$log2" || true)
fail2=$(grep -c '^--- FAIL:' "$log2" || true)
if [ "$rc2" != "0" ] || [ "$pass2" != "2" ] || [ "$fail2" != "0" ]; then
  cat "$log2"
  echo "ARCH_GUARDS_FAIL rc=$rc2 pass=$pass2 see STOP #8"
  exit 1
fi
echo "ARCH_OK full_rc=0 full_fail_lines=0 fanout_web_pass=2"
```

期望输出精确 marker `ARCH_OK full_rc=0 full_fail_lines=0 fanout_web_pass=2`，块退出码 0。若 `TestFanOutOnlyShrinks` 报 fan-out 变化或 `TestImportsAreGroupedStdlibFirst` 报分组，按 **STOP #8** 停下检查 import 块。

#### Step 4c — focused `-race`（全部新测试 + B20 既有门禁）

`-race` 只跑这 15 个门禁相关顶层测试（不全包跑 `-race`，避免 5 个既有环境失败与长时间慢测干扰信号）。期望与 Step 3 合并跑相同的计数：`-list` 15 个、顶格 PASS 15、子测试 PASS 9、`--- PASS:` 总行 24、`fail=0`、`--- SKIP:` 为 0、包级 `ok` 行存在、`DATA RACE` 为 0。

```bash
# plan483: precommit-race
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export GOPROXY=off
export GOFLAGS=
tag=$(basename "$PWD")
tmpd=$(mktemp -d "/private/tmp/fb483-$tag-race.XXXXXX")
trap 'rm -rf "$tmpd"' 0
mkdir -p "$tmpd/home" "$tmpd/gotmp"
export FOREBRAIN_HOME="$tmpd/home"
export GOTMPDIR="$tmpd/gotmp"

all_re='^(TestImageTurnRefusal.*|TestImageInputRefusal.*|TestImageRefusal.*|TestHistoryRefCarriesAnImageJudgesAReferenceWithoutDecodingIt|TestSessionHistoryCarriesImageCountsAnOversizedPictureItCannotDecode|TestSessionHistoryCarriesImageCountsAnInlineImagePart|TestSessionHistoryCarriesImageCountsAnInlineImageOnAnAssistantRow)$'
go test -tags fts5 -race ./pkg/run -list "$all_re" -count=1 > "$tmpd/rl.log" 2>&1 || { cat "$tmpd/rl.log"; echo "LIST_CMD_FAIL"; exit 1; }
awk '/^Test[A-Za-z0-9_]+$/{print}' "$tmpd/rl.log" > "$tmpd/rl.names"
[ "$(wc -l < "$tmpd/rl.names" | tr -d ' ')" = "15" ] || { cat "$tmpd/rl.log"; echo "RACE_LIST_BAD see STOP #7"; exit 1; }

log="$tmpd/race.log"
rc=0
go test -tags fts5 -race ./pkg/run -run "$all_re" -count=1 -v > "$log" 2>&1 || rc=$?
pass=$(grep -c '^--- PASS:' "$log" || true)
sub_pass=$(grep -cE '^[[:space:]]+--- PASS:' "$log" || true)
all_pass=$(grep -c -- '--- PASS:' "$log" || true)
fail=$(grep -c '^--- FAIL:' "$log" || true)
data_race=$(grep -c 'DATA RACE' "$log" || true)
top_run=$(grep -Ec '^=== RUN   Test[A-Za-z0-9_]*$' "$log" || true)
okline=$(grep -cE '^ok[[:space:]]' "$log" || true)
skip=$(grep -cE '^--- SKIP:' "$log" || true)
if [ "$rc" != "0" ] || [ "$pass" != "15" ] || [ "$sub_pass" != "9" ] || [ "$all_pass" != "24" ] || [ "$fail" != "0" ] || [ "$data_race" != "0" ] || [ "$top_run" != "15" ] || [ "$okline" -lt 1 ] || [ "$skip" != "0" ]; then
  cat "$log"
  echo "RACE_FAIL exit=$rc pass=$pass fail=$fail data_race=$data_race see STOP #7"
  exit 1
fi
echo "RACE_OK list=15 exit=0 top_pass=15 sub_pass=9 all_pass_lines=24 fail=0 data_race=0"
```

期望精确 marker `RACE_OK list=15 exit=0 top_pass=15 sub_pass=9 all_pass_lines=24 fail=0 data_race=0`。

#### Step 4d — 改后完整 `pkg/run` 与 Step 0 基线严格 SAME-SET

先确认 Step 0 的 `.rc` 与 `.fails` 仍在，且当前工作区相对 HEAD 只有那两个 in-scope 文件被修改（未 staged）。然后跑 `after-run-start` 和独立短 shell 轮询 `after-run-poll`，直到看到 `AFTER_RUN_SAME_SET`。后台子 shell 在 `go test` 结束后先清理它私有的 `FOREBRAIN_HOME` / `GOTMPDIR` 目录，再原子 `mv` 写出 `.rc`，所以看到 `.rc` 就意味着日志已写完且临时目录已清。

```bash
# plan483: after-run-start
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export GOPROXY=off
export GOFLAGS=
tag=$(basename "$PWD")
base_rc="/private/tmp/fb483-$tag-base.rc"
base_fails="/private/tmp/fb483-$tag-base.fails"
[ -f "$base_rc" ] && [ -f "$base_fails" ] || { echo "BASELINE_ARTIFACTS_MISSING run Step 0 first see STOP #9"; exit 1; }
status=$(git status --porcelain)
expected_status=$(printf ' M pkg/run/image_input.go\n M pkg/run/image_input_test.go')
[ "$status" = "$expected_status" ] || { printf '%s\n' "$status"; echo "AFTER_PRE_STATUS_BAD see STOP #9"; exit 1; }

log="/private/tmp/fb483-$tag-after.log"
rcf="/private/tmp/fb483-$tag-after.rc"
pidf="/private/tmp/fb483-$tag-after.pid"
fails="/private/tmp/fb483-$tag-after.fails"
presha="/private/tmp/fb483-$tag-after.pre.sha"
if [ ! -f "$rcf" ] && [ -f "$pidf" ]; then
  oldpid=$(cat "$pidf")
  case "$oldpid" in
    ""|*[!0-9]*) ;;
    *) if kill -0 "$oldpid" 2>/dev/null; then echo "AFTER_RUN_ALREADY_RUNNING pid=$oldpid"; exit 0; fi ;;
  esac
fi
rm -f "$rcf" "$pidf" "$fails" "$log"
shasum -a 256 pkg/run/image_input.go pkg/run/image_input_test.go > "$presha"
fh=$(mktemp -d "/private/tmp/fb483-$tag-home.XXXXXX")
gtmp=$(mktemp -d "/private/tmp/fb483-$tag-gotmp.XXXXXX")
(
  rc=0
  FOREBRAIN_HOME="$fh" GOTMPDIR="$gtmp" go test -tags fts5 ./pkg/run -count=1 -v > "$log" 2>&1 || rc=$?
  rm -rf "$fh" "$gtmp"
  printf '%s\n' "$rc" > "$rcf.tmp.$$"
  mv "$rcf.tmp.$$" "$rcf"
) </dev/null >/dev/null 2>&1 &
pid=$!
printf '%s\n' "$pid" > "$pidf"
echo "AFTER_RUN_STARTED pid=$pid log=$log"
```

轮询块在测试未完成时输出 `AFTER_RUN_RUNNING ...`（exit 0，继续短轮询）；完成且全部 SAME-SET 断言通过时输出 `AFTER_RUN_SAME_SET rc=<相等rc> base_rc=<同一rc> fails=<n> diff=0 build_failed=0 hashes_match=1` 与 `AFTER_POLL_DONE`（本计划刷新基线下实测值为 `AFTER_RUN_SAME_SET rc=1 base_rc=1 fails=5 diff=0 build_failed=0 hashes_match=1`）。基线与改后的 `.log`/`.rc`/`.fails` 与 `.pre.sha` 全部**保留**，不在这里删除。

```bash
# plan483: after-run-poll
set -eu
tag=$(basename "$PWD")
log="/private/tmp/fb483-$tag-after.log"
rcf="/private/tmp/fb483-$tag-after.rc"
pidf="/private/tmp/fb483-$tag-after.pid"
afails="/private/tmp/fb483-$tag-after.fails"
presha="/private/tmp/fb483-$tag-after.pre.sha"
base_log="/private/tmp/fb483-$tag-base.log"
base_rcf="/private/tmp/fb483-$tag-base.rc"
base_fails="/private/tmp/fb483-$tag-base.fails"

if [ ! -f "$rcf" ]; then
  if [ -f "$pidf" ]; then
    pid=$(cat "$pidf")
    case "$pid" in
      ""|*[!0-9]*) ;;
      *) if kill -0 "$pid" 2>/dev/null; then echo "AFTER_RUN_RUNNING pid=$pid"; exit 0; fi ;;
    esac
  fi
  echo "AFTER_RUN_NOT_RUNNING_NO_RC see STOP #9"
  if [ -f "$log" ]; then tail -40 "$log"; fi
  exit 1
fi

arc=$(cat "$rcf")
brc=$(cat "$base_rcf")
case "$arc" in ""|*[!0-9]*) echo "AFTER_RC_BAD value=$arc see STOP #9"; exit 1 ;; esac
case "$brc" in ""|*[!0-9]*) echo "BASE_RC_BAD value=$brc see STOP #9"; exit 1 ;; esac

tmpd=$(mktemp -d "/private/tmp/fb483-$tag-afterparse.XXXXXX")
trap 'rm -rf "$tmpd"' 0

abuild=$(grep -c 'build failed' "$log" || true)
bbuild=$(grep -c 'build failed' "$base_log" || true)
[ "$abuild" = "0" ] && [ "$bbuild" = "0" ] || { echo "RUN_BUILD_FAILED after=$abuild base=$bbuild see STOP #9"; exit 1; }
apanic=$(grep -c 'panic:' "$log" || true)
bpanic=$(grep -c 'panic:' "$base_log" || true)
ato=$(grep -c 'test timed out' "$log" || true)
bto=$(grep -c 'test timed out' "$base_log" || true)
aexit=$(grep -c 'exit status' "$log" || true)
bexit=$(grep -c 'exit status' "$base_log" || true)
[ "$apanic" = "0" ] && [ "$bpanic" = "0" ] && [ "$ato" = "0" ] && [ "$bto" = "0" ] && [ "$aexit" = "0" ] && [ "$bexit" = "0" ] || { echo "RUN_PROCESS_ABORTED panic=$bpanic/$apanic timeout=$bto/$ato exit_status=$bexit/$aexit see STOP #9"; exit 1; }
astarted=$(grep -cE '^=== RUN   [^/]+$' "$log" || true)
bstarted=$(grep -cE '^=== RUN   [^/]+$' "$base_log" || true)
acompleted=$(grep -cE '^--- (PASS|FAIL|SKIP): ' "$log" || true)
bcompleted=$(grep -cE '^--- (PASS|FAIL|SKIP): ' "$base_log" || true)
[ "$astarted" = "$acompleted" ] && [ "$bstarted" = "$bcompleted" ] || { echo "RUN_INCOMPLETE_TESTS started=$bstarted/$astarted completed=$bcompleted/$acompleted see STOP #9"; exit 1; }
afl=$(grep -cE '^FAIL' "$log" || true)
bfl=$(grep -cE '^FAIL' "$base_log" || true)
[ "$afl" = "$bfl" ] || { echo "RUN_FAIL_LINE_COUNT_DIFF after=$afl base=$bfl see STOP #9"; exit 1; }

awk '/^--- FAIL:/{if ($3 == "") { bad=1 } else { print $3 }} END { if (bad) exit 1 }' "$log" > "$tmpd/a.u"
LC_ALL=C sort "$tmpd/a.u" > "$tmpd/a.s"
mv "$tmpd/a.s" "$afails"
an=$(wc -l < "$afails" | tr -d ' ')
araw=$(grep -c '^--- FAIL:' "$log" || true)
[ "$an" = "$araw" ] || { echo "AFTER_FAIL_COUNT_MISMATCH awk=$an raw=$araw see STOP #9"; exit 1; }

awk '/^--- FAIL:/{print $3}' "$base_log" > "$tmpd/b.u"
LC_ALL=C sort "$tmpd/b.u" > "$tmpd/b.s"
if ! diff -u "$base_fails" "$tmpd/b.s"; then
  echo "BASE_FAILS_TAMPERED_OR_STALE see STOP #9"
  exit 1
fi

if ! shasum -a 256 -c "$presha" > "$tmpd/sha.out" 2>&1; then
  cat "$tmpd/sha.out"
  echo "AFTER_FILES_CHANGED_DURING_RUN see STOP #9"
  exit 1
fi

if [ "$arc" != "$brc" ]; then
  echo "RC_NOT_EQUAL after=$arc base=$brc see STOP #9"
  exit 1
fi
if ! diff -u "$base_fails" "$afails"; then
  echo "SAME_SET_DIFF_NONEMPTY see STOP #9（严格同一失败集合；若为单侧 TempDir flake 也按 STOP 汇报保留日志，不静默白名单）"
  exit 1
fi
if [ -s "$afails" ] && [ "$arc" = "0" ]; then
  echo "AFTER_RC_INCONSISTENT fails=$an rc=$arc see STOP #9"
  exit 1
fi
echo "AFTER_RUN_SAME_SET rc=$arc base_rc=$brc fails=$an diff=0 build_failed=0 hashes_match=1"
echo "AFTER_POLL_DONE"
```

**Step 4 收口确认**：Step 4a–4c 各自打印了预期 marker 且退出码 0，Step 4d 的 poll 块打印了 `AFTER_RUN_SAME_SET ...` 与 `AFTER_POLL_DONE` 且退出码 0，才可以进入 Step 5。任何一个不过都不要先提交。

### Step 5 — 一次性提交全部两个 in-scope 文件（恰好 1 个 commit）

确认所有门禁已绿后再运行下面块。块内会先断言 `HEAD == $BASE`（即 `START_BASE`）、未暂存且工作区只有这两个文件改动、`gofmt` 干净，然后用 `scripts/check-commit-message.sh` 校验消息文件再 `git commit -s`（绝不加 `--no-verify`）。提交后立刻校验真实 commit message 的 trailer 计数、`kmodel` 为 0、提交数恰 1 且 `git status --porcelain` 为空。

若你的 UI footer `Model@Effort` 与默认 `qoqo/Kimi-K3.2-Flash@max` 不同，运行前把下面 heredoc 中的 `Executed-by: qoqo/Kimi-K3.2-Flash@max` 和后面 `grep -cF 'Executed-by: qoqo/Kimi-K3.2-Flash@max'` 里的字符串**两处一起**换成你 footer 的精确值（格式 `<provider>/<ModelName>@<effort>`，展示模型名不用内部 `kmodel`）。若开工 `START_BASE` 与默认 `BASE=` 不同，同样替换 `BASE=` 那一行。

```bash
# plan483: commit-one
set -eu
BASE=dda7c965f7b75f12c9511ffa59ea377e15d71117
case "$BASE" in ""|*[!0123456789abcdef]*) echo "BASE_BAD_FORMAT value=$BASE"; exit 1 ;; esac
[ "${#BASE}" = "40" ] || { echo "BASE_BAD_LEN"; exit 1; }

head_now=$(git rev-parse HEAD)
[ "$head_now" = "$BASE" ] || { echo "COMMIT_HEAD_NOT_BASE head=$head_now base=$BASE see STOP #12"; exit 1; }
status=$(git status --porcelain)
expected_status=$(printf ' M pkg/run/image_input.go\n M pkg/run/image_input_test.go')
[ "$status" = "$expected_status" ] || { printf '%s\n' "$status"; echo "COMMIT_STATUS_BAD see STOP #10"; exit 1; }
gf=$(gofmt -l pkg/run/image_input.go pkg/run/image_input_test.go)
[ -z "$gf" ] || { echo "COMMIT_GOFMT_FAIL: $gf"; exit 1; }

msg=$(mktemp /private/tmp/fb-483-msg.XXXXXX)
tmpd=$(mktemp -d "/private/tmp/fb483-commit.XXXXXX")
trap 'rm -f "$msg"; rm -rf "$tmpd"' 0
cat > "$msg" <<'EOF'
perf(run): sniff image heads in turn image gate instead of decoding them

Why: the turn gate only answers whether history carries an image, yet full
rehydration decodes, downscales and base64-encodes every stored image on
every turn of a conversation being refused for images.

What: judge FileRefs from a 512-byte head sniff with stored MIME and
native-media kinds, scan inline image parts before the user/tool reference
role guard, and pin the one-way over-refusal deviations and inline rows.

Verification: pre-fix oversized behavioral red, post-fix focused and -race
gates, full pkg/run SAME-SET baseline, pkg/architecture ok, consumer go vet.

Executed-by: qoqo/Kimi-K3.2-Flash@max
EOF

scripts/check-commit-message.sh "$msg"
git add pkg/run/image_input.go pkg/run/image_input_test.go
git commit -s -F "$msg"

git log -1 --format=%B HEAD > "$tmpd/postmsg"
scripts/check-commit-message.sh "$tmpd/postmsg"
so_exact=$(grep -cE '^Signed-off-by: wubin1989 <328454505@qq\.com>$' "$tmpd/postmsg" || true)
so_all=$(grep -c '^Signed-off-by:' "$tmpd/postmsg" || true)
ex_all=$(grep -c '^Executed-by:' "$tmpd/postmsg" || true)
kmodel_n=$(grep -c 'kmodel' "$tmpd/postmsg" || true)
ex_exact=$(grep -cF 'Executed-by: qoqo/Kimi-K3.2-Flash@max' "$tmpd/postmsg" || true)
ncommits=$(git rev-list --count "$BASE..HEAD")
clean=$(git status --porcelain)
if [ "$so_exact" != "1" ] || [ "$so_all" != "1" ] || [ "$ex_all" != "1" ] || [ "$kmodel_n" != "0" ] || [ "$ex_exact" != "1" ] || [ "$ncommits" != "1" ] || [ -n "$clean" ]; then
  cat "$tmpd/postmsg"
  echo "COMMIT_POSTCHECK_FAIL so_exact=$so_exact so_all=$so_all ex_all=$ex_all kmodel=$kmodel_n ex_exact=$ex_exact ncommits=$ncommits see STOP #12"
  exit 1
fi
echo "COMMIT_OK base=$BASE commits=1 files=2"
```

期望最后一行 marker 形如 `COMMIT_OK base=<START_BASE> commits=1 files=2`，块退出码 0。提交后**不要**再改源码，直接做 Test plan 核对与 `## Done criteria` 的两个后置机器块。

## Test plan

| 测试 | 位置 | 类型 | 覆盖与期望 |
|---|---|---|---|
| `TestSessionHistoryCarriesImageCountsAnOversizedPictureItCannotDecode` | `pkg/run/image_input_test.go`（Step 1 新加） | 唯一 pre-fix 行为红 → 改后绿 | 稀疏文件 > `llm.MaxImageDecodeBytes`，PNG 头有效但编码阶梯拒；BASE 上旧门禁返回 false → 测试以指定文案 FAIL（`rc=1 top_fail=1 build_failed=0 panic=0`）；新门禁只读 512B 头 → true 且 `ImageTurnRefusal` 拒绝（PASS，1 顶格 0 子） |
| `TestImageTurnRefusalCountsImagesAlreadyInTheConversation` | `pkg/run/image_input_test.go:94-145`（既有不改） | 核心回归网（B20 内） | 空会话不拒；真实 1x1 PNG 引用在会话里 ⇒ 拒；删掉图片文件 ⇒ 不拒；unknown model fail-open 不拒 |
| B20 门禁集合（11 个顶层测试） | `image_input_test.go` 10 个 + `attempt_ledger_test.go` 的 `TestImageRefusalLeavesALedgerRow` | 既有门禁回归 | 精确选择器与 `-list` 块见 Step 3 Verify B：`-list` 11、`-v` `pass=11 fail=0 sub_pass=0 top_run=11` |
| `TestHistoryRefCarriesAnImageJudgesAReferenceWithoutDecodingIt` | `pkg/run/image_input_test.go`（Step 3 新加） | 引用谓词单元表（9 行表格） | 9 个一致分支代表（在库 PNG true、文件没了 false、存储 `image/png` 而字节为纯文本（用 `fake.png` 文件名 + 纯文本内容，专门钉死按字节嗅探而非按扩展名判断）false、存储 `image/tiff` 字节非四种 false、存储 `application/pdf` 非图片、无类型 PNG true、无类型真 PDF 头 + `allMedia` native 先判 false、相对路径不可解析 false、nil resolver false）；`-v` `top_pass=1 sub_pass=9 all_pass_lines=10`（基线上未跑因其引用新 helper，属 post-impl 覆盖） |
| `TestSessionHistoryCarriesImageCountsAnInlineImagePart` | `pkg/run/image_input_test.go`（Step 3 新加） | 内联回归（非 pre-fix 红） | user 行内联 base64 图片无 `file_reference` 仍被数到并被拒；与下一项合计 `-list` 2、`pass=2`（BASE 上也绿） |
| `TestSessionHistoryCarriesImageCountsAnInlineImageOnAnAssistantRow` | `pkg/run/image_input_test.go`（Step 3 新加） | 内联顺序不变量（非 pre-fix 红） | assistant 行内联图片在 `ParseMessage` 后保留于 `Parts`，必须被数到；若把内联扫描挪到 role guard 之后则立即红 |
| `pkg/run` 全包（非 `-race`） | `./pkg/run` | 既有全量回归 | 改后与 Step 0 未打补丁基线严格 SAME-SET（`diff` 空、`rc` 相等、两边 `build failed` 为 0、`panic:`/`test timed out`/`exit status` 均 0、`-v` 顶层启动数等于完成 verdict 数、`^FAIL` 行数相等），不是无条件 `ok`（BASE 有已知环境失败） |
| `pkg/architecture` 全包 + focused `-race` | `./pkg/architecture` 与 `./pkg/run`（仅 15 个门禁测试） | 架构与竞态门 | `pkg/architecture` `ok` 且 `TestFanOutOnlyShrinks` / `TestWebBuildLoadsNoExternalAsset` PASS；focused `-race` `top_pass=15 sub_pass=9 fail=0 data_race=0` |

**为什么不做基准测试**：本计划的收益由构造直接给出——门禁从「每张引用图读全文件 + 解码/降采样 + base64」变成「最多 5000 行引用解析 + 每候选文件 512 字节 `Read`」，sparse 文件 pre-fix 红同时证明了旧实现确实去读了超过 `MaxImageDecodeBytes` 的全文件。不在仓库里提交大图片基准资产；临时性能数字如 owner 需要再按 Maintenance 单独测，不作为本计划门禁。

## Done criteria

以下全部机器可检。先确认 Step 5 已打印 `COMMIT_OK`（即已完成唯一 1 个提交），然后在 worktree 根目录**按顺序**运行 `done-gates` 与 `done-scope` 两个代码块。若开工 `START_BASE` 与默认 `dda7c965...` 不同，运行 `done-scope` 前把其中字面量 `BASE=` 行换成 `BASE=<START_BASE>`。两块都必须退出码 **0** 且打印各自成功 marker；绝不用提交后的 `HEAD` 当 diff 基线。

```bash
# plan483: done-gates
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export GOPROXY=off
export GOFLAGS=
tag=$(basename "$PWD")
tmpd=$(mktemp -d "/private/tmp/fb483-$tag-donegates.XXXXXX")
trap 'rm -rf "$tmpd"' 0
mkdir -p "$tmpd/home" "$tmpd/gotmp"
export FOREBRAIN_HOME="$tmpd/home"
export GOTMPDIR="$tmpd/gotmp"

status0=$(git status --porcelain)
[ -z "$status0" ] || { printf '%s\n' "$status0"; echo "DONE_WORKTREE_DIRTY_AT_START see STOP #10"; exit 1; }

gf=$(gofmt -l pkg/run/image_input.go pkg/run/image_input_test.go)
[ -z "$gf" ] || { echo "DONE_GOFMT_FAIL: $gf"; exit 1; }

cnt_fixed() {
  c=$(grep -cF "$1" "$2" || true)
  [ "$c" = "$3" ] || { echo "DONE_STATIC_COUNT_FAIL file=$2 got=$c want=$3 text=$1"; exit 1; }
}
cnt_fixed 'const imageSniffBytes = 512' pkg/run/image_input.go 1
cnt_fixed 'func readFileHead(path string, n int) ([]byte, bool)' pkg/run/image_input.go 1
cnt_fixed 'func historyRefCarriesAnImage(' pkg/run/image_input.go 1
cnt_fixed 'func sessionHistoryCarriesImage(' pkg/run/image_input.go 1
cnt_fixed 'rehydrateImageReferences' pkg/run/image_input.go 0
cnt_fixed 'rehydrateImageReferences' pkg/run/transcript.go 3
cnt_fixed 'r.pageCount()' pkg/run/image_input.go 0
cnt_fixed 'ListTranscriptMessagesWithRefs(ctx, sid, 5000)' pkg/run/image_input.go 1
cnt_fixed 'entry.Message.Parts' pkg/run/image_input.go 1
cnt_fixed 'if r == nil || r.Deps == nil || r.SessionStore == nil || sid == ""' pkg/run/image_input.go 1
cnt_fixed 'func TestHistoryRefCarriesAnImageJudgesAReferenceWithoutDecodingIt(t *testing.T) {' pkg/run/image_input_test.go 1
cnt_fixed 'func TestSessionHistoryCarriesImageCountsAnOversizedPictureItCannotDecode(t *testing.T) {' pkg/run/image_input_test.go 1
cnt_fixed 'func TestSessionHistoryCarriesImageCountsAnInlineImagePart(t *testing.T) {' pkg/run/image_input_test.go 1
cnt_fixed 'func TestSessionHistoryCarriesImageCountsAnInlineImageOnAnAssistantRow(t *testing.T) {' pkg/run/image_input_test.go 1

ord="$tmpd/order.txt"
awk '/^func sessionHistoryCarriesImage\(/,/^}$/' pkg/run/image_input.go | grep -nE 'range entry\.Message\.Parts|entry\.Message\.Role != llm\.RoleUser|range entry\.FileRefs' > "$ord" || { echo "DONE_AWK_GREP_FAIL"; exit 1; }
[ "$(wc -l < "$ord" | tr -d ' ')" = "3" ] || { echo "DONE_AWK_COUNT_BAD"; exit 1; }
l1=$(sed -n '1p' "$ord" | cut -d: -f1)
l2=$(sed -n '2p' "$ord" | cut -d: -f1)
l3=$(sed -n '3p' "$ord" | cut -d: -f1)
if [ "$l1" -lt "$l2" ] && [ "$l2" -lt "$l3" ]; then :; else echo "DONE_AWK_ORDER_BAD"; exit 1; fi
sed -n '1p' "$ord" | grep -qF 'range entry.Message.Parts' || { echo "DONE_AWK_1_BAD"; exit 1; }
sed -n '2p' "$ord" | grep -qF 'entry.Message.Role != llm.RoleUser' || { echo "DONE_AWK_2_BAD"; exit 1; }
sed -n '3p' "$ord" | grep -qF 'range entry.FileRefs' || { echo "DONE_AWK_3_BAD"; exit 1; }
echo "DONE_STATIC_OK parts_literal=1 awk_lines=3 rehydrate_gate=0 rehydrate_transcript=3 list_with_refs=1"

vrc=0
go vet -tags fts5 ./pkg/run ./pkg/gateway ./pkg/tui > "$tmpd/vet.log" 2>&1 || vrc=$?
if [ "$vrc" != "0" ]; then
  cat "$tmpd/vet.log"
  echo "DONE_VET_FAIL rc=$vrc"
  exit 1
fi
echo "DONE_VET_OK exit=0 packages=3"

alog="$tmpd/arch.log"
arc_test=0
go test -tags fts5 ./pkg/architecture -count=1 > "$alog" 2>&1 || arc_test=$?
afails_n=$(grep -c -- '--- FAIL:' "$alog" || true)
abuild=$(grep -c 'build failed' "$alog" || true)
aok=$(grep -cE '^ok[[:space:]]' "$alog" || true)
if [ "$arc_test" != "0" ] || [ "$afails_n" != "0" ] || [ "$abuild" != "0" ] || [ "$aok" -lt 1 ]; then
  tail -80 "$alog"
  echo "DONE_ARCH_FAIL rc=$arc_test fails=$afails_n"
  exit 1
fi
echo "DONE_ARCH_OK full_rc=0 full_fail_lines=0"

all_re='^(TestImageTurnRefusal.*|TestImageInputRefusal.*|TestImageRefusal.*|TestHistoryRefCarriesAnImageJudgesAReferenceWithoutDecodingIt|TestSessionHistoryCarriesImageCountsAnOversizedPictureItCannotDecode|TestSessionHistoryCarriesImageCountsAnInlineImagePart|TestSessionHistoryCarriesImageCountsAnInlineImageOnAnAssistantRow)$'
go test -tags fts5 -race ./pkg/run -list "$all_re" -count=1 > "$tmpd/rl.log" 2>&1 || { cat "$tmpd/rl.log"; echo "LIST_CMD_FAIL"; exit 1; }
awk '/^Test[A-Za-z0-9_]+$/{print}' "$tmpd/rl.log" > "$tmpd/rl.names"
[ "$(wc -l < "$tmpd/rl.names" | tr -d ' ')" = "15" ] || { cat "$tmpd/rl.log"; echo "DONE_RACE_LIST_BAD"; exit 1; }
rlog="$tmpd/race.log"
rrc=0
go test -tags fts5 -race ./pkg/run -run "$all_re" -count=1 -v > "$rlog" 2>&1 || rrc=$?
rpass=$(grep -c '^--- PASS:' "$rlog" || true)
rsub=$(grep -cE '^[[:space:]]+--- PASS:' "$rlog" || true)
rall=$(grep -c -- '--- PASS:' "$rlog" || true)
rfail=$(grep -c '^--- FAIL:' "$rlog" || true)
rdr=$(grep -c 'DATA RACE' "$rlog" || true)
rokline=$(grep -cE '^ok[[:space:]]' "$rlog" || true)
rskip=$(grep -cE '^--- SKIP:' "$rlog" || true)
if [ "$rrc" != "0" ] || [ "$rpass" != "15" ] || [ "$rsub" != "9" ] || [ "$rall" != "24" ] || [ "$rfail" != "0" ] || [ "$rdr" != "0" ] || [ "$rokline" -lt 1 ] || [ "$rskip" != "0" ]; then
  cat "$rlog"
  echo "DONE_RACE_FAIL rc=$rrc pass=$rpass fail=$rfail data_race=$rdr"
  exit 1
fi
echo "DONE_RACE_OK list=15 exit=0 top_pass=15 sub_pass=9 all_pass_lines=24 fail=0 data_race=0"

base_log="/private/tmp/fb483-$tag-base.log"
base_rcf="/private/tmp/fb483-$tag-base.rc"
base_fails="/private/tmp/fb483-$tag-base.fails"
after_log="/private/tmp/fb483-$tag-after.log"
after_rcf="/private/tmp/fb483-$tag-after.rc"
after_fails="/private/tmp/fb483-$tag-after.fails"
presha="/private/tmp/fb483-$tag-after.pre.sha"
for f in "$base_log" "$base_rcf" "$base_fails" "$after_log" "$after_rcf" "$after_fails" "$presha"; do
  [ -f "$f" ] || { echo "DONE_RUN_ARTIFACT_MISSING file=$f see STOP #9"; exit 1; }
done
brc=$(cat "$base_rcf")
arc2=$(cat "$after_rcf")
case "$brc" in ""|*[!0-9]*) echo "DONE_BASE_RC_BAD"; exit 1 ;; esac
case "$arc2" in ""|*[!0-9]*) echo "DONE_AFTER_RC_BAD"; exit 1 ;; esac
[ "$brc" = "$arc2" ] || { echo "DONE_RUN_RC_DIFF brc=$brc arc=$arc2 see STOP #9"; exit 1; }
bb=$(grep -c 'build failed' "$base_log" || true)
ab=$(grep -c 'build failed' "$after_log" || true)
[ "$bb" = "0" ] && [ "$ab" = "0" ] || { echo "DONE_RUN_BUILD_FAILED bb=$bb ab=$ab"; exit 1; }
bpanic=$(grep -c 'panic:' "$base_log" || true)
apanic=$(grep -c 'panic:' "$after_log" || true)
bto=$(grep -c 'test timed out' "$base_log" || true)
ato=$(grep -c 'test timed out' "$after_log" || true)
bexit=$(grep -c 'exit status' "$base_log" || true)
aexit=$(grep -c 'exit status' "$after_log" || true)
[ "$bpanic" = "0" ] && [ "$apanic" = "0" ] && [ "$bto" = "0" ] && [ "$ato" = "0" ] && [ "$bexit" = "0" ] && [ "$aexit" = "0" ] || { echo "DONE_RUN_PROCESS_ABORTED panic=$bpanic/$apanic timeout=$bto/$ato exit_status=$bexit/$aexit see STOP #9"; exit 1; }
bstarted=$(grep -cE '^=== RUN   [^/]+$' "$base_log" || true)
astarted=$(grep -cE '^=== RUN   [^/]+$' "$after_log" || true)
bcompleted=$(grep -cE '^--- (PASS|FAIL|SKIP): ' "$base_log" || true)
acompleted=$(grep -cE '^--- (PASS|FAIL|SKIP): ' "$after_log" || true)
[ "$bstarted" = "$bcompleted" ] && [ "$astarted" = "$acompleted" ] || { echo "DONE_RUN_INCOMPLETE_TESTS started=$bstarted/$astarted completed=$bcompleted/$acompleted see STOP #9"; exit 1; }
bfl=$(grep -cE '^FAIL' "$base_log" || true)
afl=$(grep -cE '^FAIL' "$after_log" || true)
[ "$bfl" = "$afl" ] || { echo "DONE_RUN_FAIL_LINE_DIFF base=$bfl after=$afl see STOP #9"; exit 1; }

awk '/^--- FAIL:/{if ($3 == "") { bad=1 } else { print $3 }} END { if (bad) exit 1 }' "$base_log" > "$tmpd/b.u"
LC_ALL=C sort "$tmpd/b.u" > "$tmpd/b.s"
awk '/^--- FAIL:/{if ($3 == "") { bad=1 } else { print $3 }} END { if (bad) exit 1 }' "$after_log" > "$tmpd/a.u"
LC_ALL=C sort "$tmpd/a.u" > "$tmpd/a.s"
if ! diff -u "$base_fails" "$tmpd/b.s"; then echo "DONE_BASE_FAILS_MISMATCH"; exit 1; fi
if ! diff -u "$after_fails" "$tmpd/a.s"; then echo "DONE_AFTER_FAILS_MISMATCH"; exit 1; fi
if ! diff -u "$base_fails" "$after_fails"; then echo "DONE_RUN_SAME_SET_FAIL see STOP #9"; exit 1; fi
if grep -Eq '^(TestHistoryRefCarriesAnImageJudgesAReferenceWithoutDecodingIt|TestSessionHistoryCarriesImageCountsAnOversizedPictureItCannotDecode|TestSessionHistoryCarriesImageCountsAnInlineImagePart|TestSessionHistoryCarriesImageCountsAnInlineImageOnAnAssistantRow)$' "$base_fails"; then
  echo "DONE_BASE_HAS_NEW_483_FAIL see STOP #5"
  exit 1
fi
shasum -a 256 -c "$presha" > "$tmpd/sha.out" 2>&1 || { cat "$tmpd/sha.out"; echo "DONE_HASH_MISMATCH"; exit 1; }
n=$(wc -l < "$base_fails" | tr -d ' ')
echo "DONE_RUN_SAME_SET rc=$arc2 base_rc=$brc fails=$n diff=0 build_failed=0 hashes_match=1"

status1=$(git status --porcelain)
[ -z "$status1" ] || { printf '%s\n' "$status1"; echo "DONE_WORKTREE_DIRTY_AT_END"; exit 1; }
echo "DONE_GATES_OK"
```

`done-scope` 单块自检字面 `BASE`（40 位小写 hex）、`git rev-list` 始终用 `"$BASE..HEAD"`、committed diff 用 `git diff "$BASE" HEAD`：

```bash
# plan483: done-scope
set -eu
BASE=dda7c965f7b75f12c9511ffa59ea377e15d71117
case "$BASE" in ""|*[!0123456789abcdef]*) echo "BASE_BAD_FORMAT value=$BASE"; exit 1 ;; esac
[ "${#BASE}" = "40" ] || { echo "BASE_BAD_LEN len=${#BASE}"; exit 1; }

tmpd=$(mktemp -d "/private/tmp/fb483-done-scope.XXXXXX")
trap 'rm -rf "$tmpd"' 0

printf '%s\n' pkg/run/image_input_test.go pkg/run/image_input.go > "$tmpd/want.u"
LC_ALL=C sort "$tmpd/want.u" > "$tmpd/want"
git diff --name-only "$BASE" HEAD > "$tmpd/act.u"
LC_ALL=C sort "$tmpd/act.u" > "$tmpd/act"
if ! diff -u "$tmpd/want" "$tmpd/act"; then
  echo "DONE_SCOPE_FILES_BAD see STOP #10"
  exit 1
fi

porcelain=$(git status --porcelain)
[ -z "$porcelain" ] || { printf '%s\n' "$porcelain"; echo "DONE_SCOPE_STATUS_DIRTY see STOP #10"; exit 1; }

git diff "$BASE" HEAD -- plans/ > "$tmpd/plans.diff"
[ ! -s "$tmpd/plans.diff" ] || { cat "$tmpd/plans.diff"; echo "DONE_SCOPE_PLANS_CHANGED see STOP #10"; exit 1; }

git diff "$BASE" HEAD -- pkg/run/transcript.go pkg/tui/chat_surface.go pkg/tui/chat_session.go pkg/gateway/server.go pkg/llm pkg/state > "$tmpd/consumers.diff"
[ ! -s "$tmpd/consumers.diff" ] || { cat "$tmpd/consumers.diff"; echo "DONE_SCOPE_CONSUMERS_CHANGED see STOP #10"; exit 1; }

ncommits=$(git rev-list --count "$BASE..HEAD")
[ "$ncommits" = "1" ] || { echo "DONE_SCOPE_COMMIT_COUNT_BAD n=$ncommits want=1 see STOP #12"; exit 1; }

git rev-list "$BASE..HEAD" > "$tmpd/revs"
[ -s "$tmpd/revs" ] || { echo "DONE_SCOPE_REVS_EMPTY see STOP #12"; exit 1; }
while IFS= read -r c; do
  [ -n "$c" ] || continue
  mfile="$tmpd/msg-$c.txt"
  git log -1 --format=%B "$c" > "$mfile"
  scripts/check-commit-message.sh "$mfile" || { echo "DONE_SCOPE_MSG_SCRIPT_FAIL commit=$c see STOP #12"; exit 1; }
  so_exact=$(grep -cE '^Signed-off-by: wubin1989 <328454505@qq\.com>$' "$mfile" || true)
  so_all=$(grep -c '^Signed-off-by:' "$mfile" || true)
  ex_all=$(grep -c '^Executed-by:' "$mfile" || true)
  kmodel_n=$(grep -c 'kmodel' "$mfile" || true)
  if [ "$so_exact" != "1" ] || [ "$so_all" != "1" ] || [ "$ex_all" != "1" ] || [ "$kmodel_n" != "0" ]; then
    echo "DONE_SCOPE_TRAILER_BAD commit=$c so_exact=$so_exact so_all=$so_all ex_all=$ex_all kmodel=$kmodel_n see STOP #12"
    exit 1
  fi
done < "$tmpd/revs"

echo "DONE_SCOPE_OK base=$BASE commits=1 files=2"
```

机器块与下列勾选项一一对应（两个块都 exit 0 后逐项核对打勾）：

- [ ] **静态与顺序门**：`done-gates` 打印 `DONE_STATIC_OK parts_literal=1 awk_lines=3 rehydrate_gate=0 rehydrate_transcript=3 list_with_refs=1`；块内已断言 2 文件 `gofmt -l` 为空、`entry.Message.Parts` 在 `image_input.go` 恰 1 处、`rehydrateImageReferences` 在 `image_input.go` 为 0 且在 `transcript.go` 为 3、`ListTranscriptMessagesWithRefs(ctx, sid, 5000)` 为 1、awk 函数范围恰好匹配 3 行且顺序为 inline parts < role guard < `FileRefs`、4 个新测试函数签名各恰 1 处。
- [ ] **vet 门**：`done-gates` 打印 `DONE_VET_OK exit=0 packages=3`（`go vet -tags fts5 ./pkg/run ./pkg/gateway ./pkg/tui` exit 0）。
- [ ] **架构门**：`done-gates` 打印 `DONE_ARCH_OK full_rc=0 full_fail_lines=0`（全包 `pkg/architecture` `ok`、0 条 `--- FAIL:`；其中含 `TestFanOutOnlyShrinks` 证明 `run` fan-out 预算仍为 15）。同时 `done-gates` 打印 `DONE_RACE_OK list=15 exit=0 top_pass=15 sub_pass=9 all_pass_lines=24 fail=0 data_race=0`（focused `-race` 覆盖新 4 测试与 B20 11 测试；块内另断言 `^ok` 行存在、`--- SKIP:` 为 0）。
- [ ] **`pkg/run` 全包 SAME-SET**：`done-gates` 打印 `DONE_RUN_SAME_SET rc=<r> base_rc=<同一r> fails=<n> diff=0 build_failed=0 hashes_match=1`，随后最后一行 `DONE_GATES_OK` 且块退出码 0（复算基线与改后日志失败名并与保存 `.fails` diff 为空、两边互 diff 为空、`rc` 相等、`build failed` 均 0、两份日志 `panic:`/`test timed out`/`exit status` 均 0 且顶层启动数等于完成 verdict 数、`^FAIL` 行数相等、当前两文件 SHA-256 与改后测试前记录一致、基线不含新 483 测试失败、工作区干净）。
- [ ] **提交与范围门**：`done-scope` 退出码 0 且打印 `DONE_SCOPE_OK base=<BASE> commits=1 files=2`。块内已断言 `BASE` 为 40 位小写 hex、`git diff --name-only "$BASE" HEAD` 排序后与 `want`（`pkg/run/image_input.go` 与 `pkg/run/image_input_test.go`）逐行相同、`git status --porcelain` 为空、`plans/` 与 `transcript.go`/`chat_surface.go`/`chat_session.go`/`server.go`/`pkg/llm`/`pkg/state` 相对 `$BASE` 的 committed diff 均为空、`git rev-list --count "$BASE..HEAD"` 恰为 1，且每条提交通过 `scripts/check-commit-message.sh`、精确身份 `Signed-off-by` 计数 1、`^Signed-off-by:` 总数 1、`^Executed-by:` 总数 1、`kmodel` 计数 0。
- [ ] **清理（最后一步，上面全部通过后才执行）**：运行下方 cleanup 块，退出码 0 并打印 `CLEANUP_OK tag=<worktree basename>`。若 `done-gates` 或 `done-scope` 任一失败，**不要**运行 cleanup，保留 `/private/tmp/fb483-<tag>-*` 基线与改后日志供排查（按对应 STOP 条件汇报）。

```bash
# plan483: cleanup-baseline
set -eu
tag=$(basename "$PWD")
porcelain=$(git status --porcelain)
[ -z "$porcelain" ] || { printf '%s\n' "$porcelain"; echo "CLEANUP_WORKTREE_DIRTY"; exit 1; }

for suffix in base.log base.rc base.fails base.pid after.log after.rc after.fails after.pid after.pre.sha base.rc.tmp after.rc.tmp; do
  f="/private/tmp/fb483-$tag-$suffix"
  rm -f "$f"
  [ ! -e "$f" ] || { echo "CLEANUP_FILE_REMAINS $f"; exit 1; }
done
rm -f "/private/tmp/fb483-$tag-base.rc.tmp."* "/private/tmp/fb483-$tag-after.rc.tmp."*
for d in "/private/tmp/fb483-$tag-home."* "/private/tmp/fb483-$tag-gotmp."*; do
  [ ! -d "$d" ] || { echo "CLEANUP_TEMP_DIR_REMAINS $d"; exit 1; }
done
porcelain2=$(git status --porcelain)
[ -z "$porcelain2" ] || { echo "CLEANUP_WORKTREE_DIRTY_AT_END"; exit 1; }
echo "CLEANUP_OK tag=$tag"
```

## STOP conditions

出现以下任一情况立即停止并汇报证据（附对应代码块输出与相关日志尾部），不要即兴绕过、改测试期望或扩大范围：

1. **STOP #1**（开工漂移或内容锚不符）：顶部 `drift-check` 非零退出——开工 `git status --porcelain` 非空、`git diff 002ae1f2 -- pkg/run/image_input.go pkg/run/image_input_test.go` 非空，或任一 `cnt_fixed` 内容锚计数不等于预期。把实际 diff 与计数汇报给 advisor，不要自行改 `Find` 去套新代码。
2. **STOP #2**（重建判定树规格变了）：阅读 `rehydrateMessageFileMedia`（当前 `transcript.go:446-542`，行号平移不算）或 `rehydrateNativeMediaReference`（当前 `:589-622`）发现分支条件、`continue` 位置、非图片 mime 处理、`mime == ""` 顺序或 `UnsendableImageNote` 路径与本计划 Current state 判定树表不一致。判定树是引用谓词正确性根基，停下汇报实际代码差异。
3. **STOP #3**（512 字节嗅探前提失效）：`llm.ImageMIMEType`（当前 `pkg/llm/llm.go:245-255`）或 `llm.NativeMediaMIMEType`（当前 `pkg/llm/native_media.go:108-118`）签名改变、不再只看前 512 字节、四种图片之外不再返回 `""`、或 `path` 参数开始被函数读取。廉价头部嗅探前提消失，STOP 汇报。
4. **STOP #4**（内联图片解析/保留前提失效）：`ParseMessage` / `ParseMessageParts` / `MessagePartsJSON`（`pkg/state/message_parts.go:382-418`、`:534` 起；`pkg/state/usage.go:134` 起）行为改变，使得 `/migrate`、`SourcePath` 为空的 base64 或 `ContentTypeImageURL` 内联图片在 user/assistant/合法 tool 行的 `entry.Message.Parts` 中不再保留为 `ContentTypeImageBase64`/`ContentTypeImageURL`（例如 system 之外的行也被压成纯文本）。不要因此删掉内联扫描；汇报新解析行为。
5. **STOP #5**（Step 1 改前红不纯或缺失）：`s1-oversized-red` 未打印精确 `S1_RED_OK rc=1 top_pass=0 top_fail=1 build_failed=0 panic=0 top_run=1 msg=1 changed_files=1`——包括测试在 BASE 上意外 PASS、编译失败（`build failed`>0）、panic、失败文案不同、`go test -list` 选中数不是 1、或工作区改动不只是 `pkg/run/image_input_test.go`（也含 Step 0 基线失败集合意外混入新 483 测试名的情况）。不要用注释生产代码、stash 或删测试来伪造红。
6. **STOP #6**（Step 2 生产组未立即编译/转绿或静态锚失败）：应用完整个 `s2-impl` group 后，gofmt 非空、静态计数任一不符、`entry.Message.Parts` 计数不是 1、awk 3 行匹配或顺序断言失败、或超上限测试仍红。先核对内联扫描是否在 role guard 之前、role guard 是否只挡 `FileRefs`、注释是否误写了 `entry.Message.Parts` 或 `rehydrateImageReferences` 字面量；仍失败则 STOP 汇报完整测试输出。
7. **STOP #7**（门禁或内联/表格测试回归失败）：Step 3 任一测试 Verify、Step 4 focused `-race`（含 `RACE_OK` 计数不符或出现 `DATA RACE`）失败；特别是 `TestImageTurnRefusalCountsImagesAlreadyInTheConversation` 的有效 PNG 或删文件场景失败、内联测试失败、或 B20 `-list`/PASS 数偏离 11。先按 Verify 提示检查 `os.Open` 失败分支和 role guard 位置；确认非手误后 STOP 汇报，绝不放宽断言或改既有测试。
8. **STOP #8**（架构/依赖预算门失败）：`precommit-arch` 未打印 `ARCH_OK`——`pkg/architecture` 全包非 `ok`（任何 `--- FAIL:`）、`TestFanOutOnlyShrinks` 或 `TestWebBuildLoadsNoExternalAsset` 失败。先确认 bootstrap 已拷入 `pkg/gateway/dist`、import 是 stdlib / 模块两组且只加了 `"os"` 与 `pkg/state`；`pkg/run` fan-out 实测应保持 15 不变，若报告 fan-out 改变说明动了范围外依赖。STOP 汇报失败测试名。
9. **STOP #9**（全量 `pkg/run` 基线或严格 SAME-SET 失败）：Step 0 或 Step 4d 出现 `build failed`、进程异常退出未写有效测试结果或进程中途截断（`panic:`/`test timed out`/`exit status` 非 0、`-v` 顶层 `^=== RUN` 启动数不等于列首完成 verdict 数、`^FAIL` 汇总行计数两边不等）、`rc` 改前改后不等、或 `.fails` 排序失败名集合 `diff` 非空（包括单侧出现 `TestSubagentToolResultsKeepTheirShape` TempDir 清理 flake）。保留全部 `/private/tmp/fb483-$tag-*` 基线与改后文件（不跑 cleanup），把 `diff -u` 输出与两边日志尾部汇报给 advisor；严禁把额外失败名手动加进 `.fails` 或删掉单边多出的行来凑 SAME-SET。
10. **STOP #10**（需要或已经发生范围外改动）：vet 覆盖不到而必须修改 `transcript.go`、`pkg/llm`、`pkg/state`、`pkg/tui`、`pkg/gateway`、`plans/` 等范围外文件才能让门禁通过，或 `PRE_HEAD_NOT_BASE`（`BASE` 未替换为开工 `START_BASE` 导致 `HEAD != $BASE`）/ `PRE_CONSUMER_DIFF_NONEMPTY` / `DONE_SCOPE_*` / `COMMIT_STATUS_BAD` 触发（工作区出现额外修改、untracked 文件、`plans/` 改动或消费者 diff 非空）。`ImageTurnRefusal` 签名与调用方、`rehydrate*` 请求组装路径一律不许改来配合本计划。STOP 汇报非范围 diff。
11. **STOP #11**（被提议用违背 owner 裁决的手段消假阳性/加速）：有人提议读全文件但不 base64、跑 `ImagePartWithin` 预检、给 `rehydrateImageReferences` 加「不编码」开关改组装语义、用 `LIKE '%file_reference%'` 做 SQL 快路径、缓存门禁读供 `history()` 使用，或在 plan 490 后整段删除内联扫描（`ContentTypeImageURL` 在 `usage.go:145-154` 永远内联，删扫描会漏 URL 图片造成假阴性）。这些都超出本计划边界或违背 owner 已定方向，STOP 并把提议交 owner/advisor。
12. **STOP #12**（验证或提交检查重复失败）：任一 Verify 块失败两次（非基线已知 flake 的可解释单次抖动），或 Step 5 `commit-one` / Done 提交检查失败（`scripts/check-commit-message.sh` 不过、`HEAD != BASE`、提交数不为 1、`Signed-off-by` / `Executed-by` 拼写或计数错、`kmodel` 非 0）。注意 `check-commit-message.sh` 的格式正则本身允许 `kmodel` 字样，所以必须同时看 `done-scope` 的 `kmodel` 计数 0 检查；不要用 `--no-verify` 或拆成多个红态中间提交绕过，STOP 汇报原始报错。

## Maintenance notes

- **plan 490 落地后也不要整段删除内联扫描**：`plans/490-migrated-images-become-file-references.md` 把 `/migrate` 写入的内联 base64 块换成 `file_reference` 并回填 migrated 行，但 `ContentTypeImageURL` 图片在 `contentBlocksJSON`（`pkg/state/usage.go:145-154`）中**永远写成内联 `image` URL 块、从不写 `file_reference`**，490 也不改 URL 型图片。因此 490 的 migrated base64 回填测试变绿并不能证明内联扫描可删——整段删掉会漏 URL 内联图与非 migrated 行内联图，直接造成假阴性。未来若要收敛，只能另立计划并经 owner 决定保留 `ContentTypeImageURL` 判断，同时跑本计划两个内联测试。
- **判定树与内联解析是长期耦合点**：`historyRefCarriesAnImage` 镜像 `rehydrateMessageFileMedia`（当前 `transcript.go:446-542`）与 `rehydrateNativeMediaReference`（`:589-622`）的分支顺序；内联扫描的正确性依赖 `ParseMessageParts` / `ParseMessage`（`pkg/state/message_parts.go:382-418`、`:534-597`）与 `MessagePartsJSON`（`pkg/state/usage.go:134` 起）。今后改任何一处，都要同步核对本计划偏差表与 `TestHistoryRefCarriesAnImageJudgesAReferenceWithoutDecodingIt` 表格；这段跨文件对应关系没有类型系统强制，只能靠表格测试与注释里的判定树引用看住。
- **reviewer / advisor-only 变异核查（不属于 executor 执行步骤，executor 不要手工做）**：本计划在作者 dry-run 中已在一次性 detached worktree 里验证过两条生产变异，reviewer 如需复核也只在一次性副本里做并逐字节恢复 `pkg/run/image_input.go`：
  - 变异 (a) 顺序破坏：把 `sessionHistoryCarriesImage` 里内联 `for _, part := range ...` 循环整块移到 `if entry.Message.Role != llm.RoleUser && entry.Message.Role != llm.RoleTool { continue }` 之后（保持可编译）。预期跑 `TestSessionHistoryCarriesImageCountsAnInlineImage` 前缀的两个测试得到 `exit=1 pass=1 fail=1`、`build failed` 为 0，失败文案精确为 `an inline image part on an assistant row is not counted: role filter ran before the inline scan`；同时 awk 顺序断言也会失败。证明该测试确实看住「内联扫描在 role guard 前」。
  - 变异 (b) 引用嗅探恒 false：把 `historyRefCarriesAnImage` 末尾 `return llm.ImageMIMEType(absPath, head) != ""` 改成 `return false`（`head` 在上面 native 分支仍被引用，编译有效）。预期超上限测试得到 `exit=1 top_fail=1`、`build failed` 为 0，失败文案精确为 `an oversized picture is counted: the gate reads the header, not the ladder's verdict`。证明超上限测试看住的是引用文件头嗅探而非偶然副作用。
- **可选性能数字（不提交进仓库）**：若 owner 想要墙钟/分配数字，可在一次性本地副本给 `pkg/run` 加未提交的 `BenchmarkSessionHistoryCarriesImage`（`t.TempDir()` 下若干张 ≥3 MiB 真实图、20 行历史各带引用，跑前设 `PKG_CONFIG_PATH` 与私有 `FOREBRAIN_HOME`/`GOTMPDIR`，`-benchtime 10x`）对比改动前后。**不要**把这些大夹具或临时 benchmark 提交进仓库——本计划的强制证据是稀疏文件 pre-fix 行为红 + 512 字节读取边界，不靠不稳定的墙钟阈值断言。
- **review 时重点盯什么**：
  (1) `readFileHead` 在 `os.Open` 失败时返回 `(nil, false)`，不是空切片 + `true`——「文件没了不算」由 `TestImageTurnRefusalCountsImagesAlreadyInTheConversation` 钉住；
  (2) 内联 `Parts` 扫描在 `entry.Message.Role != llm.RoleUser && entry.Message.Role != llm.RoleTool` **之前**，而 role guard 只包住 `FileRefs` 循环——role guard 写成只留 user（漏 tool 行引用图）或挪到内联扫描前（漏 assistant 内联图）都会造成假阴性；
  (3) `mime != "" && !strings.HasPrefix(mime, "image/")` 的早返回在 `resolver == nil` 与读文件之前；`mime == "" && media.Any()` 的 native 嗅探在 `ImageMIMEType` 之前；
  (4) 代码注释与 doc 注释都不含字面 `entry.Message.Parts` 或 `rehydrateImageReferences`，保证全文件计数分别为 1 与 0；`rehydrateMessageFileMedia` / `historyRefCarriesAnImage` 字面量只出现在 `transcript.go` 与 `image_input.go` 对应位置，请求组装路径无人改用 `historyRefCarriesAnImage`（那条路径要 part 本身不是 bool）；
  (5) `ImageTurnRefusal` 的签名、`:125` 与 `:131` 的 `attachesImage` 短路顺序、两次读分离均未被顺手改动，`plans/README.md` 与 `plans/` 零 diff，提交恰好 1 个且 trailer 无 `kmodel`。

## Review notes

- **Refresh cold-read round 1（2026-12-30，fresh `plan` reviewer）**：`REVISE`，4 条 finding（F1 MEDIUM，F2/F3/F4 LOW），计划 `EXEC_DIGEST` 当时为 `1e797834063cc73a57fcba91eca64e1598cd59674a4c62d5f6fef9539008150e`（首尾不变）。评审在一次性克隆 `72ee4016` 完整跑通 17 个块主链（`BASE` 替换后全部 marker 符合预期）、9 个 `done-scope` 负例（除 F3 大写 `A` 落到 `git fatal` `rc=128` 外其余 `rc=1`）、独立变异 (a) role guard 后移（行为测试 `...OnAnAssistantRow` 红且 `DONE_AWK_1_BAD`）、(b) `historyRefCarriesAnImage` 恒 false（4 顶格+2 子测试红）、(c) `imageSniffBytes` 16/12（静态 `const imageSniffBytes = 512` 锚拦截；`-overlay` 证明 12 字节确实会漏 WebP 第 14 字节 `VP`）、并核实 `hashes_match=1` 核的是两个 `.go` 文件 `.pre.sha` 而非日志哈希、`awk $3` 取裸测试名规避时长抖动（基线与改后原始 `--- FAIL:` 行含不同时长确实不相等，裸 `$3` 集合相等）、FIFO/特殊文件与 TOCTOU 均为 BASE 既有同等级前提非新增回归、483 与前置串行计划 scope 无交集。
- **Advisor vet & 修复（round 1 后，全部亲核成立）**：
  - **F1（MEDIUM，进程级中止假绿）**：原 `baseline-poll`/`after-run-poll`/`done-gates` 只比 `build failed` 与 `awk $3` 失败名集合与 `rc`，漏 `test timed out`/`panic:`，评审用 `-timeout 2s` 真跑证明 `go test` 超时退出也是 `rc=1` 且挂起测试无 `--- FAIL:` 行（原块 12 与 14 假绿）。advisor 另用非 `-v` 探针证实：非 `-v` 下 `os.Exit(1)` 发生在后段测试时可打印与正常全量完全同数的 `^FAIL` 行且无 `panic:`/`exit status`，仅靠非 `-v` 日志无法识别。修复（保持所有 `BASELINE_*`/`AFTER_RUN_*`/`DONE_*` 成功 marker 字符串不变）：`baseline-start` 与 `after-run-start` 的全量 `go test` 加 `-v`；`baseline-poll` 增 `panic:`/`test timed out`/`exit status` 全 0 与 `^=== RUN   [^/]+$`（顶层启动）== `^--- (PASS|FAIL|SKIP): `（完成 verdict）检查；`after-run-poll` 与 `done-gates` 对 base/after 两份日志同时增上述 0 检查、`started == completed` 各自相等与 `^FAIL` 行数两边相等（`done-gates` 对应项另附 `see STOP #9` 或既有错误码退出）。同步 Step 0/Step 4d 散文、Test plan 表两行、Done SAME-SET checklist 与 STOP #9。
  - **F2（LOW，`precommit-static-vet` 未替换 `BASE` 单块假通过）**：在该块 `BASE` 长度检查后插入 `[ "$(git rev-parse HEAD)" = "$BASE" ] || { echo "PRE_HEAD_NOT_BASE head=$(git rev-parse HEAD) base=$BASE see STOP #10"; exit 1; }`，未替换 `dda7c965` 时即使消费者 diff 为空也在本块 fail-closed；同步 1364 附近期望散文与 STOP #10。
  - **F3（LOW，UTF-8 locale 区间接受大写 hex）**：4 处 `case`（`drift-check` 的 `START_BASE` 1 处 + 3 个 `BASE` 块）由 `[!0-9a-f]` 全部改为显式 `[!0123456789abcdef]`，长度断言保留。
  - **F4（LOW，测试未钉字节嗅探 vs 扩展名判断）**：评审证明把 `return llm.ImageMIMEType(absPath, head) != ""` 换成 `strings.HasSuffix` 扩展名判断时 15 顶/9 子测试、`-race`、SAME-SET 与 `done-gates` 全绿，而 `-overlay` 证实非图片扩展名真图片产生假阴性。采用评审给出的**零计数变化**最小修法：`s3-more-tests-add` 内新增 `textPNG := write("fake.png", []byte("this is not a picture at all"))` 并把第 3 行（`a stored image mime over bytes that are text`，`MIMEType: "image/png"`，`want: false`）`FileID` 改为 `textPNG`、`Label` 改为 `"fake.png"`——纯扩展名实现对 `.png` 文本返回 true 立即失败，正确字节嗅探返回 false 通过，`sub_pass=9`、`all_pass_lines=10/24`、`list=15` 等所有计数零改动；同步 Test plan 行 1656 说明。
- **Advisor 机械与实跑验证**：4 个 EDIT 在 `72ee4016` blob 顺序 `count(Find)==1` 应用通过，组装出的 `image_input.go` 与 `image_input_test.go` 经 `gofmt` 标准输入比对逐字节一致；`image_input.go` 中 `entry.Message.Parts`=1、`rehydrateImageReferences`=0、`const imageSniffBytes = 512`=1，表格仍 9 行、4 个新测试函数各 1；17 个 bash `/bin/sh -n` 全过、无残留旧 hex 区间字符类、STOP 定义 1..12 且 `refs-defs = ∅`；`BASE=` 字面行仍为 3 处（默认 `dda7c965...`，散文已要求替换为 `START_BASE`）。在临时链接 worktree（`.worktrees/adv-483-f4`，已删除）实跑：正确实现跑该表测试 `rc=0 top_pass=1 sub_pass=9 all_pass=10 fail=0`；换成扩展名 `HasSuffix` 变异后 `rc=1`、精确报 `fake.png ... = true, want false`（`sub_pass=8`）；未改 `precommit-static-vet` 原块不替换 `BASE` 实得 `rc=1` 末行 `PRE_HEAD_NOT_BASE ... see STOP #10`。
- **修订后 `EXEC_DIGEST`**：`79f09f967f00a85dfa6316843a0c188bf40810443feb767ad16ffaa5c2203b4e`（追加本 `Review notes` 后复算不变）。
- **Round 1 聚焦闭环（2026-12-30，原审者 `subagent_continue`）：`APPROVE`，`F1 CLOSED`、`F2 CLOSED`、`F3 CLOSED`、`F4 CLOSED`，无新增直接回归**。评审在内存中逆向撤销声明改动重算哈希，精确还原旧 `EXEC_DIGEST = 1e797834063cc73a57fcba91eca64e1598cd59674a4c62d5f6fef9539008150e`——密码学证明其余 EDIT `Find`/`Replace` 与 bash 块一字未变（首尾新 `EXEC_DIGEST` 均 `79f09f967f00a85dfa6316843a0c188bf40810443feb767ad16ffaa5c2203b4e`，正文 sha `f01cc354…`）。在独立 `git clone`（`72ee4016`）实测：真实 `-v` Step 0 基线 `BASELINE_READY rc=1 fails=5 build_failed=0 new483_in_base=0`（地面真值 `bpanic/bto/bexit=0`、`bstarted=bcompleted=1222`、`^FAIL=3`）；`baseline-poll`/`after-run-poll` 覆盖合成与真实派生日志的正例（含 `rc=0` 全绿 `^FAIL=0` 对不误杀）与超时 panic、后台 `panic:`、`os.Exit(1)` 截断（含分别隔离验证 `started!=completed` 与 `^FAIL` 计数两个子守卫各自独立拒绝）、`build failed`、`.pre.sha`/`.fails` 篡改负例全部被拦；F4 正确实现表测试 `rc=0 top_pass=1 sub_pass=9 all_pass=10`，扩展名 `HasSuffix` 变异在表测试（唯一子测试 `...a_stored_image_mime_over_bytes_that_are_text` 报 `fake.png ... = true, want false`）与合并 15 测试（`top_pass=14 top_fail=1`）双双变红；F2 未替换 `BASE` 原块在 `PRE_STATIC_OK`/`VET_OK` 后 `rc=1` `PRE_HEAD_NOT_BASE ... see STOP #10`、替换后 `rc=0` `PRE_DIFF_OK base=72ee4016…`；完整提交前后链（`precommit-arch`、`precommit-race`、`after-run` 真实全量 `astarted=acompleted=1226` 比基线多 4 个新顶格测试、`commit-one` `COMMIT_OK`）与原样 `done-gates` 正例全 marker 通过、篡改 `.fails`、真实超时尾部、删单条 verdict 四类负例全部 `rc=1` 拒绝且恢复后复跑再绿；`done-scope` 40 个 `A` 在四种 locale 下均 `rc=1` `BASE_BAD_FORMAT`（stderr 空、非 128）；最后 `cleanup-baseline` `CLEANUP_OK` 删除全部基线文件。所有临时克隆/脚本/日志已清理（184 项删除后残留为 `[]`），主仓 `worktree list` 与状态未变、计划文件未改。（闭环后 advisor 仅把本 `Review notes` 散文里自指的旧 hex 区间字面写法改为「旧 hex 区间字符类」文字，机器块零改动，`EXEC_DIGEST` 仍不变。）

**Cold-read convergence 汇总**：独立完整冷读 1 轮（round 1 `REVISE`，F1 MEDIUM、F2/F3/F4 LOW）→ advisor vet 并就地最小修复 → 原审者聚焦闭环 1 次 `APPROVE`（闭环不计新完整轮）。最终结论：**APPROVE（可执行）**，验证时 `EXEC_DIGEST = 79f09f967f00a85dfa6316843a0c188bf40810443feb767ad16ffaa5c2203b4e`。



## Implementation Status

- **Verdict**: **APPROVE（已合并 `dev`，未 push）**。独立冷读 1 个完整轮（round 1 `REVISE`：F1 MEDIUM 全量 `pkg/run` SAME-SET 漏进程级中止检查（超时 panic 假绿实证）、F2 LOW `precommit-static-vet` 未替换 `BASE` 单块假通过、F3 LOW 4 处 hex `case` 在 UTF-8 locale 接受大写 `A`、F4 LOW 表测试未钉「按字节嗅探而非扩展名」）→ advisor vet 就地最小修复（全量 `-v` 启动数==完成 verdict 数 + `panic:`/`test timed out`/`exit status`/`^FAIL` 检查、`HEAD == $BASE` 断言、`[!0123456789abcdef]`、`fake.png` 纯文本零计数变化行）→ 原审者聚焦闭环 `APPROVE`（F1–F4 全 CLOSED，逆向撤销哈希精确还原旧值，无新增直接回归）。批准执行时 `EXEC_DIGEST = 79f09f967f00a85dfa6316843a0c188bf40810443feb767ad16ffaa5c2203b4e`（首尾一致）。源码执行 **0 修订轮**（首轮 4 `EDIT` + 17 块全过，advisor 复核 `APPROVE` 后 `--ff-only` 合入）。
- **Worktree / branch**: `.worktrees/exec-483-imagegate` / `exec-483-imagegate`（合并与复核完成后已 `git worktree remove --force` / `git branch -d` / `git worktree prune` 删除；`git worktree list` 只剩主检出；未 push）。`tag = exec-483-imagegate`。
- **BASE / commit**: `START_BASE = 2c027d0ef91812a396e30e924ada8f3513b31512`（含 476/478/479/480/481/482），唯一一笔提交 **`c33d212c4fc185b1eb933e3bca74db9e7fc3e4db`**（`perf(run): sniff image heads in turn image gate instead of decoding them`），精确 2 文件 `numstat`：`112 4 pkg/run/image_input.go`、`252 0 pkg/run/image_input_test.go`（+364/−4），提交后 `git status --porcelain` 完全为空，protected 路径（`transcript.go`、`pkg/tui/**`、`server.go`、`pkg/llm`、`pkg/state`、`pkg/architecture`、`plans/`）提交 diff 0 字节。trailer：`Signed-off-by` 精确 1/总 1、`Executed-by: qoqo/Kimi-K3.2-Flash@high` 1、`kmodel` 0；`scripts/check-commit-message.sh <file>` 与 stdin `-` 两种调用均 `rc=0`。
- **执行与字面替换**：4 个 `EDIT` 仅经 `edit_file` 按组序 `s1-oversized-test`(1) → `s2-impl`(2) → `s3-remaining-tests`(1) 应用（基线 `BASELINE_READY` 后才动第一笔代码）。17 个 `# plan483:` bash 提取为 `/private/tmp/fb483-exec-<slug>.sh` 执行，仅 3 个脚本做了许可替换（`precommit-static-vet`、`commit-one`、`done-scope` 各 1 处 `BASE=` 行换为字面 `START_BASE`；`commit-one` 内 2 处 `qoqo/Kimi-K3.2-Flash@max` 换为 `@high`）。`*-start` 块各只跑一次；后台 `pkg/run` 运行期间未运行任何其它 `go` 命令；`baseline-poll` 与 `after-run-poll` 各经 4 次 `*_RUNNING`（间隔 `sleep 20`）后第 5 次拿到成功 marker。Done 严格 `done-gates` → `done-scope` → 最后 `cleanup-baseline` 顺序。
- **advisor 独立复核（全部亲跑/亲自核对）**：
  1. 从 `START_BASE` blob 顺序回放 4 个 `EDIT`（每块 `count(Find)==1`），所得 2 文件与提交 `c33d212c` 的 2 个 blob **逐字节相等**；numstat、保护文件零 diff、porcelain 空、`check-commit-message.sh` 与 trailer 计数全部独立核验通过。
  2. advisor 独立比对执行器留在磁盘的全部 canonical wrapper `.sh` 脚本（及全部脚本集合计数）：17 个 canonical `.sh` 与计划原块逐字节相等，且**只有声明的 3 个脚本含上述精确替换**；逐一读取保留的 `.out` 文件核对全部 marker 在盘真实存在，`done-gates` `.out` 末行确为 `DONE_GATES_OK`、`done-scope` 末行确为 `DONE_SCOPE_OK base=2c027d0e… commits=1 files=2`；`baseline-poll` 5 个 `.attempt*.out` 前 4 次全为 `BASELINE_RUNNING` 第 5 次为 `BASELINE_READY`，`after-run-poll` 5 次前 4 次 `AFTER_RUN_RUNNING` 第 5 次含 `AFTER_RUN_SAME_SET ... diff=0` + `AFTER_POLL_DONE`。核完后 advisor 已清理全部 `/private/tmp/fb483-exec-*` wrapper 文件（清理后 `glob('/private/tmp/fb483-*')` 无残留），计划的 `cleanup-baseline` 此前也已清掉 `/private/tmp/fb483-<tag>-*` 内部文件。
  3. **advisor 亲跑重跑**（提交后 worktree，fresh 自写脚本而非复用执行器脚本）：`done-scope`（换字面 `START_BASE`）`rc=0` 末行精确 `DONE_SCOPE_OK base=2c027d0e… commits=1 files=2`；`precommit-arch` `rc=0`（`ARCH_OK full_rc=0 full_fail_lines=0 fanout_web_pass=2`）；`precommit-race` `rc=0`（`RACE_OK list=15 exit=0 top_pass=15 sub_pass=9 all_pass_lines=24 fail=0 data_race=0`）；advisor 直接跑 15 个门禁焦点测试非 `-race` `rc=0`、`top_pass=15 top_fail=0`。
  - **执行器报告的全量基线/改后红绿与 Done 实测值**（advisor 已核对应 `.out` 文件真实在盘且提交字节与计划回放一致）：`TOP_DRIFT_OK`（`START_BASE=2c027d0e…`）、`BOOTSTRAP_OK`、`BASELINE_READY rc=1 fails=5 build_failed=0 new483_in_base=0`（5 个基线失败为 `TestActionHookRecordsTheRequestingSubagentOnTheAction`、`TestAdoptedReminderCompactionUnique`、`TestEditInsideAnotherPrimaryWorkspaceStaysRefused`、`TestEditOutsideWorkspaceAppliesAfterApproval`、`TestEditOutsideWorkspaceFromSubagentAsksForApproval`）、`S1_RED_OK rc=1 top_pass=0 top_fail=1 build_failed=0 panic=0 top_run=1 msg=1 changed_files=1`、`S2_STATIC_OK parts_literal=1 ...` + `S2_GREEN exit=0 pass=1 fail=0 ...`（awk 顺序相对行 25 inline < 33 role guard < 36 FileRefs）、`S3_LIST_NEW_OK`/`S3_TABLE_OK`/`S3_SESSION_HISTORY_GREEN`/`S3_INLINE_OK` 四行、`B20_LIST_OK count=11`/`S3_B20_OK`/`S3_COMBINED_OK list=15 ... all_pass_lines=24 ...`、提交后 `done-gates` 内 `DONE_RUN_SAME_SET rc=1 base_rc=1 fails=5 diff=0 build_failed=0 hashes_match=1` 与末行 `DONE_GATES_OK`、`CLEANUP_OK tag=exec-483-imagegate`。全量 SAME-SET 一次通过（未触发 `TestAdoptedReminderCompactionUnique` 预存 flake 翻转差集）。本项不改 SQL 与存储层，无 MySQL/PostgreSQL live DB 腿适用。
- **Merge close-out 与合并后 smoke**：主检出 `dev` 在 `2c027d0e` 执行 `git merge --ff-only exec-483-imagegate` 快进到 `c33d212c4fc185b1eb933e3bca74db9e7fc3e4db`（无 lock 冲突），同批删 worktree/分支/prune 与 wrapper 临时文件。合并后主检出亲跑 smoke：15 个图片门禁焦点测试非 `-race`（`rc=0`）与全量 `./pkg/architecture`（`rc=0`）全绿（`POST_MERGE_483_SMOKE_OK`）。`plans/` 未提交未 stage，从未 push。
- **Maintenance 披露与边界（随代码交付）**：
  1. **3 类明示的单向「多拒」（假阳性）假阳性分类，绝不漏拒（假阴性）**：① tool 行存储了非四种图片的 `image/*` MIME（如 `image/tiff`）但文件头字节实为四种图片之一（tool 行重建器只按存储 MIME 走 `ImagePartWithin` 被拒 → false，门禁按字节嗅探计 true）；②消息行缺匹配占位文本（重建器找不到占位不替换 → false，门禁不复查占位存在计 true；非空 `file_id` 时 `ParseMessageParts` 恒生成占位故极难触发）；③文件头嗅探为四种图片但编码阶梯拒绝（> `llm.MaxImageDecodeBytes` 48 MiB、过大不可下采样 WebP、超像素上限、头后字节损坏导致解码失败 → `UnsendableImageNote`，门禁计 true——由 `s1` 超上限行为红钉住）。多拒只发生在本来就要拒图片的纯文本/已拒模型上并给出 `/model` 出路；漏拒会把像素发给文本模型吃 400 并重发整个会话，被测试严格禁止。注释/doc 中也不含 `entry.Message.Parts` 字面（全文件计数恰 1 为代码行）。
  2. **两次 transcript 读取刻意不合并**：门禁读（`chat_surface.go:382`）发生在 `dispatchUserTurnContent` 的 `RepairDanglingToolResults`（写事务改行）、`maybeAutoCompactBeforeAppend`（被拒回合跳过预压缩）和 `PersistUserTurn`（即使被拒也把本回合 user 行落库供 `/model` 后回看）之前；组装侧 `history()` 自己再跑 `RepairDanglingToolResults` 与内存 `withPendingToolResults`。合并会漏掉刚落库的本回合附件或读到 repair 前旧快照；消除的是门禁里的整图解码/缩放/base64，不是这两次 DB 读。`ImageTurnRefusal` 签名与 `attachesImage` 先短路顺序（`:125`/`:131`）未动。
  3. **字节嗅探与 512 字节窗口**：`llm.ImageMIMEType` 与 `NativeMediaMIMEType` 本就只读前 512 字节；`ImageMIMEType` 只返回 `jpeg/png/gif/webp`（不返回 `image/webp` 以外的 webp 变体/其它格式）且忽略 `path` 扩展名；`readFileHead` 读失败返回 `(nil, false)` 与文件不可读时重建换 note 一致。按字节而非扩展名由 `fake.png`（`.png` 名纯文本字节 `want: false`）钉死；`const imageSniffBytes = 512` 静态字面锚在 `s2`/提交前/`done-gates` 三处钉住防缩到 12 字节漏 WebP `VP` fourcc。FIFO/特殊文件阻塞与两次读之间 TOCTOU 属 BASE 同等级既有前提非新增回归（冷读探针证实）。
  4. **与 490 的关系（490 紧随其后执行）**：即使 490 落地也不要删本门禁的内联 `Parts` 扫描——`ContentTypeImageURL` 图片恒以内联写（`usage.go:145`）不走 `file_reference`，490 也不改 URL 图片，删掉内联扫描会对 URL 内联与未迁移内联漏拒。跨文件顺序耦合（`historyRefCarriesAnImage` 对齐 `rehydrateMessageFileMedia`/`rehydrateNativeMediaReference` 分支顺序）无类型系统强制，未来改 `transcript.go`/`message_parts.go`/`usage.go` 须同步复查偏差表与表测试。
