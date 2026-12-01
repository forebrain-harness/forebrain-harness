import * as path from 'node:path';
import { binaryName, vendorTriple } from './platform';

export interface AppServerConfig {
  /** The `forebrain` binary to run as this window's app server. */
  readonly binaryPath: string;
  /** The surface `forebrain.home` names; empty means the core's own default (`~/.forebrain`). */
  readonly home: string;
}

/** The part of a `forebrain` configuration section these settings are read from. */
export interface SettingsSection {
  get<T>(key: string, fallback: T): T | undefined;
}

/**
 * The two settings the window needs: which binary to run, and which home it
 * keeps. There is no origin and no token — the app server is spawned over stdio
 * and trusted as this window's own child.
 */
export function readAppServerConfig(config: SettingsSection): AppServerConfig {
  return {
    binaryPath: (config.get<string>('binaryPath', '') ?? '').trim(),
    home: (config.get<string>('home', '') ?? '').trim(),
  };
}

/**
 * The binary this window runs: the setting when it names a file, else the
 * vendor copy shipped beside the extension for this platform, else the first
 * `forebrain` on PATH (the pre-vendor path, kept for dev shells).
 */
export function binaryCandidates(binaryPath: string, extensionDir: string, platform: NodeJS.Platform, arch: string, env: NodeJS.ProcessEnv): string[] {
  const candidates: string[] = [];
  if (binaryPath) candidates.push(binaryPath);
  const triple = vendorTriple(platform, arch);
  if (extensionDir && triple) candidates.push(path.join(extensionDir, 'vendor', triple, 'bin', binaryName(platform)));
  for (const dir of (env.PATH ?? '').split(path.delimiter).filter(Boolean)) candidates.push(path.join(dir, binaryName(platform)));
  return candidates;
}