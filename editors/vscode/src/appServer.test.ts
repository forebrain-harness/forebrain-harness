import test from 'node:test';
import assert from 'node:assert/strict';
import { mkdtemp, rm, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { AppServerError, AppServerLink, childEnv, findForebrainBinary } from './appServer';

const FIXTURE = join(__dirname, '..', 'src', 'testing', 'appServerChild.cjs');

interface LinkOptions {
  readonly candidates?: readonly string[];
  readonly args?: readonly string[];
  readonly env?: NodeJS.ProcessEnv;
}

function linkWith(options: LinkOptions, mode: string): { server: AppServerLink; states: string[]; logs: string[] } {
  const states: string[] = [];
  const logs: string[] = [];
  const server = new AppServerLink(
    options.candidates ?? [process.execPath],
    (line) => logs.push(line),
    options.env ?? process.env,
    options.args ?? [FIXTURE, mode],
  );
  server.onState((state) => states.push(state.kind));
  return { server, states, logs };
}

function link(mode: string): { server: AppServerLink; states: string[]; logs: string[] } {
  return linkWith({}, mode);
}

/** Percentile of a sorted sample, the way Phase 1 recorded spawn->first-RPC. */
function percentile(sorted: number[], q: number): number {
  return sorted[Math.min(sorted.length - 1, Math.max(0, Math.round(q * (sorted.length - 1))))];
}

/** Waits until predicate holds or the deadline passes. */
async function waitFor(predicate: () => boolean, timeoutMs = 6_000): Promise<void> {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    if (predicate()) return;
    await new Promise((resolve) => setTimeout(resolve, 25));
  }
  throw new Error('condition not met in time');
}

test('spawn, first RPC readiness and a REST round-trip', async () => {
  const { server, states } = link('ok');
  await server.start();
  assert.ok(states.includes('ready'), `states ${states.join(',')}`);

  const answer = await server.request<{ status: number }>('http', { method: 'GET', path: '/api/v1/projects' });
  assert.equal(answer.status, 200);
  await server.dispose();
});

test('ws notifications reach subscribers and a ping can be answered', async () => {
  const { server } = link('ok');
  const notes: { method: string; params: any }[] = [];
  server.subscribe((note) => notes.push(note));
  await server.start();

  const opened = await server.request<{ socket: number }>('ws.open', undefined);
  assert.equal(opened.socket, 1);
  await waitFor(() => notes.some((note) => note.method === 'ws.state' && note.params.up === true));

  await server.request('ws.pong', { socket: opened.socket });
  await server.dispose();
});

test('a child that dies rejects in-flight RPCs instead of leaving them hanging', async () => {
  const { server, states } = link('hangup');
  await server.start();
  const outcome = await server
    .request('http', { method: 'GET', path: '/api/v1/x' }, 15_000)
    .catch((err: Error) => err);
  assert.ok(outcome instanceof Error, 'the in-flight call was rejected, not left hanging');
  assert.match((outcome as Error).message, /app server exited \(code 4\)/);
  assert.ok(states.includes('connecting'), 'the link starts a bounded restart');
  await server.dispose();
});

test('a write that lands on a dying child never escapes as an uncaught error', async () => {
  const { server } = link('exit-on-frame');
  await server.start();
  // A frame far larger than the 64 KiB pipe buffer: it cannot flush in one tick,
  // so the child dies with the rest of it still in flight.
  const huge = { method: 'GET', path: '/api/v1/projects', blob: 'a'.repeat(1 << 20) };
  const outcome = await server.request('http', huge, 15_000).catch((err: Error) => err);
  assert.match((outcome as Error).message, /app server exited \(code 4\)/);
  await server.dispose();
});

test('a child that keeps dying leaves the link unavailable, not restarting forever', async () => {
  const { server, logs, states } = link('flap');
  await server.start();
  await waitFor(() => states.includes('unavailable'), 12_000);
  assert.ok(logs.some((line) => line.includes('restarting')), 'the bounded restarts are logged');
  await server.dispose();
});

// Activation cost, recorded for Phase 3: activate -> first RPC is one spawn and
// one JSON-RPC exchange (the AppServerLink start probe). Run with a built
// `forebrain` binary to measure the real thing:
//
//   FOREBRAIN_E2E_BINARY=./build/bin/forebrain npm test
//
// The bound is the link's own start cap (30s), far above Phase 1's measured
// process-level p50 ~40ms / p95 ~61ms / coldest 862ms; this harness adds only
// extension-host scheduling around the same spawn.
test('activate -> first RPC stays inside the documented start cap', { skip: !process.env.FOREBRAIN_E2E_BINARY }, async () => {
  const samples: number[] = [];
  for (let i = 0; i < 10; i++) {
    const { server } = linkWith({ candidates: [process.env.FOREBRAIN_E2E_BINARY!], args: ['app-server'] }, 'ok');
    const startedAt = Date.now();
    await server.start();
    samples.push(Date.now() - startedAt);
    await server.dispose();
  }
  samples.sort((a, b) => a - b);
  console.log(`activate->first RPC ms: p50=${percentile(samples, 0.5)} p95=${percentile(samples, 0.95)} max=${samples.at(-1)}`);
  assert.ok(samples.every((sample) => sample < 30_000), `every activation stayed under the 30s cap: ${samples.join(',')}`);
});

function processAlive(pid: number): boolean {
  try {
    process.kill(pid, 0);
    return true;
  } catch {
    return false;
  }
}

test('dispose ends the child for good: no orphan survives the extension host', async () => {
  const { server } = link('ok');
  await server.start();
  const pid = server.pid;
  assert.ok(pid, 'the child has a pid');
  await server.dispose();
  const deadline = Date.now() + 5_000;
  while (Date.now() < deadline && processAlive(pid)) {
    await new Promise((resolve) => setTimeout(resolve, 25));
  }
  assert.equal(processAlive(pid), false, 'the child is gone after dispose');
});

test('dispose ends the child and rejects anything still pending', async () => {
  const { server } = link('ok');
  await server.start();
  await server.dispose();
  await assert.rejects(server.request('http', { method: 'GET', path: '/api/v1/projects' }), /closed/);
});

async function assertChildCancellation(kind: 'abort' | 'timeout') {
  const { server, logs } = link('hang');
  await server.start();
  let pending: Promise<unknown>;
  if (kind === 'abort') {
    const controller = new AbortController();
    pending = server.request('http', { method: 'POST', path: '/api/chat/sessions/s1/side-questions' }, 15_000, controller.signal);
    await new Promise((resolve) => setTimeout(resolve, 10));
    controller.abort();
  } else {
    pending = server.request('http', { method: 'POST', path: '/api/chat/sessions/s1/side-questions' }, 20);
  }
  const outcome = await pending.catch((err) => err);
  assert.ok(outcome instanceof Error, `${kind} must reject locally`);
  await waitFor(() => logs.some((line) => line.includes('cancel-request:')));
  await server.dispose();
}

test('abort sends $/cancelRequest to the actual app-server child', async () => {
  await assertChildCancellation('abort');
});

test('timeout sends $/cancelRequest instead of only rejecting locally', async () => {
  await assertChildCancellation('timeout');
});

test('findForebrainBinary takes the first candidate that is a plain file', async () => {
  const dir = await mkdtemp(join(tmpdir(), 'forebrain-bin-'));
  try {
    const binary = join(dir, 'forebrain');
    await writeFile(binary, '#!/bin/sh\n');
    // The implementation only stats for a file; a plain file is enough.
    assert.equal(await findForebrainBinary([binary]), binary);
  } finally {
    await rm(dir, { recursive: true, force: true });
  }
});

test('findForebrainBinary returns undefined when no candidate is a file', async () => {
  assert.equal(await findForebrainBinary([join('/', 'nonexistent-dir', 'forebrain')]), undefined);
  assert.equal(await findForebrainBinary([]), undefined);
});

test('findForebrainBinary keeps the order it was handed: vendor, PATH', async () => {
  const dir = await mkdtemp(join(tmpdir(), 'forebrain-bin-'));
  try {
    // Both exist; the first one is the extension's vendor copy, as
    // `binaryCandidates` orders them.
    const vendor = join(dir, 'vendor-forebrain');
    const onPath = join(dir, 'path-forebrain');
    for (const file of [vendor, onPath]) await writeFile(file, '#!/bin/sh\n');
    assert.equal(await findForebrainBinary([vendor, onPath]), vendor);
    // The vendor copy is gone: the PATH candidate is next.
    await rm(vendor);
    assert.equal(await findForebrainBinary([vendor, onPath]), onPath);
  } finally {
    await rm(dir, { recursive: true, force: true });
  }
});

test('a missing binary names the vendor copy and reinstalling, never a setting', async () => {
  const logs: string[] = [];
  const server = new AppServerLink(
    [join(tmpdir(), 'definitely-missing', 'forebrain')],
    (line) => logs.push(line),
    process.env,
    ['app-server'],
  );
  await assert.rejects(server.start(), AppServerError);

  const state = server.currentState;
  assert.ok(state.kind === 'unavailable', `kind ${state.kind}`);
  assert.equal(state.reason, 'no-binary');
  assert.match(state.detail, /vendor copy is missing/);
  // The deleted setting must not come back as advice: a leftover value there
  // once started a stale binary against a newer database.
  assert.doesNotMatch(state.detail, /forebrain\.binaryPath/);
});

test('childEnv leaves the environment alone when the home setting is empty', () => {
  const base = { PATH: '/usr/bin', HOME: '/Users/me' };
  assert.deepEqual(childEnv('', base), base);
  // Not merely absent: the reader's own FOREBRAIN_HOME still means what it
  // means for the CLI.
  assert.equal(childEnv('', { FOREBRAIN_HOME: '/Users/me/.forebrain' }).FOREBRAIN_HOME, '/Users/me/.forebrain');
});

test('childEnv adds FOREBRAIN_HOME when the setting names a home', () => {
  const base = { PATH: '/usr/bin' };
  assert.deepEqual(childEnv('/tmp/fb-home', base), { PATH: '/usr/bin', FOREBRAIN_HOME: '/tmp/fb-home' });
  // The caller's object is untouched.
  assert.deepEqual(base, { PATH: '/usr/bin' });
});

test('the spawned child gets FOREBRAIN_HOME exactly when the setting names one', async () => {
  const home = await mkdtemp(join(tmpdir(), 'fb-home-'));
  try {
    const withHome = linkWith({ env: childEnv(home) }, 'env');
    await withHome.server.start();
    const answer = await withHome.server.request<{ body: string }>('http', { method: 'GET', path: '/api/v1/x' });
    assert.deepEqual(JSON.parse(answer.body), { home });
    await withHome.server.dispose();

    // An empty setting: no FOREBRAIN_HOME of the extension's making, so the
    // child would fall back to the core's own ~/.forebrain.
    const bare = linkWith({ env: childEnv('', { PATH: process.env.PATH ?? '' }) }, 'env');
    await bare.server.start();
    const inherited = await bare.server.request<{ body: string }>('http', { method: 'GET', path: '/api/v1/x' });
    assert.deepEqual(JSON.parse(inherited.body), { home: '' });
    await bare.server.dispose();
  } finally {
    await rm(home, { recursive: true, force: true });
  }
});
