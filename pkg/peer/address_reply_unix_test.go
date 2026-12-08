//go:build !windows

package peer

import "testing"

// Where an endpoint is a file, a reply stays inside our own socket directory,
// or reaches one of the default directories of the same user — and only when the
// peer said it takes replies there.

func TestReplyTargetAllowed(t *testing.T) {
	const own = "/tmp/cc-socks/49280.sock"
	features := []string{replyAcrossDefaultDirs}
	identity := "501"

	cases := []struct {
		name     string
		target   string
		own      string
		features []string
		identity string
		want     bool
	}{
		{"same directory", "/tmp/cc-socks/50000.sock", own, nil, identity, true},
		{"same directory sidecar", "/tmp/cc-socks/49280-0a1b2c3d.sock", own, nil, identity, true},
		{"cc-socks default dir", "/tmp/cc-socks/50000.sock", "/run/user/501/cc-socks/1.sock", features, identity, true},
		{"cc-socks per-user dir", "/private/tmp/cc-socks-501/50000.sock", "/run/user/501/cc-socks/1.sock", features, identity, true},
		{"cc-socks wrong uid", "/tmp/cc-socks-777/50000.sock", "/run/user/501/cc-socks/1.sock", features, identity, false},
		{"fb-socks per-user dir", "/tmp/fb-socks-501/50000.sock", own, features, identity, true},
		{"fb-socks xdg dir", "/run/user/501/fb-socks/50000.sock", own, features, identity, true},
		{"fb-socks wrong uid", "/run/user/777/fb-socks/50000.sock", own, features, identity, false},
		{"unknown directory", "/tmp/elsewhere/50000.sock", own, features, identity, false},
		{"default dir without the feature", "/tmp/cc-socks-501/50000.sock", own, nil, identity, false},
		{"not a socket", "/tmp/cc-socks/50000.txt", own, features, identity, false},
		{"bad socket name in a default directory", "/tmp/cc-socks-501/notapid.sock", own, features, identity, false},
		{"an identity that is not a uid", "/tmp/cc-socks-501/50000.sock", own, features, "S-1-5-21-1", false},
	}
	for _, testCase := range cases {
		got := ReplyTargetAllowed(testCase.target, testCase.own, testCase.identity, testCase.features)
		if got != testCase.want {
			t.Fatalf("%s: ReplyTargetAllowed(%q) = %v, want %v", testCase.name, testCase.target, got, testCase.want)
		}
	}
}
