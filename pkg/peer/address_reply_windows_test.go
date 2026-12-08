//go:build windows

package peer

import (
	"strings"
	"testing"
)

// Where an endpoint is a named pipe there is no directory to keep a reply
// inside: the namespace hash in the pipe name does that job, so a reply goes to
// a pipe in this process's own namespace and nowhere else.

func TestReplyTargetAllowed(t *testing.T) {
	ns := endpointNamespace()
	if len(ns) != 16 {
		t.Fatalf("namespace = %q, want 16 hex digits", ns)
	}
	own := EndpointName("", "49280.sock")
	features := []string{replyAcrossDefaultDirs}
	identity := selfIdentity()

	cases := []struct {
		name     string
		target   string
		own      string
		features []string
		want     bool
	}{
		{"own namespace, another socket", `\\.\pipe\forebrain-` + ns + `-50000.sock`, own, nil, true},
		{"own namespace, a sidecar", `\\.\pipe\forebrain-` + ns + `-49280-0a1b2c3d.sock`, own, nil, true},
		{"own namespace, whether or not the peer takes replies there", `\\.\pipe\forebrain-` + ns + `-50000.sock`, own, features, true},
		{"another namespace", `\\.\pipe\forebrain-` + strings.Repeat("0", 16) + `-50000.sock`, own, features, false},
		{"another namespace without the feature", `\\.\pipe\forebrain-` + strings.Repeat("0", 16) + `-50000.sock`, own, nil, false},
		{"a Unix path is not an endpoint here", "/tmp/fb-socks-501/50000.sock", own, features, false},
		{"not a pipe at all", `\\.\pipe\somethingelse`, own, features, false},
		{"a pipe of the old shape", `\\.\pipe\forebrain-` + ns + `-notapid.sock`, own, features, false},
		{"not a socket", `\\.\pipe\forebrain-` + ns + `-50000.txt`, own, features, false},
	}
	for _, testCase := range cases {
		got := ReplyTargetAllowed(testCase.target, testCase.own, identity, testCase.features)
		if got != testCase.want {
			t.Fatalf("%s: ReplyTargetAllowed(%q) = %v, want %v", testCase.name, testCase.target, got, testCase.want)
		}
	}
}
