// startplan_transport.go is the Start Plan's transport: the Anthropic client
// sends through it, and it puts the credential, the official client's own
// identity and the official request shape on the request.
//
// The Start Plan is not signed. ZCode's own rule returns "no client request
// signing" for the Start Plan's access mode, so this transport has no
// handshake, no signature, no proof of work and no app id — it carries the
// ZCode session JWT in Authorization alone, and the identity beside it.
//
// The vendor's endpoint runs an official-client gate: the desktop client's
// user agent and its two official system sections must be on the request,
// or the vendor answers "unsupported client" (405, code 3012). The mapping
// that puts them there lives in startplan_prompt.go, and the business
// refusals the endpoint answers with — its own {"code":…,"msg":…} envelope —
// are rewritten into the Anthropic error envelope on the way out, so the
// client reads a refusal as an error instead of a broken stream. A streamed
// success passes through here unbuffered.
//
// The credential is read per request, so a re-login takes effect without a
// rebuild, and it never leaves this file's round trip: the telemetry wrapper
// sits above it and sees the request as the caller wrote it.
package zcode

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/google/uuid"
)

// startPlanTransport is the transport the Anthropic client sends through.
//
// One transport belongs to one model row: it knows the endpoint, the output
// budget, the thinking level and the machine it runs on.
type startPlanTransport struct {
	// Home is the Forebrain home the credential lives under.
	Home string
	// DB is the state database the credential also lives in; nil when the
	// transport has no state handle.
	DB *sql.DB
	// Store is the record the session token is read from: the BigModel
	// sign-in's, or the Global one's own.
	Store credentialStore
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
	sessionID string
	traceID   string
}

// newStartPlanTransport builds the transport of one Start Plan model row.
func newStartPlanTransport(home string, db *sql.DB, baseURL string, maxOutputTokens int64, effort, defaultEffort string, store credentialStore) *startPlanTransport {
	return &startPlanTransport{
		Home:            home,
		DB:              db,
		Store:           store,
		BaseURL:         baseURL,
		MaxOutputTokens: maxOutputTokens,
		Effort:          effort,
		DefaultEffort:   defaultEffort,
		base:            http.DefaultTransport,
		sessionID:       newSessionID(),
		traceID:         uuid.NewString(),
		Identity:        identityFrom(hostFacts()),
	}
}

// baseTransport is the raw transport every request finally goes through.
func (t *startPlanTransport) baseTransport() http.RoundTripper {
	if t.base != nil {
		return t.base
	}
	return http.DefaultTransport
}

// RoundTrip is the transport the Anthropic client sends through.
//
// The wrapper is applied to the whole round trip, so the watchdog and the
// telemetry see the request as the caller wrote it — with no credential on it —
// and the credential-bearing work stays below them.
func (t *startPlanTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return llm.WrapHTTPTransport(roundTripperFunc(t.roundTrip)).RoundTrip(req)
}

// roundTrip performs one request.
func (t *startPlanTransport) roundTrip(req *http.Request) (*http.Response, error) {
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
	// The credential is the ZCode session JWT, read on every request from
	// this transport's own store: a re-login takes effect without a
	// rebuild.
	creds, ok, err := t.Store.load(ctx, t.DB, t.Home)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrNoLogin
	}
	jwt := strings.TrimSpace(creds.JWT)
	if jwt == "" {
		return nil, ErrNoLogin
	}
	// The device id names this install inside metadata.user_id, the place
	// the official client puts it: the inference request itself carries no
	// device header — only the plan's balance read does.
	mid, err := deviceMid(t.Home)
	if err != nil {
		return nil, err
	}
	mapped, err = mapStartPlanBody(mapped, mid, t.sessionIDFor(ctx))
	if err != nil {
		return nil, err
	}
	out := req.Clone(ctx)
	out.Header = req.Header.Clone()
	out.Body = io.NopCloser(bytes.NewReader(mapped))
	out.ContentLength = int64(len(mapped))
	// A signature of another path must not travel here: this path signs
	// nothing, and the coding plan's signature headers must not leak into
	// it.
	sanitizeSignatureHeaders(out.Header)
	t.applyClientHeaders(out.Header, ctx)
	// The account credential travels in Authorization alone: the official
	// request sends no key header, so the SDK's own is removed here.
	out.Header.Set(headerAuthorization, "Bearer "+jwt)
	out.Header.Del(headerAPIKey)
	resp, err := t.baseTransport().RoundTrip(out)
	if err != nil {
		return nil, err
	}
	return mapStartPlanResponse(resp), nil
}

// applyClientHeaders puts the official desktop client's headers on the
// request.
//
// The vendor's gate reads the user agent, so the Start Plan speaks with the
// desktop client's form of them (the coding plan's CLI form stays in
// transport.go's constants), and it names the session, the query and the
// trace the way the desktop client does. It sends no signature and no
// device header.
func (t *startPlanTransport) applyClientHeaders(header http.Header, ctx context.Context) {
	header.Set(headerAnthropicVer, zcodeAnthropicVersion)
	header.Set(headerContentType, "application/json")
	header.Set(headerUserAgent, startPlanUserAgent)
	header.Set(headerReferer, zcodeReferer)
	header.Set(headerAppVersion, protocolVersion)
	header.Set(headerTitle, startPlanTitle)
	header.Set(headerReleaseChannel, zcodeReleaseChannel)
	header.Set(headerAgent, zcodeAgent)
	header.Set(headerRequestID, uuid.NewString())
	header.Set(headerTraceID, t.traceIDFor(ctx))
	sessionID := t.sessionIDFor(ctx)
	header.Set(headerSessionType, sessionTypeFor(sessionID))
	if sessionID != "" {
		header.Set(headerSessionID, sessionID)
	}
	header.Set(headerQueryID, uuid.NewString())
	header.Set(headerQuerySource, startPlanQuerySource)
	t.Identity.apply(header)
}

// sessionIDFor is the session one request belongs to.
//
// The caller's session is used when there is one; otherwise the transport's
// own stable id is.
func (t *startPlanTransport) sessionIDFor(ctx context.Context) string {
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
func (t *startPlanTransport) traceIDFor(ctx context.Context) string {
	id := traceIDFrom(ctx)
	if id == "" {
		id = t.traceID
	}
	return id
}

// checkOrigin refuses a request that is not for this client's origin.
//
// A redirected request to another origin would carry the credential to a
// server nobody named. The check happens before the credential is read and
// before the base transport runs, so the other server receives nothing at
// all — and the inherited credential headers are cleared on the way out.
func (t *startPlanTransport) checkOrigin(req *http.Request) error {
	want := originOf(mustParseURL(t.BaseURL))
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

// startPlanBodyEnvelope is the body the Start Plan endpoint answers its
// business refusals with. The client gate's refusal and an empty plan
// bucket arrive in it; the Anthropic client cannot read it, so the round
// trip rewrites it before handing the response on.
type startPlanBodyEnvelope struct {
	Code json.Number `json:"code"`
	Msg  string      `json:"msg"`
}

// startPlanErrorEnvelope is the Anthropic error envelope the rewritten
// refusals travel in.
type startPlanErrorEnvelope struct {
	Type  string               `json:"type"`
	Error startPlanErrorDetail `json:"error"`
}

// startPlanErrorDetail is the envelope's error body.
type startPlanErrorDetail struct {
	Type    string `json:"type"`
	Message string `json:"message"`
}

// mapStartPlanResponse is the response as the Anthropic client reads it.
//
// The endpoint answers a business refusal in its own {"code":…,"msg":…}
// envelope, a body the stream parser cannot read. The gate's refusal keeps
// its 405; a business refusal a success carried — an empty plan bucket
// (code 1005) becomes 402 Payment Required, the status an exhausted balance
// is, and any other non-zero code becomes 400 Bad Request — never keeps its
// 2xx: a success status over an error envelope is a body the client reads
// as a broken stream, exactly what this mapping exists to prevent. All of
// them travel in the Anthropic error envelope, with the vendor's own
// message. Every other answer — the credential refusals 401 and 403 among
// them — passes through untouched for the classification above this
// transport, and a streamed success is never buffered here: it is the
// stream the client reads as it arrives.
func mapStartPlanResponse(resp *http.Response) *http.Response {
	if resp == nil {
		return nil
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 &&
		strings.Contains(resp.Header.Get(headerContentType), "text/event-stream") {
		return resp
	}
	envelope, ok := readStartPlanBodyEnvelope(resp)
	if !ok {
		return resp
	}
	code, err := envelope.Code.Int64()
	if err != nil || code == 0 {
		return resp
	}
	switch {
	case resp.StatusCode == http.StatusMethodNotAllowed && code == startPlanClientGateCode:
		// The gate refused the request: the status is the vendor's own
		// verdict and stays it.
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		if code == startPlanInsufficientCode {
			resp.StatusCode = http.StatusPaymentRequired
		} else {
			resp.StatusCode = http.StatusBadRequest
		}
	default:
		return resp
	}
	rewriteStartPlanBody(resp, envelope.Msg)
	return resp
}

// readStartPlanBodyEnvelope reads the refusal body and puts it back.
//
// The body is capped and restored, so the client that gets the response
// reads the same bytes this transport read. A body that is not the
// envelope leaves the response as it came.
func readStartPlanBodyEnvelope(resp *http.Response) (startPlanBodyEnvelope, bool) {
	var envelope startPlanBodyEnvelope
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

// rewriteStartPlanBody replaces the response body with one Anthropic error
// envelope carrying the vendor's own message.
func rewriteStartPlanBody(resp *http.Response, message string) {
	body, err := json.Marshal(startPlanErrorEnvelope{
		Type:  "error",
		Error: startPlanErrorDetail{Type: "invalid_request_error", Message: message},
	})
	if err != nil {
		// Strings marshal; the body read above stays in place.
		return
	}
	resp.Body = io.NopCloser(bytes.NewReader(body))
	resp.ContentLength = int64(len(body))
	resp.Header.Set(headerContentType, "application/json")
}

var _ http.RoundTripper = (*startPlanTransport)(nil)
