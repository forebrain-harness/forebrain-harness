// The toolbar popup: whether the extension is connected to a forebrain
// process, the unit switch, the block list and this Chrome profile's label.

const SETTINGS_KEY = 'forebrainBrowserSettings';

interface Settings {
  enabled: boolean;
  blockedHosts: string[];
  profileLabel: string;
}

interface Status {
  linked: boolean;
  harness: { version: string; pid: number; cwd: string; surface: string } | null;
  version: string;
  settings: Settings;
}

const $ = <T extends HTMLElement>(id: string): T => document.getElementById(id) as T;

const dot = $<HTMLElement>('dot');
const link = $<HTMLElement>('link');
const version = $<HTMLElement>('version');
const harnessEl = $<HTMLElement>('harness');
const surfaceEl = $<HTMLElement>('surface');
const enabledInput = $<HTMLInputElement>('enabled');
const blockedInput = $<HTMLTextAreaElement>('blocked');
const profileInput = $<HTMLInputElement>('profile');
const saveButton = $<HTMLButtonElement>('save');
const savedEl = $<HTMLElement>('saved');
const howtoButton = $<HTMLButtonElement>('howto');

function normalize(raw: unknown): Settings {
  const value = (raw ?? {}) as Partial<Settings>;
  return {
    enabled: value.enabled !== false,
    blockedHosts: Array.isArray(value.blockedHosts)
      ? value.blockedHosts.map((h) => String(h ?? '').trim()).filter(Boolean)
      : [],
    profileLabel: String(value.profileLabel ?? '').trim() || 'default',
  };
}

function fill(settings: Settings): void {
  enabledInput.checked = settings.enabled;
  blockedInput.value = settings.blockedHosts.join('\n');
  profileInput.value = settings.profileLabel;
}

function renderStatus(status: Status): void {
  dot.classList.toggle('on', !!status.linked);
  link.textContent = status.linked ? '已连接 · connected' : '未连接（等待 forebrain 进程）· not connected';
  version.textContent = status.version;
  if (status.harness) {
    harnessEl.textContent = `pid ${status.harness.pid}${status.harness.version ? ` · v${status.harness.version}` : ''}`;
    surfaceEl.textContent = status.harness.surface || '—';
  } else {
    harnessEl.textContent = '—';
    surfaceEl.textContent = '—';
  }
}

function readForm(): Settings {
  return {
    enabled: enabledInput.checked,
    blockedHosts: blockedInput.value
      .split('\n')
      .map((line) => line.trim().toLowerCase())
      .filter(Boolean),
    profileLabel: profileInput.value.trim() || 'default',
  };
}

async function refresh(): Promise<void> {
  const status = (await chrome.runtime.sendMessage({ type: 'forebrain-browser-status' })) as Status | undefined;
  if (status) {
    renderStatus(status);
    fill(normalize(status.settings));
  } else {
    const stored = await chrome.storage.local.get(SETTINGS_KEY);
    fill(normalize(stored[SETTINGS_KEY]));
  }
}

saveButton.addEventListener('click', () => {
  const settings = readForm();
  void (async () => {
    await chrome.storage.local.set({ [SETTINGS_KEY]: settings });
    // The hello carries the profile label, so a change needs a new port.
    await chrome.runtime.sendMessage({ type: 'forebrain-browser-reconnect' }).catch(() => undefined);
    savedEl.textContent = '已保存 · Saved';
    setTimeout(() => {
      savedEl.textContent = '';
    }, 1800);
  })();
});

howtoButton.addEventListener('click', () => {
  void chrome.runtime.sendMessage({ type: 'forebrain-browser-open-howto' }).catch(() => undefined);
});

void refresh();
setInterval(() => {
  void refresh();
}, 2000);
