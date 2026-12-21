// Trusted (isTrusted=true) mouse and keyboard input through CDP's Input domain,
// plus typing text into whatever field is focused.
import * as cdp from './cdp';
import { keysToEvents } from './keys';

const BUTTON_MASK: Record<string, number> = { left: 1, right: 2, middle: 4 };

export async function moveTo(tabId: number, x: number, y: number): Promise<void> {
  await cdp.send(tabId, 'Input.dispatchMouseEvent', { type: 'mouseMoved', x, y, button: 'none' });
}

export async function clickAt(
  tabId: number,
  x: number,
  y: number,
  opts: { button?: string; clickCount?: number } = {},
): Promise<void> {
  const button = opts.button ?? 'left';
  const clickCount = opts.clickCount ?? 1;
  await moveTo(tabId, x, y);
  for (let i = 1; i <= clickCount; i += 1) {
    await cdp.send(tabId, 'Input.dispatchMouseEvent', {
      type: 'mousePressed',
      x,
      y,
      button,
      buttons: BUTTON_MASK[button] ?? 1,
      clickCount: i,
    });
    await cdp.send(tabId, 'Input.dispatchMouseEvent', {
      type: 'mouseReleased',
      x,
      y,
      button,
      buttons: 0,
      clickCount: i,
    });
  }
}

export async function wheel(tabId: number, x: number, y: number, deltaX: number, deltaY: number): Promise<void> {
  await cdp.send(tabId, 'Input.dispatchMouseEvent', { type: 'mouseWheel', x, y, deltaX, deltaY });
}

export async function insertText(tabId: number, text: string): Promise<void> {
  await cdp.send(tabId, 'Input.insertText', { text });
}

/** pressKeys types a key spec: "cmd+a Backspace", "Tab Tab Enter". */
export async function pressKeys(tabId: number, spec: string): Promise<void> {
  for (const event of keysToEvents(spec)) {
    await cdp.send(tabId, 'Input.dispatchKeyEvent', event as unknown as Record<string, unknown>);
  }
}
