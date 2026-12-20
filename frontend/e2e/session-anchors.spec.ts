import { expect, test } from '@playwright/test'

import { seedProjectSession, shot, signIn } from './support'

/**
 * The session anchors on the real page (plan 548): a long conversation gets a
 * tick rail whose ticks preview the prompt and the answer, jump the real
 * scroll box, step with Alt+↑/↓, and a prompt list that opens on the cursor's
 * anchor.
 */
test('the session anchor rail previews, jumps and lists a long conversation', async ({ page }) => {
  test.info().setTimeout(180_000)
  await page.addInitScript(() => localStorage.setItem('forebrain-locale', 'zh'))
  await signIn(page)
  const session = await seedProjectSession(page, 'chat-anchors')
  await page.goto(`/?session=${session}`, { waitUntil: 'networkidle' })
  await page.waitForSelector('textarea')

  // 4 条长提问：每条正文折成十余行，整段会话必然超出一屏（跳转有可滚空间）。
  const prompts = [1, 2, 3, 4].map((i) => `第${i}条 锚点 提问 ` + '锚点填充 '.repeat(90))
  for (let i = 0; i < prompts.length; i += 1) {
    await page.fill('textarea', prompts[i])
    await page.press('textarea', 'Enter')
    // expectAssistantReply 只看 body 文本有无 E2E_REPLY_OK，第二轮起会被第一轮的答复直接
    // 满足；每轮必须等「第 n 条 assistant + 第 n 条 worked line」都落地再发下一条。
    await page.waitForFunction(
      (n) =>
        document.querySelectorAll('[role=log] .is-assistant').length >= n
        && document.querySelectorAll('[data-testid="run-worked-line"]').length >= n,
      i + 1,
      { timeout: 60_000 },
    )
  }

  await expect(page.locator('.u-wrap[data-session-anchor]')).toHaveCount(4)
  await expect(page.locator('[data-testid="sa-rail"]')).toBeVisible()
  const ticks = page.locator('[data-testid="sa-tick"]')
  await expect(ticks).toHaveCount(4)
  const toggle = page.locator('[data-testid="session-anchors-toggle"]')
  await expect(toggle).toBeVisible()
  await expect(toggle).toContainText('会话锚点')

  // 悬停第一根刻度：预览卡含首条提问首行 + 该轮答复摘录。
  await ticks.first().hover()
  const preview = page.locator('[data-testid="sa-preview"]')
  await expect(preview).toBeVisible()
  await expect(preview).toContainText('第1条 锚点 提问')
  if (process.env.E2E_REAL_LLM === '1') {
    await expect(preview).not.toHaveText('')
  } else {
    await expect(preview).toContainText('E2E_REPLY_OK')
  }

  // 可视区以 .sa-layer 的 boundingBox 为准（inset:0 铺满 Conversation 面板）。
  // 点第三根刻度：第三条提问滚到面板中部（上下各有一整轮长内容，能真正居中），
  // 第三根刻度成为 current（导航游标）。
  await ticks.nth(2).click()
  await expect(ticks.nth(2)).toHaveClass(/sa-tick--active/)
  await expect.poll(async () => {
    const box = await page.locator('.u-wrap[data-session-anchor]').nth(2).boundingBox()
    const layer = await page.locator('.sa-layer').boundingBox()
    if (!box || !layer) return 9999
    return Math.abs((box.y + box.height / 2) - (layer.y + layer.height / 2))
  }, { timeout: 10_000 }).toBeLessThan(80)

  // 焦点在刻度 button 上（非编辑焦点）：Alt+↓/↑ 以游标为基准逐锚步进，到头不再移动。
  await page.keyboard.press('Alt+ArrowDown')
  await expect(ticks.nth(3)).toHaveClass(/sa-tick--active/)
  await page.keyboard.press('Alt+ArrowDown')
  await expect(ticks.nth(3)).toHaveClass(/sa-tick--active/)
  await page.keyboard.press('Alt+ArrowUp')
  await expect(ticks.nth(2)).toHaveClass(/sa-tick--active/)

  // 列表：打开时选中游标所在行（第 3 条），Esc 关闭；重开后 Home+Enter 跳第一条并关闭。
  await toggle.click()
  const list = page.locator('[data-testid="sa-list"]')
  await expect(list).toBeVisible()
  const rows = page.locator('[data-testid="sa-row"]')
  await expect(rows).toHaveCount(4)
  await expect(rows.nth(2)).toHaveAttribute('aria-selected', 'true')
  await expect(list).toContainText('3/4')
  await page.keyboard.press('Escape')
  await expect(list).toHaveCount(0)

  await toggle.click()
  await expect(rows).toHaveCount(4)
  await page.keyboard.press('Home')
  await expect(rows.nth(0)).toHaveAttribute('aria-selected', 'true')
  await page.keyboard.press('Enter')
  await expect(list).toHaveCount(0)
  await expect(ticks.first()).toHaveClass(/sa-tick--active/)
  // 第一条锚点跳到顶（滚动被夹到 0）：第一条提问完整落在可视区内。
  await expect.poll(async () => {
    const box = await page.locator('.u-wrap[data-session-anchor]').first().boundingBox()
    const layer = await page.locator('.sa-layer').boundingBox()
    if (!box || !layer) return false
    return box.y >= layer.y && box.y + box.height <= layer.y + layer.height
  }, { timeout: 10_000 }).toBe(true)
  await shot(page, 'p548-session-anchors')
})
