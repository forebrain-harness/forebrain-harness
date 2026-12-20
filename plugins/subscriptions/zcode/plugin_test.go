// plugin_test.go proves the plugin's front door: the registrations, the
// subscription contract, the offers, the provisioning and the client the
// factory builds.
//
// Every server in here is synthetic and every credential is synthetic: no
// real ZCode endpoint is contacted and no real token is read or written.
package zcode

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/subscription"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

// TestPluginRegistersTheProviderAndTheSignIn proves the plugin's three
// registrations happened.
func TestPluginRegistersTheProviderAndTheSignIn(t *testing.T) {
	if !llm.HasProviderFactory(providerID) {
		t.Error("the provider factory was not registered")
	}
	found := false
	for _, sub := range subscription.Registry() {
		if sub.ID() == providerID {
			found = true
			break
		}
	}
	if !found {
		t.Error("the sign-in was not registered")
	}
	provider, ok := config.BuiltinProviderByID(providerID)
	if !ok {
		t.Fatal("the provider was not registered")
	}
	if !provider.LoginBacked {
		t.Error("the provider is not login-backed")
	}
	if len(provider.Endpoints) != 1 {
		t.Fatalf("the provider has %d endpoints, want 1", len(provider.Endpoints))
	}
	if provider.Endpoints[0].BaseURL != zcodeInferenceEndpoint {
		t.Errorf("the endpoint = %q, want %q", provider.Endpoints[0].BaseURL, zcodeInferenceEndpoint)
	}
	if provider.Endpoints[0].APIPath != config.APIPathAnthropicMessages {
		t.Errorf("the api path = %q, want %q", provider.Endpoints[0].APIPath, config.APIPathAnthropicMessages)
	}
}

// TestPluginSubscriptionFlowsAndLabels proves the sign-in's own metadata.
func TestPluginSubscriptionFlowsAndLabels(t *testing.T) {
	sub := zcodeSubscription{}
	en, zh := sub.Label()
	if en == "" || zh == "" {
		t.Errorf("the labels = %q and %q, want both", en, zh)
	}
	flows := sub.Flows()
	if len(flows) != 1 || flows[0] != subscription.FlowDeviceCode {
		t.Errorf("the flows = %v, want the device code flow only", flows)
	}
}

// TestPluginProbeReportsTheSignInState proves the probe tells the three
// states apart.
func TestPluginProbeReportsTheSignInState(t *testing.T) {
	db := testState(t)
	home := t.TempDir()
	sub := zcodeSubscription{}
	env := subscription.Env{Home: home, DB: db}

	check := sub.Probe(context.Background(), env)
	if check.State != turn.SignInMissing {
		t.Errorf("the state = %v, want missing", check.State)
	}

	creds := testCredential()
	storeCredential(t, db, home, creds)
	check = sub.Probe(context.Background(), env)
	if check.State != turn.SignInUsable {
		t.Errorf("the state = %v, want usable", check.State)
	}
}

// TestPluginAccountNamesTheAccount proves the account page shows the stored
// display name and the plan, and nothing else.
func TestPluginAccountNamesTheAccount(t *testing.T) {
	db := testState(t)
	home := t.TempDir()
	creds := testCredential()
	creds.User = zcodeUser{UserID: "user-1", Name: "Tester"}
	storeCredential(t, db, home, creds)
	account, ok, err := (zcodeSubscription{}).Account(context.Background(), subscription.Env{Home: home, DB: db})
	if err != nil {
		t.Fatalf("Account = %v, want no error", err)
	}
	if !ok {
		t.Fatal("the account was not named")
	}
	if account.Name != "Tester" {
		t.Errorf("the name = %q, want Tester", account.Name)
	}
	if account.Detail != planDetail {
		t.Errorf("the detail = %q, want %q", account.Detail, planDetail)
	}
	if strings.Contains(account.Name, goldenSecret) {
		t.Error("the account name carries a secret")
	}
}

// TestPluginLogoutRemovesOnlyForebrainsCredential proves the sign-out takes
// the credential and leaves the rows alone.
func TestPluginLogoutRemovesOnlyForebrainsCredential(t *testing.T) {
	db := testState(t)
	home := t.TempDir()
	storeCredential(t, db, home, testCredential())
	if err := (zcodeSubscription{}).Logout(context.Background(), subscription.Env{Home: home, DB: db}); err != nil {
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

// TestPluginOffersListThePlannedModels proves the offers carry the plan, the
// endpoint and the capabilities the listing declared.
func TestPluginOffersListThePlannedModels(t *testing.T) {
	db := testState(t)
	home := t.TempDir()
	creds := testCredential()
	creds.JWT = "zcode-jwt"
	storeCredential(t, db, home, creds)

	// The client configuration answers, but names no provider document: the
	// listing falls back to the shipped table.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, `{"code":0,"data":{"configs":{}}}`)
	}))
	defer server.Close()
	saveKnobs(t)
	zcodeBaseURL = server.URL

	offers, err := (zcodeSubscription{}).Offers(context.Background(), subscription.Env{Home: home, DB: db})
	if err != nil {
		t.Fatalf("Offers = %v, want no error", err)
	}
	if len(offers) != 3 {
		t.Fatalf("the offers = %d, want 3", len(offers))
	}
	byModel := map[string]subscription.Offer{}
	for _, offer := range offers {
		byModel[offer.Model] = offer
	}
	for _, id := range []string{"GLM-5.4", "GLM-5.3", "GLM-5.3-Flash"} {
		offer, ok := byModel[id]
		if !ok {
			t.Fatalf("the offer for %s is missing", id)
		}
		if offer.Subscription != providerID {
			t.Errorf("%s: the subscription = %q, want %q", id, offer.Subscription, providerID)
		}
		if offer.Plan != planCodingPlan {
			t.Errorf("%s: the plan = %q, want %q", id, offer.Plan, planCodingPlan)
		}
		if offer.PlanLabel != planCodingPlanLabel {
			t.Errorf("%s: the plan label = %q, want %q", id, offer.PlanLabel, planCodingPlanLabel)
		}
		if offer.Provider != providerID {
			t.Errorf("%s: the provider = %q, want %q", id, offer.Provider, providerID)
		}
		if offer.BaseURL != zcodeInferenceEndpoint {
			t.Errorf("%s: the base url = %q, want %q", id, offer.BaseURL, zcodeInferenceEndpoint)
		}
		if offer.APIPath != zcodeInferencePath {
			t.Errorf("%s: the api path = %q, want %q", id, offer.APIPath, zcodeInferencePath)
		}
		if offer.CatalogProvider != catalogProvider {
			t.Errorf("%s: the catalog provider = %q, want %q", id, offer.CatalogProvider, catalogProvider)
		}
		if offer.MaxOutputTokens != 128000 {
			t.Errorf("%s: the output budget = %d, want 128000", id, offer.MaxOutputTokens)
		}
		if offer.DefaultEffort != defaultModelEffort {
			t.Errorf("%s: the default effort = %q, want %q", id, offer.DefaultEffort, defaultModelEffort)
		}
		if len(offer.Efforts) != 3 {
			t.Errorf("%s: the efforts = %v, want three", id, offer.Efforts)
		}
		if offer.SupportsToolCall == nil || !*offer.SupportsToolCall {
			t.Errorf("%s: the tool call capability is not carried", id)
		}
		if offer.SupportsNativeWebSearch == nil {
			t.Errorf("%s: the web search capability is not carried", id)
		}
		if offer.SupportsMidConversationSystem == nil {
			t.Errorf("%s: the mid-conversation system capability is not carried", id)
		}
		if offer.SupportsJSONSchemaOutput == nil || *offer.SupportsJSONSchemaOutput {
			t.Errorf("%s: the JSON schema capability is not carried", id)
		}
		if !offer.FromStaticList {
			t.Errorf("%s: the offer does not say it came from the shipped table", id)
		}
	}
	if got := byModel["GLM-5.4"].ContextWindow; got != 1000000 {
		t.Errorf("GLM-5.4 context window = %d, want 1000000", got)
	}
	if !byModel[defaultModelID].Default {
		t.Errorf("%s is not the default row", defaultModelID)
	}
	if byModel["GLM-5.3"].Default {
		t.Error("GLM-5.3 is the default row")
	}
}

// TestPluginProvisionWritesKeylessRows proves the rows a provision writes
// carry no key.
func TestPluginProvisionWritesKeylessRows(t *testing.T) {
	db := testState(t)
	home := t.TempDir()
	offer := offerFor(staticZcodeModels()[0])
	ids, err := (zcodeSubscription{}).Provision(context.Background(), subscription.Env{Home: home, DB: db}, []subscription.Offer{offer}, subscription.ProvisionOptions{})
	if err != nil {
		t.Fatalf("Provision = %v, want no error", err)
	}
	if len(ids) != 1 || ids[0] == "" {
		t.Fatalf("the row ids = %v, want one", ids)
	}
	row, err := readModelRow(t, db, ids[0])
	if err != nil {
		t.Fatalf("read the row: %v", err)
	}
	if row.APIKey != "" {
		t.Errorf("the row carries the key %q, want none", row.APIKey)
	}
	if row.Provider != providerID || row.Model != offer.Model {
		t.Errorf("the row is %s/%s, want %s/%s", row.Provider, row.Model, providerID, offer.Model)
	}
	if row.BaseURL != zcodeInferenceEndpoint {
		t.Errorf("the row's base url = %q, want %q", row.BaseURL, zcodeInferenceEndpoint)
	}
}

// TestPluginRefreshKeyHasNoKeyToRefresh proves a sign-in-backed row has no
// key to fetch again.
func TestPluginRefreshKeyHasNoKeyToRefresh(t *testing.T) {
	err := (zcodeSubscription{}).RefreshKey(context.Background(), subscription.Env{}, "GLM-5.4")
	if err != subscription.ErrNoKeyToRefresh {
		t.Fatalf("the error = %v, want ErrNoKeyToRefresh", err)
	}
}

// TestPluginFactorySignsAStreamingCall proves the client the factory builds
// signs its request and that the existing Anthropic stack still reads the
// answer.
//
// The mock server answers the handshake and then streams a reply with text,
// thinking, a tool call and usage: the parser this repository already has
// must see all of it.
func TestPluginFactorySignsAStreamingCall(t *testing.T) {
	t.Setenv("FOREBRAIN_LLM_HTTP_DEBUG", "0")
	home := t.TempDir()
	t.Setenv("FOREBRAIN_HOME", home)
	db := testState(t)
	storeCredential(t, db, home, testCredential())

	var mu sync.Mutex
	var seen []recordedRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == handshakePath {
			writeJSON(w, fmt.Sprintf(`{"code":200,"data":{"privateCipher":%q}}`, goldenPrivateCipher))
			return
		}
		body, _ := readAll(r)
		mu.Lock()
		seen = append(seen, recordedRequest{Method: r.Method, Path: r.URL.Path, Header: r.Header.Clone(), Body: body})
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		writeSSE(t, w, "message_start", `{"type":"message_start","message":{"id":"msg_test","type":"message","role":"assistant","model":"GLM-5.4","content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":10,"cache_creation_input_tokens":3,"cache_read_input_tokens":2,"output_tokens":1}}}`)
		writeSSE(t, w, "content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":"Hel"}}`)
		writeSSE(t, w, "content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"lo"}}`)
		writeSSE(t, w, "content_block_stop", `{"type":"content_block_stop","index":0}`)
		writeSSE(t, w, "content_block_start", `{"type":"content_block_start","index":1,"content_block":{"type":"thinking","thinking":"Think"}}`)
		writeSSE(t, w, "content_block_delta", `{"type":"content_block_delta","index":1,"delta":{"type":"thinking_delta","thinking":"ing"}}`)
		writeSSE(t, w, "content_block_stop", `{"type":"content_block_stop","index":1}`)
		writeSSE(t, w, "content_block_start", `{"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"toolu_test","name":"weather","input":{}}}`)
		writeSSE(t, w, "content_block_delta", `{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"{\"city\":"}}`)
		writeSSE(t, w, "content_block_delta", `{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"\"Paris\"}"}}`)
		writeSSE(t, w, "content_block_stop", `{"type":"content_block_stop","index":2}`)
		writeSSE(t, w, "message_delta", `{"type":"message_delta","delta":{"stop_reason":"tool_use","stop_sequence":null},"usage":{"input_tokens":10,"cache_creation_input_tokens":3,"cache_read_input_tokens":2,"output_tokens":9}}`)
		writeSSE(t, w, "message_stop", `{"type":"message_stop"}`)
	}))
	defer server.Close()

	client, err := newZCodeLLM(llm.ProviderLLMRequest{
		Provider:        providerID,
		Model:           "GLM-5.4",
		BaseURL:         server.URL,
		APIPath:         zcodeInferencePath,
		MaxOutputTokens: 4096,
	})
	if err != nil {
		t.Fatalf("newZCodeLLM = %v, want no error", err)
	}

	var textDeltas, reasoningDeltas []string
	var usageInput, usageOutput int
	ctx := llm.WithAgentSessionID(context.Background(), "sess_test")
	ctx = llm.WithStreamSink(ctx, &llm.StreamSink{
		OnDelta:          func(text string) { textDeltas = append(textDeltas, text) },
		OnReasoningDelta: func(text string) { reasoningDeltas = append(reasoningDeltas, text) },
		OnUsage:          func(input, output int) { usageInput += input; usageOutput += output },
	})
	result, err := client.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if err != nil {
		t.Fatalf("Execute = %v, want no error", err)
	}
	if strings.Join(textDeltas, "") != "Hello" {
		t.Errorf("the text deltas = %v, want Hello", textDeltas)
	}
	if strings.Join(reasoningDeltas, "") != "Thinking" {
		t.Errorf("the reasoning deltas = %v, want Thinking", reasoningDeltas)
	}
	if usageInput == 0 || usageOutput == 0 {
		t.Errorf("the usage = %d in and %d out, want both", usageInput, usageOutput)
	}
	if result == nil {
		t.Fatal("the result is nil")
	}
	if result.Message == nil {
		t.Fatal("the result carries no message")
	}
	if len(result.Message.ToolCalls) != 1 || result.Message.ToolCalls[0].Function.Name != "weather" {
		t.Errorf("the tool calls = %v, want one weather call", result.Message.ToolCalls)
	}

	mu.Lock()
	requests := append([]recordedRequest(nil), seen...)
	mu.Unlock()
	if len(requests) != 1 {
		t.Fatalf("the server saw %d requests, want 1", len(requests))
	}
	header := requests[0].Header
	if header.Get(headerClientSig) == "" {
		t.Error("the request carried no signature")
	}
	if header.Get(headerClientPow) == "" {
		t.Error("the request carried no proof of work")
	}
	if header.Get(headerAPIKey) == "" {
		t.Error("the request carried no credential")
	}
	if header.Get(headerSessionID) != "test" {
		t.Errorf("the session id = %q, want test", header.Get(headerSessionID))
	}
	if header.Get(headerTraceID) == "" {
		t.Error("the request carried no trace id")
	}
	var body map[string]any
	if err := json.Unmarshal(requests[0].Body, &body); err != nil {
		t.Fatalf("the sent body is not JSON: %v", err)
	}
	thinking, _ := body["thinking"].(map[string]any)
	if thinking["type"] != "enabled" {
		t.Errorf("the body carries thinking %v, want enabled", body["thinking"])
	}
	outputConfig, _ := body["output_config"].(map[string]any)
	if outputConfig["effort"] != defaultModelEffort {
		t.Errorf("the body carries output_config %v, want the default effort", body["output_config"])
	}
}

// writeSSE writes one server-sent event.
func writeSSE(t *testing.T, w http.ResponseWriter, event, data string) {
	t.Helper()
	_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, data)
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
}

// readAll reads a request body whole.
func readAll(r *http.Request) ([]byte, error) {
	defer r.Body.Close()
	buffer := make([]byte, 0, 4096)
	chunk := make([]byte, 4096)
	for {
		n, err := r.Body.Read(chunk)
		buffer = append(buffer, chunk[:n]...)
		if err != nil {
			return buffer, nil
		}
	}
}

// readModelRow reads one model row back.
func readModelRow(t *testing.T, db *sql.DB, id string) (state.LLMModel, error) {
	t.Helper()
	row, err := (&state.LLMModelStore{DB: db}).Get(context.Background(), id)
	if err != nil {
		t.Fatalf("read the row: %v", err)
	}
	return row, nil
}
