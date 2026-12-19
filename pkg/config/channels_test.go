package config

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// A stored channel section is read back with its kind defaults filled in, so a
// channel written by one surface renders the same everywhere.
func TestParseChannelsSectionJSONFillsDefaults(t *testing.T) {
	sec, err := ParseChannelsSectionJSON(`{"slack":{"enabled":true,"inbound_path":"/acme/slack"}}`)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if !sec.Slack.Enabled || sec.Slack.InboundPath != "/acme/slack" {
		t.Fatalf("slack = %+v", sec.Slack)
	}
	// A kind the section did not name still gets its own defaults, so reading
	// one channel does not depend on another having been set.
	if sec.Email.InboundPath != "/channels/email/inbound" {
		t.Fatalf("email default not filled: %q", sec.Email.InboundPath)
	}
}

// A stored section's secret field may still hold a ${VAR} reference (an
// operator's own, written by hand); reading it back resolves it from the
// process environment.
func TestParseChannelsSectionJSONResolvesEnvReferences(t *testing.T) {
	t.Setenv("FOREBRAIN_CH_ACME_TELEGRAM_BOT_TOKEN", "acme-secret")
	sec, err := ParseChannelsSectionJSON(`{"telegram":{"enabled":true,"bot_token":"${FOREBRAIN_CH_ACME_TELEGRAM_BOT_TOKEN}"}}`)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if got := sec.Telegram.BotToken; got != "acme-secret" {
		t.Fatalf("telegram token = %q", got)
	}
}

// MarshalChannelsSection round-trips a section unchanged, so a channel written
// from a section read back is the same channel.
func TestMarshalChannelsSectionRoundTrips(t *testing.T) {
	in := ChannelsSection{Telegram: Telegram{Enabled: true, BotToken: "plain-token"}}
	raw, err := MarshalChannelsSection(in)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	out, err := ParseChannelsSectionJSON(raw)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if out.Telegram.BotToken != "plain-token" || !out.Telegram.Enabled {
		t.Fatalf("round trip changed the section: %+v", out.Telegram)
	}
}

// Load still rejects a plaintext channel secret wherever it appears: the scan
// walks keys, not a fixed list of sections.
func TestLoadRejectsPlaintextSecretInsideAgentChannels(t *testing.T) {
	t.Setenv("FOREBRAIN_HOME", t.TempDir())
	path := filepath.Join(t.TempDir(), "forebrain.yaml")
	body := `
agents:
  definitions:
    main:
      channels:
        telegram:
          enabled: true
          bot_token: "1234:plaintext"
`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("expected a plaintext channel secret under an agent to be rejected")
	}
}

// A legacy primary-agent-level channels section is stripped from the file, with
// the original bytes kept in a backup, and the channels that were enabled are
// reported so the caller can warn that they stopped.
func TestMigrateLegacyAgentChannelsStripsAndReportsEnabled(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "forebrain.yaml")
	body := `agents:
  definitions:
    main:
      channels:
        telegram:
          enabled: true
        slack:
          enabled: false
    acme:
      primary: true
`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	mig, err := MigrateLegacyAgentChannels(path)
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if !mig.Removed {
		t.Fatal("expected the channels section to be removed")
	}
	if len(mig.Enabled) != 1 || mig.Enabled[0] != "telegram" {
		t.Fatalf("enabled = %v, want [telegram]", mig.Enabled)
	}
	if mig.Backup == "" {
		t.Fatal("expected a backup path")
	}
	backup, err := os.ReadFile(mig.Backup)
	if err != nil {
		t.Fatalf("read backup: %v", err)
	}
	if string(backup) != body {
		t.Fatalf("backup does not match the original file")
	}
	rewritten, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rewritten), "channels:") {
		t.Fatalf("channels section survived the rewrite:\n%s", rewritten)
	}

	// Idempotent: a second run finds nothing to remove.
	again, err := MigrateLegacyAgentChannels(path)
	if err != nil {
		t.Fatalf("second migrate: %v", err)
	}
	if again.Removed {
		t.Fatal("a second run removed something")
	}
}

// A configuration with no channels section is left byte for byte as it is.
func TestMigrateLegacyAgentChannelsLeavesCleanConfigAlone(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "forebrain.yaml")
	body := "agents:\n  definitions:\n    main: {}\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	mig, err := MigrateLegacyAgentChannels(path)
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if mig.Removed {
		t.Fatal("a clean config was reported as removed")
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != body {
		t.Fatalf("a clean config was rewritten:\n%s", after)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), ".bak-") {
			t.Fatalf("a clean config got a backup: %s", e.Name())
		}
	}
}

// A missing configuration is not an error: nothing to migrate.
func TestMigrateLegacyAgentChannelsMissingFile(t *testing.T) {
	mig, err := MigrateLegacyAgentChannels(filepath.Join(t.TempDir(), "absent.yaml"))
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if mig.Removed {
		t.Fatal("a missing file reported a removal")
	}
}

// A channel inbound path that names a control-plane endpoint is refused when
// the section is read, for every kind that carries one and whether the kind is
// enabled or not: a value stored while off must not turn into an exemption
// when someone switches it on.
func TestParseChannelsSectionJSONRejectsControlPlaneInboundPaths(t *testing.T) {
	fields := []struct {
		kind  string
		field string
		name  string
	}{
		{"webhook", "inbound_path", "webhook.inbound_path"},
		{"bluebubbles", "inbound_path", "bluebubbles.inbound_path"},
		{"sms", "inbound_path", "sms.inbound_path"},
		{"slack", "inbound_path", "slack.inbound_path"},
		{"email", "inbound_path", "email.inbound_path"},
		{"whatsapp", "inbound_path", "whatsapp.inbound_path"},
		{"wecom", "callback_path", "wecom.callback_path"},
		{"wecom_callback", "callback_path", "wecom_callback.callback_path"},
	}
	reserved := []string{
		"/api", "/api/config",
		"/v1", "/v1/chat/completions",
		"/ws/chat",
		"/internal", "/internal/v1/ws",
	}
	for _, f := range fields {
		for _, path := range reserved {
			for _, enabled := range []bool{true, false} {
				raw := fmt.Sprintf(`{"%s":{"enabled":%t,"%s":%q}}`, f.kind, enabled, f.field, path)
				_, err := ParseChannelsSectionJSON(raw)
				if err == nil {
					t.Fatalf("%s = %q (enabled=%t) was accepted", f.name, path, enabled)
				}
				if !strings.Contains(err.Error(), f.name) {
					t.Fatalf("error for %s does not name the field: %v", f.name, err)
				}
				if !strings.Contains(err.Error(), "reserved for control plane") {
					t.Fatalf("error for %s does not say why: %v", f.name, err)
				}
			}
		}
	}
}

// The reserved check matches on segment boundaries: a path merely starting
// with the same letters, or differing in case, is an ordinary channel path.
func TestInboundPathValidationChecksSegmentBoundaries(t *testing.T) {
	legal := []string{
		"/apiary", "/v1beta", "/ws/chatty", "/internal-tools", "/API/config",
		"/channels/webhook/inbound", "/channels/slack/inbound", "/hooks/acme",
	}
	for _, path := range legal {
		raw := fmt.Sprintf(`{"webhook":{"enabled":true,"inbound_path":%q}}`, path)
		if _, err := ParseChannelsSectionJSON(raw); err != nil {
			t.Fatalf("%q must stay a valid channel inbound path: %v", path, err)
		}
	}
}

// The check runs on the path the ${VAR} reference resolves to, so a stored
// reference cannot smuggle a control-plane path past the gate.
func TestInboundPathValidationRunsAfterEnvExpansion(t *testing.T) {
	t.Setenv("FOREBRAIN_CH_529_INBOUND_PATH", "/api/config")
	_, err := ParseChannelsSectionJSON(`{"webhook":{"enabled":true,"inbound_path":"${FOREBRAIN_CH_529_INBOUND_PATH}"}}`)
	if err == nil || !strings.Contains(err.Error(), "webhook.inbound_path") {
		t.Fatalf("an expanded control-plane path was not refused: %v", err)
	}
	t.Setenv("FOREBRAIN_CH_529_CUSTOM_PATH", "/hooks/acme")
	sec, err := ParseChannelsSectionJSON(`{"webhook":{"enabled":true,"inbound_path":"${FOREBRAIN_CH_529_CUSTOM_PATH}"}}`)
	if err != nil {
		t.Fatalf("an expanded custom path was refused: %v", err)
	}
	if sec.Webhook.InboundPath != "/hooks/acme" {
		t.Fatalf("expanded inbound path = %q", sec.Webhook.InboundPath)
	}
}

// ParseChannelKindJSON is the read path a bound channel takes, so it inherits
// the same refusal.
func TestParseChannelKindJSONInheritsInboundPathValidation(t *testing.T) {
	if _, err := ParseChannelKindJSON("webhook", `{"enabled":true,"inbound_path":"/api/config"}`); err == nil || !strings.Contains(err.Error(), "webhook.inbound_path") {
		t.Fatalf("a kind config naming a control-plane path was accepted: %v", err)
	}
	if _, err := ParseChannelKindJSON("slack", `{"enabled":false,"inbound_path":"/v1/hook"}`); err == nil || !strings.Contains(err.Error(), "slack.inbound_path") {
		t.Fatalf("a disabled kind config naming a control-plane path was accepted: %v", err)
	}
	sec, err := ParseChannelKindJSON("slack", `{"enabled":true,"inbound_path":"/hooks/slack"}`)
	if err != nil {
		t.Fatalf("a custom kind path was refused: %v", err)
	}
	if sec.Slack.InboundPath != "/hooks/slack" {
		t.Fatalf("slack inbound path = %q", sec.Slack.InboundPath)
	}
}

// A form for a channel nobody configured yet still has to offer its inputs:
// the field set is every key the kind declares, not only the ones that carry a
// default (which marshals with omitempty).
func TestChannelKindFieldsCarryEveryDeclaredKey(t *testing.T) {
	feishu := ChannelKindFields("feishu")
	for _, key := range []string{"enabled", "app_id", "app_secret", "domain", "connection_mode", "group_policy", "group_allow_from"} {
		if _, ok := feishu[key]; !ok {
			t.Fatalf("feishu fields are missing %q: %#v", key, feishu)
		}
	}
	// The defaults a kind carries survive beside the empty ones.
	if feishu["connection_mode"] == "" {
		t.Fatalf("feishu lost its default connection mode: %#v", feishu)
	}
	if _, ok := feishu["app_id"].(string); !ok {
		t.Fatalf("an unset text field is an empty string, got %#v", feishu["app_id"])
	}
	// Every kind in the set answers, and none of them answers with only
	// "enabled".
	kinds := []string{"telegram", "discord", "slack", "whatsapp", "signal", "mattermost", "matrix",
		"homeassistant", "email", "sms", "webhook", "bluebubbles", "wecom", "wecom_callback",
		"weixin", "feishu", "dingtalk", "qq"}
	for _, kind := range kinds {
		fields := ChannelKindFields(kind)
		if len(fields) < 2 {
			t.Fatalf("%s answers %#v, which a form cannot fill in", kind, fields)
		}
	}
	if len(ChannelKindFields("not-a-kind")) != 0 {
		t.Fatal("an unknown kind has no fields")
	}
}

// The sender policies of every gated channel carry a security default: the
// channels that only ever ran open, and the two newly gated ones, answer with
// the contract the inbound adapters rely on.
func TestNormalizeChannelsSenderPolicyDefaults(t *testing.T) {
	var sec ChannelsSection
	NormalizeChannels(&sec)
	if sec.Telegram.DmPolicy != "allowlist" || sec.Telegram.GroupPolicy != "allowlist" {
		t.Fatalf("telegram policies=%q/%q, want allowlist/allowlist", sec.Telegram.DmPolicy, sec.Telegram.GroupPolicy)
	}
	if sec.Discord.DmPolicy != "allowlist" || sec.Discord.GroupPolicy != "allowlist" {
		t.Fatalf("discord policies=%q/%q, want allowlist/allowlist", sec.Discord.DmPolicy, sec.Discord.GroupPolicy)
	}
	if sec.Feishu.GroupPolicy != "allowlist" {
		t.Fatalf("feishu group_policy=%q, want allowlist", sec.Feishu.GroupPolicy)
	}
	if sec.Dingtalk.DmPolicy != "open" || sec.Dingtalk.GroupPolicy != "open" {
		t.Fatalf("dingtalk policies=%q/%q, want open/open", sec.Dingtalk.DmPolicy, sec.Dingtalk.GroupPolicy)
	}
	if sec.Weixin.DmPolicy != "open" {
		t.Fatalf("weixin dm_policy=%q, want open", sec.Weixin.DmPolicy)
	}

	explicit := ChannelsSection{
		Telegram: Telegram{DmPolicy: " open ", GroupPolicy: " allowlist "},
		Discord:  Discord{DmPolicy: "open", GroupPolicy: "open"},
	}
	NormalizeChannels(&explicit)
	if explicit.Telegram.DmPolicy != "open" || explicit.Telegram.GroupPolicy != "allowlist" {
		t.Fatalf("explicit telegram policies=%q/%q", explicit.Telegram.DmPolicy, explicit.Telegram.GroupPolicy)
	}
	if explicit.Discord.DmPolicy != "open" || explicit.Discord.GroupPolicy != "open" {
		t.Fatalf("explicit discord policies were reset: %q/%q", explicit.Discord.DmPolicy, explicit.Discord.GroupPolicy)
	}
}

func TestChannelsSectionInboundAuthFieldsRoundTrip(t *testing.T) {
	in := ChannelsSection{
		Telegram: Telegram{Enabled: true, DmPolicy: "allowlist", GroupPolicy: "open", AllowFrom: []string{"tg-1"}, GroupAllowFrom: []string{"tg-2"}},
		Discord:  Discord{Enabled: true, DmPolicy: "allowlist", GroupPolicy: "open", AllowFrom: []string{"dc-1"}, GroupAllowFrom: []string{"dc-2"}},
		Feishu:   Feishu{GroupPolicy: "allowlist", GroupAllowFrom: []string{"fs-1"}},
		Dingtalk: Dingtalk{DmPolicy: "allowlist", GroupPolicy: "open", AllowFrom: []string{"dt-1"}, GroupAllowFrom: []string{"dt-2"}},
		QQ:       QQ{AllowFrom: []string{"qq-1"}},
		Weixin:   Weixin{DmPolicy: "allowlist", AllowFrom: []string{"wx-1"}},
		Email:    Email{WebhookSecret: "email-webhook-secret"},
		SMS:      SMS{WebhookURL: "https://example.test/sms/inbound"},
	}
	NormalizeChannels(&in)
	raw, err := MarshalChannelsSection(in)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	out, err := ParseChannelsSectionJSON(raw)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if !reflect.DeepEqual(out, in) {
		t.Fatalf("round trip changed the section:\nout=%+v\nin =%+v", out, in)
	}
}

func TestChannelKindFieldsCarryInboundAuthFields(t *testing.T) {
	telegram := ChannelKindFields("telegram")
	for _, key := range []string{"dm_policy", "group_policy", "allow_from", "group_allow_from"} {
		if _, ok := telegram[key]; !ok {
			t.Fatalf("telegram fields are missing %q: %#v", key, telegram)
		}
	}
	if telegram["dm_policy"] != "allowlist" || telegram["group_policy"] != "allowlist" {
		t.Fatalf("telegram fields lost the policy defaults: %#v", telegram)
	}
	discord := ChannelKindFields("discord")
	for _, key := range []string{"dm_policy", "group_policy", "allow_from", "group_allow_from"} {
		if _, ok := discord[key]; !ok {
			t.Fatalf("discord fields are missing %q: %#v", key, discord)
		}
	}
	if discord["dm_policy"] != "allowlist" || discord["group_policy"] != "allowlist" {
		t.Fatalf("discord fields lost the policy defaults: %#v", discord)
	}
	if _, ok := ChannelKindFields("email")["webhook_secret"]; !ok {
		t.Fatalf("email fields are missing webhook_secret: %#v", ChannelKindFields("email"))
	}
	if _, ok := ChannelKindFields("sms")["webhook_url"]; !ok {
		t.Fatalf("sms fields are missing webhook_url: %#v", ChannelKindFields("sms"))
	}
}
