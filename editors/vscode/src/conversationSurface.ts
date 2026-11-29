/** The custom-editor view type conversations open in as an editor tab. */
export const CONVERSATION_VIEW_TYPE = 'forebrain.conversation';
/** The virtual scheme a conversation tab's Uri lives on. */
export const CONVERSATION_SCHEME = 'forebrain-chat';

/**
 * A conversation tab's Uri text. The host turns it into a `vscode.Uri`; the
 * module stays free of the `vscode` import so its tests run outside the host.
 */
export function conversationUriText(sessionId: string): string {
  return `${CONVERSATION_SCHEME}:${encodeURIComponent(sessionId)}`;
}

/** Reads the session back off a tab's Uri; undefined for anything else. */
export function sessionIdOf(uri: { scheme?: string; path?: string }): string | undefined {
  if (!uri || uri.scheme !== CONVERSATION_SCHEME) return undefined;
  try {
    return decodeURIComponent(uri.path ?? '');
  } catch {
    return undefined;
  }
}

export type ReviewDelivery = 'inline' | 'separate';

/**
 * Where a finished review lands. Inline keeps the current chat; separate opens
 * its own editor tab through the conversation custom editor.
 */
export function reviewDestination(
  delivery: ReviewDelivery,
  sessionId: string,
): { kind: 'inline' } | { kind: 'separate'; command: string; args: unknown[] } {
  if (delivery === 'separate') {
    return { kind: 'separate', command: 'vscode.openWith', args: [conversationUriText(sessionId), CONVERSATION_VIEW_TYPE] };
  }
  return { kind: 'inline' };
}
