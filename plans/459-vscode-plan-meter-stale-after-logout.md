# Plan 459: VS Code 账号页退出登录后不再残留额度行

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan
> in `plans/README.md` — unless a reviewer dispatched you and told you
> maintain the index.
>
> **Drift check (run first)**: `git ls-files --error-unmatch editors/vscode/webview/src/components/settings/AccountSettingsPage.vue`
> 成功后，`git diff --stat a55d086e -- editors/vscode/webview/src/components/settings` 与
> `git status --porcelain -- editors/vscode/webview/src/components/settings`；任一 in-scope 文件有未提交改动，
> 或与下文「Current state」摘录不一致即 STOP。

## Status

- **Priority**: P2
- **Effort**: S
- **Risk**: LOW
- **Depends on**: plan 449（MiniMax M 计划登录；写就时为 dev `a55d086e` 上的未提交工作区改动）已提交到 dev
- **Category**: bug
- **Planned at**: commit `a55d086e`, 2026-12-07（含当时未提交的 plan 449 工作区改动）

## Why this matters

plan 449 给 VS Code 账号页每行加了「计划剩余额度」一行（`5h 58% · 周 ∞`）。装它的 `usages` 表只会增长：
退出登录后列表会重读、行的状态变成未登录，但旧行的额度数字仍留在表里，于是**已退出的账号下面继续显示上一账号的用量**，
直到重开页面；换账号登录时也会先显示上一账号的数字。额度行是装饰，装饰不能比它旁边的账号行更「真」。

## Current state

- `editors/vscode/webview/src/components/settings/AccountSettingsPage.vue` — 账号页；写就时相关代码（134–175 行）：

```ts
/** The plan meter of each service that meters one, per id. Read after the
 *  list, one request per signed-in row, and absent when the read fails: the
 *  meter is a decoration on a row whose account line is already true. */
const usages = ref<Record<string, SubscriptionUsage>>({})
...
async function loadUsage(row: SubscriptionRow): Promise<void> {
  if (row.state !== 'usable') return
  try {
    const read = await forebrainApi.subscriptionUsage(row.id)
    if (!read.supported || !read.signedIn || !read.windows.length) return
    usages.value = { ...usages.value, [row.id]: read }
  } catch {
    // A vendor that will not answer leaves the row without a meter.
  }
}
...
async function load(): Promise<void> {
  loading.value = true
  error.value = ''
  try {
    subscriptions.value = await forebrainApi.subscriptions()
    // One read per signed-in row, beside the list: a row's meter arriving late
    // must never hold the page.
    for (const row of subscriptions.value) void loadUsage(row)
  } catch (cause) {
    error.value = getErrorMessage(cause)
  } finally {
    loading.value = false
  }
}
...
async function confirmLogout(): Promise<void> {
  const row = logoutRow.value
  logoutRow.value = null
  if (!row) return
  try {
    await forebrainApi.logoutSubscription(row.id)
  } catch (cause) {
    if (cause instanceof GatewayHttpError && cause.payload?.externalLogin) {
      notices.value = { ...notices.value, [row.id]: t('models.logoutExternal') }
      await load()
      return
    }
    notices.value = { ...notices.value, [row.id]: t('models.logoutFailed') }
    return
  }
  notices.value = { ...notices.value, [row.id]: '' }
  await load()
}
```

  `usages` 在整个文件里只有第 171 行这一处写入（只增不删）。

- `editors/vscode/webview/src/components/settings/AccountRow.vue:27` — 行组件，有值就画：
  `<span v-if="usageText" class="acct-usage" :data-testid="`acct-usage-${subscription.id}`">`。
  行的登录状态由 `subscription.state`（`'usable'` 为已登录）决定；模板（12–34 行）里有
  `data-testid="acct-logout-${subscription.id}"` 的退出按钮。
- `AccountSettingsPage.vue:54` 把 `:usage="usages[row.id]"` 传给每一行。
- 测试样式：`AccountSettingsPage.test.ts` 写就时 200–214 行是退出登录的既有用例——
  `vi.spyOn(forebrainApi, 'logoutSubscription').mockResolvedValue(undefined)` →
  `await wrapper.get('[data-testid="acct-logout-chatgpt"]').trigger('click')` →
  `await wrapper.get('[data-testid="logout-confirm"]').trigger('click')` → `flushPromises()`。
  额度行的既有用例是「shows the plan meter on a row that reports one」：
  `vi.spyOn(forebrainApi, 'subscriptions').mockResolvedValue([subscription({ id: 'minimax-mplan', name: 'MiniMax M Plan', state: 'usable', account: { name: 'me@example.test' } })])`、
  `vi.spyOn(forebrainApi, 'subscriptionUsage').mockResolvedValue({ supported: true, signedIn: true, windows: [...] })`、
  `mountPage()`、`flushPromises()`、断言 `[data-testid="acct-usage-minimax-mplan"]` 的文本。
- 仓库惯例：UI 新增元素不写说明文案、不加图标/边框/底色（owner 2026-12-07 规则）；本计划只动数据，不动模板与样式。
- 提交信息：Conventional Commits＋DCO（`git commit -s`）。

## Commands you will need

| Purpose | Command | Expected on success |
|---|---|---|
| Typecheck | `cd frontend && corepack pnpm --filter @forebrain/vscode-webview typecheck` | exit 0（CI 的 `scripts/verify-vscode-ext.sh` 走的就是这条路；不要在 `editors/vscode/webview/` 里直接 `pnpm`，那里的 `catalog:` 依赖解析不了） |
| Tests | `cd frontend && corepack pnpm --filter @forebrain/vscode-webview test` | 全部通过（写就时 13 文件 / 177 例） |
| 单文件 | `cd frontend && corepack pnpm --filter @forebrain/vscode-webview exec vitest run src/components/settings/AccountSettingsPage.test.ts` | 全部通过 |

## Scope

**In scope**：
- `editors/vscode/webview/src/components/settings/AccountSettingsPage.vue`
- `editors/vscode/webview/src/components/settings/AccountSettingsPage.test.ts`

**Out of scope**：
- `AccountRow.vue`（模板与 `usageText` 不动）、`settings.css`。
- 网页端 `frontend/src/components/models/SubscriptionLoginFlow.vue`（它退出后整条账号栏随 `current = null` 消失，没有这个问题）。
- 终端 `pkg/tui/setup.go`（另见 plan 460）。

## Git workflow

- 在 `.worktrees/459-vscode-plan-meter` 隔离 worktree 里做（从 dev HEAD 建）。
- 一个提交：`fix(vscode): drop the plan meter once its row is signed out`，DCO `git commit -s`。
- **不要** merge 进 dev、不要 push。若 operator 禁止提交，保留未提交改动并说明。

## Steps

### Step 1: `load()` 按仍登录的行裁剪 `usages`

`AccountSettingsPage.vue` 的 `load()`，在 `subscriptions.value = await forebrainApi.subscriptions()` 之后、
发起 `loadUsage` 之前插入：

```ts
    // A row that is no longer signed in must not keep the meter it read while
    // it was: the list is the truth about who is signed in, the meter only
    // decorates a row that is.
    const usable = new Set(subscriptions.value.filter((row) => row.state === 'usable').map((row) => row.id))
    usages.value = Object.fromEntries(Object.entries(usages.value).filter(([id]) => usable.has(id)))
```

**Verify**: `cd frontend && corepack pnpm --filter @forebrain/vscode-webview typecheck` → exit 0。

### Step 2: 迟到的读回写前再核对一次

`loadUsage(row)` 的 `row` 是发起时的快照；它在退出登录之后才返回时会把裁掉的行又写回去。把写回改成以最新列表为准：

```ts
    const read = await forebrainApi.subscriptionUsage(row.id)
    if (!read.supported || !read.signedIn || !read.windows.length) return
    // The list may have been reread while this read was in flight (a sign-out
    // on this page): only a row that is still signed in keeps its meter.
    if (subscriptions.value.find((entry) => entry.id === row.id)?.state !== 'usable') return
    usages.value = { ...usages.value, [row.id]: read }
```

**Verify**: 同 Step 1 的 typecheck → exit 0。

### Step 3: 测试——退出登录后额度行消失

在 `AccountSettingsPage.test.ts` 的「shows the plan meter on a row that reports one」之后新增用例
（照 200–214 行的退出登录写法）：

```ts
  it('drops the plan meter once its row is signed out', async () => {
    const rows = [
      subscription({ id: 'minimax-mplan', name: 'MiniMax M Plan', state: 'usable', account: { name: 'me@example.test' } }),
    ]
    const list = vi.spyOn(forebrainApi, 'subscriptions').mockImplementation(async () => rows.map((row) => ({ ...row })))
    vi.spyOn(forebrainApi, 'subscriptionUsage').mockResolvedValue({
      supported: true,
      signedIn: true,
      windows: [{ kind: 'interval', remaining_percent: 58, unlimited: false }],
    })
    vi.spyOn(forebrainApi, 'logoutSubscription').mockImplementation(async () => {
      rows[0] = { ...rows[0], state: 'missing', account: undefined } // 按该测试文件里 subscription() 工厂允许的未登录状态写
    })

    const wrapper = mountPage()
    await flushPromises()
    expect(wrapper.find('[data-testid="acct-usage-minimax-mplan"]').exists()).toBe(true)

    await wrapper.get('[data-testid="acct-logout-minimax-mplan"]').trigger('click')
    await wrapper.get('[data-testid="logout-confirm"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-testid="acct-usage-minimax-mplan"]').exists()).toBe(false)
  })
```

`subscription()` 工厂与未登录状态的取值（`'missing'` 还是别的）以该测试文件顶部与 `@/lib/api` 的
`SubscriptionRow.state` 类型为准——先读再用，不要猜。

**Verify**: 单文件命令 → 全部通过，含新用例。然后把 Step 1 的裁剪临时注释掉再跑一次，新用例必须 **FAIL**；
恢复后必须通过（证明用例钉住了行为；最终提交里裁剪存在）。

### Step 4: 门禁

**Verify**: Typecheck 行 exit 0；Tests 行全部通过；`git status --porcelain` 只有 Scope 内 2 个文件。

## Test plan

- 新用例「drops the plan meter once its row is signed out」：退出登录后行仍在列表、额度行必须消失。
- 既有用例「shows the plan meter on a row that reports one」「draws no meter when the plan does not report one」保持通过。
- Verification：Tests 行命令 → 全部通过。

## Done criteria

- [ ] Typecheck 行命令 exit 0
- [ ] Tests 行命令全部通过；`grep -n "drops the plan meter once its row is signed out" editors/vscode/webview/src/components/settings/AccountSettingsPage.test.ts` 有命中
- [ ] `grep -n "state !== 'usable'" editors/vscode/webview/src/components/settings/AccountSettingsPage.vue` 至少 2 处（`loadUsage` 入口与回写前）
- [ ] `git status --porcelain` 只有 Scope 内文件
- [ ] `plans/README.md` 本计划状态行已更新

## STOP conditions

- `git ls-files --error-unmatch editors/vscode/webview/src/components/settings/AccountSettingsPage.vue` 成功但文件里没有 `const usages = ref<Record<string, SubscriptionUsage>>({})`（plan 449 的这部分已被改写）。
- `SubscriptionRow.state` 没有可表示「未登录」的取值，或既有用例无法在不动 Scope 外文件的前提下表达「退出后重读列表」。
- 某步验证在合理修正后仍失败两次。
- 修复需要动 `AccountRow.vue`、`settings.css` 或 `frontend/`。

## Maintenance notes

- 评审重点：Step 2 的回写前核对是否真的以 `subscriptions.value` 的最新状态为准；新用例的「注释掉必须 FAIL」证据是否跑过。
- 以后若账号页改成实时推送状态（而不是重读列表），Step 1 的裁剪点要跟着挪到状态更新处。
- 延后：网页端同类「迟到响应覆盖」在 `loadOffers` 里本来就存在（offers 也没有请求序号），与现状一致，不在本计划内。

## Implementation Status

- **Verdict**: APPROVE（2026-12-07 `execute`，advisor 复核执行器 `general-purpose`）。
- **Worktree**: `.worktrees/459-vscode-plan-meter`／分支同名，起点 dev `f5ef76f4`；提交 `d86fccce`（2 文件，+29 测试／+8 实现）。已 `--no-ff` 并入 dev（合并提交 `c25ea45c`），未 push。
- **advisor 亲跑**: `cd frontend && corepack pnpm --filter @forebrain/vscode-webview typecheck` exit 0；同 filter 的 `test` → 13 文件 / 178 例全过（基线 177＋新用例 1）；`grep -n "drops the plan meter once its row is signed out"` 命中；`AccountSettingsPage.vue` 里 `state !== 'usable'` 2 处（`loadUsage` 入口与回写前）。
- **执行器报告（advisor 未复跑）**: 把 Step 1 的裁剪临时注释掉后单文件 vitest `1 failed | 14 passed`，失败断言是 `acct-usage-minimax-mplan` 的 `expected true to be false`；恢复后通过。
- **偏差/边界**: `SubscriptionRow.state` 实为 `string`（取值写在 `frontend/src/lib/api.ts` 的 doc 注释里，不是字面量联合），新用例按本文件既有写法用 `state: 'missing'`；Step 2 的回写前核对没有独立用例——签出后 `row.state !== 'usable'` 已在入口挡住重读，计划只要求 Step 1 的负证。
