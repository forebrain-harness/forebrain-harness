package minimax

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
)

// refreshMargin is how early a token is refreshed. A request in flight when the
// access token dies would otherwise fail with a 401 that looks like a broken
// login.
const refreshMargin = 60 * time.Second

// Transport attaches a MiniMax login to every request, keeps it fresh, and
// stamps the client identity the plan is billed through.
//
// The identity headers are the contract, not decoration: MiniMax Code's agent
// backend admits (and bills) the first-party client by what it announces, the
// way OpenCode's Go subscription admits a third-party client by its User-Agent.
type Transport struct {
	// Provider is the provider id this login belongs to; it decides the grant,
	// the region and the login file.
	Provider string
	// Home is the Forebrain Harness home the login file sits under.
	Home string
	// Base is the transport requests are handed to; nil means
	// http.DefaultTransport.
	Base http.RoundTripper
}

// OwnsUserAgent reports that this transport installs the User-Agent itself.
// Both MiniMax grants attribute traffic by it, so a chain that blanks the
// header would make the request anonymous.
func (t *Transport) OwnsUserAgent() bool { return true }

// RoundTrip attaches the token and the client identity, then delegates.
func (t *Transport) RoundTrip(req *http.Request) (*http.Response, error) {
	token, ident, err := t.token(req.Context())
	if err != nil {
		return nil, err
	}
	clone := req.Clone(req.Context())
	clone.Header = req.Header.Clone()
	if token != "" {
		clone.Header.Set("Authorization", "Bearer "+token)
	}
	clone.Header.Set("User-Agent", UserAgent(ident))
	switch ident {
	case IdentityCode:
		// The official agent client hands its Anthropic transport a
		// placeholder key and authorizes the call with the bearer token; the
		// gateway reads both.
		clone.Header.Set("x-api-key", PlaceholderAPIKey)
		clone.Header.Set("X-Mavis-Agent-Id", "main")
		// Seconds east of UTC, which is what Zone already reports and what the
		// official client computes (getTimezoneOffset() * -60 there): UTC+8 is
		// 28800, not -28800.
		_, offset := time.Now().Zone()
		clone.Header.Set("X-Mavis-Timezone-Offset", strconv.Itoa(offset))
		if session := strings.TrimSpace(llm.AgentSessionIDFromContext(req.Context())); session != "" {
			clone.Header.Set("X-Mavis-Session-Id", session)
		}
	default:
		// The open-platform surface treats x-api-key as the API-key
		// credential, so the Anthropic SDK's placeholder must not ride along
		// on a login-authenticated request.
		clone.Header.Del("x-api-key")
	}
	base := t.Base
	if base == nil {
		base = http.DefaultTransport
	}
	resp, err := base.RoundTrip(clone)
	if err != nil {
		return nil, err
	}
	if to, ok := foreignRedirect(req.URL, resp); ok {
		// The HTTP client would follow this and drop the bearer token on the
		// way, because a login is not carried to another host. Saying so is
		// the whole answer — the alternative is a 401 from a host that never
		// saw the credential, which reads as a broken login.
		resp.Body.Close()
		return nil, &RedirectError{From: req.URL, To: to}
	}
	return resp, nil
}

// RedirectError reports the vendor answering a request with a redirect to a
// different host.
//
// It is how MiniMax's global agent host behaves towards clients on the Chinese
// network: agent.minimax.io answers 307 to agent.minimaxi.com, the domestic
// host, which lives in another account system and refuses a global login. The
// redirect cannot be followed either way — the HTTP client drops Authorization
// across hosts, and the target would reject the token even when it arrives — so
// this error is what the user acts on instead of an unexplained 401.
type RedirectError struct {
	From *url.URL
	To   *url.URL
}

func (e *RedirectError) Error() string {
	from, to := "", ""
	if e.From != nil {
		from = e.From.Host
	}
	if e.To != nil {
		to = e.To.Host
	}
	return fmt.Sprintf("MiniMax redirected this request to %s, which does not accept this login: reach %s through a proxy, or sign in to MiniMax Code (China).", to, from)
}

// foreignRedirect reports the response as a redirect to another host: the one
// hop that cannot carry this login. A redirect within the same host keeps its
// own meaning and is left to the HTTP client.
func foreignRedirect(from *url.URL, resp *http.Response) (*url.URL, bool) {
	if from == nil || resp == nil {
		return nil, false
	}
	switch resp.StatusCode {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther,
		http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
	default:
		return nil, false
	}
	location := strings.TrimSpace(resp.Header.Get("Location"))
	if location == "" {
		return nil, false
	}
	to, err := from.Parse(location)
	if err != nil {
		return nil, false
	}
	if sameSite(from.Hostname(), to.Hostname()) {
		return nil, false
	}
	return to, true
}

// sameSite reports two hostnames as one site: the same name, or one of them a
// subdomain of the other — the rule the HTTP client itself uses to decide
// whether a redirected request keeps its Authorization header. Anything else is
// another site, and this login does not travel there.
func sameSite(from, to string) bool {
	from, to = strings.ToLower(from), strings.ToLower(to)
	if from == "" || to == "" {
		return true
	}
	return isDomainOrSubdomain(to, from) || isDomainOrSubdomain(from, to)
}

func isDomainOrSubdomain(host, parent string) bool {
	return host == parent || strings.HasSuffix(host, "."+parent)
}

// token returns the bearer token to send, refreshing an expired or nearly
// expired login first and writing the rotated pair back.
func (t *Transport) token(ctx context.Context) (string, Identity, error) {
	ident, region, ok := ParseProvider(t.Provider)
	if !ok {
		return "", "", fmt.Errorf("unknown MiniMax provider %q", t.Provider)
	}
	path := DefaultPath(t.Home, t.Provider)
	// One lock per login file: every client of this file in the process (a
	// turn's LLM, a subagent's, a listing probe) shares it, so the refresh
	// token — which rotates on use — is exchanged once.
	mu := llm.CredentialMutex(path)
	mu.Lock()
	defer mu.Unlock()
	c, err := LoadProcessCredentials(ctx, t.Home, t.Provider)
	if err != nil {
		return "", ident, fmt.Errorf("MiniMax login required; run /connect to log in: %w", err)
	}
	if c.Identity == "" {
		c.Identity = ident
	}
	if c.Region == "" {
		c.Region = region
	}
	if time.Until(c.ExpiresAt) > refreshMargin {
		return c.AccessToken, ident, nil
	}
	updated, err := refresh(ctx, c)
	if err != nil {
		if adopted, ok := adoptRotatedLogin(ctx, t.Home, t.Provider, c, err); ok {
			return adopted.AccessToken, ident, nil
		}
		return "", ident, err
	}
	if err := SaveProcessCredentials(ctx, t.Home, t.Provider, updated); err != nil {
		return "", ident, fmt.Errorf("save refreshed MiniMax credentials: %w", err)
	}
	return updated.AccessToken, ident, nil
}

// adoptRotatedLogin handles a refresh the server refused as a dead grant. The
// refresh token we sent may simply be stale: another process (the TUI beside
// the gateway) exchanged it first and wrote the rotated pair. When the store now
// holds a different refresh token and a login that is not about to expire, that
// login is the live one — use it instead of reporting a dead login.
func adoptRotatedLogin(ctx context.Context, home, provider string, sent Credentials, refreshErr error) (Credentials, bool) {
	var api *llm.APIError
	if !errors.As(refreshErr, &api) || api.StatusCode != http.StatusUnauthorized {
		return Credentials{}, false
	}
	latest, err := LoadProcessCredentials(ctx, home, provider)
	if err != nil || latest.RefreshToken == sent.RefreshToken {
		return Credentials{}, false
	}
	if time.Until(latest.ExpiresAt) <= refreshMargin {
		return Credentials{}, false
	}
	return latest, true
}

// Client is one sign-in as the rest of the program uses it: the grant it
// belongs to, the login file it reads, and the one-shot calls the settings
// surfaces make (model listing, remaining quota).
type Client struct {
	Provider string
	Identity Identity
	Region   Region
	Home     string
}

// NewClient resolves a provider id into the sign-in it names.
func NewClient(provider, home string) (*Client, error) {
	ident, region, ok := ParseProvider(provider)
	if !ok {
		return nil, fmt.Errorf("unknown MiniMax provider %q", provider)
	}
	return &Client{Provider: provider, Identity: ident, Region: region, Home: home}, nil
}

// Path is the login file this client reads when no store is installed.
func (c *Client) Path() string { return DefaultPath(c.Home, c.Provider) }

// Load reads the stored login.
func (c *Client) Load(ctx context.Context) (Credentials, error) {
	return LoadProcessCredentials(ctx, c.Home, c.Provider)
}

// Transport is the round tripper that carries this login on one-shot calls.
func (c *Client) Transport() *Transport { return &Transport{Provider: c.Provider, Home: c.Home} }

// HTTPClient is the client for the endpoints that are not the inference
// stream: a listing or a quota read must never follow a redirect (a bearer
// token must not be re-sent to another host) and must never wait forever.
func (c *Client) HTTPClient() *http.Client {
	return &http.Client{
		Transport: c.Transport(),
		Timeout:   30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}
