// transport.go is where a Chat Completions request becomes a QKey relay
// request: the body is signed as it stands, the relay's header set is put on
// it, and a refusal is answered with the relay's own wording instead of its
// raw body.
//
// The credential is read from Forebrain's own store, never from QKey's key
// chain at request time: the key chain is read at sign-in, and again once
// after a refusal, because a re-activated card seals a new token.
package qkey

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/subscription"
)

// ErrCredentialExpired answers a request the relay refused twice: the
// credential it carries is no longer the one the relay accepts.
var ErrCredentialExpired = errors.New("qkey: QKey's credential is no longer accepted")

// errNoToken answers a credential that holds no token to sign a request
// with.
var errNoToken = errors.New("qkey: the stored credential holds no token; run /connect to sign in")

// Transport signs every request the Chat Completions client builds and sends
// it to QKey's relay.
type Transport struct {
	// Home is the Forebrain Harness home the credential file sits under.
	Home string
	// DB is the state database the credential also lives in; nil when the
	// transport has no state handle.
	DB *sql.DB

	base http.RoundTripper
}

// SetBase receives the client's own transport chain (reasoning
// normalization, usage accounting, …); the plugin sits outside all of it.
func (t *Transport) SetBase(base http.RoundTripper) { t.base = base }

// OwnsUserAgent reports that this transport installs the User-Agent itself.
// The relay reads the agent to know which client is calling.
func (t *Transport) OwnsUserAgent() bool { return true }

func (t *Transport) roundTripper() http.RoundTripper {
	if t.base != nil {
		return t.base
	}
	return http.DefaultTransport
}

// RoundTrip signs the request, sends it, and answers a refusal with the
// relay's own wording.
func (t *Transport) RoundTrip(req *http.Request) (*http.Response, error) {
	body, err := io.ReadAll(io.LimitReader(req.Body, 32<<20))
	if req.Body != nil {
		_ = req.Body.Close()
	}
	if err != nil {
		return nil, err
	}
	action, err := relayActionFor(req.URL.Path)
	if err != nil {
		return nil, err
	}
	model := modelOf(body)
	credential, ok, err := loadCredential(req.Context(), t.DB, t.Home)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errors.New("qkey: no QKey credential is stored; run /connect to sign in")
	}
	return relaySend(req.Context(), credential, t.refreshCredential, func(credential Credential) (*http.Response, error) {
		return t.send(req, action, model, body, credential)
	})
}

// relaySend performs one relay request and answers a refusal of the
// credential the one way the relay allows: the credential is read out of
// QKey's own store again — a re-activated card seals a new token — and the
// request is sent one more time. A second refusal is the credential's
// answer.
func relaySend(ctx context.Context, credential Credential, refresh func(context.Context) (Credential, error), send func(Credential) (*http.Response, error)) (*http.Response, error) {
	resp, err := send(credential)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusForbidden {
		return resp, nil
	}
	refusal := readRefusal(resp)
	if !refusal.credentialRefused() {
		return nil, refusal
	}
	refreshed, err := refresh(ctx)
	if err != nil {
		return nil, refusal
	}
	resp, err = send(refreshed)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusForbidden {
		return resp, nil
	}
	refusal = readRefusal(resp)
	return nil, &CredentialError{Refusal: refusal}
}

// send signs one request and performs it.
func (t *Transport) send(req *http.Request, action, model string, body []byte, credential Credential) (*http.Response, error) {
	code, token, ok := credential.signingPair()
	if !ok {
		return nil, errNoToken
	}
	call := newRelayCall(credential.Device, code, model, action,
		newRequestID(requestPrefixFor(action)), body, token, time.Now())
	header, err := call.headers()
	if err != nil {
		return nil, err
	}
	out := req.Clone(req.Context())
	out.Header = req.Header.Clone()
	for name, values := range header {
		out.Header[name] = values
	}
	out.Body = io.NopCloser(bytes.NewReader(body))
	out.ContentLength = int64(len(body))
	return t.roundTripper().RoundTrip(out)
}

// refreshCredential reads the credential out of QKey's own store again — a
// re-activated card seals a new token — and keeps the fresh one.
func (t *Transport) refreshCredential(ctx context.Context) (Credential, error) {
	return refreshCredential(ctx, subscription.Env{Home: t.Home, DB: t.DB})
}

// requestPrefixFor is the request id prefix an action carries.
func requestPrefixFor(action string) string {
	if action == relayActionModels {
		return relayCatalogPrefix
	}
	return relayCallPrefix
}

// modelOf reads the model a request names. The relay routes on it, and the
// catalogue request names none.
func modelOf(body []byte) string {
	var payload struct {
		Model string `json:"model"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return ""
	}
	return strings.TrimSpace(payload.Model)
}

// relayRefusal is the relay's own refusal of a request, in the relay's own
// words. The raw body never reaches a surface.
type relayRefusal struct {
	Code    string
	Status  int
	Message string
}

// Error is the refusal as a surface reads it.
func (r *relayRefusal) Error() string { return r.Message }

// credentialRefused reports whether the refusal is about the credential
// rather than about the card's balance.
func (r *relayRefusal) credentialRefused() bool {
	return r.Code == "code_invalid" || r.Code == "network_error"
}

// readRefusal reads a refused response and answers the relay's own wording.
func readRefusal(resp *http.Response) *relayRefusal {
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<10))
	var payload struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(raw, &payload)
	code := strings.TrimSpace(payload.Error.Code)
	return &relayRefusal{Code: code, Status: resp.StatusCode, Message: refusalMessage(code)}
}

// refusalMessage is what the relay's own codes mean, in QKey's wording.
func refusalMessage(code string) string {
	switch code {
	case "code_invalid":
		return "QKey: 兑换码已失效，请重新获取 — the redeem code is no longer valid"
	case "credits_exhausted":
		return "QKey: 余额不足，请兑换新的激活码 — the card has no credits left"
	case "free_model_wait":
		return "QKey: 免费模型排队中，请稍后重试 — the free model is queued"
	case "network_error":
		return "QKey: 网络异常 — the relay reported a network error"
	}
	return "QKey 中转拒绝了这次请求 — the relay refused the request"
}

// CredentialError answers a request the relay refused twice: the credential
// it carries is no longer the one the relay accepts, and QKey has to seal a
// new one.
type CredentialError struct {
	Refusal *relayRefusal
}

// Error is what the user acts on.
func (e *CredentialError) Error() string {
	return "QKey: 凭证已失效，请在 QKey 里重新激活后重新登录 — the credential is no longer accepted; re-activate the card in QKey and sign in again"
}

// Unwrap exposes the sentinel a caller can test for.
func (e *CredentialError) Unwrap() error { return ErrCredentialExpired }
