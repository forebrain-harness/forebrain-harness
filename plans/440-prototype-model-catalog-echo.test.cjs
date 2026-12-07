// Acceptance for the model-catalog echo in the add-model prototype (plan 440):
// the page named plans/434-vscode-add-model-redesign-prototype.html.
//
//   node plans/440-prototype-model-catalog-echo.test.cjs
//
// Headed Chrome on purpose (`channel: 'chrome'`), opened straight from file://:
// this pins what a person sees in the installed browser, and the prototype
// ships with connect-src 'none'. It needs a desktop session, so it is a
// reviewer's command, not a CI gate. PROTOTYPE_SHOTS_DIR writes screenshots
// into that directory; without it nothing is written to the repository.
//
// What it pins: the five capability fields answer with the catalog entry the
// model name resolves to, `none` shows up only where the catalog declares it,
// a miss falls back to the demo provider, and every degenerate catalog value
// (explicit 0, output above context, missing output) reads as itself.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { createRequire } = require('node:module');

const root = process.env.FOREBRAIN_REPO || path.resolve(__dirname, '..');
const { chromium } = createRequire(path.join(root, 'frontend/package.json'))('@playwright/test');
const htmlPath = path.join(__dirname, '434-vscode-add-model-redesign-prototype.html');
const html = fs.readFileSync(htmlPath, 'utf8');
const shotsDir = process.env.PROTOTYPE_SHOTS_DIR || '';

const NONE = { image: false, pdf: false, video: false, audio: false };

(async () => {
  const browser = await chromium.launch({ channel: 'chrome', headless: false });
  const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
  const errors = [];
  const network = [];
  page.on('pageerror', (error) => errors.push(error.message));
  page.on('console', (message) => { if (message.type() === 'error') errors.push(message.text()); });
  page.on('request', (request) => { if (/^https?:/.test(request.url())) network.push(request.url()); });
  const results = [];
  let failure = null;

  const frame = () => page.evaluate(() => new Promise((resolve) => requestAnimationFrame(() => resolve())));
  const shot = async (name) => {
    if (!shotsDir) return;
    fs.mkdirSync(shotsDir, { recursive: true });
    await page.screenshot({ path: path.join(shotsDir, `440-${name}.png`), fullPage: true });
  };
  const readState = () => page.evaluate(() => {
    const byId = (id) => document.getElementById(id);
    const checked = (name) => document.querySelector(`input[name="${name}"]`).checked;
    const select = byId('default-effort');
    const current = (id) => byId(id).querySelector('.tick-label.current');
    return {
      catalogKey: byId('model-name-wrap').dataset.catalogKey ?? '',
      inputs: { image: checked('image'), pdf: checked('pdf'), video: checked('video'), audio: checked('audio') },
      reasoning: byId('reasoning').checked,
      hidden: {
        efforts: byId('efforts-field').hidden,
        default: byId('default-effort-field').hidden,
        loading: byId('effort-loading-field').hidden,
      },
      boxes: [...document.querySelectorAll('#effort-boxes input[data-effort]')].map((input) => ({
        level: input.dataset.effort,
        label: input.parentElement.textContent.trim(),
        checked: input.checked,
      })),
      options: [...select.options].map((option) => ({ value: option.value, label: option.textContent })),
      selected: select.value,
      selectedLabel: select.selectedOptions[0] ? select.selectedOptions[0].textContent : '',
      context: byId('context-window-range').dataset.value,
      output: byId('max-output-range').dataset.value,
      contextLabel: current('context-window-scale') ? current('context-window-scale').textContent : '',
      outputLabel: current('max-output-scale') ? current('max-output-scale').textContent : '',
      reasoningOffField: Boolean(byId('reasoning-off-field')),
    };
  });
  const expectRow = (state, want) => {
    if (want.catalogKey !== undefined) assert.equal(state.catalogKey, want.catalogKey, 'catalogKey');
    if (want.inputs !== undefined) assert.deepEqual(state.inputs, want.inputs, 'supported inputs');
    if (want.reasoning !== undefined) assert.equal(state.reasoning, want.reasoning, 'supports thinking');
    if (want.options !== undefined) assert.deepEqual(state.options.map((option) => option.value), want.options, 'effort options');
    if (want.firstLabel !== undefined) assert.equal(state.options[0] ? state.options[0].label : '', want.firstLabel, 'first option label');
    if (want.selected !== undefined) assert.equal(state.selected, want.selected, 'default effort');
    if (want.selectedLabel !== undefined) assert.equal(state.selectedLabel, want.selectedLabel, 'default effort label');
    if (want.context !== undefined) assert.equal(state.context, String(want.context), 'context data-value');
    if (want.output !== undefined) assert.equal(state.output, String(want.output), 'output data-value');
    if (want.hidden !== undefined) assert.deepEqual(state.hidden, want.hidden, 'hidden effort fields');
  };
  const chooseProvider = async (id) => {
    await page.locator('#provider-trigger').click();
    await page.locator(`#provider-list [data-provider="${id}"]`).click();
    await frame();
  };
  // A row is always built from the blank scenario, so nothing an earlier case
  // left behind can answer for the next one.
  const row = async (provider, model, dataProvider) => {
    await page.locator('[data-scenario="empty"]').click();
    await frame();
    await chooseProvider(provider);
    if (dataProvider !== undefined) await page.locator('#catalog-provider').fill(dataProvider);
    if (model !== undefined) await page.locator('#model-name').fill(model);
    await frame();
    return readState();
  };
  const log = (label, state) => console.log(`  ${label}: ${JSON.stringify(state)}`);
  // 「关闭」 as a person would see it: an option or a box that is actually laid
  // out, not one a hidden field still holds.
  const visibleCloseLabels = () => page.evaluate(() => [...document.querySelectorAll('#model-form option, #model-form .check-row')]
    .filter((node) => node.textContent.trim() === '关闭')
    .filter((node) => {
      const box = node.getBoundingClientRect();
      return box.width > 0 && box.height > 0;
    }).length);
  const check = async (label, fn) => {
    await fn();
    results.push(label);
    console.log(`PASS ${label}`);
  };

  try {
    assert(/connect-src 'none'/.test(html), 'the prototype must stay zero-network');
    await page.goto('file://' + htmlPath);
    await frame();
    const embedded = await page.evaluate(() => {
      const node = document.getElementById('model-catalog');
      return node ? Object.keys(JSON.parse(node.textContent)).length : 0;
    });
    assert.equal(embedded, 889, 'the embedded catalog must hold every models.json entry');
    assert.deepEqual(network, [], 'the page must not ask the network for anything');
    assert.deepEqual(errors, [], 'browser console errors');
    console.log(`PASS load smoke: ${embedded} models, 0 network requests, 0 console errors`);

    await check('A zhipuai + glm-5.3 echoes the catalog entry', async () => {
      const state = await row('zhipuai', 'glm-5.3');
      log('A', state);
      expectRow(state, {
        catalogKey: 'zhipuai/glm-5.3',
        inputs: NONE,
        reasoning: true,
        options: ['low', 'high', 'max'],
        selected: 'high',
        selectedLabel: '高',
        context: 1000000,
        output: 131072,
      });
      assert(!state.options.some((option) => option.value === 'none'), 'no 关闭 without a catalog none');
    });

    await check('A2 alibaba + qwen4-max echoes inputs, levels and limits', async () => {
      const state = await row('alibaba', 'qwen4-max');
      log('A2', state);
      expectRow(state, {
        catalogKey: 'alibaba/qwen4-max',
        inputs: { image: true, pdf: true, video: true, audio: false },
        reasoning: true,
        options: ['none', 'low', 'high', 'xhigh'],
        firstLabel: '关闭',
        selected: 'high',
        selectedLabel: '高',
        context: 1000000,
        output: 262144,
      });
    });

    await check('B zhipuai + glm-5 has no effort levels, so the field hides', async () => {
      const state = await row('zhipuai', 'glm-5');
      log('B', state);
      expectRow(state, {
        catalogKey: 'zhipuai/glm-5',
        inputs: NONE,
        reasoning: true,
        context: 202752,
        output: 131072,
        hidden: { efforts: true, default: true, loading: true },
      });
      assert.equal(await visibleCloseLabels(), 0, 'a hidden effort field shows no 关闭');
    });

    await check('C deepseek-chat does not think, so every effort field hides', async () => {
      const state = await row('deepseek', 'deepseek-chat');
      log('C', state);
      expectRow(state, {
        catalogKey: 'deepseek/deepseek-chat',
        inputs: NONE,
        reasoning: false,
        hidden: { efforts: true, default: true, loading: true },
        context: 1000000,
        output: 384000,
      });
    });

    await check('D moonshotai + kimi-k2.5 echoes image and video', async () => {
      const state = await row('moonshotai', 'kimi-k2.5');
      log('D', state);
      expectRow(state, {
        catalogKey: 'moonshotai/kimi-k2.5',
        inputs: { image: true, pdf: false, video: true, audio: false },
        reasoning: true,
        context: 262144,
        output: 262144,
      });
    });

    await check('E alibaba + qwen3-vl-plus echoes its own output limit', async () => {
      const state = await row('alibaba', 'qwen3-vl-plus');
      log('E', state);
      expectRow(state, {
        catalogKey: 'alibaba/qwen3-vl-plus',
        inputs: { image: true, pdf: false, video: true, audio: false },
        reasoning: true,
        context: 262144,
        output: 32768,
      });
    });

    await check('F custom + data provider zhipuai answers like the zhipuai row', async () => {
      const state = await row('custom', 'glm-5.3', 'zhipuai');
      log('F', state);
      expectRow(state, {
        catalogKey: 'zhipuai/glm-5.3',
        inputs: NONE,
        reasoning: true,
        options: ['low', 'high', 'max'],
        selected: 'high',
        context: 1000000,
        output: 131072,
      });
    });

    await check('G custom + no data provider resolves the short name in sorted order', async () => {
      const state = await row('custom', 'glm-5.3', '');
      log('G', state);
      expectRow(state, {
        catalogKey: 'opencode-go/glm-5.3',
        inputs: NONE,
        reasoning: true,
        options: ['low', 'high', 'max'],
        selected: 'high',
        context: 1000000,
        output: 131072,
      });
    });

    await check('H1 a catalog miss offers 关闭 first, unticked, and no separate switch', async () => {
      const blank = await row('custom', '');
      log('H1 empty name', blank);
      assert.equal(blank.catalogKey, '');
      assert.equal(blank.hidden.efforts, false, 'the boxes answer a miss');
      assert.equal(blank.hidden.default, true, 'no dropdown while nothing is ticked');
      assert.equal(blank.boxes[0].label, '关闭', 'the first box is 关闭');
      assert.deepEqual(blank.boxes.map((box) => box.level), ['none', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max']);
      assert(!blank.boxes.some((box) => box.checked), 'nothing is ticked by default');
      assert.equal(blank.reasoningOffField, false, 'the separate 允许关闭思考 switch is gone');
      const miss = await row('custom', 'prototype-manual-levels');
      log('H1 unmatched name', miss);
      assert.equal(miss.catalogKey, '');
      assert.equal(miss.boxes[0].label, '关闭');
      assert(!miss.boxes.some((box) => box.checked));
      assert.equal(miss.reasoningOffField, false);
      assert(!html.includes('允许关闭思考') && !html.includes('关闭思考'), 'the old wording is gone from the page');
    });

    await check('H2 the manual-levels scenario leads with 关闭 and opens on 中', async () => {
      await page.locator('[data-scenario="levels"]').click();
      await frame();
      const state = await readState();
      log('H2', state);
      assert.equal(state.catalogKey, '');
      expectRow(state, {
        options: ['none', 'low', 'medium', 'high'],
        firstLabel: '关闭',
        selected: 'medium',
        selectedLabel: '中',
        hidden: { efforts: false, default: false, loading: true },
      });
      assert.deepEqual(state.boxes.filter((box) => box.checked).map((box) => box.level), ['none', 'low', 'medium', 'high']);
      assert.equal(state.reasoningOffField, false);
    });

    await check('I the thinking switch hides the effort field and gives the choice back', async () => {
      await row('alibaba', 'qwen4-max');
      await page.locator('#default-effort').selectOption('xhigh');
      await frame();
      await page.locator('#reasoning').click();
      await frame();
      const off = await readState();
      log('I off', off);
      assert.equal(off.reasoning, false);
      assert.deepEqual(off.hidden, { efforts: true, default: true, loading: true });
      await page.locator('#reasoning').click();
      await frame();
      const on = await readState();
      log('I on', on);
      assert.equal(on.reasoning, true);
      assert.deepEqual(on.hidden, { efforts: true, default: false, loading: true });
      assert.equal(on.selected, 'xhigh');
      assert.equal(on.selectedLabel, '最高');
      assert.equal(on.options[0].label, '关闭');
    });

    await check('J both widths and both themes stay free of horizontal overflow', async () => {
      for (const width of ['380', '760']) {
        await page.locator(`[data-width="${width}"]`).click();
        for (const theme of ['light', 'dark']) {
          const dark = await page.evaluate(() => document.documentElement.dataset.theme === 'dark');
          if (dark !== (theme === 'dark')) await page.locator('#theme-toggle').click();
          await frame();
          const overflow = await page.evaluate(() => ({
            page: document.documentElement.scrollWidth - document.documentElement.clientWidth,
            editor: document.querySelector('.editor').scrollWidth - document.querySelector('.editor').clientWidth,
            body: document.querySelector('.page-body').scrollWidth - document.querySelector('.page-body').clientWidth,
          }));
          log(`J ${width} ${theme}`, overflow);
          assert.deepEqual(overflow, { page: 0, editor: 0, body: 0 }, `${width}px ${theme} overflows sideways`);
          await shot(`J-${width}-${theme}`);
        }
      }
      assert.deepEqual(errors, [], 'browser console errors');
      await page.locator('[data-width="380"]').click();
      await page.evaluate(() => {
        if (document.documentElement.dataset.theme === 'dark') document.getElementById('theme-toggle').click();
      });
      await frame();
    });

    await check('K an output above its context window keeps what the catalog says', async () => {
      const state = await row('custom', 'canopylabs/orpheus-v1-english');
      log('K', state);
      expectRow(state, { catalogKey: 'canopylabs/orpheus-v1-english', context: 4000, output: 50000 });
    });

    await check('L an explicit zero context and output read as 0K, not as the floor', async () => {
      const state = await row('custom', 'openai/gpt-image-1');
      log('L', state);
      expectRow(state, { catalogKey: 'openai/gpt-image-1', context: 0, output: 0 });
      assert.equal(state.contextLabel, '0K');
      assert.equal(state.outputLabel, '0K');
    });

    await check('M an explicit zero output under a real context reads as 0K', async () => {
      const state = await row('custom', 'alibaba/qwen-image-2.1');
      log('M', state);
      expectRow(state, { catalogKey: 'alibaba/qwen-image-2.1', context: 8192, output: 0 });
      assert.equal(state.outputLabel, '0K');
    });

    await check('N qianfan resolves the baidu catalog prefix', async () => {
      const state = await row('qianfan', 'ernie-4.5-21b-a3b');
      log('N', state);
      expectRow(state, {
        catalogKey: 'baidu/ernie-4.5-21b-a3b',
        inputs: NONE,
        reasoning: false,
        context: 131072,
        output: 8000,
      });
    });

    await check('O byteplus resolves the bytedance-seed catalog prefix', async () => {
      const state = await row('byteplus', 'seed-1-6');
      log('O', state);
      expectRow(state, {
        catalogKey: 'bytedance-seed/seed-1-6',
        inputs: { image: true, pdf: false, video: true, audio: false },
        reasoning: true,
        context: 256000,
        output: 64000,
      });
    });

    await check('P a hit that becomes a miss starts over, and a miss keeps hand ticks', async () => {
      const hit = await row('custom', 'qwen4-max', 'alibaba');
      log('P hit', hit);
      expectRow(hit, { catalogKey: 'alibaba/qwen4-max', context: 1000000, output: 262144 });
      await page.locator('#model-name').fill('no-such-model-in-the-catalog');
      await frame();
      const miss = await readState();
      log('P miss', miss);
      assert.equal(miss.catalogKey, '');
      assert.deepEqual(miss.inputs, NONE, 'the previous model inputs must not survive');
      assert(!miss.boxes.some((box) => box.checked), 'the previous model levels must not survive');
      assert.equal(miss.hidden.efforts, false, 'a custom row with no demo levels shows the boxes');
      await page.locator('#effort-boxes input[data-effort="low"]').click();
      await page.locator('input[name="image"]').click();
      await frame();
      await page.locator('#model-name').press('End');
      await page.keyboard.type('x');
      await frame();
      const kept = await readState();
      log('P kept', kept);
      assert.equal(kept.catalogKey, '');
      assert.deepEqual(kept.inputs, { image: true, pdf: false, video: false, audio: false });
      assert.deepEqual(kept.boxes.filter((box) => box.checked).map((box) => box.level), ['low']);
      assert.equal(kept.context, '1000000', 'a miss falls back to the demo provider values');
      assert.equal(kept.output, '1000000');
    });

    await check('P2 a data provider is trimmed and stripped of slashes before the lookup', async () => {
      const state = await row('custom', 'glm-5.3', '/zhipuai/');
      log('P2', state);
      expectRow(state, {
        catalogKey: 'zhipuai/glm-5.3',
        inputs: NONE,
        reasoning: true,
        options: ['low', 'high', 'max'],
        selected: 'high',
        context: 1000000,
        output: 131072,
      });
    });

    await check('Q a short name shared by two catalog ids answers with the first in sorted order', async () => {
      const state = await row('zhipuai', 'kimi-k2.5');
      log('Q', state);
      expectRow(state, { catalogKey: 'moonshotai/kimi-k2.5', context: 262144, output: 262144 });
    });

    await check('R a missing output falls back to 1M without passing the context window', async () => {
      const state = await row('custom', 'aleph-alpha/kolibri-1');
      log('R', state);
      expectRow(state, { catalogKey: 'aleph-alpha/kolibri-1', context: 1048576, output: 1000000 });
      assert.notEqual(state.outputLabel, '0K');
    });

    await check('R2 a missing output under a small context is capped by that context', async () => {
      const state = await row('custom', 'allenai/olmocr-2-7b');
      log('R2', state);
      expectRow(state, { catalogKey: 'allenai/olmocr-2-7b', context: 16384, output: 16384 });
    });

    await check('S a hand-ticked level joins the dropdown without moving the chosen default', async () => {
      await page.locator('[data-scenario="levels"]').click();
      await frame();
      await page.locator('#default-effort').selectOption('low');
      await frame();
      await page.locator('#effort-boxes input[data-effort="xhigh"]').click();
      await frame();
      const state = await readState();
      log('S', state);
      expectRow(state, {
        options: ['none', 'low', 'medium', 'high', 'xhigh'],
        firstLabel: '关闭',
        selected: 'low',
        selectedLabel: '低',
      });
    });

    await check('T a sync that resolves to the same entry keeps hand edits', async () => {
      const state = await row('alibaba', 'qwen4-max');
      await page.locator('input[name="image"]').click();
      await page.locator('#model-name').press('End');
      await page.keyboard.type(' ');
      await frame();
      const kept = await readState();
      log('T hand-edited inputs', kept);
      expectRow(kept, {
        catalogKey: 'alibaba/qwen4-max',
        inputs: { image: false, pdf: true, video: true, audio: false },
      });
      await page.locator('#reasoning').click();
      await frame();
      await page.locator('#model-name').fill('QWEN4-MAX');
      await frame();
      const off = await readState();
      log('T thinking off, same entry in another case', off);
      expectRow(off, {
        catalogKey: 'alibaba/qwen4-max',
        reasoning: false,
        inputs: { image: false, pdf: true, video: true, audio: false },
        hidden: { efforts: true, default: true, loading: true },
      });
      await page.locator('#model-name').fill('qwen3-vl-plus');
      await frame();
      const fresh = await readState();
      log('T another model starts over', fresh);
      expectRow(fresh, {
        catalogKey: 'alibaba/qwen3-vl-plus',
        reasoning: true,
        inputs: { image: true, pdf: false, video: true, audio: false },
      });
    });

    // The address decides the protocol: a registered line pins it and greys
    // the select out; any other address hands the choice back.
    const protocolState = () => page.evaluate(() => {
      const select = document.getElementById('protocol');
      return {
        value: select.value,
        disabled: select.disabled,
        chevron: document.querySelector('.protocol-chevron').classList.contains('is-disabled'),
      };
    });
    const pickEndpoint = async (url) => {
      await page.locator('#endpoint-toggle').click();
      await page.locator('#endpoint-options button').filter({ hasText: url }).click();
      await frame();
    };

    await check('U a registered line pins and disables the protocol; another address releases it', async () => {
      const pinned = [
        ['zhipuai', 'openai'], ['alibaba', 'openai'], ['deepseek', 'openai'], ['moonshotai', 'openai'],
        ['minimax', 'anthropic'], ['meituan', 'openai'], ['tencent', 'openai'], ['qianfan', 'openai'],
        ['stepfun', 'openai'], ['volcengine', 'openai'], ['byteplus', 'openai'],
      ];
      for (const [provider, value] of pinned) {
        await page.locator('[data-scenario="empty"]').click();
        await frame();
        await chooseProvider(provider);
        const state = await protocolState();
        log(`U ${provider} default line`, state);
        assert.deepEqual(state, { value, disabled: true, chevron: true }, `${provider} opens on its first line`);
      }
      await page.locator('[data-scenario="empty"]').click();
      await frame();
      await chooseProvider('zhipuai');
      await pickEndpoint('https://open.bigmodel.cn/api/anthropic');
      let state = await protocolState();
      log('U anthropic line from the list', state);
      assert.deepEqual(state, { value: 'anthropic', disabled: true, chevron: true });
      await pickEndpoint('https://open.bigmodel.cn/api/coding/paas/v4');
      state = await protocolState();
      log('U openai line from the list (the reported one)', state);
      assert.deepEqual(state, { value: 'openai', disabled: true, chevron: true });
      await shot('U-coding-plan-openai');
      await page.locator('#base-url').press('End');
      await page.keyboard.type('x');
      await frame();
      state = await protocolState();
      log('U another address', state);
      assert.deepEqual(state, { value: 'openai', disabled: false, chevron: false });
      await page.locator('#protocol').selectOption('responses');
      await frame();
      assert.equal((await protocolState()).value, 'responses', 'a released select takes another protocol');
      await page.locator('#base-url').fill('https://open.bigmodel.cn/api/anthropic');
      await frame();
      state = await protocolState();
      log('U a typed registered line', state);
      assert.deepEqual(state, { value: 'anthropic', disabled: true, chevron: true });
      await page.locator('#endpoint-toggle').focus();
      await page.keyboard.press('Tab');
      assert.equal(await page.evaluate(() => document.activeElement.id), 'api-key', 'Tab skips the disabled select');
      await page.locator('[data-scenario="custom"]').click();
      await frame();
      const custom = await page.evaluate(() => ({
        selectHidden: document.getElementById('protocol-select-wrap').hidden,
        boxHidden: document.getElementById('protocol-input-wrap').hidden,
        value: document.getElementById('protocol-input').value,
      }));
      log('U custom', custom);
      assert.deepEqual(custom, { selectHidden: true, boxHidden: false, value: '' }, 'a custom row types or picks its protocol path');
    });

    // A custom service's protocol is a combobox: its value is a request path,
    // picked from the three protocols or typed in.
    const protocolBox = () => page.evaluate(() => ({
      selectHidden: document.getElementById('protocol-select-wrap').hidden,
      boxHidden: document.getElementById('protocol-input-wrap').hidden,
      value: document.getElementById('protocol-input').value,
      expanded: document.getElementById('protocol-input').getAttribute('aria-expanded'),
      popoverHidden: document.getElementById('protocol-popover').hidden,
      options: [...document.querySelectorAll('#protocol-options button')].map((button) => ({
        name: button.querySelector('span').textContent,
        path: button.querySelector('code').textContent,
        selected: button.getAttribute('aria-selected'),
        marked: button.classList.contains('active'),
      })),
      active: document.getElementById('protocol-input').getAttribute('aria-activedescendant') || '',
      focused: document.activeElement.id,
      invalid: document.getElementById('protocol-input').getAttribute('aria-invalid'),
      error: document.getElementById('protocol-error').hidden ? '' : document.getElementById('protocol-error').textContent,
    }));

    await check('V a custom service picks or types its protocol path', async () => {
      await page.locator('[data-scenario="custom"]').click();
      await frame();
      let box = await protocolBox();
      log('V custom opens', box);
      assert.deepEqual([box.selectHidden, box.boxHidden, box.value], [true, false, '']);
      await page.locator('#save').click();
      await frame();
      box = await protocolBox();
      assert.deepEqual([box.error, box.invalid], ['请选择或输入接口协议。', 'true']);
      await page.locator('#protocol-input').fill('chat/completions');
      await frame();
      assert.equal((await protocolBox()).error, '', 'typing clears the refusal');
      await page.locator('#save').click();
      await frame();
      box = await protocolBox();
      log('V path without a leading slash', box);
      assert.deepEqual([box.error, box.invalid], ['接口协议必须是以 / 开头的路径。', 'true']);
      await page.locator('#protocol-input').fill('');
      await page.locator('#protocol-input').press('ArrowDown');
      await frame();
      box = await protocolBox();
      log('V list opened', box);
      assert.deepEqual([box.popoverHidden, box.expanded, box.active, box.focused], [false, 'true', 'protocol-option-0', 'protocol-input']);
      assert.deepEqual(box.options.map((option) => option.name), ['OpenAI Chat Completions', 'Anthropic Messages', 'OpenAI Responses', '自定义协议']);
      assert.deepEqual(box.options.map((option) => option.path), ['/chat/completions', '/v1/messages', '/responses', '直接请求接口地址，不拼接路径']);
      assert.equal(await page.evaluate(() => document.querySelectorAll('#protocol-options .protocol-divider').length), 1, 'one divider in the list');
      assert.equal(await page.evaluate(() => {
        const items = [...document.getElementById('protocol-options').children];
        const at = items.findIndex((item) => item.contains(document.getElementById('protocol-option-3')));
        return at > 0 && items[at - 1].classList.contains('protocol-divider');
      }), true, 'the divider sits right before the fourth choice');
      await page.keyboard.press('ArrowDown');
      await page.keyboard.press('ArrowDown');
      await frame();
      box = await protocolBox();
      assert.deepEqual([box.active, box.options.map((option) => option.marked)], ['protocol-option-2', [false, false, true, false]]);
      await page.keyboard.press('Enter');
      await frame();
      box = await protocolBox();
      log('V picked with the keyboard', box);
      assert.deepEqual([box.value, box.popoverHidden, box.expanded, box.focused], ['/responses', true, 'false', 'protocol-input']);
      await page.locator('#protocol-toggle').click();
      await frame();
      assert.equal((await protocolBox()).popoverHidden, false, 'the arrow opens the list');
      await page.locator('#protocol-option-1').click();
      await frame();
      box = await protocolBox();
      log('V picked with the mouse', box);
      assert.deepEqual([box.value, box.popoverHidden, box.options[1].selected], ['/v1/messages', true, 'true']);
      await shot('V-custom-protocol');
      // 「自定义协议」 is the fourth choice: picking it sends to the base URL
      // exactly as typed, and typing over it goes back to a request path.
      await page.locator('#protocol-input').fill('');
      await page.locator('#protocol-input').press('ArrowDown');
      await frame();
      box = await protocolBox();
      assert.equal(box.options.length, 4, 'four choices in the list');
      assert.deepEqual([box.options[3].name, box.options[3].path, box.options[3].selected], ['自定义协议', '直接请求接口地址，不拼接路径', 'false']);
      await page.keyboard.press('ArrowDown');
      await page.keyboard.press('ArrowDown');
      await page.keyboard.press('ArrowDown');
      await frame();
      assert.equal((await protocolBox()).active, 'protocol-option-3', 'the marker reaches the fourth choice');
      await page.keyboard.press('Enter');
      await frame();
      box = await protocolBox();
      const mono = await page.evaluate(() => document.getElementById('protocol-input').classList.contains('mono'));
      assert.deepEqual([box.value, box.popoverHidden, mono], ['自定义协议', true, false]);
      await page.locator('#save').click();
      await frame();
      assert.equal((await protocolBox()).error, '', '「自定义协议」 saves without a protocol refusal');
      await page.locator('#protocol-input').focus();
      await page.keyboard.type('x');
      await frame();
      assert.equal((await protocolBox()).value, 'x', 'typing over 「自定义协议」 replaces it whole');
      await page.locator('#save').click();
      await frame();
      assert.equal((await protocolBox()).error, '接口协议必须是以 / 开头的路径。');
      await page.locator('#protocol-input').fill('/my/own/path');
      await frame();
      assert.equal((await protocolBox()).value, '/my/own/path', 'a path of the reader\'s own stays as typed');
      await page.locator('#protocol-input').press('ArrowDown');
      await frame();
      assert.equal((await protocolBox()).popoverHidden, false);
      await page.locator('#protocol-input').press('Escape');
      await frame();
      assert.equal((await protocolBox()).popoverHidden, true, 'Escape closes the list');
      await page.locator('#protocol-toggle').click();
      await frame();
      // The page title sits above the open list, where a person would click to dismiss it.
      await page.locator('.page-title').click();
      await frame();
      assert.equal((await protocolBox()).popoverHidden, true, 'a click outside closes the list');
      // Another provider takes the select back, and coming back to custom starts empty.
      await chooseProvider('zhipuai');
      box = await protocolBox();
      assert.deepEqual([box.selectHidden, box.boxHidden], [false, true]);
      await chooseProvider('custom');
      box = await protocolBox();
      assert.deepEqual([box.selectHidden, box.boxHidden, box.value], [true, false, '']);
    });

    await check('W a catalog miss offers 关闭 in the dropdown only once it is ticked', async () => {
      const blank = await row('custom', 'prototype-manual-levels');
      log('W unticked', blank);
      assert.equal(blank.hidden.efforts, false, 'the boxes answer a miss');
      assert.equal(blank.hidden.default, true, 'no dropdown while nothing is ticked');
      await page.locator('#effort-boxes input[data-effort="high"]').click();
      await frame();
      const highOnly = await readState();
      log('W high only', highOnly);
      expectRow(highOnly, { options: ['high'], selected: 'high', selectedLabel: '高' });
      await page.locator('#effort-boxes input[data-effort="low"]').click();
      await frame();
      const lowHigh = await readState();
      log('W low+high', lowHigh);
      expectRow(lowHigh, { options: ['low', 'high'], selected: 'high', selectedLabel: '高' });
      await page.locator('#effort-boxes input[data-effort="none"]').click();
      await frame();
      const withNone = await readState();
      log('W none joined', withNone);
      expectRow(withNone, { options: ['none', 'low', 'high'], selected: 'high', selectedLabel: '高' });
      await page.locator('#default-effort').selectOption('none');
      await frame();
      await page.locator('#effort-boxes input[data-effort="none"]').click();
      await frame();
      const noneGone = await readState();
      log('W none unticked', noneGone);
      expectRow(noneGone, { options: ['low', 'high'], selected: 'high', selectedLabel: '高' });
    });

    await check('X1 a miss on the Messages line is offered only what that client sends: 关闭 then 低 to 致致, no 极低', async () => {
      await row('custom', 'prototype-manual-levels');
      await page.locator('#protocol-input').fill('/v1/messages');
      await frame();
      const messages = await readState();
      log('X1 messages', messages);
      assert.equal(messages.hidden.efforts, false, 'the boxes answer a miss');
      assert.deepEqual(messages.boxes.map((box) => box.level), ['none', 'low', 'medium', 'high', 'xhigh', 'max'], 'the Messages client offers 关闭 and 低 to 致致');
      assert.equal(messages.boxes[0].label, '关闭', 'the first box is 关闭');
      assert(!messages.boxes.some((box) => box.label === '极低'), 'no 极低 on the Messages line');
      await page.locator('#protocol-input').fill('/chat/completions');
      await frame();
      const openai = await readState();
      log('X1 openai', openai);
      assert.deepEqual(openai.boxes.map((box) => box.level), ['none', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max'], 'the Chat Completions client offers every level');
    });

    await check('X2 a tick the protocol cannot send goes with the protocol', async () => {
      await row('custom', 'prototype-manual-levels');
      await page.locator('#protocol-input').fill('/chat/completions');
      await frame();
      await page.locator('#effort-boxes input[data-effort="minimal"]').click();
      await page.locator('#effort-boxes input[data-effort="low"]').click();
      await frame();
      const ticked = await readState();
      log('X2 ticked', ticked);
      expectRow(ticked, { options: ['minimal', 'low'] });
      await page.locator('#protocol-input').fill('/v1/messages');
      await frame();
      const narrowed = await readState();
      log('X2 narrowed', narrowed);
      assert.equal(await page.locator('#effort-boxes input[data-effort="minimal"]').count(), 0, 'minimal is gone with the protocol');
      assert.equal(await page.locator('#effort-boxes input[data-effort="low"]').isChecked(), true, 'low survives the switch');
      expectRow(narrowed, { options: ['low'] });
    });

    await check('X3 a catalog model with a toggle leads its levels with 关闭', async () => {
      const state = await row('zhipuai', 'glm-5.2');
      log('X3', state);
      assert.equal(state.hidden.efforts, true, 'a hit hides the boxes');
      assert.equal(state.hidden.default, false, 'the dropdown answers');
      expectRow(state, { catalogKey: 'zhipuai/glm-5.2', options: ['none', 'high', 'max'], firstLabel: '关闭', selected: 'high' });
    });

    await check('X4 a catalog hit is trimmed by its line too', async () => {
      await row('custom', 'gpt-5', 'openai');
      await page.locator('#protocol-input').fill('/v1/messages');
      await frame();
      const messages = await readState();
      log('X4 messages', messages);
      assert.equal(messages.hidden.efforts, true, 'a hit offers the dropdown, not the boxes');
      expectRow(messages, { options: ['low', 'medium', 'high'] });
      await page.locator('#protocol-input').fill('/chat/completions');
      await frame();
      const openai = await readState();
      log('X4 openai', openai);
      expectRow(openai, { options: ['minimal', 'low', 'medium', 'high'] });
    });

    await check('X5 a registered line that changes the protocol narrows the boxes with it', async () => {
      await row('zhipuai', 'prototype-manual-levels');
      await page.locator('#base-url').fill('https://open.bigmodel.cn/api/anthropic');
      await frame();
      const anthropic = await readState();
      log('X5 anthropic line', anthropic);
      const protocol = await page.locator('#protocol').evaluate((node) => ({ value: node.value, disabled: node.disabled }));
      assert.equal(protocol.value, 'anthropic', 'the line fixes the protocol');
      assert.equal(protocol.disabled, true, 'the protocol is greyed out');
      // A provider that names its own efforts answers with the dropdown, not
      // the boxes; the line's protocol is what trims that answer (探针 X5).
      expectRow(anthropic, { options: ['low', 'medium', 'high'] });
      await page.locator('#base-url').fill('https://open.bigmodel.cn/api/paas/v4');
      await frame();
      const openai = await readState();
      log('X5 openai line', openai);
      expectRow(openai, { options: ['minimal', 'low', 'medium', 'high'] });
    });

    assert.deepEqual(errors, [], 'browser console errors');
    assert.deepEqual(network, [], 'the page must not ask the network for anything');
    console.log(`PASS: ${results.length} checks + 1 load smoke`);
  } catch (error) {
    failure = error;
  } finally {
    await browser.close();
  }

  if (failure) {
    console.error(`FAIL after ${results.length} checks: ${failure.message}`);
    console.error(failure.stack);
    process.exit(1);
  }
})();
