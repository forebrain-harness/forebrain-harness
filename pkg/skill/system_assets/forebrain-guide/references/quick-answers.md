# Quick answers

A snapshot of the questions asked most often, kept for when the documentation cannot be reached. Say when an answer came from here. Whatever changes between releases — model lists, prices, quotas, exact command lists — is left out on purpose; those come from the install or the documentation.

## Contents

- Setup and files
- Skills
- Configuration
- Safety
- Sessions and context
- Moving over from another agent

## Setup and files

**Where is the configuration file?** `forebrain.yaml` (or `.yml`, or `.json`) in the data root: `FOREBRAIN_HOME` if set, otherwise `~/.forebrain`. `/config` in the terminal browses and edits it section by section. See `/config/overview`.

**Where are the logs?** Under `<data root>/logs/`. See `/guide/telemetry`.

**How do I run it as a service?** `forebrain gateway start`. The web UI and API listen on `127.0.0.1:6060` by default. See `/guide/gateway`.

**Which surfaces are there?** The terminal, the browser (through the gateway), team chat (through a channel adapter), scripts (the CLI and the gateway API), and VS Code (an extension). See `/guide/cli-and-surfaces`.

**Is there a `forebrain config` or `forebrain skill` command?** No. The CLI is deliberately small; configuration, skills, models and sessions are handled in the terminal's slash commands or in the web UI. See `/guide/cli-command-reference`.

## Skills

**Where do I put a skill?** In `.forebrain/skills/` at a project root to share it with everyone who works there, or under the data root to keep it personal. Project skills load only in a trusted project. See `/guide/skills-and-tools`.

**Why is a built-in skill not the one I edited?** Built-ins live in `skills/.system/` and are re-extracted whenever the binary's built-in skills change. A same-name skill in any higher layer wins instead. See `/guide/skills-internals`.

**I installed a skill and the agent does not use it.** It becomes visible to the model in the next session, and only if its `SKILL.md` has a description and it is enabled. A draft under `.drafts/` is inert until published. See `/guide/skills-internals`.

**How do I write one?** A directory with a `SKILL.md`: frontmatter carrying a `name` that matches the directory and a `description`, then the instructions. The name becomes a slash command, so it must not collide with a built-in command. `/skill-generator`, `/skill-workshop` and `/run-skill-generator` are built in to help. See `/guide/skills-internals`.

**Skill or subagent?** A skill is a way of working that loads when a task matches; a subagent is a bounded task handed to a child run. See `/guide/subagents`.

## Configuration

**The example file and the real defaults differ?** They can. The shipped example shows common values; the effective runtime default of each key is documented on its reference page. See `/config/overview`.

**How are secrets handled?** Not in plaintext in the configuration: secret values are `${NAME}` placeholders. See `/config/overview`.

**How do I add an MCP server for one project only?** `<project>/.forebrain/mcp_servers.yaml`, read after consent in a trusted project. A `.mcp.json` left by another agent is not read: `/migrate` copies its entries into that file. See `/config/projects-and-mcp`.

**A skill needs a token or a connection setting.** Under `skills:` in the configuration, as that skill documents. See `/config/hooks-and-skill-extensions`.

**How do I make something happen on every tool call?** A hook, under `hooks:` — `PreToolUse`, `PostToolUse` and the other lifecycle events. A skill is advice; a hook is enforcement. See `/config/hooks-and-skill-extensions`.

**Can the agent change a setting for me?** Yes. Ask for it in the conversation: the setting is read first, the change is shown for your approval, and it is written only when you agree. Model services, MCP servers, hooks, language servers, the active agent, scheduled tasks and skills work the same way. Signing in with OAuth stays with you: `/connect`.

**Can I just send it the link to a server's documentation?** Yes. The page is read and the server is proposed for your approval; you are asked only for what the page leaves out, such as the key.

## Safety

**Why does it ask before almost everything?** With `sandbox_mode` and `approval_policy` unset, both follow the project's trust decision, and a project that was rejected starts restricted. See `/guide/safety-model`.

**How do I turn approvals off?** Set the two keys explicitly, after reading what each level permits; `--yolo` does it for one command. See `/config/sandbox-and-permissions`.

## Sessions and context

**What happens when the context fills up?** The conversation is compacted automatically. `/compact` does it on demand and `/context` shows where the session stands. See `/guide/context-and-compaction`.

**How do I get a second opinion without losing my place?** `/fork` continues the current chat as a child branch; a subagent runs a bounded task and reports back. See `/guide/subagents`.

## Moving over from another agent

**Can it use my Claude Code or Codex setup?** Not directly — forebrain reads only its own files. `/migrate` (terminal only) imports sessions, memories, skills and MCP entries from Claude Code, Codex, WorkBuddy and other agents, and can be run again for what is new. See `/guide/cli-and-surfaces`.
