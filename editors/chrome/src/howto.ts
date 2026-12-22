// The how-to page: it speaks one language — the one this browser runs in —
// and shows whether the extension is connected to a forebrain process right
// now. The HTML carries both languages (data-lang="en" / "zh"); this picks one,
// so the page never shows the two side by side.

/** localeOf is the page's language: Chinese for a zh-* browser, English
 * otherwise. */
export function localeOf(language: string | undefined | null): 'zh' | 'en' {
  const value = String(language ?? '')
    .trim()
    .toLowerCase();
  return value === 'zh' || value.startsWith('zh-') || value.startsWith('zh_') ? 'zh' : 'en';
}

const locale = localeOf(navigator.language);
document.documentElement.dataset.locale = locale;
document.documentElement.lang = locale === 'zh' ? 'zh-CN' : 'en';
document.title = locale === 'zh' ? 'Forebrain 浏览器扩展' : 'Forebrain Browser';

interface StatusReply {
  linked?: boolean;
}

const chip = document.getElementById('chip');

async function refresh(): Promise<void> {
  if (!chip) return;
  let linked = false;
  try {
    const reply = (await chrome.runtime.sendMessage({ type: 'forebrain-browser-status' })) as StatusReply | undefined;
    linked = !!reply?.linked;
  } catch {
    // the service worker is asleep or the extension was just reloaded
    linked = false;
  }
  chip.dataset.state = linked ? 'on' : 'waiting';
}

void refresh();
setInterval(() => void refresh(), 2000);
