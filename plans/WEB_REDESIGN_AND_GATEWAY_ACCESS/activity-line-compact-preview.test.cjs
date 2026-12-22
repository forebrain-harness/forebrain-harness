// Regression for the compact activity-line design sheet: the page named after
// this file (plans/WEB_REDESIGN_AND_GATEWAY_ACCESS/activity-line-compact-preview.html).
//
//   python3 -m http.server 8766 --bind 127.0.0.1 \
//     --directory plans/WEB_REDESIGN_AND_GATEWAY_ACCESS   # background
//   node plans/WEB_REDESIGN_AND_GATEWAY_ACCESS/activity-line-compact-preview.test.cjs
//
// PROTOTYPE_ORIGIN points at another server.
//
// What it pins: the house rules for a design sheet (zero network, no middle-dot
// separators, no dashed markers, no em dash); the compact rail (no gap between
// steps, 22px rows, 14px glyph-only nodes, 22px content column that lines up
// with the fold handle's label); the answer's own boundary (hairline visible
// only while the fold is open, answer 15px against a 12px rail); the before
// view reproducing today's metrics; every scene and toggle working with no
// page error; and the narrow viewport holding without overflow.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const { createRequire } = require('node:module');
const root = process.env.FOREBRAIN_REPO || path.resolve(__dirname, '../..');
const { chromium } = createRequire(path.join(root, 'frontend/package.json'))('@playwright/test');

const name = path.basename(__filename, '.test.cjs');
const origin = process.env.PROTOTYPE_ORIGIN || 'http://127.0.0.1:8766';
const html = fs.readFileSync(path.join(__dirname, name + '.html'), 'utf8');

let passed = 0;
const browserErrors = [];
function ok(label, cond, extra) {
  assert(cond, label + (extra ? ' :: ' + JSON.stringify(extra) : ''));
  passed++;
}

new vm.Script(html.match(/<script>([\s\S]*)<\/script>/)[1]);
ok('script parses', true);
ok('zero network', /connect-src 'none'/.test(html));
ok('no middle-dot separators', !html.includes('\u00b7'));
ok('no dashed markers', !/dashed/i.test(html));
ok('no em dash in copy', !html.includes('\u2014'));
ok('reduced motion respected', /prefers-reduced-motion/.test(html));

const SCENES = ['done', 'running', 'failed'];

(async () => {
  const browser = await chromium.launch();
  const page = await browser.newPage({ viewport: { width: 1280, height: 1000 } });
  page.on('pageerror', (e) => browserErrors.push(String(e)));
  page.on('console', (m) => { if (m.type() === 'error') browserErrors.push(m.text()); });
  await page.goto(origin + '/' + name + '.html', { waitUntil: 'load' });

  const scene = async (s) => {
    await page.click(`[data-set="scene"][data-value="${s}"]`);
    await page.waitForTimeout(60);
  };
  const view = async (v) => {
    await page.click(`[data-set="view"][data-value="${v}"]`);
    await page.waitForTimeout(60);
  };
  const theme = async (v) => {
    await page.click(`[data-set="theme"][data-value="${v}"]`);
    await page.waitForTimeout(60);
  };
  const css = (sel, prop) => page.locator(sel).first().evaluate((el, p) => getComputedStyle(el).getPropertyValue(p), prop);
  const px = async (sel, prop) => parseFloat(await css(sel, prop));
  const box = (sel) => page.locator(sel).first().boundingBox();

  // WCAG contrast of a text node against the first opaque ancestor background.
  const contrast = (sel) => page.locator(sel).first().evaluate((el) => {
    const lin = (c) => { c /= 255; return c <= 0.03928 ? c / 12.92 : Math.pow((c + 0.055) / 1.055, 2.4); };
    const lum = (rgb) => 0.2126 * lin(rgb[0]) + 0.7152 * lin(rgb[1]) + 0.0722 * lin(rgb[2]);
    const parse = (s) => (s.match(/[\d.]+/g) || []).map(Number);
    const fg = parse(getComputedStyle(el).color);
    let node = el, bg = [255, 255, 255];
    while (node) {
      const parts = parse(getComputedStyle(node).backgroundColor);
      if (parts.length >= 3 && (parts.length < 4 || parts[3] > 0)) { bg = parts; break; }
      node = node.parentElement;
    }
    const a = lum(fg) + 0.05, b = lum(bg) + 0.05;
    return Math.round((Math.max(a, b) / Math.min(a, b)) * 100) / 100;
  });

  const app = '#app';
  const doneFold = '.scene--done .fold';

  // ---- every scene renders with its own turn ----
  for (const s of SCENES) {
    await scene(s);
    ok(`scene ${s}: visible`, await page.locator(`.scene--${s}`).isVisible());
    ok(`scene ${s}: one turn`, await page.locator(`.scene--${s} .turn`).count() === 1);
    const others = SCENES.filter((o) => o !== s);
    for (const o of others) {
      ok(`scene ${s}: ${o} hidden`, !(await page.locator(`.scene--${o}`).isVisible()));
    }
  }

  // ---- after (the compact rail) ----
  await scene('done');
  await theme('dark');
  await view('after');
  ok('after: default view is after', await page.getAttribute(app, 'data-view') === 'after');
  ok('after: no gap between steps', await px('.rail', 'row-gap') === 0);
  // step pitch: one row plus its 2px paddings
  const rows = await page.locator('.scene--done .row-h').evaluateAll((els) => els.map((el) => el.getBoundingClientRect().height));
  ok('after: rows are compact (22 to 24px)', rows.every((h) => h >= 21 && h <= 24), rows);
  ok('after: node is 14px', await px('.scene--done .node', 'width') === 14);
  ok('after: node has no ring', (await css('.scene--done .node--ok', 'box-shadow')) === 'none');
  ok('after: rail line is 1px', (await page.locator('.rail').first().evaluate((el) => parseFloat(getComputedStyle(el, '::before').width))) === 1);
  const sealX = (await box(doneFold + ' .fold-h .seal')).x;
  const labelX = (await box(doneFold + ' .fold-h .worked-label')).x;
  const bodyX = await box('.scene--done .step .body').then((b) => b.x);
  ok('after: content column lines up with the fold label', Math.abs(bodyX - labelX) < 1.5, { bodyX, labelX });
  ok('after: content column sits 22px from the seal', Math.abs(bodyX - sealX - 22) < 1.5, { bodyX, sealX });
  ok('after: node glyph is a plain mark', await px('.scene--done .row-think .lbl', 'font-size') === 11.5);
  ok('after: action word is 12px', await px('.scene--done .row-h .verb', 'font-size') === 12);
  ok('after: target is 11.5px mono', await px('.scene--done .row-h .tgt', 'font-size') === 11.5);
  ok('after: target is not full ink', (await css('.scene--done .row-h .tgt', 'color')) !== (await css('.answer', 'color')));

  // ---- assistant messages inside the process ----
  const saySel = '.scene--done .step .say';
  ok('narration: the in-process assistant message hangs on the seal node',
    await page.locator('.scene--done .step:has(.say) .node .seal-svg').count() === 1);
  const saySize = parseFloat(await css(saySel, 'font-size'));
  const ansSize = parseFloat(await css('.scene--done .answer', 'font-size'));
  ok('narration: smaller than the answer', saySize < ansSize, { saySize, ansSize });
  ok('narration: quieter ink than the answer', (await css(saySel, 'color')) !== (await css('.scene--done .answer', 'color')));
  ok('narration: starts at the content column', Math.abs((await box(saySel)).x - bodyX) < 1.5);
  ok('narration: carries no paragraph margin', await px(saySel, 'margin-top') === 0);

  // ---- the block: the process sits on its own surface (default soft) ----
  const pageBg = await css(app, 'background-color');
  ok('block: default is the soft surface', await page.getAttribute(app, 'data-block') === 'soft');
  const softBg = await css(doneFold, 'background-color');
  ok('block: the fold carries its own surface', softBg !== pageBg, { softBg, pageBg });
  ok('block: node masks the rail in the block colour', (await css('.scene--done .node--ok', 'background-color')) === softBg);
  ok('block: no hairline once the block is there', !(await page.locator('.scene--done .answer-break').isVisible()));
  const foldBox = await box(doneFold);
  const ansBox = await box('.scene--done .answer');
  const blockGap = ansBox.y - (foldBox.y + foldBox.height);
  ok('block: answer sits 12px under the block', blockGap >= 10 && blockGap <= 14, { blockGap });
  ok('block: the tint bleeds past the answer on both sides',
    Math.abs(foldBox.x - (ansBox.x - 12)) < 1.5
    && Math.abs((foldBox.x + foldBox.width) - (ansBox.x + ansBox.width + 12)) < 1.5,
    { foldX: foldBox.x, ansX: ansBox.x, foldW: foldBox.width, ansW: ansBox.width });
  ok('block: the answer stays unframed', (await css('.scene--done .answer', 'background-color')) === 'rgba(0, 0, 0, 0)');

  // an opened result panel reverses back to the page surface
  await page.locator('.scene--done .row-h[aria-controls="d-run-1"]').click();
  ok('block: a panel inside the block reads on the page surface',
    (await css('#d-run-1 .panel', 'background-color')) === pageBg);
  ok('block: narration inline code inverts on the block too',
    (await css('.scene--done .step .say code', 'background-color')) === pageBg);
  await page.locator('.scene--done .row-h[aria-controls="d-run-1"]').click();

  // ---- deep: one step up from the soft surface, same tokens ----
  await page.locator('[data-set="block"][data-value="deep"]').click();
  const deepBg = await css(doneFold, 'background-color');
  ok('block: deep is a different surface than soft', deepBg !== softBg && deepBg !== pageBg, { deepBg, softBg, pageBg });
  for (const [label, sel] of [['verb', '.scene--done .row-h .verb'], ['target', '.scene--done .row-h .tgt']]) {
    const ratio = await contrast(sel);
    ok(`deep dark AA: ${label}`, ratio >= 4.5, { ratio });
  }
  await page.locator('[data-set="block"][data-value="soft"]').click();

  // ---- answer boundary (block off: hairline + spacing) ----
  await page.locator('[data-set="block"][data-value="none"]').click();
  ok('none: fold has no surface of its own', (await css(doneFold, 'background-color')) === 'rgba(0, 0, 0, 0)');
  ok('none: answer break is drawn while open', await page.locator('.scene--done .answer-break').isVisible());
  const breakBox = await box('.scene--done .answer-break');
  ok('none: break spans the answer width', Math.abs(breakBox.width - ansBox.width) < 1.5, { breakBox, ansBox });
  ok('none: answer starts below the break', ansBox.y > breakBox.y + 10);
  ok('after: answer sits left of the activity column', ansBox.x < bodyX - 20, { ansX: ansBox.x, bodyX });
  ok('after: answer is 15px', await px('.scene--done .answer', 'font-size') === 15);
  ok('after: answer ink is full weight', (await css('.scene--done .answer', 'color')) === (await css(app, 'color')));
  for (const [label, sel] of [['answer', '.scene--done .answer'], ['verb', '.scene--done .row-h .verb'], ['target', '.scene--done .row-h .tgt'], ['thinking', '.scene--done .row-think .lbl'], ['narration', '.scene--done .step .say']]) {
    const ratio = await contrast(sel);
    ok(`dark AA: ${label}`, ratio >= 4.5, { ratio });
  }
  await theme('light');
  for (const [label, sel] of [['answer', '.scene--done .answer'], ['verb', '.scene--done .row-h .verb'], ['target', '.scene--done .row-h .tgt'], ['thinking', '.scene--done .row-think .lbl'], ['narration', '.scene--done .step .say']]) {
    const ratio = await contrast(sel);
    ok(`light AA: ${label}`, ratio >= 4.5, { ratio });
  }
  await theme('dark');
  await page.locator('[data-set="block"][data-value="soft"]').click();

  // ---- rows and the fold are real controls ----
  const thinkBtn = page.locator('.scene--done .row-think').first();
  const thinkPanel = page.locator('#d-think-1');
  ok('thinking row: starts closed', await thinkBtn.getAttribute('aria-expanded') === 'false' && !(await thinkPanel.isVisible()));
  await thinkBtn.click();
  ok('thinking row: opens on click', await thinkBtn.getAttribute('aria-expanded') === 'true' && await thinkPanel.isVisible());
  await thinkBtn.click();
  ok('thinking row: closes again', await thinkBtn.getAttribute('aria-expanded') === 'false' && !(await thinkPanel.isVisible()));
  const runBtn = page.locator('.scene--done .row-h[aria-controls="d-run-1"]');
  await runBtn.click();
  ok('tool row: opens its panel', await page.locator('#d-run-1').isVisible());
  await runBtn.click();
  ok('tool row: closes its panel', !(await page.locator('#d-run-1').isVisible()));
  ok('after: eye marks only the truncated rows', await page.locator('.scene--done .eye').count() === 2);

  // ---- running and failed states carry their marks ----
  await scene('running');
  ok('running: spinner node is brand', await page.locator('.scene--running .node--spin').count() === 1);
  ok('running: no answer yet', await page.locator('.scene--running .answer').count() === 0);
  ok('running: narration sits on the line', await page.locator('.scene--running .say').count() === 1);
  await scene('failed');
  ok('failed: error node is drawn', await page.locator('.scene--failed .node--bad').count() === 1);
  ok('failed: an assistant message sits inside the process too', await page.locator('.scene--failed .step .say').count() === 1);
  ok('failed: failure verb is worded', /运行失败/.test(await page.locator('.scene--failed .row-h[aria-controls="f-run"] .verb').innerText()));
  ok('failed: answer still follows the block',
    (await box('.scene--failed .answer')).y > (await box('.scene--failed .fold')).y + 30);

  // ---- folded: the break is not drawn a second time ----
  await scene('done');
  await page.locator('[data-set="block"][data-value="none"]').click();
  await page.click(doneFold + ' .fold-h');
  await page.waitForTimeout(260);
  ok('folded: fold closes', await page.getAttribute(doneFold, 'data-open') === '0');
  ok('folded: rail has no height', (await box(doneFold + ' .fold-b')).height < 1);
  ok('folded: no answer break', !(await page.locator('.scene--done .answer-break').isVisible()));
  ok('folded: answer still 12px below the handle',
    (await box('.scene--done .answer')).y - (await box(doneFold + ' .fold-h')).y > 30);
  await page.click(doneFold + ' .fold-h');
  await page.waitForTimeout(260);
  ok('open again: break returns', await page.locator('.scene--done .answer-break').isVisible());
  await page.locator('[data-set="block"][data-value="soft"]').click();

  // ---- before: today's metrics, for contrast ----
  await view('before');
  ok('before: the block toggle does not touch today\'s view', (await css(doneFold, 'background-color')) === 'rgba(0, 0, 0, 0)');
  ok('before: steps keep the 10px grid gap', await px('.rail', 'row-gap') === 10);
  ok('before: node is 16px', await px('.scene--done .node', 'width') === 16);
  ok('before: node carries its ring', (await css('.scene--done .node--ok', 'box-shadow')) !== 'none');
  ok('before: content column is 28px in', Math.abs((await box('.scene--done .step .body')).x - sealX - 28) < 1.5);
  ok('before: no answer break', !(await page.locator('.scene--done .answer-break').isVisible()));
  const beforeRows = await page.locator('.scene--done .row-h').evaluateAll((els) => els.map((el) => el.getBoundingClientRect().height));
  ok('before: rows are taller than the compact rail', beforeRows.some((h) => h >= 30), beforeRows);
  await view('after');

  // ---- narrow viewport: nothing escapes ----
  await page.setViewportSize({ width: 390, height: 844 });
  await page.waitForTimeout(80);
  const docOverflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
  ok('narrow: no page overflow', docOverflow <= 0, { docOverflow });
  const appOverflow = await page.locator(app).evaluate((el) => el.scrollWidth - el.clientWidth);
  ok('narrow: app holds', appOverflow <= 0, { appOverflow });

  ok('no browser errors', browserErrors.length === 0, browserErrors);
  await browser.close();
  console.log(JSON.stringify({ passed, browserErrors }, null, 2));
})().catch((e) => { console.error(e.message); console.error(JSON.stringify({ passed, browserErrors }, null, 2)); process.exit(1); });
