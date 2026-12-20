// models_static.go is the shipped fallback: what the account's provider
// document says about the models the BigModel personal GLM Coding Plan and
// the BigModel Start Plan offer, as of ZCode 4.2.0's revision 53.
//
// It is Go data, not a file this build reads: the fallback must work on a
// machine that has never seen ZCode, and it must not depend on an installed
// application. Every row here says FromStaticList, so a surface can tell the
// user that the console is the authority.
//
// The rows are the document's effective rows, model ids included: a model
// the fallback names and a model the live listing names are the same model,
// and a surface must not show two of them. The local window corrections
// (modelWindowCorrections in models.go) are layered over these rows by
// EffectiveModels and EffectiveStartPlanModels.
package zcode

import (
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
)

var (
	__boolTrue  = true
	__boolFalse = false
)

// staticStartPlanModels is the shipped table for the BigModel Start Plan.
//
// It is the same document read for the Start Plan's own provider rule
// (`account:bigmodel-start-plan`) and its own endpoint
// (`https://zcode.z.ai/api/v1/zcode-plan/anthropic`), as of ZCode 4.2.0's
// revision 53: the same rows the live listing resolves to, field for field.
func staticStartPlanModels() []zcodeModel {
	return []zcodeModel{
		{
			ID:              "GLM-5.4",
			ContextWindow:   500000,
			MaxOutputTokens: 128000,
			Efforts:         []string{"low", "high", "max"},
			DefaultEffort:   "max",
			Modalities: llm.Modalities{
				llm.ModalityImage: true,
				llm.ModalityVideo: true,
				llm.ModalityPDF:   true,
				llm.ModalityAudio: false,
			},
			SupportsToolCall:              &__boolTrue,
			SupportsNativeWebSearch:       &__boolTrue,
			SupportsMidConversationSystem: &__boolTrue,
			SupportsJSONSchemaOutput:      &__boolFalse,
			FromStaticList:                true,
		},
		{
			ID:              "GLM-5.3-Flash",
			ContextWindow:   1000000,
			MaxOutputTokens: 128000,
			Efforts:         []string{"low", "high", "max"},
			DefaultEffort:   "max",
			Modalities: llm.Modalities{
				llm.ModalityImage: true,
				llm.ModalityVideo: true,
				llm.ModalityPDF:   true,
				llm.ModalityAudio: false,
			},
			SupportsToolCall:              &__boolTrue,
			SupportsNativeWebSearch:       &__boolTrue,
			SupportsMidConversationSystem: &__boolTrue,
			SupportsJSONSchemaOutput:      &__boolFalse,
			FromStaticList:                true,
		},
		{
			ID:              "GLM-5.2",
			ContextWindow:   1000000,
			MaxOutputTokens: 128000,
			Efforts:         []string{"disabled", "high", "max"},
			DefaultEffort:   "max",
			Modalities: llm.Modalities{
				llm.ModalityImage: true,
				llm.ModalityVideo: true,
				llm.ModalityPDF:   false,
				llm.ModalityAudio: false,
			},
			SupportsToolCall:              &__boolTrue,
			SupportsNativeWebSearch:       &__boolTrue,
			SupportsMidConversationSystem: &__boolTrue,
			SupportsJSONSchemaOutput:      &__boolFalse,
			FromStaticList:                true,
		},
		{
			ID:              "GLM-5-Turbo",
			ContextWindow:   200000,
			MaxOutputTokens: 64000,
			Efforts:         []string{"disabled", "enabled"},
			DefaultEffort:   "enabled",
			Modalities: llm.Modalities{
				llm.ModalityImage: true,
				llm.ModalityVideo: true,
				llm.ModalityPDF:   false,
				llm.ModalityAudio: false,
			},
			SupportsToolCall:              &__boolTrue,
			SupportsNativeWebSearch:       &__boolTrue,
			SupportsMidConversationSystem: &__boolTrue,
			SupportsJSONSchemaOutput:      &__boolFalse,
			FromStaticList:                true,
		},
	}
}

// staticZcodeModels is the shipped table.
//
// The context windows, the output caps, the thinking levels and the input
// kinds are the effective values the provider document resolves to — the
// rules are applied and the result is this table, not a shorter version of
// it.
func staticZcodeModels() []zcodeModel {
	return []zcodeModel{
		{
			ID:              "GLM-5.4",
			ContextWindow:   500000,
			MaxOutputTokens: 128000,
			Efforts:         []string{"low", "high", "max"},
			DefaultEffort:   "max",
			Modalities: llm.Modalities{
				llm.ModalityImage: true,
				llm.ModalityVideo: true,
				llm.ModalityPDF:   true,
				llm.ModalityAudio: false,
			},
			SupportsToolCall:              &__boolTrue,
			SupportsNativeWebSearch:       &__boolTrue,
			SupportsMidConversationSystem: &__boolTrue,
			SupportsJSONSchemaOutput:      &__boolFalse,
			FromStaticList:                true,
		},
		{
			ID:              "GLM-5.3",
			ContextWindow:   500000,
			MaxOutputTokens: 128000,
			Efforts:         []string{"low", "high", "max"},
			DefaultEffort:   "max",
			Modalities: llm.Modalities{
				llm.ModalityImage: true,
				llm.ModalityVideo: false,
				llm.ModalityPDF:   false,
				llm.ModalityAudio: false,
			},
			SupportsToolCall:              &__boolTrue,
			SupportsNativeWebSearch:       &__boolTrue,
			SupportsMidConversationSystem: &__boolTrue,
			SupportsJSONSchemaOutput:      &__boolFalse,
			FromStaticList:                true,
		},
		{
			ID:              "GLM-5.3-Flash",
			ContextWindow:   1000000,
			MaxOutputTokens: 128000,
			Efforts:         []string{"low", "high", "max"},
			DefaultEffort:   "max",
			Modalities: llm.Modalities{
				llm.ModalityImage: true,
				llm.ModalityVideo: true,
				llm.ModalityPDF:   true,
				llm.ModalityAudio: false,
			},
			SupportsToolCall:              &__boolTrue,
			SupportsNativeWebSearch:       &__boolTrue,
			SupportsMidConversationSystem: &__boolTrue,
			SupportsJSONSchemaOutput:      &__boolFalse,
			FromStaticList:                true,
		},
	}
}
