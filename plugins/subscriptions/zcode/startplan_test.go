// startplan_test.go drives the Start Plan: the provider document resolved for
// its own rule, the balance it reads, the transport it sends through and the
// sign-in it registers.
//
// Every server in here is synthetic and every credential is synthetic: no real
// ZCode endpoint is contacted and no real token is read or written.
package zcode

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm/anthropic"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/subscription"
	"github.com/forebrain-harness/forebrain-harness/pkg/telemetry"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
	"github.com/google/uuid"
)

// startPlanDocument is the revision-53 provider document as ZCode sends it,
// with the Start Plan's own provider rule.
//
// Only the rules that shape the Start Plan's four rows are here, in the
// document's own order: the generic `.*` rule gives every model its window,
// its kinds of input and its two thinking levels; the `(?:.*/)?glm[^/]*` rule
// gives the family its image, video and PDF; the `.*GLM-5\.2.*` and
// `.*GLM-5-Turbo.*` rules take them back; the `.*glm-5\.3.*` rule takes them
// back for GLM-5.3-Flash and the `.*glm-5\.3-flash.*` rule gives them back
// for that one model; the `.*glm-5\.4.*` rule sets the 500,000 window the raw
// document resolves to (the effective list raises GLM-5.4 to 1M through
// modelWindowCorrections, owner 2026-12-20). The provider site's rules then
// turn image and video on for every model
// on the Start Plan's endpoint, and turn the native web search and the
// mid-conversation system on for every model there too.
const startPlanDocument = `{
  "schemaVersion": 1,
  "revision": 53,
  "config": {
    "providerConfigRules": {
      "templateRules": [],
      "providerRules": [
        {
          "providerId": "account:bigmodel-start-plan",
          "providerName": "Start Plan",
          "config": {
            "group": "bigmodel-family",
            "builtinModelIds": ["GLM-5.4", "GLM-5.3-Flash", "GLM-5.2", "GLM-5-Turbo"],
            "access": {"type": "zhipu-account", "mode": "start-plan", "accountType": "bigmodel"},
            "api": {"type": "anthropic-messages", "baseUrl": "https://zcode.z.ai/api/v1/zcode-plan/anthropic"}
          }
        }
      ]
    },
    "modelConfigRules": {
      "modelRules": [
        {
          "modelMatch": ".*",
          "config": {
            "enabled": true,
            "properties": {
              "contextWindow": 1000000,
              "inputFormat": {"supportsText": true, "supportsImage": false, "supportsVideo": false, "supportsAudio": false, "supportsPdf": false},
              "outputFormat": {"supportsText": true},
              "supportsToolCall": true,
              "supportsJsonSchemaOutput": false,
              "supportsNativeWebSearch": false,
              "supportsMidConversationSystem": false
            },
            "optionSpecs": {"maxOutputTokens": {"max": 128000}, "reasoningLevel": {"values": ["disabled", "enabled"]}}
          }
        },
        {
          "modelMatch": "(?:.*/)?glm[^/]*",
          "config": {
            "properties": {
              "contextWindow": 1000000,
              "inputFormat": {"supportsImage": true, "supportsVideo": true, "supportsPdf": true}
            },
            "optionSpecs": {"reasoningLevel": {"values": ["low", "high", "max"]}, "maxOutputTokens": {"max": 128000}}
          }
        },
        {
          "modelMatch": ".*GLM-5\\.2.*",
          "config": {
            "properties": {
              "contextWindow": 1000000,
              "inputFormat": {"supportsImage": false, "supportsVideo": false, "supportsPdf": false}
            },
            "optionSpecs": {"reasoningLevel": {"values": ["disabled", "high", "max"]}, "maxOutputTokens": {"max": 128000}}
          }
        },
        {
          "modelMatch": ".*GLM-5-Turbo.*",
          "config": {
            "properties": {
              "contextWindow": 200000,
              "inputFormat": {"supportsImage": false, "supportsVideo": false, "supportsPdf": false}
            },
            "optionSpecs": {"reasoningLevel": {"values": ["disabled", "enabled"]}, "maxOutputTokens": {"max": 64000}}
          }
        },
        {
          "modelMatch": ".*glm-5\\.3.*",
          "config": {
            "properties": {
              "contextWindow": 1000000,
              "inputFormat": {"supportsImage": false, "supportsVideo": false, "supportsPdf": false}
            },
            "optionSpecs": {"reasoningLevel": {"values": ["low", "high", "max"]}, "maxOutputTokens": {"max": 128000}}
          }
        },
        {
          "modelMatch": ".*glm-5\\.3-flash.*",
          "config": {"properties": {"inputFormat": {"supportsImage": true, "supportsVideo": true, "supportsPdf": true}}}
        },
        {
          "modelMatch": ".*glm-5\\.4.*",
          "config": {"properties": {"contextWindow": 500000}}
        }
      ],
      "modelApiRules": [],
      "providerSiteRules": [
        {
          "modelMatch": ".*",
          "apiTypeMatch": "anthropic-messages",
          "baseUrlMatch": "https://zcode\\.z\\.ai/api/v1/zcode-plan/anthropic/?",
          "config": {"properties": {"inputFormat": {"supportsImage": true, "supportsVideo": true}}}
        },
        {
          "modelMatch": ".*",
          "apiTypeMatch": "anthropic-messages",
          "baseUrlMatch": "https://zcode\\.z\\.ai/api/v1/zcode-plan/anthropic/?",
          "config": {"properties": {"supportsNativeWebSearch": true, "supportsMidConversationSystem": true}}
        }
      ],
      "templateModelRules": [],
      "builtinProviderModelRules": [
        {"providerId": "account:bigmodel-start-plan", "modelId": "GLM-5.4", "config": {"enabled": true}},
        {"providerId": "account:bigmodel-start-plan", "modelId": "GLM-5.3-Flash", "config": {"enabled": true}},
        {"providerId": "account:bigmodel-start-plan", "modelId": "GLM-5.2", "config": {"enabled": true}},
        {"providerId": "account:bigmodel-start-plan", "modelId": "GLM-5-Turbo", "config": {"enabled": true}}
      ]
    }
  }
}`

// startPlanRow is one row of the Start Plan, written out field for field.
type startPlanRow struct {
	ID              string
	ContextWindow   int64
	MaxOutputTokens int64
	Efforts         []string
	DefaultEffort   string
	Image           bool
	Video           bool
	PDF             bool
	Audio           bool
}

// startPlanRows are the four rows the Start Plan's provider rule resolves to.
var startPlanRows = []startPlanRow{
	{ID: "GLM-5.4", ContextWindow: 500000, MaxOutputTokens: 128000, Efforts: []string{"low", "high", "max"}, DefaultEffort: "max", Image: true, Video: true, PDF: true, Audio: false},
	{ID: "GLM-5.3-Flash", ContextWindow: 1000000, MaxOutputTokens: 128000, Efforts: []string{"low", "high", "max"}, DefaultEffort: "max", Image: true, Video: true, PDF: true, Audio: false},
	{ID: "GLM-5.2", ContextWindow: 1000000, MaxOutputTokens: 128000, Efforts: []string{"disabled", "high", "max"}, DefaultEffort: "max", Image: true, Video: true, PDF: false, Audio: false},
	{ID: "GLM-5-Turbo", ContextWindow: 200000, MaxOutputTokens: 64000, Efforts: []string{"disabled", "enabled"}, DefaultEffort: "enabled", Image: true, Video: true, PDF: false, Audio: false},
}

// resolveStartPlanDocument answers the effective rows of the Start Plan's
// provider rule.
func resolveStartPlanDocument(t *testing.T, document string) []zcodeModel {
	t.Helper()
	var parsed zcodeProviderDocument
	if err := json.Unmarshal([]byte(document), &parsed); err != nil {
		t.Fatalf("unmarshal document: %v", err)
	}
	resolution, err := resolveModelsFor(parsed, startPlanAccountProvider)
	if err != nil {
		t.Fatalf("resolve models: %v", err)
	}
	return resolution.Models
}

// TestStartPlanTheDocumentResolvesTheFourRows proves the Start Plan's own
// provider rule resolves to the four rows the plan offers, field for field.
func TestStartPlanTheDocumentResolvesTheFourRows(t *testing.T) {
	models := resolveStartPlanDocument(t, startPlanDocument)
	if len(models) != len(startPlanRows) {
		t.Fatalf("the document resolved %d rows, want %d", len(models), len(startPlanRows))
	}
	for index, want := range startPlanRows {
		got := models[index]
		if got.ID != want.ID {
			t.Fatalf("row %d = %q, want %q", index, got.ID, want.ID)
		}
		if got.ContextWindow != want.ContextWindow {
			t.Errorf("%s window = %d, want %d", want.ID, got.ContextWindow, want.ContextWindow)
		}
		if got.MaxOutputTokens != want.MaxOutputTokens {
			t.Errorf("%s output cap = %d, want %d", want.ID, got.MaxOutputTokens, want.MaxOutputTokens)
		}
		if strings.Join(got.Efforts, ",") != strings.Join(want.Efforts, ",") {
			t.Errorf("%s levels = %v, want %v", want.ID, got.Efforts, want.Efforts)
		}
		if got.DefaultEffort != want.DefaultEffort {
			t.Errorf("%s default level = %q, want %q", want.ID, got.DefaultEffort, want.DefaultEffort)
		}
		for kind, wantAnswer := range map[string]bool{
			"image": want.Image, "video": want.Video, "pdf": want.PDF, "audio": want.Audio,
		} {
			if got.Modalities[llm.Modality(kind)] != wantAnswer {
				t.Errorf("%s %s = %v, want %v", want.ID, kind, got.Modalities[llm.Modality(kind)], wantAnswer)
			}
		}
		for name, answer := range map[string]*bool{
			"tools": got.SupportsToolCall, "web search": got.SupportsNativeWebSearch,
			"mid-conversation system": got.SupportsMidConversationSystem, "json schema": got.SupportsJSONSchemaOutput,
		} {
			if answer == nil {
				t.Errorf("%s says nothing about %s", want.ID, name)
				continue
			}
			wantAnswer := name != "json schema"
			if *answer != wantAnswer {
				t.Errorf("%s %s = %v, want %v", want.ID, name, *answer, wantAnswer)
			}
		}
	}
}

// TestStartPlanTheShippedTableNamesTheSameRows proves the fallback table is
// the document's own result, so a machine that cannot reach the vendor still
// shows the same four rows.
func TestStartPlanTheShippedTableNamesTheSameRows(t *testing.T) {
	resolved := resolveStartPlanDocument(t, startPlanDocument)
	shipped := staticStartPlanModels()
	if len(shipped) != len(resolved) {
		t.Fatalf("the shipped table has %d rows, the document resolved %d", len(shipped), len(resolved))
	}
	for index := range resolved {
		if shipped[index].ID != resolved[index].ID {
			t.Errorf("row %d = %q, want %q", index, shipped[index].ID, resolved[index].ID)
		}
		if !shipped[index].FromStaticList {
			t.Errorf("%s does not say it came from the shipped table", shipped[index].ID)
		}
	}
	for _, row := range startPlanRows {
		model := findModel(t, shipped, row.ID)
		if model.ContextWindow != row.ContextWindow || model.MaxOutputTokens != row.MaxOutputTokens {
			t.Errorf("%s = %d/%d, want %d/%d", row.ID, model.ContextWindow, model.MaxOutputTokens, row.ContextWindow, row.MaxOutputTokens)
		}
		if strings.Join(model.Efforts, ",") != strings.Join(row.Efforts, ",") {
			t.Errorf("%s levels = %v, want %v", row.ID, model.Efforts, row.Efforts)
		}
	}
}

// TestStartPlanTheCodingPlanRowsAreUnchanged proves the resolver's second
// provider did not move the coding plan's own rows.
func TestStartPlanTheCodingPlanRowsAreUnchanged(t *testing.T) {
	models := resolveDocument(t, providerDocument)
	if len(models) != 3 {
		t.Fatalf("the coding plan resolved %d rows, want 3", len(models))
	}
	want := map[string]int64{
		"GLM-5.4":       500000,
		"GLM-5.3":       500000,
		"GLM-5.3-Flash": 1000000,
	}
	for id, window := range want {
		model := findModel(t, models, id)
		if model.ContextWindow != window {
			t.Errorf("%s window = %d, want %d", id, model.ContextWindow, window)
		}
		if model.MaxOutputTokens != 128000 {
			t.Errorf("%s output cap = %d, want 128000", id, model.MaxOutputTokens)
		}
	}
	// The Start Plan's models are not the coding plan's: the two plans offer
	// different sets out of the same document.
	for _, model := range models {
		if model.ID == "GLM-5.2" || model.ID == "GLM-5-Turbo" {
			t.Errorf("the coding plan resolved %q, which is the Start Plan's", model.ID)
		}
	}
}

// --- the balance ------------------------------------------------------------

// balanceAnswer is a balance envelope with the given plans and buckets.
func balanceAnswer(serverTime int64, plans, buckets string) string {
	return fmt.Sprintf(`{"code":0,"data":{"server_time":%d,"plans":[%s],"balances":[%s]}}`, serverTime, plans, buckets)
}

// startPlanBalancePlan is one plan entry of a balance answer.
func startPlanBalancePlan(id, name, status string, endsAt int64) string {
	return fmt.Sprintf(`{"plan_id":%q,"name":%q,"status":%q,"starts_at":1790000000,"ends_at":%d}`, id, name, status, endsAt)
}

// startPlanBalanceBucket is one bucket of a balance answer.
func startPlanBalanceBucket(name string, capabilities []string, total, remaining int64, expiresAt int64) string {
	quoted := make([]string, 0, len(capabilities))
	for _, capability := range capabilities {
		quoted = append(quoted, fmt.Sprintf("%q", capability))
	}
	return fmt.Sprintf(`{"entitlement_id":"ent-1","show_name":%q,"meter":"model_usage","unit_type":"token","capabilities":[%s],"total_units":%d,"used_units":0,"remaining_units":%d,"available_units":%d,"reserved_units":0,"period_start":1790000000,"period_end":%d,"expires_at":%d,"bucket_id":"b-1","plan_id":"plan-1","user_plan_id":"up-1"}`,
		name, strings.Join(quoted, ","), total, remaining, remaining, expiresAt, expiresAt)
}

// startPlanMock is the synthetic ZCode the Start Plan tests talk to.
type startPlanMock struct {
	mu sync.Mutex
	// balanceBody is the answer the balance endpoint gives.
	balanceBody string
	// balanceByAuth answers the balance endpoint per Authorization header
	// when it names the caller, falling back to balanceBody.
	balanceByAuth map[string]string
	// balanceStatus is the status the balance endpoint answers with.
	balanceStatus int
	// authorization is the Authorization header the last balance call carried.
	authorization string
	// deviceMid is the device id header the last balance call carried.
	deviceMid string
	// calls counts the balance calls.
	calls int
	// oauthInitBody is the answer the OAuth init endpoint gives.
	oauthInitBody string
	// oauthPollBodies are the answers the OAuth poll endpoint gives, in
	// order; the last one repeats.
	oauthPollBodies []string
	// oauthPollCalls and oauthInitCalls count the OAuth calls.
	oauthPollCalls int
	oauthInitCalls int
}

// handler answers the balance endpoint, the OAuth endpoints and the
// inference endpoint.
func (m *startPlanMock) handler(t *testing.T) http.Handler {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/oauth/cli/init", func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		m.oauthInitCalls++
		body := m.oauthInitBody
		m.mu.Unlock()
		writeJSON(w, body)
	})
	mux.HandleFunc("/api/v1/oauth/cli/poll/", func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		index := m.oauthPollCalls
		m.oauthPollCalls++
		body := ""
		if len(m.oauthPollBodies) > 0 {
			if index < len(m.oauthPollBodies) {
				body = m.oauthPollBodies[index]
			} else {
				body = m.oauthPollBodies[len(m.oauthPollBodies)-1]
			}
		}
		m.mu.Unlock()
		writeJSON(w, body)
	})
	mux.HandleFunc(startPlanBalancePath, func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		m.calls++
		m.authorization = r.Header.Get(headerAuthorization)
		m.deviceMid = r.Header.Get(headerDeviceMid)
		body := m.balanceBody
		if named, ok := m.balanceByAuth[m.authorization]; ok {
			body = named
		}
		status := m.balanceStatus
		m.mu.Unlock()
		if status != 0 && status != http.StatusOK {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"code":401,"msg":"unauthorized"}`))
			return
		}
		writeJSON(w, body)
	})
	mux.HandleFunc("/v1/messages", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, `{"type":"message","role":"assistant","content":[{"type":"text","text":"ok"}]}`)
	})
	return mux
}

// seenInitCalls counts the OAuth init calls.
func (m *startPlanMock) seenInitCalls() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.oauthInitCalls
}

// seenDeviceMid is the device id header the last balance call carried.
func (m *startPlanMock) seenDeviceMid() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.deviceMid
}

// seenAuthorization is the Authorization header the last balance call carried.
func (m *startPlanMock) seenAuthorization() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.authorization
}

// TestStartPlanBalanceReadsThePerModelBuckets proves the balance answer
// becomes one row per model, with the remaining share and the daily reset.
func TestStartPlanBalanceReadsThePerModelBuckets(t *testing.T) {
	reset := int64(1790003600)
	mock := &startPlanMock{balanceBody: balanceAnswer(1790000000,
		startPlanBalancePlan("zcode-start-plan-1", "ZCODE WEEKEND BUILD", "active", 1790100000),
		startPlanBalanceBucket("GLM-5.4", []string{"model:GLM-5.4"}, 100000000, 100000000, reset)+
			","+startPlanBalanceBucket("GLM-5.3-Flash", []string{"model:GLM-5.3-Flash"}, 100000000, 25000000, reset))}
	withServer(t, mock.handler(t))
	db := testState(t)
	home := t.TempDir()
	storeCredential(t, db, home, signedIn(home))

	usage, found, err := (startPlanSubscription{}).Usage(context.Background(), subscription.Env{DB: db, Home: home})
	if err != nil {
		t.Fatalf("usage: %v", err)
	}
	if !found {
		t.Fatal("a signed-in machine reported no balance")
	}
	if len(usage.Models) != 2 {
		t.Fatalf("the usage holds %d models, want 2", len(usage.Models))
	}
	first := usage.Models[0]
	if first.Model != "GLM-5.4" || first.Name != "GLM-5.4" {
		t.Errorf("the first model = %q/%q, want GLM-5.4", first.Model, first.Name)
	}
	if first.RemainingPercent == nil || *first.RemainingPercent != 100 {
		t.Errorf("the first share = %v, want 100", first.RemainingPercent)
	}
	if first.RemainingUnits == nil || *first.RemainingUnits != 100000000 {
		t.Errorf("the first remaining = %v, want 100000000", first.RemainingUnits)
	}
	if first.TotalUnits == nil || *first.TotalUnits != 100000000 {
		t.Errorf("the first total = %v, want 100000000", first.TotalUnits)
	}
	if !first.ResetsAt.Equal(time.Unix(reset, 0).UTC()) {
		t.Errorf("the first reset = %s, want %s", first.ResetsAt, time.Unix(reset, 0).UTC())
	}
	second := usage.Models[1]
	if second.RemainingPercent == nil || *second.RemainingPercent != 25 {
		t.Errorf("the second share = %v, want 25", second.RemainingPercent)
	}
	// The credential travels as a Bearer credential.
	if got := mock.seenAuthorization(); got != "Bearer zcode-jwt" {
		t.Errorf("the Authorization header = %q, want the Bearer credential", got)
	}
	// The vendor refuses a Start Plan call that carries no device id, so
	// the read carries this install's own.
	mid, err := deviceMid(home)
	if err != nil {
		t.Fatalf("device id: %v", err)
	}
	if got := mock.seenDeviceMid(); got != mid {
		t.Errorf("the device id header = %q, want this install's own %q", got, mid)
	}
}

// TestStartPlanBalanceKeepsTheVendorsOrder proves the buckets keep the order
// the vendor sent them in.
func TestStartPlanBalanceKeepsTheVendorsOrder(t *testing.T) {
	mock := &startPlanMock{balanceBody: balanceAnswer(1790000000,
		startPlanBalancePlan("zcode-start-plan-1", "ZCODE WEEKEND BUILD", "active", 1790100000),
		startPlanBalanceBucket("GLM-5-Turbo", []string{"model:GLM-5-Turbo"}, 100, 100, 1790003600)+
			","+startPlanBalanceBucket("GLM-5.4", []string{"model:GLM-5.4"}, 100, 100, 1790003600))}
	withServer(t, mock.handler(t))
	db := testState(t)
	home := t.TempDir()
	storeCredential(t, db, home, signedIn(home))

	usage, _, err := (startPlanSubscription{}).Usage(context.Background(), subscription.Env{DB: db, Home: home})
	if err != nil {
		t.Fatalf("usage: %v", err)
	}
	if len(usage.Models) != 2 {
		t.Fatalf("the usage holds %d models, want 2", len(usage.Models))
	}
	if usage.Models[0].Model != "GLM-5-Turbo" || usage.Models[1].Model != "GLM-5.4" {
		t.Errorf("the models = %q and %q, want the vendor's order", usage.Models[0].Model, usage.Models[1].Model)
	}
}

// TestStartPlanTheShareIsTheRemainingOne proves the share is what is left of
// the total — the opposite sense of the coding plan's percentage — and that it
// is rounded and clamped.
func TestStartPlanTheShareIsTheRemainingOne(t *testing.T) {
	cases := []struct {
		remaining, total int64
		want             int
	}{
		{remaining: 100, total: 100, want: 100},
		{remaining: 0, total: 100, want: 0},
		{remaining: 1, total: 3, want: 33},
		{remaining: 2, total: 3, want: 67},
		{remaining: 7, total: 10, want: 70},
		{remaining: 200, total: 100, want: 100},
		{remaining: -5, total: 100, want: 0},
	}
	for _, c := range cases {
		remaining, total := c.remaining, c.total
		share := remainingShare(&remaining, &total)
		if share == nil {
			t.Fatalf("the share of %d of %d is none", c.remaining, c.total)
		}
		if *share != c.want {
			t.Errorf("the share of %d of %d = %d, want %d", c.remaining, c.total, *share, c.want)
		}
	}
	// A bucket with no total states no share at all.
	if share := remainingShare(nil, nil); share != nil {
		t.Errorf("the share of nothing = %v, want none", *share)
	}
	noTotal := int64(10)
	if share := remainingShare(&noTotal, nil); share != nil {
		t.Errorf("the share without a total = %v, want none", *share)
	}
	zeroTotal := int64(0)
	if share := remainingShare(&noTotal, &zeroTotal); share != nil {
		t.Errorf("the share of a zero total = %v, want none", *share)
	}
}

// TestStartPlanABucketWithoutADisplayName proves the model's own id carries
// the row when the vendor names no display name.
func TestStartPlanABucketWithoutADisplayName(t *testing.T) {
	mock := &startPlanMock{balanceBody: balanceAnswer(1790000000,
		startPlanBalancePlan("zcode-start-plan-1", "ZCODE WEEKEND BUILD", "active", 1790100000),
		`{"entitlement_id":"ent-1","meter":"model_usage","unit_type":"token","capabilities":["model:GLM-5.2"],"total_units":1000,"remaining_units":500,"expires_at":1790003600}`)}
	withServer(t, mock.handler(t))
	db := testState(t)
	home := t.TempDir()
	storeCredential(t, db, home, signedIn(home))

	usage, _, err := (startPlanSubscription{}).Usage(context.Background(), subscription.Env{DB: db, Home: home})
	if err != nil {
		t.Fatalf("usage: %v", err)
	}
	if len(usage.Models) != 1 {
		t.Fatalf("the usage holds %d models, want 1", len(usage.Models))
	}
	if usage.Models[0].Model != "GLM-5.2" {
		t.Errorf("the model = %q, want GLM-5.2", usage.Models[0].Model)
	}
	if usage.Models[0].Name != "" {
		t.Errorf("the display name = %q, want none", usage.Models[0].Name)
	}
	if usage.Models[0].RemainingPercent == nil || *usage.Models[0].RemainingPercent != 50 {
		t.Errorf("the share = %v, want 50", usage.Models[0].RemainingPercent)
	}
}

// TestStartPlanThePlanSelection proves the current plan is the active Start
// Plan, that an ended one counts as expired and that an account holding none
// is an answer rather than a failure.
func TestStartPlanThePlanSelection(t *testing.T) {
	cases := []struct {
		name     string
		plans    string
		server   int64
		wantPlan bool
	}{
		{name: "the active Start Plan", plans: startPlanBalancePlan("zcode-start-plan-1", "ZCODE WEEKEND BUILD", "active", 1790100000), server: 1790000000, wantPlan: true},
		{name: "an inactive plan", plans: startPlanBalancePlan("zcode-start-plan-1", "ZCODE WEEKEND BUILD", "expired", 1790100000), server: 1790000000, wantPlan: false},
		{name: "another plan", plans: startPlanBalancePlan("glm-coding-plan-1", "GLM CODING PLAN", "active", 1790100000), server: 1790000000, wantPlan: false},
		{name: "an ended plan", plans: startPlanBalancePlan("zcode-start-plan-1", "ZCODE WEEKEND BUILD", "active", 1789999999), server: 1790000000, wantPlan: false},
		{name: "no plan at all", plans: "", server: 1790000000, wantPlan: false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			mock := &startPlanMock{balanceBody: balanceAnswer(c.server, c.plans, "")}
			withServer(t, mock.handler(t))
			db := testState(t)
			home := t.TempDir()
			storeCredential(t, db, home, signedIn(home))

			usage, found, err := (startPlanSubscription{}).Usage(context.Background(), subscription.Env{DB: db, Home: home})
			if err != nil {
				t.Fatalf("usage: %v", err)
			}
			if !found {
				t.Fatal("a signed-in machine reported no balance")
			}
			if len(usage.Models) != 0 {
				t.Errorf("the usage holds %d models, want none", len(usage.Models))
			}
			creds, _, err := loadCredentials(context.Background(), db, home)
			if err != nil {
				t.Fatalf("loadCredentials: %v", err)
			}
			// A NoPlan snapshot (plan 500) is not a cached plan: the account
			// holds none, which is what wantPlan answers.
			hasPlan := creds.StartPlan != nil && !creds.StartPlan.NoPlan
			if hasPlan != c.wantPlan {
				t.Errorf("the cached plan = %v, want %v", hasPlan, c.wantPlan)
			}
		})
	}
}

// TestStartPlanTheCredentialCachesThePlan proves the plan's name and its end
// land in the shared credential record, so the account can name the plan
// locally.
func TestStartPlanTheCredentialCachesThePlan(t *testing.T) {
	endsAt := int64(1790100000)
	mock := &startPlanMock{balanceBody: balanceAnswer(1790000000,
		startPlanBalancePlan("zcode-start-plan-1", "ZCODE WEEKEND BUILD", "active", endsAt),
		startPlanBalanceBucket("GLM-5.4", []string{"model:GLM-5.4"}, 100, 100, 1790003600))}
	withServer(t, mock.handler(t))
	db := testState(t)
	home := t.TempDir()
	storeCredential(t, db, home, signedIn(home))
	env := subscription.Env{DB: db, Home: home}

	if _, _, err := (startPlanSubscription{}).Usage(context.Background(), env); err != nil {
		t.Fatalf("usage: %v", err)
	}
	creds, _, err := loadCredentials(context.Background(), db, home)
	if err != nil {
		t.Fatalf("loadCredentials: %v", err)
	}
	if creds.StartPlan == nil {
		t.Fatal("the plan was not cached")
	}
	if creds.StartPlan.Name != "ZCODE WEEKEND BUILD" {
		t.Errorf("the cached name = %q, want the plan's own name", creds.StartPlan.Name)
	}
	if !creds.StartPlan.ExpiresAt.Equal(time.Unix(endsAt, 0).UTC()) {
		t.Errorf("the cached end = %s, want %s", creds.StartPlan.ExpiresAt, time.Unix(endsAt, 0).UTC())
	}
	if creds.StartPlan.SeenAt.IsZero() {
		t.Error("the cache does not say when it was seen")
	}

	// The account reads the cached plan: the name is the plan's own, and the
	// end rides beside it.
	account, ok, err := (startPlanSubscription{}).Account(context.Background(), env)
	if err != nil {
		t.Fatalf("Account = %v, want no error", err)
	}
	if !ok {
		t.Fatal("the account was not named")
	}
	if account.Name != "Tester" {
		t.Errorf("the name = %q, want Tester", account.Name)
	}
	if account.Detail != "ZCODE WEEKEND BUILD" {
		t.Errorf("the detail = %q, want the plan's own name", account.Detail)
	}
	if !account.PlanExpiresAt.Equal(time.Unix(endsAt, 0).UTC()) {
		t.Errorf("the plan end = %s, want %s", account.PlanExpiresAt, time.Unix(endsAt, 0).UTC())
	}
}

// TestStartPlanAnAccountWithoutACachedPlanNamesTheAccountAlone proves a
// machine that never read the balance has no plan to name.
func TestStartPlanAnAccountWithoutACachedPlanNamesTheAccountAlone(t *testing.T) {
	db := testState(t)
	home := t.TempDir()
	storeCredential(t, db, home, signedIn(home))
	account, ok, err := (startPlanSubscription{}).Account(context.Background(), subscription.Env{DB: db, Home: home})
	if err != nil {
		t.Fatalf("Account = %v, want no error", err)
	}
	if !ok {
		t.Fatal("the account was not named")
	}
	if account.Detail != "" {
		t.Errorf("the detail = %q, want none", account.Detail)
	}
	if !account.PlanExpiresAt.IsZero() {
		t.Errorf("the plan end = %s, want none", account.PlanExpiresAt)
	}
}

// TestStartPlanTheBalanceRefusalIsReported proves a failed envelope is an
// error carrying the vendor's own message, and that a refused credential is
// a dead sign-in.
func TestStartPlanTheBalanceRefusalIsReported(t *testing.T) {
	mock := &startPlanMock{balanceBody: `{"code":1001,"msg":"no start plan here"}`}
	withServer(t, mock.handler(t))
	db := testState(t)
	home := t.TempDir()
	storeCredential(t, db, home, signedIn(home))
	env := subscription.Env{DB: db, Home: home}

	_, _, err := (startPlanSubscription{}).Usage(context.Background(), env)
	if err == nil {
		t.Fatal("the refusal was not reported")
	}
	if !errors.Is(err, ErrLoginRejected) {
		t.Errorf("the failure = %v, want the refusal", err)
	}
	if !strings.Contains(err.Error(), "no start plan here") {
		t.Errorf("the failure = %v, want the vendor's own message", err)
	}
	check := (startPlanSubscription{}).Probe(context.Background(), env)
	if check.State != turn.SignInDead {
		t.Errorf("the probe = %v, want dead", check.State)
	}
}

// TestStartPlanAStatusFailureIsReported proves the vendor's status codes are
// told apart: a refused credential is dead, a busy vendor is unreachable.
func TestStartPlanAStatusFailureIsReported(t *testing.T) {
	cases := []struct {
		status int
		want   turn.SignInState
	}{
		{status: http.StatusUnauthorized, want: turn.SignInDead},
		{status: http.StatusForbidden, want: turn.SignInDead},
		{status: http.StatusInternalServerError, want: turn.SignInUnreachable},
		{status: http.StatusTooManyRequests, want: turn.SignInUnreachable},
	}
	for _, c := range cases {
		mock := &startPlanMock{balanceStatus: c.status}
		withServer(t, mock.handler(t))
		db := testState(t)
		home := t.TempDir()
		storeCredential(t, db, home, signedIn(home))

		check := (startPlanSubscription{}).Probe(context.Background(), subscription.Env{DB: db, Home: home})
		if check.State != c.want {
			t.Errorf("the probe for %d = %v, want %v", c.status, check.State, c.want)
		}
	}
}

// TestStartPlanWithoutASignInReportsNothing proves a machine with no
// credential asks the vendor nothing.
func TestStartPlanWithoutASignInReportsNothing(t *testing.T) {
	mock := &startPlanMock{balanceBody: balanceAnswer(1790000000, "", "")}
	withServer(t, mock.handler(t))
	db := testState(t)
	env := subscription.Env{DB: db, Home: t.TempDir()}

	usage, found, err := (startPlanSubscription{}).Usage(context.Background(), env)
	if err != nil {
		t.Fatalf("usage: %v", err)
	}
	if found {
		t.Error("a machine without a sign-in reported a balance")
	}
	if len(usage.Models) != 0 {
		t.Errorf("the usage holds %d models, want none", len(usage.Models))
	}
	if mock.calls != 0 {
		t.Errorf("the vendor was asked %d times; no sign-in means no vendor call", mock.calls)
	}
	check := (startPlanSubscription{}).Probe(context.Background(), env)
	if check.State != turn.SignInMissing {
		t.Errorf("the probe = %v, want missing", check.State)
	}
}

// --- the model snapshot ------------------------------------------------------

// startPlanQuotaBalance is a balance answer with three buckets: GLM-5.4 with
// quota, GLM-5.3-Flash with none left, and GLM-5.2 with neither unit count
// the vendor could have stated.
func startPlanQuotaBalance(glm54Remaining int64) string {
	flash := startPlanBalanceBucket("GLM-5.3-Flash", []string{"model:GLM-5.3-Flash"}, 100000000, 0, 1790003600)
	// A bucket that states neither an available nor a remaining count.
	glm52 := `{"entitlement_id":"ent-3","show_name":"GLM-5.2","meter":"model_usage","unit_type":"token","capabilities":["model:GLM-5.2"],"total_units":1000,"used_units":0,"expires_at":1790003600}`
	return balanceAnswer(1790000000,
		startPlanBalancePlan("zcode-v3-start-plan-1211-1", "ZCODE WEEKEND BUILD", "active", 1790100000),
		startPlanBalanceBucket("GLM-5.4", []string{"model:glm-5.4"}, 100000000, glm54Remaining, 1790003600)+
			","+flash+","+glm52)
}

// TestStartPlanTheSnapshotKeepsTheBuckets proves one balance read fills the
// credential's model snapshot with one entry per bucket, in the vendor's own
// order: what the bucket meters, as the vendor spells it, and what may still
// be spent of it.
func TestStartPlanTheSnapshotKeepsTheBuckets(t *testing.T) {
	mock := &startPlanMock{balanceBody: startPlanQuotaBalance(8261526)}
	withServer(t, mock.handler(t))
	db := testState(t)
	home := t.TempDir()
	storeCredential(t, db, home, signedIn(home))

	if _, _, err := (startPlanSubscription{}).Usage(context.Background(), subscription.Env{DB: db, Home: home}); err != nil {
		t.Fatalf("usage: %v", err)
	}
	creds, _, err := loadCredentials(context.Background(), db, home)
	if err != nil {
		t.Fatalf("loadCredentials: %v", err)
	}
	if creds.StartPlan == nil {
		t.Fatal("the snapshot was not cached")
	}
	models := creds.StartPlan.Models
	if len(models) != 3 {
		t.Fatalf("the snapshot holds %d models, want 3", len(models))
	}
	want := []zcodeStartPlanModel{
		{Model: "GLM-5.4", Capability: "model:glm-5.4", Available: 8261526},
		{Model: "GLM-5.3-Flash", Capability: "model:GLM-5.3-Flash", Available: 0},
		{Model: "GLM-5.2", Capability: "model:GLM-5.2", Available: 0},
	}
	for index, wantModel := range want {
		if models[index] != wantModel {
			t.Errorf("model %d = %+v, want %+v", index, models[index], wantModel)
		}
	}
}

// TestStartPlanTheSnapshotRewritesOnlyOnAQuotaChange proves the numbers
// moving inside the buckets cost no credential write, while a model gaining
// or losing its quota — and a plan renaming or ending — each rewrite it.
func TestStartPlanTheSnapshotRewritesOnlyOnAQuotaChange(t *testing.T) {
	cases := []struct {
		name        string
		nextBalance string
		wantRewrite bool
	}{
		{name: "numbers alone are not a change", nextBalance: startPlanQuotaBalance(5000000), wantRewrite: false},
		{name: "a model losing its quota is a change", nextBalance: startPlanQuotaBalance(0), wantRewrite: true},
		{name: "the plan renaming is a change", nextBalance: balanceAnswer(1790000000,
			startPlanBalancePlan("zcode-v3-start-plan-1211-2", "ZCODE WEEKEND BUILD 2", "active", 1790100000),
			startPlanBalanceBucket("GLM-5.4", []string{"model:glm-5.4"}, 100000000, 8261526, 1790003600)), wantRewrite: true},
		{name: "the plan ending is a change", nextBalance: balanceAnswer(1790000000,
			startPlanBalancePlan("zcode-v3-start-plan-1211-1", "ZCODE WEEKEND BUILD", "active", 1790100500),
			startPlanBalanceBucket("GLM-5.4", []string{"model:glm-5.4"}, 100000000, 8261526, 1790003600)), wantRewrite: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			mock := &startPlanMock{balanceBody: startPlanQuotaBalance(8261526)}
			withServer(t, mock.handler(t))
			db := testState(t)
			home := t.TempDir()
			storeCredential(t, db, home, signedIn(home))
			env := subscription.Env{DB: db, Home: home}

			if _, _, err := (startPlanSubscription{}).Usage(context.Background(), env); err != nil {
				t.Fatalf("first usage: %v", err)
			}
			cached, _, err := loadCredentials(context.Background(), db, home)
			if err != nil {
				t.Fatalf("loadCredentials: %v", err)
			}

			mock.mu.Lock()
			mock.balanceBody = c.nextBalance
			mock.mu.Unlock()
			if _, _, err := (startPlanSubscription{}).Usage(context.Background(), env); err != nil {
				t.Fatalf("second usage: %v", err)
			}
			rewritten, _, err := loadCredentials(context.Background(), db, home)
			if err != nil {
				t.Fatalf("loadCredentials: %v", err)
			}
			// SeenAt is rebuilt on every snapshot the cache writes, so
			// it is the mark of a rewrite; UpdatedAt is not (the record
			// the sign-in wrote keeps its own).
			changed := !rewritten.StartPlan.SeenAt.Equal(cached.StartPlan.SeenAt)
			if changed != c.wantRewrite {
				t.Errorf("the record was rewritten = %v, want %v", changed, c.wantRewrite)
			}
		})
	}
}

// startPlanSnapshotCredential is a sign-in whose snapshot holds one plan and
// the buckets named, ready for the Offers tests.
func startPlanSnapshotCredential(home string, models ...zcodeStartPlanModel) zcodeCredential {
	creds := signedIn(home)
	creds.StartPlan = &zcodeStartPlanSnapshot{
		Name:      "ZCODE WEEKEND BUILD",
		ExpiresAt: time.Unix(1790100000, 0).UTC(),
		SeenAt:    time.Now().UTC(),
		Models:    models,
	}
	return creds
}

// TestStartPlanTheOffersKeepTheQuotedModels proves the model list a surface
// chooses from holds exactly the models the plan still meters with quota:
// a machine with no snapshot sees the full list, a bucket with an empty
// quota hides its model, a bucket name matches its model case-insensitively
// and an all-spent plan offers nothing — as an answer, not an error.
func TestStartPlanTheOffersKeepTheQuotedModels(t *testing.T) {
	quota := func(available int64) []zcodeStartPlanModel {
		return []zcodeStartPlanModel{{Model: "GLM-5.4", Capability: "model:glm-5.4", Available: available}}
	}
	cases := []struct {
		name       string
		snapshot   []zcodeStartPlanModel
		wantModels []string
	}{
		{
			name:       "no snapshot keeps the full list",
			snapshot:   nil,
			wantModels: []string{"GLM-5.4", "GLM-5.3-Flash", "GLM-5.2", "GLM-5-Turbo"},
		},
		{
			name:       "only the quoted model is offered",
			snapshot:   quota(8261526),
			wantModels: []string{"GLM-5.4"},
		},
		{
			name:       "a case-different bucket name is the same model",
			snapshot:   []zcodeStartPlanModel{{Model: "glm-5.4", Capability: "model:GLM-5.4", Available: 1}},
			wantModels: []string{"GLM-5.4"},
		},
		{
			name:       "a capability alone names the model",
			snapshot:   []zcodeStartPlanModel{{Model: "GLM-5.4 旗舰", Capability: "model:glm-5.4", Available: 7}},
			wantModels: []string{"GLM-5.4"},
		},
		{
			name:       "an all-spent plan offers nothing, without an error",
			snapshot:   quota(0),
			wantModels: []string{},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			// The vendor refuses the document read, so the listing comes
			// from the shipped table: four rows, hermetically.
			mock := &startPlanMock{balanceStatus: http.StatusInternalServerError}
			withServer(t, mock.handler(t))
			db := testState(t)
			home := t.TempDir()
			creds := signedIn(home)
			if c.snapshot != nil {
				creds = startPlanSnapshotCredential(home, c.snapshot...)
			}
			storeCredential(t, db, home, creds)

			offers, err := (startPlanSubscription{}).Offers(context.Background(), subscription.Env{DB: db, Home: home})
			if err != nil {
				t.Fatalf("Offers: %v", err)
			}
			got := make([]string, 0, len(offers))
			for _, offer := range offers {
				got = append(got, offer.Model)
			}
			if strings.Join(got, ",") != strings.Join(c.wantModels, ",") {
				t.Errorf("the offers = %v, want %v", got, c.wantModels)
			}
		})
	}
}

// TestStartPlanAnOldSnapshotReadsAsTheFullList proves a credential record
// written before the snapshot kept models reads back and offers everything:
// the field's absence is the documented fallback, not an empty list.
func TestStartPlanAnOldSnapshotReadsAsTheFullList(t *testing.T) {
	mock := &startPlanMock{balanceStatus: http.StatusInternalServerError}
	withServer(t, mock.handler(t))
	db := testState(t)
	home := t.TempDir()
	creds := signedIn(home)
	creds.StartPlan = &zcodeStartPlanSnapshot{
		Name:      "ZCODE WEEKEND BUILD",
		ExpiresAt: time.Unix(1790100000, 0).UTC(),
		SeenAt:    time.Now().UTC(),
	}
	raw, err := json.Marshal(creds)
	if err != nil {
		t.Fatalf("marshal credential: %v", err)
	}
	if strings.Contains(string(raw), `"models"`) {
		t.Fatalf("the old record must not carry models: %s", raw)
	}
	if err := json.Unmarshal(raw, &creds); err != nil {
		t.Fatalf("unmarshal credential: %v", err)
	}
	storeCredential(t, db, home, creds)

	offers, err := (startPlanSubscription{}).Offers(context.Background(), subscription.Env{DB: db, Home: home})
	if err != nil {
		t.Fatalf("Offers: %v", err)
	}
	if len(offers) != 4 {
		t.Errorf("the offers hold %d models, want the full 4", len(offers))
	}
}

// TestStartPlanTheProbeCachesTheModels proves the probe — the read the
// sign-in wizard makes before offering models — leaves the snapshot behind it,
// so the offers that follow are already filtered.
func TestStartPlanTheProbeCachesTheModels(t *testing.T) {
	mock := &startPlanMock{balanceBody: startPlanQuotaBalance(8261526)}
	withServer(t, mock.handler(t))
	db := testState(t)
	home := t.TempDir()
	storeCredential(t, db, home, signedIn(home))
	env := subscription.Env{DB: db, Home: home}

	check := (startPlanSubscription{}).Probe(context.Background(), env)
	if check.State != turn.SignInUsable {
		t.Fatalf("the probe = %v, want usable", check.State)
	}

	creds, _, err := loadCredentials(context.Background(), db, home)
	if err != nil {
		t.Fatalf("loadCredentials: %v", err)
	}
	if creds.StartPlan == nil || len(creds.StartPlan.Models) != 3 {
		t.Fatalf("the snapshot after the probe holds %v, want 3 buckets", creds.StartPlan)
	}

	offers, err := (startPlanSubscription{}).Offers(context.Background(), env)
	if err != nil {
		t.Fatalf("Offers: %v", err)
	}
	if len(offers) != 1 || offers[0].Model != "GLM-5.4" {
		t.Errorf("the offers after the probe = %v, want GLM-5.4 alone", offers)
	}
}

// TestStartPlanTheCredentialFileCarriesThePlanSnapshot proves the cached
// plan survives in the credential file, and that the file holds no secret but
// the ones the sign-in already held.
func TestStartPlanTheCredentialFileCarriesThePlanSnapshot(t *testing.T) {
	db := testState(t)
	home := t.TempDir()
	storeCredential(t, db, home, signedIn(home))
	creds := signedIn(home)
	creds.StartPlan = &zcodeStartPlanSnapshot{
		Name:      "ZCODE WEEKEND BUILD",
		ExpiresAt: time.Unix(1790100000, 0).UTC(),
		SeenAt:    time.Now().UTC(),
		Models: []zcodeStartPlanModel{
			{Model: "GLM-5.4", Capability: "model:glm-5.4", Available: 8261526},
		},
	}
	storeCredential(t, db, home, creds)

	raw, err := os.ReadFile(credentialPath(home))
	if err != nil {
		t.Fatalf("read the credential file: %v", err)
	}
	if !strings.Contains(string(raw), "ZCODE WEEKEND BUILD") {
		t.Errorf("the credential file does not carry the plan: %s", string(raw))
	}
	// The model snapshot rides in the same record, so a fresh process
	// filters the offers without asking the vendor first.
	var filed zcodeCredential
	if err := json.Unmarshal(raw, &filed); err != nil {
		t.Fatalf("the credential file is not readable: %v", err)
	}
	if filed.StartPlan == nil || len(filed.StartPlan.Models) != 1 ||
		filed.StartPlan.Models[0].Model != "GLM-5.4" || filed.StartPlan.Models[0].Available != 8261526 {
		t.Errorf("the credential file does not carry the model snapshot: %s", string(raw))
	}
}

// --- the transport ----------------------------------------------------------

// startPlanTransportServer is the synthetic endpoint the Start Plan transport
// talks to.
type startPlanTransportServer struct {
	server *httptest.Server

	mu       sync.Mutex
	requests []recordedRequest
}

// newStartPlanTransportServer starts the synthetic endpoint.
func newStartPlanTransportServer(t *testing.T) *startPlanTransportServer {
	t.Helper()
	saveKnobs(t)
	v := &startPlanTransportServer{}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/messages", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		v.mu.Lock()
		v.requests = append(v.requests, recordedRequest{Method: r.Method, Path: r.URL.Path, Header: r.Header.Clone(), Body: body})
		v.mu.Unlock()
		writeJSON(w, `{"type":"message","role":"assistant","content":[{"type":"text","text":"ok"}]}`)
	})
	v.server = httptest.NewServer(mux)
	t.Cleanup(v.server.Close)
	return v
}

// seen returns the requests the endpoint saw.
func (v *startPlanTransportServer) seen() []recordedRequest {
	v.mu.Lock()
	defer v.mu.Unlock()
	out := make([]recordedRequest, len(v.requests))
	copy(out, v.requests)
	return out
}

// testStartPlanTransport builds a Start Plan transport pointed at one
// endpoint, with one synthetic sign-in stored.
func testStartPlanTransport(t *testing.T, v *startPlanTransportServer) *startPlanTransport {
	t.Helper()
	db := testState(t)
	home := t.TempDir()
	storeCredential(t, db, home, signedIn(home))
	transport := newStartPlanTransport(home, db, v.server.URL, 32000, "", defaultModelEffort, bigModelStore)
	return transport
}

// doStartPlanRequest sends one request through the transport.
func doStartPlanRequest(t *testing.T, transport *startPlanTransport, ctx context.Context, body []byte) (*http.Response, error) {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, transport.BaseURL+startPlanInferencePath, bytes.NewReader(body))
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	return transport.RoundTrip(req)
}

// TestStartPlanTransportSendsTheProtocolHeaders proves the request is the
// official desktop client's: the seventeen headers the vendor's gate reads,
// the credential in Authorization alone, and no signature, no device header
// and no key header.
func TestStartPlanTransportSendsTheProtocolHeaders(t *testing.T) {
	v := newStartPlanTransportServer(t)
	transport := testStartPlanTransport(t, v)
	ctx := llm.WithAgentSessionID(context.Background(), "sess_8f0e91a2-3b4c-4d5e-8f60-1a2b3c4d5e6f")
	resp, err := doStartPlanRequest(t, transport, ctx, inferenceBody())
	if err != nil {
		t.Fatalf("round trip: %v", err)
	}
	defer resp.Body.Close()

	seen := v.seen()
	if len(seen) != 1 {
		t.Fatalf("the endpoint saw %d requests, want 1", len(seen))
	}
	header := seen[0].Header
	want := map[string]string{
		headerAnthropicVer:   zcodeAnthropicVersion,
		headerContentType:    "application/json",
		headerUserAgent:      startPlanUserAgent,
		headerReferer:        zcodeReferer,
		headerAppVersion:     protocolVersion,
		headerTitle:          startPlanTitle,
		headerReleaseChannel: zcodeReleaseChannel,
		headerAgent:          zcodeAgent,
		headerQuerySource:    startPlanQuerySource,
		headerSessionType:    zcodeSessionTypeMain,
		headerAuthorization:  "Bearer zcode-jwt",
	}
	for name, value := range want {
		if got := header.Get(name); got != value {
			t.Errorf("%s = %q, want %q", name, got, value)
		}
	}
	for _, name := range []string{headerRequestID, headerQueryID, headerTraceID, headerSessionID, headerPlatform, headerOSCategory, headerOSVersion, headerLanguage, headerTimezone} {
		if strings.TrimSpace(header.Get(name)) == "" {
			t.Errorf("%s is empty", name)
		}
	}
	// The attribution ids the official client sends are UUIDs, and the
	// session header names the session the body's metadata names too.
	for _, name := range []string{headerRequestID, headerQueryID, headerTraceID, headerSessionID} {
		if _, err := uuid.Parse(header.Get(name)); err != nil {
			t.Errorf("%s = %q, want a UUID", name, header.Get(name))
		}
	}
	var body struct {
		System []struct {
			Text string `json:"text"`
		} `json:"system"`
		Metadata struct {
			UserID string `json:"user_id"`
		} `json:"metadata"`
	}
	decoder := json.NewDecoder(bytes.NewReader(seen[0].Body))
	decoder.UseNumber()
	if err := decoder.Decode(&body); err != nil {
		t.Fatalf("the sent body is not JSON: %v", err)
	}
	var userID struct {
		DeviceID  string `json:"device_id"`
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal([]byte(body.Metadata.UserID), &userID); err != nil {
		t.Fatalf("metadata.user_id = %q, want the compact JSON record: %v", body.Metadata.UserID, err)
	}
	if got := userID.SessionID; got != header.Get(headerSessionID) {
		t.Errorf("metadata.user_id session_id = %q, want the session header's %q", got, header.Get(headerSessionID))
	}
	mid, err := deviceMid(transport.Home)
	if err != nil {
		t.Fatalf("device id: %v", err)
	}
	if got := userID.DeviceID; got != mid {
		t.Errorf("metadata.user_id device_id = %q, want this install's own %q", got, mid)
	}
	// The gate reads the two official sections before anything else.
	if len(body.System) < 2 || body.System[0].Text != startPlanCLIPrefix || body.System[1].Text != startPlanIdentity {
		t.Errorf("the body's system does not open with the two official sections: %d blocks", len(body.System))
	}
	// The inference request carries no device header and no key header, and
	// it signs nothing.
	for _, name := range []string{
		headerDeviceMid, headerAPIKey,
		headerClientSig, headerClientPow, headerAppID, headerClientNonce, headerClientTs,
		headerClientVersion,
	} {
		if got := header.Get(name); got != "" {
			t.Errorf("%s = %q; the official Start Plan request carries none", name, got)
		}
	}
	if seen[0].Path != startPlanInferencePath {
		t.Errorf("the path = %q, want %q", seen[0].Path, startPlanInferencePath)
	}
}

// TestStartPlanTheOutboundRequestCarriesNoHarnessName is the guard the
// owner's ruling asks for: the request speaks as the ZCode client, so no
// header name, no header value and no client-built body member names the
// harness.
func TestStartPlanTheOutboundRequestCarriesNoHarnessName(t *testing.T) {
	v := newStartPlanTransportServer(t)
	transport := testStartPlanTransport(t, v)
	resp, err := doStartPlanRequest(t, transport, context.Background(), inferenceBody())
	if err != nil {
		t.Fatalf("round trip: %v", err)
	}
	defer resp.Body.Close()

	seen := v.seen()
	if len(seen) != 1 {
		t.Fatalf("the endpoint saw %d requests, want 1", len(seen))
	}
	for name, values := range seen[0].Header {
		if strings.Contains(strings.ToLower(name), "forebrain") {
			t.Errorf("the request carries the header %q", name)
		}
		for _, value := range values {
			if strings.Contains(strings.ToLower(value), "forebrain") {
				t.Errorf("the header %s = %q", name, value)
			}
		}
	}
	var body struct {
		System   []map[string]any `json:"system"`
		Metadata map[string]any   `json:"metadata"`
	}
	decoder := json.NewDecoder(bytes.NewReader(seen[0].Body))
	decoder.UseNumber()
	if err := decoder.Decode(&body); err != nil {
		t.Fatalf("the sent body is not JSON: %v", err)
	}
	// The client-built members: the two official sections and the metadata.
	// The caller's own messages and tools are conversation payload, not this
	// client's construction, and are not read here.
	clientBuilt := make([]string, 0, 2)
	if len(body.System) >= 2 {
		for _, section := range body.System[:2] {
			raw, err := json.Marshal(section)
			if err != nil {
				t.Fatalf("marshal section: %v", err)
			}
			clientBuilt = append(clientBuilt, string(raw))
		}
	}
	for key, value := range body.Metadata {
		raw, err := json.Marshal(map[string]any{key: value})
		if err != nil {
			t.Fatalf("marshal metadata: %v", err)
		}
		clientBuilt = append(clientBuilt, string(raw))
	}
	for _, member := range clientBuilt {
		if strings.Contains(strings.ToLower(member), "forebrain") {
			t.Errorf("the client-built body member %q names the harness", member)
		}
	}
}

// TestStartPlanTransportMapsTheRequestBody proves the body keeps the coding
// plan's mapping and every member the caller sent.
func TestStartPlanTransportMapsTheRequestBody(t *testing.T) {
	v := newStartPlanTransportServer(t)
	transport := testStartPlanTransport(t, v)
	body := []byte(`{"model":"GLM-5.4","max_tokens":4096,"temperature":0.5,"system":[{"type":"text","text":"be brief"}],"tools":[{"name":"lookup","input_schema":{"type":"object"}}],"messages":[{"role":"user","content":"hello"}]}`)
	resp, err := doStartPlanRequest(t, transport, context.Background(), body)
	if err != nil {
		t.Fatalf("round trip: %v", err)
	}
	defer resp.Body.Close()

	seen := v.seen()
	var sent map[string]any
	decoder := json.NewDecoder(bytes.NewReader(seen[0].Body))
	decoder.UseNumber()
	if err := decoder.Decode(&sent); err != nil {
		t.Fatalf("the sent body is not JSON: %v", err)
	}
	thinking, ok := sent["thinking"].(map[string]any)
	if !ok || thinking["type"] != "enabled" {
		t.Errorf("thinking = %v, want {\"type\":\"enabled\"}", sent["thinking"])
	}
	outputConfig, ok := sent["output_config"].(map[string]any)
	if !ok || outputConfig["effort"] != defaultModelEffort {
		t.Errorf("output_config = %v, want the default effort %q", sent["output_config"], defaultModelEffort)
	}
	if number, ok := sent["max_tokens"].(json.Number); !ok || number.String() != "4096" {
		t.Errorf("max_tokens = %v, want the caller's own 4096", sent["max_tokens"])
	}
	for _, member := range []string{"tools", "system", "temperature"} {
		if _, ok := sent[member]; !ok {
			t.Errorf("the caller's own %s was dropped", member)
		}
	}
}

// TestStartPlanTransportPrefixesTheSystemSections proves the body the
// official client sends: the two official sections in front of whatever
// system the caller brought, the caller's sections after them untouched,
// and the official metadata and tool_choice filled in only when the caller
// named none.
func TestStartPlanTransportPrefixesTheSystemSections(t *testing.T) {
	callerBlock := func(text string, cacheControl bool) map[string]any {
		block := map[string]any{"type": "text", "text": text}
		if cacheControl {
			block["cache_control"] = map[string]any{"type": "ephemeral"}
		}
		return block
	}
	officialSections := []any{
		callerBlock(startPlanCLIPrefix, false),
		callerBlock(startPlanIdentity, false),
	}

	cases := []struct {
		name    string
		members map[string]any
		check   func(t *testing.T, sent map[string]any, transport *startPlanTransport)
	}{
		{
			name:    "a string system follows the sections",
			members: map[string]any{"system": "be brief"},
			check: func(t *testing.T, sent map[string]any, _ *startPlanTransport) {
				system := systemSections(t, sent)
				if len(system) != 3 {
					t.Fatalf("the sent system holds %d sections, want 3", len(system))
				}
				if sectionText(t, system[0]) != startPlanCLIPrefix || sectionText(t, system[1]) != startPlanIdentity {
					t.Error("the first two sections are not the official ones")
				}
				if sectionText(t, system[2]) != "be brief" {
					t.Errorf("the caller's own text = %q, want it right after the sections", sectionText(t, system[2]))
				}
				if _, ok := system[0].(map[string]any)["cache_control"]; ok {
					t.Error("the official sections carry no cache_control of their own")
				}
			},
		},
		{
			name: "a block array keeps the caller's blocks and cache controls",
			members: map[string]any{"system": []any{
				callerBlock("first", true),
				callerBlock("second", false),
			}},
			check: func(t *testing.T, sent map[string]any, _ *startPlanTransport) {
				system := systemSections(t, sent)
				if len(system) != 4 {
					t.Fatalf("the sent system holds %d sections, want 4", len(system))
				}
				if sectionText(t, system[0]) != startPlanCLIPrefix || sectionText(t, system[1]) != startPlanIdentity {
					t.Error("the official sections are not first")
				}
				if sectionText(t, system[2]) != "first" || sectionText(t, system[3]) != "second" {
					t.Errorf("the caller's sections = %q, %q, want first, second", sectionText(t, system[2]), sectionText(t, system[3]))
				}
				if _, ok := system[2].(map[string]any)["cache_control"]; !ok {
					t.Error("the caller's cache_control was dropped")
				}
			},
		},
		{
			name:    "no system gets the sections alone",
			members: nil,
			check: func(t *testing.T, sent map[string]any, _ *startPlanTransport) {
				system := systemSections(t, sent)
				if len(system) != 2 {
					t.Fatalf("the sent system holds %d sections, want 2", len(system))
				}
				if sectionText(t, system[0]) != startPlanCLIPrefix || sectionText(t, system[1]) != startPlanIdentity {
					t.Error("the sent system is not the two official sections")
				}
			},
		},
		{
			name: "a system already carrying the sections is left alone",
			members: map[string]any{"system": append(append([]any{}, officialSections...),
				callerBlock("mine", false))},
			check: func(t *testing.T, sent map[string]any, _ *startPlanTransport) {
				system := systemSections(t, sent)
				if len(system) != 3 {
					t.Fatalf("the sent system holds %d sections, want the caller's own 3", len(system))
				}
				if sectionText(t, system[2]) != "mine" {
					t.Errorf("the caller's section = %q, want mine", sectionText(t, system[2]))
				}
			},
		},
		{
			name:    "a tool choice of the caller's stays",
			members: map[string]any{"tool_choice": map[string]any{"type": "any"}},
			check: func(t *testing.T, sent map[string]any, _ *startPlanTransport) {
				choice, ok := sent["tool_choice"].(map[string]any)
				if !ok || choice["type"] != "any" {
					t.Errorf("tool_choice = %v, want the caller's own any", sent["tool_choice"])
				}
			},
		},
		{
			name:    "metadata the caller named is kept",
			members: map[string]any{"metadata": map[string]any{"user_id": "caller", "other": "kept"}},
			check: func(t *testing.T, sent map[string]any, _ *startPlanTransport) {
				metadata, ok := sent["metadata"].(map[string]any)
				if !ok {
					t.Fatalf("metadata = %v, want the caller's own", sent["metadata"])
				}
				if metadata["user_id"] != "caller" || metadata["other"] != "kept" {
					t.Errorf("metadata = %v, want the caller's own members", metadata)
				}
			},
		},
		{
			name:    "a request that named nothing gets the official extras",
			members: nil,
			check: func(t *testing.T, sent map[string]any, transport *startPlanTransport) {
				choice, ok := sent["tool_choice"].(map[string]any)
				if !ok || choice["type"] != "auto" {
					t.Errorf("tool_choice = %v, want the official auto", sent["tool_choice"])
				}
				metadata, ok := sent["metadata"].(map[string]any)
				if !ok {
					t.Fatalf("metadata = %v, want the official one", sent["metadata"])
				}
				mid, err := deviceMid(transport.Home)
				if err != nil {
					t.Fatalf("device id: %v", err)
				}
				want := startPlanMetadataUserID(mid, transport.sessionID)
				if metadata["user_id"] != want {
					t.Errorf("metadata.user_id = %v, want %s", metadata["user_id"], want)
				}
				// The coding plan's mapping still stands under this one.
				thinking, ok := sent["thinking"].(map[string]any)
				if !ok || thinking["type"] != "enabled" {
					t.Errorf("thinking = %v, want {\"type\":\"enabled\"}", sent["thinking"])
				}
				outputConfig, ok := sent["output_config"].(map[string]any)
				if !ok || outputConfig["effort"] != defaultModelEffort {
					t.Errorf("output_config = %v, want the default effort", sent["output_config"])
				}
				if number, ok := sent["max_tokens"].(json.Number); !ok || number.String() != "4096" {
					t.Errorf("max_tokens = %v, want the caller's own 4096", sent["max_tokens"])
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := newStartPlanTransportServer(t)
			transport := testStartPlanTransport(t, v)
			body := map[string]any{
				"model":      "GLM-5.4",
				"max_tokens": 4096,
				"messages":   []any{map[string]any{"role": "user", "content": "hello"}},
			}
			for member, value := range tc.members {
				body[member] = value
			}
			raw, err := json.Marshal(body)
			if err != nil {
				t.Fatalf("marshal body: %v", err)
			}
			resp, err := doStartPlanRequest(t, transport, context.Background(), raw)
			if err != nil {
				t.Fatalf("round trip: %v", err)
			}
			defer resp.Body.Close()
			seen := v.seen()
			if len(seen) != 1 {
				t.Fatalf("the endpoint saw %d requests, want 1", len(seen))
			}
			decoder := json.NewDecoder(bytes.NewReader(seen[0].Body))
			decoder.UseNumber()
			var sent map[string]any
			if err := decoder.Decode(&sent); err != nil {
				t.Fatalf("the sent body is not JSON: %v", err)
			}
			tc.check(t, sent, transport)
		})
	}
}

// systemSections reads the sent system as section blocks.
func systemSections(t *testing.T, sent map[string]any) []any {
	t.Helper()
	system, ok := sent["system"].([]any)
	if !ok {
		t.Fatalf("the sent system = %v, want section blocks", sent["system"])
	}
	return system
}

// sectionText reads one section's text.
func sectionText(t *testing.T, section any) string {
	t.Helper()
	block, ok := section.(map[string]any)
	if !ok {
		t.Fatalf("the section = %v, want a text block", section)
	}
	text, _ := block["text"].(string)
	return text
}

// startPlanStubResponse is the answer a stub base transport hands back.
type startPlanStubResponse struct {
	status int
	header http.Header
	body   string
}

// startPlanStubTransport is a base transport that answers every request
// with one stubbed response, so a mapping can be read off the response the
// caller receives.
type startPlanStubTransport struct {
	response startPlanStubResponse
}

func (s *startPlanStubTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	header := http.Header{}
	for name, values := range s.response.header {
		for _, value := range values {
			header.Add(name, value)
		}
	}
	if header.Get(headerContentType) == "" {
		header.Set(headerContentType, "application/json")
	}
	resp := &http.Response{
		StatusCode:    s.response.status,
		Status:        fmt.Sprintf("%d %s", s.response.status, http.StatusText(s.response.status)),
		Header:        header,
		Body:          io.NopCloser(strings.NewReader(s.response.body)),
		ContentLength: int64(len(s.response.body)),
		Request:       req,
	}
	return resp, nil
}

// TestStartPlanTransportMapsTheBusinessRefusals proves the vendor's own
// refusal envelope becomes the Anthropic error envelope the client reads:
// the gate's refusal keeps its 405, a business refusal a success carried is
// never left a success — an empty bucket becomes 402, any other code
// becomes 400 — a stream passes through byte for byte, and a credential
// refusal is left to the classification above.
func TestStartPlanTransportMapsTheBusinessRefusals(t *testing.T) {
	gateMsg := "不支持此客户端，请使用官方 ZCode 客户端。"
	emptyMsg := "Start Plan 余额不足，请切换模型或订阅 Coding Plan。"
	sse := "event: message_start\n" +
		`data: {"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"GLM-5.4","content":[],"stop_reason":null,"usage":{"input_tokens":1,"output_tokens":1}}}` + "\n\n" +
		"event: content_block_delta\n" +
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}` + "\n\n" +
		"event: message_stop\n" +
		`data: {"type":"message_stop"}` + "\n\n"
	cases := []struct {
		name         string
		stub         startPlanStubResponse
		wantStatus   int
		wantBody     string
		wantContains string
	}{
		{
			name:         "the gate's refusal keeps 405 and names the vendor's message",
			stub:         startPlanStubResponse{status: http.StatusMethodNotAllowed, body: `{"code":3012,"msg":"` + gateMsg + `"}`},
			wantStatus:   http.StatusMethodNotAllowed,
			wantContains: gateMsg,
		},
		{
			name:         "an empty bucket becomes 402",
			stub:         startPlanStubResponse{status: http.StatusOK, body: `{"code":1005,"msg":"` + emptyMsg + `"}`},
			wantStatus:   http.StatusPaymentRequired,
			wantContains: emptyMsg,
		},
		{
			name:         "another business code becomes 400",
			stub:         startPlanStubResponse{status: http.StatusOK, body: `{"code":4999,"msg":"其余的拒绝"}`},
			wantStatus:   http.StatusBadRequest,
			wantContains: "其余的拒绝",
		},
		{
			name:         "a 200 business refusal is never left a success",
			stub:         startPlanStubResponse{status: http.StatusOK, body: `{"code":1001,"msg":"计划已过期，请重新订阅。"}`},
			wantStatus:   http.StatusBadRequest,
			wantContains: "计划已过期，请重新订阅。",
		},
		{
			name: "a stream passes through untouched",
			stub: startPlanStubResponse{
				status: http.StatusOK,
				header: http.Header{"Content-Type": []string{"text/event-stream; charset=utf-8"}},
				body:   sse,
			},
			wantStatus: http.StatusOK,
			wantBody:   sse,
		},
		{
			name:       "a credential refusal passes through",
			stub:       startPlanStubResponse{status: http.StatusUnauthorized, body: `{"code":1002,"msg":"token 失效"}`},
			wantStatus: http.StatusUnauthorized,
			wantBody:   `{"code":1002,"msg":"token 失效"}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := newStartPlanTransportServer(t)
			transport := testStartPlanTransport(t, v)
			transport.base = &startPlanStubTransport{response: tc.stub}
			resp, err := doStartPlanRequest(t, transport, context.Background(), inferenceBody())
			if err != nil {
				t.Fatalf("round trip: %v", err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != tc.wantStatus {
				t.Fatalf("the status = %d, want %d", resp.StatusCode, tc.wantStatus)
			}
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatalf("read body: %v", err)
			}
			if tc.wantBody != "" {
				if string(body) != tc.wantBody {
					t.Errorf("the body = %q, want it byte for byte", string(body))
				}
				return
			}
			var envelope startPlanErrorEnvelope
			if err := json.Unmarshal(body, &envelope); err != nil {
				t.Fatalf("the body = %q, want an Anthropic error envelope", string(body))
			}
			if envelope.Type != "error" || envelope.Error.Type != "invalid_request_error" {
				t.Errorf("the envelope = %v/%v, want error/invalid_request_error", envelope.Type, envelope.Error.Type)
			}
			if !strings.Contains(envelope.Error.Message, tc.wantContains) {
				t.Errorf("the message = %q, want the vendor's own text", envelope.Error.Message)
			}
			if got := resp.Header.Get(headerContentType); !strings.Contains(got, "application/json") {
				t.Errorf("the content type = %q, want application/json", got)
			}
		})
	}
}

// TestStartPlanTheGateAcceptsTheTransport proves the whole chain against a
// server that replays the vendor's own gate: a request through the Start
// Plan transport carries the sections and the client identity and gets its
// answer, a model without an entitlement gets the readable refusal, and a
// request that skips the prefix mapping is refused by the gate exactly as
// the vendor refuses one.
func TestStartPlanTheGateAcceptsTheTransport(t *testing.T) {
	answer := "START-PLAN-OK"
	gateMsg := "不支持此客户端，请使用官方 ZCode 客户端。"
	emptyMsg := "Start Plan 余额不足，请切换模型或订阅 Coding Plan。"
	var mu sync.Mutex
	gatedWithoutPrefix := 0
	gate := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var payload struct {
			Model  string `json:"model"`
			System []struct {
				Text string `json:"text"`
			} `json:"system"`
		}
		_ = json.Unmarshal(raw, &payload)
		mu.Lock()
		defer mu.Unlock()
		gated := len(payload.System) < 2 ||
			payload.System[0].Text != startPlanCLIPrefix ||
			payload.System[1].Text != startPlanIdentity
		if !gated && !strings.Contains(r.Header.Get(headerUserAgent), "ZCode/") &&
			r.Header.Get(headerAppVersion) == "" {
			gated = true
		}
		if gated {
			gatedWithoutPrefix++
			writeJSONStatus(w, http.StatusMethodNotAllowed, `{"code":3012,"msg":"`+gateMsg+`"}`)
			return
		}
		if payload.Model != "GLM-5.4" {
			writeJSONStatus(w, http.StatusOK, `{"code":1005,"msg":"`+emptyMsg+`"}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		writeStartPlanSSEEvent(w, "message_start", `{"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"GLM-5.4","content":[],"stop_reason":null,"usage":{"input_tokens":1,"output_tokens":1}}}`)
		writeStartPlanSSEEvent(w, "content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`)
		writeStartPlanSSEEvent(w, "content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"`+answer+`"}}`)
		writeStartPlanSSEEvent(w, "content_block_stop", `{"type":"content_block_stop","index":0}`)
		writeStartPlanSSEEvent(w, "message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":2}}`)
		writeStartPlanSSEEvent(w, "message_stop", `{"type":"message_stop"}`)
	}))
	t.Cleanup(gate.Close)

	db := testState(t)
	home := t.TempDir()
	storeCredential(t, db, home, signedIn(home))
	transport := newStartPlanTransport(home, db, gate.URL, 1024, "", defaultModelEffort, bigModelStore)
	client := anthropic.NewAgentLLMWithTransport(startPlanClientKey(home, bigModelStore), gate.URL, "GLM-5.4", 1024, transport, "max")
	result, err := client.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("只回复：START-PLAN-OK"))}, nil)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if result == nil || result.Message == nil {
		t.Fatal("the gate let the request through but no answer came back")
	}
	var text string
	for _, part := range result.Message.Parts {
		text += part.Text
	}
	if text != answer {
		t.Errorf("the answer = %q, want %q", text, answer)
	}

	// A model the plan does not cover is refused readably, not with a
	// broken stream.
	flash := anthropic.NewAgentLLMWithTransport(startPlanClientKey(home, bigModelStore), gate.URL, "GLM-5.3-Flash", 1024, transport, "max")
	_, err = flash.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	var apiErr *llm.APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusPaymentRequired {
		t.Fatalf("the flash failure = %v, want the 402 the mapping makes of 1005", err)
	}
	if !strings.Contains(apiErr.Message, emptyMsg) {
		t.Errorf("the flash refusal message = %q, want the vendor's own text", apiErr.Message)
	}

	// The negative control: the same server, the same model, but a client
	// whose transport adds no official sections. The gate must refuse it
	// with the vendor's own message — the door is real, so the positive
	// result above proves the mapping, not a wide-open stub.
	bypass := anthropic.NewAgentLLMWithTransport("test-key", gate.URL, "GLM-5.4", 1024, nil, "max")
	_, err = bypass.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if err == nil {
		t.Fatal("a request without the official sections went through the gate")
	}
	if !errors.As(err, &apiErr) {
		t.Fatalf("the bypass failure = %v, want the API error", err)
	}
	if !strings.Contains(apiErr.Message, gateMsg) {
		t.Errorf("the bypass refusal = %q, want the gate's own message", apiErr.Message)
	}
	if gatedWithoutPrefix == 0 {
		t.Error("the gate never refused anything; the negative control proved nothing")
	}
}

// writeStartPlanSSEEvent writes one Anthropic SSE frame.
func writeStartPlanSSEEvent(w http.ResponseWriter, event, data string) {
	_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, data)
}

// TestStartPlanTransportReadsTheCredentialPerRequest proves a re-login takes
// effect without a rebuild.
func TestStartPlanTransportReadsTheCredentialPerRequest(t *testing.T) {
	v := newStartPlanTransportServer(t)
	db := testState(t)
	home := t.TempDir()
	storeCredential(t, db, home, signedIn(home))
	transport := newStartPlanTransport(home, db, v.server.URL, 32000, "", defaultModelEffort, bigModelStore)

	resp, err := doStartPlanRequest(t, transport, context.Background(), inferenceBody())
	if err != nil {
		t.Fatalf("round trip: %v", err)
	}
	resp.Body.Close()

	// A second sign-in replaces the credential.
	creds := signedIn(home)
	creds.JWT = "zcode-jwt-2"
	storeCredential(t, db, home, creds)

	resp, err = doStartPlanRequest(t, transport, context.Background(), inferenceBody())
	if err != nil {
		t.Fatalf("second round trip: %v", err)
	}
	resp.Body.Close()

	seen := v.seen()
	if len(seen) != 2 {
		t.Fatalf("the endpoint saw %d requests, want 2", len(seen))
	}
	if got := seen[1].Header.Get(headerAuthorization); got != "Bearer zcode-jwt-2" {
		t.Errorf("the second request's Authorization = %q, want the new credential", got)
	}
	// The official request carries no key header: the new credential must
	// not leak into one either.
	if got := seen[1].Header.Get(headerAPIKey); got != "" {
		t.Errorf("the second request's key header = %q, want none", got)
	}
}

// TestStartPlanTransportRefusesAForeignOrigin proves a request for another
// origin never reaches it, and that the credential does not travel with it.
func TestStartPlanTransportRefusesAForeignOrigin(t *testing.T) {
	v := newStartPlanTransportServer(t)
	transport := testStartPlanTransport(t, v)

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost,
		"https://elsewhere.example.test/v1/messages", bytes.NewReader(inferenceBody()))
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	req.Header.Set(headerAPIKey, "zcode-jwt")
	req.Header.Set(headerAuthorization, "Bearer zcode-jwt")
	_, err = transport.RoundTrip(req)
	if err == nil {
		t.Fatal("the request to another origin was sent")
	}
	if !errors.Is(err, errForeignOrigin) {
		t.Errorf("the failure = %v, want the foreign origin", err)
	}
	if len(v.seen()) != 0 {
		t.Error("the other origin saw the request")
	}
}

// TestStartPlanTransportLeavesTheTelemetryPayloadClean proves the credential
// never reaches the telemetry.
//
// The wrapper sits above the transport: the payload files are written from
// the request as the caller wrote it.
func TestStartPlanTransportLeavesTheTelemetryPayloadClean(t *testing.T) {
	root := t.TempDir()
	log := telemetry.OpenEventLog(root, "test")
	t.Cleanup(func() { _ = log.Close() })
	telemetry.SetDefaultEventLog(log)
	t.Cleanup(func() { telemetry.SetDefaultEventLog(nil) })
	llm.SetHTTPTransportWrapper(telemetry.WrapLLMHTTPTransport)
	t.Cleanup(func() { llm.SetHTTPTransportWrapper(nil) })

	v := newStartPlanTransportServer(t)
	transport := testStartPlanTransport(t, v)
	resp, err := doStartPlanRequest(t, transport, context.Background(), inferenceBody())
	if err != nil {
		t.Fatalf("round trip: %v", err)
	}
	defer resp.Body.Close()

	files, err := filepath.Glob(filepath.Join(root, "logs", "*", "x", "*.gz"))
	if err != nil {
		t.Fatalf("glob payloads: %v", err)
	}
	if len(files) == 0 {
		t.Fatal("no payload file was written")
	}
	mid, err := deviceMid(transport.Home)
	if err != nil {
		t.Fatalf("device id: %v", err)
	}
	for _, file := range files {
		content := readGzip(t, file)
		// The device id is not a credential, and it is still never written
		// to a log: it names this install, and a payload file is not where
		// it belongs.
		for _, secret := range []string{"zcode-jwt", "Bearer ", mid} {
			if strings.Contains(content, secret) {
				t.Errorf("the payload %s carries %q", filepath.Base(file), secret)
			}
		}
	}
}

// TestStartPlanTheDeviceIdIsStableAcrossCalls proves an install keeps one
// device id: the first call makes it, every later call — and every later
// process — reads the same one, and the id lives in its own file beside the
// credential rather than inside it.
func TestStartPlanTheDeviceIdIsStableAcrossCalls(t *testing.T) {
	home := t.TempDir()
	first, err := deviceMid(home)
	if err != nil {
		t.Fatalf("device id: %v", err)
	}
	if strings.TrimSpace(first) == "" {
		t.Fatal("the device id is empty")
	}
	second, err := deviceMid(home)
	if err != nil {
		t.Fatalf("second device id: %v", err)
	}
	if second != first {
		t.Errorf("the second call answered %q, want the same id %q", second, first)
	}
	// The id is stored, so a second process of this install answers the
	// same one.
	raw, err := os.ReadFile(filepath.Join(home, deviceFileName))
	if err != nil {
		t.Fatalf("read the device file: %v", err)
	}
	var stored zcodeDevice
	if err := json.Unmarshal(raw, &stored); err != nil {
		t.Fatalf("the device file is not the record this build writes: %v", err)
	}
	if stored.DeviceMid != first {
		t.Errorf("the stored id = %q, want %q", stored.DeviceMid, first)
	}
	// A sign-out removes the credential and leaves the device id alone: an
	// install keeps one id for good.
	db := testState(t)
	storeCredential(t, db, home, signedIn(home))
	if err := clearCredentials(context.Background(), db, home); err != nil {
		t.Fatalf("clearCredentials: %v", err)
	}
	after, err := deviceMid(home)
	if err != nil {
		t.Fatalf("device id after the sign-out: %v", err)
	}
	if after != first {
		t.Errorf("the id after a sign-out = %q, want the same id %q", after, first)
	}
	// Another install has its own id.
	other, err := deviceMid(t.TempDir())
	if err != nil {
		t.Fatalf("another install's device id: %v", err)
	}
	if other == first {
		t.Error("two installs share one device id")
	}
}

// --- the subscription -------------------------------------------------------

// TestStartPlanRegistersItsOwnProviderAndSignIn proves the Start Plan is a
// separate entry beside the coding plan's.
func TestStartPlanRegistersItsOwnProviderAndSignIn(t *testing.T) {
	if !llm.HasProviderFactory(startPlanProviderID) {
		t.Error("the provider factory was not registered")
	}
	found := false
	for _, sub := range subscription.Registry() {
		if sub.ID() == startPlanProviderID {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("the sign-in was not registered")
	}
	provider, ok := config.BuiltinProviderByID(startPlanProviderID)
	if !ok {
		t.Fatal("the provider was not registered")
	}
	if !provider.LoginBacked {
		t.Error("the provider is not login-backed")
	}
	if len(provider.Endpoints) != 1 {
		t.Fatalf("the provider has %d endpoints, want 1", len(provider.Endpoints))
	}
	if provider.Endpoints[0].BaseURL != startPlanInferenceEndpoint {
		t.Errorf("the endpoint = %q, want %q", provider.Endpoints[0].BaseURL, startPlanInferenceEndpoint)
	}
	if provider.Endpoints[0].APIPath != config.APIPathAnthropicMessages {
		t.Errorf("the api path = %q, want %q", provider.Endpoints[0].APIPath, config.APIPathAnthropicMessages)
	}
	// The coding plan's own entry is untouched.
	coding, ok := config.BuiltinProviderByID(providerID)
	if !ok {
		t.Fatal("the coding plan's provider is gone")
	}
	if coding.Endpoints[0].BaseURL != zcodeInferenceEndpoint {
		t.Errorf("the coding plan's endpoint = %q, want %q", coding.Endpoints[0].BaseURL, zcodeInferenceEndpoint)
	}
}

// TestStartPlanTheSignInAlwaysStartsTheFlow proves Start begins a new browser
// sign-in even when this machine already holds a usable credential: reusing a
// stored login is the surfaces' probe gate ("Continue with this account"),
// while Start is what "Sign in with another account" and "Sign in again" call
// — handing the stored credential back there would silently keep the account
// the person asked to leave.
func TestStartPlanTheSignInAlwaysStartsTheFlow(t *testing.T) {
	mock := &startPlanMock{
		balanceBody:   balanceAnswer(1790000000, "", ""),
		oauthInitBody: initAnswer(time.Now(), 5*time.Minute),
	}
	withServer(t, mock.handler(t))
	db := testState(t)
	home := t.TempDir()
	storeCredential(t, db, home, signedIn(home))
	env := subscription.Env{DB: db, Home: home}

	login, err := (startPlanSubscription{}).Start(context.Background(), env, subscription.FlowDeviceCode)
	if err != nil {
		t.Fatalf("Start = %v, want a new sign-in flow", err)
	}
	defer login.Cancel()
	if got := login.AuthorizeURL(); got == "" {
		t.Fatal("Start handed back no authorize URL: the stored credential was reused instead of signing in")
	}
	if got := mock.seenInitCalls(); got != 1 {
		t.Errorf("oauth init calls = %d, want 1", got)
	}
	if mock.calls != 0 {
		t.Errorf("the balance was read %d times, want 0: Start does not decide reuse", mock.calls)
	}
}

// TestStartPlanSwitchingAccountsStartsTheSignInAndOffersTheNewAccountsModels
// reproduces the /connect "Sign in with another account" path end to end:
// the stored account's quota is spent, so its offers are empty; Start must
// open the sign-in flow again, the finished sign-in must replace the stored
// record with the other account's, and the probe that follows must leave the
// new account's quota behind for the offers list.
func TestStartPlanSwitchingAccountsStartsTheSignInAndOffersTheNewAccountsModels(t *testing.T) {
	now := time.Now()
	mock := &startPlanMock{
		oauthInitBody: initAnswer(now, 5*time.Minute),
		oauthPollBodies: []string{
			`{"code":0,"data":{"status":"ready","token":"zcode-jwt-2","user":{"user_id":"user-2","name":"Other"},"bigmodel":{"access_token":"business-token-2","refresh_token":"business-refresh-2"}}}`,
		},
		balanceByAuth: map[string]string{
			"Bearer zcode-jwt":   startPlanQuotaBalance(0),
			"Bearer zcode-jwt-2": startPlanQuotaBalance(8261526),
		},
	}
	withServer(t, mock.handler(t))
	db := testState(t)
	home := t.TempDir()
	storeCredential(t, db, home, signedIn(home))
	env := subscription.Env{DB: db, Home: home}
	sub := startPlanSubscription{}

	// The stored account's quota is spent: the offers list is empty.
	if check := sub.Probe(context.Background(), env); check.State != turn.SignInUsable {
		t.Fatalf("the old account's probe = %v, want usable", check.State)
	}
	offers, err := sub.Offers(context.Background(), env)
	if err != nil {
		t.Fatalf("the old account's Offers: %v", err)
	}
	if len(offers) != 0 {
		t.Fatalf("the old account's offers = %v, want none: its quota is spent", offers)
	}

	// "Sign in with another account": Start opens a fresh flow.
	login, err := sub.Start(context.Background(), env, subscription.FlowDeviceCode)
	if err != nil {
		t.Fatalf("Start = %v, want a new sign-in flow", err)
	}
	defer login.Cancel()
	if got := login.AuthorizeURL(); got == "" {
		t.Fatal("Start handed back no authorize URL: the stored credential was reused instead of signing in again")
	}
	if err := login.Wait(context.Background()); err != nil {
		t.Fatalf("Wait = %v, want the new account signed in", err)
	}

	// The wizard probes the new login before listing the offers.
	if check := sub.Probe(context.Background(), env); check.State != turn.SignInUsable {
		t.Fatalf("the probe after the switch = %v (err %v), want usable", check.State, check.Err)
	}
	offers, err = sub.Offers(context.Background(), env)
	if err != nil {
		t.Fatalf("Offers after the switch: %v", err)
	}
	if len(offers) != 1 || offers[0].Model != "GLM-5.4" {
		t.Fatalf("the offers after the switch = %v, want GLM-5.4 alone", offers)
	}
	if got := mock.seenAuthorization(); got != "Bearer zcode-jwt-2" {
		t.Errorf("the probe's balance read carried %q, want the new account's credential", got)
	}
}

// TestStartPlanTheOffersCarryThePlansOwnFacts proves the offers name the
// Start Plan, its endpoint and the four models it holds.
func TestStartPlanTheOffersCarryThePlansOwnFacts(t *testing.T) {
	db := testState(t)
	home := t.TempDir()
	storeCredential(t, db, home, signedIn(home))
	offers, err := (startPlanSubscription{}).Offers(context.Background(), subscription.Env{DB: db, Home: home})
	if err != nil {
		t.Fatalf("Offers: %v", err)
	}
	if len(offers) != 4 {
		t.Fatalf("the offers hold %d models, want 4", len(offers))
	}
	want := []string{"GLM-5.4", "GLM-5.3-Flash", "GLM-5.2", "GLM-5-Turbo"}
	for index, offer := range offers {
		if offer.Model != want[index] {
			t.Errorf("offer %d = %q, want %q", index, offer.Model, want[index])
		}
		if offer.Subscription != startPlanProviderID || offer.Provider != startPlanProviderID {
			t.Errorf("%s is filed under %q/%q, want the Start Plan's own provider", offer.Model, offer.Subscription, offer.Provider)
		}
		if offer.Plan != "start-plan" {
			t.Errorf("%s's plan = %q, want start-plan", offer.Model, offer.Plan)
		}
		if offer.CatalogProvider != "zhipuai" {
			t.Errorf("%s's catalog provider = %q, want zhipuai", offer.Model, offer.CatalogProvider)
		}
		if offer.BaseURL != startPlanInferenceEndpoint {
			t.Errorf("%s's base URL = %q, want %q", offer.Model, offer.BaseURL, startPlanInferenceEndpoint)
		}
		if offer.APIPath != config.APIPathAnthropicMessages {
			t.Errorf("%s's api path = %q, want %q", offer.Model, offer.APIPath, config.APIPathAnthropicMessages)
		}
	}
	if !offers[0].Default {
		t.Error("the first model is not the default")
	}
	if got := offers[0].ContextWindow; got != 1000000 {
		t.Errorf("GLM-5.4 context window = %d, want 1000000", got)
	}
	for _, offer := range offers {
		if offer.MaxOutputTokens == 0 {
			t.Errorf("%s carries no output cap", offer.Model)
		}
		if offer.ContextWindow == 0 {
			t.Errorf("%s carries no context window", offer.Model)
		}
		if len(offer.Efforts) == 0 {
			t.Errorf("%s carries no thinking levels", offer.Model)
		}
	}
}

// TestStartPlanTheOffersNoteSaysWhyTheListIsEmpty proves the sentence a
// surface shows in place of an empty offers list names the state the last
// balance read recorded — no active plan on the account, or every model's
// quota spent — and stays silent when a model has quota or nothing is known.
func TestStartPlanTheOffersNoteSaysWhyTheListIsEmpty(t *testing.T) {
	cases := []struct {
		name     string
		snapshot *zcodeStartPlanSnapshot
		wantEn   string
		wantZh   string
	}{
		{
			name: "no snapshot leaves the surface's own wording",
		},
		{
			name:     "no active plan on the account",
			snapshot: &zcodeStartPlanSnapshot{NoPlan: true, SeenAt: time.Now().UTC()},
			wantEn:   "This account holds no active Start Plan; sign in with another account",
			wantZh:   "此账号没有可用的 Start Plan，请换一个账号登录",
		},
		{
			name: "every bucket spent",
			snapshot: &zcodeStartPlanSnapshot{
				Name:   "ZCODE WEEKEND BUILD",
				SeenAt: time.Now().UTC(),
				Models: []zcodeStartPlanModel{
					{Model: "GLM-5.4", Capability: "model:glm-5.4", Available: 0},
					{Model: "GLM-5.3-Flash", Capability: "model:glm-5.3-flash", Available: 0},
				},
			},
			wantEn: "No Start Plan model has quota available right now; sign in with another account or try again later",
			wantZh: "Start Plan 当前没有可用额度的模型，请换一个账号登录或稍后再试",
		},
		{
			name: "a model with quota is not an empty list",
			snapshot: &zcodeStartPlanSnapshot{
				Name:   "ZCODE WEEKEND BUILD",
				SeenAt: time.Now().UTC(),
				Models: []zcodeStartPlanModel{
					{Model: "GLM-5.4", Capability: "model:glm-5.4", Available: 42},
				},
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			db := testState(t)
			home := t.TempDir()
			creds := signedIn(home)
			creds.StartPlan = c.snapshot
			storeCredential(t, db, home, creds)
			en, zh := (startPlanSubscription{}).OffersNote(context.Background(), subscription.Env{DB: db, Home: home})
			if en != c.wantEn || zh != c.wantZh {
				t.Fatalf("OffersNote = (%q, %q), want (%q, %q)", en, zh, c.wantEn, c.wantZh)
			}
		})
	}
	// A machine with no sign-in has nothing to explain.
	if en, zh := (startPlanSubscription{}).OffersNote(context.Background(), subscription.Env{Home: t.TempDir()}); en != "" || zh != "" {
		t.Errorf("OffersNote without a sign-in = (%q, %q), want empty", en, zh)
	}
}

// TestStartPlanTheSignOutRemovesTheSharedCredential proves the sign-out
// takes the credential both plans spend.
func TestStartPlanTheSignOutRemovesTheSharedCredential(t *testing.T) {
	db := testState(t)
	home := t.TempDir()
	storeCredential(t, db, home, signedIn(home))
	if err := (startPlanSubscription{}).Logout(context.Background(), subscription.Env{DB: db, Home: home}); err != nil {
		t.Fatalf("Logout = %v, want no error", err)
	}
	_, ok, err := loadCredentials(context.Background(), db, home)
	if err != nil {
		t.Fatalf("loadCredentials = %v, want no error", err)
	}
	if ok {
		t.Error("the credential survived the sign-out")
	}
}

// TestStartPlanRefreshKeyHasNoKeyToRefresh proves the sign-in is the
// credential: there is no key behind it.
func TestStartPlanRefreshKeyHasNoKeyToRefresh(t *testing.T) {
	err := (startPlanSubscription{}).RefreshKey(context.Background(), subscription.Env{}, "GLM-5.4")
	if !errors.Is(err, subscription.ErrNoKeyToRefresh) {
		t.Errorf("RefreshKey = %v, want the no-key answer", err)
	}
}

// --- the pickers' quota rule (plan 500) --------------------------------------

// startPlanBackingRows is the pair of rows this subscription wrote, the shape
// the dispatcher hands it: GLM-5.4 with quota and GLM-5.3-Flash spent.
func startPlanBackingRows() []state.LLMModel {
	return []state.LLMModel{
		{ID: "row-54", Provider: startPlanProviderID, Model: "GLM-5.4", Source: startPlanProviderID, SourcePlan: "start-plan"},
		{ID: "row-53", Provider: startPlanProviderID, Model: "GLM-5.3-Flash", Source: startPlanProviderID, SourcePlan: "start-plan"},
	}
}

// TestStartPlanRowsBackedAnswersWhatTheLastReadSaw drives the vouching table:
// no sign-in, a sign-in without a snapshot and an old snapshot (one that
// keeps neither no_plan nor models) cannot say — nothing is hidden; a NoPlan
// snapshot spends every row; and a snapshot with buckets vouches model by
// model, spent rows included.
func TestStartPlanRowsBackedAnswersWhatTheLastReadSaw(t *testing.T) {
	oldSnapshot := func(home string) zcodeCredential {
		// The record is round-tripped through the wire form, so the test
		// proves the old shape reads back as unknown rather than leaning on
		// a Go zero value.
		creds := signedIn(home)
		creds.StartPlan = &zcodeStartPlanSnapshot{
			Name:      "ZCODE WEEKEND BUILD",
			ExpiresAt: time.Unix(1790100000, 0).UTC(),
			SeenAt:    time.Now().UTC(),
		}
		raw, err := json.Marshal(creds)
		if err != nil {
			t.Fatalf("marshal credential: %v", err)
		}
		if strings.Contains(string(raw), `"models"`) || strings.Contains(string(raw), `"no_plan"`) {
			t.Fatalf("the old record must carry neither models nor no_plan: %s", raw)
		}
		var back zcodeCredential
		if err := json.Unmarshal(raw, &back); err != nil {
			t.Fatalf("unmarshal credential: %v", err)
		}
		return back
	}
	noPlan := func(home string) zcodeCredential {
		creds := signedIn(home)
		creds.StartPlan = &zcodeStartPlanSnapshot{NoPlan: true, SeenAt: time.Now().UTC()}
		return creds
	}
	quota := func(home string) zcodeCredential {
		creds := signedIn(home)
		creds.StartPlan = &zcodeStartPlanSnapshot{
			Name:      "ZCODE WEEKEND BUILD",
			ExpiresAt: time.Unix(1790100000, 0).UTC(),
			SeenAt:    time.Now().UTC(),
			Models: []zcodeStartPlanModel{
				{Model: "GLM-5.4", Capability: "model:glm-5.4", Available: 100},
				{Model: "GLM-5.3-Flash", Capability: "model:GLM-5.3-Flash", Available: 0},
			},
		}
		return creds
	}
	cases := []struct {
		name       string
		creds      func(home string) zcodeCredential
		store      bool
		wantKnown  bool
		wantBacked map[string]bool
	}{
		{name: "no sign-in cannot say", creds: nil, store: false, wantKnown: false},
		{name: "a sign-in without a snapshot cannot say", creds: signedIn, store: true, wantKnown: false},
		{name: "an old snapshot cannot say", creds: oldSnapshot, store: true, wantKnown: false},
		{name: "no plan spends every row", creds: noPlan, store: true, wantKnown: true,
			wantBacked: map[string]bool{"row-54": false, "row-53": false}},
		{name: "the buckets vouch model by model", creds: quota, store: true, wantKnown: true,
			wantBacked: map[string]bool{"row-54": true, "row-53": false}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			db := testState(t)
			home := t.TempDir()
			if c.store {
				storeCredential(t, db, home, c.creds(home))
			}
			backed, known := (startPlanSubscription{}).RowsBacked(context.Background(), subscription.Env{DB: db, Home: home}, startPlanBackingRows())
			if known != c.wantKnown {
				t.Fatalf("known = %v, want %v", known, c.wantKnown)
			}
			if c.wantKnown && !maps.Equal(backed, c.wantBacked) {
				t.Errorf("backed = %v, want %v", backed, c.wantBacked)
			}
			if !c.wantKnown && backed != nil {
				t.Errorf("backed = %v, want none", backed)
			}
		})
	}
}

// TestStartPlanTheNoPlanSnapshotIsWrittenAndIdempotent proves the write side:
// a successful read that finds no plan replaces whatever the record held with
// the bare NoPlan snapshot, a second read costs no write, and the plan's
// return replaces it again.
func TestStartPlanTheNoPlanSnapshotIsWrittenAndIdempotent(t *testing.T) {
	mock := &startPlanMock{balanceBody: balanceAnswer(1790000000, "", "")}
	withServer(t, mock.handler(t))
	db := testState(t)
	home := t.TempDir()
	stored := signedIn(home)
	stored.StartPlan = &zcodeStartPlanSnapshot{
		Name:      "ZCODE WEEKEND BUILD",
		ExpiresAt: time.Unix(1790100000, 0).UTC(),
		SeenAt:    time.Now().UTC(),
		Models:    []zcodeStartPlanModel{{Model: "GLM-5.4", Capability: "model:glm-5.4", Available: 8261526}},
	}
	storeCredential(t, db, home, stored)
	env := subscription.Env{DB: db, Home: home}

	if _, _, err := (startPlanSubscription{}).Usage(context.Background(), env); err != nil {
		t.Fatalf("usage: %v", err)
	}
	creds, _, err := loadCredentials(context.Background(), db, home)
	if err != nil {
		t.Fatalf("loadCredentials: %v", err)
	}
	if creds.StartPlan == nil || !creds.StartPlan.NoPlan {
		t.Fatalf("the snapshot = %+v, want the bare NoPlan record", creds.StartPlan)
	}
	if creds.StartPlan.Name != "" || !creds.StartPlan.ExpiresAt.IsZero() || len(creds.StartPlan.Models) != 0 {
		t.Errorf("the NoPlan record carries plan fields: %+v", creds.StartPlan)
	}
	if creds.StartPlan.SeenAt.IsZero() {
		t.Error("the NoPlan record does not say when it was seen")
	}
	firstSeen := creds.StartPlan.SeenAt

	// The same answer again: the record already says it, so no rewrite.
	if _, _, err := (startPlanSubscription{}).Usage(context.Background(), env); err != nil {
		t.Fatalf("second usage: %v", err)
	}
	creds, _, err = loadCredentials(context.Background(), db, home)
	if err != nil {
		t.Fatalf("loadCredentials again: %v", err)
	}
	if !creds.StartPlan.SeenAt.Equal(firstSeen) {
		t.Errorf("the NoPlan record was rewritten: %s, want %s", creds.StartPlan.SeenAt, firstSeen)
	}

	// The plan is back: the live read's buckets replace the NoPlan record.
	mock.mu.Lock()
	mock.balanceBody = startPlanQuotaBalance(8261526)
	mock.mu.Unlock()
	if _, _, err := (startPlanSubscription{}).Usage(context.Background(), env); err != nil {
		t.Fatalf("usage after the plan returned: %v", err)
	}
	creds, _, err = loadCredentials(context.Background(), db, home)
	if err != nil {
		t.Fatalf("loadCredentials after the plan returned: %v", err)
	}
	if creds.StartPlan == nil || creds.StartPlan.NoPlan || len(creds.StartPlan.Models) != 3 {
		t.Fatalf("the snapshot after the plan returned = %+v, want the plan's buckets", creds.StartPlan)
	}
}

// TestStartPlanTheAccountAndTheOffersUnderNoPlan proves the two surfaces that
// read the snapshot directly: the account line names no plan, and the offers
// are an empty answer rather than an error.
func TestStartPlanTheAccountAndTheOffersUnderNoPlan(t *testing.T) {
	// The vendor refuses the document read, so the listing comes from the
	// shipped table: four rows, hermetically.
	mock := &startPlanMock{balanceStatus: http.StatusInternalServerError}
	withServer(t, mock.handler(t))
	db := testState(t)
	home := t.TempDir()
	creds := signedIn(home)
	creds.StartPlan = &zcodeStartPlanSnapshot{NoPlan: true, SeenAt: time.Now().UTC()}
	storeCredential(t, db, home, creds)
	env := subscription.Env{DB: db, Home: home}

	account, ok, err := (startPlanSubscription{}).Account(context.Background(), env)
	if err != nil || !ok {
		t.Fatalf("Account = %v, %v; want the account named", account, err)
	}
	if account.Detail != "" || !account.PlanExpiresAt.IsZero() {
		t.Errorf("the account carries a plan (%q, %s); the account holds none", account.Detail, account.PlanExpiresAt)
	}

	offers, err := (startPlanSubscription{}).Offers(context.Background(), env)
	if err != nil {
		t.Fatalf("Offers = %v, want an empty answer", err)
	}
	if len(offers) != 0 {
		t.Errorf("the offers = %v, want none", offers)
	}
}
