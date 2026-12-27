package openai

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	openaigo "github.com/openai/openai-go"
	"github.com/openai/openai-go/option"
	"github.com/openai/openai-go/responses"
	"github.com/openai/openai-go/shared"
)

// openAIResponsesLLM implements llm.LLM using the official OpenAI SDK's Responses API.
// This is used when the API path is set to /v1/responses or /responses.
type openAIResponsesLLM struct {
	client        openaigo.Client
	model         shared.ResponsesModel
	maxTokens     int64
	stream        bool
	paramsOverlay map[string]any
	webSearch     nativeWebSearchConfig
	cacheKey      bool
	// codex marks the ChatGPT/Codex backend, which accepts a narrower
	// parameter set than api.openai.com and rejects the whole request rather
	// than ignoring an unknown field.
	codex bool
}

func NewResponsesLLMWithCache(apiKey, baseURL, model string, maxTokens int, paramsJSON []byte, cacheKey bool) llm.LLM {
	return NewResponsesLLMWithWebSearchCache(apiKey, baseURL, model, maxTokens, paramsJSON, "", nil, cacheKey)
}

func NewResponsesLLMWithWebSearch(apiKey, baseURL, model string, maxTokens int, paramsJSON []byte, defaultWebSearchMode string, authTransport http.RoundTripper) llm.LLM {
	return NewResponsesLLMWithWebSearchCache(apiKey, baseURL, model, maxTokens, paramsJSON, defaultWebSearchMode, authTransport, true)
}

func NewResponsesLLMWithWebSearchCache(apiKey, baseURL, model string, maxTokens int, paramsJSON []byte, defaultWebSearchMode string, authTransport http.RoundTripper, cacheKey bool) llm.LLM {
	if maxTokens <= 0 {
		maxTokens = 8192
	}
	if strings.TrimSpace(model) == "" {
		model = "gpt-4o-mini"
	}

	effectiveMaxTokens := int64(maxTokens)
	codex := strings.HasPrefix(strings.TrimSpace(baseURL), CodexBaseURL)
	stream := true
	var paramsOverlay map[string]any

	if len(paramsJSON) > 0 {
		var overlay map[string]interface{}
		if json.Unmarshal(paramsJSON, &overlay) == nil {
			if v, ok := overlay["max_output_tokens"]; ok {
				if f, ok := v.(float64); ok && f > 0 {
					effectiveMaxTokens = int64(f)
				}
				// The typed field carries the output cap (and its per-request
				// context bound); leaving the raw key in the overlay would let
				// the params copy override the bounded value on the wire.
				delete(overlay, "max_output_tokens")
			}
			if v, ok := overlay["stream"]; ok {
				if b, ok := v.(bool); ok {
					stream = b
				}
			}
			paramsOverlay = normalizeOpenAIResponsesParamsOverlay(overlay)
		}
	}
	webSearch := parseNativeWebSearchConfig(paramsJSON, defaultWebSearchMode)
	webSearch.codexAccessControls = authTransport != nil

	var transport http.RoundTripper = http.DefaultTransport
	transport = &responsesSSEFrameFilter{next: transport}
	transport = &responsesContentTypeFixer{next: transport}
	transport = llm.WrapHTTPTransport(transport)
	if !ownsUserAgent(authTransport) {
		transport = &suppressUserAgentRoundTripper{next: transport}
	}
	if authTransport != nil {
		transport = roundTripperWithBase(authTransport, transport)
	}
	if webSearch.enabled() {
		transport = &nativeWebSearchRequestRewriter{next: transport, config: webSearch}
	}
	transport = &llm.CacheUsageTransport{Next: transport}

	opts := []option.RequestOption{
		option.WithAPIKey(apiKey),
		option.WithHTTPClient(&http.Client{Transport: transport}),
	}
	if baseURL != "" {
		opts = append(opts, option.WithBaseURL(baseURL))
	}

	client := openaigo.NewClient(opts...)

	return &openAIResponsesLLM{
		client:        client,
		model:         shared.ResponsesModel(model),
		maxTokens:     effectiveMaxTokens,
		stream:        stream,
		paramsOverlay: paramsOverlay,
		webSearch:     webSearch,
		cacheKey:      cacheKey,
		codex:         codex,
	}
}

type nativeWebSearchConfig struct {
	mode                string
	searchContext       string
	allowedDomains      []string
	userLocation        map[string]string
	codexAccessControls bool
}

func (c nativeWebSearchConfig) enabled() bool {
	switch strings.ToLower(strings.TrimSpace(c.mode)) {
	case "cached", "indexed", "live":
		return true
	default:
		return false
	}
}

func parseNativeWebSearchConfig(paramsJSON []byte, defaultMode string) nativeWebSearchConfig {
	cfg := nativeWebSearchConfig{mode: strings.ToLower(strings.TrimSpace(defaultMode))}
	var overlay map[string]any
	if json.Unmarshal(paramsJSON, &overlay) != nil {
		return cfg
	}
	value, ok := overlay["web_search"]
	if !ok {
		return cfg
	}
	if enabled, ok := value.(bool); ok {
		if enabled && cfg.mode == "" {
			cfg.mode = "live"
		} else if !enabled {
			cfg.mode = ""
		}
		return cfg
	}
	if mode, ok := value.(string); ok {
		cfg.mode = strings.ToLower(strings.TrimSpace(mode))
		return cfg
	}
	obj, ok := value.(map[string]any)
	if !ok {
		return cfg
	}
	if mode, ok := obj["mode"].(string); ok {
		cfg.mode = strings.ToLower(strings.TrimSpace(mode))
	}
	if v, ok := obj["search_context_size"].(string); ok {
		cfg.searchContext = strings.TrimSpace(v)
	}
	if domains, ok := obj["allowed_domains"].([]any); ok {
		for _, domain := range domains {
			if s, ok := domain.(string); ok && strings.TrimSpace(s) != "" {
				cfg.allowedDomains = append(cfg.allowedDomains, strings.TrimSpace(s))
			}
		}
	}
	if loc, ok := obj["user_location"].(map[string]any); ok {
		cfg.userLocation = make(map[string]string)
		for _, key := range []string{"country", "region", "city", "timezone"} {
			if s, ok := loc[key].(string); ok && strings.TrimSpace(s) != "" {
				cfg.userLocation[key] = strings.TrimSpace(s)
			}
		}
	}
	return cfg
}

type nativeWebSearchRequestRewriter struct {
	next   http.RoundTripper
	config nativeWebSearchConfig
}

func (rt *nativeWebSearchRequestRewriter) RoundTrip(req *http.Request) (*http.Response, error) {
	if req == nil || req.Body == nil {
		return rt.next.RoundTrip(req)
	}
	body, err := io.ReadAll(req.Body)
	if err != nil {
		return nil, err
	}
	_ = req.Body.Close()
	var payload map[string]any
	if json.Unmarshal(body, &payload) == nil {
		if tools, ok := payload["tools"].([]any); ok {
			for _, raw := range tools {
				tool, ok := raw.(map[string]any)
				if !ok || tool["type"] != "web_search_preview" {
					continue
				}
				tool["type"] = "web_search"
				if rt.config.codexAccessControls {
					switch rt.config.mode {
					case "cached":
						tool["external_web_access"] = false
					case "indexed":
						tool["external_web_access"] = true
						tool["indexed_web_access"] = true
					case "live":
						tool["external_web_access"] = true
					}
				}
				if rt.config.searchContext != "" {
					tool["search_context_size"] = rt.config.searchContext
				}
				if len(rt.config.allowedDomains) > 0 {
					tool["filters"] = map[string]any{"allowed_domains": rt.config.allowedDomains}
				}
				if len(rt.config.userLocation) > 0 {
					location := map[string]any{"type": "approximate"}
					for key, value := range rt.config.userLocation {
						location[key] = value
					}
					tool["user_location"] = location
				}
			}
			if rewritten, marshalErr := json.Marshal(payload); marshalErr == nil {
				body = rewritten
			}
		}
	}
	req.Body = io.NopCloser(bytes.NewReader(body))
	req.ContentLength = int64(len(body))
	req.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(body)), nil }
	return rt.next.RoundTrip(req)
}

type baseTransportSetter interface {
	SetBase(http.RoundTripper)
}

// UserAgentOwner is implemented by an injected auth transport that installs its
// own User-Agent. The responses chain blanks the agent by default — the
// ChatGPT/Codex backend expects no UA — but a gateway that admits clients by
// the agent they announce loses that admission when the header is blanked, so a
// transport that owns the header keeps it.
type UserAgentOwner interface {
	OwnsUserAgent() bool
}

// ownsUserAgent reports whether an injected auth transport installs the
// User-Agent itself and must therefore be left visible on the wire. A nil
// transport, or one that says nothing about the header, keeps the Codex
// default of sending none.
func ownsUserAgent(authTransport http.RoundTripper) bool {
	owner, ok := authTransport.(UserAgentOwner)
	return ok && owner.OwnsUserAgent()
}

func roundTripperWithBase(auth, base http.RoundTripper) http.RoundTripper {
	if setter, ok := auth.(baseTransportSetter); ok {
		setter.SetBase(base)
	}
	return auth
}

func normalizeOpenAIResponsesParamsOverlay(in map[string]any) map[string]any {
	if len(in) == 0 {
		return nil
	}
	out := cloneJSONMap(in)
	for k := range out {
		if openAIResponsesInjectedRequestKey(k) {
			delete(out, k)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func cloneJSONMap(in map[string]any) map[string]any {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// responsesReasoningParams is the thinking settings one request carries: what the
// configured row names, and nothing else but the automatic summary.
//
// It used to be a hardcoded medium, which made "Default" mean two things — no
// effort parameter at all on chat/completions, medium on this protocol — for the
// same model and the same row, decided only by the endpoint (plan 318 F3). Now a
// row that names no level sends none, exactly as it does on every other
// protocol, and the provider applies its own. Summary stays automatic because it
// is what brings reasoning summaries back; a row that names one, or any other
// key this client does not model, still goes out as written. An empty value
// names nothing and is dropped rather than sent as "".
func responsesReasoningParams(overlay map[string]any) map[string]any {
	out := map[string]any{"summary": string(shared.ReasoningSummaryAuto)}
	named, _ := overlay["reasoning"].(map[string]any)
	for key, value := range named {
		if text, ok := value.(string); ok && strings.TrimSpace(text) == "" {
			continue
		}
		out[key] = value
	}
	return out
}

func openAIResponsesInjectedRequestKey(k string) bool {
	switch strings.ToLower(strings.TrimSpace(k)) {
	case "input", "tools", "prompt_cache_key", "web_search":
		return true
	default:
		return false
	}
}

func openAIPromptCacheKey(ctx context.Context) string {
	key := strings.TrimSpace(llm.PromptCacheKeyFromContext(ctx))
	if key == "" {
		return ""
	}
	// OpenAI accepts at most 64 characters. Preserve normal UUID/session IDs
	// verbatim; hash longer product IDs deterministically.
	if len(key) <= 64 {
		return key
	}
	// "forebrain:" plus 27 hashed bytes in hex is exactly 64 characters.
	sum := sha256.Sum256([]byte(key))
	return fmt.Sprintf("forebrain:%x", sum[:27])
}

func openAIUsage(input, output, cached int64) *llm.Usage {
	if input <= 0 && output <= 0 && cached <= 0 {
		return nil
	}
	if cached < 0 {
		cached = 0
	}
	if cached > input {
		cached = input
	}
	// llm.Usage models cached input as a disjoint bucket (as Anthropic does).
	// OpenAI reports it as a subset of input_tokens, so subtract it here to
	// prevent Forebrain Harness's aggregate accounting from double-counting.
	return &llm.Usage{
		InputTokens:          int(input - cached),
		OutputTokens:         int(output),
		CacheReadInputTokens: int(cached),
	}
}

type suppressUserAgentRoundTripper struct {
	next http.RoundTripper
}

func (rt *suppressUserAgentRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	next := rt.next
	if next == nil {
		next = http.DefaultTransport
	}
	if req != nil {
		req.Header.Set("User-Agent", "")
	}
	return next.RoundTrip(req)
}

type openAIResponsesStreamingContextKey struct{}

func withOpenAIResponsesStreaming(ctx context.Context) context.Context {
	return context.WithValue(ctx, openAIResponsesStreamingContextKey{}, true)
}

// responsesContentTypeFixer rewrites Content-Type from text/event-stream to
// application/json for non-streaming responses. Some proxy servers incorrectly
// return text/event-stream even for synchronous JSON responses, which causes
// the OpenAI SDK to fail deserialization. Streaming requests (which set
// "stream":true in the body) are left untouched.
type responsesContentTypeFixer struct {
	next http.RoundTripper
}

func (rt *responsesContentTypeFixer) RoundTrip(req *http.Request) (*http.Response, error) {
	streamingRequest := responseRequestWantsStream(req)
	resp, err := rt.next.RoundTrip(req)
	if err != nil {
		return resp, err
	}
	ct := resp.Header.Get("Content-Type")
	if !streamingRequest && strings.HasPrefix(ct, "text/event-stream") && resp.ContentLength > 0 && resp.ContentLength < 1<<20 {
		resp.Header.Set("Content-Type", "application/json")
	}
	return resp, err
}

type responsesSSEFrameFilter struct {
	next http.RoundTripper
}

func (rt *responsesSSEFrameFilter) RoundTrip(req *http.Request) (*http.Response, error) {
	next := rt.next
	if next == nil {
		next = http.DefaultTransport
	}
	streamingRequest := responseRequestWantsStream(req)
	resp, err := next.RoundTrip(req)
	if err != nil || resp == nil || resp.Body == nil {
		return resp, err
	}
	if streamingRequest && strings.HasPrefix(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream") {
		// Gateway error salvage: same pattern as openai_compat_llm.go.
		if resp.StatusCode >= 400 {
			if nextBody, ok := salvageSSEBodyAfterErrorPrefix(resp.Body); nextBody != nil {
				resp.Body = nextBody
				if ok {
					resp.StatusCode = http.StatusOK
					resp.Status = "200 OK"
				}
			}
		}
		if resp.StatusCode >= 400 {
			return normalizeRawProviderErrorResponse(resp)
		}
		resp.Body = newEmptySSEFrameFilter(resp.Body)
		resp.ContentLength = -1
		resp.Header.Del("Content-Length")
		return resp, nil
	}
	if resp.StatusCode >= 400 {
		return normalizeRawProviderErrorResponse(resp)
	}
	return resp, nil
}

func responseRequestWantsStream(req *http.Request) bool {
	if req == nil {
		return false
	}
	if streaming, _ := req.Context().Value(openAIResponsesStreamingContextKey{}).(bool); streaming {
		return true
	}
	if req.GetBody == nil {
		return false
	}
	body, err := req.GetBody()
	if err != nil {
		return false
	}
	defer body.Close()

	var payload map[string]json.RawMessage
	if err := json.NewDecoder(io.LimitReader(body, 1<<20)).Decode(&payload); err != nil {
		return false
	}
	var stream bool
	if raw, ok := payload["stream"]; ok {
		_ = json.Unmarshal(raw, &stream)
	}
	return stream
}

type emptySSEFrameFilter struct {
	rc     io.ReadCloser
	reader *bufio.Reader
	out    bytes.Buffer
	frame  bytes.Buffer
	data   bytes.Buffer
	eof    bool
}

func newEmptySSEFrameFilter(rc io.ReadCloser) io.ReadCloser {
	return &emptySSEFrameFilter{
		rc:     rc,
		reader: bufio.NewReaderSize(rc, 1<<20),
	}
}

func (f *emptySSEFrameFilter) Read(p []byte) (int, error) {
	for f.out.Len() == 0 && !f.eof {
		if err := f.readNextLine(); err != nil {
			if err == io.EOF {
				f.flushBufferedFrameAtEOF()
				f.eof = true
				break
			}
			return 0, err
		}
	}
	if f.out.Len() > 0 {
		return f.out.Read(p)
	}
	return 0, io.EOF
}

func (f *emptySSEFrameFilter) readNextLine() error {
	line, err := f.reader.ReadBytes('\n')
	if len(line) > 0 {
		f.consumeSSELine(line)
	}
	return err
}

func (f *emptySSEFrameFilter) consumeSSELine(line []byte) {
	trimmedLine := strings.TrimRight(string(line), "\r\n")
	if trimmedLine == "" {
		f.flushBufferedFrame(line)
		return
	}

	f.frame.Write(line)
	name, value, _ := strings.Cut(trimmedLine, ":")
	if name != "data" {
		return
	}
	if strings.HasPrefix(value, " ") {
		value = value[1:]
	}
	f.data.WriteString(value)
	f.data.WriteByte('\n')
}

func (f *emptySSEFrameFilter) flushBufferedFrame(terminator []byte) {
	if f.shouldForwardBufferedFrame() {
		f.out.Write(f.frame.Bytes())
		f.out.Write(terminator)
	}
	f.frame.Reset()
	f.data.Reset()
}

func (f *emptySSEFrameFilter) shouldForwardBufferedFrame() bool {
	data := bytes.TrimSpace(f.data.Bytes())
	if len(data) == 0 {
		if eventName := sseFrameEventName(f.frame.Bytes()); eventName != "" {
			slog.Error("openai responses SSE frame ignored", "event", eventName, "data_bytes", 0, "err", "missing data")
		}
		return false
	}
	if isCodexSSEMetadataFrame(f.frame.Bytes(), data) {
		return false
	}
	if bytes.HasPrefix(data, []byte("[DONE]")) {
		return true
	}
	if !json.Valid(data) {
		logIgnoredOpenAIResponsesSSEFrame(f.frame.Bytes(), data, fmt.Errorf("invalid JSON"))
		return false
	}
	if hasOpenAIResponsesProviderError(data) {
		return true
	}
	var event responses.ResponseStreamEventUnion
	if err := json.Unmarshal(data, &event); err != nil {
		logIgnoredOpenAIResponsesSSEFrame(f.frame.Bytes(), data, err)
		return false
	}
	return true
}

func logIgnoredOpenAIResponsesSSEFrame(frame, data []byte, err error) {
	eventName := sseFrameEventName(frame)
	if eventName == "" {
		var envelope struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(data, &envelope) == nil {
			eventName = strings.TrimSpace(envelope.Type)
		}
	}
	if eventName == "" {
		eventName = "(unnamed)"
	}
	slog.Error("openai responses SSE frame ignored", "event", eventName, "data_bytes", len(data), "err", err)
}

func sseFrameEventName(frame []byte) string {
	for _, line := range bytes.Split(frame, []byte{'\n'}) {
		name, value, _ := bytes.Cut(bytes.TrimSpace(line), []byte{':'})
		if string(name) == "event" {
			return strings.TrimSpace(string(value))
		}
	}
	return ""
}

func hasOpenAIResponsesProviderError(data []byte) bool {
	var envelope map[string]json.RawMessage
	if json.Unmarshal(data, &envelope) != nil {
		return false
	}
	_, ok := envelope["error"]
	return ok
}

func isCodexSSEMetadataFrame(frame, data []byte) bool {
	if strings.HasPrefix(sseFrameEventName(frame), "codex.") {
		return true
	}

	var envelope struct {
		Type string `json:"type"`
	}
	return json.Unmarshal(bytes.TrimSpace(data), &envelope) == nil && strings.HasPrefix(envelope.Type, "codex.")
}

func (f *emptySSEFrameFilter) flushBufferedFrameAtEOF() {
	terminator := []byte("\n")
	if !bytes.HasSuffix(f.frame.Bytes(), []byte("\n")) {
		terminator = []byte("\n\n")
	}
	// The OpenAI SDK's SSE decoder only dispatches an event after a blank line.
	// Providers can interrupt a stream after writing the final data line, so add
	// that terminator instead of dropping the provider error frame at EOF.
	f.flushBufferedFrame(terminator)
}

func (f *emptySSEFrameFilter) Close() error {
	return f.rc.Close()
}

func (c *openAIResponsesLLM) Execute(ctx context.Context, messages []llm.Message, tools []*llm.Tool) (outResult *llm.Result, outErr error) {
	// Every error leaving this package is normalized here rather than at each
	// return, so a path added later cannot leak a raw SDK error to Layer 0.
	defer func() { outErr = normalizeError(outErr) }()
	// The sink's end fires once per Execute, not once per request: a
	// continuation round is the same answer still being produced, and ending
	// between rounds made the UI treat the fragment as a finished reply. The
	// resend a refused request gets is that same answer too.
	endSink := llm.StreamSinkFrom(ctx)
	if endSink != nil && endSink.OnEnd != nil {
		defer endSink.OnEnd()
	}
	res, replayed, err := c.execute(ctx, messages, tools)
	if err != nil && replayed && llm.ReasoningReplayRefused(normalizeError(err),
		[]int{http.StatusBadRequest, http.StatusNotFound}, "reasoning", "encrypted", "rs_") {
		// An encrypted reasoning item the endpoint no longer accepts — another
		// account, an endpoint that never stored it — fails every request of
		// the conversation from here on, because the same item goes back each
		// time. One resend without it keeps the turn alive; anything it then
		// fails on is another cause and is returned as it is.
		slog.Warn("openai responses: provider refused the replayed reasoning; resending without it", "model", c.model, "err", err)
		res, _, err = c.execute(ctx, llm.WithoutReasoningCarries(messages), tools)
	}
	return res, err
}

// execute runs one request loop for Execute, reporting whether the request
// replayed reasoning — which is what makes a refusal worth a resend without it.
func (c *openAIResponsesLLM) execute(ctx context.Context, messages []llm.Message, tools []*llm.Tool) (*llm.Result, bool, error) {
	ctx, finish := llm.WithRawCacheUsage(ctx)
	// The branch is stable across rounds: streaming unless the client is
	// configured non-streaming or this attempt carries the non-streaming
	// switch (whose round replays the whole answer to the sink in stream
	// order; a client configured non-streaming keeps its original behavior).
	nonStreamingSwitch := llm.NonStreamingRequestFrom(ctx)
	streaming := c.stream && !nonStreamingSwitch
	syncReplay := c.stream && nonStreamingSwitch
	// conversation is what the next round sends: the caller's messages plus,
	// from the second round on, the recovery's resume pair. It is rebuilt
	// from the original slice each round — the accumulated answer replaces,
	// never stacks on, the previous round's fragment.
	conversation := messages
	var recovery llm.OutputLimitRecovery
	var rounds int
	var lastResult *llm.Result
	var answer strings.Builder
	var lastToolCalls []llm.ToolCall
	var carry, reasoningModel, stopReason string
	var usage *llm.Usage
	var billedIn, billedOut, billedCacheRead int
	var settledIn, settledCacheRead int
	// replayed reports that the request this loop sends includes reasoning an
	// earlier reply carried, not only that some message has a carry: a carry
	// another model produced, or one this endpoint already refuses to hear
	// about, never reaches the wire.
	replayed := false
	grown := 0
	for {
		roundTokens, hasRoom := llm.RequestMaxTokensAfter(ctx, int(c.maxTokens), grown)
		if !hasRoom {
			break
		}
		roundCtx := llm.WithRequestMaxTokens(ctx, roundTokens)
		rounds++
		params, paramsErr := c.newResponseParams(roundCtx, conversation, tools, false)
		if paramsErr != nil {
			return finish(nil), replayed, paramsErr
		}
		if responsesParamsReplayReasoning(params) {
			replayed = true
		}
		var res *llm.Result
		var err error
		if streaming {
			res, err = c.executeStreaming(ctx, params)
		} else if syncReplay {
			res, err = c.executeSyncReplayRound(ctx, params)
		} else {
			res, err = c.executeSync(ctx, params)
		}
		if err != nil {
			return finish(nil), replayed, err
		}
		lastResult = res
		// Occupancy is the settled round's prompt side; the output is every
		// round's, because the model really did produce it and this Result's
		// answer carries it. The billing view sums every field across rounds.
		roundOutput := 0
		if res.Usage != nil {
			roundOutput = res.Usage.OutputTokens
			billedIn += res.Usage.InputTokens
			billedOut += res.Usage.OutputTokens
			billedCacheRead += res.Usage.CacheReadInputTokens
			settledIn = res.Usage.InputTokens
			settledCacheRead = res.Usage.CacheReadInputTokens
			usage = &llm.Usage{
				InputTokens:          settledIn,
				OutputTokens:         billedOut,
				CacheReadInputTokens: settledCacheRead,
			}
		}
		if res.Message != nil {
			answer.WriteString(responsesAnswerText(res.Message))
			lastToolCalls = res.Message.ToolCalls
			carry = res.Message.Name
			reasoningModel = res.Message.ReasoningModel
		}
		stopReason = res.StopReason
		if !recovery.ShouldContinue(ctx, stopReason, answer.String(), len(lastToolCalls)) {
			break
		}
		grown += recovery.GrowthTokens(roundOutput)
		conversation = append(append([]llm.Message(nil), messages...), recovery.Resume(answer.String())...)
	}
	if rounds == 1 {
		// No continuation ran: the settled round's own result is this call's,
		// byte-identical to the pre-recovery shape (thinking fences included).
		return finishUsage(lastResult, finish), replayed, nil
	}
	// One assistant message carries the whole answer: each round was its own
	// request, but this call is one reply. Reasoning stays in the carry, not
	// the text — the recovery prompt already told the model its earlier
	// reasoning was not kept.
	parts := []llm.ContentPart{}
	if answer.Len() > 0 {
		parts = append(parts, llm.Text(answer.String()))
	}
	msg := &llm.Message{Role: llm.RoleAssistant, Parts: parts, ToolCalls: lastToolCalls, Name: carry}
	if carry != "" {
		msg.ReasoningModel = reasoningModel
	}
	out := &llm.Result{Message: msg, StopReason: stopReason, Usage: usage}
	if billedIn != settledIn || billedCacheRead != settledCacheRead {
		out.BilledUsage = &llm.Usage{
			InputTokens:          billedIn,
			OutputTokens:         billedOut,
			CacheReadInputTokens: billedCacheRead,
		}
	}
	return finishUsage(out, finish), replayed, nil
}

// executeSyncReplayRound runs one non-streaming round under the non-streaming
// deadline and replays the whole answer to the sink in stream order. Usage
// folding belongs to Execute, which owns the whole continuation loop.
func (c *openAIResponsesLLM) executeSyncReplayRound(ctx context.Context, params responses.ResponseNewParams) (*llm.Result, error) {
	ctx, cancel := llm.WithNonStreamingDeadline(ctx)
	defer cancel()
	sink := llm.StreamSinkFrom(ctx)
	result, content, reasoningItems, status, err := c.executeSyncDetail(ctx, params)
	if err != nil {
		return nil, llm.NonStreamingError(ctx, err)
	}
	if sink != nil && result != nil && result.Usage != nil &&
		(result.Usage.InputTokens > 0 || result.Usage.OutputTokens > 0) {
		totalInput := result.Usage.InputTokens + result.Usage.CacheReadInputTokens
		if sink.OnUsage != nil {
			sink.OnUsage(totalInput, result.Usage.OutputTokens)
		}
		if sink.OnUsageSnapshot != nil {
			sink.OnUsageSnapshot(totalInput, result.Usage.OutputTokens)
		}
	}
	var texts []string
	if content != "" {
		texts = []string{content}
	}
	// The whole reply is finished here, so its carry is complete: hand it over
	// before the replay, whose tool-call callbacks are what can start a
	// provisional message for this reply.
	if result != nil && result.Message != nil {
		publishReasoningCarry(sink, result.Message.Name, result.Message.ReasoningModel)
	}
	llm.ReplayToSink(sink, llm.ReplayedResponse{
		Reasoning:  llm.SummaryText(reasoningItems),
		Text:       texts,
		ToolCalls:  result.Message.ToolCalls,
		StopReason: string(status),
	})
	return result, nil
}

// responsesAnswerText returns the answer text of a Responses result: every
// text part except the ```thinking fence a reasoning-only response
// synthesizes for display. That fence is not an answer — sending it back as
// the recovery fragment would re-deliver the reasoning as answer text and
// pick the thinking-only resume prompt's opposite.
func responsesAnswerText(m *llm.Message) string {
	if m == nil {
		return ""
	}
	var b strings.Builder
	for _, p := range m.Parts {
		if p.Type != llm.ContentTypeText {
			continue
		}
		if llm.IsThinkingFence(p.Text) {
			continue
		}
		b.WriteString(p.Text)
	}
	return b.String()
}

// responsesAssistantText is the text an assistant message sends back: its
// text parts joined as llm.TextContent joins them, without the thinking fence.
// The fence duplicates the reasoning items the same model is replayed, and
// handing it to another model would pass this model's reasoning off as an
// answer.
func responsesAssistantText(m llm.Message) string {
	kept := make([]llm.ContentPart, 0, len(m.Parts))
	for _, p := range m.Parts {
		if p.Type == llm.ContentTypeText && llm.IsThinkingFence(p.Text) {
			continue
		}
		kept = append(kept, p)
	}
	return llm.TextContent(kept...)
}

// responsesParamsReplayReasoning reports whether a request sends reasoning back
// to the model: any of its input items is a reasoning item of an earlier reply.
func responsesParamsReplayReasoning(params responses.ResponseNewParams) bool {
	for i := range params.Input.OfInputItemList {
		if params.Input.OfInputItemList[i].OfReasoning != nil {
			return true
		}
	}
	return false
}

func (c *openAIResponsesLLM) ExecuteStructured(ctx context.Context, messages []llm.Message, spec llm.StructuredOutputSpec) (outResult *llm.Result, outErr error) {
	defer func() { outErr = normalizeError(outErr) }()
	if c == nil {
		return nil, fmt.Errorf("nil OpenAI Responses client")
	}
	if !spec.Strict {
		return nil, fmt.Errorf("structured output must be strict")
	}
	if strings.TrimSpace(spec.Name) == "" || len(spec.Schema) == 0 {
		return nil, fmt.Errorf("structured output name and schema are required")
	}
	res, replayed, err := c.executeStructured(ctx, messages, spec)
	if err != nil && replayed && llm.ReasoningReplayRefused(normalizeError(err),
		[]int{http.StatusBadRequest, http.StatusNotFound}, "reasoning", "encrypted", "rs_") {
		// Same one resend Execute makes: see there.
		slog.Warn("openai responses: provider refused the replayed reasoning; resending without it", "model", c.model, "err", err)
		res, _, err = c.executeStructured(ctx, llm.WithoutReasoningCarries(messages), spec)
	}
	return res, err
}

// executeStructured runs one structured-output request for ExecuteStructured,
// reporting whether it replayed reasoning the way execute does.
func (c *openAIResponsesLLM) executeStructured(ctx context.Context, messages []llm.Message, spec llm.StructuredOutputSpec) (*llm.Result, bool, error) {
	ctx, finish := llm.WithRawCacheUsage(ctx)
	params, err := c.newResponseParams(ctx, messages, nil, false)
	if err != nil {
		return nil, false, err
	}
	replayed := responsesParamsReplayReasoning(params)
	params.Text = responses.ResponseTextConfigParam{
		Format: responses.ResponseFormatTextConfigUnionParam{
			OfJSONSchema: &responses.ResponseFormatTextJSONSchemaConfigParam{
				Name:        strings.TrimSpace(spec.Name),
				Description: openaigo.String(strings.TrimSpace(spec.Description)),
				Schema:      spec.Schema,
				Strict:      openaigo.Bool(true),
			},
		},
	}
	// Internal structured calls must not emit deltas into the user-facing stream.
	result, err := c.executeSync(ctx, params)
	return finish(result), replayed, err
}

func (c *openAIResponsesLLM) newResponseParams(ctx context.Context, messages []llm.Message, tools []*llm.Tool, compactionTrigger bool) (responses.ResponseNewParams, error) {
	input := make(responses.ResponseInputParam, 0, len(messages))
	rawInput := make([]any, 0, len(messages)+1)
	hasOpaqueInput := compactionTrigger
	for _, msg := range messages {
		if msg.AgentMessage != nil {
			rawInput = append(rawInput, agentMessageRawInput(msg.AgentMessage))
			hasOpaqueInput = true
			continue
		}
		if msg.Compaction != nil {
			wireType := strings.TrimSpace(msg.Compaction.Type)
			if wireType == "" {
				wireType = "compaction"
			}
			rawInput = append(rawInput, map[string]any{
				"type":              wireType,
				"id":                strings.TrimSpace(msg.Compaction.ID),
				"encrypted_content": msg.Compaction.EncryptedContent,
			})
			hasOpaqueInput = true
			continue
		}
		before := len(input)
		switch msg.Role {
		case llm.RoleSystem:
			content := msg.TextContent()
			if content == "" {
				continue
			}
			input = append(input, responses.ResponseInputItemParamOfMessage(content, responses.EasyInputMessageRoleSystem))
		case llm.RoleDeveloper:
			content := msg.TextContent()
			if content == "" {
				continue
			}
			input = append(input, responses.ResponseInputItemParamOfMessage(content, responses.EasyInputMessageRoleDeveloper))
		case llm.RoleAssistant:
			// An assistant message goes back as the items the model produced,
			// in the order it produced them: its reasoning (to the model that
			// wrote it only), its text, then its calls. These used to be
			// alternatives — a message with calls lost its reasoning and its
			// text, and an answer with reasoning lost the answer — so a model
			// re-derived every step of a tool loop and never saw what it had
			// replied the turn before.
			input = append(input, responseReasoningInputItemsFromMessage(msg, c.model)...)
			if content := responsesAssistantText(msg); content != "" {
				input = append(input, responses.ResponseInputItemParamOfMessage(content, responses.EasyInputMessageRoleAssistant))
			}
			for _, tc := range msg.ToolCalls {
				if strings.TrimSpace(tc.Function.Name) == "" || strings.TrimSpace(tc.ID) == "" {
					continue
				}
				input = append(input, responses.ResponseInputItemParamOfFunctionCall(llm.SanitizeToolCallArguments(tc.Function.Arguments), tc.ID, tc.Function.Name))
			}
		case llm.RoleTool:
			content := msg.TextContent()
			callID := strings.TrimSpace(msg.ToolCallID)
			// A tool result that carries no callID answers no call and is not
			// projected at all; that is the one case where the text item and the
			// image item are skipped together.
			if callID == "" {
				continue
			}
			if content != "" {
				input = append(input, responses.ResponseInputItemParamOfFunctionCallOutput(callID, content))
			}
			// A tool result may carry pixels — a read_file image, an MCP screenshot,
			// a PDF page image — whose parts function_call_output cannot hold: it is
			// text-only, so those parts would be dropped silently and the model would
			// get the note and no image. Project the image parts as a following user
			// message (the shape the Responses API requires for image input),
			// matching the compat and Anthropic paths, which already carry them.
			//
			// A text-only tool result emits nothing here, so its projection is
			// byte-for-byte what it was before and no existing session's prompt
			// prefix shifts.
			if imageParts := toolResultImageParts(msg.Parts); len(imageParts) > 0 {
				userParts := append([]llm.ContentPart{llm.Text("image read from tool result")}, imageParts...)
				projected, perr := openAIResponsesUserContent(userParts)
				if perr != nil {
					return responses.ResponseNewParams{}, perr
				}
				if len(projected) > 0 {
					input = append(input, responses.ResponseInputItemParamOfMessage(projected, responses.EasyInputMessageRoleUser))
				}
			}
		default:
			content, perr := openAIResponsesUserContent(msg.Parts)
			if perr != nil {
				return responses.ResponseNewParams{}, perr
			}
			if len(content) == 0 {
				continue
			}
			input = append(input, responses.ResponseInputItemParamOfMessage(content, responses.EasyInputMessageRoleUser))
		}
		for _, item := range input[before:] {
			var raw any
			if b, err := json.Marshal(item); err == nil && json.Unmarshal(b, &raw) == nil {
				rawInput = append(rawInput, raw)
			}
		}
	}
	if compactionTrigger {
		rawInput = append(rawInput, map[string]any{"type": "compaction_trigger"})
	}

	params := responses.ResponseNewParams{
		Model: c.model,
		Input: responses.ResponseNewParamsInputUnion{
			OfInputItemList: input,
		},
		// The Responses API stores responses server-side by default. Forebrain Harness
		// never references a stored response — it resends the full transcript
		// every turn and uses no previous_response_id — so storing them buys
		// nothing and leaves user transcripts on the provider for no reason.
		// The ChatGPT/Codex backend goes further and rejects the request
		// outright with "Store must be set to false", which made that whole
		// provider unusable.
		Store: openaigo.Bool(false),
	}
	// The Codex backend rejects max_output_tokens outright ("Unsupported
	// parameter"), so it is only sent to endpoints that accept it.
	if !c.codex {
		params.MaxOutputTokens = openaigo.Int(int64(llm.ClipMaxOutputTokens(ctx, int(c.maxTokens))))
	}
	if key := openAIPromptCacheKey(ctx); c.cacheKey && key != "" {
		params.PromptCacheKey = openaigo.String(key)
	}
	extra := cloneJSONMap(c.paramsOverlay)
	if extra == nil {
		extra = map[string]any{}
	}
	if hasOpaqueInput {
		extra["input"] = rawInput
	}
	// The thinking settings are the row's, never this client's: a row that names
	// no level sends none, which is what "Default" means on every other protocol
	// (plan 318 F3). They travel as an extra field rather than through the typed
	// Reasoning param, which is how a row's own keys — summary included — reach
	// the wire as written.
	extra["reasoning"] = responsesReasoningParams(c.paramsOverlay)
	params.SetExtraFields(extra)
	ensureReasoningEncryptedContentIncluded(&params)

	if len(tools) > 0 {
		toolParams := make([]responses.ToolUnionParam, 0, len(tools))
		for _, tool := range tools {
			if tool == nil {
				continue
			}
			// The provider's built-in tool replaces Forebrain Harness's provider-backed web_search
			// function. Advertising both makes the model choose unpredictably
			// and can route a ChatGPT-authenticated search through an unconfigured
			// Tavily/Brave/Baidu/DeepSeek provider.
			if c.webSearch.enabled() && tool.Name() == "web_search" {
				continue
			}
			toolParams = append(toolParams, responses.ToolUnionParam{
				OfFunction: &responses.FunctionToolParam{
					Name:        tool.Name(),
					Description: openaigo.String(tool.Description()),
					Parameters:  tool.InputSchema(),
					// Tool arguments stay non-strict (see compatOpenAITools).
					Strict: openaigo.Bool(false),
				},
			})
		}
		params.Tools = toolParams
	}
	if c.webSearch.enabled() {
		params.Tools = append([]responses.ToolUnionParam{
			responses.ToolParamOfWebSearchPreview(responses.WebSearchToolTypeWebSearchPreview),
		}, params.Tools...)
	}

	return params, nil
}

func agentMessageRawInput(message *llm.AgentMessageState) map[string]any {
	content := make([]map[string]any, 0, len(message.Content))
	for _, item := range message.Content {
		switch item.Type {
		case "input_text":
			content = append(content, map[string]any{"type": "input_text", "text": item.Text})
		case "encrypted_content":
			content = append(content, map[string]any{"type": "encrypted_content", "encrypted_content": item.EncryptedContent})
		}
	}
	out := map[string]any{"type": "agent_message", "author": message.Author, "recipient": message.Recipient, "content": content}
	if id := strings.TrimSpace(message.ID); id != "" {
		out["id"] = id
	}
	return out
}

// Compact asks for the provider's native checkpoint: an ordinary /responses
// request carrying the compaction trigger, whose reply holds the one opaque
// item that stands in for the history. That item can be replayed to this
// provider only; see llm.ContextCompactor.
func (c *openAIResponsesLLM) Compact(ctx context.Context, messages []llm.Message, tools []*llm.Tool) (*llm.CompactResult, error) {
	params, err := c.newResponseParams(ctx, messages, tools, true)
	if err != nil {
		return nil, err
	}
	// A synchronous request gives the same replacement semantics and avoids
	// surfacing compaction bytes through the ordinary assistant stream.
	resp, err := c.remoteCompactResponse(ctx, params)
	if err != nil {
		return nil, err
	}
	if err := validateCompactionStatus(resp.Object, resp.Status); err != nil {
		return nil, err
	}
	items := remoteCompactionItems(resp.Output)
	if len(items) != 1 {
		return nil, fmt.Errorf("openai responses compaction: expected exactly one compaction item, got %d", len(items))
	}
	item := items[0]
	if strings.TrimSpace(item.EncryptedContent) == "" {
		return nil, errors.New("openai responses compaction: checkpoint missing encrypted_content")
	}
	replacement := compactWireOutputToReplacement(resp.Output)
	if len(replacement) == 1 && replacement[0].Compaction != nil {
		replacement = nil
	}
	if len(replacement) == 0 {
		replacement = retainedRemoteMessages(messages, 64_000)
		replacement = append(replacement, llm.Message{Compaction: &llm.CompactionState{
			Type: item.Type, ID: item.ID, EncryptedContent: item.EncryptedContent,
		}})
	}
	return &llm.CompactResult{Messages: replacement, Usage: openAIUsage(resp.Usage.InputTokens, resp.Usage.OutputTokens, resp.Usage.InputTokensDetails.CachedTokens)}, nil
}

type remoteCompactResponse struct {
	Object string            `json:"object"`
	Status string            `json:"status"`
	Output []json.RawMessage `json:"output"`
	Usage  struct {
		InputTokens        int64 `json:"input_tokens"`
		OutputTokens       int64 `json:"output_tokens"`
		InputTokensDetails struct {
			CachedTokens int64 `json:"cached_tokens"`
		} `json:"input_tokens_details"`
	} `json:"usage"`
}

type remoteCompactionItem struct {
	Type             string `json:"type"`
	ID               string `json:"id"`
	EncryptedContent string `json:"encrypted_content"`
}

func (c *openAIResponsesLLM) remoteCompactResponse(ctx context.Context, params responses.ResponseNewParams) (*remoteCompactResponse, error) {
	var resp remoteCompactResponse
	if err := c.client.Post(ctx, "responses", params, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

func validateCompactionStatus(object, status string) error {
	object = strings.TrimSpace(object)
	status = strings.TrimSpace(status)
	if status == "" {
		if object == "response.compaction" {
			return nil
		}
		return fmt.Errorf("openai responses remote v2: response ended with status %q", status)
	}
	if status != string(responses.ResponseStatusCompleted) {
		return fmt.Errorf("openai responses remote v2: response ended with status %q", status)
	}
	return nil
}

func remoteCompactionItems(rawItems []json.RawMessage) []remoteCompactionItem {
	items := make([]remoteCompactionItem, 0, 1)
	for _, raw := range rawItems {
		var item remoteCompactionItem
		if json.Unmarshal(raw, &item) != nil {
			continue
		}
		item.Type = strings.TrimSpace(item.Type)
		switch item.Type {
		case "compaction", "compaction_summary":
			item.ID = strings.TrimSpace(item.ID)
			items = append(items, item)
		}
	}
	return items
}

func compactWireOutputToReplacement(items []json.RawMessage) []llm.Message {
	out := make([]llm.Message, 0, len(items))
	for _, raw := range items {
		var item struct {
			Type             string `json:"type"`
			ID               string `json:"id"`
			Role             string `json:"role"`
			Author           string `json:"author"`
			Recipient        string `json:"recipient"`
			EncryptedContent string `json:"encrypted_content"`
			Content          []struct {
				Type             string `json:"type"`
				Text             string `json:"text"`
				ImageURL         string `json:"image_url"`
				EncryptedContent string `json:"encrypted_content"`
			} `json:"content"`
		}
		if json.Unmarshal(raw, &item) != nil {
			continue
		}
		switch item.Type {
		case "compaction", "compaction_summary":
			if strings.TrimSpace(item.EncryptedContent) == "" {
				continue
			}
			out = append(out, llm.Message{Compaction: &llm.CompactionState{Type: item.Type, ID: item.ID, EncryptedContent: item.EncryptedContent}})
		case "message":
			role := strings.TrimSpace(item.Role)
			if role != llm.RoleUser && role != llm.RoleAssistant {
				continue
			}
			parts := make([]llm.ContentPart, 0, len(item.Content))
			for _, content := range item.Content {
				switch content.Type {
				case "input_text", "output_text":
					parts = append(parts, llm.Text(content.Text))
				case "input_image":
					if content.ImageURL != "" {
						parts = append(parts, llm.ImageURL(content.ImageURL))
					}
				}
			}
			out = append(out, llm.Message{Role: role, Parts: parts})
		case "agent_message":
			content := make([]llm.AgentMessageContent, 0, len(item.Content))
			for _, part := range item.Content {
				if part.Type == "input_text" || part.Type == "encrypted_content" {
					content = append(content, llm.AgentMessageContent{Type: part.Type, Text: part.Text, EncryptedContent: part.EncryptedContent})
				}
			}
			out = append(out, llm.Message{AgentMessage: &llm.AgentMessageState{
				ID: item.ID, Author: item.Author, Recipient: item.Recipient, Content: content,
			}})
		}
	}
	return out
}

func retainedRemoteMessages(messages []llm.Message, budget int) []llm.Message {
	selected, remaining := make([]llm.Message, 0, 8), budget
	for i := len(messages) - 1; i >= 0; i-- {
		if remaining <= 0 {
			continue
		}
		msg := messages[i]
		if msg.AgentMessage != nil {
			if agentMessageIsFinalAnswer(msg.AgentMessage) {
				continue
			}
			cost := max(1, agentMessageTokenCount(msg.AgentMessage))
			if cost > 10_000 || cost > remaining {
				continue
			}
			remaining -= cost
			selected = append(selected, cloneRemoteCompactMessage(msg))
			continue
		}
		if msg.Role != llm.RoleUser || msg.IsMeta {
			continue
		}
		cost := max(1, remoteMessageTextTokenCount(msg))
		if cost > remaining {
			selected = append(selected, truncateRemoteUserMessage(msg, remaining))
			break
		}
		remaining -= cost
		selected = append(selected, cloneRemoteCompactMessage(msg))
	}
	for i, j := 0, len(selected)-1; i < j; i, j = i+1, j-1 {
		selected[i], selected[j] = selected[j], selected[i]
	}
	return selected
}

func remoteMessageTextTokenCount(message llm.Message) int {
	total := 0
	for _, part := range message.Parts {
		if part.Type == llm.ContentTypeText {
			total += llm.EstimateText(part.Text)
		}
	}
	return total
}

func truncateRemoteUserMessage(message llm.Message, budget int) llm.Message {
	remaining := max(0, budget)
	parts := make([]llm.ContentPart, 0, len(message.Parts))
	for _, part := range message.Parts {
		if part.Type != llm.ContentTypeText {
			parts = append(parts, part)
			continue
		}
		if remaining <= 0 {
			continue
		}
		cost := llm.EstimateText(part.Text)
		if cost <= remaining {
			remaining -= cost
			parts = append(parts, part)
			continue
		}
		part.Text = truncateRemoteText(part.Text, remaining)
		parts = append(parts, part)
		remaining = 0
	}
	message.Parts = parts
	return cloneRemoteCompactMessage(message)
}

func agentMessageIsFinalAnswer(message *llm.AgentMessageState) bool {
	return message != nil && len(message.Content) > 0 && message.Content[0].Type == "input_text" && strings.HasPrefix(message.Content[0].Text, "Message Type: FINAL_ANSWER\n")
}

func agentMessageTokenCount(message *llm.AgentMessageState) int {
	if message == nil {
		return 0
	}
	total := 0
	for _, item := range message.Content {
		total += llm.EstimateText(item.Text + item.EncryptedContent)
	}
	return total
}

func cloneRemoteCompactMessage(message llm.Message) llm.Message {
	message.Parts = append([]llm.ContentPart(nil), message.Parts...)
	message.ToolCalls = append([]llm.ToolCall(nil), message.ToolCalls...)
	if message.AgentMessage != nil {
		state := *message.AgentMessage
		state.Content = append([]llm.AgentMessageContent(nil), message.AgentMessage.Content...)
		message.AgentMessage = &state
	}
	return message
}

func truncateRemoteText(text string, budget int) string {
	maxBytes := max(0, budget*4)
	if maxBytes > 0 && len(text) <= maxBytes {
		return text
	}
	leftEnd := compactUTF8PrefixBytes(text, maxBytes/2)
	rightStart := compactUTF8SuffixStart(text, maxBytes-maxBytes/2)
	if rightStart < leftEnd {
		rightStart = leftEnd
	}
	removedTokens := max(0, (len(text)-maxBytes+3)/4)
	return text[:leftEnd] + fmt.Sprintf("…%d tokens truncated…", removedTokens) + text[rightStart:]
}

func compactUTF8PrefixBytes(text string, budget int) int {
	if budget <= 0 {
		return 0
	}
	if len(text) <= budget {
		return len(text)
	}
	end := 0
	for i := range text {
		if i > budget {
			break
		}
		end = i
	}
	return end
}

func compactUTF8SuffixStart(text string, budget int) int {
	if budget <= 0 {
		return len(text)
	}
	target := len(text) - budget
	if target <= 0 {
		return 0
	}
	for i := range text {
		if i >= target {
			return i
		}
	}
	return len(text)
}

func (c *openAIResponsesLLM) executeSync(ctx context.Context, params responses.ResponseNewParams) (*llm.Result, error) {
	result, _, _, _, err := c.executeSyncDetail(ctx, params)
	return result, err
}

// executeSyncDetail is executeSync plus the pieces a sink replay of the whole
// answer needs: the extracted answer text (before the reasoning-only thinking
// fence is synthesized into the message), the reasoning carry items and the
// response status.
func (c *openAIResponsesLLM) executeSyncDetail(ctx context.Context, params responses.ResponseNewParams) (*llm.Result, string, []llm.Item, responses.ResponseStatus, error) {
	resp, err := c.client.Responses.New(ctx, params)
	if err != nil {
		return nil, "", nil, "", err
	}

	content := responseOutputText(resp.Output)
	var reasoningItems []llm.Item
	var toolCalls []llm.ToolCall
	if len(resp.Output) > 0 {
		for _, item := range resp.Output {
			if reasoningItem, ok := extractReasoningCarryItem(item); ok {
				reasoningItems = appendOrReplaceReasoningItem(reasoningItems, reasoningItem)
			}
			// Extract function calls
			if item.Type == "function_call" {
				toolCalls = append(toolCalls, llm.ToolCall{
					ID:   item.CallID,
					Type: "function",
					Function: llm.FunctionCall{
						Name:      item.Name,
						Arguments: item.Arguments,
					},
				})
			}
		}
	}
	reasoning := llm.SummaryText(reasoningItems)

	parts := []llm.ContentPart{}
	if content != "" {
		parts = append(parts, llm.Text(content))
	} else if len(toolCalls) == 0 && strings.TrimSpace(reasoning) != "" {
		parts = append(parts, llm.Text(llm.ThinkingFence(reasoning)))
	}

	msg := llm.Message{
		Role:      llm.RoleAssistant,
		Parts:     parts,
		ToolCalls: toolCalls,
	}
	if carry := llm.Encode(reasoningItems); carry != "" {
		msg.Name = carry
		msg.ReasoningModel = c.model
	}
	result := &llm.Result{Message: &msg}
	// Why the response stopped: an incomplete one names its cause in
	// IncompleteDetails (max_output_tokens / content_filter); any other
	// status is itself the reason. Normalized so the output-limit reason is
	// protocol-neutral.
	if resp.Status == responses.ResponseStatusIncomplete {
		result.StopReason = llm.NormalizeStopReason(resp.IncompleteDetails.Reason)
	} else {
		result.StopReason = llm.NormalizeStopReason(string(resp.Status))
	}
	result.Usage = openAIUsage(
		resp.Usage.InputTokens,
		resp.Usage.OutputTokens,
		resp.Usage.InputTokensDetails.CachedTokens,
	)
	if resp.Status == responses.ResponseStatusCompleted && len(parts) == 0 && len(toolCalls) == 0 {
		return nil, "", nil, "", llm.WithUsageError(fmt.Errorf(
			"openai responses completed without output: id=%s model=%s status=%s input_tokens=%d output_tokens=%d",
			strings.TrimSpace(resp.ID),
			strings.TrimSpace(string(resp.Model)),
			strings.TrimSpace(string(resp.Status)),
			resp.Usage.InputTokens,
			resp.Usage.OutputTokens,
		), result.Usage)
	}
	return result, content, reasoningItems, resp.Status, nil
}

// toolResultImageParts returns the non-text parts of a message: a tool
// result's pixels, which function_call_output cannot carry. It is what tells a
// tool-result projection apart from a plain one.
func toolResultImageParts(parts []llm.ContentPart) []llm.ContentPart {
	var imageParts []llm.ContentPart
	for _, part := range parts {
		if part.Type != llm.ContentTypeText {
			imageParts = append(imageParts, part)
		}
	}
	return imageParts
}

// openAIResponsesUserContent projects one user turn. A PDF a model takes
// natively becomes an input_file item carrying its bytes as a data URL — the
// Responses API's own shape for a document, and the only non-image kind it has
// one for: audio and video have no input item at all, so one reaching here is a
// defect upstream and is refused rather than dropped
// (docs/plan/NATIVE_MEDIA_INPUT_FACTS.md).
func openAIResponsesUserContent(parts []llm.ContentPart) (responses.ResponseInputMessageContentListParam, error) {
	content := make(responses.ResponseInputMessageContentListParam, 0, len(parts))
	for _, part := range parts {
		switch part.Type {
		case llm.ContentTypeText:
			if strings.TrimSpace(part.Text) != "" {
				content = append(content, responses.ResponseInputContentParamOfInputText(part.Text))
			}
		case llm.ContentTypeImageURL:
			imageURL := strings.TrimSpace(part.ImageURL)
			if imageURL == "" {
				continue
			}
			image := responses.ResponseInputContentParamOfInputImage(responses.ResponseInputImageDetailAuto)
			image.OfInputImage.ImageURL = openaigo.String(imageURL)
			content = append(content, image)
		case llm.ContentTypeImageBase64:
			mimeType := strings.TrimSpace(part.MIMEType)
			data := strings.TrimSpace(part.ImageBase64)
			if mimeType == "" || data == "" {
				continue
			}
			image := responses.ResponseInputContentParamOfInputImage(responses.ResponseInputImageDetailAuto)
			image.OfInputImage.ImageURL = openaigo.String("data:" + mimeType + ";base64," + data)
			content = append(content, image)
		case llm.ContentTypeFileBase64:
			kind := llm.NativeMediaKindOfMIME(part.MIMEType)
			if kind != llm.MediaKindPDF {
				return nil, fmt.Errorf("openai responses: the API carries a PDF natively, not a %s file; switch model or detach it", string(kind))
			}
			data := strings.TrimSpace(part.FileBase64)
			if data == "" {
				return nil, errors.New("openai responses: a PDF part carries no bytes")
			}
			file := responses.ResponseInputFileParam{
				FileData: openaigo.String("data:" + strings.TrimSpace(part.MIMEType) + ";base64," + data),
			}
			if name := strings.TrimSpace(part.FileName); name != "" {
				file.Filename = openaigo.String(name)
			}
			content = append(content, responses.ResponseInputContentUnionParam{OfInputFile: &file})
		}
	}
	return content, nil
}

func (c *openAIResponsesLLM) executeStreaming(ctx context.Context, params responses.ResponseNewParams) (*llm.Result, error) {
	sink := llm.StreamSinkFrom(ctx)
	ctx = withOpenAIResponsesStreaming(ctx)
	ctx = llm.WithStreamingRequest(ctx)
	stream := c.client.Responses.NewStreaming(ctx, params)
	defer stream.Close()

	var textBuf strings.Builder
	var reasoningItems []llm.Item
	streamedReasoningByItem := make(map[string]*streamedReasoningState)
	var usage *llm.Usage
	var reportedIn, reportedOut int
	var toolCalls []llm.ToolCall
	toolCallsMap := make(map[string]*llm.ToolCall)
	var toolCallOrder []string
	toolCallIDByItemID := make(map[string]string)
	// readyEmitted guards the once-per-call OnToolCallReady: the arguments
	// frame and the item-done frame may both report the same call.
	readyEmitted := make(map[string]bool)
	webSearchIDs := make(map[string]bool)
	responseStarted := false
	// A stream that ends with neither an output item nor the completed frame
	// produced nothing at all: it is re-sent without streaming, not finished
	// as an empty answer.
	sawOutputItem := false
	sawCompleted := false
	// stopReason is what the terminal frame named, normalized for
	// Result.StopReason: "completed", or an incomplete response's
	// IncompleteDetails.Reason ("max_output_tokens" is a cut-off, which
	// NormalizeStopReason maps onto the output-limit reason).
	stopReason := ""

	if sink != nil && sink.Streamed != nil {
		*sink.Streamed = true
	}
	// The sink's OnEnd is not fired here: Execute owns it for the whole
	// continuation loop, so it fires once per call however many rounds ran.

	for stream.Next() {
		evt := stream.Current()
		switch evt.Type {
		case "response.output_text.delta":
			delta := evt.Delta.OfString
			if delta != "" {
				llm.NotifyResponseStarted(sink, &responseStarted)
			}
			textBuf.WriteString(delta)
			if sink != nil && sink.OnDelta != nil && delta != "" {
				sink.OnDelta(delta)
			}
		case "response.reasoning_summary_text.delta":
			deltaEvt := evt.AsResponseReasoningSummaryTextDelta()
			delta := deltaEvt.Delta
			if delta != "" {
				llm.NotifyResponseStarted(sink, &responseStarted)
			}
			appendReasoningSummaryDelta(streamedReasoningByItem, deltaEvt.ItemID, int(deltaEvt.SummaryIndex), delta)
			// The characters a reader never sees are not part of the
			// thinking: a summary of nothing but them is a thought with
			// nothing to show, and it would draw an empty card. The
			// summary the carry replays keeps them: the service resolves
			// the reasoning item against what it stored.
			if visible := llm.CleanReasoningText(delta); visible != "" && sink != nil && sink.OnReasoningDelta != nil {
				sink.OnReasoningDelta(visible)
			}
		case "response.reasoning_summary_text.done":
			done := evt.AsResponseReasoningSummaryTextDone()
			state := ensureStreamedReasoningState(streamedReasoningByItem, done.ItemID)
			ensureReasoningSummaryIndex(state, int(done.SummaryIndex))
			summaryIdx := int(done.SummaryIndex)
			wasEmpty := state.Summary[summaryIdx] == ""
			wasDone := state.Done[summaryIdx]
			if done.Text != "" {
				if wasEmpty {
					llm.NotifyResponseStarted(sink, &responseStarted)
				}
				state.Summary[summaryIdx] = done.Text
				if wasEmpty {
					if visible := llm.CleanReasoningText(done.Text); visible != "" && sink != nil && sink.OnReasoningDelta != nil {
						sink.OnReasoningDelta(visible)
					}
				}
			}
			if !wasDone {
				state.Done[summaryIdx] = true
			}
			if !wasDone && sink != nil && sink.OnReasoningDone != nil {
				sink.OnReasoningDone()
			}
		case "response.output_item.added":
			added := evt.AsResponseOutputItemAdded()
			sawOutputItem = true
			if added.Item.Type == "web_search_call" {
				llm.NotifyResponseStarted(sink, &responseStarted)
				llm.NotifyExternalContext(ctx)
				webSearchIDs[added.Item.ID] = true
				if sink != nil && sink.OnWebSearch != nil {
					sink.OnWebSearch(added.Item.ID, "", false)
				}
				continue
			}
			if added.Item.Type == "function_call" {
				// A call is model output like a word is: a response that
				// answers with calls alone has started at its first call.
				llm.NotifyResponseStarted(sink, &responseStarted)
				tc := llm.ToolCall{
					ID:   added.Item.CallID,
					Type: "function",
					Function: llm.FunctionCall{
						Name:      added.Item.Name,
						Arguments: added.Item.Arguments,
					},
				}
				toolCallsMap[added.Item.CallID] = &tc
				toolCallOrder = append(toolCallOrder, added.Item.CallID)
				if added.Item.ID != "" {
					toolCallIDByItemID[added.Item.ID] = added.Item.CallID
				}
				continue
			}
			if reasoningItem, ok := extractReasoningCarryItem(added.Item); ok {
				reasoningItems = appendOrReplaceReasoningItem(reasoningItems, reasoningItem)
				mergeReasoningSummaryState(streamedReasoningByItem, reasoningItem)
			}
		case "response.function_call_arguments.delta":
			delta := evt.AsResponseFunctionCallArgumentsDelta()
			callID := toolCallIDByItemID[delta.ItemID]
			if callID == "" {
				continue
			}
			if tc, ok := toolCallsMap[callID]; ok {
				tc.Function.Arguments += delta.Delta
			}
		case "response.function_call_arguments.done":
			done := evt.AsResponseFunctionCallArgumentsDone()
			callID := toolCallIDByItemID[done.ItemID]
			if callID == "" {
				continue
			}
			if tc, ok := toolCallsMap[callID]; ok {
				tc.Function.Arguments = done.Arguments
				if sink != nil && sink.OnToolCallReady != nil && !readyEmitted[callID] {
					readyEmitted[callID] = true
					sink.OnToolCallReady(*tc)
				}
			}
		case "response.output_item.done":
			done := evt.AsResponseOutputItemDone()
			if done.Item.Type == "web_search_call" && webSearchIDs[done.Item.ID] {
				if sink != nil && sink.OnWebSearch != nil {
					sink.OnWebSearch(done.Item.ID, webSearchActionDetail(done.Item.RawJSON()), true)
				}
				continue
			}
			if done.Item.Type == "message" && sink != nil && sink.OnTextBlockDone != nil {
				sink.OnTextBlockDone()
			}
			// Fallback for a call whose arguments-done frame never arrived (or
			// nobody streamed fragments for it): the completed item is final.
			if done.Item.Type == "function_call" && sink != nil && sink.OnToolCallReady != nil && !readyEmitted[done.Item.CallID] {
				tc, exists := toolCallsMap[done.Item.CallID]
				if !exists {
					tc = &llm.ToolCall{
						ID:   done.Item.CallID,
						Type: "function",
						Function: llm.FunctionCall{
							Name:      done.Item.Name,
							Arguments: done.Item.Arguments,
						},
					}
					toolCallsMap[done.Item.CallID] = tc
					toolCallOrder = append(toolCallOrder, done.Item.CallID)
				}
				readyEmitted[done.Item.CallID] = true
				sink.OnToolCallReady(*tc)
			}
			if reasoningItem, ok := extractReasoningCarryItem(done.Item); ok {
				reasoningItems = appendOrReplaceReasoningItem(reasoningItems, reasoningItem)
				mergeReasoningSummaryState(streamedReasoningByItem, reasoningItem)
				// A done reasoning item is complete — its encrypted content has
				// arrived — and it appears in the stream before the calls that
				// follow it. That makes this the moment the reply's reasoning is
				// complete as it stands, and it goes out before those calls'
				// OnToolCallReady, which is where a provisional message is
				// written from the sink.
				publishReasoningCarry(sink, llm.Encode(reasoningItems), c.model)
			}
		case "error":
			streamErr := evt.AsError()
			return nil, llm.NewExecuteError(newOpenAIResponsesStreamError(evt.Type, streamErr.Code, streamErr.Message), usage)
		case "response.failed":
			failed := evt.AsResponseFailed()
			// The failed response carries its own billing: the attempt was
			// real, and its tokens belong on the bill.
			failedUsage := usage
			if failedUsage == nil {
				failedUsage = openAIUsage(
					failed.Response.Usage.InputTokens,
					failed.Response.Usage.OutputTokens,
					failed.Response.Usage.InputTokensDetails.CachedTokens,
				)
			}
			return nil, llm.NewExecuteError(newOpenAIResponsesStreamError(evt.Type, string(failed.Response.Error.Code), failed.Response.Error.Message), failedUsage)
		case "response.completed":
			sawCompleted = true
			stopReason = "completed"
			if evt.Response.Usage.InputTokens > 0 || evt.Response.Usage.OutputTokens > 0 {
				usage = openAIUsage(
					evt.Response.Usage.InputTokens,
					evt.Response.Usage.OutputTokens,
					evt.Response.Usage.InputTokensDetails.CachedTokens,
				)
				if sink != nil && sink.OnUsage != nil {
					totalInput := usage.InputTokens + usage.CacheReadInputTokens
					deltaIn := totalInput - reportedIn
					deltaOut := usage.OutputTokens - reportedOut
					if deltaIn > 0 || deltaOut > 0 {
						sink.OnUsage(deltaIn, deltaOut)
						reportedIn = totalInput
						reportedOut = usage.OutputTokens
					}
				}
				if sink != nil && sink.OnUsageSnapshot != nil {
					totalInput := usage.InputTokens + usage.CacheReadInputTokens
					sink.OnUsageSnapshot(totalInput, usage.OutputTokens)
				}
			}
			// Extract final output if text buffer is empty
			if textBuf.Len() == 0 {
				if content := responseOutputText(evt.Response.Output); content != "" {
					llm.NotifyResponseStarted(sink, &responseStarted)
					textBuf.WriteString(content)
					if sink != nil && sink.OnDelta != nil {
						sink.OnDelta(content)
					}
				}
			}
			for _, item := range evt.Response.Output {
				if reasoningItem, ok := extractReasoningCarryItem(item); ok {
					reasoningItems = appendOrReplaceReasoningItem(reasoningItems, reasoningItem)
					mergeReasoningSummaryState(streamedReasoningByItem, reasoningItem)
				}
			}
			// Collect final function calls from response
			for _, item := range evt.Response.Output {
				if item.Type == "function_call" {
					if _, exists := toolCallsMap[item.CallID]; !exists {
						toolCallsMap[item.CallID] = &llm.ToolCall{
							ID:   item.CallID,
							Type: "function",
							Function: llm.FunctionCall{
								Name:      item.Name,
								Arguments: item.Arguments,
							},
						}
						toolCallOrder = append(toolCallOrder, item.CallID)
					}
				}
			}
			// response.completed is the terminal frame of a Responses stream.
			if sink != nil && sink.OnStopReason != nil {
				sink.OnStopReason("completed")
			}
			if sink != nil && sink.OnMessageStop != nil {
				sink.OnMessageStop()
			}
		case "response.incomplete":
			// An incomplete response is a terminal frame too: the output budget
			// ran out ("max_output_tokens") or the content filter cut it. The
			// usage, output and calls it did produce are final, so they are
			// collected exactly as response.completed does — with the reason
			// taken from IncompleteDetails rather than the status, which says
			// only "incomplete" for both causes.
			incomplete := evt.AsResponseIncomplete()
			sawCompleted = true
			stopReason = incomplete.Response.IncompleteDetails.Reason
			if incomplete.Response.Usage.InputTokens > 0 || incomplete.Response.Usage.OutputTokens > 0 {
				usage = openAIUsage(
					incomplete.Response.Usage.InputTokens,
					incomplete.Response.Usage.OutputTokens,
					incomplete.Response.Usage.InputTokensDetails.CachedTokens,
				)
				if sink != nil && sink.OnUsage != nil {
					totalInput := usage.InputTokens + usage.CacheReadInputTokens
					deltaIn := totalInput - reportedIn
					deltaOut := usage.OutputTokens - reportedOut
					if deltaIn > 0 || deltaOut > 0 {
						sink.OnUsage(deltaIn, deltaOut)
						reportedIn = totalInput
						reportedOut = usage.OutputTokens
					}
				}
				if sink != nil && sink.OnUsageSnapshot != nil {
					totalInput := usage.InputTokens + usage.CacheReadInputTokens
					sink.OnUsageSnapshot(totalInput, usage.OutputTokens)
				}
			}
			// Extract final output if text buffer is empty
			if textBuf.Len() == 0 {
				if content := responseOutputText(incomplete.Response.Output); content != "" {
					llm.NotifyResponseStarted(sink, &responseStarted)
					textBuf.WriteString(content)
					if sink != nil && sink.OnDelta != nil {
						sink.OnDelta(content)
					}
				}
			}
			for _, item := range incomplete.Response.Output {
				if reasoningItem, ok := extractReasoningCarryItem(item); ok {
					reasoningItems = appendOrReplaceReasoningItem(reasoningItems, reasoningItem)
					mergeReasoningSummaryState(streamedReasoningByItem, reasoningItem)
				}
			}
			// Collect final function calls from response
			for _, item := range incomplete.Response.Output {
				if item.Type == "function_call" {
					if _, exists := toolCallsMap[item.CallID]; !exists {
						toolCallsMap[item.CallID] = &llm.ToolCall{
							ID:   item.CallID,
							Type: "function",
							Function: llm.FunctionCall{
								Name:      item.Name,
								Arguments: item.Arguments,
							},
						}
						toolCallOrder = append(toolCallOrder, item.CallID)
					}
				}
			}
			// response.incomplete terminates the stream like completed does.
			if sink != nil && sink.OnStopReason != nil {
				sink.OnStopReason(stopReason)
			}
			if sink != nil && sink.OnMessageStop != nil {
				sink.OnMessageStop()
			}
		}
	}
	if err := stream.Err(); err != nil {
		return nil, llm.NewExecuteError(err, usage)
	}
	if !sawOutputItem && !sawCompleted {
		// The stream closed cleanly without a single output item and without
		// its terminal frame: no answer started, none finished. The request
		// is re-sent without streaming rather than finished as an empty one.
		return nil, llm.NewExecuteError(fmt.Errorf("openai responses: %w", llm.ErrStreamNoEvents), usage)
	}
	reasoningItems = mergeStreamedReasoningItems(reasoningItems, streamedReasoningByItem)
	reasoningText := llm.SummaryText(reasoningItems)

	// Preserve provider emission order. Iterating the map here used to
	// randomize function-call order in the persisted assistant message, which
	// made the following request's otherwise-identical prefix byte-unstable.
	for _, callID := range toolCallOrder {
		if tc := toolCallsMap[callID]; tc != nil {
			toolCalls = append(toolCalls, *tc)
		}
	}

	parts := []llm.ContentPart{}
	if textBuf.Len() > 0 {
		parts = append(parts, llm.Text(textBuf.String()))
	} else if len(toolCalls) == 0 && strings.TrimSpace(reasoningText) != "" {
		parts = append(parts, llm.Text(llm.ThinkingFence(reasoningText)))
	}

	msg := llm.Message{
		Role:      llm.RoleAssistant,
		Parts:     parts,
		ToolCalls: toolCalls,
	}
	if carry := llm.Encode(reasoningItems); carry != "" {
		msg.Name = carry
		msg.ReasoningModel = c.model
	}
	return &llm.Result{Message: &msg, StopReason: llm.NormalizeStopReason(stopReason), Usage: usage}, nil
}

func webSearchActionDetail(raw string) string {
	var item struct {
		Action struct {
			Query   string   `json:"query"`
			Queries []string `json:"queries"`
			URL     string   `json:"url"`
			Pattern string   `json:"pattern"`
			Type    string   `json:"type"`
		} `json:"action"`
	}
	if json.Unmarshal([]byte(raw), &item) != nil {
		return ""
	}
	if item.Action.Query != "" {
		return item.Action.Query
	}
	if len(item.Action.Queries) > 0 {
		detail := item.Action.Queries[0]
		if len(item.Action.Queries) > 1 {
			detail += " ..."
		}
		return detail
	}
	if item.Action.Type == "open_page" || item.Action.Type == "find" || item.Action.Type == "find_in_page" {
		if item.Action.Pattern != "" {
			return fmt.Sprintf("'%s' in %s", item.Action.Pattern, item.Action.URL)
		}
		return item.Action.URL
	}
	return ""
}

func newOpenAIResponsesStreamError(eventType, code, message string) error {
	eventType = strings.TrimSpace(eventType)
	if eventType == "" {
		eventType = "error"
	}
	code = strings.TrimSpace(code)
	message = strings.TrimSpace(message)
	var inner error
	switch {
	case code != "" && message != "":
		inner = fmt.Errorf("openai responses stream %s (%s): %s", eventType, code, message)
	case message != "":
		inner = fmt.Errorf("openai responses stream %s: %s", eventType, message)
	case code != "":
		inner = fmt.Errorf("openai responses stream %s (%s)", eventType, code)
	default:
		inner = fmt.Errorf("openai responses stream %s", eventType)
	}
	// An error or response.failed event inside a stream is a stream event, not
	// an HTTP status rejection: carry its classifiers on APIError so the retry
	// and recovery layers above can tell server trouble from client refusals.
	return &llm.APIError{
		StatusCode:  0,
		Code:        code,
		Type:        code,
		Message:     message,
		Err:         inner,
		StreamEvent: true,
	}
}

// extractTextFromOutputItem returns the text of one output item: every text
// segment of a message item, in order. A message item can hold several
// segments and a refusal segment (which is not text), and the streamed path
// appends every delta it receives, so keeping only the first segment made one
// response read differently depending on how it arrived.
func extractTextFromOutputItem(item responses.ResponseOutputItemUnion) string {
	if item.Type != "message" || len(item.Content) == 0 {
		return ""
	}
	var b strings.Builder
	for _, content := range item.Content {
		// Content is also a union type, check for text or output_text
		llm.LogDebug("openai_responses", fmt.Sprintf("content.Type=%s text_length=%d", content.Type, len(content.Text)))
		if content.Type == "text" || content.Type == "output_text" {
			b.WriteString(content.Text)
		}
	}
	return b.String()
}

// responseOutputText is a response's whole answer text: every text segment of
// every message item, in order, joined exactly as the streamed text deltas
// join — with nothing between them — so a response reads the same whether it
// arrived streamed or not. Only the first segment used to be kept.
func responseOutputText(items []responses.ResponseOutputItemUnion) string {
	var b strings.Builder
	for _, item := range items {
		b.WriteString(extractTextFromOutputItem(item))
	}
	return b.String()
}

type streamedReasoningState struct {
	Summary []string
	Done    []bool
}

func ensureReasoningEncryptedContentIncluded(params *responses.ResponseNewParams) {
	if params == nil {
		return
	}
	if slices.Contains(params.Include, responses.ResponseIncludableReasoningEncryptedContent) {
		return
	}
	params.Include = append(params.Include, responses.ResponseIncludableReasoningEncryptedContent)
}

// responseReasoningInputItemsFromMessage replays the reasoning items msg
// carries, to the model that produced them only: encrypted items are bound to
// it, and another model refuses them.
func responseReasoningInputItemsFromMessage(msg llm.Message, model string) []responses.ResponseInputItemUnionParam {
	if !llm.ReplaysReasoningTo(msg, model) {
		return nil
	}
	payload, ok := llm.Decode(msg.Name)
	if !ok {
		return nil
	}
	items := make([]responses.ResponseInputItemUnionParam, 0, len(payload.Items))
	for _, item := range payload.Items {
		summaryParts := make([]responses.ResponseReasoningItemSummaryParam, 0, len(item.Summary))
		for _, text := range item.Summary {
			if text == "" {
				continue
			}
			summaryParts = append(summaryParts, responses.ResponseReasoningItemSummaryParam{Text: text})
		}
		// An item without encrypted content cannot be replayed: every request
		// sets Store false, so the service kept nothing to resolve an id and a
		// summary against, and sending one makes the whole request fail. The
		// summary alone carries no state the model could resume from.
		if strings.TrimSpace(item.EncryptedContent) == "" {
			continue
		}
		param := responses.ResponseInputItemParamOfReasoning(item.ID, summaryParts)
		if param.OfReasoning != nil && strings.TrimSpace(item.EncryptedContent) != "" {
			param.OfReasoning.EncryptedContent = openaigo.String(strings.TrimSpace(item.EncryptedContent))
		}
		items = append(items, param)
	}
	return items
}

func extractReasoningCarryItem(item responses.ResponseOutputItemUnion) (llm.Item, bool) {
	if item.Type != "reasoning" {
		return llm.Item{}, false
	}
	summary := make([]string, 0, len(item.Summary))
	for _, part := range item.Summary {
		if part.Text == "" {
			continue
		}
		summary = append(summary, part.Text)
	}
	encrypted := strings.TrimSpace(item.EncryptedContent)
	if len(summary) == 0 && encrypted == "" {
		return llm.Item{}, false
	}
	return llm.Item{
		ID:               strings.TrimSpace(item.ID),
		Summary:          summary,
		EncryptedContent: encrypted,
	}, true
}

func appendOrReplaceReasoningItem(items []llm.Item, next llm.Item) []llm.Item {
	if next.ID != "" {
		for i := range items {
			if items[i].ID == next.ID {
				items[i] = mergeReasoningItems(items[i], next)
				return items
			}
		}
	}
	return append(items, next)
}

func mergeReasoningItems(base, next llm.Item) llm.Item {
	if next.ID != "" {
		base.ID = next.ID
	}
	if len(next.Summary) > 0 {
		base.Summary = append([]string(nil), next.Summary...)
	}
	if strings.TrimSpace(next.EncryptedContent) != "" {
		base.EncryptedContent = strings.TrimSpace(next.EncryptedContent)
	}
	return base
}

func ensureStreamedReasoningState(states map[string]*streamedReasoningState, itemID string) *streamedReasoningState {
	if states == nil {
		return nil
	}
	key := strings.TrimSpace(itemID)
	if key == "" {
		key = "__anon__"
	}
	if state, ok := states[key]; ok {
		return state
	}
	state := &streamedReasoningState{}
	states[key] = state
	return state
}

func ensureReasoningSummaryIndex(state *streamedReasoningState, idx int) {
	if state == nil || idx < 0 {
		return
	}
	for len(state.Summary) <= idx {
		state.Summary = append(state.Summary, "")
	}
	for len(state.Done) <= idx {
		state.Done = append(state.Done, false)
	}
}

func appendReasoningSummaryDelta(states map[string]*streamedReasoningState, itemID string, idx int, delta string) {
	state := ensureStreamedReasoningState(states, itemID)
	ensureReasoningSummaryIndex(state, idx)
	if state == nil || idx < 0 {
		return
	}
	state.Summary[idx] += delta
}

func mergeReasoningSummaryState(states map[string]*streamedReasoningState, item llm.Item) {
	if len(item.Summary) == 0 {
		return
	}
	state := ensureStreamedReasoningState(states, item.ID)
	if state == nil {
		return
	}
	if len(state.Summary) == 0 {
		state.Summary = append([]string(nil), item.Summary...)
	}
}

func mergeStreamedReasoningItems(items []llm.Item, states map[string]*streamedReasoningState) []llm.Item {
	if len(states) == 0 {
		return items
	}
	for id, state := range states {
		if state == nil || len(state.Summary) == 0 {
			continue
		}
		if id == "__anon__" {
			items = appendOrReplaceReasoningItem(items, llm.Item{Summary: append([]string(nil), state.Summary...)})
			continue
		}
		found := false
		for i := range items {
			if items[i].ID != id {
				continue
			}
			found = true
			if len(items[i].Summary) == 0 {
				items[i].Summary = append([]string(nil), state.Summary...)
			}
			break
		}
		if !found {
			items = append(items, llm.Item{
				ID:      id,
				Summary: append([]string(nil), state.Summary...),
			})
		}
	}
	return items
}
