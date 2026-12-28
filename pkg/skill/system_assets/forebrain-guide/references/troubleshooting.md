# Troubleshooting an install

For "it doesn't work". The rule throughout: establish what is observed before saying why. A cause offered before the evidence is a guess, and a guess that sounds expert is worse than "I don't know yet".

## Contents

- How to investigate
- Where the evidence is
- A skill is not listed, or its command is unknown
- An MCP server's tools are missing
- A setting has no effect
- It asks for approval more than expected
- The gateway will not start
- It does not remember
- Files from another agent are ignored
- Something changed after an upgrade
- How to report

## How to investigate

1. Establish the surface, the version and the project: `forebrain --version`; which surface the user was on; whether the project is trusted.
2. Collect what the install says about itself, read-only — the table below says where. A request to investigate permits reading; it does not permit changing.
3. Keep observation and inference apart in what you tell the user. "The skill is on disk and listed as disabled" is an observation. "A stale toggle disabled it" is a hypothesis, and should be labeled as one.
4. Propose the smallest change that would settle it, and wait for the user to agree. A usage instruction is not a fix: when the feature works as designed and the user did not know the path, say that, and do not dress it up as a repair.
5. Re-check after the change and report what you saw. When the evidence runs out, say where it stopped and hand over the documentation page or the project's issue tracker.

## Where the evidence is

| Evidence | Where |
| --- | --- |
| Version | `forebrain --version` |
| Commands this binary has | `forebrain --help` |
| Session configuration and usage | `/status` in the terminal |
| The configuration as installed | `/config` in the terminal; the file in the data root |
| Skills, their layer and their state | `/skills` in the terminal; the skills page in the web UI |
| MCP servers by layer, with the reason one is off | `/mcp` in the terminal |
| Language servers | `/lsp`; `forebrain lsp doctor` |
| Sandbox and approvals as derived for this project | `/sandbox`, `/permissions` |
| Context and compaction state | `/context` |
| Gateway health | `forebrain gateway status` |
| Logs | `<data root>/logs/` |

Which file is read: `forebrain.yaml`, `forebrain.yml` or `forebrain.json` in the data root — and the data root is `FOREBRAIN_HOME` or `--home` when either is set, otherwise `~/.forebrain`. An edit to another copy is the most ordinary reason a change "does nothing".

## A skill is not listed, or its command is unknown

Work down the list. Each is a real cause, and each is visible without guessing.

1. **Was it added in this session?** The skill catalog is fixed into a session's prompt when the session starts, so a skill becomes visible to the model in the next session. Its command may already work.
2. **Is the project trusted?** Project skills load only in a trusted project. A skill on disk under the project root that is absent from the catalog usually means the project was not trusted, not that the skill is broken.
3. **Is it a draft?** A skill forebrain writes into a project lands in `.drafts/`, inert until the user publishes it from `/skills` or the web UI.
4. **Does it have a description?** A `SKILL.md` without one is skipped everywhere: not loaded, not listed.
5. **Is it disabled?** `/skills` shows the toggle.
6. **Is it in the right directory?** The four project directories are read at the project root only: no walking up the tree, and no nesting deeper than one bundle level.
7. **Is something above it?** A same-name skill in a higher layer hides it, and a skill named like a built-in command is not a slash command at all. `/skills` shows which layer a skill comes from.

## An MCP server's tools are missing

`/mcp` is the first stop. It lists servers by layer — global, agent, project — and states why one is not running.

- The entry is `enabled: false`, or a higher layer replaces it. Precedence is project, then agent, then shared, and the higher entry is used whole; nothing is merged field by field.
- A project entry needs consent, and applies only in a trusted project.
- It did not finish starting. `startup_timeout` is in seconds; unset means the runtime default.
- Another client's spelling is in the file. Fields such as `connectionTimeoutMs` are not read, and an unknown key is ignored rather than refused.

## A setting has no effect

- **A misspelled key.** Unknown keys are ignored, so a typo leaves the setting at its default instead of failing. Compare the key with the reference page.
- **The wrong file, or the wrong data root.** See above.
- **Saved is not applied.** Some settings are read when a session or the gateway starts.
- **A secret that is unset.** Secret values are `${NAME}` placeholders. The setting is present and still cannot work when the named value is missing.
- **A default that was assumed.** The shipped example configuration shows common values; the effective runtime defaults are documented per key on the reference pages, and the two are not always the same.

## It asks for approval more than expected

When `sandbox_mode` and `approval_policy` are not set, both are derived from the project's trust decision. A trusted project starts with work inside the sandbox and approvals on request; a project that was rejected starts restricted. `/permissions` and `/sandbox` show what is in force — and on a machine where no sandbox is available at all, `/permissions` is not offered.

To behave the same regardless of trust, set the two keys explicitly. What each level permits is on `/config/sandbox-and-permissions`; how trust is decided is on `/guide/safety-model`.

## The gateway will not start

`forebrain gateway status` checks the health endpoint. The service listens on `127.0.0.1:6060` by default, so a port already taken usually means a gateway is already running: `status` before `start`, `stop` before a restart. When the first-run configuration is missing and the process has a terminal, setup runs before the service does. The address and port are the `gateway` settings: `/config/runtime-gateway-and-channels`.

## It does not remember

`/memories` shows and configures memory for the session. Memory has two scopes, per project and global, and each primary agent's memory is isolated from every other's — a second agent does not see the first one's notes. What comes back is distilled from completed sessions, not a replay, so a correction made in passing may not survive into a note: put a rule the user wants kept into `FOREBRAIN.md` or a skill, where it is written down on purpose. `/guide/memory-systems` covers steering it, `/guide/memory-internals` how it is written and isolated.

## Files from another agent are ignored

By design. Forebrain Harness never reads another agent's project files. `/migrate` (terminal only) converts a Claude Code, Codex, WorkBuddy and other agents setup into forebrain's own files — project MCP entries into `<project>/.forebrain/mcp_servers.yaml`, permissions into `<project>/.forebrain/safety.json` — and is safe to run again for what is new.

## Something changed after an upgrade

Read the changelog entries between the old version and the new, and name the version each behavior belongs to. One thing is reset by design: the built-in skills under `skills/.system/` are re-extracted whenever the binary's built-in skills change, so a change made there is lost. Put a same-name skill in a higher layer instead.

## How to report

Lead with what was observed, then what it suggests, then the next step. Quote the relevant line of a log with its path, and redact credentials, tokens and personal data before quoting. When the evidence is inconclusive, say so and give the documentation page or the project's issue tracker instead of a cause.
