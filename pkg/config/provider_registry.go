// The built-in provider registry: the one list every surface offers — the
// terminal's setup and /connect, the web model form, and the gateway's
// catalog response. Before it existed the same providers were spelled out in
// three places that disagreed (pkg/config's default-URL table, pkg/tui's
// providerGroups, the web form's own dropdown), so adding one meant editing
// each of them and remembering which surface offered which regional plan.
//
// The registry is data only: nothing here talks to a network, and no surface
// derives behaviour from a row beyond the fields it reads.
package config

import (
	"strings"
	"sync"
)

// CustomProvider is the provider id every user-defined model is stored under
// (owner 2026-11-07: the custom form asks for no provider; the model name is
// free text and may carry its own "vendor/" prefix). No built-in may use it.
const CustomProvider = "custom"

// Protocol paths: the full endpoint is base_url + one of these. A client
// appends its protocol's path to the base URL it is handed, so the path names
// the protocol rather than a URL anything is sent to — except for the custom
// protocol (URLVerbatim), which sends to base_url exactly as stored.
const (
	APIPathChatCompletions   = "/chat/completions"
	APIPathResponses         = "/responses"
	APIPathAnthropicMessages = "/v1/messages"
)

// ProviderEndpoint is one endpoint a provider serves. A provider with more
// than one endpoint offers them as separate choices (regional hosts, and
// subscription plans that live on their own host).
type ProviderEndpoint struct {
	Label, LabelZH string // "Global" / "国际站"; "" when the provider has one endpoint
	BaseURL        string
	APIPath        string // one of the protocol paths above
	// ChoiceLabel is the label the terminal's provider list shows for this
	// endpoint. "" derives it: the provider's API key label when the endpoint
	// has no Label, the Label itself otherwise. The field exists because two
	// providers' wording predates the registry and a list a user already knows
	// must not change.
	ChoiceLabel string
	// Hint is the line under that choice. "" derives the endpoint's host.
	Hint string
	// Category and Region lay out the terminal's multi-endpoint sub-page
	// (owner 2026-12-23 endpoint picker redesign): Category is the section
	// heading ("" draws no heading) and Region is the row's short label in its
	// own column ("" falls back to a cleaned Label). Other surfaces read
	// Label/BaseURL/APIPath only and ignore both fields.
	Category string
	Region   string
}

// BuiltinModel is capability data for a provider the model catalog does not
// carry (volcengine, byteplus): without it their context window, output limit
// and image support are unknown.
type BuiltinModel struct {
	ID                       string // the request model id, verbatim
	ContextWindow, MaxOutput int64
	Images                   bool
}

// BuiltinProvider is one built-in provider and the endpoints it serves.
type BuiltinProvider struct {
	ID             string // the catalog prefix: "deepseek", "meituan", …
	Label, LabelZH string // "DeepSeek" / "深度求索"
	// Hint is what the terminal's provider list says about the group. ""
	// means "API key"; the two sign-in providers say what they sign in to.
	Hint string
	// APIKeyLabel is what the key page asks for and what a choice without its
	// own label shows. "" means "<Label> API key".
	APIKeyLabel string
	// Endpoints, first = default.
	Endpoints []ProviderEndpoint
	// LoginBacked: the endpoint comes from a sign-in, not from the user.
	LoginBacked bool
	// Models is capability data for a provider the catalog has no row for.
	// Empty for every provider the catalog already knows.
	Models []BuiltinModel
}

// The endpoint values for the two sign-in providers are the client packages'
// own constants, copied here because pkg/config sits above them and may not
// import pkg/llm/openai or pkg/llm/opencode. provider_registry_test.go asserts
// the copies still equal the originals (openai.CodexBaseURL,
// opencode.ProviderBaseURL("opencode-go")).
const (
	chatGPTEndpointBaseURL = "https://chatgpt.com/backend-api/codex"
	openCodeGoEndpointURL  = "https://opencode.ai/inference/go"

	// The four MiniMax M plan rows are the client package's own inference
	// bases (pkg/llm/minimax.InferenceBase). Two grants reach the M plan —
	// the agent app's own backend and the CLI grant's Anthropic-compatible
	// open-platform surface — and each exists in both account systems, so
	// one row per (grant, region). provider_registry_test.go pins them to
	// the package.
	miniMaxCodeEndpointURL   = "https://agent.minimax.io/mavis/api/v1/llm"
	miniMaxCodeCNEndpointURL = "https://agent.minimax.cn/mavis/api/v1/llm"
	miniMaxPlanEndpointURL   = "https://api.minimax.io/anthropic"
	miniMaxPlanCNEndpointURL = "https://api.minimax.cn/anthropic"
)

// builtinProviders is the display order every surface shows. Adding a
// provider is adding a row here.
var builtinProviders = []BuiltinProvider{
	{
		ID: "chatgpt", Label: "ChatGPT", LabelZH: "ChatGPT",
		Hint: "OAuth subscription login", LoginBacked: true,
		Endpoints: []ProviderEndpoint{{
			BaseURL:     chatGPTEndpointBaseURL,
			ChoiceLabel: "Sign in with ChatGPT",
			Hint:        "Use Codex included with your ChatGPT plan",
		}},
	},
	{
		ID: "opencode-go", Label: "OpenCode", LabelZH: "OpenCode",
		Hint: "Go subscription", LoginBacked: true,
		Endpoints: []ProviderEndpoint{{
			BaseURL:     openCodeGoEndpointURL,
			ChoiceLabel: "Sign in with OpenCode (Go subscription)",
			Hint:        "Device-code login; use your Go/Go Plus quota",
		}},
	},
	{
		// MiniMax's M plan, reached two ways (owner 2026-12-07): the agent
		// app's own sign-in bills through the agent backend, and the CLI
		// grant is the route the vendor documents for third-party tools.
		ID: "minimax-mcode", Label: "MiniMax Code", LabelZH: "MiniMax Code",
		Hint: "M plan subscription", LoginBacked: true,
		Endpoints: []ProviderEndpoint{{
			BaseURL:     miniMaxCodeEndpointURL,
			ChoiceLabel: "Sign in with MiniMax Code (Global)",
			Hint:        "Device-code login; use your M plan quota",
		}},
	},
	{
		ID: "minimax-mcode-cn", Label: "MiniMax Code", LabelZH: "MiniMax Code",
		Hint: "M plan subscription", LoginBacked: true,
		Endpoints: []ProviderEndpoint{{
			BaseURL:     miniMaxCodeCNEndpointURL,
			ChoiceLabel: "Sign in with MiniMax Code (China)",
			Hint:        "Device-code login; use your M plan quota",
		}},
	},
	{
		ID: "minimax-mplan", Label: "MiniMax M Plan", LabelZH: "MiniMax M 计划",
		Hint: "M plan subscription", LoginBacked: true,
		Endpoints: []ProviderEndpoint{{
			BaseURL:     miniMaxPlanEndpointURL,
			ChoiceLabel: "Sign in with MiniMax M Plan (Global)",
			Hint:        "Device-code login; Anthropic-compatible M plan endpoint",
		}},
	},
	{
		ID: "minimax-mplan-cn", Label: "MiniMax M Plan", LabelZH: "MiniMax M 计划",
		Hint: "M plan subscription", LoginBacked: true,
		Endpoints: []ProviderEndpoint{{
			BaseURL:     miniMaxPlanCNEndpointURL,
			ChoiceLabel: "Sign in with MiniMax M Plan (China)",
			Hint:        "Device-code login; Anthropic-compatible M plan endpoint",
		}},
	},
	{
		ID: "openai", Label: "OpenAI", LabelZH: "OpenAI",
		Endpoints: []ProviderEndpoint{{
			BaseURL: "https://api.openai.com/v1",
			APIPath: APIPathChatCompletions,
			Hint:    "GPT models via OpenAI API",
		}},
	},
	{
		ID: "anthropic", Label: "Anthropic", LabelZH: "Anthropic",
		Endpoints: []ProviderEndpoint{{
			BaseURL: "https://api.anthropic.com",
			APIPath: APIPathAnthropicMessages,
			Hint:    "Claude models via Anthropic API",
		}},
	},
	{
		ID: "alibaba", Label: "Qwen Cloud", LabelZH: "通义千问",
		APIKeyLabel: "Qwen API key",
		Endpoints: []ProviderEndpoint{
			{Label: "Standard China", LabelZH: "标准版国内", BaseURL: "https://dashscope.aliyuncs.com/compatible-mode/v1", APIPath: APIPathChatCompletions, Category: "Standard", Region: "China"},
			{Label: "Standard Global", LabelZH: "标准版国际", BaseURL: "https://dashscope-intl.aliyuncs.com/compatible-mode/v1", APIPath: APIPathChatCompletions, Category: "Standard", Region: "Global"},
			{Label: "Coding Plan China", LabelZH: "编程套餐国内", BaseURL: "https://coding.dashscope.aliyuncs.com/v1", APIPath: APIPathChatCompletions, Category: "Coding Plan", Region: "China"},
			{Label: "Coding Plan Global", LabelZH: "编程套餐国际", BaseURL: "https://coding-intl.dashscope.aliyuncs.com/v1", APIPath: APIPathChatCompletions, Category: "Coding Plan", Region: "Global"},
			// The same two clouds again as Messages endpoints (owner
			// 2026-12-03): a plan's Anthropic-compatible twin is a separate
			// choice, because the request shape is what the endpoint decides.
			{Label: "Anthropic China", LabelZH: "Anthropic 兼容国内", BaseURL: "https://dashscope.aliyuncs.com/apps/anthropic", APIPath: APIPathAnthropicMessages, Category: "Standard", Region: "China"},
			{Label: "Anthropic Global", LabelZH: "Anthropic 兼容国际", BaseURL: "https://dashscope-intl.aliyuncs.com/apps/anthropic", APIPath: APIPathAnthropicMessages, Category: "Standard", Region: "Global"},
			{Label: "Coding Plan (Anthropic)", LabelZH: "编程套餐（Anthropic 兼容）", BaseURL: "https://coding.dashscope.aliyuncs.com/apps/anthropic", APIPath: APIPathAnthropicMessages, Category: "Coding Plan", Region: "China"},
			// Token Plan lives on its own host, keyed sk-sp-…; the workspace's
			// own domain ({WorkspaceId}.cn-beijing.maas.aliyuncs.com) is issued
			// per account and is reached through the custom form instead.
			{Label: "Token Plan", LabelZH: "Token Plan", BaseURL: "https://token-plan.cn-beijing.maas.aliyuncs.com/compatible-mode/v1", APIPath: APIPathChatCompletions, Category: "Token Plan", Region: "China"},
			{Label: "Token Plan (Anthropic)", LabelZH: "Token Plan（Anthropic 兼容）", BaseURL: "https://token-plan.cn-beijing.maas.aliyuncs.com/apps/anthropic", APIPath: APIPathAnthropicMessages, Category: "Token Plan", Region: "China"},
		},
	},
	{
		ID: "google", Label: "Google", LabelZH: "Google Gemini",
		Hint:        "Gemini API key",
		APIKeyLabel: "Google Gemini API key",
		Endpoints: []ProviderEndpoint{{
			BaseURL: "https://generativelanguage.googleapis.com/v1beta/openai",
			APIPath: APIPathChatCompletions,
			Hint:    "Gemini via OpenAI-compatible endpoint",
		}},
	},
	{
		ID: "deepseek", Label: "DeepSeek", LabelZH: "深度求索",
		Endpoints: []ProviderEndpoint{{
			BaseURL: "https://api.deepseek.com",
			APIPath: APIPathChatCompletions,
			Hint:    "DeepSeek chat/reasoner models",
		}},
	},
	{
		ID: "xai", Label: "xAI", LabelZH: "xAI",
		Endpoints: []ProviderEndpoint{{
			BaseURL: "https://api.x.ai/v1",
			APIPath: APIPathChatCompletions,
			Hint:    "Grok via OpenAI-compatible endpoint",
		}},
	},
	{
		ID: "mistral", Label: "Mistral AI", LabelZH: "Mistral AI",
		APIKeyLabel: "Mistral API key",
		Endpoints: []ProviderEndpoint{{
			BaseURL: "https://api.mistral.ai/v1",
			APIPath: APIPathChatCompletions,
			Hint:    "Mistral via OpenAI-compatible endpoint",
		}},
	},
	{
		ID: "moonshotai", Label: "Moonshot AI", LabelZH: "月之暗面 Kimi",
		Hint:        "Kimi API key",
		APIKeyLabel: "Moonshot API key",
		Endpoints: []ProviderEndpoint{{
			BaseURL: "https://api.moonshot.ai/v1",
			APIPath: APIPathChatCompletions,
			Hint:    "Moonshot/Kimi OpenAI-compatible endpoint",
			// The row a person picks names the model family, the key page
			// names the vendor: both are today's wording.
			ChoiceLabel: "Kimi API key",
			Category:    "Open Platform", Region: "Global",
		}, {
			// The open platform's own domestic host (kimi.com/code/docs:
			// 「Platform Comparison › Kimi 开放平台 › 国内」).
			Label: "China", LabelZH: "国内",
			BaseURL:  "https://api.moonshot.cn/v1",
			APIPath:  APIPathChatCompletions,
			Category: "Open Platform", Region: "China",
		}, {
			// Kimi Code is the membership plan, on hosts of its own, in both
			// protocols (owner 2026-12-03: coding plans are registered too).
			Label: "Kimi Code China", LabelZH: "Kimi Code 国内",
			BaseURL:  "https://api.kimi.com/coding/v1",
			APIPath:  APIPathChatCompletions,
			Category: "Kimi Code", Region: "China",
		}, {
			Label: "Kimi Code China (Anthropic)", LabelZH: "Kimi Code 国内（Anthropic 兼容）",
			BaseURL:  "https://api.kimi.com/coding",
			APIPath:  APIPathAnthropicMessages,
			Category: "Kimi Code", Region: "China",
		}, {
			Label: "Kimi Code Global", LabelZH: "Kimi Code 国际",
			BaseURL:  "https://api.kimi.ai/coding/v1",
			APIPath:  APIPathChatCompletions,
			Category: "Kimi Code", Region: "Global",
		}, {
			Label: "Kimi Code Global (Anthropic)", LabelZH: "Kimi Code 国际（Anthropic 兼容）",
			BaseURL:  "https://api.kimi.ai/coding",
			APIPath:  APIPathAnthropicMessages,
			Category: "Kimi Code", Region: "Global",
		}},
	},
	{
		// Z.AI's own pay-as-you-go endpoint keeps its place as the default
		// one; the Coding Plan endpoints below it are the subscription
		// plans' dedicated hosts (owner 2026-11-07). The plan's Anthropic
		// endpoints speak Messages natively, so they are listed with that
		// protocol rather than as chat-compatible ones.
		ID: "zhipuai", Label: "Z.AI", LabelZH: "智谱",
		Endpoints: []ProviderEndpoint{
			{BaseURL: "https://api.z.ai/api/paas/v4", APIPath: APIPathChatCompletions, Hint: "GLM via OpenAI-compatible endpoint", Category: "Standard", Region: "Global"},
			{Label: "Coding Plan Global", LabelZH: "Coding Plan国际", BaseURL: "https://api.z.ai/api/anthropic", APIPath: APIPathAnthropicMessages, Category: "Coding Plan", Region: "Global"},
			{Label: "Coding Plan Global (OpenAI Chat Completions)", LabelZH: "Coding Plan国际（OpenAI Chat Completions）", BaseURL: "https://api.z.ai/api/coding/paas/v4", APIPath: APIPathChatCompletions, Category: "Coding Plan", Region: "Global"},
			{Label: "Coding Plan China", LabelZH: "Coding Plan国内", BaseURL: "https://open.bigmodel.cn/api/anthropic", APIPath: APIPathAnthropicMessages, Category: "Coding Plan", Region: "China"},
			{Label: "Coding Plan China (OpenAI Chat Completions)", LabelZH: "Coding Plan国内（OpenAI Chat Completions）", BaseURL: "https://open.bigmodel.cn/api/coding/paas/v4", APIPath: APIPathChatCompletions, Category: "Coding Plan", Region: "China"},
			{Label: "Standard China", LabelZH: "标准国内", BaseURL: "https://open.bigmodel.cn/api/paas/v4", APIPath: APIPathChatCompletions, Category: "Standard", Region: "China"},
		},
	},
	{
		ID: "minimax", Label: "MiniMax", LabelZH: "MiniMax",
		Endpoints: []ProviderEndpoint{
			{Label: "Global", LabelZH: "国际站", BaseURL: "https://api.minimax.io/anthropic", APIPath: APIPathAnthropicMessages, ChoiceLabel: "MiniMax API key (Global)", Region: "Global"},
			// The domestic pay-as-you-go host and the M Plan subscription share
			// api.minimax.cn (the keys differ: sk-… and sk-cp-…), so it is one
			// pair of endpoints rather than a row per plan (owner 2026-12-03).
			// api.minimaxi.com is the host the docs replaced; it gains no row
			// (platform.minimax.cn/docs/m-plan/other-tools, owner 2026-12-04).
			{Label: "CN", LabelZH: "国内", BaseURL: "https://api.minimax.cn/anthropic", APIPath: APIPathAnthropicMessages, ChoiceLabel: "MiniMax API key (CN)", Region: "China"},
			{Label: "CN (OpenAI Chat Completions)", LabelZH: "国内（OpenAI Chat Completions）", BaseURL: "https://api.minimax.cn/v1", APIPath: APIPathChatCompletions, Region: "China"},
			{Label: "Global (OpenAI Chat Completions)", LabelZH: "国际站（OpenAI Chat Completions）", BaseURL: "https://api.minimax.io/v1", APIPath: APIPathChatCompletions, Region: "Global"},
		},
	},
	{
		// Meituan LongCat: the catalog already carries meituan/longcat-2.0 and
		// longcat-2.5-preview, so no Models data is needed here.
		ID: "meituan", Label: "Meituan LongCat", LabelZH: "美团 LongCat",
		Endpoints: []ProviderEndpoint{
			{Label: "OpenAI Chat Completions", LabelZH: "OpenAI Chat Completions", BaseURL: "https://api.longcat.chat/openai/v1", APIPath: APIPathChatCompletions, Region: "Default"},
			{Label: "Anthropic compatible", LabelZH: "Anthropic 兼容", BaseURL: "https://api.longcat.chat/anthropic", APIPath: APIPathAnthropicMessages, Region: "Default"},
		},
	},
	{
		// Tencent Cloud TokenHub. The international host is documented only by
		// third parties as of 2026-11-07: it is offered as a hand-entered
		// endpoint, and the manual acceptance list verifies it with a real key.
		ID: "tencent", Label: "Tencent Cloud TokenHub", LabelZH: "腾讯云 TokenHub",
		Endpoints: []ProviderEndpoint{
			{Label: "China", LabelZH: "国内", BaseURL: "https://tokenhub.tencentmaas.com/v1", APIPath: APIPathChatCompletions, Category: "Standard", Region: "China"},
			{Label: "Global", LabelZH: "国际站", BaseURL: "https://tokenhub-intl.tencentmaas.com/v1", APIPath: APIPathChatCompletions, Category: "Standard", Region: "Global"},
			// Token Plan is the subscription plan, on its own hosts and keyed
			// sk-tp-… (cloud.tencent.com/document/product/1823/130119).
			{Label: "Token Plan", LabelZH: "Token Plan", BaseURL: "https://tokenhub.tencentmaas.com/plan/v3", APIPath: APIPathChatCompletions, Category: "Token Plan", Region: "China"},
			{Label: "Token Plan (Anthropic)", LabelZH: "Token Plan（Anthropic 兼容）", BaseURL: "https://tokenhub.tencentmaas.com/plan/anthropic", APIPath: APIPathAnthropicMessages, Category: "Token Plan", Region: "China"},
		},
	},
	{
		// Baidu Qianfan: one host serves both the pay-as-you-go API and the
		// Token Plan, and the key is what says which (cloud.baidu.com/doc/
		// qianfan-api). The catalog has no qianfan rows — the shipped data
		// lives under baidu/… — so a row's 「数据服务商」 can name baidu for
		// capability data, and the model list comes from this host live.
		ID: "qianfan", Label: "Qianfan", LabelZH: "百度千帆",
		APIKeyLabel: "Qianfan API key",
		Endpoints: []ProviderEndpoint{{
			Label:   "Pay-as-you-go",
			LabelZH: "按量付费",
			BaseURL: "https://qianfan.baidubce.com/v2",
			APIPath: APIPathChatCompletions,
		}},
	},
	{
		// StepFun: the pay-as-you-go API on api.stepfun.com/v1, and Step Plan
		// (its Token Plan) on step_plan/, in both protocols
		// (platform.stepfun.com/docs/zh/step-plan/overview). The historical
		// Coding Plan is no longer sold, so it is not offered.
		ID: "stepfun", Label: "StepFun", LabelZH: "阶跃星辰",
		APIKeyLabel: "Step API key",
		Endpoints: []ProviderEndpoint{
			{Label: "Pay-as-you-go", LabelZH: "按量付费", BaseURL: "https://api.stepfun.com/v1", APIPath: APIPathChatCompletions, Category: "Pay as you go", Region: "China"},
			{Label: "Step Plan", LabelZH: "Step Plan", BaseURL: "https://api.stepfun.com/step_plan/v1", APIPath: APIPathChatCompletions, Category: "Step Plan", Region: "China"},
			{Label: "Step Plan (Anthropic)", LabelZH: "Step Plan（Anthropic 兼容）", BaseURL: "https://api.stepfun.com/step_plan", APIPath: APIPathAnthropicMessages, Category: "Step Plan", Region: "China"},
		},
	},
	{
		// Volcengine Ark: the plans' data planes speak Anthropic Messages and
		// have OpenAI-compatible twins under /v3 (owner 2026-11-07: Anthropic
		// is the default protocol). The catalog has no volcengine rows, so the
		// plan model table is capability data here.
		ID: "volcengine", Label: "Volcengine Ark", LabelZH: "火山方舟",
		Endpoints: []ProviderEndpoint{
			{Label: "Coding Plan", LabelZH: "Coding Plan", BaseURL: "https://ark.cn-beijing.volces.com/api/coding", APIPath: APIPathAnthropicMessages, Category: "Coding Plan", Region: "China"},
			{Label: "Agent Plan", LabelZH: "Agent Plan", BaseURL: "https://ark.cn-beijing.volces.com/api/plan", APIPath: APIPathAnthropicMessages, Category: "Agent Plan", Region: "China"},
			{Label: "Coding Plan OpenAI", LabelZH: "Coding Plan OpenAI Chat Completions", BaseURL: "https://ark.cn-beijing.volces.com/api/coding/v3", APIPath: APIPathChatCompletions, Category: "Coding Plan", Region: "China"},
			{Label: "Agent Plan OpenAI", LabelZH: "Agent Plan OpenAI Chat Completions", BaseURL: "https://ark.cn-beijing.volces.com/api/plan/v3", APIPath: APIPathChatCompletions, Category: "Agent Plan", Region: "China"},
			{Label: "Pay as you go", LabelZH: "按量付费", BaseURL: "https://ark.cn-beijing.volces.com/api/v3", APIPath: APIPathChatCompletions, Category: "Pay as you go", Region: "China"},
		},
		Models: []BuiltinModel{
			{ID: "doubao-seed-evolving", ContextWindow: 1024000, MaxOutput: 256000, Images: true},
			{ID: "doubao-seed-2.1-pro", ContextWindow: 256000, MaxOutput: 256000, Images: true},
			{ID: "doubao-seed-2.1-turbo", ContextWindow: 256000, MaxOutput: 256000, Images: true},
			{ID: "doubao-seed-2.0-lite", ContextWindow: 256000, MaxOutput: 128000, Images: true},
			{ID: "doubao-seed-2.0-mini", ContextWindow: 256000, MaxOutput: 128000, Images: true},
			{ID: "glm-5.3", ContextWindow: 1024000, MaxOutput: 128000},
			{ID: "kimi-k3", ContextWindow: 1024000, MaxOutput: 128000, Images: true},
			{ID: "deepseek-v4-pro", ContextWindow: 1024000, MaxOutput: 384000},
			{ID: "deepseek-v4-flash", ContextWindow: 1024000, MaxOutput: 384000},
			{ID: "minimax-m3", ContextWindow: 1024000, MaxOutput: 128000, Images: true},
		},
	},
	{
		// BytePlus ModelArk (the overseas Ark): only the Coding Plan host is
		// offered, and only its two plan models are known here.
		ID: "byteplus", Label: "BytePlus ModelArk", LabelZH: "BytePlus（海外）",
		Endpoints: []ProviderEndpoint{{
			Label: "Coding Plan", LabelZH: "Coding Plan",
			BaseURL: "https://ark.ap-southeast.bytepluses.com/api/coding",
			APIPath: APIPathAnthropicMessages,
		}},
		Models: []BuiltinModel{
			{ID: "doubao-seed-2.1-turbo", ContextWindow: 256000, MaxOutput: 65536, Images: true},
			{ID: "doubao-seed-2.1-pro", ContextWindow: 256000, MaxOutput: 65536, Images: true},
		},
	},
}

// pluginProviders holds the rows local subscription plugins install at init
// (scripts/gen-subscription-plugins.sh bridges them in; they are never part of
// this repository). A plugin row behaves exactly like a built-in one: every
// surface that lists providers picks it up through the two functions below.
var (
	pluginProvidersMu sync.RWMutex
	pluginProviders   []BuiltinProvider
)

// RegisterProviderPlugin registers a provider supplied by a local subscription
// plugin. Re-registering the same ID replaces the entry in place.
func RegisterProviderPlugin(p BuiltinProvider) {
	p.ID = strings.ToLower(strings.TrimSpace(p.ID))
	if p.ID == "" || p.ID == CustomProvider {
		return
	}
	cloned := p
	cloned.Endpoints = append([]ProviderEndpoint(nil), p.Endpoints...)
	cloned.Models = append([]BuiltinModel(nil), p.Models...)
	pluginProvidersMu.Lock()
	defer pluginProvidersMu.Unlock()
	for i, existing := range pluginProviders {
		if existing.ID == cloned.ID {
			pluginProviders[i] = cloned
			return
		}
	}
	pluginProviders = append(pluginProviders, cloned)
}

// ResetProviderPluginsForTest clears registered provider plugins in tests.
func ResetProviderPluginsForTest() {
	pluginProvidersMu.Lock()
	pluginProviders = nil
	pluginProvidersMu.Unlock()
}

// BuiltinProviders returns a copy of the registry, in display order: the
// built-ins first, then whatever local subscription plugins registered.
func BuiltinProviders() []BuiltinProvider {
	pluginProvidersMu.RLock()
	defer pluginProvidersMu.RUnlock()
	out := make([]BuiltinProvider, 0, len(builtinProviders)+len(pluginProviders))
	for _, p := range builtinProviders {
		out = append(out, p)
	}
	for _, p := range pluginProviders {
		out = append(out, p)
	}
	for i := range out {
		out[i].Endpoints = append([]ProviderEndpoint(nil), out[i].Endpoints...)
		out[i].Models = append([]BuiltinModel(nil), out[i].Models...)
	}
	return out
}

// BuiltinProviderByID returns the registry row for a provider id, matching
// case-insensitively and ignoring surrounding space.
func BuiltinProviderByID(id string) (BuiltinProvider, bool) {
	want := strings.ToLower(strings.TrimSpace(id))
	if want == "" {
		return BuiltinProvider{}, false
	}
	pluginProvidersMu.RLock()
	defer pluginProvidersMu.RUnlock()
	for _, p := range builtinProviders {
		if p.ID != want {
			continue
		}
		p.Endpoints = append([]ProviderEndpoint(nil), p.Endpoints...)
		p.Models = append([]BuiltinModel(nil), p.Models...)
		return p, true
	}
	for _, p := range pluginProviders {
		if p.ID != want {
			continue
		}
		p.Endpoints = append([]ProviderEndpoint(nil), p.Endpoints...)
		p.Models = append([]BuiltinModel(nil), p.Models...)
		return p, true
	}
	return BuiltinProvider{}, false
}

// DefaultBaseURL is the endpoint a provider uses when its configuration names
// none: its first endpoint. "" for one this registry does not know or one
// whose endpoint comes from a sign-in.
func (p BuiltinProvider) DefaultBaseURL() string {
	if p.LoginBacked || len(p.Endpoints) == 0 {
		return ""
	}
	return p.Endpoints[0].BaseURL
}
