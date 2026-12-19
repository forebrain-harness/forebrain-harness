package channel

import "testing"

func TestSenderAllowedPolicyMatrix(t *testing.T) {
	tests := []struct {
		name      string
		policy    string
		senderID  string
		allowFrom []string
		want      bool
	}{
		{name: "open allows a named sender", policy: "open", senderID: "u1", want: true},
		{name: "open trims the sender", policy: "open", senderID: " u1 ", want: true},
		{name: "open rejects empty sender", policy: "open", senderID: " ", want: false},
		{name: "allowlist admits an exact entry", policy: "allowlist", senderID: "u1", allowFrom: []string{" u1 ", "u2"}, want: true},
		{name: "allowlist rejects an unlisted sender", policy: "allowlist", senderID: "u3", allowFrom: []string{"u1", "u2"}, want: false},
		{name: "allowlist rejects empty list", policy: "allowlist", senderID: "u1", want: false},
		{name: "allowlist is case sensitive", policy: "allowlist", senderID: "U1", allowFrom: []string{"u1"}, want: false},
		{name: "allowlist rejects substring match", policy: "allowlist", senderID: "u", allowFrom: []string{"u1"}, want: false},
		{name: "allowlist rejects wildcard", policy: "allowlist", senderID: "u1", allowFrom: []string{"*"}, want: false},
		{name: "allowlist rejects empty sender", policy: "allowlist", senderID: "", allowFrom: []string{"u1"}, want: false},
		{name: "allowlist rejects blank sender", policy: "allowlist", senderID: "   ", allowFrom: []string{"u1"}, want: false},
		{name: "unknown policy rejects", policy: "everyone", senderID: "u1", allowFrom: []string{"u1"}, want: false},
		{name: "empty policy rejects", policy: "", senderID: "u1", allowFrom: []string{"u1"}, want: false},
		{name: "policy is trimmed", policy: " allowlist ", senderID: "u1", allowFrom: []string{"u1"}, want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := senderAllowed(tt.policy, tt.senderID, tt.allowFrom); got != tt.want {
				t.Fatalf("senderAllowed(%q, %q, %v) = %v, want %v", tt.policy, tt.senderID, tt.allowFrom, got, tt.want)
			}
		})
	}
}

func TestConstantTimeEqual(t *testing.T) {
	if !constantTimeEqual("secret-value", "secret-value") {
		t.Fatal("identical non-empty values must match")
	}
	if constantTimeEqual("secret-value", "secret-valuE") {
		t.Fatal("a same-length mismatch must not match")
	}
	if constantTimeEqual("secret-value", "secret") {
		t.Fatal("a shorter value must not match")
	}
	if constantTimeEqual("", "secret") {
		t.Fatal("an empty received value must not match")
	}
	if constantTimeEqual("secret", "") {
		t.Fatal("an empty expected value must never match")
	}
	if constantTimeEqual("", "") {
		t.Fatal("two empty values must not match")
	}
}
