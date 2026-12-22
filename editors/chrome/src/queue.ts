// One queue per tab, at most four tabs acting at once: two tool calls on the
// same tab never overlap (a click and a snapshot would race each other), while
// different tabs work in parallel.

export interface TabQueue {
  /** run queues fn behind everything already queued for this tab. */
  run<T>(tabId: number, fn: () => Promise<T>): Promise<T>;
  /** idle is how many tabs currently hold a slot (for tests and diagnostics). */
  readonly active: number;
}

/** createTabQueue builds a queue. Each tab's jobs run one after another; at
 * most maxTabs tabs hold a slot at the same time. A job never queues another
 * job on the same tab (tools call helpers directly), so this cannot deadlock. */
export function createTabQueue(maxTabs = 4): TabQueue {
  const tails = new Map<number, Promise<void>>();
  let active = 0;
  const waiters: Array<() => void> = [];

  function release(): void {
    active -= 1;
    const next = waiters.shift();
    if (next) next();
  }

  function acquire(): Promise<void> {
    if (active < maxTabs) {
      active += 1;
      return Promise.resolve();
    }
    return new Promise<void>((resolve) => {
      waiters.push(() => {
        active += 1;
        resolve();
      });
    });
  }

  return {
    get active() {
      return active;
    },
    run<T>(tabId: number, fn: () => Promise<T>): Promise<T> {
      const prev = tails.get(tabId) ?? Promise.resolve();
      const run = prev.then(async () => {
        await acquire();
        try {
          return await fn();
        } finally {
          release();
        }
      });
      const settled = run.then(
        () => undefined,
        () => undefined,
      );
      tails.set(tabId, settled);
      // Drop a tab's tail once it is the last thing queued for it, so the map
      // does not grow with every tab the user ever opened.
      void settled.then(() => {
        if (tails.get(tabId) === settled) tails.delete(tabId);
      });
      return run;
    },
  };
}

/** The extension's one queue. */
export const tabQueue = createTabQueue(4);
