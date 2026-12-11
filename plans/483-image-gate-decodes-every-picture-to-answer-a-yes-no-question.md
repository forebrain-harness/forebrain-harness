# Plan 483: 图片门禁为了回答一个是非题，把整个会话的图片全部解码一遍——而它问的是「有没有图片」

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan
> in `plans/README.md` — unless a reviewer dispatched you and told you
> maintain the index.
>
> **Drift check (run first)**: `git ls-files --error-unmatch pkg/run/image_input.go
> pkg/run/image_input_test.go pkg/run/transcript.go pkg/tui/chat_surface.go
> pkg/tui/chat_session.go` 成功后，跑 `git diff --stat 10a49b81 -- <这五个文件>`
> 与 `git status --porcelain -- <这五个文件>`。**已知漂移（预期，不是 STOP）**：
> `pkg/tui/chat_session.go` 自基线起已有他人改动（+158/−7），所以第一条命令**非空是正常的**；
> 第二条必须为空。计划里的行号都指 `10a49b81`，`chat_session.go` 一律按符号找
> （`func (s *ChatSession) dispatchUserTurnContent`）。再确认内容锚
> （**行号漂移不算，内容不一致才算 STOP**）：
>
> ```bash
> grep -c 'func sessionHistoryCarriesImage' pkg/run/image_input.go                    # 期望 1
> grep -c 'rehydrateImageReferences(ctx, r.FileResolver, entries, NativeMediaKinds(ctx, r, sid), r.pageCount())' pkg/run/image_input.go   # 期望 1
> grep -c 'func rehydrateMessageFileMedia' pkg/run/transcript.go                      # 期望 1
> grep -c 'func transcriptCarriesFileReference' pkg/run/transcript.go                 # 期望 1
> grep -c 'imgPart, err = llm.ImageFile(absPath)' pkg/run/transcript.go               # 期望 1
> grep -c 'run.ImageTurnRefusal(ctx, s.runner(), sessionID' pkg/tui/chat_surface.go   # 期望 1
> grep -c 'func TestImageTurnRefusalCountsImagesAlreadyInTheConversation' pkg/run/image_input_test.go   # 期望 1
> grep -c 'func ImageMIMEType(path string, data \[\]byte) string' pkg/llm/llm.go      # 期望 1
> grep -c 'func NativeMediaMIMEType(path string, data \[\]byte) string' pkg/llm/native_media.go   # 期望 1
> ```

## Status

- **Priority**: P1（每个回合都付的固定开销，而且付的是**整会话图片的解码 +
  base64**，只为得到一个 bool。会话越长、图片越多，每一个后续回合越慢）
- **Effort**: L（改动本身约 40 行，但**正确性论证**是主要工作量：
  必须逐分支证明新谓词与 `rehydrateMessageFileMedia` 的判定一致，
  并诚实地把不一致的那一类写进计划）
- **Risk**: HIGH（改的是「一个回合该不该被拒绝」的门禁。判错的两个方向都有代价：
  假阴性 ⇒ 把图片发给一个纯文本模型，吃一个 provider 400；
  假阳性 ⇒ 拒绝一个本可以跑的回合。本计划的设计是**只可能假阳性，不可能假阴性**——
  但这条成立的前提是**新循环除了 `entry.FileRefs` 之外还要扫一遍 `entry.Message.Parts`
  里的内联图片 part**（`parts_json` 里的 `{"type":"image"}` 块：`/migrate` 导入的会话
  就是这种形状，它们没有 `file_reference`，只看引用会漏掉 ⇒ 假阴性）。
  假阳性只出现在一类极窄的输入上——见 Approach 的「可证明的偏差方向」）
- **Depends on**: 无。与 plan 476–482 全部不同文件；与 plan 490（把迁移图片收敛成 `file_reference`）
  也不同文件——490 落地并回填之后，本计划 Step 3 里那段扫 `entry.Message.Parts` 的循环可以删
  （那是另一个小改动，见 Maintenance）。
- **Category**: performance / correctness（run 的图片门禁）
- **Planned at**: commit `10a49b81`（dev），2026-12-10，源码零改动。下文行号均指该提交。

## Why this matters

### 一个回合读两遍会话记录，其中一遍把图片全解码了

每一个用户回合都经过这两步：

1. **门禁**（surface 层，回合开始前）：
   `pkg/tui/chat_surface.go:234`

   ```go
   	imageRefusal := run.ImageTurnRefusal(ctx, s.runner(), sessionID, len(submission.Attachments) > 0)
   ```

   gateway 走同一条：`pkg/gateway/server.go:2518`。

2. **组装请求**（run 层，回合中）：
   `pkg/run/transcript.go:162-175`

   ```go
   func (t transcriptSession) history(ctx context.Context, sessionID string) ([]llm.Message, error) {
   	if tool.ToolApprovalResumeFromContext(ctx) == nil {
   		_, _ = t.store.RepairDanglingToolResults(ctx, sessionID)
   	}
   	entries, err := t.store.ListTranscriptMessagesWithRefs(ctx, sessionID, 5000)
   	if err != nil {
   		return nil, err
   	}
   	transcript := rehydrateImageReferences(ctx, t.resolver, entries, t.mediaKindsFor(ctx, entries), t.pageCount)
   	if len(transcript) == 0 {
   		transcript = []llm.Message{}
   	}
   	return transcript, nil
   }
   ```

第 2 步必须把图片真的读出来——那些字节要发给模型，而且**必须逐字节稳定**
（prompt cache）。这一步没法省。

第 1 步的问题在于：它问的是一个**是非题**（「这个会话的历史里有没有图片？」），
却用第 2 步的**完整重建**去回答。`pkg/run/image_input.go:208-228`：

```go
// sessionHistoryCarriesImage reports whether the next request of the session
// would replay an image: its history is rebuilt exactly as the request builds
// it (transcriptSession.history) and searched for image parts.
func sessionHistoryCarriesImage(ctx context.Context, r *Runner, sessionID string) bool {
	sid := strings.TrimSpace(sessionID)
	if r == nil || r.Deps == nil || r.SessionStore == nil || sid == "" {
		return false
	}
	entries, err := r.SessionStore.ListTranscriptMessagesWithRefs(ctx, sid, 5000)   // :216
	if err != nil {
		return false
	}
	for _, msg := range rehydrateImageReferences(ctx, r.FileResolver, entries, NativeMediaKinds(ctx, r, sid), r.pageCount()) {   // :220
		for _, part := range msg.Parts {
			if part.Type == llm.ContentTypeImageBase64 || part.Type == llm.ContentTypeImageURL {
				return true
			}
		}
	}
	return false
}
```

`rehydrateImageReferences`（`transcript.go:368-374`）对每一行都跑
`rehydrateMessageMedia` → `rehydrateMessageFileMedia`（:411-507），而后者对每一个
图片引用做的是：

```go
		if msg.Role == llm.RoleTool {
			data, rerr := os.ReadFile(absPath)                    // :452  整个文件读进内存
			…
			imgPart, _, err = llm.ImagePartWithin(absPath, mime, data, 0)   // :459
		} else {
			imgPart, err = llm.ImageFile(absPath)                   // :462
		}
```

`llm.ImageFile`（`pkg/llm/llm.go:223-234`）= `os.ReadFile` + `ImageMIMEType` +
`ImagePartWithin`。`llm.ImagePartWithin`（`pkg/llm/image_scale.go:90`）=
解码头 → 若超预算或某边超 8000 像素则**逐级降采样重编码** → **base64 编码整张图**。

于是门禁的真实开销是：

- 最多 5000 行的会话记录全量读出并逐行 `ParseMessage`（第 2 步稍后**又做一遍**）；
- 会话里**每一张图片**：整文件读入 + 解码 + 可能的降采样重编码 + base64；
- 得到的结果是这些 part 的 `Type` 字段——一个 bool。

而且它**每回合都付**。看 `ImageTurnRefusal`（`image_input.go:112-135`）的两个分支：

```go
	provider, model, refused := imageInputRefusedModel(ctx, r)
	if !refused {
		provider, model = r.agentModelFor(ctx)
		if reason, recorded, err := recordedImageRefusal(ctx, r, sid, provider, model); err == nil && recorded {
			if attachesImage || sessionHistoryCarriesImage(ctx, r, sid) {     // :125
				return &ImageInputRefusedError{…, Observed: true}
			}
		}
		return nil
	}
	if !attachesImage && !sessionHistoryCarriesImage(ctx, r, sid) {           // :131
		return nil
	}
	return &ImageInputRefusedError{Provider: provider, Model: model}
```

- `refused == true`（catalog 说这个模型不收图片）且本条消息没带附件 ⇒ **:131 每回合都问**。
- 该会话+provider+model 上有一条 provider 拒绝记录（`recorded == true`）且本条消息没带附件 ⇒ **:125 每回合都问**。

第二种正是「会话里有一张图，provider 拒过一次」的长期状态：
之后**每一个回合**都把那张图解码一遍，只为了再次拒绝这个回合。

### 仓库里已经有一个「只读引用、不读文件」的同类谓词

`pkg/run/transcript.go:107-126`：

```go
// transcriptCarriesFileReference reports whether any stored row carries a
// file_reference typed as something other than an image. It reads the parsed
// references, never the files.
//
// A reference stored without a type does not count: the only way to store one
// that way is an image attached by bare path, so every untyped reference in
// practice is a picture, and counting them would pay for a capability lookup and
// a file read on every request of every conversation that ever pasted a
// screenshot.
func transcriptCarriesFileReference(entries []state.TranscriptEntry) bool {
	for _, entry := range entries {
		for _, ref := range entry.FileRefs {
			mime := strings.TrimSpace(ref.MIMEType)
			if mime != "" && !strings.HasPrefix(mime, "image/") {
				return true
			}
		}
	}
	return false
}
```

它的注释里那句「counting them would pay for a capability lookup and **a file read
on every request** of every conversation that ever pasted a screenshot」
正是本计划要修的同一个问题——只是修在**另一半**上。
非图片引用已经有人想到了不能读文件；图片引用这边还在整张解码。

### 现成的廉价嗅探工具（不需要新增 `pkg/llm` 函数）

`pkg/llm` 的两个 MIME 判定函数**都只看前 512 字节**，而且签名是 `(path, data)`：

```go
// ImageMIMEType names the MIME type of image bytes by sniffing the first 512
// bytes. Only the four formats every provider accepts are named; bytes that
// are a different image type (bmp, tiff…) or not an image at all report "",
// so a caller can tell "an image we can send" from everything else. The
// sniff is authoritative — a valid file of these formats always names itself
// by its magic bytes — and the file extension is never consulted …
// path is not read; it stays in the signature for the callers that have one.
func ImageMIMEType(path string, data []byte) string {          // pkg/llm/llm.go:245
	sniff := data
	if len(sniff) > 512 {
		sniff = sniff[:512]
	}
	switch sniffed := http.DetectContentType(sniff); sniffed {
	case "image/jpeg", "image/png", "image/gif", "image/webp":
		return sniffed
	}
	return ""
}
```

```go
// NativeMediaMIMEType names the MIME type of file bytes by sniffing the first
// 512 bytes, or "" when they are not a PDF, audio or video this build sends.
func NativeMediaMIMEType(path string, data []byte) string {     // pkg/llm/native_media.go:108
```

而且「只读文件头」这个做法在 `pkg/llm` 里已有先例，
`NativeMediaMIMETypeOfFile`（`pkg/llm/native_media.go:125-134`）：

```go
func NativeMediaMIMETypeOfFile(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	head := make([]byte, 512)
	n, _ := f.Read(head)
	return NativeMediaMIMEType(path, head[:n])
}
```

**所以本计划不需要给 `pkg/llm` 加任何东西**：只要一个读 512 字节的本地小助手，
配上两个已有的嗅探函数。

## Current state

### `rehydrateMessageFileMedia` 的完整判定树（新谓词必须逐分支对上）

`pkg/run/transcript.go:411-507`。逐分支列出，右列是「这一分支会不会产出图片 part」：

| # | 条件 | 行 | rehydrate 做什么 | 是图片吗 |
|---|---|---|---|---|
| 0 | `resolver == nil \|\| len(refs) == 0 \|\| (role != user && role != tool)` | :412 | 原样返回 | **否** |
| 1 | `mime != "" && !strings.HasPrefix(mime, "image/")` 且 `media.Any()` | :424-432 | `rehydrateNativeMediaReference` → 文件 part，或失败时 `UnsendableImageNote` 文本 | **否** |
| 2 | `mime != "" && !strings.HasPrefix(mime, "image/")` 且 `!media.Any()` | :424, :429 | `continue`，保留占位文本 | **否** |
| 3 | `mime == "" && media.Any()` 且 `rehydrateNativeMediaReference` 返回 true | :434-439 | 文件 part（或 note 文本），`continue` | **否** |
| 4 | `mime == ""`（且上面没接住）或 `mime` 以 `image/` 开头，`ResolveFilePath` 失败 | :440-444 | `continue`，保留占位文本 | **否** |
| 5 | 同上但解析成功，role == tool，`os.ReadFile` 失败 | :452-454 → :464 | `UnsendableImageNote` 文本 | **否** |
| 6 | 同上但解析成功，role == tool，读成功，`mime == ""` 时 `mime = llm.ImageMIMEType(absPath, data)`，然后 `ImagePartWithin` 失败 | :456-459 → :464 | `UnsendableImageNote` 文本 | **否** |
| 7 | 同上，`ImagePartWithin` 成功 | :459 | `imgPart` 替换占位 | **是** |
| 8 | role == user，`llm.ImageFile(absPath)` 失败 | :462 → :464 | `UnsendableImageNote` 文本 | **否** |
| 9 | role == user，`llm.ImageFile(absPath)` 成功 | :462 | `imgPart` 替换占位 | **是** |

分支 3 里 `rehydrateNativeMediaReference`（:554-587）自己的判定：

```go
	kind := llm.NativeMediaKindOfMIME(ref.MIMEType)      // :555  mime == "" ⇒ kind == ""
	if !media.Has(kind) && kind != "" {                  // :556  kind == "" ⇒ 不触发
		return false
	}
	…
	absPath, ok := resolver.ResolveFilePath(ctx, ref.FileID)   // :564
	if !ok {
		return false                                     // :567
	}
	if kind == "" {
		if kind = llm.NativeMediaKindOfMIME(llm.NativeMediaMIMETypeOfFile(absPath)); !media.Has(kind) {
			return false                                 // :571  ← 嗅探文件头
		}
	}
	part, err := llm.FileFromPath(absPath)               // :574
	if err != nil {
		… replacePlaceholder(parts, placeholder, llm.Text(note))
		return true                                      // :582  ← 失败也算「接住了」
	}
	…
	return true                                          // :586
```

关键：分支 3 的判定归结为 **`media.Has(NativeMediaKindOfMIME(NativeMediaMIMETypeOfFile(absPath)))`**
——一次 512 字节嗅探。这与本计划要做的事完全同类。

`ImageFile` 的失败条件（`pkg/llm/llm.go:223-234`）：

```go
	data, err := os.ReadFile(path)
	if err != nil { return …, fmt.Errorf("ImageFile: read %q: %w", path, err) }   // 读不到
	mimeType := ImageMIMEType(path, data)
	if mimeType == "" { return …, fmt.Errorf("ImageFile: unsupported image type …") }  // 不是那四种
	part, _, err := ImagePartWithin(path, mimeType, data, 0)
	return part, err
```

`ImagePartWithin` 的失败条件（`pkg/llm/image_scale.go:90-…`）：

```go
	if len(data) > MaxImageDecodeBytes {           // :94   48 MiB 以上
		return …, fmt.Errorf("image is too large to read (%d MiB); resize it first", …)
	}
	switch mime {
	case "image/jpeg", "image/png", "image/gif", "image/webp":
	default:
		return …, fmt.Errorf("image type %q cannot be sent to a provider; …", mime)   // :101
	}
	… 之后是 webp 不能降采样（:120-131）、像素天花板（:139）、解码失败 …
```

### 已被测试钉住的行为：文件没了就不算

`pkg/run/image_input_test.go:87-145` 的
`TestImageTurnRefusalCountsImagesAlreadyInTheConversation`，注释和断言：

```go
// … A stored image whose file is gone is not counted: no request would
// carry it.
func TestImageTurnRefusalCountsImagesAlreadyInTheConversation(t *testing.T) {
	…
	r := &Runner{Deps: &Deps{SessionStore: sess}, FileResolver: PathResolver{}}   // :105
	textOnly := withSessionModel("deepseek", "deepseek-v4-pro")                   // :106
	…
	if err := ImageTurnRefusal(textOnly, r, "s1", false); err != nil {
		t.Fatalf("no image anywhere must not be refused, got %v", err)            // :113-115
	}

	img := filepath.Join(t.TempDir(), "clip.png")
	data, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+/p9sAAAAASUVORK5CYII=")   // :118（1x1 PNG）
	…
	parts = state.AppendRawPartJSON(parts, state.FileReferencePartJSON(img, "clip.png", "image/png"))   // :127
	…
	if err := ImageTurnRefusal(textOnly, r, "s1", false); err == nil {
		t.Fatal("a stored image must refuse the next turn on a text-only model")  // :132-134
	}
	…
	if err := os.Remove(img); err != nil { … }                                    // :139
	if err := ImageTurnRefusal(textOnly, r, "s1", false); err != nil {
		t.Fatalf("an image no request can carry must not refuse the turn, got %v", err)   // :142-144
	}
}
```

**这个测试必须在改动后原样通过**——它同时钉住了「有效 PNG ⇒ true」和
「文件删除 ⇒ false」两侧。任何新谓词只要 `os.Open` 失败就返回 false，
第二条自然满足。

`PathResolver`（`transcript.go:296-304`）把 file_id 当绝对路径原样返回，
不检查存在性——所以存在性检查**必须**由读文件那一步承担。

### `pkg/run/image_input.go` 的当前 import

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

需要新增 `"os"` 和 `"github.com/forebrain-harness/forebrain-harness/pkg/state"`。
两者都**已经是 `pkg/run` 的既有依赖**（`transcript.go` 同时用了 `os.ReadFile`
和 `state.TranscriptEntry`），所以不新增任何包间边，
**不需要**重跑 `scripts/package-graph.sh`。

### 两次读不能合并：本回合的 user 行在两次读之间被写入

`pkg/tui/chat_surface.go`：

```go
	imageRefusal := run.ImageTurnRefusal(ctx, s.runner(), sessionID, len(submission.Attachments) > 0)   // :234  ← 第一次读
	if err := s.dispatchUserTurnContent(ctx, sessionID, ch, modelText, rowContent, rawInput, parts, userPartsJSON, imageRefusal, …); err != nil {   // :235
```

`pkg/tui/chat_session.go:2862-2877`（`dispatchUserTurnContent` 内部）：

```go
	if imageRefusal != nil && s.runSvc() != nil {
		// A refused message is kept without starting a run, …
		if err := s.runSvc().SessionBusy(durable, sessionID); err != nil {
			return err
		}
	}
	… 写入 user 行，PartsJSON: userPartsJSON …        // :2875-2877
```

也就是说：

- 门禁读的是**不含本回合 user 行**的会话；
- `history()` 读的是**含本回合 user 行**的会话（`transcript.go:230-238` 的注释
  「The pre-pipeline write in dispatchUserTurnContent already stored a plain user
  message」正是这件事）；
- 而且 `history()` 在读之前还跑了 `RepairDanglingToolResults`（:164），
  那是一次**写事务**，可能改动行。

**结论**：把第一次读的结果缓存给第二次用是**错的**——会漏掉用户自己刚发的那条消息
（包括它带的附件）。这也是 `attachesImage` 作为独立参数存在的原因：
本回合的附件不在历史里，只能由调用方告诉门禁。

## Approach

### Part A：把门禁的图片判定从「重建」换成「读引用 + 嗅文件头」

1. **在 `pkg/run/image_input.go` 加一个读文件头的小助手**，
   逐字照抄 `llm.NativeMediaMIMETypeOfFile`（`pkg/llm/native_media.go:125-134`）的形状：

   ```go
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
   ```

2. **加一个引用级谓词**，按 Current state 的判定树逐分支对齐：

   ```go
   // historyRefCarriesAnImage answers, from a stored reference alone, whether
   // rehydrateMessageFileMedia would put an image part where that reference's
   // placeholder sits. It mirrors the rehydrator's branch order —
   // transcript.go:411-507 — and reads at most the first 512 bytes of the file,
   // because both MIME sniffs are authoritative on the head.
   //
   // The one place it is coarser than the rehydrator is deliberate and one-way:
   // a file whose header names a sendable image but whose bytes the encoding
   // ladder still refuses (over llm.MaxImageDecodeBytes, a webp too big to
   // downscale here, over the pixel ceiling, or corrupt past its header) is
   // counted as an image, where the rehydrator would substitute an
   // llm.UnsendableImageNote and the request would carry no picture. It can
   // never go the other way — a non-empty ImageMIMEType is exactly the
   // rehydrator's own precondition for producing a part. Over-counting refuses a
   // turn in a conversation that is already being refused, with the sentence
   // that says how out; under-counting sends pixels to a model that cannot take
   // them and pays a provider 400 for it.
   func historyRefCarriesAnImage(ctx context.Context, resolver FileReferenceResolver, ref state.FileRefInfo, media llm.NativeMediaKinds) bool {
   	mime := strings.TrimSpace(ref.MIMEType)
   	if mime != "" && !strings.HasPrefix(mime, "image/") {
   		// A PDF, an audio clip or a video replays as a file part when the
   		// model takes that kind, and as the placeholder it has always been
   		// otherwise. Neither is an image (transcript.go:424-432).
   		return false
   	}
   	if resolver == nil {
   		return false
   	}
   	absPath, ok := resolver.ResolveFilePath(ctx, ref.FileID)
   	if !ok {
   		// An unresolved reference keeps its placeholder (transcript.go:440-444).
   		return false
   	}
   	head, ok := readFileHead(absPath, imageSniffBytes)
   	if !ok {
   		return false
   	}
   	if mime == "" && media.Any() {
   		// An untyped reference is asked which of the two it is, native media
   		// first, exactly as the rehydrator asks it (transcript.go:434 and
   		// :569-573).
   		if kind := llm.NativeMediaKindOfMIME(llm.NativeMediaMIMEType(absPath, head)); media.Has(kind) {
   			return false
   		}
   	}
   	// llm.ImageFile names no type for bytes that are not one of the four
   	// formats it sends, and llm.ImagePartWithin refuses the same four's
   	// complement — so an empty sniff here is the rehydrator's own "not an
   	// image part" (llm.go:229-231, image_scale.go:97-102).
   	return llm.ImageMIMEType(absPath, head) != ""
   }
   ```

3. **重写 `sessionHistoryCarriesImage` 的循环**，把 `rehydrateImageReferences`
   换掉，其余保持不变：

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
   		// rehydrateMessageFileMedia leaves every other role untouched
   		// (transcript.go:412), so a reference on an assistant or system row
   		// never becomes a part.
   		if entry.Message.Role != llm.RoleUser && entry.Message.Role != llm.RoleTool {
   			continue
   		}
   		// An image stored inline in parts_json replays as-is: ParseMessageParts
   		// rebuilds it as llm.ContentTypeImageBase64 / ImageURL
   		// (message_parts.go:553-566) and it has no file_reference for the loop
   		// below to see. /migrate writes exactly this shape (parse.go:378-390,
   		// codex_parse.go:373-397 and :679-693, workbuddy_parse.go:250-274), and
   		// so does any part whose SourcePath is empty (usage.go:178-196). The
   		// old gate saw them because it scanned the rebuilt parts; skipping this
   		// scan would under-refuse and send pixels to a model that cannot take
   		// them.
   		for _, part := range entry.Message.Parts {
   			if part.Type == llm.ContentTypeImageBase64 || part.Type == llm.ContentTypeImageURL {
   				return true
   			}
   		}
   		for _, ref := range entry.FileRefs {
   			if historyRefCarriesAnImage(ctx, r.FileResolver, ref, media) {
   				return true
   			}
   		}
   	}
   	return false
   }
   ```

   三处刻意保持原样：`sid` 的修剪、那四个 nil 守卫、
   `ListTranscriptMessagesWithRefs(ctx, sid, 5000)` 的 limit，
   以及「读失败就返回 false」的 fail-open 方向。

4. **补 import**：`"os"` 加到 `"log/slog"` 之后（字母序），
   `"github.com/forebrain-harness/forebrain-harness/pkg/state"` 加到
   `pkg/llm` 之后、`pkg/tool` 之前（字母序）。

### 可证明的偏差方向

这是本计划唯一的行为变化，必须写在代码注释里（上面第 2 步已含），也必须能一句话讲清：

| 输入 | 旧（重建） | 新（嗅探） | 方向 |
|---|---|---|---|
| 有效 PNG/JPEG/GIF/webp，文件在 | true | true | 一致 |
| 文件不存在 / 打不开 | false | false | 一致 |
| 引用无法解析（`ResolveFilePath` 返回 !ok） | false | false | 一致 |
| 存的 mime 是 `application/pdf` / `audio/*` / `video/*` | false | false | 一致 |
| 存的 mime 是 `image/tiff`、`image/bmp` 等非四种，**字节也是非四种** | false（user 行 `ImageFile` 嗅探为空；tool 行 `ImagePartWithin` :101 拒） | false（嗅探返回 ""） | 一致 |
| 存的 mime 是非四种，但**字节其实是 PNG** | user 行 true（`ImageFile` 只看字节）；tool 行 false（存的 mime 非空时不嗅探，直接喂 `ImagePartWithin`） | true | user 行一致；tool 行**假阳性**（多计，安全方向） |
| 存的 mime 说是 `image/png`，字节其实是文本 | false（`ImageFile` :229 拒） | false（嗅探返回 ""） | 一致 |
| mime 为空 + 字节是 PDF + `media.PDF` | false | false | 一致 |
| mime 为空 + 字节是 PNG | true | true | 一致 |
| assistant / system 行上的引用 | false（:412 早返回） | false（role 过滤） | 一致 |
| `parts_json` 内联 `image` 块（`/migrate` 写入，或 `SourcePath` 为空的图片 part；**没有 `file_reference`**） | true（重建后的 `msg.Parts` 里就是图片 part） | true（**必须显式扫 `entry.Message.Parts`**） | 一致（漏扫就是假阴性） |
| 引用解析成功、文件可读，但该行的占位文本不在（`rehydrateMessageFileMedia:492-503` 找不到 placeholder 就 `continue`） | false | true | 假阳性（多计，安全方向） |
| **头部有效但编码阶梯拒绝**（>48 MiB、过大 webp、超像素天花板、头之后损坏） | **false**（`UnsendableImageNote` 文本） | **true** | **唯一偏差：假阳性** |

**为什么这个偏差可以接受**：假阳性只发生在「会话里有一张**损坏或超大**的图片」
且「模型是纯文本的或已记录过一次 provider 拒绝」时——而这个组合下**这个会话本来
每一个回合都在被拒**。多拒一次的代价是用户再看一遍那句已经在看的话
（含 `/model` 的恢复指引）；反方向的代价是把像素发给一个收不了的模型，
吃一个 provider 400 并重发整个会话。**假阴性一侧靠两件事堵住**：引用级谓词与判定树
逐分支对齐（Step 4 的表格），以及新循环显式扫 `entry.Message.Parts` 里的内联图片（Step 3、Step 5b）。门禁自己的设计原则也是这个方向
（`image_input.go:71-75`：「refusing an endpoint that actually accepts images is
worse than sending one request it rejects」——注意那句话说的是**endpoint 未知**
时宁可放行；这里 endpoint 是**已知不收图片**的，所以放行才是错的那一侧）。

### Part B：两次读为什么不合并——以及剩下多少

**这一部分不改代码**，是审计条目 F15 的结论，写在这里是为了让下一个人不再重新推一遍。

如 Current state 最后一节所证：

1. 门禁读的是**不含本回合 user 行**的会话（`chat_surface.go:234` 在
   `dispatchUserTurnContent` 之前，后者在 `chat_session.go:2875-2877` 写入该行，
   且 `imageRefusal != nil` 时**照样写**）；
2. `history()` 读的是**含该行**的会话，而且读之前先跑
   `RepairDanglingToolResults`（`transcript.go:164`，一次写事务，可能改行）；
3. 因此把 (1) 的结果缓存给 (2) 会**丢掉用户刚发的那条消息及其附件**——
   这不是性能优化，是丢消息。

Part A 之后剩下的重复成本是：每回合**一次** `ListTranscriptMessagesWithRefs`
（最多 5000 行的 SQL + 逐行 `ParseMessage` + `ExtractFileRefInfos`），外加 `NativeMediaKinds(ctx, r, sid)`
自己的一次 store 读（`native_media.go:45-70`；旧实现也调它，不是新增）。
图片解码、降采样、base64 全部消失，`rehydrateImageReferences` 不再被**门禁**调用
（`transcriptSession.history` 每回合仍然调它一次——那是请求组装路径，必须保留）。

**不要**顺手做这两件事（都是 owner 的决定，不是本计划的范围）：

- 加一个 `SessionStore.SessionCarriesImageRef(ctx, sessionID) (bool, error)`
  用 `LIKE '%"file_reference"%'` + `LIMIT 1` 做否定快路径。它能把纯文本会话的
  门禁降到一次索引探针，但 `LIKE` 匹配 `parts_json` 的字符串形状是脆的
  （`state.AppendRawPartJSON` / `MessagePartsJSON` 的输出格式一改就静默失效），
  而且它无法回答「引用能不能解析、文件在不在」——那正是既有测试钉住的部分。
  要做，得连带一个 schema 级的列或索引，属于 schema 变更。
- 把 `history()` 的重建结果缓存到回合级。prompt cache 的逐字节稳定性依赖
  每次请求都用同一套 `rehydrateMessageFileMedia` 现场推导；一个跨请求的缓存
  会在 `/model` 切换、`media.Any()` 变化时给出陈旧答案（`transcript.go:83-88`
  的注释明确说了 `nativeMedia` 是**每请求读**的，就是为了 `/model` 能立刻生效）。

### 明确不做的其他事

- **不改 `rehydrateImageReferences` / `rehydrateMessageMedia` /
  `rehydrateMessageFileMedia` 的任何一行**。它们是请求组装路径，
  prompt cache 的逐字节稳定性在那里，动它不在本计划范围内。
- **不给 `pkg/llm` 加函数**。`ImageMIMEType` 和 `NativeMediaMIMEType` 已经够用。
- **不改 `ImageTurnRefusal` 的分支结构**。两个 `sessionHistoryCarriesImage`
  调用点（:125、:131）的位置和短路顺序都是对的：`attachesImage ||` 在前，
  已经避免了本回合带附件时的历史查询。
- **不改 `pkg/gateway/server.go:2518`、`pkg/tui/chat_surface.go:234`** 的调用方。
  函数签名不变。
- **不加计时器、不加缓存、不加平台分支。**

## Files to change

| 文件 | 改动 | 规模 |
|---|---|---|
| `pkg/run/image_input.go` | import 加 `os`、`pkg/state`；新增 `imageSniffBytes`、`readFileHead`、`historyRefCarriesAnImage`；重写 `sessionHistoryCarriesImage` 的循环体（引用循环 + 一段扫 `entry.Message.Parts` 内联图片的循环）与文档注释 | +75 / −9 行 |
| `pkg/run/image_input_test.go` | 新增 `TestHistoryRefCarriesAnImageJudgesAReferenceWithoutDecodingIt`（表格）、`TestSessionHistoryCarriesImageCountsAnOversizedPictureItCannotDecode`（偏差钉住）、`TestSessionHistoryCarriesImageCountsAnInlineImagePart`（内联图片） | +170 行 |

**不在范围内**（不要碰）：`pkg/run/transcript.go`、`pkg/llm/*`、
`pkg/tui/*`、`pkg/gateway/*`、`pkg/state/*`。

## Verification

```bash
# 在你自己工作区的根目录执行（不要 `cd` 到别的 checkout——被派发到 worktree 时那会跑错树）
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"

gofmt -l cmd pkg third_party plugins
# 期望：空

CGO_ENABLED=1 go vet -tags fts5 ./...
# 期望：静默

FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -count=1
# 期望：ok

FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/llm ./pkg/state ./pkg/tui ./pkg/gateway -count=1
# 期望：四个都 ok（本计划不改它们，但它们覆盖门禁的调用方与嗅探函数）

CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 2>&1 | grep -E '^\s*--- FAIL' | sort | diff /tmp/arch-before.txt -
# 期望：无输出（FAIL 名单与改动前逐行相同；基线 `10a49b81` 上是
# `TestImportsAreGroupedStdlibFirst` 与 `TestSQLiteStatementsUnchanged` 两条）。
# 改动前先跑一次存基线：
#   FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 2>&1 | grep -E '^\s*--- FAIL' | sort > /tmp/arch-before.txt
```

不新增包间 import 边（`os` 是标准库，`pkg/state` 已是 `pkg/run` 的依赖），
所以**不需要**重跑 `scripts/package-graph.sh` / 更新 `graph.json`。

## Steps

### Step 1 — 补 import 与文件头助手

在 `pkg/run/image_input.go` 的 import 块里加 `"os"`（`"log/slog"` 之后）和
`"github.com/forebrain-harness/forebrain-harness/pkg/state"`（`pkg/llm` 之后）。
在文件末尾（`imageInputRefusedModel` 之后——`sessionHistoryCarriesImage` 在它前面）加 Approach 第 1 步的
`imageSniffBytes` 与 `readFileHead`，注释照抄。

**Verify**:

```bash
gofmt -l pkg/run/image_input.go            # 期望：空
CGO_ENABLED=1 go vet -tags fts5 ./pkg/run  # 期望：静默
grep -c 'func readFileHead' pkg/run/image_input.go    # 期望 1
```

此时 `readFileHead` 还没有调用方。Go 允许未使用的**函数**（只报未使用的
局部变量和 import），所以 vet 应当静默。若你的 Go 版本报 unused，
跳到 Step 2 再一起验。

### Step 2 — 加引用级谓词

在 `readFileHead` 之后加 Approach 第 2 步的 `historyRefCarriesAnImage`，
**注释整段照抄**——那段注释是这个函数唯一的正确性论证，删了它就只剩代码。

**Verify**:

```bash
gofmt -l pkg/run/image_input.go                                  # 期望：空
CGO_ENABLED=1 go vet -tags fts5 ./pkg/run                        # 期望：静默
grep -c 'func historyRefCarriesAnImage' pkg/run/image_input.go   # 期望 1
```

### Step 3 — 重写 `sessionHistoryCarriesImage`

按 Approach 第 3 步替换整个函数（含文档注释）。**保留**四个 nil 守卫、
`sid` 修剪、`ListTranscriptMessagesWithRefs(ctx, sid, 5000)`、
读失败返回 false。

**Verify**:

```bash
gofmt -l pkg/run/image_input.go                                       # 期望：空
grep -c 'rehydrateImageReferences' pkg/run/image_input.go             # 期望 0（调用已移除）
grep -c 'rehydrateImageReferences' pkg/run/transcript.go              # 期望：与改动前一致（定义与其他调用方未被触碰）
grep -c 'func sessionHistoryCarriesImage' pkg/run/image_input.go      # 期望 1
grep -c 'ListTranscriptMessagesWithRefs(ctx, sid, 5000)' pkg/run/image_input.go   # 期望 1
grep -c 'entry.Message.Parts' pkg/run/image_input.go                # 期望 1（内联图片那段扫描）
```

**先跑既有测试，这是本步的主要回归网**：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run \
  -run 'TestImageTurnRefusal|TestImageInputRefusal|TestImageRefusal' -count=1 -v
# 期望：全部 PASS，特别是
#   TestImageTurnRefusalCountsImagesAlreadyInTheConversation
#   （它同时钉住「有效 PNG ⇒ 拒绝」和「文件删除 ⇒ 不拒绝」）
```

若 `TestImageTurnRefusalCountsImagesAlreadyInTheConversation` 挂了：
先检查 role 过滤有没有把 user 行也滤掉（`entry.Message.Role != llm.RoleUser`），
再检查 `readFileHead` 是否在 `os.Open` 失败时返回了 `false`。
**不要改测试去迁就实现**——它钉住的是 owner 确认过的行为。

### Step 4 — 表格测试：新谓词与判定树逐分支对齐

在 `pkg/run/image_input_test.go` 末尾加：

```go
// TestHistoryRefCarriesAnImageJudgesAReferenceWithoutDecodingIt walks the
// reference-level predicate branch by branch against the decisions
// rehydrateMessageFileMedia makes (transcript.go:411-507). Every row here is a
// row the two must agree on; the one input they deliberately disagree about is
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
			ref:      state.FileRefInfo{FileID: text, Label: "notes.txt", MIMEType: "image/png"},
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
			ref:      state.FileRefInfo{FileID: text, Label: "notes.txt"},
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
```

注意 `PathResolver.ResolveFilePath`（`transcript.go:298-304`）对**相对路径**返回
`("", false)`，所以「a reference no resolver can name」那一行不需要造假 resolver。

**Verify**:

```bash
gofmt -l pkg/run/image_input_test.go
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run \
  -run 'TestHistoryRefCarriesAnImageJudgesAReferenceWithoutDecodingIt' -count=1 -v
# 期望：9 个子测试全部 PASS
```

### Step 5 — 钉住唯一的偏差

```go
// TestSessionHistoryCarriesImageCountsAnOversizedPictureItCannotDecode pins the
// one input where the gate and the rehydrator deliberately disagree: a file
// whose header names a sendable image but whose size puts it past
// llm.MaxImageDecodeBytes. The rehydrator refuses it and substitutes an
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

**Verify**:

```bash
gofmt -l pkg/run/image_input_test.go
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run \
  -run 'TestSessionHistoryCarriesImageCountsAnOversizedPictureItCannotDecode' -count=1 -v
# 期望：PASS，且耗时在秒级以下（稀疏文件，不真写 48 MiB）
```

**这一步也要做红→绿方向的反向确认**，用**手工回退**而不是 stash：
把 `sessionHistoryCarriesImage` 的循环体临时换回 `rehydrateImageReferences` 版本
（**保留** `historyRefCarriesAnImage` / `readFileHead` / `imageSniffBytes` 的定义——Step 4 的表格测试
引用它们，stash 掉整个文件会让 `pkg/run` 编译失败，拿到的是 build failed 而不是红），
再跑这个测试。期望 **FAIL**，失败信息是 `an oversized picture is counted: the gate reads the header,
not the ladder's verdict`（旧实现读整个文件，`ImagePartWithin` 在 `image_scale.go:94-96` 拒绝，返回 false）。
跑完立刻把循环体换回去。

> **不要用 `git stash`**（这个树里可能还有别人的未提交改动）；任何情况下都不要
> `git checkout --` 或 `git reset --hard`。

### Step 5b — 内联图片（`parts_json` 里的 `image` 块）必须被数到

这一步钉住 Approach 第 3 步新加的那段扫描：一张**内联**存进 `parts_json` 的图片
（`/migrate` 导入的会话就是这种形状）没有 `file_reference`，只看 `entry.FileRefs` 会漏掉它，
门禁就会把像素发给一个纯文本模型。在 `pkg/run/image_input_test.go` 末尾追加：

```go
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
```

**Verify**：`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -run 'TestSessionHistoryCarriesImageCountsAnInlineImagePart' -count=1 -v` → PASS。
（`image_input_test.go` 已 import `context` / `encoding/base64` / `os` / `path/filepath` / `testing` / `llm` / `state`，不需要新增。）

### Step 6 — 全套门禁

跑 Verification 一节的完整命令序列。

**Verify**: 全部符合期望；`pkg/architecture` 的 FAIL 名字数量与改动前一致。

## Test plan

| 测试 | 文件 | 类型 | 断言 |
|---|---|---|---|
| `TestImageTurnRefusalCountsImagesAlreadyInTheConversation` | `pkg/run/image_input_test.go`（既有，:94-145） | 回归网（**主要**） | 空会话不拒；存一张 1x1 PNG ⇒ 拒；删掉文件 ⇒ 不拒；未知模型 ⇒ 不拒 |
| `TestImageTurnRefusalRemembersWithoutBeingATextOnlyModel` | `pkg/run/image_input_test.go`（既有，:523） | 回归网 | `recorded` 分支（:125）仍按记录拒绝 |
| `TestHistoryRefCarriesAnImageJudgesAReferenceWithoutDecodingIt` | `pkg/run/image_input_test.go` | 单元（新，9 行表格） | 判定树里所有「两边必须一致」的分支 |
| `TestSessionHistoryCarriesImageCountsAnOversizedPictureItCannotDecode` | `pkg/run/image_input_test.go` | 红→绿（新） | 唯一的偏差方向被钉住：超解码上限的图 ⇒ 计入 ⇒ 拒绝 |
| `TestSessionHistoryCarriesImageCountsAnInlineImagePart` | `pkg/run/image_input_test.go` | 回归（新，Step 5b） | `parts_json` 内联 `image` 块（无 `file_reference`）必须被数到——漏了就是假阴性 |
| `pkg/run` / `pkg/llm` / `pkg/state` / `pkg/tui` / `pkg/gateway` 全套 | — | 既有回归 | 全 ok |

**没有基准测试（benchmark），这是刻意的**：本计划的收益是「不再读整张图片」，
而基准测试要显示它就得在测试里造大图片，那会让 `pkg/run` 的测试套件变慢且占磁盘。
Step 5 的稀疏文件已经从另一个方向证明了同一件事（旧实现会去读 48 MiB + 1 字节，
新实现只读 512 字节）。若 owner 想要一个数字，见 Maintenance。

## Done criteria

```bash
# 在你自己工作区的根目录执行（不要 `cd` 到别的 checkout）

# 新代码
grep -c 'const imageSniffBytes = 512' pkg/run/image_input.go                        # 1
grep -c 'func readFileHead(path string, n int) (\[\]byte, bool)' pkg/run/image_input.go   # 1
grep -c 'func historyRefCarriesAnImage' pkg/run/image_input.go                      # 1

# 重建调用已从门禁移除
grep -c 'rehydrateImageReferences' pkg/run/image_input.go                           # 0
grep -c 'r.pageCount()' pkg/run/image_input.go                                      # 0

# 请求组装路径一行未动（不能拿 10a49b81 当基线：pkg/llm / pkg/tui / pkg/gateway / pkg/state
# 自基线起已有 21 个文件的无关改动，基线 diff 永远非空）
git diff --stat $BASE -- pkg/run/transcript.go pkg/llm pkg/tui pkg/gateway pkg/state
# 期望：空输出（$BASE = 你开工时的 `git rev-parse HEAD`）

# 只改了这两个文件
git diff --stat $BASE -- . ':!plans'
# 期望：只有 pkg/run/image_input.go 与 pkg/run/image_input_test.go
git status --porcelain
# 期望：这两个文件 + plans/README.md 的状态行（若你被要求维护索引）

# 新测试
grep -c 'func TestHistoryRefCarriesAnImageJudgesAReferenceWithoutDecodingIt' pkg/run/image_input_test.go   # 1
grep -c 'func TestSessionHistoryCarriesImageCountsAnOversizedPictureItCannotDecode' pkg/run/image_input_test.go   # 1
grep -c 'func TestSessionHistoryCarriesImageCountsAnInlineImagePart' pkg/run/image_input_test.go   # 1

# 守卫与 fail-open 方向都还在
grep -c 'if r == nil || r.Deps == nil || r.SessionStore == nil || sid == ""' pkg/run/image_input.go   # ≥1
grep -c 'ListTranscriptMessagesWithRefs(ctx, sid, 5000)' pkg/run/image_input.go     # 1

export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
gofmt -l cmd pkg third_party plugins                                                # 空
CGO_ENABLED=1 go vet -tags fts5 ./...                                               # 静默
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -count=1   # ok
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/llm ./pkg/state ./pkg/tui ./pkg/gateway -count=1   # 四个 ok
```

## STOP conditions

1. `TestImageTurnRefusalCountsImagesAlreadyInTheConversation` 在 Step 3 之后失败，
   而你**已经**核对过 role 过滤和 `readFileHead` 的 `os.Open` 分支：
   说明判定树里有一条本计划没看到的分支。STOP，把失败输出和你读到的
   `rehydrateMessageFileMedia` 现状一起汇报。**不要改这个测试。**
2. `rehydrateMessageFileMedia`（`transcript.go:411-507`）的实际内容与本计划
   Current state 的判定树表格不一致（多了一条分支、少了一条、
   `mime == ""` 的处理顺序变了）：表格是整个正确性论证的基础。STOP。
3. `llm.ImageMIMEType` 或 `llm.NativeMediaMIMEType` 的签名或「只看前 512 字节」
   的性质变了（例如改成读整个 `data`，或不再返回 ""）：廉价嗅探的前提没了。STOP。
4. 你发现必须修改 `pkg/run/transcript.go` 才能让新谓词对上：
   那意味着你在把重建路径改成配合门禁，方向反了。STOP。
5. 你发现自己想给 `pkg/llm` 加一个 `ImageMIMETypeOfFile`：不需要，
   Approach 第 2 步用的是已有的 `(path, data)` 版本配本地 `readFileHead`。
   若你认为必须加，STOP 并说明理由。
6. Step 5 的反向确认里，旧实现**也**返回 true：说明 `llm.MaxImageDecodeBytes`
   的值或 `ImagePartWithin` 的 :94 检查与计划描述不符，这个测试钉不住任何东西。
   STOP，汇报 `grep -n 'MaxImageDecodeBytes' pkg/llm/image_scale.go` 的实际输出。
7. `pkg/architecture` 出现新的 FAIL 名字：本计划不新增包间边
   （`os` 是标准库，`pkg/state` 已是 `pkg/run` 的依赖）。新增失败说明动了别的。STOP。
8. 有人（或你自己）提议把新谓词的假阳性也消掉，方法是「读整个文件但不 base64」：
   那仍然要读整张图，收益的大头（I/O 与内存）就没了。STOP，把提议交给 owner。
9. 你发现 `entry.Message.Parts` 里的内联图片在重建后**不会**变成图片 part
   （`ParseMessageParts` 的 `image` 分支变了，或 `MessagePartsJSON` 不再写内联块）：
   Step 5b 的前提不成立，STOP 并汇报——**不要**因此删掉那段扫描。

## Maintenance

- **plan 490 落地后可以删掉 Step 3 的内联扫描**：`plans/490-migrated-images-become-file-references.md`
  把 `/migrate` 写入的内联块换成 `file_reference` 并回填已导入的行；回填完成后
  （那个计划的 `TestBackfillLeavesNoInlineImageBlocks` 绿）本计划 Step 3 的那段循环只剩 URL 型内联图片
  还靠它——删不删由 owner 决定，删之前先跑那个测试。

- **判定树会变**：`rehydrateMessageFileMedia`（`transcript.go:411-507`）和
  `rehydrateNativeMediaReference`（:554-587）是 `historyRefCarriesAnImage` 的
  规格。改任一条分支，都要回头核对 Step 4 的表格测试是否还覆盖到，
  并在偏差表里加一行。**这两处之间的距离是本计划留下的唯一长期负担**，
  而它没有类型系统能替你看住——只有那张表。
- **想要一个性能数字**：给 `pkg/run` 加一个 `BenchmarkSessionHistoryCarriesImage`，
  夹具用 `t.TempDir()` 下一张真实的大图（≥3 MiB，触发 `ImagePartWithin` 的
  降采样阶梯），会话里放 20 行各带一张。跑
  `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -run '^$' -bench BenchmarkSessionHistoryCarriesImage -benchtime 10x`
  （先 `export PKG_CONFIG_PATH=…`）对比改动前后。**不要**把这个基准提交进仓库（它需要几 MB 的测试资产），
  只在需要向 owner 报数时临时跑。
- **若 owner 决定做 Part B 里的 SQL 快路径**：正确的形状是给
  `fb_transcript` 加一个 `has_file_ref` 之类的生成列或索引，
  而不是 `LIKE` 匹配 `parts_json`。那是 schema 迁移，走 `pkg/state/dbx`
  的迁移路径，并且要同时回答「引用能否解析」「文件在不在」——
  所以它只能是**否定快路径**（没有引用 ⇒ 一定 false），
  不能是完整答案。
- **review 时盯什么**：
  (1) `readFileHead` 在 `os.Open` 失败时必须返回 `false`，不是返回空切片 + `true`
  ——「文件没了不算」这条被既有测试钉住，靠的就是这一行；
  (2) role 过滤是 `!= user && != tool`，不是只留 `user`
  ——工具行读出的图片同样会被重放（`transcript.go:447-460`）；
  (3) `mime != "" && !strings.HasPrefix(mime, "image/")` 的早返回必须在
  `resolver == nil` 检查**之前**，与 `rehydrateMessageFileMedia:424` 的顺序一致
  （顺序反了不会算错，但会让「无 resolver 的调用方」多做一次无谓的判断，
  也和被镜像的代码不像了）；
  (4) 有没有人顺手把 `historyRefCarriesAnImage` 用到请求组装路径上——
  **绝对不行**，那条路径要的是 part 本身，不是 bool。
