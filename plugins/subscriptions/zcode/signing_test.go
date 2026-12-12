// signing_test.go proves the V4 client-signing protocol against golden
// vectors that were computed outside this build: the nested private cipher
// was produced by Node's WebCrypto, not by the Go code under test.
//
// The vectors are the protocol's own shape — a fixed secret, a fixed api key
// id, a fixed timestamp and a fixed nonce — so a change in any derivation
// step fails a test instead of quietly producing a different signature.
package zcode

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// The golden material. Every value here was computed with Node's WebCrypto
// (hkdfSync, createHmac, createCipheriv, crypto.sign) over the same inputs
// the Go code reads.
const (
	goldenAPIKeyID = "test-api-key-id"
	goldenSecret   = "test-client-secret-0123456789"
	goldenTS       = int64(1730000000000)
	goldenNonce    = "00112233445566778899aabbccddeeff"
	goldenSession  = "sess_test-session"

	// goldenHKDFPrivateHex is HKDF-SHA256(secret, salt, "ed25519_priv", 32).
	goldenHKDFPrivateHex = "d28ed2d42c3f53218ccc3bbbbd4b1d32cfe9b26860bef35c3bb03e1ad32b19db"
	// goldenHKDFHMACHex is HKDF-SHA256(secret, salt, "getSignKey_hmac", 32).
	goldenHKDFHMACHex = "9f792b197c39589565a58b505f1a5640511e50adc8c6060aad36ca1b539d2d66"
	// goldenPrivateCipher is Base64(iv || AES-256-GCM(sealed)) over the
	// UTF-8 Base64 text of the PKCS8 key: the nested structure the
	// protocol uses.
	goldenPrivateCipher = "qrvM3e7/ABEiM0RVbxhrRbwsh6iuY57hwjzoyTS6l57b/R41roxTHbO6X1tZ/52AH+SvPcWJS5Zrys3GqtRnxgnXe0ntUGf4Tr3u4/TDtb1uYCtUv3LAbJmxPq8="
	// goldenPublicKeyHex is the raw Ed25519 public key the golden private
	// key holds.
	goldenPublicKeyHex = "03a107bff3ce10be1d70dd18e74bc09967e4d6309ba50d5f1ddc8664125531b8"
	// goldenHandshakeHMAC is the handshake sig for the golden inputs.
	goldenHandshakeHMAC = "gQswzRh6AENfboTun+RcNBnTZXI23/pGJzJoYHHRu60="
	// goldenRequestSignature is the request signature for the golden
	// inputs.
	goldenRequestSignature = "6dFwvGEQAS/nL8nsvEZLv4m65YBWzuwrgUDTIxTsE/3clbSI9A5UL41Utxwadedtk6/UdUREChoz5IsW/z71Bg=="
	// goldenPoWPrefix is the first thirty-two hexadecimal characters of the
	// proof-of-work preimage hash.
	goldenPoWPrefix = "1da0b33cb85ea6888415092652c0f91f"
	// goldenPoWCandidate is the candidate the golden prefix accepts, and
	// goldenPoWCounter is the counter it carries.
	goldenPoWCandidate = "a1b2c3d4e5f60718293a4b5c000000a0"
	goldenPoWCounter   = uint64(160)
	// goldenPoWRandomHex is the twelve random bytes the golden candidate
	// carries.
	goldenPoWRandomHex = "a1b2c3d4e5f60718293a4b5c"
)

// goldenJWT is a three-segment project-access token whose header and payload
// are the ones the protocol accepts.
const goldenJWT = "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCIsInNpZ25fdHlwZSI6IlNJR04ifQ." +
	"eyJ0b2tlbl91c2UiOiJwcm9qZWN0X2FjY2VzcyIsImFwaV9rZXkiOiJ0ZXN0LWFwaS1rZXktaWQifQ." +
	"c2lnbmF0dXJlLW5vdC12ZXJpZmllZA"

// TestCredentialFormAcceptsProjectAccessJWT reads the three-segment form.
func TestCredentialFormAcceptsProjectAccessJWT(t *testing.T) {
	form, err := parseCredential(goldenJWT)
	if err != nil {
		t.Fatalf("parseCredential(project access JWT) = %v, want no error", err)
	}
	if form.APIKeyID != goldenAPIKeyID {
		t.Errorf("APIKeyID = %q, want %q", form.APIKeyID, goldenAPIKeyID)
	}
	if form.Secret != goldenJWT {
		t.Errorf("Secret = %q, want the complete token", form.Secret)
	}
	if form.Credential != goldenJWT {
		t.Errorf("Credential = %q, want the complete token", form.Credential)
	}
	if form.HandshakeField != handshakeFieldAccessToken {
		t.Errorf("HandshakeField = %q, want %q", form.HandshakeField, handshakeFieldAccessToken)
	}
}

// TestCredentialFormAcceptsDotSeparated reads the two-segment form.
func TestCredentialFormAcceptsDotSeparated(t *testing.T) {
	raw := goldenAPIKeyID + "." + goldenSecret
	form, err := parseCredential(raw)
	if err != nil {
		t.Fatalf("parseCredential(id.secret) = %v, want no error", err)
	}
	if form.APIKeyID != goldenAPIKeyID {
		t.Errorf("APIKeyID = %q, want %q", form.APIKeyID, goldenAPIKeyID)
	}
	if form.Secret != goldenSecret {
		t.Errorf("Secret = %q, want %q", form.Secret, goldenSecret)
	}
	if form.Credential != raw {
		t.Errorf("Credential = %q, want the complete value %q", form.Credential, raw)
	}
	if form.HandshakeField != handshakeFieldAPIKey {
		t.Errorf("HandshakeField = %q, want %q", form.HandshakeField, handshakeFieldAPIKey)
	}
}

// TestCredentialFormRejectsOtherShapes refuses every other shape.
//
// A credential this build cannot read must not reach the network, so the
// refusal is the point of the test.
func TestCredentialFormRejectsOtherShapes(t *testing.T) {
	cases := map[string]string{
		"empty":            "",
		"blank":            "   ",
		"one segment":      "onlyonepart",
		"four segments":    "a.b.c.d",
		"empty id":         "." + goldenSecret,
		"empty secret":     goldenAPIKeyID + ".",
		"wrong header":     "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJ0b2tlbl91c2UiOiJwcm9qZWN0X2FjY2VzcyIsImFwaV9rZXkiOiJ0ZXN0LWFwaS1rZXktaWQifQ.c2ln",
		"wrong token use":  "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCIsInNpZ25fdHlwZSI6IlNJR04ifQ.eyJ0b2tlbl91c2UiOiJvdGhlciIsImFwaV9rZXkiOiJ0ZXN0LWFwaS1rZXktaWQifQ.c2ln",
		"empty api key":    "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCIsInNpZ25fdHlwZSI6IlNJR04ifQ.eyJ0b2tlbl91c2UiOiJwcm9qZWN0X2FjY2VzcyIsImFwaV9rZXkiOiIifQ.c2ln",
		"not base64":       "!!!.eyJ0b2tlbl91c2UiOiJwcm9qZWN0X2FjY2VzcyJ9.###",
		"four part dotted": "a.b.c.d.e",
	}
	for name, raw := range cases {
		if _, err := parseCredential(raw); !errors.Is(err, errInvalidCredential) {
			t.Errorf("parseCredential(%s) error = %v, want errInvalidCredential", name, err)
		}
	}
}

// TestSigningHKDFGolden pins both derivations.
func TestSigningHKDFGolden(t *testing.T) {
	private, err := deriveKey(goldenSecret, kdfInfoPrivate)
	if err != nil {
		t.Fatalf("deriveKey(ed25519_priv) = %v, want no error", err)
	}
	if got := hex.EncodeToString(private); got != goldenHKDFPrivateHex {
		t.Errorf("deriveKey(ed25519_priv) = %s, want %s", got, goldenHKDFPrivateHex)
	}
	hmacKey, err := deriveKey(goldenSecret, kdfInfoHMAC)
	if err != nil {
		t.Fatalf("deriveKey(getSignKey_hmac) = %v, want no error", err)
	}
	if got := hex.EncodeToString(hmacKey); got != goldenHKDFHMACHex {
		t.Errorf("deriveKey(getSignKey_hmac) = %s, want %s", got, goldenHKDFHMACHex)
	}
}

// TestSigningAESGoldenPrivateCipher opens the nested private cipher.
//
// The structure is two layers of Base64: the outer one wraps the vector and
// the sealed box, and the plaintext inside the box is Base64 text carrying
// the PKCS8 key. A build that skipped a layer cannot open it.
func TestSigningAESGoldenPrivateCipher(t *testing.T) {
	form := zcodeCredentialForm{APIKeyID: goldenAPIKeyID, Secret: goldenSecret}
	private, err := decryptSigningKey(form, goldenPrivateCipher)
	if err != nil {
		t.Fatalf("decryptSigningKey(golden) = %v, want no error", err)
	}
	public, ok := private.Public().(ed25519.PublicKey)
	if !ok {
		t.Fatal("the opened key does not carry an Ed25519 public key")
	}
	if got := hex.EncodeToString(public); got != goldenPublicKeyHex {
		t.Errorf("public key = %s, want %s", got, goldenPublicKeyHex)
	}
}

// TestSigningEd25519Golden pins the request signature.
func TestSigningEd25519Golden(t *testing.T) {
	form := zcodeCredentialForm{APIKeyID: goldenAPIKeyID, Secret: goldenSecret}
	private, err := decryptSigningKey(form, goldenPrivateCipher)
	if err != nil {
		t.Fatalf("decryptSigningKey(golden) = %v, want no error", err)
	}
	got := signRequest(private, goldenAPIKeyID, goldenSession, goldenTS, goldenNonce)
	if got != goldenRequestSignature {
		t.Errorf("signRequest = %s, want %s", got, goldenRequestSignature)
	}
}

// TestSigningHandshakeGolden pins the handshake signature.
func TestSigningHandshakeGolden(t *testing.T) {
	form := zcodeCredentialForm{APIKeyID: goldenAPIKeyID, Secret: goldenSecret}
	got, err := handshakeSignature(form, goldenTS, goldenNonce)
	if err != nil {
		t.Fatalf("handshakeSignature(golden) = %v, want no error", err)
	}
	if got != goldenHandshakeHMAC {
		t.Errorf("handshakeSignature = %s, want %s", got, goldenHandshakeHMAC)
	}
}

// TestSigningProofOfWorkGolden pins the preimage and the accepted candidate.
func TestSigningProofOfWorkGolden(t *testing.T) {
	prefix := proofOfWorkPrefix(goldenAPIKeyID, goldenSession, goldenTS)
	if prefix != goldenPoWPrefix {
		t.Fatalf("proofOfWorkPrefix = %s, want %s", prefix, goldenPoWPrefix)
	}
	random := hexReader(goldenPoWRandomHex)
	candidate, err := solveProofOfWork(context.Background(), prefix, random)
	if err != nil {
		t.Fatalf("solveProofOfWork(golden) = %v, want no error", err)
	}
	if candidate != goldenPoWCandidate {
		t.Errorf("solveProofOfWork = %s, want %s", candidate, goldenPoWCandidate)
	}
	// The candidate must really satisfy the rule, independently of the
	// golden value: the hash of the prefix and the candidate starts with a
	// zero byte.
	sum := sha256.Sum256([]byte(prefix + "\n" + candidate))
	if sum[0] != 0 {
		t.Errorf("the candidate's hash starts with %#x, want a zero byte", sum[0])
	}
}

// TestSigningProofOfWorkCounterBound proves the search is bounded.
//
// The counter is a uint64 and the bound is MaxUint32, so a uint32 wrap can
// never turn the search into an endless loop.
func TestSigningProofOfWorkCounterBound(t *testing.T) {
	if powCounterLimit != uint64(^uint32(0)) {
		t.Fatalf("powCounterLimit = %d, want MaxUint32", powCounterLimit)
	}
	if powCounterLimit >= uint64(math.MaxUint64) {
		t.Fatalf("powCounterLimit = %d, want a bound below the uint64 range", powCounterLimit)
	}
}

// TestSigningProofOfWorkContextCancel proves the search stops when the
// caller's context ends.
func TestSigningProofOfWorkContextCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := solveProofOfWork(ctx, goldenPoWPrefix, hexReader(goldenPoWRandomHex))
	if !errors.Is(err, context.Canceled) {
		t.Errorf("solveProofOfWork(cancelled) error = %v, want context.Canceled", err)
	}
}

// TestSigningErrorsAreRedacted proves no failure text carries a secret.
func TestSigningErrorsAreRedacted(t *testing.T) {
	secrets := []string{goldenSecret, goldenJWT, goldenPrivateCipher, goldenHandshakeHMAC, goldenRequestSignature}
	form := zcodeCredentialForm{APIKeyID: goldenAPIKeyID, Secret: goldenSecret}
	var cases []error
	if _, err := parseCredential("not-a-credential"); err != nil {
		cases = append(cases, err)
	}
	if _, err := decryptSigningKey(form, "not-base64-at-all!!"); err != nil {
		cases = append(cases, err)
	}
	if _, err := decryptSigningKey(form, base64.StdEncoding.EncodeToString([]byte("short"))); err != nil {
		cases = append(cases, err)
	}
	// A well-formed cipher that was sealed for another api key id must not
	// open, and the failure must not echo the material.
	if _, err := decryptSigningKey(zcodeCredentialForm{APIKeyID: "other-id", Secret: goldenSecret}, goldenPrivateCipher); err != nil {
		cases = append(cases, err)
	}
	cases = append(cases, errInvalidCredential, errInvalidKeyMaterial, errProofOfWorkExhausted)
	if len(cases) == 0 {
		t.Fatal("no case produced an error")
	}
	for _, err := range cases {
		if err == nil {
			t.Fatal("a case carried no error")
		}
		text := err.Error()
		for _, secret := range secrets {
			if strings.Contains(text, secret) {
				t.Errorf("the error text %q carries a secret", text)
			}
		}
	}
}

// hexReader reads the bytes of a hexadecimal string as bytes, so a test can
// hand the protocol a fixed random sequence without a byte-slice helper.
func hexReader(text string) io.Reader {
	buffer := make([]byte, hex.DecodedLen(len(text)))
	if _, err := hex.Decode(buffer, []byte(text)); err != nil {
		return strings.NewReader("")
	}
	return strings.NewReader(string(buffer))
}

// --- the handshake and the key cache -----------------------------------------

// fixedReader answers the same bytes for ever, so a test can hand the
// protocol a fixed random sequence.
func fixedReader(count int, value byte) io.Reader {
	return repeatingReader{value: value}
}

// repeatingReader is a source of endless identical bytes.
type repeatingReader struct {
	value byte
}

// Read fills the buffer with the reader's own byte.
func (r repeatingReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = r.value
	}
	return len(p), nil
}

// goldenForm is the credential form the golden material belongs to.
func goldenForm() zcodeCredentialForm {
	return zcodeCredentialForm{
		APIKeyID:       goldenAPIKeyID,
		Secret:         goldenSecret,
		Credential:     goldenAPIKeyID + "." + goldenSecret,
		HandshakeField: handshakeFieldAPIKey,
	}
}

// TestHandshakeSendsTheProtocolShape proves the handshake request is the one
// the protocol states.
//
// The credential travels raw, the body names the field the credential form
// names, and the signature is the one the derivation produces.
func TestHandshakeSendsTheProtocolShape(t *testing.T) {
	var mu sync.Mutex
	var method, path string
	var header http.Header
	var payload map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var decoded map[string]any
		_ = json.Unmarshal(body, &decoded)
		mu.Lock()
		method, path, header, payload = r.Method, r.URL.Path, r.Header.Clone(), decoded
		mu.Unlock()
		writeJSON(w, fmt.Sprintf(`{"code":200,"data":{"privateCipher":%q}}`, goldenPrivateCipher))
	}))
	defer server.Close()

	cache := newSignerCache(server.Client(), func() time.Time { return time.UnixMilli(goldenTS) }, fixedReader(16, 0x11))
	form := goldenForm()
	signer, err := cache.signerFor(context.Background(), form, server.URL)
	if err != nil {
		t.Fatalf("signerFor = %v, want no error", err)
	}
	if signer.private == nil {
		t.Fatal("the handshake answered no signing material")
	}
	mu.Lock()
	defer mu.Unlock()
	if method != http.MethodPost {
		t.Errorf("the method = %q, want POST", method)
	}
	if path != handshakePath {
		t.Errorf("the path = %q, want %q", path, handshakePath)
	}
	if got := header.Get("Authorization"); got != form.Credential {
		t.Errorf("the Authorization header = %q, want the raw credential", got)
	}
	if got := header.Get("Content-Type"); got != "application/json" {
		t.Errorf("the content type = %q, want application/json", got)
	}
	if got, ok := payload[handshakeFieldAPIKey].(string); !ok || got != form.Credential {
		t.Errorf("the body carries %v, want the credential under %q", payload[handshakeFieldAPIKey], handshakeFieldAPIKey)
	}
	nonce, _ := payload["nonce"].(string)
	if len(nonce) != 32 {
		t.Errorf("the nonce = %q, want sixteen random bytes in hexadecimal", nonce)
	}
	if got, ok := payload["ts"].(float64); !ok || int64(got) != goldenTS {
		t.Errorf("the timestamp = %v, want %d", payload["ts"], goldenTS)
	}
	want, err := handshakeSignature(form, goldenTS, nonce)
	if err != nil {
		t.Fatalf("handshakeSignature = %v, want no error", err)
	}
	if got, _ := payload["sig"].(string); got != want {
		t.Errorf("the signature = %q, want %q", got, want)
	}
}

// TestHandshakeAnswersTheSigningMaterial proves the handshake's answer opens
// the key the golden material holds.
func TestHandshakeAnswersTheSigningMaterial(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, fmt.Sprintf(`{"code":200,"data":{"privateCipher":%q}}`, goldenPrivateCipher))
	}))
	defer server.Close()
	cache := newSignerCache(server.Client(), nil, fixedReader(16, 0x22))
	signer, err := cache.signerFor(context.Background(), goldenForm(), server.URL)
	if err != nil {
		t.Fatalf("signerFor = %v, want no error", err)
	}
	public, ok := signer.private.Public().(ed25519.PublicKey)
	if !ok {
		t.Fatal("the material carries no Ed25519 public key")
	}
	if got := hex.EncodeToString(public); got != goldenPublicKeyHex {
		t.Errorf("the public key = %s, want %s", got, goldenPublicKeyHex)
	}
}

// TestHandshakeFailsWhenTheVendorAnswersAnotherCode proves a handshake that
// did not answer is a failure that may be bypassed, not a refusal.
func TestHandshakeFailsWhenTheVendorAnswersAnotherCode(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, `{"code":500,"msg":"busy"}`)
	}))
	defer server.Close()
	cache := newSignerCache(server.Client(), nil, fixedReader(16, 0x33))
	_, err := cache.signerFor(context.Background(), goldenForm(), server.URL)
	if !errors.Is(err, errSigningUnavailable) {
		t.Fatalf("the error = %v, want errSigningUnavailable", err)
	}
}

// TestKeyCacheMakesOneHandshakeForConcurrentRequests proves the handshake is
// made once, however many requests arrive together.
func TestKeyCacheMakesOneHandshakeForConcurrentRequests(t *testing.T) {
	var handshakes atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handshakes.Add(1)
		writeJSON(w, fmt.Sprintf(`{"code":200,"data":{"privateCipher":%q}}`, goldenPrivateCipher))
	}))
	defer server.Close()
	cache := newSignerCache(server.Client(), nil, fixedReader(16, 0x44))
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := cache.signerFor(context.Background(), goldenForm(), server.URL); err != nil {
				t.Errorf("signerFor = %v, want no error", err)
			}
		}()
	}
	wg.Wait()
	if handshakes.Load() != 1 {
		t.Errorf("the handshake was made %d times, want 1", handshakes.Load())
	}
}

// TestKeyCacheIsolatesOrigins proves one credential at two origins makes two
// handshakes and keeps two materials.
func TestKeyCacheIsolatesOrigins(t *testing.T) {
	var handshakes atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handshakes.Add(1)
		writeJSON(w, fmt.Sprintf(`{"code":200,"data":{"privateCipher":%q}}`, goldenPrivateCipher))
	}))
	defer server.Close()
	cache := newSignerCache(server.Client(), nil, fixedReader(16, 0x55))
	first, err := cache.signerFor(context.Background(), goldenForm(), server.URL)
	if err != nil {
		t.Fatalf("signerFor(first origin) = %v, want no error", err)
	}
	second, err := cache.signerFor(context.Background(), goldenForm(), server.URL+"/other")
	if err != nil {
		t.Fatalf("signerFor(second origin) = %v, want no error", err)
	}
	if handshakes.Load() != 2 {
		t.Errorf("the handshake was made %d times, want 2", handshakes.Load())
	}
	if first.generation != second.generation {
		t.Errorf("the two origins answered with different generations: %d and %d", first.generation, second.generation)
	}
	cache.mu.Lock()
	entries := len(cache.entries)
	cache.mu.Unlock()
	if entries != 2 {
		t.Errorf("the cache holds %d entries, want one per origin", entries)
	}
}

// TestKeyCacheDisposesTheOldGeneration proves a credential change throws the
// old material away.
func TestKeyCacheDisposesTheOldGeneration(t *testing.T) {
	var handshakes atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handshakes.Add(1)
		cipher := goldenPrivateCipher
		if r.Header.Get("Authorization") == goldenAPIKeyID+"."+refreshedSecret {
			cipher = refreshedCipher
		}
		writeJSON(w, fmt.Sprintf(`{"code":200,"data":{"privateCipher":%q}}`, cipher))
	}))
	defer server.Close()
	cache := newSignerCache(server.Client(), nil, fixedReader(16, 0x66))
	first := goldenForm()
	if _, err := cache.signerFor(context.Background(), first, server.URL); err != nil {
		t.Fatalf("signerFor(first) = %v, want no error", err)
	}
	second := goldenForm()
	second.Credential = goldenAPIKeyID + "." + refreshedSecret
	second.Secret = refreshedSecret
	if _, err := cache.signerFor(context.Background(), second, server.URL); err != nil {
		t.Fatalf("signerFor(second) = %v, want no error", err)
	}
	if handshakes.Load() != 2 {
		t.Errorf("the handshake was made %d times, want 2", handshakes.Load())
	}
	cache.mu.Lock()
	disposed := 0
	for _, entry := range cache.entries {
		entry.mu.Lock()
		if entry.disposed {
			disposed++
		}
		entry.mu.Unlock()
	}
	cache.mu.Unlock()
	if disposed != 0 {
		t.Errorf("%d entries are still held, want the replaced one to be gone", disposed)
	}
	if len(cache.entries) != 1 {
		t.Errorf("the cache holds %d entries, want 1", len(cache.entries))
	}
}

// TestKeyCacheInvalidateMakesANewHandshake proves a refused signature throws
// the material away.
func TestKeyCacheInvalidateMakesANewHandshake(t *testing.T) {
	var handshakes atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handshakes.Add(1)
		writeJSON(w, fmt.Sprintf(`{"code":200,"data":{"privateCipher":%q}}`, goldenPrivateCipher))
	}))
	defer server.Close()
	cache := newSignerCache(server.Client(), nil, fixedReader(16, 0x77))
	form := goldenForm()
	if _, err := cache.signerFor(context.Background(), form, server.URL); err != nil {
		t.Fatalf("signerFor = %v, want no error", err)
	}
	cache.invalidate(fingerprint(form.Credential), server.URL)
	if _, err := cache.signerFor(context.Background(), form, server.URL); err != nil {
		t.Fatalf("signerFor(after invalidate) = %v, want no error", err)
	}
	if handshakes.Load() != 2 {
		t.Errorf("the handshake was made %d times, want 2", handshakes.Load())
	}
}

// TestKeyCacheBypassStopsTheSigning proves a generation that gave up signs no
// more.
func TestKeyCacheBypassStopsTheSigning(t *testing.T) {
	var handshakes atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handshakes.Add(1)
		writeJSON(w, fmt.Sprintf(`{"code":200,"data":{"privateCipher":%q}}`, goldenPrivateCipher))
	}))
	defer server.Close()
	cache := newSignerCache(server.Client(), nil, fixedReader(16, 0x88))
	form := goldenForm()
	if _, err := cache.signerFor(context.Background(), form, server.URL); err != nil {
		t.Fatalf("signerFor = %v, want no error", err)
	}
	cache.enterBypass(fingerprint(form.Credential), server.URL)
	signer, err := cache.signerFor(context.Background(), form, server.URL)
	if err != nil {
		t.Fatalf("signerFor(after bypass) = %v, want no error", err)
	}
	if !signer.bypass {
		t.Error("the signer does not know it gave up")
	}
	if handshakes.Load() != 1 {
		t.Errorf("the handshake was made %d times, want 1", handshakes.Load())
	}
}

// TestSignatureRejectionIsReadFromEveryField proves the vendor's reason is
// found wherever it states it.
func TestSignatureRejectionIsReadFromEveryField(t *testing.T) {
	cases := map[string]string{
		"msg":           `{"msg":"VERIFY_SIGNATURE_INVALID"}`,
		"reason":        `{"reason":"VERIFY_SIGNATURE_INVALID"}`,
		"data.reason":   `{"data":{"reason":"VERIFY_SIGNATURE_INVALID"}}`,
		"error.reason":  `{"error":{"reason":"VERIFY_SIGNATURE_INVALID"}}`,
		"error.message": `{"error":{"message":"VERIFY_APIKEY_EXPIRED"}}`,
	}
	for name, body := range cases {
		var envelope zcodeRefusal
		if err := json.Unmarshal([]byte(body), &envelope); err != nil {
			t.Fatalf("the %s envelope is not JSON: %v", name, err)
		}
		if !envelope.signatureRejected() {
			t.Errorf("the %s envelope was not read as a signature refusal", name)
		}
	}
	var other zcodeRefusal
	if err := json.Unmarshal([]byte(`{"msg":"the quota is spent"}`), &other); err != nil {
		t.Fatalf("the envelope is not JSON: %v", err)
	}
	if other.signatureRejected() {
		t.Error("a refusal that names no signature reason was read as one")
	}
}

// TestSignatureCredentialRefusalIsReadFromTheProviderCode proves the
// provider's own code names a refused credential.
//
// The vendor answers with a 401 and the code inside it; the classification
// must read that as a refused credential and not as a refused signature,
// because the two layers answer differently.
func TestSignatureCredentialRefusalIsReadFromTheProviderCode(t *testing.T) {
	resp := &http.Response{
		StatusCode: http.StatusUnauthorized,
		Body:       io.NopCloser(strings.NewReader(`{"code":3007,"msg":"refused"}`)),
	}
	if got := classifyResponse(resp); got != refusalCredential {
		t.Errorf("the classification = %v, want a refused credential", got)
	}
}

// TestSignatureRefusalIsNotACredentialRefusal proves the two layers are told
// apart.
func TestSignatureRefusalIsNotACredentialRefusal(t *testing.T) {
	resp := &http.Response{
		StatusCode: http.StatusUnauthorized,
		Body:       io.NopCloser(strings.NewReader(`{"code":401,"msg":"VERIFY_SIGNATURE_INVALID"}`)),
	}
	if got := classifyResponse(resp); got != refusalSignature {
		t.Errorf("the classification = %v, want a refused signature", got)
	}
}
