package channel

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"testing"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
)

// Every policy a channel section carries has to reach the adapter that
// enforces it; a field dropped at this boundary silently disables the check.
func TestBuildProjectChannelCarriesInboundPolicies(t *testing.T) {
	sec := appcfg.ChannelsSection{
		Telegram: appcfg.Telegram{Enabled: true, BotToken: "tg-token", DmPolicy: "open", GroupPolicy: "allowlist", AllowFrom: []string{"tg-dm"}, GroupAllowFrom: []string{"tg-group"}},
		Discord:  appcfg.Discord{Enabled: true, BotToken: "dc-token", DmPolicy: "allowlist", GroupPolicy: "open", AllowFrom: []string{"dc-dm"}, GroupAllowFrom: []string{"dc-group"}},
		Feishu:   appcfg.Feishu{Enabled: true, AppID: "id", AppSecret: "sec", GroupPolicy: "allowlist", GroupAllowFrom: []string{"fs-group"}},
		Dingtalk: appcfg.Dingtalk{Enabled: true, ClientID: "id", ClientSecret: "sec", DmPolicy: "open", GroupPolicy: "allowlist", AllowFrom: []string{"dt-dm"}, GroupAllowFrom: []string{"dt-group"}},
		QQ:       appcfg.QQ{Enabled: true, AppID: "id", ClientSecret: "sec", AllowFrom: []string{"qq-user"}},
		Weixin:   appcfg.Weixin{Enabled: true, Token: "tok", DmPolicy: "allowlist", AllowFrom: []string{"wx-user"}},
		Email:    appcfg.Email{Enabled: true, InboundPath: "/email", WebhookSecret: "email-webhook-secret"},
		SMS:      appcfg.SMS{Enabled: true, InboundPath: "/sms", Token: "twilio-token", WebhookURL: "https://example.test/sms/inbound"},
	}

	tg := BuildProjectChannel("telegram", sec, "").(*Telegram)
	if tg.cfg.DmPolicy != "open" || tg.cfg.GroupPolicy != "allowlist" ||
		!reflect.DeepEqual(tg.cfg.AllowFrom, []string{"tg-dm"}) || !reflect.DeepEqual(tg.cfg.GroupAllowFrom, []string{"tg-group"}) {
		t.Fatalf("telegram cfg=%+v", tg.cfg)
	}
	dc := BuildProjectChannel("discord", sec, "").(*Discord)
	if dc.cfg.DmPolicy != "allowlist" || dc.cfg.GroupPolicy != "open" ||
		!reflect.DeepEqual(dc.cfg.AllowFrom, []string{"dc-dm"}) || !reflect.DeepEqual(dc.cfg.GroupAllowFrom, []string{"dc-group"}) {
		t.Fatalf("discord cfg=%+v", dc.cfg)
	}
	fs := BuildProjectChannel("feishu", sec, "").(*Feishu)
	if fs.cfg.GroupPolicy != "allowlist" || !reflect.DeepEqual(fs.cfg.GroupAllowFrom, []string{"fs-group"}) {
		t.Fatalf("feishu cfg=%+v", fs.cfg)
	}
	dt := BuildProjectChannel("dingtalk", sec, "").(*Dingtalk)
	if dt.cfg.DmPolicy != "open" || dt.cfg.GroupPolicy != "allowlist" ||
		!reflect.DeepEqual(dt.cfg.AllowFrom, []string{"dt-dm"}) || !reflect.DeepEqual(dt.cfg.GroupAllowFrom, []string{"dt-group"}) {
		t.Fatalf("dingtalk cfg=%+v", dt.cfg)
	}
	qq := BuildProjectChannel("qq", sec, "").(*QQ)
	if !reflect.DeepEqual(qq.cfg.AllowFrom, []string{"qq-user"}) {
		t.Fatalf("qq cfg=%+v", qq.cfg)
	}
	wx := BuildProjectChannel("weixin", sec, "").(*Weixin)
	if wx.cfg.DmPolicy != "allowlist" || !reflect.DeepEqual(wx.cfg.AllowFrom, []string{"wx-user"}) {
		t.Fatalf("weixin cfg=%+v", wx.cfg)
	}
	em := BuildProjectChannel("email", sec, "").(*Email)
	if em.cfg.WebhookSecret != "email-webhook-secret" {
		t.Fatalf("email cfg=%+v", em.cfg)
	}
	sms := BuildProjectChannel("sms", sec, "").(*SMS)
	if sms.cfg.WebhookURL != "https://example.test/sms/inbound" {
		t.Fatalf("sms cfg=%+v", sms.cfg)
	}

	// A section that never set a policy still gets the documented defaults at
	// construction, so direct construction and production agree.
	def := appcfg.ChannelsSection{}
	if got := BuildProjectChannel("telegram", def, "").(*Telegram); got.cfg.DmPolicy != "allowlist" || got.cfg.GroupPolicy != "allowlist" {
		t.Fatalf("telegram defaults=%q/%q", got.cfg.DmPolicy, got.cfg.GroupPolicy)
	}
	if got := BuildProjectChannel("discord", def, "").(*Discord); got.cfg.DmPolicy != "allowlist" || got.cfg.GroupPolicy != "allowlist" {
		t.Fatalf("discord defaults=%q/%q", got.cfg.DmPolicy, got.cfg.GroupPolicy)
	}
	if got := BuildProjectChannel("feishu", def, "").(*Feishu); got.cfg.GroupPolicy != "allowlist" {
		t.Fatalf("feishu default group_policy=%q", got.cfg.GroupPolicy)
	}
	if got := BuildProjectChannel("dingtalk", def, "").(*Dingtalk); got.cfg.DmPolicy != "open" || got.cfg.GroupPolicy != "open" {
		t.Fatalf("dingtalk defaults=%q/%q", got.cfg.DmPolicy, got.cfg.GroupPolicy)
	}
	if got := BuildProjectChannel("weixin", def, "").(*Weixin); got.cfg.DmPolicy != "open" {
		t.Fatalf("weixin default dm_policy=%q", got.cfg.DmPolicy)
	}
}

func TestRegistryBindStartsHandlersAndRoutes(t *testing.T) {
	t.Parallel()
	r := NewRegistry()
	if got := r.All(); got != nil {
		t.Fatalf("expected nil slice, got %#v", got)
	}
	h := &stubHandler{id: "x", route: "/channels/x/inbound"}
	if err := r.Bind(context.Background(), "main", []Handler{h}, nil); err != nil {
		t.Fatalf("bind: %v", err)
	}
	all := r.All()
	if len(all) != 1 || all[0].ID() != "x" {
		t.Fatalf("unexpected registry contents: %#v", all)
	}
	if r.AgentID() != "main" {
		t.Fatalf("agent = %q, want main", r.AgentID())
	}
	if _, ok := r.Route(http.MethodPost, "/channels/x/inbound"); !ok {
		t.Fatal("route mounted by the bound channel is not reachable")
	}
	// Method and path both take part in the lookup.
	if _, ok := r.Route(http.MethodGet, "/channels/x/inbound"); ok {
		t.Fatal("route matched on the wrong method")
	}
}

// Binding a new primary agent's channels must retire the previous agent's
// completely: its handlers stopped and its endpoints gone. Anything left
// running would keep delivering another tenant's messages into this one.
func TestRegistryBindRetiresThePreviousAgentsChannels(t *testing.T) {
	t.Parallel()
	r := NewRegistry()
	old := &stubHandler{id: "old", route: "/channels/old/inbound"}
	if err := r.Bind(context.Background(), "main", []Handler{old}, nil); err != nil {
		t.Fatalf("bind main: %v", err)
	}
	next := &stubHandler{id: "next", route: "/channels/next/inbound"}
	if err := r.Bind(context.Background(), "acme", []Handler{next}, nil); err != nil {
		t.Fatalf("bind acme: %v", err)
	}

	if !old.stopped {
		t.Error("previous agent's handler was not stopped")
	}
	if _, ok := r.Route(http.MethodPost, "/channels/old/inbound"); ok {
		t.Error("previous agent's inbound route is still mounted")
	}
	if _, ok := r.Route(http.MethodPost, "/channels/next/inbound"); !ok {
		t.Error("new agent's inbound route is not mounted")
	}
	all := r.All()
	if len(all) != 1 || all[0].ID() != "next" {
		t.Fatalf("handlers after rebind = %#v, want only the new agent's", all)
	}
	if r.AgentID() != "acme" {
		t.Fatalf("agent = %q, want acme", r.AgentID())
	}
}

// One channel that cannot start (a rejected token, an unreachable bridge) must
// not take the agent's other channels down with it.
func TestRegistryBindReportsStartFailuresAndKeepsTheRest(t *testing.T) {
	t.Parallel()
	r := NewRegistry()
	bad := &stubHandler{id: "bad", startErr: errors.New("bad token")}
	good := &stubHandler{id: "good", route: "/channels/good/inbound"}

	err := r.Bind(context.Background(), "main", []Handler{bad, good}, nil)
	if err == nil {
		t.Fatal("expected the failing channel to be reported")
	}
	all := r.All()
	if len(all) != 1 || all[0].ID() != "good" {
		t.Fatalf("handlers = %#v, want only the channel that started", all)
	}
	if _, ok := r.Route(http.MethodPost, "/channels/good/inbound"); !ok {
		t.Error("healthy channel's route is missing")
	}
}

func TestRegistryStopClearsEverything(t *testing.T) {
	t.Parallel()
	r := NewRegistry()
	h := &stubHandler{id: "x", route: "/channels/x/inbound"}
	if err := r.Bind(context.Background(), "main", []Handler{h}, nil); err != nil {
		t.Fatalf("bind: %v", err)
	}
	if err := r.Stop(context.Background()); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if !h.stopped {
		t.Error("handler was not stopped")
	}
	if r.All() != nil || r.AgentID() != "" {
		t.Fatalf("registry still bound: handlers=%#v agent=%q", r.All(), r.AgentID())
	}
	if _, ok := r.Route(http.MethodPost, "/channels/x/inbound"); ok {
		t.Error("route survived Stop")
	}
}

type stubHandler struct {
	id       string
	route    string
	startErr error
	stopped  bool
}

func (s *stubHandler) ID() string { return s.id }

func (s *stubHandler) Start(_ context.Context, add RouteAdder, _ Bus) error {
	if s.startErr != nil {
		return s.startErr
	}
	if s.route != "" && add != nil {
		add(http.MethodPost, s.route, func(http.ResponseWriter, *http.Request) {})
	}
	return nil
}

func (s *stubHandler) Stop(context.Context) error {
	s.stopped = true
	return nil
}

func TestChannelTypeAlias(t *testing.T) {
	t.Parallel()
	var _ Channel = &stubHandler{id: "x"}
	var _ Handler = &stubHandler{id: "x"}
	var _ RouteAdder = func(string, string, http.HandlerFunc) {}
}
