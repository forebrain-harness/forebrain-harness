// The install-wide model view: the fb_llm_models rows, in the one list every
// agent reads (plan 260). Every model choice — a primary agent's default, a
// built-in subagent type's row, a subagent's own pin — is a reference to one of
// these rows; nothing else configures a provider (plan 315).
package config

import (
	"log/slog"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
)

// LLMModelConfig is one configured model as the runtime reads it: a row of the
// install-wide fb_llm_models table.
type LLMModelConfig struct {
	ID       string
	Provider string
	Model    string
	BaseURL  string
	APIPath  string
	APIKey   string
	Params   LLMRequestParams
	Caps     LLMModelCaps
	// URLVerbatim (「自定义协议」): requests go to BaseURL as stored; APIPath
	// only names the protocol. plan 263 wires it into the clients.
	URLVerbatim bool
	// SubagentAllowed is the row's authorization switch (owner 2026-11-10):
	// the agent may pick this row for a subagent on its own through the model
	// argument. Projected from the table row; authorization itself reads the
	// table live.
	SubagentAllowed bool
	// CatalogProvider is the provider whose model data describes Model (owner
	// 2026-11-16): the row's own Provider/Model stay what requests use, while
	// this names the catalog entry its capabilities come from. "" means the
	// row's own pair. A custom row names one on its form; a sign-in row's
	// write names the key-based provider of the same vendor (the MiniMax M
	// plan rows name "minimax", plan 457), and it is never sent.
	CatalogProvider string
	// NoQuota says the subscription that wrote this row reported the account
	// as having no quota left for the model (plan 500). The mark lives only
	// in the runtime view — it is recomputed at every composition and never
	// persisted — and it only takes the row off the pickers' lists
	// (turn.ModelChoices): resolution, execution and the management list all
	// keep the row, so a pinned default stays resolvable and the row comes
	// back on its own when the quota does.
	NoQuota bool
}

// LLMModelCaps overrides the model catalog for one row; a nil pointer, a nil
// slice or "" means "the catalog decides". plan 263 wires them into the runtime.
type LLMModelCaps struct {
	Images, PDF, Video, Audio, Reasoning, ReasoningOff *bool
	Efforts                                            []string
	DefaultEffort                                      string
	ContextWindow, MaxOutput                           *int64
}

// NormalizeLLMModelIdentity canonicalizes the four identity fields: provider
// lower-cased, model trimmed (case kept), base URL without trailing slashes,
// api_path with one leading slash and no trailing one. An empty api_path is
// filled with the protocol the provider speaks by default — /v1/messages for
// anthropic and minimax, /chat/completions for every other API-key provider —
// so "" and the explicit default are one identity. Login-backed providers
// (CredentialsBackedProvider) keep "": their endpoint comes from the login.
func NormalizeLLMModelIdentity(provider, model, baseURL, apiPath string) (string, string, string, string) {
	provider = strings.ToLower(strings.TrimSpace(provider))
	model = strings.TrimSpace(model)
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	apiPath = strings.TrimSpace(apiPath)
	if apiPath != "" && !strings.HasPrefix(apiPath, "/") {
		apiPath = "/" + apiPath
	}
	apiPath = strings.TrimRight(apiPath, "/")
	if apiPath == "" && provider != "" && !CredentialsBackedProvider(provider) {
		if provider == "anthropic" || provider == "minimax" {
			apiPath = APIPathAnthropicMessages
		} else {
			apiPath = APIPathChatCompletions
		}
	}
	return provider, model, baseURL, apiPath
}

// ConfiguredLLMs is every model the install has configured, in the order the
// configuration stores it — not the display order a picker draws (turn's
// ModelChoices sorts its own projection; this order is what the default's
// first-row fallback reads): the table's rows (root.LLMModels, already in
// created_at order). Rows are de-duplicated by normalized identity; the first
// wins.
func ConfiguredLLMs(root *Root) []AgentLLMProviderConfig {
	if root == nil {
		return nil
	}
	var out []AgentLLMProviderConfig
	seen := make(map[string]bool)
	for _, row := range root.LLMModels {
		entry := ProviderFromModelRow(row)
		key := strings.Join([]string{entry.Provider, entry.Model, entry.BaseURL, entry.APIPath}, "\x00")
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, entry)
	}
	return out
}

// ResolveModelRef finds the row a stored reference names. A reference is a row
// id (what every write stores from plan 262 on) or a legacy "provider/model"
// label, split on the first slash, resolved against the whole view by
// provider+model (case-insensitive), first match wins. ok is false when
// nothing matches. agentName no longer narrows the search — one install-wide
// table serves every agent (plan 315) — it stays in the signature because every
// caller names the agent whose reference it is.
func ResolveModelRef(root *Root, agentName, ref string) (AgentLLMProviderConfig, bool) {
	if root == nil {
		return AgentLLMProviderConfig{}, false
	}
	return resolveModelRef(root, ConfiguredLLMs(root), agentName, ref)
}

// EffectiveDefaultLLMFor resolves the model an empty selection runs on for an
// agent. In order: the key's own choice (a built-in subagent type's
// agents.subagent_models row + effort, or a definition's default_model
// reference); main's choice; the first row of the view, first one with quota
// when the mark says otherwise. A reference that is a row id no longer
// present is skipped (logged once per process at Warn), the way a legacy
// label that matches nothing is: a deleted row must not stop the install, and
// a label is an unset choice (plan 315).
//
// A row the subscription marks NoQuota (plan 500) leaves the answer to the
// next choice in the chain, and a spent reference is not a dangling one — the
// row is still configured, so nothing is logged; the mark is recomputed at
// every composition, so the answer walks back to the stored reference on its
// own when the quota returns (plan 504). The fallback still never returns nil
// while any row exists — nil would send an install that has models back to
// the setup wizard (pkg/process/setup.go) and empty the main agent's
// validation (MainAgentLLMValidation) — so a view whose every row is spent
// keeps its first row and lets the round's request answer with the quota
// sentence, which is the honest answer.
func EffectiveDefaultLLMFor(root *Root, agentName string) *AgentLLMProviderConfig {
	if root == nil {
		return nil
	}
	view := ConfiguredLLMs(root)
	name := agentDefinitionKey(agentName)
	if entry, decided := ownModelChoice(root, view, name); decided {
		return entry
	}
	// An agent with nothing of its own runs on main's choice, the way the
	// runtime resolved it before the table existed.
	if name != "main" {
		if entry, decided := ownModelChoice(root, view, "main"); decided {
			return entry
		}
	}
	if len(view) > 0 {
		// The first-row fallback reads the mark too (plan 504): the first
		// row that can still run, else — every row spent — the first row,
		// because nil has a meaning here and it is not "no quota".
		for _, row := range view {
			if !row.NoQuota {
				entry := CloneAgentLLMProviderConfig(row)
				return &entry
			}
		}
		entry := CloneAgentLLMProviderConfig(view[0])
		return &entry
	}
	return nil
}

// ModelDefaultAgents names the agents whose default_model is this row, by
// display name (the definition key when no display name is set), sorted. The
// reference is an explicit choice, so a row one of them runs on cannot be
// deleted behind its back. This helper answers the default_model field alone —
// a subagent definition's own Model is not a default; ModelPins names the
// settings whose reference the loader refuses to lose, and their delete is
// refused rather than resolved.
func ModelDefaultAgents(root *Root, id string) []string {
	if root == nil || strings.TrimSpace(id) == "" {
		return nil
	}
	names := make([]string, 0, 1)
	for key, def := range root.Agents.Definitions {
		if strings.TrimSpace(def.DefaultModel) != id {
			continue
		}
		if name := strings.TrimSpace(def.DisplayName); name != "" {
			names = append(names, name)
			continue
		}
		names = append(names, key)
	}
	sort.Strings(names)
	return names
}

// ModelPin is one setting whose reference the loader requires to resolve: the
// row cannot be deleted behind it (plan 345). Kind is a machine word a surface
// localizes; Name is the subagent's name and empty for the two install-wide
// rows.
type ModelPin struct {
	Kind string
	Name string
}

const (
	ModelPinSubagent         = "subagent"
	ModelPinPlanReview       = "plan_review"
	ModelPinGoalEvaluator    = "goal_evaluator"
	ModelPinPromptSuggestion = "prompt_suggestion"
)

// English is the label every English surface shows — the terminal, the API's
// English sentence, this package's tests. It is the only English rendering.
func (p ModelPin) English() string {
	switch p.Kind {
	case ModelPinPlanReview:
		return "plan review"
	case ModelPinGoalEvaluator:
		return "goal evaluator"
	case ModelPinPromptSuggestion:
		return "next-step suggestion"
	default:
		if name := strings.TrimSpace(p.Name); name != "" {
			return "subagent " + name
		}
		return "subagent"
	}
}

// ModelPins names the settings that reference this row where the loader
// requires the reference to resolve — a built-in subagent type's install-wide
// row, the plan reviewer, the goal evaluator, the next-step suggestion, or a
// subagent definition's own model.
// Deleting such a row would leave the composed configuration invalid (the
// loader refuses a dangling row id: `model %q must be provider/model`), so the
// row cannot be deleted behind those settings. A conversation's own selection
// and an agent's default_model are not listed: the runtime refuses that turn
// with a re-choose diagnosis, or skips the stale default (plans 260/261/315).
// The list is sorted by the English label, which is the order every sentence
// names the settings in.
func ModelPins(root *Root, id string) []ModelPin {
	if root == nil || strings.TrimSpace(id) == "" {
		return nil
	}
	id = strings.TrimSpace(id)
	var pins []ModelPin
	add := func(kind, name string) {
		name = strings.TrimSpace(name)
		pins = append(pins, ModelPin{Kind: kind, Name: name})
	}
	for name, entry := range root.Agents.SubagentModels {
		if strings.TrimSpace(entry.Model) == id {
			add(ModelPinSubagent, name)
		}
	}
	if strings.TrimSpace(root.Agents.PlanReviewer.Model) == id {
		add(ModelPinPlanReview, "")
	}
	if strings.TrimSpace(root.Agents.GoalEvaluator.Model) == id {
		add(ModelPinGoalEvaluator, "")
	}
	if strings.TrimSpace(root.Agents.PromptSuggestion.Model) == id {
		add(ModelPinPromptSuggestion, "")
	}
	for key, def := range root.Agents.Definitions {
		// The role's own model is judged like a per-agent entry's
		// (validateDefinitionRoles), which skips every effective primary:
		// a primary definition's model field is never read, so it pins nothing.
		if !IsEffectivePrimaryAgent(key, def) && strings.TrimSpace(def.Model) == id {
			add(ModelPinSubagent, key)
		}
		for _, entry := range def.Subagents {
			if strings.TrimSpace(entry.Model) == id {
				add(ModelPinSubagent, entry.Name)
			}
		}
	}
	sort.Slice(pins, func(i, j int) bool { return pins[i].English() < pins[j].English() })
	return pins
}

// HasOwnModelChoice reports whether a key picks its own model: a built-in
// subagent type with a global row of its own, or a definition with a
// default_model reference.
func HasOwnModelChoice(root *Root, agentName string) bool {
	if root == nil {
		return false
	}
	name := agentDefinitionKey(agentName)
	if row, ok := root.Agents.SubagentModels[name]; ok && strings.TrimSpace(row.Model) != "" {
		return true
	}
	def, ok := root.Agents.Definitions[name]
	if !ok {
		return false
	}
	return strings.TrimSpace(def.DefaultModel) != ""
}

// agentDefinitionKey is the definition key a caller's agent name reads as: an
// empty name is main, and keys are stored lower-cased (primaryAgentIDPattern).
func agentDefinitionKey(agentName string) string {
	name := strings.ToLower(strings.TrimSpace(agentName))
	if name == "" {
		return "main"
	}
	return name
}

// ownModelChoice resolves the model one key names for itself: for a built-in
// subagent type its agents.subagent_models row — the row id resolved against
// the view, carrying the row's own reasoning effort when the type names one —
// and for a definition its default_model reference. decided reports that the
// answer is final; a reference nothing resolves leaves the question open, so
// the caller falls back to main's choice (never a quiet answer of "no model").
// A reference that resolves to a row the subscription marks NoQuota leaves
// the question open too (plan 504) — quietly, without the dangling warning:
// the row is still configured, only spent, and the answer follows it back
// when the quota returns.
func ownModelChoice(root *Root, view []AgentLLMProviderConfig, name string) (*AgentLLMProviderConfig, bool) {
	if row, ok := root.Agents.SubagentModels[name]; ok {
		ref := strings.TrimSpace(row.Model)
		if ref != "" {
			entry, usable, resolved := resolveUsableModelRef(root, view, name, ref)
			if usable {
				if effort := strings.TrimSpace(row.ReasoningEffort); effort != "" {
					entry.Params = WithReasoningEffort(entry.Params, effort)
				}
				return &entry, true
			}
			if !resolved {
				warnDanglingModelRefOnce(name, ref)
				return nil, false
			}
			// Resolved but spent: the reference keeps standing, the choice
			// just waits for the quota (plan 504).
		}
	}
	def, ok := root.Agents.Definitions[name]
	if !ok {
		return nil, false
	}
	if ref := strings.TrimSpace(def.DefaultModel); ref != "" {
		entry, usable, resolved := resolveUsableModelRef(root, view, name, ref)
		if usable {
			return &entry, true
		}
		if !resolved {
			// A row the model page deleted, or a label nothing carries any
			// more: the install keeps running on the next choice rather
			// than refusing to start.
			warnDanglingModelRefOnce(name, ref)
		}
	}
	return nil, false
}

// resolveModelRef is ResolveModelRef over a view the caller already built.
func resolveModelRef(root *Root, view []AgentLLMProviderConfig, agentName, ref string) (AgentLLMProviderConfig, bool) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return AgentLLMProviderConfig{}, false
	}
	for _, entry := range view {
		if entry.ID == ref {
			return CloneAgentLLMProviderConfig(entry), true
		}
	}
	// Not a row id. Only a label — "provider/model" — can still name an entry;
	// anything else is an id no row carries.
	if !strings.Contains(ref, "/") {
		return AgentLLMProviderConfig{}, false
	}
	provider, model, _ := strings.Cut(ref, "/")
	provider = strings.TrimSpace(provider)
	model = strings.TrimSpace(model)
	for _, entry := range view {
		if equalFoldPair(entry.Provider, entry.Model, provider, model) {
			return CloneAgentLLMProviderConfig(entry), true
		}
	}
	return AgentLLMProviderConfig{}, false
}

// resolveUsableModelRef is the reading of one reference the default
// resolution makes: resolveModelRef still answers what the reference names —
// its semantics are untouched, a spent row must stay resolvable (plan 504) —
// and this adds the picker's mark on top. usable reports that the row may run
// today; resolved reports that the reference names a row at all, spent or
// not, which is what keeps a spent reference silent instead of
// dangling-warning. A row id stays exact — the one row it names, spent or
// not; a label that names several rows picks the first one with quota.
func resolveUsableModelRef(root *Root, view []AgentLLMProviderConfig, agentName, ref string) (entry AgentLLMProviderConfig, usable, resolved bool) {
	entry, resolved = resolveModelRef(root, view, agentName, ref)
	if !resolved {
		return AgentLLMProviderConfig{}, false, false
	}
	if !entry.NoQuota {
		return entry, true, true
	}
	// The reference resolved to a spent row. An id names exactly one row —
	// nothing to prefer; a label names a pair, and the first row of that
	// pair that still has quota takes the choice (plan 504).
	for _, row := range view {
		if row.ID == ref {
			return entry, false, true
		}
	}
	if strings.Contains(ref, "/") {
		provider, model, _ := strings.Cut(ref, "/")
		for _, row := range view {
			if row.NoQuota {
				continue
			}
			if equalFoldPair(row.Provider, row.Model, provider, model) {
				return CloneAgentLLMProviderConfig(row), true, true
			}
		}
	}
	return entry, false, true
}

func equalFoldPair(provider, model, wantProvider, wantModel string) bool {
	return strings.EqualFold(strings.TrimSpace(provider), strings.TrimSpace(wantProvider)) &&
		strings.EqualFold(strings.TrimSpace(model), strings.TrimSpace(wantModel))
}

// ModelEndpointLabel is the request URL a configured row sends to, as a picker
// shows it: base url and api path joined exactly as the client joins them
// (https://api.deepseek.com/chat/completions). A URLVerbatim row (「自定义协议」)
// sends to its base url as stored, so the path only names the protocol; a row
// with no endpoint at all (a login-backed provider) has nothing to show.
func ModelEndpointLabel(baseURL, apiPath string, urlVerbatim bool) string {
	base := strings.TrimSpace(baseURL)
	if urlVerbatim {
		return base
	}
	return base + strings.TrimSpace(apiPath)
}

// ProviderFromModelRow projects one fb_llm_models row into the entry the
// runtime reads: a caller outside the package (283: the subagent dispatch reads
// a row live and needs the same entry the snapshot view would have projected)
// gets what ConfiguredLLMs gives, so a row read live and a row read through the
// snapshot carry the same projection.
func ProviderFromModelRow(row LLMModelConfig) AgentLLMProviderConfig {
	provider, model, baseURL, apiPath := NormalizeLLMModelIdentity(
		row.Provider, row.Model, row.BaseURL, row.APIPath)
	out := AgentLLMProviderConfig{
		ID:              row.ID,
		Provider:        provider,
		Model:           model,
		BaseURL:         baseURL,
		APIPath:         apiPath,
		APIKey:          row.APIKey,
		URLVerbatim:     row.URLVerbatim,
		SubagentAllowed: row.SubagentAllowed,
		NoQuota:         row.NoQuota,
		CatalogProvider: strings.Trim(strings.TrimSpace(row.CatalogProvider), "/"),
	}
	if row.Caps.MaxOutput != nil && *row.Caps.MaxOutput > 0 {
		value := *row.Caps.MaxOutput
		hit, ok := llm.LookupCatalogFor(
			provider, model, llm.JoinProviderModel(out.CatalogProvider, model),
		)
		if ok && hit.DefaultMaxTokens > 0 && value > hit.DefaultMaxTokens {
			value = hit.DefaultMaxTokens
		}
		out.MaxOutputTokens = value
	}
	if len(row.Params) > 0 {
		out.Params = append(LLMRequestParams(nil), row.Params...)
	}
	// The row's own default effort wins only when the params do not already
	// name one: an explicit reasoning.effort is a concrete choice for this
	// entry, and a row-level default is what fills its absence. A model
	// models.json describes offers the levels the catalog lists alone (owner
	// 2026-12-05): a stored default the catalog does not list for it is left
	// over from a hand-ticked list that rule retired, and is not sent.
	if effort := strings.TrimSpace(row.Caps.DefaultEffort); effort != "" && ReasoningEffort(out.Params) == "" &&
		rowDefaultEffortApplies(provider, model, row, effort) {
		out.Params = WithReasoningEffort(out.Params, effort)
	}
	return out
}

// rowDefaultEffortApplies reports whether a row's stored default effort is a
// level its model offers. The catalog decides for a model it describes; a row
// it does not describe, a sign-in-backed provider's row and a model only the
// built-in model table knows keep the user's assertion (owner 2026-11-19). A
// row that turned thinking off offers no level at all, whatever the catalog
// lists: the runtime sends none for it.
func rowDefaultEffortApplies(provider, model string, row LLMModelConfig, effort string) bool {
	if row.Caps.Reasoning != nil && !*row.Caps.Reasoning {
		return false
	}
	hit, ok := llm.LookupCatalogFor(provider, model, llm.JoinProviderModel(row.CatalogProvider, model))
	if !ok || !hit.CatalogHit() || llm.LoginBackedProvider(provider) {
		return true
	}
	levels, known := hit.ReasoningEfforts()
	return known && slices.Contains(levels, strings.ToLower(strings.TrimSpace(effort)))
}

// danglingModelRefWarned keys the warn-once for a default_model reference no
// row carries: a per-turn config read must not repeat the same line for every
// turn of every conversation.
var danglingModelRefWarned sync.Map

func warnDanglingModelRefOnce(agentName, ref string) {
	key := agentName + "\x00" + ref
	if _, loaded := danglingModelRefWarned.LoadOrStore(key, struct{}{}); loaded {
		return
	}
	// The reference names a row, never a key: nothing secret reaches the log.
	slog.Warn("default model reference names no configured model", "agent", agentName, "ref", ref)
}
