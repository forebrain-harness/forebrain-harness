// Project storage: the fb_projects table and its read/write surface.
//
// A project binds a working directory to the settings that travel with it.
// The primary agent is the tenant (agent_id), exactly like sessions; every
// ordinary session belongs to a project (the sole exception is a
// primary-agent-level skill-workshop task). The project key is the memory
// identity of the bound root — the root itself, never a walk up to a git
// ancestor — so a project's memories and its ProjectKey agree by
// construction. Deleting a project deletes its conversations and cron jobs
// with it; the bound directory's files are not touched.
package state

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/state/dbx"
)

// Memory scopes for a project.
const (
	ProjectMemoryShared      = "shared"
	ProjectMemoryProjectOnly = "project_only"
)

// Project is one row of fb_projects.
type Project struct {
	ID             string
	AgentID        string
	Name           string
	Icon           string
	Description    string
	Instructions   string
	Root           string
	ProjectKey     string
	MemoryScope    string
	ResourceAccess bool
	Pinned         bool
	// LastAttachDir is the directory, relative to Root, the "save to" dialog
	// last uploaded into. Empty is the root itself.
	LastAttachDir string
	// ProjectType is the project's current kind (office | coding | batch).
	// A conversation's kind is its own frozen fb_sessions.project_type, not
	// this field.
	ProjectType string
	// TaskNotify is where a batch project's end-of-execution notifications go
	// when the task did not come in through a channel. Empty means quiet.
	TaskNotify []TaskNotifyTarget
	// BatchSandbox is whether this batch project's tasks run inside their task
	// boundary (plans/216). A project copies the install's
	// batch.sandbox_default when it is created, and when its type is changed
	// to batch, and owns the value from then on. Only a batch project consults
	// it, and only where a sandbox exists: without one, a batch task runs with
	// full access whatever this says.
	BatchSandbox bool
	CreatedAt    int64
	UpdatedAt    int64
}

// TaskNotifyTarget is one place a batch project's task-end notification is
// sent: a channel kind (a key of channel.ChannelKinds) and the channel's own
// recipient id in whatever shape that channel's outbound delivery reads (a
// Feishu chat id, a Telegram chat id, a webhook session). pkg/state cannot
// import pkg/channel, so the kind is only trimmed and deduplicated here; the
// gateway refuses an unknown kind before it is stored.
type TaskNotifyTarget struct {
	Channel string `json:"channel"`
	Target  string `json:"target"`
}

// maxTaskNotifyTargets bounds a project's notification list: a task's end is a
// one-line notice, and nobody needs it fanned out to more places than this.
const maxTaskNotifyTargets = 20

// normalizeTaskNotifyTargets trims, drops half-filled entries, removes
// duplicates (the same channel and target kept once, first occurrence wins)
// and caps the list. A nil input stays nil, so "not set" and "set to empty"
// stay distinguishable to the caller that asks for it.
func normalizeTaskNotifyTargets(in []TaskNotifyTarget) []TaskNotifyTarget {
	if in == nil {
		return nil
	}
	out := make([]TaskNotifyTarget, 0, len(in))
	seen := make(map[TaskNotifyTarget]bool, len(in))
	for _, target := range in {
		channel := strings.ToLower(strings.TrimSpace(target.Channel))
		recipient := strings.TrimSpace(target.Target)
		if channel == "" || recipient == "" {
			continue
		}
		key := TaskNotifyTarget{Channel: channel, Target: recipient}
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, key)
		if len(out) == maxTaskNotifyTargets {
			break
		}
	}
	return out
}

// encodeTaskNotify renders the target list as the JSON column stores it. The
// empty list is what a project with no targets holds, never "null".
func encodeTaskNotify(targets []TaskNotifyTarget) string {
	if targets == nil {
		return "[]"
	}
	raw, err := json.Marshal(targets)
	if err != nil {
		return "[]"
	}
	return string(raw)
}

// decodeTaskNotify reads the stored JSON column back. A column that cannot be
// read as a target list reads as "notifies nobody": a damaged setting must not
// keep a project from loading.
func decodeTaskNotify(raw string) []TaskNotifyTarget {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "null" {
		return []TaskNotifyTarget{}
	}
	var targets []TaskNotifyTarget
	if err := json.Unmarshal([]byte(raw), &targets); err != nil {
		return []TaskNotifyTarget{}
	}
	normalized := normalizeTaskNotifyTargets(targets)
	if normalized == nil {
		return []TaskNotifyTarget{}
	}
	return normalized
}

// ErrProjectNotFound reports a missing or cross-tenant project id.
var ErrProjectNotFound = errors.New("project not found")

// ErrProjectRootTaken reports that the agent already has a project bound to
// the requested root: one project per (agent, root). Create returns the
// existing row alongside it.
var ErrProjectRootTaken = errors.New("project root already registered")

// ErrProjectBusy reports that a project cannot be deleted while one of its
// conversations has a run in flight.
var ErrProjectBusy = errors.New("project has a run in flight")

// The three kinds of project. A project's type decides how its conversations
// run: office and batch get their own system prompts and deliverables, batch
// runs unattended behind its OS task sandbox, and coding is everything forebrain did
// before project types existed. A conversation freezes its project's type when
// it is born (fb_sessions.project_type), so changing a project's type only
// reaches the conversations started after the change.
const (
	ProjectTypeOffice = "office"
	ProjectTypeCoding = "coding"
	ProjectTypeBatch  = "batch"
)

// ErrProjectTypeInvalid reports a project type outside the three kinds.
var ErrProjectTypeInvalid = errors.New("project type must be office, coding or batch")

// NormalizeProjectType maps a stored or empty value onto one of the three
// kinds; anything unknown reads as coding, the behaviour every conversation had
// before types existed.
func NormalizeProjectType(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case ProjectTypeOffice:
		return ProjectTypeOffice
	case ProjectTypeBatch:
		return ProjectTypeBatch
	default:
		return ProjectTypeCoding
	}
}

// ParseProjectType is NormalizeProjectType for input a caller supplied: empty
// is coding, an unknown value is refused instead of silently becoming coding.
func ParseProjectType(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return ProjectTypeCoding, nil
	case ProjectTypeOffice, ProjectTypeCoding, ProjectTypeBatch:
		return strings.ToLower(strings.TrimSpace(raw)), nil
	default:
		return "", ErrProjectTypeInvalid
	}
}

// hasProjectGitMarker reports whether dir carries a Git marker: the .git
// directory of a normal repository, or the .git file of a linked worktree or
// submodule. The rule mirrors memory/assembly (memory/scope.go,
// assembly/rules.go), repeated here because pkg/state cannot import them.
func hasProjectGitMarker(dir string) bool {
	st, err := os.Stat(filepath.Join(dir, ".git"))
	if err != nil {
		return false
	}
	return st.IsDir() || st.Mode().IsRegular()
}

// DefaultProjectTypeForRoot applies the launch default for a folder that has
// no project yet: coding anywhere in a Git worktree, office elsewhere. The
// marker rules mirror memory/assembly (.git directory or worktree file), so
// subdirectories, empty repositories and linked worktrees need no git binary.
func DefaultProjectTypeForRoot(root string) (string, error) {
	canonical, err := canonicalProjectRoot(root)
	if err != nil {
		return "", err
	}
	for dir := canonical; ; dir = filepath.Dir(dir) {
		if hasProjectGitMarker(dir) {
			return ProjectTypeCoding, nil
		}
		if dir == filepath.Dir(dir) {
			return ProjectTypeOffice, nil
		}
	}
}

// ResolveProjectTypeForRoot honors an explicit project type first. Only an
// omitted type uses DefaultProjectTypeForRoot.
func ResolveProjectTypeForRoot(raw, root string) (string, error) {
	if strings.TrimSpace(raw) != "" {
		return ParseProjectType(raw)
	}
	return DefaultProjectTypeForRoot(root)
}

// NormalizeProjectMemoryScope canonicalizes a stored scope value.
func NormalizeProjectMemoryScope(scope string) string {
	if strings.EqualFold(strings.TrimSpace(scope), ProjectMemoryProjectOnly) {
		return ProjectMemoryProjectOnly
	}
	return ProjectMemoryShared
}

// canonicalStatePath resolves a path to the single spelling the state store
// stores and compares it by: absolute, cleaned, and with symlinks resolved
// when the path exists. It mirrors safety.CanonicalPath, which pkg/state
// cannot call — the architecture layer table forbids a layer-1 package
// importing a layer-2 one — so the rule is stated here as well.
func canonicalStatePath(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", fmt.Errorf("empty project path")
	}
	abs, err := filepath.Abs(raw)
	if err != nil {
		return "", err
	}
	abs = filepath.Clean(abs)
	if resolved, err := filepath.EvalSymlinks(abs); err == nil && strings.TrimSpace(resolved) != "" {
		return filepath.Clean(resolved), nil
	}
	return abs, nil
}

// ProjectKeyForRoot is a project's memory and plan-file identity: the project
// root itself, canonical, with separators and colons turned into dashes. It
// never walks up to a git root — a subdirectory is its own project (owner
// 2026-10-11).
func ProjectKeyForRoot(root string) string {
	root = strings.TrimSpace(root)
	if root == "" {
		return ""
	}
	canonical, err := canonicalStatePath(root)
	if err != nil {
		canonical = filepath.Clean(root)
	}
	return denseProjectKey(canonical)
}

// denseProjectKey maps a path onto its dash-encoded key, the same transform
// memory.ProjectKey applies to a resolved root.
func denseProjectKey(path string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case '/', '\\', ':':
			return '-'
		default:
			return r
		}
	}, filepath.ToSlash(path))
}

// isProjectKeySegment reports whether key can name one project scope as a
// single directory segment: a stored project key becomes a folder under the
// agent workspace's memories/projects/ and state/memories/, so an empty key,
// "." or "..", a path separator or a NUL byte would name its parent or a
// directory nobody declared. memory.ProjectScope applies the same rule when it
// builds a scope; it is restated here because pkg/state cannot import
// pkg/memory.
func isProjectKeySegment(key string) bool {
	if key == "" || key == "." || key == ".." {
		return false
	}
	if strings.ContainsAny(key, `/\`) || strings.ContainsRune(key, '\x00') {
		return false
	}
	return true
}

// canonicalProjectRoot resolves a caller's root to the single spelling every
// other part of the process stores and compares it by.
func canonicalProjectRoot(root string) (string, error) {
	root = strings.TrimSpace(root)
	if root == "" {
		return "", fmt.Errorf("project root is required")
	}
	canonical, err := canonicalStatePath(root)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(canonical) == "" {
		return "", fmt.Errorf("project root is required")
	}
	return canonical, nil
}

// projectNameForRoot derives a project's default name from its root: the last
// path segment, or the root itself when there is none (the filesystem root).
func projectNameForRoot(root string) string {
	root = strings.TrimSpace(root)
	if root == "" {
		return ""
	}
	base := filepath.Base(root)
	if base == "" || base == "." || base == string(filepath.Separator) {
		return root
	}
	return base
}

// The validation errors a bound root can be refused with. They are the exact
// strings the project API has always answered with, so a client that matched
// on the text still does; the sentinels exist so a surface that shows its own
// wording (the interactive launch, which speaks Chinese) can tell which
// refusal it is holding without matching on a message.
var (
	ErrProjectRootFilesystem = errors.New("root must not be the filesystem root")
	ErrProjectRootIsHome     = errors.New("root must not be the forebrain home directory")
	ErrProjectRootInsideHome = errors.New("root must not be inside the forebrain home directory")
	// ErrProjectRootMissing is the one policy refusal a caller maps to a
	// distinct answer: the folder the session would run in is gone. The other
	// refusals stay generic, because no client can act on them differently.
	ErrProjectRootMissing = errors.New("root directory does not exist")
)

// ValidateProjectRoot checks the bound directory is a real place a project can
// live: it exists, is a directory, is not the forebrain home, and is not the
// filesystem root.
//
// It returns the canonical path, because that is the spelling every other part
// of the process uses for the same directory: the trust store records it that
// way, the launch context a route resolves reports it that way, and so does
// the project key written into the very same row. Keeping the path as the
// caller typed it would put two names for one directory in one record — a
// client could not tell that a skill listed under the canonical path belongs
// to the project it is showing, and the same checkout could be bound twice
// under two spellings.
//
// Existence is therefore checked before anything is compared: only a directory
// that is there can be resolved, and a check that mixed a resolved path with
// an unresolved one would silently stop catching what it is there to catch.
func ValidateProjectRoot(home, candidate string) (string, error) {
	root := strings.TrimSpace(candidate)
	if root == "" {
		return "", fmt.Errorf("root is required")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", fmt.Errorf("root must be an absolute path")
	}
	info, err := os.Stat(abs)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", ErrProjectRootMissing
		}
		return "", fmt.Errorf("root directory could not be read")
	}
	if !info.IsDir() {
		return "", fmt.Errorf("root must be a directory")
	}
	abs, err = canonicalStatePath(abs)
	if err != nil {
		return "", fmt.Errorf("root directory could not be resolved")
	}
	// A filesystem root is its own parent: "/" on unix, and on Windows the
	// volume root "C:\" — not the bare separator, which is drive-relative
	// there and names nothing by itself.
	if filepath.Dir(abs) == abs {
		return "", ErrProjectRootFilesystem
	}
	if trimmedHome := strings.TrimSpace(home); trimmedHome != "" {
		canonicalHome, err := canonicalStatePath(trimmedHome)
		if err != nil {
			return "", fmt.Errorf("the forebrain home directory could not be resolved")
		}
		if abs == canonicalHome {
			return "", ErrProjectRootIsHome
		}
		if strings.HasPrefix(abs, canonicalHome+string(filepath.Separator)) {
			return "", ErrProjectRootInsideHome
		}
	}
	return abs, nil
}

// ProjectStore reads and writes fb_projects for one primary agent.
type ProjectStore struct {
	db      *sql.DB
	agentID string
}

// NewProjectStore opens the project store on behalf of one primary agent.
func NewProjectStore(db *sql.DB, agentID string) *ProjectStore {
	if db == nil {
		return nil
	}
	return &ProjectStore{db: db, agentID: strings.TrimSpace(agentID)}
}

func (s *ProjectStore) AgentID() string {
	if s == nil {
		return ""
	}
	return s.agentID
}

const projectColumns = `id, agent_id, name, icon, description, instructions, root, project_key, memory_scope, resource_access, pinned, last_attach_dir, project_type, created_at, updated_at, task_notify_json, batch_sandbox`

// The project store's statements. Each SQLite arm is the text this file
// carried before multi-database support. MySQL turns the two upserts into ON
// DUPLICATE KEY UPDATE — the root conflict is the unique index over SHA2(root),
// which is the same uniqueness over the same rows — and PostgreSQL numbers its
// parameters.
var (
	projectInsertSQL = dbx.SQL{
		SQLite: `INSERT INTO fb_projects(` + projectColumns + `)
VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		MySQL: `INSERT INTO fb_projects(` + projectColumns + `)
VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		Postgres: `INSERT INTO fb_projects(` + projectColumns + `)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17)`,
	}
	// projectInsertIgnoreSQL is the create-or-keep insert: a concurrent writer
	// that registered the same root first wins, and this one reads the stored
	// row back. MySQL has no DO NOTHING, so it updates the primary key to
	// itself — the same no-op, reported as zero affected rows.
	projectInsertIgnoreSQL = dbx.SQL{
		SQLite: `INSERT INTO fb_projects(` + projectColumns + `)
VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT(agent_id, root) DO NOTHING`,
		MySQL: `INSERT INTO fb_projects(` + projectColumns + `)
VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
ON DUPLICATE KEY UPDATE id=id`,
		Postgres: `INSERT INTO fb_projects(` + projectColumns + `)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17)
ON CONFLICT(agent_id, root) DO NOTHING`,
	}
	projectSelectByIDSQL = dbx.SQL{
		SQLite:   `SELECT ` + projectColumns + ` FROM fb_projects WHERE id=? AND agent_id=?`,
		MySQL:    `SELECT ` + projectColumns + ` FROM fb_projects WHERE id=? AND agent_id=?`,
		Postgres: `SELECT ` + projectColumns + ` FROM fb_projects WHERE id=$1 AND agent_id=$2`,
	}
	projectSelectByRootSQL = dbx.SQL{
		SQLite:   `SELECT ` + projectColumns + ` FROM fb_projects WHERE agent_id=? AND root=?`,
		MySQL:    `SELECT ` + projectColumns + ` FROM fb_projects WHERE agent_id=? AND root=?`,
		Postgres: `SELECT ` + projectColumns + ` FROM fb_projects WHERE agent_id=$1 AND root=$2`,
	}
	projectUpdateSQL = dbx.SQL{
		SQLite:   `UPDATE fb_projects SET name=?, icon=?, description=?, instructions=?, memory_scope=?, resource_access=?, project_type=?, task_notify_json=?, batch_sandbox=?, updated_at=? WHERE id=? AND agent_id=?`,
		MySQL:    `UPDATE fb_projects SET name=?, icon=?, description=?, instructions=?, memory_scope=?, resource_access=?, project_type=?, task_notify_json=?, batch_sandbox=?, updated_at=? WHERE id=? AND agent_id=?`,
		Postgres: `UPDATE fb_projects SET name=$1, icon=$2, description=$3, instructions=$4, memory_scope=$5, resource_access=$6, project_type=$7, task_notify_json=$8, batch_sandbox=$9, updated_at=$10 WHERE id=$11 AND agent_id=$12`,
	}
	projectSetPinnedSQL = dbx.SQL{
		SQLite:   `UPDATE fb_projects SET pinned=?, updated_at=? WHERE id=? AND agent_id=?`,
		MySQL:    `UPDATE fb_projects SET pinned=?, updated_at=? WHERE id=? AND agent_id=?`,
		Postgres: `UPDATE fb_projects SET pinned=$1, updated_at=$2 WHERE id=$3 AND agent_id=$4`,
	}
	projectSetLastAttachDirSQL = dbx.SQL{
		SQLite:   `UPDATE fb_projects SET last_attach_dir=? WHERE id=? AND agent_id=?`,
		MySQL:    `UPDATE fb_projects SET last_attach_dir=? WHERE id=? AND agent_id=?`,
		Postgres: `UPDATE fb_projects SET last_attach_dir=$1 WHERE id=$2 AND agent_id=$3`,
	}
	projectLiveRunCountSQL = dbx.SQL{
		SQLite: `
SELECT COUNT(*) FROM fb_runs r
JOIN fb_sessions s ON s.id = r.session_id
WHERE s.project_id = ? AND s.agent_id = ? AND r.status IN ('running', 'waiting_action')`,
		MySQL: `
SELECT COUNT(*) FROM fb_runs r
JOIN fb_sessions s ON s.id = r.session_id
WHERE s.project_id = ? AND s.agent_id = ? AND r.status IN ('running', 'waiting_action')`,
		Postgres: `
SELECT COUNT(*) FROM fb_runs r
JOIN fb_sessions s ON s.id = r.session_id
WHERE s.project_id = $1 AND s.agent_id = $2 AND r.status IN ('running', 'waiting_action')`,
	}
	projectDeleteCronRunsBySessionSQL = dbx.SQL{
		SQLite:   `DELETE FROM fb_cron_runs WHERE session_id IN (SELECT id FROM fb_sessions WHERE project_id=? AND agent_id=?)`,
		MySQL:    `DELETE FROM fb_cron_runs WHERE session_id IN (SELECT id FROM fb_sessions WHERE project_id=? AND agent_id=?)`,
		Postgres: `DELETE FROM fb_cron_runs WHERE session_id IN (SELECT id FROM fb_sessions WHERE project_id=$1 AND agent_id=$2)`,
	}
	projectDeleteMemoryJobsSQL = dbx.SQL{
		SQLite:   `DELETE FROM fb_memory_jobs WHERE kind='memory_stage1' AND job_key IN (SELECT id FROM fb_sessions WHERE project_id=? AND agent_id=?)`,
		MySQL:    `DELETE FROM fb_memory_jobs WHERE kind='memory_stage1' AND job_key IN (SELECT id FROM fb_sessions WHERE project_id=? AND agent_id=?)`,
		Postgres: `DELETE FROM fb_memory_jobs WHERE kind='memory_stage1' AND job_key IN (SELECT id FROM fb_sessions WHERE project_id=$1 AND agent_id=$2)`,
	}
	projectDeleteCronRunsByJobSQL = dbx.SQL{
		SQLite:   `DELETE FROM fb_cron_runs WHERE job_id IN (SELECT id FROM fb_cron_jobs WHERE project_id=? AND agent_id=?)`,
		MySQL:    `DELETE FROM fb_cron_runs WHERE job_id IN (SELECT id FROM fb_cron_jobs WHERE project_id=? AND agent_id=?)`,
		Postgres: `DELETE FROM fb_cron_runs WHERE job_id IN (SELECT id FROM fb_cron_jobs WHERE project_id=$1 AND agent_id=$2)`,
	}
	projectDeleteCronJobsSQL = dbx.SQL{
		SQLite:   `DELETE FROM fb_cron_jobs WHERE project_id=? AND agent_id=?`,
		MySQL:    `DELETE FROM fb_cron_jobs WHERE project_id=? AND agent_id=?`,
		Postgres: `DELETE FROM fb_cron_jobs WHERE project_id=$1 AND agent_id=$2`,
	}
	projectDeleteSessionsSQL = dbx.SQL{
		SQLite:   `DELETE FROM fb_sessions WHERE project_id=? AND agent_id=?`,
		MySQL:    `DELETE FROM fb_sessions WHERE project_id=? AND agent_id=?`,
		Postgres: `DELETE FROM fb_sessions WHERE project_id=$1 AND agent_id=$2`,
	}
	projectDeleteSQL = dbx.SQL{
		SQLite:   `DELETE FROM fb_projects WHERE id=? AND agent_id=?`,
		MySQL:    `DELETE FROM fb_projects WHERE id=? AND agent_id=?`,
		Postgres: `DELETE FROM fb_projects WHERE id=$1 AND agent_id=$2`,
	}
	projectCronJobCountSQL = dbx.SQL{
		SQLite:   `SELECT COUNT(*) FROM fb_cron_jobs WHERE project_id=? AND agent_id=?`,
		MySQL:    `SELECT COUNT(*) FROM fb_cron_jobs WHERE project_id=? AND agent_id=?`,
		Postgres: `SELECT COUNT(*) FROM fb_cron_jobs WHERE project_id=$1 AND agent_id=$2`,
	}
	projectBindSessionSQL = dbx.SQL{
		SQLite:   `UPDATE fb_sessions SET project_id=NULLIF(?,'') WHERE id=? AND agent_id=?`,
		MySQL:    `UPDATE fb_sessions SET project_id=NULLIF(?,'') WHERE id=? AND agent_id=?`,
		Postgres: `UPDATE fb_sessions SET project_id=NULLIF($1,'') WHERE id=$2 AND agent_id=$3`,
	}
	projectSessionTypeSQL = dbx.SQL{
		SQLite:   `SELECT project_type FROM fb_sessions WHERE id=? AND agent_id=?`,
		MySQL:    `SELECT project_type FROM fb_sessions WHERE id=? AND agent_id=?`,
		Postgres: `SELECT project_type FROM fb_sessions WHERE id=$1 AND agent_id=$2`,
	}
	projectSessionProjectIDSQL = dbx.SQL{
		SQLite:   `SELECT project_id FROM fb_sessions WHERE id=? AND agent_id=?`,
		MySQL:    `SELECT project_id FROM fb_sessions WHERE id=? AND agent_id=?`,
		Postgres: `SELECT project_id FROM fb_sessions WHERE id=$1 AND agent_id=$2`,
	}
)

func scanProject(scanner interface{ Scan(...any) error }) (Project, error) {
	var p Project
	var resourceAccess int
	var pinned int
	var batchSandbox int
	var taskNotify string
	if err := scanner.Scan(&p.ID, &p.AgentID, &p.Name, &p.Icon, &p.Description, &p.Instructions, &p.Root, &p.ProjectKey, &p.MemoryScope, &resourceAccess, &pinned, &p.LastAttachDir, &p.ProjectType, &p.CreatedAt, &p.UpdatedAt, &taskNotify, &batchSandbox); err != nil {
		return Project{}, err
	}
	p.ResourceAccess = resourceAccess != 0
	p.Pinned = pinned != 0
	p.BatchSandbox = batchSandbox != 0
	p.MemoryScope = NormalizeProjectMemoryScope(p.MemoryScope)
	p.ProjectType = NormalizeProjectType(p.ProjectType)
	p.TaskNotify = decodeTaskNotify(taskNotify)
	return p, nil
}

// CreateProjectInput is the writable shape of a project.
type CreateProjectInput struct {
	Name           string
	Icon           string
	Description    string
	Instructions   string
	Root           string
	ProjectKey     string
	MemoryScope    string
	ResourceAccess bool
	// ProjectType is the kind to create with. Empty uses the launch default
	// for the root (Git worktree → coding, elsewhere → office), so the two
	// surfaces opening an unregistered folder land on the same kind.
	ProjectType string
	// BatchSandbox is the sandbox switch a batch project starts with; nil
	// takes the default (on). The caller that knows the install's
	// batch.sandbox_default passes it, so a new project copies the value in
	// force at the moment it is created and owns it from then on.
	BatchSandbox *bool
}

// Create inserts a project for this agent. A root the agent has already
// registered is refused with ErrProjectRootTaken, carrying the existing row;
// one project per (agent, root) is what the unique index declares. A supplied
// project key that is not one path segment is refused before anything is
// written; an empty key is stored as given, so the project has no memory
// scope.
func (s *ProjectStore) Create(ctx context.Context, in CreateProjectInput) (Project, error) {
	if s == nil || s.db == nil {
		return Project{}, fmt.Errorf("project store unavailable")
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return Project{}, fmt.Errorf("project name is required")
	}
	root := strings.TrimSpace(in.Root)
	if root == "" {
		return Project{}, fmt.Errorf("project root is required")
	}
	if strings.TrimSpace(s.agentID) == "" {
		return Project{}, fmt.Errorf("project store has no agent")
	}
	key := strings.TrimSpace(in.ProjectKey)
	if key != "" && !isProjectKeySegment(key) {
		return Project{}, fmt.Errorf("invalid project_key %q: must be a single path segment", key)
	}
	projectType, err := ResolveProjectTypeForRoot(in.ProjectType, root)
	if err != nil {
		return Project{}, err
	}
	now := time.Now().Unix()
	p := Project{
		ID:             "prj_" + NewID("project"),
		AgentID:        s.agentID,
		Name:           name,
		Icon:           strings.TrimSpace(in.Icon),
		Description:    strings.TrimSpace(in.Description),
		Instructions:   strings.TrimSpace(in.Instructions),
		Root:           root,
		ProjectKey:     key,
		MemoryScope:    NormalizeProjectMemoryScope(in.MemoryScope),
		ResourceAccess: in.ResourceAccess,
		Pinned:         false,
		ProjectType:    projectType,
		BatchSandbox:   in.BatchSandbox == nil || *in.BatchSandbox,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	_, err = dbx.Exec(ctx, s.db, projectInsertSQL.For(dbx.DialectOf(s.db)),
		p.ID, p.AgentID, p.Name, p.Icon, p.Description, p.Instructions, p.Root, p.ProjectKey, p.MemoryScope, boolInt(p.ResourceAccess), boolInt(p.Pinned), p.LastAttachDir, p.ProjectType, p.CreatedAt, p.UpdatedAt, encodeTaskNotify(p.TaskNotify), boolInt(p.BatchSandbox))
	if err != nil {
		if dbx.IsUniqueViolation(err) {
			if existing, ok, getErr := s.GetByRoot(ctx, root); getErr == nil && ok {
				return existing, ErrProjectRootTaken
			}
		}
		return Project{}, err
	}
	return p, nil
}

// FindOrCreateByRoot returns this agent's project bound to root, creating one
// from defaults when none exists. root is canonicalized, and a defaults value
// with no ProjectKey takes the key derived from the root itself; one that names
// more than a single path segment is refused before the insert. The insert is a
// no-op when a concurrent writer registered the same root first, so two
// surfaces opening one directory converge on a single row.
func (s *ProjectStore) FindOrCreateByRoot(ctx context.Context, root string, defaults CreateProjectInput) (Project, bool, error) {
	if s == nil || s.db == nil {
		return Project{}, false, fmt.Errorf("project store unavailable")
	}
	canonical, err := canonicalProjectRoot(root)
	if err != nil {
		return Project{}, false, err
	}
	if existing, ok, err := s.GetByRoot(ctx, canonical); err != nil {
		return Project{}, false, err
	} else if ok {
		return existing, false, nil
	}
	name := strings.TrimSpace(defaults.Name)
	if name == "" {
		name = projectNameForRoot(canonical)
	}
	if name == "" {
		name = canonical
	}
	key := strings.TrimSpace(defaults.ProjectKey)
	if key == "" {
		key = ProjectKeyForRoot(canonical)
	} else if !isProjectKeySegment(key) {
		return Project{}, false, fmt.Errorf("invalid project_key %q: must be a single path segment", key)
	}
	projectType, err := ResolveProjectTypeForRoot(defaults.ProjectType, canonical)
	if err != nil {
		return Project{}, false, err
	}
	now := time.Now().Unix()
	fresh := Project{
		ID:             "prj_" + NewID("project"),
		AgentID:        s.agentID,
		Name:           name,
		Icon:           strings.TrimSpace(defaults.Icon),
		Description:    strings.TrimSpace(defaults.Description),
		Instructions:   strings.TrimSpace(defaults.Instructions),
		Root:           canonical,
		ProjectKey:     key,
		MemoryScope:    NormalizeProjectMemoryScope(defaults.MemoryScope),
		ResourceAccess: defaults.ResourceAccess,
		Pinned:         false,
		ProjectType:    projectType,
		BatchSandbox:   defaults.BatchSandbox == nil || *defaults.BatchSandbox,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if _, err := dbx.Exec(ctx, s.db, projectInsertIgnoreSQL.For(dbx.DialectOf(s.db)),
		fresh.ID, fresh.AgentID, fresh.Name, fresh.Icon, fresh.Description, fresh.Instructions, fresh.Root, fresh.ProjectKey, fresh.MemoryScope, boolInt(fresh.ResourceAccess), boolInt(fresh.Pinned), fresh.LastAttachDir, fresh.ProjectType, fresh.CreatedAt, fresh.UpdatedAt, encodeTaskNotify(fresh.TaskNotify), boolInt(fresh.BatchSandbox)); err != nil {
		return Project{}, false, err
	}
	stored, ok, err := s.GetByRoot(ctx, canonical)
	if err != nil {
		return Project{}, false, err
	}
	if !ok {
		return Project{}, false, fmt.Errorf("project for root %q was not stored", canonical)
	}
	return stored, stored.ID == fresh.ID, nil
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// Get returns one project by id. Another agent's project is not found, the
// same boundary the session store draws.
func (s *ProjectStore) Get(ctx context.Context, id string) (Project, error) {
	if s == nil || s.db == nil {
		return Project{}, ErrProjectNotFound
	}
	row := s.db.QueryRowContext(ctx, projectSelectByIDSQL.For(dbx.DialectOf(s.db)), strings.TrimSpace(id), s.agentID)
	p, err := scanProject(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Project{}, ErrProjectNotFound
	}
	return p, err
}

// GetByRoot returns this agent's project bound to root (exact path), if any.
// The root index makes at most one row match.
func (s *ProjectStore) GetByRoot(ctx context.Context, root string) (Project, bool, error) {
	if s == nil || s.db == nil {
		return Project{}, false, nil
	}
	row := s.db.QueryRowContext(ctx, projectSelectByRootSQL.For(dbx.DialectOf(s.db)), s.agentID, strings.TrimSpace(root))
	p, err := scanProject(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Project{}, false, nil
	}
	if err != nil {
		return Project{}, false, err
	}
	return p, true, nil
}

// UpdateProjectInput carries only the editable fields.
type UpdateProjectInput struct {
	Name           *string
	Icon           *string
	Description    *string
	Instructions   *string
	MemoryScope    *string
	ResourceAccess *bool
	// ProjectType changes the project's kind. It reaches only the
	// conversations started after the change; a session's own kind stays the
	// one it froze at birth.
	ProjectType *string
	// TaskNotify replaces the batch project's end-of-execution notification
	// targets. The list is trimmed, deduplicated and capped here; whether a
	// channel kind exists is the gateway's call, because pkg/state cannot see
	// the channel registry.
	TaskNotify *[]TaskNotifyTarget
	// BatchSandbox sets the batch project's sandbox switch. Unset leaves the
	// stored value alone; a project that becomes a batch project through
	// ProjectType is the caller's to seed from the install default.
	BatchSandbox *bool
}

// Update applies the set fields and touches updated_at.
func (s *ProjectStore) Update(ctx context.Context, id string, in UpdateProjectInput) (Project, error) {
	if s == nil || s.db == nil {
		return Project{}, ErrProjectNotFound
	}
	current, err := s.Get(ctx, id)
	if err != nil {
		return Project{}, err
	}
	if in.Name != nil {
		if strings.TrimSpace(*in.Name) == "" {
			return Project{}, fmt.Errorf("project name is required")
		}
		current.Name = strings.TrimSpace(*in.Name)
	}
	if in.Icon != nil {
		current.Icon = strings.TrimSpace(*in.Icon)
	}
	if in.Description != nil {
		current.Description = strings.TrimSpace(*in.Description)
	}
	if in.Instructions != nil {
		current.Instructions = strings.TrimSpace(*in.Instructions)
	}
	if in.MemoryScope != nil {
		current.MemoryScope = NormalizeProjectMemoryScope(*in.MemoryScope)
	}
	if in.ProjectType != nil {
		projectType, err := ParseProjectType(*in.ProjectType)
		if err != nil {
			return Project{}, err
		}
		current.ProjectType = projectType
	}
	if in.ResourceAccess != nil {
		current.ResourceAccess = *in.ResourceAccess
	}
	if in.TaskNotify != nil {
		current.TaskNotify = normalizeTaskNotifyTargets(*in.TaskNotify)
		if current.TaskNotify == nil {
			current.TaskNotify = []TaskNotifyTarget{}
		}
	}
	if in.BatchSandbox != nil {
		current.BatchSandbox = *in.BatchSandbox
	}
	current.UpdatedAt = time.Now().Unix()
	res, err := dbx.Exec(ctx, s.db, projectUpdateSQL.For(dbx.DialectOf(s.db)),
		current.Name, current.Icon, current.Description, current.Instructions, current.MemoryScope, boolInt(current.ResourceAccess), current.ProjectType, encodeTaskNotify(current.TaskNotify), boolInt(current.BatchSandbox), current.UpdatedAt, strings.TrimSpace(id), s.agentID)
	if err != nil {
		return Project{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Project{}, ErrProjectNotFound
	}
	return current, nil
}

// SetPinned pins or unpins a project.
func (s *ProjectStore) SetPinned(ctx context.Context, id string, pinned bool) error {
	if s == nil || s.db == nil {
		return ErrProjectNotFound
	}
	res, err := dbx.Exec(ctx, s.db, projectSetPinnedSQL.For(dbx.DialectOf(s.db)), boolInt(pinned), time.Now().Unix(), strings.TrimSpace(id), s.agentID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrProjectNotFound
	}
	return nil
}

// SetLastAttachDir records the directory the project's "save to" dialog last
// uploaded into, relative to the root with '/' separators (empty is the root
// itself). It deliberately does not touch updated_at: remembering where a file
// was saved is a dialog convenience, not an edit that should reorder the
// projects list. A missing project is refused with ErrProjectNotFound.
func (s *ProjectStore) SetLastAttachDir(ctx context.Context, id, dir string) error {
	if s == nil || s.db == nil {
		return ErrProjectNotFound
	}
	normalized := strings.Trim(strings.ReplaceAll(strings.TrimSpace(dir), "\\", "/"), "/")
	res, err := dbx.Exec(ctx, s.db, projectSetLastAttachDirSQL.For(dbx.DialectOf(s.db)), normalized, strings.TrimSpace(id), s.agentID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrProjectNotFound
	}
	return nil
}

// Delete removes a project together with its conversations, their runs and
// their cron jobs; the bound directory's files are not touched. A project
// whose conversations have a run in flight is refused with ErrProjectBusy.
func (s *ProjectStore) Delete(ctx context.Context, id string) error {
	if s == nil || s.db == nil {
		return ErrProjectNotFound
	}
	id = strings.TrimSpace(id)
	tx, err := dbx.BeginTx(ctx, s.db, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	d := dbx.DialectOf(tx)
	var live int
	if err := tx.QueryRowContext(ctx, projectLiveRunCountSQL.For(d),
		id, s.agentID).Scan(&live); err != nil {
		return err
	}
	if live > 0 {
		return ErrProjectBusy
	}
	// The fire history and the stage-1 memory jobs carry no foreign key to the
	// sessions and cron jobs they name, so they are cleared by hand before the
	// rows they refer to go. Everything else hangs off fb_sessions through a
	// foreign key and cascades when those rows are deleted (foreign keys are on
	// at runtime).
	if _, err := tx.ExecContext(ctx, projectDeleteCronRunsBySessionSQL.For(d), id, s.agentID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, projectDeleteMemoryJobsSQL.For(d), id, s.agentID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, projectDeleteCronRunsByJobSQL.For(d), id, s.agentID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, projectDeleteCronJobsSQL.For(d), id, s.agentID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, projectDeleteSessionsSQL.For(d), id, s.agentID); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, projectDeleteSQL.For(d), id, s.agentID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrProjectNotFound
	}
	return tx.Commit()
}

// DeletePreview reports what Delete would remove: the conversations the
// project's sessions tab lists — the same predicate ListSessionsForProject
// applies, so an imported subagent child counts and an empty shell does not
// (empty shells are deleted too but not counted) — its cron jobs, and
// whether a run is in flight.
func (s *ProjectStore) DeletePreview(ctx context.Context, id string) (sessions int, cronJobs int, running bool, err error) {
	if s == nil || s.db == nil {
		return 0, 0, false, ErrProjectNotFound
	}
	id = strings.TrimSpace(id)
	if _, err = s.Get(ctx, id); err != nil {
		return 0, 0, false, err
	}
	d := dbx.DialectOf(s.db)
	if err = s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM fb_sessions
		 WHERE project_id=`+dbx.Placeholder(d, 1)+` AND agent_id=`+dbx.Placeholder(d, 2)+` AND source=`+dbx.Placeholder(d, 3)+` AND `+conversationHoldsAMessage,
		id, s.agentID, SessionSourceConversation).Scan(&sessions); err != nil {
		return 0, 0, false, err
	}
	if err = s.db.QueryRowContext(ctx, projectCronJobCountSQL.For(d), id, s.agentID).Scan(&cronJobs); err != nil {
		return 0, 0, false, err
	}
	var live int
	if err = s.db.QueryRowContext(ctx, projectLiveRunCountSQL.For(d),
		id, s.agentID).Scan(&live); err != nil {
		return 0, 0, false, err
	}
	return sessions, cronJobs, live > 0, nil
}

// ListProjectsOptions controls ListProjects.
type ListProjectsOptions struct {
	// Search filters by substring over name and root (case-insensitive).
	Search string
	// Sort is "updated" (default, newest first) or "name" (ascending).
	Sort string
	// Desc is the direction of Sort. Nil keeps the sort key's own default: a
	// time reads newest first, a name A→Z — which is what a table's first
	// click on a column header means.
	Desc *bool
}

// projectListWhere is the filter both list reads apply, so the page a table
// draws and the total it pages through always count the same rows. The search
// arm follows each engine's own case rule: SQLite's LIKE ignores ASCII case,
// MySQL's utf8mb4_bin collation does not, so it lowercases both sides, and
// PostgreSQL spells the same insensitivity ILIKE.
func (s *ProjectStore) projectListWhere(d dbx.Dialect, opts ListProjectsOptions) (string, []any) {
	where := "agent_id=" + dbx.Placeholder(d, 1)
	args := []any{s.agentID}
	if q := strings.TrimSpace(opts.Search); q != "" {
		like := "%" + escapeLikeArg(q) + "%"
		where += " AND (" + titleLikeFor(d, "name", dbx.Placeholder(d, 2)) +
			" OR " + titleLikeFor(d, "root", dbx.Placeholder(d, 3)) + ")"
		args = append(args, like, like)
	}
	return where, args
}

// projectListOrder puts the pinned projects first whatever the key and the
// direction are: the pin is the person's own ordering of the list, not a
// value of any column. A name sorts without regard to case, which SQLite
// spells COLLATE NOCASE and the other two spell LOWER(name).
func projectListOrder(d dbx.Dialect, opts ListProjectsOptions) string {
	byName := strings.EqualFold(strings.TrimSpace(opts.Sort), "name")
	desc := !byName
	if opts.Desc != nil {
		desc = *opts.Desc
	}
	direction := "ASC"
	if desc {
		direction = "DESC"
	}
	if byName {
		if d == dbx.SQLite {
			return "pinned DESC, name COLLATE NOCASE " + direction + ", id"
		}
		return "pinned DESC, LOWER(name) " + direction + ", id"
	}
	return "pinned DESC, updated_at " + direction + ", id"
}

// projectPageWindow clamps a requested window the way every project read
// does: a nonsensical limit or offset reads the first rows instead of
// failing.
func projectPageWindow(limit, offset int) (int, int) {
	if limit <= 0 {
		limit = 50
	}
	return min(limit, 500), max(offset, 0)
}

// ListProjects returns the agent's projects. Pinned ones lead within the
// chosen sort; the list pages rather than loading everything.
func (s *ProjectStore) ListProjects(ctx context.Context, opts ListProjectsOptions, limit, offset int) ([]Project, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	limit, offset = projectPageWindow(limit, offset)
	return s.projectPageRows(ctx, opts, limit, offset)
}

// ListProjectsPage returns one page of the agent's projects and how many rows
// the same search matches, so a table can draw a page and its pager in one
// round trip. An offset past the end reads the last page rather than an empty
// one — a delete that empties the last page lands on the page before it, the
// paging contract every list endpoint follows.
func (s *ProjectStore) ListProjectsPage(ctx context.Context, opts ListProjectsOptions, limit, offset int) ([]Project, int, error) {
	if s == nil || s.db == nil {
		return nil, 0, nil
	}
	limit, offset = projectPageWindow(limit, offset)
	d := dbx.DialectOf(s.db)
	where, args := s.projectListWhere(d, opts)
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM fb_projects WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	if offset >= total {
		offset = max(total-1, 0) / limit * limit
	}
	rows, err := s.projectPageRows(ctx, opts, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

// projectPageRows reads one window of the agent's projects. The window is
// already clamped by projectPageWindow.
func (s *ProjectStore) projectPageRows(ctx context.Context, opts ListProjectsOptions, limit, offset int) ([]Project, error) {
	d := dbx.DialectOf(s.db)
	where, args := s.projectListWhere(d, opts)
	query := `SELECT ` + projectColumns + ` FROM fb_projects WHERE ` + where +
		` ORDER BY ` + projectListOrder(d, opts) + ` LIMIT ` + dbx.Placeholder(d, len(args)+1) + ` OFFSET ` + dbx.Placeholder(d, len(args)+2)
	rows, err := s.db.QueryContext(ctx, query, append(args, limit, offset)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Project
	for rows.Next() {
		p, err := scanProject(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// BindSession records which project a session belongs to. The session store
// writes this when the session is created; it lives here so the ownership
// rules (same agent) are stated once.
func (s *ProjectStore) BindSession(ctx context.Context, sessionID, projectID string) error {
	if s == nil || s.db == nil {
		return nil
	}
	sessionID = strings.TrimSpace(sessionID)
	projectID = strings.TrimSpace(projectID)
	if sessionID == "" {
		return nil
	}
	if projectID != "" {
		if _, err := s.Get(ctx, projectID); err != nil {
			return err
		}
	}
	_, err := dbx.Exec(ctx, s.db, projectBindSessionSQL.For(dbx.DialectOf(s.db)), projectID, sessionID, s.agentID)
	return err
}

// SessionProjectType returns the project type a conversation was born with.
// A session this agent does not own, or one that does not exist, reads as
// coding — the behaviour of every conversation before types existed.
func (s *ProjectStore) SessionProjectType(ctx context.Context, sessionID string) (string, error) {
	projectType, found, err := s.SessionProjectTypeKnown(ctx, sessionID)
	if err != nil {
		return "", err
	}
	if !found {
		return ProjectTypeCoding, nil
	}
	return projectType, nil
}

// SessionProjectTypeKnown is SessionProjectType with the fact that matters to
// a caller that may run before the conversation exists: whether fb_sessions
// has the row at all. A conversation with no row has frozen nothing yet — it
// freezes its project's current type when it is born — while an existing row
// is the frozen type and must never be re-read from the project.
func (s *ProjectStore) SessionProjectTypeKnown(ctx context.Context, sessionID string) (projectType string, found bool, err error) {
	if s == nil || s.db == nil {
		return "", false, nil
	}
	var rowType string
	err = s.db.QueryRowContext(ctx, projectSessionTypeSQL.For(dbx.DialectOf(s.db)), strings.TrimSpace(sessionID), s.agentID).Scan(&rowType)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return NormalizeProjectType(rowType), true, nil
}

// ProjectForSession returns the project a session is bound to, if any.
func (s *ProjectStore) ProjectForSession(ctx context.Context, sessionID string) (Project, bool, error) {
	if s == nil || s.db == nil {
		return Project{}, false, nil
	}
	var projectID sql.NullString
	err := s.db.QueryRowContext(ctx, projectSessionProjectIDSQL.For(dbx.DialectOf(s.db)), strings.TrimSpace(sessionID), s.agentID).Scan(&projectID)
	if errors.Is(err, sql.ErrNoRows) {
		return Project{}, false, nil
	}
	if err != nil {
		return Project{}, false, err
	}
	if !projectID.Valid || strings.TrimSpace(projectID.String) == "" {
		return Project{}, false, nil
	}
	p, err := s.Get(ctx, projectID.String)
	if err != nil {
		return Project{}, false, nil
	}
	return p, true, nil
}
