# Finding the source for an answer

Where each source lives, the order to try them in, and how to read a page so the answer is the documentation's and not your memory's. Read this when the other bundled files do not settle the question.

## Contents

- Sources
- Order of lookup
- Every page of the documentation
- When the sources disagree
- When nothing answers the question
- Reading a page
- What stays local

## Sources

| Source | Where | Answers | Limit |
| --- | --- | --- | --- |
| The install | `forebrain --version`, `forebrain --help`, the configuration file, `/status`, `/config`, `/mcp`, `/lsp` | What this install does and has | Nothing about intent, or about defaults nobody wrote down |
| Documentation, source checkout | `<source checkout>/forebrain-harness.github.io/docs/` — English under `guide/`, `config/` and `develop/`; the Chinese mirror under `zh/` | The exact text, greppable, with line numbers | Exists only inside a forebrain source checkout: the directory is a separate repository |
| Documentation, public site | `https://forebrain-harness.github.io` followed by the page path; Chinese under `https://forebrain-harness.github.io/zh`; the source is the `forebrain-harness.github.io` repository on GitHub | Available anywhere | HTML only; describes the latest release, which may not be the installed one |
| Contributor docs | In the source checkout: `README.md`, `FOREBRAIN.md`, `CONTRIBUTING.md`, `CHANGELOG.md`, `docs/deploy/`, `docs/integration/`, `editors/vscode/README.md` | Building, releasing, deploying, release history | Written for the people who build it |
| This skill | `references/quick-answers.md` and the other files here | Finding the right page; an answer when the documentation is unreachable | A snapshot from the day this binary was built |

The public site serves HTML only. Asking for a page as markdown, or for an `llms.txt` index, returns neither. Fetch the page and let the fetch tool convert it. With the source checkout, read the markdown instead: the same text, without the navigation.

## Order of lookup

1. Reuse what the conversation already fixed: the surface, the version, the project. Do not ask twice.
2. A general question — how something works, what an option means — needs nothing from the install. Go straight to the documentation.
3. A question about the user's own install: read the value in question first, then report what you observed and where you read it. What could not be read stays unknown. Do not fill it in from the documented default.
4. Find the page in the list below and read the section that covers the question.
5. A release question: read the changelog entry for the version in question — the user's, not the newest.
6. The bundled answers come last, only when the documentation is out of reach, and with that said out loud.

## Every page of the documentation

Twenty-five pages. Each ends with a "Where Next" or "Related" list; follow it when the section you read points elsewhere, instead of guessing a URL.

| Page | Covers |
| --- | --- |
| `/guide/getting-started` | Install, the first session, a short tour |
| `/guide/what-you-can-do` | The feature overview, one section per capability |
| `/guide/cli-and-surfaces` | Choosing between terminal, browser, chat and scripts |
| `/guide/cli-command-reference` | Every supported CLI command and flag, and the commands deliberately not provided |
| `/guide/gateway` | Running the web UI and API as a service |
| `/guide/chat-channels` | Adapters for Slack, Telegram, WeChat, Feishu and more |
| `/guide/code-intelligence` | Language servers: the built-in catalog, consent, the commands |
| `/guide/memory-systems` | What the agent remembers and how to steer it |
| `/guide/memory-internals` | How memory is written, read and isolated |
| `/guide/subagents` | The typed subagents and when to delegate |
| `/guide/agent-collaboration-modes` | Primary agents, forks, typed subagents, fanout |
| `/guide/skills-and-tools` | What a skill is, the five layers, `/skills`, the built-in tools |
| `/guide/skills-internals` | The `SKILL.md` contract, load priority, the trust gate, when a change takes effect |
| `/guide/safety-model` | Trust, sandbox and approvals |
| `/guide/context-and-compaction` | When compaction runs, checkpoints, `/context` |
| `/guide/architecture` | The layers of the system and how a request flows through them |
| `/guide/telemetry` | Spans, debug logs, where output goes |
| `/config/overview` | How configuration is resolved, secrets, defaults, the scope map |
| `/config/runtime-gateway-and-channels` | Runtime settings, `gateway`, every channel adapter, environment overrides |
| `/config/agents-and-models` | Named agents, provider chains, agent defaults, guardrails |
| `/config/projects-and-mcp` | Projects and the three layers of MCP configuration |
| `/config/sandbox-and-permissions` | `sandbox_mode`, `approval_policy`, filesystem and network rules |
| `/config/memory-and-runtime-features` | `compact` and `memories` |
| `/config/hooks-and-skill-extensions` | `hooks` events and fields; `skills` settings |
| `/develop/build-and-release` | Building the binary, containers, npm packages |

Every page exists in Chinese as well. A link is the site followed by the path — `https://forebrain-harness.github.io/guide/gateway` — and the Chinese page is the same with `/zh` in front: `https://forebrain-harness.github.io/zh/guide/gateway`.

## When the sources disagree

Name the conflict, then follow these rules:

- **On what the install does**: the install wins. The page may describe a newer or an older release, so report the version you checked.
- **On what an option is supposed to mean**: the documentation wins. An observed value answers "what is set", never "what it means".
- **The bundled files against anything**: the bundled files lose. They are the oldest copy in the room.
- **Two documentation pages**: for a setting prefer the reference page under `/config/`, for behavior the guide page, and for both prefer the page whose surface matches the question. Still unresolved: give both accounts.

A typo in a configuration file is not a conflict to smooth over. An unknown key is ignored rather than refused, so a setting that "has no effect" is often misspelled: compare the user's key with the reference page.

## When nothing answers the question

- Check the product's own account of itself before concluding. `forebrain --help` lists commands, the session lists its own, `/status` shows the session's configuration. Documentation lags a binary; a binary rarely lists what it does not have.
- Make one more targeted search of the documentation, by the feature's name as the product spells it. Then stop: repeating a failed search under the same conditions proves nothing.
- Answer what the sources support and name what they do not. "Not documented" is an answer. "Unsupported" is a claim the documentation would have to make, and a missing page cannot make it.
- When the question is really a defect, say what evidence would show it and point to the project's issue tracker on GitHub. File nothing on the user's behalf unless asked.

## Reading a page

- An HTTP 200 is not verification, and neither are a title, a navigation block or a search snippet. The text you read has to address the question; otherwise you have not read a source.
- A page that fails to load gets one retry. Then fall back to the bundled answers and say so. One failed fetch does not prove the page does not exist.
- For a question in Chinese, read the page under `/zh/` and link that one. Do not stitch an answer together from two language versions, or from pages about different surfaces.
- Quoting a document is fine; quoting it at length is not. Paraphrase, and link.

## What stays local

The install is full of material that belongs to the user: transcripts, source code, paths, tokens. Looking at it to answer a question about it is the job. Sending it anywhere is not.

- Search engines and fetched URLs get a public product name and a generic feature term — nothing from a log, a transcript, a configuration file or a project path.
- Never read a credential in order to report it. Whether a key is set is the fact the user needs.
- Session history and credentials live in the state database under the data root. Do not open or copy it to answer a usage question; `/status` and the web UI already report what it holds.
