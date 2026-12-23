// models_test.go pins the pool model listing: the three body shapes the
// gateway answers, the scene precedence, the context tier and thinking rules,
// the static fallback, and the capability rows installed into the host.
package qoqo

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
)

// liveModelList is the account's own listing as the gateway answers it
// (2026-11-13, decoded from Encode=1): scenes at the top level, and every model
// carrying the context tiers it may serve and the thinking levels it offers.
const liveModelList = `{
  "chat": [{"key": "auto", "display_name": "Auto", "is_vl": true, "is_reasoning": true,
            "is_default": true, "max_input_tokens": 200000,
            "context_config": {"1M": {"token_count": 1000000}, "200K": {"token_count": 200000, "is_default": true}, "400K": {"token_count": 400000}}}],
  "app": [{"key": "qmodel_38max", "display_name": "Qwen3.8-Max", "is_vl": true, "is_reasoning": true,
           "max_input_tokens": 180000,
           "context_config": {"1M": {"token_count": 1000000}, "200K": {"token_count": 200000, "is_default": true}, "400K": {"token_count": 400000}},
           "thinking_config": {"disabled": {}, "enabled": {"efforts": {"xhigh": {}, "low": {}, "medium": {"is_default": true}}, "is_default": true}}}]
}`

// The scenes live at the top level of the body, and the app scene wins over the
// older chat spelling. A top-level JSON array is not a supported shape: the
// decoder says so instead of guessing.
func TestDecodeModelListTopLevelScenes(t *testing.T) {
	records, err := decodeModelList([]byte(EncodePayload([]byte(liveModelList))))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(records) != 1 || records[0].Key != "qmodel_38max" {
		t.Fatalf("records = %+v, want the app scene's one model", records)
	}
	if records[0].DisplayName != "Qwen3.8-Max" {
		t.Fatalf("display name = %q", records[0].DisplayName)
	}

	records, err = decodeModelList([]byte(`[{"key":"array-model"}]`))
	if err == nil {
		t.Fatalf("a top-level JSON array decoded to %+v, want an error", records)
	}
	if len(records) != 0 {
		t.Fatalf("records = %+v, want none", records)
	}
}

// The envelope an older gateway build answers, and the bare models array, both
// still decode; the app scene wins inside the envelope too.
func TestDecodeModelListLegacyEnvelope(t *testing.T) {
	envelope := `{"data":{"scenes":{"chat":[{"key":"envelope-chat"}],"app":[{"key":"envelope-model","display_name":"Envelope"}]}}}`
	records, err := decodeModelList([]byte(envelope))
	if err != nil {
		t.Fatalf("decode envelope: %v", err)
	}
	if len(records) != 1 || records[0].Key != "envelope-model" {
		t.Fatalf("envelope records = %+v", records)
	}
	bare := `{"models":[{"key":"models-model","display_name":"Models","max_input_tokens":123000,"efforts":["low","high"]}]}`
	records, err = decodeModelList([]byte(bare))
	if err != nil {
		t.Fatalf("decode models array: %v", err)
	}
	if len(records) != 1 || records[0].Key != "models-model" {
		t.Fatalf("models records = %+v", records)
	}
}

// context_config is the model's tiers and thinking_config its levels: the window
// the model serves is the top tier, and the levels are the ones the listing
// advertises — "none" stays the off switch, never a level.
func TestDecodeModelListContextTiersAndEfforts(t *testing.T) {
	records, err := decodeModelList([]byte(liveModelList))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(records) == 0 {
		t.Fatal("no records")
	}
	record := records[0]
	if got := record.contextWindow(); got != 1_000_000 {
		t.Fatalf("context window = %d, want the top tier", got)
	}
	levels, def, off := record.thinkingLevels()
	if got := strings.Join(levels, ","); got != "low,medium,xhigh" {
		t.Fatalf("levels = %q, want the closed reasoning order", got)
	}
	if def != "medium" || !off {
		t.Fatalf("default = %q off=%v, want medium and the off switch", def, off)
	}
	if got := strings.Join(record.effortLevels(), ","); got != "none,low,medium,xhigh" {
		t.Fatalf("effort levels = %q", got)
	}
}

// The static table is the only capability table a fresh process installs
// before Offers runs: every model the live listing carries must keep its
// readable name there, or the footer and /model fall back to the wire id.
func TestStaticListingCarriesTheLiveDisplayNames(t *testing.T) {
	t.Cleanup(func() { installBuiltinModels(staticQoQoModels()) })
	installBuiltinModels(staticQoQoModels())
	live := map[string]string{
		"auto":          "Auto",
		"ultimate":      "Ultimate",
		"fast":          "Fast",
		"efficient":     "Efficient",
		"smodel":        "Sonus",
		"cmodel":        "Cantus",
		"qmodel_latest": "Qwen4-Max",
		"qmodel_38max":  "Qwen3.8-Max",
		"qfmodel":       "Qwen3.8-Flash",
		"mmodel_latest": "MiniMax-M4",
		"jmodel":        "Step-5",
		"gmodel_latest": "GLM-5.4",
		"gmodel":        "GLM-5.3",
		"gfmodel":       "GLM-5.3-Flash",
		"kmodel_latest": "Kimi-K3.1-Pro",
		"kmodel":        "Kimi-K3.2-Flash",
		"dmodel":        "DeepSeek-V4-Pro",
		"dfmodel":       "DeepSeek-Flash",
		"mmodel":        "MiniMax-M3.1-Flash",
		"xmodel":        "MiMo-V2.6-Pro",
	}
	for key, name := range live {
		if got := llm.ListingDisplayName("qoqo", key); got != name {
			t.Errorf("ListingDisplayName(qoqo, %s) = %q, want %q", key, got, name)
		}
		if got := llm.FormatRowModelDisplay("qoqo", key, ""); got != "qoqo/"+name {
			t.Errorf("FormatRowModelDisplay(qoqo, %s) = %q, want %q", key, got, "qoqo/"+name)
		}
	}
	for _, record := range staticQoQoModels() {
		if strings.TrimSpace(record.DisplayName) == "" {
			t.Errorf("static record %s carries no display name", record.Key)
		}
	}
}

// The request's ModelConfig.DisplayName reads the installed listing — a live
// Offers call publishes names the static table has never seen, and a model no
// listing names keeps its wire id.
func TestModelDisplayNameReadsTheInstalledListing(t *testing.T) {
	t.Cleanup(func() { installBuiltinModels(staticQoQoModels()) })
	installBuiltinModels([]qoderModelRecord{{Key: "live-only", DisplayName: "Live Only"}})
	if got := modelDisplayName("live-only"); got != "Live Only" {
		t.Fatalf("modelDisplayName(live-only) = %q, want the installed listing's name", got)
	}
	if got := modelDisplayName("unlisted"); got != "unlisted" {
		t.Fatalf("modelDisplayName(unlisted) = %q, want the wire id", got)
	}
}

func TestThinkingLevelsOfTheStaticListing(t *testing.T) {
	byKey := make(map[string]qoderModelRecord)
	for _, record := range staticQoQoModels() {
		byKey[record.Key] = record
	}
	cases := []struct {
		key  string
		want string // "" = the listing names no levels
		def  string
		off  bool
	}{
		{key: "auto"},
		{key: "fast"},
		{key: "efficient"},
		{key: "ultimate", want: "low,medium,high,xhigh,max", def: "high"},
		{key: "smodel", want: "low,medium,high,xhigh,max", def: "high"},
		{key: "cmodel", want: "low,medium,high,xhigh,max", def: "high"},
		{key: "qmodel_latest", want: "low,high,xhigh", def: "high", off: true},
		{key: "qmodel_38max", want: "low,medium,xhigh", def: "medium", off: true},
		{key: "kmodel", want: "low,medium,high,xhigh,max", def: "high"},
		{key: "mmodel_latest", want: "low,medium,high,xhigh,max", def: "xhigh"},
		{key: "jmodel", want: "low,medium,high,xhigh,max", def: "xhigh", off: true},
		{key: "dfmodel", want: "low,high,max", def: "high", off: true},
		{key: "xmodel", want: "low,medium,high", def: "medium", off: true},
	}
	for _, tc := range cases {
		record, ok := byKey[tc.key]
		if !ok {
			t.Fatalf("%s is not in the static listing", tc.key)
		}
		gotLevels, gotDefault, gotOff := record.thinkingLevels()
		if got := strings.Join(gotLevels, ","); got != tc.want {
			t.Fatalf("%s levels = %q, want %q", tc.key, got, tc.want)
		}
		if gotDefault != tc.def {
			t.Fatalf("%s default = %q, want %q", tc.key, gotDefault, tc.def)
		}
		if gotOff != tc.off {
			t.Fatalf("%s off = %v, want %v", tc.key, gotOff, tc.off)
		}
		want := tc.want
		if tc.off {
			if want == "" {
				want = "none"
			} else {
				want = "none," + want
			}
		}
		if got := strings.Join(record.effortLevels(), ","); got != want {
			t.Fatalf("%s effortLevels = %q, want %q", tc.key, got, want)
		}
	}
}

// A model whose listing names no tiers serves its own max_input_tokens, and one
// with no thinking_config offers no levels at all. A listing that answers JSON
// null for the switch is a listing with no switch.
func TestModelRecordWithoutTiersOrThinking(t *testing.T) {
	record := qoderModelRecord{Key: "models-model", MaxInputTokens: 123000, Efforts: []string{"low", "high"}}
	if got := record.contextWindow(); got != 123000 {
		t.Fatalf("context window = %d, want max_input_tokens", got)
	}
	if got := strings.Join(record.effortLevels(), ","); got != "low,high" {
		t.Fatalf("flat efforts = %q", got)
	}
	if levels := (qoderModelRecord{Key: "auto", IsReasoning: true}).effortLevels(); len(levels) != 0 {
		t.Fatalf("auto offers no levels, got %v", levels)
	}
	nullSwitch := `{"app":[{"key":"gmodel","is_reasoning":true,"thinking_config":{"disabled":null,"enabled":{"efforts":{"high":{}}}}}]}`
	records, err := decodeModelList([]byte(nullSwitch))
	if err != nil || len(records) != 1 {
		t.Fatalf("decode = %+v err=%v", records, err)
	}
	if got := strings.Join(records[0].effortLevels(), ","); got != "high" {
		t.Fatalf("levels with a null switch = %q, want just the offered level", got)
	}
}

// FetchModels without a stored sign-in answers the static table and never
// touches the network.
func TestFetchModelsNoSignInIsStaticWithoutNetwork(t *testing.T) {
	t.Setenv("QOQO_STATE", t.TempDir())
	home := t.TempDir()
	previous := proxyTransport
	t.Cleanup(func() { proxyTransport = previous })
	proxyTransport = func(string) http.RoundTripper {
		t.Fatal("FetchModels without a sign-in must not touch the network")
		return nil
	}
	records, err := FetchModels(context.Background(), nil, home)
	if err != nil {
		t.Fatalf("FetchModels: %v", err)
	}
	if len(records) != len(staticQoQoModels()) || len(records) == 0 || records[0].Key != "auto" {
		t.Fatalf("records = %+v, want the static fallback", records)
	}
}

func TestFetchModelsDecodesPayloadAndRegistersCaps(t *testing.T) {
	t.Setenv("QOQO_STATE", t.TempDir())
	t.Cleanup(func() { installBuiltinModels(staticQoQoModels()) })
	home := t.TempDir()
	db := testState(t)
	storedSignIn(t, db, home)
	identity := LoadOrCreateMachineIdentity(home)
	withGateway(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/algo/api/v2/model/list" {
			t.Errorf("unexpected %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.URL.Query().Get("Encode") != "1" {
			t.Error("the listing must ask Encode=1")
		}
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer COSY.") {
			t.Error("the listing must carry the COSY bearer")
		}
		if r.Header.Get("Cosy-User") != identity.MachineID {
			t.Errorf("Cosy-User = %q, want %q", r.Header.Get("Cosy-User"), identity.MachineID)
		}
		_, _ = w.Write([]byte(EncodePayload([]byte(liveModelList))))
	}))

	records, err := FetchModels(context.Background(), db, home)
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if len(records) != 1 || records[0].Key != "qmodel_38max" {
		t.Fatalf("records = %+v, want the app scene's one model", records)
	}
	installBuiltinModels(records)
	levels, known := llm.ReasoningEfforts("qoqo", "qmodel_38max")
	if !known || strings.Join(levels, ",") != "none,low,medium,xhigh" {
		t.Fatalf("qmodel_38max efforts = %v known=%t", levels, known)
	}
	hit, ok := llm.Lookup("qoqo", "qmodel_38max")
	if !ok || hit.ContextWindow != 1_000_000 || hit.InputTokenLimit != 0 {
		t.Fatalf("qmodel_38max caps = %+v ok=%t, want window 1000000 and no input limit", hit, ok)
	}
	if got := inputLimitOf("qmodel_38max"); got != 180000 {
		t.Fatalf("qmodel_38max input budget = %d, want the listing's max_input_tokens", got)
	}
	if !llm.KnownProvider("qoqo") {
		t.Fatal("the installed caps must make qoqo known")
	}
}

func TestFetchModelsFallsBackToStaticWhenGatewayFails(t *testing.T) {
	t.Setenv("QOQO_STATE", t.TempDir())
	t.Cleanup(func() { installBuiltinModels(staticQoQoModels()) })
	installBuiltinModels(staticQoQoModels())
	home := t.TempDir()
	storedSignIn(t, nil, home)
	withGateway(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"listing down"}`))
	}))
	records, err := FetchModels(context.Background(), nil, home)
	if err != nil {
		t.Fatalf("FetchModels must not return an error: %v", err)
	}
	if len(records) != len(staticQoQoModels()) {
		t.Fatalf("records = %d, want the static fallback", len(records))
	}
}

// A fresh process installs the last cached live listing at init when one is
// readable, so a model only the live listing knows keeps its display name in
// the footer before Offers ever runs; with no cache it installs static.
func TestStartupModelListReadsCacheBeforeStatic(t *testing.T) {
	t.Cleanup(func() { installBuiltinModels(staticQoQoModels()) })
	home := t.TempDir()
	if got := startupModelList(home); len(got) != len(staticQoQoModels()) {
		t.Fatalf("no-cache startup list = %d models, want the static %d", len(got), len(staticQoQoModels()))
	}

	cached := []qoderModelRecord{
		{Key: "kmodel", DisplayName: "Kimi-K3.2-Flash", MaxInputTokens: 180000, IsVL: true, IsReasoning: true, Contexts: productionContextTiers},
		{Key: "cache-only", DisplayName: "Cache Only"},
	}
	if err := writeModelListCache(home, cached); err != nil {
		t.Fatalf("write cache: %v", err)
	}
	info, err := os.Stat(modelListCachePath(home))
	if err != nil {
		t.Fatalf("stat cache: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("cache mode = %o, want 600", perm)
	}
	entries, err := os.ReadDir(filepath.Dir(modelListCachePath(home)))
	if err != nil || len(entries) != 1 {
		t.Fatalf("cache dir entries = %v err=%v, want only the cache file (no temp leftovers)", entries, err)
	}

	got := startupModelList(home)
	if len(got) != len(cached) || got[1].Key != "cache-only" {
		t.Fatalf("startup list = %+v, want the cached listing", got)
	}
	installBuiltinModels(got)
	if name := llm.ListingDisplayName("qoqo", "cache-only"); name != "Cache Only" {
		t.Fatalf("cached display name after cold start = %q, want %q", name, "Cache Only")
	}
}

func TestModelListCacheCorruptFallsBackToStatic(t *testing.T) {
	for name, body := range map[string]string{
		"not json":     "{broken",
		"empty list":   `[]`,
		"blank key":    `[{"key":"  "}]`,
		"empty object": `{}`,
	} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			path := modelListCachePath(home)
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			if got := startupModelList(home); len(got) != len(staticQoQoModels()) {
				t.Fatalf("corrupt cache (%s) answered %d models, want static fallback %d", body, len(got), len(staticQoQoModels()))
			}
		})
	}
}

// A successful live fetch persists its listing; a later unreachable proxy
// answers that cached listing instead of dropping models back to static, and
// never overwrites the cache with the static fallback.
func TestFetchModelsCachesLiveListingAndFallsBackToIt(t *testing.T) {
	t.Setenv("QOQO_STATE", t.TempDir())
	t.Cleanup(func() { installBuiltinModels(staticQoQoModels()) })
	home := t.TempDir()
	storedSignIn(t, nil, home)

	liveOnly := `{"app":[{"key":"cache-only","display_name":"Cache Only","is_vl":true,"max_input_tokens":180000}]}`
	failing := false
	withGateway(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failing {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":"proxy down"}`))
			return
		}
		_, _ = w.Write([]byte(EncodePayload([]byte(liveOnly))))
	}))

	records, err := FetchModels(context.Background(), nil, home)
	if err != nil || len(records) != 1 || records[0].Key != "cache-only" {
		t.Fatalf("live fetch = %+v err=%v", records, err)
	}
	if got := startupModelList(home); len(got) != 1 || got[0].DisplayName != "Cache Only" {
		t.Fatalf("startup list after live fetch = %+v, want the cached live model", got)
	}

	failing = true
	fallback, err := FetchModels(context.Background(), nil, home)
	if err != nil || len(fallback) != 1 || fallback[0].Key != "cache-only" {
		t.Fatalf("failed-proxy fetch = %+v err=%v, want the cached live listing", fallback, err)
	}
	after, err := readModelListCache(home)
	if err != nil || len(after) != 1 || after[0].Key != "cache-only" {
		t.Fatalf("cache after fallback = %+v err=%v, must stay the last live listing", after, err)
	}
}

func TestInstallBuiltinModelsPublishesTheCapabilityRows(t *testing.T) {
	t.Cleanup(func() { installBuiltinModels(staticQoQoModels()) })
	installBuiltinModels(staticQoQoModels())

	hit, ok := llm.Lookup("qoqo", "auto")
	if !ok {
		t.Fatal("auto is not published")
	}
	if hit.ContextWindow != 1_000_000 || hit.InputTokenLimit != 0 {
		t.Fatalf("auto caps = %+v, want the top context tier and no input limit", hit)
	}
	if got := inputLimitOf("auto"); got != 200000 {
		t.Fatalf("auto input budget = %d, want 200000", got)
	}
	levels, known := llm.ReasoningEfforts("qoqo", "ultimate")
	if !known || strings.Join(levels, ",") != "low,medium,high,xhigh,max" {
		t.Fatalf("ultimate efforts = %v known=%t", levels, known)
	}
	if _, known := llm.ReasoningEfforts("qoqo", "auto"); known {
		t.Fatal("auto has no effort levels")
	}
}
