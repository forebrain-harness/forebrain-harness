package memory

import (
	"context"
	"strings"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
)

// TurnMemoryReads returns the memory paths one turn's tool calls showed the
// model, by the collector's own rules (recordOfToolCall): a memories_read
// result, a memories_search match window, a read_file inside a memory root, or
// a shell grep whose shown hits land in one. memories_list shows paths rather
// than content and is not a read. Paths are the normalized model-visible
// paths, deduped in first-seen order.
//
// The derivation is the collector's, not a second copy of it: the same seeds
// the recall view records as looked-up entries are the ones reported here, so
// a turn this says read MEMORY.md is exactly a turn the view shows MEMORY.md as
// recalled. The request path may call this once per request; it reaches the
// store at most once (recordFileRead and recordShellGrep resolve a relative
// path through the session's own working directory, cached in cwds and
// swallowed on error). It reads no message rows, calls nothing else on the
// store and writes nothing.
func (c *RecallCollector) TurnMemoryReads(ctx context.Context, sessionID, projectKey string, msgs []llm.Message) []string {
	if c == nil || len(msgs) == 0 {
		return nil
	}
	results := make(map[string]string)
	for _, m := range msgs {
		if m.Role != llm.RoleTool || strings.TrimSpace(m.ToolCallID) == "" {
			continue
		}
		if text := llm.TextContent(m.Parts...); text != "" {
			results[m.ToolCallID] = text
		}
	}
	node := sessionNode{id: strings.TrimSpace(sessionID), role: RecallRoleMain}
	cwds := make(map[string]*sessionDir)
	seen := make(map[string]bool)
	var paths []string
	for _, m := range msgs {
		if m.Role != llm.RoleAssistant {
			continue
		}
		for _, call := range m.ToolCalls {
			for _, seed := range c.recordOfToolCall(ctx, node, projectKey, RecallAgentMain, call, results[call.ID], 0, cwds) {
				if seed.entry.Path == "" || seen[seed.entry.Path] {
					continue
				}
				seen[seed.entry.Path] = true
				paths = append(paths, seed.entry.Path)
			}
		}
	}
	return paths
}
