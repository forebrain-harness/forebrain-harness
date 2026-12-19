package mcp

import (
	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
)

// RuntimeView is what a surface knows about the MCP servers it actually
// started: one record per configured server, in configuration order.
//
// It exists because the configured list and the runtime list answer different
// questions. "Configured but not connected" is not a state of the
// configuration — it is what a startup in flight, a failure and a skip look
// like — and a count that could only say "connected or not" presented all three
// as the same absence.
type RuntimeView struct {
	// Servers is the effective list in configuration order.
	Servers []ServerRecord
	// Generation names the startup these records belong to, empty when the
	// surface has no generation to name.
	Generation string
	// Pending reports whether that startup is still running.
	Pending bool
}

// InventorySource carries what BuildMCPInventory reads. Servers is the
// session's frozen effective list; Disabled holds the entries the disable
// store kept out of it when the session was assembled, shown so the operator
// can see — and reverse — the choice.
type InventorySource struct {
	Servers  []appcfg.MCPServerConfig
	Disabled []appcfg.MCPServerConfig
	// DisabledNext reports whether a new session would leave a server out; nil
	// means nothing is marked. A server switched off in the configuration is
	// not reported here: its own entry says so (see MCPServerEntry.
	// DisabledByConfig), which every caller reads without being asked.
	DisabledNext func(appcfg.MCPServerConfig) bool
	// DisableStoreError is the store's read error, shown verbatim.
	DisableStoreError string
	Runtime           *RuntimeView
	Scope             ProjectMCPScopeSummary
	Tools             []*llm.Tool
	// ResourceServers names the servers with a live connection that declared
	// resources.
	ResourceServers map[string]bool
	ProjectSource   string
	GlobalSource    string
	LogsDir         string
}

// ProjectMCPSource names the project MCP file a session's project entries come
// from; empty when the session has no project.
func ProjectMCPSource(projectRoot string) string {
	if paths := ProjectMCPPaths(projectRoot); len(paths) > 0 {
		return paths[0]
	}
	return ""
}

// GlobalMCPSource names the config file the global MCP entries were read
// from: the first file the loaded configuration came from.
func GlobalMCPSource(cfg *appcfg.Root) string {
	if cfg == nil || len(cfg.SourceFiles) == 0 {
		return ""
	}
	return cfg.SourceFiles[0]
}
