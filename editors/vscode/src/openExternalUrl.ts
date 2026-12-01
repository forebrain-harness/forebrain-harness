/**
 * What a webview may hand to the system browser.
 *
 * The webview is this extension's own bundle, but the address it asks to open
 * comes from a gateway answer (an OAuth page, a key console). The door it goes
 * out of is `vscode.env.openExternal`, which opens whatever the OS knows how
 * to open — including `file:` paths inside the machine. So only an absolute
 * `https:` address is let through; everything else is refused with the reason
 * the panel shows nothing about and the host's log records.
 *
 * The length limit is a browser bar's: past it the address is a data carrier,
 * not a page a person reads.
 */
const MAX_URL_LENGTH = 2048;

export function openableExternalUrl(raw: unknown): { url: string } | { reason: 'empty' | 'scheme' | 'length' } {
  const text = typeof raw === 'string' ? raw.trim() : '';
  if (!text) return { reason: 'empty' };
  if (text.length > MAX_URL_LENGTH) return { reason: 'length' };
  let parsed: URL;
  try {
    parsed = new URL(text);
  } catch {
    return { reason: 'scheme' };
  }
  // `URL` lowercases the protocol it parsed, so one comparison covers `HTTPS`.
  if (parsed.protocol !== 'https:') return { reason: 'scheme' };
  return { url: text };
}