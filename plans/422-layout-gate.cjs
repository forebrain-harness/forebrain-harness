// Layout gate for the panel's models page (plan 422): the built webview bundle,
// driven in headless Chromium at the three sidebar widths the plan names, in
// both themes, on every page the plan draws.
//
//   cd editors/vscode/webview && npm run build          # the bundle it drives
//   node plans/422-layout-gate.cjs                      # → plans/422-shot-*.png
//
// GATE_URL points the run at a server already serving the bundle; GATE_NO_SHOTS=1
// skips the screenshots and only asserts. FOREBRAIN_REPO names the checkout.
//
// What it pins, on the real build and never on a copy of it:
//   - no page scrolls sideways at 340, 380 or 440px, in either theme;
//   - a working login's actions are invisible until the row is focused, and a
//     login that ended shows both of its actions at rest;
//   - no dot `·` separator anywhere on the pages;
//   - the form's page carries no field-description block (`.fhint`), draws the
//     editor's own controls at the prototype's measurements, and answers an
//     incomplete form with its own inline messages;
//   - the editor tab draws the rail beside the same rows.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const http = require('node:http');
const path = require('node:path');
const { createRequire } = require('node:module');

const root = process.env.FOREBRAIN_REPO || path.resolve(__dirname, '..');
const { chromium } = createRequire(path.join(root, 'frontend/package.json'))('@playwright/test');
const dist = path.join(root, 'editors/vscode/webview/dist');
// VS Code serves the webview from a resource subdirectory. Driving the real
// build there keeps lazy form chunks on the same path resolution as the panel.
const assetPrefix = '/extension';
const shots = process.env.GATE_NO_SHOTS !== '1';
// GATE_SHOT_DIR keeps a run's screenshots out of the tree; without it they land
// beside this file and show up as untracked files.
const shotDir = process.env.GATE_SHOT_DIR || __dirname;
const widths = [340, 380, 440];
const themes = ['dark', 'light'];

/* ---------------------------------------------------------------- fixtures */
// The prototype's own rows (plans/422-vscode-models-settings-prototype.html),
// in the API's shape: nine models, five subscriptions, one of each state.
const MODELS = [
  { id: 'm1', providerName: 'OpenCode', model: 'gpt-5.1-codex', apiPath: '/chat/completions', endpoint: 'https://opencode.ai/inference/go/chat/completions', loginBacked: true, source: 'opencode', isDefault: true, sourceState: 'usable', sourceAccount: { name: 'wubinwill@gmail.com', detail: 'Pro' } },
  { id: 'm2', providerName: 'OpenCode', model: 'claude-sonnet-4-6', apiPath: '/v1/messages', endpoint: 'https://opencode.ai/inference/go', loginBacked: true, source: 'opencode', sourceState: 'usable', sourceAccount: { name: 'wubinwill@gmail.com', detail: 'Pro' }, pinnedBy: [{ kind: 'subagent', name: 'researcher' }] },
  { id: 'm3', providerName: 'OpenCode', model: 'gpt-5.1', apiPath: '/chat/completions', endpoint: 'https://opencode.ai/inference/go', loginBacked: true, source: 'opencode', sourceState: 'usable', sourceAccount: { name: 'wubinwill@gmail.com', detail: 'Pro' } },
  { id: 'm9', providerName: 'ChatGPT', model: 'gpt-5.5', apiPath: '', endpoint: 'https://chatgpt.com/backend-api/codex', loginBacked: true, source: 'chatgpt', sourceState: 'usable', sourceAccount: { name: 'wubinwill@gmail.com', detail: 'Plus' } },
  { id: 'm4', providerName: 'OpenCode', model: 'claude-opus-4-6', apiPath: '/v1/messages', endpoint: 'https://opencode.ai/inference/go', loginBacked: true, source: 'opencode', sourceState: 'usable', sourceAccount: { name: 'wubinwill@gmail.com', detail: 'Pro' } },
  { id: 'm5', providerName: '智谱', model: 'glm-4.6', apiPath: '/chat/completions', endpoint: 'https://open.bigmodel.cn/api/coding/paas/v4/chat/completions', apiKeySet: true, apiKeyLast4: 'EIqw', defaultFor: ['coder'], pinnedBy: [{ kind: 'plan_review' }, { kind: 'goal_evaluator' }] },
  { id: 'm6', providerName: '智谱', model: 'glm-4.1-flash', apiPath: '/chat/completions', endpoint: 'https://open.bigmodel.cn/api/coding/paas/v4/chat/completions', apiKeySet: true, apiKeyLast4: 'EIqw' },
  { id: 'm7', providerName: 'Moonshot', model: 'kimi-k2-turbo', apiPath: '', urlVerbatim: true, endpoint: 'https://api.moonshot.cn/v1/chat', apiKeySet: true, apiKeyLast4: '9f3d' },
  { id: 'm8', providerName: 'DeepSeek', model: 'deepseek-v4-flash', apiPath: '/chat/completions', endpoint: 'https://api.deepseek.com/v1/chat/completions', apiKeySet: false },
].map((row, index) => ({
  provider: row.providerName.toLowerCase(),
  custom: false,
  modelName: row.model,
  baseUrl: row.endpoint,
  urlVerbatim: false,
  subagentAllowed: false,
  protocol: 'chat_completions',
  apiKeySet: false,
  apiKeyLast4: '',
  loginBacked: false,
  caps: {},
  effortsKnown: false,
  catalogCaps: {},
  isDefault: false,
  createdAt: index,
  ...row,
}));

const SUBSCRIPTIONS = [
  { id: 'opencode', name: 'OpenCode', flows: ['device_code'], state: 'usable', account: { name: 'wubinwill@gmail.com', detail: 'Pro' } },
  // ChatGPT answers `unreachable`: the credential is stored and was never
  // refused, only its catalogue could not be read — the case the terminal has
  // always carried on with, and the one this page must not call broken.
  { id: 'chatgpt', name: 'ChatGPT', flows: ['paste_callback'], state: 'unreachable', account: { name: 'wubinwill@gmail.com', detail: 'Plus', sharedPath: '~/.codex/auth.json' } },
  { id: 'qodercn', name: 'Qoder CN', flows: ['device_code'], state: 'dead', account: { name: 'li@example.test' } },
  { id: 'volcengine', name: '火山方舟', flows: ['device_code'], state: 'missing' },
  { id: 'opencode-go', name: 'OpenCode Go', flows: ['device_code'], state: 'usable', account: { name: 'OPENCODE_API_KEY', envKey: true } },
];

const PROVIDERS = {
  providers: [
    { id: 'openai', name: 'OpenAI', loginBacked: false, endpoints: [{ name: '标准', baseUrl: 'https://api.openai.com/v1', apiPath: '/chat/completions' }] },
    { id: 'deepseek', name: 'DeepSeek', loginBacked: false, endpoints: [{ name: '标准', baseUrl: 'https://api.deepseek.com/v1', apiPath: '/chat/completions' }] },
    // Its first line is Anthropic-compatible, so choosing it locks the protocol
    // and greys the field out (the prototype's own rule).
    { id: 'minimax', name: 'MiniMax', loginBacked: false, endpoints: [
      { name: '国际站', baseUrl: 'https://api.minimax.io/anthropic', apiPath: '/v1/messages' },
      { name: '国内（OpenAI）', baseUrl: 'https://api.minimax.cn/v1', apiPath: '/chat/completions' },
    ] },
    { id: 'custom', name: '自定义', loginBacked: false, endpoints: [] },
  ],
  // The gateway's own order (`pkg/gateway/models_api.go`).
  protocols: [
    { apiPath: '/chat/completions', name: 'OpenAI Chat Completions' },
    { apiPath: '/responses', name: 'OpenAI Responses' },
    { apiPath: '/v1/messages', name: 'Anthropic Messages' },
  ],
  customId: 'custom',
};

const OFFERS = [
  {
    plan: 'pro', planName: 'Pro', provider: 'opencode', model: 'deepseek-v4.1-flash',
    baseUrl: 'https://opencode.ai/inference/go', apiPath: '/chat/completions',
    endpoint: 'https://opencode.ai/inference/go/chat/completions', contextWindow: 1_000_000,
    supportsImages: true, default: true, held: false, fromStaticList: false, needsKey: false,
  },
  {
    plan: 'pro', planName: 'Pro', provider: 'opencode', model: 'grok-4.7',
    baseUrl: 'https://opencode.ai/inference/go', apiPath: '/chat/completions',
    endpoint: 'https://opencode.ai/inference/go/chat/completions', contextWindow: 500_000,
    supportsImages: true, default: false, held: false, fromStaticList: false, needsKey: false,
  },
];

/* The two themes as VS Code hands them to a webview: the tokens this sheet
   reads, with the Dark+ and Light+ values (the prototype's own two sets). */
const TOKENS = {
  dark: {
    'editor-background': '#1e1e1e', foreground: '#cccccc', 'descriptionForeground': '#9d9d9d',
    'panel-border': '#2b2b2b', 'list-hoverBackground': '#2a2d2e', 'list-activeSelectionBackground': '#37373d',
    'badge-background': '#4d4d4d', 'badge-foreground': '#cccccc', 'input-background': '#313131',
    'input-foreground': '#cccccc', 'input-border': '#3c3c3c', 'input-placeholderForeground': '#9d9d9d',
    'focusBorder': '#007fd4', 'button-background': '#0e639c', 'button-hoverBackground': '#1177bb',
    'button-foreground': '#ffffff', 'errorForeground': '#f48771', 'editorWarning-foreground': '#cca700',
    'testing-iconPassed': '#89d185', 'sideBar-background': '#252526', 'menu-background': '#252526',
    'menu-border': '#454545', 'menu-foreground': '#cccccc', 'menu-selectionBackground': '#094771',
    'menu-selectionForeground': '#ffffff', 'textLink-foreground': '#3794ff',
  },
  light: {
    'editor-background': '#ffffff', foreground: '#3b3b3b', 'descriptionForeground': '#6a6a6a',
    'panel-border': '#e5e5e5', 'list-hoverBackground': '#f0f0f0', 'list-activeSelectionBackground': '#e4e6f1',
    'badge-background': '#ebebeb', 'badge-foreground': '#3b3b3b', 'input-background': '#ffffff',
    'input-foreground': '#3b3b3b', 'input-border': '#cecece', 'input-placeholderForeground': '#6a6a6a',
    'focusBorder': '#0090f1', 'button-background': '#007acc', 'button-hoverBackground': '#0062a3',
    'button-foreground': '#ffffff', 'errorForeground': '#a1260d', 'editorWarning-foreground': '#8a6100',
    'testing-iconPassed': '#2e7d32', 'sideBar-background': '#f8f8f8', 'menu-background': '#f3f3f3',
    'menu-border': '#cecece', 'menu-foreground': '#3b3b3b', 'menu-selectionBackground': '#0060c0',
    'menu-selectionForeground': '#ffffff', 'textLink-foreground': '#0b5cad',
  },
};

/* ------------------------------------------------------------- the harness */
// The page is a webview with no host: this stands in for one. Every call the
// app makes is answered from the fixtures above, so the screenshots show a
// real render of the real bundle rather than a mock-up of one.
const HOST_SCRIPT = ({ models, subscriptions, providers, offers, tokens }) => {
  const post = (message) => window.postMessage(message, '*');
  const reply = (frame, body, status = 200) => post({
    type: 'rpc',
    rpc: frame.rpc,
    ok: true,
    result: { status, statusText: '', headers: { 'content-type': 'application/json' }, body: JSON.stringify(body) },
  });
  const answers = (path) => {
    // The form's own three calls answer before the list branch below, which
    // would otherwise swallow them.
    if (path.startsWith('/api/llm-models/provider-models')) return { models: ['glm-5', 'glm-5.3'] };
    if (path.startsWith('/api/llm-models/test')) return { ok: true };
    if (path.startsWith('/api/llm-models/catalog-caps')) {
      return { effortsKnown: true, efforts: ['low', 'medium', 'high'], contextWindow: 128000, maxOutput: 32768 };
    }
    if (path.startsWith('/api/llm-models')) return { models, total: models.length, page: 1, pageSize: 200, defaultModelId: 'm1' };
    if (path.startsWith('/api/llm-providers')) return providers;
    if (path.startsWith('/api/subscriptions/opencode/offers')) return offers;
    if (path.startsWith('/api/subscriptions/chatgpt/offers')) return offers;
    if (path.startsWith('/api/subscriptions')) return subscriptions;
    if (path.startsWith('/api/auth/login/opencode')) {
      return { provider: 'opencode', loginId: 'l-1', status: 'complete', account: { name: 'wubinwill@gmail.com', detail: 'Pro' }, canLogout: true };
    }
    if (path.startsWith('/api/auth/login/')) return { provider: 'qodercn', loginId: 'l-1', status: 'pending' };
    if (path.startsWith('/api/chat/sessions')) return { records: [], total: 0 };
    if (path.startsWith('/api/v1/projects')) return { projects: [] };
    if (path.startsWith('/api/chat/model')) return { records: [], status: [] };
    return {};
  };
  window.acquireVsCodeApi = () => ({
    postMessage(message) {
      if (!message || message.type !== 'rpc') return;
      if (message.method === 'http') {
        const path = String(message.params?.path ?? '');
        // A reader can be behind a gateway that does not answer: the run flips
        // this to prove the page says so instead of drawing an empty list.
        if (window.__gate?.failSubscriptions && path.startsWith('/api/subscriptions')) {
          queueMicrotask(() => reply(message, { error: 'subscriptions unavailable' }, 500));
          return;
        }
        // A sign-in that starts is counted: 「继续用这个账号」 must not begin one.
        if (path.startsWith('/api/auth/login/') && window.__gate) window.__gate.loginStarts += 1;
        queueMicrotask(() => reply(message, answers(path)));
        return;
      }
      if (message.method === 'ws.open') {
        post({ type: 'wsState', socket: 1, up: true });
        queueMicrotask(() => post({ type: 'rpc', rpc: message.rpc, ok: true, result: { socket: 1 } }));
        return;
      }
      if (message.method === 'openSettingsTab') {
        queueMicrotask(() => post({ type: 'rpc', rpc: message.rpc, ok: true, result: null }));
      }
    },
  });
  const style = document.createElement('style');
  const vars = Object.entries(tokens).map(([name, value]) => `--vscode-${name}: ${value};`).join('');
  style.textContent = `:root{${vars}}`;
  document.addEventListener('DOMContentLoaded', () => document.head.appendChild(style), { once: true });
  window.__gate = {
    frame: (message) => post(message),
    failSubscriptions: false,
    loginStarts: 0,
    setTokens(next) {
      style.textContent = `:root{${Object.entries(next).map(([name, value]) => `--vscode-${name}: ${value};`).join('')}}`;
    },
  };
};

function serve(root) {
  const types = { '.html': 'text/html', '.js': 'text/javascript', '.css': 'text/css', '.svg': 'image/svg+xml', '.json': 'application/json', '.woff2': 'font/woff2' };
  const server = http.createServer((request, response) => {
    const url = new URL(request.url, 'http://127.0.0.1');
    if (!url.pathname.startsWith(`${assetPrefix}/`)) {
      response.writeHead(404);
      response.end('not found');
      return;
    }
    const pathname = decodeURIComponent(url.pathname.slice(assetPrefix.length));
    const file = path.join(root, pathname === '/' ? '/index.html' : pathname);
    if (!file.startsWith(root) || !fs.existsSync(file) || fs.statSync(file).isDirectory()) {
      response.writeHead(404);
      response.end('not found');
      return;
    }
    let body = fs.readFileSync(file);
    if (path.extname(file) === '.html') {
      body = Buffer.from(body.toString()
        .split('src="/assets/').join(`src="${assetPrefix}/assets/`)
        .split('href="/assets/').join(`href="${assetPrefix}/assets/`)
        .split('src="./assets/').join(`src="${assetPrefix}/assets/`)
        .split('href="./assets/').join(`href="${assetPrefix}/assets/`));
    }
    response.writeHead(200, { 'content-type': types[path.extname(file)] ?? 'application/octet-stream' });
    response.end(body);
  });
  return new Promise((resolve) => server.listen(0, '127.0.0.1', () => resolve(server)));
}

/* ------------------------------------------------------------------ checks */
function hexToRgb(hex) {
  const value = hex.replace('#', '');
  const number = Number.parseInt(value, 16);
  return `rgb(${(number >> 16) & 255}, ${(number >> 8) & 255}, ${number & 255})`;
}

(async () => {
  assert.ok(fs.existsSync(path.join(dist, 'index.html')), 'build the webview first: cd editors/vscode/webview && npm run build');
  const server = process.env.GATE_URL ? null : await serve(dist);
  const origin = process.env.GATE_URL || `http://127.0.0.1:${server.address().port}`;
  const entryUrl = process.env.GATE_URL
    ? `${origin.replace(/\/$/, '')}/index.html`
    : `${origin}${assetPrefix}/index.html`;
  const browser = await chromium.launch({
    headless: !process.env.GATE_HEADED,
    // GATE_CHANNEL=chrome drives the machine's own installed Chrome instead of
    // Playwright's bundled build: the owner's "real machine" run.
    channel: process.env.GATE_CHANNEL || undefined,
  });
  const results = [];
  const check = (label, fn) => { fn(); results.push(label); };
  const errors = [];
  const failedAssets = [];

  try {
    for (const theme of themes) {
      for (const width of widths) {
        const page = await browser.newPage({ viewport: { width, height: 900 } });
        page.on('pageerror', (error) => errors.push(`${theme}/${width}: ${error.message}`));
        page.on('response', (response) => {
          if (response.status() >= 400 && /\.(?:js|css|woff2?)(?:\?|$)/.test(response.url())) {
            failedAssets.push(`${theme}/${width}: ${response.status()} ${response.url()}`);
          }
        });
        await page.addInitScript(`(${HOST_SCRIPT})(${JSON.stringify({ models: MODELS, subscriptions: SUBSCRIPTIONS, providers: PROVIDERS, offers: OFFERS, tokens: TOKENS[theme] })})`);
        await page.goto(entryUrl);
        await page.waitForSelector('[data-testid="model-chip"]');
        await page.evaluate(({ theme }) => window.__gate.frame({ type: 'theme', dark: theme === 'dark' }), { theme });
        // The panel reads its words from the host's locale, the way VS Code
        // hands one to a webview; the harness says Chinese, as the screenshots
        // the owner reviewed did.
        await page.evaluate(() => window.__gate.frame({ type: 'locale', locale: 'zh-cn' }));

        // The panel's own entry: the model menu's foot.
        await page.click('[data-testid="model-chip"]');
        await page.click('[data-testid="model-manage"]');
        await page.waitForSelector('[data-testid="models-settings"]');
        await page.waitForSelector('[data-testid="models-row-m1"]');

        const noOverflow = async (what) => {
          const overflow = await page.evaluate(() => {
            const root = document.querySelector('.fhs');
            const scrollers = [document.scrollingElement, root, ...document.querySelectorAll('.fhs .page-body, .fhs .wide-body, .fhs .page, .fhs .mfp-body')];
            return scrollers
              .filter(Boolean)
              .map((element) => ({ element: element.className || element.tagName, over: element.scrollWidth - element.clientWidth }))
              .filter((entry) => entry.over > 1);
          });
          assert.deepEqual(overflow, [], `${what}: nothing scrolls sideways at ${width}px (${theme})`);
        };

        await noOverflow('models page');
        check(`models page at ${width}px ${theme}: no sideways scroll`, () => {});
        if (shots) await page.screenshot({ path: path.join(shotDir, `422-shot-list-${theme}-${width}.png`) });

        // The row menu's edit action loads the form chunk lazily. It must work
        // from the webview's resource subpath, not only from a site root.
        await page.click('[data-testid="models-more-m1"]');
        await page.click('[data-testid="models-menu-edit-m1"]');
        await page.waitForSelector('[data-testid="models-form-title"]');
        const editTitle = (await page.textContent('[data-testid="models-form-title"]')).trim();
        check(`models edit at ${width}px ${theme}: opens from the resource subpath`, () => {
          assert.equal(editTitle, '编辑模型');
        });
        await page.click('[data-testid="models-form-back"]');
        await page.waitForSelector('[data-testid="models-row-m1"]');

        // A working login's actions appear on focus, and only then.
        await page.click('[data-testid="models-login"]');
        await page.waitForSelector('[data-testid="accounts-settings"]');
        await page.waitForSelector('[data-testid="acct-row-volcengine"]');

        const quiet = await page.evaluate(async () => {
          const row = document.querySelector('[data-testid="acct-row-opencode"]');
          const acts = row.querySelector('.acct-acts');
          const before = getComputedStyle(acts).opacity;
          row.querySelector('[data-testid="acct-switch-opencode"]').focus();
          // The reveal is a 0.1s transition: read it once it has run.
          await new Promise((resolve) => setTimeout(resolve, 250));
          return { before, after: getComputedStyle(acts).opacity };
        });
        check(`accounts page at ${width}px ${theme}: a working login stays quiet until focused`, () => {
          assert.equal(quiet.before, '0', 'a working login shows no action at rest');
          assert.equal(quiet.after, '1', 'focus reveals the row’s actions');
        });

        const ended = await page.evaluate(() => {
          const row = document.querySelector('[data-testid="acct-row-qodercn"]');
          return {
            classes: row.className,
            opacity: getComputedStyle(row.querySelector('.acct-acts')).opacity,
            actions: row.querySelectorAll('.acct-acts button').length,
          };
        });
        check(`accounts page at ${width}px ${theme}: a login that ended shows both actions`, () => {
          assert.ok(!ended.classes.includes('acct-quiet'), 'a row that needs work is never quiet');
          assert.equal(ended.opacity, '1');
          assert.equal(ended.actions, 2);
        });

        const env = await page.evaluate(() => document.querySelectorAll('[data-testid="acct-row-opencode-go"] .acct-acts button').length);
        check(`accounts page at ${width}px ${theme}: an environment login offers nothing`, () => assert.equal(env, 0));

        // The three surfaces state the same two facts (owner 2026-12-01): the
        // word rides only the logins that need work, and a login whose catalogue
        // could not be read still counts as signed in — ChatGPT here answers
        // `unreachable` and draws exactly what a working login draws.
        const words = await page.evaluate(() => {
          const tag = (id) => document.querySelector(`[data-testid="acct-state-${id}"]`)?.textContent?.trim() ?? '';
          const row = (id) => document.querySelector(`[data-testid="acct-row-${id}"]`);
          return {
            core: { tag: tag('opencode'), quiet: row('opencode').className.includes('acct-quiet') },
            unreachable: {
              tag: tag('chatgpt'),
              quiet: row('chatgpt').className.includes('acct-quiet'),
              clickable: document.querySelector('[data-testid="acct-continue-chatgpt"]')?.getAttribute('role'),
              acts: [...row('chatgpt').querySelectorAll('.acct-acts button')].map((b) => b.dataset.testid),
            },
            dead: tag('qodercn'),
            missing: tag('volcengine'),
          };
        });
        check(`accounts page at ${width}px ${theme}: one word for the logins that need work, none for the rest`, () => {
          assert.equal(words.core.tag, '');
          assert.equal(words.core.quiet, true);
          assert.equal(words.unreachable.tag, '');
          assert.equal(words.unreachable.quiet, true);
          assert.equal(words.unreachable.clickable, 'button');
          assert.deepEqual(words.unreachable.acts, ['acct-switch-chatgpt', 'acct-logout-chatgpt']);
          assert.equal(words.dead, '登录已失效');
          assert.equal(words.missing, '未登录');
        });

        await noOverflow('accounts page');
        check(`accounts page at ${width}px ${theme}: no sideways scroll`, () => {});
        // Nothing is focused when a reader arrives: the shot shows the rows at
        // rest, which is the state the reveal rule is about.
        await page.evaluate(() => document.activeElement?.blur?.());
        if (shots) await page.screenshot({ path: path.join(shotDir, `422-shot-accounts-${theme}-${width}.png`) });

        // A working login is a way on: the row itself opens the models it
        // unlocked, and no authorization is started for it.
        await page.evaluate(() => { window.__gate.loginStarts = 0; });
        await page.click('[data-testid="acct-continue-opencode"]');
        await page.waitForSelector('[data-testid="models-login-account"]');
        const continued = await page.evaluate(() => ({
          step: document.querySelector('[data-testid="models-subscribe-step"]')?.textContent?.trim() ?? '',
          starts: window.__gate.loginStarts,
          offers: document.querySelectorAll('[data-offer]').length,
          waiting: document.body.textContent.includes('等待授权'),
        }));
        check(`accounts page at ${width}px ${theme}: a working row opens its models without signing in`, () => {
          assert.equal(continued.step, '第 2 步，共 2 步：选择模型');
          assert.equal(continued.starts, 0, 'no sign-in is started to show a login that works');
          assert.ok(continued.offers > 0, `the listing is drawn (${continued.offers} rows)`);
          assert.equal(continued.waiting, false);
        });
        await page.click('[data-testid="login-cancel"]');
        await page.waitForSelector('[data-testid="accounts-settings"]');

        // One service's sign-in, on its own page.
        await page.click('[data-testid="acct-relogin-qodercn"]');
        await page.waitForSelector('[data-testid="provider-login"]');
        // The title names the service once its own read answers.
        await page.waitForFunction(() => document.querySelector('[data-testid="login-title"]')?.textContent?.includes('Qoder CN'));
        const title = (await page.textContent('[data-testid="login-title"]')).trim();
        check(`login page at ${width}px ${theme}: named after the service it signs in`, () => assert.equal(title, '登录 Qoder CN'));
        await noOverflow('login page');
        check(`login page at ${width}px ${theme}: no sideways scroll`, () => {});
        const loginUi = await page.evaluate(() => {
          const open = document.querySelector('[data-testid="models-login-open"]');
          const auth = document.querySelector('[data-testid="provider-login"] .auth');
          const foot = document.querySelector('.page-foot');
          return {
            openBg: getComputedStyle(open).backgroundColor,
            openColor: getComputedStyle(open).color,
            // The terminal's /connect offers three options and no 重新登录: the
            // page keeps the same set, so this button must be gone.
            retry: document.querySelector('[data-testid="models-login-retry"]') !== null,
            footerGap: foot.getBoundingClientRect().top - auth.getBoundingClientRect().bottom,
          };
        });
        check(`login page at ${width}px ${theme}: editor colors, no 重新登录, footer spacing`, () => {
          assert.equal(loginUi.openBg, hexToRgb(TOKENS[theme]['button-background']));
          assert.equal(loginUi.openColor, hexToRgb(TOKENS[theme]['button-foreground']));
          assert.equal(loginUi.retry, false, 'the page carries no 重新登录 button');
          assert.ok(loginUi.footerGap >= 8, `the flow stays clear of the footer rule (${loginUi.footerGap}px)`);
        });
        // The page is opened for one service: it signs that one in at its own
        // first step and never draws the subscription picker behind it.
        const signInStep = await page.evaluate(() => ({
          step: document.querySelector('[data-testid="models-subscribe-step"]')?.textContent?.trim() ?? '',
          rows: document.querySelectorAll('[data-subscription]').length,
          text: document.querySelector('[data-testid="provider-login"]')?.textContent ?? '',
        }));
        check(`login page at ${width}px ${theme}: signs the service in with no picker step`, () => {
          assert.equal(signInStep.step, '第 1 步，共 2 步：登录');
          assert.equal(signInStep.rows, 0);
          assert.ok(!signInStep.text.includes('选择订阅'), signInStep.text.slice(0, 120));
        });
        if (shots) await page.screenshot({ path: path.join(shotDir, `422-shot-login-${theme}-${width}.png`) });

        // A gateway that does not answer leaves the page saying the read failed,
        // with the retry beside it — not a picker that only looks empty — and the
        // retry reads again and signs the service in.
        await page.click('[data-testid="login-cancel"]');
        await page.waitForSelector('[data-testid="accounts-settings"]');
        await page.evaluate(() => { window.__gate.failSubscriptions = true; });
        await page.click('[data-testid="acct-relogin-qodercn"]');
        await page.waitForSelector('[data-testid="models-login-read-error"]');
        const unread = await page.evaluate(() => ({
          error: document.querySelector('[data-testid="models-login-read-error"]')?.textContent?.trim() ?? '',
          retry: document.querySelector('[data-testid="models-login-read-retry"]')?.textContent?.trim() ?? '',
          rows: document.querySelectorAll('[data-subscription]').length,
          text: document.querySelector('[data-testid="provider-login"]')?.textContent ?? '',
        }));
        check(`login page at ${width}px ${theme}: a failed read is said, not drawn as an empty list`, () => {
          assert.equal(unread.error, '读取订阅账号失败');
          assert.equal(unread.retry, '重试');
          assert.equal(unread.rows, 0);
          assert.ok(!unread.text.includes('今天没有可登录的订阅'), unread.text.slice(0, 120));
        });
        if (shots) await page.screenshot({ path: path.join(shotDir, `422-shot-login-read-failed-${theme}-${width}.png`) });
        await page.evaluate(() => { window.__gate.failSubscriptions = false; });
        await page.click('[data-testid="models-login-read-retry"]');
        await page.waitForSelector('[data-testid="models-login-open"]');
        const reread = (await page.textContent('[data-testid="models-subscribe-step"]')).trim();
        check(`login page at ${width}px ${theme}: 重试 reads the list again and signs in`, () => {
          assert.equal(reread, '第 1 步，共 2 步：登录');
        });

        // OpenCode's finished step: the account line is the state, the two
        // actions name themselves on hover, and each subagent checkbox sits on
        // the same centre line as its label.
        await page.click('[data-testid="login-cancel"]');
        await page.waitForSelector('[data-testid="accounts-settings"]');
        await page.click('[data-testid="accounts-back"]');
        await page.waitForSelector('[data-testid="models-settings"]');
        await page.click('[data-testid="models-login"]');
        await page.waitForSelector('[data-testid="acct-row-opencode"]');
        await page.hover('[data-testid="acct-row-opencode"]');
        await page.click('[data-testid="acct-switch-opencode"]');
        await page.waitForSelector('[data-testid="models-login-account"]');
        await page.waitForSelector('[data-offer-subagents="0"]');
        const accountText = (await page.textContent('[data-testid="models-login-account"]')).trim();
        check(`signed-in page at ${width}px ${theme}: account line replaces the status badge`, () => {
          assert.ok(accountText.includes('wubinwill@gmail.com'), accountText);
          assert.ok(!accountText.includes('已登录'), accountText);
        });
        await page.hover('[data-testid="models-switch-account"]');
        await page.waitForSelector('[role="tooltip"]');
        const switchTip = (await page.textContent('[role="tooltip"]')).trim();
        await page.hover('[data-testid="models-logout"]');
        await page.waitForFunction(() => document.querySelector('[role="tooltip"]')?.textContent?.includes('退出登录'));
        const logoutTip = (await page.textContent('[role="tooltip"]')).trim();
        check(`signed-in page at ${width}px ${theme}: both account actions have hover tips`, () => {
          assert.ok(switchTip.includes('换个账号登录'), switchTip);
          assert.ok(logoutTip.includes('退出登录'), logoutTip);
        });
        const subagentAlignment = await page.evaluate(() => {
          const label = document.querySelector('.orow__sub');
          const box = label.querySelector('input').getBoundingClientRect();
          const text = label.querySelector('span').getBoundingClientRect();
          // The row's own checkbox, on its first line: the subagent box answers
          // it from the far end of the row, and the two must share a centre.
          const row = document.querySelector('.orow__check input').getBoundingClientRect();
          const centre = (rect) => (rect.top + rect.bottom) / 2;
          return {
            display: getComputedStyle(label).display,
            alignItems: getComputedStyle(label).alignItems,
            centreDelta: Math.abs(centre(box) - centre(text)),
            rowDelta: Math.abs(centre(box) - centre(row)),
          };
        });
        check(`signed-in page at ${width}px ${theme}: subagent checkbox and label are centred`, () => {
          assert.equal(subagentAlignment.alignItems, 'center');
          assert.ok(subagentAlignment.centreDelta <= 1, `centre delta ${subagentAlignment.centreDelta}px`);
        });
        check(`signed-in page at ${width}px ${theme}: subagent checkbox shares the row checkbox's centre line`, () => {
          assert.ok(subagentAlignment.rowDelta <= 1, `row centre delta ${subagentAlignment.rowDelta}px`);
        });
        // The pointer is on the sign-out action from the tip check: move it off
        // so the shot shows the page as a reader arrives, with no tip pinned
        // over the step line above the bar.
        await page.mouse.move(0, 0);
        if (shots) await page.screenshot({ path: path.join(shotDir, `422-shot-signed-in-${theme}-${width}.png`) });

        // The form: a page drawn in the editor's own controls, at the
        // prototype's measurements, with no field descriptions.
        await page.click('[data-testid="login-cancel"]');
        await page.waitForSelector('[data-testid="accounts-settings"]');
        await page.click('[data-testid="accounts-back"]');
        await page.waitForSelector('[data-testid="models-settings"]');
        await page.click('[data-testid="models-add"]');
        await page.waitForSelector('[data-testid="models-form-title"]');
        const form = await page.evaluate(() => {
          const head = document.querySelector('.mfp-head');
          const body = document.querySelector('.mf-page');
          const label = document.querySelector('.mf-page .mf-label');
          const control = document.querySelector('.mf-page .mf-control');
          const protocol = document.querySelector('[data-testid="models-protocol-select"]');
          const save = document.querySelector('[data-testid="models-save"]');
          const cancel = document.querySelector('[data-testid="models-cancel"]');
          const pointed = {};
          for (const id of ['mf-base-url', 'mf-protocol', 'mf-model-name']) {
            const target = document.querySelector(`label[for="${id}"]`) ? document.getElementById(id) : null;
            pointed[id] = target ? target.tagName : null;
          }
          return {
            title: document.querySelector('[data-testid="models-form-title"]')?.textContent?.trim(),
            hints: document.querySelectorAll('.fhint:not(.acct-hint)').length,
            headHeight: Math.round(head.getBoundingClientRect().height),
            paddingTop: getComputedStyle(body).paddingTop,
            paddingLeft: getComputedStyle(body).paddingLeft,
            labelSize: getComputedStyle(label).fontSize,
            labelWeight: getComputedStyle(label).fontWeight,
            controlHeight: Math.round(control.getBoundingClientRect().height),
            controlRadius: getComputedStyle(control).borderRadius,
            controlBg: getComputedStyle(control).backgroundColor,
            protocolAppearance: getComputedStyle(protocol).appearance,
            protocolChevron: protocol.parentElement.querySelector('svg') !== null,
            test: document.querySelector('[data-testid="models-test"]') !== null,
            capsFields: document.querySelectorAll('.caps .mf-field').length,
            capsDisclosure: document.querySelector('.caps button[aria-expanded]') !== null,
            // The two permission rows are the prototype's own switches (plan
            // 444), and 「允许关闭思考」 is gone.
            switchRows: [...document.querySelectorAll('.caps .mf-field input[role="switch"]')].map((el) => el.getAttribute('data-testid') ?? el.getAttribute('data-switch')),
            reasoningOffRow: document.querySelector('.caps [data-switch="reasoningOff"]') !== null,
            sliders: {
              context: document.querySelector('input[type="range"][data-field="contextWindow"]') !== null,
              output: document.querySelector('input[type="range"][data-field="maxOutput"]') !== null,
            },
            // Nothing else lives in those two rows: no box to tick, no unit, no
            // note explaining what a token is.
            sliderRowExtras: ['contextWindow', 'maxOutput'].map((field) => {
              const row = document.querySelector(`input[data-field="${field}"]`).closest('.mf-field');
              return {
                checkbox: row.querySelector('input[type="checkbox"]') !== null,
                unit: row.querySelector('.mf-unit') !== null,
                note: row.querySelector('.mf-note') !== null,
              };
            }),
            saveMinWidth: getComputedStyle(save).minWidth,
            saveBg: getComputedStyle(save).backgroundColor,
            saveColor: getComputedStyle(save).color,
            cancelBg: getComputedStyle(cancel).backgroundColor,
            cancelColor: getComputedStyle(cancel).color,
            cancelBorderWidth: getComputedStyle(cancel).borderTopWidth,
            cancelBorderColor: getComputedStyle(cancel).borderTopColor,
            pointed,
          };
        });
        check(`form page at ${width}px ${theme}: the editor's own controls at the prototype's measurements`, () => {
          assert.equal(form.title, '添加模型');
          assert.equal(form.hints, 0, 'the panel’s fields carry no .fhint block');
          assert.equal(form.headHeight, 40, 'the title bar is 40px');
          assert.equal(form.paddingTop, '14px', 'narrow widths use 14px 14px 20px');
          assert.equal(form.paddingLeft, '14px', 'narrow widths use 14px 14px 20px');
          assert.equal(form.labelSize, '12px');
          assert.equal(form.labelWeight, '600');
          assert.equal(form.controlHeight, 30);
          assert.equal(form.controlRadius, '2px');
          assert.equal(form.controlBg, hexToRgb(TOKENS[theme]['input-background']));
          // The arrow is the page's own, drawn inside the control: the browser
          // must not be painting one of its own beside it.
          assert.equal(form.protocolAppearance, 'none');
          assert.equal(form.protocolChevron, true, 'the protocol select carries the page’s chevron');
          assert.equal(form.test, false, 'an incomplete form offers no test connection');
          assert.equal(form.capsDisclosure, false, 'no disclosure is left to open');
          // inputs, subagent, supports-thinking, the level boxes, the two
          // sliders and the parameters — the off-switch row is gone (plan 444).
          assert.equal(form.capsFields, 7, 'every capability row is a flat mf-field');
          assert.deepEqual(form.switchRows, ['models-subagent-allowed', 'reasoning'], 'the two permission rows are role=switch');
          assert.equal(form.reasoningOffRow, false, '「允许关闭思考」 has no row of its own');
          // The two numbers are sliders, and nothing else lives in their rows.
          assert.deepEqual(form.sliders, { context: true, output: true }, 'the two numbers are sliders');
          assert.deepEqual(
            form.sliderRowExtras,
            [
              { checkbox: false, unit: false, note: false },
              { checkbox: false, unit: false, note: false },
            ],
            'a slider row carries no checkbox, unit or note',
          );
          assert.equal(form.saveMinWidth, '62px');
          assert.equal(form.saveBg, hexToRgb(TOKENS[theme]['button-background']));
          assert.equal(form.saveColor, hexToRgb(TOKENS[theme]['button-foreground']));
          assert.equal(form.cancelBg, 'rgba(0, 0, 0, 0)');
          assert.equal(form.cancelColor, hexToRgb(TOKENS[theme].foreground));
          assert.equal(form.cancelBorderWidth, '1px');
          assert.equal(form.cancelBorderColor, hexToRgb(TOKENS[theme]['input-border']));
          assert.deepEqual(form.pointed, { 'mf-base-url': 'INPUT', 'mf-protocol': 'SELECT', 'mf-model-name': 'INPUT' });
        });
        await noOverflow('form page');
        check(`form page at ${width}px ${theme}: no sideways scroll`, () => {});
        if (shots) await page.screenshot({ path: path.join(shotDir, `422-shot-form-${theme}-${width}.png`) });

        // An incomplete form is answered here, not by the gateway.
        await page.click('[data-testid="models-save"]');
        await page.waitForSelector('.mf-page [aria-invalid="true"]');
        const refused = await page.evaluate(() => ({
          alerts: [...document.querySelectorAll('.mf-page [role="alert"]')].map((node) => node.textContent.trim()),
          invalid: [...document.querySelectorAll('.mf-page [aria-invalid="true"]')].map((node) => ({
            testid: node.getAttribute('data-testid'),
            border: getComputedStyle(node).borderTopColor,
          })),
          stillOnForm: document.querySelector('[data-testid="models-form-title"]') !== null,
        }));
        check(`form page at ${width}px ${theme}: an incomplete form is answered inline, in the error colour`, () => {
          assert.deepEqual(refused.alerts.sort(), ['请填写接口地址。', '请填写模型名称。', '请选择服务商。'].sort());
          assert.deepEqual(
            refused.invalid.map((entry) => entry.testid).sort(),
            ['models-base-url', 'models-model-name', 'models-provider-trigger'],
          );
          for (const entry of refused.invalid) {
            assert.equal(entry.border, hexToRgb(TOKENS[theme].errorForeground), `${entry.testid} wears the error border`);
          }
          assert.equal(refused.stillOnForm, true);
        });

        // An Anthropic-compatible first line chooses the protocol and greys
        // the field out; typing an address releases it again.
        await page.click('[data-testid="models-provider-trigger"]');
        await page.waitForSelector('[data-testid="models-provider-search"]');
        await page.click('[data-provider="minimax"]');
        await page.waitForFunction(() => document.querySelector('[data-testid="models-protocol-select"]')?.disabled === true);
        const locked = await page.evaluate(() => ({
          disabled: document.querySelector('[data-testid="models-protocol-select"]').disabled,
          value: document.querySelector('[data-testid="models-protocol-select"]').value,
          arrow: document.querySelector('[data-testid="models-endpoint-toggle"]') !== null,
        }));
        check(`form page at ${width}px ${theme}: an Anthropic-compatible line locks the protocol`, () => {
          assert.equal(locked.disabled, true);
          assert.equal(locked.value, '/v1/messages');
          assert.equal(locked.arrow, true, 'the address field offers its lines');
        });
        // An address nobody registered releases the choice and keeps the
        // value; a registered line locks it again, on that line's protocol
        // (plan 444's rule, either direction).
        await page.fill('[data-testid="models-base-url"]', 'https://api.minimax.example/v1');
        await page.waitForFunction(() => document.querySelector('[data-testid="models-protocol-select"]')?.disabled === false);
        const released = await page.evaluate(() => document.querySelector('[data-testid="models-protocol-select"]').value);
        check(`form page at ${width}px ${theme}: typing an unregistered address releases the protocol, value kept`, () => {
          assert.equal(released, '/v1/messages');
        });
        await page.fill('[data-testid="models-base-url"]', 'https://api.minimax.cn/v1');
        await page.waitForFunction(() => document.querySelector('[data-testid="models-protocol-select"]')?.disabled === true);
        const relocked = await page.evaluate(() => document.querySelector('[data-testid="models-protocol-select"]').value);
        check(`form page at ${width}px ${theme}: typing a registered line re-locks the protocol to its own`, () => {
          assert.equal(relocked, '/chat/completions');
        });

        // A key asks the provider for its ids; a model name asks the catalog
        // for the model's own answer.
        await page.fill('[data-testid="models-api-key"]', 'sk-gate');
        await page.waitForSelector('[data-testid="models-model-toggle"]');
        await page.fill('[data-testid="models-model-name"]', 'glm-5');
        await page.waitForSelector('select[data-field="defaultEffort"]');
        await page.waitForFunction(() => document.querySelector('[data-testid="models-save"]').disabled === false);
        const filled = await page.evaluate(() => {
          const effort = document.querySelector('select[data-field="defaultEffort"]');
          const name = document.querySelector('[data-testid="models-model-name"]').getBoundingClientRect();
          const test = document.querySelector('[data-testid="models-test"]').getBoundingClientRect();
          const firstCapsRow = document.querySelector('.caps .mf-field');
          return {
            effortOptions: [...effort.options].map((option) => option.value),
            effortAppearance: getComputedStyle(effort).appearance,
            effortChevron: effort.parentElement.querySelector('svg') !== null,
            // The button belongs to the model name, not to the key (owner
            // 2026-12-05): neither beside nor under the API Key field.
            testInModelField: document.querySelector('[data-testid="models-test"]').closest('.mf-field--model') !== null,
            testBelowName: test.top >= name.bottom,
            // The two numbers are sliders resting on the ceiling (owner
            // 2026-12-05): the model data answers 128000 and 32768, so the
            // window offers 16K / 64K / 128K and the output 4K / 16K / 33K /
            // 64K / 128K, each resting on its own last stop.
            contextRange: document.querySelector('input[type="range"][data-field="contextWindow"]')?.value ?? null,
            contextMax: document.querySelector('input[type="range"][data-field="contextWindow"]')?.max ?? null,
            contextText: document.querySelector('input[data-field="contextWindow"]').closest('.mf-field').querySelector('.mf-tick-label--current')?.textContent?.trim() ?? '',
            outputRange: document.querySelector('input[type="range"][data-field="maxOutput"]')?.value ?? null,
            outputMax: document.querySelector('input[type="range"][data-field="maxOutput"]')?.max ?? null,
            outputText: document.querySelector('input[data-field="maxOutput"]').closest('.mf-field').querySelector('.mf-tick-label--current')?.textContent?.trim() ?? '',
            // The rail shares the other fields' column: its edges are the
            // params textarea's.
            rail: (() => {
              const rail = document.querySelector('.mf-rail').getBoundingClientRect();
              const params = document.querySelector('[data-testid="models-params"]').getBoundingClientRect();
              return { left: Math.round(rail.left), right: Math.round(rail.right), paramsLeft: Math.round(params.left), paramsRight: Math.round(params.right) };
            })(),
            checkboxRows: document.querySelectorAll('.caps .mf-field input[type="checkbox"]').length,
            params: document.querySelector('[data-testid="models-params"]')?.tagName,
            firstCapsBorder: getComputedStyle(firstCapsRow).borderTopWidth,
          };
        });
        check(`form page at ${width}px ${theme}: the filled form offers the level, the test under the model name and every capability row`, () => {
          assert.deepEqual(filled.effortOptions, ['low', 'medium', 'high']);
          assert.ok(!filled.effortOptions.includes(''), 'the level is required: there is no empty option');
          assert.equal(filled.effortAppearance, 'none');
          assert.equal(filled.effortChevron, true, '默认思考强度 carries the page’s own chevron');
          assert.equal(filled.testInModelField, true, 'the test connection lives in the model name’s field');
          assert.equal(filled.testBelowName, true, 'the test connection sits under the model name input');
          // The fixture answers 128000 and 32768: the window offers three stops
          // and its own value is the ceiling, so it rests there; the output
          // offers five and its own 32768 joined them, so it rests on that.
          assert.equal(filled.contextMax, '2');
          assert.equal(filled.contextRange, '2', 'the context slider rests on its own 128K');
          assert.equal(filled.contextText, '128K');
          assert.equal(filled.outputMax, '4');
          assert.equal(filled.outputRange, '2', 'the output slider rests on its own 33K');
          assert.equal(filled.outputText, '33K');
          assert.equal(filled.rail.left, filled.rail.paramsLeft, 'the rail starts where the other controls start');
          assert.equal(filled.rail.right, filled.rail.paramsRight, 'the rail ends where the other controls end');
          assert.ok(filled.checkboxRows >= 1, `the capability boxes are in the DOM (${filled.checkboxRows})`);
          assert.equal(filled.params, 'TEXTAREA');
          // Sibling selectors match the DOM tree, so the first row under `.caps`
          // gets its rule here, not from the row above it.
          assert.equal(filled.firstCapsBorder, '1px');
        });
        await noOverflow('filled form page');
        check(`form page at ${width}px ${theme}: the filled form does not scroll sideways`, () => {});
        if (shots) await page.screenshot({ path: path.join(shotDir, `422-shot-form-filled-${theme}-${width}.png`) });

        // The whole rail is the hit area: a real press a third of the way along
        // it jumps the thumb to the nearest stop, no aiming at the bar.
        const railBox = await page.evaluate(() => {
          const box = document.querySelector('input[data-field="contextWindow"]').closest('.mf-range').getBoundingClientRect();
          return { x: box.left, y: box.top + box.height / 2, width: box.width };
        });
        await page.mouse.click(railBox.x + railBox.width / 3, railBox.y);
        await page.waitForFunction(
          () => document.querySelector('input[data-field="contextWindow"]').closest('.mf-field').querySelector('.mf-tick-label--current')?.textContent?.trim() === '64K',
        );
        check(`form page at ${width}px ${theme}: a press anywhere on the rail jumps to the nearest stop`, () => {});
        // Put the thumb back so the screenshots and the discard step below see
        // the resting state again.
        await page.mouse.click(railBox.x + railBox.width - 2, railBox.y);
        await page.waitForFunction(
          () => document.querySelector('input[data-field="contextWindow"]').closest('.mf-field').querySelector('.mf-tick-label--current')?.textContent?.trim() === '128K',
        );

        // Leaving with unsaved changes asks first.
        await page.fill('[data-testid="models-model-name"]', 'glm-5.3');
        await page.click('[data-testid="models-form-back"]');
        await page.waitForSelector('[role="alertdialog"]');
        if (shots) await page.screenshot({ path: path.join(shotDir, `422-shot-form-discard-${theme}-${width}.png`) });
        await page.click('.mf-dialog-actions .mfp-btn--secondary');
        await page.waitForFunction(() => document.querySelector('[role="alertdialog"]') === null);
        const kept = await page.evaluate(() => document.querySelector('[data-testid="models-form-title"]') !== null);
        check(`form page at ${width}px ${theme}: 继续编辑 closes the question and keeps the form`, () => {
          assert.equal(kept, true);
        });
        await page.click('[data-testid="models-form-back"]');
        await page.waitForSelector('[role="alertdialog"]');
        await page.click('.mf-dialog-actions .mfp-btn--primary');
        await page.waitForSelector('[data-testid="models-row-m1"]');
        check(`form page at ${width}px ${theme}: 放弃更改 returns to the list`, () => {});

        // No dot separator anywhere the panel draws.
        const dots = await page.evaluate(() => (document.querySelector('.fhs')?.innerText ?? '').includes('·'));
        check(`every page at ${width}px ${theme}: no dot separator`, () => assert.equal(dots, false));

        // The editor tab: the same rows, with the rail beside them.
        await page.evaluate(() => window.__gate.frame({ type: 'workspace', folders: ['/ws/repo'], root: '/ws/repo', settings: { followUpQueueMode: 'steer', composerEnterBehavior: 'send', settingsCount: 10 } }));
        await page.evaluate(() => window.__gate.frame({ type: 'openSettings', page: 'models' }));
        await page.waitForSelector('[data-testid="settings-workbench"]');
        await page.setViewportSize({ width: 1180, height: 900 });
        const rail = await page.evaluate(() => ({
          items: [...document.querySelectorAll('.rail-item')].map((item) => item.textContent.replace(/\s+/g, ' ').trim()),
          current: document.querySelector('.rail-item[aria-current="true"]')?.textContent?.trim(),
          count: document.querySelector('[data-testid="settings-native-count"]')?.textContent?.trim(),
        }));
        check(`settings tab ${theme}: two rail entries, the count on the extension’s`, () => {
          assert.deepEqual(rail.items, ['模型管理', '扩展设置（10）']);
          assert.equal(rail.current, '模型管理');
          assert.equal(rail.count, '（10）');
        });
        await noOverflow('settings tab');
        check(`settings tab ${theme}: no sideways scroll`, () => {});

        // The same form, widened into a tab: the column keeps its 640px and the
        // roomier padding the prototype uses above 540px.
        await page.click('[data-testid="models-add"]');
        await page.waitForSelector('[data-testid="models-form-title"]');
        const tabForm = await page.evaluate(() => {
          const body = document.querySelector('.mf-page');
          return {
            paddingTop: getComputedStyle(body).paddingTop,
            paddingLeft: getComputedStyle(body).paddingLeft,
            width: Math.round(body.getBoundingClientRect().width),
          };
        });
        check(`settings tab ${theme}: the form column is 640px with the wide padding`, () => {
          // The prototype's own `padding: 18px 20px 24px`.
          assert.equal(tabForm.paddingTop, '18px');
          assert.equal(tabForm.paddingLeft, '20px');
          assert.equal(tabForm.width, 640);
        });
        await noOverflow('settings tab form');
        check(`settings tab ${theme}: the form does not scroll sideways`, () => {});
        if (shots) await page.screenshot({ path: path.join(shotDir, `422-shot-tab-${theme}.png`) });

        await page.close();
      }
    }

    assert.deepEqual(errors, [], 'no page errors while the pages were driven');
    assert.deepEqual(failedAssets, [], 'no lazy asset failed to load from the webview resource subpath');
    console.log(`\n${results.length} checks passed`);
    for (const label of results) console.log(`  ok  ${label}`);
  } finally {
    await browser.close();
    if (server) server.close();
  }
})().catch((error) => {
  console.error(error);
  process.exitCode = 1;
});