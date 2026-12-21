import assert from 'node:assert/strict';
import { test } from 'node:test';

import { keysToEvents, parseKeys } from './keys';

test('TestKeyMap', () => {
  // Enter carries its carriage return and goes down as a keyDown.
  const enter = keysToEvents('Enter');
  assert.equal(enter.length, 2);
  assert.equal(enter[0].type, 'keyDown');
  assert.equal(enter[0].key, 'Enter');
  assert.equal(enter[0].code, 'Enter');
  assert.equal(enter[0].text, '\r');
  assert.equal(enter[0].windowsVirtualKeyCode, 13);
  assert.equal(enter[1].type, 'keyUp');

  // Tab produces no text: rawKeyDown.
  const tab = keysToEvents('Tab');
  assert.equal(tab[0].type, 'rawKeyDown');
  assert.equal(tab[0].text, undefined);
  assert.equal(tab[0].windowsVirtualKeyCode, 9);

  // "Tab Tab Enter" is three combos, in order.
  assert.deepEqual(
    parseKeys('Tab Tab Enter').map((k) => k.key),
    ['Tab', 'Tab', 'Enter'],
  );

  // cmd+a is selectAll on macOS plus the modifier bit.
  const selectAll = keysToEvents('cmd+a');
  assert.equal(selectAll[0].modifiers, 4);
  assert.equal(selectAll[0].key, 'a');
  assert.equal(selectAll[0].code, 'KeyA');
  assert.equal(selectAll[0].text, undefined);
  assert.deepEqual(selectAll[0].commands, ['selectAll']);

  // Undo and paste get their commands too.
  assert.deepEqual(keysToEvents('cmd+z')[0].commands, ['undo']);
  assert.deepEqual(keysToEvents('cmd+v')[0].commands, ['paste']);
  // shift+a stays a key event with the shift bit and no editing command.
  assert.equal(keysToEvents('shift+a')[0].commands, undefined);
  assert.equal(keysToEvents('shift+a')[0].modifiers, 8);
  // A bare letter types itself.
  assert.equal(keysToEvents('x')[0].text, 'x');
  // Spaces and arrows are named keys.
  assert.equal(keysToEvents('Space')[0].text, ' ');
  assert.equal(keysToEvents('ArrowDown')[0].windowsVirtualKeyCode, 40);
  // Function keys.
  assert.equal(keysToEvents('F5')[0].windowsVirtualKeyCode, 116);

  assert.throws(() => parseKeys('hyper+a'), /Unknown modifier/);
  assert.throws(() => parseKeys('Nope'), /Unknown key/);
  assert.throws(() => parseKeys('  '), /keys is empty/);
});
