package channel

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

type FeishuConfig struct {
	Enabled        bool
	AppID          string
	AppSecret      string
	Domain         string
	ConnectionMode string
	GroupPolicy    string
	GroupAllowFrom []string
}

type Feishu struct {
	cfg          FeishuConfig
	bridge       *WSBridge
	tokenMu      sync.Mutex
	token        string
	tokenExpires time.Time
	httpClient   *http.Client
}

var (
	feishuOpenAPIBase        = "https://open.feishu.cn/open-apis"
	feishuLarkOpenAPIBase    = "https://open.larksuite.com/open-apis"
	feishuWSURL              = "wss://open.feishu.cn/open-apis/ws/v1"
	feishuLarkWSURL          = "wss://open.larksuite.com/open-apis/ws/v1"
	feishuPostJSON           = PostJSON
	feishuMarshalTextContent = json.Marshal
	feishuMarshalSendBody    = json.Marshal
)

func NewFeishu(cfg FeishuConfig) *Feishu {
	if strings.TrimSpace(cfg.GroupPolicy) == "" {
		cfg.GroupPolicy = "allowlist"
	}
	return &Feishu{
		cfg:        cfg,
		httpClient: &http.Client{Timeout: 15 * time.Second},
	}
}

func (f *Feishu) ID() string { return "feishu" }

func (f *Feishu) Start(ctx context.Context, add RouteAdder, bus Bus) error {
	_ = add
	if strings.TrimSpace(f.cfg.ConnectionMode) == "" {
		f.cfg.ConnectionMode = "websocket"
	}
	if !strings.EqualFold(strings.TrimSpace(f.cfg.ConnectionMode), "websocket") {
		return nil
	}
	f.bridge = NewWSBridge(f.bridgeConfig())
	return f.bridge.Start(ctx, bus)
}

// bridgeConfig is the websocket bridge this adapter runs, including the
// sender policy that every frame passes before it can be published.
func (f *Feishu) bridgeConfig() WSConfig {
	wsURL := feishuWSURL
	if strings.EqualFold(strings.TrimSpace(f.cfg.Domain), "lark") {
		wsURL = feishuLarkWSURL
	}
	return WSConfig{
		ChannelID:     "feishu",
		Enabled:       f.cfg.Enabled,
		WSURL:         wsURL,
		Resolver:      f.resolveHandshake,
		SessionPrefix: "feishu",
		Authorize:     f.authorizeInbound,
	}
}

// authorizeInbound reads one Feishu im.message.receive_v1 event: the sender
// is event.sender.sender_id.open_id and event.message.chat_type tells a p2p
// conversation from a group one. A p2p chat has no DM policy and is admitted
// only when the sender is identified; a group chat runs
// group_policy/group_allow_from. Unparseable payloads, unknown chat types and
// missing senders are refused.
func (f *Feishu) authorizeInbound(payload []byte) bool {
	var frame struct {
		Event *struct {
			Sender struct {
				SenderID struct {
					OpenID string `json:"open_id"`
				} `json:"sender_id"`
			} `json:"sender"`
			Message struct {
				ChatType string `json:"chat_type"`
			} `json:"message"`
		} `json:"event"`
	}
	if json.Unmarshal(payload, &frame) != nil || frame.Event == nil {
		return false
	}
	sender := strings.TrimSpace(frame.Event.Sender.SenderID.OpenID)
	switch strings.TrimSpace(frame.Event.Message.ChatType) {
	case "p2p":
		return sender != ""
	case "group":
		return senderAllowed(f.cfg.GroupPolicy, sender, f.cfg.GroupAllowFrom)
	default:
		return false
	}
}

func (f *Feishu) Stop(ctx context.Context) error {
	_ = ctx
	if f.bridge != nil {
		f.bridge.Stop()
	}
	return nil
}

func (f *Feishu) DeliverOutbound(ctx context.Context, o Outbound) error {
	chatID := parseFeishuSession(o.SessionID)
	if chatID == "" {
		return fmt.Errorf("feishu session_id invalid")
	}
	token, err := f.getTenantToken(ctx)
	if err != nil {
		return err
	}
	content, err := feishuMarshalTextContent(map[string]string{"text": strings.TrimSpace(o.Text)})
	if err != nil {
		return err
	}
	base := feishuOpenAPIBase
	if strings.EqualFold(strings.TrimSpace(f.cfg.Domain), "lark") {
		base = feishuLarkOpenAPIBase
	}
	reqURL := base + "/im/v1/messages?receive_id_type=chat_id"
	body := map[string]string{
		"receive_id": chatID,
		"msg_type":   "text",
		"content":    string(content),
	}
	raw, err := feishuMarshalSendBody(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, reqURL, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := f.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("feishu send status=%d body=%s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	var sendResp struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&sendResp); err == nil {
		if sendResp.Code != 0 {
			return fmt.Errorf("feishu send failed code=%d msg=%s", sendResp.Code, strings.TrimSpace(sendResp.Msg))
		}
	}
	return nil
}

func (f *Feishu) resolveHandshake(ctx context.Context) (WSHandshake, error) {
	appID := strings.TrimSpace(f.cfg.AppID)
	appSecret := strings.TrimSpace(f.cfg.AppSecret)
	if appID == "" || appSecret == "" {
		return WSHandshake{}, fmt.Errorf("feishu app_id/app_secret required")
	}
	base := feishuOpenAPIBase
	if strings.EqualFold(strings.TrimSpace(f.cfg.Domain), "lark") {
		base = feishuLarkOpenAPIBase
	}
	var tokenResp struct {
		Code              int    `json:"code"`
		Msg               string `json:"msg"`
		TenantAccessToken string `json:"tenant_access_token"`
	}
	if err := feishuPostJSON(ctx, base+"/auth/v3/tenant_access_token/internal", map[string]string{
		"app_id":     appID,
		"app_secret": appSecret,
	}, &tokenResp); err != nil {
		return WSHandshake{}, err
	}
	if tokenResp.Code != 0 || strings.TrimSpace(tokenResp.TenantAccessToken) == "" {
		return WSHandshake{}, fmt.Errorf("feishu token request failed code=%d msg=%s", tokenResp.Code, strings.TrimSpace(tokenResp.Msg))
	}
	wsURL := feishuWSURL
	if strings.EqualFold(strings.TrimSpace(f.cfg.Domain), "lark") {
		wsURL = feishuLarkWSURL
	}
	return WSHandshake{
		WSURL: wsURL,
		Header: http.Header{
			"Authorization": []string{"Bearer " + strings.TrimSpace(tokenResp.TenantAccessToken)},
		},
	}, nil
}

func (f *Feishu) getTenantToken(ctx context.Context) (string, error) {
	f.tokenMu.Lock()
	if strings.TrimSpace(f.token) != "" && time.Until(f.tokenExpires) > time.Minute {
		token := f.token
		f.tokenMu.Unlock()
		return token, nil
	}
	f.tokenMu.Unlock()
	appID := strings.TrimSpace(f.cfg.AppID)
	appSecret := strings.TrimSpace(f.cfg.AppSecret)
	if appID == "" || appSecret == "" {
		return "", fmt.Errorf("feishu app_id/app_secret required")
	}
	base := feishuOpenAPIBase
	if strings.EqualFold(strings.TrimSpace(f.cfg.Domain), "lark") {
		base = feishuLarkOpenAPIBase
	}
	var tokenResp struct {
		Code              int    `json:"code"`
		Msg               string `json:"msg"`
		TenantAccessToken string `json:"tenant_access_token"`
		Expire            int64  `json:"expire"`
	}
	if err := feishuPostJSON(ctx, base+"/auth/v3/tenant_access_token/internal", map[string]string{
		"app_id":     appID,
		"app_secret": appSecret,
	}, &tokenResp); err != nil {
		return "", err
	}
	if tokenResp.Code != 0 || strings.TrimSpace(tokenResp.TenantAccessToken) == "" {
		return "", fmt.Errorf("feishu token request failed code=%d msg=%s", tokenResp.Code, strings.TrimSpace(tokenResp.Msg))
	}
	expire := time.Now().Add(time.Duration(tokenResp.Expire) * time.Second)
	f.tokenMu.Lock()
	f.token = strings.TrimSpace(tokenResp.TenantAccessToken)
	f.tokenExpires = expire
	f.tokenMu.Unlock()
	return strings.TrimSpace(tokenResp.TenantAccessToken), nil
}

func parseFeishuSession(sessionID string) string {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return ""
	}
	parts := strings.SplitN(sid, ":", 2)
	if len(parts) == 2 && strings.TrimSpace(parts[0]) == "chat" {
		return strings.TrimSpace(parts[1])
	}
	return strings.TrimSpace(parts[0])
}
