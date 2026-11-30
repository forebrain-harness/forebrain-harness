import test from 'node:test';
import assert from 'node:assert/strict';
import { Approvals, type ApprovalDeps } from './approvals';
import { EMPTY_SESSION_STATE, type PendingApproval, type SessionState } from './sessionState';

// The native notification path: one warning with Approve/Deny/Open panel, the
// 4s pending-list reconcile, and the REST decision. All of it driven through a
// fake host UI, so a broken notification or reconcile fails here.

interface NotifyCall {
  readonly kind: 'warning' | 'information' | 'error';
  readonly message: string;
  readonly items: readonly string[];
}

interface PickCall {
  readonly items: readonly { label: string }[];
  readonly placeHolder: string;
}

interface Harness {
  readonly approvals: Approvals;
  readonly calls: NotifyCall[];
  readonly posted: { path: string; body: unknown }[];
  readonly getPaths: string[];
  readonly picks: PickCall[];
  readonly reconciledIds: string[][];
  readonly logs: string[];
  readonly focused: () => number;
}

interface HarnessOptions {
  /** The item the notification "picks"; undefined dismisses it. */
  readonly choice?: string;
  /** The label the QuickPick "picks"; undefined dismisses it. */
  readonly pickChoice?: string;
  readonly notificationsEnabled?: () => boolean;
  readonly getAnswer?: (path: string) => Promise<unknown>;
  readonly postAnswer?: (path: string, body: unknown) => Promise<unknown>;
}

function pending(actionId: string, toolName: string): PendingApproval {
  return {
    actionId,
    runId: 'run-1',
    kind: toolName ? 'permission' : 'user_input',
    toolName,
    agent: 'primary',
    permissionInput: 'rm -rf /tmp/x',
  };
}

function state(pendingList: readonly PendingApproval[]): SessionState {
  return { ...EMPTY_SESSION_STATE, pending: pendingList };
}

/** One macrotask: the `void announce(...)` chain has settled by then. */
const flush = (): Promise<void> => new Promise((resolve) => setTimeout(resolve, 0));

function makeHarness(options: HarnessOptions = {}): Harness {
  const calls: NotifyCall[] = [];
  const posted: { path: string; body: unknown }[] = [];
  const getPaths: string[] = [];
  const picks: PickCall[] = [];
  const reconciledIds: string[][] = [];
  const logs: string[] = [];
  let focused = 0;
  const getAnswer = options.getAnswer ?? (async () => []);
  const postAnswer = options.postAnswer ?? (async () => ({}));

  const deps: ApprovalDeps = {
    http: () => ({
      getJson: async <T,>(path: string): Promise<T> => {
        getPaths.push(path);
        return (await getAnswer(path)) as T;
      },
      postJson: async <T,>(path: string, body: unknown): Promise<T> => {
        posted.push({ path, body });
        return (await postAnswer(path, body)) as T;
      },
    }),
    boundSession: () => 'session-1',
    notificationsEnabled: options.notificationsEnabled ?? (() => true),
    focusPanel: () => {
      focused++;
    },
    reconciled: (ids) => {
      reconciledIds.push([...ids]);
    },
    log: (line) => {
      logs.push(line);
    },
    l10n: { t: (source) => source },
    notify: {
      warning: async (message, ...items) => {
        calls.push({ kind: 'warning', message, items });
        return options.choice;
      },
      information: async (message, ...items) => {
        calls.push({ kind: 'information', message, items });
        return options.choice;
      },
      error: async (message) => {
        calls.push({ kind: 'error', message, items: [] });
      },
    },
    pick: async (items, placeHolder) => {
      picks.push({ items, placeHolder });
      return options.pickChoice;
    },
  };

  return { approvals: new Approvals(deps), calls, posted, getPaths, picks, reconciledIds, logs, focused: () => focused };
}

test('a new pending approval warns with Approve, Deny and Open panel while the panel is hidden', async () => {
  const h = makeHarness();
  h.approvals.onState(state([]), state([pending('a1', 'Bash')]), false);
  await flush();

  assert.equal(h.calls.length, 1);
  assert.equal(h.calls[0].kind, 'warning');
  assert.match(h.calls[0].message, /Forebrain: allow Bash\?/);
  assert.deepEqual(h.calls[0].items, ['Approve', 'Deny', 'Open panel']);
  h.approvals.dispose();
});

test('a pending approval with no tool name is information and only offers Open panel', async () => {
  const h = makeHarness();
  h.approvals.onState(state([]), state([pending('a2', '')]), false);
  await flush();

  assert.equal(h.calls.length, 1);
  assert.equal(h.calls[0].kind, 'information');
  assert.deepEqual(h.calls[0].items, ['Open panel']);
  h.approvals.dispose();
});

test('a visible panel is not notified: the card is already in front of the user', async () => {
  const h = makeHarness();
  h.approvals.onState(state([]), state([pending('a3', 'Bash')]), true);
  await flush();

  assert.deepEqual(h.calls, []);
  h.approvals.dispose();
});

test('notifications turned off are not notified', async () => {
  const h = makeHarness({ notificationsEnabled: () => false });
  h.approvals.onState(state([]), state([pending('a4', 'Bash')]), false);
  await flush();

  assert.deepEqual(h.calls, []);
  h.approvals.dispose();
});

test('an id already pending is not announced a second time', async () => {
  const h = makeHarness();
  h.approvals.onState(state([pending('a5', 'Bash')]), state([pending('a5', 'Bash')]), false);
  await flush();

  assert.deepEqual(h.calls, []);
  h.approvals.dispose();
});

test('Open panel focuses the panel and decides nothing', async () => {
  const h = makeHarness({ choice: 'Open panel' });
  h.approvals.onState(state([]), state([pending('a6', 'Bash')]), false);
  await flush();

  assert.equal(h.focused(), 1);
  assert.deepEqual(h.posted, []);
  h.approvals.dispose();
});

test('Deny posts the deny decision to the action\'s REST path', async () => {
  const h = makeHarness({ choice: 'Deny' });
  h.approvals.onState(state([]), state([pending('a7', 'Bash')]), false);
  await flush();

  assert.deepEqual(h.posted, [{ path: '/api/actions/a7/deny', body: { decision: 'deny' } }]);
  h.approvals.dispose();
});

test('Approve posts the accept decision to the action\'s REST path', async () => {
  const h = makeHarness({ choice: 'Approve' });
  h.approvals.onState(state([]), state([pending('a8', 'Bash')]), false);
  await flush();

  assert.deepEqual(h.posted, [{ path: '/api/actions/a8/approve', body: { decision: 'accept' } }]);
  h.approvals.dispose();
});

test('a decision the app server refuses is reported, not thrown', async () => {
  const h = makeHarness({
    choice: 'Deny',
    postAnswer: async () => {
      throw new Error('nope');
    },
  });
  h.approvals.onState(state([]), state([pending('a9', 'Bash')]), false);
  await flush();

  assert.equal(h.calls.at(-1)?.kind, 'error');
  assert.match(h.calls.at(-1)?.message ?? '', /could not deny that action/);
  h.approvals.dispose();
});

test('reconcile asks the app server for the session\'s pending ids and hands them over', async (t) => {
  const clock = t.mock.timers;
  clock.enable({ apis: ['setInterval'] });
  const h = makeHarness({ getAnswer: async () => [{ id: 'a1' }, { id: 'a2' }] });

  h.approvals.onState(state([]), state([pending('a1', 'Bash')]), true);
  clock.tick(4_000);
  await new Promise((resolve) => setImmediate(resolve));

  assert.deepEqual(h.getPaths, ['/api/actions?status=pending&session_id=session-1&limit=50']);
  assert.deepEqual(h.reconciledIds, [['a1', 'a2']]);
  h.approvals.dispose();
});

test('a reconcile the app server cannot answer logs and leaves the list alone', async (t) => {
  const clock = t.mock.timers;
  clock.enable({ apis: ['setInterval'] });
  const h = makeHarness({
    getAnswer: async () => {
      throw new Error('boom');
    },
  });

  h.approvals.onState(state([]), state([pending('a1', 'Bash')]), true);
  clock.tick(4_000);
  await new Promise((resolve) => setImmediate(resolve));

  assert.deepEqual(h.reconciledIds, []);
  assert.ok(h.logs.some((line) => line.includes('reconcile failed: boom')), h.logs.join('\n'));
  h.approvals.dispose();
});

test('dispose keeps a later fold from scheduling the reconcile timer', async (t) => {
  const clock = t.mock.timers;
  clock.enable({ apis: ['setInterval'] });
  const h = makeHarness();

  h.approvals.dispose();
  h.approvals.onState(state([]), state([pending('a1', 'Bash')]), true);
  clock.tick(4_000);
  await new Promise((resolve) => setImmediate(resolve));

  assert.deepEqual(h.getPaths, []);
  assert.deepEqual(h.reconciledIds, []);
});
