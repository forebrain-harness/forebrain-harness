# Plan 567: Windows 打开文件/链接不再经过 `cmd.exe`，路径与 URL 里的元字符不再被当作命令分隔符

- **Generated and delivered by**: qkey/kimi-k3.1-pro@max
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan
> in `plans/README.md` — unless a reviewer dispatched you and told you they
> maintain the index.
>
> **Drift check (run first)**: `git diff --stat 26983161 -- pkg/gateway/artifact_open.go pkg/gateway/artifact_open_test.go pkg/tui/image_open.go pkg/tui/image_open_test.go`
> and `git status --porcelain -- <same paths>`. Compare the "Current state"
> excerpts below against the live code; on a content mismatch, STOP.

## Status

- **Priority**: P1
- **Effort**: S
- **Risk**: LOW
- **Depends on**: none
- **Category**: security
- **Planned at**: commit `26983161`, 2026-12-25

## Why this matters

两处「用系统程序打开」的实现（网关的产物/附件打开、终端的图片预览与登录链接打开）在
Windows 上都走 `cmd /c start "" <target>`。Go 在 Windows 上构造命令行时只给含空格/引号/
反斜杠的参数加引号（`syscall.EscapeArg`），`&`、`|`、`^`、`%`、`<`、`>` 会原样交给
`cmd.exe`。`present_files` 交付的文件名是模型/请求可控的，一个含 `&` 的文件名在 Windows
上就成了「打开产物 = 执行第二条命令」；同一缺陷也把带 `&` 的 OAuth 链接撕开，TUI 登录在
Windows 上打不开浏览器。

修复方式是把 Windows 分支换成仓库里已经用了三处的启动方式
`rundll32 url.dll,FileProtocolHandler <target>`（`pkg/llm/openai/auth.go:793`、
`pkg/llm/opencode/auth.go:747`、`pkg/llm/minimax/login.go:635`），它把参数直接交给
ShellExecute，不经过 `cmd.exe` 的解析。

## Current state

- `pkg/gateway/artifact_open.go:27-38` — 产物/附件的平台启动命令：

```go
func artifactOpenCommand(filePath, goos, browserBundle string) (string, []string) {
	ext := strings.ToLower(filepath.Ext(filePath))
	isHTML := ext == ".html" || ext == ".htm"
	switch goos {
	case "darwin":
		if isHTML {
			return "open", []string{"-b", browserBundle, filePath}
		}
		return "open", []string{filePath}
	case "windows":
		return "cmd", []string{"/c", "start", "", filePath}
	default:
		return "xdg-open", []string{filePath}
	}
}
```

- `pkg/tui/image_open.go:99-110` — 终端用的同一个启动器，被图片预览
  （`openImage`）与浏览器打开路径共用（`openInBrowser`（`pkg/tui/image_open.go:121-128`）、
  `openHTMLInBrowser`（`:135-143`，非 darwin 分支直接用本函数））：

```go
func imageViewerCommand(path string) (string, []string) {
	switch runtime.GOOS {
	case "darwin":
		return "open", []string{path}
	case "windows":
		return "cmd", []string{"/c", "start", "", path}
	default:
		return "xdg-open", []string{path}
	}
}
```

- 仓库先例（同一问题已在这三处用 `rundll32` 解决，照它写）——`pkg/llm/openai/auth.go:791-796`：

```go
	case "darwin":
		cmd = exec.Command("open", target)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", target)
	default:
		cmd = exec.Command("xdg-open", target)
```

- 现有测试：`pkg/gateway/artifact_open_test.go:11-27` 的
  `TestArtifactOpenCommandRoutesBrowserAndSystemViewer` 断言
  `got != "cmd" || strings.Join(args[:3], "|") != "/c|start|"` —— 本计划要改这条断言；
  `pkg/tui/image_open_test.go` 里有 `imageViewerCommand` 的同类断言（先
  `grep -n imageViewerCommand pkg/tui/image_open_test.go` 确认位置再改）。

## Commands you will need

| Purpose | Command | Expected on success |
|---------|---------|---------------------|
| gofmt | `gofmt -l cmd pkg third_party plugins` | 无输出 |
| vet | `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; CGO_ENABLED=1 go vet -tags fts5 ./pkg/gateway ./pkg/tui` | exit 0 |
| 聚焦测试（gateway） | `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -run 'TestArtifactOpen' -count=1` | ok |
| 聚焦测试（tui） | 同上，包换成 `./pkg/tui`，`-run 'TestImageViewer\|TestOpenInBrowser\|TestOpenHTMLInBrowser'` | ok |
| 构建 | `CGO_ENABLED=1 go build -tags fts5 ./...` | exit 0 |

（`PKG_CONFIG_PATH` 只在编译 `pkg/pdf` 时需要；`pkg/gateway` 与 `pkg/tui` 间接依赖它，带上最省事。）

## Scope

**In scope**（只改这些文件）:
- `pkg/gateway/artifact_open.go`
- `pkg/gateway/artifact_open_test.go`
- `pkg/tui/image_open.go`
- `pkg/tui/image_open_test.go`

**Out of scope**（即使看起来相关也不要碰）:
- `pkg/llm/openai/auth.go`、`pkg/llm/opencode/auth.go`、`pkg/llm/minimax/login.go` —— 已经用
  `rundll32`，是本次的参照物，不改。
- 把启动器合并成共享辅助函数：`pkg/gateway` 与 `pkg/tui` 都在第 5 层，互相不能 import
  （`pkg/architecture` 守卫），本次不新建抽象。
- macOS / Linux 分支（`open`、`xdg-open`）—— 不经 shell 解析参数，维持原样。

## Git workflow

- Worktree: `.worktrees/567-windows-launcher-quoting`，从 `dev` HEAD 建。
- 每步一个提交；提交信息照仓库风格，例如 `fix(gateway): launch artifacts through rundll32 on windows`。
- 不要 push，不要开 PR。

## Steps

### Step 1: 网关侧改用 `rundll32`

把 `pkg/gateway/artifact_open.go` 的 `case "windows":` 改为：

```go
	case "windows":
		// rundll32 hands the argument straight to ShellExecute; cmd.exe /c start
		// would parse `&`, `|`, `^`, `%`, `<`, `>` in an agent-chosen filename as
		// command syntax (the same launcher pkg/llm/*/login.go uses for URLs).
		return "rundll32", []string{"url.dll,FileProtocolHandler", filePath}
```

同步把 `pkg/gateway/artifact_open_test.go` 的 windows 断言改成
`got != "rundll32" || len(args) != 2 || args[0] != "url.dll,FileProtocolHandler" || args[1] != filePath`，
并新增一条断言：文件名含 `&` 与 `%`（例如 `report&calc.exe`）时命令与参数里原样保留该名字、且**不**出现 `cmd`。

**Verify**: `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -run 'TestArtifactOpen' -count=1` → ok

### Step 2: 终端侧改用同一个启动器

把 `pkg/tui/image_open.go` 的 `imageViewerCommand` 的 `case "windows":` 改为同一形状：

```go
	case "windows":
		return "rundll32", []string{"url.dll,FileProtocolHandler", path}
```

并更新 `pkg/tui/image_open_test.go` 里对应的断言（照 Step 1 的写法），补一条 URL 断言：
`https://example.com/auth?state=abc&code_def=1` 原样作为第二个参数，命令不是 `cmd`。

**Verify**: `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run 'TestImage\|TestOpen' -count=1` → ok

### Step 3: 全仓确认没有第四处 `cmd /c start`

**Verify**: `grep -rn '"/c", "start"' pkg cmd` → 无输出

## Test plan

- `pkg/gateway/artifact_open_test.go`：windows 断言改 `rundll32`；新增含 `&`/`%` 文件名断言（回归本缺陷）。
- `pkg/tui/image_open_test.go`：同样两处；另加带 `&` 的 OAuth URL 断言。
- 结构照现有 `TestArtifactOpenCommandRoutesBrowserAndSystemViewer` 的三平台表格式断言改，不新建测试文件。

## Done criteria

- [ ] `gofmt -l cmd pkg third_party plugins` 无输出
- [ ] `CGO_ENABLED=1 go vet -tags fts5 ./pkg/gateway ./pkg/tui` exit 0
- [ ] `go test ./pkg/gateway -run TestArtifactOpen -count=1` 与 `go test ./pkg/tui -run 'TestImage\|TestOpen' -count=1` 全 PASS
- [ ] `grep -rn '"/c", "start"' pkg cmd` 无输出
- [ ] `git status` 只有 scope 内 4 个文件被修改
- [ ] `plans/README.md` 状态行更新

## STOP conditions

Stop and report back (do not improvise) if:

- `artifactOpenCommand` 或 `imageViewerCommand` 的形状与上面摘录不一致（已漂移）。
- 发现别的 Windows 启动路径经过 `cmd.exe`（例如某处 `exec.Command("cmd", ...)`）—— 它不在 scope 内，报告，不要顺手改。
- `pkg/tui/image_open_test.go` 里找不到 `imageViewerCommand` 的断言（测试形态变了），先报告。

## Maintenance notes

- 真机验证（Windows）：建一个名字含 `&` 的产物文件并点打开，确认只打开文件、没有第二个进程；
  同一台机器跑一次 TUI 登录，确认浏览器拿到的 URL 完整（`&` 之后的参数没丢）。
- 将来若把几处 `rundll32` 收成辅助函数，它必须落在 `pkg/llm` 或更低层才可被
  `pkg/gateway`、`pkg/tui` 同时 import。
- 本次不处理 `openHTMLInBrowser` 的 darwin 分支语义。
