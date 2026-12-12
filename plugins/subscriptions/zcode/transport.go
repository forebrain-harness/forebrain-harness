// transport.go turns an Anthropic request into a ZCode request: the body is
// mapped onto the protocol's own shape, the identity and the credential are
// put on it, the signature is computed, and a refusal is answered with the
// protocol's own retry rules.
//
// The credential and the signature never leave this file's round trip. The
// telemetry wrapper sits above it and sees the request as the caller wrote
// it, because the wrapper is applied to the whole authenticated round trip
// and not to the base transport underneath it.
package zcode

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/subscription"
	"github.com/google/uuid"
)

// The endpoint the protocol answers on, and the path it displays.
const (
	// zcodeInferenceEndpoint is the Anthropic-compatible endpoint.
	zcodeInferenceEndpoint = "https://open.bigmodel.cn/api/anthropic"
	// zcodeInferencePath is the path the endpoint's display path names.
	zcodeInferencePath = "/v1/messages"
)

// The client's own identity, as the protocol states it.
const (
	// zcodeUserAgent is the client the protocol speaks as.
	zcodeUserAgent = "ZCode/4.2.0 ai-sdk/anthropic/3.0.81"
	// zcodeAnthropicVersion is the API version the requests declare.
	zcodeAnthropicVersion = "2023-06-01"
	// zcodeReferer is the site the client came from.
	zcodeReferer = "https://zcode.z.ai"
	// zcodeTitle is the client title the protocol names.
	zcodeTitle = "Z Code@cli"
	// zcodeReleaseChannel is the channel the client speaks from.
	zcodeReleaseChannel = "production"
	// zcodeAgent is the agent the client speaks for.
	zcodeAgent = "glm"
	// zcodeAppID is the app id the signature headers carry.
	zcodeAppID = "zcode"
	// zcodeSessionTypeMain is the session kind an ordinary turn belongs to.
	zcodeSessionTypeMain = "main"
	// zcodeSessionTypeSubagent is the session kind a subagent belongs to.
	zcodeSessionTypeSubagent = "subagent"
	// zcodeSessionTypeOther is the session kind a session this build
	// cannot place belongs to.
	zcodeSessionTypeOther = "other"
	// defaultModelEffort is the thinking level the models offer by
	// default, and the one a request that names none gets.
	defaultModelEffort = "max"
)

// The headers the protocol uses.
const (
	headerAPIKey          = "x-api-key"
	headerAuthorization   = "Authorization"
	headerAnthropicVer    = "anthropic-version"
	headerContentType     = "Content-Type"
	headerUserAgent       = "User-Agent"
	headerReferer         = "HTTP-Referer"
	headerAppVersion      = "X-ZCode-App-Version"
	headerTitle           = "X-Title"
	headerReleaseChannel  = "X-Release-Channel"
	headerAgent           = "X-ZCode-Agent"
	headerRequestID       = "x-request-id"
	headerSessionID       = "x-session-id"
	headerSessionType     = "x-zcode-session-type"
	headerTraceID         = "x-zcode-trace-id"
	headerClientTs        = "X-Client-Ts"
	headerClientVersion   = "X-Client-Version"
	headerClientSig       = "X-Client-Sig"
	headerClientNonce     = "X-Client-Nonce"
	headerClientPow       = "X-Client-Pow"
	headerAppID           = "X-App-Id"
	signingHeaderPrefix   = "X-Client-"
	signingHeaderAppIDKey = "X-App-Id"
)

// The caps this transport keeps.
const (
	// maxRequestBody caps the request body this transport reads: a body
	// larger than this is not a body this build replays.
	maxRequestBody = 32 << 20
	// refusalBodyLimit caps the refusal body read for the
	// classification.
	refusalBodyLimit = 1 << 20
)

// The refusal reasons the protocol names.
const (
	reasonSignatureInvalid = "VERIFY_SIGNATURE_INVALID"
	reasonAPIKeyExpired    = "VERIFY_APIKEY_EXPIRED"
)

// errForeignOrigin says the request names another origin.
//
// The credential and the signature must never travel to a server nobody
// named, so the request fails before either is attached.
var errForeignOrigin = errors.New("zcode: the request names another origin")

// Transport is the authenticated transport the Anthropic client sends
// through.
//
// One transport belongs to one model row: it knows the endpoint, the output
// budget, the thinking level and the machine it runs on.
type Transport struct {
	// Home is the Forebrain home the credential lives under.
	Home string
	// DB is the state database the credential also lives in; nil when the
	// transport has no state handle.
	DB *sql.DB
	// BaseURL is the endpoint the requests go to. Its origin is the only
	// origin a credential may travel to.
	BaseURL string
	// MaxOutputTokens is the output budget a request asks for when the
	// request itself names none.
	MaxOutputTokens int64
	// Effort is the thinking level the row selected, if any.
	Effort string
	// DefaultEffort is the level the model offers by default.
	DefaultEffort string
	// Identity is the machine's identity. The zero value is filled in
	// from the host when the transport is built.
	Identity zcodeIdentity

	base      http.RoundTripper
	cache     *signerCache
	sessionID string
	traceID   string
	now       func() time.Time
	random    io.Reader
}

// newTransport builds the transport of one model row.
func newTransport(home string, db *sql.DB, baseURL string, maxOutputTokens int64, effort, defaultEffort string) *Transport {
	return &Transport{
		Home:            home,
		DB:              db,
		BaseURL:         baseURL,
		MaxOutputTokens: maxOutputTokens,
		Effort:          effort,
		DefaultEffort:   defaultEffort,
		base:            http.DefaultTransport,
		cache:           newSignerCache(nil, nil, nil),
		sessionID:       newSessionID(),
		traceID:         uuid.NewString(),
		now:             time.Now,
		random:          defaultRandomReader,
		Identity:        identityFrom(hostFacts()),
	}
}

// baseTransport is the raw transport every request finally goes through.
//
// It is the standard one: the protocol's own wrapping happens above this
// transport, never below it.
func (t *Transport) baseTransport() http.RoundTripper {
	if t.base != nil {
		return t.base
	}
	return http.DefaultTransport
}

// RoundTrip is the transport the Anthropic client sends through.
//
// The wrapper is applied to the whole authenticated round trip, so the
// watchdog and the telemetry see the request as the caller wrote it — with
// no credential and no signature on it — and the credential-bearing retries
// and the handshake stay below them.
func (t *Transport) RoundTrip(req *http.Request) (*http.Response, error) {
	return llm.WrapHTTPTransport(roundTripperFunc(t.roundTrip)).RoundTrip(req)
}

// roundTripperFunc is a function that is a transport.
type roundTripperFunc func(*http.Request) (*http.Response, error)

// RoundTrip calls the function.
func (f roundTripperFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

// attemptState is what the retry rules remember between the attempts of one
// request.
type attemptState struct {
	// creds is the stored credential the attempts use.
	creds zcodeCredential
	// form is the credential the attempts use, read.
	form zcodeCredentialForm
	// signatureRejections counts the signature refusals so far.
	signatureRejections int
	// patRefreshed says the credential was already replaced once.
	patRefreshed bool
}

// roundTrip performs one request under the protocol's rules.
//
// The layers are separate on purpose: the signature layer answers a refused
// signature, the credential layer answers a refused credential, and neither
// one mistakes the other's refusal for its own.
func (t *Transport) roundTrip(req *http.Request) (*http.Response, error) {
	ctx := req.Context()
	body, err := readRequestBody(req)
	if err != nil {
		return nil, err
	}
	if err := t.checkOrigin(req); err != nil {
		return nil, err
	}
	mapped, err := mapRequestBody(body, t.MaxOutputTokens, t.Effort, t.DefaultEffort)
	if err != nil {
		return nil, err
	}
	creds, err := EnsureFreshCredentials(ctx, subscription.Env{Home: t.Home, DB: t.DB}, CredentialOptions{})
	if err != nil {
		return nil, err
	}
	form, err := parseCredential(creds.PAT)
	if err != nil {
		// A credential this build cannot read must not travel: the request
		// fails closed.
		return nil, err
	}
	state := &attemptState{creds: creds, form: form}
	sessionID := t.sessionIDFor(ctx)
	traceID := t.traceIDFor(ctx)

	for {
		requestID := uuid.NewString()
		resp, err := t.send(ctx, req, mapped, state, sessionID, traceID, requestID, "")
		if err != nil {
			return nil, err
		}
		kind := classifyResponse(resp)
		if kind == refusalNone {
			return resp, nil
		}
		if kind == refusalSignature {
			if state.signatureRejections == 0 {
				// The vendor refused the signature: the material is not
				// the one it expects, so it is thrown away and made
				// again.
				state.signatureRejections++
				t.cache.invalidate(fingerprint(state.form.Credential), t.origin())
				continue
			}
			// A second refusal: this generation signs no more, and the
			// request goes out unsigned.
			t.cache.enterBypass(fingerprint(state.form.Credential), t.origin())
			unsignedID := uuid.NewString()
			t.logSigning("bypass_entered", unsignedID, t.origin(), "signature_rejected")
			return t.send(ctx, req, mapped, state, sessionID, traceID, unsignedID, "signature_rejected")
		}
		// The credential was refused.
		if state.patRefreshed {
			// A second refusal is the credential's answer.
			return resp, nil
		}
		state.patRefreshed = true
		fresh, err := forcePAT(ctx, subscription.Env{Home: t.Home, DB: t.DB}, state.creds, state.creds.PATFingerprint)
		if err != nil {
			return nil, err
		}
		form, err := parseCredential(fresh.PAT)
		if err != nil {
			return nil, err
		}
		state.creds = fresh
		state.form = form
	}
}

// send makes one attempt.
//
// An unsigned attempt is one the protocol allows when the signing material
// cannot be had: the request still goes out, with the credential and without
// a signature.
func (t *Transport) send(ctx context.Context, req *http.Request, body []byte, state *attemptState, sessionID, traceID, requestID, forced string) (*http.Response, error) {
	origin := t.origin()
	signer, err := t.cache.signerFor(ctx, state.form, origin)
	unsigned := forced != ""
	reason := "signed"
	switch {
	case err != nil && !errors.Is(err, errSigningUnavailable):
		// The material cannot be had and cannot be bypassed.
		return nil, err
	case err != nil:
		unsigned = true
		reason = "no_signing_material"
	case signer.bypass:
		unsigned = true
		reason = "bypass"
	}
	if forced != "" {
		reason = forced
	}

	out := req.Clone(ctx)
	out.Header = req.Header.Clone()
	out.Body = io.NopCloser(bytes.NewReader(body))
	out.ContentLength = int64(len(body))
	// The signature of a previous attempt must not survive this one.
	sanitizeSignatureHeaders(out.Header)
	t.applyClientHeaders(out.Header, requestID, sessionID, traceID)
	out.Header.Set(headerAPIKey, state.creds.PAT)
	out.Header.Set(headerAuthorization, "Bearer "+state.creds.PAT)
	if !unsigned {
		ts := t.now().UnixMilli()
		nonce, err := newNonce(t.random)
		if err != nil {
			return nil, err
		}
		proof, err := solveProofOfWork(ctx, proofOfWorkPrefix(state.form.APIKeyID, sessionID, ts), t.random)
		if err != nil {
			return nil, err
		}
		signature := signRequest(signer.private, state.form.APIKeyID, sessionID, ts, nonce)
		applySignatureHeaders(out.Header, signature, nonce, sessionID, ts, proof)
	}
	if unsigned {
		t.logSigning("unsigned_sent", requestID, origin, reason)
	} else {
		t.logSigning("signed_sent", requestID, origin, reason)
	}
	return t.baseTransport().RoundTrip(out)
}

// logSigning emits the one redacted event the protocol's signing makes.
//
// It names the request, the origin and a reason from a short list. It never
// names a credential, a signature, a nonce or a proof of work.
func (t *Transport) logSigning(event, requestID, origin, reason string) {
	llm.LogDebug("zcode.client_signing", fmt.Sprintf("event=%s request_id=%s origin=%s reason=%s", event, requestID, origin, reason))
}

// applyClientHeaders puts the client's own headers on an attempt.
//
// The headers the protocol names are set here; the ones the caller brought —
// an anthropic-beta header among them — are left alone.
func (t *Transport) applyClientHeaders(header http.Header, requestID, sessionID, traceID string) {
	header.Set(headerAnthropicVer, zcodeAnthropicVersion)
	header.Set(headerContentType, "application/json")
	header.Set(headerUserAgent, zcodeUserAgent)
	header.Set(headerReferer, zcodeReferer)
	header.Set(headerAppVersion, protocolVersion)
	header.Set(headerTitle, zcodeTitle)
	header.Set(headerReleaseChannel, zcodeReleaseChannel)
	header.Set(headerAgent, zcodeAgent)
	header.Set(headerRequestID, requestID)
	header.Set(headerSessionID, sessionID)
	header.Set(headerSessionType, sessionTypeFor(sessionID))
	header.Set(headerTraceID, traceID)
	t.Identity.apply(header)
}

// applySignatureHeaders puts the signature of one attempt on it.
func applySignatureHeaders(header http.Header, signature, nonce, sessionID string, ts int64, proof string) {
	header.Set(headerClientTs, strconv.FormatInt(ts, 10))
	header.Set(headerClientVersion, protocolVersion)
	header.Set(headerClientSig, signature)
	header.Set(headerSessionID, sessionID)
	header.Set(headerClientNonce, nonce)
	header.Set(headerAppID, zcodeAppID)
	header.Set(headerClientPow, proof)
}

// sanitizeSignatureHeaders removes the signature material of a previous
// attempt.
//
// Every attempt starts from the caller's own headers, so a stale signature
// can never travel beside a fresh one — and an unsigned attempt carries none
// at all.
func sanitizeSignatureHeaders(header http.Header) {
	for name := range header {
		canonical := http.CanonicalHeaderKey(name)
		if strings.HasPrefix(canonical, signingHeaderPrefix) || canonical == signingHeaderAppIDKey {
			header.Del(name)
		}
	}
}

// checkOrigin refuses a request that is not for this client's origin.
//
// A redirected request to another origin would carry the credential and the
// signature to a server nobody named. The check happens before the
// credential is read and before the base transport runs, so the other server
// receives nothing at all — and the inherited credential headers are cleared
// on the way out.
func (t *Transport) checkOrigin(req *http.Request) error {
	want := t.origin()
	if want == "" {
		return fmt.Errorf("%w: the endpoint is not an address", ErrMalformedResponse)
	}
	got := originOf(req.URL)
	if got != "" && got == want {
		return nil
	}
	// The request names another origin: the credential it inherited is
	// cleared, so nothing of ours travels with it.
	clearCredentialHeaders(req.Header)
	return fmt.Errorf("%w: %s", errForeignOrigin, got)
}

// clearCredentialHeaders removes the headers that carry a credential or a
// signature.
func clearCredentialHeaders(header http.Header) {
	if header == nil {
		return
	}
	header.Del(headerAuthorization)
	header.Del(headerAPIKey)
	sanitizeSignatureHeaders(header)
}

// origin is the scheme and host the requests go to.
func (t *Transport) origin() string {
	return originOf(mustParseURL(t.BaseURL))
}

// originOf is the scheme and host of an address.
func originOf(u *url.URL) string {
	if u == nil {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

// mustParseURL reads an address this build configured itself.
func mustParseURL(raw string) *url.URL {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil
	}
	return parsed
}

// sessionIDFor is the session id one request carries.
//
// The caller's session is used when there is one; otherwise the transport's
// own stable id is, so a signature is never computed over an empty session.
func (t *Transport) sessionIDFor(ctx context.Context) string {
	id := normalizeSessionID(llm.AgentSessionIDFromContext(ctx))
	if id == "" {
		id = t.sessionID
	}
	return id
}

// traceIDFor is the trace id one request carries.
//
// Every request of one execution shares it; a request made outside an
// execution uses the transport's own stable one.
func (t *Transport) traceIDFor(ctx context.Context) string {
	id := traceIDFrom(ctx)
	if id == "" {
		id = t.traceID
	}
	return id
}

// sessionTypeFor names the kind of session a request belongs to.
//
// A subagent's session id says so; a session this build cannot place is
// "other".
func sessionTypeFor(sessionID string) string {
	trimmed := strings.TrimSpace(sessionID)
	switch {
	case strings.HasPrefix(trimmed, "sess_subagent_agent_"), strings.HasPrefix(trimmed, "subagent_agent_"):
		return zcodeSessionTypeSubagent
	case trimmed == "":
		return zcodeSessionTypeOther
	default:
		return zcodeSessionTypeMain
	}
}

// traceCtxKey is the private key the trace id travels under.
//
// It is this package's own: nothing outside it may read or set the trace id.
type traceCtxKey struct{}

// withTraceID attaches a trace id to a context.
func withTraceID(ctx context.Context, id string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, traceCtxKey{}, id)
}

// traceIDFrom reads the trace id off a context.
func traceIDFrom(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	id, _ := ctx.Value(traceCtxKey{}).(string)
	return strings.TrimSpace(id)
}

// readRequestBody reads the request body whole and keeps it replayable.
//
// The body is capped: a body larger than the cap is not one this build
// replays, and reading it would be the memory this transport exists not to
// spend.
func readRequestBody(req *http.Request) ([]byte, error) {
	if req == nil || req.Body == nil {
		return nil, nil
	}
	defer req.Body.Close()
	body, err := io.ReadAll(io.LimitReader(req.Body, maxRequestBody+1))
	if err != nil {
		return nil, fmt.Errorf("zcode: the request body could not be read: %w", err)
	}
	if int64(len(body)) > maxRequestBody {
		return nil, fmt.Errorf("zcode: the request body is larger than %d bytes", maxRequestBody)
	}
	return body, nil
}

// mapRequestBody is the request body as the protocol wants it.
//
// Every member of the caller's body is kept: the protocol adds fields, it
// never removes one. The four it insists on are the two official system
// sections the endpoint's client gate reads, the thinking switch, the
// effort and the output budget.
func mapRequestBody(body []byte, maxOutputTokens int64, effort, defaultEffort string) ([]byte, error) {
	if len(bytes.TrimSpace(body)) == 0 {
		return body, nil
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	var payload map[string]any
	if err := decoder.Decode(&payload); err != nil {
		return nil, fmt.Errorf("%w: the request body is not a JSON object", ErrMalformedResponse)
	}
	if payload == nil {
		return nil, fmt.Errorf("%w: the request body is not a JSON object", ErrMalformedResponse)
	}

	// The thinking switch the protocol insists on.
	thinking := map[string]any{}
	if existing, ok := payload["thinking"].(map[string]any); ok {
		for key, value := range existing {
			thinking[key] = value
		}
	}
	thinking["type"] = "enabled"
	payload["thinking"] = thinking

	// The effort: the caller's own value wins, and a request that names
	// none gets the level the model offers by default.
	outputConfig := map[string]any{}
	if existing, ok := payload["output_config"].(map[string]any); ok {
		for key, value := range existing {
			outputConfig[key] = value
		}
	}
	if current, ok := outputConfig["effort"].(string); !ok || strings.TrimSpace(current) == "" {
		level := strings.TrimSpace(effort)
		if level == "" {
			level = strings.TrimSpace(defaultEffort)
		}
		if level == "" {
			level = defaultModelEffort
		}
		outputConfig["effort"] = level
	}
	payload["output_config"] = outputConfig

	// The output budget: the caller's own value wins, and a request that
	// names none gets the row's.
	if _, ok := payload["max_tokens"]; !ok && maxOutputTokens > 0 {
		payload["max_tokens"] = maxOutputTokens
	}

	// The system opens with the vendor's two official sections on both
	// paths: the endpoint's client gate matches them byte for byte.
	payload["system"] = startPlanSystem(payload["system"])

	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("%w: the request body could not be written", ErrMalformedResponse)
	}
	return encoded, nil
}

// refusalKind says what a refusal was about.
type refusalKind int

const (
	// refusalNone says the response was not a refusal this transport acts
	// on.
	refusalNone refusalKind = iota
	// refusalSignature says the vendor refused the signature.
	refusalSignature
	// refusalCredential says the vendor refused the credential.
	refusalCredential
)

// zcodeRefusal is the envelope a refusal carries.
//
// Every field the protocol names is read: the vendor states the reason in
// one place or another, and a reason this build does not read is a reason it
// cannot act on.
type zcodeRefusal struct {
	Code   json.RawMessage `json:"code"`
	Msg    string          `json:"msg"`
	Reason string          `json:"reason"`
	Data   struct {
		Reason string `json:"reason"`
	} `json:"data"`
	Error struct {
		Reason  string `json:"reason"`
		Message string `json:"message"`
	} `json:"error"`
}

// reasons are the texts a refusal may state its reason in.
func (r zcodeRefusal) reasons() []string {
	return []string{r.Msg, r.Reason, r.Data.Reason, r.Error.Reason, r.Error.Message}
}

// signatureRejected says the vendor refused the signature.
//
// The two reasons the protocol names are the whole test: a refusal that
// names neither is not about the signature, and treating it as one would
// hide a dead sign-in behind a signature refresh.
func (r zcodeRefusal) signatureRejected() bool {
	for _, reason := range r.reasons() {
		trimmed := strings.TrimSpace(reason)
		if strings.Contains(trimmed, reasonSignatureInvalid) || strings.Contains(trimmed, reasonAPIKeyExpired) {
			return true
		}
	}
	return false
}

// classifyResponse says what a response was.
//
// Only a refusal is read: a successful answer is a stream this transport
// never buffers. A refusal that names one of the protocol's signature
// reasons is about the signature; every other refusal of the credential —
// the provider's own credential code among them — is about the credential.
func classifyResponse(resp *http.Response) refusalKind {
	if resp == nil {
		return refusalNone
	}
	if resp.StatusCode != http.StatusUnauthorized && resp.StatusCode != http.StatusForbidden {
		return refusalNone
	}
	envelope, ok := readRefusalEnvelope(resp)
	if !ok {
		return refusalCredential
	}
	if envelope.signatureRejected() {
		return refusalSignature
	}
	return refusalCredential
}

// readRefusalEnvelope reads the refusal body and puts it back.
//
// The body is capped and restored, so the client that gets the response reads
// the same bytes this transport classified.
func readRefusalEnvelope(resp *http.Response) (zcodeRefusal, bool) {
	var envelope zcodeRefusal
	if resp.Body == nil {
		return envelope, false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, refusalBodyLimit+1))
	_ = resp.Body.Close()
	if err != nil {
		return envelope, false
	}
	if int64(len(body)) > refusalBodyLimit {
		body = body[:refusalBodyLimit]
	}
	resp.Body = io.NopCloser(bytes.NewReader(body))
	if err := json.Unmarshal(body, &envelope); err != nil {
		return envelope, false
	}
	return envelope, true
}
