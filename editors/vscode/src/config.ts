import * as vscode from 'vscode';

export interface AppServerConfig {
  /** The `forebrain` binary to run as this window's app server. */
  readonly binaryPath: string;
}

/**
 * The one setting the window needs: which binary to run. There is no origin and
 * no token — the app server is spawned over stdio and trusted as this window's
 * own child.
 */
export function readAppServerConfig(config: vscode.WorkspaceConfiguration = vscode.workspace.getConfiguration('forebrain')): AppServerConfig {
  return { binaryPath: (config.get<string>('binaryPath', '') ?? '').trim() };
}
