// relay.go is the QKey relay wire contract: the signature preimage, the
// header set that carries it, and the request ids the relay reads back.
//
// The contract is QKey's own, read out of its client (qodr.card_relay): a
// request is authenticated by an HMAC over nine fields, and the same values
// travel in the headers so the relay can recompute the preimage. One header
// carries the request id — never the action — because the relay rebuilds the
// preimage's request-id slot from the header it sees.
package qkey

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// relayBaseURL is QKey's own relay: the OpenAI-compatible endpoint the
	// QKey client answers its IDE's chat requests from.
	relayBaseURL = "https://qkey.evtoken.top/api/relay"
	// relayBasePath is the path part of relayBaseURL.
	relayBasePath = "/api/relay"
	// relayServer is the host the relay lives on; the card server is the
	// same host.
	relayServer = "https://qkey.evtoken.top"
	// relayAuthorization is the literal bearer the hosted relay expects. It
	// is not the credential: the credential is the HMAC key, and it never
	// leaves this process.
	relayAuthorization = "Bearer qkey-device-auth"
	// relaySignatureVersion is the first field of the preimage; a change
	// here is a change of protocol.
	relaySignatureVersion = "qkey.relay.v1"
)

// The actions the relay knows. The action names the endpoint and is the
// second field of the preimage.
const (
	relayActionModels = "models"
	relayActionChat   = "chat/completions"
)

// The request id prefixes. The relay reads the request id back out of the
// X-QKey-Call header and matches it against the signature's sixth field.
const (
	relayCatalogPrefix = "catalog-"
	relayCallPrefix    = "qk-call-"
)

// relayBase is the relay's base URL. It is a variable so a test can point
// the plugin at a local server; the shipped value is the relay itself.
var relayBase = relayBaseURL

// normalizeCode is the form of the redeem code the signature covers: the
// code upper-cased, with everything that is not a letter or a digit dropped.
func normalizeCode(code string) (string, error) {
	upper := strings.ToUpper(code)
	var b strings.Builder
	b.Grow(len(upper))
	for i := 0; i < len(upper); i++ {
		c := upper[i]
		if (c >= '0' && c <= '9') || (c >= 'A' && c <= 'Z') {
			b.WriteByte(c)
		}
	}
	if b.Len() == 0 {
		return "", errors.New("qkey: the redeem code has no letters or digits to sign")
	}
	return b.String(), nil
}

// relayPreimage is the string the signature covers: the protocol tag, the
// action, the device, the normalized code, the model, the request id, the
// digest of the exact bytes on the wire, the timestamp and the nonce.
func relayPreimage(action, device, normalizedCode, model, requestID string, body []byte, ts, nonce string) string {
	sum := sha256.Sum256(body)
	return strings.Join([]string{
		relaySignatureVersion,
		action,
		device,
		normalizedCode,
		model,
		requestID,
		hex.EncodeToString(sum[:]),
		ts,
		nonce,
	}, "|")
}

// relaySignature is the hex HMAC-SHA256 over the preimage, keyed by the
// digest of the client token. The token itself is never sent.
func relaySignature(clientToken, preimage string) string {
	key := sha256.Sum256([]byte(clientToken))
	mac := hmac.New(sha256.New, key[:])
	mac.Write([]byte(preimage))
	return hex.EncodeToString(mac.Sum(nil))
}

// relayCall is one request to the relay: what goes on the wire, and the
// signature that covers it.
type relayCall struct {
	device      string
	code        string
	model       string
	action      string
	requestID   string
	body        []byte
	clientToken string
	ts          string
	nonce       string
}

// newRelayCall stamps a call with the clock and a fresh nonce.
func newRelayCall(device, code, model, action, requestID string, body []byte, clientToken string, now time.Time) relayCall {
	return relayCall{
		device:      device,
		code:        code,
		model:       model,
		action:      action,
		requestID:   requestID,
		body:        body,
		clientToken: clientToken,
		ts:          strconv.FormatInt(now.Unix(), 10),
		nonce:       newNonce(),
	}
}

// newNonce is 32 hex characters, the shape QKey's own nonce has.
func newNonce() string {
	buf := make([]byte, 16)
	// crypto/rand.Read fills the buffer entirely and never fails.
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}

// headers builds the header set the relay reads. The signature covers the
// exact bytes the body carries, so the caller must not touch the body
// afterwards.
func (c relayCall) headers() (http.Header, error) {
	normalized, err := normalizeCode(c.code)
	if err != nil {
		return nil, err
	}
	preimage := relayPreimage(c.action, c.device, normalized, c.model, c.requestID, c.body, c.ts, c.nonce)
	header := make(http.Header)
	header.Set("X-QKey-Device", c.device)
	// The full card number, not the masked form the UI shows: the masked
	// form carries an ellipsis and cannot be a header value.
	header.Set("X-QKey-Code", c.code)
	// The model the relay should serve; the catalogue request carries none.
	header.Set("X-QKey-Model", c.model)
	// The request id, never the action: the relay rebuilds the preimage's
	// request-id slot from this header.
	header.Set("X-QKey-Call", c.requestID)
	header.Set("X-QKey-Ts", c.ts)
	header.Set("X-QKey-Nonce", c.nonce)
	header.Set("X-QKey-Signature", relaySignature(c.clientToken, preimage))
	header.Set("X-Client-Request-Id", c.requestID)
	header.Set("Authorization", relayAuthorization)
	header.Set("Content-Type", "application/json")
	header.Set("Accept", "text/event-stream")
	header.Set("Accept-Encoding", "identity")
	// The platform header is a macOS client's alone.
	if platform := relayPlatform(); platform != "" {
		header.Set("X-QKey-Platform", platform)
	}
	// The agent the relay admits; Windows clients send none.
	if agent := relayUserAgent(); agent != "" {
		header.Set("User-Agent", agent)
	}
	return header, nil
}

// newRequestID is the request id the relay reads back: a prefix and 32 hex
// characters.
func newRequestID(prefix string) string {
	return prefix + newNonce()
}

// --- the installed QKey's version -------------------------------------------

// fallbackRelayVersion is the version the plugin announces when the
// installed QKey cannot be read: the version this build was written against
// (2026-12-12). It applies only while no installed QKey answers, so a QKey
// the plugin cannot find never leaves the relay with a wrong version.
const fallbackRelayVersion = "2.8.31"

// The sources a version can come from.
const (
	// versionSourceInstall means the installed QKey's own metadata
	// answered.
	versionSourceInstall = "install"
	// versionSourceFallback means nothing readable was found and the
	// built-in fallback answered.
	versionSourceFallback = "fallback"
)

// installedVersion is the version of the installed QKey and where it came
// from.
type installedVersion struct {
	Version string
	Source  string
}

// versionReader reads the installed QKey's version, or explains why it
// could not.
type versionReader func() (string, error)

// resolveRelayVersion is the shared decision every platform makes: the
// platform's own read first, the built-in fallback when it cannot answer.
// The platforms differ only in where they read.
func resolveRelayVersion(read versionReader) installedVersion {
	version, err := read()
	if err != nil {
		return installedVersion{Version: fallbackRelayVersion, Source: versionSourceFallback}
	}
	version = strings.TrimSpace(version)
	if version == "" {
		return installedVersion{Version: fallbackRelayVersion, Source: versionSourceFallback}
	}
	return installedVersion{Version: version, Source: versionSourceInstall}
}

var (
	versionMu       sync.Mutex
	versionResolved bool
	resolvedVersion installedVersion
	// platformVersion reads the installed QKey's version on this platform.
	// It is a variable so a test can drive the resolver; the build-tagged
	// files supply the real one.
	platformVersion versionReader = readInstalledVersion
)

// relayVersion answers the version of the installed QKey. It resolves once
// per process: the User-Agent is built per request, and reading a plist or a
// version resource per request would be wasteful.
func relayVersion() installedVersion {
	versionMu.Lock()
	defer versionMu.Unlock()
	if !versionResolved {
		resolvedVersion = resolveRelayVersion(platformVersion)
		versionResolved = true
	}
	return resolvedVersion
}

// resetRelayVersion drops the cached answer, so a test can drive the
// resolver once more.
func resetRelayVersion() {
	versionMu.Lock()
	defer versionMu.Unlock()
	resolvedVersion = installedVersion{}
	versionResolved = false
}

// readPlistShortVersion reads the CFBundleShortVersionString out of a
// property list: the dict of keys and values a bundle keeps its metadata
// in, where the version is one key and one string.
func readPlistShortVersion(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	decoder := xml.NewDecoder(file)
	key := ""
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", err
		}
		start, ok := token.(xml.StartElement)
		if !ok {
			continue
		}
		switch start.Name.Local {
		case "key":
			var name string
			if err := decoder.DecodeElement(&name, &start); err != nil {
				return "", err
			}
			key = name
		case "string":
			var value string
			if err := decoder.DecodeElement(&value, &start); err != nil {
				return "", err
			}
			if key == "CFBundleShortVersionString" {
				return strings.TrimSpace(value), nil
			}
		}
	}
	return "", fmt.Errorf("qkey: %s holds no CFBundleShortVersionString", path)
}

// readBundleVersion reads the short version of an application bundle.
func readBundleVersion(bundle string) (string, error) {
	return readPlistShortVersion(filepath.Join(bundle, "Contents", "Info.plist"))
}

// readDesktopEntryVersion reads the X-AppImage-Version key out of a
// desktop entry: the file an install registers itself with, which names the
// program and, for an AppImage, carries its version.
func readDesktopEntryVersion(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "X-AppImage-Version=") {
			continue
		}
		version := strings.TrimSpace(strings.TrimPrefix(line, "X-AppImage-Version="))
		if version != "" {
			return version, nil
		}
	}
	return "", fmt.Errorf("qkey: %s holds no X-AppImage-Version", path)
}

// formatFileVersion renders a Windows file version as the dotted version
// the User-Agent carries: the major and the minor from the high word, the
// build from the low word, and the revision dropped.
func formatFileVersion(mostSignificant, leastSignificant uint32) string {
	return fmt.Sprintf("%d.%d.%d", mostSignificant>>16, mostSignificant&0xFFFF, leastSignificant>>16)
}

// relayActionFor is the action a request path means: the path under the
// relay's own base ("chat/completions", "models").
func relayActionFor(path string) (string, error) {
	trimmed := strings.TrimPrefix(path, relayBasePath)
	trimmed = strings.Trim(trimmed, "/")
	if trimmed == "" {
		return "", fmt.Errorf("qkey: %q is not a relay endpoint", path)
	}
	return trimmed, nil
}
