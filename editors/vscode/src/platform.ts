/**
 * What this host's platform is called in the vendor directory the extension
 * ships (`vendor/<triple>/bin/`), and what the binary is named there.
 *
 * The table is a copy of `npm/bin/forebrain.js`'s platform packages, which
 * build the same layout; the host cannot import it (the extension bundle ships
 * without the npm launcher beside it), so `platform.test.ts` reads that file
 * back and fails when the two drift.
 */
export const VENDOR_TRIPLES: Readonly<Record<string, string>> = {
  'darwin-arm64': 'aarch64-apple-darwin',
  'darwin-x64': 'x86_64-apple-darwin',
  'linux-x64': 'x86_64-unknown-linux-gnu',
  'linux-arm64': 'aarch64-unknown-linux-gnu',
  'win32-x64': 'x86_64-pc-windows-gnu',
};

/** The vendor triple for a platform, or undefined when no vendor copy exists for it. */
export function vendorTriple(platform: NodeJS.Platform, arch: string): string | undefined {
  return VENDOR_TRIPLES[`${platform}-${arch}`];
}

/** The app server's file name: Windows keeps the `.exe`. */
export function binaryName(platform: NodeJS.Platform): string {
  return platform === 'win32' ? 'forebrain.exe' : 'forebrain';
}