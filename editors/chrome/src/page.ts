// The page helper. Injected into the page (isolated world, all frames) with
// chrome.scripting.executeScript({files: ['page.js']}); this bundle must be
// self-contained — no import, no export — and it installs window.__fb once per
// document. Every tool that reads or acts on the page calls into it.

interface Rect {
  left: number;
  top: number;
  width: number;
  height: number;
}

interface Candidate {
  key: string;
  role: string;
  name: string;
  attrs: Record<string, string | number | boolean | undefined>;
  rect: Rect;
  visible: boolean;
  inViewport: boolean;
}

interface SnapshotPage {
  url: string;
  title: string;
  vw: number;
  vh: number;
  sy: number;
  sh: number;
}

interface CandidateResult {
  page: SnapshotPage;
  entries: Candidate[];
  limited: boolean;
  dialog: string;
}

const SKIP = new Set(['SCRIPT', 'STYLE', 'NOSCRIPT', 'TEMPLATE', 'HEAD', 'META', 'LINK', 'TITLE']);

const INPUT_ROLE: Record<string, string | null> = {
  checkbox: 'checkbox',
  radio: 'radio',
  button: 'button',
  submit: 'button',
  reset: 'button',
  image: 'button',
  range: 'slider',
  file: 'file',
  search: 'searchbox',
  number: 'spinbutton',
  color: 'button',
  hidden: '',
};

const INTERACTIVE_ROLES = new Set([
  'link',
  'button',
  'textbox',
  'searchbox',
  'combobox',
  'listbox',
  'checkbox',
  'radio',
  'slider',
  'spinbutton',
  'switch',
  'tab',
  'menuitem',
  'menuitemcheckbox',
  'menuitemradio',
  'option',
  'file',
  'treeitem',
]);

const MAX_WALK = 4000;

interface HelperState {
  v: number;
  seq: number;
  nodes: Map<string, WeakRef<Element>>;
  ids: WeakMap<Element, string>;
  refs: Map<string, Element>;
}

function install(): void {
  const w = window as unknown as { __fb?: unknown };
  if (w.__fb && (w.__fb as HelperState).v === 4) return;

  const st: HelperState = { v: 4, seq: 0, nodes: new Map(), ids: new WeakMap(), refs: new Map() };

  const clean = (s: unknown): string => String(s ?? '').replace(/\s+/g, ' ').trim();
  const cut = (s: string, n: number): string => (s.length > n ? `${s.slice(0, n - 1)}…` : s);

  function keyOf(el: Element): string {
    let k = st.ids.get(el);
    if (!k) {
      st.seq += 1;
      k = `p${st.seq}`;
      st.ids.set(el, k);
      st.nodes.set(k, new WeakRef(el));
    }
    return k;
  }

  function elementByKey(key: string): Element {
    const w2 = st.nodes.get(key);
    const el = w2?.deref();
    if (!el || !el.isConnected) throw new Error(`element ${key} is gone (the page changed)`);
    return el;
  }

  function elementByRef(ref: string): Element {
    const key = String(ref ?? '').replace(/^\[|\]$/g, '').trim();
    const el = st.refs.get(key);
    if (!el || !el.isConnected) throw new Error(`ref ${key} is stale or unknown (the page changed)`);
    return el;
  }

  function roleOf(el: Element): string {
    const explicit = el.getAttribute('role');
    if (explicit) return explicit.split(/\s+/)[0];
    const tag = el.tagName;
    switch (tag) {
      case 'A':
      case 'AREA':
        return el.hasAttribute('href') ? 'link' : '';
      case 'BUTTON':
      case 'SUMMARY':
        return 'button';
      case 'SELECT': {
        const sel = el as HTMLSelectElement;
        return sel.multiple || sel.size > 1 ? 'listbox' : 'combobox';
      }
      case 'TEXTAREA':
        return 'textbox';
      case 'INPUT': {
        const ty = ((el as HTMLInputElement).getAttribute('type') || 'text').toLowerCase();
        if (ty in INPUT_ROLE) return INPUT_ROLE[ty] ?? '';
        return 'textbox';
      }
      case 'IMG':
        return 'img';
      case 'H1':
      case 'H2':
      case 'H3':
      case 'H4':
      case 'H5':
      case 'H6':
        return 'heading';
      case 'DIALOG':
        return 'dialog';
      case 'OPTION':
        return 'option';
      case 'IFRAME':
      case 'FRAME':
        return 'iframe';
      default:
        break;
    }
    if ((el as HTMLElement).isContentEditable && !(el.parentElement as HTMLElement | null)?.isContentEditable) {
      return 'textbox';
    }
    return '';
  }

  function labelledBy(el: Element): string {
    const ids = el.getAttribute('aria-labelledby');
    if (!ids) return '';
    return clean(
      ids
        .split(/\s+/)
        .map((id) => {
          const n = el.ownerDocument.getElementById(id);
          return n ? (n as HTMLElement).innerText || n.textContent : '';
        })
        .join(' '),
    );
  }

  function nameOf(el: Element): string {
    const aria = clean(el.getAttribute('aria-label'));
    if (aria) return aria;
    const by = labelledBy(el);
    if (by) return by;
    const tag = el.tagName;
    if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT') {
      const labels = (el as HTMLInputElement).labels;
      if (labels && labels.length) {
        const text = clean(Array.from(labels).map((l) => (l as HTMLElement).innerText).join(' '));
        if (text) return text;
      }
      if (tag === 'INPUT' && /^(button|submit|reset)$/i.test((el as HTMLInputElement).type)) {
        return clean((el as HTMLInputElement).value) || (el as HTMLInputElement).type;
      }
      return clean(
        el.getAttribute('placeholder') ||
          el.getAttribute('aria-placeholder') ||
          el.getAttribute('title') ||
          el.getAttribute('name'),
      );
    }
    if (tag === 'IMG') return clean(el.getAttribute('alt') || el.getAttribute('title'));
    if (tag === 'IFRAME' || tag === 'FRAME') return clean(el.getAttribute('title') || el.getAttribute('name'));
    const text = clean((el as HTMLElement).innerText || el.textContent);
    if (text) return text;
    const img = el.querySelector('img[alt]');
    const svgTitle = el.querySelector('svg title');
    return clean(el.getAttribute('title') || (img && img.getAttribute('alt')) || (svgTitle && svgTitle.textContent));
  }

  function shortUrl(href: string): string {
    try {
      const u = new URL(href);
      return u.origin === location.origin ? u.pathname + u.search : u.href;
    } catch {
      return href;
    }
  }

  function isVisible(el: Element): boolean {
    const anyEl = el as Element & {
      checkVisibility?: (o: Record<string, boolean>) => boolean;
    };
    let vis = anyEl.checkVisibility
      ? anyEl.checkVisibility({ checkOpacity: true, checkVisibilityCSS: true })
      : true;
    // A custom-styled checkbox/radio/file is often a real input at opacity 0
    // laid over a fake control: it can still be clicked.
    if (!vis && el.tagName === 'INPUT' && /^(checkbox|radio|file)$/i.test((el as HTMLInputElement).type)) {
      const r = el.getBoundingClientRect();
      vis = r.width > 0 && r.height > 0;
    }
    if (!vis) {
      const cs = getComputedStyle(el);
      if (cs.display === 'contents') vis = true;
    }
    if (el.getAttribute('aria-hidden') === 'true') return false;
    return vis;
  }

  function toggleState(el: Element): string {
    const aria = el.getAttribute('aria-checked');
    if (aria) return aria === 'true' ? 'checked' : aria === 'false' ? 'unchecked' : `checked=${aria}`;
    if (el.tagName === 'INPUT' || el.tagName === 'SELECT') return '';
    return '';
  }

  function attrsOf(el: Element): Record<string, string | number | boolean | undefined> {
    const attrs: Record<string, string | number | boolean | undefined> = {};
    const tag = el.tagName;
    const anyEl = el as HTMLInputElement;
    if (tag === 'INPUT') {
      const ty = (anyEl.type || 'text').toLowerCase();
      if (ty !== 'text') attrs.type = ty;
      if (ty === 'checkbox' || ty === 'radio') attrs[anyEl.checked ? 'checked' : 'unchecked'] = true;
      else if (ty === 'password') attrs.value = anyEl.value ? '••••' : undefined;
      else if (ty === 'file') attrs.files = anyEl.files?.length ? Array.from(anyEl.files).map((f) => f.name).join(',') : undefined;
      else if (anyEl.value) attrs.value = cut(anyEl.value, 80);
    } else if (tag === 'TEXTAREA') {
      if (anyEl.value) attrs.value = cut(anyEl.value, 80);
    } else if (tag === 'SELECT') {
      const sel = el as HTMLSelectElement;
      const option = sel.selectedOptions?.[0];
      attrs.selected = option ? clean(option.text) : '';
      attrs.options = sel.options.length;
    } else if ((el as HTMLElement).isContentEditable) {
      const v = clean((el as HTMLElement).innerText);
      if (v) attrs.text = cut(v, 80);
    }
    const toggle = toggleState(el);
    if (toggle) attrs[toggle] = true;
    const expanded = el.getAttribute('aria-expanded');
    if (expanded) attrs[expanded === 'true' ? 'expanded' : 'collapsed'] = true;
    if (el.getAttribute('aria-selected') === 'true') attrs.selected = true;
    if ((el as HTMLButtonElement).disabled || el.getAttribute('aria-disabled') === 'true') attrs.disabled = true;
    if ((el as HTMLInputElement).required || el.getAttribute('aria-required') === 'true') attrs.required = true;
    if (el.getAttribute('aria-invalid') === 'true') attrs.invalid = true;
    if (tag === 'A' && (el as HTMLAnchorElement).href && !(el as HTMLAnchorElement).href.startsWith('javascript:')) {
      attrs.href = cut(shortUrl((el as HTMLAnchorElement).href), 80);
    }
    if (tag === 'IMG') {
      const alt = el.getAttribute('alt');
      if (alt) attrs.alt = cut(alt, 120);
    }
    return attrs;
  }

  interface WalkEntry {
    hay: string;
    candidate: Candidate;
  }

  function walk(opts: { filter?: string }): { entries: WalkEntry[]; limited: boolean } {
    const all = opts.filter === 'all';
    const out: WalkEntry[] = [];
    let visited = 0;
    const page: SnapshotPage = {
      url: location.href,
      title: document.title,
      vw: window.innerWidth,
      vh: window.innerHeight,
      sy: Math.round(window.scrollY),
      sh: document.documentElement ? document.documentElement.scrollHeight : 0,
    };

    function visit(root: ParentNode | ShadowRoot | Document, inInteractive: boolean, pointer: boolean): void {
      const kids = (root as Element).children;
      if (!kids) return;
      for (let i = 0; i < kids.length; i += 1) {
        visited += 1;
        if (visited > MAX_WALK) return;
        const el = kids[i] as Element;
        const tag = el.tagName;
        if (SKIP.has(tag)) continue;
        if (!isVisible(el)) continue;

        const role = roleOf(el);
        let interactive = !!role && INTERACTIVE_ROLES.has(role);
        let childPointer = pointer;
        if (!interactive && !inInteractive) {
          const cs = getComputedStyle(el);
          childPointer = cs.cursor === 'pointer';
          if (
            (childPointer && !pointer) ||
            el.hasAttribute('onclick') ||
            (el.hasAttribute('tabindex') && (el as HTMLElement).tabIndex >= 0)
          ) {
            interactive = true;
          }
        }
        const isDialog = role === 'dialog' || role === 'alertdialog' || el.getAttribute('aria-modal') === 'true';
        const needRect = interactive || role === 'heading' || role === 'iframe' || isDialog || all;
        const r = needRect ? el.getBoundingClientRect() : null;
        const hasBox = !!r && (r.width > 0 || r.height > 0);

        if (role === 'iframe' && hasBox && r) {
          firstFrame(el as HTMLIFrameElement, r);
          continue;
        }
        if (role === 'heading' && hasBox) {
          const name = cut(nameOf(el), 120);
          const level = Number(el.getAttribute('aria-level')) || Number(tag[1]) || 2;
          if (name) {
            const key = keyOf(el);
            const candidate: Candidate = {
              key,
              role: 'heading',
              name,
              attrs: { level },
              rect: rectOf(r),
              visible: true,
              inViewport: inView(r),
            };
            out.push({ hay: `${name} heading`.toLowerCase(), candidate });
          }
        } else if (isDialog && hasBox && r) {
          const name = cut(clean(el.getAttribute('aria-label')) || labelledBy(el), 80);
          out.push({
            hay: name.toLowerCase(),
            candidate: {
              key: keyOf(el),
              role: 'dialog',
              name,
              attrs: {},
              rect: rectOf(r),
              visible: true,
              inViewport: inView(r),
            },
          });
        } else if (interactive && hasBox && r) {
          const key = keyOf(el);
          const name = cut(nameOf(el), 100);
          const attrs = attrsOf(el);
          const candidate: Candidate = {
            key,
            role: role || 'clickable',
            name,
            attrs,
            rect: rectOf(r),
            visible: true,
            inViewport: inView(r),
          };
          const hay = `${name} ${role} ${el.id} ${el.getAttribute('name') ?? ''} ${el.getAttribute('placeholder') ?? ''}`;
          out.push({ hay: hay.toLowerCase(), candidate });
        } else if (all && !inInteractive && hasBox) {
          let own = '';
          for (const n of Array.from(el.childNodes)) {
            if (n.nodeType === 3) own += n.textContent ?? '';
          }
          own = clean(own);
          if (own.length >= 2 && r) {
            out.push({
              hay: own.toLowerCase(),
              candidate: {
                key: '',
                role: 'text',
                name: cut(own, 200),
                attrs: {},
                rect: rectOf(r),
                visible: true,
                inViewport: inView(r),
              },
            });
          }
        }

        const childContextInteractive = inInteractive || interactive;
        if ((el as HTMLElement).shadowRoot) visit((el as HTMLElement).shadowRoot as ShadowRoot, childContextInteractive, childPointer);
        if (el.tagName === 'svg' || el instanceof SVGElement) continue;
        visit(el, childContextInteractive, childPointer);
      }
    }

    function firstFrame(el: HTMLIFrameElement, r: DOMRect): void {
      let doc: Document | null = null;
      try {
        doc = el.contentDocument ?? null;
      } catch {
        doc = null;
      }
      if (doc && doc.documentElement) {
        visit(doc.documentElement, false, false);
        return;
      }
      let host = '';
      try {
        host = new URL(el.src, location.href).host;
      } catch {
        host = '';
      }
      out.push({
        hay: host.toLowerCase(),
        candidate: {
          key: '',
          role: 'iframe',
          name: host,
          attrs: {
            crossOrigin: true,
            x: Math.round(r.left),
            y: Math.round(r.top),
            width: Math.round(r.width),
            height: Math.round(r.height),
          },
          rect: rectOf(r),
          visible: true,
          inViewport: true,
        },
      });
    }

    function rectOf(r: DOMRect): Rect {
      return { left: r.left, top: r.top, width: r.width, height: r.height };
    }

    function inView(r: DOMRect): boolean {
      return !(r.bottom < 0 || r.top > window.innerHeight || r.right < 0 || r.left > window.innerWidth);
    }
    void page;

    if (document.documentElement) visit(document.documentElement, false, false);
    return { entries: out, limited: visited > MAX_WALK };
  }

  function pageState(): SnapshotPage {
    return {
      url: location.href,
      title: document.title,
      vw: window.innerWidth,
      vh: window.innerHeight,
      sy: Math.round(window.scrollY),
      sh: document.documentElement ? document.documentElement.scrollHeight : 0,
    };
  }

  function candidates(filter?: string): CandidateResult {
    const { entries, limited } = walk({ filter: filter === 'all' ? 'all' : 'interactive' });
    const list: Candidate[] = entries.map((e) => e.candidate);
    return { page: pageState(), entries: list, limited, dialog: '' };
  }

  function assign(pairs: Array<[string, string]>): boolean {
    for (const [ref, key] of pairs) {
      try {
        st.refs.set(ref, elementByKey(key));
      } catch {
        // the element went away between the listing and the assign
      }
    }
    return true;
  }

  function summarize(el: Element | null): string {
    if (!el) return 'nothing';
    const cls =
      typeof (el as HTMLElement).className === 'string' && (el as HTMLElement).className.trim()
        ? `.${(el as HTMLElement).className.trim().split(/\s+/)[0]}`
        : '';
    const text = cut(clean((el as HTMLElement).innerText || el.textContent), 40);
    return `<${el.tagName.toLowerCase()}${el.id ? `#${el.id}` : ''}${cls}>${text ? ` ${JSON.stringify(text)}` : ''}`;
  }

  function clippedByScroller(el: Element, r: DOMRect): boolean {
    for (let p = el.parentElement; p && p !== el.ownerDocument.body; p = p.parentElement) {
      const cs = getComputedStyle(p);
      if (!/(auto|scroll|hidden)/.test(cs.overflowY + cs.overflowX)) continue;
      if (p.scrollHeight <= p.clientHeight + 1 && p.scrollWidth <= p.clientWidth + 1) continue;
      const pr = p.getBoundingClientRect();
      if (r.top < pr.top - 1 || r.bottom > pr.bottom + 1 || r.left < pr.left - 1 || r.right > pr.right + 1) return true;
    }
    return false;
  }

  interface Center {
    x: number;
    y: number;
    w: number;
    h: number;
    ok: boolean;
    hit: string | null;
    label: string;
  }

  function centerOf(el: Element, scroll: boolean): Center {
    let r = el.getBoundingClientRect();
    const view = el.ownerDocument.defaultView ?? window;
    if (scroll && (r.top < 0 || r.left < 0 || r.bottom > view.innerHeight || r.right > view.innerWidth || clippedByScroller(el, r))) {
      el.scrollIntoView({ block: 'center', inline: 'center', behavior: 'instant' as ScrollBehavior });
      r = el.getBoundingClientRect();
    }
    const lx = r.left + r.width / 2;
    const ly = r.top + r.height / 2;
    let x = lx;
    let y = ly;
    let win: Window = view;
    while (win && win !== window && win.frameElement) {
      const fr = (win.frameElement as HTMLElement).getBoundingClientRect();
      x += fr.left;
      y += fr.top;
      win = win.parent as Window;
    }
    const root = el.getRootNode() as Document | ShadowRoot;
    const rootEl = (root as Document).elementFromPoint ? (root as Document) : el.ownerDocument;
    const hit = rootEl.elementFromPoint(lx, ly);
    const ok = !!hit && (hit === el || el.contains(hit) || hit.contains(el));
    return { x, y, w: r.width, h: r.height, ok, hit: ok ? null : summarize(hit), label: summarize(el) };
  }

  function center(ref: string): Center {
    return centerOf(elementByRef(ref), true);
  }

  function hit(ref: string): Center {
    return centerOf(elementByRef(ref), false);
  }

  function reveal(ref: string): Center {
    const el = elementByRef(ref);
    el.scrollIntoView({ block: 'center', inline: 'center', behavior: 'instant' as ScrollBehavior });
    return centerOf(el, false);
  }

  function jsClick(ref: string): boolean {
    (elementByRef(ref) as HTMLElement).click();
    return true;
  }

  function focus(ref: string): boolean {
    const el = elementByRef(ref) as HTMLElement;
    el.scrollIntoView({ block: 'center', behavior: 'instant' as ScrollBehavior });
    el.focus({ preventScroll: true });
    return el.ownerDocument.activeElement === el;
  }

  function selectAll(ref?: string): boolean {
    const el = (ref ? elementByRef(ref) : document.activeElement) as HTMLElement | null;
    if (!el) return false;
    if (el.tagName === 'INPUT' || el.tagName === 'TEXTAREA') {
      el.focus();
      (el as HTMLInputElement).select();
      return true;
    }
    if (el.isContentEditable) {
      el.focus();
      const sel = el.ownerDocument.getSelection();
      const range = el.ownerDocument.createRange();
      range.selectNodeContents(el);
      sel?.removeAllRanges();
      sel?.addRange(range);
      return true;
    }
    return false;
  }

  function selectOption(ref: string, value: string): string {
    const el = elementByRef(ref) as HTMLSelectElement;
    const v = String(value);
    const opts = Array.from(el.options);
    const lower = v.toLowerCase();
    const option =
      opts.find((x) => x.value === v) ||
      opts.find((x) => clean(x.text) === v) ||
      opts.find((x) => clean(x.text).toLowerCase().includes(lower));
    if (!option) {
      throw new Error(
        `option ${JSON.stringify(v)} not found; options: ${opts
          .map((x) => clean(x.text))
          .slice(0, 40)
          .join(' | ')}`,
      );
    }
    el.focus();
    el.value = option.value;
    el.dispatchEvent(new Event('input', { bubbles: true }));
    el.dispatchEvent(new Event('change', { bubbles: true }));
    return `selected=${JSON.stringify(clean(option.text))}`;
  }

  function fieldInfo(ref: string): { kind: string; label: string; masked?: boolean; checked?: boolean } {
    const el = elementByRef(ref);
    const tag = el.tagName;
    const label = cut(nameOf(el), 60);
    if (tag === 'SELECT') return { kind: 'select', label };
    if (tag === 'TEXTAREA') return { kind: 'text', label };
    if (tag === 'INPUT') {
      const ty = ((el as HTMLInputElement).type || 'text').toLowerCase();
      if (ty === 'checkbox' || ty === 'radio') return { kind: 'toggle', label, checked: (el as HTMLInputElement).checked };
      if (ty === 'file') return { kind: 'file', label };
      if (/^(button|submit|reset|image|hidden)$/.test(ty)) return { kind: 'other', label };
      return { kind: 'text', label, masked: ty === 'password' };
    }
    if ((el as HTMLElement).isContentEditable) return { kind: 'editable', label };
    const role = roleOf(el);
    if (role === 'checkbox' || role === 'switch' || role === 'radio' || role === 'menuitemcheckbox') {
      return { kind: 'toggle', label, checked: el.getAttribute('aria-checked') === 'true' };
    }
    return { kind: 'other', label };
  }

  function valueOf(ref: string): string | boolean {
    const el = elementByRef(ref) as HTMLInputElement;
    if (el.tagName === 'SELECT') {
      const sel = el as unknown as HTMLSelectElement;
      return sel.selectedOptions?.[0] ? clean(sel.selectedOptions[0].text) : '';
    }
    if (el.tagName === 'INPUT' && /^(checkbox|radio)$/i.test(el.type)) return el.checked;
    if (el.tagName === 'INPUT' || el.tagName === 'TEXTAREA') return el.value;
    return clean((el as unknown as HTMLElement).innerText);
  }

  function setValue(ref: string, value: string): string {
    const el = elementByRef(ref) as HTMLInputElement | HTMLTextAreaElement;
    const proto = el.tagName === 'TEXTAREA' ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
    const desc = Object.getOwnPropertyDescriptor(proto, 'value');
    el.focus();
    if (desc?.set) desc.set.call(el, String(value));
    else el.value = String(value);
    el.dispatchEvent(new Event('input', { bubbles: true }));
    el.dispatchEvent(new Event('change', { bubbles: true }));
    return el.value;
  }

  let activeBlur: Element | null = null;

  function blurActive(): boolean {
    const a = document.activeElement as HTMLElement | null;
    if (a && a !== document.body && typeof a.blur === 'function') a.blur();
    return true;
  }

  function scrollInfo(): { scrollY: number; scrollHeight: number; viewportHeight: number } {
    return {
      scrollY: Math.round(window.scrollY),
      scrollHeight: document.documentElement ? document.documentElement.scrollHeight : 0,
      viewportHeight: window.innerHeight,
    };
  }

  function scrollBy(deltaX: number, deltaY: number): { scrollY: number; scrollHeight: number; viewportHeight: number } {
    window.scrollBy({ left: deltaX, top: deltaY, behavior: 'instant' as ScrollBehavior });
    return scrollInfo();
  }

  function scrollRef(ref: string): { scrollY: number; scrollHeight: number; viewportHeight: number } {
    elementByRef(ref).scrollIntoView({ block: 'center', inline: 'center', behavior: 'instant' as ScrollBehavior });
    return scrollInfo();
  }

  function text(maxChars?: number): {
    page: SnapshotPage;
    text: string;
    truncated: boolean;
    frames: string[];
  } {
    const limit = maxChars && maxChars > 0 ? maxChars : 30000;
    const parts: string[] = [];
    const frames: string[] = [];
    parts.push(cleanish(document.body ? (document.body as HTMLElement).innerText : ''));
    for (const img of Array.from(document.images)) {
      const alt = clean(img.getAttribute('alt'));
      if (alt) parts.push(`[image: ${alt}]`);
    }
    for (const frame of Array.from(document.querySelectorAll('iframe'))) {
      let doc: Document | null = null;
      try {
        doc = (frame as HTMLIFrameElement).contentDocument;
      } catch {
        doc = null;
      }
      if (doc?.body) {
        parts.push(cleanish(doc.body.innerText));
      } else {
        let host = '';
        try {
          host = new URL((frame as HTMLIFrameElement).src, location.href).host;
        } catch {
          host = '';
        }
        if (host) frames.push(host);
      }
    }
    let out = parts.filter(Boolean).join('\n');
    let truncated = false;
    if (out.length > limit) {
      out = out.slice(0, limit);
      truncated = true;
    }
    return { page: pageState(), text: out, truncated, frames };
  }

  function cleanish(s: string): string {
    return String(s ?? '')
      .replace(/[ \t]+/g, ' ')
      .replace(/\n{3,}/g, '\n\n')
      .trim();
  }

  function findText(find: string, context?: number, limit?: number): {
    count: number;
    text: string;
    page: SnapshotPage;
  } {
    const whole = text(2_000_000).text;
    const needle = String(find ?? '');
    const ctxLen = context && context > 0 ? context : 200;
    const max = limit && limit > 0 ? limit : 20;
    const lower = whole.toLowerCase();
    const lowerNeedle = needle.toLowerCase();
    const hits: string[] = [];
    let from = 0;
    let count = 0;
    while (hits.length < max) {
      const idx = lower.indexOf(lowerNeedle, from);
      if (idx < 0) break;
      count += 1;
      const start = Math.max(0, idx - ctxLen);
      const end = Math.min(whole.length, idx + needle.length + ctxLen);
      hits.push(`…${whole.slice(start, end).replace(/\s+/g, ' ')}…`);
      from = idx + needle.length;
    }
    return { count, text: hits.join('\n'), page: pageState() };
  }

  function locate(query: string, limit?: number): { count: number; text: string; hidden: string[]; page: SnapshotPage } {
    const tokens = clean(query).toLowerCase().split(' ').filter(Boolean);
    const { entries } = walk({ filter: 'all' });
    const max = limit && limit > 0 ? limit : 30;
    const hits = entries.filter((e) => e.candidate.key && tokens.every((t) => e.hay.includes(t)));
    const lines: string[] = [];
    for (const h of hits.slice(0, max)) {
      const c = h.candidate;
      const attrs = Object.entries(c.attrs)
        .filter(([, v]) => v !== undefined && v !== '' && v !== false)
        .map(([k, v]) => ` ${k}=${v === true ? 'true' : v}`)
        .join('');
      lines.push(`${c.key}|${c.role}|${c.name}|${attrs}`);
    }
    let hidden: string[] = [];
    if (!hits.length) {
      const isHidden = (el: Element): boolean => {
        for (let p: Element | null = el; p && p.nodeType === 1; p = p.parentElement) {
          const cs = getComputedStyle(p);
          if (cs.visibility === 'hidden' || cs.display === 'none' || Number(cs.opacity) === 0) return true;
        }
        return false;
      };
      hidden = Array.from(document.querySelectorAll('button,a[href],[role=button],[role=menuitem],[role=link]'))
        .filter((el) => {
          const hay = clean(
            `${el.getAttribute('aria-label') ?? ''} ${el.getAttribute('title') ?? ''} ${el.textContent ?? ''}`,
          ).toLowerCase();
          return tokens.every((t) => hay.includes(t)) && isHidden(el);
        })
        .slice(0, 5)
        .map((el) => cut(clean(el.getAttribute('aria-label') || el.getAttribute('title') || el.textContent), 60));
    }
    return { count: hits.length, text: lines.join('\n'), hidden, page: pageState() };
  }

  function check(opts: { text?: string; selector?: string; gone?: boolean }): { found: boolean } {
    const want = String(opts.text ?? '');
    const sel = String(opts.selector ?? '');
    let found = false;
    if (sel) {
      try {
        found = !!document.querySelector(sel);
      } catch {
        throw new Error(`selector ${JSON.stringify(sel)} is not valid CSS`);
      }
    } else if (want) {
      const body = cleanish(document.body ? (document.body as HTMLElement).innerText : '').toLowerCase();
      found = body.includes(want.toLowerCase());
      if (!found) {
        for (const frame of Array.from(document.querySelectorAll('iframe'))) {
          try {
            const doc = (frame as HTMLIFrameElement).contentDocument;
            if (doc?.body && cleanish(doc.body.innerText).toLowerCase().includes(want.toLowerCase())) {
              found = true;
              break;
            }
          } catch {
            // cross-origin frame: not searchable
          }
        }
      }
    }
    return { found: opts.gone ? !found : found };
  }

  function authWall(): { kind: string; signal: string; detail?: string } | null {
    const visiblePassword = Array.from(document.querySelectorAll('input[type=password]')).some((el) => isVisible(el));
    const captchaFrame = Array.from(
      document.querySelectorAll('iframe[src*="recaptcha"], iframe[src*="hcaptcha"], iframe[src*="turnstile"], iframe[src*="captcha"]'),
    ).some((el) => isVisible(el));
    const captchaField = Array.from(document.querySelectorAll('input')).some(
      (el) => isVisible(el) && /captcha|验证码/i.test(`${el.name} ${el.id} ${el.getAttribute('placeholder') ?? ''}`),
    );
    const otpField = Array.from(document.querySelectorAll('input')).some(
      (el) =>
        isVisible(el) &&
        (el.getAttribute('autocomplete') === 'one-time-code' ||
          /otp|one-?time|verif|sms-?code|验证码/i.test(`${el.name} ${el.id} ${el.getAttribute('placeholder') ?? ''}`)),
    );
    const buttons = Array.from(document.querySelectorAll('button,input[type=submit],a[role=button],button[type=submit]'));
    const signIn = buttons.some((el) => isVisible(el) && /sign ?in|log ?in|登录|登入|继续|continue/i.test(nameOf(el)));
    const signUp = buttons.some((el) => isVisible(el) && /sign ?up|register|create account|注册/i.test(nameOf(el)));

    if (visiblePassword && (captchaFrame || captchaField || signIn || otpField)) {
      const kind = captchaFrame || captchaField ? 'captcha' : otpField ? 'verify' : 'login';
      return { kind, signal: 'strong', detail: 'password field' };
    }
    if (captchaFrame || captchaField) return { kind: 'captcha', signal: 'strong', detail: 'captcha widget' };
    if (otpField && signIn) return { kind: 'verify', signal: 'strong', detail: 'verification code' };
    if (signUp && !signIn) return { kind: 'register', signal: 'strong', detail: 'sign-up form' };
    if (signIn) return { kind: 'login', signal: 'weak' };
    return null;
  }

  function frames(): Array<{ src: string; host: string; x: number; y: number; w: number; h: number }> {
    const out: Array<{ src: string; host: string; x: number; y: number; w: number; h: number }> = [];
    for (const frame of Array.from(document.querySelectorAll('iframe'))) {
      const r = frame.getBoundingClientRect();
      let host = '';
      try {
        host = new URL((frame as HTMLIFrameElement).src, location.href).host;
      } catch {
        host = '';
      }
      out.push({
        src: (frame as HTMLIFrameElement).src,
        host,
        x: Math.round(r.left),
        y: Math.round(r.top),
        w: Math.round(r.width),
        h: Math.round(r.height),
      });
    }
    return out;
  }

  function elementObject(ref: string): Element {
    return elementByRef(ref);
  }

  /** selector is a CSS path that names the element from the document root,
   * so CDP's DOM domain can find it (upload needs a file input's node). */
  function selector(ref: string): string {
    const el = elementByRef(ref);
    if (el.id) return `#${CSS.escape(el.id)}`;
    const parts: string[] = [];
    let cur: Element | null = el;
    while (cur && cur.nodeType === 1 && cur !== document.documentElement) {
      if (cur.id) {
        parts.unshift(`#${CSS.escape(cur.id)}`);
        break;
      }
      let part = cur.tagName.toLowerCase();
      const parent: Element | null = cur.parentElement;
      if (parent) {
        const same = Array.from(parent.children).filter((c) => c.tagName === cur!.tagName);
        if (same.length > 1) part += `:nth-of-type(${same.indexOf(cur) + 1})`;
      }
      parts.unshift(part);
      cur = cur.parentElement;
    }
    return parts.join(' > ');
  }

  function dialogState(): string {
    return '';
  }
  void activeBlur;
  void dialogState;

  (window as unknown as { __fb: unknown }).__fb = {
    v: 4,
    candidates,
    assign,
    center,
    hit,
    reveal,
    jsClick,
    focus,
    selectAll,
    selectOption,
    fieldInfo,
    valueOf,
    setValue,
    blurActive,
    scrollInfo,
    scrollBy,
    scrollRef,
    text,
    findText,
    locate,
    check,
    authWall,
    frames,
    elementObject,
    selector,
    metrics: pageState,
  };
}

install();
