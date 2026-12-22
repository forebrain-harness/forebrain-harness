package config

import (
	"strings"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm/minimax"
)

// TestBuiltinProviderRegistryShape pins the invariants every surface relies
// on: one row per provider id, ids that can be used as a catalog prefix, and
// endpoints a client can append its protocol path to.
func TestBuiltinProviderRegistryShape(t *testing.T) {
	providers := BuiltinProviders()
	if len(providers) == 0 {
		t.Fatal("the registry is empty")
	}
	seen := make(map[string]bool, len(providers))
	protocols := map[string]bool{
		APIPathChatCompletions:   true,
		APIPathResponses:         true,
		APIPathAnthropicMessages: true,
	}
	for _, p := range providers {
		if p.ID == "" {
			t.Fatalf("provider %+v has no id", p)
		}
		if p.ID != strings.ToLower(strings.TrimSpace(p.ID)) {
			t.Fatalf("provider id %q is not lowercase and trimmed", p.ID)
		}
		if p.ID == CustomProvider {
			t.Fatalf("%q is the reserved custom-model provider id", p.ID)
		}
		if seen[p.ID] {
			t.Fatalf("provider id %q appears twice", p.ID)
		}
		seen[p.ID] = true
		if strings.TrimSpace(p.Label) == "" || strings.TrimSpace(p.LabelZH) == "" {
			t.Fatalf("provider %q misses a label", p.ID)
		}
		if len(p.Endpoints) == 0 {
			t.Fatalf("provider %q has no endpoint", p.ID)
		}
		if p.LoginBacked && len(p.Endpoints) != 1 {
			t.Fatalf("sign-in provider %q must name one endpoint, has %d", p.ID, len(p.Endpoints))
		}
		for i, e := range p.Endpoints {
			if !strings.HasPrefix(e.BaseURL, "https://") {
				t.Fatalf("%s endpoint %d: %q is not https", p.ID, i, e.BaseURL)
			}
			if strings.HasSuffix(e.BaseURL, "/") {
				t.Fatalf("%s endpoint %d: %q keeps a trailing slash", p.ID, i, e.BaseURL)
			}
			if p.LoginBacked {
				if e.APIPath != "" {
					t.Fatalf("%s endpoint %d: a sign-in endpoint takes no api path, has %q", p.ID, i, e.APIPath)
				}
				continue
			}
			if !protocols[e.APIPath] {
				t.Fatalf("%s endpoint %d: %q is not one of the three protocol paths", p.ID, i, e.APIPath)
			}
		}
		for i, m := range p.Models {
			if strings.TrimSpace(m.ID) == "" || m.ContextWindow <= 0 || m.MaxOutput <= 0 {
				t.Fatalf("%s model %d is incomplete: %+v", p.ID, i, m)
			}
		}
	}
	// A provider the registry offers must be findable by its own id, in any
	// case, and an id nobody registered must stay unknown.
	for _, p := range providers {
		got, ok := BuiltinProviderByID("  " + strings.ToUpper(p.ID) + " ")
		if !ok || got.ID != p.ID {
			t.Fatalf("BuiltinProviderByID(%q) = %+v, %v", p.ID, got, ok)
		}
	}
	if _, ok := BuiltinProviderByID(""); ok {
		t.Fatal("the empty id resolved to a provider")
	}
	if _, ok := BuiltinProviderByID("not-a-provider"); ok {
		t.Fatal("an unregistered id resolved to a provider")
	}
}

// TestBuiltinProviderNewProviderEndpoints pins the rows owner added on
// 2026-11-07 verbatim: an endpoint is a public contract (a request goes to
// exactly this host and path), so a typo here is a broken provider.
func TestBuiltinProviderNewProviderEndpoints(t *testing.T) {
	cases := map[string][]ProviderEndpoint{
		"meituan": {
			{Label: "OpenAI Chat Completions", LabelZH: "OpenAI Chat Completions", BaseURL: "https://api.longcat.chat/openai/v1", APIPath: APIPathChatCompletions, Region: "Default"},
			{Label: "Anthropic compatible", LabelZH: "Anthropic 兼容", BaseURL: "https://api.longcat.chat/anthropic", APIPath: APIPathAnthropicMessages, Region: "Default"},
		},
		"tencent": {
			{Label: "China", LabelZH: "国内", BaseURL: "https://tokenhub.tencentmaas.com/v1", APIPath: APIPathChatCompletions, Category: "Standard", Region: "China"},
			{Label: "Global", LabelZH: "国际站", BaseURL: "https://tokenhub-intl.tencentmaas.com/v1", APIPath: APIPathChatCompletions, Category: "Standard", Region: "Global"},
			// The Token Plan hosts plan 434 added, in the registry's order.
			{Label: "Token Plan", LabelZH: "Token Plan", BaseURL: "https://tokenhub.tencentmaas.com/plan/v3", APIPath: APIPathChatCompletions, Category: "Token Plan", Region: "China"},
			{Label: "Token Plan (Anthropic)", LabelZH: "Token Plan（Anthropic 兼容）", BaseURL: "https://tokenhub.tencentmaas.com/plan/anthropic", APIPath: APIPathAnthropicMessages, Category: "Token Plan", Region: "China"},
		},
	}
	for id, want := range cases {
		got, ok := BuiltinProviderByID(id)
		if !ok {
			t.Fatalf("provider %q is missing from the registry", id)
		}
		if len(got.Endpoints) != len(want) {
			t.Fatalf("%s has %d endpoints, want %d", id, len(got.Endpoints), len(want))
		}
		for i := range want {
			if got.Endpoints[i] != want[i] {
				t.Fatalf("%s endpoint %d = %+v, want %+v", id, i, got.Endpoints[i], want[i])
			}
		}
	}
	// The plan's own acceptance grep: the two Z.AI Coding Plan hosts carry
	// /api/coding/paas/v4, one per cloud.
	zhipuai, ok := BuiltinProviderByID("zhipuai")
	if !ok {
		t.Fatal("zhipuai is missing from the registry")
	}
	coding := 0
	for _, e := range zhipuai.Endpoints {
		if strings.Contains(e.BaseURL, "api/coding/paas/v4") {
			coding++
		}
	}
	if coding < 2 {
		t.Fatalf("zhipuai Coding Plan endpoints = %d, want 2", coding)
	}
}

// TestBuiltinProvidersAreUsableWithoutCatalogRows checks the two ways a
// registry provider can be resolved to a model: the catalog knows the provider
// prefix, or the registry carries the plan's model table itself (volcengine,
// byteplus). A provider in neither state would offer models whose context
// window, output limit and image support are all unknown.
//
// capabilityFromTheProviderList (2026-12-03) is the third way plan 434 added:
// a provider whose own API is asked which models a key may use, so the window
// and output limit are answered per model by the live list instead of by this
// build's data. Qianfan has no catalog rows (the shipped data is under baidu/…)
// and no registry model table, and its id is what owner kept; a row's 「数据服务商」
// can still name baidu to read Qianfan's capability data from the catalog.
func TestBuiltinProvidersAreUsableWithoutCatalogRows(t *testing.T) {
	data, err := llm.RepoModelsJSONForTest()
	if err != nil {
		t.Fatal(err)
	}
	cat, err := llm.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	llm.SetGlobalCatalogForTest(cat)
	defer llm.SetGlobalCatalogForTest(nil)

	capabilityFromTheProviderList := map[string]bool{"qianfan": true}
	for _, p := range BuiltinProviders() {
		if p.LoginBacked {
			// chatgpt's models come from the account; opencode-go's catalog
			// rows exist for reference only.
			continue
		}
		if cat.HasProvider(p.ID) || len(p.Models) > 0 || capabilityFromTheProviderList[p.ID] {
			continue
		}
		t.Fatalf("provider %q has neither catalog rows nor a registry model table", p.ID)
	}
}

// A provider a local subscription plugin registers behaves like a built-in in
// every lookup, and a login-backed one answers CredentialsBackedProvider — the
// question the model write path and the web form ask before allowing an empty
// key and keeping the login's own endpoint.
func TestRegisterProviderPluginMarksLoginBackedAndCredentialsBacked(t *testing.T) {
	ResetProviderPluginsForTest()
	t.Cleanup(ResetProviderPluginsForTest)

	register := func() {
		RegisterProviderPlugin(BuiltinProvider{
			ID: " PlugIn ", Label: "Plug In", LabelZH: "Plug In",
			Hint: "Subscription login", LoginBacked: true,
			Endpoints: []ProviderEndpoint{{BaseURL: "https://plugin.example.test"}},
		})
	}
	register()
	// Re-registering replaces in place instead of appending a second row.
	register()
	// The reserved custom-model provider id is never installable.
	RegisterProviderPlugin(BuiltinProvider{ID: CustomProvider, Label: "never", LabelZH: "never",
		Endpoints: []ProviderEndpoint{{BaseURL: "https://never.example.test"}}})

	providers := BuiltinProviders()
	ids := make([]string, 0, len(providers))
	for _, p := range providers {
		ids = append(ids, p.ID)
	}
	if got, want := ids[len(ids)-1], "plugin"; got != want {
		t.Fatalf("plugin row appended last, got %v", ids)
	}
	seen := map[string]int{}
	for _, id := range ids {
		seen[id]++
	}
	if seen["plugin"] != 1 || seen[CustomProvider] != 0 {
		t.Fatalf("registry ids %v: plugin must appear once and custom never", ids)
	}

	row, ok := BuiltinProviderByID("PLUGIN")
	if !ok || row.ID != "plugin" || !row.LoginBacked || row.DefaultBaseURL() != "" {
		t.Fatalf("BuiltinProviderByID = %+v ok=%t", row, ok)
	}
	if !CredentialsBackedProvider(" Plugin ") {
		t.Fatal("a login-backed plugin provider is credentials-backed")
	}
	if CredentialsBackedProvider("zhipuai") {
		t.Fatal("a provider no plugin registered stays key-backed")
	}
	// The login-backed row keeps an empty api_path instead of being handed the
	// default Chat Completions protocol.
	_, _, _, apiPath := NormalizeLLMModelIdentity("plugin", "m", "https://plugin.example.test/", "")
	if apiPath != "" {
		t.Fatalf("login-backed plugin row keeps no api path, got %q", apiPath)
	}
}

// TestProviderRegistryTokenPlanEndpoints pins plan 434's additions: every
// domestic vendor whose official documentation states a Coding Plan / Token
// Plan host (and, where offered, its Anthropic-compatible twin), plus the two
// vendors the registry did not carry at all. A row here is an address a request
// goes to, so each expectation is verbatim and each pair of protocols is asked
// for separately.
func TestProviderRegistryTokenPlanEndpoints(t *testing.T) {
	// endpointsOf answers one provider's rows, failing when the provider is
	// missing.
	endpointsOf := func(id string) []ProviderEndpoint {
		t.Helper()
		p, ok := BuiltinProviderByID(id)
		if !ok {
			t.Fatalf("provider %q is missing from the registry", id)
		}
		return p.Endpoints
	}
	// has asks whether this exact address is served with this exact protocol:
	// one address may carry both, and then it is two rows.
	has := func(id, baseURL, apiPath string) bool {
		t.Helper()
		for _, e := range endpointsOf(id) {
			if e.BaseURL == baseURL && e.APIPath == apiPath {
				return true
			}
		}
		return false
	}
	assertHas := func(id string, want ...[2]string) {
		t.Helper()
		for _, pair := range want {
			if !has(id, pair[0], pair[1]) {
				t.Fatalf("%s does not serve %s with %s: %+v", id, pair[0], pair[1], endpointsOf(id))
			}
		}
	}

	// ① Alibaba BaiLian: the Anthropic-compatible twin of the domestic host and
	// Token Plan in both protocols.
	assertHas("alibaba",
		[2]string{"https://dashscope.aliyuncs.com/apps/anthropic", APIPathAnthropicMessages},
		[2]string{"https://token-plan.cn-beijing.maas.aliyuncs.com/compatible-mode/v1", APIPathChatCompletions},
		[2]string{"https://token-plan.cn-beijing.maas.aliyuncs.com/apps/anthropic", APIPathAnthropicMessages},
	)
	// ② Moonshot: the open platform's domestic host and Kimi Code's own.
	assertHas("moonshotai",
		[2]string{"https://api.moonshot.cn/v1", APIPathChatCompletions},
		[2]string{"https://api.kimi.com/coding/v1", APIPathChatCompletions},
		[2]string{"https://api.kimi.com/coding", APIPathAnthropicMessages},
	)
	// ③ MiniMax: the domestic host serves pay-as-you-go and M Plan alike, and
	// both protocols live on it. The old api.minimaxi.com domain gains no row
	// (the docs replaced it with api.minimax.cn: platform.minimax.cn/docs/
	// m-plan/other-tools).
	assertHas("minimax",
		[2]string{"https://api.minimax.cn/v1", APIPathChatCompletions},
		[2]string{"https://api.minimax.cn/anthropic", APIPathAnthropicMessages},
		[2]string{"https://api.minimax.io/v1", APIPathChatCompletions},
		[2]string{"https://api.minimax.io/anthropic", APIPathAnthropicMessages},
	)
	for _, e := range endpointsOf("minimax") {
		if strings.Contains(e.BaseURL, "api.minimaxi.com") {
			t.Fatalf("api.minimaxi.com is undocumented and must not be registered: %+v", e)
		}
	}
	// ④ Tencent TokenHub: the plan's own hosts.
	assertHas("tencent",
		[2]string{"https://tokenhub.tencentmaas.com/plan/v3", APIPathChatCompletions},
		[2]string{"https://tokenhub.tencentmaas.com/plan/anthropic", APIPathAnthropicMessages},
	)
	// ⑤ Volcengine Ark: both OpenAI-compatible data planes.
	assertHas("volcengine",
		[2]string{"https://ark.cn-beijing.volces.com/api/coding/v3", APIPathChatCompletions},
		[2]string{"https://ark.cn-beijing.volces.com/api/v3", APIPathChatCompletions},
	)
	// ⑥ Baidu Qianfan, ⑦ StepFun: the two providers this plan added.
	qianfan, ok := BuiltinProviderByID("qianfan")
	if !ok {
		t.Fatal("qianfan is missing from the registry")
	}
	if len(qianfan.Endpoints) != 1 {
		t.Fatalf("qianfan endpoints = %d, want 1: %+v", len(qianfan.Endpoints), qianfan.Endpoints)
	}
	if got := qianfan.DefaultBaseURL(); got != "https://qianfan.baidubce.com/v2" {
		t.Fatalf("qianfan default base URL = %q", got)
	}
	stepfun, ok := BuiltinProviderByID("stepfun")
	if !ok {
		t.Fatal("stepfun is missing from the registry")
	}
	if len(stepfun.Endpoints) != 3 {
		t.Fatalf("stepfun endpoints = %d, want 3: %+v", len(stepfun.Endpoints), stepfun.Endpoints)
	}
	if got := stepfun.DefaultBaseURL(); got != "https://api.stepfun.com/v1" {
		t.Fatalf("stepfun default base URL = %q", got)
	}
	// ⑧ Z.AI keeps its two Coding Plan hosts (the budget plan's Anthropic
	// address is not documented, so nothing is added).
	coding := 0
	for _, e := range endpointsOf("zhipuai") {
		if strings.Contains(e.BaseURL, "api/coding/paas/v4") {
			coding++
		}
	}
	if coding != 2 {
		t.Fatalf("zhipuai Coding Plan endpoints = %d, want 2", coding)
	}
	// ⑨ One address with one protocol is one row across the whole registry:
	// a duplicate would offer the same endpoint twice and let two rows answer
	// to one identity.
	seen := map[string]string{}
	for _, p := range BuiltinProviders() {
		for _, e := range p.Endpoints {
			key := e.BaseURL + "\x00" + e.APIPath
			if owner, ok := seen[key]; ok {
				t.Fatalf("%s serves %s %s twice: also %s", p.ID, e.BaseURL, e.APIPath, owner)
			}
			seen[key] = p.ID
		}
	}
}

// The four MiniMax M plan rows are the client package's own inference bases:
// the registry copies them because it must not import the provider package, and
// this pins the copies to the originals (the same rule the ChatGPT and OpenCode
// rows follow).
func TestMiniMaxPlanEndpointsMatchTheProviderPackage(t *testing.T) {
	for _, tc := range []struct {
		provider string
		baseURL  string
	}{
		{"minimax-mcode", miniMaxCodeEndpointURL},
		{"minimax-mcode-cn", miniMaxCodeCNEndpointURL},
		{"minimax-mplan", miniMaxPlanEndpointURL},
		{"minimax-mplan-cn", miniMaxPlanCNEndpointURL},
	} {
		provider, ok := BuiltinProviderByID(tc.provider)
		if !ok {
			t.Fatalf("%q is not a built-in provider", tc.provider)
		}
		if !provider.LoginBacked {
			t.Fatalf("%q must be login-backed: its row carries no key", tc.provider)
		}
		if len(provider.Endpoints) != 1 || provider.Endpoints[0].BaseURL != tc.baseURL {
			t.Fatalf("%q endpoints = %+v, want the single base url %q", tc.provider, provider.Endpoints, tc.baseURL)
		}
		identity, region, ok := minimax.ParseProvider(tc.provider)
		if !ok {
			t.Fatalf("%q does not parse in pkg/llm/minimax", tc.provider)
		}
		if want := minimax.InferenceBase(identity, region); tc.baseURL != want {
			t.Fatalf("%q copied base url = %q, want %q", tc.provider, tc.baseURL, want)
		}
		// A sign-in endpoint takes no api path: the login decides the protocol,
		// and both MiniMax grants speak Messages through the client pkg/run
		// builds for them.
		for _, endpoint := range provider.Endpoints {
			if endpoint.APIPath != "" {
				t.Fatalf("%q endpoint %q states a path (%q); the login owns it", tc.provider, endpoint.Label, endpoint.APIPath)
			}
		}
	}
	if !CredentialsBackedProvider("minimax-mcode") || !CredentialsBackedProvider("minimax-mplan-cn") {
		t.Fatal("a MiniMax M plan row is authenticated by its login, not by a key")
	}
}
