package config

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/agent"
	"go.yaml.in/yaml/v3"
)

// TestMCPServerStartupPolicyRoundTrips pins the two startup-policy fields as
// configuration: they survive YAML and JSON, they are omitted when unset so an
// existing file stays byte-identical, and they are independent of each other.
func TestMCPServerStartupPolicyRoundTrips(t *testing.T) {
	raw := `
name: docs
command: /bin/docs
startup_timeout: 12.5
required: true
`
	var servers []MCPServerConfig
	if err := yaml.Unmarshal([]byte("- "+strings.ReplaceAll(strings.TrimSpace(raw), "\n", "\n  ")), &servers); err != nil {
		t.Fatalf("yaml: %v", err)
	}
	if len(servers) != 1 {
		t.Fatalf("servers = %d, want 1", len(servers))
	}
	got := servers[0]
	if got.StartupTimeout != 12.5 {
		t.Fatalf("startup_timeout = %v, want 12.5", got.StartupTimeout)
	}
	if !got.Required {
		t.Fatal("required = false, want true")
	}
	out, err := yaml.Marshal(got)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var back MCPServerConfig
	if err := yaml.Unmarshal(out, &back); err != nil {
		t.Fatalf("re-unmarshal: %v", err)
	}
	if back.StartupTimeout != got.StartupTimeout || back.Required != got.Required || back.Name != got.Name || back.Command != got.Command {
		t.Fatalf("yaml round trip changed the entry:\n got=%+v\nwant=%+v", back, got)
	}
	jsonBody, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("json marshal: %v", err)
	}
	var fromJSON MCPServerConfig
	if err := json.Unmarshal(jsonBody, &fromJSON); err != nil {
		t.Fatalf("json unmarshal: %v", err)
	}
	if fromJSON.StartupTimeout != 12.5 || !fromJSON.Required {
		t.Fatalf("json round trip lost the policy: %+v", fromJSON)
	}

	// An entry that does not set them must not grow keys in a file the operator
	// wrote by hand: the defaults live in the resolver, not in the serialization.
	plain, err := yaml.Marshal(MCPServerConfig{Name: "plain", Command: "/bin/x"})
	if err != nil {
		t.Fatalf("marshal plain: %v", err)
	}
	if strings.Contains(string(plain), "startup_timeout") || strings.Contains(string(plain), "required") {
		t.Fatalf("unset startup policy must be omitted:\n%s", plain)
	}
	plainJSON, err := json.Marshal(MCPServerConfig{Name: "plain", Command: "/bin/x"})
	if err != nil {
		t.Fatalf("json marshal plain: %v", err)
	}
	if strings.Contains(string(plainJSON), "startup_timeout") || strings.Contains(string(plainJSON), "required") {
		t.Fatalf("unset startup policy must be omitted from json:\n%s", plainJSON)
	}
}

// TestValidateMCPServersRejectsUnusableStartupTimeout pins that a value the
// runtime cannot honor is an error at load, named with the source and the index
// of the entry that carries it — a silent substitution would hide a typo behind
// a bound the operator never chose.
func TestValidateMCPServersRejectsUnusableStartupTimeout(t *testing.T) {
	cases := []struct {
		name    string
		seconds float64
		want    string
	}{
		{name: "negative", seconds: -1, want: "must not be negative"},
		{name: "NaN", seconds: math.NaN(), want: "must be a number of seconds"},
		{name: "positive infinity", seconds: math.Inf(1), want: "must be a finite number of seconds"},
		{name: "negative infinity", seconds: math.Inf(-1), want: "must be a finite number of seconds"},
		{name: "overflows a duration", seconds: MaxMCPTimeoutSeconds + 1, want: "must not exceed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateMCPServers("agents.defaults.mcp_servers", []MCPServerConfig{
				{Name: "ok", Command: "/bin/x"},
				{Name: "bad", Command: "/bin/y", StartupTimeout: tc.seconds},
			})
			if err == nil {
				t.Fatal("unusable startup_timeout was accepted")
			}
			msg := err.Error()
			if !strings.HasPrefix(msg, "agents.defaults.mcp_servers[1].startup_timeout") {
				t.Fatalf("error must name the source, index and field: %q", msg)
			}
			if !strings.Contains(msg, tc.want) {
				t.Fatalf("error %q does not say %q", msg, tc.want)
			}
		})
	}
}

// TestValidateMCPServersAcceptsTheStartupPolicyRange pins what is accepted, so
// the rejections above are the boundary and not a blanket refusal: zero means
// "use the default", and the largest representable duration itself is allowed.
func TestValidateMCPServersAcceptsTheStartupPolicyRange(t *testing.T) {
	for _, seconds := range []float64{0, 0.001, 30, MaxMCPTimeoutSeconds} {
		if err := ValidateMCPServers("agents.defaults.mcp_servers", []MCPServerConfig{
			{Name: "srv", Command: "/bin/x", StartupTimeout: seconds},
		}); err != nil {
			t.Fatalf("startup_timeout=%v rejected: %v", seconds, err)
		}
	}
}

func TestValidateMCPTimeoutRejectsNaN(t *testing.T) {
	// Spelled out separately because NaN is the case that a naive comparison
	// chain lets through: NaN fails every ordering test, so a validator written
	// as `seconds < 0 || seconds > max` accepts it.
	if err := ValidateMCPTimeout(math.NaN()); err == nil {
		t.Fatal("NaN was accepted")
	}
}

// marshalRootForTest renders a loaded root the way Save would, so a test can
// read what would reach the file.
func marshalRootForTest(t *testing.T, root Root) (string, error) {
	t.Helper()
	b, err := yaml.Marshal(root)
	return string(b), err
}

// writeConfigFile writes one forebrain.yaml and returns its path.
func writeConfigFile(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "forebrain.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// The entry this suite is about: the real-world streamable-http server whose
// fields the configuration has to be able to express, written the way forebrain
// spells them (seconds, no aliases).
const smartDocConfig = `
agents:
  defaults:
    mcp_servers:
      - name: smart-doc
        url: http://192.168.73.51:8112/mcp
        transport: streamable-http
        headers:
          Authorization: Bearer ${SMART_DOC_TOKEN}
        startup_timeout: 10
        request_timeout: 30
        enabled: true
`

// TestMCPEntryFieldsLoadWithForebrainSpelling pins the alignment between the
// real-world entry and forebrain's own field names and units: url, transport,
// headers, the connect bound (startup_timeout, seconds) and the per-call bound
// (request_timeout, seconds) all land on the entry.
func TestMCPEntryFieldsLoadWithForebrainSpelling(t *testing.T) {
	root, err := loadPersistedDocumentForTest(writeConfigFile(t, smartDocConfig))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	servers := root.Agents.Defaults.MCPServers
	if len(servers) != 1 {
		t.Fatalf("servers = %+v", servers)
	}
	srv := servers[0]
	if srv.Name != "smart-doc" || srv.URL != "http://192.168.73.51:8112/mcp" || srv.Transport != "streamable-http" {
		t.Fatalf("identity fields = %+v", srv)
	}
	if got := srv.Headers["Authorization"]; got != "Bearer ${SMART_DOC_TOKEN}" {
		t.Fatalf("headers = %+v", srv.Headers)
	}
	if srv.StartupTimeout != 10 {
		t.Fatalf("startup_timeout = %v, want 10 seconds", srv.StartupTimeout)
	}
	if srv.RequestTimeout != 30 {
		t.Fatalf("request_timeout = %v, want 30 seconds", srv.RequestTimeout)
	}
	if !ServerEnabled(srv) {
		t.Fatalf("enabled: true must read as enabled: %+v", srv.Enabled)
	}
}

// TestMCPForeignTimeoutSpellingsAreIgnored holds the "no aliases" decision: the
// spellings other clients use for the same two bounds are not part of
// forebrain's configuration. They are dropped the way every unknown key is
// (decoding is deliberately not strict), they do not fail the load, and they do
// not disturb the fields forebrain does read.
func TestMCPForeignTimeoutSpellingsAreIgnored(t *testing.T) {
	root, err := loadDocumentForTest(writeConfigFile(t, `
agents:
  defaults:
    mcp_servers:
      - name: smart-doc
        url: http://192.168.73.51:8112/mcp
        transport: streamable-http
        connectionTimeoutMs: 10000
        connect_timeout: 10000
        connectTimeout: 10000
        requestTimeoutMs: 30000
        startup_timeout: 10
        request_timeout: 30
`))
	if err != nil {
		t.Fatalf("foreign spellings must not fail the load: %v", err)
	}
	srv := root.Agents.Defaults.MCPServers[0]
	if srv.StartupTimeout != 10 || srv.RequestTimeout != 30 {
		t.Fatalf("forebrain's own fields must be the ones that land: %+v", srv)
	}
	out, err := marshalRootForTest(t, root)
	if err != nil {
		t.Fatal(err)
	}
	for _, foreign := range []string{"connectionTimeoutMs", "connect_timeout", "connectTimeout", "requestTimeoutMs"} {
		if strings.Contains(out, foreign) {
			t.Fatalf("%s must not be written back: %s", foreign, out)
		}
	}
}

// TestMCPTimeoutAndEnabledValidation pins the three rules the new fields carry:
// both timeouts are real seconds values, and a server cannot be switched off and
// required at the same time.
func TestMCPTimeoutAndEnabledValidation(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{
			name: "negative request timeout",
			body: "        request_timeout: -1\n",
			want: "request_timeout must not be negative",
		},
		{
			name: "request timeout that overflows a duration",
			body: "        request_timeout: 1e10\n",
			want: "request_timeout must not exceed",
		},
		{
			name: "switched off and required",
			body: "        enabled: false\n        required: true\n",
			want: "required is true while enabled is false",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := loadDocumentForTest(writeConfigFile(t, "agents:\n  defaults:\n    mcp_servers:\n      - name: x\n        command: /bin/x\n"+tc.body))
			if err == nil {
				t.Fatalf("want a load error containing %q", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
		})
	}
}

// TestMCPConfigRoundTripKeepsTheNewFields pins that a read-modify-write of the
// configuration does not quietly drop what the new fields say: an entry the user
// switched off stays switched off in the file.
func TestMCPConfigRoundTripKeepsTheNewFields(t *testing.T) {
	root, err := loadDocumentForTest(writeConfigFile(t, `
agents:
  defaults:
    mcp_servers:
      - name: paused
        transport: stdio
        command: /bin/paused
        enabled: false
      - name: tuned
        transport: stdio
        command: /bin/tuned
        request_timeout: 30
`))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	path := filepath.Join(t.TempDir(), "forebrain.yaml")
	if err := Save(path, root); err != nil {
		t.Fatalf("save: %v", err)
	}
	out, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(out)
	if !strings.Contains(text, "enabled: false") {
		t.Fatalf("enabled: false must survive a save:\n%s", text)
	}
	if !strings.Contains(text, "request_timeout: 30") {
		t.Fatalf("request_timeout must survive a save:\n%s", text)
	}
	again, err := loadDocumentForTest(path)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	servers := again.Agents.Defaults.MCPServers
	if len(servers) != 2 {
		t.Fatalf("servers = %+v", servers)
	}
	if ServerEnabled(servers[0]) {
		t.Fatalf("paused must still be switched off: %+v", servers[0])
	}
	if servers[1].RequestTimeout != 30 {
		t.Fatalf("request_timeout = %v", servers[1].RequestTimeout)
	}
}

// TestAgentDefinitionMCPServers pins the second layer of the configuration: a
// primary agent owns a list of its own, and that list gets the same
// normalization and validation the shared one does — with the error naming the
// section a reader has to fix.
func TestAgentDefinitionMCPServers(t *testing.T) {
	root, err := loadPersistedDocumentForTest(writeConfigFile(t, `
agents:
  definitions:
    alice:
      primary: true
      mcp_servers:
        - name: codegraph
          transport: stdio
          command: /bin/alice-cg
          default_tools_approval_mode: PROMPT
`))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	own := root.Agents.MCPServersFor("alice")
	if len(own) != 1 || own[0].Name != "codegraph" || own[0].Command != "/bin/alice-cg" {
		t.Fatalf("alice's own servers = %+v", own)
	}
	if own[0].DefaultToolsApprovalMode != MCPToolApprovalPrompt {
		t.Fatalf("approval mode must be normalized, got %q", own[0].DefaultToolsApprovalMode)
	}
	if got := root.Agents.MCPServersFor("ALICE"); len(got) != 1 {
		t.Fatalf("the lookup is case-insensitive: %+v", got)
	}
	for _, id := range []string{"bob", "", "main"} {
		if got := root.Agents.MCPServersFor(id); got != nil {
			t.Fatalf("an agent without a list of its own owns nothing, %q got %+v", id, got)
		}
	}

	_, err = loadPersistedDocumentForTest(writeConfigFile(t, `
agents:
  definitions:
    alice:
      primary: true
      mcp_servers:
        - name: codegraph
          command: /bin/x
          default_tools_approval_mode: sometimes
`))
	if err == nil {
		t.Fatal("an agent's own list must be validated too")
	}
	if !strings.Contains(err.Error(), "agents.definitions.alice.mcp_servers") {
		t.Fatalf("error must name the section to fix: %v", err)
	}
}

// TestAgentDefinitionMCPServersDoNotSerializeOnEveryAgent pins where the list
// lives: on the definition that needs it, and nowhere else.
func TestAgentDefinitionMCPServersDoNotSerializeOnEveryAgent(t *testing.T) {
	root, err := loadPersistedDocumentForTest(writeConfigFile(t, `
agents:
  definitions:
    alice:
      primary: true
      mcp_servers:
        - name: codegraph
          command: /bin/alice-cg
`))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	out, err := marshalRootForTest(t, root)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "mcp_servers") {
		t.Fatalf("the agent's own list must be persisted:\n%s", out)
	}
	if n := strings.Count(out, "mcp_servers"); n != 1 {
		t.Fatalf("only the agent that has a list writes one, got %d:\n%s", n, out)
	}
}

// A primary agent's subagent configuration is configuration: its own switch,
// an override of a public built-in and a custom subagent all load, and each
// field the subagent page edits reads back unchanged.
func TestLoadReadsPrimaryAgentSubagents(t *testing.T) {
	root, err := loadPersistedDocumentForTest(writeConfigFile(t, `
agents:
  defaults:
    enable_subagent: true
  definitions:
    main:
      primary: true
      enable_subagent: false
      subagents:
        - name: explore
          model: deepseek/deepseek-v4-flash
          reasoning_effort: low
          system_prompt: Search only the files the task names.
          enabled: true
        - name: repo-scout
          description: Finds the files a task touches
          system_prompt: You are repo-scout.
          tools: pick
          allowed_tools: [read_file, code_search]
          continuable: false
`))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	def := root.Agents.Definitions["main"]
	if def.EnableSubagent == nil || *def.EnableSubagent {
		t.Fatalf("enable_subagent = %v, want false", def.EnableSubagent)
	}
	if len(def.Subagents) != 2 {
		t.Fatalf("subagents = %d entries, want 2: %+v", len(def.Subagents), def.Subagents)
	}
	override := def.Subagents[0]
	if override.Name != "explore" || override.Model != "deepseek/deepseek-v4-flash" || override.ReasoningEffort != "low" {
		t.Fatalf("built-in override read back wrong: %+v", override)
	}
	// The pin is all the entry carries (P5): the prompt rewrite and the
	// switch the stored row held are stripped in memory — the next write of
	// the section persists the stripped shape, and nothing stored is deleted.
	if override.SystemPrompt != "" {
		t.Fatalf("override system_prompt = %q, want the retired rewrite stripped", override.SystemPrompt)
	}
	if override.Enabled != nil {
		t.Fatalf("override enabled = %v, want the retired switch stripped", override.Enabled)
	}
	custom := def.Subagents[1]
	if custom.Name != "repo-scout" || custom.Description != "Finds the files a task touches" || custom.SystemPrompt != "You are repo-scout." {
		t.Fatalf("custom subagent read back wrong: %+v", custom)
	}
	if custom.Tools != SubagentToolsPick || !reflect.DeepEqual(custom.AllowedTools, []string{"read_file", "code_search"}) {
		t.Fatalf("custom tool policy read back wrong: %+v", custom)
	}
	// The document's retired lifecycle key is ignored: the section loads
	// unchanged with the rest of the entry's body intact.
}

// The switch is two-level: an agent that never set its own follows the global
// one, and an agent that did set it is decided by its own value alone.
func TestSubagentsEnabledForFollowsTheGlobalSwitchUntilTheAgentSetsItsOwn(t *testing.T) {
	off, on := false, true
	cfg := &Root{}
	cfg.Agents.Defaults.EnableSubagent = &on
	if !SubagentsEnabledFor(cfg, "main") {
		t.Fatal("an agent with no switch of its own must follow the global switch")
	}
	if SubagentsEnabledFor(nil, "main") || SubagentsEnabled(nil) {
		t.Fatal("no configuration means subagents are off")
	}
	cfg.Agents.Definitions = map[string]AgentDefinition{"main": {Primary: true, EnableSubagent: &off}}
	if SubagentsEnabledFor(cfg, " MAIN ") {
		t.Fatal("the agent's own false must win over the global true")
	}
	cfg.Agents.Defaults.EnableSubagent = &off
	cfg.Agents.Definitions["main"] = AgentDefinition{Primary: true, EnableSubagent: &on}
	if !SubagentsEnabledFor(cfg, "main") {
		t.Fatal("the agent's own true must win over the global false")
	}
}

// Each rule the subagent configuration enforces, one rejection each. The bug
// this guards: an entry that names a built-in cannot carry a description or a
// tool policy, because the built-in's tools are fixed and its description is
// what the model already knows the name by.
func TestLoadRejectsInvalidAgentSubagents(t *testing.T) {
	cases := []struct {
		name  string
		entry string
		want  string
	}{
		{
			name:  "invalid name",
			entry: "        - name: Repo_Scout\n          description: d\n          system_prompt: p\n",
			want:  "invalid name",
		},
		{
			name:  "duplicate name",
			entry: "        - name: scout\n          description: d\n          system_prompt: p\n        - name: scout\n          description: d\n          system_prompt: p\n",
			want:  "duplicate subagent name",
		},
		{
			name:  "system subagent with a body",
			entry: "        - name: goal-evaluator\n          system_prompt: p\n",
			want:  "is a built-in",
		},
		{
			name:  "built-in with a description",
			entry: "        - name: explore\n          description: d\n",
			want:  "is a built-in",
		},
		{
			name:  "built-in with a tool policy",
			entry: "        - name: explore\n          tools: read_only\n",
			want:  "is a built-in",
		},
		{
			name:  "custom without a system prompt",
			entry: "        - name: scout\n          description: d\n",
			want:  "system_prompt required",
		},
		{
			name:  "unknown tools mode",
			entry: "        - name: scout\n          description: d\n          system_prompt: p\n          tools: everything\n",
			want:  "must be read_only, edit or pick",
		},
		{
			name:  "pick without tools",
			entry: "        - name: scout\n          description: d\n          system_prompt: p\n          tools: pick\n",
			want:  "allowed_tools requires",
		},
		{
			name:  "pick with a subagent tool",
			entry: "        - name: scout\n          description: d\n          system_prompt: p\n          tools: pick\n          allowed_tools: [read_file, subagent_run]\n",
			want:  "cannot dispatch subagents",
		},
		{
			name:  "model without a provider",
			entry: "        - name: explore\n          model: deepseek-v4-flash\n",
			want:  "must be provider/model",
		},
		{
			name:  "reasoning effort without a model",
			entry: "        - name: explore\n          reasoning_effort: low\n",
			want:  "thinking level requires a model",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := writeConfigFile(t, "agents:\n  definitions:\n    main:\n      primary: true\n      subagents:\n"+tc.entry)
			_, err := loadPersistedDocumentForTest(path)
			if err == nil {
				t.Fatalf("LoadPersisted accepted an invalid subagent entry:\n%s", tc.entry)
			}
			if !strings.Contains(err.Error(), "agents.definitions.main.subagents") || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not name the entry and %q", err, tc.want)
			}
		})
	}

	// A description is optional (owner 2026-11-19): the model dispatches a
	// custom subagent by its name, so a subagent that has none runs on its
	// prompt alone. The prompt itself stays required.
	path := writeConfigFile(t, "agents:\n  definitions:\n    main:\n      primary: true\n      subagents:\n        - name: scout\n          system_prompt: p\n")
	if _, err := loadPersistedDocumentForTest(path); err != nil {
		t.Fatalf("a custom subagent with no description was refused: %v", err)
	}
}

// A model value without the legacy "provider/model" shape is a model reference
// — a fb_llm_models row id, which is what a write stores from plan 262 on — and
// is accepted exactly when the caller can resolve it. Anything else keeps the
// shape sentence, so a bare model name is still refused.
func TestValidateAgentSubagentsAcceptsAResolvableModelReference(t *testing.T) {
	def := AgentDefinition{Primary: true, Subagents: []SubagentConfig{{Name: "explore", Model: "llm-0f3a9c"}}}
	resolves := func(ref string) bool { return ref == "llm-0f3a9c" }
	if err := ValidateAgentSubagents("main", def, builtInPublicSubagentNames, builtInSystemSubagentNames, nil, resolves); err != nil {
		t.Fatalf("a resolvable row id was refused: %v", err)
	}
	err := ValidateAgentSubagents("main", def, builtInPublicSubagentNames, builtInSystemSubagentNames, nil, func(string) bool { return false })
	if err == nil || !strings.Contains(err.Error(), `model "llm-0f3a9c" must be provider/model`) {
		t.Fatalf("err = %v, want the shape sentence for a value that resolves to nothing", err)
	}
	// A nil checker is the shape-only verdict a caller without a configuration
	// gets: an id has no such shape, so it is refused rather than guessed at.
	if err := ValidateAgentSubagents("main", def, builtInPublicSubagentNames, builtInSystemSubagentNames, nil, nil); err == nil {
		t.Fatal("a nil resolver accepted a value that only a row id could name")
	}
	// A "provider/model" label is accepted without resolving it: deleting a
	// provider must not make an existing configuration unloadable.
	label := AgentDefinition{Subagents: []SubagentConfig{{Name: "explore", Model: "openai/gone"}}}
	if err := ValidateAgentSubagents("main", label, builtInPublicSubagentNames, builtInSystemSubagentNames, nil, func(string) bool { return false }); err != nil {
		t.Fatalf("a dangling label was refused: %v", err)
	}
	// The effort rule is unchanged: it needs a model next to it.
	effort := AgentDefinition{Subagents: []SubagentConfig{{Name: "explore", ReasoningEffort: "low"}}}
	if err := ValidateAgentSubagents("main", effort, builtInPublicSubagentNames, builtInSystemSubagentNames, nil, resolves); err == nil || !strings.Contains(err.Error(), "thinking level requires a model") {
		t.Fatalf("err = %v, want the effort rule", err)
	}
}

// A system type (plan-reviewer, goal-evaluator) runs on its own prompt and
// tools — the system starts it, so the only thing an agent can choose is which
// model it runs on and how hard it thinks (owner 2026-11-22). The verdict is
// the built-in one, sentence and all, so the two roles of built-in cannot drift
// apart in what they accept.
func TestValidateAgentSubagentsSystemEntriesTakeAModelAndALevel(t *testing.T) {
	resolves := func(ref string) bool { return ref == "llm-plan-reviewer" }
	validate := func(entry SubagentConfig) error {
		def := AgentDefinition{Subagents: []SubagentConfig{entry}}
		return ValidateAgentSubagents("main", def, builtInPublicSubagentNames, builtInSystemSubagentNames, nil, resolves)
	}

	// The bare name, a pin, and a pin with a level are the three accepted
	// shapes — the same ones a public built-in takes.
	accepted := []SubagentConfig{
		{Name: "plan-reviewer"},
		{Name: "plan-reviewer", Model: "llm-plan-reviewer"},
		{Name: "goal-evaluator", Model: "llm-plan-reviewer", ReasoningEffort: "high"},
	}
	for _, entry := range accepted {
		if err := validate(entry); err != nil {
			t.Fatalf("a system pin %#v was refused: %v", entry, err)
		}
	}

	// Everything else the entry could carry is a body, and a system type has
	// none to give.
	refused := []SubagentConfig{
		{Name: "plan-reviewer", SystemPrompt: "p"},
		{Name: "plan-reviewer", Description: "d"},
		{Name: "plan-reviewer", Enabled: BoolPtr(false)},
		{Name: "goal-evaluator", Tools: SubagentToolsReadOnly},
		{Name: "goal-evaluator", AllowedTools: []string{"read_file"}},
	}
	for _, entry := range refused {
		err := validate(entry)
		want := `is a built-in: it takes a model and a reasoning effort, nothing else.`
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("a system entry with a body %#v: err = %v, want %q", entry, err, want)
		}
	}

	// The level rule is the shared one: it needs a model next to it.
	if err := validate(SubagentConfig{Name: "plan-reviewer", ReasoningEffort: "high"}); err == nil || !strings.Contains(err.Error(), "thinking level requires a model") {
		t.Fatalf("err = %v, want the effort rule for a system entry too", err)
	}
}

// A custom subagent's name is one rule, exported so the settings form refuses a
// name with the same predicate a save is judged by (plan 352): two characters at
// least, no more than 63, lower-case letters, digits and dashes, starting with a
// letter. The boundaries are the whole point — the pattern is what the model
// passes as subagent_type, and a shared definition's reference entry is the one
// exempt case, judged by the definition's own id rule instead.
func TestValidSubagentEntryName(t *testing.T) {
	valid := []string{
		"ab",
		"a1",
		"my-agent",
		"repo-scout",
		strings.Repeat("a", 63),
	}
	for _, name := range valid {
		if !ValidSubagentEntryName(name) {
			t.Errorf("ValidSubagentEntryName(%q) = false, want true", name)
		}
	}
	invalid := []string{
		"",
		"a",
		strings.Repeat("a", 64),
		"Repo_Scout",
		"my_agent",
		"1agent",
		"-ab",
		"aB",
	}
	for _, name := range invalid {
		if ValidSubagentEntryName(name) {
			t.Errorf("ValidSubagentEntryName(%q) = true, want false", name)
		}
	}
}

// The settings page's goal-evaluator row is global, so it has no per-agent entry
// to be validated with: this is the one exported verdict it gets, and it is
// the same rule every per-agent entry gets (plan 299). The second half pins
// the mount point: the loader judges the row even for an install with no
// agents.definitions at all, which is what validatePrimaryAgents skips.
func TestValidateGoalEvaluatorModel(t *testing.T) {
	resolves := func(ref string) bool { return ref == "llm-goal-evaluator" }

	// An effort needs a model next to it, and the goal row says so in its own
	// words: the sentence names the model it waits for and carries no path
	// prefix.
	effort := SubagentConfig{ReasoningEffort: "high"}
	err := ValidateGoalEvaluatorModel(effort, resolves)
	if err == nil || err.Error() != "Thinking level requires a Goal Evaluator model." {
		t.Fatalf("err = %v, want the goal row's effort sentence", err)
	}

	// A reference no row carries is refused, naming the row.
	missing := SubagentConfig{Model: "llm-no-such-row"}
	if err := ValidateGoalEvaluatorModel(missing, resolves); err == nil || !strings.Contains(err.Error(), `model "llm-no-such-row" must be provider/model`) {
		t.Fatalf("err = %v, want the shape sentence for a value that resolves to nothing", err)
	}

	// A configured row id is the accepted form.
	if err := ValidateGoalEvaluatorModel(SubagentConfig{Model: "llm-goal-evaluator", ReasoningEffort: "low"}, resolves); err != nil {
		t.Fatalf("a resolvable row id was refused: %v", err)
	}

	// Empty is "follow the primary agent".
	if err := ValidateGoalEvaluatorModel(SubagentConfig{}, nil); err != nil {
		t.Fatalf("the unconfigured row was refused: %v", err)
	}

	// The loader runs it with no definitions present: the fresh install's
	// shape, where validatePrimaryAgents has already returned.
	root := Root{
		LLMModels: []LLMModelConfig{{ID: "llm-goal-evaluator", Provider: "deepseek", Model: "deepseek-v4-flash"}},
		Agents: AgentsSection{
			GoalEvaluator: SubagentConfig{Model: "llm-goal-evaluator", ReasoningEffort: "high"},
		},
	}
	if err := FinishLoad(&root); err != nil {
		t.Fatalf("a configured goal-evaluator row was refused on an install with no definitions: %v", err)
	}
	root.Agents.GoalEvaluator = SubagentConfig{ReasoningEffort: "high"}
	if err := FinishLoad(&root); err == nil || err.Error() != "Thinking level requires a Goal Evaluator model." {
		t.Fatalf("err = %v, want the loader to refuse an effort with no model", err)
	}
}

// The loader's name lists decide whether an entry overrides a built-in or
// declares a custom subagent, so they must be the definitions' own lists. A
// built-in missing from the copy would silently become a configurable custom
// name; add a new built-in to both places.
func TestBuiltInSubagentNameCopiesMatchAgentPackage(t *testing.T) {
	if !reflect.DeepEqual(builtInPublicSubagentNames, agent.PublicSubagentNames) {
		t.Fatalf("builtInPublicSubagentNames = %#v, agent.PublicSubagentNames = %#v", builtInPublicSubagentNames, agent.PublicSubagentNames)
	}
	if !reflect.DeepEqual(builtInSystemSubagentNames, agent.SystemSubagentNames) {
		t.Fatalf("builtInSystemSubagentNames = %#v, agent.SystemSubagentNames = %#v", builtInSystemSubagentNames, agent.SystemSubagentNames)
	}
}

// The exit-plan approval's reviewer row is the goal evaluator's sibling: global,
// system-dispatched, and judged by the same rule — so the same table of cases,
// with the refusal naming the row the settings page writes instead (plan 313).
// The second half pins the loader's mount point for it, on an install with no
// agents.definitions at all.
func TestValidatePlanReviewerModel(t *testing.T) {
	resolves := func(ref string) bool { return ref == "llm-plan-review" }
	cases := []struct {
		name  string
		entry SubagentConfig
		check func(t *testing.T, err error)
	}{
		{
			name:  "effort without a model is refused",
			entry: SubagentConfig{ReasoningEffort: "high"},
			check: func(t *testing.T, err error) {
				t.Helper()
				if err == nil || !strings.Contains(err.Error(), "thinking level requires a model") {
					t.Fatalf("err = %v, want the effort rule", err)
				}
				if !strings.Contains(err.Error(), "agents.plan_reviewer") {
					t.Fatalf("err = %v, want the path the settings page writes", err)
				}
			},
		},
		{
			name:  "a bare model name is refused",
			entry: SubagentConfig{Model: "glm-5.3-flash"},
			check: func(t *testing.T, err error) {
				t.Helper()
				if err == nil || !strings.Contains(err.Error(), `model "glm-5.3-flash" must be provider/model`) {
					t.Fatalf("err = %v, want the shape sentence", err)
				}
			},
		},
		{
			name:  "a reference no row carries is refused",
			entry: SubagentConfig{Model: "llm-no-such-row"},
			check: func(t *testing.T, err error) {
				t.Helper()
				if err == nil || !strings.Contains(err.Error(), `model "llm-no-such-row" must be provider/model`) {
					t.Fatalf("err = %v, want the shape sentence for a value that resolves to nothing", err)
				}
			},
		},
		{
			name:  "a configured row id is accepted",
			entry: SubagentConfig{Model: "llm-plan-review", ReasoningEffort: "low"},
			check: func(t *testing.T, err error) {
				t.Helper()
				if err != nil {
					t.Fatalf("a resolvable row id was refused: %v", err)
				}
			},
		},
		{
			name:  "a provider/model label is accepted",
			entry: SubagentConfig{Model: "deepseek/deepseek-v4-pro"},
			check: func(t *testing.T, err error) {
				t.Helper()
				if err != nil {
					t.Fatalf("a provider/model label was refused: %v", err)
				}
			},
		},
		{
			name:  "an empty row is accepted",
			entry: SubagentConfig{},
			check: func(t *testing.T, err error) {
				t.Helper()
				if err != nil {
					t.Fatalf("the unconfigured row was refused: %v", err)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.check(t, ValidatePlanReviewerModel(tc.entry, resolves))
		})
	}

	// The loader runs it with no definitions present: the fresh install's
	// shape, where validatePrimaryAgents has already returned.
	root := Root{
		LLMModels: []LLMModelConfig{{ID: "llm-plan-review", Provider: "deepseek", Model: "deepseek-v4-pro"}},
		Agents: AgentsSection{
			PlanReviewer: SubagentConfig{Model: "llm-plan-review", ReasoningEffort: "high"},
		},
	}
	if err := FinishLoad(&root); err != nil {
		t.Fatalf("a configured reviewer row was refused on an install with no definitions: %v", err)
	}
	root.Agents.PlanReviewer = SubagentConfig{ReasoningEffort: "high"}
	if err := FinishLoad(&root); err == nil || !strings.Contains(err.Error(), "agents.plan_reviewer: thinking level requires a model") {
		t.Fatalf("err = %v, want the loader to refuse an effort with no model", err)
	}
}

// A shared subagent is enabled for one agent by a reference entry — the name
// and a switch — because the definition itself is the install's (plan 314, P3).
// The table pins both halves of that rule: the bare reference enables, and an
// entry of the same name carrying a body of its own is this agent's custom
// subagent instead, judged as one. That collision is the one case both shapes
// name the same thing, and dispatch reads the agent's own entry.
func TestValidateAgentSubagentsSharedReferenceEntries(t *testing.T) {
	resolves := func(ref string) bool { return ref == "llm-shared-row" }
	shared := []string{"repo-auditor"}

	// The enable marker: enabled true, and nothing else set.
	enabled := AgentDefinition{Primary: true, Subagents: []SubagentConfig{{Name: "repo-auditor", Enabled: BoolPtr(true)}}}
	if err := ValidateAgentSubagents("main", enabled, builtInPublicSubagentNames, builtInSystemSubagentNames, shared, resolves); err != nil {
		t.Fatalf("a shared reference entry was refused: %v", err)
	}
	// The disabled form is the absence of a reference; a reference that says
	// false is still well-formed configuration.
	off := AgentDefinition{Subagents: []SubagentConfig{{Name: "repo-auditor", Enabled: BoolPtr(false)}}}
	if err := ValidateAgentSubagents("main", off, builtInPublicSubagentNames, builtInSystemSubagentNames, shared, resolves); err != nil {
		t.Fatalf("a switched-off shared reference was refused: %v", err)
	}

	// A body of its own makes the entry a custom subagent of this agent even
	// under the definition's name: it is held to the custom body's rules, so
	// without a prompt of its own it is refused — the reference rule, which
	// refuses a body outright, no longer applies (P3).
	for _, tc := range []struct {
		name  string
		entry SubagentConfig
	}{
		{"description", SubagentConfig{Name: "repo-auditor", Description: "mine"}},
		{"tools", SubagentConfig{Name: "repo-auditor", Tools: SubagentToolsReadOnly}},
		{"model", SubagentConfig{Name: "repo-auditor", Model: "llm-shared-row"}},
	} {
		t.Run(tc.name+" makes it a custom entry", func(t *testing.T) {
			def := AgentDefinition{Subagents: []SubagentConfig{tc.entry}}
			err := ValidateAgentSubagents("main", def, builtInPublicSubagentNames, builtInSystemSubagentNames, shared, resolves)
			if err == nil || !strings.Contains(err.Error(), "system_prompt required") {
				t.Fatalf("err = %v, want the custom body's own rule", err)
			}
		})
	}

	// Complete, the collision is a custom subagent of this agent and loads: the
	// agent's definition wins at dispatch rather than being a second reference.
	custom := AgentDefinition{Subagents: []SubagentConfig{{
		Name: "repo-auditor", Description: "mine", SystemPrompt: "you are mine",
		Model: "llm-shared-row", ReasoningEffort: "low", Tools: SubagentToolsReadOnly,
	}}}
	if err := ValidateAgentSubagents("main", custom, builtInPublicSubagentNames, builtInSystemSubagentNames, shared, resolves); err != nil {
		t.Fatalf("a custom entry sharing a definition's name was refused: %v", err)
	}

	// A name no definition holds keeps the full-custom rule: a prompt required.
	own := AgentDefinition{Subagents: []SubagentConfig{{Name: "repo-scout", Enabled: BoolPtr(true)}}}
	if err := ValidateAgentSubagents("main", own, builtInPublicSubagentNames, builtInSystemSubagentNames, shared, resolves); err == nil || !strings.Contains(err.Error(), "system_prompt required") {
		t.Fatalf("err = %v, want a per-agent custom to keep its own body", err)
	}

	// A definition's id follows the primary agent's rule, underscores
	// included, so the reference enabling one carries a name the custom
	// entry's pattern refuses (owner 2026-11-22). The same name on an entry
	// carrying a body is still this agent's custom subagent, held to that
	// pattern.
	underscored := []string{"my_agent"}
	reference := AgentDefinition{Subagents: []SubagentConfig{{Name: "my_agent", Enabled: BoolPtr(true)}}}
	if err := ValidateAgentSubagents("main", reference, builtInPublicSubagentNames, builtInSystemSubagentNames, underscored, resolves); err != nil {
		t.Fatalf("a reference to an underscore-named definition was refused: %v", err)
	}
	customUnderscored := AgentDefinition{Subagents: []SubagentConfig{{Name: "my_agent", SystemPrompt: "you are mine"}}}
	if err := ValidateAgentSubagents("main", customUnderscored, builtInPublicSubagentNames, builtInSystemSubagentNames, underscored, resolves); err == nil || !strings.Contains(err.Error(), "invalid name") {
		t.Fatalf("err = %v, want a custom entry to keep the dashes-only rule", err)
	}

	// A built-in's pin is a model and a level (P5): the prompt rewrite and
	// the switch it once carried are refused on the write path — normalize
	// strips the stored ones, so the refusal is the write's alone.
	builtin := AgentDefinition{Subagents: []SubagentConfig{{Name: "explore", Model: "llm-shared-row", ReasoningEffort: "low", SystemPrompt: "search here", Enabled: BoolPtr(false)}}}
	if err := ValidateAgentSubagents("main", builtin, builtInPublicSubagentNames, builtInSystemSubagentNames, shared, resolves); err == nil || !strings.Contains(err.Error(), "it takes a model and a reasoning effort, nothing else.") {
		t.Fatalf("err = %v, want a built-in's retired fields refused", err)
	}
	pin := AgentDefinition{Subagents: []SubagentConfig{{Name: "explore", Model: "llm-shared-row", ReasoningEffort: "low"}}}
	if err := ValidateAgentSubagents("main", pin, builtInPublicSubagentNames, builtInSystemSubagentNames, shared, resolves); err != nil {
		t.Fatalf("a built-in's model-and-level pin was refused: %v", err)
	}
}

// The install-wide subagent definitions are the definitions whose key plays the
// subagent role (P3), and their order is the one the migration carried out of
// the shared-subagent registry: the entries that carry an Order ascend, and the
// ones nobody positioned follow by id. A primary agent, a built-in type's shell
// and a definition with no subagent body are none of them.
func TestSubagentDefinitionNamesKeepsConfiguredOrder(t *testing.T) {
	defs := map[string]AgentDefinition{
		"main":       {Primary: true},
		"explore":    {Primary: true, Description: "shell", DefaultModel: "llm-1"},
		"worker":     {Primary: false},
		"zeta":       {Primary: false, SystemPrompt: "z"},
		"alpha":      {Primary: false, SystemPrompt: "a"},
		"repo-docs":  {Primary: false, SystemPrompt: "docs", Order: 2},
		"repo-tests": {Primary: false, SystemPrompt: "tests", Order: 1},
	}
	got := SubagentDefinitionNames(defs)
	want := []string{"repo-tests", "repo-docs", "alpha", "zeta"}
	if !slices.Equal(got, want) {
		t.Fatalf("SubagentDefinitionNames = %v, want the ordered ones first, then the rest by id (%v)", got, want)
	}

	entry, ok := SubagentDefinitionFor(defs, "repo-docs")
	if !ok || entry.Name != "repo-docs" || entry.SystemPrompt != "docs" {
		t.Fatalf("SubagentDefinitionFor = %+v %v, want the definition's body", entry, ok)
	}
	for _, name := range []string{"main", "explore", "worker", "missing"} {
		if _, ok := SubagentDefinitionFor(defs, name); ok {
			t.Fatalf("SubagentDefinitionFor(%q) claimed a key that is not a subagent definition", name)
		}
	}
}

// ValidPrimaryAgentID is the loader's own id rule exported for the two
// creation flows — the gateway's POST and the /config panel's add row (plan
// 313). The pattern allows an underscore (the prototype's regex does not); the
// prototype is not the rule.
func TestValidPrimaryAgentID(t *testing.T) {
	accepted := []string{"main", "review-agent", "a_b", "a", "agent123", strings.Repeat("a", 63)}
	refused := []string{"", "Main", "-x", "1x", "a b", "a.b", "agent/one", strings.Repeat("a", 64)}
	for _, id := range accepted {
		if !ValidPrimaryAgentID(id) {
			t.Errorf("ValidPrimaryAgentID(%q) = false, want true", id)
		}
	}
	for _, id := range refused {
		if ValidPrimaryAgentID(id) {
			t.Errorf("ValidPrimaryAgentID(%q) = true, want false", id)
		}
	}
}

// The unified definition's role split (P3, owner rulings #16/#17): a definition
// IsEffectivePrimaryAgent claims keeps today's rules — its subagent-only fields
// are ignored rather than refused — while one carrying the subagent body is
// judged as a subagent definition. The shapes that carry no body stay exactly as
// inert as they were, because a configuration that loads today must keep
// loading: a bare `{primary: false}` and a built-in key's shell (description and
// default_model) are not subagent definitions.
func TestValidateDefinitionRoles(t *testing.T) {
	cases := []struct {
		name  string
		body  string
		want  string                       // the sentence the refusal must carry; empty means accepted
		check func(t *testing.T, cfg Root) // what an accepted configuration must hold
	}{
		{
			name: "a description-less subagent definition loads",
			body: "    repo-auditor:\n      primary: false\n      system_prompt: You audit repositories.\n",
			check: func(t *testing.T, cfg Root) {
				t.Helper()
				def := cfg.Agents.Definitions["repo-auditor"]
				if def.SystemPrompt != "You audit repositories." || def.Primary {
					t.Fatalf("definition = %+v, want the subagent body kept", def)
				}
			},
		},
		{
			name: "a subagent body without a prompt is refused",
			body: "    repo-auditor:\n      primary: false\n      model: deepseek/deepseek-v4-flash\n",
			want: "agents.definitions.repo-auditor: system_prompt required",
		},
		{
			name: "a bare primary false stays inert",
			body: "    worker:\n      primary: false\n",
			check: func(t *testing.T, cfg Root) {
				t.Helper()
				if _, ok := cfg.Agents.Definitions["worker"]; !ok {
					t.Fatal("a bare {primary: false} definition was dropped")
				}
			},
		},
		{
			name: "a built-in key's shell keeps its presentation",
			body: "    explore:\n      primary: true\n      description: searches the tree\n      default_model: llm-shell\n",
			check: func(t *testing.T, cfg Root) {
				t.Helper()
				def := cfg.Agents.Definitions["explore"]
				if def.Description != "searches the tree" || def.DefaultModel != "llm-shell" {
					t.Fatalf("shell = %+v, want its presentation kept", def)
				}
			},
		},
		{
			name: "the primary role's fields are ignored on a subagent definition",
			body: "    worker:\n      primary: false\n      enable_subagent: true\n      mcp_servers:\n        - name: docs\n          command: /bin/docs\n      subagents:\n        - name: scout\n          system_prompt: p\n",
			check: func(t *testing.T, cfg Root) {
				t.Helper()
				def := cfg.Agents.Definitions["worker"]
				if def.EnableSubagent == nil || len(def.MCPServers) != 1 || len(def.Subagents) != 1 {
					t.Fatalf("definition = %+v, want the primary-role fields kept and ignored", def)
				}
			},
		},
		{
			name: "the subagent role's fields are ignored on a primary",
			body: "    main:\n      primary: true\n      model: glm-5.3-flash\n      reasoning_effort: high\n      tools: everything\n",
		},
		{
			name: "an unknown tool tier is refused",
			body: "    repo-auditor:\n      primary: false\n      system_prompt: p\n      tools: everything\n",
			want: `agents.definitions.repo-auditor: tools "everything" must be read_only, edit or pick`,
		},
		{
			name: "an effort without a model is refused",
			body: "    repo-auditor:\n      primary: false\n      system_prompt: p\n      reasoning_effort: low\n",
			want: "agents.definitions.repo-auditor: thinking level requires a model.",
		},
		{
			name: "a subagent definition's id follows the primary's rule",
			body: "    my_agent:\n      primary: false\n      system_prompt: p\n",
			check: func(t *testing.T, cfg Root) {
				t.Helper()
				def := cfg.Agents.Definitions["my_agent"]
				if def.Primary || def.SystemPrompt != "p" {
					t.Fatalf("definition = %+v, want the underscore-named subagent kept", def)
				}
			},
		},
		{
			name: "an id neither rule can carry is refused",
			body: "    Repo_Auditor:\n      primary: false\n      system_prompt: p\n",
			want: "agents.definitions.Repo_Auditor: invalid agent id",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := writeConfigFile(t, "agents:\n  definitions:\n"+tc.body)
			cfg, err := loadPersistedDocumentForTest(path)
			if tc.want != "" {
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("err = %v, want %q", err, tc.want)
				}
				return
			}
			if err != nil {
				t.Fatalf("a configuration that must keep loading was refused: %v", err)
			}
			if tc.check != nil {
				tc.check(t, cfg)
			}
		})
	}
}

// Order is configuration, not a runtime detail: the shared registry's order has
// to survive the merge into definitions (P3 ruling #5), so it round-trips
// through both encodings. A definition without one gains no key at all: every
// field the subagent role added is omitted when unset, which is what keeps the
// JSON a write stores today byte-for-byte (pkg/tui's pinned new-definition bytes
// among them).
func TestAgentDefinitionOrderRoundTrips(t *testing.T) {
	def := AgentDefinition{Primary: false, SystemPrompt: "p", Order: 3}
	yamlBody, err := yaml.Marshal(def)
	if err != nil {
		t.Fatalf("yaml marshal: %v", err)
	}
	if !strings.Contains(string(yamlBody), "order: 3") {
		t.Fatalf("yaml omitted the order:\n%s", yamlBody)
	}
	var fromYAML AgentDefinition
	if err := yaml.Unmarshal(yamlBody, &fromYAML); err != nil {
		t.Fatalf("yaml unmarshal: %v", err)
	}
	if fromYAML.Order != 3 {
		t.Fatalf("yaml round trip lost the order: %+v", fromYAML)
	}
	jsonBody, err := json.Marshal(def)
	if err != nil {
		t.Fatalf("json marshal: %v", err)
	}
	if !strings.Contains(string(jsonBody), `"order":3`) {
		t.Fatalf("json omitted the order: %s", jsonBody)
	}
	var fromJSON AgentDefinition
	if err := json.Unmarshal(jsonBody, &fromJSON); err != nil {
		t.Fatalf("json unmarshal: %v", err)
	}
	if fromJSON.Order != 3 {
		t.Fatalf("json round trip lost the order: %+v", fromJSON)
	}

	plain := AgentDefinition{Primary: true, DisplayName: "Helper"}
	got, err := json.Marshal(plain)
	if err != nil {
		t.Fatalf("json marshal: %v", err)
	}
	want := `{"primary":true,"display_name":"Helper"}`
	if string(got) != want {
		t.Fatalf("a definition without the new fields serialises as\n%s\nwant\n%s", got, want)
	}
}

// TestValidatePromptSuggestionModel is the idle composer's next-step
// suggestion row under the rule every other global model-and-level row gets
// (plan 453): a thinking level needs a model, a row id has to resolve, and an
// empty row follows the conversation.
func TestValidatePromptSuggestionModel(t *testing.T) {
	resolves := func(ref string) bool { return ref == "llm-suggestion" }
	cases := []struct {
		name  string
		entry SubagentConfig
		check func(t *testing.T, err error)
	}{
		{
			name:  "an empty row is accepted",
			entry: SubagentConfig{},
			check: func(t *testing.T, err error) {
				t.Helper()
				if err != nil {
					t.Fatalf("the unconfigured row was refused: %v", err)
				}
			},
		},
		{
			name:  "a configured row id is accepted",
			entry: SubagentConfig{Model: "llm-suggestion", ReasoningEffort: "low"},
			check: func(t *testing.T, err error) {
				t.Helper()
				if err != nil {
					t.Fatalf("a resolvable row id was refused: %v", err)
				}
			},
		},
		{
			name:  "a row id no row carries is refused",
			entry: SubagentConfig{Model: "llm-gone"},
			check: func(t *testing.T, err error) {
				t.Helper()
				if err == nil || !strings.Contains(err.Error(), `model "llm-gone" must be provider/model`) {
					t.Fatalf("err = %v, want the shape sentence for a value that resolves to nothing", err)
				}
				if !strings.Contains(err.Error(), "agents.prompt_suggestion") {
					t.Fatalf("err = %v, want the path the settings page writes", err)
				}
			},
		},
		{
			name:  "effort without a model is refused",
			entry: SubagentConfig{ReasoningEffort: "high"},
			check: func(t *testing.T, err error) {
				t.Helper()
				if err == nil || !strings.Contains(err.Error(), "thinking level requires a model") {
					t.Fatalf("err = %v, want the effort rule", err)
				}
				if !strings.Contains(err.Error(), "agents.prompt_suggestion") {
					t.Fatalf("err = %v, want the path the settings page writes", err)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.check(t, ValidatePromptSuggestionModel(tc.entry, resolves))
		})
	}

	// The loader runs it with no definitions present: the fresh install's
	// shape, where validatePrimaryAgents has already returned.
	root := Root{
		LLMModels: []LLMModelConfig{{ID: "llm-suggestion", Provider: "deepseek", Model: "deepseek-v4-pro"}},
		Agents: AgentsSection{
			PromptSuggestion: SubagentConfig{Model: "llm-suggestion", ReasoningEffort: "high"},
		},
	}
	if err := FinishLoad(&root); err != nil {
		t.Fatalf("a configured suggestion row was refused on an install with no definitions: %v", err)
	}
	root.Agents.PromptSuggestion = SubagentConfig{ReasoningEffort: "high"}
	if err := FinishLoad(&root); err == nil || !strings.Contains(err.Error(), "agents.prompt_suggestion: thinking level requires a model") {
		t.Fatalf("err = %v, want the loader to refuse an effort with no model", err)
	}
}

// agents.defaults.browser is the operator's switchboard for the browser tools
// (plan 547): a zero value must read as "on, ask, evaluate allowed", a bad
// approval mode must fail the load naming the key, and every field must survive
// a YAML → JSON round trip under the same name.
func TestBrowserConfigDefaults(t *testing.T) {
	var cfg BrowserConfig
	if !cfg.EnabledOrDefault() {
		t.Fatal("EnabledOrDefault = false on a zero config, want true")
	}
	if !cfg.AllowEvaluateOrDefault() {
		t.Fatal("AllowEvaluateOrDefault = false on a zero config, want true")
	}
	if got := cfg.ApprovalOrDefault(); got != "ask" {
		t.Fatalf("ApprovalOrDefault = %q, want ask", got)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("zero BrowserConfig rejected: %v", err)
	}
	never := "NEVER"
	if got := (BrowserConfig{Approval: never}).ApprovalOrDefault(); got != "never" {
		t.Fatalf("ApprovalOrDefault = %q, want never", got)
	}
	off := false
	if (BrowserConfig{Enabled: &off}).EnabledOrDefault() || (BrowserConfig{AllowEvaluate: &off}).AllowEvaluateOrDefault() {
		t.Fatal("explicit false read as true")
	}
	if err := (BrowserConfig{BlockedHosts: []string{"example.com", "*.example.com"}}).Validate(); err != nil {
		t.Fatalf("valid blocked_hosts rejected: %v", err)
	}
	for _, bad := range []string{"", "https://example.com", "example.com/path", "example.com:443", "*", "ex*.com", "*.", ".example.com"} {
		if err := (BrowserConfig{BlockedHosts: []string{bad}}).Validate(); err == nil {
			t.Fatalf("blocked_hosts %q was accepted", bad)
		}
	}
}

func TestBrowserConfigRejectsBadApproval(t *testing.T) {
	// The runtime sections are composed from fb_config and validated on the
	// same finish path a YAML root takes, so the YAML spelling is checked
	// through that path rather than through Load (which reads only the file's
	// own startup sections).
	var section struct {
		Agents struct {
			Defaults struct {
				Browser BrowserConfig `yaml:"browser"`
			} `yaml:"defaults"`
		} `yaml:"agents"`
	}
	if err := yaml.Unmarshal([]byte("agents:\n  defaults:\n    browser:\n      approval: sometimes\n"), &section); err != nil {
		t.Fatalf("yaml unmarshal: %v", err)
	}
	root := Root{Agents: AgentsSection{Defaults: AgentDefaults{Browser: section.Agents.Defaults.Browser}}}
	if err := FinishLoad(&root); err == nil || !strings.Contains(err.Error(), "agents.defaults.browser.approval") {
		t.Fatalf("FinishLoad error = %v, want a complaint naming agents.defaults.browser.approval", err)
	}

	good := `agents:
  defaults:
    browser:
      approval: never
      blocked_hosts:
        - example.com
        - "*.example.com"
      profile: work
`
	section.Agents.Defaults.Browser = BrowserConfig{}
	if err := yaml.Unmarshal([]byte(good), &section); err != nil {
		t.Fatalf("yaml unmarshal good config: %v", err)
	}
	root = Root{Agents: AgentsSection{Defaults: AgentDefaults{Browser: section.Agents.Defaults.Browser}}}
	if err := FinishLoad(&root); err != nil {
		t.Fatalf("FinishLoad valid browser config: %v", err)
	}
	got := root.Agents.Defaults.Browser
	if got.Approval != "never" || got.Profile != "work" {
		t.Fatalf("browser config after load = %+v", got)
	}
	if len(got.BlockedHosts) != 2 || got.BlockedHosts[0] != "example.com" || got.BlockedHosts[1] != "*.example.com" {
		t.Fatalf("blocked_hosts = %v", got.BlockedHosts)
	}
}

func TestBrowserConfigRoundTrip(t *testing.T) {
	enabled, evaluate := true, false
	cfg := BrowserConfig{Enabled: &enabled, Approval: "never", Profile: "work", BlockedHosts: []string{"*.example.com"}, AllowEvaluate: &evaluate}
	yamlBody, err := yaml.Marshal(BrowserConfig{})
	if err != nil {
		t.Fatalf("yaml marshal empty: %v", err)
	}
	if strings.Contains(string(yamlBody), "approval") {
		t.Fatalf("an empty browser section must stay omitted from YAML: %s", yamlBody)
	}
	jsonBody, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("json marshal: %v", err)
	}
	for _, key := range []string{`"enabled"`, `"approval"`, `"profile"`, `"blocked_hosts"`, `"allow_evaluate"`} {
		if !strings.Contains(string(jsonBody), key) {
			t.Fatalf("json %s is missing %s", jsonBody, key)
		}
	}
	yamlData, err := yaml.Marshal(cfg)
	if err != nil {
		t.Fatalf("yaml marshal: %v", err)
	}
	for _, key := range []string{"enabled:", "approval:", "profile:", "blocked_hosts:", "allow_evaluate:"} {
		if !strings.Contains(string(yamlData), key) {
			t.Fatalf("yaml %s is missing %s", yamlData, key)
		}
	}
	var back BrowserConfig
	if err := yaml.Unmarshal(yamlData, &back); err != nil {
		t.Fatalf("yaml unmarshal: %v", err)
	}
	if back.Approval != cfg.Approval || back.Profile != cfg.Profile || len(back.BlockedHosts) != 1 || back.BlockedHosts[0] != "*.example.com" {
		t.Fatalf("yaml round trip changed the config: %+v", back)
	}
	if back.EnabledOrDefault() != true || back.AllowEvaluateOrDefault() != false {
		t.Fatalf("yaml round trip lost the switches: %+v", back)
	}
	var fromJSON BrowserConfig
	if err := json.Unmarshal(jsonBody, &fromJSON); err != nil {
		t.Fatalf("json unmarshal: %v", err)
	}
	if fromJSON.Approval != "never" || fromJSON.Profile != "work" || fromJSON.AllowEvaluateOrDefault() != false {
		t.Fatalf("json round trip changed the config: %+v", fromJSON)
	}
}
