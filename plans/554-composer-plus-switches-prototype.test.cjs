// Regression for the composer "+" sheet prototype: plans/554-composer-plus-switches-prototype.html
//
//   node plans/554-composer-plus-switches-prototype.test.cjs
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
const htmlPath = path.join(__dirname, '554-composer-plus-switches-prototype.html');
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
    await page.goto(`${origin}/554-composer-plus-switches-prototype.html`);
    await page.evaluate(() => new Promise(requestAnimationFrame));
    const shotDir = process.env.PROTOTYPE_SHOTS === '1'
      ? (process.env.PROTOTYPE_SHOT_DIR || path.join(os.tmpdir(), 'forebrain-554-shots'))
      : null;
    if (shotDir) fs.mkdirSync(shotDir, { recursive: true });

    const sceneIds = await page.evaluate(() => window.composerSwitchesPrototype.scenes.map((s) => s.id));
    assert.equal(sceneIds.length, 12, 'twelve scenes in the board');

    await check('Every scene renders with a caption and no page error', async () => {
      assert.deepEqual(errors, []);
      const captions = await page.evaluate(() => [...document.querySelectorAll('.state')].map((el) => ({
        id: el.dataset.scene,
        caption: (el.querySelector('.caption') || {}).textContent || '',
        frames: el.querySelectorAll('.frame').length,
      })));
      assert.equal(captions.length, 12);
      for (const row of captions) {
        assert.ok(row.caption.trim().length > 8, `${row.id}: caption missing`);
        assert.equal(row.frames, 1, `${row.id}: one frame`);
      }
    });

    await check('Every frame fits sideways at 340, 380 and 440', async () => {
      const overflow = await page.evaluate(() => {
        const bad = [];
        for (const frame of document.querySelectorAll('.frame')) {
          if (frame.scrollWidth > frame.clientWidth + 1) {
            bad.push(`${frame.dataset.scene}: ${frame.scrollWidth} > ${frame.clientWidth}`);
          }
        }
        return bad;
      });
      assert.deepEqual(overflow, []);
      const pageOverflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
      assert.ok(pageOverflow <= 1, `page overflows sideways by ${pageOverflow}px`);
    });

    await check('The footer is one row: + and the right cluster share a centre line', async () => {
      const rows = await page.evaluate(() => {
        const out = [];
        for (const frame of document.querySelectorAll('.frame')) {
          const plus = frame.querySelector('.plus').getBoundingClientRect();
          const send = frame.querySelector('.send').getBoundingClientRect();
          out.push({
            id: frame.dataset.scene,
            w: Math.round(frame.getBoundingClientRect().width),
            delta: Math.abs((plus.top + plus.height / 2) - (send.top + send.height / 2)),
            plusSize: [Math.round(plus.width), Math.round(plus.height)],
            sendSize: [Math.round(send.width), Math.round(send.height)],
            plusLeft: plus.left,
            sendRight: send.right,
          });
        }
        return out;
      });
      for (const row of rows) {
        assert.ok(row.delta <= 1.5, `${row.id}: + and send not on one line (delta ${row.delta})`);
        assert.deepEqual(row.plusSize, [28, 28], `${row.id}: + is 28x28`);
        assert.deepEqual(row.sendSize, [26, 26], `${row.id}: send is 26x26`);
      }
    });

    await check('The two switches lead the sheet; copy and labels follow the locale', async () => {
      const facts = await page.evaluate(() => {
        const out = {};
        for (const frame of document.querySelectorAll('.frame')) {
          const id = frame.dataset.scene;
          const sheet = frame.querySelector('.sheet');
          const switches = [...sheet.querySelectorAll('[role="switch"]')];
          const text = (el) => (el ? el.textContent.trim() : null);
          out[id] = {
            sheetHidden: sheet.hidden,
            sheetLabel: sheet.getAttribute('aria-label'),
            switchCount: switches.length,
            firstLabel: text(document.getElementById(switches[0].getAttribute('aria-labelledby'))),
            secondLabel: text(document.getElementById(switches[1].getAttribute('aria-labelledby'))),
            firstChecked: switches[0].getAttribute('aria-checked'),
            secondChecked: switches[1].getAttribute('aria-checked'),
            firstDisabled: switches[0].disabled,
            secondDisabled: switches[1].disabled,
            caps: [...sheet.querySelectorAll('.plus-cap')].map((el) => el.textContent.trim()),
            opts: [...sheet.querySelectorAll('.plus-opt b')].map((el) => el.textContent.trim()),
            foot: sheet.querySelector('.plus-foot').textContent.replace(/\s+/g, ' ').trim(),
            placeholder: text(frame.querySelector('.ctext .ph')),
            errorHidden: sheet.querySelector('.plus-error').hidden,
            errorText: text(sheet.querySelector('.plus-error')),
            errorRole: sheet.querySelector('.plus-error').getAttribute('role'),
          };
        }
        return out;
      });
      for (const id of ['open-dark-380', 'open-dark-380-plan', 'open-dark-380-full', 'open-dark-340-both', 'open-light-380', 'open-dark-380-frozen', 'open-dark-380-running', 'open-dark-380-error']) {
        const f = facts[id];
        assert.equal(f.switchCount, 2, `${id}: two switches`);
        assert.equal(f.firstLabel, '计划模式');
        assert.equal(f.secondLabel, '完全访问');
        assert.deepEqual(f.caps, ['添加', '技能']);
        assert.deepEqual(f.opts, ['附件', '目标', '旁路提问', 'plan-writing', 'improve']);
        assert.match(f.foot, /引用文件/);
        assert.match(f.foot, /命令与技能/);
      }
      assert.equal(facts['open-dark-380'].firstChecked, 'false');
      assert.equal(facts['open-dark-380'].secondChecked, 'false');
      assert.equal(facts['open-dark-380-plan'].firstChecked, 'true');
      assert.equal(facts['open-dark-380-plan'].secondChecked, 'false');
      assert.equal(facts['open-dark-380-full'].firstChecked, 'false');
      assert.equal(facts['open-dark-380-full'].secondChecked, 'true');
      assert.equal(facts['open-dark-340-both'].firstChecked, 'true');
      assert.equal(facts['open-dark-340-both'].secondChecked, 'true');
      assert.equal(facts['open-dark-380-frozen'].secondChecked, 'true');
      assert.equal(facts['open-dark-380-frozen'].secondDisabled, true);
      assert.equal(facts['open-dark-380-frozen'].firstDisabled, false);
      assert.equal(facts['open-dark-380-running'].firstChecked, 'true');
      assert.equal(facts['open-dark-380-running'].firstDisabled, true);
      assert.equal(facts['open-dark-380-running'].secondDisabled, false);
      assert.equal(facts['open-dark-380-error'].errorHidden, false);
      assert.equal(facts['open-dark-380-error'].errorText, 'HTTP 503');
      assert.equal(facts['open-dark-380-error'].errorRole, 'alert');
      assert.equal(facts['open-dark-380-error'].secondChecked, 'false');
      assert.equal(facts['open-dark-440-en'].firstLabel, 'Plan mode');
      assert.equal(facts['open-dark-440-en'].secondLabel, 'Full Access');
      assert.equal(facts['open-dark-440-en'].placeholder, 'Message, / for commands, @ to reference files');
      for (const id of ['closed-dark-380', 'closed-dark-380-both', 'closed-light-380-full']) {
        assert.equal(facts[id].sheetHidden, true, `${id}: sheet is closed`);
      }
    });

    await check('The + button carries mode and approval state in its tint, dot and name', async () => {
      const facts = await page.evaluate(() => {
        const out = {};
        for (const frame of document.querySelectorAll('.frame')) {
          const plus = frame.querySelector('.plus');
          const dot = frame.querySelector('.plus-dot');
          const style = getComputedStyle(plus);
          const dotStyle = getComputedStyle(dot);
          out[frame.dataset.scene] = {
            classes: plus.className,
            label: plus.getAttribute('aria-label'),
            expanded: plus.getAttribute('aria-expanded'),
            bg: style.backgroundColor,
            color: style.color,
            dotHidden: dot.hidden,
            dotBg: dotStyle.backgroundColor,
            dotSize: [Math.round(dot.getBoundingClientRect().width), Math.round(dot.getBoundingClientRect().height)],
          };
        }
        return out;
      });
      const plain = facts['closed-dark-380'];
      assert.equal(plain.label, '添加');
      assert(!plain.classes.includes('is-plan'));
      assert.equal(plain.dotHidden, true);
      assert.equal(plain.bg, 'rgba(0, 0, 0, 0)');

      const plan = facts['open-dark-380-plan'];
      assert.equal(plan.label, '添加，计划模式');
      assert(plan.classes.includes('is-plan'));
      assert.equal(plan.dotHidden, true);
      assert.equal(plan.bg, 'rgb(27, 42, 70)'); // #1B2A46 brand-soft (dark)
      assert.equal(plan.color, 'rgb(126, 162, 234)'); // #7EA2EA brand-1 (dark)

      const full = facts['open-dark-380-full'];
      assert.equal(full.label, '添加，完全访问');
      assert.equal(full.dotHidden, false);
      assert.equal(full.dotBg, 'rgb(255, 140, 130)'); // #FF8C82 danger (dark)
      assert.deepEqual(full.dotSize, [6, 6]);

      const both = facts['closed-dark-380-both'];
      assert.equal(both.label, '添加，计划模式，完全访问');
      assert(both.classes.includes('is-plan'));
      assert.equal(both.dotHidden, false);

      const lightFull = facts['closed-light-380-full'];
      assert.equal(lightFull.dotBg, 'rgb(180, 35, 24)'); // #B42318 danger (light)
      const lightBg = await page.evaluate(() => getComputedStyle(document.querySelector('[data-scene="open-light-380"] .frame')).backgroundColor);
      assert.equal(lightBg, 'rgb(255, 255, 255)');

      const en = facts['open-dark-440-en'];
      assert.equal(en.label, 'Add, Plan mode');
    });

    await check('The + tip appears at once on hover or focus, with no native title', async () => {
      assert(!/setTimeout/.test(html), 'the prototype must not put a timer on the tip');
      const scene = '[data-scene="closed-dark-380"]';
      await page.mouse.move(0, 0);
      const rest = await page.evaluate((s) => {
        const plus = document.querySelector(`${s} .plus`);
        const tip = document.querySelector(`${s} .plus-tip`);
        const cs = getComputedStyle(tip);
        return {
          title: plus.getAttribute('title'),
          role: tip.getAttribute('role'),
          text: tip.textContent,
          visibility: cs.visibility,
          transitionDelay: cs.transitionDelay,
          animationDelay: cs.animationDelay,
        };
      }, scene);
      assert.equal(rest.title, null, 'no native title: its browser tooltip is the slow one');
      assert.equal(rest.role, 'tooltip');
      assert.equal(rest.text, '添加');
      assert.equal(rest.visibility, 'hidden');
      assert.equal(rest.transitionDelay, '0s');
      assert.equal(rest.animationDelay, '0s');

      await page.hover(`${scene} .plus`);
      const shown = await page.evaluate((s) => {
        const tip = document.querySelector(`${s} .plus-tip`);
        return getComputedStyle(tip).visibility;
      }, scene);
      assert.equal(shown, 'visible', 'tip shows immediately on hover');

      await page.mouse.move(0, 0);
      const left = await page.evaluate((s) => getComputedStyle(document.querySelector(`${s} .plus-tip`)).visibility, scene);
      assert.equal(left, 'hidden');

      // Keyboard focus shows it too (the first Tab lands on the first frame's +).
      await page.keyboard.press('Tab');
      const focused = await page.evaluate(() => ({
        isPlus: document.activeElement.classList.contains('plus'),
        visibility: getComputedStyle(document.activeElement.nextElementSibling).visibility,
      }));
      assert.equal(focused.isPlus, true);
      assert.equal(focused.visibility, 'visible');
      await page.keyboard.press('Tab');

      // The tip text follows the state, and an open sheet hides it.
      const both = await page.evaluate((s) => {
        const tip = document.querySelector(`${s} .plus-tip`);
        return tip.textContent;
      }, '[data-scene="closed-dark-380-both"]');
      assert.equal(both, '添加，计划模式，完全访问');
      await page.hover('[data-scene="open-dark-380"] .plus');
      const openVisibility = await page.evaluate(() => getComputedStyle(document.querySelector('[data-scene="open-dark-380"] .plus-tip')).visibility);
      assert.equal(openVisibility, 'hidden', 'an open sheet already says what + is for');
      await page.mouse.move(0, 0);
    });

    await check('The open sheet anchors to + and sizes itself within the composer', async () => {
      const metrics = await page.evaluate(() => {
        const out = [];
        for (const frame of document.querySelectorAll('.frame')) {
          const sheet = frame.querySelector('.sheet');
          if (sheet.hidden) continue;
          const fr = frame.getBoundingClientRect();
          const sr = sheet.getBoundingClientRect();
          const pr = frame.querySelector('.plus').getBoundingClientRect();
          out.push({
            id: frame.dataset.scene,
            frameW: fr.width,
            sheetW: sr.width,
            leftDelta: Math.abs(sr.left - pr.left),
            bottomGap: pr.top - sr.bottom,
            rightGap: fr.right - sr.right,
            insideTop: sr.top - fr.top,
          });
        }
        return out;
      });
      for (const m of metrics) {
        const expected = Math.max(260, Math.min(440, m.frameW - 38));
        assert.ok(Math.abs(m.sheetW - expected) <= 1, `${m.id}: sheet width ${m.sheetW}, expected ${expected}`);
        assert.ok(m.leftDelta <= 1, `${m.id}: sheet left is not on +'s left (${m.leftDelta}px)`);
        assert.ok(Math.abs(m.bottomGap - 8) <= 1, `${m.id}: sheet sits ${m.bottomGap}px above +`);
        assert.ok(m.rightGap >= 0, `${m.id}: sheet runs past the frame by ${-m.rightGap}px`);
        assert.ok(m.insideTop >= 0, `${m.id}: sheet clips the top by ${-m.insideTop}px`);
      }
      const byW = Object.fromEntries(metrics.map((m) => [m.id, Math.round(m.sheetW)]));
      assert.equal(byW['open-dark-340-both'], 302);
      assert.equal(byW['open-dark-380'], 342);
      assert.equal(byW['open-dark-440-en'], 402);
    });

    await check('Interaction: + opens; switches toggle in place and never close the sheet', async () => {
      const scene = '[data-scene="closed-dark-380"]';
      await page.click(`${scene} .plus`);
      assert.equal(await page.getAttribute(`${scene} .plus`, 'aria-expanded'), 'true');
      assert.equal(await page.evaluate((s) => document.querySelector(`${s} .sheet`).hidden, scene), false);

      await page.click(`${scene} [data-act="plan"]`);
      assert.equal(await page.evaluate(() => window.composerSwitchesPrototype.state('closed-dark-380').plan), true);
      assert.equal(await page.getAttribute(`${scene} [data-act="plan"]`, 'aria-checked'), 'true');
      assert.equal(await page.getAttribute(`${scene} .plus`, 'aria-label'), '添加，计划模式');
      assert.equal(await page.evaluate((s) => document.querySelector(`${s} .sheet`).hidden, scene), false);

      // Clicking the row label toggles the switch too.
      await page.click(`${scene} [data-switch-row="full"] b`);
      assert.equal(await page.evaluate(() => window.composerSwitchesPrototype.state('closed-dark-380').full), true);
      assert.equal(await page.getAttribute(`${scene} [data-act="full"]`, 'aria-checked'), 'true');
      assert.equal(await page.getAttribute(`${scene} .plus`, 'aria-label'), '添加，计划模式，完全访问');
      assert.equal(await page.evaluate((s) => document.querySelector(`${s} .plus-dot`).hidden, scene), false);

      // Escape closes the sheet and hands focus back to +.
      await page.keyboard.press('Escape');
      assert.equal(await page.evaluate((s) => document.querySelector(`${s} .sheet`).hidden, scene), true);
      assert.equal(await page.getAttribute(`${scene} .plus`, 'aria-expanded'), 'false');
      assert.equal(await page.evaluate(() => document.activeElement && document.activeElement.classList.contains('plus')), true);

      // Clicking outside closes an open sheet.
      await page.click(`${scene} .plus`);
      await page.click(`${scene} .frame`, { position: { x: 4, y: 4 } });
      assert.equal(await page.evaluate((s) => document.querySelector(`${s} .sheet`).hidden, scene), true);

      // Picking an action row closes the sheet like it does today.
      await page.click(`${scene} .plus`);
      await page.click(`${scene} [data-act="attach"]`);
      assert.equal(await page.evaluate((s) => document.querySelector(`${s} .sheet`).hidden, scene), true);

      // Restore every frame to its initial state before measuring and shooting.
      await page.reload();
      await page.evaluate(() => new Promise(requestAnimationFrame));
    });

    await check('Interaction: disabled switches ignore clicks and keyboard opens +', async () => {
      const frozen = '[data-scene="open-dark-380-frozen"]';
      await page.click(`${frozen} [data-switch-row="full"]`, { force: true });
      assert.equal(await page.evaluate(() => window.composerSwitchesPrototype.state('open-dark-380-frozen').full), true);
      const running = '[data-scene="open-dark-380-running"]';
      await page.click(`${running} [data-switch-row="plan"]`, { force: true });
      assert.equal(await page.evaluate(() => window.composerSwitchesPrototype.state('open-dark-380-running').plan), true);

      // Keyboard: focus +, Enter opens, Tab lands on the first switch, Space toggles.
      const scene = '[data-scene="closed-light-380-full"]';
      await page.focus(`${scene} .plus`);
      await page.keyboard.press('Enter');
      assert.equal(await page.evaluate((s) => !document.querySelector(`${s} .sheet`).hidden, scene), true);
      await page.keyboard.press('Tab');
      assert.equal(await page.evaluate(() => document.activeElement.dataset.act), 'plan');
      await page.keyboard.press('Space');
      assert.equal(await page.getAttribute(`${scene} [data-act="plan"]`, 'aria-checked'), 'true');
    });

    await check('Pressing Escape from a scene closes its sheet only', async () => {
      await page.focus('[data-scene="closed-light-380-full"] .plus');
      await page.keyboard.press('Enter');
      await page.keyboard.press('Escape');
      assert.equal(await page.evaluate(() => document.querySelector('[data-scene="closed-light-380-full"] .sheet').hidden), true);
      assert.equal(await page.evaluate(() => document.querySelector('[data-scene="open-dark-380"] .sheet').hidden), false);
    });

    if (shotDir) {
      // Shoot the board at rest: every frame back to its initial state, no
      // focus ring or hover left over from the interaction checks.
      await page.reload();
      await page.evaluate(() => new Promise(requestAnimationFrame));
      await page.mouse.move(0, 0);
      for (const id of sceneIds) {
        const el = page.locator(`section[data-scene="${id}"] .frame`);
        await el.screenshot({ path: path.join(shotDir, `${id}.png`) });
      }
      await page.screenshot({ path: path.join(shotDir, 'board.png'), fullPage: true });
    }

    const measurements = await page.evaluate(() => {
      const f = (id) => document.querySelector(`[data-scene="${id}"]`);
      const sheet = f('open-dark-380').querySelector('.sheet').getBoundingClientRect();
      const sw = f('open-dark-380').querySelector('.fb-switch').getBoundingClientRect();
      const thumb = f('open-dark-380').querySelector('.fb-switch-thumb').getBoundingClientRect();
      return {
        sheetWidths: { 340: Math.round(f('open-dark-340-both').querySelector('.sheet').getBoundingClientRect().width),
          380: Math.round(sheet.width), 440: Math.round(f('open-dark-440-en').querySelector('.sheet').getBoundingClientRect().width) },
        switch: [Math.round(sw.width), Math.round(sw.height)],
        thumb: [Math.round(thumb.width), Math.round(thumb.height)],
        scenes: document.querySelectorAll('.state').length,
      };
    });

    console.log(`PASS ${results.length} checks`);
    console.log(JSON.stringify(measurements));
    for (const r of results) console.log('  ok ' + r);
    if (shotDir) console.log('shots: ' + shotDir);
    process.exitCode = 0;
  } catch (error) {
    console.error('FAIL', error);
    process.exitCode = 1;
  } finally {
    await browser.close();
    server.close();
  }
})();
