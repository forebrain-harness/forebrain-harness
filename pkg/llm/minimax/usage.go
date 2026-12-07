package minimax

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// UsageWindowKind names one allowance the plan meters. The M plan reports a
// rolling short window and a weekly one; the surfaces word them ("5h", "week").
type UsageWindowKind string

const (
	// UsageInterval is the rolling window (five hours on today's plan).
	UsageInterval UsageWindowKind = "interval"
	// UsageWeekly is the weekly window, which resets on its own schedule.
	UsageWeekly UsageWindowKind = "weekly"
)

// UsageWindow is one window's state: the share left, whether the window is
// unlimited on this plan, and when it refills. A server that published no
// percentage leaves RemainingPercent nil rather than inventing one.
type UsageWindow struct {
	Kind             UsageWindowKind `json:"kind"`
	RemainingPercent *int            `json:"remaining_percent,omitempty"`
	Unlimited        bool            `json:"unlimited"`
	ResetsAt         time.Time       `json:"resets_at,omitempty"`
}

// Usage is a plan's remaining allowance as its quota endpoint reports it.
type Usage struct {
	// Model is the entry the numbers came from — the plan meters per model
	// family and the first entry is its own.
	Model   string        `json:"model,omitempty"`
	Windows []UsageWindow `json:"windows,omitempty"`
}

// FetchUsage reads the plan's remaining allowance. The two clients read it on
// different hosts and get the same model_remains body, so parsing lives here
// and the host comes from the sign-in.
//
// A failure is never fatal for a surface: the login stays usable and the page
// simply shows no meter, which is why the caller decides what to do with err.
func (c *Client) FetchUsage(ctx context.Context) (Usage, error) {
	endpoint := QuotaURL(c.Identity, c.Region)
	if endpoint == "" {
		return Usage{}, fmt.Errorf("MiniMax has no quota endpoint for %s/%s", c.Identity, c.Region)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return Usage{}, fmt.Errorf("fetch MiniMax usage: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.HTTPClient().Do(req)
	if err != nil {
		return Usage{}, fmt.Errorf("fetch MiniMax usage: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxAuthBytes+1))
	if err != nil {
		return Usage{}, fmt.Errorf("fetch MiniMax usage: read response: %w", err)
	}
	if len(body) > maxAuthBytes {
		return Usage{}, fmt.Errorf("fetch MiniMax usage: response exceeds %d bytes", maxAuthBytes)
	}
	if resp.StatusCode != http.StatusOK {
		return Usage{}, fmt.Errorf("fetch MiniMax usage: http %d: %s", resp.StatusCode, authErrorMessage(body))
	}
	return ParseUsage(body)
}

// ParseUsage reads a quota answer: {"base_resp":{…},"model_remains":[…]}.
//
// One entry is chosen: the first whose model is not a video model and which
// reports something a person can read — the agent client picks its primary the
// same way, because the body also carries the video allowance on plans that
// sell one. A refused request (base_resp.status_code != 0) is an error, since
// its numbers would be meaningless.
func ParseUsage(body []byte) (Usage, error) {
	var envelope struct {
		BaseResp struct {
			StatusCode int    `json:"status_code"`
			StatusMsg  string `json:"status_msg"`
		} `json:"base_resp"`
		ModelRemains []map[string]any `json:"model_remains"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return Usage{}, fmt.Errorf("decode MiniMax usage: %w", err)
	}
	if envelope.BaseResp.StatusCode != 0 {
		return Usage{}, fmt.Errorf("MiniMax usage refused (%d): %s",
			envelope.BaseResp.StatusCode, strings.TrimSpace(envelope.BaseResp.StatusMsg))
	}
	var chosen map[string]any
	for _, entry := range envelope.ModelRemains {
		name := strings.ToLower(readString(entry, "model_name"))
		if strings.Contains(name, "video") {
			continue
		}
		if readNumber(entry, "current_interval_total_count") == 0 && readNumber(entry, "current_weekly_total_count") == 0 &&
			readNumber(entry, "current_interval_remaining_percent") == 0 && readNumber(entry, "current_weekly_remaining_percent") == 0 {
			continue
		}
		chosen = entry
		break
	}
	if chosen == nil && len(envelope.ModelRemains) > 0 {
		chosen = envelope.ModelRemains[0]
	}
	if chosen == nil {
		return Usage{}, nil
	}
	usage := Usage{Model: readString(chosen, "model_name")}
	if window, ok := readUsageWindow(chosen, UsageInterval); ok {
		usage.Windows = append(usage.Windows, window)
	}
	if window, ok := readUsageWindow(chosen, UsageWeekly); ok {
		usage.Windows = append(usage.Windows, window)
	}
	return usage, nil
}

// readUsageWindow reads one of the two windows.
//
// The percentage is the authoritative number when the server sends it; the
// count fields alone are ambiguous (older replies report what is left, newer
// ones what was used), so a count-only reply keeps the legacy reading — what is
// left — exactly as the official CLI resolves it. Status 3 means unlimited.
func readUsageWindow(entry map[string]any, kind UsageWindowKind) (UsageWindow, bool) {
	prefix, resetKey := "current_interval", "end_time"
	if kind == UsageWeekly {
		prefix, resetKey = "current_weekly", "weekly_end_time"
	}
	window := UsageWindow{Kind: kind}
	window.Unlimited = readNumber(entry, prefix+"_status") == 3
	if percent, ok := numberValue(entry[prefix+"_remaining_percent"]); ok {
		value := clampPercent(int(percent))
		if kind == UsageWeekly {
			if boost := readNumber(entry, "weekly_boost_permille"); boost > 0 && boost != 1000 {
				value = clampPercent(int(float64(value) * float64(boost) / 1000))
			}
		}
		window.RemainingPercent = &value
	} else if total := readNumber(entry, prefix+"_total_count"); total > 0 {
		if remaining := readNumber(entry, prefix+"_usage_count"); remaining >= 0 && remaining <= total {
			value := clampPercent(int(float64(remaining) / float64(total) * 100))
			window.RemainingPercent = &value
		}
	}
	if reset := readNumber(entry, resetKey); reset > 0 {
		window.ResetsAt = unixMillisOrSeconds(reset)
	}
	if window.RemainingPercent == nil && !window.Unlimited && window.ResetsAt.IsZero() {
		return UsageWindow{}, false
	}
	return window, true
}

func clampPercent(value int) int {
	if value < 0 {
		return 0
	}
	if value > 100 {
		return 100
	}
	return value
}

// unixMillisOrSeconds reads a timestamp the servers send in milliseconds (the
// quota body) and, defensively, in seconds.
func unixMillisOrSeconds(value int64) time.Time {
	if value >= 1_000_000_000_000 {
		return time.UnixMilli(value).UTC()
	}
	return time.Unix(value, 0).UTC()
}
