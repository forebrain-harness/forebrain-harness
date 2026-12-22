<div align="center">

# Forebrain Harness

**One open-source agent runtime for your terminal, your browser and your team's chat apps.**

A terminal coding agent and a self-hosted agent gateway in a single Go binary —
any model, a real OS sandbox, durable multilingual memory, and long sessions
that stay cheap.

[![CI](https://github.com/forebrain-harness/forebrain-harness/actions/workflows/ci.yml/badge.svg)](https://github.com/forebrain-harness/forebrain-harness/actions/workflows/ci.yml)
[![License: Apache-2.0](https://img.shields.io/badge/license-Apache--2.0-blue.svg)](LICENSE)
[![Go 1.26](https://img.shields.io/badge/go-1.26-00ADD8.svg)](go.mod)
[![Docs](https://img.shields.io/badge/docs-forebrain--harness.github.io-2ea44f.svg)](https://forebrain-harness.github.io)

[Why Forebrain Harness](#why-forebrain-harness) · [Quick start](#quick-start) · [Features](#features) · [Docs](https://forebrain-harness.github.io) · [Contributing](#contributing)

</div>

---

## Why Forebrain Harness

Coding agents usually live in one terminal window. Bot gateways usually route
messages without an agent behind them. Forebrain Harness is both, built on one engine, so
the agent you trust in your terminal is the same agent your browser and your
team's chat apps talk to.

- **One runtime, every surface.** The interactive TUI and the web UI served by
  `forebrain gateway` run the same engine. Sessions, slash commands, approvals,
  permissions and memory behave the same way in both, because they are the same
  code — not two products kept roughly in sync.
- **Bring any model.** 362 models from 33 vendors are ready to use, or sign in
  with your ChatGPT plan instead of an API key. Switch model and reasoning
  effort mid-session with `/model`.
- **Lower bills on long sessions.** An agent sends its whole conversation to the
  model on every turn. Forebrain Harness is built so that as much of it as possible is
  served from the provider's prompt cache, which keeps long sessions cheap.
- **Your agent in your chat apps.** The gateway connects the same agent — tools,
  sandbox, memory, approvals — to Telegram, Discord, Slack, WhatsApp,
  Feishu/Lark, DingTalk, WeCom, WeChat, QQ, Matrix, Mattermost, iMessage (via
  BlueBubbles), Home Assistant, and generic HTTP/WebSocket bridges.
- **A real sandbox, and you stay in charge.** Commands run inside an OS-level
  sandbox on macOS, Linux and Windows. Anything that needs to leave it asks you
  first; `/permissions` switches between presets, and Plan mode (`/plan`) lets
  the agent investigate and propose before it may change anything.
- **Memory that lasts, in any language.** Forebrain Harness keeps per-project and global
  memory, distills it from past sessions, and finds the right memory whether it
  is written in English, Chinese, Japanese or Korean.
- **Built for long-running work.** `/goal` keeps working toward an objective
  until it is done; subagents take delegated work in sessions of their own;
  `/fork`, `/compact` and `/resume` manage long conversations; the web UI
  schedules recurring tasks.
- **Extensible.** Skills (bundled ones cover Word, Excel, PowerPoint and PDF
  documents, code review, frontend design, image editing and writing new
  skills), MCP servers, and hooks.
- **Come as you are.** `/migrate` imports your Claude Code, Codex, WorkBuddy,
  Qoder CN, Qoder or ZCode history — sessions you can keep chatting in,
  memories, skills, plans, MCP servers and input history.
- **One binary, Apache-2.0 licensed.** A single Go binary with the web UI embedded,
  installed through npm on macOS, Linux and Windows.

### At a glance

|                                                              | Terminal coding agents | Bot gateways | **Forebrain Harness** |
| ------------------------------------------------------------ | :--------------------: | :----------: | :--------: |
| Interactive terminal UI with approvals, plan mode and diffs  |           ✓            |      —       |     ✓      |
| Web UI and HTTP/WebSocket API                                |         varies         |      ✓       |     ✓      |
| Reachable from Slack, Telegram, WeChat, Feishu, …            |           —            |      ✓       |     ✓      |
| A full agent (tools, sandbox, memory) behind every channel   |     terminal only      |    varies    |     ✓      |
| Any model vendor, switchable mid-session                     |         varies         |    varies    |     ✓      |

## Quick start

Install with npm (Node.js 18+; macOS arm64/x64, Linux x64/arm64, Windows x64):

```bash
npm install -g @forebrain-harness/forebrain
```

Prebuilt archives for every platform are attached to each
[GitHub release](https://github.com/forebrain-harness/forebrain-harness/releases).

Three editor and browser integrations come with Forebrain; they differ in how
they are delivered and installed:

- **Browser extension** — ships inside every platform package beside the
  binary, not installed automatically. Run `forebrain browser install`, then
  load `~/.forebrain/browser-extension` as an unpacked extension in
  `chrome://extensions` (Developer mode on).
- **VS Code deliverable opener** (`forebrain.deliverable-open`) — its VSIX is
  embedded in the binary and installed into VS Code on first use, when the
  terminal opens a deliverable as a Source Control diff.
- **VS Code panel extension** (`forebrain.forebrain-vscode`) — not part of the
  npm package. One VSIX per platform, carrying its own binary, is attached to
  each GitHub release:

```bash
code --install-extension forebrain-vscode-<version>-<platform>.vsix
```

Building both from this checkout on Windows has its own section:
[Building on Windows](#building-on-windows).

Start it in your project:

```bash
cd your-project
forebrain
```

On first run Forebrain Harness asks whether you trust the directory, then walks you through
choosing a provider: sign in with ChatGPT, or use an API key for OpenAI,
Anthropic, Google Gemini, DeepSeek, Qwen, xAI, Mistral, Moonshot, Z.AI or
MiniMax. Type `/` to see every command, `@` to mention a file.

Open the web UI:

```bash
forebrain gateway start      # serves the web UI and API on http://127.0.0.1:6060
forebrain gateway status
forebrain gateway stop
```

Pick up where you left off with `/resume`, or `forebrain resume <session id>`.
Coming from Claude Code, Codex, WorkBuddy, Qoder or ZCode? Run `/migrate`.

## Features

### In the terminal

| Command        | What it does                                                                           |
| -------------- | -------------------------------------------------------------------------------------- |
| `/model`       | Choose the model and reasoning effort                                                  |
| `/connect`     | Configure or switch LLM provider                                                       |
| `/permissions` | Choose what Forebrain Harness is allowed to do                                         |
| `/plan`        | Plan mode: investigate and propose before changing anything                            |
| `/goal`        | Keep working toward an objective until it is done                                      |
| `/subagents`   | Open one of this chat's subagent sessions                                              |
| `/skills`      | Run, add, create, improve and toggle skills                                            |
| `/mcp`         | MCP servers: status, tools, authentication                                             |
| `/lsp`         | Language servers: status, enable, install, restart                                     |
| `/memories`    | Configure memory use and generation                                                    |
| `/init`        | Analyze the repo and write `FOREBRAIN.md` guidance                                     |
| `/context`     | Inspect the context window and compaction state                                        |
| `/compact`     | Summarize the conversation before it hits the context limit                            |
| `/resume`      | Resume a saved chat · `/fork` fork it · `/new` start fresh                             |
| `/migrate`     | Import sessions, memories, skills, MCP servers and language servers from another agent |

### In the browser

`forebrain gateway start` serves a web UI in English and Chinese with the same chat
and slash commands as the terminal, plus pages for agents, projects, providers,
permissions, MCP servers, language servers, tools, hooks, memories, channels,
scheduled tasks and configuration. Every primary agent is a separate tenant with
its own workspace, sessions and settings. The gateway requires a token by default.

### In your chat apps

Channel adapters connect an agent to Telegram, Discord, Slack, WhatsApp,
Feishu/Lark, DingTalk, WeCom, WeChat, QQ, Matrix, Mattermost, iMessage (via
BlueBubbles) and Home Assistant, or to anything else through the HTTP and
WebSocket bridges. A channel message starts or continues a real agent session.
See [Runtime, gateway and channels](https://forebrain-harness.github.io/config/runtime-gateway-and-channels).

### Code intelligence

Language servers give the agent compiler-grade feedback: after an edit, the
tool result lists the errors and warnings the edit introduced, and the `lsp`
tool finds definitions, references, types and symbols without text search.
The built-in catalog covers Java, Go, Rust, C, C++, Kotlin, Swift, Scala, C#,
TypeScript, PHP and Python, plus Ruby, Lua, Dart, Elixir, Zig, Haskell,
OCaml, Bash, Vue, Svelte, Terraform, Clojure, Erlang, Nix, Gleam, YAML and
Dockerfile; any other server can be added under `lsp.servers` in
`forebrain.yaml`.

Servers run on your machine, outside the sandbox, and only in trusted
projects — opening a project with a language server is like building it.
None is enabled until you say so: the first time the agent edits a file of a
language with an available server, Forebrain Harness asks. `/lsp` (or
`forebrain lsp list`) shows every server; `forebrain lsp doctor` checks one
end to end.

An edit waits at most `lsp.diagnostics.wait_ms` (2.5 s by default) for the
server's answer and returns as soon as it arrives; diagnostics that come
later reach the agent with its next request.

### Safety

Permissions, approvals and the sandbox are separate layers. The sandbox bounds
what a command can touch; permission presets decide what runs without asking;
approvals put everything else in front of you, in full. See the
[safety model](https://forebrain-harness.github.io/guide/safety-model).

## Configuration

Forebrain Harness keeps its configuration, sessions and memory under `~/.forebrain`
(`FOREBRAIN_HOME` moves it). The main file is `~/.forebrain/forebrain.yaml`; secrets are
never stored in it in plain text — reference an environment variable as
`${NAME}` instead. Project-level settings live in `.forebrain/` at the project root,
and `FOREBRAIN.md` carries guidance for the agent (`/init` writes one).

The [configuration reference](https://forebrain-harness.github.io/config/overview)
covers agents and models, sandbox and permissions, memory, MCP, hooks, gateway
and channels.

## Documentation

**[forebrain-harness.github.io](https://forebrain-harness.github.io)** — getting started,
architecture, the [CLI reference](https://forebrain-harness.github.io/guide/cli-command-reference),
[memory systems](https://forebrain-harness.github.io/guide/memory-systems), subagents,
skills and tools, and configuration.

## Token estimation and offline use

Forebrain counts the tokens of the conversation it sends with the tokenizer of the
model in use — not with one global encoder — so auto-compaction triggers at the right
point for each model. The tokenizer files for the mainstream families ship with
forebrain; the ids and the model names they cover are listed in
[`assets/tokenizers/README.md`](assets/tokenizers/README.md).

A tokenizer file is looked up in this order:

1. the cache, `$FOREBRAIN_HOME/cache/tokenizers/<id>/<file>`;
2. beside the binary, `<binary dir>/tokenizers/<id>/<file>.gz`;
3. downloaded, from HuggingFace first and ModelScope second.

`agents.defaults.token_estimate` configures it: `hubs` (the download order; empty
means HuggingFace then ModelScope), `download` (set `download: false` to never reach
the network), `huggingface_endpoint` and `modelscope_endpoint` (for a mirror or an
internal hub), and `default_tokenizer` and `tokenizers` (per-model selection; a
`path` must be absolute).

**In an intranet or offline environment**, run forebrain once on a machine with
internet access — or unzip the release archive's `tokenizers/*.gz` and `gzip -d` each
file — then copy the whole `cache/tokenizers` directory to the same location on the
offline machine, and set `download: false` there. The cache holds the decompressed
files exactly as they ship, so it is copied as-is.

## Build from source

Requirements: Go 1.26 with CGO enabled (a C toolchain), and Node.js 22 with pnpm
10 for the web UI. The first build runs `scripts/fetch-libtokenizers.sh` to
download the tokenizers static library the binary links (Windows builds it from
source with Rust), and `scripts/fetch-pdfium.sh` (run by `make build`) fetches
the PDFium library the PDF reader links; it needs `pkg-config` and `jq`.

```bash
git clone https://github.com/forebrain-harness/forebrain-harness.git
cd forebrain-harness
make build            # web UI + binary + dictionaries → build/bin/forebrain
./build/bin/forebrain
```

For day-to-day Go work, skip the UI rebuild:

```bash
scripts/fetch-libtokenizers.sh               # the tokenizers static library the binary links
make pdfium pdfium-fonts                     # PDFium + CJK fonts; exports PKG_CONFIG_PATH for the shell only inside make
CGO_ENABLED=1 PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)" \
  go build -tags fts5 -o ./build/bin/forebrain ./cmd/forebrain
scripts/install-dictionary.sh ./build/bin   # memory search reads dict/ beside the binary
scripts/install-assets.sh ./build/bin       # models.json beside the binary
```

The `fts5` tag is required: memory search needs SQLite's full-text index.

### Building on Windows

`make` and `build-platform-packages.sh` are POSIX tools. On Windows run the
PowerShell port, which does the same work in the same order — the subscription
plugin bridges, the web UI, the binary (CGO), the npm platform package, the
VSIX and its install into the local VS Code:

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File .\npm\scripts\build-platform-packages.ps1
```

From PowerShell 7 (`pwsh`) or with the execution policy relaxed,
`.\npm\scripts\build-platform-packages.ps1` works directly. Run it from any
directory: it locates the repository itself, and it finds Git Bash, Node ≥ 20
and the User PATH entries (a winget or rustup install) without a new terminal.

| Flag | Effect |
| --- | --- |
| `-SkipUiBuild` | Embed the existing `pkg/gateway/dist` (same as `FOREBRAIN_SKIP_UI_BUILD=1`) |
| `-SkipVscodeExt` | Build no VSIX and leave VS Code alone (same as `FOREBRAIN_SKIP_VSCODE_EXT=1`) |
| `-Version 0.1.2` | Package version (default: the `VERSION` file) |
| `-Targets "windows/amd64"` | Targets, space-separated (default: the host) |
| `-NodeHome <dir>` | Node ≥ 20 to use for the frontend and the extension |

The environment variables the `.sh` reads (`FOREBRAIN_BUILD_TARGETS`,
`FOREBRAIN_VERSION`, `FOREBRAIN_CC_*`, `FOREBRAIN_GITHUB_MIRROR`,
`FOREBRAIN_NPM_REGISTRY`, `https_proxy`) apply unchanged.

What a Windows build needs on `PATH`:

| Tool | Why | Install (winget) |
| --- | --- | --- |
| Git for Windows | `bash`, `cygpath`, `tar`, `unzip`, `sha256sum` for every script step | `winget install Git.Git` |
| Go 1.26+ | the binary (CGO on) | `winget install GoLang.Go` |
| mingw-w64 gcc | the C compiler CGO links with (`C:\msys64\mingw64\bin` on `PATH`) | `winget install MSYS2.MSYS2` then `pacman -S mingw-w64-x86_64-gcc` in an MSYS2 shell |
| pkg-config | `pkg/pdf` links PDFium through `cgo pkg-config: pdfium` | `pacman -S mingw-w64-x86_64-pkgconf`, or `choco install pkgconfiglite` |
| jq | `scripts/fetch-pdfium.sh` resolves release asset ids | `winget install jqlang.jq` |
| Rust (rustup) | the tokenizers archive is compiled from source on Windows; the script adds the `x86_64-pc-windows-gnu` target itself | `winget install Rustlang.Rustup` |
| Node.js 20+ | the web UI (Vite) and the VSIX | `winget install OpenJS.NodeJS.LTS` |

The script handles the two PATH gaps a Windows install leaves behind: it finds
Git Bash from the usual install locations when `cygpath` is not on `PATH`, and
it appends the User `PATH` (where winget and rustup record their tools) to the
process it starts. A tool still reported missing was installed outside those
paths — reopen the terminal, or add its folder to the User `PATH` yourself.

`scripts/fetch-libtokenizers.sh windows/amd64` writes two things into
`third_party/libtokenizers/windows_amd64/`: the Rust-built `libtokenizers.a`
and `libwinfutex.a`, an import stub for the Windows 8 futex APIs
(`WaitOnAddress`, `WakeByAddressSingle`, `WakeByAddressAll`) that Rust's
standard library uses. Those live in the `api-ms-win-core-synch-l1-2-0` API
set, and a mingw-w64 whose `kernel32` import library does not list them
cannot resolve them — the link dies with `undefined reference to
`WaitOnAddress'`. The stub names them through the API set, so the link works
with any mingw-w64.

The test binaries load `pdfium.dll` at run time, and `go test` starts each one
from a temporary directory — so a bare `go test` needs the fetched library's
directory on `PATH`:

```bash
PATH="$PWD/third_party/pdfium/windows_amd64/bin:$PATH" go test -tags fts5 ./...
```

`make test` does this for you.

On a network where `github.com` is slow or blocked, set
`FOREBRAIN_GITHUB_MIRROR` (e.g. `https://ghfast.top/`) or a proxy — the pinned
sha256 still decides what is accepted:

```powershell
$env:FOREBRAIN_GITHUB_MIRROR = 'https://ghfast.top/'
# or, for every tool (git, cargo, curl, go) at once:
$env:https_proxy = 'http://127.0.0.1:7897'; $env:http_proxy = $env:https_proxy
```

Output: `npm\dist\@forebrain-harness\forebrain-win32-x64\` and
`editors\vscode\out\forebrain-vscode-<version>-win32-x64.vsix`, installed into
VS Code when the run ends — reload the window to activate it.

<details>
<summary>Testing the npm packaging</summary>

Build the platform package for your machine and link the launcher:

```bash
./npm/scripts/build-platform-packages.sh   # → npm/dist/@forebrain-harness/forebrain-<platform>-<arch>/
cd npm && npm link
forebrain --version
```

On Windows use the PowerShell port (`.\npm\scripts\build-platform-packages.ps1`,
see [Building on Windows](#building-on-windows)); it produces the same package
and also installs the VS Code extension, so add `-SkipVscodeExt` when only the
npm package is wanted.

The script builds only the host platform by default; set
`FOREBRAIN_BUILD_TARGETS="darwin/arm64 linux/amd64"` to cross-build (each target
needs its C toolchain, because CGO is required). `cd npm && npm unlink` when
done.

For a full install as users get it:

```bash
cd npm && npm pack
npm i -g forebrain-harness-forebrain-<version>.tgz
```

| Scenario                            | Use                                                             |
| ----------------------------------- | --------------------------------------------------------------- |
| Iterating on Go code                | `make pdfium pdfium-fonts` once + the `PKG_CONFIG_PATH`-prefixed `go build -tags fts5` (see the day-to-day block above) + `scripts/install-dictionary.sh` + `scripts/install-assets.sh` |
| Iterating on the launcher / package | `build-platform-packages.sh` + `npm link` (Windows: `build-platform-packages.ps1 -SkipVscodeExt`) |
| Verifying a release before publish  | `npm pack` + global install                                     |
| Publishing                          | `build-platform-packages.sh` for every target + `npm publish`   |
| Installing the VS Code extension    | `build-platform-packages.ps1` (no flags): packages the VSIX and installs it into the local VS Code |

</details>

### Building the container image

```bash
docker build -t forebrain:dev .          # or: make docker
```

The build pulls its pieces from the public origins by default. On a network
where those are slow or unreachable — docker.io for the base images and the
BuildKit frontend, GitHub for the tokenizers/PDFium release archives (whose
download host, objects.githubusercontent.com, some networks block outright),
registry.npmjs.org for the CJK font packages, go.dev for the Go toolchain —
point each piece at a mirror through a build argument. Every mirror is
overridable and none is mandatory; the downloads are verified against the
sha256 values pinned in the repository either way.

With the mirrors available in mainland China (DaoCloud for images, Aliyun for
apt and the Go toolchain, npmmirror for npm, goproxy.cn for Go modules,
ghfast.top for GitHub release archives), the complete command is:

```bash
# Base images and the BuildKit frontend, through the DaoCloud mirror. Pull them
# once and retag, so the build resolves everything locally (--pull=false):
docker pull docker.m.daocloud.io/docker/dockerfile:1.7
for img in node:22-bookworm golang:1.27-bookworm debian:bookworm-slim; do
  docker pull "docker.m.daocloud.io/library/$img" \
    && docker tag "docker.m.daocloud.io/library/$img" "$img"
done

docker build --pull=false \
  --build-arg BUILDKIT_SYNTAX=docker.m.daocloud.io/docker/dockerfile:1.7 \
  --build-arg NODE_IMAGE=docker.m.daocloud.io/library/node:22-bookworm \
  --build-arg GO_BUILD_IMAGE=docker.m.daocloud.io/library/golang:1.27-bookworm \
  --build-arg RUNTIME_IMAGE=docker.m.daocloud.io/library/debian:bookworm-slim \
  --build-arg APT_MIRROR=mirrors.aliyun.com \
  --build-arg NPM_REGISTRY=https://registry.npmmirror.com \
  --build-arg GOPROXY=https://goproxy.cn,direct \
  --build-arg GO_DIST_URL=https://mirrors.aliyun.com/golang \
  --build-arg GITHUB_MIRROR=https://ghfast.top/ \
  -t forebrain:dev .
```

| Build argument      | What it serves                     | Public default                        | Used for                                          |
| ------------------- | ---------------------------------- | ------------------------------------- | ------------------------------------------------- |
| `BUILDKIT_SYNTAX`  | BuildKit frontend image            | `docker/dockerfile:1.7` on docker.io | parsing the Dockerfile                            |
| `NODE_IMAGE` / `GO_BUILD_IMAGE` / `RUNTIME_IMAGE` | the three stage bases | docker.io | frontend build / Go build / runtime             |
| `APT_MIRROR`       | Debian package mirror              | `deb.debian.org`                      | apt in both build stages and the runtime stage    |
| `NPM_REGISTRY`     | npm registry                       | `registry.npmjs.org`                  | pnpm install; the CJK font packages               |
| `GOPROXY`          | Go module proxy                    | `proxy.golang.org`                    | `go mod download` and the Go build                |
| `GO_DIST_URL`      | Go toolchain tarball               | `go.dev/dl`                           | the Go the runtime image carries                  |
| `GITHUB_MIRROR`    | GitHub release-archive prefix      | (none)                                | `scripts/fetch-libtokenizers.sh`, `scripts/fetch-pdfium.sh` |

`GITHUB_MIRROR` is a URL prefix prepended to the full `https://github.com/...`
download URL, and it changes *which host serves* the archive, not *what* is
served: both fetch scripts verify the sha256 pinned in the repository, so any
mirror works or fails loudly. It also skips the GitHub asset-API lookup
(`api.github.com` allows 60 anonymous requests per hour per IP — a few local
retries exhaust it), which is why it is worth setting even where github.com
itself is reachable.

Verify the image:

```bash
docker run --rm forebrain:dev --version
docker run --rm --entrypoint sh forebrain:dev \
  -c 'bwrap --version && git --version && node --version && npm --version && python3 --version && pip3 --version && go version'
```

## Roadmap

Forebrain Harness is built in the open, and the roadmap is shaped by the people who use it.
Open items where help is especially welcome:

- [ ] **Memory search: word segmentation for Thai, Lao, Khmer and Myanmar.** These scripts write no spaces between words, but memory search currently treats their letters like a spaced script, so each space-delimited phrase is indexed as one term and a memory is found only by querying that whole phrase. Chinese, Japanese and Korean are already segmented, each by its own rules (`segmentRun` in `pkg/memory/tokenize.go`). A new language needs a segmenter of its own there; any dictionary it uses ships beside the binary (add it to `memory.DictionaryFiles`, never `go:embed`), and `memory.TermsRevision` must be bumped so existing indexes are rebuilt.

Have an idea that is not here? [Open an issue](https://github.com/forebrain-harness/forebrain-harness/issues/new) — that is how
the next roadmap item starts.

## Contributing

Contributions are welcome — bug reports, feature ideas, docs fixes, translations and code
alike, a first-time contribution as much as a large one. Read
[CONTRIBUTING.md](CONTRIBUTING.md) for the development setup, the checks CI runs, and the
commit and pull request conventions (Conventional Commits titles and a DCO sign-off). By
participating in this project you agree to uphold the
[Code of Conduct](CODE_OF_CONDUCT.md).

### Security

If you find a security vulnerability, please do not open a public issue — see
[SECURITY.md](SECURITY.md) for how to report it privately.

## Support the project

If Forebrain Harness is useful to you, **star the repository** — it is the simplest way to
help other developers find it. Sharing it with your team, writing about it, and
answering questions in issues help just as much.

[![Star History Chart](https://api.star-history.com/svg?repos=forebrain-harness/forebrain-harness&type=Date)](https://star-history.com/#forebrain-harness/forebrain-harness&Date)

## License

Forebrain Harness is released under the [Apache License 2.0](LICENSE).
