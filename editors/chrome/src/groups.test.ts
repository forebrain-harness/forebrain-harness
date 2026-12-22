import assert from 'node:assert/strict';
import { test } from 'node:test';

import { RANK, cleanTitle, isTakenOver, nextTitle } from './groups';

test('TestGroupTitleRank', () => {
  // The rank order is default < host < session < task.
  assert.ok(RANK.default < RANK.host);
  assert.ok(RANK.host < RANK.session);
  assert.ok(RANK.session < RANK.task);

  const base = { title: 'Forebrain', rank: RANK.default };
  // A session title outranks the default title.
  assert.deepEqual(nextTitle(base, { sessionTitle: 'Fix the login bug' }), {
    title: 'Fix the login bug',
    rank: RANK.session,
  });
  // A task title outranks the session title.
  assert.deepEqual(nextTitle({ title: 'Fix the login bug', rank: RANK.session }, { task: 'Checkout' }), {
    title: 'Checkout',
    rank: RANK.task,
  });
  // A weaker source never replaces a stronger one.
  assert.equal(nextTitle({ title: 'Checkout', rank: RANK.task }, { sessionTitle: 'Fix the login bug' }), null);
  assert.equal(nextTitle({ title: 'Fix the login bug', rank: RANK.session }, { host: 'example.com' }), null);
  // Same rank, same title: nothing to do. Same rank, other title: it wins.
  assert.equal(nextTitle({ title: 'Checkout', rank: RANK.task }, { task: 'Checkout' }), null);
  assert.deepEqual(nextTitle({ title: 'Checkout', rank: RANK.task }, { task: 'Sign in' }), {
    title: 'Sign in',
    rank: RANK.task,
  });
  // A host is a weak title: it only replaces the default.
  assert.deepEqual(nextTitle(base, { host: 'example.com' }), { title: 'example.com', rank: RANK.host });
  // Long titles are cut to 18 characters with an ellipsis.
  assert.equal(cleanTitle('  a very long task title that keeps going  '), 'a very long task…');
  assert.equal(cleanTitle('  spaced   out  '), 'spaced out');
  assert.equal(cleanTitle(''), '');
});

test('TestTakeoverByRename', () => {
  const meta = {
    title: 'Checkout',
    rank: RANK.task,
    session: 's1',
    color: 'blue',
    created: 1,
    lastUsed: 2,
    kept: false,
  };
  // The live title still matches: the group is ours.
  assert.equal(isTakenOver('Checkout', meta), false);
  // The user renamed it: it is theirs now, and it is never closed.
  assert.equal(isTakenOver('My stuff', meta), true);
  assert.equal(isTakenOver('', meta), true);
  assert.equal(isTakenOver(undefined, meta), true);
  // No record: nothing to take over.
  assert.equal(isTakenOver('anything', undefined), false);
});
