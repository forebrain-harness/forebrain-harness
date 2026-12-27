/**
 * The panel's settings pages as an editor tab (plan 422): the same models page
 * the sidebar draws, in the editor area where a rail and full-width rows fit.
 *
 * The module stays free of the `vscode` import so its tests run outside the
 * host — the same split `conversationSurface.ts` uses for conversation tabs.
 */

/** The custom-editor view type the settings pages open in. */
export const SETTINGS_VIEW_TYPE = 'forebrain.settings';

/** The virtual scheme a settings tab's Uri lives on. */
export const SETTINGS_SCHEME = 'forebrain-settings';

/** The pages this tab draws. 「订阅账号」 is reached from the models page,
 *  never from the tree, so it is a page and not a category (owner 2026-12-01);
 *  「记忆管理」 is the memory library the composer's entry opens (plan 588). */
export type SettingsPage = 'models' | 'accounts' | 'memory';

/** A settings tab's Uri text; the host turns it into a `vscode.Uri`. */
export function settingsUriText(page: SettingsPage): string {
  return `${SETTINGS_SCHEME}:${page}`;
}

/** Reads the page back off a tab's Uri. A tab of this view type always names
 *  one of the pages; anything else is the list. */
export function settingsPageOf(uri: { scheme?: string; path?: string } | undefined): SettingsPage {
  if (!uri || uri.scheme !== SETTINGS_SCHEME) return 'models';
  return uri.path === 'accounts' || uri.path === 'memory' ? uri.path : 'models';
}

/**
 * How many settings this extension contributes, for the tree's 「扩展设置（N）」
 * (owner 2026-12-01): the native settings editor's own count, read from the
 * manifest so a setting another plan adds is counted without touching this
 * page.
 */
export function settingsCountOf(manifest: {
  contributes?: { configuration?: { properties?: Record<string, unknown> } };
}): number {
  return Object.keys(manifest.contributes?.configuration?.properties ?? {}).length;
}