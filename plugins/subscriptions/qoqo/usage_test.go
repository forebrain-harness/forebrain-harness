// usage_test.go pins the pool's remaining-credits read: the live fixture the
// usage endpoint answers, the proxy path and placeholder bearer, the no-sign-in
// and failure answers, and the percentage/unit edge rules.
package qoqo

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/subscription"
)

// usageFixture is the usage answer shape the pool returns (2026-11-13): the
// plan pool (userQuota) and the separate add-on balance beside it, with the
// refresh moment in Unix milliseconds.
const usageFixture = `{
  "displayMode": "qoder",
  "qoderUsage": {
    "addOnQuota": {"percentage": 0.0, "remaining": 100.0, "total": 100.0, "unit": "credits", "used": 0.0},
    "expiresAt": 1799953110000,
    "isQuotaExceeded": false,
    "totalUsagePercentage": 0.0355,
    "usageType": "credits",
    "userId": "01a265de-1111-4222-8333-444444444444",
    "userType": "personal_professional_plus",
    "userQuota": {"percentage": 0.0355, "remaining": 2990.0, "total": 3100.0, "unit": "credits", "used": 110.0}
  }
}`

func TestUsageReadsThePoolThroughTheProxy(t *testing.T) {
	t.Setenv("QOQO_STATE", t.TempDir())
	home := t.TempDir()
	storedSignIn(t, nil, home)
	withGateway(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/sash/api/v2/me/usage" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if got := r.Header.Get("Authorization"); got != "Bearer "+dummyToken {
			t.Errorf("Authorization = %q, want the placeholder bearer", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(usageFixture))
	}))

	usage, found, err := (qoqoSubscription{}).Usage(context.Background(), subscription.Env{Home: home})
	if err != nil || !found {
		t.Fatalf("Usage = found:%v err:%v", found, err)
	}
	if len(usage.Models) != 2 {
		t.Fatalf("models = %+v, want the plan pool and the add-on", usage.Models)
	}
	wantReset := time.UnixMilli(1799953110000).UTC()
	credits := usage.Models[0]
	if credits.Model != "" || credits.Name != "Credits" {
		t.Fatalf("credits row = %+v", credits)
	}
	if credits.RemainingUnits == nil || *credits.RemainingUnits != 2990 {
		t.Fatalf("credits remaining = %v, want 2990", credits.RemainingUnits)
	}
	if credits.TotalUnits == nil || *credits.TotalUnits != 3100 {
		t.Fatalf("credits total = %v, want 3100", credits.TotalUnits)
	}
	if credits.RemainingPercent == nil || *credits.RemainingPercent != 96 {
		t.Fatalf("credits percent = %v, want 96", credits.RemainingPercent)
	}
	if !credits.ResetsAt.Equal(wantReset) {
		t.Fatalf("credits resets = %v, want %v", credits.ResetsAt, wantReset)
	}
	addOn := usage.Models[1]
	if addOn.Model != "" || addOn.Name != "Add-on" {
		t.Fatalf("add-on row = %+v", addOn)
	}
	if addOn.RemainingPercent == nil || *addOn.RemainingPercent != 100 {
		t.Fatalf("add-on percent = %v, want 100", addOn.RemainingPercent)
	}
	if addOn.RemainingUnits == nil || *addOn.RemainingUnits != 100 || addOn.TotalUnits == nil || *addOn.TotalUnits != 100 {
		t.Fatalf("add-on units = %v / %v, want 100 / 100", addOn.RemainingUnits, addOn.TotalUnits)
	}
	if !addOn.ResetsAt.Equal(wantReset) {
		t.Fatalf("add-on resets = %v, want %v", addOn.ResetsAt, wantReset)
	}
}

func TestUsageWithoutASignInIsNotFoundWithoutNetwork(t *testing.T) {
	t.Setenv("QOQO_STATE", t.TempDir())
	var calls int32
	withGateway(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		t.Errorf("the usage read called the gateway without a sign-in: %s", r.URL.Path)
	}))
	home := t.TempDir()
	usage, found, err := qoqoUsage(context.Background(), subscription.Env{Home: home})
	if err != nil || found {
		t.Fatalf("qoqoUsage = found:%v err:%v, want not found without a sign-in", found, err)
	}
	if len(usage.Models) != 0 {
		t.Fatalf("usage = %+v, want empty", usage)
	}
	if got := atomic.LoadInt32(&calls); got != 0 {
		t.Fatalf("the gateway was called %d times, want 0", got)
	}
}

func TestUsageGatewayFailureIsReported(t *testing.T) {
	ctx := context.Background()

	t.Run("a 500 answer", func(t *testing.T) {
		home := t.TempDir()
		storedSignIn(t, nil, home)
		withGateway(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":"pool offline"}`))
		}))
		usage, found, err := qoqoUsage(ctx, subscription.Env{Home: home})
		if !found || err == nil {
			t.Fatalf("qoqoUsage = found:%v err:%v, want found with an error", found, err)
		}
		if len(usage.Models) != 0 {
			t.Fatalf("usage = %+v, want empty on failure", usage)
		}
		if !strings.Contains(err.Error(), "500") {
			t.Fatalf("error = %v, want the status", err)
		}
	})

	t.Run("a body that is not JSON", func(t *testing.T) {
		home := t.TempDir()
		storedSignIn(t, nil, home)
		withGateway(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("not json"))
		}))
		usage, found, err := qoqoUsage(ctx, subscription.Env{Home: home})
		if !found || err == nil {
			t.Fatalf("qoqoUsage = found:%v err:%v, want found with an error", found, err)
		}
		if len(usage.Models) != 0 {
			t.Fatalf("usage = %+v, want empty on failure", usage)
		}
	})
}

func TestUsageFromEnvelopeEdgeCases(t *testing.T) {
	t.Run("no total and no expiry", func(t *testing.T) {
		usage := usageFromEnvelope(usageEnvelope{QoderUsage: qoderUsage{
			UserQuota: quotaBlock{Remaining: 50, Total: 0},
		}})
		if len(usage.Models) != 1 {
			t.Fatalf("models = %+v, want only the plan pool", usage.Models)
		}
		row := usage.Models[0]
		if row.RemainingPercent != nil {
			t.Fatalf("percent = %d, want nil when the vendor published no total", *row.RemainingPercent)
		}
		if row.TotalUnits == nil || *row.TotalUnits != 0 {
			t.Fatalf("total = %v, want a stated zero", row.TotalUnits)
		}
		if row.RemainingUnits == nil || *row.RemainingUnits != 50 {
			t.Fatalf("remaining = %v, want 50", row.RemainingUnits)
		}
		if !row.ResetsAt.IsZero() {
			t.Fatalf("resets = %v, want zero", row.ResetsAt)
		}
	})

	t.Run("ratios are clamped", func(t *testing.T) {
		usage := usageFromEnvelope(usageEnvelope{QoderUsage: qoderUsage{
			UserQuota:  quotaBlock{Remaining: 200, Total: 100},
			AddOnQuota: quotaBlock{Remaining: -5, Total: 100},
		}})
		if len(usage.Models) != 2 {
			t.Fatalf("models = %+v, want the plan pool and the add-on", usage.Models)
		}
		if p := usage.Models[0].RemainingPercent; p == nil || *p != 100 {
			t.Fatalf("over-100 percent = %v, want 100", p)
		}
		if p := usage.Models[1].RemainingPercent; p == nil || *p != 0 {
			t.Fatalf("negative percent = %v, want 0", p)
		}
	})
}
