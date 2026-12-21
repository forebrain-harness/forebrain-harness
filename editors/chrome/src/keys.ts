// The CDP key table: what `press_key` (e.g. "cmd+a Backspace", "Tab Tab Enter")
// turns into Input.dispatchKeyEvent payloads. Editing shortcuts need an
// explicit `commands` entry on macOS: key events alone do not trigger them.

export interface KeyDef {
  key: string;
  code: string;
  keyCode: number;
  text?: string;
}

export const KEYS: Record<string, KeyDef> = {
  Enter: { key: 'Enter', code: 'Enter', keyCode: 13, text: '\r' },
  Tab: { key: 'Tab', code: 'Tab', keyCode: 9 },
  Escape: { key: 'Escape', code: 'Escape', keyCode: 27 },
  Esc: { key: 'Escape', code: 'Escape', keyCode: 27 },
  Backspace: { key: 'Backspace', code: 'Backspace', keyCode: 8 },
  Delete: { key: 'Delete', code: 'Delete', keyCode: 46 },
  Space: { key: ' ', code: 'Space', keyCode: 32, text: ' ' },
  ArrowUp: { key: 'ArrowUp', code: 'ArrowUp', keyCode: 38 },
  ArrowDown: { key: 'ArrowDown', code: 'ArrowDown', keyCode: 40 },
  ArrowLeft: { key: 'ArrowLeft', code: 'ArrowLeft', keyCode: 37 },
  ArrowRight: { key: 'ArrowRight', code: 'ArrowRight', keyCode: 39 },
  Home: { key: 'Home', code: 'Home', keyCode: 36 },
  End: { key: 'End', code: 'End', keyCode: 35 },
  PageUp: { key: 'PageUp', code: 'PageUp', keyCode: 33 },
  PageDown: { key: 'PageDown', code: 'PageDown', keyCode: 34 },
};

/** CDP modifier bits. */
export const MODIFIERS: Record<string, number> = {
  alt: 1,
  option: 1,
  ctrl: 2,
  control: 2,
  cmd: 4,
  meta: 4,
  command: 4,
  shift: 8,
};

/** The editing shortcuts, by key. */
export const COMMANDS: Record<string, string> = {
  a: 'selectAll',
  c: 'copy',
  v: 'paste',
  x: 'cut',
  z: 'undo',
};

/** A known key by name (case-insensitive), a single character, or F1–F24. */
export function keyDef(name: string): KeyDef {
  const k = String(name ?? '');
  if (KEYS[k]) return KEYS[k];
  const named = Object.keys(KEYS).find((n) => n.toLowerCase() === k.toLowerCase());
  if (named) return KEYS[named];
  if (k.length === 1) {
    const up = k.toUpperCase();
    const code = /[a-z]/i.test(k) ? `Key${up}` : /[0-9]/.test(k) ? `Digit${k}` : '';
    return { key: k, code, keyCode: up.charCodeAt(0), text: k };
  }
  if (/^F\d{1,2}$/i.test(k)) {
    const n = Number(k.slice(1));
    return { key: `F${n}`, code: `F${n}`, keyCode: 111 + n };
  }
  throw new Error(`Unknown key "${k}"`);
}

export interface KeyCombo {
  /** The key's own name, for error messages. */
  name: string;
  key: string;
  code: string;
  keyCode: number;
  modifiers: number;
  /** The text the key produces, when it produces one and no modifier eats it. */
  text?: string;
  commands?: string[];
}

/** parseKeys splits "Tab Tab Enter" / "cmd+a Backspace" into key combos. */
export function parseKeys(spec: string): KeyCombo[] {
  const out: KeyCombo[] = [];
  for (const combo of String(spec ?? '').trim().split(/\s+/).filter(Boolean)) {
    const parts = combo.split('+');
    const main = parts.pop() as string;
    if (!main) throw new Error(`Empty key in "${combo}"`);
    let modifiers = 0;
    for (const p of parts) {
      const m = MODIFIERS[p.toLowerCase()];
      if (m == null) throw new Error(`Unknown modifier "${p}" in "${combo}"`);
      modifiers |= m;
    }
    const d = keyDef(main);
    const command = modifiers & 6 ? COMMANDS[main.toLowerCase()] : undefined;
    const hasText = !!d.text && !(modifiers & 7);
    const text = hasText ? (modifiers & 8 && d.text!.length === 1 ? d.text!.toUpperCase() : d.text) : undefined;
    const k: KeyCombo = {
      name: main,
      key: d.key,
      code: d.code,
      keyCode: d.keyCode,
      modifiers,
    };
    if (text != null) k.text = text;
    if (command) k.commands = [command];
    out.push(k);
  }
  if (!out.length) throw new Error('keys is empty: pass e.g. "Enter" or "cmd+a Backspace"');
  return out;
}

/** The Input.dispatchKeyEvent payloads for one key combo: down, then up. */
export interface KeyEventPayload {
  type: 'keyDown' | 'rawKeyDown' | 'keyUp';
  key: string;
  code: string;
  windowsVirtualKeyCode: number;
  nativeVirtualKeyCode: number;
  modifiers: number;
  text?: string;
  unmodifiedText?: string;
  commands?: string[];
}

export function keyEvents(k: KeyCombo): KeyEventPayload[] {
  const base = {
    key: k.key,
    code: k.code,
    modifiers: k.modifiers,
    windowsVirtualKeyCode: k.keyCode,
    nativeVirtualKeyCode: k.keyCode,
  };
  const text = k.text;
  const down: KeyEventPayload = {
    ...base,
    type: text != null ? 'keyDown' : 'rawKeyDown',
  };
  if (text != null) {
    down.text = text;
    down.unmodifiedText = text;
  }
  if (k.commands) down.commands = k.commands;
  const up: KeyEventPayload = { ...base, type: 'keyUp' };
  return [down, up];
}

/** keysToEvents is the whole spec as one payload list. */
export function keysToEvents(spec: string): KeyEventPayload[] {
  return parseKeys(spec).flatMap(keyEvents);
}
