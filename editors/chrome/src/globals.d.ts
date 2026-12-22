// The service worker's global scope. lib.dom.d.ts does not declare it (and
// @types/chrome does not either), so the members background.ts reaches through
// `sw.` are declared here. `self` itself is NOT redeclared: lib.dom.d.ts
// already declares `declare var self: Window & typeof globalThis`, and a second
// declaration is a TS2451/TS2403 error. background.ts widens it with
// `const sw = self as unknown as ServiceWorkerGlobalScope & typeof globalThis`.
interface ServiceWorkerGlobalScope {
  readonly clients: unknown;
  readonly registration: unknown;
  skipWaiting(): Promise<void>;
}
