// The subscriptions page's API as the page drives it (plan 265): the registry's
// list, a finished sign-in's offers, and the write that turns chosen offers
// into model rows.
package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/subscription"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
	"github.com/stretchr/testify/require"
)

// The subscriptions page lists what the registry offers, with each sign-in's
// state; a finished sign-in's offers can be written, and only those.
func TestSubscriptionsAPIProvision(t *testing.T) {
	_, do := modelsPageServer(t)
	chatGPT, _ := loginStubs(t)
	chatGPT.state = turn.SignInCheck{State: turn.SignInUsable}
	reasoningOff := true
	chatGPT.offers = []subscription.Offer{{
		Provider: "chatgpt", Model: "gpt-5-codex", Name: "GPT-5 Codex", BaseURL: "https://chatgpt.com/backend-api/codex", Default: true,
		ContextWindow: 400000, Modalities: llm.Modalities{llm.ModalityImage: true}, KeyRequired: true, FromStaticList: true,
		Efforts: []string{"low", "medium", "high"}, DefaultEffort: "medium", ReasoningOff: &reasoningOff,
	}}
	previous := gatewaySubscriptions
	gatewaySubscriptions = func() []subscription.Subscription { return []subscription.Subscription{chatGPT} }
	t.Cleanup(func() { gatewaySubscriptions = previous })

	rec := do(http.MethodGet, "/api/subscriptions")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var list []struct {
		ID    string   `json:"id"`
		Name  string   `json:"name"`
		Flows []string `json:"flows"`
		State string   `json:"state"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &list))
	require.Len(t, list, 1)
	require.Equal(t, "chatgpt", list[0].ID)
	require.Equal(t, "usable", list[0].State)
	require.Equal(t, []string{subscription.FlowBrowserCallback, subscription.FlowPasteCallback}, list[0].Flows)

	rec = do(http.MethodGet, "/api/subscriptions/chatgpt/offers")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var offers []struct {
		Provider       string `json:"provider"`
		Model          string `json:"model"`
		Name           string `json:"name"`
		Endpoint       string `json:"endpoint"`
		Default        bool   `json:"default"`
		Held           bool   `json:"held"`
		NeedsKey       bool   `json:"needs_key"`
		FromStaticList bool   `json:"from_static_list"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &offers))
	require.Len(t, offers, 1)
	// The page draws the vendor's name beside the wire id the row carries.
	require.Equal(t, "gpt-5-codex", offers[0].Model)
	require.Equal(t, "GPT-5 Codex", offers[0].Name)
	require.Equal(t, "https://chatgpt.com/backend-api/codex", offers[0].Endpoint)
	require.True(t, offers[0].Default)
	// Nothing is held before the write: a first sign-in opens on the vendor's
	// own default.
	require.False(t, offers[0].Held)
	// The two facts a plan that asks for a pasted key adds (plan 281).
	require.True(t, offers[0].NeedsKey)
	require.True(t, offers[0].FromStaticList)

	// A row the subscription never listed cannot be written through it.
	rec = do(http.MethodPost, "/api/subscriptions/chatgpt/provision",
		`{"offers":[{"provider":"chatgpt","model":"gpt-3.5","base_url":"https://chatgpt.com/backend-api/codex"}]}`)
	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), "没有你选择的那一行")

	// The listed one is written, and the first model an agent gets is its
	// default. Each offer carries its own subagent authorization, which lands on
	// the row it wrote (283).
	rec = do(http.MethodPost, "/api/subscriptions/chatgpt/provision",
		`{"offers":[{"provider":"chatgpt","model":"gpt-5-codex","base_url":"https://chatgpt.com/backend-api/codex","subagent_allowed":true}]}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var written struct {
		IDs []string `json:"ids"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &written))
	require.Len(t, written.IDs, 1)
	rows, _ := llmModelRows(t, do)
	writtenRow := llmModelByID(t, rows, written.IDs[0])
	require.Equal(t, true, writtenRow["subagent_allowed"])
	// The listing's capabilities from the offer landed on the row as its own:
	// the window it declared and the image switch, not the catalog's guess.
	caps, _ := writtenRow["caps"].(map[string]any)
	require.EqualValues(t, 400_000, caps["context_window"])
	require.Equal(t, true, caps["images"])
	// The listing's thinking answers land beside them: its levels, the level it
	// defaults to, and its off switch — three facts the model page reads back.
	require.Equal(t, []any{"low", "medium", "high"}, caps["efforts"])
	require.Equal(t, "medium", caps["default_effort"])
	require.Equal(t, true, caps["reasoning_off"])
	_, defaultID := llmModelRows(t, do)
	require.Equal(t, written.IDs[0], defaultID)

	// After the write the same listing says the row is this install's own,
	// which is what the page preselects.
	rec = do(http.MethodGet, "/api/subscriptions/chatgpt/offers")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var after []struct {
		Held bool `json:"held"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &after))
	require.Len(t, after, 1)
	require.True(t, after[0].Held, "a model this install holds must be marked for the page")

	// A plan that needs a key answers with its choices or its consent.
	chatGPT.provisionErr = subscription.ErrKeyChoice{Keys: []subscription.KeyCandidate{{ID: "k1", Name: "main", Tail: "1234"}}}
	rec = do(http.MethodPost, "/api/subscriptions/chatgpt/provision",
		`{"offers":[{"provider":"chatgpt","model":"gpt-5-codex","base_url":"https://chatgpt.com/backend-api/codex"}]}`)
	require.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), `"key_choice"`)
	require.Contains(t, rec.Body.String(), `"tail":"1234"`)

	chatGPT.provisionErr = subscription.ErrNoKey
	rec = do(http.MethodPost, "/api/subscriptions/chatgpt/provision",
		`{"offers":[{"provider":"chatgpt","model":"gpt-5-codex","base_url":"https://chatgpt.com/backend-api/codex"}]}`)
	require.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), `"needs_key_consent":true`)

	// A plan whose key the user pastes asks for one, naming the plan and where
	// the key comes from, and the key the page sends is what the subscription
	// was told (plan 281).
	chatGPT.provisionErr = subscription.ErrPlanKeyRequired{
		Plan: "coding-plan", PlanLabel: "Coding Plan", ConsoleURL: "https://console.example.test/apiKey",
	}
	rec = do(http.MethodPost, "/api/subscriptions/chatgpt/provision",
		`{"offers":[{"provider":"chatgpt","model":"gpt-5-codex","base_url":"https://chatgpt.com/backend-api/codex"}],"key":"ark-pasted-placeholder"}`)
	require.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	var needKey struct {
		Error    string `json:"error"`
		NeedsKey bool   `json:"needs_key"`
		Plan     string `json:"plan"`
		Console  string `json:"console_url"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &needKey))
	require.True(t, needKey.NeedsKey)
	require.Equal(t, "coding-plan", needKey.Plan)
	require.Equal(t, "https://console.example.test/apiKey", needKey.Console)
	require.NotContains(t, rec.Body.String(), "ark-pasted-placeholder")

	// A row only a person can re-key says so instead of "the sign-in is the
	// credential".
	chatGPT.provisionErr = subscription.ErrKeyPasted
	rec = do(http.MethodPost, "/api/subscriptions/chatgpt/provision",
		`{"offers":[{"provider":"chatgpt","model":"gpt-5-codex","base_url":"https://chatgpt.com/backend-api/codex"}]}`)
	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), "重新粘一次")

	// The key the page sends reaches the subscription's own write.
	chatGPT.provisionErr = nil
	rec = do(http.MethodPost, "/api/subscriptions/chatgpt/provision",
		`{"offers":[{"provider":"chatgpt","model":"gpt-5-codex","base_url":"https://chatgpt.com/backend-api/codex"}],"key":"ark-pasted-placeholder"}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	chatGPT.mu.Lock()
	sent := chatGPT.provisions[len(chatGPT.provisions)-1]
	chatGPT.mu.Unlock()
	require.Equal(t, "ark-pasted-placeholder", sent.Key)

	require.Equal(t, http.StatusNotFound, do(http.MethodGet, "/api/subscriptions/zhipuai/offers").Code)
}

// An offer's modalities are the listing's own answers: every kind it
// characterized, each with its answer. A kind the listing said nothing about is
// absent from the list — "no" is an answer only a listing can give, which is
// why the row such an offer writes leaves that kind undeclared too. One list
// carries every kind, so a modality this build has no field for still travels.
func TestSubscriptionsAPIOffersCarryTheListingsModalities(t *testing.T) {
	_, do := modelsPageServer(t)
	chatGPT, _ := loginStubs(t)
	chatGPT.state = turn.SignInCheck{State: turn.SignInUsable}
	chatGPT.offers = []subscription.Offer{
		{Provider: "chatgpt", Model: "declared", BaseURL: "https://chatgpt.com/backend-api/codex",
			Modalities: llm.Modalities{llm.ModalityImage: true, llm.ModalityPDF: false}},
		{Provider: "chatgpt", Model: "undeclared", BaseURL: "https://chatgpt.com/backend-api/codex"},
	}
	previous := gatewaySubscriptions
	gatewaySubscriptions = func() []subscription.Subscription { return []subscription.Subscription{chatGPT} }
	t.Cleanup(func() { gatewaySubscriptions = previous })

	rec := do(http.MethodGet, "/api/subscriptions/chatgpt/offers")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var offers []struct {
		Model      string `json:"model"`
		Modalities []struct {
			Kind      string `json:"kind"`
			Supported bool   `json:"supported"`
		} `json:"modalities"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &offers))
	require.Len(t, offers, 2)
	require.Equal(t, "declared", offers[0].Model)
	require.Equal(t, []struct {
		Kind      string `json:"kind"`
		Supported bool   `json:"supported"`
	}{
		{Kind: "image", Supported: true},
		{Kind: "pdf", Supported: false},
	}, offers[0].Modalities)
	require.Equal(t, "undeclared", offers[1].Model)
	require.Empty(t, offers[1].Modalities, "a listing that said nothing must not answer at all")
}

// The picker's facts are the listing's own: the output budget, the thinking
// levels and their default, and the extra capabilities. An unknown boolean is
// absent from the wire — "no" is an answer only a listing can give, so a
// listing that said nothing must not travel as a false.
func TestSubscriptionsAPIOffersCarryTheListingsModelFacts(t *testing.T) {
	_, do := modelsPageServer(t)
	chatGPT, _ := loginStubs(t)
	chatGPT.state = turn.SignInCheck{State: turn.SignInUsable}
	yes, no := true, false
	chatGPT.offers = []subscription.Offer{
		{Provider: "zcode", Model: "GLM-5.4", BaseURL: "https://api.z.ai/api/coding/paas/v4", APIPath: "/messages",
			ContextWindow: 500000, MaxOutputTokens: 128000,
			Efforts: []string{"low", "high", "max"}, DefaultEffort: "max",
			ReasoningOff: &no,
			Modalities: llm.Modalities{
				llm.ModalityImage: true, llm.ModalityPDF: true,
				llm.ModalityVideo: true, llm.ModalityAudio: false,
			},
			SupportsToolCall:              &yes,
			SupportsNativeWebSearch:       &yes,
			SupportsMidConversationSystem: &yes,
			SupportsJSONSchemaOutput:      &no},
		{Provider: "zcode", Model: "sparse", BaseURL: "https://api.z.ai/api/coding/paas/v4", APIPath: "/messages"},
	}
	previous := gatewaySubscriptions
	gatewaySubscriptions = func() []subscription.Subscription { return []subscription.Subscription{chatGPT} }
	t.Cleanup(func() { gatewaySubscriptions = previous })

	rec := do(http.MethodGet, "/api/subscriptions/chatgpt/offers")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var offers []struct {
		Model                    string   `json:"model"`
		ContextWindow            int64    `json:"context_window"`
		MaxOutputTokens          int64    `json:"max_output_tokens"`
		Efforts                  []string `json:"efforts"`
		DefaultEffort            string   `json:"default_effort"`
		ReasoningOff             *bool    `json:"reasoning_off"`
		SupportsToolCall         *bool    `json:"supports_tool_call"`
		SupportsNativeWebSearch  *bool    `json:"supports_native_web_search"`
		SupportsMidConvSystem    *bool    `json:"supports_mid_conversation_system"`
		SupportsJSONSchemaOutput *bool    `json:"supports_json_schema_output"`
		Modalities               []struct {
			Kind      string `json:"kind"`
			Supported bool   `json:"supported"`
		} `json:"modalities"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &offers))
	require.Len(t, offers, 2)

	full := offers[0]
	require.Equal(t, "GLM-5.4", full.Model)
	require.EqualValues(t, 500000, full.ContextWindow)
	require.EqualValues(t, 128000, full.MaxOutputTokens)
	require.Equal(t, []string{"low", "high", "max"}, full.Efforts)
	require.Equal(t, "max", full.DefaultEffort)
	require.NotNil(t, full.ReasoningOff, "a stated false travels; it is not the same as no answer")
	require.False(t, *full.ReasoningOff)
	require.NotNil(t, full.SupportsToolCall)
	require.True(t, *full.SupportsToolCall)
	require.NotNil(t, full.SupportsNativeWebSearch)
	require.True(t, *full.SupportsNativeWebSearch)
	require.NotNil(t, full.SupportsMidConvSystem)
	require.True(t, *full.SupportsMidConvSystem)
	require.NotNil(t, full.SupportsJSONSchemaOutput, "a false answer travels; it is not the same as no answer")
	require.False(t, *full.SupportsJSONSchemaOutput)
	require.Equal(t, []struct {
		Kind      string `json:"kind"`
		Supported bool   `json:"supported"`
	}{
		{Kind: "audio", Supported: false},
		{Kind: "image", Supported: true},
		{Kind: "pdf", Supported: true},
		{Kind: "video", Supported: true},
	}, full.Modalities)

	sparse := offers[1]
	require.Equal(t, "sparse", sparse.Model)
	require.Zero(t, sparse.ContextWindow)
	require.Zero(t, sparse.MaxOutputTokens)
	require.Empty(t, sparse.Efforts)
	require.Empty(t, sparse.DefaultEffort)
	require.Nil(t, sparse.SupportsToolCall)
	require.Nil(t, sparse.SupportsNativeWebSearch)
	require.Nil(t, sparse.SupportsMidConvSystem)
	require.Nil(t, sparse.SupportsJSONSchemaOutput)

	// On the wire the unknown answers are absent, not false: a page cannot
	// tell "the listing said no" from "the listing said nothing" if both
	// arrive as false.
	var raw []map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &raw))
	require.Len(t, raw, 2)
	for _, key := range []string{
		"supports_tool_call", "supports_native_web_search",
		"supports_mid_conversation_system", "supports_json_schema_output",
		"reasoning_off",
	} {
		require.NotContains(t, raw[1], key, "a listing that said nothing must not answer at all")
		require.Contains(t, raw[0], key)
	}
	require.NotContains(t, raw[1], "max_output_tokens")
	require.NotContains(t, raw[1], "efforts")
	require.NotContains(t, raw[1], "default_effort")
}

// The account a stored sign-in names rides the registry's list, and the logout
// route answers every way its contract reads: 204 with the stub asked, 409
// with the external source named, 404 for a subscription that cannot remove a
// login and for an id no subscription carries. The rows the sign-in wrote
// survive the sign-out; the next listing marks their source missing.
func TestSubscriptionsAPIAccountAndLogout(t *testing.T) {
	s, do := modelsPageServer(t)
	chatGPT, openCode := loginStubs(t)
	chatGPT.state = turn.SignInCheck{State: turn.SignInUsable}
	chatGPT.hasAccount = true
	chatGPT.account = subscription.Account{Name: "dev@example.test", Detail: "plus", SharedPath: "/Users/codex/.codex/auth.json"}
	openCode.state = turn.SignInCheck{State: turn.SignInUsable}
	openCode.hasAccount = true
	openCode.account = subscription.Account{Name: "OPENCODE_API_KEY", EnvKey: true}
	previous := gatewaySubscriptions
	gatewaySubscriptions = func() []subscription.Subscription { return []subscription.Subscription{chatGPT, openCode} }
	t.Cleanup(func() { gatewaySubscriptions = previous })

	rec := do(http.MethodGet, "/api/subscriptions")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var list []struct {
		ID      string `json:"id"`
		State   string `json:"state"`
		Account *struct {
			Name       string `json:"name"`
			Detail     string `json:"detail"`
			EnvKey     bool   `json:"env_key"`
			SharedPath string `json:"shared_path"`
		} `json:"account"`
		CanLogout bool `json:"can_logout"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &list))
	require.Len(t, list, 2)
	require.Equal(t, "chatgpt", list[0].ID)
	require.NotNil(t, list[0].Account, "a named account must ride the row")
	require.Equal(t, "dev@example.test", list[0].Account.Name)
	require.Equal(t, "plus", list[0].Account.Detail)
	require.Equal(t, "/Users/codex/.codex/auth.json", list[0].Account.SharedPath)
	require.True(t, list[0].CanLogout)
	// The environment's key is a sign-in this surface cannot remove: it is
	// named, and no sign-out is offered for it.
	require.NotNil(t, list[1].Account)
	require.Equal(t, "OPENCODE_API_KEY", list[1].Account.Name)
	require.True(t, list[1].Account.EnvKey)
	require.False(t, list[1].CanLogout)

	// A row this sign-in wrote survives the sign-out, and the next listing
	// marks its source missing — the login is the credential, not the row.
	empty := ""
	rowID, err := process.UpsertLLMModel(context.Background(), s.Env.SQL, process.LLMModelInput{
		Provider: "chatgpt", Model: "gpt-5-codex", BaseURL: "https://chatgpt.com/backend-api/codex",
		APIKey: &empty, Source: "chatgpt",
	})
	require.NoError(t, err)

	rec = do(http.MethodPost, "/api/subscriptions/chatgpt/logout")
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	require.Empty(t, rec.Body.String(), "204 answers nothing; the page refreshes itself")
	require.Equal(t, 1, chatGPT.logoutCount())

	chatGPT.state = turn.SignInCheck{State: turn.SignInMissing}
	rows, _ := llmModelRows(t, do)
	require.Len(t, rows, 1, "the model rows must survive the sign-out")
	require.Equal(t, rowID, rows[0]["id"])
	// The models list answers from the stored row and asks no vendor, so it
	// claims no state at all — the subscriptions page above is where the
	// sign-in's health is read (owner 2026-12-02).
	require.Nil(t, rows[0]["source_state"])

	// An external source answers 409 and says so, so the page never promises a
	// signed-out state it did not reach.
	chatGPT.logoutErr = fmt.Errorf("unset QODER_PERSONAL_ACCESS_TOKEN: %w", subscription.ErrExternalLogin)
	rec = do(http.MethodPost, "/api/subscriptions/chatgpt/logout")
	require.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), `"external_login":true`)
	require.Contains(t, rec.Body.String(), "重新登录")
	chatGPT.logoutErr = nil

	// A subscription without the capability answers 404 in both languages'
	// words: there is no login it can remove.
	baseOnly := struct{ subscription.Subscription }{chatGPT}
	prevSubs := gatewaySubscriptions
	gatewaySubscriptions = func() []subscription.Subscription { return []subscription.Subscription{baseOnly} }
	prevByID := gatewaySubscriptionByID
	gatewaySubscriptionByID = func(id string) (subscription.Subscription, bool) {
		if strings.EqualFold(strings.TrimSpace(id), "chatgpt") {
			return baseOnly, true
		}
		return nil, false
	}
	t.Cleanup(func() {
		gatewaySubscriptions = prevSubs
		gatewaySubscriptionByID = prevByID
	})
	rec = do(http.MethodPost, "/api/subscriptions/chatgpt/logout")
	require.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), "没有可退出的登录")

	// An id no subscription carries is the same 404 every route answers.
	rec = do(http.MethodPost, "/api/subscriptions/nosuch/logout")
	require.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), "没有这个订阅")

	// Only POST is served; anything else is the routes' uniform 405.
	require.Equal(t, http.StatusMethodNotAllowed, do(http.MethodGet, "/api/subscriptions/chatgpt/logout").Code)
}

// The plan meter one subscription reports: the windows a surface paints, the
// "no login stored" answer that is not an error, and a vendor refusal that is.
func TestSubscriptionsAPIUsage(t *testing.T) {
	_, do := modelsPageServer(t)
	chatGPT, _ := loginStubs(t)
	previous := gatewaySubscriptions
	gatewaySubscriptions = func() []subscription.Subscription { return []subscription.Subscription{chatGPT} }
	t.Cleanup(func() { gatewaySubscriptions = previous })

	percent := 58
	chatGPT.mu.Lock()
	chatGPT.usage = subscription.Usage{Model: "MiniMax-M3", Windows: []subscription.UsageWindow{
		{Kind: subscription.UsageInterval, RemainingPercent: &percent, ResetsAt: time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)},
		{Kind: subscription.UsageWeekly, Unlimited: true},
	}}
	chatGPT.usageFound = true
	chatGPT.mu.Unlock()

	rec := do(http.MethodGet, "/api/subscriptions/chatgpt/usage")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var body struct {
		Supported bool   `json:"supported"`
		SignedIn  bool   `json:"signed_in"`
		Model     string `json:"model"`
		Windows   []struct {
			Kind             string `json:"kind"`
			RemainingPercent *int   `json:"remaining_percent"`
			Unlimited        bool   `json:"unlimited"`
			ResetsAt         string `json:"resets_at"`
		} `json:"windows"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.True(t, body.Supported)
	require.True(t, body.SignedIn)
	require.Equal(t, "MiniMax-M3", body.Model)
	require.Len(t, body.Windows, 2)
	require.Equal(t, "interval", body.Windows[0].Kind)
	require.Equal(t, 58, *body.Windows[0].RemainingPercent)
	require.Equal(t, "2026-12-07T12:00:00Z", body.Windows[0].ResetsAt)
	require.Equal(t, "weekly", body.Windows[1].Kind)
	require.True(t, body.Windows[1].Unlimited)
	require.Empty(t, body.Windows[1].ResetsAt)

	// No login stored: a supported meter with nothing to show, not an error.
	chatGPT.mu.Lock()
	chatGPT.usageFound = false
	chatGPT.mu.Unlock()
	rec = do(http.MethodGet, "/api/subscriptions/chatgpt/usage")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.True(t, body.Supported)
	require.False(t, body.SignedIn)
	require.Empty(t, body.Windows)

	// A vendor that will not answer: the meter is optional, and the page keeps
	// the account line it already has.
	chatGPT.mu.Lock()
	chatGPT.usageFound = true
	chatGPT.usageErr = errors.New("auth failed")
	chatGPT.mu.Unlock()
	rec = do(http.MethodGet, "/api/subscriptions/chatgpt/usage")
	require.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
}

// The per-model balances and the plan end ride the DTO: a plan that meters
// each model on its own answers one row per model, and the account row says
// when the plan ends.
func TestSubscriptionsAPIUsageCarriesThePerModelBalances(t *testing.T) {
	_, do := modelsPageServer(t)
	chatGPT, _ := loginStubs(t)
	previous := gatewaySubscriptions
	gatewaySubscriptions = func() []subscription.Subscription { return []subscription.Subscription{chatGPT} }
	t.Cleanup(func() { gatewaySubscriptions = previous })

	percent := 100
	remaining, total := int64(100_000_000), int64(100_000_000)
	chatGPT.mu.Lock()
	chatGPT.usage = subscription.Usage{Models: []subscription.ModelUsage{{
		Model:            "GLM-5.4",
		Name:             "GLM-5.4",
		RemainingPercent: &percent,
		RemainingUnits:   &remaining,
		TotalUnits:       &total,
		ResetsAt:         time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC),
	}}}
	chatGPT.usageFound = true
	chatGPT.mu.Unlock()

	rec := do(http.MethodGet, "/api/subscriptions/chatgpt/usage")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var body struct {
		Supported bool `json:"supported"`
		Models    []struct {
			Model            string `json:"model"`
			Name             string `json:"name"`
			RemainingPercent *int   `json:"remaining_percent"`
			RemainingUnits   *int64 `json:"remaining_units"`
			TotalUnits       *int64 `json:"total_units"`
			ResetsAt         string `json:"resets_at"`
		} `json:"models"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.True(t, body.Supported)
	require.Len(t, body.Models, 1)
	require.Equal(t, "GLM-5.4", body.Models[0].Model)
	require.Equal(t, "GLM-5.4", body.Models[0].Name)
	require.Equal(t, 100, *body.Models[0].RemainingPercent)
	require.Equal(t, int64(100_000_000), *body.Models[0].RemainingUnits)
	require.Equal(t, int64(100_000_000), *body.Models[0].TotalUnits)
	require.Equal(t, "2026-12-14T09:00:00Z", body.Models[0].ResetsAt)
}

// The account row says when the plan the account holds ends, and says
// nothing when the vendor published no end.
func TestSubscriptionsAPIAccountCarriesThePlanEnd(t *testing.T) {
	_, do := modelsPageServer(t)
	chatGPT, _ := loginStubs(t)
	chatGPT.state = turn.SignInCheck{State: turn.SignInUsable}
	chatGPT.hasAccount = true
	chatGPT.account = subscription.Account{
		Name:          "dev@example.test",
		Detail:        "ZCODE WEEKEND BUILD",
		PlanExpiresAt: time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC),
	}
	previous := gatewaySubscriptions
	gatewaySubscriptions = func() []subscription.Subscription { return []subscription.Subscription{chatGPT} }
	t.Cleanup(func() { gatewaySubscriptions = previous })

	rec := do(http.MethodGet, "/api/subscriptions")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var list []struct {
		Account *struct {
			Name          string `json:"name"`
			Detail        string `json:"detail"`
			PlanExpiresAt string `json:"plan_expires_at"`
		} `json:"account"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &list))
	require.Len(t, list, 1)
	require.NotNil(t, list[0].Account)
	require.Equal(t, "ZCODE WEEKEND BUILD", list[0].Account.Detail)
	require.Equal(t, "2026-12-14T09:00:00Z", list[0].Account.PlanExpiresAt)

	// An account whose plan has no published end says nothing about one.
	chatGPT.account = subscription.Account{Name: "dev@example.test"}
	rec = do(http.MethodGet, "/api/subscriptions")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var plain []struct {
		Account *struct {
			Name          string `json:"name"`
			PlanExpiresAt string `json:"plan_expires_at"`
		} `json:"account"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &plain))
	require.Len(t, plain, 1)
	require.NotNil(t, plain[0].Account)
	require.Empty(t, plain[0].Account.PlanExpiresAt)
}

// An empty offers list can be the account's own answer (no plan on it, every
// model's quota spent): the subscriptions row carries the subscription's
// sentence for the page to show in place of the empty picker, picked by the
// request's language, and a sign-in that cannot explain — or has no login to
// explain — leaves the field out.
func TestSubscriptionsAPIOffersNote(t *testing.T) {
	s, do := modelsPageServer(t)
	chatGPT, openCode := loginStubs(t)
	chatGPT.state = turn.SignInCheck{State: turn.SignInUsable}
	chatGPT.offersNoteEn = "This account holds no active Start Plan; sign in with another account"
	chatGPT.offersNoteZh = "此账号没有可用的 Start Plan，请换一个账号登录"
	openCode.state = turn.SignInCheck{State: turn.SignInUsable}
	previous := gatewaySubscriptions
	gatewaySubscriptions = func() []subscription.Subscription { return []subscription.Subscription{chatGPT, openCode} }
	t.Cleanup(func() { gatewaySubscriptions = previous })

	rec := do(http.MethodGet, "/api/subscriptions")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var list []struct {
		ID         string `json:"id"`
		OffersNote string `json:"offers_note"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &list))
	require.Len(t, list, 2)
	require.Equal(t, chatGPT.offersNoteZh, list[0].OffersNote)
	require.Empty(t, list[1].OffersNote)

	// The browser asking for English gets the English sentence.
	req := httptest.NewRequest(http.MethodGet, "/api/subscriptions", nil)
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	en := httptest.NewRecorder()
	s.handleSubscriptions(en, req)
	require.Equal(t, http.StatusOK, en.Code, en.Body.String())
	var english []struct {
		ID         string `json:"id"`
		OffersNote string `json:"offers_note"`
	}
	require.NoError(t, json.Unmarshal(en.Body.Bytes(), &english))
	require.Equal(t, chatGPT.offersNoteEn, english[0].OffersNote)

	// A sign-in that is not signed in has no empty state to explain.
	chatGPT.state = turn.SignInCheck{State: turn.SignInMissing}
	rec = do(http.MethodGet, "/api/subscriptions")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var missing []struct {
		OffersNote string `json:"offers_note"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &missing))
	require.Empty(t, missing[0].OffersNote)
}
