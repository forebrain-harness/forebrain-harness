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
	"strings"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/subscription"
)

// providerDocument is the revision-53 provider document the BigModel personal
// GLM Coding Plan ships.
//
// The order of the rules is the point: the generic GLM rule grants the
// family's kinds of input, the provider site's rule turns image and video on
// for every model on the anthropic endpoint, and the later exact GLM-5.3
// entry takes video (and PDF) back for that one model.
const providerDocument = `{
  "provider": "bigmodel-individual-coding-plan",
  "apiType": "anthropic-messages",
  "baseUrl": "https://open.bigmodel.cn/api/anthropic",
  "models": [
    {
      "id": "glm-5.4",
      "name": "GLM-5.4",
      "contextWindow": 1000000,
      "maxOutputTokens": 128000,
      "efforts": ["low", "high", "max"],
      "defaultEffort": "max",
      "inputModalities": {"image": true, "video": true, "pdf": true, "audio": false},
      "supportsToolCall": true,
      "supportsNativeWebSearch": true,
      "supportsMidConversationSystem": true,
      "supportsJSONSchemaOutput": false
    },
    {
      "id": "glm-5.3",
      "name": "GLM-5.3",
      "contextWindow": 1000000,
      "maxOutputTokens": 128000,
      "efforts": ["low", "high", "max"],
      "defaultEffort": "max",
      "inputModalities": {"image": true, "video": true, "pdf": true, "audio": false},
      "supportsToolCall": true,
      "supportsNativeWebSearch": true,
      "supportsMidConversationSystem": true,
      "supportsJSONSchemaOutput": false
    },
    {
      "id": "glm-5.3-flash",
      "name": "GLM-5.3-Flash",
      "contextWindow": 1000000,
      "maxOutputTokens": 128000,
      "efforts": ["low", "high", "max"],
      "defaultEffort": "max",
      "inputModalities": {"image": true, "video": true, "pdf": true, "audio": false},
      "supportsToolCall": true,
      "supportsNativeWebSearch": true,
      "supportsMidConversationSystem": true,
      "supportsJSONSchemaOutput": false
    }
  ],
  "modelRules": [
    {"modelMatch": ".*glm.*", "fields": {"inputModalities": {"image": true, "video": true, "pdf": true}}},
    {"modelMatch": ".*glm-5\\.3", "fields": {"contextWindow": 500000}},
    {"modelMatch": ".*glm-5\\.4.*", "fields": {"contextWindow": 500000}}
  ],
  "modelApiRules": [
    {"modelMatch": ".*glm.*", "apiTypeMatch": "anthropic-messages", "fields": {"maxOutputTokens": 128000, "efforts": ["low", "high", "max"], "defaultEffort": "max"}}
  ],
  "providerSiteRules": [
    {"baseUrlMatch": "https://open\\.bigmodel\\.cn/api/anthropic/?", "apiTypeMatch": "anthropic-messages", "fields": {"inputModalities": {"image": true, "video": true}}},
    {"baseUrlMatch": "https://open\\.bigmodel\\.cn/api/anthropic/?", "modelMatch": "glm-5\\.3", "apiTypeMatch": "anthropic-messages", "fields": {"inputModalities": {"video": false, "pdf": false}}}
  ],
  "templateModelRules": [],
  "builtinProviderModelRules": [
    {"providerId": "bigmodel-individual-coding-plan", "modelId": "glm-5.4", "fields": {"supportsJSONSchemaOutput": false}}
  ]
}`

// resolveDocument answers the effective rows of the shipped document.
func resolveDocument(t *testing.T, document string) []zcodeModel {
	t.Helper()
	var parsed zcodeProviderDocument
	if err := json.Unmarshal([]byte(document), &parsed); err != nil {
		t.Fatalf("unmarshal document: %v", err)
	}
	models, err := resolveModels(parsed)
	if err != nil {
		t.Fatalf("resolve models: %v", err)
	}
	return models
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
			id: "glm-5.4", contextWindow: 500000, maxOutputTokens: 128000,
			efforts: []string{"low", "high", "max"}, defaultEffort: "max",
			image: true, video: true, pdf: true, audio: false,
		},
		{
			id: "glm-5.3", contextWindow: 500000, maxOutputTokens: 128000,
			efforts: []string{"low", "high", "max"}, defaultEffort: "max",
			image: true, video: false, pdf: false, audio: false,
		},
		{
			id: "glm-5.3-flash", contextWindow: 1000000, maxOutputTokens: 128000,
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
		if got.Name != want.Name || got.ContextWindow != want.ContextWindow ||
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

func TestModelAFutureModelIdAppears(t *testing.T) {
	document := strings.Replace(providerDocument, `"id": "glm-5.4",`,
		`"id": "glm-6.0", "name": "GLM-6.0", "contextWindow": 200000, "maxOutputTokens": 64000,`+
			`"efforts": ["high"], "defaultEffort": "high", "inputModalities": {"image": false, "video": false, "pdf": false, "audio": false},`+
			`"supportsToolCall": false, "supportsNativeWebSearch": false, "supportsMidConversationSystem": false, "supportsJSONSchemaOutput": false},`+
			`{"id": "glm-5.4",`, 1)
	models := resolveDocument(t, document)
	future := findModel(t, models, "glm-6.0")
	if future.ContextWindow != 200000 {
		t.Fatalf("the future model's context window = %d, want 200000", future.ContextWindow)
	}
	if future.SupportsToolCall == nil || *future.SupportsToolCall {
		t.Fatal("the future model's tool calling was not answered false")
	}
}

func TestModelADisabledModelIsRemoved(t *testing.T) {
	document := strings.Replace(providerDocument, `"id": "glm-5.3-flash",`, `"id": "glm-5.3-flash", "enabled": false,`, 1)
	models := resolveDocument(t, document)
	for _, model := range models {
		if model.ID == "glm-5.3-flash" {
			t.Fatal("a disabled model stayed in the listing")
		}
	}
	if len(models) != 2 {
		t.Fatalf("the document resolved to %d rows, want 2", len(models))
	}
}

func TestRuleTheLaterRuleOverlaysTheEarlierOne(t *testing.T) {
	document := `{
      "provider": "bigmodel-individual-coding-plan",
      "apiType": "anthropic-messages",
      "baseUrl": "https://open.bigmodel.cn/api/anthropic",
      "models": [{"id": "glm-5.4", "contextWindow": 1000, "maxOutputTokens": 10}],
      "modelRules": [
        {"modelMatch": "glm-5\\.4", "fields": {"contextWindow": 2000}},
        {"modelMatch": "glm-5\\.4", "fields": {"contextWindow": 3000}}
      ]
    }`
	models := resolveDocument(t, document)
	model := findModel(t, models, "glm-5.4")
	if model.ContextWindow != 3000 {
		t.Fatalf("context window = %d, want 3000: the later rule overlays the earlier one", model.ContextWindow)
	}
}

func TestRuleAFullMatchOnlyCoversTheModelItNames(t *testing.T) {
	document := `{
      "provider": "p",
      "apiType": "anthropic-messages",
      "baseUrl": "https://open.bigmodel.cn/api/anthropic",
      "models": [{"id": "glm-5.3"}, {"id": "glm-5.3-flash"}],
      "modelRules": [{"modelMatch": ".*glm-5\\.3", "fields": {"contextWindow": 500000}}]
    }`
	models := resolveDocument(t, document)
	if findModel(t, models, "glm-5.3").ContextWindow != 500000 {
		t.Fatal("the rule did not reach the model it names")
	}
	if findModel(t, models, "glm-5.3-flash").ContextWindow == 500000 {
		t.Fatal("a full match reached a model it was never written about")
	}
}

func TestRuleABadExpressionRejectsTheDocument(t *testing.T) {
	document := `{
      "provider": "p",
      "apiType": "anthropic-messages",
      "baseUrl": "https://open.bigmodel.cn/api/anthropic",
      "models": [{"id": "glm-5.4"}],
      "modelRules": [{"modelMatch": "([a-z", "fields": {"contextWindow": 500000}}]
    }`
	var parsed zcodeProviderDocument
	if err := json.Unmarshal([]byte(document), &parsed); err != nil {
		t.Fatalf("unmarshal document: %v", err)
	}
	models, err := resolveModels(parsed)
	if err == nil {
		t.Fatalf("a bad expression resolved to %d rows; it must reject the document", len(models))
	}
	if !errors.Is(err, ErrMalformedResponse) {
		t.Fatalf("a bad expression: %v, want a malformed answer", err)
	}
}

func TestRuleTheSiteRuleNeedsItsAddress(t *testing.T) {
	document := `{
      "provider": "p",
      "apiType": "anthropic-messages",
      "baseUrl": "https://open.bigmodel.cn/api/anthropic",
      "models": [{"id": "glm-5.4", "inputModalities": {"image": false}}],
      "providerSiteRules": [{"baseUrlMatch": "https://example\\.com/api/anthropic/?", "fields": {"inputModalities": {"image": true}}}]
    }`
	models := resolveDocument(t, document)
	answer := findModel(t, models, "glm-5.4").Modalities.Answer(llm.ModalityImage)
	if answer == nil || *answer {
		t.Fatal("a site rule for another address was applied")
	}
}

func TestRuleTheTemplateRulesOnlyApplyWhenATemplateExists(t *testing.T) {
	rule := `"templateModelRules": [{"modelMatch": "glm-5\\.4", "fields": {"contextWindow": 777}}]`
	without := `{"provider": "p", "apiType": "anthropic-messages", "baseUrl": "https://open.bigmodel.cn/api/anthropic",
      "models": [{"id": "glm-5.4"}], ` + rule + `}`
	with := `{"provider": "p", "apiType": "anthropic-messages", "baseUrl": "https://open.bigmodel.cn/api/anthropic",
      "templateId": "tpl-1", "models": [{"id": "glm-5.4"}], ` + rule + `}`
	if got := findModel(t, resolveDocument(t, without), "glm-5.4").ContextWindow; got == 777 {
		t.Fatal("a template rule applied although the provider has no template")
	}
	if got := findModel(t, resolveDocument(t, with), "glm-5.4").ContextWindow; got != 777 {
		t.Fatalf("context window = %d, want 777: the template exists, so its rule applies", got)
	}
}

func TestRuleTheBuiltInProviderRuleNamesItsModelExactly(t *testing.T) {
	document := `{
      "provider": "bigmodel-individual-coding-plan",
      "apiType": "anthropic-messages",
      "baseUrl": "https://open.bigmodel.cn/api/anthropic",
      "models": [{"id": "glm-5.4"}, {"id": "glm-5.3"}],
      "builtinProviderModelRules": [
        {"providerId": "bigmodel-individual-coding-plan", "modelId": "glm-5.4", "fields": {"contextWindow": 777}},
        {"providerId": "another-provider", "modelId": "glm-5.3", "fields": {"contextWindow": 888}}
      ]
    }`
	models := resolveDocument(t, document)
	if got := findModel(t, models, "glm-5.4").ContextWindow; got != 777 {
		t.Fatalf("context window = %d, want 777", got)
	}
	if got := findModel(t, models, "glm-5.3").ContextWindow; got == 888 {
		t.Fatal("a built-in provider rule for another provider was applied")
	}
}

func TestRuleTheOverlayKeepsWhatARuleDoesNotState(t *testing.T) {
	document := `{
      "provider": "p",
      "apiType": "anthropic-messages",
      "baseUrl": "https://open.bigmodel.cn/api/anthropic",
      "models": [{"id": "glm-5.4", "maxOutputTokens": 64000, "inputModalities": {"image": true, "video": false}}],
      "modelRules": [{"modelMatch": "glm-5\\.4", "fields": {"contextWindow": 500000, "inputModalities": {"video": true}}}]
    }`
	model := findModel(t, resolveDocument(t, document), "glm-5.4")
	if model.MaxOutputTokens != 64000 {
		t.Fatalf("max output = %d; a rule that says nothing about it must not change it", model.MaxOutputTokens)
	}
	image := model.Modalities.Answer(llm.ModalityImage)
	video := model.Modalities.Answer(llm.ModalityVideo)
	if image == nil || !*image {
		t.Fatal("the image kind was lost")
	}
	if video == nil || !*video {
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

	models, err := fetchModels(context.Background(), subscription.Env{DB: db, Home: home})
	if err != nil {
		t.Fatalf("fetch models: %v", err)
	}
	if len(models) != 3 {
		t.Fatalf("the release resolved to %d rows, want 3", len(models))
	}
	if authorization != "zcode-jwt" {
		t.Fatalf("the client configuration was read with %q, want the raw ZCode token", authorization)
	}
	if !strings.Contains(query, "app_version="+protocolVersion) {
		t.Fatalf("the client configuration query = %q, want the protocol version", query)
	}
	if !strings.Contains(query, "platform="+clientPlatform("darwin", "arm64")) {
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
}
