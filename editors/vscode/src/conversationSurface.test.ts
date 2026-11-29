import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { CONVERSATION_VIEW_TYPE, conversationUriText, reviewDestination, sessionIdOf } from './conversationSurface';

interface UriLike {
  readonly scheme: string;
  readonly path: string;
}

const parse = (value: string): UriLike => {
  const index = value.indexOf(':');
  return { scheme: value.slice(0, index), path: value.slice(index + 1) };
};

test('a conversation Uri round-trips its session id', () => {
  const opened = conversationUriText('s-42');
  assert.ok(opened.startsWith('forebrain-chat:'));
  assert.equal(sessionIdOf(parse(opened) as unknown as Parameters<typeof sessionIdOf>[0]), 's-42');
});

test('a foreign Uri is not a conversation', () => {
  assert.equal(sessionIdOf(parse('file:/tmp/x') as unknown as Parameters<typeof sessionIdOf>[0]), undefined);
});

test('reviewDelivery routes inline to the chat and separate to its editor tab', () => {
  assert.deepEqual(reviewDestination('inline', 's-9'), { kind: 'inline' });
  const separate = reviewDestination('separate', 's-9');
  assert.equal(separate.kind, 'separate');
  if (separate.kind !== 'separate') return;
  assert.equal(separate.command, 'vscode.openWith');
  assert.equal(separate.args[1], CONVERSATION_VIEW_TYPE);
});

test('the manifest declares the conversation editor, native sessions entry and review setting', () => {
  const root = join(__dirname, '..');
  const manifest = JSON.parse(readFileSync(join(root, 'package.json'), 'utf8'));
  assert.ok((manifest.contributes.customEditors ?? []).some((entry: { viewType: string }) => entry.viewType === CONVERSATION_VIEW_TYPE));
  assert.ok(Array.isArray(manifest.contributes.chatSessions) && manifest.contributes.chatSessions.length > 0);
  assert.ok('forebrain.reviewDelivery' in manifest.contributes.configuration.properties);
  const commands = manifest.contributes.commands.map((entry: { command: string }) => entry.command);
  assert.ok(commands.includes('forebrain.openConversation'));
  assert.ok(commands.includes('forebrain.startReview'));
});
