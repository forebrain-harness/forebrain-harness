# Plan 567: Windows 打开文件/链接不再经过 `cmd.exe`，路径与 URL 里的元字符不再被当作命令分隔符

- **Generated and delivered by**: qoqo/Kimi-K3.2-Flash@max
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in "STOP conditions" occurs, stop and report — do not
> improvise. The advisor maintains `plans/README.md` and this file's status;
> do not edit either file.
>
> **Drift check (run first, inside your assigned worktree)**:
> `git diff --stat 002ae1f2 -- pkg/gateway/artifact_open.go pkg/gateway/artifact_open_test.go pkg/tui/image_open.go pkg/tui/image_open_test.go editors/vscode/src/deliverableGate.ts editors/vscode/src/deliverableGate.test.ts`
> and `git status --porcelain -- pkg/gateway/artifact_open.go pkg/gateway/artifact_open_test.go pkg/tui/image_open.go pkg/tui/image_open_test.go editors/vscode/src/deliverableGate.ts editors/vscode/src/deliverableGate.test.ts`.
> Both must be empty (these six files are unchanged from `002ae1f2` to the
> current dispatch base). Also verify the "Current state" code excerpts below
> appear verbatim in the named files. Content mismatch = STOP; moved line
> numbers alone are not a mismatch. Record `git rev-parse HEAD` at work start
> as your base SHA and paste its full 40 characters literally into the Step 4
> block where instructed.

## Status

- **Priority**: P1
- **Effort**: S
- **Risk**: LOW
- **Depends on**: none（在 644–648 第一波之后执行；644–648 不触碰本计划 6 个文件）
- **Category**: security
- **Planned at**: commit `002ae1f2`, 2026-12-30（刷新时 `dev` HEAD）
- **Owner scope ruling (2026-12-30)**: 选择「扩到 VS Code，排除 `pkg/browser/install.go`」——三处接收模型/路径/URL 的 Windows 启动器全部改 `rundll32`；`pkg/browser/install.go` 的固定字面量 `start chrome` 明确不改。

## Why this matters

三处把**文件路径或 URL**交给 Windows 系统打开的代码都在 Windows 分支返回
`cmd /c start "" <target>`：

1. 网关产物/附件打开：`pkg/gateway/artifact_open.go` 的 `artifactOpenCommand(filePath, goos, browserBundle)`。
   路径来自 session 的 artifact row（非 HTTP body 直传字段），但 artifact 文件名来自模型交付产物，模型可控。
2. 终端图片/交付物预览与浏览器/登录链接打开：`pkg/tui/image_open.go` 的 `imageViewerCommand(path)`，被
   `openWithSystemViewer`（`:45`）、`openInBrowser`（`:122`，登录链接）与 `openHTMLInBrowser`（`:136`）共用。
3. VS Code 扩展的 HTML 交付物浏览器打开：`editors/vscode/src/deliverableGate.ts` 的
   `browserOpenArgv(filePath, goos, defaultBrowserBundleID)`，由 `editors/vscode/src/deliverables.ts:127-128`
   的 `openHtmlInDefaultBrowser` 取出 `{name, args}` 后 `execFileAsync(name, args, { timeout: 10_000 })` 执行。

Windows 上 Go `syscall.EscapeArg`（以及 Node `execFile` 的 Windows 参数拼接）只处理空格/引号/反斜杠，
不会替 `cmd.exe` 转义 `&`、`^`、`%`（文件名里 `&`/`%`/`^` 合法；URL query 里 `&` 更常见）。即使外层用
`execFileAsync` 而不是 shell 执行，`name` 本身就是 `cmd`（`cmd.exe` 就是那个 shell）：`cmd /c start "" a&calc.html`
里的 `&` 仍会被 `cmd.exe` 当命令分隔符。结果是含 `&` 的文件名在 Windows 打开产物时可能执行第二条命令，
带 `&` 的 OAuth URL 会被撕开导致登录失败。

修复方式：三处 Windows 分支统一改成仓库既有先例
`rundll32 url.dll,FileProtocolHandler <target>`（`pkg/llm/openai/auth.go:793`、
`pkg/llm/opencode/auth.go:747`、`pkg/llm/minimax/login.go:635`），把目标作为独立参数直接交给
ShellExecute 协议处理器，不经过 `cmd.exe` 解析。

**为什么 `pkg/browser/install.go:659` 不改（owner 已裁定）**：那里是
`open("cmd", "/c", "start", "", "chrome", "chrome://extensions")`，参数全部是代码内固定字面量
（`"chrome"`、`"chrome://extensions"`），没有任何外部/模型输入，不存在元字符注入面；且 `start chrome`
依赖 Windows App Paths 找到 Chrome 本身，改成 `rundll32 ... chrome://extensions` 会交给默认浏览器、
非默认浏览器或非 PATH 安装时语义变差。因此它是指定保留的例外，Step 4 的全仓 grep 明确把它作为唯一预期命中。

## Current state

以下摘录在 `002ae1f2` 逐字核对（行号漂移不算 mismatch，内容不一致算 STOP）：

1. `pkg/gateway/artifact_open.go:23-37`（`artifactOpenCommand` 函数体）：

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

2. `pkg/tui/image_open.go:99-109` — 注意 `imageViewerCommand` 直接读 `runtime.GOOS`，所以在 macOS 单测里
   不调纯函数 helper 就无法跑到 Windows 分支。它有 3 个生产调用点（`image_open.go:45`、`:122`、`:136`）
   和若干测试调用点（`image_open_test.go:784,804,842,901`、`vscode_open_test.go:154,623`），**保留它的
   `imageViewerCommand(path string)` 签名不变**：

```go
// imageViewerCommand is the platform's "open this file" command.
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

3. `pkg/tui/image_open_test.go` — `TestImageViewerCommandIsPlatformSpecific` 只是 smoke（检查 name 非空、args 含路径），
   **没有**断言 `"cmd"`/`"/c", "start"` 的 Windows 断言可改；不要去找不存在的旧断言：

```go
// TestImageViewerCommandIsPlatformSpecific is a smoke check that the opener
// resolves a launch command on every platform.
func TestImageViewerCommandIsPlatformSpecific(t *testing.T) {
	name, args := imageViewerCommand("/tmp/x.png")
	if strings.TrimSpace(name) == "" {
		t.Fatal("no viewer command resolved")
	}
	if !bytes.Contains([]byte(strings.Join(args, " ")), []byte("/tmp/x.png")) {
		t.Fatalf("viewer args %v do not name the file", args)
	}
}
```

   该文件中 `t.Skip("the viewer program is cmd.exe on Windows")` 共 **2 处**（`TestOpenWithSystemViewerLetsTheViewerOutliveTheHandler`
   与测试辅助 `fakeViewer` 内，都在 `if runtime.GOOS == "windows" {` 下）：跳过条件一律保留，只把这 2 处相同的过时 skip
   文案一起替换（见 Step 2 精确计数断言）。`reflect` 已 import（`image_open_test.go:11`），新测试直接用 `reflect.DeepEqual`，不加 import。

4. `editors/vscode/src/deliverableGate.ts:73-82` 与调用点、测试：

```ts
/** Default browser command argv for a local HTML path (TUI openHTMLInBrowser
 *  parity: on macOS LaunchServices' .html default may be an editor, so name the
 *  https handler's browser bundle explicitly). */
export function browserOpenArgv(
  filePath: string,
  goos: string,
  defaultBrowserBundleID: string,
): { name: string; args: string[] } {
  if (goos === 'darwin') return { name: 'open', args: ['-b', defaultBrowserBundleID, filePath] };
  if (goos === 'windows') return { name: 'cmd', args: ['/c', 'start', '', filePath] };
  return { name: 'xdg-open', args: [filePath] };
}
```

   `editors/vscode/src/deliverables.ts:126-128`（只读核对，不改此文件）：
   ```ts
   const goos = process.platform === 'win32' ? 'windows' : process.platform === 'darwin' ? 'darwin' : 'linux';
   const { name, args } = browserOpenArgv(filePath, goos, bundle);
   await execFileAsync(name, args, { timeout: 10_000 });
   ```

   `editors/vscode/src/deliverableGate.test.ts:67-75`（TS 源码里 `'C:\\a.html'` 表示单个反斜杠）：
   ```ts
   test('browserOpenArgv names the default browser on macOS and the OS launcher elsewhere', () => {
     assert.deepEqual(browserOpenArgv('/tmp/a page.html', 'darwin', 'com.google.Chrome'), {
       name: 'open', args: ['-b', 'com.google.Chrome', '/tmp/a page.html'],
     });
     assert.deepEqual(browserOpenArgv('C:\\a.html', 'windows', ''), {
       name: 'cmd', args: ['/c', 'start', '', 'C:\\a.html'],
     });
     assert.deepEqual(browserOpenArgv('/tmp/a.html', 'linux', ''), { name: 'xdg-open', args: ['/tmp/a.html'] });
   });
   ```
   该文件中当前含且只含 1 个名字含 `browserOpenArgv` 的 `test(...)`；本计划再加 1 个名字也含
   `browserOpenArgv` 的测试，所以 `--test-name-pattern='browserOpenArgv'` 在改完后恰好选中 2 个测试。

5. 启动器先例 `pkg/llm/openai/auth.go:790-793`（只读参照，不改）：
   ```go
   	case "darwin":
   		cmd = exec.Command("open", target)
   	case "windows":
   		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", target)
   ```

6. 已知唯一保留的 `"/c", "start"`：`pkg/browser/install.go:659`
   `open("cmd", "/c", "start", "", "chrome", "chrome://extensions")`（`open` 闭包经 `runOpener` 调用
   `exec.Command(name, args...).Start()`；参数为固定字面量）。

7. `pkg/gateway/artifact_open_test.go` 的 `"strings"` import 只服务于原 windows 断言里的 `strings.Join(args, "|")`：
   替换该断言后必须同步删掉 `"strings"` import 行，否则 Go 编译报 `"strings" imported and not used`（编译红而非断言红）。

## Commands you will need

每条 `go` 命令都自带环境前缀，不依赖跨 shell 调用保留的 export。Go `-run` 用 RE2：或关系在正则内写
竖线字符 `|`（例如 `'^Test(A|B)$'`），不要写反斜杠加竖线（在 RE2 中那匹配字面量竖线，会零用例假绿）。
`-v` 下核对具体行首 `--- PASS:` 与 0 `--- FAIL`。Shell 工具默认按 `/bin/sh` 执行：下面所有 bash/sh 代码块只用 POSIX `/bin/sh` 语法
（**不用 `<(...)` 进程替换、不依赖跨调用保留变量**）。

| Purpose | Command（在 worktree 根目录跑，除非另注明） | Expected on success |
|---|---|---|
| gofmt | `gofmt -l pkg/gateway/artifact_open.go pkg/gateway/artifact_open_test.go pkg/tui/image_open.go pkg/tui/image_open_test.go` | 无输出，exit 0 |
| vet | `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; CGO_ENABLED=1 go vet -tags fts5 ./pkg/gateway ./pkg/tui` | exit 0 |
| gateway 聚焦 | 见表下「gateway 聚焦命令」代码块 | 2 个指定顶层 `--- PASS`、0 FAIL，无 `no tests to run` |
| TUI 聚焦 | 见表下「TUI 聚焦命令」代码块 | 4 个指定顶层测试各 1 个 `--- PASS`，0 FAIL，无 `no tests to run` |
| 架构守卫 | `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)" GOTMPDIR="$(mktemp -d /private/tmp/fb-gotmp-567.XXXXXX)"; FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1` | `ok ... pkg/architecture` |
| 全量编译检查 | `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)" GOTMPDIR="$(mktemp -d /private/tmp/fb-gotmp-567.XXXXXX)"; CGO_ENABLED=1 go build -tags fts5 ./...` | exit 0（多包 `./...` 不落二进制文件到仓库根） |
| VS Code typecheck | `cd editors/vscode && npm run typecheck` | exit 0，`tsc --noEmit` 无错 |
| VS Code 全量单测 | `cd editors/vscode && npm test` | exit 0，TAP `# fail 0` |

gateway 聚焦命令（只运行下面代码块里的命令）：
```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)" GOTMPDIR="$(mktemp -d /private/tmp/fb-gotmp-567.XXXXXX)"
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -run '^Test(ArtifactOpenCommandRoutesBrowserAndSystemViewer|HandleSessionArtifactOpenOpensRegisteredFileOnly)$' -count=1 -v
```
期望恰好 2 个行首 `--- PASS:`：`TestArtifactOpenCommandRoutesBrowserAndSystemViewer` 与
`TestHandleSessionArtifactOpenOpensRegisteredFileOnly`（后者以 `TestHandle...` 开头，所以旧的 `-run '^TestArtifactOpen'` 选不中它！），
0 行首 `--- FAIL:`，无 `no tests to run`。验证计数可用 `LOG=$(mktemp /private/tmp/fb-567-gw.XXXXXX.log)` 重定向后查
`grep -c '^--- PASS: '` = 2、`grep -c '^--- FAIL: '` = 0 并删除 `$LOG`。

TUI 聚焦命令（4 个顶层测试名精确匹配）：
```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)" GOTMPDIR="$(mktemp -d /private/tmp/fb-gotmp-567.XXXXXX)"
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run '^Test(ImageViewerCommandIsPlatformSpecific|ImageViewerCommandUsesShellFreeWindowsLauncher|OpenWithSystemViewerLetsTheViewerOutliveTheHandler|ALauncherThatRefusesTheFileIsReported)$' -count=1 -v
```
期望行首 `--- PASS:` 恰好 4 个，对应 `TestImageViewerCommandIsPlatformSpecific`、
`TestImageViewerCommandUsesShellFreeWindowsLauncher`、`TestOpenWithSystemViewerLetsTheViewerOutliveTheHandler`、
`TestALauncherThatRefusesTheFileIsReported`，0 `--- FAIL`。

VS Code 定向 `browserOpenArgv` 测试的两条命令（在 worktree 根目录执行，先 build 再 test 以区分构建错与断言错）：
```bash
(cd editors/vscode && node build.mjs --test)
(cd editors/vscode && node --test --test-name-pattern='browserOpenArgv' dist-test/deliverableGate.test.js)
```
第一条编译测试到 gitignored `editors/vscode/dist-test`；第二条只跑名字含 `browserOpenArgv` 的测试。
`npm test` 在 advisor 于 `002ae1f2` 实测基线为：190 tests / 189 pass / 0 fail / 1 skipped（exit 0，约 4.3s）；
本计划新增 1 个顶层测试后，全量基线期望为 191 tests / 190 pass / 0 fail / 1 skipped（若因宿主环境差异
`skipped` 基线不同，以你改动前先跑出的 `skipped` 为准并记进报告，`fail` 必须为 0）。

## Scope

**In scope**（只改这 6 个文件）：
- `pkg/gateway/artifact_open.go`（只改 `artifactOpenCommand` 的 `windows` 分支）
- `pkg/gateway/artifact_open_test.go`（改 `TestArtifactOpenCommandRoutesBrowserAndSystemViewer` 的 windows 断言，并删除随之不再使用的 `"strings"` import）
- `pkg/tui/image_open.go`（只把 `imageViewerCommand` 拆成薄 wrapper + 私有纯函数 `imageViewerCommandFor(path, goos string)`，并改其 `windows` 分支）
- `pkg/tui/image_open_test.go`（新增 `TestImageViewerCommandUsesShellFreeWindowsLauncher`；把 2 处相同的过时 skip 文案改为准确的 rundll32 表述，不改跳过条件）
- `editors/vscode/src/deliverableGate.ts`（只改 `browserOpenArgv` 的 `windows` 分支）
- `editors/vscode/src/deliverableGate.test.ts`（改既有 windows 期望并新增 1 个 `browserOpenArgv` 元字符测试）

**Out of scope**（即使看起来相关也绝不修改）：
- `pkg/browser/install.go` 及其测试 —— **owner 明确裁定保留**：固定字面量 `"chrome"` / `"chrome://extensions"`，
  无外部输入，保留 `start chrome` 的 App Paths 语义；那里的 `cmd /c start` 是预期残留，不触发 STOP。
- `pkg/gateway/artifact_open.go` 的 `artifactOpenStart`（`exec.Command(name, args...).Start()`）、
  `pkg/tui/image_open.go` 的 `startDetached`、`editors/vscode/src/deliverables.ts` —— 调用机制本身不改，只改 argv 选择。
- `pkg/llm/openai/auth.go`、`pkg/llm/opencode/auth.go`、`pkg/llm/minimax/login.go` —— 已是 `rundll32` 参照物。
- 跨包/跨语言新建共享 launcher 包（第 5 层 `gateway`/`tui` 不能互相 import；TS 独立）。`imageViewerCommandFor`
  只是 `pkg/tui` 内的私有纯函数测试缝，不导出、不注册新工具、不改任何工具表。
- macOS / Linux 分支（`open`、`xdg-open`）与 `openHTMLInBrowser` 的 darwin `-b` bundle 分支。
- `plans/`、`plans/README.md`、`.git/` 下任何文件（含 `.git/info/exclude`）及任何其他文件。

## Git workflow

- 你由 dispatch 放进 `.worktrees/567-windows-launcher-quoting`、分支 `567-windows-launcher-quoting`
  （分支名以 dispatch 实际给你的为准）；不要自己创建/重命名 worktree 或分支。
- **Bootstrap（在任何 `go test`/`go vet` 前执行）**：
  关键规则：`.gitignore` 写的是 `third_party/libtokenizers/` 与 `third_party/pdfium/`（带尾斜杠，只忽略**真实目录**，
  在干净 `git clone` 里顶层 symlink 会显示成未跟踪 `??`）；而 `third_party/silk` 是 tracked 目录绝不能往里链接；
  主仓 `third_party/libtokenizers` 内还可能有历史遗留自指 symlink，所以不能 `*` 盲链全部条目。下面在 worktree 里创建
  **真实的** `third_party/libtokenizers`、`third_party/pdfium` 目录（父目录被尾斜杠规则忽略），只链接里面明确命名的平台子目录：

  ```bash
  MAIN=/Users/doudou/workspace/unionj-cloud/forebrain-harness
  mkdir -p third_party/libtokenizers third_party/pdfium pkg/gateway
  for sub in libtokenizers pdfium; do
    for p in darwin_amd64 darwin_arm64 windows_amd64 linux_amd64 linux_arm64; do
      if [ -d "$MAIN/third_party/$sub/$p" ]; then ln -sfn "$MAIN/third_party/$sub/$p" "third_party/$sub/$p"; fi
    done
  done
  test -d third_party/silk
  rm -rf pkg/gateway/dist && cp -R "$MAIN/pkg/gateway/dist" pkg/gateway/dist
  if [ ! -e editors/vscode/node_modules ]; then ln -s "$MAIN/editors/vscode/node_modules" editors/vscode/node_modules; fi
  export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
  test -z "$(git status --porcelain)"
  ```
  期望最后一条 `test -z "$(git status --porcelain)"` exit 0（刚 checkout 的 worktree 加上上述 gitignored 引导产物后工作树完全干净）。

- 建议按 Step 1、Step 2、Step 3 每个面一个提交（或逻辑上合理的少量提交）。提交信息规则（对齐 `CONTRIBUTING.md` 与 `scripts/check-commit-message.sh`）：
  - 标题 conventional commit：type 在 `feat|fix|perf|refactor|test|docs|build|ci|chore|revert` 中，scope 小写字符，冒号后小写字母/数字开头、句尾无句号、整行 ≤100 字符；
    例：`fix(gateway): launch artifacts through rundll32 on windows`、`fix(tui): launch viewer and browser urls through rundll32 on windows`、`fix(vscode): launch html deliverables through rundll32 on windows`。
  - `Executed-by:` 必须写**本次执行器自己 UI footer 的 `Model@Effort`**（provider/显示模型名@effort，禁止写内部 model id 如 `kmodel`）。本计划由 advisor 派发时，派发记录显示执行器模型显示名为 `qoqo/Kimi-K3.2-Flash`、runtime effort 为 `max`，即 `Executed-by: qoqo/Kimi-K3.2-Flash@max`；若你自身可见的 UI footer 与此不同，以你自己 UI footer 的 Model 和 Effort 原值为准。
  - `scripts/check-commit-message.sh` **只校验标题与 `Executed-by` 格式，不校验 `Signed-off-by`**，且本仓 `.githooks/commit-msg` 未安装到 `.git/hooks`（`core.hooksPath` 指向 `.git/hooks`）。
    因此必须让「校验过的消息文件」就是「实际提交用的消息文件」，并在提交后显式核对 `Signed-off-by` 与 `Executed-by` 各恰好 1 行。
  - **每次提交按这个自包含 POSIX `/bin/sh` 模板执行**（把 `SUBJECT`、`BODY` 和末尾 `git add` 的路径换成该提交实际范围，但只 `git add` 显式 in-scope 路径，**绝不 `git add -A` 或 `git add .`**）：

  ```bash
  msg=$(mktemp /private/tmp/fb-567-commit.XXXXXX)
  cat > "$msg" <<'EOF'
fix(gateway): launch artifacts through rundll32 on windows

Route the Windows artifact opener through rundll32 so cmd.exe cannot parse
metacharacters in an agent-chosen file name.

Executed-by: qoqo/Kimi-K3.2-Flash@max
EOF
  scripts/check-commit-message.sh "$msg" || { rm -f "$msg"; exit 1; }
  # 只 add 本次涉及的显式 in-scope 文件，例如 Step 1：
  git add pkg/gateway/artifact_open.go pkg/gateway/artifact_open_test.go || { rm -f "$msg"; exit 1; }
  git commit -s -F "$msg" || { rm -f "$msg"; exit 1; }
  rm -f "$msg"
  body=$(git log -1 --format=%B)
  test "$(printf '%s\n' "$body" | grep -c '^Executed-by:')" = "1" &&
  test "$(printf '%s\n' "$body" | grep -c '^Signed-off-by:')" = "1" &&
  test "$(printf '%s\n' "$body" | grep -c '^Signed-off-by: wubin1989 <328454505@qq.com>$')" = "1"
  ```
  期望整个模板块 exit 0（`git commit -s` 把 `Signed-off-by` 加在 `Executed-by` 下方，符合仓库惯例）。

- 不要 push、不要 merge、不要 rebase 到别的分支，不要改 `plans/` 或 `.git/info/exclude`。
- 每个前台 shell 调用控制在 3 分钟以内；更长的命令放后台写日志再短轮询。测试结束并提交后跑 `git status --porcelain` → 应为空。

## Steps

### Step 1: 网关 `artifactOpenCommand` —— 先断言红（同步删 unused import），再改生产代码绿

先只改 `pkg/gateway/artifact_open_test.go` 两处（**两步在同一编辑阶段完成后再跑测试**，缺一不可）：

1. 删除 import 块里的 `"strings"` 行。当前 import 块（`:3-10`）为：
   ```go
   import (
   	"os"
   	"runtime"
   	"strings"
   	"testing"

   	"github.com/stretchr/testify/require"
   )
   ```
   改成：
   ```go
   import (
   	"os"
   	"runtime"
   	"testing"

   	"github.com/stretchr/testify/require"
   )
   ```
2. 把 `TestArtifactOpenCommandRoutesBrowserAndSystemViewer` 里针对 Windows 的那段 `if`（原 `:23-25`，含 `strings.Join(args[:3], "|")`）
   整段替换为下面代码（先查 `len(args) != 2` 再索引 `args[0]`/`args[1]`，靠 `||` 短路防止回归时 slice panic）：

```go
	windowsTarget := `C:\out\report&calc%1.html`
	if got, args := artifactOpenCommand(windowsTarget, "windows", ""); got != "rundll32" || len(args) != 2 || args[0] != "url.dll,FileProtocolHandler" || args[1] != windowsTarget {
		t.Fatalf("windows html command = %s %v, want rundll32 with exact target", got, args)
	}
```

自检：`grep -n 'strings' pkg/gateway/artifact_open_test.go` → 应无任何输出（import 与调用都已移除）。

在改 `artifact_open.go` **之前**跑：
`export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)" GOTMPDIR="$(mktemp -d /private/tmp/fb-gotmp-567.XXXXXX)"; FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -run '^TestArtifactOpenCommandRoutesBrowserAndSystemViewer$' -count=1 -v`
→ 期望 exit 1，编译成功（无 `build failed` / `imported and not used`）但测试断言失败：
`windows html command = cmd [...]`（参数里原样含 `C:\out\report&calc%1.html`）。若测试意外 PASS 或是编译失败，触发 STOP，不要继续改生产代码。

然后把 `pkg/gateway/artifact_open.go` 的 `case "windows":` 改为：
```go
	case "windows":
		// rundll32 hands the target straight to ShellExecute; cmd.exe /c start
		// would parse `&`, `%`, `^` in an agent-chosen filename or URL as syntax.
		return "rundll32", []string{"url.dll,FileProtocolHandler", filePath}
```
重跑上面的单测命令 → PASS；再跑上方「gateway 聚焦」代码块命令 → 恰好 2 个行首 `--- PASS:`、0 `--- FAIL:`。
按 Git workflow 模板提交这 2 个文件（`pkg/gateway/artifact_open.go pkg/gateway/artifact_open_test.go`）。

### Step 2: TUI `imageViewerCommand` —— 先抽等价纯函数缝，再断言红，再改 Windows 分支绿

1. 在 `pkg/tui/image_open.go` 把 `imageViewerCommand` 改成薄 wrapper，并新增同文件私有纯函数
   `imageViewerCommandFor`。**这一步先保持行为完全不变（windows 仍暂时返回 `"cmd"`）**，让后续测试
   能编译并通过断言红（而不是 undefined 编译红）复现旧行为：

```go
// imageViewerCommand is the platform's "open this file" command.
func imageViewerCommand(path string) (string, []string) {
	return imageViewerCommandFor(path, runtime.GOOS)
}

func imageViewerCommandFor(path, goos string) (string, []string) {
	switch goos {
	case "darwin":
		return "open", []string{path}
	case "windows":
		return "cmd", []string{"/c", "start", "", path}
	default:
		return "xdg-open", []string{path}
	}
}
```
确认 `imageViewerCommand` 签名未变、`runtime` import 仍被 wrapper 使用；跑
`FOREBRAIN_HOME="$(mktemp -d)" PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)" GOTMPDIR="$(mktemp -d /private/tmp/fb-gotmp-567.XXXXXX)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run '^TestImageViewerCommandIsPlatformSpecific$' -count=1`
→ 期望 PASS（`ok`）。

2. 在 `pkg/tui/image_open_test.go` 的 `TestImageViewerCommandIsPlatformSpecific` 后面新增下面测试；
   并把文件中 **2 处** `t.Skip("the viewer program is cmd.exe on Windows")` 全部替换为
   `t.Skip("the Windows rundll32 launcher argv is covered by TestImageViewerCommandUsesShellFreeWindowsLauncher")`
   （编辑工具的 `replace_all=true` 或两次精确替换均可；替换前后分别断言计数：`grep -c 't.Skip("the viewer program is cmd.exe on Windows")' pkg/tui/image_open_test.go` 替换前 = 2，替换后 = 0）。跳过条件 `if runtime.GOOS == "windows"` 一律不动。

```go
func TestImageViewerCommandUsesShellFreeWindowsLauncher(t *testing.T) {
	cases := []struct {
		name     string
		goos     string
		target   string
		wantName string
		wantArgs []string
	}{
		{
			name:     "windows path with metacharacters",
			goos:     "windows",
			target:   `C:\out\report&calc%1.png`,
			wantName: "rundll32",
			wantArgs: []string{"url.dll,FileProtocolHandler", `C:\out\report&calc%1.png`},
		},
		{
			name:     "windows oauth url with query ampersand",
			goos:     "windows",
			target:   "https://example.com/auth?state=abc&code_def=1",
			wantName: "rundll32",
			wantArgs: []string{"url.dll,FileProtocolHandler", "https://example.com/auth?state=abc&code_def=1"},
		},
		{
			name:     "darwin unchanged",
			goos:     "darwin",
			target:   "/tmp/a b.png",
			wantName: "open",
			wantArgs: []string{"/tmp/a b.png"},
		},
		{
			name:     "linux unchanged",
			goos:     "linux",
			target:   "/tmp/a b.png",
			wantName: "xdg-open",
			wantArgs: []string{"/tmp/a b.png"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			name, args := imageViewerCommandFor(tc.target, tc.goos)
			if name != tc.wantName || !reflect.DeepEqual(args, tc.wantArgs) {
				t.Fatalf("imageViewerCommandFor(%q, %q) = (%q, %v), want (%q, %v)", tc.target, tc.goos, name, args, tc.wantName, tc.wantArgs)
			}
		})
	}
}
```
贴入后跑 `gofmt -w pkg/tui/image_open_test.go`（只允许 gofmt 本计划 in-scope 文件）。

在改 Windows 返回值**之前**跑：
`export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)" GOTMPDIR="$(mktemp -d /private/tmp/fb-gotmp-567.XXXXXX)"; FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run '^TestImageViewerCommandUsesShellFreeWindowsLauncher$' -count=1 -v`
→ 期望 exit 1：编译成功，`windows path with metacharacters` 与 `windows oauth url with query ampersand`
两个子测试 FAIL（得到 `"cmd"`，want `"rundll32"`），darwin/linux 两个子测试 PASS。若 4 个子测试全部意外 PASS，STOP。

3. 把 `imageViewerCommandFor` 的 `case "windows":` 改为：
   `return "rundll32", []string{"url.dll,FileProtocolHandler", path}`
重跑上面的新测试命令 → 4 个子测试全 PASS；再跑 TUI 聚焦命令块 → 4 个行首 `--- PASS:`，0 `--- FAIL:`。
按 Git workflow 模板提交这 2 个文件（`pkg/tui/image_open.go pkg/tui/image_open_test.go`）。

### Step 3: VS Code `browserOpenArgv` —— 先断言红，再改生产代码绿

先只改 `editors/vscode/src/deliverableGate.test.ts`：
1. 在既有测试里把 windows 断言块改为：
   ```ts
   assert.deepEqual(browserOpenArgv('C:\\a.html', 'windows', ''), {
     name: 'rundll32', args: ['url.dll,FileProtocolHandler', 'C:\\a.html'],
   });
   ```
2. 紧跟这个 `test(...)` 之后新增：
   ```ts
   test('browserOpenArgv keeps Windows metacharacters in one argument without cmd.exe', () => {
     const filePath = 'C:\\out\\report&calc%1.html';
     assert.deepEqual(browserOpenArgv(filePath, 'windows', ''), {
       name: 'rundll32', args: ['url.dll,FileProtocolHandler', filePath],
     });
   });
   ```

在改 `deliverableGate.ts` **之前**执行（分两条，确保红来自测试断言而非构建失败）：
- `(cd editors/vscode && node build.mjs --test)` → exit 0。
- `(cd editors/vscode && node --test --test-name-pattern='browserOpenArgv' dist-test/deliverableGate.test.js)` →
  期望 exit 1，TAP 汇总含 `# pass 0`、`# fail 2`（两个测试都因期望 `rundll32`、实得 `cmd` 失败）。
  若不是恰好 2 个 fail，STOP 并报告实际 TAP 摘要。

然后把 `editors/vscode/src/deliverableGate.ts` 中 `browserOpenArgv` 的 `windows` 行改为：
```ts
  if (goos === 'windows') return { name: 'rundll32', args: ['url.dll,FileProtocolHandler', filePath] };
```
重跑上述两条命令 → 第二条 exit 0，TAP 含 `# pass 2`、`# fail 0`。
再跑 `cd editors/vscode && npm run typecheck` → exit 0；`cd editors/vscode && npm test` → exit 0、`# fail 0`
（总测试数较你开工基线 +1、pass +1；`002ae1f2` 基线对应 191 / 190 pass / 0 fail / 1 skipped）。
按 Git workflow 模板提交这 2 个文件（`editors/vscode/src/deliverableGate.ts editors/vscode/src/deliverableGate.test.ts`）。

### Step 4: 全仓边界核对与总门禁（单调用、纯 POSIX `/bin/sh`）

1. 确认目标可控的三处之外，`pkg`/`cmd` 中 Go 字面量 `"/c", "start"` 只剩 owner 批准保留的那 1 处固定参数调用：
   ```bash
   test "$(grep -rn '"/c", "start"' pkg cmd | wc -l | tr -d ' ')" = "1" &&
   test "$(grep -rl '"/c", "start"' pkg cmd)" = "pkg/browser/install.go" &&
   grep -q 'open("cmd", "/c", "start", "", "chrome", "chrome://extensions")' pkg/browser/install.go
   ```
   → exit 0。若命中数或文件不对，先检查是否你误改了别处；若是仓库新出现的其他调用，STOP 报告，不要顺手改。
2. `test -z "$(grep -rn "'/c', 'start'" editors/vscode/src)"` → exit 0（`editors/vscode/src` 无单引号 `'/c', 'start'` 字面量）。
3. 跑 Commands 表与表下代码块的 `gofmt`、`vet`、`gateway 聚焦`（下方代码块 2 PASS）、`TUI 聚焦`（4 PASS）、`架构守卫`、`全量编译检查`
   以及 VS Code `npm run typecheck` 与 `npm test`，全部达到期望值。
4. 在**一次 shell 调用**里执行下面的 POSIX `/bin/sh` 代码块（不用 `<(...)`，不依赖上次调用的环境变量）：
   - 先把第一行 `BASE` 单引号内的占位文字替换成你开工时记录的 `git rev-parse HEAD` 完整 40 位十六进制 SHA（例如 `BASE='002ae1f22d7a488e944b4d78c701adefac55974b'` 这种格式，但若你开工时 `dev` 已前进，填你实际的开工 HEAD）。代码第二行会强制校验长度 40 且全为小写十六进制，未替换或为空立即 exit 1，绝不会把空 `$BASE` 变成 `git diff "" HEAD`。

```bash
BASE='<PASTE_YOUR_40_HEX_START_HEAD_HERE>'
case "$BASE" in *[!0-9a-f]* | "") echo "invalid BASE: set literal 40-hex SHA" >&2; exit 1 ;; esac
test "${#BASE}" = "40" || { echo "BASE must be 40 hex chars" >&2; exit 1; }
got=$(git diff --name-only "$BASE" HEAD | sort)
want=$(printf '%s\n' editors/vscode/src/deliverableGate.test.ts editors/vscode/src/deliverableGate.ts pkg/gateway/artifact_open.go pkg/gateway/artifact_open_test.go pkg/tui/image_open.go pkg/tui/image_open_test.go | sort)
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
→ 期望最后打印 `SCOPE_AND_COMMITS_OK <N> commits`（N≥1）且 exit 0。同时向 advisor 报告你的 `BASE` 值与各提交 SHA，供 advisor 独立复跑本块（advisor 直接把 `BASE` 字面量填入自己的脚本即可）。

## Test plan

- Gateway `TestArtifactOpenCommandRoutesBrowserAndSystemViewer`：windows 分支改断言 `rundll32` +
  `["url.dll,FileProtocolHandler", windowsTarget]`，目标含合法 Windows 文件名字符 `&`、`%`，且断言
  先查 `len(args)==2` 再索引；同步删 `"strings"` import 保证红是断言失败而非编译失败。先在旧生产代码上跑出断言红，再改绿。
- TUI 新增 `TestImageViewerCommandUsesShellFreeWindowsLauncher`（通过 `imageViewerCommandFor` 在 macOS
  上确定性地覆盖 windows/darwin/linux）：windows 路径含 `&`/`%`、windows OAuth URL 含 `&` 均得到
  `rundll32` 且目标完整为单一参数；darwin `open` / linux `xdg-open` 不变。先抽行为不变的 helper，
  再跑出 2 个 windows 子测试断言红，再改绿。既有 `TestImageViewerCommandIsPlatformSpecific`、
  `TestOpenWithSystemViewerLetsTheViewerOutliveTheHandler`、`TestALauncherThatRefusesTheFileIsReported` 继续 PASS。
- VS Code `deliverableGate.test.ts`：既有 `browserOpenArgv` 测试的 windows 期望改 `rundll32`；新增
  `browserOpenArgv keeps Windows metacharacters in one argument without cmd.exe`。先在旧实现上得到
  `# pass 0` / `# fail 2` 的断言红，再改绿到 `# pass 2` / `# fail 0`，全量 `npm test` 0 fail。
- 结构 exemplar：`artifactOpenCommand(filePath, goos, ...)` 与 `browserOpenArgv(..., goos, ...)` 本来就是
  显式传 `goos` 的可测纯函数；TUI 用 `imageViewerCommandFor(path, goos)` 对齐同一模式而不改外部签名。

## Done criteria

Machine-checkable（executor 自跑；advisor 会在 worktree 独立重跑）：

- [ ] 三面修复前均有**断言失败红**记录（gateway 单测 FAIL、TUI 2 个 windows 子测试 FAIL、VS Code `# pass 0`/`# fail 2`），且红不是编译错误（无 `build failed`），修复后转绿。
- [ ] `gofmt -l` 四个 in-scope Go 文件无输出；`go vet -tags fts5 ./pkg/gateway ./pkg/tui`（带 `PKG_CONFIG_PATH`）exit 0。
- [ ] gateway 聚焦（表下代码块命令，正则含两个精确测试名）2 个行首 `--- PASS`、0 FAIL；TUI 聚焦命令块 4 个行首 `--- PASS`、0 FAIL。
- [ ] `go test -tags fts5 ./pkg/architecture -count=1` ok；`CGO_ENABLED=1 go build -tags fts5 ./...` exit 0。
- [ ] `cd editors/vscode && npm run typecheck` exit 0；`npm test` exit 0 且 `# fail 0`。
- [ ] `grep` 边界断言通过：`pkg`/`cmd` 的 `"/c", "start"` 仅 `pkg/browser/install.go` 那 1 行固定参数调用，`editors/vscode/src` 无 `'/c', 'start'`。
- [ ] Step 4 第 4 项单调用 POSIX 块（含 40 位 hex `BASE` 校验、无 `<(...)`）exit 0：每条提交过 `check-commit-message.sh` 且 `Signed-off-by` 与 `Executed-by` 各恰好 1 行；`Executed-by` 是实际执行器 UI footer 的 `Model@Effort`。
- [ ] `git diff --name-only <BASE> HEAD`（Step 4 块内用 `git diff --name-only "$BASE" HEAD` 两个独立参数）只列 6 个 in-scope 文件，`git status --porcelain` 干净（Bootstrap 后无 `?? third_party/...`），未改 `pkg/browser/install.go`、`plans/` 或 `.git/info/exclude`。
- [ ] `plans/README.md` 状态行与计划实施记录由 advisor 更新（executor 跳过）。

## STOP conditions

触发任一条立即停止并报告（不要即兴绕过）：

1. `git diff`/`git status` 在 Planned-at `002ae1f2` 对这 6 个文件的检查结果与 Current state 摘录内容不一致，或摘录在 live code 中找不到（仅行号漂移不算）。
2. 三个目标 `windows` 分支之一已经是 `rundll32` / `ShellExecute` 直接启动（上游已修，假设不成立）。
3. 任一 Step 的「改生产代码前红测」意外 PASS（假绿），或红是编译失败而非测试断言失败（含 `imported and not used`、`build failed`、`undefined`）。
4. 某一步 Verify 在合理修正后仍连续失败两次。
5. 需要触碰任何 out-of-scope 文件才能通过门禁——特别是觉得「应该把 `pkg/browser/install.go` 也改掉」时：**不要改它**，直接 STOP 报告冲突（owner 已裁定保留它）。
6. 发现本计划三处之外还有把**不可信/模型可控文件路径或 URL**传给 `cmd.exe` 的 Windows 启动路径：不要顺手修，报告精确文件/行与调用链；代码内固定字面量参数的内部调用（如 `install.go` 的固定 `chrome` 参数）只在 NOTES 说明，不触发本条 STOP。

## Maintenance notes

- **留给 owner 的 Windows 真机验收（本环境为 macOS，无法运行 Windows 二进制）**：
  在 Windows 上建一个文件名含 `&` 和 `%` 的 HTML 交付物（例如 `report&demo%1.html`），分别在 Web 产物打开、
  TUI 图片/交付物点击、VS Code HTML 交付物卡片打开确认只打开该页面、不弹出第二条命令执行；再用含
  `&` query 的 OAuth 登录 URL 在 TUI 登录一次确认回调 state/code 完整到达。`pkg/browser` 的扩展安装打开页未改。
- `rundll32 url.dll,FileProtocolHandler` 直接交给 ShellExecute；它依赖系统对目标扩展名/协议的关联，与现有
  `pkg/llm/*/auth.go` 三处登录链接打开器保持一致，本计划不改变 macOS 的默认浏览器 bundle 语义。
- 将来若要把多个 `rundll32` 调用点收敛成共享 Go 辅助函数，该函数必须放在 `pkg/tui` 与 `pkg/gateway` 都能 import
  的更底层包（且同步评估 `gateway`/`tui` fan-out ratchet，不得上调 `fanOutBudgets`）；本次刻意不做这层抽象。
- 相邻但明确不做：Web 前端打开本地产物的其他路径若不经这三个函数，不在本次三处审计证据内；发现时只报告。

## Review notes

- 2026-12-30 执行前刷新（owner 通过 challenge-ruling 选定「扩到 VS Code，排除 install.go」）修复原稿六个执行缺陷：
  ①漏 VS Code `deliverableGate.ts` 同一 `filePath` 注入面；②Step 3 grep 必中 `pkg/browser/install.go` 导致必败且与 Out-of-scope 冲突；
  ③TUI `imageViewerCommand` 读 `runtime.GOOS` 且无 Windows 断言，原 STOP「找不到断言」与 smoke 现状脱节；
  ④TUI `-run` 正则用反斜杠竖线造成 RE2 字面量竖线零用例假绿，Done criteria 漏 `-tags fts5`/`PKG_CONFIG_PATH`/scratch `FOREBRAIN_HOME`；
  ⑤原 Step 1 断言引用测试内不存在的 `filePath` 变量、`args[:3]` 可能 panic；
  ⑥原稿没有红→绿顺序，且未说明 `third_party/silk` 是 tracked 目录、`node_modules` 需接线。
- **独立冷读第 1 轮（`plan` reviewer，基线 `002ae1f2`，在 fresh `/private/tmp` clone 实测）→ REVISE 5 条，advisor 已逐条亲核并全部修订**：
  - F1（HIGH，成立）：`artifact_open_test.go` 的 `strings` 仅用于被替换掉的 `strings.Join`，原 Step 1 不删 import 会得到 `"strings" imported and not used` 编译红 → 已在 Step 1 同批加入删 `"strings"` import（含具体 import 块前后文本与 `grep` 自检）、更新 Scope 与 Done/STOP。
  - F2（HIGH，成立）：`.gitignore` 的 `third_party/libtokenizers/`、`third_party/pdfium/` 带尾斜杠，只忽略真实目录；主仓 worktree 因本地 `.git/info/exclude` 有额外行掩盖了 `??`，fresh clone 会暴露 → Bootstrap 改为创建真实 `libtokenizers`/`pdfium` 目录并只链接内部明确列名的平台子目录（绕开主目录遗留的自指 `libtokenizers` symlink 与 `.DS_Store`），Bootstrap 末尾加 `test -z "$(git status --porcelain)"`，提交只显式 `git add` in-scope 文件、禁止 `-A`/`.`。
  - F3（HIGH，成立）：`TestHandleSessionArtifactOpenOpensRegisteredFileOnly` 不以 `TestArtifactOpen` 开头，原 `-run '^TestArtifactOpen'` 只选中 1 个 → gateway 聚焦改为精确匹配两个测试名的 `'^Test(ArtifactOpenCommandRoutesBrowserAndSystemViewer|HandleSessionArtifactOpenOpensRegisteredFileOnly)$'`，放在表下代码块给出不带 Markdown 反斜杠的执行命令并计行首 `--- PASS:`。
  - F4（HIGH，成立）：`/bin/sh` 不支持 `<(...)`，跨调用 `$BASE` 为空会把 `git diff "$BASE"..HEAD` 变成 `..HEAD` 空 diff → Step 4 改为单调用纯 POSIX `/bin/sh` 块（显式字面量 `BASE` + 40 位小写 hex 校验 + `git diff --name-only "$BASE" HEAD` 两独立参数 + `got`/`want` 字符串比较，无进程替换）。
  - F5（MEDIUM，成立）：`CONTRIBUTING.md:100-110` 要求 `Executed-by` 为执行器自己 UI footer 的 `Model@Effort`；`check-commit-message.sh` 不查 `Signed-off-by` 且 hooks 未装 → Git workflow 给出完整 `mktemp` 消息文件 + `check-commit-message.sh "$msg"` + 显式 `git add` + `git commit -s -F "$msg"` 模板，并在提交后立即核对 `Signed-off-by`（含精确姓名邮箱行）与 `Executed-by` 各 1 条；Step 4 循环对每条提交复查这两项。同时说明本次派发记录的执行器为 `qoqo/Kimi-K3.2-Flash`、runtime effort `max`，若自身 UI footer 不同以自身 UI footer 为准。
  - 评审的非阻断观察也已顺手吸收：文件中两处（含 `fakeViewer`）相同 `cmd.exe on Windows` skip 文案都在 in-scope 测试文件内，已统一为同一句准确文案（替换前计数断言为 2）；`openai/auth.go` 摘录行号标签修正为 `:790-793`。
- **第 1 轮闭环复核与 R1 修订（2026-12-30）**：同审者实测确认 F1/F2/F3/F5 全部 CLOSED；F4 因修订块里把区间写成 `git rev-list "$BASE" HEAD`（两个正 ref 取可达提交并集，在非 shallow 克隆枚举全部祖先并撞上历史提交 `submit plans` 的旧消息格式）判 OPEN（回归 R1）。advisor 在同一时刻做 569 全链路干跑时独立撞上同一根因并定位，现已把 567 第 511、518 行两处改为 `"$BASE"..HEAD`（`git diff --name-only "$BASE" HEAD` 保持 `git diff` 正确的双参数端点比较不动，其余块未改）。同审者随后做仅针对 R1 的最终闭环确认：在 `is-shallow-repository=false` 的非 shallow 临时克隆上以 `BASE=002ae1f22d7a488e944b4d78c701adefac55974b` 与 4 个真实新提交（累计恰改 6 个 in-scope 文件、工作树干净）经 `/bin/sh` 原样执行 Step 4 块，rc=0 输出 `SCOPE_AND_COMMITS_OK 4 commits`（旧并集写法 count 为 1587）；F1–F5 全 CLOSED、R1 CLOSED、`FINDINGS: none`、最终 **VERDICT: APPROVE**。前轮未改部分的已通过门禁按评审规则复用（gateway 2 PASS、TUI 4 PASS、TS `npm test` 191/190 pass/1 skip、`vet`/`gofmt`/`pkg/architecture`/`go build ./...` 全过；Windows 真机未跑，留 owner）。

## Implementation Status

- **Verdict**: APPROVE（执行阶段 **0 修订轮**；执行器 `qoqo/Kimi-K3.2-Flash@max`）
- **Executor worktree / branch**: `.worktrees/567-windows-launcher-quoting`（分支同名；合入后 worktree 与分支均已删除）
- **Commits / merge**: 开工基线 `BASE=002ae1f22d7a488e944b4d78c701adefac55974b`；3 个提交 `a4a7c0dcbe49aea7a488635e0f3b19ab808d0d40`（gateway）→ `f89faab6dfcf9707f4c620cf12397fe9bafb7158`（TUI）→ `b46f4aaff748f4a841d09f2608c4867157197ad1`（VS Code）。因 `dev` 开工后未前进（仍为 `002ae1f2`），直接从 `002ae1f2` `--ff-only` 合入 `dev` 到 `b46f4aaf`（未 push）。每条提交 `check-commit-message.sh` 通过，`Executed-by: qoqo/Kimi-K3.2-Flash@max` 与 `Signed-off-by: wubin1989 <328454505@qq.com>` 各恰 1 行。
- **Scope & diff（advisor 亲核）**：`git status --porcelain` 干净，`git diff --name-only "$BASE" HEAD` 恰为 Scope 的 6 个文件（合计 +70/−10），`pkg/browser/install.go` 与 `plans/`、`.git/info/exclude` 零改动；全 diff 174 行逐行读完，每个 hunk 都对应 Step 1–3（gateway/TUI 各自 windows 分支改 `rundll32 url.dll,FileProtocolHandler`、VS Code `browserOpenArgv` 同样改、TUI 抽私有纯函数 `imageViewerCommandFor(path, goos)` 保 `imageViewerCommand` 签名不变、两处 skip 文案更新但跳过条件不动、gateway 测试删 unused `strings` import 且先查 `len(args)==2` 再索引）。
- **Advisor 亲自复跑 Done criteria（全过）**：在 worktree 内重跑 `gofmt -l` 4 文件（空）、`go vet -tags fts5 ./pkg/gateway ./pkg/tui`（带 `PKG_CONFIG_PATH` exit 0）、gateway 精确聚焦（恰 2 个行首 `--- PASS:`、0 FAIL）、TUI 精确聚焦（恰 4 个行首 `--- PASS:`、0 FAIL）、`go test -tags fts5 ./pkg/architecture`（ok）、`go build -tags fts5 ./...`（exit 0）、VS Code `npm run typecheck`（exit 0）与 `npm test`（191 tests / 190 pass / 0 fail / 1 skipped）、Step 4 第 1–2 项 grep 边界（`"/c", "start"` 仅 `pkg/browser/install.go` 固定参数那 1 行、TS 无 `'/c', 'start'`）以及字面量填入 `BASE` 的原样 Step 4 第 4 项块（`/bin/sh` exit 0，`SCOPE_AND_COMMITS_OK 3 commits`）。
- **红测承重独立验证（advisor 在一次性 detached worktree 做，已清理）**：保留全部新测试、只把生产侧改回旧行为——①gateway `artifact_open.go` 回退到 `BASE` → 测试 `windows html command = cmd [...]` 断言 FAIL（rc=1，无编译错）；②TUI 仅把 `imageViewerCommandFor` 的 `windows` 返回改回 `"cmd"` → 两个 Windows 子测试 FAIL、darwin 子测试 PASS（无编译错）；③VS Code `deliverableGate.ts` 回退到 `BASE` → 定向测试 `# pass 0` / `# fail 2`。三处均证明测试对真实缺陷承重，非假绿。
- **合入后 `dev` 主树复验（`b46f4aaf`）**：gateway 聚焦 2 测试 ok、TUI 聚焦 4 测试 ok、`pkg/architecture` 全量 ok、`go vet` exit 0、VS Code `npm test` 191/190 pass/0 fail/1 skip、`gofmt -l` 空。按批次节奏本份未单跑 `go clean -cache`（第一波已做干净缓存门禁并定位既有 mcp 冷启动 flake；整批收口再做统一干净缓存门禁）。
- **Executor NOTES 与偏差裁决**：
  1. 执行器报告 `mktemp /private/tmp/fb-567-gw.XXXXXX.log` 失败并改用末尾 X 模板——advisor 实测根因更深：macOS BSD `mktemp` 只随机化**末尾连续 X**，`XXXXXX.log` 会创建字面量含 `XXXXXX` 的文件名（不随机），首次删掉文件可成功、并发或残留时 `O_EXCL` 撞 `File exists`（与执行器报错吻合）。裁决：执行器改用末尾 X 模板正确；后续所有计划的 `mktemp` 模板统一去掉 `.log` 后缀。
  2. 执行器 Step 4 首次把含嵌套单引号的片段塞进外层单引号 `/bin/sh -c` 解析失败（未执行门禁），随后改为写到 worktree 外临时脚本文件用 `/bin/sh` 执行同一组门禁全过并删除临时脚本——判为合理操作方式调整，advisor 已独立复跑通过。
- **留给 owner 的验收**：Windows 真机验证文件名含 `&`/`%` 的 HTML 产物在 Web/TUI/VS Code 打开与含 `&` 的 OAuth 登录链接（见 Maintenance notes）；`pkg/browser/install.go` 按 owner 裁定保留原 `start chrome` 固定参数调用未改。
