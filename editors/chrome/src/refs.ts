// The per-tab ref table: the refs a snapshot handed the model (eN) mapped back
// to the element key inside the document that produced them, plus the frame it
// came from. A navigation invalidates the whole table, and a stale ref is an
// error rather than a guess.
import { ERR, ToolError } from './protocol';

export interface RefTarget {
  frameId: number;
  key: string;
}

export class RefTable {
  private readonly map = new Map<string, RefTarget>();
  private readonly byKey = new Map<string, string>();
  private seq = 0;

  /** assign gives every key of one frame a ref, in the order the snapshot
   * listed them, and returns the pairs as [ref, key]. An element that already
   * has a ref keeps it, so locating it again does not move its number. */
  assign(frameId: number, keys: string[]): Array<[string, string]> {
    const pairs: Array<[string, string]> = [];
    for (const key of keys) {
      const known = this.byKey.get(`${frameId}:${key}`);
      if (known) {
        pairs.push([known, key]);
        continue;
      }
      this.seq += 1;
      const ref = `e${this.seq}`;
      this.map.set(ref, { frameId, key });
      this.byKey.set(`${frameId}:${key}`, ref);
      pairs.push([ref, key]);
    }
    return pairs;
  }

  /** resolve finds the element behind a ref. A ref from before the last
   * navigation (or unknown) is STALE_REF: the model takes a new snapshot. */
  resolve(ref: string): RefTarget {
    const key = String(ref ?? '')
      .trim()
      .replace(/^\[|\]$/g, '');
    const target = this.map.get(key);
    if (!target) {
      throw new ToolError(
        ERR.STALE_REF,
        `ref ${key || '(empty)'} is not from the current page (it navigated or the snapshot is old)`,
        'call browser snapshot again and use a ref from it',
      );
    }
    return target;
  }

  /** invalidate drops every ref: the document they named is gone. The
   * numbering starts over, so a fresh snapshot always lists e1 first. */
  invalidate(): void {
    this.map.clear();
    this.byKey.clear();
    this.seq = 0;
  }

  get size(): number {
    return this.map.size;
  }
}
