// Agent tab groups (and the handover map beside them).
//
// One named, coloured Chrome tab group per conversation ("session"), inside
// the user's own window. The agent works in background tabs of that group and
// leaves the tab the user is looking at alone. Groups end three ways: the
// conversation calls `done`, the user takes the group over (renames it — then
// it is never ours again, and we never close it), or the idle reaper closes a
// group nothing has touched for half an hour.
//
// Every chrome.* call goes through one injectable api object so the decisions
// themselves can be tested without a browser.

export const STORAGE_KEY = 'forebrainBrowser';
export const HANDOVER_KEY = 'forebrainBrowserHandover';
export const LIMITS = { idleMinutes: 30, maxTitle: 18 };
const DEFAULT_TITLE = 'Forebrain';
const COLORS = ['blue', 'green', 'purple', 'orange', 'cyan', 'pink', 'red', 'yellow', 'grey'];

/** Title sources, weakest → strongest: a stronger one may replace a weaker. */
export const RANK = { default: 0, host: 1, session: 2, task: 3 } as const;

export type Rank = (typeof RANK)[keyof typeof RANK];

export interface GroupMeta {
  title: string;
  rank: Rank;
  session: string | null;
  color: string;
  created: number;
  lastUsed: number;
  kept: boolean;
}

export interface GroupsState {
  windowId: number | null;
  groups: Record<string, GroupMeta>;
}

export interface HandoverEntry {
  tabId: number;
  session: string | null;
  at: number;
}

export interface GroupRef {
  groupId: number;
  meta: GroupMeta;
  tabs: chrome.tabs.Tab[];
}

/** cleanTitle makes a group title: whitespace collapsed, cut to 18 characters. */
export function cleanTitle(raw: string | undefined | null, max = LIMITS.maxTitle): string {
  const s = String(raw ?? '')
    .replace(/\s+/g, ' ')
    .trim();
  if (!s) return '';
  const chars = Array.from(s);
  return chars.length > max ? `${chars.slice(0, max - 1).join('').trimEnd()}…` : s;
}

/** nextTitle decides whether a title candidate outranks the group's current
 * one: default < host < session < task, a same-rank candidate only replaces a
 * different title. Returns null when the title stays as it is. */
export function nextTitle(
  meta: Pick<GroupMeta, 'title' | 'rank'>,
  candidates: { task?: string; sessionTitle?: string; host?: string },
): { title: string; rank: Rank } | null {
  const rank = meta.rank ?? RANK.default;
  const task = cleanTitle(candidates.task);
  const sessionTitle = cleanTitle(candidates.sessionTitle);
  const host = cleanTitle(candidates.host);
  let next: { title: string; rank: Rank } | null = null;
  if (task && (RANK.task > rank || (RANK.task === rank && task !== meta.title))) {
    next = { title: task, rank: RANK.task };
  } else if (
    sessionTitle &&
    (RANK.session > rank || (RANK.session === rank && sessionTitle !== meta.title))
  ) {
    next = { title: sessionTitle, rank: RANK.session };
  } else if (host && RANK.host > rank) {
    next = { title: host, rank: RANK.host };
  }
  if (!next || next.title === meta.title) return null;
  return next;
}

/** isTakenOver reports a group whose live title no longer matches the title we
 * recorded: the user renamed it, so it is theirs now — never renamed back,
 * never closed, never counted as ours. */
export function isTakenOver(liveTitle: string | undefined, meta: GroupMeta | undefined): boolean {
  if (!meta) return false;
  return (liveTitle ?? '') !== meta.title;
}

// ---------------------------------------------------------------- chrome api

export interface GroupsApi {
  storageGet(key: string): Promise<Record<string, unknown>>;
  storageSet(values: Record<string, unknown>): Promise<void>;
  storageRemove(key: string): Promise<void>;
  tabsQuery(query: Record<string, unknown>): Promise<chrome.tabs.Tab[]>;
  tabsGet(id: number): Promise<chrome.tabs.Tab>;
  tabsCreate(props: chrome.tabs.CreateProperties): Promise<chrome.tabs.Tab>;
  tabsUpdate(id: number, props: chrome.tabs.UpdateProperties): Promise<chrome.tabs.Tab | undefined>;
  tabsGroup(props: chrome.tabs.GroupOptions): Promise<number>;
  tabsRemove(ids: number[]): Promise<void>;
  tabsMove?(tabId: number, props: chrome.tabs.MoveProperties): Promise<chrome.tabs.Tab | chrome.tabs.Tab[]>;
  tabGroupsGet(id: number): Promise<chrome.tabGroups.TabGroup>;
  tabGroupsUpdate(id: number, props: chrome.tabGroups.UpdateProperties): Promise<chrome.tabGroups.TabGroup | undefined>;
  windowsGetLastFocused(opts: chrome.windows.QueryOptions): Promise<chrome.windows.Window | undefined>;
  windowsGetAll(opts: chrome.windows.QueryOptions): Promise<chrome.windows.Window[]>;
  windowsCreate(props: chrome.windows.CreateData): Promise<chrome.windows.Window | undefined>;
  windowsUpdate(id: number, props: chrome.windows.UpdateInfo): Promise<chrome.windows.Window | undefined>;
}

function chromeApi(): GroupsApi {
  const c = (globalThis as { chrome?: typeof chrome }).chrome;
  if (!c) throw new Error('chrome is not available in this context');
  return {
    storageGet: (key) => c.storage.local.get(key),
    storageSet: (values) => c.storage.local.set(values),
    storageRemove: (key) => c.storage.local.remove(key),
    tabsQuery: (query) => c.tabs.query(query as chrome.tabs.QueryInfo),
    tabsGet: (id) => c.tabs.get(id),
    tabsCreate: (props) => c.tabs.create(props),
    tabsUpdate: (id, props) => c.tabs.update(id, props),
    tabsGroup: (props) => c.tabs.group(props),
    tabsRemove: (ids) => c.tabs.remove(ids),
    tabGroupsGet: (id) => c.tabGroups.get(id),
    tabGroupsUpdate: (id, props) => c.tabGroups.update(id, props),
    windowsGetLastFocused: (opts) => c.windows.getLastFocused(opts).catch(() => undefined),
    windowsGetAll: (opts) => c.windows.getAll(opts),
    windowsCreate: (props) => c.windows.create(props),
    windowsUpdate: (id, props) => c.windows.update(id, props),
  };
}

let injected: GroupsApi | null = null;

/** setGroupsApi replaces the chrome calls (tests). */
export function setGroupsApi(next: GroupsApi | null): void {
  injected = next;
}

function api(): GroupsApi {
  return injected ?? chromeApi();
}

// -------------------------------------------------------------- stored state

let lock: Promise<unknown> = Promise.resolve();

function locked<T>(fn: () => Promise<T>): Promise<T> {
  const run = lock.then(fn, fn);
  lock = run.catch(() => undefined);
  return run;
}

async function loadRaw(): Promise<GroupsState> {
  const stored = (await api().storageGet(STORAGE_KEY))[STORAGE_KEY] as GroupsState | undefined;
  if (stored && typeof stored === 'object') {
    return { windowId: stored.windowId ?? null, groups: stored.groups ?? {} };
  }
  return { windowId: null, groups: {} };
}

async function save(state: GroupsState): Promise<void> {
  await api().storageSet({ [STORAGE_KEY]: state });
}

/** loadChecked reads the stored groups and drops the ones Chrome no longer
 * has or that the user renamed (taken over). Only callers holding the lock may
 * persist the result. */
async function loadChecked(opts: { persist?: boolean } = {}): Promise<{
  state: GroupsState;
  takenOver: Set<string>;
}> {
  const state = await loadRaw();
  let dirty = false;
  const takenOver = new Set<string>();
  for (const [gid, meta] of Object.entries(state.groups)) {
    let live: chrome.tabGroups.TabGroup | null = null;
    try {
      live = await api().tabGroupsGet(Number(gid));
    } catch {
      live = null;
    }
    if (!live) {
      delete state.groups[gid];
      dirty = true;
    } else if (isTakenOver(live.title, meta)) {
      takenOver.add(gid);
      delete state.groups[gid];
      dirty = true;
    }
  }
  if (dirty && opts.persist !== false) await save(state);
  return { state, takenOver };
}

function pickColor(state: GroupsState): string {
  const used = new Map<string, number>(COLORS.map((c) => [c, 0]));
  for (const meta of Object.values(state.groups)) {
    used.set(meta.color, (used.get(meta.color) ?? 0) + 1);
  }
  return COLORS.reduce((best, c) => ((used.get(c) ?? 0) < (used.get(best) ?? 0) ? c : best), COLORS[0]);
}

async function holdsOnlyAgentTabs(state: GroupsState, windowId: number): Promise<boolean> {
  const inWindow = await api().tabsQuery({ windowId });
  return inWindow.length > 0 && inWindow.every((t) => !!state.groups[String(t.groupId)]);
}

async function targetWindow(state: GroupsState): Promise<{ windowId: number; fresh: chrome.tabs.Tab | null }> {
  const usable = (w: chrome.windows.Window | undefined) =>
    !!w && !w.incognito && (w.type == null || w.type === 'normal');
  let win = await api().windowsGetLastFocused({ windowTypes: ['normal'] }).catch(() => undefined);
  if (!usable(win)) {
    const all = await api().windowsGetAll({ windowTypes: ['normal'] }).catch(() => []);
    win = all.find(usable);
  }
  if (win && win.id != null) {
    state.windowId = win.id;
    return { windowId: win.id, fresh: null };
  }
  const created = await api().windowsCreate({ url: 'about:blank', focused: false, type: 'normal' });
  if (!created || created.id == null) throw new Error('Chrome opened no window for the tab group');
  state.windowId = created.id;
  return { windowId: created.id, fresh: created.tabs?.[0] ?? null };
}

async function groupTabs(groupId: number): Promise<chrome.tabs.Tab[]> {
  return api().tabsQuery({ groupId });
}

async function describeGroup(groupId: number, meta: GroupMeta): Promise<GroupRef> {
  return { groupId, meta, tabs: await groupTabs(groupId) };
}

function ownerError(meta: GroupMeta | undefined, session: string | null | undefined, what: string): Error | null {
  if (!meta || !meta.session || meta.session === session) return null;
  return new Error(
    `${what} belongs to another conversation. The extension only works in the calling conversation's own groups and tabs; leave it alone.`,
  );
}

// ---------------------------------------------------------------- handovers

let handoverQueue: Promise<unknown> = Promise.resolve();

function handoverLocked<T>(fn: () => Promise<T>): Promise<T> {
  const run = handoverQueue.then(fn, fn);
  handoverQueue = run.catch(() => undefined);
  return run;
}

export const HANDOVER_TTL_MS = 15 * 60 * 1000;

async function handoverMap(): Promise<Record<string, HandoverEntry>> {
  const stored = (await api().storageGet(HANDOVER_KEY))[HANDOVER_KEY] as
    | Record<string, HandoverEntry>
    | undefined;
  return stored && typeof stored === 'object' ? stored : {};
}

/** markHandover records that the user is working on this tab right now. */
export function markHandover(tabId: number, session: string | null): Promise<void> {
  return handoverLocked(async () => {
    const tab = await api()
      .tabsGet(tabId)
      .catch(() => null);
    if (!tab) return;
    const all = await handoverMap();
    all[String(tab.windowId)] = { tabId, session: session ?? null, at: Date.now() };
    await api().storageSet({ [HANDOVER_KEY]: all });
  });
}

/** clearHandover ends the handover of a tab (the user is done, or it closed). */
export function clearHandover(tabId: number): Promise<void> {
  return handoverLocked(async () => {
    const all = await handoverMap();
    let dirty = false;
    for (const [wid, entry] of Object.entries(all)) {
      if (entry.tabId === tabId) {
        delete all[wid];
        dirty = true;
      }
    }
    if (dirty) await api().storageSet({ [HANDOVER_KEY]: all });
  });
}

/** clearHandoversOf ends every handover a conversation made: it is talking
 * again, so other conversations may switch tabs once more. */
export function clearHandoversOf(session: string | null | undefined): Promise<void> {
  if (!session) return Promise.resolve();
  return handoverLocked(async () => {
    const all = await handoverMap();
    let dirty = false;
    for (const [wid, entry] of Object.entries(all)) {
      if (entry.session === session) {
        delete all[wid];
        dirty = true;
      }
    }
    if (dirty) await api().storageSet({ [HANDOVER_KEY]: all });
  });
}

async function handoverIn(windowId: number): Promise<HandoverEntry | null> {
  return handoverLocked(async () => {
    const all = await handoverMap();
    const entry = all[String(windowId)];
    if (!entry) return null;
    const tab =
      Date.now() - (entry.at ?? 0) > HANDOVER_TTL_MS
        ? null
        : await api()
            .tabsGet(entry.tabId)
            .catch(() => null);
    if (tab && tab.windowId === windowId) return entry;
    delete all[String(windowId)];
    await api().storageSet({ [HANDOVER_KEY]: all });
    return null;
  });
}

/** handoverBlocks: another conversation handed a tab of this window to the
 * user and they may be typing there, so this conversation must not switch the
 * page away from them. */
async function handoverBlocks(windowId: number, tabId: number | null, session: string | null): Promise<boolean> {
  const entry = await handoverIn(windowId);
  return !!(
    entry &&
    entry.tabId !== tabId &&
    entry.session &&
    session &&
    entry.session !== session
  );
}

/** canSwitchTabs: may this conversation bring a tab of this window to the
 * front? Only when the window holds nothing but agent tabs, and never while
 * the user works on a tab another conversation handed over. */
export async function canSwitchTabs(
  windowId: number,
  opts: { tabId?: number | null; session?: string | null } = {},
): Promise<boolean> {
  if (await handoverBlocks(windowId, opts.tabId ?? null, opts.session ?? null)) return false;
  const { state } = await loadChecked({ persist: false });
  return holdsOnlyAgentTabs(state, windowId);
}

async function activeTabOf(windowId: number): Promise<chrome.tabs.Tab | null> {
  try {
    const [tab] = await api().tabsQuery({ windowId, active: true });
    return tab ?? null;
  } catch {
    return null;
  }
}

/** restoreUserTab puts the user's own tab back in front when an agent action
 * (a target=_blank link, a download tab) made Chrome switch away from it. */
export async function restoreUserTab(
  windowId: number,
  previous: chrome.tabs.Tab | null,
  opts: { tabId?: number | null; session?: string | null } = {},
): Promise<boolean> {
  if (!previous?.id) return false;
  if (await canSwitchTabs(windowId, opts)) return false;
  const now = await activeTabOf(windowId);
  if (!now || now.id === previous.id) return false;
  try {
    await api().tabsUpdate(previous.id, { active: true });
    return true;
  } catch {
    return false;
  }
}

// ------------------------------------------------------------------- groups

export interface ResolveGroupOpts {
  session?: string | null;
  title?: string;
  /** create=false: report null instead of opening a group. */
  create?: boolean;
}

/** resolveGroup finds (or opens) the group a conversation works in. */
export function resolveGroup(opts: ResolveGroupOpts = {}): Promise<GroupRef | null> {
  const session = opts.session ?? null;
  return locked(async () => {
    const { state } = await loadChecked();
    const entries = Object.entries(state.groups);
    let gid: string | null = null;
    if (session) {
      gid = entries.find(([, meta]) => meta.session === session)?.[0] ?? null;
    }
    if (gid) {
      const meta = state.groups[gid];
      meta.lastUsed = Date.now();
      if (meta.kept && opts.title) meta.kept = false;
      const renamed = maybeRename(meta, { task: opts.title });
      if (renamed) {
        try {
          await api().tabGroupsUpdate(Number(gid), { title: meta.title });
        } catch {
          // the group is gone; loadChecked drops it next time
        }
      }
      await save(state);
      return describeGroup(Number(gid), meta);
    }
    if (opts.create === false) return null;

    const { windowId, fresh } = await targetWindow(state);
    const front = await canSwitchTabs(windowId, { session });
    const tab =
      fresh ?? (await api().tabsCreate({ windowId, url: 'about:blank', active: front }));
    const groupId = await api().tabsGroup({ tabIds: [tab.id as number], createProperties: { windowId } });
    const task = cleanTitle(opts.title);
    const meta: GroupMeta = {
      title: task || DEFAULT_TITLE,
      rank: task ? RANK.task : RANK.default,
      session,
      color: pickColor(state),
      created: Date.now(),
      lastUsed: Date.now(),
      kept: false,
    };
    await api().tabGroupsUpdate(groupId, { title: meta.title, color: meta.color as `${chrome.tabGroups.Color}`, collapsed: false });
    state.groups[String(groupId)] = meta;
    await save(state);
    return describeGroup(groupId, meta);
  });
}

function maybeRename(meta: GroupMeta, candidates: { task?: string; sessionTitle?: string; host?: string }): boolean {
  const next = nextTitle(meta, candidates);
  if (!next) return false;
  meta.title = next.title;
  meta.rank = next.rank;
  return true;
}

/** touchTab records activity on a tab's group and may improve its title. */
export function touchTab(tabId: number, naming: { session?: string | null; sessionTitle?: string; host?: string } = {}): Promise<void> {
  return locked(async () => {
    const { state } = await loadChecked();
    let tab: chrome.tabs.Tab;
    try {
      tab = await api().tabsGet(tabId);
    } catch {
      return;
    }
    const meta = state.groups[String(tab.groupId)];
    if (!meta) return;
    meta.lastUsed = Date.now();
    const sessionTitle = naming.session && naming.session === meta.session ? naming.sessionTitle : undefined;
    const renamed = maybeRename(meta, { sessionTitle, host: naming.host });
    if (renamed) {
      try {
        await api().tabGroupsUpdate(Number(tab.groupId), { title: meta.title });
      } catch {
        // gone
      }
    }
    await save(state);
  });
}

/** createTab opens a tab inside the group (reusing an untouched about:blank
 * one when the group has one). */
export function createTab(group: GroupRef, opts: { session?: string | null } = {}): Promise<chrome.tabs.Tab> {
  return locked(async () => {
    const { state } = await loadChecked();
    const tabs = await groupTabs(group.groupId);
    const live = await api()
      .tabGroupsGet(group.groupId)
      .catch(() => null);
    const windowId = live?.windowId ?? state.windowId ?? undefined;
    const front = windowId != null ? await canSwitchTabs(windowId, { session: opts.session ?? null }) : false;
    const blank = tabs.find((t) => (t.url === 'about:blank' || t.url === '') && !t.pendingUrl);
    if (blank?.id != null) {
      if (front) await api().tabsUpdate(blank.id, { active: true }).catch(() => undefined);
      return api().tabsGet(blank.id);
    }
    const tab = await api().tabsCreate({ windowId, url: 'about:blank', active: front });
    await api().tabsGroup({ tabIds: [tab.id as number], groupId: group.groupId });
    return api().tabsGet(tab.id as number);
  });
}

/** adoptTab moves one of the user's own tabs into this conversation's group. */
export function adoptTab(tabId: number, group: GroupRef, opts: { session?: string | null } = {}): Promise<chrome.tabs.Tab> {
  return locked(async () => {
    const { state } = await loadChecked();
    const meta = state.groups[String(group.groupId)];
    const err = ownerError(meta, opts.session ?? null, `Group ${group.groupId}`);
    if (err) throw err;
    const tab = await api().tabsGet(tabId);
    const tabMeta = state.groups[String(tab.groupId)];
    const tabErr = ownerError(tabMeta, opts.session ?? null, `Tab ${tabId}`);
    if (tabErr) throw tabErr;
    const live = await api().tabGroupsGet(group.groupId);
    if (tab.groupId !== live.id) {
      if (tab.windowId !== live.windowId) {
        await chromeTabsMove(tabId, live.windowId);
      }
      await api().tabsGroup({ tabIds: [tabId], groupId: live.id });
    }
    if (await canSwitchTabs(live.windowId, { tabId, session: opts.session ?? null })) {
      await api().tabsUpdate(tabId, { active: true }).catch(() => undefined);
    }
    return api().tabsGet(tabId);
  });
}

async function chromeTabsMove(tabId: number, windowId: number): Promise<void> {
  if (injected?.tabsMove) {
    await injected.tabsMove(tabId, { windowId, index: -1 });
    return;
  }
  const c = (globalThis as { chrome?: typeof chrome }).chrome;
  if (!c) throw new Error('chrome is not available in this context');
  await c.tabs.move(tabId, { windowId, index: -1 });
}

/** finishGroup ends a group: close its tabs, or keep them collapsed for the
 * user. A group the user renamed is never closed. */
export function finishGroup(
  groupId: number,
  opts: { keep?: boolean; session?: string | null } = {},
): Promise<{ closed: number; kept: number; title: string }> {
  return locked(async () => {
    const { state, takenOver } = await loadChecked();
    const meta = state.groups[String(groupId)];
    if (!meta) {
      if (takenOver.has(String(groupId))) {
        throw new Error(
          `Group ${groupId} was renamed by the user, so the extension leaves it alone and does not close it.`,
        );
      }
      throw new Error(`Group ${groupId} is not a Forebrain Browser group (already closed?).`);
    }
    const err = ownerError(meta, opts.session ?? null, `Group ${groupId}`);
    if (err) throw err;
    const tabs = await groupTabs(groupId);
    if (opts.keep) {
      meta.kept = true;
      const title = meta.title.startsWith('✓') ? meta.title : cleanTitle(`✓ ${meta.title}`);
      try {
        await api().tabGroupsUpdate(groupId, { title, collapsed: true });
      } catch {
        // gone
      }
      meta.title = title;
      await save(state);
      return { closed: 0, kept: tabs.length, title };
    }
    delete state.groups[String(groupId)];
    await save(state);
    if (tabs.length) {
      await api()
        .tabsRemove(tabs.map((t) => t.id as number))
        .catch(() => undefined);
    }
    return { closed: tabs.length, kept: 0, title: meta.title };
  });
}

export async function listGroups(): Promise<GroupRef[]> {
  const { state } = await loadChecked({ persist: false });
  const out: GroupRef[] = [];
  for (const [gid, meta] of Object.entries(state.groups)) {
    out.push(await describeGroup(Number(gid), meta));
  }
  return out;
}

export async function groupsOfSession(session: string): Promise<Array<{ groupId: number; meta: GroupMeta }>> {
  const { state } = await loadChecked({ persist: false });
  return Object.entries(state.groups)
    .filter(([, meta]) => meta.session === session)
    .map(([gid, meta]) => ({ groupId: Number(gid), meta }));
}

/** groupOfTab is the managed group a tab belongs to, or null. */
export async function groupOfTab(tabId: number): Promise<{ groupId: number; meta: GroupMeta } | null> {
  const { state } = await loadChecked({ persist: false });
  let tab: chrome.tabs.Tab;
  try {
    tab = await api().tabsGet(tabId);
  } catch {
    return null;
  }
  const meta = state.groups[String(tab.groupId)];
  return meta ? { groupId: tab.groupId, meta } : null;
}

async function userIsViewing(groupId: number): Promise<boolean> {
  try {
    const group = await api().tabGroupsGet(groupId);
    const win = await api().windowsGetAll({ windowTypes: ['normal'] });
    const thisWindow = win.find((w) => w.id === group.windowId);
    if (!thisWindow?.focused) return false;
    const [active] = await api().tabsQuery({ windowId: group.windowId, active: true });
    return active?.groupId === group.id;
  } catch {
    return false;
  }
}

/** reapIdle closes groups nothing has touched for idleMinutes. Kept groups
 * and the group the user is looking at are skipped. */
export async function reapIdle(idleMinutes = LIMITS.idleMinutes): Promise<string[]> {
  const ids = Object.keys((await locked(loadRaw)).groups);
  const closed: string[] = [];
  for (const gid of ids) {
    const title = await locked(async () => {
      const { state } = await loadChecked();
      const meta = state.groups[gid];
      if (!meta || meta.kept || Date.now() - (meta.lastUsed ?? 0) < idleMinutes * 60_000) return null;
      if (await userIsViewing(Number(gid))) {
        meta.lastUsed = Date.now();
        await save(state);
        return null;
      }
      const tabs = await groupTabs(Number(gid));
      delete state.groups[gid];
      await save(state);
      if (tabs.length) {
        await api()
          .tabsRemove(tabs.map((t) => t.id as number))
          .catch(() => undefined);
      }
      return meta.title;
    }).catch(() => null);
    if (title) closed.push(title);
  }
  return closed;
}

/** forgetGroupsAfterRestart drops the stored groups: after a browser restart
 * group ids change, and claiming a group the user happens to have named the
 * same would mean closing their tabs later. */
export function forgetGroupsAfterRestart(): Promise<void> {
  return locked(async () => {
    const state = await loadRaw();
    if (!Object.keys(state.groups ?? {}).length && state.windowId == null) return;
    await save({ windowId: null, groups: {} });
  });
}

/** watchNewTabs adopts the tabs a click opened (target=_blank, window.open)
 * into the group, and puts the user's own tab back in front when Chrome
 * switched away from it. Resolves when the watch window closes. */
export async function watchNewTabs(
  sourceTabId: number,
  session: string | null,
  opts: { windowMs?: number } = {},
): Promise<number[]> {
  const windowMs = opts.windowMs ?? 900;
  const c = (globalThis as { chrome?: typeof chrome }).chrome;
  if (!c?.tabs?.onCreated) return [];
  const adopted: number[] = [];
  const source = await api()
    .tabsGet(sourceTabId)
    .catch(() => null);
  if (!source) return [];
  const previous = await activeTabOf(source.windowId);
  const group = await groupOfTab(sourceTabId);
  const listener = async (tab: chrome.tabs.Tab) => {
    if (tab.id == null || tab.id === sourceTabId) return;
    try {
      if (tab.openerTabId !== sourceTabId && tab.windowId !== source.windowId) return;
      if (tab.openerTabId !== sourceTabId) return;
      if (group) await api().tabsGroup({ tabIds: [tab.id], groupId: group.groupId });
      adopted.push(tab.id);
      if (group) await touchTab(tab.id, { session });
    } catch {
      // the tab closed before we could adopt it
    }
  };
  c.tabs.onCreated.addListener(listener);
  try {
    await new Promise((resolve) => setTimeout(resolve, windowMs));
  } finally {
    c.tabs.onCreated.removeListener(listener);
  }
  if (adopted.length) await restoreUserTab(source.windowId, previous, { tabId: sourceTabId, session });
  return adopted;
}

/** describeDownloads lists the downloads this page started, so a click that
 * downloaded a file can say so instead of silently doing nothing. */
export async function describeDownloads(pageUrl: string): Promise<string[]> {
  const c = (globalThis as { chrome?: typeof chrome }).chrome;
  if (!c?.downloads?.search) return [];
  let origin = '';
  try {
    origin = new URL(pageUrl).origin;
  } catch {
    return [];
  }
  if (!origin || origin === 'null') return [];
  try {
    const items = await c.downloads.search({ limit: 10, orderBy: ['-startTime'] });
    const recent = items.filter((d) => {
      const ref = d.referrer || d.finalUrl || d.url || '';
      return ref.startsWith(origin) && Date.now() - (d.startTime ? Date.parse(d.startTime) : 0) < 15000;
    });
    return recent.slice(0, 5).map((d) => d.filename || d.url || 'a file');
  } catch {
    return [];
  }
}
