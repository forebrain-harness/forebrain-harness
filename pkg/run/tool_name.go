package run

import (
	"strings"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
)

// canonicalToolCallName is the name a tool call is executed, recorded and
// drawn under. It is the model's own name when the tool table holds it. A
// model that learned another harness's names calls the shell "bash" and the
// file reader "Read", so a name the table does not hold resolves to the one
// tool the table holds under the same canonical name — the equivalence the
// permission rules already match by (safety.CanonicalToolName). The name is
// settled where the call enters the engine, before anything reads it: the
// permission path, the concurrency partition and the card all see the tool
// that runs, so a call under another name is gated exactly like a direct one.
//
// A name that names no tool, two tools (two registered names under one
// canonical name), or a tool this agent was not given stays what the model
// wrote and fails as itself (owner 2026-12-13).
func canonicalToolCallName(toolMap map[string]*llm.Tool, name string) string {
	name = strings.TrimSpace(name)
	if name == "" || toolMap[name] != nil {
		return name
	}
	canonical := safety.CanonicalToolName(name)
	match := ""
	for _, t := range toolMap {
		if t == nil || safety.CanonicalToolName(t.Name()) != canonical {
			continue
		}
		if match != "" {
			return name
		}
		match = t.Name()
	}
	if match == "" {
		return name
	}
	return match
}

// canonicalToolCall returns the call under the name it is executed.
func canonicalToolCall(toolMap map[string]*llm.Tool, call llm.ToolCall) llm.ToolCall {
	call.Function.Name = canonicalToolCallName(toolMap, call.Function.Name)
	return call
}

// canonicalToolCalls renames the calls of a finished response, in place, to
// the names they are executed and recorded under.
func canonicalToolCalls(toolMap map[string]*llm.Tool, calls []llm.ToolCall) {
	for i := range calls {
		calls[i].Function.Name = canonicalToolCallName(toolMap, calls[i].Function.Name)
	}
}
