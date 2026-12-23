// models.go answers "which models does this QoQo card pool unlock": the
// remote /algo/api/v2/model/list?Encode=1 listing read through QoQo's local
// proxy (decoded from the custom alphabet), and a static fallback of the
// international models so an offer list exists even before the first
// successful listing.
package qoqo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
)

// modelListLimit caps the listing response: a model catalog is tens of
// kilobytes; anything larger is not a catalog.
const modelListLimit = 4 << 20

// qoderModelRecord is one entry of the scene listing the gateway returns.
type qoderModelRecord struct {
	Key             string   `json:"key"`
	DisplayName     string   `json:"display_name"`
	MaxInputTokens  int64    `json:"max_input_tokens"`
	MaxOutputTokens int64    `json:"max_output_tokens"`
	IsVL            bool     `json:"is_vl"`
	IsReasoning     bool     `json:"is_reasoning"`
	Efforts         []string `json:"efforts"`
	DefaultEffort   string   `json:"default_effort"`
	IsDefault       bool     `json:"is_default"`
	// Contexts are the context tiers the listing declares
	// ({"1M":{"token_count":1000000},…}); contextWindow serves the top one.
	// Efforts/DefaultEffort above are the older flat shape of the same idea as
	// Thinking.
	Contexts map[string]qoderContextTier `json:"context_config"`
	Thinking qoderThinkingConfig         `json:"thinking_config"`
}

// qoderContextTier is one context window a listing declares for a model.
type qoderContextTier struct {
	TokenCount int64 `json:"token_count"`
	IsDefault  bool  `json:"is_default"`
}

// qoderThinkingConfig is the thinking block a listing declares: the switch that
// turns thinking off entirely, and the levels the model offers with the one it
// defaults to.
type qoderThinkingConfig struct {
	Disabled json.RawMessage `json:"disabled"`
	Enabled  struct {
		Efforts   map[string]qoderThinkingEffort `json:"efforts"`
		IsDefault bool                           `json:"is_default"`
	} `json:"enabled"`
}

// qoderThinkingEffort is one level a model offers; the listing marks the one it
// defaults to and says nothing else about it.
type qoderThinkingEffort struct {
	IsDefault bool `json:"is_default"`
}

// thinking is the thinking_config a listing declares: whether thinking can be
// turned off, the level it defaults to, and the levels it offers.
func thinking(off bool, def string, levels ...string) qoderThinkingConfig {
	config := qoderThinkingConfig{}
	if off {
		config.Disabled = json.RawMessage("{}")
	}
	config.Enabled.IsDefault = len(levels) > 0
	config.Enabled.Efforts = make(map[string]qoderThinkingEffort, len(levels))
	for _, level := range levels {
		config.Enabled.Efforts[level] = qoderThinkingEffort{IsDefault: level == def}
	}
	return config
}

// reasoningEffortOrder is the one order the wire accepts, and the same closed
// set the host can send (pkg/llm's reasoningEffortLevels): a level outside it
// would reach a surface that cannot ask for it, so it is dropped here.
var reasoningEffortOrder = []string{"none", "minimal", "low", "medium", "high", "xhigh", "max"}

// modelListResponse is the decoded /model/list body in its two older shapes: an
// envelope around the scenes, or a bare models array. The account's own
// listing carries the scenes at the top level of the body, which decodeModelList
// reads before falling back to these.
type modelListResponse struct {
	Data struct {
		Scenes map[string][]qoderModelRecord `json:"scenes"`
	} `json:"data"`
	Models []qoderModelRecord `json:"models"`
}

// scenePreference is the scene order the official client reads: app first,
// then the older chat/assistant spellings.
var scenePreference = []string{"app", "chat", "assistant"}

// productionContextTiers are the tiers every production model declares (200K by
// default, 400K, 1M); contextWindow serves the top one, which is where the
// vendor client runs the main model.
var productionContextTiers = map[string]qoderContextTier{
	"200K": {TokenCount: 200000, IsDefault: true},
	"400K": {TokenCount: 400000},
	"1M":   {TokenCount: 1000000},
}

// staticQoQoModels is the international fallback listing (captured 2026-12-15
// from the live app scene, refreshed 2026-12-22): it keeps offers, capabilities — windows, thinking
// levels — and the readable display names available before the first live
// listing replaces them. Every model the live listing carries must stay here:
// a fresh process installs this table at init, and a configured row whose
// display name is missing falls back to its wire id in the footer and /model.
func staticQoQoModels() []qoderModelRecord {
	return []qoderModelRecord{
		{Key: "auto", DisplayName: "Auto", MaxInputTokens: 200000, IsVL: true, IsDefault: true, Contexts: productionContextTiers},
		{Key: "ultimate", DisplayName: "Ultimate", MaxInputTokens: 1000000, IsVL: true, IsReasoning: true, Contexts: productionContextTiers,
			Thinking: thinking(false, "high", "low", "medium", "high", "xhigh", "max")},
		{Key: "fast", DisplayName: "Fast", MaxInputTokens: 200000, IsVL: true, Contexts: productionContextTiers},
		{Key: "efficient", DisplayName: "Efficient", MaxInputTokens: 200000, IsVL: true, Contexts: productionContextTiers},
		{Key: "smodel", DisplayName: "Sonus", MaxInputTokens: 180000, IsVL: true, IsReasoning: true, Contexts: productionContextTiers,
			Thinking: thinking(false, "high", "low", "medium", "high", "xhigh", "max")},
		{Key: "cmodel", DisplayName: "Cantus", MaxInputTokens: 180000, IsVL: true, IsReasoning: true, Contexts: productionContextTiers,
			Thinking: thinking(false, "high", "low", "medium", "high", "xhigh", "max")},
		{Key: "qmodel_latest", DisplayName: "Qwen4-Max", MaxInputTokens: 1000000, IsVL: true, IsReasoning: true, Contexts: productionContextTiers,
			Thinking: thinking(true, "high", "low", "high", "xhigh")},
		{Key: "qmodel_38max", DisplayName: "Qwen3.8-Max", MaxInputTokens: 180000, IsVL: true, IsReasoning: true, Contexts: productionContextTiers,
			Thinking: thinking(true, "medium", "low", "medium", "xhigh")},
		{Key: "qfmodel", DisplayName: "Qwen3.8-Flash", MaxInputTokens: 180000, IsVL: true, IsReasoning: true, Contexts: productionContextTiers,
			Thinking: thinking(true, "medium", "low", "medium", "xhigh")},
		{Key: "mmodel_latest", DisplayName: "MiniMax-M4", MaxInputTokens: 180000, IsVL: true, IsReasoning: true, Contexts: productionContextTiers,
			Thinking: thinking(false, "xhigh", "low", "medium", "high", "xhigh", "max")},
		{Key: "jmodel", DisplayName: "Step-5", MaxInputTokens: 1000000, IsVL: true, IsReasoning: true, Contexts: productionContextTiers,
			Thinking: thinking(true, "xhigh", "low", "medium", "high", "xhigh", "max")},
		{Key: "gmodel_latest", DisplayName: "GLM-5.4", MaxInputTokens: 180000, IsVL: true, IsReasoning: true, Contexts: productionContextTiers,
			Thinking: thinking(false, "high", "low", "high", "max")},
		{Key: "gmodel", DisplayName: "GLM-5.3", MaxInputTokens: 180000, IsVL: true, IsReasoning: true, Contexts: productionContextTiers,
			Thinking: thinking(false, "high", "low", "high", "max")},
		{Key: "gfmodel", DisplayName: "GLM-5.3-Flash", MaxInputTokens: 1000000, IsVL: true, IsReasoning: true, Contexts: productionContextTiers,
			Thinking: thinking(false, "max", "high", "max")},
		{Key: "kmodel_latest", DisplayName: "Kimi-K3.1-Pro", MaxInputTokens: 180000, IsVL: true, Contexts: productionContextTiers,
			Thinking: thinking(false, "high", "low", "high", "max")},
		{Key: "kmodel", DisplayName: "Kimi-K3.2-Flash", MaxInputTokens: 180000, IsVL: true, IsReasoning: true, Contexts: productionContextTiers,
			Thinking: thinking(false, "high", "low", "medium", "high", "xhigh", "max")},
		{Key: "dmodel", DisplayName: "DeepSeek-V4-Pro", MaxInputTokens: 1000000, IsVL: true, IsReasoning: true, Contexts: productionContextTiers,
			Thinking: thinking(true, "max", "high", "max")},
		{Key: "dfmodel", DisplayName: "DeepSeek-Flash", MaxInputTokens: 1000000, IsVL: true, IsReasoning: true, Contexts: productionContextTiers,
			Thinking: thinking(true, "high", "low", "high", "max")},
		{Key: "mmodel", DisplayName: "MiniMax-M3.1-Flash", MaxInputTokens: 180000, IsVL: true, IsReasoning: true, Contexts: productionContextTiers,
			Thinking: thinking(false, "xhigh", "low", "medium", "high", "xhigh", "max")},
		{Key: "xmodel", DisplayName: "MiMo-V2.6-Pro", MaxInputTokens: 1000000, IsVL: true, IsReasoning: true, Contexts: productionContextTiers,
			Thinking: thinking(true, "medium", "low", "medium", "high")},
	}
}

// defaultCheckedModels names the offers pre-ticked in a first provision.
var defaultCheckedModels = map[string]bool{"auto": true, "ultimate": true, "qmodel_latest": true}

// defaultMaxOutputTokens is the output budget a request asks for when the
// listing names none: the account's listing carries no max_output_tokens at
// all, and 32k is what this table has always asked for.
const defaultMaxOutputTokens = 32000

// contextWindow is the window the model actually serves: the largest context
// tier the listing declares, and — when it declares none — the model's own
// max_input_tokens. The vendor client runs the main model at that top tier
// (its selectMain takes max(contextWindows)), so this is the number both the
// host's compaction budget and the request's context_length read.
func (r qoderModelRecord) contextWindow() int64 {
	served := int64(0)
	for _, tier := range r.Contexts {
		if tier.TokenCount > served {
			served = tier.TokenCount
		}
	}
	if served > 0 {
		return served
	}
	return r.MaxInputTokens
}

// thinkingLevels is what the model's own thinking_config says: the levels it
// offers in the one order the wire accepts, the level it marks as its default,
// and whether the listing carries a mode that turns thinking off. "none" is not
// a level here — it is that off switch. The flat efforts field answers only when
// the listing declares no thinking_config at all.
func (r qoderModelRecord) thinkingLevels() (levels []string, def string, off bool) {
	offered := make(map[string]bool, len(r.Thinking.Enabled.Efforts))
	for level, effort := range r.Thinking.Enabled.Efforts {
		name := strings.ToLower(strings.TrimSpace(level))
		offered[name] = true
		if effort.IsDefault {
			def = name
		}
	}
	if len(offered) == 0 {
		for _, level := range r.Efforts {
			offered[strings.ToLower(strings.TrimSpace(level))] = true
		}
	}
	off = len(r.Thinking.Disabled) > 0 && r.thinkingCanBeDisabled()
	levels = make([]string, 0, len(offered))
	namedDefault := ""
	for _, level := range reasoningEffortOrder {
		if level == "none" || !offered[level] {
			continue
		}
		levels = append(levels, level)
		if level == def {
			namedDefault = def
		}
	}
	// A default the host cannot send is not a default: the level set is the one
	// closed order above, and a surface can only pre-pick what it can offer.
	if len(levels) == 0 {
		levels = nil
	}
	return levels, namedDefault, off
}

// effortLevels is thinkingLevels as the host's builtin table spells it: the
// levels, with "none" first when the listing carries the off switch.
func (r qoderModelRecord) effortLevels() []string {
	levels, _, off := r.thinkingLevels()
	if !off {
		return levels
	}
	return append([]string{"none"}, levels...)
}

// thinkingCanBeDisabled reports whether the listing carries a mode that turns
// thinking off: an object says yes, and the JSON null an absent block decodes to
// says no.
func (r qoderModelRecord) thinkingCanBeDisabled() bool {
	disabled := strings.TrimSpace(string(r.Thinking.Disabled))
	return disabled != "" && disabled != "null"
}

// toLLMModel converts one listing record into the host's capability row: the
// window is what the model serves (contextWindow), never max_input_tokens —
// InputTokenLimit stays zero on purpose, because the host reads it as the
// compaction ceiling and max_input_tokens is not that.
func toLLMModel(record qoderModelRecord) llm.Model {
	maxOutput := record.MaxOutputTokens
	if maxOutput <= 0 {
		maxOutput = defaultMaxOutputTokens
	}
	model := llm.Model{
		ID:                  record.Key,
		Name:                record.DisplayName,
		ContextWindow:       record.contextWindow(),
		DefaultMaxTokens:    maxOutput,
		SupportsAttachments: record.IsVL,
		CanReason:           record.IsReasoning,
	}
	if levels := record.effortLevels(); len(levels) > 0 {
		model.ReasoningKnown = true
		model.ReasoningOptions = []llm.ReasoningOption{{Type: "effort", Values: levels}}
	}
	return model
}

// requestModelList asks the gateway for the listing through QoQo's proxy,
// wearing the full client disguise; there is no 401 retry because QoQo owns
// the card switch.
func requestModelList(ctx context.Context, proxyURL string, creds Credentials, identity MachineIdentity) ([]qoderModelRecord, int, error) {
	url, headers, _, err := PrepareRequestHeaders(creds, identity, PrepareSpec{
		Path:     "/api/v2/model/list?Encode=1",
		SignPath: "/api/v2/model/list",
	})
	if err != nil {
		return nil, 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header = headers
	resp, err := proxyClient(proxyURL).Do(req)
	if err != nil {
		return nil, 0, err
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		return nil, resp.StatusCode, &llm.APIError{
			StatusCode: resp.StatusCode,
			Message:    fmt.Sprintf("qoqo: model list answered %s", strings.TrimSpace(string(body))),
		}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, modelListLimit))
	resp.Body.Close()
	if err != nil {
		return nil, resp.StatusCode, err
	}
	records, err := decodeModelList(body)
	if err != nil {
		return nil, resp.StatusCode, err
	}
	if len(records) == 0 {
		return nil, resp.StatusCode, errors.New("qoqo: the model listing carried no models")
	}
	return records, resp.StatusCode, nil
}

// decodeModelList unwraps an Encode=1 (or plain JSON) listing body and picks
// the scene the client reads.
//
// The account's own listing carries its scenes at the TOP level of the body
// ({"chat":[…],"app":[…]}, 2026-11-13); the envelope and the bare models array
// below are what older gateway builds answer, so all three decode.
func decodeModelList(body []byte) ([]qoderModelRecord, error) {
	plain, err := DecodePayload(string(body))
	if err != nil {
		return nil, fmt.Errorf("qoqo: model list payload: %w", err)
	}
	var scenes map[string]json.RawMessage
	if err := json.Unmarshal(plain, &scenes); err == nil {
		for _, scene := range scenePreference {
			raw, ok := scenes[scene]
			if !ok || len(raw) == 0 {
				continue
			}
			var records []qoderModelRecord
			if json.Unmarshal(raw, &records) == nil && len(records) > 0 {
				return records, nil
			}
		}
	}
	var listing modelListResponse
	if err := json.Unmarshal(plain, &listing); err != nil {
		return nil, fmt.Errorf("qoqo: model list json: %w", err)
	}
	for _, scene := range scenePreference {
		if records := listing.Data.Scenes[scene]; len(records) > 0 {
			return records, nil
		}
	}
	if len(listing.Models) > 0 {
		return listing.Models, nil
	}
	return nil, nil
}

// FetchModels resolves the pool's listing: the live listing through QoQo's
// proxy when a sign-in is stored (and cached on disk for the next cold start),
// the last cached live listing when the proxy is unreachable, the static
// international table last. Without a sign-in it answers the static table. It
// never returns an error — the offers must exist even when the pool is
// unreachable.
func FetchModels(ctx context.Context, db *sql.DB, home string) ([]qoderModelRecord, error) {
	signIn, ok, err := loadSignIn(ctx, db, home)
	if err != nil || !ok || signIn.ProxyURL == "" {
		return staticQoQoModels(), nil
	}
	identity := LoadOrCreateMachineIdentity(home)
	creds, err := fabricateCredentials(identity.MachineID)
	if err != nil {
		return startupModelList(home), nil
	}
	records, _, err := requestModelList(ctx, signIn.ProxyURL, creds, identity)
	if err != nil || len(records) == 0 {
		return startupModelList(home), nil
	}
	// Best-effort cache: a read-only or full disk must never fail Offers. Only a
	// real live listing is written, so a fallback never overwrites fresher data.
	_ = writeModelListCache(home, records)
	return records, nil
}

// startupModelList answers the listing a fresh process installs at init: the
// last cached live listing when readable, else the static table. Reading it
// touches only the small local cache file, never the network or the proxy.
func startupModelList(home string) []qoderModelRecord {
	if cached, err := readModelListCache(home); err == nil {
		return cached
	}
	return staticQoQoModels()
}

// modelListCachePath is where the last live listing is cached under a forebrain
// home: metadata only (keys, display names, windows, thinking), never a token
// or proxy credential.
func modelListCachePath(home string) string {
	home = strings.TrimSpace(home)
	if home == "" {
		return ""
	}
	return filepath.Join(home, "cache", "qoqo-models.json")
}

func readModelListCache(home string) ([]qoderModelRecord, error) {
	path := modelListCachePath(home)
	if path == "" {
		return nil, errors.New("qoqo: no home for model list cache")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	raw, err := io.ReadAll(io.LimitReader(f, modelListLimit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > modelListLimit {
		return nil, errors.New("qoqo: cached model list exceeds the size limit")
	}
	var records []qoderModelRecord
	if err := json.Unmarshal(raw, &records); err != nil {
		return nil, err
	}
	if len(records) == 0 {
		return nil, errors.New("qoqo: cached model list carried no models")
	}
	for _, record := range records {
		if strings.TrimSpace(record.Key) == "" {
			return nil, errors.New("qoqo: cached model list carries a model with no key")
		}
	}
	return records, nil
}

func writeModelListCache(home string, records []qoderModelRecord) error {
	path := modelListCachePath(home)
	if path == "" {
		return errors.New("qoqo: no home for model list cache")
	}
	if len(records) == 0 {
		return errors.New("qoqo: refusing to cache an empty model list")
	}
	raw, err := json.Marshal(records)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	temporary, err := os.CreateTemp(dir, ".qoqo-models-*.json")
	if err != nil {
		return err
	}
	name := temporary.Name()
	defer func() {
		// A rename that never happened must not leave the temporary behind.
		_ = os.Remove(name)
	}()
	if _, err := temporary.Write(raw); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	if err := os.Chmod(name, 0o600); err != nil {
		return err
	}
	return os.Rename(name, path)
}

// installBuiltinModels publishes the records as the qoqo capability rows, and
// the input budget each one declares beside them (the request needs the budget,
// the host must not read it as a window — see toLLMModel).
func installBuiltinModels(records []qoderModelRecord) {
	models := make([]llm.Model, 0, len(records))
	limits := make(map[string]int64, len(records))
	for _, record := range records {
		models = append(models, toLLMModel(record))
		if record.MaxInputTokens > 0 {
			limits[strings.ToLower(strings.TrimSpace(record.Key))] = record.MaxInputTokens
		}
	}
	llm.SetBuiltinModels("qoqo", models)
	setModelInputLimits(limits)
}

// modelInputLimits is the input budget each model declares (the listing's
// max_input_tokens), kept beside the capability rows because it cannot ride in
// them: llm.Model.InputTokenLimit means the compaction ceiling to the host
// (state.EffectiveInputWindow prefers it over the context window), and this
// field is not that. installBuiltinModels fills both from one listing, so a
// request never pays for a second read of the network.
var (
	modelInputLimitsMu sync.RWMutex
	modelInputLimits   = map[string]int64{}
)

// setModelInputLimits replaces the input budgets; nil or empty clears them.
func setModelInputLimits(limits map[string]int64) {
	modelInputLimitsMu.Lock()
	defer modelInputLimitsMu.Unlock()
	if len(limits) == 0 {
		modelInputLimits = map[string]int64{}
		return
	}
	modelInputLimits = limits
}

// inputLimitOf is the input budget one model declared, 0 when no listing has
// named it.
func inputLimitOf(model string) int64 {
	modelInputLimitsMu.RLock()
	defer modelInputLimitsMu.RUnlock()
	return modelInputLimits[strings.ToLower(strings.TrimSpace(model))]
}
