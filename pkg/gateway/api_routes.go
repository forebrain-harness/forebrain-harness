package gateway

func (s *Server) AttachExtraRoutes(routes Routes) {
	s.attachAgentWSFSRoutes(routes)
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
	// The session's memory-recall view (plan 584): what memory entered this
	// conversation's context, what the model cited from it, and the counts
	// between — computed once, by the shared collector, over persisted rows.
	chatSessions.Get("/:id/memories", s.handleSessionMemories)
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
	// Side questions (/btw, plan 540): asked over REST because the chat
	// socket's inbox is busy for the whole run a question is asked beside.
	// The page and the VS Code panel both read and clear the kept ones here.
	chatSessions.Post("/:id/side-questions", s.batchReadOnly(s.handleSideQuestionAsk))
	chatSessions.Get("/:id/side-questions", s.handleSideQuestionsList)
	chatSessions.Delete("/:id/side-questions", s.batchReadOnly(s.handleSideQuestionsClear))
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
	chatSessions.Post("/:id/artifacts/:aid/open", s.handleSessionArtifactOpen)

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
