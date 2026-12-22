# Plan 553: 浏览器扩展上架 Chrome Web Store——商店身份、分发安装流程、商店素材与隐私政策

- **Generated and delivered by**: qoqo/DeepSeek-Flash@max
- **Review rounds**: 0
- **Last review conclusion**: none

## Status

**REJECTED**（2026-12-21 owner 裁决：不上架 Chrome Web Store，改走「npm 包随带扩展 + 一条 `forebrain browser install`」本地安装路径——见文末 Implementation Status「Owner ruling」。以下是原计划内容：TODO（P1 / M / HIGH——公开发布路径、涉及外部账号与商店审核；基线 `dev` `d8692ccb`；**依赖 [547](547-browser-bridge-core.md)（安装器）与 [550](550-browser-chrome-extension.md)（扩展本体）**；`<550-merge>` 指 550 系列合入 dev 的最后一个提交（ff-only 合并没有合并提交）。来源：owner 2026-12-20 裁决「扩展必须上架 Chrome Web Store」））

**漂移检查（任何一步之前）**：

```bash
git diff --stat <550-merge> -- pkg/browser/install.go pkg/browser/install_test.go pkg/browser/service.go pkg/browser/service_test.go cmd/forebrain/browser.go cmd/forebrain/browser_test.go editors/chrome/public/manifest.json editors/chrome/build.mjs editors/chrome/package.json editors/chrome/scripts/smoke.mjs editors/chrome/README.md Makefile .gitignore docs/maintainers/RELEASING.md
# 嵌套仓库不在 worktree 里（.gitignore:71 忽略 /forebrain-harness.github.io/）：文档站的步骤在主检出的克隆里按绝对路径做
git -C "$ROOT/forebrain-harness.github.io" status --porcelain -- docs/privacy docs/zh/privacy docs/.vitepress/config.mjs   # 只看本计划要动的路径（评审二轮 R3/R4）
```

期望：两条都为空（内容一致；行号漂移不算）。`$ROOT` 是主检出路径 `/Users/doudou/workspace/unionj-cloud/forebrain-harness`。

## Why

owner 裁决：**扩展必须上架 Chrome Web Store**。这改变三件事：

1. **分发**：用户不再手动 Load unpacked，而是在商店点「Add to Chrome」；`forebrain browser install` 不再复制扩展目录，而是①写 native host manifest（不变，`allowed_origins` 用商店 ID）、②登记「外部扩展」让 Chrome 下次启动时弹安装提示（Windows 注册表 `HKCU`、macOS 用户级 External Extensions 目录——两者都是官方支持的商店扩展外装方式，评审一轮已对照官方页与 Chromium 源码核实）、③打开商店详情页一键安装。未打包目录（Load unpacked）只剩**开发路径**。
2. **身份由商店决定**（评审一轮 M3 的关键修正）：官方文档只记载「上传 **ZIP** → 商店生成密钥 → Package 页可查看公钥 → 把公钥贴进 manifest `key` 使开发副本同 ID」；「上传自带私钥打包的 CRX 保持 ID」在现行文档里**不存在**（旧页 404），Chrome 还拒绝 PKCS#1 私钥（owner 的 `.pem` 正是 LibreSSL 生成的 PKCS#1）。所以默认方案是**商店拥有密钥**：owner 先上传草稿 ZIP 看商店分配的 Item ID；若与 547 钉的 `offdaengnilonmdlhojbjjcbnkgigaji` 不同（几乎必然），就把商店的公钥/ID **回填进 547 的常量与 manifest `key`**（553 在 547/550 合入后执行，届时是代码改动：五处位置见 Step 0.2），`allowed_origins`、`StoreURL`、外部登记全部跟着走。owner 自带密钥的 CRX 路线降为可选（Step 0.3 + Step 2 的 `pack.sh --crx`），需要把 `.pem` 转成 PKCS#8。
3. **合规**：商店审核要求最小权限声明与逐项理由、隐私实践申报（本扩展处理网页内容/浏览活动 → 必须有**已上线**的隐私政策 URL；「Remote code: No」与 Limited Use 声明）、商店素材（图标 128、截图 1280×800、描述 ≤132、名称 ≤75、`_locales` 决定可填的语言）。先例只到这一步：MiniMax Code 扩展是商店分发的且带 `debugger`+`nativeMessaging`，但它的 manifest **没有** `<all_urls>`/`scripting`/`notifications`——我们这套权限的审核只会更久（官方：几天到几周，宽泛主机权限更久）。

## Current state

- 547 已定的安装器（以合入代码为准）：`pkg/browser/install.go` `Install(InstallOptions{Home, Exe, From, Browsers, NoOpen})`——复制扩展目录到 `<home>/browser-extension/`、建 host link `bin/forebrain-browser-host`、写 home 标记、写各浏览器用户级 native host manifest（`allowed_origins: ["chrome-extension://<ExtensionID>/"]`，`ExtensionID(manifestKey)` 从公钥推 ID，测试向量钉死 `offdaengnilonmdlhojbjjcbnkgigaji`）、`Status`/`Uninstall`；CLI `forebrain browser install [--from DIR] [--home DIR] [--browsers …] [--no-open] | status | uninstall [--purge]`（`root_test.go:20` 只钉顶层命令名，`browser` 的子命令不钉）。`pkg/browser/service.go` 的 NOT_CONNECTED 固定文案（golden 钉死）写的是「load `<home>/browser-extension` in chrome://extensions (Developer mode → Load unpacked)」——商店模式下这个目录不存在，文案必须改成模式中立（评审一轮 M9）。
- 550 已定的扩展（以合入代码为准）：`editors/chrome/`（TS + esbuild，`make chrome` → `dist/`），`public/manifest.json`：`name` "Forebrain Browser"、`version` "0.1.0"、`minimum_chrome_version` "120"、`key`（547 文首公钥单行）、`permissions` 9 项（`nativeMessaging,debugger,tabs,tabGroups,storage,alarms,downloads,notifications,scripting`）、`host_permissions: ["<all_urls>"]`——**缺 `description`**（CWS 要求 ≤132 字符；评审一轮 M7），**没有 `_locales`**（商店语言只能选扩展 `_locales` 里有的；评审一轮 M8）；不得含 `update_url`（商店安装由 Chrome 注入）。
- 官方规则（评审一轮经本机代理逐页核实，执行时仍以页面为准）：
  - 上传 ZIP：`https://developer.chrome.com/docs/webstore/prepare`、`/docs/webstore/publish`；manifest `key` 的官方说明 `https://developer.chrome.com/docs/extensions/reference/manifest/key`（「上传后在 Package 页查看公钥，贴进 manifest `key` 以保持开发副本同 ID」）；`name` ≤75、`description` ≤132。
  - 外部扩展：`https://developer.chrome.com/docs/extensions/how-to/distribute/install-extensions`——macOS 用户级目录 `~/Library/Application Support/Google/Chrome/External Extensions/<id>.json`（官方页明文；Chromium `external_provider_impl.cc` 的 `DIR_USER_EXTERNAL_EXTENSIONS`，本机该目录已存在且可写）与系统级 `/Library/Application Support/Google/Chrome/External Extensions/`；Windows 注册表 `HKCU\Software\Google\Chrome\Extensions\<id>` 下**名为 `update_url` 的 REG_SZ 值**（不是默认值；`external_registry_loader_win.cc` 读 `L"update_url"`）；Linux `/opt/google/chrome/extensions/<id>.json`。JSON 内容 `{"external_update_url": "https://clients2.google.com/service/update2/crx"}`；macOS/Windows 外装只允许商店扩展，Chrome 会弹确认框。
  - 隐私与审核：`https://developer.chrome.com/docs/webstore/cws-dashboard-privacy`（数据用途申报、隐私政策 URL、Remote code 声明、Limited Use）；`https://developer.chrome.com/docs/webstore/program-policies/policies`（最小权限；「从远程源获取复杂命令的解释器」列为违规形态——`browser_evaluate`/`scripting` 必须在理由里预先说明「由用户本机 agent 经 DevTools 协议执行、不改扩展逻辑、无远程服务器」）；`https://developer.chrome.com/docs/webstore/review-process`（几天到几周，宽泛主机权限更久）；`https://developer.chrome.com/docs/webstore/images`（截图 1280×800 或 640×400 ≥1、图标 128×128、宣传图 440×280 可选）。
- 发布流程文档 `docs/maintainers/RELEASING.md`（章节 1–7）；打包先例 `scripts/build-vscode-release-ext.sh`（输出到 `editors/vscode/out/`）；`.gitignore:32` 的 `dist` 不锚定（已覆盖 `editors/chrome/dist/`）、`:90` 只有 `editors/vscode/out/`。
- 文档站 `forebrain-harness.github.io/`（嵌套 git 仓库，VitePress：构建脚本 **`npm run docs:build`**，`cleanUrls: true`（URL 不带 `.html`），侧栏是 `docs/.vitepress/config.mjs` 的两个数组 `sidebar`（`:4`）与 `zhSidebar`（`:50`），每项 `{ text, items: [{ text, link }] }`，分别挂到 `locales.root`/`locales.zh` 的 `themeConfig.sidebar`）；该仓库当前有他人在改其它文件，但 `docs/privacy`、`docs/zh/privacy`、`config.mjs` 干净。
- `golang.org/x/sys v0.49.0` 已在 `go.mod:44`（`windows/registry` 是它的包，不需要新依赖）。`go run ./cmd/forebrain` 需要 `CGO_ENABLED=1`（pdfium）。
- CRX3 事实（评审一轮用 Chrome 159 实打实核过）：`Cr24`、LE uint32 版本 3、LE uint32 头长度、protobuf 头 `sha256_with_rsa = 2`（tag `0x12`）→ `public_key = 1`（tag `0x0a`，SPKI DER）、256 字节签名、之后还有字段 10000；长度是 **varint**（本例 2 字节）。Chrome 159 `--pack-extension` 接受 manifest 里的 `key`；私钥必须是 PKCS#8 PEM（PKCS#1 报 `Input value for private key must be a valid format (PKCS#8-format PEM-encoded RSA key)`，exit 22）。

## Commands you will need

| Purpose | Command | Expected on success |
| --- | --- | --- |
| 构建扩展 | `make chrome` | `editors/chrome/dist/` 最新 |
| 打 ZIP（上传用） | `bash editors/chrome/scripts/pack.sh` | `editors/chrome/out/forebrain-browser-<version>.zip`（不含 `.pem`/`.crx`） |
| 可选：打 CRX | `FOREBRAIN_BROWSER_KEY=<PKCS#8 pem> bash editors/chrome/scripts/pack.sh --crx` | `editors/chrome/out/forebrain-browser-<version>.crx` |
| 验 CRX 的 ID | `CGO_ENABLED=1 go run ./cmd/forebrain browser extension-id <file.crx \| manifest.json>` | 商店 ID |
| 安装器/服务单测 | `CGO_ENABLED=1 go test -tags fts5 ./pkg/browser -run 'Install\|Status\|Uninstall\|ExtensionID\|CRX\|Service' -count=1` | `ok` |
| CLI 单测 | `CGO_ENABLED=1 go test ./cmd/forebrain -run 'Browser' -count=1` | `ok` |
| 文档站 | `cd forebrain-harness.github.io && npm run docs:build` | exit 0，隐私政策页生成 |

## Scope

**In scope**：

- `pkg/browser/install.go` + `install_test.go`（商店模式、外部扩展登记、`--unpacked` 开发路径、`StoreManifestKey`/`StoreID`）、`pkg/browser/install_windows.go`（注册表写入）+ `install_other.go`（`//go:build !windows` 空实现；两者不要求配套测试文件——仓库规则只要求测试文件有同名生产文件，先例 `pkg/state/diskspace_windows.go`）
- `pkg/browser/crx.go` + `crx_test.go`（新：CRX3 头解析→公钥→ID 校验）
- `pkg/browser/service.go` + `service_test.go`（NOT_CONNECTED 文案改为模式中立 + golden）
- `cmd/forebrain/browser.go` + `browser_test.go`（`install` 模式/旗标、`browser extension-id`；547 的 `TestBrowserInstallCreatesExpectedTree` 从 `--from` 迁到 `--unpacked`）
- `editors/chrome/public/manifest.json`（`__MSG_…__`、`default_locale`、商店公钥回填 `key`）、`editors/chrome/public/_locales/{en,zh_CN}/messages.json`（新）、`editors/chrome/build.mjs`（复制 `_locales` 到 dist）、`editors/chrome/scripts/pack.sh`（新）、`editors/chrome/scripts/smoke.mjs`（`key` 断言字面量回填）、`editors/chrome/README.md`（商店段落）、`Makefile`（`chrome-zip`/`chrome-crx` + `.PHONY`）、`.gitignore`（`editors/chrome/out/`、`*.crx`）
- 新建 `editors/chrome/store/`：`listing.en.md`、`listing.zh-CN.md`、`justifications.md`、`SUBMIT.md`、`screenshots/`（1280×800，中英各 ≥1）
- `forebrain-harness.github.io/docs/privacy/browser-extension.md` + `docs/zh/privacy/browser-extension.md` + `docs/.vitepress/config.mjs`（嵌套仓库，分支 `docs/browser-extension-privacy`，DCO 提交，推送由 owner）
- `docs/maintainers/RELEASING.md`（新节 + go-live checklist）
- `plans/547-browser-bridge-core.md`（仅「扩展 ID 钉死」段：公钥/ID 文本回填，评审三轮 F9）

**Out of scope**：

- Chrome Web Store 开发者账号注册、付费、上传、填表、提交审核、推送文档站——**owner 手工**（Step 6 清单）；计划只准备素材与步骤。
- 企业策略分发（`ExtensionInstallForcelist`）、Edge Add-ons（同一 ZIP 可复用，外装注册表键不同，另立计划）、Firefox。
- 扩展本体逻辑（550）、审批/配置语义（547）。

## Git workflow

- 分支 `exec-553-browser-web-store`，worktree `.worktrees/exec-553-browser-web-store`（从 `<550-merge>` 建）；嵌套的 `forebrain-harness.github.io` **只存在于主检出**（被 gitignore，worktree 里没有）：在 `$ROOT/forebrain-harness.github.io` 里 `git switch -c docs/browser-extension-privacy`（保留他人在工作树里的未提交改动——绝不 stash/checkout --），只 `git add` 本计划的三个路径并 `git commit -s`；推送与 Pages 部署由 owner 决定。
- 每步一个 commit，Conventional Commits + DCO：`feat(browser): store-mode installer with external-extension registration`、`feat(browser): crx verification and extension-id command`、`build(chrome): store zip and optional crx packaging`、`docs(store): listing, justifications, privacy policy and release notes`。
- 不 push、不合并；任何文件、日志、报告里都不得出现私钥内容。

## Steps

**执行顺序**（Step 3a 不碰 `key`，必须先于草稿上传；Step 1 的夹具依赖 Step 0.2 的结论）：**3a → 2（zip）→ 0.1/0.2 → 1 → 3b → 4 → 5 → 6 → 7 → 8**（0.3 仅自带密钥路线，在 0.1 之前或另建 item）。

### Step 0: 商店身份（owner 动手，决定后续一切）

**0.1 草稿上传**：owner 用项目专属 Google 账号注册开发者（`https://developer.chrome.com/docs/webstore/register`：一次性注册费、邮箱验证），Dashboard → New item → 上传 `dist/` 的 **ZIP**（先把 550 的 dist 按 Step 3a 补齐 `description`/`_locales` 后用 Step 2 的 `make chrome-zip` 打包）→ 不提交，记下 Dashboard 显示的 **Item ID**，并在 Package 页「View public key」复制公钥（base64 DER，单行）。

**0.2 判定**：若 Item ID 恰为 `offdaengnilonmdlhojbjjcbnkgigaji`（仅当商店接受了我们 manifest `key` 的身份）——无需回填；否则（预期）**商店拥有密钥**：
- 执行器把商店公钥回填到以下**全部**位置（评审二轮 R2；547 没有默认公钥常量，所以 553 在 Step 4 新增 `const StoreManifestKey`，它是唯一来源）：① `pkg/browser/install.go` 的 `StoreManifestKey`（新）；② `pkg/browser/install_test.go` 的 `TestExtensionIDMatchesPinnedKey` 向量改为「商店公钥 → 商店 ID」；③ `editors/chrome/public/manifest.json` 的 `key`；④ `editors/chrome/scripts/smoke.mjs` 里断言 `key` 的字面量（550 定义的冒烟脚本）；⑤ 547 文首「扩展 ID 钉死」段的公钥/ID 文本。`ExtensionID` 默认值、`allowed_origins`、`StoreURL`、外部登记全部从 ① 派生；
- 这意味着 `~/.forebrain/keys/forebrain-browser-extension.pem` 不再是发布身份（私钥由商店保管；owner 可删或留作纪念）。

**0.3 可选（仅 owner 坚持自带密钥时）**：把 `.pem` 转成 PKCS#8（`openssl pkcs8 -topk8 -nocrypt -in old.pem -out new.pem`，`chmod 600`），用 Step 2 的 `pack.sh --crx` 打 CRX **作为另一个新 item 上传**（评审二轮 R4：一个 item 的 ID 在创建时就定了，往 0.1 的 item 里传 CRX 只会得到「仍分配了别的 ID」的假阴性——要测 CRX 路线必须在 0.1 之前或另建 item）；若 Dashboard 拒绝 CRX 或新 item 仍是别的 ID → 回到 0.2，不得手工改 Dashboard 身份。

**Verify**：本步产出写进 Implementation Status：Item ID、公钥来源（商店 Package 页 / 自带）、是否回填。没有 0.2 的结论不得开始 Step 1/Step 3b/Step 4（Step 1 的夹具与 3b/4 的 Verify 都用 0.2 定下的公钥/ID）。STOP：上传被拒（带错误原文停下）；回填后 `CGO_ENABLED=1 go run ./cmd/forebrain browser extension-id editors/chrome/public/manifest.json` 推出的 ID ≠ Dashboard Item ID；`--crx` 路线的配对检查用 `openssl pkey -in k.pem -pubout -outform DER | shasum -a 256` 对比 manifest `key` 解码后的 DER（`openssl pkey -pubin` 单独不是完整配对检查）。

### Step 1: CRX 校验（`pkg/browser/crx.go`；可选路线与身份自检共用）

```go
// readCRX3Header 校验 magic "Cr24"、LE 版本 == 3、LE 头长度 ≤ 1 MiB；
// 在 protobuf 头里按 TLV 走（varint 长度），收集所有 sha256_with_rsa 证明（外层 tag 0x12）的 public_key（内层 tag 0x0a，SPKI DER）。
func readCRX3PublicKeys(crx []byte) ([][]byte, error)
// CRXExtensionIDs 返回 CRX 全部证明推出的 ID（按头内顺序）；VerifyCRX 的 want 必填，
// 任一证明推出 want 即匹配（与 Chrome 的校验器同策略）。
func CRXExtensionIDs(crx []byte) ([]string, error)
func VerifyCRX(crx []byte, wantID string) (matched bool, err error)
```

CLI：`forebrain browser extension-id <file.crx | manifest.json>`（CRX → 打印全部 ID；manifest → `ExtensionID(key)`）。`VerifyCRX` 不做 zip 内容校验（Chrome 自己装的时候会做），只做身份。

**Verify**：`go test ./pkg/browser -run 'CRX|ExtensionID' -count=1` → ok：`TestCRX3PublicKeysFromFixture`（测试内手写最小 CRX3 头：`Cr24` + 3 + 头长度 + `0x12 <varint len> 0x0a <varint len> <DER>` + 空 zip 本地头，DER 用 Step 0.2 定下的公钥 → ID 等于商店 ID）、`TestVerifyCRXRejectsWrongID`、`TestVerifyCRXRejectsBadMagicOrOversizedHeader`。

### Step 2: 打包（`editors/chrome/scripts/pack.sh` + `Makefile`）

`pack.sh [--crx]`：先 `command -v zip`（没有即报错）与 `make chrome`；默认产 `editors/chrome/out/forebrain-browser-<version>.zip`（在 `dist/` 内 `zip -r … . -x '*.DS_Store'`，version 读 `dist/manifest.json`；ZIP 内 `manifest.json` 必须在顶层）；`--crx` 时 `KEY` 从 `FOREBRAIN_BROWSER_KEY` 读 PKCS#8 PEM，若文件以 `-----BEGIN RSA PRIVATE KEY-----` 开头则**临时**转 PKCS#8 到 `mktemp -d`（`umask 077`，`trap` 清理，不打印），`"$CHROME" --pack-extension="$DIST" --pack-extension-key="$T/k.pem" --no-message-box`，把 `dist.crx` 移到 `out/`，再断言 `expected=$(CGO_ENABLED=1 go run ./cmd/forebrain browser extension-id "$DIST/manifest.json")` 出现在 `browser extension-id <crx>` 的输出里，否则删除产物并非零退出。`CHROME` 取 `FOREBRAIN_CHROME_BIN`，macOS 默认 `/Applications/Google Chrome.app/Contents/MacOS/Google Chrome`，Linux 回退 `google-chrome`/`chromium`。`Makefile`：`chrome-zip: chrome` → `pack.sh`；`chrome-crx: chrome` → `pack.sh --crx`；两者加进 `.PHONY`（`Makefile:68`）。`.gitignore` 加 `editors/chrome/out/` 与 `*.crx`（`--pack-extension` 会先在 `editors/chrome/dist.crx` 落一个未忽略的同级文件再 mv）。

**Verify**：`make chrome-zip` → `out/forebrain-browser-0.1.x.zip`，`unzip -l` 顶层含 `manifest.json`、`_locales/en/messages.json`；`git status --porcelain` 不含 `.zip`/`.crx`/`.pem`。

### Step 3a: manifest 补齐——`description`/`_locales`/`default_locale`（`editors/chrome/public/`；**在 Step 0.1 之前**，草稿上传的 ZIP 就要带上它们）

- `manifest.json`：加 `"default_locale": "en"`，`name`/`description` 改为 `__MSG_extName__`/`__MSG_extDesc__`；`key` 回填见 Step 3b；**不含** `update_url`。
- `_locales/en/messages.json`（形状：`{"extName": {"message": "Forebrain Browser"}, "extDesc": {"message": "…"}}`）：`extName` "Forebrain Browser"、`extDesc` **"Let your forebrain agent operate this browser — read pages, click and fill forms in a dedicated tab group, under your supervision."**（130 字符，≤132；评审二轮 R1 首稿 134 超限）；`_locales/zh_CN/messages.json`：`extName`「Forebrain Browser」、`extDesc`「让你自己的 forebrain agent 操作这个浏览器：在独立的标签页组里读网页、点击、填表单，全程在你的监督下。」；popup/howto 的文案维持 550 现状（只有 `name`/`description` 两键需入 messages 才能过审）。
- `build.mjs`：把 `public/_locales` 复制进 `dist/`。

**Verify**：`make chrome` → `dist/_locales/{en,zh_CN}/messages.json` 存在；`python3 - <<'EOF'`（json 读 `dist/manifest.json` 与两份 messages）：断言 `'default_locale' in m and 'update_url' not in m and m['name']=='__MSG_extName__' and m['description']=='__MSG_extDesc__'`，`len(en['extDesc']['message']) <= 132`，打印公钥长度（商店公钥约 392）；`unzip -l` Step 2 的 ZIP 顶层含 `_locales/`。

### Step 3b: 公钥回填（Step 0.2 之后；自带密钥路线则跳过）

把商店公钥（单行、无换行/空格）写入 Step 0.2 列出的五处；`TestExtensionIDMatchesPinnedKey` 向量改为「商店公钥 → 商店 ID」。**回填后**（评审二轮 R13）：本机若已用旧 ID Load unpacked 过（550 Step 11），`./build/bin/forebrain browser install --from editors/chrome/dist`（Step 5 合入后为 `--unpacked`）复制新 dist 并重写 `allowed_origins`，在 `chrome://extensions` 删除旧 ID 副本后重新 Load unpacked `<home>/browser-extension`——两个副本并存时 host 的 `allowed_origins` 只认新 ID。

**Verify**：`CGO_ENABLED=1 go run ./cmd/forebrain browser extension-id editors/chrome/public/manifest.json` 打印的 ID == Dashboard Item ID；`go test ./pkg/browser -run 'ExtensionID' -count=1` ok；`grep -c '<商店 ID 的前 8 位>' editors/chrome/scripts/smoke.mjs` ≥1。

### Step 4: 安装器商店模式（`pkg/browser/install.go`）+ 服务文案

```go
// StoreManifestKey 是扩展身份的唯一来源（Step 0.2 回填）：ExtensionID 的默认值、
// Status/Uninstall 的 ID 都从它派生；没有 --extension-id 旗标（评审二轮 R12：
// Status/Uninstall 看不到一次性旗标，身份必须常驻）。
const StoreManifestKey = "<商店公钥，单行>"
func StoreID() string { id, _ := ExtensionID(StoreManifestKey); return id }

type InstallOptions struct {
    Home, Exe    string
    Unpacked     string   // 仅 --unpacked <dir>：547 原开发路径（复制目录、打印 Load unpacked 步骤）；空＝商店模式
    Browsers     []string
    NoRegister   bool     // 不写外部扩展登记
    NoOpen       bool
}
type ExternalRegistration struct { Path, Browser string }
type InstallResult struct {
    // 547 原字段（ExtensionDir/HostLink/HomeMarker/ExtensionID/Version/Manifests/Opened）；
    // 商店模式下 ExtensionDir 为空（不复制目录）
    StoreURL string; External []ExternalRegistration; Errors []string
}
func StoreURL(id string) string { return "https://chromewebstore.google.com/detail/" + id }
const CWSUpdateURL = "https://clients2.google.com/service/update2/crx"
```

- 商店模式：① host link + home 标记 + 各浏览器 native host manifest（同 547，`allowed_origins` 用 `StoreID()`）；② 外部扩展登记（`NoRegister` 跳过；目录在 macOS/Linux 用 `os.UserHomeDir()` 解析，测试用 `t.Setenv("HOME", t.TempDir())` 注入——547:377 同款）：macOS `~/Library/Application Support/Google/Chrome/External Extensions/<id>.json`（用户级，本机已存在且可写）写 `{"external_update_url": CWSUpdateURL}`；Windows 的注册表写入放 `install_windows.go`（`golang.org/x/sys/windows/registry`，`HKCU\Software\Google\Chrome\Extensions\<id>` 下 **`SetStringValue("update_url", CWSUpdateURL)`**——名为 `update_url` 的 REG_SZ，不是默认值），`install_other.go`（`//go:build !windows`，先例 `pkg/process/pathcmp_other.go`）给同签名空实现；Linux `/opt/google/chrome/extensions/<id>.json`（通常需管理员，失败只报告）；任何登记失败只追加到 `Errors`、不中断；③ 非 `NoOpen` 时打开 `StoreURL(StoreID())`，打印：登记情况、商店页已打开、「点 Add to Chrome；装好后起一个 forebrain 进程，扩展自动连接」。
- `Status` 增加 `Distribution: store|unpacked`（`unpacked` 当且仅当 `<home>/browser-extension/manifest.json` 存在）、`ExtensionID`、`StoreURL`、外部登记是否存在；**商店模式下不把「扩展目录缺失」报成缺失件**。
- `Uninstall` 删除外部登记项。
- `pkg/browser/service.go` 的 NOT_CONNECTED 文案改为模式中立（评审二轮 R9；golden 同步）：`browser extension not connected to this forebrain process: run \`forebrain browser install\` and finish the steps it prints (store page or Load unpacked), make sure Chrome is running, then retry`；Hint 增加「`forebrain browser status` 打印的扩展 ID 必须与 chrome://extensions 里显示的一致（安装器读不到已安装扩展的 ID，ID 不一致只会表现为 0 connections）」。

**Verify**：`go test ./pkg/browser -run 'Install|Status|Uninstall|Service|NotConnected' -count=1` → ok：`TestInstallStoreModeWritesManifestsWithStoreID`（不复制任何扩展目录、`Status` 不报扩展目录缺失）、`TestInstallStoreModeWritesUserExternalExtensionJSON`（`t.Setenv("HOME", tmp)`）、`TestInstallUnpackedKeepsDevFlow`、`TestStatusReportsDistributionIDAndStoreURL`、`TestUninstallRemovesExternalRegistration`、`TestNotConnectedMessageIsModeNeutral`（golden 全等值）；`CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go vet ./pkg/browser && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go vet ./pkg/browser` exit 0（评审二轮 R8：Linux 也有登记代码）。

### Step 5: CLI（`cmd/forebrain/browser.go`）

`forebrain browser install [--unpacked DIR] [--no-register] [--home DIR] [--browsers …] [--no-open]`（默认商店模式；没有 `--extension-id` 旗标——身份来自 `StoreManifestKey` 常量）、`status`、`uninstall [--purge]`、`extension-id <file>`。

**Verify**：`go test ./cmd/forebrain -run 'Browser' -count=1` → ok：`TestBrowserInstallDefaultsToStoreMode`、`TestBrowserExtensionIDCommand`（直接调子命令的 `RunE`——`Execute()` 会 `os.Exit`，547 M8）、547 的 `TestBrowserInstallCreatesExpectedTree` 改用 `--unpacked`。

### Step 6: 商店素材与隐私政策（提交前全部就位）

- `editors/chrome/store/listing.en.md` / `listing.zh-CN.md`：名称（≤75）、摘要（≤132）、详细描述、单一用途声明（"Let the user's own forebrain agent operate their browser under their supervision"）、类别 Developer Tools、语言 en + zh-CN（`_locales` 已含）。
- `editors/chrome/store/justifications.md`（中英）：逐权限理由——`debugger`（以用户本人身份对标签页做可信点击/输入与截图，仅在用户发起的任务期间、空闲即 detach）、`nativeMessaging`（只与用户本机的 forebrain 通信）、`<all_urls>`（用户让 agent 操作任意站点）、`scripting`（注入页面读取助手以生成快照）、`tabs`/`tabGroups`（每会话一个标签页组）、`downloads`（回报点击触发的下载）、`notifications`（登录/验证码交还用户时提醒）、`storage`/`alarms`；**数据用途申报**：Website content / Web history / User activity → 只流向本机 forebrain 进程，之后仅按 harness 配置发给用户选择的模型提供商；**Remote code: No**；Limited Use 声明勾选；**远程代码政策的预先说明**：页面内 JS 由用户本机 agent 经 DevTools 协议执行，不改扩展逻辑、不从远程服务器取代码。
- 隐私政策页：`forebrain-harness.github.io/docs/privacy/browser-extension.md` + `docs/zh/privacy/browser-extension.md`（处理哪些数据——URL/标题/页面文本/截图/用户输入；只在本机与 forebrain 进程间流动，之后仅按 harness 配置发给用户选择的模型提供商；不存储到扩展云、无分析 SDK、无第三方；权限清单；卸载即停止；**联系渠道**——仓库 `SECURITY.md:7-12` 只是漏洞私下报告渠道，不是隐私联系；用项目公开的 GitHub Issues 地址作为联系入口，owner 若另有公开邮箱则在 Step 7 前替换）；`config.mjs` 两个侧栏数组各加一组（`sidebar` `{ text: "Privacy", items: [{ text: "Browser Extension Privacy Policy", link: "/privacy/browser-extension" }] }`；`zhSidebar` `{ text: "隐私", items: [{ text: "浏览器扩展隐私政策", link: "/zh/privacy/browser-extension" }] }`）。
- 截图（**在提交前用 Load unpacked 的开发副本截，ID 相同**——评审一轮 M5）：① 标签页组 + popup ON；② TUI 审批卡（browser_act）；③ handover 切前台；中英界面各一张，`sips -g pixelWidth -g pixelHeight` 为 1280×800，放 `editors/chrome/store/screenshots/`。

**Verify**：在主检出的 `$ROOT/forebrain-harness.github.io` 里 `npm run docs:build` exit 0，`docs/.vitepress/dist/privacy/browser-extension.html` 与 `dist/zh/privacy/browser-extension.html` 生成；`ls editors/chrome/store/screenshots` ≥2 张且尺寸正确；`editors/chrome/store/{listing.en.md,listing.zh-CN.md,justifications.md}` 齐全（`SUBMIT.md` 归 Step 7）。

### Step 7: owner 手工上架清单（写进 `editors/chrome/store/SUBMIT.md`）

1. 开发者账号（Step 0.1 已做）。
2. `make chrome-zip` → 上传 ZIP（仅 0.3 路线：CRX 作为另一个 item 上传）。
3. Store listing：语言 en/zh-CN、名称/摘要/描述（从 listing 文件贴）、类别、图标、截图。
4. **隐私政策先上线**：在 `forebrain-harness.github.io` 的 `docs/browser-extension-privacy` 分支提交 → owner 合入 `main` 并 push（该仓库的 Pages 部署只在 push `main` 或 `workflow_dispatch` 时触发，特性分支 push 不会部署）→ 等 Pages 部署 → `curl -I https://forebrain-harness.github.io/privacy/browser-extension` 200（`cleanUrls`，无 `.html`）→ 再回 Dashboard 填。
5. Privacy practices：数据用途三项、隐私政策 URL、Remote code: No、Limited Use、逐权限理由（justifications.md）。
6. Distribution 先 Unlisted（或 Private + trusted testers 加自己）→ Submit for review；审核追问 `debugger`/`nativeMessaging`/`<all_urls>` 时用 justifications.md 原文回复；预期几天到几周。
7. 通过后切 Public；把商店 URL 回填 `editors/chrome/README.md` 与 `pkg/browser/install.go` 的注释（`StoreURL(id)` 不变）。
8. 以后每次发布：`editors/chrome/public/manifest.json` 的 `version` 单调递增（与 release-please 无关），重打 ZIP 上传；写进 `docs/maintainers/RELEASING.md` 新节「浏览器扩展（Chrome Web Store）」与 go-live checklist 两项（`make chrome-zip`、隐私政策页 200）。

**Verify**：`SUBMIT.md` 与上述 8 条一致；`RELEASING.md` 新节存在；`editors/chrome/README.md` 有商店段落。

### Step 8: 真机验收（owner 的机器；商店上架后才能完整跑）

1. 先 `./build/bin/forebrain browser uninstall --purge` 清掉 550 Step 11 留下的开发副本（否则 `<home>/browser-extension/manifest.json` 存在会让 `Status` 报 `unpacked`），再 `./build/bin/forebrain browser install --no-open` → `status` 显示 Distribution: store、ExtensionID、StoreURL、外部登记状态。
2. 干净 Chrome profile（评审二轮 R13：必须是**默认用户数据目录里新建的 profile**——外装登记按用户数据目录解析，自定义 `--user-data-dir` 的实例看不到它）：启动 Chrome → 弹出「添加 Forebrain Browser」确认（外部登记生效）或打开 StoreURL 点 Add to Chrome → `chrome://extensions` 里 ID 等于 Step 0.2 的 ID、来源为 Chrome Web Store；起一个 forebrain 进程后 popup 5s 内 ON。
3. 跑 550 的 live 测试（`FOREBRAIN_BROWSER_LIVE=1 … -run TestLiveExtension`）→ PASS（针对商店安装的副本）。
4. Windows（若有机器）：`install` 后重启 Chrome 弹出安装提示。
5. 卸载扩展 → `status` 显示未连接；`forebrain browser uninstall` 删除 native host manifest 与外部登记。

**Verify**：五步截图/输出留档 `/private/tmp/plan553/`，路径写进 Implementation Status。

## Test plan

- Go：`crx_test.go`（最小 CRX3 夹具、错 ID、坏 magic/超大头）、`install_test.go`（商店模式不复制目录、manifest 用商店 ID、macOS 用户级外装 JSON、unpacked 保留开发流、Status/Uninstall）、`service_test.go`（模式中立文案 golden）、`cmd/forebrain/browser_test.go`（默认模式、`extension-id` 子命令经 `RunE`）。
- 文档站：`npm run docs:build`。
- 真机：Step 8（上架后）。

## Done criteria

执行器（Step 8 之前）：
- [ ] Step 0 的 Item ID、公钥来源、回填结论已写进 Implementation Status；`TestExtensionIDMatchesPinnedKey` 向量＝商店公钥→商店 ID
- [ ] `CGO_ENABLED=1 go test -tags fts5 ./pkg/browser ./cmd/forebrain -count=1` ok；`CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go vet ./pkg/browser && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go vet ./pkg/browser` exit 0
- [ ] `make chrome-zip` 产物顶层含 `manifest.json` 与 `_locales/`；`manifest.json` 含 `default_locale`、`__MSG_extName__`/`__MSG_extDesc__`、不含 `update_url`；`.zip`/`.crx`/`.pem` 不在 `git status` 里
- [ ] `editors/chrome/store/{listing.en.md,listing.zh-CN.md,justifications.md,SUBMIT.md,screenshots/*}` 齐全；截图 1280×800
- [ ] `forebrain-harness.github.io` 的 `docs/browser-extension-privacy` 分支提交就位（未 push），`npm run docs:build` 通过，两个侧栏有入口
- [ ] `docs/maintainers/RELEASING.md` 新节存在；`editors/chrome/README.md` 有商店段落

owner（上架后）：
- [ ] 隐私政策 URL 200；商店 Public；Step 8.1–8.5 留档
- [ ] `plans/README.md` 553 状态行更新

## STOP conditions

- Step 0 的 Item ID 与钉死值不同**且** owner 不接受回填商店公钥（那会失去开发副本同 ID 的保证）→ 停下由 owner 决定。
- `--crx` 路线：私钥文件缺失，或与公钥不配对（`openssl pkey -in k.pem -pubout -outform DER | shasum -a 256` 与 manifest `key` 解码后 DER 的 sha256 不同，见 Step 0 Verify），或 Dashboard 拒绝 CRX/改 ID——按 Step 0.3 回退到商店密钥，不得反复试。
- 官方页面与本计划引用不符（Step 0 核实时）→ 先改计划再开工。
- 嵌套仓库 `docs/privacy`、`docs/zh/privacy`、`config.mjs` 不干净 → 协调后再动。
- 任一步验证两次失败；需要改 out-of-scope 文件。

## Maintenance notes

- 商店 ID 一旦上线就**永久承重**（`allowed_origins`、`StoreURL`、外部登记）；商店拥有密钥时私钥无法导出——这是 Google 的托管身份，不可迁移到自带密钥。
- 审核周期以天到周计，宽泛主机权限更久：CRX/ZIP 上传与提交审核要排在 npm 发布之前或并行，扩展版本号独立单调递增。
- 若将来要上架 Edge Add-ons：同一 ZIP 可复用，外装注册表键 `HKCU\Software\Microsoft\Edge\Extensions\<id>` 不同，另立计划。
- 评审重点：① Step 0 的身份结论是否先于一切改动；② 外装登记的 Windows 值名是 `update_url`、macOS 是用户级目录；③ 私钥只在 `--crx` 路线出现且从不落日志；④ NOT_CONNECTED 文案与 `Status` 对 ID 不一致的可诊断性。

## 评审记录（独立 plan 评审子代理零上下文冷读；文件头由写入钩子维护，这里记实际轮次）

- **一轮**（代理恢复后逐页核实官方文档与 Chromium 源码，并用 Chrome 159 实打 CRX）→ NEEDS-REWORK：B1 Chrome 拒绝 PKCS#1 私钥（owner 的 `.pem` 正是 PKCS#1）→ `pack.sh` 临时转 PKCS#8；M1 macOS 用户级 External Extensions 目录官方支持（首稿「仅系统级」错误）→ 删 `--system-install`，默认写用户级 JSON；M2 Windows 外装值必须是**名为 `update_url`** 的 REG_SZ；M3 「上传 CRX 保持 ID」无文档依据、旧页 404，官方流程是 ZIP + Package 页公钥贴进 manifest `key` → 架构改为「商店拥有密钥」（Step 0 决定性探针），CRX 降为可选；M4 嵌套仓库脏 → 漂移检查只看本计划路径；M5 截图须在提交前用开发副本截；M6 隐私政策 URL 必须提交前上线；M7 manifest 缺 `description`；M8 商店语言依赖 `_locales`；M9 NOT_CONNECTED golden 文案须模式中立；M10 MiniMax 先例不含 `<all_urls>`、审核时长与「远程代码」政策须预先说明、隐私页需 Remote code: No + Limited Use；MINOR：`docs:build`、侧栏两个数组、CRX3 varint/多证明取匹配、`CGO_ENABLED=1 go run`、`RunE` 测试、`.gitignore` 加 `*.crx`、x/sys 已在、`name` ≤75、Done 拆两列、547 注记措辞。全部折入。
- **二轮**（代理可达，9 个官方页 + 3 处 Chromium 源码逐条核实）→ NEEDS-REWORK：R1 `extDesc` 134 字符超限 → 改 130 并加断言；R2 回填清单不完整、547 无默认公钥常量 → 新增 `StoreManifestKey` 唯一来源，回填五处含 `scripts/smoke.mjs`；R3 嵌套文档仓库不在 worktree（gitignored）→ 文档站步骤在主检出按绝对路径做、`git switch -c` 保留他人改动；R4 CRX 路线必须作为新 item 上传；R5 Step 4 伪代码编译不过/`Errors` 未声明/HOME 注入；R6 Step 3 拆 3a（0.1 前）/3b（0.2 后）；R7 Step 0 STOP 补齐；R8 Linux 编译守卫与 `install_other.go`；R9 NOT_CONNECTED 文案对未上架期也要成立；R10 `CRXExtensionIDs` 复数、`pack.sh` 预期 ID 断言、`.DS_Store`、`command -v zip`；R11 Step 6/7 细节（zh 侧栏标签、`SUBMIT.md` 归 Step 7、`messages.json` 形状、隐私联系渠道）；R12 `-tags fts5`、`.PHONY`、删 `--extension-id`；R13 Step 8.2 默认用户数据目录的新 profile、回填后重装开发副本并删旧 ID 副本；R14 陈旧措辞。全部折入；评审确认一轮各项已正确折入且官方页与 Chromium 源码与之相符（macOS 用户级目录 `DIR_USER_EXTERNAL_EXTENSIONS`、HKCU `update_url` 命名值、ZIP+`key` 官方流程、`name` ≤75、审核时长、远程代码政策条款、Remote code/Limited Use）。
- **三轮（确认）→ SOUND**，13 条单行小修已折入：`Step 2b` 引用改 Step 2 的 `pack.sh --crx`；草稿上传前用 3a + `make chrome-zip`；闸门补 Step 1 并写明执行顺序 3a → 2 → 0 → 1 → 3b → 4 → 5 → 6 → 7 → 8；`-run` 加 `NotConnected`；3b 用 `--from`（Step 5 后才是 `--unpacked`）并删旧 ID 副本；STOP 的配对检查改 sha256；0.3 是另一个 item；Pages 只在 push `main` 时部署；Scope 加 547 回填行；8.1 先 `uninstall --purge`；owner 清单 8.1–8.5；547:77 旧括注删除。

## Implementation Status

### Phase 1（2026-12-21 execute → tech lead 评审 APPROVE；停在 owner Step 0.1 闸门）

- **worktree**：`.worktrees/exec-553-browser-web-store`，分支 `exec-553-browser-web-store`（从 `148b056f` 建；`<550-merge>`=`a5512d55` 到 `148b056f` 的三笔提交不在 in-scope 路径上，漂移检查为空）；未 push、未合并。
- **done**：Step 3a（commit `19dc2def` `feat(chrome): store manifest description and locales`：manifest `name`/`description` → `__MSG_extName__`/`__MSG_extDesc__`、加 `default_locale: en`（`key` 未动）、新增 `public/_locales/{en,zh_CN}/messages.json`、`smoke.mjs` 改为解析 `_locales/en/messages.json` 并断言 `default_locale`/占位符/摘要 ≤132）；Step 2（commit `f5af8f0a` `build(chrome): store zip and optional crx packaging`：新增 `editors/chrome/scripts/pack.sh`、Makefile `chrome-zip`/`chrome-crx` + `.PHONY`、`.gitignore` `editors/chrome/out/` + `*.crx`）。两笔均 DCO 签名。
- **偏差**：① `build.mjs` 未改——现有 `cp('public','dist',{recursive:true})` 已把 `_locales` 复制进 `dist/`；② `smoke.mjs` 改动超出计划的「key 字面量回填」——Step 3a 把 `name` 改为 `__MSG_extName__` 后旧的字面量断言失败（`npm run smoke`），同文件内改为从 `_locales/en/messages.json` 解析（in-scope，必要）；③ `pack.sh --crx` 仅验证语法/参数解析/`make -n chrome-crx`——依赖 Step 1/5 的 `browser extension-id` 与 owner 私钥，未执行；④ 本阶段无 Go 改动，未跑 Go 测试。
- **tech lead 亲跑（worktree 内）**：`make chrome-zip` exit 0 → `editors/chrome/out/forebrain-browser-0.1.0.zip`（119100 字节，`unzip -Z1` 顶层含 `manifest.json`、`_locales/en/messages.json`、`_locales/zh_CN/messages.json`，无 pem/crx）；Step 3a 的 `python3` 断言通过（`default_locale=en`、无 `update_url`、`__MSG_*__`、en 摘要 130 字符、key 392 字符）；`npm test` 19 pass / 0 fail；`npm run smoke` ok；`git status --porcelain` 空；diff 7 文件全在 scope 内。
- **下一步**：owner Step 0.1（注册 Chrome Web Store 开发者，用 `editors/chrome/out/forebrain-browser-0.1.0.zip` 上传草稿，取 Item ID + Package 页公钥）→ 续跑 Step 0.2 → 1 → 3b → 4 → 5 → 6 → 7（Step 8 归 owner）。

### Owner ruling（2026-12-21）：不上架，改走 npm 随带 + `forebrain browser install`

- owner 询问了替代安装方式与「能否跟 npm 包一起发布、自动化安装」后，选定「npm 包里随带扩展 + 一条 `forebrain browser install` 自动写好本机一切」→ 本计划转 **REJECTED**：Step 0/0.2/1/3b/4/5/6/7/8 均不执行；Phase 1 的 worktree `.worktrees/exec-553-browser-web-store`（`19dc2def`、`f5af8f0a`）留在磁盘未合并，是否合并/删除由 owner 决定。
- 选中路径靠 547/550 既有交付：平台 npm 包含 `vendor/<triple>/bin/browser-extension/`；`forebrain browser install`（无 `--from`）从二进制旁取扩展，写 `<home>/browser-extension` 副本 + host link + home marker + 已装浏览器的 native host manifest 并打开 chrome://extensions；剩下只有 Chrome 里 Developer mode → Load unpacked 一次（开发者模式需常开，Chrome 134+）。
- 本次补上的缺口：发布流水线从未构建扩展——`.github/workflows/release.yml` 不跑 `make chrome`，全新 runner 上 `build-platform-packages.sh` 会报 `editors/chrome/dist has no manifest.json — run make chrome first` 退出 → `npm/scripts/build-platform-packages.sh` 现在像 web UI 一样默认先 `make chrome`（`FOREBRAIN_SKIP_CHROME_BUILD=1` 可复用现有 dist；`release.yml` 无需改）。实测本机三元组：包内含 `browser-extension/manifest.json`，包内二进制 `browser install --no-open` 端到端成功（写出 home 副本/host link/home marker/Chrome manifest，id `offdaengnilonmdlhojbjjcbnkgigaji`），`browser status` 正常。
- 相邻未动：`npm/scripts/build-platform-packages.ps1`（Windows 本地脚本）仍未包含 `browser-extension`（release 走 bash 版）。
