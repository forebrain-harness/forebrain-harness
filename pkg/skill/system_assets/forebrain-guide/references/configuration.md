# Configuring Forebrain Harness

The map for "Change it for them": where each kind of configuration lives, the command that reads it, the command that writes it, and when the write takes effect. Read this before any write. The bundled script `scripts/fbconfig.py` (run `python3 <skill root>/scripts/fbconfig.py …`; the skill root is in this skill's `<context>`) does the reading and writing so you never hand-roll a database write or an authenticated request. The script defaults to `FOREBRAIN_HOME` or `~/.forebrain`; if this session was started with a different home (`forebrain --home X` — the home is the grandparent of the skill's `<path>`), pass `--home <dir>` to every `fbconfig.py` call, or it will read and write the wrong install.

## Contents

- The storage map
- When a write takes effect
- The two write paths
- The gateway API path
- The direct-write fallback
- Recipes by kind
- Safety
- What this skill does not do

## The storage map

The data root is `FOREBRAIN_HOME` if set, otherwise `~/.forebrain`. The state database is `<data root>/state/forebrain.state.sqlite` (SQLite, WAL). Runtime configuration lives in the database, not in `forebrain.yaml`: the table `fb_config` holds one row per root section (`section`, `value_json`, `updated_at_ms`), and the file's runtime sections are dead after the one-time import. The file keeps only the startup sections — `gateway` (its `http_addr` and `auth.token`) and the credentials pointer — plus `database.url`.

| Kind | Where it lives | Read | Write takes effect |
| --- | --- | --- | --- |
| Settings (approvals, sandbox, compaction, memory, features, language-server options, task retention) | `fb_config` sections: `approval_preset`, `sandbox_workspace_write`, `compact`, `memories`, `features`, `lsp`, `cron`, `batch`, `peers` | `fbconfig.py get --section <name>` or `GET /api/settings` | next turn |
| Model services and their keys | table `fb_llm_models` (one row per provider+model+base_url+api_path; `api_key` stored) | `fbconfig.py get --models` or `GET /api/llm-models` | next turn |
| MCP servers, shared and per-agent | `fb_config` section `agents`: `defaults.mcp_servers`, `definitions.<id>.mcp_servers` | `fbconfig.py get --section agents` or `GET /api/v1/mcp/servers` | API write: next turn; direct write: new session |
| MCP servers, project-scoped | file `<project>/.forebrain/mcp_servers.yaml`, top key `mcp_servers:` | read the file | new session, after trust + consent |
| Hooks | `fb_config` section `hooks` (`event → [matcher]`) | `fbconfig.py get --section hooks` or `GET /api/hooks` | next turn |
| Primary agent definitions | `fb_config` section `agents`: `definitions` | `GET /api/agents/primary` | next turn |
| Active primary agent | file `<data root>/state/primary-agent.json`, rebound only by a switch | `GET /api/agents/primary` | a switch rebinds the runtime; see below |
| Scheduled tasks | tables `fb_cron_jobs`, `fb_cron_runs`; the scheduler runs only in the gateway | `GET /api/v1/projects/:id/cron/jobs` | the gateway polls every 30s |
| Skills, enabled set | file `<agent workspace>/state/skills/disabled.json` (a disabled map `{"disabled":{…}}`) | `GET /api/skills` | next session |
| Language servers, enabled | file `<agent workspace>/state/lsp/enabled.json`; config in `fb_config` `lsp` and `<project>/.forebrain/lsp_servers.yaml` | `GET /api/v1/lsp` or `forebrain lsp list` | next query (mtime cache) |
| A session's permission preset | table `fb_session_permission_state` (`session_id`, `preset`, `source`, `updated_at`) | `fbconfig.py get --preset --session <id>` | that session's next turn |
| Operator variables (`${NAME}`) | table `fb_env_vars` (`name`, `value`) | `fbconfig.py get --vars` or `GET /api/env-vars` | next turn |
| Channels | table `fb_project_channels` | `GET /api/v1/projects/:id/channels` | next turn |
| Model catalog overrides | file `<data root>/models.json` (hand-edited, highest priority) | read the file | restart (read once per process) |

## When a write takes effect

Every surface re-reads the composed configuration at the turn boundary (`Environment.SyncConfigFromDB`, wired through `turn.WithConfigSync`): a write to `fb_config` or `fb_llm_models` applies on the next turn of every surface, with no restart. Two exceptions matter:

- An MCP server list is frozen for a session's lifetime. A direct write to the `agents` section, or a project file, applies in a new session. A write through the gateway's MCP API rebinds the runners, so it applies on the next turn.
- A hand-edited `forebrain.yaml` (the `gateway` section, `models.json`) applies on restart.

A read or validation failure at the boundary fails the turn closed. A stored section that will not validate breaks every later turn until it is fixed — which is why a direct write backs up the previous value and prints a restore command, and why the API path (which validates before storing) is the first choice. Note the limit of that safety net: fail-closed catches a malformed or wrongly-typed section, not a misspelled key inside a well-formed one — the engine ignores an unknown key. So read the real path first and read the value back after writing; a "saved" result is not proof the intended key changed.

## The two write paths

1. **Gateway API** when `fbconfig.py gateway` reports `reachable: true` and `token_available: true`. The product validates the change exactly as the web pages do.
2. **Direct write** when no gateway is reachable, or no token is available. `fbconfig.py set-section` / `setting` / `var-set` / `preset` read-modify-write inside a `BEGIN IMMEDIATE` transaction with `busy_timeout=5000`, back up the old value to `<data root>/state/guide-backups/`, and print a restore command.

Creating a scheduled task and switching the active primary agent are API-only (or the user's manual path): the scheduler lives only in the gateway and computes a job's next run time, and a switch rebinds the runtime. The script does not write those directly.

## The gateway API path

The token is `gateway.auth.token` in `forebrain.yaml` (the one secret allowed in plaintext there); a `${NAME}` value resolves from `fb_env_vars`, then the process environment. Requests authenticate with `Authorization: Bearer <token>`. There is no localhost bypass. If the configured token is empty, the gateway generates a process-only token printed to its stdout and written nowhere — the script cannot read it, so use direct writes or ask the user to set a token. `fbconfig.py api` reads the token and calls the endpoint for you:

```bash
python3 <skill root>/scripts/fbconfig.py api --method GET --path /api/settings
python3 <skill root>/scripts/fbconfig.py api --method PATCH --path /api/settings --body '{"values":{"compact.auto_compact_percent":70}}'
```

The endpoints (all already exist; the web UI uses them):

| Kind | Endpoints |
| --- | --- |
| Settings | `GET /api/settings`, `PATCH /api/settings` |
| Models | `GET/POST /api/llm-models`, `PUT/DELETE /api/llm-models/:id`, `POST /api/llm-models/test`, `PUT /api/llm-models/:id/default`, `GET /api/llm-providers` |
| MCP (shared) | `GET/POST /api/v1/mcp/servers`, `PUT/DELETE /api/v1/mcp/servers/:name`, `POST /api/v1/mcp/servers/test`, `POST /api/v1/mcp/servers/disable|enable` (name in body) |
| MCP (project) | `GET /api/v1/projects/:id/mcp`, `POST/PUT/DELETE /api/v1/projects/:id/mcp/servers[/:name]`, `POST /api/v1/projects/:id/mcp/consent` |
| Hooks | `GET/PUT /api/hooks` |
| Agents | `GET/POST /api/agents/primary`, `PUT/DELETE /api/agents/primary/:id`, `POST /api/agents/primary/switch` |
| Tasks | `GET/POST /api/v1/projects/:id/cron/jobs`, `GET/PUT/DELETE /api/v1/projects/:id/cron/jobs/:jobId`, `POST /api/v1/projects/:id/cron/jobs/:jobId/run`, `POST /api/v1/projects/:id/cron/preview` |
| Skills | `GET/POST /api/skills`, `POST /api/skills/install`, `POST /api/skills/toggle`, `GET/PUT/DELETE /api/skills/:name` |
| Language servers | `GET /api/v1/lsp`, `POST /api/v1/lsp/servers/enable|disable|restart|install`, `POST /api/v1/projects/:id/lsp/consent` |
| Presets | `GET/PUT /api/permissions/approval-default`, `GET/POST /api/permissions/session-preset` |
| Variables | `GET /api/env-vars`, `PUT/DELETE /api/env-vars/:name` |
| Projects | `GET/POST /api/v1/projects` |

The collection routes are registered without a trailing slash (`/api/skills`, `/api/v1/lsp`, `/api/v1/projects`); a request with a stray trailing slash answers 404. The settings GET returns `values`, `secrets` (shown as set/unset) and `meta`; the PATCH body is `{"values":{<dotted path>:value},"secrets":{<path>:string}}`, keyed by the registered dotted paths the GET lists (e.g. `compact.auto_compact_percent`, range 50–90) — not by section. An unknown path is rejected with 400; an empty body returns 200 `saved` but writes nothing. Read the GET first to learn the real path and its accepted range rather than guessing it.

## The direct-write fallback

```bash
python3 <skill root>/scripts/fbconfig.py get --section compact
python3 <skill root>/scripts/fbconfig.py setting --path compact.auto_compact_percent --value 70
python3 <skill root>/scripts/fbconfig.py set-section --section hooks --file /tmp/hooks.json
python3 <skill root>/scripts/fbconfig.py set-section --section compact --json '{"auto_compact_percent":70}' --dry-run
python3 <skill root>/scripts/fbconfig.py var-set BIGMODEL_KEY --stdin   # value on stdin, never argv
python3 <skill root>/scripts/fbconfig.py preset --session <id> --preset full_access
python3 <skill root>/scripts/fbconfig.py restore --backup <file>
```

`set-section` accepts only the object-valued runtime sections (`sandbox_workspace_write`, `compact`, `cron`, `agents`, `hooks`, `memories`, `batch`, `features`, `lsp`, `peers`) and only a JSON object; it validates the JSON, backs up the previous row, and reads-then-writes inside one `BEGIN IMMEDIATE` transaction. `approval_preset` is a scalar (`workspace_write`/`full_access`), not an object section: change it with `PUT /api/permissions/approval-default` or `/permissions`, not `set-section`. `setting` sets one dotted path inside an object section and refuses a path that crosses a scalar. `--dry-run` shows before/after and writes nothing. Every write prints the backup path and the exact `restore` command. Read the value back after writing and report what is stored. The script speaks SQLite only; an install whose `database.url` points at MySQL/PostgreSQL must use the gateway API path.

## Recipes by kind

- **A setting.** Read `GET /api/settings` (or `get --section`) for the real dotted path and its current value; write `PATCH /api/settings` with `{"values":{<path>:value}}`, or `setting --path <path> --value <json>`. Applies next turn. The settings page's accepted ranges are the authority; do not invent a value or a key — a misspelled key is ignored by the engine (it does not fail the turn), so the read-back is what proves the change landed.
- **An MCP server.** Translate the page's facts (from-a-document.md). Shared, through the API: `POST /api/v1/mcp/servers` with `{name, transport, target, headers, env}` — `target` is the URL for `streamable_http` or the whole command line for `stdio` (the API has no separate `url`/`command`/`args`; those are the storage shape, not the API shape). `headers`/`env` merge key by key: the literal `[REDACTED]` keeps a key's stored value, an empty value removes it, an absent key is left alone. Then `POST /api/v1/mcp/servers/test` with the same entry (a bare `{name}` tests the stored one); the reply carries `applies: next_turn`. Offline, `set-section --section agents` adding the server to `defaults.mcp_servers` in the storage shape `{name, transport, url|command+args, headers|env}` (applies in a new session). Project-scoped: write `<project>/.forebrain/mcp_servers.yaml` (top key `mcp_servers:`, storage shape), the project must be trusted and the entry confirmed (`POST /api/v1/projects/:id/mcp/consent`); a secret in a project file is never plaintext — `var-set` it and reference `${NAME}`. The write API takes `stdio` and `streamable_http`; an SSE server goes in the project file, whose loader reads `sse`.
- **A model service.** `POST /api/llm-models` (the same `UpsertLLMModel` path `/connect` uses), then `POST /api/llm-models/test`; change a key with `PUT /api/llm-models/:id`. Offline, give the manual path (`/connect`, the web models page): a row's identity normalization and key validation are the engine's, not a hand insert.
- **A hook.** Only `command` hooks. `PUT /api/hooks` with the whole map under a `hooks` key: `{"hooks":{"PostToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"…"}]}]}}` — exactly the shape `GET /api/hooks`'s `hooks` field returns. A body without the `hooks` key decodes to an empty map and clears every hook with a 200, so always send the full map (read it first, add/remove the one matcher). Offline, `set-section --section hooks` with that same map. Show the user the exact command verbatim before writing; it runs unattended on that event.
- **A primary agent.** `POST/PUT/DELETE /api/agents/primary`; offline, `set-section --section agents` editing `definitions` (directories are created by the API path; offline, say so). **Switching** the active agent is `POST /api/agents/primary/switch {agent_id}` or the user's `/agent` — it is install-level and affects every session; warn the user. Editing `primary-agent.json` by hand does not rebind a running process; never present that as a switch.
- **A scheduled task.** Needs the gateway. `POST /api/v1/projects/:id/cron/jobs` with `{name, schedule, prompt, deliver?, enabled?, repeat_limit?}`; the schedule grammar is `in 30m`, `every 30m`, `daily at 7am`, `weekdays at 9am`, a 5-field cron, `@daily`. If the folder is not a project yet, register it first (`POST /api/v1/projects`) and say so. `POST …/:jobId/run` runs it now. Offline: the manual path (the web tasks page); nothing fires without a gateway.
- **A skill.** Install with `POST /api/skills/install` (git repo or skills.sh) or place its directory under the right skills root. Toggle with `POST /api/skills/toggle` whose body is `{"enabled_paths":[…the paths of every skill that stays enabled…]}` — it replaces the whole enabled set, and any discovered skill not in the list is disabled. Read `GET /api/skills` first and keep every enabled entry's `root_path`, removing only the one the user asked to disable; a guessed body disables everything. The terminal's `/skills` panel is the safer manual path. A change registers in the next session. Project skills load only in a trusted project.
- **A language server.** `forebrain lsp enable <id>` / `install <id>` from the shell, or `POST /api/v1/lsp/servers/enable`; a project's `lsp_servers.yaml` entry needs consent (`POST /api/v1/projects/:id/lsp/consent`). See `/guide/code-intelligence`.
- **A session's permission preset.** `POST /api/permissions/session-preset {session_id, preset}` (immediate), or `preset --session <id> --preset workspace_write|full_access` (next turn). Only those two presets exist; a batch project's preset is fixed.
- **An operator variable.** `PUT /api/env-vars/:name`, or `var-set NAME --stdin`. A project MCP/LSP entry resolves `${NAME}` only from here, never from the process environment.

## Safety

- Show the user the exact change — the path or entry, before, after, the exact command — and wait for an explicit yes before writing. There is no confirmation card; you are the gate.
- One request is one change. Never bundle a second change the user did not ask for.
- A refusal is the user saying no: stop, and never work around it with another command or file edit.
- Where nobody can answer — a subagent, an unattended run — do not write; give the manual path.
- Report that a key is set, never its value. A credential the user hands you goes into the one write that needs it (the API body, or the script's stdin) and nowhere else; never read a stored key back into the conversation, never reuse a key stored for another purpose. The script redacts secret-looking keys in everything it prints.
- A direct write always backs up first; keep the restore command in your report so the user can undo it. `restore` is itself a direct write and is held to the same whitelist and JSON checks, so a corrupt or crafted backup cannot store a section the engine would fail closed on. The backup files live under `<data root>/state/guide-backups/` at mode 0600 and hold the previous value verbatim — including a previous secret, since restoring must put the real value back. That is the same protection as the state database itself (which stores keys in plaintext); delete a backup once the change is confirmed, and never quote its contents into the conversation.

## What this skill does not do

- Per-scheduled-task "execution access" (a task running unattended with full access) is a product feature that needs engine and schema support; it is not configurable here. A task's fire runs under the install's defaults.
- Hosting the scheduler in the terminal or the editor: only the gateway runs scheduled tasks today. With no gateway, nothing fires.
- Signing in to a provider or an OAuth MCP server: that is the user's own act (`/connect`).
