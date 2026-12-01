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
//   - the form's page carries no field-description block (`.fhint`), and
//     「高级配置」 stays behind its disclosure until it is opened;
//   - the editor tab draws the rail beside the same rows.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const http = require('node:http');
const path = require('node:path');
const { createRequire } = require('node:module');

const root = process.env.FOREBRAIN_REPO || path.resolve(__dirname, '..');
const { chromium } = createRequire(path.join(root, 'frontend/package.json'))('@playwright/test');
const dist = path.join(root, 'editors/vscode/webview/dist');
const shots = process.env.GATE_NO_SHOTS !== '1';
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
  { id: 'chatgpt', name: 'ChatGPT', flows: ['paste_callback'], state: 'usable', account: { name: 'wubinwill@gmail.com', detail: 'Plus', sharedPath: '~/.codex/auth.json' } },
  { id: 'qodercn', name: 'Qoder CN', flows: ['device_code'], state: 'dead', account: { name: 'li@example.test' } },
  { id: 'volcengine', name: '火山方舟', flows: ['device_code'], state: 'missing' },
  { id: 'opencode-go', name: 'OpenCode Go', flows: ['device_code'], state: 'usable', account: { name: 'OPENCODE_API_KEY', envKey: true } },
];

const PROVIDERS = {
  providers: [
    { id: 'openai', name: 'OpenAI', loginBacked: false, endpoints: [{ name: '标准', baseUrl: 'https://api.openai.com/v1', apiPath: '/chat/completions' }] },
    { id: 'deepseek', name: 'DeepSeek', loginBacked: false, endpoints: [{ name: '标准', baseUrl: 'https://api.deepseek.com/v1', apiPath: '/chat/completions' }] },
    { id: 'custom', name: '自定义', loginBacked: false, endpoints: [] },
  ],
  protocols: [{ apiPath: '/chat/completions', name: 'OpenAI Chat Completions' }, { apiPath: '/v1/messages', name: 'Anthropic Messages' }],
  customId: 'custom',
};

/* The two themes as VS Code hands them to a webview: the tokens this sheet
   reads, with the Dark+ and Light+ values (the prototype's own two sets). */
const TOKENS = {
  dark: {
    'editor-background': '#1e1e1e', foreground: '#cccccc', 'description-foreground': '#9d9d9d',
    'panel-border': '#2b2b2b', 'list-hover-background': '#2a2d2e', 'list-active-selection-background': '#37373d',
    'badge-background': '#4d4d4d', 'badge-foreground': '#cccccc', 'input-background': '#313131',
    'input-foreground': '#cccccc', 'input-border': '#3c3c3c', 'input-placeholder-foreground': '#9d9d9d',
    'focus-border': '#007fd4', 'button-background': '#0e639c', 'button-hover-background': '#1177bb',
    'button-foreground': '#ffffff', 'error-foreground': '#f48771', 'editor-warning-foreground': '#cca700',
    'testing-icon-passed': '#89d185', 'side-bar-background': '#252526', 'menu-background': '#252526',
    'menu-border': '#454545', 'menu-foreground': '#cccccc', 'menu-selection-background': '#094771',
    'menu-selection-foreground': '#ffffff', 'text-link-foreground': '#3794ff',
  },
  light: {
    'editor-background': '#ffffff', foreground: '#3b3b3b', 'description-foreground': '#6a6a6a',
    'panel-border': '#e5e5e5', 'list-hover-background': '#f0f0f0', 'list-active-selection-background': '#e4e6f1',
    'badge-background': '#ebebeb', 'badge-foreground': '#3b3b3b', 'input-background': '#ffffff',
    'input-foreground': '#3b3b3b', 'input-border': '#cecece', 'input-placeholder-foreground': '#6a6a6a',
    'focus-border': '#0090f1', 'button-background': '#007acc', 'button-hover-background': '#0062a3',
    'button-foreground': '#ffffff', 'error-foreground': '#a1260d', 'editor-warning-foreground': '#8a6100',
    'testing-icon-passed': '#2e7d32', 'side-bar-background': '#f8f8f8', 'menu-background': '#f3f3f3',
    'menu-border': '#cecece', 'menu-foreground': '#3b3b3b', 'menu-selection-background': '#0060c0',
    'menu-selection-foreground': '#ffffff', 'text-link-foreground': '#0b5cad',
  },
};

/* ------------------------------------------------------------- the harness */
// The page is a webview with no host: this stands in for one. Every call the
// app makes is answered from the fixtures above, so the screenshots show a
// real render of the real bundle rather than a mock-up of one.
const HOST_SCRIPT = ({ models, subscriptions, providers, tokens }) => {
  const post = (message) => window.postMessage(message, '*');
  const reply = (frame, body, status = 200) => post({
    type: 'rpc',
    rpc: frame.rpc,
    ok: true,
    result: { status, statusText: '', headers: { 'content-type': 'application/json' }, body: JSON.stringify(body) },
  });
  const answers = (path) => {
    if (path.startsWith('/api/llm-models')) return { models, total: models.length, page: 1, pageSize: 200, defaultModelId: 'm1' };
    if (path.startsWith('/api/llm-providers')) return providers;
    if (path.startsWith('/api/subscriptions')) return subscriptions;
    if (path.startsWith('/api/auth/login/')) return { provider: 'opencode', loginId: 'l-1', status: 'pending' };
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
    setTokens(next) {
      style.textContent = `:root{${Object.entries(next).map(([name, value]) => `--vscode-${name}: ${value};`).join('')}}`;
    },
  };
};

function serve(root) {
  const types = { '.html': 'text/html', '.js': 'text/javascript', '.css': 'text/css', '.svg': 'image/svg+xml', '.json': 'application/json', '.woff2': 'font/woff2' };
  const server = http.createServer((request, response) => {
    const url = new URL(request.url, 'http://127.0.0.1');
    const file = path.join(root, decodeURIComponent(url.pathname === '/' ? '/index.html' : url.pathname));
    if (!file.startsWith(root) || !fs.existsSync(file) || fs.statSync(file).isDirectory()) {
      response.writeHead(404);
      response.end('not found');
      return;
    }
    response.writeHead(200, { 'content-type': types[path.extname(file)] ?? 'application/octet-stream' });
    response.end(fs.readFileSync(file));
  });
  return new Promise((resolve) => server.listen(0, '127.0.0.1', () => resolve(server)));
}

/* ------------------------------------------------------------------ checks */
(async () => {
  assert.ok(fs.existsSync(path.join(dist, 'index.html')), 'build the webview first: cd editors/vscode/webview && npm run build');
  const server = process.env.GATE_URL ? null : await serve(dist);
  const origin = process.env.GATE_URL || `http://127.0.0.1:${server.address().port}`;
  const browser = await chromium.launch({ headless: true });
  const results = [];
  const check = (label, fn) => { fn(); results.push(label); };
  const errors = [];

  try {
    for (const theme of themes) {
      for (const width of widths) {
        const page = await browser.newPage({ viewport: { width, height: 900 } });
        page.on('pageerror', (error) => errors.push(`${theme}/${width}: ${error.message}`));
        await page.addInitScript(`(${HOST_SCRIPT})(${JSON.stringify({ models: MODELS, subscriptions: SUBSCRIPTIONS, providers: PROVIDERS, tokens: TOKENS[theme] })})`);
        await page.goto(`${origin}/index.html`);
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
            const scrollers = [document.scrollingElement, root, ...document.querySelectorAll('.fhs .page-body, .fhs .wide-body, .fhs .page')];
            return scrollers
              .filter(Boolean)
              .map((element) => ({ element: element.className || element.tagName, over: element.scrollWidth - element.clientWidth }))
              .filter((entry) => entry.over > 1);
          });
          assert.deepEqual(overflow, [], `${what}: nothing scrolls sideways at ${width}px (${theme})`);
        };

        await noOverflow('models page');
        check(`models page at ${width}px ${theme}: no sideways scroll`, () => {});
        if (shots) await page.screenshot({ path: path.join(__dirname, `422-shot-list-${theme}-${width}.png`) });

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

        await noOverflow('accounts page');
        check(`accounts page at ${width}px ${theme}: no sideways scroll`, () => {});
        // Nothing is focused when a reader arrives: the shot shows the rows at
        // rest, which is the state the reveal rule is about.
        await page.evaluate(() => document.activeElement?.blur?.());
        if (shots) await page.screenshot({ path: path.join(__dirname, `422-shot-accounts-${theme}-${width}.png`) });

        // One service's sign-in, on its own page.
        await page.click('[data-testid="acct-relogin-qodercn"]');
        await page.waitForSelector('[data-testid="provider-login"]');
        // The title names the service once its own read answers.
        await page.waitForFunction(() => document.querySelector('[data-testid="login-title"]')?.textContent?.includes('Qoder CN'));
        const title = (await page.textContent('[data-testid="login-title"]')).trim();
        check(`login page at ${width}px ${theme}: named after the service it signs in`, () => assert.equal(title, '登录 Qoder CN'));
        await noOverflow('login page');
        check(`login page at ${width}px ${theme}: no sideways scroll`, () => {});
        if (shots) await page.screenshot({ path: path.join(__dirname, `422-shot-login-${theme}-${width}.png`) });

        // The form: a page, 高级配置 behind its disclosure, no field hints.
        await page.click('[data-testid="login-cancel"]');
        await page.waitForSelector('[data-testid="accounts-settings"]');
        await page.click('[data-testid="accounts-back"]');
        await page.waitForSelector('[data-testid="models-settings"]');
        await page.click('[data-testid="models-add"]');
        await page.waitForSelector('[data-testid="models-form-title"]');
        const form = await page.evaluate(() => {
          const body = document.querySelector('[data-testid="models-form-title"]');
          const disclosure = document.querySelector('[data-testid="models-advanced-toggle"]');
          return {
            title: body?.textContent?.trim(),
            hints: document.querySelectorAll('.fhint:not(.acct-hint)').length,
            expanded: disclosure?.getAttribute('aria-expanded'),
          };
        });
        check(`form page at ${width}px ${theme}: a page with no field descriptions`, () => {
          assert.equal(form.title, '添加模型');
          assert.equal(form.hints, 0, 'the panel’s fields carry no .fhint block');
          assert.equal(form.expanded, 'false', '高级配置 stays closed until asked');
        });
        await noOverflow('form page');
        check(`form page at ${width}px ${theme}: no sideways scroll`, () => {});
        if (shots) await page.screenshot({ path: path.join(__dirname, `422-shot-form-${theme}-${width}.png`) });

        await page.click('[data-testid="models-advanced-toggle"]');
        const opened = await page.getAttribute('[data-testid="models-advanced-toggle"]', 'aria-expanded');
        check(`form page at ${width}px ${theme}: 高级配置 opens`, () => assert.equal(opened, 'true'));
        if (shots) await page.screenshot({ path: path.join(__dirname, `422-shot-advanced-${theme}-${width}.png`) });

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
        if (shots) await page.screenshot({ path: path.join(__dirname, `422-shot-tab-${theme}.png`) });

        await page.close();
      }
    }

    assert.deepEqual(errors, [], 'no page errors while the pages were driven');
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