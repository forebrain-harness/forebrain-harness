# Plan 580: 内嵌 Web UI 静态资源带缓存头与压缩，首页不再每次重下 900 KB

- **Generated and delivered by**: qkey/kmodel_latest
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving on. If
> anything in "STOP conditions" occurs, stop and report. When done, update this
> plan's status row in `plans/README.md` unless your reviewer maintains it.
>
> **Drift check (run first)**: `git diff --stat 26983161 -- pkg/gateway/http_server.go pkg/gateway/http_server_test.go`
> and `git status --porcelain -- <same paths>`; on content mismatch, STOP.

## Status

- **Priority**: P3
- **Effort**: S
- **Risk**: LOW
- **Depends on**: none
- **Category**: perf
- **Planned at**: commit `26983161`, 2026-12-25

## Why this matters

`serveSPA`（`pkg/gateway/http_server.go:494-517`）把 `embed.FS` 里的文件直接交给
`http.ServeFileFS`：嵌入文件没有 ModTime，因此没有 `Last-Modified`/条件请求；整条路径也没有任何
`Cache-Control`（`grep -n Cache-Control pkg/gateway` 只命中 `files_write.go`、`session_files.go`），
没有 `Content-Encoding` 中间件。

构建产物是 `pkg/gateway/dist`（18 MB、737 个文件），入口
`index-*.js` 约 720 KB、`index-*.css` 约 190 KB，`dist/index.html` 以未压缩方式引用它们。
结果是：**每次打开或刷新页面都重新下载约 900 KB 未压缩内容**，文件名明明带内容哈希（可以永久缓存）
却没有任何缓存头。

修法很简单：`/assets/` 下的哈希文件名给一年的 `immutable` 缓存，`index.html` 给 `no-cache`；
文本资源在客户端支持时 gzip（带 `Vary: Accept-Encoding`）。

## Current state

- `pkg/gateway/http_server.go:494-517`：

```go
func serveSPA(w http.ResponseWriter, r *http.Request, fsys fs.FS) {
	name := cleanFSPath(r.URL.Path)
	if name != "" {
		if f, err := fsys.Open(name); err == nil {
			st, statErr := f.Stat()
			_ = f.Close()
			if statErr == nil && !st.IsDir() {
				http.ServeFileFS(w, r, fsys, name)
				return
			}
		}
	}
	if strings.HasPrefix(r.URL.Path, "/api") || strings.HasPrefix(r.URL.Path, "/ws") {
		http.NotFound(w, r)
		return
	}
	index, err := fs.ReadFile(fsys, "index.html")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(index)
}
```

- 调用点：`pkg/gateway/server.go:886`（`attachStaticUI` 那一带；先 `grep -n "serveSPA" pkg/gateway/*.go` 确认只有这一处入口）。
- 构建产物特征（先自己确认一次）：`ls pkg/gateway/dist/assets | head` 的文件名形如 `index-CAactL27.js`
  （带内容哈希）；`ls pkg/gateway/dist` 顶层有 `index.html`、`assets/`、以及可能存在的图标文件。

## Commands you will need

| Purpose | Command | Expected on success |
|---------|---------|---------------------|
| gofmt | `gofmt -l cmd pkg third_party plugins` | 无输出 |
| vet | `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; CGO_ENABLED=1 go vet -tags fts5 ./pkg/gateway` | exit 0 |
| 聚焦测试 | `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -run 'SPA\|Static' -count=1` | ok |
| 手工看头 | 起一个隔离 home 的网关后 `curl -sI http://127.0.0.1:6060/assets/<某个文件> \| grep -i 'cache\|encoding'` | 有 Cache-Control / Content-Encoding |

## Scope

**In scope**:
- `pkg/gateway/http_server.go`
- `pkg/gateway/http_server_test.go`

**Out of scope**:
- 前端构建配置（不加 vite 压缩插件、不生成 `.gz` 产物）。
- 已有 CSP/加固头的落点（见 plans/573，两条计划互不影响：573 改中间件，本条改静态出口）。
- `/api` 与 `/ws` 路由的响应。

## Git workflow

- Worktree: `.worktrees/580-static-assets-cache`，从 `dev` HEAD 建。
- 两个提交（缓存头 / 压缩）；不要 push。

## Steps

### Step 1: 按路径给缓存头

在 `serveSPA` 命中文件的分支里、`http.ServeFileFS` 之前加：

```go
		if strings.HasPrefix(name, "assets/") {
			// vite writes a content hash into every name under assets/, so the
			// bytes behind a URL never change.
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			// index.html names the current hashes: it must be revalidated.
			w.Header().Set("Cache-Control", "no-cache")
		}
```

（`name` 是 `cleanFSPath` 之后的（无前导 `/`）形式，例如 `assets/index-XXX.js`、`index.html`；先确认 `cleanFSPath` 的返回形状再照抄。）
`index.html` 那条 fallback 出口也同样设 `Cache-Control: no-cache`。

**Verify**: `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -run 'SPA\|Static' -count=1` → ok

### Step 2: 文本资源 gzip

对 `assets/` 下的文本资源（按扩展名判断：`.js .css .html .svg .json .map`），当
`strings.Contains(r.Header.Get("Accept-Encoding"), "gzip")` 时：把文件读进内存、`gzip.NewWriter` 压一次、
写回，并设置 `Content-Encoding: gzip`；无论是否压缩都设 `Vary: Accept-Encoding`。
不满足条件（不支持 gzip、扩展名不在表里、文件小于 1 KiB）时保持现在的 `http.ServeFileFS` 路径。

要求：
- 不要动 `/api`、`/ws` 和 fallback 的逻辑（fallback 的 `index.html` 也照同一规则压缩即可，但只在 ≥1 KiB 时）。
- 压缩后的响应要设 `Content-Length`（`w.Write` 之前 `w.Header().Set("Content-Length", strconv.Itoa(len(compressed)))`），
  否则 `net/http` 会用 chunked 编码。

**Verify**: 构建并起一个隔离网关（`make ui` 或直接 `go build` 后用已存在的 `dist`），
`curl -sI -H 'Accept-Encoding: gzip' http://127.0.0.1:6060/assets/<某个 js>` 的三个头齐备；
`curl -s --compressed -o /dev/null -w '%{http_code}' http://127.0.0.1:6060/` → 200；
`curl -sI -H 'Accept-Encoding: identity' http://127.0.0.1:6060/assets/<某个 js>` 没有 `Content-Encoding`。

### Step 3: 两条测试

在 `pkg/gateway/http_server_test.go`（或该包里已有的 SPA 静态测试文件，先 `grep -rn "serveSPA" pkg/gateway/*_test.go`）：

1. 用 `fstest.MapFS`（或该包已有的方式）注册 `index.html` 与 `assets/app-HASH.js`：
   - `GET /` → `Cache-Control: no-cache`；
   - `GET /assets/app-HASH.js` → `Cache-Control: public, max-age=31536000, immutable`。
2. 同上，带 `Accept-Encoding: gzip` 请求 js → `Content-Encoding: gzip` 且解压后内容与源文件一致；不带时没有该头。

**Verify**: `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -run 'SPA\|Static' -count=1` → ok，新用例 PASS

## Test plan

见 Step 3。回归点：深层路由（例如 `/projects/abc`）仍回落到 `index.html`；`/api/nothing` 仍 404。

## Done criteria

- [ ] `gofmt -l cmd pkg third_party plugins` 无输出
- [ ] `CGO_ENABLED=1 go vet -tags fts5 ./pkg/gateway` exit 0
- [ ] `go test ./pkg/gateway -count=1`（整包）ok，新用例 PASS
- [ ] `grep -n "Cache-Control" pkg/gateway/http_server.go` 命中 2 处以上
- [ ] Step 2 的 curl 输出写进报告（三个头各一行）
- [ ] `git status` 只有 scope 内 2 个文件
- [ ] `plans/README.md` 状态行更新

## STOP conditions

Stop and report if:

- `serveSPA` 的形状与摘录不一致，或有第二处静态出口。
- `cleanFSPath` 的返回值带前导 `/`（那 `assets/` 的判断要相应调整，写清楚你怎么判断的）。
- 加 `Content-Encoding` 后前端页面加载失败（例如某个资源被浏览器按两次压缩解析）—— 回退压缩这一步，
  只保留 Step 1 的缓存头，并把现象写进报告。
- `precompressed` 产物（`.gz` 文件）已经存在于 dist 里（有的话直接服务它们，不要现场压缩）。

## Maintenance notes

- 缓存策略的前提是「vite 给 `assets/` 下的文件名写内容哈希」；若某天构建改配置让文件名不再带哈希，
  这条 `immutable` 缓存会让浏览器拿旧文件 —— 届时必须改回 `no-cache`。
- 现场压缩每次请求都会付出 CPU；因为是本机服务可以接受。若将来发现首页加载 CPU 有意义，
  改成构建期预压缩（会牵动 `vite.config`）而不是加内存缓存。
- 评审重点：`Vary: Accept-Encoding` 是否两种分支都设；`Content-Length` 是否设了。

## Implementation record

- **Verdict**: APPROVE, zero revision rounds (advisor review, 2026-12-25).
- **Executor**: isolated worktree `.worktrees/580-static-assets-cache`, branch
  `580-static-assets-cache` from `26983161`, two commits
  (`93e44f87` cache headers, `cd56781d` gzip), rebased onto `dev` `239fc818`
  with no conflict (572 touched the same two files but different regions),
  2 files +173/−0; landed on `dev` by `git merge --ff-only`
  (`239fc818..cd56781d`); worktree and branch removed; not pushed.
- **Checks re-run by the reviewer on the rebased worktree**:
  `gofmt -l cmd pkg third_party plugins` no output ·
  `CGO_ENABLED=1 go vet -tags fts5 ./pkg/gateway` exit 0 ·
  `FOREBRAIN_HOME=$(mktemp -d) CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -count=1`
  → ok (16.4s), which includes `TestServeSPAStaticAssetCaching` and
  `TestServeSPAGzipNegotiation`.
- **Real-run evidence (executor, same code before the rebase)**: against a
  built `pkg/gateway/dist` the entry js came back with `Content-Encoding: gzip`,
  `Content-Length: 227746`, `Vary: Accept-Encoding` and the `/assets/*`
  `Cache-Control: public, max-age=31536000, immutable`; an identity request
  carried no `Content-Encoding`; the gunzipped body matched the 720136-byte
  file on disk; `/` answered 200 with `no-cache`. The reviewer did not re-run
  the binary.
- **Verification notes**: `curl -sI` (HEAD) answers 401 because
  `GatewayAllowsAnonymousGET` covers GET only — probe with GET `-D -`. On the
  gateway `/api/nothing` returns 401 rather than 404; the SPA-level 404 is
  pinned by the existing `TestStaticSPAHandlers`.
- **Known limits left as planned**: `index.html` (519 B) is below
  `minGzipBytes` (1 KiB) so it is served raw; compression is done per request
  (no cache), which the maintenance note already accepts for a local server.
