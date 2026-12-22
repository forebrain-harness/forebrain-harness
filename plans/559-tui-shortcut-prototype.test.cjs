// Regression for the /shortcut multi-tab panel prototype:
// plans/559-tui-shortcut-prototype.html
//
//   node plans/559-tui-shortcut-prototype.test.cjs
//
// PROTOTYPE_SHOT_DIR saves per-scene screenshots there; PROTOTYPE_SHOTS=1 turns
// the screenshot pass on. No network: the page is served from this directory.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const http = require('node:http');
const os = require('node:os');
const path = require('node:path');
const vm = require('node:vm');
const { createRequire } = require('node:module');

const root = path.resolve(__dirname, '..');
const { chromium } = createRequire(path.join(root, 'frontend/package.json'))('@playwright/test');
const htmlPath = path.join(__dirname, '559-tui-shortcut-prototype.html');
const html = fs.readFileSync(htmlPath, 'utf8');
new vm.Script(html.match(/<script>([\s\S]*)<\/script>/)[1]);
assert(!html.includes('\u00b7'), 'Middle-dot separators are forbidden');
assert(!html.includes('\u2014'), 'Em dashes are forbidden');
assert(!/\bdashed\b/i.test(html), 'No dashed placeholder markers');
assert(/connect-src 'none'/.test(html), 'Prototype must stay zero-network');

const server = http.createServer((req, res) => {
  const file = path.join(__dirname, path.basename(req.url.split('?')[0] || 'index.html'));
  if (!file.startsWith(__dirname) || !fs.existsSync(file)) { res.writeHead(404); res.end(); return; }
  res.writeHead(200, { 'content-type': 'text/html; charset=utf-8' });
  res.end(fs.readFileSync(file));
});

(async () => {
  await new Promise((resolve) => server.listen(0, '127.0.0.1', resolve));
  const origin = `http://127.0.0.1:${server.address().port}`;
  const browser = await chromium.launch({ headless: true });
  const errors = [];
  const results = [];
  const check = async (label, fn) => { await fn(); results.push(label); };

  try {
    const page = await browser.newPage({ viewport: { width: 1320, height: 1200 } });
    page.on('pageerror', (error) => errors.push(error.message));
    await page.goto(`${origin}/559-tui-shortcut-prototype.html`);
    await page.evaluate(() => new Promise(requestAnimationFrame));
    const shotDir = process.env.PROTOTYPE_SHOTS === '1'
      ? (process.env.PROTOTYPE_SHOT_DIR || path.join(os.tmpdir(), 'forebrain-559-shots'))
      : null;
    if (shotDir) fs.mkdirSync(shotDir, { recursive: true });
    const shot = async (name) => {
      if (shotDir) await page.screenshot({ path: path.join(shotDir, name + '.png'), fullPage: true });
    };
    const rows = () => page.evaluate(() =>
      [...document.querySelectorAll('#grid .row')].map((r) => r.textContent));
    const press = (key) => page.evaluate((k) => window.shortcutPrototype.press(k), key);
    const state = () => page.evaluate(() => {
      const s = window.shortcutPrototype.state;
      return { scene: s.scene, tab: s.tab, top: s.top, cols: s.cols, rows: s.rows, draft: s.draft };
    });

    await check('content table shape', async () => {
      const shape = await page.evaluate(() => {
        const g = window.shortcutPrototype.groups;
        return {
          titles: g.map((x) => x.title),
          counts: g.map((x) => x.rows.length),
          total: g.reduce((n, x) => n + x.rows.length, 0),
          maxKey: Math.max(...g.flatMap((x) => x.rows.map((r) => r[0].length))),
          body: window.shortcutPrototype.bodyLines().length,
        };
      });
      assert.deepEqual(shape.titles,
        ['General', 'Input', 'While running', 'Panels and lists', 'Approvals', 'Mouse']);
      assert.deepEqual(shape.counts, [15, 7, 5, 13, 8, 11]);
      assert.equal(shape.total, 59);
      assert.ok(shape.maxKey <= 22, 'key column overflow: ' + shape.maxKey);
      assert.equal(shape.body, 70); // 59 rows + 6 headers + 5 blanks (plain-text fallback)
    });

    await check('panel opens on General tab with chrome bar and hint', async () => {
      const s = await state();
      assert.equal(s.scene, 'panel');
      assert.equal(s.tab, 0);
      assert.equal(s.top, 0);
      const r = await rows();
      assert.equal(r.length, 40);
      const bar = r.find((x) => x.includes('General 15') && x.includes('Input 7'));
      assert.ok(bar, 'wide chrome chips with counts');
      assert.ok(bar.includes('Panels and lists 13'), 'all six chips on one row at 120');
      const active = await page.evaluate(() => {
        const el = [...document.querySelectorAll('#grid .row')]
          .find((x) => x.textContent.includes('General 15'));
        const span = [...el.querySelectorAll('span')].find((x) => x.textContent.startsWith('General 15'));
        return span.className;
      });
      assert.ok(active.includes('fg110') && active.includes('b') && active.includes('ul'),
        'active tab 110 bold underline: ' + active);
      assert.ok(r.some((x) => x.startsWith('  esc to close tab to switch pgup/pgdn to scroll')), 'status hint lowercase');
      assert.ok(r.some((x) => x.includes('Send the message')), 'General rows shown');
      assert.ok(!r.some((x) => x.includes('more')), '40-row terminal fits every tab, no scroll note');
      const enter = r.find((x) => x.includes('Enter') && x.includes('Send the message'));
      assert.equal(enter.indexOf('Send the message'), 26); // 2 indent + 22 key + 2 gap
      await shot('01-panel-general-120x40');
    });

    await check('tab switching wraps and resets scroll', async () => {
      await press('ArrowRight');
      let s = await state();
      assert.equal(s.tab, 1);
      let r = await rows();
      assert.ok(r.some((x) => x.includes('Paste clipboard image')), 'Composer rows');
      assert.ok(!r.some((x) => x.includes('Send the message')), 'General rows gone');
      await press('Tab');
      assert.equal((await state()).tab, 2);
      await press('ArrowLeft');
      assert.equal((await state()).tab, 1);
      await press('ArrowLeft');
      assert.equal((await state()).tab, 0);
      await press('ArrowLeft');
      assert.equal((await state()).tab, 5, 'left wraps to Mouse');
      r = await rows();
      assert.ok(r.some((x) => x.includes('Open the listed agents')), 'Mouse rows');
      await shot('02-panel-mouse-120x40');
      await press('Tab');
      assert.equal((await state()).tab, 0, 'right wraps back to General');
    });

    await check('24-row terminal scrolls within a tab', async () => {
      await page.evaluate(() => window.shortcutPrototype.setRows(24));
      let r = await rows();
      assert.equal(r.length, 24);
      assert.ok(r.some((x) => x.startsWith('  ↓ 8 more')), 'General 15 rows in room 7');
      await press('ArrowDown');
      r = await rows();
      assert.ok(r.some((x) => x.startsWith('  ↑ 1 more ↓ 7 more')), 'one down');
      await press('PageDown');
      r = await rows();
      assert.ok(r.some((x) => x.startsWith('  ↑ 8 more')), 'bottom (PageDown clamps at maxTop 8)');
      assert.ok(!r.some((x) => x.includes('↓') && x.includes('more')), 'no below note at bottom');
      await press('PageUp');
      assert.equal((await state()).top, 0, 'PageUp clamps at top');
      await press('ArrowRight');
      assert.equal((await state()).top, 0, 'tab switch resets scroll');
      await shot('03-panel-general-120x24');
      await page.evaluate(() => window.shortcutPrototype.setRows(40));
    });

    await check('Esc closes to idle without transcript rows', async () => {
      await press('Escape');
      const s = await state();
      assert.equal(s.scene, 'idle');
      const r = await rows();
      assert.equal(r.length, 40);
      assert.ok(r.some((x) => x.includes('把这周合入 dev 的改动整理成发布清单')), 'transcript intact');
      assert.ok(r.some((x) => x.includes('Worked for 1s')), 'worked rule intact');
      assert.ok(!r.some((x) => x.includes('General 15')), 'panel gone');
      await shot('04-idle-120');
    });

    await check('slash picker flow: / then shortcut then Enter', async () => {
      await press('/');
      let s = await state();
      assert.equal(s.scene, 'picker');
      let r = await rows();
      assert.ok(r.some((x) => x.includes('Commands')), 'Commands group');
      assert.ok(r.some((x) => x.includes('❯ /model')), 'cursor on first row');
      for (const ch of 'shortcut') await press(ch);
      s = await state();
      assert.equal(s.draft, '/shortcut');
      r = await rows();
      assert.ok(r.some((x) => x.includes('❯ /shortcut')), 'filtered to the cursor row');
      assert.ok(!r.some((x) => x.includes('/model')), 'other commands filtered out');
      await shot('05-picker-filtered-120');
      await press('Enter');
      s = await state();
      assert.equal(s.scene, 'panel');
      assert.equal(s.tab, 0);
      assert.equal(s.top, 0);
    });

    await check('68 columns: narrow chips, no wrap, no overflow', async () => {
      await page.evaluate(() => window.shortcutPrototype.setCols(68));
      const r = await rows();
      assert.equal(r.length, 40);
      for (const x of r) assert.ok(x.length <= 68, 'row over 68 cells: ' + JSON.stringify(x));
      const bar = r.find((x) => x.includes('General') && x.includes('Approvals'));
      assert.ok(bar, 'narrow chrome bar');
      assert.ok(!bar.includes('15'), 'narrow chips carry no counts');
      assert.ok(bar.includes('Running') && bar.includes('Panels'), 'short labels');
      await press('ArrowRight'); // Input
      await press('ArrowDown');
      await press('ArrowDown');
      await press('ArrowDown');
      const r2 = await rows();
      const tab = r2.find((x) => x.includes('Tab') && x.includes('Accept suggestion'));
      assert.ok(tab, 'longest description row reachable');
      assert.equal(tab.indexOf('Accept suggestion'), 26);
      assert.ok(tab.includes('queue follow-up'), 'description stays on one row');
      const overflow = await page.evaluate(() => {
        const g = document.querySelector('#grid');
        return g.scrollWidth > g.parentElement.clientWidth + 1;
      });
      assert.ok(!overflow, 'grid must not overflow the terminal box');
      await shot('06-panel-composer-68x40');
      await page.evaluate(() => { window.shortcutPrototype.setCols(120); window.shortcutPrototype.reset(); });
    });

    await check('zero page errors', async () => {
      assert.deepEqual(errors, []);
    });

    console.log('passed=' + results.length);
    for (const label of results) console.log('  ok ' + label);
    if (shotDir) console.log('shots: ' + shotDir);
  } finally {
    await browser.close();
    server.close();
  }
})().catch((err) => { console.error(err); process.exit(1); });