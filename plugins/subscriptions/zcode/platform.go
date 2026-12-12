// platform.go is the identity this client tells the vendor about: the
// platform, the operating system, the release, the locale and the timezone.
//
// The values are the ones ZCode's own client sends. The parts that depend on
// the operating system live in build-tagged files, so the three systems
// Forebrain ships for answer the same way: no system answers "unknown" where
// another one answers a fact.
//
// Nothing here is a secret, but the values are still facts about the user's
// machine, so they are computed once and carried, not guessed per request.
package zcode

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"os"
	"runtime"
	"strings"
	"time"
	"unicode"
)

// The headers the identity travels under.
const (
	headerPlatform   = "X-Platform"
	headerOSCategory = "X-Os-Category"
	headerOSVersion  = "X-Os-Version"
	headerLanguage   = "X-Client-Language"
	headerTimezone   = "X-Client-Timezone"
)

// unknownValue is what a fact this build cannot read is reported as. It is a
// word, not an empty header: a header with no value is a header nobody read.
const unknownValue = "unknown"

// zcodeIdentity is the set of facts one request's identity headers carry.
type zcodeIdentity struct {
	// Platform is the platform token: the operating system's own token
	// and the architecture's own token, joined by a dash.
	Platform string
	// Category is the operating system category: macos, windows or linux.
	Category string
	// Release is the operating system's release.
	Release string
	// Language is the printable locale, or "unknown".
	Language string
	// Timezone is the printable zone, or "unknown".
	Timezone string
}

// platformFacts are the host facts the identity is built from.
//
// A test injects its own, so a header's value can be checked on one machine
// without a second operating system.
type platformFacts struct {
	// GOOS is the operating system, as Go names it.
	GOOS string
	// GOARCH is the architecture, as Go names it.
	GOARCH string
	// Release is the operating system's release.
	Release string
	// Language is the printable locale.
	Language string
	// Timezone is the printable zone.
	Timezone string
}

// hostFacts reads the facts of the machine this build runs on.
func hostFacts() platformFacts {
	return platformFacts{
		GOOS:     runtime.GOOS,
		GOARCH:   runtime.GOARCH,
		Release:  hostOSRelease(),
		Language: clientLanguage(),
		Timezone: clientTimezone(),
	}
}

// identityFrom builds the identity from the facts.
//
// An empty fact becomes "unknown": a header this build cannot fill is
// reported as unreadable rather than as blank.
func identityFrom(facts platformFacts) zcodeIdentity {
	identity := zcodeIdentity{
		Platform: nodeOSToken(facts.GOOS) + "-" + nodeArchToken(facts.GOARCH),
		Category: osCategoryToken(facts.GOOS),
		Release:  strings.TrimSpace(facts.Release),
		Language: strings.TrimSpace(facts.Language),
		Timezone: strings.TrimSpace(facts.Timezone),
	}
	if identity.Release == "" {
		identity.Release = unknownValue
	}
	if identity.Language == "" {
		identity.Language = unknownValue
	}
	if identity.Timezone == "" {
		identity.Timezone = unknownValue
	}
	return identity
}

// nodeOSToken is the operating system's own token.
//
// It is not Go's name: the vendor reads the token a client process reports
// as its platform, and Windows' is "win32" under Go's "windows".
func nodeOSToken(goos string) string {
	switch goos {
	case "darwin":
		return "darwin"
	case "windows":
		return "win32"
	case "linux":
		return "linux"
	default:
		return goos
	}
}

// nodeArchToken is the architecture's own token.
//
// It is not Go's name either: the vendor reads the token a client process
// reports as its architecture, and an x86-64 one is "x64".
func nodeArchToken(goarch string) string {
	switch goarch {
	case "amd64":
		return "x64"
	case "arm64":
		return "arm64"
	case "386":
		return "ia32"
	default:
		return goarch
	}
}

// osCategoryToken is the operating system's category.
//
// It is a mapping of its own and not the platform token: macOS is "macos"
// where its platform token is "darwin".
func osCategoryToken(goos string) string {
	switch goos {
	case "darwin":
		return "macos"
	case "windows":
		return "windows"
	case "linux":
		return "linux"
	default:
		return goos
	}
}

// clientLanguage is this process's locale, or "unknown".
//
// The locale is read from the environment the way a client process reads it,
// and only the language part of it is kept: the codeset and the modifier are
// the shell's business, not the protocol's.
func clientLanguage() string {
	for _, name := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		value := strings.TrimSpace(os.Getenv(name))
		if value == "" {
			continue
		}
		value = strings.TrimSpace(strings.SplitN(value, ".", 2)[0])
		value = strings.TrimSpace(strings.SplitN(value, "@", 2)[0])
		value = strings.ReplaceAll(value, "_", "-")
		if printable(value) {
			return value
		}
	}
	return unknownValue
}

// clientTimezone is this machine's zone, or "unknown".
func clientTimezone() string {
	name := strings.TrimSpace(time.Local.String())
	if !printable(name) {
		return unknownValue
	}
	return name
}

// printable reports whether a value may travel in a header.
//
// A header carrying a control character is a header a server may answer in
// an unexpected way, so a value that holds one is not sent.
func printable(value string) bool {
	if value == "" {
		return false
	}
	for _, r := range value {
		if !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}

// normalizeSessionID is the session id ZCode's own client sends.
//
// The agent runtime prefixes a session id with the kind of session it is, and
// the protocol strips those prefixes: one session has one id, whichever
// surface started it.
func normalizeSessionID(id string) string {
	value := strings.TrimSpace(id)
	value = strings.TrimPrefix(value, "sess_")
	value = strings.TrimPrefix(value, "subagent_agent_")
	return strings.TrimSpace(value)
}

// newSessionID makes the fallback session id one client keeps for its whole
// life.
//
// A session id is never empty: a signature is computed over it, and an empty
// one would make every client of this machine look like the same session.
func newSessionID() string {
	buffer := make([]byte, 16)
	if _, err := rand.Read(buffer); err != nil {
		return "zcode-client-session"
	}
	return hex.EncodeToString(buffer)
}

// apply writes the identity headers onto a request.
func (i zcodeIdentity) apply(header http.Header) {
	header.Set(headerPlatform, i.Platform)
	header.Set(headerOSCategory, i.Category)
	header.Set(headerOSVersion, i.Release)
	header.Set(headerLanguage, i.Language)
	header.Set(headerTimezone, i.Timezone)
}
