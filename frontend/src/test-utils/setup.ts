import { afterAll, vi } from 'vitest'

// The Markdown renderer preloads its node components through dynamic imports
// its mounted hook does not await (vue-stream-markdown's bootstrap). A test
// file that mounts it can end before those imports resolve, and the import
// then lands in a torn-down jsdom: vitest reports it as an unhandled
// EnvironmentTeardownError and exits 1 with every test green. One hook per
// test file waits for whatever is still in flight (plan 446).
afterAll(() => vi.dynamicImportSettled())
