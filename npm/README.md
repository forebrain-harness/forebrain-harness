# @forebrain-harness/forebrain

Forebrain Harness is an open-source agent runtime for your terminal, your
browser and your team's chat apps — a terminal coding agent and a self-hosted
agent gateway in a single Go binary.

## Install

```bash
npm install -g @forebrain-harness/forebrain
```

Requires Node.js 18+. Platform binaries are pulled in automatically on
macOS (arm64, x64), Linux (x64, arm64) and Windows (x64).

On Windows the package also installs a console font for your user — Maple Mono
Normal NL NF CN, under the SIL Open Font License; no administrator is needed.
The classic PowerShell and cmd window draws with a single font and falls back
to nothing, and none of its own fonts has the icons the TUI shows, so the TUI
switches the window to this one while it runs and puts your font back when it
exits. A console window opened after the install is one that can make that
switch. `FOREBRAIN_CONSOLE_FONT_OFF=1` keeps your window's font as it is (the
filter then shows a plain `/`), and `forebrain assets console-font` installs
the font by hand.

## Start

```bash
cd your-project
forebrain
```

Run `forebrain gateway start` to serve the web UI and API on
http://127.0.0.1:6060.

## Links

- [Main repository](https://github.com/forebrain-harness/forebrain-harness)
- [Documentation](https://forebrain-harness.github.io)
