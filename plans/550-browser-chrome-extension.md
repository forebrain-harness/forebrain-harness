# Plan 550: Forebrain 浏览器扩展（手与眼）+ 打包交付 + 真机验收

- **Generated and delivered by**: qoqo/Qwen4-Max@xhigh
- **Review rounds**: 0
- **Last review conclusion**: none

## Status

TODO（P1 / L / HIGH；**基线在派发时重钉为「547 合入 dev 的那个提交」**（评审四轮 N2：首稿基线 `39d89faf` 上 547 一定会改 `frontend/src/lib/approvalGates.ts`、`editors/vscode/src/approvalText.ts`、l10n bundle，用旧基线跑漂移检查必然误 STOP），其余 in-scope 路径内容自 `2cd03eca` 无变化；**依赖 [547](547-browser-bridge-core.md)**：扩展按 547 的协议 v1 与扩展侧工具目录实现，真机验收需要 547 已合入 dev **且包含其评审修正 B1（审批边界三处登记）/M5（「不再询问 <host>」语义）/M9（线上参数驼峰）/M10（信封字段）**。编号说明：548/549 是并行会话的「会话锚点」计划，与本计划无关）

**漂移检查（任何一步之前；`<547-merge>`＝547 合入提交）**：

```bash
git diff --stat <547-merge> -- editors/vscode/build.mjs editors/vscode/package.json .gitignore Makefile npm/scripts/build-platform-packages.sh pkg/tool/card_facts.go pkg/cardview/render.go pkg/gateway/api_extra_settings.go frontend/src/lib/settingsSchema.ts frontend/src/lib/approvalGates.ts editors/vscode/src/approvalText.ts editors/vscode/l10n/bundle.l10n.zh-cn.json frontend/src/components/settings/SettingsWebToolsTab.vue frontend/src/composables/usePendingActions.ts
git log --oneline <547-merge>..HEAD -- pkg/browser pkg/run/browser.go | head
grep -n '"browser":' pkg/safety/engine.go; grep -n '"browser_act", "browser_evaluate"' pkg/run/permissions.go
```

期望：第一条为空或仅行号漂移（评审四轮 N1/N2：基线重钉后 547 在 approvalGates.ts/approvalText.ts/l10n 加的最小表项不再出现在 diff 里）；第二条为空或只有无关提交；第三条两个 grep 各命中 ≥1 行（证明 547 的评审修正已落地——登记在独立的行上，所以按 Done 判据的 grep 找，不按声明名找）。

## Why

547 交付了 harness 侧的桥接（端点、host 中继、安装器、三个模型侧工具），用假扩展验证了协议。本计划交付**真正的扩展**——装在用户日常使用的 Chrome 里，复用其登录态，在后台标签页组里读页面、点按钮、填表单、截图，登录/验证码墙交还用户——并把扩展打进 npm 平台包、在 owner 的真机上做端到端验收。

设计来源（都已读源码）：MiniMax Code 扩展 v0.8.7（本机 Chrome，ID `dikdibhbmegbieeigjacifcjdockofko`）的 native-messaging 连接、CDP 可信输入、DOM 快照 `[ref]`、每会话标签页组、`need_human` handover、登录墙识别、alert 自动接受、settle 逻辑；fortil/zcode-for-chrome（`e7d9966`）的 STALE_REF ref 作用域、受保护页/blockedHosts/总开关策略层、每标签页串行队列、懒 attach + 空闲 detach。owner 裁决（2026-12-20）：**不计工作量与成本，架构/性能/体验/能力最优**。

## Current state

- 547 的契约（执行器以合入后的代码为准）：协议 v1 与扩展侧工具名见 547「架构定稿」；host 名 `com.forebrain_harness.browser`；扩展 ID 钉死 `offdaengnilonmdlhojbjjcbnkgigaji`（manifest `key` 的 base64 公钥在 547 文首）；`forebrain browser install` 把扩展目录复制到 `<home>/browser-extension/`，`--from` 缺省读 `<可执行文件目录>/browser-extension/`；`forebrain browser status` 读 `<home>/browser-extension/manifest.json` 的 version。
- **扩展仓内先例** `editors/vscode/`：`package.json`（scripts：`compile: node build.mjs`、`typecheck: tsc --noEmit`、`pretest: node build.mjs --test`、`test: node --test 'dist-test/*.test.js'`；devDeps `@types/node`、`esbuild`、`typescript`——版本号照抄）；`build.mjs`（esbuild，`bundle:true`、`format:'cjs'`、`sourcemap:true`，测试从 `src/**/*.test.ts` 打到 `dist-test/`）；`.gitignore:32` `dist`、`:89` `editors/vscode/dist-test/`、`:90` `editors/vscode/out/`、`:31` `node_modules`。
- **打包** `npm/scripts/build-platform-packages.sh:211-220`：每个 target 把 `pdfium`、字典（`install-dictionary.sh`）、`models.json`/tokenizers（`install-assets.sh`）放到 `$pkg_dir/vendor/$triple/bin/`——扩展目录要加在同一处。`Makefile:141-142` `release:` 调它；`Makefile:77-81` `ui:` 是前端构建的写法。
- **工具卡片/审批文案的 per-kind 落点**（浏览器工具落进默认卡片也能用，本计划补事实与标题）：`pkg/tool/card_facts.go:571`（`web_fetch` 的 Web facts）、`:593`（`capture`）、`:625`（通用工具名列表）；`pkg/tool/header_parts.go:26`（`DisplayHeaderParts` 的 per-tool case，先例 `:608-609`；标题动词由 547 加，本计划不动——评审三轮）；`pkg/cardview/render.go:121-123`；TUI 审批文案 `pkg/tui/overlays.go:2075`（547 已加 `browser_act`/`browser_evaluate`）；web 审批文案 `frontend/src/locales/index.ts:2196-2201`（`chat.webFetch*` 键，中文）与 `:4948-4950`（英文；评审修正 m1）；web 设置字段 `settings.field.agents.defaults.web_fetch.*`（`:399-401`），组件 `frontend/src/components/settings/SettingsWebToolsTab.vue` + `SettingsWebToolsTab.test.ts`；待审动作 `frontend/src/composables/usePendingActions.ts`。
- Chrome 事实（已核实）：MV3 service worker 由 `chrome.runtime.connectNative` 的 port 保活期间存活，断开即可能被回收——MiniMax 用 30s `chrome.alarms` 保活＋1.5s 重连；`chrome.debugger` 附着时 Chrome 顶部显示「开始调试此浏览器」信息条；`chrome.tabs.captureVisibleTab` 只能截活动标签页，所以后台标签页截图走 CDP `Page.captureScreenshot`；Chrome 137+ 品牌版忽略 `--load-extension`（只能手动 Load unpacked 一次）；native messaging 帧 host→Chrome ≤ 1 MB、Chrome→host ≤ 64 MiB。
- 环境：Node v22.22.1；`editors/vscode` 用 npm（不是 pnpm）；owner 本机 Chrome `/Applications/Google Chrome.app`，且已装 MiniMax 扩展可作对照。

## Commands you will need

| Purpose | Command | Expected on success |
| --- | --- | --- |
| 安装依赖 | `cd editors/chrome && npm ci --no-audit --no-fund`（首次无 lock 时 `npm install` 并提交 lock） | exit 0 |
| 构建 | `cd editors/chrome && node build.mjs` | `dist/{background.js,popup.js,page.js,manifest.json,popup.html,howto.html,icons/}` |
| 类型检查 | `cd editors/chrome && npm run typecheck` | exit 0 |
| 单测 | `cd editors/chrome && npm test` | 全部 `# pass`，无 `# fail` |
| 构建二进制 | `CGO_ENABLED=1 go build -tags fts5 -o ./build/bin/forebrain ./cmd/forebrain` | exit 0 |
| 安装到本机（开发路径） | `./build/bin/forebrain browser install --from editors/chrome/dist`（553 合入后改为 `--unpacked editors/chrome/dist`；默认模式＝商店分发） | 打印 manifest 路径与 Load unpacked 步骤 |
| 真机 Go 测试 | `FOREBRAIN_BROWSER_LIVE=1 CGO_ENABLED=1 go test -tags fts5 ./pkg/browser -run TestLiveExtension -count=1 -v`（**不设 `FOREBRAIN_HOME`**——评审修正 B1：Chrome 拉起的 host 按安装器写的 home 标记解析到真实 home，临时 home 的 harness 它永远找不到；测试只在真实 home 的 `run/browser/` 下写自己的临时记录并在 Close 时删除） | `--- PASS` |
| Go 门禁 | `gofmt -l cmd pkg plugins` 空；`CGO_ENABLED=1 go test -tags fts5 ./pkg/tool ./pkg/cardview ./pkg/browser -count=1` | 全部 ok |
| 前端 | `cd frontend && pnpm typecheck && pnpm exec vitest run src/components/settings/SettingsWebToolsTab.test.ts src/composables/usePendingActions.test.ts` | exit 0 |
| 打包脚本 | `FOREBRAIN_BUILD_TARGETS="<本机三元组>" npm/scripts/build-platform-packages.sh` 后 `ls npm/dist/*/vendor/*/bin/browser-extension/manifest.json` | 存在 |

## Scope

**In scope**：

- 新建 `editors/chrome/`：`package.json`、`package-lock.json`、`tsconfig.json`、`build.mjs`、`README.md`、`scripts/smoke.mjs`、`public/manifest.json`、`public/popup.html`、`public/howto.html`、`public/icons/{16,32,48,128}.png`、`src/*.ts` 与 `src/*.test.ts`（清单见 Steps）
- `Makefile`（`chrome` target）、`npm/scripts/build-platform-packages.sh`（复制扩展目录）、`.gitignore`（`editors/chrome/dist-test/`）
- `pkg/browser/service_test.go`（加 live 测试，env 守卫）、`pkg/browser/protocol.go`（仅当协议需要补字段——与 547 同步）
- `pkg/tool/card_facts.go`、`pkg/cardview/render.go`（浏览器工具的卡片事实与 body 开关；标题动词由 547 在 `pkg/tool/header_parts.go` 加，本计划不动）+ 对应 `_test.go`
- `pkg/gateway/api_extra_settings.go`（`settingsFieldList` `:1152` 注册五个 `agents.defaults.browser.*` 路径——评审二轮 N7：web 设置页字段只来自这个注册表与下面的 schema，未注册即不可读写；先例 `:1199` `agents.defaults.web_fetch.allow_private_ip`）、`frontend/src/lib/settingsSchema.ts`（`SETTINGS_FORMS` 加「浏览器」分组；先例 `WF` 常量 `:142`）
- `frontend/src/locales/index.ts`、`frontend/src/composables/usePendingActions.ts`、`frontend/src/lib/approvalGates.ts`、`frontend/src/components/settings/SettingsWebToolsTab.vue` + `.test.ts`（浏览器配置字段与审批文案）；`pkg/gateway/dist` 按仓库惯例由 `make ui` 再生并提交
- `editors/vscode/src/approvalText.ts`、`editors/vscode/l10n/bundle.l10n.zh-cn.json`、`editors/vscode/src/approvalText.test.ts`（浏览器工具的完整审批文案；547 只加最小表项）
- 根 `README.md`：在描述 `capture`/`web_fetch` 的位置加「Browser (computer use)」一小节（若无此位置，只写 `editors/chrome/README.md`）

**Out of scope**：

- `pkg/run/browser.go`、审批/配置语义——547 已定，不改（协议字段需要变时两处同改并 STOP 报告）。
- 跨源 OOPIF 内部元素的 ref 寻址（本期：快照列出帧位置、用 `screenshot` + `x,y` 点击；见 Maintenance notes 的 v2 设计）。
- Chrome Web Store 上架、CRX、企业策略分发。
- Firefox/WebKit。

## Git workflow

- 分支 `exec-550-browser-extension`，worktree `.worktrees/exec-550-browser-extension`（从 547 合入后的 dev HEAD 建）。
- 每步一个 commit，Conventional Commits + DCO：`feat(chrome): extension scaffold and protocol`、`feat(chrome): cdp, groups and page helper`、`feat(chrome): read tools`、`feat(chrome): act tools and handover`、`feat(chrome): popup, howto and packaging`、`feat(cards): browser tool facts`、`feat(web): browser settings and approval copy`。
- 不 push、不合并。

## 架构定稿（扩展内）

```
Chrome（每个 profile）
  service worker (background.ts)
    ├─ native port ←→ host（chrome.runtime.connectNative(HostName)；30s alarm 保活；onDisconnect 1.5s 后重连）
    ├─ dispatch(req)：policy → 每标签页串行队列（并行 ≤4 标签页）→ TOOLS[tool](args) → response
    ├─ groups.ts：每 session 一个命名彩色标签页组（用户当前窗口），handover 标记，空闲回收，用户改名即接管
    ├─ cdp.ts：chrome.debugger 懒 attach；Page/Runtime/Network/Log 事件缓冲；settle；dialog 处理；空闲 60s detach
    ├─ input.ts：Input.dispatchMouseEvent / dispatchKeyEvent / insertText（MiniMax input.js 的键表与 commands 逻辑）
    ├─ page.js：注入页面的 helper（chrome.scripting.executeScript({files:['page.js'], allFrames:true})，隔离世界，window.__fb）
    ├─ refs.ts：标签页级 ref 表 eN → {frameId, key}，导航即失效（STALE_REF）
    └─ badge.ts：OFF / ON / 登录（一个渲染器，两种状态并存）
  popup.html + popup.ts：连接状态（host pid/surface/version、扩展版本）、总开关、blockedHosts、howto 三步
```

**manifest（`public/manifest.json`）**：MV3；`name` "Forebrain Browser"；`version` "0.1.0"；`minimum_chrome_version` "120"；`background.service_worker` "background.js"（`type: module`）；`permissions` `["nativeMessaging","debugger","tabs","tabGroups","storage","alarms","downloads","notifications"]`；`host_permissions` `["<all_urls>"]`（`chrome.scripting` 注入需要，故 `permissions` 还要含 `"scripting"`，共 9 项）；`action.default_popup` "popup.html"、`default_title` "Forebrain Browser"；`key` = 547 文首公钥（单行）；`icons`。

**扩展侧工具目录**（与 547 Step 8 的 action 一一对应；所有工具从**信封**读 `req.session`、`req.sessionTitle`、`req.timeoutMs`（评审修正 M3：不从 `args` 读），改动类工具另读 `args.approvedHost?`；`args` 键名一律驼峰、以 547 Step 8.2 的「模型 JSON → 线上参数」表为准（评审修正 M4：`network_log` 的过滤键统一为 `urlContains`；`fill_form.mode`、`screenshot.quality`、`read_text.context`、`snapshot.filter`、`clear_site_data.storage`、`navigate.timeoutMs`（取信封 `req.timeoutMs`）为扩展侧可选参数，harness v1 不传（评审二轮 N10））；返回 `{text, image?}`，失败抛 `Error{code,message,hint}`；扩展侧内部超时＝信封 `req.timeoutMs` − 2s）：

| 工具 | 参数 | 行为与结果 |
| --- | --- | --- |
| `status` | — | `{text, enabled, version}`：host 是否连着（port 连接 + 最近 hello_ack）、总开关、扩展版本 |
| `tabs` | — | 所有标签页：`• tabId N: "title" (url) [group: <title>] [active] [protected]` |
| `tab_info` | `tabId?` | `{url, title, host}`（harness 审批预解析用；5s 内必答） |
| `tab_open` | `url?, title?` | 在 session 的组里建标签页；有 url 则走 `navigate` 的 settle；返回 tabId 与状态行 |
| `tab_activate` / `tab_close` / `tab_adopt` | `tabId` | 激活 / 关闭（只能关本 session 组内的、或被 `adopt` 过的）/ 把用户标签页移进本 session 的组 |
| `navigate` | `tabId?, url \| back \| forward \| reload, timeoutMs` | CDP `Page.navigate`/`Page.getNavigationHistory`+`Page.navigateToHistoryEntry`/`Page.reload`；**当前页**是受保护页或其它扩展页、debugger 附着不上时回退 `chrome.tabs.update` 导航到目标（目标 URL 本身受保护则按策略层拒绝——评审二轮 N10 消歧）；settle；返回 `URL/Title/Viewport/scroll` 状态行 + authNotice |
| `snapshot` | `tabId?, filter: interactive \| all, maxChars` | 页面助手收集可见元素 → 分配 `eN` → 文本行 `[eN] role "name" attrs`；头 `URL/Title/Viewport WxH, scrollY of H`；超 maxChars 标 `(truncated — use locate)`；跨源帧列 `iframe (cross-origin host) at (x,y) WxH — use screenshot + click x,y`；附 authNotice |
| `locate` | `query, limit` | 按文本/role/placeholder/name 匹配，复用已有 ref 或新分配；隐藏命中单独提示 |
| `read_text` | `maxChars, find?, context?` | `innerText`（含 image alt），`find` 时返回片段；跨源帧提示 |
| `screenshot` | `maxWidth?, fullPage?, quality?` | CDP `Page.captureScreenshot`（jpeg，默认 q75；`fullPage` 用 `captureBeyondViewport`），缩放到 CSS 像素宽 ≤ maxWidth（OffscreenCanvas）；返回 `{text:"Screenshot WxH in CSS pixels — x,y on this image can be passed to click directly.", image:{mime:"image/jpeg", data}}` |
| `wait_for` | `text?, selector?, urlContains?, gone?, timeoutMs` | 每 250ms 用助手 `check` 轮询；超时抛 `TIMEOUT` 含状态行 |
| `console_logs` / `network_log` / `page_health` | `regex?, errorsOnly?, limit?` / `urlContains?, failedOnly?, limit?` / — | 读 cdp.ts 事件缓冲（attach 期间采集；detach 后保留 10 分钟；评审三轮：`limit` 与 547 的映射表对齐） |
| `click` | `ref \| x,y, button?, double?, force?` | ref → 中心点（被遮先 `reveal` 再试；仍遮则 `force` 才 DOM click）→ `Input.dispatchMouseEvent`；新开标签页并入组并回报；下载回报；返回 `Clicked … + 状态行 + authNotice` |
| `hover` | `ref \| x,y` | `mouseMoved` |
| `type` | `ref?, text, clear?, submit?` | 真点击聚焦 → `selectAll` → `Input.insertText` → 可选 Enter → `valueOf` 核对（masked 不显示值） |
| `fill_form` | `fields:[{ref,value}], mode` | 文本/可编辑/select/toggle 逐项填写，blur 后二次核对（MiniMax fill_form 逻辑），逐行 ✓/✗ |
| `press_key` | `keys`（"cmd+a Backspace"、"Tab Tab Enter"） | `input.ts` 键表；cmd/ctrl+a/c/v/x/z 附 `commands` |
| `scroll` | `ref?, direction?, amount?` | ref → `scrollIntoView` 居中；否则 `mouseWheel` 于视口中心 |
| `upload` | `ref, paths` | 助手取 `RemoteObject` → `DOM.setFileInputFiles` |
| `dialog` | `accept?, text?` | `Page.handleJavaScriptDialog`；无弹窗回「No JS dialog is open」 |
| `handover` | `kind?, reason?, waitSec?` | `surfaceTab`（激活+聚焦窗口+drawAttention）+ badge「登录」+ 桌面通知 + `markHandover`；`waitSec` 轮询登录墙消失或 URL 变化，上限 170s |
| `done` | `keep?` | 关闭 session 的组（或收起并标记 kept）；回报关闭数量 |
| `clear_site_data` | `domain, storage?` | `Network.getCookies`/`Network.deleteCookies`/`Storage.clearDataForOrigin`；拒绝公共后缀（MiniMax `siteDomain` 的后缀表） |
| `evaluate` | `expression, offset?, maxChars?` | `Runtime.evaluate({returnByValue, awaitPromise, userGesture:true})`；异常 → 错误首行；分页 offset |

**策略层（`policy.ts`，纯函数，node 可测）**：受保护 URL（`chrome:`、`chrome-extension:`（非本扩展）、`devtools:`、`about:`（`about:blank` 除外）、`edge:`、`file:`、`view-source:`，Web Store 两个 host）；`blockedHosts`（`*.x.com` 与精确 host）；总开关 `enabled`（false → 除 `status` 外全部 `EXT_DISABLED`，并 detach 所有 debugger）；`approvedHost` 校验（评审二轮 N8、三轮 MAJOR-2 更正——按字面「当前页 host ≠ approvedHost 就拒」会让 `tab_open`/`navigate` 必败；按二轮写法 `back|forward|reload` 与 `clear_site_data` 仍必拒，因为 `args.url` 是字面量 `reload`、`new URL("reload")` 抛错得空 host）：改动类工具（含 `evaluate`）执行前——① `tab_open`/`navigate` 的 `url` 是绝对 http(s) URL 时比对 `host(args.url)`；② `navigate{back|forward|reload}` 与其余标签页动作比对 `host(tab.url)`；③ `clear_site_data` 比对 `hostOf("https://"+args.domain)`（其审批 URL 由 domain 直接构造，无竞态）；④ `approvedHost` 缺省（about:blank、harness 未闸）不校验；不等 → `HOST_CHANGED`（hint：让 harness 重新审批）。`dispatch` 只对**标签页作用域**工具走 `tabOf`（`tab_open`/`clear_site_data`/`done` 不走，否则会话首个 `tab_open` 就 `TAB_NOT_FOUND`，Step 8 live 测试第一步即挂——三轮 MAJOR-2）。policy 测试加 `TestApprovedHostReloadUsesCurrentTab`、`TestApprovedHostClearSiteData`、`TestApprovedHostNavigateUsesTargetURL`。

**页面助手（`src/page.ts` → 独立 bundle `dist/page.js`，自包含无 import；经 `chrome.scripting.executeScript({target:{tabId, allFrames:true}, files:['page.js']})` 注入隔离世界，`window.__fb ||= {refs: Map, …}`，再 `executeScript({func, args})` 调用）**：`candidates()` 返回可见的 `a[href],button,input,select,textarea,[role],[contenteditable],[onclick],[tabindex],h1-h6`（遍历穿透 open shadow root）的 `{key, role, name, attrs, rect, visible, inViewport}`；`assign(pairs)`；`center(key)`、`hit(key)`（elementFromPoint 是否命中目标或其后代）、`reveal(key)`、`jsClick(key)`、`focus(key)`、`selectAll(key)`、`fieldInfo(key)`（kind: text/editable/select/toggle/file，masked）、`valueOf(key)`、`setValue(key,v)`、`selectOption(key,v)`、`check({text,selector})`、`text(maxChars)`、`findText(find,context,limit)`、`locate(query,limit)`、`metrics()`、`scrollInfo()`、`authWall()`（强信号：可见密码框 ＋（验证码帧 ∣ 登录按钮 ∣ 一次性验证码输入）；弱信号：仅「登录」入口可见；kind: login/register/captcha/verify）、`frames()`（跨源 iframe 的 src/rect）。角色/名称推断照 zcode `injected.ts:115-170`（role 属性、tag、aria-label、associated label、placeholder、innerText 截断）。

**ref 作用域**：扩展为每个标签页维护 `refs: Map<eN, {frameId, key}>`，`webNavigation.onCommitted`/`tabs.onRemoved` 清空；动作解析不到 → `STALE_REF`（hint: snapshot again）。同进程子帧里元素的点击坐标＝帧内中心点 ＋ `Page.getFrameOwner(frameId)`→`DOM.getBoxModel` 的 iframe 偏移（逐级向上累加）。

**队列与超时**：每标签页串行（`queue.ts`），全局并行 ≤4 标签页；扩展侧每个工具的内部超时比 harness 侧短 2s。

## Steps

### Step 1: 脚手架

`editors/chrome/`：`package.json`（`"name":"forebrain-browser"`、`"private":true`、`"version":"0.1.0"`、`"type":"module"`，scripts 与 devDeps 照 Current state 的 vscode 先例，**另加 `@types/chrome`**——评审修正 M2：tsconfig `types:["chrome"]` 没有它 typecheck 必失败；`@types/chrome` 自带 `chrome.debugger` 类型（评审四轮核实：`export namespace _debugger` + `export { _debugger as debugger }`），不需要自写 `debugger.d.ts`）、`tsconfig.json`（`target ES2022`、`module ESNext`、`moduleResolution Bundler`、`strict`、`types:["chrome","node"]`（评审二轮 N9：`*.test.ts` 的 `import 'node:test'` 需要 `@types/node` 在程序内）、`lib:["ES2022","DOM"]`——评审修正 m3：同时含 `DOM` 与 `WebWorker` 会撞重复标识符；`ServiceWorkerGlobalScope` 不在 lib.dom 里（`@types/chrome` 也不声明），自写 `src/globals.d.ts` **只声明** `interface ServiceWorkerGlobalScope { /* 用到的成员 */ }`、**不碰 `self`**（评审三轮 MAJOR-3：lib.dom.d.ts 已有 `declare var self: Window & typeof globalThis`，再声明 `self` 会 TS2451/TS2403，typecheck 必红）；`background.ts` 顶部 `const sw = self as unknown as ServiceWorkerGlobalScope & typeof globalThis;`，SW 专有成员（`clients`/`registration`/`skipWaiting`）经 `sw.` 访问）、`build.mjs`（四个 entry：`src/background.ts`→`dist/background.js`（esm）、`src/popup.ts`→`dist/popup.js`（iife）、`src/page.ts`→`dist/page.js`（iife，**不得有 import**，build 时断言）——三个扩展 entry 都写 `platform:'browser'`、`target:'chrome120'`（别照抄 vscode 的 `target:'node20'`）；测试 `src/**/*.test.ts`→`dist-test/`（**`format:'esm'`、`platform:'node'`**——评审三轮 MINOR：不指定 platform 时 esbuild 默认 browser，`node:test` 解析不到；`"type":"module"` 下照抄 vscode 的 `format:'cjs'` 会让 `node --test` 报 `require is not defined in ES module scope`）；复制 `public/*` 到 `dist/`）、`public/manifest.json`（按上文）、`public/popup.html`、`public/howto.html`（三步：扩展已由 `forebrain browser install` 装好 → 在 forebrain 任意对话里说「用浏览器打开 …」→ 登录/验证码时浏览器会切到前台；中英双语）、图标（ImageMagick：`magick -size 128x128 xc:'#0b1220' -fill '#e2e8f0' -gravity center -pointsize 84 -font Helvetica -annotate 0 'F' icons/icon128.png` 再 `-resize` 出 48/32/16；ImageMagick 不在则 Python PIL；都不在则提交任意合法 PNG 并在报告里说明）。

**Verify**：`npm install && node build.mjs && npm run typecheck` → exit 0；`ls dist` 含 `background.js popup.js page.js manifest.json popup.html howto.html icons/`；`node -e 'const m=require("./dist/manifest.json"); console.log(m.key.length, m.permissions.length)'` → 打印 `392 9`（公钥 base64 长度 392、权限 9 项；`node -e` 默认 CommonJS，`"type":"module"` 只管 `.js` 文件，`require` 可用）

### Step 2: 纯模块（协议、策略、键表、ref、格式化）

`src/protocol.ts`（与 547 `pkg/browser/protocol.go` 逐字段一致：类型、错误码常量、`parseLine`、`stringify`）、`src/policy.ts`（`isProtectedUrl`、`matchesBlockedHost`、`checkPolicy(url, settings)`、`hostOf`）、`src/keys.ts`（CDP 键表与 `modifiersMask`，照 zcode `keys.ts` 的表＋MiniMax `input.js` 的 `commands` 规则）、`src/refs.ts`（`RefTable`：`assign(frameCandidates) → pairs`、`resolve(ref)`、`invalidate()`）、`src/format.ts`（快照行/标签页行/状态行的纯格式化：`snapshotLine(ref, role, name, attrs)`、`tabLine(tab)`、`statusLine(st)`、`authNotice(w)`、`handoverText(...)`）。每个模块一个 `*.test.ts`（`node --test`，无 DOM 依赖）。

**Verify**：`npm test` → 全 PASS：`TestParseRejectsUnknownType`、`TestProtectedURLs`（含 `about:blank` 放行、其它扩展页拒绝、Web Store 拒绝）、`TestBlockedHosts`（`*.bank.com` 匹配 `login.bank.com` 不匹配 `bank.com`）、`TestKeyMap`（Enter/Tab/cmd+a）、`TestRefTableStale`、`TestSnapshotLineFormat`（`[e12] button "Sign in" type=submit`）。

### Step 3: CDP 层、输入层、标签页组、badge

`src/cdp.ts`：`attach(tabId)`（`chrome.debugger.attach({tabId},"1.3")`，`Page/Runtime/Network/Log.enable`，`Emulation.setFocusEmulationEnabled{enabled:true}`——后台标签页继续渲染）；`state(tabId)`（`console`/`network`/`inflight`/`dialog`/`dialogLog`/`detachReason` 缓冲，上限 300 条）；`onEvent` 处理 `Network.requestWillBeSent/responseReceived/loadingFinished/loadingFailed`、`Runtime.consoleAPICalled/exceptionThrown`、`Log.entryAdded`、`Page.javascriptDialogOpening/Closed`（alert 自动接受并记录；confirm/prompt 存 `dialog` 并唤醒等待者）；`send(tabId, method, params)`（与 dialog 竞速：dialog 打开时抛 `DialogOpenError`）；`settle(tabId,{timeoutMs,minMs})`（网络安静：Document/Stylesheet/Script/XHR/Fetch/Font 类型的在途请求清零且 4s 内无新事件；空白页自动 reload 一次）；`detachIdle`（标签页 60s 无工具调用 → `chrome.debugger.detach`；缓冲保留 10 分钟）；`onDetach` 清表。`src/input.ts`：`moveTo/clickAt/wheel/insertText/pressKeys`（照 MiniMax `input.js`）。`src/groups.ts`：存储键 `forebrainBrowser`；`resolveGroup({session,title})`（无则 `chrome.tabs.group` 于最后聚焦窗口，颜色轮转，标题来自 `title` || sessionTitle || "Forebrain"）；`createTab/adoptTab/touchTab/finishGroup/listGroups/groupsOfSession/markHandover/clearHandover/canSwitchTabs/restoreUserTab`；接管判定（live title ≠ 记录 title → 不是我们的，永不关闭）；`reapIdle`（1 分钟 alarm，`idleMinutes` 默认 30，`kept` 与 handover 中的不回收）；`watchNewTabs(sourceTabId, fn, guard)`（新标签页并入组、`snapBack` 切回用户原标签页）、`describeDownloads`（`chrome.downloads`，按页面 origin 过滤）。`src/badge.ts`：`setLinkState/setAttention/render`（OFF 灰 / ON 绿 / 「登录」橙）。`src/queue.ts`：每标签页串行 + 全局 ≤4 并行。

**Verify**：`npm run typecheck` exit 0；`npm test` 含 `TestGroupTitleRank`（default < session < task）、`TestTakeoverByRename`、`TestBadgeStates`（三态文案/颜色）、`TestQueueSerializesPerTab`——这些通过把 `chrome.*` 调用收口到 `groups.ts`/`queue.ts` 顶部的可注入 `api` 对象（默认真实 `chrome`，测试传假对象）实现。

### Step 4: 页面助手与后台连接

`src/page.ts`（自包含；见架构定稿）。`src/background.ts`：`connect()`（`connectNative(HostName)`；`onMessage`：`hello_ack` → `setLinkState(true)`（host 只转发每个 hello 周期的第一个；评审修正 m2：547 的 `bye` 是 host→harness 方向，Chrome 侧永远收不到，不要为它写分支）；`request` → `dispatch`；`onDisconnect` → `setLinkState(false)`、1.5s 后重连）；`chrome.alarms.create('keepalive',{periodInMinutes:0.5})`（无 port 则 `connect`）与 `reaper`；`onInstalled`（reason install → `chrome.tabs.create({url: chrome.runtime.getURL('howto.html')})`）；`onStartup`（`forgetGroupsAfterRestart`）；`dispatch(req)`：`status` 直答；**`tab_open`/`clear_site_data`/`done` 直接调 `TOOLS[tool]`（不经 `tabOf`、不进标签页队列——评审四轮 N3：会话首个 `tab_open` 时还没有标签页，走 `tabOf` 会 `TAB_NOT_FOUND`）**；其余 → `tabOf(args)`（`tabId` 或 session 组内活动标签页）→ `checkPolicy` → `runInTabQueue(tabId, …)` → `TOOLS[tool]`；异常 → `{code,message,hint}`；连接时先发 `hello{protocol:1, extension:{version, chrome: navigator.userAgent, profile: <storage 里的 profileLabel，默认 "default">, id: chrome.runtime.id}}`。

**Verify**：`npm run typecheck && npm test` 通过；Chrome 手动冒烟（执行器本机）：Load unpacked 后 `chrome://extensions` 的 Service Worker 控制台无报错；popup 显示「未连接（等待 forebrain 进程）」；起一个 `build/bin/forebrain` 进程（任意 TUI）后 5s 内 popup 变 ON、`forebrain browser status` 能看到（此时 `status`/`tabs` 已可用，其余工具在 Step 5/6 后）。

### Step 5: 读工具

`src/tools_read.ts`：`status/tabs/tab_info/snapshot/locate/read_text/screenshot/wait_for/console_logs/network_log/page_health` 按目录表实现（两遍注入：`candidates()` → 扩展过滤可见/interactive、按 DOM 顺序截断到 maxChars、`assign` → 文本行）。

**Verify**：真机（执行器本机 Chrome）——用 Step 4 的 live 冒烟方式起 TUI，手动在 Chrome 打开 `https://example.com`，对话里「列出浏览器标签页」「对 example.com 做 snapshot」「read_text」「screenshot」：四步均返回预期文本/图片（截图经 `capture` 工具留证到 `/private/tmp/plan550/step5-*.png`）。

### Step 6: 写工具 + handover

`src/tools_act.ts`：`tab_open/tab_activate/tab_close/tab_adopt/navigate/click/hover/type/fill_form/press_key/scroll/upload/dialog/handover/done/clear_site_data/evaluate`。要点：`navigate` 的受保护页回退；`click` 的遮盖检测/`reveal`/`force`；新标签页并入组与 `snapBack`；下载回报；`type/fill_form` 的值核对；`press_key` 的编辑命令；`handover` 的前台切换、badge、通知、等待；`evaluate` 分页。所有改动类工具（含 `evaluate`）在**目标 host 解析之后**（按策略段 ①–④ 的规则取比较对象，不是「tabOf 之后」）校验 `approvedHost`。

**Verify**：live Go 测试（Step 8）全绿；真机场景（执行器本机）：① example.com 链接点击 → URL 变化；② 本地测试页（`python3 -m http.server` 下的表单）填表核对；③ `https://github.com/login` 触发 NEEDS_HUMAN → `handover` 切前台＋badge「登录」。

### Step 7: popup、howto、打包

`popup.ts`（状态区：host 连接/harness pid·surface·version/扩展版本；开关 `enabled`；`blockedHosts` 文本域；`profileLabel` 输入——评审二轮 N10：每个 Chrome profile 的扩展默认都报 `default`，两个 profile 同时连接时无法区分、>1 即 NOT_CONNECTED，用户在这里给每个 profile 起标签，hello 带 `extension.profile`，改标签后重连；「打开 howto」）；`scripts/smoke.mjs`（构建产物自检：`dist/background.js` 不含 `process.`；manifest 合法且 `permissions` 恰 9 项、`key` 与 547 公钥相同；`dist/page.js` 无 `import`/`require(`；host 中继已由 547 的 `host_test.go` 覆盖，这里不重复）。`Makefile` 加 `chrome:` target；`npm/scripts/build-platform-packages.sh` 在 `install-assets.sh` 后复制 `editors/chrome/dist` → `$pkg_dir/vendor/$triple/bin/browser-extension/`（先 `make chrome` 一次，平台无关）；`.gitignore` 加 `editors/chrome/dist-test/`；`editors/chrome/README.md`（安装、隐私：扩展能做什么/不能做什么、总开关、blockedHosts）；根 `README.md` 小节。

**Verify**：`make chrome` exit 0；`FOREBRAIN_BUILD_TARGETS="$(go env GOOS)/$(go env GOARCH)" npm/scripts/build-platform-packages.sh` 后 `ls npm/dist/*/vendor/*/bin/browser-extension/manifest.json` 存在；`node scripts/smoke.mjs` exit 0。

### Step 8: live Go 测试（真机闭环）

`pkg/browser/service_test.go` 加 `TestLiveExtension`（`FOREBRAIN_BROWSER_LIVE` 未设则 `t.Skip`）：`httptest.NewServer` 提供一页 HTML（标题 `Forebrain live`、`<a id=next href=/next>Next page</a>`、`<input id=name placeholder="Your name">`、`<button id=go>Go</button>`）；`browser.Start(Options{Home: home.Root() 的真实 home（评审修正 B1：**不能**用临时 home——Chrome 拉起的 host 只认安装器写的 home 标记；测试在该 home 的 `run/browser/` 下只写自己 pid 命名的记录与 socket，`Close` 删除）, Surface: "test", Version: "test"})` → 等 `hello` ≤10s（扩展已 Load unpacked、Chrome 在跑；超时 `t.Fatalf` 并打印排查步骤：popup 是否 ON、`forebrain browser status`、`chrome://extensions` 的 SW 控制台——live 测试是 Done 判据，不许 Skip 掩盖） → `Call(status)` → `tab_open{url: srv.URL, title:"live"}` → `snapshot`（文本含 `[e` 与 `link "Next page"`）→ `type{ref: <输入框 ref>, text:"forebrain"}`（返回含 `value="forebrain"`）→ `click{ref: <Next page ref>}`（返回含 `Navigated → …/next`）→ `read_text`（含 `Next`）→ `screenshot`（image 非空、jpeg）→ `done{keep:false}` → `tabs` 中无该页。评审二轮 F：`browser.Start` 的 `Home` 是显式参数，**不要**给 `pkg/browser` 加 `pkg/peer` 式的 `testing.Testing()` 守卫（`peer.Enabled()` 在测试二进制里默认关闭），live 测试只靠 `FOREBRAIN_BROWSER_LIVE` 开关。

**Verify**：上表「真机 Go 测试」命令 → `--- PASS: TestLiveExtension`。

### Step 9: 卡片事实与 body 开关（Go；标题不动）

`pkg/tool/card_facts.go`：`browser` → 事实「Action: snapshot」「Tab: N」；`browser_act` → 「Action: click」「Target: e12 / (x,y)」「Site: https://…」；`browser_evaluate` → 「Expression: <前 80 字>」；`pkg/cardview/render.go:121`（body 开关，不是标题）加三个名字；标题动词由 547 的 `headerStateAction` 三短语承担（Read / Act in / Evaluate in the browser…），本步**不改标题**（评审三轮：把动词细化为名词 `Browser` 是回退）。只改既有文件（`pkg/tool` 文件数封顶 37）。

**Verify**：`go test ./pkg/tool ./pkg/cardview -run 'Browser|Card|Header' -count=1` → ok（新增 golden）。

### Step 10: web 表面（审批文案 + 设置字段）

`frontend/src/locales/index.ts`（中英）：`chat.browserActQuestion`「让 agent 在你的浏览器里执行这一步？」/ "Let the agent do this in your browser?"、`chat.browserActRemember`「不再询问 {host}」（评审修正 M5/B2：这个工具族唯一可记忆形式是 `accept_and_remember` → local settings，持久；没有「本会话」选项）、`chat.browserEvaluateQuestion`「在页面里运行这段 JavaScript？」；`settings.field.agents.defaults.browser.enabled/approval/profile/blocked_hosts/allow_evaluate`。`usePendingActions.ts`：`browser_act`/`browser_evaluate` 的动作卡读 `url`/`action`/`expression`，记忆按钮沿用 `domain:` 前缀规则（与 webFetch 同路）。VS Code（评审修正 M6）：547 已在 `editors/vscode/src/approvalText.ts` + `l10n/bundle.l10n.zh-cn.json` 加最小表项，本步补完整文案（问题/同意/不再询问 <host>/拒绝）并在 `editors/vscode/src/approvalText.test.ts` 断言。`SettingsWebToolsTab.vue` 只有一行 `<SettingsTabForm :tab :form>`（评审二轮 N7）：字段来自 Go 注册表 `pkg/gateway/api_extra_settings.go:1152 settingsFieldList`（GET/PATCH 经 `:1365 settingsFieldFor` 解析，未注册即不可读写；先例 `:1199` `agents.defaults.web_fetch.allow_private_ip`）与 `frontend/src/lib/settingsSchema.ts` 的 `SETTINGS_FORMS`（先例 `WF` 常量 `:142`）——五个路径（`enabled`/`allow_evaluate` bool 默认 true、`approval` text 默认 "ask"、`profile` text、`blocked_hosts` strings）加进两处、分组「浏览器」、`approval` 渲染为 ask/never 下拉；测试照 `SettingsWebToolsTab.test.ts` 既有用例 + `pkg/gateway/api_extra_settings_test.go` 的注册表用例。`make ui` 再生 `pkg/gateway/dist`。**注意**：并行会话正在改 `frontend/src/locales/index.ts`——编辑前 `peer_send` 协调，只追加键。

**Verify**：`cd frontend && pnpm typecheck && pnpm exec vitest run src/components/settings/SettingsWebToolsTab.test.ts src/composables/usePendingActions.test.ts` → 通过；`pnpm build` exit 0。

### Step 11: 端到端验收（owner 真机，证据留档）

1. `make chrome && CGO_ENABLED=1 go build -tags fts5 -o ./build/bin/forebrain ./cmd/forebrain && ./build/bin/forebrain browser install --from editors/chrome/dist`（开发路径；553 合入后同一命令为 `--unpacked editors/chrome/dist`，默认模式改为商店分发）；Chrome `chrome://extensions` Load unpacked `<home>/browser-extension`，ID 必须 `offdaengnilonmdlhojbjjcbnkgigaji`。
2. TUI 场景 A（example.com 全闭环，含审批记忆）：对话「用浏览器打开 https://example.com，截图给我，点 More information…，读页面文字，最后 done」→ 期望：navigate 审批卡（Site: https://example.com）→ 批准并选「不再询问 example.com」（`accept_and_remember`，评审修正 B2：依赖 547 评审修正 B1/M5 已落地——click 的审批 payload 带 `url`、有记忆选项）→ 后续 click 不再问（审批卡不再出现） → 截图以图片出现在 TUI → `done` 关组。证据：`capture` 工具对 TUI/浏览器截图 ≥3 张 + 对话 transcript。
3. 场景 B（登录墙 handover）：对话「打开 https://github.com/login 并登录」→ 期望 `NEEDS_HUMAN` 文本、`handover` 把标签页切到前台、badge「登录」、模型停下并在对话里说明；用户在浏览器完成/或直接回复「已完成」→ 模型 snapshot 确认后继续。
4. 场景 C（两会话两组）：两个 TUI 同时开任务 → 两个标签页组、标题不同、互不串台；其中一个 `done` 不影响另一个。
5. 场景 D（VS Code webview 面板）：在 VS Code 扩展里重复场景 A（证明 app-server 表面也启动了桥接）。
6. `forebrain browser status` 输出留档。

**Verify**：四个场景的截图与 transcript 存于 `/private/tmp/plan550/`，路径写进计划 Implementation Status；场景 A/D 全部达成，B/C 行为符合期望。

## Test plan

- 扩展单测（`node --test`）：`protocol_test.ts`、`policy_test.ts`、`keys_test.ts`、`refs_test.ts`、`format_test.ts`、`groups_test.ts`（假 `chrome` 对象）、`badge_test.ts`、`queue_test.ts`。
- Go：`TestLiveExtension`（env 守卫）、卡片 golden。
- 前端：`SettingsWebToolsTab.test.ts`（新字段渲染/保存）、`usePendingActions.test.ts`（browser_act 文案与记忆规则）。
- 手动真机：Step 11 四场景。

## Done criteria

- [ ] `cd editors/chrome && npm run typecheck && npm test` 全绿；`make chrome` exit 0；`dist/manifest.json` 的 `key` 与 547 文首公钥逐字相同，`permissions` 恰为上文 9 项
- [ ] `FOREBRAIN_BROWSER_LIVE=1 … go test ./pkg/browser -run TestLiveExtension` → PASS（证据 `-v` 输出留档）
- [ ] `gofmt -l cmd pkg plugins` 空；`go vet -tags fts5 ./...` exit 0；`go test -tags fts5 ./pkg/tool ./pkg/cardview ./pkg/browser -count=1` 全 ok
- [ ] `cd frontend && pnpm typecheck` exit 0；两个 vitest 文件通过；`pkg/gateway/dist` 已再生并提交
- [ ] `npm/scripts/build-platform-packages.sh`（本机三元组）产物含 `browser-extension/manifest.json`
- [ ] Step 11 场景 A–D 证据留档；`forebrain browser status` 输出留档
- [ ] `git status --porcelain` 只含 in-scope 文件
- [ ] `plans/README.md` 550 状态行更新

## STOP conditions

- 547 未合入 dev，或其协议/工具目录与本计划表不一致（以 547 代码为准改本计划，不改 547 语义）；547 合入的版本缺少其评审修正 B1（`approvalFreeTools`/`toolOwnsApprovalProtocol`/`BuildApprovalDecisionOptions` 三处登记）、M5、M9、M10（漂移检查第三条 grep 为空）。
- Load unpacked 后扩展 ID 不是 `offdaengnilonmdlhojbjjcbnkgigaji`（manifest `key` 被改动或换行/空格混入）。
- `chrome.debugger` 附着后在后台标签页上 `Page.captureScreenshot`/`Input.*` 不生效（与本机 MiniMax 扩展对照：它在同机同 Chrome 上可用，说明不是浏览器限制）。
- 任一步验证两次失败；需要改 out-of-scope 文件；并行会话正在改 `frontend/src/locales/index.ts` 且协调后仍要求回避。

## Maintenance notes

- **v2：跨源 OOPIF 内元素寻址**——`snapshot` 对每个 frame 的候选用 `allFrames:true` 收集（已能做），点击坐标由 `Page.getFrameOwner(frameId)`→`DOM.getBoxModel` 逐级累加 iframe 偏移；嵌套 OOPIF 的 owner 节点在父 OOPIF 里，主 session 不可达，需 `Target.setAutoAttach`（`chrome.debugger` 不支持子 session），所以 v2 顶部跨源帧可控、嵌套帧仍只列出。
- **已知残余（评审四轮备注）**：`navigate{back|forward}` 的 approvedHost 比对的是导航**前**的 `host(tab.url)`，历史目标页可能是另一个 host；扩展执行前用 `Page.getNavigationHistory` 的目标项 URL 再比对一次即可封口，本期不做（登录站点间的来回是主要场景，审批卡显示的是当前页）。
- **评审重点**：① 后台标签页不切走用户当前标签页（`snapBack`）；② `approvedHost` 校验在每个改动工具（含 `evaluate`）前执行；③ `settle` 不会无限等（在途 4s 过期 + 总超时）；④ 空闲 detach 让「开始调试此浏览器」信息条在任务结束后消失；⑤ `blockedHosts` 与受保护页两道闸都在 `dispatch` 入口；⑥ `page.js` 自包含（无 import）且只在隔离世界运行。
- **刻意不做**：Chrome Web Store 上架——**owner 裁决「必须上架」，由 [553](553-browser-web-store.md) 承担**（CRX 打包、商店素材、隐私政策、安装器商店模式）；本计划的 Load unpacked 验收是**开发路径**，与商店副本共用同一 ID（manifest `key`；553 Step 0 若探明商店分配了别的 ID，则回填商店公钥），`public/manifest.json` 不得含 `update_url`（商店安装由 Chrome 注入）；商店要求的 `description`（≤132）、`_locales/{en,zh_CN}`、`default_locale` 由 553 补齐（550 的 manifest 只需可开发加载）；常驻 content script；扩展内 agent 循环（永远在 harness）。**2026-12-21 更新**：owner 改裁决不上架商店，[553](553-browser-web-store.md) 转 REJECTED；分发＝npm 平台包随带 `browser-extension/` ＋ `forebrain browser install`（见 README 顶部裁决条），扩展 ID 保持钉死值。

## 评审记录（独立 plan 评审子代理零上下文冷读；文件头的 Review rounds 由写入钩子维护，只记官方 `/review-plan` 门的轮次，这里是实际记录）

- **一轮** → NEEDS-REWORK：B1 live 测试不能用临时 home（host 按安装器的 home 标记解析）；B2 场景 A 依赖 547 的审批修正；M1 测试包须 esm；M2 加 `@types/chrome`；M3 信封字段；M4 参数名/`urlContains`；M5 `evaluate` 也校验 approvedHost；M6 VS Code 审批文案；m1–m6 行号/措辞。全部折入。
- **二轮** → NEEDS-REWORK：N2 `bye` 方向（host→harness，Chrome 侧无分支）；N7 web 设置字段来自 `pkg/gateway/api_extra_settings.go settingsFieldList` 与 `settingsSchema.ts`；N8 approvedHost 规则（navigate/tab_open 用目标 URL host）；N9 tsconfig `types` 加 node；N10 popup `profileLabel`、可选参数豁免、navigate 回退消歧、重复「期望」行。全部折入。
- **三轮** → NEEDS-REWORK：MAJOR-2 approvedHost 对 `back|forward|reload` 与 `clear_site_data` 的比较对象；MAJOR-3 `globals.d.ts` 不得重声明 `self`；MINOR：build.mjs platform、`limit?`、Step 9 不动标题、引用。全部折入。
- **四轮** → NEEDS-REWORK（仅三条文本）：漂移检查第三条 grep 必为空（改为 Done 判据的 grep）、漂移检查第一条必非空（基线重钉为 547 合入提交）、Step 4/6 的 `tabOf` 措辞（`tab_open`/`clear_site_data`/`done` 不经 `tabOf`）。**三条已全部折入，未再送审**——派发前按四轮清单复核这三处即可。

## Implementation Status

- **Verdict**: APPROVE（tech lead 亲跑复核；0 修订轮）
- **Worktree / branch**: `.worktrees/exec-550-browser-extension` / `exec-550-browser-extension`
- **Base commit**: `fc0c98fa`（547 合入）；合并前 rebase 到 `e333a4c8`（并行会话的 composer 提交；`locales/index.ts` 无冲突）
- **Executor commits**: 10 笔（原基线 `14c38be3`…`4415e0dc`），rebase 后 tip `a5512d55`；61 文件 +7512/−6；DCO
- **Merge**: 已按 owner 常设规则 ff-only 合入 dev `e333a4c8..a5512d55`（未 push）；worktree 与分支 `exec-550-browser-extension` 已删除
- **Tasks**: Steps 1–10 完成；Step 11 完成——`forebrain browser install --from editors/chrome/dist`（真实 home）、经 macOS UI 自动化在 owner 的 Chrome 159 `Load unpacked`（ID `offdaengnilonmdlhojbjjcbnkgigaji`）、howto 页打开；随后 owner 追加「tui端也必须支持 computer use 和 chrome 插件，必须真机验证」→ TUI 闭环真机走查与 555 修复见下；场景 A 早先达成，B/C/D 2026-12-21 真机补验（D 经 app-server 通道，见下）。
- **Owner 中途裁决（直接改在 executor 对话里，已采纳）**: `4415e0dc` 把 `howto.html` 改为按 `navigator.language` 只显示一种语言（`src/howto.ts` → `dist/howto.js`，MV3 CSP 禁内联脚本）、按产品自有 token 重设计、加实时「已连上 forebrain」状态条；文案去掉破折号/排比/翻译腔并修正「popup 会变绿」的错句。
- **Deviations**（均已说明并接受）:
  - Scope 外 8 行×2：`frontend/src/lib/testdata/config-db-settings-preview.html` 与 `plans/WEB_REDESIGN_AND_GATEWAY_ACCESS/config-db-settings-preview.html` 保持逐字一致（`settingsSchema.test.ts` 比较两份孪生）
  - 计划外两笔 commit：Step 8 live 测试单独一笔；`fix(chrome): a click that navigated says so`（首轮 live 暴露 click 结果需带 `Navigated → …/next`）
  - `pkg/tool/testdata/card_facts_corpus.json` 按 golden 再生（+4 例）；`settings.addHost` locale 键
  - `npm/scripts/build-platform-packages.sh` 产物路径是 scoped 包名：`npm/dist/@forebrain-harness/forebrain-darwin-arm64/vendor/aarch64-apple-darwin/bin/browser-extension/manifest.json`（计划的 glob 只匹配非 scoped）
  - 该打包脚本会把 VSIX 装进 VS Code（既有行为，非本计划引入）
  - `pnpm typecheck` 在本基线通过（547 报告过的 TS7006 未复现）
- **Verification run by tech lead (in worktree)**:
  - Scope: `git diff --stat fc0c98fa..HEAD` = 61 文件（`editors/chrome/**` 新建 + Scope 所列非 chrome 文件），worktree `git status --porcelain` 空；diff 审阅，新测试断言有效。
  - `editors/chrome`: `npm run typecheck` ok；`npm test` → 19 pass / 0 fail；`node build.mjs` + `node scripts/smoke.mjs` ok；manifest `key` 长度 392、`permissions` 9。
  - Go: `gofmt -l cmd pkg plugins` 空；`CGO_ENABLED=1 go test -tags fts5 ./pkg/tool ./pkg/cardview ./pkg/browser -count=1` → 全 ok（26.7s / 0.44s / 1.64s）。
  - 真机 live：`FOREBRAIN_BROWSER_LIVE=1 CGO_ENABLED=1 go test -tags fts5 ./pkg/browser -run TestLiveExtension -count=1 -v`（不设 FOREBRAIN_HOME）→ `--- PASS: TestLiveExtension (1.97s)`（owner 真实 Chrome 159 + 已加载扩展；status/tab_open/snapshot/type 回读/click 导航/read_text/JPEG 截图/done 关组）。
  - 前端：`pnpm typecheck` ok；`pnpm exec vitest run src/components/settings/SettingsWebToolsTab.test.ts src/composables/usePendingActions.test.ts src/lib/approvalGates.test.ts src/lib/settingsSchema.test.ts` → 4 files / 45 passed；`pnpm build` ok。
  - `cd editors/vscode && npm run typecheck && npm test` → typecheck ok；180 pass / 1 skipped / 0 fail。
  - `CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -run Settings -count=1` → ok；打包产物存在且 manifest version 0.1.0 / 9 permissions / 钉死 key 前缀。
- **TUI 真机走查（owner 2026-12-21 要求，dev `6f947032`，run-forebrain driver + 真 Chrome 159；细节与修复见 [555](555-tui-browser-approval-card.md)）**:
  - 环境：`driver.sh tool` 脚本工具调用（隔离 home），`~/.forebrain/browser-extension/bin/forebrain-browser-home` 临时指向隔离 home（走查后已还原 `/Users/doudou/.forebrain` + 重启 host）；隔离 home 的模型行 `cap_images=1` 用于接收截图。
  - PASS：`browser_act tab_open` 弹审批卡并给「不再询问 `example.com`」选项 → 记住后同站 `click` 不再问；`browser_evaluate` 每次问且只有 accept/cancel；只读 `snapshot`/`read_text`/`tabs` 从不问；工具卡显示 `Action:`/`Site:`；截图以 `▤ browser-….jpeg 2560×1266 108.9 KB click to open` 出现在 TUI；`done` 关组；HOST_CHANGED 重放保护生效；evaluate 结果回填。
  - 发现 3 处 TUI 呈现缺陷（标题回退 `Allow this call?`、主区缺 Action/Site、记住确认行说 fetch）→ 立 [555](555-tui-browser-approval-card.md)，已修（`6f947032`）并真机复验通过：标题 `Let the agent do this in your browser?` / `Run this JavaScript in the page?`、主区 `Action: tab_open` + `Site: https://example.com`、确认行 `always act on example.com`。
  - 既有观察（不属本计划）：resumed 会话在 turn 结束后重放 transcript 不显示工具卡（shell 工具同样复现）；未修。
- **Step 11 场景 B/C/D 真机补验（2026-12-21，dev `e9a0b735`；证据目录 `/private/tmp/plan550/`）**:
  - **B 登录墙 handover**：owner Chrome 的 github.com/login 已登录（重定向 dashboard，且 github 需代理）→ 另用本地夹具登录页 `http://127.0.0.1:8899/`（密码框＋Sign in 按钮）走完整闭环：`snapshot` 报 `NEEDS_HUMAN … sign-in form (password field)`；`browser_act handover` 返回 NEEDS_HUMAN、标签页切前台、badge「登录」；owner 回「已完成」后再 `snapshot` 正常、回合收尾。github 侧 handover 同样切前台＋badge（组「登录 GitHub」）。证据：`b-1-approval.txt`、`b-2-results.txt`、`b-3-chrome-after-handover.png`、`b-4-local-approval.txt`、`b-5-local-results.txt`、`b-6-chrome-local-login.png`、`b-transcript.txt`。偏差：github 首次 `tab_open` settle 43s 超时（页面长期不安静），本地夹具无此问题。
  - **C 双 TUI 会话双分组**：run-forebrain driver 起两个 tmux 会话（fb-c1/fb-c2，共享同一隔离 home，PORT 8761），各自 `tab_open example.com`（组 Plan550-C1/C2，各弹审批并批准）；`tabs` 同时列两组；会话 1 `done` → 「Closed 1 tab(s) in 1 group(s): Plan550-C1.」，会话 2 的组与后续 `tabs` 调用不受影响。证据：`c-1-s1-approval.txt`、`c-2-s2-approval.txt`、`c-3-s1-done.txt`、`c-4-s2-tabs.txt`、`c-5-chrome-two-groups-after-done.png`。
  - **D app-server 表面（VS Code 扩展所 spawn 的同一进程）**：GUI webview 自动化在共享屏幕上有误操作风险，改为直接驱动 `forebrain app-server` 的 stdio LSP JSON-RPC 通道（webview 是其薄客户端）：隔离 home `/private/tmp/fb-plan550d/home`、fake provider 8762、Python 客户端建会话/bind_session/start_run、经 HTTP `/api/actions/{id}/approve` 批准。回合 1：`tab_open`（审批）→ `screenshot`（JPEG 2560×1266 回传模型）→ `snapshot` → `click e1`（审批，导航 iana，Chrome 实证）→ `read_text` → run_completed；回合 2（同会话、新 app-server 进程）：`done` → 「Closed 2 tab(s) in 1 group(s): Plan550-D.」（2＝同名组跨两次 run 累积的标签页，一并关闭；Chrome 无残留）。证据：`d-1-run-output.txt`、`d-2-screenshot-tool.jpeg`、`d-3-chrome-group-open.png`、`d-4-done-output.txt`、`d-frames-turn1.jsonl`、`d-frames-turn2.jsonl`。偏差：①首跑 screenshot 因隔离 home 模型行 `cap_images=0` 报「does not accept image input」（`d-frames-capfail.jsonl`），置 1 后通过——与 TUI 走查同一配方；②`read_text` 与 click 导航竞态，读到尚未跳转的 example.com（导航随后完成，Chrome 实证）；③D 未在实际 webview GUI 里重复（owner 可随时在 VS Code 面板复跑同一流程）。
  - **`forebrain browser status` 留档**：`status-after-restore.txt`（真实 home；环境恢复后 host 由 Chrome 重新拉起，bridge `listening=true`、扩展 0.1.0 connected，Chrome 159）。
  - 环境已恢复：home marker 还原 `/Users/doudou/.forebrain`、host 重启、8762 provider 与 8899 httpd 已停、B/C/D 测试标签页全部关闭。
