#!/usr/bin/env bash
# Builds editors/vscode into a VSIX under editors/vscode/out/ (git-ignored).
# The build runs outside the package directory so no stray .vsix is packaged
# into the next one; vsce is pinned to the version the sibling script uses.
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd)"
pkg="$root/editors/vscode"
# The whole plugin is verified before anything is packaged: the webview's
# typecheck/test/build and the extension host's typecheck/test/compile, so a
# VSIX never ships on a red baseline.
bash "$root/scripts/verify-vscode-ext.sh"
cd "$pkg"
mkdir -p "$pkg/out"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
version="$(node -p "require('./package.json').version")"
vsix="forebrain-vscode-$version.vsix"
npx --yes @vscode/vsce@2.32.0 package --allow-missing-repository --out "$tmp/$vsix"
mv -f "$tmp/$vsix" "$pkg/out/$vsix"
echo "built $pkg/out/$vsix"