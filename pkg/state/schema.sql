
-- Projects bind a working directory to the settings that travel with it:
-- instructions the sessions carry, a memory scope, and a resource-access
-- switch. The primary agent is the tenant; the project key is the memory
-- identity of the bound root. Every ordinary session belongs to a project,
-- and one agent has at most one project per root — that uniqueness is what
-- lets two surfaces opening the same directory converge on one row.
CREATE TABLE fb_projects (
  id TEXT PRIMARY KEY,
  agent_id TEXT NOT NULL CHECK (TRIM(agent_id) <> ''),
  name TEXT NOT NULL,
  icon TEXT NOT NULL DEFAULT '',
  description TEXT NOT NULL DEFAULT '',
  instructions TEXT NOT NULL DEFAULT '',
  root TEXT NOT NULL,
  project_key TEXT NOT NULL,
  memory_scope TEXT NOT NULL DEFAULT 'shared' CHECK (memory_scope IN ('shared', 'project_only')),
  resource_access INTEGER NOT NULL DEFAULT 1 CHECK (resource_access IN (0, 1)),
  pinned INTEGER NOT NULL DEFAULT 0 CHECK (pinned IN (0, 1)),
  -- The directory the project's "save to" dialog last uploaded into, relative
  -- to the root with '/' separators. '' is the project root itself, and a
  -- directory since deleted falls back to the root when the dialog opens.
  last_attach_dir TEXT NOT NULL DEFAULT '',
  -- What kind of project this is (office | coding | batch). A conversation
  -- copies it into fb_sessions.project_type when it is born, so changing it
  -- only reaches the conversations started afterwards.
  project_type TEXT NOT NULL DEFAULT 'coding' CHECK (project_type IN ('office', 'coding', 'batch')),
  -- Whether this batch project's tasks run inside their task boundary. A
  -- project copies the install's batch.sandbox_default when it is created, or
  -- when its type is changed to batch, and owns the value from then on.
  -- Meaningless outside a batch project, and meaningless where no sandbox
  -- exists at all — there a batch task runs with full access either way.
  batch_sandbox INTEGER NOT NULL DEFAULT 1 CHECK (batch_sandbox IN (0, 1)),
  -- Where a batch project's end-of-execution notifications go: a JSON array of
  -- {"channel","target"} pairs, written from the project's settings page. A
  -- task that came in through a channel answers its own chat instead; an empty
  -- list means "tell nobody" (plan 151).
  task_notify_json TEXT NOT NULL DEFAULT '[]',
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
) STRICT;
CREATE INDEX idx_fb_projects_agent_updated ON fb_projects(agent_id, updated_at DESC);
CREATE UNIQUE INDEX idx_fb_projects_agent_root_unique ON fb_projects(agent_id, root);

-- One delivery channel a project owns: the bot or webhook account that carries
-- conversations in for the project and pushes their answers back out. A
-- channel belongs to a project the way its conversations do, so deleting the
-- project takes its channels with it.
--
-- A secret field is stored in plaintext (owner 2026-11-07, plan 268): the pages
-- only ever see a mask, and the value is the one the channel speaks with.
-- account_key is the account's identity (a bot token's hash, an app id): one
-- account belongs to exactly one project, so it is unique where it is set — an
-- empty key (a channel with no account yet) is not constrained.
CREATE TABLE fb_project_channels (
  project_id TEXT NOT NULL REFERENCES fb_projects(id) ON DELETE CASCADE,
  kind TEXT NOT NULL CHECK (TRIM(kind) <> ''),
  enabled INTEGER NOT NULL DEFAULT 0 CHECK (enabled IN (0, 1)),
  config_json TEXT NOT NULL DEFAULT '{}',
  account_key TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  PRIMARY KEY (project_id, kind)
) STRICT;
CREATE UNIQUE INDEX idx_fb_project_channels_account ON fb_project_channels(account_key) WHERE account_key <> '';

-- The compact/context-reset pointers reference fb_messages rows, and
-- fb_messages references this table back; SQLite checks foreign keys at DML
-- time, not at create time, so the cycle is declarable.
CREATE TABLE fb_sessions (
  id TEXT PRIMARY KEY,
  agent_id TEXT NOT NULL CHECK (TRIM(agent_id) <> ''),
  -- A session is born titled with its own id ("unnamed") and is named from
  -- its first visible user message by an atomic conditional update.
  title TEXT NOT NULL CHECK (TRIM(title) <> ''),
  parent_session_id TEXT REFERENCES fb_sessions(id) ON DELETE SET NULL,
  project_id TEXT REFERENCES fb_projects(id) ON DELETE SET NULL,
  origin TEXT NOT NULL DEFAULT 'native' CHECK (origin IN ('native', 'migrated')),
  -- source marks what a session is FOR ('' = an ordinary conversation,
  -- 'workshop' = a skill-workshop task): the chat drawer filters on it so a
  -- workshop task stays out of the conversation list.
  source TEXT NOT NULL DEFAULT '',
  -- The project type this conversation was born with (office | coding |
  -- batch), frozen at birth like source and agent_id.
  project_type TEXT NOT NULL DEFAULT 'coding' CHECK (project_type IN ('office', 'coding', 'batch')),
  cwd TEXT NOT NULL DEFAULT '',
  git_branch TEXT NOT NULL DEFAULT '',
  memory_mode TEXT NOT NULL DEFAULT 'disabled',
  memory_source TEXT NOT NULL DEFAULT '',
  initial_window_id TEXT NOT NULL DEFAULT '',
  compact_boundary_message_id INTEGER REFERENCES fb_messages(id) ON DELETE SET NULL,
  context_reset_message_id INTEGER REFERENCES fb_messages(id) ON DELETE SET NULL,
  created_at INTEGER NOT NULL CHECK (created_at > 0),
  updated_at INTEGER NOT NULL CHECK (updated_at > 0),
  UNIQUE (id, agent_id)
) STRICT;
CREATE INDEX idx_fb_sessions_agent_updated ON fb_sessions(agent_id, updated_at DESC);
CREATE INDEX idx_fb_sessions_agent_project ON fb_sessions(agent_id, project_id, updated_at DESC);
CREATE INDEX idx_fb_sessions_parent ON fb_sessions(parent_session_id) WHERE parent_session_id IS NOT NULL;


-- The stored transcript. visibility hides a row from display and from the
-- next model request while keeping it on disk: 'repaired' marks a mechanical
-- transcript repair, 'withdrawn' a message the user deliberately took back,
-- 'rewound' a message moved aside by "rewind to before a message" (put back
-- as 'visible' when that rewind is undone).
CREATE TABLE fb_messages (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  session_id TEXT NOT NULL REFERENCES fb_sessions(id) ON DELETE CASCADE,
  run_id TEXT REFERENCES fb_runs(id) ON DELETE SET NULL,
  role TEXT NOT NULL CHECK (role IN ('user', 'assistant', 'tool', 'reasoning', 'system')),
  visibility TEXT NOT NULL DEFAULT 'visible' CHECK (visibility IN ('visible', 'repaired', 'withdrawn', 'rewound')),
  content TEXT NOT NULL,
  parts TEXT NOT NULL DEFAULT '[]',
  message_id TEXT NOT NULL DEFAULT '',
  model TEXT NOT NULL DEFAULT '',
  usage_json TEXT NOT NULL DEFAULT '',
  tool_step_id TEXT NOT NULL DEFAULT '',
  tool_meta_json TEXT NOT NULL DEFAULT '',
  exec_started_at_ms INTEGER,
  exec_finished_at_ms INTEGER,
  exec_duration_ms INTEGER,
  created_at INTEGER NOT NULL,
  -- Execution timing belongs to the row's own work: a tool call, or a shell
  -- command the user ran. A run's timing lives on fb_runs.
  CHECK (exec_started_at_ms IS NULL OR role IN ('tool', 'user')),
  CHECK ((exec_started_at_ms IS NULL) = (exec_finished_at_ms IS NULL)
     AND (exec_finished_at_ms IS NULL) = (exec_duration_ms IS NULL))
) STRICT;
CREATE INDEX idx_fb_messages_session_visibility ON fb_messages(session_id, visibility);
CREATE INDEX idx_fb_messages_run ON fb_messages(run_id) WHERE run_id IS NOT NULL;

-- One row per file a file tool wrote in a conversation: the record behind
-- "rewind to before a message" and the workbench's changed-files list. Only
-- the file tools (write_file, edit_file, apply_patch) write here; a change a
-- shell command made is not recorded and cannot be rewound. The row keys the
-- write to the conversation (session_id), the run and step that made it, and
-- the user message whose turn it belongs to (anchor_message_id): rewinding to
-- before that message restores every file changed at or after it.
CREATE TABLE fb_file_changes (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  session_id TEXT NOT NULL REFERENCES fb_sessions(id) ON DELETE CASCADE,
  run_id TEXT NOT NULL DEFAULT '',
  step_id TEXT NOT NULL DEFAULT '',
  -- The fb_messages row id of the user message this write's turn belongs to.
  anchor_message_id INTEGER NOT NULL DEFAULT 0,
  -- Absolute, normalized path of the file the tool wrote.
  path TEXT NOT NULL,
  -- 1 when the file existed before the write, 0 when the tool created it.
  existed_before INTEGER NOT NULL DEFAULT 0 CHECK (existed_before IN (0, 1)),
  -- Snapshot of the file's bytes before the write; empty when it did not exist.
  before_snapshot TEXT NOT NULL DEFAULT '',
  -- sha256 of the file's bytes after the write; empty when the write deleted it.
  after_sha256 TEXT NOT NULL DEFAULT '',
  deleted INTEGER NOT NULL DEFAULT 0 CHECK (deleted IN (0, 1)),
  -- Git-style mode the file had before the write: 33188 (0100644) for a plain
  -- file, 33261 (0100755) for an executable one, 33206 (0120000) for a
  -- symlink whose snapshot holds the link target.
  before_mode INTEGER NOT NULL DEFAULT 33188,
  -- What wrote the row: a file tool ('file_tool') or a shell command ('shell').
  origin TEXT NOT NULL DEFAULT 'file_tool',
  created_at_ms INTEGER NOT NULL
) STRICT;
CREATE INDEX idx_fb_file_changes_session_anchor ON fb_file_changes(session_id, anchor_message_id);
CREATE INDEX idx_fb_file_changes_session_path ON fb_file_changes(session_id, path);

-- One row per "rewind to before this message". It records the rewind and the
-- state that makes it undoable: while it is pending the surface offers "undo"
-- and the rows it hid and the files it restored can be put back; the first new
-- user message after it fixes it in place. An undone rewind's row is deleted.
CREATE TABLE fb_rewinds (
  id TEXT PRIMARY KEY,
  session_id TEXT NOT NULL REFERENCES fb_sessions(id) ON DELETE CASCADE,
  anchor_message_id INTEGER NOT NULL,
  mode TEXT NOT NULL CHECK (mode IN ('both', 'chat', 'code')),
  -- The sequence of the first fb_session_events row the rewind hides; 0 when
  -- no events are hidden (a code-only rewind).
  hidden_event_seq_from INTEGER NOT NULL DEFAULT 0,
  -- JSON: the files the rewind restored, each with the snapshot of the bytes
  -- as they were just before the rewind (for undo) and whether it existed then.
  files_json TEXT NOT NULL DEFAULT '[]',
  state TEXT NOT NULL CHECK (state IN ('pending', 'fixed')),
  created_at_ms INTEGER NOT NULL,
  -- The paths the person excluded from the restore, so fixing the rewind in
  -- place keeps the ledger rows of exactly those paths.
  keep_paths_json TEXT NOT NULL DEFAULT ''
) STRICT;
CREATE INDEX idx_fb_rewinds_session_state ON fb_rewinds(session_id, state);

-- Paths a savepoint's snapshot tracking cannot restore, so the rewind dialog
-- and the workbench can say what a rewind to before a message leaves alone.
-- anchor_message_id 0 means "always shown": branch pruning never deletes it.
CREATE TABLE fb_savepoint_gaps (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  session_id TEXT NOT NULL REFERENCES fb_sessions(id) ON DELETE CASCADE,
  anchor_message_id INTEGER NOT NULL DEFAULT 0,
  path TEXT NOT NULL,
  reason TEXT NOT NULL,
  created_at_ms INTEGER NOT NULL
) STRICT;
CREATE INDEX idx_fb_savepoint_gaps_session ON fb_savepoint_gaps (session_id, anchor_message_id);

-- Surface-specific browsing state is deliberately separate from transcript
-- and model context. Rebuilding history never mutates it, and clearing model
-- context never erases where the user was reading.
CREATE TABLE fb_session_ui_state (
  session_id TEXT NOT NULL REFERENCES fb_sessions(id) ON DELETE CASCADE,
  surface TEXT NOT NULL,
  state_json TEXT NOT NULL DEFAULT '{}',
  updated_at INTEGER NOT NULL,
  PRIMARY KEY (session_id, surface)
) STRICT, WITHOUT ROWID;

-- One session's own effective primary-model choice. It is restored whenever
-- that session becomes active; updates are last-write-wins. The model row id
-- names which configuration (two rows can share provider+model), provider/model
-- stay for display and as the fallback for rows written before ids existed,
-- and credentials, base URLs and other provider params always refresh from the
-- live model table.
CREATE TABLE fb_session_model_state (
  session_id TEXT NOT NULL REFERENCES fb_sessions(id) ON DELETE CASCADE,
  provider TEXT NOT NULL,
  model TEXT NOT NULL,
  effort TEXT NOT NULL DEFAULT '',
  -- The fb_llm_models row this selection names. '' for a row written before
  -- model ids existed; readers fall back to provider+model for those.
  model_id TEXT NOT NULL DEFAULT '',
  updated_at INTEGER NOT NULL,
  PRIMARY KEY (session_id)
) STRICT, WITHOUT ROWID;

-- One session's own approval-preset choice (the read-only / default /
-- full-access pair of approval mode and sandbox mode). The row is what the
-- session actually runs under once restored, on either surface; the source
-- column records who last set it (picker | yolo | observed) and is for the
-- backend and logs only. Single approvals (accept_for_session) are
-- deliberately not persisted — only the preset pair is.
CREATE TABLE fb_session_permission_state (
  session_id TEXT NOT NULL REFERENCES fb_sessions(id) ON DELETE CASCADE,
  preset TEXT NOT NULL,
  source TEXT NOT NULL,
  updated_at INTEGER NOT NULL,
  PRIMARY KEY (session_id)
) STRICT, WITHOUT ROWID;

-- One session's observed media rejections, coarsely: a provider that refused a
-- kind of media for this conversation is remembered per provider+model+media, so
-- the next request on that model is withheld instead of sent to be refused
-- again. A model switch is the recovery the refusal sentence already points at,
-- and it is free here because the lookup is keyed by the model in force. Only a
-- turn whose request would actually carry that kind consults the row.
--
-- The kind is part of the key rather than a detail of the row (owner
-- 2026-11-12): a conversation refused a PDF must still send its pictures, and
-- one refused an image must still send its PDF, so those are two rows.
-- 'image' is the kind every row written before this column existed meant.
--
-- It lives beside the session for the reason fb_session_model_state does: a
-- resumed session should not pay the refusal twice, and the record is released
-- when the session it belongs to is.
CREATE TABLE fb_session_image_refusals (
  session_id TEXT NOT NULL REFERENCES fb_sessions(id) ON DELETE CASCADE,
  provider TEXT NOT NULL,
  model TEXT NOT NULL,
  media TEXT NOT NULL DEFAULT 'image',
  reason TEXT NOT NULL DEFAULT '',
  observed_at INTEGER NOT NULL,
  PRIMARY KEY (session_id, provider, model, media)
) STRICT, WITHOUT ROWID;

-- Prompt state frozen for the life of a session. Content injected ahead of the
-- conversation (the skills catalog, the memory instruction) must stay
-- byte-identical for every request of a session or the provider's cached prefix
-- is re-billed from the first token, so the first render is kept here and
-- replayed. It lives with the session rather than in process memory for two
-- reasons: a resumed session gets the same bytes back after a restart, and the
-- value is released when the session it belongs to is, instead of accumulating
-- for the life of a long-running gateway.
CREATE TABLE fb_session_prompt_state (
  session_id TEXT NOT NULL REFERENCES fb_sessions(id) ON DELETE CASCADE,
  key TEXT NOT NULL,
  value TEXT NOT NULL,
  updated_at INTEGER NOT NULL,
  PRIMARY KEY (session_id, key)
) STRICT, WITHOUT ROWID;

-- An approval action belongs to one conversation: session_id is the tenant
-- boundary the list API filters by, and the wait that blocks on the action
-- carries the run-level identity.
CREATE TABLE fb_actions (
  id TEXT PRIMARY KEY,
  session_id TEXT NOT NULL REFERENCES fb_sessions(id) ON DELETE CASCADE,
  kind TEXT NOT NULL,
  status TEXT NOT NULL CHECK (status IN ('pending', 'answered', 'approved', 'denied', 'cancelled', 'expired', 'error')),
  payload_json TEXT NOT NULL,
  answer_json TEXT NOT NULL DEFAULT '',
  error TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
) STRICT;
CREATE INDEX idx_fb_actions_session_status ON fb_actions(session_id, status, updated_at DESC);
CREATE INDEX idx_fb_actions_pending_created ON fb_actions(created_at) WHERE status = 'pending';

CREATE TABLE fb_runs (
  id TEXT PRIMARY KEY,
  session_id TEXT NOT NULL REFERENCES fb_sessions(id) ON DELETE CASCADE,
  parent_run_id TEXT REFERENCES fb_runs(id) ON DELETE CASCADE,
  input_text TEXT NOT NULL,
  status TEXT NOT NULL CHECK (status IN ('running', 'waiting_action', 'done', 'failed', 'cancelled')),
  usage_prompt_tokens INTEGER NOT NULL DEFAULT 0,
  usage_completion_tokens INTEGER NOT NULL DEFAULT 0,
  usage_cache_read_tokens INTEGER NOT NULL DEFAULT 0,
  usage_cache_creation_tokens INTEGER NOT NULL DEFAULT 0,
  usage_llm_calls INTEGER NOT NULL DEFAULT 0,
  -- Wall-clock time spent waiting on model requests during this run. The
  -- denominator of the output rate; 0 for a run that never wrote one (an
  -- older row, or a run that failed before any call returned).
  usage_llm_ms INTEGER NOT NULL DEFAULT 0,
  started_at_ms INTEGER,
  finished_at_ms INTEGER,
  worked_ms INTEGER,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  -- owner is the process driving the run, meaningful only while it is
  -- running: a run whose owner stops renewing its lease is abandoned and is
  -- reaped by whichever process notices first. '' means no live process
  -- vouches for it (pre-owner rows, or an owner that deregistered).
  owner TEXT NOT NULL DEFAULT '',
  -- How long the turn waited for the model's first output, measured once by
  -- the surface that ran it; NULL for a run that never produced output or
  -- was stored before turns kept this.
  first_token_ms INTEGER,
  -- The surface that ran the turn owns its clock and records all three when
  -- the run completes; a run that never completed has none.
  CHECK ((started_at_ms IS NULL) = (finished_at_ms IS NULL)
     AND (finished_at_ms IS NULL) = (worked_ms IS NULL))
) STRICT;
CREATE INDEX idx_fb_runs_session ON fb_runs(session_id, updated_at DESC);
CREATE INDEX idx_fb_runs_parent ON fb_runs(parent_run_id) WHERE parent_run_id IS NOT NULL;
CREATE INDEX idx_fb_runs_active ON fb_runs(status, updated_at DESC) WHERE status IN ('running', 'waiting_action');
-- The session-exclusivity check CreateRun runs before inserting a primary
-- run: one live primary run per session, where live means parked on an
-- approval or running under an owner with a fresh lease.
CREATE INDEX idx_fb_runs_session_live ON fb_runs(session_id)
  WHERE parent_run_id IS NULL AND status IN ('running', 'waiting_action');

-- One row per living forebrain process, renewed on a lease interval. Its
-- absence (or a stale heartbeat) is what marks that process's running runs
-- as abandoned. The last three columns are the replica registration a
-- multi-replica deployment reads: where the other replicas reach this one,
-- which machine it runs on, and whether it is a gateway (which serves the
-- internal endpoints) or a terminal (which nothing forwards to).
CREATE TABLE fb_run_owners (
  owner TEXT PRIMARY KEY CHECK (TRIM(owner) <> ''),
  heartbeat_at_ms INTEGER NOT NULL,
  internal_addr TEXT NOT NULL DEFAULT '',
  host TEXT NOT NULL DEFAULT '',
  kind TEXT NOT NULL DEFAULT ''
) STRICT;

-- One lease per background singleton that only one replica of a shared
-- database may run at a time — a long-connection or polling chat channel today.
-- The holder renews expires_at_ms; a replica that finds it in the past takes
-- over. A row is never updated in place by a loser: the acquire is a
-- compare-and-swap on that column.
CREATE TABLE fb_leases (
  name TEXT PRIMARY KEY CHECK (TRIM(name) <> ''),
  holder TEXT NOT NULL,
  expires_at_ms INTEGER NOT NULL
) STRICT;

-- The single, ordered record of everything a conversation and its runs did.
-- sequence is the conversation cursor surfaces page by; run_id scopes a row to
-- the run that produced it, which is how run-level readers (goal state, the
-- run events API, tool audit) read the same log. Unlike the old run-step
-- ledger it orders parent, child and background-agent events without relying
-- on wall-clock ties.
CREATE TABLE fb_session_events (
  sequence INTEGER PRIMARY KEY AUTOINCREMENT,
  session_id TEXT NOT NULL REFERENCES fb_sessions(id) ON DELETE CASCADE,
  run_id TEXT REFERENCES fb_runs(id) ON DELETE CASCADE,
  event_id TEXT NOT NULL,
  event_type TEXT NOT NULL,
  payload_json TEXT NOT NULL DEFAULT '{}',
  occurred_at_ms INTEGER NOT NULL,
  UNIQUE (session_id, event_id)
) STRICT;
CREATE INDEX idx_fb_session_events_session ON fb_session_events(session_id);
CREATE INDEX idx_fb_session_events_session_type ON fb_session_events(session_id, event_type);
CREATE INDEX idx_fb_session_events_run_type ON fb_session_events(run_id, event_type) WHERE run_id IS NOT NULL;

-- One wait per run: the run is parked at exactly one approval. The resume
-- lease fields are typed columns so each fencing transition is one
-- conditional UPDATE instead of a read-modify-write over a JSON blob.
CREATE TABLE fb_run_waits (
  run_id TEXT PRIMARY KEY REFERENCES fb_runs(id) ON DELETE CASCADE,
  action_id TEXT NOT NULL UNIQUE REFERENCES fb_actions(id) ON DELETE CASCADE,
  tool_name TEXT NOT NULL,
  tool_input_json TEXT NOT NULL,
  session_snapshot_json TEXT NOT NULL DEFAULT '',
  agent_id TEXT NOT NULL DEFAULT '',
  subagent_type TEXT NOT NULL DEFAULT '',
  subagent_run_id TEXT REFERENCES fb_runs(id) ON DELETE SET NULL,
  sandbox_profile TEXT NOT NULL DEFAULT '',
  requested_profile TEXT NOT NULL DEFAULT '',
  profile_elevation INTEGER NOT NULL DEFAULT 0 CHECK (profile_elevation IN (0, 1)),
  resume_owner TEXT NOT NULL DEFAULT '',
  resume_claimed_at_ms INTEGER,
  resume_phase TEXT NOT NULL DEFAULT '' CHECK (resume_phase IN ('', 'claimed', 'execution_started', 'outcome_uncertain')),
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
) STRICT;
CREATE INDEX idx_fb_run_waits_subagent_run ON fb_run_waits(subagent_run_id) WHERE subagent_run_id IS NOT NULL;

-- One row per physical model request a run made: the attempt ledger behind
-- "how many times did this answer try, and what did each one cost". A logical
-- request (one pass through the network-retry wrapper) spans N physical
-- attempts; call orders the logical requests, attempt the physical tries
-- within one, and the two together name one row. Transport failures report no
-- usage — the usage frame arrives with a response that never came — so the
-- token columns are nullable rather than zero: NULL means "not reported",
-- never an estimate. streaming is NULL where the run layer cannot observe it
-- (see the prototype notes); status is the HTTP status, 0 for transport
-- errors. The row follows its run: deleting the session or the run takes the
-- ledger with it, the same cascade fb_runs already owns.
CREATE TABLE fb_llm_attempts (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  run_id TEXT NOT NULL REFERENCES fb_runs(id) ON DELETE CASCADE,
  call INTEGER NOT NULL,
  attempt INTEGER NOT NULL,
  streaming INTEGER,
  status INTEGER NOT NULL DEFAULT 0,
  error TEXT NOT NULL DEFAULT '',
  wait_ms INTEGER NOT NULL DEFAULT 0,
  elapsed_ms INTEGER NOT NULL DEFAULT 0,
  input_tokens INTEGER,
  output_tokens INTEGER,
  cache_read_tokens INTEGER,
  cache_creation_tokens INTEGER,
  outcome TEXT NOT NULL CHECK (outcome IN ('success', 'failed', 'kept-partial', 'cancelled')),
  created_at_ms INTEGER NOT NULL
) STRICT;
CREATE INDEX idx_fb_llm_attempts_run ON fb_llm_attempts(run_id, id);

CREATE TABLE fb_files (
  id TEXT PRIMARY KEY,
  session_id TEXT NOT NULL REFERENCES fb_sessions(id) ON DELETE CASCADE,
  original_name TEXT NOT NULL,
  media_type TEXT NOT NULL,
  size_bytes INTEGER NOT NULL,
  sha256 TEXT NOT NULL,
  storage_backend TEXT NOT NULL CHECK (storage_backend IN ('local', 's3')),
  storage_bucket TEXT NOT NULL DEFAULT '',
  storage_key TEXT NOT NULL,
  -- Where the original lives when the upload was saved into the project the
  -- session belongs to: a path under the project root with '/' separators,
  -- and storage_key left empty. '' means the original is under the workspace's
  -- files directory, keyed by storage_key as before.
  project_path TEXT NOT NULL DEFAULT '',
  parse_status TEXT NOT NULL CHECK (parse_status IN ('pending', 'running', 'done', 'failed')),
  parsed_text_path TEXT NOT NULL DEFAULT '',
  parse_error TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
) STRICT;
CREATE INDEX idx_fb_files_session ON fb_files(session_id);

-- project_key is the project scope (memories.ProjectKey) the thread this row
-- was extracted from was checked out in. It is required, not backfilled: a
-- thread with no resolvable project (a blank cwd — the gateway/channel case
-- with no launch directory) is never claimed for stage-1 extraction in the
-- first place, so every row here always has a scope to belong to. This is what
-- keeps phase-2 consolidation for one project from ever reading another
-- project's raw memory.
CREATE TABLE fb_memory_stage1_outputs (
  thread_id TEXT PRIMARY KEY,
  agent_id TEXT NOT NULL,
  project_key TEXT NOT NULL CHECK (TRIM(project_key) <> ''),
  source_updated_at INTEGER NOT NULL,
  raw_memory TEXT NOT NULL,
  rollout_summary TEXT NOT NULL,
  rollout_slug TEXT,
  generated_at INTEGER NOT NULL,
  usage_count INTEGER NOT NULL DEFAULT 0,
  last_usage INTEGER,
  selected_for_phase2 INTEGER NOT NULL DEFAULT 0 CHECK (selected_for_phase2 IN (0, 1)),
  selected_for_phase2_source_updated_at INTEGER,
  -- How far into the thread's transcript this extraction read: the id of the
  -- last fb_messages row it consumed. The next extraction of the same thread
  -- reads only what came after it and hands the model this row's result
  -- alongside, so re-extracting a long conversation costs the new turns, not
  -- the whole history. NULL means no row id was recorded (a row written before
  -- this column existed), which costs that thread one more full read.
  last_message_row_id INTEGER,
  -- The thread's tenant is the session's; the composite key makes the database
  -- hold them equal instead of trusting every writer to.
  FOREIGN KEY (thread_id, agent_id) REFERENCES fb_sessions(id, agent_id) ON DELETE CASCADE
) STRICT;

CREATE INDEX idx_fb_memory_stage1_agent_project
  ON fb_memory_stage1_outputs(agent_id, project_key, source_updated_at DESC, thread_id DESC);

CREATE TABLE fb_memory_jobs (
  kind TEXT NOT NULL,
  job_key TEXT NOT NULL,
  agent_id TEXT NOT NULL CHECK (TRIM(agent_id) <> ''),
  status TEXT NOT NULL,
  ownership_token TEXT,
  started_at INTEGER,
  finished_at INTEGER,
  lease_until INTEGER,
  retry_at INTEGER,
  retry_remaining INTEGER NOT NULL,
  last_error TEXT,
  input_watermark INTEGER,
  last_success_watermark INTEGER,
  PRIMARY KEY (kind, job_key)
) STRICT, WITHOUT ROWID;

CREATE INDEX idx_fb_memory_jobs_agent_claim
  ON fb_memory_jobs(agent_id, kind, status, retry_at, lease_until);

-- Cron jobs are tenant data: each belongs to one primary agent and to one of
-- that agent's projects — a standing instruction fires in its project's root,
-- so a job without a project could not run. next_run_at is the scheduler's
-- only index — a NULL means paused, which is how a paused job stays out of the
-- due query without a second flag being consulted.
CREATE TABLE fb_cron_jobs (
  id TEXT PRIMARY KEY,
  agent_id TEXT NOT NULL CHECK (TRIM(agent_id) <> ''),
  project_id TEXT NOT NULL,
  name TEXT NOT NULL DEFAULT '',
  schedule TEXT NOT NULL,
  prompt TEXT NOT NULL DEFAULT '',
  deliver TEXT NOT NULL DEFAULT '',
  enabled INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
  repeat_limit INTEGER NOT NULL DEFAULT 0,
  run_count INTEGER NOT NULL DEFAULT 0,
  next_run_at INTEGER,
  last_run_at INTEGER,
  last_status TEXT NOT NULL DEFAULT '' CHECK (last_status IN ('', 'ok', 'failed', 'running', 'delivery_failed')),
  last_error TEXT NOT NULL DEFAULT '',
  last_error_code TEXT NOT NULL DEFAULT '',
  last_output TEXT NOT NULL DEFAULT '',
  failure_streak INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
) STRICT;
CREATE INDEX idx_fb_cron_jobs_agent_project ON fb_cron_jobs(agent_id, project_id, created_at DESC);
-- enabled records the user's intent; next_run_at IS NULL means the job is
-- paused or spent, and it is the only thing the due query looks at.
CREATE INDEX idx_fb_cron_jobs_due ON fb_cron_jobs(agent_id, next_run_at) WHERE next_run_at IS NOT NULL;

-- Append-only fire history. It deliberately outlives the job and the session
-- it ran in, so job_id and session_id carry no foreign key.
CREATE TABLE fb_cron_runs (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  job_id TEXT NOT NULL,
  agent_id TEXT NOT NULL CHECK (TRIM(agent_id) <> ''),
  session_id TEXT NOT NULL,
  trigger TEXT NOT NULL CHECK (trigger IN ('schedule', 'manual')),
  status TEXT NOT NULL CHECK (status IN ('running', 'ok', 'failed', 'delivery_failed')),
  output TEXT NOT NULL DEFAULT '',
  error TEXT NOT NULL DEFAULT '',
  error_code TEXT NOT NULL DEFAULT '',
  delivered_to TEXT NOT NULL DEFAULT '',
  started_at INTEGER NOT NULL,
  finished_at INTEGER
) STRICT;
CREATE INDEX idx_fb_cron_runs_job ON fb_cron_runs(job_id, started_at DESC);
-- A run's end finds its fire by the session it ran in.
CREATE INDEX idx_fb_cron_runs_session ON fb_cron_runs(session_id);

-- A heartbeat belongs to one session, not to the fleet: it is a recurring
-- instruction inside that conversation, so the session id is the key.
-- next_run_at NULL means the heartbeat is paused.
CREATE TABLE fb_heartbeats (
  session_id TEXT PRIMARY KEY REFERENCES fb_sessions(id) ON DELETE CASCADE,
  interval_seconds INTEGER NOT NULL CHECK (interval_seconds > 0),
  prompt TEXT NOT NULL,
  next_run_at INTEGER,
  last_fired_at INTEGER,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
) STRICT;
CREATE INDEX idx_fb_heartbeats_due ON fb_heartbeats(next_run_at) WHERE next_run_at IS NOT NULL;

-- The memory search index: one row per line of every file under a memory root,
-- carrying that line already segmented into index terms.
--
-- It is derived data. Every row can be rebuilt from the files themselves, and
-- is, whenever a file's size or mtime moves — the search that needs the index
-- is the same pass that reads the files, so the index is refreshed from the
-- very bytes being searched and cannot answer for a version of a file that is
-- no longer on disk.
--
-- It lives here rather than beside the memory files because a memory root is a
-- git workspace the consolidation pass takes diffs against, and an index file
-- sitting in it would land in that diff.
--
-- terms_revision records which revision of the term-splitting rules wrote the
-- file's rows. Bytes are not the only input the rows are derived from: changing
-- how a line is cut into terms leaves rows spelling terms the query no longer
-- asks for, and a file nobody has touched since would otherwise keep them
-- forever. A row from an older revision is therefore as stale as one whose file
-- changed, and is rebuilt on the next search.
-- first_rowid/line_count locate the file's rows in fb_memory_fts, so a stale
-- file is dropped by rowid range instead of a scan of the whole index.
CREATE TABLE fb_memory_index_files (
  root TEXT NOT NULL,
  path TEXT NOT NULL,
  size INTEGER NOT NULL,
  mtime_unix INTEGER NOT NULL,
  terms_revision INTEGER NOT NULL DEFAULT 0,
  first_rowid INTEGER NOT NULL,
  line_count INTEGER NOT NULL,
  PRIMARY KEY (root, path)
) STRICT, WITHOUT ROWID;

-- terms is the only indexed column: it holds the line's text after Chinese word
-- segmentation, so FTS5's own tokenizer only has to split on the spaces the
-- segmenter left. Everything else is addressing, carried UNINDEXED so a match
-- can be tied back to the file and line it came from, and scored with bm25().
CREATE VIRTUAL TABLE fb_memory_fts USING fts5(
  terms,
  root UNINDEXED,
  path UNINDEXED,
  line_no UNINDEXED,
  tokenize = 'unicode61 remove_diacritics 2'
);

-- The migration ledger: one row per import unit a /migrate run already carried
-- into the state database, keyed by the session it landed in. It is the
-- incremental-update fingerprint — source_bytes + source_mtime_ms together say
-- whether the source transcript changed since the last import, so an unchanged
-- file is never parsed again and a file that grew appends only the new rows.
-- message_count is the report-facing count at import time; plans_json is the
-- JSON list of plan documents this unit extracts, each with its destination
-- path and the sha256 of the body the source would write (empty for Claude
-- units; for Codex units NULL until the plan extraction of the importing run
-- fills it in — NULL means "not yet known" and forces one more parse, so a
-- crash between the session import and the plan extraction cannot silently
-- strand the plan dependency). Rows are written in the same transaction as
-- the session import, so a rolled-back import leaves no fingerprint behind.
CREATE TABLE fb_migration_units (
  agent_id TEXT NOT NULL,
  source TEXT NOT NULL,
  target_id TEXT NOT NULL,
  source_path TEXT NOT NULL,
  source_bytes INTEGER NOT NULL,
  source_mtime_ms INTEGER NOT NULL,
  message_count INTEGER NOT NULL DEFAULT 0,
  plans_json TEXT,
  imported_at_ms INTEGER NOT NULL,
  PRIMARY KEY(agent_id, target_id)
) STRICT;

-- A file a conversation delivered: the model presented it with present_files
-- (origin 'model'), a batch task's output folder was collected when the task
-- presented nothing (origin 'fallback'), or an office plan was kept as the
-- deliverable (origin 'plan'). path is the absolute file as presented; the
-- file itself is never copied, so a later edit or delete shows up as
-- changed/missing when the row is read. run_id is a plain reference (no
-- foreign key): an artifact must outlive the pruning of run rows.
CREATE TABLE fb_artifacts (
  id TEXT PRIMARY KEY,
  agent_id TEXT NOT NULL CHECK (TRIM(agent_id) <> ''),
  session_id TEXT NOT NULL REFERENCES fb_sessions(id) ON DELETE CASCADE,
  run_id TEXT NOT NULL DEFAULT '',
  tool_call_id TEXT NOT NULL DEFAULT '',
  path TEXT NOT NULL,
  rel_path TEXT NOT NULL DEFAULT '',
  name TEXT NOT NULL,
  title TEXT NOT NULL DEFAULT '',
  description TEXT NOT NULL DEFAULT '',
  mime TEXT NOT NULL,
  kind TEXT NOT NULL,
  preview TEXT NOT NULL DEFAULT '',
  size INTEGER NOT NULL,
  mtime_ns INTEGER NOT NULL DEFAULT 0,
  sha256 TEXT NOT NULL DEFAULT '',
  origin TEXT NOT NULL DEFAULT 'model' CHECK (origin IN ('model', 'fallback', 'plan')),
  created_at INTEGER NOT NULL
) STRICT;
CREATE INDEX idx_fb_artifacts_session ON fb_artifacts(session_id, created_at);
CREATE INDEX idx_fb_artifacts_run ON fb_artifacts(run_id);

-- A batch project's business task. A task is run by one or more executions;
-- every execution is its own conversation with its own task workspace
-- (<project root>/tasks/<task id>/<seq>), and re-running a task adds an
-- execution instead of reusing a conversation (owner 2026-10-26).
CREATE TABLE fb_tasks (
  id TEXT PRIMARY KEY,
  agent_id TEXT NOT NULL CHECK (TRIM(agent_id) <> ''),
  project_id TEXT NOT NULL REFERENCES fb_projects(id) ON DELETE CASCADE,
  title TEXT NOT NULL DEFAULT '',
  input_text TEXT NOT NULL DEFAULT '',
  input_set INTEGER NOT NULL DEFAULT 0 CHECK (input_set IN (0, 1)),
  external_ref TEXT NOT NULL DEFAULT '',
  origin TEXT NOT NULL DEFAULT 'api' CHECK (origin IN ('api', 'web', 'cron', 'channel')),
  origin_ref TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
) STRICT;
CREATE INDEX idx_fb_tasks_project_updated ON fb_tasks(project_id, updated_at DESC);
CREATE INDEX idx_fb_tasks_external_ref ON fb_tasks(project_id, external_ref) WHERE external_ref <> '';

-- One execution of a task: exactly one conversation and one task workspace.
CREATE TABLE fb_task_executions (
  session_id TEXT PRIMARY KEY REFERENCES fb_sessions(id) ON DELETE CASCADE,
  task_id TEXT NOT NULL REFERENCES fb_tasks(id) ON DELETE CASCADE,
  seq INTEGER NOT NULL CHECK (seq > 0),
  workspace TEXT NOT NULL,
  status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'running', 'stopped', 'completed', 'failed')),
  error_code TEXT NOT NULL DEFAULT '',
  error_text TEXT NOT NULL DEFAULT '',
  -- Why the end-of-execution notification could not be delivered. The status
  -- above is about the task; a message that never arrived does not fail it
  -- (plan 151).
  notify_error TEXT NOT NULL DEFAULT '',
  started_at INTEGER,
  finished_at INTEGER,
  created_at INTEGER NOT NULL,
  UNIQUE (task_id, seq)
) STRICT;

-- The install's runtime configuration, one row per root section of
-- forebrain.yaml (plan 187). The startup sections — gateway and the
-- transition-period credentials pointer — stay in the file; everything else
-- reads and writes here. value_json is the section marshaled with its own
-- json tags; updated_at_ms records the last write for diagnostics.
CREATE TABLE fb_config (
  section TEXT PRIMARY KEY,
  value_json TEXT NOT NULL,
  updated_at_ms INTEGER NOT NULL
) STRICT;

-- The install's model configurations: one row per (provider, model, base_url,
-- api_path), shared by every primary agent (owner 2026-11-07). The same model
-- may be configured several times — behind different endpoints, paths or keys —
-- so a model is referred to by this row's id, never by "provider/model".
-- api_key is stored in plaintext (owner ruling) and never leaves the gateway.
-- The cap_* columns override the model catalog for this row; NULL (or '')
-- means "use the catalog".
CREATE TABLE fb_llm_models (
  id TEXT PRIMARY KEY CHECK (TRIM(id) <> ''),
  provider TEXT NOT NULL CHECK (TRIM(provider) <> ''),
  model TEXT NOT NULL CHECK (TRIM(model) <> ''),
  base_url TEXT NOT NULL DEFAULT '',
  api_path TEXT NOT NULL DEFAULT '',
  api_key TEXT NOT NULL DEFAULT '',
  params_json TEXT NOT NULL DEFAULT '',
  cap_images INTEGER CHECK (cap_images IN (0, 1)),
  cap_pdf INTEGER CHECK (cap_pdf IN (0, 1)),
  cap_video INTEGER CHECK (cap_video IN (0, 1)),
  cap_audio INTEGER CHECK (cap_audio IN (0, 1)),
  cap_reasoning INTEGER CHECK (cap_reasoning IN (0, 1)),
  cap_reasoning_off INTEGER CHECK (cap_reasoning_off IN (0, 1)),
  cap_efforts_json TEXT NOT NULL DEFAULT '',
  cap_default_effort TEXT NOT NULL DEFAULT '',
  cap_context_window INTEGER,
  cap_max_output INTEGER,
  -- Which subscription sign-in wrote this row ('' = added by hand) and the
  -- plan inside it ('coding-plan', 'agent-plan-team', …). A subscription row's
  -- identity and key belong to the subscription: pages edit only its cap_*.
  source TEXT NOT NULL DEFAULT '',
  source_plan TEXT NOT NULL DEFAULT '',
  -- 「自定义协议」（owner 2026-11-07，参考 workbuddy）：1 = base_url 即完整请求
  -- 地址，不拼接任何协议路径；只允许 provider='custom' 的行，api_path 存
  -- '/chat/completions'（请求体格式）。不参与唯一性。
  url_verbatim INTEGER NOT NULL DEFAULT 0 CHECK (url_verbatim IN (0, 1)),
  -- May the agent pick this row for a subagent on its own via the model
  -- argument (owner 2026-11-10)? Off by default; existing rows migrate as off.
  subagent_allowed INTEGER NOT NULL DEFAULT 0 CHECK (subagent_allowed IN (0, 1)),
  -- The provider whose model data describes this row's model (owner
  -- 2026-11-16): the row's own pair is what requests use, while this names the
  -- catalog entry its capabilities, window and levels come from. '' means the
  -- row's own provider/model pair. Only a custom row may name one, and it is
  -- never sent with a request.
  catalog_provider TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
) STRICT;
CREATE UNIQUE INDEX idx_fb_llm_models_identity ON fb_llm_models(provider, model, base_url, api_path);
CREATE INDEX idx_fb_llm_models_created ON fb_llm_models(created_at, id);

-- Operator-owned variables that ${NAME} references in MCP and LSP server
-- entries resolve from (owner 2026-11-07, replacing ~/.forebrain/.env). A
-- project-scoped entry resolves only from here — never from the process
-- environment — so a repository cannot read the host's secrets.
CREATE TABLE fb_env_vars (
  name TEXT PRIMARY KEY CHECK (TRIM(name) <> ''),
  value TEXT NOT NULL,
  updated_at_ms INTEGER NOT NULL
) STRICT;

-- MCP OAuth refresh tokens, one row per (namespace, server): the overlay the
-- file tree kept under state/mcp-oauth, moved into the state database. An
-- empty project_key is the shared global store; otherwise it is the project
-- key or "agent:<id>" the server's scope stamp names.
CREATE TABLE fb_mcp_oauth (
  project_key TEXT NOT NULL,
  server_name TEXT NOT NULL,
  value_json TEXT NOT NULL,
  updated_at_ms INTEGER NOT NULL,
  PRIMARY KEY (project_key, server_name)
) STRICT;

-- The read baseline a conversation keeps across processes (plan 183): for a
-- path read_file put in front of the model, the version it showed — mtime, size
-- and the SHA-256 of the whole file — plus which tenant read it and when. No
-- file bytes are stored: only the version facts edit_file's overwrite check
-- compares against, so a session resumed in a new process does not have to
-- pretend that a paged preview was the file. A baseline is not an
-- authorization: path policy, approvals, old_string and the current disk hash
-- all still have to pass, and a file changed outside the conversation still
-- reads as "file changed since last read". agent_id is the tenant the row
-- belongs to; every read and write names it beside session_id and path, and
-- deleting the session releases its rows.
CREATE TABLE fb_file_read_states (
  session_id TEXT NOT NULL REFERENCES fb_sessions(id) ON DELETE CASCADE,
  agent_id TEXT NOT NULL CHECK (TRIM(agent_id) <> ''),
  path TEXT NOT NULL,
  mod_time_ns INTEGER NOT NULL,
  size INTEGER NOT NULL,
  sha256 TEXT NOT NULL,
  read_at_ns INTEGER NOT NULL,
  touch_kind TEXT NOT NULL DEFAULT 'read' CHECK (touch_kind = 'read'),
  PRIMARY KEY (session_id, path)
) STRICT, WITHOUT ROWID;

-- The tool-output history: the original text behind every output the
-- compression layer shortened, keyed by the retrieval id the marker cites. It
-- used to be a second SQLite file of its own (state/outfilter/history.db,
-- design §2.6); it lives in the state database in every mode now — one install
-- keeps exactly one database, because a second file on shared storage is what
-- a replica cannot read safely. An existing history.db is imported once and
-- then renamed aside (pkg/tool).
CREATE TABLE output_records (
  id INTEGER PRIMARY KEY,
  kind TEXT NOT NULL CHECK (kind IN ('shell', 'mcp')),
  command TEXT NOT NULL,
  session_id TEXT NOT NULL DEFAULT '',
  original_output TEXT NOT NULL,
  filtered_output TEXT NOT NULL,
  original_output_bytes INTEGER NOT NULL,
  filtered_output_bytes INTEGER NOT NULL,
  saved_tokens INTEGER NOT NULL,
  capability_id TEXT NOT NULL DEFAULT '',
  capability_version TEXT NOT NULL DEFAULT '',
  retrieve_count INTEGER NOT NULL DEFAULT 0,
  retrieve_reason TEXT NOT NULL DEFAULT '',
  spool_path TEXT NOT NULL DEFAULT '',
  spool_omitted_bytes INTEGER NOT NULL DEFAULT 0,
  created_at_ms INTEGER NOT NULL
) STRICT;
