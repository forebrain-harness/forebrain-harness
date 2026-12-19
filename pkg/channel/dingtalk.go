package channel

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

type DingTalkConfig struct {
	Enabled        bool
	ClientID       string
	ClientSecret   string
	DmPolicy       string
	GroupPolicy    string
	AllowFrom      []string
	GroupAllowFrom []string
}

type Dingtalk struct {
	cfg          DingTalkConfig
	bridge       *WSBridge
	tokenMu      sync.Mutex
	token        string
	tokenExpires time.Time
	httpClient   *http.Client
}

var (
	dingtalkAccessTokenURL       = "https://api.dingtalk.com/v1.0/oauth2/accessToken"
	dingtalkOpenConnectionURL    = "https://api.dingtalk.com/v1.0/gateway/connections/open"
	dingtalkBatchSendURL         = "https://api.dingtalk.com/v1.0/robot/oToMessages/batchSend"
	dingtalkGroupSendURL         = "https://api.dingtalk.com/v1.0/robot/groupMessages/send"
	dingtalkPostJSON             = PostJSON
	dingtalkPostJSONWithHeaders  = PostJSONWithHeaders
	dingtalkMarshalTextPayload   = json.Marshal
	dingtalkMarshalObjectPayload = json.Marshal
)

func NewDingTalk(cfg DingTalkConfig) *Dingtalk {
	if strings.TrimSpace(cfg.DmPolicy) == "" {
		cfg.DmPolicy = "open"
	}
	if strings.TrimSpace(cfg.GroupPolicy) == "" {
		cfg.GroupPolicy = "open"
	}
	return &Dingtalk{
		cfg:        cfg,
		httpClient: &http.Client{Timeout: 15 * time.Second},
	}
}

func (d *Dingtalk) ID() string { return "dingtalk" }

func (d *Dingtalk) Start(ctx context.Context, add RouteAdder, bus Bus) error {
	_ = add
	d.bridge = NewWSBridge(d.bridgeConfig())
	return d.bridge.Start(ctx, bus)
}

// bridgeConfig is the websocket bridge this adapter runs, including the
// sender policy that every frame passes before it can be published.
func (d *Dingtalk) bridgeConfig() WSConfig {
	return WSConfig{
		ChannelID:     "dingtalk",
		Enabled:       d.cfg.Enabled,
		Resolver:      d.resolveHandshake,
		SessionPrefix: "dingtalk",
		Authorize:     d.authorizeInbound,
	}
}

// authorizeInbound reads one DingTalk Stream event. The sender and the
// conversation kind live inside the JSON string `data`: senderStaffId (or the
// older senderId) is the sender and conversationType 1 is a direct message
// while 2 is a group. Missing identity, an unknown kind or a frame that does
// not parse is refused.
func (d *Dingtalk) authorizeInbound(payload []byte) bool {
	var frame struct {
		Data string `json:"data"`
	}
	if json.Unmarshal(payload, &frame) != nil || strings.TrimSpace(frame.Data) == "" {
		return false
	}
	var data struct {
		SenderStaffID    string          `json:"senderStaffId"`
		SenderID         string          `json:"senderId"`
		ConversationType json.RawMessage `json:"conversationType"`
	}
	if json.Unmarshal([]byte(frame.Data), &data) != nil {
		return false
	}
	sender := strings.TrimSpace(data.SenderStaffID)
	if sender == "" {
		sender = strings.TrimSpace(data.SenderID)
	}
	switch dingtalkConversationType(data.ConversationType) {
	case "1":
		return senderAllowed(d.cfg.DmPolicy, sender, d.cfg.AllowFrom)
	case "2":
		return senderAllowed(d.cfg.GroupPolicy, sender, d.cfg.GroupAllowFrom)
	default:
		return false
	}
}

// dingtalkConversationType normalizes the conversationType field, which the
// platform encodes as a string ("1"/"2") and some gateways as a number.
func dingtalkConversationType(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return strings.TrimSpace(s)
	}
	var n float64
	if json.Unmarshal(raw, &n) == nil && n == math.Trunc(n) {
		return strconv.FormatInt(int64(n), 10)
	}
	return ""
}

func (d *Dingtalk) Stop(ctx context.Context) error {
	_ = ctx
	if d.bridge != nil {
		d.bridge.Stop()
	}
	return nil
}

func (d *Dingtalk) DeliverOutbound(ctx context.Context, o Outbound) error {
	targetID := strings.TrimSpace(o.SessionID)
	if targetID == "" {
		return fmt.Errorf("dingtalk session_id required")
	}
	token, err := d.getAccessToken(ctx)
	if err != nil {
		return err
	}
	isGroup := strings.HasPrefix(strings.ToLower(targetID), "cid")
	payload := map[string]any{
		"robotCode": d.cfg.ClientID,
		"msgKey":    "sampleText",
		"msgParam":  `{"content":"` + escapeJSONString(strings.TrimSpace(o.Text)) + `"}`,
	}
	if isGroup {
		payload["openConversationId"] = targetID
	} else {
		payload["userIds"] = []string{targetID}
	}
	raw, err := dingtalkMarshalObjectPayload(payload)
	if err != nil {
		return err
	}
	endpoint := dingtalkBatchSendURL
	if isGroup {
		endpoint = dingtalkGroupSendURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-acs-dingtalk-access-token", token)
	resp, err := d.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("dingtalk send status=%d body=%s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	return nil
}

func (d *Dingtalk) resolveHandshake(ctx context.Context) (WSHandshake, error) {
	clientID := strings.TrimSpace(d.cfg.ClientID)
	clientSecret := strings.TrimSpace(d.cfg.ClientSecret)
	if clientID == "" || clientSecret == "" {
		return WSHandshake{}, fmt.Errorf("dingtalk client_id/client_secret required")
	}
	token, err := d.getAccessToken(ctx)
	if err != nil {
		return WSHandshake{}, err
	}
	var connResp struct {
		Endpoint string `json:"endpoint"`
		Ticket   string `json:"ticket"`
	}
	if err := dingtalkPostJSONWithHeaders(ctx, dingtalkOpenConnectionURL, map[string]any{
		"clientId":     clientID,
		"clientSecret": clientSecret,
		"subscriptions": []map[string]string{
			{"type": "EVENT", "topic": "*"},
		},
		"ua": "forebrain",
	}, http.Header{
		"Authorization": []string{"Bearer " + token},
	}, &connResp); err != nil {
		return WSHandshake{}, err
	}
	endpoint := strings.TrimSpace(connResp.Endpoint)
	if endpoint == "" {
		return WSHandshake{}, fmt.Errorf("dingtalk endpoint is empty")
	}
	if strings.TrimSpace(connResp.Ticket) != "" {
		u, err := url.Parse(endpoint)
		if err == nil {
			q := u.Query()
			q.Set("ticket", strings.TrimSpace(connResp.Ticket))
			u.RawQuery = q.Encode()
			endpoint = u.String()
		}
	}
	return WSHandshake{
		WSURL: endpoint,
		Header: http.Header{
			"Authorization": []string{"Bearer " + token},
		},
	}, nil
}

func (d *Dingtalk) getAccessToken(ctx context.Context) (string, error) {
	d.tokenMu.Lock()
	if strings.TrimSpace(d.token) != "" && time.Until(d.tokenExpires) > time.Minute {
		token := d.token
		d.tokenMu.Unlock()
		return token, nil
	}
	d.tokenMu.Unlock()
	clientID := strings.TrimSpace(d.cfg.ClientID)
	clientSecret := strings.TrimSpace(d.cfg.ClientSecret)
	if clientID == "" || clientSecret == "" {
		return "", fmt.Errorf("dingtalk client_id/client_secret required")
	}
	var accessResp struct {
		AccessToken string `json:"accessToken"`
		ExpireIn    int64  `json:"expireIn"`
	}
	if err := dingtalkPostJSON(ctx, dingtalkAccessTokenURL, map[string]string{
		"appKey":    clientID,
		"appSecret": clientSecret,
	}, &accessResp); err != nil {
		return "", err
	}
	token := strings.TrimSpace(accessResp.AccessToken)
	if token == "" {
		return "", fmt.Errorf("dingtalk access token is empty")
	}
	expire := time.Now().Add(time.Duration(accessResp.ExpireIn) * time.Second)
	d.tokenMu.Lock()
	d.token = token
	d.tokenExpires = expire
	d.tokenMu.Unlock()
	return token, nil
}

func escapeJSONString(text string) string {
	raw, err := dingtalkMarshalTextPayload(text)
	if err == nil && len(raw) >= 2 {
		return string(raw[1 : len(raw)-1])
	}
	return text
}
