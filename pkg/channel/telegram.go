package channel

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

type TelegramConfig struct {
	Enabled        bool
	InboundPath    string
	OutboundURL    string
	BotToken       string
	Secret         string
	DmPolicy       string
	GroupPolicy    string
	AllowFrom      []string
	GroupAllowFrom []string
}

type Telegram struct {
	cfg        TelegramConfig
	bus        Bus
	httpClient *http.Client
	cancel     context.CancelFunc
	done       chan struct{}
	mu         sync.Mutex
	offset     int64
}

var (
	telegramAPIBase = "https://api.telegram.org/bot"
	pollAfter       = time.After
)

func NewTelegram(cfg TelegramConfig) *Telegram {
	if strings.TrimSpace(cfg.DmPolicy) == "" {
		cfg.DmPolicy = "allowlist"
	}
	if strings.TrimSpace(cfg.GroupPolicy) == "" {
		cfg.GroupPolicy = "allowlist"
	}
	return &Telegram{
		cfg:        cfg,
		httpClient: &http.Client{Timeout: 35 * time.Second},
	}
}

func (t *Telegram) ID() string { return "telegram" }

func (t *Telegram) Start(ctx context.Context, add RouteAdder, bus Bus) error {
	_ = add
	t.bus = bus
	if !t.cfg.Enabled {
		return nil
	}
	if strings.TrimSpace(t.cfg.BotToken) == "" {
		return fmt.Errorf("telegram bot_token required")
	}
	runCtx, cancel := context.WithCancel(ctx)
	t.cancel = cancel
	t.done = make(chan struct{})
	go t.pollLoop(runCtx)
	return nil
}

func (t *Telegram) Stop(ctx context.Context) error {
	_ = ctx
	if t.cancel != nil {
		t.cancel()
	}
	if t.done != nil {
		<-t.done
	}
	return nil
}

func (t *Telegram) DeliverOutbound(ctx context.Context, o Outbound) error {
	chatID, replyTo := parseTelegramSession(o.SessionID)
	if chatID == "" {
		return fmt.Errorf("telegram session_id invalid")
	}
	chunks := splitOutboundText(strings.TrimSpace(o.Text), 4096, func(r rune) int {
		if r > 0xFFFF {
			return 2
		}
		return 1
	})
	for i, chunk := range chunks {
		payload := map[string]any{
			"chat_id": chatID,
			"text":    chunk,
		}
		if i == 0 && replyTo > 0 {
			payload["reply_to_message_id"] = replyTo
		}
		if err := t.callTelegramAPI(ctx, "sendMessage", payload, nil); err != nil {
			return err
		}
	}
	return nil
}

func (t *Telegram) pollLoop(ctx context.Context) {
	defer close(t.done)
	backoff := time.Second
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		if err := t.pollOnce(ctx); err != nil {
			select {
			case <-ctx.Done():
				return
			case <-pollAfter(backoff):
			}
			if backoff < 15*time.Second {
				backoff *= 2
			}
			continue
		}
		backoff = time.Second
	}
}

func (t *Telegram) pollOnce(ctx context.Context) error {
	t.mu.Lock()
	offset := t.offset
	t.mu.Unlock()
	req := map[string]any{
		"timeout": 25,
		"offset":  offset,
	}
	var resp struct {
		OK     bool `json:"ok"`
		Result []struct {
			UpdateID int64 `json:"update_id"`
			Message  *struct {
				MessageID int64  `json:"message_id"`
				Text      string `json:"text"`
				Chat      struct {
					ID   int64  `json:"id"`
					Type string `json:"type"`
				} `json:"chat"`
				From struct {
					ID int64 `json:"id"`
				} `json:"from"`
			} `json:"message"`
		} `json:"result"`
	}
	if err := t.callTelegramAPI(ctx, "getUpdates", req, &resp); err != nil {
		return err
	}
	maxUpdateID := offset - 1
	for _, upd := range resp.Result {
		if upd.UpdateID > maxUpdateID {
			maxUpdateID = upd.UpdateID
		}
		if upd.Message == nil {
			continue
		}
		text := strings.TrimSpace(upd.Message.Text)
		if text == "" || t.bus == nil {
			continue
		}
		if !t.inboundAllowed(upd.Message.Chat.Type, upd.Message.From.ID) {
			continue
		}
		sessionID := strconv.FormatInt(upd.Message.Chat.ID, 10) + ":" + strconv.FormatInt(upd.Message.MessageID, 10)
		_ = t.bus.PublishInbound(ctx, Inbound{
			ChannelID: "telegram",
			SessionID: sessionID,
			Text:      text,
		})
	}
	if maxUpdateID >= 0 {
		t.mu.Lock()
		t.offset = maxUpdateID + 1
		t.mu.Unlock()
	}
	return nil
}

// inboundAllowed decides whether a Telegram update may enter the agent. The
// sender is the message's from.id rendered in decimal; chat.type picks the
// policy — private is a direct message (dm_policy/allow_from), group and
// supergroup are group chats (group_policy/group_allow_from). Any other chat
// type is refused rather than treated as a direct message.
func (t *Telegram) inboundAllowed(chatType string, fromID int64) bool {
	sender := ""
	if fromID != 0 {
		sender = strconv.FormatInt(fromID, 10)
	}
	switch strings.TrimSpace(chatType) {
	case "private":
		return senderAllowed(t.cfg.DmPolicy, sender, t.cfg.AllowFrom)
	case "group", "supergroup":
		return senderAllowed(t.cfg.GroupPolicy, sender, t.cfg.GroupAllowFrom)
	default:
		return false
	}
}

func (t *Telegram) callTelegramAPI(ctx context.Context, method string, payload any, out any) error {
	token := strings.TrimSpace(t.cfg.BotToken)
	url := telegramAPIBase + token + "/" + strings.TrimSpace(method)
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := t.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return fmt.Errorf("telegram api status=%d body=%s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func parseTelegramSession(sessionID string) (string, int64) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return "", 0
	}
	parts := strings.SplitN(sid, ":", 2)
	chatID := strings.TrimSpace(parts[0])
	if len(parts) == 1 {
		return chatID, 0
	}
	replyTo, _ := strconv.ParseInt(strings.TrimSpace(parts[1]), 10, 64)
	return chatID, replyTo
}
