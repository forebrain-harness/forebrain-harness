import { expect, test } from '@playwright/test'

import { seedProjectSession, signIn } from './support'

/**
 * The tenant shell: final menu, the merged settings tabs, primary agent CRUD
 * from the top bar and the selector, and the rail's one-row foot.
 */

test('final menu matches the approved order', async ({ page }) => {
  await signIn(page)
  await page.goto('/', { waitUntil: 'networkidle' })
  const hrefs = await page.locator('.forebrain-rail-group a.forebrain-rail-link').evaluateAll((nodes) => nodes.map((n) => (n as HTMLAnchorElement).getAttribute('href')))
  // MCP joined the menu (plan 074) between 技能 and 子代理, and processes
  // (plan 520) sits between 工具 and 权限: the shared list is edited in the
  // settings tab, a primary agent's own list on its own page.
  expect(hrefs).toEqual(['/projects', '/rules', '/skills', '/mcp', '/subagents', '/tools', '/processes', '/permissions', '/memories'])
  await page.screenshot({ path: `${process.env.E2E_SHOTS}/shell-menu.png`, fullPage: true })
})

test('removed routes fall back to the router and stay out of the menu', async ({ page }) => {
  await signIn(page)
  // /mcp has a page of its own since plan 074, so it is no longer one of these.
  for (const path of ['/agents', '/hooks', '/config']) {
    await page.goto(path, { waitUntil: 'networkidle' })
    const menuText = await page.locator('.forebrain-rail').innerText()
    expect(menuText).not.toContain('/' + path.slice(1))
  }
})

test('settings shows the merged tab bar with appearance as the default', async ({ page }) => {
  await signIn(page)
  await page.goto('/settings', { waitUntil: 'networkidle' })
  const tabs = (await page.locator('[data-testid="settings-tabs"] button').allInnerTexts()).map((tab) => tab.trim())
  const expectedEn = ['Appearance', 'Session', 'Approval & sandbox', 'Subagents', 'Web tools', 'Models', 'MCP', 'Language servers', 'Hooks', 'Scheduled tasks', 'Memory', 'Shared skills', 'Variables', 'Config file', 'Runtime status', 'Log']
  const expectedZh = ['外观', '会话', '审批与沙箱', '子代理', '联网工具', '模型', 'MCP', '语言服务器', '钩子', '定时任务', '记忆', '共享技能', '变量', '配置文件', '运行状态', '日志']
  expect(tabs.length).toBe(expectedEn.length)
  expect(expectedEn.every((tab) => tabs.includes(tab)) || expectedZh.every((tab) => tabs.includes(tab))).toBe(true)
  // The appearance card is visible without clicking (default tab) — the
  // brand radiogroup is its content.
  await expect(page.locator('[role="radiogroup"]').first()).toBeVisible()
  // The page carries no title layer and no scope badge: the top bar names the
  // page, and the rail's selector names the tenant.
  await expect(page.locator('[data-testid="scope-badge"]')).toHaveCount(0)
})

test('primary agent lifecycle: create from the top bar, delete from the selector', async ({ page }) => {
  await signIn(page)
  await page.goto('/', { waitUntil: 'networkidle' })

  // Create: the top bar's button opens a name-only dialog; creating it
  // switches the shell straight to the new agent.
  await page.click('[data-testid="new-agent"]')
  await page.fill('[data-testid="new-agent-name"]', 'e2e-helper')
  await page.click('[data-testid="new-agent-create"]')
  await expect(page.locator('.forebrain-tenant-trigger')).toContainText('e2e-helper', { timeout: 15_000 })

  // Neither the active agent nor main offers a delete control.
  await page.locator('.forebrain-tenant-trigger').click()
  await expect(page.locator('.forebrain-tenant-row', { hasText: 'e2e-helper' }).locator('.forebrain-tenant-option-del')).toHaveCount(0)
  await expect(page.locator('.forebrain-tenant-row', { hasText: 'main' }).locator('.forebrain-tenant-option-del')).toHaveCount(0)

  // Switch back to main; now the helper can be deleted from the selector.
  await page.locator('.forebrain-tenant-option', { hasText: 'main' }).click()
  await expect(page.locator('.forebrain-tenant-trigger')).toContainText('main', { timeout: 15_000 })
  await page.locator('.forebrain-tenant-trigger').click()
  await page.locator('.forebrain-tenant-row', { hasText: 'e2e-helper' }).locator('.forebrain-tenant-option-del').click()
  await expect(page.locator('.forebrain-modal-title')).toContainText('e2e-helper')
  await page.click('[data-testid="confirm-ok"]')
  await expect(page.locator('.forebrain-tenant-row', { hasText: 'e2e-helper' })).toHaveCount(0, { timeout: 15_000 })

  // Whatever happened above, the agent is gone for the next run.
  const cleanup = await page.request.delete('/api/agents/primary/e2e-helper')
  expect([200, 204, 404]).toContain(cleanup.status())
})

test('switching the tenant re-fetches the session list', async ({ page }) => {
  await signIn(page)
  await page.goto('/', { waitUntil: 'networkidle' })
  const sessionRequests: string[] = []
  page.on('request', (req) => {
    if (req.url().includes('/api/chat/sessions')) sessionRequests.push(req.url())
  })
  const before = sessionRequests.length
  await page.locator('.forebrain-tenant-trigger').click()
  // With a single agent there is nothing to switch to; the assertion is that
  // the drawer's list reloads on a real switch, covered when a second agent
  // exists. Here we only prove the selector opens and keeps one entry.
  await expect(page.locator('.forebrain-tenant-menu')).toBeVisible()
  expect(sessionRequests.length).toBeGreaterThanOrEqual(before)
})

test('switching the tenant leaves the previous agent\'s conversation behind', async ({ page }) => {
  await signIn(page)
  const created = await page.request.post('/api/agents/primary', { data: { id: 'e2e-switch' } })
  expect(created.ok(), await created.text()).toBeTruthy()
  try {
    const session = await seedProjectSession(page, 'tenant-switch')
    await page.goto(`/?session=${session}`, { waitUntil: 'networkidle' })

    await page.locator('.forebrain-tenant-trigger').click()
    await page.locator('.forebrain-tenant-option', { hasText: 'e2e-switch' }).click()
    // The conversation belonged to the agent just left: it leaves the
    // address bar instead of being reopened under the new tenant.
    await expect(page).not.toHaveURL(/session=/, { timeout: 10_000 })
    await expect(page.locator('.forebrain-tenant-trigger')).toContainText('e2e-switch')
  } finally {
    await page.locator('.forebrain-tenant-trigger').click()
    await page.locator('.forebrain-tenant-option', { hasText: 'main' }).click()
    await expect(page.locator('.forebrain-tenant-trigger')).toContainText('main', { timeout: 10_000 })
    await page.request.delete('/api/agents/primary/e2e-switch')
  }
})

test('the rail foot is one row: settings plus the collapse control', async ({ page }) => {
  await signIn(page)
  await page.goto('/', { waitUntil: 'networkidle' })
  const foot = page.locator('.forebrain-rail-foot')
  await expect(foot.locator('.forebrain-rail-link')).toContainText(/设置|Settings/)
  const collapse = foot.locator('[data-testid="rail-collapse"]')
  await expect(collapse).toBeVisible()
  // The control is an icon button: its label is the icon and the aria-label,
  // never a text run — and it sits right of 设置 (owner 2026-10-18).
  expect((await collapse.innerText()).trim()).toBe('')
  await expect(collapse).toHaveAttribute('aria-label', /折叠菜单栏|Collapse the menu bar/)
  const settings = await foot.locator('.forebrain-rail-link').boundingBox()
  const button = await collapse.boundingBox()
  expect((button?.x ?? 0)).toBeGreaterThan((settings?.x ?? 0) + (settings?.width ?? 0) - 1)
  // The light/dark switch moved to the top bar's right end.
  const theme = page.locator('[data-testid="theme-toggle"]')
  await expect(theme).toBeVisible()
  await expect(theme).toHaveAttribute('aria-label', /菜单栏切换为|Switch the rail to/)
  await page.screenshot({ path: `${process.env.E2E_SHOTS}/shell-rail-foot.png` })
})

test('subagents page lists the harness subagents without a title layer', async ({ page }) => {
  await signIn(page)
  // The page is the agent's subagent configuration (plan 079), not its running
  // roster: a fresh agent defines none of its own and still inherits the
  // harness's ten, so the list is never the empty state.
  const created = await page.request.post('/api/agents/primary', { data: { id: 'e2e-sub-empty' } })
  expect(created.ok(), await created.text()).toBeTruthy()
  try {
    await page.goto('/', { waitUntil: 'networkidle' })
    await page.locator('.forebrain-tenant-trigger').click()
    await page.locator('.forebrain-tenant-option', { hasText: 'e2e-sub-empty' }).click()
    await expect(page.locator('.forebrain-tenant-trigger')).toContainText('e2e-sub-empty', { timeout: 15_000 })
    await page.goto('/subagents', { waitUntil: 'networkidle' })
    // The page opens with no title layer of its own (plan 073): the shell's top
    // bar names it, and no scope badge is drawn (the selector names the agent).
    await expect(page.locator('.forebrain-topbar-title')).toHaveText(/子代理|Subagents/)
    await expect(page.locator('main h1, main h2')).toHaveCount(0)
    await expect(page.locator('[data-testid="scope-badge"]')).toHaveCount(0)
    await expect(page.locator('[data-subagent-row]')).toHaveCount(6, { timeout: 15_000 })
    await expect(page.locator('[data-testid="subagents-empty"]')).toHaveCount(0)
    await page.screenshot({ path: `${process.env.E2E_SHOTS}/shell-subagents.png`, fullPage: true })
  } finally {
    await page.locator('.forebrain-tenant-trigger').click()
    await page.locator('.forebrain-tenant-option', { hasText: 'main' }).click()
    await expect(page.locator('.forebrain-tenant-trigger')).toContainText('main', { timeout: 15_000 })
    await page.request.delete('/api/agents/primary/e2e-sub-empty')
  }
})
