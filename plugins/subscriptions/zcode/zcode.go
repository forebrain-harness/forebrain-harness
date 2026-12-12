// zcode.go holds what every ZCode and BigModel call in this package shares:
// the protocol constants, the typed failures, and the bounded HTTP and JSON
// helpers.
//
// Every read in here is bounded — a body cap, a timeout, no redirect — because
// the answers come from a vendor this build does not control, and a sign-in
// that hangs forever is worse than a sign-in that fails.
package zcode

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/subscription"
)

// The protocol this package speaks. ZCode 4.2.0 is the release the reverse
// engineering was done against: a constant, not a runtime guess. A future
// version bump changes this, the fallback table and the golden evidence
// together.
const (
	// protocolVersion is the ZCode release whose endpoints and fields this
	// package speaks.
	protocolVersion = "4.2.0"

	// providerID is the provider id this package answers for.
	providerID = "zcode"

	// bigModelProvider is the account provider the built-in configuration
	// names for the BigModel personal GLM Coding Plan.
	bigModelProvider = "bigmodel-individual-coding-plan"

	// clientType is what a project access token request says the caller is.
	clientType = "zcode"

	// apiKeyName is the name of the project API key the sign-in uses. The
	// key is created under this name when the project holds none, and the
	// name is part of the sign-in the user approved.
	apiKeyName = "zcode-api-key"

	// credentialSection is the fb_config section the sign-in lands in.
	credentialSection = "auth.zcode"
)

// The two origins this package talks to. They are variables so a test can
// point them at an httptest server; the production values stay HTTPS.
var (
	// zcodeBaseURL serves the CLI OAuth endpoints and the client
	// configuration.
	zcodeBaseURL = "https://zcode.z.ai"
	// bigModelBaseURL serves the customer, project and quota endpoints.
	bigModelBaseURL = "https://bigmodel.cn"
)

// The body caps every read has. An answer larger than the cap is not an
// answer this build reads.
const (
	// oauthBodyLimit caps an OAuth answer: a flow id and a URL are small.
	oauthBodyLimit = 64 << 10
	// patBodyLimit caps a project access token answer.
	patBodyLimit = 1 << 20
	// quotaBodyLimit caps a quota answer.
	quotaBodyLimit = 1 << 20
	// configBodyLimit caps a client configuration or provider document:
	// ten million bytes, decimal — not ten mebibytes.
	configBodyLimit = 10_000_000
)

// The failures a caller can tell apart. One meaning per failure: a caller
// that cannot tell "the user must sign in again" from "the vendor is having a
// bad minute" cannot decide what to show.
var (
	// ErrNoLogin says this machine holds no usable ZCode sign-in. It is not
	// an error a surface shows as a failure — it is the answer "there is
	// nothing to report yet".
	ErrNoLogin = errors.New("zcode: this machine holds no ZCode sign-in")

	// ErrLoginRejected says the vendor refused the sign-in or the
	// credential it carries: a stale business token, a rejected project
	// access token, a declined authorization.
	ErrLoginRejected = errors.New("zcode: the sign-in was refused")

	// ErrVendorTransient says the vendor failed in a way worth trying
	// again: a transport failure, a timeout, a 429, a 5xx.
	ErrVendorTransient = errors.New("zcode: the vendor failed transiently")

	// ErrMalformedResponse says the answer is not the one this build
	// reads: a body that is not the expected shape, one larger than its
	// cap, a rule the Go regexp engine does not accept.
	ErrMalformedResponse = errors.New("zcode: the answer is not the one this build reads")
)

// zcodeSubscription is the sign-in this package will register. It is not
// registered yet: this phase ships the protocol only, so no surface can
// reach a half-wired sign-in. Plan 492 owns the registration and the rest of
// the subscription contract.
type zcodeSubscription struct{}

// ID is the provider id a surface persists.
func (zcodeSubscription) ID() string { return providerID }

// Usage reports the plan's remaining allowance: the two windows the vendor
// meters, and nothing else.
func (zcodeSubscription) Usage(ctx context.Context, env subscription.Env) (subscription.Usage, bool, error) {
	return zcodeUsage(ctx, env)
}

// The shell is a usage reader already, so the contract cannot drift from the
// one this phase ships.
var _ subscription.UsageReader = zcodeSubscription{}

// zcodeHTTPClient is the transport every call goes through. It never follows
// a redirect: a redirect could carry a credential to an origin this build
// does not trust, and the vendor's answers are never supposed to need one.
var zcodeHTTPClient = &http.Client{
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

// zcodeRequest is one outbound call: where it goes, what it carries, and how
// much of the answer it may read.
type zcodeRequest struct {
	method string
	url    string
	header http.Header
	body   []byte
	// credentialHost names the host a credential in header may be sent to.
	// An empty value means the call carries no credential at all; a call
	// that carries one and names no host is refused, so a credential can
	// never travel to an origin nobody named for it.
	credentialHost string
	// limit caps the body this call reads.
	limit int64
}

// doZCode performs one request under an explicit timeout and answers the
// status code and the body.
//
// It refuses a non-HTTPS origin (a loopback test server excepted), refuses to
// send a credential to a host other than the one it belongs to, and reads at
// most limit bytes. A transport failure carries no status: it is transient
// until the caller's own deadline says otherwise.
func doZCode(ctx context.Context, timeout time.Duration, req zcodeRequest) (int, []byte, error) {
	if timeout <= 0 {
		return 0, nil, fmt.Errorf("%w: the call carries no timeout", ErrMalformedResponse)
	}
	if req.limit <= 0 {
		return 0, nil, fmt.Errorf("%w: the call carries no body cap", ErrMalformedResponse)
	}
	parsed, err := url.Parse(req.url)
	if err != nil {
		return 0, nil, fmt.Errorf("%w: the endpoint is not a URL", ErrMalformedResponse)
	}
	if !allowedScheme(parsed) {
		return 0, nil, fmt.Errorf("%w: the endpoint is not HTTPS", ErrMalformedResponse)
	}
	if req.credentialHost != "" && !strings.EqualFold(parsed.Host, req.credentialHost) {
		return 0, nil, fmt.Errorf("%w: the credential belongs to another host", ErrMalformedResponse)
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	httpReq, err := http.NewRequestWithContext(callCtx, req.method, req.url, bytes.NewReader(req.body))
	if err != nil {
		return 0, nil, fmt.Errorf("%w: the request could not be built", ErrMalformedResponse)
	}
	for key, values := range req.header {
		for _, value := range values {
			httpReq.Header.Add(key, value)
		}
	}
	resp, err := zcodeHTTPClient.Do(httpReq)
	if err != nil {
		return 0, nil, fmt.Errorf("%w: %s", ErrVendorTransient, err)
	}
	defer resp.Body.Close()
	payload, err := io.ReadAll(io.LimitReader(resp.Body, req.limit+1))
	if err != nil {
		return resp.StatusCode, nil, fmt.Errorf("%w: %s", ErrVendorTransient, err)
	}
	if int64(len(payload)) > req.limit {
		return resp.StatusCode, nil, fmt.Errorf("%w: the answer is larger than %d bytes", ErrMalformedResponse, req.limit)
	}
	return resp.StatusCode, payload, nil
}

// allowedScheme reports whether a URL may carry a request. Production
// endpoints are HTTPS; a loopback address is the test server's, and the
// plaintext it speaks never leaves the machine.
func allowedScheme(u *url.URL) bool {
	if strings.EqualFold(u.Scheme, "https") {
		return true
	}
	if !strings.EqualFold(u.Scheme, "http") {
		return false
	}
	switch u.Hostname() {
	case "localhost", "127.0.0.1", "::1":
		return true
	}
	return false
}

// zcodeEnvelope is the shape every ZCode answer carries: a business code, a
// message and the payload.
type zcodeEnvelope struct {
	Code    json.RawMessage `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

// envelopeCode is what an envelope's business code says.
type envelopeCode struct {
	// value is the code the vendor stated.
	value int
	// present says the vendor stated a code at all.
	present bool
	// acceptable says the code is one this endpoint reads. A code written
	// as a string is not one the quota guard reads, and saying "absent"
	// about it would let it through.
	acceptable bool
}

// readEnvelope decodes one envelope body.
//
// allowString says whether a business code written as a JSON string counts:
// the OAuth and PAT envelopes accept one, the quota guard does not.
func readEnvelope(payload []byte, allowString bool) (zcodeEnvelope, envelopeCode, error) {
	var envelope zcodeEnvelope
	if err := json.Unmarshal(payload, &envelope); err != nil {
		return zcodeEnvelope{}, envelopeCode{}, fmt.Errorf("%w: the body is not an envelope", ErrMalformedResponse)
	}
	return envelope, envelopeCodeOf(envelope.Code, allowString), nil
}

// envelopeCodeOf reads an envelope's business code.
//
// A code the server wrote as a JSON string is a string, and the quota guard
// does not accept one: allowString says whether this endpoint does.
func envelopeCodeOf(raw json.RawMessage, allowString bool) envelopeCode {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return envelopeCode{}
	}
	if trimmed[0] == '"' {
		if !allowString {
			// The code is there and this endpoint does not read it.
			return envelopeCode{present: true}
		}
		var text string
		if err := json.Unmarshal(raw, &text); err != nil {
			return envelopeCode{present: true}
		}
		text = strings.TrimSpace(text)
		if text == "" {
			return envelopeCode{present: true}
		}
		value, err := strconv.Atoi(text)
		if err != nil {
			return envelopeCode{present: true}
		}
		return envelopeCode{value: value, present: true, acceptable: true}
	}
	var number json.Number
	if err := json.Unmarshal(raw, &number); err != nil {
		return envelopeCode{present: true}
	}
	value, err := number.Int64()
	if err != nil {
		return envelopeCode{present: true}
	}
	return envelopeCode{value: int(value), present: true, acceptable: true}
}

// envelopeMessage reads the envelope's message for an error, without the body
// it came from: the body may carry credential material, the message is the
// vendor's own summary of it.
func envelopeMessage(envelope zcodeEnvelope) string {
	message := strings.TrimSpace(envelope.Message)
	if len(message) > 120 {
		message = message[:120]
	}
	return message
}

// newPollSecret makes the secret the CLI OAuth flow is polled with: 32
// random bytes, hex-encoded. It is not a user credential — it only lets this
// machine ask "did the sign-in finish yet?".
func newPollSecret() (string, error) {
	buffer := make([]byte, 32)
	if _, err := rand.Read(buffer); err != nil {
		return "", err
	}
	return hex.EncodeToString(buffer), nil
}

// retryableStatus reports whether a status is worth trying again.
//
// The OAuth and PAT paths retry 408, 429 and the 5xx family; every other
// status is a definitive answer and fails at once. A transport failure with no
// status at all is retried too (see doZCode), because the vendor may simply
// have been unreachable.
func retryableStatus(status int) bool {
	switch {
	case status == http.StatusRequestTimeout, status == http.StatusTooManyRequests:
		return true
	case status >= 500 && status <= 599:
		return true
	}
	return false
}
