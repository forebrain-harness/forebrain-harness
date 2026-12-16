package gateway

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/forebrain-harness/forebrain-harness/pkg/agent"
	"github.com/forebrain-harness/forebrain-harness/pkg/assembly"
	"github.com/forebrain-harness/forebrain-harness/pkg/channel"
	"github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/memory"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/skill"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
	"gopkg.in/yaml.v3"
)

func (s *Server) AttachExtraRoutes(routes Routes) {
	if s != nil {
		s.approvalRecovery.Do(func() { go s.recoverResolvedApprovalWaits() })
	}
	api := routes.Group("/api")
	api.Post("/auth/session", s.handleWebSessionCreate)

	rules := api.Group("/rules")
	rules.Get("/agent", s.handleAgentRuleFiles)
	rules.Get("/agent/:name", s.handleAgentRuleFile)
	rules.Put("/agent/:name", s.handleAgentRuleFile)
	rules.Get("/project/:projectId", s.handleProjectRuleFiles)
	rules.Get("/project/:projectId/file", s.handleProjectRuleFile)
	rules.Put("/project/:projectId/file", s.handleProjectRuleFile)
	api.Get("/auth/session", s.handleWebSessionProbe)
	// Web sign-in for the providers the models page can log in to: start a
	// flow and get an id back, poll that id for the authorization URL and the
	// ending, and cancel a login the page walked away from.
	auth := api.Group("/auth")
	auth.Post("/login/:provider", s.handleAuthLoginStart)
	auth.Get("/login/:provider/:loginId", s.handleAuthLoginStatus)
	auth.Post("/login/:provider/:loginId/cancel", s.handleAuthLoginCancel)
	// The redirect a ChatGPT sign-in sends the browser to is a localhost
	// address, so a gateway on another machine never sees it: the page asks the
	// user to paste the address back here instead.
	auth.Post("/login/:provider/:loginId/callback", s.handleAuthLoginCallback)
	api.Get("/tools", s.handleToolsList)
	api.Get("/models", s.handleModelsList)

	// The machine's own filesystem, for the new-chat page's folder picker: list
	// a directory's subdirectories, create one, and read/write a directory's
	// trust decision. All behind the same control-plane auth as every /api route.
	host := api.Group("/host")
	host.Get("/dirs", s.handleHostDirs)
	host.Post("/dirs", s.handleHostDirs)
	host.Get("/trust", s.handleHostTrust)
	host.Post("/trust", s.handleHostTrust)

	permissions := api.Group("/permissions")
	permissions.Get("/approval-default", s.handleApprovalDefaultGet)
	permissions.Put("/approval-default", s.handleApprovalDefaultPut)
	// The batch project group's one setting (plans/216 §3.6): whether a new
	// batch project starts with its sandbox on. The value keeps being stored
	// and read on a machine with no sandbox — the page is what hides it there.
	permissions.Get("/batch-sandbox-default", s.handleBatchSandboxDefaultGet)
	permissions.Put("/batch-sandbox-default", s.handleBatchSandboxDefaultPut)
	permissions.Get("/session-preset", s.handleSessionPresetGet)
	permissions.Post("/session-preset", s.handleSessionPreset)
	permissions.Get("/rules", s.handlePermissionRules)
	permissions.Post("/evaluate", s.handlePermissionEvaluate)
	permissions.Get("/explain", s.handlePermissionExplain)
	permissions.Post("/updates", s.handlePermissionUpdate)

	api.Get("/slash/commands", s.handleSlashCommands)
	api.Get("/memories/settings", s.handleMemoriesSettings)
	api.Post("/memories/settings", s.handleMemoriesSettings)
	api.Post("/memories/reset", s.handleMemoriesReset)
	api.Get("/memories/files", s.handleMemoriesFilesList)
	api.Get("/memories/file", s.handleMemoriesFileRead)
	api.Put("/memories/file", s.handleMemoriesFileWrite)
	api.Post("/memories/files/delete", s.handleMemoriesFilesDelete)

	agents := api.Group("/agents")
	agents.Get("/primary", s.handlePrimaryAgents)
	agents.Post("/primary", s.handlePrimaryAgentCreate)
	agents.Put("/primary/:id", s.handlePrimaryAgentUpdate)
	agents.Delete("/primary/:id", s.handlePrimaryAgentDelete)
	agents.Post("/primary/switch", s.handlePrimaryAgentSwitch)
	// One primary agent's own MCP servers (agents.definitions.<id>.mcp_servers),
	// managed from the web on the same terms as the shared list.
	agents.Post("/primary/:id/mcp/servers", s.handleMCPAgentServersWrite)
	agents.Post("/primary/:id/mcp/servers/test", s.handleMCPAgentServersTest)
	agents.Put("/primary/:id/mcp/servers/:name", s.handleMCPAgentServersWrite)
	agents.Delete("/primary/:id/mcp/servers/:name", s.handleMCPAgentServersWrite)
	// One primary agent's subagent configuration (plan 079): the built-ins its
	// model may dispatch, switched off or repointed one by one, and the custom
	// subagents it defines. The defaults endpoints carry the global switch the
	// settings page owns; the model options are the same list the conversation's
	// model menu offers, for the drawer's model picker.
	agents.Get("/defaults/subagents", s.handleSubagentsDefaultGet)
	agents.Put("/defaults/subagents", s.handleSubagentsDefaultPut)
	agents.Get("/primary/:id/model-options", s.handleAgentModelOptions)
	agents.Get("/primary/:id/subagents", s.handleAgentSubagentsList)
	agents.Post("/primary/:id/subagents", s.handleAgentSubagentCreate)
	agents.Put("/primary/:id/subagent-switch", s.handleAgentSubagentSwitch)
	agents.Get("/primary/:id/subagents/:name", s.handleAgentSubagentGet)
	agents.Put("/primary/:id/subagents/:name", s.handleAgentSubagentUpdate)
	agents.Delete("/primary/:id/subagents/:name", s.handleAgentSubagentDelete)
	agents.Put("/primary/:id/subagents/:name/enabled", s.handleAgentSubagentEnabled)
	// The install-wide shared subagent registry (plan 314): one definition every
	// primary agent may enable on its own page, plus the four per-type default
	// model rows the settings page edits beside them. A different prefix from
	// /primary/:id/subagents on purpose — this registry is nobody's agent.
	agents.Get("/subagents/shared", s.handleSharedSubagentsList)
	agents.Post("/subagents/shared", s.handleSharedSubagentCreate)
	agents.Put("/subagents/shared/types/:type", s.handleSharedSubagentTypeUpdate)
	agents.Put("/subagents/shared/:name", s.handleSharedSubagentUpdate)
	agents.Delete("/subagents/shared/:name", s.handleSharedSubagentDelete)
	agents.Get("/roster", s.handleAgentRoster)
	// The cancels act on live state (the run controller, the input queue, a
	// parked approval), so each one is registered with the table an
	// operation is forwarded by (plan 213 §3.2): a request that reaches a
	// replica which is not running the conversation is sent to the one that is.
	agents.Post("/cancel-all", s.forwardRunOpToEveryReplica("agent_cancel_all", s.handleAgentCancelAll))
	agents.Post("/:agentId/cancel", s.forwardRunOpToPrimaryAgentOwner("agent_cancel", s.handlePrimaryAgentCancel))
	api.Post("/subagents/:id/cancel", s.forwardRunOpToEveryReplica("subagent_cancel", s.handleSubagentCancel))

	skills := api.Group("/skills")
	skills.Get("/", s.handleSkillsList)
	skills.Post("/", s.handleSkillsCreate)
	skills.Post("/install", s.handleSkillsInstall)
	skills.Post("/install/upload", s.handleSkillsInstallUpload)
	skills.Get("/:name", s.handleSkillGet)
	skills.Put("/:name", s.handleSkillsUpdate)
	skills.Post("/toggle", s.handleSkillsToggle)
	skills.Get("/:name/download", s.handleSkillDownload)
	skills.Get("/:name/files", s.handleSkillFilesList)
	skills.Get("/:name/file", s.handleSkillFileRead)
	skills.Put("/:name/file", s.handleSkillFileWrite)
	skills.Post("/download", s.handleSkillsDownloadBatch)
	skills.Delete("/:name", s.handleSkillDelete)
	// Drafts and versions: the same lifecycle, addressed by name under the
	// agent's own route set.
	skills.Get("/:name/versions", s.handleSkillVersions)
	skills.Post("/:name/publish", s.handleSkillPublish)
	skills.Post("/:name/draft/discard", s.handleSkillDraftDiscard)
	skills.Post("/:name/versions/:v/restore", s.handleSkillVersionRestore)
	skills.Post("/:name/pull", s.handleSkillPull)
	skills.Get("/:name/diff", s.handleSkillDiff)
	skills.Get("/:name/versions/:v/download", s.handleSkillVersionDownload)
	// Workshop artifacts: what an evaluation or trigger run left behind,
	// read back for the workbench's evaluation and trigger tabs.
	skills.Get("/:name/workshop/evals", s.handleSkillWorkshopEvals)
	skills.Put("/:name/workshop/evals/:iteration/feedback", s.handleSkillWorkshopFeedback)
	skills.Get("/:name/workshop/trigger", s.handleSkillWorkshopTrigger)

	workspace := api.Group("/workspace")
	workspace.Get("/tree", s.handleWorkspaceTree)
	workspace.Get("/snippet", s.handleWorkspaceSnippet)
	workspace.Get("/mentions", s.handleMentionSearch)
	workspace.Post("/mentions/accept", s.handleMentionAccept)
	// The workbench's file write endpoints (plan 017): read, write/create,
	// rename and delete, all rooted by filesRoot and contained by
	// ResolveWithinRoots. A path inside a versioned skill's formal directory
	// is redirected into that skill's draft.
	workspace.Get("/file", s.handleWorkspaceFileRead)
	// The image pixel channel: the same file view, served as bytes so a surface
	// can draw a thumbnail by path (never base64 in an event or JSON response).
	workspace.Get("/file/raw", s.handleWorkspaceFileRaw)
	workspace.Put("/file", s.handleWorkspaceFileWrite)
	workspace.Post("/rename", s.handleWorkspaceRename)
	workspace.Delete("/entry", s.handleWorkspaceEntryDelete)

	// The model a conversation that does not exist yet would start on, with the
	// same options and levels a session's own read lists: the new-chat page
	// draws its model and effort chips from it and carries the pick into the
	// session its first message opens.
	api.Get("/chat/model", s.handleChatModelDefault)

	chatSessions := api.Group("/chat/sessions")
	chatSessions.Get("/", s.handleChatSessions)
	chatSessions.Post("/", s.handleChatSessionCreate)
	chatSessions.Post("/:id/title", s.batchReadOnly(s.handleChatSessionTitle))
	chatSessions.Get("/:id/messages", s.handleChatMessages)
	// What one user message attached, by the message that holds it: the route a
	// path-recorded attachment (the terminal's pasted screenshot) is opened by.
	chatSessions.Get("/:id/messages/:row/attachments/:n", s.handleChatMessageAttachment)
	chatSessions.Get("/:id/events", s.handleChatSessionEvents)
	// The peer messages waiting for this conversation's person, read when a
	// page binds so a reload shows what a live arrival would have (plan 200 §3).
	chatSessions.Get("/:id/peers/held", s.handleSessionPeersHeld)
	chatSessions.Get("/:id/context", s.handleChatSessionContext)
	chatSessions.Get("/:id/tool-audit", s.handleSessionToolAudit)
	chatSessions.Get("/:id/cost-summary", s.handleSessionCostSummary)
	chatSessions.Get("/:id/subagent-history", s.handleSessionSubagentHistory)
	chatSessions.Get("/:id/todos", s.handleSessionTodos)
	chatSessions.Get("/:id/plan-md", s.handleSessionPlanMarkdown)
	chatSessions.Get("/:id/plans", s.handleSessionPlans)
	chatSessions.Get("/:id/tool-output/:retrieve", s.handleChatToolOutput)
	chatSessions.Get("/:id/subagents/:agent/tool-output/:retrieve", s.handleSubagentToolOutput)
	chatSessions.Get("/:id/approval-request", s.handleSessionApprovalRequest)
	chatSessions.Get("/:id/mode", s.handleSessionMode)
	// The conversation's own model choice, session-scoped like /model's live
	// switch: the runner's published default is never touched here.
	chatSessions.Get("/:id/model", s.handleChatSessionModelGet)
	chatSessions.Put("/:id/model", s.batchReadOnly(s.handleChatSessionModelPut))
	chatSessions.Get("/:id", s.handleChatSession)
	chatSessions.Post("/:id/compact", s.batchReadOnly(s.handleSessionCompact))
	// "Rewind to before a message" (plan 033): preview, run, undo, and the
	// workbench's changed-files list. All three modes and both surfaces run the
	// same pkg/turn engine.
	chatSessions.Get("/:id/rewind-preview", s.handleSessionRewindPreview)
	chatSessions.Post("/:id/rewind", s.batchReadOnly(s.handleSessionRewind))
	chatSessions.Post("/:id/rewind/undo", s.batchReadOnly(s.handleSessionRewindUndo))
	chatSessions.Get("/:id/file-changes", s.handleSessionFileChanges)
	chatSessions.Post("/:id/file-changes/revert", s.batchReadOnly(s.handleSessionFileChangesRevert))
	chatSessions.Get("/:id/file-changes/diff", s.handleSessionFileChangesDiff)
	// Esc in the conversation itself: stop the model call in flight so the
	// steers queued behind it go now, inside the same turn. The answer is the
	// engine's, not the surface's guess — false means Esc keeps its other
	// meaning there and the surface stops the run.
	chatSessions.Post("/:id/interrupt-send", s.batchReadOnly(s.handleSessionInterruptSend))
	// A subagent's own view talks to that subagent through these — the same
	// semantics the terminal's subagent view has (plan 007), decided in the
	// engine (plan 005): steer, recall, interrupt-and-send, context, and the
	// budget it opens with. There is no withdraw (a view only steers a running
	// execution) and no compact (a subagent's own summary is not the user's to
	// run) — plan 142.
	chatSessions.Post("/:id/subagents/:agent/input", s.batchReadOnly(s.handleSubagentInput))
	chatSessions.Post("/:id/subagents/:agent/queued-input", s.batchReadOnly(s.handleSubagentQueuedInput))
	chatSessions.Post("/:id/subagents/:agent/interrupt-send", s.batchReadOnly(s.handleSubagentInterruptSend))
	chatSessions.Post("/:id/subagents/:agent/pause", s.batchReadOnly(s.handleSubagentPause))
	chatSessions.Get("/:id/subagents/:agent/context", s.handleSubagentContext)
	chatSessions.Get("/:id/subagents/:agent/budget", s.handleSubagentBudget)

	// The conversation's deliverables (plan 146): what present_files
	// registered — the rows, their bytes (a download by default, inline only
	// for types that earn it), an archive's directory, and the LibreOffice
	// PDF preview of an office document.
	chatSessions.Get("/:id/artifacts", s.handleSessionArtifacts)
	chatSessions.Get("/:id/artifacts/:aid", s.handleSessionArtifact)
	chatSessions.Get("/:id/artifacts/:aid/content", s.handleSessionArtifactContent)
	chatSessions.Get("/:id/artifacts/:aid/preview.pdf", s.handleSessionArtifactPreviewPDF)
	chatSessions.Get("/:id/artifacts/:aid/entries", s.handleSessionArtifactEntries)

	api.Post("/internal/worker-event", s.handleWorkerInternalEvent)

	actions := api.Group("/actions")
	actions.Get("/", s.handleActions)
	actions.Post("/ask", s.handleActionsAsk)
	// Answering an action resumes the conversation's run in this process, so
	// these four are forwarded to the replica that owns it (plan 213 §3.2).
	actions.Post("/:id/answer", s.forwardRunOpToActionOwner("action_answer", s.handleActionsAnswer))
	actions.Post("/:id/approve", s.forwardRunOpToActionOwner("action_approve", s.handleActionsApprove))
	actions.Post("/:id/deny", s.forwardRunOpToActionOwner("action_deny", s.handleActionsDeny))
	actions.Post("/:id/plan-review", s.forwardRunOpToActionOwner("action_plan_review", s.handleActionPlanReview))

	projects := api.Group("/v1/projects")
	projects.Get("/", s.handleProjectsList)
	projects.Post("/", s.handleProjectsCreate)
	// Static before /:id, so "default-type" is not read as a project id. The
	// new-project dialog calls it to preselect the type a folder would get.
	projects.Get("/default-type", s.handleProjectDefaultType)
	projects.Get("/:id", s.handleProjectOne)
	projects.Patch("/:id", s.handleProjectOne)
	projects.Delete("/:id", s.handleProjectDelete)
	projects.Get("/:id/delete-preview", s.handleProjectDeletePreview)
	projects.Post("/:id/pin", s.handleProjectPin)
	// The "save to" dialog's view of a project's own directories: list one
	// directory's subdirectories, and make a new one.
	projects.Get("/:id/dirs", s.handleProjectDirs)
	projects.Post("/:id/dirs", s.handleProjectDirs)
	projects.Get("/:id/sessions", s.handleProjectSessionsList)
	projects.Post("/:id/sessions", s.handleProjectSessionsCreate)
	// A batch project's business tasks: the list its page draws, and one task
	// with its execution history.
	projects.Get("/:id/tasks", s.handleProjectTasksList)

	tasks := api.Group("/v1/tasks")
	tasks.Get("/:task_id", s.handleTaskOne)
	projects.Get("/:id/mcp", s.handleProjectMCPPreview)
	projects.Post("/:id/mcp/consent", s.handleProjectMCPConsent)
	// The project's own MCP file, edited from the web: create, update, delete,
	// and a connection test that writes nothing.
	projects.Post("/:id/mcp/servers", s.handleProjectMCPServersWrite)
	projects.Post("/:id/mcp/servers/test", s.handleProjectMCPServersTest)
	projects.Put("/:id/mcp/servers/:name", s.handleProjectMCPServersWrite)
	projects.Delete("/:id/mcp/servers/:name", s.handleProjectMCPServersWrite)
	projects.Get("/:id/lsp", s.handleProjectLSPPreview)
	projects.Post("/:id/lsp/consent", s.handleProjectLSPConsent)
	// The one-screen project servers confirmation the session view opens, its
	// answer, and the project page's "always allow" switch.
	projects.Get("/:id/servers/pending", s.handleProjectServersPending)
	projects.Post("/:id/servers/consent", s.handleProjectServersConsent)
	projects.Put("/:id/servers/auto-allow", s.handleProjectServersAutoAllow)

	// Scheduled tasks and channels belong to a project, so their routes hang
	// off the project they configure.
	projects.Get("/:id/cron/jobs", s.handleCronJobs)
	projects.Post("/:id/cron/jobs", s.handleCronJobs)
	projects.Post("/:id/cron/preview", s.handleCronPreview)
	projects.Get("/:id/cron/jobs/:jobId", s.handleCronJob)
	projects.Put("/:id/cron/jobs/:jobId", s.handleCronJob)
	projects.Delete("/:id/cron/jobs/:jobId", s.handleCronJob)
	projects.Post("/:id/cron/jobs/:jobId/run", s.handleCronJobRun)
	projects.Get("/:id/cron/jobs/:jobId/runs", s.handleCronJobRuns)
	projects.Get("/:id/channels", s.handleChannels)
	projects.Put("/:id/channels", s.handleChannels)
	// The chats this project's channels have spoken with, for the settings page
	// that fills in where a task's end notification goes.
	projects.Get("/:id/channel-targets", s.handleProjectChannelTargets)

	// Project-scoped skill lifecycle: /projects/:id/skills mirrors /skills
	// operation for operation, scoped to the route's project.
	projects.Get("/:id/skills", s.handleProjectSkillsList)
	projects.Post("/:id/skills", s.handleProjectSkillsCreate)
	projects.Post("/:id/skills/install", s.handleProjectSkillsInstall)
	projects.Post("/:id/skills/install/upload", s.handleProjectSkillsInstallUpload)
	projects.Get("/:id/skills/:name", s.handleProjectSkillGet)
	projects.Put("/:id/skills/:name", s.handleProjectSkillsUpdate)
	projects.Post("/:id/skills/toggle", s.handleProjectSkillsToggle)
	projects.Get("/:id/skills/:name/download", s.handleProjectSkillsDownload)
	projects.Post("/:id/skills/download", s.handleProjectSkillsDownloadBatch)
	projects.Delete("/:id/skills/:name", s.handleProjectSkillsDelete)
	// Project-scoped drafts and versions, mirroring the agent's routes.
	projects.Get("/:id/skills/:name/versions", s.handleProjectSkillVersions)
	projects.Post("/:id/skills/:name/publish", s.handleProjectSkillPublish)
	projects.Post("/:id/skills/:name/draft/discard", s.handleProjectSkillDraftDiscard)
	projects.Post("/:id/skills/:name/versions/:v/restore", s.handleProjectSkillVersionRestore)
	projects.Post("/:id/skills/:name/pull", s.handleProjectSkillPull)
	projects.Get("/:id/skills/:name/diff", s.handleProjectSkillDiff)
	projects.Get("/:id/skills/:name/versions/:v/download", s.handleProjectSkillVersionDownload)
	projects.Get("/:id/skills/:name/workshop/evals", s.handleProjectSkillWorkshopEvals)
	projects.Put("/:id/skills/:name/workshop/evals/:iteration/feedback", s.handleProjectSkillWorkshopFeedback)
	projects.Get("/:id/skills/:name/workshop/trigger", s.handleProjectSkillWorkshopTrigger)
	projects.Get("/:id/permissions/rules", s.handleProjectPermissionRules)
	projects.Post("/:id/permissions/updates", s.handleProjectPermissionUpdate)
	projects.Get("/:id/permissions/explain", s.handleProjectPermissionExplain)

	mcp := api.Group("/v1/mcp")
	mcp.Get("/servers", s.handleMCPServersV1)
	// The shared MCP list in forebrain.yaml: create, update, delete, and a
	// connection test that writes nothing.
	mcp.Post("/servers", s.handleMCPGlobalServersWrite)
	mcp.Post("/servers/test", s.handleMCPServersTest)
	mcp.Put("/servers/:name", s.handleMCPGlobalServersWrite)
	mcp.Delete("/servers/:name", s.handleMCPGlobalServersWrite)
	mcp.Post("/servers/disable", s.handleMCPServerDisableV1)
	mcp.Post("/servers/enable", s.handleMCPServerEnableV1)
	mcp.Post("/oauth/pkce/start", s.handleMCPOAuthPKCEStart)
	mcp.Post("/oauth/pkce/finish", s.handleMCPOAuthPKCEFinish)

	lsp := api.Group("/v1/lsp")
	lsp.Get("/", s.handleLSPSnapshot)
	lsp.Post("/servers/enable", s.handleLSPServerEnable)
	lsp.Post("/servers/disable", s.handleLSPServerDisable)
	lsp.Post("/servers/restart", s.handleLSPServerRestart)
	lsp.Post("/servers/install", s.handleLSPServerInstall)
	lsp.Post("/recommendations/reset", s.handleLSPRecommendationsReset)
	lsp.Post("/recommendations/:id/decision", s.handleLSPRecommendationDecision)

	// The processes panel (plan 520): what is running in this harness process,
	// the stop, and the bounded log. The route parameter is the process id.
	processes := api.Group("/v1/processes")
	processes.Get("/", s.handleProcessesList)
	processes.Post("/:id/stop", s.handleProcessesStop)
	processes.Get("/:id/log", s.handleProcessesLog)

	files := api.Group("/files")
	files.Post("/", s.handleFiles)
	files.Get("/:id", s.handleFileOne)
	files.Get("/:id/download", s.handleFileDownload)
	files.Post("/:id/parse", s.handleFileParse)
	files.Get("/:id/text", s.handleFileText)

	api.Get("/heartbeats", s.handleHeartbeats)
	api.Get("/heartbeat", s.handleHeartbeat)
	api.Put("/heartbeat", s.handleHeartbeat)
	api.Delete("/heartbeat", s.handleHeartbeat)

	api.Get("/auto-continue", s.handleAutoContinue)
	api.Delete("/auto-continue", s.handleAutoContinue)
	api.Get("/paid-tier-offer", s.handlePaidTierOffer)
	api.Post("/paid-tier-offer", s.handlePaidTierOffer)
	api.Post("/prompt-suggestion", s.handlePromptSuggestion)

	// The agents other processes on this machine host, and the answers to a
	// held peer message (plan 200 §3). The drawer reads the first; the banner's
	// two buttons post to the others.
	api.Get("/peers", s.handlePeersDirectory)
	api.Post("/peers/held/:msgID/release", s.handlePeerHeldRelease)
	api.Post("/peers/held/:msgID/deny", s.handlePeerHeldDeny)

	api.Get("/config", s.handleConfigFile)
	api.Put("/config", s.handleConfigFile)
	// The settings page's own read and group save (plan 191 §3.1): every item
	// the page draws, by path, with credentials reduced to whether they are set
	// and their last four characters.
	api.Get("/settings", s.handleSettings)
	api.Patch("/settings", s.handleSettings)
	// The keys forebrain.yaml supports (plan 207 §3.6): the configuration
	// editor flags every other key instead of letting a reader believe it
	// configures something.
	api.Get("/config/file-schema", s.handleConfigFileSchema)
	// What the settings page's runtime tab shows: the facts only the gateway
	// knows. The version and the address the browser reached are the
	// browser's own.
	api.Get("/runtime", s.handleRuntimeInfo)
	// The log page (plan 287): every process's records under <home>/logs, read
	// only. One call's request and response are fetched on their own.
	api.Get("/logs", s.handleLogs)
	api.Get("/logs/exchange", s.handleLogExchange)
	api.Get("/logs/blob", s.handleLogBlob)
	// The models page (plan 265): the install-wide model table by row id, the one
	// list every model picker reads, the built-in providers a form is built from,
	// the live capability lookup, and the two things the page tests a row with.
	api.Get("/llm-models", s.handleLLMModels)
	api.Post("/llm-models", s.handleLLMModels)
	api.Get("/llm-models/choices", s.handleLLMModelChoices)
	api.Get("/llm-models/catalog-caps", s.handleLLMModelCatalogCaps)
	api.Post("/llm-models/catalog-caps", s.handleLLMModelCatalogCaps)
	api.Post("/llm-models/test", s.handleLLMModelTest)
	// The models form's name picker: which models this provider and key let a
	// not-yet-saved row use, asked live. A refusal answers an empty list.
	api.Post("/llm-models/provider-models", s.handleLLMModelProviderModels)
	api.Put("/llm-models/:id", s.handleLLMModelByID)
	api.Delete("/llm-models/:id", s.handleLLMModelByID)
	api.Put("/llm-models/:id/default", s.handleLLMModelSetDefault)
	api.Post("/llm-models/:id/refresh-key", s.handleLLMModelRefreshKey)
	api.Get("/llm-providers", s.handleLLMProviders)
	// The subscriptions the page signs in to: the registry, what a finished
	// sign-in offers, the write that turns chosen offers into model rows, and
	// the sign-out that removes a stored login.
	api.Get("/subscriptions", s.handleSubscriptions)
	api.Get("/subscriptions/:id/offers", s.handleSubscriptionOffers)
	api.Get("/subscriptions/:id/usage", s.handleSubscriptionUsage)
	api.Post("/subscriptions/:id/provision", s.handleSubscriptionProvision)
	api.Post("/subscriptions/:id/logout", s.handleSubscriptionLogout)
	// The operator's variables (plan 259), which took over from the home .env:
	// MCP and LSP entries resolve them as ${NAME}.
	api.Get("/env-vars", s.handleEnvVars)
	api.Put("/env-vars/:name", s.handleEnvVar)
	api.Delete("/env-vars/:name", s.handleEnvVar)
	api.Get("/hooks", s.handleHooks)
	api.Put("/hooks", s.handleHooks)
	api.Get("/cron-settings", s.handleCronSettings)
	api.Put("/cron-settings", s.handleCronSettings)

	runs := api.Group("/runs")
	// Cancelling and steering act on the run's live controller and input queue,
	// which exist only in the replica running it (plan 213 §3.2).
	runs.Post("/:id/cancel", s.forwardRunOpToRunOwner("run_cancel", s.handleRunCancel))
	runs.Post("/:id/input", s.forwardRunOpToRunOwner("run_input", s.handleRunInput))
	runs.Post("/:id/queued-input", s.forwardRunOpToRunOwner("run_queued_input", s.handleRunQueuedInput))
	runs.Get("/:id/events", s.handleRunEvents)
	runs.Get("/:id/subagents", s.handleRunSubagents)
}

func (s *Server) recoverResolvedApprovalWaits() {
	if s == nil || s.RunRT == nil || s.Actions == nil || s.Runner == nil {
		return
	}
	s.recoverResolvedApprovalWaitsOnce()
	// A crashed process may have refreshed its lease immediately before exit.
	// One delayed pass reaches those rows once their fence expires; a genuinely
	// live owner keeps heartbeating and remains protected.
	time.AfterFunc(state.WaitResumeLease+250*time.Millisecond, s.recoverResolvedApprovalWaitsOnce)
}

func (s *Server) recoverResolvedApprovalWaitsOnce() {
	if s == nil || s.RunRT == nil || s.Actions == nil || s.Runner == nil {
		return
	}
	// Every session, deliberately: this server speaks for all of them and
	// publishes each report onto the event stream of the session that owns it,
	// so a client only ever sees what belongs to the conversation it is
	// watching. A surface bound to one conversation scopes its own scan instead.
	ids, err := s.RunRT.ListResolvedWaitActionIDs(context.Background(), "", 0)
	if err != nil {
		slog.Warn("approval recovery scan failed", "err", err)
		return
	}
	uncertain, uncertainErr := s.RunRT.ListUncertainResolvedWaits(context.Background(), "", 0)
	if uncertainErr != nil {
		slog.Warn("uncertain approval recovery scan failed", "err", uncertainErr)
	} else {
		for _, wait := range uncertain {
			s.interruptUncertainGatewayApproval(wait)
		}
	}
	for _, actionID := range ids {
		s.resumeGatewayRun(actionID, false)
	}
}

func (s *Server) interruptUncertainGatewayApproval(wait state.Wait) {
	if s == nil || s.RunRT == nil || strings.TrimSpace(wait.RunID) == "" {
		return
	}
	const reason = "approval continuation was interrupted after execution began; tool outcome is uncertain and was not retried"
	ctx := context.Background()
	if err := s.RunRT.MarkWaitResumeUncertain(ctx, wait.RunID, wait.ActionID); err != nil {
		return
	}
	runRecord, _ := s.RunRT.GetRun(ctx, wait.RunID)
	sessionID := ""
	if runRecord != nil {
		sessionID = runRecord.SessionID
	}
	s.runController().Cancel(wait.RunID, errors.New(reason))
	s.finishRun(ctx, sessionID, wait.RunID, state.RunStatusFailed)
	// This run ends here, with no turn end of its own to settle it: register
	// what it wrote before the frame that lists it. (A subagent's run settles
	// nothing — the seam's own guard answers that.)
	if s.Core != nil {
		s.Core.CollectRunDeliverables(ctx, sessionID, wait.RunID)
	}
	_ = s.publishGatewayRunEvent(ctx, sessionID, wait.RunID, event.RunEventTurnError, event.TurnErrorPayload{Error: reason, Message: reason})
	if strings.TrimSpace(wait.AgentID) != "" {
		parentRunID := ""
		if runRecord != nil {
			parentRunID = runRecord.ParentRunID
		}
		_ = s.RunEvents().Publish(ctx, event.NewRunEvent(
			"approval-uncertain:"+wait.ActionID, wait.RunID, sessionID, event.RunEventSubagentEnded,
			event.SubagentEndedPayload{AgentID: wait.AgentID, AgentType: wait.SubagentType, TaskID: wait.AgentID, Status: "interrupted", Error: reason, ParentRunID: parentRunID, ExecutionID: wait.RunID}, time.Now(),
		))
	}
}

func (s *Server) handleWorkspaceTree(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	q := r.URL.Query()
	root, full, err := s.resolveFilesPath(r.Context(), q.Get("session_id"), q.Get("project_id"), strings.TrimSpace(q.Get("path")))
	if err != nil {
		if errors.Is(err, tool.ErrPathNotAllowed) {
			http.Error(w, "path is outside the workspace", http.StatusBadRequest)
			return
		}
		writeFilesRootError(w, err)
		return
	}
	st, statErr := os.Stat(full)
	if statErr != nil {
		http.Error(w, statErr.Error(), http.StatusNotFound)
		return
	}
	if !st.IsDir() {
		http.Error(w, "not a directory", http.StatusBadRequest)
		return
	}
	entries, readErr := os.ReadDir(full)
	if readErr != nil {
		http.Error(w, readErr.Error(), http.StatusInternalServerError)
		return
	}
	type row struct {
		Name  string `json:"name"`
		Path  string `json:"path"`
		IsDir bool   `json:"is_dir"`
	}
	out := make([]row, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		// The version store's history is not workspace content: it never
		// shows in the tree, exactly like .git.
		if name == ".git" || name == ".versions" {
			continue
		}
		entryPath := filepath.Join(full, name)
		info, infoErr := os.Stat(entryPath)
		if infoErr != nil {
			// Broken link or unreadable entry: not something the tree can
			// open, so it is not listed.
			continue
		}
		resolved, resolveErr := tool.ResolveWithinRoots(entryPath, []string{root})
		if resolveErr != nil {
			continue
		}
		rel, relErr := filepath.Rel(root, resolved)
		if relErr != nil {
			continue
		}
		out = append(out, row{Name: name, Path: filepath.ToSlash(rel), IsDir: info.IsDir()})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsDir != out[j].IsDir {
			return out[i].IsDir
		}
		li, lj := strings.ToLower(out[i].Name), strings.ToLower(out[j].Name)
		if li != lj {
			return li < lj
		}
		return out[i].Name < out[j].Name
	})
	relRoot, relErr := filepath.Rel(root, full)
	if relErr != nil {
		http.Error(w, relErr.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"path":    filepath.ToSlash(relRoot),
		"records": out,
	})
}

// modelsDiscoveryTimeout bounds one ChatGPT model discovery inside a /models
// request. The listing is one HTTP call on already-loaded credentials; a
// stuck upstream must not hold the HTTP request open with it.
const modelsDiscoveryTimeout = 10 * time.Second

func (s *Server) handleModelsList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	limit := 0
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = n
		}
	}
	q := turn.ModelCatalogQuery{
		Query:    strings.TrimSpace(r.URL.Query().Get("q")),
		Provider: strings.TrimSpace(r.URL.Query().Get("provider")),
		Limit:    limit,
	}
	ctx, cancel := context.WithTimeout(r.Context(), modelsDiscoveryTimeout)
	defer cancel()
	var listing turn.ModelCatalogListing
	if s != nil && s.Core != nil {
		listing = s.Core.ListModelCatalogLive(ctx, q)
	} else {
		listing = turn.ListModelCatalogLive(ctx, nil, q)
	}
	if listing.Records == nil {
		listing.Records = []turn.ModelRecord{}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"records": listing.Records,
		"status":  listing.Status,
		// The endpoint each provider defaults to. It rides with the catalog
		// because it is catalog metadata, not a per-provider setting: a form
		// offering the providers fills the base URL in from here instead of
		// keeping its own copy of the table.
		"provider_base_urls": providerBaseURLDefaults(),
	})
}

// providerBaseURLDefault is one provider's default endpoint, as the listing
// reports it.
type providerBaseURLDefault struct {
	Provider string `json:"provider"`
	BaseURL  string `json:"base_url"`
}

// providerBaseURLDefaults lists the table in provider order. A list rather
// than an object: a client that camel-cases response keys would rewrite an
// object's keys, and a provider id is data — arcee-ai must not arrive as
// arceeAi.
func providerBaseURLDefaults() []providerBaseURLDefault {
	table := config.ProviderDefaultBaseURLTable()
	providers := make([]string, 0, len(table))
	for provider := range table {
		providers = append(providers, provider)
	}
	sort.Strings(providers)
	out := make([]providerBaseURLDefault, 0, len(providers))
	for _, provider := range providers {
		out = append(out, providerBaseURLDefault{Provider: provider, BaseURL: table[provider]})
	}
	return out
}

func (s *Server) handleSlashCommands(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	surface, err := slashDiscoverySurfaceForChannel(r.URL.Query().Get("surface"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	opts := turn.DiscoveryOptions{
		DuringRun:        parseBoolQuery(r, "during_run"),
		SideConversation: parseBoolQuery(r, "side"),
		// The list a subagent's own view offers: the commands that act on the
		// conversation are dropped (plan 007's D4 classification).
		SubagentView: strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("view")), "subagent"),
	}
	type slashOptionsPayload struct {
		DuringRun        bool `json:"during_run"`
		SideConversation bool `json:"side_conversation"`
	}
	var records []turn.SlashCommandRecord
	if s != nil && s.Core != nil {
		records = s.Core.ListSlashCommands(surface, query, opts)
	} else {
		records = turn.ListSlashCommands(surface, query, opts)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"surface": surface,
		"query":   query,
		"options": slashOptionsPayload{
			DuringRun:        opts.DuringRun,
			SideConversation: opts.SideConversation,
		},
		"records": records,
	})
}

func (s *Server) handleWorkspaceSnippet(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	q := r.URL.Query()
	rel := strings.TrimSpace(q.Get("path"))
	if rel == "" {
		http.Error(w, "path required", http.StatusBadRequest)
		return
	}
	_, full, resolveErr := s.resolveFilesPath(r.Context(), q.Get("session_id"), q.Get("project_id"), rel)
	if resolveErr != nil {
		if errors.Is(resolveErr, tool.ErrPathNotAllowed) {
			http.Error(w, "path is outside the workspace", http.StatusBadRequest)
			return
		}
		writeFilesRootError(w, resolveErr)
		return
	}
	raw, err := os.ReadFile(full)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	start, _ := strconv.Atoi(r.URL.Query().Get("start"))
	end, _ := strconv.Atoi(r.URL.Query().Get("end"))
	if start <= 0 {
		start = 1
	}
	if end <= 0 || end > len(lines) {
		end = minInt(len(lines), start+200)
	}
	if start > end {
		start = 1
	}
	sel := lines[start-1 : end]
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"path":    rel,
		"start":   start,
		"end":     end,
		"content": strings.Join(sel, "\n"),
	})
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func parseBoolQuery(r *http.Request, key string) bool {
	raw := strings.TrimSpace(strings.ToLower(r.URL.Query().Get(key)))
	switch raw {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// toolMetas is the tool table the active primary agent's runtime exposes, or
// nothing when there is no runtime to read it from.
func (s *Server) toolMetas() []event.ToolMeta {
	if s.Runner == nil || s.Env.Tools() == nil {
		return []event.ToolMeta{}
	}
	return s.Env.Tools().ToolMetas()
}

// toolMetaMatches is the tool table's search box: it reads the tool's own name
// and the description the model is given.
func toolMetaMatches(meta event.ToolMeta, q string) bool {
	needle := strings.ToLower(q)
	return strings.Contains(strings.ToLower(meta.Name), needle) ||
		strings.Contains(strings.ToLower(meta.Description), needle)
}

func (s *Server) handleToolsList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	metas := s.toolMetas()
	q := readListQuery(r)
	if !q.Paged {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(metas)
		return
	}
	// The category dropdown offers every category the runtime exposes, not
	// only the ones the current filters leave: a filter that could hide the
	// choice that undoes it would be a trap.
	categories := []string{}
	seen := map[string]bool{}
	for _, meta := range metas {
		category := strings.TrimSpace(meta.Category)
		if category == "" || seen[category] {
			continue
		}
		seen[category] = true
		categories = append(categories, category)
	}
	sort.Strings(categories)
	categoryFilter := strings.TrimSpace(r.URL.Query().Get("category"))
	typeFilter := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("type")))
	matched := make([]event.ToolMeta, 0, len(metas))
	for _, meta := range metas {
		if categoryFilter != "" && !strings.EqualFold(strings.TrimSpace(meta.Category), categoryFilter) {
			continue
		}
		switch typeFilter {
		case "readonly":
			if !meta.ReadOnly {
				continue
			}
		case "write":
			if meta.ReadOnly {
				continue
			}
		}
		if q.Q != "" && !toolMetaMatches(meta, q.Q) {
			continue
		}
		matched = append(matched, meta)
	}
	sort.SliceStable(matched, func(i, j int) bool {
		return strings.ToLower(matched[i].Name) < strings.ToLower(matched[j].Name)
	})
	page, servedPage := pageOf(matched, q)
	writeListPage(w, "tools", page, len(matched), servedPage, q, map[string]any{"categories": categories})
}

// permissionRuleRow is one rule as the permission pages list it.
type permissionRuleRow struct {
	Source      safety.PermissionSource   `json:"source"`
	Behavior    safety.PermissionBehavior `json:"behavior"`
	ToolName    string                    `json:"tool_name"`
	RuleContent string                    `json:"rule_content,omitempty"`
	// Rule is the rule exactly as stored. RuleContent is its display text,
	// which for a command prefix or a literal command is not a field of the
	// rule at all, so removing a listed rule sends this back, never the text.
	Rule safety.PermissionRuleValue `json:"rule"`
}

// permissionRuleRows flattens a snapshot's rules into listing rows, filtered
// by source and behavior (empty matches all) and in one stable order.
func permissionRuleRows(snap safety.Snapshot, srcFilter, behaviorFilter string) []permissionRuleRow {
	rules := make([]permissionRuleRow, 0, 64)
	for src, byBehavior := range snap.Rules {
		if srcFilter != "" && !strings.EqualFold(string(src), srcFilter) {
			continue
		}
		for behavior, list := range byBehavior {
			if behaviorFilter != "" && !strings.EqualFold(string(behavior), behaviorFilter) {
				continue
			}
			for _, it := range list {
				rules = append(rules, permissionRuleRow{
					Source:   src,
					Behavior: behavior,
					ToolName: it.ToolName,
					// A rule's text can live in any of three fields; the engine
					// owns which one names it, so a prefix or a literal command
					// is not shown as a bare tool name here.
					RuleContent: safety.RuleContentDisplay(it),
					Rule:        it,
				})
			}
		}
	}
	sort.SliceStable(rules, func(i, j int) bool {
		if rules[i].Source != rules[j].Source {
			return rules[i].Source < rules[j].Source
		}
		if rules[i].Behavior != rules[j].Behavior {
			return rules[i].Behavior < rules[j].Behavior
		}
		if !strings.EqualFold(rules[i].ToolName, rules[j].ToolName) {
			return strings.ToLower(rules[i].ToolName) < strings.ToLower(rules[j].ToolName)
		}
		return rules[i].RuleContent < rules[j].RuleContent
	})
	return rules
}

func (s *Server) handlePermissionRules(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	srcFilter := strings.TrimSpace(r.URL.Query().Get("source"))
	behaviorFilter := strings.TrimSpace(r.URL.Query().Get("behavior"))
	var snap safety.Snapshot
	if sid := strings.TrimSpace(r.URL.Query().Get("session_id")); sid != "" {
		runner := s.runnerFor(r.Context(), sid)
		if runner == nil {
			http.Error(w, "permissions unavailable", http.StatusServiceUnavailable)
			return
		}
		snap = runner.PermissionSnapshotForSession(sid)
	} else {
		scope, ok := s.agentPermissionScope()
		if !ok {
			http.Error(w, "permissions unavailable", http.StatusServiceUnavailable)
			return
		}
		snap = scope.rt.Snapshot(scope.cfg)
	}
	rules := permissionRuleRows(snap, srcFilter, behaviorFilter)
	q := readListQuery(r)
	if !q.Paged {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"mode":  snap.Mode,
			"rules": rules,
		})
		return
	}
	// The search box reads the tool the rule names and the rule's own text.
	needle := strings.ToLower(q.Q)
	matched := make([]permissionRuleRow, 0, len(rules))
	for _, rule := range rules {
		if q.Q != "" &&
			!strings.Contains(strings.ToLower(rule.ToolName), needle) &&
			!strings.Contains(strings.ToLower(rule.RuleContent), needle) {
			continue
		}
		matched = append(matched, rule)
	}
	page, servedPage := pageOf(matched, q)
	writeListPage(w, "rules", page, len(matched), servedPage, q, map[string]any{"mode": snap.Mode})
}

// fullAccessInForce is "this configuration runs with full access": the
// environment flag forced it, or the preset it derives is full access. The
// project-scoped permission endpoints have no conversation to ask, so the
// configuration is the whole answer — a conversation-scoped call goes through
// its runner instead, which knows the session's own preset.
func fullAccessInForce(cfg *config.Root) bool {
	return safety.RuntimeYOLOEnabled() || (cfg != nil && cfg.DangerFullAccessEnabled())
}

func (s *Server) handlePermissionEvaluate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		ToolName  string `json:"tool_name"`
		Input     string `json:"input"`
		SessionID string `json:"session_id"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
		http.Error(w, "json", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(body.ToolName) == "" {
		http.Error(w, "tool_name required", http.StatusBadRequest)
		return
	}
	var d safety.Decision
	if sid := strings.TrimSpace(body.SessionID); sid != "" {
		runner := s.runnerFor(r.Context(), sid)
		if runner == nil {
			http.Error(w, "permissions unavailable", http.StatusServiceUnavailable)
			return
		}
		d = runner.EvaluatePermissionForSession(sid, body.ToolName, body.Input)
	} else {
		scope, ok := s.agentPermissionScope()
		if !ok {
			http.Error(w, "permissions unavailable", http.StatusServiceUnavailable)
			return
		}
		d = scope.rt.Evaluate("", body.ToolName, body.Input, scope.cfg, fullAccessInForce(scope.cfg))
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(d)
}

func (s *Server) handlePermissionExplain(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	toolName := strings.TrimSpace(r.URL.Query().Get("tool_name"))
	input := strings.TrimSpace(r.URL.Query().Get("input"))
	sessionID := strings.TrimSpace(r.URL.Query().Get("session_id"))
	if toolName == "" {
		http.Error(w, "tool_name required", http.StatusBadRequest)
		return
	}
	var ex safety.ExplainResult
	if sessionID != "" {
		runner := s.runnerFor(r.Context(), sessionID)
		if runner == nil {
			http.Error(w, "permissions unavailable", http.StatusServiceUnavailable)
			return
		}
		ex = runner.ExplainPermissionForSession(sessionID, toolName, input)
	} else {
		scope, ok := s.agentPermissionScope()
		if !ok {
			http.Error(w, "permissions unavailable", http.StatusServiceUnavailable)
			return
		}
		ex = scope.rt.Explain("", toolName, input, scope.cfg, fullAccessInForce(scope.cfg))
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(ex)
}

// handlePermissionUpdate changes either one conversation's own permissions —
// in the runner that conversation runs on — or the active primary agent's
// local rules, which every live runner of the agent then holds too. A
// project's rules are the project space's to change
// (handleProjectPermissionUpdate); this endpoint is not bound to any project,
// least of all the one the gateway process was launched in.
func (s *Server) handlePermissionUpdate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	var u safety.PermissionUpdate
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&u); err != nil {
		http.Error(w, "json", http.StatusBadRequest)
		return
	}
	if u.Type == "" {
		http.Error(w, "type required", http.StatusBadRequest)
		return
	}
	if u.Destination == "" {
		u.Destination = safety.DestinationSession
	}
	// Refuse an update that would never take effect instead of reporting
	// success for a rule the store will drop.
	if refusal := safety.ExplainRefusedUpdate(u.Destination, u.Behavior); refusal != "" {
		http.Error(w, refusal, http.StatusBadRequest)
		return
	}
	switch u.Destination {
	case safety.DestinationSession:
		sid := strings.TrimSpace(u.SessionID)
		if sid == "" {
			http.Error(w, "session_id required for session destination", http.StatusBadRequest)
			return
		}
		// The rule lands in the permission store of the conversation it
		// names, so that conversation must be this agent's own: another
		// agent's is answered as missing and its store is never written.
		owned, err := s.sessionOwned(r.Context(), sid)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if !owned {
			http.NotFound(w, r)
			return
		}
		runner := s.runnerFor(r.Context(), sid)
		if runner == nil {
			http.Error(w, "permissions unavailable", http.StatusServiceUnavailable)
			return
		}
		runner.ApplyPermissionUpdate(u)
	case safety.DestinationLocalSettings:
		switch u.Type {
		case safety.UpdateAddRules, safety.UpdateReplaceRules, safety.UpdateRemoveRules:
		default:
			http.Error(w, "type must be addRules, replaceRules or removeRules", http.StatusBadRequest)
			return
		}
		scope, ok := s.agentPermissionScope()
		if !ok {
			http.Error(w, "permissions unavailable", http.StatusServiceUnavailable)
			return
		}
		scope.rt.ApplyUpdate(u, scope.cfg, scope.paths)
		for _, runner := range s.liveRunners() {
			runner.ApplyPermissionUpdate(u)
		}
	case safety.DestinationProjectSettings:
		http.Error(w, "project rules are changed in the project's own space", http.StatusBadRequest)
		return
	default:
		http.Error(w, "unsupported destination", http.StatusBadRequest)
		return
	}
	if s.Env != nil {
		s.Env.RefreshSandboxRuntime()
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
}

// permissionScope is a permission runtime loaded from exactly the files one
// scope's sessions read: the active primary agent's local settings, plus a
// project's own settings when the scope is a project.
type permissionScope struct {
	paths safety.Paths
	cfg   *config.Root
	rt    *safety.Runtime
}

func (s *Server) loadPermissionScope(projectRoot, projectType string) (permissionScope, bool) {
	cfg := s.liveCfg() // liveCfg: runtime snapshot (plan 217) — must not be persistedConfig
	if cfg == nil {
		return permissionScope{}, false
	}
	paths := safety.Paths{
		Home: strings.TrimSpace(s.Home), WorkspaceRoot: s.activeWorkspaceRoot(), ProjectRoot: projectRoot,
		// The caller's row decides: a batch project's rules file is readable
		// with no trust record (owner 2026-11-25).
		ProjectTrusted: state.NormalizeProjectType(projectType) == state.ProjectTypeBatch,
	}
	rt := safety.NewRuntime()
	rt.LoadFromDisk(cfg, paths)
	return permissionScope{paths: paths, cfg: cfg, rt: rt}, true
}

// agentPermissionScope is the active primary agent's own permission state:
// its local rules and the configuration, with no project in it. An
// agent-level answer never comes from the runner of whichever project the
// gateway process happened to be launched in.
func (s *Server) agentPermissionScope() (permissionScope, bool) {
	return s.loadPermissionScope("", "")
}

// liveRunners is every runner the agent's conversations run on: the gateway's
// own and each project runner in the pool.
func (s *Server) liveRunners() []*run.Runner {
	var runners []*run.Runner
	if s.Runner != nil {
		runners = append(runners, s.Runner)
	}
	if s.Env != nil {
		if pool := s.Env.RunnerPool(); pool != nil {
			runners = append(runners, pool.Runners()...)
		}
	}
	return runners
}

func (s *Server) handleFiles(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	if s.Files == nil {
		http.Error(w, "files disabled", http.StatusServiceUnavailable)
		return
	}
	maxBytes := s.Files.Cfg.MaxUploadBytes
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	if err := r.ParseMultipartForm(maxBytes); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	// A file belongs to one of this agent's conversations: the row references
	// the session, and every read of it is filtered by the session's tenant.
	sessionID := strings.TrimSpace(r.FormValue("session_id"))
	if sessionID == "" {
		http.Error(w, "session_id is required to upload a file", http.StatusBadRequest)
		return
	}
	owned, ownershipErr := s.sessionOwned(r.Context(), sessionID)
	if ownershipErr != nil {
		http.Error(w, ownershipErr.Error(), http.StatusInternalServerError)
		return
	}
	if !owned {
		http.NotFound(w, r)
		return
	}
	fh, _, err := r.FormFile("file")
	if err != nil {
		http.Error(w, "file required", http.StatusBadRequest)
		return
	}
	defer fh.Close()
	filename := "upload.bin"
	if mf := r.MultipartForm; mf != nil && mf.File != nil {
		if arr := mf.File["file"]; len(arr) > 0 && arr[0] != nil && strings.TrimSpace(arr[0].Filename) != "" {
			filename = arr[0].Filename
		}
	}
	mediaType := ""
	if mf := r.MultipartForm; mf != nil && mf.File != nil {
		if arr := mf.File["file"]; len(arr) > 0 && arr[0] != nil {
			mediaType = strings.TrimSpace(arr[0].Header.Get("Content-Type"))
		}
	}
	rec, err := s.createUpload(r.Context(), sessionID, r.FormValue("dir"), filename, fh, mediaType)
	if err != nil {
		writeUploadError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(map[string]any{"file_id": rec.ID})
}

// createUpload saves one upload for a session. On the local backend the file is
// written into the directory dir named under the session's project root (an
// empty dir is the root itself, which must exist — the new-folder endpoint is
// what makes a directory, so an upload never creates one implicitly) and the
// project remembers dir as its last attach directory. The S3 backend has no
// project path: it ignores dir and keeps its workspace-backed behaviour.
func (s *Server) createUpload(ctx context.Context, sessionID, dir, filename string, body io.Reader, mediaType string) (*state.File, error) {
	if s.Files == nil {
		return nil, fmt.Errorf("files disabled")
	}
	if s.Files.Cfg.DefaultStorageBackend == state.StorageBackendS3 {
		return s.Files.CreateFromReader(ctx, sessionID, filename, body, 0, mediaType)
	}
	store := s.projectStore()
	if store == nil {
		return nil, errProjectRequired
	}
	project, ok, err := store.ProjectForSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if !ok {
		// A conversation with no project — a primary-agent workshop task —
		// has nowhere in a project to save an attachment to.
		return nil, errProjectRequired
	}
	root, err := existingFilesRoot(project.Root)
	if err != nil {
		return nil, err
	}
	rel, abs, err := projectDir(root, dir)
	if err != nil {
		return nil, err
	}
	if st, statErr := os.Stat(abs); statErr != nil || !st.IsDir() {
		return nil, errUploadDirMissing
	}
	rec, err := s.Files.CreateInProject(ctx, sessionID, root, rel, filename, body, 0, mediaType)
	if err != nil {
		return nil, err
	}
	// The dialog reopens here. A failure to remember is not worth failing the
	// upload over: the file is already saved.
	_ = store.SetLastAttachDir(ctx, project.ID, rel)
	return rec, nil
}

// writeUploadError maps an upload's failure onto a status: a conversation with
// no project is the session-create refusal, a directory outside the project or
// missing is a 400, and anything else keeps the 400 the endpoint has always
// answered a bad upload with.
func writeUploadError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errProjectRequired):
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": "project_required"})
	case errors.Is(err, errUploadDirOutside), errors.Is(err, errUploadDirMissing):
		http.Error(w, err.Error(), http.StatusBadRequest)
	default:
		http.Error(w, err.Error(), http.StatusBadRequest)
	}
}

func (s *Server) handleFileOne(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	if s.Files == nil {
		http.Error(w, "files disabled", http.StatusServiceUnavailable)
		return
	}
	id := ParamsFromContext(r.Context()).ByName("id")
	if strings.TrimSpace(id) == "" {
		http.NotFound(w, r)
		return
	}
	f, err := s.Files.Get(r.Context(), s.Sessions.AgentID(), id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(f)
}

func (s *Server) handleFileDownload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	if s.Files == nil {
		http.Error(w, "files disabled", http.StatusServiceUnavailable)
		return
	}
	id := ParamsFromContext(r.Context()).ByName("id")
	f, err := s.Files.Get(r.Context(), s.Sessions.AgentID(), id)
	if err != nil || f == nil {
		http.NotFound(w, r)
		return
	}
	p, ok := s.Files.OriginalPath(r.Context(), f)
	if ok && attachmentWantsInline(r) {
		// A page drawing the file in place asks for it; the file is shown only
		// when it is a kind a browser can draw safely, a download otherwise.
		if file, openErr := os.Open(p); openErr == nil {
			defer file.Close()
			serveAttachmentFile(w, r, file, f.OriginalName, true)
			return
		}
	}
	if !ok {
		if strings.EqualFold(f.StorageBackend, string(state.StorageBackendS3)) && strings.TrimSpace(f.StorageKey) != "" {
			rc, ct, _, _, err := s.Files.GetOriginalObject(r.Context(), f.StorageBucket, f.StorageKey)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
			defer rc.Close()
			w.Header().Set("Content-Type", ct)
			w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", f.OriginalName))
			_, _ = io.Copy(w, rc)
			return
		}
		http.Error(w, "download not available for this storage backend", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", f.MediaType)
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", f.OriginalName))
	http.ServeFile(w, r, p)
}

func (s *Server) handleFileParse(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	if s.Files == nil {
		http.Error(w, "files disabled", http.StatusServiceUnavailable)
		return
	}
	id := ParamsFromContext(r.Context()).ByName("id")
	agentID := s.Sessions.AgentID()
	f, err := s.Files.Get(r.Context(), agentID, id)
	if err != nil || f == nil {
		http.NotFound(w, r)
		return
	}
	txt, parser, err := s.Files.EnsureParsedText(r.Context(), agentID, id)
	if err != nil {
		_ = s.Files.UpdateParseFailed(r.Context(), id, err.Error())
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "parser": parser, "text_bytes": len(txt)})
}

func (s *Server) handleFileText(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	if s.Files == nil {
		http.Error(w, "files disabled", http.StatusServiceUnavailable)
		return
	}
	id := ParamsFromContext(r.Context()).ByName("id")
	f, err := s.Files.Get(r.Context(), s.Sessions.AgentID(), id)
	if err != nil || f == nil {
		http.NotFound(w, r)
		return
	}
	p, ok := s.Files.ParsedTextLocalPath(f)
	if !ok {
		http.Error(w, "text not ready", http.StatusNotFound)
		return
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		http.Error(w, "text not found", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write(raw)
}

// createSessionResult is what both session-create endpoints answer with: the
// new conversation's id and title, plus — when it was opened into a project —
// the project row and whether opening it also created the project.
type createSessionResult struct {
	ID      string         `json:"id"`
	Title   string         `json:"title"`
	Project map[string]any `json:"project,omitempty"`
	Created bool           `json:"created,omitempty"`
}

// errSessionsDisabled reports a create request reaching a server with neither
// a turn service nor a session store wired.
var errSessionsDisabled = errors.New("sessions disabled")

// createSessionWithBirth opens a conversation born into one project: its
// directory is the project root and its project binding is fixed at birth, so
// the memory pipeline and the runner pool agree about where it runs from its
// first turn. It is the single path both create endpoints take, project space
// and new-chat page alike, so a session's identity never depends on which
// route opened it.
func (s *Server) createSessionWithBirth(ctx context.Context, title string, p state.Project, source string) (createSessionResult, error) {
	birth := state.SessionBirth{
		Cwd:       p.Root,
		GitBranch: memory.GitBranch(p.Root),
		ProjectID: p.ID,
		Source:    source,
	}
	var res createSessionResult
	switch {
	case s.Core != nil:
		out, err := s.Core.CreateSessionAt(ctx, title, birth)
		if err != nil {
			return res, err
		}
		res.ID, res.Title = out.ID, out.Title
	case s.Sessions != nil:
		id := state.NewID("web")
		stored := title
		if stored == "" {
			stored = id
		}
		if err := s.Sessions.EnsureAt(ctx, id, stored, birth); err != nil {
			return res, err
		}
		res.ID, res.Title = id, title
	default:
		return res, errSessionsDisabled
	}
	if err := s.bindSessionToProject(ctx, res.ID, p); err != nil {
		return res, err
	}
	return res, nil
}

func (s *Server) handleChatSessionCreate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Title     string `json:"title"`
		Source    string `json:"source"`
		ProjectID string `json:"project_id"`
		Folder    string `json:"folder"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body)
	// The session-purpose whitelist stays here, at the API edge; the store
	// writes whatever it is handed.
	source := strings.TrimSpace(body.Source)
	switch source {
	case state.SessionSourceConversation, state.SessionSourceWorkshop:
	default:
		http.Error(w, "source must be empty or workshop", http.StatusBadRequest)
		return
	}

	// The conversation must belong to a project: one named by id, or one for a
	// folder the caller chose (created from the folder when none exists). A
	// primary-agent-level skill-workshop task is the one exception.
	projectID := strings.TrimSpace(body.ProjectID)
	folder := strings.TrimSpace(body.Folder)
	var project state.Project
	var created bool
	haveProject := false
	switch {
	case projectID != "" && folder != "":
		http.Error(w, "project_id and folder are mutually exclusive", http.StatusBadRequest)
		return
	case projectID != "":
		store := s.projectStore()
		if store == nil {
			http.Error(w, "projects unavailable", http.StatusServiceUnavailable)
			return
		}
		p, err := store.Get(r.Context(), projectID)
		if err != nil {
			http.Error(w, "project not found", http.StatusNotFound)
			return
		}
		if !hostDirExists(p.Root) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "session_directory_missing"})
			return
		}
		project, haveProject = p, true
	case folder != "":
		store := s.projectStore()
		if store == nil {
			http.Error(w, "projects unavailable", http.StatusServiceUnavailable)
			return
		}
		root, err := state.ValidateProjectRoot(s.Home, folder)
		if err != nil {
			if errors.Is(err, state.ErrProjectRootMissing) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusConflict)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": "session_directory_missing"})
				return
			}
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		p, wasCreated, err := store.FindOrCreateByRoot(r.Context(), root, state.CreateProjectInput{})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		project, created, haveProject = p, wasCreated, true
	default:
		if source != state.SessionSourceWorkshop {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "project_required"})
			return
		}
	}

	if haveProject {
		if project.ProjectType == state.ProjectTypeBatch {
			// A batch project's conversations are task executions, and only
			// the project-sessions endpoint creates those: it makes the task
			// and the execution the conversation belongs to. A conversation
			// opened here would be one with no task to run.
			writeJSONStatus(w, http.StatusConflict, map[string]any{"error": "batch_project_uses_tasks"})
			return
		}
		res, err := s.createSessionWithBirth(r.Context(), body.Title, project, source)
		if err != nil {
			if errors.Is(err, errSessionsDisabled) {
				http.Error(w, "sessions disabled", http.StatusServiceUnavailable)
				return
			}
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		res.Project = s.projectRow(project)
		res.Created = created
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(res)
		return
	}

	// No project: the primary-agent-level skill-workshop task, whose session
	// carries no directory of its own.
	if s.Core != nil {
		res, err := s.Core.CreateSession(r.Context(), body.Title)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if source != "" {
			if s.Sessions == nil {
				http.Error(w, "session source unavailable", http.StatusServiceUnavailable)
				return
			}
			if err := s.Sessions.SetSessionSource(r.Context(), res.ID, source); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(res)
		return
	}
	if s.Sessions == nil {
		http.Error(w, "sessions disabled", http.StatusServiceUnavailable)
		return
	}
	res, err := turn.New(turn.WithSessionStore(s.Sessions)).CreateSession(r.Context(), body.Title)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if source != "" {
		if err := s.Sessions.SetSessionSource(r.Context(), res.ID, source); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(res)
}

func (s *Server) handleChatSessionTitle(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	sid := strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id"))
	if sid == "" {
		http.NotFound(w, r)
		return
	}
	var body struct {
		Title string `json:"title"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
		http.Error(w, "json", http.StatusBadRequest)
		return
	}
	if s.Core != nil {
		if err := s.Core.RenameSession(r.Context(), sid, body.Title); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	} else if s.Sessions != nil {
		if err := turn.New(turn.WithSessionStore(s.Sessions)).RenameSession(r.Context(), sid, body.Title); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	} else {
		http.Error(w, "sessions disabled", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "id": sid, "title": strings.TrimSpace(body.Title)})
}

// handleChatSessions serves the two chat session lists the web reads. The
// drawer's (an empty source) is every conversation the agent may reopen —
// ordinary conversations across every project plus the primary agent's
// project-less skill-workshop tasks, with the project-less ordinary rows of
// pre-project versions left out — searched and paged on the server the way
// every list endpoint is. The workshop page's list (source=workshop) stays
// the primary agent's own tasks, served exactly as it always was: whole,
// unpaged, unsearched.
func (s *Server) handleChatSessions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	// The session-purpose whitelist stays here, at the API edge, the same
	// one the create endpoint applies.
	source := strings.TrimSpace(r.URL.Query().Get("source"))
	switch source {
	case state.SessionSourceConversation, state.SessionSourceWorkshop:
	default:
		http.Error(w, "source must be empty or workshop", http.StatusBadRequest)
		return
	}
	if s.Sessions == nil || s.Sessions.DB() == nil {
		_ = json.NewEncoder(w).Encode(map[string]any{"records": []any{}})
		return
	}
	if source == state.SessionSourceWorkshop {
		summaries, err := s.Sessions.ListSessionsOfSource(r.Context(), source, 200)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		// The workshop list's answer keeps the shape it always had; its rows
		// are project-less by definition, so they carry no project name.
		type workshopRow struct {
			ID         string `json:"id"`
			Title      string `json:"title"`
			CreateTime string `json:"create_time"`
			UpdateTime string `json:"update_time"`
			Source     string `json:"source,omitempty"`
		}
		out := make([]workshopRow, 0, len(summaries))
		for _, sum := range summaries {
			t := time.Unix(sum.UpdatedAt, 0).UTC().Format(time.RFC3339)
			out = append(out, workshopRow{ID: sum.ID, Title: sessionDisplayTitle(sum), CreateTime: t, UpdateTime: t, Source: sum.Source})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"records": out})
		return
	}
	// The drawer's list: paged only when the request carries "page", the
	// list contract every table endpoint follows; without it the answer
	// keeps the shape it always gave, one window of the newest 100 rows.
	q := readListQuery(r)
	limit, page := 100, 1
	if q.Paged {
		limit, page = q.PageSize, q.Page
	}
	// project_id narrows the drawer to one project's conversations; the
	// filter is the server's, so the count and the pages follow it.
	projectID := strings.TrimSpace(r.URL.Query().Get("project_id"))
	summaries, total, err := s.Sessions.ListConversationsPage(r.Context(), q.Q, projectID, limit, (page-1)*limit)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	names, err := s.projectNamesFor(r.Context(), summaries)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	type row struct {
		ID          string `json:"id"`
		Title       string `json:"title"`
		CreateTime  string `json:"create_time"`
		UpdateTime  string `json:"update_time"`
		Source      string `json:"source,omitempty"`
		ProjectName string `json:"project_name"`
	}
	out := make([]row, 0, len(summaries))
	for _, sum := range summaries {
		t := time.Unix(sum.UpdatedAt, 0).UTC().Format(time.RFC3339)
		out = append(out, row{ID: sum.ID, Title: sessionDisplayTitle(sum), CreateTime: t, UpdateTime: t, Source: sum.Source, ProjectName: names[sum.ProjectID]})
	}
	if !q.Paged {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"records": out})
		return
	}
	// The store read the last page when the request asked past it; the answer
	// names the page it actually served.
	servedPage := min(q.Page, max((total+q.PageSize-1)/q.PageSize, 1))
	writeListPage(w, "records", out, total, servedPage, q, nil)
}

// projectNamesFor names the projects one page of drawer rows belongs to, one
// lookup per distinct project on the page (at most the page size). The
// project store draws the agent boundary the session store does, so a row
// the agent cannot name — another tenant's project — shows no project line.
func (s *Server) projectNamesFor(ctx context.Context, summaries []state.SessionSummary) (map[string]string, error) {
	names := make(map[string]string, len(summaries))
	store := s.projectStore()
	if store == nil {
		return names, nil
	}
	for _, sum := range summaries {
		if sum.ProjectID == "" {
			continue
		}
		if _, seen := names[sum.ProjectID]; seen {
			continue
		}
		p, err := store.Get(ctx, sum.ProjectID)
		if errors.Is(err, state.ErrProjectNotFound) {
			names[sum.ProjectID] = ""
			continue
		}
		if err != nil {
			return nil, err
		}
		names[sum.ProjectID] = p.Name
	}
	return names, nil
}

// handleChatSession names one conversation for the page that has it open:
// its title and the project it belongs to. The page reads this rather than
// looking itself up in the drawer's list — a drawer row carries only id,
// title, times and project name, and a scheduled task's fire, for one, is
// never in it.
func (s *Server) handleChatSession(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	sid := strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id"))
	if sid == "" {
		http.NotFound(w, r)
		return
	}
	owned, err := s.sessionOwned(r.Context(), sid)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if !owned {
		http.NotFound(w, r)
		return
	}
	title, err := s.Sessions.SessionTitle(r.Context(), sid)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// The lookup is the agent's project store, so another tenant's session
	// reads as belonging to no project.
	var project map[string]any
	projectType := state.ProjectTypeCoding
	if store := s.projectStore(); store != nil {
		t, err := store.SessionProjectType(r.Context(), sid)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		projectType = t
		p, ok, err := store.ProjectForSession(r.Context(), sid)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if ok {
			// Root and missing say whether the conversation can still run: a
			// directory that is gone leaves the page its read-only notice.
			// project_type is the project's current kind — different from the
			// session's frozen one when the project was edited afterwards, so
			// the page can say "the project changed type; this conversation
			// keeps the one it was born with".
			project = map[string]any{"id": p.ID, "name": p.Name, "root": p.Root, "missing": !hostDirExists(p.Root), "last_attach_dir": p.LastAttachDir, "project_type": state.NormalizeProjectType(p.ProjectType)}
		}
	}
	writeJSON(w, map[string]any{"id": sid, "title": title, "project_type": projectType, "project": project})
}

// sessionModelOption is one model this conversation's primary agent is
// configured with, as the session's model chip offers it: the configured row's
// id and endpoint, plus the reasoning levels and the input modalities the
// shared catalog reports for it. The id is what tells twin rows of one
// provider/model apart; the endpoint is what a picker has to show to tell them
// apart.
type sessionModelOption struct {
	ID       string `json:"id"`
	Provider string `json:"provider"`
	// ProviderName is the provider a person reads this row by: the service's
	// name, or — for a custom row that names the provider whose data
	// describes its model — that provider's. Provider stays the wire id a
	// pick stores (owner 2026-12-14).
	ProviderName string `json:"provider_name,omitempty"`
	Model        string `json:"model"`
	// ModelName is the vendor listing's readable name for Model, the wire id
	// when the listing named none — the name-only half of Label, mirroring
	// provider/provider_name. Identity and writes keep Model.
	ModelName string   `json:"model_name"`
	Label     string   `json:"label"`
	BaseURL   string   `json:"base_url,omitempty"`
	APIPath   string   `json:"api_path,omitempty"`
	Efforts   []string `json:"efforts"`
	// DefaultEffort is the effort a switch to this row pins when the request
	// names none: the row's configured effort ("" when it configures none).
	DefaultEffort string `json:"default_effort"`
	// The four input modalities a picker marks, read from the catalog entry
	// with the row's own switches laid over it (turn.ModelChoices): images
	// keep their older answer here, the record's, when a listing gave one.
	SupportsImages bool `json:"supports_images"`
	SupportsPDF    bool `json:"supports_pdf"`
	SupportsVideo  bool `json:"supports_video"`
	SupportsAudio  bool `json:"supports_audio"`
}

// sessionModelEfforts names the reasoning levels one model offers: the
// levels the shared model catalog — the same listing /api/models serves —
// reported for it when it reported any, else the levels the configured
// choice itself carries (turn.ModelReasoningEfforts, which reads both the
// catalog and this repository's OpenCode tables), and none at all for a model
// with nothing to pick. The catalog is the single source: no list is invented
// here. Whichever source answers, the list comes back in the one order every
// picker draws, so the web's menu, /model and the exit gate cannot list the same
// model differently (plan 318 F5).
func sessionModelEfforts(records []turn.ModelRecord, fallback []string, provider, model string) []string {
	model = strings.TrimSpace(model)
	for _, rec := range records {
		if strings.EqualFold(strings.TrimSpace(rec.Provider), strings.TrimSpace(provider)) && strings.TrimSpace(rec.APIModel) == model {
			out := make([]string, 0, len(rec.ReasoningEfforts))
			for _, effort := range rec.ReasoningEfforts {
				if effort = strings.TrimSpace(effort); effort != "" {
					out = append(out, effort)
				}
			}
			if len(out) > 0 {
				return turn.OrderedEfforts(out)
			}
		}
	}
	return turn.OrderedEfforts(fallback)
}

// sessionModelSupportsImages reports whether one configured option accepts
// image input: the shared catalog listing's record for it when there is one
// (models.json, or the ChatGPT account's input modalities), else the
// configured choice's own catalog entry.
func sessionModelSupportsImages(records []turn.ModelRecord, choice turn.ModelChoice) bool {
	model := strings.TrimSpace(choice.Model)
	for _, rec := range records {
		if strings.EqualFold(strings.TrimSpace(rec.Provider), strings.TrimSpace(choice.Provider)) && strings.TrimSpace(rec.APIModel) == model {
			return rec.Modalities.Supports(llm.ModalityImage)
		}
	}
	return choice.SupportsImages
}

// sessionModelOptions lists the models this conversation's agent is configured
// with — the same list /model offers — each carrying its reasoning levels.
func (s *Server) sessionModelOptions(r *http.Request, cfg *config.Root, agentName string) []sessionModelOption {
	var records []turn.ModelRecord
	if s != nil && s.Core != nil {
		records = s.Core.ListModelCatalog(turn.ModelCatalogQuery{})
	}
	choices := turn.ModelChoices(cfg, agentName)
	options := make([]sessionModelOption, 0, len(choices))
	for _, choice := range choices {
		providerName, _ := llmRowProviderName(r, choice.Provider, choice.CatalogProvider)
		options = append(options, sessionModelOption{
			ID:             choice.ID,
			Provider:       choice.Provider,
			ProviderName:   providerName,
			Model:          choice.Model,
			ModelName:      choice.ModelName,
			Label:          choice.Label,
			BaseURL:        choice.BaseURL,
			APIPath:        choice.APIPath,
			Efforts:        sessionModelEfforts(records, choice.ReasoningEfforts, choice.Provider, choice.Model),
			DefaultEffort:  choice.ConfiguredEffort,
			SupportsImages: sessionModelSupportsImages(records, choice),
			SupportsPDF:    choice.SupportsPDF,
			SupportsVideo:  choice.SupportsVideo,
			SupportsAudio:  choice.SupportsAudio,
		})
	}
	return options
}

// handleChatSessionModelGet serves one conversation's effective model choice
// and the options it may be switched to. The marker is the same resolution
// /model draws (stored row validated against the session's runner, falling
// back to the runner's published selection), so both surfaces agree about
// which model a conversation runs on.
func (s *Server) handleChatSessionModelGet(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	sid := strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id"))
	if sid == "" {
		http.NotFound(w, r)
		return
	}
	runner := s.runnerFor(r.Context(), sid)
	if runner == nil {
		http.Error(w, "no runner is bound to this session", http.StatusServiceUnavailable)
		return
	}
	cfg := s.liveCfg() // liveCfg: runtime snapshot (plan 217) — must not be persistedConfig
	if cfg == nil {
		http.Error(w, "no configuration is bound", http.StatusServiceUnavailable)
		return
	}
	agentName := "main"
	if name := strings.TrimSpace(runner.AgentName); name != "" {
		agentName = name
	}
	sel := s.sessionModelSelection(runner, sid)
	writeJSON(w, map[string]any{
		"model_id": sel.ModelID,
		"provider": sel.Provider,
		"model":    sel.Model,
		"effort":   sel.Effort,
		"options":  s.sessionModelOptions(r, cfg, agentName),
	})
}

// handleChatModelDefault answers the model read for a conversation that has
// not been opened yet: the agent's published selection and the options it may
// be switched to, in the shape handleChatSessionModelGet answers. Nothing is
// written — the page holds the choice until its first message opens the
// session, and then writes it as that session's own.
func (s *Server) handleChatModelDefault(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	runner := s.runnerFor(r.Context(), "")
	if runner == nil {
		http.Error(w, "no runner is bound", http.StatusServiceUnavailable)
		return
	}
	cfg := s.liveCfg() // liveCfg: runtime snapshot (plan 217) — must not be persistedConfig
	if cfg == nil {
		http.Error(w, "no configuration is bound", http.StatusServiceUnavailable)
		return
	}
	agentName := "main"
	if name := strings.TrimSpace(runner.AgentName); name != "" {
		agentName = name
	}
	// The reading every fresh conversation follows (owner 2026-10-23): the
	// agent's most recently used model — the newest session row — with the
	// runner's published selection as the fallback when no row resolves (a
	// fresh install, or a newest row the config no longer offers).
	sel := run.NewSessionModel(runner, runnerSessionStore(runner))
	if !sel.Set {
		sel = run.PrimaryModelSelection(runner)
	}
	writeJSON(w, map[string]any{
		"model_id": sel.ModelID,
		"provider": sel.Provider,
		"model":    sel.Model,
		"effort":   sel.Effort,
		"options":  s.sessionModelOptions(r, cfg, agentName),
	})
}

// runnerSessionStore is the runner's session store, nil when this server was
// assembled without one.
func runnerSessionStore(runner *run.Runner) *state.SessionStore {
	if runner == nil || runner.Deps == nil {
		return nil
	}
	return runner.Deps.SessionStore
}

// handleChatSessionModelPut records this conversation's own model choice,
// session-scoped: the runner's published default stays untouched and the
// session's next turn resolves the row into its run context, so a mid-run
// change lands on the next turn exactly as /model's does. A pair or an effort
// the agent's options do not offer is refused here, before anything is
// written. An empty effort is the explicit "model default" choice — the row
// pins no level and the provider applies its own. An omitted effort derives
// and pins the row's configured effort, which is what a model switch means.
func (s *Server) handleChatSessionModelPut(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	sid := strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id"))
	if sid == "" {
		http.NotFound(w, r)
		return
	}
	var body struct {
		ModelID  string  `json:"model_id"`
		Provider string  `json:"provider"`
		Model    string  `json:"model"`
		Effort   *string `json:"effort"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	runner := s.runnerFor(r.Context(), sid)
	if runner == nil {
		http.Error(w, "no runner is bound to this session", http.StatusServiceUnavailable)
		return
	}
	cfg := s.liveCfg() // liveCfg: runtime snapshot (plan 217) — must not be persistedConfig
	if cfg == nil {
		http.Error(w, "no configuration is bound", http.StatusServiceUnavailable)
		return
	}
	agentName := "main"
	if name := strings.TrimSpace(runner.AgentName); name != "" {
		agentName = name
	}
	provider := strings.TrimSpace(body.Provider)
	model := strings.TrimSpace(body.Model)
	options := s.sessionModelOptions(r, cfg, agentName)
	var chosen turn.ModelChoice
	// chosenEfforts is the level list of the row this request addresses, never of
	// a twin that happens to name the same provider and model: two rows of one
	// pair are two endpoints with their own capabilities, so validating against
	// the first one's levels validated against the wrong row (plan 318 F6).
	var chosenEfforts []string
	if modelID := strings.TrimSpace(body.ModelID); modelID != "" {
		// The id is the row the user picked: a row that is not offered cannot
		// be reached, and a twin of the same pair is a different row.
		for _, option := range options {
			if option.ID == modelID {
				chosen = turn.ModelChoice{ID: option.ID, Label: option.Label, Provider: option.Provider, Model: option.Model}
				chosenEfforts = option.Efforts
				break
			}
		}
	} else {
		// A client that sends only the pair: one option answers, several mean
		// the pair alone cannot name the row, so nothing is written.
		matches := 0
		for _, option := range options {
			if !strings.EqualFold(option.Provider, provider) || !strings.EqualFold(option.Model, model) {
				continue
			}
			matches++
			if matches == 1 {
				chosen = turn.ModelChoice{ID: option.ID, Label: option.Label, Provider: option.Provider, Model: option.Model}
				chosenEfforts = option.Efforts
			}
		}
		if matches > 1 {
			http.Error(w, "several models match this provider and model; send model_id", http.StatusBadRequest)
			return
		}
	}
	if chosen.Model == "" {
		http.Error(w, "model is not offered for this agent", http.StatusBadRequest)
		return
	}
	// A request that names no effort is a model switch: the runner derives
	// the row's configured effort once and pins it, exactly as /model does.
	// One that names an effort — including "" — pins that value.
	var effort *string
	if body.Effort != nil {
		pinned := strings.TrimSpace(*body.Effort)
		if pinned != "" && !slices.Contains(chosenEfforts, pinned) {
			http.Error(w, "reasoning effort is not offered for this model", http.StatusBadRequest)
			return
		}
		effort = &pinned
	}
	if err := s.SelectModel(r.Context(), sid, chosen, effort); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	sel := s.sessionModelSelection(runner, sid)
	writeJSON(w, map[string]any{
		"model_id": sel.ModelID,
		"provider": sel.Provider,
		"model":    sel.Model,
		"effort":   sel.Effort,
	})
}

// sessionDisplayTitle is the title a web list shows. An unnamed session is
// stored titled with its own id; that is not a name, so it reads as none and
// the client draws its own placeholder, the way the store's SessionTitle does.
func sessionDisplayTitle(sum state.SessionSummary) string {
	return sessionTitleOrEmpty(sum.ID, sum.Title)
}

// sessionTitleOrEmpty is the rule sessionDisplayTitle applies, for the lists
// whose rows are not a SessionSummary.
func sessionTitleOrEmpty(id, title string) string {
	if title := strings.TrimSpace(title); title != strings.TrimSpace(id) {
		return title
	}
	return ""
}

func (s *Server) handleChatMessages(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	if s.Core == nil && s.Sessions == nil {
		_ = json.NewEncoder(w).Encode([]any{})
		return
	}
	sid := ParamsFromContext(r.Context()).ByName("id")
	if strings.TrimSpace(sid) == "" {
		http.NotFound(w, r)
		return
	}
	limit := 0
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if n, parseErr := strconv.Atoi(raw); parseErr == nil && n >= 0 {
			limit = n
		}
	}
	before := int64(0)
	if raw := strings.TrimSpace(r.URL.Query().Get("before")); raw != "" {
		if v, parseErr := strconv.ParseInt(raw, 10, 64); parseErr == nil && v > 0 {
			before = v
		}
	}
	// The paging contract (plan 173): no parameters is the whole
	// conversation — the subagent worker view and any external consumer rely
	// on it — while a limit or a before cursor asks for one page, 200 rows
	// by default and 1000 at most: the newest visible rows strictly below
	// the cursor. The cursor is a row id, so a session still being written
	// cannot shift what the next page returns. hasMore rides along with the
	// page but stays on the server: the response remains the plain array the
	// contract froze, and the client reads exhaustion off the page's own
	// length. A limit on the store-less Core fallback keeps its old meaning
	// below — the last N projected rows — because that store has no keyset.
	paged := s.Sessions != nil && (before > 0 || limit > 0)
	if paged {
		if limit <= 0 {
			limit = 200
		}
		if limit > 1000 {
			limit = 1000
		}
	} else if limit > 5000 {
		limit = 5000
	}
	var (
		turns []state.Message
		err   error
	)
	// Work activity is stored structurally in the transcript (assistant tool
	// call + tool result), so load enough preceding context before applying the
	// response limit. Otherwise a limit boundary that starts at the final
	// assistant row would lose its Worked-for eligibility.
	const historyLimit = 5000
	if paged {
		turns, _, err = s.Sessions.ListMessagesBefore(r.Context(), sid, before, limit)
	} else if s.Sessions != nil {
		turns, err = s.Sessions.ListAllMessages(r.Context(), sid, 0)
	} else if s.Core != nil {
		turns, err = s.Core.ListSessionMessages(r.Context(), sid, historyLimit)
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// Each finished compaction is a row of its own, at the position the live
	// conversation drew it — the rule the terminal's replay uses too.
	var compactionEvents []event.RunEvent
	if s.RunRT != nil {
		events, cerr := s.sessionCompactionEvents(r.Context(), sid)
		if cerr != nil {
			http.Error(w, cerr.Error(), http.StatusInternalServerError)
			return
		}
		compactionEvents = events
	}
	// A goal's lines, at the positions the terminal's replay draws them.
	var goalEvents []event.RunEvent
	if s.RunRT != nil {
		events, gerr := s.sessionEventsOfTypes(r.Context(), sid, event.RunEventGoalStarted, event.RunEventGoalRoundStarted, event.RunEventGoalCompleted)
		if gerr != nil {
			http.Error(w, gerr.Error(), http.StatusInternalServerError)
			return
		}
		goalEvents = events
	}
	type msg struct {
		ID             string              `json:"id,omitempty"`
		RowID          int64               `json:"row_id,omitempty"`
		Role           string              `json:"role"`
		Content        string              `json:"content"`
		MemoryCitation *llm.MemoryCitation `json:"memory_citation,omitempty"`
		RunStartedAt   string              `json:"run_started_at,omitempty"`
		RunFinishedAt  string              `json:"run_finished_at,omitempty"`
		WorkedMs       int64               `json:"worked_duration_ms,omitempty"`
		// The run's first-token wait, on its "worked" row (plan 015). Absent
		// for a run that never measured it.
		FirstTokenMs int64              `json:"first_token_ms,omitempty"`
		PlanDone     int                `json:"plan_done,omitempty"`
		PlanTotal    int                `json:"plan_total,omitempty"`
		Compaction   *chatCompactionRow `json:"compaction,omitempty"`
		Goal         *chatGoalRow       `json:"goal,omitempty"`
		PartsJSON    string             `json:"parts_json,omitempty"`
		ToolStepID   string             `json:"tool_step_id,omitempty"`
		ToolMetaJSON string             `json:"tool_meta_json,omitempty"`
		CreatedAt    int64              `json:"created_at,omitempty"`
		RunID        string             `json:"run_id,omitempty"`
		Origin       string             `json:"origin,omitempty"`
		Attachments  []chatAttachment   `json:"attachments,omitempty"`
		// Header is a tool row's card header, worded by the engine exactly as the
		// terminal words it (tool.DisplayHeader).
		Header string `json:"header,omitempty"`
		// HeaderParts is the same header in its four parts, for a surface that
		// lays the header out itself; CallHeaderList is, on an assistant row, the
		// header each call it issued would carry if it never ran, as a list —
		// the web camel-cases response keys deeply, which rewrites a call id
		// used as a map key, so new fields carry ids as list entries.
		HeaderParts    *tool.HeaderParts `json:"header_parts,omitempty"`
		CallHeaderList []callHeaderEntry `json:"call_header_list,omitempty"`
		// ShellCard is a shell row's facts (streams, exit code, truncation
		// counts, changed files), read back by the engine from the same body
		// the live card rendered; FileDiff is a file tool row's turn diff,
		// read the same way.
		ShellCard *tool.ShellCard `json:"shell_card,omitempty"`
		FileDiff  *tool.FileDiff  `json:"file_diff,omitempty"`
		// ReadableAnswer is a row whose stored body is the tool's answer
		// itself — the generic formatter's envelope, or what a migrated
		// session recorded — read as its fields or its text.
		ReadableAnswer *tool.ReadableAnswer `json:"readable_answer,omitempty"`
		// CardFacts is a tool row's versioned card facts (plan 521A's
		// CardFacts), read back from the row's own display part and carried as
		// the JSON object the engine built (plan 521B) — the same document
		// the live step carries under card_facts. A row written before facts
		// existed carries none, and the page reads the legacy fields above.
		CardFacts json.RawMessage `json:"card_facts,omitempty"`
		// Error is a failed tool row's reason, read back out of the body the
		// engine stored (the failure envelope) exactly as the live card's
		// error line read it, with the "tool <name>: " prefix the model's
		// copy carries stripped. Absent on every other row: a page that
		// reloads a failure must show the same sentence it showed live,
		// without re-rendering the envelope as Markdown.
		Error string `json:"error,omitempty"`
		// SubagentCall is a tool row's card facts: what the subagent_* call
		// it answered was about, derived once by the engine so the reloaded
		// card says what the live one said. Transport only; the derivation
		// lives in pkg/turn.
		SubagentCall *event.SubagentCall `json:"subagent_call,omitempty"`
		// The peer half of a message row (plan 200 §3). A row another session
		// sent carries the sender's name and the body the envelope held, plus
		// the identity block's two characters and tone, all derived here so a
		// surface never parses an envelope or hashes a name itself. A delivery
		// note carries the receipt rows instead, read back from the note this
		// process wrote. Both are absent for every other origin.
		PeerFromName string           `json:"peer_from_name,omitempty"`
		PeerBody     string           `json:"peer_body,omitempty"`
		PeerMark     string           `json:"peer_mark,omitempty"`
		PeerTone     int              `json:"peer_tone,omitempty"`
		PeerReceipts []peerReceiptRow `json:"peer_receipts,omitempty"`
		// The process-exit half of a message row (plan 518): a background
		// process's exit note carries the card body and exit facts the engine
		// read out of the note, so the page never parses the wrapper itself.
		// Absent for every other origin.
		ProcessExitBody   string `json:"process_exit_body,omitempty"`
		ProcessExitFailed bool   `json:"process_exit_failed,omitempty"`
		ProcessExitCode   int    `json:"process_exit_code,omitempty"`
		ProcessExitSignal int    `json:"process_exit_signal,omitempty"`
	}
	// The card facts of every subagent_* call the transcript answered, keyed
	// by tool call id, from the same derivation the live path applied.
	subagentCalls := turn.SubagentCallsInTranscript(turns)
	visibleIndexes := make([]int, 0, len(turns))
	for i, turn := range turns {
		if strings.EqualFold(strings.TrimSpace(turn.Role), "system") {
			continue
		}
		// Runtime-authored rows - the environment context block, the plan-mode
		// reminder, and the context-clear anchor's copy of the gated assistant
		// message - were never shown to anyone. The terminal drops them from its
		// replay for that reason; sending them here put them on screen as though
		// the user had typed them, and split the turn they sit inside in two.
		// IsMeta is a structural part, never inferred from text, because a user
		// may legitimately type the same tags. The marker is role-blind: it
		// means "no surface drew this row", whichever role carries it.
		//
		// A peer message is the one exception: it is meta for the model and a
		// letter for the person, so it is drawn here and replayed by the
		// terminal as its own card (plans 199, 200). That rule lives in state,
		// beside the marker it qualifies, so the two surfaces cannot drift
		// apart and lose the letter on one of them.
		if !state.MessageDrawnOnSurface(turn.PartsJSON) {
			continue
		}
		visibleIndexes = append(visibleIndexes, i)
	}
	if limit > 0 && !paged && len(visibleIndexes) > limit {
		visibleIndexes = visibleIndexes[len(visibleIndexes)-limit:]
	}
	visible := make(map[int]struct{}, len(visibleIndexes))
	for _, i := range visibleIndexes {
		visible[i] = struct{}{}
	}
	out := make([]msg, 0, len(visibleIndexes))
	firstVisible := len(turns)
	if len(visibleIndexes) > 0 {
		firstVisible = visibleIndexes[0]
	}
	// Display rows place by row id (plan 173): an index into turns only
	// means something on the page that computed it, while a row id names
	// the same row on every page. An event the positioner anchors before the
	// page's first visible row belongs to an older page — it is that page's
	// tail — and on a paged request an event anchored at index 0 hangs off a
	// row below the page entirely; the page is not widened by one row to go
	// find that anchor, so both stay unplaced here.
	compactionsBefore := map[int64][]chatCompactionRow{}
	compactionsTail := []chatCompactionRow{}
	goalsBefore := map[int64][]chatGoalRow{}
	goalsTail := []chatGoalRow{}
	// anchorRow resolves "drawn before index pos" to the visible row that
	// carries the event — the first visible row at or after pos, because an
	// anchor on a hidden row shows ahead of the next row a surface draws —
	// or to the page's tail when no visible row follows.
	anchorRow := func(pos int) (int, bool, bool) {
		if pos < firstVisible || (paged && pos == 0) {
			return 0, false, false
		}
		for _, i := range visibleIndexes {
			if i >= pos {
				return i, true, false
			}
		}
		return 0, false, true
	}
	for _, evt := range compactionEvents {
		pos, placed := turn.CompactionPosition(turns, evt)
		if !placed {
			continue
		}
		row, ok := chatCompactionRowFromEvent(evt)
		if !ok {
			continue
		}
		if i, onRow, atTail := anchorRow(pos); onRow {
			key := turns[i].RowID
			compactionsBefore[key] = append(compactionsBefore[key], row)
		} else if atTail {
			compactionsTail = append(compactionsTail, row)
		}
	}
	for _, evt := range goalEvents {
		pos, placed := turn.GoalPosition(turns, evt)
		if !placed {
			continue
		}
		row, ok := chatGoalRowFromEvent(evt)
		if !ok {
			continue
		}
		if i, onRow, atTail := anchorRow(pos); onRow {
			key := turns[i].RowID
			goalsBefore[key] = append(goalsBefore[key], row)
		} else if atTail {
			goalsTail = append(goalsTail, row)
		}
	}
	// Every run closes with its "Worked for" line after the last row it wrote
	// — finished, failed or stopped, whether or not it said anything — by the
	// rule the terminal's replay closes it with. The line is a row of its own,
	// carrying the run's clock and its checklist facts, read from that run's
	// plan events so replay and live agree by construction.
	workedLines := turn.RunWorkedLines(turns)
	// Paths in a card's header are shown relative to the conversation's own
	// directory — the project root — and absolute only outside it.
	// It is looked up once, and only if a row has a card to head.
	displayRoot := sync.OnceValue(func() string { return s.sessionDisplayRoot(r.Context(), sid) })
	for i, t := range turns {
		for _, row := range compactionsBefore[t.RowID] {
			out = append(out, msg{Role: "compaction", Compaction: &row})
		}
		for _, row := range goalsBefore[t.RowID] {
			out = append(out, msg{Role: "goal", Goal: &row})
		}
		if _, ok := visible[i]; ok {
			// A row's own execution window — a tool call, a `!cmd` — is its
			// timing; the run's clock belongs to the worked row below.
			runStartedAt, runFinishedAt, workedMs := "", "", int64(0)
			if t.ExecStartedAtMs != 0 {
				runStartedAt = time.UnixMilli(t.ExecStartedAtMs).UTC().Format(time.RFC3339Nano)
				runFinishedAt = time.UnixMilli(t.ExecFinishedAtMs).UTC().Format(time.RFC3339Nano)
				workedMs = t.ExecDurationMs
			}
			m := msg{
				ID:            t.MessageID,
				RowID:         t.RowID,
				Role:          t.Role,
				RunStartedAt:  runStartedAt,
				RunFinishedAt: runFinishedAt,
				WorkedMs:      workedMs,
				PartsJSON:     t.PartsJSON,
				ToolStepID:    t.ToolStepID,
				ToolMetaJSON:  t.ToolMetaJSON,
				CreatedAt:     t.CreatedAt,
				RunID:         strings.TrimSpace(t.RunID),
			}
			// Attachments are what a user row attached. A tool row's image
			// file_reference is the pixels the model was sent, not something the
			// composer pinned, so it must not surface as an attachment.
			if strings.EqualFold(strings.TrimSpace(t.Role), "user") {
				for _, ref := range state.MessageAttachments(t.PartsJSON) {
					m.Attachments = append(m.Attachments, chatAttachmentOf(ref))
				}
			}
			switch strings.ToLower(strings.TrimSpace(t.Role)) {
			case "tool":
				header, parts, body, toolName := storedToolRowHeaderParts(displayRoot(), t.PartsJSON, t.ToolMetaJSON, time.Duration(t.ExecDurationMs)*time.Millisecond)
				m.Header = header
				if parts.Action != "" {
					m.HeaderParts = &parts
				}
				m.CardFacts = storedToolCardFacts(t.PartsJSON)
				if card := shellCardFor(toolName, body); card != nil {
					m.ShellCard = card
				}
				if diff := fileDiffFor(toolName, body); diff != nil {
					m.FileDiff = diff
				}
				toolMeta := storedToolRowMeta(t.PartsJSON, t.ToolMetaJSON)
				m.ReadableAnswer = readableAnswerFor(toolName, body, toolMeta.Input)
				// A failed call's reason, read back the way the live card read
				// it: the body's envelope inverted, then the model's own "tool
				// <name>: " prefix removed so a row persisted before the
				// executor stopped writing one reloads clean too.
				if strings.EqualFold(strings.TrimSpace(toolMeta.Status), "failed") {
					if reason, ok := tool.FailedToolDisplayReason(body); ok {
						m.Error = strings.TrimSpace(strings.TrimPrefix(reason, "tool "+toolName+": "))
					}
				}
			case "assistant":
				m.CallHeaderList = canceledCallHeaderList(displayRoot, t.PartsJSON)
			}
			// A tool row's Content is the model-facing result — for a shell,
			// the JSON map with its stdout — and the page draws that row from
			// parts_json and shell_card instead. Sending it here repeated the
			// same bytes a second and third time, so the history DTO carries the
			// display copy only.
			if !strings.EqualFold(strings.TrimSpace(t.Role), "tool") {
				m.Content = t.Content
			}
			m.Origin = state.MessageOrigin(t.PartsJSON)
			// A peer message's sender and body, and a delivery note's rows, are
			// read here rather than by the page (plan 200 §1): the envelope and
			// the receipt summary are both this process's own formats, and the
			// identity block's mark and tone are one derivation every surface
			// shares.
			switch m.Origin {
			case state.MessageOriginPeer:
				// Read through the display reader: a peer message from a build
				// with attributes this one does not know still reaches the page
				// as its sender and body, never as the element it travelled in
				// (plan 246 §3.2).
				if fromName, body, ok := process.PeerEnvelopeDisplay(m.Content); ok {
					m.PeerFromName = fromName
					m.PeerBody = body
					m.PeerMark, m.PeerTone = process.PeerMark(fromName, "")
				} else if forwarded, _, ok := process.PeerForwardedNoteDisplay(m.Content); ok {
					// The notice that a message for a finished subagent was
					// forwarded here carries no sender: the page draws the
					// sentence and the letter that follows it says who wrote
					// (plan 420).
					m.PeerBody = forwarded
				}
			case state.MessageOriginPeerStatus:
				if rows := process.ParsePeerReceiptSummary(m.Content); len(rows) > 0 {
					m.PeerReceipts = make([]peerReceiptRow, 0, len(rows))
					for _, row := range rows {
						mark, tone := process.PeerMark(row.Name, "")
						m.PeerReceipts = append(m.PeerReceipts, peerReceiptRow{
							Name:   row.Name,
							Status: row.Status,
							Reason: row.Reason,
							Mark:   mark,
							Tone:   tone,
						})
					}
				}
			case state.MessageOriginProcess:
				// A background process's exit note: read once, here, through
				// the note's one human reader (plan 518).
				if note, ok := process.ProcessExitNoteDisplay(m.Content); ok {
					m.ProcessExitBody = note.Body
					m.ProcessExitFailed = note.Failed
					m.ProcessExitCode = note.ExitCode
					m.ProcessExitSignal = note.ExitSignal
				}
			}
			if citation, found := state.ParseMemoryCitationPart(t.PartsJSON); found {
				m.MemoryCitation = citation
			}
			if call, answered := subagentCalls[strings.TrimSpace(t.ToolStepID)]; answered {
				m.SubagentCall = &call
			}
			out = append(out, m)
		}
		// On a paged request below the newest page (before > 0), a run whose
		// last in-page row is the page's newest row runs on past the page
		// boundary: its ending — and the Worked row that closes it — is on
		// the newer page above, the only page that holds the run's actual
		// last row. The newest page has nothing above it, so its top run
		// really does end there.
		if line, ok := workedLines[i]; ok && i >= firstVisible && !(paged && before > 0 && i == len(turns)-1) {
			worked := msg{
				ID:            "worked-" + line.RunID,
				Role:          "worked",
				RunID:         line.RunID,
				RunStartedAt:  line.StartedAt.UTC().Format(time.RFC3339Nano),
				RunFinishedAt: line.FinishedAt.UTC().Format(time.RFC3339Nano),
				WorkedMs:      line.Worked.Milliseconds(),
				FirstTokenMs:  line.FirstToken.Milliseconds(),
			}
			if s.RunRT != nil {
				progress := lastPlanProgressOfRun(r.Context(), s.RunRT, line.RunID)
				worked.PlanDone, worked.PlanTotal = progress.Done, progress.Total
			}
			out = append(out, worked)
		}
	}
	for _, row := range compactionsTail {
		out = append(out, msg{Role: "compaction", Compaction: &row})
	}
	for _, row := range goalsTail {
		out = append(out, msg{Role: "goal", Goal: &row})
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}

// ---- peers on this machine (plan 200 §3) ----

// peerReceiptRow is one recipient's answer to a message this process sent, as
// the delivery card reads it.
type peerReceiptRow struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
	Mark   string `json:"mark"`
	Tone   int    `json:"tone"`
}

// peerHeldRow is one peer message waiting for the person's decision.
type peerHeldRow struct {
	MsgID    string `json:"msg_id"`
	From     string `json:"from,omitempty"`
	FromName string `json:"from_name,omitempty"`
	Preview  string `json:"preview,omitempty"`
	// Body is the message itself; Preview is the envelope's opening, which is
	// what the terminal's picker row shows.
	Body     string `json:"peer_body,omitempty"`
	Cause    string `json:"cause"`
	HeldAtMs int64  `json:"held_at_ms"`
	Mark     string `json:"mark"`
	Tone     int    `json:"tone"`
}

// peerAgentRow is one agent another process hosts, as the drawer lists it.
type peerAgentRow struct {
	Name   string `json:"name"`
	Kind   string `json:"kind,omitempty"`
	Status string `json:"status,omitempty"`
	Task   string `json:"task,omitempty"`
	Cwd    string `json:"cwd,omitempty"`
	Mark   string `json:"mark"`
	Tone   int    `json:"tone"`
	Self   bool   `json:"self"`
}

// peerFileAgent is one agent writing one of the directory's files.
type peerFileAgent struct {
	Name string `json:"name"`
	Mark string `json:"mark"`
	Tone int    `json:"tone"`
	Self bool   `json:"self"`
}

// peerFileRow is one file being edited under the conversation's directory: who
// is editing it, and when the newest of those writes landed.
type peerFileRow struct {
	Dir    string          `json:"dir"`
	Name   string          `json:"name"`
	Agents []peerFileAgent `json:"agents"`
	LastMs int64           `json:"last_ms"`
	Clash  bool            `json:"clash"`
}

// peerDirectoryPayload is GET /api/peers: everything the peer drawer draws.
// same_tree and other are the agents in this directory tree and everywhere
// else; only other is paged, because it is the one that can be long.
type peerDirectoryPayload struct {
	Held       []peerHeldRow  `json:"held"`
	Files      []peerFileRow  `json:"files"`
	SameTree   []peerAgentRow `json:"same_tree"`
	Other      []peerAgentRow `json:"other"`
	OtherTotal int            `json:"other_total"`
}

// peerPageSize bounds the drawer's "other directories" page.
const (
	peerPageSizeDefault = 20
	peerPageSizeMax     = 100
)

// handlePeersDirectory serves GET /api/peers?session_id=&page=&page_size=. The
// session is the reader's own: it names the directory the file list is read
// under and the conversation the held messages belong to.
func (s *Server) handlePeersDirectory(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	sid := strings.TrimSpace(r.URL.Query().Get("session_id"))
	if sid == "" {
		http.Error(w, "session_id is required", http.StatusBadRequest)
		return
	}
	owned, err := s.sessionOwned(r.Context(), sid)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if !owned {
		http.NotFound(w, r)
		return
	}
	page := positiveQueryInt(r, "page", 1)
	pageSize := positiveQueryInt(r, "page_size", peerPageSizeDefault)
	if pageSize > peerPageSizeMax {
		pageSize = peerPageSizeMax
	}
	sameTree, other, total := s.peerAgentRows(r.Context(), sid, page, pageSize)
	writeAgentsJSON(w, peerDirectoryPayload{
		Held:       s.peerHeldRows(sid),
		Files:      s.peerFileRows(r.Context(), sid),
		SameTree:   sameTree,
		Other:      other,
		OtherTotal: total,
	})
}

// positiveQueryInt reads a 1-based count from the query, falling back to def.
func positiveQueryInt(r *http.Request, key string, def int) int {
	value, err := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get(key)))
	if err != nil || value < 1 {
		return def
	}
	return value
}

// peerHeldRows is the conversation's held messages as the banner and the drawer
// draw them. The identity block's mark and tone come from the sender's name, so
// a held message and the letter it becomes carry the same block.
func (s *Server) peerHeldRows(sessionID string) []peerHeldRow {
	if s == nil || s.Env == nil {
		return nil
	}
	held := s.Env.HeldPeerMessages(sessionID)
	rows := make([]peerHeldRow, 0, len(held))
	for _, message := range held {
		mark, tone := process.PeerMark(message.FromName, "")
		rows = append(rows, peerHeldRow{
			MsgID:    message.MsgID,
			From:     message.From,
			FromName: message.FromName,
			Preview:  message.Preview,
			Body:     message.Body,
			Cause:    message.Cause,
			HeldAtMs: message.HeldAtMs,
			Mark:     mark,
			Tone:     tone,
		})
	}
	return rows
}

// peerFileRows groups the ledger's writes under the conversation's directory
// into one row per file, newest write first inside each directory.
func (s *Server) peerFileRows(ctx context.Context, sessionID string) []peerFileRow {
	if s == nil || s.Env == nil {
		return nil
	}
	root := s.sessionDisplayRoot(ctx, sessionID)
	type agentWrite struct {
		agent peerFileAgent
		at    int64
	}
	type fileWrites struct {
		dir    string
		name   string
		agents map[string]agentWrite
		lastMs int64
	}
	files := map[string]*fileWrites{}
	for _, touch := range s.Env.RecentPeerFileTouches(root) {
		dir, name := "", touch.Path
		if index := strings.LastIndex(touch.Path, "/"); index >= 0 {
			dir, name = touch.Path[:index], touch.Path[index+1:]
		}
		if name == "" {
			continue
		}
		key := dir + "\x00" + name
		entry := files[key]
		if entry == nil {
			entry = &fileWrites{dir: dir, name: name, agents: map[string]agentWrite{}}
			files[key] = entry
		}
		at := touch.At.UnixMilli()
		mark, tone := process.PeerMark(touch.AgentName, "")
		// A write of this conversation's own — its primary agent or one of its
		// subagents — is the reader's, and the row says so.
		id := strings.TrimSpace(touch.AgentID)
		self := id == sessionID || strings.HasPrefix(id, sessionID+"/")
		agentKey := id
		if agentKey == "" {
			agentKey = strings.TrimSpace(touch.AgentName)
		}
		if seen, ok := entry.agents[agentKey]; !ok || seen.at < at {
			entry.agents[agentKey] = agentWrite{agent: peerFileAgent{
				Name: strings.TrimSpace(touch.AgentName),
				Mark: mark,
				Tone: tone,
				Self: self,
			}, at: at}
		}
		if at > entry.lastMs {
			entry.lastMs = at
		}
	}
	rows := make([]peerFileRow, 0, len(files))
	for _, entry := range files {
		row := peerFileRow{Dir: entry.dir, Name: entry.name, LastMs: entry.lastMs}
		for _, write := range entry.agents {
			row.Agents = append(row.Agents, write.agent)
			if write.agent.Self {
				row.Clash = true
			}
		}
		// "Both of us" needs somebody else too: a file only this conversation
		// writes is not a clash, however many of its agents wrote it.
		others := false
		for _, agent := range row.Agents {
			if !agent.Self {
				others = true
			}
		}
		row.Clash = row.Clash && others
		slices.SortFunc(row.Agents, func(a, b peerFileAgent) int { return strings.Compare(a.Name, b.Name) })
		rows = append(rows, row)
	}
	slices.SortFunc(rows, func(a, b peerFileRow) int {
		if c := strings.Compare(a.Dir, b.Dir); c != 0 {
			return c
		}
		if a.LastMs != b.LastMs {
			if b.LastMs > a.LastMs {
				return 1
			}
			return -1
		}
		return strings.Compare(a.Name, b.Name)
	})
	return rows
}

// peerAgentRows lists the agents other processes host, split by whether they
// work in this conversation's directory tree. The first half is read the way
// the terminal's footer reads it — WorkTreePeers under the conversation's own
// root, which answers with or without a running registration — so the count a
// surface shows and the rows it lists cannot disagree; it is not paged,
// because a directory tree holds few agents. The second half is the rest of
// what a running registration can reach, paged, minus the names already above.
func (s *Server) peerAgentRows(ctx context.Context, sessionID string, page, pageSize int) (sameTree, other []peerAgentRow, otherTotal int) {
	if s == nil || s.Env == nil || s.Env.Deps.Peers == nil {
		return nil, nil, 0
	}
	root := s.sessionDisplayRoot(ctx, sessionID)
	if root != string(filepath.Separator) {
		for _, peer := range s.Env.Deps.Peers.WorkTreePeers(ctx, root) {
			mark, tone := process.PeerMark(peer.Name, "")
			sameTree = append(sameTree, peerAgentRow{
				Name:   peer.Name,
				Kind:   peer.Kind,
				Status: peer.Status,
				Task:   peer.Task,
				Mark:   mark,
				Tone:   tone,
			})
		}
	}
	listing, err := s.Env.Deps.Peers.List(ctx, run.PeerCaller{SessionID: sessionID})
	if err != nil {
		return sameTree, nil, 0
	}
	listed := make(map[string]bool, len(sameTree))
	for _, row := range sameTree {
		listed[row.Name] = true
	}
	for _, peer := range listing.Peers {
		if peer.SameTree || listed[peer.Name] {
			continue
		}
		mark, tone := process.PeerMark(peer.Name, "")
		row := peerAgentRow{
			Name:   peer.Name,
			Kind:   peer.Kind,
			Status: peer.Status,
			Task:   peer.Task,
			Cwd:    peer.Cwd,
			Mark:   mark,
			Tone:   tone,
		}
		otherTotal++
		if len(other) >= pageSize {
			continue
		}
		if otherTotal <= (page-1)*pageSize {
			continue
		}
		other = append(other, row)
	}
	return sameTree, other, otherTotal
}

// handleSessionPeersHeld serves GET /api/chat/sessions/{id}/peers/held: the
// held messages a freshly bound page should already be showing, the same way
// the binding's snapshot carries the pending continuations.
func (s *Server) handleSessionPeersHeld(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	sid := strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id"))
	if sid == "" {
		http.Error(w, "session_id is required", http.StatusBadRequest)
		return
	}
	owned, err := s.sessionOwned(r.Context(), sid)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if !owned {
		http.NotFound(w, r)
		return
	}
	writeAgentsJSON(w, map[string]any{"session_id": sid, "held": s.peerHeldRows(sid)})
}

// handlePeerHeldRelease and handlePeerHeldDeny are the person's answer to one
// held message. The engine owns the answer — it delivers the message or sends
// the refusal, and publishes the outcome to every page watching.
func (s *Server) handlePeerHeldRelease(w http.ResponseWriter, r *http.Request) {
	s.settlePeerHeld(w, r, true)
}

func (s *Server) handlePeerHeldDeny(w http.ResponseWriter, r *http.Request) {
	s.settlePeerHeld(w, r, false)
}

func (s *Server) settlePeerHeld(w http.ResponseWriter, r *http.Request, release bool) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	msgID := strings.TrimSpace(ParamsFromContext(r.Context()).ByName("msgID"))
	if msgID == "" {
		http.Error(w, "msg_id is required", http.StatusBadRequest)
		return
	}
	if s == nil || s.Env == nil {
		http.Error(w, "peer messaging is not available", http.StatusServiceUnavailable)
		return
	}
	var err error
	if release {
		err = s.Env.ReleasePeerMessage(msgID)
	} else {
		err = s.Env.DenyPeerMessage(msgID)
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	writeAgentsJSON(w, map[string]any{"msg_id": msgID, "released": release})
}

func (s *Server) handleChatSessionEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	sid := strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id"))
	if sid == "" || s.RunRT == nil || s.Sessions == nil {
		http.NotFound(w, r)
		return
	}
	owned, err := s.Sessions.HasSession(r.Context(), sid)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if !owned {
		http.NotFound(w, r)
		return
	}
	parseCursor := func(name string) int64 {
		value, _ := strconv.ParseInt(strings.TrimSpace(r.URL.Query().Get(name)), 10, 64)
		return value
	}
	limit := 500
	if raw := parseCursor("limit"); raw > 0 && raw <= 5000 {
		limit = int(raw)
	}
	page, err := s.RunRT.ListSessionEvents(r.Context(), sid, parseCursor("cursor"), parseCursor("high_water"), limit)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	page.Events = s.withoutSupersededAbandonedErrors(r.Context(), page.Events)
	// A tool call's card reads with the terminal's header wording, paths
	// relative to the conversation's directory.
	root := sync.OnceValue(func() string { return s.sessionDisplayRoot(r.Context(), sid) })
	for i := range page.Events {
		if t := page.Events[i].Type; t == event.RunEventToolStarted || t == event.RunEventToolCompleted || t == event.RunEventToolOutputDelta {
			page.Events[i].Payload = toolEventPayloadWithHeader(root(), t, page.Events[i].Payload)
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(page)
}

// withoutSupersededAbandonedErrors drops the "process stopped" error of a run
// that also has a real turn_error. A run reaped as abandoned while its process
// was alive (a machine that slept past the lease) goes on to report how it
// really ended; the page keys a run's error block by run id and keeps the first
// one, so the reap's guess would hide the real error. The real one is looked up
// in the store, not the page, because the two can land on different pages.
func (s *Server) withoutSupersededAbandonedErrors(ctx context.Context, events []state.SessionEvent) []state.SessionEvent {
	out := events[:0:0]
	for _, evt := range events {
		if evt.Type == event.RunEventTurnError && strings.TrimSpace(evt.RunID) != "" && isAbandonedTurnError(evt.Payload) {
			if s.runHasRealTurnError(ctx, evt.RunID) {
				continue
			}
		}
		out = append(out, evt)
	}
	return out
}

func isAbandonedTurnError(payload json.RawMessage) bool {
	var p event.TurnErrorPayload
	return json.Unmarshal(payload, &p) == nil && p.Detail != nil && p.Detail.Code == "run_abandoned"
}

func (s *Server) runHasRealTurnError(ctx context.Context, runID string) bool {
	records, err := s.RunRT.ListRunEventsOfTypes(ctx, runID, event.RunEventTurnError)
	if err != nil {
		return false
	}
	for _, rec := range records {
		if !isAbandonedTurnError(rec.Payload) {
			return true
		}
	}
	return false
}

// chatCompactionRow is one finished compaction as the web history shows it:
// how it ended, and the record of what it did.
type chatCompactionRow struct {
	Status string `json:"status"`
	event.ContextCompactedPayload
	Error string `json:"error,omitempty"`
}

// chatAttachment is one thing a user message attached, as its bubble names
// it: an upload by its file id, which the page can open, or a workspace image
// by the path it was picked at.
type chatAttachment struct {
	FileID    string `json:"file_id,omitempty"`
	Path      string `json:"path,omitempty"`
	Name      string `json:"name"`
	MediaType string `json:"media_type,omitempty"`
}

// chatAttachmentOf reads an attachment back from its stored reference. A
// workspace image is stored by its absolute path, which the page never sees:
// it is named by the path it was picked at.
func chatAttachmentOf(ref state.FileRefInfo) chatAttachment {
	out := chatAttachment{Name: firstNonBlank(ref.Label, ref.FileID), MediaType: ref.MIMEType}
	if filepath.IsAbs(ref.FileID) {
		out.Path = out.Name
		out.Name = filepath.Base(out.Name)
		return out
	}
	out.FileID = ref.FileID
	return out
}

// chatGoalRow is one line of a /goal in the chat history: how it opened
// (phase "started"), a continuation round ("round"), or how it ended
// ("completed").
type chatGoalRow struct {
	Phase        string `json:"phase"`
	Objective    string `json:"objective,omitempty"`
	Round        int    `json:"round,omitempty"`
	Why          string `json:"why,omitempty"`
	Status       string `json:"status,omitempty"`
	Rounds       int    `json:"rounds,omitempty"`
	DurationMs   int64  `json:"duration_ms,omitempty"`
	CheckAgentID string `json:"check_agent_id,omitempty"`
}

func chatGoalRowFromEvent(evt event.RunEvent) (chatGoalRow, bool) {
	switch evt.Type {
	case event.RunEventGoalStarted:
		var p event.GoalStartedPayload
		if json.Unmarshal(evt.Payload, &p) != nil {
			return chatGoalRow{}, false
		}
		return chatGoalRow{Phase: "started", Objective: p.Objective}, true
	case event.RunEventGoalRoundStarted:
		var p event.GoalRoundStartedPayload
		if json.Unmarshal(evt.Payload, &p) != nil {
			return chatGoalRow{}, false
		}
		return chatGoalRow{Phase: "round", Round: p.Round, Why: p.Why, CheckAgentID: p.CheckAgentID}, true
	case event.RunEventGoalCompleted:
		var p event.GoalCompletedPayload
		if json.Unmarshal(evt.Payload, &p) != nil {
			return chatGoalRow{}, false
		}
		return chatGoalRow{Phase: "completed", Objective: p.Objective, Status: p.Status, Why: p.Why, Rounds: p.Rounds, DurationMs: p.DurationMs, CheckAgentID: p.CheckAgentID}, true
	default:
		return chatGoalRow{}, false
	}
}

// sessionCompactionEvents reads every finished compaction of the conversation
// from its event log, in the order they ended.
func (s *Server) sessionCompactionEvents(ctx context.Context, sessionID string) ([]event.RunEvent, error) {
	return s.sessionEventsOfTypes(ctx, sessionID, event.RunEventContextCompacted, event.RunEventContextCompactError)
}

// sessionEventsOfTypes reads the conversation's events of the given types
// from its event log, in the order they were recorded.
func (s *Server) sessionEventsOfTypes(ctx context.Context, sessionID string, eventTypes ...string) ([]event.RunEvent, error) {
	var out []event.RunEvent
	for _, eventType := range eventTypes {
		records, err := s.RunRT.ListSessionEventsOfType(ctx, sessionID, eventType, 5000)
		if err != nil {
			return nil, err
		}
		for _, record := range records {
			out = append(out, turn.RunEventFromRecord(record))
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Sequence < out[j].Sequence })
	return out, nil
}

func chatCompactionRowFromEvent(evt event.RunEvent) (chatCompactionRow, bool) {
	switch evt.Type {
	case event.RunEventContextCompacted:
		var payload event.ContextCompactedPayload
		if json.Unmarshal(evt.Payload, &payload) != nil {
			return chatCompactionRow{}, false
		}
		return chatCompactionRow{Status: "done", ContextCompactedPayload: payload.Canonicalized()}, true
	case event.RunEventContextCompactError:
		var payload event.ContextCompactFailedPayload
		if json.Unmarshal(evt.Payload, &payload) != nil {
			return chatCompactionRow{}, false
		}
		row := chatCompactionRow{Status: "failed", Error: payload.Error, ContextCompactedPayload: event.ContextCompactedPayload{
			CompactionID: payload.CompactionID, AgentID: payload.AgentID, Trigger: payload.Trigger,
		}}
		if payload.Cancelled {
			row.Status = "cancelled"
		}
		return row, true
	default:
		return chatCompactionRow{}, false
	}
}

func (s *Server) handleSessionTodos(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	sid := ParamsFromContext(r.Context()).ByName("id")
	if strings.TrimSpace(sid) == "" {
		http.NotFound(w, r)
		return
	}
	l, err := state.Load(s.stateRoot(), sid)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(l)
}

func (s *Server) handleSessionPlanMarkdown(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	sid := ParamsFromContext(r.Context()).ByName("id")
	if strings.TrimSpace(sid) == "" {
		http.NotFound(w, r)
		return
	}
	// A conversation's plans are only its owner's to read: an unknown or
	// foreign id is 404, like every other per-session read here, never an
	// empty answer that looks like "this session planned nothing".
	if s.Sessions != nil {
		owned, err := s.Sessions.HasSession(r.Context(), sid)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if !owned {
			http.NotFound(w, r)
			return
		}
	}
	// Resolved by ownership, like every other plan read: the plans/ directory
	// is shared with the improve skill and with other conversations, so
	// plan-md returns the document of exactly the session in the URL — never
	// another writer's newer file.
	p := state.PlanSetForSession(s.sessionProjectRoot(r.Context(), sid), s.stateRoot(), sid).Document()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"markdown": p})
}

// handleSessionPlans serves a conversation's plan history: every plan file it
// ever wrote, newest first, each with its text. plan-md names only the newest
// file, which leaves the previous versions of a replanned conversation
// unreachable from the web; the directory itself is that history.
func (s *Server) handleSessionPlans(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	sid := strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id"))
	if sid == "" {
		http.NotFound(w, r)
		return
	}
	// Whole plans go out here, so the ownership guard is not optional: an
	// unknown or foreign id is 404, never another conversation's documents.
	if s.Sessions != nil {
		owned, err := s.Sessions.HasSession(r.Context(), sid)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if !owned {
			http.NotFound(w, r)
			return
		}
	}
	root := s.stateRoot()
	plans, err := state.PlansForProject(s.sessionProjectRoot(r.Context(), sid), root)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	type planListRow struct {
		Name string `json:"name"`
		// Path is relative to the session's project root — "plans/NNN-x.md",
		// the same shape the workbench shows — so the user's home directory
		// never reaches the browser.
		Path      string `json:"path"`
		UpdatedAt int64  `json:"updated_at"`
		Markdown  string `json:"markdown"`
	}
	rows := make([]planListRow, 0, len(plans))
	// The browser sees a path relative to the project whose plans these are;
	// a conversation with no project is relative to the state root, which is
	// where its plans live.
	base := strings.TrimSpace(s.sessionProjectRoot(r.Context(), sid))
	if base == "" {
		base = root
	}
	for _, p := range plans {
		rel, _ := filepath.Rel(base, p.Path)
		rows = append(rows, planListRow{
			Name:      p.Name,
			Path:      filepath.ToSlash(rel),
			UpdatedAt: p.UpdatedAt.Unix(),
			Markdown:  p.Markdown,
		})
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"plans": rows})
}

// handleChatToolOutput serves a shell call's full spooled output — the whole
// text a truncated card's "open the output" drawer shows — for the
// conversation that ran it. Another conversation's output is not this
// reader's, and reads as not found.
func (s *Server) handleChatToolOutput(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	sid := strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id"))
	if sid == "" {
		http.NotFound(w, r)
		return
	}
	if s.Sessions != nil {
		owned, err := s.Sessions.HasSession(r.Context(), sid)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if !owned {
			http.NotFound(w, r)
			return
		}
	}
	s.serveToolOutput(w, r, s.runnerFor(r.Context(), sid), ParamsFromContext(r.Context()).ByName("retrieve"), sid)
}

// serveToolOutput answers one spooled output read: the retrieval id from the
// URL, the runner whose state root holds the spool, and the session the entry
// must belong to — a spool recorded by another session is never served here.
func (s *Server) serveToolOutput(w http.ResponseWriter, r *http.Request, runner *run.Runner, retrieve, sessionID string) {
	id, err := strconv.ParseInt(strings.TrimSpace(retrieve), 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "retrieve id", http.StatusBadRequest)
		return
	}
	if runner == nil {
		http.NotFound(w, r)
		return
	}
	entry, err := tool.CompressorFor(runner.StateRoot(), runner.SessionStore.DB()).Store().Get(id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if strings.TrimSpace(entry.SessionID) != strings.TrimSpace(sessionID) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"command":             entry.Command,
		"text":                entry.OriginalOutput,
		"spool_omitted_bytes": entry.SpoolOmittedBytes,
	})
}

// handleSubagentToolOutput is serveToolOutput from a subagent's own view: the
// spool belongs to the subagent's worker session, so that is the session the
// entry must name.
func (s *Server) handleSubagentToolOutput(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	sid, agentKey, ok := s.subagentRoute(w, r)
	if !ok {
		return
	}
	runner := s.subagentRunner(r.Context(), sid)
	if runner == nil {
		http.Error(w, "context unavailable", http.StatusServiceUnavailable)
		return
	}
	workerSessionID, _, _, _, _, _, err := run.SubagentContextGauge(r.Context(), runner, sid, agentKey)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	s.serveToolOutput(w, r, runner, ParamsFromContext(r.Context()).ByName("retrieve"), workerSessionID)
}

func (s *Server) handleSessionMode(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	sid := strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id"))
	if sid == "" {
		http.NotFound(w, r)
		return
	}
	st, err := state.Get(s.stateRoot(), sid)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if st.Mode == "" {
		st.Mode = state.ModeAgent
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"mode":       string(st.Mode),
		"phase":      st.Phase,
		"updated_at": st.UpdatedAt,
	})
}

func (s *Server) handleSessionCompact(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	if s == nil || s.Sessions == nil {
		http.Error(w, "session store unavailable", http.StatusServiceUnavailable)
		return
	}
	sid := strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id"))
	if sid == "" {
		http.NotFound(w, r)
		return
	}
	svc := run.CompactionService(s.runnerFor(r.Context(), sid), s.Sessions)
	res, err := svc.ManualCompactSession(r.Context(), sid, "manual")
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(compactResultBody(res))
}

// compactResultBody is the JSON a finished manual compaction answers with,
// shared by the conversation's /compact and a subagent's, so both read the
// same.
func compactResultBody(res assembly.Result) map[string]any {
	payload := assembly.CompactResultPayload(res)
	body := map[string]any{
		"session_id": res.SessionID, "trigger": payload.Trigger, "strategy": payload.Strategy,
		"reason": payload.Reason, "summary_source": payload.SummarySource, "summary": payload.Summary,
		"boundary_id": payload.BoundaryID, "replaced_items": payload.ReplacedItems,
		"window_number": payload.WindowNumber, "tokens_before": payload.TokensBefore,
		"tokens_after": payload.TokensAfter, "duration_ms": res.Duration.Milliseconds(),
		"banner": assembly.FormatCompactBanner(payload, res.Duration),
	}
	if res.Strategy == "local" {
		body["warning"] = assembly.WarningMessage
	}
	return body
}

// The stable codes a subagent-view request is refused with. The page turns
// each into one sentence in the viewer's language; the gateway never writes a
// sentence for the page.
const (
	subagentNotRunningCode   = "subagent_not_running"
	subagentViewCommandCode  = "subagent_view_command"
	useDedicatedEndpointCode = "use_dedicated_endpoint"
)

// writeSubagentViewError answers a refused subagent-view request with its
// stable code, so the page can say the sentence in the viewer's language.
func writeSubagentViewError(w http.ResponseWriter, code, message string, status int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": message, "code": code})
}

// subagentRoute resolves the conversation and the agent key a subagent-view
// route names. A conversation this primary agent does not own is not found
// here (the tenancy the conversation's own routes enforce).
func (s *Server) subagentRoute(w http.ResponseWriter, r *http.Request) (sid, agentKey string, ok bool) {
	params := ParamsFromContext(r.Context())
	sid = strings.TrimSpace(params.ByName("id"))
	agentKey = strings.TrimSpace(params.ByName("agent"))
	if sid == "" || agentKey == "" {
		http.NotFound(w, r)
		return "", "", false
	}
	owned, err := s.sessionOwned(r.Context(), sid)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return "", "", false
	}
	if !owned {
		http.NotFound(w, r)
		return "", "", false
	}
	return sid, agentKey, true
}

// subagentRunner resolves the engine runner for the conversation a
// subagent-view route names; nil when none is available.
func (s *Server) subagentRunner(ctx context.Context, sid string) *run.Runner {
	if s == nil {
		return nil
	}
	return s.runnerFor(ctx, sid)
}

// subagentNamed reports whether this conversation names the agent key. The
// recall and interrupt engine calls answer false for a key that is not there,
// so their routes check tenancy here — the same lookup the engine's channel
// resolution does, another conversation's subagent being not found.
func (s *Server) subagentNamed(sid, agentKey string) bool {
	if s == nil {
		return false
	}
	_, ok, err := agent.GetMerged(s.stateRoot(), agent.Query{SessionID: strings.TrimSpace(sid), TaskID: strings.TrimSpace(agentKey)})
	return err == nil && ok
}

// subagentConversationSurface is how a message the user sends a subagent from
// the web is framed: the same approval and tool-step seams a detached turn
// installs (subagent steps carry their roster key on the context, so the step
// hook publishes them as canonical events itself), and the queue's boundary
// decision travels back as the conversation's queued_input_released event.
func (s *Server) subagentConversationSurface(sid string) run.SubagentSurface {
	sid = strings.TrimSpace(sid)
	return run.SubagentSurface{
		Frame: func(ctx context.Context) context.Context {
			return s.withDetachedGatewayApprovalHooks(ctx, sid, "")
		},
		OnReturned: func(agentKey string, returned []run.Input) {
			s.publishSubagentQueuedInputReleased(sid, agentKey, nil, returned)
		},
		// Every change to the subagent's queue reaches its open views: the
		// web reads the queue only from these events, so a message the model
		// took, or one the queue settled, would otherwise stay on screen as
		// queued and recallable.
		OnQueueChanged: func(agentKey string, preview run.QueuePreview) {
			s.publishSubagentPreview(context.Background(), sid, agentKey, toPendingInputPreview(preview))
		},
	}
}

// publishSubagentQueuedInputReleased hands back to every open page of the
// conversation the messages a subagent's execution ended without taking; the
// payload's Inputs carries them, and Next is always empty now that an execution
// cannot be followed by another one on the subagent's own initiative.
func (s *Server) publishSubagentQueuedInputReleased(sid, agentKey string, send, restore []run.Input) {
	if s == nil || s.RunEvents() == nil || (len(send) == 0 && len(restore) == 0) {
		return
	}
	payload := event.QueuedInputReleasedPayload{AgentID: strings.TrimSpace(agentKey)}
	for _, in := range restore {
		payload.Inputs = append(payload.Inputs, releasedInput(in))
	}
	for _, in := range send {
		payload.Next = append(payload.Next, releasedInput(in))
	}
	if err := s.RunEvents().Publish(context.Background(), event.NewRunEvent("", "", strings.TrimSpace(sid), event.RunEventQueuedInputReleased, payload, time.Now())); err != nil {
		slog.Error("publish subagent queued input release", "session_id", sid, "agent_id", agentKey, "err", err)
	}
}

// publishSubagentPendingInputUpdated reports a subagent's queue as its own view
// shows it, read from the live channel.
func (s *Server) publishSubagentPendingInputUpdated(ctx context.Context, sid, agentKey string, runner *run.Runner) {
	if runner == nil {
		return
	}
	s.publishSubagentPreview(ctx, sid, agentKey, subagentInputPreview(runner, sid, agentKey))
}

// publishSubagentPreview reports a subagent's queue as its own view shows it,
// tagged with its roster key so it lands there and nowhere else.
func (s *Server) publishSubagentPreview(ctx context.Context, sid, agentKey string, preview turn.PendingInputPreview) {
	if s == nil || s.RunEvents() == nil {
		return
	}
	payload := event.PendingInputUpdatedPayload{
		AgentID:        strings.TrimSpace(agentKey),
		PendingSteers:  preview.PendingSteers,
		RejectedSteers: preview.RejectedSteers,
		QueuedMessages: preview.QueuedMessages,
	}
	if err := s.RunEvents().Publish(ctx, event.NewRunEvent("", "", strings.TrimSpace(sid), event.RunEventPendingInputUpdated, payload, time.Now())); err != nil {
		slog.Error("publish subagent pending input", "session_id", sid, "agent_id", agentKey, "err", err)
	}
}

// subagentInputPreview is a subagent's queued input as its own view shows it.
// Every lane is a display copy, so it is read the same way the conversation's
// own queue is: a peer letter waiting for a subagent is the sender's words, and
// the page would otherwise paint the envelope the model will read (plan 420).
func subagentInputPreview(r *run.Runner, sid, agentKey string) turn.PendingInputPreview {
	p := run.SubagentInputPreview(r, sid, agentKey)
	return turn.PendingInputPreview{
		PendingSteers:  peerQueuedLines(p.Steers),
		RejectedSteers: peerQueuedLines(p.Rejected),
		QueuedMessages: peerQueuedLines(p.FollowUp),
	}
}

// subagentInputRequest is the body of POST .../subagents/:agent/input.
type subagentInputRequest struct {
	Message       string   `json:"message"`
	Attachments   []string `json:"attachments"`
	MentionImages []string `json:"mention_images"`
}

func (s *Server) handleSubagentInput(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	sid, agentKey, ok := s.subagentRoute(w, r)
	if !ok {
		return
	}
	runner := s.subagentRunner(r.Context(), sid)
	if runner == nil {
		http.Error(w, "subagent input unavailable", http.StatusServiceUnavailable)
		return
	}
	var req subagentInputRequest
	if r.Body != nil {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	in := run.Input{
		Text:          strings.TrimSpace(req.Message),
		Display:       strings.TrimSpace(req.Message),
		Attachments:   req.Attachments,
		MentionImages: req.MentionImages,
	}
	modelText := ""
	if strings.HasPrefix(in.Text, "/") {
		expanded, code, ok := s.subagentCommandInput(&in)
		if !ok {
			writeSubagentViewError(w, code, "this command belongs to the conversation", http.StatusBadRequest)
			return
		}
		modelText = expanded
	}
	if in.Text == "" && len(in.Attachments) == 0 && len(in.MentionImages) == 0 {
		http.Error(w, "empty message", http.StatusBadRequest)
		return
	}
	in, err := s.withWebInputParts(r.Context(), runner, sid, in, modelText)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	delivery, err := run.SendToSubagent(r.Context(), runner, s.subagentConversationSurface(sid), sid, agentKey, in)
	if err != nil {
		switch {
		case errors.Is(err, run.ErrSubagentNotFound):
			http.NotFound(w, r)
		case errors.Is(err, run.ErrSubagentNotRunning):
			// The subagent is idle: its view takes no messages, because the
			// agent that dispatched it decides what it does next.
			writeSubagentViewError(w, subagentNotRunningCode, "the subagent is not running", http.StatusConflict)
		case errors.Is(err, run.ErrBatchTakesNoInput):
			// A batch task's subagent view is read-only for the same reason
			// its conversation is: nobody joins an unattended execution.
			writeSubagentViewError(w, "batch_takes_no_input", "a batch task takes no input", http.StatusConflict)
		default:
			http.Error(w, err.Error(), http.StatusBadRequest)
		}
		return
	}
	s.publishSubagentPendingInputUpdated(r.Context(), sid, agentKey, runner)
	writeJSON(w, map[string]any{"delivery": string(delivery), "preview": subagentInputPreview(runner, sid, agentKey)})
}

// skillCommandPrompt resolves a leading skill command on a message about to
// steer a running turn or subagent — one rule for both views: the trusted
// selection rides on the input, and the prompt the command expanded into is
// what the model reads, while Text and Display keep the line as typed — the
// queue previews it and the transcript draws it, the way the terminal does for
// either view. A built-in command is left alone (it belongs to the
// conversation, and the caller decides what that means for its view), and a
// line that is no skill is the message itself: both come back empty, meaning
// "nothing to expand — the message is its own model text". Never runs a
// built-in here: parseSlashCommandWithOptions executes what it parses.
func (s *Server) skillCommandPrompt(in *run.Input) string {
	line := strings.TrimSpace(in.Text)
	if !strings.HasPrefix(line, "/") {
		return ""
	}
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return ""
	}
	name := strings.ToLower(strings.TrimPrefix(fields[0], "/"))
	if name == "" || turn.IsBuiltinName(name) {
		return ""
	}
	outcome := parseSlashCommandWithOptions(s, "", "webchat", line, turn.Context{}, nil)
	if strings.TrimSpace(outcome.SkillName) == "" && strings.TrimSpace(outcome.SkillPath) == "" {
		return ""
	}
	in.SkillName = strings.TrimSpace(outcome.SkillName)
	in.SkillPath = strings.TrimSpace(outcome.SkillPath)
	return strings.TrimSpace(outcome.ContinueInput)
}

// subagentCommandInput turns a slash line the user typed in a subagent's view
// into what is sent, and reports the stable code of a command that belongs to
// the conversation (the caller writes it). The line itself stays on the input:
// the queue previews it and the view draws it, while the expansion is only what
// the model reads.
func (s *Server) subagentCommandInput(in *run.Input) (modelText, code string, ok bool) {
	fields := strings.Fields(strings.TrimSpace(in.Text))
	name := strings.ToLower(strings.TrimPrefix(fields[0], "/"))
	switch name {
	case "context":
		return "", useDedicatedEndpointCode, false
	}
	// The registry lists skill commands beside the built-ins, so a name it
	// finds may still be a skill: only the built-in table itself says
	// otherwise. A built-in that acts on the conversation (hidden, or global)
	// is not sent here; the page runs it in the main view instead.
	if turn.IsBuiltinName(name) {
		return "", subagentViewCommandCode, false
	}
	modelText = s.skillCommandPrompt(in)
	if strings.TrimSpace(in.SkillName) == "" && strings.TrimSpace(in.SkillPath) == "" {
		return "", subagentViewCommandCode, false
	}
	return modelText, "", true
}

func (s *Server) handleSubagentQueuedInput(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	sid, agentKey, ok := s.subagentRoute(w, r)
	if !ok {
		return
	}
	runner := s.subagentRunner(r.Context(), sid)
	if runner == nil {
		http.Error(w, "subagent input unavailable", http.StatusServiceUnavailable)
		return
	}
	if !s.subagentNamed(sid, agentKey) {
		http.NotFound(w, r)
		return
	}
	var req runInputRequest
	if r.Body != nil {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	if !strings.EqualFold(strings.TrimSpace(req.Action), "edit_last") {
		http.Error(w, "unsupported action", http.StatusBadRequest)
		return
	}
	item, accepted := run.RecallSubagentInput(runner, sid, agentKey)
	s.publishSubagentPendingInputUpdated(r.Context(), sid, agentKey, runner)
	if !accepted {
		writeJSON(w, map[string]any{"accepted": false, "preview": subagentInputPreview(runner, sid, agentKey)})
		return
	}
	writeJSON(w, map[string]any{
		"accepted":       true,
		"message":        firstNonBlank(item.Display, item.Text),
		"attachments":    item.Attachments,
		"mention_images": item.MentionImages,
		"preview":        subagentInputPreview(runner, sid, agentKey),
	})
}

func (s *Server) handleSubagentInterruptSend(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	sid, agentKey, ok := s.subagentRoute(w, r)
	if !ok {
		return
	}
	runner := s.subagentRunner(r.Context(), sid)
	if runner == nil {
		http.Error(w, "subagent input unavailable", http.StatusServiceUnavailable)
		return
	}
	if !s.subagentNamed(sid, agentKey) {
		http.NotFound(w, r)
		return
	}
	interrupted := run.InterruptSubagentToSend(runner, sid, agentKey)
	writeJSON(w, map[string]any{"interrupted": interrupted})
}

// handleSubagentPause serves POST .../subagents/:agent/pause: the terminal's
// Ctrl+C in a subagent's view. The running attempt stops and the execution
// waits for the user's next message, which continues the same dispatch; the
// agent that dispatched it keeps waiting. paused is the engine's answer: false
// when nothing is running or the subagent already waits, which is the surface's
// cue that the next press stops it instead.
func (s *Server) handleSubagentPause(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	sid, agentKey, ok := s.subagentRoute(w, r)
	if !ok {
		return
	}
	runner := s.subagentRunner(r.Context(), sid)
	if runner == nil {
		http.Error(w, "subagent input unavailable", http.StatusServiceUnavailable)
		return
	}
	if !s.subagentNamed(sid, agentKey) {
		http.NotFound(w, r)
		return
	}
	writeJSON(w, map[string]any{"paused": run.PauseSubagent(runner, sid, agentKey)})
}

func (s *Server) handleSubagentContext(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	sid, agentKey, ok := s.subagentRoute(w, r)
	if !ok {
		return
	}
	runner := s.subagentRunner(r.Context(), sid)
	if runner == nil {
		http.Error(w, "context unavailable", http.StatusServiceUnavailable)
		return
	}
	workerSessionID, modelID, provider, model, used, budget, err := run.SubagentContextGauge(r.Context(), runner, sid, agentKey)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if s.Env.Tools() == nil {
		http.Error(w, "context unavailable", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(s.subagentContextBody(r.Context(), workerSessionID, modelID, provider, model, used, budget))
}

// subagentContextBody is /context for a subagent: the same report the
// conversation's own /context returns, fed the subagent's worker session, its
// model and its own occupancy, so the page draws it with the same component.
func (s *Server) subagentContextBody(ctx context.Context, workerSessionID, modelID, provider, model string, used int, budget state.TokenBudgetOptions) map[string]any {
	workerSessionID = strings.TrimSpace(workerSessionID)
	body := map[string]any{}
	var compactions []event.ContextCompactedPayload
	if s.RunRT != nil {
		read, err := turn.ConversationCompactions(ctx, s.RunRT, workerSessionID)
		if err == nil {
			compactions = read
		}
	}
	if st := s.Env.Tools(); st != nil {
		snapshot, ok := st.GetContextSnapshotForRun(workerSessionID, tool.RunIDFromContext(ctx), compactions)
		if ok && len(snapshot) > 0 {
			_ = json.Unmarshal(snapshot, &body)
			if body == nil {
				body = map[string]any{}
			}
		}
	}
	gauge := turn.ContextGaugeOf(modelID, provider, model, used, budget)
	body["model_context_tokens"] = gauge.WindowTokens
	body["available_window_tokens"] = gauge.WindowTokens
	// remaining_context_tokens keeps the snapshot's meaning — what is left — and
	// is only filled in when the snapshot carries none (plan 452). It used to be
	// overwritten with the used token count, so a consumer reading it as
	// remaining was handed the opposite of the truth.
	if _, present := body["remaining_context_tokens"]; !present {
		body["remaining_context_tokens"] = max(0, gauge.WindowTokens-gauge.UsedTokens)
	}
	body["percent_left"] = gauge.PercentLeft
	if s.Sessions != nil {
		if boundaryID, part, err := s.Sessions.LatestCompactBoundary(ctx, workerSessionID); err == nil && boundaryID > 0 {
			body["window_number"] = part.WindowNumber
			body["active_boundary_id"] = strings.TrimSpace(formatOptionalBoundaryRowID(boundaryID))
			body["active_window_id"] = strings.TrimSpace(part.WindowID)
		}
	}
	if timeline, ok := body["context_timeline"].([]any); ok && len(timeline) > 0 {
		body["compact_audit"] = map[string]any{
			"session_id": workerSessionID,
			"run_id":     tool.RunIDFromContext(ctx),
			"timeline":   timeline,
		}
		body["compact_diff"] = buildCompactDiff(timeline)
	}
	if spills, ok := body["tool_result_spills"].([]any); ok {
		body["tool_result_spill_count"] = len(spills)
	}
	return body
}

func (s *Server) handleSubagentBudget(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	sid, agentKey, ok := s.subagentRoute(w, r)
	if !ok {
		return
	}
	runner := s.subagentRunner(r.Context(), sid)
	if runner == nil {
		http.Error(w, "budget unavailable", http.StatusServiceUnavailable)
		return
	}
	payload, ok := run.SubagentContextBudget(r.Context(), runner, sid, agentKey)
	if !ok {
		http.NotFound(w, r)
		return
	}
	writeJSON(w, payload)
}

// rewindStore assembles the shared rewind engine's dependencies for one
// request: the conversation store, the run store for the busy check, and the
// tool state whose snapshot writer saves a rewind's undo copies.
func (s *Server) rewindStore() *turn.RewindStore {
	if s == nil || s.Sessions == nil {
		return nil
	}
	var snap turn.SnapshotWriter
	if s.Env != nil && s.Env.Tools() != nil {
		snap = s.Env.Tools()
	}
	return &turn.RewindStore{Store: s.Sessions, Runs: s.RunRT, Snap: snap}
}

// rewindRoute resolves the session id and ownership every rewind route needs.
func (s *Server) rewindRoute(w http.ResponseWriter, r *http.Request) (string, bool) {
	sid := strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id"))
	if sid == "" {
		http.NotFound(w, r)
		return "", false
	}
	owned, err := s.sessionOwned(r.Context(), sid)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return "", false
	}
	if !owned {
		http.NotFound(w, r)
		return "", false
	}
	return sid, true
}

func (s *Server) handleSessionRewindPreview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	store := s.rewindStore()
	if store == nil {
		http.Error(w, "rewind unavailable", http.StatusServiceUnavailable)
		return
	}
	sid, ok := s.rewindRoute(w, r)
	if !ok {
		return
	}
	messageID, _ := strconv.ParseInt(strings.TrimSpace(r.URL.Query().Get("message_id")), 10, 64)
	preview, err := turn.PreviewRewind(r.Context(), store, sid, messageID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, preview)
}

type rewindRequest struct {
	MessageID int64    `json:"message_id"`
	Mode      string   `json:"mode"`
	KeepPaths []string `json:"keep_paths"`
}

func (s *Server) handleSessionRewind(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	store := s.rewindStore()
	if store == nil {
		http.Error(w, "rewind unavailable", http.StatusServiceUnavailable)
		return
	}
	sid, ok := s.rewindRoute(w, r)
	if !ok {
		return
	}
	var req rewindRequest
	if r.Body != nil {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	result, err := turn.Rewind(r.Context(), store, sid, req.MessageID, req.Mode, req.KeepPaths)
	if errors.Is(err, turn.ErrRewindBusy) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": "session_busy"})
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, result)
}

func (s *Server) handleSessionRewindUndo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	store := s.rewindStore()
	if store == nil {
		http.Error(w, "rewind unavailable", http.StatusServiceUnavailable)
		return
	}
	sid, ok := s.rewindRoute(w, r)
	if !ok {
		return
	}
	if err := turn.UndoRewind(r.Context(), store, sid); err != nil {
		if errors.Is(err, turn.ErrNoPendingRewind) {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"status": "ok"})
}

func (s *Server) handleSessionFileChanges(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	store := s.rewindStore()
	if store == nil {
		http.Error(w, "file changes unavailable", http.StatusServiceUnavailable)
		return
	}
	sid, ok := s.rewindRoute(w, r)
	if !ok {
		return
	}
	files, err := turn.SessionFileChanges(r.Context(), store, sid)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"files": files})
}

func (s *Server) handleSessionFileChangesRevert(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	store := s.rewindStore()
	if store == nil {
		http.Error(w, "file changes unavailable", http.StatusServiceUnavailable)
		return
	}
	sid, ok := s.rewindRoute(w, r)
	if !ok {
		return
	}
	var req struct {
		Path string `json:"path"`
	}
	if r.Body != nil {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	if err := turn.RevertFile(r.Context(), store, sid, req.Path); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"status": "ok"})
}

func (s *Server) handleSessionFileChangesDiff(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	store := s.rewindStore()
	if store == nil {
		http.Error(w, "file changes unavailable", http.StatusServiceUnavailable)
		return
	}
	sid, ok := s.rewindRoute(w, r)
	if !ok {
		return
	}
	path := strings.TrimSpace(r.URL.Query().Get("path"))
	diff, err := turn.FileChangeDiff(r.Context(), store, sid, path)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"path": path, "diff": diff})
}

func (s *Server) handleSessionToolAudit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	if s.RunRT == nil {
		http.Error(w, "runrt disabled", http.StatusServiceUnavailable)
		return
	}
	sid := ParamsFromContext(r.Context()).ByName("id")
	if strings.TrimSpace(sid) == "" {
		http.NotFound(w, r)
		return
	}
	owned, ownershipErr := s.sessionOwned(r.Context(), sid)
	if ownershipErr != nil {
		http.Error(w, ownershipErr.Error(), http.StatusInternalServerError)
		return
	}
	if !owned {
		http.NotFound(w, r)
		return
	}
	limit := 200
	if v := strings.TrimSpace(r.URL.Query().Get("limit")); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			limit = n
		}
	}
	rows, err := s.RunRT.ListSessionToolCalls(r.Context(), sid,
		r.URL.Query().Get("run_id"), r.URL.Query().Get("tool_name"), limit)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(rows)
}

func (s *Server) handleSessionCostSummary(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	if s.RunRT == nil {
		http.Error(w, "runrt disabled", http.StatusServiceUnavailable)
		return
	}
	sid := ParamsFromContext(r.Context()).ByName("id")
	if strings.TrimSpace(sid) == "" {
		http.NotFound(w, r)
		return
	}
	owned, ownershipErr := s.sessionOwned(r.Context(), sid)
	if ownershipErr != nil {
		http.Error(w, ownershipErr.Error(), http.StatusInternalServerError)
		return
	}
	if !owned {
		http.NotFound(w, r)
		return
	}
	byTool, total, err := s.RunRT.CountSessionToolCalls(r.Context(), sid)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	usage, err := s.RunRT.SessionUsageForSession(r.Context(), sid)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// What the session spent, in the same figures /status reports: the
	// requests' input and output, the cache split and its hit rate, and the
	// tool calls made. The output rate comes from the same paired query and
	// the same algorithm /status uses, so the two surfaces cannot disagree.
	totals := turn.SessionUsageTotalsOf(usage)
	var rate float64
	var generationMs int64
	if tokens, ms, rerr := s.RunRT.SessionOutputRate(r.Context(), sid); rerr == nil {
		generationMs = ms
		rate = turn.OutputTokensPerSecond(tokens, ms)
	}
	// The latest turn's attempt ledger (plan 165 prototype): every physical
	// model request its run made, failures and the settling attempt alike, so
	// "how many times did this answer try" outlives the stream that showed
	// it. The tree includes the subagents' runs; each row's run_id names
	// whose request it was.
	attempts := []state.LLMAttempt{}
	if rows, aerr := s.RunRT.LatestPrimaryRunTreeAttempts(r.Context(), sid, 200); aerr != nil {
		http.Error(w, aerr.Error(), http.StatusInternalServerError)
		return
	} else if len(rows) > 0 {
		attempts = rows
	}
	writeJSON(w, map[string]any{
		"session_id":               sid,
		"input_tokens":             totals.InputTokens,
		"output_tokens":            totals.OutputTokens,
		"cache_read":               totals.CacheRead,
		"cache_written":            totals.CacheWritten,
		"uncached":                 totals.Uncached,
		"requests":                 totals.Requests,
		"cache_hit_percent":        totals.CacheHitPercent,
		"output_tokens_per_second": rate,
		"generation_ms":            generationMs,
		"tool_calls":               total,
		"by_tool":                  byTool,
		"attempts":                 attempts,
	})
}

func (s *Server) handleSessionSubagentHistory(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	sid := ParamsFromContext(r.Context()).ByName("id")
	if strings.TrimSpace(sid) == "" {
		http.NotFound(w, r)
		return
	}
	owned, ownershipErr := s.sessionOwned(r.Context(), sid)
	if ownershipErr != nil {
		http.Error(w, ownershipErr.Error(), http.StatusInternalServerError)
		return
	}
	if !owned {
		http.NotFound(w, r)
		return
	}
	out := []agent.HistoryEntry{}
	if s.Core != nil {
		records, err := s.Core.ListSubagentHistory(turn.SubagentHistoryQuery{
			SessionID: sid,
			// This endpoint is the compatibility source for sessions created
			// before the canonical paged event log. Returning only the newest
			// 200 made older cards permanently unreachable after a refresh.
			Limit: -1,
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		out = records
	} else {
		records, err := agent.ListMerged(s.stateRoot(), agent.Query{
			SessionID: sid,
			Limit:     -1,
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		out = records
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"session_id": sid,
		"records":    out,
	})
}

func (s *Server) handleRunSubagents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	runID := strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id"))
	if runID == "" {
		http.NotFound(w, r)
		return
	}
	if s.RunRT != nil {
		rn, runErr := s.RunRT.GetRun(r.Context(), runID)
		if runErr != nil || rn == nil {
			http.NotFound(w, r)
			return
		}
		owned, ownershipErr := s.sessionOwned(r.Context(), rn.SessionID)
		if ownershipErr != nil {
			http.Error(w, ownershipErr.Error(), http.StatusInternalServerError)
			return
		}
		if !owned {
			http.NotFound(w, r)
			return
		}
	}
	limit := 200
	if v := strings.TrimSpace(r.URL.Query().Get("limit")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
		}
	}
	statuses := parseRunStatusFilter(r.URL.Query().Get("status"))
	if s.Core != nil {
		listing, err := s.Core.ListRunSubagents(r.Context(), runID, limit, statuses...)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"run_id":  runID,
			"runs":    listing.Runs,
			"records": listing.Records,
		})
		return
	}
	runs := []state.Run{}
	if s.RunRT != nil {
		list, err := s.RunRT.ListChildRuns(r.Context(), runID, limit, statuses...)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		runs = list
	}
	records, err := agent.ListMerged(s.stateRoot(), agent.Query{
		ParentRunID: runID,
		Limit:       limit,
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"run_id":  runID,
		"runs":    runs,
		"records": records,
	})
}

func parseRunStatusFilter(raw string) []state.RunStatus {
	parts := strings.Split(strings.TrimSpace(raw), ",")
	out := make([]state.RunStatus, 0, len(parts))
	for _, part := range parts {
		switch st := state.RunStatus(strings.TrimSpace(part)); st {
		case state.RunStatusRunning, state.RunStatusWaitingAction, state.RunStatusDone, state.RunStatusFailed, state.RunStatusCancelled:
			out = append(out, st)
		}
	}
	return out
}

func (s *Server) handleRunEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	runID := strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id"))
	if runID == "" {
		http.NotFound(w, r)
		return
	}
	if s.RunRT != nil {
		rn, runErr := s.RunRT.GetRun(r.Context(), runID)
		if runErr != nil || rn == nil {
			http.NotFound(w, r)
			return
		}
		owned, ownershipErr := s.sessionOwned(r.Context(), rn.SessionID)
		if ownershipErr != nil {
			http.Error(w, ownershipErr.Error(), http.StatusInternalServerError)
			return
		}
		if !owned {
			http.NotFound(w, r)
			return
		}
	}
	limit := 500
	if v := strings.TrimSpace(r.URL.Query().Get("limit")); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			limit = n
		}
	}
	if s.Core == nil {
		http.Error(w, "run events unavailable", http.StatusServiceUnavailable)
		return
	}
	events, err := s.Core.ListRunEvents(r.Context(), runID, limit)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	sessionID := ""
	if len(events) > 0 {
		sessionID = events[0].SessionID
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"run_id":     runID,
		"session_id": sessionID,
		"events":     events,
	})
}

func (s *Server) handleActions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	if s.Actions == nil {
		_ = json.NewEncoder(w).Encode([]any{})
		return
	}
	st := strings.TrimSpace(r.URL.Query().Get("status"))
	limit := 500
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if n, parseErr := strconv.Atoi(raw); parseErr == nil && n > 0 {
			limit = min(n, 5000)
		}
	}
	sessionFilter := strings.TrimSpace(r.URL.Query().Get("session_id"))
	agentFilter := strings.TrimSpace(r.URL.Query().Get("agent_id"))
	if sessionFilter != "" && s.Sessions != nil {
		owned, ownershipErr := s.Sessions.HasSession(r.Context(), sessionFilter)
		if ownershipErr != nil {
			http.Error(w, ownershipErr.Error(), http.StatusInternalServerError)
			return
		}
		if !owned {
			http.NotFound(w, r)
			return
		}
	}
	// One tenant-scoped query: this server's sessions store names the primary
	// agent whose conversations the list may show, and the query narrows to
	// the requested conversation and status inside the database.
	agentID := ""
	if s.Sessions != nil {
		agentID = s.Sessions.AgentID()
	}
	list, err := s.Actions.List(r.Context(), agentID, state.ActionFilter{SessionID: sessionFilter, Status: st, Requester: agentFilter}, limit)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	rows := make([]actionListRow, 0, len(list))
	for i := range list {
		rows = append(rows, s.actionListRow(r.Context(), list[i]))
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(rows)
}

type actionListRow struct {
	state.Action
	PermissionSuggestion map[string]any `json:"permission_suggestion,omitempty"`
	// AgentID and SubagentType name the worker that raised this approval when a
	// subagent did. Several fanout children can be waiting on the same person at
	// once, so the row has to say which one is blocked rather than leaving them
	// to guess from the command.
	AgentID      string `json:"agent_id,omitempty"`
	SubagentType string `json:"subagent_type,omitempty"`
}

func (s *Server) actionListRow(ctx context.Context, a state.Action) actionListRow {
	row := actionListRow{Action: a}
	if sugg := s.actionPermissionSuggestion(ctx, a); len(sugg) > 0 {
		row.PermissionSuggestion = sugg
	}
	row.AgentID, row.SubagentType = turn.ActionSubagent(&a)
	return row
}

func (s *Server) actionPermissionSuggestion(ctx context.Context, a state.Action) map[string]any {
	kind := strings.TrimSpace(a.Kind)
	if kind == "" {
		return nil
	}
	base := approvalWSData(s.sessionPermissions(ctx, a.SessionID), a.SessionID, a.ID, kind, kind, a.PayloadJSON)
	raw, _ := base["permission_suggestion"].(map[string]any)
	return raw
}

func (s *Server) handleActionsAsk(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	if s.Actions == nil {
		http.Error(w, "actions disabled", http.StatusServiceUnavailable)
		return
	}
	var form state.AskForm
	if err := json.NewDecoder(r.Body).Decode(&form); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(form.SessionID) == "" {
		http.Error(w, "session_id is required to ask a question", http.StatusBadRequest)
		return
	}
	owned, ownershipErr := s.sessionOwned(r.Context(), form.SessionID)
	if ownershipErr != nil {
		http.Error(w, ownershipErr.Error(), http.StatusInternalServerError)
		return
	}
	if !owned {
		http.NotFound(w, r)
		return
	}
	a, err := s.Actions.CreateAsk(r.Context(), form)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(a)
}

func (s *Server) handleActionsAnswer(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	if s.Actions == nil {
		http.Error(w, "actions disabled", http.StatusServiceUnavailable)
		return
	}
	id := ParamsFromContext(r.Context()).ByName("id")
	if strings.TrimSpace(id) == "" {
		http.NotFound(w, r)
		return
	}
	var ans state.AskAnswer
	if err := json.NewDecoder(r.Body).Decode(&ans); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	raw, err := json.Marshal(ans)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	err = s.resolveGatewayApproval(r.Context(), id, turn.ApprovalReply{AskAnswerJSON: string(raw)})
	if err != nil {
		if errors.Is(err, turn.ErrApprovalConflict) {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		if errors.Is(err, state.ErrRunNotFound) || errors.Is(err, state.ErrActionNotFound) {
			http.NotFound(w, r)
			return
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	a, err := s.Actions.Get(r.Context(), id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(a)
}

func (s *Server) handleActionsApprove(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	if s.Actions == nil {
		http.Error(w, "actions disabled", http.StatusServiceUnavailable)
		return
	}
	id := ParamsFromContext(r.Context()).ByName("id")
	if strings.TrimSpace(id) == "" {
		http.NotFound(w, r)
		return
	}
	var body struct {
		Reason                     string                             `json:"reason"`
		Update                     *safety.PermissionUpdate           `json:"update,omitempty"`
		ClearContext               bool                               `json:"clear_context,omitempty"`
		PlanOnly                   bool                               `json:"plan_only,omitempty"`
		Decision                   string                             `json:"decision,omitempty"`
		ExecPolicyAmendment        safety.ExecPolicyAmendment         `json:"execpolicy_amendment,omitempty"`
		RequestPermissionsResponse *safety.RequestPermissionsResponse `json:"request_permissions_response,omitempty"`
		HandOffModel               *struct {
			ID       string `json:"id"`
			Provider string `json:"provider"`
			Model    string `json:"model"`
			Effort   string `json:"effort,omitempty"`
		} `json:"hand_off_model,omitempty"`
	}
	decoder := json.NewDecoder(r.Body)
	decodeErr := decoder.Decode(&body)
	if decodeErr != nil && !errors.Is(decodeErr, io.EOF) {
		http.Error(w, decodeErr.Error(), http.StatusBadRequest)
		return
	}
	if decodeErr == nil {
		var trailing json.RawMessage
		if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
			http.Error(w, "approval request must contain exactly one JSON value", http.StatusBadRequest)
			return
		}
	}
	decision := strings.ToLower(strings.TrimSpace(body.Decision))
	if decision == "" {
		decision = "accept"
	}
	reply := turn.ApprovalReply{
		Choice: decision, Exec: body.ExecPolicyAmendment,
		Permissions: body.RequestPermissionsResponse, Update: body.Update, Reason: body.Reason, ClearContext: body.ClearContext, PlanOnly: body.PlanOnly,
	}
	// A hand-off is validated against the gate before it resolves anything: the row must still be offered (a model that is not the conversation's own), exactly as the terminal's picker offers it.
	if body.HandOffModel != nil {
		act, err := s.Actions.Get(r.Context(), id)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		req, err := s.approvalGate().Pending(r.Context(), strings.TrimSpace(act.SessionID))
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if req == nil || !req.HandOffAvailable {
			http.Error(w, "hand off needs another configured model", http.StatusBadRequest)
			return
		}
		allowed := false
		effort := strings.ToLower(strings.TrimSpace(body.HandOffModel.Effort))
		for _, option := range req.PlanReviewModels {
			if option.MatchesSelection(body.HandOffModel.ID, body.HandOffModel.Provider, body.HandOffModel.Model) {
				// The level is validated against the row the request names, not
				// against a global scale: a level this row does not offer is a
				// request the picker could never have made.
				if effort != "" && !effortOffered(option.Efforts, effort) {
					http.Error(w, "reasoning effort is not offered for this model", http.StatusBadRequest)
					return
				}
				allowed = true
				break
			}
		}
		if !allowed {
			http.Error(w, "the model is not configured for this session", http.StatusBadRequest)
			return
		}
		reply.HandOffModel = &turn.Model{
			ID:       strings.TrimSpace(body.HandOffModel.ID),
			Provider: strings.TrimSpace(body.HandOffModel.Provider),
			Model:    strings.TrimSpace(body.HandOffModel.Model),
			Effort:   effort,
		}
	}
	err := s.resolveGatewayApproval(r.Context(), id, reply)
	if err != nil {
		if errors.Is(err, turn.ErrApprovalConflict) {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		if errors.Is(err, state.ErrNotPending) {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		if errors.Is(err, state.ErrRunNotFound) || errors.Is(err, state.ErrActionNotFound) {
			http.NotFound(w, r)
			return
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	a, err := s.Actions.Get(r.Context(), id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(a)
}

// handleSessionApprovalRequest answers "what is this session parked on" with
// the typed approval request the web's exit-plan card is drawn from — the
// same request the TUI's overlay is prompted with, plan text, review models
// and collected reviews included. Nothing parked is not an error: 204.
func (s *Server) handleSessionApprovalRequest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	sid := strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id"))
	if sid == "" {
		http.NotFound(w, r)
		return
	}
	owned, ownershipErr := s.sessionOwned(r.Context(), sid)
	if ownershipErr != nil {
		http.Error(w, ownershipErr.Error(), http.StatusInternalServerError)
		return
	}
	if !owned {
		http.NotFound(w, r)
		return
	}
	req, err := s.approvalGate().Pending(r.Context(), sid)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if req == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	// The plan the gate is asking about, resolved by ownership from the same
	// store the gate reads: the card shows the document itself — a set's phases
	// concatenated — never a pointer to it, and never the shared README index.
	planText := req.PlanText
	if strings.TrimSpace(planText) == "" {
		planText = state.PlanSetForSession(s.sessionProjectRoot(r.Context(), sid), s.stateRoot(), sid).Document()
	}
	models := make([]planReviewModelWire, 0, len(req.PlanReviewModels))
	for _, option := range req.PlanReviewModels {
		models = append(models, planReviewModelWire{
			ID:       option.ID,
			Provider: option.Provider, Model: option.Model, ModelName: option.ModelName, Current: option.Current,
			CatalogProvider: option.CatalogProvider,
			Label:           llm.FormatRowModelDisplay(option.Provider, option.Model, option.CatalogProvider),
			Preferred:       option.Preferred,
			Endpoint:        option.Endpoint,
			Efforts:         option.Efforts, DefaultEffort: option.DefaultEffort,
		})
	}
	reviews := make([]planReviewNoteWire, 0, len(req.PlanReviews))
	for _, note := range req.PlanReviews {
		reviews = append(reviews, planReviewNoteWire{
			Provider: note.Provider, Model: note.Model, ModelName: note.ModelName, Text: note.Text, DurationMs: note.Duration.Milliseconds(),
			CatalogProvider: note.CatalogProvider,
			Label:           llm.FormatRowModelDisplay(note.Provider, note.Model, note.CatalogProvider),
		})
	}
	out := sessionApprovalRequestWire{
		ActionID: req.ActionID, Kind: req.ActionKind, ToolName: req.ToolName,
		PlanText: planText, PlanReviewModels: models, PlanReviews: reviews,
		HandOffAvailable: req.HandOffAvailable,
	}
	if v := req.LatestReviewVerdict; v != nil {
		out.LatestReviewVerdict = &planReviewVerdictWire{
			Provider: v.Provider, Model: v.Model, ModelName: v.ModelName, Line: v.Line,
			CatalogProvider: v.CatalogProvider,
			Label:           llm.FormatRowModelDisplay(v.Provider, v.Model, v.CatalogProvider),
		}
	}
	if prev := req.PreviousPlanReview; prev != nil {
		out.PreviousPlanReview = &previousPlanReviewWire{
			ReviewID: prev.ReviewID, AgentID: prev.AgentID,
			Model: planReviewModelWire{
				ID: prev.Model.ID, Provider: prev.Model.Provider, Model: prev.Model.Model, ModelName: prev.Model.ModelName,
				CatalogProvider: prev.Model.CatalogProvider,
				Label:           llm.FormatRowModelDisplay(prev.Model.Provider, prev.Model.Model, prev.Model.CatalogProvider),
				Current:         prev.Model.Current, Endpoint: prev.Model.Endpoint,
				Efforts: prev.Model.Efforts, DefaultEffort: prev.Model.DefaultEffort,
			},
		}
	}
	// A review in flight is a fact of the conversation's events, the only
	// source every surface and every replica can agree on without sharing
	// memory: a started review whose closing event has not arrived.
	if active, open := turn.ActivePlanReview(r.Context(), s.RunRT, sid, req.ActionID); open {
		out.PlanReviewActive = &planReviewInFlightWire{
			ReviewID: active.ReviewID, Provider: active.Provider, Model: active.Model, ModelName: active.ModelName,
			CatalogProvider: active.CatalogProvider,
			Label:           llm.FormatRowModelDisplay(active.Provider, active.Model, active.CatalogProvider),
			AgentID:         active.AgentID,
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}

// The approval-request wire shapes: the card reads these fields alone, in the
// snake_case the gateway's API speaks, with durations in milliseconds.
type sessionApprovalRequestWire struct {
	ActionID           string                  `json:"action_id"`
	Kind               string                  `json:"kind"`
	ToolName           string                  `json:"tool_name"`
	PlanText           string                  `json:"plan_text"`
	PlanReviewModels   []planReviewModelWire   `json:"plan_review_models"`
	PlanReviews        []planReviewNoteWire    `json:"plan_reviews"`
	PlanReviewActive   *planReviewInFlightWire `json:"plan_review_active"`
	PreviousPlanReview *previousPlanReviewWire `json:"previous_plan_review"`
	// LatestReviewVerdict is the conclusion line of the review a re-submitted
	// plan answers, when that approval collected no review of its own.
	LatestReviewVerdict *planReviewVerdictWire `json:"latest_review_verdict,omitempty"`
	HandOffAvailable    bool                   `json:"hand_off_available"`
}

// previousPlanReviewWire is the review a "review it again" would continue:
// the review it names and the model that ran it. The task id stays off the
// wire — the engine resolves the reviewer from the review id alone.
type previousPlanReviewWire struct {
	ReviewID string              `json:"review_id"`
	AgentID  string              `json:"agent_id,omitempty"`
	Model    planReviewModelWire `json:"model"`
}

type planReviewModelWire struct {
	// ID names the configured row this offer is, and Endpoint where its
	// requests go: two rows of one provider/model differ by these alone, so a
	// card that shows neither offers two identical buttons.
	ID        string `json:"id,omitempty"`
	Provider  string `json:"provider"`
	Model     string `json:"model"`
	ModelName string `json:"model_name,omitempty"`
	// CatalogProvider is the provider whose data describes the row, for a
	// custom row, and Label the reviewer as one line, named by it: a page
	// shows Label, and joins provider and model itself only without one
	// (owner 2026-12-14).
	CatalogProvider string `json:"catalog_provider,omitempty"`
	Label           string `json:"label,omitempty"`
	Current         bool   `json:"current,omitempty"`
	Endpoint        string `json:"endpoint,omitempty"`
	// Efforts and DefaultEffort are the row's thinking levels and the one it
	// is configured with: the card's second screen offers them, and the one
	// matching DefaultEffort opens with the setting gear. Absent for a row
	// that offers none, which is what closes the picker on the model alone.
	Efforts       []string `json:"efforts,omitempty"`
	DefaultEffort string   `json:"default_effort,omitempty"`
	// Preferred marks the reviewer the install configured
	// (agents.plan_reviewer): the card opens its picker on that row, the way
	// the terminal's cursor does. At most one offer carries it, and none does
	// when the setting names no row of the table (plan 320).
	Preferred bool `json:"preferred,omitempty"`
}

type planReviewNoteWire struct {
	Provider   string `json:"provider"`
	Model      string `json:"model"`
	ModelName  string `json:"model_name,omitempty"`
	Text       string `json:"text"`
	DurationMs int64  `json:"duration_ms,omitempty"`
	// CatalogProvider is the provider whose data describes the reviewer's
	// row; Label names the reviewer as one line (owner 2026-12-14).
	CatalogProvider string `json:"catalog_provider,omitempty"`
	Label           string `json:"label,omitempty"`
}

// planReviewVerdictWire is the latest completed review's conclusion line,
// shown on a re-submitted approval; absent when there is none.
type planReviewVerdictWire struct {
	Provider  string `json:"provider"`
	Model     string `json:"model"`
	ModelName string `json:"model_name,omitempty"`
	Line      string `json:"line"`
	// CatalogProvider is the provider whose data describes the reviewer's
	// row; Label names the reviewer as one line (owner 2026-12-14).
	CatalogProvider string `json:"catalog_provider,omitempty"`
	Label           string `json:"label,omitempty"`
}

type planReviewInFlightWire struct {
	ReviewID  string `json:"review_id"`
	Provider  string `json:"provider,omitempty"`
	Model     string `json:"model"`
	ModelName string `json:"model_name,omitempty"`
	AgentID   string `json:"agent_id,omitempty"`
	// CatalogProvider is the provider whose data describes the reviewer's
	// row; Label names the reviewer as one line (owner 2026-12-14).
	CatalogProvider string `json:"catalog_provider,omitempty"`
	Label           string `json:"label,omitempty"`
}

// effortOffered reports whether a row offers one thinking level. Both sides are
// lower-cased and trimmed because the catalog's ids are lower case while a
// request's may not be, and because pkg/config's WithReasoningEffort normalizes
// the value the same way before it reaches a client.
func effortOffered(efforts []string, want string) bool {
	for _, e := range efforts {
		if strings.ToLower(strings.TrimSpace(e)) == want {
			return true
		}
	}
	return false
}

// handleActionPlanReview starts one second-opinion review of a parked
// exit-plan approval, in the background, through the same shared flow the
// TUI's overlay uses. The request is accepted before the review runs: the
// review's own events are its progress and its result, on the conversation.
func (s *Server) handleActionPlanReview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	if s.Actions == nil {
		http.Error(w, "actions disabled", http.StatusServiceUnavailable)
		return
	}
	id := strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id"))
	if id == "" {
		http.NotFound(w, r)
		return
	}
	var body struct {
		// ModelID names the configured row the user picked; a client that
		// predates ids sends the pair alone, which resolves to its first row.
		ModelID  string `json:"model_id"`
		Provider string `json:"provider"`
		Model    string `json:"model"`
		// Effort is the thinking level the user picked after the model: absent
		// (or empty) leaves the row's own configuration in charge. A pointer so
		// "not sent" and "sent empty" are the same thing, as they are for the
		// pair above.
		Effort *string `json:"effort,omitempty"`
		// Again asks the previous review's own subagent to look at the revised
		// plan (语义 6): the model fields are ignored — the reviewer that ran
		// the first review runs this one, in its own conversation.
		Again bool `json:"again,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	act, err := s.Actions.Get(r.Context(), id)
	if err != nil {
		if errors.Is(err, state.ErrActionNotFound) {
			http.NotFound(w, r)
			return
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if act == nil || act.Status != state.ActionPending || !strings.EqualFold(strings.TrimSpace(act.Kind), "exit_plan_mode") {
		http.Error(w, "plan review requires a pending exit_plan_mode approval", http.StatusBadRequest)
		return
	}
	sid := strings.TrimSpace(act.SessionID)
	if sid != "" {
		owned, ownershipErr := s.sessionOwned(r.Context(), sid)
		if ownershipErr != nil {
			http.Error(w, ownershipErr.Error(), http.StatusInternalServerError)
			return
		}
		if !owned {
			http.NotFound(w, r)
			return
		}
	}
	// "Review it again" continues the previous review in its own subagent
	// conversation: the reviewer that ran it stays, and the gate — not the
	// request body — says which review that is, so a stale page cannot
	// continue the wrong one.
	var again *turn.PlanReviewAgain
	var req *turn.ToolApprovalRequest
	if body.Again {
		pending, err := s.approvalGate().Pending(r.Context(), sid)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		req = pending
		if req == nil || req.PreviousPlanReview == nil {
			http.Error(w, "there is no earlier review to continue", http.StatusBadRequest)
			return
		}
		again = &req.PreviousPlanReview.PlanReviewAgain
	}
	// The model must be one the session is configured with: a reviewer has to
	// run on credentials the session already has. An again-request runs on the
	// previous review's model — the reviewer that wrote it continues it.
	model := turn.Model{ID: strings.TrimSpace(body.ModelID), Provider: strings.TrimSpace(body.Provider), Model: strings.TrimSpace(body.Model)}
	if body.Effort != nil {
		model.Effort = strings.ToLower(strings.TrimSpace(*body.Effort))
	}
	if again != nil && req.PreviousPlanReview != nil {
		// A continuation carries the reviewer, not the request's fields: the
		// level the body names is ignored here exactly as its pair is.
		model = turn.Model{
			ID:       req.PreviousPlanReview.Model.ID,
			Provider: req.PreviousPlanReview.Model.Provider,
			Model:    req.PreviousPlanReview.Model.Model,
		}
	}
	allowed := false
	for _, option := range s.approvalGate().ReviewModels(sid) {
		if option.MatchesSelection(model.ID, model.Provider, model.Model) {
			// The level is checked against the row that matched, not a global
			// scale: the picker only ever offers this row's own levels.
			if model.Effort != "" && !effortOffered(option.Efforts, model.Effort) {
				http.Error(w, "reasoning effort is not offered for this model", http.StatusBadRequest)
				return
			}
			// The data provider comes from the offer that matched, never from
			// the request: it is what the review's cards and events name the
			// reviewer by (owner 2026-12-14).
			model.CatalogProvider = strings.TrimSpace(option.CatalogProvider)
			allowed = true
			break
		}
	}
	if !allowed {
		http.Error(w, "the model is not configured for this session", http.StatusBadRequest)
		return
	}
	runID := ""
	if s.RunRT != nil {
		runID, _, _ = s.RunRT.FindRunByAction(r.Context(), id)
	}
	// The review's tool steps and its own tool approvals flow through the same
	// detached seams a resumed gateway run uses, so the reviewer's cards and
	// gates reach every page watching the conversation.
	detached := s.withDetachedGatewayApprovalHooks(
		process.AgentContextForProject(context.Background(), s.stateRoot(), sid, s.sessionProjectKey(context.Background(), sid), s.sessionProjectRoot(context.Background(), sid)), sid, runID,
	)
	review := turn.PlanReviewRun{
		ActionID: id, Model: model, SessionID: sid, RunID: runID,
		StateRoot: s.stateRoot(), ProjectRoot: s.sessionProjectRoot(context.Background(), sid),
		Again: again,
		Reviewer: &process.PlanReviewer{
			Runner: s.Runner, Model: model, Config: s.modelConfig(),
			StepHook: tool.StepHookFromContext(detached, nil),
			Approve:  tool.SubagentApprovalHookFromContext(detached, nil),
		},
		Publish: func(ctx context.Context, evt event.RunEvent) error {
			bus := s.RunEvents()
			if bus == nil {
				return nil
			}
			return bus.Publish(ctx, evt)
		},
	}
	go func() {
		if err := turn.RunPlanReview(detached, review); err != nil {
			return
		}
		s.deliverGatewayPlanReview(detached, id)
	}()
	w.WriteHeader(http.StatusAccepted)
}

// deliverGatewayPlanReview hands a finished review to the planning model on
// the web's path: the approval closes as the marker denial, the resolution
// event lands on the conversation, and the denied resume — the same resume a
// user's deny dispatches — carries the review into the parked run. An
// approval the user already decided on reports ErrNotPending and the delivery
// stops there: the user's decision keeps the last word.
func (s *Server) deliverGatewayPlanReview(ctx context.Context, actionID string) {
	if s == nil || s.Actions == nil {
		return
	}
	act, err := turn.DeliverPlanReview(ctx, s.Actions, actionID)
	if errors.Is(err, state.ErrNotPending) {
		// ErrNotPending is the race the user won: their decision stands.
		return
	}
	if err != nil || act == nil {
		slog.Error("deliver plan review to planner failed",
			"action_id", actionID, "err", err)
		return
	}
	sid := strings.TrimSpace(act.SessionID)
	runID := ""
	if s.RunRT != nil {
		runID, _, _ = s.RunRT.FindRunByAction(ctx, act.ID)
	}
	agentID, subagentType := turn.ActionSubagent(act)
	_ = s.RunEvents().Publish(ctx, event.NewRunEvent(
		"approval-resolved:"+act.ID+":"+string(act.Status), runID, sid,
		event.RunEventApprovalResolved, event.ApprovalResolvedPayload{
			ActionID: act.ID, ActionKind: act.Kind, Decision: string(act.Status),
			Reason: act.Error, AgentID: agentID, SubagentType: subagentType,
		}, time.Now(),
	))
	go s.resumeGatewayRun(act.ID, false)
}

// cancelInFlightPlanReview stops the review an exit-plan approval is still
// waiting on: approving the plan ends the second opinion, because its result
// has no decision left to inform. Best-effort by design — a review that
// finishes first delivers against a closed gate and the delivery stops there.
func (s *Server) cancelInFlightPlanReview(ctx context.Context, sessionID, actionID string) {
	if s == nil || s.RunRT == nil {
		return
	}
	open, ok := turn.ActivePlanReview(ctx, s.RunRT, sessionID, actionID)
	if !ok || strings.TrimSpace(open.AgentID) == "" {
		return
	}
	if _, err := s.cancelSubagent(open.AgentID); err != nil {
		slog.Error("cancel in-flight plan review", "action_id", actionID, "agent_id", open.AgentID, "err", err)
	}
}

func (s *Server) clearContextForAction(ctx context.Context, actionID string) {
	if s.Actions == nil {
		return
	}
	act, err := s.Actions.Get(ctx, actionID)
	if err != nil || act == nil || strings.TrimSpace(act.PayloadJSON) == "" {
		return
	}
	var p struct {
		SessionID string `json:"session_id"`
	}
	if json.Unmarshal([]byte(act.PayloadJSON), &p) != nil {
		return
	}
	sid := strings.TrimSpace(p.SessionID)
	if sid == "" {
		return
	}
	if s.Sessions != nil {
		_, _ = s.Sessions.SetSessionContextResetToLatest(ctx, sid)
	}
}

func (s *Server) handleActionsDeny(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	if s.Actions == nil {
		http.Error(w, "actions disabled", http.StatusServiceUnavailable)
		return
	}
	id := ParamsFromContext(r.Context()).ByName("id")
	if strings.TrimSpace(id) == "" {
		http.NotFound(w, r)
		return
	}
	var body struct {
		Reason string `json:"reason"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	err := s.resolveGatewayApproval(r.Context(), id, turn.ApprovalReply{Choice: "deny", Reason: body.Reason})
	if err != nil {
		if errors.Is(err, turn.ErrApprovalConflict) {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		if errors.Is(err, state.ErrRunNotFound) || errors.Is(err, state.ErrActionNotFound) {
			http.NotFound(w, r)
			return
		}
		if errors.Is(err, state.ErrNotPending) {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	a, err := s.Actions.Get(r.Context(), id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(a)
}

func (s *Server) resolveGatewayApproval(ctx context.Context, actionID string, reply turn.ApprovalReply) error {
	if s == nil || s.Actions == nil {
		return state.ErrActionNotFound
	}
	pending, err := s.Actions.Get(ctx, actionID)
	if err != nil {
		return err
	}
	sid := strings.TrimSpace(pending.SessionID)
	if s.Sessions != nil && sid == "" {
		return state.ErrActionNotFound
	}
	if sid != "" {
		owned, ownershipErr := s.sessionOwned(ctx, sid)
		if ownershipErr != nil {
			return ownershipErr
		}
		if !owned {
			return state.ErrActionNotFound
		}
	}
	result, err := s.approvalService().Decide(ctx, actionID, reply)
	if err != nil {
		return err
	}
	if result.Idempotent {
		// The first response may have committed the decision and then failed to
		// dispatch its continuation. An exact HTTP/WS retry is the recovery
		// signal; the durable claim below still guarantees only one execution.
		// A retried approval is still an approval: it ends any review still
		// running against the plan, exactly as the first response did.
		if result.Approved && strings.EqualFold(strings.TrimSpace(pending.Kind), "exit_plan_mode") {
			s.cancelInFlightPlanReview(ctx, sid, actionID)
		}
		if result.Cancelled {
			s.abortGatewayRunForAction(result.Action)
		} else {
			s.resumeGatewayRunIfParked(ctx, actionID, turn.ActionClearedContext(result.Action))
		}
		return nil
	}
	if result.Approved && turn.ActionClearedContext(result.Action) {
		s.clearContextForAction(ctx, actionID)
	}
	// Approving the plan ends any review still running against it: the
	// approval is the decision, and a second opinion with no decision left to
	// inform should not keep burning a model.
	if result.Approved && strings.EqualFold(strings.TrimSpace(pending.Kind), "exit_plan_mode") {
		s.cancelInFlightPlanReview(ctx, sid, actionID)
	}
	if result.Action != nil {
		runID := ""
		if s.RunRT != nil {
			runID, _, _ = s.RunRT.FindRunByAction(ctx, result.Action.ID)
		}
		agentID, subagentType := turn.ActionSubagent(result.Action)
		_ = s.RunEvents().Publish(ctx, event.NewRunEvent(
			"approval-resolved:"+result.Action.ID+":"+string(result.Action.Status), runID, sid,
			event.RunEventApprovalResolved, event.ApprovalResolvedPayload{
				ActionID: result.Action.ID, ActionKind: result.Action.Kind, Decision: string(result.Action.Status),
				Reason: result.Action.Error, AgentID: agentID, SubagentType: subagentType,
			}, time.Now(),
		))
	}
	if result.Cancelled {
		s.abortGatewayRunForAction(result.Action)
		return nil
	}
	s.resumeGatewayRunIfParked(ctx, actionID, turn.ActionClearedContext(result.Action))
	return nil
}

// gatewayResumeState projects one canonical approval resume into the resume
// state the parked run executes under. Field-for-field: anything the engine
// adds to turn.ApprovalResume must land here, or the surface silently drops
// it — the DeliveredReview copy is exactly such a field.
func gatewayResumeState(resume turn.ApprovalResume) *tool.ToolApprovalResumeState {
	return &tool.ToolApprovalResumeState{
		Session:         resume.Session,
		Denied:          resume.Denied,
		DenyReason:      resume.Reason,
		DenyFeedback:    resume.Feedback,
		DeliveredReview: resume.DeliveredReview,
	}
}

// dispatchGatewayResume starts the continuation of an answered action. It is a
// variable only so a test can observe the dispatch without running the run.
var dispatchGatewayResume = func(s *Server, actionID string, clearedContext bool) {
	go s.resumeGatewayRun(actionID, clearedContext)
}

// resumeGatewayRunIfParked dispatches the continuation for an answered action,
// but only while a wait row still parks a run on it. A run with no wait row has
// nothing to continue: resumeGatewayRun looks one up, finds none and returns. A
// goroutine dispatched anyway would outlive the response that started it and
// reach the stores after the surface may already be shutting them down, so the
// decision to dispatch is taken here, while the request is still open, and the
// resume keeps its own check for the row being retired in between.
func (s *Server) resumeGatewayRunIfParked(ctx context.Context, actionID string, clearedContext bool) {
	if s == nil || s.RunRT == nil {
		return
	}
	// The answer is already stored by the time this runs; whether to continue the
	// run must not depend on the client still being connected. WithoutCancel keeps
	// the request's values and drops its cancellation — the lookup is one short read.
	_, w, err := s.RunRT.FindRunByAction(context.WithoutCancel(ctx), actionID)
	if err != nil || w == nil {
		return
	}
	dispatchGatewayResume(s, actionID, clearedContext)
}

// resumeGatewayRun resumes the paused run for actionID. When
// clearedContext is true (exit_plan_mode option 1), the pre-clear session
// snapshot is trimmed to a minimal anchor so the cleared history is not replayed
// back into the model, consistent with the store-side context reset.
func (s *Server) resumeGatewayRun(actionID string, clearedContext bool) {
	if s == nil || s.RunRT == nil || s.Runner == nil {
		return
	}
	ctx := context.Background()
	runID, w, err := s.RunRT.FindRunByAction(ctx, actionID)
	if err != nil || runID == "" || w == nil {
		return
	}
	rn, err := s.RunRT.GetRun(ctx, runID)
	if err != nil || rn == nil {
		return
	}
	var action *state.Action
	if s.Actions != nil {
		if act, aerr := s.Actions.Get(ctx, actionID); aerr == nil && act != nil {
			action = act
			clearedContext = clearedContext || turn.ActionClearedContext(act)
			if mode, ok := turn.PlanModeForAction(act); ok {
				_, _ = state.Switch(s.stateRoot(), rn.SessionID, mode)
			}
		}
	}
	if action == nil || action.Status == state.ActionPending {
		return
	}
	switch action.Status {
	case state.ActionCancelled:
		s.abortGatewayRunForAction(action)
		return
	case state.ActionExpired:
		s.expireGatewayApproval(ctx, action.ID)
		return
	case state.ActionError:
		_ = s.RunRT.ClearWait(ctx, runID)
		reason := firstNonEmptyString(action.Error, "approval action failed")
		s.finishRun(ctx, rn.SessionID, runID, state.RunStatusFailed)
		// The continuation failed, so no turn end will follow: settle the
		// deliverables before the error frame that lists them.
		if s.Core != nil {
			s.Core.CollectRunDeliverables(ctx, rn.SessionID, runID)
		}
		_ = s.publishGatewayRunEvent(ctx, rn.SessionID, runID, event.RunEventTurnError, event.TurnErrorPayload{Error: reason, Message: reason})
		return
	case state.ActionApproved, state.ActionAnswered, state.ActionDenied:
		// These are the only decisions with continuation semantics.
	default:
		return
	}
	claimed, claimErr := s.RunRT.ClaimWaitResume(ctx, runID, actionID, s.approvalResumeOwner())
	if claimErr != nil || !claimed {
		return
	}
	if action != nil && action.Status == state.ActionApproved {
		if effectErr := s.approvalService().ApplyResolvedEffect(action, runID); effectErr != nil {
			_ = s.RunRT.ClearWait(ctx, runID)
			s.finishRun(ctx, rn.SessionID, runID, state.RunStatusFailed)
			_ = s.publishGatewayRunEvent(ctx, rn.SessionID, runID, event.RunEventTurnError, event.TurnErrorPayload{Error: effectErr.Error(), Message: effectErr.Error()})
			slog.Error("restore approval policy effect", "run_id", runID, "action_id", actionID, "err", effectErr)
			return
		}
	}
	if !s.runController().ClaimResume(runID, rn.SessionID) {
		_ = s.RunRT.ReleaseWaitResumeOwner(ctx, runID, actionID, s.approvalResumeOwner())
		return
	}
	_ = s.RunRT.SetStatus(ctx, runID, state.RunStatusRunning)

	resumeCh := "webchat"
	sid := strings.TrimSpace(rn.SessionID)
	if sid == "" {
		sid = "default"
	}
	// A gate raised inside a subagent's own tool call is resumed under that
	// subagent's own WorkerSessionID, not the top-level chat session: state-
	// scoped tools (intermediate_tool, session_todo, mode) are keyed by
	// AgentSessionID, and the subagent wrote them under its own worker
	// session before the gate paused it. w.SubagentRunID (persisted
	// alongside AgentID/SubagentType when the gate fired) names that
	// subagent's run; agent.GetMerged reads both the live registry and the
	// durable subagent-history ledger, so this recovers the correct scope
	// even after a process restart. No match falls back to sid, same as
	// before.
	agentSessionID := sid
	if subRunID := strings.TrimSpace(w.SubagentRunID); subRunID != "" {
		if entry, ok, err := agent.GetMerged(s.stateRoot(), agent.Query{RunID: subRunID}); err == nil && ok {
			if wsid := strings.TrimSpace(entry.WorkerSessionID); wsid != "" {
				agentSessionID = wsid
			}
		}
	}
	ctx2 := llm.WithAgentSessionID(ctx, agentSessionID)
	ctx2 = tool.WithConversationSessionID(ctx2, sid)
	ctx2 = tool.WithRunID(ctx2, runID)
	if q, _, ok := s.runController().Queue(runID); ok && q.Runtime() != nil {
		ctx2 = run.WithTurnInputRuntime(ctx2, q.Runtime())
	}
	// Same wiring as every other surface: a denied exit-plan approval carries
	// the reviews it collected, composed here from the conversation's events
	// — the same guidance the TUI's resume composes — while the user's own
	// words stay what everything displays.
	resume := turn.BuildApprovalResumeWithPlanReviews(ctx, s.RunRT, action, w.SessionSnapshot, w.ToolName, clearedContext)
	if resume.Approved {
		ctx2 = tool.WithApprovedActionID(ctx2, actionID)
	}
	if len(resume.Session) > 0 {
		if resume.Cleared && !resume.Denied {
			// The user cleared context: do not replay the pre-clear history.
			// Persist the post-reset anchor before replay. The gateway's normal
			// success path later appends the full assistant outcome, but the
			// orchestration replay may persist/emit a tool result first; anchoring
			// the assistant tool_call here keeps the retained transcript valid.
			if s.Sessions != nil {
				_ = s.Sessions.AppendMessageSequence(ctx, sid, resume.Session, "", "")
			}
		}
		resumeState := gatewayResumeState(resume)
		// The durable fence is crossed by the replay itself, not here: this
		// path still has prompt assembly, pre-hooks and possibly a compaction
		// ahead of it, and a process that dies in that preamble has executed
		// nothing to be uncertain about.
		turn.BindApprovalContinuationFence(resumeState, s.RunRT, runID, actionID, s.approvalResumeOwner())
		ctx2 = tool.WithToolApprovalResume(ctx2, resumeState)
	}
	// Same wiring as every other surface; a hand-rolled variant here allowed
	// writes to a plan directory other than the one the model is told to write.
	ctx2 = process.AgentContextForProject(ctx2, s.stateRoot(), agentSessionID, s.sessionProjectKey(ctx2, agentSessionID), s.sessionProjectRoot(ctx2, agentSessionID))
	ctx2 = s.withDetachedGatewayApprovalHooks(ctx2, sid, runID)
	var streamed bool
	ctx2 = s.withAnswerStream(ctx2, runID, sid, &streamed, &turn.StreamPartial{})
	startedAt := time.Unix(rn.CreatedAt, 0)
	if stored, ok := s.runStartedAt.Load(runID); ok {
		if value, valid := stored.(time.Time); valid && !value.IsZero() {
			startedAt = value
		}
	}
	// P5-12/P5-13: continuing past an approval gate is a turn like any other,
	// so it goes through the canonical path. ExistingRunID names the gated run,
	// which also leaves the finished transition to this function -- it
	// finalises the queued input before finishing, and Controller.Finish clears
	// that queue.
	outcome, runErr := s.Core.Submit(ctx2, turn.TurnRequest{
		SessionID:     rn.SessionID,
		Origin:        turn.Origin{Surface: turn.SurfaceWebChat, ChannelID: resumeCh},
		Trigger:       "resume",
		UserText:      rn.InputText,
		ExistingRunID: runID,
	}, nil)
	res := outcome.Result
	if outcome.Status == turn.TurnWaitingApproval && outcome.Resume != nil {
		runErr = &tool.RequiresActionError{
			RunID:           outcome.RunID,
			ActionID:        outcome.Resume.ActionID,
			ToolName:        outcome.Resume.ToolName,
			SessionSnapshot: outcome.Resume.SessionSnapshot,
		}
	}
	finishedAt := time.Now()
	elapsed := finishedAt.Sub(startedAt)
	if elapsed < 0 {
		elapsed = 0
	}
	if runErr != nil {
		var rae *tool.RequiresActionError
		if errors.As(runErr, &rae) {
			// Another approval gate: the turn is still open, so the queue stays
			// as it is and waits for the run that resumes past this gate too.
			s.publishDetachedGatewayApprovalRequest(ctx, sid, rae)
			return
		}
		_ = s.RunRT.ClearWait(ctx, runID)
		errText := llm.ExplainError(runErr)
		s.finishRun(ctx, sid, runID, state.RunStatusFailed)
		_ = s.publishGatewayRunEvent(ctx, sid, runID, event.RunEventTurnError, event.TurnErrorPayload{Error: errText, Message: errText, Detail: newTurnErrorDetail(runErr)})
		slog.Error("resume run after action", "run_id", runID, "action_id", actionID, "err", runErr)
		return
	}
	ans := ""
	if res != nil {
		ans = res.TextContent()
	}
	if strings.TrimSpace(ans) != "" {
		if !streamed {
			// Not streamed — sent whole by the provider — so it reaches the
			// page once, as the event its stream would have been.
			_ = s.RunEvents().Publish(ctx, event.NewRunEvent("", runID, sid, event.RunEventAssistantDelta, event.AssistantDeltaPayload{Text: ans}, time.Now()))
		}
	}
	s.finishSuccessfulTurn(ctx, gatewayPostTurnOptions{
		SessionID:       rn.SessionID,
		ChannelID:       resumeCh,
		RunID:           runID,
		AssistantText:   ans,
		RunStartedAt:    startedAt,
		RunFinishedAt:   finishedAt,
		WorkedMs:        elapsed.Milliseconds(),
		AssistantResult: res,
		AppendAssistant: true,
	})
	// What the resumed run never took goes back before its end is reported,
	// the same way the webchat turn loop closes out a run it owns.
	_ = s.RunRT.ClearWait(ctx, runID)
	s.finishRun(ctx, sid, runID, state.RunStatusDone)
	// No answer on the completion record: the run's words are in the transcript,
	// written as each block ends, and this durable event only says the run ended.
	_ = s.publishGatewayRunEvent(ctx, sid, runID, event.RunEventTurnCompleted, event.TurnCompletedPayload{
		ElapsedMS: elapsed.Milliseconds(),
	})
}

func (s *Server) handleSkillsList(w http.ResponseWriter, r *http.Request) {
	s.handleSkillsListWith(agentSkillScope(), "", w, r)
}

// handleSkillsListWith serves the skill listing both the global and the
// project routes use. projectID is empty for the global route and names the
// route project otherwise; it only decides which download URLs the rows
// carry.
func (s *Server) handleSkillsListWith(launch safety.ProjectContext, projectID string, w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	svc, err := s.skillLifecycleService(launch)
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	overview, err := svc.Overview()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	installed := s.decorateSkillList(r.Context(), launch, projectID, svc, overview.Installed)
	q := readListQuery(r)
	if !q.Paged {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"installed": installed,
			"actions":   overview.Actions,
		})
		return
	}
	// origin is the layer filter: one layer, or several as a comma-separated
	// list (the shared library page asks for "shared,builtin"). A row's layer
	// is what the listing already classified it as, never a second rule.
	origins := map[string]bool{}
	for _, part := range strings.Split(r.URL.Query().Get("origin"), ",") {
		if layer := strings.ToLower(strings.TrimSpace(part)); layer != "" {
			origins[layer] = true
		}
	}
	matched := make([]skillListEntry, 0, len(installed))
	for _, row := range installed {
		if len(origins) > 0 && !origins[string(row.Origin)] {
			continue
		}
		if q.Q != "" && !strings.Contains(strings.ToLower(row.Name+" "+row.Description), strings.ToLower(q.Q)) {
			continue
		}
		matched = append(matched, row)
	}
	page, servedPage := pageOf(matched, q)
	writeListPage(w, "installed", page, len(matched), servedPage, q, map[string]any{"actions": overview.Actions})
}
func (s *Server) handleSkillsCreate(w http.ResponseWriter, r *http.Request) {
	s.handleSkillsCreateWith(agentSkillScope(), w, r)
}

func (s *Server) handleSkillsCreateWith(launch safety.ProjectContext, w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Name    string `json:"name"`
		Content string `json:"content"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	svc, err := s.skillLifecycleService(launch)
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	item, err := svc.Create(skill.CreateRequest{
		Name:    body.Name,
		Content: body.Content,
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.publishSkillLifecycleNotify("", "created", strings.TrimSpace(body.Name), map[string]any{"path": item.Path})
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "skill": item})
}

func (s *Server) handleSkillsUpdate(w http.ResponseWriter, r *http.Request) {
	s.handleSkillsUpdateWith(agentSkillScope(), w, r)
}

func (s *Server) handleSkillsUpdateWith(launch safety.ProjectContext, w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	name := ParamsFromContext(r.Context()).ByName("name")
	if strings.TrimSpace(name) == "" {
		http.NotFound(w, r)
		return
	}
	var body struct {
		Content string `json:"content"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	svc, err := s.skillLifecycleService(launch)
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	item, err := svc.Update(skill.UpdateRequest{
		Name:    name,
		Content: body.Content,
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.publishSkillLifecycleNotify("", "updated", strings.TrimSpace(name), map[string]any{"path": item.Path})
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "skill": item})
}

func (s *Server) handleSkillGet(w http.ResponseWriter, r *http.Request) {
	s.handleSkillGetWith(agentSkillScope(), w, r)
}

func (s *Server) handleSkillGetWith(launch safety.ProjectContext, w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	name := ParamsFromContext(r.Context()).ByName("name")
	if strings.TrimSpace(name) == "" {
		http.NotFound(w, r)
		return
	}
	svc, err := s.skillLifecycleService(launch)
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	item, err := svc.Inspect(name)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	content := ""
	if mdPath := strings.TrimSpace(item.Path); mdPath != "" {
		if raw, readErr := os.ReadFile(filepath.Join(mdPath, "SKILL.md")); readErr == nil {
			content = string(raw)
		} else if raw, readErr := os.ReadFile(mdPath); readErr == nil {
			content = string(raw)
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"skill":   item,
		"content": content,
	})
}

func (s *Server) handleSkillsToggle(w http.ResponseWriter, r *http.Request) {
	s.handleSkillsToggleWith(agentSkillScope(), "", w, r)
}

// handleSkillsToggleWith takes the listing's project context so the refreshed
// rows it answers with carry the same origin/download fields the page loaded.
func (s *Server) handleSkillsToggleWith(launch safety.ProjectContext, projectID string, w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		EnabledPaths []string `json:"enabled_paths"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	svc, err := s.skillLifecycleService(launch)
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	if err := svc.SetEnabledPaths(body.EnabledPaths); err != nil {
		// A toggle on a never-published skill is the caller's mistake, not
		// the server's: the engine's refusal reaches the page as a 400.
		writeSkillDraftNotPublished(w, err, http.StatusInternalServerError)
		return
	}
	updated, err := s.decoratedSkillList(r.Context(), launch, projectID, svc)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.publishSkillLifecycleNotify("", "updated", "skills", map[string]any{
		"kind":          "toggle",
		"enabled_paths": body.EnabledPaths,
	})
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status": "ok",
		"skills": updated,
	})
}

func (s *Server) handleSkillsInstall(w http.ResponseWriter, r *http.Request) {
	s.handleSkillsInstallWith(agentSkillScope(), w, r)
}

func (s *Server) handleSkillsInstallWith(launch safety.ProjectContext, w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		SourceRef string `json:"source_ref"`
		Skill     string `json:"skill"`
		Ref       string `json:"ref"`
		Dest      string `json:"dest"`
		Name      string `json:"name"`
		SessionID string `json:"session_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	req := skill.InstallRequest{
		SourceRef: body.SourceRef,
		Skill:     body.Skill,
		Name:      body.Name,
		Ref:       body.Ref,
		DestScope: skill.ScopeGlobal,
	}
	if strings.EqualFold(strings.TrimSpace(body.Dest), "project") {
		req.DestScope = skill.ScopeProject
	} else if strings.EqualFold(strings.TrimSpace(body.Dest), "workspace") {
		req.DestScope = skill.ScopeWorkspace
	}
	if strings.TrimSpace(body.SourceRef) == "" {
		http.Error(w, "source_ref required", http.StatusBadRequest)
		return
	}
	notifySid := strings.TrimSpace(body.SessionID)
	if notifySid == "" {
		notifySid = strings.TrimSpace(r.Header.Get("X-Forebrain-Notify-Session"))
	}
	if notifySid == "" {
		notifySid = "default"
	}
	progressDetail := map[string]any{
		"source_ref": strings.TrimSpace(body.SourceRef),
		"dest":       strings.TrimSpace(body.Dest),
		"skill":      strings.TrimSpace(body.Skill),
		"name":       strings.TrimSpace(body.Name),
		"dest_scope": req.DestScope,
	}
	taskID := s.beginSkillLifecycleTask(notifySid, "skills install started", map[string]any{
		"phase":       "starting",
		"phase_label": "Preparing",
		"progress":    0.05,
		"session_id":  notifySid,
		"kind":        "install",
		"task_id":     "",
	})
	svc, err := s.skillLifecycleService(launch)
	if err != nil {
		s.publishSkillLifecycleFailedWithTaskID(notifySid, taskID, err.Error(), map[string]any{
			"phase":       "failed",
			"phase_label": "Failed",
			"source_ref":  strings.TrimSpace(body.SourceRef),
			"dest_scope":  req.DestScope,
			"skill":       strings.TrimSpace(body.Skill),
			"name":        strings.TrimSpace(body.Name),
		})
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	svc.OnInstallProgress = func(progress skill.InstallProgress) {
		detail := cloneJSONMap(progressDetail)
		detail["phase"] = strings.TrimSpace(progress.Phase)
		detail["phase_label"] = strings.TrimSpace(progress.PhaseLabel)
		detail["progress"] = progress.Progress
		if progress.DestScope != "" {
			detail["dest_scope"] = progress.DestScope
		}
		if strings.TrimSpace(progress.Skill) != "" {
			detail["skill"] = strings.TrimSpace(progress.Skill)
		}
		if strings.TrimSpace(progress.Name) != "" {
			detail["name"] = strings.TrimSpace(progress.Name)
		}
		if progress.Count > 0 {
			detail["count"] = progress.Count
		}
		if len(progress.InstalledNames) > 0 {
			detail["installed_names"] = append([]string(nil), progress.InstalledNames...)
		}
		s.publishSkillLifecycleProgressWithTaskID(notifySid, taskID, progress.Progress, skillLifecyclePhaseMessage(progress), detail)
	}
	installed, err := svc.Install(r.Context(), req)
	if err != nil {
		s.publishSkillLifecycleFailedWithTaskID(notifySid, taskID, err.Error(), map[string]any{
			"phase":       "failed",
			"phase_label": "Failed",
			"source_ref":  strings.TrimSpace(body.SourceRef),
			"dest_scope":  req.DestScope,
			"skill":       strings.TrimSpace(body.Skill),
			"name":        strings.TrimSpace(body.Name),
		})
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	notifyName := strings.TrimSpace(installed.Name)
	if len(installed.Installed) > 1 {
		notifyName = fmt.Sprintf("%d skills", len(installed.Installed))
	}
	notifyDetail := map[string]any{
		"phase":       "completed",
		"phase_label": "Completed",
		"progress":    1,
		"task_id":     taskID,
		"source":      installed.Source,
		"source_ref":  installed.SourceRef,
		"dest_scope":  installed.DestScope,
		"skill":       installed.Skill,
		"count":       installed.Count,
		"installed":   installed.Installed,
	}
	s.publishSkillLifecycleNotifyWithTaskID(notifySid, taskID, "installed", notifyName, notifyDetail)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status":     "ok",
		"task_id":    taskID,
		"session_id": notifySid,
		"installed":  installed,
	})
}

func (s *Server) skillLifecycleService(launch safety.ProjectContext) (*skill.Service, error) {
	if s == nil || strings.TrimSpace(s.Home) == "" {
		return nil, fmt.Errorf("skill lifecycle home unavailable")
	}
	active, err := s.activePrimarySummary()
	if err != nil {
		return nil, err
	}
	// The launch context is the resolved project trust decision for the route:
	// its root owns every project-scope read and write here, and an empty root
	// means this surface has no project, so writes say so instead of guessing
	// one from the process.
	svc := skill.NewServiceForWorkspace(s.Home, active.WorkspaceRoot)
	svc.ProjectRoot = strings.TrimSpace(launch.Project.Root)
	// The route already resolved whether this project is trusted — a batch
	// project is, by its type (owner 2026-11-25) — so the service reads that
	// answer instead of the trust store.
	svc.ProjectTrusted = launch.IsTrusted()
	// What a page lists and what the running gateway loads are separate
	// facts. The skill commands the runtime answers are one registry for this
	// process, built for the gateway's own launch project; a page working in
	// another context (the agent's own layers, a project space) changes files,
	// and the registry is rebuilt for the runtime it serves, never replaced by
	// that page's listing.
	runtimeLaunch := s.gatewayLaunchProject()
	svc.OnRefresh = func() error { return turn.RefreshSkills(svc.Home, svc.Workspace(), runtimeLaunch) }
	svc.IsBuiltin = turn.IsBuiltinName
	return svc, nil
}

// agentSkillScope is the project context the primary agent's own skill
// routes work in: none. The agent's page manages its own layer and shows the
// shared, built-in and cross-tool layers it inherits; a project's skills are
// listed and managed in that project's space. The gateway's launch project is
// a project too, and listing it here would put a project's skills on the
// agent's page and make the agent's toggles answer for them.
func agentSkillScope() safety.ProjectContext {
	return safety.ProjectContext{}
}

// gatewayLaunchProject is the launch project this gateway process was started
// in, frozen with its runtime: the context the base runner loads skills for,
// and so the one its skill command registry and a web conversation's explicit
// skill selection answer for.
func (s *Server) gatewayLaunchProject() safety.ProjectContext {
	if s == nil {
		return safety.ProjectContext{}
	}
	if s.Runner != nil {
		return s.Runner.LaunchProject
	}
	if s.Env != nil {
		return s.Env.LaunchProject
	}
	return s.LaunchProject
}

// projectSkillLaunch resolves the route's :id project into its frozen launch
// context, the same resolution the project MCP routes perform.
func (s *Server) projectSkillLaunch(w http.ResponseWriter, r *http.Request) (safety.ProjectContext, bool) {
	store := s.projectStore()
	if store == nil {
		http.Error(w, "projects unavailable", http.StatusServiceUnavailable)
		return safety.ProjectContext{}, false
	}
	p, err := store.Get(r.Context(), strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id")))
	if err != nil {
		http.Error(w, "project not found", http.StatusNotFound)
		return safety.ProjectContext{}, false
	}
	// A registered project's boundary is the path the user drew; resolving it
	// as a launch directory would walk up to an enclosing .git and relocate
	// this project's space onto the whole checkout.
	launch, err := process.ProjectLaunchContext(s.Home, p)
	if err != nil {
		http.Error(w, "project could not be resolved", http.StatusBadRequest)
		return safety.ProjectContext{}, false
	}
	return launch, true
}

// The project-scoped skill lifecycle: every route under /projects/:id/skills
// resolves the route project and serves the same operation its global
// counterpart serves, scoped to that project.
func (s *Server) handleProjectSkillsList(w http.ResponseWriter, r *http.Request) {
	launch, ok := s.projectSkillLaunch(w, r)
	if !ok {
		return
	}
	s.handleSkillsListWith(launch, strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id")), w, r)
}

func (s *Server) handleProjectSkillsCreate(w http.ResponseWriter, r *http.Request) {
	launch, ok := s.projectSkillLaunch(w, r)
	if !ok {
		return
	}
	s.handleSkillsCreateWith(launch, w, r)
}

func (s *Server) handleProjectSkillGet(w http.ResponseWriter, r *http.Request) {
	launch, ok := s.projectSkillLaunch(w, r)
	if !ok {
		return
	}
	s.handleSkillGetWith(launch, w, r)
}

func (s *Server) handleProjectSkillsUpdate(w http.ResponseWriter, r *http.Request) {
	launch, ok := s.projectSkillLaunch(w, r)
	if !ok {
		return
	}
	s.handleSkillsUpdateWith(launch, w, r)
}

func (s *Server) handleProjectSkillsToggle(w http.ResponseWriter, r *http.Request) {
	launch, ok := s.projectSkillLaunch(w, r)
	if !ok {
		return
	}
	s.handleSkillsToggleWith(launch, strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id")), w, r)
}

func (s *Server) handleProjectSkillsInstall(w http.ResponseWriter, r *http.Request) {
	launch, ok := s.projectSkillLaunch(w, r)
	if !ok {
		return
	}
	s.handleSkillsInstallWith(launch, w, r)
}

func (s *Server) handleProjectSkillsInstallUpload(w http.ResponseWriter, r *http.Request) {
	launch, ok := s.projectSkillLaunch(w, r)
	if !ok {
		return
	}
	s.handleSkillsInstallUploadWith(launch, strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id")), w, r)
}

func (s *Server) handleProjectSkillsDownload(w http.ResponseWriter, r *http.Request) {
	launch, ok := s.projectSkillLaunch(w, r)
	if !ok {
		return
	}
	s.handleSkillDownloadWith(launch, w, r)
}

func (s *Server) handleProjectSkillsDownloadBatch(w http.ResponseWriter, r *http.Request) {
	launch, ok := s.projectSkillLaunch(w, r)
	if !ok {
		return
	}
	s.handleSkillsDownloadBatchWith(launch, w, r)
}

func (s *Server) handleProjectSkillsDelete(w http.ResponseWriter, r *http.Request) {
	launch, ok := s.projectSkillLaunch(w, r)
	if !ok {
		return
	}
	s.handleSkillDeleteWith(launch, strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id")), w, r)
}

func (s *Server) publishSkillLifecycleNotify(sessionID, action, name string, detail map[string]any) {
	s.publishSkillLifecycleNotifyWithTaskID(sessionID, "", action, name, detail)
}

func (s *Server) publishSkillLifecycleNotifyWithTaskID(sessionID, taskID, action, name string, detail map[string]any) {
	if s == nil || s.Notifier == nil {
		return
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		sid = "default"
	}
	now := time.Now()
	// A skill reaches the model as a tool, and the tool table sits in the prompt
	// prefix, so no lifecycle operation touches the running agent. Say so on
	// every event rather than letting a client assume the change is already live.
	if detail == nil {
		detail = map[string]any{}
	}
	detail["applies_to"] = "next_session"
	b, _ := json.Marshal(detail)
	msg := strings.TrimSpace(action)
	if strings.TrimSpace(name) != "" {
		msg += ": " + strings.TrimSpace(name)
	}
	s.Notifier.Publish(sid, event.TaskEvent{
		EventKind: event.EventDone,
		Message:   msg,
		Task: event.Task{
			ID:        skillLifecycleTaskID(taskID, now),
			Kind:      event.KindWorkItem,
			State:     event.StateDone,
			SessionID: sid,
			Title:     "Skill lifecycle",
			Result:    strings.TrimSpace(string(b)),
			CreatedAt: now,
			UpdatedAt: now,
		},
	})
}

func (s *Server) beginSkillLifecycleTask(sessionID, message string, detail map[string]any) string {
	return s.publishSkillLifecycleProgressWithTaskID(sessionID, "", 0.05, message, detail)
}

func (s *Server) publishSkillLifecycleProgressWithTaskID(sessionID, taskID string, progress float64, message string, detail map[string]any) string {
	if s == nil || s.Notifier == nil {
		return ""
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		sid = "default"
	}
	now := time.Now()
	b, _ := json.Marshal(detail)
	taskID = skillLifecycleTaskID(taskID, now)
	s.Notifier.Publish(sid, event.TaskEvent{
		EventKind: event.EventProgress,
		Message:   strings.TrimSpace(message),
		Task: event.Task{
			ID:        taskID,
			Kind:      event.KindWorkItem,
			State:     event.StateRunning,
			SessionID: sid,
			Title:     "Skill lifecycle",
			Result:    strings.TrimSpace(string(b)),
			Progress:  progress,
			CreatedAt: now,
			UpdatedAt: now,
		},
	})
	return taskID
}

func (s *Server) publishSkillLifecycleFailedWithTaskID(sessionID, taskID, errText string, detail map[string]any) {
	if s == nil || s.Notifier == nil {
		return
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		sid = "default"
	}
	now := time.Now()
	b, _ := json.Marshal(detail)
	s.Notifier.Publish(sid, event.TaskEvent{
		EventKind: event.EventFailed,
		Message:   strings.TrimSpace(errText),
		Task: event.Task{
			ID:        skillLifecycleTaskID(taskID, now),
			Kind:      event.KindWorkItem,
			State:     event.StateFailed,
			SessionID: sid,
			Title:     "Skill lifecycle",
			Result:    strings.TrimSpace(string(b)),
			Error:     strings.TrimSpace(errText),
			CreatedAt: now,
			UpdatedAt: now,
		},
	})
}

func skillLifecycleTaskID(taskID string, now time.Time) string {
	taskID = strings.TrimSpace(taskID)
	if taskID != "" {
		return taskID
	}
	return "skill-lifecycle-" + strconv.FormatInt(now.UnixNano(), 10)
}

func cloneJSONMap(in map[string]any) map[string]any {
	if len(in) == 0 {
		return map[string]any{}
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// skillLifecyclePhaseMessage speaks the shared install vocabulary so the web
// surface reports a phase in the same words the terminal does.
func skillLifecyclePhaseMessage(progress skill.InstallProgress) string {
	return "skills: " + progress.Describe()
}

func (s *Server) handleWorkerInternalEvent(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	sec := strings.TrimSpace(os.Getenv("FOREBRAIN_WORKER_CALLBACK_SECRET"))
	if sec == "" {
		http.Error(w, "disabled", http.StatusServiceUnavailable)
		return
	}
	if strings.TrimSpace(r.Header.Get("X-Forebrain-Worker-Secret")) != sec {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	var ev callback
	if err := json.NewDecoder(r.Body).Decode(&ev); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}

// --- Configuration, channels, providers and hooks -------------------------
//
// These endpoints are how the web surface configures what the terminal
// configures through its wizards. They all follow the same three steps: read
// the file as it is persisted, apply the caller's change to that value, then
// save and reload. Reading the file rather than the live config matters —
// the live config carries runtime overlays (permission presets, trust-derived
// sandbox settings) that must not be written back into forebrain.yaml.

// configWriteResult is the shared answer of every settings write: what the
// runtime is running now, and where it came from.
// configWriteResult is every config write's answer. Applied stays true for
// the readers the file era served; applies says when the write takes effect
// — it lands in the state database now, and the next turn's sync adopts it
// (plan 188 §2).
type configWriteResult struct {
	Path    string `json:"path"`
	AgentID string `json:"agent_id,omitempty"`
	Applied bool   `json:"applied"`
	Applies string `json:"applies"`
}

// nextTurnConfigWriteResult is the one answer every migrated write endpoint
// sends: stored now, applied by the next turn's configuration sync.
func (s *Server) nextTurnConfigWriteResult(agentID string) configWriteResult {
	return configWriteResult{Path: s.configPath(), AgentID: agentID, Applied: true, Applies: "next_turn"}
}

func (s *Server) configPath() string {
	if s == nil || s.Env == nil {
		return ""
	}
	return strings.TrimSpace(s.Env.ConfigPath)
}

// persistedConfig reads the configuration as written — the startup sections
// from forebrain.yaml plus the stored sections from the state database —
// without the ${ENV} expansion the composed load performs.
// Every read-modify-write starts here so a stored section never bakes an
// expanded secret back in. A home with no file yet reads as the empty
// configuration, the same reading startup gives it.
func (s *Server) persistedConfig(ctx context.Context) (config.Root, error) {
	if s == nil || s.Env == nil {
		return config.Root{}, fmt.Errorf("no environment is bound")
	}
	cfg, err := s.Env.ComposedPersistedConfig(ctx)
	if err != nil && errors.Is(err, fs.ErrNotExist) {
		return config.Root{}, nil
	}
	return cfg, err
}

// withConfigSection runs one read-modify-write of one Root section in the
// state database (plan 188 W2). The store's BEGIN IMMEDIATE transaction is
// the mutual exclusion the file mutex used to provide; the candidate is
// value-domain validated inside it, and a refusal comes back as
// *state.InvalidSectionError.
func (s *Server) withConfigSection(ctx context.Context, section string, fn func(cfg *config.Root) error) error {
	if s == nil || s.Env == nil {
		return fmt.Errorf("no environment is bound")
	}
	return s.Env.UpdateRootSection(ctx, section, fn)
}

// configSectionError is a refusal the request itself caused — the value it
// sent, or a rule about what it may send — carrying the status the surface
// answers with.
type configSectionError struct {
	status int
	msg    string
}

func (e *configSectionError) Error() string { return e.msg }

func configBadRequest(format string, a ...any) error {
	return &configSectionError{status: http.StatusBadRequest, msg: fmt.Sprintf(format, a...)}
}

func configConflict(format string, a ...any) error {
	return &configSectionError{status: http.StatusConflict, msg: fmt.Sprintf(format, a...)}
}

// failConfigSection answers a section write's error the way its cause reads:
// the request's own refusals with the status they chose, a validator
// rejection as a bad request, anything else as the store failing.
func failConfigSection(w http.ResponseWriter, err error) {
	var refused *configSectionError
	if errors.As(err, &refused) {
		http.Error(w, refused.msg, refused.status)
		return
	}
	var invalid *state.InvalidSectionError
	if errors.As(err, &invalid) {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	http.Error(w, err.Error(), http.StatusInternalServerError)
}

// handleConfigFileSchema serves the keys forebrain.yaml supports (plan 207
// §3.6). It is the file's whitelist as one source — config.FileSupportedKeys —
// read by the settings page's configuration editor, so a key the file does not
// carry is drawn as not existing rather than left looking configured.
func (s *Server) handleConfigFileSchema(w http.ResponseWriter, r *http.Request) {
	writeAgentsJSON(w, map[string]any{"keys": config.FileSupportedKeys()})
}

// handleConfigFile serves the settings page's configuration editor (plan 191
// §3.2). GET hands over the text of forebrain.yaml on disk; PUT writes it back
// after checking nothing but its YAML syntax.
//
// The file is not the runtime configuration's source any more — every setting
// the pages draw is stored in fb_config — so PUT writes the file and no
// database row, and a key the file does not support (a retired setting, one the
// pages own, a typo) is not an error: it is saved as written and ignored when
// the file is read (owner ruling §0.19). Only text that is not YAML at all is
// refused, with the line and the reason, and then nothing is written.
func (s *Server) handleConfigFile(w http.ResponseWriter, r *http.Request) {
	path := s.configPath()
	switch r.Method {
	case http.MethodGet:
		text, err := process.ReadConfigFile(path)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeAgentsJSON(w, map[string]any{
			"path": path,
			"yaml": text,
			// Whether the web may offer the approval presets at all: a machine
			// with no usable sandbox has nothing to configure, so the whole
			//「审批与沙箱」surface is hidden and the composer's preset switch
			// reads 完全访问 (plan 215 §3.4). It rides here because this is what
			// the composer already reads; the settings page gets the same answer
			// from GET /api/settings, from the same function.
			"approval_presets_visible": safety.SandboxAvailable(),
			// A --yolo gateway runs every conversation with full access
			// whatever its own row says, so the composer's switch is fixed
			// there too; the settings page keeps its stored default, which
			// is a real save for the processes started without the flag.
			"approval_preset_fixed": safety.RuntimeYOLOEnabled(),
		})
	case http.MethodPut:
		var req struct {
			YAML string `json:"yaml"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if syntax := configFileSyntaxError(req.YAML); syntax != nil {
			writeSettingsJSON(w, http.StatusBadRequest, map[string]any{
				"line":    syntax.line,
				"message": syntax.message,
			})
			return
		}
		if err := process.WriteConfigFile(path, []byte(req.YAML)); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeAgentsJSON(w, map[string]any{"saved": true})
	default:
		http.Error(w, "method", http.StatusMethodNotAllowed)
	}
}

// handleChannels reads and writes one project's channels. Channels are project
// data: a channel binds an external account to one project's conversations, so
// the write lands in that project's rows and nowhere else. GET returns each
// kind's stored config with its secret fields masked; PUT writes the kinds the
// body names, leaving a masked secret untouched.
func (s *Server) handleChannels(w http.ResponseWriter, r *http.Request) {
	project, agentID, ok := s.projectScope(w, r)
	if !ok {
		return
	}
	store := s.projectChannelStore(agentID)
	if store == nil {
		http.Error(w, "channels unavailable", http.StatusServiceUnavailable)
		return
	}
	switch r.Method {
	case http.MethodGet:
		rows, err := store.List(r.Context(), project.ID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		stored := map[string]state.ProjectChannel{}
		for _, row := range rows {
			stored[row.Kind] = row
		}
		// Every kind the engine can build is offered, so a page can configure a
		// channel a project has nothing stored for; a kind with no row is
		// rendered from its own defaults.
		q := readListQuery(r)
		out := map[string]any{}
		table := make([]projectChannelRow, 0, len(channel.ChannelKinds))
		for _, kind := range channel.ChannelKinds {
			row, saved := stored[kind]
			fields, configured, ok := projectChannelFields(kind, row, saved)
			if !ok {
				// A saved configuration that does not parse is left out of both
				// answers: there is nothing trustworthy to show or to edit.
				continue
			}
			if !q.Paged {
				redactChannelFields(fields)
				out[kind] = fields
				continue
			}
			// The hints are read from the stored values, so they are taken
			// before the fields are masked.
			secretKeys, hints := projectChannelSecrets(fields)
			redactChannelFields(fields)
			enabled, _ := fields["enabled"].(bool)
			labelZh, labelEn := channelLabel(kind)
			table = append(table, projectChannelRow{
				Kind:        kind,
				LabelZh:     labelZh,
				LabelEn:     labelEn,
				Enabled:     enabled,
				Configured:  configured,
				Fields:      fields,
				SecretKeys:  secretKeys,
				SecretHints: hints,
			})
		}
		if !q.Paged {
			writeAgentsJSON(w, map[string]any{"project_id": project.ID, "kinds": channel.ChannelKinds, "channels": out})
			return
		}
		// The search box reads the kind and either of its names, which is what
		// the table shows.
		needle := strings.ToLower(q.Q)
		matched := make([]projectChannelRow, 0, len(table))
		for _, row := range table {
			if q.Q != "" &&
				!strings.Contains(strings.ToLower(row.Kind), needle) &&
				!strings.Contains(strings.ToLower(row.LabelZh), needle) &&
				!strings.Contains(strings.ToLower(row.LabelEn), needle) {
				continue
			}
			matched = append(matched, row)
		}
		page, servedPage := pageOf(matched, q)
		writeListPage(w, "rows", page, len(matched), servedPage, q, nil)
	case http.MethodPut:
		var section map[string]map[string]any
		if err := json.NewDecoder(r.Body).Decode(&section); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := s.saveProjectChannels(r.Context(), store, project.ID, section); err != nil {
			var taken state.ErrChannelAccountTaken
			if errors.As(err, &taken) {
				http.Error(w, taken.Error(), http.StatusConflict)
				return
			}
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		// The channels just changed, so the running set is rebound.
		if active, aerr := s.activePrimarySummary(); aerr == nil {
			s.bindChannelsTo(r.Context(), active)
		}
		writeAgentsJSON(w, map[string]any{"project_id": project.ID, "applied": true})
	default:
		http.Error(w, "method", http.StatusMethodNotAllowed)
	}
}

// projectChannelRow is one row of a project's channel table: the kind named the
// way the page names it, whether a configuration is saved for it, and the fields
// the editor fills in.
type projectChannelRow struct {
	Kind    string `json:"kind"`
	LabelZh string `json:"label_zh"`
	LabelEn string `json:"label_en"`
	Enabled bool   `json:"enabled"`
	// Configured says a configuration is really saved — a stored row whose JSON
	// is blank or `{}` holds nothing the person filled in, so its switches and
	// editors are not offered as though it did.
	Configured  bool              `json:"configured"`
	Fields      map[string]any    `json:"fields"`
	SecretKeys  []string          `json:"secret_keys"`
	SecretHints map[string]string `json:"secret_hints"`
}

// projectChannelFields renders one kind's field map the way a page reads it: the
// saved configuration when there is one, the kind's own defaults otherwise, with
// "enabled" beside them. ok is false for a saved configuration that does not
// parse; the kind is then left out of the answer entirely.
func projectChannelFields(kind string, row state.ProjectChannel, saved bool) (fields map[string]any, configured bool, ok bool) {
	fields = map[string]any{}
	if !saved {
		// Every field the kind declares, not only the ones that carry a
		// default: a form for a channel nobody configured yet still has to
		// offer its inputs.
		for key, value := range config.ChannelKindFields(kind) {
			fields[key] = value
		}
		fields["enabled"] = false
		return fields, false, true
	}
	if raw := strings.TrimSpace(row.ConfigJSON); raw != "" && raw != "{}" {
		if err := json.Unmarshal([]byte(raw), &fields); err != nil {
			return nil, false, false
		}
		configured = true
	}
	fields["enabled"] = row.Enabled
	return fields, configured, true
}

// projectChannelSecrets names the secret fields of one kind's configuration and
// the hint a page shows for each one that holds a value. It reads the stored
// values, so it runs before the fields are masked.
func projectChannelSecrets(fields map[string]any) ([]string, map[string]string) {
	keys := make([]string, 0, 2)
	hints := map[string]string{}
	for key, value := range fields {
		if !config.IsSecretLikeConfigKey(key) {
			continue
		}
		keys = append(keys, key)
		text, _ := value.(string)
		if strings.TrimSpace(text) == "" {
			continue
		}
		hints[key] = channelSecretHint(text)
	}
	sort.Strings(keys)
	return keys, hints
}

// channelSecretHint is the hint a page shows for one stored secret: `••••` and
// the value's last four characters, or the mask alone when the value cannot be
// read back (a short one, or a ${VAR} reference with nothing behind it). It is
// the model-service page's hint with its mask, so the two read alike.
func channelSecretHint(value string) string {
	hint := providerKeyHint(value)
	if hint == providerSecretMask {
		return providerSecretMask
	}
	return providerSecretMask + hint
}

// saveProjectChannels writes the kinds a page submitted and clears the ones it
// dropped, so the stored set matches what the page showed. A kind whose secret
// came back masked keeps the stored value under it.
func (s *Server) saveProjectChannels(ctx context.Context, store *state.ProjectChannelStore, projectID string, section map[string]map[string]any) error {
	existing, err := store.List(ctx, projectID)
	if err != nil {
		return err
	}
	kept := map[string]bool{}
	for kind, fields := range section {
		kind = strings.TrimSpace(kind)
		if kind == "" {
			continue
		}
		kept[kind] = true
		prior, hasPrior := channelRowFor(existing, kind)
		// A masked secret that came back untouched keeps the stored value: the
		// page never saw it, so it must not overwrite it with the mask.
		mergeRedactedChannelFields(fields, prior.ConfigJSON, hasPrior)
		enabled, _ := fields["enabled"].(bool)
		delete(fields, "enabled")
		// A secret the page typed is stored as it was typed: channels keep
		// their credentials in the state database in plaintext like every other
		// credential (owner rulings 2026-10-30 and 2026-11-07), and the page
		// only ever reads a mask.
		raw, merr := json.Marshal(fields)
		if merr != nil {
			return merr
		}
		accountKey := channelAccountKey(kind, raw)
		if err := store.Upsert(ctx, state.ProjectChannel{
			ProjectID:  projectID,
			Kind:       kind,
			Enabled:    enabled,
			ConfigJSON: string(raw),
			AccountKey: accountKey,
		}); err != nil {
			return err
		}
	}
	for _, row := range existing {
		if kept[row.Kind] {
			continue
		}
		if err := store.Delete(ctx, projectID, row.Kind); err != nil {
			return err
		}
	}
	return nil
}

func channelRowFor(rows []state.ProjectChannel, kind string) (state.ProjectChannel, bool) {
	for _, row := range rows {
		if row.Kind == kind {
			return row, true
		}
	}
	return state.ProjectChannel{}, false
}

// redactChannelFields masks every secret field a page reads back. An empty
// field stays empty: "unset" and "set but hidden" are different facts.
func redactChannelFields(fields map[string]any) {
	for k, v := range fields {
		if !config.IsSecretLikeConfigKey(k) {
			continue
		}
		if s, ok := v.(string); ok && s != "" {
			fields[k] = config.RedactedSecretPlaceholder
		}
	}
}

// mergeRedactedChannelFields restores the stored value under a secret field the
// page sent back untouched (its masked placeholder), so a round-tripped form
// keeps the secret already on disk. A masked field with nothing stored before
// is dropped rather than saved as the mask.
func mergeRedactedChannelFields(fields map[string]any, priorJSON string, hasPrior bool) {
	var prior map[string]any
	if hasPrior {
		_ = json.Unmarshal([]byte(strings.TrimSpace(priorJSON)), &prior)
	}
	for k, v := range fields {
		if !config.IsSecretLikeConfigKey(k) {
			continue
		}
		s, ok := v.(string)
		if !ok || s != config.RedactedSecretPlaceholder {
			continue
		}
		if pv, ok := prior[k].(string); ok && strings.TrimSpace(pv) != "" {
			fields[k] = pv
			continue
		}
		delete(fields, k)
	}
}

// channelAccountKey computes the account identity a project channel's stored
// config speaks as, resolving its ${VAR} secrets the way a bind would, so one
// bot account cannot silently belong to two projects.
func channelAccountKey(kind string, rawJSON []byte) string {
	return channel.AccountKeyJSON(kind, rawJSON)
}

// projectScope resolves the project a route's :id names, on behalf of the
// active primary agent, answering the request itself when either is
// unavailable.
func (s *Server) projectScope(w http.ResponseWriter, r *http.Request) (state.Project, string, bool) {
	active, err := s.activePrimarySummary()
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return state.Project{}, "", false
	}
	if s.Env == nil || s.Env.SQL == nil {
		http.Error(w, "projects unavailable", http.StatusServiceUnavailable)
		return state.Project{}, "", false
	}
	project, err := state.NewProjectStore(s.Env.SQL, active.ID).Get(r.Context(), strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id")))
	if err != nil {
		http.Error(w, "project not found", http.StatusNotFound)
		return state.Project{}, "", false
	}
	return project, active.ID, true
}

// providerSecretMask is what a page shows instead of a secret it may not
// read. The mask remains the channel pages' own.
const providerSecretMask = "\u2022\u2022\u2022\u2022"

// providerKeyHint is the last four characters of a stored channel secret. A
// value that is still a ${ENV} reference names nothing a hint could show —
// "KEY}" would be noise — so it is masked whole, and so is any value four
// characters or shorter (plan 268: a channel's secret is the plaintext the
// state database holds).
func providerKeyHint(key string) string {
	key = strings.TrimSpace(key)
	if isWholeEnvReference(key) {
		return providerSecretMask
	}
	if key == "" || len(key) <= 4 {
		return providerSecretMask
	}
	return key[len(key)-4:]
}

// isWholeEnvReference reports whether value is exactly one ${NAME} reference.
func isWholeEnvReference(value string) bool {
	v := strings.TrimSpace(value)
	if !strings.HasPrefix(v, "${") || !strings.HasSuffix(v, "}") {
		return false
	}
	return strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(v, "${"), "}")) != ""
}

// hookRow is one row of the settings page's hooks table: one command under one
// matcher of one event. The two indices locate it inside HooksSettings, which
// is what an edit or a delete addresses — both write the whole table back.
type hookRow struct {
	Event      string `json:"event"`
	Matcher    string `json:"matcher"`
	Command    string `json:"command"`
	MatcherIdx int    `json:"matcher_idx"`
	CommandIdx int    `json:"command_idx"`
}

// hookTable flattens the stored map into the table's rows: events in name
// order, then each event's matchers and their commands in the order they are
// written, so the same configuration always renders the same table. The
// command column reads whichever field the hook's kind carries, which is what
// a reader looks for there.
func hookTable(hooks config.HooksSettings) []hookRow {
	events := make([]string, 0, len(hooks))
	for event := range hooks {
		events = append(events, event)
	}
	sort.Strings(events)
	rows := make([]hookRow, 0, len(events))
	for _, event := range events {
		for matcherIdx, matcher := range hooks[event] {
			for commandIdx, cmd := range matcher.Hooks {
				command := cmd.Command
				if command == "" {
					command = cmd.Prompt
				}
				if command == "" {
					command = cmd.URL
				}
				rows = append(rows, hookRow{
					Event:      event,
					Matcher:    matcher.Matcher,
					Command:    command,
					MatcherIdx: matcherIdx,
					CommandIdx: commandIdx,
				})
			}
		}
	}
	return rows
}

// handleHooks reads and writes the hook table. Hooks run commands, so the write
// is validated against the hook schema before it is persisted rather than
// failing later at the moment a hook was supposed to fire.
//
// A read with "page" answers one page of the flattened table (hooks are stored
// as a map of events, which a table cannot page directly); an edit or a delete
// still writes the whole map back, so it reads the unpaged answer first.
func (s *Server) handleHooks(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		cfg, err := s.persistedConfig(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		q := readListQuery(r)
		if !q.Paged {
			writeAgentsJSON(w, map[string]any{
				"hooks":       cfg.Hooks,
				"known_types": config.PersistentHookTypes(),
				"events":      config.HookEventNames(),
			})
			return
		}
		table := hookTable(cfg.Hooks)
		// The search reads the three columns the table shows.
		needle := strings.ToLower(q.Q)
		matched := make([]hookRow, 0, len(table))
		for _, row := range table {
			if q.Q != "" &&
				!strings.Contains(strings.ToLower(row.Event), needle) &&
				!strings.Contains(strings.ToLower(row.Matcher), needle) &&
				!strings.Contains(strings.ToLower(row.Command), needle) {
				continue
			}
			matched = append(matched, row)
		}
		page, servedPage := pageOf(matched, q)
		writeListPage(w, "rows", page, len(matched), servedPage, q, map[string]any{
			"known_types": config.PersistentHookTypes(),
			"events":      config.HookEventNames(),
		})
	case http.MethodPut:
		var req struct {
			Hooks config.HooksSettings `json:"hooks"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := config.ValidateHooksSettings(req.Hooks); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := s.withConfigSection(r.Context(), "hooks", func(cfg *config.Root) error {
			cfg.Hooks = req.Hooks
			return nil
		}); err != nil {
			failConfigSection(w, err)
			return
		}
		writeAgentsJSON(w, s.nextTurnConfigWriteResult(""))
	default:
		http.Error(w, "method", http.StatusMethodNotAllowed)
	}
}

// handleCronSettings reads and writes the install's scheduled-task settings —
// today the conversation retention. It is global configuration, so it is
// served apart from the agent-scoped /cron routes. The write is validated by
// the same function the loader uses, so a value the YAML editor would reject
// never reaches the file from here either.
func (s *Server) handleCronSettings(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		cfg, err := s.persistedConfig(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeAgentsJSON(w, map[string]any{
			"retention_days": cfg.CronRetentionDays(),
			"configured":     cfg.Cron.RetentionDays != nil,
			"default_days":   config.DefaultCronRetentionDays,
			"min_days":       config.MinCronRetentionDays,
			"max_days":       config.MaxCronRetentionDays,
		})
	case http.MethodPut:
		var req struct {
			RetentionDays *int `json:"retention_days"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := config.ValidateCronSection(config.CronSection{RetentionDays: req.RetentionDays}); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := s.withConfigSection(r.Context(), "cron", func(cfg *config.Root) error {
			cfg.Cron = config.CronSection{RetentionDays: req.RetentionDays}
			return nil
		}); err != nil {
			failConfigSection(w, err)
			return
		}
		writeAgentsJSON(w, s.nextTurnConfigWriteResult(""))
	default:
		http.Error(w, "method", http.StatusMethodNotAllowed)
	}
}

// handleRuntimeInfo answers GET /api/runtime: the install facts the settings
// page's runtime tab shows that only the gateway knows — the state it is in,
// the auth mode it reads requests under, how many primary agents are
// configured, and the three directories that hold its data. The version and
// the address the browser reached are the browser's own, so they are not
// repeated here.
func (s *Server) handleRuntimeInfo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	agents := 0
	if resolver, err := s.primaryAgentResolver(); err == nil {
		agents = len(resolver.All())
	}
	payload := map[string]any{
		"status": "ok",
		"agents": agents,
		"home":   s.Home,
		// The data directory's own spelling, beside "state" below: the
		// gateway does not import the bootstrap package for two names.
		"logs_dir":  filepath.Join(s.Home, "logs"),
		"state_dir": filepath.Join(s.Home, "state"),
	}
	writeJSON(w, payload)
}

// --- Cron jobs and heartbeats ---------------------------------------------
//
// A cron job is a standing instruction for the active primary agent: it fires
// a prompt in a fresh session on a schedule and delivers the answer. A
// heartbeat is the other half of the same idea, kept inside one conversation:
// a recurring prompt that fires into that session while it is idle.

type cronJobRequest struct {
	Name     string `json:"name"`
	Schedule string `json:"schedule"`
	Prompt   string `json:"prompt"`
	// Deliver is a pointer so an edit that does not name a delivery target
	// leaves the job's own alone: the table's pause switch sends only
	// {"enabled": …}, and a job must not lose where it posts when it is paused.
	Deliver     *string `json:"deliver"`
	Enabled     *bool   `json:"enabled"`
	RepeatLimit int     `json:"repeat_limit"`
	// ProjectID is ignored on the wire: a job belongs to the project the route
	// names, which the handler supplies.
	ProjectID string `json:"project_id"`
}

func (r cronJobRequest) input() process.CronJobInput {
	in := process.CronJobInput{
		Name:        r.Name,
		Schedule:    r.Schedule,
		Prompt:      r.Prompt,
		Enabled:     r.Enabled,
		RepeatLimit: r.RepeatLimit,
		ProjectID:   r.ProjectID,
	}
	if r.Deliver != nil {
		in.Deliver = *r.Deliver
		in.DeliverSet = true
	}
	return in
}

// cronScope resolves the tenant a standing-work request belongs to. Jobs are
// the active primary agent's, so a request never names an agent: it operates on
// whichever one the runtime is currently bound to.
func (s *Server) cronScope(w http.ResponseWriter) (*process.CronService, string, bool) {
	svc := s.cron()
	if svc == nil {
		http.Error(w, "cron service unavailable", http.StatusServiceUnavailable)
		return nil, "", false
	}
	active, err := s.activePrimarySummary()
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return nil, "", false
	}
	return svc, active.ID, true
}

func (s *Server) handleCronJobs(w http.ResponseWriter, r *http.Request) {
	svc := s.cron()
	if svc == nil {
		http.Error(w, "cron service unavailable", http.StatusServiceUnavailable)
		return
	}
	project, agentID, ok := s.projectScope(w, r)
	if !ok {
		return
	}
	switch r.Method {
	case http.MethodGet:
		jobs, err := svc.ListJobsForProject(r.Context(), agentID, project.ID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		q := readListQuery(r)
		if !q.Paged {
			writeAgentsJSON(w, map[string]any{"agent_id": agentID, "project_id": project.ID, "records": jobs})
			return
		}
		// The search box reads the task's name and what it is asked to do, the
		// two things a person recognises a task by.
		needle := strings.ToLower(q.Q)
		matched := make([]state.CronJob, 0, len(jobs))
		for _, job := range jobs {
			if q.Q != "" &&
				!strings.Contains(strings.ToLower(job.Name), needle) &&
				!strings.Contains(strings.ToLower(job.Prompt), needle) {
				continue
			}
			matched = append(matched, job)
		}
		page, servedPage := pageOf(matched, q)
		writeListPage(w, "records", page, len(matched), servedPage, q, map[string]any{
			"agent_id":   agentID,
			"project_id": project.ID,
		})
	case http.MethodPost:
		var req cronJobRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		in := req.input()
		// The job belongs to the project the route names, not to anything the
		// body claims.
		in.ProjectID = project.ID
		job, err := svc.CreateJob(r.Context(), agentID, in)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeAgentsJSON(w, job)
	default:
		http.Error(w, "method", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleCronJob(w http.ResponseWriter, r *http.Request) {
	svc := s.cron()
	if svc == nil {
		http.Error(w, "cron service unavailable", http.StatusServiceUnavailable)
		return
	}
	project, agentID, ok := s.projectScope(w, r)
	if !ok {
		return
	}
	id := strings.TrimSpace(ParamsFromContext(r.Context()).ByName("jobId"))
	switch r.Method {
	case http.MethodGet:
		job, err := svc.Job(r.Context(), agentID, id)
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		writeAgentsJSON(w, job)
	case http.MethodPut:
		var req cronJobRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		in := req.input()
		in.ProjectID = project.ID
		job, err := svc.UpdateJob(r.Context(), agentID, id, in)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeAgentsJSON(w, job)
	case http.MethodDelete:
		if err := svc.DeleteJob(r.Context(), agentID, id); err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		writeAgentsJSON(w, map[string]any{"deleted": id})
	default:
		http.Error(w, "method", http.StatusMethodNotAllowed)
	}
}

// handleCronJobRun fires a job now without disturbing its schedule. The run is
// asynchronous: its answer lands in the job's run history, which is where a
// surface reads it back.
func (s *Server) handleCronJobRun(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	svc := s.cron()
	if svc == nil {
		http.Error(w, "cron service unavailable", http.StatusServiceUnavailable)
		return
	}
	_, agentID, ok := s.projectScope(w, r)
	if !ok {
		return
	}
	id := strings.TrimSpace(ParamsFromContext(r.Context()).ByName("jobId"))
	if err := svc.RunJobNow(context.Background(), agentID, id); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	writeAgentsJSON(w, map[string]any{"started": id})
}

func (s *Server) handleCronJobRuns(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	svc := s.cron()
	if svc == nil {
		http.Error(w, "cron service unavailable", http.StatusServiceUnavailable)
		return
	}
	_, agentID, ok := s.projectScope(w, r)
	if !ok {
		return
	}
	id := strings.TrimSpace(ParamsFromContext(r.Context()).ByName("jobId"))
	q := readListQuery(r)
	if q.Paged {
		// A table's page replaces the old "limit": the window is page and
		// page_size, and the answer says how many fires the job has in all.
		runs, total, err := svc.JobRunsPage(r.Context(), agentID, id, q.PageSize, (q.Page-1)*q.PageSize)
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		servedPage := min(q.Page, max((total+q.PageSize-1)/q.PageSize, 1))
		writeListPage(w, "runs", runs, total, servedPage, q, map[string]any{"job_id": id})
		return
	}
	limit := 50
	if v := strings.TrimSpace(r.URL.Query().Get("limit")); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			limit = n
		}
	}
	runs, err := svc.JobRuns(r.Context(), agentID, id, limit)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	writeAgentsJSON(w, map[string]any{"job_id": id, "records": runs})
}

// handleHeartbeat reads, sets and clears one session's recurring instruction.
// A heartbeat is part of its conversation, so every method answers only for a
// session this agent owns; another agent's is indistinguishable from none.
func (s *Server) handleHeartbeat(w http.ResponseWriter, r *http.Request) {
	svc, _, ok := s.cronScope(w)
	if !ok {
		return
	}
	requireOwned := func(sid string) bool {
		owned, err := s.sessionOwned(r.Context(), sid)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return false
		}
		if !owned {
			http.NotFound(w, r)
			return false
		}
		return true
	}
	switch r.Method {
	case http.MethodGet:
		sid := strings.TrimSpace(r.URL.Query().Get("session_id"))
		if sid == "" {
			http.Error(w, "session_id is required", http.StatusBadRequest)
			return
		}
		if !requireOwned(sid) {
			return
		}
		hb, err := svc.Heartbeat(r.Context(), sid)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeAgentsJSON(w, map[string]any{"session_id": sid, "heartbeat": heartbeatResponse(hb)})
	case http.MethodPut:
		var req struct {
			SessionID   string `json:"session_id"`
			IntervalSec int    `json:"interval_seconds"`
			Prompt      string `json:"prompt"`
			Paused      bool   `json:"paused"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if strings.TrimSpace(req.SessionID) != "" && !requireOwned(req.SessionID) {
			return
		}
		hb, err := svc.SetHeartbeat(r.Context(), state.Heartbeat{
			SessionID:   strings.TrimSpace(req.SessionID),
			IntervalSec: req.IntervalSec,
			Prompt:      req.Prompt,
		}, req.Paused)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeAgentsJSON(w, heartbeatResponse(&hb))
	case http.MethodDelete:
		sid := strings.TrimSpace(r.URL.Query().Get("session_id"))
		if sid == "" {
			http.Error(w, "session_id is required", http.StatusBadRequest)
			return
		}
		if !requireOwned(sid) {
			return
		}
		if err := svc.ClearHeartbeat(r.Context(), sid); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeAgentsJSON(w, map[string]any{"cleared": sid})
	default:
		http.Error(w, "method", http.StatusMethodNotAllowed)
	}
}

// handleHeartbeats lists the heartbeats on this agent's conversations, each
// with the title of the conversation it belongs to, so a surface can show
// which conversations are being asked again without opening each one.
func (s *Server) handleHeartbeats(w http.ResponseWriter, r *http.Request) {
	svc, agentID, ok := s.cronScope(w)
	if !ok {
		return
	}
	beats, err := svc.ListHeartbeats(r.Context(), agentID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	records := make([]map[string]any, 0, len(beats))
	for i := range beats {
		title, err := s.Sessions.SessionTitle(r.Context(), beats[i].SessionID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		row := heartbeatResponse(&beats[i])
		row["session_title"] = title
		records = append(records, row)
	}
	writeAgentsJSON(w, map[string]any{"records": records})
}

// heartbeatResponse renders a heartbeat for a surface. The pause flag is not
// stored: it is derived here from the schedule, so the wire field a client
// reads stays the same while the store keeps one representation of "paused".
func heartbeatResponse(hb *state.Heartbeat) map[string]any {
	if hb == nil {
		return nil
	}
	out := map[string]any{
		"session_id":       hb.SessionID,
		"interval_seconds": hb.IntervalSec,
		"prompt":           hb.Prompt,
		"paused":           hb.NextRunAt == nil,
	}
	if hb.NextRunAt != nil {
		out["next_run_at"] = *hb.NextRunAt
	}
	if hb.LastFiredAt != nil {
		out["last_fired_at"] = *hb.LastFiredAt
	}
	return out
}

func intFromQuery(raw string, def int) int {
	if v, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && v > 0 {
		return v
	}
	return def
}

type projectPayload struct {
	Name           string `json:"name"`
	Icon           string `json:"icon"`
	Description    string `json:"description"`
	Instructions   string `json:"instructions"`
	Root           string `json:"root"`
	Trust          bool   `json:"trust"`
	MemoryScope    string `json:"memory_scope"`
	ResourceAccess *bool  `json:"resource_access"`
	Pinned         *bool  `json:"pinned"`
	ProjectType    string `json:"project_type"`
	// TaskNotify replaces the batch project's end-of-execution notification
	// targets. A pointer, so "not in this request" and "make it empty" are
	// different requests (plan 151).
	TaskNotify *[]state.TaskNotifyTarget `json:"task_notify"`
	// BatchSandbox sets the batch project's sandbox switch (plans/216). A
	// pointer for the same reason as TaskNotify; unset means "leave it as the
	// project has it", and a request that switches the project to batch with
	// the switch unset takes the install's default.
	BatchSandbox *bool `json:"batch_sandbox"`
}

// projectIsTrusted reads the persisted trust decision for one project root —
// the same record the launch prompt writes and the skill/MCP gates read.
func projectIsTrusted(home string, root string) bool {
	home = strings.TrimSpace(home)
	root = strings.TrimSpace(root)
	if home == "" || root == "" {
		return false
	}
	project, err := safety.ResolveRegisteredProject(root)
	if err != nil {
		return false
	}
	trusted, err := safety.IsTrusted(home, project)
	return err == nil && trusted
}

// batchSandboxDefault is the install's batch.sandbox_default: the sandbox
// switch a new batch project starts with, and the one a project takes when it
// becomes a batch project (plans/216). A build with no configuration loaded
// answers with the setting's own default, which is what an unset setting means.
func (s *Server) batchSandboxDefault() bool {
	if cfg := s.liveCfg(); cfg != nil { // liveCfg: runtime snapshot (plan 217) — must not be persistedConfig
		return cfg.Batch.EffectiveSandboxDefault()
	}
	return config.BatchSection{}.EffectiveSandboxDefault()
}

func (s *Server) projectRow(p state.Project) map[string]any {
	// Always an array: a project that notifies nobody says so with [], never
	// with null.
	taskNotify := p.TaskNotify
	if taskNotify == nil {
		taskNotify = []state.TaskNotifyTarget{}
	}
	return map[string]any{
		"id":              p.ID,
		"name":            p.Name,
		"icon":            p.Icon,
		"description":     p.Description,
		"instructions":    p.Instructions,
		"root":            p.Root,
		"project_key":     p.ProjectKey,
		"memory_scope":    p.MemoryScope,
		"resource_access": p.ResourceAccess,
		"pinned":          p.Pinned,
		"last_attach_dir": p.LastAttachDir,
		"project_type":    state.NormalizeProjectType(p.ProjectType),
		"task_notify":     taskNotify,
		"batch_sandbox":   p.BatchSandbox,
		"created_at":      p.CreatedAt,
		"updated_at":      p.UpdatedAt,
		// trust_level: a root nobody has judged yet asks for the trust prompt
		// before it can be used. missing: the root is no longer a directory —
		// the lists leave such a project out (visibleProjects), and a single
		// read still reports the fact.
		"trust_level": projectTrustLevel(s.Home, p.Root),
		"missing":     !hostDirExists(p.Root),
	}
}

// projectRows answers a project page's rows: the stored project, the facts a
// table draws beside it (a trust decision, a missing root) and the count of
// the project's conversations — one grouped query for the whole page, not one
// per row.
func (s *Server) projectRows(ctx context.Context, projects []state.Project) ([]map[string]any, error) {
	ids := make([]string, 0, len(projects))
	for _, p := range projects {
		ids = append(ids, p.ID)
	}
	counts := map[string]int{}
	if s.Sessions != nil {
		var err error
		if counts, err = s.Sessions.ConversationCountsByProject(ctx, ids); err != nil {
			return nil, err
		}
	}
	rows := make([]map[string]any, 0, len(projects))
	for _, p := range projects {
		row := s.projectRow(p)
		row["session_count"] = counts[p.ID]
		rows = append(rows, row)
	}
	return rows, nil
}

func (s *Server) handleProjectsList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	store := s.projectStore()
	if store == nil {
		http.Error(w, "projects unavailable", http.StatusServiceUnavailable)
		return
	}
	q := readListQuery(r)
	// require_dir narrows the answer to projects the composer can open: its
	// project picker offers a directory that is gone to nobody (owner
	// 2026-11-28). Every other reader — the project table, the chat drawer's
	// filter, the folder dialog — keeps those rows: a project whose directory
	// is gone still owns its conversations, and they stay readable.
	requireDir, _ := strconv.ParseBool(strings.TrimSpace(r.URL.Query().Get("require_dir")))
	if !q.Paged {
		// The chat project picker and the folder dialog read this list whole,
		// windowed by their own limit/offset: only a table pages it.
		query := r.URL.Query()
		limit := intFromQuery(query.Get("limit"), 50)
		offset := intFromQuery(query.Get("offset"), 0)
		opts := state.ListProjectsOptions{
			Search: strings.TrimSpace(query.Get("search")),
			Sort:   strings.TrimSpace(query.Get("sort")),
		}
		projects := []state.Project{}
		if requireDir {
			visible, err := visibleProjects(r.Context(), store, opts)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			if offset < len(visible) {
				projects = visible[offset:min(offset+limit, len(visible))]
			}
		} else {
			listed, err := store.ListProjects(r.Context(), opts, limit, offset)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			projects = listed
		}
		rows, err := s.projectRows(r.Context(), projects)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"projects": rows})
		return
	}
	// "q" is the table's search box; "search" is the picker's, and a request
	// carrying only that must still filter.
	search := q.Q
	if search == "" {
		search = strings.TrimSpace(r.URL.Query().Get("search"))
	}
	opts := state.ListProjectsOptions{Search: search, Sort: q.Sort}
	if q.Order != "" {
		desc := q.Order == "desc"
		opts.Desc = &desc
	}
	var projects []state.Project
	var total, servedPage int
	if requireDir {
		visible, err := visibleProjects(r.Context(), store, opts)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		// The page and its total both count what the caller may open, not what
		// the table holds.
		projects, servedPage = pageOf(visible, q)
		total = len(visible)
	} else {
		listed, count, err := store.ListProjectsPage(r.Context(), opts, q.PageSize, (q.Page-1)*q.PageSize)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		projects, total = listed, count
		// The store read the last page when the request asked past it; the
		// answer names the page it actually served.
		servedPage = min(q.Page, max((total+q.PageSize-1)/q.PageSize, 1))
	}
	rows, err := s.projectRows(r.Context(), projects)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeListPage(w, "projects", rows, total, servedPage, q, nil)
}

// projectScanWindow is how many rows one read of the store's own project
// windows takes. The store clamps a read to this same ceiling.
const projectScanWindow = 500

// visibleProjects reads the projects matching opts and drops the ones whose
// root is no longer a directory on this host — the answer a composer's project
// picker asks for with require_dir, because such a project cannot be opened.
// Whether a root exists is a host fact no database can answer, so this walks
// the store's windows (in its own order) and filters here; an install keeps
// tens of projects, and only a request that asks pays the walk.
func visibleProjects(ctx context.Context, store *state.ProjectStore, opts state.ListProjectsOptions) ([]state.Project, error) {
	visible := make([]state.Project, 0, 16)
	for offset := 0; ; offset += projectScanWindow {
		page, err := store.ListProjects(ctx, opts, projectScanWindow, offset)
		if err != nil {
			return nil, err
		}
		for _, project := range page {
			if hostDirExists(project.Root) {
				visible = append(visible, project)
			}
		}
		if len(page) < projectScanWindow {
			return visible, nil
		}
	}
}

// handleProjectDefaultType answers the type a folder would get if it were
// registered as a project right now — the new-project dialog's preselected
// value. It only reads filesystem markers: no project row is created and no
// trust decision is written. "source" says why the type is what it is, so the
// dialog can explain the default instead of just showing it.
func (s *Server) handleProjectDefaultType(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	root := strings.TrimSpace(r.URL.Query().Get("root"))
	if root == "" {
		http.Error(w, "root is required", http.StatusBadRequest)
		return
	}
	root, err := state.ValidateProjectRoot(s.Home, root)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	projectType, err := state.DefaultProjectTypeForRoot(root)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	source := "non_git"
	if projectType == state.ProjectTypeCoding {
		source = "git_worktree"
	}
	writeJSON(w, map[string]any{"project_type": projectType, "source": source})
}

// handleProjectsCreate creates a project. The trust flag must be an explicit
// operator choice: the request has to carry "trust": true to record one, and
// the response says which decision was recorded. A batch project records none:
// it needs none (owner 2026-11-25).
func (s *Server) handleProjectsCreate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	store := s.projectStore()
	if store == nil {
		http.Error(w, "projects unavailable", http.StatusServiceUnavailable)
		return
	}
	var body projectPayload
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	root, err := state.ValidateProjectRoot(s.Home, body.Root)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(body.Name) == "" {
		http.Error(w, "name is required", http.StatusBadRequest)
		return
	}
	resourceAccess := true
	if body.ResourceAccess != nil {
		resourceAccess = *body.ResourceAccess
	}
	projectType, err := state.ResolveProjectTypeForRoot(body.ProjectType, root)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": "project_type_invalid"})
		return
	}
	p, err := store.Create(r.Context(), state.CreateProjectInput{
		Name:           body.Name,
		Icon:           body.Icon,
		Description:    body.Description,
		Instructions:   body.Instructions,
		Root:           root,
		ProjectKey:     state.ProjectKeyForRoot(root),
		MemoryScope:    body.MemoryScope,
		ResourceAccess: resourceAccess,
		ProjectType:    projectType,
		// A batch project copies the install's default at the moment it is
		// created and owns the value from then on (plans/216).
		BatchSandbox: config.BoolPtr(s.batchSandboxDefault()),
	})
	if errors.Is(err, state.ErrProjectRootTaken) {
		// One project per (agent, root): the row the caller collided with is
		// handed back so the client can open it instead.
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": "project_root_taken", "project": s.projectRow(p)})
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	// An explicit trust decision is the client's to record. A project created as
	// a batch project records nothing: it needs no trust record, because its
	// loaders read its type (owner 2026-11-25).
	trustRecorded := false
	if body.Trust {
		if err := safety.MarkTrusted(s.Home, safety.Project{Root: root}); err == nil {
			trustRecorded = true
		}
	}
	row := s.projectRow(p)
	row["trust_recorded"] = trustRecorded
	if !trustRecorded && body.Trust {
		row["trust_error"] = "the trust decision could not be recorded"
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(row)
}

func (s *Server) handleProjectOne(w http.ResponseWriter, r *http.Request) {
	store := s.projectStore()
	if store == nil {
		http.Error(w, "projects unavailable", http.StatusServiceUnavailable)
		return
	}
	id := strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id"))
	p, err := store.Get(r.Context(), id)
	if err != nil {
		http.Error(w, "project not found", http.StatusNotFound)
		return
	}
	switch r.Method {
	case http.MethodGet:
		row := s.projectRow(p)
		// The detail page's trust gate reads this: without it, a project the
		// user already trusted shows the gate again on every reload.
		row["trusted"] = projectIsTrusted(s.Home, p.Root)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(row)
	case http.MethodPatch:
		var body projectPayload
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		in := state.UpdateProjectInput{}
		if body.Name != "" {
			in.Name = &body.Name
		}
		in.Icon = &body.Icon
		in.Description = &body.Description
		in.Instructions = &body.Instructions
		if body.MemoryScope != "" {
			in.MemoryScope = &body.MemoryScope
		}
		if body.ProjectType != "" {
			typeIn, err := process.ProjectTypeInput(p.ProjectType, body.ProjectType, s.batchSandboxDefault())
			if err != nil {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": "project_type_invalid"})
				return
			}
			in.ProjectType = typeIn.ProjectType
			if body.BatchSandbox == nil {
				in.BatchSandbox = typeIn.BatchSandbox
			}
		}
		if body.ResourceAccess != nil {
			in.ResourceAccess = body.ResourceAccess
		}
		if body.BatchSandbox != nil {
			in.BatchSandbox = body.BatchSandbox
		}
		if body.TaskNotify != nil {
			if err := validateTaskNotifyTargets(*body.TaskNotify); err != nil {
				writeJSONStatus(w, http.StatusBadRequest, map[string]any{"error": "task_notify_invalid"})
				return
			}
			in.TaskNotify = body.TaskNotify
		}
		updated, err := store.Update(r.Context(), id, in)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		// An explicit trust decision is the client's to record; a project that
		// merely became a batch project records nothing (owner 2026-11-25).
		if body.Trust {
			_ = safety.MarkTrusted(s.Home, safety.Project{Root: updated.Root})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(s.projectRow(updated))
	default:
		http.Error(w, "method", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleProjectPin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	store := s.projectStore()
	if store == nil {
		http.Error(w, "projects unavailable", http.StatusServiceUnavailable)
		return
	}
	var body struct {
		Pinned bool `json:"pinned"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&body)
	if err := store.SetPinned(r.Context(), strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id")), body.Pinned); err != nil {
		http.Error(w, "project not found", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "pinned": body.Pinned})
}

// validateTaskNotifyTargets refuses a notification target list the gateway
// cannot deliver to: every entry names a channel this build can build and a
// recipient on it. pkg/state only trims and deduplicates — the channel kinds
// are known here (plan 151).
func validateTaskNotifyTargets(targets []state.TaskNotifyTarget) error {
	for _, target := range targets {
		kind := strings.ToLower(strings.TrimSpace(target.Channel))
		if kind == "" || !slices.Contains(channel.ChannelKinds, kind) {
			return fmt.Errorf("task_notify channel %q is not a channel kind", target.Channel)
		}
		if strings.TrimSpace(target.Target) == "" {
			return fmt.Errorf("task_notify target for %s is empty", kind)
		}
	}
	return nil
}

// channelTarget is one (channel, target) pair a project's tasks can be
// notified to, with the label that helps a person recognise it.
type channelTarget struct {
	channel  string
	target   string
	label    string
	lastSeen int64
}

// handleProjectChannelTargets lists the chats this project's channels have
// spoken with, as the (channel, target) pairs a task_notify setting can name:
// the peers whose messages opened a task, and the conversations a channel
// opened in the project. A settings page offers them instead of asking a person
// to type a raw platform id (plan 151).
func (s *Server) handleProjectChannelTargets(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	store := s.projectStore()
	if store == nil {
		http.Error(w, "projects unavailable", http.StatusServiceUnavailable)
		return
	}
	ctx := r.Context()
	projectID := pathParam(r, "id")
	project, err := store.Get(ctx, projectID)
	if err != nil {
		http.Error(w, "project not found", http.StatusNotFound)
		return
	}
	seen := map[channelTarget]bool{}
	items := make([]channelTarget, 0, 8)
	add := func(item channelTarget) {
		item.channel = strings.ToLower(strings.TrimSpace(item.channel))
		item.target = strings.TrimSpace(item.target)
		if item.channel == "" || item.target == "" {
			return
		}
		key := channelTarget{channel: item.channel, target: item.target}
		if seen[key] {
			return
		}
		seen[key] = true
		items = append(items, item)
	}
	// The peers whose messages opened tasks: origin_ref is the channel's own
	// record of who spoke, and unwrapping it is how the wrapped conversation
	// id becomes the recipient id the channel delivers to.
	if rows, _, err := store.ListTasksPage(ctx, project.ID, state.ListTasksOptions{Origin: state.TaskOriginChannel}, 200, 0); err != nil {
		slog.Warn("channel targets: tasks", "project", project.ID, "err", err)
	} else {
		for _, row := range rows {
			ref, ok := parseChannelTaskRef(row.OriginRef)
			if !ok {
				continue
			}
			_, target := state.UnwrapProjectChannelSession(ref.Channel, ref.Session)
			add(channelTarget{channel: ref.Channel, target: target, label: row.Title, lastSeen: row.CreatedAt})
		}
	}
	// The conversations the project's channels opened, whether or not their
	// message became a task: a channel that has been talked to at all is one a
	// person may want notifications on.
	if s.Sessions != nil {
		kinds := s.projectChannelKinds(ctx, project.ID)
		if sessions, err := s.Sessions.ProjectChannelSessions(ctx, project.ID, 0); err != nil {
			slog.Warn("channel targets: sessions", "project", project.ID, "err", err)
		} else {
			for _, session := range sessions {
				for _, kind := range kinds {
					owner, target := state.UnwrapProjectChannelSession(kind, session.ID)
					if owner != project.ID || target == "" || target == session.ID {
						continue
					}
					add(channelTarget{channel: kind, target: target, label: session.Title, lastSeen: session.UpdatedAt})
				}
			}
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].lastSeen != items[j].lastSeen {
			return items[i].lastSeen > items[j].lastSeen
		}
		if items[i].channel != items[j].channel {
			return items[i].channel < items[j].channel
		}
		return items[i].target < items[j].target
	})
	if len(items) > channelTargetsLimit {
		items = items[:channelTargetsLimit]
	}
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		out = append(out, map[string]any{
			"channel":   item.channel,
			"target":    item.target,
			"label":     item.label,
			"last_seen": item.lastSeen,
		})
	}
	writeJSON(w, map[string]any{"items": out})
}

// channelTargetsLimit bounds the list a settings page is offered: past this,
// the search box is what narrows it, not scrolling.
const channelTargetsLimit = 100

// projectChannelKinds names the channel kinds the project actually runs. A
// project's conversation ids carry the channel's prefix and the project's
// stamp, so these are the only kinds that can have opened one (plan 151).
func (s *Server) projectChannelKinds(ctx context.Context, projectID string) []string {
	store := s.projectStore()
	if store == nil {
		return nil
	}
	channels := s.projectChannelStore(store.AgentID())
	if channels == nil {
		return nil
	}
	rows, err := channels.List(ctx, projectID)
	if err != nil {
		slog.Warn("channel targets: project channels", "project", projectID, "err", err)
		return nil
	}
	kinds := make([]string, 0, len(rows))
	for _, row := range rows {
		if kind := strings.TrimSpace(row.Kind); kind != "" {
			kinds = append(kinds, kind)
		}
	}
	return kinds
}

func (s *Server) handleProjectDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	store := s.projectStore()
	if store == nil {
		http.Error(w, "projects unavailable", http.StatusServiceUnavailable)
		return
	}
	err := store.Delete(r.Context(), strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id")))
	switch {
	case errors.Is(err, state.ErrProjectBusy):
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": "project_busy"})
		return
	case err != nil:
		http.Error(w, "project not found", http.StatusNotFound)
		return
	}
	if s.Env != nil {
		if pool := s.Env.RunnerPool(); pool != nil {
			pool.RebindAgent(s.Runner.AgentName)
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
}

// handleProjectDeletePreview reports what deleting a project would take with
// it, so a confirmation dialog can show the counts before the user commits.
func (s *Server) handleProjectDeletePreview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	store := s.projectStore()
	if store == nil {
		http.Error(w, "projects unavailable", http.StatusServiceUnavailable)
		return
	}
	sessions, cronJobs, running, err := store.DeletePreview(r.Context(), strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id")))
	if errors.Is(err, state.ErrProjectNotFound) {
		http.Error(w, "project not found", http.StatusNotFound)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"sessions": sessions, "cron_jobs": cronJobs, "running": running})
}

// handleProjectSessionsCreate opens a new session inside one project: the
// session's cwd is the project root and its project binding decides which
// pooled runner serves it. That identity is given to the session at birth;
// it never goes through the store's process-wide defaults.
func (s *Server) handleProjectSessionsCreate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	store := s.projectStore()
	if store == nil {
		http.Error(w, "projects unavailable", http.StatusServiceUnavailable)
		return
	}
	p, err := store.Get(r.Context(), strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id")))
	if err != nil {
		http.Error(w, "project not found", http.StatusNotFound)
		return
	}
	var body struct {
		Title string `json:"title"`
		// TaskID names an existing task of this project: the call opens one
		// more execution of it instead of a new task. Empty means "a new
		// task", whose first message is its input.
		TaskID string `json:"task_id"`
		// ExternalRef is the caller's own handle for the task, echoed back on
		// every read so an integrating system can correlate.
		ExternalRef string `json:"external_ref"`
		// Origin says which door the task came in by (api | web), default api.
		Origin string `json:"origin"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&body)
	// No title leaves the session unnamed, so its first message names it.
	title := strings.TrimSpace(body.Title)
	taskID := strings.TrimSpace(body.TaskID)
	if p.ProjectType != state.ProjectTypeBatch {
		if taskID != "" {
			writeJSONStatus(w, http.StatusBadRequest, map[string]any{"error": "task_id_requires_batch_project"})
			return
		}
		res, err := s.createSessionWithBirth(r.Context(), title, p, state.SessionSourceConversation)
		if err != nil {
			if errors.Is(err, errSessionsDisabled) {
				http.Error(w, "sessions disabled", http.StatusServiceUnavailable)
				return
			}
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		res.Project = s.projectRow(p)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(res)
		return
	}
	s.handleBatchProjectSessionCreate(w, r, store, p, title, taskID, body.ExternalRef, body.Origin)
}

// handleBatchProjectSessionCreate opens a task or one more execution of one.
// Every conversation of a batch project is an execution from the moment it
// exists, so this is the only door that creates one: a batch conversation
// without an execution row would have nothing to run.
func (s *Server) handleBatchProjectSessionCreate(w http.ResponseWriter, r *http.Request, store *state.ProjectStore, p state.Project, title, taskID, externalRef, origin string) {
	ctx := r.Context()
	switch origin = strings.TrimSpace(origin); origin {
	case "":
		origin = state.TaskOriginAPI
	case state.TaskOriginAPI, state.TaskOriginWeb:
	default:
		writeJSONStatus(w, http.StatusBadRequest, map[string]any{"error": "task_origin_invalid"})
		return
	}
	var task state.Task
	var err error
	newTask := taskID == ""
	if newTask {
		task, err = store.CreateTask(ctx, state.Task{
			ProjectID:   p.ID,
			Title:       title,
			ExternalRef: externalRef,
			Origin:      origin,
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	} else {
		task, err = store.GetTask(ctx, taskID)
		if err != nil || task.ProjectID != p.ID {
			writeJSONStatus(w, http.StatusNotFound, map[string]any{"error": "task_not_found"})
			return
		}
	}
	// A new task's first conversation carries the task's own first message as
	// its title (empty names it later, from that message). A new execution is
	// named after the task and its sequence number, which only exists once the
	// execution does.
	sessionTitle := title
	if !newTask {
		sessionTitle = task.Title
	}
	res, err := s.createSessionWithBirth(ctx, sessionTitle, p, state.SessionSourceConversation)
	if err != nil {
		if errors.Is(err, errSessionsDisabled) {
			http.Error(w, "sessions disabled", http.StatusServiceUnavailable)
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	exec, err := store.AddTaskExecution(ctx, task.ID, res.ID, p.Root)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if !newTask {
		// Now that the sequence is known the conversation can say which
		// execution of the task it is; writing it earlier would have meant
		// guessing.
		_ = s.Sessions.SetTitle(ctx, res.ID, fmt.Sprintf("%s #%d", task.Title, exec.Seq))
		res.Title = fmt.Sprintf("%s #%d", task.Title, exec.Seq)
	}
	execDirs := []string{"inputs", "outputs", ".work"}
	for _, dir := range execDirs {
		if err := os.MkdirAll(filepath.Join(exec.Workspace, dir), 0o755); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}
	if exec.Seq > 1 {
		// A re-run starts with the inputs the previous execution was given:
		// the task's content did not change, so neither did what it was handed.
		previous := state.TaskWorkspaceDir(p.Root, task.ID, exec.Seq-1)
		if err := copyTaskInputs(filepath.Join(previous, "inputs"), filepath.Join(exec.Workspace, "inputs")); err != nil {
			// The execution is unusable with half its inputs, so its directory
			// goes. The rows stay: the execution is pending and readable, which
			// is how the caller sees what happened.
			_ = os.RemoveAll(exec.Workspace)
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}
	workspaceRel := exec.Workspace
	if rel, relErr := filepath.Rel(p.Root, exec.Workspace); relErr == nil {
		workspaceRel = filepath.ToSlash(rel)
	}
	writeJSONStatus(w, http.StatusCreated, map[string]any{
		"id":      res.ID,
		"title":   res.Title,
		"project": s.projectRow(p),
		"task": map[string]any{
			"id":           task.ID,
			"title":        task.Title,
			"external_ref": task.ExternalRef,
			"origin":       task.Origin,
		},
		"execution": map[string]any{
			"seq":           exec.Seq,
			"status":        exec.Status,
			"workspace":     exec.Workspace,
			"workspace_rel": workspaceRel,
		},
	})
}

// bindSessionToProject ties a session to one project: the project store's
// binding, which lists the session under the project, and the runner pool's,
// which decides which pooled runner serves it. A project session a page opens
// and a fire of a project's job take the same path, so the fire's conversation
// runs with the project's tools and instructions from its first turn.
func (s *Server) bindSessionToProject(ctx context.Context, sessionID string, p state.Project) error {
	if err := s.projectStore().BindSession(ctx, sessionID, p.ID); err != nil {
		return err
	}
	if s.Env != nil {
		s.Env.EnsureRunnerPool()
		if pool := s.Env.RunnerPool(); pool != nil {
			// Pre-building the runner here means the first message in the
			// session does not pay for it. A failure is not fatal:
			// the first turn resolves lazily instead.
			_ = pool.BindSession(ctx, sessionID, p.ID)
		}
	}
	return nil
}

func (s *Server) handleProjectSessionsList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	store := s.projectStore()
	if store == nil {
		http.Error(w, "projects unavailable", http.StatusServiceUnavailable)
		return
	}
	if s.Sessions == nil {
		http.Error(w, "sessions disabled", http.StatusServiceUnavailable)
		return
	}
	q := readListQuery(r)
	if !q.Paged {
		query := r.URL.Query()
		sessions, err := s.Sessions.ListSessionsForProject(r.Context(), strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id")), intFromQuery(query.Get("limit"), 50), intFromQuery(query.Get("offset"), 0))
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		rows := make([]map[string]any, 0, len(sessions))
		for _, item := range sessions {
			rows = append(rows, map[string]any{"id": item.ID, "title": sessionDisplayTitle(item), "updated_at": item.UpdatedAt})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"sessions": rows})
		return
	}
	projectID := strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id"))
	sessions, total, err := s.Sessions.ListSessionsForProjectPage(r.Context(), projectID, state.ProjectSessionsQuery{
		Search: q.Q,
		Sort:   q.Sort,
		Desc:   q.desc(true),
	}, q.PageSize, (q.Page-1)*q.PageSize)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// Every heartbeat of the agent is read once for the whole page: a project's
	// conversations are a handful, and one query beats one per row.
	beats := s.activeHeartbeatRows(r.Context())
	rows := make([]map[string]any, 0, len(sessions))
	for _, item := range sessions {
		row := map[string]any{
			"id":         item.ID,
			"title":      sessionTitleOrEmpty(item.ID, item.Title),
			"created_at": item.CreatedAt,
			"updated_at": item.UpdatedAt,
			// A session that never pinned a model answers an empty name — never
			// the agent's default — and the table draws its own placeholder.
			"model":         item.Model,
			"message_count": item.MessageCount,
			// The type this conversation froze at birth — the project's
			// current type may have moved on since.
			"project_type": item.ProjectType,
		}
		if beat, ok := beats[item.ID]; ok {
			row["heartbeat"] = beat
		}
		rows = append(rows, row)
	}
	servedPage := min(q.Page, max((total+q.PageSize-1)/q.PageSize, 1))
	writeListPage(w, "sessions", rows, total, servedPage, q, nil)
}

// activeHeartbeatRows reads every heartbeat on the active primary agent's
// conversations once, keyed by session, so a conversation table can draw its
// heartbeat column without a lookup per row. A missing cron service or primary
// agent answers an empty map: the column is then simply not drawn, and the list
// still answers. It never writes to the response — a caller that cannot read
// heartbeats must still get its rows.
func (s *Server) activeHeartbeatRows(ctx context.Context) map[string]map[string]any {
	beats := map[string]map[string]any{}
	svc := s.cron()
	if svc == nil {
		return beats
	}
	active, err := s.activePrimarySummary()
	if err != nil {
		return beats
	}
	list, err := svc.ListHeartbeats(ctx, active.ID)
	if err != nil {
		return beats
	}
	for i := range list {
		full := heartbeatResponse(&list[i])
		beats[list[i].SessionID] = map[string]any{
			"interval_seconds": full["interval_seconds"],
			"paused":           full["paused"],
		}
	}
	return beats
}

// The cron schedule preview: a pure function over the engine's own parser, so
// the builder a web user fills in and the scheduler that later fires the job
// can never disagree about what an expression means.

// cronPreviewNext is how many upcoming fire times a preview shows. Three is
// enough to see the shape of a schedule without paging.
const cronPreviewNext = 3

func (s *Server) handleCronPreview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Schedule string `json:"schedule"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	raw := strings.TrimSpace(body.Schedule)
	response := map[string]any{"raw": raw, "valid": false}
	if raw != "" {
		schedule, err := turn.ParseSchedule(raw, time.Now())
		if err != nil {
			// A preview of a not-yet-valid expression is the endpoint's
			// normal job, not an error condition: the builder shows the
			// engine's own message while the user is still typing.
			response["error"] = err.Error()
		} else {
			response["valid"] = true
			response["kind"] = string(schedule.ScheduleKind)
			next := make([]string, 0, cronPreviewNext)
			after := time.Now()
			for len(next) < cronPreviewNext {
				at, ok := schedule.Next(after)
				if !ok {
					break
				}
				next = append(next, at.Format(time.RFC3339))
				after = at
			}
			response["next"] = next
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(response)
}

// agentRuleFiles is the primary agent's instruction-file whitelist. It
// mirrors pkg/home's orderedBootstrapFiles (AGENTS.md/SOUL.md/USER.md): the
// files the workspace bootstrap seeds are the files this surface may create
// and edit. A change in what the assembler reads must be made there first,
// then mirrored here.
var agentRuleFiles = []string{"AGENTS.md", "SOUL.md", "USER.md"}

// projectRuleFile is the only instruction file a project layer carries.
const projectRuleFile = "FOREBRAIN.md"

// ruleFileBudgetRunes is the per-file instruction budget the assembler applies
// to this install: the configured total divided by ten, clamped to
// [2048, 12000] — the same rule pkg/assembly builds the rules body with, so
// the editor's warning and the assembler's cut can never disagree.
func (s *Server) ruleFileBudgetRunes(ctx context.Context) int {
	total := 120_000
	if s != nil && s.Env != nil {
		if cfg, err := s.Env.ComposedPersistedConfig(ctx); err == nil {
			total = cfg.Agents.Defaults.ContextInject.MaxPreHookRulesCharsOr(120_000)
		}
	}
	return assembly.PerFileRulesBudget(total)
}

const rulesBodyLimit = 64 << 10

func isAgentRuleFile(name string) bool {
	for _, candidate := range agentRuleFiles {
		if candidate == name {
			return true
		}
	}
	return false
}

type ruleFileRow struct {
	Name      string `json:"name"`
	Exists    bool   `json:"exists"`
	SizeBytes int64  `json:"size_bytes,omitempty"`
	UpdatedAt int64  `json:"updated_at,omitempty"`
}

func (s *Server) handleAgentRuleFiles(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	root := s.activeWorkspaceRoot()
	rows := make([]ruleFileRow, 0, len(agentRuleFiles))
	for _, name := range agentRuleFiles {
		row := ruleFileRow{Name: name}
		if info, err := os.Stat(filepath.Join(root, name)); err == nil {
			row.Exists = true
			row.SizeBytes = info.Size()
			row.UpdatedAt = info.ModTime().Unix()
		}
		rows = append(rows, row)
	}
	q := readListQuery(r)
	if !q.Paged {
		writeJSON(w, map[string]any{"files": rows})
		return
	}
	// The purpose column is a locale string the page derives from the file
	// name, so the name is the only text the server holds to search.
	matched := make([]ruleFileRow, 0, len(rows))
	for _, row := range rows {
		if q.Q != "" && !strings.Contains(strings.ToLower(row.Name), strings.ToLower(q.Q)) {
			continue
		}
		matched = append(matched, row)
	}
	page, servedPage := pageOf(matched, q)
	writeListPage(w, "files", page, len(matched), servedPage, q, nil)
}

func (s *Server) handleAgentRuleFile(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(pathParam(r, "name"))
	if !isAgentRuleFile(name) {
		http.Error(w, "unsupported rule file", http.StatusBadRequest)
		return
	}
	root := s.activeWorkspaceRoot()
	full := filepath.Join(root, name)
	switch r.Method {
	case http.MethodGet:
		content, exists, err := readRuleFile(full)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]any{"name": name, "exists": exists, "content": content})
	case http.MethodPut:
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, rulesBodyLimit))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := os.WriteFile(full, body, 0o644); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		budget := s.ruleFileBudgetRunes(r.Context())
		answer := map[string]any{"name": name, "bytes": len(body), "budget": budget}
		if utf8.RuneCountInString(string(body)) > budget {
			answer["warning"] = "exceeds_assembly_budget"
		}
		writeJSON(w, answer)
	default:
		http.Error(w, "method", http.StatusMethodNotAllowed)
	}
}

// readRuleFile reads one instruction file for the editor. A file that does
// not exist yet is an empty, not-yet-created file — the same answer shape as
// one that does, so the editor never has to tell content from a status reply.
func readRuleFile(full string) (content string, exists bool, err error) {
	body, err := os.ReadFile(full)
	if err != nil {
		if os.IsNotExist(err) {
			return "", false, nil
		}
		return "", false, err
	}
	return string(body), true, nil
}

// projectRuleLayers lists the directories a project's FOREBRAIN.md chain is
// kept in: the root ("") and its first-level subdirectories, sorted. A
// symlinked directory is not a layer of this project — it may lead anywhere —
// and .git is the repository's own machinery. ReadDir reports a link as a
// link rather than as what it points to, so IsDir leaves links out.
func projectRuleLayers(projectRoot string) []string {
	layers := []string{""}
	entries, err := os.ReadDir(projectRoot)
	if err != nil {
		return layers
	}
	for _, entry := range entries {
		if !entry.IsDir() || entry.Name() == ".git" {
			continue
		}
		layers = append(layers, entry.Name())
	}
	sort.Strings(layers[1:])
	return layers
}

// projectRuleCreateLimit caps the create dropdown: a project with more
// first-level directories than this is curated from the file system, not a
// dropdown. Existing files are listed and editable whatever the count.
const projectRuleCreateLimit = 50

func (s *Server) projectForRules(w http.ResponseWriter, r *http.Request) (root string, ok bool) {
	store := s.projectStore()
	if store == nil {
		http.Error(w, "projects unavailable", http.StatusServiceUnavailable)
		return "", false
	}
	p, err := store.Get(r.Context(), pathParam(r, "projectId"))
	if err != nil {
		http.Error(w, "project not found", http.StatusNotFound)
		return "", false
	}
	return p.Root, true
}

// projectRulePath maps the ?dir= layer onto its FOREBRAIN.md. Only a layer
// projectRuleLayers lists is accepted, so the editor can neither reach past
// the first level, nor into .git, nor through a symlinked directory.
func projectRulePath(projectRoot, dir string) (string, bool) {
	dir = strings.TrimSpace(dir)
	for _, layer := range projectRuleLayers(projectRoot) {
		if layer == dir {
			return filepath.Join(projectRoot, dir, projectRuleFile), true
		}
	}
	return "", false
}

func (s *Server) handleProjectRuleFiles(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	projectRoot, ok := s.projectForRules(w, r)
	if !ok {
		return
	}
	type row struct {
		Dir       string `json:"dir"`
		Exists    bool   `json:"exists"`
		SizeBytes int64  `json:"size_bytes,omitempty"`
		UpdatedAt int64  `json:"updated_at,omitempty"`
	}
	// The file list is the chain as it stands — the root, always, and every
	// layer that holds a FOREBRAIN.md; the create dropdown offers the
	// subdirectory layers that do not yet (the root row is already listed,
	// so opening it is how its file is created).
	rows := []row{}
	creatable := []string{}
	for _, dir := range projectRuleLayers(projectRoot) {
		item := row{Dir: dir}
		if info, err := os.Stat(filepath.Join(projectRoot, dir, projectRuleFile)); err == nil {
			item.Exists = true
			item.SizeBytes = info.Size()
			item.UpdatedAt = info.ModTime().Unix()
		}
		if item.Exists || dir == "" {
			rows = append(rows, item)
		}
		if !item.Exists && dir != "" && len(creatable) < projectRuleCreateLimit {
			creatable = append(creatable, dir)
		}
	}
	q := readListQuery(r)
	if !q.Paged {
		writeJSON(w, map[string]any{"files": rows, "create": creatable})
		return
	}
	// The file column reads `dir/FOREBRAIN.md`, and the name is the same for
	// every row, so the directory is the only text worth searching.
	needle := strings.ToLower(q.Q)
	matched := make([]row, 0, len(rows))
	for _, item := range rows {
		if q.Q != "" && !strings.Contains(strings.ToLower(item.Dir), needle) {
			continue
		}
		matched = append(matched, item)
	}
	page, servedPage := pageOf(matched, q)
	// The layers with no file yet are not a list the table pages through: they
	// are what the create dialog offers, and they stay whole whatever the search
	// leaves.
	writeListPage(w, "files", page, len(matched), servedPage, q, map[string]any{"create": creatable})
}

func (s *Server) handleProjectRuleFile(w http.ResponseWriter, r *http.Request) {
	projectRoot, ok := s.projectForRules(w, r)
	if !ok {
		return
	}
	full, valid := projectRulePath(projectRoot, r.URL.Query().Get("dir"))
	if !valid {
		http.Error(w, "unsupported directory", http.StatusBadRequest)
		return
	}
	switch r.Method {
	case http.MethodGet:
		content, exists, err := readRuleFile(full)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]any{"dir": strings.TrimSpace(r.URL.Query().Get("dir")), "exists": exists, "content": content})
	case http.MethodPut:
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, rulesBodyLimit))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if err := os.WriteFile(full, body, 0o644); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		budget := s.ruleFileBudgetRunes(r.Context())
		answer := map[string]any{"bytes": len(body), "budget": budget}
		if utf8.RuneCountInString(string(body)) > budget {
			answer["warning"] = "exceeds_assembly_budget"
		}
		writeJSON(w, answer)
	default:
		http.Error(w, "method", http.StatusMethodNotAllowed)
	}
}

// --- Approval presets --------------------------------------------------------

type approvalDefaultAnswer struct {
	Current     *string `json:"current"`
	Description string  `json:"description,omitempty"`
	// Effective is the preset actually executing. Nothing narrows a stored
	// preset any more (plan 203): full access runs wherever it was picked, so
	// Effective equals Current except for the batch posture. Source is who set
	// the stored row (picker | yolo | observed) — backend and logs only, the
	// surfaces never label it.
	Effective *string `json:"effective,omitempty"`
	Source    string  `json:"source,omitempty"`
}

// handleApprovalDefaultGet reports the global approval preset: the setting a
// new conversation starts from (plan 203 §2b). It is the stored value itself
// rather than a guess matched from a mode and a sandbox mode that used to be
// configured apart, so the page shows exactly what the next session will copy.
func (s *Server) handleApprovalDefaultGet(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	presetID := config.ApprovalPresetWorkspaceWrite
	if cfg := s.liveCfg(); cfg != nil { // liveCfg: runtime snapshot (plan 217) — must not be persistedConfig
		presetID = cfg.ApprovalPreset.Effective()
	}
	preset, ok := safety.ApprovalPresetByID(string(presetID))
	if !ok {
		writeJSON(w, approvalDefaultAnswer{Current: nil})
		return
	}
	id := preset.ID
	writeJSON(w, approvalDefaultAnswer{Current: &id, Description: preset.Description})
}

func (s *Server) handleApprovalDefaultPut(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	// A machine with no sandbox has one preset and no choice to store, so the
	// write is answered as a route that does not exist rather than as a
	// setting that would silently stop applying (plan 215 §3.4).
	if !safety.SandboxAvailable() {
		http.NotFound(w, r)
		return
	}
	var req struct {
		Preset string `json:"preset"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	preset, ok := safety.ApprovalPresetByID(req.Preset)
	if !ok {
		http.Error(w, "unknown approval preset", http.StatusBadRequest)
		return
	}
	// One section, one value: the preset is the setting, and the approval
	// policy and sandbox mode it used to be written to are derived from it at
	// runtime (plan 203), so there is no pair to keep in step.
	if err := s.withConfigSection(r.Context(), "approval_preset", func(cfg *config.Root) error {
		cfg.ApprovalPreset = config.ApprovalPresetID(preset.ID)
		return nil
	}); err != nil {
		failConfigSection(w, err)
		return
	}
	id := preset.ID
	writeJSON(w, approvalDefaultAnswer{Current: &id, Description: preset.Description})
}

// batchSandboxDefaultAnswer is the batch project group's setting as the
// settings page reads it.
type batchSandboxDefaultAnswer struct {
	// SandboxDefault is what a new batch project's sandbox switch starts at.
	SandboxDefault bool `json:"sandbox_default"`
}

// handleBatchSandboxDefaultGet answers the install's batch.sandbox_default
// (plans/216 §3.6): the value a new batch project copies when it is created,
// and the one a project takes when it becomes a batch project.
func (s *Server) handleBatchSandboxDefaultGet(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, batchSandboxDefaultAnswer{SandboxDefault: s.batchSandboxDefault()})
}

// handleBatchSandboxDefaultPut stores the same setting, through the one
// section-writing path every stored setting goes through. A machine with no
// sandbox keeps storing and answering it: the value is what a new project
// copies, and a machine that acquires a sandbox later should find the choice it
// was given rather than a default somebody else picked. What the machine
// without a sandbox hides is the page, not the row.
func (s *Server) handleBatchSandboxDefaultPut(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		SandboxDefault *bool `json:"sandbox_default"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if req.SandboxDefault == nil {
		http.Error(w, "sandbox_default required", http.StatusBadRequest)
		return
	}
	if err := s.withConfigSection(r.Context(), "batch", func(cfg *config.Root) error {
		cfg.Batch.SandboxDefault = config.BoolPtr(*req.SandboxDefault)
		return nil
	}); err != nil {
		failConfigSection(w, err)
		return
	}
	writeJSON(w, batchSandboxDefaultAnswer{SandboxDefault: s.batchSandboxDefault()})
}

// handleSessionPreset switches one conversation to a built-in preset for its
// remaining lifetime. Both halves are scoped to that conversation in the
// permission store and nothing is written to disk or to the live config — the
// same rule the terminal's /permissions follows: a preset picked to get
// through one task governs neither the other conversations, channels and
// scheduled jobs of this gateway nor the next session.
func (s *Server) handleSessionPreset(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	// No sandbox, no preset to choose: every conversation already runs in full
	// access, and a stored choice would describe a posture nothing reads (plan
	// 215 §3.4). The route answers as missing, which is what the page that no
	// longer offers it expects.
	if !safety.SandboxAvailable() {
		http.NotFound(w, r)
		return
	}
	// --yolo outranks every conversation's row for the life of the process: a
	// row stored here would be answered as picked while nothing changed.
	if safety.RuntimeYOLOEnabled() {
		http.Error(w, "yolo_preset_fixed", http.StatusConflict)
		return
	}
	var req struct {
		SessionID string `json:"session_id"`
		Preset    string `json:"preset"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	sid := strings.TrimSpace(req.SessionID)
	if sid == "" {
		http.Error(w, "session_id required", http.StatusBadRequest)
		return
	}
	// A preset is part of the conversation it is set on, so the endpoint
	// answers only for a session this agent owns: another agent's is
	// indistinguishable from missing, and its permission store is never
	// written.
	owned, err := s.sessionOwned(r.Context(), sid)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if !owned {
		http.NotFound(w, r)
		return
	}
	preset, ok := safety.ApprovalPresetByID(req.Preset)
	if !ok {
		http.Error(w, "unknown approval preset", http.StatusBadRequest)
		return
	}
	runner := s.runnerFor(r.Context(), sid)
	if runner == nil {
		http.Error(w, "permissions unavailable", http.StatusServiceUnavailable)
		return
	}
	// A batch task's posture is the task sandbox with no approvals, which its
	// project type decides (plans/150). Storing a picker row for it would
	// describe a session that never runs that way, so the choice is refused.
	if runner.ProjectType() == state.ProjectTypeBatch {
		http.Error(w, "batch_preset_fixed", http.StatusConflict)
		return
	}
	// Persist first, apply second: the row is what the other surface and the
	// next process restore, so a choice that failed to persist never ran
	// only in memory either.
	s.saveSessionPresetRow(r.Context(), sid, preset.ID)
	for _, update := range preset.SessionUpdatesForLaunch(sid, runner.Config(), runner.LaunchProject) {
		runner.ApplyPermissionUpdate(update)
	}
	writeJSON(w, map[string]any{"ok": true, "description": preset.Description})
}

// saveSessionPresetRow persists a picker preset choice for one session. The
// store is the gateway runner's own; a session another agent owns reads as
// no row, which the ownership check above has already ruled out.
func (s *Server) saveSessionPresetRow(ctx context.Context, sid, presetID string) {
	if s == nil || s.Runner == nil || s.Runner.Deps == nil || s.Runner.Deps.SessionStore == nil {
		return
	}
	if _, err := s.Runner.Deps.SessionStore.SaveSessionPermissionPreset(ctx, sid, presetID, state.SessionPresetSourcePicker); err != nil {
		slog.Warn("persist session approval preset", "session_id", sid, "err", err)
	}
}

// handleSessionPresetGet names the preset one conversation is running under —
// the shared reading (Runner.SessionPresetFor): the persisted row first (with
// lazy YOLO inference), the live in-process preset when no row exists, the
// configuration default last. current is the row's choice, effective what
// actually executes, and null when nothing matches.
func (s *Server) handleSessionPresetGet(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	sid := strings.TrimSpace(r.URL.Query().Get("session_id"))
	if sid == "" {
		http.Error(w, "session_id required", http.StatusBadRequest)
		return
	}
	runner := s.runnerFor(r.Context(), sid)
	if runner == nil {
		http.Error(w, "permissions unavailable", http.StatusServiceUnavailable)
		return
	}
	st := runner.SessionPresetFor(r.Context(), sid)
	if st.Current == "" {
		writeJSON(w, approvalDefaultAnswer{Current: nil})
		return
	}
	current := st.Current
	effective := st.Effective
	answer := approvalDefaultAnswer{Current: &current, Effective: &effective, Source: st.Source}
	if preset, ok := safety.ApprovalPresetByID(st.Current); ok {
		answer.Description = preset.Description
	}
	writeJSON(w, answer)
}

// --- Project permission rules ------------------------------------------------
//
// A project space manages that project's own rules (its .forebrain/safety.json),
// whichever project the gateway process itself was launched in. Each request
// loads a permission runtime from exactly the files a session of that project
// reads — the agent's local settings plus the project's settings — so the
// listing, the write and the explanation all answer for that project.

type projectPermissionScope struct {
	permissionScope
	project state.Project
}

func (s *Server) loadProjectPermissionScope(w http.ResponseWriter, r *http.Request) (projectPermissionScope, bool) {
	store := s.projectStore()
	if store == nil {
		http.Error(w, "projects unavailable", http.StatusServiceUnavailable)
		return projectPermissionScope{}, false
	}
	p, err := store.Get(r.Context(), pathParam(r, "id"))
	if err != nil {
		http.Error(w, "project not found", http.StatusNotFound)
		return projectPermissionScope{}, false
	}
	scope, ok := s.loadPermissionScope(p.Root, p.ProjectType)
	if !ok {
		http.Error(w, "permissions unavailable", http.StatusServiceUnavailable)
		return projectPermissionScope{}, false
	}
	return projectPermissionScope{permissionScope: scope, project: p}, true
}

// handleProjectPermissionRules lists the project's own rules. applies says
// whether the engine honors project rules for it at all — only a trusted,
// version-controlled project has any — so the page can say why it is empty
// rather than offer a form whose writes would be dropped.
func (s *Server) handleProjectPermissionRules(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	scope, ok := s.loadProjectPermissionScope(w, r)
	if !ok {
		return
	}
	_, applies := safety.ProjectSettingsPath(scope.paths)
	rules := permissionRuleRows(scope.rt.Snapshot(scope.cfg), string(safety.SourceProjectSettings), "")
	q := readListQuery(r)
	if !q.Paged {
		writeJSON(w, map[string]any{
			"applies": applies,
			"rules":   rules,
		})
		return
	}
	// The search box reads the tool the rule names and the rule's own text, the
	// same two fields the agent's permission table searches.
	needle := strings.ToLower(q.Q)
	matched := make([]permissionRuleRow, 0, len(rules))
	for _, rule := range rules {
		if q.Q != "" &&
			!strings.Contains(strings.ToLower(rule.ToolName), needle) &&
			!strings.Contains(strings.ToLower(rule.RuleContent), needle) {
			continue
		}
		matched = append(matched, rule)
	}
	page, servedPage := pageOf(matched, q)
	// applies travels with the page: it is why an empty table is empty, and it
	// is not a row of the table.
	writeListPage(w, "rules", page, len(matched), servedPage, q, map[string]any{"applies": applies})
}

// handleProjectPermissionUpdate adds, replaces or removes rules in the
// project's own settings file, then has every running session of that project
// read the file again.
func (s *Server) handleProjectPermissionUpdate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	scope, ok := s.loadProjectPermissionScope(w, r)
	if !ok {
		return
	}
	var u safety.PermissionUpdate
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&u); err != nil {
		http.Error(w, "json", http.StatusBadRequest)
		return
	}
	switch u.Type {
	case safety.UpdateAddRules, safety.UpdateReplaceRules, safety.UpdateRemoveRules:
	default:
		http.Error(w, "type must be addRules, replaceRules or removeRules", http.StatusBadRequest)
		return
	}
	u.Destination = safety.DestinationProjectSettings
	if refusal := safety.ExplainRefusedUpdate(u.Destination, u.Behavior); refusal != "" {
		http.Error(w, refusal, http.StatusBadRequest)
		return
	}
	if _, applies := safety.ProjectSettingsPath(scope.paths); !applies {
		http.Error(w, "project rules apply only to a trusted, version-controlled project", http.StatusConflict)
		return
	}
	scope.rt.ApplyUpdate(u, scope.cfg, scope.paths)
	s.propagateProjectPermissionUpdate(scope, u)
	writeJSON(w, map[string]any{
		"ok":    true,
		"rules": permissionRuleRows(scope.rt.Snapshot(scope.cfg), string(safety.SourceProjectSettings), ""),
	})
}

// handleProjectPermissionExplain answers how a call would be judged inside
// the project: by the agent's local rules and the project's own.
func (s *Server) handleProjectPermissionExplain(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	scope, ok := s.loadProjectPermissionScope(w, r)
	if !ok {
		return
	}
	toolName := strings.TrimSpace(r.URL.Query().Get("tool_name"))
	if toolName == "" {
		http.Error(w, "tool_name required", http.StatusBadRequest)
		return
	}
	input := strings.TrimSpace(r.URL.Query().Get("input"))
	writeJSON(w, scope.rt.Explain("", toolName, input, scope.cfg, fullAccessInForce(scope.cfg)))
}

// propagateProjectPermissionUpdate hands a project-settings update to every
// live runner that reads that very file — the project's pooled runners and,
// when its launch project is the same one, the gateway's own — so sessions
// already running judge by the rules just written. Each applies it to its
// in-memory store; the file it re-persists already holds the same rules.
func (s *Server) propagateProjectPermissionUpdate(scope projectPermissionScope, u safety.PermissionUpdate) {
	target, _ := safety.ProjectSettingsPath(scope.paths)
	var runners []*run.Runner
	if s.Env != nil {
		if pool := s.Env.RunnerPool(); pool != nil {
			runners = append(runners, pool.RunnersForProject(scope.project.ID)...)
		}
	}
	if s.Runner != nil {
		own := safety.Paths{Home: scope.paths.Home, WorkspaceRoot: scope.paths.WorkspaceRoot, ProjectRoot: s.Runner.ProjectRoot,
			ProjectTrusted: s.Runner.ProjectType() == state.ProjectTypeBatch}
		if path, ok := safety.ProjectSettingsPath(own); ok && path == target {
			runners = append(runners, s.Runner)
		}
	}
	for _, runner := range runners {
		runner.ApplyPermissionUpdate(u)
	}
	if len(runners) > 0 && s.Env != nil {
		s.Env.RefreshSandboxRuntime()
	}
}

func pathParam(r *http.Request, name string) string {
	return strings.TrimSpace(ParamsFromContext(r.Context()).ByName(name))
}

func writeJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}

// writeJSONStatus writes a JSON body under an explicit status code.
func writeJSONStatus(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

// copyTaskInputs copies the regular files of one execution's inputs/ folder
// into the next execution's. It follows no symlink: what a re-run is handed
// must be exactly the files the first execution was handed, not what they
// point at.
func copyTaskInputs(srcDir, dstDir string) error {
	info, err := os.Stat(srcDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return nil
	}
	return filepath.WalkDir(srcDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, relErr := filepath.Rel(srcDir, p)
		if relErr != nil {
			return relErr
		}
		target := filepath.Join(dstDir, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		return copyFile(p, target)
	})
}

// lspControlFor resolves the session's Runner the way the MCP endpoints do
// and answers its language-server control plane. A gateway or session without
// one answers false; the caller writes the 503.
func (s *Server) lspControlFor(r *http.Request, sessionID string) (tool.CodeIntelControl, bool) {
	runner := s.Runner
	if id := strings.TrimSpace(sessionID); id != "" {
		if resolved := s.runnerFor(r.Context(), id); resolved != nil {
			runner = resolved
		}
	}
	if runner == nil || runner.CodeIntelControl == nil {
		return nil, false
	}
	return runner.CodeIntelControl, true
}

// lspServerPage is one page of the settings page's language-server table: the
// snapshot's own fields (the project, the switches, the notes) stay on top and
// its servers become the page — the same answer, cut, so a surface that reads
// the whole snapshot still finds everything it read before.
type lspServerPage struct {
	event.LSPSnapshot
	Servers  []event.LSPServerStatus `json:"servers"`
	Total    int                     `json:"total"`
	Page     int                     `json:"page"`
	PageSize int                     `json:"page_size"`
}

// handleLSPSnapshot answers GET /api/v1/lsp?session_id=… with the same
// snapshot the terminal's /lsp panel and the web chat's text fallback render.
// A request carrying "page" answers one page of the servers, searched over the
// id and the languages the table lists.
func (s *Server) handleLSPSnapshot(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	ctl, ok := s.lspControlFor(r, r.URL.Query().Get("session_id"))
	if !ok {
		http.Error(w, "language servers are not available", http.StatusServiceUnavailable)
		return
	}
	snap := ctl.Snapshot()
	q := readListQuery(r)
	if !q.Paged {
		writeJSON(w, snap)
		return
	}
	needle := strings.ToLower(q.Q)
	matched := make([]event.LSPServerStatus, 0, len(snap.Servers))
	for _, server := range snap.Servers {
		if q.Q != "" && !lspServerMatches(server, needle) {
			continue
		}
		matched = append(matched, server)
	}
	page, servedPage := pageOf(matched, q)
	writeJSON(w, lspServerPage{
		LSPSnapshot: snap,
		Servers:     page,
		Total:       len(matched),
		Page:        servedPage,
		PageSize:    q.PageSize,
	})
}

// lspServerMatches reports whether the search term is in the two columns the
// language-server table searches: the id and the languages it serves.
func lspServerMatches(server event.LSPServerStatus, needle string) bool {
	if strings.Contains(strings.ToLower(server.ID), needle) {
		return true
	}
	for _, language := range server.Languages {
		if strings.Contains(strings.ToLower(language), needle) {
			return true
		}
	}
	return false
}

// handleLSPServerEnable clears the server's disabled mark.
// POST /api/v1/lsp/servers/enable with {"id": "gopls", "session_id": "…"}.
func (s *Server) handleLSPServerEnable(w http.ResponseWriter, r *http.Request) {
	s.handleLSPServerAction(w, r, true)
}

// handleLSPServerDisable records the server as disabled; its instances in
// this project stop, the same action the terminal panel runs.
func (s *Server) handleLSPServerDisable(w http.ResponseWriter, r *http.Request) {
	s.handleLSPServerAction(w, r, false)
}

// handleLSPServerAction runs Enable/Disable through the control plane; a
// refusal (an unknown server, a store that cannot be written) answers 409
// with its own text.
func (s *Server) handleLSPServerAction(w http.ResponseWriter, r *http.Request, enable bool) {
	id, ctl, ok := s.lspServerActionInput(w, r)
	if !ok {
		return
	}
	if err := ctl.SetEnabled(id, enable); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

// handleLSPServerRestart restarts the server's instances in this project.
func (s *Server) handleLSPServerRestart(w http.ResponseWriter, r *http.Request) {
	id, ctl, ok := s.lspServerActionInput(w, r)
	if !ok {
		return
	}
	if err := ctl.Restart(id); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

// handleLSPServerInstall starts the server's install recipe and answers 202
// at once: progress and outcome are read from the snapshot. The install must
// survive the request that started it (§6.5: the user's explicit action, not
// a connection's lifetime), hence WithoutCancel.
func (s *Server) handleLSPServerInstall(w http.ResponseWriter, r *http.Request) {
	id, ctl, ok := s.lspServerActionInput(w, r)
	if !ok {
		return
	}
	go func() { _ = ctl.Install(context.WithoutCancel(r.Context()), id, nil) }()
	w.WriteHeader(http.StatusAccepted)
	writeJSON(w, map[string]any{"ok": true, "started": true})
}

// handleLSPRecommendationsReset turns language-server recommendations back
// on for this agent.
func (s *Server) handleLSPRecommendationsReset(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	var in struct {
		SessionID string `json:"session_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	ctl, ok := s.lspControlFor(r, in.SessionID)
	if !ok {
		http.Error(w, "language servers are not available", http.StatusServiceUnavailable)
		return
	}
	if err := ctl.ResetRecommendations(); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

// handleLSPRecommendationDecision applies the user's answer to one
// recommendation. POST /api/v1/lsp/recommendations/:id/decision with
// {"choice": "enable", "session_id": "…"}. The web card's answer and the
// terminal modal's run the same control plane.
func (s *Server) handleLSPRecommendationDecision(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	var in struct {
		Choice    string `json:"choice"`
		SessionID string `json:"session_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "invalid choice", http.StatusBadRequest)
		return
	}
	choice := event.LSPRecommendationChoice(strings.TrimSpace(in.Choice))
	if !choice.Valid() {
		http.Error(w, "invalid choice", http.StatusBadRequest)
		return
	}
	ctl, ok := s.lspControlFor(r, in.SessionID)
	if !ok {
		http.Error(w, "language servers are not available", http.StatusServiceUnavailable)
		return
	}
	if err := ctl.DecideRecommendation(pathParam(r, "id"), choice); err != nil {
		if errors.Is(err, tool.ErrUnknownLSPRecommendation) {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

// lspServerActionInput decodes the shared {"id", "session_id"} body and
// resolves the control plane, answering the request itself on refusal.
func (s *Server) lspServerActionInput(w http.ResponseWriter, r *http.Request) (string, tool.CodeIntelControl, bool) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return "", nil, false
	}
	var in struct {
		ID        string `json:"id"`
		SessionID string `json:"session_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return "", nil, false
	}
	id := strings.TrimSpace(in.ID)
	if id == "" {
		http.Error(w, "id required", http.StatusBadRequest)
		return "", nil, false
	}
	ctl, ok := s.lspControlFor(r, in.SessionID)
	if !ok {
		http.Error(w, "language servers are not available", http.StatusServiceUnavailable)
		return "", nil, false
	}
	return id, ctl, true
}

// handleProjectLSPPreview resolves the project-level language-server view for
// a project without a session: which entries the project file declares, which
// await confirmation, which were allowed or denied, and why anything was
// ignored. The web project page uses it so the confirmation entry can stand
// on its own; the data comes from pkg/process because the gateway does not
// import the lsp runtime.
func (s *Server) handleProjectLSPPreview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	store := s.projectStore()
	if store == nil {
		http.Error(w, "projects unavailable", http.StatusServiceUnavailable)
		return
	}
	p, err := store.Get(r.Context(), pathParam(r, "id"))
	if err != nil {
		http.Error(w, "project not found", http.StatusNotFound)
		return
	}
	launch, err := process.ProjectLaunchContext(s.Home, p)
	if err != nil {
		http.Error(w, "project could not be resolved", http.StatusBadRequest)
		return
	}
	workspace := ""
	if s.Runner != nil {
		workspace = s.Runner.WorkspaceRoot
	}
	trusted, pending, allowed, denied, notes := process.InspectProjectLSP(workspace, launch)
	q := readListQuery(r)
	if !q.Paged {
		rows := make([]map[string]string, 0, len(pending))
		for _, item := range pending {
			rows = append(rows, map[string]string{"id": item.ID, "summary": item.Summary})
		}
		writeJSON(w, map[string]any{
			"trusted": trusted,
			"pending": rows,
			"allowed": allowed,
			"denied":  denied,
			"notes":   notes,
			// The project page's "always allow" switch reads the same answer
			// both paged and unpaged, so the toolbar toggle never guesses.
			"auto_allow": process.ProjectServersAutoAllowed(workspace, launch),
		})
		return
	}
	// The table is one list of entries: the ones awaiting confirmation first,
	// then the allowed ones, then the denied ones — each group in the order its
	// own reader gives. Only a pending entry carries a summary: the consent store
	// records the others by id alone. Every row carries the entry's current
	// fingerprint from one shared read, so the per-row decision the page sends
	// back can be bound to exactly the entry that was shown (all three groups
	// from the same map keeps the wording consistent).
	fps := process.ProjectLSPFingerprints(workspace, launch)
	type lspRow struct {
		ID          string `json:"id"`
		Summary     string `json:"summary"`
		Status      string `json:"status"`
		Fingerprint string `json:"fingerprint"`
	}
	all := make([]lspRow, 0, len(pending)+len(allowed)+len(denied))
	for _, item := range pending {
		all = append(all, lspRow{ID: item.ID, Summary: item.Summary, Status: lspStatusPending, Fingerprint: fps[item.ID]})
	}
	for _, id := range allowed {
		all = append(all, lspRow{ID: id, Status: lspStatusAllowed, Fingerprint: fps[id]})
	}
	for _, id := range denied {
		all = append(all, lspRow{ID: id, Status: lspStatusDenied, Fingerprint: fps[id]})
	}
	needle := strings.ToLower(q.Q)
	matched := make([]lspRow, 0, len(all))
	for _, row := range all {
		if q.Q != "" &&
			!strings.Contains(strings.ToLower(row.ID), needle) &&
			!strings.Contains(strings.ToLower(row.Summary), needle) {
			continue
		}
		matched = append(matched, row)
	}
	page, servedPage := pageOf(matched, q)
	writeListPage(w, "rows", page, len(matched), servedPage, q, map[string]any{
		"trusted":    trusted,
		"notes":      notes,
		"auto_allow": process.ProjectServersAutoAllowed(workspace, launch),
	})
}

// The three decisions a project's language-server entry can be in, as the web
// table words them.
const (
	lspStatusPending = "pending"
	lspStatusAllowed = "allowed"
	lspStatusDenied  = "denied"
)

// handleProjectLSPConsent is the web confirmation entry for project-level
// language servers. Body: {"allow": [...], "decide": [...], "fingerprints":
// [{name, fingerprint}]}. decide names the entries the request decides —
// allow the ones also in allow, deny the rest — and is what the project
// page's per-row buttons send, so a row decides only itself and a denied
// entry is allowed again by deciding it once more. fingerprints carries what
// the page showed for each decided entry; any entry that no longer matches
// it fails the whole request with 409 and records nothing. Without decide
// the call is the startup prompt's batch answer: every pending entry not in
// allow is recorded as denied.
func (s *Server) handleProjectLSPConsent(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	store := s.projectStore()
	if store == nil {
		http.Error(w, "projects unavailable", http.StatusServiceUnavailable)
		return
	}
	p, err := store.Get(r.Context(), pathParam(r, "id"))
	if err != nil {
		http.Error(w, "project not found", http.StatusNotFound)
		return
	}
	var body struct {
		Allow []string `json:"allow"`
		// Decide names the entries this request is a decision for. Absent
		// means the caller speaks for the whole batch, the way the startup
		// prompt does: everything not allowed is recorded as denied. An
		// empty list decides nothing.
		Decide *[]string `json:"decide"`
		// Fingerprints carries the per-entry fingerprints the page showed
		// (keyed by id in Name), and is required whenever decide is present:
		// the decision is recorded only against entries that still match
		// them.
		Fingerprints []consentFingerprint `json:"fingerprints"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	launch, err := process.ProjectLaunchContext(s.Home, p)
	if err != nil {
		http.Error(w, "project could not be resolved", http.StatusBadRequest)
		return
	}
	workspace := ""
	if s.Runner != nil {
		workspace = s.Runner.WorkspaceRoot
	}
	if body.Decide != nil {
		fps, missing, ok := consentFingerprintMap(*body.Decide, body.Fingerprints)
		if !ok {
			http.Error(w, fmt.Sprintf("fingerprint required for %q", missing), http.StatusBadRequest)
			return
		}
		err = process.DecideProjectLSPConsentsFor(workspace, launch, *body.Decide, body.Allow, fps)
	} else {
		err = process.DecideProjectLSPConsents(workspace, launch, body.Allow)
	}
	if err != nil {
		var stale interface{ StaleNames() []string }
		if errors.As(err, &stale) {
			writeStaleConsent(w, stale)
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// A consent changes what a project's sessions would load, so the pooled
	// runners for it are rebuilt rather than reused.
	if s.Env != nil {
		if pool := s.Env.RunnerPool(); pool != nil {
			pool.RebindAgent(s.Runner.AgentName)
		}
	}
	writeJSON(w, map[string]any{"ok": true, "allowed": body.Allow})
}

// taskPageWindow reads the paging a task read was asked for. Anything
// nonsensical reads the first page, the contract every list endpoint follows.
func taskPageWindow(r *http.Request) (page, limit int) {
	page, limit = 1, 50
	query := r.URL.Query()
	if n, err := strconv.Atoi(strings.TrimSpace(query.Get("page"))); err == nil && n > 0 {
		page = n
	}
	if n, err := strconv.Atoi(strings.TrimSpace(query.Get("limit"))); err == nil && n > 0 {
		limit = n
	}
	return page, limit
}

// taskRowMap is one task as the read endpoints publish it: what the task is,
// and the execution that speaks for it.
func (s *Server) taskRowMap(ctx context.Context, row state.TaskRow) map[string]any {
	out := map[string]any{
		"id":           row.ID,
		"project_id":   row.ProjectID,
		"title":        row.Title,
		"external_ref": row.ExternalRef,
		"origin":       row.Origin,
		"origin_ref":   row.OriginRef,
		"input_set":    row.InputSet,
		"created_at":   row.CreatedAt,
		"updated_at":   row.UpdatedAt,
		"latest": map[string]any{
			"seq":         row.Latest.Seq,
			"session_id":  row.Latest.SessionID,
			"status":      row.Latest.Status,
			"started_at":  row.Latest.StartedAt,
			"finished_at": row.Latest.FinishedAt,
			"error_code":  row.Latest.ErrorCode,
		},
		"executions": row.Executions,
		"artifacts":  s.countSessionArtifacts(ctx, row.Latest.SessionID),
	}
	return out
}

// countSessionArtifacts is how many deliverables one execution's conversation
// holds; a gateway without a session store counts none.
func (s *Server) countSessionArtifacts(ctx context.Context, sessionID string) int {
	if s == nil || s.Sessions == nil || strings.TrimSpace(sessionID) == "" {
		return 0
	}
	_, total, err := s.Sessions.ListArtifactsPage(ctx, sessionID, 1, 0)
	if err != nil {
		return 0
	}
	return total
}

// handleProjectTasksList draws one page of a batch project's tasks.
func (s *Server) handleProjectTasksList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	store := s.projectStore()
	if store == nil {
		http.Error(w, "tasks unavailable", http.StatusServiceUnavailable)
		return
	}
	projectID := pathParam(r, "id")
	if _, err := store.Get(r.Context(), projectID); err != nil {
		http.Error(w, "project not found", http.StatusNotFound)
		return
	}
	page, limit := taskPageWindow(r)
	rows, total, err := store.ListTasksPage(r.Context(), projectID, state.ListTasksOptions{
		Search: strings.TrimSpace(r.URL.Query().Get("q")),
		Status: strings.TrimSpace(r.URL.Query().Get("status")),
	}, limit, (page-1)*limit)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	items := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		items = append(items, s.taskRowMap(r.Context(), row))
	}
	writeJSON(w, map[string]any{"items": items, "total": total})
}

// handleTaskOne draws one task with its execution history.
func (s *Server) handleTaskOne(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	store := s.projectStore()
	if store == nil {
		http.Error(w, "tasks unavailable", http.StatusServiceUnavailable)
		return
	}
	task, err := store.GetTask(r.Context(), pathParam(r, "task_id"))
	if err != nil {
		writeJSONStatus(w, http.StatusNotFound, map[string]any{"error": "task_not_found"})
		return
	}
	root := ""
	if project, pErr := store.Get(r.Context(), task.ProjectID); pErr == nil {
		root = project.Root
	}
	page, limit := taskPageWindow(r)
	executions, total, err := store.ListTaskExecutionsPage(r.Context(), task.ID, limit, (page-1)*limit)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	items := make([]map[string]any, 0, len(executions))
	for _, exec := range executions {
		rel := exec.Workspace
		if root != "" {
			if r, relErr := filepath.Rel(root, exec.Workspace); relErr == nil {
				rel = filepath.ToSlash(r)
			}
		}
		items = append(items, map[string]any{
			"seq":           exec.Seq,
			"session_id":    exec.SessionID,
			"status":        exec.Status,
			"workspace_rel": rel,
			"started_at":    exec.StartedAt,
			"finished_at":   exec.FinishedAt,
			"error_code":    exec.ErrorCode,
			"error_text":    exec.ErrorText,
			"artifacts":     s.countSessionArtifacts(r.Context(), exec.SessionID),
		})
	}
	writeJSON(w, map[string]any{
		"task": map[string]any{
			"id":           task.ID,
			"project_id":   task.ProjectID,
			"title":        task.Title,
			"external_ref": task.ExternalRef,
			"origin":       task.Origin,
			"origin_ref":   task.OriginRef,
			"input_set":    task.InputSet,
			"created_at":   task.CreatedAt,
			"updated_at":   task.UpdatedAt,
		},
		"executions": map[string]any{"items": items, "total": total},
	})
}

// ===== Settings page: the path registry (plan 191 §3.1) =====
// settingsKind is how a path's value crosses the wire: the same value types the
// page's field controls produce.
type settingsKind string

const (
	settingsBool       settingsKind = "bool"
	settingsNumber     settingsKind = "num"
	settingsText       settingsKind = "text"
	settingsStrings    settingsKind = "strings"
	settingsTokenizers settingsKind = "tokenizers"
)

// settingsField is one registered configuration item.
type settingsField struct {
	// path is the dotted path a request names, matching the prototype's F().
	path string
	// section is the Root section the path lives in — the unit one save
	// writes, and the unit the composition validates.
	section string
	// secret items never leave the gateway as plaintext: GET answers whether
	// one is set and its last four characters (plan 191 §0.20).
	secret bool
	kind   settingsKind
	// def is the value the item has when the stored one is unset — the
	// resolution the runtime already applies (the config package's own
	// Effective* getters and Default* constants). A nil def means the stored
	// zero value *is* the value (an empty provider means "not enabled", an
	// empty list means "none").
	def any
	// rule is the Chinese description of the values the item accepts, shown
	// when the gateway refuses a save. Empty means only the type is checked
	// and the reason is generic.
	rule string
}

// settingsFieldList is the registry, in the order the page draws the items so a
// save is applied — and a refusal attributed — in a stable order.
var settingsFieldList = []settingsField{
	// 审批与沙箱
	{path: "approval_preset", section: "approval_preset", kind: settingsText,
		def: string(config.ApprovalPresetWorkspaceWrite), rule: "默认，或完全访问"},
	{path: "sandbox_workspace_write.writable_roots", section: "sandbox_workspace_write", kind: settingsStrings},
	{path: "sandbox_workspace_write.network_access", section: "sandbox_workspace_write", kind: settingsBool, def: true},
	// Loopback is its own row because it is its own switch (plan 357): a
	// sandboxed command still reaches 127.0.0.1 — a server it started — with
	// network access off, and unset keeps that on (EffectiveNetworkLoopback).
	{path: "sandbox_workspace_write.network_loopback", section: "sandbox_workspace_write", kind: settingsBool, def: true},
	{path: "batch.sandbox_default", section: "batch", kind: settingsBool, def: true},

	// 子代理
	{path: "agents.defaults.enable_subagent", section: "agents", kind: settingsBool, def: false},
	{path: "agents.defaults.execution.max_parallel_subagents", section: "agents", kind: settingsNumber,
		def: config.DefaultMaxParallelSubagents()},
	// The /goal evaluator's own model and reasoning effort (plan 299): one global
	// row, not a per-agent entry, so it is registered here beside the two
	// subagent defaults rather than on the sidebar's subagent page.
	{path: "agents.goal_evaluator.model", section: "agents", kind: settingsText},
	{path: "agents.goal_evaluator.reasoning_effort", section: "agents", kind: settingsText},
	// The exit-plan approval's reviewer is configured the same way (plan 313):
	// one global row, system-dispatched, so the pair sits beside the goal
	// check's rather than on the per-agent subagent page.
	{path: "agents.plan_reviewer.model", section: "agents", kind: settingsText},
	{path: "agents.plan_reviewer.reasoning_effort", section: "agents", kind: settingsText},
	// The idle composer's next-step suggestion runs on its own model and
	// thinking level (plan 453): one global row, system-dispatched, configured
	// beside the two rows above.
	{path: promptSuggestionModelPath, section: "agents", kind: settingsText},
	{path: "agents.prompt_suggestion.reasoning_effort", section: "agents", kind: settingsText},

	// 对等通信（只存库的段；行仅在检测到 Claude Code 时显示，见 meta）
	{path: "peers.claude_code", section: "peers", kind: settingsBool, def: false},

	// 联网工具
	{path: "agents.defaults.web_search.provider", section: "agents", kind: settingsText,
		rule: "Tavily、Brave、百度、DeepSeek，或不启用"},
	{path: "agents.defaults.web_search.tavily.api_key", section: "agents", secret: true, kind: settingsText},
	{path: "agents.defaults.web_search.tavily.search_depth", section: "agents", kind: settingsText,
		def: "basic", rule: "基础，或深入"},
	{path: "agents.defaults.web_search.brave.api_key", section: "agents", secret: true, kind: settingsText},
	{path: "agents.defaults.web_search.baidu.api_key", section: "agents", secret: true, kind: settingsText},
	{path: "agents.defaults.web_search.deepseek.api_key", section: "agents", secret: true, kind: settingsText},
	{path: "agents.defaults.web_fetch.provider", section: "agents", kind: settingsText,
		rule: "内置抓取，或 DeepSeek"},
	{path: "agents.defaults.web_fetch.deepseek.api_key", section: "agents", secret: true, kind: settingsText},
	{path: "agents.defaults.web_fetch.allow_private_ip", section: "agents", kind: settingsBool, def: false},

	// 会话
	{path: "compact.auto_compact_percent", section: "compact", kind: settingsNumber,
		def: config.DefaultAutoCompactPercent, rule: "50–90 %"},
	{path: "compact.prompt", section: "compact", kind: settingsText, def: assembly.DefaultPrompt},
	{path: "agents.defaults.network_retry_max", section: "agents", kind: settingsNumber,
		def: config.DefaultNetworkRetryMax, rule: "0–15 次"},
	{path: "agents.defaults.stream_idle_timeout_seconds", section: "agents", kind: settingsNumber,
		def: config.DefaultStreamIdleTimeoutSeconds, rule: "0–1800 秒"},
	{path: "agents.defaults.context_inject.model_context_tokens", section: "agents", kind: settingsNumber,
		def: 200000, rule: "0 或更多词元"},
	{path: "agents.defaults.context_inject.warn_remaining_percent", section: "agents", kind: settingsNumber,
		def: config.DefaultWarnRemainingPercent, rule: "1–50 %"},
	{path: "agents.defaults.context_inject.max_pre_hook_rules_chars", section: "agents", kind: settingsNumber,
		def: 120000, rule: "0 或更多字"},
	{path: "agents.defaults.guardrails.input.max_runes", section: "agents", kind: settingsNumber,
		def: config.DefaultGuardrailsMaxRunes, rule: "0 或更多字"},
	{path: "agents.defaults.guardrails.input.block_substrings", section: "agents", kind: settingsStrings},
	{path: "agents.defaults.token_estimate.download", section: "agents", kind: settingsBool, def: true},
	{path: "agents.defaults.token_estimate.hubs", section: "agents", kind: settingsStrings,
		def: []string{"huggingface", "modelscope"}},
	{path: "agents.defaults.token_estimate.huggingface_endpoint", section: "agents", kind: settingsText,
		def: "https://huggingface.co"},
	{path: "agents.defaults.token_estimate.modelscope_endpoint", section: "agents", kind: settingsText,
		def: "https://modelscope.cn"},
	{path: "agents.defaults.token_estimate.default_tokenizer", section: "agents", kind: settingsText,
		def: "gpt-o200k"},
	{path: "agents.defaults.token_estimate.tokenizers", section: "agents", kind: settingsTokenizers},

	// 记忆
	{path: "features.memories", section: "features", kind: settingsBool, def: true},
	{path: "memories.extract_model", section: "memories", kind: settingsText, def: config.MemoryModelCurrent},
	{path: "memories.consolidation_model", section: "memories", kind: settingsText, def: config.MemoryModelCurrent},
	{path: "memories.search_top_k", section: "memories", kind: settingsNumber, def: 5, rule: "1–20 条"},
	{path: "memories.max_raw_memories_for_consolidation", section: "memories", kind: settingsNumber,
		def: 256, rule: "1–4096 条"},
	{path: "memories.max_unused_days", section: "memories", kind: settingsNumber, def: 30, rule: "0–365 天"},
	{path: "memories.max_rollout_age_days", section: "memories", kind: settingsNumber, def: 10, rule: "0–90 天"},
	{path: "memories.max_rollouts_per_startup", section: "memories", kind: settingsNumber,
		def: 2, rule: "1–128 个会话"},
	{path: "memories.min_rollout_idle_hours", section: "memories", kind: settingsNumber,
		def: 6, rule: "1–48 小时"},

	// 定时任务
	{path: "cron.retention_days", section: "cron", kind: settingsNumber,
		def: config.DefaultCronRetentionDays, rule: "1–3650 天"},

	// 共享技能、语言服务器
	{path: "features.lsp", section: "features", kind: settingsBool, def: true},
	{path: "features.prompt_suggestions", section: "features", kind: settingsBool, def: true},
	{path: "lsp.recommendations", section: "lsp", kind: settingsBool, def: true},
	{path: "lsp.diagnostics.after_edit", section: "lsp", kind: settingsBool, def: true},
	{path: "lsp.max_servers", section: "lsp", kind: settingsNumber, def: 6, rule: "1–32 台"},
	{path: "lsp.idle_timeout", section: "lsp", kind: settingsNumber, def: 600, rule: "0，或 60–86400 秒"},
	{path: "lsp.request_timeout", section: "lsp", kind: settingsNumber, def: 30, rule: "1–600 秒"},
	{path: "lsp.diagnostics.wait_ms", section: "lsp", kind: settingsNumber, def: 2500, rule: "0–30000 毫秒"},
	{path: "lsp.diagnostics.min_severity", section: "lsp", kind: settingsText, def: "warning",
		rule: "错误、警告、信息，或提示"},
	{path: "lsp.diagnostics.max_per_file", section: "lsp", kind: settingsNumber, def: 20, rule: "1–200 条"},
	{path: "lsp.diagnostics.max_files", section: "lsp", kind: settingsNumber, def: 10, rule: "1–50 个"},
	{path: "lsp.diagnostics.late_delivery", section: "lsp", kind: settingsBool, def: true},
}

// settingsIndex is the registry resolved against config.Root: the field index
// path of each item, its Go type, and the lookup by path. A path the Root type
// cannot resolve, or whose type is not what the kind says, panics at init — the
// table and the configuration cannot drift apart silently (plan 191 §3.1's
// coverage requirement is this check plus TestSettingsPathsResolveInRoot).
var (
	settingsByPath = map[string]*settingsResolvedField{}
	settingsOrder  []string
)

type settingsResolvedField struct {
	settingsField
	// index is the field index path from config.Root, resolved by yaml tag.
	index []int
	// typ is the field's own type, pointers included.
	typ reflect.Type
}

func init() {
	for i := range settingsFieldList {
		field := settingsFieldList[i]
		index, typ, err := resolveSettingsPath(field.path)
		if err != nil {
			panic(fmt.Sprintf("settings path %q: %v", field.path, err))
		}
		if err := checkSettingsKind(field.path, field.kind, typ); err != nil {
			panic(err)
		}
		if _, dup := settingsByPath[field.path]; dup {
			panic(fmt.Sprintf("settings path %q is registered twice", field.path))
		}
		settingsByPath[field.path] = &settingsResolvedField{settingsField: field, index: index, typ: typ}
		settingsOrder = append(settingsOrder, field.path)
	}
}

// resolveSettingsPath walks config.Root by yaml tag, segment by segment, and
// returns the field index path and the field's type.
func resolveSettingsPath(path string) ([]int, reflect.Type, error) {
	typ := reflect.TypeOf(config.Root{})
	var index []int
	for _, segment := range strings.Split(path, ".") {
		for typ.Kind() == reflect.Pointer {
			typ = typ.Elem()
		}
		if typ.Kind() != reflect.Struct {
			return nil, nil, fmt.Errorf("%q is not a section", segment)
		}
		found := false
		for i := 0; i < typ.NumField(); i++ {
			if strings.Split(typ.Field(i).Tag.Get("yaml"), ",")[0] != segment {
				continue
			}
			index = append(index, i)
			typ = typ.Field(i).Type
			found = true
			break
		}
		if !found {
			return nil, nil, fmt.Errorf("%q names no field", segment)
		}
	}
	return index, typ, nil
}

// checkSettingsKind reports whether typ can carry the value kind.
func checkSettingsKind(path string, kind settingsKind, typ reflect.Type) error {
	base := typ
	for base.Kind() == reflect.Pointer {
		base = base.Elem()
	}
	want := func(k settingsKind) error {
		return fmt.Errorf("settings path %q is %s, the registry says %s", path, base, k)
	}
	switch kind {
	case settingsBool:
		if base.Kind() != reflect.Bool {
			return want(kind)
		}
	case settingsNumber:
		if base.Kind() != reflect.Int {
			return want(kind)
		}
	case settingsText:
		if base.Kind() != reflect.String {
			return want(kind)
		}
	case settingsStrings:
		if base != reflect.TypeOf([]string{}) {
			return want(kind)
		}
	case settingsTokenizers:
		if base != reflect.TypeOf([]config.TokenizerOverride{}) {
			return want(kind)
		}
	default:
		return fmt.Errorf("settings path %q has unknown kind %q", path, kind)
	}
	return nil
}

// settingsFieldFor returns the registered field for a path.
func settingsFieldFor(path string) (*settingsResolvedField, bool) {
	field, ok := settingsByPath[strings.TrimSpace(path)]
	return field, ok
}

// settingsFieldValue returns the value the field holds in root, with the
// registry's default standing in for an unset one, so the page always shows a
// value (owner ruling 191 §0.4: everything stored has a value to show).
func (f *settingsResolvedField) settingsFieldValue(root config.Root) any {
	v, ok := settingsFieldTarget(reflect.ValueOf(&root).Elem(), f.index, false)
	var stored any
	if ok {
		if v.Kind() == reflect.Pointer {
			if !v.IsNil() {
				stored = v.Elem().Interface()
			}
		} else {
			stored = v.Interface()
		}
	}
	return settingsEffectiveValue(f.settingsField, f.typ, stored)
}

// settingsSecretValue is what GET answers for a credential: whether one is set
// and the last four characters of it — never the value itself (plan 191 §0.20).
// Fewer than four characters is answered as no hint at all: the page draws the
// bullets and nothing more.
func settingsSecretValue(stored any) map[string]any {
	text, _ := stored.(string)
	return map[string]any{"set": text != "", "last4": secretLast4(text)}
}

// secretLast4 is the four characters a masked credential shows: its last four,
// or nothing at all when it is shorter than that — the page then draws the
// bullets and no tail (plan 191 §3.3). It never returns the value.
func secretLast4(text string) string {
	if len(text) < 4 {
		return ""
	}
	return text[len(text)-4:]
}

// settingsEffectiveValue resolves a stored value against the field's default: a
// pointer field's nil and a value field's zero both mean "unset" when the
// registry names a default.
func settingsEffectiveValue(field settingsField, typ reflect.Type, stored any) any {
	isPointer := typ.Kind() == reflect.Pointer
	if stored == nil {
		if field.def != nil {
			return field.def
		}
		return zeroSettingsValue(field.kind)
	}
	// An empty list is a value — "no directories", "no overrides" — and the
	// page draws it as one; only an unset list takes the default.
	if value := reflect.ValueOf(stored); value.Kind() == reflect.Slice {
		if value.Len() == 0 && field.def != nil {
			return field.def
		}
		if value.Len() == 0 && value.IsNil() {
			return zeroSettingsValue(field.kind)
		}
		return stored
	}
	if !isPointer && field.def != nil && reflect.ValueOf(stored).IsZero() {
		return field.def
	}
	return stored
}

// zeroSettingsValue is the value of an unset field with no default.
func zeroSettingsValue(kind settingsKind) any {
	switch kind {
	case settingsBool:
		return false
	case settingsNumber:
		return 0
	case settingsStrings:
		return []string{}
	case settingsTokenizers:
		return []config.TokenizerOverride{}
	default:
		return ""
	}
}

// settingsFieldTarget walks index from v, dereferencing pointers. With
// allocate, a nil pointer on the way is created — which is how a nested item
// such as agents.defaults.web_search.tavily.api_key is written into a section
// that has no tavily entry yet. ok is false when a pointer on the way is nil
// and allocate is false.
func settingsFieldTarget(v reflect.Value, index []int, allocate bool) (reflect.Value, bool) {
	for _, i := range index {
		if v.Kind() == reflect.Pointer {
			if v.IsNil() {
				if !allocate {
					return reflect.Value{}, false
				}
				v.Set(reflect.New(v.Type().Elem()))
			}
			v = v.Elem()
		}
		if v.Kind() != reflect.Struct {
			return reflect.Value{}, false
		}
		v = v.Field(i)
	}
	return v, true
}

// settingsAssign writes raw — one JSON value of the field's kind — into root's
// field, creating the pointers on the way. A value of the wrong type is the
// request's error, reported with the path it named.
func (f *settingsResolvedField) settingsAssign(root *config.Root, raw json.RawMessage) error {
	target, ok := settingsFieldTarget(reflect.ValueOf(root).Elem(), f.index, true)
	if !ok {
		return fmt.Errorf("path %q names no field", f.path)
	}
	holder := reflect.New(f.typ)
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(holder.Interface()); err != nil {
		return settingsRefused(f.path, f.rule, "取值格式不正确")
	}
	if f.kind == settingsStrings || f.kind == settingsTokenizers {
		if holder.Elem().IsNil() {
			// An empty list is a value — "no directories", "no overrides" —
			// not a missing one.
			holder.Elem().Set(reflect.MakeSlice(f.typ, 0, 0))
		}
	}
	target.Set(holder.Elem())
	return nil
}

// settingsPatchError is the body a refused save answers with: the path that was
// refused and the reason, in Chinese, for the page to show under that row
// (plan 191 §3.1, §0.1 — a raw backend message never reaches the screen).
type settingsPatchError struct {
	Path    string `json:"path"`
	Message string `json:"message"`
}

// settingsRefused builds the refusal for a path.
func settingsRefused(path, rule, fallback string) error {
	message := fallback
	if strings.TrimSpace(rule) != "" {
		message = fmt.Sprintf("%s（可填 %s）", fallback, rule)
	}
	return &settingsPatchRefusal{body: settingsPatchError{Path: path, Message: message}}
}

// settingsPatchRefusal carries a refusal through the write path, so the handler
// answers it as 400 with its body rather than as a failure.
type settingsPatchRefusal struct {
	body settingsPatchError
}

func (e *settingsPatchRefusal) Error() string { return e.body.Message }

// settingsRangeRefused is the refusal for a value the loader's own validation
// turned down, attributed to the path whose save reached it.
func settingsRangeRefused(field *settingsResolvedField) error {
	return settingsRefused(field.path, field.rule, "取值不在允许范围内")
}

// settingsItem is one patched value: the field it belongs to and the raw JSON
// the page sent for it.
type settingsItem struct {
	field *settingsResolvedField
	raw   json.RawMessage
}

// settingsItemLoads applies one patched item to a copy of the stored
// configuration and runs the loader's checks on the result: how a refusal is
// attributed when a patch wrote several items together.
func settingsItemLoads(base config.Root, item settingsItem) bool {
	one, err := cloneSettingsRoot(base)
	if err != nil {
		return false
	}
	one.LLMModels = base.LLMModels
	if item.field.settingsAssign(&one, item.raw) != nil {
		return false
	}
	if normalizeMemoryModelPath(&one, item.field.path) != nil || normalizeSystemModelPath(&one, item.field.path) != nil {
		return false
	}
	return settingsCandidateLoads(one) == nil
}

// ===== Settings page: GET/PATCH /api/settings (plan 191 §3.1) =====
// handleSettings serves the settings page's reads and group saves.
func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.getSettings(w, r)
	case http.MethodPatch:
		s.patchSettings(w, r)
	default:
		http.Error(w, "method", http.StatusMethodNotAllowed)
	}
}

// getSettings answers every registered path's current value.
func (s *Server) getSettings(w http.ResponseWriter, r *http.Request) {
	root, err := s.persistedConfig(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	values := make(map[string]any, len(settingsOrder))
	secrets := make(map[string]any)
	for _, path := range settingsOrder {
		field := settingsByPath[path]
		value := field.settingsFieldValue(root)
		if field.secret {
			secrets[path] = settingsSecretValue(value)
			continue
		}
		values[path] = value
	}
	writeSettingsJSON(w, http.StatusOK, map[string]any{
		"values":  values,
		"secrets": secrets,
		"meta": map[string]any{
			// A machine with no usable sandbox has nothing to configure: the
			// whole 审批与沙箱 surface is hidden and the composer's preset
			// reads 完全访问 (plans 215, 191 §0.12, §0.22). One flag stands for
			// the whole section on purpose — the 允许联网 switch lives in it,
			// and a second flag describing the same screen is how the two
			// drift apart.
			"approval_presets_visible": safety.SandboxAvailable(),
			// The interop switch is offered only on a machine that has
			// Claude Code's session directory: without it the switch would
			// promise an interop that cannot run (owner 2026-10-30, plan
			// 195 §3.7). The stored value stays whatever it is while the
			// row is hidden.
			"claude_code_available": process.ClaudeCodeDetected(),
			// The handoff prompt's 恢复默认 button needs the prompt it restores
			// to: the reply never invents its own copy (plan 191 §0.13).
			"builtin_handoff_prompt": assembly.DefaultPrompt,
		},
	})
}

// patchSettings applies one group's changes.
func (s *Server) patchSettings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Values  map[string]json.RawMessage `json:"values"`
		Secrets map[string]string          `json:"secrets"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeSettingsJSON(w, http.StatusBadRequest, settingsPatchError{Message: "请求格式不正确"})
		return
	}
	wrote := map[string]any{"saved": true, "applies": "next_turn"}
	if len(req.Values) == 0 && len(req.Secrets) == 0 {
		writeSettingsJSON(w, http.StatusOK, wrote)
		return
	}
	// Every named path must be one the page draws, and a credential may only
	// arrive through the secrets field: nothing is read or written before that
	// is settled.
	for path := range req.Values {
		field, ok := settingsFieldFor(path)
		if !ok {
			writeSettingsJSON(w, http.StatusBadRequest, settingsPatchError{Path: path, Message: "没有这个配置项"})
			return
		}
		if field.secret {
			writeSettingsJSON(w, http.StatusBadRequest, settingsPatchError{Path: path, Message: "凭据请通过 secrets 字段提交"})
			return
		}
	}
	for path := range req.Secrets {
		field, ok := settingsFieldFor(path)
		if !ok {
			writeSettingsJSON(w, http.StatusBadRequest, settingsPatchError{Path: path, Message: "没有这个配置项"})
			return
		}
		if !field.secret {
			writeSettingsJSON(w, http.StatusBadRequest, settingsPatchError{Path: path, Message: "这个配置项不是凭据"})
			return
		}
	}

	base, err := s.persistedConfig(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	candidate, err := cloneSettingsRoot(base)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// The clone is a JSON round trip, and the model table rides on the root as a
	// runtime field — so put the rows back: a setting that names a model (the two
	// memory choices) resolves against the table this install actually has.
	candidate.LLMModels = base.LLMModels

	items := make([]settingsItem, 0, len(req.Values)+len(req.Secrets))
	for _, path := range settingsOrder {
		field := settingsByPath[path]
		raw, ok := req.Values[path]
		if !ok {
			// An empty secret is "leave it alone" — the page's 更换 box is
			// opened, then left blank (plan 191 §0.20).
			if text, has := req.Secrets[path]; has && strings.TrimSpace(text) != "" {
				raw, ok = mustSettingsJSON(text), true
			}
		}
		if !ok {
			continue
		}
		if err := field.settingsAssign(&candidate, raw); err != nil {
			var refusal *settingsPatchRefusal
			if errors.As(err, &refusal) {
				writeSettingsJSON(w, http.StatusBadRequest, refusal.body)
				return
			}
			writeSettingsJSON(w, http.StatusBadRequest, settingsPatchError{Path: path, Message: "取值格式不正确"})
			return
		}
		// The memory pipeline's two model choices name a configured model or
		// "current" (the conversation's own): a legacy label is translated to
		// the row id it names, and a reference nothing carries is refused here
		// rather than by a memory run much later (plan 265).
		if err := normalizeMemoryModelPath(&candidate, path); err != nil {
			writeSettingsJSON(w, http.StatusBadRequest, settingsPatchError{Path: path, Message: err.Error()})
			return
		}
		// The two system subagents' model rows — the /goal evaluator's and the
		// exit-plan reviewer's — are the same kind of choice one step
		// narrower: a configured row and nothing else, because the engine
		// resolves each globally (plans 299, 313).
		if err := normalizeSystemModelPath(&candidate, path); err != nil {
			writeSettingsJSON(w, http.StatusBadRequest, settingsPatchError{Path: path, Message: err.Error()})
			return
		}
		items = append(items, settingsItem{field: field, raw: raw})
	}
	if len(items) == 0 {
		writeSettingsJSON(w, http.StatusOK, wrote)
		return
	}
	// The loader's own checks judge the candidate every item was applied to,
	// not each item on its own: a patch is one write, and two items that are
	// only valid together — a cleared row's model and its level — must not be
	// refused halfway on a state that is never stored. A refusal names the
	// item that fails on its own, else the last one written: its Chinese
	// range description is what the page shows (plan 191 §0.1, §0.20).
	if err := settingsCandidateLoads(candidate); err != nil {
		refused := items[len(items)-1].field
		for _, item := range items {
			if !settingsItemLoads(base, item) {
				refused = item.field
				break
			}
		}
		writeSettingsJSON(w, http.StatusBadRequest, settingsRangeRefused(refused).(*settingsPatchRefusal).body)
		return
	}
	applied := make([]*settingsResolvedField, len(items))
	for i, item := range items {
		applied[i] = item.field
	}

	sections := settingsSectionsOf(applied)
	if err := s.Env.WriteRootSections(r.Context(), sections, candidate); err != nil {
		var refused *configSectionError
		var invalid *state.InvalidSectionError
		switch {
		case errors.As(err, &refused):
			writeSettingsJSON(w, refused.status, settingsPatchError{Message: refused.msg})
		case errors.As(err, &invalid):
			writeSettingsJSON(w, http.StatusBadRequest,
				settingsPatchError{Path: settingsFirstPathIn(applied, invalid.Section), Message: "这个组里有取值不被接受"})
		default:
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
		return
	}
	writeSettingsJSON(w, http.StatusOK, wrote)
}

// memoryModelPaths are the two settings that name a configured model instead of
// a budget: the model the memory pipeline extracts and consolidates on.
const (
	memoryExtractModelPath       = "memories.extract_model"
	memoryConsolidationModelPath = "memories.consolidation_model"
)

// normalizeMemoryModelPath puts one memory model setting into the form the
// pipeline runs with: "current" (the conversation's own model, and the empty
// value, which the page shows as that default), or the id of a configured model
// row. A legacy "provider/model" label resolves to the row it names, so a page
// written before plan 262 keeps working; a value that names no configured model
// is refused — the memory stages run on that row, and a stale reference is not a
// preference. A path that is not one of the two is left alone.
func normalizeMemoryModelPath(cfg *config.Root, path string) error {
	if cfg == nil {
		return nil
	}
	var value *string
	switch path {
	case memoryExtractModelPath:
		value = &cfg.Memories.ExtractModel
	case memoryConsolidationModelPath:
		value = &cfg.Memories.ConsolidationModel
	default:
		return nil
	}
	ref := strings.TrimSpace(*value)
	if ref == "" || ref == config.MemoryModelCurrent {
		return nil
	}
	entry, ok := config.ResolveModelRef(cfg, "main", ref)
	if !ok {
		return fmt.Errorf("这个设置项要选一个已配置的模型")
	}
	*value = strings.TrimSpace(entry.ID)
	return nil
}

// The system subagents' model rows: the /goal evaluator's (plan 299), the
// exit-plan approval's reviewer (plan 313) and the idle composer's next-step
// suggestion (plan 453). Each is one global row, chosen on the settings page's
// subagent tab.
const (
	goalEvaluatorModelPath    = "agents.goal_evaluator.model"
	planReviewerModelPath     = "agents.plan_reviewer.model"
	promptSuggestionModelPath = "agents.prompt_suggestion.model"
)

// normalizeSystemModelPath puts one of those rows' models into the form the
// engine resolves globally: the id of a configured model row. Empty is "no
// global row" and stays empty; a legacy "provider/model" label resolves to the
// row it names; anything else is refused here rather than by a round much
// later. The row id is what makes the choice global: only the id branch of the
// reference resolution ignores the agent name, so a stored label would silently
// become a per-agent reference.
func normalizeSystemModelPath(cfg *config.Root, path string) error {
	if cfg == nil {
		return nil
	}
	var row *config.SubagentConfig
	switch path {
	case goalEvaluatorModelPath:
		row = &cfg.Agents.GoalEvaluator
	case planReviewerModelPath:
		row = &cfg.Agents.PlanReviewer
	case promptSuggestionModelPath:
		row = &cfg.Agents.PromptSuggestion
	default:
		return nil
	}
	ref := strings.TrimSpace(row.Model)
	if ref == "" {
		return nil
	}
	entry, ok := config.ResolveModelRef(cfg, "main", ref)
	if !ok {
		return fmt.Errorf("这个设置项要选一个已配置的模型")
	}
	row.Model = strings.TrimSpace(entry.ID)
	return nil
}

// settingsCandidateLoads runs the loader's own checks over the candidate
// configuration. Nothing it changes is written: the answer is only whether the
// configuration would start.
func settingsCandidateLoads(candidate config.Root) error {
	probe, err := cloneSettingsRoot(candidate)
	if err != nil {
		return err
	}
	// The clone is a JSON round trip and the model table rides on the root as a
	// runtime field, so put the rows back — exactly as the candidate above got
	// them from the configuration it was read from. The loader's checks resolve
	// model references by row id (agents.goal_evaluator.model and
	// agents.plan_reviewer.model among them, plans 299, 313), and a probe
	// without the table would refuse every one of them: the
	// answer has to be the one the composed configuration gets, and that
	// configuration carries the table (process.composeSectionsFrom).
	probe.LLMModels = candidate.LLMModels
	return config.FinishLoad(&probe)
}

// cloneSettingsRoot deep-copies a root, so a candidate can be changed and
// validated without touching the configuration the copy came from — a shallow
// copy would share the sections' maps and slices.
func cloneSettingsRoot(root config.Root) (config.Root, error) {
	raw, err := json.Marshal(root)
	if err != nil {
		return config.Root{}, err
	}
	var out config.Root
	if err := json.Unmarshal(raw, &out); err != nil {
		return config.Root{}, err
	}
	return out, nil
}

// settingsSectionsOf lists the sections the applied items belong to, once each,
// in registry order.
func settingsSectionsOf(applied []*settingsResolvedField) []string {
	seen := make(map[string]bool, len(applied))
	out := make([]string, 0, len(applied))
	for _, field := range applied {
		if seen[field.section] {
			continue
		}
		seen[field.section] = true
		out = append(out, field.section)
	}
	return out
}

// settingsFirstPathIn names the first applied path of a section, so a refusal
// the store produced without a path still points at a row.
func settingsFirstPathIn(applied []*settingsResolvedField, section string) string {
	for _, field := range applied {
		if field.section == section {
			return field.path
		}
	}
	return ""
}

// mustSettingsJSON renders a string as the JSON value it is; a string always
// renders, so there is nothing to fail on.
func mustSettingsJSON(text string) json.RawMessage {
	raw, err := json.Marshal(text)
	if err != nil {
		return json.RawMessage(fmt.Sprintf("%q", text))
	}
	return raw
}

// writeSettingsJSON answers with a JSON body and its status.
func writeSettingsJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// ===== Configuration editor: what stops a save (plan 191 §3.2) =====
// configFileSyntax is the first line the parser refuses, and why, in Chinese
// for the editor to show above itself (plan 191 §0.19). The line is 1-based.
type configFileSyntax struct {
	line    int
	message string
}

var (
	// yamlErrorLine is where yaml.v3 says the trouble is.
	yamlErrorLine = regexp.MustCompile(`line (\d+):`)
	// yamlKeyLine is a line that names a key, which is what a mapping body is
	// made of.
	yamlKeyLine = regexp.MustCompile(`^\s*[^:#\s][^:#]*:(\s|$)`)
	// yamlKeyLookingLine is a line that looks like a key with its colon lost:
	// an identifier, a space, and something after it.
	yamlKeyLookingLine = regexp.MustCompile(`^\s*[A-Za-z_][\w.-]*\s+\S`)
)

// configFileSyntaxError reports the first thing that makes text unusable, or
// nil when it is YAML the runtime could read.
func configFileSyntaxError(text string) *configFileSyntax {
	if syntax := yamlParseSyntax(text); syntax != nil {
		return syntax
	}
	return missingColonSyntax(text)
}

// yamlParseSyntax runs the parser and translates its refusal. The parser is the
// authority for tabs and unterminated quotes, which it cannot read at all.
func yamlParseSyntax(text string) *configFileSyntax {
	var document yaml.Node
	err := yaml.Unmarshal([]byte(text), &document)
	if err == nil {
		return nil
	}
	reason := err.Error()
	line := 0
	if match := yamlErrorLine.FindStringSubmatch(reason); len(match) == 2 {
		if n, convErr := strconv.Atoi(match[1]); convErr == nil {
			line = n
		}
	}
	message := "不是合法的 YAML"
	switch {
	case strings.Contains(reason, "cannot start any token"):
		message = "缩进不能用 Tab"
	case strings.Contains(reason, "unexpected end of stream"):
		message = "引号没有闭合"
	case strings.Contains(reason, "could not find expected ':'"):
		message = "缺少冒号"
	case strings.Contains(reason, "did not find expected"),
		strings.Contains(reason, "mapping values are not allowed"):
		message = "缩进不正确"
	}
	if line < 1 {
		line = 1
	}
	return &configFileSyntax{line: line, message: message}
}

// missingColonSyntax catches the one mistake the parser forgives: a key whose
// colon is gone. YAML reads `token abc` inside a mapping as the plain scalar
// "token abc", so the document still parses — and the setting simply vanishes,
// which is the outcome the editor must refuse instead (the prototype's own
// 配置文件 scene is exactly this line).
func missingColonSyntax(text string) *configFileSyntax {
	parentIndent := -1
	// parentIsKey says whether the block the current line sits in was opened by
	// a key, which is what makes a colonless line a mistake rather than a
	// continuation of a list item or a block scalar's own text.
	parentIsKey := true
	for i, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " "))
		if trimmed == "-" || strings.HasPrefix(trimmed, "- ") {
			parentIndent, parentIsKey = indent, false
			continue
		}
		if yamlKeyLine.MatchString(line) {
			// A block scalar's body is text, not keys: it goes unexamined.
			value := strings.TrimSpace(line[strings.Index(line, ":")+1:])
			blockScalar := strings.HasPrefix(value, "|") || strings.HasPrefix(value, ">")
			parentIndent, parentIsKey = indent, !blockScalar
			continue
		}
		if parentIsKey && indent > parentIndent && yamlKeyLookingLine.MatchString(line) {
			return &configFileSyntax{line: i + 1, message: "缺少冒号"}
		}
		parentIndent, parentIsKey = indent, false
	}
	return nil
}
