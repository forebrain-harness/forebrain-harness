// startplan_global.go is the Start Plan on the Z.ai (Global) account: the one
// ZCode's own login screen reaches through "Switch to Global" and "Login with
// Browser", where the person signs in to chat.z.ai with their email.
//
// It is a second subscription inside this plugin, not a second implementation:
// the sign-in is the same polling OAuth as the BigModel one started for another
// provider, and the plan's balance, models, snapshot and transport are the ones
// startplan.go already has. What is its own is the account family — the vendor
// rule that lists its models and the record its session token is kept in.
package zcode

import (
	"github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/subscription"
)

// The Global Start Plan's own facts.
const (
	// startPlanGlobalProviderID is the provider id a surface persists.
	startPlanGlobalProviderID = "zcode-start-plan-global"
	// startPlanGlobalLabel is the plan's display name; the Chinese one is the
	// same words, the way ZCode's own Chinese login screen says "Switch to
	// Global".
	startPlanGlobalLabel = "ZCode Start Plan Global"
	// startPlanGlobalRule is the provider rule the vendor publishes the
	// Global plan under.
	startPlanGlobalRule = "account:zai-start-plan"
	// startPlanGlobalHint is the sign-in entry's wording.
	startPlanGlobalHint = "Sign in with Z.ai"
)

// startPlanGlobal is the Global family's Start Plan.
var startPlanGlobal = &startPlanFamily{
	providerID: startPlanGlobalProviderID,
	label:      startPlanGlobalLabel, labelZH: startPlanGlobalLabel,
	account: zaiAccount,
	ruleID:  startPlanGlobalRule,
}

func init() {
	config.RegisterProviderPlugin(config.BuiltinProvider{
		ID: startPlanGlobalProviderID, Label: startPlanGlobalLabel, LabelZH: startPlanGlobalLabel,
		Hint:        startPlanGlobalHint,
		LoginBacked: true,
		Endpoints: []config.ProviderEndpoint{{
			BaseURL:     startPlanInferenceEndpoint,
			APIPath:     config.APIPathAnthropicMessages,
			ChoiceLabel: startPlanGlobalHint,
			Hint:        "Use the Start Plan your Z.ai (Global) account holds",
		}},
	})
	llm.RegisterProviderFactory(startPlanGlobalProviderID, newStartPlanGlobalLLM)
	subscription.Register(startPlanSubscription{family: startPlanGlobal})
}

// newStartPlanGlobalLLM is the factory the run configuration calls for a
// Global Start Plan model row: the Start Plan client, reading the Global
// sign-in's record.
func newStartPlanGlobalLLM(req llm.ProviderLLMRequest) (llm.LLM, error) {
	return newStartPlanLLMFor(req, startPlanGlobal)
}
