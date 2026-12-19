package config

import (
	"strings"
	"testing"
)

// A settings screen must be able to show that a secret is set without being
// able to read it, and to send the form back without wiping it.
func TestRedactSecretsRoundTripsThroughASettingsForm(t *testing.T) {
	section := ChannelsSection{
		Telegram: Telegram{Enabled: true, BotToken: "real-token"},
		Slack:    Slack{Enabled: true, InboundPath: "/slack"},
	}
	RedactSecrets(&section)
	if section.Telegram.BotToken != RedactedSecretPlaceholder {
		t.Fatalf("a set secret must be hidden, got %q", section.Telegram.BotToken)
	}
	if section.Slack.BotToken != "" {
		t.Fatalf("an unset secret must stay empty so the screen can tell them apart, got %q", section.Slack.BotToken)
	}
	if section.Slack.InboundPath != "/slack" || !section.Telegram.Enabled {
		t.Fatalf("redaction must leave non-secret settings alone: %#v", section)
	}

	ClearRedactedSecrets(&section)
	if section.Telegram.BotToken != "" {
		t.Fatalf("a returned placeholder must become empty so the saved file keeps its own value, got %q", section.Telegram.BotToken)
	}
}

// A secret nested in a slice inside a map value is the shape the walker has to
// reach for the settings screens to be safe: an agent's own MCP server carries
// the OAuth token the server was signed in with.
func TestRedactSecretsReachesNestedSettingsInsideAgentDefinitions(t *testing.T) {
	root := Root{Agents: AgentsSection{Definitions: map[string]AgentDefinition{
		"main": {Primary: true, MCPServers: []MCPServerConfig{{
			Name:  "linear",
			OAuth: MCPOAuthConfig{AccessToken: "tok-live"},
		}}},
	}}}
	RedactSecrets(&root)
	if got := root.Agents.Definitions["main"].MCPServers[0].OAuth.AccessToken; got != RedactedSecretPlaceholder {
		t.Fatalf("oauth token = %q, want it hidden", got)
	}
	if got := root.Agents.Definitions["main"].MCPServers[0].Name; got != "linear" {
		t.Fatalf("the server name must survive redaction, got %q", got)
	}
}

// A YAML 1.1 boolean word under a secret-like key is a value the scan must
// judge, not a string it skips: `api_key: on` reads as the bool true, which is
// neither a ${ENV_NAME} reference nor an empty value, so the file is refused.
// Quoting it makes it the string "on", which the same rule refuses too — both
// answers stay what they were, and the error names the key.
func TestSecretScanYAML1_1BooleanUnderASecretKey(t *testing.T) {
	cases := map[string]string{
		"plain on":    "mcp_servers:\n  - name: srv\n    env:\n      api_key: on\n",
		"plain off":   "mcp_servers:\n  - name: srv\n    env:\n      api_key: off\n",
		"quoted on":   "mcp_servers:\n  - name: srv\n    env:\n      api_key: \"on\"\n",
		"quoted off":  "mcp_servers:\n  - name: srv\n    env:\n      api_key: 'off'\n",
		"plain yes":   "mcp_servers:\n  - name: srv\n    env:\n      api_key: yes\n",
		"quoted true": "mcp_servers:\n  - name: srv\n    env:\n      api_key: \"true\"\n",
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			err := rejectPlaintextConfigSecrets("mcp.yaml", []byte(body))
			if err == nil {
				t.Fatalf("the scan accepted %q", body)
			}
			if !strings.Contains(err.Error(), "mcp_servers.[0].env.api_key") {
				t.Fatalf("error = %v, want it to name the key path", err)
			}
		})
	}
	// The same words outside a secret-like key are values like any other.
	if err := rejectPlaintextConfigSecrets("mcp.yaml", []byte("mcp_servers:\n  - name: srv\n    env:\n      enabled: on\n")); err != nil {
		t.Fatalf("a non-secret boolean was refused: %v", err)
	}
}

// The scan must reach a secret-like key through a mapping nested in a sequence
// nested in a mapping, whichever Go type the decoder chose for the mapping:
// the string-keyed map is what the newer decoder produces, and a scan that only
// walks map[interface{}]interface{} would skip the substring silently.
func TestSecretScanReachesNestedMappingsOfBothTypes(t *testing.T) {
	nested := func(apiKey any) map[string]any {
		return map[string]any{
			"mcp_servers": []any{
				map[string]any{
					"name": "srv",
					"env": map[string]any{
						"api_key": apiKey,
					},
				},
			},
		}
	}
	stringKeyed := func(v any) any { return v }
	interfaceKeyed := func(v any) any {
		var convert func(any) any
		convert = func(in any) any {
			switch x := in.(type) {
			case map[string]any:
				out := make(map[any]any, len(x))
				for k, val := range x {
					out[k] = convert(val)
				}
				return out
			case []any:
				out := make([]any, len(x))
				for i := range x {
					out[i] = convert(x[i])
				}
				return out
			default:
				return x
			}
		}
		return convert(v)
	}

	for name, keyed := range map[string]func(any) any{
		"string-keyed map":    stringKeyed,
		"interface-keyed map": interfaceKeyed,
	} {
		t.Run(name+"/rejects a plaintext value", func(t *testing.T) {
			err := scanPlaintextConfigSecrets("mcp.yaml", nil, keyed(nested(123)))
			if err == nil || !strings.Contains(err.Error(), "mcp_servers.[0].env.api_key") {
				t.Fatalf("scan error = %v, want a refusal naming the nested key", err)
			}
		})
		t.Run(name+"/accepts an env reference", func(t *testing.T) {
			if err := scanPlaintextConfigSecrets("mcp.yaml", nil, keyed(nested("${SRV_API_KEY}"))); err != nil {
				t.Fatalf("a ${ENV_NAME} reference was refused: %v", err)
			}
		})
		t.Run(name+"/accepts an empty value", func(t *testing.T) {
			if err := scanPlaintextConfigSecrets("mcp.yaml", nil, keyed(nested(""))); err != nil {
				t.Fatalf("an empty secret was refused: %v", err)
			}
		})
	}
}
