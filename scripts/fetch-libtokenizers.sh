#!/usr/bin/env bash
# Fetch the static library every forebrain binary links.
#
# forebrain counts tokens through github.com/daulet/tokenizers, a cgo binding to
# the HuggingFace Rust `tokenizers` crate. That Go module ships no C archive: it
# is linked against a prebuilt `libtokenizers.a` (or one compiled from the Rust
# source). This script puts that archive where the build can find it, in-repo:
#
#   third_party/libtokenizers/<goos>_<goarch>/libtokenizers.a
#   third_party/libtokenizers/<goos>_<goarch>/.version   (the module version)
#
# The location is fixed and committed-adjacent (the archive itself is
# gitignored); pkg/llm/hftok/link.go points the cgo linker at it with ${SRCDIR},
# so any `go build` / `go test` in this checkout links with no environment
# variable. A build outside this checkout (the module cache carries no
# archive) must point CGO_LDFLAGS at a copy of the archive itself.
#
# Usage:
#   scripts/fetch-libtokenizers.sh [goos/goarch ...]
#
# With no arguments the host triple is fetched. Each argument is one target,
# e.g. `scripts/fetch-libtokenizers.sh darwin/arm64 linux/amd64`.
#
# Windows has no official prebuilt archive, so it is compiled here from the
# pinned Rust source with cargo (needs git, cargo, and the
# x86_64-pc-windows-gnu target, added automatically with rustup when present).
# The other targets download the pinned release asset and verify its sha256.
#
# The Windows archive also needs an import stub this script writes next to it:
# Rust's standard library uses the Windows 8 futex APIs (WaitOnAddress,
# WakeByAddressSingle, WakeByAddressAll) for its once-cells and thread parking,
# and a mingw-w64 whose kernel32 import library does not list them cannot
# resolve them — the link dies with "undefined reference to `WaitOnAddress'".
# The stub names them through the API set they live in
# (api-ms-win-core-synch-l1-2-0.dll), which every Windows 8 and later
# resolves, so the link works with any mingw-w64 and the binary carries the
# same imports the released Windows builds do.
#
# `FOREBRAIN_GITHUB_MIRROR` prefixes the release URL, for a network where
# github.com's asset host is unreachable: e.g.
#
#   FOREBRAIN_GITHUB_MIRROR=https://ghfast.top/ scripts/fetch-libtokenizers.sh linux/arm64
#
# Any mirror is fine — the pinned sha256 is what decides whether the bytes are
# the ones this version expects.
#
# Idempotent: a target whose archive already matches the version in go.mod is
# left alone, so a CI cache hit costs nothing.
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"
MODULE="github.com/daulet/tokenizers"
DEST_ROOT="$ROOT_DIR/third_party/libtokenizers"

die() { echo "fetch-libtokenizers: $*" >&2; exit 1; }

# Version comes from go.mod: the archive only needs to be replaced when that
# line changes, and a missing line means the dependency was never added.
version="$(awk -v m="$MODULE" '$1==m {print $2}' "$ROOT_DIR/go.mod")"
[ -n "$version" ] || die "$MODULE is not required in go.mod"

sha256() { # sha256 <file>
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print $1}'
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$1" | awk '{print $1}'
  else
    die "neither sha256sum nor shasum is available"
  fi
}

# The Rust crate version the Go module expects to link against. tokenizer.go
# declares `extern void tokenizers_version_<ver>(void);`, and the linker fails
# unless the archive exports exactly that symbol. Read it from the unpacked
# module so the check tracks the dependency instead of a hardcoded copy.
required_version_symbol() {
  local gofile
  gofile="$(go env GOMODCACHE)/$MODULE@$version/tokenizer.go"
  [ -f "$gofile" ] || return 0
  sed -n 's/.*extern void tokenizers_version_\([0-9_]*\)(void).*/\1/p' "$gofile" | head -1
}

# Confirm the archive exports the version symbol the Go module links against.
# A mismatch (or a truncated download) surfaces here, not as an opaque linker
# error deep in cgo.
verify_symbol() { # verify_symbol <archive>
  command -v nm >/dev/null 2>&1 || return 0
  local want sym out
  want="$(required_version_symbol)"
  [ -n "$want" ] || return 0
  sym="tokenizers_version_$want"
  # nm exits non-zero when the archive was built by a newer LLVM than the local
  # one, yet still prints the symbols it can read; capture stdout rather than
  # trusting the exit status (with pipefail a non-zero nm would look like a
  # missing symbol). Feed grep a here-string, not a pipe: grep -q stops at the
  # first match, and pipefail would read the resulting SIGPIPE as a failure.
  out="$(nm "$1" 2>/dev/null || true)"
  if ! grep -q -- "$sym" <<<"$out"; then
    die "$1 does not export $sym; the archive does not match $MODULE@$version"
  fi
}

# asset_and_sha <goos>/<goarch> -> echoes "<asset> <sha256>"; nonzero if unknown.
asset_and_sha() {
  case "$1" in
    darwin/arm64) echo "libtokenizers.darwin-arm64.tar.gz fb84b8b2e349a5952767ffe80ccd862fc44084de47f3b0cc3f0b7c9d4e649cf7" ;;
    darwin/amd64) echo "libtokenizers.darwin-x86_64.tar.gz 6239efe5a81fde8089ef2df8ae710366542b4e5deab6d8ecb74d7d1862db2ddb" ;;
    linux/amd64)  echo "libtokenizers.linux-amd64.tar.gz 72556cdca798dd4ea7cdaba308e5f0d68a8cb93b67c96edf485b7a0edd7b07f4" ;;
    linux/arm64)  echo "libtokenizers.linux-arm64.tar.gz e96545ad05930c26f51f63d932ee6d3bbd32bbed149e102c5290d587a2293067" ;;
    *) return 1 ;;
  esac
}

fetch_download() { # fetch_download <target> <dest>
  local target="$1" dest="$2" asset sha
  if ! read -r asset sha < <(asset_and_sha "$target"); then
    die "no known prebuilt archive for $target at $version; update the asset table in this script"
  fi
  local url="${FOREBRAIN_GITHUB_MIRROR:-}https://github.com/daulet/tokenizers/releases/download/$version/$asset"
  local tmp
  tmp="$(mktemp -d)"
  trap "rm -rf '$tmp'" RETURN
  echo "==> downloading $asset ($version)" >&2
  # The release download redirects to objects.githubusercontent.com, which some
  # networks block outright. Without a bound every attempt hangs on that
  # redirect until the OS gives up (minutes), and --retry multiplies it — which
  # is what made this step look like a hung build rather than a failed download.
  # A mirror prefix (FOREBRAIN_GITHUB_MIRROR, e.g. https://ghfast.top/) serves
  # the same asset from a reachable host; the sha256 check below is what says
  # the bytes are still the pinned ones, whoever served them.
  curl -fsSL --retry 3 --retry-all-errors \
    --connect-timeout 15 --max-time 600 \
    -o "$tmp/$asset" "$url" \
    || die "download failed: $url"
  local got
  got="$(sha256 "$tmp/$asset")"
  [ "$got" = "$sha" ] || die "$asset sha256 mismatch: got $got, want $sha"
  tar -xzf "$tmp/$asset" -C "$tmp"
  [ -f "$tmp/libtokenizers.a" ] || die "$asset has no libtokenizers.a"
  mv -f "$tmp/libtokenizers.a" "$dest"
}

fetch_build_windows() { # fetch_build_windows <dest>
  local dest="$1" triple=x86_64-pc-windows-gnu
  command -v git >/dev/null 2>&1 || die "git is required to build the Windows archive"
  command -v cargo >/dev/null 2>&1 || die "cargo (Rust) is required to build the Windows archive"
  if command -v rustup >/dev/null 2>&1; then
    rustup target add "$triple" || die "rustup target add $triple failed"
  fi
  local tmp
  tmp="$(mktemp -d)"
  trap "rm -rf '$tmp'" RETURN
  echo "==> building libtokenizers.a for $triple ($version)" >&2
  git clone --depth 1 --branch "$version" "https://github.com/daulet/tokenizers" "$tmp/src" \
    || die "git clone of $MODULE@$version failed"
  # On Windows (Git Bash) cargo may not find a C/C++ compiler for the GNU
  # target unless it is named; mingw's gcc/g++ satisfy it.
  # `case` because `[` does no glob matching, so a `[ ... = <glob> ]` test
  # never matches Git Bash's uname. `${arr[@]+"${arr[@]}"}` because bash 3.2
  # (macOS /bin/bash) treats an empty array as unbound under `set -u`, which
  # would abort a cross-fetch of the Windows archive from macOS.
  local extra_env=()
  case "$(uname -s)" in
    MINGW*|MSYS*|CYGWIN*) extra_env=(CC_x86_64_pc_windows_gnu=gcc CXX_x86_64_pc_windows_gnu=g++) ;;
  esac
  ( cd "$tmp/src" && env ${extra_env[@]+"${extra_env[@]}"} cargo build --release --locked -p tokenizers-ffi --target "$triple" ) \
    || die "cargo build for $triple failed"
  mv -f "$tmp/src/target/$triple/release/libtokenizers_ffi.a" "$dest"
}

# build_windows_import_stub writes the import library the Windows archive
# needs for the Windows 8 futex APIs. The stub is an import library, not a
# copy of the functions: the loader resolves them from the API set at run
# time, exactly as it does for the released binaries.
build_windows_import_stub() { # build_windows_import_stub <dir>
  local dir="$1"
  local dlltool
  dlltool="$(command -v dlltool || command -v x86_64-w64-mingw32-dlltool || true)"
  [ -n "$dlltool" ] || die "dlltool (mingw-w64 binutils) is required to build the Windows import stub"
  local def="$dir/winfutex.def"
  cat > "$def" <<'STUB'
LIBRARY api-ms-win-core-synch-l1-2-0.dll
EXPORTS
    WaitOnAddress
    WakeByAddressAll
    WakeByAddressSingle
STUB
  "$dlltool" -d "$def" -l "$dir/libwinfutex.a" \
    || die "dlltool could not build the Windows import stub at $dir/libwinfutex.a"
}

fetch_one() { # fetch_one <goos>/<goarch>
  local target="$1"
  local goos="${target%%/*}" goarch="${target##*/}"
  local dir="$DEST_ROOT/${goos}_${goarch}"
  local dest="$dir/libtokenizers.a" verfile="$dir/.version"
  mkdir -p "$dir"
  if [ "$goos" = "windows" ]; then
    # Every run writes the stub: it is tiny, and an archive cached before the
    # stub existed must still link.
    build_windows_import_stub "$dir"
  fi
  if [ -f "$dest" ] && [ -f "$verfile" ] && [ "$(cat "$verfile")" = "$version" ]; then
    echo "==> $target already at $version" >&2
    return 0
  fi
  case "$target" in
    windows/amd64) fetch_build_windows "$dest" ;;
    *) fetch_download "$target" "$dest" ;;
  esac
  verify_symbol "$dest"
  printf '%s\n' "$version" > "$verfile"
  echo "==> $target -> $dest" >&2
}

targets=("$@")
if [ "${#targets[@]}" -eq 0 ]; then
  targets=("$(go env GOOS)/$(go env GOARCH)")
fi

for target in "${targets[@]}"; do
  case "$target" in
    */*) ;;
    *) die "target \"$target\" must be <goos>/<goarch>" ;;
  esac
  fetch_one "$target"
done
