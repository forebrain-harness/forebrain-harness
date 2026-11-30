import test from 'node:test';
import assert from 'node:assert/strict';
import { dirName, sameRoot, workspaceRootOf } from './workspaceRoot';

test('a single folder is the root itself', () => {
  assert.equal(workspaceRootOf({ folders: ['/ws/repo'] }), '/ws/repo');
});

test('multi-root roots at the saved workspace file directory, else the first folder', () => {
  assert.equal(
    workspaceRootOf({ folders: ['/ws/a', '/ws/b'], workspaceFile: '/ws/team.code-workspace' }),
    '/ws',
  );
  assert.equal(workspaceRootOf({ folders: ['/ws/a', '/ws/b'] }), '/ws/a');
});

test('windows separators work when the path uses no forward slash', () => {
  assert.equal(dirName('C:\\work\\team.code-workspace'), 'C:\\work');
  assert.equal(workspaceRootOf({ folders: ['C:\\work\\a', 'C:\\work\\b'], workspaceFile: 'C:\\work\\team.code-workspace' }), 'C:\\work');
});

test('an empty window has no root; roots compare across trailing separators', () => {
  assert.equal(workspaceRootOf({ folders: [] }), undefined);
  assert.ok(sameRoot('/ws/repo/', '/ws/repo'));
  assert.ok(!sameRoot('', '/ws/repo'));
});
