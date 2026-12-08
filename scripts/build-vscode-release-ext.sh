#!/usr/bin/env bash
# Packages the VS Code extension as one platform-specific VSIX per platform,
# with that platform's forebrain binary inside it (vendor/<triple>/bin: the
# binary, libpdfium, tokenizers/, dict/, fonts/ and models.json — the same
# layout the npm platform packages ship). The extension is a product of its
# own: a reader installs it on a machine with no forebrain and downloads
# nothing.
#
#   scripts/build-vscode-release-ext.sh [--from <dir>]
#
# --from names where the platform packages are (default: npm/dist). Both
# layouts are found: <dir>/@forebrain-harness/forebrain-<target> for a local
# build, and <dir>/build-*/npm/dist/@forebrain-harness/forebrain-<target> for
# the release workflow's downloaded artifacts. A platform with no package is
# skipped and reported, so a machine that built only its own platform still
# gets its own VSIX.
#
# Output: editors/vscode/out/forebrain-vscode-<version>-<target>.vsix
# The staged editors/vscode/vendor/ directory exists only while this runs.
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd)"
pkg="$root/editors/vscode"
dist="$root/npm/dist"
while [ $# -gt 0 ]; do
  case "$1" in
    --from) dist="${2:?--from needs a directory}"; shift 2 ;;
    --from=*) dist="${1#--from=}"; shift ;;
    *) echo "usage: $0 [--from <dir>]" >&2; exit 2 ;;
  esac
done
[ -d "$dist" ] || { echo "==> no such directory: $dist" >&2; exit 1; }
dist="$(cd "$dist" && pwd)"

# The whole plugin is verified before anything is packaged: a VSIX never ships
# on a red baseline.
bash "$root/scripts/verify-vscode-ext.sh"

version="$(node -p "require('$(cygpath -m "$pkg/package.json" 2>/dev/null || printf %s "$pkg/package.json")').version")"
mkdir -p "$pkg/out"
tmp="$(mktemp -d)"
# The staged vendor directory is a build input, never a committed one: it is
# cleaned up even when a package step fails.
cleanup() { rm -rf "$tmp" "$pkg/vendor"; }
trap cleanup EXIT

# The five targets the release matrix builds, and the vendor triple each one
# ships — the table npm/bin/forebrain.js picks its platform package with.
triple_of() {
  case "$1" in
    darwin-arm64) echo aarch64-apple-darwin ;;
    darwin-x64)   echo x86_64-apple-darwin ;;
    linux-x64)    echo x86_64-unknown-linux-gnu ;;
    linux-arm64)  echo aarch64-unknown-linux-gnu ;;
    win32-x64)    echo x86_64-pc-windows-gnu ;;
    *) return 1 ;;
  esac
}

# The platform package for a target, in whichever layout --from holds.
package_of() {
  local target="$1" candidate
  for candidate in \
    "$dist/@forebrain-harness/forebrain-$target" \
    "$dist/npm/dist/@forebrain-harness/forebrain-$target" \
    "$dist"/build-*/npm/dist/@forebrain-harness/forebrain-"$target"
  do
    if [ -d "$candidate/vendor" ]; then
      printf '%s\n' "$candidate"
      return 0
    fi
  done
  return 1
}

host="$(node -p "process.platform + '-' + process.arch")"
built=0
for target in darwin-arm64 darwin-x64 linux-x64 linux-arm64 win32-x64; do
  if ! source_pkg="$(package_of "$target")"; then
    echo "==> $target: no platform package under $dist — no VSIX for it"
    continue
  fi
  triple="$(triple_of "$target")"
  binary="$triple/bin/forebrain"
  if [ "$target" = win32-x64 ]; then binary="$triple/bin/forebrain.exe"; fi
  rm -rf "$pkg/vendor"
  cp -R "$source_pkg/vendor" "$pkg/vendor"
  [ -f "$pkg/vendor/$binary" ] || { echo "==> $target: $source_pkg/vendor has no $binary" >&2; exit 1; }
  # upload-artifact does not keep file modes, so the binary is made executable
  # again here; vsce records whatever mode it finds.
  chmod +x "$pkg/vendor/$binary"
  # The binary is run from the tree it is about to be packaged from, which is
  # the one shape that matters: it sits in vendor/<triple>/bin with its
  # tokenizers, dict and models.json beside it, as it will in the installed
  # extension. Only the host's own package can be executed here.
  if [ "$target" = "$host" ]; then
    echo "==> $target: $( "$pkg/vendor/$binary" --version ) from vendor/$triple/bin"
  fi
  vsix="forebrain-vscode-$version-$target.vsix"
  ( cd "$pkg" && npx --yes @vscode/vsce@2.32.0 package --target "$target" --allow-missing-repository --out "$tmp/$vsix" )
  # A VSIX that lost its vendor copy is worse than no VSIX: read the listing
  # and look for the binary before it is kept.
  listing="$(unzip -l "$tmp/$vsix")"
  case "$listing" in
    *"extension/vendor/$binary"*) ;;
    *)
      echo "==> $target: $vsix carries no extension/vendor/$binary" >&2
      exit 1
      ;;
  esac
  mv -f "$tmp/$vsix" "$pkg/out/$vsix"
  echo "==> $target: $pkg/out/$vsix ($(du -h "$pkg/out/$vsix" | cut -f1))"
  built=$((built + 1))
done

if [ "$built" = 0 ]; then
  echo "==> nothing packaged: build a platform package first (npm/scripts/build-platform-packages.sh, or pass --from)" >&2
  exit 1
fi
echo "==> $built VSIX under $pkg/out"