// Plan 410 spike: a minimal native Chat participant.
//
// EXPERIMENTAL, not the real integration. It starts no Forebrain turn, injects
// no file/selection context and writes nothing to a session; it only echoes the
// prompt so the `ChatResponseStream` shape can be measured in a real Chat view.
// To turn it off, remove the `chatParticipants` contribution from package.json
// and the `registerChatParticipant(context)` call in extension.ts.
import * as vscode from 'vscode';

/** The id declared in `contributes.chatParticipants`; the two must match. */
export const CHAT_PARTICIPANT_ID = 'forebrain.chat';

export function registerChatParticipant(context: vscode.ExtensionContext): void {
  const participant = vscode.chat.createChatParticipant(CHAT_PARTICIPANT_ID, (request, _context, stream, _token) => {
    stream.progress('Forebrain is thinking…');
    stream.markdown(`**Forebrain** (spike) — you said: ${request.prompt}`);
    return { metadata: { prompt: request.prompt } };
  });
  context.subscriptions.push(participant);
}
