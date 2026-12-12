// startplan_transport.go is the Start Plan's transport: the Anthropic client
// sends through it, and it puts the credential and the identity on the
// request.
//
// The Start Plan is not signed. ZCode's own rule returns "no client request
// signing" for the Start Plan's access mode, so this transport has no
// handshake, no signature, no proof of work and no app id — it carries the
// ZCode session JWT in the two headers ZCode's own Anthropic client sends it
// in, and the identity beside it.
//
// The credential is read per request, so a re-login takes effect without a
// rebuild, and it never leaves this file's round trip: the telemetry wrapper
// sits above it and sees the request as the caller wrote it.
package zcode

import (
	"bytes"
	"context"
	"database/sql"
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
func newStartPlanTransport(home string, db *sql.DB, baseURL string, maxOutputTokens int64, effort, defaultEffort string) *startPlanTransport {
	return &startPlanTransport{
		Home:            home,
		DB:              db,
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
	// The credential is the ZCode session JWT, read on every request: a
	// re-login takes effect without a rebuild.
	creds, ok, err := loadCredentials(ctx, t.DB, t.Home)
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
	// The vendor refuses a Start Plan call that carries no device id, so
	// the id is read here, beside the credential.
	mid, err := deviceMid(t.Home)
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
	t.applyClientHeaders(out.Header, ctx, mid)
	out.Header.Set(headerAPIKey, jwt)
	out.Header.Set(headerAuthorization, "Bearer "+jwt)
	return t.baseTransport().RoundTrip(out)
}

// applyClientHeaders puts the client's own headers on the request.
//
// It is the coding plan's identity set minus the signing headers and minus
// the session id, plus the install's device id: the Start Plan path sends no
// session id, and it sends no signature.
func (t *startPlanTransport) applyClientHeaders(header http.Header, ctx context.Context, deviceMid string) {
	header.Set(headerAnthropicVer, zcodeAnthropicVersion)
	header.Set(headerContentType, "application/json")
	header.Set(headerUserAgent, zcodeUserAgent)
	header.Set(headerReferer, zcodeReferer)
	header.Set(headerAppVersion, protocolVersion)
	header.Set(headerTitle, zcodeTitle)
	header.Set(headerReleaseChannel, zcodeReleaseChannel)
	header.Set(headerAgent, zcodeAgent)
	header.Set(headerRequestID, uuid.NewString())
	header.Set(headerTraceID, t.traceIDFor(ctx))
	header.Set(headerSessionType, sessionTypeFor(t.sessionIDFor(ctx)))
	header.Set(headerDeviceMid, deviceMid)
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

var _ http.RoundTripper = (*startPlanTransport)(nil)
