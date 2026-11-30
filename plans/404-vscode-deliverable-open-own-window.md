# Plan 404: 交付物点击只碰本项目的 VS Code 窗口——已开则聚焦，未开则新开

> **Executor instructions**: 按步执行，每步先跑验证命令并确认预期结果再进下一步。命中「STOP conditions」就停下报告，不要即兴改设计。
>
> **Drift check（先跑）**：
> - `git diff --stat 05463324 -- pkg/tui/vscode_open.go pkg/tui/vscode_open_test.go` → 必须为空
> - `git status --porcelain -- pkg/tui/vscode_open.go pkg/tui/vscode_open_test.go` → 必须为空
>
> drift check 只覆盖两个 Go 文件：`plans/README.md` 与 `plans/` 下 400/402/403 是并行 agent 正在写的共享文件，
> 把它们纳入闸门只会误报（它们的改动不是 drift）。只有上面两个 Go 文件内容不符才是 STOP。

## Status

- **Priority**: P1（交付物点击是高频入口，破坏的是用户其它项目的工作现场）
- **Effort**: S
- **Risk**: MED（唯一「交付物→编辑器」路径，参数语义变化对外可见；已用真机 + VS Code 源码定死机制）
- **Depends on**: none
- **Category**: bug
- **Planned at**: commit `05463324`，2026-11-30
- **Issue**: 无（owner 口述报障）

## Why this matters

TUI 交付物列表里点一行文本交付物，走 `pkg/tui/vscode_open.go` 的阶梯：SCM diff（捆绑扩展 `forebrain.deliverable-open`）→ `--diff` 兜底 → 纯编辑器 → 系统查看器。第一级先执行 `code -r <git 仓库根>`。`-r` / `--reuse-window` 的语义是「把文件夹塞进**最后活跃的那个窗口**」，不判断那个窗口装的是哪个项目——于是 owner 的其它项目窗口被本项目的文件夹顶掉（在用户眼里就是「把已经打开的其它项目窗口关掉了」）。

owner 的验收契约（原话）：「每次点击交付物列表行，如果没有已经打开的本项目的 vscode 窗口的情况下，应该新开一个本项目的 vscode 窗口，而不要关闭其他项目的 vscode 窗口」。修好后：本项目窗口已开 → 聚焦它；没开 → 新开一个本项目窗口；其它项目的窗口一个都不动。

owner 2026-11-30 追加裁决（评审提出两处残余后）：「本期一并加固到『绝不可能落错窗口』」——所以本计划除修掉 `-r`
外，还要求「落位精确」（`--new-window`，免疫 `window.openFoldersInNewWindow=off`）与「投递前确认目标窗口已起来」
（`--status` 的 Workspace Stats 闸门）。这两条都在下面「修复设计」里给出实测出处。

## 根因（证据链，已核实）

### 现场实证（本机 VS Code 1.148.0，commit `661626d0`）

窗口标题用 `osascript -e 'tell application "System Events" to get name of every window of process "Code"'` 读取：

```
code /tmp/fbprobe-a        → [fbprobe-a]                  （1 个窗口）
code /tmp/fbprobe-b        → [fbprobe-b, fbprobe-a]        （2 个：不带参数的文件夹打开＝新窗口）
code -r /tmp/fbprobe-c     → [fbprobe-c, fbprobe-a]        （2 个：fbprobe-b 的窗口被塞成了 fbprobe-c，原窗口消失）
code /tmp/fbprobe-a（已开） → [fbprobe-a, fbprobe-c]        （2 个：只是聚焦已有窗口，没有重复开）
```

最后一行是修复后要依赖的语义：**不带 `-r` 的 `code <文件夹>` = 有窗口装着它就聚焦它，没有才新开**。

同一会话里用 `code --status` 的 Workspace Stats 复核过同一批窗口（`|  Window (fbprobe-a)` / `|  Window (fbprobe-c)`
等）：`-r` 之后只剩 a 与 c，b 的窗口确实没了——与上面的标题列表一致。后续加固的两条实测
（`code --new-window <已开目录>` 只聚焦不重开、`code --new-window <新目录>` 不动别的窗口）也在同一台机器上跑过，
细节见「修复设计」。

### VS Code 自身源码（安装包内，佐证上面四行）

- `out/vs/code/node/cliProcessMain.js`：`reuse-window`（别名 `-r`）是 CLI 选项。
- `out/mainImpl.js` 的 `startOpenWindow`：
  `preferNewWindow: !n["reuse-window"] && !n.wait`，`forceReuseWindow: n["reuse-window"]`。
- 同文件 `shouldOpenNewWindow`：`openFolderInNewWindow = (preferNewWindow || forceNewWindow) && !forceReuseWindow`
  ⇒ 带 `-r` 时 `openFolderInNewWindow` 恒为 false。
- 同文件 `doOpen`：文件夹先看有没有窗口已经装着它（有就 `focusMainOrChildWindow` 聚焦），否则交给
  `doOpenFolderOrWorkspace(..., openFolderInNewWindow)` —— false 时落到「最后活跃窗口」。

结论：`-r <root>` 不是「聚焦装着这个项目的窗口」，而是「把这个项目塞进最后活跃的窗口」。dev 代码把这条
错误语义当成「聚焦本项目窗口」在用。

### 打开路径的调用点

`pkg/tui/vscode_open.go:94-109`（阶梯）→ `:111-123`（SCM 级）→ `:177-189`（`--diff` 兜底）。当前代码：

```go
// :105  纯编辑器级
if err := runVSCodeCLI(code, 10*time.Second, "-r", path); err == nil {

// :111-123  SCM 级
func openDeliverableSCMDiff(code, root, path string) error {
	if err := ensureDeliverableExt(code); err != nil {
		return err
	}
	// -r focuses the window already holding the project; --open-url then lands
	// in that window because the URI goes to the last-active one.
	if err := runVSCodeCLI(code, 15*time.Second, "-r", root); err != nil {
		return err
	}
	waitVSCodeReady(code)
	link := "vscode://" + deliverableExtID + "/change?path=" + url.QueryEscape(path) + "&root=" + url.QueryEscape(root)
	return runVSCodeCLI(code, 10*time.Second, "--open-url", link)
}

// :177-189  --diff 兜底（`openTextInVSCode:100` 调用）
func openDeliverableDiffFallback(code, path string) error {
	...
	return runVSCodeCLI(code, 15*time.Second, "-r", "--diff", basePath, path)
}
```

`:115-116` 的注释就是错误前提的书面记录。

### 排除的竞争解释

- **有人杀 VS Code 进程**：全仓 Go/JS 源码里没有任何 `killall`/`pkill`/`osascript quit` 动 VS Code；且实测窗口
  总数全程是 2（进程没被杀，是窗口的 workspace 被替换）。
- **`--open-url` 自己开窗口**：`mainImpl.js` 的 `start()` 只在 `getWindowCount()===0` 时开空窗口，否则把 URI
  路由给当前活跃窗口的 urlHandler（`URLHandlerRouter` 用 `getActiveClientId()` 匹配）。
- **`code --status` / `--install-extension` 关窗口**：实测反复调用后窗口集合不变。
- **窗口为什么要先被「本项目」占用**：`--open-url` 落到「活跃窗口」，所以代码必须先让本项目窗口成为活跃窗口；
  错就错在用了 `-r` 去做这件事。

## 修复设计

owner 2026-11-30 裁决：「本期一并加固到『绝不可能落错窗口』」。加固由两件事组成——**落位精确**（由 VS Code 自己
判断这个项目有没有窗口）＋**投递前确认目标窗口已起来**（否则 URI 会被静默丢弃）。

### 1) 落位：`code --new-window <root>`

```go
// focusOrOpenProjectWindow makes the window holding root the one VS Code opens
// into: --new-window means "focus the window that already has this folder, else
// create one" — VS Code's existing-window check runs before forceNewWindow (see
// doOpen in mainImpl.js), so an open project is focused rather than duplicated.
// It must never be -r/--reuse-window: that forces the folder into the
// last-active window and replaces whatever other project it was showing.
// --new-window also beats window.openFoldersInNewWindow=off, where a bare
// `code <root>` would fall back to the last-active window and reproduce this bug.
func focusOrOpenProjectWindow(code, root string) error {
	return runVSCodeCLI(code, 15*time.Second, "--new-window", root)
}
```

实测（本机 1.148.0）：

```
code --new-window /tmp/fbprobe-a   → 窗口集合不变（fbprobe-a 只是被聚焦，没有第二个 a 窗口）
code --new-window /tmp/fbprobe-b   → 新增 fbprobe-b 窗口，其它窗口不动
```

### 2) 投递前确认：把 `waitVSCodeReady` 换成「等本项目的窗口自己报告起来」

`--open-url` 只交给**当前活跃窗口**；窗口刚被创建时它的 urlHandler 可能还没接上。实测：一次
`code --new-window /etc/passwd`（文件窗口）之后立刻发 URI，目标文件没打开、窗口 `renderer.log` 里也没有任何记录
（被静默丢弃）；另一次（受限模式的**文件夹**窗口）URI 确实被刚创建的窗口接到了（`renderer.log` 里有对应
`handleUnhandledURL`）。两种结果都出现过，所以就把「窗口渲染进程已起来」做成显式前置条件，而不是赌时序。

`code --status` 的 `Workspace Stats` 段是**窗口渲染进程自己**报上来的（含 `|    Folder (<目录名>): N files`），
所以「本项目目录名出现在 Stats 里」就是「那个窗口的 workbench 已经起来、可以接 URI」的可观测信号：

```go
// waitProjectWindowReady blocks until `code --status` reports a window whose
// workspace folder is root's base name: those stats come from the window's own
// renderer, so they only appear once its workbench — and its URL handler — is
// up, and a URI sent earlier can be dropped. Best effort: an unparseable status
// output (a future VS Code rewording it) returns at once so a format change
// costs no latency, and the deadline proceeds anyway rather than failing the
// open. The match is a base name, so a second window with the same directory
// name can end the wait early: the worst case is a miss (the URI is dropped
// before the target window is up), never another project's window being used —
// which window is which is decided by VS Code on the exact URI.
func waitProjectWindowReady(code, root string) {
	name := filepath.Base(root)
	deadline := time.Now().Add(waitProjectWindowDeadline)
	for time.Now().Before(deadline) {
		out, err := runVSCodeCLIOutput(code, 3*time.Second, "--status")
		if err != nil || !strings.Contains(out, "Workspace Stats") {
			return
		}
		if strings.Contains(out, "Folder ("+name+")") {
			return
		}
		time.Sleep(waitProjectWindowPollInterval)
	}
}

// Knobs so a test can shrink the wait without a 10s pass.
var (
	waitProjectWindowDeadline     = 10 * time.Second
	waitProjectWindowPollInterval = 300 * time.Millisecond
)
```

`waitVSCodeReady`（`:160-171`，只探「有实例在跑」）随之**删除**：它唯一的调用点就是 SCM 级，而这层判断被上面的闸门
取代；改完后没有任何可达调用点，留着就是为不可能状态写的死代码（owner 常设规则）。

**为什么不用 `windowId=` 精确投递**（原方案的这一半放弃）：`--status` 的 `window [N] (<目录名>)` 行并不稳定出
现（17:13 那次有 2/3/4 行，17:17 与 17:57 两次在同一批窗口存在时却整段没有），而且 `N` 与主进程
`window:<id>` 连接 ctx 是否同一个 id 空间没有可验证的出处——把投递建在这上面等于建在沙子上。落位由
`--new-window` 保证、投递前由渲染进程自报的 Stats 保证窗口已起，这两条都是实测过的。

### 3) 一处调用点

在 `openTextInVSCode` 里拿到 root 之后立刻 best-effort 定位一次，三个梯级（SCM / `--diff` 兜底 / 纯编辑器）
因此都落在本项目的窗口里，也不会因为「SCM 与兜底都失败」而漏掉定位：

```go
func openTextInVSCode(code, path string, failed func(error)) error {
	root, rootErr := deliverableGitRoot(filepath.Dir(path))
	if rootErr == nil {
		// Every deliverable belongs in its project's window. Best effort: the
		// rungs below land in whatever window is active, and the plain editor
		// rung is still worth attempting when this fails.
		if focusOrOpenProjectWindow(code, root) == nil {
			waitProjectWindowReady(code, root)
		}
		if ignored, ok := deliverableGitIgnored(root, path); ok && !ignored {
			if err := openDeliverableSCMDiff(code, root, path); err == nil {
				return nil
			}
			if err := openDeliverableDiffFallback(code, path); err == nil {
				return nil
			}
		}
	}
	if err := runVSCodeCLI(code, 10*time.Second, "-r", path); err == nil {
		return nil
	}
	return openWithSystemViewer(path, failed)
}
```

配套改动：

- `openDeliverableSCMDiff`：删掉 `:117` 的 `"-r", root` 那次调用（定位已在 `openTextInVSCode` 做过），并把
  `:115-116` 的注释换成「窗口已由 `openTextInVSCode` 定位并等到就绪；`--open-url` 落在最后活跃窗口＝它」。
  SCM 级不再调 `waitVSCodeReady`（该函数整体删除），函数签名不变。
- `openDeliverableDiffFallback` 签名不变（`code, path`）：定位由上层完成；`-r --diff` 里的 `-r` 保留——对**文件**
  它是「落在刚聚焦的项目窗口」，且能压过用户 `openFilesInNewWindow=on` 想开新窗口的意图。
- 纯编辑器级 `-r path` 只剩非 git 目录这一种情形（那时拿不到 root，无从定位「本项目」）；仓库内交付物——包括
  `check-ignore` 命中或无法判定的——都在定位之后执行。
- 文件打开（`-r path`、`-r --diff`）永不替换窗口的 workspace，所以这些梯级不会关掉任何窗口（VS Code 的
  `doOpen` 对纯文件走 `doOpenFilesInExistingWindow`：聚焦 + `vscode:openFiles`，不动 workspace）。

### 行为变化矩阵

| 场景 | 现在 | 修复后 |
|---|---|---|
| 点 git 仓库内文本交付物，本项目窗口已开但不是最后活跃 | `-r root` 把 root 塞进最后活跃窗口（可能是别的项目）→ 那个项目窗口被顶掉 | `code --new-window root` 聚焦本项目窗口，其它窗口不动 |
| 同上，本项目没有窗口 | `-r root` 顶掉最后活跃的别的项目窗口 | 新开一个本项目窗口（用户设 `openFoldersInNewWindow=off` 也一样），其它窗口不动 |
| 扩展装不上 → `--diff` 兜底 | `-r --diff` 把 diff 塞进最后活跃窗口（可能是别的项目） | 先定位并等本项目窗口就绪，diff 落在这个窗口 |
| 仓库内**忽略**文件交付物 | `code -r path` 在最后活跃窗口开 tab（可能是别的项目） | 先定位本项目窗口，tab 落在本项目窗口 |
| 非 git 目录的文本交付物 | `code -r path` 在最后活跃窗口开 tab | 不变（无从定位「本项目」；文件不替换 workspace，不关窗） |
| 二进制交付物 / 无 `code` CLI / html | 系统查看器 / 默认浏览器 | 不变 |

## Scope

**In scope**（只准改这些）：

- `pkg/tui/vscode_open.go`
- `pkg/tui/vscode_open_test.go`
- `plans/404-vscode-deliverable-open-own-window.md`（本文件）、`plans/README.md`（只加一行索引）

**Out of scope**（看着相关，明确不碰）：

- `editors/vscode/**`：插件内部 `src/extension.ts:243` 用 `vscode.openFolder(..., {forceReuseWindow: true})` 是
  「窗口给自己换项目目录」，从不涉及别的窗口，语义正确。
- `pkg/tui/vscode_ext/**`（捆绑扩展的 `waitForChange`/`showTextDocument`/`openChange`）、`pkg/tui/image_open.go`
  （系统查看器与 html→浏览器路由）、`pkg/tui/image_open_test.go`。
- 非 git 目录交付物的纯编辑器级 `-r path` 行为（无 root 可定位，仍是最后活跃窗口；与「关窗口」无关）。

## Commands you will need

| 用途 | 命令 | 成功预期 |
|---|---|---|
| 编译该包 | `CGO_ENABLED=1 go build -tags fts5 ./pkg/tui` | exit 0 |
| 定点测试 | `CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run 'TestOpenDeliveredFile' -count=1` | ok，无 FAIL |
| 包级回归 | `CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1` | ok（该包约 200s，别用默认超时判失败） |
| vet | `CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui` | exit 0 |
| 格式 | `gofmt -l pkg/tui` | 无输出 |
| 真机窗口取证 | `code --status 2>&1 \| sed -n '/Workspace Stats/,$p'` | 每个已开的**文件夹窗口**一行 `\|  Window (<目录名>)`，下一行 `\|    Folder (<目录名>): N files` |

（`go build ./...` 会编译 `pkg/pdf`，需先 `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"`；本计划只改 `pkg/tui`，不必跑全仓 build。真机取证**以 `code --status` 的 Workspace Stats 为准**：本次会话里 `osascript` 的窗口枚举中途开始返回 0（`--status` 同时仍报两个文件夹窗口），标题列表只能当辅助证据。）

## Steps

### Step 1: 加两个 helper、在阶梯顶部定位、去掉 SCM 级的 `-r root` 与死代码

在 `pkg/tui/vscode_open.go` 里按「修复设计」加 `focusOrOpenProjectWindow` 与 `waitProjectWindowReady`（含两个包级
knob 变量），然后：

1. `openTextInVSCode`（`:94-109`）按「修复设计」里给出的形状改：拿到 root 后
   `if focusOrOpenProjectWindow(code, root) == nil { waitProjectWindowReady(code, root) }`，
   `deliverableGitIgnored` 的 `ok && !ignored` 判断保持原样，`openDeliverableDiffFallback` 仍是 `(code, path)`。
2. `openDeliverableSCMDiff`（`:111-123`）删掉那次 `"-r", root` 调用与 `waitVSCodeReady(code)`，注释换成：

```go
	// The window holding this project is already the active, loaded one
	// (openTextInVSCode opened or focused it and waited for its renderer);
	// --open-url lands in the last-active window.
```

3. 删除 `waitVSCodeReady`（`:160-171`）：改完后它没有任何调用点，留着就是死代码。

非 git（`deliverableGitRoot` 失败）路径与纯编辑器级的 `-r path` 一个字节不动。

**Verify**: `CGO_ENABLED=1 go build -tags fts5 ./pkg/tui` → exit 0；
`grep -n 'focusOrOpenProjectWindow\|waitProjectWindowReady' pkg/tui/vscode_open.go` → 各一处定义 + 各一处调用；
`grep -n 'waitVSCodeReady' pkg/tui/vscode_open.go` → 无输出；
`grep -n '"-r", root' pkg/tui/vscode_open.go` → 无输出；`grep -c '"-r", path' pkg/tui/vscode_open.go` → `1`。

### Step 2: 更新并加严测试

`pkg/tui/vscode_open_test.go`（伪 `code` 脚本已记录每次 argv，见 `fakeCodeCLI`/`codeInvocations`）。断言一律用
**整 argv 精确匹配**，不许子串判断——`--open-url` 的参数里含 `root=`，子串匹配会误炸/误放：

1. `scmLeg`（现 `:216-232`）：把「定位窗口」的匹配改为 **`len(args)==2 && args[0]=="--new-window" && args[1]==root`**；
   断言它出现在 `--open-url` 之前。失败信息写成 `want --new-window <root> (focus-or-open) before --open-url; got %v`。
2. 同一 `scmLeg` 内新增两条（本 bug 的防回归断言）：
   - 遍历所有 invocation，若 `len(args)==2 && (args[0]=="-r" || args[0]=="--reuse-window") && args[1]==root`，或
     `hasArg(args, "--reuse-window")` → `t.Fatalf("the project folder must never be force-reused into another window; got %v", inv)`；
   - 在 `--new-window <root>` 与 `--open-url` 之间必须有一次 `--status`（就绪闸门真的跑了）。
3. 新增 `TestWaitProjectWindowReady`：伪 CLI 的 `--status` 分支改成 `printf '%s' "$FB_CODE_STATUS"`，三个子用例
   各自 `t.Setenv("FB_CODE_STATUS", …)` 并临时压小两个 knob（`waitProjectWindowDeadline = 1 * time.Second`、
   `waitProjectWindowPollInterval = 10 * time.Millisecond`，`t.Cleanup` 还原）：
   - (a) 输出含 `Workspace Stats` 与 `|    Folder (<name>): 0 files` → 立即返回，`--status` 调用次数 = 1；
   - (b) 输出完全不含 `Workspace Stats`（格式漂移）→ 立即返回，调用次数 = 1；
   - (c) 输出含 `Workspace Stats` 但没有该目录名 → 轮询到 deadline，调用次数 ≥ 3（1s / 10ms 间隔）。
   `<name>` 用 `filepath.Base(root)`，`root` 传 `t.TempDir()` 下自造的目录，别依赖真机路径。
4. `TestOpenDeliveredFileInstallFailureFallsBackToDiff`（现 `:288-315`）：`root := gitToplevel(t, repo)`，
   断言 `--new-window <root>` 出现在 `-r --diff` 之前；`-r --diff` 断言保持。
5. `plainLeg`（`:246-263`）改成 `plainLeg(t, path, wantRoot string)`：**ignored** 用例传 `gitToplevel(t, repo)`，
   断言 `--new-window <wantRoot>` 出现在 `-r path` 之前、最后一条仍是 `-r path`；**非 git** 用例传空串，断言
   **没有**任何 `--new-window` 调用（保持现状）。两个子用例原有的「没有 `--open-url` / `--diff`」断言保留。

**Verify**: `CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run 'TestOpenDeliveredFile|TestWaitProjectWindowReady' -count=1`
→ 全 ok；临时把 `focusOrOpenProjectWindow` 改回 `runVSCodeCLI(code, 15*time.Second, "-r", root)` 再跑一次 →
第 2 条断言必须红（其余可能仍绿），然后改回。

### Step 3: 包级回归 + 静态检查

**Verify**: `CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1` → ok；
`CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui` → exit 0；`gofmt -l pkg/tui` → 无输出。

### Step 4: 真机验收（必做，测试绿≠真机对）

准备：其它项目窗口 —— 真机上已有（若没有，先 `code --new-window /tmp/fbprobe-a`、`code --new-window /tmp/fbprobe-b`
各开一个，它们是「别的项目」的代表）；本项目窗口**不要**预先打开。探针用 `-overlay` 注入一个测试文件，不进仓库：

`/tmp/fbprobe-open-window_test.go`：

```go
package tui

import (
	"os"
	"testing"
	"time"
)

func TestProbeRealVSCodeOpenWindow(t *testing.T) {
	path := os.Getenv("FB_PROBE_PATH")
	if path == "" {
		t.Skip("FB_PROBE_PATH not set")
	}
	if err := openDeliveredFile(path, func(e error) { t.Logf("failed: %v", e) }); err != nil {
		t.Fatalf("open: %v", err)
	}
	time.Sleep(25 * time.Second) // the ladder runs in a goroutine; let it finish
}
```

`/tmp/fbprobe-overlay.json`：

```json
{"Replace": {"/Users/doudou/workspace/unionj-cloud/forebrain-harness/pkg/tui/zz_probe_real_window_test.go": "/tmp/fbprobe-open-window_test.go"}}
```

跑（`plans/README.md` 在工作区是 modified，走 SCM 级）：

```bash
code --status 2>&1 | sed -n '/Workspace Stats/,$p' > /tmp/fbprobe-before.txt
FB_PROBE_PATH="$PWD/plans/README.md" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui \
  -overlay /tmp/fbprobe-overlay.json -run TestProbeRealVSCodeOpenWindow -count=1 -v
code --status 2>&1 | sed -n '/Workspace Stats/,$p' > /tmp/fbprobe-after.txt
diff /tmp/fbprobe-before.txt /tmp/fbprobe-after.txt
```

期望（S1，本项目窗口未开）：
- `diff` 只有**新增**：多出 `|  Window (forebrain-harness)` 与 `|    Folder (forebrain-harness): N files`；
- **没有任何已有的 `Window (<别的目录名>)` 行消失或改名**（这就是「别的项目窗口没被顶掉」的机器判据）；
- 该窗口标题含 `README.md`（`osascript` 辅助取证；若 `osascript` 返回空，改用 `code --status` 的
  Workspace Stats 里 `Folder (forebrain-harness)` 的 `N files` 是否 > 0 作为补充证据）。

再跑一次同一条命令（S2，本项目窗口已开）：`diff` 前后**完全一致**（不多开第二个本项目窗口），其它窗口仍在。

S3（`--diff` 兜底，选做但若做了就读结论）：把 `FB_PROBE_PATH` 换成仓库内一个被忽略的文件（如 `build/` 下任一
文件，或先在临时仓库里造一个 ignored 文件）。判据：`code --status` 的 Workspace Stats 前后同样只新增本项目窗口、
没有任何已有 `Folder (…)` 行消失；tab 落点不作硬判据。

就绪闸门的现场证据（为什么需要它）：`--open-url` 只在窗口数为 0 时才等窗口 ready，否则立即交给
`getActiveClientId()` 匹配到的窗口。一次探针里 `code --new-window /etc/passwd` 之后立刻发 URI，目标文件没打开、
窗口 `renderer.log` 里也没有任何记录（被静默丢弃）；另一次（受限模式的**文件夹**窗口）URI 确实被新窗口接到了
（`renderer.log` 里有对应 `handleUnhandledURL`）。前一次是文件窗口、代理性弱于文件夹窗口，但它说明「URI 能否
被接住取决于目标窗口渲染进程当时的状态」，所以按最坏情况做闸门（代价：常见情况只多一次 `--status`，与改造前
那次探测同价）。

注意：只有当 VS Code 窗口是 **trusted workspace** 时捆绑扩展才会激活（扩展没声明 untrusted 支持，受限模式下
URI 会落到 VS Code 的 `handleUnhandledURL` 去市场装插件，`window*/renderer.log` 里能看到
`The extension 'forebrain.deliverable-open' cannot be installed because it was not found`）。
若本项目窗口弹出信任提示、diff 没出现：**S1/S2 的窗口布置结论不依赖扩展，照常判过**，把「diff 未出现」作为
遗留限制写进报告，不要改扩展。

### Step 5: 收口

- 本文件 Status 保持，并在末尾「验收记录」补：S1/S2 的 `code --status` Workspace Stats 前后对照、定点与回归
  测试的真实输出、真机踩到的坑（含 `osascript` 中途返回 0 这件事）。
- `plans/README.md`「最新审核信息」里**已经有**本计划那一行（规划时就写了）：确认它还在、内容仍准确即可，
  **不得重复添加**；只允许在那一行里补验收结论。
- 清理：`tmux kill-session`（如用了）、删 `/tmp/fbprobe-*`、关掉验收用的临时 VS Code 窗口；**不得**关掉
  owner 自己的窗口、不得 `git commit`。

## Test plan

- 改 `TestOpenDeliveredFileGitRouting.scmLeg`（SCM 级：`--new-window <root>` 在 `--open-url` 之前、中间有一次
  `--status`、且没有任何 `-r root` / `--reuse-window`）。
- 新增 `TestWaitProjectWindowReady`（三态：Stats 命中 → 一次 `--status` 返回；无 `Workspace Stats` 段 → 立即返回；
  一直不命中 → 在 deadline 内轮询）。
- 改 `TestOpenDeliveredFileInstallFailureFallsBackToDiff`（兜底级：`--new-window <root>` 在 `-r --diff` 之前）。
- 改 `plainLeg` 为带 `wantRoot` 参数：ignored 用例要求先有 `--new-window <wantRoot>`、非 git 用例要求没有。
- 保持 `TestOpenDeliveredFileBinaryKeepsSystemViewer`、`TestOpenDeliveredFileNoVSCodeKeepsSystemViewer`、
  `TestOpenDeliveredFileMissingFileReportsSynchronously` 原样——它们钉的是未变的契约。
- 结构沿用同文件既有 `waitForCodeCall`/`hasArg` 模式，不引入新框架；断言用整 argv 精确匹配。

## Done criteria

- [ ] `grep -n '"-r", root' pkg/tui/vscode_open.go` 无输出；`grep -n 'focusOrOpenProjectWindow\|waitProjectWindowReady' pkg/tui/vscode_open.go` 各有定义 + 一处调用；`grep -n 'waitVSCodeReady' pkg/tui/vscode_open.go` 无输出（死代码已删）；`grep -c '"-r", path' pkg/tui/vscode_open.go` = 1
- [ ] `CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run 'TestOpenDeliveredFile' -count=1` 全 ok
- [ ] `CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1` ok；`CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui` exit 0；`gofmt -l pkg/tui` 空
- [ ] 把 `focusOrOpenProjectWindow` 改回 `runVSCodeCLI(code, 15*time.Second, "-r", root)` 时新断言变红（反证有效），已改回
- [ ] 真机 S1：`code --status` 的 Workspace Stats 只新增本项目窗口、已有 `Window (<别的目录名>)` 行无一消失/改名
- [ ] 真机 S2：第二次点击前后 Workspace Stats 完全一致（不多开本项目窗口），其它窗口仍在
- [ ] `git status --porcelain` 里本计划新增的改动仅 `pkg/tui/vscode_open.go`、`pkg/tui/vscode_open_test.go`、`plans/404-*.md`（`plans/README.md` 不允许出现本计划的第二条索引行）
- [ ] 无 commit；临时窗口与 `/tmp/fbprobe-*` 已清理

## STOP conditions

- drift check 显示 in-scope 两个文件内容已被改动（不是别人动 `plans/` 就算）。
- S1 里出现「已有的 `Window (<别的目录名>)` 行消失或改名」→ 修复没有命中根因，停下报告前后 Stats。
- S2 出现第二个本项目窗口**且**本项目是用符号链接路径打开的（`deliverableGitRoot` 给的是 git 的物理路径，
  VS Code 的窗口查找是 URI 精确比较，文件夹只是被加进某个多根 workspace 时同理）→ 这是既有的路径比较差异，
  记进「验收记录」，不要改回 `-r`；若路径完全一致仍多开，则停下报告。
- 为了让 diff 出现而想改 `pkg/tui/vscode_ext/**` 或 `editors/vscode/**` → 越界，停下报告。
- 同一个验证命令修两次仍红。

## Maintenance notes

- 以后任何「用 CLI 打开 VS Code」的新代码路径：**文件夹**绝不要配 `-r`/`--reuse-window`（会把别的项目窗口顶掉），
  要「已开则聚焦、未开则新开」就 `code --new-window <folder>`；**文件**可以配 `-r`（不替换 workspace）。
- `--new-window` 的两半都有出处：VS Code `doOpen` 先按文件夹 URI 找窗口（命中就 `focusMainOrChildWindow` 短路，
  所以已开不会多开），未命中才走 `doOpenFolderOrWorkspace(..., openFolderInNewWindow)`，而 `forceNewWindow`
  让这一步必然新开——所以它同时免疫 `window.openFoldersInNewWindow=off`（裸 `code <root>` 在 `off` 下会退回
  最后活跃窗口，正是本 bug）。实测：`code --new-window <已开目录>` 只聚焦、不重复开。
- 就绪闸门（`waitProjectWindowReady`）依赖 `code --status` 的 `Workspace Stats` 段与窗口渲染进程的自报数据：
  它只用于「等」——匹配的是 basename，同名目录会让等待提前结束，最坏结果是**漏开**（URI 在目标窗口还没起来时
  发出、被丢弃），而不是落到别的项目窗口：哪个窗口是哪个项目由 VS Code 按精确 URI 决定，闸门不参与这个判断。
  解析不到该段就直接返回，所以未来 VS Code 改写输出只会让闸门退化成「不等」，不会卡住点击。
  两个 knob（`waitProjectWindowDeadline` / `waitProjectWindowPollInterval`）是包级变量，只为测试能压小等待。
  超大仓库里窗口注册 workspace 可能超过 10s：闸门到点就放弃等待（best-effort），效果退化成改造前的行为，
  不会报错、也不会卡住点击。
- 原设想的 `windowId=` 精确投递放弃：`--status` 的 `window [N] (<目录名>)` 行不稳定出现，且 `N` 与主进程
  `window:<id>` 连接 ctx 是否同一 id 空间无可验证出处。若将来要做，先跑一次「`windowId=N` 的 URI 只落在第 N 个
  窗口」的探针再动代码。
- `--open-url` 的目标始终是「最后活跃窗口」，所以整条链依赖「`--new-window` 之后本项目窗口是活跃的」。实测新窗口
  创建后立刻发 URI 也能被它接住（受限模式窗口的 `renderer.log` 里有对应 `handleUnhandledURL`），但更早的一次
  探针里 URI 被静默丢弃（无任何日志）——所以才有就绪闸门。若又见「窗口开了但文件没开」，先怀疑扩展未激活
  （受限模式/未安装），再看闸门是否命中。
- 纯编辑器级的 `-r path` 只剩非 git 目录这一种情形（那里没有可定位的「本项目」），仍落在最后活跃窗口；
  仓库内交付物——SCM 级、`--diff` 兜底、`-r path`（含 ignored / `check-ignore` 无法判定）——都在
  `openTextInVSCode` 顶部那次定位 + 就绪等待之后执行，所以都落在本项目窗口。
- 「已开则聚焦」靠 VS Code 按 URI 精确比较窗口的 workspace（`doOpen` 里的 `zo(getWindows, uri)`，不做
  realpath）：本项目若是经符号链接路径打开、或文件夹只是被加进某个多根 workspace，`--new-window <root>` 会判
  「未开」而多开一个。这是 VS Code 侧行为，不是本修复引入的；遇到时别改回 `-r`。
- `--diff` 兜底与纯编辑器级共用同一次定位/就绪等待，所以冷窗口不再是它们的问题；但若 `--status` 的输出在未来
  变样导致闸门退化，`--diff` 仍可能落到最后活跃窗口——只是多一个 tab，不会改任何窗口的 workspace，
  与「关掉别的项目窗口」不是一类问题。
## Implementation Status

- **Verdict**: APPROVE（tech lead 复核，2026-11-30）
- **Worktree / branch**: `.worktrees/tui-deliverable-own-window` / `tui-deliverable-own-window`，基线 `05463324`，执行提交 `ead78eb5`。
- **落地**: owner 指令「合并回主树 dev 分支，再清理 worktree 和同名分支」→ worktree 内 `git rebase dev` 零冲突（rebase 后 `25bfa0fb`）、主树 `git merge --ff-only` 落 dev `f7708889..25bfa0fb`（未 push）；worktree 与同名分支已删除。合并后主树复跑：`go build -tags fts5 ./pkg/tui` exit 0、定点 `ok 4.197s`、`go vet` exit 0、`gofmt -l pkg/tui` 空、全包 `ok 212.040s`。
- **Executor**: alibaba/deepseek-v4.1-flash-1017（via dispatch），报告 STATUS: COMPLETE。

### Plan tasks

| Task | 状态 | 说明 |
|---|---|---|
| Step 1 加两个 helper、阶梯顶部定位、删 `-r root` 与 `waitVSCodeReady` | done | 与计划逐行一致 |
| Step 2 更新/加严测试（含 `TestWaitProjectWindowReady`） | done | 三态用例齐全 |
| Step 3 包级回归 + vet + gofmt | done | 见下 |
| Step 4 真机 S1/S2 | done | tech lead 独立复跑 |
| Step 4 S3（ignored 真机） | skipped | worktree 内唯一 ignored 路径是二进制 symlink，造 ignored 文本文件需改 `.gitignore`/`.git/info/exclude`（越界）；ignored 路径由 `plainLeg(ignored, root)` 单测钉住 |
| Step 5 收口（计划回填、README 索引、清理） | done（由 reviewer 执行） | 索引行就地更新为实施结论，未新增第二条 |

### Verification（tech lead 亲手跑，非采信报告）

- `CGO_ENABLED=1 go build -tags fts5 ./pkg/tui` → exit 0
- `CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run 'TestOpenDeliveredFile|TestWaitProjectWindowReady' -count=1` → `ok 6.120s`
- 反证：`-overlay` 把 `"--new-window", root` 换回 `"-r", root` → `TestOpenDeliveredFileGitRouting`（tracked / untracked / ignored 三例）与 `TestOpenDeliveredFileInstallFailureFallsBackToDiff` 全红，报 `the project folder must never be force-reused into another window; got [-r …]`；worktree 文件未被改动
- `CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1` → `ok 213.507s`
- `CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui` → exit 0；`gofmt -l pkg/tui` → 无输出
- Done criteria greps：`"-r", root` 无输出；`focusOrOpenProjectWindow` / `waitProjectWindowReady` 各一处定义（`:172`/`:192`）+ 各一处调用（`:100`/`:101`）；`waitVSCodeReady` 无输出；`"-r", path` = 1
- 真机 S1（本项目窗口未开，机器上已有 fbprobe-a / fbprobe-c 两个别的项目窗口）：`code --status` 的 Workspace Stats 从 2 个文件夹窗口变 3 个——新增 `|  Window (README.md — tui-deliverable-own-window)` 与 `|    Folder (tui-deliverable-own-window): 4314 files`，`Window (fbprobe-a)` / `Window (fbprobe-c)` 两行都在（只有 VS Code 自己枚举 Folder 行的先后互换），新窗口标题含交付物名 ⇒ URI 落进本项目窗口
- 真机 S2（同一条命令再跑一次）：窗口仍 3 个，`sort` 后与 S1 的 Stats 逐行一致 ⇒ 没有多开第二个本项目窗口
- 真机观察：S1/S2 两次探针各 12s 用例内完成（含 sleep），阶梯含就绪闸门在 <1s 内走完；S2 只多一次 `--status` 即返回

### Deviations

- executor 侧：报告的一处测试改动与计划字面不同——`--status` 的 argv 是单个参数，断言写成 `len(args)==1 && args[0]=="--status"`（计划里写的是「必须有一次 `--status`」，未规定长度）；属计划意图内的精确匹配，技术评审接受。
- worktree 环境：fresh worktree 缺 gitignored 的 `third_party/libtokenizers`，executor 按项目既有做法从主树 `ln -s`（gitignored，不入库）。
- Step 5 「不得 git commit」按本轮 dispatch 规则覆盖为「在 worktree 分支上提交一次」；主树的 `plans/` 与源码仍未提交。

### Not done / follow-ups

- 合入 dev：未做（owner 决定）。若合并需先 rebase 到新 dev（`f7708889`，含 400/402 的 `pkg/run`/`pkg/tool` 改动）；本计划与那些文件无交集。
- 冷启动（VS Code 完全没在跑）时 `code --status` 可能还没有 `Workspace Stats` 段，闸门按设计立即返回——即退回改造前的行为，属计划内 best-effort，不另立计划。
- `windowId=` 精确投递：按计划放弃（`window [N]` 行不稳定、id 空间未证），维护注记里留了探针做法。
- 本次真机验收在 worktree 文件夹窗口上跑（其 workspace 名称是 `tui-deliverable-own-window`，不是主仓库名），窗口语义与 `--status` Stats 格式不受影响。
