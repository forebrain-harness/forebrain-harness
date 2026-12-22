import assert from 'node:assert/strict';
import { test } from 'node:test';

import {
  ERR,
  PROTOCOL_VERSION,
  ToolError,
  internalTimeoutMs,
  parseLine,
  stringify,
  toWireError,
} from './protocol';

test('TestParseRejectsUnknownType', () => {
  assert.throws(() => parseLine('{"type":"mystery"}'), (err: unknown) => {
    assert.ok(err instanceof ToolError);
    assert.equal(err.code, ERR.INVALID_PARAMS);
    return true;
  });
  assert.throws(() => parseLine('not json'), ToolError);
  assert.throws(() => parseLine('[]'), ToolError);
  assert.throws(() => parseLine(''), ToolError);
  // Another protocol version is refused, not guessed at.
  assert.throws(() => parseLine(JSON.stringify({ type: 'hello_ack', protocol: 2, harness: {} })), ToolError);
});

test('parseLine accepts the frames the host relay forwards', () => {
  const ack = parseLine(
    JSON.stringify({
      type: 'hello_ack',
      protocol: PROTOCOL_VERSION,
      harness: { version: '1.0.0', pid: 42, cwd: '/tmp', surface: 'tui' },
    }),
  );
  assert.equal(ack.type, 'hello_ack');
  const req = parseLine(
    JSON.stringify({
      type: 'request',
      id: 'abc',
      session: 's1',
      sessionTitle: 'A task',
      tool: 'snapshot',
      args: { tabId: 3, maxChars: 100 },
      timeoutMs: 15000,
    }),
  );
  assert.equal(req.type, 'request');
  if (req.type === 'request') {
    assert.equal(req.tool, 'snapshot');
    assert.equal(req.args?.tabId, 3);
  }
  assert.equal(parseLine('{"type":"ping"}').type, 'ping');
  assert.equal(parseLine('{"type":"pong"}').type, 'pong');
});

test('stringify writes one compact frame and toWireError keeps the code', () => {
  const line = stringify({ type: 'response', id: 'abc', ok: true, result: { text: 'ok' } });
  assert.equal(line.includes('\n'), false);
  assert.equal(JSON.parse(line).result.text, 'ok');
  const wire = toWireError(new ToolError(ERR.STALE_REF, 'gone', 'snapshot again'));
  assert.deepEqual(wire, { code: ERR.STALE_REF, message: 'gone', hint: 'snapshot again' });
  assert.equal(toWireError(new Error('boom')).code, ERR.INTERNAL);
  assert.equal(toWireError('boom').message, 'boom');
});

test('internalTimeoutMs keeps two seconds for the answer', () => {
  assert.equal(internalTimeoutMs(15000), 13000);
  assert.equal(internalTimeoutMs(45000), 43000);
  assert.equal(internalTimeoutMs(0), 13000);
  assert.equal(internalTimeoutMs(undefined, 20000), 18000);
  assert.equal(internalTimeoutMs(2000), 1000);
});
