// The toolbar badge. Two things want it: the link to the local forebrain
// process (connected / not connected) and the "the user has to act" flag
// (login, captcha). One renderer decides what the badge shows, so both states
// can be true at once and neither wipes the other.

export interface BadgeState {
  linked: boolean;
  attention: boolean;
}

export interface BadgeView {
  text: string;
  color: string;
  title: string;
}

/** badgeView is the whole badge decision as one pure function. */
export function badgeView(state: BadgeState): BadgeView {
  if (!state.linked) {
    return {
      text: 'OFF',
      color: '#9ca3af',
      title: 'Forebrain Browser: not connected to a forebrain process yet. Click for setup steps',
    };
  }
  if (state.attention) {
    return {
      text: '登录',
      color: '#f59e0b',
      title: 'Forebrain Browser: waiting for you to sign in or verify in the highlighted tab',
    };
  }
  return {
    text: 'ON',
    color: '#16a34a',
    title: 'Forebrain Browser: connected to your forebrain process',
  };
}

export interface BadgeApi {
  setBadgeText(details: { text: string }): void;
  setBadgeBackgroundColor(details: { color: string }): void;
  setTitle(details: { title: string }): void;
}

function chromeBadgeApi(): BadgeApi | null {
  const action = (globalThis as { chrome?: typeof chrome }).chrome?.action;
  if (!action) return null;
  return {
    setBadgeText: (d) => void action.setBadgeText(d),
    setBadgeBackgroundColor: (d) => void action.setBadgeBackgroundColor(d),
    setTitle: (d) => void action.setTitle(d),
  };
}

let api: BadgeApi | null = null;
let state: BadgeState = { linked: false, attention: false };

/** setBadgeApi replaces the chrome.action calls (tests). */
export function setBadgeApi(next: BadgeApi | null): void {
  api = next;
}

export function badgeState(): BadgeState {
  return { ...state };
}

/** setLinkState records whether the native port and a harness said hello. */
export function setLinkState(on: boolean): void {
  state = { ...state, linked: !!on };
  render();
}

/** setAttention marks a tab handed to the user (login, captcha). */
export function setAttention(on: boolean): void {
  state = { ...state, attention: !!on };
  render();
}

export function render(): BadgeView {
  const view = badgeView(state);
  const target = api ?? chromeBadgeApi();
  try {
    target?.setBadgeText({ text: view.text });
    target?.setBadgeBackgroundColor({ color: view.color });
    target?.setTitle({ title: view.title });
  } catch {
    // The action may not be ready yet (a service worker that just woke up).
  }
  return view;
}
