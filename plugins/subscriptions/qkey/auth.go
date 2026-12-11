// auth.go owns the QKey credential: where it comes from (QKey's own state
// files and the platform's secret store, read-only), where it is kept (the
// Forebrain state store, with a file fallback for the request path), and how
// it is revealed without ever printing it.
//
// The card server is never asked for a credential: this plugin reads what
// QKey itself sealed, so signing in here cannot invalidate the owner's QKey.
// Nothing under QKey's state directory is ever written.
package qkey

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/subscription"
)

// credentialSection is the fb_config section the credential lands in.
const credentialSection = "auth.qkey"

// The sealed references QKey's own stores write. Each platform seals the
// credential in its own store and leaves a reference behind.
const (
	refKeychain      = "mac-keychain-v2:" // the macOS login keychain
	refKeychainOld   = "mac-keychain:"    // the prefix QKey itself dropped
	refDPAPI         = "dpapi:"           // the Windows DPAPI store
	refSecretService = "secret-service:"  // the Linux Secret Service
)

// The stores a sealed reference can name.
const (
	storeKeychain      = "keychain"
	storeDPAPI         = "dpapi"
	storeSecretService = "secret-service"
)

// ErrNoLocalInstall answers "this machine has no QKey install to read".
var ErrNoLocalInstall = errors.New("qkey: no local QKey install was found")

// ErrCredentialUnreadable answers "QKey's credential could not be read out
// of the platform's secret store".
var ErrCredentialUnreadable = errors.New("qkey: QKey's credential could not be read from the system secret store")

// deviceIDPattern is the shape of QKey's device id.
var deviceIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{3,127}$`)

// Credential is one imported QKey device credential: the device the relay
// bills, the cards the relay accepts, and the per-card token that signs a
// request.
type Credential struct {
	Server     string            `json:"server"`
	Device     string            `json:"device"`
	UserID     string            `json:"user_id"`
	Codes      []string          `json:"codes"`
	Tokens     map[string]string `json:"tokens"`
	ObtainedAt time.Time         `json:"obtained_at"`
}

// signingPair is the card and the token a request is signed with.
func (c Credential) signingPair() (code string, token string, ok bool) {
	for _, code := range c.Codes {
		if token := strings.TrimSpace(c.Tokens[code]); token != "" {
			return code, token, true
		}
	}
	return "", "", false
}

// credentialPath is the file the request path reads: the run-time transport
// has no state handle, so the credential also lives in a file under the
// Forebrain home.
func credentialPath(home string) string {
	return filepath.Join(home, "qkey.json")
}

// loadCredential reads the stored credential. The state store and the file
// may both hold one, and the fresher wins.
func loadCredential(ctx context.Context, db *sql.DB, home string) (Credential, bool, error) {
	var stored, filed Credential
	var haveStored, haveFiled bool
	if db != nil {
		raw, err := (&state.ConfigStore{DB: db}).LoadCredential(ctx, credentialSection)
		if err != nil {
			return Credential{}, false, err
		}
		if len(raw) > 0 {
			if err := json.Unmarshal(raw, &stored); err != nil {
				return Credential{}, false, fmt.Errorf("qkey: stored credential: %w", err)
			}
			haveStored = true
		}
	}
	if raw, err := os.ReadFile(credentialPath(home)); err == nil {
		if err := json.Unmarshal(raw, &filed); err != nil {
			return Credential{}, false, fmt.Errorf("qkey: credential file: %w", err)
		}
		haveFiled = true
	} else if !os.IsNotExist(err) {
		return Credential{}, false, err
	}
	switch {
	case haveStored && haveFiled:
		if filed.ObtainedAt.After(stored.ObtainedAt) {
			return filed, true, nil
		}
		return stored, true, nil
	case haveStored:
		return stored, true, nil
	case haveFiled:
		return filed, true, nil
	}
	return Credential{}, false, nil
}

// saveCredential writes the credential to both places loadCredential reads. A
// nil DB leaves only the file (0600: it holds the plaintext token).
func saveCredential(ctx context.Context, db *sql.DB, home string, cred Credential) error {
	raw, err := json.Marshal(cred)
	if err != nil {
		return err
	}
	if db != nil {
		if err := (&state.ConfigStore{DB: db}).SaveCredential(ctx, credentialSection, raw); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(home, 0o700); err != nil {
		return err
	}
	return os.WriteFile(credentialPath(home), raw, 0o600)
}

// clearCredential removes the stored credential from both places.
func clearCredential(ctx context.Context, db *sql.DB, home string) error {
	if db != nil {
		if err := (&state.ConfigStore{DB: db}).SaveCredential(ctx, credentialSection, nil); err != nil {
			return err
		}
	}
	if err := os.Remove(credentialPath(home)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// stateDir is QKey's own state directory: the environment overrides first,
// then the platform default.
func stateDir() (string, error) {
	for _, key := range []string{"QODR_STATE", "QKEY_STATE"} {
		if value := strings.TrimSpace(os.Getenv(key)); value != "" {
			return filepath.Clean(value), nil
		}
	}
	return defaultStateDir(runtime.GOOS)
}

// defaultStateDir is QKey's own state directory on the given operating
// system. The operating system is a parameter so the three rules can be
// checked from one test on any host; the running build passes its own.
func defaultStateDir(goos string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	switch goos {
	case "darwin":
		return filepath.Join(home, "Library", "Application Support", "QKey", "state"), nil
	case "windows":
		if dir := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); dir != "" {
			return filepath.Join(dir, "QKey", "state"), nil
		}
		return filepath.Join(home, "AppData", "Local", "QKey", "state"), nil
	case "linux":
		if dir := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); dir != "" {
			return filepath.Join(dir, "QKey", "state"), nil
		}
		return filepath.Join(home, ".local", "share", "QKey", "state"), nil
	}
	return "", fmt.Errorf("qkey: no QKey state directory is known for %s", goos)
}

// qkeyDeviceIdentity is the part of device-identity.json the plugin reads.
type qkeyDeviceIdentity struct {
	MachineCode string `json:"machine_code"`
}

// qkeyRedeems is the part of redeems.json the plugin reads.
type qkeyRedeems struct {
	UserID string `json:"user_id"`
	Codes  []struct {
		Code        string `json:"code"`
		ClientToken string `json:"client_token"`
	} `json:"codes"`
}

// qkeyPool is the part of pool.json the plugin reads. QKey keeps the card
// pool here, and the field called code_masked holds the full card number.
type qkeyPool struct {
	Accounts []struct {
		CodeMasked  string `json:"code_masked"`
		ClientToken string `json:"client_token"`
	} `json:"accounts"`
}

// sealedCard is one card and the sealed reference to its token.
type sealedCard struct {
	code      string
	reference string
}

// importLocal reads QKey's own state files and the platform secret store
// and answers the credential they hold. It writes nothing under QKey's state
// directory and asks the card server for nothing.
func importLocal(ctx context.Context) (Credential, error) {
	dir, err := stateDir()
	if err != nil {
		return Credential{}, err
	}
	device, err := readDeviceIdentity(dir)
	if err != nil {
		return Credential{}, err
	}
	userID, cards, err := readCards(dir)
	if err != nil {
		return Credential{}, err
	}
	cred := Credential{
		Server:     relayServer,
		Device:     device,
		UserID:     userID,
		ObtainedAt: time.Now().UTC(),
		Tokens:     map[string]string{},
	}
	for _, card := range cards {
		token, err := revealToken(ctx, card.reference)
		if err != nil {
			return Credential{}, err
		}
		cred.Codes = append(cred.Codes, card.code)
		cred.Tokens[card.code] = token
	}
	if len(cred.Codes) == 0 {
		return Credential{}, fmt.Errorf("%w: it holds no redeemed card", ErrNoLocalInstall)
	}
	return cred, nil
}

// readDeviceIdentity reads the device id QKey bills the relay with.
func readDeviceIdentity(dir string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "device-identity.json"))
	if err != nil {
		if os.IsNotExist(err) {
			return "", fmt.Errorf("%w: %s holds no device identity", ErrNoLocalInstall, dir)
		}
		return "", fmt.Errorf("qkey: read the device identity: %w", err)
	}
	var identity qkeyDeviceIdentity
	if err := json.Unmarshal(raw, &identity); err != nil {
		return "", fmt.Errorf("qkey: read the device identity: %w", err)
	}
	device := strings.TrimSpace(identity.MachineCode)
	if !deviceIDPattern.MatchString(device) {
		return "", fmt.Errorf("qkey: the device identity holds no usable device id")
	}
	return device, nil
}

// readCards reads the cards QKey redeemed and the sealed reference to each
// card's token. redeems.json is the primary source; pool.json holds the
// same cards and covers an install whose redeem list is empty.
func readCards(dir string) (string, []sealedCard, error) {
	var redeems qkeyRedeems
	redeemRaw, redeemErr := os.ReadFile(filepath.Join(dir, "redeems.json"))
	if redeemErr == nil {
		if err := json.Unmarshal(redeemRaw, &redeems); err != nil {
			return "", nil, fmt.Errorf("qkey: read the redeem list: %w", err)
		}
	} else if !os.IsNotExist(redeemErr) {
		return "", nil, fmt.Errorf("qkey: read the redeem list: %w", redeemErr)
	}
	var pool qkeyPool
	poolRaw, poolErr := os.ReadFile(filepath.Join(dir, "pool.json"))
	if poolErr == nil {
		if err := json.Unmarshal(poolRaw, &pool); err != nil {
			return "", nil, fmt.Errorf("qkey: read the card pool: %w", err)
		}
	} else if !os.IsNotExist(poolErr) {
		return "", nil, fmt.Errorf("qkey: read the card pool: %w", poolErr)
	}
	if redeemErr != nil && poolErr != nil {
		return "", nil, fmt.Errorf("%w: %s holds no redeemed card", ErrNoLocalInstall, dir)
	}
	userID := strings.TrimSpace(redeems.UserID)
	cards := make([]sealedCard, 0, len(redeems.Codes)+len(pool.Accounts))
	seen := map[string]bool{}
	add := func(code, reference string) {
		code = strings.TrimSpace(code)
		reference = strings.TrimSpace(reference)
		if code == "" || reference == "" || seen[code] {
			return
		}
		seen[code] = true
		cards = append(cards, sealedCard{code: code, reference: reference})
	}
	for _, entry := range redeems.Codes {
		add(entry.Code, entry.ClientToken)
	}
	for _, account := range pool.Accounts {
		add(account.CodeMasked, account.ClientToken)
	}
	return userID, cards, nil
}

// sealedRef is one parsed reference: the store that holds the credential
// and the key that store knows it by.
type sealedRef struct {
	store   string
	payload string
}

// parseReference reads the format of a sealed reference. The format names
// the store; the payload is the key that store knows the credential by.
func parseReference(reference string) (sealedRef, error) {
	ref := strings.TrimSpace(reference)
	switch {
	case strings.HasPrefix(ref, refKeychain):
		return sealedRef{store: storeKeychain, payload: strings.TrimPrefix(ref, refKeychain)}, nil
	case strings.HasPrefix(ref, refDPAPI):
		return sealedRef{store: storeDPAPI, payload: strings.TrimPrefix(ref, refDPAPI)}, nil
	case strings.HasPrefix(ref, refSecretService):
		return sealedRef{store: storeSecretService, payload: strings.TrimPrefix(ref, refSecretService)}, nil
	case strings.HasPrefix(ref, refKeychainOld):
		return sealedRef{}, fmt.Errorf("%w: QKey's old keychain reference is no longer supported", ErrCredentialUnreadable)
	}
	return sealedRef{}, fmt.Errorf("%w: the reference format is not one this build knows", ErrCredentialUnreadable)
}

// revealToken turns one sealed reference into the plaintext token. The
// token never appears in an error.
func revealToken(ctx context.Context, reference string) (string, error) {
	ref, err := parseReference(reference)
	if err != nil {
		return "", err
	}
	token, err := readSecret(ctx, ref)
	if err != nil {
		return "", err
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return "", fmt.Errorf("%w: the credential it holds is empty", ErrCredentialUnreadable)
	}
	return token, nil
}

// refreshCredential reads the credential out of QKey's own store again — a
// re-activated card seals a new token — and keeps the fresh one.
func refreshCredential(ctx context.Context, env subscription.Env) (Credential, error) {
	credential, err := importLocal(ctx)
	if err != nil {
		return Credential{}, err
	}
	_ = saveCredential(ctx, env.DB, env.Home, credential)
	return credential, nil
}

// readSecret reads one credential out of the platform's own secret store.
// The indirection lets one test exercise the dispatch for every platform's
// reference format; the build-tagged files supply the real reader.
var readSecret = platformSecret

// maskedCode is the form a surface may show: the first twelve characters,
// an ellipsis, and the last six. The full card number never leaves the
// process.
func maskedCode(code string) string {
	code = strings.TrimSpace(code)
	if code == "" {
		return ""
	}
	const head, tail = 12, 6
	if len(code) <= head+tail {
		return "…"
	}
	return code[:head] + "…" + code[len(code)-tail:]
}
