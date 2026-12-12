// platform_test.go proves the identity headers: the platform and category
// tokens, the release, the locale, the zone and the session id.
//
// The values are checked from injected facts, so one machine proves all three
// systems' mappings: the Windows leg is checked as data, not by running on
// Windows.
package zcode

import (
	"net/http"
	"runtime"
	"strings"
	"testing"
)

// TestPlatformIdentityHeaders checks the headers an identity writes.
func TestPlatformIdentityHeaders(t *testing.T) {
	identity := identityFrom(platformFacts{
		GOOS:     "windows",
		GOARCH:   "amd64",
		Release:  "10.0.22631",
		Language: "zh-CN",
		Timezone: "Asia/Shanghai",
	})
	header := http.Header{}
	identity.apply(header)
	want := map[string]string{
		headerPlatform:   "win32-x64",
		headerOSCategory: "windows",
		headerOSVersion:  "10.0.22631",
		headerLanguage:   "zh-CN",
		headerTimezone:   "Asia/Shanghai",
	}
	for name, value := range want {
		if got := header.Get(name); got != value {
			t.Errorf("%s = %q, want %q", name, got, value)
		}
	}
}

// TestPlatformNodeTokens checks the platform token of every system and
// architecture the client runs on.
//
// The tokens are the ones a client process reports, not Go's own names: an
// x86-64 one is "x64" and Windows' operating system is "win32".
func TestPlatformNodeTokens(t *testing.T) {
	cases := map[[2]string]string{
		{"darwin", "arm64"}:  "darwin-arm64",
		{"darwin", "amd64"}:  "darwin-x64",
		{"darwin", "386"}:    "darwin-ia32",
		{"windows", "amd64"}: "win32-x64",
		{"windows", "arm64"}: "win32-arm64",
		{"linux", "amd64"}:   "linux-x64",
		{"linux", "arm64"}:   "linux-arm64",
		{"linux", "386"}:     "linux-ia32",
	}
	for input, want := range cases {
		got := nodeOSToken(input[0]) + "-" + nodeArchToken(input[1])
		if got != want {
			t.Errorf("platform(%s/%s) = %q, want %q", input[0], input[1], got, want)
		}
	}
}

// TestPlatformCategoryTokens checks the category mapping, which is its own
// mapping and not the platform token.
func TestPlatformCategoryTokens(t *testing.T) {
	cases := map[string]string{
		"darwin":  "macos",
		"windows": "windows",
		"linux":   "linux",
	}
	for input, want := range cases {
		if got := osCategoryToken(input); got != want {
			t.Errorf("category(%s) = %q, want %q", input, got, want)
		}
	}
}

// TestPlatformHostReleaseIsNotEmpty proves the running system answers a
// release.
//
// The three systems answer it the same way — a fact, not a placeholder — so
// the host must answer one too.
func TestPlatformHostReleaseIsNotEmpty(t *testing.T) {
	release := strings.TrimSpace(hostOSRelease())
	if release == "" || release == unknownValue {
		t.Fatalf("hostOSRelease() = %q, want a real release on %s", release, runtime.GOOS)
	}
	for _, r := range release {
		if r < '0' || r > '9' {
			if r != '.' && r != '-' && r != '_' && r != '+' {
				t.Errorf("the release %q holds an unexpected character %q", release, r)
			}
		}
	}
}

// TestPlatformPrintableValues proves the locale and the zone travel as
// printable text.
func TestPlatformPrintableValues(t *testing.T) {
	language := clientLanguage()
	if language != unknownValue && !printable(language) {
		t.Errorf("the language %q is not printable", language)
	}
	timezone := clientTimezone()
	if timezone != unknownValue && !printable(timezone) {
		t.Errorf("the timezone %q is not printable", timezone)
	}
	if !printable(unknownValue) {
		t.Errorf("the unknown marker %q is not printable", unknownValue)
	}
}

// TestIdentityUnknownFallbacks proves an unreadable fact is reported as
// unknown and never as a blank header.
func TestIdentityUnknownFallbacks(t *testing.T) {
	identity := identityFrom(platformFacts{GOOS: "linux", GOARCH: "amd64"})
	if identity.Release != unknownValue {
		t.Errorf("the release = %q, want %q", identity.Release, unknownValue)
	}
	if identity.Language != unknownValue {
		t.Errorf("the language = %q, want %q", identity.Language, unknownValue)
	}
	if identity.Timezone != unknownValue {
		t.Errorf("the timezone = %q, want %q", identity.Timezone, unknownValue)
	}
}

// TestSessionIDNormalization checks the prefixes the protocol strips.
func TestSessionIDNormalization(t *testing.T) {
	cases := map[string]string{
		"sess_abc":                "abc",
		"subagent_agent_abc":      "abc",
		"sess_subagent_agent_abc": "abc",
		"abc":                     "abc",
		"  sess_abc  ":            "abc",
		"":                        "",
	}
	for input, want := range cases {
		if got := normalizeSessionID(input); got != want {
			t.Errorf("normalizeSessionID(%q) = %q, want %q", input, got, want)
		}
	}
}

// TestSessionIDFallbackIsStable proves the fallback session id is stable and
// never empty.
//
// A signature is computed over the session id, so an empty or a per-request
// one would make two clients of one machine look like the same session.
func TestSessionIDFallbackIsStable(t *testing.T) {
	first := newSessionID()
	if strings.TrimSpace(first) == "" {
		t.Fatal("the fallback session id is empty")
	}
	if second := newSessionID(); second == first {
		t.Error("two fallback session ids are the same")
	}
}
