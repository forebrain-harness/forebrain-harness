import assert from 'node:assert/strict';
import { test } from 'node:test';

import { createTabQueue } from './queue';

const sleep = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms));

test('TestQueueSerializesPerTab', async () => {
  const queue = createTabQueue(4);
  const events: string[] = [];
  const job = (name: string, ms: number) => async () => {
    events.push(`${name}:start`);
    await sleep(ms);
    events.push(`${name}:end`);
    return name;
  };

  // Two calls on the same tab never overlap, and the second waits for the first.
  const results = await Promise.all([
    queue.run(1, job('a', 30)),
    queue.run(1, job('b', 5)),
    queue.run(1, job('c', 5)),
  ]);
  assert.deepEqual(results, ['a', 'b', 'c']);
  assert.deepEqual(events, ['a:start', 'a:end', 'b:start', 'b:end', 'c:start', 'c:end']);

  // A job that throws does not stall the tab's queue.
  await assert.rejects(
    queue.run(1, async () => {
      throw new Error('boom');
    }),
    /boom/,
  );
  assert.equal(await queue.run(1, async () => 'after'), 'after');

  // Different tabs run in parallel, but at most maxTabs of them at a time.
  const tabbed = createTabQueue(2);
  let running = 0;
  let peak = 0;
  const slow = async () => {
    running += 1;
    peak = Math.max(peak, running);
    await sleep(15);
    running -= 1;
    return true;
  };
  await Promise.all([0, 1, 2, 3, 4].map((tab) => tabbed.run(tab, slow)));
  assert.equal(peak, 2);
  assert.equal(tabbed.active, 0);
});
