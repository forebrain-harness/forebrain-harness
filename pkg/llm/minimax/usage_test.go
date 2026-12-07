package minimax

import (
	"testing"
	"time"
)

func TestParseUsageReadsThePercentTheServerPublishes(t *testing.T) {
	body := []byte(`{"base_resp":{"status_code":0},"model_remains":[{
		"model_name":"MiniMax-M3",
		"start_time":1796000000000,"end_time":1796020000000,
		"current_interval_total_count":1000,
		"current_interval_usage_count":420,
		"current_interval_remaining_percent":58,
		"current_interval_status":1,
		"current_weekly_total_count":10000,
		"current_weekly_usage_count":9999,
		"current_weekly_remaining_percent":12,
		"current_weekly_status":1,
		"weekly_end_time":1796600000000
	}]}`)
	usage, err := ParseUsage(body)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if usage.Model != "MiniMax-M3" || len(usage.Windows) != 2 {
		t.Fatalf("usage = %#v", usage)
	}
	interval := usage.Windows[0]
	if interval.Kind != UsageInterval || interval.RemainingPercent == nil || *interval.RemainingPercent != 58 {
		t.Fatalf("interval = %#v", interval)
	}
	if !interval.ResetsAt.Equal(time.UnixMilli(1796020000000)) {
		t.Fatalf("interval reset = %v", interval.ResetsAt)
	}
	weekly := usage.Windows[1]
	if weekly.Kind != UsageWeekly || weekly.RemainingPercent == nil || *weekly.RemainingPercent != 12 {
		t.Fatalf("weekly = %#v", weekly)
	}
}

func TestParseUsageKeepsTheLegacyCountReading(t *testing.T) {
	// No percentage: the count fields are read as what is left, the way the
	// official CLI resolves the ambiguity.
	body := []byte(`{"model_remains":[{"model_name":"MiniMax-M3",
		"current_interval_total_count":100,"current_interval_usage_count":75,
		"current_weekly_total_count":100,"current_weekly_usage_count":100}]}`)
	usage, err := ParseUsage(body)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(usage.Windows) != 2 {
		t.Fatalf("usage = %#v", usage)
	}
	if got := usage.Windows[0].RemainingPercent; got == nil || *got != 75 {
		t.Fatalf("interval = %#v", usage.Windows[0])
	}
	if got := usage.Windows[1].RemainingPercent; got == nil || *got != 100 {
		t.Fatalf("weekly = %#v", usage.Windows[1])
	}
}

func TestParseUsageReadsUnlimitedAndTheWeeklyBoost(t *testing.T) {
	body := []byte(`{"model_remains":[{"model_name":"MiniMax-M3",
		"current_interval_status":3,
		"current_weekly_status":1,"current_weekly_remaining_percent":50,"weekly_boost_permille":1500}]}`)
	usage, err := ParseUsage(body)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(usage.Windows) != 2 || !usage.Windows[0].Unlimited {
		t.Fatalf("usage = %#v", usage)
	}
	if usage.Windows[0].RemainingPercent != nil {
		t.Fatalf("an unlimited window carries no percentage: %#v", usage.Windows[0])
	}
	if got := usage.Windows[1].RemainingPercent; got == nil || *got != 75 {
		t.Fatalf("weekly = %#v", usage.Windows[1])
	}
}

func TestParseUsageSkipsTheVideoAllowance(t *testing.T) {
	body := []byte(`{"model_remains":[
		{"model_name":"Hailuo-video-01","current_interval_total_count":10,"current_interval_usage_count":9},
		{"model_name":"MiniMax-M3","current_interval_total_count":100,"current_interval_usage_count":100}
	]}`)
	usage, err := ParseUsage(body)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if usage.Model != "MiniMax-M3" {
		t.Fatalf("usage = %#v", usage)
	}
}

func TestParseUsageReportsARefusal(t *testing.T) {
	body := []byte(`{"base_resp":{"status_code":1004,"status_msg":"cookie is missing, log in again"}}`)
	if _, err := ParseUsage(body); err == nil {
		t.Fatal("a refused quota read must be an error, not an empty meter")
	}
}

func TestParseUsageWithoutEntriesIsEmptyNotFatal(t *testing.T) {
	usage, err := ParseUsage([]byte(`{"base_resp":{"status_code":0},"model_remains":[]}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(usage.Windows) != 0 {
		t.Fatalf("usage = %#v", usage)
	}
}

func TestFetchUsageGoesToTheQuotaHostOfTheGrant(t *testing.T) {
	// The two grants read their quota on different hosts; URL selection is the
	// only thing this test pins, since parsing is covered above.
	if got := QuotaURL(IdentityCode, RegionGlobal); got != "https://platform.minimax.io/v1/api/openplatform/coding_plan/remains" {
		t.Fatalf("code/global quota = %q", got)
	}
	if got := QuotaURL(IdentityPlan, RegionCN); got != "https://api.minimax.cn/v1/token_plan/remains" {
		t.Fatalf("plan/cn quota = %q", got)
	}
	if got := InferenceBase(IdentityCode, RegionCN); got != "https://agent.minimax.cn/mavis/api/v1/llm" {
		t.Fatalf("code/cn inference = %q", got)
	}
	if got := InferenceBase(IdentityPlan, RegionGlobal); got != "https://api.minimax.io/anthropic" {
		t.Fatalf("plan/global inference = %q", got)
	}
}
