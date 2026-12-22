// Model catalog, display labels, and local install paths.
package llm

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
)

// Limits holds the token limits for a single model. A zero field means the
// underlying database did not specify that limit.
type Limits struct {
	// Context is the total context-window size in tokens.
	Context int
	// Input is the maximum input (prompt) tokens. Often absent (0).
	Input int
	// Output is the maximum output (completion) tokens.
	Output int
}

// ReasoningOption is one reasoning_options description a catalog entry carries.
// Type names the shape of the choice — "effort" (discrete levels in Values),
// "toggle" (reasons or does not), "budget_tokens" (a token range in Min/Max) —
// and a model can carry several at once.
type ReasoningOption struct {
	Type   string   `json:"type"`
	Values []string `json:"values,omitempty"`
	Min    int      `json:"min,omitempty"`
	Max    int      `json:"max,omitempty"`
}

// Hit holds model capability data from the catalog.
type Hit struct {
	CatalogID           string `json:"catalog_id,omitempty"`
	CompHash            string `json:"comp_hash,omitempty"`
	ContextWindow       int64  `json:"context_window,omitempty"`
	InputTokenLimit     int64  `json:"input_token_limit,omitempty"`
	DefaultMaxTokens    int64  `json:"default_max_tokens,omitempty"`
	CanReason           bool   `json:"can_reason,omitempty"`
	SupportsAttachments bool   `json:"supports_attachments,omitempty"`
	// SupportsImage is the catalog's modalities.input containing "image". It
	// is the answer the form echo, the model list and the model picker read;
	// SupportsAttachments stays the gate the runtime applies before an image
	// is actually handed to a request.
	SupportsImage bool `json:"supports_image,omitempty"`
	// SupportsPDF, SupportsVideo and SupportsAudio are the catalog's
	// modalities.input, the same facts as SupportsAttachments for the three
	// non-image kinds (a configured row's own switches lay over them).
	SupportsPDF   bool `json:"supports_pdf,omitempty"`
	SupportsVideo bool `json:"supports_video,omitempty"`
	SupportsAudio bool `json:"supports_audio,omitempty"`
	// Kind is the catalog's model type when it is not a chat model ("image",
	// "speech", "embedding", "decision", …), "" for chat models.
	Kind string `json:"kind,omitempty"`
	// Status is the catalog's lifecycle marker — "deprecated" for a model the
	// upstream has retired, "" when the entry names none.
	Status string `json:"status,omitempty"`
	// ReasoningOptions and ReasoningKnown carry the entry's reasoning_options
	// as written. ReasoningKnown is false when the entry has no such field at
	// all — different data from a field that is present and empty.
	ReasoningOptions []ReasoningOption `json:"reasoning_options,omitempty"`
	ReasoningKnown   bool              `json:"reasoning_known,omitempty"`
	// BuiltinTable marks an answer that came from the built-in model table
	// (SetBuiltinModels: volcengine, byteplus), not from models.json. The table
	// is capability data for providers the file has no rows for; it is not the
	// catalog, and nothing serializes it.
	BuiltinTable bool `json:"-"`
}

// CatalogHit reports that models.json describes this model. Its thinking
// levels are then the catalog's alone, whatever a configured row stored
// (owner 2026-12-05); a model only the built-in table knows, or no entry at
// all, takes its levels from the row.
func (h Hit) CatalogHit() bool { return h.CatalogID != "" && !h.BuiltinTable }

// Model is a full model entry in the catalog.
type Model struct {
	ID                  string `json:"id"`
	Name                string `json:"name"`
	Provider            string `json:"provider"`
	APIModel            string `json:"api_model"`
	CompHash            string `json:"comp_hash,omitempty"`
	ContextWindow       int64  `json:"context_window"`
	InputTokenLimit     int64  `json:"input_token_limit,omitempty"`
	DefaultMaxTokens    int64  `json:"default_max_tokens"`
	CanReason           bool   `json:"can_reason"`
	SupportsAttachments bool   `json:"supports_attachments"`
	// SupportsImage is modalities.input containing "image"; see Hit.
	SupportsImage bool `json:"supports_image"`
	// SupportsPDF, SupportsVideo and SupportsAudio are modalities.input; see Hit.
	SupportsPDF   bool `json:"supports_pdf"`
	SupportsVideo bool `json:"supports_video"`
	SupportsAudio bool `json:"supports_audio"`
	// Kind is the catalog's model type when it is not a chat model, "" for
	// chat models. Chat() is the predicate to ask.
	Kind string `json:"kind,omitempty"`
	// Status is the catalog's lifecycle marker; see Hit.
	Status string `json:"status,omitempty"`
	// ReasoningOptions and ReasoningKnown carry the entry's reasoning_options
	// as written; see Hit.
	ReasoningOptions []ReasoningOption `json:"reasoning_options,omitempty"`
	ReasoningKnown   bool              `json:"reasoning_known,omitempty"`
}

// Chat reports whether the catalog entry is a chat model. A non-empty Kind
// names what the model is instead (image, speech, transcription, embedding,
// reranking, decision, realtime, video), and such an entry is reference data
// for a picker that offers chat models — never a choice.
func (m Model) Chat() bool { return strings.TrimSpace(m.Kind) == "" }

// reasoningEffortLevels is the closed set of levels a reasoning_options
// description may name. The catalog is third-party data, so a level outside the
// set is dropped here rather than reaching a surface that cannot send it.
var reasoningEffortLevels = map[string]bool{
	"none":    true,
	"minimal": true,
	"low":     true,
	"medium":  true,
	"high":    true,
	"xhigh":   true,
	"max":     true,
}

// ReasoningEfforts returns the discrete thinking levels this entry's
// reasoning_options name, in file order, de-duplicated, and restricted to
// levels this build knows how to send. known is false when the entry carries
// no reasoning_options field at all; known with no levels means the model
// reasons with nothing to pick between (a toggle or a token budget alone); a
// toggle beside levels is the off switch and puts none first.
func (m Model) ReasoningEfforts() ([]string, bool) {
	return effortsFromOptions(m.ReasoningOptions, m.ReasoningKnown)
}

// ReasoningEfforts is Model.ReasoningEfforts for a lookup hit.
func (h Hit) ReasoningEfforts() ([]string, bool) {
	return effortsFromOptions(h.ReasoningOptions, h.ReasoningKnown)
}

// effortsFromOptions lists the discrete levels an entry's reasoning_options
// name, in file order, de-duplicated, and restricted to levels this build
// knows how to send. A toggle (reasons or does not) beside levels is the off
// switch: it puts "none" first, the way a vendor that names none in its
// values declares the same thing (owner 2026-12-06). A toggle with nothing to
// switch between adds no level: the entry stays "known, no levels".
func effortsFromOptions(options []ReasoningOption, known bool) ([]string, bool) {
	if !known {
		return nil, false
	}
	var out []string
	seen := make(map[string]bool, len(options))
	toggle := false
	for _, option := range options {
		switch strings.ToLower(strings.TrimSpace(option.Type)) {
		case "toggle":
			toggle = true
		case "effort":
			for _, value := range option.Values {
				level := strings.ToLower(strings.TrimSpace(value))
				if level == "" || !reasoningEffortLevels[level] || seen[level] {
					continue
				}
				seen[level] = true
				out = append(out, level)
			}
		}
	}
	if toggle && len(out) > 0 && !seen["none"] {
		out = append([]string{"none"}, out...)
	}
	return out, true
}

// Limits reconstructs the catalog Limits view for this global lookup hit.
func (h Hit) Limits() Limits {
	return Limits{Context: int(h.ContextWindow), Input: int(h.InputTokenLimit), Output: int(h.DefaultMaxTokens)}
}

// EffectiveOutputReserve returns the number of tokens to reserve for model
// output, falling back to a fraction of the context window when the database
// omits an explicit output limit.
func (l Limits) EffectiveOutputReserve() int {
	if l.Output > 0 {
		return l.Output
	}
	if l.Context > 0 {
		return l.Context / 6
	}
	return 0
}

// EffectiveInputLimit returns the usable input budget: the explicit input
// limit when present, otherwise the full context window for compatibility with
// older catalog entries that only specify context/output.
func (l Limits) EffectiveInputLimit() int {
	if l.Input > 0 {
		return l.Input
	}
	if l.Context > 0 {
		return l.Context
	}
	return 0
}

// Catalog is an immutable lookup table from model id to Limits and Model.
type Catalog struct {
	byID     map[string]Limits
	bySuffix map[string]Limits // segment after the last '/', lowercased; unambiguous only
	models   map[string]Model  // full model info by id
	// home is what <home>/models.json states, by lowercased key, exactly as
	// written. The tables above hold the two files already layered, which
	// cannot say which value came from the home file — and that is the layer a
	// lookup lays on last, over a configured row's own caps (owner 2026-12-13).
	// nil when no home file was read.
	home map[string]rawEntry
}

type rawEntry struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	CompHash string `json:"comp_hash"`
	// Attachment and Reasoning are pointers so a home row that states false
	// and one that says nothing stay distinguishable: a stated value is the
	// row's override, an absent one leaves the shipped row's in place.
	Attachment *bool `json:"attachment"`
	Reasoning  *bool `json:"reasoning"`
	// Type is the catalog's non-chat model type; absent for chat models.
	Type string `json:"type"`
	// Status is the upstream lifecycle marker ("deprecated" for a retired
	// model); absent when the catalog names none.
	Status string `json:"status"`
	// Modalities is which kinds of input and output the model takes. The
	// input list is where the three non-image kinds are stated ("pdf",
	// "video", "audio" beside "text" and "image").
	Modalities struct {
		Input []string `json:"input"`
	} `json:"modalities"`
	// ReasoningOptions is a pointer so "the field is absent" and "the field is
	// an empty array" stay distinguishable: an empty array is a model that
	// reasons with no discrete level, an absent field is a model the catalog
	// says nothing about.
	ReasoningOptions *[]ReasoningOption `json:"reasoning_options"`
	Limit            struct {
		Context int `json:"context"`
		Input   int `json:"input"`
		Output  int `json:"output"`
	} `json:"limit"`
}

// Parse builds a Catalog from raw models.json bytes.
func Parse(data []byte) (*Catalog, error) {
	raw, err := parseRaw(data)
	if err != nil {
		return nil, err
	}
	return buildCatalog(raw, nil), nil
}

// parseRaw unmarshals one models.json document into the entry map the catalog
// is built from. It is separate from buildCatalog so the shipped file and the
// home supplement merge as raw entries before either becomes a catalog.
func parseRaw(data []byte) (map[string]rawEntry, error) {
	var raw map[string]rawEntry
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("modelcatalog: parse: %w", err)
	}
	return raw, nil
}

// buildCatalog turns merged raw entries into the lookup tables. home is what
// the home file states per key (see mergeSupplement), kept beside the merged
// entries so a lookup can still lay it over a configured row's own caps.
func buildCatalog(raw, home map[string]rawEntry) *Catalog {
	c := &Catalog{
		byID:     make(map[string]Limits, len(raw)),
		bySuffix: make(map[string]Limits, len(raw)),
		models:   make(map[string]Model, len(raw)),
		home:     home,
	}
	suffixSeen := make(map[string]int, len(raw))
	for id, e := range raw {
		lim := Limits{Context: e.Limit.Context, Input: e.Limit.Input, Output: e.Limit.Output}
		lowerID := strings.ToLower(strings.TrimSpace(id))
		c.byID[lowerID] = lim
		if seg := lastSegment(id); seg != "" {
			suffixSeen[seg]++
			c.bySuffix[seg] = lim
		}
		// Extract provider and API model from id (e.g., "deepseek/deepseek-v4-flash")
		provider, apiModel := "", ""
		if slash := strings.LastIndex(id, "/"); slash >= 0 {
			provider, apiModel = id[:slash], id[slash+1:]
		}
		inputModalities := modalitySet(e.Modalities.Input)
		attachment, reasoning := false, false
		if e.Attachment != nil {
			attachment = *e.Attachment
		}
		if e.Reasoning != nil {
			reasoning = *e.Reasoning
		}
		model := Model{
			ID:                  e.ID,
			Name:                e.Name,
			Provider:            provider,
			APIModel:            apiModel,
			CompHash:            strings.TrimSpace(e.CompHash),
			ContextWindow:       int64(e.Limit.Context),
			InputTokenLimit:     int64(e.Limit.Input),
			DefaultMaxTokens:    int64(e.Limit.Output),
			CanReason:           reasoning,
			SupportsAttachments: attachment,
			SupportsImage:       inputModalities[string(ModalityImage)],
			SupportsPDF:         inputModalities[string(ModalityPDF)],
			SupportsVideo:       inputModalities[string(ModalityVideo)],
			SupportsAudio:       inputModalities[string(ModalityAudio)],
			Kind:                strings.TrimSpace(e.Type),
			Status:              strings.TrimSpace(e.Status),
		}
		if e.ReasoningOptions != nil {
			model.ReasoningKnown = true
			model.ReasoningOptions = append([]ReasoningOption(nil), (*e.ReasoningOptions)...)
		}
		c.models[lowerID] = model
	}
	// Drop ambiguous suffixes (same short name across providers).
	for seg, n := range suffixSeen {
		if n > 1 {
			delete(c.bySuffix, seg)
		}
	}
	return c
}

// errNoCatalog reports that this build has no catalog to load at all. It is
// the one failure Resolve rewords: every other failure is about a file that IS
// there, and its own error — which names the file and the offending byte — is
// more useful than "not found".
var errNoCatalog = errors.New("modelcatalog: no catalog")

// errModelDataNotFound is what a surface may show when this build ships no
// catalog: one sentence, no machine layout (owner 2026-11-07).
var errModelDataNotFound = errors.New("model data not found; reinstall forebrain")

// Load reads the model catalog this build ships from basePath. There is one
// file and one layer: models.json beside the binary, exactly as the build
// carries it. A configured row's own overrides are a separate layer that
// Lookup applies, not a second document. A missing base is errNoCatalog rather
// than an empty catalog, because "this build carries no data" is a state the
// caller has to be able to name.
//
// A home models.json is not part of this file; ResolveFor is the entry point
// that layers it on (owner 2026-11-16), and Load stays "the shipped file
// only".
func Load(basePath string) (*Catalog, error) {
	return LoadWithSupplement(basePath, "")
}

// LoadWithSupplement reads the shipped catalog from basePath and layers the
// rows of supplementPath — <home>/models.json — onto it. The home file is the
// one a person hand-edits to override default values, so it is the top layer
// (owner 2026-12-13): a key only it names joins the catalog whole, and a key
// both files name takes every value the home row states, the shipped row's
// filling in what the home row leaves out. It used to rank below the shipped
// file (owner 2026-11-16), so a window a person corrected there never took
// effect.
//
// The two files fail differently on purpose. A missing or broken base is the
// build's problem: errNoCatalog for a missing file, the parse error naming the
// byte for a broken one. A broken supplement is a hand-edited file in someone's
// home, so it is logged and the shipped catalog answers alone — it must not be
// able to take the whole catalog down.
func LoadWithSupplement(basePath, supplementPath string) (*Catalog, error) {
	baseData, err := readOptionalFile(basePath)
	if err != nil {
		return nil, err
	}
	if baseData == nil {
		return nil, fmt.Errorf("%w at %s", errNoCatalog, basePath)
	}
	base, err := parseRaw(baseData)
	if err != nil {
		// The file is in the build, so a parse failure is a defect in the
		// data: the error names the path and the byte, never "not found".
		return nil, fmt.Errorf("%s: %w", basePath, err)
	}
	supplementData, err := readOptionalFile(supplementPath)
	if err != nil {
		return nil, err
	}
	var home map[string]rawEntry
	if supplementData != nil {
		supplement, err := parseRaw(supplementData)
		if err != nil {
			slog.Warn("home model data ignored", "path", supplementPath, "err", err)
		} else {
			home = mergeSupplement(base, supplement)
		}
	}
	return buildCatalog(base, home), nil
}

// mergeSupplement layers the home rows over the shipped base and returns what
// the home file states, keyed the way lookups key an id. A key only the home
// file names joins the base whole. A key both name takes every value the home
// row states (owner 2026-12-13: the home file is what a person hand-edits to
// override a default); the returned copy stays the row as written, so a lookup
// can lay it over a configured row's own caps as well. Keys are compared the
// way lookups compare them (lowercased, trimmed), and the first row that names
// a key is the one that counts, so the result does not depend on map iteration
// order.
func mergeSupplement(base, supplement map[string]rawEntry) map[string]rawEntry {
	home := make(map[string]rawEntry, len(supplement))
	baseByKey := make(map[string]string, len(base))
	for id := range base {
		baseByKey[strings.ToLower(strings.TrimSpace(id))] = id
	}
	for id, entry := range supplement {
		key := strings.ToLower(strings.TrimSpace(id))
		if key == "" {
			continue
		}
		if _, seen := home[key]; seen {
			continue
		}
		home[key] = entry
		if baseID, exists := baseByKey[key]; exists {
			base[baseID] = overlayEntry(base[baseID], entry)
			continue
		}
		base[id] = entry
	}
	return home
}

// overlayEntry lays a home row over a shipped row for a key both files name:
// every value the home row states replaces the shipped row's, and a value it
// leaves out keeps it. A person correcting one window does not lose the rest
// of what the build knows about the model.
func overlayEntry(base, home rawEntry) rawEntry {
	if strings.TrimSpace(home.Name) != "" {
		base.Name = home.Name
	}
	if strings.TrimSpace(home.CompHash) != "" {
		base.CompHash = home.CompHash
	}
	if home.Attachment != nil {
		base.Attachment = home.Attachment
	}
	if home.Reasoning != nil {
		base.Reasoning = home.Reasoning
	}
	if strings.TrimSpace(home.Type) != "" {
		base.Type = home.Type
	}
	if strings.TrimSpace(home.Status) != "" {
		base.Status = home.Status
	}
	if len(home.Modalities.Input) > 0 {
		base.Modalities = home.Modalities
	}
	if home.ReasoningOptions != nil {
		base.ReasoningOptions = home.ReasoningOptions
	}
	if home.Limit.Context > 0 {
		base.Limit.Context = home.Limit.Context
	}
	if home.Limit.Input > 0 {
		base.Limit.Input = home.Limit.Input
	}
	if home.Limit.Output > 0 {
		base.Limit.Output = home.Limit.Output
	}
	return base
}

// readOptionalFile reads path, reporting nil bytes when it does not exist.
func readOptionalFile(path string) ([]byte, error) {
	if strings.TrimSpace(path) == "" {
		return nil, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("modelcatalog: load %q: %w", path, err)
	}
	return data, nil
}

// Lookup returns the limits for a model id. It matches exactly (case
// insensitive) first, then falls back to the unambiguous short name after the
// last '/'. Returns ok=false when the model is unknown or the catalog is nil.
func (c *Catalog) Lookup(model string) (Limits, bool) {
	if c == nil {
		return Limits{}, false
	}
	key := strings.ToLower(strings.TrimSpace(model))
	if key == "" {
		return Limits{}, false
	}
	if lim, ok := c.byID[key]; ok {
		return lim, true
	}
	if seg := lastSegment(key); seg != "" {
		if lim, ok := c.bySuffix[seg]; ok {
			return lim, true
		}
	}
	return Limits{}, false
}

// LookupModel returns the full model entry for a model id.
func (c *Catalog) LookupModel(model string) (Model, bool) {
	if c == nil {
		return Model{}, false
	}
	key := strings.ToLower(strings.TrimSpace(model))
	if key == "" {
		return Model{}, false
	}
	if m, ok := c.models[key]; ok {
		return m, true
	}
	if seg := lastSegment(key); seg != "" {
		// A bare model name several ids share resolves to the first id in sorted
		// order: the answer has to be stable run to run, and map iteration is not
		// (the suffix table drops ambiguous names, LookupModel must still answer
		// one — a custom model typed in is named this way).
		matches := make([]string, 0, 2)
		for id := range c.models {
			if lastSegment(id) == seg {
				matches = append(matches, id)
			}
		}
		if len(matches) > 0 {
			sort.Strings(matches)
			return c.models[matches[0]], true
		}
	}
	return Model{}, false
}

// LookupContaining returns the entry a custom model's typed-in name names when
// no key is it: the first id in sorted order that contains the name, so a user
// typing "qwen4-max-preview" gets the entry the catalog files under
// "alibaba/qwen4-max-preview". The exact key still wins, and the first-in-
// sorted-order tie-break is the same determinism LookupModel's short-name rule
// gives (map iteration order is not stable run to run).
func (c *Catalog) LookupContaining(model string) (Model, bool) {
	if c == nil {
		return Model{}, false
	}
	needle := strings.ToLower(strings.TrimSpace(model))
	if needle == "" {
		return Model{}, false
	}
	if m, ok := c.models[needle]; ok {
		return m, true
	}
	matches := make([]string, 0, 2)
	for id := range c.models {
		if strings.Contains(id, needle) {
			matches = append(matches, id)
		}
	}
	if len(matches) == 0 {
		return Model{}, false
	}
	sort.Strings(matches)
	return c.models[matches[0]], true
}

// AllModels returns all models in the catalog.
func (c *Catalog) AllModels() []Model {
	if c == nil {
		return nil
	}
	out := make([]Model, 0, len(c.models))
	for _, m := range c.models {
		out = append(out, m)
	}
	return out
}

// HasProvider reports whether the catalog contains any model for the given
// provider prefix (case-insensitive).
func (c *Catalog) HasProvider(provider string) bool {
	if c == nil {
		return false
	}
	prefix := strings.ToLower(strings.TrimSpace(provider)) + "/"
	for id := range c.models {
		if strings.HasPrefix(id, prefix) {
			return true
		}
	}
	return false
}

// JoinProviderModel builds a models.json lookup key from a provider and api
// model id, e.g. ("anthropic","claude-opus-4-5") -> "anthropic/claude-opus-4-5".
// When the provider is empty it returns the model alone (the short-name
// fallback in Lookup still applies).
func JoinProviderModel(provider, model string) string {
	model = strings.TrimSpace(model)
	provider = strings.TrimSpace(provider)
	if model == "" {
		return ""
	}
	if provider == "" {
		return model
	}
	return provider + "/" + model
}

func lastSegment(id string) string {
	id = strings.ToLower(strings.TrimSpace(id))
	if id == "" {
		return ""
	}
	if i := strings.LastIndex(id, "/"); i >= 0 && i+1 < len(id) {
		return id[i+1:]
	}
	return id
}

// Resolve loads the model catalog for a caller with no home at hand: the
// shipped file alone, exactly as it was built. Surfaces start their catalog
// through ResolveFor, which is this plus the home supplement.
//
// Only "there is no catalog anywhere" is reworded to the sentence a surface
// may show. Every other failure is returned as it came: a catalog the build
// shipped broken has to report the byte that broke, not look like a missing
// file.
func Resolve() (*Catalog, error) {
	return ResolveFor("")
}

// ResolveFor loads the catalog the runtime answers from: the shipped
// models.json beside the binary (see shippedCatalogPath), layered with
// <home>/models.json — the file a person hand-edits to override default
// values, which therefore outranks the shipped file and every configured row's
// own caps (owner 2026-12-13; LoadWithSupplement holds the merge and Lookup
// the layers). An empty home reads the shipped file alone. The result is cached
// per pair of paths and file contents, so replacing either file takes effect on
// the next resolve.
func ResolveFor(home string) (*Catalog, error) {
	basePath := shippedCatalogPath()
	supplementPath := ""
	if h := strings.TrimSpace(home); h != "" {
		supplementPath = filepath.Join(h, "models.json")
	}
	cat, err := loadCached(basePath, supplementPath)
	if err == nil {
		return cat, nil
	}
	if errors.Is(err, errNoCatalog) {
		// The path is for the debug log; the error is what a surface may show.
		slog.Debug("model data not found", "path", basePath)
		return nil, errModelDataNotFound
	}
	return nil, err
}

// shippedCatalogPath is the models.json that ships beside the binary (or is
// named by FOREBRAIN_ASSETS_DIR). Empty when there is no asset directory to
// resolve.
func shippedCatalogPath() string {
	dir, err := AssetsDir()
	if err != nil || strings.TrimSpace(dir) == "" {
		return ""
	}
	return filepath.Join(dir, "models.json")
}

var (
	cacheMu     sync.Mutex
	cache       = map[string]*Catalog{}
	globalCat   *Catalog
	globalCatMu sync.RWMutex
)

func loadCached(basePath, supplementPath string) (*Catalog, error) {
	base := absolutePath(basePath)
	supplement := absolutePath(supplementPath)
	// Both files are in the key: a supplement that changed has to rebuild the
	// catalog even when the shipped file beside the binary did not.
	key := base + "\x00" + fileDigest(basePath) + "\x00" + supplement + "\x00" + fileDigest(supplementPath)
	cacheMu.Lock()
	defer cacheMu.Unlock()
	if c, ok := cache[key]; ok {
		return c, nil
	}
	c, err := LoadWithSupplement(basePath, supplementPath)
	if err != nil {
		return nil, err
	}
	cache[key] = c
	return c, nil
}

func absolutePath(path string) string {
	if strings.TrimSpace(path) == "" {
		return ""
	}
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return path
}

// fileDigest is the content digest the catalog cache key carries, so a catalog
// file that was replaced (a new build installed beside a running binary) is
// re-read instead of answering from a stale cache. "" means the file is absent.
func fileDigest(path string) string {
	if strings.TrimSpace(path) == "" {
		return ""
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// InitGlobalCatalog initializes the global catalog from the models.json beside
// the binary, layered with <home>/models.json (owner 2026-12-13). Every process
// on this build shares the shipped bytes; the home file is what a person
// hand-edits to override them, and a build with no catalog is a warning its
// caller logs — not a catalog this process can download or invent. It runs
// once per process: a home file edited while forebrain runs is read by the
// next start.
func InitGlobalCatalog(home string) error {
	cat, err := ResolveFor(home)
	if err != nil {
		return err
	}
	globalCatMu.Lock()
	globalCat = cat
	globalCatMu.Unlock()
	return nil
}

// currentCatalog is the global catalog, read under its lock.
func currentCatalog() *Catalog {
	globalCatMu.RLock()
	defer globalCatMu.RUnlock()
	return globalCat
}

// Lookup returns the model entry for a (provider, apiModel) pair using the global catalog.
// The global catalog is initialized by InitGlobalCatalog at startup.
//
// Four layers answer, in order. The catalog (models.json) is the base; the
// built-in model table covers providers it has no rows for (volcengine,
// byteplus) and ranks below it; a configured row's own overrides win over
// both; and the home file's row for the model wins over all three (owner
// 2026-12-13: <home>/models.json is the file a person hand-edits to override
// default values).
//
// A caller that knows only the pair gets a row's overrides only when exactly
// one configured row names that pair: with several rows naming it, none of
// them is "the" answer, so the catalog's values stand alone. Callers that know
// the row use LookupRow. A custom model the catalog does not list borrows the capabilities of
// the catalog entry its name happens to be (a user typing "openai/gpt-4o"
// gets gpt-4o's context window), and a custom model that matches nothing has
// no entry at all.
func Lookup(provider, apiModel string) (Hit, bool) {
	override, found := modelOverrideForPair(provider, apiModel)
	// The pair's row lays its capabilities over the pair's own catalog entry:
	// which entry a catalog key names is the row's to say, so a caller that
	// knows only the pair keeps the name rule's pick.
	override.CatalogKey = ""
	return answerFor(provider, apiModel, override, found)
}

// answerFor is the one lookup every reader gets a model's answer from, in the
// order the layers rank: the catalog entry for the pair — or for the catalog
// key the row names — with the row's own capabilities laid over it, and the
// home file's rows over both. found says override is a configured row's, which
// by itself makes the model a hit.
func answerFor(provider, apiModel string, override ModelOverride, found bool) (Hit, bool) {
	hit, ok := LookupCatalogFor(provider, apiModel, override.CatalogKey)
	if found {
		hit, ok = applyModelOverride(provider, hit, override), true
	}
	return currentCatalog().overlayHome(provider, apiModel, hit, ok)
}

// LookupRow is Lookup for a caller that knows which configured row it asks
// about (owner 2026-11-10). Two rows may name the same provider/model and carry
// different capabilities, so the row — not the pair — is the identity: the
// catalog's entry for the pair, with that row's own overrides laid over it,
// and the home file's row over both. rowID "" behaves like Lookup.
func LookupRow(rowID, provider, apiModel string) (Hit, bool) {
	override, found := modelOverrideForRow(strings.TrimSpace(rowID), provider, apiModel)
	return answerFor(provider, apiModel, override, found)
}

// LookupCatalogFor is LookupCatalog for a row that names the catalog entry its
// data lives under (a custom model's provider, owner 2026-11-16). catalogKey is
// a "provider/model" key: when it names one, that key answers instead of the
// row's own pair, so "qwen4-max-preview" under catalogKey
// "alibaba/qwen4-max-preview" reads that entry exactly rather than through the
// name-matching fallbacks. The home file's row for the row's own pair still
// lays over that answer. An empty or unusable key asks the row's own pair.
func LookupCatalogFor(provider, apiModel, catalogKey string) (Hit, bool) {
	if key := strings.TrimSpace(catalogKey); key != "" {
		if i := strings.Index(key, "/"); i > 0 && i+1 < len(key) {
			hit, ok := LookupCatalog(key[:i], key[i+1:])
			return currentCatalog().overlayHome(provider, apiModel, hit, ok)
		}
	}
	return LookupCatalog(provider, apiModel)
}

// LookupCatalog is Lookup without the configured-row override layer: the
// catalog, the built-in model table, the entry a custom model's name borrows,
// and the home file's rows over them. A surface asking what a model can do
// *by default* reads this — the models page compares a row's overrides against
// these values, so an override of the row being edited must not become part of
// the answer (plan 265). Wherever the home file states a value, that value is
// the default (owner 2026-12-13).
func LookupCatalog(provider, apiModel string) (Hit, bool) {
	cat := currentCatalog()
	key := JoinProviderModel(provider, apiModel)
	var hit Hit
	ok := false
	if cat != nil {
		if m, found := cat.LookupModel(key); found {
			hit, ok = hitFromModel(m), true
		}
	}
	if !ok {
		if m, found := builtinModel(provider, apiModel); found {
			hit, ok = hitFromModel(m), true
			hit.BuiltinTable = true
		}
	}
	// A custom model is a name the user typed, so the catalog is asked again
	// with the name alone: the exact key first, then the unambiguous short
	// name, then the first id that contains it (a bare "qwen4-max-preview"
	// borrows the row filed under "alibaba/qwen4-max-preview").
	if !ok && cat != nil && strings.EqualFold(strings.TrimSpace(provider), customModelProvider) {
		if m, found := cat.LookupModel(apiModel); found {
			hit, ok = hitFromModel(m), true
		} else if m, found := cat.LookupContaining(apiModel); found {
			hit, ok = hitFromModel(m), true
		}
	}
	return cat.overlayHome(provider, apiModel, hit, ok)
}

// overlayHome lays the home file's rows over a lookup's answer (owner
// 2026-12-13). Two home rows can name the model asked about, and the more
// specific one is laid on last: the home row of the entry the lookup resolved
// to, then the home row keyed by the row's own provider/model — the name a
// person reads and writes, which a row whose catalog provider points elsewhere
// (a Start Plan row filed under zhipuai) never asks the catalog for. The home
// row alone is enough to answer for a model nothing else describes.
func (c *Catalog) overlayHome(provider, apiModel string, hit Hit, ok bool) (Hit, bool) {
	if hit.CatalogID != "" && !hit.BuiltinTable {
		if e, found := c.homeRow(hit.CatalogID); found {
			hit = hit.withHome(e)
		}
	}
	own := JoinProviderModel(provider, apiModel)
	if e, found := c.homeRow(own); found && !strings.EqualFold(strings.TrimSpace(own), strings.TrimSpace(hit.CatalogID)) {
		hit = hit.withHome(e)
		if hit.CatalogID == "" {
			hit.CatalogID = strings.TrimSpace(e.ID)
		}
		ok = true
	}
	return hit, ok
}

// homeRow is the home row keyed exactly like key — an entry's id, or a
// provider/model — compared the way lookups compare ids.
func (c *Catalog) homeRow(key string) (rawEntry, bool) {
	if c == nil || len(c.home) == 0 {
		return rawEntry{}, false
	}
	e, found := c.home[strings.ToLower(strings.TrimSpace(key))]
	return e, found
}

// HomeOverride is what <home>/models.json states for a model, in the shape a
// lookup layers (owner 2026-12-13): the home row keyed by catalogKey — the
// entry a row's data lives under — and, more specific, the one keyed by the
// model's own provider/model. A nil field is one the home file says nothing
// about, so whatever another source answers for it stands: a sign-in's
// listing, a configured row, the shipped catalog. A surface reads it to show
// what is in force without saying that a file replaced anything. Efforts
// carries the levels the home row names, without 「none」, which is
// ReasoningOff.
func HomeOverride(provider, apiModel, catalogKey string) ModelOverride {
	cat := currentCatalog()
	var out ModelOverride
	if e, found := cat.homeRow(catalogKey); found {
		out.withHomeRow(e)
	}
	own := JoinProviderModel(provider, apiModel)
	if !strings.EqualFold(strings.TrimSpace(own), strings.TrimSpace(catalogKey)) {
		if e, found := cat.homeRow(own); found {
			out.withHomeRow(e)
		}
	}
	return out
}

// withHomeRow adds what one home row states to the override: a field the row
// states is set, one it leaves out stays nil.
func (o *ModelOverride) withHomeRow(e rawEntry) {
	if e.Limit.Context > 0 {
		window := int64(e.Limit.Context)
		o.ContextWindow = &window
	}
	if e.Limit.Output > 0 {
		output := int64(e.Limit.Output)
		o.MaxOutput = &output
	}
	if e.Attachment != nil {
		o.SupportsImages = e.Attachment
	}
	if e.Reasoning != nil {
		o.CanReason = e.Reasoning
	}
	if input := modalitySet(e.Modalities.Input); len(input) > 0 {
		image, pdf := input[string(ModalityImage)], input[string(ModalityPDF)]
		video, audio := input[string(ModalityVideo)], input[string(ModalityAudio)]
		o.SupportsImages, o.SupportsPDF, o.SupportsVideo, o.SupportsAudio = &image, &pdf, &video, &audio
	}
	if e.ReasoningOptions != nil {
		levels, _ := effortsFromOptions(*e.ReasoningOptions, true)
		// The row's options are the whole answer about levels, the way
		// Hit.withHome replaces them: an off switch an earlier row named is
		// not this row's.
		o.Efforts, o.ReasoningOff = make([]string, 0, len(levels)), nil
		for _, level := range levels {
			if level == "none" {
				off := true
				o.ReasoningOff = &off
				continue
			}
			o.Efforts = append(o.Efforts, level)
		}
	}
}

// withHome lays what one home row states over a lookup hit: a value the row
// states replaces the hit's, a value it leaves out keeps it — the field-by-
// field rule overlayEntry applies to a shipped row, read onto the answer a
// lookup has already assembled.
func (h Hit) withHome(e rawEntry) Hit {
	if e.Limit.Context > 0 {
		h.ContextWindow = int64(e.Limit.Context)
	}
	if e.Limit.Input > 0 {
		h.InputTokenLimit = int64(e.Limit.Input)
	}
	if e.Limit.Output > 0 {
		h.DefaultMaxTokens = int64(e.Limit.Output)
	}
	if e.Attachment != nil {
		h.SupportsAttachments = *e.Attachment
	}
	if e.Reasoning != nil {
		h.CanReason = *e.Reasoning
	}
	if input := modalitySet(e.Modalities.Input); len(input) > 0 {
		h.SupportsImage = input[string(ModalityImage)]
		h.SupportsPDF = input[string(ModalityPDF)]
		h.SupportsVideo = input[string(ModalityVideo)]
		h.SupportsAudio = input[string(ModalityAudio)]
	}
	if e.ReasoningOptions != nil {
		h.ReasoningOptions = append([]ReasoningOption(nil), (*e.ReasoningOptions)...)
		h.ReasoningKnown = true
	}
	if hash := strings.TrimSpace(e.CompHash); hash != "" {
		h.CompHash = hash
	}
	if kind := strings.TrimSpace(e.Type); kind != "" {
		h.Kind = kind
	}
	if status := strings.TrimSpace(e.Status); status != "" {
		h.Status = status
	}
	return h
}

func hitFromModel(m Model) Hit {
	return Hit{
		CatalogID:           m.ID,
		CompHash:            m.CompHash,
		ContextWindow:       m.ContextWindow,
		InputTokenLimit:     m.InputTokenLimit,
		DefaultMaxTokens:    m.DefaultMaxTokens,
		CanReason:           m.CanReason,
		SupportsAttachments: m.SupportsAttachments,
		SupportsImage:       m.SupportsImage,
		SupportsPDF:         m.SupportsPDF,
		SupportsVideo:       m.SupportsVideo,
		SupportsAudio:       m.SupportsAudio,
		Kind:                m.Kind,
		Status:              m.Status,
		ReasoningOptions:    m.ReasoningOptions,
		ReasoningKnown:      m.ReasoningKnown,
	}
}

// customModelProvider is pkg/config's CustomProvider, restated here because
// llm sits below it and may not import it. pkg/process's
// TestCustomProviderIDsAgree pins the two spellings together.
const customModelProvider = "custom"

// ModelOverride is one configured row's capability overrides (the
// fb_llm_models cap_* columns). A nil pointer, a nil slice or "" leaves the
// catalog's value.
type ModelOverride struct {
	SupportsImages, SupportsPDF, SupportsVideo, SupportsAudio, CanReason, ReasoningOff *bool
	// Efforts replaces the levels a model offers when non-nil — a row the
	// catalog does not describe, or a login-backed provider's. PDF, Video and
	// Audio are what a model may be handed directly, read the same way the
	// image switch is: the row wins over the catalog.
	Efforts []string
	// ContextWindow and MaxOutput replace the windows the catalog carries;
	// MaxOutput is the row's own output limit.
	ContextWindow, MaxOutput *int64
	// CatalogKey names the catalog entry this row's data lives under, as a
	// "provider/model" key, for a row whose own pair the catalog does not
	// carry (a custom model whose official data is filed under another
	// provider, owner 2026-11-16). "" asks the row's own pair.
	CatalogKey string
}

var (
	overrideMu sync.RWMutex
	// overrides is what each configured row says about its own model, keyed by
	// the row id: the row is the identity, so two rows naming the same
	// provider/model keep their own capabilities (owner 2026-11-10).
	overrides map[string]ModelOverride
	// rowsByPair maps JoinProviderModel(provider, model) to the ids of the rows
	// that name it, so a caller that knows only the pair can find the row that
	// owns its overrides — and only when there is exactly one.
	rowsByPair map[string][]string

	builtinModelMu sync.RWMutex
	builtinModels  map[string][]Model
)

// SetModelOverrides installs the overrides the configured rows carry, keyed by
// row id, with pairOf naming each row's JoinProviderModel(provider, model).
// The process installs them every time it adopts a configuration; nil clears
// them.
func SetModelOverrides(byRow map[string]ModelOverride, pairOf map[string]string) {
	installed := make(map[string]ModelOverride, len(byRow))
	pairs := make(map[string][]string, len(byRow))
	for rawID, override := range byRow {
		id := strings.ToLower(strings.TrimSpace(rawID))
		if id == "" {
			continue
		}
		override.Efforts = append([]string(nil), override.Efforts...)
		installed[id] = override
		pair := strings.ToLower(strings.TrimSpace(pairOf[rawID]))
		if pair == "" {
			continue
		}
		pairs[pair] = append(pairs[pair], id)
	}
	overrideMu.Lock()
	overrides = installed
	rowsByPair = pairs
	overrideMu.Unlock()
}

// modelOverrideForRow is the override a lookup applies: the named row's own
// when a row is named, the pair's only row otherwise.
func modelOverrideForRow(rowID, provider, apiModel string) (ModelOverride, bool) {
	overrideMu.RLock()
	defer overrideMu.RUnlock()
	if len(overrides) == 0 {
		return ModelOverride{}, false
	}
	if id := strings.ToLower(strings.TrimSpace(rowID)); id != "" {
		o, ok := overrides[id]
		return o, ok
	}
	return overrideForPairLocked(provider, apiModel)
}

// modelOverrideForPair answers a caller that knows only the pair.
func modelOverrideForPair(provider, apiModel string) (ModelOverride, bool) {
	overrideMu.RLock()
	defer overrideMu.RUnlock()
	if len(overrides) == 0 {
		return ModelOverride{}, false
	}
	return overrideForPairLocked(provider, apiModel)
}

// overrideForPairLocked applies a row's overrides to a pair only when exactly
// one configured row names that pair.
func overrideForPairLocked(provider, apiModel string) (ModelOverride, bool) {
	pair := strings.ToLower(strings.TrimSpace(JoinProviderModel(provider, apiModel)))
	ids := rowsByPair[pair]
	if len(ids) != 1 {
		return ModelOverride{}, false
	}
	o, ok := overrides[ids[0]]
	return o, ok
}

// OverlayModelOverride lays one row's capabilities over a hit — the same
// projection applyModelOverride makes, exported for a caller that read the row
// live (a dispatch on a model the turn's configuration does not know yet, owner
// 2026-11-10). A field the row says nothing about keeps the hit's value. The
// home file's rows for (provider, apiModel) go over both, the way LookupRow
// lays them (owner 2026-12-13). provider is the row's own, not the catalog
// entry's it may borrow.
func OverlayModelOverride(provider, apiModel string, hit Hit, override ModelOverride) Hit {
	hit = applyModelOverride(provider, hit, override)
	hit, _ = currentCatalog().overlayHome(provider, apiModel, hit, true)
	return hit
}

// applyModelOverride lays one configured row's capabilities over a hit. A row
// that says nothing about a field leaves the catalog's value in place.
func applyModelOverride(provider string, hit Hit, override ModelOverride) Hit {
	if override.SupportsImages != nil {
		hit.SupportsAttachments = *override.SupportsImages
	}
	if override.SupportsPDF != nil {
		hit.SupportsPDF = *override.SupportsPDF
	}
	if override.SupportsVideo != nil {
		hit.SupportsVideo = *override.SupportsVideo
	}
	if override.SupportsAudio != nil {
		hit.SupportsAudio = *override.SupportsAudio
	}
	if override.CanReason != nil {
		hit.CanReason = *override.CanReason
	}
	if override.ContextWindow != nil {
		hit.ContextWindow = *override.ContextWindow
	}
	if override.MaxOutput != nil {
		hit.DefaultMaxTokens = *override.MaxOutput
	}
	// A model models.json describes offers its levels alone, whatever the row
	// stored (owner 2026-12-05). The row's own levels and off switch answer a
	// login-backed provider and a model the catalog does not describe; on a
	// catalog hit they used to come back as a level the form no longer shows,
	// or a 「关闭」 the catalog never declared.
	if hit.CatalogHit() && !LoginBackedProvider(provider) {
		override.Efforts, override.ReasoningOff = nil, nil
	}
	switch {
	case override.CanReason != nil && !*override.CanReason:
		// A model the row says does not reason: no levels to pick from, and
		// that is known rather than missing.
		hit.ReasoningOptions = nil
		hit.ReasoningKnown = true
	case override.Efforts != nil || override.ReasoningOff != nil:
		levels, _ := effortsFromOptions(hit.ReasoningOptions, hit.ReasoningKnown)
		// A catalog hit cannot reach this branch: the guard above cleared its
		// row's levels and off switch, and the catalog's answer stands. The
		// branch answers two cases only — a login-backed provider, whose
		// levels are the account's live answer and not models.json's
		// (owner 2026-11-10), and a model the catalog does not describe,
		// whose levels are the capability page's hand-picked list
		// (owner 2026-12-05).
		if override.Efforts != nil && (len(levels) == 0 || LoginBackedProvider(provider)) {
			levels = override.Efforts
		}
		if override.ReasoningOff != nil && *override.ReasoningOff && !slices.Contains(levels, "none") {
			levels = append([]string{"none"}, levels...)
		}
		hit.ReasoningOptions = []ReasoningOption{{Type: "effort", Values: levels}}
		hit.ReasoningKnown = true
	}
	return hit
}

// SetBuiltinModels installs capability rows for providers the catalog has no
// entries for (pkg/config's registry Models: volcengine, byteplus). They rank
// below the catalog and above nothing: a configured row's overrides still win.
// provider is the catalog prefix; an empty model list removes what it had.
func SetBuiltinModels(provider string, models []Model) {
	p := strings.ToLower(strings.TrimSpace(provider))
	if p == "" {
		return
	}
	builtinModelMu.Lock()
	defer builtinModelMu.Unlock()
	if builtinModels == nil {
		builtinModels = map[string][]Model{}
	}
	if len(models) == 0 {
		delete(builtinModels, p)
		return
	}
	installed := make([]Model, 0, len(models))
	for _, m := range models {
		if strings.TrimSpace(m.ID) == "" {
			continue
		}
		m.Provider = p
		installed = append(installed, m)
	}
	builtinModels[p] = installed
}

func builtinModel(provider, apiModel string) (Model, bool) {
	p := strings.ToLower(strings.TrimSpace(provider))
	model := strings.ToLower(strings.TrimSpace(apiModel))
	if p == "" || model == "" {
		return Model{}, false
	}
	builtinModelMu.RLock()
	defer builtinModelMu.RUnlock()
	for _, m := range builtinModels[p] {
		if strings.EqualFold(strings.TrimSpace(m.ID), model) || strings.EqualFold(strings.TrimSpace(m.APIModel), model) {
			return m, true
		}
	}
	return Model{}, false
}

// ReasoningEfforts names the discrete thinking levels the catalog's data gives
// (provider, apiModel), and whether it says anything at all. It is the single
// source of truth for that question: the levels live in the shipped models.json
// reasoning_options, so a configured row's override of them is read through
// Lookup, not through here.
func ReasoningEfforts(provider, apiModel string) (levels []string, known bool) {
	hit, ok := Lookup(provider, apiModel)
	if !ok {
		return nil, false
	}
	return hit.ReasoningEfforts()
}

// ReasoningEffortsRow is ReasoningEfforts for a caller that knows the
// configured row: the row's own levels answer only a model the catalog does
// not describe and a login-backed provider — on a catalog hit the catalog's
// stand (owner 2026-12-05) — and the named row, not the pair, is the identity
// over a same-pair sibling's.
func ReasoningEffortsRow(rowID, provider, apiModel string) (levels []string, known bool) {
	hit, ok := LookupRow(rowID, provider, apiModel)
	if !ok {
		return nil, false
	}
	return hit.ReasoningEfforts()
}

// ReasoningEffortsWithOverride is ReasoningEffortsRow for a caller that holds the
// row's live capability override rather than reading the installed registry — a
// row added mid-turn is not yet installed (owner 2026-11-10). It lays that
// override over the catalog entry for the pair (or the override's CatalogKey)
// exactly as LookupRow lays the registry's, so the merge rule is the same one the
// picker reads: the catalog's vendor levels are the single source when it
// describes the model and the provider is not login-backed, and the row's
// own levels are read only where the catalog misses or for a login-backed
// provider (owner 2026-12-05) — and the home file's row is over both (owner
// 2026-12-13).
func ReasoningEffortsWithOverride(provider, apiModel string, override ModelOverride) (levels []string, known bool) {
	hit, _ := answerFor(provider, apiModel, override, true)
	return hit.ReasoningEfforts()
}

// LoginBackedProvider reports whether provider's catalog belongs to an account
// rather than to models.json: ChatGPT's models come from the subscription
// backend, and the two OpenCode surfaces' from the Console / Go catalog after
// login. models.json carries reference rows for the OpenCode models (windows,
// modalities, levels) and nothing for ChatGPT, but neither is a static list a
// picker should sell — a listing skips them, and bare-model provider inference
// ignores them, because their real set is answered live or not at all. A
// provider a local subscription plugin registered a factory for is the same
// kind of account: the plugin answers the live listing after login.
func LoginBackedProvider(provider string) bool {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "chatgpt", "opencode", "opencode-go",
		// The four MiniMax M plan sign-ins, spelled out because this package
		// sits below pkg/llm/minimax and cannot import it.
		"minimax-mcode", "minimax-mcode-cn", "minimax-mplan", "minimax-mplan-cn":
		return true
	}
	return HasProviderFactory(provider)
}

// AllModels returns all models from the global catalog.
func AllModels() []Model {
	globalCatMu.RLock()
	cat := globalCat
	globalCatMu.RUnlock()
	if cat == nil {
		return nil
	}
	return cat.AllModels()
}

// KnownProvider reports whether this build carries capability data for a
// provider — a data-availability query, never a permission gate. The set is
// derived entirely from models.json (each catalog key's prefix before the
// first '/'), plus the built-in model table a provider with no catalog rows
// is installed through (volcengine, byteplus), plus the reserved
// custom-model provider, which by definition accepts anything. When the
// global catalog is not loaded the function is permissive (returns true) so
// callers without a catalog are not blocked.
//
// Nothing here may refuse a configuration or a run: a complete row
// (provider/model/base_url/key, or login credentials, plus a protocol path)
// must be saveable and dialable no matter what this build knows (owner
// 2026-11-19). Refusals are allowed only for completeness, protocol
// consistency and vocabulary checks; whether a request succeeds is decided
// by the remote endpoint.
func KnownProvider(provider string) bool {
	p := strings.ToLower(strings.TrimSpace(provider))
	if p == "" {
		return false
	}
	if p == customModelProvider {
		return true
	}
	// A provider with a registered factory (a local subscription plugin) is
	// known even before its models are installed, so a row configured ahead
	// of the plugin's first listing is not refused.
	if HasProviderFactory(p) {
		return true
	}
	globalCatMu.RLock()
	cat := globalCat
	globalCatMu.RUnlock()
	if cat == nil {
		return true // permissive when catalog unavailable
	}
	if cat.HasProvider(p) {
		return true
	}
	builtinModelMu.RLock()
	defer builtinModelMu.RUnlock()
	return len(builtinModels[p]) > 0
}

// SetGlobalCatalogForTest installs a catalog as the global catalog for testing.
// Production code initializes it through InitGlobalCatalog.
func SetGlobalCatalogForTest(cat *Catalog) {
	globalCatMu.Lock()
	globalCat = cat
	globalCatMu.Unlock()
}

// FormatProviderModel renders a provider/model pair as the "provider/model"
// label used across the UI: the /model picker, the composer footer, approval
// rows and plan-review reviewer names. It is the inverse of
// ParseProviderModelLabel, and lives beside it so both halves of the format
// have exactly one definition. A missing half yields the half that is present
// rather than a label with a dangling separator.
func FormatProviderModel(provider, model string) string {
	provider = strings.TrimSpace(provider)
	model = strings.TrimSpace(model)
	switch {
	case provider == "" && model == "":
		return ""
	case provider == "":
		return model
	case model == "":
		return provider
	default:
		return provider + "/" + model
	}
}

// ListingDisplayName is the readable name the vendor's own listing (the
// builtin table a subscription plugin installs through SetBuiltinModels)
// gives this model, "" when the listing named none. It reads only the builtin
// table, never the catalog: catalog rows are reference data whose wire ids
// are already readable and stay as they are (owner decision).
func ListingDisplayName(provider, apiModel string) string {
	if m, ok := builtinModel(provider, apiModel); ok {
		return strings.TrimSpace(m.Name)
	}
	return ""
}

// FormatProviderModelDisplay is the human-facing label: the vendor's display
// name when its listing carries one, the wire id otherwise. It has the same
// "provider/model" shape as FormatProviderModel and is what every label a
// person reads projects through; identity, parsing and model-facing text keep
// FormatProviderModel (the wire id).
func FormatProviderModelDisplay(provider, model string) string {
	if name := ListingDisplayName(provider, model); name != "" {
		return FormatProviderModel(provider, name)
	}
	return FormatProviderModel(provider, model)
}

// RowDisplayProvider is the provider a person reads a configured row by: the
// row's own, except for a custom row that names the provider whose data
// describes its model (catalog_provider) — that one is named by it (owner
// 2026-12-14). Two custom rows of one model against two gateways read the
// same otherwise, and only the endpoint told them apart. Identity is not this
// function's: requests, keys and picks keep the row's own provider.
func RowDisplayProvider(provider, catalogProvider string) string {
	catalogProvider = strings.Trim(strings.TrimSpace(catalogProvider), "/")
	if catalogProvider != "" && strings.EqualFold(strings.TrimSpace(provider), customModelProvider) {
		return catalogProvider
	}
	return strings.TrimSpace(provider)
}

// FormatRowModelDisplay is FormatProviderModelDisplay for a configured row
// that may name a catalog provider: the label reads by the provider the row
// is displayed as (RowDisplayProvider). The display name is asked of that
// provider's listing, the way it is for every other row.
func FormatRowModelDisplay(provider, model, catalogProvider string) string {
	return FormatProviderModelDisplay(RowDisplayProvider(provider, catalogProvider), model)
}

func ParseProviderModelLabel(label string) (string, string) {
	provider, model, ok := strings.Cut(strings.TrimSpace(label), "/")
	if !ok {
		return "", strings.TrimSpace(label)
	}
	return strings.TrimSpace(provider), strings.TrimSpace(model)
}

func LeadingTokenLooksLikeFilesystemPath(tok string) bool {
	tok = strings.TrimSpace(tok)
	if tok == "" {
		return false
	}
	if len(tok) >= 3 {
		c0 := tok[0]
		isLetter := (c0 >= 'A' && c0 <= 'Z') || (c0 >= 'a' && c0 <= 'z')
		if isLetter && tok[1] == ':' && (tok[2] == '\\' || tok[2] == '/') {
			return true
		}
	}
	if strings.HasPrefix(tok, "/") && strings.Count(tok, "/") >= 2 {
		return true
	}
	if strings.HasPrefix(tok, "~/") || tok == "~" {
		return true
	}
	if strings.HasPrefix(tok, "./") || strings.HasPrefix(tok, "../") {
		return true
	}
	return false
}

// modalitySet is a modalities list as a lookup table, lowercased and trimmed.
func modalitySet(list []string) map[string]bool {
	if len(list) == 0 {
		return nil
	}
	out := make(map[string]bool, len(list))
	for _, entry := range list {
		if key := strings.ToLower(strings.TrimSpace(entry)); key != "" {
			out[key] = true
		}
	}
	return out
}

// Modalities is the input modalities a catalog entry states, as the kinds this
// build tracks: every kind the entry named, and — for the kinds it did not
// name — the answer "no", because a catalog row's modalities list is complete.
// The kinds a vendor listing names are the same set, so one shape carries a
// catalog row and a listing alike.
func (m Model) Modalities() Modalities {
	out := make(Modalities, 4)
	out[ModalityImage] = m.SupportsImage
	out[ModalityPDF] = m.SupportsPDF
	out[ModalityVideo] = m.SupportsVideo
	out[ModalityAudio] = m.SupportsAudio
	return out
}
