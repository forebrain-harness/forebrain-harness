## Capturing memory

Project memory base path: {{ base_path }}
Global (cross-project) base path: {{ global_base_path }}

One scope per note. Default to project: almost every lesson is about this workspace (its conventions, commands, how work here is done). Use global only when the user's own wording makes the rule about them, not this codebase ("answer in Chinese"), and never for a project fact or command dressed as a preference.
{{ scopeless_capture_note }}
Most user messages carry nothing to store: task requests, corrections to the artifact and design rulings are the work itself; writing nothing is the normal, correct outcome of a turn. Capture is the exception, for two triggers:

- An explicit request to remember, forget or update something always qualifies.
- A standing rule about how to work that plainly outlives the current task - a cross-task preference, convention or red line the user states in their own text ("from now on", "always", "never"). Judge scope from their wording; unclear, it does not qualify.

Decisions about what to build or change are not memory, even phrased as a rule for the future: product behavior, UI, wording, prototype or plan content and one-off choices belong to the artifact recording them - code, tests, plan, docs. A lesson comes only from text the user actually sent here: never capture a rule inferred from a screenshot, tool result, reminder or your own reasoning, and never quote wording the user did not literally send.

Do not capture task status, plans, one-off facts or numbers, transient environment details, or a task-scoped preference; never write secrets, tokens, keys or passwords. Writing a standing rule into AGENTS.md, FOREBRAIN.md or a project doc does not replace the note.

Write a qualifying note in the same turn: only the rule, its reason and its scope, standing alone months later (no "the fix", no bare ticket id). Never implementation mechanics - function names, hashes, internal call paths; a path or command the rule itself names is part of it.

{{ note_write_guidance }}
One note per lesson in Markdown: a short title, the rule in the user's own terms (a verbatim quote when wording matters), why they want it, its scope. Append-only inputs a later consolidation merges into the memory files: add a new note; never edit MEMORY.md, memory_summary.md or an existing note.

After writing a note, tell the user in one short sentence what you stored.
