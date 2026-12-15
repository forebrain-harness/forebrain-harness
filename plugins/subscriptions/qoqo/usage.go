// usage.go reads the local QoQo card pool's remaining credits: the plan pool
// and the separate add-on balance, each as a percentage with its unit counts
// and the moment the pool refreshes.
//
// The pool meters credits plan-wide rather than per model, so every row is a
// balance, not a model family; the account and probe paths stay local and only
// this file calls the gateway.
package qoqo

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/subscription"
)

// usageEnvelope is the answer /sash/api/v2/me/usage carries: the plan pool
// (userQuota) and the add-on balance beside it.
type usageEnvelope struct {
	QoderUsage qoderUsage `json:"qoderUsage"`
}

// qoderUsage is the qoderUsage block of the usage answer.
type qoderUsage struct {
	UserQuota       quotaBlock `json:"userQuota"`
	AddOnQuota      quotaBlock `json:"addOnQuota"`
	ExpiresAt       int64      `json:"expiresAt"`
	IsQuotaExceeded bool       `json:"isQuotaExceeded"`
	UsageType       string     `json:"usageType"`
}

// quotaBlock is one credit balance: what is left, the total it came from, and
// the unit the vendor states it in.
type quotaBlock struct {
	Remaining float64 `json:"remaining"`
	Total     float64 `json:"total"`
	Used      float64 `json:"used"`
	Unit      string  `json:"unit"`
}

// qoqoUsage answers the pool's remaining credits.
//
// found is false when this machine holds no sign-in: the vendor is not asked.
// A request failure returns found=true with the error, matching zcodeUsage.
func qoqoUsage(ctx context.Context, env subscription.Env) (subscription.Usage, bool, error) {
	signIn, ok, err := loadSignIn(ctx, env.DB, env.Home)
	if err != nil {
		return subscription.Usage{}, false, err
	}
	if !ok || signIn.ProxyURL == "" {
		return subscription.Usage{}, false, nil
	}
	envelope, err := fetchPoolUsage(ctx, signIn.ProxyURL)
	if err != nil {
		return subscription.Usage{}, true, err
	}
	return usageFromEnvelope(envelope), true, nil
}

// fetchPoolUsage reads the pool's balance through QoQo's local proxy. A plain
// bearer suffices on this path — the usage endpoint carries no COSY envelope —
// and QoQo signs the request with the active pool card.
func fetchPoolUsage(ctx context.Context, proxyURL string) (usageEnvelope, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, openapiURL("/sash/api/v2/me/usage"), nil)
	if err != nil {
		return usageEnvelope{}, err
	}
	req.Header.Set("Authorization", "Bearer "+dummyToken)
	resp, err := proxyClient(proxyURL).Do(req)
	if err != nil {
		return usageEnvelope{}, err
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
		_ = resp.Body.Close()
		return usageEnvelope{}, fmt.Errorf("qoqo: the usage answer answered %s: %s", resp.Status, strings.TrimSpace(string(body)))
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	_ = resp.Body.Close()
	if err != nil {
		return usageEnvelope{}, err
	}
	var envelope usageEnvelope
	if err := json.Unmarshal(body, &envelope); err != nil {
		return usageEnvelope{}, fmt.Errorf("qoqo: the usage answer is not JSON: %w", err)
	}
	return envelope, nil
}

// usageFromEnvelope turns the pool's balances into the meter rows: the plan
// pool always, and the add-on balance when it holds anything. Name is the
// visible label each row is rendered by, so it is always set; Model stays
// empty because the pool meters credits plan-wide.
func usageFromEnvelope(envelope usageEnvelope) subscription.Usage {
	usage := envelope.QoderUsage
	resetsAt := resetTime(usage.ExpiresAt)
	models := []subscription.ModelUsage{{
		Model:            "",
		Name:             "Credits",
		RemainingPercent: remainingPercent(usage.UserQuota.Remaining, usage.UserQuota.Total),
		RemainingUnits:   ptr(int64(math.Round(usage.UserQuota.Remaining))),
		TotalUnits:       ptr(int64(math.Round(usage.UserQuota.Total))),
		ResetsAt:         resetsAt,
	}}
	if usage.AddOnQuota.Total > 0 {
		models = append(models, subscription.ModelUsage{
			Model:            "",
			Name:             "Add-on",
			RemainingPercent: remainingPercent(usage.AddOnQuota.Remaining, usage.AddOnQuota.Total),
			RemainingUnits:   ptr(int64(math.Round(usage.AddOnQuota.Remaining))),
			TotalUnits:       ptr(int64(math.Round(usage.AddOnQuota.Total))),
			ResetsAt:         resetsAt,
		})
	}
	return subscription.Usage{Models: models}
}

// ptr returns a pointer to v: the unit and percentage fields are pointers so
// "the vendor stated zero" and "the vendor stated nothing" stay distinct.
func ptr[T any](v T) *T { return &v }

// remainingPercent answers the share left of a balance, clamped to 0..100. A
// balance with no total yields nil rather than an invented percentage.
func remainingPercent(remaining, total float64) *int {
	if total <= 0 {
		return nil
	}
	pct := int(math.Round(100 * remaining / total))
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	return &pct
}

// resetTime reads the moment the pool refreshes, stated in Unix milliseconds.
// A missing or non-positive value is no moment at all: never a 1970 timestamp.
func resetTime(ms int64) time.Time {
	if ms <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms).UTC()
}
