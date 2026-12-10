package minimax

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
)

// The device grant and the two token grants, as the account server names them.
const (
	deviceGrantType  = "urn:ietf:params:oauth:grant-type:device_code"
	refreshGrantType = "refresh_token"
)

// maxAuthBytes bounds every response this package reads from the account,
// model-listing and quota endpoints. The payloads are kilobytes at most; the
// bound exists only so a broken or hostile response cannot exhaust memory.
const maxAuthBytes = 4 << 20

// authClient is the HTTP client for those endpoints: small request/response
// calls that must never hang a login, a settings page or a turn forever.
var authClient = &http.Client{Timeout: 60 * time.Second}

// Polling defaults for a grant that reports nothing usable, which RFC 8628
// leaves to the client.
var (
	devicePollFloor         = 5 * time.Second
	deviceSlowDownIncrement = 5 * time.Second
	// deviceGrantLifetime bounds a code the server published no readable
	// deadline for.
	deviceGrantLifetime = 10 * time.Minute
	// requestTimeout bounds one device/token/refresh round trip.
	requestTimeout = 30 * time.Second
)

// LoginStage is what a login is doing at a moment. A surface that shows
// progress needs to say which step is running, not only that something is.
type LoginStage string

const (
	// LoginStageRequestingCode is the round trip that asks the account server
	// for a device code.
	LoginStageRequestingCode LoginStage = "requesting_code"
	// LoginStageWaitingAuthorization is the wait for the user to confirm the
	// code in the browser.
	LoginStageWaitingAuthorization LoginStage = "waiting_authorization"
	// LoginStageFinishing is the token exchange and the account lookup.
	LoginStageFinishing LoginStage = "finishing"
)

// LoginInfo is what a caller needs to show a user how to authorize: the URL to
// open and the code the account server asks them to confirm.
type LoginInfo struct {
	VerificationURL string
	UserCode        string
	// ExpiresAt is when the account server stops accepting the code; zero
	// when it published no deadline this client can read.
	ExpiresAt time.Time
}

// LoginDeviceFlow runs the OAuth 2.0 device authorization grant (RFC 8628) end
// to end for one sign-in and stores the result under home.
//
// out receives human-readable progress; a surface that shows status from
// structured data instead passes io.Discard. openBrowser is called once with
// the verification URL: nil selects the desktop default, and a server-side
// caller must pass an explicit no-op closure because there is no browser to
// open there. onStart fires as soon as the account server has issued a code;
// onStage reports what the flow is doing as it moves through its steps, so a
// surface can show progress from the first moment. Cancelling ctx aborts the
// flow and returns ctx.Err().
func LoginDeviceFlow(ctx context.Context, home, provider string, out io.Writer,
	openBrowser func(url string) error, onStart func(LoginInfo),
	onStage func(LoginStage)) (Credentials, error) {
	ident, region, ok := ParseProvider(provider)
	if !ok {
		return Credentials{}, fmt.Errorf("unknown MiniMax provider %q", provider)
	}
	host := AccountBase(ident, region)
	if host == "" {
		return Credentials{}, fmt.Errorf("MiniMax has no account host for %s/%s", ident, region)
	}
	if onStage != nil {
		onStage(LoginStageRequestingCode)
	}
	grant, err := requestDeviceCode(ctx, ident, host)
	if err != nil {
		return Credentials{}, err
	}
	info := LoginInfo{VerificationURL: grant.verificationURL(host), UserCode: grant.UserCode, ExpiresAt: grant.ExpiresAt}
	if onStart != nil {
		onStart(info)
	}
	if out != nil {
		fmt.Fprintf(out, "To sign in to MiniMax, open:\n%s\nand confirm the code %s\n\nWaiting for authorization…\n",
			info.VerificationURL, info.UserCode)
	}
	if onStage != nil {
		onStage(LoginStageWaitingAuthorization)
	}
	// Opening the browser is best effort: the URL is printed above, so a
	// headless machine still completes the flow by hand.
	if openBrowser != nil {
		_ = openBrowser(info.VerificationURL)
	} else {
		_ = openBrowserDefault(info.VerificationURL)
	}

	tokens, err := pollDeviceToken(ctx, ident, host, grant)
	if err != nil {
		return Credentials{}, err
	}
	if onStage != nil {
		onStage(LoginStageFinishing)
	}
	c := Credentials{
		AccessToken:  tokens.AccessToken,
		RefreshToken: tokens.RefreshToken,
		ExpiresAt:    tokens.ExpiresAt,
		Identity:     ident,
		Region:       region,
		Scope:        tokens.Scope,
		Account:      tokens.account(),
	}
	// A login the caller canceled must leave nothing behind: the page shows
	// "canceled", and a credentials file appearing after that would make the
	// page a liar.
	if err := ctx.Err(); err != nil {
		return Credentials{}, err
	}
	// The Code grant's token names nobody, so the account is read once from
	// the account API and kept with the login. A read that fails is cosmetic:
	// the sign-in stands, and the settings page reads the name on demand.
	if strings.TrimSpace(c.Account) == "" {
		if name, err := fetchAccountName(ctx, c.Identity, c.Region, c.AccessToken); err == nil {
			c.Account = name
		}
	}
	if err := SaveProcessCredentials(ctx, home, provider, c); err != nil {
		return Credentials{}, fmt.Errorf("save MiniMax credentials: %w", err)
	}
	return c, nil
}

// deviceGrant is one device authorization: what to show the person, what to
// poll with, and how long either lasts.
type deviceGrant struct {
	DeviceCode              string
	UserCode                string
	VerificationURI         string
	VerificationURIComplete string
	ExpiresAt               time.Time
	Interval                time.Duration
	// PollWithUserCode marks the account server's older shape: no device_code
	// at all, so the token request carries the user code instead.
	PollWithUserCode bool
	// CodeVerifier is the PKCE verifier the token exchange replays.
	CodeVerifier string
}

// verificationURL is the page to open: the prefilled one when the server
// issued it, because that signs the code in for the user.
func (g deviceGrant) verificationURL(accountHost string) string {
	raw := strings.TrimSpace(g.VerificationURIComplete)
	if raw == "" {
		raw = strings.TrimSpace(g.VerificationURI)
	}
	if parsed, err := url.Parse(raw); err == nil && !parsed.IsAbs() {
		if base, err := url.Parse(accountHost); err == nil {
			raw = base.ResolveReference(parsed).String()
		}
	}
	return raw
}

// requestDeviceCode asks the account server for a device code and a user code.
//
// The two grants answer in two shapes and this reads both, because which shape
// arrives is the server's choice: the standard RFC 8628 payload carries
// device_code, expires_in seconds and interval seconds, while the account
// server's older reply to the CLI grant carries no device_code (polling names
// the user code), expired_in as an absolute Unix millisecond deadline and
// interval in milliseconds. It also echoes the state the CLI grant sends.
func requestDeviceCode(ctx context.Context, ident Identity, host string) (deviceGrant, error) {
	verifier, challenge, err := pkcePair()
	if err != nil {
		return deviceGrant{}, err
	}
	state := ""
	if ident == IdentityPlan {
		if state, err = randomToken(16); err != nil {
			return deviceGrant{}, err
		}
	}
	form := url.Values{}
	form.Set("client_id", ClientID(ident))
	form.Set("scope", Scope(ident))
	if audience := Audience(ident); audience != "" {
		form.Set("audience", audience)
	}
	form.Set("code_challenge", challenge)
	form.Set("code_challenge_method", "S256")
	if state != "" {
		form.Set("state", state)
	}
	body, status, err := postForm(ctx, host+"/oauth2/device/code", form)
	if err != nil {
		return deviceGrant{}, fmt.Errorf("MiniMax device code request: %w", err)
	}
	if status < 200 || status >= 300 {
		return deviceGrant{}, fmt.Errorf("MiniMax device code request returned %d: %s", status, authErrorMessage(body))
	}
	var payload struct {
		DeviceCode              string `json:"device_code"`
		UserCode                string `json:"user_code"`
		VerificationURI         string `json:"verification_uri"`
		VerificationURL         string `json:"verification_url"`
		VerificationURIComplete string `json:"verification_uri_complete"`
		ExpiresIn               int64  `json:"expires_in"`
		ExpiredIn               int64  `json:"expired_in"`
		Interval                int64  `json:"interval"`
		State                   string `json:"state"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return deviceGrant{}, fmt.Errorf("decode MiniMax device code: %w", err)
	}
	if state != "" && strings.TrimSpace(payload.State) != state {
		return deviceGrant{}, errors.New("MiniMax sign-in state mismatch")
	}
	grant := deviceGrant{
		DeviceCode:              strings.TrimSpace(payload.DeviceCode),
		UserCode:                strings.TrimSpace(payload.UserCode),
		VerificationURI:         firstNonEmpty(strings.TrimSpace(payload.VerificationURI), strings.TrimSpace(payload.VerificationURL)),
		VerificationURIComplete: strings.TrimSpace(payload.VerificationURIComplete),
		CodeVerifier:            verifier,
	}
	grant.PollWithUserCode = grant.DeviceCode == "" && grant.UserCode != "" && payload.ExpiredIn > 0
	if grant.PollWithUserCode {
		grant.DeviceCode = grant.UserCode
	}
	if grant.DeviceCode == "" || grant.UserCode == "" || grant.VerificationURI == "" {
		return deviceGrant{}, errors.New("MiniMax device code response is missing the code or the verification URL")
	}
	grant.ExpiresAt = deviceDeadline(payload.ExpiresIn, payload.ExpiredIn, time.Now())
	grant.Interval = deviceInterval(payload.Interval, grant.PollWithUserCode)
	return grant, nil
}

// deviceDeadline reads the two lifetimes the server may publish: expires_in in
// seconds, or expired_in, which newer replies send as an absolute Unix
// millisecond moment and older ones as a relative count of seconds.
func deviceDeadline(expiresIn, expiredIn int64, now time.Time) time.Time {
	switch {
	case expiresIn > 0:
		return now.Add(time.Duration(expiresIn) * time.Second).UTC()
	case expiredIn >= 1_000_000_000_000:
		return time.UnixMilli(expiredIn).UTC()
	case expiredIn > 0:
		return now.Add(time.Duration(expiredIn) * time.Second).UTC()
	}
	return now.Add(deviceGrantLifetime).UTC()
}

// deviceInterval converts the published poll interval into a wait. The account
// server's older reply sends milliseconds; the standard one sends seconds.
func deviceInterval(interval int64, milliseconds bool) time.Duration {
	if milliseconds {
		interval /= 1000
	}
	if interval <= 0 {
		return devicePollFloor
	}
	return time.Duration(interval) * time.Second
}

// pollDeviceToken polls the token endpoint until the user authorizes, the code
// expires, or ctx ends.
func pollDeviceToken(ctx context.Context, ident Identity, host string, grant deviceGrant) (tokenGrant, error) {
	interval := grant.Interval
	if interval <= 0 {
		interval = devicePollFloor
	}
	deadline := grant.ExpiresAt
	for {
		if err := ctx.Err(); err != nil {
			return tokenGrant{}, err
		}
		form := url.Values{}
		form.Set("grant_type", deviceGrantType)
		if grant.PollWithUserCode {
			form.Set("user_code", grant.UserCode)
		} else {
			form.Set("device_code", grant.DeviceCode)
		}
		form.Set("client_id", ClientID(ident))
		form.Set("code_verifier", grant.CodeVerifier)
		payload, status, err := postForm(ctx, host+"/oauth2/token", form)
		if err != nil {
			return tokenGrant{}, fmt.Errorf("MiniMax device token request: %w", err)
		}
		var body map[string]any
		_ = json.Unmarshal(payload, &body)
		pollingStatus := strings.ToLower(strings.TrimSpace(readString(body, "status")))
		oauthError := strings.ToLower(strings.TrimSpace(readString(body, "error")))
		switch {
		case pollingStatus == "pending", oauthError == "authorization_pending":
			// The user has not finished in the browser yet.
		case pollingStatus == "slow_down", oauthError == "slow_down":
			interval += deviceSlowDownIncrement
		case pollingStatus == "denied", pollingStatus == "access_denied", oauthError == "access_denied":
			return tokenGrant{}, errors.New("MiniMax sign-in was denied")
		case pollingStatus == "expired", pollingStatus == "expired_token", oauthError == "expired_token":
			return tokenGrant{}, errors.New("MiniMax sign-in code expired; run /connect again")
		case status < 200 || status >= 300 || oauthError != "":
			return tokenGrant{}, fmt.Errorf("MiniMax sign-in failed: %s", authErrorMessage(payload))
		default:
			return parseTokenGrant(payload, "")
		}
		if time.Now().After(deadline) {
			return tokenGrant{}, errors.New("MiniMax sign-in code expired; run /connect again")
		}
		select {
		case <-ctx.Done():
			return tokenGrant{}, ctx.Err()
		case <-time.After(interval):
		}
	}
}

// tokenGrant is what a token endpoint answered: the rotating pair, its
// lifetime, and the claims the access token carries.
type tokenGrant struct {
	AccessToken  string
	RefreshToken string
	ExpiresAt    time.Time
	Scope        string
	Subject      string
	Email        string
	AccountID    string
}

// account names the login for a human: the email the token claims, its subject
// otherwise.
func (t tokenGrant) account() string {
	return firstNonEmpty(t.Email, t.Subject, t.AccountID)
}

// parseTokenGrant reads a token endpoint answer. It is deliberately lenient
// about the optional members — the Code grant reports token_type, expires_in
// and scope, while the CLI grant reports expired_in and a status instead — and
// strict about what a login cannot do without: an access token.
func parseTokenGrant(body []byte, previousRefreshToken string) (tokenGrant, error) {
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		return tokenGrant{}, fmt.Errorf("decode MiniMax token response: %w", err)
	}
	grant := tokenGrant{
		AccessToken:  strings.TrimSpace(readString(payload, "access_token")),
		RefreshToken: strings.TrimSpace(readString(payload, "refresh_token")),
		Scope:        strings.TrimSpace(readString(payload, "scope")),
	}
	if grant.AccessToken == "" {
		return tokenGrant{}, fmt.Errorf("MiniMax token response has no access token: %s", authErrorMessage(body))
	}
	if grant.RefreshToken == "" {
		grant.RefreshToken = previousRefreshToken
	}
	if tokenType := strings.TrimSpace(readString(payload, "token_type")); tokenType != "" && !strings.EqualFold(tokenType, "bearer") {
		return tokenGrant{}, fmt.Errorf("MiniMax token response has token type %q, want bearer", tokenType)
	}
	grant.ExpiresAt = tokenDeadline(payload, grant.AccessToken, time.Now())
	claims := jwtClaims(grant.AccessToken)
	grant.Subject = strings.TrimSpace(readString(claims, "sub"))
	grant.Email = firstNonEmpty(
		strings.TrimSpace(readString(claims, "email")),
		strings.TrimSpace(readString(claims, "user_email")),
		strings.TrimSpace(readString(claims, "preferred_username")),
	)
	grant.AccountID = firstNonEmpty(
		strings.TrimSpace(readString(claims, "account_id")),
		strings.TrimSpace(readString(claims, "user_id")),
	)
	if grant.Scope == "" {
		grant.Scope = strings.TrimSpace(readString(claims, "scope"))
	}
	return grant, nil
}

// tokenDeadline reads a token's lifetime: expires_in seconds, expired_in (an
// absolute Unix millisecond moment, or a count of seconds), the JWT's own exp
// claim, in that order. A token that reports none reads as already expired —
// refreshing immediately is recoverable, sending a token that may be dead is
// not.
func tokenDeadline(payload map[string]any, accessToken string, now time.Time) time.Time {
	if seconds := readNumber(payload, "expires_in"); seconds > 0 {
		return now.Add(time.Duration(seconds) * time.Second).UTC()
	}
	if moment := readNumber(payload, "expired_in"); moment > 0 {
		if moment >= 1_000_000_000_000 {
			return time.UnixMilli(moment).UTC()
		}
		return now.Add(time.Duration(moment) * time.Second).UTC()
	}
	if exp := readNumber(jwtClaims(accessToken), "exp"); exp > 0 {
		return time.Unix(exp, 0).UTC()
	}
	return time.Time{}
}

// jwtClaims decodes the payload of a JWT access token without verifying it:
// the claims are used to name the account and to read a lifetime, never to
// authorize anything.
func jwtClaims(token string) map[string]any {
	segments := strings.Split(token, ".")
	if len(segments) != 3 || segments[1] == "" {
		return nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(segments[1], "="))
	if err != nil {
		return nil
	}
	var claims map[string]any
	if err := json.Unmarshal(raw, &claims); err != nil {
		return nil
	}
	return claims
}

// refresh exchanges a refresh token for a new pair. The server rotates the
// refresh token, so the caller must persist the result; a dead grant answers a
// 4xx, which becomes a 401 so the classifiers upstream offer "log in again"
// instead of a retry that can only fail the same way.
func refresh(ctx context.Context, c Credentials) (Credentials, error) {
	host := AccountBase(c.Identity, c.Region)
	if host == "" {
		return Credentials{}, fmt.Errorf("MiniMax has no account host for %s/%s", c.Identity, c.Region)
	}
	form := url.Values{}
	form.Set("grant_type", refreshGrantType)
	form.Set("refresh_token", c.RefreshToken)
	form.Set("client_id", ClientID(c.Identity))
	if c.Identity == IdentityCode {
		form.Set("scope", Scope(c.Identity))
		form.Set("audience", Audience(c.Identity))
	}
	body, status, err := postForm(ctx, host+"/oauth2/token", form)
	if err != nil {
		return Credentials{}, fmt.Errorf("refresh MiniMax login: %w", err)
	}
	if status >= 400 && status < 500 {
		return Credentials{}, &llm.APIError{StatusCode: http.StatusUnauthorized, Message: LoginExpiredMessage}
	}
	if status < 200 || status >= 300 {
		return Credentials{}, fmt.Errorf("refresh MiniMax login: %s", authErrorMessage(body))
	}
	grant, err := parseTokenGrant(body, c.RefreshToken)
	if err != nil {
		return Credentials{}, fmt.Errorf("refresh MiniMax login: %w", err)
	}
	updated := c
	updated.AccessToken = grant.AccessToken
	updated.RefreshToken = grant.RefreshToken
	updated.ExpiresAt = grant.ExpiresAt
	if grant.Scope != "" {
		updated.Scope = grant.Scope
	}
	if name := grant.account(); name != "" {
		updated.Account = name
	}
	if strings.TrimSpace(updated.Account) == "" {
		// A Code login names itself through the account API, never through
		// the token.
		if name, err := fetchAccountName(ctx, updated.Identity, updated.Region, updated.AccessToken); err == nil && name != "" {
			updated.Account = name
		}
	}
	return updated, nil
}

// Revoke asks the account server to drop one refresh token. It is the logout
// path's best effort: a failure leaves the login to be cleared locally anyway.
func Revoke(ctx context.Context, ident Identity, region Region, refreshToken string) error {
	refreshToken = strings.TrimSpace(refreshToken)
	if refreshToken == "" {
		return nil
	}
	host := AccountBase(ident, region)
	if host == "" {
		return fmt.Errorf("MiniMax has no account host for %s/%s", ident, region)
	}
	form := url.Values{}
	form.Set("token", refreshToken)
	form.Set("token_type_hint", "refresh_token")
	form.Set("client_id", ClientID(ident))
	body, status, err := postForm(ctx, host+"/oauth2/revoke", form)
	if err != nil {
		return fmt.Errorf("revoke MiniMax login: %w", err)
	}
	if status < 200 || status >= 300 {
		return fmt.Errorf("revoke MiniMax login: %d: %s", status, authErrorMessage(body))
	}
	return nil
}

// LoginExpiredMessage is what a user must read after a dead refresh token: the
// one failure they can act on.
const LoginExpiredMessage = "MiniMax login expired; run /connect again"

// postForm posts values to endpoint as a form and returns the raw response body
// and its status. A non-2xx status is not an error by itself: the device token
// endpoint reports "authorization_pending" with an error status, so the caller
// decides what a status means.
func postForm(ctx context.Context, endpoint string, values url.Values) ([]byte, int, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewBufferString(values.Encode()))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	return doAuthRequest(req)
}

func doAuthRequest(req *http.Request) ([]byte, int, error) {
	resp, err := authClient.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	payload, err := io.ReadAll(io.LimitReader(resp.Body, maxAuthBytes+1))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	if len(payload) > maxAuthBytes {
		return nil, resp.StatusCode, fmt.Errorf("response exceeds %d bytes", maxAuthBytes)
	}
	return payload, resp.StatusCode, nil
}

// authErrorMessage extracts a short message from an error body. The servers
// answer in three shapes — {"error":"…","error_description":"…"},
// {"type":"error","error":{"message":…}} and
// {"base_resp":{"status_msg":…}} — so every one of them is read here.
func authErrorMessage(body []byte) string {
	var envelope struct {
		Error            json.RawMessage `json:"error"`
		ErrorDescription string          `json:"error_description"`
		Message          string          `json:"message"`
		BaseResp         struct {
			StatusMsg string `json:"status_msg"`
		} `json:"base_resp"`
	}
	if err := json.Unmarshal(body, &envelope); err == nil {
		var detail struct {
			Message     string `json:"message"`
			Description string `json:"error_description"`
			Code        string `json:"code"`
		}
		if len(envelope.Error) > 0 && json.Unmarshal(envelope.Error, &detail) == nil {
			if msg := firstNonEmpty(detail.Message, detail.Description, detail.Code); msg != "" {
				return truncateMessage(msg)
			}
		}
		if msg := firstNonEmpty(envelope.ErrorDescription, envelope.Message, envelope.BaseResp.StatusMsg); msg != "" {
			return truncateMessage(msg)
		}
		var text string
		if len(envelope.Error) > 0 && json.Unmarshal(envelope.Error, &text) == nil && strings.TrimSpace(text) != "" {
			return truncateMessage(strings.TrimSpace(text))
		}
	}
	var coded struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(body, &coded); err == nil && (coded.Message != "" || coded.Code != 0) {
		return truncateMessage(fmt.Sprintf("%s (code %d)", strings.TrimSpace(coded.Message), coded.Code))
	}
	if trimmed := strings.TrimSpace(string(body)); trimmed != "" {
		return truncateMessage(trimmed)
	}
	return "authentication failed"
}

func truncateMessage(s string) string {
	const limit = 300
	if len(s) > limit {
		return s[:limit] + "…"
	}
	return s
}

// pkcePair makes the verifier and its S256 challenge, as RFC 7636 defines them.
func pkcePair() (verifier, challenge string, err error) {
	verifier, err = randomToken(32)
	if err != nil {
		return "", "", err
	}
	sum := sha256.Sum256([]byte(verifier))
	return verifier, base64.RawURLEncoding.EncodeToString(sum[:]), nil
}

// randomToken is n random bytes, base64url-encoded the way PKCE wants it.
func randomToken(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// openBrowserDefault opens target with the desktop's URL handler. A failure is
// the caller's to ignore: the URL is always printed as well.
func openBrowserDefault(target string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", target)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", target)
	default:
		cmd = exec.Command("xdg-open", target)
	}
	return cmd.Start()
}

func readString(source map[string]any, key string) string {
	if source == nil {
		return ""
	}
	value, _ := source[key].(string)
	return value
}

func readNumber(source map[string]any, key string) int64 {
	if source == nil {
		return 0
	}
	value, _ := numberValue(source[key])
	return value
}

// numberValue reads one numeric member. It reports presence separately from
// value, because a published 0 (an exhausted window) means something a missing
// member does not.
func numberValue(raw any) (int64, bool) {
	switch value := raw.(type) {
	case float64:
		return int64(value), true
	case json.Number:
		if n, err := value.Int64(); err == nil {
			return n, true
		}
	case int64:
		return value, true
	case int:
		return int64(value), true
	}
	return 0, false
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}
