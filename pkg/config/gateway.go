// Gateway auth and secret settings.
package config

import (
	"strings"
)

// WebhookInboundPaths lists the inbound endpoints one channel section mounts.
// The control-plane middleware exempts these from its auth because the
// endpoints authenticate their caller themselves (signature, channel token).
func WebhookInboundPaths(ch ChannelsSection) []string {
	var out []string
	add := func(enabled bool, p string) {
		if !enabled {
			return
		}
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		out = append(out, p)
	}
	add(ch.Webhook.Enabled, ch.Webhook.InboundPath)
	add(ch.BlueBubbles.Enabled, ch.BlueBubbles.InboundPath)
	add(ch.SMS.Enabled, ch.SMS.InboundPath)
	add(ch.Slack.Enabled, ch.Slack.InboundPath)
	add(ch.Email.Enabled, ch.Email.InboundPath)
	add(ch.WhatsApp.Enabled, ch.WhatsApp.InboundPath)
	add(ch.WeCom.Enabled, ch.WeCom.CallbackPath)
	add(ch.WeComCallback.Enabled, ch.WeComCallback.CallbackPath)
	return out
}

// controlPlaneReservedPath reports whether path names a control-plane endpoint
// or lives in a namespace the control plane owns. Such a path can never be a
// channel's inbound endpoint: the middleware exempts inbound paths from its
// auth, so a channel claiming one would open the control plane instead.
//
// It matches on segment boundaries only — /apiary is not /api — and is
// case-sensitive, the way the HTTP router is.
func controlPlaneReservedPath(path string) bool {
	p := strings.TrimSpace(path)
	if p == "" {
		return false
	}
	return p == "/api" || strings.HasPrefix(p, "/api/") ||
		p == "/v1" || strings.HasPrefix(p, "/v1/") ||
		p == "/ws/chat" ||
		p == "/ws/openclaw" || strings.HasPrefix(p, "/ws/openclaw/") ||
		p == "/internal" || strings.HasPrefix(p, "/internal/")
}

// GatewayOpenclawOwnsPath reports whether path is one of the OpenClaw
// compatibility endpoints for gw (the configured WS upgrade path, or an HTTP
// fs endpoint under its TrimSuffix prefix). Reserved from channel inbound
// paths and never anonymously readable.
func GatewayOpenclawOwnsPath(gw Gateway, path string) bool {
	p := strings.TrimSpace(path)
	if p == "" {
		return false
	}
	if p == gw.EffectiveOpenclawPath() {
		return true
	}
	fsBase := gw.OpenclawFSPathPrefix() + "/api/workspace/fs"
	return p == fsBase || strings.HasPrefix(p, fsBase+"/")
}

// GatewayRateLimitExemptPath reports whether path skips the stranger IP rate
// limiter. The OpenClaw WS handshake carries no header credential — its token
// rides in the connect frame — and Java opens short connections from one
// backend IP for every user, which would otherwise trip 40 r/s. Only the WS
// upgrade path is exempt, and only while the switch is on: HTTP fs calls carry
// a Bearer header and are already exempt through requestAuthorized, and
// authentication itself is never skipped here.
func GatewayRateLimitExemptPath(gw Gateway, path string) bool {
	if !gw.EffectiveOpenclawCompat() {
		return false
	}
	return strings.TrimSpace(path) == gw.EffectiveOpenclawPath()
}

// GatewayControlPlaneAuthExemptPath reports whether a request may skip
// control-plane auth. Beyond the health probes, the exempt set is the inbound
// webhook paths of the active agent's project channels — those endpoints
// authenticate their caller themselves, and only the active agent's channels
// are mounted, so naming the agent's channels here keeps the exemption and the
// routing table describing the same set of paths.
func GatewayControlPlaneAuthExemptPath(path string, channels []ChannelsSection) bool {
	p := strings.TrimSpace(path)
	// A control-plane path is never exempt, whatever the channel sections say.
	// The load-time validator refuses such a channel already; this keeps the
	// security boundary itself from trusting that every section was parsed.
	if controlPlaneReservedPath(p) {
		return false
	}
	if p == "/health" || p == "/healthz" || p == "/readyz" {
		return true
	}
	if strings.HasPrefix(p, "/channels/") && strings.HasSuffix(p, "/health") {
		return true
	}
	for _, ch := range channels {
		for _, x := range WebhookInboundPaths(ch) {
			if p == strings.TrimSpace(x) {
				return true
			}
		}
	}
	return false
}

func GatewayAllowsAnonymousGET(path string) bool {
	p := strings.TrimSpace(path)
	if p == "" {
		return false
	}
	if p == "/ws/chat" || p == "/ws/openclaw" || strings.HasPrefix(p, "/ws/openclaw/") {
		return false
	}
	if strings.HasPrefix(p, "/api") || strings.HasPrefix(p, "/v1") {
		return false
	}
	return true
}
