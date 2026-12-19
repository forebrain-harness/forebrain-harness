package config

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

func TestMarshalYAMLPreservesFalseBooleanConfiguration(t *testing.T) {
	disabled := false
	r := Root{
		Gateway: Gateway{HTTPAddr: "127.0.0.1:6060"},
		Agents: AgentsSection{
			Definitions: map[string]AgentDefinition{
				"main": {Primary: true, DisplayName: "Main"},
			},
			Defaults: AgentDefaults{EnableSubagent: &disabled},
		},
	}
	b, err := yaml.Marshal(r)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	text := string(b)
	if !strings.Contains(text, "main:") {
		t.Fatalf("the agent definition is missing:\n%s", text)
	}
	// An explicit false on a pointer bool is written, so turning the switch
	// back on does not depend on an absent key meaning "off".
	if !strings.Contains(text, "enable_subagent: false") {
		t.Fatalf("explicit false was dropped:\n%s", text)
	}
	// Sections that carry content are emitted.
	if !strings.Contains(text, "gateway:") {
		t.Fatalf("section with content %q missing:\n%s", "gateway:", text)
	}
	// A section carrying nothing is dropped rather than written as `key: {}`.
	if strings.Contains(text, "{}") {
		t.Fatalf("empty mapping written instead of being omitted:\n%s", text)
	}
	if strings.Contains(text, "memories:") {
		t.Fatalf("section without content should be omitted:\n%s", text)
	}
}

// Channels are project data now, so a configuration never names one at any
// level of the file: the old per-agent section is gone.
func TestMarshalYAMLWritesNoChannelSections(t *testing.T) {
	r := Root{Agents: AgentsSection{Definitions: map[string]AgentDefinition{
		"main": {Primary: true},
	}}}
	b, err := yaml.Marshal(r)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	text := string(b)
	if strings.Contains(text, "channels:") {
		t.Fatalf("a channels section was written to the config:\n%s", text)
	}
	for _, channel := range []string{"telegram:", "slack:", "weixin:", "wecom:", "feishu:", "qq:"} {
		for _, line := range strings.Split(text, "\n") {
			if line == channel {
				t.Fatalf("channel %q written into the config:\n%s", channel, text)
			}
		}
	}
}

// yamlScalarCases is the free-form YAML the migration to a single YAML package
// has to keep reading the same way: the YAML 1.1 boolean words, quoted and
// explicitly tagged scalars, the two octal spellings, timestamps, and the
// merge/anchor shapes. want is the canonical JSON the YAML v2 package produced
// for the document after toJSONCompatibleValue — recorded here so the same
// answer is required of the decoder that replaced it.
var yamlScalarCases = []struct {
	name string
	doc  string
	want string
}{
	{
		name: "yaml 1.1 boolean words",
		doc:  "spec:\n  risky: yes\n  safe: no\n  flag: on\n  disabled: Off\n  single_y: y\n  single_n: n\n  upper: YES\n  lower: off\n",
		want: `{"spec":{"disabled":false,"flag":true,"lower":false,"risky":true,"safe":false,"single_n":false,"single_y":true,"upper":true}}`,
	},
	{
		name: "quoted and tagged words stay strings",
		doc:  "spec:\n  double: \"yes\"\n  single: 'off'\n  tagged: !!str on\n",
		want: `{"spec":{"double":"yes","single":"off","tagged":"on"}}`,
	},
	{
		name: "octal spellings",
		doc:  "limits:\n  plain: 0777\n  zero_o: 0o777\n  plus: +0o777\n  minus: -0o777\n  quoted: \"0o777\"\n  tagged: !!str 0o777\n",
		want: `{"limits":{"minus":-511,"plain":511,"plus":511,"quoted":"0o777","tagged":"0o777","zero_o":511}}`,
	},
	{
		name: "timestamps",
		doc:  "stamps:\n  plain: 2024-01-02T03:04:05Z\n  quoted: '2024-01-02T03:04:05Z'\n",
		want: `{"stamps":{"plain":"2024-01-02T03:04:05Z","quoted":"2024-01-02T03:04:05Z"}}`,
	},
	{
		name: "nested sequences and mappings",
		doc:  "spec:\n  outer:\n    - risky: yes\n      level: 0o755\n    - risky: no\n      level: 0777\n",
		want: `{"spec":{"outer":[{"level":493,"risky":true},{"level":511,"risky":false}]}}`,
	},
	{
		name: "merge key",
		doc:  "base: &base\n  risky: yes\n  level: 0o700\nderived:\n  <<: *base\n  risky: no\n",
		want: `{"base":{"level":448,"risky":true},"derived":{"level":448,"risky":false}}`,
	},
	{
		name: "alias scalar",
		doc:  "text: &text hello\ncopy: *text\n",
		want: `{"copy":"hello","text":"hello"}`,
	},
	{
		name: "boolean words as keys",
		doc:  "flags:\n  on: 1\n  off: 2\n",
		want: `{"flags":{"false":2,"true":1}}`,
	},
}

// fileRootMergeCases are the merge and anchor shapes FileRoot has to resolve the
// same way: a merge key under a section, an explicit key overriding what the
// merge brought in, and an alias standing in for a scalar.
var fileRootMergeCases = []struct {
	name string
	doc  string
	want FileRoot
}{
	{
		name: "merge key into a section",
		doc:  "base: &base\n  http_addr: 127.0.0.1:6060\ngateway:\n  <<: *base\n  auth:\n    token: ${TOKEN}\n",
		want: FileRoot{Gateway: Gateway{HTTPAddr: "127.0.0.1:6060", Auth: GatewayAuth{Token: "${TOKEN}"}}},
	},
	{
		name: "explicit key overrides the merge",
		doc:  "gateway:\n  <<: {http_addr: 127.0.0.1:1111}\n  http_addr: 127.0.0.1:2222\n",
		want: FileRoot{Gateway: Gateway{HTTPAddr: "127.0.0.1:2222"}},
	},
	{
		name: "alias scalar",
		doc:  "tok: &t ${TOKEN}\ngateway:\n  auth:\n    token: *t\n",
		want: FileRoot{Gateway: Gateway{Auth: GatewayAuth{Token: "${TOKEN}"}}},
	},
}

// TestMarshalYAMLEmitsDeclarationOrder pins the two things the file format
// depends on besides the values: a section comes out where Root declares it,
// and a section with nothing to say is left out rather than written as `key: {}`.
func TestMarshalYAMLEmitsDeclarationOrder(t *testing.T) {
	r := Root{
		SandboxWorkspaceWrite: SandboxWorkspaceWrite{WritableRoots: []string{"/tmp/work"}},
		Gateway:               Gateway{HTTPAddr: "127.0.0.1:6060"},
		Agents:                AgentsSection{Definitions: map[string]AgentDefinition{"main": {Primary: true}}},
		LSP:                   LSPSection{MaxServers: 4},
	}
	b, err := yaml.Marshal(r)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	text := string(b)
	order := []string{"sandbox_workspace_write:", "gateway:", "agents:", "lsp:"}
	at := -1
	for _, key := range order {
		next := strings.Index(text, key)
		if next < 0 {
			t.Fatalf("section %q missing:\n%s", key, text)
		}
		if next < at {
			t.Fatalf("section %q came out of declaration order:\n%s", key, text)
		}
		at = next
	}
	for _, absent := range []string{"memories:", "compact:", "cron:", "hooks:", "peers:", "features:"} {
		if strings.Contains(text, absent) {
			t.Fatalf("empty section %q was written:\n%s", absent, text)
		}
	}
	if strings.Contains(text, "{}") {
		t.Fatalf("empty mapping written instead of being omitted:\n%s", text)
	}

	// Round-tripping keeps the values the order test set.
	var back Root
	if err := yaml.Unmarshal(b, &back); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if back.Gateway.HTTPAddr != "127.0.0.1:6060" || back.LSP.MaxServers != 4 {
		t.Fatalf("round trip lost a value: %#v", back)
	}
	if _, ok := back.Agents.Definitions["main"]; !ok {
		t.Fatalf("round trip lost the agent definition: %#v", back.Agents.Definitions)
	}
}

// TestYAMLScalarsKeepTheV2Answer requires the recorded answer of every shared
// case from the decoder the package uses now. The table's want values were
// produced by the YAML v2 package before the migration, and the same
// assertions were run against it then, so this is a before-and-after
// comparison rather than a test written after the change.
func TestYAMLScalarsKeepTheV2Answer(t *testing.T) {
	for _, tt := range yamlScalarCases {
		t.Run(tt.name, func(t *testing.T) {
			var doc yaml.Node
			if err := yaml.Unmarshal([]byte(tt.doc), &doc); err != nil {
				t.Fatalf("unmarshal document: %v", err)
			}
			normalizeYAMLScalars(&doc)
			var after interface{}
			if err := doc.Decode(&after); err != nil {
				t.Fatalf("decode document: %v", err)
			}
			afterJSON, err := json.Marshal(toJSONCompatibleValue(after))
			if err != nil {
				t.Fatalf("decode json: %v", err)
			}
			if string(afterJSON) != tt.want {
				t.Fatalf("decoded to %s, want the recorded %s", afterJSON, tt.want)
			}
		})
	}
}

// TestYAMLDuplicateKeyIsRefused records the one place the migration changes an
// answer on purpose: v2's non-strict decode kept the last value of a duplicated
// mapping key, and v3 refuses the document. Nothing may quietly deduplicate it
// back into the old result — the refusal is the documented behaviour.
func TestYAMLDuplicateKeyIsRefused(t *testing.T) {
	const doc = "a: 1\nb: 2\na: 3\n"

	// Refused at the free-form entry point and at a typed one.
	var free interface{}
	if err := yaml.Unmarshal([]byte(doc), &free); err == nil {
		t.Fatal("a duplicated key was accepted into a free-form value")
	}
	var typed FileRoot
	if err := yaml.Unmarshal([]byte("gateway:\n  http_addr: 127.0.0.1:1\ngateway:\n  http_addr: 127.0.0.1:2\n"), &typed); err == nil {
		t.Fatal("a duplicated key was accepted into a typed section")
	}
	// A merged key is not a duplicate: the merge itself and an explicit key
	// overriding what it brought in both stay accepted.
	var merged FileRoot
	if err := yaml.Unmarshal([]byte("gateway:\n  <<: {http_addr: 127.0.0.1:1111}\n  http_addr: 127.0.0.1:2222\n"), &merged); err != nil {
		t.Fatalf("a merged key was refused: %v", err)
	}
	if merged.Gateway.HTTPAddr != "127.0.0.1:2222" {
		t.Fatalf("the explicit key did not win over the merge: %#v", merged)
	}
}

// TestFileRootYAMLMergeAndAnchorRequiresTheRecordedAnswer resolves every
// documented merge and anchor shape and requires the FileRoot the YAML v2
// package read from it before the migration.
func TestFileRootYAMLMergeAndAnchorRequiresTheRecordedAnswer(t *testing.T) {
	for _, tt := range fileRootMergeCases {
		t.Run(tt.name, func(t *testing.T) {
			var got FileRoot
			if err := yaml.Unmarshal([]byte(tt.doc), &got); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("read %#v, want the recorded %#v", got, tt.want)
			}
		})
	}
}
