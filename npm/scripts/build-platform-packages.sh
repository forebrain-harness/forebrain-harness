#!/usr/bin/env bash
# Build per-platform npm packages for forebrain.
# Output: npm/dist/<pkg>/  (one dir per platform)
#   vendor/{triple}/bin/forebrain{,.exe}
#   vendor/{triple}/bin/dict/        (word-segmentation dictionary, read from
#                                     beside the binary; see scripts/install-dictionary.sh)
#   vendor/{triple}/bin/models.json  (model catalog, read from beside the
#                                     binary; see scripts/install-assets.sh)
#   vendor/{triple}/bin/tokenizers/  (bundled tokenizer files, read/installed
#                                     from beside the binary; see
#                                     scripts/install-assets.sh and
#                                     assets/tokenizers/README.md)
#   vendor/{triple}/bin/console-fonts/ (Windows only: the font the TUI's icons
#                                     need in a classic console window; see
#                                     scripts/fetch-console-fonts.sh)
#   vendor/{triple}/bin/browser-extension/ (the Chrome extension, copied into
#                                     the forebrain home by `forebrain browser
#                                     install`; built by `make chrome`)
#   package.json (with os/cpu fields)
#
# The web UI is rebuilt here by default (`make ui`) so every platform binary
# embeds the current frontend. Set FOREBRAIN_SKIP_UI_BUILD=1 to embed the
# pkg/gateway/dist already in the tree instead (the release pipeline does
# this: its tag carries the UI committed by the release PR).
# Every platform (including windows/amd64) is built with CGO_ENABLED=1 so the
# weixin silk voice decoder, sqlite, and other cgo features are always present.
# Cross-compiling therefore needs the matching C toolchain; this script honors
# FOREBRAIN_BUILD_TARGETS (default: only the host triple) so local dev does not
# need every C toolchain. For windows/amd64 cross-builds install mingw-w64
# (provides x86_64-w64-mingw32-gcc) or override FOREBRAIN_CC_WINDOWS_AMD64.
#
# Every target also links the tokenizers static library, fetched per target by
# scripts/fetch-libtokenizers.sh (called below). darwin/linux download a pinned
# prebuilt archive; windows/amd64 is compiled from the pinned Rust source, so a
# windows/amd64 build needs git, cargo, and the x86_64-pc-windows-gnu Rust
# target (added by the fetch script when rustup is present).
#
# Every target also links the PDFium native library (pkg/pdf), fetched per
# target by scripts/fetch-pdfium.sh (called below) and found at build time
# through PKG_CONFIG_PATH — so the build host needs pkg-config (the release
# matrix installs it; see .github/workflows/release.yml). The shared library
# (libpdfium.{dylib,so} / pdfium.dll) is copied into the package beside the
# binary and the binary is linked with an rpath that reaches it there
# (@loader_path on darwin, $ORIGIN on linux; Windows finds a DLL next to the
# .exe). The CJK fallback fonts are fetched once by
# scripts/fetch-pdfium-fonts.sh and ship as the "fonts" asset. The console font
# (scripts/fetch-console-fonts.sh) is fetched when a windows target is built
# and ships with it alone, as the "console-fonts" asset.
#
# The VS Code panel extension is packaged here too, by
# scripts/build-vscode-release-ext.sh (webview + host, with its own typecheck
# and tests): one VSIX per platform built above, each carrying that platform's
# vendor/ directory, under editors/vscode/out/. The host platform's VSIX is then
# installed into the local VS Code: one run of this script leaves this machine
# running what this checkout builds, extension included, and a run that could
# not install it fails instead of reporting a package nobody installed. A
# machine that must not touch VS Code (the release runners, a server) says so
# with FOREBRAIN_SKIP_VSCODE_EXT=1.
#
# The Chrome extension built above is installed into this machine's forebrain
# home too (`browser install --no-open`, run through the host platform's
# freshly built binary): a run refreshes the copy under
# <home>/browser-extension, the host link and the native-messaging manifests,
# so the browser loads what this checkout built. A machine that must not touch
# the local home (the release runners) says so with
# FOREBRAIN_SKIP_BROWSER_EXT=1.
#
# Env:
#   FOREBRAIN_VERSION            — package version (default: the VERSION file's content)
#   FOREBRAIN_BUILD_TARGETS      — space-separated targets (e.g. "darwin/arm64 linux/amd64 windows/amd64"); default = host
#   FOREBRAIN_SKIP_UI_BUILD      — set to 1 to skip the web UI rebuild and embed pkg/gateway/dist as-is
#   FOREBRAIN_SKIP_CHROME_BUILD  — set to 1 to reuse editors/chrome/dist as-is instead of
#                                  rebuilding the Chrome extension (`make chrome`)
#   FOREBRAIN_SKIP_VSCODE_EXT    — set to 1 to leave the VS Code extension alone (no VSIX, no install);
#                                  required on a machine with no VS Code CLI to install into
#   FOREBRAIN_SKIP_BROWSER_EXT   — set to 1 to leave the local browser extension install alone;
#                                  required on the release runners
#   FOREBRAIN_CC_WINDOWS_AMD64   — C compiler for windows/amd64 cross-build (default: x86_64-w64-mingw32-gcc)
#   FOREBRAIN_CC_LINUX_ARM64     — C compiler for linux/arm64 cross-build (default: aarch64-linux-gnu-gcc)
#   FOREBRAIN_CC_LINUX_AMD64     — C compiler override for linux/amd64 cross-build
#   FOREBRAIN_CC_DARWIN_ARM64    — C compiler override for darwin/arm64 cross-build
#   FOREBRAIN_CC_DARWIN_AMD64    — C compiler override for darwin/amd64 cross-build
#   VSCODE_EXTENSIONS_DIR        — where VS Code keeps installed extensions (default: ~/.vscode/extensions);
#                                  the install check reads the platform VSIX's vendor/ binary there

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
NPM_DIR="$(cd "$SCRIPT_DIR/.." && pwd)"
ROOT_DIR="$(cd "$NPM_DIR/.." && pwd)"

FOREBRAIN_VERSION="${FOREBRAIN_VERSION:-$(tr -d '[:space:]' < "$ROOT_DIR/VERSION")}"

DEFAULT_TARGET="$(go env GOOS)/$(go env GOARCH)"
TARGETS="${FOREBRAIN_BUILD_TARGETS:-$DEFAULT_TARGET}"

# In-tree subscription plugins are discovered here, so both bridges — the Go
# blank-import file and the frontend plugin registry — are fresh before the web
# UI and the binaries are built, even when the UI rebuild below is skipped.
"$ROOT_DIR/scripts/gen-subscription-plugins.sh"

if [ "${FOREBRAIN_SKIP_UI_BUILD:-}" = "1" ]; then
  [ -f "$ROOT_DIR/pkg/gateway/dist/index.html" ] || { echo "pkg/gateway/dist has no web UI build; run make ui first" >&2; exit 1; }
else
  echo "==> building the web UI (make ui)"
  make -C "$ROOT_DIR" ui || {
    echo "web UI build failed; fix the frontend build, or set FOREBRAIN_SKIP_UI_BUILD=1 to embed the existing pkg/gateway/dist" >&2
    exit 1
  }
  echo "==> web UI rebuilt into pkg/gateway/dist (gitignored; nothing to commit)"
fi

# The Chrome extension rides in every platform package: `forebrain browser
# install` copies it into the forebrain home from beside the binary.
# editors/chrome/dist is gitignored, so build it here the same way the web UI
# above is built, unless the caller says the tree already carries one.
if [ "${FOREBRAIN_SKIP_CHROME_BUILD:-}" = "1" ]; then
  [ -f "$ROOT_DIR/editors/chrome/dist/manifest.json" ] || { echo "editors/chrome/dist has no manifest.json; run make chrome first" >&2; exit 1; }
else
  echo "==> building the Chrome extension (make chrome)"
  make -C "$ROOT_DIR" chrome || {
    echo "Chrome extension build failed; fix editors/chrome, or set FOREBRAIN_SKIP_CHROME_BUILD=1 to reuse the existing editors/chrome/dist" >&2
    exit 1
  }
  echo "==> Chrome extension rebuilt into editors/chrome/dist (gitignored; nothing to commit)"
fi

DIST_DIR="$NPM_DIR/dist"
rm -rf "$DIST_DIR"
mkdir -p "$DIST_DIR"

# The CJK fallback fonts are one target-independent set; fetch them once so
# install-assets.sh (per target, below) ships them as the "fonts" asset.
"$ROOT_DIR/scripts/fetch-pdfium-fonts.sh"
# The console font ships with the windows packages alone, so only a run that
# builds one fetches it.
case " $TARGETS " in
  *" windows/"*) "$ROOT_DIR/scripts/fetch-console-fonts.sh" ;;
esac

triple_for() {
  case "$1" in
    darwin/arm64) echo aarch64-apple-darwin ;;
    darwin/amd64) echo x86_64-apple-darwin ;;
    linux/amd64)  echo x86_64-unknown-linux-gnu ;;
    linux/arm64)  echo aarch64-unknown-linux-gnu ;;
    windows/amd64) echo x86_64-pc-windows-gnu ;;
    *) return 1 ;;
  esac
}

pkg_name_for() {
  case "$1" in
    darwin/arm64) echo forebrain-darwin-arm64 ;;
    darwin/amd64) echo forebrain-darwin-x64 ;;
    linux/amd64)  echo forebrain-linux-x64 ;;
    linux/arm64)  echo forebrain-linux-arm64 ;;
    windows/amd64) echo forebrain-win32-x64 ;;
    *) return 1 ;;
  esac
}

npm_os_for() {
  case "${1%%/*}" in
    darwin) echo darwin ;;
    linux)  echo linux ;;
    windows) echo win32 ;;
    *) return 1 ;;
  esac
}

npm_cpu_for() {
  case "${1##*/}" in
    amd64) echo x64 ;;
    arm64) echo arm64 ;;
    *) return 1 ;;
  esac
}

build_target() {
  local target="$1"
  local goos="${target%%/*}"
  local goarch="${target##*/}"
  local triple pkg_short pkg_dir
  triple="$(triple_for "$target")"
  pkg_short="$(pkg_name_for "$target")"
  pkg_dir="$DIST_DIR/@forebrain-harness/$pkg_short"
  mkdir -p "$pkg_dir/vendor/$triple/bin"

  local bin_ext=""
  [ "$goos" = "windows" ] && bin_ext=".exe"

  # The release binary is built as `make build` builds it: -trimpath keeps the
  # build machine's paths out of it, and -s -w drop the symbol table and DWARF
  # debug info, which a user never reads (panic stack traces come from the
  # runtime's own tables and survive the strip).
  #
  # CGO is required on every platform (weixin silk voice decoding, sqlite, etc.).
  # When cross-compiling to a foreign OS we must point cgo at the matching C
  # toolchain; the host toolchain only works for native builds.
  # The cross C compiler is exported through a shell variable assignment, not
  # spliced into the command line: a CC value with spaces ("clang -arch
  # x86_64") must stay one assignment or the shell looks for a command named
  # "CC=clang -arch x86_64".
  local cc=
  local host_goos host_goarch
  host_goos="$(go env GOHOSTOS)"
  host_goarch="$(go env GOHOSTARCH)"
  if [ "$goos" != "$host_goos" ] || [ "$goarch" != "$host_goarch" ]; then
    case "$target" in
      windows/amd64) cc="${FOREBRAIN_CC_WINDOWS_AMD64:-x86_64-w64-mingw32-gcc}" ;;
      linux/amd64)   cc="${FOREBRAIN_CC_LINUX_AMD64:-}" ;;
      linux/arm64)   cc="${FOREBRAIN_CC_LINUX_ARM64:-aarch64-linux-gnu-gcc}" ;;
      darwin/arm64)  cc="${FOREBRAIN_CC_DARWIN_ARM64:-}" ;;
      darwin/amd64)  cc="${FOREBRAIN_CC_DARWIN_AMD64:-}" ;;
    esac
  fi

  echo "==> building $target ($triple)"
  "$ROOT_DIR/scripts/fetch-libtokenizers.sh" "$target"
  # PDFium links through `// #cgo pkg-config: pdfium`, so the build needs the
  # target's pdfium.pc on PKG_CONFIG_PATH. The shared library also ships beside
  # the binary; an rpath that reaches the binary's own directory makes the
  # package work wherever it is unpacked.
  "$ROOT_DIR/scripts/fetch-pdfium.sh" "$target"
  local pdfium_dir="$ROOT_DIR/third_party/pdfium/${goos}_${goarch}"
  local pdfium_rpath= pdfium_lib_glob=
  case "$goos" in
    darwin) pdfium_rpath='-Wl,-rpath,@loader_path'; pdfium_lib_glob="libpdfium.dylib" ;;
    linux)  pdfium_rpath='-Wl,-rpath,$ORIGIN';      pdfium_lib_glob="libpdfium.so" ;;
    windows) pdfium_lib_glob="pdfium.dll" ;;
  esac
  (
    cd "$ROOT_DIR"
    CC="$cc" CGO_ENABLED=1 GOOS="$goos" GOARCH="$goarch" \
      PKG_CONFIG_PATH="$pdfium_dir" \
      CGO_LDFLAGS="$pdfium_rpath" \
      go build \
        -trimpath \
        -tags fts5 \
        -ldflags "-s -w -X github.com/forebrain-harness/forebrain-harness/pkg/home.Version=v$FOREBRAIN_VERSION" \
        -o "$pkg_dir/vendor/$triple/bin/forebrain${bin_ext}" \
        ./cmd/forebrain
  )
  chmod +x "$pkg_dir/vendor/$triple/bin/forebrain${bin_ext}" || true
  # The PDFium shared library rides beside the binary (darwin/linux in lib/,
  # windows in bin/), which is where the rpath above — or the Windows loader —
  # looks for it.
  local pdfium_src="$pdfium_dir/lib/$pdfium_lib_glob"
  [ "$goos" = "windows" ] && pdfium_src="$pdfium_dir/bin/$pdfium_lib_glob"
  cp "$pdfium_src" "$pkg_dir/vendor/$triple/bin/"
  # The dictionary, the model catalog and the CJK fonts ship in the same package
  # as the binary, so one install puts them all where forebrain reads them. The
  # target is named so the console font rides with the windows package alone.
  "$ROOT_DIR/scripts/install-dictionary.sh" "$pkg_dir/vendor/$triple/bin"
  "$ROOT_DIR/scripts/install-assets.sh" "$pkg_dir/vendor/$triple/bin" "$goos"
  # The Chrome extension rides in the same package: `forebrain browser install`
  # copies it into the forebrain home from beside the binary when --from is not
  # given. It is platform independent and built once by `make chrome`.
  local ext_dir="$ROOT_DIR/editors/chrome/dist"
  if [ ! -f "$ext_dir/manifest.json" ]; then
    echo "build-platform-packages: editors/chrome/dist has no manifest.json — run \`make chrome\` first" >&2
    exit 1
  fi
  mkdir -p "$pkg_dir/vendor/$triple/bin/browser-extension"
  cp -R "$ext_dir/." "$pkg_dir/vendor/$triple/bin/browser-extension/"
  # A package that cannot search memory is a package to reject here, not a
  # failure for the user to discover later. The dictionaries ship beside the
  # binary (above); the runtime seeds them into the forebrain home on first
  # need, which is what makes every later binary sharing that home search.
  ( cd "$ROOT_DIR" && go run ./cmd/installdict -verify "$pkg_dir/vendor/$triple/bin" )

  cat >"$pkg_dir/package.json" <<JSON
{
  "name": "@forebrain-harness/$pkg_short",
  "version": "$FOREBRAIN_VERSION",
  "description": "forebrain native binary for $target",
  "license": "Apache-2.0",
  "os": ["$(npm_os_for "$target")"],
  "cpu": ["$(npm_cpu_for "$target")"],
  "files": ["vendor/"],
  "repository": {
    "type": "git",
    "url": "https://github.com/forebrain-harness/forebrain-harness.git"
  }
}
JSON
}

# The model catalog is regenerated from the local models.dev snapshot when the
# developer has one (assets/catalog.json, gitignored): that snapshot is the only
# refresh path there is, and a package build is the moment the shipped data has
# to match it. A checkout without the snapshot — CI and the release matrix —
# skips the step and ships the committed assets/models.json unchanged.
if [ -f "$ROOT_DIR/assets/catalog.json" ]; then
  echo "==> regenerating the model catalog from assets/catalog.json"
  "$ROOT_DIR/scripts/merge-catalog-into-models.sh" "$ROOT_DIR/assets/catalog.json" || {
    echo "model catalog regeneration failed; fix the snapshot, or remove assets/catalog.json to ship the committed models.json" >&2
    exit 1
  }
else
  echo "==> no models.dev snapshot (assets/catalog.json); shipping the committed assets/models.json"
fi

for target in $TARGETS; do
  build_target "$target"
done

# The Chrome extension built above is installed into this machine's forebrain
# home from the host platform's freshly built binary: `browser install
# --no-open` refreshes <home>/browser-extension, the host link and the
# native-messaging manifests, leaving the browser loading what this checkout
# built (the extension's copy beside the binary is the one in the package).
if [ "${FOREBRAIN_SKIP_BROWSER_EXT:-}" = "1" ]; then
  echo "==> leaving the browser extension alone (FOREBRAIN_SKIP_BROWSER_EXT=1)"
else
  HOST_GOOS="$(go env GOOS)"
  HOST_GOARCH="$(go env GOARCH)"
  HOST_TARGET="$HOST_GOOS/$HOST_GOARCH"
  HOST_BIN="$DIST_DIR/@forebrain-harness/$(pkg_name_for "$HOST_TARGET")/vendor/$(triple_for "$HOST_TARGET")/bin/forebrain"
  [ "$HOST_GOOS" = "windows" ] && HOST_BIN="$HOST_BIN.exe"
  if [ ! -x "$HOST_BIN" ]; then
    echo "==> no $HOST_TARGET binary was produced ($HOST_BIN): name this platform in FOREBRAIN_BUILD_TARGETS" >&2
    exit 1
  fi
  echo "==> installing the Chrome extension into the forebrain home"
  "$HOST_BIN" browser install --no-open
fi

# The extension is packaged by its own script (it owns the webview build, the
# host/webview gates and the vendor staging), never by a second copy of that
# logic here: it turns the packages built above into one VSIX per platform, each
# carrying its own binary. The host platform's VSIX then goes into this
# machine's VS Code, and the run checks that what landed is that platform
# package — a version match alone would also accept the small dev VSIX, which
# runs whatever `forebrain` is on PATH.
if [ "${FOREBRAIN_SKIP_VSCODE_EXT:-}" = "1" ]; then
  echo "==> leaving the VS Code extension alone (FOREBRAIN_SKIP_VSCODE_EXT=1)"
else
  echo "==> packaging the VS Code extension per platform"
  "$ROOT_DIR/scripts/build-vscode-release-ext.sh" --from "$DIST_DIR"
  EXT_VERSION="$(node -p "require('$ROOT_DIR/editors/vscode/package.json').version")"
  HOST_TARGET="$(node -p "process.platform + '-' + process.arch")"
  VSIX="$ROOT_DIR/editors/vscode/out/forebrain-vscode-$EXT_VERSION-$HOST_TARGET.vsix"
  if [ ! -f "$VSIX" ]; then
    echo "==> no $HOST_TARGET VSIX was produced ($VSIX): name this platform in FOREBRAIN_BUILD_TARGETS" >&2
    exit 1
  fi
  if ! command -v code >/dev/null 2>&1; then
    echo "==> no VS Code CLI on PATH, so nothing could be installed; set FOREBRAIN_SKIP_VSCODE_EXT=1 to mean that on purpose" >&2
    exit 1
  fi
  echo "==> installing $VSIX into VS Code"
  code --install-extension "$VSIX" --force
  if ! code --list-extensions --show-versions | grep -ixq "forebrain.forebrain-vscode@$EXT_VERSION"; then
    echo "==> VS Code does not list forebrain.forebrain-vscode@$EXT_VERSION after installing it" >&2
    exit 1
  fi
  EXT_DIR="${VSCODE_EXTENSIONS_DIR:-$HOME/.vscode/extensions}/forebrain.forebrain-vscode-$EXT_VERSION"
  if [ -d "$EXT_DIR" ]; then
    VENDOR_BIN="$(ls -d "$EXT_DIR"/vendor/*/bin/forebrain* 2>/dev/null | head -1 || true)"
    if [ -z "$VENDOR_BIN" ]; then
      echo "==> $EXT_DIR carries no vendor/ binary: an older package is still installed" >&2
      exit 1
    fi
    echo "==> installed: forebrain.forebrain-vscode@$EXT_VERSION, running $(echo "$VENDOR_BIN" | sed "s|^$EXT_DIR/||") (reload the window to pick it up)"
  else
    echo "==> installed: forebrain.forebrain-vscode@$EXT_VERSION (reload the window to pick it up); vendor/ not checked: no $EXT_DIR here"
  fi
fi

echo "==> done. packages under $DIST_DIR"
ls -1 "$DIST_DIR/@forebrain-harness" 2>/dev/null || true
