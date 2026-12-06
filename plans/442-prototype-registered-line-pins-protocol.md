# 442：原型里接口地址是已登记线路时，接口协议置灰禁用

> **执行者须知**：按步骤执行，每一步跑完验证命令并确认预期结果后再进入下一步。遇到「STOP 条件」里任意一条就停下报告，不要自行发挥。
>
> **Drift check（开工第一步，在 worktree 里执行）**：
>
> ```bash
> cd /Users/doudou/workspace/unionj-cloud/forebrain-harness/.worktrees/440-prototype-model-catalog-echo
> git rev-parse HEAD                      # a517c23fea7e127887f8d2605e07529abb4d99e3
> git status --porcelain                  # 只有下面这个原型文件是 M
> shasum -a 256 plans/434-vscode-add-model-redesign-prototype.html   # b3b97877b4d050a48296dcff6ff3b16bc56653ce9695894d99b7ef6adab5e8f7
> shasum -a 256 plans/440-prototype-model-catalog-echo.test.cjs      # 8fdc04baddc53fdeb652c6513335a5b947f8ec0a9472f6b931ec11d37f5a549f
> ```
>
> 原型文件相对 HEAD 的未提交改动只有一处：接口协议下拉的「选择接口协议」占位行已删（owner 2026-12-05 要求）。它属于本计划基线，不要重做。任一哈希不同即 STOP。

## Status

- **Priority**: P2
- **Effort**: S
- **Risk**: LOW（只改单文件原型与其验收脚本，不改生产代码）
- **Depends on**: 440（worktree `.worktrees/440-prototype-model-catalog-echo`，分支 `440-prototype-model-catalog-echo`，HEAD `a517c23f`，未合并）
- **Category**: UI（原型）
- **Planned at**: `a517c23f` 加上述未提交改动，2026-12-05
- **Status**: DONE（2026-12-05 执行并自审通过；连同 440 的提交 rebase 后 ff-only 落 dev `2ef8ef68`，未 push；详见文末 Implementation Status）

## Why this matters

原型现在只对 Anthropic 线路锁定接口协议（计划 434 的裁决 8）。选 OpenAI 线路时协议会被写成配套值，但下拉仍可改：owner 截图里选了智谱的 `https://open.bigmodel.cn/api/coding/paas/v4`，协议显示 OpenAI Chat Completions，却是可点的。地址和协议的对应关系在该线路上是明确的，不该再让人改出一个不配套的组合。

对应关系继续由代码维护：owner 同日裁决「保持现状，在代码里硬编码，不要维护在数据库表里」，所以本计划不涉及数据源。

## Owner 裁决（逐字）

1. 「已经明确接口地址和接口协议对应关系的情况下，用户选择接口地址后，接口协议默认选中配套协议后，接口协议下拉框选择器应该置灰禁用」
2. 「保持现状，在代码里硬编码，不要维护在数据库表里」
3. 「继续做原型的置灰禁用」

## Current state

文件：`.worktrees/440-prototype-model-catalog-echo/plans/434-vscode-add-model-redesign-prototype.html`（行号为基线哈希时的行号）

协议锁定由三个函数负责，只认 Anthropic（`:935-952`）：

```js
  function lockProtocol() {
    $('protocol').value = 'anthropic';
    $('protocol').disabled = true;
    document.querySelector('.protocol-chevron').classList.add('is-disabled');
  }
  function applyProtocol(protocol) {
    if (protocol === 'anthropic') { lockProtocol(); return; }
    $('protocol').disabled = false;
    $('protocol').value = protocol;
    document.querySelector('.protocol-chevron').classList.remove('is-disabled');
  }
  function unlockProtocol() {
    if (!$('protocol').disabled) return;
    $('protocol').disabled = false;
    document.querySelector('.protocol-chevron').classList.remove('is-disabled');
  }
```

调用点：

- `chooseProvider`（`:1083-1087`）：`if (item.id === 'custom') $('protocol').value = '';`、`$('base-url').value = item.url;`、`applyProtocol(item.id === 'custom' ? '' : item.protocol);`。上方注释还写着 `opens on the placeholder`，占位行已删，注释过期。
- `chooseEndpoint`（`:1136-1138`）：`$('base-url').value = endpoint.url; applyProtocol(endpoint.protocol);`
- `resetForm`（`:1232`）：`unlockProtocol();`
- `#base-url` 的 input 处理（`:1385`）：`unlockProtocol();`

每家内置服务商的 `providers[]` 条目带 `endpoints: [{ name, url, protocol }]`，第一项是默认线路，`item.url` 与 `endpoints[0].url` 相同。

置灰样式已存在，不用新增：`.control:disabled`（`:148`）与 `.protocol-chevron.is-disabled`（`:149`）。

说明文案（`:422`）：「选中 Anthropic 兼容线路后，接口协议锁定为 Anthropic 并置灰；改地址后解锁。」

验收脚本 `plans/440-prototype-model-catalog-echo.test.cjs`（同一 worktree）末尾是 `T` 用例，随后是两条 `assert.deepEqual(errors/network)` 与 `console.log(`PASS: ${results.length} checks + 1 load smoke`)`（`:480-483`）。它已有 `chooseProvider(id)`、`frame()`、`readState()`、`check()`、`shot()` 可复用。

## Approach

一句话规则：**接口地址等于所选服务商的任一已登记线路时，协议就是该线路的配套协议并禁用；否则启用，值不变。**

由此带来三处可见变化，都是这条规则的直接结果：

1. 选定内置服务商后地址默认是它的第一条线路，协议随即置灰禁用（此前只有 MiniMax 这类默认 Anthropic 线路的服务商会这样）。
2. 从线路列表里选任何一条线路，协议置灰禁用（owner 截图的场景）。
3. 手敲或粘贴的地址恰好等于某条已登记线路时同样锁定；改成别的地址即解锁，协议保持上次的值且可改（原有行为）。

自定义服务商没有已登记线路，协议仍是空框、可选、必选，不变。

## Files to change

1. `.worktrees/440-prototype-model-catalog-echo/plans/434-vscode-add-model-redesign-prototype.html`
2. `.worktrees/440-prototype-model-catalog-echo/plans/440-prototype-model-catalog-echo.test.cjs`（新增用例 `U`）
3. `plans/README.md`（只加本计划的索引行，执行后只改本行状态）
4. 本计划文件（执行后追加 Implementation Status）

不在范围内：主树里的同名原型（合并前仍是基线版本）、生产表单 `frontend/src/components/models/ModelFormDrawer.vue`（仍是只锁 Anthropic、带占位行）、`assets/models.json`、其他计划行。

## Tasks

### Step 1：基线复核

运行 Drift check 的五条命令，输出与预期一致。`git status --porcelain` 只有原型文件一个 ` M`。

### Step 2：原型改为按地址判定

1. 用下面这一个函数替换 `lockProtocol`、`applyProtocol`、`unlockProtocol` 三个函数及其上方注释：

```js
  // A registered line speaks one protocol, so whenever the address is one of
  // the provider's own lines the protocol is that line's and is greyed out
  // instead of offered twice; any other address releases it and keeps the
  // protocol the reader last had.
  function syncProtocol() {
    const address = $('base-url').value;
    const line = (selectedProvider()?.endpoints ?? []).find((endpoint) => endpoint.url === address);
    const select = $('protocol');
    select.disabled = Boolean(line);
    if (line) select.value = line.protocol;
    document.querySelector('.protocol-chevron').classList.toggle('is-disabled', select.disabled);
  }
```

地址比较用全等，和 `renderEndpoints()` 标记当前线路的写法一致。

2. `chooseProvider` 里三行改成：

```js
    // A custom service speaks no known protocol, so its protocol opens empty:
    // the reader picks one, and Save says so until they do.
    if (item.id === 'custom') $('protocol').value = '';
    $('base-url').value = item.url;
    syncProtocol();
```

3. `chooseEndpoint` 里 `applyProtocol(endpoint.protocol);` 改为 `syncProtocol();`。
4. `resetForm` 与 `#base-url` input 处理里的 `unlockProtocol();` 都改为 `syncProtocol();`。
5. 说明文案那一条改为：「接口地址是所选服务商的已登记线路时，接口协议自动选中该线路的配套协议并置灰；手改地址后解锁。」

检查：`grep -c 'lockProtocol\|applyProtocol\|unlockProtocol'` 对原型文件输出 0。

### Step 3：验收脚本加用例 `U`

在用例 `T` 之后、两条 `assert.deepEqual(errors/network)` 之前新增：

```js
    await check('U a registered line pins and disables the protocol; another address releases it', async () => { ... });
```

`U` 的断言，按顺序：

1. 依次从空白场景选择 11 家内置服务商（zhipuai、alibaba、deepseek、moonshotai、minimax、meituan、tencent、qianfan、stepfun、volcengine、byteplus），每家选完后协议下拉 `disabled === true`、`.protocol-chevron` 带 `is-disabled`，值为该服务商默认线路的协议（minimax 为 `anthropic`，其余为 `openai`）。
2. 回到空白场景选 zhipuai，点 `#endpoint-toggle` 打开线路列表，选 `https://open.bigmodel.cn/api/anthropic` 那一项：值为 `anthropic`、禁用。
3. 再打开列表选 `https://open.bigmodel.cn/api/coding/paas/v4`（owner 截图的线路）：值为 `openai`、禁用。设置 `PROTOTYPE_SHOTS_DIR` 时在这里 `shot('U-coding-plan-openai')`。
4. 在 `#base-url` 末尾敲一个 `x`：启用、`.protocol-chevron` 无 `is-disabled`、值仍是 `openai`；用 `selectOption` 把协议改成 `responses`，成功。
5. 清空 `#base-url` 并填入 `https://open.bigmodel.cn/api/anthropic`：值为 `anthropic`、禁用。
6. 焦点放到 `#endpoint-toggle` 后按 Tab：`document.activeElement.id === 'api-key'`（禁用的下拉被跳过）。
7. 点「自定义服务」场景：值为空、启用。

脚本末行的用例数是动态的（`results.length`），不用改。

检查：`node --check plans/440-prototype-model-catalog-echo.test.cjs`；`! grep -nE '[[:blank:]]+$' plans/440-prototype-model-catalog-echo.test.cjs`。

### Step 4：静态验证

在 worktree 根目录：

```bash
git diff --check
test "$(grep -c '^<script>$' plans/434-vscode-add-model-redesign-prototype.html)" -eq 1
sed -n '/^<script>$/,/^<\/script>$/p' plans/434-vscode-add-model-redesign-prototype.html | sed '1d;$d' | node --check
node plans/440-model-catalog-snapshot.cjs --check
grep -q "connect-src 'none'" plans/434-vscode-add-model-redesign-prototype.html
```

预期：全部退出 0，生成器输出 `889 models`。

### Step 5：本机 Chrome 验收

用本机安装的 Chrome（headed），脚本用 `createRequire` 从 `frontend/package.json` 解析 `@playwright/test`。worktree 没装依赖时，把 `FOREBRAIN_REPO` 指向主 checkout 只用于解析模块，页面仍取 worktree 里的原型：

```bash
cd /Users/doudou/workspace/unionj-cloud/forebrain-harness/.worktrees/440-prototype-model-catalog-echo
PROTOTYPE_SHOTS_DIR=<会话 state 目录> FOREBRAIN_REPO=/Users/doudou/workspace/unionj-cloud/forebrain-harness \
  node plans/440-prototype-model-catalog-echo.test.cjs
```

预期：末行 `PASS: 25 checks + 1 load smoke`，退出码 0，控制台 0 错误、0 网络请求。目检 `U-coding-plan-openai` 截图：协议下拉置灰、箭头变暗，与 owner 截图同一场景。

### Step 6：收尾

- `git status --porcelain` 只有原型与验收脚本两个 ` M`。不提交、不合并、不 push。
- 在本计划末尾追加 `## Implementation Status`；把 `plans/README.md` 的 442 行改为 DONE。只改这一行。

## Verification

- 静态：Step 4 全过；旧函数名 0 命中。
- 行为：Step 5 的 25 项加加载冒烟全过，其中 `U` 覆盖默认线路、列表选线路（含 owner 截图线路）、手改解锁、手敲命中线路再锁定、Tab 跳过、自定义不变。
- 440 的既有 24 项在同一脚本里照跑，证明目录回显没有被连带影响。

## Done criteria

- [x] 原型里只剩 `syncProtocol()` 一个函数负责协议启用与否，`lockProtocol`、`applyProtocol`、`unlockProtocol` 0 命中。
- [x] 11 家内置服务商选定后协议即禁用，值为默认线路的协议。
- [x] 从列表选任意线路（OpenAI 或 Anthropic）后协议禁用，值为该线路的协议。
- [x] 手改成非登记地址后启用且可改；手敲成登记地址后重新锁定。
- [x] 自定义服务商的协议仍为空、启用、必选（不选直接保存出现内联提示）。
- [x] 说明文案与行为一致。
- [x] 验收脚本 `PASS: 25 checks + 1 load smoke`，控制台 0 错误、0 网络请求。
- [x] 只改 Files to change 列出的文件，生产代码与主树原型零改动。

## STOP conditions

- Drift check 任一哈希不符，或 worktree 里出现别的未提交改动。
- 需要改生产代码、主树原型或新增依赖才能完成。
- 本机 Chrome 验收不可用，或 `U` 的任一断言失败且原因不在原型范围内。
- 发现某家内置服务商的默认地址不等于它 `endpoints[0].url`（这会让「选定即禁用」对该家不成立；此时停下报告是哪一家，不要顺手改服务商数据）。

## Maintenance notes

- 这条规则取代计划 434 裁决 8 在原型里的「只锁 Anthropic」部分；生产表单仍是旧行为，同步需另立计划。
- 对应关系继续硬编码在 `pkg/config/provider_registry.go`；原型的 `providers[]` 是它的手写演示子集，新增线路时两边都要改。
- 地址比较是全等：带尾随空格的地址算「另一个地址」，会解锁。

## Implementation Status

**Verdict**: COMPLETE（执行者自审通过，无偏差）
**Where**: 已合并。worktree 分支 `440-prototype-model-catalog-echo` rebase 到 dev 后 ff-only 落 dev `2ef8ef68`（提交 `e4120096`、`69d0054e`、`2ef8ef68`，含 440 的两个提交与本计划的原型改动），未 push；worktree 与同名分支暂保留。

### 任务完成情况

| Step | 状态 | 结果 |
|---|---|---|
| 1 基线复核 | 完成 | HEAD `a517c23f`；只有原型文件一个 ` M`；两个哈希与计划一致 |
| 2 原型改为按地址判定 | 完成 | 三个旧函数换成 `syncProtocol()`（1 处定义、4 处调用），旧函数名 0 命中；过期注释与说明文案已改 |
| 3 验收脚本加用例 `U` | 完成 | 新增 66 行，末行用例数动态计算 |
| 4 静态验证 | 完成 | `git diff --check` 0、主脚本与验收脚本 `node --check` 0、行尾空白干净、生成器 `889 models`、CSP 断言通过 |
| 5 本机 Chrome 验收 | 完成 | `PASS: 25 checks + 1 load smoke`，退出码 0，控制台 0 错误、0 网络请求 |
| 6 收尾 | 完成 | worktree 只有原型与验收脚本两个 ` M`；未提交 |

### 验证结果

- 用例 `U` 的实测状态：11 家内置服务商选定后协议均禁用（minimax 为 `anthropic`，其余 `openai`）；从列表选 `https://open.bigmodel.cn/api/anthropic` 得 `anthropic` 禁用；选 `https://open.bigmodel.cn/api/coding/paas/v4`（owner 截图的线路）得 `openai` 禁用；地址末尾加一个字符后启用且值仍为 `openai`，可改成 `responses`；手敲成登记线路后重新锁定为 `anthropic`；Tab 从线路箭头跳到 `api-key`；自定义为空且启用。
- 截图 `440-U-coding-plan-openai.png`：owner 截图的场景里协议下拉文字变灰、箭头变暗。
- 评审方独立探针 3 组：自定义不选协议直接保存出现「请选择接口协议。」并标红；MiniMax 默认线路锁定为 `anthropic`，改地址后启用且值保留，删回登记线路后重新锁定；从锁定的服务商切到自定义后释放。控制台 0 错误。
- 探针第一次运行有一处失败，原因是探针自身敲了两个字符只退格了一个，剩下带尾斜杠的地址不是登记线路，解锁是正确行为；修正探针后通过，不是产品缺陷。

### 偏差与说明

- 无范围偏差。计划 Step 5 允许在 worktree 缺依赖时把 `FOREBRAIN_REPO` 指向主 checkout，执行时直接设置，只用于解析 `@playwright/test`，页面仍取 worktree 里的原型。
- 生产表单未改：仍是只锁 Anthropic 线路、带「选择接口协议」占位行。主树原型在合并前仍是基线版本。

### 执行后 owner 追加的原型修改（2026-12-05，同一 worktree，未提交）

1. **自定义服务商的接口协议改为可选可输。** owner 原话：「自定义服务商的接口协议要改成既可以手动输入，也可以从三种协议中选择」「可能是自定义的接口路径，必须支持用户可以手动输入，最后的llm接口地址就是接口地址拼接自定义接口路径的地址」。自定义时接口协议是可输入的组合框：列表三项显示协议名和路径（`/chat/completions`、`/v1/messages`、`/responses`），选中写入路径；也可手输任意以 `/` 开头的路径，请求地址即接口地址拼上该路径。空值提示「请选择或输入接口协议。」，不以 `/` 开头提示「接口协议必须是以 / 开头的路径。」。内置服务商仍是原生下拉，已登记线路照旧锁定。结构与样式复用「接口地址」的组合框；验收脚本用例 `U` 的自定义一步改为断言组合框，新增用例 `V`。
2. 验证：静态门禁全过；本机 headed Chrome `PASS: 26 checks + 1 load smoke`；目检列表打开与手输 `/v1/chat/completions` 两张截图正常。验收脚本第一次运行有用例失败，原因是「点击列表外部」选了被列表盖住的模型名称输入框，换成页面标题后通过，不是产品缺陷。
3. owner 曾要求初始化时不默认选中第一项，随后撤回，原型保持默认选中第一项。

### 未做与遗留

- 生产表单与原型的新行为同步，需另立计划。
- 对应关系继续硬编码在 `pkg/config/provider_registry.go`（owner 裁决），原型 `providers[]` 是手写演示子集。
