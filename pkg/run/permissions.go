// Permission evaluation: the tool middleware, helpers, and the runtime facade.
package run

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)

// newToolPermissionMiddleware is the single approval boundary shared by built-
// in, skill, and MCP tools. PreToolUse middleware is registered before it, so
// hooks can block or rewrite input; rewritten input is then evaluated here and
// finally executed by the tool (whose shell path applies the sandbox).
func (r *Runner) newToolPermissionMiddleware() llm.ToolMiddleware {
	return func(llmTool *llm.Tool, next llm.ToolHandler) llm.ToolHandler {
		return func(ctx context.Context, arguments string) (any, error) {
			if r == nil || llmTool == nil {
				return next(ctx, arguments)
			}
			name := strings.TrimSpace(llmTool.Name())
			payload := toolArgumentsMap(arguments)
			// What tool policy already blocks is refused before the operator is
			// asked about it: a prompt whose only outcome can be a refusal is
			// noise, and for a subagent it interrupts the user over a tool the
			// child was never allowed to call. The tools re-check this
			// themselves; running it here only moves the answer earlier.
			if r.tools != nil {
				if err := r.tools.GuardTool(ctx, name); err != nil {
					return nil, err
				}
			}
			sessionID := tool.ConversationSessionIDFromContext(ctx)
			decision := r.evaluateToolPermission(sessionID, name, payload)
			decision = r.applyMCPToolApprovalPolicy(ctx, name, decision)
			requestPermissions := strings.EqualFold(name, "request_permissions")
			// A background process's read-only actions read back what a start
			// already did, and no preset asks about them (owner 2026-12-05):
			// not a question, and not the refusal a never-ask policy turns an
			// unanswered question into. A deny rule the operator wrote is the
			// one thing that still refuses them.
			if processReadsBack(name, payload) && !(decision.Behavior == safety.BehaviorDeny && decision.Matched != nil) {
				return next(ctx, arguments)
			}
			if decision.Behavior == safety.BehaviorDeny {
				if requestPermissions {
					return deniedRequestPermissionsResult(ctx, next, arguments, requestPermissionsPolicyDenyReason(decision))
				}
				return nil, formatPermissionDenyError(decision, name, payload)
			}

			// A replay approval is scoped to this one call by the orchestration
			// layer. Do not create a second pending action for it.
			if tool.ApprovedActionIDFromContext(ctx) != "" {
				approvedCtx := tool.WithPolicyApproved(ctx, true)
				if r.approvedActionBypassesSandbox(ctx) {
					approvedCtx = tool.WithSandboxBypassApproved(approvedCtx, true)
				}
				if requestPermissions {
					tool.CapturePolicyApprovalReason(approvedCtx, "the user approved this request in an approval prompt")
				}
				return next(approvedCtx, arguments)
			}
			if strings.EqualFold(name, "shell") && tool.ShellCommandIsApplyPatch(permissionInput(name, payload)) {
				// The patch handler evaluates all affected paths as one operation.
				// Routing it through the generic shell prompt would approve an
				// opaque heredoc before those paths have been inspected.
				return next(ctx, arguments)
			}

			if r.tools != nil {
				if meta, known := r.tools.ToolMetaByName(name); known && strings.TrimSpace(meta.Category) != "" {
					payload["category"] = strings.TrimSpace(meta.Category)
					if strings.EqualFold(strings.TrimSpace(meta.Category), "mcp") {
						payload["mcp_approval_mode"] = appcfg.MCPToolApprovalMode(meta.MCPApprovalMode).Normalized()
					}
				}
			}
			if decision.Behavior == safety.BehaviorAllow {
				approvedCtx := tool.WithPolicyApproved(ctx, true)
				if decision.BypassSandbox {
					approvedCtx = tool.WithSandboxBypassApproved(approvedCtx, true)
				}
				if requestPermissions {
					tool.CapturePolicyApprovalReason(approvedCtx, requestPermissionsApprovalExemptionReason(decision))
				}
				return next(approvedCtx, arguments)
			}
			// Known-safe commands skip the prompt under unless-trusted, matching
			// the upstream safelist, whichever default reason was reached.
			if isShellPermissionKind(name) && decision.IsUnmatchedAsk() &&
				r.PermissionSnapshotForSession(sessionID).ApprovalPolicy.Mode == safety.ApprovalUnlessTrusted &&
				safety.ShellCommandIsKnownSafe(permissionInput(name, payload)) {
				return next(tool.WithPolicyApproved(ctx, true), arguments)
			}
			if requestPermissions {
				// The tool normalizes paths and owns the structured permission
				// approval event. Generic middleware must not pre-authorize it.
				return next(ctx, arguments)
			}
			if toolOwnsApprovalProtocol(name) {
				return next(ctx, arguments)
			}
			id, pending, err := r.actionHook(ctx, name, payload)
			if err != nil {
				return nil, err
			}
			if pending && strings.TrimSpace(id) != "" {
				tool.CaptureToolRequiresAction(ctx, id, name, map[string]any{"requires_action": true})
				return nil, &tool.RequiresActionError{
					ActionID:   id,
					ActionKind: name,
					ToolName:   name,
					ToolInput:  payload,
				}
			}
			return next(tool.WithPolicyApproved(ctx, true), arguments)
		}
	}
}

// sessionConfig is the configuration the calling conversation's sandbox
// decisions are made under: AppCfg, with the conversation's own sandbox mode
// in force when it picked one for itself.
func (r *Runner) sessionConfig(ctx context.Context) *appcfg.Root {
	return safety.ConfigForSnapshot(r.Config(), r.PermissionSnapshotForSession(tool.ConversationSessionIDFromContext(ctx)))
}

func (r *Runner) sandboxAllowsFileMutation(ctx context.Context, kind string, payload map[string]any, decision safety.Decision) bool {
	if r == nil || r.Config() == nil || decision.Behavior != safety.BehaviorAsk || decision.Reason != "default_ask" {
		return false
	}
	switch safety.CanonicalToolName(kind) {
	case "Write", "Edit", "MultiEdit":
	default:
		return false
	}
	snapshot := r.PermissionSnapshotForSession(tool.ConversationSessionIDFromContext(ctx))
	cfg := safety.ConfigForSnapshot(r.Config(), snapshot)
	if cfg.DangerFullAccessEnabled() {
		return true
	}
	if cfg.SandboxMode != appcfg.SandboxModeWorkspaceWrite {
		return false
	}

	targets := approvalPayloadPaths(payload)
	if len(targets) == 0 {
		return false
	}
	cwd := strings.TrimSpace(tool.ProjectRootFromContext(ctx))
	if cwd == "" {
		cwd = strings.TrimSpace(r.ProjectRoot)
	}
	if cwd == "" {
		var err error
		cwd, err = os.Getwd()
		if err != nil {
			return false
		}
	}
	var err error
	cwd, err = filepath.Abs(cwd)
	if err != nil {
		return false
	}
	additionalDirs := []string(nil)
	if r.tools != nil {
		additionalDirs = r.tools.AllowedRoots()
	}
	runtimeConfig := safety.ConvertToRuntimeConfig(
		safety.LocalConfigSources(strings.TrimSpace(r.Home), cfg),
		snapshot, cwd, cwd, os.TempDir(), additionalDirs,
	)
	for _, target := range targets {
		if !filepath.IsAbs(target) {
			target = filepath.Join(cwd, target)
		}
		target, err = filepath.Abs(target)
		if err != nil {
			return false
		}
		for _, denied := range runtimeConfig.Filesystem.DenyWrite {
			if sandboxPathContains(denied, target) {
				return false
			}
		}
		allowed := false
		for _, root := range runtimeConfig.Filesystem.AllowWrite {
			if sandboxPathContains(root, target) {
				allowed = true
				break
			}
		}
		if !allowed || permissionSnapshotDeniesWrite(snapshot, target, cwd, tool.RunIDFromContext(ctx)) {
			return false
		}
	}
	return true
}

func approvalPayloadPaths(payload map[string]any) []string {
	var paths []string
	switch values := payload["resolved_paths"].(type) {
	case []string:
		paths = append(paths, values...)
	case []any:
		for _, value := range values {
			if path, ok := value.(string); ok {
				paths = append(paths, path)
			}
		}
	}
	if len(paths) == 0 {
		if path := strings.TrimSpace(payloadString(payload, "resolved_file_path")); path != "" {
			paths = append(paths, path)
		} else if path := approvalPayloadPath(payload); path != "" {
			paths = append(paths, path)
		}
	}
	return paths
}

func permissionSnapshotDeniesWrite(snapshot safety.Snapshot, target, cwd, runID string) bool {
	for _, grant := range snapshot.FileSystemGrants {
		if grant.Scope == safety.GrantScopeTurn && (runID == "" || strings.TrimSpace(grant.RunID) != strings.TrimSpace(runID)) {
			continue
		}
		if grant.Entry.Access != safety.FileSystemAccessDeny {
			continue
		}
		path, ok := grant.Entry.Path.Resolve(cwd)
		if ok && sandboxPathContains(path, target) {
			return true
		}
	}
	return false
}

func sandboxPathContains(root, target string) bool {
	root = strings.TrimSpace(root)
	target = strings.TrimSpace(target)
	if root == "" || target == "" {
		return false
	}
	_, err := tool.ResolveWithinRoots(target, []string{root})
	return err == nil
}

func (r *Runner) applyMCPToolApprovalPolicy(ctx context.Context, name string, decision safety.Decision) safety.Decision {
	if r == nil || r.tools == nil {
		return decision
	}
	meta, ok := r.tools.ToolMetaByName(name)
	if !ok || !strings.EqualFold(strings.TrimSpace(meta.Category), "mcp") {
		return decision
	}
	if strings.HasPrefix(decision.Reason, "matched_deny_rule") {
		return decision
	}
	// An operator escape already settled this call, and the MCP hints are an
	// approval requirement — there is no approval left to require. The two
	// escapes have to be treated alike here: mcpPermissionPromptAutoApproved
	// below only recognizes full access when it is the *configured* approval
	// policy, so a Full Access preset picked for the session left destructive
	// MCP tools asking under a mode whose whole point is not to ask, and with
	// the session's approval mode set to never that ask is refused outright.
	if decision.IsOperatorOverride() {
		return decision
	}
	mode := appcfg.MCPToolApprovalMode(meta.MCPApprovalMode).Normalized()
	if mode == appcfg.MCPToolApprovalApprove || r.mcpPermissionPromptAutoApproved(ctx) {
		return safety.Decision{Behavior: safety.BehaviorAllow, Mode: decision.Mode, Reason: "mcp_tool_auto_approved"}
	}
	if !mcpToolRequiresApproval(meta.ReadOnlyHint, meta.DestructiveHint, meta.OpenWorldHint, mode) {
		return safety.Decision{Behavior: safety.BehaviorAllow, Mode: decision.Mode, Reason: "mcp_tool_approval_not_required"}
	}
	if decision.Reason == "matched_allow_rule" {
		return decision
	}
	return safety.Decision{Behavior: safety.BehaviorAsk, Mode: decision.Mode, Reason: "mcp_tool_requires_approval"}
}

func (r *Runner) mcpPermissionPromptAutoApproved(ctx context.Context) bool {
	if r == nil {
		return false
	}
	snapshot := r.PermissionSnapshotForSession(tool.ConversationSessionIDFromContext(ctx))
	if snapshot.ApprovalPolicy.Mode != safety.ApprovalNever || r.Config() == nil {
		return false
	}
	if safety.ConfigForSnapshot(r.Config(), snapshot).DangerFullAccessEnabled() {
		return true
	}
	return r.restrictedProfileHasFullDiskWrite(ctx, snapshot)
}

func (r *Runner) restrictedProfileHasFullDiskWrite(ctx context.Context, snapshot safety.Snapshot) bool {
	if r == nil || r.Config() == nil {
		return false
	}
	cfg := safety.ConfigForSnapshot(r.Config(), snapshot)
	cwd, err := tool.WorkingDir(ctx)
	if err != nil {
		return false
	}
	if cwd, err = filepath.Abs(cwd); err != nil {
		return false
	}
	entries := []safety.FileSystemPermissionEntry{{
		Path: safety.FileSystemPermissionPath{
			Type:  safety.FileSystemPermissionPathTypeSpecial,
			Value: &safety.FileSystemSpecialPath{Kind: safety.FileSystemSpecialPathRoot},
		},
		Access: safety.FileSystemAccessRead,
	}}
	if cfg.SandboxMode == appcfg.SandboxModeWorkspaceWrite {
		entries = append(entries, safety.FileSystemPermissionEntry{
			Path: safety.FileSystemPermissionPath{
				Type:  safety.FileSystemPermissionPathTypeSpecial,
				Value: &safety.FileSystemSpecialPath{Kind: safety.FileSystemSpecialPathProjectRoots},
			},
			Access: safety.FileSystemAccessWrite,
		})
		runtimeConfig := safety.ConvertToRuntimeConfig(
			safety.LocalConfigSources(strings.TrimSpace(r.Home), cfg),
			safety.Snapshot{}, cwd, cwd, os.TempDir(), nil,
		)
		for _, path := range runtimeConfig.Filesystem.AllowWrite {
			entries = append(entries, safety.FileSystemPermissionEntry{
				Path: safety.NewFileSystemPermissionPath(path), Access: safety.FileSystemAccessWrite,
			})
		}
	}
	runID := strings.TrimSpace(tool.RunIDFromContext(ctx))
	for _, grant := range snapshot.FileSystemGrants {
		if grant.Scope == safety.GrantScopeTurn && (runID == "" || strings.TrimSpace(grant.RunID) != runID) {
			continue
		}
		entries = append(entries, grant.Entry)
	}
	return fileSystemEntriesHaveFullDiskWrite(entries, cwd)
}

func fileSystemEntriesHaveFullDiskWrite(entries []safety.FileSystemPermissionEntry, cwd string) bool {
	hasRootWrite := false
	for _, entry := range entries {
		if entry.Access == safety.FileSystemAccessWrite && entry.Path.Type == safety.FileSystemPermissionPathTypeSpecial &&
			entry.Path.Value != nil && entry.Path.Value.Kind == safety.FileSystemSpecialPathRoot {
			hasRootWrite = true
			break
		}
	}
	if !hasRootWrite {
		return false
	}
	for _, entry := range entries {
		if entry.Access == safety.FileSystemAccessWrite {
			continue
		}
		switch entry.Path.Type {
		case safety.FileSystemPermissionPathTypeGlobPattern:
			return false
		case safety.FileSystemPermissionPathTypePath:
			if !hasSameTargetWrite(entries, entry.Path, cwd) {
				return false
			}
		case safety.FileSystemPermissionPathTypeSpecial:
			if entry.Path.Value == nil {
				continue
			}
			switch entry.Path.Value.Kind {
			case safety.FileSystemSpecialPathRoot:
				if entry.Access == safety.FileSystemAccessDeny {
					return false
				}
			case safety.FileSystemSpecialPathSlashTmp:
				if runtime.GOOS != "windows" && !hasSameTargetWrite(entries, entry.Path, cwd) {
					return false
				}
			case safety.FileSystemSpecialPathMinimal, safety.FileSystemSpecialPathUnknown:
			default:
				if !hasSameTargetWrite(entries, entry.Path, cwd) {
					return false
				}
			}
		}
	}
	return true
}

func hasSameTargetWrite(entries []safety.FileSystemPermissionEntry, target safety.FileSystemPermissionPath, cwd string) bool {
	for _, candidate := range entries {
		if candidate.Access != safety.FileSystemAccessWrite {
			continue
		}
		if candidate.Path.Key() == target.Key() {
			return true
		}
		candidatePath, candidateOK := candidate.Path.Resolve(cwd)
		targetPath, targetOK := target.Resolve(cwd)
		if candidateOK && targetOK && filepath.Clean(candidatePath) == filepath.Clean(targetPath) {
			stableCandidate := candidate.Path.Type != safety.FileSystemPermissionPathTypeSpecial ||
				(candidate.Path.Value != nil && (candidate.Path.Value.Kind == safety.FileSystemSpecialPathRoot || candidate.Path.Value.Kind == safety.FileSystemSpecialPathSlashTmp))
			stableTarget := target.Type != safety.FileSystemPermissionPathTypeSpecial ||
				(target.Value != nil && (target.Value.Kind == safety.FileSystemSpecialPathRoot || target.Value.Kind == safety.FileSystemSpecialPathSlashTmp))
			if stableCandidate && stableTarget {
				return true
			}
		}
	}
	return false
}

func deniedRequestPermissionsResult(ctx context.Context, next llm.ToolHandler, arguments, reason string) (any, error) {
	if next == nil {
		return nil, nil
	}
	return next(tool.WithRequestPermissionsDenied(ctx, reason), arguments)
}

// toolOwnsApprovalProtocol reports the tools that raise their own approval
// question. The middleware still judges the operator's rules for them first —
// a deny refuses before the tool runs and an allow skips every question — and
// only whether the call is a question at all is left to the tool.
func toolOwnsApprovalProtocol(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "write_file", "edit_file":
		// File mutations resolve and validate their target before calling the
		// shared action hook. Asking here would bypass that ordering, turning
		// an invalid path into an approval with no target or accept choices.
		return true
	case "user_interaction", "enter_plan_mode", "exit_plan_mode":
		return true
	case "web_fetch":
		// The fetch tool owns its question (plan 552): it knows the public
		// documentation hosts that are not a question at all, and it is the only
		// place that can put the two facts the approval must disclose into the
		// payload — a private address being allowed, and the fetch being routed
		// through a third-party provider. Asking here with the raw arguments
		// asked about every documentation site and showed neither fact.
		return true
	case "browser_act", "browser_evaluate":
		// The browser tools ask their own question (plan 547): browser_act knows
		// the URL the tab is really on only after asking the extension for it
		// (tab_info), which is also what makes the remembered domain rule
		// possible; browser_evaluate asks every time, and nothing above this
		// line could know that. The operator's deny and allow rules are still
		// judged here first.
		return true
	case "skill_publish":
		// Publishing a draft asks its own question, and the question is the
		// tool's substance: the skill name, the version note the user is
		// accepting, the draft that would release, and the fact that it takes
		// effect next session. A prompt raised here would carry the call's raw
		// arguments instead, without any of them.
		return true
	default:
		return false
	}
}

func (r *Runner) approvedActionBypassesSandbox(ctx context.Context) bool {
	if r == nil || r.Actions == nil {
		return false
	}
	actionID := strings.TrimSpace(tool.ApprovedActionIDFromContext(ctx))
	if actionID == "" {
		return false
	}
	action, err := r.Actions.Get(ctx, actionID)
	if err != nil || action == nil || action.Status != state.ActionApproved {
		return false
	}
	var payload map[string]any
	if json.Unmarshal([]byte(action.PayloadJSON), &payload) != nil {
		return false
	}
	return strings.EqualFold(
		strings.TrimSpace(payloadString(payload, "sandbox_permissions")),
		string(safety.SandboxPermissionsRequireEscalated),
	)
}

func toolArgumentsMap(arguments string) map[string]any {
	arguments = strings.TrimSpace(arguments)
	if arguments == "" {
		return map[string]any{}
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(arguments), &payload); err != nil || payload == nil {
		return map[string]any{"raw": arguments}
	}
	return payload
}

func approvalPayloadPath(payload map[string]any) string {
	for _, key := range []string{"file_path", "path"} {
		if value, ok := payload[key].(string); ok && strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

var errToolRequestPreviouslyDenied = errors.New("this tool request was already denied; change the command or ask to adjust permissions")

func formatPermissionDenyError(decision safety.Decision, kind string, payload map[string]any) error {
	reason := strings.TrimSpace(decision.Reason)
	suggestion := buildDenySuggestionHint(kind, payload)
	if decision.Matched != nil {
		mv := decision.Matched.Value
		src := strings.TrimSpace(string(decision.Matched.Source))
		rule := strings.TrimSpace(safety.FormatRuleString(mv))
		if rule == "" {
			rule = strings.TrimSpace(mv.ToolName)
		}
		if rule != "" {
			detail := rule
			if src != "" {
				detail = rule + " (" + src + ")"
			}
			if reason == "" {
				return fmt.Errorf("permission denied by rule %s%s", detail, suggestion)
			}
			return fmt.Errorf("permission denied (%s) by rule %s%s", reason, detail, suggestion)
		}
	}
	if reason != "" {
		return fmt.Errorf("permission denied (%s)%s", reason, suggestion)
	}
	if suggestion != "" {
		return fmt.Errorf("permission denied%s", suggestion)
	}
	return errToolRequestPreviouslyDenied
}

// buildDenySuggestionHint returns a suffix string with copy-pasteable rule
// suggestions when the permission engine denies a tool call. Empty when no
// suggestion can be produced.
func buildDenySuggestionHint(kind string, payload map[string]any) string {
	if strings.TrimSpace(kind) == "" {
		return ""
	}
	sug := safety.BuildToolApprovalSuggestion(kind, payload)
	exact := strings.TrimSpace(sug.ExactRuleContent)
	prefix := strings.TrimSpace(sug.PrefixRuleContent)
	tool := strings.TrimSpace(sug.PermissionToolName)
	if tool == "" || (exact == "" && prefix == "") {
		return "; change the input or adjust permissions"
	}
	parts := make([]string, 0, 2)
	if prefix != "" {
		parts = append(parts, safety.FormatRuleString(safety.PermissionRuleValue{
			ToolName:    tool,
			RuleContent: prefix,
		}))
	}
	if exact != "" && exact != prefix {
		parts = append(parts, safety.FormatRuleString(safety.PermissionRuleValue{
			ToolName:    tool,
			RuleContent: exact,
		}))
	}
	if len(parts) == 0 {
		return "; change the input or adjust permissions"
	}
	return "; to allow, add an allow rule such as " + strings.Join(parts, " or ")
}

// requestPermissionsApprovalExemptionReason renders a user-facing explanation
// of why a request_permissions call was auto-approved, i.e. exempted from an
// interactive approval prompt. The text names the concrete policy condition
// that matched so transcripts can explain approval-exempt decisions.
func requestPermissionsApprovalExemptionReason(decision safety.Decision) string {
	switch strings.TrimSpace(decision.Reason) {
	case "matched_allow_rule":
		if rule := formatMatchedPermissionRule(decision); rule != "" {
			return "matched allow rule " + rule
		}
		return "matched a configured allow rule"
	default:
		if reason := strings.TrimSpace(decision.Reason); reason != "" {
			return "approved by the permission policy (" + reason + ")"
		}
		return "approved by the permission policy"
	}
}

// requestPermissionsPolicyDenyReason renders a user-facing explanation of why
// a request_permissions call was denied by the permission policy without an
// interactive approval prompt.
func requestPermissionsPolicyDenyReason(decision safety.Decision) string {
	switch strings.TrimSpace(decision.Reason) {
	case "matched_deny_rule", "matched_deny_rule_in_shell_clause":
		if rule := formatMatchedPermissionRule(decision); rule != "" {
			return "matched deny rule " + rule
		}
		return "matched a configured deny rule"
	case "never_policy_default_deny", "never_policy_converts_ask_to_deny":
		return "the approval policy never prompts and no allow rule matched"
	default:
		if reason := strings.TrimSpace(decision.Reason); reason != "" {
			return "denied by the permission policy (" + reason + ")"
		}
		return "denied by the permission policy"
	}
}

func formatMatchedPermissionRule(decision safety.Decision) string {
	if decision.Matched == nil {
		return ""
	}
	rule := strings.TrimSpace(safety.FormatRuleString(decision.Matched.Value))
	if rule == "" {
		return ""
	}
	if src := strings.TrimSpace(string(decision.Matched.Source)); src != "" {
		return "`" + rule + "` (" + src + ")"
	}
	return "`" + rule + "`"
}

func payloadToMap(payload any) map[string]any {
	if m, ok := payload.(map[string]any); ok {
		return m
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return map[string]any{}
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return map[string]any{}
	}
	if m == nil {
		return map[string]any{}
	}
	return m
}

func permissionToolName(kind string) string {
	k := strings.TrimSpace(kind)
	if strings.EqualFold(k, "shell") {
		return "Bash"
	}
	return k
}

// processCommand reports the two actions of the process tool that change
// something — a start launches a command and a kill ends one — and so are
// commands by another name (owner 2026-12-05): both answer to the shell's
// rules, the prefixes a person remembered and the dangerous-command question
// alike, evaluated as the command they are. The kill is evaluated as the
// `kill <pid>` the shell would have run. A start with no command is not a
// command and is left to the tool's own refusal.
func processCommand(kind string, payload map[string]any) (string, bool) {
	if !strings.EqualFold(strings.TrimSpace(kind), "process") {
		return "", false
	}
	switch strings.ToLower(strings.TrimSpace(payloadString(payload, "action"))) {
	case "start":
		if cmd := strings.TrimSpace(payloadString(payload, "command")); cmd != "" {
			return cmd, true
		}
	case "kill":
		return "kill", true
	}
	return "", false
}

// processReadsBack reports the process actions that only read what a start
// already did: the list, a log, and a wait that probes a port, an address or
// the log. They change nothing, so no preset asks about them.
func processReadsBack(kind string, payload map[string]any) bool {
	if !strings.EqualFold(strings.TrimSpace(kind), "process") {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(payloadString(payload, "action"))) {
	case "log", "list", "wait":
		return true
	}
	return false
}

// permissionToolNameFor maps a tool kind onto the policy name its rules are
// written against, taking the payload into account where one kind answers to
// two policies. The lsp tool is that case: a call that names a file reads that
// file, so the Read rules govern it, while the file-less workspace symbol
// search is the read-only LSP policy itself. A process start or kill is a
// shell command (processCommand).
func permissionToolNameFor(kind string, payload map[string]any) string {
	k := strings.TrimSpace(kind)
	if _, ok := processCommand(k, payload); ok {
		return "Bash"
	}
	if strings.EqualFold(k, "lsp") {
		if p, ok := payload["file_path"].(string); ok && strings.TrimSpace(p) != "" {
			return "Read"
		}
		return "LSP"
	}
	return permissionToolName(k)
}

func permissionInput(kind string, payload map[string]any) string {
	k := strings.TrimSpace(kind)
	if cmd, ok := processCommand(k, payload); ok {
		return cmd
	}
	switch {
	case strings.EqualFold(safety.CanonicalToolName(k), "Bash"):
		if cmd, ok := payload["command"].(string); ok {
			return strings.TrimSpace(cmd)
		}
	case strings.EqualFold(k, "request_permissions"):
		return "request_permissions"
	case strings.EqualFold(k, "read_file"),
		strings.EqualFold(k, "write_file"),
		strings.EqualFold(k, "edit_file"),
		strings.EqualFold(k, "multi_edit"),
		strings.EqualFold(k, "lsp"):
		if p, ok := payload["file_path"].(string); ok {
			return strings.TrimSpace(p)
		}
	case strings.EqualFold(k, "web_fetch"):
		if u, ok := payload["url"].(string); ok {
			return strings.TrimSpace(u)
		}
	case strings.EqualFold(k, "web_search"):
		if q, ok := payload["query"].(string); ok {
			return strings.TrimSpace(q)
		}
	case strings.EqualFold(k, "browser_act"):
		if u, ok := payload["url"].(string); ok {
			return strings.TrimSpace(u)
		}
	case strings.EqualFold(k, "browser_evaluate"):
		if expr, ok := payload["expression"].(string); ok {
			return strings.TrimSpace(expr)
		}
	}
	b, _ := json.Marshal(payload)
	in := strings.TrimSpace(string(b))
	if in == "" || in == "{}" {
		return k
	}
	return in
}

// evaluateToolPermission decides a tool call, and for a shell command also
// considers the rewritten form of that command.
//
// The shell tool rewrites a command before it runs, and the approval payload
// and any remembered rule are both derived from the rewritten form — a
// "don't ask again for `git add`" approval persists as `git --no-pager add`.
// Evaluating only what the model typed can therefore never match the rule the
// user just granted, and they are asked again on every call.
//
// A rule that matched the command as typed always wins: the rewritten form is
// consulted only when no rule matched at all, so a deny or ask rule written
// against the plain command cannot be sidestepped by the tool. An unmatched
// decision is not enough to stop here even when it permits the call: the
// sandbox defaults ("run it, the sandbox contains it") are Allow without a
// matched rule, and returning one of those hides the remembered rule together
// with the sandbox bypass it carries. The command is then sandboxed anyway, the
// sandbox denies it, and the same rule reappears one escalation later — the
// grant applying only after a failed attempt instead of on the first one.
func (r *Runner) evaluateToolPermission(sessionID, kind string, payload map[string]any) safety.Decision {
	toolName := permissionToolNameFor(kind, payload)
	input := permissionInput(kind, payload)
	if input == "kill" && r.tools != nil {
		// The pid the registry holds, so the rules see the command the shell
		// would have run; an id this runner does not hold stays `kill`.
		if pid := r.tools.ProcessPID(kind, payload); pid > 0 {
			input = "kill " + strconv.Itoa(pid)
		}
	}
	decision := r.EvaluatePermissionForSession(sessionID, toolName, input)
	if decision.Matched != nil {
		return decision
	}
	rewritten := r.rewrittenShellPermissionInput(kind, input)
	if rewritten == "" || rewritten == input {
		return decision
	}
	// Any matched rule is adopted, not just an allow: the rewritten form is the
	// command that actually runs, so a restriction naming it must apply too.
	if alt := r.EvaluatePermissionForSession(sessionID, toolName, rewritten); alt.Matched != nil {
		return alt
	}
	return decision
}

// rewrittenShellPermissionInput returns the command as the shell tool will
// actually run it, or "" when the input is not a shell command or rewriting is
// off. Rewriting is idempotent, so an already-rewritten command is unchanged.
func (r *Runner) rewrittenShellPermissionInput(kind, input string) string {
	if !isShellPermissionKind(kind) || strings.TrimSpace(input) == "" {
		return ""
	}
	result := safety.Rewrite(input)
	if !result.Applied {
		return ""
	}
	return strings.TrimSpace(result.Command)
}

// isShellPermissionKind reports the kinds whose calls are evaluated as shell
// commands: the shell tool, and the process tool's start and kill (the only
// process actions that reach an evaluation).
func isShellPermissionKind(kind string) bool {
	kind = strings.TrimSpace(kind)
	return strings.EqualFold(safety.CanonicalToolName(kind), "Bash") || strings.EqualFold(kind, "process")
}

// payloadForcesToolApproval reports whether a payload asks for an approval the
// permission rules may not settle: the tool has already decided this call needs
// a person, so an allow rule cannot answer it either.
func payloadForcesToolApproval(payload map[string]any) bool {
	return payloadBool(payload, "force_tool_approval")
}

func payloadBool(payload map[string]any, keys ...string) bool {
	for _, key := range keys {
		switch v := payload[key].(type) {
		case bool:
			if v {
				return true
			}
		case string:
			if strings.EqualFold(strings.TrimSpace(v), "true") {
				return true
			}
		}
	}
	return false
}

// permRuntimeGet returns r's permission runtime, creating it if this is the
// first call on a Runner value built without one (e.g. a test that
// constructs &Runner{...} by hand rather than through the factory). The nil
// check inside Do (rather than unconditionally assigning) lets a Runner
// built with permRuntime already set via struct literal — several
// pkg/run tests do this — keep that value instead of having the first
// permRuntimeGet call silently replace it.
func (r *Runner) permRuntimeGet() *safety.Runtime {
	r.permRuntimeOnce.Do(func() {
		if r.permRuntime == nil {
			r.permRuntime = safety.NewRuntime()
		}
	})
	return r.permRuntime
}

func (r *Runner) permPaths() safety.Paths {
	return safety.Paths{
		Home: r.Home, WorkspaceRoot: r.workspaceRoot(), ProjectRoot: r.ProjectRoot,
		// A batch conversation runs on its project's own rules with no trust
		// record: a batch project is trusted by its type (owner 2026-11-25).
		ProjectTrusted: r.ProjectType() == state.ProjectTypeBatch,
	}
}

// fullAccessEnabled reports whether this conversation runs with full access:
// the environment flag forced it, or the preset in force for the session is
// full access.
//
// Full access is the YOLO posture (plan 203) — never ask, only an explicit
// deny rule refuses — so this one answer feeds both the decision overrides and
// the approval hook. Reading the environment alone was enough while YOLO was
// the only way to get that posture; now a picked preset gets exactly the same
// treatment.
func (r *Runner) fullAccessEnabled(sessionID string) bool {
	if r == nil {
		return false
	}
	if safety.RuntimeYOLOEnabled() {
		return true
	}
	cfg := safety.ConfigForSnapshot(r.Config(), r.PermissionSnapshotForSession(sessionID))
	return cfg != nil && cfg.DangerFullAccessEnabled()
}

// fullAccessToolFilterLLM drops request_permissions from a request while the
// conversation's policy never asks: full access — the posture --yolo pins, a
// full-access preset picked for the conversation, or a machine without a
// sandbox — allows every call the tool exists to request, so the tool can only
// come back granted with nothing to ask.
//
// It sits with the tool-table shaping below the summary chain, so a compaction
// writes its summary request with the same table the conversation's own
// requests carry. The answer comes from the conversation the call belongs to
// (tool.ConversationSessionIDFromContext, falling back to the transcript's own
// session), never from the worker session a subagent runs on: a subagent asks
// its permissions under its parent's policy, so the main agent and every
// subagent are offered the same table.
type fullAccessToolFilterLLM struct {
	inner      llm.LLM
	fullAccess func(ctx context.Context) bool
}

func wrapFullAccessToolFilterLLM(inner llm.LLM, fullAccess func(ctx context.Context) bool) llm.LLM {
	if inner == nil {
		return nil
	}
	return &fullAccessToolFilterLLM{inner: inner, fullAccess: fullAccess}
}

func (w *fullAccessToolFilterLLM) Execute(ctx context.Context, msgs []llm.Message, tools []*llm.Tool) (*llm.Result, error) {
	if w.fullAccess != nil && w.fullAccess(ctx) {
		tools = withoutTool(tools, "request_permissions")
	}
	return w.inner.Execute(ctx, msgs, tools)
}

func (r *Runner) PermissionSnapshot() safety.Snapshot {
	return r.PermissionSnapshotForSession("")
}

func (r *Runner) PermissionSnapshotForSession(sessionID string) safety.Snapshot {
	if r == nil {
		return safety.Snapshot{
			Mode:  safety.ModeOnRequest,
			Rules: map[safety.PermissionSource]map[safety.PermissionBehavior][]safety.PermissionRuleValue{},
		}
	}
	return r.permRuntimeGet().SnapshotForSession(sessionID, r.Config())
}

func (r *Runner) EvaluatePermission(toolName, input string) safety.Decision {
	return r.EvaluatePermissionForSession("", toolName, input)
}

func (r *Runner) EvaluatePermissionForSession(sessionID, toolName, input string) safety.Decision {
	if r == nil {
		return safety.Decision{Behavior: safety.BehaviorAsk, Mode: safety.ModeOnRequest, Reason: "nil_runner"}
	}
	return r.permRuntimeGet().Evaluate(sessionID, toolName, input, r.Config(), r.fullAccessEnabled(sessionID))
}

func (r *Runner) ExplainPermission(toolName, input string) safety.ExplainResult {
	return r.ExplainPermissionForSession("", toolName, input)
}

func (r *Runner) ExplainPermissionForSession(sessionID, toolName, input string) safety.ExplainResult {
	if r == nil {
		return safety.ExplainResult{
			Decision: safety.Decision{
				Behavior: safety.BehaviorAsk,
				Mode:     safety.ModeOnRequest,
				Reason:   "nil_runner",
			},
		}
	}
	return r.permRuntimeGet().Explain(sessionID, toolName, input, r.Config(), r.fullAccessEnabled(sessionID))
}

// ResetRuntimePermissionGrants drops approvals scoped to the running agent so
// they cannot follow the runner into a different primary agent's workspace.
// Persisted settings rules survive and are reloaded by the next Load.
func (r *Runner) ResetRuntimePermissionGrants() {
	if r == nil {
		return
	}
	r.permRuntimeGet().ResetGrants(r.Config())
	// A reset is a fresh permission runtime: the next turn re-applies the
	// session's stored preset row rather than believing it already did.
	r.sessionPerm.Range(func(key, _ any) bool {
		r.sessionPerm.Delete(key)
		return true
	})
}

// SessionPresetState is one conversation's approval-preset answer, the one
// reading both surfaces show: which preset is in force ("" when none — the
// configuration default), which preset actually executes, and who set the
// stored row (picker | yolo | observed; backend and logs only, never a surface
// label). Nothing narrows a stored preset any more (plan 203), so Effective
// equals Current outside the batch posture.
type SessionPresetState struct {
	Current   string
	Effective string
	Source    string
}

// PresetBatch names the approval posture a batch task runs under: no approvals
// at all. It is not one of the two pickable presets and cannot be picked — a
// batch project's conversations are fixed to it (plans/150) — so a surface
// only reads it. The name says nothing about a sandbox: a machine that has none
// runs a batch task the same way it runs everything else, in full access (plan
// 215 §3.5).
const PresetBatch = "batch"

// sessionPresetSourceNoSandbox marks a preset the machine decided rather than a
// person: there is no sandbox here, so every conversation runs with full
// access. Backend and logs only — never a surface label, and never a stored row.
const sessionPresetSourceNoSandbox = "no_sandbox"

// SessionPresetFor names the preset one conversation runs under. The live
// in-process preset wins (the store is the truth of what executes this
// instant); the persisted row — including a lazily inferred YOLO row — is
// what a cold session or the other surface would resume under; the
// configuration default is the answer when neither exists.
func (r *Runner) SessionPresetFor(ctx context.Context, sessionID string) SessionPresetState {
	if r == nil {
		return SessionPresetState{}
	}
	// A batch task is never asked anything and cannot be given anything: its
	// posture follows from the project type, not from a stored row, so a row a
	// picker wrote earlier cannot describe it. Answering first is what keeps a
	// surface from showing a preset that does not apply.
	if r.ProjectType() == state.ProjectTypeBatch {
		return SessionPresetState{Current: PresetBatch, Effective: PresetBatch, Source: "project_type"}
	}
	// A machine with no usable sandbox has nothing to ask about and nothing to
	// contain: every conversation runs in full access, whatever row the state
	// database holds — the row belongs to the user, and another machine sharing
	// that database may well have a sandbox (owner 2026-10-31, plan 215 §3.3).
	if !safety.SandboxAvailable() {
		return SessionPresetState{Current: safety.PresetFullAccess, Effective: safety.PresetFullAccess, Source: sessionPresetSourceNoSandbox}
	}
	if safety.RuntimeYOLOEnabled() {
		return SessionPresetState{Current: safety.PresetFullAccess, Effective: safety.PresetFullAccess, Source: state.SessionPresetSourceYolo}
	}
	sid := strings.TrimSpace(sessionID)
	// The stored row outranks the in-process state: every write path persists
	// first (picker) or is the row itself (yolo, observed), so the row is what
	// the picker must show and what the next process restores. The in-memory
	// preset answers only when no row exists — a write that
	// failed to persist still leaves the user's just-made choice visible.
	if r.Deps != nil && r.Deps.SessionStore != nil && sid != "" && ctx != nil {
		presetID, source, _, stored, err := r.Deps.SessionStore.SessionPermissionPreset(ctx, sid)
		if err == nil && stored {
			return r.presetStateFromRow(presetID, source)
		}
		// No row: a session that ran under --yolo before presets were
		// persisted is recognised from its own tool results and recorded
		// once, so every later read (either surface, any process) answers
		// full-access without re-inferring.
		if err == nil {
			if saw, serr := r.Deps.SessionStore.SessionLastToolResultBypassedApprovals(ctx, sid); serr == nil && saw {
				r.persistSessionPreset(ctx, sid, safety.PresetFullAccess, state.SessionPresetSourceObserved)
				return r.presetStateFromRow(safety.PresetFullAccess, state.SessionPresetSourceObserved)
			}
		}
	}
	if preset, ok := r.matchLivePreset(sid); ok {
		return SessionPresetState{Current: preset.ID, Effective: preset.ID, Source: state.SessionPresetSourcePicker}
	}
	// Nothing chosen for this conversation: the configured default is the
	// answer, and it is the preset the setting names rather than a guess
	// matched from a mode and a sandbox mode that used to be set apart.
	if r.Config() != nil {
		if preset, ok := safety.ApprovalPresetByID(string(r.Config().ApprovalPreset.Effective())); ok {
			return SessionPresetState{Current: preset.ID, Effective: preset.ID}
		}
	}
	return SessionPresetState{}
}

// presetStateFromRow is the stored row as an answer. Current and Effective are
// the same value: the project's trust decision no longer narrows a stored
// preset (plan 203) — full access is the YOLO posture and runs wherever it was
// picked, and the default preset's narrowing is a sandbox decision the sandbox
// makes, not a different preset.
func (r *Runner) presetStateFromRow(presetID, source string) SessionPresetState {
	return SessionPresetState{Current: presetID, Effective: presetID, Source: source}
}

// matchLivePreset reports the preset the in-process permission store is
// running this session under right now. The sandbox mode the store holds for
// the session is the whole answer, because the preset is what derives it.
func (r *Runner) matchLivePreset(sessionID string) (safety.ApprovalPreset, bool) {
	snap := r.PermissionSnapshotForSession(sessionID)
	cfg := safety.ConfigForSnapshot(r.Config(), snap)
	if cfg == nil {
		return safety.ApprovalPreset{}, false
	}
	return safety.ApprovalPresetForSandboxMode(cfg.SandboxMode)
}

// persistSessionPreset stores the row, idempotently: a write failure (or a
// no-op store) is logged and never blocks a turn — the preset still applies
// in-process for this run either way.
func (r *Runner) persistSessionPreset(ctx context.Context, sessionID, presetID, source string) {
	if r == nil || r.Deps == nil || r.Deps.SessionStore == nil {
		return
	}
	if _, err := r.Deps.SessionStore.SaveSessionPermissionPreset(ctx, sessionID, presetID, source); err != nil {
		slog.WarnContext(ctx, "persist session approval preset", "session_id", sessionID, "err", err)
	}
}

// injectSessionPermission is the run-entry half of persisted presets: it
// makes the stored row true in this process before the turn's work starts.
// Both surfaces reach it through RunContent, so the TUI, the gateway and a
// resumed session all restore the same row. It never fails a turn — a read
// or write error logs and leaves the configuration default in charge.
//
// YOLO is recorded (source "yolo") but not applied from a row: the
// environment flag already outranks everything, in this process and any
// other. The row is what makes the effect survive into processes started
// without the flag.
func (r *Runner) injectSessionPermission(ctx context.Context) context.Context {
	if r == nil || r.Deps == nil || r.Deps.SessionStore == nil || ctx == nil {
		return ctx
	}
	// The permission session is the conversation that owns the turn, not the
	// worker session a subagent runs on (D5): subagent runs never reach here
	// anyway — this is the main-turn entry — but the id read is the rule.
	sid := strings.TrimSpace(tool.ConversationSessionIDFromContext(ctx))
	if sid == "" {
		return ctx
	}
	// No usable sandbox on this machine: the conversation runs in full access,
	// applied here so every decision downstream — the engine overrides, the
	// shell tool's plan-mode gate, the sandbox decision itself — reads one
	// configuration, exactly as if the user had picked full access. Deliberately
	// before the stored row is read and with nothing written back: the row is
	// the user's choice and another machine sharing this state database may
	// have a sandbox (owner 2026-10-31, plan 215 §3.3).
	if !safety.SandboxAvailable() {
		r.applySandboxlessFullAccess(sid)
		return ctx
	}
	if safety.RuntimeYOLOEnabled() {
		r.recordYoloPreset(ctx, sid)
		return ctx
	}
	presetID, source, updatedAt, stored, err := r.Deps.SessionStore.SessionPermissionPreset(ctx, sid)
	if err != nil || !stored {
		if err == nil {
			// Lazy inference for sessions that predate the table: the
			// newest tool result carries the YOLO bypass marker.
			if saw, serr := r.Deps.SessionStore.SessionLastToolResultBypassedApprovals(ctx, sid); serr == nil && saw {
				presetID, source = safety.PresetFullAccess, state.SessionPresetSourceObserved
				r.persistSessionPreset(ctx, sid, presetID, source)
			}
		}
		if source == "" {
			return ctx
		}
		updatedAt = 0
	}
	// One application per stored row: a turn that finds the row it (or
	// another process) already applied skips the filesystem-policy refresh.
	// Swap returns the previous stamp and records this one atomically.
	if prev, applied := r.sessionPerm.Swap(sid, updatedAt); applied {
		if prevStamp, _ := prev.(int64); prevStamp == updatedAt {
			return ctx
		}
	}
	preset, ok := safety.ApprovalPresetByID(presetID)
	if !ok {
		return ctx
	}
	// The pair is derived for this process's launch project, so a stored
	// default preset stays narrowed exactly as the configuration's own preset
	// is: an undecided project keeps its commands read-only.
	for _, update := range preset.SessionUpdatesForLaunch(sid, r.Config(), r.LaunchProject) {
		r.ApplyPermissionUpdate(update)
	}
	return ctx
}

// sandboxlessPresetStamp is the applied-preset stamp for the full access a
// machine without a sandbox forces. It is negative because stored rows stamp
// their own updated_at, which is never negative, so the two can never be
// mistaken for each other.
const sandboxlessPresetStamp int64 = -1

// applySandboxlessFullAccess makes full access true for one conversation in
// this process: the same permission update a picked full-access preset
// applies, without the row that choice would write. One application per
// session, tracked in the same map the stored rows are, so a turn does not
// re-derive the filesystem policy it already has.
func (r *Runner) applySandboxlessFullAccess(sid string) {
	if prev, applied := r.sessionPerm.Swap(sid, sandboxlessPresetStamp); applied {
		if prevStamp, _ := prev.(int64); prevStamp == sandboxlessPresetStamp {
			return
		}
	}
	preset, ok := safety.ApprovalPresetByID(safety.PresetFullAccess)
	if !ok {
		return
	}
	for _, update := range preset.SessionUpdatesForLaunch(sid, r.Config(), r.LaunchProject) {
		r.ApplyPermissionUpdate(update)
	}
}

// recordYoloPreset writes the full-access row a --yolo process runs under,
// once per stored state: a row already saying full-access (whatever its
// source) is left alone, so a deliberate picker choice is not relabelled.
func (r *Runner) recordYoloPreset(ctx context.Context, sid string) {
	presetID, _, _, stored, err := r.Deps.SessionStore.SessionPermissionPreset(ctx, sid)
	if err != nil {
		return
	}
	if stored && presetID == safety.PresetFullAccess {
		return
	}
	r.persistSessionPreset(ctx, sid, safety.PresetFullAccess, state.SessionPresetSourceYolo)
}

func (r *Runner) ApplyPermissionUpdate(update safety.PermissionUpdate) {
	if r == nil {
		return
	}
	r.permRuntimeGet().ApplyUpdate(update, r.Config(), r.permPaths())
	r.RefreshFilesystemPolicy()
}

// RefreshSandboxAvailability re-derives whether a sandbox will contain shell
// commands, for callers that changed the in-memory config's sandbox mode
// without going through Load. Without it the store keeps answering from the
// mode that was live when it was last loaded, and the engine decides whether an
// unmatched command may run unattended on a stale premise.
func (r *Runner) RefreshSandboxAvailability() {
	if r == nil {
		return
	}
	r.permRuntimeGet().RefreshSandboxAvailability(r.Config())
}

// RefreshFilesystemPolicy re-resolves active filesystem capabilities and
// restrictions for in-process tools. No-op until tools exist.
func (r *Runner) RefreshFilesystemPolicy() {
	if r == nil {
		return
	}
	r.mu.load.RLock()
	st := r.tools
	home := r.Home
	cwd := r.ProjectRoot
	cfg := r.Config()
	r.mu.load.RUnlock()
	if st == nil || cfg == nil {
		return
	}
	tool.ApplyFilesystemPolicy(st, home, cwd, cfg, r.PermissionSnapshot())
}
