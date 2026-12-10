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

/**
 * The form two spellings of one path are compared in. A file the host wrote and
 * the URI it handed out decode to the same path, so normalising either decides
 * it — and a Windows path is normalised by Windows rules rather than turned
 * into `C:/…`, whichever host is running the check.
 */
function pathKey(file: string): string {
  return /^(?:[A-Za-z]:[\\/]|\\\\)/.test(file) ? path.win32.normalize(file) : path.posix.normalize(file);
}

/** A file: URL whose third slash would read as a UNC host name to a Windows
 *  decoder (`file:///C:/…`): handed over as `file://C:/…` below. */
const DRIVE_FILE_URL = /^file:\/\/\/(?=[A-Za-z]:[\\/])/;

/** The filesystem path a `file:` URL names, or null when it names none.
 *  A drive-letter URL is Windows on every host, so it decodes by Windows rules
 *  wherever the check runs — otherwise a POSIX host would read `file:///C:/…`
 *  as the POSIX path `/C:/…` and never match the path the host recorded. Every
 *  other URL is decoded by the style `windows` names: a POSIX host's own
 *  `file:///Users/…` is refused by the Windows decoder (its third slash reads
 *  as a UNC host), so the caller says which host's rules apply to that one. */
function decodedFilePath(parsed: URL, windows: boolean): string | null {
  try {
    // `fileURLToPath` refuses one spelling on Windows — `file:///C:/…`, whose
    // third slash a Windows host takes for a UNC host name — so a drive-letter
    // URL is handed over as `file://C:/…`. A remote host decodes to nothing on
    // either side.
    const text = parsed.href;
    const drive = DRIVE_FILE_URL.test(text);
    const asWindows = windows || drive;
    const input = drive ? text.replace(/^file:\/\/\//, 'file://') : text;
    return fileURLToPath(input, { windows: asWindows });
  } catch {
    return null;
  }
}

export function openableExternalUrl(
  raw: unknown,
  allowedFiles: ReadonlySet<string>,
  options: { windows?: boolean } = {},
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
  const file = decodedFilePath(parsed, options.windows ?? process.platform === 'win32');
  if (!file) return { reason: 'scheme' };
  const key = pathKey(file);
  for (const allowed of allowedFiles) {
    if (pathKey(allowed) === key) return { url: text };
  }
  return { reason: 'scheme' };
}