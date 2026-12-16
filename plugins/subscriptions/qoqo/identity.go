// identity.go carries the client identity the plugin presents to the gateway:
// its version strings, its machine fingerprint, and the Cosy-* header suite
// every gateway request wears.
//
// The identity is fabricated, not imported: QoQo detects a native COSY request
// and re-signs it with the active pool card, so the machine identity is a
// stable UUID the plugin keeps under the Forebrain home and the token sealed
// into the runtime auth fields is a placeholder QoQo replaces.
package qoqo

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Client identity constants, verbatim from the official client.
const (
	CosyVersion     = "1.1.79-hotfix.19"
	ClientType      = "5"   // 5 = CLI
	BusinessProduct = "cli" //
	BusinessType    = "agent"
	DefaultScene    = "app"
)

// UserAgent is the HTTP User-Agent the official CLI sends.
var UserAgent = "qoder/" + CosyVersion

// The endpoints, overridable so every test drives an httptest.Server instead
// of the production gateway.
var (
	// GatewayBaseURL is the API gateway host that serves the international
	// pool: the listing, chat and usage paths all live here.
	GatewayBaseURL = "https://openapi.qoder.sh"
	// InferBaseURL is the host the chat call alone lives on. The official
	// client posts its RemoteChatAsk to api.qoder.sh and sends everything else
	// to openapi.qoder.sh; the two hosts speak different bodies for the same
	// path (see inferPath). Posting an Encode=1 body to the openapi host now
	// answers the gateway's canned 504 "First Token Timeout or Upstream
	// Timeout" after ~200ms, which is what every qoqo turn saw (2026-12-16).
	InferBaseURL = "https://api.qoder.sh"
)

// RegionGlobal is the X-Qoder-Region value the official client sends to the
// global region gateway. api.qoder.sh answers 404 "Region Not Found" without
// it; openapi.qoder.sh neither needs nor reads it.
const RegionGlobal = "2"

// openapiURL prefixes one of the gateway's non-/algo paths (usage, import
// probe) with GatewayBaseURL.
func openapiURL(path string) string {
	return strings.TrimRight(GatewayBaseURL, "/") + path
}

// MachineIdentity is the machine fingerprint the gateway ties a device token
// to: the machine id, the UMID machine token, and the machine type the client
// reports.
type MachineIdentity struct {
	MachineID    string `json:"machine_id"`
	MachineToken string `json:"machine_token,omitempty"`
	MachineType  string `json:"machine_type,omitempty"`
}

// LoadOrCreateMachineIdentity resolves the machine identity from the
// Forebrain home: a stable UUIDv4 is generated once and reused by every later
// request.
func LoadOrCreateMachineIdentity(forebrainHome string) MachineIdentity {
	path := filepath.Join(forebrainHome, "qoqo-machine.json")
	if raw, err := os.ReadFile(path); err == nil {
		var id MachineIdentity
		if json.Unmarshal(raw, &id) == nil && strings.TrimSpace(id.MachineID) != "" {
			return id
		}
	}
	id := MachineIdentity{MachineID: mustUUIDv4(), MachineType: ClientType}
	_ = os.MkdirAll(forebrainHome, 0o700)
	if raw, err := json.Marshal(id); err == nil {
		_ = os.WriteFile(path, raw, 0o600)
	}
	return id
}

// MachineOS is the arch_os token the client reports (aarch64_darwin,
// x86_64_linux, x86_64_win32).
func MachineOS() string {
	arch := runtime.GOARCH
	switch arch {
	case "amd64":
		arch = "x86_64"
	case "arm64":
		arch = "aarch64"
	}
	osName := runtime.GOOS
	if osName == "windows" {
		osName = "win32"
	}
	return arch + "_" + osName
}

// machineHostname is cached once: every request sends it, and os.Hostname is a
// syscall.
var machineHostname = syncOnceString(func() string {
	host, err := os.Hostname()
	if err != nil || strings.TrimSpace(host) == "" {
		return "localhost"
	}
	return strings.TrimSpace(host)
})

// syncOnceString memoizes a value computed at most once.
func syncOnceString(fn func() string) func() string {
	var once sync.Once
	var value string
	return func() string {
		once.Do(func() { value = fn() })
		return value
	}
}

// PrepareSpec names one gateway call: the API path (without the /algo prefix
// the gateway mounts the algo service under), the already-encoded request body
// ("" for GET), and the path the COSY signature covers.
type PrepareSpec struct {
	Path        string // e.g. /api/v2/model/list?Encode=1
	EncodedBody string
	SignPath    string // e.g. /api/v2/model/list
	ModelKey    string // X-Model-Key for inference calls ("" otherwise)
	ModelSource string
	// BaseURL is the host this request goes to; "" means GatewayBaseURL. The
	// chat call names InferBaseURL, everything else leaves it empty.
	BaseURL string
	// Region is the X-Qoder-Region value to send; "" sends no such header.
	Region string
}

// Credentials is the fabricated client identity QoQo re-signs. The token is a
// placeholder, never a real Qoder credential; QoQo swaps in the pool card.
type Credentials struct {
	UID              string
	OrganizationID   string
	OrganizationTags []string
	EncryptUserInfo  string
	CosyKey          string
}

// dummyToken is the placeholder OAuth token the fabricated identity seals. It
// is synthetic, not a secret, and never reaches the gateway as a real
// credential: QoQo re-signs every COSY request with the active pool card.
const dummyToken = "jt-dummytoken123"

// fabricateCredentials builds the runtime auth fields from a stable local UID.
func fabricateCredentials(uid string) (Credentials, error) {
	enc, key, err := GenerateRuntimeAuthFields(RuntimeAuthInput{
		UID: uid, SecurityOAuthTok: dummyToken, DataPolicyAgreed: true,
	})
	if err != nil {
		return Credentials{}, err
	}
	return Credentials{UID: uid, EncryptUserInfo: enc, CosyKey: key}, nil
}

// PrepareRequestHeaders builds the full request the official client would
// send: the absolute URL (with the /algo prefix) and the complete Cosy-* header
// suite plus the signed Authorization.
func PrepareRequestHeaders(creds Credentials, id MachineIdentity, spec PrepareSpec) (url string, headers http.Header, body string, err error) {
	if strings.TrimSpace(creds.UID) == "" || creds.EncryptUserInfo == "" || creds.CosyKey == "" {
		return "", nil, "", fmt.Errorf("qoqo: credentials carry no runtime auth fields; sign in again")
	}
	base := spec.BaseURL
	if strings.TrimSpace(base) == "" {
		base = GatewayBaseURL
	}
	url = strings.TrimRight(base, "/") + "/algo" + spec.Path
	headers = http.Header{}
	headers.Set("Accept", "application/json, text/plain, */*")
	headers.Set("User-Agent", UserAgent)
	headers.Set("Login-Version", "v2")
	headers.Set("Cosy-Version", CosyVersion)
	headers.Set("Cosy-ClientType", ClientType)
	headers.Set("Cosy-Business-Product", BusinessProduct)
	headers.Set("Cosy-Business-Type", BusinessType)
	headers.Set("Cosy-Scene", DefaultScene)
	headers.Set("Cosy-Data-Policy", "agree")
	headers.Set("Cosy-Date", strconv.FormatInt(time.Now().Unix(), 10))
	headers.Set("Cosy-Key", creds.CosyKey)
	headers.Set("Cosy-MachineId", id.MachineID)
	headers.Set("Cosy-MachineToken", id.MachineToken)
	headers.Set("Cosy-MachineType", id.MachineType)
	headers.Set("Cosy-MachineOS", MachineOS())
	headers.Set("Cosy-MachineHostname", machineHostname())
	headers.Set("Cosy-User", creds.UID)
	if creds.OrganizationID != "" {
		headers.Set("Cosy-Organization-Id", creds.OrganizationID)
	}
	if len(creds.OrganizationTags) > 0 {
		headers.Set("Cosy-Organization-Tags", strings.Join(creds.OrganizationTags, ","))
	}
	if spec.ModelKey != "" {
		headers.Set("X-Model-Key", spec.ModelKey)
		source := spec.ModelSource
		if source == "" {
			source = "system"
		}
		headers.Set("X-Model-Source", source)
	}
	if spec.Region != "" {
		headers.Set("X-Qoder-Region", spec.Region)
	}
	requestID, err := newUUIDv4()
	if err != nil {
		return "", nil, "", err
	}
	headers.Set("Authorization", SignCosyBearer(requestID, creds.EncryptUserInfo, creds.CosyKey,
		headers.Get("Cosy-Date"), spec.EncodedBody, spec.SignPath))
	body = spec.EncodedBody
	if body != "" {
		headers.Set("Content-Type", "application/json")
	}
	return url, headers, body, nil
}

// newUUIDv4 is the random UUID every protocol step names a request with.
func newUUIDv4() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("qoqo: uuid: %w", err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	hexed := hex.EncodeToString(b[:])
	return hexed[0:8] + "-" + hexed[8:12] + "-" + hexed[12:16] + "-" + hexed[16:20] + "-" + hexed[20:], nil
}

func mustUUIDv4() string {
	id, err := newUUIDv4()
	if err != nil {
		// A crypto/rand failure means the process cannot run any flow anyway.
		return "00000000-0000-4000-8000-000000000000"
	}
	return id
}
