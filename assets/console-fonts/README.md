# `assets/console-fonts` — the font the TUI's icons need in a classic console window

`MapleMonoNormalNL-NF-CN-Regular.ttf` is the font the TUI (`pkg/tui`) puts a
classic Windows console window (conhost — the window `powershell.exe` or
`cmd.exe` opens) on while the TUI runs, so that the magnifier in front of a
picker's filter is a magnifier and the Chinese, Japanese and Korean text on
the same screen stays legible.

It has to be one font, and it has to be this kind of font, because of three
things conhost does:

- it draws the whole window with **one** font and falls back to nothing: a
  glyph the font lacks is a box, whatever else is installed;
- none of the fonts it offers have the Nerd Font glyphs (its stock NSimSun,
  Consolas, Lucida Console and Cascadia Mono do not), and no Nerd Font has the
  CJK text a console on a Chinese, Japanese or Korean system shows;
- on such a system it offers a TrueType font at all only when GDI enumerates
  it with an East-Asian charset, which is why the Nerd Fonts are not in its
  list there in the first place.

Maple Mono Normal NL NF CN satisfies all three: its Latin is Maple Mono (the
NL variant, without ligatures), it carries the Nerd Font icons at their
codepoints, its hanzi are a full two cells wide as a console expects, and it
declares code pages 932/936/950. the TUI switches the window to it at
the text size it had and puts the previous font back when the TUI exits;
`FOREBRAIN_CONSOLE_FONT_OFF=1` turns that off.

| File | Font | Source | Version | Licence | SHA256 |
|------|------|--------|---------|---------|--------|
| `MapleMonoNormalNL-NF-CN-Regular.ttf` | Maple Mono Normal NL NF CN (Regular) | GitHub `subframe7536/maple-font` release asset `MapleMonoNormalNL-NF-CN.zip`, member of the same name | 7.9 | SIL OFL 1.1 (`LICENSE.txt` here) | `446ba8586f8c99fc044da4b64b114028799c774cd07112b5cb7027bb551192f0` |

## Provenance

[Maple Mono](https://github.com/subframe7536/maple-font) is published under the
**SIL Open Font License 1.1**; the release archive carries `LICENSE.txt`, which
is committed here unchanged. The font is used unmodified — it is the Regular
weight, extracted from the archive byte for byte. Its own README records the
licences of the icon sets Nerd Fonts patches in (Font Awesome, Material Design,
Devicons and the rest, all permissive) and of the CJK source it merges.

## Where it ships

It rides beside the binary as the `console-fonts` asset (`llm.assetEntries`),
and **only with a Windows binary**: `InstallAssetsFor` skips the entry for any
other target, so a Linux or macOS package does not carry it. On Windows it is
installed for the user — never needing an administrator — by

- `forebrain assets console-font`, which the npm package's `postinstall`
  (`npm/bin/install-console-font.js`) runs, and
- the TUI itself on first use (`tui.InstallConsoleFont`).

A console window builds its list of selectable fonts when it opens, which is
why the install-time step exists: a font installed while a window is already
open is one only the next window can switch to, and the TUI reports that
honestly (a plain `/` marks the filter there) rather than drawing a box.

## Refreshing it

```sh
scripts/fetch-console-fonts.sh
```

The font itself is **not committed** (the same rule as `assets/fonts/` and
`third_party/libtokenizers/`): only the script, the pinned version and the
sha256 are. `FOREBRAIN_CONSOLE_FONT_URL` points the script at a mirror; the
sha256 decides what is accepted either way. `make build` runs it on Windows,
and `npm/scripts/build-platform-packages.{sh,ps1}` run it when a `windows/*`
target is built.
