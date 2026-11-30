#!/usr/bin/env bash
# One door for the whole plugin: the extension host (typecheck/test/compile) and
# the webview (vue-tsc/vitest/build). The packager and CI both call this.
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd)"
pkg="$root/editors/vscode"
( cd "$root/frontend" && corepack pnpm install --frozen-lockfile \
  && corepack pnpm --filter @forebrain/vscode-webview typecheck \
  && corepack pnpm --filter @forebrain/vscode-webview test \
  && corepack pnpm --filter @forebrain/vscode-webview build )
cd "$pkg"
if [ -f package-lock.json ]; then npm ci --no-audit --no-fund; else npm install --no-audit --no-fund; fi
npm run typecheck
npm test
npm run compile
echo "vscode ext verified"
