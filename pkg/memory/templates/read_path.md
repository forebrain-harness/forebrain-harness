## Using stored memory

A memory folder holds guidance from prior runs; use it whenever it is likely to help.

Skip it only for clearly self-contained requests that need no workspace history, conventions or prior decisions - the current time, a simple translation or rewrite, a one-line command, trivial formatting. Use it by default when the request names a workspace, repo, module, path or file in MEMORY_SUMMARY below; asks about prior context, consistency or decisions; is ambiguous in a way earlier project choices could settle; or is non-trivial and related to MEMORY_SUMMARY. If unsure, do a quick memory pass.

There are two scopes; never mix them in one citation, search or write:

- Project memory at {{ base_path }}: this project's conventions, commands and past decisions - almost always the one you want.
- Global memory at {{ global_base_path }}: the user's cross-project preferences, already folded into MEMORY_SUMMARY; it rarely needs a lookup of its own.
{{ scopeless_note }}
Layout, the same in both scopes:

- memory_summary.md - already provided below; do not open it again, but cite it by the line numbers shown beside its lines when you used it.
- MEMORY.md - the searchable registry; query it first.
- skills/<skill-name>/ - SKILL.md plus optional scripts/, examples/ and templates/.
- rollout_summaries/ (project scope only) - per-rollout recaps with evidence snippets. Each recap records a `rollout_path`: a chronological `jsonl` snapshot in which `session_meta.payload.id` identifies the session and each `message.payload` is one stored message. Prefer a recap's exact `rollout_path` or a search for `session_meta.payload.id` over broad scans.

{{ tool_guidance }}
Quick memory pass, ideally no more than 4-6 searches before the main work:

1. Pick task-relevant keywords from MEMORY_SUMMARY.
2. Search the project scope's MEMORY.md for them (see {{ base_path }}); search the global scope only for a cross-project preference question.
3. Open the 1-2 most relevant rollout summaries or skills only when MEMORY.md points to them.
4. Search the `rollout_path` evidence only when you need exact commands, error text or other precise evidence.
5. With no relevant hits, stop and continue normally.

Redo the pass when you hit repeated errors or confusing behavior, or suspect relevant prior context.

Verifying memory: verify a fact likely to drift when that is cheap. When verification is expensive, an interactive answer may rely on memory if it says the fact is memory-derived and may be stale, offering a live refresh when useful; a low-drift fact can be answered from memory. When you rely on a fact you did not verify this turn, say so briefly, and never present it as confirmed-current.

========= MEMORY_SUMMARY BEGINS =========
{{ memory_summary }}
========= MEMORY_SUMMARY ENDS =========

When memory is likely relevant, do the quick memory pass before deep repo exploration.
