import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { join } from 'node:path';

import { SETTINGS_SCHEME, SETTINGS_VIEW_TYPE, settingsCountOf, settingsPageOf, settingsUriText } from './settingsSurface';

const root = join(__dirname, '..');
const manifest = JSON.parse(readFileSync(join(root, 'package.json'), 'utf8'));

test('the settings tab declares the view type and scheme the editor opens it with', () => {
  assert.equal(SETTINGS_VIEW_TYPE, 'forebrain.settings');
  assert.equal(SETTINGS_SCHEME, 'forebrain-settings');
  const editors = (manifest.contributes.customEditors ?? []) as { viewType: string; selector: { filenamePattern: string }[] }[];
  const declared = editors.find((editor) => editor.viewType === SETTINGS_VIEW_TYPE);
  assert.ok(declared, 'the manifest declares the settings custom editor');
  assert.equal(declared.selector[0].filenamePattern, `${SETTINGS_SCHEME}:*`, 'its selector matches the scheme it opens on');
});

test('a settings Uri round-trips its page, and anything else is the models list', () => {
  for (const page of ['models', 'accounts', 'memory'] as const) {
    assert.equal(settingsUriText(page), `${SETTINGS_SCHEME}:${page}`);
    assert.equal(settingsPageOf({ scheme: SETTINGS_SCHEME, path: page }), page);
  }
  assert.equal(settingsPageOf({ scheme: SETTINGS_SCHEME, path: 'nonsense' }), 'models');
  assert.equal(settingsPageOf({ scheme: 'forebrain-chat', path: 'accounts' }), 'models', 'a conversation tab is not a settings page');
  assert.equal(settingsPageOf(undefined), 'models');
});

test('the count is the manifest’s own, so a setting another plan adds is counted', () => {
  const properties = manifest.contributes.configuration.properties as Record<string, unknown>;
  assert.equal(settingsCountOf(manifest), Object.keys(properties).length);
  assert.ok(settingsCountOf(manifest) >= 9, 'every contributed setting is counted');
  assert.equal(settingsCountOf({}), 0);
});