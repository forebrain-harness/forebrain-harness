// usage_test.go drives the allowance reader against httptest servers with
// temp-dir homes: no real BigModel endpoint is contacted, and no real token
// is read or written.
package zcode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/subscription"
)

// quotaAnswer is an allowance answer with the given entries.
func quotaAnswer(entries string) string {
	return fmt.Sprintf(`{"code":0,"success":true,"data":{"limits":[%s]}}`, entries)
}

// quotaEntry is one allowance entry.
func quotaEntry(kind string, unit, number int, percentage string, reset int64) string {
	percent := "null"
	if percentage != "" {
		percent = percentage
	}
	return fmt.Sprintf(`{"type":%q,"unit":%d,"number":%d,"percentage":%s,"remaining":123,"nextResetTime":%d}`,
		kind, unit, number, percent, reset)
}

// signedInWithPAT is a sign-in whose project access token is good for an
// hour.
func signedInWithPAT(home string, pat string) zcodeCredential {
	creds := signedIn(home)
	creds.PAT = pat
	creds.PATFingerprint = fingerprint(pat)
	creds.PATExpiresAt = time.Now().Add(time.Hour)
	return creds
}

func TestUsageWithoutASignInAnswersNothing(t *testing.T) {
	mock := &bigModelMock{quotaBody: quotaAnswer("")}
	withServer(t, mock.handler(t))
	usage, found, err := zcodeUsage(context.Background(), subscription.Env{DB: testState(t), Home: t.TempDir()})
	if err != nil {
		t.Fatalf("usage: %v", err)
	}
	if found {
		t.Fatal("a machine without a sign-in reported an allowance")
	}
	if len(usage.Windows) != 0 {
		t.Fatalf("usage holds %d windows, want none", len(usage.Windows))
	}
	if mock.quotaCalls != 0 {
		t.Fatalf("allowance reads = %d; no sign-in means no vendor call", mock.quotaCalls)
	}
}

func TestUsageReadsTheFiveHourAndWeeklyWindows(t *testing.T) {
	reset := time.Now().Add(3 * time.Hour).UnixMilli()
	mock := &bigModelMock{
		quotaBody: quotaAnswer(
			quotaEntry("TOKENS_LIMIT", 3, 5, "42", reset) + "," +
				quotaEntry("TOKENS_LIMIT", 6, 0, "75.5", reset)),
	}
	withServer(t, mock.handler(t))
	db := testState(t)
	home := t.TempDir()
	storeCredential(t, db, home, signedInWithPAT(home, "pat-1"))

	usage, found, err := zcodeUsage(context.Background(), subscription.Env{DB: db, Home: home})
	if err != nil {
		t.Fatalf("usage: %v", err)
	}
	if !found {
		t.Fatal("a signed-in machine reported no allowance")
	}
	if len(usage.Windows) != 2 {
		t.Fatalf("usage holds %d windows, want 2", len(usage.Windows))
	}
	interval, weekly := usage.Windows[0], usage.Windows[1]
	if interval.Kind != subscription.UsageInterval {
		t.Fatalf("first window kind = %q, want the interval", interval.Kind)
	}
	if interval.RemainingPercent == nil || *interval.RemainingPercent != 58 {
		t.Fatalf("five-hour remaining = %v, want 58", interval.RemainingPercent)
	}
	if !interval.ResetsAt.Equal(time.UnixMilli(reset).UTC()) {
		t.Fatalf("five-hour reset = %s, want %s", interval.ResetsAt, time.UnixMilli(reset).UTC())
	}
	if weekly.Kind != subscription.UsageWeekly {
		t.Fatalf("second window kind = %q, want the weekly window", weekly.Kind)
	}
	if weekly.RemainingPercent == nil || *weekly.RemainingPercent != 25 {
		t.Fatalf("weekly remaining = %v, want 25 (100 - 75.5, rounded)", weekly.RemainingPercent)
	}
	if usage.Model != "" {
		t.Fatalf("usage names the model %q; the plan is metered as a whole", usage.Model)
	}
}

func TestUsageTheWindowsKeepTheServersOrder(t *testing.T) {
	mock := &bigModelMock{
		quotaBody: quotaAnswer(
			quotaEntry("TOKENS_LIMIT", 6, 0, "10", 0) + "," +
				quotaEntry("TOKENS_LIMIT", 3, 5, "20", 0)),
	}
	withServer(t, mock.handler(t))
	db := testState(t)
	home := t.TempDir()
	storeCredential(t, db, home, signedInWithPAT(home, "pat-1"))

	usage, _, err := zcodeUsage(context.Background(), subscription.Env{DB: db, Home: home})
	if err != nil {
		t.Fatalf("usage: %v", err)
	}
	if len(usage.Windows) != 2 {
		t.Fatalf("usage holds %d windows, want 2", len(usage.Windows))
	}
	if usage.Windows[0].Kind != subscription.UsageWeekly {
		t.Fatalf("first window kind = %q; the windows must keep the server's order", usage.Windows[0].Kind)
	}
}

func TestUsageTheFirstMatchingEntryWins(t *testing.T) {
	mock := &bigModelMock{
		quotaBody: quotaAnswer(
			quotaEntry("TOKENS_LIMIT", 3, 5, "10", 0) + "," +
				quotaEntry("TOKENS_LIMIT", 3, 5, "80", 0)),
	}
	withServer(t, mock.handler(t))
	db := testState(t)
	home := t.TempDir()
	storeCredential(t, db, home, signedInWithPAT(home, "pat-1"))

	usage, _, err := zcodeUsage(context.Background(), subscription.Env{DB: db, Home: home})
	if err != nil {
		t.Fatalf("usage: %v", err)
	}
	if len(usage.Windows) != 1 {
		t.Fatalf("usage holds %d windows, want 1", len(usage.Windows))
	}
	if usage.Windows[0].RemainingPercent == nil || *usage.Windows[0].RemainingPercent != 90 {
		t.Fatalf("remaining = %v, want 90: the first matching entry wins", usage.Windows[0].RemainingPercent)
	}
}

func TestUsageTheUnitAndNumberPickTheWindows(t *testing.T) {
	mock := &bigModelMock{
		quotaBody: quotaAnswer(
			quotaEntry("TOKENS_LIMIT", 3, 7, "10", 0) + "," +
				quotaEntry("OTHER_LIMIT", 6, 0, "10", 0) + "," +
				quotaEntry("CREDIT_LIMIT", 6, 0, "10", 0)),
	}
	withServer(t, mock.handler(t))
	db := testState(t)
	home := t.TempDir()
	storeCredential(t, db, home, signedInWithPAT(home, "pat-1"))

	usage, _, err := zcodeUsage(context.Background(), subscription.Env{DB: db, Home: home})
	if err != nil {
		t.Fatalf("usage: %v", err)
	}
	if len(usage.Windows) != 1 {
		t.Fatalf("usage holds %d windows, want 1: unit 3 with number 7 is another window, and only the two equivalent token types count",
			len(usage.Windows))
	}
	if usage.Windows[0].Kind != subscription.UsageWeekly {
		t.Fatalf("window kind = %q, want the weekly window", usage.Windows[0].Kind)
	}
}

func TestUsageTheRemainingShareIsClampedAndRounded(t *testing.T) {
	cases := []struct {
		percentage string
		want       int
	}{
		{percentage: "42", want: 58},
		{percentage: "95.5", want: 5},
		{percentage: "95.4", want: 5},
		{percentage: "100", want: 0},
		{percentage: "120", want: 0},
		{percentage: "-10", want: 100},
		{percentage: "0", want: 100},
	}
	for _, tc := range cases {
		t.Run(tc.percentage, func(t *testing.T) {
			raw := fmt.Sprintf(`{"percentage":%s}`, tc.percentage)
			var fields map[string]json.RawMessage
			if err := json.Unmarshal([]byte(raw), &fields); err != nil {
				t.Fatalf("unmarshal %s: %v", raw, err)
			}
			got := remainingPercent(fields["percentage"])
			if got == nil {
				t.Fatalf("percentage %s produced no number", tc.percentage)
			}
			if *got != tc.want {
				t.Fatalf("percentage %s left %d, want %d", tc.percentage, *got, tc.want)
			}
		})
	}
}

func TestUsageAMissingPercentageYieldsNoNumber(t *testing.T) {
	for _, raw := range []string{`{}`, `{"percentage":null}`, `{"percentage":"NaN"}`, `{"percentage":1e999}`} {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal([]byte(raw), &fields); err != nil {
			t.Fatalf("unmarshal %s: %v", raw, err)
		}
		if got := remainingPercent(fields["percentage"]); got != nil {
			t.Fatalf("%s produced the number %d; an unstated percentage yields none", raw, *got)
		}
	}
}

func TestUsageTheResetTimeIsUnixMilliseconds(t *testing.T) {
	if got := resetTime([]byte("1799999999000")); !got.Equal(time.UnixMilli(1799999999000).UTC()) {
		t.Fatalf("reset time = %s, want the millisecond value", got)
	}
	if got := resetTime([]byte("null")); !got.IsZero() {
		t.Fatalf("reset time = %s, want none", got)
	}
}

func TestUsageTheEnvelopeAcceptsAMissingCodeAndRefusesAStringOne(t *testing.T) {
	cases := []struct {
		name    string
		body    string
		wantErr bool
	}{
		{name: "missing code", body: `{"success":true,"data":{"limits":[]}}`},
		{name: "numeric zero", body: `{"code":0,"data":{"limits":[]}}`},
		{name: "numeric two hundred", body: `{"code":200,"data":{"limits":[]}}`},
		{name: "string zero", body: `{"code":"0","data":{"limits":[]}}`, wantErr: true},
		{name: "string two hundred", body: `{"code":"200","data":{"limits":[]}}`, wantErr: true},
		{name: "success false", body: `{"code":0,"success":false,"data":{"limits":[]}}`, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mock := &bigModelMock{quotaBody: tc.body}
			withServer(t, mock.handler(t))
			db := testState(t)
			home := t.TempDir()
			storeCredential(t, db, home, signedInWithPAT(home, "pat-1"))
			_, _, err := zcodeUsage(context.Background(), subscription.Env{DB: db, Home: home})
			if tc.wantErr {
				if err == nil {
					t.Fatalf("the allowance answer %s was accepted", tc.body)
				}
				return
			}
			if err != nil {
				t.Fatalf("the allowance answer %s was refused: %v", tc.body, err)
			}
		})
	}
}

func TestUsageTheTokenIsReadRaw(t *testing.T) {
	mock := &bigModelMock{quotaBody: quotaAnswer("")}
	withServer(t, mock.handler(t))
	db := testState(t)
	home := t.TempDir()
	storeCredential(t, db, home, signedInWithPAT(home, "pat-1"))
	if _, _, err := zcodeUsage(context.Background(), subscription.Env{DB: db, Home: home}); err != nil {
		t.Fatalf("usage: %v", err)
	}
	mock.mu.Lock()
	defer mock.mu.Unlock()
	if len(mock.authorizations) == 0 || mock.authorizations[0] != "pat-1" {
		t.Fatalf("allowance read carried %v, want the raw project access token", mock.authorizations)
	}
}

func TestUsageARefusedTokenIsRefreshedOnceAndThenRefused(t *testing.T) {
	mock := &bigModelMock{
		customerBody:    customerAnswer(),
		keys:            []bigModelKey{{ID: "key-1", Name: apiKeyName}},
		accessTokenBody: accessTokenAnswer("pat-2", 3600, 1799999999000),
		quotaStatus:     http.StatusUnauthorized,
	}
	withServer(t, mock.handler(t))
	db := testState(t)
	home := t.TempDir()
	storeCredential(t, db, home, signedInWithPAT(home, "pat-1"))

	_, found, err := zcodeUsage(context.Background(), subscription.Env{DB: db, Home: home})
	if !found {
		t.Fatal("a signed-in machine reported no allowance")
	}
	if !errors.Is(err, ErrLoginRejected) {
		t.Fatalf("a refused token: %v, want a refused sign-in", err)
	}
	if mock.accessTokenCalls != 1 {
		t.Fatalf("access token calls = %d, want 1: one forced refresh", mock.accessTokenCalls)
	}
	if mock.quotaCalls != 2 {
		t.Fatalf("allowance reads = %d, want 2: the original and the retry", mock.quotaCalls)
	}
}

func TestUsageAMalformedAnswerIsReported(t *testing.T) {
	mock := &bigModelMock{quotaBody: `{"code":0,"data":{"limits":[{"type":"TOKENS_LIMIT"}]}}`}
	withServer(t, mock.handler(t))
	db := testState(t)
	home := t.TempDir()
	storeCredential(t, db, home, signedInWithPAT(home, "pat-1"))
	// The answer is well-formed JSON, so the reader accepts it and reports
	// no window rather than guessing one.
	usage, found, err := zcodeUsage(context.Background(), subscription.Env{DB: db, Home: home})
	if err != nil {
		t.Fatalf("usage: %v", err)
	}
	if !found {
		t.Fatal("a signed-in machine reported no allowance")
	}
	if len(usage.Windows) != 0 {
		t.Fatalf("usage holds %d windows, want none: the entry states no unit", len(usage.Windows))
	}
}

func TestUsageAnExpiredTokenIsRefreshedBeforeTheAllowanceIsRead(t *testing.T) {
	mock := &bigModelMock{
		customerBody:    customerAnswer(),
		keys:            []bigModelKey{{ID: "key-1", Name: apiKeyName}},
		accessTokenBody: accessTokenAnswer("pat-2", 3600, 1799999999000),
		quotaBody:       quotaAnswer(quotaEntry("TOKENS_LIMIT", 3, 5, "50", 0)),
	}
	withServer(t, mock.handler(t))
	db := testState(t)
	home := t.TempDir()
	creds := signedIn(home)
	creds.PAT = "expired-pat"
	creds.PATFingerprint = fingerprint("expired-pat")
	creds.PATExpiresAt = time.Now().Add(-time.Hour)
	storeCredential(t, db, home, creds)

	usage, found, err := zcodeUsage(context.Background(), subscription.Env{DB: db, Home: home})
	if err != nil {
		t.Fatalf("usage: %v", err)
	}
	if !found || len(usage.Windows) != 1 {
		t.Fatalf("usage = %+v (found %v), want one window", usage, found)
	}
	if mock.accessTokenCalls != 1 {
		t.Fatalf("access token calls = %d, want 1", mock.accessTokenCalls)
	}
}
