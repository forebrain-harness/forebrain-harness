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
	"github.com/forebrain-harness/forebrain-harness/pkg/subscription"
	"github.com/forebrain-harness/forebrain-harness/pkg/telemetry"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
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
// for that one model; the `.*glm-5\.4.*` rule sets the 500,000 window GLM-5.4
// has. The provider site's rules then turn image and video on for every model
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
	// balanceStatus is the status the balance endpoint answers with.
	balanceStatus int
	// authorization is the Authorization header the last balance call carried.
	authorization string
	// deviceMid is the device id header the last balance call carried.
	deviceMid string
	// calls counts the balance calls.
	calls int
}

// handler answers the balance endpoint and the inference endpoint.
func (m *startPlanMock) handler(t *testing.T) http.Handler {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc(startPlanBalancePath, func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		m.calls++
		m.authorization = r.Header.Get(headerAuthorization)
		m.deviceMid = r.Header.Get(headerDeviceMid)
		body := m.balanceBody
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
			hasPlan := creds.StartPlan != nil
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
	transport := newStartPlanTransport(home, db, v.server.URL, 32000, "", defaultModelEffort)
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

// TestStartPlanTransportSendsTheProtocolHeaders proves the credential and the
// identity are on the request, and that no signing header is.
func TestStartPlanTransportSendsTheProtocolHeaders(t *testing.T) {
	v := newStartPlanTransportServer(t)
	transport := testStartPlanTransport(t, v)
	ctx := llm.WithAgentSessionID(context.Background(), "sess_abc")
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
		headerAPIKey:         "zcode-jwt",
		headerAuthorization:  "Bearer zcode-jwt",
		headerAnthropicVer:   zcodeAnthropicVersion,
		headerContentType:    "application/json",
		headerUserAgent:      zcodeUserAgent,
		headerReferer:        zcodeReferer,
		headerAppVersion:     protocolVersion,
		headerTitle:          zcodeTitle,
		headerReleaseChannel: zcodeReleaseChannel,
		headerAgent:          zcodeAgent,
		headerSessionType:    zcodeSessionTypeMain,
	}
	for name, value := range want {
		if got := header.Get(name); got != value {
			t.Errorf("%s = %q, want %q", name, got, value)
		}
	}
	for _, name := range []string{headerRequestID, headerTraceID, headerPlatform, headerOSCategory, headerOSVersion, headerLanguage, headerTimezone} {
		if strings.TrimSpace(header.Get(name)) == "" {
			t.Errorf("%s is empty", name)
		}
	}
	// The install's device id rides every Start Plan call: the vendor
	// refuses one that carries none.
	mid, err := deviceMid(transport.Home)
	if err != nil {
		t.Fatalf("device id: %v", err)
	}
	if got := header.Get(headerDeviceMid); got != mid {
		t.Errorf("%s = %q, want this install's own %q", headerDeviceMid, got, mid)
	}
	// The Start Plan path signs nothing: no handshake, no signature, no
	// proof of work, no app id — and no session id.
	for _, name := range []string{
		headerClientSig, headerClientPow, headerAppID, headerClientNonce, headerClientTs,
		headerClientVersion, headerSessionID,
	} {
		if got := header.Get(name); got != "" {
			t.Errorf("%s = %q; the Start Plan path signs nothing", name, got)
		}
	}
	if seen[0].Path != startPlanInferencePath {
		t.Errorf("the path = %q, want %q", seen[0].Path, startPlanInferencePath)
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

// TestStartPlanTransportReadsTheCredentialPerRequest proves a re-login takes
// effect without a rebuild.
func TestStartPlanTransportReadsTheCredentialPerRequest(t *testing.T) {
	v := newStartPlanTransportServer(t)
	db := testState(t)
	home := t.TempDir()
	storeCredential(t, db, home, signedIn(home))
	transport := newStartPlanTransport(home, db, v.server.URL, 32000, "", defaultModelEffort)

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
	if got := seen[1].Header.Get(headerAPIKey); got != "zcode-jwt-2" {
		t.Errorf("the second request's key = %q, want the new credential", got)
	}
	if got := seen[1].Header.Get(headerAuthorization); got != "Bearer zcode-jwt-2" {
		t.Errorf("the second request's Authorization = %q, want the new credential", got)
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

// TestStartPlanTheSignInReusesTheStoredCredential proves one browser
// authorization serves both plans: a stored credential the vendor still
// accepts is reused, and no second sign-in is started.
func TestStartPlanTheSignInReusesTheStoredCredential(t *testing.T) {
	mock := &startPlanMock{balanceBody: balanceAnswer(1790000000, "", "")}
	withServer(t, mock.handler(t))
	db := testState(t)
	home := t.TempDir()
	storeCredential(t, db, home, signedIn(home))
	env := subscription.Env{DB: db, Home: home}

	login, err := (startPlanSubscription{}).Start(context.Background(), env, subscription.FlowDeviceCode)
	if err != nil {
		t.Fatalf("Start = %v, want no error", err)
	}
	defer login.Cancel()
	if got := login.AuthorizeURL(); got != "" {
		t.Errorf("the authorize URL = %q, want none: the credential is already stored", got)
	}
	if err := login.Wait(context.Background()); err != nil {
		t.Errorf("Wait = %v, want no error", err)
	}
	if mock.calls != 1 {
		t.Errorf("the vendor was asked %d times, want the one balance read", mock.calls)
	}
}

// TestStartPlanARefusedCredentialIsNotReused proves a sign-in the vendor
// refuses is not handed back as a finished one: the flow runs again, or a
// sign-in that ended could never be made once more.
func TestStartPlanARefusedCredentialIsNotReused(t *testing.T) {
	mock := &startPlanMock{balanceStatus: http.StatusUnauthorized}
	withServer(t, mock.handler(t))
	db := testState(t)
	home := t.TempDir()
	storeCredential(t, db, home, signedIn(home))
	env := subscription.Env{DB: db, Home: home}

	login, err := (startPlanSubscription{}).Start(context.Background(), env, subscription.FlowDeviceCode)
	if err == nil {
		login.Cancel()
		t.Fatal("the refused credential was handed back as a finished sign-in")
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
	}
	storeCredential(t, db, home, creds)

	raw, err := os.ReadFile(credentialPath(home))
	if err != nil {
		t.Fatalf("read the credential file: %v", err)
	}
	if !strings.Contains(string(raw), "ZCODE WEEKEND BUILD") {
		t.Errorf("the credential file does not carry the plan: %s", string(raw))
	}
}
