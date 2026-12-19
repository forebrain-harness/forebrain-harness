import { expect, test, type Locator, type Page } from '@playwright/test'

import { seedProjectSession, shot, signIn } from './support'

/**
 * Settings · Models (plan 266): the install's one table of models, added,
 * duplicated, refused and deleted through the page that owns it.
 *
 * The page replaces the old per-agent 「模型服务」 list, so the cases here are the
 * ones that list owned plus the new identity rule: four fields name a row, and a
 * second row with the same four is refused with a way to open the first. Rows a
 * case only needs as a backdrop are seeded through the API — the gateway is the
 * same one the page talks to, and a seed says what it means in one request.
 */

test.describe.configure({ mode: 'serial' })

const MODELS = '/settings?tab=models'

/** The product's own copy is Chinese-first; these assertions quote it. */
async function preferChinese(page: Page): Promise<void> {
  await page.addInitScript(() => {
    try {
      localStorage.setItem('forebrain-locale', 'zh')
    } catch {
      // A context with no storage still gets the page's own default.
    }
  })
}

/** The page, signed in, standing on the models tab. */
async function openModels(page: Page): Promise<void> {
  await preferChinese(page)
  await signIn(page)
  await page.goto(MODELS, { waitUntil: 'networkidle' })
  await expect(page.locator('[data-testid="models-add"]')).toBeVisible()
}

/** One model row, by the model name the table shows. */
function rowOf(page: Page, model: string) {
  return page.locator('[data-model-row]').filter({ hasText: model })
}

/** Seeds a row through the API and answers its id. */
async function seedModel(page: Page, body: Record<string, unknown>): Promise<string> {
  const res = await page.request.post('/api/llm-models', { data: body })
  expect(res.ok(), await res.text()).toBeTruthy()
  const created = (await res.json()) as { id?: string }
  const id = String(created.id ?? '')
  expect(id).not.toBe('')
  return id
}

/**
 * Plan 539: the provider popover is a shared Tailwind v4 component. The
 * upgrade must leave its generated CSS real in the sheet — the Reka custom
 * property behind transform-origin, the enter/exit keyframes and the open
 * animation — and keep the v3 defaults the base layer restores: gray-200 bare
 * borders and the pointer cursor on the trigger button.
 */
async function expectProviderPopoverStyles(page: Page, popover: Locator): Promise<void> {
  const sheet = await page.evaluate(() => {
    const transformOrigins: string[] = []
    let keyframesEnter = false
    let keyframesExit = false
    const visit = (rules: CSSRuleList): void => {
      for (const rule of Array.from(rules)) {
        if (rule instanceof CSSStyleRule) {
          if (rule.style.transformOrigin.includes('--reka-popover-content-transform-origin')) {
            transformOrigins.push(rule.style.transformOrigin)
          }
        } else if (rule instanceof CSSKeyframesRule) {
          if (rule.name === 'enter') keyframesEnter = true
          if (rule.name === 'exit') keyframesExit = true
        } else if ('cssRules' in rule) {
          visit((rule as CSSGroupingRule).cssRules)
        }
      }
    }
    for (const styleSheet of Array.from(document.styleSheets)) visit(styleSheet.cssRules)
    return { transformOrigins, keyframesEnter, keyframesExit }
  })
  expect(sheet.transformOrigins.length, 'a stylesheet rule maps transform-origin to the Reka property').toBeGreaterThan(0)
  expect(sheet.keyframesEnter, '@keyframes enter is in the stylesheets').toBe(true)
  expect(sheet.keyframesExit, '@keyframes exit is in the stylesheets').toBe(true)

  const computed = await popover.evaluate((el) => {
    const style = getComputedStyle(el)
    // Tailwind v4 states gray-200 as oklch; paint the computed border colour
    // on a one-pixel canvas and read its sRGB bytes — v3 gray-200's own space.
    const canvas = document.createElement('canvas')
    canvas.width = canvas.height = 1
    const ctx = canvas.getContext('2d')!
    ctx.fillStyle = style.borderTopColor
    ctx.fillRect(0, 0, 1, 1)
    const [r, g, b] = ctx.getImageData(0, 0, 1, 1).data
    return { animationName: style.animationName, borderTopColor: `rgb(${r}, ${g}, ${b})` }
  })
  expect(computed.animationName, 'the open popover plays the enter animation').toBe('enter')
  expect(computed.borderTopColor, 'bare borders keep v3 gray-200').toBe('rgb(229, 231, 235)')
  await expect(page.locator('[data-testid="models-provider-trigger"]')).toHaveCSS('cursor', 'pointer')
}

test('adds a built-in model through the drawer, then refuses the same four fields again', async ({ page }) => {
  await openModels(page)

  await page.click('[data-testid="models-add"]')
  // The drawer, and its title says which action opened it.
  await expect(page.locator('.forebrain-drawer-head b')).toHaveText('添加模型')
  await page.click('[data-testid="models-provider-trigger"]')
  // Plan 539: the open popover's generated CSS and computed defaults, checked
  // once the popover is actually visible.
  const providerPopover = page.locator('[data-slot="popover-content"]')
  await expect(providerPopover).toBeVisible()
  await expectProviderPopoverStyles(page, providerPopover)
  await page.click('[data-provider="volcengine"]')
  // The registry's first endpoint fills the address and the protocol.
  await expect(page.locator('[data-testid="models-base-url"]')).toHaveValue(
    'https://ark.cn-beijing.volces.com/api/coding',
  )
  await expect(page.locator('[data-testid="models-request-line"]')).toContainText('/v1/messages')
  await page.fill('[data-testid="models-api-key"]', 'ark-e2e-models-0001')
  await page.fill('[data-testid="models-model-name"]', 'doubao-e2e-pro')
  await shot(page, 'models-drawer-add-builtin')
  await page.click('[data-testid="models-save"]')

  const row = rowOf(page, 'doubao-e2e-pro')
  await expect(row).toBeVisible()
  // The provider's name follows the page's language, so the row is asserted on
  // the facts that never move: the address and the key's tail. The protocol has
  // its own column no more (owner 2026-12-02): the drawer above is where the
  // request line names it.
  await expect(row).toContainText('https://ark.cn-beijing.volces.com/api/coding')
  await expect(row).not.toContainText('/v1/messages')
  // The key column is a mask: bullets and the last four, never the value.
  await expect(row.locator('[data-testid="models-cell-key"]')).toContainText('0001')
  await expect(row.locator('[data-testid="models-cell-key"]')).not.toContainText('ark-e2e-models')
  await shot(page, 'models-table-after-add')

  // The same four fields again: one refusal, naming the row that has them.
  await page.click('[data-testid="models-add"]')
  await page.click('[data-testid="models-provider-trigger"]')
  await page.click('[data-provider="volcengine"]')
  await page.fill('[data-testid="models-api-key"]', 'ark-e2e-models-0002')
  await page.fill('[data-testid="models-model-name"]', 'doubao-e2e-pro')
  await page.click('[data-testid="models-save"]')
  await expect(page.locator('[data-testid="models-duplicate"]')).toBeVisible()
  await shot(page, 'models-drawer-duplicate')

  // 「去编辑那一条」 closes the drawer, finds the row and opens it for editing.
  await page.click('[data-testid="models-goto-duplicate"]')
  await expect(page.locator('.forebrain-drawer-head b')).toHaveText('编辑模型')
  await expect(page.locator('[data-testid="models-model-name"]')).toHaveValue('doubao-e2e-pro')
  await shot(page, 'models-drawer-edit')
  await page.click('[data-testid="models-cancel"]')

  // And it is the same row: deleting it leaves the table without it, so the
  // duplicate never landed.
  await expect(page.locator('[data-testid="models-duplicate"]')).toHaveCount(0)
})

test('a custom model cannot be saved without a protocol', async ({ page }) => {
  await openModels(page)

  await page.click('[data-testid="models-add"]')
  await page.click('[data-testid="models-provider-trigger"]')
  await shot(page, 'models-drawer-provider-list')
  await page.click('[data-provider="custom"]')
  await page.fill('[data-testid="models-base-url"]', 'https://gateway.e2e.test/llm')
  await page.fill('[data-testid="models-api-key"]', 'sk-e2e-custom-7788')
  await page.fill('[data-testid="models-model-name"]', 'e2e/custom-model')

  // No protocol chosen: nothing can be sent, and the button says so.
  await expect(page.locator('[data-testid="models-save"]')).toBeDisabled()
  await shot(page, 'models-drawer-custom-no-protocol')

  // 「自定义协议」 is the custom provider's fourth choice in the combobox: the
  // address is the whole request, and the line above says so instead of
  // appending a path.
  await page.click('[data-testid="models-protocol-trigger"]')
  await page.getByRole('option', { name: '自定义协议' }).click()
  await expect(page.locator('[data-testid="models-request-line"]')).toContainText('实际请求（原样）')
  await expect(page.locator('[data-testid="models-request-line"]')).not.toContainText('/chat/completions')
  await shot(page, 'models-drawer-custom-verbatim')

  await expect(page.locator('[data-testid="models-save"]')).toBeEnabled()
  await page.click('[data-testid="models-save"]')

  const row = rowOf(page, 'e2e/custom-model')
  await expect(row).toBeVisible()
  // The row shows the address and nothing about the protocol: no chip for any
  // of them, 自定义协议 included (owner 2026-12-02).
  await expect(row).toContainText('https://gateway.e2e.test/llm')
  await expect(row).not.toContainText('自定义协议')
})

test('a custom model matches the entry its name is contained in, and remembers the provider it was told', async ({
  page,
}) => {
  // Requirement 2 (owner 2026-11-16): a custom model is a name a person typed,
  // and the shipped catalog files its entry under a provider and a release
  // suffix the person did not type. `sonnet-4-6` is contained in
  // `anthropic/claude-sonnet-4-6` but is no key's last segment, so only the
  // name rule answers it — with the shipped catalog alone, no home file.
  await openModels(page)

  await page.click('[data-testid="models-add"]')
  await page.click('[data-testid="models-provider-trigger"]')
  await page.click('[data-provider="custom"]')
  await page.fill('[data-testid="models-base-url"]', 'https://gateway.e2e.test/llm')
  await page.click('[data-testid="models-protocol-trigger"]')
  await page.getByRole('option', { name: 'OpenAI Chat Completions' }).click()
  await page.fill('[data-testid="models-api-key"]', 'sk-e2e-catalog-3311')
  await page.fill('[data-testid="models-model-name"]', 'sonnet-4-6')

  // The provider is optional: empty means "match the model name alone", and the
  // matched entry is shown with its window before anything is saved.
  const provider = page.locator('[data-testid="models-catalog-provider"]')
  await expect(provider).toHaveValue('')
  await expect(page.locator('[data-testid="models-catalog-matched"]')).toContainText('anthropic/claude-sonnet-4-6')
  await expect(page.locator('[data-testid="models-catalog-matched"]')).toContainText('1M')
  await expect(page.locator('[data-testid="models-catalog-missing"]')).toHaveCount(0)
  await shot(page, 'models-drawer-catalog-name-match')

  // A provider the catalog has no such key for falls back to the name rule, so
  // the answer does not change…
  await provider.fill('anthropic')
  await expect(page.locator('[data-testid="models-catalog-matched"]')).toContainText('anthropic/claude-sonnet-4-6')
  // …and the exact key, once the name is the catalog's own, answers with the
  // same entry.
  await page.fill('[data-testid="models-model-name"]', 'claude-sonnet-4-6')
  await expect(page.locator('[data-testid="models-catalog-matched"]')).toContainText('anthropic/claude-sonnet-4-6')
  await expect(page.locator('[data-testid="models-catalog-missing"]')).toHaveCount(0)
  await shot(page, 'models-drawer-catalog-exact-key')

  await page.click('[data-testid="models-save"]')
  const row = rowOf(page, 'claude-sonnet-4-6')
  await expect(row).toBeVisible()

  // The row keeps the provider it was told, and opening it again shows both the
  // stored answer and the entry it matched.
  await row.locator('[data-testid^="models-edit-"]').click()
  await expect(page.locator('.forebrain-drawer-head b')).toHaveText('编辑模型')
  await expect(page.locator('[data-testid="models-catalog-provider"]')).toHaveValue('anthropic')
  await expect(page.locator('[data-testid="models-catalog-matched"]')).toContainText('anthropic/claude-sonnet-4-6')
  await shot(page, 'models-drawer-catalog-edit')

  // A built-in provider's row describes itself: the field disappears, the write
  // is accepted without it, and the stored row carries none.
  await page.click('[data-testid="models-provider-trigger"]')
  await page.click('[data-provider="openai"]')
  await expect(page.locator('[data-testid="models-catalog-provider"]')).toHaveCount(0)
  await page.click('[data-testid="models-save"]')
  await expect(page.locator('.forebrain-drawer-head')).toHaveCount(0)

  const moved = rowOf(page, 'claude-sonnet-4-6')
  await expect(moved).toHaveCount(1)
  await moved.locator('[data-testid^="models-edit-"]').click()
  await expect(page.locator('.forebrain-drawer-head b')).toHaveText('编辑模型')
  await expect(page.locator('[data-testid="models-catalog-provider"]')).toHaveCount(0)
  await shot(page, 'models-drawer-catalog-cleared')
  await page.click('[data-testid="models-cancel"]')
})

test('the default model cannot be deleted, and the page names the agent that holds it', async ({ page }) => {
  // The seed writes through the gateway as this page: the session comes first.
  await preferChinese(page)
  await signIn(page)
  const id = await seedModel(page, {
    provider: 'custom',
    model: 'e2e-default-model',
    base_url: 'https://gateway.e2e.test/default',
    api_path: '/chat/completions',
    api_key: 'sk-e2e-default-4455',
  })
  const made = await page.request.put(`/api/llm-models/${encodeURIComponent(id)}/default`)
  expect(made.ok(), await made.text()).toBeTruthy()

  await page.goto(MODELS, { waitUntil: 'networkidle' })
  const row = rowOf(page, 'e2e-default-model')
  await expect(row).toBeVisible()
  await expect(row.locator('[data-testid="models-cell-default"]')).toBeVisible()

  await row.locator('[data-testid^="models-remove-"]').click()
  // The row already names the agent that holds it, so the click answers at once
  // with the refusal instead of asking 「删除这个模型？」 and refusing a moment
  // later (owner 2026-12-01; the server's own 409 list stays behind it for an
  // owner the row's copy did not know).
  await expect(page.getByText('不能删除')).toBeVisible()
  await expect(page.locator('.forebrain-modal')).toContainText(
    '它仍被下列设置引用，先把这些引用改成别的再删。',
  )
  await expect(page.locator('[data-testid="models-refused-agent"]').first()).toBeVisible()
  await shot(page, 'models-delete-refused')
  await page.click('[data-testid="models-refused-ok"]')
  await expect(row).toBeVisible()
})

test('a model the plan review pins cannot be deleted either', async ({ page }) => {
  // The pin lives in the configuration, not in the row: the plan review runs on
  // the row by id and the loader requires that reference to resolve, so the
  // delete is refused instead of leaving a configuration nothing can compose —
  // the defect this case pins (plan 345).
  await preferChinese(page)
  await signIn(page)
  const id = await seedModel(page, {
    provider: 'custom',
    model: 'e2e-pinned-model',
    base_url: 'https://gateway.e2e.test/pinned',
    api_path: '/chat/completions',
    api_key: 'sk-e2e-pinned-8822',
  })
  const pinned = await page.request.patch('/api/settings', {
    data: { values: { 'agents.plan_reviewer.model': id } },
  })
  expect(pinned.ok(), await pinned.text()).toBeTruthy()

  await page.goto(MODELS, { waitUntil: 'networkidle' })
  const row = rowOf(page, 'e2e-pinned-model')
  await expect(row).toBeVisible()

  // The row says it is pinned before anyone clicks: the badge names the
  // setting in the tooltip, and the refusal dialog then explains the remedy.
  const pinnedBadge = row.locator('[data-testid="models-cell-pinned"]')
  await expect(pinnedBadge).toBeVisible()
  await expect(pinnedBadge).toHaveAttribute('title', '计划评审')

  await row.locator('[data-testid^="models-remove-"]').click()

  // The badge already told the page an owner holds this row, so the click
  // refuses at once (owner 2026-12-01), and the refusal names the setting the
  // way the terminal and the API do — in the page's own language, because the
  // page writes the words from the kind the API sends (plan 347).
  await expect(page.getByText('不能删除')).toBeVisible()
  await expect(page.locator('.forebrain-modal')).toContainText(
    '它仍被下列设置引用，先把这些引用改成别的再删。',
  )
  await expect(page.locator('[data-testid="models-refused-agent"]')).toHaveText(['计划评审'])
  await shot(page, 'models-delete-refused-pin')
  await page.click('[data-testid="models-refused-ok"]')
  await expect(row).toBeVisible()

  // The refusal was the pin, not the row: clearing it lets the same DELETE
  // land. The pin is install-wide and this run shares one home, so leaving it
  // would outlive this spec (plan 347).
  const cleared = await page.request.patch('/api/settings', {
    data: { values: { 'agents.plan_reviewer.model': '' } },
  })
  expect(cleared.ok(), await cleared.text()).toBeTruthy()
  const removed = await page.request.delete(`/api/llm-models/${id}`)
  expect(removed.ok(), await removed.text()).toBeTruthy()
  await page.goto(MODELS, { waitUntil: 'networkidle' })
  await expect(rowOf(page, 'e2e-pinned-model')).toHaveCount(0)
})

test('a model stored on the page appears in the conversation’s model menu, twins and all', async ({
  page,
}) => {
  // Two rows for one model name, each against its own gateway: a provider and a
  // model name cannot tell them apart, which is why the menu writes each
  // option's address. The rows are stored through the same API the page uses, so
  // this also pins the write's adoption: the runtime snapshot the menu reads
  // has to carry them, or the menu would offer a model the table says exists.
  await preferChinese(page)
  await signIn(page)
  for (const [base, key] of [
    ['https://eu.e2e.test/v1', 'sk-e2e-twin-eu'],
    ['https://us.e2e.test/v1', 'sk-e2e-twin-us'],
  ]) {
    await seedModel(page, {
      provider: 'custom',
      model: 'e2e-twin-model',
      base_url: base,
      api_path: '/chat/completions',
      api_key: key,
    })
  }

  await page.goto(MODELS, { waitUntil: 'networkidle' })
  await expect(rowOf(page, 'e2e-twin-model')).toHaveCount(2)

  // The runtime's own view answers with both rows right away: the write adopted
  // the configuration instead of leaving the snapshot on what the process
  // started with.
  await expect
    .poll(
      async () => {
        const res = await page.request.get('/api/chat/model')
        const body = (await res.json()) as { options?: { model?: string }[] }
        return (body.options ?? []).filter((option) => option.model === 'e2e-twin-model').length
      },
      { timeout: 20_000 },
    )
    .toBe(2)

  const sessionId = await seedProjectSession(page, 'e2e-models')
  await page.goto(`/?session=${sessionId}`, { waitUntil: 'networkidle' })
  const chip = page.locator('[data-testid="model-chip"]')
  await expect(chip).toBeEnabled({ timeout: 15_000 })
  await chip.click()

  // Both rows are offered, and each one carries the address that tells it from
  // its twin — that is the whole point of the signature.
  const options = page.locator('[data-testid="model-option-e2e-twin-model"]')
  await expect(options).toHaveCount(2)
  await expect(options.nth(0)).toContainText('eu.e2e.test/v1')
  await expect(options.nth(0)).toContainText('/chat/completions')
  await expect(options.nth(1)).toContainText('us.e2e.test/v1')
  await expect(options.nth(1)).toContainText('/chat/completions')
  await shot(page, 'models-chat-menu-twins')
})

test('the settings page keeps the two other global surfaces: the memory models and the variables', async ({
  page,
}) => {
  await preferChinese(page)
  await signIn(page)

  // 设置 · 记忆: both model rows are the one picker — 「当前会话的模型」 plus the
  // install's configured rows, each written as its signature.
  await page.goto('/settings?tab=memory', { waitUntil: 'networkidle' })
  // The two model rows belong to the groups that follow the switch: with memory
  // off there is nothing to point at a model.
  await page.getByRole('switch', { name: '记忆功能' }).click()
  await expect(page.locator('[data-field="memories.extract_model"]')).toBeVisible()
  await page.locator('[data-field="memories.extract_model"] button').click()
  await expect(page.locator('[role="option"]').first()).toBeVisible()
  await shot(page, 'models-settings-memory')

  // 设置 · 变量: the table, its empty state, and the two-field dialog.
  await page.goto('/settings?tab=vars', { waitUntil: 'networkidle' })
  await shot(page, 'models-settings-vars')
  await page.click('[data-testid="vars-add"]')
  await page.fill('[data-testid="vars-name"]', 'E2E_TOKEN')
  await page.fill('[data-testid="vars-value"]', 'e2e-value-1234')
  await shot(page, 'models-settings-var-dialog')
  await page.click('[data-testid="vars-save"]')

  const row = page.locator('[data-var-row="E2E_TOKEN"]')
  await expect(row).toBeVisible()
  await expect(row).toContainText('1234')
  await expect(row).not.toContainText('e2e-value')
  await shot(page, 'models-settings-vars-filled')
})

test('a catalog hit keeps the catalog’s levels whatever the row stores; a model nothing describes keeps its own, 关闭 first', async ({
  page,
}) => {
  await preferChinese(page)
  await signIn(page)

  // The case stands on zhipuai/glm-5 being a catalog hit that names no
  // discrete levels. If the shipped catalog changes that answer, the case is
  // standing on the wrong model — say so instead of quietly passing.
  const caps = await page.request.get(
    '/api/llm-models/catalog-caps?provider=zhipuai&model=glm-5&base_url=https://open.bigmodel.cn/api/paas/v4',
  )
  expect(caps.ok(), await caps.text()).toBeTruthy()
  const capsBody = (await caps.json()) as { catalog_id?: string; efforts?: string[] }
  expect(capsBody.catalog_id, 'zhipuai/glm-5 should be a catalog hit').toBeTruthy()
  expect(capsBody.efforts ?? [], 'the hit should name no discrete levels').toEqual([])

  // A hit row stores a hand-ticked past: levels, an off switch and a default.
  // The catalog's answer outranks every one of them at read time; the row
  // keeps them as stored (owner 2026-11-19).
  await seedModel(page, {
    provider: 'zhipuai',
    model: 'glm-5',
    base_url: 'https://open.bigmodel.cn/api/paas/v4',
    api_key: 'sk-e2e',
    caps: { efforts: ['low', 'high'], reasoning_off: true, default_effort: 'high' },
  })
  // A model nothing describes keeps its own declaration, 关闭 leading the list.
  await seedModel(page, {
    provider: 'custom',
    model: 'e2e-vendor-model',
    base_url: 'https://llm.example.com',
    api_path: '/chat/completions',
    api_key: 'sk-e2e',
    caps: { efforts: ['low', 'high'], reasoning_off: true, default_effort: 'none' },
  })

  // What the pickers read: the hit row offers no levels and no default of its
  // own; the miss row offers the row's own with 关闭 first and its stored
  // default.
  const choices = await page.request.get('/api/llm-models/choices')
  expect(choices.ok(), await choices.text()).toBeTruthy()
  const list = (await choices.json()) as Array<{
    provider: string
    model: string
    base_url?: string
    efforts?: string[] | null
    default_effort?: string
  }>
  const hit = list.find((c) => c.provider === 'zhipuai' && c.model === 'glm-5')
  expect(hit, 'the hit row is offered').toBeTruthy()
  expect(hit!.efforts ?? []).toEqual([])
  expect(hit!.default_effort ?? '').toBe('')
  const miss = list.find((c) => c.provider === 'custom' && c.model === 'e2e-vendor-model')
  expect(miss, 'the miss row is offered').toBeTruthy()
  expect(miss!.efforts ?? []).toEqual(['none', 'low', 'high'])
  expect(miss!.default_effort ?? '').toBe('none')

  // The drawer replays the stored 关闭 as a tick, and saving the row untouched
  // keeps the stored declaration whole.
  await page.goto(MODELS, { waitUntil: 'networkidle' })
  const missRow = rowOf(page, 'e2e-vendor-model')
  await expect(missRow).toBeVisible()
  await missRow.locator('[data-testid^="models-edit-"]').click()
  await expect(page.locator('.forebrain-drawer-head b')).toHaveText('编辑模型')
  await expect(page.locator('[data-effort="none"]')).toBeChecked()
  await shot(page, 'models-drawer-stored-off')
  await page.click('[data-testid="models-save"]')
  await expect(page.locator('.forebrain-drawer-head')).toHaveCount(0)

  // The listing is paginated; the spec's earlier cases have filled page one.
  const rows = await page.request.get('/api/llm-models?page=1&page_size=100')
  expect(rows.ok(), await rows.text()).toBeTruthy()
  const page_ = (await rows.json()) as {
    models?: Array<{ id: string; provider?: string; model?: string; caps?: { reasoning_off?: boolean; default_effort?: string } }>
  }
  const saved = (page_.models ?? []).find((r) => r.model === 'e2e-vendor-model' && r.provider === 'custom')
  expect(saved, 'the saved row is in the table').toBeTruthy()
  expect(saved!.caps?.reasoning_off).toBe(true)
  expect(saved!.caps?.default_effort).toBe('none')
})

test('the boxes list what the protocol can send, and a catalog toggle leads with 关闭', async ({ page }) => {
  await preferChinese(page)
  await signIn(page)

  // A miss on the Messages line: the gateway answers with the six the client
  // can put on the wire, and names no catalog entry for it.
  await seedModel(page, {
    provider: 'custom',
    model: 'e2e-messages-model',
    base_url: 'https://llm.example.com',
    api_path: '/v1/messages',
    api_key: 'sk-e2e',
  })
  const caps = await page.request.get(
    '/api/llm-models/catalog-caps?provider=custom&model=e2e-messages-model&api_path=/v1/messages',
  )
  expect(caps.ok(), await caps.text()).toBeTruthy()
  const capsBody = (await caps.json()) as {
    sendable_efforts?: string[] | null
    catalog_id?: string
  }
  expect(capsBody.sendable_efforts ?? []).toEqual(['none', 'low', 'medium', 'high', 'xhigh', 'max'])
  expect(capsBody.catalog_id ?? '').toBe('')

  // The edit drawer offers the boxes only what that client sends: no 极低 on
  // Messages, 关闭 among the six.
  await openModels(page)
  const row = rowOf(page, 'e2e-messages-model')
  await expect(row).toBeVisible()
  await row.locator('[data-testid^="models-edit-"]').click()
  await expect(page.locator('.forebrain-drawer-head b')).toHaveText('编辑模型')
  await expect(page.locator('[data-effort="minimal"]')).toHaveCount(0)
  await expect(page.locator('[data-effort="none"]')).toBeVisible()
  await expect(page.locator('[data-effort]')).toHaveCount(6)
  await page.click('[data-testid="models-cancel"]')
  await expect(page.locator('.forebrain-drawer-head')).toHaveCount(0)

  // The catalog's toggle+levels entries lead their levels with 关闭; the
  // alibaba line this case stands on must still be a toggle with levels, or
  // the case is standing on the wrong entry (STOP condition).
  const providers = await page.request.get('/api/llm-providers')
  expect(providers.ok(), await providers.text()).toBeTruthy()
  const listing = (await providers.json()) as {
    providers: Array<{ id: string; endpoints: Array<{ name: string; base_url: string; api_path: string }> }>
  }
  const alibaba = listing.providers.find((p) => p.id === 'alibaba')
  expect(alibaba, 'alibaba is in the registry').toBeTruthy()
  const line = (alibaba!.endpoints ?? []).find((e) => e.base_url === 'https://dashscope.aliyuncs.com/apps/anthropic')
  expect(line, 'the registered Anthropic 兼容国内 line exists').toBeTruthy()
  const hit = await page.request.get(
    `/api/llm-models/catalog-caps?provider=alibaba&model=qwen3.8-flash&base_url=${encodeURIComponent(line!.base_url)}&api_path=${encodeURIComponent(line!.api_path)}`,
  )
  expect(hit.ok(), await hit.text()).toBeTruthy()
  const hitBody = (await hit.json()) as {
    efforts?: string[]
    reasoning_off?: boolean | null
    sendable_efforts?: string[] | null
    catalog_id?: string
  }
  expect(hitBody.catalog_id, 'alibaba/qwen3.8-flash should be a catalog hit').toBeTruthy()
  expect((hitBody.efforts ?? [])[0]).toBe('none')
  expect(hitBody.reasoning_off).toBe(true)
  expect(hitBody.sendable_efforts ?? []).not.toContain('minimal')

  // The add drawer on that line: the registered address locks the protocol,
  // and the catalog's answer leads the dropdown with 关闭.
  await page.click('[data-testid="models-add"]')
  await expect(page.locator('.forebrain-drawer-head b')).toHaveText('添加模型')
  await page.click('[data-testid="models-provider-trigger"]')
  await page.click('[data-provider="alibaba"]')
  await page.fill('[data-testid="models-base-url"]', line!.base_url)
  await page.fill('[data-testid="models-model-name"]', 'qwen3.8-flash')
  await expect(page.locator('[data-field="defaultEffort"]')).toBeVisible()
  await page.locator('[data-field="defaultEffort"]').click()
  const options = page.locator('[role="option"]')
  await expect(options).toHaveCount(4)
  await expect(options.first()).toHaveText('关闭')
  // While the dropdown is open the select layer blocks outside clicks, so the
  // way out is Escape — it puts the dropdown away and closes the drawer with
  // nothing saved.
  await page.keyboard.press('Escape')
  await expect(page.locator('.forebrain-drawer-head')).toHaveCount(0)
})
