// models_test.go drives the model release and the rule resolver: the
// provider document is served by an httptest server, and the expected rows are
// the ones the shipped table names, written out here field for field rather
// than read from the code under test.
package zcode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/subscription"
)

// providerDocument is the revision-53 provider document the BigModel personal
// GLM Coding Plan publishes, in the shape ZCode sends it.
//
// The order of the rules is the point. The generic `.*glm.*` rule gives the
// family its window, its kinds of input and its thinking levels; the
// `.*glm-5\.3.*` rule takes the kinds of input back; the
// `.*glm-5\.3-flash.*` rule gives them back for that one model; the
// `.*glm-5\.3` and `.*glm-5\.4.*` rules set the 500,000 windows the two
// older models have. The provider site's rules then turn image and video on
// for every model on the anthropic endpoint, turn the native web search and
// the mid-conversation system on for every model there too, and take video
// back for GLM-5.3 alone.
//
// The map strings are ZCode's own request-body templates, not metadata.
const providerDocument = `{
  "schemaVersion": 1,
  "revision": 53,
  "config": {
    "providerConfigRules": {
      "templateRules": [
        {
          "templateId": "zcode-default",
          "config": {
            "builtinModelIds": ["GLM-4.6"],
            "api": {"type": "anthropic-messages", "baseUrl": "https://api.z.ai/api/anthropic"}
          }
        }
      ],
      "providerRules": [
        {
          "providerId": "account:bigmodel-individual-coding-plan",
          "providerName": "BigModel Individual Coding Plan",
          "config": {
            "group": "bigmodel-family",
            "builtinModelIds": ["GLM-5.4", "GLM-5.3", "GLM-5.3-Flash"],
            "access": {"type": "zhipu-account", "mode": "individual-coding-plan", "accountType": "bigmodel"},
            "api": {"type": "anthropic-messages", "baseUrl": "https://open.bigmodel.cn/api/anthropic"},
            "logo": "https://example.com/logo.png"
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
              "supportsMidConversationSystem": false,
              "requiresMfjsToolSchema": false
            }
          }
        },
        {
          "modelMatch": "(?:.*/)?glm[^/]*",
          "config": {
            "properties": {
              "contextWindow": 1000000,
              "inputFormat": {"supportsImage": true, "supportsVideo": true, "supportsPdf": true}
            },
            "optionSpecs": {
              "reasoningLevel": {"values": ["low", "high", "max"]},
              "maxOutputTokens": {"max": 128000}
            }
          }
        },
        {
          "modelMatch": ".*glm-5\\.3.*",
          "config": {
            "properties": {
              "contextWindow": 1000000,
              "inputFormat": {"supportsImage": false, "supportsVideo": false, "supportsPdf": false}
            },
            "optionSpecs": {
              "reasoningLevel": {"values": ["low", "high", "max"]},
              "maxOutputTokens": {"max": 128000}
            }
          }
        },
        {
          "modelMatch": ".*glm-5\\.3-flash.*",
          "config": {
            "properties": {
              "inputFormat": {"supportsImage": true, "supportsVideo": true, "supportsPdf": true}
            }
          }
        },
        {
          "modelMatch": ".*glm-5\\.3",
          "config": {"properties": {"contextWindow": 500000}}
        },
        {
          "modelMatch": ".*glm-5\\.4.*",
          "config": {"properties": {"contextWindow": 500000}}
        }
      ],
      "modelApiRules": [
        {
          "modelMatch": ".*",
          "apiTypeMatch": "anthropic-messages",
          "config": {
            "optionSpecs": {
              "reasoningLevel": {"map": "{\n  \"thinking\": {\n    \"type\": \"enabled\"\n  },\n  \"output_config\": {\n    \"effort\": reasoningLevel\n  }\n}"}
            }
          }
        },
        {
          "modelMatch": ".*glm-5.*",
          "apiTypeMatch": "anthropic-messages",
          "config": {
            "optionSpecs": {
              "reasoningLevel": {"map": "{\n  \"thinking\": {\n    \"type\": \"enabled\"\n  }\n}"}
            }
          }
        }
      ],
      "providerSiteRules": [
        {
          "modelMatch": ".*",
          "apiTypeMatch": "anthropic-messages",
          "baseUrlMatch": "https://open\\.bigmodel\\.cn/api/anthropic/?",
          "config": {"properties": {"inputFormat": {"supportsImage": true, "supportsVideo": true}}}
        },
        {
          "modelMatch": "glm-5\\.3",
          "apiTypeMatch": "anthropic-messages",
          "baseUrlMatch": "https://open\\.bigmodel\\.cn/api/anthropic/?",
          "config": {"properties": {"inputFormat": {"supportsVideo": false}}}
        },
        {
          "modelMatch": ".*",
          "apiTypeMatch": "anthropic-messages",
          "baseUrlMatch": "https://open\\.bigmodel\\.cn/api/anthropic/?",
          "config": {"properties": {"supportsNativeWebSearch": true, "supportsMidConversationSystem": true}}
        }
      ],
      "templateModelRules": [
        {"templateId": "zcode-default", "modelId": "GLM-4.6", "config": {"properties": {"contextWindow": 200000}}}
      ],
      "builtinProviderModelRules": [
        {"providerId": "account:bigmodel-individual-coding-plan", "modelId": "GLM-5.4", "config": {"enabled": true}},
        {"providerId": "account:bigmodel-individual-coding-plan", "modelId": "GLM-5.3", "config": {"enabled": true}},
        {"providerId": "account:bigmodel-individual-coding-plan", "modelId": "GLM-5.3-Flash", "config": {"enabled": true}}
      ]
    }
  }
}`

// resolveDocument answers the effective rows of a document.
func resolveDocument(t *testing.T, document string) []zcodeModel {
	t.Helper()
	var parsed zcodeProviderDocument
	if err := json.Unmarshal([]byte(document), &parsed); err != nil {
		t.Fatalf("unmarshal document: %v", err)
	}
	resolution, err := resolveModels(parsed)
	if err != nil {
		t.Fatalf("resolve models: %v", err)
	}
	return resolution.Models
}

// findModel answers one row by its id.
func findModel(t *testing.T, models []zcodeModel, id string) zcodeModel {
	t.Helper()
	for _, model := range models {
		if model.ID == id {
			return model
		}
	}
	t.Fatalf("no model %q in %d rows", id, len(models))
	return zcodeModel{}
}

func TestModelTheDocumentIsReadInTheShapeZCodeSends(t *testing.T) {
	var document zcodeProviderDocument
	if err := json.Unmarshal([]byte(providerDocument), &document); err != nil {
		t.Fatalf("unmarshal document: %v", err)
	}
	if document.SchemaVersion != 1 || document.Revision != 53 {
		t.Fatalf("the document reads as schema %d revision %d, want 1 and 53",
			document.SchemaVersion, document.Revision)
	}
	provider, ok := accountProviderRule(document)
	if !ok {
		t.Fatal("the document names no account provider")
	}
	if provider.ProviderID != "account:bigmodel-individual-coding-plan" {
		t.Fatalf("provider id = %q", provider.ProviderID)
	}
	if provider.Config.API.Type != "anthropic-messages" {
		t.Fatalf("api type = %q", provider.Config.API.Type)
	}
	if provider.Config.API.BaseURL != "https://open.bigmodel.cn/api/anthropic" {
		t.Fatalf("base URL = %q", provider.Config.API.BaseURL)
	}
	ids := strings.Join(provider.Config.BuiltinModelIDs, ",")
	if ids != "GLM-5.4,GLM-5.3,GLM-5.3-Flash" {
		t.Fatalf("model ids = %q", ids)
	}
	if len(document.Config.ModelConfigRules.ModelRules) != 6 ||
		len(document.Config.ModelConfigRules.ModelAPIRules) != 2 ||
		len(document.Config.ModelConfigRules.ProviderSiteRules) != 3 ||
		len(document.Config.ModelConfigRules.TemplateModelRules) != 1 ||
		len(document.Config.ModelConfigRules.BuiltinProviderModelRules) != 3 {
		t.Fatal("the document's rule families did not read")
	}
}

func TestModelTheThreeRowsMatchTheShippedTable(t *testing.T) {
	models := resolveDocument(t, providerDocument)
	if len(models) != 3 {
		t.Fatalf("the document resolved to %d rows, want 3", len(models))
	}
	cases := []struct {
		id              string
		contextWindow   int64
		maxOutputTokens int64
		efforts         []string
		defaultEffort   string
		image           bool
		video           bool
		pdf             bool
		audio           bool
	}{
		{
			id: "GLM-5.4", contextWindow: 500000, maxOutputTokens: 128000,
			efforts: []string{"low", "high", "max"}, defaultEffort: "max",
			image: true, video: true, pdf: true, audio: false,
		},
		{
			id: "GLM-5.3", contextWindow: 500000, maxOutputTokens: 128000,
			efforts: []string{"low", "high", "max"}, defaultEffort: "max",
			image: true, video: false, pdf: false, audio: false,
		},
		{
			id: "GLM-5.3-Flash", contextWindow: 1000000, maxOutputTokens: 128000,
			efforts: []string{"low", "high", "max"}, defaultEffort: "max",
			image: true, video: true, pdf: true, audio: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.id, func(t *testing.T) {
			model := findModel(t, models, tc.id)
			if model.ContextWindow != tc.contextWindow {
				t.Fatalf("context window = %d, want %d", model.ContextWindow, tc.contextWindow)
			}
			if model.MaxOutputTokens != tc.maxOutputTokens {
				t.Fatalf("max output = %d, want %d", model.MaxOutputTokens, tc.maxOutputTokens)
			}
			if strings.Join(model.Efforts, ",") != strings.Join(tc.efforts, ",") {
				t.Fatalf("efforts = %v, want %v", model.Efforts, tc.efforts)
			}
			if model.DefaultEffort != tc.defaultEffort {
				t.Fatalf("default effort = %q, want %q", model.DefaultEffort, tc.defaultEffort)
			}
			for kind, want := range map[llm.Modality]bool{
				llm.ModalityImage: tc.image,
				llm.ModalityVideo: tc.video,
				llm.ModalityPDF:   tc.pdf,
				llm.ModalityAudio: tc.audio,
			} {
				answer := model.Modalities.Answer(kind)
				if answer == nil {
					t.Fatalf("the %s kind was never characterized", kind)
				}
				if *answer != want {
					t.Fatalf("the %s kind = %v, want %v", kind, *answer, want)
				}
			}
			if model.SupportsToolCall == nil || !*model.SupportsToolCall {
				t.Fatal("tool calling was not answered true")
			}
			if model.SupportsNativeWebSearch == nil || !*model.SupportsNativeWebSearch {
				t.Fatal("native web search was not answered true")
			}
			if model.SupportsMidConversationSystem == nil || !*model.SupportsMidConversationSystem {
				t.Fatal("mid-conversation system was not answered true")
			}
			if model.SupportsJSONSchemaOutput == nil || *model.SupportsJSONSchemaOutput {
				t.Fatal("JSON schema output was not answered false")
			}
			if model.FromStaticList {
				t.Fatal("a live row was marked as coming from the shipped table")
			}
		})
	}
}

func TestModelTheShippedTableNamesTheSameRows(t *testing.T) {
	live := resolveDocument(t, providerDocument)
	shipped := staticZcodeModels()
	if len(shipped) != len(live) {
		t.Fatalf("the shipped table holds %d rows, the document %d", len(shipped), len(live))
	}
	for _, want := range shipped {
		got := findModel(t, live, want.ID)
		got.FromStaticList = false
		if got.ContextWindow != want.ContextWindow ||
			got.MaxOutputTokens != want.MaxOutputTokens ||
			got.DefaultEffort != want.DefaultEffort ||
			strings.Join(got.Efforts, ",") != strings.Join(want.Efforts, ",") {
			t.Fatalf("the shipped row %q does not match the live one: %+v vs %+v", want.ID, got, want)
		}
		for kind, answer := range want.Modalities {
			gotAnswer := got.Modalities.Answer(kind)
			if gotAnswer == nil || *gotAnswer != answer {
				t.Fatalf("the shipped row %q answers the %s kind differently", want.ID, kind)
			}
		}
		if !want.FromStaticList {
			t.Fatal("the shipped table does not say where it came from")
		}
	}
}

func TestModelThePDFOfGLM53FallsOutOfTheModelRules(t *testing.T) {
	// The exact provider-site rule clears video only: PDF is off for
	// GLM-5.3 because the model rules cleared it. Drop that model rule and
	// PDF comes back, which is what makes the chain the answer.
	withoutModelRule := strings.Replace(providerDocument,
		`{
          "modelMatch": ".*glm-5\\.3.*",
          "config": {
            "properties": {
              "contextWindow": 1000000,
              "inputFormat": {"supportsImage": false, "supportsVideo": false, "supportsPdf": false}
            },
            "optionSpecs": {
              "reasoningLevel": {"values": ["low", "high", "max"]},
              "maxOutputTokens": {"max": 128000}
            }
          }
        },
`, "", 1)
	if withoutModelRule == providerDocument {
		t.Fatal("the model rule was not found in the document")
	}
	model := findModel(t, resolveDocument(t, withoutModelRule), "GLM-5.3")
	pdf := model.Modalities.Answer(llm.ModalityPDF)
	if pdf == nil {
		t.Fatal("the PDF kind was never characterized")
	}
	if !*pdf {
		t.Fatal("PDF is off although the model rule that clears it is gone: the chain was not the answer")
	}
}

func TestModelAFutureModelIdAppears(t *testing.T) {
	document := strings.Replace(providerDocument,
		`"builtinModelIds": ["GLM-5.4", "GLM-5.3", "GLM-5.3-Flash"],`,
		`"builtinModelIds": ["GLM-5.4", "GLM-5.3", "GLM-5.3-Flash", "GLM-6.0"],`, 1)
	if document == providerDocument {
		t.Fatal("the provider rule was not found in the document")
	}
	models := resolveDocument(t, document)
	future := findModel(t, models, "GLM-6.0")
	if future.ContextWindow != 1000000 {
		t.Fatalf("the future model's context window = %d, want 1000000", future.ContextWindow)
	}
	if future.MaxOutputTokens != 128000 {
		t.Fatalf("the future model's max output = %d, want 128000", future.MaxOutputTokens)
	}
	if future.SupportsToolCall == nil || !*future.SupportsToolCall {
		t.Fatal("the future model's tool calling was not answered true")
	}
}

func TestModelADisabledModelIsRemoved(t *testing.T) {
	document := strings.Replace(providerDocument,
		`{"providerId": "account:bigmodel-individual-coding-plan", "modelId": "GLM-5.3", "config": {"enabled": true}}`,
		`{"providerId": "account:bigmodel-individual-coding-plan", "modelId": "GLM-5.3", "config": {"enabled": false}}`, 1)
	if document == providerDocument {
		t.Fatal("the built-in provider rule was not found in the document")
	}
	models := resolveDocument(t, document)
	for _, model := range models {
		if model.ID == "GLM-5.3" {
			t.Fatal("a disabled model stayed in the listing")
		}
	}
	if len(models) != 2 {
		t.Fatalf("the document resolved to %d rows, want 2", len(models))
	}
}

func TestRuleTheLaterRuleOverlaysTheEarlierOne(t *testing.T) {
	document := `{
      "schemaVersion": 1,
      "revision": 53,
      "config": {
        "providerConfigRules": {
          "providerRules": [{"providerId": "account:bigmodel-individual-coding-plan", "config": {
            "builtinModelIds": ["GLM-5.4"],
            "api": {"type": "anthropic-messages", "baseUrl": "https://open.bigmodel.cn/api/anthropic"}}}]
        },
        "modelConfigRules": {
          "modelRules": [
            {"modelMatch": "glm-5\\.4", "config": {"properties": {"contextWindow": 2000}}},
            {"modelMatch": "glm-5\\.4", "config": {"properties": {"contextWindow": 3000}}}
          ]
        }
      }
    }`
	model := findModel(t, resolveDocument(t, document), "GLM-5.4")
	if model.ContextWindow != 3000 {
		t.Fatalf("context window = %d, want 3000: the later rule overlays the earlier one", model.ContextWindow)
	}
}

func TestRuleAFullMatchOnlyCoversTheModelItNames(t *testing.T) {
	document := `{
      "schemaVersion": 1,
      "revision": 53,
      "config": {
        "providerConfigRules": {
          "providerRules": [{"providerId": "account:bigmodel-individual-coding-plan", "config": {
            "builtinModelIds": ["GLM-5.3", "GLM-5.3-Flash"],
            "api": {"type": "anthropic-messages", "baseUrl": "https://open.bigmodel.cn/api/anthropic"}}}]
        },
        "modelConfigRules": {
          "modelRules": [{"modelMatch": ".*glm-5\\.3", "config": {"properties": {"contextWindow": 500000}}}]
        }
      }
    }`
	models := resolveDocument(t, document)
	if findModel(t, models, "GLM-5.3").ContextWindow != 500000 {
		t.Fatal("the rule did not reach the model it names")
	}
	if findModel(t, models, "GLM-5.3-Flash").ContextWindow == 500000 {
		t.Fatal("a full match reached a model it was never written about")
	}
}

func TestRuleABadExpressionIsRejectedAndTheDocumentResolves(t *testing.T) {
	document := `{
      "schemaVersion": 1,
      "revision": 53,
      "config": {
        "providerConfigRules": {
          "providerRules": [{"providerId": "account:bigmodel-individual-coding-plan", "config": {
            "builtinModelIds": ["GLM-5.4"],
            "api": {"type": "anthropic-messages", "baseUrl": "https://open.bigmodel.cn/api/anthropic"}}}]
        },
        "modelConfigRules": {
          "modelRules": [{"modelMatch": "([a-z", "config": {"properties": {"contextWindow": 500000}}}]
        }
      }
    }`
	var parsed zcodeProviderDocument
	if err := json.Unmarshal([]byte(document), &parsed); err != nil {
		t.Fatalf("unmarshal document: %v", err)
	}
	resolution, err := resolveModels(parsed)
	if err != nil {
		t.Fatalf("a bad expression threw the document away: %v", err)
	}
	if len(resolution.Models) != 1 {
		t.Fatalf("the document resolved to %d rows, want 1", len(resolution.Models))
	}
	if len(resolution.RejectedRules) != 1 {
		t.Fatalf("the rejection was not reported: %v", resolution.RejectedRules)
	}
	// The rejected rule applies to no model — it is never read as
	// "matches everything", so the model keeps the facts it had.
	model := resolution.Models[0]
	if model.ContextWindow != 0 {
		t.Fatalf("context window = %d; a rejected rule must not apply", model.ContextWindow)
	}
}

func TestRuleTheSiteRuleNeedsItsAddress(t *testing.T) {
	document := `{
      "schemaVersion": 1,
      "revision": 53,
      "config": {
        "providerConfigRules": {
          "providerRules": [{"providerId": "account:bigmodel-individual-coding-plan", "config": {
            "builtinModelIds": ["GLM-5.4"],
            "api": {"type": "anthropic-messages", "baseUrl": "https://open.bigmodel.cn/api/anthropic"}}}]
        },
        "modelConfigRules": {
          "providerSiteRules": [{"modelMatch": ".*", "baseUrlMatch": "https://example\\.com/api/anthropic/?", "config": {"properties": {"inputFormat": {"supportsImage": true}}}}]
        }
      }
    }`
	model := findModel(t, resolveDocument(t, document), "GLM-5.4")
	answer := model.Modalities.Answer(llm.ModalityImage)
	if answer != nil && *answer {
		t.Fatal("a site rule for another address was applied")
	}
}

func TestRuleTheSiteRuleNeedsItsApiType(t *testing.T) {
	document := strings.Replace(providerDocument,
		`"apiTypeMatch": "anthropic-messages",
          "baseUrlMatch": "https://open\\.bigmodel\\.cn/api/anthropic/?",
          "config": {"properties": {"inputFormat": {"supportsImage": true, "supportsVideo": true}}}`,
		`"apiTypeMatch": "openai-completions",
          "baseUrlMatch": "https://open\\.bigmodel\\.cn/api/anthropic/?",
          "config": {"properties": {"inputFormat": {"supportsImage": true, "supportsVideo": true}}}`, 1)
	if document == providerDocument {
		t.Fatal("the provider site rule was not found in the document")
	}
	model := findModel(t, resolveDocument(t, document), "GLM-5.3")
	image := model.Modalities.Answer(llm.ModalityImage)
	if image == nil {
		t.Fatal("the image kind was never characterized")
	}
	if *image {
		t.Fatal("a site rule for another api type was applied")
	}
}

func TestRuleTheTemplateRulesOnlyApplyWhenATemplateExists(t *testing.T) {
	document := func(templateID string) string {
		return `{
      "schemaVersion": 1,
      "revision": 53,
      "config": {
        "providerConfigRules": {
          "templateRules": [{"templateId": "zcode-default", "config": {"builtinModelIds": ["GLM-5.4"], "api": {"type": "anthropic-messages", "baseUrl": "https://api.z.ai/api/anthropic"}}}],
          "providerRules": [{"providerId": "account:bigmodel-individual-coding-plan", "templateId": "` + templateID + `", "config": {
            "builtinModelIds": ["GLM-5.4"],
            "api": {"type": "anthropic-messages", "baseUrl": "https://open.bigmodel.cn/api/anthropic"}}}]
        },
        "modelConfigRules": {
          "templateModelRules": [{"templateId": "zcode-default", "modelId": "GLM-5.4", "config": {"properties": {"contextWindow": 777}}}]
        }
      }
    }`
	}
	if got := findModel(t, resolveDocument(t, document("")), "GLM-5.4").ContextWindow; got == 777 {
		t.Fatal("a template rule applied although the provider borrows no template")
	}
	if got := findModel(t, resolveDocument(t, document("zcode-default")), "GLM-5.4").ContextWindow; got != 777 {
		t.Fatalf("context window = %d, want 777: the provider borrows a template, so its rule applies", got)
	}
}

func TestRuleTheBuiltInProviderRuleNamesItsModelExactly(t *testing.T) {
	document := `{
      "schemaVersion": 1,
      "revision": 53,
      "config": {
        "providerConfigRules": {
          "providerRules": [{"providerId": "account:bigmodel-individual-coding-plan", "config": {
            "builtinModelIds": ["GLM-5.4", "GLM-5.3"],
            "api": {"type": "anthropic-messages", "baseUrl": "https://open.bigmodel.cn/api/anthropic"}}}]
        },
        "modelConfigRules": {
          "builtinProviderModelRules": [
            {"providerId": "account:bigmodel-individual-coding-plan", "modelId": "GLM-5.4", "config": {"properties": {"contextWindow": 777}}},
            {"providerId": "another-provider", "modelId": "GLM-5.3", "config": {"properties": {"contextWindow": 888}}}
          ]
        }
      }
    }`
	models := resolveDocument(t, document)
	if got := findModel(t, models, "GLM-5.4").ContextWindow; got != 777 {
		t.Fatalf("context window = %d, want 777", got)
	}
	if got := findModel(t, models, "GLM-5.3").ContextWindow; got == 888 {
		t.Fatal("a built-in provider rule for another provider was applied")
	}
}

// A vendor rule that understates a model's context window is overlaid by the
// local correction without lowering a larger stated value (owner 2026-12-20:
// GLM-5.4 is 1M even though the document's rule says 500K).
func TestModelWindowCorrectionsRaiseGLM54WithoutLoweringAnything(t *testing.T) {
	models := applyModelWindowCorrections([]zcodeModel{
		{ID: "GLM-5.4", ContextWindow: 500000},
		{ID: "glm-5.4", ContextWindow: 2000000},
		{ID: "GLM-5.3", ContextWindow: 500000},
	})
	if models[0].ContextWindow != 1000000 {
		t.Fatalf("GLM-5.4 window = %d, want 1000000", models[0].ContextWindow)
	}
	if models[1].ContextWindow != 2000000 {
		t.Fatalf("a larger window was lowered to %d", models[1].ContextWindow)
	}
	if models[2].ContextWindow != 500000 {
		t.Fatalf("GLM-5.3 window = %d, want 500000", models[2].ContextWindow)
	}
}

func TestRuleTheOverlayKeepsWhatARuleDoesNotState(t *testing.T) {
	document := `{
      "schemaVersion": 1,
      "revision": 53,
      "config": {
        "providerConfigRules": {
          "providerRules": [{"providerId": "account:bigmodel-individual-coding-plan", "config": {
            "builtinModelIds": ["GLM-5.4"],
            "api": {"type": "anthropic-messages", "baseUrl": "https://open.bigmodel.cn/api/anthropic"}}}]
        },
        "modelConfigRules": {
          "modelRules": [
            {"modelMatch": "glm-5\\.4", "config": {"optionSpecs": {"maxOutputTokens": {"max": 64000}}}},
            {"modelMatch": "glm-5\\.4", "config": {"properties": {
              "contextWindow": 500000,
              "inputFormat": {"supportsImage": true, "supportsVideo": false}}}}
          ]
        }
      }
    }`
	model := findModel(t, resolveDocument(t, document), "GLM-5.4")
	if model.MaxOutputTokens != 64000 {
		t.Fatalf("max output = %d; a later rule that says nothing about it must not change it", model.MaxOutputTokens)
	}
	if model.ContextWindow != 500000 {
		t.Fatalf("context window = %d, want 500000", model.ContextWindow)
	}
	if model.SupportsToolCall != nil {
		t.Fatal("a rule that says nothing about tool calling must leave it uncharacterized")
	}
	image := model.Modalities.Answer(llm.ModalityImage)
	video := model.Modalities.Answer(llm.ModalityVideo)
	if image == nil || !*image {
		t.Fatal("the image kind was lost")
	}
	if video == nil || *video {
		t.Fatal("the video kind was not answered")
	}
}

func TestModelTheClientPlatformIsItsOwnMapping(t *testing.T) {
	cases := []struct {
		goos, goarch, want string
	}{
		{goos: "darwin", goarch: "arm64", want: "darwin-aarch64"},
		{goos: "darwin", goarch: "amd64", want: "darwin-x86_64"},
		{goos: "linux", goarch: "amd64", want: "linux-x86_64"},
		{goos: "linux", goarch: "arm64", want: "linux-aarch64"},
		{goos: "windows", goarch: "amd64", want: "windows-x86_64"},
		{goos: "windows", goarch: "arm64", want: "windows-aarch64"},
		{goos: "linux", goarch: "riscv64", want: "linux-riscv64"},
		{goos: "darwin", goarch: "arm", want: "darwin-arm"},
	}
	for _, tc := range cases {
		if got := clientPlatform(tc.goos, tc.goarch); got != tc.want {
			t.Fatalf("clientPlatform(%q, %q) = %q, want %q", tc.goos, tc.goarch, got, tc.want)
		}
	}
}

// installedProviderDocument is where the installed ZCode publishes the
// provider document.
const installedProviderDocument = "/Applications/ZCode.app/Contents/Resources/config/provider/zcode-builtin.json"

func TestModelTheInstalledDocumentResolvesTheThreeRows(t *testing.T) {
	raw, err := os.ReadFile(installedProviderDocument)
	if err != nil {
		t.Skipf("ZCode is not installed here: %v", err)
	}
	var document zcodeProviderDocument
	if err := json.Unmarshal(raw, &document); err != nil {
		t.Fatalf("unmarshal the installed document: %v", err)
	}
	if document.SchemaVersion != 1 {
		t.Fatalf("the installed document reads as schema %d, want 1", document.SchemaVersion)
	}
	provider, ok := accountProviderRule(document)
	if !ok {
		t.Fatal("the installed document names no account provider")
	}
	if provider.ProviderID != "account:bigmodel-individual-coding-plan" {
		t.Fatalf("provider id = %q", provider.ProviderID)
	}
	resolution, err := resolveModels(document)
	if err != nil {
		t.Fatalf("resolve the installed document: %v", err)
	}
	assertTheThreeRows(t, resolution.Models)
}

// TestModelTheShippedFixtureAgreesWithTheInstalledDocument answers whether the
// fixture the tests carry and the document the vendor publishes resolve to
// the same rows. It is the proof that the fixture is the real shape.
func TestModelTheShippedFixtureAgreesWithTheInstalledDocument(t *testing.T) {
	raw, err := os.ReadFile(installedProviderDocument)
	if err != nil {
		t.Skipf("ZCode is not installed here: %v", err)
	}
	var document zcodeProviderDocument
	if err := json.Unmarshal(raw, &document); err != nil {
		t.Fatalf("unmarshal the installed document: %v", err)
	}
	installed, err := resolveModels(document)
	if err != nil {
		t.Fatalf("resolve the installed document: %v", err)
	}
	var fixture zcodeProviderDocument
	if err := json.Unmarshal([]byte(providerDocument), &fixture); err != nil {
		t.Fatalf("unmarshal the fixture: %v", err)
	}
	shipped, err := resolveModels(fixture)
	if err != nil {
		t.Fatalf("resolve the fixture: %v", err)
	}
	if len(installed.Models) != len(shipped.Models) {
		t.Fatalf("the installed document resolved to %d rows, the fixture to %d",
			len(installed.Models), len(shipped.Models))
	}
	for _, want := range installed.Models {
		got := findModel(t, shipped.Models, want.ID)
		if got.ContextWindow != want.ContextWindow ||
			got.MaxOutputTokens != want.MaxOutputTokens ||
			got.DefaultEffort != want.DefaultEffort ||
			len(got.Efforts) != len(want.Efforts) {
			t.Fatalf("the fixture's row %q does not match the installed one: %+v vs %+v", want.ID, got, want)
		}
		for i, effort := range want.Efforts {
			if got.Efforts[i] != effort {
				t.Fatalf("the fixture's row %q offers the levels %v, the installed one %v",
					want.ID, got.Efforts, want.Efforts)
			}
		}
		for kind, answer := range want.Modalities {
			gotAnswer := got.Modalities.Answer(kind)
			if gotAnswer == nil || *gotAnswer != answer {
				t.Fatalf("the fixture's row %q answers the %s kind differently", want.ID, kind)
			}
		}
	}
	t.Logf("the fixture agrees with the installed document; rules this build cannot read: %v", installed.RejectedRules)
}

// assertTheThreeRows answers the table the plan names, row by row.
func assertTheThreeRows(t *testing.T, models []zcodeModel) {
	t.Helper()
	if len(models) != 3 {
		t.Fatalf("the document resolved to %d rows, want 3", len(models))
	}
	cases := []struct {
		id              string
		contextWindow   int64
		maxOutputTokens int64
		efforts         []string
		defaultEffort   string
		image           bool
		video           bool
		pdf             bool
		audio           bool
	}{
		{
			id: "GLM-5.4", contextWindow: 500000, maxOutputTokens: 128000,
			efforts: []string{"low", "high", "max"}, defaultEffort: "max",
			image: true, video: true, pdf: true, audio: false,
		},
		{
			id: "GLM-5.3", contextWindow: 500000, maxOutputTokens: 128000,
			efforts: []string{"low", "high", "max"}, defaultEffort: "max",
			image: true, video: false, pdf: false, audio: false,
		},
		{
			id: "GLM-5.3-Flash", contextWindow: 1000000, maxOutputTokens: 128000,
			efforts: []string{"low", "high", "max"}, defaultEffort: "max",
			image: true, video: true, pdf: true, audio: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.id, func(t *testing.T) {
			model := findModel(t, models, tc.id)
			if model.ContextWindow != tc.contextWindow {
				t.Fatalf("context window = %d, want %d", model.ContextWindow, tc.contextWindow)
			}
			if model.MaxOutputTokens != tc.maxOutputTokens {
				t.Fatalf("max output = %d, want %d", model.MaxOutputTokens, tc.maxOutputTokens)
			}
			if len(model.Efforts) != len(tc.efforts) {
				t.Fatalf("levels = %v, want %v", model.Efforts, tc.efforts)
			}
			for i, effort := range tc.efforts {
				if model.Efforts[i] != effort {
					t.Fatalf("levels = %v, want %v", model.Efforts, tc.efforts)
				}
			}
			if model.DefaultEffort != tc.defaultEffort {
				t.Fatalf("default effort = %q, want %q", model.DefaultEffort, tc.defaultEffort)
			}
			for kind, want := range map[llm.Modality]bool{
				llm.ModalityImage: tc.image,
				llm.ModalityVideo: tc.video,
				llm.ModalityPDF:   tc.pdf,
				llm.ModalityAudio: tc.audio,
			} {
				answer := model.Modalities.Answer(kind)
				if answer == nil {
					t.Fatalf("the %s kind was never characterized", kind)
				}
				if *answer != want {
					t.Fatalf("the %s kind = %v, want %v", kind, *answer, want)
				}
			}
			if model.SupportsToolCall == nil || !*model.SupportsToolCall {
				t.Fatal("tool calling was not answered true")
			}
			if model.SupportsNativeWebSearch == nil || !*model.SupportsNativeWebSearch {
				t.Fatal("native web search was not answered true")
			}
			if model.SupportsMidConversationSystem == nil || !*model.SupportsMidConversationSystem {
				t.Fatal("mid-conversation system was not answered true")
			}
			if model.SupportsJSONSchemaOutput == nil || *model.SupportsJSONSchemaOutput {
				t.Fatal("JSON schema output was not answered false")
			}
		})
	}
}

// --- the release -------------------------------------------------------------

// withTLSServer points both origins at one HTTPS test server, so a release
// address that has to be HTTPS can be one.
func withTLSServer(t *testing.T, handler http.Handler) *httptest.Server {
	t.Helper()
	saveKnobs(t)
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	zcodeBaseURL = server.URL
	bigModelBaseURL = server.URL
	zcodeHTTPClient = &http.Client{
		Transport: server.Client().Transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return server
}

func TestReleaseTheClientConfigurationNamesTheProviderDocument(t *testing.T) {
	var releaseURL string
	var authorization string
	var query string
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/client/configs", func(w http.ResponseWriter, r *http.Request) {
		authorization = r.Header.Get("Authorization")
		query = r.URL.RawQuery
		writeJSON(w, fmt.Sprintf(`{"code":0,"data":{"configs":{"builtin_provider_config_json":%q}}}`, releaseURL))
	})
	mux.HandleFunc("/provider.json", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, providerDocument)
	})
	server := withTLSServer(t, mux)
	releaseURL = server.URL + "/provider.json"

	db := testState(t)
	home := t.TempDir()
	storeCredential(t, db, home, signedIn(home))

	resolution, err := fetchModels(context.Background(), subscription.Env{DB: db, Home: home})
	if err != nil {
		t.Fatalf("fetch models: %v", err)
	}
	models := resolution.Models
	if len(models) != 3 {
		t.Fatalf("the release resolved to %d rows, want 3", len(models))
	}
	if len(resolution.RejectedRules) != 0 {
		t.Fatalf("the document carries rules this build cannot read: %v", resolution.RejectedRules)
	}
	// The rows the live document resolves to are the rows the table names.
	for _, tc := range []struct {
		id            string
		contextWindow int64
		image         bool
		video         bool
		pdf           bool
	}{
		{id: "GLM-5.4", contextWindow: 500000, image: true, video: true, pdf: true},
		{id: "GLM-5.3", contextWindow: 500000, image: true, video: false, pdf: false},
		{id: "GLM-5.3-Flash", contextWindow: 1000000, image: true, video: true, pdf: true},
	} {
		model := findModel(t, models, tc.id)
		if model.ContextWindow != tc.contextWindow {
			t.Fatalf("%s context window = %d, want %d", tc.id, model.ContextWindow, tc.contextWindow)
		}
		for kind, want := range map[llm.Modality]bool{
			llm.ModalityImage: tc.image,
			llm.ModalityVideo: tc.video,
			llm.ModalityPDF:   tc.pdf,
		} {
			answer := model.Modalities.Answer(kind)
			if answer == nil || *answer != want {
				t.Fatalf("%s answers the %s kind wrongly", tc.id, kind)
			}
		}
	}
	if authorization != "zcode-jwt" {
		t.Fatalf("the client configuration was read with %q, want the raw ZCode token", authorization)
	}
	if !strings.Contains(query, "app_version="+protocolVersion) {
		t.Fatalf("the client configuration query = %q, want the protocol version", query)
	}
	if !strings.Contains(query, "platform="+clientPlatform(runtime.GOOS, runtime.GOARCH)) {
		t.Fatalf("the client configuration query = %q, want the client platform", query)
	}
}

func TestReleaseAnUnchangedAddressIsNotDownloadedAgain(t *testing.T) {
	var releaseURL string
	downloads := 0
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/client/configs", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, fmt.Sprintf(`{"code":0,"data":{"configs":{"builtin_provider_config_json":%q}}}`, releaseURL))
	})
	mux.HandleFunc("/provider.json", func(w http.ResponseWriter, r *http.Request) {
		downloads++
		writeJSON(w, providerDocument)
	})
	server := withTLSServer(t, mux)
	releaseURL = server.URL + "/provider.json"

	for i := 0; i < 3; i++ {
		if _, err := fetchReleaseDocument(context.Background(), releaseURL); err != nil {
			t.Fatalf("fetch release document: %v", err)
		}
	}
	if downloads != 1 {
		t.Fatalf("the document was downloaded %d times, want 1", downloads)
	}
}

func TestReleaseARedirectIsRefused(t *testing.T) {
	var releaseURL string
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/client/configs", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, fmt.Sprintf(`{"code":0,"data":{"configs":{"builtin_provider_config_json":%q}}}`, releaseURL))
	})
	mux.HandleFunc("/provider.json", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/elsewhere.json", http.StatusFound)
	})
	server := withTLSServer(t, mux)
	releaseURL = server.URL + "/provider.json"

	if _, err := fetchReleaseDocument(context.Background(), releaseURL); err == nil {
		t.Fatal("a redirect was followed")
	}
}

func TestReleaseAnOversizedDocumentIsRefused(t *testing.T) {
	var releaseURL string
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/client/configs", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, fmt.Sprintf(`{"code":0,"data":{"configs":{"builtin_provider_config_json":%q}}}`, releaseURL))
	})
	mux.HandleFunc("/provider.json", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("x", int(configBodyLimit)+1024)))
	})
	server := withTLSServer(t, mux)
	releaseURL = server.URL + "/provider.json"

	_, err := fetchReleaseDocument(context.Background(), releaseURL)
	if !errors.Is(err, ErrMalformedResponse) {
		t.Fatalf("an oversized document: %v, want a malformed answer", err)
	}
}

func TestReleaseAMalformedDocumentIsRefused(t *testing.T) {
	var releaseURL string
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/client/configs", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, fmt.Sprintf(`{"code":0,"data":{"configs":{"builtin_provider_config_json":%q}}}`, releaseURL))
	})
	mux.HandleFunc("/provider.json", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("{not a document"))
	})
	server := withTLSServer(t, mux)
	releaseURL = server.URL + "/provider.json"

	_, err := fetchReleaseDocument(context.Background(), releaseURL)
	if !errors.Is(err, ErrMalformedResponse) {
		t.Fatalf("a malformed document: %v, want a malformed answer", err)
	}
}

func TestReleaseAPlaintextAddressIsRefused(t *testing.T) {
	withServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, `{"code":0,"data":{"configs":{"builtin_provider_config_json":"http://cdn.example.com/provider.json"}}}`)
	}))
	_, err := fetchReleaseURL(context.Background(), "zcode-jwt")
	if !errors.Is(err, ErrMalformedResponse) {
		t.Fatalf("a plaintext release address: %v, want a malformed answer", err)
	}
}

func TestReleaseTheFallbackIsUsedWhenTheVendorCannotBeReached(t *testing.T) {
	withServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	db := testState(t)
	home := t.TempDir()
	storeCredential(t, db, home, signedIn(home))

	models := EffectiveModels(context.Background(), subscription.Env{DB: db, Home: home})
	if len(models) != 3 {
		t.Fatalf("the fallback holds %d rows, want 3", len(models))
	}
	for _, model := range models {
		if !model.FromStaticList {
			t.Fatalf("the row %q does not say it came from the shipped table", model.ID)
		}
	}
}

func TestModelWithoutASignInTheShippedTableAnswers(t *testing.T) {
	models := EffectiveModels(context.Background(), subscription.Env{DB: testState(t), Home: t.TempDir()})
	if len(models) != 3 {
		t.Fatalf("the fallback holds %d rows, want 3", len(models))
	}
	for _, model := range models {
		if !model.FromStaticList {
			t.Fatalf("the row %q does not say it came from the shipped table", model.ID)
		}
	}
	if got := findModel(t, models, "GLM-5.4").ContextWindow; got != 1000000 {
		t.Fatalf("GLM-5.4 context window = %d, want 1000000", got)
	}
}
