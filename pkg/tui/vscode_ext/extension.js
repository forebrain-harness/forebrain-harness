const vscode = require('vscode');
const fs = require('fs');
const path = require('path');

const EMPTY_SCHEME = 'forebrain-deliverable-empty';
// Built-in git Status enum values (git.untrackedChanges=mixed puts untracked
// entries with status UNTRACKED inside workingTreeChanges).
const GIT_STATUS_UNTRACKED = 7;
const GIT_STATUS_IGNORED = 8;

function real(p) { try { return fs.realpathSync(p); } catch (e) { return p; } }

async function gitAPI() {
  const ext = vscode.extensions.getExtension('vscode.git');
  if (!ext) { return null; }
  const exports = await ext.activate();
  return exports.getAPI(1);
}

function inside(filePath, rootPath) {
  return filePath === rootPath || filePath.startsWith(rootPath + path.sep);
}

function findRepoForFile(api, filePath) {
  const fileReal = real(filePath);
  let matched = null;
  for (const repo of api.repositories) {
    const rr = real(repo.rootUri.fsPath);
    if (!inside(fileReal, rr)) { continue; }
    if (!matched || rr.length > real(matched.rootUri.fsPath).length) { matched = repo; }
  }
  return matched;
}

// git.openChange's getSCMResource compares Uri.toString() verbatim and does
// not resolve untracked resources, so hand it the exact listed URI and open
// untracked files ourselves with vscode.diff against an empty baseline.
function classifyChange(repo, filePath) {
  const fileReal = real(filePath);
  const s = repo.state;
  const scm = [...s.workingTreeChanges, ...s.indexChanges, ...s.mergeChanges]
    .filter(c => c.status !== GIT_STATUS_UNTRACKED && c.status !== GIT_STATUS_IGNORED);
  const untracked = [...s.untrackedChanges, ...s.workingTreeChanges.filter(c => c.status === GIT_STATUS_UNTRACKED)];
  const uHit = untracked.find(c => real(c.uri.fsPath) === fileReal);
  if (uHit) { return { kind: 'untracked', uri: uHit.uri }; }
  const sHit = scm.find(c => real(c.uri.fsPath) === fileReal);
  if (sHit) { return { kind: 'scm', uri: sHit.uri }; }
  return { kind: 'clean' };
}

function activate(context) {
  context.subscriptions.push(vscode.workspace.registerTextDocumentContentProvider(EMPTY_SCHEME, {
    provideTextDocumentContent() { return ''; },
  }));
  context.subscriptions.push(vscode.window.registerUriHandler({
    async handleUri(uri) {
      const q = new URLSearchParams(uri.query);
      const filePath = real(q.get('path') || '');
      if (!filePath) { return; }
      const targetFile = vscode.Uri.file(filePath);
      try {
        const cfg = vscode.workspace.getConfiguration('diffEditor');
        if (cfg.get('hideUnchangedRegions.enabled') === false) {
          await cfg.update('hideUnchangedRegions.enabled', true, vscode.ConfigurationTarget.Global);
        }
        const api = await gitAPI();
        let kind = 'clean';
        let openUri = targetFile;
        if (api) {
          const repo = findRepoForFile(api, filePath);
          if (repo) {
            // Explicit git status: file-watch auto-refresh waits for window
            // focus and can still be running when a turn just finished.
            try { await repo.status(); } catch (e) { /* read current lists */ }
            const m = classifyChange(repo, filePath);
            kind = m.kind;
            if (m.uri) { openUri = m.uri; }
          }
        }
        if (kind === 'scm') {
          await vscode.commands.executeCommand('git.openChange', openUri);
          return;
        }
        if (kind === 'untracked') {
          const baseline = openUri.with({ scheme: EMPTY_SCHEME, query: String(Date.now()) });
          await vscode.commands.executeCommand('vscode.diff', baseline, openUri, path.basename(filePath) + ' (Untracked)');
          return;
        }
        // Clean file, ignored file, or a window that does not hold the repo:
        // a plain editor is the graceful answer, never a silent no-op.
        await vscode.window.showTextDocument(targetFile);
      } catch (e) {
        try { await vscode.window.showTextDocument(targetFile); } catch (_) {
          vscode.window.showWarningMessage('Forebrain: could not open deliverable: ' + e);
        }
      }
    }
  }));
}

module.exports = { activate };
