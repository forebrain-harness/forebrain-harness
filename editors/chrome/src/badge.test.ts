import assert from 'node:assert/strict';
import { test } from 'node:test';

import { badgeState, badgeView, render, setAttention, setBadgeApi, setLinkState } from './badge';

test('TestBadgeStates', () => {
  // Not connected: OFF, grey.
  assert.deepEqual(badgeView({ linked: false, attention: false }), {
    text: 'OFF',
    color: '#9ca3af',
    title: 'Forebrain Browser: not connected to a forebrain process yet. Click for setup steps',
  });
  // Connected: ON, green.
  const on = badgeView({ linked: true, attention: false });
  assert.equal(on.text, 'ON');
  assert.equal(on.color, '#16a34a');
  // Waiting for the user wins over ON, and never over OFF.
  const waiting = badgeView({ linked: true, attention: true });
  assert.equal(waiting.text, '登录');
  assert.equal(waiting.color, '#f59e0b');
  assert.match(waiting.title, /waiting for you/);
  assert.equal(badgeView({ linked: false, attention: true }).text, 'OFF');

  // The two states survive each other: a reconnect does not wipe the 登录 hint.
  const seen: Array<{ text: string; color: string }> = [];
  setBadgeApi({
    setBadgeText: (d) => seen.push({ text: d.text, color: seen.length ? seen[seen.length - 1].color : '' }),
    setBadgeBackgroundColor: (d) => {
      if (seen.length) seen[seen.length - 1].color = d.color;
    },
    setTitle: () => undefined,
  });
  setLinkState(true);
  setAttention(true);
  setLinkState(true);
  assert.deepEqual(badgeState(), { linked: true, attention: true });
  assert.equal(seen[seen.length - 1].text, '登录');
  assert.equal(seen[seen.length - 1].color, '#f59e0b');
  // Losing the link goes back to OFF even while the attention flag is still set.
  setLinkState(false);
  assert.equal(badgeState().attention, true);
  assert.equal(render().text, 'OFF');
  setAttention(false);
  setBadgeApi(null);
});
