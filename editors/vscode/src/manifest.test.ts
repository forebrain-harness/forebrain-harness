import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync, existsSync } from 'node:fs';
import { join } from 'node:path';

// The declared containers and views, typed so the assertions below stay checked.
type ViewContainer = { id: string; title: string; icon: string; when?: string };
type View = { id: string; type?: string; when?: string };

const root = join(__dirname, '..');
const manifest = JSON.parse(readFileSync(join(root, 'package.json'), 'utf8'));
const containers: Record<string, ViewContainer[]> = manifest.contributes.viewsContainers ?? {};
const views: Record<string, View[]> = manifest.contributes.views ?? {};
const VALID = ['activitybar', 'panel', 'secondarySidebar'];

test('view containers use only valid VS Code contribution points', () => {
  for (const key of Object.keys(containers)) assert.ok(VALID.includes(key), `invalid viewsContainers key: ${key}`);
});

test('the chat container is declared for both the secondary sidebar and the activity-bar fallback', () => {
  const secondary = (containers.secondarySidebar ?? []).find((c) => c.id === 'forebrain-sidebar-secondary');
  assert.ok(secondary, 'the chat container lives in secondarySidebar');
  assert.equal(secondary.when, '!forebrain.doesNotSupportSecondarySidebar');
  const fallback = (containers.activitybar ?? []).find((c) => c.id === 'forebrain-sidebar');
  assert.ok(fallback, 'the activity-bar fallback exists for VS Code below 1.106');
  assert.equal(fallback.when, 'forebrain.doesNotSupportSecondarySidebar');
  for (const entry of [secondary, fallback]) {
    assert.equal(entry.icon, 'assets/forebrain.svg');
    assert.ok(existsSync(join(root, entry.icon)), 'declared icon must exist');
  }
});

test('every views key references a declared container', () => {
  const ids = Object.values(containers).flat().map((c) => c.id);
  for (const key of Object.keys(views)) assert.ok(ids.includes(key), `views key ${key} has no container`);
});

test('the alignment contract is three webview views, one app shown by capability plus Sessions', () => {
  const all = Object.values(views).flat();
  const webviews = all.filter((v) => v.type === 'webview');
  assert.equal(webviews.length, 3, 'exactly three webview views');
  const ids = webviews.map((v) => v.id).sort();
  assert.deepEqual(ids, ['forebrain.chatSecondary', 'forebrain.chatSidebar', 'forebrain.sessionsList']);
  const byId = Object.fromEntries(webviews.map((v) => [v.id, v]));
  assert.equal(byId['forebrain.chatSidebar'].when, 'forebrain.doesNotSupportSecondarySidebar');
  assert.equal(byId['forebrain.chatSecondary'].when, '!forebrain.doesNotSupportSecondarySidebar');
  assert.equal(byId['forebrain.sessionsList'].when, 'forebrain.sessionsListEnabled');
});

test('the extension activates on startup and declares the untrusted-workspace capability', () => {
  assert.ok(manifest.activationEvents.includes('onStartupFinished'), 'onStartupFinished activates the host');
  const cap = manifest.capabilities?.untrustedWorkspaces;
  assert.ok(cap, 'untrustedWorkspaces capability is declared');
  assert.equal(cap.supported, false, 'the extension stays off until the folder is trusted');
});

test('no gateway or binary-path command, setting or menu entry survives', () => {
  const commands = (manifest.contributes.commands ?? []).map((c: { command: string }) => c.command);
  for (const gone of ['forebrain.enterGatewayToken', 'forebrain.openWebUiInBrowser', 'forebrain.reconnect']) {
    assert.ok(!commands.includes(gone), `${gone} is removed`);
  }
  assert.ok(commands.includes('forebrain.openPanel'), 'openPanel stays');

  const properties = manifest.contributes.configuration.properties as Record<string, unknown>;
  // The binary path is gone for good: the window runs the vendor copy, and a
  // leftover user value once started a stale binary against a newer database.
  for (const gone of ['forebrain.gatewayUrl', 'forebrain.autoStartGateway', 'forebrain.binaryPath']) {
    assert.ok(!(gone in properties), `${gone} is removed`);
  }
  for (const key of Object.keys(properties)) {
    assert.match(key, /^forebrain\./);
  }

  const menuCommands = JSON.stringify(manifest.contributes.menus ?? {});
  for (const gone of ['openWebUiInBrowser', 'enterGatewayToken', 'reconnect']) {
    assert.ok(!menuCommands.includes(gone), `no menu entry names ${gone}`);
  }
});

test('the plugin settings, new-chat keybinding and add-to-thread menus are declared', () => {
  const properties = manifest.contributes.configuration.properties as Record<string, unknown>;
  for (const key of [
    'forebrain.home',
    'forebrain.selectionTarget',
    'forebrain.includeDiagnostics',
    'forebrain.approvalNotifications',
    'forebrain.followUpQueueMode',
    'forebrain.composerEnterBehavior',
    'forebrain.openOnStartup',
    'forebrain.localeOverride',
  ]) {
    assert.ok(key in properties, `${key} is declared`);
  }

  const commands = (manifest.contributes.commands ?? []).map((c: { command: string }) => c.command);
  assert.ok(commands.includes('forebrain.newChat'), 'ctrl+n needs its command');
  assert.ok(commands.includes('forebrain.addToThreadSelection'), 'selection naming is add-to-thread');
  assert.ok(commands.includes('forebrain.addFileToThread'), 'file naming is add-to-thread');

  const keys = JSON.stringify(manifest.contributes.keybindings ?? []);
  assert.ok(keys.includes('forebrain.newChat') && keys.includes('ctrl+n'), 'new chat binds ctrl+n');

  const menus = JSON.stringify(manifest.contributes.menus ?? {});
  for (const menu of ['editor/title', 'webview/context']) {
    assert.ok(menus.includes(menu), `${menu} menu exists`);
    assert.ok(menus.includes('addToThread') || menus.includes('addFileToThread'), `${menu} carries an add-to-thread entry`);
  }
});

test('the home setting is machine-wide and empty by default', () => {
  // Empty means `~/.forebrain`: the one home a locally installed forebrain
  // also keeps. `application` scope keeps a window from picking another.
  const home = (manifest.contributes.configuration.properties as Record<string, { type?: string; default?: unknown; scope?: string; description?: string }>)['forebrain.home'];
  assert.ok(home, 'forebrain.home is declared');
  assert.equal(home.type, 'string');
  assert.equal(home.default, '');
  assert.equal(home.scope, 'application');
  assert.equal(home.description, '%config.home%');
});

test('the retired checklist tree and dev loading command are gone', () => {
  const all = Object.values(views).flat().map((v) => v.id);
  assert.ok(!all.includes('forebrain.checklist'), 'the independent checklist tree is removed');
  assert.ok(!manifest.contributes.viewsWelcome, 'no checklist welcome view remains');
  const commands = (manifest.contributes.commands ?? []).map((c: { command: string }) => c.command);
  assert.ok(!commands.includes('forebrain.devOpenWebview'), 'the dev loading command is removed');
  assert.ok(!manifest.contributes.configuration.properties['forebrain.relayLogRequests'], 'the relay log setting is removed');
});