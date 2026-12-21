import assert from 'node:assert/strict';
import { test } from 'node:test';

import { ERR, ToolError } from './protocol';
import { RefTable } from './refs';

test('TestRefTableStale', () => {
  const table = new RefTable();
  const pairs = table.assign(0, ['p1', 'p2', 'p3']);
  assert.deepEqual(pairs, [
    ['e1', 'p1'],
    ['e2', 'p2'],
    ['e3', 'p3'],
  ]);
  assert.deepEqual(table.resolve('e2'), { frameId: 0, key: 'p2' });
  // A bracketed ref from a snapshot line resolves the same.
  assert.deepEqual(table.resolve('[e3]'), { frameId: 0, key: 'p3' });
  // Numbering carries on across frames, so a ref is unique per tab.
  assert.deepEqual(table.assign(1, ['q7']), [['e4', 'q7']]);
  assert.deepEqual(table.resolve('e4'), { frameId: 1, key: 'q7' });
  assert.equal(table.size, 4);

  // An unknown ref is STALE_REF with the hint that fixes it.
  assert.throws(() => table.resolve('e99'), (err: unknown) => {
    assert.ok(err instanceof ToolError);
    assert.equal(err.code, ERR.STALE_REF);
    assert.match(err.hint ?? '', /snapshot again/);
    return true;
  });

  // A navigation drops every ref: the old ones never resolve again.
  table.invalidate();
  assert.equal(table.size, 0);
  assert.throws(() => table.resolve('e1'), ToolError);
  // A fresh snapshot starts the numbering over.
  assert.deepEqual(table.assign(0, ['z1']), [['e1', 'z1']]);
});
