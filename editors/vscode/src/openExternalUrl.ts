/**
 * What a webview may hand to the system browser.
 *
 * The webview is this extension's own bundle, but the address it asks to open
 * comes from a gateway answer (an OAuth page, a key console). The door it goes
 * out of is `vscode.env.openExternal`, which opens whatever the OS knows how
 * to open — including `file:` paths inside the machine. So an absolute `https:`
 * address is let through, and a `file:` address only when it names a file this
 * host wrote itself for the panel to look at: the tool images under its own
 * storage (`allowedFiles` is that set, and it is the only source — never "any
 * file:", never "anything under a temp directory"). Everything else is refused
 * with the reason the panel shows nothing about and the host's log records.
 *
 * The length limit is a browser bar's: past it the address is a data carrier,
 * not a page a person reads.
 */
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const MAX_URL_LENGTH = 2048;

/** A path on a Windows drive, or a UNC share: compared the way Windows does. */
const WINDOWS_PATH = /^(?:[A-Za-z]:[\\/]|\\\\)/;

/**
 * The form two spellings of one path are compared in. A file the host wrote and
 * the URI it handed out decode to the same path, so normalising either decides
 * it — and a Windows path (which a POSIX host decodes from `file:///C:/…`) is
 * normalised by Windows rules rather than turned into `C:/…`.
 */
function pathKey(file: string): string {
  return WINDOWS_PATH.test(file) ? path.win32.normalize(file) : path.posix.normalize(file);
}

/** The filesystem path a `file:` URL names, or null when it names none. */
function decodedFilePath(parsed: URL): string | null {
  try {
    const file = fileURLToPath(parsed);
    // Decoding a drive-letter URL on a POSIX host keeps the URL's leading
    // slash (`file:///C:/x` → `/C:/x`); dropping it lets one set serve both.
    return /^\/[A-Za-z]:[\\/]/.test(file) ? file.slice(1) : file;
  } catch {
    return null;
  }
}

export function openableExternalUrl(
  raw: unknown,
  allowedFiles: ReadonlySet<string>,
): { url: string } | { reason: 'empty' | 'scheme' | 'length' } {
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
  if (parsed.protocol === 'https:') return { url: text };
  if (parsed.protocol !== 'file:') return { reason: 'scheme' };
  const file = decodedFilePath(parsed);
  if (!file) return { reason: 'scheme' };
  const key = pathKey(file);
  for (const allowed of allowedFiles) {
    if (pathKey(allowed) === key) return { url: text };
  }
  return { reason: 'scheme' };
}