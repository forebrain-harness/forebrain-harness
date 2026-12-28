# Entry points

Where the user goes to do or change something, by surface. Use it to turn a question into a concrete path, then confirm the path against the documentation page named for it. Command lists change between releases: what follows was true when this binary was built, and `forebrain --help` plus the session's own command list are the authority for this install.

## Contents

- The surfaces
- From the shell
- Inside a session
- In the web UI
- Files and locations
- Configuring a model or provider
- Documentation by task

## The surfaces

| Surface | How the user gets there | Best for |
| --- | --- | --- |
| Terminal (TUI) | `cd <project> && forebrain` | Coding locally: approvals and diffs in context, the slash commands |
| Browser | `forebrain gateway start`, then the address it prints — `http://127.0.0.1:6060` by default | Working from a browser, sharing access, the management pages |
| Team chat | A channel adapter on a primary agent | Talking where the team already talks |
| Scripts and integration | `forebrain resume <session id>`, the gateway's REST and WebSocket API | Pipelines and other clients |

VS Code has an extension too: it carries its own copy of the binary and works in the same home as the CLI. The engine, tools, memory and approvals are the same on every surface; what differs is which commands and pages are offered.

## From the shell

The documented command surface is deliberately small.

| Command | Does |
| --- | --- |
| `forebrain` | Starts the terminal UI. The first launch runs setup first: workspace trust, then a provider |
| `forebrain resume <session id>` | Starts the terminal UI on a saved session |
| `forebrain gateway start` `status` `stop` | Runs the web UI and API as a service; checks its health; stops it |
| `forebrain lsp list` `doctor` `enable <id>` `disable <id>` `install <id>` `recommendations [reset]` | Manages language servers from the shell. `doctor` is the one check that works before any session exists |
| `forebrain --version` `--help` | The version, and every command this binary has |

Two global flags, given before a subcommand: `--home <directory>` sets the data root instead of `FOREBRAIN_HOME`; `--yolo` bypasses tool approvals and forces full-access execution.

There is no CLI command for setup, configuration, models, memory, skills, sessions or integrations, on purpose: those belong to the terminal's slash commands or to the web UI. Anything else `forebrain --help` lists is not covered by the documentation — say so rather than describing it from its name.

## Inside a session

Slash commands are typed in the composer. Most exist in the terminal only; the web chat carries the chat commands. When a command is not recognized, the surface is usually the reason.

| To… | Command | Where |
| --- | --- | --- |
| Choose a model and reasoning effort | `/model` | Terminal |
| Set up or switch an LLM provider | `/connect` | Terminal |
| See the session's configuration and usage | `/status` | Terminal |
| Browse and edit the installed configuration, section by section | `/config` | Terminal |
| Decide what forebrain may do without asking | `/permissions` | Terminal |
| See the sandbox mode and backend | `/sandbox` | Terminal |
| Run, add, create, improve and toggle skills | `/skills` | Terminal |
| Manage MCP servers | `/mcp` | Terminal |
| Manage language servers | `/lsp` | Terminal |
| Configure memory | `/memories` | Terminal |
| Inspect the context and compaction state | `/context` | Terminal |
| Switch to plan mode | `/plan` | Terminal |
| Switch to another primary agent | `/agent` | Terminal |
| Show the project's type and change it | `/project` | Terminal |
| Open a subagent session of this chat | `/subagents` | Terminal |
| Background conversations and the messages waiting there | `/peers` | Terminal |
| Rename, fork, rewind, resume or start a chat | `/rename` `/fork` `/rewind` `/resume` `/new` | Terminal |
| Clear the conversation | `/clear` | Terminal |
| Leave | `/exit` | Terminal |
| Summarize the conversation | `/compact` | Terminal and web chat |
| Run continuously toward an objective | `/goal` | Terminal and web chat |
| Create or refresh `FOREBRAIN.md` | `/init` | Terminal and web chat |
| Import history from another agent | `/migrate` | Terminal |

`/migrate` brings over sessions, memories, skills and MCP entries from Claude Code, Codex, WorkBuddy and other agents. It runs again safely for what is new. It converts; it does not keep two installs in step, and afterwards forebrain reads only its own files.

A few names a user may type are not commands here — `/help`, `/copy`, `/diff`, `/todo`, `/title`, `/side`, `/statusline` — and are reserved, so a skill cannot supply them either. On the command line, help is `forebrain --help`; inside a session, the list the composer offers is the index.

## In the web UI

The gateway's web UI, in English and Chinese, carries the same chat as the terminal plus management pages: agents, projects, providers, permissions, MCP servers, language servers, tools, hooks, memories, channels and scheduled tasks.

- Skills are managed on its skills page: install, edit, toggle, download, globally and per project.
- A model's capabilities and reasoning levels are edited on the models page. Those are overrides kept in the database; they are not written back to the shipped catalog.
- Every primary agent is its own tenant, with its own workspace, sessions and settings, so a page shows the active agent's state.

## Files and locations

| What | Where |
| --- | --- |
| Data root | `FOREBRAIN_HOME` if set, otherwise `~/.forebrain` |
| Primary configuration | `forebrain.yaml`, `forebrain.yml` or `forebrain.json` in the data root — the first of the three that exists is the one read |
| Logs | `<data root>/logs/` |
| Skills the user shares across projects | `<data root>/skills/` |
| Built-in skills | `<data root>/skills/.system/` — extracted from the binary and re-extracted whenever the binary's built-in skills change, so an edit there is lost |
| The primary agent's own skills | `<data root>/workspace/skills/` |
| Skills shared with other agents | `~/.agents/skills`, `~/.claude/skills`, `~/.codex/skills` |
| Project skills | `<project>/.forebrain/skills`, `.agents/skills`, `.claude/skills`, `.codex/skills` |
| Project guidance for the agent | `FOREBRAIN.md` at the project root, written by `/init` |
| Project MCP servers | `<project>/.forebrain/mcp_servers.yaml`; another agent's `.mcp.json` is not read, only imported by `/migrate` |
| Project permissions | `<project>/.forebrain/safety.json` |
| Project language servers | `<project>/.forebrain/lsp_servers.yaml` — trusted projects only, after consent for each entry |

A skill in a higher layer shadows a same-name skill below it, and a project skill is the highest; built-ins are the lowest, which is what lets the user replace one. Project skills load only in a trusted project.

Forebrain Harness never reads another agent's project files. A permission in `.claude/settings.json` or an MCP entry in `.codex/config.toml` is not consulted; `/migrate` can convert both into forebrain's own files.

## Configuring a model or provider

- `/connect` configures or switches an LLM provider. `/model` picks the model and its reasoning effort.
- Reasoning-effort levels come from one place: the model catalog that ships beside the binary, `models.json`. A model with no levels there is not offered a picker. The data root can carry its own `models.json` to add models the build does not know.
- Model lists are not written down here on purpose: they change faster than any document. Never name a model, a price or a quota from memory.

## Documentation by task

| Task | Page |
| --- | --- |
| Install and the first session | `/guide/getting-started` |
| Choose a surface | `/guide/cli-and-surfaces` |
| A CLI command or flag | `/guide/cli-command-reference` |
| Run the gateway, use the API | `/guide/gateway` |
| Connect a chat platform | `/guide/chat-channels`, `/config/runtime-gateway-and-channels` |
| Turn on a language server | `/guide/code-intelligence` |
| Make the agent remember something | `/guide/memory-systems` |
| Delegate to a subagent | `/guide/subagents` |
| Write or install a skill | `/guide/skills-and-tools`, `/guide/skills-internals` |
| Allow or forbid something | `/guide/safety-model`, `/config/sandbox-and-permissions` |
| Understand the context window | `/guide/context-and-compaction` |
| Tune compaction | `/config/memory-and-runtime-features` |
| Define an agent or a provider chain | `/config/agents-and-models` |
| Add an MCP server | `/config/projects-and-mcp` |
| Automate around tool calls | `/config/hooks-and-skill-extensions` |
| Find logs and traces | `/guide/telemetry` |
| Understand the internals | `/guide/architecture` |
| Build, package or deploy | `/develop/build-and-release`, and `docs/deploy/` in the source checkout |
