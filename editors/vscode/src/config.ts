import * as path from 'node:path';
import { binaryName, vendorTriple } from './platform';

export interface AppServerConfig {
  /** The surface `forebrain.home` names; empty means the core's own default (`~/.forebrain`). */
  readonly home: string;
}

/** The part of a `forebrain` configuration section these settings are read from. */
export interface SettingsSection {
  get<T>(key: string, fallback: T): T | undefined;
}

/**
 * The one setting the window needs: which home the app server keeps. There is
 * no origin and no token — the app server is spawned over stdio and trusted as
 * this window's own child — and no binary setting either: the window runs the
 * vendor copy, full stop. A reader-chosen binary once started a stale core
 * against a newer database, and that failure is why this section reads nothing
 * else; a leftover path in settings stays unread.
 */
export function readAppServerConfig(config: SettingsSection): AppServerConfig {
  return {
    home: (config.get<string>('home', '') ?? '').trim(),
  };
}

/**
 * The binary this window runs: the vendor copy shipped beside the extension for
 * this platform, else the first `forebrain` on PATH (the pre-vendor path, kept
 * for dev shells). The extension's own copy always wins; no setting can put
 * anything ahead of it.
 */
export function binaryCandidates(extensionDir: string, platform: NodeJS.Platform, arch: string, env: NodeJS.ProcessEnv): string[] {
  const candidates: string[] = [];
  const triple = vendorTriple(platform, arch);
  if (extensionDir && triple) candidates.push(path.join(extensionDir, 'vendor', triple, 'bin', binaryName(platform)));
  for (const dir of (env.PATH ?? '').split(path.delimiter).filter(Boolean)) candidates.push(path.join(dir, binaryName(platform)));
  return candidates;
}
