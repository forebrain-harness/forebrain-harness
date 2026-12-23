#!/usr/bin/env bash
# Fetch the console font the TUI's icons need in a classic Windows console
# window.
#
# The legacy console (conhost) draws a whole window with one font and falls
# back to nothing: a glyph the font lacks is a box. The magnifier in front of a
# picker's filter is a Nerd Font glyph, and no font Windows offers for a
# console has it — nor has any Nerd Font the Chinese, Japanese or Korean text
# a console there shows, and on such a system conhost only offers a font GDI
# enumerates with an East-Asian charset at all. The one font that satisfies all
# of that is a Nerd Font with CJK glyphs built in, and Maple Mono NL NF CN is
# one: its Latin is Maple Mono (the NL variant, without ligatures), it carries
# the Nerd Font icons, and its hanzi are a full two cells wide as a console
# expects them.
#
# the TUI (pkg/tui) installs it for the user and switches the console window
# to it while it runs; it rides beside the binary as the "console-fonts"
# asset (Windows targets only).
#
# Upstream: https://github.com/subframe7536/maple-font (SIL OFL 1.1). The
# release archive named below holds every weight; the Regular is the one
# shipped, and its sha256 is what decides whether the bytes are the ones
# expected.
#
# The font itself is NOT committed (like assets/fonts/); the script, the
# pinned version and the sha256 are. See assets/console-fonts/README.md.
#
# Env:
#   FOREBRAIN_CONSOLE_FONT_URL — the archive's URL (a mirror); the sha256
#                                still decides what is accepted
#
# Idempotent: a file whose sha256 already matches is left alone, so a CI cache
# hit costs nothing.
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"
DEST_DIR="$ROOT_DIR/assets/console-fonts"

VERSION="7.9"
ARCHIVE="MapleMonoNormalNL-NF-CN.zip"
MEMBER="MapleMonoNormalNL-NF-CN-Regular.ttf"
DEST="MapleMonoNormalNL-NF-CN-Regular.ttf"
SHA256="446ba8586f8c99fc044da4b64b114028799c774cd07112b5cb7027bb551192f0"
URL="${FOREBRAIN_CONSOLE_FONT_URL:-https://github.com/subframe7536/maple-font/releases/download/v$VERSION/$ARCHIVE}"

die() { echo "fetch-console-fonts: $*" >&2; exit 1; }
log() { echo "==> $*" >&2; }

sha256() { # sha256 <file>
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print $1}'
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$1" | awk '{print $1}'
  else
    die "neither sha256sum nor shasum is available"
  fi
}

command -v curl >/dev/null 2>&1 || die "curl is required"
command -v unzip >/dev/null 2>&1 || die "unzip is required"

out="$DEST_DIR/$DEST"
if [ -f "$out" ] && [ "$(sha256 "$out")" = "$SHA256" ]; then
  log "$DEST already at v$VERSION"
  exit 0
fi

tmp="$(mktemp -d)"
trap "rm -rf '$tmp'" EXIT
log "downloading $ARCHIVE"
curl -fsSL --retry 3 --retry-all-errors \
  --connect-timeout 15 --max-time 3600 \
  -o "$tmp/font.zip" "$URL" \
  || die "download failed: $URL"
unzip -p "$tmp/font.zip" "$MEMBER" > "$tmp/$DEST" \
  || die "$ARCHIVE does not contain $MEMBER"

got="$(sha256 "$tmp/$DEST")"
[ "$got" = "$SHA256" ] || die "$MEMBER sha256 mismatch: got $got, want $SHA256"

mkdir -p "$DEST_DIR"
mv -f "$tmp/$DEST" "$out"
log "$DEST -> $out"
