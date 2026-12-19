package channel

import (
	"crypto/subtle"
	"strings"
)

// senderAllowed is the one place a channel decides whether a normalized
// sender identity may enter the agent under a configured policy.
//
// The two policies are the only ones there are: "open" admits any identified
// sender, "allowlist" admits a sender that matches an entry exactly (after
// trimming both sides, case-sensitive, no wildcard or substring). An empty
// sender is never admitted, and an empty or unknown policy refuses everything
// rather than guessing an open default.
func senderAllowed(policy, senderID string, allowFrom []string) bool {
	sender := strings.TrimSpace(senderID)
	if sender == "" {
		return false
	}
	switch strings.TrimSpace(policy) {
	case "open":
		return true
	case "allowlist":
		for _, entry := range allowFrom {
			if strings.TrimSpace(entry) == sender {
				return true
			}
		}
		return false
	default:
		return false
	}
}

// constantTimeEqual compares a presented secret with the expected one without
// leaking where they differ. An empty expected value never matches, so an
// unset credential refuses every caller.
func constantTimeEqual(got, expected string) bool {
	if expected == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(expected)) == 1
}
