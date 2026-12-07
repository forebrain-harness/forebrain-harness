package llm

import (
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm/hftok"
)

// The tokenizer files local token estimation counts with.
//
// Local token counting picks the tokenizer of the model in use rather than one
// global tiktoken encoder. The tokenizer files for the mainstream model
// families ship beside the binary — committed into the repository, not
// embedded — the same scheme models.json uses (see assets.go). On first use an
// id's files are copied out of the cache if they are there, otherwise extracted
// from beside the binary, and only when neither has them are they downloaded,
// from HuggingFace first and ModelScope second, unless downloads are disabled
// (TokenEstimateOptions.DisableDownload). Enterprise/offline installs can copy
// the cache directory across machines; the cache holds the decompressed files
// in a fixed, human-readable layout:
//
//	<FOREBRAIN_HOME>/cache/tokenizers/<id>/<file>
//
// The byte-level BPE ids that convert faithfully (an entry with a Source) are
// bundled and cached as tiktoken files, which load into a fraction of the
// memory their tokenizer.json takes (see tiktoken_convert.go). The hubs only
// carry the source tokenizer.json, so their download fallback fetches that,
// converts it locally and caches the converted files.
//
// builtinTokenizers is the one list of ids, files, checksums and matching rules;
// assets/tokenizers/README.md mirrors it and TestBundledTokenizerFilesMatchTable
// keeps the two in step.

const (
	defaultTokenizerID   = "gpt-o200k"
	tokenizersBundleDir  = "tokenizers"
	hubHuggingFace       = "huggingface"
	hubModelScope        = "modelscope"
	defaultHFEndpoint    = "https://huggingface.co"
	defaultModelScopeURL = "https://modelscope.cn"
	hfEndpointEnv        = "HF_ENDPOINT"
)

// TokenizerFile is one file of a bundled tokenizer: its name under the id's
// directory, the sha256 of the bytes after decompression, and those bytes'
// length. The checksum is compiled in, so a tampered download cannot install a
// file this binary never declared.
type TokenizerFile struct {
	Name   string
	SHA256 string
	Size   int64
}

// BuiltinTokenizer is one bundled tokenizer and the models it serves. A
// converted id (Source set) is bundled and cached as the tiktoken Files, while
// the hubs only hold its Source tokenizer.json: the download fallback fetches
// Source and converts it locally with ConvertTokenizerJSONToTiktoken.
type BuiltinTokenizer struct {
	ID    string
	Files []TokenizerFile // Files[0] is the model; a tiktoken model's Files[1] is its tokenizer_config.json
	// Tiktoken loads the pair with hftok.FromTiktoken(Files[0], Files[1], Pattern);
	// otherwise Files[0] is loaded with hftok.FromFile.
	Tiktoken      bool
	Pattern       string
	Source        *TokenizerFile // the hub file the Files are converted from; nil when Files are downloaded as-is
	HuggingFace   string         // repo id on HuggingFace, "" when absent
	ModelScope    string         // repo id on ModelScope, "" when absent
	ModelPrefixes []string
	Providers     []string
}

// builtinTokenizers is the built-in table, a variable so tests can replace it.
// The qwen-3.8 entry (which owns the "deepseek-r1-distill-qwen" prefix) is
// listed before deepseek-v4 so that prefix wins over the bare "deepseek"
// prefix: matching is first-match in this order.
var builtinTokenizers = []BuiltinTokenizer{
	{
		ID: "qwen-3.8",
		Files: []TokenizerFile{
			{Name: "tiktoken.model", SHA256: "8dde380a6405e935f5de16a99eb61c824f3f814dd1ed298784c72babb7a03cdd", Size: 4579414},
			{Name: "tokenizer_config.json", SHA256: "600986e338cd22803b092bf870e6d892f6f75f8937d8bd991d79f300bc0870b3", Size: 4500},
		},
		Tiktoken:      true,
		Pattern:       qwenPattern,
		Source:        &TokenizerFile{Name: "tokenizer.json", SHA256: "0997f410c57a1f4e53b09e4be8f4a172d90edd9564368fb0847030937229b9f3", Size: 12809320},
		HuggingFace:   "Qwen/Qwen3.8-27B",
		ModelScope:    "Qwen/Qwen3.8-27B",
		ModelPrefixes: []string{"qwen", "qwq", "deepseek-r1-distill-qwen"},
		Providers:     []string{"alibaba", "dashscope"},
	},
	{
		ID:            "deepseek-v4",
		Files:         []TokenizerFile{{Name: "tokenizer.json", SHA256: "c90dfa01249db1be4245780a052ede752e1361c612ac6d08e2bdada7d599476b", Size: 6367257}},
		HuggingFace:   "deepseek-ai/DeepSeek-V4.1-Flash",
		ModelScope:    "deepseek-ai/DeepSeek-V4.1-Flash",
		ModelPrefixes: []string{"deepseek"},
		Providers:     []string{"deepseek"},
	},
	{
		ID: "glm-5",
		Files: []TokenizerFile{
			{Name: "tiktoken.model", SHA256: "d2a312b6d9fa24fc27bdea3387e65477c427214e2fb2372e5f3ae980ffaa3e1d", Size: 2668918},
			{Name: "tokenizer_config.json", SHA256: "8194ce3f0a41cda2f33d6f42edd0624d749479ad7232999e2e32a8cc7f415eaf", Size: 4828},
		},
		Tiktoken:      true,
		Pattern:       glmPattern,
		Source:        &TokenizerFile{Name: "tokenizer.json", SHA256: "19e773648cb4e65de8660ea6365e10acca112d42a854923df93db4a6f333a82d", Size: 20217442},
		HuggingFace:   "zai-org/GLM-5.3",
		ModelScope:    "ZhipuAI/GLM-5.3",
		ModelPrefixes: []string{"glm"},
		Providers:     []string{"zhipuai", "zai"},
	},
	{
		ID: "gpt-o200k",
		Files: []TokenizerFile{
			{Name: "tiktoken.model", SHA256: "446a9538cb6c348e3516120d7c08b09f57c36495e2acfffe59a5bf8b0cfb1a2d", Size: 3613922},
			{Name: "tokenizer_config.json", SHA256: "de20240e59ed07d81101b31e4fb8217fc9d51f3f9995b239e3c345b9532603b6", Size: 2970},
		},
		Tiktoken:      true,
		Pattern:       o200kPattern,
		Source:        &TokenizerFile{Name: "tokenizer.json", SHA256: "0614fe83cadab421296e664e1f48f4261fa8fef6e03e63bb75c20f38e37d07d3", Size: 27868174},
		HuggingFace:   "openai/gpt-oss-120b",
		ModelScope:    "openai-mirror/gpt-oss-120b",
		ModelPrefixes: []string{"gpt", "chatgpt", "o1", "o3", "o4", "codex"},
		Providers:     []string{"openai"},
	},
	{
		ID: "kimi-k3",
		Files: []TokenizerFile{
			{Name: "tiktoken.model", SHA256: "b6c497a7469b33ced9c38afb1ad6e47f03f5e5dc05f15930799210ec050c5103", Size: 2795286},
			{Name: "tokenizer_config.json", SHA256: "5d0803c94db9cd78763499e0956c95fd5a225c14a727e5a6cf5db3f96f010a6e", Size: 3478},
		},
		Tiktoken:      true,
		Pattern:       kimiPattern,
		HuggingFace:   "moonshotai/Kimi-K3",
		ModelScope:    "moonshotai/Kimi-K3",
		ModelPrefixes: []string{"kimi", "moonshot"},
		Providers:     []string{"moonshotai"},
	},
	{
		ID: "minimax-m2",
		Files: []TokenizerFile{
			{Name: "tiktoken.model", SHA256: "9b423908eab5445f88a72b26a283d848da80884fde9e0b8e5e7a4fe495313f1e", Size: 3557010},
			{Name: "tokenizer_config.json", SHA256: "49033b681c5c96f618b21424e4f44b43f3332a73559134df0378497493b95d9a", Size: 7158},
		},
		Tiktoken:      true,
		Pattern:       o200kPattern,
		Source:        &TokenizerFile{Name: "tokenizer.json", SHA256: "757622126525aeeb131756849d93298070ff3f0319c455ec8c5bb0f6b1cebbe8", Size: 9730160},
		HuggingFace:   "MiniMaxAI/MiniMax-M2",
		ModelScope:    "MiniMax/MiniMax-M2",
		ModelPrefixes: []string{"minimax"},
		Providers:     []string{"minimax"},
	},
	{
		ID: "mimo-v2.5",
		Files: []TokenizerFile{
			{Name: "tiktoken.model", SHA256: "b2b1b8dfb5cc5f024bafc373121c6aba3f66f9a5a0269e243470a1de16a33186", Size: 2561218},
			{Name: "tokenizer_config.json", SHA256: "27ede6bfed52a9c749977b9859c1394b339bae2f0ea6661958c92ad47a771504", Size: 4390},
		},
		Tiktoken:      true,
		Pattern:       grokPattern,
		Source:        &TokenizerFile{Name: "tokenizer.json", SHA256: "633518aad78f9f61bae2ae420d621215754a4424c918b052cd8c22a3b59e99d2", Size: 7033572},
		HuggingFace:   "XiaomiMiMo/MiMo-V2.5",
		ModelScope:    "XiaomiMiMo/MiMo-V2.5",
		ModelPrefixes: []string{"mimo"},
		Providers:     []string{"xiaomi"},
	},
	{
		ID:            "gemma-4",
		Files:         []TokenizerFile{{Name: "tokenizer.json", SHA256: "cc8d3a0ce36466ccc1278bf987df5f71db1719b9ca6b4118264f45cb627bfe0f", Size: 32169626}},
		HuggingFace:   "google/gemma-4-31b-it",
		ModelScope:    "google/gemma-4-31b-it",
		ModelPrefixes: []string{"gemini", "gemma"},
		Providers:     []string{"google"},
	},
	{
		ID:            "claude-legacy",
		Files:         []TokenizerFile{{Name: "tokenizer.json", SHA256: "c241737df24b4e7f7c9af4fdcee29a0ca903dcb288a8b753bc346a3092911767", Size: 1774213}},
		HuggingFace:   "Xenova/claude-tokenizer",
		ModelScope:    "Xenova/claude-tokenizer",
		ModelPrefixes: []string{"claude"},
		Providers:     []string{"anthropic"},
	},
	{
		ID: "grok-2",
		Files: []TokenizerFile{
			{Name: "tiktoken.model", SHA256: "fa70b860aeca864eab97639d1f9912025a3868cf848185032d4b1c83deae5b92", Size: 2208402},
			{Name: "tokenizer_config.json", SHA256: "e287a7330cc08821c42e05c2c54b9309ea624febccbeb3633c6917234001cd3d", Size: 16434},
		},
		Tiktoken:      true,
		Pattern:       grokPattern,
		Source:        &TokenizerFile{Name: "tokenizer.json", SHA256: "63e538a53de71acf0585603a7f1f62cc66c5e6fa5763d753d10ad071f5c5d4fe", Size: 17963143},
		HuggingFace:   "alvarobartt/grok-2-tokenizer",
		ModelPrefixes: []string{"grok"},
		Providers:     []string{"xai"},
	},
}

// kimiPattern is the split regex moonshotai/Kimi-K3 ships in
// tokenization_kimi.py, its eight alternatives joined with "|" (the fifth
// starts with a space). It is the pattern hftok.FromTiktoken needs.
const kimiPattern = `[\p{Han}]+|` +
	`[^\r\n\p{L}\p{N}]?[\p{Lu}\p{Lt}\p{Lm}\p{Lo}\p{M}&&[^\p{Han}]]*[\p{Ll}\p{Lm}\p{Lo}\p{M}&&[^\p{Han}]]+(?i:'s|'t|'re|'ve|'m|'ll|'d)?|` +
	`[^\r\n\p{L}\p{N}]?[\p{Lu}\p{Lt}\p{Lm}\p{Lo}\p{M}&&[^\p{Han}]]+[\p{Ll}\p{Lm}\p{Lo}\p{M}&&[^\p{Han}]]*(?i:'s|'t|'re|'ve|'m|'ll|'d)?|` +
	`\p{N}{1,3}|` +
	` ?[^\s\p{L}\p{N}]+[\r\n]*|` +
	`\s*[\r\n]+|` +
	`\s+(?!\S)|` +
	`\s+`

// The split regexes of the converted ids, each the Split pattern of the source
// tokenizer.json verbatim (cmd/tokenizer2tiktoken prints it).
const (
	// o200kPattern is gpt-o200k's and minimax-m2's.
	o200kPattern = `[^\r\n\p{L}\p{N}]?[\p{Lu}\p{Lt}\p{Lm}\p{Lo}\p{M}]*[\p{Ll}\p{Lm}\p{Lo}\p{M}]+(?i:'s|'t|'re|'ve|'m|'ll|'d)?|[^\r\n\p{L}\p{N}]?[\p{Lu}\p{Lt}\p{Lm}\p{Lo}\p{M}]+[\p{Ll}\p{Lm}\p{Lo}\p{M}]*(?i:'s|'t|'re|'ve|'m|'ll|'d)?|\p{N}{1,3}| ?[^\s\p{L}\p{N}]+[\r\n/]*|\s*[\r\n]+|\s+(?!\S)|\s+`
	// glmPattern is glm-5's.
	glmPattern = `(?i:'s|'t|'re|'ve|'m|'ll|'d)|[^\r\n\p{L}\p{N}]?\p{L}+|\p{N}{1,3}| ?[^\s\p{L}\p{N}]+[\r\n]*|\s*[\r\n]+|\s+(?!\S)|\s+`
	// grokPattern is grok-2's and mimo-v2.5's.
	grokPattern = `(?i:'s|'t|'re|'ve|'m|'ll|'d)|[^\r\n\p{L}\p{N}]?\p{L}+|\p{N}| ?[^\s\p{L}\p{N}]+[\r\n]*|\s*[\r\n]+|\s+(?!\S)|\s+`
	// qwenPattern is qwen-3.8's.
	qwenPattern = `(?i:'s|'t|'re|'ve|'m|'ll|'d)|[^\r\n\p{L}\p{N}]?[\p{L}\p{M}]+|\p{N}| ?[^\s\p{L}\p{M}\p{N}]+[\r\n]*|\s*[\r\n]+|\s+(?!\S)|\s+`
)

// Estimator counts the tokens of a piece of text.
type Estimator interface {
	// Count returns the number of tokens in text; text is used as given.
	Count(text string) int
	// Name is the tokenizer id, or "rune_div4" for the heuristic.
	Name() string
}

// heuristicEstimator is the rune/4 fallback used when no tokenizer is
// configured or one cannot be resolved.
type heuristicEstimator struct{}

func (heuristicEstimator) Count(text string) int { return estimateHeuristicRuneDiv4(text) }
func (heuristicEstimator) Name() string          { return "rune_div4" }

// tokenizerEstimator wraps a loaded HuggingFace/tiktoken tokenizer, and
// remembers the counts of long texts it has seen (see Count).
type tokenizerEstimator struct {
	id string
	tk *hftok.Tokenizer

	mu     sync.Mutex
	counts map[countKey]int // nil until the first remembered count
}

// countCacheMinBytes is the shortest text whose count is remembered; a shorter
// one is tokenized again, which costs about what hashing it would.
const countCacheMinBytes = 256

// countCacheCap bounds the remembered counts per estimator. When the table is
// full it is dropped and rebuilt rather than evicted entry by entry (no LRU):
// what repeats is a session's history, which every model call re-counts nearly
// whole, so one call after a reset refills the entries that are still live and
// the rest were going to age out anyway.
const countCacheCap = 1 << 16

// countKey identifies a text by its 64-bit FNV-1a hash and its byte length.
// Two distinct texts of the same length colliding on 64 bits is negligibly
// unlikely (about n²/2⁶⁵ for n texts of that length — about 10⁻¹⁰ at the cap),
// and a collision would only skew an estimate, never a request.
type countKey struct {
	sum uint64
	n   int
}

func countKeyOf(text string) countKey {
	h := fnv.New64a()
	_, _ = h.Write([]byte(text))
	return countKey{sum: h.Sum64(), n: len(text)}
}

// Count returns text's token count. The count of a text of countCacheMinBytes
// or more is remembered by content, so the history every model call re-counts
// costs a hash per message instead of a tokenization: Count is a pure function
// of text for one loaded tokenizer.
func (e *tokenizerEstimator) Count(text string) int {
	if len(text) < countCacheMinBytes {
		return e.tk.Count(text)
	}
	key := countKeyOf(text)
	e.mu.Lock()
	n, ok := e.counts[key]
	e.mu.Unlock()
	if ok {
		return n
	}
	n = e.tk.Count(text)
	e.mu.Lock()
	if e.counts == nil || len(e.counts) >= countCacheCap {
		e.counts = make(map[countKey]int)
	}
	e.counts[key] = n
	e.mu.Unlock()
	return n
}

func (e *tokenizerEstimator) Name() string { return e.id }

// TokenizerIDFor returns the built-in tokenizer id that serves a model, in
// order: a configured override whose model prefix matches; a built-in model
// prefix; a configured provider; and finally the default id
// (token_estimate.default_tokenizer, or gpt-o200k). Only the last path segment
// of the model name is considered, lowercased, so
// "deepseek/deepseek-v4-flash" and "deepseek-v4-flash" agree.
func TokenizerIDFor(provider, model string) string {
	settings, _ := currentSettings()
	norm := normalizeModelName(model)
	if override, ok := matchOverride(settings.overrides, norm); ok {
		if id := strings.TrimSpace(override.Tokenizer); id != "" && isBuiltinTokenizerID(id) {
			return id
		}
	}
	if id := matchBuiltinPrefix(norm); id != "" {
		return id
	}
	if id := matchProvider(normalizeProvider(provider)); id != "" {
		return id
	}
	if id := strings.TrimSpace(settings.defaultID); id != "" && isBuiltinTokenizerID(id) {
		return id
	}
	return defaultTokenizerID
}

// DefaultEstimator is the estimator EstimateText and friends use. It resolves
// the default tokenizer; per-model resolution at the compaction decision is
// plan 042. Without a Configure (or with an empty cache dir) it is the
// heuristic.
func DefaultEstimator() Estimator {
	return EstimatorFor("", "")
}

// EstimatorFor returns the estimator for a session's provider/model. The
// resolution order is: a test override (SetEstimatorForTest); then, only when
// tokenizer files are allowed and a cache dir is configured, a configured
// override's local path, the resolved built-in id, and finally the default id.
// When none can be produced it returns the heuristic. This never reads a file
// or the network in a test binary (tokenizerFilesAllowed is false there).
func EstimatorFor(provider, model string) Estimator {
	if override, ok := testOverride(provider, model); ok {
		return override
	}
	if !tokenizerFilesAllowed {
		return heuristicEstimator{}
	}
	settings, configured := currentSettings()
	if !configured || strings.TrimSpace(settings.cacheDir) == "" {
		return heuristicEstimator{}
	}
	if override, ok := matchOverride(settings.overrides, normalizeModelName(model)); ok {
		if path := strings.TrimSpace(override.Path); path != "" {
			if est, ok := resolveLocalPath(path); ok {
				return est
			}
		}
	}
	id := TokenizerIDFor(provider, model)
	if est, ok := resolveTokenizer(settings, id); ok {
		return est
	}
	if def := settings.defaultIDOrDefault(); def != id {
		if est, ok := resolveTokenizer(settings, def); ok {
			return est
		}
	}
	return heuristicEstimator{}
}

// EstimateTextWith counts the tokens of s with e, trimming surrounding
// whitespace first (an empty string is zero tokens) — the same rule EstimateText
// applies.
func EstimateTextWith(e Estimator, s string) int {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	if e == nil {
		return estimateHeuristicRuneDiv4(s)
	}
	return e.Count(s)
}

// EstimateMessageWith estimates one message with e, using the same composition
// rule as EstimateMessage.
func EstimateMessageWith(e Estimator, msg Message) int {
	total := EstimateTextWith(e, msg.TextContent())
	// Name carries content on the wire, not just a label: the compatible
	// clients hand a reasoning model its own earlier thinking back through it,
	// the Responses client puts a reasoning item there, and the Anthropic and
	// Gemini clients put thinking blocks or a part layout there. That block
	// rides on every request of the turn and is routinely the largest single
	// piece of it, so an estimate that skipped it read ~30% low on a
	// reasoning-heavy history — the gap the overhead calibration then learned
	// as a constant.
	//
	// What counts is only what a request actually sends (CarryEstimateText): a
	// carry's JSON envelope never reaches the wire, and a Gemini layout repeats
	// answer text Parts already holds.
	total += EstimateTextWith(e, CarryEstimateText(msg.Name))
	for _, tc := range msg.ToolCalls {
		total += EstimateTextWith(e, tc.Function.Name+tc.Function.Arguments)
	}
	if msg.Compaction != nil {
		total += EstimateTextWith(e, msg.Compaction.EncryptedContent)
	}
	if msg.AgentMessage != nil {
		for _, item := range msg.AgentMessage.Content {
			total += EstimateTextWith(e, item.Text+item.EncryptedContent)
		}
	}
	total += estimateImageTokens(msg.Parts)
	return total + 4
}

// EstimateMessagesWith estimates a message slice with e.
func EstimateMessagesWith(e Estimator, msgs []Message) int {
	total := 0
	for _, msg := range msgs {
		total += EstimateMessageWith(e, msg)
	}
	return total
}

// EstimateToolsWith estimates the tool-schema block sent with every request.
// This is part of the model's input on each request and is often its largest
// fixed cost, so occupancy that omits it reads low by that much on every call.
// It counts with the same estimator as the message block it is added to.
func EstimateToolsWith(e Estimator, tools []*Tool) int {
	total := 0
	for _, tool := range tools {
		if tool == nil {
			continue
		}
		total += EstimateTextWith(e, tool.Name())
		total += EstimateTextWith(e, tool.Description())
		if schema := tool.InputSchema(); len(schema) > 0 {
			if raw, err := json.Marshal(schema); err == nil {
				total += EstimateTextWith(e, string(raw))
			}
		}
		total += 8
	}
	return total
}

// EstimateRequestTokens is the local size of one request: the history plus the
// tool-schema block every call carries. It is the one number occupancy
// statements are made in — the compaction threshold, the compaction card and
// the live gauge all measure this same shape, so they cannot disagree.
func EstimateRequestTokens(e Estimator, msgs []Message, tools []*Tool) int {
	return EstimateMessagesWith(e, msgs) + EstimateToolsWith(e, tools)
}

// ProjectRequestTokens is EstimateRequestTokens corrected by what this
// provider/model has actually reported: the learned constant this estimator
// cannot see (the provider's own framing), see ProjectFor.
func ProjectRequestTokens(provider, model string, e Estimator, msgs []Message, tools []*Tool) int {
	return ProjectRequestTokensForRow("", provider, model, e, "", msgs, tools)
}

// ProjectRequestTokensForRow is ProjectRequestTokens for a caller that knows the
// configured row the request goes to: the overhead it adds is that row's own
// (owner 2026-11-10), measured for the agent session it belongs to (plan 452).
func ProjectRequestTokensForRow(rowID, provider, model string, e Estimator, sessionID string, msgs []Message, tools []*Tool) int {
	return ProjectForRow(rowID, provider, model, e.Name(), sessionID, EstimateRequestTokens(e, msgs, tools))
}

// SetEstimatorForTest pins the estimator for a provider/model pair and returns
// a function that restores the previous one. It matches by the same
// normalized provider/model TokenizerIDFor uses and takes precedence over
// everything else, including tokenizerFilesAllowed=false — plan 042's tests
// inject a fake estimator this way.
func SetEstimatorForTest(provider, model string, e Estimator) (restore func()) {
	estimators.mu.Lock()
	if estimators.overrides == nil {
		estimators.overrides = map[string]Estimator{}
	}
	key := overrideKey(provider, model)
	previous, existed := estimators.overrides[key]
	estimators.overrides[key] = e
	estimators.mu.Unlock()
	return func() {
		estimators.mu.Lock()
		defer estimators.mu.Unlock()
		if existed {
			estimators.overrides[key] = previous
		} else {
			delete(estimators.overrides, key)
		}
	}
}

// ResetTokenizersForTest clears the configured settings, the test overrides and
// every cached slot, returning the package to its unconfigured state.
func ResetTokenizersForTest() {
	estimators.mu.Lock()
	estimators.configured = false
	estimators.settings = estimatorSettings{}
	estimators.overrides = nil
	estimators.mu.Unlock()
	slotRegistry.mu.Lock()
	slotRegistry.slots = map[string]*tokenizerSlot{}
	slotRegistry.mu.Unlock()
	downloadDisabledNoted.Clear()
}

// tokenizerFilesAllowed gates every tokenizer file read and download. It is
// false in a test binary: a test binary keeps the rune/4 heuristic and never
// touches tokenizer files or the network unless the test opts in by flipping
// this (llm's own tests do). bulkSeedAllowed is the same for the startup
// extraction, which Configure otherwise kicks off.
var (
	tokenizerFilesAllowed = !testing.Testing()
	bulkSeedAllowed       = !testing.Testing()
)

// estimatorSettings is the resolved configuration, recorded by Configure.
type estimatorSettings struct {
	cacheDir        string
	hubs            []string
	hfEndpoint      string
	msEndpoint      string
	defaultID       string
	overrides       []TokenizerOverride
	disableDownload bool
}

func (s estimatorSettings) defaultIDOrDefault() string {
	if id := strings.TrimSpace(s.defaultID); id != "" {
		return id
	}
	return defaultTokenizerID
}

var estimators struct {
	mu         sync.Mutex
	configured bool
	settings   estimatorSettings
	overrides  map[string]Estimator // test-injected, keyed by overrideKey
}

// tokenizerSlot is the resolution state for one tokenizer id (or one local
// override path). A loaded *hftok.Tokenizer is reused for the life of the
// process and never Closed; a failed resolution lasts until the next Configure
// (see forgetFailedResolutions). downloading is true while the background
// download started for the slot runs.
type tokenizerSlot struct {
	mu           sync.Mutex
	resolved     bool
	est          Estimator
	downloading  bool
	downloadOnce sync.Once
}

var slotRegistry struct {
	mu    sync.Mutex
	slots map[string]*tokenizerSlot
}

// forgetFailedResolutions drops every slot that resolved to nothing and has no
// download in flight — a built-in id that was neither cached nor bundled (nor
// downloaded), or an override path that did not load — keeping the loaded
// tokenizers. Configure calls it after recording new settings: once the
// configuration is reloaded (downloads turned back on, a hub or path changed)
// or an operator has copied the files into the cache, the next need for that
// tokenizer scans the cache and the bundle again and, when allowed, downloads
// it, instead of the failure lasting until the process restarts.
func forgetFailedResolutions() {
	slotRegistry.mu.Lock()
	defer slotRegistry.mu.Unlock()
	for key, slot := range slotRegistry.slots {
		slot.mu.Lock()
		failed := slot.resolved && slot.est == nil && !slot.downloading
		slot.mu.Unlock()
		if failed {
			delete(slotRegistry.slots, key)
		}
	}
}

// downloadDisabledNoted records the ids already reported as missing with
// downloads disabled, so the note is logged once per id per process even when
// a reload makes the id be looked for again.
var downloadDisabledNoted sync.Map

func currentSettings() (estimatorSettings, bool) {
	estimators.mu.Lock()
	defer estimators.mu.Unlock()
	return estimators.settings, estimators.configured
}

func normalizeModelName(model string) string {
	model = strings.TrimSpace(model)
	if i := strings.LastIndex(model, "/"); i >= 0 {
		model = model[i+1:]
	}
	return strings.ToLower(model)
}

func normalizeProvider(provider string) string {
	return strings.ToLower(strings.TrimSpace(provider))
}

func overrideKey(provider, model string) string {
	return normalizeProvider(provider) + "\x00" + normalizeModelName(model)
}

func testOverride(provider, model string) (Estimator, bool) {
	estimators.mu.Lock()
	defer estimators.mu.Unlock()
	if estimators.overrides == nil {
		return nil, false
	}
	e, ok := estimators.overrides[overrideKey(provider, model)]
	return e, ok
}

// matchOverride returns the configured override whose model prefix matches
// normModel, preferring the longest (most specific) prefix.
func matchOverride(overrides []TokenizerOverride, normModel string) (TokenizerOverride, bool) {
	best := -1
	var found TokenizerOverride
	for _, override := range overrides {
		prefix := strings.ToLower(strings.TrimSpace(override.Model))
		if prefix == "" || !strings.HasPrefix(normModel, prefix) {
			continue
		}
		if len(prefix) > best {
			best = len(prefix)
			found = override
		}
	}
	return found, best >= 0
}

// matchBuiltinPrefix returns the id whose model prefix matches, first match in
// builtinTokenizers order (so "deepseek-r1-distill-qwen" beats "deepseek").
func matchBuiltinPrefix(normModel string) string {
	for _, bt := range builtinTokenizers {
		for _, prefix := range bt.ModelPrefixes {
			if strings.HasPrefix(normModel, strings.ToLower(prefix)) {
				return bt.ID
			}
		}
	}
	return ""
}

// matchProvider returns the id whose provider list contains provider.
func matchProvider(provider string) string {
	if provider == "" {
		return ""
	}
	for _, bt := range builtinTokenizers {
		for _, p := range bt.Providers {
			if provider == strings.ToLower(p) {
				return bt.ID
			}
		}
	}
	return ""
}

func isBuiltinTokenizerID(id string) bool {
	for _, bt := range builtinTokenizers {
		if bt.ID == id {
			return true
		}
	}
	return false
}

func builtinTokenizerByID(id string) (BuiltinTokenizer, bool) {
	for _, bt := range builtinTokenizers {
		if bt.ID == id {
			return bt, true
		}
	}
	return BuiltinTokenizer{}, false
}

func slotFor(key string) *tokenizerSlot {
	slotRegistry.mu.Lock()
	defer slotRegistry.mu.Unlock()
	if slotRegistry.slots == nil {
		slotRegistry.slots = map[string]*tokenizerSlot{}
	}
	if slot, ok := slotRegistry.slots[key]; ok {
		return slot
	}
	slot := &tokenizerSlot{}
	slotRegistry.slots[key] = slot
	return slot
}

// resolveTokenizer loads id's estimator from the cache or the bundled assets,
// starting (once) a background download when neither has it and downloads are
// not disabled. It never blocks on the network.
func resolveTokenizer(settings estimatorSettings, id string) (Estimator, bool) {
	bt, ok := builtinTokenizerByID(id)
	if !ok {
		return nil, false
	}
	slot := slotFor(id)
	slot.mu.Lock()
	if slot.resolved {
		est := slot.est
		slot.mu.Unlock()
		return est, est != nil
	}
	est, source, err := loadBundledOrCache(settings, bt)
	if err == nil {
		slot.resolved = true
		slot.est = est
		slot.mu.Unlock()
		slog.Info("tokenizer ready", "id", id, "source", source)
		return est, true
	}
	// Unavailable locally: record that (so the filesystem is not rescanned on
	// every call) and, unless downloads are disabled, start one background
	// download for this slot. downloading is set before the slot is unlocked so
	// a concurrent Configure never takes the slot for a finished failure.
	slot.resolved = true
	slot.est = nil
	if settings.disableDownload {
		slot.mu.Unlock()
		if _, noted := downloadDisabledNoted.LoadOrStore(id, true); !noted {
			slog.Info("tokenizer "+id+" is neither in the cache nor beside the binary and downloads are disabled; estimating with the default tokenizer or rune/4",
				"id", id, "cache_dir", filepath.Join(settings.cacheDir, id))
		}
		return nil, false
	}
	slot.downloading = true
	slot.mu.Unlock()
	slot.downloadOnce.Do(func() {
		go downloadAndLoad(settings, bt, slot)
	})
	return nil, false
}

// resolveLocalPath loads a configured override's tokenizer.json. It is not
// copied or checksum-verified, and reused for the life of the process.
func resolveLocalPath(path string) (Estimator, bool) {
	slot := slotFor("local\x00" + path)
	slot.mu.Lock()
	defer slot.mu.Unlock()
	if slot.resolved {
		return slot.est, slot.est != nil
	}
	slot.resolved = true
	tk, err := hftok.FromFile(path)
	if err != nil {
		slog.Warn("configured tokenizer path could not be loaded", "path", path, "err", err)
		return nil, false
	}
	slot.est = &tokenizerEstimator{id: "custom", tk: tk}
	slog.Info("tokenizer ready", "id", "custom", "source", "path", "path", path)
	return slot.est, true
}

// loadBundledOrCache loads bt's estimator from files that are already in the
// cache, extracting any that are missing from beside the binary. It returns the
// source ("cache" or "bundle") on success.
func loadBundledOrCache(settings estimatorSettings, bt BuiltinTokenizer) (Estimator, string, error) {
	removeStaleSource(settings.cacheDir, bt)
	cacheDir := filepath.Join(settings.cacheDir, bt.ID)
	paths := make([]string, len(bt.Files))
	source := "cache"
	for i, file := range bt.Files {
		path := filepath.Join(cacheDir, file.Name)
		if fileMatches(path, file) {
			paths[i] = path
			continue
		}
		if err := extractBundleFile(settings.cacheDir, bt.ID, file, path); err != nil {
			return nil, "", err
		}
		source = "bundle"
		paths[i] = path
	}
	return loadFromPaths(bt, paths, source)
}

// fileMatches reports whether path holds file's exact bytes. An existing file
// that does not match is warned about once (this runs at most once per id).
func fileMatches(path string, file TokenizerFile) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	if int64(len(data)) == file.Size && sha256Hex(data) == file.SHA256 {
		return true
	}
	slog.Warn("tokenizer cache file failed verification; re-extracting", "path", path)
	return false
}

// removeStaleSource deletes the source tokenizer.json an older version cached
// for a converted id (Source != nil): the id is cached as its tiktoken Files
// now, and the 7–28 MB source file would only take up space. A failed removal
// is not an error.
func removeStaleSource(cacheDir string, bt BuiltinTokenizer) {
	if bt.Source == nil {
		return
	}
	for _, file := range bt.Files {
		if file.Name == bt.Source.Name {
			return
		}
	}
	path := filepath.Join(cacheDir, bt.ID, bt.Source.Name)
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		slog.Debug("stale tokenizer file could not be removed", "path", path, "err", err)
	}
}

// cacheFilePresentBySize reports whether path exists with file's expected
// length, without reading it — the cheap check the startup seed uses.
func cacheFilePresentBySize(path string, file TokenizerFile) bool {
	info, err := os.Stat(path)
	return err == nil && info.Size() == file.Size
}

// extractBundleFile decompresses the bundled <AssetsDir>/tokenizers/<id>/<file>.gz
// into cachePath through a temporary file in the same directory (an atomic
// rename), verifying the decompressed bytes first.
func extractBundleFile(cacheDir, id string, file TokenizerFile, cachePath string) error {
	dir, err := bundleDir()
	if err != nil {
		return err
	}
	bundlePath := filepath.Join(dir, id, file.Name+".gz")
	compressed, err := os.Open(bundlePath)
	if err != nil {
		return err
	}
	defer compressed.Close()
	if err := os.MkdirAll(filepath.Dir(cachePath), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(cachePath), file.Name+".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}()
	gz, err := gzip.NewReader(compressed)
	if err != nil {
		return err
	}
	defer gz.Close()
	data, err := io.ReadAll(io.LimitReader(gz, file.Size+1))
	if err != nil {
		return err
	}
	if int64(len(data)) != file.Size || sha256Hex(data) != file.SHA256 {
		slog.Warn("bundled tokenizer file failed verification", "path", bundlePath)
		return fmt.Errorf("llm: bundled tokenizer %s/%s failed verification", id, file.Name)
	}
	if _, err := tmp.Write(data); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, cachePath)
}

// bundleDir is where the bundled tokenizer assets live, beside the binary.
func bundleDir() (string, error) {
	dir, err := AssetsDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, tokenizersBundleDir), nil
}

// loadFromPaths builds an estimator from already-resolved file paths.
func loadFromPaths(bt BuiltinTokenizer, paths []string, source string) (Estimator, string, error) {
	var (
		tk  *hftok.Tokenizer
		err error
	)
	if bt.Tiktoken {
		tk, err = hftok.FromTiktoken(paths[0], paths[1], bt.Pattern)
	} else {
		tk, err = hftok.FromFile(paths[0])
	}
	if err != nil {
		return nil, "", fmt.Errorf("llm: load tokenizer %s: %w", bt.ID, err)
	}
	return &tokenizerEstimator{id: bt.ID, tk: tk}, source, nil
}

// downloadAndLoad downloads bt's files (once per slot) and, on success,
// installs the loaded estimator into slot so the next EstimatorFor call uses
// it. It clears slot.downloading when it returns. It never runs in a test
// binary unless the test opts in (tokenizerFilesAllowed).
func downloadAndLoad(settings estimatorSettings, bt BuiltinTokenizer, slot *tokenizerSlot) {
	defer func() {
		slot.mu.Lock()
		slot.downloading = false
		slot.mu.Unlock()
	}()
	if err := downloadTokenizerFiles(settings, bt); err != nil {
		slog.Warn("tokenizer download failed; estimating with the default tokenizer or rune/4",
			"id", bt.ID, "err", err, "cache_dir", filepath.Join(settings.cacheDir, bt.ID))
		return
	}
	est, _, err := loadBundledOrCache(settings, bt)
	if err != nil {
		slog.Warn("downloaded tokenizer could not be loaded", "id", bt.ID, "err", err)
		return
	}
	slot.mu.Lock()
	slot.est = est
	slot.mu.Unlock()
	slog.Info("tokenizer ready", "id", bt.ID, "source", "download")
}

// downloadTokenizerFiles tries each configured hub in order until one serves
// every file of bt and all of them verify.
func downloadTokenizerFiles(settings estimatorSettings, bt BuiltinTokenizer) error {
	var errs []string
	for _, hub := range settings.hubs {
		var base, repo, ref string
		switch hub {
		case hubHuggingFace:
			base, repo, ref = settings.hfEndpoint, bt.HuggingFace, "main"
		case hubModelScope:
			base, repo, ref = strings.TrimRight(settings.msEndpoint, "/")+"/models", bt.ModelScope, "master"
		default:
			continue
		}
		if strings.TrimSpace(repo) == "" {
			continue
		}
		if err := downloadFromHub(settings, bt, base, repo, ref); err != nil {
			errs = append(errs, hub+": "+err.Error())
			continue
		}
		return nil
	}
	return fmt.Errorf("no hub served %s: %s", bt.ID, strings.Join(errs, "; "))
}

// downloadFromHub fetches bt's files from one hub into the cache. A converted
// id (Source set) fetches only its source tokenizer.json and converts it;
// otherwise every file of bt.Files is fetched as-is.
//
// The transfer keeps a long bound — a tokenizer file is tens of megabytes —
// but this runs only from the background goroutine resolveTokenizer starts, and
// its connection attempt is bounded short, so a build that cannot reach a hub
// falls back to estimating without ever holding a conversation.
func downloadFromHub(settings estimatorSettings, bt BuiltinTokenizer, base, repo, ref string) error {
	client := downloadClient(10 * time.Minute)
	cacheDir := filepath.Join(settings.cacheDir, bt.ID)
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return err
	}
	hubURL := func(name string) string {
		return strings.TrimRight(base, "/") + "/" + repo + "/resolve/" + ref + "/" + name
	}
	if bt.Source != nil {
		return downloadAndConvert(client, hubURL(bt.Source.Name), bt, cacheDir)
	}
	for _, file := range bt.Files {
		if err := downloadOne(client, hubURL(file.Name), filepath.Join(cacheDir, file.Name), file); err != nil {
			return err
		}
	}
	return nil
}

// downloadAndConvert fetches bt's source tokenizer.json from url, converts it
// to the tiktoken files and writes them into cacheDir — only once the source
// and every converted file have matched the table's size and checksum.
func downloadAndConvert(client *http.Client, url string, bt BuiltinTokenizer, cacheDir string) error {
	data, err := fetchVerified(client, url, *bt.Source)
	if err != nil {
		return err
	}
	model, config, _, err := ConvertTokenizerJSONToTiktoken(data)
	if err != nil {
		return fmt.Errorf("convert %s: %w", url, err)
	}
	converted := map[string][]byte{"tiktoken.model": model, "tokenizer_config.json": config}
	for _, file := range bt.Files {
		out, ok := converted[file.Name]
		if !ok || int64(len(out)) != file.Size || sha256Hex(out) != file.SHA256 {
			return fmt.Errorf("convert %s: %s does not match the expected size and checksum", url, file.Name)
		}
	}
	for _, file := range bt.Files {
		if err := writeFileAtomic(filepath.Join(cacheDir, file.Name), converted[file.Name]); err != nil {
			return err
		}
	}
	return nil
}

func downloadOne(client *http.Client, url, dest string, file TokenizerFile) error {
	data, err := fetchVerified(client, url, file)
	if err != nil {
		return err
	}
	return writeFileAtomic(dest, data)
}

// fetchVerified GETs url and returns its body once it matches file's size and
// checksum.
func fetchVerified(client *http.Client, url string, file TokenizerFile) ([]byte, error) {
	response, err := client.Get(url)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: %s", url, response.Status)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, file.Size+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) != file.Size || sha256Hex(data) != file.SHA256 {
		return nil, fmt.Errorf("GET %s: content does not match the expected size and checksum", url)
	}
	return data, nil
}

// writeFileAtomic writes data to dest through a temporary file in the same
// directory, so a reader sees either the old file or the complete new one.
func writeFileAtomic(dest string, data []byte) error {
	dir := filepath.Dir(dest)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, filepath.Base(dest)+".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return os.Rename(tmpName, dest)
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// seedCacheFromBundle extracts every built-in tokenizer that is not already in
// the cache from beside the binary. It is a best-effort startup warm-up: it
// never downloads and never loads a tokenizer, and a missing bundle is left for
// a later need to download. It also removes the source tokenizer.json an older
// version cached for a converted id.
func seedCacheFromBundle(settings estimatorSettings) {
	for _, bt := range builtinTokenizers {
		removeStaleSource(settings.cacheDir, bt)
		for _, file := range bt.Files {
			cachePath := filepath.Join(settings.cacheDir, bt.ID, file.Name)
			if cacheFilePresentBySize(cachePath, file) {
				continue
			}
			_ = extractBundleFile(settings.cacheDir, bt.ID, file, cachePath)
		}
	}
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

// TokenEstimateOptions configures local token estimation. It is filled from
// agents.defaults.token_estimate at Runner load and applied by Configure. When
// CacheDir is empty (or Configure is never called) every estimator is the
// rune/4 heuristic, which is the unit tests' expectation.
type TokenEstimateOptions struct {
	CacheDir string // $FOREBRAIN_HOME/cache/tokenizers; "" disables model tokenizers
	// Hubs is the download order. Empty (nil or not) means HuggingFace then
	// ModelScope; it only orders the hubs — DisableDownload turns downloading
	// off.
	Hubs                []string
	HuggingFaceEndpoint string // "" → $HF_ENDPOINT → https://huggingface.co
	ModelScopeEndpoint  string // "" → https://modelscope.cn
	DefaultTokenizer    string // "" → gpt-o200k
	Overrides           []TokenizerOverride
	DisableDownload     bool // never download a missing tokenizer (offline/intranet)
}

// TokenizerOverride maps a model-name prefix to a specific tokenizer.
type TokenizerOverride struct {
	Model     string // model-name prefix, case-insensitive
	Tokenizer string // a built-in tokenizer id
	Path      string // an absolute path to a local tokenizer.json
}

// Configure records the token estimation settings. An unknown hub or an unknown
// built-in id is warned about and ignored rather than rejected. It never
// blocks: the startup cache warm-up runs in the background, and a tokenizer is
// loaded (or downloaded) lazily the first time it is needed. A tokenizer that
// could not be resolved under the previous settings is looked for again the
// next time it is needed (see forgetFailedResolutions). It returns an error to
// keep the load path's error handling uniform; there is currently no way for it
// to fail.
func Configure(c TokenEstimateOptions) error {
	settings := estimatorSettings{
		cacheDir:        strings.TrimSpace(c.CacheDir),
		hfEndpoint:      firstNonEmpty(strings.TrimSpace(c.HuggingFaceEndpoint), strings.TrimSpace(os.Getenv(hfEndpointEnv)), defaultHFEndpoint),
		msEndpoint:      firstNonEmpty(strings.TrimSpace(c.ModelScopeEndpoint), defaultModelScopeURL),
		defaultID:       strings.TrimSpace(c.DefaultTokenizer),
		disableDownload: c.DisableDownload,
	}

	hubs := c.Hubs
	if len(hubs) == 0 {
		hubs = []string{hubHuggingFace, hubModelScope}
	}
	for _, hub := range hubs {
		switch strings.ToLower(strings.TrimSpace(hub)) {
		case hubHuggingFace, hubModelScope:
			settings.hubs = append(settings.hubs, strings.ToLower(strings.TrimSpace(hub)))
		default:
			slog.Warn("token_estimate.hubs: unknown hub ignored", "hub", hub)
		}
	}

	if settings.defaultID != "" && !isBuiltinTokenizerID(settings.defaultID) {
		slog.Warn("token_estimate.default_tokenizer: unknown tokenizer id ignored", "id", settings.defaultID)
		settings.defaultID = ""
	}
	for _, override := range c.Overrides {
		if strings.TrimSpace(override.Model) == "" {
			slog.Warn("token_estimate.tokenizers: entry without a model ignored")
			continue
		}
		if id := strings.TrimSpace(override.Tokenizer); id != "" && !isBuiltinTokenizerID(id) {
			slog.Warn("token_estimate.tokenizers: unknown tokenizer id ignored", "model", override.Model, "tokenizer", id)
			continue
		}
		settings.overrides = append(settings.overrides, override)
	}

	estimators.mu.Lock()
	estimators.settings = settings
	estimators.configured = true
	estimators.mu.Unlock()
	forgetFailedResolutions()

	if bulkSeedAllowed && settings.cacheDir != "" {
		go seedCacheFromBundle(settings)
	}
	return nil
}

// ImageTokens is the per-image token allowance used when the real dimensions
// are not available. Attached screenshots commonly land in this range across
// providers; decoding every image to size it exactly is not worth the cost for
// a budget estimate. A native PDF is read in the same unit, per rendered page
// (FilePartTokens): it is what a provider bills the document by.
const ImageTokens = 2000

// EstimateText estimates the tokens of a string with the default estimator.
func EstimateText(s string) int {
	return EstimateTextWith(DefaultEstimator(), s)
}

func estimateHeuristicRuneDiv4(s string) int {
	n := len([]rune(s))
	if n == 0 {
		return 0
	}
	t := n / 4
	if t <= 0 {
		return 1
	}
	return t
}

// EstimateMessages returns the estimated prompt cost of a message slice as the
// model receives it.
//
// This is the one occupancy function. Auto-compaction decides at two
// checkpoints — before a turn is assembled, and before every mid-turn LLM call
// — and both must measure the same conversation the same way, or one of them
// trips first every time and the other becomes unreachable. Anything that is
// not sent to the model (display blocks kept alongside a persisted row, for
// instance) must be projected out before it reaches this function.
func EstimateMessages(msgs []Message) int {
	return EstimateMessagesWith(DefaultEstimator(), msgs)
}

// EstimateMessage estimates one message with the default estimator: its text,
// the name and arguments of each tool call it carries, replayed
// compaction/agent content, and a flat allowance per image part plus
// per-message framing.
func EstimateMessage(msg Message) int {
	return EstimateMessageWith(DefaultEstimator(), msg)
}

// estimateImageTokens accounts for the parts that carry no text and so would
// otherwise be invisible to occupancy accounting despite costing on the order
// of a thousand tokens each. An image is a flat allowance. A file part — a
// PDF, an audio clip, a video — is counted by the estimate it carries when
// the reader that built it took one (a PDF by its page count), whatever the
// part's type: the stored form of a PDF attachment is the [attachment] line,
// and that line carries the estimate. Everything else keeps its rule.
func estimateImageTokens(parts []ContentPart) int {
	total := 0
	for _, part := range parts {
		if part.EstimatedTokens > 0 {
			total += part.EstimatedTokens
			continue
		}
		switch part.Type {
		case ContentTypeImageBase64, ContentTypeImageURL:
			total += ImageTokens
		case ContentTypeFileBase64:
			total += FilePartTokens(part)
		}
	}
	return total
}
