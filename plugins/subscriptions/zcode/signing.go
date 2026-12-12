// signing.go is ZCode's V4 client-signing protocol: the credential forms it
// accepts, the key derivation, the handshake signature, the private-key
// decryption, the request signature and the proof of work.
//
// The pure helpers come first; the handshake and the key cache follow, and
// they are the only part of this file that talks to the network.
//
// No error in this file ever carries a credential, a derived key, a signature
// or a proof-of-work preimage: an error text is read by a person and written
// to a log.
package zcode

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The V4 protocol's own constants. They are a constant, not a runtime guess:
// a version bump changes them, the golden vectors and the fallback table
// together.
const (
	// kdfSalt is the salt ZCode's key derivation names.
	kdfSalt = "WD_CLIENT_SIGN_KDF_SALT"
	// kdfInfoHMAC is the derivation label of the handshake HMAC key.
	kdfInfoHMAC = "getSignKey_hmac"
	// kdfInfoPrivate is the derivation label of the Ed25519 private key.
	kdfInfoPrivate = "ed25519_priv"
	// derivedKeyLength is how many bytes one derivation produces.
	derivedKeyLength = 32
	// hmacLabel is the first line of the handshake HMAC message.
	hmacLabel = "get_sign_key"
	// powLabel is the application name the proof-of-work preimage carries.
	powLabel = "zcode"
	// signatureNonceBytes is how many random bytes one request nonce holds.
	signatureNonceBytes = 16
	// powRandomBytes is how many random bytes one proof-of-work candidate
	// holds, before the counter is appended to it.
	powRandomBytes = 12
	// powPrefixLength is how many hexadecimal characters of the preimage
	// hash the proof of work runs on.
	powPrefixLength = 32
	// powDifficultyBytes is how many leading zero bytes the candidate's
	// hash must carry: one byte is eight bits.
	powDifficultyBytes = 1
	// powCounterLimit is the largest counter the search reaches. The
	// counter itself is a uint64, so a uint32 wrap cannot turn the search
	// into an endless loop.
	powCounterLimit = uint64(math.MaxUint32)
)

// errInvalidCredential says the credential is not one of the two forms the V4
// protocol accepts. It names no part of the credential.
var errInvalidCredential = errors.New("zcode: the credential is not one this build reads")

// errInvalidKeyMaterial says the material the vendor handed back is not a
// key this build can use. It names no part of the material.
var errInvalidKeyMaterial = errors.New("zcode: the signing key material is not one this build reads")

// errProofOfWorkExhausted says the proof of work reached its counter bound
// without a candidate the vendor would accept.
var errProofOfWorkExhausted = errors.New("zcode: the proof of work reached its bound")

// defaultRandomReader is where the protocol's random bytes come from. A
// caller that needs a fixed sequence passes its own reader instead.
var defaultRandomReader io.Reader = rand.Reader

// powZero is the prefix a candidate's hash must start with: one zero byte
// is eight zero bits.
var powZero = make([]byte, powDifficultyBytes)

// zcodeCredentialForm is one credential, read.
//
// The two forms differ in what the handshake names the credential under and
// in what the derivation runs on, so the form is carried with the credential
// instead of being re-derived at every use.
type zcodeCredentialForm struct {
	// APIKeyID is the id the signature preimage carries.
	APIKeyID string
	// Secret is the material the key derivation runs on.
	Secret string
	// Credential is the complete value the handshake carries.
	Credential string
	// HandshakeField is the body field the handshake names the credential
	// under: "accessToken" for the three-segment form, "apiKey" for the
	// two-segment one.
	HandshakeField string
}

// The two handshake field names.
const (
	handshakeFieldAccessToken = "accessToken"
	handshakeFieldAPIKey      = "apiKey"
)

// parseCredential reads a credential.
//
// Two forms are accepted and nothing else:
//
//  1. A three-segment project-access JWT: the header must say HS256, JWT and
//     SIGN, and the payload must be a project-access token with an api key.
//     The api key id is the payload's api key, and the derivation runs on the
//     complete token.
//
//  2. Exactly one dot: an id and a secret. The api key id is the id, the
//     derivation runs on the secret, and the handshake carries the complete
//     value.
//
// Every other shape is refused: a credential this build cannot read must not
// reach the network, because it would travel as a header nobody can check.
func parseCredential(raw string) (zcodeCredentialForm, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return zcodeCredentialForm{}, errInvalidCredential
	}
	switch strings.Count(value, ".") {
	case 1:
		id, secret, ok := strings.Cut(value, ".")
		if !ok || strings.TrimSpace(id) == "" || secret == "" {
			return zcodeCredentialForm{}, errInvalidCredential
		}
		return zcodeCredentialForm{
			APIKeyID:       strings.TrimSpace(id),
			Secret:         secret,
			Credential:     value,
			HandshakeField: handshakeFieldAPIKey,
		}, nil
	case 2:
		form, err := parseJWTCredential(value)
		if err != nil {
			return zcodeCredentialForm{}, err
		}
		return form, nil
	default:
		return zcodeCredentialForm{}, errInvalidCredential
	}
}

// parseJWTCredential reads the three-segment form.
//
// The header and the payload are read, not verified: the token is the
// credential here, and what matters is that this build can name the api key
// id and derive from it.
func parseJWTCredential(value string) (zcodeCredentialForm, error) {
	parts := strings.Split(value, ".")
	if len(parts) != 3 {
		return zcodeCredentialForm{}, errInvalidCredential
	}
	headerBytes, err := decodeJWTPart(parts[0])
	if err != nil {
		return zcodeCredentialForm{}, errInvalidCredential
	}
	var header struct {
		Algorithm string `json:"alg"`
		Type      string `json:"typ"`
		SignType  string `json:"sign_type"`
	}
	if err := json.Unmarshal(headerBytes, &header); err != nil {
		return zcodeCredentialForm{}, errInvalidCredential
	}
	if header.Algorithm != "HS256" || header.Type != "JWT" || header.SignType != "SIGN" {
		return zcodeCredentialForm{}, errInvalidCredential
	}
	payloadBytes, err := decodeJWTPart(parts[1])
	if err != nil {
		return zcodeCredentialForm{}, errInvalidCredential
	}
	var payload struct {
		TokenUse string `json:"token_use"`
		APIKey   string `json:"api_key"`
	}
	if err := json.Unmarshal(payloadBytes, &payload); err != nil {
		return zcodeCredentialForm{}, errInvalidCredential
	}
	if payload.TokenUse != "project_access" || strings.TrimSpace(payload.APIKey) == "" {
		return zcodeCredentialForm{}, errInvalidCredential
	}
	return zcodeCredentialForm{
		APIKeyID:       strings.TrimSpace(payload.APIKey),
		Secret:         value,
		Credential:     value,
		HandshakeField: handshakeFieldAccessToken,
	}, nil
}

// decodeJWTPart decodes one base64url segment of a token.
//
// The padding is optional: a token written by one library and read by another
// must not depend on which of the two pads.
func decodeJWTPart(part string) ([]byte, error) {
	if raw, err := base64.RawURLEncoding.DecodeString(part); err == nil {
		return raw, nil
	}
	return base64.URLEncoding.DecodeString(part)
}

// deriveKey runs the protocol's key derivation.
//
// The salt and the label are the protocol's own: the label says what the key
// is for, so the handshake key and the private key are two different keys
// derived from one secret.
func deriveKey(secret, info string) ([]byte, error) {
	key, err := hkdf.Key(sha256.New, []byte(secret), []byte(kdfSalt), info, derivedKeyLength)
	if err != nil {
		return nil, fmt.Errorf("zcode: the signing key could not be derived: %w", err)
	}
	return key, nil
}

// handshakeSignature is the handshake body's sig field.
//
// The message is the protocol's own: a label, the api key id, the timestamp
// and the nonce, each on its own line.
func handshakeSignature(form zcodeCredentialForm, ts int64, nonce string) (string, error) {
	key, err := deriveKey(form.Secret, kdfInfoHMAC)
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(hmacMessage(ts, form.APIKeyID, nonce)))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil)), nil
}

// hmacMessage is the handshake HMAC message.
func hmacMessage(ts int64, apiKeyID, nonce string) string {
	return hmacLabel + "\n" + apiKeyID + "\n" + strconv.FormatInt(ts, 10) + "\n" + nonce
}

// decryptSigningKey opens the private key the handshake handed back.
//
// The material has two layers of Base64 and the order matters: the outer one
// wraps the initialization vector and the sealed box, and the plaintext
// inside the box is itself Base64 text carrying the PKCS8 key.
func decryptSigningKey(form zcodeCredentialForm, privateCipher string) (ed25519.PrivateKey, error) {
	raw, err := decodeBase64(privateCipher)
	if err != nil {
		return nil, fmt.Errorf("%w: the private cipher is not Base64", errInvalidKeyMaterial)
	}
	// The initialization vector and the authentication tag are both part of
	// the sealed box: twelve bytes of vector and sixteen bytes of tag.
	if len(raw) < 12+16 {
		return nil, fmt.Errorf("%w: the private cipher is too short", errInvalidKeyMaterial)
	}
	vector, sealed := raw[:12], raw[12:]
	key, err := deriveKey(form.Secret, kdfInfoPrivate)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("%w: the signing cipher is not one this build reads", errInvalidKeyMaterial)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("%w: the signing cipher is not one this build reads", errInvalidKeyMaterial)
	}
	plain, err := gcm.Open(nil, vector, sealed, []byte(form.APIKeyID))
	if err != nil {
		return nil, fmt.Errorf("%w: the private cipher did not open", errInvalidKeyMaterial)
	}
	der, err := decodeBase64(strings.TrimSpace(string(plain)))
	if err != nil {
		return nil, fmt.Errorf("%w: the opened key is not Base64", errInvalidKeyMaterial)
	}
	parsed, err := x509.ParsePKCS8PrivateKey(der)
	if err != nil {
		return nil, fmt.Errorf("%w: the opened key is not a PKCS8 key", errInvalidKeyMaterial)
	}
	private, ok := parsed.(ed25519.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("%w: the opened key is not an Ed25519 key", errInvalidKeyMaterial)
	}
	return private, nil
}

// decodeBase64 reads standard Base64, with or without the padding.
func decodeBase64(value string) ([]byte, error) {
	trimmed := strings.TrimSpace(value)
	if raw, err := base64.StdEncoding.DecodeString(trimmed); err == nil {
		return raw, nil
	}
	return base64.RawStdEncoding.DecodeString(trimmed)
}

// signRequest is the signature one request carries.
//
// The message is the protocol's own: the api key id, the client timestamp,
// the client version, the session id and the nonce, each on its own line.
func signRequest(private ed25519.PrivateKey, apiKeyID, sessionID string, ts int64, nonce string) string {
	message := apiKeyID + "\n" + strconv.FormatInt(ts, 10) + "\n" + protocolVersion + "\n" + sessionID + "\n" + nonce
	return base64.StdEncoding.EncodeToString(ed25519.Sign(private, []byte(message)))
}

// proofOfWorkPrefix is the preimage the proof of work runs on.
//
// The hash is taken over the api key id, the application name, the session id
// and the client timestamp, and only its first thirty-two hexadecimal
// characters are kept: the search runs over that prefix.
func proofOfWorkPrefix(apiKeyID, sessionID string, ts int64) string {
	sum := sha256.Sum256([]byte(apiKeyID + "\n" + powLabel + "\n" + sessionID + "\n" + strconv.FormatInt(ts, 10)))
	return hex.EncodeToString(sum[:])[:powPrefixLength]
}

// solveProofOfWork finds the candidate the vendor accepts.
//
// The candidate is twelve random bytes in hexadecimal followed by an
// eight-digit counter, and it is accepted when the hash of the prefix and the
// candidate starts with a zero byte. The counter is bounded, so the search
// always ends, and the caller's context is checked while it runs, so a
// cancelled request stops the search instead of holding the CPU.
func solveProofOfWork(ctx context.Context, prefix string, random io.Reader) (string, error) {
	if random == nil {
		random = defaultRandomReader
	}
	buffer := make([]byte, powRandomBytes)
	if _, err := io.ReadFull(random, buffer); err != nil {
		return "", fmt.Errorf("zcode: the proof of work could not start: %w", err)
	}
	base := hex.EncodeToString(buffer)
	for counter := uint64(0); counter <= powCounterLimit; counter++ {
		if counter%1024 == 0 {
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			default:
			}
		}
		candidate := base + fmt.Sprintf("%08x", counter)
		sum := sha256.Sum256([]byte(prefix + "\n" + candidate))
		if bytes.Equal(sum[:powDifficultyBytes], powZero) {
			return candidate, nil
		}
	}
	return "", errProofOfWorkExhausted
}

// newNonce is the hexadecimal nonce one request carries: sixteen random
// bytes.
func newNonce(random io.Reader) (string, error) {
	if random == nil {
		random = defaultRandomReader
	}
	buffer := make([]byte, signatureNonceBytes)
	if _, err := io.ReadFull(random, buffer); err != nil {
		return "", fmt.Errorf("zcode: the request nonce could not be made: %w", err)
	}
	return hex.EncodeToString(buffer), nil
}

// --- the V4 handshake --------------------------------------------------------

// The handshake's own constants.
const (
	// handshakePath is the endpoint the client asks for its signing key.
	handshakePath = "/api/paas/c1f3a7e2/v2/client"
	// handshakeTimeout bounds the handshake.
	handshakeTimeout = 10 * time.Second
	// handshakeBodyLimit caps the handshake answer.
	handshakeBodyLimit = 1 << 20
)

// errSigningUnavailable says the signing material could not be had in a way
// that may be bypassed.
//
// The protocol's own answer to a handshake that failed is a request without a
// signature, so this failure is not a refusal: the request still goes out.
var errSigningUnavailable = errors.New("zcode: the signing key could not be obtained")

// errSigningRefused says the request cannot be signed and cannot go out
// unsigned either.
//
// A credential this build cannot read, and a material that was disposed, are
// both closed: the request fails instead of travelling without a signature.
var errSigningRefused = errors.New("zcode: the request cannot be signed")

// handshakeClient is the client the handshake goes through.
//
// It is separate from the request transport on purpose: the handshake is one
// bounded call that the payload telemetry must never see, and a redirect is
// never followed because a redirect could carry the credential to an origin
// nobody named.
var handshakeClient = &http.Client{
	Timeout: handshakeTimeout,
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

// handshakeAnswer is what the handshake answers.
type handshakeAnswer struct {
	Code json.RawMessage `json:"code"`
	Data struct {
		PrivateCipher string `json:"privateCipher"`
	} `json:"data"`
}

// zcodeSigner is the signing material of one generation.
type zcodeSigner struct {
	// private is the Ed25519 private key the handshake handed back.
	private ed25519.PrivateKey
	// generation is the generation this material belongs to.
	generation uint64
	// bypass says this generation signs no more.
	bypass bool
}

// signerEntry is one credential at one origin.
type signerEntry struct {
	// mu serializes the handshake for this entry, so a hundred requests
	// that arrive together make one handshake between them.
	mu sync.Mutex
	// private is the material the last handshake produced.
	private ed25519.PrivateKey
	// generation counts how many times the material was replaced.
	generation uint64
	// bypass says this generation signs no more.
	bypass bool
	// disposed says the entry was thrown away and its material must not be
	// used again.
	disposed bool
}

// signerCache holds the signing material of the credentials this process has
// seen, keyed by the credential's fingerprint and the origin it was made
// with.
//
// The key never carries the credential: a fingerprint is enough to tell one
// credential from another, and a map key is not a place a secret belongs.
type signerCache struct {
	// client is the bounded client the handshake goes through.
	client *http.Client
	// now is the clock the handshake timestamps itself with.
	now func() time.Time
	// random is the randomness the handshake nonce comes from.
	random io.Reader

	mu sync.Mutex
	// entries is the material, by fingerprint and origin.
	entries map[string]*signerEntry
	// current names, per origin, the entry that origin's last credential
	// made. A credential change disposes the entry it replaces.
	current map[string]string
}

// newSignerCache builds the cache of one client.
func newSignerCache(client *http.Client, now func() time.Time, random io.Reader) *signerCache {
	if client == nil {
		client = handshakeClient
	}
	if now == nil {
		now = time.Now
	}
	if random == nil {
		random = defaultRandomReader
	}
	return &signerCache{
		client:  client,
		now:     now,
		random:  random,
		entries: map[string]*signerEntry{},
		current: map[string]string{},
	}
}

// entryKey is the cache key of one credential at one origin.
func entryKey(fingerprintValue, origin string) string {
	return fingerprintValue + "|" + origin
}

// signerFor answers the signing material of one credential at one origin.
//
// The handshake happens once: the entry's own lock serializes it, so a
// hundred requests that arrive together make one handshake between them.
func (c *signerCache) signerFor(ctx context.Context, form zcodeCredentialForm, origin string) (zcodeSigner, error) {
	fingerprintValue := fingerprint(form.Credential)
	key := entryKey(fingerprintValue, origin)

	c.mu.Lock()
	entry, ok := c.entries[key]
	if !ok {
		entry = &signerEntry{}
		c.entries[key] = entry
	}
	// A credential change disposes the material the previous credential
	// made: the old generation is not usable any more.
	if previous, ok := c.current[origin]; ok && previous != key {
		if old, found := c.entries[previous]; found {
			old.mu.Lock()
			old.disposed = true
			old.private = nil
			old.generation++
			old.mu.Unlock()
			delete(c.entries, previous)
		}
	}
	c.current[origin] = key
	c.mu.Unlock()

	entry.mu.Lock()
	defer entry.mu.Unlock()
	if entry.disposed {
		return zcodeSigner{}, errSigningRefused
	}
	if entry.private != nil {
		return zcodeSigner{private: entry.private, generation: entry.generation, bypass: entry.bypass}, nil
	}
	private, err := c.handshake(ctx, form, origin)
	if err != nil {
		return zcodeSigner{}, err
	}
	entry.generation++
	entry.private = private
	entry.bypass = false
	return zcodeSigner{private: private, generation: entry.generation}, nil
}

// invalidate throws the material of one credential at one origin away.
//
// The vendor refused the signature, so the material is not the one it
// expects: the next request makes a new handshake.
func (c *signerCache) invalidate(fingerprintValue, origin string) {
	key := entryKey(fingerprintValue, origin)
	c.mu.Lock()
	entry, ok := c.entries[key]
	c.mu.Unlock()
	if !ok {
		return
	}
	entry.mu.Lock()
	defer entry.mu.Unlock()
	entry.private = nil
	entry.bypass = false
	entry.generation++
}

// enterBypass marks the material of one credential at one origin as given up
// on.
//
// The vendor refused the signature twice: this generation signs no more, and
// the requests that follow go out unsigned.
func (c *signerCache) enterBypass(fingerprintValue, origin string) {
	key := entryKey(fingerprintValue, origin)
	c.mu.Lock()
	entry, ok := c.entries[key]
	c.mu.Unlock()
	if !ok {
		return
	}
	entry.mu.Lock()
	defer entry.mu.Unlock()
	entry.bypass = true
}

// handshake makes the V4 handshake and answers the signing material.
//
// The handshake is one bounded call: ten seconds, no redirect, and the
// credential travels in the Authorization header as the protocol says.
func (c *signerCache) handshake(ctx context.Context, form zcodeCredentialForm, origin string) (ed25519.PrivateKey, error) {
	ts := c.now().UnixMilli()
	nonce, err := newNonce(c.random)
	if err != nil {
		return nil, err
	}
	signature, err := handshakeSignature(form, ts, nonce)
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(map[string]any{
		form.HandshakeField: form.Credential,
		"nonce":             nonce,
		"sig":               signature,
		"ts":                ts,
	})
	if err != nil {
		return nil, fmt.Errorf("%w: the handshake body could not be written", errSigningUnavailable)
	}
	endpoint := strings.TrimSuffix(origin, "/") + handshakePath
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("%w: the handshake request could not be built", errSigningUnavailable)
	}
	req.Header.Set(headerAuthorization, form.Credential)
	req.Header.Set(headerContentType, "application/json")
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: the handshake did not answer", errSigningUnavailable)
	}
	defer resp.Body.Close()
	answer, err := io.ReadAll(io.LimitReader(resp.Body, handshakeBodyLimit+1))
	if err != nil {
		return nil, fmt.Errorf("%w: the handshake answer could not be read", errSigningUnavailable)
	}
	if int64(len(answer)) > handshakeBodyLimit {
		return nil, fmt.Errorf("%w: the handshake answer is larger than %d bytes", errSigningUnavailable, handshakeBodyLimit)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: the handshake answered with status %d", errSigningUnavailable, resp.StatusCode)
	}
	var decoded handshakeAnswer
	if err := json.Unmarshal(answer, &decoded); err != nil {
		return nil, fmt.Errorf("%w: the handshake answer is not an envelope", errSigningUnavailable)
	}
	code := envelopeCodeOf(decoded.Code, true)
	if !code.present || !code.acceptable || code.value != 200 {
		return nil, fmt.Errorf("%w: the handshake answered with another code", errSigningUnavailable)
	}
	cipherText := strings.TrimSpace(decoded.Data.PrivateCipher)
	if cipherText == "" {
		return nil, fmt.Errorf("%w: the handshake carried no private cipher", errSigningUnavailable)
	}
	private, err := decryptSigningKey(form, cipherText)
	if err != nil {
		return nil, fmt.Errorf("%w: the private cipher could not be opened", errSigningUnavailable)
	}
	return private, nil
}
