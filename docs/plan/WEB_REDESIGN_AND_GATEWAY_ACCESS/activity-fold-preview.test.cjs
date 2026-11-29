// Regression for the activity-fold design sheet: the page named after this file
// (docs/plan/WEB_REDESIGN_AND_GATEWAY_ACCESS/activity-fold-preview.html).
//
//   python3 -m http.server 8766 --bind 127.0.0.1 \
//     --directory docs/plan/WEB_REDESIGN_AND_GATEWAY_ACCESS   # background
//   node docs/plan/WEB_REDESIGN_AND_GATEWAY_ACCESS/activity-fold-preview.test.cjs
//
// PROTOTYPE_ORIGIN points at another server; PROTOTYPE_SHOTS=1 also writes the
// screenshots next to this file.
//
// What it pins: the house rules for a design sheet (zero network, no middle-dot
// separators, no dashed markers); every scene renders with no page error; the
// fold is one object in two states (the rail's line grows from the header's own
// seal); the answer is the turn's only full-weight text and sits left of the
// process; failures and waiting reach the collapsed header; an approval is never
// folded away; a running turn collapses on finish unless the reader opened it;
// the VS Code panel holds at 392px in both themes and all three brand schemes.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const { createRequire } = require('node:module');
const root = process.env.FOREBRAIN_REPO || path.resolve(__dirname, '../../..');
const { chromium } = createRequire(path.join(root, 'frontend/package.json'))('@playwright/test');

const name = path.basename(__filename, '.test.cjs');
const origin = process.env.PROTOTYPE_ORIGIN || 'http://127.0.0.1:8766';
const shots = process.env.PROTOTYPE_SHOTS === '1';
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

const SCENES = ['done', 'open', 'running', 'failed', 'approval', 'plain', 'vscode', 'before'];

(async () => {
  const browser = await chromium.launch();
  const page = await browser.newPage({ viewport: { width: 1280, height: 1000 } });
  page.on('pageerror', (e) => browserErrors.push(String(e)));
  page.on('console', (m) => { if (m.type() === 'error') browserErrors.push(m.text()); });
  await page.goto(origin + '/' + name + '.html', { waitUntil: 'load' });

  const scene = async (s) => {
    await page.click(`[data-scene="${s}"]`);
    await page.waitForTimeout(260);
  };
  const shot = async (tag) => {
    if (!shots) return;
    await page.screenshot({ path: path.join(__dirname, name.replace('-preview', '') + '-shot-' + tag + '.png'), fullPage: false });
  };
  const box = (sel) => page.locator(sel).first().boundingBox();
  const css = (sel, prop) => page.locator(sel).first().evaluate((el, p) => getComputedStyle(el).getPropertyValue(p), prop);

  // WCAG contrast of a text node against the first opaque ancestor background.
  const contrast = (sel) => page.locator(sel).first().evaluate((el) => {
    const lin = (c) => { c /= 255; return c <= 0.03928 ? c / 12.92 : Math.pow((c + 0.055) / 1.055, 2.4); };
    const lum = (rgb) => 0.2126 * lin(rgb[0]) + 0.7152 * lin(rgb[1]) + 0.0722 * lin(rgb[2]);
    const parse = (s) => (s.match(/[\d.]+/g) || []).map(Number);
    const fg = parse(getComputedStyle(el).color);
    let node = el, bg = [255, 255, 255];
    while (node) {
      const c = getComputedStyle(node).backgroundColor;
      const parts = parse(c);
      if (parts.length >= 3 && (parts.length < 4 || parts[3] > 0)) { bg = parts; break; }
      node = node.parentElement;
    }
    const a = lum(fg) + 0.05, b = lum(bg) + 0.05;
    return Math.round((Math.max(a, b) / Math.min(a, b)) * 100) / 100;
  });

  // Every scene renders, and only its own caption is on.
  for (const s of SCENES) {
    await scene(s);
    const visible = await page.locator('[data-cap]:not([hidden])').count();
    ok(`scene ${s}: one caption`, visible === 1, { visible });
    const cap = await page.locator('[data-cap]:not([hidden])').getAttribute('data-cap');
    ok(`scene ${s}: caption matches`, cap === s, { cap });
  }

  // ---- done: collapsed by default, answer is the only full-weight text ----
  await scene('done');
  const doneFold = '[data-turn="done"] .fold';
  ok('done: collapsed', await page.getAttribute(doneFold, 'data-open') === '0');
  ok('done: aria collapsed', await page.getAttribute(doneFold + ' .fold-h', 'aria-expanded') === 'false');
  const closedH = (await box(doneFold + ' .fold-b')).height;
  ok('done: rail has no height when closed', closedH < 1, { closedH });
  ok('done: header reuses chat.workedFor wording',
    /^已工作 /.test(await page.locator(doneFold + ' .t').innerText()));
  ok('done: header carries the step count',
    /8 步/.test(await page.locator(doneFold + ' .n').innerText()));

  const ans = await box('[data-turn="done"] .ans');
  const ansSize = parseFloat(await css('[data-turn="done"] .ans', 'font-size'));
  const headSize = parseFloat(await css(doneFold + ' .fold-h', 'font-size'));
  ok('answer outweighs process chrome', ansSize > headSize, { ansSize, headSize });
  const ansColor = await css('[data-turn="done"] .ans', 'color');
  const headColor = await css(doneFold + ' .fold-h', 'color');
  ok('answer ink differs from chrome ink', ansColor !== headColor, { ansColor, headColor });
  for (const [label, sel] of [['answer', '[data-turn="done"] .ans'], ['fold title', doneFold + ' .t'], ['fold count', doneFold + ' .n'], ['deliverable path', '[data-turn="done"] .arts .p'], ['deliverable tally', '[data-turn="done"] .arts .d']]) {
    const ratio = await contrast(sel);
    ok(`light AA: ${label}`, ratio >= 4.5, { ratio });
  }
  await shot('done-light');

  // ---- open: the rail grows from the header's own seal ----
  await scene('open');
  const openFold = '[data-turn="open"] .fold';
  ok('open: expanded', await page.getAttribute(openFold, 'data-open') === '1');
  const openH = (await box(openFold + ' .fold-b')).height;
  ok('open: rail has height', openH > 200, { openH });
  const sealBox = await box(openFold + ' .fold-h .seal');
  const railLine = await page.locator(openFold + ' .rail').first().evaluate((el) => {
    const r = el.getBoundingClientRect();
    const s = getComputedStyle(el, '::before');
    return { x: r.left + parseFloat(s.left), w: parseFloat(s.width) };
  });
  const sealCx = sealBox.x + sealBox.width / 2;
  ok('rail line runs through the seal centre', Math.abs(railLine.x + railLine.w / 2 - sealCx) < 1.5,
    { lineCx: railLine.x + railLine.w / 2, sealCx });
  const nodeBox = await box(openFold + ' .step .node');
  ok('step nodes share the seal column', Math.abs(nodeBox.x - sealBox.x) < 1.5, { nodeBox: nodeBox.x, sealX: sealBox.x });
  const cardBox = await box(openFold + ' .step .body');
  ok('cards hang 28px in from the line', Math.abs(cardBox.x - sealBox.x - 28) < 1.5, { cardX: cardBox.x, sealX: sealBox.x });
  const openAns = await box('[data-turn="open"] .ans');
  ok('answer sits left of the process cards', openAns.x < cardBox.x - 20, { ansX: openAns.x, cardX: cardBox.x });
  ok('answer owns the full measure', openAns.width > cardBox.width, { ansW: openAns.width, cardW: cardBox.width });
  ok('open: every step kind is drawn',
    await page.locator(openFold + ' .node--think').count() === 1
    && await page.locator(openFold + ' .node--todo').count() === 1
    && await page.locator(openFold + ' .node--say').count() === 1
    && await page.locator(openFold + ' .node--ok').count() === 6);
  // The node column is one size: every node is a 16px box, every glyph inside
  // it a 10px box, and the seal is the node itself rather than a small glyph.
  const nodeMetrics = await page.locator(openFold + ' .node').evaluateAll((nodes) => nodes.map((n) => {
    const r = n.getBoundingClientRect();
    const svg = n.querySelector('svg');
    const s = svg ? svg.getBoundingClientRect() : null;
    return { node: [Math.round(r.width), Math.round(r.height)], glyph: s ? [Math.round(s.width), Math.round(s.height)] : null, seal: Boolean(svg && svg.classList.contains('seal')) };
  }));
  ok('every node is the same 16px box',
    nodeMetrics.every((m) => m.node[0] === 16 && m.node[1] === 16), nodeMetrics);
  ok('every glyph is 10px, the seal is the 16px node',
    nodeMetrics.every((m) => m.glyph && (m.seal ? m.glyph[0] === 16 && m.glyph[1] === 16 : m.glyph[0] === 10 && m.glyph[1] === 10)),
    nodeMetrics);
  await shot('open-light');

  // A tool row inside the rail opens its own body.
  const firstRow = openFold + ' .row';
  ok('inner row starts closed', await page.getAttribute(firstRow, 'data-open') === '0');
  await page.click(firstRow + ' .row-h');
  await page.waitForTimeout(240);
  ok('inner row opens', await page.getAttribute(firstRow, 'data-open') === '1');
  ok('inner row aria follows', await page.getAttribute(firstRow + ' .row-h', 'aria-expanded') === 'true');
  ok('inner row body has height', (await box(firstRow + ' .panel')).height > 10);

  // Keyboard: the fold header is a native button and toggles on Enter.
  await page.locator(openFold + ' .fold-h').focus();
  const ring = await css(openFold + ' .fold-h:focus-visible', 'outline-width').catch(() => '0px');
  ok('fold header is a button', await page.locator(openFold + ' .fold-h').evaluate((el) => el.tagName === 'BUTTON'));
  await page.keyboard.press('Enter');
  await page.waitForTimeout(240);
  ok('Enter collapses the fold', await page.getAttribute(openFold, 'data-open') === '0');
  await page.keyboard.press('Enter');
  await page.waitForTimeout(240);
  ok('Enter reopens the fold', await page.getAttribute(openFold, 'data-open') === '1');
  ok('focus ring declared', /outline:2px solid var\(--brand\)/.test(html), { ring });

  // ---- failed: the count reaches the collapsed header ----
  await scene('failed');
  const failFold = '[data-turn="failed"] .fold';
  ok('failed: collapsed', await page.getAttribute(failFold, 'data-open') === '0');
  const failHead = await page.locator(failFold + ' .fold-h').innerText();
  ok('failed: header carries no failure copy', !/失败/.test(failHead), { failHead });
  await page.click(failFold + ' .fold-h');
  await page.waitForTimeout(240);
  ok('failed: the failing step is the danger node',
    await page.locator(failFold + ' .node--bad').count() === 1);
  const badColor = await css(failFold + ' .node--bad', 'color');
  ok('failed: danger node uses the danger token', badColor === 'rgb(180, 35, 24)', { badColor });
  await page.click(failFold + ' .fold-h');
  await page.waitForTimeout(240);
  await shot('failed-light');

  // ---- approval: never inside the fold ----
  await scene('approval');
  ok('approval: gate is outside the fold',
    await page.locator('[data-turn="approval"] .gate').count() === 1
    && await page.locator('[data-turn="approval"] .fold .gate').count() === 0);
  ok('approval: header says it is waiting',
    /等待批准/.test(await page.locator('[data-turn="approval"] .fold .t').innerText()));
  await shot('approval-light');
  await page.click('[data-approve="1"]');
  await page.waitForTimeout(120);
  ok('approval: gate settles away', await page.locator('[data-turn="approval"] .gate').count() === 0);
  ok('approval: the turn answers',
    /已删除/.test(await page.locator('[data-turn="approval"] .ans').innerText()));

  // ---- plain: no fold at all ----
  await scene('plain');
  ok('plain: no fold for a turn with no process',
    await page.locator('[data-turn="plain"] .fold').count() === 0);
  ok('plain: answer still drawn', await page.locator('[data-turn="plain"] .ans').count() === 1);

  // ---- running: live clock, finish collapses, reader override sticks ----
  await scene('running');
  const runFold = '[data-turn="running"] .fold';
  ok('running: open while working', await page.getAttribute(runFold, 'data-open') === '1');
  ok('running: state is running', await page.getAttribute(runFold, 'data-state') === 'running');
  const runHead = await page.locator(runFold + ' .fold-h').innerText();
  const runLastRow = await page.locator(runFold + ' .step').last().innerText();
  ok('running: the rail names the tool in flight', /写入文件/.test(runLastRow), { runLastRow });
  ok('running: header does not repeat the tool name', !/写入文件/.test(runHead), { runHead });
  const t0 = await page.locator(runFold + ' .clock').innerText();
  await page.waitForTimeout(1300);
  const t1 = await page.locator(runFold + ' .clock').innerText();
  ok('running: clock ticks', t0 !== t1, { t0, t1 });
  await shot('running-light');
  await page.click('#finishBtn');
  await page.waitForTimeout(260);
  ok('finish: process collapses', await page.getAttribute(runFold, 'data-open') === '0');
  ok('finish: state settles', await page.getAttribute(runFold, 'data-state') === 'done');
  ok('finish: answer lands in the turn', await page.locator('[data-turn="running"] .ans').count() === 1);
  ok('finish: header switches to worked wording',
    /^已工作 /.test(await page.locator(runFold + ' .t').innerText()));
  ok('finish: live clock is gone', await page.locator(runFold + ' .clock').count() === 0);

  await page.click('#finishBtn'); // replay
  await page.waitForTimeout(200);
  await page.click(runFold + ' .fold-h'); // reader collapses
  await page.waitForTimeout(200);
  await page.click(runFold + ' .fold-h'); // reader opens it by hand
  await page.waitForTimeout(200);
  await page.click('#finishBtn');
  await page.waitForTimeout(260);
  ok('reader override: a hand-opened fold stays open',
    await page.getAttribute(runFold, 'data-open') === '1');

  // ---- VS Code: narrow column, both themes, three brands ----
  await scene('vscode');
  const vsc = '#vscApp';
  ok('vscode: web shell hidden', await page.locator('#webApp').isHidden());
  ok('vscode: theme switch offered', await page.locator('#themeSeg').isVisible());
  const vscBox = await box(vsc);
  ok('vscode: 392px panel', Math.round(vscBox.width) === 392, { w: vscBox.width });
  const overflow = await page.locator(vsc).evaluate((el) => el.scrollWidth - el.clientWidth);
  ok('vscode: no horizontal overflow', overflow <= 0, { overflow });
  const vscAns = parseFloat(await css('[data-turn="vsc-done"] .ans', 'font-size'));
  ok('vscode: answer type drops one notch', vscAns < ansSize, { vscAns, ansSize });
  await shot('vscode-light');

  const lightBg = await css(vsc, 'background-color');
  await page.click('[data-theme-btn="dark"]');
  await page.waitForTimeout(160);
  const darkBg = await css(vsc, 'background-color');
  ok('dark is a real token swap', lightBg !== darkBg && darkBg === 'rgb(19, 21, 26)', { lightBg, darkBg });
  const darkInk = await css('[data-turn="vsc-done"] .ans', 'color');
  ok('dark answer ink is the dark token', darkInk === 'rgb(232, 235, 240)', { darkInk });
  const darkOverflow = await page.locator(vsc).evaluate((el) => el.scrollWidth - el.clientWidth);
  ok('dark: no horizontal overflow', darkOverflow <= 0, { darkOverflow });
  const darkSeal = await page.locator('[data-turn="vsc-done"] .fold-h .seal rect.bg').evaluate((el) => getComputedStyle(el).fill);
  ok('dark brand is the dark navy', darkSeal === 'rgb(126, 162, 234)', { darkSeal });
  for (const [label, sel] of [['answer', '[data-turn="vsc-done"] .ans'], ['fold title', '[data-turn="vsc-done"] .fold .t'], ['fold count', '[data-turn="vsc-done"] .fold .n'], ['deliverable tally', '[data-turn="vsc-done"] .arts .d']]) {
    const ratio = await contrast(sel);
    ok(`dark AA: ${label}`, ratio >= 4.5, { ratio });
  }
  await shot('vscode-dark');

  for (const [brand, light, dark] of [['teal', 'rgb(14, 110, 126)', 'rgb(79, 179, 194)'], ['graphite', 'rgb(28, 28, 31)', 'rgb(200, 201, 206)']]) {
    await page.click(`[data-brand-btn="${brand}"]`);
    await page.waitForTimeout(120);
    const got = await page.locator('[data-turn="vsc-done"] .fold-h .seal rect.bg').evaluate((el) => getComputedStyle(el).fill);
    ok(`brand ${brand} dark recolours the seal`, got === dark, { got, dark });
    await shot('vscode-dark-' + brand);
    await page.click('[data-theme-btn="light"]');
    await page.waitForTimeout(120);
    const gotLight = await page.locator('[data-turn="vsc-done"] .fold-h .seal rect.bg').evaluate((el) => getComputedStyle(el).fill);
    ok(`brand ${brand} light recolours the seal`, gotLight === light, { gotLight, light });
    await page.click('[data-theme-btn="dark"]');
    await page.waitForTimeout(120);
  }
  await page.click('[data-brand-btn="navy"]');
  await page.click('[data-theme-btn="light"]');

  // ---- before: the current always-open stream, for contrast ----
  await scene('before');
  ok('before: no fold handle', await page.locator('[data-turn="before"] .fold-h').count() === 0);
  ok('before: every card is drawn', await page.locator('[data-turn="before"] .step').count() === 9);
  await shot('before-light');

  // ---- narrow viewport: nothing escapes its container ----
  await page.setViewportSize({ width: 420, height: 900 });
  await scene('done');
  const docOverflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
  ok('narrow: no page overflow', docOverflow <= 0, { docOverflow });
  await scene('vscode');
  const narrowVsc = await page.locator(vsc).evaluate((el) => el.scrollWidth - el.clientWidth);
  ok('narrow: panel holds', narrowVsc <= 0, { narrowVsc });
  await shot('narrow-vscode');

  ok('no browser errors', browserErrors.length === 0, browserErrors);
  await browser.close();
  console.log(JSON.stringify({ passed, browserErrors }, null, 2));
})().catch((e) => { console.error(e.message); console.error(JSON.stringify({ passed, browserErrors }, null, 2)); process.exit(1); });