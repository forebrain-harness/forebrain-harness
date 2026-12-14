# VS Code 删除自定义二进制配置

## 状态与范围

- 状态为 TODO，优先级 P1，工作量 S，风险 MED，无前置计划。
- 用户要求定位并修复 VS Code 插件启动失败，随后明确要求删除 `forebrain.binaryPath`，不允许用户自定义这项配置。
- 基线为 dev `e6886885123f7d872ab43fb94b2f45683c03a8b0`。同树代理正在修改订阅账号显示，本计划不修改或提交它们的文件。
- 本计划只删除二进制覆盖配置及其调用链，更新相关测试与文档。现有 vendor → PATH 顺序保留，开发用不带二进制的 VSIX 仍可用 PATH。`forebrain.home` 和其他配置不变。
- 不改 Go、数据库版本保护、重启次数或时间、应用服务协议，不做自动换程序、迁库或降级。启动错误详情显示属于相邻改进，本轮不实现。

## 故障证据与因果链

真实 VS Code 日志位于 `~/Library/Application Support/Code/logs/20261214T142832/window{1,2}/exthost/output_logging_20261214T142834/1-Forebrain.log`，两窗口都记录以下错误，并依次在 500、1000、2000ms 后重试。

```text
open database: migrate state schema: state database was written by a newer forebrain; upgrade forebrain to open it
```

用户级 `~/Library/Application Support/Code/User/settings.json` 第 11 行把 `forebrain.binaryPath` 指向本仓库 `build/bin/forebrain`。该文件是 11 月 30 日的旧构建，`go version -m` 给出 `d1c96611`，该提交的 `stateSchemaVersion` 为 37。已安装 `forebrain.forebrain-vscode-0.2.2` 的 vendor 程序构建提交为 `586938c2`，支持 38。真实数据库经只读核对为 38。

当前源码的链路如下。

1. `src/config.ts` 的 `readAppServerConfig` 读取 `binaryPath`。
2. `binaryCandidates` 先加入此路径，再加入 vendor 和 PATH。
3. `src/appServer.ts` 的 `findForebrainBinary` 选择第一个存在的普通文件。
4. `src/extension.ts` 的 `boot` 启动旧程序。
5. 旧程序因 38 > 37 拒绝打开数据库并退出 1。
6. `AppServerLink` 重试三次后呈现截图中的退出码。

隔离复现命令为 `python3 /tmp/fb-vscode-start-repro.py`。脚本使用 `pkg/state/schema.sql` 创建没有用户数据的 schema38 临时库，通过真实 `app-server` stdio 发 `GET /api/v1/projects`。结果保存在 `/var/folders/kw/mf8l2_c564b0m8qzhj073s940000gn/T/fb-vscode-start-ccdra4s1/`。

```text
configured-old  exit_code=1  reply=null
stderr=open database: migrate state schema: state database was written by a newer forebrain; upgrade forebrain to open it
bundled-current exit_code=0  result.status=200  body={"projects":[]}
```

通过当前 `AppServerLink` 的额外实跑精确复现了面板文本。

```text
the app server exited (code 1). The app server was restarted 3 times without staying up.
```

独立只读评审两次重跑上述程序，并用 AppServerLink 对照驱动，结果一致。已排除安装 vendor 过旧、数据库损坏、端口和 webview 资源问题，同一个临时库上 vendor 能成功应答。显式设置路径是本次根因，不改现有数据库安全门。

## 改动前检查

先重复上述复现。若旧程序不再因 schema 拒绝，停止并重新核对现场。

```bash
git diff e6886885123f7d872ab43fb94b2f45683c03a8b0 -- \
  editors/vscode/src/config.ts editors/vscode/src/config.test.ts \
  editors/vscode/src/extension.ts editors/vscode/src/appServer.ts \
  editors/vscode/src/appServer.test.ts editors/vscode/src/manifest.test.ts \
  editors/vscode/src/integration/runTests.ts editors/vscode/package.json \
  editors/vscode/package.nls.json editors/vscode/package.nls.zh-cn.json \
  editors/vscode/README.md
```

预期改动前无输出。行号移动不构成停止条件，内容不匹配才停止。以下当前片段应仍存在。

```typescript
binaryPath: (config.get<string>('binaryPath', '') ?? '').trim(),
if (binaryPath) candidates.push(binaryPath);
const candidates = binaryCandidates(config.binaryPath, context.extension.extensionPath, process.platform, process.arch, process.env);
if (!e.affectsConfiguration('forebrain.binaryPath') && !e.affectsConfiguration('forebrain.home')) return;
```

## 实施步骤

1. 在 `editors/vscode/src/config.test.ts` 增加旧配置不再读取的断言，`SettingsSection.get` 收到 `binaryPath` 时直接抛错，保留 home 的读取断言。在 `manifest.test.ts` 改为断言该设置已删除。先运行新断言，确认旧代码失败于读取旧键或 manifest 仍声明该键。
2. 在 `src/config.ts` 删除 `AppServerConfig.binaryPath` 和读取逻辑，删除 `binaryCandidates` 的第一参数及其 push，更新注释。`src/extension.ts` 调用不再传配置路径，配置变更监听仅关注 `forebrain.home`。沿用现有 helper，无新依赖或路径选择机制。更新 config 测试，逐平台断言 vendor 优先，PATH 兜底仍在。
3. 在 `package.json` 删除设置声明，在两份 `package.nls*.json` 删除 `config.binaryPath`。`src/appServer.ts` 缺二进制文案删去设置建议，保留重新安装扩展的建议。更新 `appServer.test.ts` 的缺二进制断言和不再存在的 setting/vendor/PATH 注释，普通文件候选顺序测试继续覆盖 helper 本身。README 删除自定义路径用法与配置表格行。执行 typecheck 和 host 全部测试，必须通过。
4. 在 `src/integration/runTests.ts` 的隔离 VS Code settings 中故意写入 `forebrain.binaryPath = process.execPath`，并保留 scratch `forebrain.home`。此 Node 文件确实存在，但不能作为 app-server，旧实现应失败。现有真实 VS Code 集成断言必须仍能读到 home、打开聊天页、切换会话和注册 peer。测试 staging 必须使用支持 schema38 的程序，不能误用旧 `build/bin` 在空 home 上制造假阳性。
5. 使用已存在的 `scripts/verify-vscode-ext.sh` 与 `scripts/build-vscode-release-ext.sh` 完整插件门禁和打包流程。为避免把另一代理的未提交变更带入安装包，在 OS 临时目录导出基线的 frontend、ai-elements-vue、npm 和插件构建输入，再只叠加本计划的 host 文件。依赖可复用已有 node_modules，不改主树的 dist 和锁文件。原生程序复用已实跑通过的当前平台 vendor 目录，无须重新编译 Go。生产包必须含 `extension/vendor/aarch64-apple-darwin/bin/forebrain`，不能用不带 vendor 的开发打包脚本替代。
6. 用最终打包输入驱动真实 VS Code，保留无效旧配置，在 schema38 scratch home 下确认聊天页正常。安装修复的 release VSIX，并核对运行中的 app-server 路径确实位于扩展 vendor。用户机器的 settings.json 无须编辑，遗留值永久无效。不要调用真实模型或修改真实会话，不关闭其他代理的进程。

## 验证命令与验收

本计划是 TS 扩展 host 配置删除，无 Go 或共享前端源码改动。插件 CI 的完整门禁通过以下入口运行，预期 typecheck、host 测试、webview 测试和构建全部成功。

```bash
bash scripts/verify-vscode-ext.sh
# 在 editors/vscode 下
npm run test:integration
# 在隔离打包输入根目录
bash scripts/build-vscode-release-ext.sh --from <当前平台包目录>
code --install-extension <生成的darwin-arm64.vsix> --force
```

门禁在隔离输入目录运行，保存实际命令和输出到当前会话 state/verify 目录。集成测试退出时回收本次窗口和 app-server，所有调用有既有超时。

机器可检查的完成条件如下。

- `readAppServerConfig` 返回对象只有 home，测试证明完全不读取 binaryPath。
- manifest 不含该设置，两份 nls 不含其描述，生产 host 源码不含 `forebrain.binaryPath` 或 `config.binaryPath`。
- 旧配置仅作为反例保留在测试，README 不再引导自定义程序。
- macOS、Linux、Windows 的候选路径测试通过，vendor 在 PATH 前。
- 旧设置指向 Node 的真实 VS Code 隔离运行成功打开聊天页，schema38 临时库保留为 38。
- 最终 VSIX 含 vendor，安装后实际进程使用该 vendor 程序。
- 用户 home、数据库和配置未被诊断脚本写入。其他代理的源码未被本计划修改。

## 非功能风险与取舍

| 方面 | 风险与处理 | 证据 |
| --- | --- | --- |
| 延迟和资源 | 删除一次配置读取及一个候选，启动不增加 I/O、进程、重试或定时器 | 首个 RPC 耗时与既有集成启动上限 |
| 健壮性 | 遗留配置继续存在仍不能覆盖 vendor，缺程序仍明确要求重新安装 | 拒绝旧键读取、无效旧路径集成用例、缺程序单测 |
| 数据安全 | 继续拒绝新版数据库被旧程序读取，不改库结构或版本号 | 同 schema38 旧程序失败和 vendor 成功对照 |
| 可维护性 | 复用 config 与 AppServerLink，只删失效概念 | typecheck、host 全量测试及生产引用扫描 |
| 扩展性与体验 | 去掉用户换程序入口，平台包随扩展统一发布，home 仍可配置 | 五个平台路径映射与真实窗口启动 |

## 停止条件与后续维护

若 scoped 内容漂移、所选 vendor 不支持 38、需要改数据库或更换发布版本策略，停止并报告证据。测试失败先诊断，属于另一代理的文件先协调，不代修。两轮修改仍未收敛时重新收窄范围。不要提交或推送。

评审重点是旧配置读取链是否完整消失，以及实际 VS Code 是否运行了最终包内程序。stderr 原因展示、进一步删除 PATH 开发兜底和重构集成运行器都不属于这次修复。

## Implementation Status

- 结论为 APPROVE（一轮修订后）。执行器 `zhipuai/glm-5.3-flash`，工作树 `.worktrees/vscode-bundled-binary`（合并后已移除），分支 `vscode-bundled-binary`（已删除），基线 `e6886885`。
- 源码提交 `269f691a`，共 11 个文件，按 owner 指令于 2026-12-14 `--ff-only` 快进合入 `dev`，未 push。合并后 `dev` 上的类型检查与宿主测试与工作树结果一致。
- 2026-12-14 已把修复后的 VSIX 装进本机 VS Code（`forebrain.forebrain-vscode@0.2.2`），已打开的窗口重新加载后即生效。

### 任务完成情况

| 计划步骤 | 状态 | 说明 |
| --- | --- | --- |
| 1 测试先红 | 完成 | 旧代码上 3 条新断言失败，分别卡在读取旧键与清单仍声明 |
| 2 删除读取链 | 完成 | `readAppServerConfig` 只返回 home，候选顺序改为 vendor → PATH |
| 3 清单、翻译、文案、文档 | 完成 | 设置声明、两份 nls、缺程序提示、README 用法与表格行均已删除 |
| 4 集成回归 | 完成 | 隔离 settings 故意保留指向 Node 的 `forebrain.binaryPath`；运行器预置 schema38 库并在结束后核对仍为 38 |
| 5 完整门禁与打包 | 完成 | `verify-vscode-ext.sh` exit 0，release VSIX 含 vendor 二进制 `586938c2` |
| 6 真机验收与安装 | 完成 | 旧配置指向过期程序时，app-server 仍从扩展 vendor 启动 |

### 评审亲自运行的检查

| 完成条件 | 结果 | 依据 |
| --- | --- | --- |
| 配置读取函数只返回 home，不读 binaryPath | 通过 | `npm test` 第 52 条，`get('binaryPath')` 抛错时仍通过 |
| 清单、nls、生产源码、构建产物不含该设置 | 通过 | `rg` 在生产源码零命中，`dist/extension.js` 零命中，37 个 `%key%` 在两份 nls 中全部可解析 |
| 旧配置只作为反例留在测试，README 不再引导 | 通过 | README 零命中；残留仅在 `config.test.ts`、`manifest.test.ts`、`appServer.test.ts`、`runTests.ts` |
| macOS、Linux、Windows 候选路径，vendor 在 PATH 前 | 通过 | `npm test` 第 53 至 56 条 |
| 遗留旧配置下的真实 VS Code 启动 | 通过 | 驱动用 settings 保留指向旧 `build/bin` 的值，app-server 命令行为扩展 vendor 路径，窗口日志 7 个 RPC 全 200、零退出与重启记录 |
| schema38 临时库保持为 38 | 通过 | 驱动前 38，窗口关闭后 38 |
| 最终 VSIX 含 vendor，安装后使用 vendor 程序 | 通过 | 已安装 `dist/extension.js` 与工作树构建 sha256 相同，清单无该设置，vendor 为 `586938c2` |
| 用户 home、数据库、配置未被写入，其他代理文件未被改动 | 通过 | 用户 `settings.json` 修改时间仍为 2026-12-10；主检出在计划范围内的源码与基线一致 |

- `npm run typecheck` exit 0。
- `npm test` 174 条：173 通过、0 失败、1 按设计跳过。
- 范围：`git diff --stat` 为 11 个文件，全部在计划范围内，无未跟踪文件；执行分支相对基线恰一笔提交 `269f691a`。

### 偏差与处理

- 首轮 `package.json` 两行缩进错位（2 与 4 个空格，其余为 6 个）。评审要求修正，修订后与相邻行一致，差异只剩删除那一块。
- 首轮把验证日志写进工作树 `state/verify/`，该目录未被忽略。评审要求迁到会话 state 目录并删除工作树内的副本，已执行。
- 首轮真机证据只有截图，且截图拍到用户其他应用的私人页面后被执行器删除。评审要求改为保存文本证据，重做后已留存：进程命令行、窗口输出日志全文、peer 记录、前后 schema 版本、驱动用 settings、已安装扩展版本。
- 隔离打包根额外导出了 `plugins/` 与根级 `VERSION`，因为 webview 构建经生成文件触达它们。属于构建输入，不是源码改动。
- `runTests.ts` 额外增加了两处：从 `npm/dist` 平台包暂存二进制（工作树没有 `build/bin` 时），以及预置 schema38 并在结束后核对。两者都服务于计划第 4 步「不得在空 home 上制造假阳性」，注释已写明常量需与 `pkg/state/schema_migrations.go` 同步。
- VSIX 只产出 darwin-arm64，其余四个平台因隔离根没有对应平台包按脚本设计跳过。

### 未覆盖

- 四个非本机平台的 VSIX 未在本机产出，其候选路径逻辑由单元测试覆盖。
- 启动失败时把后台的具体原因显示在面板上，属于相邻改进，未实现。

### 证据位置

`/Users/doudou/.forebrain/workspace/state/verify/cli-f8e1de2b-6420-4e25-b8ce-32f8797f554a/plan-513/`，含完整门禁日志、打包日志、`step6-*` 真机证据与 `code-list-extensions.txt`。根因复现脚本为 `/tmp/fb-vscode-start-repro.py`，结果目录见上文。
