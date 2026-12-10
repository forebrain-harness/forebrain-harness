package minimax

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
)

// The MiniMax Code account API: the identity read that names a login.
//
// A Code access token is opaque (mmoat_…), so the claims a JWT would carry —
// and the address every other subscription row shows — are not in it. The
// official client asks this endpoint instead
// (packages/tui/src/account/matrix-account-client.ts), and so does this package:
// once, when the login is stored, and again only when a stored login still
// names nobody.
const (
	// accountInfoPath is the identity read on the account API's own origin.
	accountInfoPath = "/v1/api/user/info"
	// accountUserAgent is what that read announces: the account API wants the
	// product, not the agent, in this header.
	accountUserAgent = "MiniMaxCode"
	// accountSignatureSalt and accountSignatureTail are the two literals the
	// official client signs this read with. They tag a request as first-party
	// client traffic; the credential is still the bearer token sent beside
	// them.
	accountSignatureSalt = "I*7Cf%WZ#S&%1RlZJ&C2"
	accountSignatureTail = "ooui"
	// accountReadTimeout bounds one identity read. It decorates a settings
	// page, so an account API that stalls must not hold the page with it.
	accountReadTimeout = 5 * time.Second
)

// accountClient is the client for the identity read: one small GET that never
// follows a redirect (a bearer token must not be re-sent to another host) and
// never waits forever.
var accountClient = &http.Client{
	Timeout: accountReadTimeout,
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

// AccountName is who a stored login belongs to, in the words a surface shows.
//
// The Code grant's token names nobody, so the name is read from the account API
// and kept in the stored login; every later call answers from there. A login
// that already names somebody is answered locally. The CLI grant publishes no
// identity endpoint, so it answers with what its stored login carries.
func AccountName(ctx context.Context, home, provider string) (string, error) {
	ident, region, ok := ParseProvider(provider)
	if !ok {
		return "", fmt.Errorf("unknown MiniMax provider %q", provider)
	}
	c, err := LoadProcessCredentials(ctx, home, provider)
	if err != nil {
		return "", err
	}
	if name := strings.TrimSpace(c.Account); name != "" {
		return name, nil
	}
	name, err := fetchAccountName(ctx, ident, region, c.AccessToken)
	if name == "" {
		return "", err
	}
	rememberAccountName(ctx, home, provider, c.AccessToken, name)
	return name, nil
}

// rememberAccountName writes a name read from the account API into the stored
// login, so the vendor is asked once. It refuses to write beside a token that
// moved on: a refresh rotates the pair, and restoring the old one would leave
// the user logged out with a dead refresh token.
func rememberAccountName(ctx context.Context, home, provider, accessToken, name string) {
	mu := llm.CredentialMutex(DefaultPath(home, provider))
	mu.Lock()
	defer mu.Unlock()
	latest, err := LoadProcessCredentials(ctx, home, provider)
	if err != nil || latest.AccessToken != accessToken {
		return
	}
	latest.Account = name
	// Cosmetic either way: a store that refuses the write leaves the next read
	// to ask the account API again.
	_ = SaveProcessCredentials(ctx, home, provider, latest)
}

// fetchAccountName reads one login's display name. An identity with no account
// API, or a login that stored no token, has no name to read and no error to
// report.
func fetchAccountName(ctx context.Context, ident Identity, region Region, accessToken string) (string, error) {
	base := MatrixBase(ident, region)
	accessToken = strings.TrimSpace(accessToken)
	if base == "" || accessToken == "" {
		return "", nil
	}
	now := time.Now()
	target, err := accountInfoURL(base, region, now)
	if err != nil {
		return "", err
	}
	reqCtx, cancel := context.WithTimeout(ctx, accountReadTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, target.String(), nil)
	if err != nil {
		return "", fmt.Errorf("read MiniMax account: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", accountUserAgent)
	req.Header.Set("Authorization", "Bearer "+accessToken)
	signAccountRequest(req, target, now)

	resp, err := accountClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("read MiniMax account: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxAuthBytes+1))
	if err != nil {
		return "", fmt.Errorf("read MiniMax account: %w", err)
	}
	if len(body) > maxAuthBytes {
		return "", fmt.Errorf("read MiniMax account: response exceeds %d bytes", maxAuthBytes)
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("read MiniMax account: http %d: %s", resp.StatusCode, authErrorMessage(body))
	}
	return parseAccountName(body)
}

// accountInfoURL is the identity read as the official client asks it: the same
// path, the same query the account API reads its device context from, and the
// region's own language.
func accountInfoURL(base string, region Region, now time.Time) (*url.URL, error) {
	target, err := url.Parse(strings.TrimRight(base, "/") + accountInfoPath)
	if err != nil {
		return nil, fmt.Errorf("read MiniMax account: %w", err)
	}
	language := "en"
	if region == RegionCN {
		language = "zh"
	}
	_, offset := now.Zone()
	query := target.Query()
	query.Set("device_platform", "mcode")
	query.Set("biz_id", "3")
	query.Set("app_id", "3001")
	query.Set("version_code", "22201")
	query.Set("unix", strconv.FormatInt(now.UnixMilli(), 10))
	query.Set("timezone_offset", strconv.Itoa(offset))
	query.Set("sys_language", language)
	query.Set("lang", language)
	query.Set("device_id", "0")
	query.Set("os_name", runtime.GOOS)
	query.Set("browser_name", "mcode")
	query.Set("user_id", "0")
	query.Set("client", "mcode")
	target.RawQuery = query.Encode()
	return target, nil
}

// signAccountRequest stamps the attribution headers the account API wants
// beside the bearer token. Both digests are over what this request carries —
// the path with its query, and the moment it was built — never over a secret.
//
// QueryEscape is the same escaping the official client's encodeURIComponent
// applies to this path: the two only differ on characters a path and a query
// never carry here (a space, a quote, an asterisk).
func signAccountRequest(req *http.Request, target *url.URL, now time.Time) {
	pathWithSearch := target.Path
	if target.RawQuery != "" {
		pathWithSearch += "?" + target.RawQuery
	}
	stamp := md5.Sum([]byte(strconv.FormatInt(now.UnixMilli(), 10)))
	tagged := md5.Sum([]byte(url.QueryEscape(pathWithSearch) + "_{}" + hex.EncodeToString(stamp[:]) + accountSignatureTail))
	second := now.Unix()
	signature := md5.Sum([]byte(strconv.FormatInt(second, 10) + accountSignatureSalt))
	req.Header.Set("yy", hex.EncodeToString(tagged[:]))
	req.Header.Set("x-timestamp", strconv.FormatInt(second, 10))
	req.Header.Set("x-signature", hex.EncodeToString(signature[:]))
}

// parseAccountName reads the identity payload. The address is what a person
// recognizes, so it wins when the account has one; the display name stands in
// otherwise, which is the usual answer for a Code account (the API sends an
// empty email and a name).
func parseAccountName(body []byte) (string, error) {
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		return "", fmt.Errorf("read MiniMax account: decode response: %w", err)
	}
	if status := objectValue(payload["statusInfo"]); status != nil {
		if code := readNumber(status, "code"); code != 0 {
			return "", fmt.Errorf("read MiniMax account: %s", firstNonEmpty(readString(status, "message"), "the account API refused the read"))
		}
	}
	info := firstObject(
		objectValue(objectValue(payload["data"])["userInfo"]),
		objectValue(objectValue(payload["data"])["user_info"]),
		objectValue(payload["userInfo"]),
		objectValue(payload["user_info"]),
	)
	if info == nil {
		return "", errors.New("read MiniMax account: response names no user")
	}
	name := firstNonEmpty(
		readString(info, "userEmail"),
		readString(info, "email"),
		readString(info, "userMail"),
		readString(info, "user_email"),
		readString(info, "userName"),
		readString(info, "name"),
		readString(info, "subUserName"),
		readString(info, "sub_user_name"),
	)
	if name == "" {
		return "", errors.New("read MiniMax account: the account names nobody")
	}
	return name, nil
}

// objectValue reads one embedded object from a decoded payload.
func objectValue(raw any) map[string]any {
	object, _ := raw.(map[string]any)
	return object
}

// firstObject is the first object that is there.
func firstObject(objects ...map[string]any) map[string]any {
	for _, object := range objects {
		if len(object) > 0 {
			return object
		}
	}
	return nil
}
