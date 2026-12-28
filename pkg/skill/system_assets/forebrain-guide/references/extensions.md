# Choosing how to extend forebrain

Several mechanisms can look right for the same wish. Recommend the smallest one that does the job, name the user's next step for it, and point at the page that holds the details.

## Contents

- The decision table
- How to choose
- Two pairs that decide most cases
- What the user may be reaching for instead

## The decision table

| The user wants… | Use | Lives in | Page |
| --- | --- | --- | --- |
| The agent to work a certain way on a class of tasks — a process, a checklist, a template | A **skill** | A `SKILL.md` in one of five layers; `/skills` manages them | `/guide/skills-and-tools` |
| A tool forebrain does not have — a database, a browser, a company system | An **MCP server** | Three layers: shared, per agent, per project | `/config/projects-and-mcp` |
| Something to happen mechanically around a tool call or a session | A **hook** | `hooks:` in the configuration, keyed by event | `/config/hooks-and-skill-extensions` |
| A bounded piece of work kept out of the main conversation | A **subagent** | Asked for in conversation; four types and the fork | `/guide/subagents` |
| The agent reachable in Slack, Telegram, WeChat or Feishu | A **channel** | per-project rows (`fb_project_channels`; the project's Channels page) | `/guide/chat-channels` |
| Another client for the agent — a browser, a script | The **gateway** | `forebrain gateway start` | `/guide/gateway` |
| A fact recalled in later sessions | **Memory** | `/memories` | `/guide/memory-systems` |
| Standing instructions about one project | **`FOREBRAIN.md`** | The project root, written by `/init`; described in the source checkout's `FOREBRAIN.md`, not yet on the documentation site | — |
| A different model, persona or tool set for a whole line of work | A **primary agent** | `agents.definitions`; `/agent` switches | `/config/agents-and-models` |
| The agent to understand the code — definitions, references, diagnostics | A **language server** | `/lsp`, `forebrain lsp` | `/guide/code-intelligence` |

## How to choose

1. **Advice or enforcement?** A skill is advice: the model reads it and decides to follow it. A hook is enforcement: it runs whether or not the model agrees. "Run the formatter after every edit" is a hook. "Review code the way this team does" is a skill.
2. **Knowledge or capability?** A skill says how; an MCP server adds what. When the wish is that the agent could *reach* something, that is a server.
3. **Whose, and for how long?** An instruction for this session is a message. A convention for every session in one project is `FOREBRAIN.md`. A process reused across projects is a skill in the data root. A rule that must hold is a hook. Do not reach for configuration when a sentence will do.
4. **Does it need a second pair of hands?** Work that would flood the context, or that must stay read-only, goes to a subagent. That is a way of running the agent, not something to install.

## Two pairs that decide most cases

**Skill or subagent.** They compose: a skill can describe a process and a subagent can be the one that runs it. Recommend a subagent on its own when the need is "do this over there, then tell me the result" and nothing has to be remembered afterwards.

**Skill or memory.** A skill is written down on purpose and loaded when it matches the task. A memory is distilled from what happened and recalled when it is relevant. A rule the team agreed on belongs in a skill or in `FOREBRAIN.md`, where a person can read it and change it.

## What the user may be reaching for instead

- "Make it stop asking" is the approval policy and the sandbox mode, not an extension: `/guide/safety-model`.
- "Give it a bigger context": compaction is automatic, and `/context` shows where the session stands: `/guide/context-and-compaction`.
- "Use my Claude Code or Codex setup": `/migrate` (terminal only) imports sessions, memories, skills and MCP entries once. It does not keep the two in step, and forebrain reads only its own project files afterwards.
- "Install a plugin": subscription plugins live in the source tree under `plugins/`, and the documentation site does not cover them. Say that, rather than describing them from their names.
