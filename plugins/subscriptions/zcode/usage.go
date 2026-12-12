// usage.go reads the plan's remaining allowance: the two windows the vendor
// meters, and nothing else.
//
// The vendor meters the plan as a whole, so the answer names no model family:
// the windows are the plan's, not one model's.
package zcode

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/subscription"
)

// The unit and number the vendor states for the rolling five-hour window, and
// the unit for the weekly one.
const (
	// quotaIntervalUnit is the unit of the rolling five-hour window.
	quotaIntervalUnit = 3
	// quotaIntervalNumber is the number of the rolling five-hour window:
	// unit 3 without it is a different window.
	quotaIntervalNumber = 5
	// quotaWeeklyUnit is the unit of the weekly window. It carries no
	// number: the vendor states one weekly window and no second one.
	quotaWeeklyUnit = 6
)

// quotaTokenTypes are the token types an allowance arrives under. They are
// one thing with two names, so either one answers.
var quotaTokenTypes = map[string]bool{
	"TOKENS_LIMIT": true,
	"CREDIT_LIMIT": true,
}

// zcodeUsage answers the plan's remaining allowance.
//
// found is false when this machine holds no sign-in: there is nothing to
// report, and the vendor is not asked.
func zcodeUsage(ctx context.Context, env subscription.Env) (subscription.Usage, bool, error) {
	_, ok, err := loadCredentials(ctx, env.DB, env.Home)
	if err != nil {
		return subscription.Usage{}, false, err
	}
	if !ok {
		return subscription.Usage{}, false, nil
	}
	// The quota is read with the project access token, so the token has to
	// be good first.
	fresh, err := EnsureFreshCredentials(ctx, env, CredentialOptions{})
	if err != nil {
		return subscription.Usage{}, true, err
	}
	limits, err := fetchQuota(ctx, env, fresh)
	if err != nil {
		return subscription.Usage{}, true, err
	}
	return usageFromLimits(limits), true, nil
}

// quotaEnvelope is the allowance answer.
//
// The monitor guard is not the OAuth guard: a missing code is fine, a code
// written as a string is not, and a success of false is always a refusal.
type quotaEnvelope struct {
	Code    json.RawMessage `json:"code"`
	Success *bool           `json:"success"`
	Data    struct {
		Limits []quotaLimit `json:"limits"`
	} `json:"data"`
}

// quotaLimit is one allowance entry.
type quotaLimit struct {
	Type   string `json:"type"`
	Unit   int    `json:"unit"`
	Number int    `json:"number"`
	// Percentage is the share used, and it is raw so a value the vendor
	// did not state — or one that is not a finite number — stays readable
	// as "not stated" instead of failing the whole answer.
	Percentage    json.RawMessage `json:"percentage"`
	Remaining     json.RawMessage `json:"remaining"`
	NextResetTime json.RawMessage `json:"nextResetTime"`
	UsageDetails  []quotaUsage    `json:"usageDetails"`
}

// quotaUsage is one model's share of an allowance entry.
type quotaUsage struct {
	ModelCode string  `json:"modelCode"`
	Usage     float64 `json:"usage"`
}

// fetchQuota reads the allowance.
//
// A project access token the vendor refuses is refreshed once and the call is
// made again; a second refusal is the answer.
func fetchQuota(ctx context.Context, env subscription.Env, creds zcodeCredential) ([]quotaLimit, error) {
	limits, status, err := quotaRequest(ctx, creds.PAT)
	if err != nil {
		return nil, err
	}
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		fresh, err := EnsureFreshCredentials(ctx, env, CredentialOptions{
			Force:               true,
			RejectedFingerprint: creds.PATFingerprint,
		})
		if err != nil {
			return nil, err
		}
		limits, status, err = quotaRequest(ctx, fresh.PAT)
		if err != nil {
			return nil, err
		}
		if status == http.StatusUnauthorized || status == http.StatusForbidden {
			return nil, fmt.Errorf("%w: the project access token was refused", ErrLoginRejected)
		}
	}
	return limits, nil
}

// quotaRequest reads the allowance with the project access token.
//
// The token goes in raw: the vendor reads it as the credential itself, not as
// a Bearer credential.
func quotaRequest(ctx context.Context, pat string) ([]quotaLimit, int, error) {
	endpoint := bigModelBaseURL + "/api/monitor/usage/quota/limit"
	header := http.Header{}
	header.Set("Authorization", pat)
	status, payload, err := doZCode(ctx, bigModelTimeout, zcodeRequest{
		method:         http.MethodGet,
		url:            endpoint,
		header:         header,
		credentialHost: hostOf(bigModelBaseURL),
		limit:          quotaBodyLimit,
	})
	if err != nil {
		return nil, status, err
	}
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		// The token was refused: the caller decides whether to mint a new
		// one and try again.
		return nil, status, nil
	}
	if status != http.StatusOK {
		if retryableStatus(status) {
			return nil, status, fmt.Errorf("%w: the allowance could not be read", ErrVendorTransient)
		}
		return nil, status, fmt.Errorf("%w: the allowance could not be read", ErrLoginRejected)
	}
	var envelope quotaEnvelope
	if err := json.Unmarshal(payload, &envelope); err != nil {
		return nil, status, fmt.Errorf("%w: the allowance answer is not an envelope", ErrMalformedResponse)
	}
	if envelope.Success != nil && !*envelope.Success {
		return nil, status, fmt.Errorf("%w: the allowance was refused", ErrLoginRejected)
	}
	// The monitor guard reads a numeric code only: a code written as a
	// string is not one it accepts.
	if code := envelopeCodeOf(envelope.Code, false); code.present {
		if !code.acceptable || (code.value != 0 && code.value != 200) {
			return nil, status, fmt.Errorf("%w: the allowance was refused (code %d)", ErrLoginRejected, code.value)
		}
	}
	return envelope.Data.Limits, status, nil
}

// usageFromLimits turns the vendor's entries into the two windows.
//
// The first matching entry of each kind wins, and the windows keep the order
// the vendor listed them in.
func usageFromLimits(limits []quotaLimit) subscription.Usage {
	type window struct {
		index int
		limit quotaLimit
	}
	var interval, weekly *window
	for index, limit := range limits {
		if !quotaTokenTypes[limit.Type] {
			continue
		}
		switch {
		case limit.Unit == quotaIntervalUnit && limit.Number == quotaIntervalNumber:
			if interval == nil {
				interval = &window{index: index, limit: limit}
			}
		case limit.Unit == quotaWeeklyUnit:
			if weekly == nil {
				weekly = &window{index: index, limit: limit}
			}
		}
	}
	usage := subscription.Usage{}
	ordered := make([]*window, 0, 2)
	if interval != nil {
		ordered = append(ordered, interval)
	}
	if weekly != nil {
		ordered = append(ordered, weekly)
	}
	if len(ordered) == 2 && ordered[1].index < ordered[0].index {
		ordered[0], ordered[1] = ordered[1], ordered[0]
	}
	for _, entry := range ordered {
		kind := subscription.UsageInterval
		if entry.limit.Unit == quotaWeeklyUnit {
			kind = subscription.UsageWeekly
		}
		usage.Windows = append(usage.Windows, subscription.UsageWindow{
			Kind:             kind,
			RemainingPercent: remainingPercent(entry.limit.Percentage),
			ResetsAt:         resetTime(entry.limit.NextResetTime),
		})
	}
	return usage
}

// remainingPercent answers the share left from a percentage that is the
// share used.
//
// The vendor states the share used, so the share left is what is left of a
// hundred. A percentage the vendor did not state, or one that is not a
// finite number, yields no percentage at all: the window then shows no
// number rather than a made-up one, and neither the remaining count nor the
// per-model usage is read as one.
func remainingPercent(raw json.RawMessage) *int {
	value, ok := finiteNumber(raw)
	if !ok {
		return nil
	}
	left := 100 - value
	if left < 0 {
		left = 0
	}
	if left > 100 {
		left = 100
	}
	// The vendor shows one decimal below ten and whole numbers above it;
	// this contract stores a whole number, so it is rounded rather than
	// truncated.
	rounded := int(math.Round(left))
	return &rounded
}

// finiteNumber reads a number the vendor stated, and answers whether it is
// one. A value that is not a finite number — an overflow, or a spelling of
// "NaN" — is no number at all.
func finiteNumber(raw json.RawMessage) (float64, bool) {
	text := strings.TrimSpace(string(raw))
	if text == "" || text == "null" {
		return 0, false
	}
	if strings.HasPrefix(text, "\"") {
		var quoted string
		if err := json.Unmarshal(raw, &quoted); err != nil {
			return 0, false
		}
		text = strings.TrimSpace(quoted)
	}
	value, err := strconv.ParseFloat(text, 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
		return 0, false
	}
	return value, true
}

// resetTime reads the moment an allowance refills.
//
// The vendor states it in Unix milliseconds.
func resetTime(raw json.RawMessage) time.Time {
	text := strings.TrimSpace(string(raw))
	if text == "" || text == "null" {
		return time.Time{}
	}
	value, err := strconv.ParseInt(strings.Trim(text, "\""), 10, 64)
	if err != nil {
		return time.Time{}
	}
	return time.UnixMilli(value).UTC()
}
