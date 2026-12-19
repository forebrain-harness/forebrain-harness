package channel

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/testutil"
)

func TestFeishuNewIDStartStopAndRegister(t *testing.T) {
	f := NewFeishu(FeishuConfig{})
	if f == nil || f.ID() != "feishu" || f.httpClient == nil || f.httpClient.Timeout == 0 {
		t.Fatalf("feishu=%#v", f)
	}
	if err := f.Start(context.Background(), nil, &feishuBus{}); err != nil {
		t.Fatalf("default websocket Start error: %v", err)
	}
	if f.bridge == nil {
		t.Fatal("Start did not initialize websocket bridge")
	}
	if err := f.Stop(context.Background()); err != nil {
		t.Fatalf("Stop error: %v", err)
	}

	disabledMode := NewFeishu(FeishuConfig{ConnectionMode: "http"})
	if err := disabledMode.Start(context.Background(), nil, nil); err != nil {
		t.Fatalf("non-websocket Start error: %v", err)
	}
	if disabledMode.bridge != nil {
		t.Fatal("non-websocket mode should not initialize bridge")
	}
	if err := NewFeishu(FeishuConfig{}).Stop(context.Background()); err != nil {
		t.Fatalf("nil bridge Stop error: %v", err)
	}

}

func TestFeishuStartUsesLarkWebSocketURL(t *testing.T) {
	resetFeishuGlobals(t)
	feishuLarkWSURL = "ws://lark.test/ws"
	f := NewFeishu(FeishuConfig{Domain: " lark "})
	if err := f.Start(context.Background(), nil, nil); err != nil {
		t.Fatalf("Start error: %v", err)
	}
	if f.bridge == nil {
		t.Fatal("bridge was not initialized")
	}
}

func TestFeishuDeliverOutbound(t *testing.T) {
	resetFeishuGlobals(t)

	if err := NewFeishu(FeishuConfig{}).DeliverOutbound(context.Background(), Outbound{SessionID: " "}); err == nil {
		t.Fatal("expected invalid session error")
	}
	if err := NewFeishu(FeishuConfig{}).DeliverOutbound(context.Background(), Outbound{SessionID: "chat:c1"}); err == nil {
		t.Fatal("expected token error")
	}

	f := NewFeishu(FeishuConfig{})
	f.token = "tok"
	f.tokenExpires = time.Now().Add(time.Hour)
	feishuMarshalTextContent = func(any) ([]byte, error) { return nil, errors.New("content failed") }
	if err := f.DeliverOutbound(context.Background(), Outbound{SessionID: "chat:c1"}); err == nil {
		t.Fatal("expected content marshal error")
	}
	resetFeishuGlobals(t)

	f = NewFeishu(FeishuConfig{})
	f.token = "tok"
	f.tokenExpires = time.Now().Add(time.Hour)
	feishuMarshalSendBody = func(any) ([]byte, error) { return nil, errors.New("body failed") }
	if err := f.DeliverOutbound(context.Background(), Outbound{SessionID: "chat:c1"}); err == nil {
		t.Fatal("expected body marshal error")
	}
	resetFeishuGlobals(t)

	f = NewFeishu(FeishuConfig{})
	f.token = "tok"
	f.tokenExpires = time.Now().Add(time.Hour)
	feishuOpenAPIBase = "://bad"
	if err := f.DeliverOutbound(context.Background(), Outbound{SessionID: "chat:c1"}); err == nil {
		t.Fatal("expected request creation error")
	}
	resetFeishuGlobals(t)

	f = NewFeishu(FeishuConfig{})
	f.token = "tok"
	f.tokenExpires = time.Now().Add(time.Hour)
	feishuOpenAPIBase = "http://127.0.0.1:1"
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := f.DeliverOutbound(ctx, Outbound{SessionID: "chat:c1"}); err == nil {
		t.Fatal("expected client error")
	}
	resetFeishuGlobals(t)

	statusSrv := testutil.NewLocalServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		http.Error(rw, strings.Repeat("x", 2000), http.StatusBadGateway)
	}))
	defer statusSrv.Close()
	f = NewFeishu(FeishuConfig{})
	f.token = "tok"
	f.tokenExpires = time.Now().Add(time.Hour)
	feishuOpenAPIBase = statusSrv.URL
	err := f.DeliverOutbound(context.Background(), Outbound{SessionID: "chat:c1"})
	if err == nil || !strings.Contains(err.Error(), "feishu send status=502") || len(err.Error()) > 1150 {
		t.Fatalf("status error=%v", err)
	}
	resetFeishuGlobals(t)

	apiError := testutil.NewLocalServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(rw).Encode(map[string]any{"code": 999, "msg": "bad"})
	}))
	defer apiError.Close()
	f = NewFeishu(FeishuConfig{})
	f.token = "tok"
	f.tokenExpires = time.Now().Add(time.Hour)
	feishuOpenAPIBase = apiError.URL
	err = f.DeliverOutbound(context.Background(), Outbound{SessionID: "chat:c1"})
	if err == nil || !strings.Contains(err.Error(), "feishu send failed code=999") {
		t.Fatalf("api error=%v", err)
	}
	resetFeishuGlobals(t)

	badJSON := testutil.NewLocalServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		_, _ = rw.Write([]byte(`{`))
	}))
	defer badJSON.Close()
	f = NewFeishu(FeishuConfig{})
	f.token = "tok"
	f.tokenExpires = time.Now().Add(time.Hour)
	feishuOpenAPIBase = badJSON.URL
	if err := f.DeliverOutbound(context.Background(), Outbound{SessionID: "chat:c1"}); err != nil {
		t.Fatalf("decode errors are ignored, got %v", err)
	}
	resetFeishuGlobals(t)

	var gotPath, gotQuery, gotAuth, gotContentType string
	var gotBody map[string]string
	srv := testutil.NewLocalServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotQuery = r.URL.RawQuery
		gotAuth = r.Header.Get("Authorization")
		gotContentType = r.Header.Get("Content-Type")
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Fatalf("decode send body: %v", err)
		}
		_ = json.NewEncoder(rw).Encode(map[string]int{"code": 0})
	}))
	defer srv.Close()
	f = NewFeishu(FeishuConfig{Domain: "lark"})
	f.token = "tok"
	f.tokenExpires = time.Now().Add(time.Hour)
	feishuLarkOpenAPIBase = srv.URL
	if err := f.DeliverOutbound(context.Background(), Outbound{SessionID: " chat:c1 ", Text: " hi "}); err != nil {
		t.Fatalf("DeliverOutbound error: %v", err)
	}
	if gotPath != "/im/v1/messages" || gotQuery != "receive_id_type=chat_id" || gotAuth != "Bearer tok" || gotContentType != "application/json" {
		t.Fatalf("path=%q query=%q auth=%q contentType=%q", gotPath, gotQuery, gotAuth, gotContentType)
	}
	if gotBody["receive_id"] != "c1" || gotBody["msg_type"] != "text" || gotBody["content"] != `{"text":"hi"}` {
		t.Fatalf("body=%v", gotBody)
	}
}

func TestFeishuResolveHandshake(t *testing.T) {
	resetFeishuGlobals(t)

	if _, err := NewFeishu(FeishuConfig{}).resolveHandshake(context.Background()); err == nil {
		t.Fatal("expected missing credentials error")
	}
	feishuPostJSON = func(context.Context, string, any, any) error {
		return errors.New("post failed")
	}
	if _, err := NewFeishu(FeishuConfig{AppID: "id", AppSecret: "secret"}).resolveHandshake(context.Background()); err == nil {
		t.Fatal("expected post error")
	}

	feishuPostJSON = func(context.Context, string, any, any) error {
		return nil
	}
	if _, err := NewFeishu(FeishuConfig{AppID: "id", AppSecret: "secret"}).resolveHandshake(context.Background()); err == nil {
		t.Fatal("expected token response error")
	}

	feishuPostJSON = func(_ context.Context, gotURL string, body any, out any) error {
		if gotURL != feishuLarkOpenAPIBase+"/auth/v3/tenant_access_token/internal" {
			t.Fatalf("token url=%q", gotURL)
		}
		req := body.(map[string]string)
		if req["app_id"] != "id" || req["app_secret"] != "secret" {
			t.Fatalf("token body=%v", req)
		}
		target := out.(*struct {
			Code              int    `json:"code"`
			Msg               string `json:"msg"`
			TenantAccessToken string `json:"tenant_access_token"`
		})
		target.Code = 0
		target.TenantAccessToken = " tenant "
		return nil
	}
	hs, err := NewFeishu(FeishuConfig{AppID: "id", AppSecret: "secret", Domain: "lark"}).resolveHandshake(context.Background())
	if err != nil {
		t.Fatalf("resolveHandshake error: %v", err)
	}
	if hs.WSURL != feishuLarkWSURL || hs.Header.Get("Authorization") != "Bearer tenant" {
		t.Fatalf("handshake=%+v", hs)
	}
}

func TestFeishuGetTenantToken(t *testing.T) {
	resetFeishuGlobals(t)

	f := NewFeishu(FeishuConfig{})
	f.token = " cached "
	f.tokenExpires = time.Now().Add(time.Hour)
	token, err := f.getTenantToken(context.Background())
	if err != nil || token != " cached " {
		t.Fatalf("cached token=%q err=%v", token, err)
	}

	if _, err := NewFeishu(FeishuConfig{}).getTenantToken(context.Background()); err == nil {
		t.Fatal("expected missing credentials error")
	}
	feishuPostJSON = func(context.Context, string, any, any) error {
		return errors.New("post failed")
	}
	if _, err := NewFeishu(FeishuConfig{AppID: "id", AppSecret: "secret"}).getTenantToken(context.Background()); err == nil {
		t.Fatal("expected post error")
	}
	feishuPostJSON = func(context.Context, string, any, any) error {
		return nil
	}
	if _, err := NewFeishu(FeishuConfig{AppID: "id", AppSecret: "secret"}).getTenantToken(context.Background()); err == nil {
		t.Fatal("expected response error")
	}

	feishuPostJSON = func(_ context.Context, gotURL string, body any, out any) error {
		if gotURL != feishuOpenAPIBase+"/auth/v3/tenant_access_token/internal" {
			t.Fatalf("token url=%q", gotURL)
		}
		req := body.(map[string]string)
		if req["app_id"] != "id" || req["app_secret"] != "secret" {
			t.Fatalf("token body=%v", req)
		}
		target := out.(*struct {
			Code              int    `json:"code"`
			Msg               string `json:"msg"`
			TenantAccessToken string `json:"tenant_access_token"`
			Expire            int64  `json:"expire"`
		})
		target.Code = 0
		target.TenantAccessToken = " fresh "
		target.Expire = 120
		return nil
	}
	f = NewFeishu(FeishuConfig{AppID: "id", AppSecret: "secret"})
	token, err = f.getTenantToken(context.Background())
	if err != nil || token != "fresh" || f.token != "fresh" || time.Until(f.tokenExpires) <= time.Minute {
		t.Fatalf("fresh token=%q cached=%q expires=%v err=%v", token, f.token, f.tokenExpires, err)
	}

	feishuPostJSON = func(_ context.Context, gotURL string, _ any, out any) error {
		if gotURL != feishuLarkOpenAPIBase+"/auth/v3/tenant_access_token/internal" {
			t.Fatalf("lark token url=%q", gotURL)
		}
		target := out.(*struct {
			Code              int    `json:"code"`
			Msg               string `json:"msg"`
			TenantAccessToken string `json:"tenant_access_token"`
			Expire            int64  `json:"expire"`
		})
		target.TenantAccessToken = "lark-token"
		return nil
	}
	token, err = NewFeishu(FeishuConfig{AppID: "id", AppSecret: "secret", Domain: "lark"}).getTenantToken(context.Background())
	if err != nil || token != "lark-token" {
		t.Fatalf("lark token=%q err=%v", token, err)
	}
}

func TestFeishuParseFeishuSession(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{in: " chat:c1 ", want: "c1"},
		{in: "open_id:u1", want: "open_id"},
		{in: "c1", want: "c1"},
		{in: " ", want: ""},
	}
	for _, tt := range tests {
		if got := parseFeishuSession(tt.in); got != tt.want {
			t.Fatalf("parseFeishuSession(%q)=%q want %q", tt.in, got, tt.want)
		}
	}
}

// A Feishu frame carries the sender inside event.sender.sender_id.open_id and
// the conversation kind in event.message.chat_type. p2p needs a sender and has
// no DM policy; group messages run the group policy, defaulting to allowlist.
func TestFeishuUnauthorizedSenderIsNotPublished(t *testing.T) {
	payload := func(senderOpenID, chatType string) string {
		raw, err := json.Marshal(map[string]any{
			"schema": "2.0",
			"header": map[string]any{"event_type": "im.message.receive_v1"},
			"event": map[string]any{
				"sender": map[string]any{"sender_id": map[string]any{"open_id": senderOpenID}},
				"message": map[string]any{
					"chat_id":      "oc_chat",
					"chat_type":    chatType,
					"message_type": "text",
					"content":      `{"text":"hi"}`,
				},
			},
		})
		if err != nil {
			t.Fatalf("marshal fixture: %v", err)
		}
		return string(raw)
	}
	tests := []struct {
		name       string
		cfg        FeishuConfig
		frames     []string
		wantEvents int
	}{
		{name: "p2p admits identified sender", cfg: FeishuConfig{}, frames: []string{payload("ou_1", "p2p")}, wantEvents: 1},
		{name: "p2p rejects missing sender", cfg: FeishuConfig{}, frames: []string{payload("", "p2p")}, wantEvents: 0},
		{name: "group default rejects sender", cfg: FeishuConfig{}, frames: []string{payload("ou_1", "group")}, wantEvents: 0},
		{name: "group allowlist admits listed sender", cfg: FeishuConfig{GroupAllowFrom: []string{"ou_1"}}, frames: []string{payload("ou_1", "group")}, wantEvents: 1},
		{name: "group allowlist rejects unlisted sender", cfg: FeishuConfig{GroupAllowFrom: []string{"ou_1"}}, frames: []string{payload("ou_2", "group")}, wantEvents: 0},
		{name: "group open admits any sender", cfg: FeishuConfig{GroupPolicy: "open"}, frames: []string{payload("ou_9", "group")}, wantEvents: 1},
		{name: "unknown chat type rejected", cfg: FeishuConfig{GroupPolicy: "open"}, frames: []string{payload("ou_1", "topic")}, wantEvents: 0},
		{name: "missing chat type rejected", cfg: FeishuConfig{GroupPolicy: "open"}, frames: []string{payload("ou_1", "")}, wantEvents: 0},
		{name: "malformed json rejected", cfg: FeishuConfig{GroupPolicy: "open"}, frames: []string{`{"event":`}, wantEvents: 0},
		{name: "missing event rejected", cfg: FeishuConfig{GroupPolicy: "open"}, frames: []string{`{"header":{}}`}, wantEvents: 0},
		{name: "denied frame keeps reading", cfg: FeishuConfig{GroupAllowFrom: []string{"ou_ok"}}, frames: []string{payload("ou_bad", "group"), payload("ou_ok", "group")}, wantEvents: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := NewFeishu(tt.cfg)
			events := consumeWSFrames(t, f.bridgeConfig(), tt.frames...)
			if len(events) != tt.wantEvents {
				t.Fatalf("events=%+v, want %d", events, tt.wantEvents)
			}
			if tt.wantEvents == 1 && events[0].ChannelID != "feishu" {
				t.Fatalf("event=%+v", events[0])
			}
		})
	}
}

func resetFeishuGlobals(t *testing.T) {
	t.Helper()
	feishuOpenAPIBase = "https://open.feishu.cn/open-apis"
	feishuLarkOpenAPIBase = "https://open.larksuite.com/open-apis"
	feishuWSURL = "wss://open.feishu.cn/open-apis/ws/v1"
	feishuLarkWSURL = "wss://open.larksuite.com/open-apis/ws/v1"
	feishuPostJSON = func(context.Context, string, any, any) error {
		return errors.New("unexpected feishuPostJSON call")
	}
	feishuMarshalTextContent = json.Marshal
	feishuMarshalSendBody = json.Marshal
	t.Cleanup(func() {
		feishuOpenAPIBase = "https://open.feishu.cn/open-apis"
		feishuLarkOpenAPIBase = "https://open.larksuite.com/open-apis"
		feishuWSURL = "wss://open.feishu.cn/open-apis/ws/v1"
		feishuLarkWSURL = "wss://open.larksuite.com/open-apis/ws/v1"
		feishuPostJSON = func(context.Context, string, any, any) error {
			return errors.New("unexpected feishuPostJSON call")
		}
		feishuMarshalTextContent = json.Marshal
		feishuMarshalSendBody = json.Marshal
	})
}

type feishuBus struct {
	events []Inbound
	err    error
}

func (b *feishuBus) PublishInbound(_ context.Context, m Inbound) error {
	b.events = append(b.events, m)
	return b.err
}
