#!/usr/bin/env node
// forebrain postinstall: put the console font in place on Windows.
//
// The TUI draws its icons with Nerd Font glyphs. A classic console window
// (conhost) draws with one font for the whole window and falls back to
// nothing, so the window has to be on a font that carries them; none of the
// fonts Windows offers for a console does, and forebrain ships one. A console
// window builds its list of selectable fonts when it opens and never rebuilds
// it, so installing at npm install time — before the window the TUI runs in
// is opened — is what makes the first run work. The TUI installs the font
// itself too, but one it installs then is one only the next window can use.
//
// The binary does the work (`forebrain assets console-font --quiet`): the
// copy, the per-user registration and the session-wide activation are
// Windows calls it already makes. A failure here is reported and swallowed:
// it must not fail an install over an icon, and the TUI falls back to a plain
// glyph where it cannot switch fonts.

import { spawnSync } from "node:child_process";
import process from "node:process";
import { binaryPath, resolvePlatformPackage } from "./forebrain.js";

function warn(msg) {
  process.stderr.write(`forebrain: ${msg}\n`);
}

function main() {
  if (process.platform !== "win32") return;

  let binary;
  try {
    binary = binaryPath(resolvePlatformPackage());
  } catch {
    // A platform package that did not install is the launcher's to report,
    // once, when it is first run.
    return;
  }
  const result = spawnSync(binary, ["assets", "console-font", "--quiet"], { stdio: "inherit" });
  if (result.error) {
    warn(`could not run the binary to install the console font: ${result.error.message}`);
    return;
  }
  if (result.status !== 0) {
    warn(
      `the console font was not installed (exit ${result.status}); ` +
        "the TUI installs it on its first run, for console windows opened after that",
    );
  }
}

main();
